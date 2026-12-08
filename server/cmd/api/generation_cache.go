package main

import (
	"sync"
	"time"

	"github.com/patrickmn/go-cache"
)

// Fills are ordered against invalidations: a reader still in its query when a
// delete evicts the key must not publish the pre-mutation row. The generation
// is global, not per-key; invalidations are rare. The TTL is only a backstop.
type generationCache[T any] struct {
	entries *cache.Cache

	// mu pairs the counter with a write; go-cache's own lock does not.
	mu  sync.Mutex
	gen uint64
}

func newGenerationCache[T any](ttl time.Duration, sweep time.Duration) *generationCache[T] {
	return &generationCache[T]{entries: cache.New(ttl, sweep)}
}

func (c *generationCache[T]) get(key string) (T, bool) {
	cached, _ := c.entries.Get(key)
	resolved, ok := cached.(T)
	return resolved, ok
}

// Call after the mutation commits, so a racing fill reads the new row or is discarded.
func (c *generationCache[T]) invalidate(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.gen++
	c.entries.Delete(key)
}

func (c *generationCache[T]) invalidateAll() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.gen++
	c.entries.Flush()
}

// A rejected fill is still returned to this caller, only kept out of the cache.
// The generation check and the publish share invalidate's critical section.
func (c *generationCache[T]) resolve(key string, fill func() (T, error)) (T, error) {
	cached, hit := c.get(key)
	if hit {
		return cached, nil
	}

	c.mu.Lock()
	gen := c.gen
	c.mu.Unlock()

	resolved, err := fill()
	if err != nil {
		var zero T
		return zero, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen == gen {
		c.entries.SetDefault(key, resolved)
	}

	return resolved, nil
}
