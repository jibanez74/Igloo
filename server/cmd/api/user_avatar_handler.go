package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

const uploadedAvatarURLPrefix = helpers.STATIC_URL_PREFIX + "avatars/"

const maxAvatarSize = 20 << 20

type UpdateUserAvatarRequest struct {
	Avatar *string `json:"avatar"`
}

func (app *Application) UpdateUserAvatar(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	var req UpdateUserAvatarRequest
	ok := readRequestJSON(w, r, &req)
	if !ok {
		return
	}

	if req.Avatar == nil {
		helpers.ErrorJSON(w, errors.New("avatar is required"), http.StatusBadRequest)
		return
	}
	avatar := *req.Avatar

	// Uploaded avatars are set only by UploadUserAvatar.
	if !isOptionalHTTPURL(avatar) {
		helpers.ErrorJSON(w, errors.New("avatar must be an http or https URL"), http.StatusBadRequest)
		return
	}

	user, replaced, err := app.replaceUserAvatar(r.Context(), userID, helpers.NullString(avatar))
	if err != nil {
		app.serverError(w, err, "failed to update user avatar", internalServerErrorMessage, "user_id", userID)
		return
	}

	if replaced.Valid {
		app.deleteUploadedAvatar(userID, replaced.String)
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{
			"user": newUserResponse(user.ID, user.Name, user.Email, user.IsAdmin, user.Avatar, user.Pin.Valid, user.CreatedAt, user.UpdatedAt),
		},
	})
}

func isOptionalHTTPURL(value string) bool {
	if value == "" {
		return true
	}

	parsed, err := url.Parse(value)
	if err != nil {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	return parsed.Hostname() != ""
}

func (app *Application) UploadUserAvatar(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	r.Body = http.MaxBytesReader(w, r.Body, maxAvatarSize)

	if err := r.ParseMultipartForm(maxAvatarSize); err != nil {
		if strings.Contains(err.Error(), "request body too large") {
			helpers.ErrorJSON(w, errors.New("file too large, maximum size is 20MB"), http.StatusRequestEntityTooLarge)
		} else {
			helpers.ErrorJSON(w, errors.New("failed to parse form data"), http.StatusBadRequest)
		}
		return
	}

	file, header, err := r.FormFile("avatar")
	if err != nil {
		helpers.ErrorJSON(w, errors.New("no file uploaded"), http.StatusBadRequest)
		return
	}
	defer file.Close()

	// Every upload gets a new name: static files are cached for a year, and
	// overwriting the current file would change the avatar even if the update fails.
	avatarsDir := filepath.Join(app.CurrentSettings().StaticDir, "avatars")
	name := fmt.Sprintf("%d-%d", userID, time.Now().UnixNano())

	filePath, err := helpers.SaveImage(avatarsDir, name, file, maxAvatarSize)
	isUnsupportedType := errors.Is(err, helpers.ErrUnsupportedImageType)
	if isUnsupportedType {
		helpers.ErrorJSON(w, errors.New("invalid file type. Allowed: JPEG, PNG, GIF, WebP"), http.StatusBadRequest)
		return
	}
	isTooLarge := errors.Is(err, helpers.ErrImageTooLarge)
	if isTooLarge {
		helpers.ErrorJSON(w, errors.New("file too large, maximum size is 20MB"), http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		app.serverError(w, err, "failed to save avatar file", internalServerErrorMessage, "dir", avatarsDir)
		return
	}

	filename := filepath.Base(filePath)
	avatarURL := uploadedAvatarURLPrefix + filename

	user, replaced, err := app.replaceUserAvatar(r.Context(), userID, sql.NullString{String: avatarURL, Valid: true})
	if err != nil {
		app.Logger.Error("failed to update user avatar in database", "error", err, "user_id", userID)
		_ = os.Remove(filePath)
		helpers.ErrorJSON(w, errors.New(internalServerErrorMessage))
		return
	}

	if replaced.Valid {
		app.deleteUploadedAvatar(userID, replaced.String)
	}

	app.Logger.Info("avatar uploaded successfully",
		"user_id", userID,
		"filename", filename,
		"size", header.Size,
	)

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Message: "Avatar uploaded successfully",
		Data: map[string]any{
			"user": newUserResponse(user.ID, user.Name, user.Email, user.IsAdmin, user.Avatar, user.Pin.Valid, user.CreatedAt, user.UpdatedAt),
		},
	})
}

// The single connection serializes transactions, so each concurrent change deletes
// only the value it replaced; reading first would orphan the first upload.
func (app *Application) replaceUserAvatar(ctx context.Context, userID int64, avatar sql.NullString) (database.UpdateUserAvatarRow, sql.NullString, error) {
	var user database.UpdateUserAvatarRow
	var previous sql.NullString
	err := app.inTx(ctx, func(qtx *database.Queries) error {
		current, err := qtx.GetUser(ctx, userID)
		if err != nil {
			return err
		}
		previous = current.Avatar
		user, err = qtx.UpdateUserAvatar(ctx, database.UpdateUserAvatarParams{
			Avatar: avatar,
			ID:     userID,
		})
		return err
	})
	if err != nil {
		return database.UpdateUserAvatarRow{}, sql.NullString{}, err
	}
	return user, previous, nil
}

func uploadedAvatarFileName(avatarURL string) string {
	name, ok := strings.CutPrefix(avatarURL, uploadedAvatarURLPrefix)
	if !ok {
		return ""
	}
	return name
}

// The name comes from a stored value; this shape cannot reach another user's
// file or leave the avatars directory.
func isOwnUploadedAvatarName(userID int64, name string) bool {
	rest, ok := strings.CutPrefix(name, strconv.FormatInt(userID, 10)+"-")
	if !ok {
		return false
	}
	ext := filepath.Ext(rest)
	stamp := strings.TrimSuffix(rest, ext)
	if stamp == "" || strings.Trim(stamp, "0123456789") != "" {
		return false
	}
	return helpers.IsImageExtension(ext)
}

// The path comes from a stored value, so only the exact name the upload makes
// for this user is deleted.
func (app *Application) deleteUploadedAvatar(userID int64, avatarURL string) {
	name := uploadedAvatarFileName(avatarURL)
	if !isOwnUploadedAvatarName(userID, name) {
		return
	}

	fullPath := filepath.Join(app.CurrentSettings().StaticDir, "avatars", name)
	if err := os.Remove(fullPath); err != nil {
		if !os.IsNotExist(err) {
			app.Logger.Error("failed to delete old avatar file", "error", err, "path", fullPath)
		}
	} else {
		app.Logger.Info("deleted old avatar file", "path", fullPath)
	}
}
