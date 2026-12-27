package scanner

import (
	"context"
	"database/sql"
	"fmt"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/logger"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
)

const BatchSize = 54

type ScanFile struct {
	Path string
	Ext  string
	Size int64
}

func NormalizedScanCacheKey(parts ...string) string {
	normalized := make([]string, 0, len(parts))
	for _, part := range parts {
		normalized = append(normalized, strings.ToLower(strings.TrimSpace(part)))
	}
	return strings.Join(normalized, "\x00")
}

// ScanCache memoizes ids and join rows within a scan: transaction-local
// entries over an optional read-only base. Discarding an Overlay after a
// rollback drops only its new entries without cloning maps.
type ScanCache[K comparable, V any] struct {
	local map[K]V
	base  map[K]V // nil on the scan-lifetime cache
}

func NewScanCache[K comparable, V any]() ScanCache[K, V] {
	return ScanCache[K, V]{local: make(map[K]V)}
}

// Overlay is only meaningful on the scan-lifetime cache; overlays never stack.
func (c ScanCache[K, V]) Overlay() ScanCache[K, V] {
	return ScanCache[K, V]{local: make(map[K]V), base: c.local}
}

func (c ScanCache[K, V]) Get(k K) (V, bool) {
	v, ok := c.local[k]
	if !ok {
		v, ok = c.base[k]
	}
	return v, ok
}

func (c ScanCache[K, V]) Set(k K, v V) {
	c.local[k] = v
}

func (c ScanCache[K, V]) MergeFrom(other ScanCache[K, V]) {
	maps.Copy(c.local, other.local)
}

type StartStatus int

const (
	// Zero value, so it cannot be dropped though only tests name it.
	StartStarted StartStatus = iota
	StartNotConfigured
	StartAlreadyRunning
	// StartQueued means a library scan was requested while a run of
	// watcher-detected changes was in progress; it starts when that run ends.
	StartQueued
)

type StartResult struct {
	Directory string
	Status    StartStatus
}

// Launcher admits one scan goroutine at a time. Library scans and watcher
// runs share it so they never overlap and scan state keeps a single owner.
type Launcher struct {
	Wait   *sync.WaitGroup
	Logger logger.LoggerInterface
	// Finished runs after every run, before a queued scan starts; scoped marks
	// a watcher run.
	Finished func(scoped bool)
	// Once this context ends no run starts, queued ones included, and Finished
	// is not called. It is read at each use, as the scanners read theirs.
	Context func() context.Context

	mu      sync.Mutex
	running bool
	changes bool
	queued  *launchRequest
}

type launchRequest struct {
	directory func() sql.NullString
	changes   *Changes
	begin     func(ScanScope)
	run       func(directory string, changes *Changes)
}

// Start: changes is nil for a library scan; a catch-up starts like one.
// begin runs first so a status poll right after the request sees the run. A
// library scan requested during a run of changes is queued, not refused, so a
// busy watcher cannot starve it; it reads the directory again at launch.
// Queued requests coalesce into one walk: a catch-up if one was queued (it
// hands deferred files back to the watcher), Manual if an admin asked. A run
// of changes is refused while any run is in progress; the watcher retries.
func (l *Launcher) Start(directory func() sql.NullString, changes *Changes, begin func(ScanScope), run func(directory string, changes *Changes)) StartResult {
	configured := directory()
	result := StartResult{Directory: configured.String}
	if !configured.Valid || configured.String == "" {
		result.Status = StartNotConfigured
		return result
	}
	request := &launchRequest{directory: directory, changes: changes, begin: begin, run: run}
	scoped := changes.Scoped()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopping() {
		// As refused: the watcher keeps its changes.
		result.Status = StartAlreadyRunning
		return result
	}
	if l.running {
		queueable := !scoped && l.changes
		if !queueable {
			result.Status = StartAlreadyRunning
			return result
		}
		l.queue(request)
		result.Status = StartQueued
		return result
	}
	l.running, l.changes = true, scoped
	// A begin that panicked started nothing; as refused, the watcher keeps
	// its changes and retries them.
	launched := l.launch(request, configured.String)
	if !launched {
		result.Status = StartAlreadyRunning
	}
	return result
}

func (l *Launcher) stopping() bool {
	return l.Context != nil && l.Context().Err() != nil
}

func (l *Launcher) queue(request *launchRequest) {
	queued := l.queued
	if queued == nil {
		l.queued = request
		return
	}
	manual := !queued.changes.Guarded() || !request.changes.Guarded()
	if request.changes != nil {
		l.queued = request
	}
	if l.queued.changes != nil && manual {
		merged := *l.queued.changes
		merged.Manual = true
		l.queued.changes = &merged
	}
}

// Runs with l.mu held. A begin that panics starts nothing, frees the launcher
// and returns false.
func (l *Launcher) launch(request *launchRequest, directory string) bool {
	began := false
	l.guard(func() {
		request.begin(request.changes.Scope())
		began = true
	})
	if !began {
		l.running, l.changes = false, false
		return false
	}
	scoped := request.changes.Scoped()
	l.Wait.Go(func() {
		defer l.finish()
		l.guard(func() { request.run(directory, request.changes) })
		if l.Finished != nil && !l.stopping() {
			l.guard(func() { l.Finished(scoped) })
		}
	})
	return true
}

// A run recovers its own panics and reports itself failed; guard catches the
// rest, so Finished still runs and the launcher is never left running.
func (l *Launcher) guard(work func()) {
	defer RecoverPanic(l.Logger, "library scan", nil)
	work()
}

// RecoverPanic, deferred at the top of a goroutine that runs scan work, keeps a
// scanner bug from stopping the server: it logs the panic with its stack and
// then runs onPanic. Locks and transactions released by defers further down
// have already been released.
func RecoverPanic(log logger.LoggerInterface, work string, onPanic func()) {
	value := recover()
	if value == nil {
		return
	}
	log.Error(work+" panicked", "panic", value, "stack", string(debug.Stack()))
	if onPanic != nil {
		onPanic()
	}
}

// finish reads the directory outside the lock: reading settings must never
// wait on a launcher a settings save may be calling. Nothing queues
// meanwhile, since Start refuses rather than queues with no run of changes.
func (l *Launcher) finish() {
	l.mu.Lock()
	next := l.queued
	l.queued = nil
	l.changes = false
	if next == nil || l.stopping() {
		l.running = false
		l.mu.Unlock()
		return
	}
	l.mu.Unlock()
	// A panic reads as no directory, which frees the launcher.
	var configured sql.NullString
	l.guard(func() { configured = next.directory() })
	l.mu.Lock()
	defer l.mu.Unlock()
	unset := !configured.Valid || configured.String == ""
	if unset {
		l.running = false
		return
	}
	l.launch(next, configured.String)
}

// Per-entry errors go to onError and the walk continues; an error reading the
// root itself aborts it.
func WalkMediaLibraryContext(
	ctx context.Context,
	root string,
	validExts map[string]bool,
	onError func(path string, err error),
	onFile func(ScanFile) error,
	directoryFilter ...func(string) bool,
) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		contextErr := ctx.Err()
		if contextErr != nil {
			return contextErr
		}
		if err != nil {
			if path == root {
				return err
			}
			onError(path, fmt.Errorf("error walking directory: %w", err))
			return nil
		}

		if entry.IsDir() {
			if path != root && len(directoryFilter) > 0 && directoryFilter[0] != nil && !directoryFilter[0](path) {
				return fs.SkipDir
			}
			return nil
		}
		return visitMediaFile(path, entry, validExts, onError, onFile)
	})
}

// A symlink is followed; anything but a regular file is skipped.
func visitMediaFile(path string, entry fs.DirEntry, validExts map[string]bool, onError func(path string, err error), onFile func(ScanFile) error) error {
	ext := helpers.FileExtension(path)
	if !validExts[ext] {
		return nil
	}

	var info fs.FileInfo
	var err error
	isSymlink := entry.Type()&fs.ModeSymlink != 0
	if isSymlink {
		info, err = os.Stat(path)
	} else {
		info, err = entry.Info()
	}
	if err != nil {
		onError(path, fmt.Errorf("failed to get file info for %s: %w", path, err))
		return nil
	}

	regular := info.Mode().IsRegular()
	if !regular {
		return nil
	}
	return onFile(ScanFile{Path: path, Ext: ext, Size: info.Size()})
}
