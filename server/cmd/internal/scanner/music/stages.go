package music

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"igloo/cmd/internal/providerhttp"
	"igloo/cmd/internal/scanner"
)

type lookupStage[T, R any] struct {
	name     LookupStage
	label    string
	settings LookupSettings
	items    []T
	id       func(T) int64
	// Runs once for all the items a stage leaves, so a pause waits for one query.
	// Nil when the items are albums: their ids are the albums to retry.
	albums func(ctx context.Context, items []T) ([]int64, error)
	// Returns only a provider's errors: each feeds the breaker and the outcome.
	look     func(ctx context.Context, item T) (R, error)
	save     func(ctx context.Context, item T, found R, lookupErr error) (status string, changed bool, err error)
	art      bool
	classify func(error) (fatal, transient bool)
}

// An item the provider keeps refusing is skipped and waits for the retry pass
// with the items an outage stopped the stage before. A settings save that
// changes the lookups asks for a pass of its own, so it stops the stage with
// nothing left over.
func runLookupStage[T, R any](ctx context.Context, s *Scanner, stage lookupStage[T, R]) error {
	if len(stage.items) == 0 {
		return nil
	}
	started := s.Now()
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
		if stage.albums == nil {
			left = append(left, rowIDs(items, stage.id)...)
			return
		}
		// The retry is queued even when a pause cancelled ctx.
		albums, err := stage.albums(context.WithoutCancel(ctx), items)
		if err != nil {
			s.Logger.Debug("failed to list the albums to retry lookups with", "stage", stage.label, "items", len(items), "error", err)
		}
		left = append(left, albums...)
	}
	defer func() {
		if len(left) > 0 {
			s.retryLookupsLater(left)
		}
		if stage.art && changed > 0 {
			s.LookupsChanged()
		}
		status := s.Status().Lookups
		summary := []any{
			"processed", status.Processed, "total", status.Total, "matched", status.Matched, "unmatched", status.Unmatched,
			"failed", status.Failed, "changed", changed, "duration", s.Now().Sub(started).Round(time.Millisecond),
		}
		if changed > 0 || status.Failed > 0 {
			s.Logger.Info("music "+stage.label+" pass finished", summary...)
		} else {
			s.Logger.Debug("music "+stage.label+" pass finished", summary...)
		}
	}()

	for i, item := range stage.items {
		if ctx.Err() != nil {
			leave(stage.items[i:]...)
			return ctx.Err()
		}
		if s.LookupSettings() != stage.settings {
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
		if s.LookupSettings() != stage.settings {
			left = nil
			return nil
		}
		breaker.Observe(lookupErr)
		if breaker.Stopped {
			s.Logger.Warn("music "+stage.label+" lookups stopped for this pass; the rest are retried later", "error", lookupErr, "retry_in", s.lookupRetryDelay)
			leave(stage.items[i:]...)
			return nil
		}
		if errors.Is(lookupErr, providerhttp.ErrUnavailable) {
			s.Logger.Debug("the service kept refusing the lookup; skipped", "stage", stage.label, "id", stage.id(item))
			leave(item)
			s.setLookups(func(status *LookupStatus) {
				status.Processed++
				status.Failed++
			})
			continue
		}
		if lookupErr != nil {
			s.Logger.Debug("lookup failed", "stage", stage.label, "id", stage.id(item), "error", lookupErr)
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
		isRequestDue := stage.art && (sinceRequest >= artworkRequestEvery || (sinceRequest > 0 && s.Now().Sub(lastRequest) >= artworkRequestInterval))
		if isRequestDue {
			s.LookupsChanged()
			sinceRequest, lastRequest = 0, s.Now()
		}
	}
	return nil
}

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

func outcomeDue(status, candidate sql.NullString, retryAfter sql.NullInt64, basis string, now time.Time) bool {
	return candidate.String != basis || retryDue(status, retryAfter, now)
}

type lookedUp struct {
	url    string
	failed bool
}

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

func rowIDs[T any](rows []T, id func(T) int64) []int64 {
	ids := make([]int64, len(rows))
	for i, row := range rows {
		ids[i] = id(row)
	}
	return ids
}
