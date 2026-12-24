package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"igloo/cmd/internal/scanner"
)

func main() {
	log.Println("igloo server starting up...")

	loadedEnvFile, err := LoadRuntimeEnvFile()
	if err != nil {
		log.Printf("warning: %v", err)
	}

	if loadedEnvFile {
		log.Printf("loaded environment file %s", envFile)
	}

	app, err := InitApp()
	if err != nil {
		log.Fatal(err)
	}

	startLibraryWork(app)

	app.Server = &http.Server{
		Addr:    fmt.Sprintf(":%d", app.Config.Port),
		Handler: app.Router,
		// No WriteTimeout: it would cut off long direct-play and HLS responses.
		// No ReadTimeout: its read deadline survives the WebSocket hijack and
		// would kill idle watch rooms. Request bodies are bounded by
		// helpers.ReadJSON.
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	deviceExpiryCtx, cancelDeviceExpiry := context.WithCancel(context.Background())
	app.DeviceExpiryCancel = cancelDeviceExpiry
	app.Wait.Go(func() {
		app.runDeviceExpirySweeper(deviceExpiryCtx)
	})

	// ScanContext: every way out of the process cancels it before app.Wait.Wait.
	app.Wait.Go(func() {
		app.runSubtitleTrackCacheSweeper(app.ScanContext)
	})
	app.Wait.Go(func() {
		app.recheckFFmpeg(app.ScanContext)
	})

	startupSweepCtx, cancelStartupSweep := context.WithTimeout(deviceExpiryCtx, deviceExpirySweepTimeout)
	app.sweepStaleDevices(startupSweepCtx)
	cancelStartupSweep()

	log.Printf("server listening on port %d", app.Config.Port)

	err = app.serveUntilShutdown()
	if err != nil {
		// InitApp already extracted the binaries and opened the database and
		// logger, so a serve failure (e.g. port in use) must run cleanup, not
		// exit bare.
		app.Logger.Error("server failed to start", "error", err)
		app.DeviceExpiryCancel()
		app.ScanCancel()
		app.Wait.Wait()
		app.cleanupStartupResources()
		os.Exit(1)
	}
}

// With the watcher on, each library is walked once as soon as its watches are
// in place so no change during that walk is missed. A startup scan is a
// catch-up: a disk that has not mounted yet must not read as deleted files.
func startLibraryWork(app *Application) {
	app.syncArtwork()
	enabled := app.CurrentSettings().EnableWatcher
	if enabled {
		app.Watcher.Sync(true)
		return
	}
	app.Logger.Info("library watcher is off; libraries change only through scans")
	startLibraryScansAtStartup(app)
}

func startLibraryScansAtStartup(app *Application) {
	catchUp := scanner.Changes{CatchUp: true}
	app.startScanAtStartup(movieLibrary, app.MovieScanner.StartChanges(catchUp))
	app.startScanAtStartup(showLibrary, app.ShowScanner.StartChanges(catchUp))
	app.startScanAtStartup(musicLibrary, app.MusicScanner.StartChanges(catchUp))
}

func (app *Application) startScanAtStartup(library scanLibrary, result scanner.StartResult) {
	switch result.Status {
	case scanner.StartNotConfigured:
		app.Logger.Info("skipping " + library.name + " library scan: " + library.directory + " directory is not configured")
	case scanner.StartAlreadyRunning:
		app.Logger.Warn(library.name + " library scan is already in progress")
	}
}
