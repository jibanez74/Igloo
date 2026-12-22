package movie

import (
	"path/filepath"
	"regexp"
	"strings"
)

// The folder names Plex, Jellyfin and Kodi keep a film's extras in.
var extrasFolders = map[string]bool{
	"extra":             true,
	"extras":            true,
	"trailer":           true,
	"trailers":          true,
	"sample":            true,
	"samples":           true,
	"featurette":        true,
	"featurettes":       true,
	"behind the scenes": true,
	"deleted scenes":    true,
}

// Also names a library may sort its films under, so they hold extras only
// inside a film's own folder, one named with its year in parentheses.
var filmExtrasFolders = map[string]bool{
	"clips":      true,
	"interviews": true,
	"other":      true,
	"scenes":     true,
	"shorts":     true,
}

var folderSeparators = strings.NewReplacer(".", " ", "_", " ", "-", " ")

// AllowDirectory: walks and the watcher check every folder between root and a
// file, so only the last name, and its parent's, is read.
func AllowDirectory(root, path string) bool {
	name := strings.ToLower(folderSeparators.Replace(filepath.Base(path)))
	if extrasFolders[name] {
		return false
	}
	parent := filepath.Dir(path)
	inFilm := parent != filepath.Clean(root) && parenthesizedYear.MatchString(filepath.Base(parent))
	return !inFilm || !filmExtrasFolders[name]
}

// Matched against a lowercase name without its extension. The words of the
// last pattern end film titles too ("The-Big-Short"), so they count only right
// after the year.
var extraFiles = []*regexp.Regexp{
	regexp.MustCompile(`^(?:trailer|sample)\d*$`),
	regexp.MustCompile(`-\s*(?:trailer|sample|featurette|behindthescenes)\d*$`),
	regexp.MustCompile(`[^0-9a-z](?:19|20)\d{2}[^0-9a-z](?:.*[^0-9a-z])?(?:trailer|sample)\d*$`),
	regexp.MustCompile(`\(\s*\d{4}\s*\)-(?:clip|deleted|extra|interview|other|scene|short)\d*$`),
}

func isExtra(path string) bool {
	base := filepath.Base(path)
	name := strings.ToLower(strings.TrimSuffix(base, filepath.Ext(base)))
	for _, pattern := range extraFiles {
		if pattern.MatchString(name) {
			return true
		}
	}
	return false
}
