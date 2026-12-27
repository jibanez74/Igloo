package main

import (
	"errors"
	"net/http"
	"strconv"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"

	"github.com/go-chi/chi/v5"
)

// Seasons carry only episode counts; GetShowSeasonEpisodes serves one season at
// a time. Embedding the default season was declined: episodes carry the
// reader's progress, so this response would become per-user.
func (app *Application) GetShowDetails(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r, "id", "invalid show id")
	if !ok {
		return
	}

	ctx := r.Context()

	tx, err := app.beginReadTx(ctx)
	if err != nil {
		app.serverError(w, err, beginTransactionLogMessage, "failed to fetch show from server")
		return
	}
	defer tx.Rollback()

	qtx := app.Queries.WithTx(tx)

	show, err := qtx.GetShowDetails(ctx, id)
	if err != nil {
		app.lookupFailed(w, err, "show not found", "failed to get show", "failed to fetch show from server", "id", id)
		return
	}

	seasons, err := qtx.GetShowSeasonSummaries(ctx, id)
	if err != nil {
		app.serverError(w, err, "failed to get seasons for show", "failed to fetch show seasons from server", "show_id", id)
		return
	}

	cast, err := qtx.GetCastByShowID(ctx, id)
	if err != nil {
		app.serverError(w, err, "failed to get cast for show", "failed to fetch show cast from server", "show_id", id)
		return
	}

	crew, err := qtx.GetCrewByShowID(ctx, id)
	if err != nil {
		app.serverError(w, err, "failed to get crew for show", "failed to fetch show crew from server", "show_id", id)
		return
	}

	creators, err := qtx.GetCreatorsByShowID(ctx, id)
	if err != nil {
		app.serverError(w, err, "failed to get creators for show", "failed to fetch show creators from server", "show_id", id)
		return
	}

	genres, err := qtx.GetGenresByShowID(ctx, id)
	if err != nil {
		app.serverError(w, err, "failed to get genres for show", "failed to fetch show genres from server", "show_id", id)
		return
	}

	networks, err := qtx.GetNetworksByShowID(ctx, id)
	if err != nil {
		app.serverError(w, err, "failed to get networks for show", "failed to fetch show networks from server", "show_id", id)
		return
	}

	productionCompanies, err := qtx.GetProductionCompaniesByShowID(ctx, id)
	if err != nil {
		app.serverError(w, err, "failed to get production companies for show", "failed to fetch show production companies from server",
			"show_id", id)
		return
	}

	extraVideos, err := qtx.GetShowExtraVideos(ctx, id)
	if err != nil {
		app.serverError(w, err, "failed to get extra videos for show", "failed to fetch show extra videos from server",
			"show_id", id)
		return
	}

	_ = tx.Rollback()

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{
			"show":                 show,
			"seasons":              seasons,
			"cast":                 cast,
			"crew":                 crew,
			"creators":             creators,
			"genres":               genres,
			"networks":             networks,
			"production_companies": productionCompanies,
			"extra_videos":         extraVideos,
		},
	})
}

// Specials are season zero: only a negative or unparsable number is rejected.
func (app *Application) GetShowSeasonEpisodes(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	id, ok := parseIDParam(w, r, "id", "invalid show id")
	if !ok {
		return
	}

	seasonParam := chi.URLParam(r, "seasonNumber")
	seasonNumber, err := strconv.ParseInt(seasonParam, 10, 64)
	if err != nil || seasonNumber < 0 {
		helpers.ErrorJSON(w, errors.New("invalid season number"), http.StatusBadRequest)
		return
	}

	ctx := r.Context()

	tx, err := app.beginReadTx(ctx)
	if err != nil {
		app.serverError(w, err, beginTransactionLogMessage, "failed to fetch season from server")
		return
	}
	defer tx.Rollback()

	qtx := app.Queries.WithTx(tx)

	season, err := qtx.GetShowSeasonSummaryByNumber(ctx, database.GetShowSeasonSummaryByNumberParams{
		ShowID:       id,
		SeasonNumber: seasonNumber,
	})
	if err != nil {
		app.lookupFailed(w, err, "season not found", "failed to get season", "failed to fetch season from server", "show_id", id, "season_number", seasonNumber)
		return
	}

	episodes, err := qtx.GetShowEpisodesBySeasonNumber(ctx, database.GetShowEpisodesBySeasonNumberParams{
		UserID:       userID,
		ShowID:       id,
		SeasonNumber: seasonNumber,
	})
	if err != nil {
		app.serverError(w, err, "failed to get episodes for season", "failed to fetch season episodes from server",
			"show_id", id, "season_number", seasonNumber)
		return
	}

	_ = tx.Rollback()

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{"season": season, "episodes": episodes},
	})
}
