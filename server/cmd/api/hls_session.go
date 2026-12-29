package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	applogger "igloo/cmd/internal/logger"
)

const (
	hlsRemuxPrevalidateTimeout = 30 * time.Second
	// Every segment fetch and keepalive refresh a personal session, so a short
	// TTL reclaims transcode capacity after a browser closes without a stop.
	hlsPersonalSessionTTL = 5 * time.Minute
	// Evicting an idle room restarts playback for everyone.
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
	ExitMu     sync.Mutex
	IsRoom     bool
	RoomWindow int64
	CopyVideo  bool // true when FFmpeg uses -c:v copy for the effective session profile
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

// The requested start until the measured one is known.
func (s *HLSSession) landedStartSec() float64 {
	actual := s.actualStartSec()
	if actual < 0 {
		return s.StartSec
	}
	return actual
}

// From where to where, in the title, this session's output reaches now for every
// client: one whose playlist came before the measurement counts from the
// requested start, and cannot go to an earlier keyframe.
func (s *HLSSession) playableSpan() (float64, float64) {
	landed := s.landedStartSec()
	start := max(landed, s.StartSec)
	exited, exitErr := s.exitStatus()
	if exited && exitErr == nil {
		return start, max(start, s.DurationSec)
	}
	playlist, err := readLiveHLSPlaylist(s.TempDir)
	if err != nil {
		return start, start
	}
	return start, max(start, landed+parseHLSPublishedOutput(playlist).totalSec)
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
	sameFile := app.playsSameFile(ownerUserID, params.Media, params.PlaybackSession, target.source.FilePath)
	if !sameFile {
		return nil, target.key, errPlaybackFileChanged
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

// The room's session of one stream window. The room can move to another window
// while this one starts: the late one is stopped, and its request asks again.
func (app *Application) GetOrCreateRoomHLSSession(
	ctx context.Context,
	room database.WatchRoom,
	stream watchRoomStream,
	preloaded *database.Movie,
	preloadedAudio []database.AudioStream,
) (*HLSSession, error) {
	windows := roomWindows{
		plays:    func(window int64) bool { return app.WatchRoomHub.playsWindow(room.ID, window) },
		replaced: func(window int64) bool { return app.WatchRoomHub.replaced(room.ID, window, stream.Window) },
		givesWay: func(window int64) bool { return app.WatchRoomHub.givesWay(room.ID, window, stream.Window) },
	}
	start := func() (*HLSSession, error) {
		startSec := stream.StartSec
		var source playbackSource
		if preloaded != nil {
			source = playbackSourceFromMovie(*preloaded)
			validateErr := validateHLSSourceDuration(source)
			if validateErr != nil {
				return nil, validateErr
			}
		} else {
			var loadErr error
			source, startSec, loadErr = app.loadHLSSourceForSession(ctx, movieRef(room.MovieID), startSec)
			if loadErr != nil {
				return nil, loadErr
			}
		}

		audioTrack := int(room.AudioTrack)
		// Watch rooms always use legacy audio mode: room audio output is a
		// room-level persisted setting concern, not a query-parameter one.
		return app.createHLSSession(ctx, &source, hlsSessionRequest{
			Profile:        room.PlaybackMode,
			AudioTrack:     &audioTrack,
			PreloadedAudio: preloadedAudio,
			StartSec:       startSec,
			IsRoom:         true,
		}, 0)
	}
	return app.HLS.getOrCreateRoom(ctx, room.ID, stream.Window, windows, func() (*HLSSession, error) {
		session, err := start()
		if err == nil {
			session.RoomWindow = stream.Window
			app.WatchRoomHub.markStarted(room.ID, stream.Window)
		}
		return session, err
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
