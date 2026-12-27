package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"igloo/cmd/internal/helpers"
)

// Only messages several features share; the rest live with their feature.
const (
	internalServerErrorMessage = "The server encountered an unexpected error"
	notAuthorizedMessage       = "not authorized"
	invalidRequestBodyMessage  = "invalid request body"
	accessDeniedMessage        = "access denied"
	userNotFoundMessage        = "user not found"
	tooManyAttemptsMessage     = "too many attempts, please try again later"

	fetchTechnicalDetailsMessage = "failed to fetch technical details"
)

// Shared with the playback routes, so both word these conditions the same way.
var (
	movieNotFoundMessage  = mediaKindMovie.notFoundMessage()
	invalidMovieIDMessage = invalidMediaIDMessage(mediaKindMovie)
)

// Retry-After is whole seconds rounded up so a client that waits exactly that
// long lands in the next window, never below one.
func tooManyAttempts(w http.ResponseWriter, retryAfter time.Duration) {
	seconds := max(int64((retryAfter+time.Second-1)/time.Second), 1)
	w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
	helpers.ErrorJSON(w, errors.New(tooManyAttemptsMessage), http.StatusTooManyRequests)
}

// A cancelled request (client gone or shutting down) logs at Debug: nothing
// failed and nobody reads the answer. A deadline that ran out is still an error.
func (app *Application) serverError(w http.ResponseWriter, err error, logMessage, clientMessage string, attrs ...any) {
	args := append([]any{"error", err}, attrs...)
	if errors.Is(err, context.Canceled) {
		app.Logger.Debug(logMessage, args...)
	} else {
		app.Logger.Error(logMessage, args...)
	}
	helpers.ErrorJSON(w, errors.New(clientMessage))
}

func (app *Application) lookupFailed(w http.ResponseWriter, err error, notFoundMessage, logMessage, clientMessage string, attrs ...any) {
	missing := errors.Is(err, sql.ErrNoRows)
	if missing {
		helpers.ErrorJSON(w, errors.New(notFoundMessage), http.StatusNotFound)
		return
	}
	app.serverError(w, err, logMessage, clientMessage, attrs...)
}

func (app *Application) userLookupFailed(w http.ResponseWriter, err error, logMessage string, userID int64) {
	if errors.Is(err, sql.ErrNoRows) {
		helpers.ErrorJSON(w, errors.New(notAuthorizedMessage), http.StatusUnauthorized)
		return
	}
	app.serverError(w, err, logMessage, internalServerErrorMessage, "user_id", userID)
}
