package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffmpeg/fmp4testutil"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStreamWatchRoomMovie_HTTP_DirectStreamUsesRealMembershipAndMode(t *testing.T) {
	app := setupSessionTestApp(t)
	ctx := context.Background()

	moviePath := filepath.Join(t.TempDir(), "watch-room-direct.mp4")
	const body = "watch room direct stream fixture"
	if err := os.WriteFile(moviePath, []byte(body), 0o644); err != nil {
		t.Fatalf("write movie fixture: %v", err)
	}

	ownerID, movieID := createTestUserAndMovie(t, app)
	_, err := app.DB.ExecContext(ctx, `
		UPDATE movies
		SET file_path = ?, file_name = ?, container = 'mp4', mime_type = 'video/mp4', size = ?
		WHERE id = ?
	`, moviePath, filepath.Base(moviePath), len(body), movieID)
	must.NoErr(t, err, "update movie path")
	outsider := createTestUser(t, app, "Stream Outsider", "stream-outsider@example.com", false)

	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)

	path := fmt.Sprintf("/api/watch-rooms/%d/stream", room.ID)
	w := serveAs(t, app, ownerID, http.MethodGet, path, "")
	must.Status(t, w, http.StatusOK)
	if got := w.Body.String(); got != body {
		t.Fatalf("stream body = %q, want %q", got, body)
	}
	if got := w.Header().Get("Content-Type"); !strings.Contains(got, "video/mp4") {
		t.Fatalf("Content-Type = %q, want video/mp4", got)
	}
	if got := w.Header().Get("ETag"); got == "" {
		t.Fatal("direct stream response has no ETag")
	}

	w = serveAs(t, app, ownerID, http.MethodHead, path, "")
	must.Status(t, w, http.StatusOK)
	if got := w.Header().Get("Content-Length"); got != fmt.Sprintf("%d", len(body)) {
		t.Fatalf("HEAD Content-Length = %q, want %d", got, len(body))
	}
	if w.Body.Len() != 0 {
		t.Fatalf("HEAD body = %d bytes, want empty", w.Body.Len())
	}

	w = serveAs(t, app, outsider.ID, http.MethodGet, path, "")
	must.Status(t, w, http.StatusForbidden)

	hlsRoom := createTestRoomWithMode(t, app, ownerID, movieID, helpers.HLS_PROFILE_720P_3MBPS)
	addMembersToRoom(t, app, hlsRoom.ID, ownerID)
	w = serveAs(t, app, ownerID, http.MethodGet, fmt.Sprintf("/api/watch-rooms/%d/stream", hlsRoom.ID), "")
	must.Status(t, w, http.StatusBadRequest)
}

func TestStreamWatchRoomMovie_HTTP_DeletedMovieReturns404(t *testing.T) {
	app := setupSessionTestApp(t)
	ctx := context.Background()

	ownerID, movieID := createTestUserAndMovie(t, app)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)

	// Deleting a movie normally cascades to its rooms; suspend FK enforcement
	// to simulate a room left pointing at a movie row that no longer exists.
	// The in-memory test DB has a single pooled connection, so sequential
	// Execs land on the same connection the pragma applies to.
	_, err := app.DB.ExecContext(ctx, `PRAGMA foreign_keys = OFF`)
	must.NoErr(t, err, "disable foreign keys")
	_, err = app.DB.ExecContext(ctx, `DELETE FROM movies WHERE id = ?`, movieID)
	must.NoErr(t, err, "delete movie")
	_, err = app.DB.ExecContext(ctx, `PRAGMA foreign_keys = ON`)
	must.NoErr(t, err, "re-enable foreign keys")

	w := serveAs(t, app, ownerID, http.MethodGet, fmt.Sprintf("/api/watch-rooms/%d/stream", room.ID), "")
	must.Status(t, w, http.StatusNotFound)
}

func TestVerifyWatchRoomStreamPins(t *testing.T) {
	app := setupSessionTestApp(t)

	_, movieID := createTestUserAndMovie(t, app)
	ctx := context.Background()
	err := app.Queries.InsertAudioStream(ctx, database.InsertAudioStreamParams{
		MovieID:     movieID,
		StreamIndex: 1,
		Codec:       "aac",
		Channels:    2,
		Language:    sql.NullString{String: "eng", Valid: true},
	})
	must.NoErr(t, err, "insert audio stream")
	insertTestSubtitle(t, app, movieID, 5, "subrip", "eng")

	pinInt := func(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: true} }
	pinStr := func(v string) sql.NullString { return sql.NullString{String: v, Valid: true} }

	cases := []struct {
		name      string
		room      database.WatchRoom
		wantDrift bool
	}{
		{
			name: "unpinned room skips every check",
			room: database.WatchRoom{MovieID: movieID, AudioTrack: 9},
		},
		{
			name: "matching pins pass",
			room: database.WatchRoom{
				MovieID: movieID, AudioTrack: 0,
				AudioStreamIndex: pinInt(1), AudioLanguage: pinStr("eng"),
				SubtitleTrack:       pinInt(0),
				SubtitleStreamIndex: pinInt(5), SubtitleLanguage: pinStr("eng"),
			},
		},
		{
			name: "audio ordinal out of range drifts",
			room: database.WatchRoom{
				MovieID: movieID, AudioTrack: 4,
				AudioStreamIndex: pinInt(1),
			},
			wantDrift: true,
		},
		{
			name: "audio stream index mismatch drifts",
			room: database.WatchRoom{
				MovieID: movieID, AudioTrack: 0,
				AudioStreamIndex: pinInt(2),
			},
			wantDrift: true,
		},
		{
			name: "audio language mismatch drifts",
			room: database.WatchRoom{
				MovieID: movieID, AudioTrack: 0,
				AudioStreamIndex: pinInt(1), AudioLanguage: pinStr("jpn"),
			},
			wantDrift: true,
		},
		{
			name: "null pinned language is not checked",
			room: database.WatchRoom{
				MovieID: movieID, AudioTrack: 0,
				AudioStreamIndex: pinInt(1),
			},
		},
		{
			name: "subtitle stream index mismatch drifts",
			room: database.WatchRoom{
				MovieID: movieID, AudioTrack: 0,
				SubtitleTrack:       pinInt(0),
				SubtitleStreamIndex: pinInt(9),
			},
			wantDrift: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := app.verifyWatchRoomStreamPins(ctx, tc.room)
			if tc.wantDrift {
				if !errors.Is(err, errWatchRoomStreamDrift) {
					t.Fatalf("expected stream drift, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected pins to verify, got %v", err)
			}
		})
	}
}

func TestWatchRoomHLSManifest_ReturnsConflictOnStreamDrift(t *testing.T) {
	app := setupSessionTestApp(t)
	app.FFmpeg = &fakeFFmpeg{
		plans: []fakeFFmpegRunPlan{
			{
				WriteFiles: func(outDir string) error {
					return fmp4testutil.WriteHLSFixture(outDir, fmp4testutil.Fixture{
						SafeVideo: true,
						Segments:  1,
					})
				},
			},
		},
	}

	owner := createTestUser(t, app, "Drift Owner", "drift-owner@example.com", false)
	movieID := insertTestHLSMovieFixture(t, app, "h264", 720)
	handler := authenticatedRouter(t, app, owner.ID)

	body := fmt.Sprintf(`{"movie_id":%d,"mode":"%s","audio_track":0,"invited_user_ids":[]}`, movieID, helpers.HLS_PROFILE_720P_3MBPS)
	w := serveRequest(t, handler, http.MethodPost, "/api/watch-rooms", body)
	must.Status(t, w, http.StatusCreated)
	var resp helpers.JSONResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	roomID := int64(resp.Data.(map[string]any)["room_id"].(float64))

	manifestPath := fmt.Sprintf("/api/watch-rooms/%d/hls/playlist.m3u8", roomID)
	healthyRequest := httptest.NewRequest(http.MethodGet, manifestPath, nil)
	serveOpenAPIExchange(t, handler, "watchRoomHLSManifest", healthyRequest, http.StatusOK)

	assetPath := fmt.Sprintf("/api/watch-rooms/%d/hls/segment_0.m4s?audio_track=0&window=%d", roomID, roomWindow(t, app, roomID))
	assetRequest := httptest.NewRequest(http.MethodGet, assetPath, nil)
	serveOpenAPIExchange(t, handler, "watchRoomHLSSegment", assetRequest, http.StatusOK)

	// Simulate a rescan of a replaced file whose track layout differs: the
	// ordinal still resolves, but to a different absolute stream index.
	_, err := app.DB.Exec(`UPDATE audio_streams SET stream_index = 2 WHERE movie_id = ?`, movieID)
	must.NoErr(t, err, "shift audio stream index")
	// A real rescan ends by calling this; the raw UPDATE above has to do the
	// same or the pin check keeps reading the pre-drift streams from cache.
	app.invalidateCommittedMovie(movieID, false)

	driftedRequest := httptest.NewRequest(http.MethodGet, manifestPath, nil)
	drifted := httptest.NewRecorder()
	handler.ServeHTTP(drifted, driftedRequest)
	assertOpenAPIExchange(t, "watchRoomHLSManifest", driftedRequest, drifted)
	must.Status(t, drifted, http.StatusConflict)
	if !strings.Contains(drifted.Body.String(), "must choose its playback settings again") {
		t.Fatalf("expected actionable drift message, got %s", drifted.Body.String())
	}
}

func TestWatchRoomMediaSubtitleDriftConformsToOpenAPI(t *testing.T) {
	for _, mutation := range []struct{ name, sql string }{
		{"removed subtitle", `DELETE FROM subtitles WHERE movie_id = ?`},
		{"changed stream index", `UPDATE subtitles SET stream_index = 6 WHERE movie_id = ?`},
		{"changed language", `UPDATE subtitles SET language = 'jpn' WHERE movie_id = ?`},
	} {
		for _, mode := range []string{"direct", helpers.HLS_PROFILE_720P_3MBPS} {
			t.Run(mode+"/"+mutation.name, func(t *testing.T) {
				app := setupSessionTestApp(t)
				ownerID, movieID := createTestUserAndMovie(t, app)
				insertTestSubtitle(t, app, movieID, 5, "subrip", "eng")
				room := createTestRoomWithMode(t, app, ownerID, movieID, mode)
				addMembersToRoom(t, app, room.ID, ownerID)
				_, err := app.DB.Exec(`UPDATE watch_rooms SET subtitle_track = 0, subtitle_stream_index = 5, subtitle_language = 'eng' WHERE id = ?`, room.ID)
				must.NoErr(t, err)
				_, err = app.DB.Exec(mutation.sql, movieID)
				must.NoErr(t, err)
				app.invalidateCommittedMovie(movieID, false)
				path := fmt.Sprintf("/api/watch-rooms/%d/stream", room.ID)
				operation := "streamWatchRoomMovie"
				if mode != "direct" {
					path = fmt.Sprintf("/api/watch-rooms/%d/hls/playlist.m3u8", room.ID)
					operation = "watchRoomHLSManifest"
				}
				request := httptest.NewRequest(http.MethodGet, path, nil)
				serveOpenAPIExchange(t, authenticatedRouter(t, app, ownerID), operation, request, http.StatusConflict)
			})
		}
	}
}

func TestWatchRoomHLS_HTTP_RequiresMembershipModeAndManifestBeforeSegments(t *testing.T) {
	app := setupSessionTestApp(t)

	ownerID, movieID := createTestUserAndMovie(t, app)
	outsider := createTestUser(t, app, "HLS Outsider", "hls-outsider@example.com", false)

	directRoom := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, directRoom.ID, ownerID)
	w := serveAs(t, app, ownerID, http.MethodGet, fmt.Sprintf("/api/watch-rooms/%d/hls/playlist.m3u8", directRoom.ID), "")
	must.Status(t, w, http.StatusBadRequest)

	hlsRoom := createTestRoomWithMode(t, app, ownerID, movieID, helpers.HLS_PROFILE_720P_3MBPS)
	addMembersToRoom(t, app, hlsRoom.ID, ownerID)

	w = serveAs(t, app, outsider.ID, http.MethodGet, fmt.Sprintf("/api/watch-rooms/%d/hls/segment_0.m4s", hlsRoom.ID), "")
	must.Status(t, w, http.StatusForbidden)

	w = serveAs(t, app, ownerID, http.MethodGet, fmt.Sprintf("/api/watch-rooms/%d/hls/bad_name.m4s", hlsRoom.ID), "")
	must.Status(t, w, http.StatusBadRequest)

	w = serveAs(t, app, ownerID, http.MethodGet, fmt.Sprintf("/api/watch-rooms/%d/hls/segment_0.m4s", hlsRoom.ID), "")
	must.Status(t, w, http.StatusNotFound)
}
