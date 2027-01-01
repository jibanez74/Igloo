package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/helpers"
)

type hlsSessionStartParams struct {
	Source          playbackSource
	Decision        hlsDecision
	PlaybackSession string
	StartSec        int
	IsRoom          bool

	// AcquireWait rides on the params so the remux-safety fallback inherits the
	// same budget.
	AcquireWait   time.Duration
	audioMeasured bool
	landing       *ffmpeg.SeekLandingStreams
	retryWithPad  bool
}

func (app *Application) startHLSSession(ctx context.Context, params *hlsSessionStartParams) (*HLSSession, error) {
	shuttingDown := app.HLS.shuttingDown()
	if shuttingDown {
		return nil, errHLSShuttingDown
	}
	startedAt := time.Now()
	decision := params.Decision
	primaryVideo := decision.PrimaryVideo
	selectedAudio := decision.SelectedAudio
	videoCodec := strings.ToLower(primaryVideo.Codec)
	audioCodec := ""
	audioCodecProfile := ""
	audioStreamIndex := -1
	if selectedAudio != nil {
		audioCodec = strings.ToLower(selectedAudio.Codec)
		audioCodecProfile = selectedAudio.CodecProfile.String
		// ffmpeg's -map 0:N addresses the container's global stream numbering,
		// so hand it the absolute ffprobe index rather than the ordinal.
		audioStreamIndex = int(selectedAudio.StreamIndex)
	}
	effectiveAudio := decision.EffectiveAudio
	copyVideo := decision.CopyVideo

	deviceDecision := decision.Device
	pool := hlsTranscodePoolFor(copyVideo, deviceDecision.Effective)

	transcodeRoot := app.hlsTranscodeRoot()

	_, mkdirErr := helpers.GetOrCreateDir(transcodeRoot)
	if mkdirErr != nil {
		return nil, fmt.Errorf("failed to create transcode directory %s: %w", transcodeRoot, mkdirErr)
	}

	// An unthrottled session writes the whole remaining movie, so refuse up
	// front on a nearly full disk rather than truncate mid-stream.
	spaceErr := app.checkHLSTranscodeSpace(transcodeRoot)
	if spaceErr != nil {
		return nil, spaceErr
	}

	startSec := float64(params.StartSec)
	videoStreamIndex := int(primaryVideo.StreamIndex)

	// Capacity retries and padded retries keep the same seek mode.
	explicit := decision.ResolvedAudioProfile != nil
	if explicit && !params.audioMeasured {
		accurateSeek := !copyVideo && startSec > 0
		streams, measureErr := app.hlsSeekLandingBeforeStart(ctx, params.Source, videoStreamIndex, audioStreamIndex, startSec, accurateSeek)
		if measureErr != nil {
			return nil, measureErr
		}
		params.audioMeasured = true
		params.landing = streams
	}
	measureStart := copyVideo && startSec > 0
	actualStartSec := startSec
	streams := params.landing
	var padToLanding *float64
	if measureStart && streams != nil {
		actualStartSec = min(streams.VideoSec, startSec)
		if params.retryWithPad || streams.ShouldPadAudio(startSec) {
			padToLanding = &streams.VideoSec
		}
	}
	skipStartPad := explicit && !measureStart && (streams == nil || !streams.CanPadFrom(startSec))

	tempDir, err := makeHLSSessionDir(transcodeRoot)
	if err != nil {
		return nil, fmt.Errorf("failed to create temp dir: %w", err)
	}
	dirLock, err := lockHLSSessionDir(tempDir)
	if err != nil {
		_ = os.RemoveAll(tempDir)
		return nil, fmt.Errorf("failed to lock temp dir %s: %w", tempDir, err)
	}

	releaseTranscode := func() {}
	if pool != hlsTranscodePoolNone {
		releaseTranscode, err = app.HLS.acquireTranscodeSlot(ctx, pool, params.AcquireWait)
		if err != nil {
			removeErr := os.RemoveAll(tempDir)
			if removeErr != nil {
				app.Logger.Warn("failed to remove hls temp dir after transcode limiter rejection",
					"media", params.Source.Ref.String(),
					"temp_dir", tempDir,
					"error", removeErr,
				)
			}
			_ = dirLock.Close()
			return nil, err
		}
	}

	startSegment := int64(startSec / float64(helpers.HLS_SEGMENT_TIME_SEC))

	hlsRunParams := ffmpeg.HLSParams{
		SourcePath:       params.Source.FilePath,
		OutDir:           tempDir,
		Profile:          decision.EffectiveProfile,
		VideoStreamIndex: videoStreamIndex,
		AudioStreamIndex: audioStreamIndex,
		Device:           deviceDecision.Effective,
		CopyVideoTag:     helpers.HLSCopyVideoTag(primaryVideo.Codec),
		CopyAudio:        decision.CopyAudio,
		DownmixAudio:     decision.DownmixAudio,
		AudioProfile:     decision.ResolvedAudioProfile,
		StartSec:         startSec,
		SeekLandingSec:   padToLanding,
		SkipStartPad:     skipStartPad,
		TonemapHDR:       decision.TonemapHDR,
		Deinterlace:      decision.Deinterlace,
		SourceFrameRate:  primaryVideo.FrameRate,
		Capabilities:     app.FFmpeg.Capabilities(),
		ConvertBT601:     decision.ConvertBT601,
	}

	// Shutdown ends the run even while the registry does not hold the session:
	// not published yet, or expired and waiting for its cleanup.
	runCtx, cancel := context.WithCancel(app.HLS.shutdownContext())
	session := &HLSSession{
		Media:                 params.Source.Ref,
		FileID:                params.Source.FileID,
		PlaybackSession:       params.PlaybackSession,
		TempDir:               tempDir,
		Cancel:                cancel,
		Logger:                app.Logger,
		DurationSec:           params.Source.Duration.Float64,
		StartSec:              startSec,
		IsRoom:                params.IsRoom,
		CopyVideo:             copyVideo,
		TranscodePool:         pool,
		IndependentSegments:   ffmpeg.HLSSegmentsAreIndependent(hlsRunParams),
		EffectiveProfile:      decision.EffectiveProfile,
		RequestedAudioProfile: decision.RequestedAudioProfile,
		EffectiveAudioProfile: effectiveAudio,
		SourceFrameRate:       hlsPlaylistFrameRate(primaryVideo),
		// Re-encoding seeks accurately, so a transcode starts exactly where it
		// was asked to. Copy-video cannot and is measured.
		ActualStartSec: actualStartSec,
		StartedAt:      startedAt,
		dirLock:        dirLock,
	}
	// A room stays in its stream for a seek into what is written, since a new one is
	// a new load for every member. Copy-video serves FFmpeg's
	// live playlist, which Media3 flags as stuck while it stops growing; a
	// seek past its end after a resume would then fail playback on the TV.
	throttle := app.HLS.throttleEnabled && !params.IsRoom && !copyVideo
	if throttle {
		session.throttle = newHLSThrottle(tempDir, app.Logger)
	}

	audioTrackLogValue := "none"
	if decision.AudioTrack != nil {
		audioTrackLogValue = strconv.Itoa(*decision.AudioTrack)
	}

	rotationLogValue := "none"
	if primaryVideo.Rotation.Valid {
		rotationLogValue = strconv.FormatInt(primaryVideo.Rotation.Int64, 10)
	}

	requestedAudioMode := "legacy"
	if decision.RequestedAudioProfile != nil {
		requestedAudioMode = "explicit"
	}

	startLogAttrs := []any{
		"session_dir", filepath.Base(tempDir),
		"playback_session", params.PlaybackSession,
		"media", params.Source.Ref.String(),
		"requested_profile", decision.RequestedProfile,
		"effective_profile", decision.EffectiveProfile,
		"audio_track", audioTrackLogValue,
		"start_sec", startSec,
		"start_segment", startSegment,
		"video_stream_index", videoStreamIndex,
		"audio_stream_index", audioStreamIndex,
		"video_codec", videoCodec,
		"audio_codec", audioCodec,
		"audio_codec_profile", audioCodecProfile,
		"copy_video", copyVideo,
		"copy_audio", decision.CopyAudio,
		"downmix_audio", decision.DownmixAudio,
		"requested_audio_mode", requestedAudioMode,
		"source_is_hdr", decision.SourceIsHDR,
		"tonemap_hdr", decision.TonemapHDR,
		"deinterlace", decision.Deinterlace,
		"field_order", primaryVideo.FieldOrder.String,
		"color_space", primaryVideo.ColorSpace.String,
		"convert_bt601", decision.ConvertBT601,
		"rotation", rotationLogValue,
		"vfr_detected", decision.VFR,
		"configured_hw_device", deviceDecision.Configured,
		"effective_hw_device", deviceDecision.Effective,
		"hw_fallback_reason", deviceDecision.Reason,
	}
	if decision.RequestedAudioProfile != nil {
		startLogAttrs = append(startLogAttrs,
			"pad_audio", padToLanding != nil || (!measureStart && !skipStartPad),
			"requested_audio_codec", string(decision.RequestedAudioProfile.Codec),
			"requested_audio_max_channels", decision.RequestedAudioProfile.MaxChannels,
		)
	}
	if selectedAudio != nil {
		startLogAttrs = append(startLogAttrs,
			"source_audio_channels", selectedAudio.Channels,
			"source_audio_channel_layout", selectedAudio.ChannelLayout.String,
		)
	}
	if effectiveAudio != nil {
		audioDownmix := selectedAudio != nil &&
			int64(effectiveAudio.Channels) < selectedAudio.Channels
		startLogAttrs = append(startLogAttrs,
			"effective_audio_codec", string(effectiveAudio.Codec),
			"effective_audio_channels", effectiveAudio.Channels,
			"effective_audio_channel_layout", effectiveAudio.ChannelLayout,
			"effective_audio_bitrate", effectiveAudio.Bitrate,
			"effective_audio_sample_rate", effectiveAudio.SampleRate,
			"audio_downmix", audioDownmix,
		)
	}
	app.Logger.Info("hls session starting", startLogAttrs...)

	exitAudioCodec := ""
	exitAudioChannels := 0
	if effectiveAudio != nil {
		exitAudioCodec = string(effectiveAudio.Codec)
		exitAudioChannels = effectiveAudio.Channels
	}

	onExit := func(exitErr error, stderrTail []string) {
		// Finalize partial output on ordinary failure, but never present a
		// failed audio correction as a complete, synchronized playlist.
		raw, readErr := os.ReadFile(filepath.Join(tempDir, helpers.HLS_PLAYLIST_FILENAME))
		if readErr == nil && !errors.Is(exitErr, ffmpeg.ErrHLSAudioCompensation) {
			session.ExitMu.Lock()
			session.FinalPlaylist = finalizeEventPlaylist(string(raw))
			session.ExitMu.Unlock()
		}

		// The permit goes back before Exited is published: cleanupHLSSession
		// returns as soon as it sees Exited, and the reclaim path acquires
		// right after, so releasing later would let the next start race the
		// victim's own permit.
		releaseTranscode()

		session.ExitMu.Lock()
		expectedStop := session.ExpectedStop || app.HLS.shuttingDown()
		session.ExpectedStop = expectedStop
		session.Exited = true
		session.ExitErr = exitErr
		session.ExitMu.Unlock()

		elapsed := time.Since(startedAt).Round(time.Millisecond)

		exitLogAttrs := []any{
			"session_dir", filepath.Base(tempDir),
			"media", params.Source.Ref.String(),
			"requested_profile", decision.RequestedProfile,
			"effective_profile", decision.EffectiveProfile,
			"effective_audio_codec", exitAudioCodec,
			"effective_audio_channels", exitAudioChannels,
			"elapsed", elapsed.String(),
		}
		if session.throttle != nil {
			pauses, pausedTotal := session.throttle.summary()
			exitLogAttrs = append(exitLogAttrs,
				"throttle_pauses", pauses,
				"throttle_paused", pausedTotal.Round(time.Millisecond).String(),
			)
		}
		switch {
		case exitErr == nil:
			app.Logger.Info("hls session finished", exitLogAttrs...)
		case expectedStop:
			app.Logger.Info("hls session stopped", exitLogAttrs...)
		default:
			app.Logger.Error("hls session failed", append(exitLogAttrs,
				"error", exitErr.Error(),
				"ffmpeg_tail", strings.Join(stderrTail, "\n"),
			)...)
		}
	}

	cmd, err := app.FFmpeg.RunHLS(runCtx, hlsRunParams, onExit)
	if err != nil {
		releaseTranscode()
		cleanupHLSSession(session)
		return nil, fmt.Errorf("failed to start ffmpeg: %w", err)
	}

	measureAlongside := measureStart && streams == nil
	if measureAlongside {
		session.setActualStartSec(hlsUnknownActualStart)
		session.actualStartReady = make(chan struct{})
		app.Wait.Go(func() {
			app.measureHLSActualStart(runCtx, session, params.Source.FilePath, videoStreamIndex)
		})
	}

	app.Logger.Info("hls ffmpeg spawned",
		"session_dir", filepath.Base(tempDir),
		"media", params.Source.Ref.String(),
		"copy_video", copyVideo,
		"transcode_pool", pool.String(),
		"spawn_ms", time.Since(startedAt).Milliseconds(),
	)

	session.Cmd = cmd

	throttled := session.throttle != nil && cmd.Process != nil
	if throttled {
		session.throttle.start(cmd.Process.Signal, cancel)
		app.Wait.Go(func() {
			session.throttle.run(runCtx, func() bool {
				exited, _ := session.exitStatus()
				return exited
			})
		})
	}
	return session, nil
}

// An unreadable statfs must not take playback down, so a measuring failure is
// not a refusal.
func (app *Application) checkHLSTranscodeSpace(transcodeRoot string) error {
	freeBytes, err := freeDiskBytes(transcodeRoot)
	if err != nil {
		app.Logger.Warn("could not measure transcode directory free space",
			"path", transcodeRoot,
			"error", err.Error(),
		)
		return nil
	}

	if freeBytes >= hlsMinFreeTranscodeBytes {
		return nil
	}

	app.Logger.Error("refusing hls session: transcode directory is nearly full",
		"path", transcodeRoot,
		"free_bytes", freeBytes,
		"required_bytes", uint64(hlsMinFreeTranscodeBytes),
	)
	return &hlsStorageCapacityError{
		FreeBytes:     freeBytes,
		RequiredBytes: hlsMinFreeTranscodeBytes,
	}
}

// The lower of nominal and average rates: Matroska muxers inflate r_frame_rate
// (1000/1), and an overestimate re-advertises the phantom final segment
// HLSSegmentCount removes. Zero means unknown.
func hlsPlaylistFrameRate(stream *database.VideoStream) float64 {
	nominal := stream.FrameRate
	avg := 0.0
	if stream.AvgFrameRate.Valid {
		avg = helpers.ParseFrameRate(stream.AvgFrameRate.String)
	}

	switch {
	case nominal > 0 && avg > 0:
		return math.Min(nominal, avg)
	case nominal > 0:
		return nominal
	default:
		return avg
	}
}
