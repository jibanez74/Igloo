package main

import (
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/ffmpeg/fmp4testutil"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
	"igloo/cmd/internal/scanner/scannertest"
)

func TestHLSRetryable503ConformsToOpenAPI(t *testing.T) {
	app := setupTestApp(t)
	app.FFmpeg = &fakeFFmpeg{}
	app.HLS.cpuLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, 1)
	holdHLSTranscodePermit(t, app, hlsTranscodePoolCPU)
	withTestHLSTranscodeAcquireWait(t, time.Millisecond)

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	target := fmt.Sprintf(
		"/api/movies/%d/hls/%s/playlist.m3u8?audio_track=0&playback_session=%s&start=0",
		movieID,
		helpers.HLS_PROFILE_720P_3MBPS,
		testPlaybackSessionID,
	)
	request := httptest.NewRequest(http.MethodGet, target, nil)
	response := serveOpenAPIExchange(t, authenticatedRouter(t, app, 42), "hlsManifest", request, http.StatusServiceUnavailable)
	if response.Header().Get("Retry-After") == "" {
		t.Fatal("retryable HLS 503 omitted Retry-After")
	}
}

func TestHLSManifest_UsesRequestedRemuxPathWhenEffectiveProfileFallsBack(t *testing.T) {
	app := setupTestApp(t)

	audioTrack := 0
	userID := int64(42)
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	session := &HLSSession{
		Media:           movieRef(movieID),
		FileID:          movieID,
		OwnerUserID:     userID,
		PlaybackSession: testPlaybackSessionID,
		TempDir:         t.TempDir(),
		DurationSec:     12,
		StartSec:        0,
		CopyVideo:       false,
		// The remux gate forced a transcode, so the effective profile differs
		// from the requested one the client keeps addressing.
		EffectiveProfile: helpers.HLS_PROFILE_1080P_8MBPS,
	}
	seedReadyInitSegment(t, session.TempDir)
	app.HLS.sessions.SetDefault(HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID}, userID), session)

	req := httptest.NewRequest(
		http.MethodGet,
		fmt.Sprintf("/api/movies/%d/hls/remux/playlist.m3u8?audio_track=0&playback_session=%s&start=0", movieID, testPlaybackSessionID),
		nil,
	)
	recorder := httptest.NewRecorder()

	authenticatedRouter(t, app, userID).ServeHTTP(recorder, req)

	must.Status(t, recorder, http.StatusOK)
	body := recorder.Body.String()
	if !strings.Contains(body, fmt.Sprintf(`/api/movies/%d/hls/remux/init.mp4?audio_track=0&playback_session=%s&start=0`, movieID, testPlaybackSessionID)) {
		t.Fatalf("playlist body missing remux init path: %s", body)
	}
	if !strings.Contains(body, fmt.Sprintf(`/api/movies/%d/hls/remux/segment_0.m4s?audio_track=0&playback_session=%s&start=0`, movieID, testPlaybackSessionID)) {
		t.Fatalf("playlist body missing remux segment path: %s", body)
	}
	if strings.Contains(body, helpers.HLS_PROFILE_1080P_8MBPS) {
		t.Fatalf("playlist body should not expose effective profile path: %s", body)
	}
}

func TestHLSManifest_PropagatesEffectiveStartToAssetsAndSegmentLookup(t *testing.T) {
	app := setupTestApp(t)
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{{
		WriteFiles: func(outDir string) error {
			// The full fixture first, so the session models a transcode that
			// produced a playlist rather than one that exited having written
			// nothing, then the recognizable segment body this test asserts on.
			err := fmp4testutil.WriteHLSFixture(outDir, transcodeFixture)
			if err != nil {
				return err
			}
			segmentPath := filepath.Join(outDir, helpers.HLS_SEGMENT_FILENAME_PREFIX+"0"+helpers.HLS_SEGMENT_FILENAME_SUFFIX)
			return os.WriteFile(segmentPath, []byte("effective-segment"), 0o644)
		},
	}}}

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	userID := int64(42)
	audioTrack := 0
	effectiveStart := 7200 - hlsStartClampTailSec

	handler := authenticatedRouter(t, app, userID)

	manifestURL := fmt.Sprintf(
		"/api/movies/%d/hls/%s/playlist.m3u8?audio_track=0&playback_session=%s&start=9000",
		movieID,
		helpers.HLS_PROFILE_720P_3MBPS,
		testPlaybackSessionID,
	)
	manifestRecorder := httptest.NewRecorder()
	handler.ServeHTTP(manifestRecorder, httptest.NewRequest(http.MethodGet, manifestURL, nil))
	must.Status(t, manifestRecorder, http.StatusOK)
	if !strings.Contains(manifestRecorder.Body.String(), fmt.Sprintf("start=%d", effectiveStart)) {
		t.Fatalf("manifest assets do not use effective start %d: %s", effectiveStart, manifestRecorder.Body.String())
	}
	if strings.Contains(manifestRecorder.Body.String(), "start=9000") {
		t.Fatalf("manifest assets expose invalid requested start: %s", manifestRecorder.Body.String())
	}

	effectiveKey := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID, StartSec: effectiveStart}, userID)
	_, cached := app.HLS.sessions.Get(effectiveKey)
	if !cached {
		t.Fatalf("effective key %q was not cached", effectiveKey)
	}

	segmentURL := fmt.Sprintf(
		"/api/movies/%d/hls/%s/segment_0.m4s?audio_track=0&playback_session=%s&start=%d",
		movieID,
		helpers.HLS_PROFILE_720P_3MBPS,
		testPlaybackSessionID,
		effectiveStart,
	)
	segmentRecorder := httptest.NewRecorder()
	handler.ServeHTTP(segmentRecorder, httptest.NewRequest(http.MethodGet, segmentURL, nil))
	must.Status(t, segmentRecorder, http.StatusOK)
	if segmentRecorder.Body.String() != "effective-segment" {
		t.Fatalf("segment body = %q, want effective-segment", segmentRecorder.Body.String())
	}
}

func TestHLSManifest_RepeatedRequestsReusePersonalSession(t *testing.T) {
	app := setupTestApp(t)
	ffmpegRunner := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(transcodeFixture)}}
	app.FFmpeg = ffmpegRunner

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	userID := int64(42)

	handler := authenticatedRouter(t, app, userID)

	manifestURL := fmt.Sprintf(
		"/api/movies/%d/hls/%s/playlist.m3u8?audio_track=0&playback_session=%s&start=590",
		movieID,
		helpers.HLS_PROFILE_720P_3MBPS,
		testPlaybackSessionID,
	)
	for requestNumber := 1; requestNumber <= 2; requestNumber++ {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(
			recorder,
			httptest.NewRequest(http.MethodGet, manifestURL, nil),
		)
		if recorder.Code != http.StatusOK {
			t.Fatalf(
				"manifest request %d status = %d, want 200: %s",
				requestNumber,
				recorder.Code,
				recorder.Body.String(),
			)
		}
	}

	if calls := ffmpegRunner.CallCount(); calls != 1 {
		t.Fatalf("FFmpeg calls = %d, want 1 for repeated session URL", calls)
	}
}

// A running remux re-sends its growing playlist every few seconds, so a
// playlist goes out compressed to a client that accepts gzip and unchanged to
// one that does not.
func TestHLSManifest_CompressesThePlaylistForClientsThatAcceptGzip(t *testing.T) {
	app := setupTestApp(t)
	// Enough segments for a playlist longer than one packet.
	fixture := fmp4testutil.Fixture{SafeVideo: true, Segments: 40}
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(fixture)}}

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	handler := authenticatedRouter(t, app, 42)
	manifestURL := fmt.Sprintf(
		"/api/movies/%d/hls/%s/playlist.m3u8?audio_track=0&playback_session=%s&start=0",
		movieID,
		helpers.HLS_PROFILE_720P_3MBPS,
		testPlaybackSessionID,
	)

	plainRequest := httptest.NewRequest(http.MethodGet, manifestURL, nil)
	plain := serveOpenAPIExchange(t, handler, "hlsManifest", plainRequest, http.StatusOK)
	if plain.Header().Get("Content-Encoding") != "" {
		t.Fatalf("Content-Encoding = %q for a client that did not ask for gzip", plain.Header().Get("Content-Encoding"))
	}
	if !slices.Contains(plain.Header().Values("Vary"), "Accept-Encoding") {
		t.Errorf("Vary = %q, want it to name Accept-Encoding", plain.Header().Values("Vary"))
	}

	gzipRequest := httptest.NewRequest(http.MethodGet, manifestURL, nil)
	gzipRequest.Header.Set("Accept-Encoding", "gzip")
	compressed := httptest.NewRecorder()
	handler.ServeHTTP(compressed, gzipRequest)
	must.Status(t, compressed, http.StatusOK)
	if compressed.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", compressed.Header().Get("Content-Encoding"))
	}
	if compressed.Header().Get("Content-Type") != hlsPlaylistContentType {
		t.Errorf("Content-Type = %q, want %q", compressed.Header().Get("Content-Type"), hlsPlaylistContentType)
	}
	if compressed.Header().Get("Content-Length") != strconv.Itoa(compressed.Body.Len()) {
		t.Errorf("Content-Length = %q for a body of %d bytes", compressed.Header().Get("Content-Length"), compressed.Body.Len())
	}
	if compressed.Body.Len() >= plain.Body.Len()/2 {
		t.Errorf("compressed playlist is %d bytes of %d", compressed.Body.Len(), plain.Body.Len())
	}
	assertOpenAPIExchange(t, "hlsManifest", gzipRequest, compressed)

	reader, err := gzip.NewReader(compressed.Body)
	must.NoErr(t, err, "playlist is not gzip")
	playlist, err := io.ReadAll(reader)
	must.NoErr(t, err, "read gzip playlist")
	if string(playlist) != plain.Body.String() {
		t.Error("decompressed playlist differs from the uncompressed one")
	}
}

// A keepalive ping used to be an ordinary manifest request, which recreates an
// evicted session at the window start: after a laptop sleep a transcode then
// re-encoded from there while the playhead waited far ahead.
func TestHLSManifest_KeepaliveRefreshesAndNeverCreates(t *testing.T) {
	app := setupTestApp(t)
	ffmpegRunner := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(transcodeFixture)}}
	app.FFmpeg = ffmpegRunner

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	userID := int64(42)
	handler := authenticatedRouter(t, app, userID)

	manifestURL := fmt.Sprintf(
		"/api/movies/%d/hls/%s/playlist.m3u8?audio_track=0&playback_session=%s&start=590",
		movieID,
		helpers.HLS_PROFILE_720P_3MBPS,
		testPlaybackSessionID,
	)
	keepaliveURL := manifestURL + "&" + hlsKeepaliveQueryParam + "=1"
	get := func(target string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, target, nil))
		return recorder
	}

	missing := get(keepaliveURL)
	must.Status(t, missing, http.StatusNotFound)
	if calls := ffmpegRunner.CallCount(); calls != 0 {
		t.Fatalf("keepalive started FFmpeg %d times, want 0", calls)
	}
	if items := app.HLS.sessions.ItemCount(); items != 0 {
		t.Fatalf("keepalive cached %d sessions, want 0", items)
	}

	created := get(manifestURL)
	must.Status(t, created, http.StatusOK)

	refreshed := get(keepaliveURL)
	must.Status(t, refreshed, http.StatusOK)
	if strings.Contains(refreshed.Body.String(), hlsKeepaliveQueryParam) {
		t.Fatalf("asset URLs must not carry the keepalive flag: %s", refreshed.Body.String())
	}
	if calls := ffmpegRunner.CallCount(); calls != 1 {
		t.Fatalf("FFmpeg calls = %d, want 1", calls)
	}
}

func TestHLSSegment_UsesRequestedRemuxKeyWhenEffectiveProfileFallsBack(t *testing.T) {
	app := setupTestApp(t)

	audioTrack := 0
	userID := int64(43)
	dir := t.TempDir()
	segmentPath := filepath.Join(dir, "segment_0.m4s")
	writeErr := os.WriteFile(segmentPath, []byte("segment-bytes"), 0644)
	must.NoErr(t, writeErr, "write segment")

	session := &HLSSession{
		Media:            movieRef(5),
		FileID:           5,
		OwnerUserID:      userID,
		TempDir:          dir,
		StartSec:         0,
		CopyVideo:        false,
		EffectiveProfile: helpers.HLS_PROFILE_1080P_8MBPS,
		Exited:           true,
	}
	app.HLS.sessions.SetDefault(HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID}, userID), session)

	req := httptest.NewRequest(
		http.MethodGet,
		fmt.Sprintf("/api/movies/5/hls/remux/segment_0.m4s?audio_track=0&playback_session=%s&start=0", testPlaybackSessionID),
		nil,
	)
	recorder := httptest.NewRecorder()

	authenticatedRouter(t, app, userID).ServeHTTP(recorder, req)

	must.Status(t, recorder, http.StatusOK)
	if recorder.Body.String() != "segment-bytes" {
		t.Fatalf("segment body = %q, want %q", recorder.Body.String(), "segment-bytes")
	}
}

func TestStopPersonalHLSSession_RemovesOnlyMatchingOwnedSession(t *testing.T) {
	app := setupTestApp(t)

	userID := int64(100)
	audioTrack := 0
	matchingDir := t.TempDir()
	matchingKey := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID}, userID)
	otherMovieKey := HLSSessionKey(hlsRequestParams{Media: movieRef(6), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID}, userID)
	otherUserKey := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID}, userID+1)
	otherPlaybackKey := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: &audioTrack, PlaybackSession: testOtherPlaybackSessionID}, userID)
	roomKey := roomHLSSessionKey(9)

	app.HLS.sessions.SetDefault(matchingKey, &HLSSession{Media: movieRef(5), FileID: 5, OwnerUserID: userID, PlaybackSession: testPlaybackSessionID, TempDir: matchingDir})
	app.HLS.sessions.SetDefault(otherMovieKey, &HLSSession{Media: movieRef(6), FileID: 6, OwnerUserID: userID, PlaybackSession: testPlaybackSessionID, TempDir: t.TempDir()})
	app.HLS.sessions.SetDefault(otherUserKey, &HLSSession{Media: movieRef(5), FileID: 5, OwnerUserID: userID + 1, PlaybackSession: testPlaybackSessionID, TempDir: t.TempDir()})
	// A late stop from a closing tab must never remove a session the user just
	// created under a different playback_session UUID after reopening.
	app.HLS.sessions.SetDefault(otherPlaybackKey, &HLSSession{Media: movieRef(5), FileID: 5, OwnerUserID: userID, PlaybackSession: testOtherPlaybackSessionID, TempDir: t.TempDir()})
	app.HLS.sessions.SetDefault(roomKey, &HLSSession{Media: movieRef(5), FileID: 5, OwnerUserID: userID, PlaybackSession: testPlaybackSessionID, TempDir: t.TempDir(), IsRoom: true})

	handler := authenticatedRouter(t, app, userID)
	req := httptest.NewRequest(
		http.MethodPost,
		fmt.Sprintf("/api/movies/5/hls/session/stop?playback_session=%s", testPlaybackSessionID),
		nil,
	)
	serveOpenAPIExchange(t, handler, "stopPersonalHlsSession", req, http.StatusOK)
	if _, ok := app.HLS.sessions.Get(matchingKey); ok {
		t.Fatal("expected matching personal HLS session to be removed")
	}
	for _, key := range []string{otherMovieKey, otherUserKey, otherPlaybackKey, roomKey} {
		if _, ok := app.HLS.sessions.Get(key); !ok {
			t.Fatalf("expected non-matching session %q to remain", key)
		}
	}
	if _, err := os.Stat(matchingDir); !os.IsNotExist(err) {
		t.Fatalf("expected matching temp dir to be removed, err=%v", err)
	}
}

func TestHLSSegment_RejectsDifferentOwner(t *testing.T) {
	app := setupTestApp(t)

	audioTrack := 0
	userID := int64(100)
	key := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID}, userID)
	app.HLS.sessions.SetDefault(key, &HLSSession{
		Media:           movieRef(5),
		FileID:          5,
		OwnerUserID:     userID + 1,
		PlaybackSession: testPlaybackSessionID,
		TempDir:         t.TempDir(),
		Exited:          true,
	})

	handler := authenticatedRouter(t, app, userID)
	req := httptest.NewRequest(
		http.MethodGet,
		fmt.Sprintf("/api/movies/5/hls/remux/segment_0.m4s?audio_track=0&playback_session=%s&start=0", testPlaybackSessionID),
		nil,
	)
	recorder := httptest.NewRecorder()

	handler.ServeHTTP(recorder, req)

	must.Status(t, recorder, http.StatusNotFound)
	if _, ok := app.HLS.sessions.Get(key); !ok {
		t.Fatal("expected mismatched-owner session to remain cached")
	}
}

func TestHLSSegment_ResolvesAuthenticatedOwnersCacheEntry(t *testing.T) {
	app := setupTestApp(t)

	audioTrack := 0
	userIDs := []int64{100, 200}
	for _, userID := range userIDs {
		dir := t.TempDir()
		body := fmt.Sprintf("segment-for-user-%d", userID)
		err := os.WriteFile(filepath.Join(dir, "segment_0.m4s"), []byte(body), 0o644)
		if err != nil {
			t.Fatalf("write owner %d segment: %v", userID, err)
		}
		key := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID}, userID)
		app.HLS.sessions.SetDefault(key, &HLSSession{
			Media:           movieRef(5),
			FileID:          5,
			OwnerUserID:     userID,
			PlaybackSession: testPlaybackSessionID,
			TempDir:         dir,
			CopyVideo:       true,
			Exited:          true,
		})
	}

	url := fmt.Sprintf(
		"/api/movies/5/hls/remux/segment_0.m4s?audio_track=0&playback_session=%s&start=0",
		testPlaybackSessionID,
	)
	for _, userID := range userIDs {
		recorder := httptest.NewRecorder()
		authenticatedRouter(t, app, userID).ServeHTTP(
			recorder,
			httptest.NewRequest(http.MethodGet, url, nil),
		)
		if recorder.Code != http.StatusOK {
			t.Fatalf("owner %d status = %d, want 200: %s", userID, recorder.Code, recorder.Body.String())
		}
		want := fmt.Sprintf("segment-for-user-%d", userID)
		if recorder.Body.String() != want {
			t.Fatalf("owner %d body = %q, want %q", userID, recorder.Body.String(), want)
		}
	}
}

func TestHLSManifest_SurfacesSessionCreationFailure(t *testing.T) {
	app := setupTestApp(t)
	app.FFmpeg = &fakeFFmpeg{}

	movieID := createTestMovie(t, app, "No Duration", "/tmp/manifest-nodur.mkv")

	recorder := httptest.NewRecorder()
	authenticatedRouter(t, app, 42).ServeHTTP(recorder, httptest.NewRequest(
		http.MethodGet,
		fmt.Sprintf("/api/movies/%d/hls/720p_3mbps/playlist.m3u8?playback_session=%s&start=0", movieID, testPlaybackSessionID),
		nil,
	))

	must.Status(t, recorder, http.StatusUnprocessableEntity)
	if !strings.Contains(recorder.Body.String(), "stored media metadata is unusable") {
		t.Fatalf("body = %s, want the safe metadata failure", recorder.Body.String())
	}
}

func TestHLSManifest_StatusClassificationAndSanitization(t *testing.T) {
	t.Run("missing movie returns 404", func(t *testing.T) {
		app := setupTestApp(t)

		target := fmt.Sprintf(
			"/api/movies/999999/hls/%s/playlist.m3u8?audio_track=0&playback_session=%s&start=0",
			helpers.HLS_PROFILE_720P_3MBPS,
			testPlaybackSessionID,
		)
		recorder := httptest.NewRecorder()
		authenticatedRouter(t, app, 42).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, target, nil))
		if recorder.Code != http.StatusNotFound || !strings.Contains(recorder.Body.String(), "movie not found") {
			t.Fatalf("response = %d %s, want safe movie 404", recorder.Code, recorder.Body.String())
		}
	})

	t.Run("invalid audio selection returns 400", func(t *testing.T) {
		app := setupTestApp(t)
		movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

		target := fmt.Sprintf(
			"/api/movies/%d/hls/%s/playlist.m3u8?audio_track=9&playback_session=%s&start=0",
			movieID,
			helpers.HLS_PROFILE_720P_3MBPS,
			testPlaybackSessionID,
		)
		recorder := httptest.NewRecorder()
		authenticatedRouter(t, app, 42).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, target, nil))
		if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "audio_track is out of range") {
			t.Fatalf("response = %d %s, want audio selection 400", recorder.Code, recorder.Body.String())
		}
	})

	t.Run("unexpected ffmpeg failure returns a sanitized 500", func(t *testing.T) {
		app := setupTestApp(t)
		app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{{
			StartErr: errors.New("ffmpeg failed to open /private/media/movie.mkv"),
		}}}
		movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

		target := fmt.Sprintf(
			"/api/movies/%d/hls/%s/playlist.m3u8?audio_track=0&playback_session=%s&start=0",
			movieID,
			helpers.HLS_PROFILE_720P_3MBPS,
			testPlaybackSessionID,
		)
		recorder := httptest.NewRecorder()
		authenticatedRouter(t, app, 42).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, target, nil))
		must.Status(t, recorder, http.StatusInternalServerError)
		if !strings.Contains(recorder.Body.String(), internalServerErrorMessage) || strings.Contains(recorder.Body.String(), "/private/") {
			t.Fatalf("response leaked internal ffmpeg detail: %s", recorder.Body.String())
		}
	})

	t.Run("missing requested encoder returns a non-retryable 500", func(t *testing.T) {
		app := setupTestApp(t)
		app.FFmpeg = &fakeFFmpeg{capabilities: &ffmpeg.Capabilities{
			Probed:   true,
			Encoders: map[string]bool{"aac": true},
		}}
		movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

		target := fmt.Sprintf(
			"/api/movies/%d/hls/%s/playlist.m3u8?audio_track=0&audio_codec=eac3&audio_channels=6&playback_session=%s&start=0",
			movieID,
			helpers.HLS_PROFILE_720P_3MBPS,
			testPlaybackSessionID,
		)
		recorder := httptest.NewRecorder()
		authenticatedRouter(t, app, 42).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, target, nil))
		if recorder.Code != http.StatusInternalServerError || recorder.Header().Get("Retry-After") != "" {
			t.Fatalf("response = %d Retry-After %q, want non-retryable 500: %s", recorder.Code, recorder.Header().Get("Retry-After"), recorder.Body.String())
		}
	})
}

func TestHLSSegment_RejectsBadRequests(t *testing.T) {
	app := setupTestApp(t)

	userID := int64(100)
	handler := authenticatedRouter(t, app, userID)
	segmentURL := func(filename string) string {
		return fmt.Sprintf(
			"/api/movies/5/hls/remux/%s?audio_track=0&playback_session=%s&start=0",
			filename,
			testPlaybackSessionID,
		)
	}

	t.Run("rejects a filename outside the segment naming scheme", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, segmentURL("garbage.txt"), nil))

		must.Status(t, recorder, http.StatusBadRequest)
		if !strings.Contains(recorder.Body.String(), "invalid segment filename") {
			t.Fatalf("body = %s, want the filename rejection", recorder.Body.String())
		}
	})

	t.Run("reports an uncached session as not found", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, segmentURL("segment_0.m4s"), nil))

		must.Status(t, recorder, http.StatusNotFound)
	})
}

// Session-scoped, temporary output must never be cached, and that includes the
// error answers: a cached 404 or 503 would outlive the condition it described.
func TestHLSResponsesAreNeverCached(t *testing.T) {
	app := setupTestApp(t)
	userID := int64(100)
	handler := authenticatedRouter(t, app, userID)

	stoppedKey := HLSSessionKey(hlsRequestParams{Media: movieRef(6), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, userID)
	app.HLS.sessions.SetDefault(stoppedKey, &HLSSession{
		Media:           movieRef(6),
		OwnerUserID:     userID,
		PlaybackSession: testPlaybackSessionID,
		TempDir:         t.TempDir(),
		Exited:          true,
		ExitErr:         fmt.Errorf("signal: killed"),
		ExpectedStop:    true,
	})

	cases := []struct {
		name   string
		method string
		target string
	}{
		{"manifest with a malformed playback session", http.MethodGet, "/api/movies/5/hls/remux/playlist.m3u8?audio_track=0&playback_session=nope&start=0"},
		{"segment of an uncached session", http.MethodGet, fmt.Sprintf("/api/movies/5/hls/remux/segment_0.m4s?audio_track=0&playback_session=%s&start=0", testPlaybackSessionID)},
		{"segment of a stopped session", http.MethodGet, fmt.Sprintf("/api/movies/6/hls/remux/segment_0.m4s?audio_track=0&playback_session=%s&start=0", testPlaybackSessionID)},
		{"stop with a malformed playback session", http.MethodPost, "/api/movies/5/hls/session/stop?playback_session=nope"},
		{"episode manifest with a malformed playback session", http.MethodGet, "/api/shows/episodes/5/hls/remux/playlist.m3u8?audio_track=0&playback_session=nope&start=0"},
		{"room manifest of an unknown room", http.MethodGet, "/api/watch-rooms/999/hls/playlist.m3u8"},
		{"room segment of an unknown room", http.MethodGet, "/api/watch-rooms/999/hls/segment_0.m4s"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, httptest.NewRequest(tc.method, tc.target, nil))

			if recorder.Code < http.StatusBadRequest {
				t.Fatalf("status = %d, want an error: %s", recorder.Code, recorder.Body.String())
			}
			if got := recorder.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control = %q on a %d, want no-store", got, recorder.Code)
			}
		})
	}
}

func TestStopPersonalHLSSession_RejectsBadRequests(t *testing.T) {
	app := setupTestApp(t)

	t.Run("rejects an unauthenticated caller", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		authenticatedRouter(t, app, 0).ServeHTTP(recorder, httptest.NewRequest(
			http.MethodPost,
			"/api/movies/5/hls/session/stop?playback_session="+testPlaybackSessionID,
			nil,
		))

		must.Status(t, recorder, http.StatusUnauthorized)
	})

	for name, target := range map[string]string{
		"rejects a non-numeric movie id":       "/api/movies/abc/hls/session/stop?playback_session=" + testPlaybackSessionID,
		"rejects a malformed playback session": "/api/movies/5/hls/session/stop?playback_session=not-a-uuid",
	} {
		t.Run(name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			authenticatedRouter(t, app, 100).ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, target, nil))

			must.Status(t, recorder, http.StatusBadRequest)
		})
	}
}

func TestWriteHLSPlaylistHeaders(t *testing.T) {
	tests := []struct {
		name           string
		session        *HLSSession
		wantProfile    string
		startPublished bool
		wantStart      float64
		wantCodec      string
		wantChannels   string
		wantBitrate    string
	}{
		{
			name:           "publishes the effective profile and the measured start",
			session:        &HLSSession{EffectiveProfile: "1080p_8mbps", ActualStartSec: 591.174},
			wantProfile:    "1080p_8mbps",
			startPublished: true,
			wantStart:      591.174,
		},
		{
			name:        "omits an unknown start",
			session:     &HLSSession{EffectiveProfile: "remux", ActualStartSec: hlsUnknownActualStart},
			wantProfile: "remux",
		},
		{
			// Video-only sessions carry no effective audio and publish nothing.
			name:        "video-only session omits the audio headers",
			session:     &HLSSession{EffectiveProfile: helpers.HLS_PROFILE_720P_3MBPS, ActualStartSec: hlsUnknownActualStart},
			wantProfile: helpers.HLS_PROFILE_720P_3MBPS,
		},
		{
			name: "copied legacy AAC reports the stored source values",
			session: &HLSSession{EffectiveProfile: helpers.HLS_PROFILE_720P_3MBPS, ActualStartSec: hlsUnknownActualStart, EffectiveAudioProfile: &helpers.HLSResolvedAudioProfile{
				Codec: helpers.HLSAudioCodecAAC, Channels: 6, ChannelLayout: "5.1(side)",
				Bitrate: "192000", SampleRate: 48000,
			}},
			wantProfile: helpers.HLS_PROFILE_720P_3MBPS, wantCodec: "aac", wantChannels: "6", wantBitrate: "192000",
		},
		{
			name: "copied legacy AAC omits an unknown source channel count",
			session: &HLSSession{EffectiveProfile: helpers.HLS_PROFILE_720P_3MBPS, ActualStartSec: hlsUnknownActualStart, EffectiveAudioProfile: &helpers.HLSResolvedAudioProfile{
				Codec: helpers.HLSAudioCodecAAC, Channels: 0, Bitrate: "192000",
			}},
			wantProfile: helpers.HLS_PROFILE_720P_3MBPS, wantCodec: "aac", wantBitrate: "192000",
		},
		{
			name: "encoded legacy AAC reports the stereo fallback",
			session: &HLSSession{EffectiveProfile: helpers.HLS_PROFILE_720P_3MBPS, ActualStartSec: hlsUnknownActualStart, EffectiveAudioProfile: &helpers.HLSResolvedAudioProfile{
				Codec: helpers.HLSAudioCodecAAC, Encoder: "aac", Channels: 2,
				ChannelLayout: "stereo", Bitrate: helpers.HLS_LEGACY_AUDIO_BITRATE,
			}},
			wantProfile: helpers.HLS_PROFILE_720P_3MBPS, wantCodec: "aac", wantChannels: "2", wantBitrate: "320k",
		},
		{
			name: "explicit mode reports the resolved encode",
			session: &HLSSession{EffectiveProfile: helpers.HLS_PROFILE_720P_3MBPS, ActualStartSec: hlsUnknownActualStart, EffectiveAudioProfile: &helpers.HLSResolvedAudioProfile{
				Codec: helpers.HLSAudioCodecEAC3, Encoder: "eac3", Channels: 6,
				ChannelLayout: "5.1(side)", Bitrate: "768k", SampleRate: 48000,
			}},
			wantProfile: helpers.HLS_PROFILE_720P_3MBPS, wantCodec: "eac3", wantChannels: "6", wantBitrate: "768k",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			writeHLSPlaylistHeaders(recorder, tt.session)

			if got := recorder.Header().Get(hlsEffectiveProfileHeader); got != tt.wantProfile {
				t.Errorf("effective profile header = %q, want %q", got, tt.wantProfile)
			}
			startHeader := recorder.Header().Get(hlsActualStartHeader)
			if !tt.startPublished && startHeader != "" {
				t.Errorf("unknown start must not be published, got %q", startHeader)
			}
			if tt.startPublished {
				start, err := strconv.ParseFloat(startHeader, 64)
				if err != nil || start != tt.wantStart {
					t.Errorf("actual start header = %q (%v), want %v", startHeader, err, tt.wantStart)
				}
			}
			if got := recorder.Header().Get(hlsEffectiveAudioCodecHeader); got != tt.wantCodec {
				t.Errorf("audio codec header = %q, want %q", got, tt.wantCodec)
			}
			if got := recorder.Header().Get(hlsEffectiveAudioChannelsHeader); got != tt.wantChannels {
				t.Errorf("audio channels header = %q, want %q", got, tt.wantChannels)
			}
			if got := recorder.Header().Get(hlsEffectiveAudioBitrateHeader); got != tt.wantBitrate {
				t.Errorf("audio bitrate header = %q, want %q", got, tt.wantBitrate)
			}
		})
	}
}

// The manifest flow for an explicit request: the typed pair reaches session
// creation, every rewritten asset URL carries the normalized parameters, the
// effective-audio headers describe the resolved encode, and a segment request
// built from those asset URLs computes the same session key.
func TestHLSManifest_ExplicitAudioProfile(t *testing.T) {
	app := setupTestApp(t)
	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{{
		WriteFiles: func(outDir string) error {
			err := fmp4testutil.WriteHLSFixture(outDir, transcodeFixture)
			if err != nil {
				return err
			}
			segmentPath := filepath.Join(outDir, helpers.HLS_SEGMENT_FILENAME_PREFIX+"0"+helpers.HLS_SEGMENT_FILENAME_SUFFIX)
			return os.WriteFile(segmentPath, []byte("explicit-audio-segment"), 0o644)
		},
	}}}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	setTestHLSAudioStream(t, app, movieID, "aac", "LC", 6, "5.1(side)")
	userID := int64(42)
	audioTrack := 0

	handler := authenticatedRouter(t, app, userID)

	explicitQuery := fmt.Sprintf(
		"audio_track=0&audio_codec=eac3&audio_channels=6&playback_session=%s&start=0",
		testPlaybackSessionID,
	)
	manifestURL := fmt.Sprintf(
		"/api/movies/%d/hls/%s/playlist.m3u8?%s",
		movieID, helpers.HLS_PROFILE_720P_3MBPS, explicitQuery,
	)
	manifestRecorder := httptest.NewRecorder()
	handler.ServeHTTP(manifestRecorder, httptest.NewRequest(http.MethodGet, manifestURL, nil))
	must.Status(t, manifestRecorder, http.StatusOK)

	// url.Values encodes deterministically (sorted), so the exact asset query
	// is stable.
	wantAssetQuery := fmt.Sprintf(
		"?audio_channels=6&audio_codec=eac3&audio_track=0&playback_session=%s&start=0",
		testPlaybackSessionID,
	)
	body := manifestRecorder.Body.String()
	if !strings.Contains(body, helpers.HLS_INIT_FILENAME+wantAssetQuery) {
		t.Fatalf("init URL missing explicit audio params: %s", body)
	}
	if !strings.Contains(body, helpers.HLS_SEGMENT_FILENAME_PREFIX+"0"+helpers.HLS_SEGMENT_FILENAME_SUFFIX+wantAssetQuery) {
		t.Fatalf("segment URL missing explicit audio params: %s", body)
	}

	if got := manifestRecorder.Header().Get(hlsEffectiveAudioCodecHeader); got != "eac3" {
		t.Fatalf("audio codec header = %q, want eac3", got)
	}
	if got := manifestRecorder.Header().Get(hlsEffectiveAudioChannelsHeader); got != "6" {
		t.Fatalf("audio channels header = %q, want 6", got)
	}
	if got := manifestRecorder.Header().Get(hlsEffectiveAudioBitrateHeader); got != "768k" {
		t.Fatalf("audio bitrate header = %q, want 768k", got)
	}

	calls := assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_720P_3MBPS)
	if calls[0].AudioProfile == nil || calls[0].AudioProfile.Encoder != "eac3" || calls[0].AudioProfile.Channels != 6 {
		t.Fatalf("RunHLS AudioProfile = %+v, want the resolved eac3 5.1 profile", calls[0].AudioProfile)
	}

	explicitKey := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: &audioTrack, AudioProfile: &helpers.HLSAudioProfileRequest{Codec: helpers.HLSAudioCodecEAC3, MaxChannels: 6}, PlaybackSession: testPlaybackSessionID}, userID)
	if _, cached := app.HLS.sessions.Get(explicitKey); !cached {
		t.Fatalf("explicit session key %q was not cached", explicitKey)
	}

	segmentURL := fmt.Sprintf(
		"/api/movies/%d/hls/%s/segment_0.m4s%s",
		movieID, helpers.HLS_PROFILE_720P_3MBPS, wantAssetQuery,
	)
	segmentRecorder := httptest.NewRecorder()
	handler.ServeHTTP(segmentRecorder, httptest.NewRequest(http.MethodGet, segmentURL, nil))
	must.Status(t, segmentRecorder, http.StatusOK)
	if segmentRecorder.Body.String() != "explicit-audio-segment" {
		t.Fatalf("segment body = %q, want explicit-audio-segment", segmentRecorder.Body.String())
	}
}

// A legacy manifest must not gain the new parameters on its asset URLs.
func TestHLSManifest_LegacyAssetsOmitAudioProfileParams(t *testing.T) {
	app := setupTestApp(t)
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(transcodeFixture)}}

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	handler := authenticatedRouter(t, app, 42)

	manifestURL := fmt.Sprintf(
		"/api/movies/%d/hls/%s/playlist.m3u8?audio_track=0&playback_session=%s&start=0",
		movieID, helpers.HLS_PROFILE_720P_3MBPS, testPlaybackSessionID,
	)
	request := httptest.NewRequest(http.MethodGet, manifestURL, nil)
	recorder := serveOpenAPIExchange(t, handler, "hlsManifest", request, http.StatusOK)
	if strings.Contains(recorder.Body.String(), "audio_codec") || strings.Contains(recorder.Body.String(), "audio_channels") {
		t.Fatalf("legacy asset URLs gained explicit audio params: %s", recorder.Body.String())
	}
	// Legacy sessions still publish effective audio: the fixture's AAC-LC
	// stereo track is copied, so the headers report the stored source values.
	if got := recorder.Header().Get(hlsEffectiveAudioCodecHeader); got != "aac" {
		t.Fatalf("audio codec header = %q, want aac", got)
	}
	if got := recorder.Header().Get(hlsEffectiveAudioChannelsHeader); got != "2" {
		t.Fatalf("audio channels header = %q, want 2", got)
	}
}

// The manifest flow for a declaring client: video_codecs reaches planning,
// the HEVC source is copied, every rewritten asset URL carries the parameter,
// and a segment request built from those URLs finds the same session.
func TestHLSManifest_HEVCRemux(t *testing.T) {
	app := setupTestApp(t)
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{
		hlsRunPlan(fmp4testutil.Fixture{SafeVideo: true, HEVC: true, Segments: helpers.HLS_REMUX_PREVALIDATE_SEGMENTS}),
	}}
	movieID := insertTestHLSMovieFixture(t, app, "hevc", 2160)
	setTestVideoStreamColumns(t, app, movieID, "Main 10", "yuv420p10le", sql.NullInt64{Int64: 8, Valid: true}, sql.NullInt64{Int64: 1, Valid: true})
	handler := authenticatedRouter(t, app, 42)

	manifestURL := fmt.Sprintf(
		"/api/movies/%d/hls/%s/playlist.m3u8?audio_track=0&video_codecs=hevc&playback_session=%s&start=0",
		movieID, helpers.HLS_PROFILE_REMUX, testPlaybackSessionID,
	)
	request := httptest.NewRequest(http.MethodGet, manifestURL, nil)
	recorder := serveOpenAPIExchange(t, handler, "hlsManifest", request, http.StatusOK)
	if got := recorder.Header().Get(hlsEffectiveProfileHeader); got != helpers.HLS_PROFILE_REMUX {
		t.Fatalf("effective profile = %q, want remux", got)
	}

	wantAssetQuery := fmt.Sprintf("?audio_track=0&playback_session=%s&start=0&video_codecs=hevc", testPlaybackSessionID)
	segment := helpers.HLS_SEGMENT_FILENAME_PREFIX + "0" + helpers.HLS_SEGMENT_FILENAME_SUFFIX
	body := recorder.Body.String()
	if !strings.Contains(body, helpers.HLS_INIT_FILENAME+wantAssetQuery) || !strings.Contains(body, segment+wantAssetQuery) {
		t.Fatalf("asset URLs do not carry video_codecs: %s", body)
	}

	segmentURL := fmt.Sprintf("/api/movies/%d/hls/%s/%s%s", movieID, helpers.HLS_PROFILE_REMUX, segment, wantAssetQuery)
	segmentRequest := httptest.NewRequest(http.MethodGet, segmentURL, nil)
	serveOpenAPIExchange(t, handler, "hlsSegment", segmentRequest, http.StatusOK)

	// The H.264-only key names a different session.
	withoutCodecs := strings.Replace(segmentURL, "&video_codecs=hevc", "", 1)
	missRecorder := httptest.NewRecorder()
	handler.ServeHTTP(missRecorder, httptest.NewRequest(http.MethodGet, withoutCodecs, nil))
	must.Status(t, missRecorder, http.StatusNotFound)
}

func TestHLSSegment_ResumesPausedThrottle(t *testing.T) {
	app := setupTestApp(t)
	throttle, signals, dir := newStartedTestThrottle(t)
	writeLiveHLSPlaylist(t, dir, uniformSegments(50, 4)...)
	err := os.WriteFile(filepath.Join(dir, hlsSegmentFilename(49)), []byte("segment"), 0o644)
	must.NoErr(t, err, "write segment")

	throttle.check()
	assertSignals(t, "paused before the request", signals.got(), syscall.SIGSTOP)

	audioTrack := 0
	key := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID}, 7)
	app.HLS.sessions.SetDefault(key, &HLSSession{
		Media:           movieRef(5),
		FileID:          5,
		OwnerUserID:     7,
		PlaybackSession: testPlaybackSessionID,
		TempDir:         dir,
		throttle:        throttle,
	})

	url := fmt.Sprintf("/api/movies/5/hls/%s/segment_49.m4s?audio_track=0&playback_session=%s&start=0", helpers.HLS_PROFILE_720P_3MBPS, testPlaybackSessionID)
	w := serveAs(t, app, 7, http.MethodGet, url, "")
	must.Status(t, w, http.StatusOK)
	must.Eq(t, "served", throttle.served.Load(), int64(49))
	assertSignals(t, "resumed by the request", signals.got(), syscall.SIGSTOP, syscall.SIGCONT)
}

func TestHLSSegment_ResumesPausedThrottleBeforeWaiting(t *testing.T) {
	app := setupTestApp(t)
	dir := t.TempDir()
	writeLiveHLSPlaylist(t, dir, uniformSegments(50, 4)...)
	target := filepath.Join(dir, hlsSegmentFilename(60))

	// FFmpeg "writes" the sought segment only once it is resumed.
	throttle := newHLSThrottle(dir, nil)
	signals := &recordedSignals{}
	throttle.start(func(sig os.Signal) error {
		if sig == syscall.SIGCONT {
			err := os.WriteFile(target, []byte("segment"), 0o644)
			if err != nil {
				return err
			}
		}
		return signals.send(sig)
	}, nil)
	throttle.check()
	assertSignals(t, "paused before the request", signals.got(), syscall.SIGSTOP)

	audioTrack := 0
	key := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID}, 7)
	app.HLS.sessions.SetDefault(key, &HLSSession{
		Media:           movieRef(5),
		FileID:          5,
		OwnerUserID:     7,
		PlaybackSession: testPlaybackSessionID,
		TempDir:         dir,
		throttle:        throttle,
	})

	// An in-session seek past the output: without the resume the request
	// would poll a stopped FFmpeg for the whole segment wait.
	started := time.Now()
	url := fmt.Sprintf("/api/movies/5/hls/%s/segment_60.m4s?audio_track=0&playback_session=%s&start=0", helpers.HLS_PROFILE_720P_3MBPS, testPlaybackSessionID)
	w := serveAs(t, app, 7, http.MethodGet, url, "")
	must.Status(t, w, http.StatusOK)
	elapsed := time.Since(started)
	if elapsed > 5*time.Second {
		t.Fatalf("segment served after %v", elapsed)
	}
	assertSignals(t, "resumed by the request", signals.got(), syscall.SIGSTOP, syscall.SIGCONT)
}

func TestHLSManifest_DolbyInitBeforePublication(t *testing.T) {
	bad := hlsRunPlan(fmp4testutil.Fixture{SafeVideo: true, Segments: helpers.HLS_REMUX_PREVALIDATE_SEGMENTS})
	for _, tc := range []struct {
		name                  string
		cached, validFallback bool
	}{
		{"zero start", false, true}, {"cached safe resume", true, true}, {"invalid fallback", true, false}, {"uncached invalid fallback", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := setupTestApp(t)
			app.HLS.cpuLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, 1)
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
			handler := authenticatedRouter(t, app, 42)
			fake := &fakeFFmpeg{}
			app.FFmpeg = fake
			start := 0
			plans := []fakeFFmpegRunPlan{}
			if tc.cached {
				plans = append(plans, hlsRunPlan(safeRemuxFixture))
				start = 3
			}
			plans = append(plans, bad)
			fallback := bad
			if tc.validFallback {
				fallback = hlsRunPlan(transcodeFixture)
			}
			fake.plans = append(plans, fallback)
			get := func(file string, sec int, status int) *httptest.ResponseRecorder {
				path := fmt.Sprintf("/api/movies/%d/hls/remux/%s?audio_track=0&audio_codec=eac3&audio_channels=6&playback_session=%s&start=%d", movieID, file, testPlaybackSessionID, sec)
				op := "hlsSegment"
				if file == helpers.HLS_PLAYLIST_FILENAME {
					op = "hlsManifest"
				}
				return serveOpenAPIExchange(t, handler, op, httptest.NewRequest(http.MethodGet, path, nil), status)
			}
			if tc.cached {
				get(helpers.HLS_PLAYLIST_FILENAME, 24, http.StatusOK)
			}
			if tc.validFallback {
				resp := get(helpers.HLS_PLAYLIST_FILENAME, start, http.StatusOK)
				must.Eq(t, "effective profile", resp.Header().Get("X-Igloo-Effective-Profile"), helpers.HLS_PROFILE_1080P_4MBPS)
				get(helpers.HLS_INIT_FILENAME, start, http.StatusOK)
			} else {
				resp := get(helpers.HLS_PLAYLIST_FILENAME, start, http.StatusInternalServerError)
				if !strings.Contains(resp.Body.String(), "failed to prepare HLS media") || strings.Contains(resp.Body.String(), "stsd") {
					t.Fatal(resp.Body.String())
				}
				get(helpers.HLS_INIT_FILENAME, start, http.StatusNotFound)
				get(hlsSegmentFilename(0), start, http.StatusNotFound)
			}
			calls := fake.Calls()
			must.Eq(t, "attempts", len(calls), len(fake.plans))
			// A replaced session's output is deleted in the background.
			scannertest.WaitForGroup(t, app.Wait, 10*time.Second, "the session teardown")
			for i, call := range calls {
				if i == len(calls)-1 && tc.validFallback {
					continue
				}
				_, err := os.Stat(call.OutDir)
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("attempt %d directory not removed: %v", i, err)
				}
			}
			release := holdHLSTranscodePermit(t, app, hlsTranscodePoolCPU)
			release()
			verdict, err := app.Queries.GetRemuxSafetyVerdict(context.Background(), database.GetRemuxSafetyVerdictParams{MovieID: movieID, StreamIndex: 0})
			if tc.cached {
				must.NoErr(t, err)
				must.Eq(t, "safe verdict retained", verdict.Safe, true)
			} else if !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("audio failure stored video verdict: %+v, %v", verdict, err)
			}
		})
	}
}
