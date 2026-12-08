package main

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"igloo/cmd/internal/helpers"
)

// Messages said by more than one handler file; a message owned by one feature
// lives in that feature's file.
const (
	internalServerErrorMessage = "The server encountered an unexpected error"
	notAuthorizedMessage       = "not authorized"
	invalidRequestBodyMessage  = "invalid request body"
	accessDeniedMessage        = "access denied"
	tooManyAttemptsMessage     = "too many attempts, please try again later"

	fetchTechnicalDetailsMessage = "failed to fetch technical details"
)

// Retry-After is whole seconds rounded up so a client that waits exactly that
// long lands in the next window, never below one.
func tooManyAttempts(w http.ResponseWriter, retryAfter time.Duration) {
	seconds := max(int64((retryAfter+time.Second-1)/time.Second), 1)
	w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
	helpers.ErrorJSON(w, errors.New(tooManyAttemptsMessage), http.StatusTooManyRequests)
}

const beginTransactionLogMessage = "failed to begin transaction"

// The client never sees err. A cancelled request (client gone or shutting down)
// logs at Debug: nothing failed and nobody reads the answer. A deadline that
// ran out is still an error.
func (app *Application) serverError(w http.ResponseWriter, err error, logMessage, clientMessage string, attrs ...any) {
	args := append([]any{"error", err}, attrs...)
	if errors.Is(err, context.Canceled) {
		app.Logger.Debug(logMessage, args...)
	} else {
		app.Logger.Error(logMessage, args...)
	}
	helpers.ErrorJSON(w, errors.New(clientMessage))
}
