package music

import (
	"errors"
	"regexp"
	"strconv"
	"strings"

	"igloo/cmd/internal/scanner"
	spotifyapi "igloo/cmd/internal/spotify"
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

	for _, commaPart := range commaParts {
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
// features, "" when it features none. A bracketed clause ends at the bracket
// that closes it, counting brackets inside it ("A (feat. B (UK))"), and what
// follows it stays with the main part ("A (feat. B) & C" is "A & C" featuring
// B). A name the scanner knows to hold a separator is never split.
func splitFeatured(value string) (string, string) {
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
// a credit separator but name one act, so no rule splits them.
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
	"florence + the machine":       true,
	"of monsters and men":          true,
	"lambert, hendricks & ross":    true,
	"brooks & dunn":                true,
	"big & rich":                   true,
	"dan + shay":                   true,
}

func knownArtistName(value string) bool {
	return knownArtistNames[scanner.NormalizedScanCacheKey(value)]
}

// compoundCredits is parseCompoundArtistCredits of a credit's main part, with
// featured artists left off, and with each known name in it, whole or beside
// other credits ("Guest, Simon & Garfunkel"), kept as one credit.
func compoundCredits(artistTag string) compoundArtistCredits {
	main, _ := splitFeatured(artistTag)
	protected, names := protectKnownNames(strings.TrimSpace(main))
	credits := parseCompoundArtistCredits(protected)
	if len(names) == 0 {
		return credits
	}
	pairs := make([]string, 0, 2*len(names))
	for i, name := range names {
		pairs = append(pairs, knownNamePlaceholder(i), name)
	}
	restore := strings.NewReplacer(pairs...)
	for i := range credits.parts {
		credits.parts[i] = restore.Replace(credits.parts[i])
	}
	for i := range credits.occurrences {
		credits.occurrences[i] = restore.Replace(credits.occurrences[i])
	}
	return credits
}

// creditSeparatorPattern is what the compound rules split credits on.
var creditSeparatorPattern = regexp.MustCompile(`[ ]*,[ ]*|[ ]+&[ ]+`)

// protectKnownNames replaces each known name in value that spans credit
// separators, from separator to separator, with a placeholder no rule splits,
// longest first; names holds them in placeholder order.
func protectKnownNames(value string) (string, []string) {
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

	var protected strings.Builder
	var names []string
	written := 0
	for i := 0; i < len(starts); i++ {
		for j := len(starts) - 1; j > i; j-- {
			candidate := value[starts[i]:ends[j]]
			known := knownArtistName(candidate)
			if !known {
				continue
			}
			protected.WriteString(value[written:starts[i]])
			protected.WriteString(knownNamePlaceholder(len(names)))
			names = append(names, candidate)
			written = ends[j]
			i = j
			break
		}
	}
	protected.WriteString(value[written:])
	return protected.String(), names
}

func knownNamePlaceholder(index int) string {
	return "\x00" + strconv.Itoa(index) + "\x00"
}

func shouldSplitCompoundArtistCreditsLocally(credits compoundArtistCredits) bool {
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

func shouldSplitCompoundArtistCredits(err error) bool {
	matchErr, ok := errors.AsType[*spotifyapi.MatchError](err)
	if !ok {
		return false
	}

	return musicSpotifyReasonSplitsCompound(matchErr.Info.Reason)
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

// parseArtistSortCredits retains positions and repeated values. Ampersands
// delimit inverted names without treating their internal commas as credits.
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
	return nil
}
