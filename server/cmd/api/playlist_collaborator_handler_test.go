package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/must"
)

func TestMoviePlaylistCollaboratorManagement(t *testing.T) {
	app := setupTestApp(t)
	fixtures := createPlaylistFixtures(t, app)

	moviePlaylistID := strconv.FormatInt(fixtures.moviePlaylist.ID, 10)
	collaboratorsPath := "/api/movies/playlists/" + moviePlaylistID + "/collaborators"
	outsiderID := strconv.FormatInt(fixtures.outsider.ID, 10)

	w := serveAs(
		t,
		app,
		fixtures.owner.ID,
		http.MethodPost,
		collaboratorsPath,
		`{"user_id":`+outsiderID+`,"can_edit":true}`,
	)
	must.Status(t, w, http.StatusCreated)

	duplicate := newOpenAPIJSONRequest(http.MethodPost, collaboratorsPath, `{"user_id":`+outsiderID+`,"can_edit":false}`)
	serveOpenAPIExchange(t, authenticatedRouter(t, app, fixtures.owner.ID), "addMoviePlaylistCollaborator", duplicate, http.StatusConflict)

	w = serveAs(t, app, fixtures.owner.ID, http.MethodGet, collaboratorsPath, "")
	must.Status(t, w, http.StatusOK)

	var listResponse struct {
		Data struct {
			Collaborators []database.GetPlaylistCollaboratorsRow `json:"collaborators"`
		} `json:"data"`
	}
	err := json.Unmarshal(w.Body.Bytes(), &listResponse)
	must.NoErr(t, err, "decode collaborators response")

	foundOutsider := false
	for _, collaborator := range listResponse.Data.Collaborators {
		if collaborator.UserID == fixtures.outsider.ID {
			foundOutsider = true
			if !collaborator.CanEdit {
				t.Fatal("new movie playlist collaborator should have edit access")
			}
		}
	}
	if !foundOutsider {
		t.Fatalf("owner collaborator list does not include user %d", fixtures.outsider.ID)
	}

	moviesPath := "/api/movies/playlists/" + moviePlaylistID + "/movies"
	w = serveAs(
		t,
		app,
		fixtures.outsider.ID,
		http.MethodPost,
		moviesPath,
		`{"movie_ids":[`+strconv.FormatInt(fixtures.movieID, 10)+`]}`,
	)
	must.Status(t, w, http.StatusOK)

	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		path := collaboratorsPath
		body := ""
		if method == http.MethodPost {
			body = `{"user_id":` + strconv.FormatInt(fixtures.outsider.ID, 10) + `,"can_edit":false}`
		}
		if method == http.MethodDelete {
			path += "/" + outsiderID
		}

		w = serveAs(t, app, fixtures.viewer.ID, method, path, body)
		if w.Code != http.StatusForbidden {
			t.Fatalf("viewer %s collaborators status = %d, want 403: %s", method, w.Code, w.Body.String())
		}
	}

	trackCollaboratorsPath := "/api/movies/playlists/" +
		strconv.FormatInt(fixtures.trackPlaylist.ID, 10) +
		"/collaborators"
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		path := trackCollaboratorsPath
		body := ""
		if method == http.MethodPost {
			body = `{"user_id":` + outsiderID + `,"can_edit":true}`
		}
		if method == http.MethodDelete {
			path += "/" + outsiderID
		}

		w = serveAs(t, app, fixtures.owner.ID, method, path, body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("movie route %s track playlist status = %d, want 400: %s", method, w.Code, w.Body.String())
		}
	}

	w = serveAs(
		t,
		app,
		fixtures.owner.ID,
		http.MethodDelete,
		collaboratorsPath+"/"+outsiderID,
		"",
	)
	must.Status(t, w, http.StatusOK)

	w = serveAs(t, app, fixtures.outsider.ID, http.MethodGet, moviesPath, "")
	must.Status(t, w, http.StatusForbidden)
}

func TestAddCollaborator_MissingUserIDIsABadRequest(t *testing.T) {
	app := setupTestApp(t)
	fixtures := createPlaylistFixtures(t, app)
	router := authenticatedRouter(t, app, fixtures.owner.ID)

	for _, playlist := range []struct {
		path        string
		operationID string
	}{
		{"/api/music/playlists/" + strconv.FormatInt(fixtures.trackPlaylist.ID, 10) + "/collaborators", "addCollaborator"},
		{"/api/movies/playlists/" + strconv.FormatInt(fixtures.moviePlaylist.ID, 10) + "/collaborators", "addMoviePlaylistCollaborator"},
	} {
		for _, body := range []string{`{}`, `{"user_id":0}`} {
			req := newOpenAPIJSONRequest(http.MethodPost, playlist.path, body)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			assertOpenAPIResponse(t, playlist.operationID, req, w)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("%s %s status = %d, want 400: %s", playlist.path, body, w.Code, w.Body.String())
			}
		}
	}
}
