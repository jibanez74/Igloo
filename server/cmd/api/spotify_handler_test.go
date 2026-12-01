package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/music"
	spotifyapi "igloo/cmd/internal/spotify"

	"github.com/go-chi/chi/v5"
)

// spotifyHandlerStub answers the request pickers' searches; the music
// worker's methods, which no handler calls, are left to the nil interface.
type spotifyHandlerStub struct {
	music.SpotifyService
	albums       []spotifyapi.SimpleAlbum
	searchErr    error
	searchTitles []string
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

func TestSearchSpotifyAlbums_HTTPMarksAlbumsWithoutSpotifyIDByName(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()
	libraryAlbum := func(title, albumArtist string, spotifyID sql.NullString) int64 {
		t.Helper()
		album, err := app.Queries.UpsertAlbum(ctx, database.UpsertAlbumParams{Title: title, SortTitle: title, Musician: helpers.NullString(albumArtist), SpotifyID: spotifyID})
		if err != nil {
			t.Fatalf("insert album %q: %v", title, err)
		}
		err = app.Queries.SaveMusicAlbumIdentity(ctx, database.SaveMusicAlbumIdentityParams{
			TitleKey:  scanner.NormalizedScanCacheKey(title),
			ArtistKey: scanner.NormalizedScanCacheKey(albumArtist),
			AlbumID:   album.ID,
		})
		if err != nil {
			t.Fatalf("save alias for %q: %v", title, err)
		}
		return album.ID
	}
	// Matched on Apple Music, so it has no Spotify id.
	cryPretty := libraryAlbum("Cry Pretty", "Carrie Underwood", sql.NullString{})
	loveForSale := libraryAlbum("Love For Sale", "Tony Bennett & Lady Gaga", sql.NullString{})
	// Matched on Spotify as another release: only its id may flag it.
	libraryAlbum("Hello", "Adele", helpers.NullString("hello-single"))
	libraryAlbum("Blue", "Local Band", sql.NullString{})

	artists := func(names ...string) []spotifyapi.SimpleArtist {
		credits := make([]spotifyapi.SimpleArtist, 0, len(names))
		for _, name := range names {
			credits = append(credits, spotifyapi.SimpleArtist{Name: name})
		}
		return credits
	}
	useSpotify(t, app, &spotifyHandlerStub{albums: []spotifyapi.SimpleAlbum{
		{ID: "cry-pretty", Name: " CRY PRETTY ", Artists: artists("Carrie Underwood")},
		{ID: "love-for-sale", Name: "Love For Sale", Artists: artists("Tony Bennett", "Lady Gaga")},
		{ID: "hello-album", Name: "Hello", Artists: artists("Adele")},
		{ID: "blue", Name: "Blue", Artists: artists("Joni Mitchell")},
	}})
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	router := authenticatedRouter(t, app, viewer.ID)

	w := httptest.NewRecorder()
	req := newOpenAPIJSONRequest(http.MethodPost, "/api/spotify/albums/search", `{"title":"anything"}`)
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	assertOpenAPIExchange(t, "searchSpotifyAlbums", req, w)

	var resp struct {
		Data struct {
			Results []struct {
				SpotifyID        string `json:"spotify_id"`
				AlreadyInLibrary bool   `json:"already_in_library"`
				LibraryAlbumID   *int64 `json:"library_album_id"`
			} `json:"results"`
		} `json:"data"`
	}
	err := json.NewDecoder(w.Body).Decode(&resp)
	if err != nil {
		t.Fatalf("decode response: %v", err)
	}
	want := map[string]int64{"cry-pretty": cryPretty, "love-for-sale": loveForSale}
	if len(resp.Data.Results) != 4 {
		t.Fatalf("result count = %d, want 4", len(resp.Data.Results))
	}
	for _, result := range resp.Data.Results {
		albumID, flagged := want[result.SpotifyID]
		if result.AlreadyInLibrary != flagged {
			t.Fatalf("%s: already_in_library = %v, want %v", result.SpotifyID, result.AlreadyInLibrary, flagged)
		}
		if flagged && (result.LibraryAlbumID == nil || *result.LibraryAlbumID != albumID) {
			t.Fatalf("%s: library_album_id = %v, want %d", result.SpotifyID, result.LibraryAlbumID, albumID)
		}
	}
}

func TestAlbumIdentityCandidatesSpellTheCreditAsTagsDo(t *testing.T) {
	credits := func(names ...string) spotifyapi.SimpleAlbum {
		album := spotifyapi.SimpleAlbum{Name: " Trio "}
		for _, name := range names {
			album.Artists = append(album.Artists, spotifyapi.SimpleArtist{Name: name})
		}
		return album
	}
	tests := []struct {
		name  string
		album spotifyapi.SimpleAlbum
		want  []string
	}{
		{"no artists", credits(), []string{}},
		{"one artist", credits("Dolly Parton"), []string{"dolly parton"}},
		{"two artists", credits("Tony Bennett", "Lady Gaga"), []string{"tony bennett, lady gaga", "tony bennett & lady gaga", "tony bennett", "lady gaga"}},
		{"three artists", credits("Dolly Parton", "Linda Ronstadt", "Emmylou Harris"), []string{
			"dolly parton, linda ronstadt, emmylou harris",
			"dolly parton & linda ronstadt & emmylou harris",
			"dolly parton, linda ronstadt & emmylou harris",
			"dolly parton", "linda ronstadt", "emmylou harris",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keys := albumIdentityCandidates(tt.album)
			got := make([]string, 0, len(keys))
			for _, key := range keys {
				if key[0] != "trio" {
					t.Fatalf("title key = %q, want trio", key[0])
				}
				got = append(got, key[1])
			}
			if strings.Join(got, "|") != strings.Join(tt.want, "|") {
				t.Fatalf("artist keys = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSearchSpotifyAlbums_HTTPMarksExistingLibraryMatches(t *testing.T) {
	app := setupTestApp(t)

	ctx := context.Background()
	existingAlbumIdentity, err := app.Queries.UpsertAlbum(ctx, database.UpsertAlbumParams{
		Title:     "Blue Record",
		SortTitle: "Blue Record",
		SpotifyID: helpers.NullString("album123"),
		Musician:  helpers.NullString("The Band"),
	})
	if err != nil {
		t.Fatalf("insert existing album: %v", err)
	}
	existingAlbum, err := app.Queries.GetAlbumByID(ctx, existingAlbumIdentity.ID)
	if err != nil {
		t.Fatal(err)
	}

	stub := &spotifyHandlerStub{
		albums: []spotifyapi.SimpleAlbum{
			{
				ID:          spotifyapi.ID("album123"),
				Name:        "Blue Record",
				AlbumType:   "album",
				ReleaseDate: "2026-01-02",
				TotalTracks: spotifyapi.Numeric(10),
				Artists: []spotifyapi.SimpleArtist{
					{Name: "The Band"},
				},
				Images: []spotifyapi.Image{
					{URL: "https://i.scdn.co/image/cover.jpg"},
				},
				ExternalURLs: map[string]string{
					"spotify": "https://open.spotify.com/album/album123",
				},
			},
			{
				ID:          spotifyapi.ID("album456"),
				Name:        "Blue Record Live",
				AlbumType:   "album",
				ReleaseDate: "2026",
				TotalTracks: spotifyapi.Numeric(8),
			},
		},
	}
	useSpotify(t, app, stub)

	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	router := authenticatedRouter(t, app, viewer.ID)

	w := httptest.NewRecorder()
	req := newOpenAPIJSONRequest(http.MethodPost, "/api/spotify/albums/search", `{"title":"  Blue Record  "}`)
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	assertOpenAPIExchange(t, "searchSpotifyAlbums", req, w)

	var resp struct {
		Error bool `json:"error"`
		Data  struct {
			Results []struct {
				SpotifyID        string   `json:"spotify_id"`
				Title            string   `json:"title"`
				ArtistNames      []string `json:"artist_names"`
				ReleaseDate      string   `json:"release_date"`
				AlbumType        string   `json:"album_type"`
				TotalTracks      int      `json:"total_tracks"`
				CoverURL         string   `json:"cover_url"`
				SpotifyURL       string   `json:"spotify_url"`
				AlreadyInLibrary bool     `json:"already_in_library"`
				LibraryAlbumID   *int64   `json:"library_album_id"`
			} `json:"results"`
		} `json:"data"`
	}
	err = json.NewDecoder(w.Body).Decode(&resp)
	if err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Error {
		t.Fatalf("expected success response: %+v", resp)
	}
	if len(resp.Data.Results) != 2 {
		t.Fatalf("result count = %d, want 2", len(resp.Data.Results))
	}
	first := resp.Data.Results[0]
	if first.SpotifyID != "album123" || first.Title != "Blue Record" {
		t.Fatalf("first result = %+v, want Blue Record album123", first)
	}
	if len(first.ArtistNames) != 1 || first.ArtistNames[0] != "The Band" {
		t.Fatalf("artist names = %+v, want The Band", first.ArtistNames)
	}
	if first.ReleaseDate != "2026-01-02" || first.AlbumType != "album" || first.TotalTracks != 10 {
		t.Fatalf("metadata = %+v, want release date/type/tracks", first)
	}
	if first.CoverURL != "https://i.scdn.co/image/cover.jpg" {
		t.Fatalf("cover_url = %q", first.CoverURL)
	}
	if first.SpotifyURL != "https://open.spotify.com/album/album123" {
		t.Fatalf("spotify_url = %q", first.SpotifyURL)
	}
	if !first.AlreadyInLibrary {
		t.Fatalf("expected first result to be flagged as already in library: %+v", first)
	}
	if first.LibraryAlbumID == nil || *first.LibraryAlbumID != existingAlbum.ID {
		t.Fatalf("library_album_id = %v, want %d", first.LibraryAlbumID, existingAlbum.ID)
	}
	if len(stub.searchTitles) != 1 || stub.searchTitles[0] != "Blue Record" {
		t.Fatalf("search titles = %+v, want trimmed Blue Record", stub.searchTitles)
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

func TestSearchSpotifyAlbums_HTTPReturnsErrorWhenLibraryLookupFails(t *testing.T) {
	app := setupTestApp(t)

	useSpotify(t, app, &spotifyHandlerStub{
		albums: []spotifyapi.SimpleAlbum{
			{
				ID:   spotifyapi.ID("album123"),
				Name: "Blue Record",
			},
		},
	})
	err := app.DB.Close()
	if err != nil {
		t.Fatalf("close database: %v", err)
	}

	router := chi.NewRouter()
	router.Post("/api/spotify/albums/search", app.SearchSpotifyAlbums)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/spotify/albums/search", strings.NewReader(`{"title":"Blue Record"}`))
	router.ServeHTTP(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500, body = %s", w.Code, w.Body.String())
	}
}

func TestSearchSpotifyAlbums_HTTPUnavailable(t *testing.T) {
	app := setupTestApp(t)

	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	router := authenticatedRouter(t, app, viewer.ID)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/spotify/albums/search", strings.NewReader(`{"title":"Blue Record"}`))
	router.ServeHTTP(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503, body = %s", w.Code, w.Body.String())
	}
}

func TestSearchSpotifyAlbums_HTTPValidationAndUpstreamErrors(t *testing.T) {
	app := setupTestApp(t)

	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	router := authenticatedRouter(t, app, viewer.ID)
	useSpotify(t, app, &spotifyHandlerStub{})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/spotify/albums/search", strings.NewReader(`{"title":"   "}`))
	router.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("empty title status = %d, want 400, body = %s", w.Code, w.Body.String())
	}

	useSpotify(t, app, &spotifyHandlerStub{searchErr: errors.New("spotify down")})
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/spotify/albums/search", strings.NewReader(`{"title":"Blue Record"}`))
	router.ServeHTTP(w, req)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("upstream error status = %d, want 502, body = %s", w.Code, w.Body.String())
	}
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
