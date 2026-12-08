package music

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/itunes"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/scannertest"
)

func TestResolveTrackFileMapsAudioMetadata(t *testing.T) {
	app := setupMusicScanner(t)

	trackPath := filepath.Join(t.TempDir(), "Mapped Track.flac")
	metadata := &ffprobe.FfprobeResult{
		Format: ffprobe.Format{
			Duration: "245.125",
			BitRate:  "1411200",
			Tags: ffprobe.FormatTags{
				Title:       "Mapped Title",
				Artist:      "Mapped Artist",
				AlbumArtist: "Mapped Album Artist",
				Composer:    "Mapped Composer",
				Album:       "Mapped Album",
				Genre:       "Mapped Genre",
				Track:       "7/12",
				Disc:        "2/3",
				Date:        "2024-02-03",
				Copyright:   "Mapped Copyright",
				SortName:    "Mapped Sort Title",
				SortAlbum:   "Mapped Sort Album",
				SortArtist:  "Mapped Sort Artist",
			},
		},
		Streams: []ffprobe.Stream{
			{
				Index:     0,
				CodecName: "mjpeg",
				CodecType: "video",
				Disposition: ffprobe.StreamDisposition{
					AttachedPic: 1,
				},
			},
			{
				Index:         1,
				CodecName:     "flac",
				CodecType:     "audio",
				Profile:       "Lossless",
				Channels:      6,
				ChannelLayout: "5.1",
				Tags: ffprobe.StreamTags{
					Language: "jpn",
				},
			},
		},
	}
	app.Ffprobe = newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{
		trackPath: metadata,
	})

	resolved, err := app.resolveTrackFile(context.Background(), "", scanner.ScanFile{
		Path: trackPath,
		Ext:  "flac",
		Size: 42,
	}, itunes.CatalogIDs{})
	if err != nil {
		t.Fatalf("resolve track file: %v", err)
	}

	params := resolved.params
	if params.Title != "Mapped Title" || params.SortTitle != "Mapped Sort Title" {
		t.Fatalf("title/sort_title = %q/%q, want mapped tags", params.Title, params.SortTitle)
	}
	if params.Container != "flac" || params.MimeType != "audio/flac" {
		t.Fatalf("container/mime = %q/%q, want flac/audio/flac", params.Container, params.MimeType)
	}
	if params.Duration != 245125 || params.TrackIndex != 7 || params.Disc != 2 {
		t.Fatalf("duration/track/disc = %d/%d/%d, want 245125/7/2", params.Duration, params.TrackIndex, params.Disc)
	}
	if params.BitRate != 1411200 {
		t.Fatalf("bit rate = %d, want 1411200", params.BitRate)
	}
	if params.Codec != "flac" || params.Profile != "Lossless" || params.Channels != "5.1" || params.ChannelLayout != "5.1" {
		t.Fatalf("audio fields = codec %q profile %q channels %q layout %q, want flac/Lossless/5.1/5.1",
			params.Codec, params.Profile, params.Channels, params.ChannelLayout)
	}
	if !params.Language.Valid || params.Language.String != "jpn" {
		t.Fatalf("language = %#v, want jpn", params.Language)
	}
	if !params.ReleaseDate.Valid || params.ReleaseDate.String != "2024-02-03" {
		t.Fatalf("release date = %#v, want 2024-02-03", params.ReleaseDate)
	}
	if !params.Year.Valid || params.Year.Int64 != 2024 {
		t.Fatalf("year = %#v, want 2024", params.Year)
	}
	if !params.Composer.Valid || params.Composer.String != "Mapped Composer" {
		t.Fatalf("composer = %#v, want mapped composer", params.Composer)
	}
	if !params.Copyright.Valid || params.Copyright.String != "Mapped Copyright" {
		t.Fatalf("copyright = %#v, want mapped copyright", params.Copyright)
	}
	if fmt.Sprint(resolved.genreTags) != "[Mapped Genre]" {
		t.Fatalf("genre tags = %q, want Mapped Genre", resolved.genreTags)
	}
	if len(resolved.musicians) != 1 || resolved.musicians[0].name != "Mapped Artist" || resolved.musicians[0].sortName != "Mapped Sort Artist" {
		t.Fatalf("resolved musicians = %#v, want mapped artist and sort artist", resolved.musicians)
	}
	if resolved.album == nil {
		t.Fatal("expected resolved album")
	}
	if resolved.album.title != "Mapped Album" || resolved.album.sortTitle != "Mapped Sort Album" || resolved.album.albumArtist != "Mapped Album Artist" {
		t.Fatalf("resolved album = %#v, want mapped album tags", resolved.album)
	}
}

func TestResolveTrackFileFallsBackToFilenameAndNumericDefaults(t *testing.T) {
	app := setupMusicScanner(t)

	trackPath := filepath.Join(t.TempDir(), "No Tags.mp3")
	app.Ffprobe = newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{
		trackPath: {
			Format: ffprobe.Format{
				Duration: "not-a-duration",
				BitRate:  "not-a-bitrate",
			},
			Streams: []ffprobe.Stream{
				{
					CodecName: "mp3",
					CodecType: "audio",
					Channels:  2,
				},
			},
		},
	})

	resolved, err := app.resolveTrackFile(context.Background(), "", scanner.ScanFile{
		Path: trackPath,
		Ext:  "mp3",
		Size: 7,
	}, itunes.CatalogIDs{})
	if err != nil {
		t.Fatalf("resolve track file: %v", err)
	}

	params := resolved.params
	if params.Title != "No Tags" || params.SortTitle != "No Tags" {
		t.Fatalf("title/sort_title = %q/%q, want the file stem", params.Title, params.SortTitle)
	}
	if params.MimeType != "audio/mpeg" {
		t.Fatalf("mime type = %q, want audio/mpeg", params.MimeType)
	}
	if params.Duration != 0 || params.BitRate != 0 {
		t.Fatalf("duration/bitrate = %d/%d, want zero defaults", params.Duration, params.BitRate)
	}
	if params.Channels != "2" || params.ChannelLayout != "2" {
		t.Fatalf("channels/layout = %q/%q, want numeric fallback", params.Channels, params.ChannelLayout)
	}
	if len(resolved.musicians) != 0 {
		t.Fatalf("musicians = %#v, want none without artist tag", resolved.musicians)
	}
	if resolved.album != nil {
		t.Fatalf("album = %#v, want none without album tag", resolved.album)
	}
	if !app.Logger.(*scannertest.Logger).DebugMentions("unreadable audio tag", "not-a-duration") {
		t.Fatalf("unparsable duration was not logged: %+v", app.Logger.(*scannertest.Logger).DebugEntries)
	}
}

// A negative track or disc number reads as none, which the file name and
// the disc folder fill, and a year 0 date as no date.
func TestResolveTrackFileIgnoresNegativeNumbersAndYearZero(t *testing.T) {
	app := setupMusicScanner(t)

	trackPath := filepath.Join(t.TempDir(), "Disc 2", "03 Song.mp3")
	app.Ffprobe = newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{
		trackPath: {
			Format:  ffprobe.Format{Tags: ffprobe.FormatTags{Title: "Song", Track: "-1", Disc: "-2/-3", Date: "0000"}},
			Streams: []ffprobe.Stream{{CodecName: "mp3", CodecType: "audio", Channels: 2}},
		},
	})

	resolved, err := app.resolveTrackFile(context.Background(), "", scanner.ScanFile{Path: trackPath, Ext: "mp3", Size: 7}, itunes.CatalogIDs{})
	if err != nil {
		t.Fatalf("resolve track file: %v", err)
	}
	params := resolved.params
	if params.TrackIndex != 3 || params.Disc != 2 {
		t.Fatalf("track %d disc %d, want 3 from the name and 2 from the folder", params.TrackIndex, params.Disc)
	}
	if params.ReleaseDate.Valid || params.Year.Valid {
		t.Fatalf("date %v year %v, want none for 0000", params.ReleaseDate, params.Year)
	}
}

func TestAudioStreamRequiredBeforeResolution(t *testing.T) {
	musicDir := t.TempDir()
	for _, streams := range [][]ffprobe.Stream{nil, {{CodecType: "video", CodecName: "mjpeg"}}, {{CodecType: "subtitle"}}} {
		t.Run(fmt.Sprint(streams), func(t *testing.T) {
			s := setupMusicScanner(t)
			metadata := testMusicMetadata()
			metadata.Streams = streams
			s.Ffprobe = &scannertest.CountingProbe{Default: metadata}
			scanned, _, failures := s.processMusicFixtureBatch(t, context.Background(), newMusicScanContext(nil), []scanner.ScanFile{{Path: musicDir + "/no-audio.m4a", Ext: "m4a", Size: 1}})
			if scanned != 0 || failures != 1 {
				t.Fatalf("scanned=%d errors=%d", scanned, failures)
			}
			for _, table := range []string{"tracks", "musicians", "albums", "music_provider_matches"} {
				count := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM "+table)
				if count != 0 {
					t.Fatalf("%s has %d rows", table, count)
				}
			}
			logs := s.Logger.(*scannertest.Logger)
			if len(logs.WarnEntries) != 1 || !strings.Contains(fmt.Sprint(logs.WarnEntries[0].Args), musicDir+"/no-audio.m4a") || !strings.Contains(fmt.Sprint(logs.WarnEntries[0].Args), "no audio stream") {
				t.Fatalf("failure logs: %+v", logs.WarnEntries)
			}
		})
	}
}

func TestAudioWithArtworkSelectsFirstAudioStream(t *testing.T) {
	musicDir := t.TempDir()
	s := setupMusicScanner(t)
	metadata := testMusicMetadata()
	metadata.Streams = []ffprobe.Stream{{CodecType: "video", CodecName: "mjpeg"}, {CodecType: "audio", CodecName: "aac", Channels: 2}, {CodecType: "audio", CodecName: "mp3", Channels: 1}}
	s.Ffprobe = &scannertest.CountingProbe{Default: metadata}
	resolved, err := s.resolveTrackFile(context.Background(), "", scanner.ScanFile{Path: musicDir + "/art.m4a", Ext: "m4a", Size: 1}, itunes.CatalogIDs{})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.params.Codec != "aac" || resolved.params.Channels != "2" {
		t.Fatalf("audio selection: %+v", resolved.params)
	}
	prepareMusicFixtures(t, []scanner.ScanFile{{Path: resolved.params.FilePath, Size: resolved.params.Size}})
	resolved.inspection, err = scanner.InspectFile(context.Background(), resolved.params.FilePath, nil, s.Now, scanner.FileQuietPeriod)
	if err != nil {
		t.Fatal(err)
	}
	defer resolved.inspection.Close()
	_, err = s.persistResolvedTrack(context.Background(), newMusicScanContext(nil), resolved)
	if err != nil {
		t.Fatal(err)
	}
}

func TestTrackLanguageImportAndChange(t *testing.T) {
	cases := []struct{ stream, format, want string }{
		{"eng", "spa", "eng"}, {"", "spa", "spa"}, {"UnD", "spa", "spa"}, {"zxx", "spa", "zxx"}, {"und", "zxx", "zxx"}, {"", "UND", ""}, {"und", "", ""}, {"und", "und", ""},
	}
	for _, tc := range cases {
		t.Run(tc.stream+"/"+tc.format, func(t *testing.T) {
			s := setupMusicScanner(t)
			path := filepath.Join(t.TempDir(), "track.m4a")
			scan := newMusicScanContext(nil)
			var id int64
			for pass := 0; pass < 2; pass++ {
				metadata := testMusicMetadataWithTags(ffprobe.FormatTags{Title: "Track", Language: tc.format})
				metadata.Streams[0].Tags.Language = tc.stream
				metadata.Streams = append([]ffprobe.Stream{{CodecType: "video", Tags: ffprobe.StreamTags{Language: "ita"}}}, metadata.Streams...)
				metadata.Streams = append(metadata.Streams, ffprobe.Stream{CodecType: "audio", Tags: ffprobe.StreamTags{Language: "deu"}})
				s.Ffprobe = &scannertest.CountingProbe{Default: metadata}
				n, _, failures := s.processMusicFixtureBatch(t, context.Background(), scan, []scanner.ScanFile{{Path: path, Ext: "m4a", Size: int64(pass + 1)}})
				if n != 1 || failures != 0 {
					t.Fatalf("scan %d: %d/%d", pass, n, failures)
				}
				var got sql.NullString
				var currentID int64
				err := s.tx.DB.QueryRow("SELECT id,language FROM tracks WHERE file_path=?", path).Scan(&currentID, &got)
				if err != nil || got.String != tc.want || got.Valid != (tc.want != "") {
					t.Fatalf("language %+v want %q: %v", got, tc.want, err)
				}
				if pass == 1 && currentID != id {
					t.Fatal("changed track ID")
				}
				id = currentID
				// Ensure changed-file processing replaces an existing explicit language.
				_, err = s.tx.DB.Exec("UPDATE tracks SET language='fra' WHERE id=?", id)
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// Opus and Ogg Vorbis keep their tags on the audio stream, and Vorbis
// comments keep the track and disc totals in keys of their own.
func TestResolveTrackFileReadsAudioStreamTagsAndSeparateTotals(t *testing.T) {
	app := setupMusicScanner(t)
	trackPath := filepath.Join(t.TempDir(), "02 Hit.opus")
	app.Ffprobe = newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{
		trackPath: {
			Format: ffprobe.Format{Duration: "3.0"},
			Streams: []ffprobe.Stream{{
				CodecName: "opus", CodecType: "audio", Channels: 2, ChannelLayout: "stereo",
				Tags: ffprobe.StreamTags{Music: ffprobe.FormatTags{
					Title: "Hit", Artist: "Singer Alpha", AlbumArtist: "Various Artists", Album: "Summer Hits 2010",
					Track: "2", TrackTotal: "3", Disc: "1", Compilation: "1",
				}},
			}},
		},
	})

	resolved, err := app.resolveTrackFile(context.Background(), "", scanner.ScanFile{Path: trackPath, Ext: "opus", Size: 1}, itunes.CatalogIDs{})
	if err != nil {
		t.Fatalf("resolve track file: %v", err)
	}

	params := resolved.params
	if params.Title != "Hit" || params.TrackIndex != 2 || params.Disc != 1 {
		t.Fatalf("title, track, disc = %q, %d, %d, want Hit, 2, 1", params.Title, params.TrackIndex, params.Disc)
	}
	if params.Container != "opus" || params.MimeType != "audio/ogg" {
		t.Fatalf("container, mime = %q, %q, want opus, audio/ogg", params.Container, params.MimeType)
	}
	if resolved.album == nil || resolved.album.title != "Summer Hits 2010" || resolved.album.albumArtist != "Various Artists" {
		t.Fatalf("album = %+v, want Summer Hits 2010 by Various Artists", resolved.album)
	}
	if resolved.tags.trackTotal != 3 || !resolved.tags.compilation {
		t.Fatalf("tags = %+v, want track total 3 and the compilation flag", resolved.tags)
	}
}

func TestResolveTrackFileTakesCreditsFromAMultiValueArtistsTag(t *testing.T) {
	app := setupMusicScanner(t)
	trackPath := filepath.Join(t.TempDir(), "Wait For It.flac")
	app.Ffprobe = newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{
		trackPath: testMusicMetadataWithTags(ffprobe.FormatTags{
			Title: "Wait For It", Album: "Hamilton",
			// ARTIST alone would split into a bogus "Jr." credit.
			Artist:  "Leslie Odom, Jr., Lin-Manuel Miranda & Ensemble",
			Artists: "Leslie Odom, Jr.;Lin-Manuel Miranda;Ensemble",
		}),
	})

	resolved, err := app.resolveTrackFile(context.Background(), "", scanner.ScanFile{Path: trackPath, Ext: "flac", Size: 1}, itunes.CatalogIDs{})
	if err != nil {
		t.Fatalf("resolve track file: %v", err)
	}

	names := make([]string, 0, len(resolved.musicians))
	for _, musician := range resolved.musicians {
		names = append(names, musician.name)
	}
	want := []string{"Leslie Odom, Jr.", "Lin-Manuel Miranda", "Ensemble"}
	if strings.Join(names, "|") != strings.Join(want, "|") {
		t.Fatalf("credits = %q, want %q", names, want)
	}
	if resolved.album == nil || resolved.album.albumArtist != "Leslie Odom, Jr., Lin-Manuel Miranda & Ensemble" {
		t.Fatalf("album = %+v, want the ARTIST string as the fallback album artist", resolved.album)
	}
}

// Only Opus and Ogg read tags off the audio stream: an MP4 track's own name
// is not a song title.
func TestResolveTrackFileReadsStreamTagsOnlyForOggFamilyFiles(t *testing.T) {
	app := setupMusicScanner(t)
	trackPath := filepath.Join(t.TempDir(), "07 Untitled.m4a")
	app.Ffprobe = newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{
		trackPath: {
			Format: ffprobe.Format{Duration: "3.0", Tags: ffprobe.FormatTags{Disc: "1/-2", Track: "7/-1", TrackTotal: "12"}},
			Streams: []ffprobe.Stream{{
				CodecName: "aac", CodecType: "audio", Channels: 2,
				Tags: ffprobe.StreamTags{Title: "Stereo", Music: ffprobe.FormatTags{Title: "Stereo"}},
			}},
		},
	})

	resolved, err := app.resolveTrackFile(context.Background(), "", scanner.ScanFile{Path: trackPath, Ext: "m4a", Size: 1}, itunes.CatalogIDs{})
	if err != nil {
		t.Fatalf("resolve track file: %v", err)
	}
	if resolved.params.Title == "Stereo" {
		t.Fatalf("title = %q, want the file name, not the stream's own name", resolved.params.Title)
	}
	// A negative total after the slash is no total, so the separate key counts.
	if resolved.tags.trackTotal != 12 || resolved.params.Disc != 1 {
		t.Fatalf("track total %d, disc %d, want 12 and 1", resolved.tags.trackTotal, resolved.params.Disc)
	}
}

func TestFeaturedSortsShareAPositionalSortTag(t *testing.T) {
	cases := []struct {
		name, sort, tag string
		main            string
		clauses         []string
		wantMain        string
		wantClauses     []string
	}{
		{"markers of its own", "One, Alpha feat. Two, Beta", "Alpha One feat. Beta Two", "Alpha One", []string{"Beta Two"}, "One, Alpha", []string{"Two, Beta"}},
		{"one value per credit", "One, Alpha & Two, Beta", "Alpha One feat. Beta Two", "Alpha One", []string{"Beta Two"}, "One, Alpha", []string{"Two, Beta"}},
		{"several mains and guests", "a & b & c & d", "A & B feat. C & D", "A & B", []string{"C & D"}, "a & b", []string{"c & d"}},
		{"a sort of the main part only", "One, Alpha", "Alpha One feat. Beta Two", "Alpha One", []string{"Beta Two"}, "One, Alpha", []string{""}},
		{"credits moved out of the tag order", "a & b & c", "A (feat. B), C", "A, C", []string{"B"}, "", []string{""}},
		{"a clause count that differs", "a feat. b", "A (feat. B) (feat. C)", "A", []string{"B", "C"}, "a", []string{"", ""}},
		// A value for each name: the repeated guest comes before the main
		// credits it repeats, so sharing by position would shift them.
		{"a guest repeated before the main credits", "a & b & b & c", "A (feat. B), B & C", "A, B & C", []string{"B"}, "", []string{""}},
		// A name kept whole takes as many values as its sort writes.
		{"a known name with guests", "Sonny & Cher & Guest", "Sonny & Cher feat. Guest", "Sonny & Cher", []string{"Guest"}, "Sonny & Cher", []string{"Guest"}},
		{"a guest that is a known name", "Lead & Simon & Garfunkel", "Lead feat. Simon & Garfunkel", "Lead", []string{"Simon & Garfunkel"}, "Lead", []string{"Simon & Garfunkel"}},
		// A sort that writes a known name without its " & " has one value per
		// credit; one made of the main part's own words is no list.
		{"a known name written without &", "Kool and the Gang & Guest", "Kool & The Gang feat. Guest", "Kool & The Gang", []string{"Guest"}, "Kool and the Gang", []string{"Guest"}},
		{"a guest that is a known name written without &", "Lead & Simon and Garfunkel", "Lead feat. Simon & Garfunkel", "Lead", []string{"Simon & Garfunkel"}, "Lead", []string{"Simon and Garfunkel"}},
		{"a known name's own sort", "Kool & The Gang", "Kool & The Gang feat. Guest", "Kool & The Gang", []string{"Guest"}, "Kool & The Gang", []string{""}},
		{"a known name's own inverted sort", "Hall, Daryl & Oates, John", "Daryl Hall & John Oates feat. Guest", "Daryl Hall & John Oates", []string{"Guest"}, "Hall, Daryl & Oates, John", []string{""}},
		// One value names no guest: a clause that only interrupts the main
		// part's name leaves it that part's sort, a list still sorts none.
		{"one value beside a name a clause interrupts", "Clarkson, Kelly", "Kelly Clarkson (feat. Vince Gill) [Live]", "Kelly Clarkson [Live]", []string{"Vince Gill"}, "Clarkson, Kelly", []string{""}},
		{"a list beside a name a clause interrupts", "Clarkson, Kelly & Gill, Vince", "Kelly Clarkson (feat. Vince Gill) [Live]", "Kelly Clarkson [Live]", []string{"Vince Gill"}, "", []string{""}},
		{"one value beside main credits a clause moved", "One, Alpha", "Alpha One (feat. Beta Two), Gamma Three", "Alpha One, Gamma Three", []string{"Beta Two"}, "", []string{""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			main, clauses := featuredSorts(tc.sort, tc.tag, tc.main, tc.clauses, nil)
			if main != tc.wantMain || !slices.Equal(clauses, tc.wantClauses) {
				t.Errorf("featuredSorts = %q, %q, want %q, %q", main, clauses, tc.wantMain, tc.wantClauses)
			}
		})
	}
}

func TestTrackAnchorsSplitACompoundCredit(t *testing.T) {
	for _, tc := range []struct {
		name, artist, sort, albumArtist string
		lead                            string
		oneArtist                       bool
		listed                          []string
		want                            []string
		wantSorts                       []string
	}{
		{name: "guest on the anchor's album", artist: "Anitta & Shakira", albumArtist: "Anitta", want: []string{"Anitta", "Shakira"}},
		{name: "anchor second keeps the tag's order", artist: "Carole King & Reba McEntire", albumArtist: "Reba McEntire", want: []string{"Carole King", "Reba McEntire"}},
		{name: "anchor matched as identity keys it", artist: "Gente de Zona & Yulien Oviedo", albumArtist: "  gente DE zona ", want: []string{"Gente de Zona", "Yulien Oviedo"}},
		{name: "one-word comma list", artist: "Coldplay, Little Simz, Burna Boy, Elyanna & TINI", albumArtist: "Coldplay", want: []string{"Coldplay", "Little Simz", "Burna Boy", "Elyanna", "TINI"}},
		{name: "credit is the album artist", artist: "Tom Petty & The Heartbreakers", albumArtist: "Tom Petty & The Heartbreakers", want: []string{"Tom Petty & The Heartbreakers"}},
		{name: "album artist with a separator stays whole beside a guest", artist: "Tom Petty & The Heartbreakers & Stevie Nicks", albumArtist: "Tom Petty & The Heartbreakers", want: []string{"Tom Petty & The Heartbreakers", "Stevie Nicks"}},
		{name: "known name on its own album", artist: "Brooks & Dunn", albumArtist: "Brooks & Dunn", want: []string{"Brooks & Dunn"}},
		{name: "known name beside the anchor", artist: "Reba McEntire & Brooks & Dunn", albumArtist: "Reba McEntire", want: []string{"Reba McEntire", "Brooks & Dunn"}},
		{name: "compilation", artist: "Ariana Grande & John Legend", albumArtist: variousArtists, want: []string{"Ariana Grande & John Legend"}},
		{name: "no album artist", artist: "Anitta & Shakira", want: []string{"Anitta & Shakira"}},
		{name: "anchor only inside a name", artist: "Anitta Silva & Shakira", albumArtist: "Anitta", want: []string{"Anitta Silva & Shakira"}},
		{name: "featured clause", artist: "Anitta & Shakira feat. Maluma", albumArtist: "Anitta", want: []string{"Anitta", "Shakira", "Maluma"}},
		{name: "anchor in a featured clause", artist: "Maluma feat. Anitta & Shakira", albumArtist: "Anitta", want: []string{"Maluma", "Anitta", "Shakira"}},
		{name: "positional sort tag", artist: "Anitta & Shakira", sort: "Anitta & Shakira, Sort", albumArtist: "Anitta", want: []string{"Anitta", "Shakira"}, wantSorts: []string{"Anitta", "Shakira, Sort"}},
		{name: "sort shared with an album artist holding a separator", artist: "Tom Petty & The Heartbreakers feat. Stevie Nicks", sort: "Petty, Tom & Heartbreakers, The & Nicks, Stevie", albumArtist: "Tom Petty & The Heartbreakers", want: []string{"Tom Petty & The Heartbreakers", "Stevie Nicks"}, wantSorts: []string{"Petty, Tom & Heartbreakers, The", "Nicks, Stevie"}},
		{name: "one MusicBrainz id keeps it whole", artist: "Anitta & Shakira", albumArtist: "Anitta", oneArtist: true, want: []string{"Anitta & Shakira"}},
		{name: "listed ARTISTS win", artist: "Anitta & Shakira feat. Maluma", albumArtist: "Anitta", listed: []string{"Anitta & Shakira", "Maluma"}, want: []string{"Anitta & Shakira", "Maluma"}},
		{name: "a leader's orchestra", artist: "Duke Ellington & His Orchestra", albumArtist: "Duke Ellington", want: []string{"Duke Ellington & His Orchestra"}},
		{name: "a leader's band", artist: "Her Band & Lucinda Williams", albumArtist: "lucinda williams", want: []string{"Her Band & Lucinda Williams"}},
		{name: "a leader's friends", artist: "Willie Nelson & Friends", albumArtist: "Willie Nelson", want: []string{"Willie Nelson & Friends"}},
		{name: "Oxford comma", artist: "Anitta, Shakira, & Maluma", albumArtist: "Anitta", want: []string{"Anitta", "Shakira", "Maluma"}},
		{name: "Oxford comma before a known name", artist: "Reba McEntire, Kelly Clarkson, & Brooks & Dunn", albumArtist: "Reba McEntire", want: []string{"Reba McEntire", "Kelly Clarkson", "Brooks & Dunn"}},
		{name: "an album artist named like a companion", artist: "His Name Is Alive & Low", albumArtist: "His Name Is Alive", want: []string{"His Name Is Alive", "Low"}},
		{name: "a companion after a no-break space", artist: "Duke Ellington & His\u00a0Orchestra", albumArtist: "Duke Ellington", want: []string{"Duke Ellington & His\u00a0Orchestra"}},
		{name: "a duo named after its member", artist: "Sonny & Cher", albumArtist: "Cher", want: []string{"Sonny & Cher"}},
		{name: "an album artist listing artists names each", artist: "Tony Bennett, Lady Gaga", albumArtist: "Tony Bennett, Lady Gaga", want: []string{"Tony Bennett", "Lady Gaga"}},
		{name: "an album artist listing artists beside a guest", artist: "Tony Bennett, Lady Gaga, Guest Name", albumArtist: "Tony Bennett, Lady Gaga", want: []string{"Tony Bennett", "Lady Gaga", "Guest Name"}},
		{name: "a known name's sort beside the anchor", artist: "Reba McEntire & Brooks & Dunn", sort: "McEntire, Reba & Brooks & Dunn", albumArtist: "Reba McEntire", want: []string{"Reba McEntire", "Brooks & Dunn"}, wantSorts: []string{"McEntire, Reba", "Brooks & Dunn"}},
		{name: "a sort that writes a name's & another way sorts none", artist: "Tom Petty & The Heartbreakers & Brooks & Dunn", sort: "Petty, Tom and the Heartbreakers & Brooks & Dunn", albumArtist: "Tom Petty & The Heartbreakers", want: []string{"Tom Petty & The Heartbreakers", "Brooks & Dunn"}, wantSorts: []string{"", ""}},
		{name: "an Oxford comma list's sort beside a known name", artist: "Reba McEntire, Kelly Clarkson, & Brooks & Dunn", sort: "Reba McEntire, Kelly Clarkson, & Brooks & Dunn", albumArtist: "Reba McEntire", want: []string{"Reba McEntire", "Kelly Clarkson", "Brooks & Dunn"}, wantSorts: []string{"", "", ""}},
		{name: "a known name's sort in a comma list", artist: "Guest Name, Simon & Garfunkel", sort: "Name, Guest & Simon & Garfunkel", want: []string{"Guest Name", "Simon & Garfunkel"}, wantSorts: []string{"Name, Guest", "Simon & Garfunkel"}},
		{name: "a sort tag beside credits a clause moved sorts none", artist: "Kelly Clarkson & Brooks & Dunn (feat. Vince Gill), Reba McEntire", sort: "Kelly Clarkson & Brooks & Dunn & Vince Gill, Reba McEntire", want: []string{"Kelly Clarkson", "Brooks & Dunn", "Reba McEntire", "Vince Gill"}, wantSorts: []string{"", "", "", ""}},
		{name: "the album artist's inverted sort is no list", artist: "Stevie Nicks & Tom Petty", sort: "Nicks, Stevie", albumArtist: "Stevie Nicks", want: []string{"Stevie Nicks", "Tom Petty"}, wantSorts: []string{"", ""}},
		{name: "sort split around an album artist holding a separator", artist: "Tom Petty & The Heartbreakers & Stevie Nicks", sort: "Petty, Tom & Heartbreakers, The & Nicks, Stevie", albumArtist: "Tom Petty & The Heartbreakers", want: []string{"Tom Petty & The Heartbreakers", "Stevie Nicks"}, wantSorts: []string{"Petty, Tom & Heartbreakers, The", "Nicks, Stevie"}},
		{name: "the album artist's own sort sorts no guest", artist: "Tom Petty & The Heartbreakers & Stevie Nicks", sort: "Tom Petty & The Heartbreakers", albumArtist: "Tom Petty & The Heartbreakers", want: []string{"Tom Petty & The Heartbreakers", "Stevie Nicks"}, wantSorts: []string{"", ""}},
		{name: "positional sort beside a separator album artist and a clause", artist: "Tom Petty & The Heartbreakers & Stevie Nicks feat. Joe Walsh", sort: "Petty, Tom & Heartbreakers, The & Nicks, Stevie & Walsh, Joe", albumArtist: "Tom Petty & The Heartbreakers", want: []string{"Tom Petty & The Heartbreakers", "Stevie Nicks", "Joe Walsh"}, wantSorts: []string{"Petty, Tom & Heartbreakers, The", "Nicks, Stevie", "Walsh, Joe"}},
		{name: "an album artist listing artists beside a one-word guest", artist: "Tony Bennett, Lady Gaga & Bono", albumArtist: "Tony Bennett, Lady Gaga", want: []string{"Tony Bennett", "Lady Gaga", "Bono"}},
		{name: "the ARTISTS lead is the main part", artist: "Duke Ellington & The Washingtonians", albumArtist: "Duke Ellington", lead: "Duke Ellington & The Washingtonians", want: []string{"Duke Ellington & The Washingtonians"}},
		{name: "the ARTISTS lead beside a guest", artist: "Tom Petty & The Heartbreakers & Stevie Nicks", albumArtist: "Tom Petty", lead: "Tom Petty & The Heartbreakers", want: []string{"Tom Petty & The Heartbreakers", "Stevie Nicks"}},
		{name: "the ARTISTS lead leaves the album artist to a featured clause", artist: "Tom Petty & The Heartbreakers feat. Anitta & Shakira", albumArtist: "Anitta", lead: "Tom Petty & The Heartbreakers", want: []string{"Tom Petty & The Heartbreakers", "Anitta", "Shakira"}},
		{name: "a one-name ARTISTS lead anchors nothing", artist: "Anitta & Shakira", lead: "Anitta", want: []string{"Anitta & Shakira"}},
		{name: "a known name with guests shares its sort by widths", artist: "Sonny & Cher feat. Guest", sort: "Sonny & Cher & Guest", want: []string{"Sonny & Cher", "Guest"}, wantSorts: []string{"Sonny & Cher", "Guest"}},
		{name: "a leader's family", artist: "Willie Nelson & Family", albumArtist: "Willie Nelson", want: []string{"Willie Nelson & Family"}},
		{name: "a leader's unnamed orchestra", artist: "Glenn Miller & Orchestra", albumArtist: "Glenn Miller", want: []string{"Glenn Miller & Orchestra"}},
		{name: "a leader's group after The", artist: "Bob Dylan & The Band", albumArtist: "Bob Dylan", want: []string{"Bob Dylan & The Band"}},
		{name: "an album artist named like a group", artist: "Bob Dylan & The Band", albumArtist: "The Band", want: []string{"Bob Dylan", "The Band"}},
		{name: "a leader's named band is an artist", artist: "Gladys Knight & The Pips", albumArtist: "Gladys Knight", want: []string{"Gladys Knight", "The Pips"}},
		{name: "an ARTISTS lead that lists artists anchors nothing", artist: "Tony Bennett, Lady Gaga", lead: "Tony Bennett, Lady Gaga", want: []string{"Tony Bennett", "Lady Gaga"}},
		{name: "an ARTISTS lead and an album artist that list the same artists", artist: "Tony Bennett, Lady Gaga", albumArtist: "Tony Bennett, Lady Gaga", lead: "Tony Bennett, Lady Gaga", want: []string{"Tony Bennett", "Lady Gaga"}},
		{name: "a known name its sort writes without &", artist: "Kool & The Gang feat. Guest", sort: "Kool and the Gang & Guest", want: []string{"Kool & The Gang", "Guest"}, wantSorts: []string{"Kool and the Gang", "Guest"}},
		{name: "a known name's own sort sorts no guest", artist: "Kool & The Gang feat. Guest", sort: "Kool & The Gang", want: []string{"Kool & The Gang", "Guest"}, wantSorts: []string{"Kool & The Gang", ""}},
		{name: "an album artist holding a comma shares its sort with a guest", artist: "Emerson, Lake & Powell feat. Guest Name", sort: "Emerson, Lake & Powell & Name, Guest", albumArtist: "Emerson, Lake & Powell", want: []string{"Emerson, Lake & Powell", "Guest Name"}, wantSorts: []string{"Emerson, Lake & Powell", "Name, Guest"}},
		{name: "an album artist with a separator its sort writes another way", artist: "Tom Petty & The Heartbreakers feat. Stevie Nicks", sort: "Petty, Tom and the Heartbreakers & Nicks, Stevie", albumArtist: "Tom Petty & The Heartbreakers", want: []string{"Tom Petty & The Heartbreakers", "Stevie Nicks"}, wantSorts: []string{"Petty, Tom and the Heartbreakers", "Nicks, Stevie"}},
		{name: "a leader's orchestra in a comma list", artist: "Duke Ellington & His Orchestra, Ella Fitzgerald", want: []string{"Duke Ellington & His Orchestra", "Ella Fitzgerald"}},
		{name: "a leader's orchestra in a comma list on the leader's album", artist: "Duke Ellington & His Orchestra, Ella Fitzgerald", albumArtist: "Duke Ellington", want: []string{"Duke Ellington & His Orchestra", "Ella Fitzgerald"}},
		{name: "a leader's orchestra in a comma list that is the album artist", artist: "Duke Ellington & His Orchestra, Ella Fitzgerald", albumArtist: "Duke Ellington & His Orchestra, Ella Fitzgerald", want: []string{"Duke Ellington & His Orchestra", "Ella Fitzgerald"}},
		{name: "a leader's orchestra in a comma list takes two sort values", artist: "Duke Ellington & His Orchestra, Ella Fitzgerald", sort: "Ellington, Duke & His Orchestra & Fitzgerald, Ella", want: []string{"Duke Ellington & His Orchestra", "Ella Fitzgerald"}, wantSorts: []string{"Ellington, Duke & His Orchestra", "Fitzgerald, Ella"}},
		{name: "a leader's one-word group in a comma list", artist: "Willie Nelson & Family, Guest Name", want: []string{"Willie Nelson & Family", "Guest Name"}},
		{name: "a leader's group after a list", artist: "Tony Bennett, Lady Gaga & Friends", want: []string{"Tony Bennett", "Lady Gaga & Friends"}},
		{name: "a group word after a comma joins nothing", artist: "Willie Nelson, Family", want: []string{"Willie Nelson, Family"}},
		{name: "an album artist named like a group in a comma list", artist: "Bob Dylan & The Band, Guest Name", albumArtist: "The Band", want: []string{"Bob Dylan", "The Band", "Guest Name"}},
		{name: "a group word that opens the album artist's name", artist: "Bob Dylan & The Band & The Staples", albumArtist: "The Band & The Staples", want: []string{"Bob Dylan", "The Band & The Staples"}},
		{name: "a known name takes the group after it", artist: "Kool & The Gang & Friends, Guest Name", want: []string{"Kool & The Gang & Friends", "Guest Name"}},
		{name: "a guest's group on the album artist's album", artist: "Anitta, Shakira & Friends", albumArtist: "Anitta", want: []string{"Anitta", "Shakira & Friends"}},
		{name: "a leader's group beside a guest on the leader's album", artist: "Anitta & Friends & Shakira", albumArtist: "Anitta", want: []string{"Anitta & Friends & Shakira"}},
		{name: "an ARTISTS lead with a leader's orchestra beside a guest", artist: "Duke Ellington & His Orchestra & Ella Fitzgerald", albumArtist: "Duke Ellington", lead: "Duke Ellington & His Orchestra", want: []string{"Duke Ellington & His Orchestra", "Ella Fitzgerald"}},
		{name: "a leader's orchestra with a guest shares its sort by widths", artist: "Duke Ellington & His Orchestra feat. Ella Fitzgerald", sort: "Ellington, Duke & His Orchestra & Fitzgerald, Ella", albumArtist: "Duke Ellington", want: []string{"Duke Ellington & His Orchestra", "Ella Fitzgerald"}, wantSorts: []string{"Ellington, Duke & His Orchestra", "Fitzgerald, Ella"}},
		{name: "text after a bracketed clause that is no credit keeps the lead's sort", artist: "Kelly Clarkson (feat. Vince Gill) [Live]", sort: "Clarkson, Kelly", want: []string{"Kelly Clarkson [Live]", "Vince Gill"}, wantSorts: []string{"Clarkson, Kelly", ""}},
		{name: "a sort list beside a name a clause interrupts sorts none", artist: "Kelly Clarkson (feat. Vince Gill) [Live]", sort: "Clarkson, Kelly & Gill, Vince", want: []string{"Kelly Clarkson [Live]", "Vince Gill"}, wantSorts: []string{"", ""}},
		{name: "a one-value sort beside main credits a clause moved sorts none", artist: "Alpha One (feat. Beta Two), Gamma Three", sort: "One, Alpha", want: []string{"Alpha One", "Gamma Three", "Beta Two"}, wantSorts: []string{"", "", ""}},
		{name: "an Oxford comma list's sort", artist: "Alpha One, Beta Two, & Gamma Three", sort: "Alpha One, Beta Two, & Gamma Three", want: []string{"Alpha One", "Beta Two", "Gamma Three"}, wantSorts: []string{"Alpha One", "Beta Two", "Gamma Three"}},
		{name: "a name that opens with &", artist: "& Juliet Cast, Guest Name", want: []string{"& Juliet Cast", "Guest Name"}},
		{name: "the album artist splits a featured clause beside an ARTISTS lead", artist: "Duke Ellington & The Washingtonians feat. Ella Fitzgerald & Louis Armstrong", albumArtist: "Ella Fitzgerald", lead: "Duke Ellington & The Washingtonians", want: []string{"Duke Ellington & The Washingtonians", "Ella Fitzgerald", "Louis Armstrong"}},
		{name: "an album artist holding a comma beside a guest and a clause", artist: "ACME, Inc. & Guest Name feat. Other Name", sort: "ACME, Inc. & Name, Guest & Name, Other", albumArtist: "ACME, Inc.", want: []string{"ACME, Inc.", "Guest Name", "Other Name"}, wantSorts: []string{"ACME, Inc.", "Name, Guest", "Name, Other"}},
		{name: "a known name's inverted sort sorts no guest", artist: "Simon & Garfunkel feat. Guest", sort: "Simon, Paul & Garfunkel, Art", want: []string{"Simon & Garfunkel", "Guest"}, wantSorts: []string{"Simon, Paul & Garfunkel, Art", ""}},
		{name: "a leader's group after an Oxford comma list", artist: "Tony Bennett, Lady Gaga, & Friends", want: []string{"Tony Bennett", "Lady Gaga & Friends"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveTrackMusicians(tc.artist, tc.sort, tc.listed, tc.oneArtist, newCreditAnchors(tc.albumArtist, tc.lead))
			names := make([]string, len(got))
			sorts := make([]string, len(got))
			for i, musician := range got {
				names[i], sorts[i] = musician.name, musician.sortName
			}
			if !slices.Equal(names, tc.want) {
				t.Fatalf("credits = %q, want %q", names, tc.want)
			}
			if tc.wantSorts != nil && !slices.Equal(sorts, tc.wantSorts) {
				t.Fatalf("sorts = %q, want %q", sorts, tc.wantSorts)
			}
		})
	}
}
