// Package musicmatch scores a catalog's album candidates against an album of
// the library, so a lookup takes the best-agreeing edition rather than the
// first result. It knows no provider: a lookup maps its results onto
// Candidate.
package musicmatch

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

const VariousArtistsID = "89ad4ac3-39f7-470e-963a-56509c546377"

type Album struct {
	Title     string
	Artist    string
	ArtistIDs []string
	// Tracks: TracksAtLeast marks a count of files present, which may be fewer
	// than the album has; scoring does not read it.
	Tracks        int
	TracksAtLeast bool
	Year          int
}

type Candidate struct {
	ID     string
	Title  string
	Artist string
	// The credit with each artist's own name, where the catalog tells it from
	// the credited one; blank when it gives none.
	ArtistName string
	ArtistIDs  []string
	Tracks     int
	Year       int
	Official   bool
	// Lower case, as rate compares them: album, single, ep, broadcast or other;
	// secondary types such as live, soundtrack, compilation or remix.
	Type           string
	SecondaryTypes []string
	Relevance      int
	Group          string
}

type Title struct {
	Core       string
	Single     bool
	Live       bool
	Soundtrack bool
}

var (
	singleSuffix    = regexp.MustCompile(`(?i)\s+-\s+(single|ep)$`)
	bonusSuffix     = regexp.MustCompile(`\s*(\[\+[^\]]*\]|\s\+\s+["“].*)$`)
	trailingBracket = regexp.MustCompile(`\s*(\(([^()]*)\)|\[([^\[\]]*)\])\s*$`)
	// versionName ("(Taylor's Version)") is a different album, never stripped.
	versionName = regexp.MustCompile(`(?i)^\S+['’]s\s+version$`)
	featured    = regexp.MustCompile(`(?i)^(feat\.?|ft\.?|featuring|with)\s`)
	edition     = regexp.MustCompile(`(?i)\b(deluxe|edition|edición|edição|version|versión|remaster(ed)?|expanded|bonus|anniversary|aniversario|special|collector'?s?|reissue)\b`)
	live        = regexp.MustCompile(`(?i)^(live|en vivo|ao vivo|en directo|en concierto)\b|\blive\b`)
	soundtrack  = regexp.MustCompile(`(?i)\b(soundtrack|cast recording|original .*cast|motion picture|music from|from the (motion picture|film|series|musical))\b`)
	fromNote    = regexp.MustCompile(`(?i)^from\s`)
)

func ParseTitle(title string) Title {
	parsed := Title{}
	core := bonusSuffix.ReplaceAllString(strings.TrimSpace(title), "")
	if singleSuffix.MatchString(core) {
		parsed.Single = true
		core = singleSuffix.ReplaceAllString(core, "")
	}
	for {
		match := trailingBracket.FindStringSubmatchIndex(core)
		if match == nil || match[0] == 0 {
			break
		}
		innerStart, innerEnd := match[4], match[5]
		if innerStart < 0 {
			innerStart, innerEnd = match[6], match[7]
		}
		inner := strings.TrimSpace(core[innerStart:innerEnd])
		stripped := true
		switch {
		case versionName.MatchString(inner):
			stripped = false
		case soundtrack.MatchString(inner):
			parsed.Soundtrack = true
		case live.MatchString(inner):
			parsed.Live = true
		case featured.MatchString(inner), edition.MatchString(inner), fromNote.MatchString(inner):
		default:
			stripped = false
		}
		if !stripped {
			break
		}
		core = strings.TrimSpace(core[:match[0]])
		if singleSuffix.MatchString(core) {
			parsed.Single = true
			core = singleSuffix.ReplaceAllString(core, "")
		}
	}
	parsed.Core = core
	return parsed
}

var artistSeparators = []string{": ", " - ", " – ", " — "}

// WithoutArtist strips the album artist's name a store writes before or after
// the core ("MTV Unplugged: Katy Perry (Live)"), keeping the notes after it.
// ok is false when the title lacks the name or holds nothing else.
func WithoutArtist(title, artist string) (string, bool) {
	name := Key(artist)
	if name == "" {
		return "", false
	}
	trimmed := strings.TrimSpace(title)
	core := ParseTitle(trimmed).Core
	notes := trimmed[len(core):]
	for _, separator := range artistSeparators {
		before, after, found := strings.Cut(core, separator)
		leads := found && Key(before) == name && Key(after) != ""
		if leads {
			return strings.TrimSpace(after) + notes, true
		}
		at := strings.LastIndex(core, separator)
		if at < 0 {
			continue
		}
		rest, last := core[:at], core[at+len(separator):]
		closes := Key(last) == name && Key(rest) != ""
		if closes {
			return strings.TrimSpace(rest) + notes, true
		}
	}
	return "", false
}

func Key(text string) string {
	var key strings.Builder
	for _, r := range norm.NFKD.String(text) {
		switch {
		case unicode.Is(unicode.Mn, r):
		case r == '&' || r == '+':
			key.WriteString("and")
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			key.WriteRune(unicode.ToLower(r))
		}
	}
	return key.String()
}

func IsVariousArtists(artist string) bool {
	key := Key(artist)
	return key == "" || key == "variousartists"
}

func Score(album Album, candidate Candidate) (int, bool) {
	local, remote := ParseTitle(album.Title), ParseTitle(candidate.Title)
	if !titlesAgree(album.Title, local, candidate.Title, remote) {
		return 0, false
	}
	idsAgree := sharesID(album.ArtistIDs, candidate.ArtistIDs)
	if !idsAgree && !artistsAgree(album.Artist, candidate) {
		return 0, false
	}
	return rate(album, local, candidate, idsAgree), true
}

// titlesAgree compares cores or whole titles: a catalog may write as a
// subtitle what another brackets, and only the bracket is cut from a core.
func titlesAgree(title string, local Title, candidateTitle string, remote Title) bool {
	core := Key(local.Core)
	if core != "" && core == Key(remote.Core) {
		return true
	}
	whole := Key(title)
	return whole != "" && whole == Key(candidateTitle)
}

func rate(album Album, local Title, candidate Candidate, idsAgree bool) int {
	score := 50
	if idsAgree {
		score += 10
	}
	if album.Tracks > 0 && candidate.Tracks > 0 {
		switch diff := abs(album.Tracks - candidate.Tracks); diff {
		case 0:
			score += 25
		case 1:
			score += 12
		case 2:
			score += 6
		default:
			score -= min(15, diff)
		}
	}
	if album.Year > 0 && candidate.Year > 0 {
		switch abs(album.Year - candidate.Year) {
		case 0:
			score += 8
		case 1:
			score += 4
		}
	}
	if candidate.Official {
		score += 5
	}
	short := candidate.Type == "single" || candidate.Type == "ep"
	switch {
	case local.Single && short, !local.Single && candidate.Type == "album":
		score += 5
	case !local.Single && short:
		score -= 5
	}
	score += agreement(local.Live, slices.Contains(candidate.SecondaryTypes, "live"))
	score += agreement(local.Soundtrack, slices.Contains(candidate.SecondaryTypes, "soundtrack"))
	for _, unwanted := range []string{"remix", "dj-mix", "mixtape/street", "demo"} {
		if slices.Contains(candidate.SecondaryTypes, unwanted) {
			score -= 10
		}
	}
	return score
}

// agreement rewards a shared note, penalizes one only the candidate carries,
// and ignores one only the album carries (catalogs often omit it).
func agreement(local, remote bool) int {
	switch {
	case local && remote:
		return 5
	case remote:
		return -5
	}
	return 0
}

func Best(album Album, candidates []Candidate) (Candidate, int, bool) {
	return best(album, candidates, Score)
}

// Closest assumes candidates are already known to be the album, so titles and
// artists are not checked.
func Closest(album Album, candidates []Candidate) (Candidate, int, bool) {
	local := ParseTitle(album.Title)
	return best(album, candidates, func(album Album, candidate Candidate) (int, bool) {
		return rate(album, local, candidate, sharesID(album.ArtistIDs, candidate.ArtistIDs)), true
	})
}

func best(album Album, candidates []Candidate, score func(Album, Candidate) (int, bool)) (Candidate, int, bool) {
	var top Candidate
	topScore, found := 0, false
	for _, candidate := range candidates {
		points, ok := score(album, candidate)
		if !ok {
			continue
		}
		better := !found || points > topScore || (points == topScore && breaksTie(candidate, top))
		if better {
			top, topScore, found = candidate, points, true
		}
	}
	return top, topScore, found
}

func breaksTie(a, b Candidate) bool {
	if a.Relevance != b.Relevance {
		return a.Relevance > b.Relevance
	}
	yearA, yearB := a.Year, b.Year
	if yearA != yearB && yearA > 0 && yearB > 0 {
		return yearA < yearB
	}
	if (yearA > 0) != (yearB > 0) {
		return yearA > 0
	}
	return cmp.Less(a.ID, b.ID)
}

// artistsAgree: a compilation's credit must be Various Artists; any other
// credit must contain the album artist or be contained in it, as released or
// by the artists' own names ("Lady A" vs "Lady Antebellum").
func artistsAgree(artist string, candidate Candidate) bool {
	remote := Key(candidate.Artist)
	if IsVariousArtists(artist) {
		return remote == "variousartists" || slices.Contains(candidate.ArtistIDs, VariousArtistsID)
	}
	local := Key(artist)
	credited := namesAgree(local, remote)
	if credited {
		return true
	}
	return namesAgree(local, Key(candidate.ArtistName))
}

func namesAgree(local, remote string) bool {
	if local == remote {
		return true
	}
	shorter := min(len(local), len(remote))
	return shorter >= 3 && (strings.Contains(remote, local) || strings.Contains(local, remote))
}

func sharesID(local, remote []string) bool {
	for _, id := range local {
		if id != "" && slices.Contains(remote, id) {
			return true
		}
	}
	return false
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
