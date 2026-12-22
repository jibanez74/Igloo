package movie

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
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
	name := folderSeparators.Replace(cleanName(filepath.Base(path)))
	if extrasFolders[name] {
		return false
	}
	if !filmExtrasFolders[name] {
		return true
	}
	_, inFilm := filmFolderTitle(root, path)
	return !inFilm
}

// filmFolderTitle is the title in the name of path's folder when that is a
// film's own: any but root named with a title and a year in parentheses.
func filmFolderTitle(root, path string) (string, bool) {
	folder := filepath.Dir(path)
	if folder == filepath.Clean(root) {
		return "", false
	}
	name := cleanName(filepath.Base(folder))
	year := parenthesizedYear.FindStringIndex(name)
	if year == nil {
		return "", false
	}
	title := strings.TrimSpace(name[:year[0]])
	if title == "" {
		title = strings.TrimSpace(name[year[1]:])
	}
	return title, title != ""
}

// Film titles end in these words too: "The-Big-Short".
const titleWords = `(?:clip|deleted|extra|interview|other|scene|short)`

// Matched against a cleanName without its extension.
var (
	extraFiles = []*regexp.Regexp{
		regexp.MustCompile(`^(?:trailer|sample)[^0-9a-z]?\d{0,2}$`),
		regexp.MustCompile(`-\s*(?:trailer|sample|featurette|behindthescenes|deletedscene)[^0-9a-z]?\d{0,2}$`),
		// "Heat.1995.1080p.sample", but not "(2012) Free Sample".
		regexp.MustCompile(`[0-9\p{L}].*[^0-9a-z](?:18|19|20)\d{2}[^0-9a-z](?:.*[^0-9a-z])?(?:trailer|sample)[^0-9a-z]?\d{0,2}$`),
		regexp.MustCompile(`\(\s*\d{4}\s*\)-` + titleWords + `[^0-9a-z]?\d{0,2}$`),
	}
	// Extras named for themselves in a film's folder: "Jake's Story-interview".
	filmFolderExtras = regexp.MustCompile(`(?:-` + titleWords + `|[^0-9a-z](?:trailer|sample))[^0-9a-z]?\d{0,2}$`)
	theTrailer       = regexp.MustCompile(`^(?:the|an?)-\s*(?:trailer|sample)$`)
	bracketedYear    = regexp.MustCompile(`\[\s*(\d{4})\s*\]`)
	// "{tmdb-949}", "[1080p]"
	nameTag = regexp.MustCompile(`\{[^}]*\}|\[[^\]]*\]`)
	anyYear = regexp.MustCompile(`(?:^|[^0-9a-z])(?:18|19|20)\d{2}(?:$|[^0-9a-z])`)
)

// cleanName is lowercase, without tags and with a year in parentheses.
func cleanName(name string) string {
	name = bracketedYear.ReplaceAllString(strings.ToLower(name), "($1)")
	return strings.TrimSpace(nameTag.ReplaceAllString(name, ""))
}

func isExtra(root, path string) bool {
	base := filepath.Base(path)
	name := cleanName(strings.TrimSuffix(base, filepath.Ext(base)))
	title, inFilm := filmFolderTitle(root, path)
	isFilm := theTrailer.MatchString(name)
	if inFilm {
		isFilm = sameTitle(parenthesizedYear.ReplaceAllString(name, " "), title)
	}
	if isFilm {
		return false
	}
	matched := slices.ContainsFunc(extraFiles, func(pattern *regexp.Regexp) bool { return pattern.MatchString(name) })
	if matched || !inFilm {
		return matched
	}
	// A name with a year is the film's: the word may be its release group.
	dated := anyYear.MatchString(name)
	return !dated && filmFolderExtras.MatchString(name)
}

// sameTitle ignores case, punctuation, articles and word order: "Big Short,
// The" is "The-Big-Short".
func sameTitle(a, b string) bool {
	return slices.Equal(titleKey(a), titleKey(b))
}

func titleKey(title string) []string {
	title = strings.NewReplacer("'", "", "’", "").Replace(title)
	words := strings.FieldsFunc(title, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	words = slices.DeleteFunc(words, func(word string) bool { return word == "the" || word == "a" || word == "an" })
	slices.Sort(words)
	return words
}
