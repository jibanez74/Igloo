package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"igloo/cmd/internal/database"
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

// inTx runs fn on a transaction and commits it when fn returns nil.
func (app *Application) inTx(ctx context.Context, fn func(*database.Queries) error) error {
	tx, err := app.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	err = fn(app.Queries.WithTx(tx))
	if err != nil {
		return err
	}
	return tx.Commit()
}

// lookupFailed answers a failed row read: 404 with notFoundMessage when the row
// is missing, otherwise a logged 500.
func (app *Application) lookupFailed(w http.ResponseWriter, err error, notFoundMessage, logMessage, clientMessage string, attrs ...any) {
	missing := errors.Is(err, sql.ErrNoRows)
	if missing {
		helpers.ErrorJSON(w, errors.New(notFoundMessage), http.StatusNotFound)
		return
	}
	app.serverError(w, err, logMessage, clientMessage, attrs...)
}
