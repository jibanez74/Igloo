package main

import (
	"context"
	"database/sql"
	"errors"
	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	quickConnectInvalidCodeMessage = "invalid or expired code"
	quickConnectPollSeconds        = 2
)

type InitiateQuickConnectRequest struct {
	DeviceName string `json:"device_name"`
	Platform   string `json:"platform"`
	AppVersion string `json:"app_version"`
}

func (app *Application) InitiateQuickConnect(w http.ResponseWriter, r *http.Request) {
	if allowed, wait := app.AuthLimiter.Allow("initiate:"+clientIP(r), 10, time.Minute); !allowed {
		tooManyAttempts(w, wait)
		return
	}

	var request InitiateQuickConnectRequest

	ok := readRequestJSON(w, r, &request)
	if !ok {
		return
	}

	request.DeviceName = strings.TrimSpace(request.DeviceName)
	err := validateDeviceInfo(request.DeviceName, request.Platform, request.AppVersion)
	if err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return
	}

	code, secret, err := app.QuickConnect.Initiate(request.DeviceName, request.Platform, request.AppVersion)
	if err != nil {
		if errors.Is(err, errQuickConnectCapacityReached) {
			helpers.ErrorJSON(w, errors.New("quick connect is busy, please try again later"), http.StatusServiceUnavailable)
			return
		}

		app.serverError(w, err, "failed to initiate quick connect", internalServerErrorMessage)
		return
	}

	helpers.WriteJSON(w, http.StatusCreated, helpers.JSONResponse{
		Data: map[string]any{
			"code":                  code,
			"secret":                secret,
			"expires_in_seconds":    int(quickConnectCodeTTL.Seconds()),
			"poll_interval_seconds": quickConnectPollSeconds,
		},
	})
}

type RedeemQuickConnectRequest struct {
	Code   string `json:"code"`
	Secret string `json:"secret"`
}

func (app *Application) RedeemQuickConnect(w http.ResponseWriter, r *http.Request) {
	if allowed, wait := app.AuthLimiter.Allow("redeem:"+clientIP(r), 60, time.Minute); !allowed {
		tooManyAttempts(w, wait)
		return
	}

	var request RedeemQuickConnectRequest

	ok := readRequestJSON(w, r, &request)
	if !ok {
		return
	}

	code := normalizeQuickConnectCode(request.Code)
	result := app.QuickConnect.Redeem(code, request.Secret)
	switch result.status {
	case redeemPending:
		helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"status": "pending"}})
	case redeemApproved:
		token, device, err := app.issueDeviceToken(r.Context(), result.userID, result.sessionVersion, result.deviceName, result.platform, result.appVersion)
		if errors.Is(err, errDeviceOwnerChanged) {
			app.QuickConnect.Consume(code)
			helpers.ErrorJSON(w, errors.New(quickConnectInvalidCodeMessage), http.StatusNotFound)
			return
		}
		if err != nil {
			app.QuickConnect.Release(code)
			app.serverError(w, err, createDeviceFailedLogMessage, internalServerErrorMessage, "user_id", result.userID)
			return
		}

		app.QuickConnect.Consume(code)

		helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
			Data: map[string]any{
				"status": "approved",
				"token":  token,
				"device": deviceResponseMap(database.GetDevicesByUserRow(device)),
			},
		})
	default:
		helpers.ErrorJSON(w, errors.New(quickConnectInvalidCodeMessage), http.StatusNotFound)
	}
}

type quickConnectCodeRequest struct {
	Code string `json:"code"`
}

// Lookup shares the approve bucket so it cannot guess codes faster than approve
// allows.
func (app *Application) readApprovalCode(w http.ResponseWriter, r *http.Request) (int64, string, bool) {
	userID, ok := app.requireSessionUserID(w, r)
	if !ok {
		return 0, "", false
	}

	allowed, wait := app.AuthLimiter.Allow("approve:"+strconv.FormatInt(userID, 10), 10, 5*time.Minute)
	if !allowed {
		tooManyAttempts(w, wait)
		return 0, "", false
	}

	var request quickConnectCodeRequest
	ok = readRequestJSON(w, r, &request)
	if !ok {
		return 0, "", false
	}
	return userID, normalizeQuickConnectCode(request.Code), true
}

func (app *Application) LookupQuickConnect(w http.ResponseWriter, r *http.Request) {
	_, code, ok := app.readApprovalCode(w, r)
	if !ok {
		return
	}

	info, found := app.QuickConnect.Lookup(code)
	if !found {
		helpers.ErrorJSON(w, errors.New(quickConnectInvalidCodeMessage), http.StatusNotFound)
		return
	}

	var version *string
	if info.appVersion != "" {
		version = &info.appVersion
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{
			"device_name": info.deviceName,
			"platform":    info.platform,
			"app_version": version,
		},
	})
}

func (app *Application) ApproveQuickConnect(w http.ResponseWriter, r *http.Request) {
	userID, code, ok := app.readApprovalCode(w, r)
	if !ok {
		return
	}

	sessionVersion := app.SessionManager.GetInt64(r.Context(), cookieSessionVersion)
	if !app.QuickConnect.Approve(code, userID, sessionVersion) {
		helpers.ErrorJSON(w, errors.New(quickConnectInvalidCodeMessage), http.StatusNotFound)
		return
	}

	app.Logger.Info("quick connect code approved", "user_id", userID)

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Message: "Device approved. It will finish signing in shortly.",
	})
}

const createDeviceFailedLogMessage = "failed to create device"

var errDeviceOwnerChanged = errors.New("the user was deleted or changed their password")

// The plaintext token exists only in the caller's response. sessionVersion is
// the one the user was authenticated under; errDeviceOwnerChanged means it is
// no longer current.
func (app *Application) issueDeviceToken(ctx context.Context, userID, sessionVersion int64, deviceName, platform, appVersion string) (string, database.CreateDeviceRow, error) {
	token, tokenHash := generateDeviceToken()
	device, err := app.Queries.CreateDevice(ctx, database.CreateDeviceParams{
		UserID:         userID,
		SessionVersion: sessionVersion,
		Name:           deviceName,
		Platform:       platform,
		AppVersion:     helpers.NullString(appVersion),
		TokenHash:      tokenHash,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", database.CreateDeviceRow{}, errDeviceOwnerChanged
	}
	if err != nil {
		return "", database.CreateDeviceRow{}, err
	}

	app.Logger.Info("device token issued", "user_id", userID, "device_id", device.ID)
	return token, device, nil
}

// Only separators are dropped: removing every character outside the alphabet
// would let a mistyped "ABC2340" collapse into a valid code.
func normalizeQuickConnectCode(code string) string {
	stripSeparators := func(r rune) rune {
		isSeparator := r == ' ' || r == '\t' || r == '-'
		if isSeparator {
			return -1
		}
		return r
	}
	return strings.Map(stripSeparators, strings.ToUpper(strings.TrimSpace(code)))
}

func deviceResponseMap(device database.GetDevicesByUserRow) map[string]any {
	return map[string]any{
		"id":           device.ID,
		"name":         device.Name,
		"platform":     device.Platform,
		"app_version":  helpers.StringPtrFromNull(device.AppVersion),
		"created_at":   device.CreatedAt,
		"last_used_at": device.LastUsedAt,
	}
}
