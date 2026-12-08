package tmdb

import (
	"fmt"
	"time"

	cache "github.com/patrickmn/go-cache"
)

const (
	tmdbMovieCacheTTL     = 15 * time.Minute
	tmdbMovieCacheCleanup = 5 * time.Minute
	// Kept longer than a movie's details, with its own cache so a scan filling the
	// response cache never empties it.
	tmdbInTheatersCacheTTL = time.Hour
	inTheatersCacheKey     = "movies:in-theaters"
	// A scan asks for each title once, so an unbounded cache would hold a first
	// scan's responses and answer almost none; a show's seasons are asked close
	// together and still hit after the cache is emptied.
	tmdbCacheMaxEntries = 64
)

func movieCacheKey(id int) string {
	return fmt.Sprintf("movie:%d", id)
}

func (t *tmdbClient) getMovie(id int) (*TmdbMovie, bool) {
	v, _ := t.movieCache.Get(movieCacheKey(id))
	movie, ok := v.(*TmdbMovie)
	return movie, ok
}

func (t *tmdbClient) setMovie(id int, movie *TmdbMovie) {
	t.cacheSet(movieCacheKey(id), movie, cache.DefaultExpiration)
}

func (t *tmdbClient) cacheSet(key string, value any, ttl time.Duration) {
	_, isKept := t.movieCache.Get(key)
	isFull := !isKept && t.movieCache.ItemCount() >= tmdbCacheMaxEntries
	if isFull {
		t.movieCache.Flush()
	}
	t.movieCache.Set(key, value, ttl)
}

func (t *tmdbClient) ClearCache() {
	t.movieCache.Flush()
	t.inTheaters.Flush()
}
