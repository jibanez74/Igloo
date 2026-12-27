package main

import (
	"context"
	"encoding/json"
	"fmt"
	"igloo/cmd/internal/must"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type deviceListResponse struct {
	Data struct {
		Devices []struct {
			ID         int64   `json:"id"`
			Name       string  `json:"name"`
			Platform   string  `json:"platform"`
			AppVersion *string `json:"app_version"`
		} `json:"devices"`
	} `json:"data"`
}

func TestGetDevices_SessionListsOwnDevices(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Owner", "owner@example.com", false)
	other := createTestUser(t, app, "Other", "other@example.com", false)
	createTestDevice(t, app, user.ID, "Living Room TV", "android_tv")
	createTestDevice(t, app, other.ID, "Other Phone", "ios")

	req := httptest.NewRequest(http.MethodGet, "/api/devices", nil)
	req.AddCookie(newAuthSessionCookie(t, app, user.ID))
	w := serveOpenAPIExchange(t, app.Router, "getDevices", req, http.StatusOK)

	var resp deviceListResponse
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	must.NoErr(t, err, "decode devices response")

	if len(resp.Data.Devices) != 1 {
		t.Fatalf("devices = %d, want 1 (only own devices)", len(resp.Data.Devices))
	}
	if resp.Data.Devices[0].Name != "Living Room TV" {
		t.Fatalf("device = %+v, want own device", resp.Data.Devices[0])
	}
}

func TestDeviceRoutes_RejectDeviceTokenAuth(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Owner", "owner@example.com", false)
	token := createTestDevice(t, app, user.ID, "Living Room TV", "android_tv")

	device, err := app.Queries.GetDeviceByTokenHash(context.Background(), hashDeviceToken(token))
	must.NoErr(t, err, "lookup device")

	tests := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "list", method: http.MethodGet, path: "/api/devices"},
		{name: "rename", method: http.MethodPatch, path: fmt.Sprintf("/api/devices/%d", device.ID), body: `{"name":"Renamed"}`},
		{name: "revoke", method: http.MethodDelete, path: fmt.Sprintf("/api/devices/%d", device.ID)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var reader io.Reader
			if tc.body != "" {
				reader = strings.NewReader(tc.body)
			}
			req := httptest.NewRequest(tc.method, tc.path, reader)
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			app.Router.ServeHTTP(w, req)

			if w.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s with bearer status = %d, want 401, body = %s", tc.method, tc.path, w.Code, w.Body.String())
			}
		})
	}

	// The rejected requests must have had no side effects.
	unchanged, err := app.Queries.GetDeviceByTokenHash(context.Background(), hashDeviceToken(token))
	must.NoErr(t, err, "lookup device after rejected requests")
	var unchangedName string
	err = app.DB.QueryRow("SELECT name FROM devices WHERE id = ?", unchanged.ID).Scan(&unchangedName)
	must.NoErr(t, err)
	if unchangedName != "Living Room TV" {
		t.Fatalf("name = %q, want unchanged %q", unchangedName, "Living Room TV")
	}

	req := httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)
	must.Status(t, w, http.StatusOK, "token after rejected revoke (device must not be deleted)")
}

func TestRevokeDevice_InvalidatesToken(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Owner", "owner@example.com", false)
	token := createTestDevice(t, app, user.ID, "Old Tablet", "android")

	device, err := app.Queries.GetDeviceByTokenHash(context.Background(), hashDeviceToken(token))
	must.NoErr(t, err, "lookup device")

	// Authenticate once first so the token is resolved and cached; revocation
	// has to invalidate that entry, not just the row.
	req := httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)
	must.Status(t, w, http.StatusOK)

	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/devices/%d", device.ID), nil)
	req.AddCookie(newAuthSessionCookie(t, app, user.ID))
	serveOpenAPIExchange(t, app.Router, "revokeDevice", req, http.StatusOK)

	// The revoked token no longer authenticates.
	req = httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)
	must.Status(t, w, http.StatusUnauthorized)
}

func TestRevokeDevice_CannotRevokeOtherUsersDevice(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	owner := createTestUser(t, app, "Owner", "owner@example.com", false)
	attacker := createTestUser(t, app, "Attacker", "attacker@example.com", false)
	token := createTestDevice(t, app, owner.ID, "TV", "android_tv")

	device, err := app.Queries.GetDeviceByTokenHash(context.Background(), hashDeviceToken(token))
	must.NoErr(t, err, "lookup device")

	req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/devices/%d", device.ID), nil)
	req.AddCookie(newAuthSessionCookie(t, app, attacker.ID))
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusNotFound)
}

func TestRenameDevice_CannotRenameOtherUsersDevice(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	owner := createTestUser(t, app, "Owner", "owner@example.com", false)
	attacker := createTestUser(t, app, "Attacker", "attacker@example.com", false)
	token := createTestDevice(t, app, owner.ID, "TV", "android_tv")

	device, err := app.Queries.GetDeviceByTokenHash(context.Background(), hashDeviceToken(token))
	must.NoErr(t, err, "lookup device")

	body := `{"name":"Hacked"}`
	req := httptest.NewRequest(http.MethodPatch, fmt.Sprintf("/api/devices/%d", device.ID), strings.NewReader(body))
	req.AddCookie(newAuthSessionCookie(t, app, attacker.ID))
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusNotFound)

	unchanged, err := app.Queries.GetDeviceByTokenHash(context.Background(), hashDeviceToken(token))
	must.NoErr(t, err, "lookup device after rename attempt")
	var unchangedName string
	err = app.DB.QueryRow("SELECT name FROM devices WHERE id = ?", unchanged.ID).Scan(&unchangedName)
	must.NoErr(t, err)
	if unchangedName != "TV" {
		t.Fatalf("name = %q, want unchanged %q", unchangedName, "TV")
	}
}

// A request already looking the device up when it is revoked used to cache it
// after, so the token went on working until that entry expired.
func TestForgetDevice_KeepsOutALookupInFlight(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()
	user := createTestUser(t, app, "Owner", "owner@example.com", false)
	token := createTestDevice(t, app, user.ID, "Tablet", "android")
	tokenHash := hashDeviceToken(token)
	device, err := app.Queries.GetDeviceByTokenHash(t.Context(), tokenHash)
	must.NoErr(t, err, "look up device")

	// Holding the only connection keeps the request inside its lookup.
	conn, err := app.DB.Conn(t.Context())
	must.NoErr(t, err, "hold the connection")
	waitsBefore := app.DB.Stats().WaitCount
	served := make(chan struct{})
	go func() {
		defer close(served)
		req := httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		app.Router.ServeHTTP(httptest.NewRecorder(), req)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for app.DB.Stats().WaitCount == waitsBefore {
		if time.Now().After(deadline) {
			t.Fatal("the request never asked for the device")
		}
		time.Sleep(time.Millisecond)
	}

	app.forgetDevice(device.ID)
	err = conn.Close()
	must.NoErr(t, err, "release the connection")
	<-served

	_, cached := app.DeviceAuthCache.get(tokenHash)
	if cached {
		t.Fatal("a lookup that began before the revoke cached the device after it")
	}
}
