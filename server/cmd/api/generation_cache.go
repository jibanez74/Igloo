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
	renewOnHit bool

	// mu pairs the counter with a write; go-cache's own lock does not.
	mu  sync.Mutex
	gen uint64
	// Keys whose entry hits do not renew, under mu: a fill said its value
	// should not outlive the TTL from its publish.
	fixedLife map[string]struct{}
}

func newGenerationCache[T any](ttl time.Duration, sweep time.Duration) *generationCache[T] {
	return &generationCache[T]{entries: cache.New(ttl, sweep)}
}

// The TTL is an idle lifetime: every getAt or resolveAt hit restarts it.
func newSlidingGenerationCache[T any](ttl time.Duration, sweep time.Duration) *generationCache[T] {
	c := newGenerationCache[T](ttl, sweep)
	c.renewOnHit = true
	return c
}

func (c *generationCache[T]) get(key string) (T, bool) {
	cached, _ := c.entries.Get(key)
	resolved, ok := cached.(T)
	return resolved, ok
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
	resolved, ok := c.get(key)
	_, fixed := c.fixedLife[key]
	renew := ok && c.renewOnHit && !fixed
	if renew {
		_ = c.entries.Replace(key, resolved, cache.DefaultExpiration)
	}
	return resolved, ok
}

// Call after the mutation commits, so a racing fill reads the new row or is discarded.
func (c *generationCache[T]) invalidate(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.gen++
	c.entries.Delete(key)
	delete(c.fixedLife, key)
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
	for key := range c.fixedLife {
		if strings.HasPrefix(key, prefix) {
			delete(c.fixedLife, key)
		}
	}
}

func (c *generationCache[T]) invalidateAll() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.gen++
	c.entries.Flush()
	clear(c.fixedLife)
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
func (c *generationCache[T]) fillAt(gen uint64, key string, fill func() (T, bool, error)) (T, error) {
	resolved, renewable, err := fill()
	if err != nil {
		var zero T
		return zero, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return resolved, nil
	}
	c.entries.SetDefault(key, resolved)
	if renewable {
		delete(c.fixedLife, key)
		return resolved, nil
	}
	if c.fixedLife == nil {
		c.fixedLife = make(map[string]struct{})
	}
	c.fixedLife[key] = struct{}{}
	return resolved, nil
}
