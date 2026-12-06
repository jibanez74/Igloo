package music

import (
	"regexp"
	"strconv"
	"strings"

	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/scanner"
)

type trackTags struct {
	// Two or more ARTISTS values are credits. ffprobe keeps only the first value
	// of an ID3 or MP4 multi-value tag, so a lone value says nothing about the
	// credits; it is kept as soleArtist, whose id is the list's first.
	artists                                []string
	soleArtist                             string
	recordingID, releaseID, releaseGroupID string
	// artistIDs and albumArtistIDs are in credit order, or nil when any entry
	// is not a MusicBrainz id, since one bad entry shifts every position.
	artistIDs, albumArtistIDs []string
	isrc, label               string
	compilation               bool
	trackTotal                int64
}

var musicBrainzIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

const multiValueSeparator = ";"

func readTrackTags(tags ffprobe.FormatTags) trackTags {
	read := trackTags{
		recordingID:    musicBrainzID(tags.MusicBrainzRecordingID),
		releaseID:      musicBrainzID(tags.MusicBrainzReleaseID),
		releaseGroupID: musicBrainzID(tags.MusicBrainzReleaseGroupID),
		artistIDs:      musicBrainzIDs(tags.MusicBrainzArtistID),
		albumArtistIDs: musicBrainzIDs(tags.MusicBrainzAlbumArtistID),
		isrc:           strings.ToUpper(strings.TrimSpace(tags.ISRC)),
		label:          strings.TrimSpace(tags.Label),
		compilation:    tagIsTrue(tags.Compilation),
	}

	artists, gap := splitMultiValue(tags.Artists)
	read.artists, read.soleArtist = artistsList(artists)
	// The usable names still credit the track, but an id list no longer
	// lines up with credits that skipped a blank slot.
	listed := len(read.artists) > 0
	if listed && gap {
		read.artistIDs = nil
	}

	return read
}

func artistsList(names []string) ([]string, string) {
	switch len(names) {
	case 0:
		return nil, ""
	case 1:
		return nil, names[0]
	default:
		return names, ""
	}
}

// Returns the tags' artist ids when they line up with the credits by position.
// A single ARTISTS value naming an artist other than the first credit says the
// ids follow another order. ffprobe cuts an ID3 or MP4 list to its first id (a
// Vorbis list stays whole), so there one id beside one credit that reads as
// several names ("A & B") may be only the first artist's.
func pairableArtistIDs(tags trackTags, container, artistTag string, credits []resolvedMusician) []string {
	aligned := len(tags.artistIDs) == len(credits) && len(credits) > 0
	if !aligned {
		return nil
	}
	// The ids follow the tag's order; credits read from the artist tag put a
	// featured clause after every main credit, so they pair only when that
	// keeps the tag's order.
	if len(tags.artists) == 0 && featuredCreditsMoved(artistTag) {
		return nil
	}
	name := credits[0].name
	other := tags.soleArtist != "" && !soleArtistLeads(tags.soleArtist, container, credits)
	if other {
		return nil
	}
	lone := len(credits) == 1
	if !lone {
		return tags.artistIDs
	}
	cut := !vorbisCommentContainers[container]
	compound := len(compoundCredits(name, nil).parts) >= 2
	if cut && compound {
		return nil
	}
	return tags.artistIDs
}

// A single ARTISTS value naming the first credit, or, outside Vorbis comments,
// every credit joined with '/' as ID3v2.3 taggers (Picard) do. Never split on
// '/' itself: names like AC/DC hold one.
func soleArtistLeads(sole, container string, credits []resolvedMusician) bool {
	if scanner.NormalizedScanCacheKey(sole) == scanner.NormalizedScanCacheKey(credits[0].name) {
		return true
	}
	if vorbisCommentContainers[container] || len(credits) < 2 {
		return false
	}
	names := make([]string, len(credits))
	for i, credit := range credits {
		names[i] = credit.name
	}
	return slashListKey(sole) == slashListKey(strings.Join(names, "/"))
}

func slashListKey(value string) string {
	parts := strings.Split(value, "/")
	for i, part := range parts {
		parts[i] = scanner.NormalizedScanCacheKey(part)
	}
	return strings.Join(parts, "/")
}

func musicBrainzID(value string) string {
	ids := musicBrainzIDs(value)
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

// musicBrainzIDs splits a tag on ';' (ffprobe's Vorbis join) and '/' (how
// ID3v2.3 taggers join multiple values); neither appears in an id. An empty
// slot is as bad as an invalid id: dropping it would shift every later id
// onto the wrong credit.
func musicBrainzIDs(value string) []string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	slots := strings.Split(strings.ReplaceAll(trimmed, "/", multiValueSeparator), multiValueSeparator)
	ids := make([]string, 0, len(slots))
	for _, slot := range slots {
		id := strings.ToLower(strings.TrimSpace(slot))
		valid := musicBrainzIDPattern.MatchString(id)
		if !valid {
			return nil
		}
		ids = append(ids, id)
	}
	return ids
}

func splitMultiValue(value string) ([]string, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil, false
	}
	values := []string{}
	gap := false
	for raw := range strings.SplitSeq(trimmed, multiValueSeparator) {
		part := strings.TrimSpace(raw)
		if part == "" {
			gap = true
			continue
		}
		values = append(values, part)
	}
	return values, gap
}

// listed is false for a tag without the separator and for any other
// container's, where a ';' is part of the one value ffprobe shows.
func vorbisList(container, value string) (values []string, gap, listed bool) {
	if !vorbisCommentContainers[container] || !strings.Contains(value, multiValueSeparator) {
		return nil, false, false
	}
	values, gap = splitMultiValue(value)
	return values, gap, true
}

func joinNames(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	last := len(names) - 1
	return strings.Join(names[:last], ", ") + " & " + names[last]
}

// vorbisCommentContainers keep their tags as Vorbis comments, whose repeated
// values ffprobe joins in full; it cuts an ID3 or MP4 list to its first value.
var vorbisCommentContainers = map[string]bool{"flac": true, "opus": true, "ogg": true}

// streamTaggedContainers keep every tag on the audio stream: the Ogg muxer
// writes Opus and Vorbis comments there and none on the container.
var streamTaggedContainers = map[string]bool{"opus": true, "ogg": true}

func tagIsTrue(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

func tagTotal(value string) int64 {
	total, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0
	}
	if total < 0 {
		return 0
	}
	return total
}

func joinTagList(values []string) string {
	return strings.Join(values, multiValueSeparator)
}
