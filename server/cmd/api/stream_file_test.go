package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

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
		name             string
		route            string
		damage           func(t *testing.T, path string)
		status           int
		warnings, errors int
	}{
		{"track file gone", "/api/music/tracks/%d/stream", gone, http.StatusNotFound, 1, 0},
		{"track with no WAV form", "/api/music/tracks/%d/stream?format=wav", nil, http.StatusUnsupportedMediaType, 1, 0},
		{"track that cannot be read", "/api/music/tracks/%d/stream?format=wav", unreadable, http.StatusInternalServerError, 0, 1},
		{"movie file gone", "/api/movies/%d/stream", gone, http.StatusNotFound, 1, 0},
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
			must.Eq(t, "warnings", strings.Count(logs.String(), "level=WARN"), tt.warnings)
			must.Eq(t, "errors", strings.Count(logs.String(), "level=ERROR"), tt.errors)
		})
	}
}

// failingSocket stands in for a connection that fails partway through the body.
type failingSocket struct {
	*httptest.ResponseRecorder
	call string
	err  error
}

func (w *failingSocket) ReadFrom(r io.Reader) (int64, error) {
	n, _ := io.CopyN(w.Body, r, 2)
	return n, fmt.Errorf("readfrom tcp: %w", os.NewSyscallError(w.call, w.err))
}

type readerAndSeeker struct {
	io.Reader
	io.Seeker
}

func TestServeFileContentReportsOnlyABrokenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "film.mp4")
	must.NoErr(t, os.WriteFile(path, []byte("payload"), 0o644))
	open := func(t *testing.T, path string) *os.File {
		file, err := os.Open(path)
		must.NoErr(t, err)
		t.Cleanup(func() { file.Close() })
		return file
	}
	content := func(damage error) io.ReadSeeker {
		reader := io.Reader(strings.NewReader("payload"))
		if damage != nil {
			reader = io.MultiReader(strings.NewReader("pay"), iotest.ErrReader(damage))
		}
		return readerAndSeeker{reader, strings.NewReader("payload")}
	}
	diskError := &fs.PathError{Op: "read", Path: path, Err: syscall.EIO}

	for _, tt := range []struct {
		name    string
		writer  http.ResponseWriter
		content io.ReadSeeker
		file    *os.File
		want    error
	}{
		{"served to the end", httptest.NewRecorder(), content(nil), open(t, path), nil},
		{"a read that failed", httptest.NewRecorder(), content(diskError), open(t, path), syscall.EIO},
		// Reading a directory fails every time, as a bad sector does.
		{"sendfile of a broken file", &failingSocket{httptest.NewRecorder(), "sendfile", syscall.EIO}, content(nil), open(t, filepath.Dir(path)), syscall.EISDIR},
		{"sendfile to a client that left", &failingSocket{httptest.NewRecorder(), "sendfile", syscall.EPIPE}, content(nil), open(t, path), nil},
		{"a client that left is not a reason to read", &failingSocket{httptest.NewRecorder(), "write", syscall.EPIPE}, content(nil), open(t, filepath.Dir(path)), nil},
		{"a client that left at the end of the file", &failingSocket{httptest.NewRecorder(), "sendfile", syscall.ECONNRESET}, content(nil), open(t, os.DevNull), nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			err := serveFileContent(tt.writer, r, "film.mp4", time.Time{}, tt.content, tt.file)
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

// Every viewer who closes the page or seeks ends an answer early.
func TestStreamDoesNotLogAClientThatLeft(t *testing.T) {
	app := setupTestApp(t)
	listener := createTestUser(t, app, "Listener", "listener@example.com", false)
	movie := seedStreamTestMovie(t, app, "mp4", "video/mp4", make([]byte, 32<<20))
	var logs bytes.Buffer
	app.Logger = slog.New(slog.NewTextHandler(&logs, nil))

	done := make(chan struct{})
	router := authenticatedRouter(t, app, listener.ID)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		router.ServeHTTP(w, r)
	}))
	defer server.Close()

	res, err := http.Get(fmt.Sprintf("%s/api/movies/%d/stream", server.URL, movie.ID))
	must.NoErr(t, err)
	must.Eq(t, "status", res.StatusCode, http.StatusOK)
	must.NoErr(t, res.Body.Close())
	<-done

	if strings.Contains(logs.String(), "failed to stream") {
		t.Fatalf("a client that left was logged: %s", logs.String())
	}
}
