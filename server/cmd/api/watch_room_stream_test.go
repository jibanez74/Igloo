package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/fakebin"
	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

// A room with one viewer connected. Each FFmpeg has published the four
// segments of four seconds of the fixture and keeps running.
type streamRoomTest struct {
	t       *testing.T
	app     *Application
	handler http.Handler
	fake    *fakeFFmpeg
	room    database.WatchRoom
	viewer  *watchRoomClient
}

func newStreamRoomTest(t *testing.T) *streamRoomTest {
	t.Helper()
	return newStreamRoomTestInMode(t, helpers.HLS_PROFILE_REMUX)
}

func newStreamRoomTestInMode(t *testing.T, mode string) *streamRoomTest {
	t.Helper()
	app := setupTestApp(t)
	running := hlsRunPlan(safeRemuxFixture)
	running.RunBinary = fakebin.Write(t, "ffmpeg", "exec sleep 30")
	fake := &fakeFFmpeg{
		plans: []fakeFFmpegRunPlan{running, running, running},
		seekLandingFunc: func(_ context.Context, params ffmpeg.SeekLandingParams) (float64, error) {
			return params.StartSec, nil
		},
	}
	app.FFmpeg = fake
	t.Cleanup(func() {
		app.HLS.shutdown()
		app.Wait.Wait()
	})
	handler := authenticatedRouter(t, app, 42)
	room := createTestRoomWithMode(t, app, 42, insertTestHLSMovieFixture(t, app, "h264", 1080), mode)
	addMembersToRoom(t, app, room.ID, 42)
	viewer := newWatchRoomClient(nil, room.ID, userSummary{ID: 42})
	must.Eq(t, "connected", app.WatchRoomHub.connect(room.ID, viewer), true)
	return &streamRoomTest{t: t, app: app, handler: handler, fake: fake, room: room, viewer: viewer}
}

func (s *streamRoomTest) command(eventType string, positionSec float64) *watchRoomServerEvent {
	s.t.Helper()
	event, ok := s.app.WatchRoomHub.applyPlaybackEvent(s.viewer, eventType, positionSec, nil, s.app.watchRoomStreamSpan(s.room.ID))
	must.Eq(s.t, "command applied", ok, true)
	return event
}

func (s *streamRoomTest) detail() watchRoomDetail {
	s.t.Helper()
	request := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/watch-rooms/%d", s.room.ID), nil)
	recorder := serveOpenAPIExchange(s.t, s.handler, "getWatchRoom", request, http.StatusOK)
	var body struct {
		Data struct {
			Room watchRoomDetail `json:"room"`
		} `json:"data"`
	}
	must.NoErr(s.t, json.Unmarshal(recorder.Body.Bytes(), &body))
	return body.Data.Room
}

func (s *streamRoomTest) manifest(query string, status int) *httptest.ResponseRecorder {
	s.t.Helper()
	request := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/watch-rooms/%d/hls/playlist.m3u8%s", s.room.ID, query), nil)
	return serveOpenAPIExchange(s.t, s.handler, "watchRoomHLSManifest", request, status)
}

// Sends a manifest request that the test does not wait for.
func (s *streamRoomTest) request(ctx context.Context, query string) <-chan *httptest.ResponseRecorder {
	answered := make(chan *httptest.ResponseRecorder, 1)
	path := fmt.Sprintf("/api/watch-rooms/%d/hls/playlist.m3u8%s", s.room.ID, query)
	go func() {
		recorder := httptest.NewRecorder()
		s.handler.ServeHTTP(recorder, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
		answered <- recorder
	}()
	return answered
}

func (s *streamRoomTest) window(window int64, status int) *httptest.ResponseRecorder {
	s.t.Helper()
	return s.manifest(fmt.Sprintf("?window=%d", window), status)
}

func (s *streamRoomTest) file(query string, status int) {
	s.t.Helper()
	path := fmt.Sprintf("/api/watch-rooms/%d/hls/segment_0.m4s%s", s.room.ID, query)
	serveOpenAPIExchange(s.t, s.handler, "watchRoomHLSSegment", httptest.NewRequest(http.MethodGet, path, nil), status)
}

// The events the viewer got since the last call.
func (s *streamRoomTest) events() []watchRoomServerEvent {
	s.t.Helper()
	var events []watchRoomServerEvent
	for {
		select {
		case raw := <-s.viewer.send:
			var event watchRoomServerEvent
			must.NoErr(s.t, json.Unmarshal(raw, &event))
			events = append(events, event)
		default:
			return events
		}
	}
}

func roomWindow(t *testing.T, app *Application, roomID int64) int64 {
	t.Helper()
	stream, ok := app.WatchRoomHub.stream(roomID)
	must.Eq(t, "room has a stream window", ok, true)
	return stream.Window
}

func TestWatchRoomStream_FollowsAFarSeek(t *testing.T) {
	s := newStreamRoomTest(t)
	detail := s.detail()
	first := *detail.Stream
	must.Eq(t, "first start", first.StartSec, 0)
	must.Eq(t, "movie duration", *detail.MovieDurationSec, 7200.0)
	opening := s.window(first.Window, http.StatusOK)
	must.Eq(t, "actual start", opening.Header().Get(hlsActualStartHeader), "0.000")

	s.fake.seekLandingFunc = returnSeekLanding(3589.5)
	event := s.command("seek", 3600)
	if event.Stream == nil || event.Stream.Window <= first.Window || event.Stream.StartSec != 3590 {
		t.Fatalf("seek named stream %+v, want a newer window than %d that starts at 3590", event.Stream, first.Window)
	}
	next := *event.Stream
	must.Eq(t, "detail stream", *s.detail().Stream, next)

	playlist := s.window(next.Window, http.StatusOK)
	must.Eq(t, "actual start", playlist.Header().Get(hlsActualStartHeader), "3589.500")
	calls := s.fake.Calls()
	must.Eq(t, "FFmpeg start", calls[len(calls)-1].StartSec, 3590.0)
	asset := strings.TrimSpace(playlist.Body.String()[strings.Index(playlist.Body.String(), "/api/watch-rooms/"):])
	asset, _, _ = strings.Cut(asset, `"`)
	must.Eq(t, "asset names its window", strings.Contains(asset, fmt.Sprintf("window=%d", next.Window)), true)
	serveOpenAPIExchange(t, s.handler, "watchRoomHLSSegment", httptest.NewRequest(http.MethodGet, asset, nil), http.StatusOK)

	s.window(first.Window, http.StatusNotFound)
	if s.app.HLS.runningRoom(s.room.ID, first.Window) != nil {
		t.Fatal("the window the room left still has its session")
	}
}

func TestWatchRoomStream_KeepsOrMovesTheWindow(t *testing.T) {
	// The first window has 16 seconds from 0; the second was asked for from 990 and
	// has them from the keyframe before, at 988.
	for _, tt := range []struct {
		name        string
		fromSec     float64
		positionSec float64
		command     string
		moves       bool
	}{
		{"inside what is written", 0, 12, "seek", false},
		{"a little past what is written", 0, 46, "seek", false},
		{"far past what is written", 0, 47, "seek", true},
		{"at the window's start", 1000, 990, "seek", false},
		{"before the start that a member without the measured one knows", 1000, 989, "seek", true},
		{"a little past what is written from an earlier keyframe", 1000, 1034, "seek", false},
		{"far past what is written from an earlier keyframe", 1000, 1035, "seek", true},
		{"a play that puts a room back", 0, 1800, "play", true},
		{"a pause that puts a room back", 0, 1800, "pause", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newStreamRoomTest(t)
			s.detail()
			s.command("seek", tt.fromSec)
			before := s.detail().Stream
			s.fake.seekLandingFunc = returnSeekLanding(max(0, float64(before.StartSec)-2))
			s.window(before.Window, http.StatusOK)

			event := s.command(tt.command, tt.positionSec)
			must.Eq(t, "moved", event.Stream.Window != before.Window, tt.moves)
			must.Eq(t, "stream of the event and of the room", *event.Stream, *s.detail().Stream)
		})
	}
}

func TestWatchRoomStream_AFinishedStreamHoldsTheRestOfTheFilm(t *testing.T) {
	s := newStreamRoomTest(t)
	s.fake.plans = []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)}
	first := s.detail().Stream
	s.window(first.Window, http.StatusOK)
	must.Eq(t, "stream after a far seek", *s.command("seek", 5000).Stream, *first)
}

// The members of a room whose session is gone learn of the new window without a
// command, and only when the old start is no longer near the room.
func TestWatchRoomStream_ReplacesAWindowWhoseSessionIsGone(t *testing.T) {
	for _, tt := range []struct {
		name        string
		positionSec float64
		moves       bool
	}{
		{"near its start", 10, false},
		{"far from its start", 40, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newStreamRoomTest(t)
			first := s.detail().Stream
			s.window(first.Window, http.StatusOK)
			must.Eq(t, "stream after the seek", *s.command("seek", tt.positionSec).Stream, *first)
			s.events()

			s.app.HLS.invalidateFile(mediaKindMovie, s.room.MovieID)
			if !tt.moves {
				s.window(first.Window, http.StatusOK)
				must.Eq(t, "events", len(s.events()), 0)
				return
			}
			s.window(first.Window, http.StatusNotFound)
			events := s.events()
			must.Eq(t, "events", len(events), 1)
			must.Eq(t, "event", events[0].Type, "stream_changed")
			must.Eq(t, "start", events[0].Stream.StartSec, 30)
			must.Eq(t, "position", events[0].Playback.PositionSec, 40.0)
			must.Eq(t, "stream", *s.detail().Stream, *events[0].Stream)
		})
	}
}

// The late session of a request that is gone, as a page's is once the event named
// the next window, is stopped too.
func TestWatchRoomStream_AWindowTheRoomLeftWhileItStartedIsNotKept(t *testing.T) {
	s := newStreamRoomTest(t)
	started, proceed := make(chan struct{}, 1), make(chan struct{})
	s.fake.plans[0].Started, s.fake.plans[0].Continue = started, proceed
	first := s.detail().Stream

	ctx, leave := context.WithCancel(t.Context())
	answered := s.request(ctx, fmt.Sprintf("?window=%d", first.Window))
	<-started
	next := s.command("seek", 3600).Stream
	s.window(next.Window, http.StatusOK)
	leave()
	close(proceed)
	<-answered

	if s.app.HLS.runningRoom(s.room.ID, first.Window) != nil {
		t.Fatal("the late session was kept")
	}
	if s.app.HLS.runningRoom(s.room.ID, next.Window) == nil {
		t.Fatal("the room's session is gone")
	}
}

// Clients that know no windows, such as an older TV app, stay in the session they
// began with, wherever the others take the room.
func TestWatchRoomStream_WithoutAWindowStaysInTheRoomsFirstStream(t *testing.T) {
	s := newStreamRoomTest(t)
	first := s.detail().Stream
	before := s.manifest("", http.StatusOK)
	must.Eq(t, "a window in its URLs", strings.Contains(before.Body.String(), "window="), false)

	namesFirst := fmt.Sprintf("?window=%d", first.Window)

	next := s.command("seek", 3600).Stream
	s.file(namesFirst, http.StatusOK)
	must.Eq(t, "playlist after a far seek", s.manifest("", http.StatusOK).Body.String(), before.Body.String())
	must.Eq(t, "sessions while only they play", len(s.fake.Calls()), 1)

	s.fake.plans[1].StartErr = errors.New("no FFmpeg")
	s.window(next.Window, http.StatusInternalServerError)
	s.file(namesFirst, http.StatusOK)

	s.window(next.Window, http.StatusOK)
	s.window(first.Window, http.StatusNotFound)
	must.Eq(t, "playlist after another member's request", s.manifest("", http.StatusOK).Body.String(), before.Body.String())
	s.file("", http.StatusOK)
	s.file(namesFirst, http.StatusNotFound)
	s.command("seek", 7000)
	s.file(namesFirst, http.StatusNotFound)
	must.Eq(t, "sessions", len(s.fake.Calls()), 3)
}

// Also when the room moves on before their session is published, to its start too.
func TestWatchRoomStream_WithoutAWindowKeepsItsStreamWhileThatStarts(t *testing.T) {
	for _, tt := range []struct {
		name     string
		from, to float64
	}{
		{"the room's own", 0, 3600},
		{"one of theirs", 3600, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newStreamRoomTest(t)
			started, proceed := make(chan struct{}, 1), make(chan struct{})
			s.fake.plans[0].Started, s.fake.plans[0].Continue = started, proceed
			s.detail()
			s.command("seek", tt.from)
			first := s.request(t.Context(), "")
			<-started
			s.command("seek", tt.to)

			second := s.request(t.Context(), "")
			time.Sleep(3 * hlsSegmentPoll)
			close(proceed)
			must.Status(t, <-first, http.StatusOK)
			must.Status(t, <-second, http.StatusOK)
			s.file("", http.StatusOK)
			must.Eq(t, "sessions", len(s.fake.Calls()), 1)
		})
	}
}

// One of them found the room's own stream, which the room leaves and ends before
// that is recorded.
func TestWatchRoomStream_WithoutAWindowIsNotSentToAStreamThatEnded(t *testing.T) {
	s := newStreamRoomTest(t)
	first := s.detail().Stream
	s.window(first.Window, http.StatusOK)
	left := s.app.HLS.runningRoom(s.room.ID, first.Window)

	// Holds the request where it asks whether that stream runs.
	left.ExitMu.Lock()
	late := s.request(t.Context(), "")
	time.Sleep(3 * hlsSegmentPoll)
	moved, _ := s.app.WatchRoomHub.applyPlaybackEvent(s.viewer, "seek", 3600, nil, watchRoomStreamSpan{})
	next := s.request(t.Context(), fmt.Sprintf("?window=%d", moved.Stream.Window))
	for giveUp := time.Now().Add(5 * time.Second); s.app.HLS.get(roomHLSSessionKey(s.room.ID, first.Window)) != nil; time.Sleep(time.Millisecond) {
		if time.Now().After(giveUp) {
			left.ExitMu.Unlock()
			t.Fatal("the stream the room left was not ended")
		}
	}
	other := s.request(t.Context(), "")
	time.Sleep(3 * hlsSegmentPoll)
	left.ExitMu.Unlock()

	for _, answered := range []<-chan *httptest.ResponseRecorder{late, next, other} {
		must.Status(t, <-answered, http.StatusOK)
	}
	s.file("", http.StatusOK)
	must.Eq(t, "sessions", len(s.fake.Calls()), 3)
}

func TestWatchRoomStream_WithoutAWindowGivesWayOnAFullPool(t *testing.T) {
	s := newStreamRoomTestInMode(t, helpers.HLS_PROFILE_720P_3MBPS)
	s.app.HLS.cpuLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, 1)
	s.detail()
	s.manifest("", http.StatusOK)

	next := s.command("seek", 3600).Stream
	s.window(next.Window, http.StatusOK)
	s.manifest("", http.StatusServiceUnavailable)
	s.window(next.Window, http.StatusOK)
	must.Eq(t, "sessions", len(s.fake.Calls()), 2)
}

// The room can leave its first stream before a client that knows no windows asks.
func TestWatchRoomStream_WithoutAWindowTakesThePermitOfAStreamTheRoomLeft(t *testing.T) {
	s := newStreamRoomTestInMode(t, helpers.HLS_PROFILE_720P_3MBPS)
	s.app.HLS.cpuLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, 1)
	first := s.detail().Stream
	s.window(first.Window, http.StatusOK)
	s.command("seek", 3600)

	s.manifest("", http.StatusOK)
	s.file("", http.StatusOK)
	must.Eq(t, "sessions", len(s.fake.Calls()), 2)
}

// Its FFmpeg has the only permit before the registry has its session.
func TestWatchRoomStream_WithoutAWindowGivesWayWhileItStarts(t *testing.T) {
	s := newStreamRoomTestInMode(t, helpers.HLS_PROFILE_720P_3MBPS)
	s.app.HLS.cpuLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, 1)
	started, proceed := make(chan struct{}, 1), make(chan struct{})
	s.fake.plans[0].Started, s.fake.plans[0].Continue = started, proceed
	s.detail()
	older := s.request(t.Context(), "")
	<-started
	next := s.command("seek", 3600).Stream

	current := s.request(t.Context(), fmt.Sprintf("?window=%d", next.Window))
	select {
	case recorder := <-current:
		t.Fatalf("the room's window was answered %d while the older client's stream started", recorder.Code)
	case <-time.After(3 * hlsSegmentPoll):
	}
	close(proceed)
	must.Status(t, <-current, http.StatusOK)
	<-older
	s.manifest("", http.StatusServiceUnavailable)
	s.window(next.Window, http.StatusOK)
}

func TestWatchRoomStream_NobodyWaitsForTheStartThatWouldEndTheOlderClientsStream(t *testing.T) {
	s := newStreamRoomTestInMode(t, helpers.HLS_PROFILE_720P_3MBPS)
	s.app.HLS.cpuLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, 1)
	started, proceed := make(chan struct{}, 1), make(chan struct{})
	s.fake.plans[0].Started, s.fake.plans[0].Continue = started, proceed
	s.detail()
	older := s.request(t.Context(), "")
	<-started
	next := s.command("seek", 3600).Stream

	ctx, leave := context.WithCancel(t.Context())
	left := s.request(ctx, fmt.Sprintf("?window=%d", next.Window))
	time.Sleep(3 * hlsSegmentPoll)
	leave()
	close(proceed)
	must.Status(t, <-older, http.StatusOK)
	<-left
	s.file("", http.StatusOK)
}

func TestWatchRoomStream_CompleteOutputOfTheOlderClientsStays(t *testing.T) {
	s := newStreamRoomTestInMode(t, helpers.HLS_PROFILE_720P_3MBPS)
	s.app.HLS.cpuLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, 1)
	s.fake.plans[0].RunBinary = fakebin.Write(t, "ffmpeg", "exit 0")
	s.detail()
	next := s.command("seek", 3600).Stream
	s.manifest("", http.StatusOK)
	older := s.app.HLS.get(roomHLSSessionKey(s.room.ID, s.app.WatchRoomHub.wholeFilmWindow(s.room.ID)))
	for giveUp := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		exited, _ := older.exitStatus()
		if exited {
			break
		}
		if time.Now().After(giveUp) {
			t.Fatal("the older clients' stream did not finish")
		}
	}
	releaseOther, err := s.app.HLS.cpuLimiter.tryAcquire()
	must.NoErr(t, err)
	defer releaseOther()

	s.window(next.Window, http.StatusServiceUnavailable)
	s.file("", http.StatusOK)
}

// A start that the room has moved on from must not end the stream of the next one.
func TestWatchRoomStream_OnlyTheOlderClientsStreamGivesWay(t *testing.T) {
	s := newStreamRoomTest(t)
	oldest := s.detail().Stream.Window
	s.manifest("", http.StatusOK)
	late := s.command("seek", 3600).Stream.Window
	current := s.command("seek", 7000).Stream.Window

	hub := s.app.WatchRoomHub
	must.Eq(t, "to a window the room left", hub.givesWay(s.room.ID, oldest, late), false)
	must.Eq(t, "the room's window to a late one", hub.givesWay(s.room.ID, current, late), false)
	must.Eq(t, "to the room's window", hub.givesWay(s.room.ID, oldest, current), true)
	must.Eq(t, "one the room left to the room's window", hub.givesWay(s.room.ID, late, current), true)
	must.Eq(t, "one the room left to theirs", hub.givesWay(s.room.ID, late, oldest), true)
	must.Eq(t, "the room's window to theirs", hub.givesWay(s.room.ID, current, oldest), false)
}

// Members play what is left of the last window until the next one is requested.
func TestWatchRoomStream_WithoutAWindowEndsNoOtherStream(t *testing.T) {
	s := newStreamRoomTest(t)
	s.detail()
	last := s.command("seek", 3600).Stream
	namesLast := fmt.Sprintf("?window=%d", last.Window)
	s.window(last.Window, http.StatusOK)
	next := s.command("seek", 7000).Stream

	s.manifest("", http.StatusOK)
	s.file(namesLast, http.StatusOK)
	s.window(next.Window, http.StatusOK)
	s.file(namesLast, http.StatusNotFound)
}

func TestWatchRoomStream_WithoutAWindowCoversTheFilmFromZero(t *testing.T) {
	s := newStreamRoomTest(t)
	s.detail()
	next := s.command("seek", 3600).Stream
	s.window(next.Window, http.StatusOK)
	whole := s.manifest("", http.StatusOK)
	must.Eq(t, "actual start", whole.Header().Get(hlsActualStartHeader), "0.000")
	calls := s.fake.Calls()
	must.Eq(t, "sessions", len(calls), 2)
	must.Eq(t, "start", calls[1].StartSec, 0.0)
	path := fmt.Sprintf("/api/watch-rooms/%d/hls/segment_0.m4s?window=%d", s.room.ID, next.Window)
	must.Status(t, serveRequest(t, s.handler, http.MethodGet, path, ""), http.StatusOK)

	// Back at 0 the room's own stream would do, but theirs runs already.
	s.command("seek", 0)
	s.manifest("", http.StatusOK)
	must.Eq(t, "sessions after a seek back", len(s.fake.Calls()), 2)

	s.app.HLS.stopRoom(s.room.ID)
	must.Eq(t, "sessions of a stopped room", s.app.HLS.sessions.ItemCount(), 0)
}

func TestWatchRoomStream_RefusesAMalformedWindow(t *testing.T) {
	s := newStreamRoomTest(t)
	for _, window := range []string{"", "0", "-1", "x"} {
		for _, file := range []string{helpers.HLS_PLAYLIST_FILENAME, "segment_0.m4s"} {
			path := fmt.Sprintf("/api/watch-rooms/%d/hls/%s?window=%s", s.room.ID, file, window)
			must.Status(t, serveRequest(t, s.handler, http.MethodGet, path, ""), http.StatusBadRequest)
		}
	}
}

// A player cannot start past the end of a live playlist, and the room moves on
// while it waits.
func TestWatchRoomStream_WaitsForTheRoomsPosition(t *testing.T) {
	s := newStreamRoomTest(t)
	s.detail()
	s.fake.seekLandingFunc = returnSeekLanding(3570)
	stream := s.command("seek", 3600).Stream

	answered := s.request(t.Context(), fmt.Sprintf("?window=%d", stream.Window))
	var session *HLSSession
	for giveUp := time.Now().Add(5 * time.Second); session == nil; time.Sleep(time.Millisecond) {
		session = s.app.HLS.runningRoom(s.room.ID, stream.Window)
		if time.Now().After(giveUp) {
			t.Fatal("no session was created")
		}
	}
	stillWaits := func() {
		t.Helper()
		select {
		case recorder := <-answered:
			t.Fatalf("manifest answered %d before the room's position was written", recorder.Code)
		case <-time.After(3 * hlsSegmentPoll):
		}
	}
	stillWaits()
	must.Eq(t, "stream", *s.command("seek", 3609).Stream, *stream)
	writeLiveHLSPlaylist(t, session.TempDir, uniformSegments(9, 4)...)
	stillWaits()
	writeLiveHLSPlaylist(t, session.TempDir, uniformSegments(11, 4)...)
	recorder := <-answered
	must.Status(t, recorder, http.StatusOK)
	must.Eq(t, "segments", publishedSegments(recorder), 11)
}

// A lone viewer whose link broke for a moment comes back while the stream runs.
func TestWatchRoomStream_OutlivesAnEmptyRoom(t *testing.T) {
	s := newStreamRoomTest(t)
	s.detail()
	stream := s.command("seek", 3600).Stream
	s.window(stream.Window, http.StatusOK)

	s.app.WatchRoomHub.disconnect(s.viewer)
	s.viewer = newWatchRoomClient(nil, s.room.ID, userSummary{ID: 42})
	must.Eq(t, "connected", s.app.WatchRoomHub.connect(s.room.ID, s.viewer), true)
	snapshot := s.events()[0]
	must.Eq(t, "position", snapshot.Playback.PositionSec, 3600.0)
	must.Eq(t, "stream of the snapshot", *snapshot.Stream, *stream)
	must.Eq(t, "stream of the room put back", *s.command("play", 3605).Stream, *stream)
	must.Eq(t, "start for a viewer who starts over", s.command("seek", 0).Stream.StartSec, 0)
}

// Nobody is told to load a stream that lacks the start of the film.
func TestWatchRoomStream_AFilmThatEndedStartsOver(t *testing.T) {
	for _, tt := range []struct {
		name     string
		left     float64
		position float64
		start    int
	}{
		{"at the end", 5399.5, 0, 0},
		{"before the end", 5390, 5390, 5380},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newStreamRoomTest(t)
			s.app.WatchRoomHub.sessions[s.room.ID].state.movieDurationSec = 5400
			s.detail()
			s.command("seek", tt.left)
			must.Eq(t, "place to save", s.app.WatchRoomHub.disconnect(s.viewer), true)

			must.Eq(t, "start of the stream", s.detail().Stream.StartSec, tt.start)
			s.viewer = newWatchRoomClient(nil, s.room.ID, userSummary{ID: 42})
			must.Eq(t, "connected", s.app.WatchRoomHub.connect(s.room.ID, s.viewer), true)
			must.Eq(t, "position", s.events()[0].Playback.PositionSec, tt.position)
		})
	}
}

// Right after a restart too, when no request has told the hub of the room.
func TestWatchRoomStream_NewSettingsStartWhereTheRoomWasLeft(t *testing.T) {
	s := newStreamRoomTest(t)
	s.command("seek", 3600)
	must.Eq(t, "place to save", s.app.WatchRoomHub.disconnect(s.viewer), true)
	s.app.saveWatchRoomPlace(s.room.ID)
	s.app.WatchRoomHub = NewWatchRoomHub()

	owner := database.GetWatchRoomForMemberParams{ID: s.room.ID, UserID: 42}
	request := watchRoomSettingsRequest{Mode: helpers.HLS_PROFILE_720P_3MBPS}
	must.NoErr(t, s.app.changeWatchRoomSettings(context.Background(), owner, request))

	stream, ok := s.app.WatchRoomHub.stream(s.room.ID)
	must.Eq(t, "room has a stream window", ok, true)
	must.Eq(t, "start of the stream", stream.StartSec, 3590)
}

// Neither the row nor a copy of it from before may bring the old place back.
func TestWatchRoom_AnotherFileForgetsThePlace(t *testing.T) {
	s := newStreamRoomTest(t)
	s.command("seek", 3600)
	s.app.WatchRoomHub.disconnect(s.viewer)
	s.app.saveWatchRoomPlace(s.room.ID)
	before := loadTestRoom(t, s.app, s.room.ID, 42)
	must.Eq(t, "stored position", before.PositionSec, 3600.0)

	s.app.stopWatchRooms([]int64{s.room.ID})
	s.app.WatchRoomHub.settingsOf(before)

	must.Eq(t, "position", s.app.WatchRoomHub.positionSec(s.room.ID), 0.0)
	must.Eq(t, "stored position", loadTestRoom(t, s.app, s.room.ID, 42).PositionSec, 0.0)
}

func TestWatchRoomWebSocket_NamesTheStream(t *testing.T) {
	app := setupTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	server := setupWatchRoomWSTestServer(t, app)
	for _, mode := range []string{watchRoomPlaybackModeDirect, helpers.HLS_PROFILE_720P_3MBPS} {
		room := createTestRoomWithMode(t, app, ownerID, movieID, mode)
		addMembersToRoom(t, app, room.ID, ownerID)
		conn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
		snapshot := readUntilEventType(t, conn, "room_snapshot")
		must.NoErr(t, conn.WriteJSON(map[string]any{"type": "seek", "position_sec": 100}))
		changed := readUntilEventType(t, conn, watchRoomPlaybackChangedEvent)

		if mode == watchRoomPlaybackModeDirect {
			if snapshot.Stream != nil || changed.Stream != nil {
				t.Fatalf("a direct room named streams %+v and %+v", snapshot.Stream, changed.Stream)
			}
			continue
		}
		must.Eq(t, "start of the snapshot's stream", snapshot.Stream.StartSec, 0)
		must.Eq(t, "start after the seek", changed.Stream.StartSec, 90)
		must.Eq(t, "a newer window", changed.Stream.Window > snapshot.Stream.Window, true)
	}
}
