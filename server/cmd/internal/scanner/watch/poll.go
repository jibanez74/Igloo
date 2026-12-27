package watch

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/scanner"
)

const (
	// pollInterval: each poll stats directories and inspects files only when
	// their directory changed or they are settling, so a NAS can spin down.
	pollInterval       = 3 * time.Minute
	pollSettleInterval = 30 * time.Second
	recheckInterval    = 30 * time.Second
	// pollHoldCap bounds how long held removals wait on settling files, so a
	// file that never settles cannot block deletions for good.
	pollHoldCap = 10 * time.Minute
)

type polledDir struct {
	id      identity
	mtime   int64
	entries map[string]bool // name -> is a directory
	unread  bool
}

type polledChange struct {
	rel  string
	kind changeKind
}

type pollReport struct {
	library    *library
	generation int
	changes    []polledChange
	offline    bool
	online     bool
	retargeted bool
}

// poller covers filesystems inotify cannot see into (network shares, FUSE,
// all of macOS) by snapshotting each directory's mtime and entry names. It
// owns every filesystem access for its library, so a hung share stalls only
// this goroutine. New files are reported once unchanged for the full
// FileQuietPeriod, since a poll cannot see a writer close them. Rewriting a
// file in place changes no directory, so only a library scan picks it up.
type poller struct {
	ctx            context.Context
	library        *library
	generation     int
	root           string
	configuredRoot string
	resolve        func(root string) (string, error)
	mountPoints    func() ([]string, error)
	allow          func(root, path string) bool
	extensions     map[string]bool
	timing         pollTiming
	now            func() time.Time

	layout    layout
	dirs      map[string]*polledDir
	settling  map[string]scanner.FileFingerprint
	held      map[string]changeKind // absolute paths ready for the next report
	heldSince time.Time
	offline   bool

	// resettling holds files the scanner deferred, handed back by the session,
	// which never waits on the poller (it may be stuck on a hung share).
	resettleMu     sync.Mutex
	resettling     []string
	resettleSignal chan struct{}
}

// resettle hands back a file the scanner saw still changing; it never blocks.
func (p *poller) resettle(rel string) {
	p.resettleMu.Lock()
	p.resettling = append(p.resettling, filepath.Join(p.root, rel))
	p.resettleMu.Unlock()
	select {
	case p.resettleSignal <- struct{}{}:
	default:
	}
}

func (p *poller) drainResettling() {
	p.resettleMu.Lock()
	paths := p.resettling
	p.resettling = nil
	p.resettleMu.Unlock()
	if p.offline {
		return
	}
	for _, path := range paths {
		p.observe(path)
	}
}

type pollTiming struct {
	interval time.Duration
	settle   time.Duration
	recheck  time.Duration
	quiet    time.Duration
	holdCap  time.Duration
}

var defaultPollTiming = pollTiming{interval: pollInterval, settle: pollSettleInterval, recheck: recheckInterval, quiet: scanner.FileQuietPeriod, holdCap: pollHoldCap}

func (p *poller) run(out chan<- pollReport) {
	p.offline = true
	delay := time.Duration(0)
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-p.resettleSignal:
			p.drainResettling()
			timer.Reset(p.nextDelay())
			continue
		case <-timer.C:
		}
		report := p.poll()
		hasNews := report.offline || report.online || report.retargeted || len(report.changes) > 0
		if hasNews {
			report.library, report.generation = p.library, p.generation
			select {
			case out <- report:
			case <-p.ctx.Done():
				return
			}
		}
		if report.retargeted {
			return
		}
		timer.Reset(p.nextDelay())
	}
}

func (p *poller) nextDelay() time.Duration {
	if p.offline {
		return p.timing.recheck
	}
	if len(p.settling) > 0 {
		return min(p.timing.interval, p.timing.settle)
	}
	return p.timing.interval
}

func (p *poller) poll() pollReport {
	resolved, err := p.resolve(p.configuredRoot)
	if err != nil {
		if p.offline {
			return pollReport{}
		}
		return p.goOffline()
	}
	if resolved != p.root {
		return pollReport{retargeted: true}
	}
	if p.offline {
		return p.arm()
	}
	present, changed := p.layout.check()
	if !present {
		return p.goOffline()
	}
	if !changed {
		changed = p.layout.mountAppeared(func(directory string) bool {
			_, known := p.dirs[directory]
			return known
		})
	}
	if changed {
		p.offline = true
		return p.arm()
	}
	var report pollReport
	paths := make([]string, 0, len(p.dirs))
	for path := range p.dirs {
		paths = append(paths, path)
	}
	slices.Sort(paths) // Forget removed parents before visiting their children.
	for _, path := range paths {
		if p.ctx.Err() != nil {
			return pollReport{}
		}
		lost := p.diff(path)
		if lost {
			return p.goOffline()
		}
	}
	lost := p.settle()
	if lost {
		return p.goOffline()
	}
	// The session's batching cap is shorter than our quiet period, so keep
	// both sides of a rename here until they dispatch together, within
	// holdCap.
	if p.holdsForSettling() {
		return report
	}
	p.heldSince = time.Time{}
	for path, kind := range p.held {
		rel, ok := relative(p.root, path)
		if ok {
			report.changes = append(report.changes, polledChange{rel: rel, kind: kind})
		}
	}
	clear(p.held)
	return report
}

func (p *poller) holdsForSettling() bool {
	if len(p.settling) == 0 {
		return false
	}
	removal := false
	for _, kind := range p.held {
		removal = removal || kind == changeRemoved
	}
	if !removal {
		return false
	}
	now := p.now()
	if p.heldSince.IsZero() {
		p.heldSince = now
	}
	return now.Before(p.heldSince.Add(p.timing.holdCap))
}

func (p *poller) arm() pollReport {
	present, _ := p.layout.check()
	if !present {
		return pollReport{}
	}
	recorded, err := recordRoot(p.root, p.mountPoints)
	if err != nil {
		return pollReport{}
	}
	p.layout = recorded
	p.dirs = make(map[string]*polledDir)
	p.settling = make(map[string]scanner.FileFingerprint)
	p.held = make(map[string]changeKind)
	p.heldSince = time.Time{}
	err = p.snapshot(p.root, nil)
	if err != nil {
		return pollReport{}
	}
	p.layout.noteWalkedMounts()
	p.offline = false
	return pollReport{online: true}
}

func (p *poller) goOffline() pollReport {
	p.offline = true
	p.dirs, p.settling, p.held = nil, nil, nil
	p.heldSince = time.Time{}
	return pollReport{offline: true}
}

// An unlistable directory is recorded as unread so later polls retry it
// rather than taking its empty snapshot as complete.
func (p *poller) snapshot(directory string, files *[]string) error {
	return walkLibraryDirs(p.ctx, p.root, directory, p.allow, p.extensions, files, func(path string, info os.FileInfo, mount bool) error {
		if mount {
			p.layout.mounts[path] = true
		}
		known := &polledDir{id: identityOf(info), mtime: info.ModTime().UnixNano(), entries: map[string]bool{}}
		listing, err := os.ReadDir(path)
		if err != nil {
			known.unread = true
		} else {
			known.entries = p.entries(path, listing)
		}
		p.dirs[path] = known
		return nil
	})
}

func (p *poller) entries(directory string, listing []fs.DirEntry) map[string]bool {
	entries := make(map[string]bool, len(listing))
	for _, entry := range listing {
		path := filepath.Join(directory, entry.Name())
		if entry.IsDir() {
			allowed := p.allow == nil || p.allow(p.root, path)
			if allowed {
				entries[entry.Name()] = true
			}
			continue
		}
		if p.extensions[helpers.FileExtension(path)] {
			entries[entry.Name()] = false
		}
	}
	return entries
}

// diff relists a directory when its mtime or identity moved, or while unread.
// Removals count only from a successful listing of the same directory: a
// replaced one, such as an empty mount point, proves nothing.
func (p *poller) diff(directory string) bool {
	known, ok := p.dirs[directory]
	if !ok {
		return false
	}
	info, err := os.Stat(directory)
	if err != nil {
		return unavailable(err)
	}
	id := identityOf(info)
	mtime := info.ModTime().UnixNano()
	unchanged := id == known.id && mtime == known.mtime && !known.unread
	if unchanged {
		return false
	}
	if id != known.id {
		// A replaced directory also invalidates any pending removal.
		p.forget(directory)
		// Keep the old identity until snapshot succeeds so an unreadable
		// replacement is retried.
		p.dirs[directory] = known
		return p.observeTree(directory)
	}
	listing, err := os.ReadDir(directory)
	if err != nil {
		return unavailable(err)
	}
	current := p.entries(directory, listing)
	for name, isDir := range known.entries {
		currentDir, exists := current[name]
		if exists && currentDir == isDir {
			continue
		}
		path := filepath.Join(directory, name)
		if isDir {
			p.forget(path)
		}
		delete(p.settling, path)
		p.held[path] = changeRemoved
	}
	for name, isDir := range current {
		wasDir, existed := known.entries[name]
		path := filepath.Join(directory, name)
		if isDir {
			if existed && wasDir {
				continue
			}
			delete(p.held, path)
			lost := p.observeTree(path)
			if lost {
				return true
			}
			continue
		}
		// An unchanged name can hide an atomic replacement.
		p.observe(path)
	}
	known.id, known.mtime, known.entries, known.unread = id, mtime, current, false
	return false
}

func (p *poller) observeTree(directory string) bool {
	var files []string
	err := p.snapshot(directory, &files)
	for _, file := range files {
		p.observe(file)
	}
	return unavailable(err)
}

func (p *poller) observe(path string) {
	_, waiting := p.settling[path]
	if !waiting {
		// Only a later poll may verify the first observation.
		p.settling[path] = scanner.FileFingerprint{}
	}
	delete(p.held, path)
}

func (p *poller) forget(directory string) {
	maps.DeleteFunc(p.dirs, func(path string, _ *polledDir) bool { return scanner.PathWithin(directory, path) })
	maps.DeleteFunc(p.settling, func(path string, _ scanner.FileFingerprint) bool { return scanner.PathWithin(directory, path) })
	maps.DeleteFunc(p.held, func(path string, _ changeKind) bool { return scanner.PathWithin(directory, path) })
}

func (p *poller) settle() bool {
	now := p.now()
	for path, last := range p.settling {
		if p.ctx.Err() != nil {
			return false
		}
		info, err := os.Stat(path)
		if errors.Is(err, fs.ErrNotExist) {
			delete(p.settling, path)
			p.held[path] = changeRemoved
			continue
		}
		if err != nil {
			if unavailable(err) {
				return true
			}
			delete(p.settling, path)
			p.held[path] = changeSettled
			continue
		}
		observed := scanner.FingerprintOf(info)
		stable := observed == last
		quiet := !now.Before(observed.ChangedAt().Add(p.timing.quiet))
		if !stable || !quiet {
			p.settling[path] = observed
			continue
		}
		delete(p.settling, path)
		p.held[path] = changeSettled
	}
	return false
}
