package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

func TestMoviePlaylistUpdateAndRemove_ErrorPaths(t *testing.T) {
	app := setupTestApp(t)
	fixtures := createPlaylistFixtures(t, app)
	playlistPath := "/api/movies/playlists/" + strconv.FormatInt(fixtures.moviePlaylist.ID, 10)
	movieID := strconv.FormatInt(fixtures.movieID, 10)

	w := serveAs(t, app, fixtures.owner.ID, http.MethodPost, playlistPath+"/movies", `{"movie_ids":[`+movieID+`]}`)
	must.Status(t, w, http.StatusOK)

	tests := []struct {
		name        string
		userID      int64
		method      string
		path        string
		body        string
		wantStatus  int
		wantMessage string
	}{
		{"update with a non-numeric id", fixtures.owner.ID, http.MethodPut, "/api/movies/playlists/abc", `{"name":"Renamed"}`, http.StatusBadRequest, invalidPlaylistIDMessage},
		{"update with a zero id", fixtures.owner.ID, http.MethodPut, "/api/movies/playlists/0", `{"name":"Renamed"}`, http.StatusBadRequest, invalidPlaylistIDMessage},
		{"update an unknown playlist", fixtures.owner.ID, http.MethodPut, "/api/movies/playlists/999999", `{"name":"Renamed"}`, http.StatusNotFound, playlistNotFoundMessage},
		{"update by an editor", fixtures.editor.ID, http.MethodPut, playlistPath, `{"name":"Renamed"}`, http.StatusForbidden, "only the playlist owner can update metadata"},
		{"update with a malformed body", fixtures.owner.ID, http.MethodPut, playlistPath, `{"name":`, http.StatusBadRequest, invalidRequestBodyMessage},
		{"update with an empty name", fixtures.owner.ID, http.MethodPut, playlistPath, `{"name":""}`, http.StatusBadRequest, "playlist name is required"},
		{"update with an unknown movie", fixtures.owner.ID, http.MethodPut, playlistPath, `{"name":"Renamed","movie_id":999999}`, http.StatusBadRequest, movieNotFoundMessage},
		{"remove with a non-numeric playlist id", fixtures.owner.ID, http.MethodDelete, "/api/movies/playlists/abc/movies/" + movieID, "", http.StatusBadRequest, invalidPlaylistIDMessage},
		{"remove with a non-numeric movie id", fixtures.owner.ID, http.MethodDelete, playlistPath + "/movies/abc", "", http.StatusBadRequest, invalidMovieIDMessage},
		{"remove with a zero movie id", fixtures.owner.ID, http.MethodDelete, playlistPath + "/movies/0", "", http.StatusBadRequest, invalidMovieIDMessage},
		{"remove from an unknown playlist", fixtures.owner.ID, http.MethodDelete, "/api/movies/playlists/999999/movies/" + movieID, "", http.StatusNotFound, playlistNotFoundMessage},
		{"remove by a viewer", fixtures.viewer.ID, http.MethodDelete, playlistPath + "/movies/" + movieID, "", http.StatusForbidden, "you don't have permission to edit this playlist"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := serveAs(t, app, tt.userID, tt.method, tt.path, tt.body)
			if w.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", w.Code, tt.wantStatus, w.Body.String())
			}
			var resp helpers.JSONResponse
			err := json.Unmarshal(w.Body.Bytes(), &resp)
			if err != nil || !resp.Error || resp.Message != tt.wantMessage {
				t.Fatalf("response = %s (%v), want %q", w.Body.String(), err, tt.wantMessage)
			}
		})
	}

	// The owner can pin the playlist to a movie that exists.
	w = serveAs(t, app, fixtures.owner.ID, http.MethodPut, playlistPath, `{"name":"Renamed","movie_id":`+movieID+`}`)
	must.Status(t, w, http.StatusOK)
	var updatedName string
	var updatedMovieID sql.NullInt64
	err := app.DB.QueryRowContext(context.Background(), "SELECT name, movie_id FROM playlists WHERE id = ?", fixtures.moviePlaylist.ID).Scan(&updatedName, &updatedMovieID)
	must.NoErr(t, err, "read updated playlist")
	if updatedName != "Renamed" || !updatedMovieID.Valid || updatedMovieID.Int64 != fixtures.movieID {
		t.Fatalf("updated playlist = (%q, %+v), want Renamed pinned to movie %d", updatedName, updatedMovieID, fixtures.movieID)
	}
}
