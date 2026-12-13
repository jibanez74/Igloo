package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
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

	session.throttle.check(false)
	waitForProcessState(t, pid, true)

	session.throttle.noteSegmentRequest(hlsSegmentFilename(49))
	waitForProcessState(t, pid, false)

	writeLiveHLSPlaylist(t, session.TempDir, uniformSegments(100, 4)...)
	session.throttle.check(false)
	waitForProcessState(t, pid, true)
}

func TestStopHLSSessionKillsPausedProcess(t *testing.T) {
	session := startThrottledSession(t)
	writeLiveHLSPlaylist(t, session.TempDir, uniformSegments(50, 4)...)
	session.throttle.check(false)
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
	session.throttle.check(false)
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
