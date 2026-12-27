package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/ffmpeg/fmp4testutil"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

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
