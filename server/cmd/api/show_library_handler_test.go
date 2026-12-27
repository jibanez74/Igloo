package main

import (
	"encoding/json"
	"fmt"
	"igloo/cmd/internal/must"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// The empty-library table in library_handler_contract_test.go always validates an
// empty array, so this is the only coverage that checks a LatestShow element against
// the contract. The unenriched row exercises the nullable poster and premiere year.
// The contract rows are validated by TestListHandlers_ConformToOpenAPIWithRows;
// this pins the order the client relies on.
func TestGetLatestShows_NewestFirst(t *testing.T) {
	app := setupSessionTestApp(t)

	user := createTestUser(t, app, "Shows Contract User", "shows-contract@example.com", false)

	_, err := app.DB.Exec(`
 INSERT INTO shows (directory_path, local_name, premiere_year, name, poster_path)
 VALUES ('/shows/Contract Show (2026)', 'Contract Show', 2026, 'Contract Show', '/contract-show.jpg');
 INSERT INTO shows (directory_path, local_name, name)
 VALUES ('/shows/Unenriched Show', 'Unenriched Show', 'Unenriched Show');
 `)
	must.NoErr(t, err, "seed shows")

	response := httptest.NewRecorder()
	authenticatedRouter(t, app, user.ID).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/shows/latest", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body = %s", response.Code, http.StatusOK, response.Body.String())
	}

	var body struct {
		Data struct {
			Shows []struct {
				Name string `json:"name"`
			} `json:"shows"`
		} `json:"data"`
	}
	err = json.Unmarshal(response.Body.Bytes(), &body)
	must.NoErr(t, err, "decode body")
	if len(body.Data.Shows) != 2 || body.Data.Shows[0].Name != "Unenriched Show" {
		t.Fatalf("shows = %+v, want the last inserted show first", body.Data.Shows)
	}
}

// Sorting is case-insensitive on name and per_page is clamped, never rejected.
func TestGetShowsLibrary_SortsAndClampsPerPage(t *testing.T) {
	app := setupSessionTestApp(t)

	user := createTestUser(t, app, "Show Sort User", "show-sort@example.com", false)

	_, err := app.DB.Exec(`
 INSERT INTO shows (directory_path, local_name, name) VALUES ('/shows/beta', 'beta', 'beta');
 INSERT INTO shows (directory_path, local_name, name) VALUES ('/shows/Alpha', 'Alpha', 'Alpha');
 INSERT INTO shows (directory_path, local_name, name) VALUES ('/shows/gamma', 'gamma', 'gamma');
 `)
	must.NoErr(t, err, "seed shows")

	handler := authenticatedRouter(t, app, user.ID)

	cases := []struct {
		name        string
		query       string
		wantPerPage int64
		wantNames   []string
	}{
		{name: "asc default", query: "", wantPerPage: libraryDefaultPerPage, wantNames: []string{"Alpha", "beta", "gamma"}},
		{name: "desc clamped", query: "?sort=desc&per_page=999", wantPerPage: libraryMaxPerPage, wantNames: []string{"gamma", "beta", "Alpha"}},
		{name: "page past the last offset", query: "?page=9223372036854775807", wantPerPage: libraryDefaultPerPage, wantNames: []string{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/api/shows/library"+tc.query, nil)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d, body = %s", response.Code, http.StatusOK, response.Body.String())
			}

			var body struct {
				Data struct {
					Shows []struct {
						Name string `json:"name"`
					} `json:"shows"`
					Total   int64 `json:"total"`
					PerPage int64 `json:"per_page"`
				} `json:"data"`
			}
			err := json.Unmarshal(response.Body.Bytes(), &body)
			must.NoErr(t, err, "decode body")

			if body.Data.Total != 3 || body.Data.PerPage != tc.wantPerPage {
				t.Fatalf("total = %d, per_page = %d, want 3 and %d", body.Data.Total, body.Data.PerPage, tc.wantPerPage)
			}
			must.Eq(t, "shows length", len(body.Data.Shows), len(tc.wantNames))
			for i, want := range tc.wantNames {
				if body.Data.Shows[i].Name != want {
					t.Fatalf("shows[%d] = %q, want %q", i, body.Data.Shows[i].Name, want)
				}
			}

			// per_page=999 is outside the documented input range, so only the
			// response is validated against the contract.
			assertOpenAPIResponse(t, "getShowsLibrary", request, response)
		})
	}
}

// The genre listing has its own descending query and row mapping.
func TestGetShowsByGenre_SortDescendingReversesTheAscendingOrder(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Genre Sort User", "genre-sort@example.com", false)
	showID := seedContractShow(t, app)
	var genreID int64
	err := app.DB.QueryRow("SELECT genre_id FROM show_genres WHERE show_id = ?", showID).Scan(&genreID)
	must.NoErr(t, err, "read seeded show genre")
	for _, name := range []string{"beta", "gamma"} {
		var siblingID int64
		err = app.DB.QueryRow("INSERT INTO shows (directory_path, local_name, name) VALUES (?, ?, ?) RETURNING id", "/shows/"+name, name, name).Scan(&siblingID)
		if err != nil {
			t.Fatalf("seed show %q: %v", name, err)
		}
		_, err = app.DB.Exec("INSERT INTO show_genres (show_id, genre_id) VALUES (?, ?)", siblingID, genreID)
		if err != nil {
			t.Fatalf("link show %q: %v", name, err)
		}
	}
	handler := authenticatedRouter(t, app, user.ID)

	listed := func(t *testing.T, sort string) []string {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/shows/genres/%d/shows?sort=%s", genreID, sort), nil))
		if response.Code != http.StatusOK {
			t.Fatalf("sort=%s status = %d: %s", sort, response.Code, response.Body.String())
		}
		var body struct {
			Data struct {
				Shows []struct {
					Name string `json:"name"`
				} `json:"shows"`
			} `json:"data"`
		}
		err := json.Unmarshal(response.Body.Bytes(), &body)
		if err != nil {
			t.Fatalf("decode sort=%s: %v", sort, err)
		}
		names := make([]string, 0, len(body.Data.Shows))
		for _, show := range body.Data.Shows {
			names = append(names, show.Name)
		}
		return names
	}

	ascending := listed(t, "asc")
	descending := listed(t, "desc")
	if len(ascending) != 3 {
		t.Fatalf("ascending shows = %v, want all three", ascending)
	}
	slices.Reverse(ascending)
	if !slices.Equal(descending, ascending) {
		t.Fatalf("descending shows = %v, want %v", descending, ascending)
	}
}

// The empty-library contract table covers the zero shape; this pins that the
// three figures are the library's own rows (the seed stores 1 show, 3 seasons
// and 4 episodes, against a TMDB season-2 count of 8 that must not leak in).
func TestGetShowsStats_CountsShowsSeasonsAndEpisodes(t *testing.T) {
	app := setupTestApp(t)
	user := createTestUser(t, app, "Shows Stats User", "shows-stats@example.com", false)
	seedContractShow(t, app)

	handler := authenticatedRouter(t, app, user.ID)
	response := serveOpenAPIExchange(t, handler, "getShowsStats", httptest.NewRequest(http.MethodGet, "/api/shows/stats", nil), http.StatusOK)

	var body struct {
		Data struct {
			TotalShows    int64 `json:"total_shows"`
			TotalSeasons  int64 `json:"total_seasons"`
			TotalEpisodes int64 `json:"total_episodes"`
		} `json:"data"`
	}
	err := json.Unmarshal(response.Body.Bytes(), &body)
	must.NoErr(t, err, "decode stats")

	if body.Data.TotalShows != 1 || body.Data.TotalSeasons != 3 || body.Data.TotalEpisodes != 4 {
		t.Fatalf("stats = %+v, want shows=1 seasons=3 episodes=4", body.Data)
	}
}
