package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"igloo/cmd/internal/helpers"
	applogger "igloo/cmd/internal/logger"
)

const (
	// FFmpeg stops this far past the furthest segment a client asked for and
	// goes on below the resume mark. The web and TV clients rebase a seek more
	// than 120 s ahead, so one kept in the session lands on written output.
	hlsThrottlePauseAheadSec  = 180.0
	hlsThrottleResumeAheadSec = 120.0
	hlsThrottleInterval       = 5 * time.Second
	hlsThrottleNoSegment      = int64(-1)
)

// hlsThrottle pauses a personal transcode's FFmpeg (SIGSTOP) once its output runs far
// ahead of what clients request, and resumes it (SIGCONT) as they catch up. A
// paused process keeps its transcode permit. Every check fails open: when the
// output cannot be measured, FFmpeg runs.
type hlsThrottle struct {
	tempDir string
	logger  applogger.LoggerInterface

	// Highest segment index requested; hlsThrottleNoSegment until the first.
	served atomic.Int64
	// Mirrors paused for the request path, which skips the lock (and the
	// ticker's playlist read) while FFmpeg runs. A pause publishes it before
	// re-reading served, so a request either sees it or is seen.
	pausedFlag atomic.Bool

	// mu serializes measuring and signalling, so a tick and a request never
	// send opposing signals out of order.
	mu sync.Mutex
	// Nil until FFmpeg has started; nothing is signalled before.
	signal func(os.Signal) error
	// Ends FFmpeg when a resume fails, so clients see a failed session they
	// recover from instead of one frozen for good.
	kill     func()
	paused   bool
	pausedAt time.Time
	// Set after a failed signal or once the process is gone; nothing more is
	// signalled.
	disabled    bool
	pauses      int
	pausedTotal time.Duration
}

// HLS_THROTTLE=false turns throttling off without a rebuild.
func configuredHLSThrottle() bool {
	return envBool("HLS_THROTTLE", true)
}

func newHLSThrottle(tempDir string, logger applogger.LoggerInterface) *hlsThrottle {
	t := &hlsThrottle{tempDir: tempDir, logger: logger}
	t.served.Store(hlsThrottleNoSegment)
	return t
}

func (t *hlsThrottle) start(signal func(os.Signal) error, kill func()) {
	t.mu.Lock()
	t.signal = signal
	t.kill = kill
	t.mu.Unlock()
}

// run checks the output every interval until the context ends or exited
// reports the process gone.
func (t *hlsThrottle) run(ctx context.Context, exited func() bool) {
	ticker := time.NewTicker(hlsThrottleInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		done := exited()
		if done {
			return
		}
		t.check(false)
	}
}

// noteSegmentRequest records a segment request and, when FFmpeg is paused and
// the request brings the client within the resume mark (or past the output),
// resumes it before the request starts waiting for the file.
func (t *hlsThrottle) noteSegmentRequest(filename string) {
	if t == nil {
		return
	}
	index, ok := hlsSegmentIndex(filename)
	if !ok {
		return
	}
	for {
		current := t.served.Load()
		if index <= current {
			break
		}
		swapped := t.served.CompareAndSwap(current, index)
		if swapped {
			break
		}
	}
	running := !t.pausedFlag.Load()
	if running {
		return
	}
	t.check(true)
}

// check measures the output and signals when the wanted state differs.
// onlyWhenPaused skips the playlist read when FFmpeg is running, which is the
// request path: pausing is left to the ticker.
//
// The playlist is read outside the lock, so a slow read never holds up a
// request. The state can change during the read, so the skip test runs again
// under the lock, and a pause measured against a served index that has moved
// since is dropped (setPausedLocked).
func (t *hlsThrottle) check(onlyWhenPaused bool) {
	t.mu.Lock()
	skip := t.skipLocked(onlyWhenPaused)
	t.mu.Unlock()
	if skip {
		return
	}

	served := t.served.Load()
	aheadSec, servedWritten, measured := t.measure(served)

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.skipLocked(onlyWhenPaused) {
		return
	}
	wantPaused := measured && hlsThrottleWantPaused(t.paused, aheadSec, servedWritten)
	if wantPaused == t.paused {
		return
	}
	t.setPausedLocked(wantPaused, aheadSec, served)
}

func (t *hlsThrottle) skipLocked(onlyWhenPaused bool) bool {
	return t.disabled || t.signal == nil || (onlyWhenPaused && !t.paused)
}

// A playlist FFmpeg has finalized counts as unmeasured: FFmpeg is about to
// exit, and pausing it then would hold its permit with all output written.
func (t *hlsThrottle) measure(served int64) (aheadSec float64, servedWritten bool, measured bool) {
	playlist, err := readLiveHLSPlaylist(t.tempDir)
	if err != nil {
		return 0, false, false
	}
	finalized := strings.Contains(playlist, "#EXT-X-ENDLIST")
	if finalized {
		return 0, false, false
	}
	aheadSec, servedWritten = hlsOutputAheadSec(playlist, served)
	return aheadSec, servedWritten, true
}

// measuredServed is the served index the decision was measured against. A
// pause is dropped when a request moved it since: that request may be waiting
// on output this measurement did not account for.
func (t *hlsThrottle) setPausedLocked(pause bool, aheadSec float64, measuredServed int64) {
	sig := syscall.SIGCONT
	if pause {
		sig = syscall.SIGSTOP
		// Order matters: publish the pause before re-reading served.
		t.pausedFlag.Store(true)
		stale := t.served.Load() != measuredServed
		if stale {
			t.pausedFlag.Store(false)
			return
		}
	}

	err := t.signal(sig)
	if err != nil {
		t.pausedFlag.Store(false)
		t.disabled = true
		processDone := errors.Is(err, os.ErrProcessDone)
		if !processDone && t.logger != nil {
			t.logger.Error("hls throttle signal failed; throttling stopped for this session",
				"session_dir", filepath.Base(t.tempDir),
				"signal", sig.String(),
				"error", err,
			)
		}
		if !pause || processDone {
			t.endPauseLocked()
		}
		failedResume := !pause && !processDone && t.kill != nil
		if failedResume {
			t.kill()
		}
		return
	}

	if pause {
		t.paused = true
		t.pausedAt = time.Now()
		t.pauses++
	} else {
		t.endPauseLocked()
	}

	if t.logger != nil {
		t.logger.Debug("hls throttle",
			"session_dir", filepath.Base(t.tempDir),
			"paused", pause,
			"ahead_sec", aheadSec,
			"served_segment", t.served.Load(),
		)
	}
}

func (t *hlsThrottle) endPauseLocked() {
	t.pausedFlag.Store(false)
	if !t.paused {
		return
	}
	t.paused = false
	t.pausedTotal += time.Since(t.pausedAt)
}

// summary reports pauses and total paused time, counting a pause still open
// (a process killed while stopped).
func (t *hlsThrottle) summary() (pauses int, pausedTotal time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()

	pausedTotal = t.pausedTotal
	if t.paused {
		pausedTotal += time.Since(t.pausedAt)
	}
	return t.pauses, pausedTotal
}

// hlsThrottleWantPaused is the hysteresis: pause at the pause mark, resume
// below the resume mark, and always run while the furthest requested segment
// is not written yet.
func hlsThrottleWantPaused(paused bool, aheadSec float64, servedWritten bool) bool {
	if !servedWritten {
		return false
	}
	if paused {
		return aheadSec >= hlsThrottleResumeAheadSec
	}
	return aheadSec >= hlsThrottlePauseAheadSec
}

// hlsOutputAheadSec reads FFmpeg's live playlist: the seconds of output written
// past the end of segment served, and whether that segment is written. Durations
// come from #EXTINF, since copy-video segments split on source keyframes. With
// no segment served yet the client is at the session start.
func hlsOutputAheadSec(playlist string, served int64) (aheadSec float64, servedWritten bool) {
	var total, servedEnd, pending float64
	servedWritten = served == hlsThrottleNoSegment

	for line := range strings.SplitSeq(playlist, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		isDuration := strings.HasPrefix(trimmed, "#EXTINF:")
		if isDuration {
			value := strings.TrimPrefix(trimmed, "#EXTINF:")
			value, _, _ = strings.Cut(value, ",")
			duration, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil || duration < 0 {
				duration = 0
			}
			pending = duration
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			continue
		}

		total += pending
		pending = 0
		index, ok := hlsSegmentIndex(trimmed)
		if ok && index == served {
			servedEnd = total
			servedWritten = true
		}
	}

	if !servedWritten {
		return 0, false
	}
	return total - servedEnd, true
}

// hlsSegmentIndex parses segment_N.m4s; anything else (init.mp4) is not a
// segment.
func hlsSegmentIndex(filename string) (int64, bool) {
	prefix := helpers.HLS_SEGMENT_FILENAME_PREFIX
	suffix := helpers.HLS_SEGMENT_FILENAME_SUFFIX
	isSegment := strings.HasPrefix(filename, prefix) && strings.HasSuffix(filename, suffix) &&
		len(filename) > len(prefix)+len(suffix)
	if !isSegment {
		return 0, false
	}

	digits := filename[len(prefix) : len(filename)-len(suffix)]
	index, err := strconv.ParseUint(digits, 10, 63)
	if err != nil {
		return 0, false
	}
	return int64(index), true
}
