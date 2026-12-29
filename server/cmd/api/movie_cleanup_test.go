package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/movie"

	"github.com/gorilla/websocket"
)

func TestMovieScanDeletionTearsDownWatchRooms(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()
	ownerID, unrelatedMovieID := createTestUserAndMovie(t, app)
	movieID := insertTestHLSMovieFixture(t, app, "h264", 720)
	root := t.TempDir()
	_, err := app.DB.Exec("UPDATE movies SET file_path = ? WHERE id = ?", filepath.Join(root, "missing.mp4"), movieID)
	must.NoErr(t, err)
	app.SetSettings(&database.Setting{MoviesDir: sql.NullString{String: root, Valid: true}, TranscodeDir: t.TempDir()})
	rooms := []database.WatchRoom{
		createTestRoom(t, app, ownerID, movieID),
		createTestRoom(t, app, ownerID, movieID),
		createTestRoom(t, app, ownerID, unrelatedMovieID),
	}
	server := setupWatchRoomWSTestServer(t, app)
	var sockets []*websocket.Conn
	for _, room := range rooms {
		addMembersToRoom(t, app, room.ID, ownerID)
		_, err = app.loadAuthorizedWatchRoom(ctx, room.ID, ownerID)
		must.NoErr(t, err)
		conn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
		defer conn.Close()
		readUntilEventType(t, conn, "room_snapshot")
		sockets = append(sockets, conn)
	}

	// Hold a membership lookup after its database read until deletion commits.
	lookupStarted, releaseLookup := make(chan struct{}), make(chan struct{})
	lookupResult := make(chan error, 1)
	go func(release <-chan struct{}) {
		_, lookupErr := app.WatchRoomAuthCache.load(ctx, rooms[0].ID, ownerID+100, func(context.Context, int64, int64) (database.WatchRoom, error) {
			close(lookupStarted)
			<-release
			return rooms[0], nil
		})
		lookupResult <- lookupErr
	}(releaseLookup)
	<-lookupStarted
	defer func() {
		if releaseLookup != nil {
			close(releaseLookup)
		}
	}()

	// Start real session creation with the existing fake FFmpeg boundary.
	started, resume := make(chan struct{}, 1), make(chan struct{})
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{{}, {}, {Started: started, Continue: resume}}}
	audioTrack := 0
	personal, personalKey, err := app.GetOrCreateHLSSession(ctx, hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID}, ownerID)
	must.NoErr(t, err)
	roomSession, err := app.GetOrCreateRoomHLSSession(ctx, database.WatchRoom{ID: rooms[0].ID, MovieID: movieID, PlaybackMode: helpers.HLS_PROFILE_720P_3MBPS}, watchRoomStream{}, nil, nil)
	must.NoErr(t, err)
	lateResult := make(chan error, 1)
	go func() {
		_, lateErr := app.GetOrCreateRoomHLSSession(ctx, database.WatchRoom{ID: rooms[1].ID, MovieID: movieID, PlaybackMode: helpers.HLS_PROFILE_720P_3MBPS}, watchRoomStream{}, nil, nil)
		lateResult <- lateErr
	}()
	<-started
	defer func() {
		if resume != nil {
			close(resume)
		}
	}()
	cleanupStarted, releaseCleanup := blockHLSSessionCleanup(t, personal)
	defer releaseCleanup()
	result := app.MovieScanner.Start()
	if result.Status != scanner.StartStarted {
		t.Fatal(result)
	}
	waitForHLSSessionCleanupToBlock(t, cleanupStarted, releaseCleanup)
	// Scanner completion must not depend on FFmpeg teardown.
	app.ScannerDBMu.Lock()
	app.ScannerDBMu.Unlock()
	for i, room := range rooms[:2] {
		event := readUntilEventType(t, sockets[i], "room_deleted")
		if event.RoomID != room.ID {
			t.Fatal(event)
		}
		err = sockets[i].SetReadDeadline(time.Now().Add(2 * time.Second))
		must.NoErr(t, err)
		_, _, err = sockets[i].ReadMessage()
		if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseAbnormalClosure) {
			t.Fatalf("socket not closed normally: %v", err)
		}
		_, err = app.loadAuthorizedWatchRoom(ctx, room.ID, ownerID)
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("authorization survived: %v", err)
		}
		if !roomTombstoned(app.HLS, room.ID) {
			t.Fatal("missing tombstone")
		}
		var members int
		err = app.DB.QueryRow("SELECT count(*) FROM watch_room_members WHERE room_id = ?", room.ID).Scan(&members)
		if err != nil || members != 0 {
			t.Fatalf("members=%d err=%v", members, err)
		}
	}
	app.WatchRoomHub.mu.Lock()
	remaining := len(app.WatchRoomHub.sessions)
	app.WatchRoomHub.mu.Unlock()
	if remaining != 1 {
		t.Fatalf("hub rooms=%d", remaining)
	}
	_, err = app.Queries.GetMovieByID(ctx, movieID)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("movie survived: %v", err)
	}
	close(releaseLookup)
	releaseLookup = nil
	err = <-lookupResult
	must.NoErr(t, err)
	_, err = app.loadAuthorizedWatchRoom(ctx, rooms[0].ID, ownerID+100)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("late authorization fill survived: %v", err)
	}
	close(resume)
	resume = nil
	err = <-lateResult
	if err == nil {
		t.Fatal("late HLS publication succeeded")
	}
	releaseCleanup()
	err = sockets[2].WriteJSON(map[string]any{"type": "ping"})
	must.NoErr(t, err)
	readUntilEventType(t, sockets[2], "pong")
	sockets[2].Close()
	app.Wait.Wait()
	for _, key := range []string{personalKey, roomHLSSessionKey(rooms[0].ID, 0), roomHLSSessionKey(rooms[1].ID, 0)} {
		_, cached := app.HLS.sessions.Get(key)
		if cached {
			t.Fatalf("session %s survived", key)
		}
	}
	for _, dir := range []string{personal.TempDir, roomSession.TempDir} {
		_, err = os.Stat(dir)
		if !os.IsNotExist(err) {
			t.Fatalf("session directory survived: %v", err)
		}
	}
	entries, err := os.ReadDir(app.CurrentSettings().TranscodeDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("late session resources survived: %v %v", entries, err)
	}
	result = app.MovieScanner.Start()
	if result.Status != scanner.StartStarted {
		t.Fatal(result)
	}
	app.Wait.Wait()
	if roomTombstoned(app.HLS, rooms[2].ID) {
		t.Fatal("unrelated room tombstoned")
	}
	_, err = app.loadAuthorizedWatchRoom(ctx, rooms[2].ID, ownerID)
	must.NoErr(t, err, "unrelated room lost authorization")

}

type cleanupRescanProbe struct {
	ffprobe.FfprobeInterface
	calls int
}

func (p *cleanupRescanProbe) GetMetadata(context.Context, string) (*ffprobe.FfprobeResult, error) {
	p.calls++
	return &ffprobe.FfprobeResult{
		Format:  ffprobe.Format{Duration: "120"},
		Streams: []ffprobe.Stream{{Index: 0, CodecName: "h264", CodecType: "video", Width: 1280, Height: 720}},
	}, nil
}

func TestAdminMovieDeleteTearsDownWatchRooms(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()
	ownerID, movieID := createTestUserAndMovie(t, app)
	admin := createTestUser(t, app, "Admin", "admin@example.com", true)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)
	_, err := app.loadAuthorizedWatchRoom(ctx, room.ID, ownerID)
	must.NoErr(t, err)
	server := setupWatchRoomWSTestServer(t, app)
	conn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer conn.Close()
	readUntilEventType(t, conn, "room_snapshot")

	request := newOpenAPIJSONRequest(http.MethodDelete, "/api/movies/"+strconv.FormatInt(movieID, 10), `{"delete_file":false}`)
	serveOpenAPIExchange(t, authenticatedRouter(t, app, admin.ID), "deleteMovie", request, http.StatusOK)

	event := readUntilEventType(t, conn, "room_deleted")
	if event.RoomID != room.ID {
		t.Fatal(event)
	}
	app.WatchRoomAuthCache.mu.Lock()
	_, cached := app.WatchRoomAuthCache.entries[watchRoomAuthKey{roomID: room.ID, userID: ownerID}]
	app.WatchRoomAuthCache.mu.Unlock()
	if cached {
		t.Fatal("room authorization survived the movie delete")
	}
	if !roomTombstoned(app.HLS, room.ID) {
		t.Fatal("room HLS session was not marked deleted")
	}
}

func TestMovieRescanPreservesWatchRooms(t *testing.T) {
	app := setupTestApp(t)
	ownerID, movieID := createTestUserAndMovie(t, app)
	root := t.TempDir()
	path := filepath.Join(root, "movie.mp4")
	err := os.WriteFile(path, []byte("original"), 0600)
	must.NoErr(t, err)
	_, err = app.DB.Exec("UPDATE movies SET file_path = ? WHERE id = ?", path, movieID)
	must.NoErr(t, err)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)
	_, err = app.loadAuthorizedWatchRoom(context.Background(), room.ID, ownerID)
	must.NoErr(t, err)
	server := setupWatchRoomWSTestServer(t, app)
	conn, _ := dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
	defer conn.Close()
	readUntilEventType(t, conn, "room_snapshot")
	var scanWait sync.WaitGroup
	probe := &cleanupRescanProbe{}
	movieScanner := movie.New(movie.Dependencies{
		DB: app.DB, Queries: app.Queries, Logger: app.Logger, Ffprobe: probe,
		Wait: &scanWait, ScannerDBMu: &app.ScannerDBMu,
		Now:                         func() time.Time { return time.Now().Add(2 * time.Minute) },
		CurrentMoviesDirectory:      func() sql.NullString { return sql.NullString{String: root, Valid: true} },
		InvalidateCommittedMovie:    app.invalidateCommittedMovie,
		InvalidateDeletedWatchRooms: app.invalidateDeletedWatchRooms,
		StopWatchRooms:              app.stopWatchRooms,
	})
	for _, step := range []struct {
		change func() error
		stops  bool
	}{
		{change: func() error { return nil }},
		{change: func() error { return os.WriteFile(path, []byte("changed bytes"), 0600) }, stops: true},
		{change: func() error { return os.Chmod(path, 0640) }},
	} {
		must.NoErr(t, conn.WriteJSON(map[string]any{"type": "seek", "position_sec": 30}))
		readUntilEventType(t, conn, "playback_changed")
		must.NoErr(t, step.change())
		result := movieScanner.Start()
		if result.Status != scanner.StartStarted {
			t.Fatal(result)
		}
		scanWait.Wait()
		if roomTombstoned(app.HLS, room.ID) {
			t.Fatal("rescan tombstoned room")
		}
		app.WatchRoomAuthCache.mu.Lock()
		_, cached := app.WatchRoomAuthCache.entries[watchRoomAuthKey{roomID: room.ID, userID: ownerID}]
		app.WatchRoomAuthCache.mu.Unlock()
		if !cached {
			t.Fatal("rescan invalidated authorization")
		}
		if step.stops {
			readUntilEventType(t, conn, "movie_file_changed")
			_, _, err = conn.ReadMessage()
			if err == nil {
				t.Fatal("the socket of a stopped room stayed open")
			}
			conn, _ = dialWatchRoomSocket(t, app, server.URL, room.ID, ownerID)
			defer conn.Close()
			snapshot := readUntilEventType(t, conn, "room_snapshot")
			must.Eq(t, "place of the room opened again", snapshot.Playback.PositionSec, 0.0)
			continue
		}
		err = conn.WriteJSON(map[string]any{"type": "ping"})
		must.NoErr(t, err)
		readUntilEventType(t, conn, "pong")
	}
	if probe.calls != 3 {
		t.Fatalf("probes=%d, expected the initial scan and one for each change", probe.calls)
	}
	_, err = app.Queries.GetWatchRoomByID(context.Background(), room.ID)
	must.NoErr(t, err)
}
