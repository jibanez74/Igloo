package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/helpers"
	applogger "igloo/cmd/internal/logger"
)

const (
	hlsRemuxPrevalidateTimeout = 30 * time.Second
	// Every segment fetch and keepalive refresh a personal session, so a short
	// TTL reclaims transcode capacity after a browser closes without a stop.
	hlsPersonalSessionTTL = 5 * time.Minute
	// Rooms have no keepalive and always warm from 0; evicting an idle room
	// would restart playback for everyone.
	hlsRoomSessionTTL     = 30 * time.Minute
	hlsSessionCacheSweep  = 1 * time.Minute
	hlsStartClampTailSec  = 5
	hlsUnknownActualStart = -1.0
	// A floor so a home server does not fill its disk mid-film, not an estimate
	// of any session's output.
	hlsMinFreeTranscodeBytes = 2 << 30
	// Active clients refresh the TTL on every segment, so a session this idle
	// is abandoned.
	hlsIdlePermitReclaimThreshold = 30 * time.Second
	// A seek waits on the window it supersedes, whose FFmpeg dies within
	// milliseconds, so the exit check runs at that scale.
	hlsSessionExitPoll = 5 * time.Millisecond

	hlsSessionDirPrefix = "igloo-hls-"
)

// Fields with no guard noted are set before the session is published and
// read-only after.
type HLSSession struct {
	// Media is the client-facing identity (keys, access checks, stops); FileID
	// is the physical file a rescan invalidates by.
	Media           mediaRef
	FileID          int64
	OwnerUserID     int64
	PlaybackSession string
	TempDir         string
	Cmd             *exec.Cmd
	Cancel          context.CancelFunc
	StopOnce        sync.Once
	CleanupOnce     sync.Once
	// A nil Logger (bare test sessions) suppresses reporting, never cleanup.
	Logger        applogger.LoggerInterface
	DurationSec   float64
	StartSec      float64
	Exited        bool
	ExitErr       error
	ExpectedStop  bool
	FinalPlaylist string
	// ExitMu guards Exited, ExitErr, ExpectedStop, FinalPlaylist and
	// ActualStartSec.
	ExitMu    sync.Mutex
	IsRoom    bool
	CopyVideo bool // true when FFmpeg uses -c:v copy for the effective session profile
	// TranscodePool is the limiter holding the video permit (none when copied);
	// source of truth for permit ownership and idle reclaim.
	TranscodePool       hlsTranscodePool
	IndependentSegments bool
	// Differs from the requested profile when the remux safety gate forced a
	// transcode.
	EffectiveProfile      string
	RequestedAudioProfile *helpers.HLSAudioProfileRequest
	EffectiveAudioProfile *helpers.HLSResolvedAudioProfile
	// Reported offset: StartSec, or for a positive copy-video start the measured
	// landing capped at it. Negative means unknown. Guarded by ExitMu.
	ActualStartSec float64
	// Closes when a copy-video start measurement finishes; nil when the start
	// was known at creation.
	actualStartReady chan struct{}
	// The playlist-sizing rate (hlsPlaylistFrameRate), not the nominal rate
	// HLSParams gets; zero means unknown.
	SourceFrameRate float64
	StartedAt       time.Time
	FirstServeOnce  sync.Once
	// Nil when throttling is off; its methods accept a nil receiver.
	throttle *hlsThrottle
	// Held until TempDir is removed; nil on a filesystem without directory locks.
	dirLock *os.File
}

func (s *HLSSession) setActualStartSec(startSec float64) {
	s.ExitMu.Lock()
	defer s.ExitMu.Unlock()

	s.ActualStartSec = startSec
}

func (s *HLSSession) actualStartSec() float64 {
	s.ExitMu.Lock()
	defer s.ExitMu.Unlock()
	return s.ActualStartSec
}

func (s *HLSSession) measuringActualStart() bool {
	if s.actualStartReady == nil {
		return false
	}

	select {
	case <-s.actualStartReady:
		return false
	default:
		return true
	}
}

func (s *HLSSession) awaitActualStart(ctx context.Context, maxWait time.Duration) {
	if s.actualStartReady == nil {
		return
	}

	timer := time.NewTimer(maxWait)
	defer timer.Stop()
	select {
	case <-s.actualStartReady:
	case <-ctx.Done():
	case <-timer.C:
	}
}

func (s *HLSSession) currentFinalPlaylist() string {
	s.ExitMu.Lock()
	defer s.ExitMu.Unlock()
	return s.FinalPlaylist
}

func (s *HLSSession) exitStatus() (bool, error) {
	s.ExitMu.Lock()
	defer s.ExitMu.Unlock()
	return s.Exited, s.ExitErr
}

// ExpectedStop tells an Igloo-requested stop (which also exits with an error)
// from a real failure.
func (s *HLSSession) failed() bool {
	s.ExitMu.Lock()
	defer s.ExitMu.Unlock()
	return s.Exited && s.ExitErr != nil && !s.ExpectedStop
}

// cleanupHLSSession sets ExpectedStop before canceling FFmpeg or removing the
// temp dir, so a request that finds its file missing sees the stop.
func (s *HLSSession) stopped() bool {
	s.ExitMu.Lock()
	defer s.ExitMu.Unlock()
	return s.ExpectedStop
}

// A rescan may repair these rows; changing the request cannot.
type hlsMediaMetadataError struct {
	Media  mediaRef
	Reason string
}

func (e *hlsMediaMetadataError) Error() string {
	return fmt.Sprintf("%s has unusable stored media metadata: %s", e.Media, e.Reason)
}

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

func audioTrackCacheKey(audioTrack *int) string {
	if audioTrack == nil {
		return "audio:none"
	}
	return fmt.Sprintf("audio:%d", *audioTrack)
}

// The effective channel count is not part of the key; it resolves
// deterministically from the movie and audio row.
func hlsAudioModeKey(audioProfile *helpers.HLSAudioProfileRequest) string {
	if audioProfile == nil {
		return "legacy"
	}
	return fmt.Sprintf("explicit:%s:%d", audioProfile.Codec, audioProfile.MaxChannels)
}

// Reload is not part of it. The media ref carries its kind, so a movie and an
// episode with the same id never share a session.
func HLSSessionKey(p hlsRequestParams, ownerUserID int64) string {
	return fmt.Sprintf("user:%d:%s:%s:%s:%s:%s:session:%s:start:%d", ownerUserID, p.Media, p.Profile, audioTrackCacheKey(p.AudioTrack), hlsAudioModeKey(p.AudioProfile), p.VideoCodecs.SessionKey(), p.PlaybackSession, p.StartSec)
}

func cleanupHLSSession(session *HLSSession) {
	if session == nil {
		return
	}

	session.CleanupOnce.Do(func() {
		stopHLSSession(session)

		if session.TempDir != "" {
			removeErr := os.RemoveAll(session.TempDir)
			if removeErr != nil && session.Logger != nil {
				// A leaked dir survives until the next boot sweep, so at least
				// leave a trace of it.
				session.Logger.Warn("failed to remove hls session temp dir",
					"media", session.Media.String(),
					"temp_dir", session.TempDir,
					"error", removeErr,
				)
			}
		}
		_ = session.dirLock.Close()
	})
}

// The path is resolved because every file's path is joined onto it, and a join
// cleans a "link/.." into another folder.
func makeHLSSessionDir(transcodeRoot string) (string, error) {
	root, err := helpers.AbsoluteAsWritten(transcodeRoot)
	if err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	return os.MkdirTemp(root, hlsSessionDirPrefix+"*")
}

var flockHLSSessionDir = syscall.Flock

// The lock tells every server's cleanup that the directory is in use. The kernel
// drops it when the server dies, however that happens, and FFmpeg does not
// inherit it. Both results are nil where directories cannot be locked: on some
// filesystems (SMB on macOS answers EISDIR), or under a security policy that
// denies it (EACCES).
func lockHLSSessionDir(dir string) (*os.File, error) {
	lock, err := os.Open(dir)
	if err != nil {
		return nil, err
	}

	err = flockHLSSessionDir(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return lock, nil
	}
	_ = lock.Close()
	switch err {
	case syscall.EWOULDBLOCK, syscall.EINTR, syscall.ENOLCK, syscall.ENOMEM:
		return nil, err
	}
	return nil, nil
}

func stopHLSSession(session *HLSSession) {
	session.StopOnce.Do(func() {
		session.ExitMu.Lock()
		session.ExpectedStop = true
		exited := session.Exited
		cancel := session.Cancel
		session.ExitMu.Unlock()

		if cancel != nil {
			cancel()
		}

		if session.Cmd != nil && session.Cmd.Process != nil && !exited {
			exited = waitForHLSSessionExit(session, 2*time.Second)
			if !exited {
				_ = session.Cmd.Process.Kill()
				_ = waitForHLSSessionExit(session, 2*time.Second)
			}
		}
	})
}

func (app *Application) hlsTranscodeRoot() string {
	return app.transcodeRootOf(app.CurrentSettings())
}

func (app *Application) transcodeRootOf(settings *database.Setting) string {
	if strings.TrimSpace(settings.TranscodeDir) != "" {
		return settings.TranscodeDir
	}
	return app.Config.TranscodeDir
}

func waitForHLSSessionExit(session *HLSSession, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		exited, _ := session.exitStatus()
		if exited {
			return true
		}
		time.Sleep(hlsSessionExitPoll)
	}

	exited, _ := session.exitStatus()
	return exited
}

func normalizedHLSStartSec(startSec int, durationSec float64) int {
	if float64(startSec) < durationSec {
		return startSec
	}
	return max(0, int(durationSec)-hlsStartClampTailSec)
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

	runCtx, cancel := context.WithCancel(context.Background())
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
	// Rooms never rebase a seek into a new session, so a far seek there needs
	// output FFmpeg has already run ahead to write. Copy-video serves FFmpeg's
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
		expectedStop := session.ExpectedStop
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

type personalHLSSessionTarget struct {
	key               string
	source            playbackSource
	effectiveStartSec int
}

func (app *Application) lookupPersonalHLSSession(ctx context.Context, params hlsRequestParams, ownerUserID int64) (*HLSSession, personalHLSSessionTarget, error) {
	requestedKey := HLSSessionKey(params, ownerUserID)
	target := personalHLSSessionTarget{key: requestedKey}

	// Warm path before touching the database: the stored key uses the
	// normalized start, which equals the raw start unless clamped to the
	// duration tail (every keepalive and live-playlist re-fetch). A clamped
	// start misses and takes the load path.
	cached, err := app.HLS.cachedPersonal(requestedKey, params.Media, ownerUserID)
	if err != nil || cached != nil {
		return cached, target, err
	}

	source, effectiveStartSec, err := app.loadHLSSourceForSession(ctx, params.Media, params.StartSec)
	if err != nil {
		return nil, target, err
	}
	normalized := params
	normalized.StartSec = effectiveStartSec
	target.key = HLSSessionKey(normalized, ownerUserID)
	target.source = source
	target.effectiveStartSec = effectiveStartSec

	if target.key != requestedKey {
		cached, err = app.HLS.cachedPersonal(target.key, params.Media, ownerUserID)
		if err != nil || cached != nil {
			return cached, target, err
		}
	}
	return nil, target, nil
}

// Serves the client keepalive and never creates: a manifest request would
// recreate an evicted session at the window start, possibly far behind the
// playhead, whereas a miss tells the client to rebase.
func (app *Application) RefreshHLSSession(ctx context.Context, params hlsRequestParams, ownerUserID int64) (*HLSSession, string, error) {
	cached, target, err := app.lookupPersonalHLSSession(ctx, params, ownerUserID)
	if err != nil {
		return nil, target.key, err
	}
	if cached == nil {
		return nil, target.key, errHLSSessionNotFound
	}
	return cached, target.key, nil
}

func (app *Application) GetOrCreateHLSSession(ctx context.Context, params hlsRequestParams, ownerUserID int64) (*HLSSession, string, error) {
	cached, target, err := app.lookupPersonalHLSSession(ctx, params, ownerUserID)
	if err != nil || cached != nil {
		return cached, target.key, err
	}

	window := hlsPlaybackWindow{ownerUserID: ownerUserID, media: params.Media, playbackSession: params.PlaybackSession}
	session, err := app.HLS.getOrCreatePersonal(ctx, target.key, window, func() (hlsSessionStart, error) {
		plan, planErr := app.planHLSSession(ctx, &target.source, hlsSessionRequest{
			Profile:         params.Profile,
			AudioTrack:      params.AudioTrack,
			AudioProfile:    params.AudioProfile,
			VideoCodecs:     params.VideoCodecs,
			PlaybackSession: params.PlaybackSession,
			StartSec:        target.effectiveStartSec,
		})
		if planErr != nil {
			return nil, planErr
		}
		// Rerunning the plan after a capacity refusal avoids repaying the
		// remux preflight.
		return func(startCtx context.Context, acquireWait time.Duration) (*HLSSession, error) {
			return app.runHLSSessionPlan(startCtx, plan, acquireWait)
		}, nil
	})
	return session, target.key, err
}

func (app *Application) GetOrCreateRoomHLSSession(
	ctx context.Context,
	roomID int64,
	movieID int64,
	profile string,
	audioTrack int,
	preloaded *database.Movie,
	preloadedAudio []database.AudioStream,
) (*HLSSession, error) {
	return app.HLS.getOrCreateRoom(ctx, roomID, func() (*HLSSession, error) {
		var source playbackSource
		if preloaded != nil {
			source = playbackSourceFromMovie(*preloaded)
			validateErr := validateHLSSourceDuration(source)
			if validateErr != nil {
				return nil, validateErr
			}
		} else {
			var loadErr error
			source, _, loadErr = app.loadHLSSourceForSession(ctx, movieRef(movieID), 0)
			if loadErr != nil {
				return nil, loadErr
			}
		}

		audioTrackCopy := audioTrack
		// Watch rooms always use legacy audio mode: room audio output is a
		// room-level persisted setting concern, not a query-parameter one.
		return app.createHLSSession(ctx, &source, hlsSessionRequest{
			Profile:        profile,
			AudioTrack:     &audioTrackCopy,
			PreloadedAudio: preloadedAudio,
			IsRoom:         true,
		}, 0)
	})
}

func validateHLSSourceDuration(source playbackSource) error {
	if !source.Duration.Valid || source.Duration.Float64 <= 0 {
		return &hlsMediaMetadataError{Media: source.Ref, Reason: "no valid duration is stored"}
	}
	return nil
}

func (app *Application) loadHLSSourceForSession(
	ctx context.Context,
	media mediaRef,
	startSec int,
) (playbackSource, int, error) {
	source, err := app.loadPlaybackSource(ctx, media)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return playbackSource{}, 0, &hlsMediaNotFoundError{Media: media}
		}
		return playbackSource{}, 0, fmt.Errorf("load %s for HLS: %w", media, err)
	}
	err = validateHLSSourceDuration(source)
	if err != nil {
		return playbackSource{}, 0, err
	}
	if startSec < 0 {
		return playbackSource{}, 0, fmt.Errorf("start %d is outside media duration %.3f", startSec, source.Duration.Float64)
	}

	effectiveStartSec := normalizedHLSStartSec(startSec, source.Duration.Float64)
	if effectiveStartSec != startSec {
		app.Logger.Warn("hls start clamped to duration tail",
			"media", media.String(),
			"requested_start", startSec,
			"clamped_start", effectiveStartSec,
			"duration", source.Duration.Float64,
		)
	}
	return source, effectiveStartSec, nil
}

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
