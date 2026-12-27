package main

import (
	"strings"
	"sync"
	"time"

	"github.com/patrickmn/go-cache"
)

// Fills are ordered against invalidations: a reader still in its query when a
// delete evicts the key must not publish the pre-mutation row. The generation
// is global, not per-key: an invalidation also keeps in-flight fills for
// unrelated keys out of the cache, so a scan committing files can leave a slow
// fill, such as a WebVTT extraction, uncached until the scan settles. The TTL
// is only a backstop, unless the cache renews on hit.
type generationCache[T any] struct {
	entries    *cache.Cache
	ttl        time.Duration
	renewOnHit bool

	// mu pairs the counter with a write; go-cache's own lock does not.
	mu  sync.Mutex
	gen uint64
}

// An entry whose fill said it should not be served past the TTL from its
// publish, however often it is read. It is kept for another TTL after that,
// read or not, and for as long as a refresh of it runs, so a refresh that fails
// can answer with it again (fillAt).
type fixedLifeEntry[T any] struct {
	value      T
	freshUntil time.Time
	// Refreshes that pinned it and are still running; guarded by mu.
	refreshing int
}

func newGenerationCache[T any](ttl time.Duration, sweep time.Duration) *generationCache[T] {
	return &generationCache[T]{entries: cache.New(ttl, sweep), ttl: ttl}
}

// The TTL is an idle lifetime: every getAt or resolveAt hit restarts it.
func newSlidingGenerationCache[T any](ttl time.Duration, sweep time.Duration) *generationCache[T] {
	c := newGenerationCache[T](ttl, sweep)
	c.renewOnHit = true
	return c
}

func (c *generationCache[T]) get(key string) (T, bool) {
	resolved, _, ok := c.lookup(key)
	return resolved, ok
}

// A fixed-life entry past its TTL is a miss, but is still returned as such.
func (c *generationCache[T]) lookup(key string) (resolved T, fixedLife *fixedLifeEntry[T], ok bool) {
	cached, _ := c.entries.Get(key)
	entry, isFixedLife := cached.(*fixedLifeEntry[T])
	if isFixedLife {
		fresh := time.Now().Before(entry.freshUntil)
		return entry.value, entry, fresh
	}
	resolved, ok = cached.(T)
	return resolved, nil, ok
}

// Callers that read the fill's inputs before resolveAt take the snapshot first,
// so an invalidation during those reads keeps the fill out.
func (c *generationCache[T]) snapshot() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen
}

// A caller from an older generation read pre-invalidation rows: it neither
// reads nor renews a newer generation's entry.
func (c *generationCache[T]) getAt(gen uint64, key string) (T, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	var zero T
	stale := gen != c.gen
	if stale {
		return zero, false
	}
	resolved, fixedLife, ok := c.lookup(key)
	renew := ok && c.renewOnHit && fixedLife == nil
	if renew {
		_ = c.entries.Replace(key, resolved, cache.DefaultExpiration)
	}
	if !ok {
		var zero T
		return zero, false
	}
	return resolved, true
}

// Call after the mutation commits, so a racing fill reads the new row or is discarded.
func (c *generationCache[T]) invalidate(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.gen++
	c.entries.Delete(key)
}

func (c *generationCache[T]) invalidatePrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.gen++
	for key := range c.entries.Items() {
		matches := strings.HasPrefix(key, prefix)
		if matches {
			c.entries.Delete(key)
		}
	}
}

// For entries whose key the caller does not have. A fill in flight is kept out
// whether or not anything matched.
func (c *generationCache[T]) invalidateMatching(match func(T) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.gen++
	for key := range c.entries.Items() {
		value, fixedLife, fresh := c.lookup(key)
		matches := (fresh || fixedLife != nil) && match(value)
		if matches {
			c.entries.Delete(key)
		}
	}
}

func (c *generationCache[T]) invalidateAll() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.gen++
	c.entries.Flush()
}

// For fixed-TTL caches: a hit skips the generation mutex and never renews. An
// entry still cached was published after the last invalidation that could
// have evicted it.
func (c *generationCache[T]) resolve(key string, fill func() (T, error)) (T, error) {
	cached, hit := c.get(key)
	if hit {
		return cached, nil
	}
	return c.fillAt(c.snapshot(), key, func() (T, bool, error) {
		resolved, err := fill()
		return resolved, true, err
	})
}

// fill also says whether hits may renew what it returns; one that may not
// expires the TTL after its publish however often it is read.
func (c *generationCache[T]) resolveAt(gen uint64, key string, fill func() (T, bool, error)) (T, error) {
	cached, hit := c.getAt(gen, key)
	if hit {
		return cached, nil
	}
	return c.fillAt(gen, key, fill)
}

// A rejected fill is still returned to this caller, only kept out of the cache.
// The generation check and the publish share invalidate's critical section.
//
// A fill that fails where a fixed-life entry has gone past its TTL returns
// that entry's value with the error, and serves it for another TTL, after
// which the next request tries again: what it was made from is no worse than
// before, and failing every request would only repeat the fill. The entry is
// pinned while the fill runs, which can outlast its retention, so one gone by
// then was replaced or invalidated, and is not brought back. Where another
// fill replaced it, the failed one answers with that fill's value while it
// is served.
func (c *generationCache[T]) fillAt(gen uint64, key string, fill func() (T, bool, error)) (T, error) {
	c.mu.Lock()
	var expired *fixedLifeEntry[T]
	if c.gen == gen {
		_, entry, fresh := c.lookup(key)
		if !fresh && entry != nil {
			expired = entry
			expired.refreshing++
			c.entries.Set(key, entry, cache.NoExpiration)
		}
	}
	c.mu.Unlock()

	resolved, renewable, err := fill()

	c.mu.Lock()
	defer c.mu.Unlock()
	cached, _ := c.entries.Get(key)
	pinned := expired != nil && cached == any(expired)
	if expired != nil {
		expired.refreshing--
	}
	lastRefresh := pinned && expired.refreshing == 0
	if c.gen != gen && lastRefresh {
		c.unpin(key, expired)
	}
	if err != nil {
		var zero T
		if c.gen != gen || expired == nil {
			return zero, err
		}
		if !pinned {
			current, _, fresh := c.lookup(key)
			if fresh {
				return current, nil
			}
			return zero, err
		}
		c.publishFixedLife(key, expired.value)
		return expired.value, err
	}
	if c.gen != gen {
		return resolved, nil
	}
	if renewable {
		c.entries.SetDefault(key, resolved)
	} else {
		c.publishFixedLife(key, resolved)
	}
	return resolved, nil
}

// Retained for a TTL past its last moment served, so a hit never renews it.
func (c *generationCache[T]) publishFixedLife(key string, value T) {
	freshUntil := time.Now().Add(c.ttl)
	c.entries.Set(key, &fixedLifeEntry[T]{value: value, freshUntil: freshUntil}, 2*c.ttl)
}

// Gives a pinned entry back the retention its publish set.
func (c *generationCache[T]) unpin(key string, entry *fixedLifeEntry[T]) {
	retention := time.Until(entry.freshUntil.Add(c.ttl))
	if retention <= 0 {
		c.entries.Delete(key)
		return
	}
	c.entries.Set(key, entry, retention)
}
