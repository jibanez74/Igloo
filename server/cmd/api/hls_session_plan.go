package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/helpers"
)

type hlsSessionRequest struct {
	Profile      string
	AudioTrack   *int
	AudioProfile *helpers.HLSAudioProfileRequest
	VideoCodecs  helpers.HLSVideoCodecs
	// PreloadedAudio is nil when the caller did not load the audio rows. sqlc
	// returns a nil slice for zero rows, so a silent movie's preloaded slice
	// degrades to a re-fetch.
	PreloadedAudio  []database.AudioStream
	PlaybackSession string
	StartSec        int
	IsRoom          bool
}

// Planning is separate from running so a capacity retry reuses the decision
// instead of reloading streams and repaying the remux preflight.
type hlsSessionPlan struct {
	params      hlsSessionStartParams
	fingerprint string
}

// FFmpeg runs on context.Background() so it outlives the request; the session
// cache owns its lifecycle.
func (app *Application) createHLSSession(
	ctx context.Context,
	source *playbackSource,
	request hlsSessionRequest,
	acquireWait time.Duration,
) (*HLSSession, error) {
	plan, err := app.planHLSSession(ctx, source, request)
	if err != nil {
		return nil, err
	}
	return app.runHLSSessionPlan(ctx, plan, acquireWait)
}

func (app *Application) planHLSSession(
	ctx context.Context,
	source *playbackSource,
	request hlsSessionRequest,
) (*hlsSessionPlan, error) {
	media := source.Ref

	videoStreams, err := loadPlaybackVideoStreams(ctx, app.Queries, *source)
	if err != nil {
		return nil, fmt.Errorf("failed to load video streams: %w", err)
	}
	primaryVideo := primaryVideoStream(videoStreams)
	if primaryVideo == nil {
		return nil, &hlsMediaMetadataError{Media: media, Reason: "no playable video track is stored"}
	}

	audioStreams := request.PreloadedAudio
	if audioStreams == nil {
		audioStreams, err = loadPlaybackAudioStreams(ctx, app.Queries, *source)
		if err != nil {
			return nil, fmt.Errorf("failed to load audio streams: %w", err)
		}
	}

	caps := app.FFmpeg.Capabilities()
	fingerprint := remuxSafetyFingerprint(*source, primaryVideo, caps.Version)
	decision, err := decideHLSPlayback(hlsDecisionInput{
		Source:       *source,
		PrimaryVideo: primaryVideo,
		AudioStreams: audioStreams,
		Profile:      request.Profile,
		AudioTrack:   request.AudioTrack,
		AudioProfile: request.AudioProfile,
		VideoCodecs:  request.VideoCodecs,
		IsRoom:       request.IsRoom,
		Settings:     app.CurrentSettings(),
		Capabilities: caps,
		LookupRemuxVerdict: func() (remuxSafetyVerdict, bool) {
			return app.getRemuxSafetyVerdict(ctx, *source, primaryVideo.StreamIndex, fingerprint)
		},
	})
	if err != nil {
		return nil, err
	}
	app.logHLSDecision(media, decision)
	return &hlsSessionPlan{
		params: hlsSessionStartParams{
			Source:          *source,
			Decision:        decision,
			PlaybackSession: request.PlaybackSession,
			StartSec:        request.StartSec,
			IsRoom:          request.IsRoom,
		},
		fingerprint: fingerprint,
	}, nil
}

func (app *Application) logHLSDecision(media mediaRef, decision hlsDecision) {
	requestedProfile := decision.RequestedProfile
	remuxRequested := requestedProfile == helpers.HLS_PROFILE_REMUX
	if !remuxRequested {
		capped := decision.EffectiveProfile != requestedProfile
		if capped {
			app.Logger.Warn("hls transcode profile capped by the effective device",
				"media", media.String(),
				"requested_profile", requestedProfile,
				"effective_profile", decision.EffectiveProfile,
				"max_transcode_height", decision.MaxTranscodeHeight,
			)
		}
		return
	}

	constrained := decision.FallbackProfile != decision.BestFitProfile
	if constrained {
		app.Logger.Info("hls fallback profile constrained",
			"media", media.String(),
			"best_fit_profile", decision.BestFitProfile,
			"fallback_profile", decision.FallbackProfile,
			"max_transcode_height", decision.MaxTranscodeHeight,
			"server_upload_cap_mbps", decision.UploadCapMbps,
		)
	}

	fallbackReason := ""
	switch {
	case decision.RemuxStaticRefusal != "":
		fallbackReason = decision.RemuxStaticRefusal
	case decision.RemuxVerdict == nil:
		return
	case decision.RemuxVerdict.Safe:
		app.Logger.Info("remux safety verdict hit",
			"media", media.String(),
			"requested_profile", requestedProfile,
			"effective_profile", requestedProfile,
			"validation_result", "safe",
		)
		return
	default:
		fallbackReason = decision.RemuxVerdict.Reason
		if fallbackReason == "" {
			fallbackReason = "cached unsafe remux"
		}
	}
	app.Logger.Warn("remux safety fallback engaged",
		"media", media.String(),
		"requested_profile", requestedProfile,
		"effective_profile", decision.EffectiveProfile,
		"validation_result", "unsafe",
		"fallback_reason", fallbackReason,
	)
}

// A preflight that rules remux out rewrites the plan to its fallback first, so
// a capacity refusal leaves a plan the caller can rerun without another
// preflight.
func (app *Application) runHLSSessionPlan(ctx context.Context, plan *hlsSessionPlan, acquireWait time.Duration) (*HLSSession, error) {
	plan.params.AcquireWait = acquireWait
	// A room's shared preflight outlives any one member's request.
	preflightCtx := ctx
	if plan.params.IsRoom {
		preflightCtx = context.WithoutCancel(ctx)
	}
	waitCtx, cancelWait := context.WithCancel(preflightCtx)
	defer cancelWait()
	stopOnShutdown := context.AfterFunc(app.HLS.shutdownContext(), cancelWait)
	defer stopOnShutdown()

	for {
		if app.HLS.shuttingDown() {
			return nil, errHLSShuttingDown
		}
		requestErr := context.Cause(preflightCtx)
		if requestErr != nil {
			return nil, requestErr
		}
		session, err := app.startHLSSession(preflightCtx, &plan.params)
		if err != nil {
			return nil, err
		}
		decision := plan.params.Decision
		if !decision.NeedsRemuxPreflight && decision.ResolvedAudioProfile == nil {
			return session, nil
		}

		deadline := time.Now().Add(hlsRemuxPrevalidateTimeout)
		retryWithPad := false
		if decision.ResolvedAudioProfile != nil {
			err = waitForDolbyInit(waitCtx, session, decision.ResolvedAudioProfile.Codec, deadline)
			if err != nil {
				// Only a failed, unpadded copy can benefit. A VFR closing
				// keyframe can decode much earlier than the landing predicts.
				streams := plan.params.landing
				start := session.StartSec
				retryWithPad = errors.Is(err, errHLSSessionFailed) && decision.CopyVideo && start > 0 &&
					!plan.params.retryWithPad && streams != nil && !streams.ShouldPadAudio(start) &&
					streams.AudioSec > min(start, streams.VideoSec) && streams.CanPadFrom(min(start, streams.VideoSec))
				app.Logger.Warn("Dolby initialization failed", "retry_with_pad", retryWithPad, "media", session.Media.String(), "profile", session.EffectiveProfile, "error", err)
			}
		}
		if err == nil && decision.NeedsRemuxPreflight {
			err = app.preflightRemux(waitCtx, plan, session, time.Until(deadline))
		}
		if waitCtx.Err() != nil || app.HLS.shuttingDown() {
			cleanupHLSSession(session)
			if app.HLS.shuttingDown() {
				return nil, errHLSShuttingDown
			}
			return nil, context.Cause(preflightCtx)
		}
		_, exitErr := session.exitStatus()
		if errors.Is(exitErr, ffmpeg.ErrHLSAudioCompensation) {
			cleanupHLSSession(session)
			return nil, errHLSSessionFailed
		}
		if err == nil {
			return session, nil
		}
		cleanupHLSSession(session)
		if !decision.CopyVideo {
			return nil, err
		}
		if retryWithPad {
			plan.params.retryWithPad = true
			continue
		}
		// An accurate seek trims audio that a copy-video seek kept. Only
		// at zero can the fallback reuse a successful measurement.
		plan.params.audioMeasured = plan.params.StartSec == 0 && plan.params.landing != nil
		plan.params.Decision = decision.fallback()
	}
}

// Wait for FFmpeg to close init.mp4 before inspecting it. The session is
// still private, so a failed attempt can never serve a manifest or asset.
func waitForDolbyInit(ctx context.Context, session *HLSSession, codec helpers.HLSAudioCodec, deadline time.Time) error {
	poll := time.NewTicker(hlsSegmentPoll)
	defer poll.Stop()
	for {
		exited, exitErr := session.exitStatus()
		if errors.Is(exitErr, ffmpeg.ErrHLSAudioCompensation) {
			return errHLSSessionFailed
		}
		if segmentReady(session, helpers.HLS_INIT_FILENAME) {
			err := ffmpeg.ValidateDolbyInit(session.TempDir, codec)
			if err != nil {
				return fmt.Errorf("%w: invalid Dolby initialization: %v", errHLSSessionFailed, err)
			}
			return nil
		}
		if exited {
			if exitErr == nil && session.currentFinalPlaylist() == "" {
				return errHLSSessionEmpty
			}
			return errHLSSessionFailed
		}
		if !time.Now().Before(deadline) {
			return errHLSPlaylistNotReady
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-poll.C:
		}
	}
}

func (app *Application) preflightRemux(ctx context.Context, plan *hlsSessionPlan, session *HLSSession, timeout time.Duration) error {
	media := plan.params.Source.Ref
	requestedProfile := plan.params.Decision.RequestedProfile
	streamIndex := plan.params.Decision.PrimaryVideo.StreamIndex
	checked, waitErr := waitForRemuxPreflight(ctx, session, helpers.HLS_REMUX_PREVALIDATE_SEGMENTS, timeout)
	// Shutdown's AfterFunc may not have run yet.
	if app.HLS.shuttingDown() {
		return errHLSShuttingDown
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if waitErr != nil {
		// Preflight wait failures can be transient (timeout, early exit,
		// partial output), so fall back without persisting an unsafe remux
		// verdict.
		app.Logger.Warn("remux safety fallback engaged",
			"media", media.String(),
			"requested_profile", requestedProfile,
			"effective_profile", plan.params.Decision.FallbackProfile,
			"validation_result", "preflight_failed",
			"fallback_reason", waitErr.Error(),
		)
		return waitErr
	}

	validationSummary, err := ffmpeg.ValidateRemuxSafety(session.TempDir, checked)
	if app.HLS.shuttingDown() {
		return errHLSShuttingDown
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if err != nil {
		fallbackReason := err.Error()
		// An explicit-audio session still waiting on its start was not measured
		// before FFmpeg and ran unpadded. A first segment its late audio left
		// without a fragment is the missing pad's doing, which the next
		// measurement can supply, not the file's.
		unmeasuredAudio := session.actualStartReady != nil && plan.params.Decision.ResolvedAudioProfile != nil
		missingPad := unmeasuredAudio && validationSummary.CheckedSegments == 0 &&
			errors.Is(err, ffmpeg.ErrRemuxSegmentWithoutFragment)
		if !missingPad {
			app.setRemuxSafetyVerdict(plan.params.Source, streamIndex, plan.fingerprint, false, fallbackReason)
		}
		app.Logger.Warn("remux safety fallback engaged",
			"media", media.String(),
			"requested_profile", requestedProfile,
			"effective_profile", plan.params.Decision.FallbackProfile,
			"validation_result", "unsafe",
			"checked_segments", validationSummary.CheckedSegments,
			"checked_sync_samples", validationSummary.CheckedSyncSamples,
			"fallback_reason", fallbackReason,
		)
		return err
	}

	// A short sample (a clean exit before the full preflight count) clears
	// this session but is not persisted: the next play from the head of the
	// file should still earn the file-wide verdict from the full count.
	fullSample := checked == helpers.HLS_REMUX_PREVALIDATE_SEGMENTS
	validationResult := "safe_partial"
	if fullSample {
		app.setRemuxSafetyVerdict(plan.params.Source, streamIndex, plan.fingerprint, true, "validated safe remux")
		validationResult = "safe"
	}
	app.Logger.Info("remux safety validated",
		"media", media.String(),
		"requested_profile", requestedProfile,
		"effective_profile", requestedProfile,
		"validation_result", validationResult,
		"checked_segments", validationSummary.CheckedSegments,
		"checked_sync_samples", validationSummary.CheckedSyncSamples,
	)
	return nil
}
