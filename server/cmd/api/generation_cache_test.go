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

// As if d had passed with no read of the entry: neither its freshness nor
// its retention renewed.
func ageFixedLife[T any](t *testing.T, c *generationCache[T], key string, d time.Duration) {
	t.Helper()
	cached, expiration, found := c.entries.GetWithExpiration(key)
	must.Eq(t, "cached", found, true)
	entry, isFixedLife := cached.(*fixedLifeEntry[T])
	must.Eq(t, "fixed-life entry", isFixedLife, true)
	entry.freshUntil = entry.freshUntil.Add(-d)
	retention := time.Until(expiration.Add(-d))
	if retention <= 0 {
		c.entries.Delete(key)
		return
	}
	c.entries.Set(key, entry, retention)
}

// A fill that says its value must not be served past the TTL is a miss once
// its TTL from publish is over, however often it was read, until a fill that
// may be renewed replaces it. It is kept, read or not, for another TTL.
func TestGenerationCacheResolveAtServesAFillThatMayNotBeRenewedForItsTTL(t *testing.T) {
	c := newSlidingGenerationCache[string](time.Hour, time.Hour)
	fill := func(value string, renewable bool) func() (string, bool, error) {
		return func() (string, bool, error) { return value, renewable, nil }
	}

	_, err := c.resolveAt(c.snapshot(), "key", fill("partial", false))
	must.NoErr(t, err, "resolveAt")
	hit, isHit := c.getAt(c.snapshot(), "key")
	must.Eq(t, "hit", hit, "partial")
	must.Eq(t, "is a hit", isHit, true)

	ageFixedLife(t, c, "key", time.Hour+time.Minute)
	hit, isHit = c.getAt(c.snapshot(), "key")
	must.Eq(t, "hit past the TTL", hit, "")
	must.Eq(t, "is a hit past the TTL", isHit, false)
	_, found := c.entries.Get("key")
	must.Eq(t, "kept past the TTL with no read", found, true)

	ageFixedLife(t, c, "key", time.Hour)
	_, found = c.entries.Get("key")
	must.Eq(t, "kept a TTL past the TTL", found, false)

	_, err = c.resolveAt(c.snapshot(), "key", fill("whole", true))
	must.NoErr(t, err, "resolveAt")
	hit, isHit = c.getAt(c.snapshot(), "key")
	must.Eq(t, "hit after a renewable fill", hit, "whole")
	must.Eq(t, "is a hit after a renewable fill", isHit, true)
}

// A refresh that fails answers with the value it was to replace, which is
// served for another TTL, rather than failing every request until one works.
func TestGenerationCacheFailedRefreshOfAFixedLifeEntryServesItAgain(t *testing.T) {
	failed := errors.New("ffmpeg timed out")
	failing := func() (string, bool, error) { return "", false, failed }
	tests := []struct {
		name string
		// Runs during the failing fill.
		meanwhile func(t *testing.T, c *generationCache[string])
		want      string
		wantHit   string
		// Answered without the fill's error.
		wantNoErr bool
	}{
		{name: "nothing else happened", meanwhile: func(*testing.T, *generationCache[string]) {}, want: "partial", wantHit: "partial"},
		{
			name:      "an invalidation",
			meanwhile: func(_ *testing.T, c *generationCache[string]) { c.invalidate("key") },
		},
		{
			name:      "another key's invalidation",
			meanwhile: func(_ *testing.T, c *generationCache[string]) { c.invalidate("other") },
		},
		{
			name: "the read outlasting the entry's retention",
			meanwhile: func(t *testing.T, c *generationCache[string]) {
				_, expiration, found := c.entries.GetWithExpiration("key")
				must.Eq(t, "kept while the read runs", found, true)
				must.Eq(t, "kept however long the read runs", expiration.IsZero(), true)
			},
			want: "partial", wantHit: "partial",
		},
		{
			name: "another fill published",
			meanwhile: func(_ *testing.T, c *generationCache[string]) {
				_, _ = c.fillAt(c.snapshot(), "key", func() (string, bool, error) { return "whole", true, nil })
			},
			want: "whole", wantHit: "whole", wantNoErr: true,
		},
		{
			name: "another fill failed and served it again",
			meanwhile: func(_ *testing.T, c *generationCache[string]) {
				_, _ = c.fillAt(c.snapshot(), "key", failing)
			},
			want: "partial", wantHit: "partial", wantNoErr: true,
		},
		{
			name: "another fill published, which expired since",
			meanwhile: func(_ *testing.T, c *generationCache[string]) {
				_, _ = c.fillAt(c.snapshot(), "key", func() (string, bool, error) { return "whole", true, nil })
				c.entries.Delete("key")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newSlidingGenerationCache[string](time.Hour, time.Hour)
			_, err := c.resolveAt(c.snapshot(), "key", func() (string, bool, error) { return "partial", false, nil })
			must.NoErr(t, err, "resolveAt")
			ageFixedLife(t, c, "key", time.Hour+time.Minute)

			gen := c.snapshot()
			resolved, err := c.resolveAt(gen, "key", func() (string, bool, error) {
				tt.meanwhile(t, c)
				return failing()
			})

			must.Eq(t, "error", errors.Is(err, failed), !tt.wantNoErr)
			must.Eq(t, "answered with", resolved, tt.want)
			hit, _ := c.getAt(c.snapshot(), "key")
			must.Eq(t, "served after", hit, tt.wantHit)
		})
	}

	t.Run("no entry before", func(t *testing.T) {
		c := newSlidingGenerationCache[string](time.Hour, time.Hour)
		resolved, err := c.resolveAt(c.snapshot(), "key", failing)
		must.Eq(t, "error", errors.Is(err, failed), true)
		must.Eq(t, "answered with", resolved, "")
	})
}

// A refresh that an invalidation keeps out leaves the entry pinned while a
// refresh started after that invalidation still runs, so that one's failure
// can answer with it.
func TestGenerationCacheRefreshKeptOutLeavesTheEntryPinnedForAnother(t *testing.T) {
	failed := errors.New("ffmpeg timed out")
	c := newSlidingGenerationCache[string](time.Hour, time.Hour)
	_, err := c.resolveAt(c.snapshot(), "key", func() (string, bool, error) { return "partial", false, nil })
	must.NoErr(t, err, "resolveAt")
	ageFixedLife(t, c, "key", time.Hour+time.Minute)

	// fill runs in its own goroutine, and fails once released.
	refresh := func(gen uint64) (release chan struct{}, done chan error) {
		started := make(chan struct{})
		release, done = make(chan struct{}), make(chan error, 1)
		go func() {
			_, err := c.fillAt(gen, "key", func() (string, bool, error) {
				close(started)
				<-release
				return "", false, failed
			})
			done <- err
		}()
		<-started
		return release, done
	}

	releaseOld, oldDone := refresh(c.snapshot())
	c.invalidate("other")
	releaseNew, newDone := refresh(c.snapshot())

	close(releaseOld)
	<-oldDone
	_, expiration, found := c.entries.GetWithExpiration("key")
	must.Eq(t, "kept", found, true)
	must.Eq(t, "still pinned", expiration.IsZero(), true)

	close(releaseNew)
	must.Eq(t, "error", errors.Is(<-newDone, failed), true)
	hit, _ := c.getAt(c.snapshot(), "key")
	must.Eq(t, "served after", hit, "partial")
}

// A refresh that an invalidation keeps out gives the entry it was to replace
// back the retention its publish set.
func TestGenerationCacheRefreshKeptOutUnpinsTheEntry(t *testing.T) {
	for _, fillErr := range []error{nil, errors.New("ffmpeg timed out")} {
		c := newSlidingGenerationCache[string](time.Hour, time.Hour)
		_, err := c.resolveAt(c.snapshot(), "key", func() (string, bool, error) { return "partial", false, nil })
		must.NoErr(t, err, "resolveAt")
		ageFixedLife(t, c, "key", time.Hour+time.Minute)

		_, _ = c.resolveAt(c.snapshot(), "key", func() (string, bool, error) {
			c.invalidate("other")
			return "whole", true, fillErr
		})

		cached, expiration, found := c.entries.GetWithExpiration("key")
		must.Eq(t, "kept", found, true)
		entry, isFixedLife := cached.(*fixedLifeEntry[string])
		must.Eq(t, "the entry it was to replace", isFixedLife && entry.value == "partial", true)
		retention := time.Until(expiration)
		if retention <= 0 || retention > time.Hour {
			t.Errorf("fill error %v: retention %s, want the hour left of its publish's", fillErr, retention)
		}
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

func TestGenerationCacheInvalidateMatching(t *testing.T) {
	c := newGenerationCache[int](time.Minute, time.Minute)
	fill := func(value int) func() (int, error) {
		return func() (int, error) { return value, nil }
	}
	for key, value := range map[string]int{"odd": 1, "even": 2} {
		_, err := c.resolve(key, fill(value))
		must.NoErr(t, err, "fill "+key)
	}

	// The value a fill is about to publish cannot be matched yet, so every fill
	// in flight is kept out.
	_, err := c.resolve("racing", func() (int, error) {
		c.invalidateMatching(func(value int) bool { return value%2 == 1 })
		return 3, nil
	})
	must.NoErr(t, err, "racing fill")

	for key, want := range map[string]bool{"odd": false, "even": true, "racing": false} {
		_, cached := c.get(key)
		if cached != want {
			t.Errorf("%s cached = %t, want %t", key, cached, want)
		}
	}
}
