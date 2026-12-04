package music

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"igloo/cmd/internal/providerhttp"
	"igloo/cmd/internal/scanner"
)

// The provider lookup stages share one loop: each asks a provider about one
// entity at a time, then saves what it found.

// lookupStage is one stage's run over items, entities of type T whose lookup
// finds an R.
type lookupStage[T, R any] struct {
	name LookupStage
	// label names the stage in logs.
	label    string
	settings LookupSettings
	items    []T
	id       func(T) int64
	// albums lists the albums whose retry pass looks the items up again. It
	// runs once for all the items a stage leaves, so a pause waits for one
	// query, not one per item.
	albums func(ctx context.Context, items []T) ([]int64, error)
	// look asks the providers; an error it returns is a provider's.
	look func(ctx context.Context, item T) (R, error)
	// save stores what look found, or that it failed with lookupErr, and
	// reports the outcome's status, lookupSkipped for an item gone since it
	// was read, and whether the catalog changed.
	save func(ctx context.Context, item T, found R, lookupErr error) (status string, changed bool, err error)
	// art marks a stage that changes images, which the artwork syncer then
	// downloads as the stage goes.
	art bool
	// classify sorts the errors look returns for the stage's breaker; nil is
	// lookupFailure.
	classify func(error) (fatal, transient bool)
}

// runLookupStage looks up every item in turn. An item the provider keeps
// refusing is skipped, as the MusicBrainz stage skips an album, and waits
// for the retry pass with the items an outage stopped the stage before.
// A settings save that changes the lookups asks for a pass of its own, so
// it stops the stage with nothing left over.
func runLookupStage[T, R any](ctx context.Context, s *Scanner, stage lookupStage[T, R]) error {
	// A stage with nothing to look up leaves the latest stage's line as it is.
	if len(stage.items) == 0 {
		return nil
	}
	started := s.now()
	name := stage.name
	s.setLookups(func(status *LookupStatus) {
		*status = LookupStatus{Stage: &name, Total: len(stage.items)}
	})
	classify := stage.classify
	if classify == nil {
		classify = lookupFailure
	}
	breaker := scanner.ProviderBreaker{Classify: classify}
	changed, sinceRequest := 0, 0
	lastRequest := started
	var left []int64
	leave := func(items ...T) {
		// The retry is queued even when a pause cancelled ctx.
		albums, err := stage.albums(context.WithoutCancel(ctx), items)
		if err != nil {
			s.logger.Debug("failed to list the albums to retry lookups with", "stage", stage.label, "items", len(items), "error", err)
		}
		left = append(left, albums...)
	}
	defer func() {
		if len(left) > 0 {
			s.retryLookupsLater(left)
		}
		if stage.art && changed > 0 {
			s.lookupsChanged()
		}
		status := s.Status().Lookups
		summary := []any{
			"processed", status.Processed, "total", status.Total, "matched", status.Matched, "unmatched", status.Unmatched,
			"failed", status.Failed, "changed", changed, "duration", s.now().Sub(started).Round(time.Millisecond),
		}
		if changed > 0 || status.Failed > 0 {
			s.logger.Info("music "+stage.label+" pass finished", summary...)
		} else {
			s.logger.Debug("music "+stage.label+" pass finished", summary...)
		}
	}()

	for i, item := range stage.items {
		if ctx.Err() != nil {
			leave(stage.items[i:]...)
			return ctx.Err()
		}
		if s.lookupSettings() != stage.settings {
			left = nil
			return nil
		}
		found, lookupErr := stage.look(ctx, item)
		if ctx.Err() != nil {
			leave(stage.items[i:]...)
			return ctx.Err()
		}
		// A save that changed the settings during the lookup asked for a
		// pass of its own, which reads every album again; what the old
		// settings found is not saved, and nothing waits for the retry pass.
		if s.lookupSettings() != stage.settings {
			left = nil
			return nil
		}
		breaker.Observe(lookupErr)
		if breaker.Stopped {
			s.logger.Warn("music "+stage.label+" lookups stopped for this pass; the rest are retried later", "error", lookupErr, "retry_in", s.lookupRetryDelay)
			leave(stage.items[i:]...)
			return nil
		}
		if errors.Is(lookupErr, providerhttp.ErrUnavailable) {
			s.logger.Debug("the service kept refusing the lookup; skipped", "stage", stage.label, "id", stage.id(item))
			leave(item)
			s.setLookups(func(status *LookupStatus) {
				status.Processed++
				status.Failed++
			})
			continue
		}
		if lookupErr != nil {
			s.logger.Debug("lookup failed", "stage", stage.label, "id", stage.id(item), "error", lookupErr)
		}
		status, itemChanged, err := stage.save(ctx, item, found, lookupErr)
		if err != nil {
			return err
		}
		if itemChanged {
			changed++
			sinceRequest++
			s.noteLookupChange()
		}
		s.setLookups(func(lookups *LookupStatus) {
			lookups.Processed++
			switch status {
			case lookupSkipped:
			case musicStatusMatched:
				lookups.Matched++
			case musicStatusUnmatched:
				lookups.Unmatched++
			default:
				lookups.Failed++
			}
		})
		isRequestDue := stage.art && (sinceRequest >= artworkRequestEvery || (sinceRequest > 0 && s.now().Sub(lastRequest) >= artworkRequestInterval))
		if isRequestDue {
			s.lookupsChanged()
			sinceRequest, lastRequest = 0, s.now()
		}
	}
	return nil
}

// lookupSkipped is the status save reports for an item it saved nothing for,
// as one deleted since the stage read it: it counts as processed only.
const lookupSkipped = "skipped"

// lookupFailure classifies a lookup error for scanner.ProviderBreaker:
// failures that come in a row, as in an outage, stop the stage. A refusal is
// no failure: the service answered, so it is reachable.
func lookupFailure(err error) (fatal, transient bool) {
	if errors.Is(err, providerhttp.ErrUnavailable) {
		return false, false
	}
	return false, err != nil
}

// outcomeDue reports an entity to look up again: one with no outcome, one
// whose outcome was for another basis than its current one, or a failed one
// whose wait has passed.
func outcomeDue(status, candidate sql.NullString, retryAfter sql.NullInt64, basis string, now time.Time) bool {
	switch {
	case !status.Valid, candidate.String != basis:
		return true
	case status.String == musicStatusFailed:
		return !retryAfter.Valid || !now.Before(time.Unix(retryAfter.Int64, 0))
	}
	return false
}

// lookedUp is what one provider answered about one entity: the URL it gave,
// "" for none, or that it failed.
type lookedUp struct {
	url    string
	failed bool
}

// outcome is the provider outcome lookedUp makes, for an entity looked up
// by basis.
func (l lookedUp) outcome(basis, noneReason string) *resolvedMatch {
	match := &resolvedMatch{status: musicStatusMatched, candidate: sql.NullString{String: basis, Valid: true}}
	switch {
	case l.failed:
		match.status = musicStatusFailed
	case l.url == "":
		match.status, match.reason = musicStatusUnmatched, sql.NullString{String: noneReason, Valid: true}
	}
	return match
}

// readDue reads the entities in ids with get, skips those gone since they
// were listed, and keeps those needs reports due.
func readDue[T any](ctx context.Context, ids []int64, get func(context.Context, int64) (T, error), needs func(T) (bool, error)) ([]T, error) {
	var rows []T
	for _, id := range ids {
		row, err := get(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		due, err := needs(row)
		if err != nil {
			return nil, err
		}
		if due {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

// rowIDs lists the ids of rows.
func rowIDs[T any](rows []T, id func(T) int64) []int64 {
	ids := make([]int64, len(rows))
	for i, row := range rows {
		ids[i] = id(row)
	}
	return ids
}
