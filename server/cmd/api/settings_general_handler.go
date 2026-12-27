package main

import (
	"errors"
	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/musicbrainz"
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

func (req *updateGeneralSettingsRequest) missingField() string {
	fields := []struct {
		name    string
		missing bool
	}{
		{"tmdb_key", req.TmdbKey == nil},
		{"spotify_client_id", req.SpotifyClientID == nil},
		{"spotify_client_secret", req.SpotifyClientSecret == nil},
		{"musicbrainz_url", req.MusicBrainzURL == nil},
		{"theaudiodb_key", req.TheAudioDBKey == nil},
		{"fanarttv_key", req.FanartTVKey == nil},
		{"static_dir", req.StaticDir == nil},
		{"transcode_dir", req.TranscodeDir == nil},
		{"enable_apple_lookups", req.EnableAppleLookups == nil},
		{"enable_musicbrainz", req.EnableMusicBrainz == nil},
		{"enable_watcher", req.EnableWatcher == nil},
		{"download_images", req.DownloadImages == nil},
	}
	for _, field := range fields {
		if field.missing {
			return field.name
		}
	}
	return ""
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

	textFields := []*string{
		req.TmdbKey, req.SpotifyClientID, req.SpotifyClientSecret, req.MusicBrainzURL,
		req.TheAudioDBKey, req.FanartTVKey, req.StaticDir, req.TranscodeDir,
	}
	for _, field := range textFields {
		*field = strings.TrimSpace(*field)
	}
	staticDir, transcodeDir := *req.StaticDir, *req.TranscodeDir

	if staticDir == "" {
		helpers.ErrorJSON(w, errors.New("static directory is required"), http.StatusBadRequest)
		return
	}

	if transcodeDir == "" {
		helpers.ErrorJSON(w, errors.New("transcode directory is required"), http.StatusBadRequest)
		return
	}

	musicBrainzURL, err := musicbrainz.NormalizeBaseURL(*req.MusicBrainzURL)
	if err != nil {
		helpers.ErrorJSON(w, errors.New("MusicBrainz URL must be an http or https address"), http.StatusBadRequest)
		return
	}

	_, err = helpers.GetOrCreateDir(staticDir)
	if err != nil {
		app.Logger.Error("failed to validate static directory", "error", err, "path", staticDir)
		helpers.ErrorJSON(w, errors.New("static directory is not accessible"), http.StatusBadRequest)
		return
	}

	_, err = helpers.GetOrCreateDir(transcodeDir)
	if err != nil {
		app.Logger.Error("failed to validate transcode directory", "error", err, "path", transcodeDir)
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
			TmdbKey:             helpers.NullString(*req.TmdbKey),
			SpotifyClientID:     helpers.NullString(*req.SpotifyClientID),
			SpotifyClientSecret: helpers.NullString(*req.SpotifyClientSecret),
			EnableAppleLookups:  *req.EnableAppleLookups,
			EnableMusicbrainz:   *req.EnableMusicBrainz,
			MusicbrainzUrl:      musicBrainzURL,
			TheaudiodbKey:       helpers.NullString(*req.TheAudioDBKey),
			FanarttvKey:         helpers.NullString(*req.FanartTVKey),
			EnableWatcher:       *req.EnableWatcher,
			DownloadImages:      *req.DownloadImages,
			StaticDir:           staticDir,
			TranscodeDir:        transcodeDir,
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
	// A new static dir needs album art copied again. A lookup-setting change
	// stops the running stage, which requests no pass of its own: request one
	// while MusicBrainz or Spotify is on.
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
