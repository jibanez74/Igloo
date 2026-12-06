package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/must"
)

func TestValidatePin(t *testing.T) {
	cases := []struct {
		name    string
		pin     string
		wantErr bool
	}{
		{"four digits", "1234", false},
		{"all zeros", "0000", false},
		{"too short", "123", true},
		{"too long", "12345", true},
		{"letter", "12a4", true},
		{"space", "12 4", true},
		{"empty", "", true},
		{"non-ascii digits", "١٢٣٤", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validatePin(tc.pin)
			if tc.wantErr && err == nil {
				t.Fatalf("validatePin(%q) = nil, want error", tc.pin)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("validatePin(%q) = %v, want nil", tc.pin, err)
			}
		})
	}
}

func storedPin(t *testing.T, app *Application, userID int64) sql.NullString {
	t.Helper()
	user, err := app.Queries.GetUser(context.Background(), userID)
	must.NoErr(t, err, "GetUser")
	return user.Pin
}

type pinUserEnvelope struct {
	Data struct {
		User struct {
			HasPin bool `json:"has_pin"`
		} `json:"user"`
	} `json:"data"`
}

func decodeHasPin(t *testing.T, body []byte) bool {
	t.Helper()
	var env pinUserEnvelope
	err := json.Unmarshal(body, &env)
	if err != nil {
		t.Fatalf("decode user envelope: %v\nbody=%s", err, string(body))
	}
	return env.Data.User.HasPin
}

func TestUserPinHandlers_ConformToOpenAPI(t *testing.T) {
	app := setupSessionTestApp(t)

	user := createTestUser(t, app, "Contract User", "contract@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)

	updateReq := newOpenAPIJSONRequest(http.MethodPut, "/api/user/pin", `{"pin":"1234"}`)
	updateResponse := httptest.NewRecorder()
	handler.ServeHTTP(updateResponse, updateReq)
	must.Status(t, updateResponse, http.StatusOK)
	assertOpenAPIExchange(t, "updateUserPin", updateReq, updateResponse)
	if !decodeHasPin(t, updateResponse.Body.Bytes()) {
		t.Fatalf("expected has_pin true in response: %s", updateResponse.Body.String())
	}
	if pin := storedPin(t, app, user.ID); !pin.Valid || pin.String != "1234" {
		t.Fatalf("expected stored pin 1234, got valid=%v %q", pin.Valid, pin.String)
	}
	if strings.Contains(updateResponse.Body.String(), `"pin":"1234"`) {
		t.Fatalf("plaintext pin leaked in user response: %s", updateResponse.Body.String())
	}

	getReq := httptest.NewRequest(http.MethodGet, "/api/user/pin", nil)
	getResponse := httptest.NewRecorder()
	handler.ServeHTTP(getResponse, getReq)
	must.Status(t, getResponse, http.StatusOK)
	assertOpenAPIExchange(t, "getUserPin", getReq, getResponse)

	verifyReq := newOpenAPIJSONRequest(http.MethodPost, "/api/user/pin/verify", `{"pin":"1234"}`)
	verifyResponse := httptest.NewRecorder()
	handler.ServeHTTP(verifyResponse, verifyReq)
	must.Status(t, verifyResponse, http.StatusOK)
	assertOpenAPIExchange(t, "verifyUserPin", verifyReq, verifyResponse)
}

func TestUpdateUserPin_SetViaDeviceToken(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "TV Owner", "tv@example.com", false)
	token := createTestDevice(t, app, user.ID, "TV", "android_tv")

	req := httptest.NewRequest(http.MethodPut, "/api/user/pin", strings.NewReader(`{"pin":"4321"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusOK)

	pin := storedPin(t, app, user.ID)
	if !pin.Valid || pin.String != "4321" {
		t.Fatalf("expected stored pin 4321, got valid=%v %q", pin.Valid, pin.String)
	}
}

func TestUpdateUserPin_InvalidFormatRejected(t *testing.T) {
	cases := []string{
		`{"pin":"123"}`,
		`{"pin":"12345"}`,
		`{"pin":"12a4"}`,
		`{"pin":"1234","current_pin":"ab"}`,
	}

	app := setupSessionTestApp(t)

	user := createTestUser(t, app, "Regular", "regular@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)

	for _, body := range cases {
		w := serveRequest(t, handler, http.MethodPut, "/api/user/pin", body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("body %s: expected 400, got %d: %s", body, w.Code, w.Body.String())
		}
	}

	pin := storedPin(t, app, user.ID)
	if pin.Valid {
		t.Fatalf("expected pin unchanged (NULL), got %q", pin.String)
	}
}

func TestUpdateUserPin_ChangeRequiresCurrentPin(t *testing.T) {
	app := setupSessionTestApp(t)

	user := createTestUser(t, app, "Regular", "regular@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)

	seed := serveRequest(t, handler, http.MethodPut, "/api/user/pin", `{"pin":"1234"}`)
	must.Status(t, seed, http.StatusOK)

	missing := serveRequest(t, handler, http.MethodPut, "/api/user/pin", `{"pin":"5678"}`)
	must.Status(t, missing, http.StatusBadRequest)

	malformed := serveRequest(t, handler, http.MethodPut, "/api/user/pin", `{"pin":"5678","current_pin":"12a4"}`)
	must.Status(t, malformed, http.StatusBadRequest)

	wrong := serveRequest(t, handler, http.MethodPut, "/api/user/pin", `{"pin":"5678","current_pin":"0000"}`)
	must.Status(t, wrong, http.StatusUnauthorized)

	correct := serveRequest(t, handler, http.MethodPut, "/api/user/pin", `{"pin":"5678","current_pin":"1234"}`)
	must.Status(t, correct, http.StatusOK)

	pin := storedPin(t, app, user.ID)
	if !pin.Valid || pin.String != "5678" {
		t.Fatalf("expected stored pin 5678, got valid=%v %q", pin.Valid, pin.String)
	}
}

func TestUpdateUserPin_RemoveClearsPin(t *testing.T) {
	app := setupSessionTestApp(t)

	user := createTestUser(t, app, "Regular", "regular@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)

	seed := serveRequest(t, handler, http.MethodPut, "/api/user/pin", `{"pin":"1234"}`)
	must.Status(t, seed, http.StatusOK)

	remove := serveRequest(t, handler, http.MethodPut, "/api/user/pin", `{"pin":"","current_pin":"1234"}`)
	must.Status(t, remove, http.StatusOK)
	if decodeHasPin(t, remove.Body.Bytes()) {
		t.Fatalf("expected has_pin false after removal: %s", remove.Body.String())
	}

	pin := storedPin(t, app, user.ID)
	if pin.Valid {
		t.Fatalf("expected pin NULL after removal, got %q", pin.String)
	}
}

func TestUpdateUserPin_RemoveWhenUnsetIsIdempotent(t *testing.T) {
	app := setupSessionTestApp(t)

	user := createTestUser(t, app, "Regular", "regular@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)

	w := serveRequest(t, handler, http.MethodPut, "/api/user/pin", `{"pin":""}`)
	must.Status(t, w, http.StatusOK)
}

func TestGetUserPin_SessionOnly(t *testing.T) {
	app := setupSessionTestApp(t)

	user := createTestUser(t, app, "Regular", "regular@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)

	empty := serveRequest(t, handler, http.MethodGet, "/api/user/pin", "")
	must.Status(t, empty, http.StatusOK)
	if !strings.Contains(empty.Body.String(), `"pin":null`) {
		t.Fatalf("expected pin null when unset, got: %s", empty.Body.String())
	}

	seed := serveRequest(t, handler, http.MethodPut, "/api/user/pin", `{"pin":"1234"}`)
	must.Status(t, seed, http.StatusOK)

	get := serveRequest(t, handler, http.MethodGet, "/api/user/pin", "")
	must.Status(t, get, http.StatusOK)
	if !strings.Contains(get.Body.String(), `"pin":"1234"`) {
		t.Fatalf("expected pin 1234 for session read, got: %s", get.Body.String())
	}
	cacheControl := get.Header().Get("Cache-Control")
	if cacheControl != "private, no-store" {
		t.Fatalf("expected private no-store cache policy, got %q", cacheControl)
	}
}

func TestGetUserPin_RejectsDeviceToken(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "TV Owner", "tv@example.com", false)
	token := createTestDevice(t, app, user.ID, "TV", "android_tv")

	_, err := app.Queries.UpdateUserPin(context.Background(), database.UpdateUserPinParams{
		Pin: sql.NullString{String: "1234", Valid: true},
		ID:  user.ID,
	})
	must.NoErr(t, err, "seed pin")

	req := httptest.NewRequest(http.MethodGet, "/api/user/pin", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusUnauthorized)
	if strings.Contains(w.Body.String(), "1234") {
		t.Fatalf("pin leaked to device token: %s", w.Body.String())
	}
}

func TestVerifyUserPin(t *testing.T) {
	app := setupSessionTestApp(t)

	user := createTestUser(t, app, "Regular", "regular@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)

	noPin := serveRequest(t, handler, http.MethodPost, "/api/user/pin/verify", `{"pin":"1234"}`)
	must.Status(t, noPin, http.StatusBadRequest)

	seed := serveRequest(t, handler, http.MethodPut, "/api/user/pin", `{"pin":"1234"}`)
	must.Status(t, seed, http.StatusOK)

	malformed := serveRequest(t, handler, http.MethodPost, "/api/user/pin/verify", `{"pin":"12"}`)
	must.Status(t, malformed, http.StatusBadRequest)

	correct := serveRequest(t, handler, http.MethodPost, "/api/user/pin/verify", `{"pin":"1234"}`)
	must.Status(t, correct, http.StatusOK)
	if !strings.Contains(correct.Body.String(), `"valid":true`) {
		t.Fatalf("expected valid true, got: %s", correct.Body.String())
	}

	wrong := serveRequest(t, handler, http.MethodPost, "/api/user/pin/verify", `{"pin":"0000"}`)
	must.Status(t, wrong, http.StatusOK)
	if !strings.Contains(wrong.Body.String(), `"valid":false`) {
		t.Fatalf("expected valid false, got: %s", wrong.Body.String())
	}
}

func TestVerifyUserPin_ViaDeviceToken(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "TV Owner", "tv@example.com", false)
	token := createTestDevice(t, app, user.ID, "TV", "android_tv")

	_, err := app.Queries.UpdateUserPin(context.Background(), database.UpdateUserPinParams{
		Pin: sql.NullString{String: "1234", Valid: true},
		ID:  user.ID,
	})
	must.NoErr(t, err, "seed pin")

	req := httptest.NewRequest(http.MethodPost, "/api/user/pin/verify", strings.NewReader(`{"pin":"1234"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusOK)
	if !strings.Contains(w.Body.String(), `"valid":true`) {
		t.Fatalf("expected valid true, got: %s", w.Body.String())
	}
}

func TestPinAttempts_RateLimited(t *testing.T) {
	app := setupSessionTestApp(t)

	user := createTestUser(t, app, "Regular", "regular@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)

	seed := serveRequest(t, handler, http.MethodPut, "/api/user/pin", `{"pin":"1234"}`)
	must.Status(t, seed, http.StatusOK)

	for i := 0; i < pinAttemptLimit; i++ {
		w := serveRequest(t, handler, http.MethodPost, "/api/user/pin/verify", `{"pin":"0000"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("attempt %d: expected 200, got %d: %s", i+1, w.Code, w.Body.String())
		}
	}

	limited := serveRequest(t, handler, http.MethodPost, "/api/user/pin/verify", `{"pin":"0000"}`)
	if limited.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after %d attempts, got %d: %s", pinAttemptLimit, limited.Code, limited.Body.String())
	}

	// The bucket is shared with change/remove so the limiter cannot be
	// bypassed by guessing through the update endpoint instead.
	change := serveRequest(t, handler, http.MethodPut, "/api/user/pin", `{"pin":"5678","current_pin":"1234"}`)
	must.Status(t, change, http.StatusTooManyRequests)
	for _, w := range []*httptest.ResponseRecorder{limited, change} {
		if got, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || got < 1 || got > 60 {
			t.Fatalf("Retry-After = %q, want whole seconds within the 1-minute window", w.Header().Get("Retry-After"))
		}
	}
}

func TestGetCurrentAuthUser_IncludesHasPin(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "TV Owner", "tv@example.com", false)
	token := createTestDevice(t, app, user.ID, "TV", "android_tv")

	fetchHasPin := func() (bool, string) {
		req := httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		app.Router.ServeHTTP(w, req)
		must.Status(t, w, http.StatusOK)
		return decodeHasPin(t, w.Body.Bytes()), w.Body.String()
	}

	hasPin, body := fetchHasPin()
	if hasPin {
		t.Fatalf("expected has_pin false before setting, got: %s", body)
	}

	_, err := app.Queries.UpdateUserPin(context.Background(), database.UpdateUserPinParams{
		Pin: sql.NullString{String: "1234", Valid: true},
		ID:  user.ID,
	})
	must.NoErr(t, err, "seed pin")

	hasPin, body = fetchHasPin()
	if !hasPin {
		t.Fatalf("expected has_pin true after setting, got: %s", body)
	}
	if strings.Contains(body, "1234") {
		t.Fatalf("plaintext pin leaked in auth user response: %s", body)
	}
}
