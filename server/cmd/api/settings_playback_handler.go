package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/preroll"
)

type playbackProfileResponse struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Height    int    `json:"height"`
	VideoMbps int    `json:"video_mbps"`
}

// Per-device preferences live in the browser's localStorage because one account
// streams from devices with different screens, decoders and links.
type playbackSettingsResponse struct {
	Profiles                   []playbackProfileResponse `json:"profiles"`
	ServerUploadMbps           *float64                  `json:"server_upload_mbps"`
	HardwareAccelerationDevice string                    `json:"hardware_acceleration_device"`
	// The device new transcodes run on: the stored one unless the startup probe
	// refused it (with its reason). MaxTranscodeHeight is the tallest profile
	// it may serve; the CPU is capped because it cannot sustain 2160p.
	EffectiveHardwareAccelerationDevice string `json:"effective_hardware_acceleration_device"`
	// Holds FFmpeg's own error for an administrator only.
	HardwareFallbackReason string `json:"hardware_fallback_reason"`
	MaxTranscodeHeight     int    `json:"max_transcode_height"`
}

func hardwareAccelerationDeviceOrDefault(settings database.Setting) string {
	if settings.HardwareAccelerationDevice.Valid &&
		settings.HardwareAccelerationDevice.String != "" {
		return settings.HardwareAccelerationDevice.String
	}
	return helpers.HARDWARE_ACCELERATION_DEVICE_CPU
}

func validateHardwareAccelerationDevice(value string) bool {
	switch value {
	case helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
		helpers.HARDWARE_ACCELERATION_DEVICE_APPLE,
		helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA,
		helpers.HARDWARE_ACCELERATION_DEVICE_INTEL:
		return true
	default:
		return false
	}
}

// Remux is excluded because it has no resolution or bitrate constraints.
func playbackProfileCatalog() []playbackProfileResponse {
	out := make([]playbackProfileResponse, 0, len(helpers.HLSAllowedProfiles))

	for _, id := range helpers.HLSAllowedProfiles {
		if id == helpers.HLS_PROFILE_REMUX {
			continue
		}

		cfg, ok := helpers.HLSProfileConfigs[id]
		if !ok {
			continue
		}

		out = append(out, playbackProfileResponse{
			ID:        cfg.ID,
			Label:     strconv.Itoa(cfg.Height) + "p · " + strconv.Itoa(cfg.VideoMbps) + " Mbps",
			Height:    cfg.Height,
			VideoMbps: cfg.VideoMbps,
		})
	}
	return out
}

func (app *Application) mapPlaybackSettingsResponse(settings database.Setting, isAdmin bool) playbackSettingsResponse {
	device := ffmpeg.ResolveHLSDevice(settings.HardwareAccelerationDevice.String, app.FFmpeg.Capabilities())
	fallbackReason := device.PublicReason
	if isAdmin {
		fallbackReason = device.Reason
	}
	return playbackSettingsResponse{
		Profiles:                            playbackProfileCatalog(),
		ServerUploadMbps:                    helpers.Float64PtrFromNull(settings.ServerUploadMbps),
		HardwareAccelerationDevice:          device.Configured,
		EffectiveHardwareAccelerationDevice: device.Effective,
		HardwareFallbackReason:              fallbackReason,
		MaxTranscodeHeight:                  helpers.HLSMaxTranscodeHeight(device.Effective),
	}
}

func (app *Application) GetPlaybackSettings(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)
	isAdmin, err := app.Queries.GetUserIsAdmin(r.Context(), userID)
	if err != nil {
		app.userLookupFailed(w, err, "failed to check admin status", userID)
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{"settings": app.mapPlaybackSettingsResponse(*app.CurrentSettings(), isAdmin)},
	})
}

// Fields absent from the body keep their current value.
func (app *Application) UpdatePlaybackSettings(w http.ResponseWriter, r *http.Request) {
	var rawFields map[string]json.RawMessage
	err := helpers.ReadJSON(w, r, &rawFields)
	if err != nil || rawFields == nil {
		helpers.ErrorJSON(w, errors.New(invalidRequestBodyMessage), http.StatusBadRequest)
		return
	}
	for field := range rawFields {
		if field != "server_upload_mbps" && field != "hardware_acceleration_device" {
			helpers.ErrorJSON(w, errors.New(invalidRequestBodyMessage), http.StatusBadRequest)
			return
		}
	}

	// Validated before the lock; the omitted fields are filled from the row
	// read under the lock below.
	var serverUpload *sql.NullFloat64
	if raw, ok := rawFields["server_upload_mbps"]; ok {
		var val *float64
		err := json.Unmarshal(raw, &val)
		if err != nil {
			helpers.ErrorJSON(w, errors.New(invalidRequestBodyMessage), http.StatusBadRequest)
			return
		}

		parsed := sql.NullFloat64{}
		if val != nil {
			if *val <= 0 || *val >= 100000 {
				helpers.ErrorJSON(w, errors.New("server upload speed must be greater than 0 and less than 100000 Mbps"), http.StatusBadRequest)
				return
			}
			parsed = helpers.NullFloat64FromPtr(val)
		}
		serverUpload = &parsed
	}

	var hardwareDevice *string
	if raw, ok := rawFields["hardware_acceleration_device"]; ok {
		var val string
		err := json.Unmarshal(raw, &val)
		if err != nil {
			helpers.ErrorJSON(w, errors.New(invalidRequestBodyMessage), http.StatusBadRequest)
			return
		}

		val = strings.TrimSpace(val)
		if !validateHardwareAccelerationDevice(val) {
			helpers.ErrorJSON(w, errors.New("invalid hardware acceleration device"), http.StatusBadRequest)
			return
		}
		hardwareDevice = &val
	}

	// The query writes both columns, so the omitted one is carried over from
	// the current row. Doing that under the write lock keeps two concurrent
	// partial updates from restoring each other's stale value.
	updated, err := app.withSettingsWrite(func(current database.Setting) (database.Setting, error) {
		params := database.UpdatePlaybackServerSettingsParams{
			ServerUploadMbps:           current.ServerUploadMbps,
			HardwareAccelerationDevice: helpers.NullString(hardwareAccelerationDeviceOrDefault(current)),
		}
		if serverUpload != nil {
			params.ServerUploadMbps = *serverUpload
		}
		if hardwareDevice != nil {
			params.HardwareAccelerationDevice = helpers.NullString(*hardwareDevice)
		}
		return app.Queries.UpdatePlaybackServerSettings(r.Context(), params)
	})
	if err != nil {
		app.serverError(w, err, "failed to update playback server settings", "failed to update playback settings")
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Message: "Playback settings updated",
		Data:    map[string]any{"settings": app.mapPlaybackSettingsResponse(updated, true)},
	})
}

type trailerPreferencesRequest struct {
	Enabled *bool   `json:"enabled"`
	Count   *int    `json:"count"`
	Source  *string `json:"source"`
}

type trailerPreferencesResponse struct {
	Enabled bool   `json:"enabled"`
	Count   int    `json:"count"`
	Source  string `json:"source"`
}

func (app *Application) loadTrailerPreferences(ctx context.Context, userID int64) (preroll.Preferences, error) {
	row, err := app.Queries.GetUserPreferences(ctx, userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return preroll.DefaultPreferences(), nil
		}
		return preroll.Preferences{}, err
	}
	return preroll.Preferences{
		Enabled: row.TrailersEnabled,
		Count:   int(row.TrailersCount),
		Source:  row.TrailersSource,
	}, nil
}

func (app *Application) GetTrailerPreferences(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	prefs, err := app.loadTrailerPreferences(r.Context(), userID)
	if err != nil {
		app.serverError(w, err, "failed to load trailer preferences", internalServerErrorMessage, "user_id", userID)
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: trailerPreferencesResponse(prefs)})
}

func (app *Application) UpdateTrailerPreferences(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	var req trailerPreferencesRequest
	ok := readRequestJSON(w, r, &req)
	if !ok {
		return
	}
	missingField := req.Enabled == nil || req.Count == nil || req.Source == nil
	if missingField {
		helpers.ErrorJSON(w, errors.New(invalidRequestBodyMessage), http.StatusBadRequest)
		return
	}

	prefs := preroll.Preferences{Enabled: *req.Enabled, Count: *req.Count, Source: *req.Source}
	err := preroll.ValidatePreferences(prefs)
	if err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return
	}

	row, err := app.Queries.UpsertUserPreferences(r.Context(), database.UpsertUserPreferencesParams{
		UserID:          userID,
		TrailersEnabled: prefs.Enabled,
		TrailersCount:   int64(prefs.Count),
		TrailersSource:  prefs.Source,
	})
	if err != nil {
		app.serverError(w, err, "failed to save trailer preferences", internalServerErrorMessage, "user_id", userID)
		return
	}

	stored := preroll.Preferences{Enabled: row.TrailersEnabled, Count: int(row.TrailersCount), Source: row.TrailersSource}
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: trailerPreferencesResponse(stored)})
}
