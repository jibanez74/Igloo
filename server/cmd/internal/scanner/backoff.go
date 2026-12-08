package scanner

import (
	"database/sql"
	"time"
)

const (
	// After a second definitive miss each further miss doubles the wait, so an
	// unidentifiable file does not cost a lookup per scan. Provider failures
	// are not misses.
	TmdbMissBackoff                = 24 * time.Hour
	TmdbMissBackoffMax             = 7 * 24 * time.Hour
	TmdbLookupTimeout              = 30 * time.Second
	MaxConsecutiveProviderFailures = 3
	// DiscoveryPublishInterval batches Total updates while walking: per-file
	// publishing rebuilt the whole status thousands of times on big libraries.
	DiscoveryPublishInterval = 100
)

// The first miss retries on the next scan; from the second the wait doubles
// from TmdbMissBackoff up to TmdbMissBackoffMax.
func MissBackoffElapsed(attempts int64, lastAttemptAt sql.NullInt64, now time.Time) bool {
	if attempts <= 1 || !lastAttemptAt.Valid {
		return true
	}
	eligibleAt := time.Unix(lastAttemptAt.Int64, 0).Add(missBackoff(attempts))
	return !now.Before(eligibleAt)
}

// MissRetryAfter is the unix time before which the entity is not looked up
// again, on MissBackoffElapsed's schedule; invalid after the first miss.
func MissRetryAfter(attempts int64, lastAttempt time.Time) sql.NullInt64 {
	if attempts <= 1 {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: lastAttempt.Add(missBackoff(attempts)).Unix(), Valid: true}
}

func missBackoff(attempts int64) time.Duration {
	shift := min(attempts-2, 8)
	return min(TmdbMissBackoff<<shift, TmdbMissBackoffMax)
}

// ProviderBreaker stops enrichment dispatch after a fatal provider failure
// or a run of transient ones. Observe only errors from the provider's own
// client: Classify is that provider's classification.
type ProviderBreaker struct {
	Classify    func(err error) (fatal, transient bool)
	consecutive int
	Stopped     bool
}

func (b *ProviderBreaker) Observe(err error) {
	fatal, transient := b.Classify(err)
	if transient {
		b.consecutive++
	} else {
		b.consecutive = 0
	}
	if fatal || b.consecutive >= MaxConsecutiveProviderFailures {
		b.Stopped = true
	}
}
