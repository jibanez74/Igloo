package music

import (
	"igloo/cmd/internal/itunes"
	"igloo/cmd/internal/scanner"
	"time"
)

// Database caches use transaction overlays; lookup outcomes live for the scan
// and do not depend on transaction success.
type musicScanContext struct {
	// changes is nil for a library scan. A run of changes records the tracks
	// it settled in touched, and its Apple pass keeps to scope.
	changes    *scanner.Changes
	touched    []string
	scope      *musicScope
	trackIndex map[string]scanner.FileFingerprint
	// merged is set by an Apple merge: the scope must be read again before
	// the pass reads its next page, since it may hold the deleted album.
	merged            bool
	invalidatedTracks map[int64]bool
	// startedAt is when the scan began. It names the scan in a failed
	// outcome's failed_at, so the scan counts each entity's failure once.
	startedAt        time.Time
	enrichmentCounts map[string]int
	// enrichmentOutcome keys the albums already tallied into enrichmentCounts
	// by their status, so an album contributes one outcome.
	enrichmentOutcome map[string]string
	genreIDs          scanner.ScanCache[string, int64]
	// tracksLinked counts the tracks paired with an Apple Music track; a clone
	// counts its own transaction and mergeFrom adds it.
	tracksLinked int
	// appleEnabled is whether this scan looks albums up on Apple; its breaker
	// stops the lookups for the rest of the scan once Apple is failing, and
	// appleStopReported keeps the scan-wide issue to one.
	appleEnabled      bool
	appleBreaker      *scanner.ProviderBreaker
	appleStopReported bool
}

func newMusicScanContext(trackIndex map[string]scanner.FileFingerprint) *musicScanContext {
	if trackIndex == nil {
		trackIndex = make(map[string]scanner.FileFingerprint)
	}

	// Take ownership of trackIndex: loadMusicScanIndex already cleaned its keys
	// and the caller discards its reference, so no defensive copy is needed.
	return &musicScanContext{
		startedAt:         time.Now(),
		trackIndex:        trackIndex,
		invalidatedTracks: make(map[int64]bool),
		enrichmentCounts:  make(map[string]int),
		enrichmentOutcome: make(map[string]string),
		genreIDs:          scanner.NewScanCache[string, int64](),
		appleBreaker:      &scanner.ProviderBreaker{Classify: itunes.ProviderFailure},
	}
}

// touch records a settled track for a run of changes' enrichment scope.
func (scan *musicScanContext) touch(path string) {
	if scan.changes.Scoped() {
		scan.touched = append(scan.touched, path)
	}
}

func (scan *musicScanContext) clone() *musicScanContext {
	return &musicScanContext{
		startedAt:         scan.startedAt,
		invalidatedTracks: make(map[int64]bool),
		enrichmentCounts:  scan.enrichmentCounts,
		enrichmentOutcome: scan.enrichmentOutcome,
		trackIndex:        scan.trackIndex, // shared; never written inside the transaction
		genreIDs:          scan.genreIDs.Overlay(),
		appleEnabled:      scan.appleEnabled,
		appleBreaker:      scan.appleBreaker,
	}
}

func (scan *musicScanContext) mergeFrom(other *musicScanContext) {
	scan.genreIDs.MergeFrom(other.genreIDs)
	scan.tracksLinked += other.tracksLinked
	if other.merged {
		scan.merged = true
	}
}

// countEnrichment tallies one provider outcome per unique album per scan.
func (scan *musicScanContext) countEnrichment(key string, match *resolvedMatch) {
	if match == nil {
		return
	}
	_, counted := scan.enrichmentOutcome[key]
	if counted {
		return
	}
	scan.enrichmentOutcome[key] = match.status
	scan.enrichmentCounts[match.status]++
}
