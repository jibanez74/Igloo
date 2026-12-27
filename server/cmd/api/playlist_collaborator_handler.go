package main

import (
	"errors"
	"net/http"
	"strings"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

func (app *Application) GetPlaylistCollaborators(w http.ResponseWriter, r *http.Request) {
	app.getPlaylistCollaborators(w, r, playlistContentTypeTrack)
}

func (app *Application) GetMoviePlaylistCollaborators(w http.ResponseWriter, r *http.Request) {
	app.getPlaylistCollaborators(w, r, playlistContentTypeMovie)
}

func (app *Application) getPlaylistCollaborators(
	w http.ResponseWriter,
	r *http.Request,
	contentType string,
) {
	userID := app.userIDFromRequest(r)

	playlistId, ok := parseIDParam(w, r, "id", invalidPlaylistIDMessage)
	if !ok {
		return
	}

	_, _, ok = app.authorizePlaylist(w, r, playlistId, userID, contentType, PermissionOwner, "only the playlist owner can view collaborators", "failed to fetch collaborators")
	if !ok {
		return
	}

	collaborators, err := app.Queries.GetPlaylistCollaborators(r.Context(), playlistId)
	if err != nil {
		app.serverError(w, err, "failed to get collaborators", "failed to fetch collaborators")
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"collaborators": collaborators}})
}

type AddCollaboratorRequest struct {
	UserId  int64 `json:"user_id"`
	CanEdit bool  `json:"can_edit"`
}

func (app *Application) AddCollaborator(w http.ResponseWriter, r *http.Request) {
	app.addCollaborator(w, r, playlistContentTypeTrack)
}

func (app *Application) AddMoviePlaylistCollaborator(w http.ResponseWriter, r *http.Request) {
	app.addCollaborator(w, r, playlistContentTypeMovie)
}

func (app *Application) addCollaborator(
	w http.ResponseWriter,
	r *http.Request,
	contentType string,
) {
	userID := app.userIDFromRequest(r)

	playlistId, ok := parseIDParam(w, r, "id", invalidPlaylistIDMessage)
	if !ok {
		return
	}

	_, _, ok = app.authorizePlaylist(w, r, playlistId, userID, contentType, PermissionOwner, "only the playlist owner can add collaborators", "failed to add collaborator")
	if !ok {
		return
	}

	var req AddCollaboratorRequest
	ok = readRequestJSON(w, r, &req)
	if !ok {
		return
	}

	// A missing user_id decodes to 0; that is a bad request.
	if req.UserId < 1 {
		helpers.ErrorJSON(w, errors.New("user_id is required"), http.StatusBadRequest)
		return
	}

	if req.UserId == userID {
		helpers.ErrorJSON(w, errors.New("you cannot add yourself as a collaborator"), http.StatusBadRequest)
		return
	}

	userOK, err := app.Queries.UserExists(r.Context(), req.UserId)
	if err != nil {
		app.serverError(w, err, "failed to verify user", "failed to add collaborator")
		return
	}
	if !userOK {
		helpers.ErrorJSON(w, errors.New(userNotFoundMessage), http.StatusNotFound)
		return
	}

	collaborator, err := app.Queries.AddCollaborator(r.Context(), database.AddCollaboratorParams{
		PlaylistID: playlistId,
		UserID:     req.UserId,
		CanEdit:    req.CanEdit,
	})
	if err != nil {
		if strings.Contains(err.Error(), uniqueConstraintErrorFragment) {
			helpers.ErrorJSON(w, errors.New("that user is already a collaborator on this playlist"), http.StatusConflict)
			return
		}
		app.serverError(w, err, "failed to add collaborator", "failed to add collaborator")
		return
	}

	app.Logger.Info("collaborator added", "playlist_id", playlistId, "user_id", req.UserId)

	helpers.WriteJSON(w, http.StatusCreated, helpers.JSONResponse{
		Message: "Collaborator added successfully",
		Data:    map[string]any{"collaborator": collaborator},
	})
}

func (app *Application) RemoveCollaborator(w http.ResponseWriter, r *http.Request) {
	app.removeCollaborator(w, r, playlistContentTypeTrack)
}

func (app *Application) RemoveMoviePlaylistCollaborator(w http.ResponseWriter, r *http.Request) {
	app.removeCollaborator(w, r, playlistContentTypeMovie)
}

func (app *Application) removeCollaborator(
	w http.ResponseWriter,
	r *http.Request,
	contentType string,
) {
	userID := app.userIDFromRequest(r)

	playlistId, ok := parseIDParam(w, r, "id", invalidPlaylistIDMessage)
	if !ok {
		return
	}

	collaboratorId, ok := parseIDParam(w, r, "userId", "invalid user id")
	if !ok {
		return
	}

	_, _, ok = app.authorizePlaylist(w, r, playlistId, userID, contentType, PermissionOwner, "only the playlist owner can remove collaborators", "failed to remove collaborator")
	if !ok {
		return
	}

	err := app.Queries.RemoveCollaborator(r.Context(), database.RemoveCollaboratorParams{
		PlaylistID: playlistId,
		UserID:     collaboratorId,
	})
	if err != nil {
		app.serverError(w, err, "failed to remove collaborator", "failed to remove collaborator")
		return
	}

	app.Logger.Info("collaborator removed", "playlist_id", playlistId, "user_id", collaboratorId)

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Message: "Collaborator removed successfully"})
}
