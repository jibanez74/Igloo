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

// Every field is a pointer so a missing or null field is a 400, not a silent
// blank that would erase the stored value.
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

type generalSettingsValues struct {
	tmdbKey, spotifyClientID, spotifyClientSecret, musicBrainzURL, audioDBKey, fanartKey, staticDir, transcodeDir string
	enableAppleLookups, enableMusicBrainz, enableWatcher, downloadImages                                          bool
}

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

// Read through here, not the field: the pointer is only replaced, never
// mutated, so a direct read races the replacement.
func (app *Application) CurrentSettings() *database.Setting {
	app.settingsMu.RLock()
	defer app.settingsMu.RUnlock()

	return app.settings
}

func (app *Application) SetSettings(settings *database.Setting) {
	app.settingsMu.Lock()
	defer app.settingsMu.Unlock()

	app.settings = settings
}

// Serializes read-modify-writes so concurrent admin updates cannot overwrite
// each other's omitted fields. Readers keep the old copy until fn succeeds: fn
// writes the database, whose one connection can be busy with a scanner batch.
// Validate anything touching the filesystem or network before calling; other
// writers wait for fn.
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
	ok := readRequestJSON(w, r, &req)
	if !ok {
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

	// Directory validation touches the filesystem, so it stays outside the lock.
	var restartRequired bool
	var previous database.Setting
	updatedSettings, err := app.withSettingsWrite(func(current database.Setting) (database.Setting, error) {
		previous = current
		// Saved with its old outcomes left, a key would never look them up again.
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
		// Outcomes recorded under another key are looked up again with the new one.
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
	// Copies stop being served when downloads go off or the directory moves.
	dropsCopies := previous.DownloadImages &&
		(!updatedSettings.DownloadImages || previous.StaticDir != updatedSettings.StaticDir)
	if dropsCopies {
		app.revertArtwork(r.Context())
	}
	artworkChanged := previous.DownloadImages != updatedSettings.DownloadImages || previous.StaticDir != updatedSettings.StaticDir
	if artworkChanged {
		app.syncArtwork()
	}
	// Albums' own art is copied whatever the download setting, so a new one needs
	// the copies made again. Lookup-stage changes ask for no pass of their own:
	// a running stage picks them up and the stages take up what it left.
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

// Reads the stored settings, not the caller's copy, so concurrent writes settle
// on the last one. Turning the watcher off waits for it to release its watches.
func (app *Application) syncWatcher() {
	if app.Watcher == nil {
		return
	}
	app.Watcher.Sync(app.CurrentSettings().EnableWatcher)
}

// Only the TMDB client is built once at startup; every other setting is read
// live or starts its own pass.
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

	// Same check startup runs: a path startup would reject is blanked at restart.
	err := helpers.ValidateDir(dir)
	if err != nil {
		return sql.NullString{}, err
	}

	return helpers.NullString(dir), nil
}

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

// Each Status copies under its scanner's lock; the three are not one snapshot.
func (app *Application) GetScanStatus(w http.ResponseWriter, r *http.Request) {
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{
		"movies": app.MovieScanner.Status(),
		"shows":  app.ShowScanner.Status(),
		"music":  app.MusicScanner.Status(),
	}})
}
