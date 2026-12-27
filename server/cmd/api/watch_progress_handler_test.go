package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/must"
)

const testWatchProgressSaveSessionID = "11111111-1111-4111-8111-111111111111"

func TestWatchProgressHandlers_ConformToOpenAPI(t *testing.T) {
	app := setupTestApp(t)
	userID, movieID := createTestUserAndMovie(t, app)
	handler := authenticatedRouter(t, app, userID)

	// The empty and populated shapes differ (nulls versus values), so both are
	// validated against the contract.
	// The read probes existence only when no progress row is found, so an
	// unknown id must still come back 404 rather than as empty progress.
	serveOpenAPIExchange(t, handler, "getMovieWatchProgress", httptest.NewRequest(http.MethodGet, "/api/movies/999999/watch-progress", nil), http.StatusNotFound)

	progressPath := fmt.Sprintf("/api/movies/%d/watch-progress", movieID)
	empty := serveOpenAPIExchange(t, handler, "getMovieWatchProgress", httptest.NewRequest(http.MethodGet, progressPath, nil), http.StatusOK)
	if !strings.Contains(empty.Body.String(), `"progress_sec":null`) {
		t.Fatalf("fresh progress = %s, want nulls", empty.Body.String())
	}
	updateBody := `{"progress_sec":120,"duration_sec":7200,"save_session_id":"11111111-1111-4111-8111-111111111111","save_sequence":1}`
	serveOpenAPIExchange(t, handler, "updateMovieWatchProgress", newOpenAPIJSONRequest(http.MethodPut, progressPath, updateBody), http.StatusOK)
	populated := serveOpenAPIExchange(t, handler, "getMovieWatchProgress", httptest.NewRequest(http.MethodGet, progressPath, nil), http.StatusOK)
	if !strings.Contains(populated.Body.String(), `"progress_sec":120`) || !strings.Contains(populated.Body.String(), `"duration_sec":7200`) {
		t.Fatalf("saved progress = %s, want 120/7200", populated.Body.String())
	}
	watchedPath := fmt.Sprintf("/api/movies/%d/watch-progress/watched", movieID)
	serveOpenAPIExchange(t, handler, "setMovieWatched", newOpenAPIJSONRequest(http.MethodPut, watchedPath, `{"watched":false}`), http.StatusOK)
	serveOpenAPIExchange(t, handler, "deleteMovieWatchProgress", httptest.NewRequest(http.MethodDelete, progressPath, nil), http.StatusOK)
}

func TestWatchProgress_UpsertResetsWatchedFlag(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()

	userID, movieID := createTestUserAndMovie(t, app)

	err := app.Queries.MarkMovieWatched(ctx, database.MarkMovieWatchedParams{
		UserID:  userID,
		MovieID: movieID,
	})
	must.NoErr(t, err, "MarkMovieWatched failed")

	row, err := app.Queries.GetMovieWatchProgress(ctx, database.GetMovieWatchProgressParams{
		UserID:  userID,
		MovieID: movieID,
	})
	must.NoErr(t, err, "GetMovieWatchProgress failed")
	if !row.Watched {
		t.Fatal("expected watched=true after MarkMovieWatched")
	}

	err = app.Queries.UpsertMovieWatchProgress(ctx, database.UpsertMovieWatchProgressParams{
		UserID:        userID,
		MovieID:       movieID,
		ProgressSec:   60.0,
		DurationSec:   7200.0,
		SaveSessionID: testWatchProgressSaveSessionID,
		SaveSequence:  1,
	})
	must.NoErr(t, err, "UpsertMovieWatchProgress failed")

	row, err = app.Queries.GetMovieWatchProgress(ctx, database.GetMovieWatchProgressParams{
		UserID:  userID,
		MovieID: movieID,
	})
	must.NoErr(t, err, "GetMovieWatchProgress after upsert failed")
	if row.Watched {
		t.Error("expected watched=false after UpsertMovieWatchProgress on a watched movie")
	}
	if row.ProgressSec != 60.0 {
		t.Errorf("expected progress_sec 60.0, got %f", row.ProgressSec)
	}
}

func TestWatchProgress_Delete(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()

	userID, movieID := createTestUserAndMovie(t, app)

	err := app.Queries.UpsertMovieWatchProgress(ctx, database.UpsertMovieWatchProgressParams{
		UserID:        userID,
		MovieID:       movieID,
		ProgressSec:   300.0,
		DurationSec:   7200.0,
		SaveSessionID: testWatchProgressSaveSessionID,
		SaveSequence:  1,
	})
	must.NoErr(t, err, "UpsertMovieWatchProgress failed")

	err = app.Queries.DeleteMovieWatchProgress(ctx, database.DeleteMovieWatchProgressParams{
		UserID:  userID,
		MovieID: movieID,
	})
	must.NoErr(t, err, "DeleteMovieWatchProgress failed")

	_, err = app.Queries.GetMovieWatchProgress(ctx, database.GetMovieWatchProgressParams{
		UserID:  userID,
		MovieID: movieID,
	})
	if err != sql.ErrNoRows {
		t.Errorf("expected sql.ErrNoRows after delete, got: %v", err)
	}
}

func TestWatchProgress_MarkUnwatchedIdempotentCreatesRow(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()

	userID, movieID := createTestUserAndMovie(t, app)

	err := app.Queries.MarkMovieUnwatched(ctx, database.MarkMovieUnwatchedParams{
		UserID:  userID,
		MovieID: movieID,
	})
	must.NoErr(t, err, "MarkMovieUnwatched failed")

	row, err := app.Queries.GetMovieWatchProgress(ctx, database.GetMovieWatchProgressParams{
		UserID:  userID,
		MovieID: movieID,
	})
	must.NoErr(t, err, "GetMovieWatchProgress failed")
	if row.Watched {
		t.Error("expected watched=false when inserting unwatched row")
	}
	if row.ProgressSec != 0 || row.DurationSec != 0 {
		t.Errorf("expected zero progress/duration for new row, got progress_sec=%f duration_sec=%f",
			row.ProgressSec, row.DurationSec)
	}
}

func TestWatchProgress_PerUserIsolation(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()

	user1 := createTestUser(t, app, "User One", "one@example.com", false)

	user2 := createTestUser(t, app, "User Two", "two@example.com", false)

	movieID := createTestMovie(t, app, "Shared Movie", "/movies/shared.mkv")

	err := app.Queries.UpsertMovieWatchProgress(ctx, database.UpsertMovieWatchProgressParams{
		UserID:        user1.ID,
		MovieID:       movieID,
		ProgressSec:   600.0,
		DurationSec:   7200.0,
		SaveSessionID: testWatchProgressSaveSessionID,
		SaveSequence:  1,
	})
	must.NoErr(t, err, "upsert for user1 failed")

	err = app.Queries.UpsertMovieWatchProgress(ctx, database.UpsertMovieWatchProgressParams{
		UserID:        user2.ID,
		MovieID:       movieID,
		ProgressSec:   1800.0,
		DurationSec:   7200.0,
		SaveSessionID: testWatchProgressSaveSessionID,
		SaveSequence:  1,
	})
	must.NoErr(t, err, "upsert for user2 failed")

	row1, err := app.Queries.GetMovieWatchProgress(ctx, database.GetMovieWatchProgressParams{
		UserID:  user1.ID,
		MovieID: movieID,
	})
	must.NoErr(t, err, "get for user1 failed")

	row2, err := app.Queries.GetMovieWatchProgress(ctx, database.GetMovieWatchProgressParams{
		UserID:  user2.ID,
		MovieID: movieID,
	})
	must.NoErr(t, err, "get for user2 failed")

	if row1.ProgressSec != 600.0 {
		t.Errorf("user1 progress_sec: expected 600.0, got %f", row1.ProgressSec)
	}
	if row2.ProgressSec != 1800.0 {
		t.Errorf("user2 progress_sec: expected 1800.0, got %f", row2.ProgressSec)
	}
}

// TestUpdateMovieWatchProgress_HTTPCompletionThreshold drives the real handler
// so the 95% auto-watched rule and the progress clamp are asserted end to end:
// on the response body and on the persisted row, not on arithmetic repeated in
// the test.
func TestUpdateMovieWatchProgress_HTTPCompletionThreshold(t *testing.T) {
	tests := []struct {
		name         string
		progressSec  float64
		durationSec  float64
		wantWatched  bool
		wantProgress float64
	}{
		{name: "half way is not watched", progressSec: 3600, durationSec: 7200, wantProgress: 3600},
		{name: "just below the threshold is not watched", progressSec: 6839, durationSec: 7200, wantProgress: 6839},
		{name: "negative progress clamps to zero", progressSec: -50, durationSec: 7200, wantProgress: 0},
		{name: "exactly at the threshold is watched", progressSec: 6840, durationSec: 7200, wantWatched: true},
		{name: "above the duration is watched", progressSec: 8000, durationSec: 7200, wantWatched: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupSessionTestApp(t)

			userID, movieID := createTestUserAndMovie(t, app)

			handler := authenticatedRouter(t, app, userID)

			body := fmt.Sprintf(
				`{"progress_sec": %v, "duration_sec": %v, "save_session_id": %q, "save_sequence": 1}`,
				tt.progressSec, tt.durationSec, testWatchProgressSaveSessionID,
			)
			w := serveRequest(t, handler, http.MethodPut, fmt.Sprintf("/api/movies/%d/watch-progress", movieID), body)

			if w.Code != http.StatusOK {
				t.Fatalf("status=%d, want %d, body=%s", w.Code, http.StatusOK, w.Body.String())
			}

			var resp struct {
				Error bool `json:"error"`
				Data  struct {
					Watched *bool `json:"watched"`
				} `json:"data"`
			}
			err := json.Unmarshal(w.Body.Bytes(), &resp)
			must.NoErr(t, err, "unmarshal response")
			if resp.Error {
				t.Fatalf("expected success response, got %s", w.Body.String())
			}
			if resp.Data.Watched == nil {
				t.Fatalf("response omitted data.watched, got %s", w.Body.String())
			}
			if *resp.Data.Watched != tt.wantWatched {
				t.Errorf("response watched = %v, want %v", *resp.Data.Watched, tt.wantWatched)
			}

			row, err := app.Queries.GetMovieWatchProgress(context.Background(), database.GetMovieWatchProgressParams{
				UserID:  userID,
				MovieID: movieID,
			})
			must.NoErr(t, err, "GetMovieWatchProgress")
			if row.Watched != tt.wantWatched {
				t.Errorf("persisted watched = %v, want %v", row.Watched, tt.wantWatched)
			}
			if !tt.wantWatched && row.ProgressSec != tt.wantProgress {
				t.Errorf("persisted progress_sec = %v, want %v", row.ProgressSec, tt.wantProgress)
			}
		})
	}
}

func TestWatchProgress_SaveOrdering(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()

	userID, movieID := createTestUserAndMovie(t, app)
	otherSessionID := "22222222-2222-4222-8222-222222222222"

	err := app.Queries.UpsertMovieWatchProgress(ctx, database.UpsertMovieWatchProgressParams{
		UserID:        userID,
		MovieID:       movieID,
		ProgressSec:   500,
		DurationSec:   1000,
		SaveSessionID: testWatchProgressSaveSessionID,
		SaveSequence:  2,
	})
	must.NoErr(t, err, "save sequence 2")

	const preservedUpdatedAt = "2001-02-03 04:05:06"
	_, err = app.DB.ExecContext(ctx,
		"UPDATE movie_watch_progress SET updated_at = ? WHERE user_id = ? AND movie_id = ?",
		preservedUpdatedAt, userID, movieID,
	)
	must.NoErr(t, err, "set updated_at")

	err = app.Queries.UpsertMovieWatchProgress(ctx, database.UpsertMovieWatchProgressParams{
		UserID:        userID,
		MovieID:       movieID,
		ProgressSec:   100,
		DurationSec:   1000,
		SaveSessionID: testWatchProgressSaveSessionID,
		SaveSequence:  1,
	})
	must.NoErr(t, err, "stale save")

	readStoredWatchProgress := func() (struct {
		database.GetMovieWatchProgressRow
		SaveSessionID string
		SaveSequence  int64
	}, error) {
		var stored struct {
			database.GetMovieWatchProgressRow
			SaveSessionID string
			SaveSequence  int64
		}
		err := app.DB.QueryRowContext(ctx, "SELECT progress_sec, duration_sec, watched, updated_at, save_session_id, save_sequence FROM movie_watch_progress WHERE user_id = ? AND movie_id = ?", userID, movieID).Scan(&stored.ProgressSec, &stored.DurationSec, &stored.Watched, &stored.UpdatedAt, &stored.SaveSessionID, &stored.SaveSequence)
		return stored, err
	}

	row, err := readStoredWatchProgress()
	must.NoErr(t, err, "get after stale save")
	if row.ProgressSec != 500 || row.SaveSequence != 2 || row.UpdatedAt != preservedUpdatedAt {
		t.Fatalf("stale save changed row: %+v", row)
	}

	err = app.Queries.UpsertMovieWatchProgress(ctx, database.UpsertMovieWatchProgressParams{
		UserID:        userID,
		MovieID:       movieID,
		ProgressSec:   200,
		DurationSec:   1000,
		SaveSessionID: testWatchProgressSaveSessionID,
		SaveSequence:  2,
	})
	must.NoErr(t, err, "equal-sequence save")
	row, err = readStoredWatchProgress()
	must.NoErr(t, err, "get after equal-sequence save")
	if row.ProgressSec != 500 || row.SaveSequence != 2 || row.UpdatedAt != preservedUpdatedAt {
		t.Fatalf("equal-sequence save changed row: %+v", row)
	}

	err = app.Queries.MarkMovieWatchedFromProgress(ctx, database.MarkMovieWatchedFromProgressParams{
		UserID:        userID,
		MovieID:       movieID,
		SaveSessionID: testWatchProgressSaveSessionID,
		SaveSequence:  3,
	})
	must.NoErr(t, err, "completion save")

	err = app.Queries.UpsertMovieWatchProgress(ctx, database.UpsertMovieWatchProgressParams{
		UserID:        userID,
		MovieID:       movieID,
		ProgressSec:   700,
		DurationSec:   1000,
		SaveSessionID: testWatchProgressSaveSessionID,
		SaveSequence:  2,
	})
	must.NoErr(t, err, "stale save after completion")
	row, err = readStoredWatchProgress()
	must.NoErr(t, err, "get after stale completion overwrite")
	if !row.Watched || row.SaveSequence != 3 {
		t.Fatalf("stale save overwrote completion: %+v", row)
	}

	err = app.Queries.UpsertMovieWatchProgress(ctx, database.UpsertMovieWatchProgressParams{
		UserID:        userID,
		MovieID:       movieID,
		ProgressSec:   60,
		DurationSec:   1000,
		SaveSessionID: testWatchProgressSaveSessionID,
		SaveSequence:  4,
	})
	must.NoErr(t, err, "higher-sequence rewind")
	row, err = readStoredWatchProgress()
	must.NoErr(t, err, "get after rewind")
	if row.Watched || row.ProgressSec != 60 {
		t.Fatalf("higher-sequence rewind was not saved: %+v", row)
	}

	err = app.Queries.UpsertMovieWatchProgress(ctx, database.UpsertMovieWatchProgressParams{
		UserID:        userID,
		MovieID:       movieID,
		ProgressSec:   250,
		DurationSec:   1000,
		SaveSessionID: otherSessionID,
		SaveSequence:  1,
	})
	must.NoErr(t, err, "different-session save")
	row, err = readStoredWatchProgress()
	must.NoErr(t, err, "get after different-session save")
	if row.ProgressSec != 250 || row.SaveSessionID != otherSessionID || row.SaveSequence != 1 {
		t.Fatalf("different-session last write was not saved: %+v", row)
	}
}

func TestUpdateMovieWatchProgress_HTTPMissingFields(t *testing.T) {
	app := setupSessionTestApp(t)

	userID, movieID := createTestUserAndMovie(t, app)

	handler := authenticatedRouter(t, app, userID)

	run := func(t *testing.T, body string, wantStatus int) {
		t.Helper()
		w := serveRequest(t, handler, http.MethodPut, fmt.Sprintf("/api/movies/%d/watch-progress", movieID), body)
		if w.Code != wantStatus {
			t.Errorf("body=%q status=%d, want %d, resp=%s", body, w.Code, wantStatus, w.Body.String())
		}
	}

	t.Run("empty object", func(t *testing.T) {
		run(t, `{}`, http.StatusBadRequest)
	})
	t.Run("missing duration", func(t *testing.T) {
		run(t, `{"progress_sec": 100}`, http.StatusBadRequest)
	})
	t.Run("missing progress", func(t *testing.T) {
		run(t, `{"duration_sec": 7200}`, http.StatusBadRequest)
	})
	t.Run("missing save session", func(t *testing.T) {
		run(t, `{"progress_sec": 100, "duration_sec": 7200, "save_sequence": 1}`, http.StatusBadRequest)
	})
	t.Run("malformed save session", func(t *testing.T) {
		run(t, `{"progress_sec": 100, "duration_sec": 7200, "save_session_id": "invalid", "save_sequence": 1}`, http.StatusBadRequest)
	})
	t.Run("missing save sequence", func(t *testing.T) {
		run(t, `{"progress_sec": 100, "duration_sec": 7200, "save_session_id": "11111111-1111-4111-8111-111111111111"}`, http.StatusBadRequest)
	})
	t.Run("zero save sequence", func(t *testing.T) {
		run(t, `{"progress_sec": 100, "duration_sec": 7200, "save_session_id": "11111111-1111-4111-8111-111111111111", "save_sequence": 0}`, http.StatusBadRequest)
	})
	t.Run("negative save sequence", func(t *testing.T) {
		run(t, `{"progress_sec": 100, "duration_sec": 7200, "save_session_id": "11111111-1111-4111-8111-111111111111", "save_sequence": -1}`, http.StatusBadRequest)
	})
	t.Run("valid body", func(t *testing.T) {
		run(t, `{"progress_sec": 100, "duration_sec": 7200, "save_session_id": "11111111-1111-4111-8111-111111111111", "save_sequence": 1}`, http.StatusOK)
	})
}

func TestSetMovieWatched_HTTPTogglesWatchedAndRequiresField(t *testing.T) {
	app := setupSessionTestApp(t)

	userID, movieID := createTestUserAndMovie(t, app)
	seedWatchProgress(t, app, userID, movieID)
	handler := authenticatedRouter(t, app, userID)
	target := fmt.Sprintf("/api/movies/%d/watch-progress/watched", movieID)

	type watchedResponse struct {
		Error bool `json:"error"`
		Data  struct {
			MovieID int64 `json:"movie_id"`
			Watched bool  `json:"watched"`
		} `json:"data"`
	}
	setWatched := func(t *testing.T, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := serveRequest(t, handler, http.MethodPut, target, body)
		return w
	}
	expectPersisted := func(t *testing.T, w *httptest.ResponseRecorder, watched bool) database.GetMovieWatchProgressRow {
		t.Helper()
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d, want %d, body=%s", w.Code, http.StatusOK, w.Body.String())
		}
		var resp watchedResponse
		err := json.Unmarshal(w.Body.Bytes(), &resp)
		must.NoErr(t, err, "unmarshal watched response")
		if resp.Error || resp.Data.MovieID != movieID || resp.Data.Watched != watched {
			t.Fatalf("response = %s, want movie %d watched=%t", w.Body.String(), movieID, watched)
		}
		row, err := app.Queries.GetMovieWatchProgress(context.Background(), database.GetMovieWatchProgressParams{
			UserID:  userID,
			MovieID: movieID,
		})
		must.NoErr(t, err, "GetMovieWatchProgress")
		must.Eq(t, "persisted watched", row.Watched, watched)
		return row
	}

	missing := setWatched(t, `{}`)
	if missing.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, want %d, body=%s", missing.Code, http.StatusBadRequest, missing.Body.String())
	}

	// Marking a movie watched clears the resume position it had.
	watched := expectPersisted(t, setWatched(t, `{"watched": true}`), true)
	if watched.ProgressSec != 0 {
		t.Fatalf("progress_sec after watched=true = %v, want 0", watched.ProgressSec)
	}

	expectPersisted(t, setWatched(t, `{"watched": false}`), false)
}

func TestEpisodeWatchProgressHandlers_ConformToOpenAPI(t *testing.T) {
	app := setupTestApp(t)

	user := createTestUser(t, app, "Episode Progress User", "episode-progress@example.com", false)
	fixture := seedPlaybackEpisode(t, app)
	handler := authenticatedRouter(t, app, user.ID)

	// The read probes existence only when no progress row is found, so an
	// unknown id must still come back 404 rather than as empty progress.
	serveOpenAPIExchange(t, handler, "getEpisodeWatchProgress", httptest.NewRequest(http.MethodGet, "/api/shows/episodes/999999/watch-progress", nil), http.StatusNotFound)

	progressPath := fmt.Sprintf("/api/shows/episodes/%d/watch-progress", fixture.Episode1)
	empty := serveOpenAPIExchange(t, handler, "getEpisodeWatchProgress", httptest.NewRequest(http.MethodGet, progressPath, nil), http.StatusOK)
	if !strings.Contains(empty.Body.String(), `"progress_sec":null`) {
		t.Fatalf("fresh progress = %s, want nulls", empty.Body.String())
	}

	updateBody := `{"progress_sec":120,"duration_sec":7200,"save_session_id":"11111111-1111-4111-8111-111111111111","save_sequence":1}`
	serveOpenAPIExchange(t, handler, "updateEpisodeWatchProgress", newOpenAPIJSONRequest(http.MethodPut, progressPath, updateBody), http.StatusOK)

	// The season listing carries the position for the same user, and only for
	// the episode that was played: the other episode of the combined file is
	// its own logical episode.
	listRequest := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/shows/%d/seasons/1/episodes", fixture.ShowID), nil)
	listResponse := serveOpenAPIExchange(t, handler, "getShowSeasonEpisodes", listRequest, http.StatusOK)
	var list struct {
		Data struct {
			Episodes []struct {
				ID          int64           `json:"id"`
				ProgressSec sql.NullFloat64 `json:"progress_sec"`
				DurationSec sql.NullFloat64 `json:"duration_sec"`
				Watched     bool            `json:"watched"`
			} `json:"episodes"`
		} `json:"data"`
	}
	err := json.Unmarshal(listResponse.Body.Bytes(), &list)
	must.NoErr(t, err, "decode season list")
	if len(list.Data.Episodes) != 2 {
		t.Fatalf("episodes = %d, want 2", len(list.Data.Episodes))
	}
	first, second := list.Data.Episodes[0], list.Data.Episodes[1]
	if first.ID != fixture.Episode1 || !first.ProgressSec.Valid || first.ProgressSec.Float64 != 120 || first.DurationSec.Float64 != 7200 || first.Watched {
		t.Fatalf("played episode = %+v, want progress 120/7200 unwatched", first)
	}
	if second.ProgressSec.Valid || second.Watched {
		t.Fatalf("untouched episode = %+v, want no progress", second)
	}

	watchedPath := fmt.Sprintf("/api/shows/episodes/%d/watch-progress/watched", fixture.Episode2)
	watched := serveOpenAPIExchange(t, handler, "setEpisodeWatched", newOpenAPIJSONRequest(http.MethodPut, watchedPath, `{"watched":true}`), http.StatusOK)
	if !strings.Contains(watched.Body.String(), fmt.Sprintf(`"episode_id":%d`, fixture.Episode2)) {
		t.Fatalf("watched response = %s, want the episode id", watched.Body.String())
	}
	row, err := app.Queries.GetShowEpisodeWatchProgress(context.Background(), database.GetShowEpisodeWatchProgressParams{UserID: user.ID, EpisodeID: fixture.Episode2})
	if err != nil || !row.Watched {
		t.Fatalf("watched row = %+v, %v", row, err)
	}
	unwatched := serveOpenAPIExchange(t, handler, "setEpisodeWatched", newOpenAPIJSONRequest(http.MethodPut, watchedPath, `{"watched":false}`), http.StatusOK)
	if !strings.Contains(unwatched.Body.String(), `"watched":false`) {
		t.Fatalf("unwatched response = %s, want watched false", unwatched.Body.String())
	}
	row, err = app.Queries.GetShowEpisodeWatchProgress(context.Background(), database.GetShowEpisodeWatchProgressParams{UserID: user.ID, EpisodeID: fixture.Episode2})
	if err != nil || row.Watched {
		t.Fatalf("row after unwatched = %+v, %v, want watched false", row, err)
	}

	// Another user sees none of it.
	other := createTestUser(t, app, "Other Viewer", "other-viewer@example.com", false)
	otherRequest := httptest.NewRequest(http.MethodGet, progressPath, nil)
	otherRequest.AddCookie(newAuthSessionCookie(t, app, other.ID))
	otherResponse := httptest.NewRecorder()
	app.Router.ServeHTTP(otherResponse, otherRequest)
	if !strings.Contains(otherResponse.Body.String(), `"progress_sec":null`) {
		t.Fatalf("other user's progress = %s, want nulls", otherResponse.Body.String())
	}

	serveOpenAPIExchange(t, handler, "deleteEpisodeWatchProgress", httptest.NewRequest(http.MethodDelete, progressPath, nil), http.StatusOK)
	_, err = app.Queries.GetShowEpisodeWatchProgress(context.Background(), database.GetShowEpisodeWatchProgressParams{UserID: user.ID, EpisodeID: fixture.Episode1})
	if err != sql.ErrNoRows {
		t.Fatalf("progress after delete: err = %v, want no rows", err)
	}
}

func TestEpisodeWatchProgress_CompletionMarksWatchedAndCascades(t *testing.T) {
	app := setupTestApp(t)

	user := createTestUser(t, app, "Completion User", "completion@example.com", false)
	fixture := seedPlaybackEpisode(t, app)
	handler := authenticatedRouter(t, app, user.ID)

	progressPath := fmt.Sprintf("/api/shows/episodes/%d/watch-progress", fixture.Episode1)
	request := newOpenAPIJSONRequest(http.MethodPut, progressPath, `{"progress_sec":7150,"duration_sec":7200,"save_session_id":"11111111-1111-4111-8111-111111111111","save_sequence":1}`)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"watched":true`) {
		t.Fatalf("completion response = %d %s", response.Code, response.Body.String())
	}

	// An unknown episode is a 404 on the write path via the foreign key.
	missing := newOpenAPIJSONRequest(http.MethodPut, "/api/shows/episodes/999999/watch-progress", `{"progress_sec":10,"duration_sec":7200,"save_session_id":"11111111-1111-4111-8111-111111111111","save_sequence":1}`)
	missingResponse := httptest.NewRecorder()
	handler.ServeHTTP(missingResponse, missing)
	must.Status(t, missingResponse, http.StatusNotFound)

	// Deleting the episode's file prunes the episode and its progress row.
	_, err := app.Queries.DeleteMissingShowFile(context.Background(), database.DeleteMissingShowFileParams{ID: fixture.FileID, FilePath: fixture.FilePath})
	must.NoErr(t, err, "delete show file")
	err = app.Queries.PruneShowSeasonEpisodes(context.Background(), fixture.SeasonID)
	must.NoErr(t, err, "prune episodes")
	var remaining int
	err = app.DB.QueryRow(`SELECT COUNT(*) FROM show_episode_watch_progress`).Scan(&remaining)
	if err != nil || remaining != 0 {
		t.Fatalf("progress rows after prune = %d (%v), want 0", remaining, err)
	}
}
