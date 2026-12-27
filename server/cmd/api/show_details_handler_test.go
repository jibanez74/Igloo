package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"igloo/cmd/internal/must"
)

type showDetailsBody struct {
	Data struct {
		Show struct {
			Name             string `json:"name"`
			TmdbEpisodeCount struct {
				Int64 int64 `json:"Int64"`
				Valid bool  `json:"Valid"`
			} `json:"tmdb_episode_count"`
		} `json:"show"`
		Seasons []struct {
			SeasonNumber     int64 `json:"season_number"`
			TmdbEpisodeCount struct {
				Int64 int64 `json:"Int64"`
				Valid bool  `json:"Valid"`
			} `json:"tmdb_episode_count"`
			AvailableEpisodeCount int64 `json:"available_episode_count"`
		} `json:"seasons"`
		Cast []struct {
			CreditID string `json:"credit_id"`
			ArtistID int64  `json:"artist_id"`
		} `json:"cast"`
		Crew []struct {
			CreditID string `json:"credit_id"`
		} `json:"crew"`
		Creators []struct {
			Name string `json:"name"`
		} `json:"creators"`
		Genres []struct {
			Tag string `json:"tag"`
		} `json:"genres"`
		Networks []struct {
			Name string `json:"name"`
		} `json:"networks"`
		ProductionCompanies []struct {
			Name string `json:"name"`
		} `json:"production_companies"`
		ExtraVideos []struct {
			Key string `json:"key"`
		} `json:"extra_videos"`
	} `json:"data"`
}

func TestGetShowDetails_ConformsToOpenAPI(t *testing.T) {
	app := setupTestApp(t)

	user := createTestUser(t, app, "Show Details User", "show-details@example.com", false)
	showID := seedContractShow(t, app)

	handler := authenticatedRouter(t, app, user.ID)

	request := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/shows/details/%d", showID), nil)
	response := serveOpenAPIExchange(t, handler, "getShowDetails", request, http.StatusOK)

	// Every collection is asserted non-empty: an empty array validates against
	// the contract vacuously, so a seeding failure would pass silently.
	var body showDetailsBody
	err := json.Unmarshal(response.Body.Bytes(), &body)
	must.NoErr(t, err, "decode body")

	if body.Data.Show.Name != "Contract Detail Show" {
		t.Fatalf("show name = %q, want %q", body.Data.Show.Name, "Contract Detail Show")
	}

	if len(body.Data.Seasons) != 3 {
		t.Fatalf("seasons length = %d, want 3, body = %s", len(body.Data.Seasons), response.Body.String())
	}

	// Specials sort last even though they were inserted first and number zero.
	gotOrder := []int64{}
	for _, s := range body.Data.Seasons {
		gotOrder = append(gotOrder, s.SeasonNumber)
	}
	wantOrder := []int64{1, 2, 0}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Fatalf("season order = %v, want %v (specials last)", gotOrder, wantOrder)
	}

	// Season 2 is partially present: TMDB counts 8 episodes, one is on disk.
	season2 := body.Data.Seasons[1]
	if season2.AvailableEpisodeCount != 1 {
		t.Fatalf("season 2 available_episode_count = %d, want 1", season2.AvailableEpisodeCount)
	}
	if !season2.TmdbEpisodeCount.Valid || season2.TmdbEpisodeCount.Int64 != 8 {
		t.Fatalf("season 2 tmdb_episode_count = %+v, want 8", season2.TmdbEpisodeCount)
	}

	if len(body.Data.Cast) != 3 {
		t.Fatalf("cast length = %d, want 3", len(body.Data.Cast))
	}
	// One artist holds two credits, so credit_id is what keeps the rows distinct.
	if body.Data.Cast[0].ArtistID != body.Data.Cast[1].ArtistID {
		t.Fatalf("expected the first two cast rows to share an artist, got %d and %d",
			body.Data.Cast[0].ArtistID, body.Data.Cast[1].ArtistID)
	}
	if body.Data.Cast[0].CreditID == body.Data.Cast[1].CreditID {
		t.Fatalf("cast credit_id collision: %q", body.Data.Cast[0].CreditID)
	}

	if len(body.Data.Crew) != 2 {
		t.Fatalf("crew length = %d, want 2", len(body.Data.Crew))
	}
	if len(body.Data.Creators) != 1 {
		t.Fatalf("creators length = %d, want 1", len(body.Data.Creators))
	}
	if len(body.Data.Genres) != 1 {
		t.Fatalf("genres length = %d, want 1", len(body.Data.Genres))
	}
	if len(body.Data.Networks) != 1 {
		t.Fatalf("networks length = %d, want 1", len(body.Data.Networks))
	}
	if len(body.Data.ProductionCompanies) != 1 {
		t.Fatalf("production_companies length = %d, want 1", len(body.Data.ProductionCompanies))
	}
	if len(body.Data.ExtraVideos) != 1 {
		t.Fatalf("extra_videos length = %d, want 1", len(body.Data.ExtraVideos))
	}
}

type showSeasonEpisodesBody struct {
	Data struct {
		Season struct {
			SeasonNumber          int64 `json:"season_number"`
			AvailableEpisodeCount int64 `json:"available_episode_count"`
		} `json:"season"`
		Episodes []struct {
			EpisodeNumber int64  `json:"episode_number"`
			Name          string `json:"name"`
			TmdbRuntime   struct {
				Int64 int64 `json:"Int64"`
				Valid bool  `json:"Valid"`
			} `json:"tmdb_runtime"`
		} `json:"episodes"`
	} `json:"data"`
}

func TestGetShowSeasonEpisodes_ConformsToOpenAPI(t *testing.T) {
	app := setupTestApp(t)

	user := createTestUser(t, app, "Season Episodes User", "season-episodes@example.com", false)
	showID := seedContractShow(t, app)

	handler := authenticatedRouter(t, app, user.ID)

	request := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/shows/%d/seasons/1/episodes", showID), nil)
	response := serveOpenAPIExchange(t, handler, "getShowSeasonEpisodes", request, http.StatusOK)

	var body showSeasonEpisodesBody
	err := json.Unmarshal(response.Body.Bytes(), &body)
	must.NoErr(t, err, "decode body")

	if body.Data.Season.SeasonNumber != 1 {
		t.Fatalf("season_number = %d, want 1", body.Data.Season.SeasonNumber)
	}
	if len(body.Data.Episodes) != 2 {
		t.Fatalf("episodes length = %d, want 2, body = %s", len(body.Data.Episodes), response.Body.String())
	}
	if body.Data.Episodes[0].EpisodeNumber != 1 || body.Data.Episodes[1].EpisodeNumber != 2 {
		t.Fatalf("episodes are not ordered by number: %+v", body.Data.Episodes)
	}
	// The second episode was left unenriched, so its nullable columns are null.
	if body.Data.Episodes[1].TmdbRuntime.Valid {
		t.Fatalf("expected the unenriched episode to have a null tmdb_runtime, got %+v", body.Data.Episodes[1].TmdbRuntime)
	}
}

// Specials are season zero, which the route must treat as a real season rather
// than as a missing or invalid one.
func TestGetShowSeasonEpisodes_SpecialsAreSeasonZero(t *testing.T) {
	app := setupTestApp(t)

	user := createTestUser(t, app, "Specials User", "specials@example.com", false)
	showID := seedContractShow(t, app)

	handler := authenticatedRouter(t, app, user.ID)

	request := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/shows/%d/seasons/0/episodes", showID), nil)
	response := serveOpenAPIExchange(t, handler, "getShowSeasonEpisodes", request, http.StatusOK)

	var body showSeasonEpisodesBody
	err := json.Unmarshal(response.Body.Bytes(), &body)
	must.NoErr(t, err, "decode body")

	if body.Data.Season.SeasonNumber != 0 {
		t.Fatalf("season_number = %d, want 0", body.Data.Season.SeasonNumber)
	}
	if len(body.Data.Episodes) != 1 {
		t.Fatalf("episodes length = %d, want 1", len(body.Data.Episodes))
	}
}

// A season number that exists for some other show must not leak across shows.
// A negative season parses, but the contract's SeasonNumberPath starts at zero,
// so it is rejected as invalid rather than looked up and reported missing.
// Unparsable and negative ids are outside the request schema, so only the
// response is validated against the contract.
func TestShowRoutes_RejectBadAndUnknownIDs(t *testing.T) {
	app := setupTestApp(t)
	user := createTestUser(t, app, "Show Bad ID User", "show-bad-id@example.com", false)
	showID := seedContractShow(t, app)
	handler := authenticatedRouter(t, app, user.ID)

	episodesPath := func(season string) string {
		return fmt.Sprintf("/api/shows/%d/seasons/%s/episodes", showID, season)
	}
	tests := []struct {
		name        string
		operationID string
		target      string
		status      int
		validate    func(*testing.T, string, *http.Request, *httptest.ResponseRecorder)
	}{
		{"GetShowDetails_RejectsUnparsableID", "getShowDetails", "/api/shows/details/not-a-number", http.StatusBadRequest, assertOpenAPIResponse},
		{"GetShowDetails_UnknownShowIsNotFound", "getShowDetails", "/api/shows/details/999999", http.StatusNotFound, assertOpenAPIExchange},
		{"GetShowSeasonEpisodes_UnknownSeasonIsNotFound", "getShowSeasonEpisodes", episodesPath("47"), http.StatusNotFound, assertOpenAPIExchange},
		{"GetShowSeasonEpisodes_UnknownShowIsNotFound", "getShowSeasonEpisodes", "/api/shows/999999/seasons/1/episodes", http.StatusNotFound, assertOpenAPIExchange},
		{"GetShowSeasonEpisodes_RejectsUnparsableSeasonNumber", "getShowSeasonEpisodes", episodesPath("not-a-number"), http.StatusBadRequest, assertOpenAPIResponse},
		{"GetShowSeasonEpisodes_RejectsNegativeSeasonNumber", "getShowSeasonEpisodes", episodesPath("-1"), http.StatusBadRequest, assertOpenAPIResponse},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, tt.target, nil)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			must.Status(t, response, tt.status)
			tt.validate(t, tt.operationID, request, response)
		})
	}
}
