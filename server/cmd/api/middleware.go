package main

import (
	"context"
	"database/sql"
	"errors"
	"igloo/cmd/internal/helpers"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type contextKey string

const deviceAuthKey contextKey = "deviceAuth"

type deviceAuth struct {
	UserID   int64
	DeviceID int64
}

func deviceAuthFrom(ctx context.Context) *deviceAuth {
	auth, _ := ctx.Value(deviceAuthKey).(*deviceAuth)
	return auth
}

// Device auth applies only on routes where it is part of the contract, so
// public pairing and login routes stay reachable with a stale token. An invalid
// or revoked token is rejected, never falling back to cookies. Resolutions are
// cached because a TV re-authenticates on every HLS segment.
func (app *Application) DeviceTokenAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		if header == "" {
			next.ServeHTTP(w, r)
			return
		}

		token, found := strings.CutPrefix(header, "Bearer ")
		if !found || !strings.HasPrefix(token, deviceTokenPrefix) {
			next.ServeHTTP(w, r)
			return
		}

		tokenHash := hashDeviceToken(token)

		auth, err := app.DeviceAuthCache.resolve(tokenHash, func() (*deviceAuth, error) {
			return app.lookUpDevice(r.Context(), tokenHash)
		})
		if errors.Is(err, sql.ErrNoRows) {
			helpers.ErrorJSON(w, errors.New(notAuthorizedMessage), http.StatusUnauthorized)
			return
		}
		if err != nil {
			app.serverError(w, err, "failed to look up device token", internalServerErrorMessage)
			return
		}

		app.touchDeviceLastUsed(r.Context(), auth.DeviceID)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), deviceAuthKey, auth)))
	})
}

// A device unused past the inactivity limit is deleted and reads as unknown
// (sql.ErrNoRows).
func (app *Application) lookUpDevice(ctx context.Context, tokenHash string) (*deviceAuth, error) {
	device, err := app.Queries.GetDeviceByTokenHash(ctx, tokenHash)
	if err != nil {
		return nil, err
	}

	if device.LastUsedAt < deviceInactivityCutoff(time.Now()) {
		err = app.Queries.DeleteDevice(ctx, device.ID)
		if err != nil {
			app.Logger.Error("failed to delete stale device", "error", err, "device_id", device.ID)
		}
		app.forgetDevice(device.ID)
		return nil, sql.ErrNoRows
	}
	return &deviceAuth{UserID: device.UserID, DeviceID: device.ID}, nil
}

// WEB_CLIENT_HEADERS in web/src/lib/constants.ts sends it.
const webClientHeader = "X-Igloo-Web-Client"

const crossOriginMessage = "This request did not come from Igloo's own page. Reload Igloo and try again."

// Browsers leave Sec-Fetch-Site out over plain http, and Origin cannot be
// compared with Host there: a reverse proxy may have changed Host or dropped its
// port. The web client's header decides instead, because a page of another origin
// can add one only after a preflight, which Igloo never grants. Clients that are
// not browsers send neither Sec-Fetch-Site nor Origin.
func fromAnotherOrigin(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return false
	case "":
		return r.Header.Get("Origin") != "" && r.Header.Get(webClientHeader) == ""
	default:
		return true
	}
}

// SameSite cookies do not cover this: another port of the same host is the same
// site.
func (app *Application) RejectCrossOriginChanges(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		isRead := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
		if !isRead && fromAnotherOrigin(r) {
			app.Logger.Warn("refused a change from another origin",
				"path", r.URL.Path, "origin", r.Header.Get("Origin"), "host", r.Host)
			helpers.ErrorJSON(w, errors.New(crossOriginMessage), http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (app *Application) LoadAndSaveSession(next http.Handler) http.Handler {
	handler := app.SessionManager.LoadAndSave(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(&sessionErrorResponseWriter{ResponseWriter: w}, r)
	})
}

// scs keeps writing the handler response after a session commit failure;
// suppress it so a JSON error is not followed by a success body.
type sessionErrorResponseWriter struct {
	http.ResponseWriter
	failed bool
}

func (w *sessionErrorResponseWriter) Write(p []byte) (int, error) {
	if w.failed {
		return 0, errors.New("session persistence failed")
	}
	return w.ResponseWriter.Write(p)
}

func (w *sessionErrorResponseWriter) WriteHeader(status int) {
	if !w.failed {
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *sessionErrorResponseWriter) ReadFrom(r io.Reader) (int64, error) {
	if w.failed {
		return 0, errors.New("session persistence failed")
	}
	readerFrom, ok := w.ResponseWriter.(io.ReaderFrom)
	if ok {
		return readerFrom.ReadFrom(r)
	}
	return io.Copy(w.ResponseWriter, r)
}

func (w *sessionErrorResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// For the watch-room WebSocket: it never wraps the writer, which the upgrade
// must hijack, and never commits the session.
func (app *Application) LoadSessionReadOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Cookie")

		var token string
		cookie, err := r.Cookie(app.SessionManager.Cookie.Name)
		if err == nil {
			token = cookie.Value
		}

		ctx, err := app.SessionManager.Load(r.Context(), token)
		if err != nil {
			app.serverError(w, err, "failed to load read-only session", internalServerErrorMessage)
			return
		}

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// A cookie session must belong to a user who still exists and has not changed
// their password since it was created; DeviceTokenAuth checks device tokens.
func (app *Application) IsAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if deviceAuthFrom(r.Context()) != nil {
			next.ServeHTTP(w, r)
			return
		}

		userID := app.SessionManager.GetInt64(r.Context(), cookieUserID)
		if userID == 0 {
			helpers.ErrorJSON(w, errors.New(notAuthorizedMessage), http.StatusUnauthorized)
			return
		}
		if !app.requireCurrentCookieSession(w, r, userID) {
			return
		}

		next.ServeHTTP(w, r)
	})
}

// Returns 0 when unauthenticated, which IsAuth already rejects.
func (app *Application) userIDFromRequest(r *http.Request) int64 {
	auth := deviceAuthFrom(r.Context())
	if auth != nil {
		return auth.UserID
	}
	return app.SessionManager.GetInt64(r.Context(), cookieUserID)
}

// Cookie only: a stolen device token must not enumerate, rename or revoke
// devices, or approve pairing codes to mint more.
func (app *Application) requireSessionUserID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	if deviceAuthFrom(r.Context()) != nil {
		helpers.ErrorJSON(w, errors.New(notAuthorizedMessage), http.StatusUnauthorized)
		return 0, false
	}
	return app.SessionManager.GetInt64(r.Context(), cookieUserID), true
}

func (app *Application) touchDeviceLastUsed(ctx context.Context, deviceID int64) {
	key := strconv.FormatInt(deviceID, 10)
	_, fresh := app.DeviceLastSeen.Get(key)
	if fresh {
		return
	}

	err := app.Queries.UpdateDeviceLastUsed(ctx, deviceID)
	if err != nil {
		app.Logger.Error("failed to update device last_used_at", "error", err)
		return
	}

	app.DeviceLastSeen.SetDefault(key, struct{}{})
}

// The cache is keyed by token hash, which no revocation path carries, so
// entries are found by what they resolved to.
func (app *Application) forgetDevice(deviceID int64) {
	app.DeviceLastSeen.Delete(strconv.FormatInt(deviceID, 10))
	app.DeviceAuthCache.invalidateMatching(func(auth *deviceAuth) bool {
		return auth.DeviceID == deviceID
	})
	app.WatchRoomHub.disconnectDevice(deviceID)
}

// Deleting the user cascades its device rows away, so without this a token
// could keep authenticating until its cache entry expired.
func (app *Application) forgetUserDevices(userID int64) {
	app.DeviceAuthCache.invalidateMatching(func(auth *deviceAuth) bool {
		return auth.UserID == userID
	})
	app.WatchRoomHub.disconnectUserDevices(userID)
}

// Cookie only: a stolen TV token must not manage users, reset passwords or
// change settings.
func (app *Application) RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID, ok := app.requireSessionUserID(w, r)
		if !ok {
			return
		}

		isAdmin, err := app.Queries.GetUserIsAdmin(r.Context(), userID)
		if err != nil {
			app.userLookupFailed(w, err, "failed to check admin status", userID)
			return
		}

		if !isAdmin {
			helpers.ErrorJSON(w, errors.New("admin access required"), http.StatusForbidden)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// For requests that wait on a metadata provider, whose budgets are longer than
// the shutdown grace period.
func (app *Application) EndAtShutdown(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stop := context.AfterFunc(app.ScanContext, cancel)
		defer stop()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
