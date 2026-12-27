package main

import (
	"database/sql"
	"errors"
	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"net/http"
)

type moviesLibraryData struct {
	Movies     []database.GetMoviesLibraryAscRow `json:"movies"`
	Total      int64                             `json:"total"`
	Page       int64                             `json:"page"`
	PerPage    int64                             `json:"per_page"`
	TotalPages int64                             `json:"total_pages"`
	Sort       string                            `json:"sort"`
}

// Each row has exactly GetMoviesLibraryAscRow's fields, so it converts to that
// type directly.
type movieLibraryRow interface {
	database.GetMoviesLibraryDescRow |
		database.GetMoviesByGenreAscRow | database.GetMoviesByGenreDescRow |
		database.GetLikedMoviesForUserAscRow | database.GetLikedMoviesForUserDescRow |
		database.GetPlaylistMoviesPaginatedAscRow | database.GetPlaylistMoviesPaginatedDescRow
}

func movieLibraryRows[T movieLibraryRow](rows []T) []database.GetMoviesLibraryAscRow {
	out := make([]database.GetMoviesLibraryAscRow, len(rows))
	for i, row := range rows {
		out[i] = database.GetMoviesLibraryAscRow(row)
	}
	return out
}

func writeMoviesLibrary(w http.ResponseWriter, movies []database.GetMoviesLibraryAscRow, total, page, perPage int64, sort string) {
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: moviesLibraryData{
			Movies:     movies,
			Total:      total,
			Page:       page,
			PerPage:    perPage,
			TotalPages: totalPages(total, perPage),
			Sort:       sort,
		},
	})
}

func (app *Application) GetMoviesLibrary(w http.ResponseWriter, r *http.Request) {
	page, perPage, sortParam := parseLibraryQuery(r)
	ctx := r.Context()

	total, err := app.Queries.GetMoviesCount(ctx)
	if err != nil {
		app.serverError(w, err, "failed to get movies count", "failed to fetch movies count")
		return
	}

	params := database.GetMoviesLibraryAscParams{Limit: perPage, Offset: (page - 1) * perPage}

	var movies []database.GetMoviesLibraryAscRow
	if sortParam == "desc" {
		var rows []database.GetMoviesLibraryDescRow
		rows, err = app.Queries.GetMoviesLibraryDesc(ctx, database.GetMoviesLibraryDescParams(params))
		movies = movieLibraryRows(rows)
	} else {
		movies, err = app.Queries.GetMoviesLibraryAsc(ctx, params)
	}
	if err != nil {
		app.serverError(w, err, "failed to get movies library", "failed to fetch movies")
		return
	}

	writeMoviesLibrary(w, movies, total, page, perPage, sortParam)
}

type movieGenreWithCount struct {
	GenreID      int64          `json:"genre_id"`
	GenreTag     string         `json:"genre_tag"`
	MovieCount   int64          `json:"movie_count"`
	BackdropPath sql.NullString `json:"backdrop_path"`
}

func (app *Application) GetMovieGenresList(w http.ResponseWriter, r *http.Request) {
	rows, err := app.Queries.GetMovieGenresWithCounts(r.Context())
	if err != nil {
		app.serverError(w, err, "failed to get movie genres with counts", "failed to fetch genres")
		return
	}

	candidates := make([][]string, len(rows))
	for i, row := range rows {
		candidates[i], err = decodeImageList(row.BackdropCandidates)
		if err != nil {
			app.serverError(w, err, "failed to decode movie genre backdrops", "failed to fetch genres")
			return
		}
	}

	backdrops := pickGenreBackdrops(candidates)

	genres := make([]movieGenreWithCount, len(rows))
	for i, row := range rows {
		genres[i] = movieGenreWithCount{
			GenreID:      row.GenreID,
			GenreTag:     row.GenreTag,
			MovieCount:   row.MovieCount,
			BackdropPath: backdrops[i],
		}
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"genres": genres}})
}

func (app *Application) GetMoviesByGenreLibrary(w http.ResponseWriter, r *http.Request) {
	genreID, ok := parseIDParam(w, r, "genreId", "invalid genre id")
	if !ok {
		return
	}

	page, perPage, sortParam := parseLibraryQuery(r)
	ctx := r.Context()

	total, err := app.Queries.CountMoviesForGenre(ctx, genreID)
	if err != nil {
		app.serverError(w, err, "failed to count movies for genre", "failed to fetch movies count for genre", "genre_id", genreID)
		return
	}

	params := database.GetMoviesByGenreAscParams{GenreID: genreID, Limit: perPage, Offset: (page - 1) * perPage}

	var movies []database.GetMoviesLibraryAscRow
	if sortParam == "desc" {
		var rows []database.GetMoviesByGenreDescRow
		rows, err = app.Queries.GetMoviesByGenreDesc(ctx, database.GetMoviesByGenreDescParams(params))
		movies = movieLibraryRows(rows)
	} else {
		var rows []database.GetMoviesByGenreAscRow
		rows, err = app.Queries.GetMoviesByGenreAsc(ctx, params)
		movies = movieLibraryRows(rows)
	}
	if err != nil {
		app.serverError(w, err, "failed to get movies by genre", "failed to fetch movies", "genre_id", genreID)
		return
	}

	writeMoviesLibrary(w, movies, total, page, perPage, sortParam)
}

func (app *Application) GetLikedMovies(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	page, perPage, sortParam := parseLibraryQuery(r)
	ctx := r.Context()

	total, err := app.Queries.CountUserLikedMovies(ctx, userID)
	if err != nil {
		app.serverError(w, err, "failed to count liked movies", "failed to fetch liked movies count", "userID", userID)
		return
	}

	params := database.GetLikedMoviesForUserAscParams{UserID: userID, Limit: perPage, Offset: (page - 1) * perPage}

	var movies []database.GetMoviesLibraryAscRow
	if sortParam == "desc" {
		var rows []database.GetLikedMoviesForUserDescRow
		rows, err = app.Queries.GetLikedMoviesForUserDesc(ctx, database.GetLikedMoviesForUserDescParams(params))
		movies = movieLibraryRows(rows)
	} else {
		var rows []database.GetLikedMoviesForUserAscRow
		rows, err = app.Queries.GetLikedMoviesForUserAsc(ctx, params)
		movies = movieLibraryRows(rows)
	}
	if err != nil {
		app.serverError(w, err, "failed to get liked movies", "failed to fetch liked movies", "userID", userID)
		return
	}

	writeMoviesLibrary(w, movies, total, page, perPage, sortParam)
}

func (app *Application) GetMovieLikeStatus(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)
	movieID, ok := parseIDParam(w, r, "id", invalidMovieIDMessage)
	if !ok {
		return
	}

	isLiked, err := app.Queries.IsMovieLiked(r.Context(), database.IsMovieLikedParams{
		UserID:  userID,
		MovieID: movieID,
	})
	if err != nil {
		app.serverError(w, err, "failed to check movie like status", "failed to check like status", "movie_id", movieID)
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"is_liked": isLiked}})
}

func (app *Application) ToggleLikeMovie(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	movieID, ok := parseIDParam(w, r, "id", invalidMovieIDMessage)
	if !ok {
		return
	}

	ctx := r.Context()

	movieOK, err := app.Queries.MovieExists(ctx, movieID)
	if err != nil {
		app.serverError(w, err, "failed to get movie for like toggle", "failed to verify movie exists", "id", movieID)
		return
	}
	if !movieOK {
		helpers.ErrorJSON(w, errors.New(movieNotFoundMessage), http.StatusNotFound)
		return
	}

	isLiked, err := app.toggleLike(ctx,
		func(q *database.Queries) (int64, error) {
			return q.UnlikeMovie(ctx, database.UnlikeMovieParams{UserID: userID, MovieID: movieID})
		},
		func(q *database.Queries) error {
			return q.LikeMovie(ctx, database.LikeMovieParams{UserID: userID, MovieID: movieID})
		},
	)
	if err != nil {
		app.serverError(w, err, "failed to toggle movie like", "failed to update like", "movieID", movieID, "userID", userID)
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{"movie_id": movieID, "is_liked": isLiked},
	})
}

func (app *Application) GetMoviesStats(w http.ResponseWriter, r *http.Request) {
	total, err := app.Queries.GetMoviesCount(r.Context())
	if err != nil {
		app.serverError(w, err, "failed to get movies count", "failed to fetch movies stats")
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{"total_movies": total},
	})
}

func (app *Application) GetLatestMovies(w http.ResponseWriter, r *http.Request) {
	movies, err := app.Queries.GetLatestMovies(r.Context())
	if err != nil {
		app.serverError(w, err, "failed to get latest movies", internalServerErrorMessage)
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"movies": movies}})
}

func (app *Application) StreamMovie(w http.ResponseWriter, r *http.Request) {
	app.serveStreamFile(w, r, mediaKindMovie)
}
