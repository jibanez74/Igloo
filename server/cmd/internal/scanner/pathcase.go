package scanner

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/text/unicode/norm"
)

// readDirNames lists the names in a folder; tests replace it to stand for a
// case-insensitive filesystem.
var readDirNames = func(directory string) ([]string, error) {
	// O_DIRECTORY rejects a raced replacement with a FIFO without blocking.
	folder, err := os.OpenFile(directory, os.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	defer folder.Close()
	return folder.Readdirnames(-1)
}

// listedAsWritten reports whether every name of path below root is in its
// parent folder's listing as written. On a case-insensitive filesystem a stat
// of `the beatles` finds `The Beatles`, so after a rename that only changes
// case the old spelling still stats; only the listing tells it is gone. A
// name that differs only by Unicode normalization counts as listed: macOS
// lists the decomposed form of a name written composed. A folder that cannot
// be listed is no evidence either way, so its names count as listed; a path
// outside root is not judged. names reads a folder's listing.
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

// cachedNames returns names that list each folder once: a run of changes
// reads the same artist and album folders for each of its paths.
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
