package movie

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The folder names Plex, Jellyfin and Kodi keep a film's extras in, without
// their separators.
var extrasFolders = map[string]bool{
	"backdrops":       true,
	"behindthescenes": true,
	"deletedscenes":   true,
	"extra":           true,
	"extras":          true,
	"featurette":      true,
	"featurettes":     true,
	"sample":          true,
	"samples":         true,
	"trailer":         true,
	"trailers":        true,
}

// Also names a library may sort its films under, so they hold extras only
// inside a film's own folder.
var filmExtrasFolders = map[string]bool{
	"clips":      true,
	"interviews": true,
	"other":      true,
	"scenes":     true,
	"shorts":     true,
}

var folderSeparators = strings.NewReplacer(" ", "", ".", "", "_", "", "-", "")

// AllowDirectory: walks and the watcher check every folder between root and a
// file, so only the last name, and its parent's, is read.
func AllowDirectory(root, path string) bool {
	name := strings.ToLower(folderSeparators.Replace(filepath.Base(path)))
	if extrasFolders[name] {
		return false
	}
	return !filmExtrasFolders[name] || filmFolder(root, path) == ""
}

// filmFolder is the lowercase name of path's folder when that is a film's own,
// one below root with a year in parentheses.
func filmFolder(root, path string) string {
	folder := filepath.Dir(path)
	named := folder != filepath.Clean(root) && parenthesizedYear.MatchString(filepath.Base(folder))
	if !named {
		return ""
	}
	return strings.ToLower(filepath.Base(folder))
}

// Matched against a lowercase name without its extension.
var (
	extraFiles = []*regexp.Regexp{
		regexp.MustCompile(`^(?:trailer|sample)[^0-9a-z]?\d{0,2}$`),
		regexp.MustCompile(`-\s*(?:trailer|sample|featurette|behindthescenes|deletedscene)\d{0,2}$`),
		// "Heat.1995.1080p.sample", but not "(2012) Free Sample".
		regexp.MustCompile(`[0-9a-z].*[^0-9a-z](?:18|19|20)\d{2}[^0-9a-z](?:.*[^0-9a-z])?(?:trailer|sample)[^0-9a-z]?\d{0,2}$`),
		regexp.MustCompile(`\(\s*\d{4}\s*\)-` + titleWords + `\d{0,2}$`),
	}
	// Extras named for themselves in a film's folder: "Jake's Story-interview".
	filmFolderExtras = []*regexp.Regexp{
		regexp.MustCompile(`-` + titleWords + `\d{0,2}$`),
		regexp.MustCompile(`[^0-9a-z](trailer|sample)[^0-9a-z]?\d{0,2}$`),
	}
	// Film titles end in these words too: "The-Big-Short".
	titleWords  = `(clip|deleted|extra|interview|other|scene|short)`
	hyphenTitle = regexp.MustCompile(`^(?:the|an?)-\s*(?:trailer|sample)$`)
	anyYear     = regexp.MustCompile(`(?:^|[^0-9a-z])(?:18|19|20)\d{2}(?:$|[^0-9a-z])`)
)

func isExtra(root, path string) bool {
	base := filepath.Base(path)
	name := strings.ToLower(strings.TrimSuffix(base, filepath.Ext(base)))
	if hyphenTitle.MatchString(name) {
		return false
	}
	matched := slices.ContainsFunc(extraFiles, func(pattern *regexp.Regexp) bool { return pattern.MatchString(name) })
	if matched {
		return true
	}
	folder := filmFolder(root, path)
	// A name with a year is the film's: the word may be its release group.
	if folder == "" || anyYear.MatchString(name) {
		return false
	}
	for _, pattern := range filmFolderExtras {
		match := pattern.FindStringSubmatch(name)
		// "The Big Short (2015)/The-Big-Short" is the film.
		if match != nil && !strings.Contains(folder, match[1]) {
			return true
		}
	}
	return false
}
