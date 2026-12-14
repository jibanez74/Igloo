package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// connectionCheckingWriter records whether the only database connection was
// still checked out when the handler first wrote the response body.
type connectionCheckingWriter struct {
	*httptest.ResponseRecorder
	app       *Application
	checked   bool
	heldInUse int
}

func (w *connectionCheckingWriter) Write(p []byte) (int, error) {
	if !w.checked {
		w.checked = true
		w.heldInUse = w.app.DB.Stats().InUse
	}
	return w.ResponseRecorder.Write(p)
}

// The database has one connection, so a read transaction still open while a
// slow client drains the response stalls every other request.
func TestReadTxHandlersReleaseTheConnectionBeforeWriting(t *testing.T) {
	app := setupTestApp(t)
	user := createTestUser(t, app, "Read Tx User", "read-tx@example.com", false)
	movieID := createTestMovie(t, app, "Read Tx Movie", "/movies/read-tx.mkv")
	albumID := createTestAlbum(t, app, "Read Tx Album", "Read Tx Artist")
	episode := seedPlaybackEpisode(t, app)
	handler := authenticatedRouter(t, app, user.ID)

	for _, target := range []string{
		fmt.Sprintf("/api/movies/details/%d", movieID),
		fmt.Sprintf("/api/movies/%d/technical-details", movieID),
		fmt.Sprintf("/api/shows/details/%d", episode.ShowID),
		fmt.Sprintf("/api/shows/%d/seasons/1/episodes", episode.ShowID),
		fmt.Sprintf("/api/shows/episodes/%d/technical-details", episode.Episode1),
		fmt.Sprintf("/api/music/albums/details/%d", albumID),
	} {
		t.Run(target, func(t *testing.T) {
			w := &connectionCheckingWriter{ResponseRecorder: httptest.NewRecorder(), app: app}
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
			}
			if !w.checked {
				t.Fatal("the handler never wrote a body")
			}
			if w.heldInUse != 0 {
				t.Errorf("connections in use while writing = %d, want 0", w.heldInUse)
			}
		})
	}
}
