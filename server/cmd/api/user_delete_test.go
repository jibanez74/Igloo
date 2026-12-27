package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"igloo/cmd/internal/must"
)

func TestDeleteUserAccount_RemovesTheUploadedAvatar(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Leaving", "leaving@example.com", false)
	uploaded := uploadAvatarAs(t, app, user.ID)

	req := httptest.NewRequest(http.MethodDelete, "/api/user", nil)
	serveOpenAPIExchange(t, authenticatedRouter(t, app, user.ID), "deleteUserAccount", req, http.StatusOK)

	if _, err := os.Stat(uploaded); !os.IsNotExist(err) {
		t.Fatalf("avatar %s after account deletion: %v, want it removed", uploaded, err)
	}
}

func TestDeleteUserAccount_StopsTheUsersPersonalHLSSessions(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Leaving Mid-Film", "leaving-mid-film@example.com", false)
	session := &HLSSession{Media: movieRef(1), OwnerUserID: user.ID, TempDir: t.TempDir()}
	app.HLS.sessions.Set("leaving", session, hlsPersonalSessionTTL)

	req := httptest.NewRequest(http.MethodDelete, "/api/user", nil)
	serveOpenAPIExchange(t, authenticatedRouter(t, app, user.ID), "deleteUserAccount", req, http.StatusOK)

	if !session.stopped() {
		t.Fatal("the deleted account's HLS session was left running")
	}
	if app.HLS.sessions.ItemCount() != 0 {
		t.Fatal("the deleted account's HLS session is still cached")
	}
}

func TestDeleteUserAccount_RefusesAdminsAndEndsTheSession(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Admin", "admin@example.com", true)
	member := createTestUser(t, app, "Member", "member@example.com", false)

	w := httptest.NewRecorder()
	authenticatedRouter(t, app, admin.ID).ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/user", nil))
	must.Status(t, w, http.StatusForbidden)
	_, err := app.Queries.GetUser(context.Background(), admin.ID)
	must.NoErr(t, err, "admin row after refused delete")

	memberHandler := authenticatedRouter(t, app, member.ID)
	w = httptest.NewRecorder()
	memberHandler.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/user", nil))
	must.Status(t, w, http.StatusOK)
	_, err = app.Queries.GetUser(context.Background(), member.ID)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("member row after delete: %v, want sql.ErrNoRows", err)
	}

	// The same cookie is now anonymous: the session was destroyed with the account.
	w = httptest.NewRecorder()
	memberHandler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/devices/", nil))
	must.Status(t, w, http.StatusUnauthorized)
}

// Devices cascade away with their user, so the cached bearer resolution has to
// go with them; otherwise a deleted user's token keeps authenticating.
func TestDeleteUserAccount_InvalidatesDeviceTokens(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Leaving", "leaving@example.com", false)
	token := createTestDevice(t, app, user.ID, "Phone", "android")

	req := httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)
	must.Status(t, w, http.StatusOK)

	req = httptest.NewRequest(http.MethodDelete, "/api/user/", nil)
	req.AddCookie(newAuthSessionCookie(t, app, user.ID))
	serveOpenAPIExchange(t, app.Router, "deleteUserAccount", req, http.StatusOK)

	req = httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)
	must.Status(t, w, http.StatusUnauthorized)
}
