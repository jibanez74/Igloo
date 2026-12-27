package main

import (
	"database/sql"
	"encoding/hex"
	"errors"
	"math"
	"net/http"
	"strings"

	"igloo/cmd/internal/helpers"

	"github.com/go-chi/chi/v5"
)

// A save at or past this share of the runtime marks the item watched; the web and
// TV clients carry the same ratio.
const watchCompletionThreshold = 0.95

type updateWatchProgressRequest struct {
	ProgressSec   *float64 `json:"progress_sec"`
	DurationSec   *float64 `json:"duration_sec"`
	SaveSessionID *string  `json:"save_session_id"`
	SaveSequence  *int64   `json:"save_sequence"`
}

func validUUID(value string) bool {
	if len(value) != 36 || value[8] != '-' || value[13] != '-' || value[18] != '-' || value[23] != '-' {
		return false
	}

	hexValue := strings.ReplaceAll(value, "-", "")
	_, err := hex.DecodeString(hexValue)
	return err == nil
}

type setWatchedRequest struct {
	Watched *bool `json:"watched"`
}

type watchProgressResponse struct {
	ProgressSec *float64 `json:"progress_sec"`
	DurationSec *float64 `json:"duration_sec"`
	Watched     bool     `json:"watched"`
	UpdatedAt   *string  `json:"updated_at"`
}

// The media foreign key rejects an unknown row, so writes skip an existence
// pre-check and only a failure probes it, to tell 404 from 500. Delete cannot trip
// a foreign key, so it keeps its pre-check.
func (app *Application) rejectWatchProgressWrite(w http.ResponseWriter, r *http.Request, store watchProgressStore, writeErr error, media mediaRef, logMessage, userMessage string) {
	exists, existsErr := store.exists(r.Context(), media.ID)
	if existsErr == nil && !exists {
		helpers.ErrorJSON(w, errors.New(media.notFoundMessage()), http.StatusNotFound)
		return
	}

	app.serverError(w, writeErr, logMessage, userMessage, "media", media.String())
}

func watchProgressToResponse(row watchProgressRow) watchProgressResponse {
	return watchProgressResponse{
		ProgressSec: &row.ProgressSec,
		DurationSec: &row.DurationSec,
		Watched:     row.Watched,
		UpdatedAt:   &row.UpdatedAt,
	}
}

func (app *Application) GetMovieWatchProgress(w http.ResponseWriter, r *http.Request) {
	app.getWatchProgress(w, r, mediaKindMovie)
}

func (app *Application) GetEpisodeWatchProgress(w http.ResponseWriter, r *http.Request) {
	app.getWatchProgress(w, r, mediaKindEpisode)
}

func (app *Application) getWatchProgress(w http.ResponseWriter, r *http.Request, kind mediaKind) {
	userID := app.userIDFromRequest(r)

	media, err := parseMediaID(chi.URLParam(r, "id"), kind)
	if err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return
	}
	store := app.watchProgressStoreFor(kind)

	// The media foreign key cascades, so a found row answers alone; probe existence
	// only on a miss, to tell 404 from not started.
	row, err := store.get(r.Context(), userID, media.ID)
	if err == nil {
		helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: watchProgressToResponse(row)})
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		app.serverError(w, err, "failed to get watch progress", "failed to fetch watch progress",
			"media", media.String(), "user_id", userID)
		return
	}

	exists, err := store.exists(r.Context(), media.ID)
	if err != nil {
		app.serverError(w, err, "failed to verify media exists for watch progress", "failed to fetch watch progress",
			"media", media.String())
		return
	}
	if !exists {
		helpers.ErrorJSON(w, errors.New(media.notFoundMessage()), http.StatusNotFound)
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: watchProgressResponse{}})
}

func (app *Application) UpdateMovieWatchProgress(w http.ResponseWriter, r *http.Request) {
	app.updateWatchProgress(w, r, mediaKindMovie)
}

func (app *Application) UpdateEpisodeWatchProgress(w http.ResponseWriter, r *http.Request) {
	app.updateWatchProgress(w, r, mediaKindEpisode)
}

func (app *Application) updateWatchProgress(w http.ResponseWriter, r *http.Request, kind mediaKind) {
	userID := app.userIDFromRequest(r)

	media, err := parseMediaID(chi.URLParam(r, "id"), kind)
	if err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return
	}
	store := app.watchProgressStoreFor(kind)

	var req updateWatchProgressRequest
	ok := readRequestJSON(w, r, &req)
	if !ok {
		return
	}

	if req.ProgressSec == nil {
		helpers.ErrorJSON(w, errors.New("progress_sec is required"), http.StatusBadRequest)
		return
	}
	if req.DurationSec == nil {
		helpers.ErrorJSON(w, errors.New("duration_sec is required"), http.StatusBadRequest)
		return
	}
	if req.SaveSessionID == nil {
		helpers.ErrorJSON(w, errors.New("save_session_id is required"), http.StatusBadRequest)
		return
	}
	if !validUUID(*req.SaveSessionID) {
		helpers.ErrorJSON(w, errors.New("save_session_id must be a valid UUID"), http.StatusBadRequest)
		return
	}
	if req.SaveSequence == nil {
		helpers.ErrorJSON(w, errors.New("save_sequence is required"), http.StatusBadRequest)
		return
	}
	if *req.SaveSequence <= 0 {
		helpers.ErrorJSON(w, errors.New("save_sequence must be greater than 0"), http.StatusBadRequest)
		return
	}

	progressVal := *req.ProgressSec
	durationVal := *req.DurationSec

	if math.IsNaN(progressVal) || math.IsNaN(durationVal) || math.IsInf(progressVal, 0) || math.IsInf(durationVal, 0) {
		helpers.ErrorJSON(w, errors.New("progress and duration must be finite numbers"), http.StatusBadRequest)
		return
	}
	if durationVal <= 0 {
		helpers.ErrorJSON(w, errors.New("duration_sec must be greater than 0"), http.StatusBadRequest)
		return
	}

	write := watchProgressWrite{
		UserID:        userID,
		MediaID:       media.ID,
		ProgressSec:   min(max(progressVal, 0), durationVal),
		DurationSec:   durationVal,
		SaveSessionID: *req.SaveSessionID,
		SaveSequence:  *req.SaveSequence,
	}

	if write.ProgressSec/write.DurationSec >= watchCompletionThreshold {
		err = store.markWatchedFromProgress(r.Context(), write)
		if err != nil {
			app.rejectWatchProgressWrite(w, r, store, err, media,
				"failed to mark media watched from progress update", "failed to update watch progress")
			return
		}

		helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"watched": true}})
		return
	}

	err = store.upsert(r.Context(), write)
	if err != nil {
		app.rejectWatchProgressWrite(w, r, store, err, media,
			"failed to upsert watch progress", "failed to update watch progress")
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"watched": false}})
}

func (app *Application) DeleteMovieWatchProgress(w http.ResponseWriter, r *http.Request) {
	app.deleteWatchProgress(w, r, mediaKindMovie)
}

func (app *Application) DeleteEpisodeWatchProgress(w http.ResponseWriter, r *http.Request) {
	app.deleteWatchProgress(w, r, mediaKindEpisode)
}

func (app *Application) deleteWatchProgress(w http.ResponseWriter, r *http.Request, kind mediaKind) {
	userID := app.userIDFromRequest(r)

	media, err := parseMediaID(chi.URLParam(r, "id"), kind)
	if err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return
	}
	store := app.watchProgressStoreFor(kind)

	exists, err := store.exists(r.Context(), media.ID)
	if err != nil {
		app.serverError(w, err, "failed to verify media exists for watch progress delete", "failed to clear watch progress",
			"media", media.String())
		return
	}
	if !exists {
		helpers.ErrorJSON(w, errors.New(media.notFoundMessage()), http.StatusNotFound)
		return
	}

	err = store.remove(r.Context(), userID, media.ID)
	if err != nil {
		app.serverError(w, err, "failed to delete watch progress", "failed to clear watch progress",
			"media", media.String(), "user_id", userID)
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"cleared": true}})
}

func (app *Application) SetMovieWatched(w http.ResponseWriter, r *http.Request) {
	app.setWatched(w, r, mediaKindMovie)
}

func (app *Application) SetEpisodeWatched(w http.ResponseWriter, r *http.Request) {
	app.setWatched(w, r, mediaKindEpisode)
}

func (app *Application) setWatched(w http.ResponseWriter, r *http.Request, kind mediaKind) {
	userID := app.userIDFromRequest(r)

	media, err := parseMediaID(chi.URLParam(r, "id"), kind)
	if err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return
	}
	store := app.watchProgressStoreFor(kind)

	var req setWatchedRequest
	ok := readRequestJSON(w, r, &req)
	if !ok {
		return
	}

	if req.Watched == nil {
		helpers.ErrorJSON(w, errors.New("watched is required"), http.StatusBadRequest)
		return
	}

	watched := *req.Watched

	mark, logMessage := store.markUnwatched, "failed to mark media unwatched"
	if watched {
		mark, logMessage = store.markWatched, "failed to mark media watched"
	}
	err = mark(r.Context(), userID, media.ID)
	if err != nil {
		app.rejectWatchProgressWrite(w, r, store, err, media, logMessage, "failed to update watched status")
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{string(kind) + "_id": media.ID, "watched": watched},
	})
}
