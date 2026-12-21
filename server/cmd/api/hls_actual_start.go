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

// Measures, before FFmpeg starts, where an explicit profile's video and
// audio begin: its audio arguments depend on it. Nil streams without an error
// mean the measurement failed or outlasted hlsActualStartWait, and the session
// starts as it would have without one. Like a start parked for a permit, the
// measurement gives up when shutdown begins.
func (app *Application) hlsSeekLandingBeforeStart(ctx context.Context, source playbackSource, videoStreamIndex int, audioStreamIndex int, startSec float64, accurateSeek bool) (*ffmpeg.SeekLandingStreams, error) {
	measureCtx, cancelMeasure := context.WithTimeout(ctx, hlsActualStartWait)
	defer cancelMeasure()
	stopOnShutdown := context.AfterFunc(app.HLS.shutdownContext(), cancelMeasure)
	defer stopOnShutdown()

	streams, measureErr := app.FFmpeg.SeekLandingWithAudio(measureCtx, ffmpeg.SeekLandingParams{
		SourcePath:       source.FilePath,
		VideoStreamIndex: videoStreamIndex,
		StartSec:         startSec,
		AccurateSeek:     accurateSeek,
	}, audioStreamIndex)

	requestErr := context.Cause(ctx)
	if requestErr != nil {
		return nil, requestErr
	}
	shuttingDown := app.HLS.shuttingDown()
	if shuttingDown {
		return nil, errHLSShuttingDown
	}
	if measureErr != nil {
		app.Logger.Warn("hls seek landing measurement failed before start",
			"media", source.Ref.String(),
			"requested_start_sec", startSec,
			"error", measureErr.Error(),
		)
		return nil, nil
	}

	app.Logger.Debug("hls seek landing measured before start",
		"media", source.Ref.String(),
		"requested_start_sec", startSec,
		"landing_sec", streams.VideoSec,
		"audio_sec", streams.AudioSec,
		"has_audio", streams.HasAudio,
	)
	return &streams, nil
}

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
