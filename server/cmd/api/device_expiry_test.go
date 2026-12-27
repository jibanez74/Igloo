package main

import (
	"context"
	"database/sql"
	"errors"
	"igloo/cmd/internal/must"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func setDeviceLastUsedForTest(t *testing.T, app *Application, token, lastUsedAt string) {
	t.Helper()

	res, err := app.DB.Exec("UPDATE devices SET last_used_at = ? WHERE token_hash = ?", lastUsedAt, hashDeviceToken(token))
	must.NoErr(t, err, "update last_used_at")

	rows, err := res.RowsAffected()
	must.NoErr(t, err, "rows affected")
	if rows != 1 {
		t.Fatalf("rows affected = %d, want 1", rows)
	}
}

func TestDeviceTokenAuth_RejectsAndDeletesStaleDevice(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Owner", "owner@example.com", false)
	token := createTestDevice(t, app, user.ID, "Attic TV", "android_tv")
	setDeviceLastUsedForTest(t, app, token, "2020-01-01 00:00:00")

	req := httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusUnauthorized)

	// The stale device row is revoked on the spot, not just rejected.
	_, err := app.Queries.GetDeviceByTokenHash(context.Background(), hashDeviceToken(token))
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("lookup after stale rejection err = %v, want sql.ErrNoRows", err)
	}
}

func TestDeviceTokenAuth_DeviceInsideCutoffAuthenticates(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Owner", "owner@example.com", false)
	token := createTestDevice(t, app, user.ID, "Bedroom TV", "android_tv")

	// A day inside the cutoff must still authenticate; guards against an
	// inverted staleness comparison.
	lastUsed := time.Now().UTC().Add(-deviceInactivityTTL + 24*time.Hour).Format(sqliteTimeLayout)
	setDeviceLastUsedForTest(t, app, token, lastUsed)

	req := httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusOK)
}

func TestSweepStaleDevices_RemovesOnlyStaleRows(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Owner", "owner@example.com", false)
	staleToken := createTestDevice(t, app, user.ID, "Old TV", "android_tv")
	freshToken := createTestDevice(t, app, user.ID, "New Phone", "ios")
	setDeviceLastUsedForTest(t, app, staleToken, "2020-01-01 00:00:00")

	app.sweepStaleDevices(context.Background())

	_, err := app.Queries.GetDeviceByTokenHash(context.Background(), hashDeviceToken(staleToken))
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("stale device lookup err = %v, want sql.ErrNoRows", err)
	}

	fresh, err := app.Queries.GetDeviceByTokenHash(context.Background(), hashDeviceToken(freshToken))
	if err != nil {
		t.Fatalf("fresh device lookup err = %v, want it to survive the sweep", err)
	}
	var freshName string
	err = app.DB.QueryRow("SELECT name FROM devices WHERE id = ?", fresh.ID).Scan(&freshName)
	must.NoErr(t, err)
	if freshName != "New Phone" {
		t.Fatalf("fresh device = %+v, want New Phone", fresh)
	}
}

// The first sweep comes at once, not an interval later. Shutdown then ends the
// context and waits for the sweeper, so it has to return promptly.
func TestRunDeviceExpirySweeper_SweepsFirstAndStopsWhenCanceled(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Owner", "owner@example.com", false)
	token := createTestDevice(t, app, user.ID, "Old TV", "android_tv")
	setDeviceLastUsedForTest(t, app, token, "2020-01-01 00:00:00")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		app.runDeviceExpirySweeper(ctx)
		close(done)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := app.Queries.GetDeviceByTokenHash(t.Context(), hashDeviceToken(token))
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		must.NoErr(t, err)
		if time.Now().After(deadline) {
			t.Fatal("the stale device was not swept at the start")
		}
		time.Sleep(5 * time.Millisecond)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("device expiry sweeper did not stop after its context was canceled")
	}
}
