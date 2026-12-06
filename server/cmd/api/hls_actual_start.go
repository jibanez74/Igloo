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

// The session's context bounds it; a failure leaves the start unknown and the
// client uses the requested start.
func (app *Application) measureHLSActualStart(ctx context.Context, session *HLSSession, sourcePath string, videoStreamIndex int) {
	defer close(session.actualStartReady)

	measureCtx, cancel := context.WithTimeout(ctx, hlsActualStartTimeout)
	defer cancel()

	landing, err := app.FFmpeg.SeekLanding(measureCtx, ffmpeg.SeekLandingParams{
		SourcePath:       sourcePath,
		VideoStreamIndex: videoStreamIndex,
		StartSec:         session.StartSec,
	})
	if err != nil {
		sessionEnded := ctx.Err() != nil
		if !sessionEnded {
			app.Logger.Warn("hls actual start measurement failed",
				"media", session.Media.String(),
				"requested_start_sec", session.StartSec,
				"error", err.Error(),
			)
		}
		return
	}

	// An MP4 seek can land a few frames after the start; the web player
	// discards anything later, so report the start.
	actualStart := min(landing, session.StartSec)
	session.setActualStartSec(actualStart)
	app.Logger.Debug("hls actual start measured",
		"media", session.Media.String(),
		"requested_start_sec", session.StartSec,
		"landing_sec", landing,
	)
}
