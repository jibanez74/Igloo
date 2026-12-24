package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"igloo/cmd/internal/database"
	"igloo/cmd/internal/must"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

type authUserResponse struct {
	Error   bool   `json:"error"`
	Message string `json:"message"`
	Data    struct {
		User struct {
			ID      int64  `json:"id"`
			Name    string `json:"name"`
			Email   string `json:"email"`
			IsAdmin bool   `json:"is_admin"`
		} `json:"user"`
	} `json:"data"`
}

func decodeAuthUserResponse(t *testing.T, w *httptest.ResponseRecorder) authUserResponse {
	t.Helper()

	var resp authUserResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode auth user response: %v\nbody=%s", err, w.Body.String())
	}
	return resp
}

func TestGetCurrentAuthUser_HTTPReturnsUnauthorizedWhenUnauthenticated(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	w := serveRequest(t, app.Router, http.MethodGet, "/api/auth/user", "")

	must.Status(t, w, http.StatusUnauthorized)

	resp := decodeAuthUserResponse(t, w)
	if !resp.Error || resp.Message != notAuthorizedMessage {
		t.Fatalf("response = %+v, want not authorized error", resp)
	}
}

func TestGetCurrentAuthUser_HTTPReturnsCurrentUser(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Requester", "requester@example.com", false)
	req := httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
	req.AddCookie(newAuthSessionCookie(t, app, user.ID))
	w := serveOpenAPIExchange(t, app.Router, "getCurrentAuthUser", req, http.StatusOK)

	resp := decodeAuthUserResponse(t, w)
	if resp.Error {
		t.Fatalf("expected success response: %+v", resp)
	}
	if resp.Data.User.ID != user.ID || resp.Data.User.Email != user.Email {
		t.Fatalf("user = %+v, want id=%d email=%q", resp.Data.User, user.ID, user.Email)
	}
}

func TestGetCurrentAuthUser_HTTPReturnsUnauthorizedForStaleSession(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
	req.AddCookie(newAuthSessionCookie(t, app, 999))
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusUnauthorized)

	resp := decodeAuthUserResponse(t, w)
	if !resp.Error || resp.Message != notAuthorizedMessage {
		t.Fatalf("response = %+v, want not authorized error", resp)
	}
}

// The web client tells its other tabs who signed in from this answer.
func TestAuthenticateUser_AnswersWithTheUser(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Web User", "web@example.com", true)
	_, err := app.Queries.UpdateUserPin(context.Background(), database.UpdateUserPinParams{
		Pin: sql.NullString{String: "1234", Valid: true},
		ID:  user.ID,
	})
	must.NoErr(t, err, "set pin")

	login := func(password string, wantStatus int) (*httptest.ResponseRecorder, json.RawMessage) {
		body := fmt.Sprintf(`{"email":"web@example.com","password":%q}`, password)
		req := newOpenAPIJSONRequest(http.MethodPost, "/api/auth/login", body)
		w := serveOpenAPIExchange(t, app.Router, "authenticateUser", req, wantStatus)
		return w, decodeData(t, w)
	}

	_, refused := login("wrong-password", http.StatusUnauthorized)
	if refused != nil {
		t.Fatalf("refused login carries data: %s", refused)
	}

	w, data := login(testUserPassword, http.StatusOK)
	if got := decodeAuthUserResponse(t, w).Data.User.ID; got != user.ID {
		t.Fatalf("login user id = %d, want %d", got, user.ID)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
	req.AddCookie(renewedSessionCookie(t, app, w))
	current := httptest.NewRecorder()
	app.Router.ServeHTTP(current, req)
	must.Status(t, current, http.StatusOK)
	if want := decodeData(t, current); string(data) != string(want) {
		t.Fatalf("login data = %s, want what /api/auth/user answers: %s", data, want)
	}
}

func decodeData(t *testing.T, w *httptest.ResponseRecorder) json.RawMessage {
	t.Helper()

	var resp struct {
		Data json.RawMessage `json:"data"`
	}
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	must.NoErr(t, err, "decode response")
	return resp.Data
}

func TestLogout_DeviceTokenRevokesDevice(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "TV User", "tv@example.com", false)
	token := createTestDevice(t, app, user.ID, "TV", "android_tv")

	device, err := app.Queries.GetDeviceByTokenHash(context.Background(), hashDeviceToken(token))
	must.NoErr(t, err, "get device by token hash")
	lastSeenKey := strconv.FormatInt(device.ID, 10)
	app.DeviceLastSeen.SetDefault(lastSeenKey, struct{}{})

	req := httptest.NewRequest(http.MethodDelete, "/api/auth/logout", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := serveOpenAPIExchange(t, app.Router, "destroySession", req, http.StatusOK)

	if _, found := app.DeviceLastSeen.Get(lastSeenKey); found {
		t.Fatal("DeviceLastSeen cache entry should be evicted after device logout")
	}

	// The token must be dead after logout.
	req = httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusUnauthorized)
}

func TestLogout_SessionCookieDoesNotRevokeDevices(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Web User", "web@example.com", false)
	token := createTestDevice(t, app, user.ID, "Phone", "android")

	req := httptest.NewRequest(http.MethodDelete, "/api/auth/logout", nil)
	req.AddCookie(newAuthSessionCookie(t, app, user.ID))
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusOK)

	// A browser logout must not revoke the user's paired devices.
	req = httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusOK)
}

func TestAuthenticateDevice_IssuesToken(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	createTestUser(t, app, "Device User", "device@example.com", false)

	body := fmt.Sprintf(`{"email":"device@example.com","password":%q,"device_name":"Pixel","platform":"android"}`, testUserPassword)
	req := newOpenAPIJSONRequest(http.MethodPost, "/api/auth/device-login", body)
	// A client whose token was revoked still sends it; the login must
	// authenticate the credentials instead of rejecting the stale token.
	req.Header.Set("Authorization", "Bearer "+deviceTokenPrefix+"stale-token")
	w := serveOpenAPIExchange(t, app.Router, "authenticateDevice", req, http.StatusOK)

	var resp quickConnectRedeemResponse
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	must.NoErr(t, err, "decode device login response")
	if !strings.HasPrefix(resp.Data.Token, deviceTokenPrefix) {
		t.Fatalf("token = %q, want %q prefix", resp.Data.Token, deviceTokenPrefix)
	}

	// The device login must not create a session cookie.
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == app.SessionManager.Cookie.Name && cookie.Value != "" {
			t.Fatalf("device login set a session cookie: %v", cookie)
		}
	}
}

func TestAuthenticateDevice_IsRateLimited(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	body := `{"email":"nobody@example.com","password":"wrong","device_name":"Pixel"}`
	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/device-login", strings.NewReader(body))
		w := httptest.NewRecorder()
		app.Router.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, w.Code)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/api/auth/device-login", strings.NewReader(body))
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)
	must.Status(t, w, http.StatusTooManyRequests, "11th attempt")
	if got, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || got < 1 || got > 300 {
		t.Fatalf("Retry-After = %q, want whole seconds within the 5-minute window", w.Header().Get("Retry-After"))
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
