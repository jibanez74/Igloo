package main

import (
	"database/sql"
	"errors"
	"net/http"

	"igloo/cmd/internal/helpers"

	"github.com/go-chi/chi/v5"
)

func (app *Application) StreamMovie(w http.ResponseWriter, r *http.Request) {
	app.serveStreamFile(w, r, mediaKindMovie)
}

func (app *Application) StreamEpisode(w http.ResponseWriter, r *http.Request) {
	app.serveStreamFile(w, r, mediaKindEpisode)
}

func (app *Application) serveStreamFile(w http.ResponseWriter, r *http.Request, kind mediaKind) {
	media, err := parseMediaID(chi.URLParam(r, "id"), kind)
	if err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return
	}

	streamFileFor := app.movieStreamFile
	if media.Kind == mediaKindEpisode {
		streamFileFor = app.episodeStreamFile
	}
	file, err := streamFileFor(r.Context(), media.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			helpers.ErrorJSON(w, errors.New(media.notFoundMessage()), http.StatusNotFound)
			return
		}

		app.serverError(w, err, "failed to resolve media for streaming", "failed to fetch media from server",
			"media", media.String())
		return
	}

	playbackSession := r.URL.Query().Get("playback_session")
	if playbackSession != "" && !hlsPlaybackSessionIDRegexp.MatchString(playbackSession) {
		helpers.ErrorJSON(w, errors.New("invalid playback_session"), http.StatusBadRequest)
		return
	}
	sameFile := app.playsSameFile(app.userIDFromRequest(r), media, playbackSession, file.Path)
	if !sameFile {
		helpers.ErrorJSON(w, errPlaybackFileChanged, http.StatusConflict)
		return
	}

	err = serveMediaFile(w, r, file.Path, file.Name, file.ContentType)
	if err != nil {
		app.logStreamFailure(err, "failed to stream media file", "path", file.Path, "media", media.String())
	}
}

func (app *Application) StreamTrack(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r, "id", invalidTrackIDMessage)
	if !ok {
		return
	}

	format := r.URL.Query().Get("format")
	if format != "" && format != "wav" {
		helpers.ErrorJSON(w, errors.New("invalid format"), http.StatusBadRequest)
		return
	}

	track, err := app.trackStreamFile(r.Context(), id)
	if err != nil {
		app.lookupFailed(w, err, trackNotFoundMessage, "failed to get track for streaming", "failed to fetch track from server", "id", id)
		return
	}

	if format == "wav" {
		err = serveAIFFAsWAV(w, r, track.Path, track.Name)
	} else {
		err = serveMediaFile(w, r, track.Path, track.Name, track.ContentType)
	}
	if err != nil {
		app.logStreamFailure(err, "failed to stream track file", "path", track.Path, "id", id)
	}
}
