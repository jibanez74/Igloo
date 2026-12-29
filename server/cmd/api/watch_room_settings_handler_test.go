package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
	"igloo/cmd/internal/scanner"

	"github.com/gorilla/websocket"
)

func TestIsValidPlaybackMode(t *testing.T) {
	tests := []struct {
		mode  string
		valid bool
	}{
		{"direct", true},
		{"remux", true},
		{"1080p_8mbps", true},
		{"720p_3mbps", true},
		{"", false},
		{"unknown", false},
		{"hls", false},
	}

	for _, tt := range tests {
		t.Run(tt.mode, func(t *testing.T) {
			if got := isValidPlaybackMode(tt.mode); got != tt.valid {
				t.Errorf("isValidPlaybackMode(%q) = %v, want %v", tt.mode, got, tt.valid)
			}
		})
	}
}

func TestDirectPlayAudioSelectionUnambiguous(t *testing.T) {
	stream := func(isDefault bool) database.AudioStream {
		return database.AudioStream{IsDefault: isDefault}
	}

	cases := []struct {
		name    string
		streams []database.AudioStream
		want    bool
	}{
		{name: "no streams", streams: nil, want: true},
		{name: "single stream", streams: []database.AudioStream{stream(false)}, want: true},
		{name: "multiple streams, no defaults", streams: []database.AudioStream{stream(false), stream(false)}, want: true},
		{name: "single default on stream 0", streams: []database.AudioStream{stream(true), stream(false)}, want: true},
		{name: "single default on non-zero index", streams: []database.AudioStream{stream(false), stream(true)}, want: false},
		{name: "multiple defaults", streams: []database.AudioStream{stream(true), stream(true)}, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := directPlayAudioSelectionUnambiguous(tc.streams)
			if got != tc.want {
				t.Errorf("directPlayAudioSelectionUnambiguous = %v, want %v", got, tc.want)
			}
		})
	}
}

func settingsRequest(roomID int64, body string) *http.Request {
	return newOpenAPIJSONRequest(http.MethodPut, fmt.Sprintf("/api/watch-rooms/%d/settings", roomID), body)
}

func loadTestRoom(t *testing.T, app *Application, roomID, userID int64) database.WatchRoom {
	t.Helper()
	room, err := app.Queries.GetWatchRoomForMember(context.Background(), database.GetWatchRoomForMemberParams{ID: roomID, UserID: userID})
	must.NoErr(t, err, "load room")
	return room
}

// The members hear what the room plays now and go on from the same position; a
// request that changes nothing stays silent.
func TestUpdateWatchRoomSettings_TellsEveryMember(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()
	ownerID, movieID := createTestUserAndMovie(t, app)
	insertWatchRoomTestVideoStream(t, app, movieID, "High")
	insertWatchRoomAudioStreams(t, app, movieID, 2)
	insertTestSubtitle(t, app, movieID, 5, "subrip", "spa")
	guest := createTestUser(t, app, "Guest", "settings-guest@example.com", false)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID, guest.ID)
	server := setupWatchRoomWSTestServer(t, app)

	ownerConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer ownerConn.Close()
	readUntilEventType(t, ownerConn, "room_snapshot")
	guestConn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, guest.ID)
	defer guestConn.Close()
	firstVersion := readUntilEventType(t, guestConn, "room_snapshot").Settings.Version
	err := guestConn.WriteJSON(map[string]any{"type": "seek", "position_sec": 40})
	must.NoErr(t, err)
	changedAt := readUntilEventType(t, guestConn, "playback_changed").Playback.ChangedAt

	_, err = app.loadAuthorizedWatchRoom(ctx, room.ID, guest.ID)
	must.NoErr(t, err)

	cookie := newAuthSessionCookie(t, app, ownerID)
	update := func(body string) watchRoomDetail {
		t.Helper()
		req := settingsRequest(room.ID, body)
		req.AddCookie(cookie)
		w := serveOpenAPIExchange(t, app.Router, "updateWatchRoomSettings", req, http.StatusOK)
		var envelope struct {
			Data struct {
				Room watchRoomDetail `json:"room"`
			} `json:"data"`
		}
		decodeErr := json.Unmarshal(w.Body.Bytes(), &envelope)
		must.NoErr(t, decodeErr)
		return envelope.Data.Room
	}

	body := `{"mode":"remux","audio_track":1,"subtitle_track":0}`
	detail := update(body)
	if detail.PlaybackMode != "remux" || detail.AudioTrack != 1 || detail.SubtitleTrack == nil || *detail.SubtitleTrack != 0 {
		t.Fatalf("response = %+v", detail)
	}
	if detail.SettingsVersion <= firstVersion {
		t.Fatalf("version = %d, want one above the snapshot's %d", detail.SettingsVersion, firstVersion)
	}
	if isWatchRoomAuthCached(app, room.ID, guest.ID) {
		t.Fatal("the guest's cached row kept the old settings")
	}

	stored := loadTestRoom(t, app, room.ID, ownerID)
	wantPins := database.UpdateWatchRoomSettingsParams{
		ID:                  room.ID,
		PlaybackMode:        "remux",
		AudioTrack:          1,
		SubtitleTrack:       sql.NullInt64{Int64: 0, Valid: true},
		AudioStreamIndex:    sql.NullInt64{Int64: 2, Valid: true},
		AudioLanguage:       sql.NullString{String: "spa", Valid: true},
		SubtitleStreamIndex: sql.NullInt64{Int64: 5, Valid: true},
		SubtitleLanguage:    sql.NullString{String: "spa", Valid: true},
	}
	must.Eq(t, "stored settings", watchRoomSettingsOf(stored), wantPins)

	event := readUntilEventType(t, guestConn, "settings_changed")
	ownerEvent := readUntilEventType(t, ownerConn, "settings_changed")
	for _, got := range []watchRoomWSTestEvent{event, ownerEvent} {
		if got.Settings == nil || got.Settings.PlaybackMode != "remux" || got.Settings.AudioTrack != 1 ||
			got.Settings.SubtitleTrack == nil || *got.Settings.SubtitleTrack != 0 {
			t.Fatalf("settings_changed settings = %+v", got.Settings)
		}
		must.Eq(t, "version of the event", got.Settings.Version, detail.SettingsVersion)
		if got.Playback == nil || got.Playback.PositionSec != 40 || !got.Playback.Paused {
			t.Fatalf("settings_changed playback = %+v, want the room's own", got.Playback)
		}
		if got.Playback.ChangedAt == nil || !got.Playback.ChangedAt.Equal(*changedAt) {
			t.Fatalf("changed_at = %v, want the last command's %v", got.Playback.ChangedAt, changedAt)
		}
	}

	// The next message is the subtitle change's: the repeated request sent none.
	must.Eq(t, "version after the same request", update(body).SettingsVersion, detail.SettingsVersion)
	err = guestConn.WriteJSON(map[string]any{"type": "join"})
	must.NoErr(t, err)
	snapshot := readUntilEventType(t, guestConn, "room_snapshot")
	must.Eq(t, "settings of a later snapshot", reflect.DeepEqual(snapshot.Settings, event.Settings), true)
	update(`{"mode":"remux","audio_track":1}`)
	next := readUntilEventType(t, guestConn, "settings_changed")
	if next.Settings.SubtitleTrack != nil {
		t.Fatalf("an unchanged room announced its settings: %+v", next.Settings)
	}
}

func TestUpdateWatchRoomSettings_RefusesBadRequests(t *testing.T) {
	app := setupSessionTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	insertWatchRoomTestVideoStream(t, app, movieID, "High")
	insertWatchRoomAudioStreams(t, app, movieID, 2)
	guest := createTestUser(t, app, "Guest", "settings-refused@example.com", false)
	outsider := createTestUser(t, app, "Outsider", "settings-outsider@example.com", false)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID, guest.ID)

	const valid = `{"mode":"remux","audio_track":1}`
	tests := []struct {
		name   string
		caller int64
		roomID int64
		body   string
		want   int
		// The contract already refuses the body, so only the answer is checked.
		outsideSchema bool
	}{
		{name: "member", caller: guest.ID, roomID: room.ID, body: valid, want: http.StatusForbidden},
		{name: "stranger", caller: outsider.ID, roomID: room.ID, body: valid, want: http.StatusForbidden},
		{name: "unknown room", caller: ownerID, roomID: room.ID + 100, body: valid, want: http.StatusNotFound},
		{name: "subtitles the movie lacks", caller: ownerID, roomID: room.ID, body: `{"mode":"remux","subtitle_track":0}`, want: http.StatusBadRequest},
		{name: "no mode", caller: ownerID, roomID: room.ID, body: `{"audio_track":1}`, want: http.StatusBadRequest, outsideSchema: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := settingsRequest(tt.roomID, tt.body)
			handler := authenticatedRouter(t, app, tt.caller)
			if !tt.outsideSchema {
				serveOpenAPIExchange(t, handler, "updateWatchRoomSettings", req, tt.want)
				return
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			assertOpenAPIResponse(t, "updateWatchRoomSettings", req, w)
			must.Status(t, w, tt.want)
		})
	}

	must.Eq(t, "stored settings", watchRoomSettingsOf(loadTestRoom(t, app, room.ID, ownerID)), watchRoomSettingsOf(room))
}

// Its members would all be left with a stream that the server refuses to start.
func TestUpdateWatchRoomSettings_RefusesAStreamTheMovieCannotHave(t *testing.T) {
	for _, tt := range []struct {
		name, statement, mode string
		status                int
	}{
		{"no length", "UPDATE movies SET duration = NULL", "direct", http.StatusBadRequest},
		{"no video", "DELETE FROM video_streams", "direct", http.StatusBadRequest},
		{"no length, nothing changed", "UPDATE movies SET duration = NULL", "remux", http.StatusOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app := setupSessionTestApp(t)
			ownerID, movieID := createTestUserAndMovie(t, app)
			insertWatchRoomTestVideoStream(t, app, movieID, "High")
			room := createTestRoomWithMode(t, app, ownerID, movieID, tt.mode)
			addMembersToRoom(t, app, room.ID, ownerID)
			_, err := app.DB.ExecContext(t.Context(), tt.statement)
			must.NoErr(t, err)
			before := app.WatchRoomHub.settingsOf(room)

			req := settingsRequest(room.ID, `{"mode":"remux"}`)
			serveOpenAPIExchange(t, authenticatedRouter(t, app, ownerID), "updateWatchRoomSettings", req, tt.status)

			must.Eq(t, "stored settings", watchRoomSettingsOf(loadTestRoom(t, app, room.ID, ownerID)), watchRoomSettingsOf(room))
			must.Eq(t, "version", app.WatchRoomHub.settingsOf(room).Version, before.Version)
		})
	}
}

// A replaced file moved the pinned track. The same choice again pins the file's
// current tracks, and the room plays.
func TestUpdateWatchRoomSettings_RepairsARoomWithChangedTracks(t *testing.T) {
	app := setupSessionTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	insertWatchRoomTestVideoStream(t, app, movieID, "High")
	insertWatchRoomAudioStreams(t, app, movieID, 1)
	handler := authenticatedRouter(t, app, ownerID)
	room := createTestRoomWithMode(t, app, ownerID, movieID, "remux")
	addMembersToRoom(t, app, room.ID, ownerID)
	const body = `{"mode":"remux"}`
	serveOpenAPIExchange(t, handler, "updateWatchRoomSettings", settingsRequest(room.ID, body), http.StatusOK)
	version := app.WatchRoomHub.settingsOf(room).Version

	_, err := app.DB.Exec(`UPDATE audio_streams SET stream_index = 4 WHERE movie_id = ?`, movieID)
	must.NoErr(t, err)
	_, err = app.verifyWatchRoomStreamPins(context.Background(), loadTestRoom(t, app, room.ID, ownerID))
	if !errors.Is(err, errWatchRoomStreamDrift) {
		t.Fatalf("pin check = %v, want the drift", err)
	}

	serveOpenAPIExchange(t, handler, "updateWatchRoomSettings", settingsRequest(room.ID, body), http.StatusOK)
	_, err = app.verifyWatchRoomStreamPins(context.Background(), loadTestRoom(t, app, room.ID, ownerID))
	must.NoErr(t, err, "pin check after the repair")
	repaired := app.WatchRoomHub.settingsOf(room).Version
	if repaired <= version {
		t.Fatalf("version after the repair = %d, want one above %d", repaired, version)
	}
}

// For a test that holds the settings for reading: no other reader gets in once a
// writer waits.
func waitForSettingsWriter(t *testing.T, app *Application) {
	t.Helper()
	for giveUp := time.Now().Add(5 * time.Second); app.watchRoomSettingsMu.TryRLock(); time.Sleep(time.Millisecond) {
		app.watchRoomSettingsMu.RUnlock()
		if time.Now().After(giveUp) {
			t.Fatal("nothing waited to write the settings")
		}
	}
}

// The scan commits while the owner's save waits for its turn: the answer is about
// the tracks that the file has then.
func TestUpdateWatchRoomSettings_ChecksTheTracksItPins(t *testing.T) {
	tests := []struct {
		name string
		scan string
		// The request says which tracks the owner saw.
		named bool
		want  int
	}{
		{name: "moved", scan: `UPDATE audio_streams SET stream_index = stream_index + 3 WHERE movie_id = ?`, want: http.StatusOK},
		{name: "gone", scan: `DELETE FROM audio_streams WHERE stream_index = 2 AND movie_id = ?`, want: http.StatusBadRequest},
		{name: "gone, named", scan: `DELETE FROM audio_streams WHERE stream_index = 2 AND movie_id = ?`, named: true, want: http.StatusConflict},
		{name: "another audio track there", scan: `UPDATE audio_streams SET id = id + 100 WHERE movie_id = ?`, named: true, want: http.StatusConflict},
		{name: "another subtitle track there", scan: `UPDATE subtitles SET id = id + 100 WHERE movie_id = ?`, named: true, want: http.StatusConflict},
		{name: "the same tracks", scan: `UPDATE movies SET title = title WHERE id = ?`, named: true, want: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupSessionTestApp(t)
			ownerID, movieID := createTestUserAndMovie(t, app)
			insertWatchRoomTestVideoStream(t, app, movieID, "High")
			insertWatchRoomAudioStreams(t, app, movieID, 2)
			insertTestSubtitle(t, app, movieID, 5, "subrip", "eng")
			handler := authenticatedRouter(t, app, ownerID)
			room := createTestRoom(t, app, ownerID, movieID)
			addMembersToRoom(t, app, room.ID, ownerID)
			body := `{"mode":"remux","audio_track":1}`
			if tt.named {
				audio, err := app.Queries.GetAudioStreamsByMovieID(t.Context(), movieID)
				must.NoErr(t, err)
				subtitles, err := app.Queries.GetSubtitlesByMovieID(t.Context(), movieID)
				must.NoErr(t, err)
				body = fmt.Sprintf(`{"mode":"remux","audio_track":1,"audio_stream_id":%d,"subtitle_track":0,"subtitle_id":%d}`, audio[1].ID, subtitles[0].ID)
			}

			app.watchRoomSettingsMu.RLock()
			saved := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, settingsRequest(room.ID, body))
				saved <- w
			}()
			waitForSettingsWriter(t, app)
			_, err := app.DB.Exec(tt.scan, movieID)
			app.watchRoomSettingsMu.RUnlock()
			must.NoErr(t, err)

			must.Status(t, <-saved, tt.want)
			stored := loadTestRoom(t, app, room.ID, ownerID)
			if tt.want != http.StatusOK {
				must.Eq(t, "stored settings", watchRoomSettingsOf(stored), watchRoomSettingsOf(room))
				return
			}
			_, err = app.verifyWatchRoomStreamPins(context.Background(), stored)
			must.NoErr(t, err, "pin check after the save")
		})
	}
}

// Members ask for the new track as soon as they hear of the save, so nothing of the
// old file may be served by then.
func TestUpdateWatchRoomSettings_WaitsForAScanToClearItsCaches(t *testing.T) {
	app := setupSessionTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	insertWatchRoomTestVideoStream(t, app, movieID, "High")
	insertWatchRoomAudioStreams(t, app, movieID, 1)
	insertTestSubtitle(t, app, movieID, 5, "subrip", "eng")
	handler := authenticatedRouter(t, app, ownerID)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)
	_, err := app.movieStreamsFor(t.Context(), movieID)
	must.NoErr(t, err)
	oldCues := helpers.SubtitleCacheKey(string(mediaKindMovie), movieID, 5)
	app.SubtitleVTTCache.entries.Set(oldCues, []byte("WEBVTT\n"), subtitleCacheTTL)

	saved := make(chan *httptest.ResponseRecorder, 1)
	scan := scanner.TxRunner{DB: app.DB, Mu: &app.ScannerDBMu, Queries: app.Queries}
	err = scan.Run(t.Context(), func(*database.Queries) error { return nil }, func() {
		_, err := app.DB.Exec(`UPDATE subtitles SET language = 'spa' WHERE movie_id = ?`, movieID)
		must.NoErr(t, err)
		go func() {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, settingsRequest(room.ID, `{"mode":"remux","subtitle_track":0}`))
			_, stale := app.SubtitleVTTCache.entries.Get(oldCues)
			if stale {
				t.Error("the save answered while the old file's subtitles were still served")
			}
			saved <- w
		}()
		time.Sleep(200 * time.Millisecond)
		app.invalidateCommittedMovie(movieID)
	})
	must.NoErr(t, err)

	must.Status(t, <-saved, http.StatusOK)
	stored := loadTestRoom(t, app, room.ID, ownerID)
	must.Eq(t, "subtitle language", stored.SubtitleLanguage.String, "spa")
	_, err = app.verifyWatchRoomStreamPins(context.Background(), stored)
	must.NoErr(t, err, "pin check after the save")
}

// A start of the replaced file can still be under way: in the room's next window it is
// not the one that is served.
func TestUpdateWatchRoomSettings_LeavesTheStreamOfAReplacedFile(t *testing.T) {
	for _, tt := range []struct {
		name, scan, save string
		moves            bool
		// The replaced file has no audio, and its subtitles no language.
		bare bool
	}{
		{"the audio track moved", `UPDATE audio_streams SET stream_index = stream_index + 9 WHERE movie_id = ?`, `{"mode":"remux","subtitle_track":0}`, true, false},
		{"a silent film got audio", `INSERT INTO audio_streams (movie_id, stream_index, codec, bit_rate, channels) VALUES (?, 1, 'aac', 2, 2)`, `{"mode":"remux","subtitle_track":0}`, true, true},
		{"the subtitles got a language", `UPDATE subtitles SET language = 'spa' WHERE movie_id = ?`, `{"mode":"remux","subtitle_track":0}`, true, true},
		{"the subtitles moved", `UPDATE subtitles SET stream_index = stream_index + 9 WHERE movie_id = ?`, `{"mode":"remux","subtitle_track":0}`, true, false},
		{"the subtitles moved, others chosen", `UPDATE subtitles SET stream_index = stream_index + 9 WHERE movie_id = ?`, `{"mode":"remux","subtitle_track":1}`, true, false},
		{"the subtitles moved, none chosen", `UPDATE subtitles SET stream_index = stream_index + 9 WHERE movie_id = ?`, `{"mode":"remux"}`, true, false},
		{"the same file, others chosen", `UPDATE movies SET title = title WHERE id = ?`, `{"mode":"remux","subtitle_track":1}`, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app := setupSessionTestApp(t)
			ownerID, movieID := createTestUserAndMovie(t, app)
			insertWatchRoomTestVideoStream(t, app, movieID, "High")
			insertWatchRoomAudioStreams(t, app, movieID, 1)
			insertTestSubtitle(t, app, movieID, 5, "subrip", "eng")
			insertTestSubtitle(t, app, movieID, 6, "subrip", "spa")
			if tt.bare {
				_, err := app.DB.Exec(`DELETE FROM audio_streams; UPDATE subtitles SET language = NULL`)
				must.NoErr(t, err)
			}
			handler := authenticatedRouter(t, app, ownerID)
			room := createTestRoomWithMode(t, app, ownerID, movieID, "remux")
			addMembersToRoom(t, app, room.ID, ownerID)
			serveOpenAPIExchange(t, handler, "updateWatchRoomSettings", settingsRequest(room.ID, `{"mode":"remux","subtitle_track":0}`), http.StatusOK)
			first := roomWindow(t, app, room.ID)

			_, err := app.DB.Exec(tt.scan, movieID)
			must.NoErr(t, err)
			app.invalidateCommittedMovie(movieID)
			serveOpenAPIExchange(t, handler, "updateWatchRoomSettings", settingsRequest(room.ID, tt.save), http.StatusOK)

			must.Eq(t, "another window", roomWindow(t, app, room.ID) != first, tt.moves)
			settings := app.WatchRoomHub.settings[room.ID]
			must.Eq(t, "another source", settings.SourceVersion == settings.Version, tt.moves)
		})
	}
}

// A repair gives the room another file, and everybody stays connected.
func TestUpdateWatchRoomSettings_GoesOnToTheEndOfTheNewFile(t *testing.T) {
	app := setupTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	insertWatchRoomTestVideoStream(t, app, movieID, "High")
	insertWatchRoomAudioStreams(t, app, movieID, 1)
	_, err := app.DB.Exec(`UPDATE movies SET duration = 120 WHERE id = ?`, movieID)
	must.NoErr(t, err)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)
	handler := authenticatedRouter(t, app, ownerID)
	serveOpenAPIExchange(t, handler, "updateWatchRoomSettings", settingsRequest(room.ID, `{"mode":"direct"}`), http.StatusOK)
	// As a restart of the server does.
	delete(app.WatchRoomHub.settings, room.ID)
	server := setupWatchRoomWSTestServer(t, app)
	conn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer conn.Close()
	send := func(message string) {
		must.NoErr(t, conn.WriteMessage(websocket.TextMessage, []byte(message)))
	}
	snapshot := readUntilEventType(t, conn, "room_snapshot")
	must.Eq(t, "length in the snapshot", *snapshot.Playback.MovieDurationSec, 120.0)
	must.Eq(t, "source after a restart", snapshot.Settings.SourceVersion, 0)
	send(`{"type":"play","position_sec":150}`)
	must.Eq(t, "place in the old file", readUntilEventType(t, conn, "playback_changed").Playback.PositionSec, 120.0)

	_, err = app.DB.Exec(`UPDATE movies SET duration = 180; UPDATE audio_streams SET stream_index = stream_index + 9`)
	must.NoErr(t, err)
	app.invalidateCommittedMovie(movieID)
	serveOpenAPIExchange(t, handler, "updateWatchRoomSettings", settingsRequest(room.ID, `{"mode":"direct"}`), http.StatusOK)
	// Not at the place that the clock would have without the old end.
	change := readUntilEventType(t, conn, "settings_changed")
	must.Eq(t, "source of the repair", change.Settings.SourceVersion, change.Settings.Version)
	event := change.Playback
	repaired := event.PositionSec
	must.Eq(t, "place after the repair", repaired, 120.0)
	must.Eq(t, "length after the repair", *event.MovieDurationSec, 180.0)
	time.Sleep(20 * time.Millisecond)
	send(`{"type":"join"}`)
	later := readUntilEventType(t, conn, "room_snapshot").Playback.PositionSec
	if later <= repaired || later > 130 {
		t.Fatalf("place a moment later = %v, want the clock to go on from %v", later, repaired)
	}

	// This socket has read no length since the repair, and now it cannot.
	_, err = app.DB.Exec(`ALTER TABLE movies RENAME TO movies_away`)
	must.NoErr(t, err)
	send(`{"type":"seek","position_sec":150}`)
	must.Eq(t, "place in the new file", readUntilEventType(t, conn, "playback_changed").Playback.PositionSec, 150.0)
	_, err = app.DB.Exec(`ALTER TABLE movies_away RENAME TO movies`)
	must.NoErr(t, err)

	// Without a repair: these tracks still match.
	_, err = app.DB.Exec(`UPDATE movies SET duration = 200`)
	must.NoErr(t, err)
	send(`{"type":"seek","position_sec":190}`)
	event = readUntilEventType(t, conn, "playback_changed").Playback
	must.Eq(t, "place after a scan alone", event.PositionSec, 190.0)
	must.Eq(t, "length after a scan alone", *event.MovieDurationSec, 200.0)
}

// A read of the length waits for the one before it to reach the room. Otherwise the
// older length could come last, and take back a room that is past it.
func TestWatchRoomWebSocket_ReadsTheLengthInTurn(t *testing.T) {
	for _, reader := range []string{"a connection", "a command"} {
		t.Run(reader, func(t *testing.T) {
			app := setupTestApp(t)
			ownerID, movieID := createTestUserAndMovie(t, app)
			_, err := app.DB.Exec(`UPDATE movies SET duration = 120`)
			must.NoErr(t, err)
			room := createTestRoom(t, app, ownerID, movieID)
			addMembersToRoom(t, app, room.ID, ownerID)
			server := setupWatchRoomWSTestServer(t, app)
			first, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
			defer first.Close()
			readUntilEventType(t, first, "room_snapshot")

			app.watchRoomDurationMu.Lock()
			conn, event := first, "playback_changed"
			if reader == "a connection" {
				event = "room_snapshot"
				conn, _ = dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
				defer conn.Close()
			} else {
				must.NoErr(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"seek","position_sec":150}`)))
			}
			// Long enough for one that does not wait.
			time.Sleep(100 * time.Millisecond)
			_, err = app.DB.Exec(`UPDATE movies SET duration = 180`)
			app.watchRoomDurationMu.Unlock()
			must.NoErr(t, err)

			must.Eq(t, "length", *readUntilEventType(t, conn, event).Playback.MovieDurationSec, 180.0)
		})
	}
}

func (s *streamRoomTest) saveSettings(body string) watchRoomDetail {
	s.t.Helper()
	recorder := serveOpenAPIExchange(s.t, s.handler, "updateWatchRoomSettings", settingsRequest(s.room.ID, body), http.StatusOK)
	var envelope struct {
		Data struct {
			Room watchRoomDetail `json:"room"`
		} `json:"data"`
	}
	must.NoErr(s.t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	return envelope.Data.Room
}

// Every member loads what the room plays now, at the room's place; the streams of
// before end, that of clients that know no windows too.
func TestUpdateWatchRoomSettings_MovesTheRoomToAnotherStream(t *testing.T) {
	s := newStreamRoomTest(t)
	_, err := s.app.DB.Exec(`UPDATE movies SET container = 'mp4', mime_type = 'video/mp4' WHERE id = ?`, s.room.MovieID)
	must.NoErr(t, err)
	insertTestSubtitle(t, s.app, s.room.MovieID, 5, "subrip", "spa")
	// Pins the tracks, as creating a room does.
	s.saveSettings(`{"mode":"remux"}`)
	first := *s.command("seek", 3600).Stream
	s.window(first.Window, http.StatusOK)
	s.manifest("", http.StatusOK)
	s.events()

	detail := s.saveSettings(`{"mode":"remux","subtitle_track":0}`)
	must.Eq(t, "stream after the subtitles alone", *detail.Stream, first)
	events := s.events()
	must.Eq(t, "events", len(events), 1)
	must.Eq(t, "stream of the event", *events[0].Stream, first)
	s.window(first.Window, http.StatusOK)
	must.Eq(t, "FFmpeg starts", len(s.fake.Calls()), 2)

	next := *s.saveSettings(`{"mode":"720p_3mbps"}`).Stream
	if next.Window <= first.Window || next.StartSec != 3590 {
		t.Fatalf("stream = %+v, want a newer window than %d that starts at 3590", next, first.Window)
	}
	event := s.events()[0]
	must.Eq(t, "event", event.Type, "settings_changed")
	must.Eq(t, "stream of the event", *event.Stream, next)
	must.Eq(t, "position", event.Playback.PositionSec, 3600.0)
	must.Eq(t, "sessions left of the old settings", s.app.HLS.sessions.ItemCount(), 0)
	s.window(first.Window, http.StatusNotFound)
	s.window(next.Window, http.StatusOK)
	calls := assertRunHLSProfiles(t, s.fake, helpers.HLS_PROFILE_REMUX, helpers.HLS_PROFILE_REMUX, helpers.HLS_PROFILE_720P_3MBPS)
	must.Eq(t, "FFmpeg start", calls[2].StartSec, 3590.0)

	if detail = s.saveSettings(`{"mode":"direct"}`); detail.Stream != nil {
		t.Fatalf("a direct room named stream %+v", detail.Stream)
	}
	event = s.events()[0]
	if event.Type != "settings_changed" || event.Stream != nil {
		t.Fatalf("event = %+v, want settings_changed without a stream", event)
	}
	must.Eq(t, "sessions of a direct room", s.app.HLS.sessions.ItemCount(), 0)
	if stream := s.command("seek", 30).Stream; stream != nil {
		t.Fatalf("a seek in a direct room named stream %+v", stream)
	}
}

// A playlist without a window never says that the room went on: its files must not
// become those of the next one.
func TestUpdateWatchRoomSettings_EndsTheFilesOfAPlaylistWithoutAWindow(t *testing.T) {
	s := newStreamRoomTest(t)
	file := func(status int) string {
		t.Helper()
		_, rest, _ := strings.Cut(s.manifest("", http.StatusOK).Body.String(), "/hls/segment_0.m4s")
		query, _, _ := strings.Cut(rest, "\n")
		path := fmt.Sprintf("/api/watch-rooms/%d/hls/segment_0.m4s%s", s.room.ID, query)
		must.Status(t, serveRequest(t, s.handler, http.MethodGet, path, ""), status)
		return path
	}
	before := file(http.StatusOK)
	s.saveSettings(`{"mode":"720p_3mbps"}`)
	file(http.StatusOK)
	must.Status(t, serveRequest(t, s.handler, http.MethodGet, before, ""), http.StatusNotFound)
}

// For clients that know no windows, whether they share the room's own stream or
// have one of their own, and also when the request that started it is gone.
func TestUpdateWatchRoomSettings_EndsAStreamFromZeroThatWasStarting(t *testing.T) {
	for _, roomSec := range []float64{0, 3600} {
		t.Run(fmt.Sprintf("room at %v", roomSec), func(t *testing.T) {
			s := newStreamRoomTest(t)
			started, proceed := make(chan struct{}, 1), make(chan struct{})
			s.fake.plans[0].Started, s.fake.plans[0].Continue = started, proceed
			s.detail()
			s.command("seek", roomSec)

			answered := make(chan struct{})
			ctx, leave := context.WithCancel(t.Context())
			go func() {
				defer close(answered)
				path := fmt.Sprintf("/api/watch-rooms/%d/hls/playlist.m3u8", s.room.ID)
				s.handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
			}()
			<-started
			s.saveSettings(`{"mode":"720p_3mbps"}`)
			leave()
			close(proceed)
			<-answered

			s.manifest("", http.StatusOK)
			assertRunHLSProfiles(t, s.fake, helpers.HLS_PROFILE_REMUX, helpers.HLS_PROFILE_720P_3MBPS)
		})
	}
}

func TestUpdateWatchRoomSettings_StartsNoStreamFromZeroForOlderSettings(t *testing.T) {
	s := newStreamRoomTest(t)
	read := watchRoomStreamRequest{room: s.room, sourceVersion: s.app.WatchRoomHub.settingsOf(s.room).SourceVersion}
	s.saveSettings(`{"mode":"720p_3mbps"}`)

	_, err := s.app.requestedWatchRoomSession(t.Context(), read, nil)
	must.Eq(t, "refused", errors.Is(err, errHLSSessionNotFound), true)
	s.manifest("", http.StatusOK)
	assertRunHLSProfiles(t, s.fake, helpers.HLS_PROFILE_720P_3MBPS)
}
