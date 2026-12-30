package main

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"igloo/cmd/internal/helpers"
)

var errHLSSessionNotFound = errors.New("session not found")

type hlsMediaNotFoundError struct {
	Media mediaRef
}

func (e *hlsMediaNotFoundError) Error() string {
	return e.Media.notFoundMessage()
}

// A rescan may repair these rows; changing the request cannot.
type hlsMediaMetadataError struct {
	Media  mediaRef
	Reason string
}

func (e *hlsMediaMetadataError) Error() string {
	return fmt.Sprintf("%s has unusable stored media metadata: %s", e.Media, e.Reason)
}

var errHLSPlaylistNotReady = errors.New("playlist not ready")

// Retrying the same offset cannot help (a session started past the end), so it
// is not-found, not busy.
var errHLSSessionEmpty = errors.New("no playable media at this position")

var errHLSSessionFailed = errors.New("transcoding stopped before publishing a playlist")

// Retryable: the client's retry reaches whichever process answers next.
var errHLSShuttingDown = errors.New("server is shutting down")

func isHLSCapacityError(err error) bool {
	var capacityErr *hlsTranscodeCapacityError
	var personalCapacityErr *hlsPersonalSessionCapacityError
	var storageErr *hlsStorageCapacityError
	return errors.As(err, &capacityErr) ||
		errors.As(err, &personalCapacityErr) ||
		errors.As(err, &storageErr) ||
		errors.Is(err, errHLSShuttingDown)
}

func writeHLSSessionError(w http.ResponseWriter, err error) {
	notFound, isNotFound := errors.AsType[*hlsMediaNotFoundError](err)
	if isNotFound {
		helpers.ErrorJSON(w, errors.New(notFound.Error()), http.StatusNotFound)
		return
	}

	if errors.Is(err, errWatchRoomDeleted) {
		helpers.ErrorJSON(w, errors.New("room not found"), http.StatusNotFound)
		return
	}

	if errors.Is(err, errPlaybackFileChanged) {
		helpers.ErrorJSON(w, err, http.StatusConflict)
		return
	}

	if errors.Is(err, errHLSSessionNotFound) || errors.Is(err, errHLSSessionEmpty) {
		message := "HLS session not found"
		if errors.Is(err, errHLSSessionEmpty) {
			message = "no playable media at this position"
		}
		helpers.ErrorJSON(w, errors.New(message), http.StatusNotFound)
		return
	}

	if errors.Is(err, errHLSSessionFailed) {
		helpers.ErrorJSON(w, errors.New("failed to prepare HLS media"), http.StatusInternalServerError)
		return
	}

	invalidAudioErr, isInvalidAudio := errors.AsType[*hlsInvalidAudioSelectionError](err)
	if isInvalidAudio {
		helpers.ErrorJSON(w, errors.New(invalidAudioErr.PublicMessage), http.StatusBadRequest)
		return
	}

	_, isMediaMetadataError := errors.AsType[*hlsMediaMetadataError](err)
	if isMediaMetadataError {
		helpers.ErrorJSON(w, errors.New("stored media metadata is unusable"), http.StatusUnprocessableEntity)
		return
	}

	_, isAudioMetadataError := errors.AsType[*hlsAudioMetadataError](err)
	if isAudioMetadataError {
		helpers.ErrorJSON(w, errors.New("stored audio metadata is unusable for the requested profile"), http.StatusUnprocessableEntity)
		return
	}

	// A missing AC-3/E-AC-3 encoder is a non-retryable installation problem; it
	// must not share the retryable 503.
	_, isEncoderUnavailable := errors.AsType[*hlsAudioEncoderUnavailableError](err)
	if isEncoderUnavailable {
		helpers.ErrorJSON(w, errors.New("requested audio codec is unavailable on this server"), http.StatusInternalServerError)
		return
	}

	atCapacity := isHLSCapacityError(err)
	if atCapacity {
		w.Header().Set("Retry-After", strconv.Itoa(hlsTranscodeBusyRetryAfterSec))
		helpers.ErrorJSON(w, err, http.StatusServiceUnavailable)
		return
	}

	if errors.Is(err, errHLSPlaylistNotReady) {
		w.Header().Set("Retry-After", strconv.Itoa(hlsPlaylistRetryAfterSec))
		helpers.ErrorJSON(w, err, http.StatusServiceUnavailable)
		return
	}

	helpers.ErrorJSON(w, errors.New(internalServerErrorMessage), http.StatusInternalServerError)
}
