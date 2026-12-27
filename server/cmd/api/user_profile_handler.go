package main

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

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

	err := validateUserField("name", req.Name, userNameMaxLength)
	if err != nil {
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

	err := validateUserField("email", req.Email, userEmailMaxLength)
	if err != nil {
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
