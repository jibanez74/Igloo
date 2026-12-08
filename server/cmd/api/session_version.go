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

// A cookie session records its user's version at login; a password change bumps
// it and a deleted user has none, which IsAuth checks on every cookie request.
// Device tokens are revoked by deleting their rows instead.
const cookieSessionVersion = "session_version"

const (
	// Every write in this process updates the cache directly, so the TTL only
	// limits how long a read that raced a write could linger.
	sessionVersionCacheTTL   = 30 * time.Second
	sessionVersionCacheSweep = time.Minute

	// Marks a deleted user so a read that started before the delete cannot
	// re-admit their sessions.
	deletedUserSessionVersion int64 = -1
)

var errSessionUserGone = errors.New("session user no longer exists")

func sessionVersionKey(userID int64) string {
	return strconv.FormatInt(userID, 10)
}

// errSessionUserGone means the user was deleted.
func (app *Application) currentSessionVersion(ctx context.Context, userID int64) (int64, error) {
	key := sessionVersionKey(userID)
	cached, found := app.SessionVersionCache.Get(key)
	if found {
		version := cached.(int64)
		if version == deletedUserSessionVersion {
			return 0, errSessionUserGone
		}
		return version, nil
	}

	version, err := app.Queries.GetUserSessionVersion(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errSessionUserGone
	}
	if err != nil {
		return 0, err
	}

	app.observeSessionVersion(userID, version)
	return version, nil
}

// An Add, not a Set: a password change or delete that landed after the read
// already wrote the newer value or the deleted marker, which must win.
func (app *Application) observeSessionVersion(userID, version int64) {
	_ = app.SessionVersionCache.Add(sessionVersionKey(userID), version, sessionVersionCacheTTL)
}

// Also closes the watch-room sockets of cookie sessions it leaves behind:
// IsAuth rejects their next request, but an open socket makes none.
func (app *Application) rememberSessionVersion(userID, version int64) {
	app.SessionVersionCache.Set(sessionVersionKey(userID), version, sessionVersionCacheTTL)
	app.WatchRoomHub.disconnectStaleCookieSessions(userID, version)
}

// The marker outlives any read that raced the delete; once it expires the
// database has no row to find.
func (app *Application) forgetDeletedSessionUser(userID int64) {
	app.rememberSessionVersion(userID, deletedUserSessionVersion)
}

// A deleted user or stale version ends the session with 401; a failed read
// answers 500 and keeps it. False means the response is written.
func (app *Application) requireCurrentCookieSession(w http.ResponseWriter, r *http.Request, userID int64) bool {
	current, err := app.currentSessionVersion(r.Context(), userID)
	if err == nil && current == app.SessionManager.GetInt64(r.Context(), cookieSessionVersion) {
		return true
	}
	if err != nil && !errors.Is(err, errSessionUserGone) {
		app.serverError(w, err, "failed to read session version", internalServerErrorMessage, "user_id", userID)
		return false
	}

	destroyErr := app.SessionManager.Destroy(r.Context())
	if destroyErr != nil {
		app.Logger.Error("failed to destroy a revoked session", "error", destroyErr, "user_id", userID)
	}
	helpers.ErrorJSON(w, errors.New(notAuthorizedMessage), http.StatusUnauthorized)
	return false
}

// Hash, version bump and device revocation commit together, so a new password
// never leaves old device tokens valid. Every cookie session on the old
// version stops matching; the caller decides whether its own carries on.
func (app *Application) changePassword(ctx context.Context, userID int64, passwordHash string) (int64, error) {
	tx, err := app.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	qtx := app.Queries.WithTx(tx)
	version, err := qtx.UpdateUserPassword(ctx, database.UpdateUserPasswordParams{
		Password: passwordHash,
		ID:       userID,
	})
	if err != nil {
		return 0, err
	}
	err = qtx.DeleteDevicesForUser(ctx, userID)
	if err != nil {
		return 0, err
	}
	err = tx.Commit()
	if err != nil {
		return 0, err
	}

	app.rememberSessionVersion(userID, version)
	app.forgetUserDevices(userID)
	return version, nil
}

// Moves the caller's session to the new version under a fresh token, so the
// change signs out every session but the one that made it.
func (app *Application) keepSessionAfterPasswordChange(r *http.Request, userID, version int64) {
	err := app.SessionManager.RenewToken(r.Context())
	if err != nil {
		app.Logger.Error("failed to renew session token after password change", "error", err, "user_id", userID)
	}
	app.SessionManager.Put(r.Context(), cookieSessionVersion, version)
}
