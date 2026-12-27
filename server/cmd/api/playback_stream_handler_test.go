package main

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/must"
)

func seedStreamTestMovie(t *testing.T, app *Application, container, mimeType string, content []byte) database.Movie {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "Stream Test (2024)."+container)
	err := os.WriteFile(path, content, 0o644)
	must.NoErr(t, err, "write movie file")

	movieID, err := app.Queries.UpsertMovie(context.Background(), database.UpsertMovieParams{
		Title:     "Stream Test",
		FilePath:  path,
		FileName:  filepath.Base(path),
		Size:      int64(len(content)),
		Container: container,
		MimeType:  mimeType,
	})
	must.NoErr(t, err, "insert movie")
	movie, err := app.Queries.GetMovieByID(context.Background(), movieID)
	must.NoErr(t, err)
	return movie
}

func streamTestHandler(t *testing.T, app *Application) http.Handler {
	t.Helper()
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	return authenticatedRouter(t, app, viewer.ID)
}

func TestStreamMovieDerivesContentTypeFromContainer(t *testing.T) {
	app := setupTestApp(t)

	// The pinned container map wins over the stored type.
	movie := seedStreamTestMovie(t, app, "mkv", "application/octet-stream", []byte("matroska"))
	handler := streamTestHandler(t, app)

	w := serveRequest(t, handler, http.MethodGet, fmt.Sprintf("/api/movies/%d/stream", movie.ID), "")

	must.Eq(t, "status", w.Code, http.StatusOK)
	if got := w.Header().Get("Content-Type"); got != "video/x-matroska" {
		t.Errorf("Content-Type = %q, want video/x-matroska", got)
	}
}

// The bounded, conditional and unsatisfiable range forms are exercised for
// every media route by TestMediaResponsesConformToOpenAPI; the open-ended and
// suffix forms are only sent here.
func TestStreamMovieServesRanges(t *testing.T) {
	app := setupTestApp(t)

	content := bytes.Repeat([]byte("0123456789"), 30)
	movie := seedStreamTestMovie(t, app, "mp4", "video/mp4", content)
	handler := streamTestHandler(t, app)
	size := len(content)

	cases := []struct {
		name        string
		rangeHeader string
		wantStatus  int
		wantRange   string
		wantBody    []byte
	}{
		{
			name:        "open-ended range",
			rangeHeader: fmt.Sprintf("bytes=%d-", size-50),
			wantStatus:  http.StatusPartialContent,
			wantRange:   fmt.Sprintf("bytes %d-%d/%d", size-50, size-1, size),
			wantBody:    content[size-50:],
		},
		{
			name:        "suffix range",
			rangeHeader: "bytes=-100",
			wantStatus:  http.StatusPartialContent,
			wantRange:   fmt.Sprintf("bytes %d-%d/%d", size-100, size-1, size),
			wantBody:    content[size-100:],
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/movies/%d/stream", movie.ID), nil)
			req.Header.Set("Range", tc.rangeHeader)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)

			must.Eq(t, "status", w.Code, tc.wantStatus)
			if got := w.Header().Get("Content-Range"); got != tc.wantRange {
				t.Errorf("Content-Range = %q, want %q", got, tc.wantRange)
			}
			if tc.wantBody != nil && !bytes.Equal(w.Body.Bytes(), tc.wantBody) {
				t.Errorf("body = %d bytes, want the exact %d requested bytes", w.Body.Len(), len(tc.wantBody))
			}
		})
	}
}

// Pins the format; TestMediaResponsesConformToOpenAPI proves the ETag is honoured.
func TestStreamMovieETagFormat(t *testing.T) {
	app := setupTestApp(t)

	content := bytes.Repeat([]byte("0123456789"), 30)
	movie := seedStreamTestMovie(t, app, "mp4", "video/mp4", content)
	handler := streamTestHandler(t, app)

	w := serveRequest(t, handler, http.MethodGet, fmt.Sprintf("/api/movies/%d/stream", movie.ID), "")
	must.Eq(t, "status", w.Code, http.StatusOK)

	stat, err := os.Stat(movie.FilePath)
	must.NoErr(t, err, "stat movie file")
	want := fmt.Sprintf("\"%x-%x\"", stat.Size(), stat.ModTime().UnixNano())
	if etag := w.Header().Get("ETag"); etag != want {
		t.Errorf("ETag = %q, want %q", etag, want)
	}
}

func TestStreamMovieErrorPaths(t *testing.T) {
	app := setupTestApp(t)

	movie := seedStreamTestMovie(t, app, "mp4", "video/mp4", []byte("gone soon"))
	err := os.Remove(movie.FilePath)
	must.NoErr(t, err, "remove movie file")
	handler := streamTestHandler(t, app)

	cases := []struct {
		name       string
		target     string
		wantStatus int
	}{
		{name: "invalid id", target: "/api/movies/not-a-number/stream", wantStatus: http.StatusBadRequest},
		{name: "missing row", target: "/api/movies/999999/stream", wantStatus: http.StatusNotFound},
		{name: "file gone", target: fmt.Sprintf("/api/movies/%d/stream", movie.ID), wantStatus: http.StatusNotFound},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := serveRequest(t, handler, http.MethodGet, tc.target, "")

			must.Eq(t, "status", w.Code, tc.wantStatus)
		})
	}
}

// One 16-bit channel at 44.1 kHz, two samples.
const (
	testAIFF = "FORM\x00\x00\x00\x32AIFFCOMM\x00\x00\x00\x12\x00\x01\x00\x00\x00\x02\x00\x10\x40\x0e\xac\x44\x00\x00\x00\x00\x00\x00" +
		"SSND\x00\x00\x00\x0c\x00\x00\x00\x00\x00\x00\x00\x00\x01\x02\x03\x04"
	testAIFFAsWAV = "RIFF\x28\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x44\xac\x00\x00\x88\x58\x01\x00\x02\x00\x10\x00" +
		"data\x04\x00\x00\x00\x02\x01\x04\x03"
)

// TestMediaResponsesConformToOpenAPI covers the delivery of the WAV form.
func TestStreamTrackFormat(t *testing.T) {
	app := setupTestApp(t)
	listener := createTestUser(t, app, "Listener", "listener@example.com", false)
	handler := authenticatedRouter(t, app, listener.ID)
	aiffID := seedStreamTestTrack(t, app, sql.NullInt64{}, "audio/aiff", []byte(testAIFF)).ID
	flacID := seedStreamTestTrack(t, app, sql.NullInt64{}, "audio/flac", []byte("fLaC")).ID

	etags := map[string]bool{}
	for _, tt := range []struct {
		name        string
		id          int64
		query       string
		status      int
		contentType string
		body        string
	}{
		{"as stored", aiffID, "", http.StatusOK, "audio/aiff", testAIFF},
		{"as WAV", aiffID, "?format=wav", http.StatusOK, "audio/wav", testAIFFAsWAV},
		{"another format as WAV", flacID, "?format=wav", http.StatusUnsupportedMediaType, "application/json", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/music/tracks/%d/stream%s", tt.id, tt.query), nil)
			w := serveOpenAPIExchange(t, handler, "streamTrack", r, tt.status)
			must.Eq(t, "content type", w.Header().Get("Content-Type"), tt.contentType)
			if tt.status == http.StatusOK {
				must.Eq(t, "body", w.Body.String(), tt.body)
				etags[w.Header().Get("ETag")] = true
			}
		})
	}
	must.Eq(t, "a validator for each form", len(etags), 2)

	unknown := httptest.NewRecorder()
	handler.ServeHTTP(unknown, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/music/tracks/%d/stream?format=mp3", aiffID), nil))
	must.Status(t, unknown, http.StatusBadRequest)
}

// TestMediaResponsesConformToOpenAPI covers the file delivery.
func TestStreamTrack_MissingTrackReturnsNotFound(t *testing.T) {
	app := setupTestApp(t)
	listener := createTestUser(t, app, "Listener", "listener@example.com", false)

	w := httptest.NewRecorder()
	authenticatedRouter(t, app, listener.ID).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/music/tracks/999999/stream", nil))

	must.Eq(t, "status", w.Code, http.StatusNotFound)
}
