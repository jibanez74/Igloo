package main

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

type librarySettings struct {
	MoviesDir *string `json:"movies_dir"`
	ShowsDir  *string `json:"shows_dir"`
	MusicDir  *string `json:"music_dir"`
}

func mapLibrarySettingsResponse(settings database.Setting) librarySettings {
	return librarySettings{
		MoviesDir: helpers.StringPtrFromNull(settings.MoviesDir),
		ShowsDir:  helpers.StringPtrFromNull(settings.ShowsDir),
		MusicDir:  helpers.StringPtrFromNull(settings.MusicDir),
	}
}

func (app *Application) GetSettings(w http.ResponseWriter, _ *http.Request) {
	settings := *app.CurrentSettings()

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: mapLibrarySettingsResponse(settings)})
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
