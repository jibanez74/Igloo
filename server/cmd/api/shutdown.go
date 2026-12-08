package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/ffprobe"
)

// Returns only once ListenForShutdown has finished cleaning up: ListenAndServe
// returns as soon as Shutdown closes the listener, before any cleanup runs.
func (app *Application) serveUntilShutdown() error {
	// Subscribe before the listener binds so an early signal cannot take the default
	// action and end the process mid-startup.
	quit := subscribeShutdownSignals()
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		app.ListenForShutdown(quit)
	}()

	err := app.Server.ListenAndServe()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	<-shutdownDone
	return nil
}

func subscribeShutdownSignals() chan os.Signal {
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	return quit
}

func (app *Application) ListenForShutdown(quit chan os.Signal) {
	<-quit

	signal.Stop(quit)

	app.Logger.Info("shutting down server...")

	// Before the HTTP server: see stopHLSSessions.
	app.stopHLSSessions()

	ctx, cancel := context.WithTimeout(context.Background(), shutdownGracePeriod)
	defer cancel()

	err := app.Server.Shutdown(ctx)
	if err != nil {
		// What outlives the grace period is a stream that ends only when its client
		// stops reading, which process exit would cut anyway.
		app.Logger.Warn("closing connections still open after the shutdown grace period", "error", err)
		closeErr := app.Server.Close()
		if closeErr != nil {
			app.Logger.Error("failed to close server connections", "error", closeErr)
		}
	}

	app.Logger.Info("running clean up tasks...")

	app.WatchRoomHub.Shutdown()
	app.DeviceExpiryCancel()
	app.ScanCancel()

	// Before the database and logger close: background tasks still use them.
	app.Wait.Wait()

	app.SubtitleVTTCache.Flush()
	app.RoomHLSTombstone.Flush()
	app.clearMediaClientCaches()
	app.cleanupMediaBinaries()
	app.closeDatabase()
	app.closeLogger()
}

// Bounds in-flight requests after HLS is stopped; API requests take milliseconds.
const shutdownGracePeriod = 10 * time.Second

// Must run before the FFmpeg binary is cleaned up and before the HTTP graceful
// shutdown: segment and manifest requests long-poll (up to 2 min / 45 s) and only
// a stopped session answers them. The cache is emptied under both publisher
// locks, so a creation racing shutdown is either in this snapshot or refused.
func (app *Application) stopHLSSessions() {
	app.beginHLSShutdown()

	app.PersonalHLSMu.Lock()
	app.RoomHLSMu.Lock()
	// Items skips expired entries and Flush skips OnEvicted, so expired ones are
	// torn down through the eviction path first.
	app.HLSSessionCache.DeleteExpired()
	var sessions []*HLSSession
	for _, item := range app.HLSSessionCache.Items() {
		session, ok := item.Object.(*HLSSession)
		if ok {
			sessions = append(sessions, session)
		}
	}
	app.HLSSessionCache.Flush()
	app.RoomHLSMu.Unlock()
	app.PersonalHLSMu.Unlock()

	var stops sync.WaitGroup
	for _, session := range sessions {
		stops.Go(func() {
			cleanupHLSSession(session)
		})
	}
	stops.Wait()

	if len(sessions) > 0 {
		app.Logger.Info("cleaned up HLS sessions", "count", len(sessions))
	}
}

func (app *Application) clearMediaClientCaches() {
	if app.Tmdb != nil {
		app.Tmdb.ClearCache()
	}
	app.PrerollTheaters.Reset()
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

func (app *Application) cleanupStartupResources() {
	if app.Ffprobe != nil || app.FFmpeg != nil {
		app.cleanupMediaBinaries()
	}
	app.closeDatabase()
	app.closeLogger()
}

func (app *Application) closeDatabase() {
	if app.DB == nil {
		return
	}

	// Best effort: a failure must not block shutdown.
	err := app.RefreshQueryPlannerStats(context.Background())
	if err != nil {
		app.Logger.Error("failed to refresh query planner statistics", "error", err)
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
