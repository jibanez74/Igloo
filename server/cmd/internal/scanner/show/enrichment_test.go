package show

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/must"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/scannertest"
	"igloo/cmd/internal/tmdb"
)

// The enrichment total is known before the first request, so the progress
// bar can move; every entity then reports an outcome.
func TestShowEnrichmentTotalPublishedBeforeWork(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Example (2020)/Season 1/S01E01E02.mkv"), "a")
	scannertest.WriteFile(t, filepath.Join(root, "Example (2020)/Season 1/S01E03.mkv"), "b")
	client := &testTMDB{}
	var seen Status
	client.showHook = func(id int) (*tmdb.TVShow, error) {
		seen = s.Status()
		return (&testTMDB{}).GetShowDetails(context.Background(), id)
	}
	s.Tmdb = client
	scanOK(t, s, root)
	if seen.EnrichmentTotal != 5 || seen.EnrichmentProcessed != 0 || seen.Phase != scanner.PhaseEnrichment {
		t.Fatalf("total was not published before the first request: %+v", seen)
	}
	status := s.Status()
	if status.EnrichmentTotal != 5 || status.EnrichmentProcessed != 5 || status.Enriched != 5 || status.EnrichmentUnmatched != 0 || status.Episodes != 3 || status.PendingEnrichment != 0 || status.State != scanner.StateCompleted {
		t.Fatalf("final counters: %+v", status)
	}
}

// Repeated misses must stop costing a TMDB search per scan, and a run whose
// only outstanding work is backed-off enrichment completes without issues.
func TestShowUnmatchedBacksOffAcrossScans(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Unknown (2001)/Season 1/S01E01.mkv"), "a")
	client := &testTMDB{}
	client.searchHook = func(string, int) ([]tmdb.TVShow, error) { return nil, tmdb.ErrNoShowsFound }
	s.Tmdb = client
	clock := scannertest.SettledNow()
	s.Now = func() time.Time { return clock }

	scanOK(t, s, root)
	first := s.Status()
	if first.State != scanner.StateCompletedWithIssues || first.EnrichmentUnmatched != 1 || first.EnrichmentTotal != 1 || first.EnrichmentProcessed != 1 || first.PendingEnrichment != 3 || client.searchCalls != 1 || client.showCalls != 0 {
		t.Fatalf("first miss: %+v searches=%d", first, client.searchCalls)
	}
	var attempts, lastAttempt sql.NullInt64
	err := s.DB.QueryRow("SELECT attempts, last_attempt_at FROM show_tmdb_retries").Scan(&attempts, &lastAttempt)
	if err != nil || attempts.Int64 != 1 || lastAttempt.Int64 != clock.Unix() {
		t.Fatalf("miss bookkeeping: attempts=%v last=%v err=%v", attempts, lastAttempt, err)
	}

	scanOK(t, s, root)
	second := s.Status()
	if second.State != scanner.StateCompletedWithIssues || second.EnrichmentUnmatched != 1 || client.searchCalls != 2 {
		t.Fatalf("second scan skipped the free retry: %+v", second)
	}

	scanOK(t, s, root)
	third := s.Status()
	if third.State != scanner.StateCompleted || third.EnrichmentTotal != 0 || third.PendingEnrichment != 3 || third.IssueCount != 0 || client.searchCalls != 2 {
		t.Fatalf("third scan did not back off: %+v searches=%d", third, client.searchCalls)
	}

	clock = clock.Add(25 * time.Hour)
	scanOK(t, s, root)
	fourth := s.Status()
	if fourth.EnrichmentTotal != 1 || client.searchCalls != 3 {
		t.Fatalf("backoff never expired: %+v", fourth)
	}
}

// Provider failures stop dispatch for the run: an authentication failure at
// once, transient failures after three in a row. A definitive no-match is
// not a provider failure.
func TestShowEnrichmentCircuitBreaker(t *testing.T) {
	// Five shows carry three entities each; a show that cannot be resolved
	// drops its season and episode from the total.
	for _, tc := range []struct {
		name                               string
		err                                error
		searches, failed, unmatched, total int
		stopped                            bool
	}{
		{"authentication", &tmdb.StatusError{StatusCode: http.StatusUnauthorized}, 1, 1, 0, 13, true},
		{"transient", &tmdb.StatusError{StatusCode: http.StatusServiceUnavailable}, 3, 3, 0, 9, true},
		{"timeout", context.DeadlineExceeded, 3, 3, 0, 9, true},
		{"no match", tmdb.ErrNoShowsFound, 5, 0, 5, 5, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, root := setupScanner(t)
			for _, show := range []string{"A", "B", "C", "D", "E"} {
				scannertest.WriteFile(t, filepath.Join(root, show+"/Season 1/S01E01.mkv"), show)
			}
			client := &testTMDB{}
			client.searchHook = func(string, int) ([]tmdb.TVShow, error) { return nil, tc.err }
			s.Tmdb = client
			scanOK(t, s, root)
			status := s.Status()
			stopped := false
			for _, issue := range status.Issues {
				if issue.Filename == "" && issue.Reason == reasonStopped {
					stopped = true
				}
			}
			if client.searchCalls != tc.searches || status.EnrichmentFailed != tc.failed || status.EnrichmentUnmatched != tc.unmatched || stopped != tc.stopped || status.Imported != 5 || status.EnrichmentTotal != tc.total {
				t.Fatalf("searches=%d status=%+v stopped=%v", client.searchCalls, status, stopped)
			}
			if tc.stopped && status.EnrichmentProcessed >= status.EnrichmentTotal {
				t.Fatal("a stopped run must leave work unprocessed")
			}
		})
	}
}

// A definitive no-match between transient failures is a healthy provider
// answer: it resets the consecutive count, so alternating outcomes never trip
// the breaker.
func TestShowEnrichmentBreakerResetsOnNoMatch(t *testing.T) {
	s, _, root := setupScanner(t)
	for _, show := range []string{"A", "B", "C", "D", "E"} {
		scannertest.WriteFile(t, filepath.Join(root, show+"/Season 1/S01E01.mkv"), show)
	}
	client := &testTMDB{}
	client.searchHook = func(string, int) ([]tmdb.TVShow, error) {
		if client.searchCalls%2 == 1 {
			return nil, &tmdb.StatusError{StatusCode: http.StatusServiceUnavailable}
		}
		return nil, tmdb.ErrNoShowsFound
	}
	s.Tmdb = client
	scanOK(t, s, root)
	status := s.Status()
	if client.searchCalls != 5 || status.EnrichmentFailed != 3 || status.EnrichmentUnmatched != 2 || status.EnrichmentProcessed != 5 {
		t.Fatalf("alternating outcomes tripped the breaker: searches=%d %+v", client.searchCalls, status)
	}
}

// A failed season response fails the season and every pending episode that
// depended on it, once, with one issue naming the season.
func TestShowSeasonFailureCountsDependents(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Example (2020)/Season 1/S01E01E02.mkv"), "a")
	client := &testTMDB{}
	client.seasonHook = func(int, int) (*tmdb.TVSeason, error) { return nil, errors.New("season unavailable") }
	s.Tmdb = client
	scanOK(t, s, root)
	status := s.Status()
	if status.Enriched != 1 || status.EnrichmentFailed != 3 || status.EnrichmentProcessed != 4 || status.EnrichmentTotal != 4 || status.IssueCount != 1 || status.PendingEnrichment != 3 {
		t.Fatalf("%+v", status)
	}
}

// A season payload that cannot be trusted fails the season and every pending
// episode that depended on it, and leaves the season unidentified.
func TestShowSeasonResponseValidation(t *testing.T) {
	episodes := func(season int, firstID int) []tmdb.TVEpisode {
		return []tmdb.TVEpisode{{ID: firstID, SeasonNumber: season, EpisodeNumber: 1, Name: "First"}, {ID: 1002, SeasonNumber: season, EpisodeNumber: 2, Name: "Second"}}
	}
	for _, tc := range []struct {
		name   string
		remote func(season int) *tmdb.TVSeason
	}{
		{"missing season identity", func(season int) *tmdb.TVSeason {
			return &tmdb.TVSeason{SeasonNumber: season, Episodes: episodes(season, 1001)}
		}},
		{"season number mismatch", func(season int) *tmdb.TVSeason {
			return &tmdb.TVSeason{ID: 101, SeasonNumber: season + 1, Episodes: episodes(season+1, 1001)}
		}},
		{"episode without identity", func(season int) *tmdb.TVSeason {
			return &tmdb.TVSeason{ID: 101, SeasonNumber: season, Episodes: episodes(season, 0)}
		}},
		{"episode from another season", func(season int) *tmdb.TVSeason {
			return &tmdb.TVSeason{ID: 101, SeasonNumber: season, Episodes: episodes(season+1, 1001)}
		}},
		{"duplicate episode number", func(season int) *tmdb.TVSeason {
			duplicate := episodes(season, 1001)
			duplicate[1].EpisodeNumber = 1
			return &tmdb.TVSeason{ID: 101, SeasonNumber: season, Episodes: duplicate}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, root := setupScanner(t)
			scannertest.WriteFile(t, filepath.Join(root, "Example (2020)/Season 1/S01E01E02.mkv"), "a")
			client := &testTMDB{}
			client.seasonHook = func(_, season int) (*tmdb.TVSeason, error) { return tc.remote(season), nil }
			s.Tmdb = client
			scanOK(t, s, root)
			status := s.Status()
			if status.Enriched != 1 || status.EnrichmentFailed != 3 || status.EnrichmentProcessed != 4 || status.IssueCount != 1 || status.PendingEnrichment != 3 {
				t.Fatalf("%+v", status)
			}
			if scannertest.CountRows(t, s.DB, "SELECT count(*) FROM show_seasons WHERE tmdb_id IS NOT NULL") != 0 {
				t.Fatal("rejected season payload was applied")
			}
		})
	}
}

// Once a season is identified, a later payload naming a different season id
// must not be applied to it or to its newly pending episodes.
func TestShowChangedSeasonIdentityFailsPendingEpisodes(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Example (2020)/Season 1/S01E01.mkv"), "a")
	client := &testTMDB{}
	s.Tmdb = client
	scanOK(t, s, root)
	if s.Status().Enriched != 3 {
		t.Fatalf("initial enrichment: %+v", s.Status())
	}
	scannertest.WriteFile(t, filepath.Join(root, "Example (2020)/Season 1/S01E02.mkv"), "b")
	client.seasonHook = func(_, season int) (*tmdb.TVSeason, error) {
		remote, _ := (&testTMDB{}).GetSeasonDetails(context.Background(), 0, season)
		remote.ID = 999
		return remote, nil
	}
	scanOK(t, s, root)
	status := s.Status()
	if status.EnrichmentTotal != 1 || status.EnrichmentFailed != 1 || status.Enriched != 0 {
		t.Fatalf("changed season identity: %+v", status)
	}
	if scannertest.CountRows(t, s.DB, "SELECT count(*) FROM show_seasons WHERE tmdb_id = 101") != 1 || scannertest.CountRows(t, s.DB, "SELECT count(*) FROM show_episodes WHERE episode_number = 2 AND tmdb_id IS NOT NULL") != 0 {
		t.Fatal("changed season payload was applied")
	}
}

// An episode whose stored identity no longer matches the season payload stays
// pending instead of being overwritten.
func TestShowChangedEpisodeIdentityStaysPending(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Example (2020)/Season 1/S01E01.mkv"), "a")
	client := &testTMDB{}
	s.Tmdb = client
	scanOK(t, s, root)
	_, err := s.DB.Exec("INSERT INTO show_episode_tmdb_retries(episode_id) SELECT id FROM show_episodes WHERE episode_number = 1")
	must.NoErr(t, err)
	client.seasonHook = func(_, season int) (*tmdb.TVSeason, error) {
		remote, _ := (&testTMDB{}).GetSeasonDetails(context.Background(), 0, season)
		remote.Episodes[0].ID = 5001
		return remote, nil
	}
	scanOK(t, s, root)
	status := s.Status()
	log := s.Logger.(*scannertest.Logger)
	if status.EnrichmentFailed != 1 || !log.WarnMentions("show episode enrichment pending", "TMDB episode identity changed") {
		t.Fatalf("changed episode identity: %+v warnings=%+v", status, log.WarnEntries)
	}
	if scannertest.CountRows(t, s.DB, "SELECT count(*) FROM show_episodes WHERE episode_number = 1 AND tmdb_id = 1001") != 1 || scannertest.CountRows(t, s.DB, "SELECT count(*) FROM show_episode_tmdb_retries") != 1 {
		t.Fatal("changed episode payload was applied or the retry was cleared")
	}
}

// commitMetadata re-reads the season and episode it is about to describe: a
// row that changed while the network request was in flight is left alone.
func TestCommitMetadataRejectsStaleSeasonAndEpisode(t *testing.T) {
	for _, tc := range []struct {
		name, mutation, untouched string
		failed, enriched, total   int
	}{
		{"season", "UPDATE show_seasons SET tmdb_id = 555", "SELECT count(*) FROM show_seasons WHERE tmdb_id = 555 AND name <> 'Enriched season'", 1, 1, 2},
		{"episode", "UPDATE show_episodes SET episode_number = 9 WHERE episode_number = 2", "SELECT count(*) FROM show_episodes WHERE episode_number = 9 AND tmdb_id IS NULL", 1, 3, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, root := setupScanner(t)
			scannertest.WriteFile(t, filepath.Join(root, "Example (2020)/Season 1/S01E01E02.mkv"), "a")
			client := &testTMDB{}
			client.seasonHook = func(_, season int) (*tmdb.TVSeason, error) {
				_, err := s.DB.Exec(tc.mutation)
				if err != nil {
					return nil, err
				}
				return (&testTMDB{}).GetSeasonDetails(context.Background(), 0, season)
			}
			s.Tmdb = client
			scanOK(t, s, root)
			status := s.Status()
			if status.EnrichmentFailed != tc.failed || status.Enriched != tc.enriched || status.EnrichmentTotal != tc.total {
				t.Fatalf("stale %s: %+v", tc.name, status)
			}
			if scannertest.CountRows(t, s.DB, tc.untouched) != 1 {
				t.Fatalf("stale %s row was overwritten", tc.name)
			}
		})
	}
}

// A details payload that does not describe the id that was asked for, or has
// no name, is not an identity the catalog can trust.
func TestLookupShowRejectsInvalidIdentity(t *testing.T) {
	for _, tc := range []struct {
		name string
		show *tmdb.TVShow
	}{
		{"different id", &tmdb.TVShow{ID: 999, Name: "Other"}},
		{"blank name", &tmdb.TVShow{ID: 10, Name: "   "}},
		{"no payload", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, root := setupScanner(t)
			scannertest.WriteFile(t, filepath.Join(root, "Example (2020)/Season 1/S01E01E02.mkv"), "a")
			client := &testTMDB{}
			client.showHook = func(int) (*tmdb.TVShow, error) { return tc.show, nil }
			s.Tmdb = client
			scanOK(t, s, root)
			status := s.Status()
			if status.EnrichmentFailed != 1 || status.EnrichmentTotal != 1 || status.Enriched != 0 || client.seasonCalls != 0 {
				t.Fatalf("invalid identity: %+v seasonCalls=%d", status, client.seasonCalls)
			}
			if scannertest.CountRows(t, s.DB, "SELECT count(*) FROM shows WHERE tmdb_id IS NOT NULL") != 0 {
				t.Fatal("invalid identity was applied")
			}
		})
	}
}

// A title with two interpretations searches both; a provider error on one is
// only reported when the other finds nothing either.
func TestLookupShowFallsBackAcrossInterpretations(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		second                      []tmdb.TVShow
		secondErr                   error
		failed, enriched, showCalls int
	}{
		{"error then no match", nil, tmdb.ErrNoShowsFound, 1, 0, 0},
		{"error then match", []tmdb.TVShow{{ID: 10, Name: "Space: 1999", FirstAirDate: "1975-09-04"}}, nil, 0, 3, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, root := setupScanner(t)
			scannertest.WriteFile(t, filepath.Join(root, "Space 1999/Season 1/S01E01.mkv"), "a")
			client := &testTMDB{}
			client.searchHook = func(string, int) ([]tmdb.TVShow, error) {
				if client.searchCalls == 1 {
					return nil, &tmdb.StatusError{StatusCode: http.StatusServiceUnavailable}
				}
				return tc.second, tc.secondErr
			}
			s.Tmdb = client
			scanOK(t, s, root)
			status := s.Status()
			log := s.Logger.(*scannertest.Logger)
			if client.searchCalls != 2 || client.showCalls != tc.showCalls || status.EnrichmentFailed != tc.failed || status.Enriched != tc.enriched {
				t.Fatalf("searches=%d shows=%d status=%+v", client.searchCalls, client.showCalls, status)
			}
			if !log.WarnMentions("TMDB show search failed", "Space 1999") {
				t.Fatalf("search failure not logged: %+v", log.WarnEntries)
			}
		})
	}
}

// A miss that cannot be recorded is an enrichment failure, not an unmatched
// show: without the retry bookkeeping the backoff would never apply.
func TestShowUnmatchedSaveFailureCountsAsFailure(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Unknown (2001)/Season 1/S01E01.mkv"), "a")
	client := &testTMDB{}
	client.searchHook = func(string, int) ([]tmdb.TVShow, error) { return nil, tmdb.ErrNoShowsFound }
	s.Tmdb = client
	for _, trigger := range []string{
		"CREATE TRIGGER fail_miss_insert BEFORE INSERT ON show_tmdb_retries WHEN NEW.attempts > 0 BEGIN SELECT RAISE(ABORT,'forced'); END",
		"CREATE TRIGGER fail_miss_update BEFORE UPDATE ON show_tmdb_retries BEGIN SELECT RAISE(ABORT,'forced'); END",
	} {
		_, err := s.DB.Exec(trigger)
		must.NoErr(t, err)
	}
	scanOK(t, s, root)
	status := s.Status()
	if status.EnrichmentFailed != 1 || status.EnrichmentUnmatched != 0 || status.EnrichmentTotal != 1 || status.IssueCount != 1 {
		t.Fatalf("unsaved miss: %+v", status)
	}
	if scannertest.CountRows(t, s.DB, "SELECT count(*) FROM show_tmdb_retries WHERE attempts > 0") != 0 {
		t.Fatal("miss was recorded despite the failure")
	}
}

func TestShowRankingAmbiguousYearAndDeterministicTies(t *testing.T) {
	s, _, _ := setupScanner(t)
	client := &testTMDB{}
	client.searchHook = func(title string, year int) ([]tmdb.TVShow, error) {
		return []tmdb.TVShow{{ID: 30, Name: "Space Adventures", FirstAirDate: "1999-01-01"}, {ID: 20, Name: "Space 1999", FirstAirDate: "1975-01-01"}, {ID: 10, Name: "Space 1999", FirstAirDate: "1975-01-01"}}, nil
	}
	s.Tmdb = client
	result, err := s.lookupShow(context.Background(), &scanner.ProviderBreaker{Classify: tmdb.ProviderFailure}, database.Show{DirectoryPath: "/tv/Space 1999"})
	if err != nil || result.ID != 10 || client.searchCalls != 2 {
		t.Fatal("ambiguous ranking", result, err, client.searchCalls)
	}
	deadline, ok := client.searchCtx.Deadline()
	if !ok || time.Until(deadline) > scanner.TmdbLookupTimeout {
		t.Fatal("lookup ran without the shared timeout budget")
	}
}

// showOnTMDB serves a show that lists exactly the given seasons; any other
// season answers 404, as TMDB does.
func showOnTMDB(seasons ...*tmdb.TVSeason) *testTMDB {
	client := &testTMDB{}
	client.showHook = func(id int) (*tmdb.TVShow, error) {
		show := &tmdb.TVShow{ID: id, Name: "Enriched show", Seasons: []tmdb.TVSeasonSummary{}}
		for _, season := range seasons {
			show.Seasons = append(show.Seasons, tmdb.TVSeasonSummary{SeasonNumber: season.SeasonNumber})
		}
		return show, nil
	}
	client.seasonHook = func(_, number int) (*tmdb.TVSeason, error) {
		for _, season := range seasons {
			if season.SeasonNumber == number {
				listed := *season
				return &listed, nil
			}
		}
		return nil, &tmdb.StatusError{StatusCode: http.StatusNotFound}
	}
	return client
}

// storedMatch reads a local episode by its own season and number: its name
// and the TMDB coordinates it took its metadata from.
func storedMatch(t *testing.T, db *sql.DB, season, number int) string {
	t.Helper()
	var name string
	var tmdbSeason, tmdbEpisode sql.NullInt64
	err := db.QueryRow("SELECT e.name, e.tmdb_season_number, e.tmdb_episode_number FROM show_episodes e JOIN show_seasons s ON s.id = e.season_id WHERE s.season_number = ? AND e.episode_number = ?", season, number).Scan(&name, &tmdbSeason, &tmdbEpisode)
	must.NoErr(t, err)
	if !tmdbSeason.Valid {
		return name + " @ unmatched"
	}
	return fmt.Sprintf("%s @ S%02dE%02d", name, tmdbSeason.Int64, tmdbEpisode.Int64)
}

func assertStoredMatches(t *testing.T, db *sql.DB, want map[[2]int]string) {
	t.Helper()
	for at, match := range want {
		got := storedMatch(t, db, at[0], at[1])
		if got != match {
			t.Errorf("local S%02dE%02d = %q, want %q", at[0], at[1], got, match)
		}
	}
}

func hasIssue(status Status, filename, reason string) bool {
	return slices.ContainsFunc(status.Issues, func(issue scanner.Issue) bool {
		return issue.Filename == filename && issue.Reason == reason
	})
}

// Issue #257: the files number a season TMDB does not have. The episodes keep
// their local numbers and take the metadata of the TMDB episodes their titles
// name; the season is a miss that backs off, not a failure on every scan.
func TestShowEpisodesMatchByTitleWhenTMDBDoesNotListTheSeason(t *testing.T) {
	s, _, root := setupScanner(t)
	show := filepath.Join(root, "Superman (1996)")
	scannertest.WriteFile(t, filepath.Join(show, "Season 3/Superman (1996) - S03E01 - Unity.mkv"), "a")
	scannertest.WriteFile(t, filepath.Join(show, "Season 4/Superman (1996) - S04E01 - The Demon Reborn.mkv"), "b")
	scannertest.WriteFile(t, filepath.Join(show, "Season 4/Superman (1996) - S04E02 - Legacy (1).mkv"), "c")
	scannertest.WriteFile(t, filepath.Join(show, "Season 4/Superman (1996) - S04E03 - Legacy (2).mkv"), "d")
	client := showOnTMDB(remoteSeason(1, "The Last Son of Krypton"), remoteSeason(3, "Unity", "The Demon Reborn", "Legacy (1)", "Legacy (2)"))
	s.Tmdb = client
	clock := scannertest.SettledNow()
	s.Now = func() time.Time { return clock }

	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{
		{3, 1}: "Unity @ S03E01",
		{4, 1}: "The Demon Reborn @ S03E02",
		{4, 2}: "Legacy (1) @ S03E03",
		{4, 3}: "Legacy (2) @ S03E04",
	})
	first := s.Status()
	if first.EnrichmentTotal != 7 || first.EnrichmentProcessed != 7 || first.Enriched != 6 || first.EnrichmentUnmatched != 1 || first.EnrichmentFailed != 0 || first.PendingEnrichment != 1 || first.IssueCount != 1 || !hasIssue(first, "Superman S04", reasonSeasonUnlisted) {
		t.Fatalf("first scan: %+v", first)
	}
	if !slices.Equal(client.seasonsAsked, []int{3, 4, 1}) {
		t.Fatalf("seasons asked = %v", client.seasonsAsked)
	}
	var name string
	var tmdbID, attempts sql.NullInt64
	err := s.DB.QueryRow("SELECT s.name, s.tmdb_id, r.attempts FROM show_seasons s JOIN show_season_tmdb_retries r ON r.season_id = s.id WHERE s.season_number = 4").Scan(&name, &tmdbID, &attempts)
	if err != nil || name != "Season 4" || tmdbID.Valid || attempts.Int64 != 1 {
		t.Fatalf("unlisted season: name=%q tmdb=%v attempts=%v err=%v", name, tmdbID, attempts, err)
	}

	// The first miss is retried once, then the season backs off.
	scanOK(t, s, root)
	second := s.Status()
	if second.EnrichmentTotal != 1 || second.EnrichmentUnmatched != 1 || !slices.Equal(client.seasonsAsked, []int{3, 4, 1, 4}) {
		t.Fatalf("second scan: %+v asked=%v", second, client.seasonsAsked)
	}
	scanOK(t, s, root)
	third := s.Status()
	if third.State != scanner.StateCompleted || third.EnrichmentTotal != 0 || third.IssueCount != 0 || client.seasonCalls != 4 {
		t.Fatalf("third scan did not back off: %+v calls=%d", third, client.seasonCalls)
	}
	clock = clock.Add(25 * time.Hour)
	scanOK(t, s, root)
	if client.seasonCalls != 5 {
		t.Fatalf("the season backoff never expired: calls=%d", client.seasonCalls)
	}
}

// A new episode in a season still inside its backoff is matched without
// asking for that season again.
func TestShowBackedOffSeasonIsNotAskedForItsEpisodes(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 3/Show - S03E01 - Unity.mkv"), "a")
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 4/Show - S04E01 - Legacy.mkv"), "b")
	scanOK(t, s, root)
	_, err := s.DB.Exec("UPDATE show_season_tmdb_retries SET attempts = 3, last_attempt_at = ? WHERE season_id = (SELECT id FROM show_seasons WHERE season_number = 4)", scannertest.SettledNow().Unix())
	must.NoErr(t, err)
	client := showOnTMDB(remoteSeason(3, "Unity", "Legacy"))
	s.Tmdb = client
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{4, 1}: "Legacy @ S03E02"})
	status := s.Status()
	if !slices.Equal(client.seasonsAsked, []int{3}) || status.EnrichmentTotal != 4 || status.Enriched != 4 || status.State != scanner.StateCompleted {
		t.Fatalf("asked=%v status=%+v", client.seasonsAsked, status)
	}
}

// TMDB lists whole a two-parter the files split, so every later local number
// is one ahead. Both parts take the whole episode and keep their part marker;
// the rest follow their titles.
func TestShowShiftedSeasonMatchesByTitle(t *testing.T) {
	s, _, root := setupScanner(t)
	season := filepath.Join(root, "Friends (1994)/Season 6")
	scannertest.WriteFile(t, filepath.Join(season, "Friends (1994) - S06E01 - The One That Could Have Been (1) Bluray-1080p.mkv"), "a")
	scannertest.WriteFile(t, filepath.Join(season, "Friends (1994) - S06E02 - The One That Could Have Been (2) Bluray-1080p.mkv"), "b")
	scannertest.WriteFile(t, filepath.Join(season, "Friends (1994) - S06E03 - The One with Unagi Bluray-1080p.mkv"), "c")
	client := showOnTMDB(remoteSeason(6, "The One That Could Have Been", "The One with Unagi"))
	s.Tmdb = client
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{
		{6, 1}: "The One That Could Have Been (1) @ S06E01",
		{6, 2}: "The One That Could Have Been (2) @ S06E01",
		{6, 3}: "The One with Unagi @ S06E02",
	})
	status := s.Status()
	if status.State != scanner.StateCompleted || status.Enriched != 5 || status.PendingEnrichment != 0 || client.seasonCalls != 1 {
		t.Fatalf("status=%+v seasonCalls=%d", status, client.seasonCalls)
	}
}

// A library whose titles name the episodes under their own numbers, or that
// carries no titles, asks for its own seasons only.
func TestShowAgreeingLibraryAsksForNoOtherSeason(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E01 - The Pilot WEBDL-1080p.mkv"), "a")
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/S01E02.mkv"), "b")
	client := showOnTMDB(remoteSeason(0, "Special"), remoteSeason(1, "Pilot", "Second"), remoteSeason(2, "Third"))
	s.Tmdb = client
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Pilot @ S01E01", {1, 2}: "Second @ S01E02"})
	if !slices.Equal(client.seasonsAsked, []int{1}) || client.showCalls != 1 {
		t.Fatalf("seasons asked = %v, show calls = %d", client.seasonsAsked, client.showCalls)
	}
}

// A title that names nothing on TMDB falls back to the number, after the
// whole show has been checked for it.
func TestShowTitleThatDiffersFallsBackToTheNumber(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "The Pacific (2010)/Season 1/The Pacific (2010) - S01E01 - Part One Bluray-1080p.mkv"), "a")
	client := showOnTMDB(remoteSeason(0, "Making Of"), remoteSeason(1, "Guadalcanal/Leckie"))
	s.Tmdb = client
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Guadalcanal/Leckie @ S01E01"})
	status := s.Status()
	if !slices.Equal(client.seasonsAsked, []int{1, 0}) || status.State != scanner.StateCompleted {
		t.Fatalf("asked=%v status=%+v", client.seasonsAsked, status)
	}
}

// An episode whose number belongs to the episode a neighbour's title names
// stays unmatched instead of taking wrong metadata. Its misses back off, and a
// re-processed file under the same name keeps the backoff: nothing new
// identifies it. A renamed file is asked for again at once (see below).
func TestShowEpisodeNothingIdentifiesBacksOff(t *testing.T) {
	s, _, root := setupScanner(t)
	season := filepath.Join(root, "Bluey (2018)/Season 3")
	sign := filepath.Join(season, "Bluey (2018) - S03E02 - The Sign WEBDL-1080p.mkv")
	scannertest.WriteFile(t, sign, "a")
	scannertest.WriteFile(t, filepath.Join(season, "Bluey (2018) - S03E03 - Surprise! WEBDL-1080p.mkv"), "b")
	client := showOnTMDB(remoteSeason(3, "Tina", "Surprise!"))
	s.Tmdb = client
	clock := scannertest.SettledNow()
	s.Now = func() time.Time { return clock }
	attempts := func() int {
		return scannertest.CountRows(t, s.DB, "SELECT attempts FROM show_episode_tmdb_retries")
	}

	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{3, 2}: "The Sign @ unmatched", {3, 3}: "Surprise! @ S03E02"})
	first := s.Status()
	if first.EnrichmentTotal != 4 || first.Enriched != 3 || first.EnrichmentUnmatched != 1 || first.EnrichmentFailed != 0 || !hasIssue(first, "Bluey S03E02", reasonEpisodeUnmatched) || attempts() != 1 {
		t.Fatalf("first scan: %+v attempts=%d", first, attempts())
	}
	scanOK(t, s, root)
	if attempts() != 2 || client.seasonCalls != 2 {
		t.Fatalf("the first miss was not retried: attempts=%d calls=%d", attempts(), client.seasonCalls)
	}
	scanOK(t, s, root)
	third := s.Status()
	if third.State != scanner.StateCompleted || third.EnrichmentTotal != 0 || client.seasonCalls != 2 {
		t.Fatalf("third scan did not back off: %+v calls=%d", third, client.seasonCalls)
	}

	scannertest.WriteFile(t, sign, "replaced")
	scanOK(t, s, root)
	reprocessed := s.Status()
	if reprocessed.Updated != 1 || reprocessed.EnrichmentTotal != 0 || attempts() != 2 || client.seasonCalls != 2 {
		t.Fatalf("a re-processed file cleared its backoff: %+v attempts=%d calls=%d", reprocessed, attempts(), client.seasonCalls)
	}
}

// A renamed file whose new title TMDB still does not have renames its
// unmatched episode and is asked for again at once; one whose new title TMDB
// has is matched. The file is a symlink, so nothing but its name changes: the
// row is kept and the file is not probed again.
func TestShowRenamedFileIsNamedAndMatchedByItsNewTitle(t *testing.T) {
	s, p, root := setupScanner(t)
	season := filepath.Join(root, "Bluey (2018)/Season 3")
	media := filepath.Join(t.TempDir(), "media.mkv")
	scannertest.WriteFile(t, media, "a")
	err := os.MkdirAll(season, 0o755)
	must.NoErr(t, err)
	first := filepath.Join(season, "Bluey (2018) - S03E02 - The Sign WEBDL-1080p.mkv")
	err = os.Symlink(media, first)
	must.NoErr(t, err)
	scannertest.WriteFile(t, filepath.Join(season, "Bluey (2018) - S03E03 - Surprise! WEBDL-1080p.mkv"), "b")
	client := showOnTMDB(remoteSeason(3, "Tina", "Surprise!"))
	s.Tmdb = client
	clock := scannertest.SettledNow()
	s.Now = func() time.Time { return clock }
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{3, 2}: "The Sign @ unmatched"})
	fileID := scannertest.CountRows(t, s.DB, "SELECT id FROM show_files WHERE file_name LIKE '%The Sign%'")
	backOff := func() {
		_, err := s.DB.Exec("UPDATE show_episode_tmdb_retries SET attempts = 3, last_attempt_at = ?", clock.Unix())
		must.NoErr(t, err)
	}

	backOff()
	second := filepath.Join(season, "Bluey (2018) - S03E02 - The Signal WEBDL-1080p.mkv")
	err = os.Rename(first, second)
	must.NoErr(t, err)
	calls := client.seasonCalls
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{3, 2}: "The Signal @ unmatched"})
	if client.seasonCalls != calls+1 || scannertest.CountRows(t, s.DB, "SELECT attempts FROM show_episode_tmdb_retries") != 1 {
		t.Fatalf("the renamed file kept its backoff: calls=%d", client.seasonCalls-calls)
	}

	// A placeholder is not a title: it does not rename the episode.
	third := filepath.Join(season, "Bluey (2018) - S03E02 - TBA WEBDL-1080p.mkv")
	err = os.Rename(second, third)
	must.NoErr(t, err)
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{3, 2}: "The Signal @ unmatched"})

	backOff()
	err = os.Rename(third, filepath.Join(season, "Bluey (2018) - S03E02 - Tina WEBDL-1080p.mkv"))
	must.NoErr(t, err)
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{3, 2}: "Tina @ S03E01"})
	kept := scannertest.CountRows(t, s.DB, "SELECT id FROM show_files WHERE file_name LIKE '%Tina%'") == fileID
	if !kept || p.Calls() != 2 || scannertest.CountRows(t, s.DB, "SELECT count(*) FROM show_episode_tmdb_retries") != 0 || scannertest.CountRows(t, s.DB, "SELECT count(*) FROM show_files") != 2 {
		t.Fatalf("the renamed file was not matched in place: kept=%v probes=%d", kept, p.Calls())
	}
}

// When the other seasons cannot be loaded, an episode that needs them fails
// for this scan without a miss, and is matched once they answer.
func TestShowEpisodeWaitsWhenTheOtherSeasonsFail(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 4/Show - S04E01 - Lost.mkv"), "a")
	client := showOnTMDB(remoteSeason(1, "Pilot"), remoteSeason(2, "Lost"))
	listed := client.seasonHook
	unavailable := true
	client.seasonHook = func(id, number int) (*tmdb.TVSeason, error) {
		if number == 2 && unavailable {
			return nil, &tmdb.StatusError{StatusCode: http.StatusServiceUnavailable}
		}
		return listed(id, number)
	}
	s.Tmdb = client
	scanOK(t, s, root)
	status := s.Status()
	if status.EnrichmentTotal != 3 || status.Enriched != 1 || status.EnrichmentUnmatched != 1 || status.EnrichmentFailed != 1 || !hasIssue(status, "Show", reasonEnrichment) {
		t.Fatalf("failed load: %+v", status)
	}
	if scannertest.CountRows(t, s.DB, "SELECT attempts FROM show_episode_tmdb_retries") != 0 {
		t.Fatal("a provider failure was recorded as a miss")
	}
	unavailable = false
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{4, 1}: "Lost @ S02E01"})
}

// While the show's other seasons cannot be loaded, an untitled neighbour does
// not take by number the episode a waiting title carries, and the title
// claims it once the seasons answer.
func TestShowNumberWaitsWhileATitleCannotBePlaced(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 3/Show - S03E01 - Surprise!.mkv"), "a")
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 3/Show - S03E02.mkv"), "b")
	client := showOnTMDB(remoteSeason(1, "Pilot"), remoteSeason(3, "Tina", "Surprise!", "Third"))
	listed := client.seasonHook
	unavailable := true
	client.seasonHook = func(id, number int) (*tmdb.TVSeason, error) {
		if number == 1 && unavailable {
			return nil, &tmdb.StatusError{StatusCode: http.StatusServiceUnavailable}
		}
		return listed(id, number)
	}
	s.Tmdb = client
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{3, 1}: "Surprise! @ unmatched", {3, 2}: "Episode 2 @ unmatched"})
	status := s.Status()
	if status.EnrichmentTotal != 4 || status.Enriched != 2 || status.EnrichmentFailed != 1 || status.EnrichmentUnmatched != 1 || !hasIssue(status, "Show", reasonEnrichment) || !hasIssue(status, "Show S03E02", reasonEpisodeUnmatched) {
		t.Fatalf("failed load: %+v", status)
	}
	unavailable = false
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{3, 1}: "Surprise! @ S03E02", {3, 2}: "Episode 2 @ unmatched"})
}

// A season that fails is asked for once. Its titled episode still holds the
// episode it names against a number, and an episode that needs the whole show
// waits; an episode its own title confirms is matched.
func TestShowFailedSeasonTitlesStillHoldTheirEpisodes(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E01.mkv"), "a")
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E02 - Second.mkv"), "b")
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E03 - Elsewhere.mkv"), "c")
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 2/Show - S02E01 - Pilot.mkv"), "d")
	client := showOnTMDB(remoteSeason(1, "Pilot", "Second", "Third"), remoteSeason(2, "Opening"))
	listed := client.seasonHook
	unavailable := true
	client.seasonHook = func(id, number int) (*tmdb.TVSeason, error) {
		if number == 2 && unavailable {
			return nil, &tmdb.StatusError{StatusCode: http.StatusServiceUnavailable}
		}
		return listed(id, number)
	}
	s.Tmdb = client
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Episode 1 @ unmatched", {1, 2}: "Second @ S01E02", {1, 3}: "Elsewhere @ unmatched", {2, 1}: "Pilot @ unmatched"})
	status := s.Status()
	// Show, season 1 and S01E02 are enriched; season 2 with its episode and
	// S01E03 fail; S01E01 would take "Pilot" by number and is unmatched.
	if !slices.Equal(client.seasonsAsked, []int{1, 2}) || status.EnrichmentTotal != 7 || status.Enriched != 3 || status.EnrichmentFailed != 3 || status.EnrichmentUnmatched != 1 {
		t.Fatalf("asked=%v status=%+v", client.seasonsAsked, status)
	}
	unavailable = false
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Episode 1 @ unmatched", {1, 3}: "Third @ S01E03", {2, 1}: "Pilot @ S01E01"})
}

// A watcher run that sees only a new untitled file does not give it, by
// number, the episode that the title of an unmatched episode outside the run
// carries.
func TestShowScopedRunLeavesAnotherEpisodesTitleAlone(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E01 - Surprise!.mkv"), "a")
	scanOK(t, s, root)
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E02.mkv"), "b")
	s.Tmdb = showOnTMDB(remoteSeason(1, "Tina", "Surprise!"))
	s.scanChanges(root, scanner.Changes{Paths: []string{"Show/Season 1/Show - S01E02.mkv"}})
	assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Surprise! @ unmatched", {1, 2}: "Episode 2 @ unmatched"})
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Surprise! @ S01E02", {1, 2}: "Episode 2 @ unmatched"})
}

// Seasons TMDB lists but whose data is invalid are left out of the whole-show
// load instead of failing the show's episodes on every scan, and however many
// there are they do not stop the run: the provider answered.
func TestShowInvalidSeasonsAreLeftOutOfTheWholeShow(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E01 - Gamma.mkv"), "a")
	client := showOnTMDB(remoteSeason(1, "Alpha"), remoteSeason(2), remoteSeason(3), remoteSeason(4), remoteSeason(5, "Gamma"))
	listed := client.seasonHook
	client.seasonHook = func(id, number int) (*tmdb.TVSeason, error) {
		if number >= 2 && number <= 4 {
			return nil, tmdb.ErrInvalidSeason
		}
		return listed(id, number)
	}
	s.Tmdb = client
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Gamma @ S05E01"})
	status := s.Status()
	if status.State != scanner.StateCompleted || status.EnrichmentFailed != 0 {
		t.Fatalf("status = %+v", status)
	}
}

// One of the show's own seasons with invalid data fails by itself: an episode
// of another season that needs the whole show is still matched.
func TestShowOwnInvalidSeasonDoesNotHoldBackTheOthers(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E01 - Alpha.mkv"), "a")
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 2/Show - S02E01 - Gamma.mkv"), "b")
	client := showOnTMDB(remoteSeason(1, "Alpha"), remoteSeason(2, "Beta"), remoteSeason(3, "Gamma"))
	listed := client.seasonHook
	client.seasonHook = func(id, number int) (*tmdb.TVSeason, error) {
		if number == 1 {
			return nil, tmdb.ErrInvalidSeason
		}
		return listed(id, number)
	}
	s.Tmdb = client
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Alpha @ unmatched", {2, 1}: "Gamma @ S03E01"})
	status := s.Status()
	if !slices.Equal(client.seasonsAsked, []int{1, 2, 3}) || status.EnrichmentFailed != 2 || status.Enriched != 3 {
		t.Fatalf("asked=%v status=%+v", client.seasonsAsked, status)
	}
}

// A season that answered but could not be saved fails by itself too: its
// episodes are still there to match against, and the whole show is loaded.
func TestShowSeasonSaveFailureDoesNotHoldBackTheOthers(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E01 - Alpha.mkv"), "a")
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 2/Show - S02E01 - Gamma.mkv"), "b")
	unsaved := remoteSeason(1, "Alpha")
	unsaved.AggregateCredits.Cast = []tmdb.TVAggregateCast{{Roles: []tmdb.TVRole{{Character: "Nobody", CreditID: "c1"}}}}
	client := showOnTMDB(unsaved, remoteSeason(2, "Beta"), remoteSeason(3, "Gamma"))
	s.Tmdb = client
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Alpha @ unmatched", {2, 1}: "Gamma @ S03E01"})
	if !slices.Equal(client.seasonsAsked, []int{1, 2, 3}) {
		t.Fatalf("asked=%v", client.seasonsAsked)
	}
}

// A whole-show load refused by TMDB stops the run, and the episode that was
// waiting on it is counted as failed, not left without an outcome.
func TestShowWholeShowLoadThatStopsTheRunCountsItsEpisodes(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E01 - Gamma.mkv"), "a")
	client := showOnTMDB(remoteSeason(1, "Alpha"), remoteSeason(2, "Gamma"))
	listed := client.seasonHook
	client.seasonHook = func(id, number int) (*tmdb.TVSeason, error) {
		if number == 2 {
			return nil, &tmdb.StatusError{StatusCode: http.StatusUnauthorized}
		}
		return listed(id, number)
	}
	s.Tmdb = client
	scanOK(t, s, root)
	status := s.Status()
	if status.EnrichmentTotal != 3 || status.EnrichmentProcessed != 3 || status.Enriched != 2 || status.EnrichmentFailed != 1 || !hasIssue(status, "", reasonStopped) {
		t.Fatalf("status = %+v", status)
	}
}

// A season inside its backoff is asked for again when an episode needs the
// whole show and TMDB now lists the season.
func TestShowBackedOffSeasonIsLoadedOnceTMDBListsIt(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 3/Show - S03E01 - Unity.mkv"), "a")
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 4/Show - S04E02 - Legacy.mkv"), "b")
	scanOK(t, s, root)
	_, err := s.DB.Exec("UPDATE show_season_tmdb_retries SET attempts = 3, last_attempt_at = ? WHERE season_id = (SELECT id FROM show_seasons WHERE season_number = 4)", scannertest.SettledNow().Unix())
	must.NoErr(t, err)
	client := showOnTMDB(remoteSeason(3, "Unity"), remoteSeason(4, "Legacy"))
	s.Tmdb = client
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{4, 2}: "Legacy @ S04E01"})
	if !slices.Equal(client.seasonsAsked, []int{3, 4}) {
		t.Fatalf("asked=%v", client.seasonsAsked)
	}
}

// A season TMDB lists but does not serve is asked for once in a scan.
func TestShowUnservedSeasonIsAskedForOnce(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E01 - Pilot.mkv"), "a")
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 4/Show - S04E01 - Lost.mkv"), "b")
	client := showOnTMDB(remoteSeason(1, "Pilot"), remoteSeason(2, "Lost"), remoteSeason(4))
	listed := client.seasonHook
	client.seasonHook = func(id, number int) (*tmdb.TVSeason, error) {
		if number == 4 {
			return nil, &tmdb.StatusError{StatusCode: http.StatusNotFound}
		}
		return listed(id, number)
	}
	s.Tmdb = client
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{4, 1}: "Lost @ S02E01"})
	if !slices.Equal(client.seasonsAsked, []int{1, 4, 2}) {
		t.Fatalf("asked=%v", client.seasonsAsked)
	}
}

// A copy named with a placeholder does not hide the title another copy of the
// same episode carries, nor name the episode. The placeholder copy is imported
// first, so it is the first copy the title query reads.
func TestShowPlaceholderCopyDoesNotHideAnotherCopysTitle(t *testing.T) {
	s, _, root := setupScanner(t)
	s.Tmdb = nil
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 3/Show - S03E02 - TBA.mkv"), "a")
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{3, 2}: "Episode 2 @ unmatched"})
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 3/Show - S03E02 - The Sign.avi"), "b")
	s.Tmdb = showOnTMDB(remoteSeason(3, "The Sign", "Surprise!"))
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{3, 2}: "The Sign @ S03E01"})
}

// A combined file names each of its episodes, and each follows its own title;
// the file keeps both links.
func TestShowCombinedFileTitlesMatchEachEpisode(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E02-E03 - Beta + Alpha SDTV.mkv"), "a")
	s.Tmdb = showOnTMDB(remoteSeason(1, "Pilot", "Alpha", "Beta"))
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{1, 2}: "Beta @ S01E03", {1, 3}: "Alpha @ S01E02"})
	if scannertest.CountRows(t, s.DB, "SELECT count(*) FROM show_episode_files") != 2 || scannertest.CountRows(t, s.DB, "SELECT count(*) FROM show_files") != 1 {
		t.Fatal("the combined file lost a link")
	}
}

func TestShowMissingSeasonListDefersNumberedFallback(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Show/S01E01 - Shifted.mkv"), "a")
	client := showOnTMDB(remoteSeason(1, "Wrong"), remoteSeason(2, "Shifted"))
	listed := client.showHook
	client.showHook = func(id int) (*tmdb.TVShow, error) {
		return &tmdb.TVShow{ID: id, Name: "Show"}, nil
	}
	s.Tmdb = client
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Shifted @ unmatched"})
	status := s.Status()
	if status.EnrichmentFailed != 1 || status.PendingEnrichment != 1 || status.EnrichmentUnmatched != 0 {
		t.Fatalf("missing listing: %+v", status)
	}
	client.showHook = listed
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Shifted @ S02E01"})
}

func TestShowFileChangesPreserveUnlistedSeasonBackoff(t *testing.T) {
	s, _, root := setupScanner(t)
	first := filepath.Join(root, "Show/S04E01 - Alpha.mkv")
	scannertest.WriteFile(t, first, "a")
	s.Tmdb = showOnTMDB(remoteSeason(3, "Other"))
	scanOK(t, s, root)
	scanOK(t, s, root)
	last := scannertest.CountRows(t, s.DB, "SELECT last_attempt_at FROM show_season_tmdb_retries")
	scannertest.WriteFile(t, first, "replaced")
	scannertest.WriteFile(t, filepath.Join(root, "Show/S04E02 - Beta.mkv"), "b")
	client := showOnTMDB(remoteSeason(3, "Alpha", "Beta"))
	s.Tmdb = client
	scanOK(t, s, root)
	// The re-processed file keeps its episode's backoff too; the new file is
	// matched at once.
	assertStoredMatches(t, s.DB, map[[2]int]string{{4, 1}: "Alpha @ unmatched", {4, 2}: "Beta @ S03E02"})
	must.Eq(t, "episode misses", scannertest.CountRows(t, s.DB, "SELECT attempts FROM show_episode_tmdb_retries"), 2)
	if !slices.Equal(client.seasonsAsked, []int{3}) {
		t.Errorf("asked for seasons %v", client.seasonsAsked)
	}
	must.Eq(t, "misses", scannertest.CountRows(t, s.DB, "SELECT attempts FROM show_season_tmdb_retries"), 2)
	must.Eq(t, "last miss", scannertest.CountRows(t, s.DB, "SELECT last_attempt_at FROM show_season_tmdb_retries"), last)
}

func TestShowPlaceholderNamesUseLocalTitles(t *testing.T) {
	s, _, root := setupScanner(t)
	for i, title := range []string{"Alpha", "Beta", "Gamma", "TBA"} {
		scannertest.WriteFile(t, filepath.Join(root, fmt.Sprintf("Show/S01E%02d - %s.mkv", i+1, title)), title)
	}
	scanOK(t, s, root)
	// A previously imported episode can still have the name of a later copy.
	_, err := s.DB.Exec("UPDATE show_episodes SET name = 'Stale' WHERE episode_number = 1")
	must.NoErr(t, err)
	s.Tmdb = showOnTMDB(remoteSeason(1, "", " TBA ", "TBD", "Episode 99"))
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{
		{1, 1}: "Alpha @ S01E01",
		{1, 2}: "Beta @ S01E02",
		{1, 3}: "Gamma @ S01E03",
		{1, 4}: "Episode 4 @ S01E04",
	})
}

// An admin's pick made after the scan listed its work settles the episode: the
// scan does not place it again, so its file title holds no TMDB episode against
// another episode's number.
func TestShowEpisodeMatchedByHandAfterTheScanListedItIsLeftAlone(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E01 - Second.mkv"), "a")
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E02.mkv"), "b")
	client := showOnTMDB(remoteSeason(1, "Pilot", "Second"))
	listed := client.showHook
	client.showHook = func(id int) (*tmdb.TVShow, error) {
		_, err := s.DB.Exec("UPDATE show_episodes SET tmdb_id = 1001, tmdb_season_number = 1, tmdb_episode_number = 1, name = 'Pilot' WHERE episode_number = 1")
		if err == nil {
			_, err = s.DB.Exec("DELETE FROM show_episode_tmdb_retries WHERE episode_id = (SELECT id FROM show_episodes WHERE episode_number = 1)")
		}
		if err != nil {
			return nil, err
		}
		return listed(id)
	}
	s.Tmdb = client
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Pilot @ S01E01", {1, 2}: "Second @ S01E02"})
	status := s.Status()
	retries := scannertest.CountRows(t, s.DB, "SELECT count(*) FROM show_episode_tmdb_retries")
	if status.EnrichmentTotal != 4 || status.EnrichmentProcessed != 4 || status.Enriched != 3 || status.EnrichmentUnmatched != 0 || status.EnrichmentFailed != 0 || len(status.Issues) != 0 || retries != 0 {
		t.Fatalf("matched by hand: %+v retries=%d", status, retries)
	}
}

// A number does not take an episode an admin matched to another local episode
// after the scan read the show's claims; the next scan reports the conflict.
func TestShowNumberDoesNotTakeAnEpisodeMatchedByHandDuringTheScan(t *testing.T) {
	s, _, root := setupScanner(t)
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E03 - Third.mkv"), "a")
	client := showOnTMDB(remoteSeason(1, "Pilot", "Second", "Third"), remoteSeason(2, "Elsewhere"))
	s.Tmdb = client
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{1, 3}: "Third @ S01E03"})

	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E01.mkv"), "b")
	scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E02 - Elsewhere.mkv"), "c")
	listed := client.seasonHook
	client.seasonHook = func(id, number int) (*tmdb.TVSeason, error) {
		// The other seasons load after the claims are read.
		if number == 2 {
			_, err := s.DB.Exec("UPDATE show_episodes SET tmdb_id = 1001, tmdb_season_number = 1, tmdb_episode_number = 1, name = 'Pilot' WHERE episode_number = 3")
			if err != nil {
				return nil, err
			}
		}
		return listed(id, number)
	}
	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Episode 1 @ unmatched", {1, 2}: "Elsewhere @ S02E01", {1, 3}: "Pilot @ S01E01"})
	status := s.Status()
	if status.EnrichmentFailed != 1 || status.Enriched != 1 {
		t.Fatalf("claimed during the scan: %+v", status)
	}

	scanOK(t, s, root)
	assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Episode 1 @ unmatched"})
	status = s.Status()
	if status.EnrichmentUnmatched != 1 || !hasIssue(status, "Show S01E01", reasonEpisodeUnmatched) {
		t.Fatalf("next scan: %+v", status)
	}
}

// The commit rechecks that the episode is still pending. A manual match clears
// the retry even when it keeps the TMDB identity, and the scan then neither
// overwrites the match nor records a miss; the episode is not a failure.
func TestShowEpisodeSettledDuringTheScanIsNotWritten(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(remote *tmdb.TVSeason)
	}{
		{"the scan would match it", func(*tmdb.TVSeason) {}},
		{"the scan would miss it", func(remote *tmdb.TVSeason) { remote.Episodes = remote.Episodes[1:] }},
		{"the scan would find another identity", func(remote *tmdb.TVSeason) { remote.Episodes[0].ID = 5001 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, root := setupScanner(t)
			scannertest.WriteFile(t, filepath.Join(root, "Show/Season 1/Show - S01E01.mkv"), "a")
			client := showOnTMDB(remoteSeason(1, "Pilot", "Second"))
			s.Tmdb = client
			scanOK(t, s, root)
			assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Pilot @ S01E01"})
			_, err := s.DB.Exec("INSERT INTO show_episode_tmdb_retries(episode_id) SELECT id FROM show_episodes")
			must.NoErr(t, err)
			client.seasonHook = func(_, number int) (*tmdb.TVSeason, error) {
				_, err := s.DB.Exec("UPDATE show_episodes SET name = 'Picked', tmdb_season_number = 2")
				if err == nil {
					_, err = s.DB.Exec("DELETE FROM show_episode_tmdb_retries")
				}
				if err != nil {
					return nil, err
				}
				remote := remoteSeason(number, "Pilot", "Second")
				tc.change(remote)
				return remote, nil
			}
			scanOK(t, s, root)
			assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Picked @ S02E01"})
			status := s.Status()
			retries := scannertest.CountRows(t, s.DB, "SELECT count(*) FROM show_episode_tmdb_retries")
			if retries != 0 || status.EnrichmentTotal != 1 || status.EnrichmentProcessed != 1 || status.Enriched != 0 || status.EnrichmentUnmatched != 0 || status.EnrichmentFailed != 0 || len(status.Issues) != 0 {
				t.Fatalf("settled episode: %+v retries=%d", status, retries)
			}
		})
	}
}

func TestShowFailedLookupCountsOnlyPendingDependents(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		failSeason                 int
		pendingSeason, mixed, stop bool
	}{
		{name: "own season", failSeason: 1},
		{name: "own season mixed", failSeason: 1, mixed: true},
		{name: "own season still pending", failSeason: 1, pendingSeason: true},
		{name: "whole show", failSeason: 2},
		{name: "whole show mixed", failSeason: 2, mixed: true},
		{name: "whole show provider stop", failSeason: 2, stop: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, root := setupScanner(t)
			client := showOnTMDB(remoteSeason(1, "First", "Second", "Third"), remoteSeason(2, "Alpha", "Beta"))
			s.Tmdb = client
			if !tc.pendingSeason {
				scannertest.WriteFile(t, filepath.Join(root, "Show/S01E03.mkv"), "c")
				scanOK(t, s, root)
			}
			scannertest.WriteFile(t, filepath.Join(root, "Show/S01E01 - Alpha.mkv"), "a")
			if tc.mixed {
				scannertest.WriteFile(t, filepath.Join(root, "Show/S01E02 - Beta.mkv"), "b")
			}
			listed := client.seasonHook
			client.seasonHook = func(id, number int) (*tmdb.TVSeason, error) {
				if number != tc.failSeason {
					return listed(id, number)
				}
				// The admin's write completes while the scan is waiting on TMDB.
				episodeID := scannertest.CountRows(t, s.DB, "SELECT id FROM show_episodes WHERE episode_number = 1")
				ctx := context.Background()
				err := s.tx.Run(ctx, func(q *database.Queries) error {
					local, err := q.GetShowEpisode(ctx, int64(episodeID))
					if err != nil {
						return err
					}
					return ApplyEpisodeMatch(ctx, q, local, tmdb.TVEpisode{ID: 2001, Name: "Picked", SeasonNumber: 2, EpisodeNumber: 1})
				}, nil)
				must.NoErr(t, err)
				if tc.stop {
					return nil, &tmdb.StatusError{StatusCode: http.StatusUnauthorized}
				}
				return nil, errors.New("season unavailable")
			}
			scanOK(t, s, root)
			assertStoredMatches(t, s.DB, map[[2]int]string{{1, 1}: "Picked @ S02E01"})
			status := s.Status()
			total, failed, issues := 1, 0, 0
			if tc.pendingSeason {
				total += 2 // show and season
				failed++
			}
			if tc.mixed {
				total++
				failed++
			}
			if failed > 0 || tc.stop {
				issues++
			}
			if status.EnrichmentTotal != total || status.EnrichmentProcessed != total || status.EnrichmentFailed != failed || status.PendingEnrichment != failed || status.IssueCount != issues || hasIssue(status, "", reasonStopped) != tc.stop {
				t.Fatalf("lookup failure after manual match: %+v", status)
			}
		})
	}
}
