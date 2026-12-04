package music

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"igloo/cmd/internal/scanner"
)

type compoundArtistCredits struct {
	parts        []string
	occurrences  []string
	hasComma     bool
	hasDuplicate bool
}

func parseCompoundArtistCredits(artistTag string) compoundArtistCredits {
	commaParts := commaCredits(artistTag, false)

	credits := compoundArtistCredits{
		hasComma: strings.Contains(artistTag, ","),
	}
	seen := make(map[string]struct{}, len(commaParts))

	for i, commaPart := range commaParts {
		// An Oxford comma leaves the last name its " & " ("A, B, & C"). A first
		// name that opens with one ("& Juliet Cast") keeps it.
		if i > 0 {
			commaPart = strings.TrimPrefix(commaPart, "& ")
		}
		ampersandParts := strings.SplitSeq(commaPart, " & ")
		for rawPart := range ampersandParts {
			part := strings.TrimSpace(rawPart)
			if part == "" {
				continue
			}

			credits.occurrences = append(credits.occurrences, part)
			cacheKey := scanner.NormalizedScanCacheKey(part)
			_, exists := seen[cacheKey]
			if exists {
				credits.hasDuplicate = true
				continue
			}

			seen[cacheKey] = struct{}{}
			credits.parts = append(credits.parts, part)
		}
	}

	return credits
}

// featuredPattern finds where an artist credit names its featured artists:
// "feat.", "ft." or "featuring" as a word of its own, bare or opening a
// bracket ("A feat. B", "A (ft. B)", "A [featuring B]"). "feat" without its
// period is a word of names such as Little Feat.
var featuredPattern = regexp.MustCompile(`(?i)(?:[ ]+[(\[]?|[(\[])[ ]*(?:featuring|feat\.|ft\.)[ ]+`)

// splitFeatured splits an artist credit into its main part and the artists it
// features, "" when it features none; the clauses of several markers are
// joined by " & ".
func splitFeatured(value string) (string, string) {
	main, clauses := featuredClauses(value)
	return main, strings.Join(clauses, " & ")
}

// featuredClauses splits an artist credit into its main part and the clause
// of artists each of its markers features, in the tag's order ("A (feat. B) &
// C (feat. D)" is "A & C" featuring B, then D). A bracketed clause ends at the
// bracket that closes it, counting brackets inside it ("A (feat. B (UK))"),
// and what follows it stays with the main part ("A (feat. B) & C" is "A & C"
// featuring B). A name the scanner knows to hold a separator is never split.
func featuredClauses(value string) (string, []string) {
	main := strings.TrimSpace(value)
	var clauses []string
	for {
		rest, featured := cutFeatured(main)
		if featured == "" {
			return main, clauses
		}
		// A bare marker takes the rest of the credit, which may hold a
		// bracketed clause of its own ("A feat. B (feat. C)").
		guest, inner := featuredClauses(featured)
		clauses = append(clauses, guest)
		clauses = append(clauses, inner...)
		main = rest
	}
}

// featuredCreditsMoved reports whether featuredClauses puts the credits of
// artistTag out of the tag's order, main credits first, as when main credits
// follow a clause ("A (feat. B), C" credits A, C, then B). Every name counts,
// a guest the main part repeats too: a sort tag shared out by position has a
// value for each, and an id list holds each artist once, at a place that
// cannot be told apart from where the repeat stands.
func featuredCreditsMoved(artistTag string) bool {
	main, clauses := featuredClauses(artistTag)
	if len(clauses) == 0 {
		return false
	}
	names := compoundCredits(main, nil).occurrences
	for _, clause := range clauses {
		names = append(names, compoundCredits(clause, nil).occurrences...)
	}
	return !inTagOrder(artistTag, names)
}

// inTagOrder reports whether names appear in tag one after another, in their
// order, ignoring case. The markers are masked first, so a name is never
// found inside one ("Ring" in "featuring").
func inTagOrder(tag string, names []string) bool {
	rest := featuredPattern.ReplaceAllStringFunc(strings.ToLower(tag), func(marker string) string {
		return strings.Repeat("\x00", len(marker))
	})
	for _, name := range names {
		lower := strings.ToLower(name)
		i := strings.Index(rest, lower)
		if i < 0 {
			return false
		}
		rest = rest[i+len(lower):]
	}
	return true
}

// cutFeatured splits off the first marker's clause of value: the main part
// with what followed the clause, and the clause, "" when there is none.
func cutFeatured(value string) (string, string) {
	value = strings.TrimSpace(value)
	if knownArtistName(value) {
		return value, ""
	}
	location := featuredPattern.FindStringIndex(value)
	if location == nil {
		return value, ""
	}
	main := strings.TrimSpace(value[:location[0]])
	featured := value[location[1]:]
	// A credit that opens with a marker names no main artist.
	if main == "" {
		return value, ""
	}
	marker := strings.TrimSpace(value[location[0]:location[1]])
	opener := marker[0]
	var closer byte
	switch opener {
	case '(':
		closer = ')'
	case '[':
		closer = ']'
	}
	bracketed := closer != 0
	if bracketed {
		end := closingBracket(featured, opener, closer)
		rest := strings.TrimSpace(featured[end:])
		rest = strings.TrimSpace(strings.TrimPrefix(rest, string(closer)))
		featured = featured[:end]
		listed := strings.HasPrefix(rest, ",")
		if listed {
			main += rest
		} else if rest != "" {
			main += " " + rest
		}
	}
	featured = strings.TrimSpace(featured)
	if main == "" || featured == "" {
		return value, ""
	}
	return main, featured
}

// closingBracket is the index in text of the closer that ends a clause its
// opener began before text, or len(text) when none does.
func closingBracket(text string, opener, closer byte) int {
	depth := 0
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case opener:
			depth++
		case closer:
			if depth == 0 {
				return i
			}
			depth--
		}
	}
	return len(text)
}

// knownArtistNames are names, as NormalizedScanCacheKey keys them, that hold
// a credit separator ("," or " & ") but name one act, so no rule splits them.
var knownArtistNames = map[string]bool{
	"earth, wind & fire":           true,
	"simon & garfunkel":            true,
	"crosby, stills & nash":        true,
	"crosby, stills, nash & young": true,
	"emerson, lake & palmer":       true,
	"blood, sweat & tears":         true,
	"peter, paul and mary":         true,
	"tyler, the creator":           true,
	"hall & oates":                 true,
	"daryl hall & john oates":      true,
	"sam & dave":                   true,
	"ike & tina turner":            true,
	"kool & the gang":              true,
	"mumford & sons":               true,
	"lambert, hendricks & ross":    true,
	"brooks & dunn":                true,
	"big & rich":                   true,
	// Duos named after a member who also records alone: on that member's
	// album the album artist rule would split them.
	"sonny & cher":                     true,
	"eric b. & rakim":                  true,
	"dj jazzy jeff & the fresh prince": true,
}

func knownArtistName(value string) bool {
	return knownArtistNames[scanner.NormalizedScanCacheKey(value)]
}

// compoundCredits is parseCompoundArtistCredits of one credit text, a main
// part or the artists it features as splitFeatured separated them, with each
// known name in it, whole or beside other credits ("Guest, Simon &
// Garfunkel"), kept as one credit. Each of anchors, the track's own names
// (newCreditAnchors), is kept whole too, so an album artist that holds a
// separator ("Tom Petty & The Heartbreakers") stays one credit beside its
// guests.
func compoundCredits(credit string, anchors creditAnchors) compoundArtistCredits {
	return protectedCredits(credit, anchors, false)
}

// creditsWithCompanions is compoundCredits for a credit being resolved: a
// leader's own group (companionCredit) stays with the name " & " joins it to,
// so the comma rule reads "Duke Ellington & His Orchestra, Ella Fitzgerald" as
// two names. What asks whether a text reads as several names (a single
// ARTISTS value, a lone credit beside one id) keeps compoundCredits.
func creditsWithCompanions(credit string, anchors creditAnchors) compoundArtistCredits {
	return protectedCredits(credit, anchors, true)
}

func protectedCredits(credit string, anchors creditAnchors, companions bool) compoundArtistCredits {
	protected, names := protectKnownNames(strings.TrimSpace(credit), anchors, companions)
	credits := parseCompoundArtistCredits(protected)
	if len(names) == 0 {
		return credits
	}
	pairs := make([]string, 0, 2*len(names))
	for i, name := range names {
		pairs = append(pairs, knownNamePlaceholder(i), name)
	}
	restore := strings.NewReplacer(pairs...)
	for i := range credits.occurrences {
		credits.occurrences[i] = restore.Replace(credits.occurrences[i])
	}
	// Each occurrence of a known name got a placeholder of its own, so the
	// parts and their duplicates are found again from the restored names.
	credits.parts, credits.hasDuplicate = nil, false
	seen := make(map[string]bool, len(credits.occurrences))
	for _, occurrence := range credits.occurrences {
		key := scanner.NormalizedScanCacheKey(occurrence)
		if seen[key] {
			credits.hasDuplicate = true
			continue
		}
		seen[key] = true
		credits.parts = append(credits.parts, occurrence)
	}
	return credits
}

// creditSeparatorPattern is what the compound rules split credits on.
// An Oxford comma's ", &" is one separator.
var creditSeparatorPattern = regexp.MustCompile(`[ ]*,[ ]*(?:&[ ]+)?|[ ]+&[ ]+`)

// protectKnownNames replaces each known name in value that spans credit
// separators, from separator to separator, with a placeholder no rule splits,
// longest first; names holds them in placeholder order. Each of anchors counts
// as a known name. With companions, a name, known or not, also takes each
// companionCredit that " & " joins to it, unless the companion is an anchor
// or opens a known name: "The Band" beside "Bob Dylan" is an artist on The
// Band's own album.
func protectKnownNames(value string, anchors creditAnchors, companions bool) (string, []string) {
	separators := creditSeparatorPattern.FindAllStringIndex(value, -1)
	if len(separators) == 0 {
		return value, nil
	}
	starts := []int{0}
	ends := make([]int, 0, len(separators)+1)
	for _, separator := range separators {
		ends = append(ends, separator[0])
		starts = append(starts, separator[1])
	}
	ends = append(ends, len(value))

	// knownEnd is the last segment of the longest known name that starts at
	// segment i and spans a separator, i when none does.
	knownEnd := func(i int) int {
		for j := len(starts) - 1; j > i; j-- {
			candidate := value[starts[i]:ends[j]]
			known := knownArtistName(candidate) || anchors.has(candidate)
			if known {
				return j
			}
		}
		return i
	}

	var protected strings.Builder
	var names []string
	written := 0
	for i := 0; i < len(starts); i++ {
		last := knownEnd(i)
		name := value[starts[i]:ends[last]]
		for companions && last+1 < len(starts) {
			next := last + 1
			separator := value[ends[last]:starts[next]]
			part := value[starts[next]:ends[next]]
			// A plain comma joins nothing ("Willie Nelson, Family"); an Oxford
			// comma's ", &" is a separator like " & ", and the group takes " & "
			// ("Tony Bennett, Lady Gaga, & Friends" credits "Lady Gaga & Friends").
			oxford := strings.Contains(separator, ",") && strings.Contains(separator, "&")
			joined := name != "" && (oxford || !strings.Contains(separator, ","))
			artist := anchors.has(part) || knownEnd(next) > next
			companion := joined && !artist && companionCredit(part)
			if !companion {
				break
			}
			if oxford {
				separator = " & "
			}
			name += separator + part
			last = next
		}
		if last == i {
			continue
		}
		protected.WriteString(value[written:starts[i]])
		protected.WriteString(knownNamePlaceholder(len(names)))
		names = append(names, name)
		written = ends[last]
		i = last
	}
	protected.WriteString(value[written:])
	return protected.String(), names
}

func knownNamePlaceholder(index int) string {
	return "\x00" + strconv.Itoa(index) + "\x00"
}

// creditAnchors are the names, as NormalizedScanCacheKey keys them, a track's
// own tags vouch for as artists: they are kept whole (compoundCredits) and
// split a credit that names one of them beside others (anchoredSplit).
type creditAnchors []string

// newCreditAnchors gives a track's anchors: its album artist, each of its
// artists when the compound rule splits it ("Tony Bennett, Lady Gaga" names
// two), and lead, the single ARTISTS value, when it holds a separator ("Duke
// Ellington & The Washingtonians"), which names one artist. A lead the
// compound rule splits is a list a tagger joined, and anchors nothing.
func newCreditAnchors(albumArtist, lead string) creditAnchors {
	var anchors creditAnchors
	add := func(name string) {
		key := scanner.NormalizedScanCacheKey(name)
		added := anchors.hasKey(key)
		if key != "" && !added {
			anchors = append(anchors, key)
		}
	}
	albumArtist = strings.TrimSpace(albumArtist)
	if albumArtist != "" {
		credits := creditsWithCompanions(albumArtist, nil)
		split := shouldSplitCompoundArtistCredits(credits)
		if split {
			for _, part := range credits.parts {
				add(part)
			}
		} else {
			add(albumArtist)
		}
	}
	leadCredits := compoundCredits(lead, nil)
	separated := len(leadCredits.parts) >= 2
	listed := shouldSplitCompoundArtistCredits(leadCredits)
	if separated && !listed {
		add(lead)
	}
	return anchors
}

func (anchors creditAnchors) has(name string) bool {
	return len(anchors) > 0 && anchors.hasKey(scanner.NormalizedScanCacheKey(name))
}

func (anchors creditAnchors) hasKey(key string) bool {
	return slices.Contains(anchors, key)
}

// anchoredSplit reports whether credits, the compound credits of value, split
// because one of them is an anchor: a guest on the artist's own album
// ("Anitta & Shakira" on Anitta's album) is two artists, whatever the
// compound rule says. A credit that is an anchor itself ("Brooks & Dunn" on
// Brooks & Dunn's album) stays whole, and so does one whose other name is the
// anchor's own band ("Duke Ellington & His Orchestra", companionCredit).
func anchoredSplit(credits compoundArtistCredits, value string, anchors creditAnchors) bool {
	whole := anchors.has(value)
	if len(anchors) == 0 || len(credits.parts) < 2 || whole {
		return false
	}
	anchored := false
	for _, part := range credits.parts {
		anchor := anchors.has(part)
		if anchor {
			anchored = true
			continue
		}
		companion := companionCredit(part)
		if companion {
			return false
		}
	}
	return anchored
}

// companionNouns are the words that name a leader's own group and no artist
// apart from the leader.
var companionNouns = map[string]bool{
	"friends":   true,
	"family":    true,
	"orchestra": true,
	"band":      true,
	"company":   true,
	"co.":       true,
	"ensemble":  true,
	"chorus":    true,
	"choir":     true,
	"group":     true,
	"cast":      true,
	"crew":      true,
	"guests":    true,
	"others":    true,
	"singers":   true,
	"strings":   true,
	"trio":      true,
	"quartet":   true,
	"quintet":   true,
	"sextet":    true,
}

// companionCredit reports a name that is no artist apart from the one it
// follows: a leader's "His Orchestra", "Her Band" or "Their Friends", or one
// of companionNouns alone or after "The" ("Family", "The Orchestra"). Split
// off, every leader's would become one shared artist.
func companionCredit(part string) bool {
	words := strings.Fields(strings.ToLower(part))
	if len(words) == 0 {
		return false
	}
	first := words[0]
	possessive := first == "his" || first == "her" || first == "their"
	if possessive {
		return len(words) > 1
	}
	if first == "the" {
		words = words[1:]
	}
	return len(words) == 1 && companionNouns[words[0]]
}

// wordsWithin reports whether every word of value, its runs of letters and
// digits, is a word of of, ignoring case and order: "Hall, Daryl & Oates,
// John" is within "Daryl Hall & John Oates".
func wordsWithin(value, of string) bool {
	known := make(map[string]bool)
	for _, word := range nameWords(of) {
		known[word] = true
	}
	for _, word := range nameWords(value) {
		if !known[word] {
			return false
		}
	}
	return true
}

// sharesWord reports whether value and of have a word, a run of letters and
// digits, in common, ignoring case.
func sharesWord(value, of string) bool {
	words := nameWords(of)
	for _, word := range nameWords(value) {
		if slices.Contains(words, word) {
			return true
		}
	}
	return false
}

func nameWords(value string) []string {
	return strings.FieldsFunc(strings.ToLower(value), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

func shouldSplitCompoundArtistCredits(credits compoundArtistCredits) bool {
	if len(credits.parts) < 2 || !credits.hasComma {
		return false
	}

	if credits.hasDuplicate {
		return true
	}

	for _, part := range credits.parts {
		words := strings.Fields(part)
		if len(words) < 2 {
			return false
		}
	}

	return true
}

// commaCredits splits value on commas, attaching a name suffix to the credit
// before it, so "Leslie Odom, Jr." stays whole, also when " & " follows the
// suffix ("Leslie Odom, Jr. & Lin-Manuel Miranda"). keepEmpty retains empty
// positions, which sort credits need.
func commaCredits(value string, keepEmpty bool) []string {
	parts := []string{}
	for raw := range strings.SplitSeq(value, ",") {
		part := strings.TrimSpace(raw)
		if part == "" && !keepEmpty {
			continue
		}
		suffix, rest, _ := strings.Cut(part, " & ")
		suffix = strings.TrimSpace(suffix)
		if isArtistSuffix(suffix) && len(parts) > 0 {
			parts[len(parts)-1] += ", " + suffix
			part = strings.TrimSpace(rest)
			if part == "" {
				continue
			}
		}
		parts = append(parts, part)
	}
	return parts
}

func isArtistSuffix(value string) bool {
	suffix := strings.ToLower(strings.TrimSuffix(value, "."))

	switch suffix {
	case "jr", "sr", "ii", "iii", "iv":
		return true
	case "v", "vi":
		return strings.HasSuffix(value, ".")
	default:
		return false
	}
}

// oxfordCommaPattern is an Oxford comma's ", &" before the last of a list.
var oxfordCommaPattern = regexp.MustCompile(`[ ]*,[ ]*&[ ]+`)

// parseArtistSortCredits retains positions and repeated values. Ampersands
// delimit inverted names without treating their internal commas as credits.
// When neither reading gives count values, an Oxford comma's ", &" is read as
// one separator ("A, B, & C"), so it leaves no empty position.
func parseArtistSortCredits(value string, count int) []string {
	parts := strings.Split(" "+value+" ", " & ")
	if len(parts) == count {
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		return parts
	}

	commaParts := commaCredits(value, true)
	parts = nil
	for _, part := range commaParts {
		for credit := range strings.SplitSeq(" "+part+" ", " & ") {
			parts = append(parts, strings.TrimSpace(credit))
		}
	}
	if len(parts) == count {
		return parts
	}
	plain := oxfordCommaPattern.ReplaceAllString(value, ", ")
	if plain == value {
		return nil
	}
	return parseArtistSortCredits(plain, count)
}
