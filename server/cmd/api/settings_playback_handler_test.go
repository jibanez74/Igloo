package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

type playbackSettingsEnvelope struct {
	Data struct {
		Settings playbackSettingsResponse `json:"settings"`
	} `json:"data"`
}

func decodePlaybackResponse(t *testing.T, body []byte) playbackSettingsResponse {
	t.Helper()
	var env playbackSettingsEnvelope
	err := json.Unmarshal(body, &env)
	if err != nil {
		t.Fatalf("decode response: %v\nbody=%s", err, string(body))
	}
	return env.Data.Settings
}

// seedServerPlaybackSettings stores the device and server upload the handlers
// and the HLS planner read; an uploadMbps of 0 leaves the upload uncapped.
func seedServerPlaybackSettings(t *testing.T, app *Application, device string, uploadMbps float64) {
	t.Helper()
	settings, err := app.Queries.UpdatePlaybackServerSettings(context.Background(), database.UpdatePlaybackServerSettingsParams{
		ServerUploadMbps:           helpers.NullFloat64(uploadMbps),
		HardwareAccelerationDevice: helpers.NullString(device),
	})
	must.NoErr(t, err, "seed server settings")
	app.SetSettings(&settings)
}

func TestGetPlaybackSettings_ReturnsProfileCatalog(t *testing.T) {
	app := setupSessionTestApp(t)

	user := createTestUser(t, app, "Regular", "regular@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)

	req := httptest.NewRequest(http.MethodGet, "/api/settings/playback", nil)
	w := serveOpenAPIExchange(t, handler, "getPlaybackSettings", req, http.StatusOK)

	settings := decodePlaybackResponse(t, w.Body.Bytes())
	if settings.HardwareAccelerationDevice != helpers.HARDWARE_ACCELERATION_DEVICE_CPU {
		t.Fatalf("expected default hardware device cpu, got %q", settings.HardwareAccelerationDevice)
	}
	if settings.EffectiveHardwareAccelerationDevice != helpers.HARDWARE_ACCELERATION_DEVICE_CPU {
		t.Fatalf("expected effective device cpu, got %q", settings.EffectiveHardwareAccelerationDevice)
	}
	if settings.HardwareFallbackReason != "" {
		t.Fatalf("expected no fallback reason for cpu, got %q", settings.HardwareFallbackReason)
	}
	if settings.MaxTranscodeHeight != helpers.HLS_CPU_MAX_TRANSCODE_HEIGHT {
		t.Fatalf("expected cpu max transcode height %d, got %d", helpers.HLS_CPU_MAX_TRANSCODE_HEIGHT, settings.MaxTranscodeHeight)
	}
	if len(settings.Profiles) == 0 {
		t.Fatal("expected non-empty profile catalog")
	}
	for _, p := range settings.Profiles {
		if p.ID == helpers.HLS_PROFILE_REMUX {
			t.Fatalf("remux profile should be excluded from catalog")
		}
		if p.VideoMbps <= 0 || p.Height <= 0 || p.Label == "" {
			t.Fatalf("malformed profile entry: %+v", p)
		}
	}
}

func TestPlaybackSettings_AdminServerSettingsRoundTrip(t *testing.T) {
	app := setupSessionTestApp(t)

	admin := createTestUser(t, app, "Admin", "admin@example.com", true)
	handler := authenticatedRouter(t, app, admin.ID)

	performGet := func(t *testing.T) playbackSettingsResponse {
		t.Helper()
		w := serveRequest(t, handler, http.MethodGet, "/api/settings/playback", "")
		must.Status(t, w, http.StatusOK)
		return decodePlaybackResponse(t, w.Body.Bytes())
	}

	w := serveRequest(t, handler, http.MethodPut, "/api/settings/playback", `{"server_upload_mbps": 50, "hardware_acceleration_device": "nvidia"}`)
	must.Status(t, w, http.StatusOK)

	settings := performGet(t)
	if settings.ServerUploadMbps == nil || *settings.ServerUploadMbps != 50 {
		t.Fatalf("expected server_upload_mbps 50 after admin set, got %+v", settings.ServerUploadMbps)
	}
	if settings.HardwareAccelerationDevice != helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA {
		t.Fatalf("expected hardware device nvidia after admin set, got %q", settings.HardwareAccelerationDevice)
	}
	stored, err := app.Queries.GetSettings(context.Background())
	must.NoErr(t, err, "GetSettings")
	if !stored.ServerUploadMbps.Valid || stored.ServerUploadMbps.Float64 != 50 ||
		!stored.HardwareAccelerationDevice.Valid || stored.HardwareAccelerationDevice.String != helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA {
		t.Fatalf("stored settings = %+v, want server_upload_mbps 50 and hardware device nvidia", stored)
	}

	w2 := serveRequest(t, handler, http.MethodPut, "/api/settings/playback", `{"server_upload_mbps": null}`)
	must.Status(t, w2, http.StatusOK)

	settings2 := performGet(t)
	if settings2.ServerUploadMbps != nil {
		t.Fatalf("expected server_upload_mbps nil after admin clear, got %+v", *settings2.ServerUploadMbps)
	}
	if settings2.HardwareAccelerationDevice != helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA {
		t.Fatalf("expected hardware device to stay nvidia when field omitted, got %q", settings2.HardwareAccelerationDevice)
	}
}

// The PUT echoes the same envelope the GET returns, so the client can seed its
// cache straight from the response.
func TestUpdatePlaybackSettings_ReturnsFullSettingsEnvelope(t *testing.T) {
	app := setupSessionTestApp(t)

	admin := createTestUser(t, app, "Admin", "admin@example.com", true)
	handler := authenticatedRouter(t, app, admin.ID)

	req := newOpenAPIJSONRequest(http.MethodPut, "/api/settings/playback", `{"server_upload_mbps": 40, "hardware_acceleration_device": "intel"}`)
	w := serveOpenAPIExchange(t, handler, "updatePlaybackSettings", req, http.StatusOK)

	settings := decodePlaybackResponse(t, w.Body.Bytes())
	if settings.ServerUploadMbps == nil || *settings.ServerUploadMbps != 40 {
		t.Fatalf("expected server_upload_mbps 40, got %+v", settings.ServerUploadMbps)
	}
	if settings.HardwareAccelerationDevice != helpers.HARDWARE_ACCELERATION_DEVICE_INTEL {
		t.Fatalf("expected hardware device intel, got %q", settings.HardwareAccelerationDevice)
	}
	if len(settings.Profiles) == 0 {
		t.Fatal("expected the PUT response to carry the profile catalog")
	}
}

func TestUpdatePlaybackSettings_RegularUserForbidden(t *testing.T) {
	app := setupSessionTestApp(t)

	seedServerPlaybackSettings(t, app, helpers.HARDWARE_ACCELERATION_DEVICE_CPU, 22)

	user := createTestUser(t, app, "Regular", "regular@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)

	for _, body := range []string{
		`{"server_upload_mbps": 10}`,
		`{"hardware_acceleration_device": "nvidia"}`,
	} {
		w := serveRequest(t, handler, http.MethodPut, "/api/settings/playback", body)
		if w.Code != http.StatusForbidden {
			t.Fatalf("body=%s expected 403, got %d: %s", body, w.Code, w.Body.String())
		}
	}

	gotSettings, err := app.Queries.GetSettings(context.Background())
	must.NoErr(t, err, "GetSettings")
	if !gotSettings.ServerUploadMbps.Valid || gotSettings.ServerUploadMbps.Float64 != 22 {
		t.Fatalf("expected server_upload_mbps unchanged at 22, got valid=%v %v", gotSettings.ServerUploadMbps.Valid, gotSettings.ServerUploadMbps.Float64)
	}
	if !gotSettings.HardwareAccelerationDevice.Valid ||
		gotSettings.HardwareAccelerationDevice.String != helpers.HARDWARE_ACCELERATION_DEVICE_CPU {
		t.Fatalf("expected hardware device unchanged at %s, got valid=%v %q",
			helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
			gotSettings.HardwareAccelerationDevice.Valid,
			gotSettings.HardwareAccelerationDevice.String)
	}
}

func TestUpdatePlaybackSettings_ServerUploadMbpsBoundaries(t *testing.T) {
	cases := []struct {
		name       string
		value      string
		wantStatus int
		wantValid  bool
		wantStored float64
	}{
		{"null clears", "null", http.StatusOK, false, 0},
		{"zero rejected", "0", http.StatusBadRequest, true, 25},
		{"just above zero accepted", "0.1", http.StatusOK, true, 0.1},
		{"just below ceiling accepted", "99999.99", http.StatusOK, true, 99999.99},
		{"ceiling rejected", "100000", http.StatusBadRequest, true, 25},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := setupSessionTestApp(t)

			seedServerPlaybackSettings(t, app, helpers.HARDWARE_ACCELERATION_DEVICE_CPU, 25)

			admin := createTestUser(t, app, "Admin", "admin@example.com", true)
			handler := authenticatedRouter(t, app, admin.ID)

			w := serveRequest(t, handler, http.MethodPut, "/api/settings/playback", `{"server_upload_mbps": `+tc.value+`}`)
			if w.Code != tc.wantStatus {
				t.Fatalf("value=%s expected status %d, got %d: %s", tc.value, tc.wantStatus, w.Code, w.Body.String())
			}

			gotSettings, err := app.Queries.GetSettings(context.Background())
			must.NoErr(t, err, "GetSettings")
			if gotSettings.ServerUploadMbps.Valid != tc.wantValid {
				t.Fatalf("expected server_upload_mbps valid=%v, got %v", tc.wantValid, gotSettings.ServerUploadMbps.Valid)
			}
			if tc.wantValid && gotSettings.ServerUploadMbps.Float64 != tc.wantStored {
				t.Fatalf("expected stored server_upload_mbps %v, got %v", tc.wantStored, gotSettings.ServerUploadMbps.Float64)
			}
		})
	}
}

func TestUpdatePlaybackSettings_RejectsInvalidHardwareDevice(t *testing.T) {
	app := setupSessionTestApp(t)

	admin := createTestUser(t, app, "Admin", "admin@example.com", true)
	handler := authenticatedRouter(t, app, admin.ID)

	for _, body := range []string{
		`{"hardware_acceleration_device": "unsupported"}`,
		`{"hardware_acceleration_device": null}`,
	} {
		w := serveRequest(t, handler, http.MethodPut, "/api/settings/playback", body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("body=%s expected 400, got %d: %s", body, w.Code, w.Body.String())
		}
	}
}

// Two admins each send a partial PUT for a different field. The query writes
// both columns, so without serializing the read-modify-write one request would
// restore the other's column to the value it read before either wrote.
func TestUpdatePlaybackSettings_ConcurrentPartialUpdatesBothLand(t *testing.T) {
	app := setupSessionTestApp(t)

	admin := createTestUser(t, app, "Admin", "admin@example.com", true)
	handler := authenticatedRouter(t, app, admin.ID)
	seedServerPlaybackSettings(t, app, helpers.HARDWARE_ACCELERATION_DEVICE_CPU, 25)

	bodies := []string{
		`{"server_upload_mbps": 42.5}`,
		`{"hardware_acceleration_device": "nvidia"}`,
	}

	var wg sync.WaitGroup
	codes := make([]int, len(bodies))
	start := make(chan struct{})
	for i, body := range bodies {
		wg.Go(func() {
			<-start
			w := serveRequest(t, handler, http.MethodPut, "/api/settings/playback", body)
			codes[i] = w.Code
		})
	}
	close(start)
	wg.Wait()

	for i, code := range codes {
		if code != http.StatusOK {
			t.Fatalf("request %d expected 200, got %d", i, code)
		}
	}

	settings, err := app.Queries.GetSettings(context.Background())
	must.NoErr(t, err, "GetSettings")
	if !settings.ServerUploadMbps.Valid || settings.ServerUploadMbps.Float64 != 42.5 {
		t.Errorf("expected server upload 42.5 to survive, got valid=%v %v", settings.ServerUploadMbps.Valid, settings.ServerUploadMbps.Float64)
	}
	if settings.HardwareAccelerationDevice.String != helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA {
		t.Errorf("expected hardware device nvidia to survive, got %q", settings.HardwareAccelerationDevice.String)
	}
}

func TestUpdatePlaybackSettings_RejectsUnknownFieldsAndNullBody(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Admin", "contract-admin@example.com", true)
	handler := authenticatedRouter(t, app, admin.ID)
	seedServerPlaybackSettings(t, app, helpers.HARDWARE_ACCELERATION_DEVICE_CPU, 25)
	for _, body := range []string{`null`, `{"server_upload_mbps":42,"unexpected":true}`} {
		request := newOpenAPIJSONRequest(http.MethodPut, "/api/settings/playback", body)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("body=%s status=%d, want 400", body, response.Code)
		}
		assertOpenAPIResponse(t, "updatePlaybackSettings", request, response)
		settings, err := app.Queries.GetSettings(context.Background())
		must.NoErr(t, err)
		if settings.ServerUploadMbps.Float64 != 25 || app.CurrentSettings().ServerUploadMbps.Float64 != 25 {
			t.Fatal("rejected request changed playback settings")
		}
	}
}

// The response reports the device transcodes actually run on, not just the
// stored one: a stored NVIDIA that the startup probe refused is shown as CPU
// with the reason, and a usable NVIDIA lifts the 1080p CPU cap. Only an
// administrator gets FFmpeg's own error, which can name local paths.
func TestGetPlaybackSettings_ReportsEffectiveDevice(t *testing.T) {
	tests := []struct {
		name          string
		capabilities  ffmpeg.Capabilities
		wantEffective string
		wantReason    string
		wantAdmin     string
		wantMaxHeight int
	}{
		{
			name: "probe refused nvidia",
			capabilities: ffmpeg.Capabilities{
				Probed:              true,
				Encoders:            map[string]bool{"h264_nvenc": true},
				H264NVENCProbeError: "nvenc probe failed",
			},
			wantEffective: helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
			wantReason:    "h264_nvenc runtime probe failed",
			wantAdmin:     "h264_nvenc runtime probe failed: nvenc probe failed",
			wantMaxHeight: helpers.HLS_CPU_MAX_TRANSCODE_HEIGHT,
		},
		{
			name: "nvidia usable",
			capabilities: ffmpeg.Capabilities{
				Probed:                 true,
				Encoders:               map[string]bool{"h264_nvenc": true},
				H264NVENCRuntimeUsable: true,
			},
			wantEffective: helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA,
			wantReason:    "",
			wantMaxHeight: 2160,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			app := setupSessionTestApp(t)
			app.FFmpeg = &fakeFFmpeg{capabilities: &tc.capabilities}
			seedServerPlaybackSettings(t, app, helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA, 0)

			user := createTestUser(t, app, "Regular", "regular@example.com", false)
			handler := authenticatedRouter(t, app, user.ID)

			req := httptest.NewRequest(http.MethodGet, "/api/settings/playback", nil)
			w := serveOpenAPIExchange(t, handler, "getPlaybackSettings", req, http.StatusOK)

			settings := decodePlaybackResponse(t, w.Body.Bytes())
			if settings.HardwareAccelerationDevice != helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA {
				t.Fatalf("stored device = %q, want nvidia", settings.HardwareAccelerationDevice)
			}
			if settings.EffectiveHardwareAccelerationDevice != tc.wantEffective {
				t.Fatalf("effective device = %q, want %q", settings.EffectiveHardwareAccelerationDevice, tc.wantEffective)
			}
			if settings.HardwareFallbackReason != tc.wantReason {
				t.Fatalf("fallback reason = %q, want %q", settings.HardwareFallbackReason, tc.wantReason)
			}
			must.Eq(t, "max transcode height", settings.MaxTranscodeHeight, tc.wantMaxHeight)

			admin := createTestUser(t, app, "Owner", "owner@example.com", true)
			adminHandler := authenticatedRouter(t, app, admin.ID)
			req = httptest.NewRequest(http.MethodGet, "/api/settings/playback", nil)
			w = serveOpenAPIExchange(t, adminHandler, "getPlaybackSettings", req, http.StatusOK)
			must.Eq(t, "administrator's reason", decodePlaybackResponse(t, w.Body.Bytes()).HardwareFallbackReason, tc.wantAdmin)

			req = newOpenAPIJSONRequest(http.MethodPut, "/api/settings/playback", `{"server_upload_mbps":25}`)
			w = serveOpenAPIExchange(t, adminHandler, "updatePlaybackSettings", req, http.StatusOK)
			must.Eq(t, "reason after an update", decodePlaybackResponse(t, w.Body.Bytes()).HardwareFallbackReason, tc.wantAdmin)
		})
	}
}

const trailerPreferencesPath = "/api/user/preferences/trailers"

func decodeTrailerPreferences(t *testing.T, body string) trailerPreferencesResponse {
	t.Helper()

	var envelope struct {
		Error bool                       `json:"error"`
		Data  trailerPreferencesResponse `json:"data"`
	}
	err := json.Unmarshal([]byte(body), &envelope)
	if err != nil {
		t.Fatalf("decode trailer preferences: %v; body = %s", err, body)
	}
	if envelope.Error {
		t.Fatalf("unexpected error envelope: %s", body)
	}
	return envelope.Data
}

func TestTrailerPreferences_DefaultsWithoutARow(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Viewer", "viewer@example.com", false)

	req := newOpenAPIJSONRequest(http.MethodGet, trailerPreferencesPath, "")
	req.AddCookie(newAuthSessionCookie(t, app, user.ID))
	app.InitRouter()
	resp := serveOpenAPIExchange(t, app.Router, "getTrailerPreferences", req, http.StatusOK)

	prefs := decodeTrailerPreferences(t, resp.Body.String())
	if prefs.Enabled || prefs.Count != 2 || prefs.Source != "both" {
		t.Fatalf("defaults = %+v, want disabled, 2, both", prefs)
	}
}

func TestTrailerPreferences_UpdateRoundTrip(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	app.InitRouter()

	req := newOpenAPIJSONRequest(http.MethodPut, trailerPreferencesPath, `{"enabled":true,"count":4,"source":"theaters"}`)
	req.AddCookie(newAuthSessionCookie(t, app, user.ID))
	resp := serveOpenAPIExchange(t, app.Router, "updateTrailerPreferences", req, http.StatusOK)
	saved := decodeTrailerPreferences(t, resp.Body.String())
	if !saved.Enabled || saved.Count != 4 || saved.Source != "theaters" {
		t.Fatalf("saved = %+v", saved)
	}

	read := serveAs(t, app, user.ID, http.MethodGet, trailerPreferencesPath, "")
	must.Status(t, read, http.StatusOK)
	stored := decodeTrailerPreferences(t, read.Body.String())
	if stored != saved {
		t.Fatalf("stored = %+v, want %+v", stored, saved)
	}

	// A second save replaces the row rather than failing on the primary key.
	again := serveAs(t, app, user.ID, http.MethodPut, trailerPreferencesPath, `{"enabled":false,"count":1,"source":"library"}`)
	must.Status(t, again, http.StatusOK)
	updated := decodeTrailerPreferences(t, again.Body.String())
	if updated.Enabled || updated.Count != 1 || updated.Source != "library" {
		t.Fatalf("updated = %+v", updated)
	}
}

func TestTrailerPreferences_RejectsInvalidInput(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Viewer", "viewer@example.com", false)

	cases := []struct {
		name string
		body string
	}{
		{"missing enabled", `{"count":2,"source":"both"}`},
		{"missing count", `{"enabled":true,"source":"both"}`},
		{"missing source", `{"enabled":true,"count":2}`},
		{"count below range", `{"enabled":true,"count":0,"source":"both"}`},
		{"count above range", `{"enabled":true,"count":6,"source":"both"}`},
		{"unknown source", `{"enabled":true,"count":2,"source":"cinema"}`},
		{"unknown field", `{"enabled":true,"count":2,"source":"both","extra":1}`},
		{"wrong type", `{"enabled":"yes","count":2,"source":"both"}`},
		{"not json", `trailers`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := serveAs(t, app, user.ID, http.MethodPut, trailerPreferencesPath, tc.body)
			must.Status(t, resp, http.StatusBadRequest)
			var envelope helpers.JSONResponse
			err := json.Unmarshal(resp.Body.Bytes(), &envelope)
			if err != nil || !envelope.Error || envelope.Message == "" {
				t.Fatalf("want an error envelope with a message, got %s", resp.Body.String())
			}
		})
	}

	read := serveAs(t, app, user.ID, http.MethodGet, trailerPreferencesPath, "")
	prefs := decodeTrailerPreferences(t, read.Body.String())
	if prefs.Enabled {
		t.Fatal("a rejected save must not change the stored preferences")
	}
}

func TestTrailerPreferences_RequiresAuthentication(t *testing.T) {
	app := setupSessionTestApp(t)

	for _, method := range []string{http.MethodGet, http.MethodPut} {
		resp := serveAs(t, app, 0, method, trailerPreferencesPath, `{"enabled":true,"count":2,"source":"both"}`)
		if resp.Code != http.StatusUnauthorized {
			t.Fatalf("%s status = %d, want 401: %s", method, resp.Code, resp.Body.String())
		}
	}
}

func TestTrailerPreferences_AcceptsDeviceTokens(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "TV Viewer", "tv@example.com", false)
	token := createTestDevice(t, app, user.ID, "Living Room TV", "android_tv")
	app.InitRouter()

	put := httptest.NewRequest(http.MethodPut, trailerPreferencesPath, strings.NewReader(`{"enabled":true,"count":3,"source":"library"}`))
	put.Header.Set("Content-Type", "application/json")
	put.Header.Set("Authorization", "Bearer "+token)
	putResp := httptest.NewRecorder()
	app.Router.ServeHTTP(putResp, put)
	must.Status(t, putResp, http.StatusOK)

	get := httptest.NewRequest(http.MethodGet, trailerPreferencesPath, nil)
	get.Header.Set("Authorization", "Bearer "+token)
	getResp := httptest.NewRecorder()
	app.Router.ServeHTTP(getResp, get)
	must.Status(t, getResp, http.StatusOK)
	prefs := decodeTrailerPreferences(t, getResp.Body.String())
	if !prefs.Enabled || prefs.Count != 3 || prefs.Source != "library" {
		t.Fatalf("device-token prefs = %+v", prefs)
	}
}
