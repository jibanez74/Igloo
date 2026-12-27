package main

import (
	"errors"
	"maps"
	"sync"
	"time"

	"github.com/alexedwards/scs/v2"
)

const (
	// A household has far fewer live sessions, so reaching it means replaced
	// ones piled up.
	sessionCodecMemoMax = 1024

	// Every mutation goes through this decorator in the single process, so the
	// only staleness is a session reaching its absolute lifetime; logout and
	// device revocation evict immediately, and keep out a read they raced.
	sessionStoreCacheTTL   = 30 * time.Second
	sessionStoreCacheSweep = time.Minute
)

// Every authenticated request loads the session, including each byte-range
// request and HLS segment, and the database has one shared connection (InitDB),
// so an uncached read would queue media delivery behind the scanner.
type cachedSessionStore struct {
	store scs.Store
	cache *generationCache[[]byte]
}

var errSessionNotStored = errors.New("session is not stored")

func newCachedSessionStore(store scs.Store) *cachedSessionStore {
	return &cachedSessionStore{
		store: store,
		cache: newGenerationCache[[]byte](sessionStoreCacheTTL, sessionStoreCacheSweep),
	}
}

func (s *cachedSessionStore) Find(token string) ([]byte, bool, error) {
	data, err := s.cache.resolve(token, func() ([]byte, error) {
		data, found, err := s.store.Find(token)
		if err == nil && !found {
			err = errSessionNotStored
		}
		return data, err
	})
	if errors.Is(err, errSessionNotStored) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

// Evicts instead of caching b: a delete that landed after the write would
// otherwise be undone here. Sessions are written about once per login.
func (s *cachedSessionStore) Commit(token string, b []byte, expiry time.Time) error {
	err := s.store.Commit(token, b, expiry)
	s.cache.invalidate(token)
	return err
}

// After the store's delete, so a read of the old row cannot be cached again.
func (s *cachedSessionStore) Delete(token string) error {
	err := s.store.Delete(token)
	s.cache.invalidate(token)
	return err
}

type decodedSession struct {
	deadline time.Time
	values   map[string]any
}

// scs decodes a session on every request, cached read included, and gob
// compiles a decoder per decode. Values are copied one level deep, enough for
// the integers Igloo stores.
type memoSessionCodec struct {
	scs.GobCodec
	mu      sync.RWMutex
	decoded map[string]decodedSession
}

func newMemoSessionCodec() *memoSessionCodec {
	return &memoSessionCodec{decoded: make(map[string]decodedSession)}
}

func (c *memoSessionCodec) Decode(b []byte) (time.Time, map[string]any, error) {
	c.mu.RLock()
	cached, hit := c.decoded[string(b)]
	c.mu.RUnlock()
	if hit {
		return cached.deadline, maps.Clone(cached.values), nil
	}

	deadline, values, err := c.GobCodec.Decode(b)
	if err != nil {
		return time.Time{}, nil, err
	}

	c.mu.Lock()
	isFull := len(c.decoded) >= sessionCodecMemoMax
	if isFull {
		clear(c.decoded)
	}
	c.decoded[string(b)] = decodedSession{deadline: deadline, values: maps.Clone(values)}
	c.mu.Unlock()
	return deadline, values, nil
}
