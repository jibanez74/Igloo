package scanner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"igloo/cmd/internal/helpers"
)

// ChangeQuietPeriod replaces FileQuietPeriod for watcher runs: the watcher
// dispatches only closed files, and Validate rejects writes during processing.
const ChangeQuietPeriod = 5 * time.Second

type Changes struct {
	// Relative to the library root; Resolve drops absolute ones.
	Paths []string
	// CatchUp walks the whole library after nothing could see what changed
	// (startup, watcher armed or lost events). Cleanup keeps files that look
	// unmounted; see Reconciliation.Guard.
	CatchUp bool
	// Manual marks a catch-up that absorbed an admin's library scan; its
	// cleanup deletes every missing file.
	Manual bool
	// OnDeferred runs on the scan goroutine and must not block.
	OnDeferred func(path string, eligibleAt time.Time)
}

// A nil *Changes is a library scan an admin requested.

func (c *Changes) Guarded() bool {
	return c != nil && c.CatchUp && !c.Manual
}

func (c *Changes) HandsBackDeferred() bool {
	return c != nil && c.OnDeferred != nil
}

func (c *Changes) Scoped() bool {
	return c != nil && !c.CatchUp
}

func (c *Changes) Scope() ScanScope {
	if c.Scoped() {
		return ScopeChanges
	}
	return ScopeLibrary
}

func (c *Changes) QuietPeriod() time.Duration {
	if c == nil || c.CatchUp {
		return FileQuietPeriod
	}
	return ChangeQuietPeriod
}

func (c *Changes) Deferred(root, path string, eligibleAt time.Time) {
	handsBack := c.HandsBackDeferred()
	if !handsBack {
		return
	}
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return
	}
	c.OnDeferred(relative, eligibleAt)
}

func (c *Changes) DeferredReason(libraryScan string) string {
	handsBack := c.HandsBackDeferred()
	if !handsBack {
		return libraryScan
	}
	return ReasonFileDeferredWatched
}

// Resolve joins paths onto root with the run's own spelling, so catalog
// lookups match exactly. Empty, root, escaping and nested paths are dropped;
// the result is sorted.
func (c *Changes) Resolve(root string) []string {
	if !c.Scoped() {
		return nil
	}
	resolved := make([]string, 0, len(c.Paths))
	for _, path := range c.Paths {
		relative := filepath.Clean(path)
		if path == "" || relative == "." || escapesRoot(relative) {
			continue
		}
		resolved = append(resolved, filepath.Join(root, relative))
	}
	slices.Sort(resolved)
	resolved = slices.Compact(resolved)
	// A sibling can sort between a directory and its descendants ("A b" before
	// "A/c.mkv"), so check against every kept parent.
	kept := make(map[string]bool, len(resolved))
	collapsed := resolved[:0]
	for _, path := range resolved {
		covered := false
		for parent := filepath.Dir(path); parent != root && PathWithin(root, parent); parent = filepath.Dir(parent) {
			if kept[parent] {
				covered = true
				break
			}
		}
		if !covered {
			kept[path] = true
			collapsed = append(collapsed, path)
		}
	}
	return collapsed
}

// ChildBounds is the half-open byte-order range of paths beneath path, so a
// query can seek the file_path index.
func ChildBounds(path string) (lower, upper string) {
	return path + string(filepath.Separator), path + string(filepath.Separator+1)
}

func LoadUnder[Under, Row any](
	ctx context.Context,
	paths []string,
	query func(ctx context.Context, path, lower, upper string) ([]Under, error),
	convert func(Under) Row,
) ([]Row, error) {
	rows := make([]Row, 0)
	for _, path := range paths {
		lower, upper := ChildBounds(path)
		under, err := query(ctx, path, lower, upper)
		if err != nil {
			return nil, err
		}
		for _, row := range under {
			rows = append(rows, convert(row))
		}
	}
	return rows, nil
}

// A parent of "/" holds every absolute path.
func PathWithin(parent, path string) bool {
	if !strings.HasPrefix(path, parent) {
		return false
	}
	// Compared in place: called for every watched directory on each event.
	rest := path[len(parent):]
	return rest == "" || strings.HasSuffix(parent, string(filepath.Separator)) || rest[0] == filepath.Separator
}

func escapesRoot(relative string) bool {
	return relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative)
}

func WalkRun(
	ctx context.Context,
	root string,
	changes *Changes,
	paths []string,
	validExts map[string]bool,
	onError func(path string, err error),
	onFile func(ScanFile) error,
	directoryFilter func(string) bool,
) error {
	if changes.Scoped() {
		return walkChanges(ctx, root, paths, validExts, onError, onFile, directoryFilter)
	}
	return WalkMediaLibraryContext(ctx, root, validExts, onError, onFile, optionalFilter(directoryFilter)...)
}

func optionalFilter(directoryFilter func(string) bool) []func(string) bool {
	if directoryFilter == nil {
		return nil
	}
	return []func(string) bool{directoryFilter}
}

// walkChanges is the scoped WalkMediaLibraryContext. A missing path visits
// nothing, so its rows stay unseen. The directory filter applies to every
// directory between root and a path, so unreachable paths are skipped.
func walkChanges(
	ctx context.Context,
	root string,
	paths []string,
	validExts map[string]bool,
	onError func(path string, err error),
	onFile func(ScanFile) error,
	directoryFilter func(string) bool,
) error {
	names := cachedNames(readDirNames)
	for _, path := range paths {
		err := ctx.Err()
		if err != nil {
			return err
		}
		reachable := directoryFilter == nil || ancestorsAllowed(root, path, directoryFilter)
		if !reachable {
			continue
		}
		entry, err := lstat(path)
		missing := errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
		if missing {
			continue
		}
		if err != nil {
			onError(path, fmt.Errorf("failed to get file info for %s: %w", path, err))
			continue
		}
		// The old spelling after a case-only rename still stats on a
		// case-insensitive filesystem, and an earlier listing may predate a
		// rename into the folder, so recheck against a fresh listing.
		if !listedAsWritten(root, path, names) && !listedAsWritten(root, path, readDirNames) {
			continue
		}
		if entry.IsDir() {
			allowed := directoryFilter == nil || directoryFilter(path)
			if !allowed {
				continue
			}
			err = walkChangedDirectory(ctx, path, validExts, onError, onFile, directoryFilter)
			if err != nil {
				return err
			}
			continue
		}
		err = visitChangedFile(path, entry, validExts, onError, onFile)
		if err != nil {
			return err
		}
	}
	return ctx.Err()
}

// lstat is replaced by tests to stand for a case-insensitive filesystem.
var lstat = os.Lstat

func ancestorsAllowed(root, path string, directoryFilter func(string) bool) bool {
	for directory := filepath.Dir(path); PathWithin(root, directory) && directory != root; directory = filepath.Dir(directory) {
		allowed := directoryFilter(directory)
		if !allowed {
			return false
		}
	}
	return true
}

// walkChangedDirectory: a directory that vanished since listing is removed;
// any other read failure is reported and its rows survive, since a folder that
// cannot be read is no evidence.
func walkChangedDirectory(
	ctx context.Context,
	directory string,
	validExts map[string]bool,
	onError func(path string, err error),
	onFile func(ScanFile) error,
	directoryFilter func(string) bool,
) error {
	visitErr := error(nil)
	err := WalkMediaLibraryContext(ctx, directory, validExts, onError, func(file ScanFile) error {
		visitErr = onFile(file)
		return visitErr
	}, optionalFilter(directoryFilter)...)
	if err == nil || visitErr != nil || ctx.Err() != nil {
		return err
	}
	vanished := errors.Is(err, fs.ErrNotExist)
	if !vanished {
		onError(directory, fmt.Errorf("error walking directory: %w", err))
	}
	return nil
}

func visitChangedFile(path string, entry fs.FileInfo, validExts map[string]bool, onError func(path string, err error), onFile func(ScanFile) error) error {
	ext := helpers.FileExtension(path)
	if !validExts[ext] {
		return nil
	}
	info := entry
	isSymlink := entry.Mode()&fs.ModeSymlink != 0
	if isSymlink {
		var err error
		info, err = os.Stat(path)
		if err != nil {
			onError(path, fmt.Errorf("failed to get file info for %s: %w", path, err))
			return nil
		}
	}
	regular := info.Mode().IsRegular()
	if !regular {
		return nil
	}
	return onFile(ScanFile{Path: path, Ext: ext, Size: info.Size()})
}
