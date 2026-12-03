package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/scanner"
)

func generalSettingsBody(staticDir string) string {
	return generalSettingsBodyWithWatcher(staticDir, true)
}

func generalSettingsBodyWithWatcher(staticDir string, watcher bool) string {
	transcodeDir := filepath.Join(filepath.Dir(staticDir), "transcode")
	return fmt.Sprintf(`{
		"tmdb_key": "tmdb-key",
		"spotify_client_id": "spotify-id",
		"spotify_client_secret": "spotify-secret",
		"enable_apple_lookups": false,
		"enable_musicbrainz": false,
		"musicbrainz_url": "https://mirror.example/mb/",
		"theaudiodb_key": " audiodb-key ",
		"fanarttv_key": "fanart-key",
		"enable_watcher": %t,
		"download_images": true,
		"static_dir": %q,
		"transcode_dir": %q
	}`, watcher, staticDir, transcodeDir)
}

func TestUpdateGeneralSettings_UpdatesDatabaseAndApplicationSettings(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Settings Admin", "settings-admin@example.com", true)

	staticDir := filepath.Join(t.TempDir(), "static")
	w := serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/general", generalSettingsBody(staticDir))

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	settings, err := app.Queries.GetSettings(context.Background())
	if err != nil {
		t.Fatalf("GetSettings after update: %v", err)
	}

	if settings.TmdbKey.String != "tmdb-key" || !settings.TmdbKey.Valid {
		t.Fatalf("expected TMDB key to be saved, got %q valid=%v", settings.TmdbKey.String, settings.TmdbKey.Valid)
	}
	if settings.SpotifyClientID.String != "spotify-id" || !settings.SpotifyClientID.Valid {
		t.Fatalf("expected Spotify client ID to be saved, got %q valid=%v", settings.SpotifyClientID.String, settings.SpotifyClientID.Valid)
	}
	if settings.SpotifyClientSecret.String != "spotify-secret" || !settings.SpotifyClientSecret.Valid {
		t.Fatalf("expected Spotify client secret to be saved, got %q valid=%v", settings.SpotifyClientSecret.String, settings.SpotifyClientSecret.Valid)
	}
	if settings.TheaudiodbKey.String != "audiodb-key" || settings.FanarttvKey.String != "fanart-key" {
		t.Fatalf("expected the TheAudioDB and fanart.tv keys to be saved trimmed, got %q %q", settings.TheaudiodbKey.String, settings.FanarttvKey.String)
	}
	if !settings.EnableWatcher || !settings.DownloadImages {
		t.Fatal("expected boolean general settings to be enabled")
	}
	if settings.EnableAppleLookups || app.CurrentSettings().EnableAppleLookups {
		t.Fatal("expected Apple lookups to be turned off in the database and the application settings")
	}
	if settings.StaticDir != staticDir {
		t.Fatalf("expected static dir %q, got %q", staticDir, settings.StaticDir)
	}
	if settings.TranscodeDir != filepath.Join(filepath.Dir(staticDir), "transcode") {
		t.Fatalf("expected transcode dir to be saved, got %q", settings.TranscodeDir)
	}
	if app.settings.StaticDir != staticDir {
		t.Fatal("expected app.settings to reflect the saved general settings")
	}
	if app.settings.SpotifyClientSecret.String != "spotify-secret" || !app.settings.SpotifyClientSecret.Valid {
		t.Fatalf("expected app.settings Spotify client secret to be saved, got %q valid=%v", app.settings.SpotifyClientSecret.String, app.settings.SpotifyClientSecret.Valid)
	}
}

// A save requests an artwork pass when it changes one of the two settings a
// pass reads: the download flag, or the static directory the copies live in.
func TestUpdateGeneralSettings_RequestsAnArtworkPassForItsSettings(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Settings Admin", "settings-admin@example.com", true)
	artwork := &artworkRequests{}
	app.Artwork = artwork
	// Albums' own art lives in the static directory too, so moving it asks
	// the music worker to copy it again.
	music := &musicLookupRequests{musicStartFunc: func() scanner.StartResult { return scanner.StartResult{} }}
	app.MusicScanner = music
	staticDir := filepath.Join(t.TempDir(), "static")
	otherStaticDir := filepath.Join(t.TempDir(), "static")

	// Moving the directory while downloads are on, or turning them off, also
	// points the columns back at their sources before the response.
	downloadsOff := func(dir string) string {
		return strings.Replace(generalSettingsBody(dir), `"download_images": true`, `"download_images": false`, 1)
	}
	steps := []struct {
		name        string
		body        string
		wantPasses  int32
		wantReverts int32
		wantLookups int32
	}{
		{"turning downloads on", generalSettingsBody(staticDir), 1, 0, 1},
		{"saving the same values", generalSettingsBody(staticDir), 1, 0, 1},
		{"changing another setting", generalSettingsBodyWithWatcher(staticDir, false), 1, 0, 1},
		{"moving the static directory", generalSettingsBody(otherStaticDir), 2, 1, 2},
		{"turning downloads off", downloadsOff(otherStaticDir), 3, 2, 2},
		{"moving the directory while off", downloadsOff(staticDir), 4, 2, 3},
	}
	for _, step := range steps {
		w := serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/general", step.body)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", step.name, w.Code, w.Body.String())
		}
		if artwork.count.Load() != step.wantPasses || artwork.reverts.Load() != step.wantReverts {
			t.Fatalf("%s: passes = %d, reverts = %d; want %d and %d", step.name, artwork.count.Load(), artwork.reverts.Load(), step.wantPasses, step.wantReverts)
		}
		if music.lookups.Load() != step.wantLookups {
			t.Fatalf("%s: music lookup passes = %d, want %d", step.name, music.lookups.Load(), step.wantLookups)
		}
	}
}

// A save that changes what the lookup stages read asks the music worker for
// a pass while a stage is on: MusicBrainz, or Spotify with its credentials.
// The URL is stored normalized and anything but an http or https address is
// refused.
func TestUpdateGeneralSettings_MusicBrainzLookups(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Settings Admin", "settings-admin@example.com", true)
	app.Artwork = &artworkRequests{}
	music := &musicLookupRequests{musicStartFunc: func() scanner.StartResult { return scanner.StartResult{} }}
	app.MusicScanner = music
	staticDir := filepath.Join(t.TempDir(), "static")
	body := func(enabled bool, url string) string {
		value := strings.Replace(generalSettingsBody(staticDir), `"enable_musicbrainz": false`, fmt.Sprintf(`"enable_musicbrainz": %t`, enabled), 1)
		return strings.Replace(value, `"https://mirror.example/mb/"`, strconv.Quote(url), 1)
	}
	withFanartKey := func(body, key string) string {
		return strings.Replace(body, `"fanarttv_key": "fanart-key"`, `"fanarttv_key": `+strconv.Quote(key), 1)
	}
	withoutSpotify := func(body string) string {
		return strings.Replace(body, `"spotify_client_secret": "spotify-secret"`, `"spotify_client_secret": ""`, 1)
	}

	steps := []struct {
		name        string
		body        string
		wantURL     string
		wantEnabled bool
		wantLookups int32
	}{
		// The first save also moves the static directory, which asks for one.
		{"off, on a mirror", withoutSpotify(body(false, " https://mirror.example/mb/ ")), "https://mirror.example/mb", false, 1},
		{"turning it on", withoutSpotify(body(true, "https://mirror.example/mb")), "https://mirror.example/mb", true, 2},
		{"saving the same values", withoutSpotify(body(true, "https://mirror.example/mb/")), "https://mirror.example/mb", true, 2},
		{"moving to the official service", withoutSpotify(body(true, "https://musicbrainz.org")), "https://musicbrainz.org", true, 3},
		// Another key asks for a pass: fanart.tv has more to look up.
		{"a new fanart.tv key", withoutSpotify(withFanartKey(body(true, "https://musicbrainz.org"), "other")), "https://musicbrainz.org", true, 4},
		// With every stage off, nothing is left to look up.
		{"turning it off", withoutSpotify(body(false, "https://musicbrainz.org")), "https://musicbrainz.org", false, 4},
		{"moving while off", withoutSpotify(body(false, "http://10.0.0.2:5000")), "http://10.0.0.2:5000", false, 4},
		{"a new key while off", withoutSpotify(withFanartKey(body(false, "http://10.0.0.2:5000"), "")), "http://10.0.0.2:5000", false, 4},
		// Spotify credentials turn its stages on, and while they are on any
		// change asks again: it stopped whichever stage was running.
		{"Spotify credentials", body(false, "http://10.0.0.2:5000"), "http://10.0.0.2:5000", false, 5},
		{"moving while only Spotify is on", body(false, "https://musicbrainz.org"), "https://musicbrainz.org", false, 6},
		{"removing the credentials", withoutSpotify(body(false, "https://musicbrainz.org")), "https://musicbrainz.org", false, 6},
	}
	for _, step := range steps {
		w := serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/general", step.body)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", step.name, w.Code, w.Body.String())
		}
		stored := app.CurrentSettings()
		if stored.MusicbrainzUrl != step.wantURL || stored.EnableMusicbrainz != step.wantEnabled {
			t.Fatalf("%s: stored %q enabled %v, want %q %v", step.name, stored.MusicbrainzUrl, stored.EnableMusicbrainz, step.wantURL, step.wantEnabled)
		}
		if !strings.Contains(w.Body.String(), `"musicbrainz_url":"`+step.wantURL+`"`) {
			t.Fatalf("%s: response = %s", step.name, w.Body.String())
		}
		if music.lookups.Load() != step.wantLookups {
			t.Fatalf("%s: music lookup passes = %d, want %d", step.name, music.lookups.Load(), step.wantLookups)
		}
	}

	before := *app.CurrentSettings()
	for _, url := range []string{"", "musicbrainz.org", "ftp://musicbrainz.org", "https://musicbrainz.org/?x=1"} {
		w := serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/general", body(true, url))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "MusicBrainz URL") {
			t.Fatalf("url %q: status %d: %s", url, w.Code, w.Body.String())
		}
	}
	if *app.CurrentSettings() != before {
		t.Fatal("a refused URL changed the settings")
	}
}

// A new TheAudioDB or fanart.tv key forgets that provider's outcomes, so the
// pass it asks for looks everything up again; other providers keep theirs.
func TestUpdateGeneralSettings_ANewKeyForgetsItsProvidersOutcomes(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Settings Admin", "settings-admin@example.com", true)
	app.MusicScanner = &musicLookupRequests{musicStartFunc: func() scanner.StartResult { return scanner.StartResult{} }}
	staticDir := filepath.Join(t.TempDir(), "static")
	w := serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/general", generalSettingsBody(staticDir))
	if w.Code != http.StatusOK {
		t.Fatalf("seed: status %d: %s", w.Code, w.Body.String())
	}
	_, err := app.DB.Exec(`INSERT INTO musicians (id, name, sort_name) VALUES (1, 'Band', 'Band')`)
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"theaudiodb", "fanarttv", "musicbrainz"} {
		_, err = app.DB.Exec(`INSERT INTO music_provider_matches (entity_type, entity_id, provider, status) VALUES ('musician', 1, ?, 'unmatched')`, provider)
		if err != nil {
			t.Fatal(err)
		}
	}
	providers := func() []string {
		rows, err := app.DB.Query(`SELECT provider FROM music_provider_matches ORDER BY provider`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var names []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			names = append(names, name)
		}
		return names
	}

	w = serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/general", generalSettingsBody(staticDir))
	if got := providers(); w.Code != http.StatusOK || strings.Join(got, ",") != "fanarttv,musicbrainz,theaudiodb" {
		t.Fatalf("saving the same keys: status %d, outcomes %v", w.Code, got)
	}
	body := strings.Replace(generalSettingsBody(staticDir), `"theaudiodb_key": " audiodb-key "`, `"theaudiodb_key": "new-key"`, 1)
	w = serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/general", body)
	if got := providers(); w.Code != http.StatusOK || strings.Join(got, ",") != "fanarttv,musicbrainz" {
		t.Fatalf("a new TheAudioDB key: status %d, outcomes %v", w.Code, got)
	}

	// The key and the forgetting commit together: a failed delete saves no
	// key, so saving it again still forgets the old key's outcomes.
	_, err = app.DB.Exec(`CREATE TRIGGER fail_outcome_delete BEFORE DELETE ON music_provider_matches BEGIN SELECT RAISE(ABORT, 'boom'); END`)
	if err != nil {
		t.Fatal(err)
	}
	body = strings.Replace(generalSettingsBody(staticDir), `"fanarttv_key": "fanart-key"`, `"fanarttv_key": "other-key"`, 1)
	w = serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/general", body)
	var stored string
	err = app.DB.QueryRow(`SELECT fanarttv_key FROM settings`).Scan(&stored)
	if err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusInternalServerError || stored != "fanart-key" || app.CurrentSettings().FanarttvKey.String != "fanart-key" {
		t.Fatalf("a failed forget: status %d, stored key %q, current %q", w.Code, stored, app.CurrentSettings().FanarttvKey.String)
	}
}

type musicLookupRequests struct {
	musicStartFunc
	lookups atomic.Int32
}

func (m *musicLookupRequests) RequestLookups() { m.lookups.Add(1) }

func TestGeneralSettingsRestartRequired_OnlyForStartupClients(t *testing.T) {
	previous := database.Setting{
		TmdbKey:      sql.NullString{String: "tmdb-key", Valid: true},
		StaticDir:    "/srv/igloo/static",
		TranscodeDir: "/srv/igloo/transcode",
	}
	tests := []struct {
		name   string
		change func(*database.Setting)
		want   bool
	}{
		{"tmdb key", func(s *database.Setting) { s.TmdbKey.String = "rotated" }, true},
		{"spotify client id", func(s *database.Setting) { s.SpotifyClientID = sql.NullString{String: "id", Valid: true} }, false},
		{"spotify client secret", func(s *database.Setting) { s.SpotifyClientSecret = sql.NullString{String: "secret", Valid: true} }, false},
		{"static dir", func(s *database.Setting) { s.StaticDir = "/elsewhere/static" }, false},
		{"transcode dir", func(s *database.Setting) { s.TranscodeDir = "/elsewhere/transcode" }, false},
		{"download images flag", func(s *database.Setting) { s.DownloadImages = true }, false},
		{"watcher flag", func(s *database.Setting) { s.EnableWatcher = true }, false},
		{"apple lookups flag", func(s *database.Setting) { s.EnableAppleLookups = true }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			next := previous
			tt.change(&next)
			if got := generalSettingsRestartRequired(&previous, next); got != tt.want {
				t.Fatalf("restart required = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSettingsHandlers_ConformToOpenAPI(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Settings Admin", "settings-admin@example.com", true)
	handler := authenticatedRouter(t, app, admin.ID)

	serveOpenAPIExchange(t, handler, "getSettings", httptest.NewRequest(http.MethodGet, "/api/settings", nil), http.StatusOK)
	serveOpenAPIExchange(t, handler, "getGeneralSettings", httptest.NewRequest(http.MethodGet, "/api/settings/general", nil), http.StatusOK)

	staticDir := filepath.Join(t.TempDir(), "static")
	// The watcher stays off: on, it would walk the libraries saved below as
	// they arm, and the scan triggers here would find that walk running.
	generalReq := newOpenAPIJSONRequest(http.MethodPut, "/api/settings/general", generalSettingsBodyWithWatcher(staticDir, false))
	serveOpenAPIExchange(t, handler, "updateGeneralSettings", generalReq, http.StatusOK)

	mediaRoot := t.TempDir()
	moviesDir := filepath.Join(mediaRoot, "movies")
	showsDir := filepath.Join(mediaRoot, "shows")
	musicDir := filepath.Join(mediaRoot, "music")
	for _, dir := range []string{moviesDir, showsDir, musicDir} {
		_, err := helpers.GetOrCreateDir(dir)
		if err != nil {
			t.Fatalf("create media directory: %v", err)
		}
	}
	libraryBody := fmt.Sprintf(`{"movies_dir":%q,"shows_dir":%q,"music_dir":%q}`, moviesDir, showsDir, musicDir)
	libraryReq := newOpenAPIJSONRequest(http.MethodPut, "/api/settings/libraries", libraryBody)
	serveOpenAPIExchange(t, handler, "updateLibrarySettings", libraryReq, http.StatusOK)

	serveOpenAPIExchange(t, handler, "getScanStatus", httptest.NewRequest(http.MethodGet, "/api/settings/scan", nil), http.StatusOK)
	serveOpenAPIExchange(t, handler, "triggerMusicScan", httptest.NewRequest(http.MethodPost, "/api/settings/scan/music", nil), http.StatusOK)
	serveOpenAPIExchange(t, handler, "triggerMovieScan", httptest.NewRequest(http.MethodPost, "/api/settings/scan/movies", nil), http.StatusOK)
	serveOpenAPIExchange(t, handler, "triggerShowScan", httptest.NewRequest(http.MethodPost, "/api/settings/scan/shows", nil), http.StatusOK)
	// The scans just started: the combined report holds running reports.
	serveOpenAPIExchange(t, handler, "getScanStatus", httptest.NewRequest(http.MethodGet, "/api/settings/scan", nil), http.StatusOK)
	app.Wait.Wait()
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

func TestUpdateGeneralSettings_ClearsOptionalStringSettings(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Settings Admin", "settings-admin@example.com", true)

	staticDir := filepath.Join(t.TempDir(), "static")
	w := serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/general", generalSettingsBody(staticDir))
	if w.Code != http.StatusOK {
		t.Fatalf("expected setup update 200, got %d: %s", w.Code, w.Body.String())
	}

	clearBody := fmt.Sprintf(`{
		"tmdb_key": "",
		"spotify_client_id": "",
		"spotify_client_secret": "",
		"enable_apple_lookups": true,
		"enable_musicbrainz": false,
		"musicbrainz_url": "https://musicbrainz.org",
		"theaudiodb_key": " ",
		"fanarttv_key": "",
		"enable_watcher": false,
		"download_images": false,
		"static_dir": %q,
		"transcode_dir": %q
	}`, staticDir, filepath.Join(filepath.Dir(staticDir), "transcode"))
	w = serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/general", clearBody)
	if w.Code != http.StatusOK {
		t.Fatalf("expected clear update 200, got %d: %s", w.Code, w.Body.String())
	}

	settings, err := app.Queries.GetSettings(context.Background())
	if err != nil {
		t.Fatalf("GetSettings after clear: %v", err)
	}
	if settings.TmdbKey.Valid || settings.SpotifyClientID.Valid || settings.SpotifyClientSecret.Valid || settings.TheaudiodbKey.Valid || settings.FanarttvKey.Valid {
		t.Fatal("expected optional string settings to be cleared")
	}
}

func TestUpdateGeneralSettings_RejectsEmptyRequiredDirectories(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Settings Admin", "settings-admin@example.com", true)

	w := serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/general", generalSettingsBody(""))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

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

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	// The artwork syncer keeps clear of the library roots, so new roots
	// start a pass.
	if artwork.count.Load() != 1 {
		t.Fatalf("artwork passes requested = %d, want 1", artwork.count.Load())
	}

	settings, err := app.Queries.GetSettings(context.Background())
	if err != nil {
		t.Fatalf("GetSettings after update: %v", err)
	}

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

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	settings, err := app.Queries.GetSettings(context.Background())
	if err != nil {
		t.Fatalf("GetSettings after update: %v", err)
	}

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
	if w.Code != http.StatusOK {
		t.Fatalf("seed: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	w = serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/libraries", "null")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}

	settings, err := app.Queries.GetSettings(context.Background())
	if err != nil {
		t.Fatalf("GetSettings after rejected update: %v", err)
	}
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

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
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
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	body := fmt.Sprintf(`{"movies_dir": %q, "shows_dir": null, "music_dir": null}`, dir)
	w := serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/libraries", body)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestUpdateGeneralSettings_RejectsNonAdminUser(t *testing.T) {
	app := setupSessionTestApp(t)

	user := createTestUser(t, app, "Regular User", "regular@example.com", false)

	handler := authenticatedRouter(t, app, user.ID)
	req := httptest.NewRequest(http.MethodPut, "/api/settings/general", strings.NewReader(generalSettingsBody(
		filepath.Join(t.TempDir(), "static"),
	)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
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

// The endpoint replaces the whole configuration, so a field the request leaves
// out used to read as blank or false and erase the stored value.
func TestUpdateGeneralSettings_RejectsMissingRequiredFields(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Settings Admin", "settings-admin@example.com", true)
	handler := authenticatedRouter(t, app, admin.ID)

	staticDir := filepath.Join(t.TempDir(), "static")
	w := serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/general", generalSettingsBody(staticDir))
	if w.Code != http.StatusOK {
		t.Fatalf("seed update status = %d, want 200: %s", w.Code, w.Body.String())
	}
	seeded, err := app.Queries.GetSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	var complete map[string]any
	err = json.Unmarshal([]byte(generalSettingsBody(staticDir)), &complete)
	if err != nil {
		t.Fatal(err)
	}

	for field := range complete {
		for _, variant := range []string{"omitted", "null"} {
			t.Run(field+"/"+variant, func(t *testing.T) {
				body := make(map[string]any, len(complete))
				maps.Copy(body, complete)
				if variant == "null" {
					body[field] = nil
				} else {
					delete(body, field)
				}
				encoded, err := json.Marshal(body)
				if err != nil {
					t.Fatal(err)
				}

				req := newOpenAPIJSONRequest(http.MethodPut, "/api/settings/general", string(encoded))
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, req)
				assertOpenAPIResponse(t, "updateGeneralSettings", req, w)
				if w.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
				}
				if !strings.Contains(w.Body.String(), field+" is required") {
					t.Fatalf("body = %s, want it to name %s", w.Body.String(), field)
				}

				stored, err := app.Queries.GetSettings(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				if stored != seeded {
					t.Fatalf("settings changed by a rejected request:\n got %+v\nwant %+v", stored, seeded)
				}
				if *app.CurrentSettings() != seeded {
					t.Fatal("in-memory settings changed by a rejected request")
				}
			})
		}
	}
}

// A save writes the database, whose one connection can be busy with a scanner
// batch. Readers, among them every poster and HLS start, keep the current copy
// meanwhile rather than waiting on the write.
func TestWithSettingsWrite_ReadersKeepTheCurrentCopyDuringTheWrite(t *testing.T) {
	app := setupTestApp(t)
	before := app.CurrentSettings()

	entered := make(chan struct{})
	release := make(chan struct{})
	written := make(chan error, 1)
	go func() {
		_, err := app.withSettingsWrite(func(current database.Setting) (database.Setting, error) {
			close(entered)
			<-release
			current.TranscodeDir = "/elsewhere"
			return current, nil
		})
		written <- err
	}()
	<-entered

	read := make(chan *database.Setting, 1)
	go func() {
		read <- app.CurrentSettings()
	}()
	select {
	case got := <-read:
		if got != before {
			close(release)
			t.Fatal("a reader saw a new copy before the write finished")
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("CurrentSettings waited for the settings write")
	}

	close(release)
	err := <-written
	if err != nil {
		t.Fatalf("withSettingsWrite: %v", err)
	}
	if app.CurrentSettings().TranscodeDir != "/elsewhere" {
		t.Fatalf("TranscodeDir = %q after the write, want /elsewhere", app.CurrentSettings().TranscodeDir)
	}
}
