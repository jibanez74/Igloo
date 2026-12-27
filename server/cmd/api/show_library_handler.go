package main

import (
	"database/sql"
	"net/http"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

func (app *Application) GetLatestShows(w http.ResponseWriter, r *http.Request) {
	shows, err := app.Queries.GetLatestShows(r.Context())
	if err != nil {
		app.serverError(w, err, "failed to get latest shows", "failed to fetch latest shows")
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"shows": shows}})
}

type showsLibraryData struct {
	Shows      []database.GetShowsLibraryAscRow `json:"shows"`
	Total      int64                            `json:"total"`
	Page       int64                            `json:"page"`
	PerPage    int64                            `json:"per_page"`
	TotalPages int64                            `json:"total_pages"`
	Sort       string                           `json:"sort"`
}

type showsStatsData struct {
	TotalShows    int64 `json:"total_shows"`
	TotalSeasons  int64 `json:"total_seasons"`
	TotalEpisodes int64 `json:"total_episodes"`
}

// Each has exactly GetShowsLibraryAscRow's fields, so it converts directly.
type showLibraryRow interface {
	database.GetShowsLibraryDescRow | database.GetShowsByGenreAscRow | database.GetShowsByGenreDescRow
}

func showLibraryRows[T showLibraryRow](rows []T) []database.GetShowsLibraryAscRow {
	out := make([]database.GetShowsLibraryAscRow, len(rows))
	for i, row := range rows {
		out[i] = database.GetShowsLibraryAscRow(row)
	}
	return out
}

func writeShowsLibrary(w http.ResponseWriter, shows []database.GetShowsLibraryAscRow, total, page, perPage int64, sort string) {
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: showsLibraryData{
			Shows:      shows,
			Total:      total,
			Page:       page,
			PerPage:    perPage,
			TotalPages: totalPages(total, perPage),
			Sort:       sort,
		},
	})
}

func (app *Application) GetShowsLibrary(w http.ResponseWriter, r *http.Request) {
	page, perPage, sortParam := parseLibraryQuery(r)
	ctx := r.Context()

	total, err := app.Queries.GetShowsCount(ctx)
	if err != nil {
		app.serverError(w, err, "failed to get shows count", "failed to fetch shows count")
		return
	}

	params := database.GetShowsLibraryAscParams{Limit: perPage, Offset: (page - 1) * perPage}

	var shows []database.GetShowsLibraryAscRow
	if sortParam == "desc" {
		var rows []database.GetShowsLibraryDescRow
		rows, err = app.Queries.GetShowsLibraryDesc(ctx, database.GetShowsLibraryDescParams(params))
		shows = showLibraryRows(rows)
	} else {
		shows, err = app.Queries.GetShowsLibraryAsc(ctx, params)
	}
	if err != nil {
		app.serverError(w, err, "failed to get shows library", "failed to fetch shows")
		return
	}

	writeShowsLibrary(w, shows, total, page, perPage, sortParam)
}

func (app *Application) GetShowsStats(w http.ResponseWriter, r *http.Request) {
	counts, err := app.Queries.GetShowsLibraryCounts(r.Context())
	if err != nil {
		app.serverError(w, err, "failed to get shows library counts", "failed to fetch shows stats")
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: showsStatsData{
			TotalShows:    counts.ShowsCount,
			TotalSeasons:  counts.SeasonsCount,
			TotalEpisodes: counts.EpisodesCount,
		},
	})
}

type showGenreWithCount struct {
	GenreID      int64          `json:"genre_id"`
	GenreTag     string         `json:"genre_tag"`
	ShowCount    int64          `json:"show_count"`
	BackdropPath sql.NullString `json:"backdrop_path"`
}

func (app *Application) GetShowGenresList(w http.ResponseWriter, r *http.Request) {
	rows, err := app.Queries.GetShowGenresWithCounts(r.Context())
	if err != nil {
		app.serverError(w, err, "failed to get show genres with counts", "failed to fetch genres")
		return
	}

	candidates := make([][]string, len(rows))
	for i, row := range rows {
		candidates[i], err = decodeImageList(row.BackdropCandidates)
		if err != nil {
			app.serverError(w, err, "failed to decode show genre backdrops", "failed to fetch genres")
			return
		}
	}

	backdrops := pickGenreBackdrops(candidates)

	genres := make([]showGenreWithCount, len(rows))
	for i, row := range rows {
		genres[i] = showGenreWithCount{
			GenreID:      row.GenreID,
			GenreTag:     row.GenreTag,
			ShowCount:    row.ShowCount,
			BackdropPath: backdrops[i],
		}
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"genres": genres}})
}

func (app *Application) GetShowsByGenreLibrary(w http.ResponseWriter, r *http.Request) {
	genreID, ok := parseIDParam(w, r, "genreId", "invalid genre id")
	if !ok {
		return
	}

	page, perPage, sortParam := parseLibraryQuery(r)
	ctx := r.Context()

	total, err := app.Queries.CountShowsForGenre(ctx, genreID)
	if err != nil {
		app.serverError(w, err, "failed to count shows for genre", "failed to fetch shows count for genre", "genre_id", genreID)
		return
	}

	params := database.GetShowsByGenreAscParams{GenreID: genreID, Limit: perPage, Offset: (page - 1) * perPage}

	var shows []database.GetShowsLibraryAscRow
	if sortParam == "desc" {
		var rows []database.GetShowsByGenreDescRow
		rows, err = app.Queries.GetShowsByGenreDesc(ctx, database.GetShowsByGenreDescParams(params))
		shows = showLibraryRows(rows)
	} else {
		var rows []database.GetShowsByGenreAscRow
		rows, err = app.Queries.GetShowsByGenreAsc(ctx, params)
		shows = showLibraryRows(rows)
	}
	if err != nil {
		app.serverError(w, err, "failed to get shows by genre", "failed to fetch shows", "genre_id", genreID)
		return
	}

	writeShowsLibrary(w, shows, total, page, perPage, sortParam)
}
