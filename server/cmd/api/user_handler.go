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
	"unicode/utf8"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

// The plaintext PIN is never included, only whether one is set.
type userResponse struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Email     string  `json:"email"`
	IsAdmin   bool    `json:"is_admin"`
	Avatar    *string `json:"avatar"`
	HasPin    bool    `json:"has_pin"`
	CreatedAt string  `json:"created_at"`
	UpdatedAt string  `json:"updated_at"`
}

func newUserResponse(id int64, name, email string, isAdmin bool, avatar sql.NullString, hasPin bool, createdAt, updatedAt string) userResponse {
	return userResponse{
		ID:        id,
		Name:      name,
		Email:     email,
		IsAdmin:   isAdmin,
		Avatar:    helpers.StringPtrFromNull(avatar),
		HasPin:    hasPin,
		CreatedAt: createdAt,
		UpdatedAt: updatedAt,
	}
}

func (app *Application) userLookupFailed(w http.ResponseWriter, err error, logMessage string, userID int64) {
	if errors.Is(err, sql.ErrNoRows) {
		helpers.ErrorJSON(w, errors.New(notAuthorizedMessage), http.StatusUnauthorized)
		return
	}
	app.serverError(w, err, logMessage, internalServerErrorMessage, "user_id", userID)
}

func validatePassword(password, label string) error {
	passwordLength := utf8.RuneCountInString(password)
	if passwordLength < 9 {
		return fmt.Errorf("%s must be at least 9 characters", label)
	}
	passwordBytes := len(password)
	if passwordBytes > helpers.USER_PASSWORD_MAX_BYTES {
		return fmt.Errorf("%s must be at most %d UTF-8 bytes", label, helpers.USER_PASSWORD_MAX_BYTES)
	}
	return nil
}

const (
	userNameMaxLength  = 100
	userEmailMaxLength = 255
)

const (
	userNotFoundMessage    = "user not found"
	nameRequiredMessage    = "name is required"
	emailRequiredMessage   = "email is required"
	isAdminRequiredMessage = "is_admin is required"

	// How SQLite words a unique-index collision; detects a taken email.
	uniqueConstraintErrorFragment = "UNIQUE constraint"
)

func validateUserName(name string) error {
	if name == "" {
		return errors.New(nameRequiredMessage)
	}
	if utf8.RuneCountInString(name) > userNameMaxLength {
		return fmt.Errorf("name must be %d characters or less", userNameMaxLength)
	}
	return nil
}

func validateUserEmail(email string) error {
	if email == "" {
		return errors.New(emailRequiredMessage)
	}
	if utf8.RuneCountInString(email) > userEmailMaxLength {
		return fmt.Errorf("email must be %d characters or less", userEmailMaxLength)
	}
	return nil
}

type UpdateUserNameRequest struct {
	Name string `json:"name"`
}

func (app *Application) UpdateUserName(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	var req UpdateUserNameRequest
	ok := readRequestJSON(w, r, &req)
	if !ok {
		return
	}

	if err := validateUserName(req.Name); err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return
	}

	user, err := app.Queries.UpdateUserName(r.Context(), database.UpdateUserNameParams{
		Name: req.Name,
		ID:   userID,
	})
	if err != nil {
		app.serverError(w, err, "failed to update user name", internalServerErrorMessage, "user_id", userID)
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{
			"user": newUserResponse(user.ID, user.Name, user.Email, user.IsAdmin, user.Avatar, user.Pin.Valid, user.CreatedAt, user.UpdatedAt),
		},
	})
}

type UpdateUserEmailRequest struct {
	Email string `json:"email"`
}

// Cookie session only: the email is the sign-in name, so a stolen device token
// must not move the account.
func (app *Application) UpdateUserEmail(w http.ResponseWriter, r *http.Request) {
	userID, ok := app.requireSessionUserID(w, r)
	if !ok {
		return
	}

	var req UpdateUserEmailRequest
	ok = readRequestJSON(w, r, &req)
	if !ok {
		return
	}

	req.Email = strings.TrimSpace(req.Email)

	if err := validateUserEmail(req.Email); err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return
	}

	user, err := app.Queries.UpdateUserEmail(r.Context(), database.UpdateUserEmailParams{
		Email: req.Email,
		ID:    userID,
	})
	if err != nil {
		if strings.Contains(err.Error(), uniqueConstraintErrorFragment) {
			helpers.ErrorJSON(w, errors.New("that email address is already in use"), http.StatusConflict)
			return
		}
		app.serverError(w, err, "failed to update user email", internalServerErrorMessage, "user_id", userID)
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{
			"user": newUserResponse(user.ID, user.Name, user.Email, user.IsAdmin, user.Avatar, user.Pin.Valid, user.CreatedAt, user.UpdatedAt),
		},
	})
}

type UpdateUserPasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// Cookie session only: a stolen device token must not guess passwords or lock
// the owner out.
func (app *Application) UpdateUserPassword(w http.ResponseWriter, r *http.Request) {
	userID, ok := app.requireSessionUserID(w, r)
	if !ok {
		return
	}

	var req UpdateUserPasswordRequest
	ok = readRequestJSON(w, r, &req)
	if !ok {
		return
	}

	if req.CurrentPassword == "" || req.NewPassword == "" {
		helpers.ErrorJSON(w, errors.New("current and new password are required"), http.StatusBadRequest)
		return
	}

	if err := validatePassword(req.NewPassword, "new password"); err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return
	}

	user, err := app.Queries.GetUser(r.Context(), userID)
	if err != nil {
		app.userLookupFailed(w, err, "failed to fetch user for password update", userID)
		return
	}

	// The current-password check is a password oracle: login budget size, per user.
	if allowed, wait := app.AuthLimiter.Allow("password:"+strconv.FormatInt(userID, 10), loginAttemptLimit, loginAttemptWindow); !allowed {
		tooManyAttempts(w, wait)
		return
	}

	match, err := helpers.PasswordMatches(req.CurrentPassword, user.Password)
	if err != nil {
		app.serverError(w, err, comparePasswordHashLogMessage, internalServerErrorMessage, "user_id", userID)
		return
	}

	if !match {
		helpers.ErrorJSON(w, errors.New("current password is incorrect"), http.StatusUnauthorized)
		return
	}

	hashedPassword, err := helpers.HashPassword(req.NewPassword)
	if err != nil {
		app.serverError(w, err, "failed to hash new password", internalServerErrorMessage, "user_id", userID)
		return
	}

	version, err := app.changePassword(r.Context(), userID, hashedPassword)
	if err != nil {
		app.serverError(w, err, "failed to update user password", internalServerErrorMessage, "user_id", userID)
		return
	}
	app.keepSessionAfterPasswordChange(r, userID, version)

	app.Logger.Info("user password updated successfully", "user_id", userID)

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Message: "Password updated successfully"})
}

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

const uploadedAvatarURLPrefix = helpers.STATIC_URL_PREFIX + "avatars/"

const maxAvatarSize = 20 << 20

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
	tx, err := app.DB.BeginTx(ctx, nil)
	if err != nil {
		return database.UpdateUserAvatarRow{}, sql.NullString{}, err
	}
	defer func() { _ = tx.Rollback() }()

	qtx := app.Queries.WithTx(tx)
	current, err := qtx.GetUser(ctx, userID)
	if err != nil {
		return database.UpdateUserAvatarRow{}, sql.NullString{}, err
	}
	user, err := qtx.UpdateUserAvatar(ctx, database.UpdateUserAvatarParams{
		Avatar: avatar,
		ID:     userID,
	})
	if err != nil {
		return database.UpdateUserAvatarRow{}, sql.NullString{}, err
	}
	err = tx.Commit()
	if err != nil {
		return database.UpdateUserAvatarRow{}, sql.NullString{}, err
	}
	return user, current.Avatar, nil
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

// Cookie session only, like other account changes a stolen device token must
// not reach.
func (app *Application) DeleteUserAccount(w http.ResponseWriter, r *http.Request) {
	userID, ok := app.requireSessionUserID(w, r)
	if !ok {
		return
	}

	user, err := app.Queries.GetUser(r.Context(), userID)
	if err != nil {
		app.userLookupFailed(w, err, "failed to fetch user for deletion", userID)
		return
	}

	if user.IsAdmin {
		helpers.ErrorJSON(w, errors.New("admin accounts cannot be deleted"), http.StatusForbidden)
		return
	}

	rooms, err := app.deleteUserWithRooms(r.Context(), userID)
	if err != nil {
		app.serverError(w, err, "failed to delete user", internalServerErrorMessage, "user_id", userID)
		return
	}

	app.endDeletedUserRooms(r.Context(), rooms)
	app.forgetDeletedSessionUser(userID)
	app.stopPersonalHLSSessionsForOwner(userID)
	app.forgetUserDevices(userID)

	if user.Avatar.Valid {
		app.deleteUploadedAvatar(userID, user.Avatar.String)
	}

	err = app.SessionManager.Destroy(r.Context())
	if err != nil {
		app.Logger.Error("failed to destroy session after account deletion", "error", err)
	}

	app.Logger.Info("user account deleted", "user_id", userID, "email", user.Email)

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Message: "Account deleted successfully"})
}

func (app *Application) deleteUserWithRooms(ctx context.Context, userID int64) (deletedUserRooms, error) {
	tx, err := app.DB.BeginTx(ctx, nil)
	if err != nil {
		return deletedUserRooms{}, err
	}
	defer func() { _ = tx.Rollback() }()

	qtx := app.Queries.WithTx(tx)
	rooms, err := listDeletedUserRooms(ctx, qtx, userID)
	if err != nil {
		return deletedUserRooms{}, err
	}
	err = qtx.DeleteUser(ctx, userID)
	if err != nil {
		return deletedUserRooms{}, err
	}
	return rooms, tx.Commit()
}
