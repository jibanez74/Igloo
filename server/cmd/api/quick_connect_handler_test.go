package main

import (
	"context"
	"encoding/json"
	"fmt"
	"igloo/cmd/internal/must"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type quickConnectInitiateResponse struct {
	Data struct {
		Code                string `json:"code"`
		Secret              string `json:"secret"`
		PollIntervalSeconds int    `json:"poll_interval_seconds"`
	} `json:"data"`
}

type quickConnectRedeemResponse struct {
	Data struct {
		Status string `json:"status"`
		Token  string `json:"token"`
		Device struct {
			ID       int64  `json:"id"`
			Name     string `json:"name"`
			Platform string `json:"platform"`
		} `json:"device"`
	} `json:"data"`
}

func initiateQuickConnectForTest(t *testing.T, app *Application) (string, string) {
	t.Helper()

	body := `{"device_name":"Living Room TV","platform":"android_tv","app_version":"1.0.0"}`
	req := newOpenAPIJSONRequest(http.MethodPost, "/api/quick-connect/initiate", body)
	w := serveOpenAPIExchange(t, app.Router, "initiateQuickConnect", req, http.StatusCreated)

	var resp quickConnectInitiateResponse
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	if err != nil {
		t.Fatalf("decode initiate response: %v\nbody=%s", err, w.Body.String())
	}

	if len(resp.Data.Code) != quickConnectCodeLength {
		t.Fatalf("code = %q, want %d characters", resp.Data.Code, quickConnectCodeLength)
	}
	if resp.Data.Secret == "" {
		t.Fatal("expected a device secret")
	}
	must.Eq(t, "poll interval", resp.Data.PollIntervalSeconds, quickConnectPollSeconds)

	return resp.Data.Code, resp.Data.Secret
}

func approveQuickConnectForTest(t *testing.T, app *Application, code string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()

	body := fmt.Sprintf(`{"code":%q}`, code)
	req := newOpenAPIJSONRequest(http.MethodPost, "/api/quick-connect/approve", body)
	req.AddCookie(cookie)
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)
	assertOpenAPIExchange(t, "approveQuickConnect", req, w)
	return w
}

type quickConnectLookupResponse struct {
	Data struct {
		DeviceName string  `json:"device_name"`
		Platform   string  `json:"platform"`
		AppVersion *string `json:"app_version"`
	} `json:"data"`
}

func lookupQuickConnectForTest(t *testing.T, app *Application, code string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()

	body := fmt.Sprintf(`{"code":%q}`, code)
	req := newOpenAPIJSONRequest(http.MethodPost, "/api/quick-connect/lookup", body)
	req.AddCookie(cookie)
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)
	if w.Code == http.StatusOK {
		assertOpenAPIExchange(t, "lookupQuickConnect", req, w)
	}
	return w
}

func redeemQuickConnectForTest(t *testing.T, app *Application, code, secret string) *httptest.ResponseRecorder {
	t.Helper()

	body := fmt.Sprintf(`{"code":%q,"secret":%q}`, code, secret)
	req := newOpenAPIJSONRequest(http.MethodPost, "/api/quick-connect/redeem", body)
	w := httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)
	if w.Code == http.StatusOK {
		assertOpenAPIExchange(t, "redeemQuickConnect", req, w)
	}
	return w
}

func TestQuickConnect_FullPairingFlow(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Approver", "approver@example.com", false)
	code, secret := initiateQuickConnectForTest(t, app)

	// Before approval the device sees a pending status.
	w := redeemQuickConnectForTest(t, app, code, secret)
	must.Status(t, w, http.StatusOK)
	var pending quickConnectRedeemResponse
	err := json.Unmarshal(w.Body.Bytes(), &pending)
	must.NoErr(t, err, "decode pending response")
	if pending.Data.Status != "pending" {
		t.Fatalf("status = %q, want pending", pending.Data.Status)
	}

	// The approving user first looks the code up to see which device it is.
	cookie := newAuthSessionCookie(t, app, user.ID)
	w = lookupQuickConnectForTest(t, app, strings.ToLower(code), cookie)
	must.Status(t, w, http.StatusOK)
	var lookup quickConnectLookupResponse
	err = json.Unmarshal(w.Body.Bytes(), &lookup)
	must.NoErr(t, err, "decode lookup response")
	if lookup.Data.DeviceName != "Living Room TV" || lookup.Data.Platform != "android_tv" {
		t.Fatalf("lookup device = %+v, want the initiating device", lookup.Data)
	}
	if lookup.Data.AppVersion == nil || *lookup.Data.AppVersion != "1.0.0" {
		t.Fatalf("lookup app_version = %v, want 1.0.0", lookup.Data.AppVersion)
	}

	// Codes are entered by hand, so approval must tolerate lowercase input.
	w = approveQuickConnectForTest(t, app, strings.ToLower(code), cookie)
	must.Status(t, w, http.StatusOK)

	w = redeemQuickConnectForTest(t, app, code, secret)
	must.Status(t, w, http.StatusOK)
	var approved quickConnectRedeemResponse
	err = json.Unmarshal(w.Body.Bytes(), &approved)
	must.NoErr(t, err, "decode approved response")
	if approved.Data.Status != "approved" {
		t.Fatalf("status = %q, want approved", approved.Data.Status)
	}
	if !strings.HasPrefix(approved.Data.Token, deviceTokenPrefix) {
		t.Fatalf("token = %q, want %q prefix", approved.Data.Token, deviceTokenPrefix)
	}
	if approved.Data.Device.Name != "Living Room TV" {
		t.Fatalf("device = %+v, want the initiating device", approved.Data.Device)
	}

	// The token authenticates API requests for the approving user.
	req := httptest.NewRequest(http.MethodGet, "/api/auth/user", nil)
	req.Header.Set("Authorization", "Bearer "+approved.Data.Token)
	w = httptest.NewRecorder()
	app.Router.ServeHTTP(w, req)
	must.Status(t, w, http.StatusOK)
	authResp := decodeAuthUserResponse(t, w)
	must.Eq(t, "bearer user id", authResp.Data.User.ID, user.ID)

	// The code is consumed: a second redeem cannot mint another token.
	w = redeemQuickConnectForTest(t, app, code, secret)
	must.Status(t, w, http.StatusNotFound)
}

func TestQuickConnect_RedeemRejectsWrongSecret(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Approver", "approver@example.com", false)
	code, _ := initiateQuickConnectForTest(t, app)

	w := approveQuickConnectForTest(t, app, code, newAuthSessionCookie(t, app, user.ID))
	must.Status(t, w, http.StatusOK)

	w = redeemQuickConnectForTest(t, app, code, "wrong-secret")
	must.Status(t, w, http.StatusNotFound)
}

func TestQuickConnect_ApproveUnknownCodeReturnsNotFound(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Approver", "approver@example.com", false)

	w := approveQuickConnectForTest(t, app, "ZZZZZZ", newAuthSessionCookie(t, app, user.ID))
	must.Status(t, w, http.StatusNotFound)
}

// Approving and looking up a pairing code both take a session cookie only.
func TestQuickConnect_RejectsDeviceTokenAuth(t *testing.T) {
	for _, tt := range []struct{ name, path string }{
		{"Approve", "/api/quick-connect/approve"},
		{"Lookup", "/api/quick-connect/lookup"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app := setupSessionTestApp(t)
			app.InitRouter()

			user := createTestUser(t, app, "Approver", "approver@example.com", false)
			token := createTestDevice(t, app, user.ID, "Phone", "android")

			code, _ := initiateQuickConnectForTest(t, app)

			body := fmt.Sprintf(`{"code":%q}`, code)
			req := httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			app.Router.ServeHTTP(w, req)

			must.Status(t, w, http.StatusUnauthorized)
		})
	}
}

func TestQuickConnect_LookupDoesNotBindOrConsumeCode(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Approver", "approver@example.com", false)
	cookie := newAuthSessionCookie(t, app, user.ID)
	code, secret := initiateQuickConnectForTest(t, app)

	// Repeated lookups keep returning the pending device without side effects.
	for i := 0; i < 2; i++ {
		w := lookupQuickConnectForTest(t, app, code, cookie)
		if w.Code != http.StatusOK {
			t.Fatalf("lookup #%d status = %d, want 200, body = %s", i+1, w.Code, w.Body.String())
		}
	}

	// The device still polls as pending, and approval still works afterward.
	w := redeemQuickConnectForTest(t, app, code, secret)
	var pending quickConnectRedeemResponse
	err := json.Unmarshal(w.Body.Bytes(), &pending)
	must.NoErr(t, err, "decode pending response")
	if pending.Data.Status != "pending" {
		t.Fatalf("status after lookups = %q, want pending", pending.Data.Status)
	}

	w = approveQuickConnectForTest(t, app, code, cookie)
	must.Status(t, w, http.StatusOK)
}

func TestQuickConnect_LookupUnknownCodeReturnsNotFound(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Approver", "approver@example.com", false)

	w := lookupQuickConnectForTest(t, app, "ZZZZZZ", newAuthSessionCookie(t, app, user.ID))
	must.Status(t, w, http.StatusNotFound)
}

func TestQuickConnect_LookupApprovedCodeReturnsNotFound(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Approver", "approver@example.com", false)
	cookie := newAuthSessionCookie(t, app, user.ID)
	code, _ := initiateQuickConnectForTest(t, app)

	w := approveQuickConnectForTest(t, app, code, cookie)
	must.Status(t, w, http.StatusOK)

	// An already-approved code is indistinguishable from an unknown one.
	w = lookupQuickConnectForTest(t, app, code, cookie)
	must.Status(t, w, http.StatusNotFound)
}

func TestQuickConnect_LookupSharesApproveRateLimit(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Approver", "approver@example.com", false)
	cookie := newAuthSessionCookie(t, app, user.ID)

	for i := 0; i < 10; i++ {
		w := lookupQuickConnectForTest(t, app, "AAAAAA", cookie)
		if w.Code != http.StatusNotFound {
			t.Fatalf("attempt %d status = %d, want 404", i+1, w.Code)
		}
	}

	// The bucket is shared, so both lookup and approve are now throttled.
	w := lookupQuickConnectForTest(t, app, "AAAAAA", cookie)
	must.Status(t, w, http.StatusTooManyRequests)
	w = approveQuickConnectForTest(t, app, "AAAAAA", cookie)
	must.Status(t, w, http.StatusTooManyRequests)
}

func TestQuickConnect_ExpiredCodeCannotBeApprovedOrRedeemed(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Approver", "approver@example.com", false)
	code, secret := initiateQuickConnectForTest(t, app)

	// Age the entry past its TTL from the broker's perspective.
	app.QuickConnect.now = func() time.Time { return time.Now().Add(quickConnectCodeTTL + time.Second) }

	cookie := newAuthSessionCookie(t, app, user.ID)
	w := lookupQuickConnectForTest(t, app, code, cookie)
	must.Status(t, w, http.StatusNotFound, "lookup")

	w = approveQuickConnectForTest(t, app, code, cookie)
	must.Status(t, w, http.StatusNotFound, "approve")

	w = redeemQuickConnectForTest(t, app, code, secret)
	must.Status(t, w, http.StatusNotFound, "redeem")
}

func TestNormalizeQuickConnectCode(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "lowercase", input: "xk4t7p", want: "XK4T7P"},
		{name: "surrounding whitespace", input: "  XK4T7P\n", want: "XK4T7P"},
		{name: "internal spaces", input: "XK4 T7P", want: "XK4T7P"},
		{name: "dashes", input: "xk4-t7p", want: "XK4T7P"},
		{name: "tabs", input: "XK4\tT7P", want: "XK4T7P"},
		// Only separators are dropped, so a mistyped code cannot collapse into
		// a valid one by losing characters the alphabet excludes.
		{name: "keeps excluded characters", input: "abc2340", want: "ABC2340"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := normalizeQuickConnectCode(test.input)
			if got != test.want {
				t.Fatalf("normalizeQuickConnectCode(%q) = %q, want %q", test.input, got, test.want)
			}
		})
	}
}

// Two redeems of one approved code used to both pass the broker's check and
// each create a device before either consumed the code.
func TestQuickConnect_ConcurrentRedeemIssuesOneToken(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Approver", "concurrent-approver@example.com", false)
	code, secret := initiateQuickConnectForTest(t, app)
	w := approveQuickConnectForTest(t, app, code, newAuthSessionCookie(t, app, user.ID))
	must.Status(t, w, http.StatusOK)

	// The test pool holds a single connection, so taking it blocks the first
	// redeem between the broker's claim and its device insert.
	conn, err := app.DB.Conn(context.Background())
	must.NoErr(t, err)

	firstReq := newOpenAPIJSONRequest(http.MethodPost, "/api/quick-connect/redeem", fmt.Sprintf(`{"code":%q,"secret":%q}`, code, secret))
	first := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.Router.ServeHTTP(first, firstReq)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		app.QuickConnect.mu.Lock()
		claimed := app.QuickConnect.entries[code].issuing
		app.QuickConnect.mu.Unlock()
		if claimed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first redeem never claimed the code")
		}
		time.Sleep(time.Millisecond)
	}

	second := redeemQuickConnectForTest(t, app, code, secret)
	must.Status(t, second, http.StatusOK, "concurrent redeem")
	var pending quickConnectRedeemResponse
	err = json.Unmarshal(second.Body.Bytes(), &pending)
	must.NoErr(t, err)
	if pending.Data.Status != "pending" || pending.Data.Token != "" {
		t.Fatalf("concurrent redeem = %+v, want pending without a token", pending.Data)
	}

	err = conn.Close()
	must.NoErr(t, err)
	<-done

	must.Status(t, first, http.StatusOK, "first redeem")
	assertOpenAPIExchange(t, "redeemQuickConnect", firstReq, first)
	var approved quickConnectRedeemResponse
	err = json.Unmarshal(first.Body.Bytes(), &approved)
	must.NoErr(t, err)
	if approved.Data.Status != "approved" || !strings.HasPrefix(approved.Data.Token, deviceTokenPrefix) {
		t.Fatalf("first redeem = %+v, want approved with a token", approved.Data)
	}

	w = redeemQuickConnectForTest(t, app, code, secret)
	must.Status(t, w, http.StatusNotFound)

	devices, err := app.Queries.GetDevicesByUser(context.Background(), user.ID)
	must.NoErr(t, err)
	if len(devices) != 1 {
		t.Fatalf("devices = %d, want exactly one from a single approval", len(devices))
	}
}

func TestQuickConnect_FailedIssuanceLeavesCodeRedeemable(t *testing.T) {
	app := setupSessionTestApp(t)
	app.InitRouter()

	user := createTestUser(t, app, "Approver", "retry-approver@example.com", false)
	code, secret := initiateQuickConnectForTest(t, app)
	w := approveQuickConnectForTest(t, app, code, newAuthSessionCookie(t, app, user.ID))
	must.Status(t, w, http.StatusOK)

	_, err := app.DB.Exec(`CREATE TRIGGER fail_device_insert BEFORE INSERT ON devices BEGIN SELECT RAISE(FAIL, 'device storage failure'); END`)
	must.NoErr(t, err)

	w = redeemQuickConnectForTest(t, app, code, secret)
	must.Status(t, w, http.StatusInternalServerError)

	_, err = app.DB.Exec(`DROP TRIGGER fail_device_insert`)
	must.NoErr(t, err)

	// The claim was released, so the device's next poll succeeds.
	w = redeemQuickConnectForTest(t, app, code, secret)
	must.Status(t, w, http.StatusOK)
	var approved quickConnectRedeemResponse
	err = json.Unmarshal(w.Body.Bytes(), &approved)
	must.NoErr(t, err)
	if approved.Data.Status != "approved" {
		t.Fatalf("retry status = %q, want approved", approved.Data.Status)
	}

	w = redeemQuickConnectForTest(t, app, code, secret)
	must.Status(t, w, http.StatusNotFound)

	devices, err := app.Queries.GetDevicesByUser(context.Background(), user.ID)
	must.NoErr(t, err)
	if len(devices) != 1 {
		t.Fatalf("devices = %d, want one", len(devices))
	}
}

// An approval signs a device in as the account it was given for, so it must not
// outlive that account or its password.
func TestQuickConnect_ApprovalEndsWithThePasswordOrAccount(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, body string
	}{
		{"password reset", http.MethodPut, "/api/admin/users/%d/password", `{"password":"a brand new password"}`},
		{"account deletion", http.MethodDelete, "/api/admin/users/%d", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := setupSessionTestApp(t)
			app.InitRouter()
			admin := createTestUser(t, app, "Admin", "approval-admin@example.com", true)
			user := createTestUser(t, app, "Approver", "approval-user@example.com", false)
			code, secret := initiateQuickConnectForTest(t, app)
			w := approveQuickConnectForTest(t, app, code, newAuthSessionCookie(t, app, user.ID))
			must.Status(t, w, http.StatusOK)

			w = serveWithCookie(t, app, newAuthSessionCookie(t, app, admin.ID), tc.method, fmt.Sprintf(tc.path, user.ID), tc.body)
			must.Status(t, w, http.StatusOK)

			w = redeemQuickConnectForTest(t, app, code, secret)
			must.Status(t, w, http.StatusNotFound)
			var devices int
			err := app.DB.QueryRow(`SELECT COUNT(*) FROM devices`).Scan(&devices)
			must.NoErr(t, err)
			if devices != 0 {
				t.Fatalf("devices = %d, want none", devices)
			}
		})
	}
}
