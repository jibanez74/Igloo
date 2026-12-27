package main

import (
	"context"
	"errors"
	"net/http"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

func (app *Application) GetMusicStats(w http.ResponseWriter, r *http.Request) {
	counts, err := app.Queries.GetMusicLibraryCounts(r.Context())
	if err != nil {
		app.serverError(w, err, "failed to get music library counts", "failed to fetch music stats")
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{
			"total_albums":    counts.AlbumsCount,
			"total_tracks":    counts.TracksCount,
			"total_musicians": counts.MusiciansCount,
		},
	})
}

// Bounds the listening totals, which SQLite would otherwise turn into a float
// once they pass an int64.
const maxPlayDurationSeconds = 24 * 60 * 60

type RecordPlayEventRequest struct {
	TrackID        int64 `json:"track_id"`
	DurationPlayed int64 `json:"duration_played"`
}

func (app *Application) RecordPlayEvent(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	var req RecordPlayEventRequest
	ok := readRequestJSON(w, r, &req)
	if !ok {
		return
	}

	if req.TrackID <= 0 {
		helpers.ErrorJSON(w, errors.New("track_id is required"), http.StatusBadRequest)
		return
	}
	if req.DurationPlayed < 0 {
		helpers.ErrorJSON(w, errors.New("duration_played must be nonnegative"), http.StatusBadRequest)
		return
	}
	if req.DurationPlayed > maxPlayDurationSeconds {
		helpers.ErrorJSON(w, errors.New("duration_played must be at most 86400"), http.StatusBadRequest)
		return
	}

	ctx := r.Context()

	// The play event and the aggregate stats are one fact, so they commit together.
	// The track_id foreign key replaces a TrackExists pre-check: probe only after
	// the insert fails, to tell 404 from 500.
	err := app.recordTrackPlay(ctx, userID, req)
	if err != nil {
		trackOK, existsErr := app.Queries.TrackExists(ctx, req.TrackID)
		if existsErr == nil && !trackOK {
			helpers.ErrorJSON(w, errors.New(trackNotFoundMessage), http.StatusNotFound)
			return
		}
		app.serverError(w, err, "failed to record play event", "failed to record play event",
			"track_id", req.TrackID, "user_id", userID)
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"recorded": true}})
}

func (app *Application) recordTrackPlay(ctx context.Context, userID int64, req RecordPlayEventRequest) error {
	return app.inTx(ctx, func(qtx *database.Queries) error {
		err := qtx.RecordPlayEvent(ctx, database.RecordPlayEventParams{
			UserID:         userID,
			TrackID:        req.TrackID,
			DurationPlayed: req.DurationPlayed,
		})
		if err != nil {
			return err
		}
		return qtx.UpsertUserTrackStats(ctx, database.UpsertUserTrackStatsParams{
			UserID:          userID,
			TrackID:         req.TrackID,
			TotalTimePlayed: req.DurationPlayed,
		})
	})
}

func (app *Application) GetUserListeningStats(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	stats, err := app.Queries.GetUserListeningStats(r.Context(), userID)
	if err != nil {
		app.serverError(w, err, "failed to get listening stats", "failed to fetch listening stats")
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{
			"total_plays":          stats.TotalPlays,
			"total_time_listened":  stats.TotalTimeListened,
			"unique_tracks_played": stats.UniqueTracksPlayed,
			"liked_tracks_count":   stats.LikedTracksCount,
		},
	})
}

func (app *Application) GetUserTopTracks(w http.ResponseWriter, r *http.Request) {
	app.writeUserStatsPage(w, r, "tracks", "top tracks", 20, 100, func(ctx context.Context, userID, limit, offset int64) (any, error) {
		return app.Queries.GetUserTopTracks(ctx, database.GetUserTopTracksParams{UserID: userID, Limit: limit, Offset: offset})
	})
}

func (app *Application) GetUserTopMusicians(w http.ResponseWriter, r *http.Request) {
	app.writeUserStatsPage(w, r, "musicians", "top musicians", 10, 50, func(ctx context.Context, userID, limit, offset int64) (any, error) {
		return app.Queries.GetUserTopMusicians(ctx, database.GetUserTopMusiciansParams{UserID: userID, Limit: limit, Offset: offset})
	})
}

func (app *Application) GetUserTopGenres(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	limit := min(positiveQueryInt(r, "limit", 10), 20)

	genres, err := app.Queries.GetUserTopGenres(r.Context(), database.GetUserTopGenresParams{
		UserID: userID,
		Limit:  limit,
	})
	if err != nil {
		app.serverError(w, err, "failed to get top genres", "failed to fetch top genres")
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{"genres": genres, "limit": limit},
	})
}

func (app *Application) GetUserTopAlbums(w http.ResponseWriter, r *http.Request) {
	app.writeUserStatsPage(w, r, "albums", "top albums", 10, 50, func(ctx context.Context, userID, limit, offset int64) (any, error) {
		return app.Queries.GetUserTopAlbums(ctx, database.GetUserTopAlbumsParams{UserID: userID, Limit: limit, Offset: offset})
	})
}

func (app *Application) GetUserRecentlyPlayed(w http.ResponseWriter, r *http.Request) {
	app.writeUserStatsPage(w, r, "tracks", "recently played", 20, 50, func(ctx context.Context, userID, limit, offset int64) (any, error) {
		return app.Queries.GetUserRecentlyPlayed(ctx, database.GetUserRecentlyPlayedParams{UserID: userID, Limit: limit, Offset: offset})
	})
}

func (app *Application) writeUserStatsPage(w http.ResponseWriter, r *http.Request, key, noun string, defaultLimit, maxLimit int64, fetch func(ctx context.Context, userID, limit, offset int64) (any, error)) {
	limit, offset := parseLimitOffsetParams(r, defaultLimit, maxLimit)
	rows, err := fetch(r.Context(), app.userIDFromRequest(r), limit, offset)
	if err != nil {
		app.serverError(w, err, "failed to get "+noun, "failed to fetch "+noun)
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{key: rows, "limit": limit, "offset": offset},
	})
}
