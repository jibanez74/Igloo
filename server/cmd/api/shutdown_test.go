package main

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"igloo/cmd/internal/fakebin"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
	"igloo/cmd/internal/scanner"
	moviescanner "igloo/cmd/internal/scanner/movie"
	"igloo/cmd/internal/scanner/scannertest"
)

// exitOnCancel stands in for FFmpeg exiting when its session is stopped,
// which is what releases a request waiting on the session.
func exitOnCancel(session *HLSSession) {
	session.Cancel = func() {
		session.ExitMu.Lock()
		session.Exited = true
		session.ExitErr = errors.New("signal: killed")
		session.ExitMu.Unlock()
	}
}

// Once shutdown has begun, a session that started would have its FFmpeg run
// past the process; the refusal is the retryable 503 a restart deserves.
func TestHLSShutdown_RefusesNewSessionsWithRetryableError(t *testing.T) {
	app := setupTestApp(t)
	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(transcodeFixture)}}
	app.FFmpeg = fake
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

	app.HLS.shutdown()

	_, _, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, 100)
	if !errors.Is(err, errHLSShuttingDown) {
		t.Fatalf("GetOrCreateHLSSession err = %v, want errHLSShuttingDown", err)
	}
	if fake.CallCount() != 0 {
		t.Fatalf("RunHLS call count = %d, want 0 once shutdown began", fake.CallCount())
	}

	recorder := httptest.NewRecorder()
	writeHLSSessionError(recorder, err)
	if recorder.Code != http.StatusServiceUnavailable || recorder.Header().Get("Retry-After") == "" {
		t.Fatalf("shutdown refusal = %d (Retry-After %q), want a 503 with Retry-After",
			recorder.Code, recorder.Header().Get("Retry-After"))
	}
}

// A segment request long-polls for up to hlsSegmentWait. Shutdown used to stop
// sessions only after the HTTP server's graceful shutdown, which waited on
// exactly these requests for its whole 30 s budget.
func TestHLSShutdown_AnswersAWaitingSegmentAsALostSession(t *testing.T) {
	app := setupTestApp(t)
	session := &HLSSession{Media: movieRef(1), TempDir: t.TempDir()}
	exitOnCancel(session)
	app.HLS.sessions.Set("shutdown-test", session, hlsPersonalSessionTTL)

	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		recorder := httptest.NewRecorder()
		serveReadyHLSSegment(recorder, httptest.NewRequest(http.MethodGet, "/segment", nil), session, hlsSegmentFilename(3))
		answered <- recorder
	}()
	time.Sleep(50 * time.Millisecond)

	_, removed := app.HLS.shutdown()

	select {
	case recorder := <-answered:
		if recorder.Code != http.StatusNotFound || recorder.Header().Get(hlsSegmentStatusHeader) != "" {
			t.Fatalf("waiting segment = %d (%s %q), want the plain 404 of a lost session",
				recorder.Code, hlsSegmentStatusHeader, recorder.Header().Get(hlsSegmentStatusHeader))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the waiting segment request was not answered when shutdown stopped its session")
	}
	<-removed
	_, statErr := os.Stat(session.TempDir)
	if !os.IsNotExist(statErr) {
		t.Fatalf("session temp dir survived shutdown: %v", statErr)
	}
	if app.HLS.sessions.ItemCount() != 0 {
		t.Fatalf("HLS cache holds %d sessions after shutdown", app.HLS.sessions.ItemCount())
	}
}

// A creation already past its checks when shutdown empties the cache must not
// publish afterwards: nothing would ever stop it.
func TestHLSShutdown_RefusesACreationThatFinishesAfterIt(t *testing.T) {
	app := setupTestApp(t)
	started := make(chan struct{}, 1)
	proceed := make(chan struct{})
	plan := hlsRunPlan(transcodeFixture)
	plan.Started = started
	plan.Continue = proceed
	fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{plan}}
	app.FFmpeg = fake
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

	type createResult struct {
		session *HLSSession
		err     error
	}
	resultCh := make(chan createResult, 1)
	go func() {
		session, _, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, 100)
		resultCh <- createResult{session: session, err: err}
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("the creation never reached FFmpeg")
	}
	app.HLS.shutdown()
	close(proceed)

	var created createResult
	select {
	case created = <-resultCh:
	case <-time.After(2 * time.Second):
		t.Fatal("the creation never returned")
	}
	if !errors.Is(created.err, errHLSShuttingDown) || created.session != nil {
		t.Fatalf("creation finishing after shutdown = (%v, %v), want errHLSShuttingDown", created.session, created.err)
	}
	if app.HLS.sessions.ItemCount() != 0 {
		t.Fatal("a session was published after shutdown emptied the cache")
	}
	if len(app.HLS.reservations) != 0 {
		t.Fatalf("reservations left behind: %v", app.HLS.reservations)
	}
	if len(app.HLS.replacing) != 0 {
		t.Fatalf("replaced windows left behind: %v", app.HLS.replacing)
	}
	_, statErr := os.Stat(fake.Calls()[0].OutDir)
	if !os.IsNotExist(statErr) {
		t.Fatalf("the refused session's temp dir survived: %v", statErr)
	}
}

// A start parked on a full pool waits up to hlsTranscodeAcquireWait, and the
// permit it waits for would go to a session the shutdown is stopping.
func TestHLSShutdown_ReleasesAStartParkedOnAFullPool(t *testing.T) {
	app := setupTestApp(t)
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{{}}}
	withTestHLSTranscodeAcquireWait(t, 30*time.Second)
	app.HLS.cpuLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, 1)
	holdHLSTranscodePermit(t, app, hlsTranscodePoolCPU)
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

	resultCh := make(chan error, 1)
	go func() {
		_, _, err := app.GetOrCreateHLSSession(context.Background(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, 100)
		resultCh <- err
	}()
	select {
	case err := <-resultCh:
		t.Fatalf("the start resolved before shutdown: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	app.HLS.shutdown()

	select {
	case err := <-resultCh:
		if !errors.Is(err, errHLSShuttingDown) {
			t.Fatalf("parked start err = %v, want errHLSShuttingDown", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the parked start kept waiting for a permit through shutdown")
	}
}

func TestHLSShutdown_RefusesRoomPublication(t *testing.T) {
	app := setupTestApp(t)
	session := &HLSSession{IsRoom: true, TempDir: t.TempDir()}

	app.HLS.shutdown()

	err := app.HLS.storeRoom(7, 0, session)
	if !errors.Is(err, errHLSShuttingDown) {
		t.Fatalf("storeRoom err = %v, want errHLSShuttingDown", err)
	}
	if !session.stopped() {
		t.Fatal("the refused room session was not stopped")
	}
	if app.HLS.sessions.ItemCount() != 0 {
		t.Fatal("a room session was published after shutdown emptied the cache")
	}
}

// A session whose TTL ran out moments before shutdown is still in the cache
// until the janitor's next sweep, but Items no longer lists it and Flush drops
// it without OnEvicted, so its FFmpeg used to outlive the teardown.
func TestHLSShutdown_StopsASessionThatExpiredBeforeTheSweep(t *testing.T) {
	app := setupTestApp(t)
	session := &HLSSession{Media: movieRef(1), TempDir: t.TempDir()}
	app.HLS.sessions.Set("expired", session, time.Millisecond)
	time.Sleep(5 * time.Millisecond)

	app.HLS.shutdown()
	app.Wait.Wait()

	if !session.stopped() {
		t.Fatal("a session that expired before the sweep survived shutdown")
	}
	_, statErr := os.Stat(session.TempDir)
	if !os.IsNotExist(statErr) {
		t.Fatalf("the expired session's temp dir survived shutdown: %v", statErr)
	}
}

// A test that starts one must stop it, as a server stops its FFmpeg.
const standInFFmpegEnv = "GO_WANT_STAND_IN_FFMPEG"

func TestStandInFFmpegProcess(t *testing.T) {
	if os.Getenv(standInFFmpegEnv) != "1" {
		t.Skip("helper process only")
	}
	time.Sleep(30 * time.Second)
}

// startStandInFFmpeg returns a session whose process runs until it is stopped.
func startStandInFFmpeg(t *testing.T) *HLSSession {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestStandInFFmpegProcess$")
	cmd.Env = append(os.Environ(), standInFFmpegEnv+"=1")
	must.NoErr(t, cmd.Start(), "start stand-in FFmpeg")
	session := &HLSSession{Media: movieRef(1), TempDir: t.TempDir(), Cmd: cmd, Cancel: cancel}
	go func() {
		waitErr := cmd.Wait()
		session.ExitMu.Lock()
		session.Exited, session.ExitErr = true, waitErr
		session.ExitMu.Unlock()
	}()
	return session
}

type runningServer struct {
	app  *Application
	addr string
	// Receives what serveUntilShutdown returned.
	served       chan error
	loggerClosed atomic.Bool
}

// serveTestApp runs app the way main does, with handler, and returns once it
// listens.
func serveTestApp(t *testing.T, app *Application, handler http.Handler) *runningServer {
	t.Helper()
	server := &runningServer{app: app, served: make(chan error, 1)}
	listening := make(chan string, 1)
	app.Server = app.newServer()
	app.Server.Handler = handler
	app.Server.Addr = "127.0.0.1:0"
	app.Server.BaseContext = func(listener net.Listener) context.Context {
		listening <- listener.Addr().String()
		return context.Background()
	}
	closeLogger := app.LoggerCloser
	app.LoggerCloser = func() error {
		server.loggerClosed.Store(true)
		if closeLogger == nil {
			return nil
		}
		return closeLogger()
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		server.served <- app.serveUntilShutdown()
	}()
	// A test that failed before it stopped the server must not leave it to
	// catch the next test's signal.
	t.Cleanup(func() {
		_ = app.Server.Close()
		<-stopped
	})
	select {
	case server.addr = <-listening:
	case <-time.After(5 * time.Second):
		t.Fatal("the server never listened")
	}
	return server
}

// stop sends the signal a service manager does. The process is this one, which
// is safe because serveUntilShutdown subscribed before it listened.
func (s *runningServer) stop(t *testing.T) time.Duration {
	t.Helper()
	started := time.Now()
	must.NoErr(t, syscall.Kill(os.Getpid(), syscall.SIGTERM))
	return s.waitStopped(t, started)
}

func (s *runningServer) waitStopped(t *testing.T, started time.Time) time.Duration {
	t.Helper()
	select {
	case err := <-s.served:
		must.NoErr(t, err, "serveUntilShutdown")
	case <-time.After(shutdownGracePeriod + shutdownWorkLimit + 10*time.Second):
		t.Fatal("the server never stopped")
	}
	elapsed := time.Since(started)
	must.Eq(t, "logger closed", s.loggerClosed.Load(), true)
	return elapsed
}

func databaseClosed(app *Application) bool {
	err := app.DB.Ping()
	return err != nil && strings.Contains(err.Error(), "database is closed")
}

// Work that ends with the background context still writes to the database and
// the log, so both must outlast it.
func TestShutdown_ClosesTheDatabaseAndLoggerAfterTheLastWork(t *testing.T) {
	app := setupTestApp(t)
	server := serveTestApp(t, app, http.NewServeMux())
	var pingErr error
	ended, loggerWasClosed := false, false
	app.Wait.Go(func() {
		<-app.ScanContext.Done()
		time.Sleep(100 * time.Millisecond)
		pingErr = app.DB.Ping()
		loggerWasClosed = server.loggerClosed.Load()
		ended = true
	})

	elapsed := server.stop(t)

	must.Eq(t, "background work ended", ended, true)
	must.NoErr(t, pingErr, "database while the work ended")
	must.Eq(t, "logger closed while the work ended", loggerWasClosed, false)
	must.Eq(t, "database closed", databaseClosed(app), true)
	if elapsed > 2*time.Second {
		t.Fatalf("shutdown took %s with nothing to wait for", elapsed)
	}
}

type canceledProbe struct {
	ffprobe.FfprobeInterface
	entered chan struct{}
}

func (p canceledProbe) GetMetadata(ctx context.Context, _ string) (*ffprobe.FfprobeResult, error) {
	p.entered <- struct{}{}
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestShutdown_InterruptsARunningScan(t *testing.T) {
	app := setupTestApp(t)
	root := t.TempDir()
	scannertest.WriteFile(t, filepath.Join(root, "Film (2020).mkv"), "film")
	probe := canceledProbe{entered: make(chan struct{}, 1)}
	app.MovieScanner = moviescanner.New(moviescanner.Dependencies{
		DB: app.DB, Queries: app.Queries, Logger: app.Logger, Ffprobe: probe,
		ScanContext: app.ScanContext, Wait: app.Wait, ScannerDBMu: &app.ScannerDBMu, Now: scannertest.SettledNow,
		CurrentMoviesDirectory: func() sql.NullString { return helpers.NullString(root) },
	})
	settings := *app.CurrentSettings()
	settings.EnableWatcher = false // the startup scans run instead
	app.SetSettings(&settings)
	server := serveTestApp(t, app, http.NewServeMux())
	scannertest.WaitForSignal(t, probe.entered, 5*time.Second, "the startup scan probing a file")

	elapsed := server.stop(t)

	must.Eq(t, "scan state", app.MovieScanner.Status().State, scanner.StateCanceled)
	if elapsed > 2*time.Second {
		t.Fatalf("shutdown took %s during a scan", elapsed)
	}
}

func TestShutdown_StopsFFmpegAndRemovesItsOutput(t *testing.T) {
	app := setupTestApp(t)
	server := serveTestApp(t, app, http.NewServeMux())
	session := startStandInFFmpeg(t)
	// So many files that exiting before they are deleted would leave some.
	for i := range 20_000 {
		must.NoErr(t, os.WriteFile(filepath.Join(session.TempDir, hlsSegmentFilename(i)), nil, 0o600))
	}
	app.HLS.sessions.Set("shutdown", session, hlsPersonalSessionTTL)

	elapsed := server.stop(t)

	exited, _ := session.exitStatus()
	must.Eq(t, "FFmpeg exited", exited, true)
	_, err := os.Stat(session.TempDir)
	must.Eq(t, "output removed", os.IsNotExist(err), true)
	if elapsed > 2*time.Second {
		t.Fatalf("shutdown took %s with one HLS session", elapsed)
	}
}

// A session the registry does not hold, as one that is starting or has just
// expired, is not among those shutdown stops.
func TestHLSShutdown_EndsARunTheRegistryDoesNotHold(t *testing.T) {
	app := setupTestApp(t)
	plan := hlsRunPlan(transcodeFixture)
	plan.RunBinary = fakebin.Write(t, "ffmpeg", "exec sleep 30")
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{plan}}
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	session, _, err := app.GetOrCreateHLSSession(t.Context(), hlsRequestParams{Media: movieRef(movieID), Profile: helpers.HLS_PROFILE_720P_3MBPS, AudioTrack: testIntPtr(0), PlaybackSession: testPlaybackSessionID}, 100)
	must.NoErr(t, err)
	app.HLS.sessions.OnEvicted(nil)
	app.HLS.sessions.Flush()

	stopped, _ := app.HLS.shutdown()

	must.Eq(t, "sessions the registry stopped", stopped, 0)
	must.Eq(t, "run ended", waitForHLSSessionExit(session, 5*time.Second), true)
	must.Eq(t, "counted as a stop, not a failure", session.stopped(), true)
	cleanupHLSSession(session)
}

// A segment request long-polls for up to two minutes. Shutdown used to run
// the HTTP server's graceful shutdown first, which waited on that request for
// its whole budget before any HLS session was stopped, so every restart with a
// viewer mid-segment took half a minute.
func TestShutdown_AnswersHLSLongPollsBeforeTheGracePeriod(t *testing.T) {
	app := setupTestApp(t)
	session := &HLSSession{Media: movieRef(1), TempDir: t.TempDir()}
	exitOnCancel(session)
	app.HLS.sessions.Set("long-poll", session, hlsPersonalSessionTTL)
	inFlight := make(chan struct{})
	server := serveTestApp(t, app, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(inFlight)
		serveReadyHLSSegment(w, r, session, hlsSegmentFilename(3))
	}))
	status := make(chan int, 1)
	go func() {
		response, err := http.Get("http://" + server.addr + "/segment")
		if err != nil {
			status <- -1
			return
		}
		_ = response.Body.Close()
		status <- response.StatusCode
	}()
	scannertest.WaitForSignal(t, inFlight, 5*time.Second, "the segment request")

	elapsed := server.stop(t)

	code := <-status
	if code != http.StatusNotFound {
		t.Fatalf("long-polled segment answered %d, want the 404 clients rebase on", code)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("shutdown took %s with an HLS long-poll in flight", elapsed)
	}
}

// The socket's goroutine is counted in app.Wait and reads until the peer
// closes, so an open room would hold up the exit.
func TestShutdown_ClosesOpenWatchRooms(t *testing.T) {
	app := setupTestApp(t)
	app.InitSession()
	app.InitRouter()
	ownerID, movieID := createTestUserAndMovie(t, app)
	room := createTestRoom(t, app, ownerID, movieID)
	addMembersToRoom(t, app, room.ID, ownerID)
	server := serveTestApp(t, app, app.Router)
	conn, _ := dialWatchRoomSocket(t, app, "http://"+server.addr, room.ID, ownerID)
	defer conn.Close()
	readUntilEventType(t, conn, "room_snapshot")

	elapsed := server.stop(t)

	must.NoErr(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	var err error
	for err == nil {
		_, _, err = conn.ReadMessage()
	}
	netErr, ok := errors.AsType[net.Error](err)
	if ok && netErr.Timeout() {
		t.Fatal("the room's socket stayed open")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("shutdown took %s with a watch room open", elapsed)
	}
}

// A provider search has a budget of its own, longer than the grace period.
func TestEndAtShutdown_EndsTheRequestWithTheBackgroundWork(t *testing.T) {
	app := setupTestApp(t)
	entered, ended := make(chan struct{}), make(chan struct{})
	handler := app.EndAtShutdown(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		close(ended)
	}))
	go handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/search", nil))
	<-entered
	app.ScanCancel()
	scannertest.WaitForSignal(t, ended, 5*time.Second, "the request to end")
}

// One app per case, stopped at the same time: each case waits out a limit of
// several seconds.
func TestShutdown_IsBounded(t *testing.T) {
	stopAlone := func(t *testing.T, app *Application, handler http.Handler, before func(addr string)) (time.Duration, *scannertest.Logger) {
		t.Helper()
		logs := &scannertest.Logger{}
		app.Logger = logs
		app.Server = app.newServer()
		app.Server.Handler = handler
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		must.NoErr(t, err)
		closed := false
		app.LoggerCloser = func() error {
			closed = true
			return nil
		}
		go func() { _ = app.Server.Serve(listener) }()
		before(listener.Addr().String())
		started := time.Now()
		app.shutdown()
		must.Eq(t, "logger closed", closed, true)
		return time.Since(started), logs
	}

	t.Run("a direct play its client paused", func(t *testing.T) {
		t.Parallel()
		app := setupTestApp(t)
		var response *http.Response
		elapsed, logs := stopAlone(t, app, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			block := make([]byte, 1<<20)
			for {
				_, err := w.Write(block)
				if err != nil {
					return
				}
			}
		}), func(addr string) {
			var err error
			response, err = http.Get("http://" + addr + "/film")
			must.NoErr(t, err, "start the direct play")
		})
		defer response.Body.Close()

		if elapsed < shutdownGracePeriod || elapsed > shutdownGracePeriod+3*time.Second {
			t.Fatalf("shutdown took %s, want the grace period of %s", elapsed, shutdownGracePeriod)
		}
		must.Eq(t, "grace period logged", logs.WarnCount("closing connections still open after the shutdown grace period", ""), 1)
		must.Eq(t, "database closed", databaseClosed(app), true)
		drained := make(chan error, 1)
		go func() {
			buffer := make([]byte, 1<<20)
			for {
				_, err := response.Body.Read(buffer)
				if err != nil {
					drained <- err
					return
				}
			}
		}()
		select {
		case <-drained:
		case <-time.After(5 * time.Second):
			t.Fatal("the direct play's connection was left open")
		}
	})

	// Browsers open connections ahead of use. The server closes them after
	// ReadHeaderTimeout, and the grace period must outlast that.
	t.Run("a connection that was never used", func(t *testing.T) {
		t.Parallel()
		app := setupTestApp(t)
		var conn net.Conn
		_, logs := stopAlone(t, app, http.NewServeMux(), func(addr string) {
			var err error
			conn, err = net.Dial("tcp", addr)
			must.NoErr(t, err, "open a connection")
			// Accepted only once the server has seen it.
			time.Sleep(100 * time.Millisecond)
		})
		defer conn.Close()
		must.Eq(t, "grace periods run out", logs.WarnCount("closing connections still open after the shutdown grace period", ""), 0)
	})

	// A share that does not answer can hold a scan in the kernel, in the middle
	// of a transaction, and with it the only database connection.
	t.Run("work that is stuck with the database", func(t *testing.T) {
		t.Parallel()
		app := setupTestApp(t)
		tx, err := app.DB.Begin()
		must.NoErr(t, err)
		release := make(chan struct{})
		app.Wait.Go(func() {
			<-release
			_ = tx.Rollback()
		})
		// Before the harness waits for app.Wait.
		t.Cleanup(func() { close(release) })
		elapsed, logs := stopAlone(t, app, http.NewServeMux(), func(string) {})
		if elapsed < shutdownWorkLimit || elapsed > shutdownWorkLimit+2*time.Second {
			t.Fatalf("shutdown took %s, want the limit of %s", elapsed, shutdownWorkLimit)
		}
		must.Eq(t, "skipped close logged", logs.WarnCount("background work did not stop in time; exiting without closing the database", ""), 1)
		must.Eq(t, "false warnings about HLS output", logs.WarnCount("HLS output was not removed in time; the next start removes it", ""), 0)
	})
}

// The failed listener takes the same way out as a signal.
func TestServeUntilShutdown_CleansUpWhenThePortIsTaken(t *testing.T) {
	app := setupTestApp(t)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	must.NoErr(t, err)
	defer taken.Close()
	app.Server = &http.Server{Addr: taken.Addr().String()}
	loggerClosed := false
	app.LoggerCloser = func() error {
		loggerClosed = true
		return nil
	}

	err = app.serveUntilShutdown()

	if !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("serveUntilShutdown = %v, want the address in use", err)
	}
	must.Eq(t, "background work canceled", app.ScanContext.Err() != nil, true)
	must.Eq(t, "database closed", databaseClosed(app), true)
	must.Eq(t, "logger closed", loggerClosed, true)
}

type signalingArtwork struct{ artworkRequests }

func (*signalingArtwork) Request() {
	_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
}

// A signal that arrives while the libraries are starting must not take the
// default action, which would end the process without any cleanup.
func TestServeUntilShutdown_HandlesASignalDuringStartup(t *testing.T) {
	app := setupTestApp(t)
	app.Artwork = &signalingArtwork{}
	app.Server = &http.Server{Addr: "127.0.0.1:0"}
	served := make(chan error, 1)
	go func() { served <- app.serveUntilShutdown() }()
	select {
	case err := <-served:
		must.NoErr(t, err, "serveUntilShutdown")
	case <-time.After(10 * time.Second):
		t.Fatal("the early signal was lost")
	}
	must.Eq(t, "database closed", databaseClosed(app), true)
}

const secondSignalHelperEnv = "GO_WANT_SECOND_SIGNAL_HELPER"

// Someone who presses Ctrl-C again does not want to wait for the limits. In a
// process of its own, since the second signal ends it.
func TestServeUntilShutdown_ASecondSignalEndsTheProcess(t *testing.T) {
	if os.Getenv(secondSignalHelperEnv) == "1" {
		app := setupTestApp(t)
		app.Wait.Go(func() {
			<-app.ScanContext.Done()
			_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
			select {}
		})
		serveTestApp(t, app, http.NewServeMux()).stop(t)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestServeUntilShutdown_ASecondSignalEndsTheProcess$")
	cmd.Env = append(os.Environ(), secondSignalHelperEnv+"=1")
	started := time.Now()
	output, err := cmd.CombinedOutput()
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	if !ok || exitErr.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
		t.Fatalf("the process ended with %v, want SIGTERM\n%s", err, output)
	}
	elapsed := time.Since(started)
	if elapsed > shutdownWorkLimit {
		t.Fatalf("the second signal took %s", elapsed)
	}
}
