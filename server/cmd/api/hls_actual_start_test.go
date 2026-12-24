package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/fakebin"
	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/ffmpeg/fmp4testutil"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

// returnSeekLanding answers every seek measurement with landing.
func returnSeekLanding(landing float64) func(context.Context, ffmpeg.SeekLandingParams) (float64, error) {
	return func(context.Context, ffmpeg.SeekLandingParams) (float64, error) {
		return landing, nil
	}
}

// awaitMeasurement waits for a session's start measurement to finish.
func awaitMeasurement(t *testing.T, session *HLSSession) {
	t.Helper()
	if session.actualStartReady == nil {
		t.Fatal("session has no start measurement")
	}
	select {
	case <-session.actualStartReady:
	case <-time.After(5 * time.Second):
		t.Fatal("start measurement did not finish")
	}
}

func TestStartHLSSession_ActualStartOfCopyVideo(t *testing.T) {
	tests := []struct {
		name        string
		seekLanding func(context.Context, ffmpeg.SeekLandingParams) (float64, error)
		want        float64
	}{
		{
			// Captain Marvel at 1790: the Matroska seek aimed 3/23 s early and
			// landed a whole cue before the 1789.997 keyframe.
			name:        "the measured landing",
			seekLanding: returnSeekLanding(1780.195),
			want:        1780.195,
		},
		{
			// An MP4 seek by decode time can land a few frames past the start;
			// the header promises at or before it.
			name:        "a landing past the start reports the start",
			seekLanding: returnSeekLanding(1790.04),
			want:        1790,
		},
		{
			name: "a failed measurement leaves the start unknown",
			seekLanding: func(context.Context, ffmpeg.SeekLandingParams) (float64, error) {
				return 0, errors.New("ffmpeg seek measurement failed")
			},
			want: hlsUnknownActualStart,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			fake := &fakeFFmpeg{
				plans:           []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)},
				seekLandingFunc: tt.seekLanding,
			}
			app.FFmpeg = fake
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

			session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_REMUX, testIntPtr(0), testPlaybackSessionID, 1790, false)
			must.NoErr(t, err, "createHLSSession")
			defer cleanupHLSSession(session)

			awaitMeasurement(t, session)
			if got := session.actualStartSec(); got != tt.want {
				t.Fatalf("actual start = %v, want %v", got, tt.want)
			}

			calls := fake.SeekLandingCalls()
			if len(calls) != 1 {
				t.Fatalf("SeekLanding calls = %d, want 1", len(calls))
			}
			// Without explicit audio nothing holds FFmpeg back for a measurement.
			if before := fake.SeekLandingWithAudioCalls(); len(before) != 0 {
				t.Fatalf("measurements before FFmpeg = %d, want 0", len(before))
			}
			runs := fake.Calls()
			want := ffmpeg.SeekLandingParams{
				SourcePath:       runs[0].SourcePath,
				VideoStreamIndex: runs[0].VideoStreamIndex,
				StartSec:         runs[0].StartSec,
			}
			if calls[0] != want {
				t.Fatalf("SeekLanding params = %+v, want the session's own seek %+v", calls[0], want)
			}
		})
	}
}

// Only stream copy can land away from the requested start: a transcode seeks
// accurately and a start of 0 is exact. Explicit audio still checks the pad budget.
func TestStartHLSSession_ExactStartsOnlyMeasureExplicitAudio(t *testing.T) {
	explicitAudio := explicitAudioRequest(helpers.HLSAudioCodecEAC3, 6)
	tests := []struct {
		name     string
		profile  string
		audio    *helpers.HLSAudioProfileRequest
		plan     fakeFFmpegRunPlan
		startSec int
	}{
		{name: "copy video from zero", profile: helpers.HLS_PROFILE_REMUX, plan: hlsRunPlan(safeRemuxFixture), startSec: 0},
		{name: "transcode", profile: helpers.HLS_PROFILE_720P_3MBPS, plan: hlsRunPlan(transcodeFixture), startSec: 1790},
		{name: "explicit audio, copy video from zero", profile: helpers.HLS_PROFILE_REMUX, audio: explicitAudio, plan: hlsRunPlan(safeRemuxFixture), startSec: 0},
		{name: "explicit audio, transcode", profile: helpers.HLS_PROFILE_720P_3MBPS, audio: explicitAudio, plan: hlsRunPlan(transcodeFixture), startSec: 1790},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{tt.plan}, seekLandingFunc: returnSeekLanding(1)}
			app.FFmpeg = fake
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

			session, err := createTestHLSSessionWithAudio(app, context.Background(), movieID, tt.profile, testIntPtr(0), tt.audio, testPlaybackSessionID, tt.startSec, false)
			must.NoErr(t, err, "createHLSSession")
			defer cleanupHLSSession(session)

			if session.actualStartReady != nil {
				t.Fatal("an exact start must not wait for a measurement")
			}
			if got := session.actualStartSec(); got != float64(tt.startSec) {
				t.Fatalf("actual start = %v, want %d", got, tt.startSec)
			}
			alongside, before := fake.SeekLandingCalls(), fake.SeekLandingWithAudioCalls()
			wantBefore := 0
			if tt.audio != nil {
				wantBefore = 1
			}
			must.Eq(t, "measurements before FFmpeg", len(before), wantBefore)
			if tt.audio != nil {
				must.Eq(t, "accurate seek", before[0].AccurateSeek, tt.startSec > 0)
			}
			must.Eq(t, "measurements alongside", len(alongside), 0)
			must.Eq(t, "unmeasured exact start skips pad", fake.Calls()[0].SkipStartPad, tt.audio != nil)
		})
	}
}

// createExplicitAudioResume starts a copy-video session at 1790 s whose audio
// is encoded to E-AC-3, the kind IglooTV asks for.
func createExplicitAudioResume(app *Application, ctx context.Context, movieID int64) (*HLSSession, error) {
	return createTestHLSSessionWithAudio(app, ctx, movieID, helpers.HLS_PROFILE_REMUX, testIntPtr(0),
		explicitAudioRequest(helpers.HLSAudioCodecEAC3, 6), testPlaybackSessionID, 1790, false)
}

// Explicit audio that begins well after the copied keyframe is padded back to
// it, so FFmpeg needs the landing in its arguments: the measurement runs
// first, and the session is created knowing its start. Audio that starts with
// the video gets no pad: an ordinary resume keeps the arguments it always had.
func TestStartHLSSession_ExplicitAudioCopyVideoMeasuresBeforeFFmpeg(t *testing.T) {
	tests := []struct {
		name            string
		streams         ffmpeg.SeekLandingStreams
		wantPadded      bool
		wantActualStart float64
	}{
		{
			name:            "audio that starts with the video is not padded",
			streams:         ffmpeg.SeekLandingStreams{VideoSec: 1780.195, AudioSec: 1780.222, HasAudio: true},
			wantActualStart: 1780.195,
		},
		{
			name:            "MP4 audio ahead of the keyframe is not padded",
			streams:         ffmpeg.SeekLandingStreams{VideoSec: 1787.746, AudioSec: 1787.691, HasAudio: true},
			wantActualStart: 1787.746,
		},
		{
			name:            "late audio is padded to the landing",
			streams:         ffmpeg.SeekLandingStreams{VideoSec: 1780.195, AudioSec: 1795, HasAudio: true},
			wantPadded:      true,
			wantActualStart: 1780.195,
		},
		{
			name:            "a 90 second delay keeps the measured start without padding",
			streams:         ffmpeg.SeekLandingStreams{VideoSec: 1780.195, AudioSec: 1870.195, HasAudio: true},
			wantActualStart: 1780.195,
		},
		{
			name:            "a landing past the start counts silence from the start",
			streams:         ffmpeg.SeekLandingStreams{VideoSec: 1790.04, AudioSec: 1808.02, HasAudio: true},
			wantActualStart: 1790,
		},
		{
			name:            "audio with no packet left is not padded",
			streams:         ffmpeg.SeekLandingStreams{VideoSec: 1780.195},
			wantActualStart: 1780.195,
		},
		{
			// FFmpeg is told the real landing; it caps the pad as the header is.
			name:            "a landing past the start reports the start",
			streams:         ffmpeg.SeekLandingStreams{VideoSec: 1790.04, AudioSec: 1800, HasAudio: true},
			wantPadded:      true,
			wantActualStart: 1790,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)}}
			runsAtMeasurement := -1
			measuredAudioStream := -1
			fake.seekLandingWithAudioFunc = func(_ context.Context, _ ffmpeg.SeekLandingParams, audioStreamIndex int) (ffmpeg.SeekLandingStreams, error) {
				runsAtMeasurement = len(fake.Calls())
				measuredAudioStream = audioStreamIndex
				return tt.streams, nil
			}
			app.FFmpeg = fake
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

			session, err := createExplicitAudioResume(app, context.Background(), movieID)
			must.NoErr(t, err, "createHLSSession")
			defer cleanupHLSSession(session)

			if runsAtMeasurement != 0 {
				t.Fatalf("FFmpeg runs when the landing was measured = %d, want 0", runsAtMeasurement)
			}
			runs := fake.Calls()
			if len(runs) != 1 {
				t.Fatalf("RunHLS calls = %d, want 1", len(runs))
			}
			if measuredAudioStream != runs[0].AudioStreamIndex {
				t.Fatalf("measured audio stream %d, want the session's stream %d", measuredAudioStream, runs[0].AudioStreamIndex)
			}
			padded := runs[0].SeekLandingSec != nil
			if padded != tt.wantPadded {
				t.Fatalf("RunHLS SeekLandingSec set = %t, want %t", padded, tt.wantPadded)
			}
			if padded && *runs[0].SeekLandingSec != tt.streams.VideoSec {
				t.Fatalf("RunHLS SeekLandingSec = %v, want the landing %v", *runs[0].SeekLandingSec, tt.streams.VideoSec)
			}
			if session.actualStartReady != nil {
				t.Fatal("a start measured before FFmpeg must not make the manifest wait")
			}
			if got := session.actualStartSec(); got != tt.wantActualStart {
				t.Fatalf("actual start = %v, want %v", got, tt.wantActualStart)
			}
			measured := fake.SeekLandingWithAudioCalls()
			want := ffmpeg.SeekLandingParams{
				SourcePath:       runs[0].SourcePath,
				VideoStreamIndex: runs[0].VideoStreamIndex,
				StartSec:         runs[0].StartSec,
			}
			if len(measured) != 1 || measured[0] != want {
				t.Fatalf("measurements before FFmpeg = %+v, want one of the session's own seek %+v", measured, want)
			}
			if calls := fake.SeekLandingCalls(); len(calls) != 0 {
				t.Fatalf("measurements alongside = %d, want 0", len(calls))
			}
		})
	}
}

// A measurement that fails, or outlasts hlsActualStartWait, must not hold the
// session back: FFmpeg starts unpadded and the start is measured alongside it,
// as it is without explicit audio.
func TestStartHLSSession_ExplicitAudioCopyVideoStartsUnpaddedWithoutALanding(t *testing.T) {
	tests := []struct {
		name          string
		wait          time.Duration
		beforeStart   func(ctx context.Context) (ffmpeg.SeekLandingStreams, error)
		wantEndedWith error
	}{
		{name: "a failed measurement", wait: hlsActualStartWait, beforeStart: func(context.Context) (ffmpeg.SeekLandingStreams, error) {
			return ffmpeg.SeekLandingStreams{}, errors.New("ffmpeg seek measurement failed")
		}},
		{name: "a measurement that outlasts the wait", wait: 50 * time.Millisecond, wantEndedWith: context.DeadlineExceeded, beforeStart: func(ctx context.Context) (ffmpeg.SeekLandingStreams, error) {
			<-ctx.Done()
			return ffmpeg.SeekLandingStreams{}, ctx.Err()
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			previousWait := hlsActualStartWait
			hlsActualStartWait = tt.wait
			t.Cleanup(func() { hlsActualStartWait = previousWait })

			app := setupTestApp(t)
			var endedWith error
			fake := &fakeFFmpeg{
				plans:           []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)},
				seekLandingFunc: returnSeekLanding(1780.195),
				seekLandingWithAudioFunc: func(ctx context.Context, _ ffmpeg.SeekLandingParams, _ int) (ffmpeg.SeekLandingStreams, error) {
					streams, err := tt.beforeStart(ctx)
					endedWith = ctx.Err()
					return streams, err
				},
			}
			app.FFmpeg = fake
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

			session, err := createExplicitAudioResume(app, context.Background(), movieID)
			must.NoErr(t, err, "createHLSSession")
			defer cleanupHLSSession(session)

			if !errors.Is(endedWith, tt.wantEndedWith) {
				t.Fatalf("measurement before FFmpeg ended with %v, want %v", endedWith, tt.wantEndedWith)
			}
			runs := fake.Calls()
			if len(runs) != 1 || runs[0].SeekLandingSec != nil {
				t.Fatalf("RunHLS calls = %+v, want one without a landing", runs)
			}
			awaitMeasurement(t, session)
			if got := session.actualStartSec(); got != 1780.195 {
				t.Fatalf("actual start = %v, want the landing measured alongside", got)
			}
			before, alongside := fake.SeekLandingWithAudioCalls(), fake.SeekLandingCalls()
			if len(before) != 1 || len(alongside) != 1 {
				t.Fatalf("measurements before FFmpeg = %d and alongside = %d, want 1 and 1", len(before), len(alongside))
			}
		})
	}
}

// An explicit-audio resume that could not be measured before FFmpeg runs
// unpadded, and late audio then leaves the first segment without a fragment.
// Only this first-segment failure can be explained by the missing pad.
// Later missing fragments and unsafe video still earn an unsafe verdict.
func TestStartHLSSession_ExplicitAudioResumeRemuxVerdicts(t *testing.T) {
	withoutFragment := func(index int) fakeFFmpegRunPlan {
		return fakeFFmpegRunPlan{WriteFiles: func(outDir string) error {
			err := fmp4testutil.WriteHLSFixture(outDir, safeRemuxFixture)
			if err != nil {
				return err
			}
			name := fmt.Sprintf("%s%d%s", helpers.HLS_SEGMENT_FILENAME_PREFIX, index, helpers.HLS_SEGMENT_FILENAME_SUFFIX)
			return os.WriteFile(filepath.Join(outDir, name), fmp4testutil.Box("free"), 0o644)
		}}
	}
	measured := func(context.Context, ffmpeg.SeekLandingParams, int) (ffmpeg.SeekLandingStreams, error) {
		return ffmpeg.SeekLandingStreams{VideoSec: 1780.195, AudioSec: 1780.222, HasAudio: true}, nil
	}
	tests := []struct {
		name        string
		remux       fakeFFmpegRunPlan
		beforeStart func(context.Context, ffmpeg.SeekLandingParams, int) (ffmpeg.SeekLandingStreams, error)
		wantVerdict bool
	}{
		{name: "unmeasured, first fragment missing: no verdict", remux: withoutFragment(0)},
		{name: "unmeasured, second fragment missing: stored", remux: withoutFragment(1), wantVerdict: true},
		{name: "unmeasured, unsafe video: stored", remux: hlsRunPlan(unsafeRemuxFixture), wantVerdict: true},
		{name: "measured, first fragment missing: stored", remux: withoutFragment(0), beforeStart: measured, wantVerdict: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			fake := &fakeFFmpeg{
				plans:                    []fakeFFmpegRunPlan{tt.remux, hlsRunPlan(transcodeFixture)},
				seekLandingFunc:          returnSeekLanding(1780.195),
				seekLandingWithAudioFunc: tt.beforeStart,
			}
			app.FFmpeg = fake
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

			session, err := createExplicitAudioResume(app, context.Background(), movieID)
			must.NoErr(t, err, "createHLSSession")
			defer cleanupHLSSession(session)
			if session.CopyVideo {
				t.Fatal("session CopyVideo = true, want the transcode fallback after a rejected preflight")
			}

			verdict, err := app.Queries.GetRemuxSafetyVerdict(context.Background(), database.GetRemuxSafetyVerdictParams{
				MovieID:     movieID,
				StreamIndex: 0,
			})
			if !tt.wantVerdict {
				if !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("GetRemuxSafetyVerdict = %+v, %v, want no verdict", verdict, err)
				}
				return
			}
			must.NoErr(t, err, "GetRemuxSafetyVerdict")
			if verdict.Safe {
				t.Fatal("stored verdict is safe, want unsafe")
			}
		})
	}
}

// measurementEnd runs a fake measurement until its context ends and records
// why, failing the test if nothing ends it: a measurement cut off only by its
// own deadline would otherwise look the same to the caller.
func measurementEnd(t *testing.T, ended *error) func(ctx context.Context) (ffmpeg.SeekLandingStreams, error) {
	return func(ctx context.Context) (ffmpeg.SeekLandingStreams, error) {
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			t.Error("nothing ended the measurement")
		}
		*ended = ctx.Err()
		return ffmpeg.SeekLandingStreams{}, ctx.Err()
	}
}

// Shutdown ends the measurement instead of waiting it out, and no FFmpeg is
// started once admission has closed.
func TestStartHLSSession_ShutdownDuringTheMeasurementStartsNothing(t *testing.T) {
	app := setupTestApp(t)
	var endedWith error
	waitForEnd := measurementEnd(t, &endedWith)
	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)}}
	fake.seekLandingWithAudioFunc = func(ctx context.Context, _ ffmpeg.SeekLandingParams, _ int) (ffmpeg.SeekLandingStreams, error) {
		go app.HLS.shutdown()
		return waitForEnd(ctx)
	}
	app.FFmpeg = fake
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

	session, err := createExplicitAudioResume(app, context.Background(), movieID)
	if !errors.Is(err, errHLSShuttingDown) {
		cleanupHLSSession(session)
		t.Fatalf("createHLSSession error = %v, want errHLSShuttingDown", err)
	}
	if !errors.Is(endedWith, context.Canceled) {
		t.Fatalf("measurement ended with %v, want shutdown to cancel it", endedWith)
	}
	if runs := fake.Calls(); len(runs) != 0 {
		t.Fatalf("RunHLS calls = %d, want 0", len(runs))
	}
	if calls := fake.SeekLandingCalls(); len(calls) != 0 {
		t.Fatalf("measurements alongside = %d, want 0", len(calls))
	}
}

// Nobody is left to play a session whose request ended during the
// measurement, so nothing is started and no session directory is left behind.
func TestStartHLSSession_RequestEndingDuringTheMeasurementStartsNothing(t *testing.T) {
	app := setupTestApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var endedWith error
	waitForEnd := measurementEnd(t, &endedWith)
	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)}}
	fake.seekLandingWithAudioFunc = func(measureCtx context.Context, _ ffmpeg.SeekLandingParams, _ int) (ffmpeg.SeekLandingStreams, error) {
		cancel()
		return waitForEnd(measureCtx)
	}
	app.FFmpeg = fake
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

	session, err := createExplicitAudioResume(app, ctx, movieID)
	if !errors.Is(err, context.Canceled) {
		cleanupHLSSession(session)
		t.Fatalf("createHLSSession error = %v, want context.Canceled", err)
	}
	if !errors.Is(endedWith, context.Canceled) {
		t.Fatalf("measurement ended with %v, want the request's end to cancel it", endedWith)
	}
	if runs := fake.Calls(); len(runs) != 0 {
		t.Fatalf("RunHLS calls = %d, want 0", len(runs))
	}
	left, err := filepath.Glob(filepath.Join(app.hlsTranscodeRoot(), "igloo-hls-*"))
	must.NoErr(t, err)
	if len(left) != 0 {
		t.Fatalf("session directories left behind: %v", left)
	}
}

// The measurement belongs to the session: a stop, a seek that supersedes it,
// or shutdown ends it, and app.Wait sees it finish.
func TestStartHLSSession_StopEndsTheMeasurement(t *testing.T) {
	app := setupTestApp(t)
	entered := make(chan struct{})
	app.FFmpeg = &fakeFFmpeg{
		plans: []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)},
		seekLandingFunc: func(ctx context.Context, _ ffmpeg.SeekLandingParams) (float64, error) {
			close(entered)
			<-ctx.Done()
			return 0, ctx.Err()
		},
	}
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

	session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_REMUX, testIntPtr(0), testPlaybackSessionID, 1790, false)
	must.NoErr(t, err, "createHLSSession")
	<-entered
	cleanupHLSSession(session)

	awaitMeasurement(t, session)
	app.Wait.Wait()
	if got := session.actualStartSec(); got != hlsUnknownActualStart {
		t.Fatalf("actual start = %v, want unknown after a stop", got)
	}
}

// heldSeekLanding holds a fake measurement until the test releases it. The
// measurement returns landing once released, or ctx's error when the session
// ends first; the release also runs at cleanup, so a failed assertion cannot
// leave the measurement blocking teardown.
func heldSeekLanding(t *testing.T) (func(ctx context.Context, landing float64) (float64, error), func()) {
	t.Helper()
	released := make(chan struct{})
	release := sync.OnceFunc(func() { close(released) })
	t.Cleanup(release)
	hold := func(ctx context.Context, landing float64) (float64, error) {
		select {
		case <-released:
			return landing, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return hold, release
}

func copyVideoManifestRequest(movieID int64) *http.Request {
	return httptest.NewRequest(http.MethodGet, fmt.Sprintf(
		"/api/movies/%d/hls/remux/playlist.m3u8?audio_track=0&playback_session=%s&start=1790",
		movieID, testPlaybackSessionID,
	), nil)
}

func TestHLSManifest_ActualStartUsesPlaybackTimeline(t *testing.T) {
	app := setupTestApp(t)
	fake := &fakeFFmpeg{
		plans:           []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)},
		seekLandingFunc: returnSeekLanding(10),
	}
	app.FFmpeg = fake
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, fmt.Sprintf(
		"/api/movies/%d/hls/remux/playlist.m3u8?audio_track=0&playback_session=%s&start=12",
		movieID, testPlaybackSessionID,
	), nil)
	authenticatedRouter(t, app, 42).ServeHTTP(recorder, request)

	must.Status(t, recorder, http.StatusOK)
	got := recorder.Header().Get(hlsActualStartHeader)
	if got != "10.000" {
		t.Fatalf("actual start header = %q, want 10.000", got)
	}
	calls := fake.SeekLandingCalls()
	if len(calls) != 1 || calls[0].StartSec != 12 {
		t.Fatalf("SeekLanding calls = %+v, want one measurement at start 12", calls)
	}
}

// IglooTV reads X-Igloo-Actual-Start from the first manifest only, so that
// response waits for the measurement rather than answering without it.
func TestHLSManifest_FirstResponseWaitsForTheActualStart(t *testing.T) {
	app := setupTestApp(t)
	entered := make(chan struct{})
	release, releaseMeasurement := heldSeekLanding(t)
	app.FFmpeg = &fakeFFmpeg{
		plans: []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)},
		seekLandingFunc: func(ctx context.Context, _ ffmpeg.SeekLandingParams) (float64, error) {
			close(entered)
			return release(ctx, 1780.195)
		},
	}
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	handler := authenticatedRouter(t, app, 42)

	recorder := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(recorder, copyVideoManifestRequest(movieID))
	}()

	<-entered
	select {
	case <-done:
		t.Fatalf("manifest answered before the measurement finished: %d %q",
			recorder.Code, recorder.Header().Get(hlsActualStartHeader))
	case <-time.After(100 * time.Millisecond):
	}
	releaseMeasurement()
	<-done

	must.Status(t, recorder, http.StatusOK)
	if got := recorder.Header().Get(hlsActualStartHeader); got != "1780.195" {
		t.Fatalf("actual start header = %q, want 1780.195", got)
	}
}

// A stuck measurement costs the manifest at most hlsActualStartWait; the
// response then goes out without the header, and a later one carries it.
func TestHLSManifest_ActualStartWaitIsBounded(t *testing.T) {
	previousWait := hlsActualStartWait
	hlsActualStartWait = 50 * time.Millisecond
	t.Cleanup(func() { hlsActualStartWait = previousWait })

	app := setupTestApp(t)
	release, releaseMeasurement := heldSeekLanding(t)
	app.FFmpeg = &fakeFFmpeg{
		plans: []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)},
		seekLandingFunc: func(ctx context.Context, _ ffmpeg.SeekLandingParams) (float64, error) {
			return release(ctx, 1780.195)
		},
	}
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	handler := authenticatedRouter(t, app, 42)

	first := httptest.NewRecorder()
	handler.ServeHTTP(first, copyVideoManifestRequest(movieID))
	must.Status(t, first, http.StatusOK)
	if got := first.Header().Get(hlsActualStartHeader); got != "" {
		t.Fatalf("actual start header = %q before the measurement finished, want none", got)
	}

	key := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID, StartSec: 1790}, 42)
	cached, found := app.HLS.sessions.Get(key)
	if !found {
		t.Fatalf("session %q was not cached", key)
	}
	session := cached.(*HLSSession)
	t.Cleanup(func() { cleanupHLSSession(session) })
	releaseMeasurement()
	awaitMeasurement(t, session)

	second := httptest.NewRecorder()
	handler.ServeHTTP(second, copyVideoManifestRequest(movieID))
	if got := second.Header().Get(hlsActualStartHeader); got != "1780.195" {
		t.Fatalf("later actual start header = %q, want 1780.195", got)
	}
}

func TestReachesPlayPosition(t *testing.T) {
	measuring := make(chan struct{})
	tests := []struct {
		name      string
		landedSec float64
		measuring chan struct{}
		durations []float64
		want      bool
	}{
		{"one segment ends before the position", 1790, nil, []float64{4}, false},
		{"the player would run dry before its next reload", 1790, nil, []float64{4, 4, 4}, false},
		{"covered until the next reload", 1790, nil, []float64{4, 4, 4, 4}, true},
		{"an early landing needs as much more", 1781.5, nil, []float64{4, 4, 4, 4}, false},
		{"covered from an early landing", 1781.5, nil, []float64{4, 4, 4, 4, 4, 4}, true},
		{"the longest segment sets the reload", 1790, nil, []float64{4, 10}, false},
		{"a failed measurement counts as on time", hlsUnknownActualStart, nil, []float64{4, 4, 4, 4}, true},
		{"a running measurement decides first", hlsUnknownActualStart, measuring, []float64{4, 4, 4, 4}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			session := &HLSSession{TempDir: t.TempDir(), StartSec: 1790, ActualStartSec: tt.landedSec, actualStartReady: tt.measuring}
			writeLiveHLSPlaylist(t, session.TempDir, tt.durations...)
			playlist, err := readLiveHLSPlaylist(session.TempDir)
			must.NoErr(t, err)
			must.Eq(t, "reaches", reachesPlayPosition(session, playlist, 10), tt.want)
		})
	}
}

type playPositionTest struct {
	app      *Application
	handler  http.Handler
	movieID  int64
	startSec int
	offset   string
}

// A remux from 1790 that lands at 1770, with an FFmpeg that keeps running past
// the four segments of four seconds it has published.
func newPlayPositionTest(t *testing.T) *playPositionTest {
	app := setupTestApp(t)
	running := hlsRunPlan(safeRemuxFixture)
	running.RunBinary = fakebin.Write(t, "ffmpeg", "exec sleep 30")
	app.FFmpeg = &fakeFFmpeg{
		plans:           []fakeFFmpegRunPlan{running},
		seekLandingFunc: returnSeekLanding(1770),
	}
	t.Cleanup(func() {
		for _, item := range app.HLS.sessions.Items() {
			cleanupHLSSession(item.Object.(*HLSSession))
		}
	})
	return &playPositionTest{app: app, handler: authenticatedRouter(t, app, 42), movieID: insertTestHLSMovieFixture(t, app, "h264", 1080), startSec: 1790, offset: "10"}
}

func (p *playPositionTest) fetch(ctx context.Context, query string) *httptest.ResponseRecorder {
	request := copyVideoManifestRequest(p.movieID).WithContext(ctx)
	start := fmt.Sprintf("start=%d", p.startSec)
	request.URL.RawQuery = strings.Replace(request.URL.RawQuery, "start=1790", start, 1) + query
	recorder := httptest.NewRecorder()
	p.handler.ServeHTTP(recorder, request)
	return recorder
}

// Grows the output to that many segments, each written before the playlist
// names it.
func (p *playPositionTest) publish(t *testing.T, session *HLSSession, segments int) {
	t.Helper()
	for i := safeRemuxFixture.Segments; i < segments; i++ {
		err := os.WriteFile(filepath.Join(session.TempDir, hlsSegmentFilename(i)), []byte("media"), 0o644)
		must.NoErr(t, err)
	}
	writeLiveHLSPlaylist(t, session.TempDir, uniformSegments(segments, 4)...)
}

// Requests the asset at the URL the manifest gives it.
func (p *playPositionTest) fetchAsset(manifest *httptest.ResponseRecorder, name string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	for line := range strings.Lines(manifest.Body.String()) {
		if strings.Contains(line, name) {
			p.handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, strings.TrimSpace(line), nil))
			return recorder
		}
	}
	recorder.WriteHeader(http.StatusNotFound)
	return recorder
}

func (p *playPositionTest) sessionKey() string {
	return HLSSessionKey(hlsRequestParams{Media: movieRef(p.movieID), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID, StartSec: p.startSec}, 42)
}

// Asks for a manifest that has to wait for its play position.
func (p *playPositionTest) fetchWaiting(ctx context.Context, t *testing.T) (*HLSSession, <-chan *httptest.ResponseRecorder) {
	t.Helper()
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() { answered <- p.fetch(ctx, "&play_offset="+p.offset) }()

	var session *HLSSession
	for giveUp := time.Now().Add(5 * time.Second); session == nil; time.Sleep(time.Millisecond) {
		cached, found := p.app.HLS.sessions.Get(p.sessionKey())
		if found {
			session = cached.(*HLSSession)
		} else if time.Now().After(giveUp) {
			t.Fatal("no session was created")
		}
	}

	select {
	case recorder := <-answered:
		t.Fatalf("manifest answered %d with %d segments, before the play position", recorder.Code, publishedSegments(recorder))
	case <-time.After(100 * time.Millisecond):
	}
	return session, answered
}

func publishedSegments(recorder *httptest.ResponseRecorder) int {
	return strings.Count(recorder.Body.String(), "#EXTINF:")
}

// A player told to start past the end of a live playlist starts at its end.
func TestHLSManifest_WaitsForThePlayPosition(t *testing.T) {
	for _, tt := range []struct {
		name, offset string
		// segments cover the position and one segment more.
		segments int
	}{
		{"past the requested start", "10", 9},
		{"at the requested start, which is past the landing", "0", 6},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := newPlayPositionTest(t)
			p.offset = tt.offset
			session, answered := p.fetchWaiting(t.Context(), t)
			published := time.Now()
			p.publish(t, session, tt.segments)

			first := <-answered
			firstTook := time.Since(published)
			reloaded := time.Now()
			reload := p.fetch(t.Context(), "&play_offset="+tt.offset)
			reloadTook := time.Since(reloaded)
			request := copyVideoManifestRequest(p.movieID)
			request.URL.RawQuery += "&play_offset=" + tt.offset
			documented := serveOpenAPIExchange(t, p.handler, "hlsManifest", request, http.StatusOK)
			for _, recorder := range []*httptest.ResponseRecorder{first, reload, documented} {
				must.Status(t, recorder, http.StatusOK)
				if strings.Contains(recorder.Body.String(), hlsPlayOffsetQueryParam) {
					t.Fatalf("the manifest's own URLs carry the play offset:\n%s", recorder.Body)
				}
				must.Eq(t, "segments", publishedSegments(recorder), tt.segments)
				must.Eq(t, "actual start", recorder.Header().Get(hlsActualStartHeader), "1770.000")
				for i := range tt.segments {
					must.Status(t, p.fetchAsset(recorder, hlsSegmentFilename(i)), http.StatusOK)
				}
			}
			if firstTook > hlsLivePlaylistWait/2 || reloadTook > helpers.HLS_SEGMENT_TIME_SEC*time.Second/2 {
				t.Fatalf("answered %v after the position was reached, and a reload in %v", firstTook, reloadTook)
			}
		})
	}
}

func TestHLSManifest_WritesNothingForAClientThatLeft(t *testing.T) {
	p := newPlayPositionTest(t)
	left, leave := context.WithCancel(t.Context())
	session, answered := p.fetchWaiting(left, t)
	// Held at its next poll, the wait finds the session stopped, not the
	// client gone.
	session.ExitMu.Lock()
	time.Sleep(4 * hlsSegmentPoll)
	session.ExpectedStop = true
	leave()
	session.ExitMu.Unlock()
	must.Eq(t, "written for the client that left", (<-answered).Body.String(), "")

	session.ExitMu.Lock()
	session.ExpectedStop = false
	session.ExitMu.Unlock()
	must.Eq(t, "written for a keepalive's client that left", p.fetch(left, "&keepalive=1").Body.String(), "")
}

func TestHLSManifest_RefusesAnInvalidPlayOffset(t *testing.T) {
	p := newPlayPositionTest(t)
	for _, invalid := range []string{"-1", "", "soon"} {
		must.Status(t, p.fetch(t.Context(), "&play_offset="+invalid), http.StatusBadRequest)
	}
}

// The landing says how much output the position takes, however late it is known.
func TestHLSManifest_WaitsForThePlayPositionOfASlowLanding(t *testing.T) {
	previousWait := hlsActualStartWait
	hlsActualStartWait = 10 * time.Millisecond
	t.Cleanup(func() { hlsActualStartWait = previousWait })
	p := newPlayPositionTest(t)
	hold, release := heldSeekLanding(t)
	p.app.FFmpeg.(*fakeFFmpeg).seekLandingFunc = func(ctx context.Context, _ ffmpeg.SeekLandingParams) (float64, error) {
		return hold(ctx, 1770)
	}

	session, answered := p.fetchWaiting(t.Context(), t)
	stillWaits := func() {
		t.Helper()
		select {
		case recorder := <-answered:
			t.Fatalf("manifest answered with %d segments, before the play position", publishedSegments(recorder))
		case <-time.After(4 * hlsSegmentPoll):
		}
	}
	// Enough from 1790, too little from 1770.
	p.publish(t, session, 5)
	stillWaits()
	release()
	awaitMeasurement(t, session)
	stillWaits()
	p.publish(t, session, 9)

	recorder := <-answered
	must.Eq(t, "segments", publishedSegments(recorder), 9)
	must.Eq(t, "actual start", recorder.Header().Get(hlsActualStartHeader), "1770.000")
}

func TestHLSManifest_WaitsAgainWhenTheFirstLoadGaveUp(t *testing.T) {
	p := newPlayPositionTest(t)
	loading, leave := context.WithCancel(t.Context())
	_, gone := p.fetchWaiting(loading, t)

	asked := time.Now()
	must.Status(t, p.fetch(t.Context(), "&play_offset=10&keepalive=1"), http.StatusOK)
	if waited := time.Since(asked); waited > hlsLivePlaylistWait/2 {
		t.Fatalf("the keepalive waited %v", waited)
	}
	leave()
	left := <-gone
	must.Eq(t, "written for the client that left", left.Body.String(), "")

	session, answered := p.fetchWaiting(t.Context(), t)
	p.publish(t, session, 9)
	must.Eq(t, "segments", publishedSegments(<-answered), 9)
}

// The player has started by then, so a reload takes what there is.
func TestHLSManifest_WaitsForThePlayPositionWhileTheSessionStarts(t *testing.T) {
	previousWait := hlsLivePlaylistWait
	t.Cleanup(func() { hlsLivePlaylistWait = previousWait })
	p := newPlayPositionTest(t)
	hlsLivePlaylistWait = time.Second

	session, answered := p.fetchWaiting(t.Context(), t)
	first := <-answered
	must.Status(t, first, http.StatusOK)
	if age := time.Since(session.StartedAt); age < hlsLivePlaylistWait || age > 2*hlsLivePlaylistWait {
		t.Fatalf("answered %v after the session started, want %v", age, hlsLivePlaylistWait)
	}

	asked := time.Now()
	reload := p.fetch(t.Context(), "&play_offset=10")
	if waited := time.Since(asked); waited > hlsLivePlaylistWait/2 {
		t.Fatalf("the reload waited %v", waited)
	}
	must.Status(t, reload, http.StatusOK)
	must.Eq(t, "segments of the reload", publishedSegments(reload), publishedSegments(first))
}

// A start within a client's rewind opens the title's beginning, whose first
// segment can end before the position too.
func TestHLSManifest_WaitsForThePlayPositionFromTheBeginning(t *testing.T) {
	p := newPlayPositionTest(t)
	p.startSec = 0
	p.offset = "18"
	session, answered := p.fetchWaiting(t.Context(), t)
	p.publish(t, session, 6)
	first := <-answered
	must.Status(t, first, http.StatusOK)
	must.Eq(t, "segments", publishedSegments(first), 6)
	must.Eq(t, "actual start", first.Header().Get(hlsActualStartHeader), "0.000")
}

func TestHLSManifest_AnswersAPlayFromTheBeginningAtItsFirstSegment(t *testing.T) {
	for _, query := range []string{"", "&play_offset=0"} {
		p := newPlayPositionTest(t)
		p.startSec = 0
		asked := time.Now()
		recorder := p.fetch(t.Context(), query)
		if waited := time.Since(asked); waited > hlsLivePlaylistWait/2 {
			t.Fatalf("the manifest waited %v with query %q", waited, query)
		}
		must.Status(t, recorder, http.StatusOK)
	}
}

// The answer carries no start, so it does not wait for one.
func TestHLSManifest_FailsWithoutWaitingForTheActualStart(t *testing.T) {
	p := newPlayPositionTest(t)
	failing := &HLSSession{Media: movieRef(p.movieID), OwnerUserID: 42, TempDir: t.TempDir(), CopyVideo: true, actualStartReady: make(chan struct{})}
	p.app.HLS.sessions.Set(p.sessionKey(), failing, hlsPersonalSessionTTL/2)
	expiration := func() int64 { return p.app.HLS.sessions.Items()[p.sessionKey()].Expiration }
	seeded := expiration()

	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() { answered <- p.fetch(t.Context(), "") }()
	// The request extends the session it found.
	for giveUp := time.Now().Add(5 * time.Second); expiration() == seeded; time.Sleep(time.Millisecond) {
		if time.Now().After(giveUp) {
			t.Fatal("the request did not find the session")
		}
	}
	failing.ExitMu.Lock()
	failing.Exited = true
	failing.ExitErr = errors.New("exit status 1")
	failing.ExitMu.Unlock()

	select {
	case recorder := <-answered:
		must.Status(t, recorder, http.StatusInternalServerError)
	case <-time.After(hlsActualStartWait / 2):
		t.Fatal("the failure waited for the actual start")
	}
}

func TestAwaitPlayPosition_StopsWaiting(t *testing.T) {
	const early = "#EXTINF:4,\nsegment_0.m4s\n"
	const reached = early + "#EXTINF:10,\nsegment_1.m4s\n#EXTINF:10,\nsegment_2.m4s\n"
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	started := time.Now()
	tests := []struct {
		name     string
		ctx      context.Context
		session  *HLSSession
		playlist string
		want     string
		wantErr  error
	}{
		{"when the request is gone", canceled, &HLSSession{StartedAt: started}, early, "", context.Canceled},
		{"when FFmpeg has finished", t.Context(), &HLSSession{StartedAt: started, Exited: true, FinalPlaylist: reached}, early, rewritePlaylistURLs(reached, "/", "?a"), nil},
		{"when FFmpeg failed with enough output", t.Context(), &HLSSession{StartedAt: started, Exited: true, ExitErr: errors.New("exit status 1")}, reached, "", errHLSSessionFailed},
		{"when the session was stopped and its FFmpeg still runs", t.Context(), &HLSSession{StartedAt: started, ExpectedStop: true}, early, "", errHLSSessionNotFound},
		{"when the playlist reaches it already", t.Context(), &HLSSession{StartedAt: started}, reached, reached, nil},
		{"when the session is past its start", t.Context(), &HLSSession{StartedAt: started.Add(-hlsLivePlaylistWait)}, early, early, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.session.TempDir = t.TempDir()
			playlist, err := awaitPlayPosition(tt.ctx, tt.session, tt.playlist, 10, "/", "?a")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			must.Eq(t, "playlist", playlist, tt.want)
			if time.Since(started) > hlsLivePlaylistWait/2 {
				t.Fatal("waited for the deadline")
			}
		})
	}
}

func TestAwaitPlayPosition_AnswersWithWhatItHasWhenTheOutputCannotBeRead(t *testing.T) {
	const early = "#EXTINF:4,\nsegment_0.m4s\n"
	session := &HLSSession{TempDir: t.TempDir(), StartedAt: time.Now().Add(4*hlsSegmentPoll - hlsLivePlaylistWait)}

	asked := time.Now()
	playlist, err := awaitPlayPosition(t.Context(), session, early, 10, "/", "?a")
	must.NoErr(t, err)
	must.Eq(t, "playlist", playlist, early)
	if waited := time.Since(asked); waited < 2*hlsSegmentPoll || waited > hlsLivePlaylistWait/2 {
		t.Fatalf("answered after %v", waited)
	}
}

func TestExplicitAudioResumeRetry(t *testing.T) {
	invalid := hlsRunPlan(fmp4testutil.Fixture{SafeVideo: true, Segments: 4})
	for _, tc := range []struct {
		name            string
		audio           float64
		retry, fallback bool
	}{
		{"valid retry", 1782, true, false},
		{"invalid retry", 1782, true, true},
		{"already padded", 1785, false, true},
		{"over budget", 1870, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := setupTestApp(t)
			fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{invalid}, seekLandingWithAudioFunc: func(context.Context, ffmpeg.SeekLandingParams, int) (ffmpeg.SeekLandingStreams, error) {
				return ffmpeg.SeekLandingStreams{VideoSec: 1780, AudioSec: tc.audio, HasAudio: true}, nil
			}}
			app.FFmpeg = fake
			if tc.retry {
				next := hlsRunPlan(safeRemuxFixture)
				if tc.fallback {
					next = invalid
				}
				fake.plans = append(fake.plans, next)
			}
			if tc.fallback {
				fake.plans = append(fake.plans, hlsRunPlan(transcodeFixture))
			}
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
			session, err := createExplicitAudioResume(app, t.Context(), movieID)
			must.NoErr(t, err)
			defer cleanupHLSSession(session)
			must.Eq(t, "copy video", session.CopyVideo, !tc.fallback)
			probes := fake.SeekLandingWithAudioCalls()
			if tc.fallback {
				must.Eq(t, "measurements", len(probes), 2)
				must.Eq(t, "accurate fallback measurement", probes[1].AccurateSeek, true)
			} else {
				must.Eq(t, "measurements", len(probes), 1)
			}
			must.Eq(t, "copy measurement", probes[0].AccurateSeek, false)
			calls := fake.Calls()
			must.Eq(t, "attempts", len(calls), len(fake.plans))
			if tc.retry {
				if calls[0].SeekLandingSec != nil || calls[1].SeekLandingSec == nil {
					t.Fatal("expected one plain and one padded attempt")
				}
				must.Eq(t, "retry landing", *calls[1].SeekLandingSec, 1780)
				must.Eq(t, "retry profile", calls[1].Profile, helpers.HLS_PROFILE_REMUX)
			}
			for _, call := range calls[:len(calls)-1] {
				_, err := os.Stat(call.OutDir)
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("provisional directory remains: %v", err)
				}
			}
			verdict, err := app.Queries.GetRemuxSafetyVerdict(t.Context(), database.GetRemuxSafetyVerdictParams{MovieID: movieID, StreamIndex: 0})
			if tc.fallback {
				must.Eq(t, "fallback skips excessive silence", calls[len(calls)-1].SkipStartPad, tc.audio > 1808)
				if !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("stored a provisional verdict: %+v, %v", verdict, err)
				}
			} else {
				must.NoErr(t, err)
				must.Eq(t, "safe verdict", verdict.Safe, true)
			}
		})
	}
}

func TestDolbyInitRetryStopsWithRequest(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
	}{
		{"client left", context.Canceled},
		{"new seek", errHLSWindowSuperseded},
		{"shutdown", errHLSShuttingDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := setupTestApp(t)
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
			started := make(chan struct{}, 1)
			fake := &fakeFFmpeg{
				plans: []fakeFFmpegRunPlan{
					hlsRunPlan(fmp4testutil.Fixture{SafeVideo: true, Segments: 1}),
					{Started: started, RunBinary: fakebin.Write(t, "ffmpeg", "exec sleep 30")},
				},
				seekLandingWithAudioFunc: func(context.Context, ffmpeg.SeekLandingParams, int) (ffmpeg.SeekLandingStreams, error) {
					return ffmpeg.SeekLandingStreams{VideoSec: 1780, AudioSec: 1782, HasAudio: true}, nil
				},
			}
			app.FFmpeg = fake
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			result := make(chan error, 1)
			go func() {
				session, err := createExplicitAudioResume(app, ctx, movieID)
				cleanupHLSSession(session)
				result <- err
			}()
			select {
			case <-started:
			case err := <-result:
				t.Fatalf("no retry: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("retry did not start")
			}
			if tc.cause == errHLSShuttingDown {
				app.HLS.beginShutdown()
			} else {
				cancel(tc.cause)
			}
			select {
			case err := <-result:
				if !errors.Is(err, tc.cause) {
					t.Fatalf("retry returned %v, want %v", err, tc.cause)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("retry did not stop")
			}
			calls := assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_REMUX, helpers.HLS_PROFILE_REMUX)
			for _, call := range calls {
				_, err := os.Stat(call.OutDir)
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("stopped attempt left output: %v", err)
				}
			}
		})
	}
}

func TestDolbyFallbackRemeasuresAfterTimeout(t *testing.T) {
	previousWait := hlsActualStartWait
	hlsActualStartWait = 50 * time.Millisecond
	t.Cleanup(func() { hlsActualStartWait = previousWait })
	app := setupTestApp(t)
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	attempts := 0
	fake := &fakeFFmpeg{
		plans: []fakeFFmpegRunPlan{
			hlsRunPlan(fmp4testutil.Fixture{SafeVideo: true, Segments: 1}),
			hlsRunPlan(transcodeFixture),
		},
		seekLandingWithAudioFunc: func(ctx context.Context, _ ffmpeg.SeekLandingParams, _ int) (ffmpeg.SeekLandingStreams, error) {
			attempts++
			if attempts == 1 {
				<-ctx.Done()
				return ffmpeg.SeekLandingStreams{}, ctx.Err()
			}
			return ffmpeg.SeekLandingStreams{VideoSec: 1789, AudioSec: 1798, HasAudio: true}, nil
		},
	}
	app.FFmpeg = fake
	session, err := createExplicitAudioResume(app, t.Context(), movieID)
	must.NoErr(t, err)
	defer cleanupHLSSession(session)
	calls := assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_REMUX, helpers.HLS_PROFILE_1080P_4MBPS)
	must.Eq(t, "measurement attempts", attempts, 2)
	must.Eq(t, "initial pad", calls[0].SeekLandingSec, nil)
	must.Eq(t, "fallback skips pad", calls[1].SkipStartPad, false)
	must.Eq(t, "fallback start", session.actualStartSec(), 1790)
}

func TestDolbyFallbackCannotPadFromDiscardedAudio(t *testing.T) {
	app := setupTestApp(t)
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	fake := &fakeFFmpeg{
		plans: []fakeFFmpegRunPlan{hlsRunPlan(unsafeRemuxFixture), hlsRunPlan(transcodeFixture)},
		seekLandingWithAudioFunc: func(_ context.Context, p ffmpeg.SeekLandingParams, _ int) (ffmpeg.SeekLandingStreams, error) {
			// Copy starts before the hole. At 1790 the next audio is past the horizon.
			return ffmpeg.SeekLandingStreams{VideoSec: 1788, AudioSec: 1788, HasAudio: !p.AccurateSeek}, nil
		},
	}
	app.FFmpeg = fake
	session, err := createExplicitAudioResume(app, t.Context(), movieID)
	must.NoErr(t, err)
	defer cleanupHLSSession(session)
	calls := assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_REMUX, helpers.HLS_PROFILE_1080P_4MBPS)
	must.Eq(t, "fallback skips pad", calls[1].SkipStartPad, true)
}
