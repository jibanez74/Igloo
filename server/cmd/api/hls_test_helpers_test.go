package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/ffmpeg/fmp4testutil"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

const (
	testPlaybackSessionID      = "4a5d0cb7-66f7-45ec-95d9-93fbe6e9eea4"
	testOtherPlaybackSessionID = "b3c1f6d2-8a4e-4f0b-9c7d-1e2a3b4c5d6e"
)

type fakeFFmpegRunPlan struct {
	StartErr   error
	ExitErr    error
	WriteFiles func(outDir string) error
	Started    chan<- struct{}
	Continue   <-chan struct{}
	// RunBinary, when set, is started as the FFmpeg process after WriteFiles;
	// it exits on the run context and reports its exit through onExit.
	RunBinary string
}

type fakeFFmpeg struct {
	mu            sync.Mutex
	plans         []fakeFFmpegRunPlan
	calls         []ffmpeg.HLSParams
	subtitleCalls int
	// cachedSubtitleCalls records the cached tracks converted to WebVTT, and
	// cachedSubtitleErr fails those conversions.
	cachedSubtitleCalls  []string
	cachedSubtitleStarts []float64
	cachedSubtitleErr    error
	// streamFunc answers StreamSubtitleMatroska and extractTrackFunc
	// ExtractSubtitleMatroska; unset, both fail. Their calls are recorded.
	streamFunc        func(ctx context.Context, params ffmpeg.SubtitleStreamParams) (ffmpeg.SubtitleStream, error)
	extractTrackFunc  func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error
	streamCalls       []ffmpeg.SubtitleStreamParams
	extractTrackCalls []ffmpeg.SubtitleExtractParams
	// extractTrackDiagnostics is what a copy that ended well reports FFmpeg logged.
	extractTrackDiagnostics string
	// capabilities, when non-nil, is what Capabilities() reports. The default
	// unprobed value is trusted by the explicit-audio encoder gate, matching
	// ResolveHLSDevice's treatment of unprobed builds.
	capabilities *ffmpeg.Capabilities
	// recheckedCapabilities replaces capabilities on RecheckCapabilities; unset,
	// nothing timed out.
	recheckedCapabilities *ffmpeg.Capabilities
	// seekLandingFunc answers SeekLanding; unset, the measurement fails and
	// the session's start stays unknown. Calls are recorded.
	seekLandingFunc  func(ctx context.Context, params ffmpeg.SeekLandingParams) (float64, error)
	seekLandingCalls []ffmpeg.SeekLandingParams
	// seekLandingWithAudioFunc answers SeekLandingWithAudio, the measurement
	// run before FFmpeg; unset, it fails and the session starts without it.
	seekLandingWithAudioFunc  func(ctx context.Context, params ffmpeg.SeekLandingParams, audioStreamIndex int) (ffmpeg.SeekLandingStreams, error)
	seekLandingWithAudioCalls []ffmpeg.SeekLandingParams
}

func (f *fakeFFmpeg) RunHLS(
	ctx context.Context,
	params ffmpeg.HLSParams,
	onExit func(exitErr error, stderrTail []string),
) (*exec.Cmd, error) {
	f.mu.Lock()
	callIndex := len(f.calls)
	f.calls = append(f.calls, params)

	if callIndex >= len(f.plans) {
		f.mu.Unlock()
		return nil, fmt.Errorf("unexpected RunHLS call %d", callIndex)
	}

	plan := f.plans[callIndex]
	f.mu.Unlock()
	if plan.Started != nil {
		plan.Started <- struct{}{}
	}
	if plan.Continue != nil {
		<-plan.Continue
	}

	if plan.StartErr != nil {
		return nil, plan.StartErr
	}

	if plan.WriteFiles != nil {
		err := plan.WriteFiles(params.OutDir)
		if err != nil {
			return nil, err
		}
	}

	if plan.RunBinary != "" {
		cmd := exec.CommandContext(ctx, plan.RunBinary)
		err := cmd.Start()
		if err != nil {
			return nil, err
		}
		go func() {
			exitErr := cmd.Wait()
			if onExit != nil {
				onExit(exitErr, nil)
			}
		}()
		return cmd, nil
	}

	if onExit != nil {
		onExit(plan.ExitErr, nil)
	}

	return &exec.Cmd{}, nil
}

func (f *fakeFFmpeg) SeekLanding(ctx context.Context, params ffmpeg.SeekLandingParams) (float64, error) {
	f.mu.Lock()
	f.seekLandingCalls = append(f.seekLandingCalls, params)
	seekLanding := f.seekLandingFunc
	f.mu.Unlock()
	if seekLanding == nil {
		return 0, errors.New("seek landing is not stubbed")
	}
	return seekLanding(ctx, params)
}

func (f *fakeFFmpeg) SeekLandingWithAudio(ctx context.Context, params ffmpeg.SeekLandingParams, audioStreamIndex int) (ffmpeg.SeekLandingStreams, error) {
	f.mu.Lock()
	f.seekLandingWithAudioCalls = append(f.seekLandingWithAudioCalls, params)
	seekLanding := f.seekLandingWithAudioFunc
	f.mu.Unlock()
	if seekLanding == nil {
		return ffmpeg.SeekLandingStreams{}, errors.New("seek landing with audio is not stubbed")
	}
	return seekLanding(ctx, params, audioStreamIndex)
}

func (f *fakeFFmpeg) SeekLandingWithAudioCalls() []ffmpeg.SeekLandingParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ffmpeg.SeekLandingParams(nil), f.seekLandingWithAudioCalls...)
}

func (f *fakeFFmpeg) ExtractAttachedPicture(context.Context, string, int, string) error {
	return errors.New("picture extraction is not stubbed")
}

func (f *fakeFFmpeg) SeekLandingCalls() []ffmpeg.SeekLandingParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ffmpeg.SeekLandingParams(nil), f.seekLandingCalls...)
}

func (f *fakeFFmpeg) ExtractSubtitleAsWebVTT(_ context.Context, _ string, _ int64) ([]byte, string, error) {
	f.mu.Lock()
	f.subtitleCalls++
	f.mu.Unlock()
	return []byte("WEBVTT\n"), "", nil
}

func (f *fakeFFmpeg) ExtractCachedSubtitleAsWebVTT(_ context.Context, cachePath string, sourceStartSec float64) ([]byte, error) {
	f.mu.Lock()
	f.cachedSubtitleCalls = append(f.cachedSubtitleCalls, cachePath)
	f.cachedSubtitleStarts = append(f.cachedSubtitleStarts, sourceStartSec)
	err := f.cachedSubtitleErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return []byte("WEBVTT\n\nNOTE from the cached track\n"), nil
}

func (f *fakeFFmpeg) StreamSubtitleMatroska(ctx context.Context, params ffmpeg.SubtitleStreamParams) (ffmpeg.SubtitleStream, error) {
	f.mu.Lock()
	f.streamCalls = append(f.streamCalls, params)
	streamFunc := f.streamFunc
	f.mu.Unlock()
	if streamFunc == nil {
		return nil, errors.New("unexpected StreamSubtitleMatroska call")
	}
	return streamFunc(ctx, params)
}

func (f *fakeFFmpeg) ExtractSubtitleMatroska(ctx context.Context, params ffmpeg.SubtitleExtractParams) (string, error) {
	f.mu.Lock()
	f.extractTrackCalls = append(f.extractTrackCalls, params)
	extractTrackFunc := f.extractTrackFunc
	diagnostics := f.extractTrackDiagnostics
	f.mu.Unlock()
	if extractTrackFunc == nil {
		return "", errors.New("unexpected ExtractSubtitleMatroska call")
	}
	err := extractTrackFunc(ctx, params)
	if err != nil {
		return "", err
	}
	return diagnostics, nil
}

func (f *fakeFFmpeg) StreamCalls() []ffmpeg.SubtitleStreamParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.streamCalls)
}

func (f *fakeFFmpeg) ExtractTrackCalls() []ffmpeg.SubtitleExtractParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.extractTrackCalls)
}

func (f *fakeFFmpeg) CachedSubtitleCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.cachedSubtitleCalls)
}

func (f *fakeFFmpeg) CachedSubtitleStarts() []float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.cachedSubtitleStarts)
}

func (f *fakeFFmpeg) SubtitleCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.subtitleCalls
}

func (f *fakeFFmpeg) Capabilities() ffmpeg.Capabilities {
	if f.capabilities != nil {
		return *f.capabilities
	}
	return ffmpeg.Capabilities{}
}

func (f *fakeFFmpeg) RecheckCapabilities(context.Context) bool {
	if f.recheckedCapabilities == nil {
		return false
	}
	f.capabilities = f.recheckedCapabilities
	return true
}

func (f *fakeFFmpeg) CallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeFFmpeg) Calls() []ffmpeg.HLSParams {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]ffmpeg.HLSParams, len(f.calls))
	copy(out, f.calls)
	return out
}

// createTestHLSSession mirrors the production call sequence: load and
// normalize via loadHLSSourceForSession, then create the session. Audio stays
// in legacy mode; explicit-profile tests use createTestHLSSessionWithAudio.
func createTestHLSSession(
	app *Application,
	ctx context.Context,
	movieID int64,
	profile string,
	audioTrack *int,
	playbackSession string,
	startSec int,
	isRoom bool,
) (*HLSSession, error) {
	return createTestHLSSessionWithAudio(app, ctx, movieID, profile, audioTrack, nil, playbackSession, startSec, isRoom)
}

// createTestHLSSessionWithAudio is createTestHLSSession with an explicit
// audio-profile request.
func createTestHLSSessionWithAudio(
	app *Application,
	ctx context.Context,
	movieID int64,
	profile string,
	audioTrack *int,
	audioProfile *helpers.HLSAudioProfileRequest,
	playbackSession string,
	startSec int,
	isRoom bool,
) (*HLSSession, error) {
	source, effectiveStartSec, err := app.loadHLSSourceForSession(ctx, movieRef(movieID), startSec)
	if err != nil {
		return nil, err
	}
	return app.createHLSSession(ctx, &source, hlsSessionRequest{
		Profile:         profile,
		AudioTrack:      audioTrack,
		AudioProfile:    audioProfile,
		PlaybackSession: playbackSession,
		StartSec:        effectiveStartSec,
		IsRoom:          isRoom,
	}, 0)
}

// createTestHLSSessionWithVideoCodecs is createTestHLSSession for a personal
// session at zero with a video_codecs request.
func createTestHLSSessionWithVideoCodecs(
	app *Application,
	ctx context.Context,
	movieID int64,
	profile string,
	audioTrack *int,
	videoCodecs helpers.HLSVideoCodecs,
) (*HLSSession, error) {
	source, effectiveStartSec, err := app.loadHLSSourceForSession(ctx, movieRef(movieID), 0)
	if err != nil {
		return nil, err
	}
	return app.createHLSSession(ctx, &source, hlsSessionRequest{
		Profile:         profile,
		AudioTrack:      audioTrack,
		VideoCodecs:     videoCodecs,
		PlaybackSession: testPlaybackSessionID,
		StartSec:        effectiveStartSec,
	}, 0)
}

// holdHLSTranscodePermit takes one permit from a pool for the rest of the
// test, returning a release the test may call early. fakeFFmpeg publishes its
// exit before RunHLS returns, so a permit a fake session holds is gone by the
// time createHLSSession returns; a full pool has to be held from outside.
func holdHLSTranscodePermit(t *testing.T, app *Application, pool hlsTranscodePool) func() {
	t.Helper()

	release, err := app.HLS.acquireTranscodeSlot(context.Background(), pool, 0)
	if err != nil {
		t.Fatalf("acquireTranscodeSlot(%s): %v", pool, err)
	}
	t.Cleanup(release)
	return release
}

// The output shapes the HLS tests script FFmpeg to produce, named for the
// behaviour they stand in for. Remux preflight inspects the first
// HLS_REMUX_PREVALIDATE_SEGMENTS segments, so a remux verdict needs all of
// them; a transcode session is only ever asked whether it started.
var (
	safeRemuxFixture   = fmp4testutil.Fixture{AudioCodec: helpers.HLSAudioCodecEAC3, SafeVideo: true, Segments: helpers.HLS_REMUX_PREVALIDATE_SEGMENTS}
	unsafeRemuxFixture = fmp4testutil.Fixture{AudioCodec: helpers.HLSAudioCodecEAC3, SafeVideo: false, Segments: helpers.HLS_REMUX_PREVALIDATE_SEGMENTS}
	transcodeFixture   = fmp4testutil.Fixture{AudioCodec: helpers.HLSAudioCodecEAC3, SafeVideo: true, Segments: 1}
)

func hlsRunPlan(fixture fmp4testutil.Fixture) fakeFFmpegRunPlan {
	return fakeFFmpegRunPlan{
		WriteFiles: func(outDir string) error {
			return fmp4testutil.WriteHLSFixture(outDir, fixture)
		},
	}
}

func assertRunHLSProfiles(t *testing.T, fake *fakeFFmpeg, want ...string) []ffmpeg.HLSParams {
	t.Helper()

	calls := fake.Calls()
	must.Eq(t, "RunHLS call count", len(calls), len(want))
	for i, call := range calls {
		must.Eq(t, fmt.Sprintf("RunHLS call %d profile", i), call.Profile, want[i])
	}
	return calls
}

// noMetadataProbe completes ffprobe.FfprobeInterface for stubs that answer
// only some of its requests.
type noMetadataProbe struct{}

func (noMetadataProbe) GetMetadata(context.Context, string) (*ffprobe.FfprobeResult, error) {
	return nil, errors.New("metadata lookup is not part of the HLS session path")
}

func (noMetadataProbe) GetAudioMetadata(context.Context, string) (*ffprobe.FfprobeResult, error) {
	return nil, errors.New("audio metadata lookup is not part of the HLS session path")
}

// startTimeProbe answers the container start time of a media file, which
// WebVTT read from a cached track is shifted by.
type startTimeProbe struct {
	noMetadataProbe

	startTime string
	err       error
}

func (p startTimeProbe) GetMetadata(context.Context, string) (*ffprobe.FfprobeResult, error) {
	if p.err != nil {
		return nil, p.err
	}
	return &ffprobe.FfprobeResult{Format: ffprobe.Format{StartTime: p.startTime}}, nil
}

// stuckProbe never answers: it returns only when its context ends, as a
// probe stuck on an unresponsive share does.
type stuckProbe struct {
	startTimeProbe
}

func (stuckProbe) GetMetadata(ctx context.Context, _ string) (*ffprobe.FfprobeResult, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// blockHLSSessionCleanup wedges a session's teardown open so a test can observe
// the cache and lock state the caller published before teardown began.
func blockHLSSessionCleanup(t *testing.T, session *HLSSession) (<-chan struct{}, func()) {
	t.Helper()

	started := make(chan struct{})
	unblock := make(chan struct{})
	var unblockOnce sync.Once
	session.Cancel = func() {
		close(started)
		<-unblock
	}
	release := func() {
		unblockOnce.Do(func() {
			close(unblock)
		})
	}
	t.Cleanup(release)
	return started, release
}

func waitForHLSSessionCleanupToBlock(t *testing.T, started <-chan struct{}, release func()) {
	t.Helper()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		release()
		t.Fatal("timed out waiting for HLS session cleanup to start")
	}
}

// lockPersonalDuringBlockedHLSTeardown takes personalMu while a teardown is
// wedged open, proving the registry does not hold it across the teardown. It
// waits rather than trying once: removing a session from the cache starts the
// background teardown, which can reach the wedge a few statements before the
// registry unlocks. A registry that held the lock across the teardown would
// never release it here.
func lockPersonalDuringBlockedHLSTeardown(t *testing.T, r *hlsSessionRegistry, release func(), teardown string) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for !r.personalMu.TryLock() {
		if time.Now().After(deadline) {
			release()
			t.Fatalf("personalMu remained locked while %s teardown was blocked", teardown)
		}
		time.Sleep(time.Millisecond)
	}
}

func waitForHLSSessionCleanupResult[T any](t *testing.T, result <-chan T) T {
	t.Helper()

	select {
	case value := <-result:
		return value
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for HLS session cleanup to finish")
		var zero T
		return zero
	}
}

// insertTestHLSMovieFixture seeds a 7200s H.264 movie with one AAC audio track
// at absolute stream index 1. The file path is synthetic and does not exist.
func insertTestHLSMovieFixture(t *testing.T, app *Application, videoCodec string, height int64) int64 {
	t.Helper()

	path := fmt.Sprintf("/tmp/%s-%s.mkv", sanitizeTestPathComponent(t.Name()), sanitizeTestPathComponent(videoCodec))
	return insertTestHLSMovieFixtureAt(t, app, videoCodec, height, path, "mkv")
}

// insertTestHLSMovieFixtureAt is insertTestHLSMovieFixture with an explicit
// file path and container, for tests that put a real media file on disk.
func insertTestHLSMovieFixtureAt(
	t *testing.T,
	app *Application,
	videoCodec string,
	height int64,
	path string,
	container string,
) int64 {
	t.Helper()

	result, err := app.DB.Exec(`
		INSERT INTO movies (title, file_path, file_name, size, container, mime_type, adult, duration)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`,
		t.Name(),
		path,
		filepath.Base(path),
		1_000_000,
		container,
		helpers.VideoMimeTypes[container],
		0,
		7200.0,
	)
	must.NoErr(t, err, "insert movie")

	movieID, err := result.LastInsertId()
	must.NoErr(t, err, "movie last insert id")

	// 5 Mbps at 1080p. The bitrate is load-bearing for the remux-fallback
	// tests: BestFitHLSFallbackProfile picks the highest 1080p profile that
	// fits within it, which is 1080p_4mbps rather than the 1080p_8mbps a
	// height-only rule would give.
	_, err = app.DB.Exec(`
		INSERT INTO video_streams (movie_id, stream_index, codec, bit_rate, width, height, frame_rate)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`,
		movieID,
		0,
		videoCodec,
		5_000_000,
		1920,
		height,
		23.976,
	)
	must.NoErr(t, err, "insert video stream")

	// codec_profile LC keeps the fixture on the audio-copy path: the copy gate
	// requires a confirmed AAC-LC profile.
	_, err = app.DB.Exec(`
		INSERT INTO audio_streams (movie_id, stream_index, codec, codec_profile, bit_rate, channels)
		VALUES (?, ?, ?, ?, ?, ?)
	`,
		movieID,
		1,
		"aac",
		"LC",
		192000,
		2,
	)
	must.NoErr(t, err, "insert audio stream")

	return movieID
}

// insertTestSecondaryAudioStream adds a second audio track at absolute stream
// index 3, so audio ordinal 1 has to resolve past the fixture's index-1 track.
// An empty channelLayout models a row scanned before that column existed.
func insertTestSecondaryAudioStream(t *testing.T, app *Application, movieID int64, codec string, bitRate int64, channels int64, channelLayout string) {
	t.Helper()

	insertTestAudioStream(t, app, database.InsertAudioStreamParams{
		MovieID:       movieID,
		StreamIndex:   3,
		Codec:         codec,
		BitRate:       bitRate,
		Channels:      channels,
		ChannelLayout: sql.NullString{String: channelLayout, Valid: channelLayout != ""},
		Language:      sql.NullString{String: "spa", Valid: true},
	})
}

// setTestHLSAudioStream rewrites the fixture's audio row so audio tests can
// model arbitrary source codecs and channel layouts. codecProfile and
// channelLayout accept nil to model rows scanned before those columns existed.
func setTestHLSAudioStream(
	t *testing.T,
	app *Application,
	movieID int64,
	codec string,
	codecProfile any,
	channels int64,
	channelLayout any,
) {
	t.Helper()

	_, err := app.DB.Exec(`
		UPDATE audio_streams
		SET codec = ?, codec_profile = ?, channels = ?, channel_layout = ?
		WHERE movie_id = ?
	`, codec, codecProfile, channels, channelLayout, movieID)
	must.NoErr(t, err, "update audio stream")
}

func roomTombstoned(r *hlsSessionRegistry, roomID int64) bool {
	r.roomMu.Lock()
	defer r.roomMu.Unlock()

	return r.roomDeletedLocked(roomID)
}

// liveHLSPlaylist renders an FFmpeg-style EVENT playlist with one segment per
// duration, numbered from zero.
func liveHLSPlaylist(durations ...float64) string {
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:8\n#EXT-X-MEDIA-SEQUENCE:0\n")
	b.WriteString("#EXT-X-PLAYLIST-TYPE:EVENT\n#EXT-X-MAP:URI=\"init.mp4\"\n")
	for i, duration := range durations {
		fmt.Fprintf(&b, "#EXTINF:%.6f,\n%s\n", duration, hlsSegmentFilename(i))
	}
	return b.String()
}

func uniformSegments(count int, duration float64) []float64 {
	durations := make([]float64, count)
	for i := range durations {
		durations[i] = duration
	}
	return durations
}

func writeLiveHLSPlaylist(t *testing.T, dir string, durations ...float64) {
	t.Helper()
	err := os.WriteFile(filepath.Join(dir, helpers.HLS_PLAYLIST_FILENAME), []byte(liveHLSPlaylist(durations...)), 0o644)
	must.NoErr(t, err, "write playlist")
}

type recordedSignals struct {
	mu      sync.Mutex
	signals []os.Signal
	err     error
}

func (r *recordedSignals) send(sig os.Signal) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.signals = append(r.signals, sig)
	return r.err
}

func (r *recordedSignals) got() []os.Signal {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]os.Signal(nil), r.signals...)
}

func (r *recordedSignals) setErr(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.err = err
}

func assertSignals(t *testing.T, label string, got []os.Signal, want ...os.Signal) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%s: signals = %v, want %v", label, got, want)
	}
}

func newStartedTestThrottle(t *testing.T) (*hlsThrottle, *recordedSignals, string) {
	t.Helper()
	dir := t.TempDir()
	throttle := newHLSThrottle(dir, nil)
	signals := &recordedSignals{}
	throttle.start(signals.send, nil)
	return throttle, signals, dir
}
