package main

import (
	"sync"
	"time"
)

const rateLimiterPruneThreshold = 1024

type rateBucket struct {
	count       int
	windowStart time.Time
}

// Fixed-window limiter for auth endpoints; in-memory and per-process, which
// suits the single-binary deployment.
type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]rateBucket
	now     func() time.Time
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{buckets: make(map[string]rateBucket), now: time.Now}
}

// A refused attempt gets the time left until the window ends; an allowed one
// gets zero.
func (l *rateLimiter) Allow(key string, limit int, window time.Duration) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()

	if len(l.buckets) > rateLimiterPruneThreshold {
		l.pruneLocked(now)
		l.evictOverflowLocked()
	}

	bucket, ok := l.buckets[key]
	if !ok || now.Sub(bucket.windowStart) >= window {
		l.buckets[key] = rateBucket{count: 1, windowStart: now}
		return true, 0
	}

	if bucket.count >= limit {
		return false, bucket.windowStart.Add(window).Sub(now)
	}

	bucket.count++
	l.buckets[key] = bucket
	return true, 0
}

// Under a flood from many IPs, bounded memory beats perfect per-key limiting;
// an evicted key just restarts its window.
func (l *rateLimiter) evictOverflowLocked() {
	for key := range l.buckets {
		if len(l.buckets) <= rateLimiterPruneThreshold {
			return
		}
		delete(l.buckets, key)
	}
}

func (l *rateLimiter) pruneLocked(now time.Time) {
	// Buckets older than the longest window used (5 minutes) cannot influence a
	// decision.
	const maxWindow = 5 * time.Minute
	for key, bucket := range l.buckets {
		if now.Sub(bucket.windowStart) >= maxWindow {
			delete(l.buckets, key)
		}
	}
}
