package main

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/must"
)

type streamTestTrack struct {
	database.GetTrackRow
	FilePath string
}

func seedStreamTestTrack(t *testing.T, app *Application, albumID sql.NullInt64, mimeType string, content []byte) streamTestTrack {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "Stream Test.flac")
	err := os.WriteFile(path, content, 0o644)
	must.NoErr(t, err, "write track file")

	trackID, err := app.Queries.UpsertTrack(context.Background(), database.UpsertTrackParams{
		Title:     "Stream Test",
		SortTitle: "stream test",
		FilePath:  path,
		FileName:  filepath.Base(path),
		Container: "flac",
		MimeType:  mimeType,
		Codec:     "flac",
		Size:      int64(len(content)),
		AlbumID:   albumID,
	})
	must.NoErr(t, err, "insert track")
	track, err := app.Queries.GetTrack(context.Background(), trackID)
	must.NoErr(t, err)
	return streamTestTrack{GetTrackRow: track, FilePath: path}
}

func TestMovieStreamFileServesFromCacheUntilEvicted(t *testing.T) {
	app := setupTestApp(t)

	movie := seedStreamTestMovie(t, app, "mp4", "video/mp4", []byte("payload"))
	ctx := context.Background()

	first, err := app.movieStreamFile(ctx, movie.ID)
	must.NoErr(t, err, "resolve movie")

	// Deleting the row would make an uncached lookup fail, so a successful
	// second resolve can only have come from the cache.
	err = app.Queries.DeleteMovie(ctx, movie.ID)
	must.NoErr(t, err, "delete movie")

	cached, err := app.movieStreamFile(ctx, movie.ID)
	must.NoErr(t, err, "resolve cached movie")
	if cached != first {
		t.Errorf("cached resolve = %+v, want %+v", cached, first)
	}

	app.StreamFileCache.invalidate(movieStreamFileKey(movie.ID))

	_, err = app.movieStreamFile(ctx, movie.ID)
	if err == nil {
		t.Error("resolve after eviction succeeded; the deleted row was still served")
	}
}

func TestTrackStreamFileServesFromCacheUntilEvicted(t *testing.T) {
	app := setupTestApp(t)

	track := seedStreamTestTrack(t, app, sql.NullInt64{}, "audio/flac", []byte("payload"))
	ctx := context.Background()

	first, err := app.trackStreamFile(ctx, track.ID)
	must.NoErr(t, err, "resolve track")

	// Tracks have no delete query of their own; they go with their album.
	_, err = app.DB.Exec("DELETE FROM tracks WHERE id = ?", track.ID)
	must.NoErr(t, err, "delete track")

	cached, err := app.trackStreamFile(ctx, track.ID)
	must.NoErr(t, err, "resolve cached track")
	if cached != first {
		t.Errorf("cached resolve = %+v, want %+v", cached, first)
	}

	app.StreamFileCache.invalidate(trackStreamFileKey(track.ID))

	_, err = app.trackStreamFile(ctx, track.ID)
	if err == nil {
		t.Error("resolve after eviction succeeded; the deleted row was still served")
	}
}

// Deleting a movie must drop its resolved file the same way it drops cached
// subtitles, so a re-added movie at the same id cannot serve the old path.
func TestDeleteMovieEvictsStreamFileCache(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	admin := createTestUser(t, app, "Admin", "admin@example.com", true)
	movie := seedStreamTestMovie(t, app, "mp4", "video/mp4", []byte("payload"))

	_, err := app.movieStreamFile(context.Background(), movie.ID)
	must.NoErr(t, err, "resolve movie")

	req := newOpenAPIJSONRequest(http.MethodDelete, fmt.Sprintf("/api/movies/%d", movie.ID), `{}`)
	req.AddCookie(newAuthSessionCookie(t, app, admin.ID))
	serveOpenAPIExchange(t, app.Router, "deleteMovie", req, http.StatusOK)

	_, cached := app.StreamFileCache.get(movieStreamFileKey(movie.ID))
	if cached {
		t.Error("deleting a movie left its resolved file in the stream cache")
	}

	// The eviction has to outlast the request: a lookup afterwards must fail
	// rather than serve the path the handler just removed.
	_, err = app.movieStreamFile(context.Background(), movie.ID)
	if err == nil {
		t.Error("resolving a deleted movie succeeded; the stream cache outlived the row")
	}
}

// Albums cascade to their tracks, so the resolved files of those tracks must go
// with them. Without this the deleted tracks stay streamable until the TTL.
func TestDeleteAlbumEvictsTrackStreamFileCache(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	admin := createTestUser(t, app, "Admin", "admin@example.com", true)

	albumIdentity, err := app.Queries.UpsertAlbum(context.Background(), database.UpsertAlbumParams{
		Title:     "Stream Test Album",
		SortTitle: "stream test album",
	})
	must.NoErr(t, err, "seed album")
	album, err := app.Queries.GetAlbumByID(context.Background(), albumIdentity.ID)
	must.NoErr(t, err)

	track := seedStreamTestTrack(t, app, sql.NullInt64{Int64: album.ID, Valid: true}, "audio/flac", []byte("payload"))

	_, err = app.trackStreamFile(context.Background(), track.ID)
	must.NoErr(t, err, "resolve track")

	req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/music/albums/%d", album.ID), nil)
	req.AddCookie(newAuthSessionCookie(t, app, admin.ID))
	serveOpenAPIExchange(t, app.Router, "deleteAlbum", req, http.StatusOK)

	_, err = app.trackStreamFile(context.Background(), track.ID)
	if err == nil {
		t.Error("resolving a cascaded-deleted track succeeded; the stream cache outlived the row")
	}
}

// A client that got a proper 404 or 415 is not a server error in the log.
func TestStreamFailureLogLevel(t *testing.T) {
	gone := func(t *testing.T, path string) {
		must.NoErr(t, os.Remove(path))
	}
	unreadable := func(t *testing.T, path string) {
		must.NoErr(t, os.Remove(path))
		must.NoErr(t, os.Mkdir(path, 0o755))
	}
	for _, tt := range []struct {
		name      string
		route     string
		damage    func(t *testing.T, path string)
		status    int
		wantLevel string
	}{
		{"track file gone", "/api/music/tracks/%d/stream", gone, http.StatusNotFound, "WARN"},
		{"track with no WAV form", "/api/music/tracks/%d/stream?format=wav", nil, http.StatusUnsupportedMediaType, "WARN"},
		{"track that cannot be read", "/api/music/tracks/%d/stream?format=wav", unreadable, http.StatusInternalServerError, "ERROR"},
		{"movie file gone", "/api/movies/%d/stream", gone, http.StatusNotFound, "WARN"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			listener := createTestUser(t, app, "Listener", "listener@example.com", false)
			track := seedStreamTestTrack(t, app, sql.NullInt64{}, "audio/flac", []byte("fLaC"))
			id, path := track.ID, track.FilePath
			if strings.HasPrefix(tt.route, "/api/movies/") {
				movie := seedStreamTestMovie(t, app, "mp4", "video/mp4", []byte("payload"))
				id, path = movie.ID, movie.FilePath
			}
			if tt.damage != nil {
				tt.damage(t, path)
			}
			var logs bytes.Buffer
			app.Logger = slog.New(slog.NewTextHandler(&logs, nil))

			w := httptest.NewRecorder()
			authenticatedRouter(t, app, listener.ID).ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf(tt.route, id), nil))

			must.Status(t, w, tt.status)
			must.Eq(t, "warnings", strings.Count(logs.String(), "level=WARN"), strings.Count(tt.wantLevel, "WARN"))
			must.Eq(t, "errors", strings.Count(logs.String(), "level=ERROR"), strings.Count(tt.wantLevel, "ERROR"))
		})
	}
}
