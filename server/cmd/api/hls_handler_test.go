package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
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

	"github.com/go-chi/chi/v5"
)

func TestIsAllowedHLSFilename(t *testing.T) {
	tests := []struct {
		name string
		ok   bool
	}{
		{"init.mp4", true},
		{"segment_0.m4s", true},
		{"segment_999.m4s", true},
		{"segment_.m4s", false},
		{"segment_abc.m4s", false},
		{"other.mp4", false},
		{"../escape.m4s", false},
		{"bad_name.m4s", false},
		// temp_file writes segments under .tmp names before the rename; a
		// request must never be able to read one mid-write.
		{"segment_0.m4s.tmp", false},
		{"init.mp4.tmp", false},
		// Larger than int64 max: index must stay representable as int64.
		{"segment_18446744073709551615.m4s", false},
	}
	for _, tt := range tests {
		got := isAllowedHLSFilename(tt.name)
		if got != tt.ok {
			t.Errorf("isAllowedHLSFilename(%q) = %v, want %v", tt.name, got, tt.ok)
		}
	}
}

func TestWriteHLSSessionError(t *testing.T) {
	tests := []struct {
		name           string
		err            error
		wantStatus     int
		wantRetryAfter string
		wantBody       string
	}{
		{
			name:       "a missing movie is not found",
			err:        &hlsMediaNotFoundError{Media: movieRef(7)},
			wantStatus: http.StatusNotFound,
			wantBody:   "movie not found",
		},
		{
			name:       "a missing session is not found",
			err:        errHLSSessionNotFound,
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "a session that produced nothing is not found",
			err:        errHLSSessionEmpty,
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "a failed session is a server error",
			err:        fmt.Errorf("%w: ffmpeg died", errHLSSessionFailed),
			wantStatus: http.StatusInternalServerError,
			wantBody:   "failed to prepare HLS media",
		},
		{
			name:           "a full transcode pool is retryable",
			err:            &hlsTranscodeCapacityError{MaxActive: 2},
			wantStatus:     http.StatusServiceUnavailable,
			wantRetryAfter: "5",
		},
		{
			name:           "a user at their session cap is retryable",
			err:            &hlsPersonalSessionCapacityError{MaxActive: 3},
			wantStatus:     http.StatusServiceUnavailable,
			wantRetryAfter: "5",
		},
		{
			name:           "a full transcode disk is retryable",
			err:            &hlsStorageCapacityError{FreeBytes: 1024, RequiredBytes: 2 << 30},
			wantStatus:     http.StatusServiceUnavailable,
			wantRetryAfter: "5",
		},
		{
			// The session is healthy, so the client should come back sooner than
			// it would for a capacity refusal.
			name:           "a playlist that is not published yet retries sooner",
			err:            errHLSPlaylistNotReady,
			wantStatus:     http.StatusServiceUnavailable,
			wantRetryAfter: "1",
		},
		{
			name:       "an invalid audio selection is a bad request",
			err:        &hlsInvalidAudioSelectionError{Media: movieRef(7), PublicMessage: "audio_track is out of range"},
			wantStatus: http.StatusBadRequest,
			wantBody:   "audio_track is out of range",
		},
		{
			name:       "unusable stored metadata is unprocessable",
			err:        &hlsMediaMetadataError{Media: movieRef(7), Reason: "SQL detail"},
			wantStatus: http.StatusUnprocessableEntity,
			wantBody:   "stored media metadata is unusable",
		},
		{
			name:       "missing audio channel metadata is unprocessable",
			err:        &hlsAudioMetadataError{Media: movieRef(7), AudioTrack: 0},
			wantStatus: http.StatusUnprocessableEntity,
			wantBody:   "stored audio metadata is unusable for the requested profile",
		},
		{
			// Retrying cannot install an encoder, so this must not share the
			// retryable 503 contract.
			name:       "a missing audio encoder is a non-retryable server error",
			err:        &hlsAudioEncoderUnavailableError{Encoder: "eac3"},
			wantStatus: http.StatusInternalServerError,
			wantBody:   "requested audio codec is unavailable on this server",
		},
		{
			name:       "unexpected failures are sanitized server errors",
			err:        errors.New("open /private/movies/example.mkv: permission denied"),
			wantStatus: http.StatusInternalServerError,
			wantBody:   internalServerErrorMessage,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			writeHLSSessionError(recorder, tt.err)

			must.Eq(t, "status", recorder.Code, tt.wantStatus)
			if got := recorder.Header().Get("Retry-After"); got != tt.wantRetryAfter {
				t.Fatalf("Retry-After = %q, want %q", got, tt.wantRetryAfter)
			}
			wantBody := tt.wantBody
			if wantBody == "" {
				wantBody = tt.err.Error()
			}
			if !strings.Contains(recorder.Body.String(), wantBody) {
				t.Fatalf("body = %s, want it to carry %q", recorder.Body.String(), wantBody)
			}
			if strings.Contains(recorder.Body.String(), "/private/") {
				t.Fatalf("body leaked an internal path: %s", recorder.Body.String())
			}
		})
	}
}

func TestParseHLSParams(t *testing.T) {
	const validQuery = "playback_session=" + testPlaybackSessionID + "&start=40"

	router := chi.NewRouter()
	router.Get("/api/movies/{id}/hls/{profile}/playlist.m3u8", func(w http.ResponseWriter, r *http.Request) {
		params, ok := parseHLSParams(w, r, mediaKindMovie)
		if !ok {
			return
		}
		audioTrack := "none"
		if params.AudioTrack != nil {
			audioTrack = strconv.Itoa(*params.AudioTrack)
		}
		fmt.Fprintf(w, "%d|%s|%s|%d|%s|%s|%s",
			params.Media.ID, params.Profile, params.PlaybackSession, params.StartSec, audioTrack, params.Reload,
			hlsAudioModeKey(params.AudioProfile))
		if params.VideoCodecs.HEVC {
			fmt.Fprint(w, "|hevc")
		}
	})

	tests := []struct {
		name       string
		target     string
		wantStatus int
		wantBody   string
	}{
		{
			name:       "accepts a full request",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_track=2&reload=9",
			wantStatus: http.StatusOK,
			wantBody:   "7|720p_3mbps|" + testPlaybackSessionID + "|40|2|9|legacy",
		},
		{
			// An absent audio_track stays nil so the cache key can distinguish
			// "no audio selected" from track 0.
			name:       "omitted audio_track stays unset",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery,
			wantStatus: http.StatusOK,
			wantBody:   "7|720p_3mbps|" + testPlaybackSessionID + "|40|none||legacy",
		},
		{
			name:       "parses explicit ac3 stereo",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=ac3&audio_channels=2",
			wantStatus: http.StatusOK,
			wantBody:   "7|720p_3mbps|" + testPlaybackSessionID + "|40|none||explicit:ac3:2",
		},
		{
			name:       "parses explicit ac3 surround",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=ac3&audio_channels=6",
			wantStatus: http.StatusOK,
			wantBody:   "7|720p_3mbps|" + testPlaybackSessionID + "|40|none||explicit:ac3:6",
		},
		{
			name:       "parses explicit eac3 stereo",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=eac3&audio_channels=2",
			wantStatus: http.StatusOK,
			wantBody:   "7|720p_3mbps|" + testPlaybackSessionID + "|40|none||explicit:eac3:2",
		},
		{
			name:       "parses explicit eac3 surround",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=eac3&audio_channels=6",
			wantStatus: http.StatusOK,
			wantBody:   "7|720p_3mbps|" + testPlaybackSessionID + "|40|none||explicit:eac3:6",
		},
		{
			// AAC output is legacy-only behavior; it is never a valid explicit
			// request.
			name:       "rejects aac as an explicit codec",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=aac&audio_channels=2",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid audio_codec",
		},
		{
			name:       "rejects audio_codec without audio_channels",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=ac3",
			wantStatus: http.StatusBadRequest,
			wantBody:   "audio_codec and audio_channels must be provided together",
		},
		{
			name:       "rejects audio_channels without audio_codec",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_channels=6",
			wantStatus: http.StatusBadRequest,
			wantBody:   "audio_codec and audio_channels must be provided together",
		},
		{
			name:       "rejects an unknown audio_codec",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=opus&audio_channels=6",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid audio_codec",
		},
		{
			// An empty explicit value is present but invalid; it must not be
			// silently normalized to legacy mode.
			name:       "rejects an empty audio_codec",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=&audio_channels=6",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid audio_codec",
		},
		{
			name:       "rejects a non-numeric audio_channels",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=ac3&audio_channels=six",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid audio_channels",
		},
		{
			name:       "rejects an unsupported audio_channels count",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_codec=ac3&audio_channels=8",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid audio_channels",
		},
		{
			name:       "parses video_codecs",
			target:     "/api/movies/7/hls/remux/playlist.m3u8?" + validQuery + "&video_codecs=hevc",
			wantStatus: http.StatusOK,
			wantBody:   "7|remux|" + testPlaybackSessionID + "|40|none||legacy|hevc",
		},
		{
			// H.264 is implied; naming it is as invalid as any unknown codec.
			name:       "rejects h264 in video_codecs",
			target:     "/api/movies/7/hls/remux/playlist.m3u8?" + validQuery + "&video_codecs=h264",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid video_codecs",
		},
		{
			name:       "rejects an empty video_codecs",
			target:     "/api/movies/7/hls/remux/playlist.m3u8?" + validQuery + "&video_codecs=",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid video_codecs",
		},
		{
			name:       "rejects a non-numeric movie id",
			target:     "/api/movies/abc/hls/720p_3mbps/playlist.m3u8?" + validQuery,
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid movie id",
		},
		{
			name:       "rejects a zero movie id",
			target:     "/api/movies/0/hls/720p_3mbps/playlist.m3u8?" + validQuery,
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid movie id",
		},
		{
			name:       "rejects an unknown quality profile",
			target:     "/api/movies/7/hls/junk/playlist.m3u8?" + validQuery,
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid quality profile",
		},
		{
			name:       "rejects a missing playback_session",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?start=40",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid playback_session",
		},
		{
			name:       "rejects a playback_session that is not a UUID",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?playback_session=not-a-uuid&start=40",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid playback_session",
		},
		{
			// start keys the session cache, so an absent one would silently
			// collapse every seek window onto the same session.
			name:       "rejects a missing start",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?playback_session=" + testPlaybackSessionID,
			wantStatus: http.StatusBadRequest,
			wantBody:   "start parameter is required",
		},
		{
			name:       "rejects a negative start",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?playback_session=" + testPlaybackSessionID + "&start=-1",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid start parameter",
		},
		{
			name:       "rejects a non-numeric start",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?playback_session=" + testPlaybackSessionID + "&start=abc",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid start parameter",
		},
		{
			name:       "rejects a negative audio_track",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_track=-1",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid audio_track",
		},
		{
			name:       "rejects a non-numeric audio_track",
			target:     "/api/movies/7/hls/720p_3mbps/playlist.m3u8?" + validQuery + "&audio_track=x",
			wantStatus: http.StatusBadRequest,
			wantBody:   "invalid audio_track",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, tt.target, nil))

			if recorder.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", recorder.Code, tt.wantStatus, recorder.Body.String())
			}
			if !strings.Contains(recorder.Body.String(), tt.wantBody) {
				t.Fatalf("body = %s, want it to contain %q", recorder.Body.String(), tt.wantBody)
			}
		})
	}
}

func TestSessionPlaylistDurationSec(t *testing.T) {
	tests := []struct {
		name    string
		session *HLSSession
		want    float64
	}{
		{
			name:    "nil session",
			session: nil,
			want:    0,
		},
		{
			name: "full session keeps total duration",
			session: &HLSSession{
				DurationSec: 7200,
				StartSec:    0,
			},
			want: 7200,
		},
		{
			name: "rebased session uses remaining duration",
			session: &HLSSession{
				DurationSec: 7200,
				StartSec:    6591,
			},
			want: 609,
		},
		{
			name: "start beyond duration clamps to zero",
			session: &HLSSession{
				DurationSec: 10,
				StartSec:    20,
			},
			want: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sessionPlaylistDurationSec(tt.session)
			must.Eq(t, "sessionPlaylistDurationSec()", got, tt.want)
		})
	}
}

// seedReadyInitSegment writes the files that make init.mp4 count as complete
// for a bare test session: the init file itself and the segment_0 FFmpeg only
// opens after closing it.
func seedReadyInitSegment(t *testing.T, dir string) {
	t.Helper()
	err := writeReadyInitSegment(dir)
	must.NoErr(t, err)
}

// writeReadyInitSegment is seedReadyInitSegment for goroutines, which must not
// fail the test themselves.
func writeReadyInitSegment(dir string) error {
	for _, name := range []string{
		helpers.HLS_INIT_FILENAME,
		helpers.HLS_SEGMENT_FILENAME_PREFIX + "0" + helpers.HLS_SEGMENT_FILENAME_SUFFIX,
	} {
		err := os.WriteFile(filepath.Join(dir, name), []byte("bytes"), 0o644)
		if err != nil {
			return fmt.Errorf("seed %s: %w", name, err)
		}
	}
	return nil
}

func TestBuildHLSPlaylistBody(t *testing.T) {
	t.Run("synthesizes a transcode playlist and rewrites its URLs", func(t *testing.T) {
		session := &HLSSession{DurationSec: 12, CopyVideo: false, TempDir: t.TempDir()}
		seedReadyInitSegment(t, session.TempDir)
		generated, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "?audio_track=0")
		must.NoErr(t, err, "unexpected error")
		if !strings.Contains(generated, "segment_0.m4s?audio_track=0") {
			t.Fatalf("generated playlist did not include rewritten segment URL: %s", generated)
		}

		session.FinalPlaylist = "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:4,\nsegment_0.m4s\n"
		finalized, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "?audio_track=1")
		must.NoErr(t, err, "unexpected error")
		if !strings.Contains(finalized, "/api/hls/init.mp4?audio_track=1") {
			t.Fatalf("final playlist did not rewrite init URL: %s", finalized)
		}
		if !strings.Contains(finalized, "/api/hls/segment_0.m4s?audio_track=1") {
			t.Fatalf("final playlist did not rewrite segment URL: %s", finalized)
		}
	})

	// A copy-video session's segments split on source keyframes, so the playlist
	// has to come from FFmpeg. Synthesizing one advertises durations FFmpeg never
	// produced and segments that will never exist (audit H1/H2).
	t.Run("copy-video serves FFmpeg's own playlist", func(t *testing.T) {
		tempDir := t.TempDir()
		livePlaylist := "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:10\n" +
			"#EXT-X-PLAYLIST-TYPE:EVENT\n#EXT-X-MAP:URI=\"init.mp4\"\n" +
			"#EXTINF:8.466792,\nsegment_0.m4s\n#EXTINF:6.006000,\nsegment_1.m4s\n"

		writeErr := os.WriteFile(filepath.Join(tempDir, helpers.HLS_PLAYLIST_FILENAME), []byte(livePlaylist), 0o644)
		must.NoErr(t, writeErr, "failed to seed playlist")

		session := &HLSSession{DurationSec: 600, CopyVideo: true, TempDir: tempDir}

		playlist, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "?start=0")
		must.NoErr(t, err, "unexpected error")

		if !strings.Contains(playlist, "#EXTINF:8.466792,") {
			t.Fatalf("real segment duration was not preserved: %s", playlist)
		}
		if strings.Contains(playlist, "#EXTINF:4.000000,") {
			t.Fatalf("playlist still contains synthesized 4s durations: %s", playlist)
		}
		if strings.Count(playlist, ".m4s?start=0") != 2 {
			t.Fatalf("expected exactly the two real segments, got: %s", playlist)
		}
		if strings.Contains(playlist, "#EXT-X-ENDLIST") {
			t.Fatalf("a still-encoding session must not be advertised as complete: %s", playlist)
		}
		if !strings.HasPrefix(playlist, "#EXTM3U\n"+hlsStartAtBeginningTag+"\n") {
			t.Fatalf("a live playlist must start players at its first segment: %s", playlist)
		}
	})

	// Without a published playlist the request must not fall back to a synthesized
	// one; it retries instead.
	t.Run("copy-video without a playlist yet is retryable", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, CopyVideo: true, TempDir: t.TempDir()}

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		_, err := buildHLSPlaylistBody(ctx, session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected the abandoned request to stop waiting, got %v", err)
		}
	})

	// A copy-video session that exits cleanly without output must 404 rather than
	// hand back a playlist describing segments that do not exist.
	t.Run("copy-video that exited without a playlist reports an empty session", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, CopyVideo: true, TempDir: t.TempDir()}
		session.Exited = true

		_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, errHLSSessionEmpty) {
			t.Fatalf("expected an empty-session error, got %v", err)
		}
	})

	// onExit publishes FinalPlaylist before it marks the session exited, so a
	// session that finishes mid-request still serves its real playlist.
	t.Run("copy-video prefers a published final playlist", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, CopyVideo: true, TempDir: t.TempDir()}
		session.FinalPlaylist = "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n" +
			"#EXTINF:8.466792,\nsegment_0.m4s\n#EXT-X-ENDLIST\n"

		playlist, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "?start=0")
		must.NoErr(t, err, "unexpected error")
		if !strings.Contains(playlist, "/api/hls/init.mp4?start=0") {
			t.Fatalf("final playlist did not rewrite init URL: %s", playlist)
		}
		// A VOD playlist already starts at its beginning.
		if strings.Contains(playlist, "#EXT-X-START") {
			t.Fatalf("a final playlist needs no start tag: %s", playlist)
		}
		if !strings.Contains(playlist, "/api/hls/segment_0.m4s?start=0") {
			t.Fatalf("final playlist did not rewrite segment URL: %s", playlist)
		}
	})

	t.Run("copy-video that exited with an error reports a failed session", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, CopyVideo: true, TempDir: t.TempDir()}
		session.Exited = true
		session.ExitErr = errors.New("ffmpeg exited 1")

		_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, errHLSSessionFailed) {
			t.Fatalf("expected a failed-session error, got %v", err)
		}
	})

	// A stop kills FFmpeg before it may have written playlist.m3u8; that is a
	// lost session, which clients rebase on, not a failed one.
	t.Run("a stopped session reports a lost session", func(t *testing.T) {
		for _, copyVideo := range []bool{true, false} {
			session := &HLSSession{DurationSec: 600, CopyVideo: copyVideo, TempDir: t.TempDir()}
			session.Exited = true
			session.ExitErr = errors.New("signal: killed")
			session.ExpectedStop = true

			_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
			if !errors.Is(err, errHLSSessionNotFound) {
				t.Fatalf("copy video %v: expected a session-not-found error, got %v", copyVideo, err)
			}
		}
	})

	// The live playlist file outlives the process that was appending to it. It
	// has no ENDLIST, so serving it to a dead session leaves the client
	// reloading a playlist that will never grow while playback sits stalled
	// with no error reported.
	t.Run("copy-video that died does not serve its unterminated live playlist", func(t *testing.T) {
		tempDir := t.TempDir()
		live := "#EXTM3U\n#EXT-X-PLAYLIST-TYPE:EVENT\n#EXT-X-MAP:URI=\"init.mp4\"\n" +
			"#EXTINF:4.000000,\nsegment_0.m4s\n"
		writeErr := os.WriteFile(filepath.Join(tempDir, helpers.HLS_PLAYLIST_FILENAME), []byte(live), 0o644)
		must.NoErr(t, writeErr, "failed to write live playlist")

		session := &HLSSession{DurationSec: 600, CopyVideo: true, TempDir: tempDir}
		session.Exited = true
		session.ExitErr = errors.New("ffmpeg exited 1")

		_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, errHLSSessionFailed) {
			t.Fatalf("expected a failed-session error, got %v", err)
		}
	})

	// Synthesizing describes output FFmpeg has not produced yet, which is only
	// true while it is still running. A dead transcode used to be handed back a
	// complete playlist, so the client discovered the failure only by waiting
	// out every segment request in turn.
	t.Run("transcode that exited with an error reports a failed session", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, TempDir: t.TempDir()}
		session.Exited = true
		session.ExitErr = errors.New("ffmpeg exited 1")

		_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, errHLSSessionFailed) {
			t.Fatalf("expected a failed-session error, got %v", err)
		}
	})

	t.Run("transcode that exited without a playlist reports an empty session", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, TempDir: t.TempDir()}
		session.Exited = true

		_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, errHLSSessionEmpty) {
			t.Fatalf("expected an empty-session error, got %v", err)
		}
	})

	t.Run("running transcode still gets a synthesized playlist", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, TempDir: t.TempDir()}
		seedReadyInitSegment(t, session.TempDir)

		playlist, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "?start=0")
		must.NoErr(t, err, "unexpected error")
		if !strings.Contains(playlist, "/api/hls/segment_0.m4s?start=0") {
			t.Fatalf("synthesized playlist missing segment URL: %s", playlist)
		}
	})

	// A synthesized playlist only describes real output once FFmpeg has
	// started producing it. Answering before the init segment exists handed a
	// transcode whose encoder died during startup a complete playlist followed
	// by 500s on init.mp4, which no client recovers from.
	t.Run("transcode without an init segment yet is retryable", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, TempDir: t.TempDir()}

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		_, err := buildHLSPlaylistBody(ctx, session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected the abandoned request to stop waiting, got %v", err)
		}
	})

	t.Run("transcode that dies during startup reports a failed session", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, TempDir: t.TempDir()}

		go func() {
			time.Sleep(50 * time.Millisecond)
			session.ExitMu.Lock()
			session.Exited = true
			session.ExitErr = errors.New("ffmpeg exited 1")
			session.ExitMu.Unlock()
		}()

		_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, errHLSSessionFailed) {
			t.Fatalf("expected a failed-session error, got %v", err)
		}
	})

	t.Run("transcode serves the playlist as soon as the init segment is ready", func(t *testing.T) {
		session := &HLSSession{DurationSec: 600, TempDir: t.TempDir()}

		seeded := make(chan error, 1)
		go func() {
			time.Sleep(50 * time.Millisecond)
			seeded <- writeReadyInitSegment(session.TempDir)
		}()

		playlist, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "?start=0")
		must.NoErr(t, err, "unexpected error")
		seedErr := <-seeded
		must.NoErr(t, seedErr)
		if !strings.Contains(playlist, "/api/hls/segment_0.m4s?start=0") {
			t.Fatalf("late playlist was not served: %s", playlist)
		}
	})

	// The session's frame rate sizes the playlist: a 40.005 s transcode at
	// 24 fps ends on its 960th frame, so FFmpeg writes ten segments, not the
	// eleven that ceil(duration / 4) would list.
	t.Run("transcode playlist stops at the last video frame", func(t *testing.T) {
		session := &HLSSession{DurationSec: 40.005, SourceFrameRate: 24, TempDir: t.TempDir()}
		seedReadyInitSegment(t, session.TempDir)

		playlist, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		must.NoErr(t, err, "unexpected error")
		if got := strings.Count(playlist, "#EXTINF:"); got != 10 {
			t.Fatalf("segment count = %d, want 10:\n%s", got, playlist)
		}
		if strings.Contains(playlist, "segment_10.m4s") {
			t.Fatalf("playlist lists a segment FFmpeg never writes:\n%s", playlist)
		}
	})

	t.Run("copy-video serves the playlist as soon as FFmpeg publishes it", func(t *testing.T) {
		tempDir := t.TempDir()
		session := &HLSSession{DurationSec: 600, CopyVideo: true, TempDir: tempDir}

		published := make(chan error, 1)
		go func() {
			time.Sleep(50 * time.Millisecond)
			livePlaylist := "#EXTM3U\n#EXT-X-TARGETDURATION:10\n#EXT-X-MAP:URI=\"init.mp4\"\n" +
				"#EXTINF:8.466792,\nsegment_0.m4s\n"
			published <- os.WriteFile(filepath.Join(tempDir, helpers.HLS_PLAYLIST_FILENAME), []byte(livePlaylist), 0o644)
		}()

		playlist, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "?start=0")
		must.NoErr(t, err, "unexpected error")
		publishErr := <-published
		must.NoErr(t, publishErr, "publish live playlist")
		if !strings.Contains(playlist, "/api/hls/segment_0.m4s?start=0") {
			t.Fatalf("late playlist was not served: %s", playlist)
		}
	})

	// A player stops at the end of a live playlist when it is told to start past
	// it, and waits a whole segment for the next one.
	t.Run("copy-video holds a resume until the output covers it", func(t *testing.T) {
		tempDir := t.TempDir()
		session := &HLSSession{DurationSec: 6000, CopyVideo: true, TempDir: tempDir, StartSec: 1790, ActualStartSec: 1780}
		publishLivePlaylist(t, tempDir, 10)

		published := make(chan error, 1)
		go func() {
			time.Sleep(50 * time.Millisecond)
			published <- writeLivePlaylist(tempDir, 10, 10, 10)
		}()

		playlist, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		must.NoErr(t, err, "unexpected error")
		publishErr := <-published
		must.NoErr(t, publishErr, "publish live playlist")
		must.Eq(t, "segments", strings.Count(playlist, "#EXTINF:"), 3)
	})

	t.Run("copy-video answers a slow resume with what there is", func(t *testing.T) {
		previousWait := hlsLivePlaylistWait
		hlsLivePlaylistWait = 50 * time.Millisecond
		t.Cleanup(func() { hlsLivePlaylistWait = previousWait })

		tempDir := t.TempDir()
		session := &HLSSession{DurationSec: 6000, CopyVideo: true, TempDir: tempDir, StartSec: 1790, ActualStartSec: 1780}
		publishLivePlaylist(t, tempDir, 10)

		playlist, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		must.NoErr(t, err, "unexpected error")
		must.Eq(t, "segments", strings.Count(playlist, "#EXTINF:"), 1)
	})

	// A session that seeks past the end of a stream exits cleanly having written
	// one empty segment, which FFmpeg declares as `#EXTINF:0.000000` under an
	// invalid `#EXT-X-TARGETDURATION:0`. Serving that would be a valid-looking
	// manifest for unplayable media.
	t.Run("copy-video rejects a degenerate zero-duration playlist", func(t *testing.T) {
		tempDir := t.TempDir()
		degenerate := "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:0\n" +
			"#EXT-X-PLAYLIST-TYPE:EVENT\n#EXT-X-MAP:URI=\"init.mp4\"\n" +
			"#EXTINF:0.000000,\nsegment_0.m4s\n#EXT-X-ENDLIST\n"

		writeErr := os.WriteFile(filepath.Join(tempDir, helpers.HLS_PLAYLIST_FILENAME), []byte(degenerate), 0o644)
		must.NoErr(t, writeErr, "failed to seed playlist")

		session := &HLSSession{DurationSec: 30, CopyVideo: true, TempDir: tempDir}
		session.Exited = true

		_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, errHLSSessionEmpty) {
			t.Fatalf("expected an empty session to be reported as producing nothing, got %v", err)
		}
	})

	// The same past-the-end exit exists for transcodes: onExit publishes whatever
	// FFmpeg wrote, so a finalized playlist can still describe nothing playable.
	t.Run("transcode rejects a degenerate zero-duration final playlist", func(t *testing.T) {
		session := &HLSSession{DurationSec: 30, CopyVideo: false, TempDir: t.TempDir()}
		session.FinalPlaylist = "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:0\n" +
			"#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:0.000000,\nsegment_0.m4s\n#EXT-X-ENDLIST\n"
		session.Exited = true

		_, err := buildHLSPlaylistBody(t.Context(), session, session.DurationSec, "/api/hls/", "")
		if !errors.Is(err, errHLSSessionEmpty) {
			t.Fatalf("expected an unplayable final playlist to be reported as empty, got %v", err)
		}
	})
}

func livePlaylist(durations ...float64) string {
	var playlist strings.Builder
	playlist.WriteString("#EXTM3U\n#EXT-X-PLAYLIST-TYPE:EVENT\n#EXT-X-MAP:URI=\"init.mp4\"\n")
	for index, duration := range durations {
		fmt.Fprintf(&playlist, "#EXTINF:%f,\nsegment_%d.m4s\n", duration, index)
	}
	return playlist.String()
}

func writeLivePlaylist(tempDir string, durations ...float64) error {
	return os.WriteFile(filepath.Join(tempDir, helpers.HLS_PLAYLIST_FILENAME), []byte(livePlaylist(durations...)), 0o644)
}

func publishLivePlaylist(t *testing.T, tempDir string, durations ...float64) {
	t.Helper()
	err := writeLivePlaylist(tempDir, durations...)
	must.NoErr(t, err, "publish live playlist")
}

// The client plays from 10 s past the requested start, which lies as much
// further into the output as the copy landed early.
func TestCoversResume(t *testing.T) {
	tests := []struct {
		name      string
		startSec  float64
		actualSec float64
		durations []float64
		want      bool
	}{
		{"the beginning needs one segment", 0, 0, []float64{4}, true},
		{"one segment ends before the position", 1790, 1790, []float64{4}, false},
		{"a player would run dry before its next reload", 1790, 1790, []float64{4, 4, 4}, false},
		{"covered with a segment to spare", 1790, 1790, []float64{4, 4, 4, 4}, true},
		{"an early landing needs more", 1790, 1781.5, []float64{4, 4, 4, 4}, false},
		{"covered from an early landing", 1790, 1781.5, []float64{4, 4, 4, 4, 4, 4}, true},
		{"the longest segment sets the reload", 1790, 1790, []float64{4, 10}, false},
		{"an unmeasured landing counts as on time", 1790, -1, []float64{4, 4, 4, 4}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			session := &HLSSession{CopyVideo: true, StartSec: tt.startSec, ActualStartSec: tt.actualSec}
			must.Eq(t, "covers", coversResume(session, livePlaylist(tt.durations...)), tt.want)
		})
	}
}

func TestServeReadyHLSSegment(t *testing.T) {
	tempDir := t.TempDir()
	filename := helpers.HLS_SEGMENT_FILENAME_PREFIX + "0" + helpers.HLS_SEGMENT_FILENAME_SUFFIX
	payload := []byte("segment payload")
	err := os.WriteFile(filepath.Join(tempDir, filename), payload, 0o600)
	must.NoErr(t, err, "write segment")
	// A segment is judged by its own final name, so no successor file is
	// needed for it to serve.
	session := &HLSSession{TempDir: tempDir}

	t.Run("failed audio compensation blocks even completed segments", func(t *testing.T) {
		failed := &HLSSession{TempDir: tempDir, Exited: true, ExitErr: ffmpeg.ErrHLSAudioCompensation}
		w := httptest.NewRecorder()
		serveReadyHLSSegment(w, httptest.NewRequest(http.MethodGet, "/segment", nil), failed, filename)
		must.Status(t, w, http.StatusInternalServerError)
		if strings.Contains(w.Body.String(), failed.ExitErr.Error()) {
			t.Fatal("internal audio error exposed")
		}
	})

	t.Run("serves completed segment with shared headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/segment", nil)
		w := httptest.NewRecorder()
		serveReadyHLSSegment(w, req, session, filename)

		must.Status(t, w, http.StatusOK)
		if got := w.Header().Get("Content-Type"); got != mp4ContentType {
			t.Fatalf("Content-Type = %q, want %q", got, mp4ContentType)
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}
		if w.Body.String() != "segment payload" {
			t.Fatalf("body = %q, want segment payload", w.Body.String())
		}
	})

	t.Run("serves a requested byte range", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/segment", nil)
		req.Header.Set("Range", "bytes=0-6")
		w := httptest.NewRecorder()
		serveReadyHLSSegment(w, req, session, filename)

		must.Status(t, w, http.StatusPartialContent)
		if got := w.Header().Get("Accept-Ranges"); got != "bytes" {
			t.Fatalf("Accept-Ranges = %q, want bytes", got)
		}
		wantContentRange := fmt.Sprintf("bytes 0-6/%d", len(payload))
		if got := w.Header().Get("Content-Range"); got != wantContentRange {
			t.Fatalf("Content-Range = %q, want %q", got, wantContentRange)
		}
		if w.Body.String() != "segment" {
			t.Fatalf("body = %q, want segment", w.Body.String())
		}
	})

	t.Run("rejects an unsatisfiable byte range", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/segment", nil)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", len(payload)))
		w := httptest.NewRecorder()
		serveReadyHLSSegment(w, req, session, filename)

		must.Status(t, w, http.StatusRequestedRangeNotSatisfiable)
		wantContentRange := fmt.Sprintf("bytes */%d", len(payload))
		if got := w.Header().Get("Content-Range"); got != wantContentRange {
			t.Fatalf("Content-Range = %q, want %q", got, wantContentRange)
		}
	})

	t.Run("an open descriptor survives concurrent session cleanup", func(t *testing.T) {
		tempDir := t.TempDir()
		filename := helpers.HLS_SEGMENT_FILENAME_PREFIX + "0" + helpers.HLS_SEGMENT_FILENAME_SUFFIX
		path := filepath.Join(tempDir, filename)
		payload := []byte("pinned segment")
		if err := os.WriteFile(path, payload, 0o600); err != nil {
			t.Fatalf("write segment: %v", err)
		}

		file, err := os.Open(path)
		must.NoErr(t, err, "open segment")
		info, err := file.Stat()
		if err != nil {
			_ = file.Close()
			t.Fatalf("stat segment: %v", err)
		}

		cleanupHLSSession(&HLSSession{TempDir: tempDir})
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			_ = file.Close()
			t.Fatalf("segment still exists after cleanup: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/segment", nil)
		w := httptest.NewRecorder()
		serveOpenedHLSAsset(w, req, filename, file, info)
		if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), payload) {
			t.Fatalf("pinned response = %d %q, want 200 %q", w.Code, w.Body.Bytes(), payload)
		}
	})

	t.Run("reports exited transcode before waiting", func(t *testing.T) {
		session := &HLSSession{TempDir: t.TempDir(), Exited: true, ExitErr: fmt.Errorf("ffmpeg failed")}
		req := httptest.NewRequest(http.MethodGet, "/segment", nil)
		w := httptest.NewRecorder()
		serveReadyHLSSegment(w, req, session, helpers.HLS_SEGMENT_FILENAME_PREFIX+"0"+helpers.HLS_SEGMENT_FILENAME_SUFFIX)

		must.Status(t, w, http.StatusInternalServerError)
		if !strings.Contains(w.Body.String(), "transcoding stopped") {
			t.Fatalf("body = %q, want transcode failure", w.Body.String())
		}
		if got := w.Header().Get(hlsSegmentStatusHeader); got != "" {
			t.Fatalf("%s = %q on a failed exit, want unset", hlsSegmentStatusHeader, got)
		}
	})

	// A clean exit wrote every segment it ever will. The synthesized transcode
	// playlist can still list one or two past that when the source's audio
	// outlasts its video, and the client must be able to tell that 404 from
	// the session-lost one, which it rebases on.
	t.Run("marks a segment past a clean exit as past the end", func(t *testing.T) {
		session := &HLSSession{TempDir: t.TempDir(), Exited: true}
		req := httptest.NewRequest(http.MethodGet, "/segment", nil)
		w := httptest.NewRecorder()
		serveReadyHLSSegment(w, req, session, helpers.HLS_SEGMENT_FILENAME_PREFIX+"10"+helpers.HLS_SEGMENT_FILENAME_SUFFIX)

		must.Status(t, w, http.StatusNotFound)
		if got := w.Header().Get(hlsSegmentStatusHeader); got != hlsSegmentStatusPastEnd {
			t.Fatalf("%s = %q, want %q", hlsSegmentStatusHeader, got, hlsSegmentStatusPastEnd)
		}
	})

	// A stop kills FFmpeg (so ExitErr is set) and removes the temp directory.
	// Clients rebase on a plain 404 but treat a 500 on init.mp4 as terminal,
	// and a past-end 404 as the end of the film.
	t.Run("answers a stopped session's missing segment as a lost session", func(t *testing.T) {
		for _, exitErr := range []error{fmt.Errorf("signal: killed"), nil} {
			session := &HLSSession{TempDir: t.TempDir(), Exited: true, ExitErr: exitErr, ExpectedStop: true}
			req := httptest.NewRequest(http.MethodGet, "/segment", nil)
			w := httptest.NewRecorder()
			serveReadyHLSSegment(w, req, session, helpers.HLS_SEGMENT_FILENAME_PREFIX+"3"+helpers.HLS_SEGMENT_FILENAME_SUFFIX)

			if w.Code != http.StatusNotFound {
				t.Fatalf("exit error %v: status = %d, want 404: %s", exitErr, w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), hlsSessionNotFoundMessage) {
				t.Fatalf("exit error %v: body = %q, want the session-not-found message", exitErr, w.Body.String())
			}
			if got := w.Header().Get(hlsSegmentStatusHeader); got != "" {
				t.Fatalf("exit error %v: %s = %q on a stopped session, want unset", exitErr, hlsSegmentStatusHeader, got)
			}
		}
	})

	t.Run("a segment request waiting when the session is stopped gets a 404", func(t *testing.T) {
		session := &HLSSession{TempDir: t.TempDir()}
		req := httptest.NewRequest(http.MethodGet, "/segment", nil)
		w := httptest.NewRecorder()

		done := make(chan struct{})
		go func() {
			defer close(done)
			serveReadyHLSSegment(w, req, session, helpers.HLS_SEGMENT_FILENAME_PREFIX+"40"+helpers.HLS_SEGMENT_FILENAME_SUFFIX)
		}()

		// What a stop does: mark it, kill FFmpeg (onExit records the kill),
		// remove the temp directory.
		time.Sleep(3 * hlsSegmentPoll)
		cleanupHLSSession(session)
		session.ExitMu.Lock()
		session.Exited = true
		session.ExitErr = fmt.Errorf("signal: killed")
		session.ExitMu.Unlock()

		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("segment request kept waiting on a stopped session")
		}

		must.Status(t, w, http.StatusNotFound)
	})

	// The init segment is gated on segment_0 existing, so a session that died
	// between writing the two used to satisfy neither the ready check nor the
	// exit check: the request polled for the full hlsSegmentWait and answered
	// 503, even though init.mp4 was on disk and could never change again.
	t.Run("serves a final init segment when FFmpeg died before segment_0", func(t *testing.T) {
		tempDir := t.TempDir()
		payload := []byte("init-bytes")
		writeErr := os.WriteFile(filepath.Join(tempDir, helpers.HLS_INIT_FILENAME), payload, 0o644)
		must.NoErr(t, writeErr, "failed to write init segment")

		session := &HLSSession{TempDir: tempDir, Exited: true, ExitErr: fmt.Errorf("ffmpeg failed")}
		req := httptest.NewRequest(http.MethodGet, "/init", nil)
		w := httptest.NewRecorder()

		done := make(chan struct{})
		go func() {
			defer close(done)
			serveReadyHLSSegment(w, req, session, helpers.HLS_INIT_FILENAME)
		}()

		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("init request waited on a segment a dead session will never write")
		}

		must.Status(t, w, http.StatusOK)
		if w.Body.String() != string(payload) {
			t.Fatalf("body = %q, want %q", w.Body.String(), payload)
		}
	})

	// A seek abandons the in-flight segment request. Without honouring
	// cancellation the goroutine keeps polling for hlsSegmentWait, so scrubbing
	// accumulates them.
	t.Run("returns as soon as the client goes away", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		req := httptest.NewRequest(http.MethodGet, "/segment", nil).WithContext(ctx)
		w := httptest.NewRecorder()

		done := make(chan struct{})
		go func() {
			defer close(done)
			serveReadyHLSSegment(w, req, &HLSSession{TempDir: t.TempDir()}, helpers.HLS_SEGMENT_FILENAME_PREFIX+"0"+helpers.HLS_SEGMENT_FILENAME_SUFFIX)
		}()

		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("segment request kept polling after the client went away")
		}

		if w.Code != http.StatusOK || w.Body.Len() != 0 {
			t.Fatalf("abandoned request wrote status %d and %d bytes, want nothing", w.Code, w.Body.Len())
		}
	})
}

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

func TestSegmentReadyTempFile(t *testing.T) {
	t.Run("a segment is ready by its own final name", func(t *testing.T) {
		dir := t.TempDir()
		session := &HLSSession{TempDir: dir}

		if segmentReady(session, hlsSegmentFilename(0)) {
			t.Error("missing segment must not be ready")
		}

		err := os.WriteFile(filepath.Join(dir, hlsSegmentFilename(0)), []byte{0x01}, 0o644)
		must.NoErr(t, err)

		if !segmentReady(session, hlsSegmentFilename(0)) {
			t.Error("a renamed segment is complete and must be ready without a successor")
		}
	})

	t.Run("an empty segment file is not ready", func(t *testing.T) {
		dir := t.TempDir()
		err := os.WriteFile(filepath.Join(dir, hlsSegmentFilename(0)), nil, 0o644)
		must.NoErr(t, err)

		if segmentReady(&HLSSession{TempDir: dir}, hlsSegmentFilename(0)) {
			t.Error("zero-byte segment must not be ready")
		}
	})

	t.Run("init is not ready on existence alone", func(t *testing.T) {
		dir := t.TempDir()
		err := os.WriteFile(filepath.Join(dir, helpers.HLS_INIT_FILENAME), []byte{0x01}, 0o644)
		must.NoErr(t, err)

		// The hls muxer opens init.mp4 under its final name directly, so
		// existence does not prove it was closed.
		if segmentReady(&HLSSession{TempDir: dir}, helpers.HLS_INIT_FILENAME) {
			t.Error("init must not be ready without evidence FFmpeg moved past it")
		}
	})

	t.Run("init is ready once segment_0's temp file appears", func(t *testing.T) {
		dir := t.TempDir()
		session := &HLSSession{TempDir: dir}
		err := os.WriteFile(filepath.Join(dir, helpers.HLS_INIT_FILENAME), []byte{0x01}, 0o644)
		must.NoErr(t, err)

		// The muxer opens segment_0's .tmp only after closing init.mp4, so
		// even an empty .tmp is proof init is final.
		err = os.WriteFile(filepath.Join(dir, hlsSegmentFilename(0)+hlsTempFileSuffix), nil, 0o644)
		must.NoErr(t, err)

		if !segmentReady(session, helpers.HLS_INIT_FILENAME) {
			t.Error("init must be ready once segment_0.m4s.tmp exists")
		}
	})

	t.Run("init is ready once segment_0's final name appears", func(t *testing.T) {
		dir := t.TempDir()
		session := &HLSSession{TempDir: dir}
		err := os.WriteFile(filepath.Join(dir, helpers.HLS_INIT_FILENAME), []byte{0x01}, 0o644)
		must.NoErr(t, err)
		err = os.WriteFile(filepath.Join(dir, hlsSegmentFilename(0)), []byte{0x01}, 0o644)
		must.NoErr(t, err)

		if !segmentReady(session, helpers.HLS_INIT_FILENAME) {
			t.Error("init must be ready once segment_0.m4s exists")
		}
	})

	t.Run("an empty init file is never ready", func(t *testing.T) {
		dir := t.TempDir()
		session := &HLSSession{TempDir: dir}
		err := os.WriteFile(filepath.Join(dir, helpers.HLS_INIT_FILENAME), nil, 0o644)
		must.NoErr(t, err)
		err = os.WriteFile(filepath.Join(dir, hlsSegmentFilename(0)), []byte{0x01}, 0o644)
		must.NoErr(t, err)

		if segmentReady(session, helpers.HLS_INIT_FILENAME) {
			t.Error("zero-byte init must not be ready even with segment_0 present")
		}
	})

	t.Run("a dead session's init is final", func(t *testing.T) {
		dir := t.TempDir()
		session := &HLSSession{TempDir: dir}
		session.Exited = true

		if segmentReady(session, helpers.HLS_INIT_FILENAME) {
			t.Error("a missing init must not be ready even after exit")
		}

		err := os.WriteFile(filepath.Join(dir, helpers.HLS_INIT_FILENAME), []byte{0x01}, 0o644)
		must.NoErr(t, err)

		if !segmentReady(session, helpers.HLS_INIT_FILENAME) {
			t.Error("a dead session that wrote init but never opened segment_0 leaves init final")
		}
	})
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

func TestHasPlayableSegment(t *testing.T) {
	cases := []struct {
		name     string
		playlist string
		want     bool
	}{
		{"real segment", "#EXTINF:8.466792,\nsegment_0.m4s\n", true},
		{"zero duration only", "#EXTINF:0.000000,\nsegment_0.m4s\n", false},
		{"no segments", "#EXTM3U\n#EXT-X-TARGETDURATION:4\n", false},
		{"zero then real", "#EXTINF:0.000000,\nseg0\n#EXTINF:4.000000,\nseg1\n", true},
		{"malformed duration", "#EXTINF:abc,\nsegment_0.m4s\n", false},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := hasPlayableSegment(testCase.playlist)
			must.Eq(t, "hasPlayableSegment", got, testCase.want)
		})
	}
}

func TestLogFirstHLSSegmentServed(t *testing.T) {
	var buf bytes.Buffer
	session := &HLSSession{
		TempDir:          "/transcode/igloo-hls-abc",
		Media:            movieRef(7),
		FileID:           7,
		Logger:           slog.New(slog.NewTextHandler(&buf, nil)),
		StartedAt:        time.Now(),
		EffectiveProfile: helpers.HLS_PROFILE_720P_3MBPS,
	}

	logFirstHLSSegmentServed(session, "init.mp4", time.Now())
	logFirstHLSSegmentServed(session, "segment_0.m4s", time.Now())

	if got := strings.Count(buf.String(), "hls first segment served"); got != 1 {
		t.Fatalf("first-serve log emitted %d times, want exactly once:\n%s", got, buf.String())
	}
	if !strings.Contains(buf.String(), "filename=init.mp4") {
		t.Fatalf("log should name the first served file:\n%s", buf.String())
	}

	// Bare sessions, as tests build them, must neither log nor panic.
	logFirstHLSSegmentServed(&HLSSession{TempDir: "x"}, "init.mp4", time.Now())
	logFirstHLSSegmentServed(&HLSSession{TempDir: "x", Logger: session.Logger}, "init.mp4", time.Now())
	if strings.Count(buf.String(), "hls first segment served") != 1 {
		t.Fatalf("bare sessions must not log:\n%s", buf.String())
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
