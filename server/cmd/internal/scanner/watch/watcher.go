// Package watch applies filesystem changes under the library roots through
// the scanners while the library watcher setting is on.
//
// The watcher only supplies hints. What is new, changed, missing or safe to
// delete is still decided by the scanner's own checks, so a missed or
// repeated event costs a stat at worst. Linux libraries on local disks use
// inotify; network shares, FUSE mounts and every library on macOS are
// polled. While the setting is off nothing runs: no goroutine, no inotify
// instance, no timer.
package watch

import (
	"context"
	"database/sql"
	"sync"
	"time"

	"igloo/cmd/internal/logger"
	"igloo/cmd/internal/scanner"
)

type Library struct {
	Name           string
	Directory      func() sql.NullString
	Extensions     map[string]bool
	AllowDirectory func(root, path string) bool
	StartChanges   func(scanner.Changes) scanner.StartResult
}

type Dependencies struct {
	// Context is the scan context: shutdown and a failed startup stop the
	// watcher with the scans.
	Context   context.Context
	Wait      *sync.WaitGroup
	Logger    logger.LoggerInterface
	Libraries []Library
	Now       func() time.Time
}

type Watcher struct {
	deps    Dependencies
	timing  timing
	polling pollTiming
	// resolve is the one filesystem call that can hang on a share; tests
	// substitute scripted ones.
	open        func(*sync.WaitGroup) (notifier, error)
	resolve     func(root string) (string, error)
	mountPoints func() ([]string, error)

	mu      sync.Mutex
	session *session
}

func New(deps Dependencies) *Watcher {
	if deps.Context == nil {
		deps.Context = context.Background()
	}
	if deps.Wait == nil {
		deps.Wait = &sync.WaitGroup{}
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &Watcher{deps: deps, timing: defaultTiming, polling: defaultPollTiming, open: newNotifier, resolve: resolveRoot, mountPoints: scanner.MountPoints}
}

// Sync turning on arms every library and walks each once to catch up; turning
// off returns only after watches are released. While on it re-arms libraries
// that changed or stayed offline. After the scan context ends it only stops.
func (w *Watcher) Sync(enabled bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !enabled || w.deps.Context.Err() != nil {
		if w.session != nil {
			w.session.stop()
			w.session = nil
		}
		return
	}
	if w.active() {
		w.session.reload()
		return
	}
	w.session = startSession(w.deps, w.timing, w.polling, w.open, w.resolve, w.mountPoints)
}

func (w *Watcher) active() bool {
	return w.session != nil && w.session.ctx.Err() == nil
}
