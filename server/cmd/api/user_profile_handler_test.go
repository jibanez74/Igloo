package main

import (
	"context"
	"encoding/json"
	"fmt"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUserProfileMutationHandlers_ConformToOpenAPI(t *testing.T) {
	app := setupSessionTestApp(t)

	user := createTestUser(t, app, "Original", "original@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)

	tests := []struct {
		name        string
		operationID string
		target      string
		body        string
	}{
		{name: "name", operationID: "updateUserName", target: "/api/user/name", body: `{"name":"Updated Name"}`},
		{name: "email", operationID: "updateUserEmail", target: "/api/user/email", body: `{"email":"updated@example.com"}`},
		{name: "avatar", operationID: "updateUserAvatar", target: "/api/user/avatar", body: `{"avatar":"https://example.com/avatar.png"}`},
		// Last: the change moves the session to a new token, which this
		// fixed-cookie handler does not follow.
		{name: "password", operationID: "updateUserPassword", target: "/api/user/password", body: fmt.Sprintf(`{"current_password":%q,"new_password":"updated password"}`, testUserPassword)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			serveOpenAPIExchange(t, handler, test.operationID, newOpenAPIJSONRequest(http.MethodPut, test.target, test.body), http.StatusOK)
		})
	}

	pngHeader := []byte{'\x89', 'P', 'N', 'G', '\r', '\n', '\x1a', '\n'}
	serveOpenAPIExchange(t, authenticatedRouter(t, app, user.ID), "uploadUserAvatar", avatarUploadRequest(t, "avatar", "avatar.png", pngHeader), http.StatusOK)
}

func TestUserProfileMutations_RejectInvalidInput(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Original", "original@example.com", false)
	createTestUser(t, app, "Taken", "taken@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)

	tests := []struct {
		name        string
		path        string
		body        string
		wantStatus  int
		wantMessage string
	}{
		{"empty name", "/api/user/name", `{"name":""}`, http.StatusBadRequest, "name is required"},
		{"overlong name", "/api/user/name", fmt.Sprintf(`{"name":%q}`, strings.Repeat("é", userNameMaxLength+1)), http.StatusBadRequest, fmt.Sprintf("name must be %d characters or less", userNameMaxLength)},
		{"empty email", "/api/user/email", `{"email":""}`, http.StatusBadRequest, "email is required"},
		{"overlong email", "/api/user/email", fmt.Sprintf(`{"email":%q}`, strings.Repeat("a", userEmailMaxLength+1)), http.StatusBadRequest, fmt.Sprintf("email must be %d characters or less", userEmailMaxLength)},
		{"taken email", "/api/user/email", `{"email":"taken@example.com"}`, http.StatusConflict, "that email address is already in use"},
		{"missing passwords", "/api/user/password", `{"current_password":"","new_password":"replacement pw"}`, http.StatusBadRequest, "current and new password are required"},
		{"wrong current password", "/api/user/password", `{"current_password":"not it","new_password":"replacement pw"}`, http.StatusUnauthorized, "current password is incorrect"},
		{"malformed avatar body", "/api/user/avatar", `{"avatar":`, http.StatusBadRequest, invalidRequestBodyMessage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPut, tt.path, strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", w.Code, tt.wantStatus, w.Body.String())
			}
			var resp helpers.JSONResponse
			err := json.Unmarshal(w.Body.Bytes(), &resp)
			must.NoErr(t, err, "decode response")
			if !resp.Error || resp.Message != tt.wantMessage {
				t.Fatalf("response = %+v, want error %q", resp, tt.wantMessage)
			}
		})
	}

	stored, err := app.Queries.GetUser(context.Background(), user.ID)
	must.NoErr(t, err)
	if stored.Name != "Original" || stored.Email != "original@example.com" || stored.Password != user.Password {
		t.Fatalf("rejected requests changed the user: %+v", stored)
	}
}
