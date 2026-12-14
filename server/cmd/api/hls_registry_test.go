package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"

	"github.com/patrickmn/go-cache"
)

// newTestHLSRegistry builds a registry with no Application, database or FFmpeg:
// the tests below hand it stub creators.
func newTestHLSRegistry(t *testing.T) *hlsSessionRegistry {
	t.Helper()

	wait := &sync.WaitGroup{}
	root := t.TempDir()
	r := newHLSSessionRegistry(hlsRegistryConfig{
		Logger:                     slog.New(slog.DiscardHandler),
		Wait:                       wait,
		TranscodeRoot:              func() string { return root },
		MaxCPUTranscodes:           1,
		MaxHWTranscodes:            1,
		MaxPersonalSessionsPerUser: hlsMaxPersonalSessionsPerUserDefault,
	})
	t.Cleanup(func() {
		r.shutdown()
		wait.Wait()
	})
	return r
}

func testHLSWindow(ownerUserID int64, movieID int64, playbackSession string) hlsPlaybackWindow {
	return hlsPlaybackWindow{ownerUserID: ownerUserID, media: movieRef(movieID), playbackSession: playbackSession}
}

func stubHLSSession(t *testing.T, window hlsPlaybackWindow) *HLSSession {
	t.Helper()

	return &HLSSession{
		Media:           window.media,
		FileID:          window.media.ID,
		OwnerUserID:     window.ownerUserID,
		PlaybackSession: window.playbackSession,
		TempDir:         t.TempDir(),
	}
}

// planOnly wraps a fixed start in the plan step getOrCreatePersonal expects.
func planOnly(start hlsSessionStart) func() (hlsSessionStart, error) {
	return func() (hlsSessionStart, error) { return start, nil }
}

func assertNoPersonalReservations(t *testing.T, r *hlsSessionRegistry) {
	t.Helper()

	r.personalMu.Lock()
	reserved, replacing, claimed := len(r.reservations), len(r.replacing), len(r.claimed)
	r.personalMu.Unlock()
	if reserved != 0 || replacing != 0 || claimed != 0 {
		t.Fatalf("reservations = %d, replaced windows = %d, claimed windows = %d, want none left", reserved, replacing, claimed)
	}
}

func TestHLSRegistryGetOrCreatePersonal_JoinsOneCreation(t *testing.T) {
	r := newTestHLSRegistry(t)
	window := testHLSWindow(100, 5, testPlaybackSessionID)
	created := stubHLSSession(t, window)
	created.OwnerUserID = 0

	var plans atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	plan := func() (hlsSessionStart, error) {
		if plans.Add(1) == 1 {
			close(entered)
		}
		<-release
		return func(context.Context, time.Duration) (*HLSSession, error) { return created, nil }, nil
	}

	const callers = 5
	results := make(chan *HLSSession, callers)
	var calls sync.WaitGroup
	call := func() {
		session, err := r.getOrCreatePersonal(t.Context(), "key", window, plan)
		if err != nil {
			t.Errorf("getOrCreatePersonal: %v", err)
		}
		results <- session
	}
	calls.Go(call)
	<-entered
	// The others arrive while the first is still planning. A follower that
	// skipped the flight would plan too, or hit the per-user cap.
	for range callers - 1 {
		calls.Go(call)
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	calls.Wait()
	close(results)

	for session := range results {
		if session != created {
			t.Fatalf("caller got %p, want the one created session %p", session, created)
		}
	}
	must.Eq(t, "plans run", plans.Load(), int32(1))
	must.Eq(t, "published owner", created.OwnerUserID, window.ownerUserID)
	if r.get("key") != created {
		t.Fatal("created session is not published under its key")
	}
	assertNoPersonalReservations(t, r)
}

// The first start meets a full pool: the owner's idle session in that pool is
// reclaimed and the same plan starts again, this time allowed to park.
func TestHLSRegistryGetOrCreatePersonal_ReclaimsIdlePermit(t *testing.T) {
	r := newTestHLSRegistry(t)
	window := testHLSWindow(100, 5, testPlaybackSessionID)

	idle := stubHLSSession(t, testHLSWindow(100, 6, testOtherPlaybackSessionID))
	idle.TranscodePool = hlsTranscodePoolCPU
	idleStopped := make(chan struct{})
	idle.Cancel = func() { close(idleStopped) }
	// Untouched for longer than the reclaim threshold.
	r.sessions.Set("idle", idle, hlsPersonalSessionTTL-time.Minute)

	created := stubHLSSession(t, window)
	var waits []time.Duration
	start := func(_ context.Context, acquireWait time.Duration) (*HLSSession, error) {
		waits = append(waits, acquireWait)
		if len(waits) == 1 {
			return nil, &hlsTranscodeCapacityError{Pool: hlsTranscodePoolCPU, MaxActive: 1}
		}
		return created, nil
	}

	session, err := r.getOrCreatePersonal(t.Context(), "key", window, planOnly(start))
	must.NoErr(t, err, "getOrCreatePersonal")
	if session != created {
		t.Fatal("did not return the session from the second start")
	}
	if len(waits) != 2 || waits[0] != 0 || waits[1] != hlsTranscodeAcquireWait {
		t.Fatalf("start waits = %v, want [0 %v]", waits, hlsTranscodeAcquireWait)
	}
	select {
	case <-idleStopped:
	default:
		t.Fatal("idle session was not stopped")
	}
	if r.get("idle") != nil {
		t.Fatal("idle session is still cached")
	}
}

// The plan fails, so the window it would have replaced keeps playing.
func TestHLSRegistryGetOrCreatePersonal_FailedPlanKeepsSupersededWindow(t *testing.T) {
	r := newTestHLSRegistry(t)
	window := testHLSWindow(100, 5, testPlaybackSessionID)
	playing := stubHLSSession(t, window)
	r.sessions.Set("playing", playing, hlsPersonalSessionTTL)

	planErr := errors.New("no plan")
	_, err := r.getOrCreatePersonal(t.Context(), "seek", window, func() (hlsSessionStart, error) {
		return nil, planErr
	})
	if !errors.Is(err, planErr) {
		t.Fatalf("err = %v, want the plan error", err)
	}
	if r.get("playing") != playing {
		t.Fatal("a failed replacement ended the window it would have superseded")
	}
	assertNoPersonalReservations(t, r)
}

type hlsCreateResult struct {
	session *HLSSession
	err     error
}

func goGetOrCreatePersonal(r *hlsSessionRegistry, ctx context.Context, key string, window hlsPlaybackWindow, plan func() (hlsSessionStart, error)) <-chan hlsCreateResult {
	result := make(chan hlsCreateResult, 1)
	go func() {
		session, err := r.getOrCreatePersonal(ctx, key, window, plan)
		result <- hlsCreateResult{session: session, err: err}
	}()
	return result
}

func awaitHLSCreate(t *testing.T, result <-chan hlsCreateResult) hlsCreateResult {
	t.Helper()
	select {
	case created := <-result:
		return created
	case <-time.After(5 * time.Second):
		t.Fatal("getOrCreatePersonal did not return")
		return hlsCreateResult{}
	}
}

// Two seeks of one window overlap and the older start finishes last (its
// FFmpeg was already running). It used to publish over the newer session and
// stop it, so the player lost the session it had just asked for.
func TestHLSRegistryGetOrCreatePersonal_OlderStartFinishingLastDoesNotReplaceNewer(t *testing.T) {
	r := newTestHLSRegistry(t)
	window := testHLSWindow(100, 5, testPlaybackSessionID)

	older := stubHLSSession(t, window)
	olderStopped := make(chan struct{})
	older.Cancel = func() { close(olderStopped) }
	entered := make(chan struct{})
	release := make(chan struct{})
	olderResult := goGetOrCreatePersonal(r, context.Background(), "start=10", window, planOnly(func(context.Context, time.Duration) (*HLSSession, error) {
		close(entered)
		<-release
		return older, nil
	}))
	<-entered

	newer := stubHLSSession(t, window)
	defer cleanupHLSSession(newer)
	session, err := r.getOrCreatePersonal(context.Background(), "start=20", window, planOnly(func(context.Context, time.Duration) (*HLSSession, error) {
		return newer, nil
	}))
	must.NoErr(t, err, "newer getOrCreatePersonal")
	if session != newer {
		t.Fatal("the newer request did not get its own session")
	}

	close(release)
	created := awaitHLSCreate(t, olderResult)
	if !errors.Is(created.err, errHLSWindowSuperseded) {
		t.Fatalf("older err = %v, want errHLSWindowSuperseded", created.err)
	}
	if r.get("start=20") != newer {
		t.Fatal("the older start replaced the newer session")
	}
	if r.get("start=10") != nil {
		t.Fatal("the older start was published")
	}
	select {
	case <-olderStopped:
	default:
		t.Fatal("the refused older session was not stopped")
	}
	assertNoPersonalReservations(t, r)
}

// An older start parked for a permit gives up as soon as a newer request for
// the window claims it, instead of holding the newer one behind its park.
// Requests that joined the older start's flight get the same answer and do
// not rerun it (which would cancel the newer start in turn).
func TestHLSRegistryGetOrCreatePersonal_NewerClaimEndsAnOlderParkedStart(t *testing.T) {
	r := newTestHLSRegistry(t)
	window := testHLSWindow(100, 5, testPlaybackSessionID)

	var olderStarts atomic.Int32
	parked := make(chan struct{})
	olderPlan := planOnly(func(ctx context.Context, _ time.Duration) (*HLSSession, error) {
		if olderStarts.Add(1) == 1 {
			close(parked)
		}
		<-ctx.Done()
		return nil, ctx.Err()
	})
	olderResult := goGetOrCreatePersonal(r, context.Background(), "start=10", window, olderPlan)
	<-parked
	joinedResult := goGetOrCreatePersonal(r, context.Background(), "start=10", window, olderPlan)
	time.Sleep(50 * time.Millisecond)

	newer := stubHLSSession(t, window)
	defer cleanupHLSSession(newer)
	session, err := r.getOrCreatePersonal(context.Background(), "start=20", window, planOnly(func(context.Context, time.Duration) (*HLSSession, error) {
		return newer, nil
	}))
	must.NoErr(t, err, "newer getOrCreatePersonal")
	if session != newer {
		t.Fatal("the newer request did not get its own session")
	}

	for name, result := range map[string]<-chan hlsCreateResult{"older": olderResult, "joined": joinedResult} {
		created := awaitHLSCreate(t, result)
		if !errors.Is(created.err, errHLSWindowSuperseded) {
			t.Fatalf("%s err = %v, want errHLSWindowSuperseded", name, created.err)
		}
	}
	must.Eq(t, "older starts", olderStarts.Load(), int32(1))
	if r.get("start=20") != newer {
		t.Fatal("the newer session is not published")
	}
	assertNoPersonalReservations(t, r)
}

// A seek back to the start of an overtaken flight, arriving after the newer
// claim and while that flight still unwinds, is the newest request: it starts
// its own flight rather than joining the doomed one and inheriting its 404.
func TestHLSRegistryGetOrCreatePersonal_RequestAfterTheClaimStartsAFreshFlight(t *testing.T) {
	r := newTestHLSRegistry(t)
	window := testHLSWindow(100, 5, testPlaybackSessionID)

	parked := make(chan struct{})
	unwind := make(chan struct{})
	firstResult := goGetOrCreatePersonal(r, context.Background(), "start=10", window, planOnly(func(ctx context.Context, _ time.Duration) (*HLSSession, error) {
		close(parked)
		<-ctx.Done()
		<-unwind
		return nil, ctx.Err()
	}))
	<-parked

	newer := stubHLSSession(t, window)
	newerStopped := make(chan struct{})
	newer.Cancel = func() { close(newerStopped) }
	_, err := r.getOrCreatePersonal(context.Background(), "start=20", window, planOnly(func(context.Context, time.Duration) (*HLSSession, error) {
		return newer, nil
	}))
	must.NoErr(t, err, "newer getOrCreatePersonal")

	back := stubHLSSession(t, window)
	defer cleanupHLSSession(back)
	backStarted := make(chan struct{})
	releaseBack := make(chan struct{})
	backResult := goGetOrCreatePersonal(r, context.Background(), "start=10", window, planOnly(func(context.Context, time.Duration) (*HLSSession, error) {
		close(backStarted)
		<-releaseBack
		return back, nil
	}))
	<-backStarted
	// The seek back's own claim passes the overtaken reservation again, which
	// must not forget the seek back's flight: a duplicate joins it.
	var duplicateStarts atomic.Int32
	duplicateResult := goGetOrCreatePersonal(r, context.Background(), "start=10", window, planOnly(func(context.Context, time.Duration) (*HLSSession, error) {
		duplicateStarts.Add(1)
		return stubHLSSession(t, window), nil
	}))
	time.Sleep(50 * time.Millisecond)
	close(releaseBack)
	created := awaitHLSCreate(t, backResult)
	close(unwind)
	must.NoErr(t, created.err, "seek back")
	if created.session != back {
		t.Fatal("the seek back joined the overtaken flight")
	}
	duplicate := awaitHLSCreate(t, duplicateResult)
	must.NoErr(t, duplicate.err, "duplicate")
	must.Eq(t, "duplicate starts", duplicateStarts.Load(), int32(0))
	if r.get("start=10") != back {
		t.Fatal("the seek back is not published")
	}
	select {
	case <-newerStopped:
	default:
		t.Fatal("the seek back did not retire the session it replaced")
	}
	first := awaitHLSCreate(t, firstResult)
	if !errors.Is(first.err, errHLSWindowSuperseded) {
		t.Fatalf("overtaken err = %v, want errHLSWindowSuperseded", first.err)
	}
	assertNoPersonalReservations(t, r)
}

// A joined request must not rerun an overtaken start just because the start's
// own client left before the newer claim: it would retire the newer session.
func TestHLSRegistryGetOrCreatePersonal_JoinerOfAnOvertakenStartDoesNotRerun(t *testing.T) {
	r := newTestHLSRegistry(t)
	window := testHLSWindow(100, 5, testPlaybackSessionID)
	firstCtx, leave := context.WithCancel(context.Background())
	defer leave()

	parked := make(chan struct{})
	unwind := make(chan struct{})
	var olderStarts atomic.Int32
	olderStart := planOnly(func(ctx context.Context, _ time.Duration) (*HLSSession, error) {
		if olderStarts.Add(1) == 1 {
			close(parked)
			<-ctx.Done()
			<-unwind
			return nil, ctx.Err()
		}
		return stubHLSSession(t, window), nil
	})
	first := goGetOrCreatePersonal(r, firstCtx, "start=10", window, olderStart)
	<-parked
	joined := goGetOrCreatePersonal(r, context.Background(), "start=10", window, olderStart)
	time.Sleep(50 * time.Millisecond)
	leave()

	newer := stubHLSSession(t, window)
	defer cleanupHLSSession(newer)
	_, err := r.getOrCreatePersonal(context.Background(), "start=20", window, planOnly(func(context.Context, time.Duration) (*HLSSession, error) {
		return newer, nil
	}))
	must.NoErr(t, err, "newer getOrCreatePersonal")
	close(unwind)

	awaitHLSCreate(t, first)
	rejoined := awaitHLSCreate(t, joined)
	if !errors.Is(rejoined.err, errHLSWindowSuperseded) {
		t.Fatalf("joined err = %v, want errHLSWindowSuperseded", rejoined.err)
	}
	must.Eq(t, "older starts", olderStarts.Load(), int32(1))
	if r.get("start=20") != newer {
		t.Fatal("the newer session was retired")
	}
	assertNoPersonalReservations(t, r)
}

// A start whose request ended while it met a full pool must not evict the
// owner's idle session in that pool for a session nobody will play.
func TestHLSRegistryGetOrCreatePersonal_EndedRequestReclaimsNothing(t *testing.T) {
	r := newTestHLSRegistry(t)
	window := testHLSWindow(100, 5, testPlaybackSessionID)

	idle := stubHLSSession(t, testHLSWindow(100, 6, testOtherPlaybackSessionID))
	idle.TranscodePool = hlsTranscodePoolCPU
	defer cleanupHLSSession(idle)
	r.sessions.Set("idle", idle, hlsPersonalSessionTTL-time.Minute)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var starts atomic.Int32
	_, err := r.getOrCreatePersonal(ctx, "key", window, planOnly(func(context.Context, time.Duration) (*HLSSession, error) {
		starts.Add(1)
		cancel()
		return nil, &hlsTranscodeCapacityError{Pool: hlsTranscodePoolCPU, MaxActive: 1}
	}))
	// Its cancellation, not the capacity error, so a live joined request
	// reruns the start.
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	must.Eq(t, "starts", starts.Load(), int32(1))
	if r.get("idle") != idle {
		t.Fatal("an ended request reclaimed the owner's idle session")
	}
	assertNoPersonalReservations(t, r)
}

// Retiring the window's cached session waits for its FFmpeg to stop; a request
// that ends meanwhile starts nothing.
func TestHLSRegistryGetOrCreatePersonal_RequestEndingDuringRetirementStartsNothing(t *testing.T) {
	r := newTestHLSRegistry(t)
	window := testHLSWindow(100, 5, testPlaybackSessionID)
	ctx, leave := context.WithCancel(context.Background())
	defer leave()

	displaced := stubHLSSession(t, window)
	displaced.Cancel = leave
	r.sessions.Set("start=10", displaced, hlsPersonalSessionTTL)

	var starts atomic.Int32
	_, err := r.getOrCreatePersonal(ctx, "start=20", window, planOnly(func(context.Context, time.Duration) (*HLSSession, error) {
		starts.Add(1)
		return stubHLSSession(t, window), nil
	}))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	must.Eq(t, "starts", starts.Load(), int32(0))
	if r.get("start=10") != nil {
		t.Fatal("the displaced session was not retired")
	}
	assertNoPersonalReservations(t, r)
}

// The reclaim waits for the idle session's teardown; a request that ends
// meanwhile does not take the permit that teardown freed.
func TestHLSRegistryGetOrCreatePersonal_RequestEndingDuringTheReclaimStartsNothing(t *testing.T) {
	r := newTestHLSRegistry(t)
	window := testHLSWindow(100, 5, testPlaybackSessionID)
	ctx, leave := context.WithCancel(context.Background())
	defer leave()

	idle := stubHLSSession(t, testHLSWindow(100, 6, testOtherPlaybackSessionID))
	idle.TranscodePool = hlsTranscodePoolCPU
	idle.Cancel = leave
	r.sessions.Set("idle", idle, hlsPersonalSessionTTL-time.Minute)

	var starts atomic.Int32
	_, err := r.getOrCreatePersonal(ctx, "key", window, planOnly(func(context.Context, time.Duration) (*HLSSession, error) {
		starts.Add(1)
		return nil, &hlsTranscodeCapacityError{Pool: hlsTranscodePoolCPU, MaxActive: 1}
	}))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	must.Eq(t, "starts", starts.Load(), int32(1))
	if r.get("idle") != nil {
		t.Fatal("the idle session was not reclaimed")
	}
	assertNoPersonalReservations(t, r)
}

// The older request's plan finishes after the newer one already claimed the
// window: it starts nothing and ends nothing.
func TestHLSRegistryGetOrCreatePersonal_PlanFinishingAfterANewerClaimStartsNothing(t *testing.T) {
	// The older request's own client may also have left before the newer
	// claim; a request joined to it must still not rerun the start, whether
	// the plan then succeeds or fails.
	for _, tc := range []struct {
		name       string
		clientLeft bool
		planFails  bool
	}{
		{name: "client still there"},
		{name: "client left, plan succeeds", clientLeft: true},
		{name: "client left, plan fails", clientLeft: true, planFails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestHLSRegistry(t)
			window := testHLSWindow(100, 5, testPlaybackSessionID)
			olderCtx, leave := context.WithCancel(context.Background())
			defer leave()

			planning := make(chan struct{}, 2)
			release := make(chan struct{})
			var plans atomic.Int32
			var olderStarted atomic.Bool
			olderPlan := func() (hlsSessionStart, error) {
				if plans.Add(1) > 1 {
					t.Error("the older start was planned again")
				}
				planning <- struct{}{}
				<-release
				if tc.planFails {
					return nil, context.Canceled
				}
				return func(context.Context, time.Duration) (*HLSSession, error) {
					olderStarted.Store(true)
					return stubHLSSession(t, window), nil
				}, nil
			}
			olderResult := goGetOrCreatePersonal(r, olderCtx, "start=10", window, olderPlan)
			<-planning
			joinedResult := goGetOrCreatePersonal(r, context.Background(), "start=10", window, olderPlan)
			time.Sleep(50 * time.Millisecond)
			if tc.clientLeft {
				leave()
			}

			newer := stubHLSSession(t, window)
			defer cleanupHLSSession(newer)
			_, err := r.getOrCreatePersonal(context.Background(), "start=20", window, planOnly(func(context.Context, time.Duration) (*HLSSession, error) {
				return newer, nil
			}))
			must.NoErr(t, err, "newer getOrCreatePersonal")

			close(release)
			awaitHLSCreate(t, olderResult)
			joined := awaitHLSCreate(t, joinedResult)
			if !errors.Is(joined.err, errHLSWindowSuperseded) {
				t.Fatalf("joined err = %v, want errHLSWindowSuperseded", joined.err)
			}
			must.Eq(t, "plans", plans.Load(), int32(1))
			if olderStarted.Load() {
				t.Fatal("the overtaken request started a session")
			}
			if r.get("start=20") != newer {
				t.Fatal("the overtaken request ended the newer session")
			}
			assertNoPersonalReservations(t, r)
		})
	}
}

func TestHLSRegistryShutdown_ExpiresDuringEviction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// No janitor. Only shutdown can sweep these entries.
		ctx, shutdown := context.WithCancel(t.Context())
		r := &hlsSessionRegistry{
			sessions:      cache.New(0, 0),
			shutdownCtx:   ctx,
			beginShutdown: shutdown,
			wait:          &sync.WaitGroup{},
		}
		r.sessions.OnEvicted(func(key string, value any) {
			must.Eq(t, "expired before shutdown", key, "expired")
			time.Sleep(2 * time.Second)
			r.wait.Go(func() { cleanupHLSSession(value.(*HLSSession)) })
		})

		expired := &HLSSession{TempDir: t.TempDir()}
		runCtx, cancel := context.WithCancel(t.Context())
		defer cancel()
		active := &HLSSession{TempDir: t.TempDir(), Cancel: cancel}
		active.throttle = newHLSThrottle(active.TempDir, nil)
		r.wait.Go(func() { active.throttle.run(runCtx, func() bool { return false }) })

		r.sessions.Set("expired", expired, time.Second)
		r.sessions.Set("active", active, 2*time.Second)
		time.Sleep(1500 * time.Millisecond)
		stopped := r.shutdown()
		must.Eq(t, "live sessions stopped", stopped, 1)
		drained := make(chan struct{})
		go func() {
			r.wait.Wait()
			close(drained)
		}()
		select {
		case <-drained:
		case <-time.After(time.Second):
			t.Fatal("shutdown left a throttle worker running")
		}
		for _, session := range []*HLSSession{expired, active} {
			must.Eq(t, "stopped", session.stopped(), true)
			_, err := os.Stat(session.TempDir)
			must.Eq(t, "output removed", os.IsNotExist(err), true)
		}
	})
}

// A start under way when shutdown begins is refused at publish and torn down,
// for personal sessions and rooms alike.
func TestHLSRegistryShutdown_RefusesInFlightCreation(t *testing.T) {
	cases := []struct {
		name   string
		create func(r *hlsSessionRegistry, start hlsSessionStart) error
	}{
		{
			name: "personal",
			create: func(r *hlsSessionRegistry, start hlsSessionStart) error {
				_, err := r.getOrCreatePersonal(context.Background(), "key", testHLSWindow(100, 5, testPlaybackSessionID), planOnly(start))
				return err
			},
		},
		{
			name: "room",
			create: func(r *hlsSessionRegistry, start hlsSessionStart) error {
				_, err := r.getOrCreateRoom(context.Background(), 7, func() (*HLSSession, error) { return start(context.Background(), 0) })
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestHLSRegistry(t)
			created := stubHLSSession(t, testHLSWindow(100, 5, testPlaybackSessionID))
			entered := make(chan struct{})
			release := make(chan struct{})
			start := func(context.Context, time.Duration) (*HLSSession, error) {
				close(entered)
				<-release
				return created, nil
			}

			result := make(chan error, 1)
			go func() { result <- tc.create(r, start) }()
			<-entered
			must.Eq(t, "sessions stopped", r.shutdown(), 0)
			close(release)

			err := waitForHLSSessionCleanupResult(t, result)
			if !errors.Is(err, errHLSShuttingDown) {
				t.Fatalf("err = %v, want errHLSShuttingDown", err)
			}
			must.Eq(t, "cached sessions", r.sessions.ItemCount(), 0)
			_, statErr := os.Stat(created.TempDir)
			if !os.IsNotExist(statErr) {
				t.Fatalf("refused session's temp dir still exists: %v", statErr)
			}
			assertNoPersonalReservations(t, r)
		})
	}
}

func TestHLSRegistryGetOrCreateRoom_StoppedRoomRefusesCreation(t *testing.T) {
	r := newTestHLSRegistry(t)
	r.stopRoom(7)

	created := false
	_, err := r.getOrCreateRoom(t.Context(), 7, func() (*HLSSession, error) {
		created = true
		return &HLSSession{IsRoom: true}, nil
	})
	if !errors.Is(err, errWatchRoomDeleted) {
		t.Fatalf("err = %v, want errWatchRoomDeleted", err)
	}
	if created {
		t.Fatal("a stopped room started a session")
	}
}

// A room deleted while its failed session is being torn down must not start
// FFmpeg for a replacement. The caller that tears it down meets the tombstone
// in the flight's lookup.
func TestHLSRegistryGetOrCreateRoom_DeletedDuringFailedTeardownRefusesCreation(t *testing.T) {
	r := newTestHLSRegistry(t)
	const roomID = int64(7)
	failed := &HLSSession{IsRoom: true, TempDir: t.TempDir(), Exited: true, ExitErr: errors.New("ffmpeg died")}
	cleanupStarted, releaseCleanup := blockHLSSessionCleanup(t, failed)
	r.sessions.SetDefault(roomHLSSessionKey(roomID), failed)

	var created atomic.Bool
	result := make(chan error, 1)
	go func() {
		_, err := r.getOrCreateRoom(context.Background(), roomID, func() (*HLSSession, error) {
			created.Store(true)
			return &HLSSession{IsRoom: true, TempDir: t.TempDir()}, nil
		})
		result <- err
	}()

	waitForHLSSessionCleanupToBlock(t, cleanupStarted, releaseCleanup)
	r.markRoomsDeleted([]int64{roomID})
	releaseCleanup()

	err := waitForHLSSessionCleanupResult(t, result)
	if !errors.Is(err, errWatchRoomDeleted) {
		t.Fatalf("err = %v, want errWatchRoomDeleted", err)
	}
	if created.Load() {
		t.Fatal("a room deleted during teardown started a session")
	}
}

func TestHLSRegistryClaim_RetiresOnlyTheSupersededWindow(t *testing.T) {
	r := newTestHLSRegistry(t)

	userID := int64(100)
	audioTrack := 0
	oldKey := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID}, userID)
	keepKey := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID, StartSec: 40}, userID)
	otherKey := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID, StartSec: 80}, userID+1)

	r.sessions.SetDefault(oldKey, &HLSSession{Media: movieRef(5), FileID: 5, OwnerUserID: userID, PlaybackSession: testPlaybackSessionID, TempDir: t.TempDir()})
	r.sessions.SetDefault(keepKey, &HLSSession{Media: movieRef(5), FileID: 5, OwnerUserID: userID, PlaybackSession: testPlaybackSessionID, TempDir: t.TempDir()})
	r.sessions.SetDefault(otherKey, &HLSSession{Media: movieRef(5), FileID: 5, OwnerUserID: userID + 1, PlaybackSession: testPlaybackSessionID, TempDir: t.TempDir()})

	reservation, err := r.reservePersonal(t.Context(), "", hlsPlaybackWindow{ownerUserID: userID, media: movieRef(5), playbackSession: testPlaybackSessionID})
	must.NoErr(t, err, "reservePersonal")
	defer reservation.release()
	must.NoErr(t, reservation.claim(keepKey), "claim")
	if _, ok := r.sessions.Get(oldKey); ok {
		t.Fatal("expected old same-owner window to be removed")
	}
	for _, key := range []string{keepKey, otherKey} {
		if _, ok := r.sessions.Get(key); !ok {
			t.Fatalf("expected session %q to remain", key)
		}
	}
}

func TestHLSRegistryStopPlayback_ReleasesLockBeforeTeardown(t *testing.T) {
	r := newTestHLSRegistry(t)

	userID := int64(100)
	audioTrack := 0
	key := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID}, userID)
	session := &HLSSession{
		Media:           movieRef(5),
		FileID:          5,
		OwnerUserID:     userID,
		PlaybackSession: testPlaybackSessionID,
		TempDir:         t.TempDir(),
	}
	cleanupStarted, releaseCleanup := blockHLSSessionCleanup(t, session)
	r.sessions.Set(key, session, hlsPersonalSessionTTL)
	resultCh := make(chan struct{}, 1)
	go func() {
		r.stopPlayback(hlsPlaybackWindow{ownerUserID: userID, media: movieRef(5), playbackSession: testPlaybackSessionID})
		resultCh <- struct{}{}
	}()

	waitForHLSSessionCleanupToBlock(t, cleanupStarted, releaseCleanup)
	_, cached := r.sessions.Get(key)
	if cached {
		releaseCleanup()
		t.Fatal("personal session remained cached while teardown was blocked")
	}
	lockPersonalDuringBlockedHLSTeardown(t, r, releaseCleanup, "explicit")
	r.personalMu.Unlock()

	releaseCleanup()
	waitForHLSSessionCleanupResult(t, resultCh)
	_, err := os.Stat(session.TempDir)
	if !os.IsNotExist(err) {
		t.Fatalf("personal session temp dir still exists after cleanup: %v", err)
	}
}

func TestHLSRegistryStopRoom(t *testing.T) {
	r := newTestHLSRegistry(t)

	t.Run("removes the cached session and tombstones the room", func(t *testing.T) {
		const roomID = int64(42)
		key := roomHLSSessionKey(roomID)
		r.sessions.SetDefault(key, &HLSSession{TempDir: t.TempDir()})

		r.stopRoom(roomID)

		if _, ok := r.sessions.Get(key); ok {
			t.Error("expected session to be removed from cache after cleanup")
		}
		if !roomTombstoned(r, roomID) {
			t.Error("expected cleanup to mark the room hls session as deleted")
		}
	})

	// A room can be closed before anyone ever started playback. The tombstone
	// still has to land, or a late warm-up would resurrect the deleted room.
	t.Run("tombstones a room that never had a session", func(t *testing.T) {
		const roomID = int64(99999)

		r.stopRoom(roomID)

		if !roomTombstoned(r, roomID) {
			t.Error("expected cleanup to tombstone a room with no cached session")
		}
	})
}

func TestHLSRegistryDeleteLocked(t *testing.T) {
	r := newTestHLSRegistry(t)

	t.Run("returns nil for a key that is not cached", func(t *testing.T) {
		if session := r.deleteLocked("missing"); session != nil {
			t.Fatalf("deleteLocked() = %v, want nil", session)
		}
	})

	t.Run("returns and removes a cached session", func(t *testing.T) {
		session := &HLSSession{Media: movieRef(5), FileID: 5, TempDir: t.TempDir()}
		r.sessions.SetDefault("live", session)

		if got := r.deleteLocked("live"); got != session {
			t.Fatalf("deleteLocked() = %v, want the cached session", got)
		}
		if _, cached := r.sessions.Get("live"); cached {
			t.Fatal("expected the session to be removed from the cache")
		}
	})
}

func TestHLSRegistryInvalidateFile(t *testing.T) {
	r := newTestHLSRegistry(t)

	const roomA = int64(41)
	const roomB = int64(42)
	personalKeyA := HLSSessionKey(hlsRequestParams{Media: movieRef(1), Profile: "720p_3mbps", PlaybackSession: "session-a"}, 100)
	personalKeyB := HLSSessionKey(hlsRequestParams{Media: movieRef(2), Profile: "720p_3mbps", PlaybackSession: "session-b"}, 100)

	r.sessions.SetDefault(personalKeyA, &HLSSession{Media: movieRef(1), FileID: 1, TempDir: t.TempDir()})
	r.sessions.SetDefault(roomHLSSessionKey(roomA), &HLSSession{Media: movieRef(1), FileID: 1, IsRoom: true, TempDir: t.TempDir()})
	r.sessions.SetDefault(personalKeyB, &HLSSession{Media: movieRef(2), FileID: 2, TempDir: t.TempDir()})
	r.sessions.SetDefault(roomHLSSessionKey(roomB), &HLSSession{Media: movieRef(2), FileID: 2, IsRoom: true, TempDir: t.TempDir()})
	// Show files are numbered apart from movies, so a show file 1 is another file.
	episodeKey := HLSSessionKey(hlsRequestParams{Media: episodeRef(9), Profile: "720p_3mbps", PlaybackSession: "session-c"}, 100)
	r.sessions.SetDefault(episodeKey, &HLSSession{Media: episodeRef(9), FileID: 1, TempDir: t.TempDir()})

	r.invalidateFile(mediaKindMovie, 1)

	if _, ok := r.sessions.Get(personalKeyA); ok {
		t.Error("expected movie 1 personal session to be removed")
	}
	if _, ok := r.sessions.Get(roomHLSSessionKey(roomA)); ok {
		t.Error("expected movie 1 room session to be removed")
	}
	if _, ok := r.sessions.Get(personalKeyB); !ok {
		t.Error("expected movie 2 personal session to survive")
	}
	if _, ok := r.sessions.Get(episodeKey); !ok {
		t.Error("expected the episode session on show file 1 to survive")
	}
	if _, ok := r.sessions.Get(roomHLSSessionKey(roomB)); !ok {
		t.Error("expected movie 2 room session to survive")
	}

	// The room was not deleted, so no tombstone: the next manifest request
	// must be able to recreate the session instead of erroring.
	session, ok, err := r.roomAsset(roomA)
	if err != nil {
		t.Fatalf("expected no tombstone error for invalidated room, got %v", err)
	}
	if ok || session != nil {
		t.Fatal("expected invalidated room session to be absent, not active")
	}
}

// Reclaim frees a permit for the waiter that asked. Killing an idle hardware
// encode frees nothing a CPU waiter can use, so only the requested pool is
// searched.
func TestHLSRegistryReclaimIdlePersonal_OnlyReclaimsTheRequestedPool(t *testing.T) {
	r := newTestHLSRegistry(t)

	userID := int64(100)
	key := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testOtherPlaybackSessionID}, userID)
	canceled := make(chan struct{})
	session := &HLSSession{
		Media:           movieRef(5),
		FileID:          5,
		OwnerUserID:     userID,
		PlaybackSession: testOtherPlaybackSessionID,
		TempDir:         t.TempDir(),
		TranscodePool:   hlsTranscodePoolHardware,
		Cancel:          func() { close(canceled) },
	}
	r.sessions.Set(key, session, hlsPersonalSessionTTL-hlsIdlePermitReclaimThreshold-time.Second)

	if r.reclaimIdlePersonal(userID, hlsTranscodePoolCPU) {
		t.Fatal("an idle hardware session was reclaimed for a CPU waiter")
	}
	if _, cached := r.sessions.Get(key); !cached {
		t.Fatal("expected the hardware session to stay cached")
	}

	if !r.reclaimIdlePersonal(userID, hlsTranscodePoolHardware) {
		t.Fatal("idle hardware session was not reclaimed for a hardware waiter")
	}
	if _, cached := r.sessions.Get(key); cached {
		t.Fatal("reclaimed hardware session remained cached")
	}
	select {
	case <-canceled:
	default:
		t.Fatal("reclaim did not stop the hardware session")
	}
}

func TestHLSRegistryReclaimIdlePersonal_ReleasesLockBeforeTeardown(t *testing.T) {
	r := newTestHLSRegistry(t)

	userID := int64(100)
	movieID := int64(5)
	key := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, PlaybackSession: testOtherPlaybackSessionID}, userID)
	session := &HLSSession{
		Media:           movieRef(movieID),
		FileID:          movieID,
		OwnerUserID:     userID,
		PlaybackSession: testOtherPlaybackSessionID,
		TempDir:         t.TempDir(),
		TranscodePool:   hlsTranscodePoolCPU,
	}
	cleanupStarted, releaseCleanup := blockHLSSessionCleanup(t, session)
	r.sessions.Set(
		key,
		session,
		hlsPersonalSessionTTL-hlsIdlePermitReclaimThreshold-time.Second,
	)
	resultCh := make(chan bool, 1)
	go func() {
		resultCh <- r.reclaimIdlePersonal(userID, hlsTranscodePoolCPU)
	}()

	waitForHLSSessionCleanupToBlock(t, cleanupStarted, releaseCleanup)
	_, cached := r.sessions.Get(key)
	if cached {
		releaseCleanup()
		t.Fatal("idle session remained cached while teardown was blocked")
	}
	lockPersonalDuringBlockedHLSTeardown(t, r, releaseCleanup, "idle-session")
	r.personalMu.Unlock()

	releaseCleanup()
	reclaimed := waitForHLSSessionCleanupResult(t, resultCh)
	if !reclaimed {
		t.Fatal("reclaimIdlePersonal returned false")
	}
	_, err := os.Stat(session.TempDir)
	if !os.IsNotExist(err) {
		t.Fatalf("idle session temp dir still exists after cleanup: %v", err)
	}
}

// Reclaim exists to free a transcode permit. A copy-video session never held
// one, so killing it would interrupt playback and buy nothing; an audio-only
// encode holds no permit either, so it is no more a candidate than a pure copy.
func TestHLSRegistryReclaimIdlePersonal_SkipsCopyVideo(t *testing.T) {
	tests := []struct {
		name  string
		audio *helpers.HLSResolvedAudioProfile
	}{
		{name: "SkipsCopyVideoSessions"},
		{name: "SkipsCopyVideoAudioEncode", audio: &helpers.HLSResolvedAudioProfile{Codec: helpers.HLSAudioCodecAAC, Channels: 2}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newTestHLSRegistry(t)

			userID := int64(100)
			key := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: testIntPtr(0), PlaybackSession: testOtherPlaybackSessionID}, userID)
			session := &HLSSession{
				Media:                 movieRef(5),
				FileID:                5,
				OwnerUserID:           userID,
				PlaybackSession:       testOtherPlaybackSessionID,
				TempDir:               t.TempDir(),
				CopyVideo:             true,
				TranscodePool:         hlsTranscodePoolNone,
				EffectiveAudioProfile: tt.audio,
			}
			r.sessions.Set(key, session, hlsPersonalSessionTTL-hlsIdlePermitReclaimThreshold-time.Second)

			reclaimed := r.reclaimIdlePersonal(userID, hlsTranscodePoolCPU)
			if reclaimed {
				t.Fatal("an idle copy-video session was reclaimed")
			}
			_, cached := r.sessions.Get(key)
			if !cached {
				t.Fatal("expected the copy-video session to stay cached")
			}
		})
	}
}

func TestHLSRegistryRefresh_DoesNotReinsertEvictedPersonalSession(t *testing.T) {
	r := newTestHLSRegistry(t)

	audioTrack := 0
	key := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID}, 100)
	session := &HLSSession{
		Media:  movieRef(5),
		FileID: 5, OwnerUserID: 100, PlaybackSession: testPlaybackSessionID,
	}
	r.sessions.Set(key, session, time.Minute)
	r.stopPlayback(hlsPlaybackWindow{ownerUserID: 100, media: movieRef(5), playbackSession: testPlaybackSessionID})

	refreshed := r.refresh(key, session)
	if refreshed {
		t.Fatal("evicted personal session was refreshed")
	}
	_, cached := r.sessions.Get(key)
	if cached {
		t.Fatal("evicted personal session was reinserted")
	}
}

func TestHLSRegistryRefresh_PersonalAndRoomTTLs(t *testing.T) {
	r := newTestHLSRegistry(t)

	audioTrack := 0
	personalKey := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_REMUX, AudioTrack: &audioTrack, PlaybackSession: testPlaybackSessionID}, 100)
	roomKey := roomHLSSessionKey(9)
	personalSession := &HLSSession{Media: movieRef(5), FileID: 5, OwnerUserID: 100, PlaybackSession: testPlaybackSessionID}

	before := time.Now()
	r.sessions.Set(personalKey, personalSession, time.Minute)
	r.sessions.Set(roomKey, &HLSSession{Media: movieRef(5), FileID: 5, IsRoom: true}, time.Minute)
	r.refresh(personalKey, personalSession)
	_, found, err := r.roomAsset(9)
	must.NoErr(t, err, "roomAsset")
	must.Eq(t, "room session found", found, true)
	after := time.Now()

	items := r.sessions.Items()
	checks := []struct {
		key string
		ttl time.Duration
	}{
		{personalKey, hlsPersonalSessionTTL},
		{roomKey, hlsRoomSessionTTL},
	}
	for _, check := range checks {
		item, ok := items[check.key]
		if !ok {
			t.Fatalf("expected session %q to be cached", check.key)
		}
		expiration := time.Unix(0, item.Expiration)
		expiresTooEarly := expiration.Before(before.Add(check.ttl))
		expiresTooLate := expiration.After(after.Add(check.ttl))
		if expiresTooEarly || expiresTooLate {
			t.Fatalf("session %q expires at %v, want ~%v after refresh", check.key, expiration, check.ttl)
		}
	}
}

// Two of one owner's clients seeking at once each leave their own window outside the
// cap, and neither counts the other's superseded window beside the
// reservation that stands in for it, so neither evicts the other's window.
func TestHLSRegistryReservePersonal_ConcurrentReplacementsKeepEachOthersWindows(t *testing.T) {
	r := newTestHLSRegistry(t)
	r.maxPersonalPerUser = 2

	userID := int64(100)
	firstKey := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_720P_3MBPS, PlaybackSession: testPlaybackSessionID}, userID)
	secondKey := HLSSessionKey(hlsRequestParams{Media: movieRef(6), Profile: helpers.HLS_PROFILE_720P_3MBPS, PlaybackSession: testOtherPlaybackSessionID}, userID)
	for key, session := range map[string]*HLSSession{
		firstKey:  {Media: movieRef(5), FileID: 5, OwnerUserID: userID, PlaybackSession: testPlaybackSessionID, TempDir: t.TempDir(), Exited: true},
		secondKey: {Media: movieRef(6), FileID: 6, OwnerUserID: userID, PlaybackSession: testOtherPlaybackSessionID, TempDir: t.TempDir(), Exited: true},
	} {
		defer cleanupHLSSession(session)
		r.sessions.Set(key, session, hlsPersonalSessionTTL)
	}

	first, err := r.reservePersonal(t.Context(), "", hlsPlaybackWindow{ownerUserID: userID, media: movieRef(5), playbackSession: testPlaybackSessionID})
	must.NoErr(t, err, "first replacement reservation error")
	second, err := r.reservePersonal(t.Context(), "", hlsPlaybackWindow{ownerUserID: userID, media: movieRef(6), playbackSession: testOtherPlaybackSessionID})
	must.NoErr(t, err, "second replacement reservation error")

	// Both plans fail.
	first.release()
	second.release()

	for _, key := range []string{firstKey, secondKey} {
		if _, cached := r.sessions.Get(key); !cached {
			t.Fatalf("overlapping replacements that failed removed %q", key)
		}
	}
	r.personalMu.Lock()
	reserved, replacing := len(r.reservations), len(r.replacing)
	r.personalMu.Unlock()
	if reserved != 0 || replacing != 0 {
		t.Fatalf("after release: %d owners with reservations, %d replaced windows; want 0 and 0", reserved, replacing)
	}
}

// With every slot already held by an in-flight reservation, evicting cached
// sessions cannot make room. The eviction loop used to run anyway: it killed
// each of the owner's cached sessions in turn and then refused the request.
func TestHLSRegistryReservePersonal_ReservationsAtLimitKeepCachedSessions(t *testing.T) {
	r := newTestHLSRegistry(t)
	r.maxPersonalPerUser = 2

	userID := int64(100)
	keys := []string{
		HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_720P_3MBPS, PlaybackSession: testPlaybackSessionID}, userID),
		HLSSessionKey(hlsRequestParams{Media: movieRef(6), Profile: helpers.HLS_PROFILE_720P_3MBPS, PlaybackSession: testPlaybackSessionID}, userID),
	}
	for i, key := range keys {
		session := &HLSSession{
			Media:           movieRef(int64(5 + i)),
			FileID:          int64(5 + i),
			OwnerUserID:     userID,
			PlaybackSession: testPlaybackSessionID,
			TempDir:         t.TempDir(),
			Exited:          true,
		}
		defer cleanupHLSSession(session)
		r.sessions.Set(key, session, hlsPersonalSessionTTL)
	}
	r.reservations[userID] = 2

	_, err := r.reservePersonal(t.Context(), "", hlsPlaybackWindow{ownerUserID: userID, media: movieRef(7), playbackSession: "11111111-2222-3333-4444-555555555555"})
	_, atPersonalCapacity := errors.AsType[*hlsPersonalSessionCapacityError](err)
	if !atPersonalCapacity {
		t.Fatalf("error = %v, want personal-session capacity error", err)
	}

	for _, key := range keys {
		if _, cached := r.sessions.Get(key); !cached {
			t.Fatalf("cached session %q was evicted although eviction could not make room", key)
		}
	}
	r.personalMu.Lock()
	reserved := r.reservations[userID]
	r.personalMu.Unlock()
	if reserved != 2 {
		t.Fatalf("pending reservations = %d, want 2", reserved)
	}
}

// Superseded windows do not count against the per-user cap, so admitting a
// seek never evicts the owner's other playback for room the seek frees itself.
func TestHLSRegistryReservePersonal_SupersededWindowsDoNotCountAgainstCap(t *testing.T) {
	r := newTestHLSRegistry(t)
	r.maxPersonalPerUser = 2

	userID := int64(100)
	sameKey := HLSSessionKey(hlsRequestParams{Media: movieRef(5), Profile: helpers.HLS_PROFILE_720P_3MBPS, PlaybackSession: testPlaybackSessionID}, userID)
	otherKey := HLSSessionKey(hlsRequestParams{Media: movieRef(6), Profile: helpers.HLS_PROFILE_720P_3MBPS, PlaybackSession: testOtherPlaybackSessionID}, userID)
	for key, session := range map[string]*HLSSession{
		sameKey:  {Media: movieRef(5), FileID: 5, OwnerUserID: userID, PlaybackSession: testPlaybackSessionID, TempDir: t.TempDir(), Exited: true},
		otherKey: {Media: movieRef(6), FileID: 6, OwnerUserID: userID, PlaybackSession: testOtherPlaybackSessionID, TempDir: t.TempDir(), Exited: true},
	} {
		defer cleanupHLSSession(session)
		r.sessions.Set(key, session, hlsPersonalSessionTTL)
	}

	reservation, err := r.reservePersonal(t.Context(), "", hlsPlaybackWindow{ownerUserID: userID, media: movieRef(5), playbackSession: testPlaybackSessionID})
	must.NoErr(t, err, "reservePersonal returned error")
	reservation.release()

	for _, key := range []string{sameKey, otherKey} {
		if _, cached := r.sessions.Get(key); !cached {
			t.Fatalf("admission removed %q", key)
		}
	}
}

func TestHLSRegistryReservePersonal_UpdatesCapacityBeforeBlockingTeardown(t *testing.T) {
	r := newTestHLSRegistry(t)
	r.maxPersonalPerUser = 1

	userID := int64(100)
	movieID := int64(5)
	oldKey := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, PlaybackSession: testOtherPlaybackSessionID}, userID)
	oldSession := &HLSSession{
		Media:           movieRef(movieID),
		FileID:          movieID,
		OwnerUserID:     userID,
		PlaybackSession: testOtherPlaybackSessionID,
		TempDir:         t.TempDir(),
	}
	cleanupStarted, releaseCleanup := blockHLSSessionCleanup(t, oldSession)
	r.sessions.Set(oldKey, oldSession, hlsPersonalSessionTTL)

	type result struct {
		reservation *hlsPersonalSessionReservation
		err         error
	}
	resultCh := make(chan result, 1)
	go func() {
		reservation, err := r.reservePersonal(t.Context(), "", hlsPlaybackWindow{ownerUserID: userID, media: movieRef(movieID), playbackSession: testPlaybackSessionID})
		resultCh <- result{reservation: reservation, err: err}
	}()

	waitForHLSSessionCleanupToBlock(t, cleanupStarted, releaseCleanup)
	_, cached := r.sessions.Get(oldKey)
	if cached {
		releaseCleanup()
		t.Fatal("capacity victim remained cached while teardown was blocked")
	}
	lockPersonalDuringBlockedHLSTeardown(t, r, releaseCleanup, "capacity-victim")
	reserved := r.reservations[userID]
	r.personalMu.Unlock()
	if reserved != 1 {
		releaseCleanup()
		t.Fatalf("pending reservations during teardown = %d, want 1", reserved)
	}

	releaseCleanup()
	reserveResult := waitForHLSSessionCleanupResult(t, resultCh)
	if reserveResult.err != nil {
		t.Fatalf("reservePersonal returned error: %v", reserveResult.err)
	}
	reserveResult.reservation.release()
	// The victim's output is deleted in the background, off the start path.
	r.wait.Wait()
	_, err := os.Stat(oldSession.TempDir)
	if !os.IsNotExist(err) {
		t.Fatalf("capacity victim temp dir still exists after cleanup: %v", err)
	}
}

// A start waits for the window it supersedes to stop, since that frees the
// permit and the CPU the new FFmpeg needs, but not for its output to be
// deleted, which the background teardown does with the same single stop.
func TestHLSRegistryRetireDisplaced_StopsInLineAndDeletesInTheBackground(t *testing.T) {
	r := newTestHLSRegistry(t)

	cmd := exec.Command(os.Args[0], "-test.run=^TestListenForShutdown_HLSProcessHelper$")
	cmd.Env = append(os.Environ(), listenForShutdownHLSProcessHelperEnv+"=1")
	err := cmd.Start()
	must.NoErr(t, err, "start stand-in FFmpeg")
	session := &HLSSession{TempDir: t.TempDir(), Cmd: cmd}
	var cancels atomic.Int32
	session.Cancel = func() {
		cancels.Add(1)
		_ = cmd.Process.Kill()
	}
	go func() {
		waitErr := cmd.Wait()
		session.ExitMu.Lock()
		session.Exited = true
		session.ExitErr = waitErr
		session.ExitMu.Unlock()
	}()

	r.retireDisplaced([]*HLSSession{session, nil})

	exited, _ := session.exitStatus()
	if !exited || !session.stopped() {
		t.Fatalf("retire returned with exited=%v stopped=%v, want a stopped and exited FFmpeg", exited, session.stopped())
	}
	r.wait.Wait()
	_, err = os.Stat(session.TempDir)
	if !os.IsNotExist(err) {
		t.Fatalf("superseded session temp dir still exists after the background teardown: %v", err)
	}
	if cancels.Load() != 1 {
		t.Fatalf("FFmpeg was canceled %d times, want once", cancels.Load())
	}
}

func TestHLSRegistryStoreRoom_RejectsDeletedRoom(t *testing.T) {
	r := newTestHLSRegistry(t)

	const roomID = int64(24)
	key := roomHLSSessionKey(roomID)

	tempDir := t.TempDir()
	session := &HLSSession{TempDir: tempDir}

	r.stopRoom(roomID)

	err := r.storeRoom(roomID, session)
	if err == nil {
		t.Fatal("expected deleted room session storage to fail")
	}
	if !strings.Contains(err.Error(), "was deleted") {
		t.Fatalf("error = %v, want deletion message", err)
	}
	if _, ok := r.sessions.Get(key); ok {
		t.Fatal("expected no cached session for deleted room")
	}
	_, statErr := os.Stat(tempDir)
	if !os.IsNotExist(statErr) {
		t.Fatalf("expected temp dir cleanup, stat err = %v", statErr)
	}
}

// go-cache fires OnEvicted from Delete and DeleteExpired but not from Set, so
// overwriting a key whose entry expired before the janitor swept it dropped the
// old session with no teardown: its FFmpeg process ran on to the end of the
// movie and its temp dir survived until the next boot sweep.
func TestHLSRegistryStoreRoom_TearsDownAnExpiredPredecessor(t *testing.T) {
	r := newTestHLSRegistry(t)

	const roomID = int64(77)
	key := roomHLSSessionKey(roomID)

	staleDir := t.TempDir()
	stale := &HLSSession{TempDir: staleDir, IsRoom: true}
	r.sessions.Set(key, stale, time.Millisecond)
	time.Sleep(5 * time.Millisecond)

	replacement := &HLSSession{TempDir: t.TempDir(), IsRoom: true}
	err := r.storeRoom(roomID, replacement)
	must.NoErr(t, err, "unexpected error storing the replacement session")

	// Eviction hands teardown to a goroutine so the sweep never blocks on
	// FFmpeg exiting, so the removal is observed rather than assumed.
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, statErr := os.Stat(staleDir)
		if os.IsNotExist(statErr) {
			break
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("expected the superseded session's temp dir to be removed, stat err = %v", statErr)
		}
		time.Sleep(5 * time.Millisecond)
	}

	raw, ok := r.sessions.Get(key)
	if !ok {
		t.Fatal("expected the replacement session to be cached")
	}
	if raw != replacement {
		t.Fatalf("cached session = %v, want the replacement", raw)
	}
}

func TestHLSRegistryEviction_DoesNotWaitForTeardown(t *testing.T) {
	r := newTestHLSRegistry(t)

	session := &HLSSession{TempDir: t.TempDir()}
	cleanupStarted, releaseCleanup := blockHLSSessionCleanup(t, session)
	r.sessions.Set("expired-session", session, time.Millisecond)
	time.Sleep(5 * time.Millisecond)

	deleteDone := make(chan struct{})
	go func() {
		r.sessions.DeleteExpired()
		close(deleteDone)
	}()
	waitForHLSSessionCleanupToBlock(t, cleanupStarted, releaseCleanup)
	select {
	case <-deleteDone:
	case <-time.After(time.Second):
		releaseCleanup()
		t.Fatal("DeleteExpired waited for HLS session teardown")
	}
	_, cached := r.sessions.Get("expired-session")
	if cached {
		releaseCleanup()
		t.Fatal("expired session remained cached while teardown was blocked")
	}

	releaseCleanup()
	cleanupHLSSession(session)
	_, err := os.Stat(session.TempDir)
	if !os.IsNotExist(err) {
		t.Fatalf("expired session temp dir still exists after cleanup: %v", err)
	}
}

// The key itself separates media kinds (TestHLSSessionKey); access checks
// must too, so a movie ref never reaches an episode session with the same id.
func TestCanAccessPersonalHLSSession_SeparatesMediaKinds(t *testing.T) {
	session := &HLSSession{Media: episodeRef(9), OwnerUserID: 1}
	if canAccessPersonalHLSSession(session, movieRef(9), 1) {
		t.Fatal("a movie ref must not access an episode session")
	}
	if !canAccessPersonalHLSSession(session, episodeRef(9), 1) {
		t.Fatal("the episode ref must access its own session")
	}
}

func TestHLSRegistryReservationCommit_UpdatesAccountingBeforeBlockingTeardown(t *testing.T) {
	r := newTestHLSRegistry(t)

	userID := int64(100)
	movieID := int64(5)
	oldKey := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, PlaybackSession: testPlaybackSessionID}, userID)
	newKey := HLSSessionKey(hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, PlaybackSession: testPlaybackSessionID, StartSec: 30}, userID)
	oldSession := &HLSSession{
		Media:           movieRef(movieID),
		FileID:          movieID,
		OwnerUserID:     userID,
		PlaybackSession: testPlaybackSessionID,
		TempDir:         t.TempDir(),
	}
	newSession := &HLSSession{
		Media:           movieRef(movieID),
		FileID:          movieID,
		OwnerUserID:     userID,
		PlaybackSession: testPlaybackSessionID,
		TempDir:         t.TempDir(),
		Exited:          true,
	}
	defer cleanupHLSSession(newSession)
	cleanupStarted, releaseCleanup := blockHLSSessionCleanup(t, oldSession)
	r.sessions.Set(oldKey, oldSession, hlsPersonalSessionTTL)
	window := hlsPlaybackWindow{ownerUserID: userID, media: movieRef(movieID), playbackSession: testPlaybackSessionID}
	reservation, reserveErr := r.reservePersonal(t.Context(), newKey, window)
	must.NoErr(t, reserveErr, "reservePersonal")
	commitDone := make(chan struct{})
	go func() {
		reservation.commit(newKey, newSession)
		close(commitDone)
	}()

	waitForHLSSessionCleanupToBlock(t, cleanupStarted, releaseCleanup)
	_, oldCached := r.sessions.Get(oldKey)
	if oldCached {
		releaseCleanup()
		t.Fatal("superseded session remained cached while teardown was blocked")
	}
	// The commit publishes the replacement after removing the old session,
	// under the lock: read the cache only once the lock is free.
	lockPersonalDuringBlockedHLSTeardown(t, r, releaseCleanup, "superseded")
	reserved := r.reservations[userID]
	raw, newCached := r.sessions.Get(newKey)
	r.personalMu.Unlock()
	if !newCached || raw != newSession {
		releaseCleanup()
		t.Fatal("replacement session was not cached before superseded teardown")
	}
	if reserved != 0 {
		releaseCleanup()
		t.Fatalf("pending reservations during superseded teardown = %d, want 0", reserved)
	}

	releaseCleanup()
	waitForHLSSessionCleanupResult(t, commitDone)
	// The superseded output is deleted in the background, off the start path.
	r.wait.Wait()
	_, err := os.Stat(oldSession.TempDir)
	if !os.IsNotExist(err) {
		t.Fatalf("superseded session temp dir still exists after cleanup: %v", err)
	}
}
