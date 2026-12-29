package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"igloo/cmd/internal/must"
)

func TestStream_RefusesAPlaybackWhoseFileChanged(t *testing.T) {
	const began, later = "550e8400-e29b-41d4-a716-446655440000", "550e8400-e29b-41d4-a716-446655440001"
	tests := []struct {
		name   string
		change func(t *testing.T, path string)
		want   int
	}{
		{name: "nothing", change: func(*testing.T, string) {}, want: http.StatusOK},
		{
			name: "permissions",
			change: func(t *testing.T, path string) {
				must.NoErr(t, os.Chmod(path, 0o600))
			},
			want: http.StatusOK,
		},
		{
			name: "size",
			change: func(t *testing.T, path string) {
				must.NoErr(t, os.WriteFile(path, []byte("another film"), 0o644))
			},
			want: http.StatusConflict,
		},
		{
			name: "modification time",
			change: func(t *testing.T, path string) {
				at := time.Now().Add(time.Hour)
				must.NoErr(t, os.Chtimes(path, at, at))
			},
			want: http.StatusConflict,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
			movieID, path := insertSubtitleStreamMovie(t, app, "mp4", "mov_text")
			stream := func(query string) *httptest.ResponseRecorder {
				return serveAs(t, app, viewer.ID, http.MethodGet, fmt.Sprintf("/api/movies/%d/stream%s", movieID, query), "")
			}
			must.Status(t, stream("?playback_session="+began), http.StatusOK)
			tt.change(t, path)

			must.Status(t, stream("?playback_session="+began), tt.want)
			must.Status(t, stream("?playback_session="+later), http.StatusOK)
			must.Status(t, stream(""), http.StatusOK)
		})
	}
}

func TestHLSManifest_RefusesAPlaybackWhoseFileChanged(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	movieID, path := insertSubtitleStreamMovie(t, app, "mp4", "mov_text")
	query := "playback_session=" + testPlaybackSessionID
	direct := serveAs(t, app, viewer.ID, http.MethodGet, fmt.Sprintf("/api/movies/%d/stream?%s", movieID, query), "")
	must.Status(t, direct, http.StatusOK)
	must.NoErr(t, os.WriteFile(path, []byte("another film"), 0o644))

	target := fmt.Sprintf("/api/movies/%d/hls/remux/playlist.m3u8?audio_track=0&start=0&%s", movieID, query)
	request := httptest.NewRequest(http.MethodGet, target, nil)
	response := serveOpenAPIExchange(t, authenticatedRouter(t, app, viewer.ID), "hlsManifest", request, http.StatusConflict)

	if strings.Contains(response.Body.String(), path) {
		t.Fatalf("the answer names the file: %s", response.Body)
	}
}

// A renamed file is still the open one, so its stream goes on.
func TestInvalidateCommitted_KeepsTheStreamOfARenamedFile(t *testing.T) {
	for _, sameFile := range []bool{true, false} {
		app := setupTestApp(t)
		app.HLS.sessions.SetDefault("movie", &HLSSession{Media: movieRef(5), FileID: 5, TempDir: t.TempDir()})
		app.HLS.sessions.SetDefault("episode", &HLSSession{Media: episodeRef(9), FileID: 6, TempDir: t.TempDir()})

		app.invalidateCommittedMovie(5, sameFile)
		app.invalidateCommittedShowFile(6, []int64{9}, sameFile)
		app.Wait.Wait()

		for _, key := range []string{"movie", "episode"} {
			_, running := app.HLS.sessions.Get(key)
			must.Eq(t, key+" stream still running", running, sameFile)
		}
	}
}
