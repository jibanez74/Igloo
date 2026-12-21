package main

import (
	"context"
	"time"

	"igloo/cmd/internal/ffmpeg"
)

const hlsActualStartTimeout = 15 * time.Second

// Normally no wait: a copy-video manifest has already waited a whole segment. A
// variable so tests can shorten it.
var hlsActualStartWait = 5 * time.Second

// A failure leaves the landing unknown and the client uses the requested start.
func (app *Application) hlsSeekLanding(ctx context.Context, timeout time.Duration, media mediaRef, sourcePath string, videoStreamIndex int, startSec float64) (float64, bool) {
	measureCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	landing, err := app.FFmpeg.SeekLanding(measureCtx, ffmpeg.SeekLandingParams{
		SourcePath:       sourcePath,
		VideoStreamIndex: videoStreamIndex,
		StartSec:         startSec,
	})
	if err != nil {
		callerEnded := ctx.Err() != nil
		if !callerEnded {
			app.Logger.Warn("hls actual start measurement failed",
				"media", media.String(),
				"requested_start_sec", startSec,
				"error", err.Error(),
			)
		}
		return 0, false
	}

	app.Logger.Debug("hls actual start measured",
		"media", media.String(),
		"requested_start_sec", startSec,
		"landing_sec", landing,
	)
	return landing, true
}

// An MP4 seek can land a few frames after the start; the web player discards
// anything later, so report the start.
func hlsActualStartOf(landing float64, startSec float64) float64 {
	return min(landing, startSec)
}

// Measures the landing FFmpeg's arguments need, so nothing has started yet. A
// nil landing without an error leaves the session to start unpadded. Like a
// start parked for a permit, the measurement gives up when shutdown begins.
func (app *Application) hlsSeekLandingBeforeStart(ctx context.Context, source playbackSource, videoStreamIndex int, startSec float64) (*float64, error) {
	measureCtx, cancelMeasure := context.WithCancel(ctx)
	defer cancelMeasure()
	stopOnShutdown := context.AfterFunc(app.HLS.shutdownContext(), cancelMeasure)
	defer stopOnShutdown()

	landing, measured := app.hlsSeekLanding(measureCtx, hlsActualStartWait, source.Ref, source.FilePath, videoStreamIndex, startSec)

	requestErr := context.Cause(ctx)
	if requestErr != nil {
		return nil, requestErr
	}
	shuttingDown := app.HLS.shuttingDown()
	if shuttingDown {
		return nil, errHLSShuttingDown
	}
	if !measured {
		return nil, nil
	}
	return &landing, nil
}

// The session's context bounds it.
func (app *Application) measureHLSActualStart(ctx context.Context, session *HLSSession, sourcePath string, videoStreamIndex int) {
	defer close(session.actualStartReady)

	landing, measured := app.hlsSeekLanding(ctx, hlsActualStartTimeout, session.Media, sourcePath, videoStreamIndex, session.StartSec)
	if measured {
		session.setActualStartSec(hlsActualStartOf(landing, session.StartSec))
	}
}
