package main

import (
	"fmt"
	"igloo/cmd/internal/must"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"
)

// loginAttempts sends one attempt per X-Forwarded-For value from remoteAddr
// through clientIPMiddleware into a limiter that admits one attempt per IP,
// and returns the status codes.
func loginAttempts(t *testing.T, trustedProxies string, remoteAddr string, forwardedFor ...string) []int {
	t.Helper()

	prefixes, err := parseTrustedProxies(trustedProxies)
	if err != nil {
		t.Fatalf("parseTrustedProxies(%q): %v", trustedProxies, err)
	}

	limiter := newRateLimiter()
	handler := clientIPMiddleware(prefixes)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allows(limiter, "login:"+clientIP(r), 1, time.Minute) {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	codes := make([]int, 0, len(forwardedFor))
	for _, value := range forwardedFor {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
		req.RemoteAddr = remoteAddr
		req.Header.Set("X-Forwarded-For", value)

		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		codes = append(codes, w.Code)
	}
	return codes
}

func TestRateLimiterCannotBeBypassedByForwardedForRotation(t *testing.T) {
	codes := loginAttempts(t, "", "198.51.100.7:54321", "203.0.113.10", "203.0.113.11")
	if !slices.Equal(codes, []int{http.StatusOK, http.StatusTooManyRequests}) {
		t.Fatalf("statuses = %v, want [200 429]", codes)
	}
}

func TestRateLimiterUntrustedPeerCannotPickItsBucket(t *testing.T) {
	codes := loginAttempts(t, "10.0.0.2", "198.51.100.7:54321", "203.0.113.10", "203.0.113.11")
	if !slices.Equal(codes, []int{http.StatusOK, http.StatusTooManyRequests}) {
		t.Fatalf("statuses = %v, want [200 429]", codes)
	}
}

func TestRateLimiterSeparatesClientsBehindTrustedProxy(t *testing.T) {
	codes := loginAttempts(t, "10.0.0.2", "10.0.0.2:40000", "203.0.113.10", "203.0.113.11", "203.0.113.10")
	want := []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests}
	if !slices.Equal(codes, want) {
		t.Fatalf("statuses = %v, want %v", codes, want)
	}
}

func TestRateLimiterBoundsBucketMap(t *testing.T) {
	limiter := newRateLimiter()

	// Flood with distinct keys whose windows are all still active; the map
	// must stay bounded even though pruning alone would keep every bucket.
	total := rateLimiterPruneThreshold * 3
	for i := 0; i < total; i++ {
		allows(limiter, fmt.Sprintf("auth:198.51.%d.%d", i/256, i%256), 5, time.Minute)
	}

	limiter.mu.Lock()
	size := len(limiter.buckets)
	limiter.mu.Unlock()

	// Allow evicts down to the threshold before inserting the new key.
	if size > rateLimiterPruneThreshold+1 {
		t.Fatalf("buckets = %d, want at most %d", size, rateLimiterPruneThreshold+1)
	}
}

func TestRateLimiterAllowsConcurrentCallsSafely(t *testing.T) {
	limiter := newRateLimiter()

	const limit = 7
	const attempts = 64

	var ready sync.WaitGroup
	ready.Add(attempts)

	start := make(chan struct{})
	results := make(chan bool, attempts)

	for i := 0; i < attempts; i++ {
		go func() {
			ready.Done()
			<-start
			results <- allows(limiter, "auth:198.51.100.7", limit, time.Minute)
		}()
	}

	ready.Wait()
	close(start)

	allowed := 0
	for i := 0; i < attempts; i++ {
		if <-results {
			allowed++
		}
	}

	must.Eq(t, "allowed attempts", allowed, limit)
}

func TestRateLimiter_WindowRollsOver(t *testing.T) {
	limiter := newRateLimiter()

	current := time.Now()
	limiter.now = func() time.Time { return current }

	for i := 0; i < 3; i++ {
		if !allows(limiter, "key", 3, time.Minute) {
			t.Fatalf("attempt %d unexpectedly limited", i+1)
		}
	}
	if allows(limiter, "key", 3, time.Minute) {
		t.Fatal("4th attempt in window should be limited")
	}

	// A new window admits attempts again.
	current = current.Add(time.Minute + time.Second)
	if !allows(limiter, "key", 3, time.Minute) {
		t.Fatal("attempt after window rollover should be allowed")
	}
}

func TestRateLimiter_KeysAreIndependent(t *testing.T) {
	limiter := newRateLimiter()

	if !allows(limiter, "a", 1, time.Minute) {
		t.Fatal("first attempt for key a should be allowed")
	}
	if allows(limiter, "a", 1, time.Minute) {
		t.Fatal("second attempt for key a should be limited")
	}
	if !allows(limiter, "b", 1, time.Minute) {
		t.Fatal("key b should be unaffected by key a")
	}
}

// allows is Allow's verdict alone, for tests that do not read the wait.
func allows(limiter *rateLimiter, key string, limit int, window time.Duration) bool {
	allowed, _ := limiter.Allow(key, limit, window)
	return allowed
}

func TestRateLimiterRefusalNamesTheWindowsEnd(t *testing.T) {
	limiter := newRateLimiter()

	current := time.Now()
	limiter.now = func() time.Time { return current }

	if allowed, wait := limiter.Allow("key", 1, 5*time.Minute); !allowed || wait != 0 {
		t.Fatalf("first attempt = (%v, %v), want (true, 0)", allowed, wait)
	}

	current = current.Add(time.Minute)
	if allowed, wait := limiter.Allow("key", 1, 5*time.Minute); allowed || wait != 4*time.Minute {
		t.Fatalf("attempt a minute in = (%v, %v), want (false, 4m0s)", allowed, wait)
	}
}
