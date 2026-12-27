package main

import (
	"fmt"
	"net/http"

	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/scanner"
)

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
