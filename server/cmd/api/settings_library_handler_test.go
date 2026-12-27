package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

func TestUpdateLibrarySettings_UpdatesMediaDirectories(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Settings Admin", "settings-admin@example.com", true)
	artwork := &artworkRequests{}
	app.Artwork = artwork

	root := t.TempDir()
	moviesDir := filepath.Join(root, "movies")
	showsDir := filepath.Join(root, "shows")
	musicDir := filepath.Join(root, "music")
	for _, dir := range []string{moviesDir, showsDir, musicDir} {
		if _, err := helpers.GetOrCreateDir(dir); err != nil {
			t.Fatalf("create media dir %s: %v", dir, err)
		}
	}

	body := fmt.Sprintf(`{
		"movies_dir": %q,
		"shows_dir": %q,
		"music_dir": %q
	}`, moviesDir, showsDir, musicDir)
	w := serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/libraries", body)

	must.Status(t, w, http.StatusOK)
	// The artwork syncer keeps clear of the library roots, so new roots
	// start a pass.
	if artwork.count.Load() != 1 {
		t.Fatalf("artwork passes requested = %d, want 1", artwork.count.Load())
	}

	settings, err := app.Queries.GetSettings(context.Background())
	must.NoErr(t, err, "GetSettings after update")

	if settings.MoviesDir.String != moviesDir || !settings.MoviesDir.Valid {
		t.Fatalf("expected movies dir %q, got %q valid=%v", moviesDir, settings.MoviesDir.String, settings.MoviesDir.Valid)
	}
	if settings.ShowsDir.String != showsDir || !settings.ShowsDir.Valid {
		t.Fatalf("expected shows dir %q, got %q valid=%v", showsDir, settings.ShowsDir.String, settings.ShowsDir.Valid)
	}
	if settings.MusicDir.String != musicDir || !settings.MusicDir.Valid {
		t.Fatalf("expected music dir %q, got %q valid=%v", musicDir, settings.MusicDir.String, settings.MusicDir.Valid)
	}
}

func TestUpdateLibrarySettings_ClearsMediaDirectories(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Settings Admin", "settings-admin@example.com", true)

	w := serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/libraries", `{
		"movies_dir": "",
		"shows_dir": null,
		"music_dir": ""
	}`)

	must.Status(t, w, http.StatusOK)

	settings, err := app.Queries.GetSettings(context.Background())
	must.NoErr(t, err, "GetSettings after update")

	if settings.MoviesDir.Valid || settings.ShowsDir.Valid || settings.MusicDir.Valid {
		t.Fatal("expected media directories to be cleared")
	}
}

func TestUpdateLibrarySettings_RejectsANullBody(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Settings Admin", "settings-admin@example.com", true)

	moviesDir := t.TempDir()
	body := fmt.Sprintf(`{"movies_dir": %q, "shows_dir": null, "music_dir": null}`, moviesDir)
	w := serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/libraries", body)
	must.Status(t, w, http.StatusOK)

	w = serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/libraries", "null")
	must.Status(t, w, http.StatusBadRequest)

	settings, err := app.Queries.GetSettings(context.Background())
	must.NoErr(t, err, "GetSettings after rejected update")
	if !settings.MoviesDir.Valid || settings.MoviesDir.String != moviesDir {
		t.Fatalf("expected movies dir %q to survive, got %q valid=%v", moviesDir, settings.MoviesDir.String, settings.MoviesDir.Valid)
	}
}

func TestUpdateLibrarySettings_RejectsMissingMediaDirectory(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Settings Admin", "settings-admin@example.com", true)

	body := fmt.Sprintf(`{
		"movies_dir": %q,
		"shows_dir": null,
		"music_dir": null
	}`, filepath.Join(t.TempDir(), "missing"))
	w := serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/libraries", body)

	must.Status(t, w, http.StatusBadRequest)
}

// Startup rejects a library directory it cannot open, so saving one must too;
// otherwise it saves with 200 and is blanked at the next restart.
func TestUpdateLibrarySettings_RejectsUnreadableMediaDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any directory")
	}
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Settings Admin", "settings-admin@example.com", true)

	dir := filepath.Join(t.TempDir(), "locked")
	err := os.Mkdir(dir, 0o000)
	must.NoErr(t, err)
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	body := fmt.Sprintf(`{"movies_dir": %q, "shows_dir": null, "music_dir": null}`, dir)
	w := serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/libraries", body)
	must.Status(t, w, http.StatusBadRequest)
}
