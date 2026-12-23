package music

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/itunes"
	"igloo/cmd/internal/scanner"
)

type resolvedTrack struct {
	inspection    *scanner.FileInspection
	params        database.UpsertTrackParams
	musicians     []resolvedMusician
	album         *resolvedAlbum
	catalog       itunes.CatalogIDs
	tags          trackTags
	genreTags     []string
	artistTag     string
	albumSort     string
	picture       sql.NullInt64
	pathDependent bool
}

type resolvedMusician struct {
	name     string
	sortName string
}

type resolvedAlbum struct {
	title       string
	sortTitle   string
	albumArtist string
}

var plainSpaces = strings.NewReplacer("\u00a0", " ", "\u202f", " ", "\u2007", " ")

// A no-break space in a credit reads as a space, so " feat. " and " & " written
// with one still separate names.
func plainCredits(tags *ffprobe.FormatTags) {
	for _, credit := range []*string{&tags.Artist, &tags.Artists, &tags.AlbumArtist, &tags.SortArtist} {
		*credit = plainSpaces.Replace(*credit)
	}
}

func (s *Scanner) resolveTrackFile(ctx context.Context, root string, file scanner.ScanFile, catalog itunes.CatalogIDs) (*resolvedTrack, error) {
	info, err := s.Ffprobe.GetAudioMetadata(ctx, file.Path)
	if err != nil {
		return nil, fmt.Errorf("ffprobe failed: %w", err)
	}

	contextErr := ctx.Err()
	if contextErr != nil {
		return nil, contextErr
	}

	fileName := filepath.Base(file.Path)
	params := database.UpsertTrackParams{
		FilePath: file.Path,
		FileName: fileName,
		Size:     file.Size,
	}

	tags := info.Format.Tags
	streamTagged := streamTaggedContainers[file.Ext]
	if streamTagged {
		tags = info.AudioTags()
	}
	plainCredits(&tags)
	// A FLAC, Opus or Ogg file may repeat a comment and ffprobe joins repeats with
	// ';': each ARTIST is a credit, ALBUMARTIST values name the album artist
	// together, and each GENRE is a genre.
	artistValues, artistGap, artistListed := vorbisList(file.Ext, tags.Artist)
	if artistListed {
		tags.Artist = joinNames(artistValues)
	}
	artistSorts, sortGap, sortListed := vorbisList(file.Ext, tags.SortArtist)
	if sortListed {
		tags.SortArtist = strings.Join(artistSorts, " & ")
	}
	albumArtists, _, albumArtistListed := vorbisList(file.Ext, tags.AlbumArtist)
	if albumArtistListed {
		tags.AlbumArtist = joinNames(albumArtists)
	}
	genres, _, genreListed := vorbisList(file.Ext, tags.Genre)
	genre := strings.TrimSpace(tags.Genre)
	if !genreListed && genre != "" {
		genres = []string{genre}
	}
	stem := strings.TrimSuffix(fileName, filepath.Ext(fileName))
	stemIndex, stemTitle := stemTrack(stem)
	if stemTitle == "" {
		stemTitle = fileName
	}
	pathDependent := blankTag(tags.Title) || (blankTag(tags.Album) && blankTag(tags.Artist) && blankTag(tags.Artists) && blankTag(tags.AlbumArtist))
	stemNumbered := fillTagsFromPath(&tags, root, file.Path, stemTitle)
	plainCredits(&tags)
	if !stemNumbered {
		stemTitle = strings.TrimSpace(stem)
	}
	titled := !blankTag(tags.Title)
	if titled {
		params.Title = tags.Title
	} else {
		params.Title = stemTitle
	}

	params.SortTitle = cmp.Or(tags.SortName, params.Title)
	params.Container = file.Ext
	isCompressibleAIFF := file.Ext == "aifc"
	if isCompressibleAIFF {
		// AIFF-C is AIFF with room for a compression type; tracks.container
		// lists no name of its own for it.
		params.Container = "aiff"
	}
	params.MimeType = helpers.AudioMimeTypes[file.Ext]

	if info.Format.Duration != "" {
		duration, parseErr := helpers.ParseDurationMs(info.Format.Duration)
		if parseErr == nil {
			params.Duration = duration
		} else {
			s.logTagParse(file.Path, "duration", info.Format.Duration, parseErr)
		}
	}

	extra := readTrackTags(tags)
	// ARTISTS, when it lists the credits, is the list a tagger wrote on
	// purpose; an id list beside a blank ARTIST no longer lines up.
	if len(extra.artists) == 0 && len(artistValues) > 1 {
		extra.artists = artistValues
		if artistGap {
			extra.artistIDs = nil
		}
	}
	// The name and folder fallbacks fill a blank or 0 tag only; one that cannot
	// be read (a vinyl side's "A1") stays unread.
	trackUnreadable := false
	if tags.Track != "" {
		index, total, parseErr := helpers.ParseSlashNumbers(tags.Track)
		if parseErr == nil {
			params.TrackIndex = max(index, 0)
			extra.trackTotal = max(total, 0)
		} else {
			trackUnreadable = true
			s.logTagParse(file.Path, "track", tags.Track, parseErr)
		}
	}
	// A title tag that is the whole file stem ("99 Luftballons") holds the
	// number as part of the title.
	titleIsStem := strings.TrimSpace(tags.Title) == strings.TrimSpace(stem)
	pathDependent = pathDependent || (params.TrackIndex == 0 && !trackUnreadable)
	if params.TrackIndex == 0 && stemNumbered && !trackUnreadable && !titleIsStem {
		params.TrackIndex = stemIndex
	}
	if extra.trackTotal == 0 {
		extra.trackTotal = tagTotal(tags.TrackTotal)
	}

	params.BitRate = helpers.ParseBitRate(info.Format.BitRate)

	discUnreadable := false
	if tags.Disc != "" {
		disc, _, parseErr := helpers.ParseSlashNumbers(tags.Disc)
		if parseErr == nil {
			params.Disc = max(disc, 0)
		} else {
			discUnreadable = true
			s.logTagParse(file.Path, "disc", tags.Disc, parseErr)
		}
	}
	if params.Disc == 0 && !discUnreadable {
		disc, numbered := folderDisc(root, file.Path)
		if numbered {
			params.Disc = disc
			pathDependent = true
		}
	}

	params.Copyright = helpers.NullString(tags.Copyright)
	params.Composer = helpers.NullString(tags.Composer)

	if tags.Date != "" {
		date, parseErr := helpers.ParseDate(tags.Date)
		switch {
		case parseErr != nil:
			s.logTagParse(file.Path, "date", tags.Date, parseErr)
		// A year 0, as "0000" writes, is a placeholder: it would beat the
		// providers' dates.
		case date.Year() > 0:
			params.ReleaseDate = sql.NullString{String: date.Format(time.DateOnly), Valid: true}
			params.Year = sql.NullInt64{Int64: int64(date.Year()), Valid: true}
		}
	}

	audio := slices.IndexFunc(info.Streams, func(stream ffprobe.Stream) bool { return stream.CodecType == "audio" })
	if audio < 0 {
		return nil, fmt.Errorf("ffprobe returned no audio stream")
	}
	stream := info.Streams[audio]
	params.Codec = stream.CodecName
	params.Profile = stream.Profile

	channels := stream.ChannelLayout
	if channels == "" {
		channels = strconv.Itoa(stream.Channels)
	}
	params.Channels = channels
	params.ChannelLayout = channels

	language := strings.TrimSpace(stream.Tags.Language)
	unknown := language == "" || strings.EqualFold(language, "und")
	if unknown {
		language = strings.TrimSpace(tags.Language)
	}
	unknown = strings.EqualFold(language, "und")
	if !unknown {
		params.Language = helpers.NullString(language)
	}

	resolved := &resolvedTrack{
		params:    params,
		catalog:   catalog,
		tags:      extra,
		genreTags: genres,
		artistTag: tags.Artist, albumSort: strings.TrimSpace(tags.SortAlbum),
		picture: embeddedPicture(info.Streams), pathDependent: pathDependent,
	}

	artistTag := strings.TrimSpace(tags.Artist)
	hasCredits := artistTag != "" || len(extra.artists) > 0
	if hasCredits {
		oneArtist := len(extra.artistIDs) == 1 && vorbisCommentContainers[file.Ext]
		// A single ARTISTS value holding a separator names one artist ("Duke Ellington
		// & The Washingtonians feat. Ella Fitzgerald").
		anchors := newCreditAnchors(tags.AlbumArtist, extra.soleArtist)
		// Listed credits take the ARTISTSORT values in order, one each: a
		// sort name may hold the " & " the values would be joined with.
		sortArtist := tags.SortArtist
		listedSorts := sortListed && len(extra.artists) > 0
		if listedSorts {
			sortArtist = ""
		}
		resolved.musicians = resolveTrackMusicians(tags.Artist, sortArtist, extra.artists, oneArtist, anchors)
		if listedSorts && !sortGap && len(artistSorts) == len(resolved.musicians) {
			for i := range resolved.musicians {
				resolved.musicians[i].sortName = artistSorts[i]
			}
		}
	}

	albumTag := strings.TrimSpace(tags.Album)
	if albumTag != "" {
		sortAlbum := cmp.Or(tags.SortAlbum, tags.Album)

		// Without an album artist tag a compilation is Various Artists' and any
		// other album its track artist's, featured artists left off, so a track
		// with a guest stays on the album.
		albumArtist := strings.TrimSpace(tags.AlbumArtist)
		if albumArtist == "" && extra.compilation {
			albumArtist = variousArtists
		}
		if albumArtist == "" {
			albumArtist, _ = featuredClauses(artistTag)
		}
		resolved.album = &resolvedAlbum{title: strings.TrimSpace(tags.Album), sortTitle: strings.TrimSpace(sortAlbum), albumArtist: strings.TrimSpace(albumArtist)}
	}
	return resolved, nil
}

// listed (a multi-value ARTISTS tag) names credits outright; otherwise
// artistTag's main part and featured artists are split by the compound rules,
// a featured artist the main part credits being left off. oneArtist (MusicBrainz
// ids name one artist and the tag shows every id) keeps a credit with no
// featured artists whole.
func resolveTrackMusicians(artistTag, sortArtist string, listed []string, oneArtist bool, anchors creditAnchors) []resolvedMusician {
	if len(listed) > 0 {
		return creditOccurrences(listed, sortArtist)
	}
	main, clauses := featuredClauses(artistTag)
	if len(clauses) == 0 {
		if oneArtist {
			return []resolvedMusician{{name: main, sortName: strings.TrimSpace(sortArtist)}}
		}
		return resolveCredit(main, sortArtist, anchors)
	}
	sortMain, sortClauses := featuredSorts(sortArtist, artistTag, main, clauses, anchors)
	musicians := resolveCredit(main, sortMain, anchors)
	credited := make(map[string]bool, len(musicians))
	for _, musician := range musicians {
		credited[scanner.NormalizedScanCacheKey(musician.name)] = true
	}
	for i, clause := range clauses {
		for _, guest := range resolveCredit(clause, sortClauses[i], anchors) {
			key := scanner.NormalizedScanCacheKey(guest.name)
			if credited[key] {
				continue
			}
			credited[key] = true
			musicians = append(musicians, guest)
		}
	}
	return musicians
}

// Splits sortArtist as featuredClauses split artistTag. A sort tag with its
// own markers gives main and each clause their counterpart when counts match.
// Without markers, " & "-separated values one per credit in the tag's order are
// shared out by position; beside credits a clause moved out of order it sorts
// none, unless it is one value beside a one-credit main part. Anything else
// goes to the main part whole. Each credit takes as many values as sortWidths
// gives it, since a sort tag writes the " & " of a name kept whole ("Sonny &
// Cher"). anchors are kept whole as resolveCredit keeps them.
func featuredSorts(sortArtist, artistTag, main string, clauses []string, anchors creditAnchors) (string, []string) {
	sorts := make([]string, len(clauses))
	sortMain, sortClauses := featuredClauses(sortArtist)
	if len(sortClauses) > 0 {
		if len(sortClauses) == len(clauses) {
			copy(sorts, sortClauses)
		}
		return sortMain, sorts
	}
	// A credit after a bracketed clause ("A (feat. B), C") puts the credits out of
	// the tag's order, so no value of a markerless sort tag can be placed. A tag of
	// one value names no guest, so beside a one-credit main part ("A (feat. B)
	// [Live]") it is that credit's.
	moved := featuredCreditsMoved(artistTag)
	if moved {
		lone := len(creditsWithCompanions(main, anchors).occurrences) == 1
		single := !strings.Contains(" "+sortArtist+" ", " & ")
		if lone && single {
			return sortArtist, sorts
		}
		return "", sorts
	}
	counts := make([]int, 0, 1+len(clauses))
	names := make([]int, 0, 1+len(clauses))
	var credits []string
	total := 0
	for _, part := range append([]string{main}, clauses...) {
		occurrences := creditsWithCompanions(part, anchors).occurrences
		widths, _ := sortWidths(occurrences)
		count := 0
		for _, width := range widths {
			count += width
		}
		counts = append(counts, count)
		total += count
		names = append(names, len(occurrences))
		credits = append(credits, occurrences...)
	}
	values := strings.Split(" "+sortArtist+" ", " & ")
	byWidth := len(values) == total
	// A sort tag may write a name kept whole without its " & " ("Kool and the
	// Gang & Guest"). Values made of the main part's words alone ("Kool & The
	// Gang"), or not each sharing a word with their credit ("Simon, Paul &
	// Garfunkel, Art"), are the main part's own sort, not a list.
	perCredit := !byWidth && len(values) == len(credits) && !wordsWithin(sortArtist, main)
	for i := 0; perCredit && i < len(values); i++ {
		perCredit = sharesWord(values[i], credits[i])
	}
	if perCredit {
		counts = names
	}
	if !byWidth && !perCredit {
		return sortArtist, sorts
	}
	for i := range values {
		values[i] = strings.TrimSpace(values[i])
	}
	at := counts[0]
	sortMain = strings.Join(values[:at], " & ")
	for i := range clauses {
		sorts[i] = strings.Join(values[at:at+counts[i+1]], " & ")
		at += counts[i+1]
	}
	return sortMain, sorts
}

func resolveCredit(value, sortValue string, anchors creditAnchors) []resolvedMusician {
	credits := creditsWithCompanions(value, anchors)
	compound := shouldSplitCompoundArtistCredits(credits)
	anchored := !compound && anchoredSplit(credits, value, anchors)
	if !compound && !anchored {
		return []resolvedMusician{{name: strings.TrimSpace(value), sortName: strings.TrimSpace(sortValue)}}
	}
	// A credit split by an anchor pairs sort values on " & " alone: the album
	// artist's own inverted sort ("Nicks, Stevie") is no list. So does a
	// split that keeps a name with " & " whole, which its sort writes too.
	widths, wide := sortWidths(credits.occurrences)
	if anchored || wide {
		return widthOccurrences(credits.occurrences, sortValue, widths)
	}
	return creditOccurrences(credits.occurrences, sortValue)
}

// More than one for a name kept whole that holds " & " (the album artist "Tom
// Petty & The Heartbreakers" sorts as "Petty, Tom & Heartbreakers, The"), which
// wide reports.
func sortWidths(occurrences []string) (widths []int, wide bool) {
	widths = make([]int, len(occurrences))
	for i, occurrence := range occurrences {
		widths[i] = 1 + strings.Count(occurrence, " & ")
		wide = wide || widths[i] > 1
	}
	return widths, wide
}

// widthOccurrences is creditOccurrences by sortWidths: the sort tag's " & "-
// separated values go to the credits by widths, and a sort tag with any other
// count sorts none, so no value lands on the wrong credit.
func widthOccurrences(occurrences []string, sortValue string, widths []int) []resolvedMusician {
	total := 0
	for _, width := range widths {
		total += width
	}
	values := strings.Split(" "+sortValue+" ", " & ")
	paired := strings.TrimSpace(sortValue) != "" && len(values) == total
	musicians := make([]resolvedMusician, 0, len(occurrences))
	next := 0
	for i, occurrence := range occurrences {
		sortName := ""
		if paired {
			taken := values[next : next+widths[i]]
			for j := range taken {
				taken[j] = strings.TrimSpace(taken[j])
			}
			sortName = strings.Join(taken, " & ")
			next += widths[i]
		}
		musicians = append(musicians, resolvedMusician{name: strings.TrimSpace(occurrence), sortName: sortName})
	}
	return musicians
}

func creditOccurrences(occurrences []string, sortValue string) []resolvedMusician {
	musicians := make([]resolvedMusician, 0, len(occurrences))
	sortCredits := parseArtistSortCredits(sortValue, len(occurrences))
	for i, part := range occurrences {
		explicitSort := ""
		if len(sortCredits) == len(occurrences) {
			explicitSort = sortCredits[i]
		}
		musicians = append(musicians, resolvedMusician{name: strings.TrimSpace(part), sortName: strings.TrimSpace(explicitSort)})
	}
	return musicians
}

func (s *Scanner) logTagParse(path, field, value string, err error) {
	s.Logger.Debug("unreadable audio tag", "path", path, "field", field, "value", value, "error", err)
}
