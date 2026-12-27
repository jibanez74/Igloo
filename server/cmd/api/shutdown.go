package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/ffprobe"
)

const (
	// Bounds in-flight requests after HLS is stopped; API requests take
	// milliseconds. Above ReadHeaderTimeout, which closes a connection that a
	// browser opened ahead of use and never sent a request on.
	shutdownGracePeriod = 6 * time.Second
	// Bounds background work once its context has ended. Only work stuck in the
	// kernel, on a share that does not answer, takes longer.
	shutdownWorkLimit = 5 * time.Second
	// Bounds the final planner statistics, which the next start refreshes too.
	shutdownStatsLimit = 2 * time.Second
)

// serveUntilShutdown serves until a signal arrives or the server fails, and
// returns only once everything is cleaned up. The error is the server's own.
func (app *Application) serveUntilShutdown() error {
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	app.startBackgroundWork()

	served := make(chan error, 1)
	go func() { served <- app.Server.ListenAndServe() }()

	var err error
	select {
	case <-quit:
		// A second signal ends the process at once.
		signal.Stop(quit)
		app.Logger.Info("shutting down server...")
	case err = <-served:
		app.Logger.Error("server failed to start", "error", err)
		signal.Stop(quit)
	}
	app.shutdown()
	return err
}

func (app *Application) shutdown() {
	// Nothing new starts from here on, and everything stops at the same time.
	// Requests that wait on background work are answered as it ends.
	app.ScanCancel()
	app.WatchRoomHub.Shutdown()
	stopped, hlsRemoved := app.HLS.shutdown()
	if stopped > 0 {
		app.Logger.Info("stopped HLS sessions", "count", stopped)
	}
	app.stopHTTPServer()

	// The database closes only after the last work that uses it. Stuck work can
	// hold its one connection for ever; SQLite recovers on the next start.
	limit, cancel := context.WithTimeout(context.Background(), shutdownWorkLimit)
	defer cancel()
	workDone := make(chan struct{})
	go func() {
		defer close(workDone)
		app.Wait.Wait()
	}()
	select {
	case <-workDone:
		app.closeDatabase()
	case <-limit.Done():
		app.Logger.Warn("background work did not stop in time; exiting without closing the database", "limit", shutdownWorkLimit)
	}

	select {
	case <-hlsRemoved:
	case <-limit.Done():
		// The limit may have run out on something else above.
		select {
		case <-hlsRemoved:
		default:
			app.Logger.Warn("HLS output was not removed in time; the next start removes it", "limit", shutdownWorkLimit)
		}
	}

	app.cleanupMediaBinaries()
	app.closeLogger()
}

func (app *Application) stopHTTPServer() {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownGracePeriod)
	defer cancel()

	err := app.Server.Shutdown(ctx)
	if err == nil {
		return
	}
	// What outlives the grace period is a stream that ends only when its client
	// stops reading, which process exit would cut anyway.
	app.Logger.Warn("closing connections still open after the shutdown grace period", "error", err)
	err = app.Server.Close()
	if err != nil {
		app.Logger.Error("failed to close server connections", "error", err)
	}
}

func (app *Application) cleanupMediaBinaries() {
	err := ffprobe.Cleanup()
	if err != nil {
		app.Logger.Error("failed to cleanup ffprobe", "error", err)
	}

	err = ffmpeg.Cleanup()
	if err != nil {
		app.Logger.Error("failed to cleanup ffmpeg", "error", err)
	}
}

func (app *Application) closeDatabase() {
	if app.DB == nil {
		return
	}

	// Best effort: a failure must not block shutdown.
	ctx, cancel := context.WithTimeout(context.Background(), shutdownStatsLimit)
	defer cancel()
	err := app.RefreshQueryPlannerStats(ctx)
	if err != nil {
		app.Logger.Warn("failed to refresh query planner statistics", "error", err)
	}

	if app.Queries != nil {
		err = app.Queries.Close()
		if err != nil {
			app.Logger.Error("failed to close prepared statements", "error", err)
		}
	}
	err = app.SearchStatements.close()
	if err != nil {
		app.Logger.Error("failed to close search statements", "error", err)
	}

	err = app.DB.Close()
	if err != nil {
		app.Logger.Error("failed to close database", "error", err)
	}
}

func (app *Application) closeLogger() {
	// Close the logger last so prior cleanup failures can still be logged.
	if app.LoggerCloser != nil {
		err := app.LoggerCloser()
		if err != nil {
			log.Printf("failed to close logger: %v", err)
		}
	}
}
