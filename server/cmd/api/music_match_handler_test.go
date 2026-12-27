package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
	"igloo/cmd/internal/scanner/music"
	spotifyapi "igloo/cmd/internal/spotify"
)

type stubMusicMatches struct {
	calls []string
	err   error
}

func (s *stubMusicMatches) record(call string) error {
	s.calls = append(s.calls, call)
	return s.err
}

func (s *stubMusicMatches) FixAlbumMatch(_ context.Context, id int64, provider, providerID string) error {
	return s.record(fmt.Sprintf("fix album %d %s %s", id, provider, providerID))
}

func (s *stubMusicMatches) ResetAlbumMatch(_ context.Context, id int64) error {
	return s.record(fmt.Sprintf("reset album %d", id))
}

func (s *stubMusicMatches) RefreshAlbum(_ context.Context, id int64) error {
	return s.record(fmt.Sprintf("refresh album %d", id))
}

func (s *stubMusicMatches) FixMusicianMatch(_ context.Context, id int64, provider, providerID string) error {
	return s.record(fmt.Sprintf("fix musician %d %s %s", id, provider, providerID))
}

func (s *stubMusicMatches) ResetMusicianMatch(_ context.Context, id int64) error {
	return s.record(fmt.Sprintf("reset musician %d", id))
}

func (s *stubMusicMatches) RefreshMusician(_ context.Context, id int64) error {
	return s.record(fmt.Sprintf("refresh musician %d", id))
}

func adminRouter(t *testing.T, app *Application) http.Handler {
	t.Helper()
	admin := createTestUser(t, app, "Admin", "admin@example.com", true)
	return authenticatedRouter(t, app, admin.ID)
}

func matchExchange(t *testing.T, router http.Handler, operation, method, path, body string, wantStatus int) map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = newOpenAPIJSONRequest(method, path, body)
	}
	router.ServeHTTP(w, req)
	if w.Code != wantStatus {
		t.Fatalf("%s %s: status = %d, want %d, body = %s", method, path, w.Code, wantStatus, w.Body.String())
	}
	// A request the contract refuses is checked for its answer alone.
	if wantStatus == http.StatusBadRequest {
		assertOpenAPIResponse(t, operation, req, w)
	} else {
		assertOpenAPIExchange(t, operation, req, w)
	}
	var envelope map[string]any
	err := json.NewDecoder(w.Body).Decode(&envelope)
	must.NoErr(t, err, "decode response")
	return envelope
}

func TestMusicMatchRoutesAreAdminOnly(t *testing.T) {
	app := setupTestApp(t)
	stub := &stubMusicMatches{}
	app.MusicMatches = stub
	router := viewerRouter(t, app)

	requests := []struct{ operation, method, path, body string }{
		{"searchAlbumMatches", http.MethodPost, "/api/music/albums/1/match/search", `{"title":"Blue"}`},
		{"fixAlbumMatch", http.MethodPost, "/api/music/albums/1/match", `{"provider":"spotify","provider_id":"x"}`},
		{"resetAlbumMatch", http.MethodDelete, "/api/music/albums/1/match", ""},
		{"refreshAlbum", http.MethodPost, "/api/music/albums/1/refresh", ""},
		{"searchMusicianMatches", http.MethodPost, "/api/music/musicians/1/match/search", `{"name":"Blue"}`},
		{"fixMusicianMatch", http.MethodPost, "/api/music/musicians/1/match", `{"provider":"spotify","provider_id":"x"}`},
		{"resetMusicianMatch", http.MethodDelete, "/api/music/musicians/1/match", ""},
		{"refreshMusician", http.MethodPost, "/api/music/musicians/1/refresh", ""},
	}
	for _, r := range requests {
		matchExchange(t, router, r.operation, r.method, r.path, r.body, http.StatusForbidden)
	}
	if len(stub.calls) != 0 {
		t.Fatalf("a viewer reached the scanner: %v", stub.calls)
	}
}

func TestFixAlbumMatch_HTTP(t *testing.T) {
	app := setupTestApp(t)
	stub := &stubMusicMatches{}
	app.MusicMatches = stub
	router := adminRouter(t, app)

	resp := matchExchange(t, router, "fixAlbumMatch", http.MethodPost, "/api/music/albums/7/match", `{"provider":"musicbrainz","provider_id":" group-1 "}`, http.StatusOK)
	if resp["message"] != "Album match fixed" {
		t.Fatalf("response = %v", resp)
	}
	matchExchange(t, router, "fixMusicianMatch", http.MethodPost, "/api/music/musicians/8/match", `{"provider":"spotify","provider_id":"artist-1"}`, http.StatusOK)
	matchExchange(t, router, "resetAlbumMatch", http.MethodDelete, "/api/music/albums/7/match", "", http.StatusOK)
	matchExchange(t, router, "refreshMusician", http.MethodPost, "/api/music/musicians/8/refresh", "", http.StatusOK)
	matchExchange(t, router, "resetMusicianMatch", http.MethodDelete, "/api/music/musicians/8/match", "", http.StatusOK)
	want := []string{"fix album 7 musicbrainz group-1", "fix musician 8 spotify artist-1", "reset album 7", "refresh musician 8", "reset musician 8"}
	if !slices.Equal(stub.calls, want) {
		t.Fatalf("calls = %v, want %v", stub.calls, want)
	}

	stub.calls = nil
	for _, body := range []string{`{"provider":"tmdb","provider_id":"x"}`, `{"provider":"spotify","provider_id":"  "}`, `not json`} {
		matchExchange(t, router, "fixAlbumMatch", http.MethodPost, "/api/music/albums/7/match", body, http.StatusBadRequest)
	}
	if len(stub.calls) != 0 {
		t.Fatalf("a bad body reached the scanner: %v", stub.calls)
	}

	statuses := []struct {
		err    error
		status int
	}{
		{music.ErrMatchEntityNotFound, http.StatusNotFound},
		{music.ErrMatchProviderOff, http.StatusServiceUnavailable},
		{music.ErrMatchUnknown, http.StatusUnprocessableEntity},
		{music.ErrMatchClaimed, http.StatusConflict},
		{fmt.Errorf("%w: timeout", music.ErrMatchProviderFailed), http.StatusBadGateway},
		{errors.New("disk full"), http.StatusInternalServerError},
	}
	for _, tc := range statuses {
		stub.err = tc.err
		matchExchange(t, router, "fixAlbumMatch", http.MethodPost, "/api/music/albums/7/match", `{"provider":"spotify","provider_id":"x"}`, tc.status)
		matchExchange(t, router, "fixMusicianMatch", http.MethodPost, "/api/music/musicians/8/match", `{"provider":"musicbrainz","provider_id":"x"}`, tc.status)
	}
}

// Runs on the real scanner, not the stub.
func TestResetAndRefreshMatch_HTTP(t *testing.T) {
	app := setupTestApp(t)
	router := adminRouter(t, app)
	id := libraryAlbum(t, app, "Blue Record", "The Band", sql.NullString{}, "")
	_, err := app.DB.Exec(`UPDATE albums SET match_locked = 'spotify' WHERE id = ?`, id)
	must.NoErr(t, err)

	details := func() any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/music/albums/details/%d", id), nil)
		w := serveOpenAPIExchange(t, router, "getAlbumDetails", req, http.StatusOK)
		var resp struct {
			Data struct {
				Album map[string]any `json:"album"`
			} `json:"data"`
		}
		err := json.NewDecoder(w.Body).Decode(&resp)
		must.NoErr(t, err)
		return resp.Data.Album["match_locked"]
	}
	if lock := details(); lock != "spotify" {
		t.Fatalf("match_locked = %v", lock)
	}

	path := fmt.Sprintf("/api/music/albums/%d", id)
	matchExchange(t, router, "refreshAlbum", http.MethodPost, path+"/refresh", "", http.StatusOK)
	matchExchange(t, router, "resetAlbumMatch", http.MethodDelete, path+"/match", "", http.StatusOK)
	if lock := details(); lock != nil {
		t.Fatalf("match_locked = %v after a reset", lock)
	}
	matchExchange(t, router, "resetAlbumMatch", http.MethodDelete, "/api/music/albums/999/match", "", http.StatusNotFound)
	matchExchange(t, router, "refreshAlbum", http.MethodPost, "/api/music/albums/999/refresh", "", http.StatusNotFound)
	matchExchange(t, router, "resetMusicianMatch", http.MethodDelete, "/api/music/musicians/999/match", "", http.StatusNotFound)
	matchExchange(t, router, "refreshMusician", http.MethodPost, "/api/music/musicians/999/refresh", "", http.StatusNotFound)
}

type albumMatchResponse struct {
	Data struct {
		Results []struct {
			Provider       string `json:"provider"`
			ProviderID     string `json:"provider_id"`
			LibraryAlbumID *int64 `json:"library_album_id"`
		} `json:"results"`
	} `json:"data"`
}

func TestSearchAlbumMatches_HTTP(t *testing.T) {
	app := setupTestApp(t)
	router := adminRouter(t, app)
	id := libraryAlbum(t, app, "Blue Record", "The Band", sql.NullString{}, "group-own")
	other := libraryAlbum(t, app, "Other", "The Band", helpers.NullString("sp-held"), "")

	noMusicBrainz(app)
	matchExchange(t, router, "searchAlbumMatches", http.MethodPost, fmt.Sprintf("/api/music/albums/%d/match/search", id), `{"title":"Blue Record"}`, http.StatusServiceUnavailable)

	fake := &fakeMusicBrainz{answers: map[string][]mbGroup{
		`releasegroup:"Blue Record" AND artist:"The Band"`: {
			{id: "group-own", title: "Blue Record", primary: "Album", credit: []string{"The Band"}, score: 100},
			{id: "group-else", title: "Blue Record", primary: "Single", credit: []string{"The Band"}, score: 90},
		},
	}}
	useMusicBrainz(t, app, fake)
	stub := &spotifyHandlerStub{albums: []spotifyapi.SimpleAlbum{{ID: "sp-held", Name: "Blue Record"}, {ID: "sp-free", Name: "Blue Record"}}}
	useSpotify(t, app, stub)

	path := fmt.Sprintf("/api/music/albums/%d/match/search", id)
	matchExchange(t, router, "searchAlbumMatches", http.MethodPost, path, `{"title":" "}`, http.StatusBadRequest)
	// An artist search's field is unknown to an album search.
	matchExchange(t, router, "searchAlbumMatches", http.MethodPost, path, `{"title":"Blue Record","name":"The Band"}`, http.StatusBadRequest)
	matchExchange(t, router, "searchAlbumMatches", http.MethodPost, "/api/music/albums/999/match/search", `{"title":"Blue Record"}`, http.StatusNotFound)

	req := newOpenAPIJSONRequest(http.MethodPost, path, `{"title":"Blue Record","artist":"The Band"}`)
	w := serveOpenAPIExchange(t, router, "searchAlbumMatches", req, http.StatusOK)
	var resp albumMatchResponse
	err := json.NewDecoder(w.Body).Decode(&resp)
	must.NoErr(t, err)
	got := []string{}
	for _, result := range resp.Data.Results {
		mark := ""
		if result.LibraryAlbumID != nil {
			mark = fmt.Sprintf(" #%d", *result.LibraryAlbumID)
		}
		got = append(got, result.Provider+" "+result.ProviderID+mark)
	}
	want := []string{
		fmt.Sprintf("musicbrainz group-own #%d", id), "musicbrainz group-else",
		fmt.Sprintf("spotify sp-held #%d", other), "spotify sp-free",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("results = %v, want %v", got, want)
	}

	// One provider failing leaves the other's results; both failing is a 502.
	stub.searchErr = errors.New("offline")
	matchExchange(t, router, "searchAlbumMatches", http.MethodPost, path, `{"title":"Blue Record","artist":"The Band"}`, http.StatusOK)
	fake.status = http.StatusServiceUnavailable
	matchExchange(t, router, "searchAlbumMatches", http.MethodPost, path, `{"title":"Blue Record","artist":"The Band"}`, http.StatusBadGateway)
}

func TestSearchMusicianMatches_HTTP(t *testing.T) {
	app := setupTestApp(t)
	router := adminRouter(t, app)
	musician, err := app.Queries.UpsertMusician(context.Background(), database.UpsertMusicianParams{Name: "The Band", SortName: "The Band"})
	must.NoErr(t, err)
	_, err = app.DB.Exec(`UPDATE musicians SET musicbrainz_id = 'mb-own' WHERE id = ?`, musician.ID)
	must.NoErr(t, err)
	fake := &fakeMusicBrainz{artists: map[string][]map[string]any{
		`artist:"The Band"`: {
			{"id": "mb-own", "name": "The Band", "disambiguation": "Canadian-American rock group", "type": "Group", "country": "CA"},
			{"id": "mb-else", "name": "The Band"},
		},
	}}
	useMusicBrainz(t, app, fake)
	useSpotify(t, app, &spotifyHandlerStub{artists: []spotifyapi.FullArtist{
		{SimpleArtist: spotifyapi.SimpleArtist{ID: "sp-1", Name: "The Band"}, Images: []spotifyapi.Image{{URL: "https://i.scdn.co/image/band"}}},
	}})

	path := fmt.Sprintf("/api/music/musicians/%d/match/search", musician.ID)
	matchExchange(t, router, "searchMusicianMatches", http.MethodPost, path, `{"name":""}`, http.StatusBadRequest)
	// An album search's fields are unknown to an artist search.
	for _, body := range []string{`{"name":"The Band","title":"Blue Record"}`, `{"name":"The Band","artist":"The Band"}`} {
		matchExchange(t, router, "searchMusicianMatches", http.MethodPost, path, body, http.StatusBadRequest)
	}
	resp := matchExchange(t, router, "searchMusicianMatches", http.MethodPost, path, `{"name":"The Band"}`, http.StatusOK)
	results := resp["data"].(map[string]any)["results"].([]any)
	if len(results) != 3 {
		t.Fatalf("results = %v", results)
	}
	own := results[0].(map[string]any)
	if own["details"] != "Canadian-American rock group · Group · CA" || own["library_musician_id"] != float64(musician.ID) {
		t.Fatalf("own = %v", own)
	}
	if _, marked := results[1].(map[string]any)["library_musician_id"]; marked {
		t.Fatalf("another artist of the name is marked: %v", results[1])
	}
	sp := results[2].(map[string]any)
	if sp["provider"] != "spotify" || sp["image_url"] != "https://i.scdn.co/image/band" || sp["provider_url"] != "https://open.spotify.com/artist/sp-1" {
		t.Fatalf("spotify = %v", sp)
	}
}

// MusicBrainz's name search does not read aliases, so a name nobody bears
// itself is searched as one too.
func TestSearchMusicianMatchesTriesAliases(t *testing.T) {
	app := setupTestApp(t)
	router := adminRouter(t, app)
	musician, err := app.Queries.UpsertMusician(context.Background(), database.UpsertMusicianParams{Name: "Slim Shady", SortName: "Slim Shady"})
	must.NoErr(t, err)
	useMusicBrainz(t, app, &fakeMusicBrainz{artists: map[string][]map[string]any{
		`artist:"Slim Shady"`: {{"id": "mb-partial", "name": "Slim Shady Best Rapper"}},
		`alias:"Slim Shady"`:  {{"id": "mb-eminem", "name": "Eminem"}, {"id": "mb-partial", "name": "Slim Shady Best Rapper"}},
		`artist:"Eminem"`:     {{"id": "mb-eminem", "name": "Eminem"}},
		`alias:"Eminem"`:      {{"id": "mb-other", "name": "Someone Else"}},
	}})

	path := fmt.Sprintf("/api/music/musicians/%d/match/search", musician.ID)
	for name, want := range map[string][]string{
		"Slim Shady": {"mb-partial", "mb-eminem"},
		"Eminem":     {"mb-eminem"},
	} {
		resp := matchExchange(t, router, "searchMusicianMatches", http.MethodPost, path, fmt.Sprintf(`{"name":%q}`, name), http.StatusOK)
		var got []string
		for _, result := range resp["data"].(map[string]any)["results"].([]any) {
			got = append(got, result.(map[string]any)["provider_id"].(string))
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: results = %v, want %v", name, got, want)
		}
	}
}
