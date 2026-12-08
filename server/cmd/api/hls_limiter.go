package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"igloo/cmd/internal/helpers"
)

type hlsStorageCapacityError struct {
	FreeBytes     uint64
	RequiredBytes uint64
}

func (e *hlsStorageCapacityError) Error() string {
	return fmt.Sprintf(
		"not enough free space in the transcode directory to start playback (free: %d bytes, required: %d bytes)",
		e.FreeBytes, e.RequiredBytes,
	)
}

const (
	hlsCPUTranscodeDefaultDivisor = 4

	// Three is the historical consumer NVENC session limit and a safe floor for
	// QSV and VideoToolbox; HLS_MAX_HW_TRANSCODES raises it.
	hlsHWTranscodeDefault = 3

	hlsMaxPersonalSessionsPerUserDefault = 3
)

// A non-blocking acquire cannot guarantee progress: with fast segment serving,
// running sessions never idle long enough for same-owner LRU reclaim to free a
// permit, so a queued stream would be rejected forever. A var so tests can
// shrink it.
var hlsTranscodeAcquireWait = 15 * time.Second

// A session that copies video holds no permit whatever it does with audio: an
// audio-only encode is cheap and bounded by the per-user cap.
type hlsTranscodePool int

const (
	hlsTranscodePoolNone hlsTranscodePool = iota
	hlsTranscodePoolCPU
	hlsTranscodePoolHardware
)

func (p hlsTranscodePool) String() string {
	switch p {
	case hlsTranscodePoolCPU:
		return "cpu"
	case hlsTranscodePoolHardware:
		return "hardware"
	default:
		return "none"
	}
}

// A hardware encode running a software filter chain (tone mapping without CUDA
// filters, yadif) still draws from the hardware pool.
func hlsTranscodePoolFor(copyVideo bool, effectiveDevice string) hlsTranscodePool {
	if copyVideo {
		return hlsTranscodePoolNone
	}
	if effectiveDevice == helpers.HARDWARE_ACCELERATION_DEVICE_CPU {
		return hlsTranscodePoolCPU
	}
	return hlsTranscodePoolHardware
}

type hlsTranscodeCapacityError struct {
	Pool      hlsTranscodePool
	MaxActive int
}

func (e *hlsTranscodeCapacityError) Error() string {
	return fmt.Sprintf("server is already running the maximum number of %s HLS transcodes (%d)", e.Pool, e.MaxActive)
}

type hlsPersonalSessionCapacityError struct {
	MaxActive int
}

func (e *hlsPersonalSessionCapacityError) Error() string {
	return fmt.Sprintf("user is already running the maximum number of personal HLS sessions (%d)", e.MaxActive)
}

type hlsTranscodeLimiter struct {
	pool    hlsTranscodePool
	permits chan struct{}
}

func newHLSTranscodeLimiter(pool hlsTranscodePool, maxActive int) *hlsTranscodeLimiter {
	if maxActive < 1 {
		maxActive = 1
	}
	return &hlsTranscodeLimiter{pool: pool, permits: make(chan struct{}, maxActive)}
}

func defaultHLSMaxCPUTranscodes() int {
	return max(1, runtime.NumCPU()/hlsCPUTranscodeDefaultDivisor)
}

// Zero would disable the feature rather than mean unlimited, so blank,
// non-numeric, zero and negative all mean the default.
func configuredPositiveInt(env string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(env))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 {
		return fallback
	}
	return value
}

func configuredHLSMaxCPUTranscodes() int {
	return configuredPositiveInt("HLS_MAX_CPU_TRANSCODES", defaultHLSMaxCPUTranscodes())
}

func configuredHLSMaxHWTranscodes() int {
	return configuredPositiveInt("HLS_MAX_HW_TRANSCODES", hlsHWTranscodeDefault)
}

func configuredHLSMaxPersonalSessionsPerUser() int {
	return configuredPositiveInt("HLS_MAX_SESSIONS_PER_USER", hlsMaxPersonalSessionsPerUserDefault)
}

// Once-guarded so a double release cannot over-credit the pool.
func (l *hlsTranscodeLimiter) releaser() func() {
	var releaseOnce sync.Once
	return func() {
		releaseOnce.Do(func() {
			<-l.permits
		})
	}
}

func (l *hlsTranscodeLimiter) capacityError() *hlsTranscodeCapacityError {
	return &hlsTranscodeCapacityError{Pool: l.pool, MaxActive: cap(l.permits)}
}

func (l *hlsTranscodeLimiter) tryAcquire() (func(), error) {
	select {
	case l.permits <- struct{}{}:
		return l.releaser(), nil
	default:
		return nil, l.capacityError()
	}
}

// Parking is a channel send, not a poll: blocked senders queue FIFO and a
// release hands the slot to the head, so admission is first-come-first-served
// with no idle window.
func (l *hlsTranscodeLimiter) acquire(ctx context.Context, wait time.Duration) (func(), error) {
	release, err := l.tryAcquire()
	if err == nil || wait <= 0 {
		return release, err
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()

	select {
	case l.permits <- struct{}{}:
		return l.releaser(), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, l.capacityError()
	}
}

func (l *hlsTranscodeLimiter) occupancy() (active, capacity int) {
	return len(l.permits), cap(l.permits)
}

// The lock matters: installing races two concurrent session starts.
func (app *Application) hlsTranscodeLimiterOrInstall(pool hlsTranscodePool) *hlsTranscodeLimiter {
	app.HLSTranscodeLimiterMu.Lock()
	defer app.HLSTranscodeLimiterMu.Unlock()

	if pool == hlsTranscodePoolHardware {
		if app.HLSHWTranscodeLimiter == nil {
			app.HLSHWTranscodeLimiter = newHLSTranscodeLimiter(pool, hlsHWTranscodeDefault)
		}
		return app.HLSHWTranscodeLimiter
	}

	if app.HLSCPUTranscodeLimiter == nil {
		app.HLSCPUTranscodeLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, defaultHLSMaxCPUTranscodes())
	}
	return app.HLSCPUTranscodeLimiter
}

func (app *Application) acquireHLSTranscodeSlot(ctx context.Context, pool hlsTranscodePool, wait time.Duration) (func(), error) {
	limiter := app.hlsTranscodeLimiterOrInstall(pool)

	// A start parked for a permit gives up when shutdown begins: the permit
	// would go to a session about to be stopped, and the park would hold
	// graceful shutdown for its full length.
	waitCtx, cancelWait := context.WithCancel(ctx)
	defer cancelWait()
	if app.HLSShutdown != nil {
		stopOnShutdown := context.AfterFunc(app.HLSShutdown, cancelWait)
		defer stopOnShutdown()
	}

	release, err := limiter.acquire(waitCtx, wait)
	if err == nil {
		return release, nil
	}

	if ctx.Err() != nil {
		return nil, err
	}
	shuttingDown := app.hlsShuttingDown()
	if shuttingDown {
		return nil, errHLSShuttingDown
	}

	active, capacity := limiter.occupancy()
	app.Logger.Warn("hls transcode limiter rejected",
		"pool", pool.String(),
		"active", active,
		"max", capacity,
		"waited_ms", wait.Milliseconds(),
	)
	return nil, err
}
