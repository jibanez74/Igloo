package main

import (
	"net/http"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

// The first two come from the mediaRef helpers in playback_source.go because
// the playback routes answer the same conditions and the REST routes must not
// word them differently.
var (
	movieNotFoundMessage  = mediaKindMovie.notFoundMessage()
	invalidMovieIDMessage = invalidMediaIDMessage(mediaKindMovie)
)

const (
	getMovieLogMessage = "failed to get movie"
	fetchMovieMessage  = "failed to fetch movie from server"
)

func (app *Application) GetMovieDetails(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r, "id", invalidMovieIDMessage)
	if !ok {
		return
	}

	ctx := r.Context()

	tx, err := app.beginReadTx(ctx)
	if err != nil {
		app.serverError(w, err, beginTransactionLogMessage, fetchMovieMessage)
		return
	}
	defer tx.Rollback()

	qtx := app.Queries.WithTx(tx)

	movie, err := qtx.GetMovieDetails(ctx, id)
	if err != nil {
		app.lookupFailed(w, err, movieNotFoundMessage, getMovieLogMessage, fetchMovieMessage, "id", id)
		return
	}

	cast, err := qtx.GetCastByMovieID(ctx, id)
	if err != nil {
		app.serverError(w, err, "failed to get cast for movie", "failed to fetch movie cast from server", "movie_id", id)
		return
	}

	crew, err := qtx.GetCrewByMovieID(ctx, id)
	if err != nil {
		app.serverError(w, err, "failed to get crew for movie", "failed to fetch movie crew from server", "movie_id", id)
		return
	}

	genres, err := qtx.GetGenresByMovieID(ctx, id)
	if err != nil {
		app.serverError(w, err, "failed to get genres for movie", "failed to fetch movie genres from server", "movie_id", id)
		return
	}

	productionCompanies, err := qtx.GetProductionCompaniesByMovieID(ctx, id)
	if err != nil {
		app.serverError(w, err, "failed to get production companies for movie", "failed to fetch movie production companies from server",
			"movie_id", id)
		return
	}

	extraVideos, err := qtx.GetMovieExtraVideos(ctx, id)
	if err != nil {
		app.serverError(w, err, "failed to get extra videos for movie", "failed to fetch movie extra videos from server",
			"movie_id", id)
		return
	}

	_ = tx.Rollback()

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{
			"movie":                movie,
			"cast":                 cast,
			"crew":                 crew,
			"genres":               genres,
			"production_companies": productionCompanies,
			"extra_videos":         extraVideos,
		},
	})
}

func (app *Application) GetMovieTechnicalDetails(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r, "id", invalidMovieIDMessage)
	if !ok {
		return
	}

	ctx := r.Context()

	tx, err := app.beginReadTx(ctx)
	if err != nil {
		app.serverError(w, err, beginTransactionLogMessage, fetchTechnicalDetailsMessage)
		return
	}
	defer tx.Rollback()

	qtx := app.Queries.WithTx(tx)

	movie, err := qtx.GetMovieByID(ctx, id)
	if err != nil {
		app.lookupFailed(w, err, movieNotFoundMessage, getMovieLogMessage, fetchTechnicalDetailsMessage, "id", id)
		return
	}

	videoStreams, err := qtx.GetVideoStreamsByMovieID(ctx, id)
	if err != nil {
		app.serverError(w, err, "failed to get video streams", "failed to fetch video streams", "movie_id", id)
		return
	}

	audioStreams, err := qtx.GetAudioStreamsByMovieID(ctx, id)
	if err != nil {
		app.serverError(w, err, "failed to get audio streams", "failed to fetch audio streams", "movie_id", id)
		return
	}

	subtitles, err := qtx.GetSubtitlesByMovieID(ctx, id)
	if err != nil {
		app.serverError(w, err, getSubtitlesLogMessage, fetchSubtitlesMessage, "movie_id", id)
		return
	}

	chapters, err := qtx.GetChaptersByMovieID(ctx, id)
	if err != nil {
		app.serverError(w, err, "failed to get chapters", "failed to fetch chapters", "movie_id", id)
		return
	}

	normalizedChapters := normalizeChaptersStartTimes(chapters, movie.Duration.Float64)
	app.logNormalizedChapterStartTimes(movie, chapters, normalizedChapters)
	chapters = normalizedChapters

	_ = tx.Rollback()

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{
			"movie": map[string]any{
				"file_name": movie.FileName,
				"size":      movie.Size,
				"container": movie.Container,
				// Must match what the watch-room handler validates against.
				"mime_type": videoContentType(movie.Container, movie.MimeType),
				"run_time":  movie.RunTime,
				"duration":  movie.Duration,
			},
			"video_streams": videoStreams,
			"audio_streams": audioStreams,
			"subtitles":     subtitles,
			"chapters":      chapters,
		},
	})
}

func (app *Application) logNormalizedChapterStartTimes(
	movie database.Movie,
	original []database.Chapter,
	normalized []database.Chapter,
) {
	count := min(len(original), len(normalized))
	for i := 0; i < count; i++ {
		if original[i].StartTime == normalized[i].StartTime {
			continue
		}

		app.Logger.Debug(
			"normalized chapter start time",
			"movie_id", movie.ID,
			"movie_title", movie.Title,
			"chapter_id", normalized[i].ID,
			"chapter_index", i,
			"original_start_time", original[i].StartTime,
			"normalized_start_time", normalized[i].StartTime,
		)
	}
}
