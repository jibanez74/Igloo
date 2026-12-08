package music

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"igloo/cmd/internal/ffprobe"
)

var discFolderPattern = regexp.MustCompile(`(?i)^(cd|disc|disk|vol|volume|part)[ ._-]*[0-9]+$`)

// Vol. and Part folders hold an album's art but their number is no disc
// number: a single-disc album's own folder may be named "Vol. 3".
var discNumberPattern = regexp.MustCompile(`(?i)^(?:cd|disc|disk)[ ._-]*([0-9]+)$`)

func isDiscFolder(name string) bool {
	return discFolderPattern.MatchString(strings.TrimSpace(name))
}

// The library root is no disc folder, whatever it is called.
func folderDisc(root, path string) (int64, bool) {
	dir := filepath.Dir(filepath.Clean(path))
	if root != "" && dir == filepath.Clean(root) {
		return 0, false
	}
	return discNumberFromFolder(filepath.Base(dir))
}

func discNumberFromFolder(name string) (int64, bool) {
	match := discNumberPattern.FindStringSubmatch(strings.TrimSpace(name))
	if match == nil {
		return 0, false
	}
	number, err := strconv.ParseInt(match[1], 10, 64)
	valid := err == nil && number > 0
	if !valid {
		return 0, false
	}
	return number, true
}

// A file name that starts with its track number ("01 - Title", "03. Title",
// iTunes' "2-01 Title"). Two digits keep a title such as "7 Rings" whole; a
// stem of digits alone ("1999") is a title.
var stemTrackPattern = regexp.MustCompile(`^(?:[0-9]{1,2}-([0-9]{2})[ ]+|([0-9]{1,3})[ ]*(?:-|_|\.[ ])[ ]*|([0-9]{2})[ ]+)(\S.*)$`)

func spacedStemNumber(stem string) bool {
	match := stemTrackPattern.FindStringSubmatch(strings.TrimSpace(stem))
	return match != nil && match[3] != ""
}

func stemTrack(stem string) (int64, string) {
	stem = strings.TrimSpace(stem)
	match := stemTrackPattern.FindStringSubmatch(stem)
	if match == nil {
		return 0, stem
	}
	digits := match[1] + match[2] + match[3]
	index, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0, stem
	}
	return index, strings.TrimSpace(match[4])
}

const variousArtists = "Various Artists"

var variousArtistsFolders = map[string]bool{"compilations": true, "various artists": true}

var unknownFolders = map[string]bool{"unknown artist": true, "unknown album": true}

// The spaced dash keeps a span of years such as "1962-1966" a title.
var albumYearPattern = regexp.MustCompile(`^(?:(.+?)[ ]*[(\[]([0-9]{4})[)\]]|([0-9]{4})[ ]+-[ ]+(.+))$`)

func splitAlbumYear(name string) (string, int64) {
	match := albumYearPattern.FindStringSubmatch(name)
	if match == nil {
		return name, 0
	}
	album := strings.TrimSpace(match[1] + match[4])
	digits := match[2] + match[3]
	year, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || album == "" {
		return name, 0
	}
	return album, year
}

func splitCreditTitle(value string) (string, string, bool) {
	artist, title, found := strings.Cut(value, " - ")
	artist = strings.TrimSpace(artist)
	title = strings.TrimSpace(title)
	valid := found && artist != "" && title != ""
	if !valid {
		return "", "", false
	}
	return artist, title, true
}

// Fills the tags of a file that names neither album nor artist from where it
// sits under root (<Artist>/<Album (Year)>/[Disc N/]), unless the folder is
// iTunes' Unknown Artist or Unknown Album; Compilations or Various Artists
// makes a compilation of "Artist - Title" files; a file in root itself gets
// artist and title from "Artist - Title". Tagged values are never replaced.
// Returns whether the stem's leading number is a track number, which it is
// everywhere but in a root file named "NN Name - Title": there is no album to
// number, so "50 Cent - In da Club" keeps its name while "01 - Title" is still
// a track number.
func fillTagsFromPath(tags *ffprobe.FormatTags, root, path, title string) bool {
	untagged := blankTag(tags.Album) && blankTag(tags.Artist) && blankTag(tags.Artists) && blankTag(tags.AlbumArtist)
	relative, err := filepath.Rel(filepath.Clean(root), filepath.Dir(filepath.Clean(path)))
	outside := err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator))
	if outside {
		return true
	}
	if relative == "." {
		name := filepath.Base(path)
		stem := strings.TrimSuffix(name, filepath.Ext(name))
		artist, creditTitle, split := splitCreditTitle(stem)
		named := split && spacedStemNumber(stem)
		if !named {
			artist, creditTitle, split = splitCreditTitle(title)
		}
		if untagged && split {
			tags.Artist = artist
			fillBlankTag(&tags.Title, creditTitle)
		}
		return !named
	}
	if !untagged {
		return true
	}
	folders := strings.Split(relative, string(filepath.Separator))
	_, discFolder := discNumberFromFolder(folders[len(folders)-1])
	if discFolder {
		folders = folders[:len(folders)-1]
	}
	// The album folder needs the artist's above it, disc folder or not.
	if len(folders) < 2 {
		return true
	}
	album, year := splitAlbumYear(folders[len(folders)-1])
	// A no-break space in the folder's name reads as a space, as in a tag.
	artist := plainSpaces.Replace(folders[len(folders)-2])
	unknown := unknownFolders[strings.ToLower(strings.TrimSpace(album))] || unknownFolders[strings.ToLower(strings.TrimSpace(artist))]
	if unknown {
		return true
	}
	tags.Album = album
	if year > 0 {
		fillBlankTag(&tags.Date, strconv.FormatInt(year, 10))
	}
	compilation := variousArtistsFolders[strings.ToLower(strings.TrimSpace(artist))]
	if !compilation {
		tags.Artist = artist
		return true
	}
	tags.AlbumArtist = variousArtists
	fillBlankTag(&tags.Compilation, "1")
	credit, creditTitle, split := splitCreditTitle(title)
	if split {
		tags.Artist = credit
		fillBlankTag(&tags.Title, creditTitle)
	}
	return true
}

func blankTag(value string) bool {
	return strings.TrimSpace(value) == ""
}

func fillBlankTag(tag *string, value string) {
	if blankTag(*tag) {
		*tag = value
	}
}

// Bundle folders of iTunes' interactive booklet; their .aif and .m4a files are
// interface sounds, not tracks.
const iTunesLPExtension = ".itlp"

// Folders OS, NAS and sync software keep beside the music: metadata, or trash
// and snapshots holding copies. A leading dot alone says nothing: an album may
// be named "...And Justice for All" or ".38 Special".
var systemFolders = map[string]bool{
	".trashes":                true,
	".trash":                  true,
	".fseventsd":              true,
	".spotlight-v100":         true,
	".temporaryitems":         true,
	".documentrevisions-v100": true,
	".appledouble":            true,
	"@eadir":                  true,
	".recycle":                true,
	"#recycle":                true,
	"@recycle":                true,
	"$recycle.bin":            true,
	".stversions":             true,
	".snapshots":              true,
	"lost+found":              true,
}

// Allows any folder under root except system folders, a removable disk's
// per-user trash and iTunes LP bundles. Walks and the watcher check every
// folder between root and a file, so only the last name is read.
func AllowDirectory(root, path string) bool {
	name := strings.ToLower(filepath.Base(path))
	system := systemFolders[name]
	if system {
		return false
	}
	uid, trashPrefix := strings.CutPrefix(name, ".trash-")
	userTrash := trashPrefix && uid != "" && strings.Trim(uid, "0123456789") == ""
	if userTrash {
		return false
	}
	bundle := strings.HasSuffix(name, iTunesLPExtension)
	return !bundle
}

// The ._ AppleDouble companion macOS writes beside files copied to a disk that
// cannot hold their metadata: it has the track's name but no audio.
func skipFile(path string) bool {
	return strings.HasPrefix(filepath.Base(path), "._")
}
