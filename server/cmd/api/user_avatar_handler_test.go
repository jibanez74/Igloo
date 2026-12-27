package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

func avatarUploadRequest(t *testing.T, field, filename string, content []byte) *http.Request {
	t.Helper()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile(field, filename)
	must.NoErr(t, err, "create form file")
	_, err = part.Write(content)
	must.NoErr(t, err, "write form file")
	err = writer.Close()
	must.NoErr(t, err, "close multipart writer")
	// Built through newOpenAPIRequest so the contract check can replay it.
	return newOpenAPIRequest(http.MethodPost, "/api/user/avatar/upload", writer.FormDataContentType(), body.Bytes())
}

// uploadAvatarAs uploads a PNG avatar for userID and returns the file it wrote.
func uploadAvatarAs(t *testing.T, app *Application, userID int64) string {
	t.Helper()

	w := httptest.NewRecorder()
	authenticatedRouter(t, app, userID).ServeHTTP(w, avatarUploadRequest(t, "avatar", "avatar.png", []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR")))
	if w.Code != http.StatusOK {
		t.Fatalf("upload avatar for user %d status = %d: %s", userID, w.Code, w.Body.String())
	}

	stored, err := app.Queries.GetUser(context.Background(), userID)
	must.NoErr(t, err)
	path := filepath.Join(app.CurrentSettings().StaticDir, "avatars", uploadedAvatarFileName(stored.Avatar.String))
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("uploaded avatar %s is missing: %v", path, err)
	}
	return path
}

func TestUploadUserAvatar_RejectsMissingAndNonImageFiles(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Uploader", "uploader@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)

	tests := []struct {
		name        string
		request     *http.Request
		wantMessage string
	}{
		{"missing avatar field", avatarUploadRequest(t, "file", "avatar.png", []byte("\x89PNG\r\n\x1a\n")), "no file uploaded"},
		{"non-image content", avatarUploadRequest(t, "avatar", "avatar.txt", []byte("plain text is not an image")), "invalid file type. Allowed: JPEG, PNG, GIF, WebP"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, tt.request)
			must.Status(t, w, http.StatusBadRequest)
			var resp helpers.JSONResponse
			err := json.Unmarshal(w.Body.Bytes(), &resp)
			must.NoErr(t, err, "decode response")
			if !resp.Error || resp.Message != tt.wantMessage {
				t.Fatalf("response = %+v, want %q", resp, tt.wantMessage)
			}
		})
	}

	stored, err := app.Queries.GetUser(context.Background(), user.ID)
	must.NoErr(t, err)
	if stored.Avatar.Valid {
		t.Fatalf("rejected upload stored an avatar: %q", stored.Avatar.String)
	}
}

// Uploaded avatars live under the static directory; replacing or clearing one
// must remove the previous file so the directory does not fill with orphans.
func TestUserAvatar_ReplacingOrClearingRemovesTheUploadedFile(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Uploader", "uploader@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)
	avatarsDir := filepath.Join(app.CurrentSettings().StaticDir, "avatars")

	var lastURL string
	upload := func(t *testing.T, filename string, content []byte) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, avatarUploadRequest(t, "avatar", filename, content))
		if w.Code != http.StatusOK {
			t.Fatalf("upload %s status = %d: %s", filename, w.Code, w.Body.String())
		}
		stored, err := app.Queries.GetUser(context.Background(), user.ID)
		must.NoErr(t, err)
		if !stored.Avatar.Valid || !strings.HasPrefix(stored.Avatar.String, "/api/static/avatars/") {
			t.Fatalf("stored avatar = %+v, want an uploaded avatar URL", stored.Avatar)
		}
		// Every upload is a new URL, so caches holding the previous image
		// under a year-long max-age do not answer for the new one.
		if stored.Avatar.String == lastURL {
			t.Fatalf("upload %s kept the previous URL %q", filename, lastURL)
		}
		lastURL = stored.Avatar.String
		return filepath.Join(avatarsDir, uploadedAvatarFileName(stored.Avatar.String))
	}
	fileExists := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}

	pngPath := upload(t, "one.png", []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR"))
	if !fileExists(pngPath) {
		t.Fatalf("uploaded avatar %s is missing", pngPath)
	}

	gifPath := upload(t, "two.gif", []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00"))
	if !fileExists(gifPath) {
		t.Fatalf("replacement avatar %s is missing", gifPath)
	}
	if fileExists(pngPath) {
		t.Fatalf("replaced avatar %s was not deleted", pngPath)
	}

	// The same type still gets a file of its own, and the one it replaces goes.
	again := upload(t, "three.gif", []byte("GIF89a\x02\x00\x02\x00\x00\x00\x00"))
	if again == gifPath || !fileExists(again) || fileExists(gifPath) {
		t.Fatalf("same-type replacement = %s (exists=%v), previous %s (exists=%v)", again, fileExists(again), gifPath, fileExists(gifPath))
	}

	req := newOpenAPIJSONRequest(http.MethodPut, "/api/user/avatar", `{"avatar":"https://example.com/avatar.png"}`)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	must.Status(t, w, http.StatusOK)
	if fileExists(again) {
		t.Fatalf("avatar %s survived switching to an external URL", again)
	}
	stored, err := app.Queries.GetUser(context.Background(), user.ID)
	must.NoErr(t, err)
	if stored.Avatar.String != "https://example.com/avatar.png" {
		t.Fatalf("stored avatar = %+v, want the external URL", stored.Avatar)
	}

	cleared := newOpenAPIJSONRequest(http.MethodPut, "/api/user/avatar", `{"avatar":""}`)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, cleared)
	must.Status(t, w, http.StatusOK)
	stored, err = app.Queries.GetUser(context.Background(), user.ID)
	must.NoErr(t, err)
	if stored.Avatar.Valid {
		t.Fatalf("cleared avatar = %+v, want NULL", stored.Avatar)
	}
}

// When the account cannot be pointed at a new upload, the avatar it has must
// be untouched and the new file must not linger.
func TestUploadUserAvatar_FailedAccountUpdateKeepsTheCurrentAvatar(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Uploader", "uploader@example.com", false)
	current := uploadAvatarAs(t, app, user.ID)
	before, err := os.ReadFile(current)
	must.NoErr(t, err)

	_, err = app.DB.Exec(`CREATE TRIGGER fail_avatar BEFORE UPDATE OF avatar ON users BEGIN SELECT RAISE(ABORT, 'avatar update failed'); END`)
	must.NoErr(t, err)
	w := httptest.NewRecorder()
	authenticatedRouter(t, app, user.ID).ServeHTTP(w, avatarUploadRequest(t, "avatar", "replacement.png", []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR-replacement")))
	must.Status(t, w, http.StatusInternalServerError)

	after, err := os.ReadFile(current)
	if err != nil || string(after) != string(before) {
		t.Fatalf("current avatar changed or vanished after a failed upload (%v)", err)
	}
	entries, err := os.ReadDir(filepath.Dir(current))
	must.NoErr(t, err)
	if len(entries) != 1 || entries[0].Name() != filepath.Base(current) {
		t.Fatalf("avatars dir = %v, want only %s", entries, filepath.Base(current))
	}
}

// Concurrent replacements must each delete the file they replaced, so only
// the avatar the account ends up pointing at stays on disk.
func TestUploadUserAvatar_ConcurrentReplacementsLeaveOneFile(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Uploader", "uploader@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)
	uploadAvatarAs(t, app, user.ID)

	var wait sync.WaitGroup
	for i := range 8 {
		wait.Go(func() {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, avatarUploadRequest(t, "avatar", fmt.Sprintf("%d.png", i), []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR")))
			if w.Code != http.StatusOK {
				t.Errorf("upload %d status = %d: %s", i, w.Code, w.Body.String())
			}
		})
	}
	wait.Wait()

	stored, err := app.Queries.GetUser(context.Background(), user.ID)
	must.NoErr(t, err)
	entries, err := os.ReadDir(filepath.Join(app.CurrentSettings().StaticDir, "avatars"))
	must.NoErr(t, err)
	if len(entries) != 1 || entries[0].Name() != uploadedAvatarFileName(stored.Avatar.String) {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("avatars dir = %v, want only the stored %q", names, stored.Avatar.String)
	}
}

func TestIsOwnUploadedAvatarName(t *testing.T) {
	for _, tt := range []struct {
		name string
		want bool
	}{
		{"7-1791677952553000000.png", true},
		{"7-1.webp", true},
		{"17-1791677952553000000.png", false},
		{"7.png", false},
		{"7-.png", false},
		{"7-12a.png", false},
		{"7-123.txt", false},
		{"7-123/../8-123.png", false},
		{"../7-123.png", false},
	} {
		if got := isOwnUploadedAvatarName(7, tt.name); got != tt.want {
			t.Errorf("isOwnUploadedAvatarName(7, %q) = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestUpdateUserAvatar_RejectsValuesThatAreNotExternalURLs(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Uploader", "uploader@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)
	uploaded := uploadAvatarAs(t, app, user.ID)

	for _, avatar := range []string{
		"/api/static/../../igloo.db",
		"/api/static/avatars/1.png",
		"javascript:alert(1)",
		"ftp://example.com/avatar.png",
		"example.com/avatar.png",
		"https:///avatar.png",
		"http://:80",
	} {
		req := newOpenAPIJSONRequest(http.MethodPut, "/api/user/avatar", fmt.Sprintf(`{"avatar":%q}`, avatar))
		serveOpenAPIExchange(t, handler, "updateUserAvatar", req, http.StatusBadRequest)
	}

	stored, err := app.Queries.GetUser(context.Background(), user.ID)
	must.NoErr(t, err)
	if uploadedAvatarFileName(stored.Avatar.String) != filepath.Base(uploaded) {
		t.Fatalf("stored avatar = %+v, want the upload kept after rejected updates", stored.Avatar)
	}
	if _, err := os.Stat(uploaded); err != nil {
		t.Fatalf("rejected updates removed the uploaded avatar: %v", err)
	}
}

// Whatever avatar value is stored, replacing it, or deleting its user, must
// only ever remove that user's own upload.
func TestAvatarDeletion_OnlyRemovesTheOwnersUpload(t *testing.T) {
	app := setupSessionTestApp(t)
	ctx := context.Background()
	owner := createTestUser(t, app, "Owner", "owner@example.com", false)
	other := createTestUser(t, app, "Other", "other@example.com", false)
	admin := createTestUser(t, app, "Admin", "admin@example.com", true)

	otherUpload := uploadAvatarAs(t, app, other.ID)
	outside := filepath.Join(filepath.Dir(app.CurrentSettings().StaticDir), "outside.txt")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	seed := func(avatar string) {
		t.Helper()
		_, err := app.Queries.UpdateUserAvatar(ctx, database.UpdateUserAvatarParams{
			Avatar: sql.NullString{String: avatar, Valid: true},
			ID:     owner.ID,
		})
		must.NoErr(t, err)
	}
	assertKept := func(t *testing.T, when string) {
		t.Helper()
		for _, path := range []string{outside, otherUpload} {
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("%s removed %s: %v", when, path, err)
			}
		}
	}

	ownerHandler := authenticatedRouter(t, app, owner.ID)
	for _, avatar := range []string{
		"/api/static/../outside.txt",
		"/api/static/avatars/../../outside.txt",
		uploadedAvatarURLPrefix + filepath.Base(otherUpload),
	} {
		seed(avatar)
		req := newOpenAPIJSONRequest(http.MethodPut, "/api/user/avatar", `{"avatar":"https://example.com/avatar.png"}`)
		serveOpenAPIExchange(t, ownerHandler, "updateUserAvatar", req, http.StatusOK)
		assertKept(t, "replacing "+avatar)
	}

	seed("/api/static/../outside.txt")
	req := httptest.NewRequest(http.MethodDelete, "/api/admin/users/"+strconv.FormatInt(owner.ID, 10), nil)
	serveOpenAPIExchange(t, authenticatedRouter(t, app, admin.ID), "adminDeleteUser", req, http.StatusOK)
	assertKept(t, "deleting the user")
}
