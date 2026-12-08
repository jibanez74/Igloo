package scanner

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/text/unicode/norm"
)

var readDirNames = func(directory string) ([]string, error) {
	// O_DIRECTORY rejects a raced FIFO replacement without blocking.
	folder, err := os.OpenFile(directory, os.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	defer folder.Close()
	return folder.Readdirnames(-1)
}

// listedAsWritten reports whether every name of path below root is in its
// parent's listing as written. On a case-insensitive filesystem a stat of the
// old spelling still succeeds after a case-only rename, so only the listing
// tells it is gone. Names differing only by Unicode normalization count as
// listed (macOS lists the decomposed form), as do names in an unlistable
// folder.
func listedAsWritten(root, path string, names func(string) ([]string, error)) bool {
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return true
	}
	parent := root
	for name := range strings.SplitSeq(relative, string(filepath.Separator)) {
		listing, err := names(parent)
		if err != nil {
			return true
		}
		listed := slices.Contains(listing, name)
		if !listed {
			composed := norm.NFC.String(name)
			listed = slices.ContainsFunc(listing, func(entry string) bool { return norm.NFC.String(entry) == composed })
		}
		if !listed {
			return false
		}
		parent = filepath.Join(parent, name)
	}
	return true
}

func cachedNames(names func(string) ([]string, error)) func(string) ([]string, error) {
	type listing struct {
		names []string
		err   error
	}
	listings := make(map[string]listing)
	return func(directory string) ([]string, error) {
		found, ok := listings[directory]
		if !ok {
			found.names, found.err = names(directory)
			listings[directory] = found
		}
		return found.names, found.err
	}
}
