package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"

	"github.com/go-chi/chi/v5"
)

// The movie file was replaced and rescanned since the room's settings were chosen.
var errWatchRoomStreamDrift = errors.New("this room's movie file was replaced and its selected tracks changed; the room owner must choose its playback settings again")

// NULL pin (no audio) skips the check. Streams come from MovieStreamsCache since
// this runs on every manifest refresh.
func (app *Application) verifyWatchRoomAudioPin(ctx context.Context, room database.WatchRoom) ([]database.AudioStream, error) {
	if !room.AudioStreamIndex.Valid {
		return nil, nil
	}

	streams, err := app.movieStreamsFor(ctx, room.MovieID)
	if err != nil {
		return nil, fmt.Errorf("failed to load audio streams for pin check: %w", err)
	}
	audioStreams := streams.Audio
	if room.AudioTrack >= int64(len(audioStreams)) {
		return nil, errWatchRoomStreamDrift
	}
	current := audioStreams[room.AudioTrack]
	if current.StreamIndex != room.AudioStreamIndex.Int64 {
		return nil, errWatchRoomStreamDrift
	}
	if room.AudioLanguage.Valid && current.Language.String != room.AudioLanguage.String {
		return nil, errWatchRoomStreamDrift
	}
	return audioStreams, nil
}

// The only pin a direct-mode room checks: direct play serves the container's
// default audio. Runs per byte-range request, hence the cache.
func (app *Application) verifyWatchRoomSubtitlePin(ctx context.Context, room database.WatchRoom) error {
	if !room.SubtitleStreamIndex.Valid || !room.SubtitleTrack.Valid {
		return nil
	}

	streams, err := app.movieStreamsFor(ctx, room.MovieID)
	if err != nil {
		return fmt.Errorf("failed to load subtitles for pin check: %w", err)
	}
	subtitles := streams.Subtitles
	if room.SubtitleTrack.Int64 >= int64(len(subtitles)) {
		return errWatchRoomStreamDrift
	}
	current := subtitles[room.SubtitleTrack.Int64]
	if current.StreamIndex != room.SubtitleStreamIndex.Int64 {
		return errWatchRoomStreamDrift
	}
	if room.SubtitleLanguage.Valid && current.Language.String != room.SubtitleLanguage.String {
		return errWatchRoomStreamDrift
	}
	return nil
}

func (app *Application) verifyWatchRoomStreamPins(ctx context.Context, room database.WatchRoom) ([]database.AudioStream, error) {
	audioStreams, err := app.verifyWatchRoomAudioPin(ctx, room)
	if err != nil {
		return nil, err
	}
	return audioStreams, app.verifyWatchRoomSubtitlePin(ctx, room)
}

func (app *Application) rejectDriftedWatchRoom(w http.ResponseWriter, room database.WatchRoom, err error) bool {
	if errors.Is(err, errWatchRoomStreamDrift) {
		helpers.ErrorJSON(w, err, http.StatusConflict)
		return true
	}
	if err != nil {
		app.serverError(w, err, "failed to verify watch room stream pins", internalServerErrorMessage,
			"room_id", room.ID, "movie_id", room.MovieID)
		return true
	}
	return false
}

func (app *Application) WatchRoomHLSManifest(w http.ResponseWriter, r *http.Request) {
	// First, so error answers are no-store too.
	w.Header().Set("Cache-Control", "no-store")

	request, ok := app.loadWatchRoomStreamRequest(w, r)
	if !ok {
		return
	}
	room, window := request.room, request.window

	audioStreams, pinErr := app.verifyWatchRoomStreamPins(r.Context(), room)
	if app.rejectDriftedWatchRoom(w, room, pinErr) {
		return
	}

	session, err := app.requestedWatchRoomSession(r.Context(), request, audioStreams)
	if err != nil {
		clientGone := r.Context().Err() != nil
		if clientGone {
			return
		}
		atCapacity := isHLSCapacityError(err)
		movedOn := errors.Is(err, errHLSSessionNotFound)
		if atCapacity {
			app.Logger.Warn("watch room hls session refused for capacity", "error", err, "room_id", room.ID)
		} else if !movedOn {
			app.Logger.Error("watch room hls session failed", "error", err, "room_id", room.ID)
		}
		writeHLSSessionError(w, err)
		return
	}

	baseURL := strings.TrimSuffix(r.URL.Path, helpers.HLS_PLAYLIST_FILENAME)
	audioTrack := int(room.AudioTrack)
	assetParams := hlsAssetQueryParams{AudioTrack: &audioTrack, RoomWindow: window}
	followsWindows := window != watchRoomWholeFilmWindow
	if !followsWindows {
		assetParams.RoomWholeFilm = session.RoomWindow
	}
	querySuffix := buildHLSAssetQuerySuffix(assetParams)

	playlist, err := buildHLSPlaylistBody(r.Context(), session, sessionPlaylistDurationSec(session), baseURL, querySuffix)
	if err == nil {
		session.awaitActualStart(r.Context(), hlsActualStartWait)

		// A member plays from the room's position, not from the window's start.
		if followsWindows && session.CopyVideo {
			playOffsetSec := func() float64 {
				return max(0, app.WatchRoomHub.positionSec(room.ID)-session.StartSec)
			}
			playlist, err = awaitPlayPosition(r.Context(), session, playlist, playOffsetSec, baseURL, querySuffix)
		}
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		// A session stopped mid-wait (rescan, shutdown) is a race, not a server
		// fault.
		lostSession := errors.Is(err, errHLSSessionNotFound)
		if !lostSession {
			app.Logger.Error("watch room hls playlist unavailable", "error", err, "room_id", room.ID)
		}
		writeHLSSessionError(w, err)
		return
	}

	writeHLSPlaylistHeaders(w, session)
	_ = helpers.WriteBody(w, http.StatusOK, []byte(playlist))
}

func (app *Application) WatchRoomHLSSegment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	room, _, ok := app.loadAuthorizedWatchRoomForRequest(w, r)
	if !ok {
		return
	}

	filename := chi.URLParam(r, "filename")
	if !isAllowedHLSFilename(filename) {
		helpers.ErrorJSON(w, errors.New("invalid segment filename"), http.StatusBadRequest)
		return
	}

	window, ok := parseWatchRoomWindow(w, r)
	if !ok {
		return
	}

	namesWindow := window != watchRoomWholeFilmWindow
	if namesWindow && app.WatchRoomHub.leftWindow(room.ID, window) {
		helpers.ErrorJSON(w, errors.New(hlsSessionNotFoundMessage), http.StatusNotFound)
		return
	}
	if !namesWindow {
		window = app.WatchRoomHub.wholeFilmWindow(room.ID)
		// A playlist from before the settings changed is of another stream.
		issuedFor := r.URL.Query().Get(hlsRoomWholeFilmQueryParam)
		outdated := issuedFor != "" && issuedFor != strconv.FormatInt(window, 10)
		if outdated {
			helpers.ErrorJSON(w, errors.New(hlsSessionNotFoundMessage), http.StatusNotFound)
			return
		}
	}

	session, found, err := app.HLS.roomAsset(room.ID, window)
	if errors.Is(err, errWatchRoomDeleted) {
		helpers.ErrorJSON(w, errors.New("room not found"), http.StatusNotFound)
		return
	}
	if err != nil {
		app.serverError(w, err, "watch room hls session fetch failed", internalServerErrorMessage, "room_id", room.ID)
		return
	}
	if !found {
		helpers.ErrorJSON(w, errors.New(hlsSessionNotFoundMessage), http.StatusNotFound)
		return
	}

	serveReadyHLSSegment(w, r, session, filename)
}

func (app *Application) StreamWatchRoomMovie(w http.ResponseWriter, r *http.Request) {
	room, _, ok := app.loadAuthorizedWatchRoomForRequest(w, r)
	if !ok {
		return
	}

	if room.PlaybackMode != watchRoomPlaybackModeDirect {
		helpers.ErrorJSON(w, errors.New("this room uses HLS playback"), http.StatusBadRequest)
		return
	}

	if app.rejectDriftedWatchRoom(w, room, app.verifyWatchRoomSubtitlePin(r.Context(), room)) {
		return
	}

	movie, err := app.movieStreamFile(r.Context(), room.MovieID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			helpers.ErrorJSON(w, errors.New(movieNotFoundMessage), http.StatusNotFound)
			return
		}

		app.serverError(w, err, "failed to get watch room movie for streaming", fetchMovieMessage,
			"room_id", room.ID, "movie_id", room.MovieID)
		return
	}

	err = serveMediaFile(w, r, movie.Path, movie.Name, movie.ContentType)
	if err != nil {
		app.logStreamFailure(err, "failed to stream watch room movie file", "path", movie.Path, "room_id", room.ID, "movie_id", room.MovieID)
	}
}
