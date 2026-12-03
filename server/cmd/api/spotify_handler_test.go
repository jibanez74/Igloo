package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"igloo/cmd/internal/scanner/music"
	spotifyapi "igloo/cmd/internal/spotify"
)

// spotifyHandlerStub answers the request pickers' searches; the music
// worker's other methods, which no handler calls, are left to the nil
// interface.
type spotifyHandlerStub struct {
	music.SpotifyService
	albums       []spotifyapi.SimpleAlbum
	artists      []spotifyapi.FullArtist
	searchErr    error
	searchTitles []string
}

func (s *spotifyHandlerStub) SearchAlbumsByArtist(_ context.Context, title, artist string) ([]spotifyapi.SimpleAlbum, error) {
	s.searchTitles = append(s.searchTitles, title+" / "+artist)
	if s.searchErr != nil {
		return nil, s.searchErr
	}

	return s.albums, nil
}

func (s *spotifyHandlerStub) SearchAlbums(_ context.Context, title string) ([]spotifyapi.SimpleAlbum, error) {
	s.searchTitles = append(s.searchTitles, title)
	if s.searchErr != nil {
		return nil, s.searchErr
	}

	return s.albums, nil
}

func (s *spotifyHandlerStub) SearchTracks(_ context.Context, title string) ([]spotifyapi.FullTrack, error) {
	s.searchTitles = append(s.searchTitles, title)
	if s.searchErr != nil {
		return nil, s.searchErr
	}

	return nil, nil
}

func (s *spotifyHandlerStub) SearchArtists(_ context.Context, name string) ([]spotifyapi.FullArtist, error) {
	s.searchTitles = append(s.searchTitles, name)
	if s.searchErr != nil {
		return nil, s.searchErr
	}

	return s.artists, nil
}

var _ spotifyClient = (*spotifyHandlerStub)(nil)

// useSpotify gives the app Spotify credentials and answers every client for
// them with stub, as a settings save would make it ask.
func useSpotify(t *testing.T, app *Application, stub *spotifyHandlerStub) {
	t.Helper()
	settings := *app.CurrentSettings()
	settings.SpotifyClientID = sql.NullString{String: "client-id", Valid: true}
	settings.SpotifyClientSecret = sql.NullString{String: "client-secret", Valid: true}
	app.SetSettings(&settings)
	app.SpotifyFor = func(clientID, clientSecret string) spotifyClient {
		if clientID != "client-id" || clientSecret != "client-secret" {
			t.Errorf("client built for %q/%q, want the settings' credentials", clientID, clientSecret)
		}
		return stub
	}
}

func TestGetSpotifyStatus_HTTP(t *testing.T) {
	app := setupTestApp(t)

	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	router := authenticatedRouter(t, app, viewer.ID)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/spotify/status", nil)
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	assertOpenAPIExchange(t, "getSpotifyStatus", req, w)

	var unavailableResp struct {
		Error bool `json:"error"`
		Data  struct {
			Available bool `json:"available"`
		} `json:"data"`
	}
	err := json.NewDecoder(w.Body).Decode(&unavailableResp)
	if err != nil {
		t.Fatalf("decode unavailable response: %v", err)
	}
	if unavailableResp.Data.Available {
		t.Fatal("expected Spotify status to be unavailable without credentials")
	}

	useSpotify(t, app, &spotifyHandlerStub{})
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/spotify/status", nil)
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}

	var availableResp struct {
		Error bool `json:"error"`
		Data  struct {
			Available bool `json:"available"`
		} `json:"data"`
	}
	err = json.NewDecoder(w.Body).Decode(&availableResp)
	if err != nil {
		t.Fatalf("decode available response: %v", err)
	}
	if !availableResp.Data.Available {
		t.Fatal("expected Spotify status to be available with credentials")
	}
}

func TestSearchSpotifyTracks_HTTPConformsToOpenAPI(t *testing.T) {
	app := setupTestApp(t)
	useSpotify(t, app, &spotifyHandlerStub{})

	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	router := authenticatedRouter(t, app, viewer.ID)

	req := newOpenAPIJSONRequest(http.MethodPost, "/api/spotify/tracks/search", `{"title":"Blue Train"}`)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	assertOpenAPIExchange(t, "searchSpotifyTracks", req, response)
}

// The client is kept while the credentials stay, so its app token serves
// every request, and replaced when they change.
func TestSpotifyClientsKeepOneClientPerCredentials(t *testing.T) {
	clients := &spotifyClients{}
	first := clients.get("id", "secret")
	if clients.get("id", "secret") != first {
		t.Fatal("the same credentials built a new client")
	}
	rotated := clients.get("id", "rotated")
	if rotated == first {
		t.Fatal("new credentials kept the old client")
	}
	if clients.get("id", "rotated") != rotated {
		t.Fatal("the new credentials' client was not kept")
	}
}
