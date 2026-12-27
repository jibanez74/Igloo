package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

func TestGetContinueWatchingMovies(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()

	user := createTestUser(t, app, "Watcher", "watcher@example.com", false)

	otherUser := createTestUser(t, app, "Other", "other@example.com", false)

	createMovie := func(title, fileName string) int64 {
		return createTestMovie(t, app, title, "/movies/"+fileName)
	}

	oldInProgressID := createMovie("Old In Progress", "old-in-progress.mkv")
	recentInProgressID := createMovie("Recent In Progress", "recent-in-progress.mkv")
	completedID := createMovie("Completed", "completed.mkv")
	watchedID := createMovie("Watched", "watched.mkv")
	unwatchedZeroID := createMovie("Unwatched Zero", "unwatched-zero.mkv")
	belowFloorID := createMovie("Below Floor", "below-floor.mkv")
	atFloorID := createMovie("At Floor", "at-floor.mkv")
	otherUserID := createMovie("Other User Movie", "other-user.mkv")

	upsertProgress := func(userID, movieID int64, progressSec float64) {
		err := app.Queries.UpsertMovieWatchProgress(ctx, database.UpsertMovieWatchProgressParams{
			UserID:        userID,
			MovieID:       movieID,
			ProgressSec:   progressSec,
			DurationSec:   7200.0,
			SaveSessionID: testWatchProgressSaveSessionID,
			SaveSequence:  1,
		})
		if err != nil {
			t.Fatalf("failed to upsert progress for movie %d: %v", movieID, err)
		}
	}

	upsertProgress(user.ID, oldInProgressID, 300.0)
	upsertProgress(user.ID, recentInProgressID, 1200.0)
	upsertProgress(user.ID, completedID, 7200.0)
	upsertProgress(user.ID, belowFloorID, 29.0)
	upsertProgress(user.ID, atFloorID, 30.0)
	upsertProgress(otherUser.ID, otherUserID, 900.0)

	err := app.Queries.MarkMovieWatched(ctx, database.MarkMovieWatchedParams{
		UserID:  user.ID,
		MovieID: watchedID,
	})
	must.NoErr(t, err, "failed to mark movie watched")

	err = app.Queries.MarkMovieUnwatched(ctx, database.MarkMovieUnwatchedParams{
		UserID:  user.ID,
		MovieID: unwatchedZeroID,
	})
	must.NoErr(t, err, "failed to mark movie unwatched")

	// CURRENT_TIMESTAMP has second resolution, so force distinct older
	// timestamps to make the recency ordering deterministic.
	_, err = app.DB.ExecContext(ctx,
		"UPDATE movie_watch_progress SET updated_at = datetime('now', '-1 hour') WHERE user_id = ? AND movie_id = ?",
		user.ID, oldInProgressID,
	)
	must.NoErr(t, err, "failed to backdate progress row")
	_, err = app.DB.ExecContext(ctx,
		"UPDATE movie_watch_progress SET updated_at = datetime('now', '-2 hours') WHERE user_id = ? AND movie_id = ?",
		user.ID, atFloorID,
	)
	must.NoErr(t, err, "failed to backdate at-floor progress row")

	rows, err := app.Queries.GetContinueWatchingMovies(ctx, database.GetContinueWatchingMoviesParams{UserID: user.ID, Limit: continueWatchingLimit})
	must.NoErr(t, err, "GetContinueWatchingMovies failed")

	if len(rows) != 3 {
		t.Fatalf("expected 3 continue watching movies, got %d", len(rows))
	}
	if rows[0].ID != recentInProgressID {
		t.Errorf("expected most recently watched movie %d first, got %d", recentInProgressID, rows[0].ID)
	}
	if rows[1].ID != oldInProgressID {
		t.Errorf("expected older movie %d second, got %d", oldInProgressID, rows[1].ID)
	}
	if rows[2].ID != atFloorID {
		t.Errorf("expected at-floor movie %d third, got %d", atFloorID, rows[2].ID)
	}
	for _, row := range rows {
		if row.ID == belowFloorID {
			t.Error("expected below-floor progress (29s) to be excluded from continue watching")
		}
	}
	if rows[0].ProgressSec != 1200.0 {
		t.Errorf("expected progress_sec 1200.0, got %f", rows[0].ProgressSec)
	}
	if rows[0].DurationSec != 7200.0 {
		t.Errorf("expected duration_sec 7200.0, got %f", rows[0].DurationSec)
	}

	otherRows, err := app.Queries.GetContinueWatchingMovies(ctx, database.GetContinueWatchingMoviesParams{UserID: otherUser.ID, Limit: continueWatchingLimit})
	must.NoErr(t, err, "GetContinueWatchingMovies for other user failed")
	if len(otherRows) != 1 || otherRows[0].ID != otherUserID {
		t.Errorf("expected other user to only see their own in-progress movie, got %+v", otherRows)
	}
}

// backdateProgress forces a distinct, older updated_at so recency ordering is
// deterministic: CURRENT_TIMESTAMP only has second resolution.
func backdateProgress(t *testing.T, app *Application, table, column string, userID, mediaID int64, offset string) {
	t.Helper()

	query := fmt.Sprintf("UPDATE %s SET updated_at = datetime('now', ?) WHERE user_id = ? AND %s = ?", table, column)
	_, err := app.DB.Exec(query, offset, userID, mediaID)
	if err != nil {
		t.Fatalf("backdate %s row: %v", table, err)
	}
}

// saveSequence orders writes within a playback session: a later write to the
// same episode has to advance it or the upsert's guard discards it.
func seedEpisodeWatchProgress(t *testing.T, app *Application, userID, episodeID int64, progressSec float64, saveSequence int64) {
	t.Helper()

	err := app.Queries.UpsertShowEpisodeWatchProgress(context.Background(), database.UpsertShowEpisodeWatchProgressParams{
		UserID:        userID,
		EpisodeID:     episodeID,
		ProgressSec:   progressSec,
		DurationSec:   7200.0,
		SaveSessionID: testWatchProgressSaveSessionID,
		SaveSequence:  saveSequence,
	})
	if err != nil {
		t.Fatalf("seed episode watch progress for episode %d: %v", episodeID, err)
	}
}

// The merged row is the only place a movie and an episode share a payload, so
// it is validated with both kinds present: an empty or single-kind list would
// leave one branch of the contract's oneOf unexercised.
func TestGetContinueWatching_ConformsToOpenAPIWithRows(t *testing.T) {
	app := setupSessionTestApp(t)

	user := createTestUser(t, app, "Watcher", "continue-watching@example.com", false)
	movieID := createTestMovie(t, app, "Contract Movie", "/movies/contract-continue.mkv")
	seedWatchProgress(t, app, user.ID, movieID)

	fixture := seedPlaybackEpisode(t, app)
	seedEpisodeWatchProgress(t, app, user.ID, fixture.Episode1, 900.0, 1)
	backdateProgress(t, app, "movie_watch_progress", "movie_id", user.ID, movieID, "-1 hour")

	// Another account watching the same movie and the same episode. Both halves
	// of the merged row are per-user, and the handler runs them off the session
	// user, so neither may leak into this response.
	otherUser := createTestUser(t, app, "Other", "continue-watching-other@example.com", false)
	otherMovieID := createTestMovie(t, app, "Other Movie", "/movies/other-continue.mkv")
	seedWatchProgress(t, app, otherUser.ID, otherMovieID)
	seedWatchProgress(t, app, otherUser.ID, movieID)
	seedEpisodeWatchProgress(t, app, otherUser.ID, fixture.Episode2, 900.0, 1)

	// What the home billboard shows of the first item: a backdrop and an
	// overview. The episode here has no overview of its own, so the show's
	// stands in.
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`UPDATE movies SET backdrop_path_source = '/contract-backdrop.jpg', overview = 'A contract is signed.' WHERE id = ?`, []any{movieID}},
		{`UPDATE shows SET overview = 'A show about playback.' WHERE id = ?`, []any{fixture.ShowID}},
		{`UPDATE show_episodes SET overview = '  ' WHERE id = ?`, []any{fixture.Episode1}},
	} {
		if _, execErr := app.DB.Exec(statement.query, statement.args...); execErr != nil {
			t.Fatalf("seed billboard fields: %v", execErr)
		}
	}

	request := httptest.NewRequest(http.MethodGet, "/api/continue-watching", nil)
	response := serveOpenAPIExchange(t, authenticatedRouter(t, app, user.ID), "getContinueWatching", request, http.StatusOK)
	assertResponseListNotEmpty(t, "getContinueWatching", response.Body.Bytes(), "items")

	var payload struct {
		Data struct {
			Items []struct {
				Kind          string         `json:"kind"`
				ID            int64          `json:"id"`
				Title         string         `json:"title"`
				BackdropPath  sql.NullString `json:"backdrop_path"`
				Overview      sql.NullString `json:"overview"`
				ProgressSec   float64        `json:"progress_sec"`
				DurationSec   float64        `json:"duration_sec"`
				ShowID        int64          `json:"show_id"`
				SeasonNumber  int64          `json:"season_number"`
				EpisodeNumber int64          `json:"episode_number"`
				EpisodeName   string         `json:"episode_name"`
			} `json:"items"`
		} `json:"data"`
	}
	err := json.Unmarshal(response.Body.Bytes(), &payload)
	must.NoErr(t, err, "decode response")

	items := payload.Data.Items
	if len(items) != 2 {
		t.Fatalf("expected only this user's movie and episode, got %d items: %s", len(items), response.Body.String())
	}
	for _, item := range items {
		if item.Kind == "movie" && item.ID == otherMovieID {
			t.Fatalf("another user's movie reached the row: %+v", item)
		}
		if item.Kind == "episode" && item.ID == fixture.Episode2 {
			t.Fatalf("another user's episode reached the row: %+v", item)
		}
	}

	episode := items[0]
	if episode.Kind != "episode" || episode.ID != fixture.Episode1 {
		t.Fatalf("expected the just-watched episode first, got %+v", episode)
	}
	if episode.Title != "Playback Show" || episode.ShowID != fixture.ShowID {
		t.Errorf("episode item should carry the show's identity, got %+v", episode)
	}
	if episode.SeasonNumber != 1 || episode.EpisodeNumber != 1 || episode.EpisodeName != "Pilot" {
		t.Errorf("episode item season/episode/name = %d/%d/%q", episode.SeasonNumber, episode.EpisodeNumber, episode.EpisodeName)
	}
	if episode.ProgressSec != 900.0 || episode.DurationSec != 7200.0 {
		t.Errorf("episode progress = %f/%f, want 900/7200", episode.ProgressSec, episode.DurationSec)
	}
	if want := (sql.NullString{String: "/playback-backdrop.jpg", Valid: true}); episode.BackdropPath != want {
		t.Errorf("episode backdrop = %+v, want the show's %+v", episode.BackdropPath, want)
	}
	if want := (sql.NullString{String: "A show about playback.", Valid: true}); episode.Overview != want {
		t.Errorf("episode overview = %+v, want the show's %+v for an episode with none", episode.Overview, want)
	}

	movie := items[1]
	if movie.Kind != "movie" || movie.ID != movieID {
		t.Fatalf("expected the older movie second, got %+v", movie)
	}
	if movie.ShowID != 0 || movie.EpisodeName != "" {
		t.Errorf("movie item must omit the episode fields, got %+v", movie)
	}
	if want := (sql.NullString{String: "/contract-backdrop.jpg", Valid: true}); movie.BackdropPath != want {
		t.Errorf("movie backdrop = %+v, want %+v", movie.BackdropPath, want)
	}
	if want := (sql.NullString{String: "A contract is signed.", Valid: true}); movie.Overview != want {
		t.Errorf("movie overview = %+v, want %+v", movie.Overview, want)
	}
}

func TestEpisodeOrShowOverview(t *testing.T) {
	show := sql.NullString{String: "A show about playback.", Valid: true}
	episode := sql.NullString{String: "The pilot.", Valid: true}

	tests := []struct {
		name    string
		episode sql.NullString
		show    sql.NullString
		want    sql.NullString
	}{
		{"the episode's own overview wins", episode, show, episode},
		{"a null episode overview falls back to the show's", sql.NullString{}, show, show},
		{"an empty episode overview falls back to the show's", sql.NullString{String: "", Valid: true}, show, show},
		{"a blank episode overview falls back to the show's", sql.NullString{String: " \n ", Valid: true}, show, show},
		{"neither has one", sql.NullString{}, sql.NullString{}, sql.NullString{}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := episodeOrShowOverview(test.episode, test.show); got != test.want {
				t.Errorf("episodeOrShowOverview = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestGetContinueWatchingEpisodes_OnePerShowAndOnlyWhatCanBeResumed(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()

	user := createTestUser(t, app, "Watcher", "episode-continue@example.com", false)
	otherUser := createTestUser(t, app, "Other", "episode-continue-other@example.com", false)

	fixture := seedPlaybackEpisode(t, app)

	// A third episode the scanner knows but has no file for: nothing to resume.
	fileless, err := app.Queries.UpsertLocalShowEpisode(ctx, database.UpsertLocalShowEpisodeParams{
		SeasonID:      fixture.SeasonID,
		EpisodeNumber: 3,
		Name:          "Fileless",
	})
	must.NoErr(t, err, "upsert fileless episode")

	otherShow := seedSecondShowEpisode(t, app)

	seedEpisodeWatchProgress(t, app, user.ID, fixture.Episode1, 300.0, 1)
	seedEpisodeWatchProgress(t, app, user.ID, fixture.Episode2, 1200.0, 1)
	seedEpisodeWatchProgress(t, app, user.ID, fileless.ID, 600.0, 1)
	seedEpisodeWatchProgress(t, app, user.ID, otherShow, 900.0, 1)
	seedEpisodeWatchProgress(t, app, otherUser.ID, fixture.Episode1, 900.0, 1)

	backdateProgress(t, app, "show_episode_watch_progress", "episode_id", user.ID, fixture.Episode1, "-1 hour")
	backdateProgress(t, app, "show_episode_watch_progress", "episode_id", user.ID, otherShow, "-2 hours")

	rows, err := app.Queries.GetContinueWatchingEpisodes(ctx, database.GetContinueWatchingEpisodesParams{UserID: user.ID, Limit: continueWatchingLimit})
	must.NoErr(t, err, "GetContinueWatchingEpisodes failed")

	if len(rows) != 2 {
		t.Fatalf("expected one row per show, got %d: %+v", len(rows), rows)
	}
	if rows[0].ID != fixture.Episode2 {
		t.Errorf("expected the show's most recent in-progress episode %d, got %d", fixture.Episode2, rows[0].ID)
	}
	if rows[0].ShowID != fixture.ShowID || rows[0].ShowName != "Playback Show" {
		t.Errorf("row should carry the show identity, got %+v", rows[0])
	}
	if rows[1].ID != otherShow {
		t.Errorf("expected the older show's episode %d second, got %d", otherShow, rows[1].ID)
	}
	for _, row := range rows {
		if row.ID == fileless.ID {
			t.Error("an episode with no file cannot be resumed and must be excluded")
		}
	}

	// Finishing the surviving episode drops the show out of the row entirely:
	// the sibling is only hidden by the one-per-show collapse.
	err = app.Queries.MarkShowEpisodeWatched(ctx, database.MarkShowEpisodeWatchedParams{
		UserID:    user.ID,
		EpisodeID: fixture.Episode2,
	})
	must.NoErr(t, err, "mark episode watched")
	seedEpisodeWatchProgress(t, app, user.ID, fixture.Episode1, 29.0, 2)

	rows, err = app.Queries.GetContinueWatchingEpisodes(ctx, database.GetContinueWatchingEpisodesParams{UserID: user.ID, Limit: continueWatchingLimit})
	must.NoErr(t, err, "GetContinueWatchingEpisodes after watching failed")
	if len(rows) != 1 || rows[0].ID != otherShow {
		t.Fatalf("watched and below-floor episodes must be excluded, got %+v", rows)
	}
}

// seedSecondShowEpisode adds a second show with one season, one file and one
// episode linked to it, and returns that episode's id.
func seedSecondShowEpisode(t *testing.T, app *Application) int64 {
	t.Helper()
	ctx := context.Background()
	q := app.Queries

	show, err := q.UpsertLocalShow(ctx, database.UpsertLocalShowParams{
		DirectoryPath: "/shows/Second Show (2022)",
		LocalName:     "Second Show",
		PremiereYear:  sql.NullInt64{Int64: 2022, Valid: true},
		Name:          "Second Show",
	})
	must.NoErr(t, err, "upsert second show")

	season, err := q.UpsertLocalShowSeason(ctx, database.UpsertLocalShowSeasonParams{
		ShowID:       show.ID,
		SeasonNumber: 2,
		Name:         "Season 2",
	})
	must.NoErr(t, err, "upsert second show season")

	path := fmt.Sprintf("/tmp/%s-second-S02E01.mkv", sanitizeTestPathComponent(t.Name()))
	file, err := q.UpsertShowFile(ctx, database.UpsertShowFileParams{
		SeasonID:  season.ID,
		FilePath:  path,
		FileName:  filepath.Base(path),
		Size:      1_000_000,
		Container: "mkv",
		MimeType:  helpers.VideoMimeTypes["mkv"],
		Duration:  sql.NullFloat64{Float64: 7200, Valid: true},
	})
	must.NoErr(t, err, "upsert second show file")

	episode, err := q.UpsertLocalShowEpisode(ctx, database.UpsertLocalShowEpisodeParams{
		SeasonID:      season.ID,
		EpisodeNumber: 1,
		Name:          "Second Pilot",
	})
	must.NoErr(t, err, "upsert second show episode")

	err = q.LinkShowEpisodeFile(ctx, database.LinkShowEpisodeFileParams{
		EpisodeID:    episode.ID,
		FileID:       file.ID,
		SeasonID:     season.ID,
		EpisodeOrder: 0,
	})
	must.NoErr(t, err, "link second show episode")

	return episode.ID
}
