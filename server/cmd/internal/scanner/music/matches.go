package music

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/scanner"
)

// Each entity keeps one outcome per provider in music_provider_matches: how
// that provider's lookups settled it. Apple, which a scan asks, is the one
// identity provider: it merges two local albums of one collection. The
// background worker's providers, Spotify among them, never merge.
const (
	musicEntityAlbum     = "album"
	musicEntityMusician  = "musician"
	musicEntityTrack     = "track"
	musicProviderSpotify = "spotify"
	musicProviderApple   = "apple"
	musicStatusMatched   = "matched"
	musicStatusFailed    = "failed"
	musicStatusUnmatched = "unmatched"
	// musicAppleReasonNotListed records an album, or a track of a matched
	// album, whose Apple id the catalog no longer lists.
	musicAppleReasonNotListed = "not_listed"
)

// resolvedMatch is one lookup's outcome. A miss keeps the best candidate's
// name and, when one was scored, its score, so it can be explained later.
type resolvedMatch struct {
	status    string
	reason    sql.NullString
	candidate sql.NullString
	score     sql.NullInt64
}

// saveMusicMatch records the provider's outcome for an entity; a nil match
// leaves the stored one alone. A failed outcome counts the runs in a row whose
// lookup failed, and from the second holds the entity back on the scanner's
// miss backoff, so a lookup that keeps failing is not paid for on every run.
// One run counts once, however often it saves the same failure. The count
// lives in the row, so a rolled-back transaction takes it back too.
func saveMusicMatch(ctx context.Context, qtx *database.Queries, scan *musicScanContext, provider, entityType string, entityID int64, match *resolvedMatch) error {
	return saveProviderOutcome(ctx, qtx, scan.startedAt.UnixMilli(), provider, entityType, entityID, match)
}

// saveProviderOutcome is saveMusicMatch for any run that counts a failure
// once, a scan or a pass of the background worker, which runID names.
func saveProviderOutcome(ctx context.Context, qtx *database.Queries, runID int64, provider, entityType string, entityID int64, match *resolvedMatch) error {
	if match == nil {
		return nil
	}

	var attempts int64
	var failedAt, retryAfter sql.NullInt64
	if match.status == musicStatusFailed {
		previous, err := qtx.GetMusicProviderMatchFailure(ctx, database.GetMusicProviderMatchFailureParams{
			EntityType: entityType,
			EntityID:   entityID,
			Provider:   provider,
		})
		hasPrevious := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		countedThisScan := hasPrevious && previous.FailedAt.Valid && previous.FailedAt.Int64 == runID
		if countedThisScan {
			attempts, failedAt, retryAfter = previous.Attempts, previous.FailedAt, previous.RetryAfter
		} else {
			if hasPrevious {
				attempts = previous.Attempts
			}
			attempts++
			failedAt = sql.NullInt64{Int64: runID, Valid: true}
			retryAfter = scanner.MissRetryAfter(attempts, time.Now())
		}
	}

	return qtx.UpsertMusicProviderMatch(ctx, database.UpsertMusicProviderMatchParams{
		EntityType: entityType,
		EntityID:   entityID,
		Provider:   provider,
		Status:     match.status,
		Reason:     match.reason,
		Candidate:  match.candidate,
		Score:      match.score,
		Attempts:   attempts,
		FailedAt:   failedAt,
		RetryAfter: retryAfter,
	})
}

// albumTypeValue keeps a provider's album type inside the albums.album_type
// CHECK; any other value is stored as unknown rather than failing the write.
func albumTypeValue(albumType string) sql.NullString {
	switch albumType {
	case "album", "single", "compilation":
		return sql.NullString{String: albumType, Valid: true}
	}
	return sql.NullString{}
}

// saveAppleAlbum stores Apple's album type and track count, 0 for none, as
// the album's fallbacks and re-runs the type and count rules: the tracks'
// compilation flag wins over the type, and Apple's values over the other
// providers'.
func saveAppleAlbum(ctx context.Context, qtx *database.Queries, albumID int64, albumType string, totalTracks int) error {
	err := qtx.SaveMusicAlbumApple(ctx, database.SaveMusicAlbumAppleParams{AlbumID: albumID, AppleAlbumType: albumTypeValue(albumType), AppleTotalTracks: helpers.NullInt64(int64(totalTracks))})
	if err != nil {
		return err
	}
	err = qtx.ReconcileMusicAlbumType(ctx, albumID)
	if err != nil {
		return err
	}
	return qtx.ReconcileMusicAlbumProviderTotal(ctx, albumID)
}

// noteProviderStop reports a provider's breaker tripping once per scan and
// returns whether it has tripped.
func (s *Scanner) noteProviderStop(report *scanReport, breaker *scanner.ProviderBreaker, reported *bool, provider, reason string) bool {
	if !breaker.Stopped {
		return false
	}
	if !*reported {
		*reported = true
		s.logger.Warn("provider lookups stopped for this scan", "run", report.status.RunID, "provider", provider)
		report.Issue("", scanner.PhaseEnrichment, reason)
		s.publish(report)
	}
	return true
}

// persistEnrichment commits one scan-time enrichment outside a track
// transaction.
func (s *Scanner) persistEnrichment(ctx context.Context, scan *musicScanContext, persist func(*database.Queries, *musicScanContext) error) error {
	txScan := scan.clone()
	err := s.tx.Run(ctx, func(qtx *database.Queries) error {
		return persist(qtx, txScan)
	}, func() {
		for id := range txScan.invalidatedTracks {
			s.invalidateCommittedTrack(id)
		}
	})
	if err != nil {
		return err
	}
	scan.mergeFrom(txScan)
	return nil
}
