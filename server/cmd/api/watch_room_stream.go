package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

const (
	hlsRoomWindowQueryParam = "window"
	// The window in the asset URLs of clients that know none, which can go on when
	// the room has left it.
	hlsRoomWholeFilmQueryParam = "whole_film"
	// So a short skip back after a far seek stays in the stream.
	watchRoomStreamRewindSec = 10
	// A place this close past the written output is reached sooner than a new
	// stream starts, and nobody has to load one.
	watchRoomStreamAheadSec = 30.0
	// Named by clients that know no windows: the hub's wholeFilm tells which it is.
	watchRoomWholeFilmWindow = int64(0)
)

// How long the first client back has to put a room that the server forgot where
// it was: a round trip, and its player's start.
var watchRoomPutBackWait = 3 * time.Second

// The room's current stream window: one HLS session with a fixed start that
// every member plays. Windows only grow, across restarts too unless the clock was
// set back, so a client never takes a new one for one it knows.
type watchRoomStream struct {
	Window   int64 `json:"window"`
	StartSec int   `json:"start_sec"`
}

// What a window can play now.
type watchRoomStreamSpan struct {
	window   int64
	startSec float64
	endSec   float64
}

func (stream watchRoomStream) emptySpan() watchRoomStreamSpan {
	start := float64(stream.StartSec)
	return watchRoomStreamSpan{window: stream.Window, startSec: start, endSec: start}
}

func (span watchRoomStreamSpan) holds(positionSec float64) bool {
	return positionSec >= span.startSec && positionSec <= span.endSec+watchRoomStreamAheadSec
}

// For windows and settings. Requires hub.mu.
func (hub *WatchRoomHub) nextNumberLocked() int64 {
	hub.lastNumber = max(hub.lastNumber+1, time.Now().UnixMilli())
	return hub.lastNumber
}

// Requires hub.mu.
func (hub *WatchRoomHub) startStreamLocked(roomID int64, positionSec float64) watchRoomStream {
	stream := watchRoomStream{
		Window:   hub.nextNumberLocked(),
		StartSec: max(0, int(positionSec)-watchRoomStreamRewindSec),
	}
	hub.streams[roomID] = stream
	return stream
}

// Whether the room's stream outlived its state and starts after its position,
// where no client can follow. Requires hub.mu.
func (hub *WatchRoomHub) strandedLocked(roomID int64) bool {
	session, connected := hub.sessions[roomID]
	stream, ok := hub.streams[roomID]
	return connected && ok && session.state.ChangedAt == nil && float64(stream.StartSec) > session.state.PositionSec
}

// Nobody has put the room back where its stream is, so the stream comes to it.
func (hub *WatchRoomHub) unstrand(roomID int64) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.closed || hub.ending[roomID] || !hub.strandedLocked(roomID) {
		return
	}
	hub.renewStreamLocked(roomID)
}

// Opens a window at the room's position and tells its members. Requires hub.mu.
func (hub *WatchRoomHub) renewStreamLocked(roomID int64) watchRoomStream {
	playback := hub.playbackLocked(roomID, time.Now().UTC())
	next := hub.startStreamLocked(roomID, playback.PositionSec)
	session, connected := hub.sessions[roomID]
	if connected {
		broadcastLocked(session, nil, watchRoomServerEvent{
			Type:     "stream_changed",
			RoomID:   roomID,
			Playback: &playback,
			Stream:   &next,
		})
	}
	return next
}

// Requires hub.mu. A room nobody is in is paused at 0.
func (hub *WatchRoomHub) playbackLocked(roomID int64, now time.Time) watchRoomPlaybackState {
	session, ok := hub.sessions[roomID]
	if !ok {
		return watchRoomPlaybackState{Paused: true, UpdatedAt: now}
	}
	return session.state.snapshot(now)
}

func (hub *WatchRoomHub) positionSec(roomID int64) float64 {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	return hub.playbackLocked(roomID, time.Now().UTC()).PositionSec
}

func (hub *WatchRoomHub) stream(roomID int64) (watchRoomStream, bool) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	stream, ok := hub.streams[roomID]
	return stream, ok
}

// Whether the room is over because it still has this window and these settings. If
// so, no command and no other window changes it until it is deleted or kept.
func (hub *WatchRoomHub) endUnchanged(roomID, window, settingsVersion int64) bool {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.streams[roomID].Window != window || hub.settings[roomID].Version != settingsVersion {
		return false
	}
	hub.ending[roomID] = true
	return true
}

func (hub *WatchRoomHub) keepRoom(roomID int64) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	delete(hub.ending, roomID)
}

func (hub *WatchRoomHub) wholeFilmWindow(roomID int64) int64 {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	return hub.wholeFilm[roomID]
}

// Chosen and recorded in one step, for a caller that found no session of these
// clients: the room's own window while that starts at 0, else the one they had.
// One of theirs is never shared with a session of older settings.
func (hub *WatchRoomHub) startWholeFilm(roomID int64) int64 {
	hub.mu.Lock()
	defer hub.mu.Unlock()

	stream, ok := hub.streams[roomID]
	_, opened := hub.wholeFilm[roomID]
	if ok && stream.StartSec == 0 {
		hub.wholeFilm[roomID] = stream.Window
	} else if !opened {
		hub.wholeFilm[roomID] = hub.nextNumberLocked()
	}
	return hub.wholeFilm[roomID]
}

// False once the room has moved on from the window and no client that knows no
// windows plays it.
func (hub *WatchRoomHub) playsWindow(roomID, window int64) bool {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	return window == hub.streams[roomID].Window || window == hub.wholeFilm[roomID]
}

// Whether a window's session ends when `next` starts. Only the room's present
// window replaces others: members play what is left of the last one until then.
func (hub *WatchRoomHub) replaced(roomID, window, next int64) bool {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	return next == hub.streams[roomID].Window && window != next && window != hub.wholeFilm[roomID]
}

// Whether a window's session ends so that `next` can start on a full server: the
// one of clients that know no windows for the room's present window, and one that
// the room has left for any.
func (hub *WatchRoomHub) givesWay(roomID, window, next int64) bool {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	present := hub.streams[roomID].Window
	if window == next || window == present {
		return false
	}
	return next == present || window != hub.wholeFilm[roomID]
}

// Not a stream of clients that know no windows: its number can be above the room's.
func (hub *WatchRoomHub) markStarted(roomID, window int64) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if window == hub.streams[roomID].Window {
		hub.started[roomID] = window
	}
}

// Until the next window is started, members still play what is left of this one.
func (hub *WatchRoomHub) leftWindow(roomID, window int64) bool {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	return window < hub.started[roomID]
}

// The room's window, for a caller that found no session of `idle`: that one
// stays if it would still start near the room, and is replaced otherwise.
func (hub *WatchRoomHub) startableStream(roomID int64, idle int64) watchRoomStream {
	hub.mu.Lock()
	defer hub.mu.Unlock()

	playback := hub.playbackLocked(roomID, time.Now().UTC())
	stream, ok := hub.streams[roomID]
	stays := stream.Window != idle || stream.emptySpan().holds(playback.PositionSec) || hub.ending[roomID]
	if ok && stays {
		return stream
	}
	if !ok {
		return hub.startStreamLocked(roomID, playback.PositionSec)
	}
	return hub.renewStreamLocked(roomID)
}

// Read before the hub's lock is taken: it can wait for the disk.
func (app *Application) watchRoomStreamSpan(roomID int64) watchRoomStreamSpan {
	stream, ok := app.WatchRoomHub.stream(roomID)
	if !ok {
		return watchRoomStreamSpan{}
	}
	session := app.HLS.runningRoom(roomID, stream.Window)
	if session == nil {
		return stream.emptySpan()
	}
	start, end := session.playableSpan()
	return watchRoomStreamSpan{window: stream.Window, startSec: start, endSec: end}
}

// The window of an HLS room, opened or moved to the room's position when no
// session serves it.
func (app *Application) currentWatchRoomStream(roomID int64) watchRoomStream {
	stream, ok := app.WatchRoomHub.stream(roomID)
	if ok && app.HLS.runningRoom(roomID, stream.Window) != nil {
		return stream
	}
	return app.WatchRoomHub.startableStream(roomID, stream.Window)
}

// Null for a direct room. Requires watchRoomSettingsMu since the row was read.
func (app *Application) watchRoomStreamOf(room database.WatchRoom) *watchRoomStream {
	if room.PlaybackMode == watchRoomPlaybackModeDirect {
		return nil
	}
	stream := app.currentWatchRoomStream(room.ID)
	return &stream
}

// A room's row with what the hub knows of it.
type playingWatchRoom struct {
	database.WatchRoom
	stream          *watchRoomStream
	settingsVersion int64
}

// Requires watchRoomSettingsMu since the row was read.
func (app *Application) playingWatchRoomOf(room database.WatchRoom) playingWatchRoom {
	return playingWatchRoom{
		WatchRoom:       room,
		stream:          app.watchRoomStreamOf(room),
		settingsVersion: app.WatchRoomHub.settingsOf(room).Version,
	}
}

func (app *Application) loadPlayingWatchRoomForRequest(w http.ResponseWriter, r *http.Request) (playingWatchRoom, int64, bool) {
	app.watchRoomSettingsMu.RLock()
	defer app.watchRoomSettingsMu.RUnlock()

	room, userID, ok := app.loadAuthorizedWatchRoomForRequest(w, r)
	if !ok {
		return playingWatchRoom{}, 0, false
	}
	return app.playingWatchRoomOf(room), userID, true
}

// A manifest request for an HLS room.
type watchRoomStreamRequest struct {
	room   database.WatchRoom
	window int64
	// The room's own; unset for clients that know no windows.
	stream        watchRoomStream
	sourceVersion int64
}

func (app *Application) loadWatchRoomStreamRequest(w http.ResponseWriter, r *http.Request) (watchRoomStreamRequest, bool) {
	app.watchRoomSettingsMu.RLock()
	defer app.watchRoomSettingsMu.RUnlock()

	room, _, ok := app.loadAuthorizedWatchRoomForRequest(w, r)
	if !ok {
		return watchRoomStreamRequest{}, false
	}
	if room.PlaybackMode == watchRoomPlaybackModeDirect {
		helpers.ErrorJSON(w, errors.New("this room uses direct playback"), http.StatusBadRequest)
		return watchRoomStreamRequest{}, false
	}
	window, ok := parseWatchRoomWindow(w, r)
	if !ok {
		return watchRoomStreamRequest{}, false
	}
	request := watchRoomStreamRequest{room: room, window: window, sourceVersion: app.WatchRoomHub.settingsOf(room).SourceVersion}
	if window == watchRoomWholeFilmWindow {
		return request, true
	}
	request.stream = app.currentWatchRoomStream(room.ID)
	if window != request.stream.Window {
		writeHLSSessionError(w, errHLSSessionNotFound)
		return watchRoomStreamRequest{}, false
	}
	return request, true
}

// The snapshot names the room's settings and stream, so those are there first. A
// viewer who lost the room meanwhile is connected all the same, to be told why the
// socket closes.
func (app *Application) connectWatchRoomClient(ctx context.Context, client *watchRoomClient) bool {
	app.watchRoomSettingsMu.RLock()
	defer app.watchRoomSettingsMu.RUnlock()

	room, err := app.loadAuthorizedWatchRoom(ctx, client.roomID, client.user.ID)
	if err == nil {
		app.playingWatchRoomOf(room)
		app.watchRoomDurationMu.Lock()
		defer app.watchRoomDurationMu.Unlock()
		client.movieDurationSec = app.readWatchRoomMovieDuration(ctx, room.MovieID)
	}
	return app.WatchRoomHub.connect(client.roomID, client)
}

func parseWatchRoomWindow(w http.ResponseWriter, r *http.Request) (int64, bool) {
	query := r.URL.Query()
	if !query.Has(hlsRoomWindowQueryParam) {
		return watchRoomWholeFilmWindow, true
	}
	window, err := strconv.ParseInt(query.Get(hlsRoomWindowQueryParam), 10, 64)
	if err != nil || window <= 0 {
		helpers.ErrorJSON(w, errors.New("invalid window"), http.StatusBadRequest)
		return 0, false
	}
	return window, true
}

func (app *Application) requestedWatchRoomSession(ctx context.Context, request watchRoomStreamRequest, audioStreams []database.AudioStream) (*HLSSession, error) {
	if request.window == watchRoomWholeFilmWindow {
		return app.wholeFilmWatchRoomSession(ctx, request, audioStreams)
	}
	return app.GetOrCreateRoomHLSSession(ctx, request.room, request.stream, nil, audioStreams)
}

// Clients that know no windows stay in the one they have while its session starts
// or runs: another from 0 would be written again up to where they are. One flight
// for all of them, so none chooses while the session of another's choice starts.
func (app *Application) wholeFilmWatchRoomSession(ctx context.Context, request watchRoomStreamRequest, audioStreams []database.AudioStream) (*HLSSession, error) {
	key := fmt.Sprintf("room:%d:whole-film:%d", request.room.ID, request.sourceVersion)
	return app.HLS.flight(ctx, key, func() (*HLSSession, error) {
		window, ok := app.wholeFilmWatchRoomWindow(request)
		if !ok {
			return nil, errHLSSessionNotFound
		}
		return app.GetOrCreateRoomHLSSession(ctx, request.room, watchRoomStream{Window: window}, nil, audioStreams)
	})
}

// False when the room has other settings than the request was read with.
func (app *Application) wholeFilmWatchRoomWindow(request watchRoomStreamRequest) (int64, bool) {
	app.watchRoomSettingsMu.RLock()
	defer app.watchRoomSettingsMu.RUnlock()

	roomID := request.room.ID
	if app.WatchRoomHub.settingsOf(request.room).SourceVersion != request.sourceVersion {
		return 0, false
	}
	window := app.WatchRoomHub.wholeFilmWindow(roomID)
	if app.HLS.runningRoom(roomID, window) != nil {
		return window, true
	}
	// Opens the room's window if it has none.
	app.currentWatchRoomStream(roomID)
	return app.WatchRoomHub.startWholeFilm(roomID), true
}
