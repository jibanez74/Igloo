package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/scanner"
	spotifyapi "igloo/cmd/internal/spotify"

	"github.com/go-chi/chi/v5"
)

// mbGroup is one release group a fake MusicBrainz search answers with; the
// artist credit alternates names and join phrases.
type mbGroup struct {
	id, title, primary, date string
	secondary                []string
	credit                   []string
	count, score             int
}

func (g mbGroup) json() map[string]any {
	var credit []map[string]any
	for i := 0; i < len(g.credit); i += 2 {
		join := ""
		if i+1 < len(g.credit) {
			join = g.credit[i+1]
		}
		credit = append(credit, map[string]any{"name": g.credit[i], "joinphrase": join, "artist": map[string]any{"id": "artist-" + g.credit[i]}})
	}
	group := map[string]any{
		"id": g.id, "title": g.title, "primary-type": g.primary, "first-release-date": g.date,
		"count": g.count, "score": g.score, "artist-credit": credit,
	}
	if len(g.secondary) > 0 {
		group["secondary-types"] = g.secondary
	}
	return group
}

// fakeMusicBrainz answers release-group searches by their query, with no
// groups for any other query, and records the queries; status, when set,
// answers every request instead.
type fakeMusicBrainz struct {
	mu      sync.Mutex
	answers map[string][]mbGroup
	// artists answers artist searches by their query.
	artists map[string][]map[string]any
	queries []string
	status  int
}

func (f *fakeMusicBrainz) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path != "/ws/2/release-group" && r.URL.Path != "/ws/2/artist" {
		http.NotFound(w, r)
		return
	}
	query := r.URL.Query().Get("query")
	f.queries = append(f.queries, query)
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	if r.URL.Path == "/ws/2/artist" {
		_ = json.NewEncoder(w).Encode(map[string]any{"artists": append([]map[string]any{}, f.artists[query]...)})
		return
	}
	groups := []map[string]any{}
	for _, group := range f.answers[query] {
		groups = append(groups, group.json())
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"release-groups": groups})
}

func (f *fakeMusicBrainz) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.queries...)
}

// useMusicBrainz turns MusicBrainz on, read from fake. A test server is not
// the official host, so its requests are not spaced.
func useMusicBrainz(t *testing.T, app *Application, fake *fakeMusicBrainz) {
	t.Helper()
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	settings := *app.CurrentSettings()
	settings.EnableMusicbrainz = true
	settings.MusicbrainzUrl = server.URL
	app.SetSettings(&settings)
}

func noMusicBrainz(app *Application) {
	settings := *app.CurrentSettings()
	settings.EnableMusicbrainz = false
	app.SetSettings(&settings)
}

// libraryAlbum saves an album and the alias key its tags would give it.
func libraryAlbum(t *testing.T, app *Application, title, albumArtist string, spotifyID sql.NullString, groupID string) int64 {
	t.Helper()
	ctx := context.Background()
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
	if groupID != "" {
		_, err = app.DB.ExecContext(ctx, `UPDATE albums SET musicbrainz_release_group_id = ? WHERE id = ?`, groupID, album.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	return album.ID
}

type albumSearchResponse struct {
	Error   bool   `json:"error"`
	Message string `json:"message"`
	Data    struct {
		Results []struct {
			Provider         string   `json:"provider"`
			ProviderID       string   `json:"provider_id"`
			ProviderURL      string   `json:"provider_url"`
			Title            string   `json:"title"`
			ArtistNames      []string `json:"artist_names"`
			ReleaseDate      string   `json:"release_date"`
			AlbumType        string   `json:"album_type"`
			TotalTracks      *int     `json:"total_tracks"`
			CoverURL         string   `json:"cover_url"`
			AlreadyInLibrary bool     `json:"already_in_library"`
			LibraryAlbumID   *int64   `json:"library_album_id"`
		} `json:"results"`
	} `json:"data"`
}

// searchAlbums posts body to the album search and checks the status.
func searchAlbums(t *testing.T, router http.Handler, body string, wantStatus int) albumSearchResponse {
	t.Helper()
	w := httptest.NewRecorder()
	req := newOpenAPIJSONRequest(http.MethodPost, "/api/music/album-search", body)
	router.ServeHTTP(w, req)
	if w.Code != wantStatus {
		t.Fatalf("status = %d, want %d, body = %s", w.Code, wantStatus, w.Body.String())
	}
	assertOpenAPIExchange(t, "searchAlbumsToRequest", req, w)
	var resp albumSearchResponse
	err := json.NewDecoder(w.Body).Decode(&resp)
	if err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp
}

func viewerRouter(t *testing.T, app *Application) http.Handler {
	t.Helper()
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	return authenticatedRouter(t, app, viewer.ID)
}

func TestGetAlbumSearchStatus_HTTP(t *testing.T) {
	app := setupTestApp(t)
	router := viewerRouter(t, app)
	status := func() bool {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/music/album-search/status", nil)
		router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
		assertOpenAPIExchange(t, "getAlbumSearchStatus", req, w)
		var resp struct {
			Data struct {
				Available bool `json:"available"`
			} `json:"data"`
		}
		err := json.NewDecoder(w.Body).Decode(&resp)
		if err != nil {
			t.Fatal(err)
		}
		return resp.Data.Available
	}

	noMusicBrainz(app)
	if status() {
		t.Fatal("available with MusicBrainz off and no Spotify credentials")
	}
	useSpotify(t, app, &spotifyHandlerStub{})
	if !status() {
		t.Fatal("unavailable with Spotify credentials")
	}
	app.SpotifyFor = nil
	useMusicBrainz(t, app, &fakeMusicBrainz{})
	if !status() {
		t.Fatal("unavailable with MusicBrainz on")
	}
}

// Equal matches rank by how many editions they have, so the well-known
// album leads; each result says whether the library holds it, by release
// group or, for an album with none, by name.
func TestSearchAlbumsToRequest_MusicBrainzRanksAndFlagsLibraryAlbums(t *testing.T) {
	app := setupTestApp(t)
	coldplay := libraryAlbum(t, app, "Parachutes", "Coldplay", sql.NullString{}, "coldplay-group")
	// No release group yet: found by its name.
	iero := libraryAlbum(t, app, "Parachutes", "Frank Iero and the Patience", sql.NullString{}, "")
	// Another release group under the same name: a different album.
	libraryAlbum(t, app, "Parachutes", "Charlie Simpson", sql.NullString{}, "simpson-other-group")
	// The credit spelled as the provider writes it, join phrase and all.
	saberz := libraryAlbum(t, app, "Parachutes", "SaberZ feat. Allan James", sql.NullString{}, "")

	fake := &fakeMusicBrainz{answers: map[string][]mbGroup{`releasegroup:"Parachutes"`: {
		{id: "simpson-group", title: "Parachutes", primary: "EP", date: "2011-08-07", credit: []string{"Charlie Simpson"}, count: 1, score: 100},
		{id: "saberz-group", title: "Parachutes", primary: "Single", date: "2016-07-06", credit: []string{"SaberZ", " feat. ", "Allan James"}, count: 1, score: 100},
		{id: "without-group", title: "Without Parachutes", primary: "Album", secondary: []string{"Compilation", "Live"}, date: "2002", credit: []string{"Coldplay"}, count: 1, score: 85},
		{id: "iero-group", title: "Parachutes", primary: "Album", date: "2016-10-28", credit: []string{"Frank Iero and the Patience"}, count: 3, score: 100},
		{id: "coldplay-group", title: "Parachutes", primary: "Album", date: "2000-07-10", credit: []string{"Coldplay"}, count: 39, score: 100},
	}}}
	useMusicBrainz(t, app, fake)
	stub := &spotifyHandlerStub{}
	useSpotify(t, app, stub)
	router := viewerRouter(t, app)

	resp := searchAlbums(t, router, `{"title":"  Parachutes "}`, http.StatusOK)
	results := resp.Data.Results
	var order []string
	for _, result := range results {
		order = append(order, result.ProviderID)
	}
	if got := strings.Join(order, " "); got != "coldplay-group iero-group simpson-group saberz-group without-group" {
		t.Fatalf("order = %s", got)
	}
	first := results[0]
	if first.Provider != "musicbrainz" || first.ProviderURL != "https://musicbrainz.org/release-group/coldplay-group" ||
		first.Title != "Parachutes" || first.ReleaseDate != "2000-07-10" || first.AlbumType != "album" || first.TotalTracks != nil ||
		first.CoverURL != "https://coverartarchive.org/release-group/coldplay-group/front-250" {
		t.Fatalf("first = %+v", first)
	}
	if got := results[4].AlbumType; got != "album (compilation, live)" {
		t.Fatalf("secondary types = %q", got)
	}
	if got := strings.Join(results[3].ArtistNames, "|"); got != "SaberZ|Allan James" {
		t.Fatalf("artist names = %q", got)
	}
	want := map[string]int64{"coldplay-group": coldplay, "iero-group": iero, "saberz-group": saberz}
	for _, result := range results {
		albumID, flagged := want[result.ProviderID]
		if result.AlreadyInLibrary != flagged || (flagged && (result.LibraryAlbumID == nil || *result.LibraryAlbumID != albumID)) {
			t.Fatalf("%s: in library %v (%v), want %v (%d)", result.ProviderID, result.AlreadyInLibrary, result.LibraryAlbumID, flagged, albumID)
		}
	}
	if len(stub.searchTitles) != 0 {
		t.Fatalf("Spotify searched %v though MusicBrainz answered", stub.searchTitles)
	}

	searchAlbums(t, router, `{"title":"Parachutes","artist":" AC/DC "}`, http.StatusOK)
	queries := fake.seen()
	if got := queries[1]; got != `releasegroup:"Parachutes" AND artist:"AC\/DC"` {
		t.Fatalf("query with artist = %s", got)
	}
}

// Two editions share a release group: the one with tracks answers for it,
// as an album its last track left keeps its row and group and would open an
// empty page; of two with tracks, the oldest does.
func TestSearchAlbumsToRequest_MusicBrainzPrefersAnAlbumWithTracks(t *testing.T) {
	app := setupTestApp(t)
	emptied := libraryAlbum(t, app, "Parachutes", "Coldplay", sql.NullString{}, "coldplay-group")
	playable := libraryAlbum(t, app, "Parachutes (Deluxe)", "Coldplay", sql.NullString{}, "coldplay-group")
	newer := libraryAlbum(t, app, "Parachutes (Remaster)", "Coldplay", sql.NullString{}, "coldplay-group")
	musician := createTestMusician(t, app, "Coldplay")
	createTestTrack(t, app, "Yellow", "/music/yellow.flac", playable, musician)
	createTestTrack(t, app, "Shiver", "/music/shiver.flac", newer, musician)

	fake := &fakeMusicBrainz{answers: map[string][]mbGroup{`releasegroup:"Parachutes"`: {
		{id: "coldplay-group", title: "Parachutes", primary: "Album", date: "2000-07-10", credit: []string{"Coldplay"}, count: 39, score: 100},
	}}}
	useMusicBrainz(t, app, fake)
	router := viewerRouter(t, app)

	results := searchAlbums(t, router, `{"title":"Parachutes"}`, http.StatusOK).Data.Results
	if len(results) != 1 || results[0].LibraryAlbumID == nil || *results[0].LibraryAlbumID != playable {
		t.Fatalf("results = %+v, want album %d (not the emptied %d or the newer %d)", results, playable, emptied, newer)
	}
}

// A title typed as "artist album" matches no title, so the words are
// searched as free text.
func TestSearchAlbumsToRequest_MusicBrainzFallsBackToFreeText(t *testing.T) {
	app := setupTestApp(t)
	fake := &fakeMusicBrainz{answers: map[string][]mbGroup{`coldplay parachutes`: {
		{id: "coldplay-group", title: "Parachutes", primary: "Album", credit: []string{"Coldplay"}, count: 39, score: 100},
	}}}
	useMusicBrainz(t, app, fake)
	router := viewerRouter(t, app)

	resp := searchAlbums(t, router, `{"title":"coldplay parachutes"}`, http.StatusOK)
	if len(resp.Data.Results) != 1 || resp.Data.Results[0].ProviderID != "coldplay-group" {
		t.Fatalf("results = %+v", resp.Data.Results)
	}
	if got := strings.Join(fake.seen(), " | "); got != `releasegroup:"coldplay parachutes" | coldplay parachutes` {
		t.Fatalf("queries = %s", got)
	}

	// A typed artist keeps the search to that artist: free text would let
	// another artist's album stand in, and keep Spotify from being asked.
	stub := &spotifyHandlerStub{albums: []spotifyapi.SimpleAlbum{{ID: "sp-1", Name: "Parachutes", Artists: []spotifyapi.SimpleArtist{{Name: "Coldplay"}}}}}
	useSpotify(t, app, stub)
	resp = searchAlbums(t, router, `{"title":"coldplay parachutes","artist":"Coldplay"}`, http.StatusOK)
	if len(resp.Data.Results) != 1 || resp.Data.Results[0].Provider != "spotify" {
		t.Fatalf("results with an artist = %+v", resp.Data.Results)
	}
	if queries := fake.seen(); len(queries) != 3 || queries[2] != `releasegroup:"coldplay parachutes" AND artist:"Coldplay"` {
		t.Fatalf("queries = %q, want no free-text retry with an artist", queries)
	}
}

// Spotify answers when MusicBrainz found nothing or failed, and only then.
func TestSearchAlbumsToRequest_SpotifyBacksUpMusicBrainz(t *testing.T) {
	app := setupTestApp(t)
	fake := &fakeMusicBrainz{}
	useMusicBrainz(t, app, fake)
	stub := &spotifyHandlerStub{albums: []spotifyapi.SimpleAlbum{{
		ID: "sp-1", Name: "Blue Record", AlbumType: "album", ReleaseDate: "2026-01-02", TotalTracks: spotifyapi.Numeric(10),
		Artists: []spotifyapi.SimpleArtist{{Name: "The Band"}}, Images: []spotifyapi.Image{{URL: "https://i.scdn.co/image/cover.jpg"}},
	}}}
	useSpotify(t, app, stub)
	router := viewerRouter(t, app)

	resp := searchAlbums(t, router, `{"title":"Blue Record","artist":"The Band"}`, http.StatusOK)
	if len(resp.Data.Results) != 1 {
		t.Fatalf("results = %+v", resp.Data.Results)
	}
	result := resp.Data.Results[0]
	if result.Provider != "spotify" || result.ProviderID != "sp-1" || result.ProviderURL != "https://open.spotify.com/album/sp-1" ||
		result.TotalTracks == nil || *result.TotalTracks != 10 || result.CoverURL != "https://i.scdn.co/image/cover.jpg" {
		t.Fatalf("result = %+v", result)
	}
	if len(stub.searchTitles) != 1 || stub.searchTitles[0] != "Blue Record / The Band" {
		t.Fatalf("Spotify searches = %v, want the field search", stub.searchTitles)
	}

	fake.status = http.StatusInternalServerError
	resp = searchAlbums(t, router, `{"title":"Blue Record"}`, http.StatusOK)
	if len(resp.Data.Results) != 1 || resp.Data.Results[0].Provider != "spotify" {
		t.Fatalf("results after a MusicBrainz failure = %+v", resp.Data.Results)
	}
	if got := stub.searchTitles[1]; got != "Blue Record" {
		t.Fatalf("title-only Spotify search = %q", got)
	}

	// MusicBrainz failed, but Spotify answered that it has none.
	stub.albums = nil
	resp = searchAlbums(t, router, `{"title":"Blue Record"}`, http.StatusOK)
	if len(resp.Data.Results) != 0 {
		t.Fatalf("results = %+v", resp.Data.Results)
	}

	// Both failed: nothing to show, and saying "no matches" would be wrong.
	stub.searchErr = errors.New("spotify down")
	resp = searchAlbums(t, router, `{"title":"Blue Record"}`, http.StatusBadGateway)
	if !resp.Error {
		t.Fatalf("response = %+v", resp)
	}
}

// Spotify results are found in the library by Spotify id, else by name for
// albums with no Spotify id.
func TestSearchAlbumsToRequest_SpotifyResultsFlagLibraryAlbums(t *testing.T) {
	app := setupTestApp(t)
	noMusicBrainz(app)
	byID := libraryAlbum(t, app, "Blue Record", "The Band", helpers.NullString("album123"), "")
	cryPretty := libraryAlbum(t, app, "Cry Pretty", "Carrie Underwood", sql.NullString{}, "")
	loveForSale := libraryAlbum(t, app, "Love For Sale", "Tony Bennett & Lady Gaga", sql.NullString{}, "")
	// Matched on Spotify as another release: only its id may flag it.
	libraryAlbum(t, app, "Hello", "Adele", helpers.NullString("hello-single"), "")

	artists := func(names ...string) []spotifyapi.SimpleArtist {
		var credits []spotifyapi.SimpleArtist
		for _, name := range names {
			credits = append(credits, spotifyapi.SimpleArtist{Name: name})
		}
		return credits
	}
	useSpotify(t, app, &spotifyHandlerStub{albums: []spotifyapi.SimpleAlbum{
		{ID: "album123", Name: "Blue Record", Artists: artists("The Band")},
		{ID: "cry-pretty", Name: " CRY PRETTY ", Artists: artists("Carrie Underwood")},
		{ID: "love-for-sale", Name: "Love For Sale", Artists: artists("Tony Bennett", "Lady Gaga")},
		{ID: "hello-album", Name: "Hello", Artists: artists("Adele")},
	}})
	router := viewerRouter(t, app)

	resp := searchAlbums(t, router, `{"title":"anything"}`, http.StatusOK)
	want := map[string]int64{"album123": byID, "cry-pretty": cryPretty, "love-for-sale": loveForSale}
	if len(resp.Data.Results) != 4 {
		t.Fatalf("results = %+v", resp.Data.Results)
	}
	for _, result := range resp.Data.Results {
		albumID, flagged := want[result.ProviderID]
		if result.AlreadyInLibrary != flagged || (flagged && (result.LibraryAlbumID == nil || *result.LibraryAlbumID != albumID)) {
			t.Fatalf("%s: in library %v (%v), want %v (%d)", result.ProviderID, result.AlreadyInLibrary, result.LibraryAlbumID, flagged, albumID)
		}
	}
}

func TestSearchAlbumsToRequest_Errors(t *testing.T) {
	app := setupTestApp(t)
	noMusicBrainz(app)
	router := viewerRouter(t, app)

	resp := searchAlbums(t, router, `{"title":"Blue Record"}`, http.StatusServiceUnavailable)
	if !resp.Error {
		t.Fatalf("response = %+v", resp)
	}

	fake := &fakeMusicBrainz{}
	useMusicBrainz(t, app, fake)
	searchAlbums(t, router, `{"title":"   ","artist":"The Band"}`, http.StatusBadRequest)
	if len(fake.seen()) != 0 {
		t.Fatalf("a blank title searched: %v", fake.seen())
	}

	resp = searchAlbums(t, router, `{"title":"Nothing Like It"}`, http.StatusOK)
	if len(resp.Data.Results) != 0 {
		t.Fatalf("results = %+v", resp.Data.Results)
	}

	fake.status = http.StatusInternalServerError
	searchAlbums(t, router, `{"title":"Blue Record"}`, http.StatusBadGateway)
}

func TestSearchAlbumsToRequest_LibraryLookupFailure(t *testing.T) {
	app := setupTestApp(t)
	useMusicBrainz(t, app, &fakeMusicBrainz{answers: map[string][]mbGroup{`releasegroup:"Blue Record"`: {
		{id: "blue-group", title: "Blue Record", primary: "Album", credit: []string{"The Band"}, score: 100},
	}}})
	err := app.DB.Close()
	if err != nil {
		t.Fatalf("close database: %v", err)
	}
	router := chi.NewRouter()
	router.Post("/api/music/album-search", app.SearchAlbumsToRequest)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/music/album-search", strings.NewReader(`{"title":"Blue Record"}`))
	router.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500, body = %s", w.Code, w.Body.String())
	}
}

func TestAlbumIdentityCandidatesSpellTheCreditAsTagsDo(t *testing.T) {
	tests := []struct {
		name   string
		credit string
		names  []string
		want   []string
	}{
		{"no artists", "", nil, []string{}},
		{"one artist", "", []string{"Dolly Parton"}, []string{"dolly parton"}},
		{"credit equal to the name", "Dolly Parton", []string{"Dolly Parton"}, []string{"dolly parton"}},
		{"two artists", "", []string{"Tony Bennett", "Lady Gaga"}, []string{"tony bennett, lady gaga", "tony bennett & lady gaga", "tony bennett", "lady gaga"}},
		{"credit with a join phrase", "SaberZ feat. Allan James", []string{"SaberZ", "Allan James"}, []string{
			"saberz feat. allan james", "saberz, allan james", "saberz & allan james", "saberz", "allan james",
		}},
		{"three artists", "", []string{"Dolly Parton", "Linda Ronstadt", "Emmylou Harris"}, []string{
			"dolly parton, linda ronstadt, emmylou harris",
			"dolly parton & linda ronstadt & emmylou harris",
			"dolly parton, linda ronstadt & emmylou harris",
			"dolly parton", "linda ronstadt", "emmylou harris",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keys := albumIdentityCandidates(" Trio ", tt.credit, tt.names)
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
