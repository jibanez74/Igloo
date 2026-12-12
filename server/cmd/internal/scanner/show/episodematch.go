package show

import (
	"maps"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"igloo/cmd/internal/tmdb"

	"golang.org/x/text/unicode/norm"
)

// A local episode keeps its own season and number whatever TMDB episode it
// takes its metadata from. title is what its file name carries, or "".
type localEpisode struct {
	id             int64
	season, number int
	title          string
}

type episodeMatch struct {
	remote tmdb.TVEpisode
	// part is the local part number the stored name keeps when the files
	// split an episode TMDB lists whole; zero otherwise.
	part int
	// numbered marks a match made by the number alone, not by a title.
	numbered bool
}

var partMarker = regexp.MustCompile(`(?:[\s,:;(\-]+(?:part|pt)\.?\s*(\d{1,2}|[ivx]+|one|two|three|four|five|six|seven|eight|nine|ten)\)?|[\s,:;\-]*\((\d{1,2})\))[\s.!?]*$`)
var partNumbers = map[string]int{
	"i": 1, "ii": 2, "iii": 3, "iv": 4, "v": 5, "vi": 6, "vii": 7, "viii": 8, "ix": 9, "x": 10,
	"one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10,
}
var apostrophes = strings.NewReplacer("’", "'", "‘", "'")
var leadingArticle = regexp.MustCompile(`^(?:the|an|a)\s+`)

// TMDB and TheTVDB name an episode nobody titled yet "Episode N" or "TBA", so
// the same text on two episodes says nothing about which one a file is.
var placeholderKey = regexp.MustCompile(`^(?:episode\d+|tba|tbd)$`)

// titleKey reduces an episode title to the letters and digits that identify
// it, so case, accents, punctuation, spacing and a leading article do not
// matter, and splits a trailing part marker ("(2)", "Part Two", "Pt. II") off
// into its number. A title that is only a part marker keeps it in the key,
// and a placeholder ("Episode 5", "TBA") has no key.
func titleKey(title string) (string, int) {
	text := apostrophes.Replace(strings.ToLower(norm.NFD.String(title)))
	// "Ross's" and "Ross'" are one spelling.
	text = strings.ReplaceAll(text, "s's", "s")
	text = strings.TrimSpace(strings.ReplaceAll(text, "&", " and "))
	part := 0
	marker := partMarker.FindStringSubmatchIndex(text)
	if marker != nil {
		group := 2
		if marker[group] < 0 {
			group = 4
		}
		value := text[marker[group]:marker[group+1]]
		number, named := partNumbers[value]
		if !named {
			number, _ = strconv.Atoi(value)
		}
		titled := strings.TrimSpace(text[:marker[0]]) != ""
		if number > 0 && titled {
			part = number
			text = text[:marker[0]]
		}
	}
	text = leadingArticle.ReplaceAllString(text, "")
	var key strings.Builder
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			key.WriteRune(r)
		}
	}
	if placeholderKey.MatchString(key.String()) {
		return "", 0
	}
	return key.String(), part
}

// episodeCatalog is the TMDB episodes of one show that a scan has fetched.
type episodeCatalog struct {
	episodes []tmdb.TVEpisode
	keys     []string
	parts    []int
	byTitle  map[string][]int
	byNumber map[[2]int]int
}

func newEpisodeCatalog(seasons []*tmdb.TVSeason) *episodeCatalog {
	catalog := &episodeCatalog{byTitle: make(map[string][]int), byNumber: make(map[[2]int]int)}
	for _, season := range seasons {
		// A season TMDB does not list is held as nil.
		if season == nil {
			continue
		}
		for _, episode := range season.Episodes {
			index := len(catalog.episodes)
			key, part := titleKey(episode.Name)
			catalog.episodes = append(catalog.episodes, episode)
			catalog.keys = append(catalog.keys, key)
			catalog.parts = append(catalog.parts, part)
			catalog.byNumber[[2]int{episode.SeasonNumber, episode.EpisodeNumber}] = index
			if key != "" {
				catalog.byTitle[key] = append(catalog.byTitle[key], index)
			}
		}
	}
	return catalog
}

// titled finds the TMDB episode a local title names. The episode under the
// local number wins when the title agrees with it, so the answer does not
// depend on which other seasons are loaded. Then an exact title wins. Failing
// that, a title that differs only in one side carrying a part marker matches:
// TMDB lists whole an episode the files split, or labels a part the file does
// not. Several candidates settle on the local season, then the local number.
// ambiguous reports a title that fits more than one episode.
func (c *episodeCatalog) titled(local localEpisode) (match episodeMatch, found, ambiguous bool) {
	key, part := titleKey(local.title)
	candidates := c.byTitle[key]
	if key == "" || len(candidates) == 0 {
		return match, false, false
	}
	if c.agrees(local) {
		candidates = []int{c.byNumber[[2]int{local.season, local.number}]}
	}
	var exact, loose []int
	for _, index := range candidates {
		remotePart := c.parts[index]
		onePart := (remotePart == 0) != (part == 0)
		switch {
		case remotePart == part:
			exact = append(exact, index)
		case onePart:
			loose = append(loose, index)
		}
	}
	chosen := exact
	if len(chosen) == 0 {
		chosen = loose
	}
	if len(chosen) == 0 {
		return match, false, false
	}
	index, settled := c.settle(local, chosen)
	if !settled {
		return match, false, true
	}
	match.remote = c.episodes[index]
	if c.parts[index] == 0 {
		match.part = part
	}
	return match, true, false
}

func (c *episodeCatalog) settle(local localEpisode, candidates []int) (int, bool) {
	if len(candidates) == 1 {
		return candidates[0], true
	}
	var sameSeason []int
	for _, index := range candidates {
		if c.episodes[index].SeasonNumber == local.season {
			sameSeason = append(sameSeason, index)
		}
	}
	if len(sameSeason) == 1 {
		return sameSeason[0], true
	}
	for _, index := range sameSeason {
		if c.episodes[index].EpisodeNumber == local.number {
			return index, true
		}
	}
	return 0, false
}

// agrees reports whether the TMDB episode under the local season and number
// is the one the local title names, which settles the episode without the
// rest of the show. Part markers may differ only by one side having none.
func (c *episodeCatalog) agrees(local localEpisode) bool {
	index, listed := c.byNumber[[2]int{local.season, local.number}]
	if !listed {
		return false
	}
	key, part := titleKey(local.title)
	remotePart := c.parts[index]
	sameParts := part == remotePart || part == 0 || remotePart == 0
	return key != "" && key == c.keys[index] && sameParts
}

// matchEpisodes pairs local episodes with TMDB episodes. Titles are settled
// for every episode first; an episode whose title names nothing then takes
// the TMDB episode under its own season and number, unless another local
// episode holds it or it is a special. claims maps TMDB episode ids to the
// local episodes that already hold them. reserved holds the title keys of
// unmatched local episodes this pass does not place: a number never takes an
// episode one of those titles carries. An episode missing from the result has
// no match.
func matchEpisodes(locals []localEpisode, catalog *episodeCatalog, claims map[int]int64, reserved map[string]bool) map[int64]episodeMatch {
	matches := make(map[int64]episodeMatch, len(locals))
	holders := maps.Clone(claims)
	if holders == nil {
		holders = make(map[int]int64)
	}
	var numbered []localEpisode
	for _, local := range locals {
		match, found, ambiguous := catalog.titled(local)
		if ambiguous {
			continue
		}
		if !found {
			// Every catalog numbers specials its own way, so a special whose
			// title names nothing is not guessed from its number.
			key, _ := titleKey(local.title)
			guessable := local.season != 0 || key == ""
			if guessable {
				numbered = append(numbered, local)
			}
			continue
		}
		matches[local.id] = match
		_, held := holders[match.remote.ID]
		if !held {
			holders[match.remote.ID] = local.id
		}
	}
	for _, local := range numbered {
		index, listed := catalog.byNumber[[2]int{local.season, local.number}]
		if !listed {
			continue
		}
		remote := catalog.episodes[index]
		holder, held := holders[remote.ID]
		taken := held && holder != local.id
		if taken || reserved[catalog.keys[index]] {
			continue
		}
		matches[local.id] = episodeMatch{remote: remote, numbered: true}
		holders[remote.ID] = local.id
	}
	return matches
}
