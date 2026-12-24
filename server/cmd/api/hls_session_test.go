package main

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/fakebin"
	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/ffmpeg/fmp4testutil"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

func TestHLSSessionKey(t *testing.T) {
	audioTrack := 2
	tests := []struct {
		name         string
		audioProfile *helpers.HLSAudioProfileRequest
		wantMode     string
	}{
		{name: "legacy", wantMode: "legacy"},
		{
			name:         "explicit ac3 stereo",
			audioProfile: &helpers.HLSAudioProfileRequest{Codec: helpers.HLSAudioCodecAC3, MaxChannels: 2},
			wantMode:     "explicit:ac3:2",
		},
		{
			name:         "explicit ac3 surround",
			audioProfile: &helpers.HLSAudioProfileRequest{Codec: helpers.HLSAudioCodecAC3, MaxChannels: 6},
			wantMode:     "explicit:ac3:6",
		},
		{
			name:         "explicit eac3 stereo",
			audioProfile: &helpers.HLSAudioProfileRequest{Codec: helpers.HLSAudioCodecEAC3, MaxChannels: 2},
			wantMode:     "explicit:eac3:2",
		},
		{
			name:         "explicit eac3 surround",
			audioProfile: &helpers.HLSAudioProfileRequest{Codec: helpers.HLSAudioCodecEAC3, MaxChannels: 6},
			wantMode:     "explicit:eac3:6",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key := HLSSessionKey(hlsRequestParams{Media: movieRef(123), Profile: "720p_3mbps", AudioTrack: &audioTrack, AudioProfile: tt.audioProfile, PlaybackSession: testPlaybackSessionID, StartSec: 40}, 456)
			want := "user:456:movie:123:720p_3mbps:audio:2:" + tt.wantMode + ":video:h264:session:" + testPlaybackSessionID + ":start:40"
			if key != want {
				t.Errorf("HLSSessionKey = %q, want %q", key, want)
			}
		})
	}

	baseParams := hlsRequestParams{Media: movieRef(123), Profile: "720p_3mbps", AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID, StartSec: 40}
	base := HLSSessionKey(baseParams, 456)
	vary := func(change func(*hlsRequestParams)) string {
		params := baseParams
		change(&params)
		return HLSSessionKey(params, 456)
	}
	otherAudioTrack := 3
	variants := map[string]string{
		"owner":            HLSSessionKey(baseParams, 457),
		"movie":            vary(func(p *hlsRequestParams) { p.Media = movieRef(124) }),
		"profile":          vary(func(p *hlsRequestParams) { p.Profile = "1080p_8mbps" }),
		"audio track":      vary(func(p *hlsRequestParams) { p.AudioTrack = &otherAudioTrack }),
		"audio mode":       vary(func(p *hlsRequestParams) { p.AudioProfile = explicitAudioRequest(helpers.HLSAudioCodecAC3, 6) }),
		"playback session": vary(func(p *hlsRequestParams) { p.PlaybackSession = testOtherPlaybackSessionID }),
		"start":            vary(func(p *hlsRequestParams) { p.StartSec = 41 }),
		"media kind":       vary(func(p *hlsRequestParams) { p.Media = episodeRef(123) }),
		"video codecs":     vary(func(p *hlsRequestParams) { p.VideoCodecs = helpers.HLSVideoCodecs{HEVC: true} }),
	}
	for dimension, key := range variants {
		if key == base {
			t.Errorf("changing %s did not change the HLS session key", dimension)
		}
	}
	if !strings.Contains(variants["media kind"], ":episode:123:") {
		t.Errorf("episode key %q does not name its media kind", variants["media kind"])
	}

	// Room sessions share the cache, so their keys live in their own namespace.
	roomKey := roomHLSSessionKey(123)
	if roomKey == base || !strings.HasPrefix(roomKey, "room:") || strings.HasPrefix(base, "room:") {
		t.Errorf("room key %q is not distinct from personal key %q", roomKey, base)
	}
}

// Static refusals never reach a preflight; TestDecideHLSPlayback_Profiles covers them.
func TestCreateHLSSession_RemuxOrTranscode(t *testing.T) {
	tests := []struct {
		name         string
		plans        []fakeFFmpegRunPlan
		startSec     int
		wantProfiles []string
	}{
		{
			name:         "RemuxSafeStaysOnRemux",
			plans:        []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)},
			wantProfiles: []string{helpers.HLS_PROFILE_REMUX},
		},
		{
			name:         "RemuxUnsafeFallsBackToBestFitTranscode",
			plans:        []fakeFFmpegRunPlan{hlsRunPlan(unsafeRemuxFixture), hlsRunPlan(transcodeFixture)},
			startSec:     87,
			wantProfiles: []string{helpers.HLS_PROFILE_REMUX, helpers.HLS_PROFILE_1080P_4MBPS},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			fake := &fakeFFmpeg{plans: tt.plans}
			app.FFmpeg = fake

			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

			session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_REMUX, testIntPtr(0), testPlaybackSessionID, tt.startSec, false)
			must.NoErr(t, err, "createHLSSession returned error")
			defer cleanupHLSSession(session)

			calls := assertRunHLSProfiles(t, fake, tt.wantProfiles...)
			last := calls[len(calls)-1]
			must.Eq(t, "CopyVideo", session.CopyVideo, last.Profile == helpers.HLS_PROFILE_REMUX)
			must.Eq(t, "StartSec", session.StartSec, float64(tt.startSec))
			must.Eq(t, "RunHLS StartSec", last.StartSec, float64(tt.startSec))
			must.Eq(t, "RunHLS SourceFrameRate", last.SourceFrameRate, 23.976)
		})
	}
}

func TestCreateHLSSession_PassesTheDecisionToFFmpeg(t *testing.T) {
	nvencProbeFailed := &ffmpeg.Capabilities{
		Probed:   true,
		Encoders: map[string]bool{"h264_nvenc": true, "aac": true},
	}

	tests := []struct {
		name            string
		codec           string
		height          int64
		videoUpdate     string
		clearAACProfile bool
		device          string
		capabilities    *ffmpeg.Capabilities
		profile         string
		wantProfile     string
		wantDevice      string
		uploadMbps      float64
		wantPool        hlsTranscodePool
		wantDeinterlace bool
		wantBT601       bool
		wantTonemap     bool
		wantCopyAudio   bool
	}{
		{
			name:            "interlaced remux falls back with deinterlace",
			codec:           "h264",
			height:          1080,
			videoUpdate:     `UPDATE video_streams SET field_order = 'tt' WHERE movie_id = ?`,
			profile:         helpers.HLS_PROFILE_REMUX,
			wantProfile:     helpers.HLS_PROFILE_1080P_4MBPS,
			wantDevice:      helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
			wantDeinterlace: true,
			wantCopyAudio:   true,
		},
		{
			name:          "SD transcode converts BT.601",
			codec:         "h264",
			height:        480,
			videoUpdate:   `UPDATE video_streams SET width = 720 WHERE movie_id = ?`,
			profile:       helpers.HLS_PROFILE_720P_3MBPS,
			wantProfile:   helpers.HLS_PROFILE_720P_3MBPS,
			wantDevice:    helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
			wantBT601:     true,
			wantCopyAudio: true,
		},
		{
			name:          "HDR HEVC remux falls back to a tone-mapped transcode capped for the CPU",
			codec:         "hevc",
			height:        2160,
			videoUpdate:   `UPDATE video_streams SET color_transfer = 'smpte2084' WHERE movie_id = ?`,
			profile:       helpers.HLS_PROFILE_REMUX,
			wantProfile:   helpers.HLS_PROFILE_1080P_8MBPS,
			wantDevice:    helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
			wantTonemap:   true,
			wantCopyAudio: true,
		},
		{
			name:            "AAC of unknown profile is encoded",
			codec:           "h264",
			height:          1080,
			clearAACProfile: true,
			profile:         helpers.HLS_PROFILE_720P_3MBPS,
			wantProfile:     helpers.HLS_PROFILE_720P_3MBPS,
			wantDevice:      helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
		},
		{
			name:          "an NVIDIA setting whose runtime probe failed encodes on the CPU",
			codec:         "h264",
			height:        1080,
			device:        helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA,
			capabilities:  nvencProbeFailed,
			profile:       helpers.HLS_PROFILE_720P_3MBPS,
			wantProfile:   helpers.HLS_PROFILE_720P_3MBPS,
			wantDevice:    helpers.HARDWARE_ACCELERATION_DEVICE_CPU,
			wantCopyAudio: true,
		},
		{
			name:          "a remux fallback fits the stored server upload",
			codec:         "hevc",
			height:        2160,
			device:        helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA,
			capabilities:  &ffmpeg.Capabilities{Probed: true, Encoders: map[string]bool{"h264_nvenc": true, "aac": true}, H264NVENCRuntimeUsable: true},
			uploadMbps:    6,
			profile:       helpers.HLS_PROFILE_REMUX,
			wantProfile:   helpers.HLS_PROFILE_1080P_4MBPS,
			wantDevice:    helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA,
			wantPool:      hlsTranscodePoolHardware,
			wantCopyAudio: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			if tt.device != "" {
				seedServerPlaybackSettings(t, app, tt.device, tt.uploadMbps)
			}
			fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(transcodeFixture)}, capabilities: tt.capabilities}
			app.FFmpeg = fake

			movieID := insertTestHLSMovieFixture(t, app, tt.codec, tt.height)
			if tt.videoUpdate != "" {
				_, err := app.DB.Exec(tt.videoUpdate, movieID)
				must.NoErr(t, err, "update video stream")
			}
			if tt.clearAACProfile {
				_, err := app.DB.Exec(`UPDATE audio_streams SET codec_profile = NULL WHERE movie_id = ?`, movieID)
				must.NoErr(t, err, "clear codec_profile")
			}

			session, err := createTestHLSSession(app, context.Background(), movieID, tt.profile, testIntPtr(0), testPlaybackSessionID, 0, false)
			must.NoErr(t, err, "createHLSSession returned error")
			defer cleanupHLSSession(session)

			call := assertRunHLSProfiles(t, fake, tt.wantProfile)[0]
			must.Eq(t, "session EffectiveProfile", session.EffectiveProfile, tt.wantProfile)
			must.Eq(t, "RunHLS Device", call.Device, tt.wantDevice)
			wantPool := tt.wantPool
			if wantPool == hlsTranscodePoolNone {
				wantPool = hlsTranscodePoolCPU
			}
			must.Eq(t, "session TranscodePool", session.TranscodePool, wantPool)
			// Every encoder Igloo uses forces IDR frames at segment boundaries.
			must.Eq(t, "session IndependentSegments", session.IndependentSegments, true)
			must.Eq(t, "RunHLS Deinterlace", call.Deinterlace, tt.wantDeinterlace)
			must.Eq(t, "RunHLS ConvertBT601", call.ConvertBT601, tt.wantBT601)
			must.Eq(t, "RunHLS TonemapHDR", call.TonemapHDR, tt.wantTonemap)
			must.Eq(t, "RunHLS CopyAudio", call.CopyAudio, tt.wantCopyAudio)
		})
	}
}

func TestCreateHLSSession_RemuxPreflightFailureDoesNotCacheUnsafe(t *testing.T) {
	app := setupTestApp(t)

	fake := &fakeFFmpeg{
		plans: []fakeFFmpegRunPlan{
			{
				ExitErr: errors.New("ffmpeg exited before writing remux preflight output"),
			},
			hlsRunPlan(transcodeFixture),
			hlsRunPlan(safeRemuxFixture),
		},
	}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

	firstSession, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_REMUX, testIntPtr(0), testPlaybackSessionID, 0, false)
	must.NoErr(t, err, "first createHLSSession returned error")
	defer cleanupHLSSession(firstSession)

	if firstSession.CopyVideo {
		t.Fatal("first session CopyVideo = true, want false after preflight fallback")
	}

	// The transient failure must leave no persisted verdict behind.
	_, err = app.Queries.GetRemuxSafetyVerdict(context.Background(), database.GetRemuxSafetyVerdictParams{
		MovieID:     movieID,
		StreamIndex: 0,
	})
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetRemuxSafetyVerdict error = %v, want sql.ErrNoRows after a transient preflight failure", err)
	}

	secondSession, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_REMUX, testIntPtr(0), testPlaybackSessionID, 0, false)
	must.NoErr(t, err, "second createHLSSession returned error")
	defer cleanupHLSSession(secondSession)

	if !secondSession.CopyVideo {
		t.Fatal("second session CopyVideo = false, want true after retrying remux")
	}

	assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_REMUX, helpers.HLS_PROFILE_1080P_4MBPS, helpers.HLS_PROFILE_REMUX)
}

// A verdict must outlive the process: before persistence, every server restart
// re-paid the multi-second remux preflight for every file (audit H6). After
// the restart FFmpeg writes one segment, which is not enough to pass
// preflight, so a server that still ran it would fall back to a transcode.
func TestCreateHLSSession_VerdictSurvivesRestart(t *testing.T) {
	tests := []struct {
		name        string
		plans       []fakeFFmpegRunPlan
		wantProfile string
	}{
		{
			name:        "UnsafeVerdictSurvivesRestart",
			plans:       []fakeFFmpegRunPlan{hlsRunPlan(unsafeRemuxFixture), hlsRunPlan(transcodeFixture)},
			wantProfile: helpers.HLS_PROFILE_1080P_4MBPS,
		},
		{
			name:        "SafeVerdictSurvivesRestart",
			plans:       []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)},
			wantProfile: helpers.HLS_PROFILE_REMUX,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			app.FFmpeg = &fakeFFmpeg{plans: tt.plans}
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

			firstSession, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_REMUX, testIntPtr(0), testPlaybackSessionID, 0, false)
			must.NoErr(t, err, "createHLSSession returned error")
			defer cleanupHLSSession(firstSession)

			restarted := restartTestApp(t, app)
			restartedFake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(transcodeFixture)}}
			restarted.FFmpeg = restartedFake

			session, err := createTestHLSSession(restarted, context.Background(), movieID, helpers.HLS_PROFILE_REMUX, testIntPtr(0), testPlaybackSessionID, 0, false)
			must.NoErr(t, err, "createHLSSession after restart returned error")
			defer cleanupHLSSession(session)

			calls := assertRunHLSProfiles(t, restartedFake, tt.wantProfile)
			must.Eq(t, "CopyVideo", session.CopyVideo, calls[0].Profile == helpers.HLS_PROFILE_REMUX)
		})
	}
}

// Each session draws from exactly one pool, decided by what it does with
// video: copied video holds nothing, whatever the audio needs, and an encode
// takes the CPU or hardware pool by its effective encoder. Both pools start
// full here so the test can show which one the session was waiting on.
func TestCreateHLSSession_TranscodeLimiterParticipation(t *testing.T) {
	tests := []struct {
		name         string
		profile      string
		videoOnly    bool
		audioCodec   string
		audioProfile any
		request      *helpers.HLSAudioProfileRequest
		device       string
		wantPool     hlsTranscodePool
	}{
		{name: "copy-only remux", profile: helpers.HLS_PROFILE_REMUX, audioCodec: "aac", audioProfile: "LC"},
		{name: "video-only remux", profile: helpers.HLS_PROFILE_REMUX, videoOnly: true},
		{name: "legacy audio encode", profile: helpers.HLS_PROFILE_REMUX, audioCodec: "dts"},
		{name: "explicit AC-3 encode", profile: helpers.HLS_PROFILE_REMUX, audioCodec: "aac", audioProfile: "LC", request: explicitAudioRequest(helpers.HLSAudioCodecAC3, 6)},
		{name: "explicit E-AC-3 encode", profile: helpers.HLS_PROFILE_REMUX, audioCodec: "aac", audioProfile: "LC", request: explicitAudioRequest(helpers.HLSAudioCodecEAC3, 6)},
		{name: "video encode on the CPU", profile: helpers.HLS_PROFILE_720P_3MBPS, audioCodec: "aac", audioProfile: "LC", wantPool: hlsTranscodePoolCPU},
		{name: "video encode on hardware", profile: helpers.HLS_PROFILE_720P_3MBPS, audioCodec: "aac", audioProfile: "LC", device: helpers.HARDWARE_ACCELERATION_DEVICE_NVIDIA, wantPool: hlsTranscodePoolHardware},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			fixture := safeRemuxFixture
			if tt.request != nil {
				fixture.AudioCodec = tt.request.Codec
			}
			fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(fixture)}}
			app.FFmpeg = fake
			if tt.device != "" {
				// The fake FFmpeg reports unprobed capabilities, which ResolveHLSDevice
				// trusts, so the configured device is also the effective one.
				current := *app.CurrentSettings()
				current.HardwareAccelerationDevice = sql.NullString{String: tt.device, Valid: true}
				app.SetSettings(&current)
			}

			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
			audioTrack := testIntPtr(0)
			if tt.videoOnly {
				_, err := app.DB.Exec(`DELETE FROM audio_streams WHERE movie_id = ?`, movieID)
				must.NoErr(t, err, "delete audio streams")
				audioTrack = nil
			} else {
				setTestHLSAudioStream(t, app, movieID, tt.audioCodec, tt.audioProfile, 6, "5.1(side)")
			}

			app.HLS.cpuLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, 1)
			app.HLS.hwLimiter = newHLSTranscodeLimiter(hlsTranscodePoolHardware, 1)
			releaseCPU := holdHLSTranscodePermit(t, app, hlsTranscodePoolCPU)
			releaseHW := holdHLSTranscodePermit(t, app, hlsTranscodePoolHardware)

			create := func() (*HLSSession, error) {
				return createTestHLSSessionWithAudio(
					app, context.Background(), movieID, tt.profile, audioTrack,
					tt.request, testPlaybackSessionID, 0, false,
				)
			}

			session, err := create()
			if tt.wantPool == hlsTranscodePoolNone {
				must.NoErr(t, err, "createHLSSession with both pools full")
				defer cleanupHLSSession(session)
				if session.TranscodePool != hlsTranscodePoolNone {
					t.Fatalf("TranscodePool = %s, want none", session.TranscodePool)
				}
				return
			}

			var capacityErr *hlsTranscodeCapacityError
			if !errors.As(err, &capacityErr) {
				t.Fatalf("error = %v, want hlsTranscodeCapacityError", err)
			}
			must.Eq(t, "capacity error pool", capacityErr.Pool, tt.wantPool)
			if fake.CallCount() != 0 {
				t.Fatalf("RunHLS call count = %d, want 0", fake.CallCount())
			}

			// A permit in the other pool is no use to this session.
			releaseOwn := releaseCPU
			releaseOther := releaseHW
			if tt.wantPool == hlsTranscodePoolHardware {
				releaseOwn, releaseOther = releaseHW, releaseCPU
			}
			releaseOther()
			_, err = create()
			if !errors.As(err, &capacityErr) {
				t.Fatalf("error after freeing the other pool = %v, want the session still refused", err)
			}

			releaseOwn()
			session, err = create()
			must.NoErr(t, err, "createHLSSession after freeing its pool")
			defer cleanupHLSSession(session)
			must.Eq(t, "TranscodePool", session.TranscodePool, tt.wantPool)
			if tt.device != "" {
				calls := fake.Calls()
				if calls[0].Device != tt.device {
					t.Fatalf("RunHLS Device = %q, want %q", calls[0].Device, tt.device)
				}
			}
		})
	}
}

func TestLoadHLSSourceForSession_RejectsNegativeStart(t *testing.T) {
	app := setupTestApp(t)

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

	_, _, err := app.loadHLSSourceForSession(context.Background(), movieRef(movieID), -1)
	if err == nil {
		t.Fatal("loadHLSSourceForSession error = nil, want a rejection")
	}
	if !strings.Contains(err.Error(), "outside media duration") {
		t.Fatalf("error = %v, want it to mention the duration bound", err)
	}
}

// The playlist rate must never exceed the real frame rate: HLSSegmentCount
// survives an underestimate but an overestimate re-advertises the phantom
// final segment.
func TestHLSPlaylistFrameRate(t *testing.T) {
	tests := []struct {
		name         string
		frameRate    float64
		avgFrameRate sql.NullString
		want         float64
	}{
		{name: "matching rates keep the nominal rate", frameRate: 24, avgFrameRate: sql.NullString{String: "24/1", Valid: true}, want: 24},
		{name: "inflated nominal rate yields the average", frameRate: 1000, avgFrameRate: sql.NullString{String: "24000/1001", Valid: true}, want: 24000.0 / 1001.0},
		{name: "inflated average rate yields the nominal", frameRate: 25, avgFrameRate: sql.NullString{String: "50/1", Valid: true}, want: 25},
		{name: "unset average keeps the nominal rate", frameRate: 23.976, avgFrameRate: sql.NullString{}, want: 23.976},
		{name: "unparseable average keeps the nominal rate", frameRate: 23.976, avgFrameRate: sql.NullString{String: "garbage", Valid: true}, want: 23.976},
		{name: "zero average keeps the nominal rate", frameRate: 23.976, avgFrameRate: sql.NullString{String: "0/0", Valid: true}, want: 23.976},
		{name: "unknown nominal rate uses the average", frameRate: 0, avgFrameRate: sql.NullString{String: "30/1", Valid: true}, want: 30},
		{name: "both unknown is unknown", frameRate: 0, avgFrameRate: sql.NullString{}, want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := hlsPlaylistFrameRate(&database.VideoStream{FrameRate: tt.frameRate, AvgFrameRate: tt.avgFrameRate})
			if math.Abs(got-tt.want) > 1e-9 {
				t.Fatalf("hlsPlaylistFrameRate(rate=%v, avg=%q) = %v, want %v", tt.frameRate, tt.avgFrameRate.String, got, tt.want)
			}
		})
	}
}

// Two servers can share a transcode directory: a development one beside the
// real one, or one started twice by mistake.
func TestStartHLSSession_KeepsItsDirectoryFromEveryCleanupWhileItRuns(t *testing.T) {
	app := setupTestApp(t)
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture), hlsRunPlan(safeRemuxFixture)}}
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	start := func(startSec int) *HLSSession {
		session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_720P_3MBPS, testIntPtr(0), testPlaybackSessionID, startSec, false)
		must.NoErr(t, err, "start a session")
		return session
	}
	live, dead := start(0), start(20)
	defer cleanupHLSSession(live)
	defer cleanupHLSSession(dead)

	// A process the server started while the locks were held, still running
	// after it died, as FFmpeg is on macOS.
	orphan := exec.Command("sleep", "60")
	err := orphan.Start()
	must.NoErr(t, err, "start the orphan")
	defer func() {
		_ = orphan.Process.Kill()
		_ = orphan.Wait()
	}()
	err = dead.dirLock.Close()
	must.NoErr(t, err, "the kernel closes a dead server's files")

	cleanupStaleHLSTempDirs(app.Logger, app.hlsTranscodeRoot())

	_, err = os.Stat(live.TempDir)
	must.NoErr(t, err, "the cleanup removed a live session's directory")
	requireNoFile(t, dead.TempDir)

	cleanupHLSSession(live)
	requireNoFile(t, live.TempDir)
	_, err = live.dirLock.Stat()
	if !errors.Is(err, os.ErrClosed) {
		t.Fatalf("lock after the session ended: %v, want it closed", err)
	}
}

// A join cleans "link/.." into another folder, so FFmpeg and the segment
// requests looked for the session beside the folder it was made in.
func TestStartHLSSession_PlaysFromATranscodeDirBehindALinkedParent(t *testing.T) {
	for _, tt := range []struct {
		name, workDir, transcodeDir string
	}{
		{"absolute", "", "link/../transcode"},
		{"relative to a linked working directory", "link", "../transcode"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			err := os.MkdirAll(filepath.Join(root, "disk", "igloo"), 0o755)
			must.NoErr(t, err)
			err = os.Symlink(filepath.Join(root, "disk", "igloo"), filepath.Join(root, "link"))
			must.NoErr(t, err)

			app := setupTestApp(t)
			settings := *app.CurrentSettings()
			settings.TranscodeDir = tt.transcodeDir
			if tt.workDir == "" {
				settings.TranscodeDir = root + "/" + tt.transcodeDir
			}
			// Also sets PWD, the spelling os.Getwd then reports.
			t.Chdir(filepath.Join(root, tt.workDir))
			app.SetSettings(&settings)
			fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)}}
			app.FFmpeg = fake
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

			session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_720P_3MBPS, testIntPtr(0), testPlaybackSessionID, 0, false)
			must.NoErr(t, err, "start a session")
			defer cleanupHLSSession(session)

			outDir := fake.Calls()[0].OutDir
			if outDir != session.TempDir || !filepath.IsAbs(outDir) {
				t.Fatalf("FFmpeg writes to %q and the server reads %q, want one absolute path", outDir, session.TempDir)
			}
			got, err := os.Stat(filepath.Dir(filepath.Join(outDir, helpers.HLS_INIT_FILENAME)))
			must.NoErr(t, err, "the folder of the joined file path")
			want, err := os.Stat(filepath.Join(root, "disk", "transcode", filepath.Base(outDir)))
			must.NoErr(t, err, "the session's folder in the configured one")
			if !os.SameFile(got, want) {
				t.Fatal("the session's files are read from another folder")
			}
		})
	}
}

func refuseHLSSessionDirLocks(t *testing.T, refusal error) {
	t.Helper()
	flockHLSSessionDir = func(int, int) error { return refusal }
	t.Cleanup(func() { flockHLSSessionDir = syscall.Flock })
}

// Another server's startup got to the new directory first and will remove it, or
// the kernel could not take the lock, and a later start would remove it.
func TestStartHLSSession_DoesNotPlayFromADirectoryItCouldNotLock(t *testing.T) {
	for _, refusal := range []error{syscall.EWOULDBLOCK, syscall.ENOMEM} {
		t.Run(refusal.Error(), func(t *testing.T) {
			refuseHLSSessionDirLocks(t, refusal)
			app := setupTestApp(t)
			fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)}}
			app.FFmpeg = fake
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

			session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_720P_3MBPS, testIntPtr(0), testPlaybackSessionID, 0, false)
			if !errors.Is(err, refusal) {
				cleanupHLSSession(session)
				t.Fatalf("start a session: error = %v, want %v", err, refusal)
			}
			must.Eq(t, "RunHLS calls", len(fake.Calls()), 0)
			left, err := os.ReadDir(app.hlsTranscodeRoot())
			must.NoErr(t, err)
			must.Eq(t, "directories left behind", len(left), 0)
		})
	}
}

// Such a filesystem behaves as it did before there were locks. SMB on macOS
// answers EISDIR.
func TestStartHLSSession_PlaysOnAFilesystemWithoutLocksWhichStartupStillCleans(t *testing.T) {
	for _, refusal := range []error{syscall.ENOTSUP, syscall.EISDIR, syscall.EINVAL, syscall.EACCES} {
		t.Run(refusal.Error(), func(t *testing.T) {
			refuseHLSSessionDirLocks(t, refusal)
			app := setupTestApp(t)
			app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)}}
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

			session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_720P_3MBPS, testIntPtr(0), testPlaybackSessionID, 0, false)
			must.NoErr(t, err, "start a session")
			defer cleanupHLSSession(session)
			_, err = os.Stat(session.TempDir)
			must.NoErr(t, err, "session directory")

			cleanupStaleHLSTempDirs(app.Logger, app.hlsTranscodeRoot())

			requireNoFile(t, session.TempDir)
		})
	}
}

func TestHLSTranscodeRoot(t *testing.T) {
	app := setupTestApp(t)

	t.Run("a configured transcode dir wins", func(t *testing.T) {
		app.SetSettings(&database.Setting{TranscodeDir: "/mnt/fast/transcode"})
		if got := app.hlsTranscodeRoot(); got != "/mnt/fast/transcode" {
			t.Fatalf("hlsTranscodeRoot() = %q, want the settings override", got)
		}
	})

	// Settings are never nil (see Application.settings), so a blank column is
	// the only way the runtime config is used.
	t.Run("a blank transcode dir falls back to the runtime config", func(t *testing.T) {
		app.SetSettings(&database.Setting{TranscodeDir: "   "})
		if got := app.hlsTranscodeRoot(); got != app.Config.TranscodeDir {
			t.Fatalf("hlsTranscodeRoot() = %q, want %q", got, app.Config.TranscodeDir)
		}
	})
}

// Free space is advisory: an unreadable filesystem must not take playback down.
func TestCheckHLSTranscodeSpace_UnreadableFilesystemDoesNotBlockPlayback(t *testing.T) {
	app := setupTestApp(t)

	err := app.checkHLSTranscodeSpace(filepath.Join(t.TempDir(), "gone"))
	must.NoErr(t, err, "checkHLSTranscodeSpace returned error")
}

func TestGetOrCreateHLSSession_EffectiveStartControlsKeyAndFFmpeg(t *testing.T) {
	tests := []struct {
		name           string
		durationSec    float64
		requestedStart int
		wantStart      int
	}{
		{
			name:           "duration tail",
			durationSec:    7200,
			requestedStart: 9000,
			wantStart:      7195,
		},
		{
			name:           "tiny duration",
			durationSec:    3,
			requestedStart: 10,
			wantStart:      0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{{}}}
			app.FFmpeg = fake

			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
			_, err := app.DB.Exec(`UPDATE movies SET duration = ? WHERE id = ?`, tt.durationSec, movieID)
			must.NoErr(t, err, "update duration")

			userID := int64(100)
			session, key, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID, StartSec: tt.requestedStart}, userID)
			must.NoErr(t, err, "GetOrCreateHLSSession returned error")
			defer cleanupHLSSession(session)

			wantKey := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID, StartSec: tt.wantStart}, userID)
			if key != wantKey {
				t.Fatalf("session key = %q, want %q", key, wantKey)
			}
			if session.StartSec != float64(tt.wantStart) {
				t.Fatalf("session StartSec = %v, want %d", session.StartSec, tt.wantStart)
			}
			calls := assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_720P_3MBPS)
			must.Eq(t, "RunHLS StartSec", calls[0].StartSec, float64(tt.wantStart))
			_, cached := app.HLS.sessions.Get(wantKey)
			if !cached {
				t.Fatalf("effective session key %q was not cached", wantKey)
			}
		})
	}
}

// The audio_track parameter is an ordinal into the movie's audio streams while
// ffmpeg's -map needs the absolute ffprobe index. Pin the translation with a
// fixture where the two deliberately disagree.
func TestCreateHLSSession_AudioTrackOrdinalMapsToAbsoluteStreamIndex(t *testing.T) {
	app := setupTestApp(t)

	fake := &fakeFFmpeg{
		plans: []fakeFFmpegRunPlan{
			hlsRunPlan(transcodeFixture),
		},
	}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	insertTestSecondaryAudioStream(t, app, movieID, "ac3", 448000, 6, "")

	session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_720P_3MBPS, testIntPtr(1), testPlaybackSessionID, 0, false)
	must.NoErr(t, err, "createHLSSession returned error")
	defer cleanupHLSSession(session)

	calls := assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_720P_3MBPS)
	if calls[0].AudioStreamIndex != 3 {
		t.Fatalf("AudioStreamIndex = %d, want 3 (absolute ffprobe index for ordinal 1)", calls[0].AudioStreamIndex)
	}
	// ac3 is not AAC, so it must be transcoded rather than copied.
	if calls[0].CopyAudio {
		t.Fatal("CopyAudio = true, want false for an ac3 source track")
	}
}

func explicitAudioRequest(codec helpers.HLSAudioCodec, maxChannels int) *helpers.HLSAudioProfileRequest {
	return &helpers.HLSAudioProfileRequest{Codec: codec, MaxChannels: maxChannels}
}

// The selected audio row, not the first one, drives channel resolution.
func TestCreateHLSSession_ExplicitAudioUsesSelectedTrack(t *testing.T) {
	app := setupTestApp(t)

	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(transcodeFixture)}}
	app.FFmpeg = fake

	// The fixture's first row stays stereo AAC; the second row is a 5.1 DTS
	// track at absolute index 3, so ordinal 1 must resolve six channels.
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	insertTestSecondaryAudioStream(t, app, movieID, "dts", 1_500_000, 6, "5.1(side)")

	explicitRequest := explicitAudioRequest(helpers.HLSAudioCodecEAC3, 6)
	session, err := createTestHLSSessionWithAudio(
		app,
		context.Background(),
		movieID,
		helpers.HLS_PROFILE_720P_3MBPS,
		testIntPtr(1),
		explicitRequest,
		testPlaybackSessionID,
		0,
		false,
	)
	must.NoErr(t, err, "createHLSSession returned error")
	defer cleanupHLSSession(session)

	calls := assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_720P_3MBPS)
	if calls[0].AudioStreamIndex != 3 {
		t.Fatalf("AudioStreamIndex = %d, want 3", calls[0].AudioStreamIndex)
	}
	profile := calls[0].AudioProfile
	if profile == nil {
		t.Fatal("RunHLS AudioProfile = nil, want the resolved explicit profile")
	}
	must.Eq(t, "AudioProfile Channels", profile.Channels, 6)
	must.Eq(t, "AudioProfile Bitrate", profile.Bitrate, "768k")
	must.Eq(t, "AudioProfile ChannelLayout", profile.ChannelLayout, "5.1(side)")
	must.Eq(t, "AudioProfile SampleRate", profile.SampleRate, helpers.HLS_EXPLICIT_AUDIO_SAMPLE_RATE)
	must.Eq(t, "RunHLS CopyAudio", calls[0].CopyAudio, false)
	must.Eq(t, "session RequestedAudioProfile", session.RequestedAudioProfile, explicitRequest)
	must.Eq(t, "session EffectiveAudioProfile", session.EffectiveAudioProfile, profile)
}

// A missing Dolby encoder is a server installation problem surfaced before any
// session resources (temp directory, transcode permit) are allocated. Legacy
// requests must stay unaffected by the same build.
func TestCreateHLSSession_ExplicitAudioEncoderUnavailable(t *testing.T) {
	app := setupTestApp(t)

	// A probed build that only provides AAC, like a swapped external binary.
	fake := &fakeFFmpeg{
		plans:        []fakeFFmpegRunPlan{hlsRunPlan(transcodeFixture)},
		capabilities: &ffmpeg.Capabilities{Probed: true, Encoders: map[string]bool{"aac": true}},
	}
	app.FFmpeg = fake

	// Exhaust the only transcode permit: the rejection must come from the
	// encoder gate, which runs before limiter acquisition would block.
	app.HLS.cpuLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, 1)
	release := holdHLSTranscodePermit(t, app, hlsTranscodePoolCPU)

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	setTestHLSAudioStream(t, app, movieID, "aac", "LC", 6, "5.1(side)")

	_, err := createTestHLSSessionWithAudio(
		app,
		context.Background(),
		movieID,
		helpers.HLS_PROFILE_720P_3MBPS,
		testIntPtr(0),
		explicitAudioRequest(helpers.HLSAudioCodecEAC3, 6),
		testPlaybackSessionID,
		0,
		false,
	)

	var encoderErr *hlsAudioEncoderUnavailableError
	if !errors.As(err, &encoderErr) {
		t.Fatalf("error = %v, want hlsAudioEncoderUnavailableError", err)
	}
	if encoderErr.Encoder != "eac3" {
		t.Fatalf("Encoder = %q, want eac3", encoderErr.Encoder)
	}
	if fake.CallCount() != 0 {
		t.Fatalf("RunHLS call count = %d, want 0", fake.CallCount())
	}

	// The same build keeps serving legacy sessions.
	release()
	session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_720P_3MBPS, testIntPtr(0), testPlaybackSessionID, 0, false)
	must.NoErr(t, err, "legacy createHLSSession returned error")
	cleanupHLSSession(session)
}

// A remux request that fails the safety gate restarts as a transcode; the
// explicit audio profile must survive that fallback.
func TestCreateHLSSession_RemuxFallbackKeepsExplicitAudio(t *testing.T) {
	app := setupTestApp(t)

	fake := &fakeFFmpeg{
		plans: []fakeFFmpegRunPlan{
			hlsRunPlan(unsafeRemuxFixture),
			hlsRunPlan(transcodeFixture),
		},
	}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	setTestHLSAudioStream(t, app, movieID, "aac", "LC", 6, "5.1(side)")

	request := explicitAudioRequest(helpers.HLSAudioCodecEAC3, 6)
	session, err := createTestHLSSessionWithAudio(
		app,
		context.Background(),
		movieID,
		helpers.HLS_PROFILE_REMUX,
		testIntPtr(0),
		request,
		testPlaybackSessionID,
		0,
		false,
	)
	must.NoErr(t, err, "createHLSSession returned error")
	defer cleanupHLSSession(session)

	if session.CopyVideo {
		t.Fatal("CopyVideo = true, want false after the remux fallback")
	}
	calls := assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_REMUX, helpers.HLS_PROFILE_1080P_4MBPS)
	for i, call := range calls {
		if call.AudioProfile == nil ||
			call.AudioProfile.Encoder != "eac3" ||
			call.AudioProfile.Channels != 6 ||
			call.AudioProfile.Bitrate != "768k" {
			t.Fatalf("RunHLS call %d AudioProfile = %+v, want the explicit eac3 5.1 profile", i, call.AudioProfile)
		}
	}
	if session.RequestedAudioProfile != request {
		t.Fatal("session lost the requested audio profile across the fallback")
	}
}

// Watch rooms stay in legacy audio mode: room creation has no audio-profile
// contract, so the shared session path must pass none through.
func TestGetOrCreateRoomHLSSession_UsesLegacyAudioMode(t *testing.T) {
	app := setupTestApp(t)

	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(transcodeFixture)}}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

	session, err := app.GetOrCreateRoomHLSSession(context.Background(), 9, movieID, helpers.HLS_PROFILE_720P_3MBPS, 0, nil, nil)
	must.NoErr(t, err, "GetOrCreateRoomHLSSession returned error")
	defer app.HLS.stopRoom(9)

	calls := assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_720P_3MBPS)
	if calls[0].AudioProfile != nil {
		t.Fatalf("room RunHLS AudioProfile = %+v, want nil (legacy mode)", calls[0].AudioProfile)
	}
	if session.RequestedAudioProfile != nil {
		t.Fatal("room session stored a requested audio profile, want legacy mode")
	}
}

// A remux preflight that fails while the pool is full used to be paid twice:
// the fallback was refused for lack of a permit, and the retry re-planned from
// scratch, so the whole preflight ran again before the request parked. The
// retry must rerun the same plan and go straight to the fallback.
func TestGetOrCreateHLSSession_PreflightFallbackDoesNotRerunPreflight(t *testing.T) {
	app := setupTestApp(t)
	fake := &fakeFFmpeg{
		plans: []fakeFFmpegRunPlan{
			{ExitErr: errors.New("ffmpeg exited before writing remux preflight output")},
			hlsRunPlan(transcodeFixture),
		},
	}
	app.FFmpeg = fake
	withTestHLSTranscodeAcquireWait(t, 10*time.Second)

	app.HLS.cpuLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, 1)
	release := holdHLSTranscodePermit(t, app, hlsTranscodePoolCPU)

	userID := int64(100)
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

	type createResult struct {
		session *HLSSession
		err     error
	}
	resultCh := make(chan createResult, 1)
	go func() {
		session, _, createErr := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, userID)
		resultCh <- createResult{session: session, err: createErr}
	}()

	// The remux attempt needs no permit and fails at once; its fallback parks.
	select {
	case created := <-resultCh:
		t.Fatalf("session resolved while the pool was full: session=%v err=%v", created.session, created.err)
	case <-time.After(100 * time.Millisecond):
	}

	release()

	var created createResult
	select {
	case created = <-resultCh:
	case <-time.After(10 * time.Second):
		t.Fatal("GetOrCreateHLSSession never resolved after the permit freed")
	}
	if created.err != nil {
		t.Fatalf("GetOrCreateHLSSession: %v", created.err)
	}
	defer cleanupHLSSession(created.session)

	if created.session.CopyVideo {
		t.Fatal("CopyVideo = true, want the transcode fallback")
	}
	// The remux attempt and its fallback only.
	assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_REMUX, helpers.HLS_PROFILE_1080P_4MBPS)

	_, err := app.Queries.GetRemuxSafetyVerdict(context.Background(), database.GetRemuxSafetyVerdictParams{
		MovieID:     movieID,
		StreamIndex: 0,
	})
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetRemuxSafetyVerdict error = %v, want sql.ErrNoRows after a transient preflight failure", err)
	}
}

// Nobody is left to play a remux once its client leaves or shutdown begins:
// the preflight stops at once, its FFmpeg with it, and neither a fallback
// start nor a verdict follows. It used to wait out the 30 s preflight and then
// start the fallback transcode anyway.
func TestGetOrCreateHLSSession_PreflightStopsWithItsRequest(t *testing.T) {
	cases := []struct {
		name string
		stop func(app *Application, cancel context.CancelFunc)
		want error
	}{
		{
			name: "the client leaves",
			stop: func(_ *Application, cancel context.CancelFunc) { cancel() },
			want: context.Canceled,
		},
		{
			name: "shutdown begins",
			stop: func(app *Application, _ context.CancelFunc) { app.HLS.beginShutdown() },
			want: errHLSShuttingDown,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := setupTestApp(t)
			started := make(chan struct{}, 1)
			// Runs and never writes preflight output.
			fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{{
				Started:   started,
				RunBinary: fakebin.Write(t, "ffmpeg", "exec sleep 30"),
			}}}
			app.FFmpeg = fake
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			result := make(chan error, 1)
			go func() {
				_, _, err := app.GetOrCreateHLSSession(ctx, hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, 100)
				result <- err
			}()
			<-started
			time.Sleep(2 * hlsRemuxPreflightPoll)
			tc.stop(app, cancel)

			var err error
			select {
			case err = <-result:
			case <-time.After(5 * time.Second):
				t.Fatal("the preflight kept waiting after its request ended")
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_REMUX)
			fake.mu.Lock()
			outDir := fake.calls[0].OutDir
			fake.mu.Unlock()
			_, statErr := os.Stat(outDir)
			if !os.IsNotExist(statErr) {
				t.Fatalf("the stopped preflight's output still exists: %v", statErr)
			}
			_, verdictErr := app.Queries.GetRemuxSafetyVerdict(context.Background(), database.GetRemuxSafetyVerdictParams{
				MovieID:     movieID,
				StreamIndex: 0,
			})
			if !errors.Is(verdictErr, sql.ErrNoRows) {
				t.Fatalf("GetRemuxSafetyVerdict error = %v, want sql.ErrNoRows", verdictErr)
			}
		})
	}
}

// A preflight whose client leaves just as its sample is ready stops all the
// same: it publishes no session, stores no verdict and, for an unsafe sample,
// starts no fallback transcode for nobody.
func TestGetOrCreateHLSSession_ReadySampleStopsForALeftClient(t *testing.T) {
	for _, tc := range []struct {
		name   string
		sample fmp4testutil.Fixture
	}{
		{name: "safe sample", sample: safeRemuxFixture},
		{name: "unsafe sample", sample: unsafeRemuxFixture},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := setupTestApp(t)
			started := make(chan struct{}, 1)
			proceed := make(chan struct{})
			plan := hlsRunPlan(tc.sample)
			plan.Started = started
			plan.Continue = proceed
			fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{plan, hlsRunPlan(transcodeFixture)}}
			app.FFmpeg = fake
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

			ctx, cancel := context.WithCancel(context.Background())
			result := make(chan error, 1)
			go func() {
				_, _, err := app.GetOrCreateHLSSession(ctx, hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, 0)
				result <- err
			}()
			<-started
			// The sample is complete on the preflight's first look.
			cancel()
			close(proceed)

			err := <-result
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
			assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_REMUX)
			_, verdictErr := app.Queries.GetRemuxSafetyVerdict(context.Background(), database.GetRemuxSafetyVerdictParams{
				MovieID:     movieID,
				StreamIndex: 0,
			})
			if !errors.Is(verdictErr, sql.ErrNoRows) {
				t.Fatalf("GetRemuxSafetyVerdict error = %v, want sql.ErrNoRows", verdictErr)
			}
		})
	}
}

// publishStagedHLSFiles moves complete files into outDir the way FFmpeg
// publishes them, init first, so a polling preflight never reads a partial one.
func publishStagedHLSFiles(t *testing.T, staged, outDir string) {
	move := func(name string) {
		err := os.Rename(filepath.Join(staged, name), filepath.Join(outDir, name))
		if err != nil {
			t.Error(err)
		}
	}
	move("init.mp4")
	entries, err := os.ReadDir(staged)
	if err != nil {
		t.Error(err)
		return
	}
	for _, entry := range entries {
		move(entry.Name())
	}
}

// A watch room's session serves every member, so its preflight finishes even
// when the member whose request started it leaves.
func TestGetOrCreateRoomHLSSession_PreflightOutlivesItsStarter(t *testing.T) {
	app := setupTestApp(t)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	staged := t.TempDir()
	must.NoErr(t, fmp4testutil.WriteHLSFixture(staged, safeRemuxFixture), "stage the sample")
	published := make(chan struct{})
	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{{
		Started: started,
		WriteFiles: func(outDir string) error {
			go func() {
				defer close(published)
				<-release
				publishStagedHLSFiles(t, staged, outDir)
			}()
			return nil
		},
		RunBinary: fakebin.Write(t, "ffmpeg", "exec sleep 30"),
	}}}
	app.FFmpeg = fake
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

	ctx, cancel := context.WithCancel(context.Background())
	type created struct {
		session *HLSSession
		err     error
	}
	result := make(chan created, 1)
	go func() {
		session, err := app.GetOrCreateRoomHLSSession(ctx, 77, movieID, helpers.HLS_PROFILE_REMUX, 0, nil, nil)
		result <- created{session, err}
	}()
	<-started
	time.Sleep(2 * hlsRemuxPreflightPoll)
	cancel()
	close(release)

	got := <-result
	// The publisher reports through t, so it must finish within the test.
	<-published
	must.NoErr(t, got.err, "GetOrCreateRoomHLSSession")
	defer cleanupHLSSession(got.session)
	if !got.session.CopyVideo {
		t.Fatal("the room session fell back instead of remuxing")
	}
	assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_REMUX)
}

// A file shorter than the preflight sample, or a start near the end of one,
// exits cleanly with fewer than HLS_REMUX_PREVALIDATE_SEGMENTS segments. That
// used to read as a failed preflight and transcode something the browser
// could have played as-is. The shorter sample is validated but not persisted,
// so the file-wide verdict still comes from a full sample.
func TestCreateHLSSession_RemuxCleanExitWithFewerSegmentsIsValidated(t *testing.T) {
	const shortSegments = helpers.HLS_REMUX_PREVALIDATE_SEGMENTS - 2

	readVerdict := func(t *testing.T, app *Application, movieID int64) (database.GetRemuxSafetyVerdictRow, error) {
		t.Helper()
		return app.Queries.GetRemuxSafetyVerdict(context.Background(), database.GetRemuxSafetyVerdictParams{
			MovieID:     movieID,
			StreamIndex: 0,
		})
	}

	t.Run("safe output stays on remux without a persisted verdict", func(t *testing.T) {
		app := setupTestApp(t)
		fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{
			hlsRunPlan(fmp4testutil.Fixture{SafeVideo: true, Segments: shortSegments}),
		}}
		app.FFmpeg = fake
		movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

		session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_REMUX, testIntPtr(0), testPlaybackSessionID, 0, false)
		must.NoErr(t, err, "createHLSSession returned error")
		defer cleanupHLSSession(session)

		if !session.CopyVideo {
			t.Fatal("CopyVideo = false, want the remux kept after a clean short exit")
		}
		if fake.CallCount() != 1 {
			t.Fatalf("RunHLS call count = %d, want 1", fake.CallCount())
		}
		_, err = readVerdict(t, app, movieID)
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("GetRemuxSafetyVerdict error = %v, want sql.ErrNoRows for a short sample", err)
		}
	})

	t.Run("unsafe output falls back and persists the verdict", func(t *testing.T) {
		app := setupTestApp(t)
		fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{
			hlsRunPlan(fmp4testutil.Fixture{SafeVideo: false, Segments: shortSegments}),
			hlsRunPlan(transcodeFixture),
		}}
		app.FFmpeg = fake
		movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

		session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_REMUX, testIntPtr(0), testPlaybackSessionID, 0, false)
		must.NoErr(t, err, "createHLSSession returned error")
		defer cleanupHLSSession(session)

		if session.CopyVideo {
			t.Fatal("CopyVideo = true, want the transcode fallback")
		}
		if fake.CallCount() != 2 {
			t.Fatalf("RunHLS call count = %d, want 2", fake.CallCount())
		}
		verdict, err := readVerdict(t, app, movieID)
		must.NoErr(t, err, "GetRemuxSafetyVerdict")
		if verdict.Safe {
			t.Fatal("persisted verdict Safe = true, want unsafe")
		}
	})

	t.Run("a clean exit with no segments is still a failed preflight", func(t *testing.T) {
		app := setupTestApp(t)
		fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{
			{WriteFiles: func(outDir string) error {
				return os.WriteFile(filepath.Join(outDir, helpers.HLS_INIT_FILENAME), fmp4testutil.BuildInitMP4(), 0o644)
			}},
			hlsRunPlan(transcodeFixture),
		}}
		app.FFmpeg = fake
		movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

		session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_REMUX, testIntPtr(0), testPlaybackSessionID, 0, false)
		must.NoErr(t, err, "createHLSSession returned error")
		defer cleanupHLSSession(session)

		if session.CopyVideo {
			t.Fatal("CopyVideo = true, want the transcode fallback")
		}
		_, err = readVerdict(t, app, movieID)
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("GetRemuxSafetyVerdict error = %v, want sql.ErrNoRows for an empty preflight", err)
		}
	})
}

func TestGetOrCreateHLSSession_ReservationsCapConcurrentRemuxStarts(t *testing.T) {
	app := setupTestApp(t)
	app.HLS.maxPersonalPerUser = 2

	started := make(chan struct{}, 2)
	continueStarts := make(chan struct{})
	plan := hlsRunPlan(safeRemuxFixture)
	plan.Started = started
	plan.Continue = continueStarts
	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{plan, plan}}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	userID := int64(100)
	playbackSessions := []string{
		testPlaybackSessionID,
		testOtherPlaybackSessionID,
		"11111111-1111-4111-8111-111111111111",
		"22222222-2222-4222-8222-222222222222",
	}
	type result struct {
		session *HLSSession
		err     error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		playbackSession := playbackSessions[i]
		startSec := i * 20
		go func() {
			session, _, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: testIntPtr(0), PlaybackSession: playbackSession, StartSec: startSec}, userID)
			results <- result{session: session, err: err}
		}()
	}

	<-started
	<-started

	for i := 2; i < len(playbackSessions); i++ {
		_, _, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: testIntPtr(0), PlaybackSession: playbackSessions[i], StartSec: i * 20}, userID)
		_, atPersonalCapacity := errors.AsType[*hlsPersonalSessionCapacityError](err)
		if !atPersonalCapacity {
			t.Fatalf("request %d error = %v, want personal-session capacity error", i, err)
		}
	}
	if fake.CallCount() != 2 {
		t.Fatalf("RunHLS call count while reservations are pending = %d, want 2", fake.CallCount())
	}

	close(continueStarts)
	for i := 0; i < 2; i++ {
		created := <-results
		if created.err != nil {
			t.Fatalf("admitted request returned error: %v", created.err)
		}
		defer cleanupHLSSession(created.session)
	}

	app.HLS.personalMu.Lock()
	reserved := app.HLS.reservations[userID]
	cached := len(app.HLS.ownerSessionsLocked(userID))
	app.HLS.personalMu.Unlock()
	if reserved != 0 {
		t.Fatalf("pending reservations = %d, want 0", reserved)
	}
	if cached != 2 {
		t.Fatalf("cached personal sessions = %d, want 2", cached)
	}
}

func TestGetOrCreateHLSSession_FailedCreationReleasesReservation(t *testing.T) {
	app := setupTestApp(t)
	app.HLS.maxPersonalPerUser = 1
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{
		{StartErr: errors.New("ffmpeg startup failed")},
		{},
	}}

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	userID := int64(100)
	_, _, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, userID)
	if err == nil {
		t.Fatal("first creation error = nil, want FFmpeg startup error")
	}

	app.HLS.personalMu.Lock()
	reserved := app.HLS.reservations[userID]
	app.HLS.personalMu.Unlock()
	if reserved != 0 {
		t.Fatalf("pending reservations after failed creation = %d, want 0", reserved)
	}

	session, _, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testOtherPlaybackSessionID, StartSec: 20}, userID)
	must.NoErr(t, err, "later creation returned error")
	defer cleanupHLSSession(session)
}

func TestGetOrCreateHLSSession_EvictsLRUBeforeStartingReplacement(t *testing.T) {
	app := setupTestApp(t)
	app.HLS.maxPersonalPerUser = 1

	started := make(chan struct{}, 1)
	continueStart := make(chan struct{})
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{{
		Started:  started,
		Continue: continueStart,
	}}}

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	userID := int64(100)
	oldKey := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testOtherPlaybackSessionID}, userID)
	otherOwnerKey := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: "11111111-1111-4111-8111-111111111111"}, userID+1)
	roomKey := roomHLSSessionKey(9)
	app.HLS.sessions.Set(oldKey, &HLSSession{
		Media:  movieRef(movieID),
		FileID: movieID, OwnerUserID: userID, PlaybackSession: testOtherPlaybackSessionID,
		TempDir: t.TempDir(), Exited: true,
	}, 2*time.Minute)
	app.HLS.sessions.Set(otherOwnerKey, &HLSSession{
		Media:  movieRef(movieID),
		FileID: movieID, OwnerUserID: userID + 1, PlaybackSession: "11111111-1111-4111-8111-111111111111",
		TempDir: t.TempDir(), Exited: true,
	}, time.Minute)
	app.HLS.sessions.Set(roomKey, &HLSSession{
		Media:  movieRef(movieID),
		FileID: movieID, IsRoom: true, TempDir: t.TempDir(), Exited: true,
	}, time.Minute)

	type result struct {
		session *HLSSession
		err     error
	}
	resultCh := make(chan result, 1)
	go func() {
		session, _, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID, StartSec: 20}, userID)
		resultCh <- result{session: session, err: err}
	}()

	<-started
	_, oldCached := app.HLS.sessions.Get(oldKey)
	if oldCached {
		t.Fatal("LRU session remained cached when replacement FFmpeg started")
	}
	for _, key := range []string{otherOwnerKey, roomKey} {
		_, cached := app.HLS.sessions.Get(key)
		if !cached {
			t.Fatalf("unrelated session %q was evicted", key)
		}
	}
	app.HLS.personalMu.Lock()
	reserved := app.HLS.reservations[userID]
	app.HLS.personalMu.Unlock()
	if reserved != 1 {
		t.Fatalf("pending reservations while FFmpeg starts = %d, want 1", reserved)
	}

	close(continueStart)
	created := <-resultCh
	if created.err != nil {
		t.Fatalf("replacement creation returned error: %v", created.err)
	}
	defer cleanupHLSSession(created.session)
}

func TestGetOrCreateHLSSession_ReclaimsOwnStaleSessionCapacity(t *testing.T) {
	app := setupTestApp(t)
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{{}}}

	// A completed session sorts first but no longer owns a permit. A later idle,
	// still-running session owns the only permit and must be the reclaim victim.
	app.HLS.cpuLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, 1)
	release := holdHLSTranscodePermit(t, app, hlsTranscodePoolCPU)
	var releaseOnce sync.Once
	releaseRunningPermit := func() {
		releaseOnce.Do(release)
	}
	defer releaseRunningPermit()

	userID := int64(100)
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	completedKey := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testOtherPlaybackSessionID}, userID)
	runningKey := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: "11111111-1111-4111-8111-111111111111", StartSec: 10}, userID)
	completedSession := &HLSSession{
		Media:           movieRef(movieID),
		FileID:          movieID,
		OwnerUserID:     userID,
		PlaybackSession: testOtherPlaybackSessionID,
		TempDir:         t.TempDir(),
		Exited:          true,
	}
	runningSession := &HLSSession{
		Media:           movieRef(movieID),
		FileID:          movieID,
		OwnerUserID:     userID,
		PlaybackSession: "11111111-1111-4111-8111-111111111111",
		TempDir:         t.TempDir(),
		Cancel:          releaseRunningPermit,
		TranscodePool:   hlsTranscodePoolCPU,
	}
	app.HLS.sessions.Set(completedKey, completedSession, hlsPersonalSessionTTL-hlsIdlePermitReclaimThreshold-2*time.Second)
	app.HLS.sessions.Set(runningKey, runningSession, hlsPersonalSessionTTL-hlsIdlePermitReclaimThreshold-time.Second)

	session, _, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, userID)
	must.NoErr(t, err, "GetOrCreateHLSSession returned error")
	defer cleanupHLSSession(session)

	_, completedCached := app.HLS.sessions.Get(completedKey)
	if !completedCached {
		t.Fatal("completed session was removed instead of being skipped")
	}
	_, runningCached := app.HLS.sessions.Get(runningKey)
	if runningCached {
		t.Fatal("running idle session was not reclaimed before retrying")
	}
	must.Eq(t, "OwnerUserID", session.OwnerUserID, userID)
}

func TestGetOrCreateHLSSession_DoesNotReclaimActiveSessionOnCapacity(t *testing.T) {
	app := setupTestApp(t)
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{{}}}

	// Another device on the same account is actively playing (its TTL is fresh
	// because segment fetches refresh it); a full pool must wait out its budget
	// and then 503 the newcomer instead of killing the active stream.
	withTestHLSTranscodeAcquireWait(t, 50*time.Millisecond)

	app.HLS.cpuLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, 1)
	holdHLSTranscodePermit(t, app, hlsTranscodePoolCPU)

	userID := int64(100)
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	activeKey := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testOtherPlaybackSessionID}, userID)
	activeSession := &HLSSession{
		Media:           movieRef(movieID),
		FileID:          movieID,
		OwnerUserID:     userID,
		PlaybackSession: testOtherPlaybackSessionID,
		TempDir:         t.TempDir(),
		Exited:          true,
	}
	app.HLS.sessions.Set(activeKey, activeSession, hlsPersonalSessionTTL)

	_, _, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, userID)
	_, atCapacity := errors.AsType[*hlsTranscodeCapacityError](err)
	if !atCapacity {
		t.Fatalf("expected hlsTranscodeCapacityError, got %v", err)
	}
	if _, ok := app.HLS.sessions.Get(activeKey); !ok {
		t.Fatal("expected the active device's session to remain cached")
	}
}

// The starvation this replaces: with fast segment serving, running sessions
// never go idle long enough for reclaim to free a permit, so an instant refusal
// meant a queued stream never started at all. It must wait its turn instead.
func TestGetOrCreateHLSSession_WaitsForAPermitInsteadOfRefusing(t *testing.T) {
	app := setupTestApp(t)
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{{}}}

	withTestHLSTranscodeAcquireWait(t, 10*time.Second)

	// The pool is full and nothing is reclaimable: the held permit belongs to a
	// session that is genuinely playing, which is precisely the case reclaim
	// cannot resolve.
	app.HLS.cpuLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, 1)
	release := holdHLSTranscodePermit(t, app, hlsTranscodePoolCPU)

	userID := int64(100)
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	activeKey := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testOtherPlaybackSessionID}, userID)
	app.HLS.sessions.Set(activeKey, &HLSSession{
		Media:           movieRef(movieID),
		FileID:          movieID,
		OwnerUserID:     userID,
		PlaybackSession: testOtherPlaybackSessionID,
		TempDir:         t.TempDir(),
		Exited:          true,
	}, hlsPersonalSessionTTL)

	type createResult struct {
		session *HLSSession
		err     error
	}
	resultCh := make(chan createResult, 1)
	go func() {
		session, _, createErr := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, userID)
		resultCh <- createResult{session: session, err: createErr}
	}()

	// Nothing may be admitted while the permit is held.
	select {
	case created := <-resultCh:
		t.Fatalf("session resolved before a permit freed: session=%v err=%v", created.session, created.err)
	case <-time.After(100 * time.Millisecond):
	}

	release()

	select {
	case created := <-resultCh:
		if created.err != nil {
			t.Fatalf("GetOrCreateHLSSession after the permit freed: %v", created.err)
		}
		defer cleanupHLSSession(created.session)
	case <-time.After(10 * time.Second):
		t.Fatal("GetOrCreateHLSSession never resolved after a permit freed")
	}

	if _, ok := app.HLS.sessions.Get(activeKey); !ok {
		t.Fatal("the active device's session was reclaimed instead of waited out")
	}
}

// The flight runs on the context of the request that started it. A follower
// that joined it while the leader was parked on a full pool used to inherit
// the leader's cancellation when that client went away, and its handler then
// answered a live client with an empty 200.
func TestGetOrCreateHLSSession_FollowerOutlivesCancelledLeader(t *testing.T) {
	app := setupTestApp(t)
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{{}}}

	withTestHLSTranscodeAcquireWait(t, 10*time.Second)
	app.HLS.cpuLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, 1)
	release := holdHLSTranscodePermit(t, app, hlsTranscodePoolCPU)

	userID := int64(100)
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	create := func(ctx context.Context) (*HLSSession, error) {
		session, _, err := app.GetOrCreateHLSSession(ctx, hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, userID)
		return session, err
	}

	type createResult struct {
		session *HLSSession
		err     error
	}
	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	defer cancelLeader()
	leaderCh := make(chan createResult, 1)
	go func() {
		session, err := create(leaderCtx)
		leaderCh <- createResult{session: session, err: err}
	}()
	// Let the leader park on the full pool before the follower joins its flight.
	time.Sleep(100 * time.Millisecond)

	followerCh := make(chan createResult, 1)
	go func() {
		session, err := create(context.Background())
		followerCh <- createResult{session: session, err: err}
	}()
	time.Sleep(100 * time.Millisecond)

	cancelLeader()
	select {
	case leader := <-leaderCh:
		if !errors.Is(leader.err, context.Canceled) {
			t.Fatalf("leader err = %v, want context.Canceled", leader.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the cancelled leader never returned")
	}

	release()

	select {
	case follower := <-followerCh:
		if follower.err != nil {
			t.Fatalf("follower err = %v, want a session", follower.err)
		}
		defer cleanupHLSSession(follower.session)
	case <-time.After(10 * time.Second):
		t.Fatal("the follower never resolved after the permit freed")
	}
}

func TestGetOrCreateHLSSession_WarmPathNeedsNoDatabase(t *testing.T) {
	app := setupTestApp(t)
	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)}}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	userID := int64(100)

	created, key, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, userID)
	must.NoErr(t, err, "initial creation error")
	defer cleanupHLSSession(created)

	// Deleting the movie row proves the warm path below never consults the
	// database: an unclamped re-request must be served entirely from the
	// session cache.
	_, err = app.DB.Exec("DELETE FROM movies WHERE id = ?", movieID)
	must.NoErr(t, err, "delete movie row")

	cached, cachedKey, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, userID)
	must.NoErr(t, err, "warm re-request error")
	if cached != created {
		t.Fatal("warm re-request did not return the cached session")
	}
	if cachedKey != key {
		t.Fatalf("warm re-request key = %q, want %q", cachedKey, key)
	}
	if fake.CallCount() != 1 {
		t.Fatalf("RunHLS call count = %d, want 1", fake.CallCount())
	}
}

func TestGetOrCreateHLSSession_SingleflightSharesIdenticalOwnerRequest(t *testing.T) {
	app := setupTestApp(t)

	started := make(chan struct{}, 1)
	continueStart := make(chan struct{})
	plan := hlsRunPlan(safeRemuxFixture)
	plan.Started = started
	plan.Continue = continueStart
	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{plan}}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	userID := int64(100)
	type result struct {
		session *HLSSession
		key     string
		err     error
	}
	results := make(chan result, 2)
	create := func() {
		session, key, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, userID)
		results <- result{session: session, key: key, err: err}
	}
	go create()
	<-started
	go create()

	time.Sleep(50 * time.Millisecond)
	if fake.CallCount() != 1 {
		close(continueStart)
		t.Fatalf("RunHLS call count while identical requests are in flight = %d, want 1", fake.CallCount())
	}
	close(continueStart)

	first := <-results
	second := <-results
	if first.err != nil || second.err != nil {
		t.Fatalf("creation errors = %v, %v", first.err, second.err)
	}
	defer cleanupHLSSession(first.session)
	if first.session != second.session {
		t.Fatal("identical requests from one owner did not share a session")
	}
	if first.key != second.key {
		t.Fatalf("singleflight keys differ: %q and %q", first.key, second.key)
	}
	must.Eq(t, "OwnerUserID", first.session.OwnerUserID, userID)
}

func TestGetOrCreateHLSSession_SingleflightIsolatedByOwner(t *testing.T) {
	app := setupTestApp(t)

	started := make(chan struct{}, 2)
	continueStarts := make(chan struct{})
	plan := hlsRunPlan(safeRemuxFixture)
	plan.Started = started
	plan.Continue = continueStarts
	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{plan, plan}}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	userIDs := []int64{100, 200}
	type result struct {
		userID  int64
		session *HLSSession
		key     string
		err     error
	}
	results := make(chan result, len(userIDs))
	for _, userID := range userIDs {
		go func() {
			session, key, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, userID)
			results <- result{userID: userID, session: session, key: key, err: err}
		}()
	}
	<-started
	<-started
	close(continueStarts)

	created := make(map[int64]result, len(userIDs))
	for range userIDs {
		result := <-results
		if result.err != nil {
			t.Fatalf("owner %d creation error: %v", result.userID, result.err)
		}
		created[result.userID] = result
		defer cleanupHLSSession(result.session)
	}

	first := created[userIDs[0]]
	second := created[userIDs[1]]
	if first.key == second.key {
		t.Fatalf("different owners shared key %q", first.key)
	}
	if first.session == second.session {
		t.Fatal("different owners shared an HLS session")
	}
	if fake.CallCount() != 2 {
		t.Fatalf("RunHLS call count = %d, want 2", fake.CallCount())
	}
	for _, result := range created {
		must.Eq(t, "session owner", result.session.OwnerUserID, result.userID)
		raw, cached := app.HLS.sessions.Get(result.key)
		if !cached || raw != result.session {
			t.Fatalf("owner %d session was not cached under %q", result.userID, result.key)
		}
	}
}

// Legacy and explicit audio modes are isolated sessions: a legacy request can
// never reuse an explicit session's segments (or vice versa), identical
// normalized explicit requests still share one singleflight session, and
// switching profiles inside one playback_session follows the existing
// superseded-window cleanup.
func TestGetOrCreateHLSSession_AudioProfileIsolation(t *testing.T) {
	app := setupTestApp(t)
	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{
		hlsRunPlan(transcodeFixture),
		hlsRunPlan(transcodeFixture),
		hlsRunPlan(transcodeFixture),
	}}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	setTestHLSAudioStream(t, app, movieID, "aac", "LC", 6, "5.1(side)")
	userID := int64(100)
	eac3Surround := &helpers.HLSAudioProfileRequest{Codec: helpers.HLSAudioCodecEAC3, MaxChannels: 6}

	legacySession, legacyKey, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, userID)
	must.NoErr(t, err, "legacy creation error")
	defer cleanupHLSSession(legacySession)

	// Switching to an explicit profile in the same playback session starts a
	// new FFmpeg process and supersedes the legacy window.
	explicitSession, explicitKey, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), AudioProfile: eac3Surround, PlaybackSession: testPlaybackSessionID}, userID)
	must.NoErr(t, err, "explicit creation error")
	defer cleanupHLSSession(explicitSession)

	if explicitKey == legacyKey {
		t.Fatalf("explicit key %q must differ from legacy key %q", explicitKey, legacyKey)
	}
	if fake.CallCount() != 2 {
		t.Fatalf("RunHLS call count after profile switch = %d, want 2", fake.CallCount())
	}
	if _, cached := app.HLS.sessions.Get(legacyKey); cached {
		t.Fatal("legacy session survived an audio profile switch in the same playback session")
	}

	// An identical normalized explicit request reuses the cached session.
	reused, reusedKey, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), AudioProfile: &helpers.HLSAudioProfileRequest{Codec: helpers.HLSAudioCodecEAC3, MaxChannels: 6}, PlaybackSession: testPlaybackSessionID}, userID)
	must.NoErr(t, err, "explicit re-request error")
	if reused != explicitSession || reusedKey != explicitKey {
		t.Fatal("identical explicit request did not reuse the cached session")
	}
	if fake.CallCount() != 2 {
		t.Fatalf("RunHLS call count after re-request = %d, want 2", fake.CallCount())
	}

	// A different playback session's explicit window is isolated: creating it
	// must not touch this one.
	otherSession, _, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), AudioProfile: eac3Surround, PlaybackSession: testOtherPlaybackSessionID}, userID)
	must.NoErr(t, err, "other playback session creation error")
	defer cleanupHLSSession(otherSession)

	if _, cached := app.HLS.sessions.Get(explicitKey); !cached {
		t.Fatal("explicit session was removed by a different playback session's creation")
	}
}

// A failed session answered every retry of its URL with the same failure and
// never expired, because each retry refreshed it. The next manifest request
// must replace it, while a stop Igloo asked for and a clean exit stay cached.
func TestGetOrCreateHLSSession_ReplacesOnlyFailedSessions(t *testing.T) {
	cases := []struct {
		name         string
		exitErr      error
		expectedStop bool
		wantReplaced bool
	}{
		{name: "ffmpeg failed", exitErr: errors.New("exit status 1"), wantReplaced: true},
		{name: "stop igloo asked for", exitErr: errors.New("signal: killed"), expectedStop: true},
		{name: "clean exit", exitErr: nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := setupTestApp(t)
			fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(transcodeFixture)}}
			app.FFmpeg = fake

			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
			userID := int64(100)
			key := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, userID)
			oldDir := t.TempDir()
			old := &HLSSession{
				Media:           movieRef(movieID),
				FileID:          movieID,
				OwnerUserID:     userID,
				PlaybackSession: testPlaybackSessionID,
				TempDir:         oldDir,
				Exited:          true,
				ExitErr:         tc.exitErr,
				ExpectedStop:    tc.expectedStop,
			}
			app.HLS.sessions.Set(key, old, hlsPersonalSessionTTL)

			session, gotKey, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, userID)
			must.NoErr(t, err, "GetOrCreateHLSSession error")
			defer cleanupHLSSession(session)
			if gotKey != key {
				t.Fatalf("key = %q, want %q", gotKey, key)
			}

			if !tc.wantReplaced {
				if session != old {
					t.Fatal("cached session was replaced, want it reused")
				}
				if fake.CallCount() != 0 {
					t.Fatalf("RunHLS call count = %d, want 0", fake.CallCount())
				}
				return
			}

			if session == old {
				t.Fatal("failed session was served again, want a replacement")
			}
			if fake.CallCount() != 1 {
				t.Fatalf("RunHLS call count = %d, want 1", fake.CallCount())
			}
			raw, ok := app.HLS.sessions.Get(key)
			if !ok || raw != session {
				t.Fatal("replacement is not the cached session")
			}
			if _, statErr := os.Stat(oldDir); !os.IsNotExist(statErr) {
				t.Fatalf("failed session temp dir still exists (stat error %v)", statErr)
			}
		})
	}
}

// A seek whose replacement fails to plan keeps the window that was playing:
// the start retires superseded windows only after its plan succeeds. Once a
// replacement does plan, it retires the old window as before.
func TestGetOrCreateHLSSession_FailedReplacementKeepsSupersededWindow(t *testing.T) {
	app := setupTestApp(t)
	app.HLS.maxPersonalPerUser = 1
	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{
		hlsRunPlan(transcodeFixture),
		hlsRunPlan(transcodeFixture),
	}}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	userID := int64(100)

	oldSession, oldKey, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, userID)
	must.NoErr(t, err, "initial creation error")
	defer cleanupHLSSession(oldSession)

	// An audio ordinal the movie does not have fails planning.
	_, _, err = app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(9), PlaybackSession: testPlaybackSessionID, StartSec: 600}, userID)
	if _, invalid := errors.AsType[*hlsInvalidAudioSelectionError](err); !invalid {
		t.Fatalf("replacement error = %v, want an invalid audio selection", err)
	}
	if raw, cached := app.HLS.sessions.Get(oldKey); !cached || raw != oldSession {
		t.Fatal("a replacement that failed to plan ended the window that was playing")
	}
	if oldSession.stopped() {
		t.Fatal("a replacement that failed to plan stopped the playing window's FFmpeg")
	}
	app.HLS.personalMu.Lock()
	reserved := app.HLS.reservations[userID]
	app.HLS.personalMu.Unlock()
	if reserved != 0 {
		t.Fatalf("pending reservations after the failed replacement = %d, want 0", reserved)
	}

	// At a per-user cap of one, a seek that plans replaces the window rather
	// than being refused for it.
	newSession, newKey, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID, StartSec: 600}, userID)
	must.NoErr(t, err, "replacement creation error")
	defer cleanupHLSSession(newSession)
	if newKey == oldKey {
		t.Fatalf("replacement key %q must differ from the original", newKey)
	}
	if _, cached := app.HLS.sessions.Get(oldKey); cached {
		t.Fatal("the superseded window stayed cached after its replacement started")
	}
	if !oldSession.stopped() {
		t.Fatal("the superseded window's FFmpeg was not stopped")
	}
	if fake.CallCount() != 2 {
		t.Fatalf("RunHLS call count = %d, want 2", fake.CallCount())
	}
}

// A seek stops the window it supersedes before its own FFmpeg asks for a
// permit. Retiring the window only at commit would leave the pool full: the
// window is fresh, so reclaim skips it, and the seek would time out with 503.
func TestGetOrCreateHLSSession_SeekFreesSupersededPermitBeforeStarting(t *testing.T) {
	app := setupTestApp(t)
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(transcodeFixture)}}
	withTestHLSTranscodeAcquireWait(t, 50*time.Millisecond)

	app.HLS.cpuLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, 1)
	release := holdHLSTranscodePermit(t, app, hlsTranscodePoolCPU)
	var releaseOnce sync.Once
	releasePermit := func() { releaseOnce.Do(release) }
	defer releasePermit()

	userID := int64(100)
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	oldKey := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, userID)
	oldSession := &HLSSession{
		Media:           movieRef(movieID),
		FileID:          movieID,
		OwnerUserID:     userID,
		PlaybackSession: testPlaybackSessionID,
		TempDir:         t.TempDir(),
		Cancel:          releasePermit,
		TranscodePool:   hlsTranscodePoolCPU,
	}
	app.HLS.sessions.Set(oldKey, oldSession, hlsPersonalSessionTTL)

	session, _, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID, StartSec: 600}, userID)
	must.NoErr(t, err, "seek on a full pool returned error")
	defer cleanupHLSSession(session)
	if _, cached := app.HLS.sessions.Get(oldKey); cached {
		t.Fatal("the superseded window stayed cached after the seek")
	}
}

func TestGetOrCreateRoomHLSSession_RejectsDeletedRoomCacheHit(t *testing.T) {
	app := setupTestApp(t)

	const roomID = int64(52)
	key := roomHLSSessionKey(roomID)
	sentinel := &HLSSession{TempDir: "sentinel"}

	app.HLS.sessions.SetDefault(key, sentinel)
	app.HLS.stopRoom(roomID)

	session, err := app.GetOrCreateRoomHLSSession(context.Background(), roomID, 999, "720p_3mbps", 0, nil, nil)
	if err == nil {
		t.Fatal("expected deleted room cache hit to fail")
	}
	if !strings.Contains(err.Error(), "was deleted") {
		t.Fatalf("error = %v, want deletion message", err)
	}
	if session != nil {
		t.Fatal("expected no session for deleted room")
	}
	if _, ok := app.HLS.sessions.Get(key); ok {
		t.Fatal("expected deleted room cache hit to remain absent from cache")
	}
}

func TestWarmUpRoomHLSSession_FailsWhenMovieHasNoVideoStream(t *testing.T) {
	app := setupTestApp(t)

	movieID := createTestMovie(t, app, "Room No Video", "/tmp/room-no-video.mkv")
	_, err := app.DB.Exec(`UPDATE movies SET duration = 3600.0 WHERE id = ?`, movieID)
	must.NoErr(t, err, "set movie duration")

	_, err = app.GetOrCreateRoomHLSSession(context.Background(), 1, movieID, "720p_3mbps", 0, nil, nil)
	if err == nil {
		t.Fatal("expected error from warm-up when movie has no video streams")
	}
	if !strings.Contains(err.Error(), "no playable video track") {
		t.Errorf("error = %v, want mention of 'no playable video track'", err)
	}

	key := roomHLSSessionKey(1)
	if _, ok := app.HLS.sessions.Get(key); ok {
		t.Error("expected no cache entry when warm-up failed")
	}
}

func TestWarmUpRoomHLSSession_IdempotentWhenAlreadyCached(t *testing.T) {
	app := setupTestApp(t)

	const roomID = int64(7)
	key := roomHLSSessionKey(roomID)

	sentinel := &HLSSession{TempDir: "sentinel"}
	app.HLS.sessions.SetDefault(key, sentinel)

	_, err := app.GetOrCreateRoomHLSSession(context.Background(), roomID, 999, "1080p_8mbps", 0, nil, nil)
	must.NoErr(t, err, "unexpected error on second warm-up call")

	raw, ok := app.HLS.sessions.Get(key)
	if !ok {
		t.Fatal("expected session to still be in cache")
	}
	if raw.(*HLSSession).TempDir != "sentinel" {
		t.Error("expected sentinel session to be unchanged")
	}
}

func TestGetOrCreateRoomHLSSession_RemuxUnsafeFallsBackAndCachesRoomKey(t *testing.T) {
	app := setupTestApp(t)

	fake := &fakeFFmpeg{
		plans: []fakeFFmpegRunPlan{
			hlsRunPlan(unsafeRemuxFixture),
			hlsRunPlan(transcodeFixture),
		},
	}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	roomID := int64(77)

	session, err := app.GetOrCreateRoomHLSSession(
		context.Background(),
		roomID,
		movieID,
		helpers.HLS_PROFILE_REMUX,
		0,
		nil,
		nil,
	)
	must.NoErr(t, err, "GetOrCreateRoomHLSSession returned error")
	defer cleanupHLSSession(session)

	assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_REMUX, helpers.HLS_PROFILE_1080P_4MBPS)
	if session.CopyVideo {
		t.Fatal("CopyVideo = true, want false after room fallback")
	}

	key := roomHLSSessionKey(roomID)
	raw, ok := app.HLS.sessions.Get(key)
	if !ok {
		t.Fatalf("expected room session cache entry for key %q", key)
	}
	cachedSession, typeOK := raw.(*HLSSession)
	if !typeOK {
		t.Fatalf("cached session type = %T, want *HLSSession", raw)
	}
	if cachedSession != session {
		t.Fatal("expected cached room session to match returned session")
	}
}

func TestGetOrCreateRoomHLSSession_UsesPreloadedMovieAndAudioStreams(t *testing.T) {
	app := setupTestApp(t)

	fake := &fakeFFmpeg{
		plans: []fakeFFmpegRunPlan{
			hlsRunPlan(transcodeFixture),
		},
	}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	insertTestSecondaryAudioStream(t, app, movieID, "ac3", 448000, 6, "")

	movie, err := app.Queries.GetMovieByID(context.Background(), movieID)
	must.NoErr(t, err, "load movie")
	audioStreams, err := app.Queries.GetAudioStreamsByMovieID(context.Background(), movieID)
	must.NoErr(t, err, "load audio streams")

	// Deleting the rows pins that the warm-up serves from the preloaded slice:
	// a re-fetch would see zero audio streams and reject the audio track.
	_, err = app.DB.Exec(`DELETE FROM audio_streams WHERE movie_id = ?`, movieID)
	must.NoErr(t, err, "delete audio streams")

	session, err := app.GetOrCreateRoomHLSSession(
		context.Background(),
		91,
		movieID,
		helpers.HLS_PROFILE_720P_3MBPS,
		1,
		&movie,
		audioStreams,
	)
	must.NoErr(t, err, "GetOrCreateRoomHLSSession returned error")
	defer cleanupHLSSession(session)

	calls := assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_720P_3MBPS)
	if calls[0].AudioStreamIndex != 3 {
		t.Fatalf("AudioStreamIndex = %d, want 3 (absolute ffprobe index for ordinal 1)", calls[0].AudioStreamIndex)
	}
}

// One room session serves every member and each of their requests refreshes
// it, so a failed one used to stay until the room was deleted. The segment
// path keeps serving what it wrote; the next manifest request replaces it.
func TestGetOrCreateRoomHLSSession_ReplacesFailedSession(t *testing.T) {
	app := setupTestApp(t)
	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(transcodeFixture)}}
	app.FFmpeg = fake

	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	const roomID = int64(31)
	key := roomHLSSessionKey(roomID)
	oldDir := t.TempDir()
	old := &HLSSession{
		Media:   movieRef(movieID),
		FileID:  movieID,
		IsRoom:  true,
		TempDir: oldDir,
		Exited:  true,
		ExitErr: errors.New("exit status 1"),
	}
	app.HLS.sessions.Set(key, old, hlsRoomSessionTTL)

	segmentSession, found, err := app.HLS.roomAsset(roomID)
	if err != nil || !found || segmentSession != old {
		t.Fatalf("segment lookup = (%p, %v, %v), want the failed session", segmentSession, found, err)
	}

	session, err := app.GetOrCreateRoomHLSSession(context.Background(), roomID, movieID, helpers.HLS_PROFILE_720P_3MBPS, 0, nil, nil)
	must.NoErr(t, err, "GetOrCreateRoomHLSSession error")
	defer cleanupHLSSession(session)

	if session == old {
		t.Fatal("failed room session was served again, want a replacement")
	}
	if fake.CallCount() != 1 {
		t.Fatalf("RunHLS call count = %d, want 1", fake.CallCount())
	}
	raw, ok := app.HLS.sessions.Get(key)
	if !ok || raw != session {
		t.Fatal("replacement is not the cached room session")
	}
	if _, statErr := os.Stat(oldDir); !os.IsNotExist(statErr) {
		t.Fatalf("failed room session temp dir still exists (stat error %v)", statErr)
	}
}

func setTestVideoStreamColumns(t *testing.T, app *Application, movieID int64, profile, pixelFormat string, dvProfile, dvCompatibility sql.NullInt64) {
	t.Helper()
	_, err := app.DB.Exec(`
		UPDATE video_streams
		SET codec_profile = ?, pixel_format = ?, color_transfer = 'smpte2084', dv_profile = ?, dv_bl_signal_compatibility_id = ?
		WHERE movie_id = ?
	`, profile, pixelFormat, dvProfile, dvCompatibility, movieID)
	must.NoErr(t, err, "update video stream")
}

func TestCreateHLSSession_HEVCRemuxCopiesForADeclaringClient(t *testing.T) {
	app := setupTestApp(t)
	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{
		hlsRunPlan(fmp4testutil.Fixture{SafeVideo: true, HEVC: true, Segments: helpers.HLS_REMUX_PREVALIDATE_SEGMENTS}),
	}}
	app.FFmpeg = fake
	movieID := insertTestHLSMovieFixture(t, app, "hevc", 2160)
	setTestVideoStreamColumns(t, app, movieID, "Main 10", "yuv420p10le", sql.NullInt64{Int64: 7, Valid: true}, sql.NullInt64{Int64: 6, Valid: true})

	session, err := createTestHLSSessionWithVideoCodecs(app, context.Background(), movieID, helpers.HLS_PROFILE_REMUX, testIntPtr(0), helpers.HLSVideoCodecs{HEVC: true})
	must.NoErr(t, err, "createHLSSession returned error")
	defer cleanupHLSSession(session)

	if !session.CopyVideo || session.EffectiveProfile != helpers.HLS_PROFILE_REMUX {
		t.Fatalf("CopyVideo = %t, EffectiveProfile = %q; want a remux", session.CopyVideo, session.EffectiveProfile)
	}
	if session.TranscodePool != hlsTranscodePoolNone {
		t.Fatalf("TranscodePool = %s, want none: a copy holds no encode permit", session.TranscodePool)
	}
	calls := assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_REMUX)
	must.Eq(t, "RunHLS CopyVideoTag", calls[0].CopyVideoTag, "hvc1")

	if calls[0].TonemapHDR {
		t.Fatal("RunHLS TonemapHDR = true; a copy keeps HDR")
	}
}

func TestCreateHLSSession_HEVCRemuxFallsBack(t *testing.T) {
	t.Run("fragments that start on a trailing picture", func(t *testing.T) {
		app := setupTestApp(t)
		trailingPicture := fmp4testutil.Fixture{SafeVideo: false, HEVC: true, Segments: helpers.HLS_REMUX_PREVALIDATE_SEGMENTS}
		fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(trailingPicture), hlsRunPlan(transcodeFixture)}}
		app.FFmpeg = fake
		movieID := insertTestHLSMovieFixture(t, app, "hevc", 2160)
		setTestVideoStreamColumns(t, app, movieID, "Main 10", "yuv420p10le", sql.NullInt64{}, sql.NullInt64{})

		session, err := createTestHLSSessionWithVideoCodecs(app, context.Background(), movieID, helpers.HLS_PROFILE_REMUX, testIntPtr(0), helpers.HLSVideoCodecs{HEVC: true})
		must.NoErr(t, err, "createHLSSession returned error")
		defer cleanupHLSSession(session)

		calls := assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_REMUX, helpers.HLS_PROFILE_1080P_8MBPS)
		must.Eq(t, "session CopyVideo", session.CopyVideo, false)
		must.Eq(t, "fallback TonemapHDR", calls[1].TonemapHDR, true)
	})
}

func TestCreateHLSSession_ThrottleFollowsConfig(t *testing.T) {
	tests := []struct {
		name    string
		enabled bool
		isRoom  bool
		profile string
		plan    fakeFFmpegRunPlan
		want    bool
	}{
		{"enabled", true, false, helpers.HLS_PROFILE_720P_3MBPS, hlsRunPlan(transcodeFixture), true},
		{"disabled", false, false, helpers.HLS_PROFILE_720P_3MBPS, hlsRunPlan(transcodeFixture), false},
		// Rooms never rebase a seek into a new session.
		{"room", true, true, helpers.HLS_PROFILE_720P_3MBPS, hlsRunPlan(transcodeFixture), false},
		// Media3 flags a live playlist that stops growing as stuck.
		{"remux", true, false, helpers.HLS_PROFILE_REMUX, hlsRunPlan(safeRemuxFixture), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			app.HLS.throttleEnabled = tt.enabled
			app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{tt.plan}}
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

			session, err := createTestHLSSession(app, context.Background(), movieID, tt.profile, testIntPtr(0), testPlaybackSessionID, 0, tt.isRoom)
			must.NoErr(t, err, "createHLSSession returned error")
			defer cleanupHLSSession(session)

			must.Eq(t, "copy video", session.CopyVideo, tt.profile == helpers.HLS_PROFILE_REMUX)
			must.Eq(t, "has throttle", session.throttle != nil, tt.want)
			if tt.want {
				must.Eq(t, "throttle dir", session.throttle.tempDir, session.TempDir)
				// The fake has no process, so nothing is ever signalled.
				session.throttle.mu.Lock()
				started := session.throttle.signal != nil
				session.throttle.mu.Unlock()
				must.Eq(t, "started without a process", started, false)
			}
		})
	}
}

func TestDolbyCompensationFailureStopsPlan(t *testing.T) {
	app := setupTestApp(t)
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	failed := hlsRunPlan(safeRemuxFixture)
	failed.ExitErr = ffmpeg.ErrHLSAudioCompensation
	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{failed}}
	app.FFmpeg = fake
	session, err := createExplicitAudioResume(app, t.Context(), movieID)
	if session != nil || !errors.Is(err, errHLSSessionFailed) {
		t.Fatalf("failed compensation returned session %v and error %v", session, err)
	}
	calls := assertRunHLSProfiles(t, fake, helpers.HLS_PROFILE_REMUX)
	_, err = os.Stat(calls[0].OutDir)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed session left output: %v", err)
	}
}
