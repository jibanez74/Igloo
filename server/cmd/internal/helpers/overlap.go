package helpers

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
)

// Writing or deleting under the static directory never happens in an overlapping
// folder: a library's own files could be taken for its copies. Symlinks are
// resolved on both sides.
func OverlappingLibrary(dir string, roots []string) (string, bool) {
	resolvedDir, err := ResolvedPath(dir)
	if err != nil {
		return err.Error(), true
	}

	found, overlaps := "", false
	for _, library := range roots {
		libraryPath, err := ResolvedPath(library)
		if err != nil || PathsOverlap(resolvedDir, libraryPath) {
			found, overlaps = library, true
		}
	}

	return found, overlaps
}

// A path that does not exist yet resolves through its nearest existing ancestor,
// since a folder created there lands wherever that leads.
func ResolvedPath(p string) (string, error) {
	current, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}

	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			return filepath.Join(append([]string{resolved}, missing...)...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}

		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		missing = append([]string{filepath.Base(current)}, missing...)
		current = parent
	}
}

func PathsOverlap(a, b string) bool {
	return isWithin(a, b) || isWithin(b, a)
}

func isWithin(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	isOutside := rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
	return !isOutside
}
