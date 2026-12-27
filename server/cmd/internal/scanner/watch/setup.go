package watch

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"syscall"

	"igloo/cmd/internal/logger"
	"igloo/cmd/internal/scanner"
)

const earlyEventCap = 4096

type setupWatch struct {
	path string
	wd   int32
}

type setupResult struct {
	library    *library
	generation int
	layout     layout
	watches    []setupWatch
	err        error
}

// collectWatches watches every directory the scanner walks, each before it is
// listed so no entry created meanwhile is missed. It touches no session
// state, so a setup can run it off the session goroutine. Each watch is added
// to watches as it is made, so the caller holds them even after a failure or
// a panic.
func collectWatches(ctx context.Context, n notifier, log logger.LoggerInterface, name, root, directory string, allow func(root, path string) bool, extensions map[string]bool, files *[]string, mounts map[string]bool, watches *[]setupWatch) error {
	return walkLibraryDirs(ctx, root, directory, allow, extensions, files, func(path string, _ os.FileInfo, mount bool) error {
		if mount {
			fsName, err := networkFilesystem(path)
			if err == nil && fsName != "" {
				return errNetworkMount
			}
			mounts[path] = true
		}
		wd, err := n.add(path)
		raced := errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
		if raced {
			return nil
		}
		unreadable := errors.Is(err, fs.ErrPermission)
		if unreadable {
			log.Warn("library watcher cannot read a directory; changes inside it need a library scan",
				"library", name, "path", path, "error", err)
			return nil
		}
		if err != nil {
			return err
		}
		*watches = append(*watches, setupWatch{path: path, wd: wd})
		return nil
	})
}

// startSetup walks off the session goroutine: a mount that hangs after the
// root answered must stall neither other libraries nor shutdown. The walk is
// not in the shutdown wait group (it only adds watches), and its result is
// dropped once the session ends.
func (s *session) startSetup(lib *library) {
	lib.generation++
	lib.mode = modeArming
	s.setupsInFlight++
	result := setupResult{library: lib, generation: lib.generation}
	n, log, name, root := s.notifier, s.deps.Logger, lib.Name, lib.resolved
	allow, extensions, mountPoints := lib.AllowDirectory, lib.Extensions, s.mountPoints
	go func() {
		result.layout, result.watches, result.err = guardedSetUp(s.ctx, n, log, name, root, allow, extensions, mountPoints)
		if s.ctx.Err() != nil {
			return
		}
		select {
		case s.setups <- result:
		case <-s.ctx.Done():
		}
	}()
}

// A panic is an error, so the library goes offline instead of arming forever,
// and the watches made before it are released with the failed setup's.
func guardedSetUp(ctx context.Context, n notifier, log logger.LoggerInterface, name, root string, allow func(root, path string) bool, extensions map[string]bool, mountPoints func() ([]string, error)) (recorded layout, watches []setupWatch, err error) {
	defer scanner.RecoverPanic(log, "library watcher setup of "+name, func() { err = errSetUpPanicked })
	recorded, err = setUp(ctx, n, log, name, root, allow, extensions, mountPoints, &watches)
	return recorded, watches, err
}

func setUp(ctx context.Context, n notifier, log logger.LoggerInterface, name, root string, allow func(root, path string) bool, extensions map[string]bool, mountPoints func() ([]string, error), watches *[]setupWatch) (layout, error) {
	recorded, err := recordRoot(root, mountPoints)
	if err != nil {
		return recorded, err
	}
	err = collectWatches(ctx, n, log, name, root, root, allow, extensions, nil, recorded.mounts, watches)
	recorded.noteWalkedMounts()
	return recorded, err
}

// handleSetup drops a stale result (re-armed, polled, paused or cleared) and
// releases its watches once no other setup could share them.
func (s *session) handleSetup(result setupResult) {
	s.setupsInFlight--
	lib := result.library
	current := result.generation == lib.generation && lib.mode == modeArming
	if current {
		s.finishArm(lib, result)
	} else {
		s.orphan(result.watches)
	}
	s.replayEarly()
	s.releaseOrphans()
}

func (s *session) finishArm(lib *library, result setupResult) {
	lib.mode = modeInotify
	err := result.err
	poll := errors.Is(err, errNetworkMount) || watchLimitReached(err)
	if watchLimitReached(err) {
		s.deps.Logger.Warn("inotify watch limit reached; polling the library instead. Raise fs.inotify.max_user_watches to watch it with events",
			"library", lib.Name, "error", err)
	}
	if err != nil {
		s.orphan(result.watches)
		if !poll {
			s.goOffline(lib, "the library directory could not be watched", err)
			return
		}
		s.startPoll(lib)
		s.deps.Logger.Info("library watcher armed", "library", lib.Name, "backend", lib.mode.String(), "reason", err)
		return
	}
	lib.layout = result.layout
	s.register(lib, result.watches)
	lib.catchUp = true
	lib.checkAt = s.now().Add(s.polling.recheck)
	s.deps.Logger.Info("library watcher armed", "library", lib.Name, "backend", lib.mode.String(), "directories", s.countWatches(lib), "mounts", len(lib.layout.mounts))
	if lib.armAgain {
		// Events were lost during the walk, possibly in passed directories.
		s.disarm(lib)
		s.arm(lib)
	}
}

func (s *session) register(lib *library, watches []setupWatch) {
	for _, added := range watches {
		delete(s.orphans, added.wd)
		watched, ok := s.watches[added.wd]
		if !ok {
			watched = &watchedDir{path: added.path, libraries: make(map[*library]bool)}
			s.watches[added.wd] = watched
		}
		if watched.path != added.path {
			// The kernel returns the existing watch for a directory renamed while
			// another library watched it; its events now belong to the new path.
			if s.dirs[watched.path] == added.wd {
				delete(s.dirs, watched.path)
			}
			watched.path = added.path
		}
		watched.libraries[lib] = true
		s.dirs[added.path] = added.wd
	}
}

// orphan keeps unregistered watches for release. The kernel hands a twice-
// watched directory the same descriptor, so a watch another in-flight setup
// also added must outlive it.
func (s *session) orphan(watches []setupWatch) {
	for _, added := range watches {
		_, registered := s.watches[added.wd]
		if !registered {
			s.orphans[added.wd] = true
		}
	}
}

func (s *session) releaseOrphans() {
	if s.setupsInFlight > 0 {
		return
	}
	for wd := range s.orphans {
		_, registered := s.watches[wd]
		if !registered && s.notifier != nil {
			_ = s.notifier.remove(wd)
		}
	}
	clear(s.orphans)
}

// holdEarly keeps an event for an unknown watch while a setup runs: the walk
// watches before listing, and a directory created then must be watched too.
// File changes are dropped (the setup's catch-up walks everything), so a copy
// during the walk cannot fill the buffer.
func (s *session) holdEarly(event rawEvent) {
	fileChange := !event.isDir && event.op&(opDeleteSelf|opMoveSelf|opUnmount|opIgnored) == 0
	if s.setupsInFlight == 0 || fileChange {
		return
	}
	if len(s.early) >= earlyEventCap {
		s.earlyLost = true
		return
	}
	s.early = append(s.early, event)
}

func (s *session) replayEarly() {
	held := s.early
	s.early = nil
	for _, event := range held {
		_, known := s.watches[event.wd]
		switch {
		case known:
			s.handle(event)
		case s.setupsInFlight > 0:
			s.early = append(s.early, event)
		}
	}
	if s.earlyLost && s.setupsInFlight == 0 {
		s.earlyLost = false
		s.overflow()
	}
}
