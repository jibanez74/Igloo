package main

import (
	"context"
	"fmt"
	"igloo/cmd/internal/must"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Every route under registerAuthenticatedAPIRoutes sits behind IsAuth, so a
// request without a session or device token is refused before any handler
// runs. A few routes stand in for the group; the per-feature files no longer
// repeat this check.
func TestIsAuth_RejectsRequestsWithoutASession(t *testing.T) {
	app := setupSessionTestApp(t)
	handler := authenticatedRouter(t, app, 0)

	requests := []struct {
		method string
		target string
	}{
		{http.MethodGet, "/api/watch-rooms"},
		{http.MethodGet, "/api/shows/1"},
		{http.MethodGet, "/api/shows/1/seasons/1/episodes"},
		{http.MethodGet, "/api/settings/playback"},
		{http.MethodPut, "/api/settings/playback"},
	}
	for _, tc := range requests {
		t.Run(tc.method+" "+tc.target, func(t *testing.T) {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.target, nil))
			must.Status(t, w, http.StatusUnauthorized)
		})
	}
}

// A panicking handler must answer 500 and leave the server running; the
// router installs chi's Recoverer for that before any route.
func TestRouter_RecoversFromHandlerPanics(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()
	app.Router.Get("/panic", func(http.ResponseWriter, *http.Request) {
		panic("handler bug")
	})

	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/panic", nil))
	must.Status(t, w, http.StatusInternalServerError)
}

// /auth/user carries DeviceTokenAuth alone and answers 401 itself; the
// protected group adds IsAuth. Both must refuse a token no device owns.
func TestDeviceTokenAuth_RejectsUnknownToken(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	for _, path := range []string{"/api/auth/user", "/api/devices/"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Authorization", "Bearer "+deviceTokenPrefix+"not-a-real-token")
			w := httptest.NewRecorder()
			app.Router.ServeHTTP(w, req)

			must.Status(t, w, http.StatusUnauthorized)
		})
	}
}

func TestDeviceTokenAuth_IgnoresNonDeviceBearerTokens(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	// A bearer token without the device prefix is not ours to judge; the
	// request falls through to session auth and fails there instead.
	req := httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
	req.Header.Set("Authorization", "Bearer some-other-token")
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusUnauthorized)
}

func TestDeviceTokenAuth_StaleTokenAllowsQuickConnectRecovery(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	stale := "Bearer " + deviceTokenPrefix + "stale-token"

	body := `{"device_name":"Living Room TV","platform":"android_tv","app_version":"1.0.0"}`
	req := httptest.NewRequest(http.MethodPost, "/api/quick-connect/initiate", strings.NewReader(body))
	req.Header.Set("Authorization", stale)
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusCreated)

	// Redeem with an unknown code reaches its normal validation (404), not a
	// 401 from the stale bearer token.
	req = httptest.NewRequest(http.MethodPost, "/api/quick-connect/redeem", strings.NewReader(`{"code":"XXXXXX","secret":"nope"}`))
	req.Header.Set("Authorization", stale)
	w = httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusNotFound)
}

func TestDeviceTokenAuth_StaleTokenAllowsPublicRoutes(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	createTestUser(t, app, "Login User", "login@example.com", false)

	stale := "Bearer " + deviceTokenPrefix + "stale-token"

	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Header.Set("Authorization", stale)
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusOK)

	body := fmt.Sprintf(`{"email":"login@example.com","password":%q}`, testUserPassword)
	req = newOpenAPIJSONRequest(http.MethodPost, "/api/auth/login", body)
	req.Header.Set("Authorization", stale)
	serveOpenAPIExchange(t, app.Router, "authenticateUser", req, http.StatusOK)
}

func TestDeviceTokenAuth_WebSocketRouteRejectsUnknownToken(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/watch-rooms/1/ws", nil)
	req.Header.Set("Authorization", "Bearer "+deviceTokenPrefix+"stale-token")
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusUnauthorized)
}

// Admin routes take a session cookie only. Any device token gets 401 there,
// an admin's included, even when a valid admin cookie rides along, so a
// stolen TV token cannot manage users or reset the admin's own password.
func TestDeviceTokenAuth_DeviceTokensCannotUseAdminRoutes(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	admin := createTestUser(t, app, "Admin", "admin@example.com", true)
	regular := createTestUser(t, app, "Regular", "regular@example.com", false)
	adminToken := createTestDevice(t, app, admin.ID, "TV", "android_tv")
	regularToken := createTestDevice(t, app, regular.ID, "Phone", "android")
	adminCookie := newAuthSessionCookie(t, app, admin.ID)

	before, err := app.Queries.GetUser(context.Background(), admin.ID)
	must.NoErr(t, err, "load admin")

	requests := []struct {
		method string
		target string
		body   string
	}{
		{http.MethodGet, "/api/admin/users", ""},
		{http.MethodPut, fmt.Sprintf("/api/admin/users/%d/password", admin.ID), `{"password":"taken-over-password"}`},
		{http.MethodGet, "/api/settings/general", ""},
		{http.MethodPost, "/api/settings/scan/movies", ""},
	}
	callers := []struct {
		name       string
		token      string
		withCookie bool
	}{
		{"admin device", adminToken, false},
		{"admin device with admin cookie", adminToken, true},
		{"regular device", regularToken, false},
	}

	for _, caller := range callers {
		for _, request := range requests {
			t.Run(caller.name+" "+request.method+" "+request.target, func(t *testing.T) {
				req := httptest.NewRequest(request.method, request.target, strings.NewReader(request.body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+caller.token)
				if caller.withCookie {
					req.AddCookie(adminCookie)
				}
				w := httptest.NewRecorder()
				app.Router.ServeHTTP(w, req)

				must.Status(t, w, http.StatusUnauthorized)
			})
		}
	}

	after, err := app.Queries.GetUser(context.Background(), admin.ID)
	must.NoErr(t, err, "reload admin")
	if after.Password != before.Password {
		t.Fatal("a device token reset the admin's password")
	}

	cookieOnly := httptest.NewRequest(http.MethodGet, "/api/admin/users", nil)
	cookieOnly.AddCookie(adminCookie)
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, cookieOnly)
	must.Status(t, w, http.StatusOK)

	deviceRoute := httptest.NewRequest(http.MethodGet, "/api/continue-watching", nil)
	deviceRoute.Header.Set("Authorization", "Bearer "+adminToken)
	w = httptest.NewRecorder()
	app.Router.ServeHTTP(w, deviceRoute)
	must.Status(t, w, http.StatusOK)
}

func TestDeviceTokenAuth_ThrottlesLastUsedWrites(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Owner", "owner@example.com", false)
	token := createTestDevice(t, app, user.ID, "TV", "android_tv")

	device, err := app.Queries.GetDeviceByTokenHash(context.Background(), hashDeviceToken(token))
	must.NoErr(t, err, "lookup device")

	// Backdate last_used_at so the first request visibly bumps it. The
	// timestamp must stay inside the inactivity cutoff or the middleware
	// would revoke the device instead.
	backdated := time.Now().UTC().Add(-time.Hour).Format(sqliteTimeLayout)
	_, err = app.DB.Exec("UPDATE devices SET last_used_at = ? WHERE id = ?", backdated, device.ID)
	must.NoErr(t, err, "backdate last_used_at")

	makeRequest := func() {
		req := httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		app.Router.ServeHTTP(w, req)
		must.Status(t, w, http.StatusOK)
	}

	makeRequest()
	first, err := app.Queries.GetDeviceByTokenHash(context.Background(), hashDeviceToken(token))
	must.NoErr(t, err, "lookup after first request")
	if first.LastUsedAt == backdated {
		t.Fatal("first request did not update last_used_at")
	}

	// Backdate again: within the throttle window no further write happens.
	_, err = app.DB.Exec("UPDATE devices SET last_used_at = ? WHERE id = ?", backdated, device.ID)
	must.NoErr(t, err, "backdate last_used_at")

	makeRequest()
	second, err := app.Queries.GetDeviceByTokenHash(context.Background(), hashDeviceToken(token))
	must.NoErr(t, err, "lookup after second request")
	if second.LastUsedAt != backdated {
		t.Fatalf("second request wrote last_used_at = %q despite throttle", second.LastUsedAt)
	}
}

// A user row that is gone means a stale session (401); any other failure to
// read the admin flag is the server's (500), not the caller's.
func TestRequireAdmin_SeparatesStaleSessionsFromDatabaseFailures(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Admin", "require-admin@example.com", true)
	gone := createTestUser(t, app, "Gone", "require-gone@example.com", false)
	adminRouter := authenticatedRouter(t, app, admin.ID)
	goneRouter := authenticatedRouter(t, app, gone.ID)

	err := app.Queries.DeleteUser(context.Background(), gone.ID)
	must.NoErr(t, err)
	w := serveRequest(t, goneRouter, http.MethodGet, "/api/admin/users", "")
	must.Status(t, w, http.StatusUnauthorized, "deleted user")

	// The session read is served from the session cache, so only the admin
	// check reaches the closed database.
	err = app.DB.Close()
	must.NoErr(t, err)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/users", nil)
	w = httptest.NewRecorder()
	adminRouter.ServeHTTP(w, req)
	assertOpenAPIExchange(t, "adminGetUsers", req, w)
	must.Status(t, w, http.StatusInternalServerError, "database failure")
}
