package main

import (
	"database/sql"
	"errors"
	"fmt"
	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/musicbrainz"
	"igloo/cmd/internal/scanner"
	"net/http"
	"strings"
)

type generalSettingsResponse struct {
	TmdbKey             *string `json:"tmdb_key"`
	SpotifyClientID     *string `json:"spotify_client_id"`
	SpotifyClientSecret *string `json:"spotify_client_secret"`
	EnableAppleLookups  bool    `json:"enable_apple_lookups"`
	EnableMusicBrainz   bool    `json:"enable_musicbrainz"`
	MusicBrainzURL      string  `json:"musicbrainz_url"`
	TheAudioDBKey       *string `json:"theaudiodb_key"`
	FanartTVKey         *string `json:"fanarttv_key"`
	EnableWatcher       bool    `json:"enable_watcher"`
	DownloadImages      bool    `json:"download_images"`
	StaticDir           string  `json:"static_dir"`
	TranscodeDir        string  `json:"transcode_dir"`
}

// Every field is a pointer: the endpoint replaces the whole configuration, so
// a missing or null field is a 400 rather than a silent blank or false that
// would erase the stored value.
type updateGeneralSettingsRequest struct {
	TmdbKey             *string `json:"tmdb_key"`
	SpotifyClientID     *string `json:"spotify_client_id"`
	SpotifyClientSecret *string `json:"spotify_client_secret"`
	EnableAppleLookups  *bool   `json:"enable_apple_lookups"`
	EnableMusicBrainz   *bool   `json:"enable_musicbrainz"`
	MusicBrainzURL      *string `json:"musicbrainz_url"`
	TheAudioDBKey       *string `json:"theaudiodb_key"`
	FanartTVKey         *string `json:"fanarttv_key"`
	EnableWatcher       *bool   `json:"enable_watcher"`
	DownloadImages      *bool   `json:"download_images"`
	StaticDir           *string `json:"static_dir"`
	TranscodeDir        *string `json:"transcode_dir"`
}

// generalSettingsValues is the request with every field present and trimmed.
type generalSettingsValues struct {
	tmdbKey, spotifyClientID, spotifyClientSecret, musicBrainzURL, audioDBKey, fanartKey, staticDir, transcodeDir string
	enableAppleLookups, enableMusicBrainz, enableWatcher, downloadImages                                          bool
}

// missingField names the first required field the request
// leaves out or sets to null, or "" when every field is present.
func (req *updateGeneralSettingsRequest) missingField() string {
	stringFields := []struct {
		name  string
		value *string
	}{
		{"tmdb_key", req.TmdbKey},
		{"spotify_client_id", req.SpotifyClientID},
		{"spotify_client_secret", req.SpotifyClientSecret},
		{"musicbrainz_url", req.MusicBrainzURL},
		{"theaudiodb_key", req.TheAudioDBKey},
		{"fanarttv_key", req.FanartTVKey},
		{"static_dir", req.StaticDir},
		{"transcode_dir", req.TranscodeDir},
	}
	for _, field := range stringFields {
		if field.value == nil {
			return field.name
		}
	}
	if req.EnableAppleLookups == nil {
		return "enable_apple_lookups"
	}
	if req.EnableMusicBrainz == nil {
		return "enable_musicbrainz"
	}
	if req.EnableWatcher == nil {
		return "enable_watcher"
	}
	if req.DownloadImages == nil {
		return "download_images"
	}

	return ""
}

func (req *updateGeneralSettingsRequest) values() generalSettingsValues {
	return generalSettingsValues{
		tmdbKey:             strings.TrimSpace(*req.TmdbKey),
		spotifyClientID:     strings.TrimSpace(*req.SpotifyClientID),
		spotifyClientSecret: strings.TrimSpace(*req.SpotifyClientSecret),
		musicBrainzURL:      strings.TrimSpace(*req.MusicBrainzURL),
		audioDBKey:          strings.TrimSpace(*req.TheAudioDBKey),
		fanartKey:           strings.TrimSpace(*req.FanartTVKey),
		staticDir:           strings.TrimSpace(*req.StaticDir),
		transcodeDir:        strings.TrimSpace(*req.TranscodeDir),
		enableAppleLookups:  *req.EnableAppleLookups,
		enableMusicBrainz:   *req.EnableMusicBrainz,
		enableWatcher:       *req.EnableWatcher,
		downloadImages:      *req.DownloadImages,
	}
}

// librarySettings is both the library settings response and the update request.
type librarySettings struct {
	MoviesDir *string `json:"movies_dir"`
	ShowsDir  *string `json:"shows_dir"`
	MusicDir  *string `json:"music_dir"`
}

func mapGeneralSettingsResponse(settings database.Setting) generalSettingsResponse {
	return generalSettingsResponse{
		TmdbKey:             helpers.StringPtrFromNull(settings.TmdbKey),
		SpotifyClientID:     helpers.StringPtrFromNull(settings.SpotifyClientID),
		SpotifyClientSecret: helpers.StringPtrFromNull(settings.SpotifyClientSecret),
		EnableAppleLookups:  settings.EnableAppleLookups,
		EnableMusicBrainz:   settings.EnableMusicbrainz,
		MusicBrainzURL:      settings.MusicbrainzUrl,
		TheAudioDBKey:       helpers.StringPtrFromNull(settings.TheaudiodbKey),
		FanartTVKey:         helpers.StringPtrFromNull(settings.FanarttvKey),
		EnableWatcher:       settings.EnableWatcher,
		DownloadImages:      settings.DownloadImages,
		StaticDir:           settings.StaticDir,
		TranscodeDir:        settings.TranscodeDir,
	}
}

func mapLibrarySettingsResponse(settings database.Setting) librarySettings {
	return librarySettings{
		MoviesDir: helpers.StringPtrFromNull(settings.MoviesDir),
		ShowsDir:  helpers.StringPtrFromNull(settings.ShowsDir),
		MusicDir:  helpers.StringPtrFromNull(settings.MusicDir),
	}
}

// CurrentSettings returns the in-memory settings copy that every write path
// refreshes. The returned pointer is only ever replaced, never mutated in
// place, so callers may read it without holding the lock -- but they must take
// it from here rather than from the field, or the read races the replacement.
func (app *Application) CurrentSettings() *database.Setting {
	app.settingsMu.RLock()
	defer app.settingsMu.RUnlock()

	return app.settings
}

// SetSettings replaces the in-memory settings copy.
func (app *Application) SetSettings(settings *database.Setting) {
	app.settingsMu.Lock()
	defer app.settingsMu.Unlock()

	app.settings = settings
}

// withSettingsWrite runs read-modify-writes against the settings row one at a
// time, so two concurrent admin updates cannot both read the same row and then
// each write back the other's omitted fields. fn receives the current row and
// returns the updated one; the cache is refreshed on success. Readers keep the
// current copy until then: fn writes the database, whose one connection can
// be busy with a scanner batch, and holding settingsMu meanwhile stalled every
// CurrentSettings caller, every poster and HLS start among them.
//
// Anything that touches the filesystem or the network must be validated before
// calling this -- other writers wait for the whole callback.
func (app *Application) withSettingsWrite(fn func(current database.Setting) (database.Setting, error)) (database.Setting, error) {
	app.settingsWriteMu.Lock()
	defer app.settingsWriteMu.Unlock()

	updated, err := fn(*app.CurrentSettings())
	if err != nil {
		return database.Setting{}, err
	}

	app.SetSettings(&updated)

	return updated, nil
}

func (app *Application) GetSettings(w http.ResponseWriter, _ *http.Request) {
	settings := *app.CurrentSettings()

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: mapLibrarySettingsResponse(settings)})
}

func (app *Application) GetGeneralSettings(w http.ResponseWriter, _ *http.Request) {
	settings := *app.CurrentSettings()

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{"settings": mapGeneralSettingsResponse(settings)},
	})
}

func (app *Application) UpdateGeneralSettings(w http.ResponseWriter, r *http.Request) {
	var req updateGeneralSettingsRequest
	err := helpers.ReadJSON(w, r, &req)
	if err != nil {
		helpers.ErrorJSON(w, errors.New(invalidRequestBodyMessage), http.StatusBadRequest)
		return
	}

	missing := req.missingField()
	if missing != "" {
		helpers.ErrorJSON(w, errors.New(missing+" is required"), http.StatusBadRequest)
		return
	}

	values := req.values()

	if values.staticDir == "" {
		helpers.ErrorJSON(w, errors.New("static directory is required"), http.StatusBadRequest)
		return
	}

	if values.transcodeDir == "" {
		helpers.ErrorJSON(w, errors.New("transcode directory is required"), http.StatusBadRequest)
		return
	}

	musicBrainzURL, err := musicbrainz.NormalizeBaseURL(values.musicBrainzURL)
	if err != nil {
		helpers.ErrorJSON(w, errors.New("MusicBrainz URL must be an http or https address"), http.StatusBadRequest)
		return
	}

	_, err = helpers.GetOrCreateDir(values.staticDir)
	if err != nil {
		app.Logger.Error("failed to validate static directory", "error", err, "path", values.staticDir)
		helpers.ErrorJSON(w, errors.New("static directory is not accessible"), http.StatusBadRequest)
		return
	}

	_, err = helpers.GetOrCreateDir(values.transcodeDir)
	if err != nil {
		app.Logger.Error("failed to validate transcode directory", "error", err, "path", values.transcodeDir)
		helpers.ErrorJSON(w, errors.New("transcode directory is not accessible"), http.StatusBadRequest)
		return
	}

	// The directory validation above touches the filesystem, so it stays
	// outside the lock; only the read-compare-write runs under it.
	var restartRequired bool
	var previous database.Setting
	updatedSettings, err := app.withSettingsWrite(func(current database.Setting) (database.Setting, error) {
		previous = current
		// The new keys and the forgetting of the old keys' outcomes commit
		// together: a key saved with its old outcomes left would never look
		// them up again, as saving it once more changes nothing.
		tx, err := app.DB.BeginTx(r.Context(), nil)
		if err != nil {
			return database.Setting{}, err
		}
		defer tx.Rollback()
		qtx := app.Queries.WithTx(tx)
		updated, err := qtx.UpdateGeneralSettings(r.Context(), database.UpdateGeneralSettingsParams{
			TmdbKey:             helpers.NullString(values.tmdbKey),
			SpotifyClientID:     helpers.NullString(values.spotifyClientID),
			SpotifyClientSecret: helpers.NullString(values.spotifyClientSecret),
			EnableAppleLookups:  values.enableAppleLookups,
			EnableMusicbrainz:   values.enableMusicBrainz,
			MusicbrainzUrl:      musicBrainzURL,
			TheaudiodbKey:       helpers.NullString(values.audioDBKey),
			FanarttvKey:         helpers.NullString(values.fanartKey),
			EnableWatcher:       values.enableWatcher,
			DownloadImages:      values.downloadImages,
			StaticDir:           values.staticDir,
			TranscodeDir:        values.transcodeDir,
		})
		if err != nil {
			return database.Setting{}, err
		}
		// Outcomes recorded under another key, failures and misses alike, are
		// looked up again with the new one.
		for provider, changed := range map[string]bool{
			"theaudiodb": current.TheaudiodbKey != updated.TheaudiodbKey,
			"fanarttv":   current.FanarttvKey != updated.FanarttvKey,
		} {
			if !changed {
				continue
			}
			err = qtx.DeleteMusicProviderOutcomes(r.Context(), provider)
			if err != nil {
				return database.Setting{}, err
			}
		}
		err = tx.Commit()
		if err != nil {
			return database.Setting{}, err
		}

		restartRequired = generalSettingsRestartRequired(&current, updated)

		return updated, nil
	})
	if err != nil {
		app.serverError(w, err, "failed to update general settings", "failed to update settings")
		return
	}
	app.syncWatcher()
	previousTranscodeRoot := app.transcodeRootOf(&previous)
	transcodeRootMoved := previousTranscodeRoot != app.transcodeRootOf(&updatedSettings)
	if transcodeRootMoved {
		app.removeSubtitleTrackCacheRoot(previousTranscodeRoot)
	}
	// Copies stop being served when downloads go off, and the URLs of the
	// old directory's copies stop resolving when it moves.
	dropsCopies := previous.DownloadImages &&
		(!updatedSettings.DownloadImages || previous.StaticDir != updatedSettings.StaticDir)
	if dropsCopies {
		app.revertArtwork(r.Context())
	}
	artworkChanged := previous.DownloadImages != updatedSettings.DownloadImages || previous.StaticDir != updatedSettings.StaticDir
	if artworkChanged {
		app.syncArtwork()
	}
	// Albums' own art is copied into the static directory whatever the
	// download setting, so a new one needs the copies made again. A change to
	// anything the lookup stages read stops the stage running, which asks for
	// no pass of its own: while a stage is still on, lookups turned on, moved
	// to another MusicBrainz service or given other keys or Spotify
	// credentials look up what they have not, and the stages take up what the
	// stopped one left.
	lookupSettingsChanged := previous.EnableMusicbrainz != updatedSettings.EnableMusicbrainz ||
		previous.MusicbrainzUrl != updatedSettings.MusicbrainzUrl ||
		previous.TheaudiodbKey != updatedSettings.TheaudiodbKey || previous.FanarttvKey != updatedSettings.FanarttvKey ||
		previous.SpotifyClientID != updatedSettings.SpotifyClientID || previous.SpotifyClientSecret != updatedSettings.SpotifyClientSecret
	spotifyOn := updatedSettings.SpotifyClientID.String != "" && updatedSettings.SpotifyClientSecret.String != ""
	lookupsChanged := lookupSettingsChanged && (updatedSettings.EnableMusicbrainz || spotifyOn)
	if previous.StaticDir != updatedSettings.StaticDir || lookupsChanged {
		app.MusicScanner.RequestLookups()
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Message: "Settings updated",
		Data: map[string]any{
			"settings":         mapGeneralSettingsResponse(updatedSettings),
			"restart_required": restartRequired,
		},
	})
}

// syncWatcher applies the stored watcher setting and library roots, outside
// the settings lock. It reads the stored settings rather than the caller's
// copy, so concurrent writes settle on the last one. Turning the watcher off
// returns once it has released its watches.
func (app *Application) syncWatcher() {
	if app.Watcher == nil {
		return
	}
	app.Watcher.Sync(app.CurrentSettings().EnableWatcher)
}

// generalSettingsRestartRequired reports whether a change only takes effect
// after a restart: the TMDB client is built once at startup. The static and
// transcode directories are read live, Apple lookups are read at each music
// scan start, MusicBrainz, TheAudioDB, fanart.tv and Spotify lookups at each
// background pass, the Spotify request pickers at each search, the watcher
// starts and stops with its flag, and a change to the image-download flag or
// the static directory starts an artwork pass.
func generalSettingsRestartRequired(previous *database.Setting, next database.Setting) bool {
	return previous.TmdbKey != next.TmdbKey
}

func (app *Application) UpdateLibrarySettings(w http.ResponseWriter, r *http.Request) {
	// A null body decodes without error and would clear every library, so the
	// pointer tells it apart from an object.
	var req *librarySettings
	err := helpers.ReadJSON(w, r, &req)
	if err != nil || req == nil {
		helpers.ErrorJSON(w, errors.New(invalidRequestBodyMessage), http.StatusBadRequest)
		return
	}

	moviesDir, err := validatedOptionalMediaDir(req.MoviesDir)
	if err != nil {
		app.Logger.Error("failed to validate movies directory", "error", err)
		helpers.ErrorJSON(w, errors.New("movies directory is not accessible"), http.StatusBadRequest)
		return
	}

	showsDir, err := validatedOptionalMediaDir(req.ShowsDir)
	if err != nil {
		app.Logger.Error("failed to validate shows directory", "error", err)
		helpers.ErrorJSON(w, errors.New("shows directory is not accessible"), http.StatusBadRequest)
		return
	}

	musicDir, err := validatedOptionalMediaDir(req.MusicDir)
	if err != nil {
		app.Logger.Error("failed to validate music directory", "error", err)
		helpers.ErrorJSON(w, errors.New("music directory is not accessible"), http.StatusBadRequest)
		return
	}

	// The directory validation above touches the filesystem, so it stays
	// outside the lock; only the write and the cache refresh run under it.
	updatedSettings, err := app.withSettingsWrite(func(database.Setting) (database.Setting, error) {
		return app.Queries.UpdateLibrarySettings(r.Context(), database.UpdateLibrarySettingsParams{
			MoviesDir: moviesDir,
			ShowsDir:  showsDir,
			MusicDir:  musicDir,
		})
	})
	if err != nil {
		app.serverError(w, err, "failed to update library settings", "failed to update library settings")
		return
	}
	app.syncWatcher()
	// The artwork syncer keeps clear of the library roots, which may now
	// cover a folder it manages, or no longer cover one it skipped.
	app.syncArtwork()

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Message: "Library settings updated",
		Data:    map[string]any{"settings": mapLibrarySettingsResponse(updatedSettings)},
	})
}

func validatedOptionalMediaDir(value *string) (sql.NullString, error) {
	if value == nil {
		return sql.NullString{}, nil
	}

	dir := strings.TrimSpace(*value)
	if dir == "" {
		return sql.NullString{}, nil
	}

	// The same check startup runs, which also opens the directory: a path
	// saved here that startup would reject is blanked at the next restart.
	err := helpers.ValidateDir(dir)
	if err != nil {
		return sql.NullString{}, err
	}

	return helpers.NullString(dir), nil
}

// scanLibrary carries the wording the scan endpoints and startup logs use for
// one library.
type scanLibrary struct {
	name      string // "movie"
	directory string // "movies"
	title     string // "Movie"
}

var (
	movieLibrary = scanLibrary{name: "movie", directory: "movies", title: "Movie"}
	showLibrary  = scanLibrary{name: "show", directory: "shows", title: "Show"}
	musicLibrary = scanLibrary{name: "music", directory: "music", title: "Music"}
)

func (app *Application) TriggerMusicScan(w http.ResponseWriter, r *http.Request) {
	app.triggerScan(w, musicLibrary, app.MusicScanner.Start())
}

func (app *Application) TriggerMovieScan(w http.ResponseWriter, r *http.Request) {
	app.triggerScan(w, movieLibrary, app.MovieScanner.Start())
}

func (app *Application) TriggerShowScan(w http.ResponseWriter, r *http.Request) {
	app.triggerScan(w, showLibrary, app.ShowScanner.Start())
}

func (app *Application) triggerScan(w http.ResponseWriter, library scanLibrary, result scanner.StartResult) {
	switch result.Status {
	case scanner.StartNotConfigured:
		helpers.ErrorJSON(w, fmt.Errorf("%s directory is not configured", library.directory))
		return
	case scanner.StartAlreadyRunning:
		helpers.ErrorJSON(w, fmt.Errorf("%s library scan is already in progress", library.name), http.StatusConflict)
		return
	case scanner.StartQueued:
		// The library watcher is applying changes; the scan follows it.
		app.Logger.Info(library.name+" library scan queued via API", "path", result.Directory)
		helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Message: library.title + " library scan queued"})
		return
	}

	app.Logger.Info(library.name+" library scan triggered via API", "path", result.Directory)

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Message: library.title + " library scan started"})
}

// GetScanStatus reports every library scanner in one response, so the admin
// client polls one route for all three. Each Status copies its scanner's
// report under that scanner's lock, one after another: the three are not one
// snapshot, which a progress poll does not need.
func (app *Application) GetScanStatus(w http.ResponseWriter, r *http.Request) {
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{
		"movies": app.MovieScanner.Status(),
		"shows":  app.ShowScanner.Status(),
		"music":  app.MusicScanner.Status(),
	}})
}
