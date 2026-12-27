package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"igloo/cmd/internal/scanner"
)

// The trigger endpoints map the scanner's start result to the admin response
// and sit behind RequireAdmin, for all three libraries alike.
func TestTriggerScan_MapsStartStatusesAndRequiresAdmin(t *testing.T) {
	kinds := []struct {
		name    string
		path    string
		install func(app *Application, start func() scanner.StartResult)
	}{
		{"movies", "/api/settings/scan/movies", func(app *Application, start func() scanner.StartResult) { app.MovieScanner = movieStartFunc(start) }},
		{"music", "/api/settings/scan/music", func(app *Application, start func() scanner.StartResult) { app.MusicScanner = musicStartFunc(start) }},
		{"shows", "/api/settings/scan/shows", func(app *Application, start func() scanner.StartResult) { app.ShowScanner = showStartFunc(start) }},
	}
	cases := []struct {
		name                 string
		authenticated, admin bool
		status               scanner.StartStatus
		want                 int
	}{
		{"unauthenticated", false, false, scanner.StartStarted, http.StatusUnauthorized},
		{"non-admin", true, false, scanner.StartStarted, http.StatusForbidden},
		{"started", true, true, scanner.StartStarted, http.StatusOK},
		{"already running", true, true, scanner.StartAlreadyRunning, http.StatusConflict},
		{"unconfigured", true, true, scanner.StartNotConfigured, http.StatusInternalServerError},
	}
	for _, kind := range kinds {
		for _, tc := range cases {
			t.Run(kind.name+"/"+tc.name, func(t *testing.T) {
				app := setupSessionTestApp(t)
				var userID int64
				if tc.authenticated {
					user := createTestUser(t, app, "User", "scan@example.com", tc.admin)
					userID = user.ID
				}
				calls := 0
				kind.install(app, func() scanner.StartResult {
					calls++
					return scanner.StartResult{Directory: "/media", Status: tc.status}
				})

				w := httptest.NewRecorder()
				authenticatedRouter(t, app, userID).ServeHTTP(w, httptest.NewRequest(http.MethodPost, kind.path, nil))
				if w.Code != tc.want {
					t.Fatalf("status %d want %d: %s", w.Code, tc.want, w.Body.String())
				}
				allowed := tc.authenticated && tc.admin
				if allowed && calls != 1 || !allowed && calls != 0 {
					t.Fatalf("scanner invoked %d times", calls)
				}
			})
		}
	}
}

func TestTriggerScan_QueuesBehindARunOfChanges(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Settings Admin", "settings-admin@example.com", true)
	app.MovieScanner = movieStartFunc(func() scanner.StartResult {
		return scanner.StartResult{Status: scanner.StartQueued, Directory: "/library/movies"}
	})
	w := serveAs(t, app, admin.ID, http.MethodPost, "/api/settings/scan/movies", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Movie library scan queued") {
		t.Fatalf("queued scan: status %d body %s", w.Code, w.Body.String())
	}
}

// The combined report is admin-only and needs a session cookie: an admin's
// device token is refused like an anonymous request.
func TestScanStatusAuthorization(t *testing.T) {
	for _, role := range []string{"anonymous", "user", "admin", "admin device"} {
		t.Run(role, func(t *testing.T) {
			app := setupSessionTestApp(t)
			app.InitRouter()
			request := httptest.NewRequest(http.MethodGet, "/api/settings/scan", nil)
			expected := http.StatusUnauthorized
			switch role {
			case "user":
				user := createTestUser(t, app, "Viewer", "user@example.com", false)
				request.AddCookie(newAuthSessionCookie(t, app, user.ID))
				expected = http.StatusForbidden
			case "admin":
				admin := createTestUser(t, app, "Admin", "admin@example.com", true)
				request.AddCookie(newAuthSessionCookie(t, app, admin.ID))
				expected = http.StatusOK
			case "admin device":
				admin := createTestUser(t, app, "Admin", "admin@example.com", true)
				token := createTestDevice(t, app, admin.ID, "TV", "android_tv")
				request.Header.Set("Authorization", "Bearer "+token)
			}
			response := httptest.NewRecorder()
			app.Router.ServeHTTP(response, request)
			if response.Code != expected {
				t.Fatalf("status=%d want=%d body=%s", response.Code, expected, response.Body.String())
			}
			// Only the response is checked: the anonymous and device requests
			// lack the session cookie the contract requires, which is what
			// their 401 documents.
			assertOpenAPIResponse(t, "getScanStatus", request, response)
		})
	}
}
