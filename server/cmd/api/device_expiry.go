package main

import (
	"context"
	"time"
)

const (
	deviceExpirySweepInterval = 24 * time.Hour
	deviceExpirySweepTimeout  = 30 * time.Second
)

func (app *Application) sweepStaleDevices(ctx context.Context) {
	deleted, err := app.Queries.DeleteDevicesUnusedSince(ctx, deviceInactivityCutoff(time.Now()))
	if err != nil {
		app.Logger.Error("failed to sweep stale devices", "error", err)
		return
	}

	if deleted > 0 {
		app.Logger.Info("revoked stale devices", "count", deleted)
	}
}

func (app *Application) runDeviceExpirySweeper(ctx context.Context) {
	ticker := time.NewTicker(deviceExpirySweepInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweepCtx, cancelSweep := context.WithTimeout(ctx, deviceExpirySweepTimeout)
			app.sweepStaleDevices(sweepCtx)
			cancelSweep()
		}
	}
}
