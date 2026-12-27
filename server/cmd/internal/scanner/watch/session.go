package watch

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/logger"
	"igloo/cmd/internal/scanner"
)

var errNetworkMount = errors.New("network or FUSE mount inside the library")

var errSetUpPanicked = errors.New("watching the library panicked")

type backendMode uint8

const (
	modeIdle backendMode = iota
	modeArming
	modeInotify
	modePoll
)

func (m backendMode) String() string {
	switch m {
	case modeArming:
		return "arming"
	case modeInotify:
		return "inotify"
	case modePoll:
		return "poll"
	default:
		return "idle"
	}
}

type library struct {
	Library
	// root is as the scanner walks it; resolved has symlinks resolved and is
	// what watches, events and pending paths use.
	root       string
	resolved   string
	linked     bool
	mode       backendMode
	layout     layout
	pending    *pending
	offline    bool
	checkAt    time.Time
	catchUp    bool
	retryAt    time.Time
	generation int
	poller     *poller
	stopPoll   context.CancelFunc
	probing    atomic.Bool
	following  atomic.Bool // a symlinked file's target is being checked
	armAgain   bool
}

type targetProbe struct {
	info os.FileInfo
	err  error
}

type rootProbe struct {
	resolved string
	fsName   string
	err      error
}

func probeRoot(resolve func(string) (string, error), root string) rootProbe {
	resolved, err := resolve(root)
	if err != nil {
		return rootProbe{err: err}
	}
	fsName, err := networkFilesystem(resolved)
	return rootProbe{resolved: resolved, fsName: fsName, err: err}
}

func resolveRoot(root string) (string, error) {
	// The mount table holds absolute points, so make a relative root absolute.
	absolute, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(absolute)
}

// bounded runs check off the session goroutine and waits at most timeout: a
// stat on a hard-mounted share whose server is down never returns. busy keeps
// one check per library; while it hangs, later calls give up at once. Not in
// the shutdown wait group. A check that panics frees the library and answers
// at once that it got no answer.
func bounded[T any](ctx context.Context, log logger.LoggerInterface, busy *atomic.Bool, timeout time.Duration, check func() T) (T, bool) {
	var zero T
	if !busy.CompareAndSwap(false, true) {
		return zero, false
	}
	done := make(chan T, 1)
	go func() {
		defer scanner.RecoverPanic(log, "library watcher check", func() {
			busy.Store(false)
			close(done)
		})
		result := check()
		// Free the library before answering: a caller acting on the answer may
		// run the next bounded check at once.
		busy.Store(false)
		done <- result
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case result, answered := <-done:
		return result, answered
	case <-timer.C:
	case <-ctx.Done():
	}
	return zero, false
}

type watchedDir struct {
	path      string
	libraries map[*library]bool
}

type deferral struct {
	library    *library
	rel        string
	eligibleAt time.Time
}

// session is one enabled period of the watcher; a single goroutine owns all
// its state.
type session struct {
	deps        Dependencies
	timing      timing
	polling     pollTiming
	open        func(*sync.WaitGroup) (notifier, error)
	resolve     func(root string) (string, error)
	mountPoints func() ([]string, error)
	ctx         context.Context
	cancel      context.CancelFunc
	done        chan struct{}
	reloads     chan struct{}
	notifier    notifier
	raw         <-chan rawEvent

	libraries []*library
	watches   map[int32]*watchedDir
	dirs      map[string]int32
	polls     chan pollReport

	// setups: while any is in flight, unused watches are kept in orphans and
	// events for unknown watches are held in early.
	setups         chan setupResult
	setupsInFlight int
	orphans        map[int32]bool
	early          []rawEvent
	earlyLost      bool

	deferredMu     sync.Mutex
	deferrals      []deferral
	deferredSignal chan struct{}
}

func startSession(deps Dependencies, t timing, polling pollTiming, open func(*sync.WaitGroup) (notifier, error), resolve func(string) (string, error), mountPoints func() ([]string, error)) *session {
	ctx, cancel := context.WithCancel(deps.Context)
	s := &session{
		deps: deps, timing: t, polling: polling, open: open, resolve: resolve, mountPoints: mountPoints, ctx: ctx, cancel: cancel,
		done: make(chan struct{}), reloads: make(chan struct{}, 1),
		watches: make(map[int32]*watchedDir), dirs: make(map[string]int32),
		polls: make(chan pollReport), deferredSignal: make(chan struct{}, 1),
		setups: make(chan setupResult), orphans: make(map[int32]bool),
	}
	for _, configured := range deps.Libraries {
		s.libraries = append(s.libraries, &library{Library: configured})
	}
	deps.Wait.Go(func() {
		defer close(s.done)
		// A panic ends the session as Sync(false) would; the next Sync(true), at
		// the next settings save or restart, opens a new one.
		defer scanner.RecoverPanic(deps.Logger, "library watcher", s.cancel)
		s.run()
	})
	return s
}

func (s *session) stop() {
	s.cancel()
	<-s.done
}

func (s *session) reload() {
	select {
	case s.reloads <- struct{}{}:
	default:
	}
}

func (s *session) now() time.Time {
	return s.deps.Now()
}

func (s *session) run() {
	defer s.release()
	n, err := s.open(s.deps.Wait)
	switch {
	case err == nil:
		s.notifier, s.raw = n, n.events()
	case !errors.Is(err, errNotifierUnsupported):
		s.deps.Logger.Warn("library watcher cannot use inotify; polling every library", "error", err)
	}
	for _, lib := range s.libraries {
		s.arm(lib)
	}
	s.deps.Logger.Info("library watcher enabled")
	s.dispatch(s.now())
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		s.resetTimer(timer)
		select {
		case <-s.ctx.Done():
			return
		case event, ok := <-s.raw:
			if !ok {
				s.notifierFailed()
				break
			}
			s.handle(event)
		case report := <-s.polls:
			s.handlePoll(report)
		case result := <-s.setups:
			s.handleSetup(result)
		case <-s.deferredSignal:
			s.drainDeferrals()
		case <-s.reloads:
			s.rearmChanged()
		case <-timer.C:
		}
		s.dispatch(s.now())
	}
}

func (s *session) release() {
	for _, lib := range s.libraries {
		if lib.stopPoll != nil {
			lib.stopPoll()
		}
	}
	if s.notifier != nil {
		err := s.notifier.close()
		if err != nil {
			s.deps.Logger.Warn("close inotify", "error", err)
		}
	}
	s.deps.Logger.Info("library watcher disabled")
}

func (s *session) resetTimer(timer *time.Timer) {
	next := time.Time{}
	for _, lib := range s.libraries {
		for _, at := range s.wakeTimes(lib) {
			if !at.IsZero() && (next.IsZero() || at.Before(next)) {
				next = at
			}
		}
	}
	if next.IsZero() {
		timer.Reset(time.Hour)
		return
	}
	timer.Reset(max(next.Sub(s.now()), 0))
}

func (s *session) wakeTimes(lib *library) []time.Time {
	if lib.mode == modeIdle || lib.mode == modeArming {
		return nil
	}
	var times []time.Time
	if lib.mode == modeInotify {
		times = append(times, lib.checkAt)
	}
	if lib.offline {
		return times
	}
	if lib.catchUp {
		return append(times, lib.retryAt)
	}
	return append(times, lib.pending.due())
}

func configuredRoot(lib *library) string {
	directory := lib.Directory()
	if !directory.Valid {
		return ""
	}
	return directory.String
}

func (s *session) arm(lib *library) {
	lib.root = configuredRoot(lib)
	lib.pending = newPending(s.timing)
	lib.catchUp, lib.retryAt, lib.offline, lib.armAgain = false, time.Time{}, false, false
	lib.layout = layout{root: lib.root}
	lib.mode = modeIdle
	if lib.root == "" {
		return
	}
	lib.mode = modeInotify
	root := lib.root
	probe, answered := bounded(s.ctx, s.deps.Logger, &lib.probing, s.timing.probe, func() rootProbe { return probeRoot(s.resolve, root) })
	if !answered {
		s.notAnswered(lib)
		return
	}
	if probe.err != nil {
		s.goOffline(lib, "the library directory is unavailable", probe.err)
		return
	}
	lib.resolved = probe.resolved
	lib.layout.root = probe.resolved
	absolute, err := filepath.Abs(lib.root)
	lib.linked = err != nil || absolute != probe.resolved
	poll := s.notifier == nil || probe.fsName != ""
	if poll {
		s.startPoll(lib)
		s.deps.Logger.Info("library watcher armed", "library", lib.Name, "backend", lib.mode.String(), "filesystem", probe.fsName)
		return
	}
	s.startSetup(lib)
}

func (s *session) disarm(lib *library) {
	switch lib.mode {
	case modeInotify:
		if lib.resolved != "" {
			s.unwatchTree(lib, lib.resolved)
		}
	case modePoll:
		lib.stopPoll()
		lib.stopPoll, lib.poller = nil, nil
	}
	lib.mode, lib.offline, lib.catchUp, lib.armAgain = modeIdle, false, false, false
	lib.pending = newPending(s.timing)
}

func (s *session) rearmChanged() {
	for _, lib := range s.libraries {
		changed := configuredRoot(lib) != lib.root
		// Saving settings again re-arms an offline library, so a layout that
		// changed for good can be accepted.
		if changed || lib.offline {
			s.disarm(lib)
			s.arm(lib)
		}
	}
}

func (s *session) watchTree(lib *library, directory string) ([]string, error) {
	var files []string
	var watches []setupWatch
	err := collectWatches(s.ctx, s.notifier, s.deps.Logger, lib.Name, lib.resolved, directory, lib.AllowDirectory, lib.Extensions, &files, lib.layout.mounts, &watches)
	s.register(lib, watches)
	return files, err
}

func (s *session) unwatchTree(lib *library, directory string) {
	for path, wd := range s.dirs {
		if !scanner.PathWithin(directory, path) {
			continue
		}
		watched := s.watches[wd]
		if watched == nil {
			delete(s.dirs, path)
			continue
		}
		s.releaseWatch(lib, wd, watched)
		if s.watches[wd] == nil {
			delete(s.dirs, path)
		}
	}
}

func (s *session) releaseWatch(lib *library, wd int32, watched *watchedDir) {
	delete(watched.libraries, lib)
	if len(watched.libraries) > 0 {
		return
	}
	delete(s.watches, wd)
	if s.setupsInFlight > 0 {
		s.orphans[wd] = true
	} else {
		_ = s.notifier.remove(wd)
	}
	if s.dirs[watched.path] == wd {
		delete(s.dirs, watched.path)
	}
}

func (s *session) watchedBy(lib *library, directory string) bool {
	wd, ok := s.dirs[directory]
	watched := s.watches[wd]
	return ok && watched != nil && watched.libraries[lib]
}

func (s *session) countWatches(lib *library) int {
	count := 0
	for _, watched := range s.watches {
		if watched.libraries[lib] {
			count++
		}
	}
	return count
}

func (s *session) forget(wd int32) {
	delete(s.orphans, wd)
	watched, ok := s.watches[wd]
	if !ok {
		return
	}
	delete(s.watches, wd)
	if s.dirs[watched.path] == wd {
		delete(s.dirs, watched.path)
	}
}

func (s *session) goOffline(lib *library, reason string, err error) {
	if lib.offline {
		return
	}
	if lib.mode == modeInotify && lib.resolved != "" {
		s.unwatchTree(lib, lib.resolved)
	}
	lib.offline, lib.catchUp = true, false
	lib.checkAt = s.now().Add(s.polling.recheck)
	lib.pending = newPending(s.timing)
	args := []any{"library", lib.Name, "reason", reason}
	if err != nil {
		args = append(args, "error", err)
	}
	s.deps.Logger.Warn("library watcher paused the library; nothing is removed until it is back", args...)
}

func (s *session) notAnswered(lib *library) {
	if s.ctx.Err() != nil {
		return
	}
	s.goOffline(lib, "the library directory did not answer", nil)
}

func (s *session) checkLayout(lib *library) {
	lib.checkAt = s.now().Add(s.polling.recheck)
	// A hung check outlives this call, so it reads its own copy.
	recorded := lib.layout
	recorded.mounts = maps.Clone(recorded.mounts)
	root, resolved := lib.root, lib.resolved
	type layoutState struct{ present, changed bool }
	state, answered := bounded(s.ctx, s.deps.Logger, &lib.probing, s.timing.probe, func() layoutState {
		current, err := s.resolve(root)
		if err != nil {
			return layoutState{}
		}
		if current != resolved {
			return layoutState{present: true, changed: true}
		}
		present, changed := recorded.check()
		return layoutState{present, changed}
	})
	if !answered {
		s.notAnswered(lib)
		return
	}
	present, changed := state.present, state.changed
	if !present {
		if !lib.offline {
			s.goOffline(lib, "the library directory or a mount inside it is missing", nil)
		}
		return
	}
	if !lib.offline && !changed {
		changed = lib.layout.mountAppeared(func(directory string) bool { return s.watchedBy(lib, directory) })
	}
	if !lib.offline && !changed {
		return
	}
	s.deps.Logger.Info("library watcher re-arming the library", "library", lib.Name, "after_outage", lib.offline)
	s.disarm(lib)
	s.arm(lib)
}

func (s *session) startPoll(lib *library) {
	lib.mode = modePoll
	lib.generation++
	ctx, cancel := context.WithCancel(s.ctx)
	lib.stopPoll = cancel
	p := &poller{
		ctx: ctx, library: lib, generation: lib.generation, root: lib.resolved, configuredRoot: lib.root, resolve: s.resolve, mountPoints: s.mountPoints, allow: lib.AllowDirectory,
		extensions: lib.Extensions, timing: s.polling, now: s.deps.Now, layout: layout{root: lib.resolved},
		resettleSignal: make(chan struct{}, 1),
	}
	lib.poller = p
	// Not in the shutdown wait group: a stat on a dead hard-mounted share can
	// block forever and shutdown must not wait on it. A panic pauses the
	// library: a polled library schedules no recheck of its own, so the next
	// settings save arms it again.
	log, polls, name, generation := s.deps.Logger, s.polls, lib.Name, lib.generation
	go func() {
		defer scanner.RecoverPanic(log, "library watcher poll of "+name, func() {
			select {
			case polls <- pollReport{library: lib, generation: generation, offline: true}:
			case <-ctx.Done():
			}
		})
		p.run(polls)
	}()
}

func (s *session) handlePoll(report pollReport) {
	lib := report.library
	stale := lib.mode != modePoll || report.generation != lib.generation
	if stale {
		return
	}
	if report.retargeted {
		s.disarm(lib)
		s.arm(lib)
		return
	}
	now := s.now()
	switch {
	case report.offline:
		s.goOffline(lib, "the share is unavailable", nil)
	case report.online:
		lib.offline, lib.catchUp = false, true
	}
	for _, change := range report.changes {
		lib.pending.note(change.rel, change.kind, now, change.kind == changeSettled)
	}
}

func (s *session) handle(event rawEvent) {
	if event.op&opOverflow != 0 {
		s.overflow()
		return
	}
	watched, ok := s.watches[event.wd]
	if !ok {
		s.holdEarly(event)
		return
	}
	libraries := make([]*library, 0, len(watched.libraries))
	for lib := range watched.libraries {
		libraries = append(libraries, lib)
	}
	lost := event.op&opUnmount != 0
	if lost {
		for _, lib := range libraries {
			s.goOffline(lib, "a filesystem inside the library was unmounted", nil)
		}
		return
	}
	self := event.op&(opDeleteSelf|opMoveSelf|opIgnored) != 0
	if self {
		for _, lib := range libraries {
			if watched.path == lib.resolved {
				s.goOffline(lib, "the library directory was removed or moved", nil)
			}
		}
		if event.op&opIgnored != 0 {
			s.forget(event.wd)
		}
		return
	}
	path := filepath.Join(watched.path, event.name)
	for _, lib := range libraries {
		s.apply(lib, event, path)
	}
}

func (s *session) apply(lib *library, event rawEvent, path string) {
	if lib.offline || lib.mode != modeInotify {
		return
	}
	rel, ok := relative(lib.resolved, path)
	if !ok {
		return
	}
	now := s.now()
	if event.isDir {
		allowed := lib.AllowDirectory == nil || lib.AllowDirectory(lib.resolved, path)
		if !allowed {
			return
		}
		switch {
		case event.op&(opCreate|opMovedTo) != 0:
			files, err := s.watchTree(lib, path)
			if s.ctx.Err() != nil {
				return
			}
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				s.fallBackToPolling(lib, err)
				return
			}
			for _, file := range files {
				fileRel, ok := relative(lib.resolved, file)
				if ok {
					lib.pending.note(fileRel, changeSettled, now, false)
				}
			}
		case event.op&(opDelete|opMovedFrom) != 0:
			s.unwatchTree(lib, path)
			lib.pending.note(rel, changeRemoved, now, false)
		}
		return
	}
	if !lib.Extensions[helpers.FileExtension(path)] {
		return
	}
	switch {
	case event.op&(opDelete|opMovedFrom) != 0:
		lib.pending.note(rel, changeRemoved, now, false)
	case event.op&opWrite != 0:
		lib.pending.note(rel, changeWritten, now, false)
	case event.op&(opCreate|opCloseWrite|opMovedTo) != 0:
		lib.pending.note(rel, changeSettled, now, false)
	case event.op&opAttrib != 0:
		lib.pending.note(rel, changeAttributes, now, false)
	}
}

func (s *session) fallBackToPolling(lib *library, err error) {
	s.deps.Logger.Warn("library watcher switched the library to polling", "library", lib.Name, "error", err)
	s.unwatchTree(lib, lib.resolved)
	lib.pending = newPending(s.timing)
	lib.catchUp = false
	s.startPoll(lib)
}

// overflow arms every inotify library again and drops pending changes: one
// may be half of a change (a rename's old name) that a run would apply as a
// deletion.
func (s *session) overflow() {
	s.deps.Logger.Warn("library watcher lost events; catching up with a library scan")
	for _, lib := range s.libraries {
		switch {
		case lib.mode == modeArming:
			lib.armAgain = true
		case lib.mode == modeInotify && !lib.offline:
			s.disarm(lib)
			s.arm(lib)
		}
	}
}

func (s *session) notifierFailed() {
	s.deps.Logger.Warn("library watcher stopped receiving inotify events; polling every library", "error", s.notifier.err())
	_ = s.notifier.close()
	s.notifier, s.raw = nil, nil
	s.watches, s.dirs = make(map[int32]*watchedDir), make(map[string]int32)
	clear(s.orphans)
	s.early, s.earlyLost = nil, false
	for _, lib := range s.libraries {
		if lib.mode == modeInotify || lib.mode == modeArming {
			lib.mode = modeIdle
			s.arm(lib)
		}
	}
}

func (s *session) onDeferred(lib *library) func(string, time.Time) {
	return func(rel string, eligibleAt time.Time) {
		s.deferredMu.Lock()
		s.deferrals = append(s.deferrals, deferral{library: lib, rel: rel, eligibleAt: eligibleAt})
		s.deferredMu.Unlock()
		select {
		case s.deferredSignal <- struct{}{}:
		default:
		}
	}
}

func (s *session) drainDeferrals() {
	s.deferredMu.Lock()
	deferrals := s.deferrals
	s.deferrals = nil
	s.deferredMu.Unlock()
	now := s.now()
	for _, d := range deferrals {
		lib := d.library
		switch {
		case lib.mode == modeIdle || lib.mode == modeArming || lib.offline:
		case lib.mode == modePoll:
			// A poll cannot see a writer close a file, so the poller must watch
			// it hold still again.
			lib.poller.resettle(d.rel)
		default:
			lib.pending.deferred(d.rel, d.eligibleAt, now)
		}
	}
}

func (s *session) inspector(lib *library) inspectFunc {
	if lib.mode == modePoll {
		// Pending files of a polled library were settled by the poller; a stat
		// here could block on a hung share.
		return func(string) (time.Time, bool) { return time.Time{}, true }
	}
	return func(rel string) (time.Time, bool) {
		if s.ctx.Err() != nil {
			return time.Time{}, true // dispatch drops the batch
		}
		path := filepath.Join(lib.resolved, rel)
		info, err := os.Lstat(path)
		isLink := err == nil && info.Mode()&fs.ModeSymlink != 0
		if isLink {
			// The target can be on a share that does not answer, and this runs on
			// the session goroutine. Without an answer the link's own times
			// count; the scanner defers a target that is still changing.
			target, answered := bounded(s.ctx, s.deps.Logger, &lib.following, s.timing.probe, func() targetProbe {
				info, err := os.Stat(path)
				return targetProbe{info: info, err: err}
			})
			if answered {
				info, err = target.info, target.err
			}
		}
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return time.Time{}, false
		}
		if err != nil {
			return time.Time{}, true
		}
		return scanner.FingerprintOf(info).ChangedAt(), true
	}
}

func (s *session) dispatch(now time.Time) {
	for _, lib := range s.libraries {
		if lib.mode == modeIdle || lib.mode == modeArming {
			continue
		}
		checkDue := lib.mode == modeInotify && !now.Before(lib.checkAt)
		if checkDue {
			s.checkLayout(lib)
		}
		if s.ctx.Err() != nil {
			return
		}
		if lib.offline || lib.mode == modeIdle {
			continue
		}
		catchUpDue := lib.catchUp && !now.Before(lib.retryAt)
		if catchUpDue {
			s.startCatchUp(lib, now)
		}
		// Changes wait for an owed catch-up: its walk applies them too and sees
		// both halves of a partly lost change.
		if lib.catchUp {
			continue
		}
		due := lib.pending.due()
		if due.IsZero() || now.Before(due) {
			continue
		}
		retargeted := lib.mode == modeInotify && s.retargeted(lib)
		if retargeted {
			continue
		}
		items := lib.pending.take(now, s.inspector(lib))
		if s.ctx.Err() != nil {
			return
		}
		if len(items) == 0 {
			continue
		}
		s.startChanges(lib, items, now)
	}
}

// retargeted resolves a symlinked root again before changes dispatch: the
// layout check that notices a retarget runs only every 30 s, and the scanner
// would apply them under the new target. A changed target re-arms (dropping
// them); an unresolvable root pauses.
func (s *session) retargeted(lib *library) bool {
	if !lib.linked {
		return false
	}
	root, resolved := lib.root, lib.resolved
	probe, answered := bounded(s.ctx, s.deps.Logger, &lib.probing, s.timing.probe, func() rootProbe {
		current, err := s.resolve(root)
		return rootProbe{resolved: current, err: err}
	})
	if !answered {
		s.notAnswered(lib)
		return true
	}
	if probe.err != nil {
		s.goOffline(lib, "the library directory is unavailable", probe.err)
		return true
	}
	if probe.resolved == resolved {
		return false
	}
	s.deps.Logger.Info("library watcher re-arming the library", "library", lib.Name, "reason", "the root's symlink target changed")
	s.disarm(lib)
	s.arm(lib)
	return true
}

func (s *session) startCatchUp(lib *library, now time.Time) {
	result := lib.StartChanges(scanner.Changes{CatchUp: true, OnDeferred: s.onDeferred(lib)})
	switch result.Status {
	case scanner.StartAlreadyRunning:
		lib.retryAt = now.Add(s.timing.retry)
	case scanner.StartNotConfigured:
		lib.catchUp = false
	default:
		lib.catchUp = false
		s.deps.Logger.Info("library watcher walking the whole library", "library", lib.Name)
	}
}

func (s *session) startChanges(lib *library, items []batchItem, now time.Time) {
	paths := make([]string, 0, len(items))
	for _, item := range items {
		paths = append(paths, item.rel)
	}
	result := lib.StartChanges(scanner.Changes{Paths: paths, OnDeferred: s.onDeferred(lib)})
	switch result.Status {
	case scanner.StartAlreadyRunning:
		for _, item := range items {
			lib.pending.hold(item.rel, item.entry, now.Add(s.timing.retry))
		}
	case scanner.StartNotConfigured:
	default:
		s.deps.Logger.Info("library watcher applying changes", "library", lib.Name, "paths", len(paths), "backend", lib.mode.String())
	}
}
