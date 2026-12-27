package main

import (
	"context"
	"errors"
	"time"
)

const (
	deviceExpirySweepInterval = 24 * time.Hour
	deviceExpirySweepTimeout  = 30 * time.Second
)

func (app *Application) sweepStaleDevices(ctx context.Context) {
	deleted, err := app.Queries.DeleteDevicesUnusedSince(ctx, deviceInactivityCutoff(time.Now()))
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		app.Logger.Error("failed to sweep stale devices", "error", err)
		return
	}

	if deleted > 0 {
		app.Logger.Info("revoked stale devices", "count", deleted)
	}
}

// The first sweep need not come before the first request: a device unused for
// too long is refused when it signs in too.
func (app *Application) runDeviceExpirySweeper(ctx context.Context) {
	ticker := time.NewTicker(deviceExpirySweepInterval)
	defer ticker.Stop()

	for {
		sweepCtx, cancelSweep := context.WithTimeout(ctx, deviceExpirySweepTimeout)
		app.sweepStaleDevices(sweepCtx)
		cancelSweep()

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
