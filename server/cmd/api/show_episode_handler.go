package main

import (
	"database/sql"
	"errors"
	"net/http"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"

	"github.com/go-chi/chi/v5"
)

func (app *Application) GetShowEpisode(w http.ResponseWriter, r *http.Request) {
	media, err := parseMediaID(chi.URLParam(r, "id"), mediaKindEpisode)
	if err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return
	}

	row, err := app.Queries.GetShowEpisodePlaybackDetails(r.Context(), media.ID)
	if err != nil {
		app.lookupFailed(w, err, media.notFoundMessage(), "failed to get episode", "failed to fetch episode from server", "media", media.String())
		return
	}

	// Carries the caller's progress, which decides where the player resumes it;
	// nil after the show's last episode.
	var nextEpisode any
	next, err := app.Queries.GetShowNextEpisode(r.Context(), database.GetShowNextEpisodeParams{
		UserID:    app.userIDFromRequest(r),
		EpisodeID: media.ID,
	})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		app.serverError(w, err, "failed to get next episode", "failed to fetch episode from server", "media", media.String())
		return
	}
	if err == nil {
		nextEpisode = next
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{
			"show": map[string]any{
				"id":            row.ShowID,
				"name":          row.ShowName,
				"poster_path":   row.ShowPosterPath,
				"backdrop_path": row.ShowBackdropPath,
			},
			"next_episode": nextEpisode,
			"season": map[string]any{
				"season_number": row.SeasonNumber,
				"name":          row.SeasonName,
			},
			"episode": map[string]any{
				"id":             row.ID,
				"episode_number": row.EpisodeNumber,
				"name":           row.Name,
				"overview":       row.Overview,
				"air_date":       row.AirDate,
				"still_path":     row.StillPath,
				"tmdb_runtime":   row.TmdbRuntime,
				"vote_average":   row.VoteAverage,
				"vote_count":     row.VoteCount,
			},
		},
	})
}

type showChapterResponse struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	StartTime int64  `json:"start_time"`
	FileID    int64  `json:"file_id"`
}

// Keyed by file_id: a combined file answers identically for every episode it
// backs.
func (app *Application) GetShowEpisodeTechnicalDetails(w http.ResponseWriter, r *http.Request) {
	media, err := parseMediaID(chi.URLParam(r, "id"), mediaKindEpisode)
	if err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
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

	file, err := qtx.GetShowFileForEpisode(ctx, media.ID)
	if err != nil {
		app.lookupFailed(w, err, media.notFoundMessage(), "failed to get episode file", fetchTechnicalDetailsMessage, "media", media.String())
		return
	}

	videoStreams, err := qtx.GetShowVideoStreamsByFileID(ctx, file.ID)
	if err != nil {
		app.serverError(w, err, "failed to get video streams", "failed to fetch video streams",
			"media", media.String(), "file_id", file.ID)
		return
	}

	audioStreams, err := qtx.GetShowAudioStreamsByFileID(ctx, file.ID)
	if err != nil {
		app.serverError(w, err, "failed to get audio streams", "failed to fetch audio streams",
			"media", media.String(), "file_id", file.ID)
		return
	}

	subtitles, err := qtx.GetShowSubtitlesByFileID(ctx, file.ID)
	if err != nil {
		app.serverError(w, err, getSubtitlesLogMessage, fetchSubtitlesMessage, "media", media.String(), "file_id", file.ID)
		return
	}

	chapters, err := qtx.GetShowChaptersByFileID(ctx, file.ID)
	if err != nil {
		app.serverError(w, err, "failed to get chapters", "failed to fetch chapters", "media", media.String(), "file_id", file.ID)
		return
	}

	durationSec := 0.0
	if file.Duration.Valid {
		durationSec = file.Duration.Float64
	}
	normalizedChapters := make([]showChapterResponse, len(chapters))
	for i, chapter := range chapters {
		normalizedChapters[i] = showChapterResponse{
			ID:        chapter.ID,
			Title:     chapter.Title,
			StartTime: normalizeChapterStartTimeSeconds(chapter.StartTime, durationSec),
			FileID:    chapter.FileID,
		}
	}

	_ = tx.Rollback()

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{
			"file": map[string]any{
				"file_name": file.FileName,
				"size":      file.Size,
				"container": file.Container,
				// The value the client's direct-play container gate reads.
				"mime_type": videoContentType(file.Container, file.MimeType),
				"duration":  file.Duration,
			},
			"video_streams": videoStreams,
			"audio_streams": audioStreams,
			"subtitles":     subtitles,
			"chapters":      normalizedChapters,
		},
	})
}
