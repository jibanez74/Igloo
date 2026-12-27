package watch

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"igloo/cmd/internal/helpers"
)

// walkLibraryDirs visits every directory the scanner walks at or beneath
// directory, with its stat and whether it is a mount point (another device
// than its parent). Unreadable entries below directory are skipped; an
// unreadable directory itself, a visit error or the end of ctx stops the walk.
func walkLibraryDirs(
	ctx context.Context,
	root, directory string,
	allow func(root, path string) bool,
	extensions map[string]bool,
	files *[]string,
	visit func(path string, info os.FileInfo, mount bool) error,
) error {
	devices := make(map[string]string)
	return filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		contextErr := ctx.Err()
		if contextErr != nil {
			return contextErr
		}
		if err != nil {
			unreadableSubtree := directory != root && errors.Is(err, fs.ErrPermission)
			if path == directory && !unreadableSubtree {
				return err
			}
			return nil
		}
		if !entry.IsDir() {
			isMedia := files != nil && extensions[helpers.FileExtension(path)]
			if isMedia {
				*files = append(*files, path)
			}
			return nil
		}
		allowed := path == root || allow == nil || allow(root, path)
		if !allowed {
			return fs.SkipDir
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil
		}
		device := identityOf(info).device
		devices[path] = device
		mount := false
		if path != root {
			parent, known := devices[filepath.Dir(path)]
			if !known {
				parentInfo, statErr := os.Stat(filepath.Dir(path))
				if statErr == nil {
					parent, known = identityOf(parentInfo).device, true
				}
			}
			mount = known && parent != device
		}
		err = visit(path, info, mount)
		if err != nil {
			return err
		}
		// WalkDir reads the directory next.
		return ctx.Err()
	})
}
