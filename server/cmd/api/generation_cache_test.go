package main

import (
	"errors"
	"igloo/cmd/internal/must"
	"testing"
	"time"
)

func newTestGenerationCache() *generationCache[string] {
	return newGenerationCache[string](time.Minute, 2*time.Minute)
}

func TestGenerationCachePublishesAFillFromTheCurrentGeneration(t *testing.T) {
	c := newTestGenerationCache()

	resolved, err := c.resolve("movie:1", func() (string, error) {
		return "path", nil
	})
	must.NoErr(t, err, "resolve")
	if resolved != "path" {
		t.Errorf("resolve = %q, want %q", resolved, "path")
	}

	cached, hit := c.get("movie:1")
	if !hit {
		t.Fatal("a fill from the current generation was not published")
	}
	if cached != "path" {
		t.Errorf("cached = %q, want %q", cached, "path")
	}
}

// The guard's whole job: a fill that started before a mutation must not land in
// the cache after it, or the superseded row stays live for the rest of the TTL.
// Invalidating from inside fill is how the test pins that interleaving down.
func TestGenerationCacheDropsAFillSupersededByInvalidate(t *testing.T) {
	c := newTestGenerationCache()
	c.entries.SetDefault("movie:1", "before")

	resolved, err := c.resolve("movie:2", func() (string, error) {
		c.invalidate("movie:1")
		return "stale", nil
	})
	must.NoErr(t, err, "resolve")

	// The caller still gets what its query read; only publication is refused.
	if resolved != "stale" {
		t.Errorf("resolve = %q, want the value fill returned", resolved)
	}
	if _, hit := c.get("movie:2"); hit {
		t.Error("a fill superseded by an invalidation was published")
	}
	if _, hit := c.get("movie:1"); hit {
		t.Error("invalidate did not evict its own key")
	}
}

func TestGenerationCacheDropsAFillSupersededByInvalidateAll(t *testing.T) {
	c := newTestGenerationCache()
	c.entries.SetDefault("track:1", "before")

	_, err := c.resolve("track:2", func() (string, error) {
		c.invalidateAll()
		return "stale", nil
	})
	must.NoErr(t, err, "resolve")

	if _, hit := c.get("track:2"); hit {
		t.Error("a fill superseded by invalidateAll was published")
	}
	if _, hit := c.get("track:1"); hit {
		t.Error("invalidateAll did not flush the cache")
	}
}

func TestGenerationCacheDoesNotPublishAFailedFill(t *testing.T) {
	c := newTestGenerationCache()

	_, err := c.resolve("movie:1", func() (string, error) {
		return "", errors.New("query failed")
	})
	if err == nil {
		t.Fatal("resolve swallowed the fill error")
	}
	if _, hit := c.get("movie:1"); hit {
		t.Error("a failed fill was published")
	}
}

// A request that read its rows before an invalidation would serve the new
// entry under its old stream mapping, and renewing it would keep the newer
// generation's entry alive on a stale reader's behalf.
func TestGenerationCacheStaleSnapshotNeitherReadsNorRenews(t *testing.T) {
	c := newSlidingGenerationCache[string](time.Hour, time.Hour)
	stale := c.snapshot()
	c.invalidatePrefix("sub:movie:1:")
	c.entries.Set("sub:movie:1:2", "new cues", time.Minute)
	_, before, _ := c.entries.GetWithExpiration("sub:movie:1:2")

	_, hit := c.getAt(stale, "sub:movie:1:2")
	if hit {
		t.Fatal("a stale snapshot read the newer generation's entry")
	}
	_, after, _ := c.entries.GetWithExpiration("sub:movie:1:2")
	if !after.Equal(before) {
		t.Fatal("a stale snapshot renewed the newer generation's entry")
	}
}

func TestGenerationCacheRenewsOnHitOnlyWhenSliding(t *testing.T) {
	tests := []struct {
		name        string
		c           *generationCache[string]
		wantRenewed bool
	}{
		{"sliding", newSlidingGenerationCache[string](time.Hour, time.Hour), true},
		{"fixed", newGenerationCache[string](time.Hour, time.Hour), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.c.entries.Set("key", "value", time.Minute)

			_, hit := tt.c.getAt(tt.c.snapshot(), "key")
			if !hit {
				t.Fatal("current snapshot missed")
			}
			_, expiration, _ := tt.c.entries.GetWithExpiration("key")
			renewed := time.Until(expiration) > 30*time.Minute
			if renewed != tt.wantRenewed {
				t.Errorf("entry expires in %s after a hit, want renewed %t", time.Until(expiration), tt.wantRenewed)
			}
		})
	}
}

// The snapshot is taken before the caller's own reads, so an invalidation that
// lands before the fill starts must still keep the fill out.
func TestGenerationCacheResolveAtDropsAFillAfterAnEarlierInvalidation(t *testing.T) {
	c := newTestGenerationCache()
	gen := c.snapshot()
	c.invalidate("movie:1")

	filled := false
	resolved, err := c.resolveAt(gen, "movie:1", func() (string, bool, error) {
		filled = true
		return "stale", true, nil
	})
	must.NoErr(t, err, "resolveAt")
	if !filled || resolved != "stale" {
		t.Fatalf("resolveAt = %q (filled %t), want the fill's value", resolved, filled)
	}
	_, published := c.get("movie:1")
	if published {
		t.Error("a fill from before the invalidation was published")
	}
}

func TestGenerationCacheInvalidatePrefix(t *testing.T) {
	c := newTestGenerationCache()
	c.entries.SetDefault("sub:movie:1:2", "a")
	c.entries.SetDefault("sub:movie:1:3", "b")
	c.entries.SetDefault("sub:movie:12:2", "other file")
	c.entries.SetDefault("sub:episode:1:2", "other kind")

	_, err := c.resolve("sub:movie:1:4", func() (string, error) {
		c.invalidatePrefix("sub:movie:1:")
		return "stale", nil
	})
	must.NoErr(t, err, "resolve")

	for _, key := range []string{"sub:movie:1:2", "sub:movie:1:3", "sub:movie:1:4"} {
		_, hit := c.get(key)
		if hit {
			t.Errorf("%s survived invalidatePrefix", key)
		}
	}
	for _, key := range []string{"sub:movie:12:2", "sub:episode:1:2"} {
		_, hit := c.get(key)
		if !hit {
			t.Errorf("invalidatePrefix removed unrelated %s", key)
		}
	}
}

func TestGenerationCacheResolveAtHitSkipsTheFillAndRenews(t *testing.T) {
	c := newSlidingGenerationCache[string](time.Hour, time.Hour)
	c.entries.Set("key", "cached", time.Minute)

	resolved, err := c.resolveAt(c.snapshot(), "key", func() (string, bool, error) {
		t.Fatal("a hit ran the fill")
		return "", true, nil
	})
	must.NoErr(t, err, "resolveAt")
	must.Eq(t, "resolveAt", resolved, "cached")
	_, expiration, _ := c.entries.GetWithExpiration("key")
	renewed := time.Until(expiration) > 30*time.Minute
	if !renewed {
		t.Errorf("entry expires in %s after a hit, want about an hour", time.Until(expiration))
	}
}

// A fill that says its value must not outlive the TTL keeps the expiry its
// publish set through every hit, until a fill that may be renewed replaces it.
func TestGenerationCacheResolveAtKeepsTheExpiryOfAFillThatMayNotBeRenewed(t *testing.T) {
	c := newSlidingGenerationCache[string](time.Hour, time.Hour)
	fill := func(value string, renewable bool) func() (string, bool, error) {
		return func() (string, bool, error) { return value, renewable, nil }
	}
	expiresIn := func() time.Duration {
		t.Helper()
		_, expiration, found := c.entries.GetWithExpiration("key")
		must.Eq(t, "cached", found, true)
		return time.Until(expiration)
	}

	// As if the hour were nearly over when the next hit comes.
	shortenExpiry := func(c *generationCache[string], key string) {
		cached, found := c.entries.Get(key)
		must.Eq(t, "cached", found, true)
		c.entries.Set(key, cached, time.Minute)
	}

	_, err := c.resolveAt(c.snapshot(), "key", fill("partial", false))
	must.NoErr(t, err, "resolveAt")
	shortenExpiry(c, "key")
	hit, isHit := c.getAt(c.snapshot(), "key")
	must.Eq(t, "hit", hit, "partial")
	must.Eq(t, "is a hit", isHit, true)
	if expiresIn() > 2*time.Minute {
		t.Errorf("a hit renewed an entry its fill said may not be: expires in %s", expiresIn())
	}

	c.entries.Delete("key")
	_, err = c.resolveAt(c.snapshot(), "key", fill("whole", true))
	must.NoErr(t, err, "resolveAt")
	shortenExpiry(c, "key")
	c.getAt(c.snapshot(), "key")
	if expiresIn() < 30*time.Minute {
		t.Errorf("a hit did not renew an entry its fill said may be: expires in %s", expiresIn())
	}
}

// Stream-file lookups sit on every range request; a warm hit must not wait on
// an invalidation, nor turn into a database read because one landed.
func TestGenerationCacheResolveHitSkipsGenerationMutex(t *testing.T) {
	c := newTestGenerationCache()
	c.entries.Set("movie:1", "path", time.Minute)
	_, before, _ := c.entries.GetWithExpiration("movie:1")

	c.mu.Lock()
	defer c.mu.Unlock()
	done := make(chan string, 1)
	go func() {
		resolved, _ := c.resolve("movie:1", func() (string, error) {
			return "filled", nil
		})
		done <- resolved
	}()
	select {
	case resolved := <-done:
		must.Eq(t, "resolve", resolved, "path")
	case <-time.After(5 * time.Second):
		t.Fatal("a warm hit waited on the generation lock")
	}
	_, after, _ := c.entries.GetWithExpiration("movie:1")
	if !after.Equal(before) {
		t.Error("a hit on a fixed-TTL cache renewed the entry")
	}
}
