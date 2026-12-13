package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"igloo/cmd/internal/fakebin"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

// processState reads the state letter from /proc/<pid>/stat: T when stopped.
func processState(t *testing.T, pid int) string {
	t.Helper()
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	must.NoErr(t, err, "read process stat")
	stat := string(raw)
	end := strings.LastIndex(stat, ")")
	fields := strings.Fields(stat[end+1:])
	return fields[0]
}

func waitForProcessState(t *testing.T, pid int, stopped bool) {
	t.Helper()
	waitForProcessStateWithin(t, pid, stopped, 5*time.Second)
}

func waitForProcessStateWithin(t *testing.T, pid int, stopped bool, limit time.Duration) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for {
		state := processState(t, pid)
		isStopped := state == "T"
		if isStopped == stopped {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d state %q, want stopped=%v", pid, state, stopped)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// startThrottledSession runs a long-lived fake FFmpeg as a session whose
// throttle signals the real process, with the exit bookkeeping onExit does.
func startThrottledSession(t *testing.T) *HLSSession {
	t.Helper()
	bin := fakebin.Write(t, "ffmpeg", "exec sleep 30")
	dir := t.TempDir()

	runCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(runCtx, bin)
	err := cmd.Start()
	must.NoErr(t, err, "start fake ffmpeg")

	session := &HLSSession{TempDir: dir, Cmd: cmd, Cancel: cancel, throttle: newHLSThrottle(dir, nil)}
	session.throttle.start(cmd.Process.Signal, cancel)
	go func() {
		exitErr := cmd.Wait()
		session.ExitMu.Lock()
		session.Exited = true
		session.ExitErr = exitErr
		session.ExitMu.Unlock()
	}()
	t.Cleanup(func() {
		cancel()
		waitForHLSSessionExit(session, 5*time.Second)
	})
	return session
}

func TestHLSThrottleStopsAndContinuesRealProcess(t *testing.T) {
	session := startThrottledSession(t)
	pid := session.Cmd.Process.Pid
	writeLiveHLSPlaylist(t, session.TempDir, uniformSegments(50, 4)...)

	session.throttle.check()
	waitForProcessState(t, pid, true)

	session.throttle.noteSegmentRequest(hlsSegmentFilename(49))
	waitForProcessState(t, pid, false)

	writeLiveHLSPlaylist(t, session.TempDir, uniformSegments(100, 4)...)
	session.throttle.check()
	waitForProcessState(t, pid, true)
}

func TestStopHLSSessionKillsPausedProcess(t *testing.T) {
	session := startThrottledSession(t)
	writeLiveHLSPlaylist(t, session.TempDir, uniformSegments(50, 4)...)
	session.throttle.check()
	waitForProcessState(t, session.Cmd.Process.Pid, true)

	started := time.Now()
	stopHLSSession(session)
	elapsed := time.Since(started)

	exited, _ := session.exitStatus()
	must.Eq(t, "exited", exited, true)
	if elapsed >= 2*time.Second {
		t.Fatalf("stop took %v; a stopped FFmpeg must die on the first kill", elapsed)
	}

	// The process is gone: the next check disables the throttle quietly.
	session.throttle.noteSegmentRequest(hlsSegmentFilename(49))
	session.throttle.mu.Lock()
	disabled := session.throttle.disabled
	paused := session.throttle.paused
	session.throttle.mu.Unlock()
	must.Eq(t, "disabled", disabled, true)
	must.Eq(t, "paused", paused, false)
}

func TestCreateHLSSession_ThrottlePausesRunningFFmpeg(t *testing.T) {
	app := setupTestApp(t)
	app.HLS.throttleEnabled = true
	plan := hlsRunPlan(transcodeFixture)
	plan.RunBinary = fakebin.Write(t, "ffmpeg", "exec sleep 30")
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{plan}}
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

	session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_720P_3MBPS, testIntPtr(0), testPlaybackSessionID, 0, false)
	must.NoErr(t, err, "createHLSSession returned error")
	defer cleanupHLSSession(session)

	// The ticker measures the live playlist: 200 s written, nothing served.
	writeLiveHLSPlaylist(t, session.TempDir, uniformSegments(50, 4)...)
	pid := session.Cmd.Process.Pid
	waitForProcessStateWithin(t, pid, true, hlsThrottleInterval+5*time.Second)

	session.throttle.noteSegmentRequest(hlsSegmentFilename(49))
	waitForProcessState(t, pid, false)

	started := time.Now()
	cleanupHLSSession(session)
	exited, _ := session.exitStatus()
	must.Eq(t, "exited", exited, true)
	if time.Since(started) >= 2*time.Second {
		t.Fatalf("cleanup took %v", time.Since(started))
	}
}

func TestCreateHLSSession_FailedResumeKillsFFmpeg(t *testing.T) {
	app := setupTestApp(t)
	app.HLS.throttleEnabled = true
	plan := hlsRunPlan(transcodeFixture)
	plan.RunBinary = fakebin.Write(t, "ffmpeg", "exec sleep 30")
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{plan}}
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

	session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_720P_3MBPS, testIntPtr(0), testPlaybackSessionID, 0, false)
	must.NoErr(t, err, "createHLSSession returned error")
	defer cleanupHLSSession(session)

	writeLiveHLSPlaylist(t, session.TempDir, uniformSegments(50, 4)...)
	session.throttle.check()
	waitForProcessState(t, session.Cmd.Process.Pid, true)

	// Keep the real process but fail every resume, as a stuck signal would.
	session.throttle.mu.Lock()
	realSignal := session.throttle.signal
	session.throttle.signal = func(sig os.Signal) error {
		if sig == syscall.SIGCONT {
			return errors.New("operation not permitted")
		}
		return realSignal(sig)
	}
	session.throttle.mu.Unlock()

	session.throttle.noteSegmentRequest(hlsSegmentFilename(49))
	exited := waitForHLSSessionExit(session, 5*time.Second)
	must.Eq(t, "exited", exited, true)
	must.Eq(t, "failed", session.failed(), true)
}

// Stall a periodic playlist read on a FIFO until whileBlocked returns.
func checkWithStalledRead(t *testing.T, throttle *hlsThrottle, whileBlocked func()) {
	t.Helper()
	playlistPath := filepath.Join(throttle.tempDir, helpers.HLS_PLAYLIST_FILENAME)
	err := os.Remove(playlistPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("remove playlist: %v", err)
	}
	err = syscall.Mkfifo(playlistPath, 0o644)
	must.NoErr(t, err, "mkfifo")

	done := make(chan struct{})
	go func() {
		throttle.check()
		close(done)
	}()

	// Opening the FIFO for writing returns once the check's read has opened
	// it, so the read is now blocked on a stalled "volume". A check that never
	// reads fails here rather than hanging the test.
	opened := make(chan *os.File, 1)
	go func() {
		writer, openErr := os.OpenFile(playlistPath, os.O_WRONLY, 0)
		if openErr == nil {
			opened <- writer
		}
	}()
	var writer *os.File
	select {
	case writer = <-opened:
	case <-time.After(5 * time.Second):
		t.Fatal("check never read the playlist")
	}
	defer func() {
		_, writeErr := writer.WriteString(liveHLSPlaylist(uniformSegments(100, 4)...))
		closeErr := writer.Close()
		<-done
		must.NoErr(t, writeErr, "write fifo")
		must.NoErr(t, closeErr, "close fifo")
	}()
	whileBlocked()
}

func TestHLSThrottleReadsPlaylistWithoutLock(t *testing.T) {
	throttle, signals, _ := newStartedTestThrottle(t)
	locked := false
	checkWithStalledRead(t, throttle, func() {
		locked = throttle.mu.TryLock()
		if locked {
			throttle.mu.Unlock()
		}
	})

	must.Eq(t, "lock free during the read", locked, true)
	assertSignals(t, "measured after the read", signals.got(), syscall.SIGSTOP)
}

func TestHLSThrottleRechecksStateAfterRead(t *testing.T) {
	throttle, signals, _ := newStartedTestThrottle(t)

	// A failed signal disables the throttle while the read is in flight; the
	// measurement that follows must not signal a process given up on.
	checkWithStalledRead(t, throttle, func() {
		throttle.mu.Lock()
		throttle.disabled = true
		throttle.mu.Unlock()
	})

	assertSignals(t, "disabled during the read", signals.got())
}

func TestHLSThrottleDiscardsReadAfterConcurrentResume(t *testing.T) {
	throttle, signals, dir := newStartedTestThrottle(t)
	writeLiveHLSPlaylist(t, dir, uniformSegments(50, 4)...)
	throttle.check()
	assertSignals(t, "paused", signals.got(), syscall.SIGSTOP)

	// The cached 200 s leaves 116 s after segment 20. The in-flight read
	// returns 400 s, enough to pause again if the worker applies it.
	checkWithStalledRead(t, throttle, func() {
		done := make(chan struct{})
		go func() {
			throttle.noteSegmentRequest(hlsSegmentFilename(20))
			close(done)
		}()
		select {
		case <-done:
			assertSignals(t, "during read", signals.got(), syscall.SIGSTOP, syscall.SIGCONT)
		case <-time.After(2 * time.Second):
			t.Error("request blocked on playlist read")
		}
	})
	assertSignals(t, "after read", signals.got(), syscall.SIGSTOP, syscall.SIGCONT)
}
