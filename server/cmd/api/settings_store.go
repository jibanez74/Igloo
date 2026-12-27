package main

import "igloo/cmd/internal/database"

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

// Serializes read-modify-writes so concurrent updates cannot overwrite each
// other's omitted fields. Readers keep the old copy until fn succeeds rather than
// wait: fn writes the database, whose one connection can be busy with a scanner
// batch. Other writers do wait, so validate files and network before calling.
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
