package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/fakebin"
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
