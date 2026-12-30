package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"

	"github.com/go-chi/chi/v5"
)

// The subtitle fixtures all live on stream 2, matching a typical container
// where the subtitle track follows one video and one audio stream.
const testSubtitleStreamIndex = 2

func serveSubtitleWebVTTWithQuery(
	t *testing.T,
	app *Application,
	userID int64,
	movieID int64,
	trackIndex string,
	query string,
) *httptest.ResponseRecorder {
	t.Helper()
	router := authenticatedRouter(t, app, userID)

	req := httptest.NewRequest(
		http.MethodGet,
		fmt.Sprintf("/api/movies/%d/subtitles/%s/web.vtt%s", movieID, trackIndex, query),
		nil,
	)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)
	return recorder
}

// A rebased HLS session's media timeline starts at zero while these cues carry
// absolute source timestamps, so `start` rebases them onto the session they
// will be played against (audit H4).
func TestSubtitleWebVTT_ShiftsCuesBySessionStart(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &fakeFFmpeg{}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	insertTestSubtitle(t, app, movieID, testSubtitleStreamIndex, "subrip", "eng")

	absolute := "WEBVTT\n\n00:10:05.000 --> 00:10:07.000\nLine\n"
	app.SubtitleVTTCache.entries.Set(helpers.SubtitleCacheKey("movie", movieID, 2), []byte(absolute), subtitleCacheTTL)

	recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "?start=600")

	must.Status(t, recorder, http.StatusOK)
	if !strings.Contains(recorder.Body.String(), "00:00:05.000 --> 00:00:07.000") {
		t.Fatalf("cues were not rebased onto the session: %s", recorder.Body.String())
	}

	// The cache holds the absolute payload, so an unshifted request still gets
	// absolute cues without a second extraction.
	unshifted := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
	if !strings.Contains(unshifted.Body.String(), "00:10:05.000 --> 00:10:07.000") {
		t.Fatalf("cache must keep absolute cues: %s", unshifted.Body.String())
	}
	if fake.SubtitleCallCount() != 0 {
		t.Fatalf("shifting must not trigger extraction, got %d calls", fake.SubtitleCallCount())
	}
}

// An upstream FFmpeg writes a "<" that was text in the source as it is, and a
// browser reads it as the start of a tag: "1 < 2 > 0" would show as "1  0".
func TestSubtitleWebVTT_EscapesTextABrowserWouldReadAsATag(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	app.FFmpeg = &fakeFFmpeg{}

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	insertTestSubtitle(t, app, movieID, testSubtitleStreamIndex, "subrip", "eng")

	converted := "WEBVTT\n\n00:10:05.000 --> 00:10:07.000\n<i>1 < 2</i> > 0\n"
	cacheKey := helpers.SubtitleCacheKey("movie", movieID, 2)
	app.SubtitleVTTCache.entries.Set(cacheKey, []byte(converted), subtitleCacheTTL)

	tests := []struct {
		name  string
		query string
		want  string
	}{
		{name: "as converted", query: "", want: "WEBVTT\n\n00:10:05.000 --> 00:10:07.000\n<i>1 &lt; 2</i> > 0\n"},
		{name: "shifted onto a session", query: "?start=600", want: "WEBVTT\n\n00:00:05.000 --> 00:00:07.000\n<i>1 &lt; 2</i> > 0\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", tt.query)

			must.Status(t, recorder, http.StatusOK)
			must.Eq(t, "body", recorder.Body.String(), tt.want)
		})
	}

	kept, _ := app.SubtitleVTTCache.get(cacheKey)
	must.Eq(t, "cached conversion, as FFmpeg wrote it", string(kept), converted)
}

// A film's cues are sent compressed to a client that accepts gzip, shifted or
// not, and unchanged to one that does not.
func TestSubtitleWebVTT_CompressesCuesForClientsThatAcceptGzip(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	app.FFmpeg = &fakeFFmpeg{}

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	insertTestSubtitle(t, app, movieID, testSubtitleStreamIndex, "subrip", "eng")

	var cues strings.Builder
	cues.WriteString("WEBVTT\n\n")
	for minute := 10; minute < 50; minute++ {
		fmt.Fprintf(&cues, "00:%02d:05.000 --> 00:%02d:07.000\nA line somebody says in minute %d\n\n", minute, minute, minute)
	}
	app.SubtitleVTTCache.entries.Set(helpers.SubtitleCacheKey("movie", movieID, 2), []byte(cues.String()), subtitleCacheTTL)

	router := authenticatedRouter(t, app, viewer.ID)
	for _, query := range []string{"", "?start=600"} {
		path := fmt.Sprintf("/api/movies/%d/subtitles/0/web.vtt%s", movieID, query)

		plainRequest := httptest.NewRequest(http.MethodGet, path, nil)
		plain := httptest.NewRecorder()
		router.ServeHTTP(plain, plainRequest)
		if plain.Code != http.StatusOK || plain.Header().Get("Content-Encoding") != "" {
			t.Fatalf("%q: plain response = %d, Content-Encoding %q", query, plain.Code, plain.Header().Get("Content-Encoding"))
		}
		if !slices.Contains(plain.Header().Values("Vary"), "Accept-Encoding") {
			t.Errorf("%q: Vary = %q, want it to name Accept-Encoding", query, plain.Header().Values("Vary"))
		}
		assertOpenAPIExchange(t, "subtitleWebVTT", plainRequest, plain)

		gzipRequest := httptest.NewRequest(http.MethodGet, path, nil)
		gzipRequest.Header.Set("Accept-Encoding", "gzip")
		compressed := httptest.NewRecorder()
		router.ServeHTTP(compressed, gzipRequest)
		if compressed.Code != http.StatusOK || compressed.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("%q: gzip response = %d, Content-Encoding %q", query, compressed.Code, compressed.Header().Get("Content-Encoding"))
		}
		if compressed.Header().Get("Content-Type") != subtitleWebVTTContentType {
			t.Errorf("%q: Content-Type = %q, want %q", query, compressed.Header().Get("Content-Type"), subtitleWebVTTContentType)
		}
		if compressed.Header().Get("Content-Length") != strconv.Itoa(compressed.Body.Len()) {
			t.Errorf("%q: Content-Length = %q for a body of %d bytes", query, compressed.Header().Get("Content-Length"), compressed.Body.Len())
		}
		if compressed.Body.Len() >= plain.Body.Len()/2 {
			t.Errorf("%q: compressed cues are %d bytes of %d", query, compressed.Body.Len(), plain.Body.Len())
		}
		assertOpenAPIExchange(t, "subtitleWebVTT", gzipRequest, compressed)

		reader, err := gzip.NewReader(compressed.Body)
		if err != nil {
			t.Fatalf("%q: cues are not gzip: %v", query, err)
		}
		decoded, err := io.ReadAll(reader)
		if err != nil {
			t.Fatalf("%q: read gzip cues: %v", query, err)
		}
		if string(decoded) != plain.Body.String() {
			t.Errorf("%q: decompressed cues differ from the uncompressed ones", query)
		}
	}
}

func TestSubtitleWebVTT_RejectsBadRequests(t *testing.T) {
	for _, tt := range []struct{ name, track, query string }{
		{"RejectsNegativeStart", "0", "?start=-5"},
		{"TrackIndexOutOfRange", "5", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
			app.FFmpeg = &fakeFFmpeg{}

			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
			insertTestSubtitle(t, app, movieID, testSubtitleStreamIndex, "subrip", "eng")

			recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, tt.track, tt.query)

			must.Status(t, recorder, http.StatusBadRequest)
		})
	}
}

func TestSubtitleWebVTT_ExtractsOnceAndServesFromCache(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &fakeFFmpeg{}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	insertTestSubtitle(t, app, movieID, testSubtitleStreamIndex, "subrip", "eng")

	recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")

	must.Status(t, recorder, http.StatusOK)
	if got := recorder.Header().Get("Content-Type"); got != subtitleWebVTTContentType {
		t.Fatalf("Content-Type = %q, want %q", got, subtitleWebVTTContentType)
	}
	if got := recorder.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache", got)
	}
	if recorder.Body.String() != "WEBVTT\n" {
		t.Fatalf("body = %q, want extractor output", recorder.Body.String())
	}
	if fake.SubtitleCallCount() != 1 {
		t.Fatalf("extractor call count = %d, want 1", fake.SubtitleCallCount())
	}

	second := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
	if second.Code != http.StatusOK || second.Body.String() != "WEBVTT\n" {
		t.Fatalf("second request = %d %q, want the cached extractor output", second.Code, second.Body.String())
	}
	if fake.SubtitleCallCount() != 1 {
		t.Fatalf("extractor call count = %d, want 1 (second request must hit the cache)", fake.SubtitleCallCount())
	}
}

func TestSubtitleWebVTT_RejectsBitmapSubtitle(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &fakeFFmpeg{}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	insertTestSubtitle(t, app, movieID, testSubtitleStreamIndex, "hdmv_pgs_subtitle", "eng")

	recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")

	must.Status(t, recorder, http.StatusUnsupportedMediaType)

	var envelope struct {
		Error   bool   `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("response is not the JSON error envelope: %v", err)
	}
	if !envelope.Error || envelope.Message == "" {
		t.Fatalf("envelope = %+v, want error=true with a message", envelope)
	}
	if fake.SubtitleCallCount() != 0 {
		t.Fatalf("extractor call count = %d, want 0 for bitmap codec", fake.SubtitleCallCount())
	}
}

// blockingSubtitleFFmpeg holds every extraction until release closes, and
// records whether the extraction's context had been canceled by then.
type blockingSubtitleFFmpeg struct {
	*fakeFFmpeg
	started  chan struct{}
	release  chan struct{}
	canceled atomic.Bool
}

func (f *blockingSubtitleFFmpeg) ExtractSubtitleAsWebVTT(ctx context.Context, path string, streamIndex int64) ([]byte, string, error) {
	close(f.started)
	<-f.release
	if ctx.Err() != nil {
		f.canceled.Store(true)
		return nil, "", ctx.Err()
	}
	return f.fakeFFmpeg.ExtractSubtitleAsWebVTT(ctx, path, streamIndex)
}

// A player drops its subtitle request whenever it rebuilds the track, which
// every rebase does. The extraction that request started is shared, so it has
// to finish and be cached rather than die with the request.
func TestSubtitleWebVTT_ExtractionOutlivesTheRequestThatStartedIt(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &blockingSubtitleFFmpeg{
		fakeFFmpeg: &fakeFFmpeg{},
		started:    make(chan struct{}),
		release:    make(chan struct{}),
	}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	insertTestSubtitle(t, app, movieID, testSubtitleStreamIndex, "subrip", "eng")

	router := authenticatedRouter(t, app, viewer.ID)
	ctx, cancel := context.WithCancel(context.Background())
	first := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/movies/%d/subtitles/0/web.vtt", movieID), nil).WithContext(ctx)
	firstRecorder := httptest.NewRecorder()
	served := make(chan struct{})
	go func() {
		router.ServeHTTP(firstRecorder, first)
		close(served)
	}()

	select {
	case <-fake.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the extraction never started")
	}
	cancel()
	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("the canceled request kept waiting on the extraction")
	}
	if firstRecorder.Body.Len() != 0 {
		t.Fatalf("a request whose client left was answered: %d %q", firstRecorder.Code, firstRecorder.Body.String())
	}

	close(fake.release)
	app.Wait.Wait()
	if fake.canceled.Load() {
		t.Fatal("the shared extraction was canceled with the request that started it")
	}

	second := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
	if second.Code != http.StatusOK || second.Body.String() != "WEBVTT\n" {
		t.Fatalf("next request = %d %q, want the cached extraction", second.Code, second.Body.String())
	}
	if fake.SubtitleCallCount() != 1 {
		t.Fatalf("extractor call count = %d, want 1", fake.SubtitleCallCount())
	}
}

// The run is counted in app.Wait before its caller can return: counted only
// once the shared goroutine got going, a caller that left first could let
// shutdown pass app.Wait.Wait() with the extraction still to run.
func TestExtractSubtitleWebVTT_ShutdownWaitsForARunItsCallerLeft(t *testing.T) {
	app := setupTestApp(t)
	fake := &fakeFFmpeg{}
	app.FFmpeg = fake
	cacheKey := helpers.SubtitleCacheKey("movie", 1, testSubtitleStreamIndex)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = app.extractSubtitleWebVTT(ctx, cacheKey, subtitleTrackRef{
		Kind:        mediaKindMovie,
		FileID:      1,
		StreamIndex: testSubtitleStreamIndex,
		SourcePath:  "/media/movie.mkv",
	}, false, 0)

	app.Wait.Wait()
	if fake.SubtitleCallCount() != 1 {
		t.Fatalf("extractor call count after app.Wait.Wait() = %d, want 1", fake.SubtitleCallCount())
	}
	_, found := app.SubtitleVTTCache.entries.Get(cacheKey)
	if !found {
		t.Fatal("app.Wait.Wait() returned before the extraction was cached")
	}
}

// Shutdown waits on app.Wait, so a run that starts after shutdown began could
// call app.Wait.Add while app.Wait.Wait() is already waiting.
func TestExtractSubtitleWebVTT_RefusesToStartOnceShutdownBegan(t *testing.T) {
	app := setupTestApp(t)
	fake := &fakeFFmpeg{}
	app.FFmpeg = fake
	app.HLS.shutdown()

	_, err := app.extractSubtitleWebVTT(context.Background(), helpers.SubtitleCacheKey("movie", 1, testSubtitleStreamIndex), subtitleTrackRef{
		Kind:        mediaKindMovie,
		FileID:      1,
		StreamIndex: testSubtitleStreamIndex,
		SourcePath:  "/media/movie.mkv",
	}, false, 0)

	app.Wait.Wait()
	if !errors.Is(err, errHLSShuttingDown) {
		t.Fatalf("error = %v, want errHLSShuttingDown", err)
	}
	if fake.SubtitleCallCount() != 0 {
		t.Fatalf("extractor call count = %d, want 0", fake.SubtitleCallCount())
	}
}

// Without a refresh, a track extracted at the start of a long film expires
// mid-watch, and the next rebase pays for a whole extraction again.
func TestSubtitleWebVTT_CacheHitRestartsTheTTL(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &fakeFFmpeg{}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	insertTestSubtitle(t, app, movieID, testSubtitleStreamIndex, "subrip", "eng")

	key := helpers.SubtitleCacheKey("movie", movieID, testSubtitleStreamIndex)
	app.SubtitleVTTCache.entries.Set(key, []byte("WEBVTT\n"), time.Minute)

	recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
	must.Status(t, recorder, http.StatusOK)

	_, expiration, found := app.SubtitleVTTCache.entries.GetWithExpiration(key)
	if !found || time.Until(expiration) < subtitleCacheTTL-time.Minute {
		t.Fatalf("cache entry expires in %s after a hit, want about %s", time.Until(expiration), subtitleCacheTTL)
	}
	if fake.SubtitleCallCount() != 0 {
		t.Fatalf("extractor call count = %d, want 0 for a cache hit", fake.SubtitleCallCount())
	}
}

// WebVTT that may be missing cues answers the requests of the next hour, but a
// hit does not keep it longer: what cut its read short may pass, and a request
// after that reads the track again.
func TestSubtitleWebVTT_AHitDoesNotRenewWebVTTThatMayBeMissingCues(t *testing.T) {
	const cutShort = "File ended prematurely"
	tests := []struct {
		name      string
		container string
		codec     string
		read      loggedRead
		wantRenew bool
	}{
		{
			name:      "a whole read kept as WebVTT",
			container: "mkv", codec: "webvtt",
			read:      loggedRead{output: "WEBVTT\n\nNOTE every cue\n"},
			wantRenew: true,
		},
		{
			name:      "a read kept as WebVTT that FFmpeg logged an error in",
			container: "mkv", codec: "webvtt",
			read: loggedRead{"WEBVTT\n\nNOTE half\n", cutShort},
		},
		{
			name:      "the conversion of a copy set aside",
			container: "mkv", codec: "subrip",
			read: loggedRead{"half", cutShort},
		},
		{
			name:      "a direct read FFmpeg logged an error in",
			container: "mp4", codec: "mov_text",
			read: loggedRead{"WEBVTT\n\nNOTE half\n", cutShort},
		},
		{
			name:      "a whole direct read",
			container: "mp4", codec: "mov_text",
			read:      loggedRead{output: "WEBVTT\n\nNOTE every cue\n"},
			wantRenew: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
			movieID, _ := insertSubtitleStreamMovie(t, app, tt.container, tt.codec)
			fake := &loggedReadsFFmpeg{fakeFFmpeg: &fakeFFmpeg{}, reads: []loggedRead{tt.read}}
			app.FFmpeg = fake
			app.Ffprobe = startTimeProbe{startTime: "0.000000"}
			key := helpers.SubtitleCacheKey("movie", movieID, testSubtitleStreamIndex)

			first := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
			app.Wait.Wait()
			must.Status(t, first, http.StatusOK)
			cached, _, found := app.SubtitleVTTCache.entries.GetWithExpiration(key)
			must.Eq(t, "answer cached", found, true)
			// As if the hour were nearly over when the next request comes.
			app.SubtitleVTTCache.entries.Set(key, cached, time.Minute)
			fixedLife, isFixedLife := cached.(*fixedLifeEntry[[]byte])
			var servedUntil time.Time
			if isFixedLife {
				servedUntil = fixedLife.freshUntil
			}

			second := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")

			must.Status(t, second, http.StatusOK)
			must.Eq(t, "second answer", second.Body.String(), first.Body.String())
			must.Eq(t, "reads of the media file", int(fake.calls.Load()), 1)
			must.Eq(t, "served only for the hour from its publish", isFixedLife, !tt.wantRenew)
			if isFixedLife {
				must.Eq(t, "served until", fixedLife.freshUntil, servedUntil)
				return
			}
			_, expiration, found := app.SubtitleVTTCache.entries.GetWithExpiration(key)
			must.Eq(t, "still cached", found, true)
			renewed := time.Until(expiration) > subtitleCacheTTL-time.Minute
			must.Eq(t, "renewed by the hit", renewed, true)
		})
	}
}

// Once its hour is over, WebVTT that may be missing cues is read again. A read
// that fails then answers with it for another hour, rather than failing every
// request until a read works.
func TestSubtitleWebVTT_AFailedRereadOfWebVTTThatMayBeMissingCuesServesItAgain(t *testing.T) {
	const cutShort = "File ended prematurely"
	failed := errors.New("ffmpeg subtitle extraction failed: signal: killed")
	tests := []struct {
		name      string
		container string
		codec     string
		read      loggedRead
	}{
		{name: "a read kept as WebVTT", container: "mkv", codec: "webvtt", read: loggedRead{output: "WEBVTT\n\nNOTE half\n", diagnostics: cutShort}},
		{name: "a direct read", container: "mp4", codec: "mov_text", read: loggedRead{output: "WEBVTT\n\nNOTE half\n", diagnostics: cutShort}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
			movieID, _ := insertSubtitleStreamMovie(t, app, tt.container, tt.codec)
			fake := &loggedReadsFFmpeg{fakeFFmpeg: &fakeFFmpeg{}, reads: []loggedRead{tt.read}, failure: failed}
			app.FFmpeg = fake
			app.Ffprobe = startTimeProbe{startTime: "0.000000"}
			var logs bytes.Buffer
			app.Logger = slog.New(slog.NewTextHandler(&logs, nil))
			key := helpers.SubtitleCacheKey("movie", movieID, testSubtitleStreamIndex)

			first := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
			app.Wait.Wait()
			must.Status(t, first, http.StatusOK)
			ageFixedLife(t, app.SubtitleVTTCache, key, subtitleCacheTTL+time.Minute)

			reread := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
			app.Wait.Wait()
			must.Status(t, reread, http.StatusOK)
			must.Eq(t, "answer of the failed read", reread.Body.String(), first.Body.String())
			must.Eq(t, "reads of the media file", int(fake.calls.Load()), 2)
			// By the read that failed, not by each request it answered.
			warnings := strings.Count(logs.String(), "serving the WebVTT that may be missing cues again")
			must.Eq(t, "warnings", warnings, 1)

			next := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
			must.Status(t, next, http.StatusOK)
			must.Eq(t, "answer within the next hour", next.Body.String(), first.Body.String())
			must.Eq(t, "reads of the media file within the next hour", int(fake.calls.Load()), 2)
		})
	}
}

// The warning comes from the failed read, so it is logged even when every
// request it would have answered is gone.
func TestSubtitleWebVTT_AFailedRereadNoOneWaitsOnStillWarnsAndServesItAgain(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	movieID, _ := insertSubtitleStreamMovie(t, app, "mp4", "mov_text")
	started, release := make(chan struct{}), make(chan struct{})
	fake := &loggedReadsFFmpeg{
		fakeFFmpeg: &fakeFFmpeg{},
		reads:      []loggedRead{{output: "WEBVTT\n\nNOTE half\n", diagnostics: "File ended prematurely"}},
		failure:    errors.New("ffmpeg subtitle extraction failed: signal: killed"),
		during: func(read int) {
			if read == 1 {
				close(started)
				<-release
			}
		},
	}
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	var logs bytes.Buffer
	app.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	key := helpers.SubtitleCacheKey("movie", movieID, testSubtitleStreamIndex)

	first := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
	app.Wait.Wait()
	must.Status(t, first, http.StatusOK)
	ageFixedLife(t, app.SubtitleVTTCache, key, subtitleCacheTTL+time.Minute)

	ctx, cancel := context.WithCancel(t.Context())
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("/api/movies/%d/subtitles/0/web.vtt", movieID), nil)
	router := authenticatedRouter(t, app, viewer.ID)
	served := make(chan struct{})
	go func() {
		defer close(served)
		router.ServeHTTP(httptest.NewRecorder(), req)
	}()
	<-started
	cancel()
	<-served
	close(release)
	app.Wait.Wait()

	warnings := strings.Count(logs.String(), "serving the WebVTT that may be missing cues again")
	must.Eq(t, "warnings", warnings, 1)
	next := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
	must.Status(t, next, http.StatusOK)
	must.Eq(t, "answer within the next hour", next.Body.String(), first.Body.String())
	must.Eq(t, "reads of the media file", int(fake.calls.Load()), 2)
}

// Image-based tracks, and text codecs Igloo's FFmpeg has no decoder for.
func TestSubtitleWebVTT_UnsupportedCodecContract(t *testing.T) {
	codecs := []string{
		"hdmv_pgs_subtitle", "dvd_subtitle", "dvb_subtitle", " XSUB ",
		"hdmv_text_subtitle", "dvb_teletext", "arib_caption",
	}
	for _, kind := range []mediaKind{mediaKindMovie, mediaKindEpisode} {
		for _, codec := range codecs {
			t.Run(string(kind)+"/"+codec, func(t *testing.T) {
				app := setupTestApp(t)
				viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
				fake := &fakeFFmpeg{}
				app.FFmpeg = fake
				var path, operation string
				if kind == mediaKindMovie {
					id := insertTestHLSMovieFixture(t, app, "h264", 1080)
					insertTestSubtitle(t, app, id, testSubtitleStreamIndex, codec, "eng")
					path = fmt.Sprintf("/api/movies/%d/subtitles/0/web.vtt", id)
					operation = "subtitleWebVTT"
				} else {
					fixture := seedPlaybackEpisode(t, app)
					_, err := app.DB.Exec(`UPDATE show_subtitles SET codec = ? WHERE file_id = ?`, codec, fixture.FileID)
					must.NoErr(t, err)
					path = fmt.Sprintf("/api/shows/episodes/%d/subtitles/0/web.vtt", fixture.Episode1)
					operation = "episodeSubtitleWebVTT"
				}
				req := httptest.NewRequest(http.MethodGet, path, nil)
				serveOpenAPIExchange(t, authenticatedRouter(t, app, viewer.ID), operation, req, http.StatusUnsupportedMediaType)
				if fake.SubtitleCallCount() != 0 {
					t.Fatal("an unsupported codec reached extraction")
				}
			})
		}
	}
}

// Each generation has an independently controlled extraction, so the new
// request must finish even while the stale extraction remains blocked.
type generationSubtitleFFmpeg struct {
	*fakeFFmpeg
	calls   atomic.Int32
	started chan int
	release [2]chan struct{}
}

func (f *generationSubtitleFFmpeg) ExtractSubtitleAsWebVTT(ctx context.Context, _ string, _ int64) ([]byte, string, error) {
	call := int(f.calls.Add(1)) - 1
	f.started <- call
	if call < len(f.release) {
		select {
		case <-f.release[call]:
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
	}
	return []byte(fmt.Sprintf("WEBVTT\n\n00:00:01.000 --> 00:00:02.000\ngeneration %d\n", call)), "", nil
}

func TestSubtitleWebVTT_ConcurrentInvalidation(t *testing.T) {
	for _, kind := range []mediaKind{mediaKindMovie, mediaKindEpisode} {
		t.Run(string(kind), func(t *testing.T) {
			app := setupTestApp(t)
			viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
			fake := &generationSubtitleFFmpeg{fakeFFmpeg: &fakeFFmpeg{}, started: make(chan int, 4), release: [2]chan struct{}{make(chan struct{}), make(chan struct{})}}
			app.FFmpeg = fake
			defer func() { app.HLS.beginShutdown(); app.Wait.Wait() }()
			var path string
			var fileID int64
			var episodeIDs []int64
			if kind == mediaKindMovie {
				fileID = insertTestHLSMovieFixture(t, app, "h264", 1080)
				insertTestSubtitle(t, app, fileID, testSubtitleStreamIndex, "subrip", "eng")
				path = fmt.Sprintf("/api/movies/%d/subtitles/0/web.vtt", fileID)
			} else {
				fixture := seedPlaybackEpisode(t, app)
				fileID = fixture.FileID
				episodeIDs = []int64{fixture.Episode1}
				path = fmt.Sprintf("/api/shows/episodes/%d/subtitles/0/web.vtt", fixture.Episode1)
			}
			router := authenticatedRouter(t, app, viewer.ID)
			serve := func() <-chan *httptest.ResponseRecorder {
				done := make(chan *httptest.ResponseRecorder, 1)
				go func() {
					response := httptest.NewRecorder()
					router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
					done <- response
				}()
				return done
			}
			first := serve()
			select {
			case <-fake.started:
			case <-time.After(5 * time.Second):
				t.Fatal("first extraction did not start")
			}
			// Eviction must stay file-specific, including the separate ID spaces.
			otherKey := helpers.SubtitleCacheKey("movie", fileID+100, 2)
			app.SubtitleVTTCache.entries.Set(otherKey, []byte("WEBVTT\n"), subtitleCacheTTL)
			siblingKey := helpers.SubtitleCacheKey(string(kind), fileID, 3)
			app.SubtitleVTTCache.entries.Set(siblingKey, []byte("WEBVTT\n"), subtitleCacheTTL)
			// Through the scanner's commit hooks, so dropping the WebVTT step there fails this.
			if kind == mediaKindMovie {
				app.invalidateCommittedMovie(fileID, false)
			} else {
				app.invalidateCommittedShowFile(fileID, episodeIDs, false)
			}
			_, siblingCached := app.SubtitleVTTCache.entries.Get(siblingKey)
			if siblingCached {
				t.Fatal("invalidation kept another stream of the same file")
			}
			second := serve()
			select {
			case <-fake.started:
			case <-time.After(time.Second):
				t.Fatal("post-invalidation request joined stale extraction")
			}
			close(fake.release[1])
			select {
			case response := <-second:
				if response.Code != 200 || !strings.Contains(response.Body.String(), "generation 1") {
					t.Fatalf("new request: %d %s", response.Code, response.Body)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("new request did not complete")
			}
			close(fake.release[0])
			stale := <-first
			// An older request still finishes with the cues it extracted.
			if stale.Code != 200 || !strings.Contains(stale.Body.String(), "generation 0") {
				t.Fatalf("old request: %d %s", stale.Code, stale.Body)
			}
			app.Wait.Wait()
			key := helpers.SubtitleCacheKey(string(kind), fileID, 2)
			cached, found := app.SubtitleVTTCache.entries.Get(key)
			if !found {
				t.Fatal("new request's extraction was not cached")
			}
			if !strings.Contains(string(cached.([]byte)), "generation 1") {
				t.Fatalf("stale extraction replaced new cache: %s", cached)
			}
			_, found = app.SubtitleVTTCache.entries.Get(otherKey)
			if !found {
				t.Fatal("invalidation removed an unrelated file")
			}
		})
	}
}

// Pause source resolution after the query starts but before the handler has
// its file ID. Capturing the generation only at extraction would be too late.
type pausedSubtitleSourceDB struct {
	database.DBTX
	started, release chan struct{}
}

func (db *pausedSubtitleSourceDB) QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row {
	row := db.DBTX.QueryRowContext(ctx, query, args...)
	if strings.Contains(query, "-- name: GetMovieByID ") {
		close(db.started)
		<-db.release
	}
	return row
}

func TestSubtitleWebVTT_InvalidationDuringSourceResolution(t *testing.T) {
	app := setupTestApp(t)
	app.FFmpeg = &fakeFFmpeg{}
	id := insertTestHLSMovieFixture(t, app, "h264", 1080)
	insertTestSubtitle(t, app, id, 2, "subrip", "eng")
	db := &pausedSubtitleSourceDB{DBTX: app.DB, started: make(chan struct{}), release: make(chan struct{})}
	app.Queries = database.New(db)
	router := chi.NewRouter()
	router.Get("/api/movies/{id}/subtitles/{trackIndex}/web.vtt", app.SubtitleWebVTT)
	done := make(chan struct{})
	response := httptest.NewRecorder()
	go func() {
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/movies/%d/subtitles/0/web.vtt", id), nil))
		close(done)
	}()
	select {
	case <-db.started:
	case <-time.After(5 * time.Second):
		t.Fatal("source query did not start")
	}
	app.SubtitleVTTCache.invalidatePrefix(helpers.SubtitleCachePrefix(string(mediaKindMovie), id))
	// A request from the new generation published these meanwhile.
	key := helpers.SubtitleCacheKey("movie", id, 2)
	newer := "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nnewer cues\n"
	app.SubtitleVTTCache.entries.Set(key, []byte(newer), time.Minute)
	_, expiration, _ := app.SubtitleVTTCache.entries.GetWithExpiration(key)
	close(db.release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("request did not finish")
	}
	must.Status(t, response, 200)
	app.Wait.Wait()
	// The fake extractor's output: the stale request extracted its own cues.
	if response.Body.String() != "WEBVTT\n" {
		t.Fatalf("stale request body = %q, want its own extraction", response.Body.String())
	}
	cached, after, found := app.SubtitleVTTCache.entries.GetWithExpiration(key)
	if !found || string(cached.([]byte)) != newer {
		t.Fatalf("cached = %q, want the newer generation's cues kept", cached)
	}
	if !after.Equal(expiration) {
		t.Fatal("a stale request renewed the newer generation's entry")
	}
}

// The request holds the path it read before the rescan, which another file
// may since have taken. Reaching the track cache only after the invalidation,
// it would find the new generation and publish its copy of that path, for
// every later request to convert as the rescanned file's.
func TestSubtitleWebVTT_ARequestResolvedBeforeARescanMakesNoTrackCopy(t *testing.T) {
	app := setupTestApp(t)
	fake := &fakeFFmpeg{extractTrackFunc: copyingTracks}
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	cachePath := expectedCachePath(t, app, testTrackRef(movieID, sourcePath))
	db := &pausedSubtitleSourceDB{DBTX: app.DB, started: make(chan struct{}), release: make(chan struct{})}
	app.Queries = database.New(db)
	router := chi.NewRouter()
	router.Get("/api/movies/{id}/subtitles/{trackIndex}/web.vtt", app.SubtitleWebVTT)
	done := make(chan struct{})
	response := httptest.NewRecorder()
	go func() {
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/movies/%d/subtitles/0/web.vtt", movieID), nil))
		close(done)
	}()
	select {
	case <-db.started:
	case <-time.After(5 * time.Second):
		t.Fatal("source query did not start")
	}
	app.invalidateCommittedMovie(movieID, false)
	app.Wait.Wait()
	close(db.release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("request did not finish")
	}
	app.Wait.Wait()

	must.Status(t, response, http.StatusOK)
	if len(fake.ExtractTrackCalls()) != 0 || fake.SubtitleCallCount() != 1 {
		t.Fatalf("copies %d, media file conversions %d, want the request answered from the media file alone",
			len(fake.ExtractTrackCalls()), fake.SubtitleCallCount())
	}
	requireNoFile(t, cachePath)
}

func TestSubtitleWebVTT_ExtractionTimeoutAndShutdown(t *testing.T) {
	for _, cause := range []string{"timeout", "shutdown"} {
		t.Run(cause, func(t *testing.T) {
			app := setupTestApp(t)
			viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
			fake := &generationSubtitleFFmpeg{fakeFFmpeg: &fakeFFmpeg{}, started: make(chan int, 1), release: [2]chan struct{}{make(chan struct{}), make(chan struct{})}}
			app.FFmpeg = fake
			if cause == "timeout" {
				previous := subtitleExtractTimeout
				subtitleExtractTimeout = 20 * time.Millisecond
				defer func() { subtitleExtractTimeout = previous }()
			}
			id := insertTestHLSMovieFixture(t, app, "h264", 1080)
			insertTestSubtitle(t, app, id, 2, "subrip", "eng")
			router := authenticatedRouter(t, app, viewer.ID)
			request := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/movies/%d/subtitles/0/web.vtt", id), nil)
			response := httptest.NewRecorder()
			done := make(chan struct{})
			go func() { router.ServeHTTP(response, request); close(done) }()
			select {
			case <-fake.started:
			case <-time.After(5 * time.Second):
				t.Fatal("extraction did not start")
			}
			if cause == "shutdown" {
				app.HLS.beginShutdown()
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("extraction did not stop")
			}
			app.Wait.Wait()
			must.Status(t, response, http.StatusInternalServerError)
			assertOpenAPIExchange(t, "subtitleWebVTT", request, response)
			_, found := app.SubtitleVTTCache.entries.Get(helpers.SubtitleCacheKey("movie", id, 2))
			if found {
				t.Fatal("failed extraction entered cache")
			}
		})
	}
}

type controlledWebVTTFile struct {
	read   func([]byte) (int, error)
	closed bool
}

func (f *controlledWebVTTFile) Read(p []byte) (int, error) {
	return f.read(p)
}

func (f *controlledWebVTTFile) Close() error {
	f.closed = true
	return nil
}

func setupCachedWebVTT(t *testing.T) (*Application, *fakeFFmpeg, subtitleTrackRef, string) {
	t.Helper()
	app := setupTestApp(t)
	fake := &fakeFFmpeg{}
	app.FFmpeg = fake
	id, source := insertSubtitleStreamMovie(t, app, "mkv", "webvtt")
	ref := testTrackRef(id, source)
	ref.AsWebVTT = true
	key := helpers.SubtitleCacheKey("movie", id, ref.StreamIndex)
	return app, fake, ref, key
}

func TestExtractSubtitleWebVTT_CachedReadCancellation(t *testing.T) {
	for _, cause := range []string{"timeout", "shutdown", "shutdown at EOF"} {
		t.Run(cause, func(t *testing.T) {
			app, fake, ref, key := setupCachedWebVTT(t)
			writeCachedTrack(t, expectedCachePath(t, app, ref), time.Now())

			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				reads := 0
				file := &controlledWebVTTFile{read: func(p []byte) (int, error) {
					reads++
					if reads > 1 {
						return 0, io.EOF
					}
					if cause == "shutdown at EOF" {
						app.HLS.beginShutdown()
						return copy(p, "WEBVTT\n"), io.EOF
					}
					<-release
					return copy(p, "WEBVTT\n"), nil
				}}
				previous := openCachedWebVTT
				openCachedWebVTT = func(string) (io.ReadCloser, error) { return file, nil }
				defer func() { openCachedWebVTT = previous }()

				done := make(chan error, 1)
				go func() {
					_, err := app.extractSubtitleWebVTT(t.Context(), key, ref, true, app.SubtitleVTTCache.snapshot())
					app.Wait.Wait()
					done <- err
				}()
				synctest.Wait()
				must.Eq(t, "reads started", reads, 1)
				want := context.Canceled
				switch cause {
				case "timeout":
					time.Sleep(subtitleExtractTimeout)
					want = context.DeadlineExceeded
				case "shutdown":
					app.HLS.beginShutdown()
				}
				synctest.Wait()
				select {
				case err := <-done:
					must.Eq(t, "extraction error", err, want)
				default:
					t.Error("extraction or app.Wait still waiting on the canceled read")
				}
				_, cached := app.SubtitleVTTCache.get(key)
				must.Eq(t, "cached during cancellation", cached, false)
				must.Eq(t, "fallbacks", fake.SubtitleCallCount(), 0)

				close(release)
				synctest.Wait()
				must.Eq(t, "reads including late completion", reads, 1)
				must.Eq(t, "file closed", file.closed, true)
				_, cached = app.SubtitleVTTCache.get(key)
				must.Eq(t, "cached after completion", cached, false)
				must.Eq(t, "late fallbacks", fake.SubtitleCallCount(), 0)
			})
		})
	}
}

func TestExtractSubtitleWebVTT_CachedRead(t *testing.T) {
	const cues = "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nI <3 you\n"
	for _, tc := range []struct {
		name      string
		want      string
		fallbacks int
	}{
		{"success", cues, 0},
		{"read failure", "WEBVTT\n", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, fake, ref, key := setupCachedWebVTT(t)
			path := expectedCachePath(t, app, ref)
			writeCachedTrack(t, path, time.Now())
			err := os.WriteFile(path, []byte(cues), 0o644)
			must.NoErr(t, err)
			if tc.fallbacks > 0 {
				previous := openCachedWebVTT
				openCachedWebVTT = func(string) (io.ReadCloser, error) {
					return &controlledWebVTTFile{read: func(p []byte) (int, error) {
						return copy(p, "partial"), io.ErrUnexpectedEOF
					}}, nil
				}
				defer func() { openCachedWebVTT = previous }()
			}

			out, err := app.extractSubtitleWebVTT(t.Context(), key, ref, true, app.SubtitleVTTCache.snapshot())
			must.NoErr(t, err)
			must.Eq(t, "extracted", string(out), tc.want)
			cached, _ := app.SubtitleVTTCache.get(key)
			must.Eq(t, "cached", string(cached), tc.want)
			must.Eq(t, "fallbacks", fake.SubtitleCallCount(), tc.fallbacks)
		})
	}
}
