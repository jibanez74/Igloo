package music

import (
	"igloo/cmd/internal/itunes"
	"igloo/cmd/internal/scanner"
	"path/filepath"
	"time"
)

// Database caches use transaction overlays; lookup outcomes live for the scan
// and do not depend on transaction success.
type musicScanContext struct {
	// changes is nil for a library scan. A run of changes records the tracks
	// it settled in touched, the albums its deleted or moved tracks left in
	// lostAlbums, the folders they left in lostFolders and the folders of the
	// cover images among its paths in coverFolders, and its Apple pass keeps
	// to scope.
	changes *scanner.Changes
	// root is the library the run reads, cleaned; the root is no disc folder.
	root         string
	touched      []string
	lostAlbums   []int64
	lostFolders  []string
	coverFolders []string
	scope        *musicScope
	trackIndex   map[string]scanner.FileFingerprint
	// merged is set by an Apple merge: the scope must be read again before
	// the pass reads its next page, since it may hold the deleted album.
	merged            bool
	invalidatedTracks map[int64]bool
	// startedAt is when the scan began. It names the scan in a failed
	// outcome's failed_at, so the scan counts each entity's failure once.
	startedAt        time.Time
	enrichmentCounts map[string]int
	// enrichmentOutcome holds the albums already tallied into
	// enrichmentCounts, so an album contributes one outcome.
	enrichmentOutcome map[string]bool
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
		enrichmentOutcome: make(map[string]bool),
		genreIDs:          scanner.NewScanCache[string, int64](),
		appleBreaker:      &scanner.ProviderBreaker{Classify: itunes.ProviderFailure},
	}
}

// leave records, for a run of changes' enrichment scope, an album whose art
// may now be wrong: one a track left, deleted or moved to another album, or
// one a merge gave the tracks of another.
func (scan *musicScanContext) leave(album int64) {
	if scan.changes.Scoped() {
		scan.lostAlbums = append(scan.lostAlbums, album)
	}
}

// leaveFolder records the folder a deleted or moved track at path left, and
// the album folder above it when it is a disc folder, for a run of changes'
// enrichment scope: an album still beside them may now be the one their
// cover images belong to.
func (scan *musicScanContext) leaveFolder(path string) {
	if !scan.changes.Scoped() {
		return
	}
	dir := filepath.Dir(path)
	scan.lostFolders = append(scan.lostFolders, dir)
	if dir != scan.root && isDiscFolder(filepath.Base(dir)) {
		scan.lostFolders = append(scan.lostFolders, filepath.Dir(dir))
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
		changes:           scan.changes,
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
	scan.lostAlbums = append(scan.lostAlbums, other.lostAlbums...)
	if other.merged {
		scan.merged = true
	}
}

// countEnrichment tallies one provider outcome per unique album per scan.
func (scan *musicScanContext) countEnrichment(key, status string) {
	if scan.enrichmentOutcome[key] {
		return
	}
	scan.enrichmentOutcome[key] = true
	scan.enrichmentCounts[status]++
}
