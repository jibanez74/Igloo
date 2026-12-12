package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"igloo/cmd/internal/must"
	"igloo/cmd/internal/tmdb"
)

// The fixture's show is TMDB 4242. TMDB lists its specials, two seasons it
// serves, one it does not (3) and one whose data the client rejects (4).
func episodeMatchTmdb() *stubTmdbClient {
	return &stubTmdbClient{
		shows: map[int]*tmdb.TVShow{4242: {ID: 4242, Seasons: []tmdb.TVSeasonSummary{{SeasonNumber: 4}, {SeasonNumber: 2}, {SeasonNumber: 1}, {SeasonNumber: 3}, {SeasonNumber: 0}}}},
		seasons: map[[2]int]*tmdb.TVSeason{
			{4242, 0}: {ID: 900, SeasonNumber: 0, Name: "Specials", Episodes: []tmdb.TVEpisode{
				{ID: 9003, SeasonNumber: 0, EpisodeNumber: 3, Name: "Finale", Overview: "It ends.", AirDate: "2024-12-25", StillPath: "/finale.jpg", Runtime: 61,
					GuestStars: []tmdb.TVCastCredit{{TVPerson: tmdb.TVPerson{ID: 77, Name: "Guest Star"}, Character: "Herself", CreditID: "g1"}}},
				{ID: 9004, SeasonNumber: 0, EpisodeNumber: 4, Name: "Finale (2)"},
			}},
			{4242, 1}: {ID: 901, SeasonNumber: 1, Name: "Season 1", Episodes: []tmdb.TVEpisode{
				{ID: 70101, SeasonNumber: 1, EpisodeNumber: 1, Name: "Pilot", AirDate: "2024-03-08"},
				{ID: 70103, SeasonNumber: 1, EpisodeNumber: 3, Name: "Third"},
			}},
			{4242, 2}: {ID: 902, SeasonNumber: 2},
		},
		seasonErrs: map[[2]int]error{{4242, 4}: fmt.Errorf("%w: duplicate number", tmdb.ErrInvalidSeason)},
	}
}

func episodeMatchRouter(t *testing.T, app *Application, admin bool) http.Handler {
	t.Helper()
	actor := createTestUser(t, app, "Actor", "actor@example.com", admin)
	return authenticatedRouter(t, app, actor.ID)
}

func episodeMatchPath(episodeID int64, suffix string) string {
	return "/api/shows/episodes/" + strconv.FormatInt(episodeID, 10) + suffix
}

func TestGetShowEpisodeTmdbCandidates_ConformsToOpenAPI(t *testing.T) {
	app := setupTestApp(t)
	fixture := seedPlaybackEpisode(t, app)
	_, err := app.DB.Exec(`UPDATE show_episodes SET tmdb_id = 70101, tmdb_season_number = 1, tmdb_episode_number = 1 WHERE id = ?`, fixture.Episode1)
	must.NoErr(t, err)
	app.Tmdb = episodeMatchTmdb()
	router := episodeMatchRouter(t, app, true)

	req := httptest.NewRequest(http.MethodGet, episodeMatchPath(fixture.Episode1, "/tmdb-candidates"), nil)
	w := serveOpenAPIExchange(t, router, "getShowEpisodeTmdbCandidates", req, http.StatusOK)

	var body struct {
		Data showEpisodeTmdbCandidatesData `json:"data"`
	}
	must.NoErr(t, json.Unmarshal(w.Body.Bytes(), &body))
	local := body.Data.Episode
	if local.ID != fixture.Episode1 || local.SeasonNumber != 1 || local.EpisodeNumber != 1 || local.Name != "Pilot" || local.TmdbID != (sql.NullInt64{Int64: 70101, Valid: true}) ||
		local.TmdbSeasonNumber != (sql.NullInt64{Int64: 1, Valid: true}) || local.TmdbEpisodeNumber != (sql.NullInt64{Int64: 1, Valid: true}) {
		t.Fatalf("episode = %+v", local)
	}
	// Specials first; the season without episodes, the season TMDB does not
	// serve and the season with invalid data are left out.
	want := []episodeMatchSeason{
		{SeasonNumber: 0, Name: "Specials", Episodes: []episodeMatchCandidate{{TmdbID: 9003, EpisodeNumber: 3, Name: "Finale", AirDate: "2024-12-25"}, {TmdbID: 9004, EpisodeNumber: 4, Name: "Finale (2)"}}},
		{SeasonNumber: 1, Name: "Season 1", Episodes: []episodeMatchCandidate{{TmdbID: 70101, EpisodeNumber: 1, Name: "Pilot", AirDate: "2024-03-08"}, {TmdbID: 70103, EpisodeNumber: 3, Name: "Third"}}},
	}
	got, _ := json.Marshal(body.Data.Seasons)
	wanted, _ := json.Marshal(want)
	if string(got) != string(wanted) {
		t.Fatalf("seasons = %s\nwant      %s", got, wanted)
	}

	// An unmatched episode answers without coordinates.
	req = httptest.NewRequest(http.MethodGet, episodeMatchPath(fixture.Episode2, "/tmdb-candidates"), nil)
	w = serveOpenAPIExchange(t, router, "getShowEpisodeTmdbCandidates", req, http.StatusOK)
	must.NoErr(t, json.Unmarshal(w.Body.Bytes(), &body))
	if body.Data.Episode.TmdbID.Valid || body.Data.Episode.TmdbSeasonNumber.Valid || body.Data.Episode.TmdbEpisodeNumber.Valid {
		t.Fatalf("unmatched episode = %+v", body.Data.Episode)
	}
}

func TestShowEpisodeMatchRoutes_ErrorPaths(t *testing.T) {
	app := setupTestApp(t)
	fixture := seedPlaybackEpisode(t, app)
	router := episodeMatchRouter(t, app, true)
	pick := `{"tmdb_id":9003,"tmdb_season_number":0,"tmdb_episode_number":3}`
	candidates := func(id string) *http.Request {
		return httptest.NewRequest(http.MethodGet, "/api/shows/episodes/"+id+"/tmdb-candidates", nil)
	}
	match := func(id, body string) *http.Request {
		return newOpenAPIJSONRequest(http.MethodPut, "/api/shows/episodes/"+id+"/match", body)
	}
	known := strconv.FormatInt(fixture.Episode2, 10)

	serveOpenAPIExchange(t, router, "getShowEpisodeTmdbCandidates", candidates(known), http.StatusServiceUnavailable)
	serveOpenAPIExchange(t, router, "matchShowEpisode", match(known, pick), http.StatusServiceUnavailable)

	stub := episodeMatchTmdb()
	app.Tmdb = stub

	w := httptest.NewRecorder()
	router.ServeHTTP(w, candidates("bad"))
	must.Status(t, w, http.StatusBadRequest)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, match("bad", pick))
	must.Status(t, w, http.StatusBadRequest)

	for _, body := range []string{
		`{}`,
		`{"tmdb_id":9003,"tmdb_episode_number":3}`,
		`{"tmdb_id":9003,"tmdb_season_number":0}`,
		`{"tmdb_id":9003,"tmdb_season_number":-1,"tmdb_episode_number":3}`,
		`{"tmdb_id":9003,"tmdb_season_number":0,"tmdb_episode_number":0}`,
		`{"tmdb_season_number":0,"tmdb_episode_number":3}`,
		`{"tmdb_id":0,"tmdb_season_number":0,"tmdb_episode_number":3}`,
	} {
		w = httptest.NewRecorder()
		router.ServeHTTP(w, match(known, body))
		must.Status(t, w, http.StatusBadRequest)
	}

	serveOpenAPIExchange(t, router, "getShowEpisodeTmdbCandidates", candidates("999999"), http.StatusNotFound)
	serveOpenAPIExchange(t, router, "matchShowEpisode", match("999999", pick), http.StatusNotFound)

	// TMDB serves no season 3, no episode 9 in the specials, no episode 2 in
	// season 1, and nothing usable for season 4; the last one names an episode
	// TMDB now lists another one in place of.
	for _, body := range []string{
		`{"tmdb_id":3001,"tmdb_season_number":3,"tmdb_episode_number":1}`,
		`{"tmdb_id":9009,"tmdb_season_number":0,"tmdb_episode_number":9}`,
		`{"tmdb_id":70102,"tmdb_season_number":1,"tmdb_episode_number":2}`,
		`{"tmdb_id":4001,"tmdb_season_number":4,"tmdb_episode_number":1}`,
		`{"tmdb_id":9004,"tmdb_season_number":0,"tmdb_episode_number":3}`,
	} {
		w = serveOpenAPIExchange(t, router, "matchShowEpisode", match(known, body), http.StatusBadRequest)
		if !strings.Contains(w.Body.String(), "TMDB has no such episode") {
			t.Fatalf("body = %s", w.Body.String())
		}
	}

	stub.seasonErr = errors.New("tmdb unavailable")
	serveOpenAPIExchange(t, router, "getShowEpisodeTmdbCandidates", candidates(known), http.StatusInternalServerError)
	serveOpenAPIExchange(t, router, "matchShowEpisode", match(known, pick), http.StatusInternalServerError)
	stub.seasonErr = nil
	stub.shows = nil
	serveOpenAPIExchange(t, router, "getShowEpisodeTmdbCandidates", candidates(known), http.StatusInternalServerError)

	episode, err := app.Queries.GetShowEpisode(context.Background(), fixture.Episode2)
	must.NoErr(t, err)
	if episode.TmdbID.Valid || episode.Name != "Episode 2" {
		t.Fatalf("a refused match changed the episode: %+v", episode)
	}

	// Without a TMDB identity the show has no episodes to offer.
	_, err = app.DB.Exec(`UPDATE shows SET tmdb_id = NULL WHERE id = ?`, fixture.ShowID)
	must.NoErr(t, err)
	serveOpenAPIExchange(t, router, "getShowEpisodeTmdbCandidates", candidates(known), http.StatusConflict)
	serveOpenAPIExchange(t, router, "matchShowEpisode", match(known, pick), http.StatusConflict)
}

func TestShowEpisodeMatchRoutes_RequireAdmin(t *testing.T) {
	app := setupTestApp(t)
	fixture := seedPlaybackEpisode(t, app)
	app.Tmdb = episodeMatchTmdb()
	router := episodeMatchRouter(t, app, false)

	req := httptest.NewRequest(http.MethodGet, episodeMatchPath(fixture.Episode2, "/tmdb-candidates"), nil)
	serveOpenAPIExchange(t, router, "getShowEpisodeTmdbCandidates", req, http.StatusForbidden)
	req = newOpenAPIJSONRequest(http.MethodPut, episodeMatchPath(fixture.Episode2, "/match"), `{"tmdb_id":9003,"tmdb_season_number":0,"tmdb_episode_number":3}`)
	serveOpenAPIExchange(t, router, "matchShowEpisode", req, http.StatusForbidden)
}

func TestMatchShowEpisode_AppliesThePickedEpisode(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()
	fixture := seedPlaybackEpisode(t, app)
	must.NoErr(t, app.Queries.MarkShowEpisodeRetry(ctx, fixture.Episode2))
	app.Tmdb = episodeMatchTmdb()
	artwork := &artworkRequests{}
	app.Artwork = artwork
	router := episodeMatchRouter(t, app, true)

	req := newOpenAPIJSONRequest(http.MethodPut, episodeMatchPath(fixture.Episode2, "/match"), `{"tmdb_id":9003,"tmdb_season_number":0,"tmdb_episode_number":3}`)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	must.Status(t, w, http.StatusOK)
	assertOpenAPIExchange(t, "matchShowEpisode", req, w)
	if artwork.count.Load() != 1 {
		t.Fatalf("artwork passes requested = %d, want one for the new still", artwork.count.Load())
	}

	// Season zero is a real coordinate, and the local identity stays.
	episode, err := app.Queries.GetShowEpisode(ctx, fixture.Episode2)
	must.NoErr(t, err)
	if episode.Name != "Finale" || episode.TmdbID.Int64 != 9003 || episode.EpisodeNumber != 2 || episode.SeasonID != fixture.SeasonID ||
		episode.TmdbSeasonNumber != (sql.NullInt64{Int64: 0, Valid: true}) || episode.TmdbEpisodeNumber.Int64 != 3 ||
		episode.Overview.String != "It ends." || episode.AirDate.String != "2024-12-25" || episode.StillPathSource.String != "/finale.jpg" || episode.TmdbRuntime.Int64 != 61 {
		t.Fatalf("episode = %+v", episode)
	}
	var retries, links, guests int
	err = app.DB.QueryRow(`SELECT
		(SELECT COUNT(*) FROM show_episode_tmdb_retries WHERE episode_id = ?1),
		(SELECT COUNT(*) FROM show_episode_files WHERE episode_id = ?1 AND file_id = ?2),
		(SELECT COUNT(*) FROM show_episode_guest_cast WHERE episode_id = ?1)`, fixture.Episode2, fixture.FileID).Scan(&retries, &links, &guests)
	must.NoErr(t, err)
	if retries != 0 || links != 1 || guests != 1 {
		t.Fatalf("retries=%d links=%d guests=%d", retries, links, guests)
	}

	// A matched episode can be corrected, and its old credits go with it.
	req = newOpenAPIJSONRequest(http.MethodPut, episodeMatchPath(fixture.Episode2, "/match"), `{"tmdb_id":70103,"tmdb_season_number":1,"tmdb_episode_number":3}`)
	serveOpenAPIExchange(t, router, "matchShowEpisode", req, http.StatusOK)
	episode, err = app.Queries.GetShowEpisode(ctx, fixture.Episode2)
	must.NoErr(t, err)
	err = app.DB.QueryRow(`SELECT COUNT(*) FROM show_episode_guest_cast WHERE episode_id = ?`, fixture.Episode2).Scan(&guests)
	must.NoErr(t, err)
	if episode.Name != "Third" || episode.TmdbID.Int64 != 70103 || episode.StillPathSource.Valid || guests != 0 {
		t.Fatalf("corrected episode = %+v guests=%d", episode, guests)
	}
}

// Both halves of a two-parter the files split can take the one episode TMDB
// lists, and each keeps its part marker, as in a scan.
func TestMatchShowEpisode_KeepsTheFilesPartMarker(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()
	fixture := seedPlaybackEpisodeAt(t, app, "/tmp/Playback Show - S01E01E02 - Finale (1) + Finale (2).mkv", "mkv")
	app.Tmdb = episodeMatchTmdb()
	router := episodeMatchRouter(t, app, true)

	for _, id := range []int64{fixture.Episode1, fixture.Episode2} {
		req := newOpenAPIJSONRequest(http.MethodPut, episodeMatchPath(id, "/match"), `{"tmdb_id":9003,"tmdb_season_number":0,"tmdb_episode_number":3}`)
		serveOpenAPIExchange(t, router, "matchShowEpisode", req, http.StatusOK)
	}
	first, err := app.Queries.GetShowEpisode(ctx, fixture.Episode1)
	must.NoErr(t, err)
	second, err := app.Queries.GetShowEpisode(ctx, fixture.Episode2)
	must.NoErr(t, err)
	if first.Name != "Finale (1)" || second.Name != "Finale (2)" || first.TmdbID.Int64 != 9003 || second.TmdbID.Int64 != 9003 {
		t.Fatalf("names = %q, %q", first.Name, second.Name)
	}

	// TMDB's own marker is not doubled.
	marked := newOpenAPIJSONRequest(http.MethodPut, episodeMatchPath(fixture.Episode2, "/match"), `{"tmdb_id":9004,"tmdb_season_number":0,"tmdb_episode_number":4}`)
	serveOpenAPIExchange(t, router, "matchShowEpisode", marked, http.StatusOK)
	second, err = app.Queries.GetShowEpisode(ctx, fixture.Episode2)
	must.NoErr(t, err)
	if second.Name != "Finale (2)" {
		t.Fatalf("name = %q", second.Name)
	}

	// A title that is not the picked episode's lends it no marker.
	req := newOpenAPIJSONRequest(http.MethodPut, episodeMatchPath(fixture.Episode2, "/match"), `{"tmdb_id":70103,"tmdb_season_number":1,"tmdb_episode_number":3}`)
	serveOpenAPIExchange(t, router, "matchShowEpisode", req, http.StatusOK)
	second, err = app.Queries.GetShowEpisode(ctx, fixture.Episode2)
	must.NoErr(t, err)
	if second.Name != "Third" {
		t.Fatalf("name = %q", second.Name)
	}
}

// changingTmdb changes the library while TMDB answers.
type changingTmdb struct {
	*stubTmdbClient
	during func()
}

func (c changingTmdb) GetSeasonDetails(ctx context.Context, id, season int) (*tmdb.TVSeason, error) {
	c.during()
	return c.stubTmdbClient.GetSeasonDetails(ctx, id, season)
}

func TestMatchShowEpisode_RechecksTheLibraryBeforeWriting(t *testing.T) {
	pick := `{"tmdb_id":9003,"tmdb_season_number":0,"tmdb_episode_number":3}`
	for _, tc := range []struct {
		name   string
		during string
		want   int
	}{
		{"the show was matched to another TMDB show", `UPDATE shows SET tmdb_id = 5151`, http.StatusConflict},
		{"the show was deleted", `DELETE FROM shows`, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := setupTestApp(t)
			fixture := seedPlaybackEpisode(t, app)
			app.Tmdb = changingTmdb{stubTmdbClient: episodeMatchTmdb(), during: func() {
				_, err := app.DB.Exec(tc.during)
				must.NoErr(t, err)
			}}
			router := episodeMatchRouter(t, app, true)

			req := newOpenAPIJSONRequest(http.MethodPut, episodeMatchPath(fixture.Episode2, "/match"), pick)
			serveOpenAPIExchange(t, router, "matchShowEpisode", req, tc.want)
			var matched int
			err := app.DB.QueryRow(`SELECT COUNT(*) FROM show_episodes WHERE tmdb_id = 9003`).Scan(&matched)
			must.NoErr(t, err)
			if matched != 0 {
				t.Fatal("a stale match was written")
			}
		})
	}
}

func TestMatchShowEpisode_UnnamedReplacementUsesLocalTitle(t *testing.T) {
	for _, tc := range []struct {
		title, remote, want string
	}{
		{"Alpha", "", "Alpha"},
		{"TBA", "Episode 3", "Episode 1"},
		{"Beta (2)", "TBD", "Beta (2)"},
	} {
		t.Run(tc.title, func(t *testing.T) {
			app := setupTestApp(t)
			ctx := context.Background()
			fixture := seedPlaybackEpisodeAt(t, app, "/tmp/Show - S01E01E02 - "+tc.title+" + Second.mkv", "mkv")
			client := episodeMatchTmdb()
			client.seasons[[2]int{4242, 0}].Episodes[0].Name = tc.remote
			app.Tmdb = client
			actor := createTestUser(t, app, "Actor", "actor@example.com", true)
			router := authenticatedRouter(t, app, actor.ID)
			_, err := app.DB.Exec("INSERT INTO show_episode_watch_progress(user_id, episode_id, progress_sec) VALUES (?, ?, 123)", actor.ID, fixture.Episode1)
			must.NoErr(t, err)
			must.NoErr(t, app.Queries.MarkShowEpisodeRetry(ctx, fixture.Episode1))

			req := newOpenAPIJSONRequest(http.MethodPut, episodeMatchPath(fixture.Episode1, "/match"), `{"tmdb_id":9003,"tmdb_season_number":0,"tmdb_episode_number":3}`)
			serveOpenAPIExchange(t, router, "matchShowEpisode", req, http.StatusOK)
			episode, err := app.Queries.GetShowEpisode(ctx, fixture.Episode1)
			must.NoErr(t, err)
			must.Eq(t, "replacement name", episode.Name, tc.want)
			must.Eq(t, "TMDB id", episode.TmdbID.Int64, int64(9003))
			must.Eq(t, "local episode", episode.EpisodeNumber, int64(1))
			retries, err := app.Queries.CountShowEpisodeRetry(ctx, fixture.Episode1)
			must.NoErr(t, err)
			must.Eq(t, "retries", retries, int64(0))
			var progress float64
			err = app.DB.QueryRow("SELECT progress_sec FROM show_episode_watch_progress WHERE episode_id = ? AND user_id = ?", fixture.Episode1, actor.ID).Scan(&progress)
			must.NoErr(t, err)
			must.Eq(t, "progress", progress, 123.0)
		})
	}
}
