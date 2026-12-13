package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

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

func TestHLSThrottleWantPaused(t *testing.T) {
	tests := []struct {
		name          string
		paused        bool
		aheadSec      float64
		servedWritten bool
		want          bool
	}{
		{"running below pause mark", false, 179.9, true, false},
		{"running at pause mark", false, 180, true, true},
		{"running far ahead", false, 900, true, true},
		{"paused at resume mark stays paused", true, 120, true, true},
		{"paused below resume mark resumes", true, 119.9, true, false},
		{"paused between marks stays paused", true, 150, true, true},
		{"running between marks keeps running", false, 150, true, false},
		{"unwritten served segment runs", false, 900, false, false},
		{"unwritten served segment resumes", true, 900, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := hlsThrottleWantPaused(tt.paused, tt.aheadSec, tt.servedWritten)
			must.Eq(t, "want paused", got, tt.want)
		})
	}
}

func TestHLSOutputAheadSec(t *testing.T) {
	// Copy-video splits on source keyframes, so segment lengths vary.
	variable := liveHLSPlaylist(4, 10.5, 2, 6.25)

	tests := []struct {
		name        string
		playlist    string
		served      int64
		wantAhead   float64
		wantWritten bool
	}{
		{"nothing served counts from the start", variable, hlsThrottleNoSegment, 22.75, true},
		{"first segment", variable, 0, 18.75, true},
		{"variable lengths summed", variable, 1, 8.25, true},
		{"last written segment", variable, 3, 0, true},
		{"served past the output", variable, 4, 0, false},
		{"served far past the output", variable, 400, 0, false},
		{"empty playlist with nothing served", "#EXTM3U\n", hlsThrottleNoSegment, 0, true},
		{"uniform transcode", liveHLSPlaylist(uniformSegments(60, 4)...), 9, 200, true},
		{
			"crlf and title after duration",
			"#EXTM3U\r\n#EXTINF:4.000000,title\r\nsegment_0.m4s\r\n#EXTINF:4,\r\nsegment_1.m4s\r\n",
			0, 4, true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ahead, written := hlsOutputAheadSec(tt.playlist, tt.served)
			must.Eq(t, "written", written, tt.wantWritten)
			must.Eq(t, "ahead", ahead, tt.wantAhead)
		})
	}
}

func TestHLSSegmentIndex(t *testing.T) {
	tests := []struct {
		name   string
		index  int64
		wantOK bool
	}{
		{"segment_0.m4s", 0, true},
		{"segment_42.m4s", 42, true},
		{"init.mp4", 0, false},
		{"segment_.m4s", 0, false},
		{"segment_-1.m4s", 0, false},
		{"segment_1.m4s.tmp", 0, false},
		{"segment_18446744073709551615.m4s", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			index, ok := hlsSegmentIndex(tt.name)
			must.Eq(t, "ok", ok, tt.wantOK)
			must.Eq(t, "index", index, tt.index)
		})
	}
}

func TestHLSThrottleCheckPausesAndResumes(t *testing.T) {
	throttle, signals, dir := newStartedTestThrottle(t)

	writeLiveHLSPlaylist(t, dir, uniformSegments(44, 4)...)
	throttle.check(false)
	assertSignals(t, "176 s ahead of the start", signals.got())

	writeLiveHLSPlaylist(t, dir, uniformSegments(45, 4)...)
	throttle.check(false)
	assertSignals(t, "180 s ahead of the start", signals.got(), syscall.SIGSTOP)

	throttle.check(false)
	assertSignals(t, "a second tick while paused", signals.got(), syscall.SIGSTOP)

	// Segment 14 ends at 60 s: 120 s ahead, still paused.
	throttle.noteSegmentRequest(hlsSegmentFilename(14))
	assertSignals(t, "request at the resume mark", signals.got(), syscall.SIGSTOP)

	throttle.noteSegmentRequest(hlsSegmentFilename(15))
	assertSignals(t, "request below the resume mark", signals.got(), syscall.SIGSTOP, syscall.SIGCONT)
	// Requests take the lock-free path again once FFmpeg runs.
	must.Eq(t, "published pause after resume", throttle.pausedFlag.Load(), false)

	pauses, _ := throttle.summary()
	must.Eq(t, "pauses", pauses, 1)
}

func TestHLSThrottleRequestPastOutputResumes(t *testing.T) {
	throttle, signals, dir := newStartedTestThrottle(t)
	writeLiveHLSPlaylist(t, dir, uniformSegments(50, 4)...)
	throttle.check(false)
	assertSignals(t, "paused", signals.got(), syscall.SIGSTOP)

	// An in-session seek past what FFmpeg has written.
	throttle.noteSegmentRequest(hlsSegmentFilename(70))
	assertSignals(t, "seek past the output", signals.got(), syscall.SIGSTOP, syscall.SIGCONT)

	// Until segment 70 exists the ticker keeps FFmpeg running.
	writeLiveHLSPlaylist(t, dir, uniformSegments(70, 4)...)
	throttle.check(false)
	assertSignals(t, "still short of the seek", signals.got(), syscall.SIGSTOP, syscall.SIGCONT)
}

func TestHLSThrottleRewindKeepsFurthestRequest(t *testing.T) {
	throttle, signals, dir := newStartedTestThrottle(t)
	throttle.noteSegmentRequest(hlsSegmentFilename(30))
	throttle.noteSegmentRequest(hlsSegmentFilename(2))
	must.Eq(t, "served", throttle.served.Load(), int64(30))

	// 60 segments end at 240 s; segment 30 ends at 124 s: 116 s ahead.
	writeLiveHLSPlaylist(t, dir, uniformSegments(60, 4)...)
	throttle.check(false)
	assertSignals(t, "rewind measured from the furthest request", signals.got())
}

func TestHLSThrottleRequestWhileRunningSignalsNothing(t *testing.T) {
	throttle, signals, dir := newStartedTestThrottle(t)
	writeLiveHLSPlaylist(t, dir, uniformSegments(200, 4)...)

	// Pausing is left to the ticker, so a request never pays for it.
	throttle.noteSegmentRequest(hlsSegmentFilename(0))
	assertSignals(t, "request while running", signals.got())
}

func TestHLSThrottleRequestWhileRunningSkipsLock(t *testing.T) {
	throttle, signals, dir := newStartedTestThrottle(t)
	writeLiveHLSPlaylist(t, dir, uniformSegments(20, 4)...)

	// A ticker stuck in its playlist read holds the lock; a request for a
	// segment on disk must not wait behind it.
	throttle.mu.Lock()
	done := make(chan struct{})
	go func() {
		throttle.noteSegmentRequest(hlsSegmentFilename(3))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		throttle.mu.Unlock()
		t.Fatal("request waited on the throttle lock while FFmpeg ran")
	}
	throttle.mu.Unlock()
	must.Eq(t, "served", throttle.served.Load(), int64(3))
	assertSignals(t, "running request", signals.got())
}

func TestHLSThrottlePauseDroppedWhenServedMoved(t *testing.T) {
	throttle, signals, dir := newStartedTestThrottle(t)
	writeLiveHLSPlaylist(t, dir, uniformSegments(50, 4)...)

	// The ticker measured with nothing served; a request then moved served
	// past the output and, seeing FFmpeg running, did not take the lock.
	throttle.served.Store(70)
	throttle.mu.Lock()
	throttle.setPausedLocked(true, 200, hlsThrottleNoSegment)
	paused := throttle.paused
	throttle.mu.Unlock()

	assertSignals(t, "stale pause", signals.got())
	must.Eq(t, "paused", paused, false)
	must.Eq(t, "published pause", throttle.pausedFlag.Load(), false)

	// Measured against the current served index, the next tick decides anew:
	// segment 70 is unwritten, so FFmpeg keeps running.
	throttle.check(false)
	assertSignals(t, "next tick", signals.got())
}

func TestHLSThrottleIgnoresInitAndUnstartedProcess(t *testing.T) {
	dir := t.TempDir()
	throttle := newHLSThrottle(dir, nil)
	writeLiveHLSPlaylist(t, dir, uniformSegments(200, 4)...)

	throttle.noteSegmentRequest(helpers.HLS_INIT_FILENAME)
	must.Eq(t, "served after init", throttle.served.Load(), hlsThrottleNoSegment)

	// No signal function yet: FFmpeg has not started.
	throttle.check(false)
	pauses, _ := throttle.summary()
	must.Eq(t, "pauses before start", pauses, 0)

	var nilThrottle *hlsThrottle
	nilThrottle.noteSegmentRequest(hlsSegmentFilename(1))
}

func TestHLSThrottleUnreadablePlaylistResumes(t *testing.T) {
	throttle, signals, dir := newStartedTestThrottle(t)
	writeLiveHLSPlaylist(t, dir, uniformSegments(50, 4)...)
	throttle.check(false)
	assertSignals(t, "paused", signals.got(), syscall.SIGSTOP)

	err := os.Remove(filepath.Join(dir, helpers.HLS_PLAYLIST_FILENAME))
	must.NoErr(t, err, "remove playlist")
	throttle.check(false)
	assertSignals(t, "fails open", signals.got(), syscall.SIGSTOP, syscall.SIGCONT)

	throttle.check(false)
	assertSignals(t, "no pause without a playlist", signals.got(), syscall.SIGSTOP, syscall.SIGCONT)
}

func TestHLSThrottleFinalizedPlaylistRunsOn(t *testing.T) {
	throttle, signals, dir := newStartedTestThrottle(t)
	finalized := liveHLSPlaylist(uniformSegments(50, 4)...) + "#EXT-X-ENDLIST\n"
	err := os.WriteFile(filepath.Join(dir, helpers.HLS_PLAYLIST_FILENAME), []byte(finalized), 0o644)
	must.NoErr(t, err, "write playlist")

	// FFmpeg is exiting: pausing it would hold its permit with all output on disk.
	throttle.check(false)
	assertSignals(t, "finalized playlist", signals.got())

	writeLiveHLSPlaylist(t, dir, uniformSegments(50, 4)...)
	throttle.check(false)
	assertSignals(t, "live playlist", signals.got(), syscall.SIGSTOP)

	err = os.WriteFile(filepath.Join(dir, helpers.HLS_PLAYLIST_FILENAME), []byte(finalized), 0o644)
	must.NoErr(t, err, "write playlist")
	throttle.check(false)
	assertSignals(t, "finalized while paused", signals.got(), syscall.SIGSTOP, syscall.SIGCONT)
}

func TestHLSThrottleSignalFailureDisables(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{"process gone", os.ErrProcessDone},
		{"other error", errors.New("operation not permitted")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			throttle, signals, dir := newStartedTestThrottle(t)
			signals.setErr(tt.err)
			writeLiveHLSPlaylist(t, dir, uniformSegments(50, 4)...)

			throttle.check(false)
			throttle.check(false)
			assertSignals(t, "one failed pause, then nothing", signals.got(), syscall.SIGSTOP)

			pauses, pausedTotal := throttle.summary()
			must.Eq(t, "pauses", pauses, 0)
			must.Eq(t, "paused total", pausedTotal, time.Duration(0))
		})
	}
}

func TestHLSThrottleFailedResumeEndsPause(t *testing.T) {
	throttle, signals, dir := newStartedTestThrottle(t)
	writeLiveHLSPlaylist(t, dir, uniformSegments(50, 4)...)
	throttle.check(false)
	assertSignals(t, "paused", signals.got(), syscall.SIGSTOP)

	signals.setErr(os.ErrProcessDone)
	throttle.noteSegmentRequest(hlsSegmentFilename(49))
	throttle.check(false)
	assertSignals(t, "one resume attempt", signals.got(), syscall.SIGSTOP, syscall.SIGCONT)

	throttle.mu.Lock()
	paused := throttle.paused
	throttle.mu.Unlock()
	must.Eq(t, "paused after a failed resume", paused, false)
}

func TestHLSThrottleFailedResumeKillsLiveProcess(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantKill bool
	}{
		// The process may still be stopped: end it so clients recover.
		{"process alive", errors.New("operation not permitted"), true},
		{"process gone", os.ErrProcessDone, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			throttle := newHLSThrottle(dir, nil)
			signals := &recordedSignals{}
			kills := 0
			throttle.start(signals.send, func() { kills++ })
			writeLiveHLSPlaylist(t, dir, uniformSegments(50, 4)...)
			throttle.check(false)

			signals.setErr(tt.err)
			throttle.noteSegmentRequest(hlsSegmentFilename(49))
			assertSignals(t, "pause then resume", signals.got(), syscall.SIGSTOP, syscall.SIGCONT)
			must.Eq(t, "killed", kills == 1, tt.wantKill)

			// A failed pause never kills: FFmpeg simply keeps running.
			pauseFails := newHLSThrottle(dir, nil)
			pauseSignals := &recordedSignals{err: tt.err}
			pauseKills := 0
			pauseFails.start(pauseSignals.send, func() { pauseKills++ })
			pauseFails.check(false)
			must.Eq(t, "kills after a failed pause", pauseKills, 0)
		})
	}
}

func TestHLSThrottleSummaryCountsOpenPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		throttle, _, dir := newStartedTestThrottle(t)
		writeLiveHLSPlaylist(t, dir, uniformSegments(50, 4)...)
		throttle.check(false)

		time.Sleep(90 * time.Second)
		pauses, pausedTotal := throttle.summary()
		must.Eq(t, "pauses", pauses, 1)
		must.Eq(t, "open pause", pausedTotal, 90*time.Second)

		throttle.noteSegmentRequest(hlsSegmentFilename(49))
		time.Sleep(time.Minute)
		_, pausedTotal = throttle.summary()
		must.Eq(t, "closed pause", pausedTotal, 90*time.Second)
	})
}

func TestHLSThrottleRunTicksUntilExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		throttle, signals, dir := newStartedTestThrottle(t)
		writeLiveHLSPlaylist(t, dir, uniformSegments(50, 4)...)

		var exitMu sync.Mutex
		exited := false
		done := make(chan struct{})
		go func() {
			throttle.run(context.Background(), func() bool {
				exitMu.Lock()
				defer exitMu.Unlock()
				return exited
			})
			close(done)
		}()

		time.Sleep(hlsThrottleInterval - time.Millisecond)
		synctest.Wait()
		assertSignals(t, "before the first tick", signals.got())

		time.Sleep(time.Millisecond)
		synctest.Wait()
		assertSignals(t, "first tick", signals.got(), syscall.SIGSTOP)

		exitMu.Lock()
		exited = true
		exitMu.Unlock()
		time.Sleep(hlsThrottleInterval)
		synctest.Wait()
		<-done
	})
}

func TestHLSThrottleRunStopsOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		throttle, signals, _ := newStartedTestThrottle(t)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			throttle.run(ctx, func() bool { return false })
			close(done)
		}()

		cancel()
		<-done
		assertSignals(t, "after cancel", signals.got())
	})
}

func TestInitRuntimeCachesFollowsHLSThrottle(t *testing.T) {
	tests := map[string]bool{"": true, "true": true, "false": false, "0": false, "maybe": true}
	for raw, want := range tests {
		t.Run(strconv.Quote(raw), func(t *testing.T) {
			t.Setenv("HLS_THROTTLE", raw)
			app := setupTestApp(t)

			app.initRuntimeCaches()

			must.Eq(t, "throttleEnabled", app.HLS.throttleEnabled, want)
		})
	}
}
