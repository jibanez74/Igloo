package watch

import (
	"slices"
	"time"

	"igloo/cmd/internal/scanner"
)

type changeKind uint8

const (
	changeWritten changeKind = iota
	changeSettled
	changeRemoved
	// changeAttributes says nothing about the writer, so a file still being
	// written stays so.
	changeAttributes
)

type timing struct {
	// settle: event-quiet time before dispatch, so an album extraction or
	// season copy becomes one run.
	settle time.Duration
	// maxBatch caps that wait so a long copy cannot starve finished files.
	maxBatch time.Duration
	// writeIdle releases a file marked as being written once untouched this long
	// (its writer stalled or died).
	writeIdle time.Duration
	quiet     time.Duration
	retry     time.Duration
	probe     time.Duration
}

var defaultTiming = timing{
	settle:    2 * time.Second,
	maxBatch:  30 * time.Second,
	writeIdle: scanner.FileQuietPeriod,
	quiet:     scanner.ChangeQuietPeriod,
	retry:     5 * time.Second,
	probe:     10 * time.Second,
}

type pendingPath struct {
	firstSeen time.Time
	lastEvent time.Time
	writing   bool
	removal   bool
	verified  bool
	notBefore time.Time
}

type inspectFunc func(rel string) (changedAt time.Time, exists bool)

type pending struct {
	timing    timing
	paths     map[string]*pendingPath
	dirty     bool
	window    time.Time
	last      time.Time
	wakeAt    time.Time
	heldSince time.Time
}

func newPending(t timing) *pending {
	return &pending{timing: t, paths: make(map[string]*pendingPath)}
}

func (p *pending) empty() bool {
	return len(p.paths) == 0
}

func (p *pending) note(rel string, kind changeKind, now time.Time, verified bool) {
	entry, ok := p.paths[rel]
	if !ok {
		entry = &pendingPath{firstSeen: now}
		p.paths[rel] = entry
	}
	entry.lastEvent = now
	entry.notBefore = time.Time{}
	entry.writing = kind == changeWritten || (kind == changeAttributes && entry.writing)
	entry.removal = kind == changeRemoved
	entry.verified = kind == changeSettled && verified
	if !p.dirty {
		p.dirty, p.window = true, now
	}
	p.last = now
}

func (p *pending) hold(rel string, entry pendingPath, at time.Time) {
	current, ok := p.paths[rel]
	if ok {
		if current.notBefore.Before(at) && !current.lastEvent.After(entry.lastEvent) {
			current.notBefore = at
		}
	} else {
		entry.notBefore = at
		p.paths[rel] = &entry
	}
	p.wake(at)
}

func (p *pending) deferred(rel string, eligibleAt, now time.Time) {
	if eligibleAt.IsZero() {
		eligibleAt = now.Add(p.timing.quiet)
	}
	p.hold(rel, pendingPath{firstSeen: now, lastEvent: now}, eligibleAt)
}

func (p *pending) wake(at time.Time) {
	if p.wakeAt.IsZero() || at.Before(p.wakeAt) {
		p.wakeAt = at
	}
}

func (p *pending) batchAt() time.Time {
	quiet := p.last.Add(p.timing.settle)
	capped := p.window.Add(p.timing.maxBatch)
	return minTime(quiet, capped)
}

func (p *pending) due() time.Time {
	if p.empty() {
		return time.Time{}
	}
	if p.dirty {
		return p.batchAt()
	}
	return p.wakeAt
}

type batchItem struct {
	rel   string
	entry pendingPath
}

// take: a removal waits while another path in the library is settling, within
// maxBatch, so both names of a rename land in one run; ready paths likewise
// wait for those removals and for files nearly quiet (an album's tracks), so
// they dispatch together. maxBatch bounds the hold against a steady trickle.
func (p *pending) take(now time.Time, inspect inspectFunc) []batchItem {
	if p.empty() {
		return nil
	}
	if p.dirty && now.Before(p.batchAt()) {
		return nil
	}
	p.dirty, p.wakeAt = false, time.Time{}
	var ready []batchItem
	var removals []string
	settling := false
	holdUntil := time.Time{}
	for rel, entry := range p.paths {
		if entry.removal {
			removals = append(removals, rel)
			continue
		}
		at, exists := p.readyAt(rel, entry, now, inspect)
		if !exists {
			entry.removal = true
			removals = append(removals, rel)
			continue
		}
		if at.After(now) {
			settling = true
			p.wake(at)
			if !entry.writing && at.After(holdUntil) {
				holdUntil = at
			}
			continue
		}
		ready = append(ready, batchItem{rel: rel, entry: *entry})
	}
	for _, rel := range removals {
		entry := p.paths[rel]
		released := entry.firstSeen.Add(p.timing.maxBatch)
		held := settling && now.Before(released)
		if entry.notBefore.After(now) {
			released, held = entry.notBefore, true
		}
		if held {
			p.wake(released)
			if released.After(holdUntil) {
				holdUntil = released
			}
			continue
		}
		ready = append(ready, batchItem{rel: rel, entry: *entry})
	}
	if len(ready) > 0 && !holdUntil.IsZero() {
		if p.heldSince.IsZero() {
			p.heldSince = now
		}
		released := p.heldSince.Add(p.timing.maxBatch)
		if now.Before(released) {
			p.wakeAt = minTime(holdUntil, released)
			return nil
		}
	}
	p.heldSince = time.Time{}
	for _, item := range ready {
		delete(p.paths, item.rel)
	}
	slices.SortFunc(ready, func(a, b batchItem) int {
		if a.rel < b.rel {
			return -1
		}
		if a.rel > b.rel {
			return 1
		}
		return 0
	})
	return ready
}

func (p *pending) readyAt(rel string, entry *pendingPath, now time.Time, inspect inspectFunc) (time.Time, bool) {
	if entry.notBefore.After(now) {
		return entry.notBefore, true
	}
	stillWriting := entry.writing && now.Before(entry.lastEvent.Add(p.timing.writeIdle))
	if stillWriting {
		return entry.lastEvent.Add(p.timing.writeIdle), true
	}
	if entry.verified {
		return now, true
	}
	changedAt, exists := inspect(rel)
	if !exists {
		return time.Time{}, false
	}
	return changedAt.Add(p.timing.quiet), true
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
