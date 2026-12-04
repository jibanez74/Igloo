package music

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/scannertest"
)

func TestProcessMusicBatchSplitsCompoundArtistsIntoTrackMusicians(t *testing.T) {
	app := setupMusicScanner(t)

	trackPath := filepath.Join(t.TempDir(), "Compound Artists.m4a")
	app.ffprobe = newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{
		trackPath: testMusicMetadataWithTags(ffprobe.FormatTags{
			Title:  "Compound Artists",
			Artist: "Artist One & Artist Two, Artist One",
			Album:  "Compound Album",
			Genre:  "Indie",
		}),
	})

	scanned, skipped, errCount := app.processMusicBatchForTest(t, context.Background(), []scanner.ScanFile{
		{Path: trackPath, Ext: "m4a", Size: 5},
	})
	if scanned != 1 || skipped != 0 || errCount != 0 {
		t.Fatalf("scan result scanned=%d skipped=%d errors=%d, want 1/0/0", scanned, skipped, errCount)
	}

	got := scannertest.CountRows(t, app.tx.DB, "SELECT COUNT(*) FROM musicians WHERE name IN (?, ?)", "Artist One", "Artist Two")
	if got != 2 {
		t.Fatalf("split musician count = %d, want 2", got)
	}

	var primaryArtist string
	err := app.tx.DB.QueryRow(`
		SELECT m.name
		FROM tracks AS t
		INNER JOIN musicians AS m ON m.id = t.musician_id
		WHERE t.file_path = ?
	`, trackPath).Scan(&primaryArtist)
	if err != nil {
		t.Fatalf("get primary artist: %v", err)
	}
	if primaryArtist != "Artist One" {
		t.Fatalf("primary artist = %q, want Artist One", primaryArtist)
	}

	got = scannertest.CountRows(t, app.tx.DB, `
		SELECT COUNT(*)
		FROM track_musicians AS tm
		INNER JOIN tracks AS t ON t.id = tm.track_id
		INNER JOIN musicians AS m ON m.id = tm.musician_id
		WHERE t.file_path = ? AND m.name IN (?, ?)
	`, trackPath, "Artist One", "Artist Two")
	if got != 2 {
		t.Fatalf("track_musicians split artist count = %d, want 2", got)
	}

	got = scannertest.CountRows(t, app.tx.DB, `
		SELECT COUNT(*)
		FROM musician_albums AS ma
		INNER JOIN musicians AS m ON m.id = ma.musician_id
		INNER JOIN albums AS a ON a.id = ma.album_id
		WHERE a.title = ? AND m.name IN (?, ?)
	`, "Compound Album", "Artist One", "Artist Two")
	if got != 2 {
		t.Fatalf("musician_albums split artist count = %d, want 2", got)
	}
}

func TestSplitCompoundArtistCreditsPreservesSuffixes(t *testing.T) {
	credits := parseCompoundArtistCredits("Anthony Ramos, Okieriete Onaodowan, Daveed Diggs, Lin-Manuel Miranda & Leslie Odom, Jr.")
	want := []string{
		"Anthony Ramos",
		"Okieriete Onaodowan",
		"Daveed Diggs",
		"Lin-Manuel Miranda",
		"Leslie Odom, Jr.",
	}
	if !slices.Equal(credits.parts, want) {
		t.Fatalf("parts = %#v, want %#v", credits.parts, want)
	}
	if !shouldSplitCompoundArtistCredits(credits) {
		t.Fatal("expected Hamilton-style credits to split locally")
	}

	// A suffix followed by " & " still belongs to the name before it.
	for input, want := range map[string][]string{
		"Leslie Odom, Jr. & Lin-Manuel Miranda": {"Leslie Odom, Jr.", "Lin-Manuel Miranda"},
		`Christopher Jackson, Lin-Manuel Miranda, Leslie Odom, Jr. & Original Broadway Cast of "Hamilton"`: {
			"Christopher Jackson", "Lin-Manuel Miranda", "Leslie Odom, Jr.", `Original Broadway Cast of "Hamilton"`,
		},
		"Leslie Odom, Jr., Anthony Ramos & Daveed Diggs": {"Leslie Odom, Jr.", "Anthony Ramos", "Daveed Diggs"},
	} {
		credits = parseCompoundArtistCredits(input)
		if !slices.Equal(credits.parts, want) || !shouldSplitCompoundArtistCredits(credits) {
			t.Fatalf("%q: parts = %#v, want %#v split locally", input, credits.parts, want)
		}
	}

	credits = parseCompoundArtistCredits("Earth, Wind & Fire")
	if shouldSplitCompoundArtistCredits(credits) {
		t.Fatal("expected single-word comma/ampersand band name to stay combined locally")
	}
}

func TestProcessMusicBatchKeepsAmpersandOnlyArtistCombinedOffline(t *testing.T) {
	app := setupMusicScanner(t)

	trackPath := filepath.Join(t.TempDir(), "Ampersand Artist.m4a")
	app.ffprobe = newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{
		trackPath: testMusicMetadataWithTags(ffprobe.FormatTags{
			Title:  "Ampersand Artist",
			Artist: "Brooks & Dunn",
		}),
	})

	scanned, skipped, errCount := app.processMusicBatchForTest(t, context.Background(), []scanner.ScanFile{
		{Path: trackPath, Ext: "m4a", Size: 5},
	})
	if scanned != 1 || skipped != 0 || errCount != 0 {
		t.Fatalf("scan result scanned=%d skipped=%d errors=%d, want 1/0/0", scanned, skipped, errCount)
	}

	got := scannertest.CountRows(t, app.tx.DB, "SELECT COUNT(*) FROM musicians WHERE name = ?", "Brooks & Dunn")
	if got != 1 {
		t.Fatalf("combined musician count = %d, want 1", got)
	}
	got = scannertest.CountRows(t, app.tx.DB, "SELECT COUNT(*) FROM musicians WHERE name IN (?, ?)", "Brooks", "Dunn")
	if got != 0 {
		t.Fatalf("split musician count = %d, want 0", got)
	}
	got = scannertest.CountRows(t, app.tx.DB, `
		SELECT COUNT(*)
		FROM track_musicians AS tm
		INNER JOIN tracks AS t ON t.id = tm.track_id
		INNER JOIN musicians AS m ON m.id = tm.musician_id
		WHERE t.file_path = ? AND m.name = ?
	`, trackPath, "Brooks & Dunn")
	if got != 1 {
		t.Fatalf("combined track_musicians count = %d, want 1", got)
	}
}

// One MusicBrainz artist id keeps a comma credit whole when the tag shows
// every id, as Vorbis comments do; an MP4 or MP3 tag shows ffprobe's first
// value only, so its one id says nothing, and two ids say two artists.
func TestOneArtistIDKeepsACreditWhole(t *testing.T) {
	const credit = "Peter Gabriel, Kate Bush"
	gabriel, bush := testArtistMBID("Peter Gabriel"), testArtistMBID("Kate Bush")
	for _, tc := range []struct {
		name, ext, ids string
		want           []string
	}{
		{"one id in a Vorbis comment", "flac", gabriel, []string{credit}},
		{"one id in an MP4 tag", "m4a", gabriel, []string{"Kate Bush", "Peter Gabriel"}},
		{"two ids in a Vorbis comment", "flac", gabriel + ";" + bush, []string{"Kate Bush", "Peter Gabriel"}},
		{"no id", "flac", "", []string{"Kate Bush", "Peter Gabriel"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := setupMusicScanner(t)
			path := filepath.Join(t.TempDir(), "track."+tc.ext)
			s.ffprobe = &scannertest.CountingProbe{Default: testMusicMetadataWithTags(ffprobe.FormatTags{Title: "Don't Give Up", Artist: credit, MusicBrainzArtistID: tc.ids})}
			n, _, failures := s.processMusicFixtureBatch(t, context.Background(), newMusicScanContext(nil), []scanner.ScanFile{{Path: path, Ext: tc.ext, Size: 1}})
			if n != 1 || failures != 0 {
				t.Fatalf("scanned=%d failures=%d", n, failures)
			}
			if got := trackCreditNames(t, s); !slices.Equal(got, tc.want) {
				t.Fatalf("credits = %q, want %q", got, tc.want)
			}
		})
	}
}

// trackCreditNames lists every track credit's artist name, sorted.
func trackCreditNames(t *testing.T, s *Scanner) []string {
	t.Helper()
	rows, err := s.tx.DB.Query("SELECT m.name FROM track_musicians tm JOIN musicians m ON m.id = tm.musician_id ORDER BY m.name")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var credits []string
	for rows.Next() {
		var name string
		err = rows.Scan(&name)
		if err != nil {
			t.Fatal(err)
		}
		credits = append(credits, name)
	}
	err = rows.Err()
	if err != nil {
		t.Fatal(err)
	}
	return credits
}

func TestProcessMusicBatchRemovesStaleTrackMusiciansOnRescan(t *testing.T) {
	app := setupMusicScanner(t)

	trackPath := filepath.Join(t.TempDir(), "Changed Artist.m4a")
	ffprobeStub := newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{
		trackPath: testMusicMetadataWithTags(ffprobe.FormatTags{
			Title:  "Changed Artist",
			Artist: "Artist One & Artist Two, Artist One",
		}),
	})
	app.ffprobe = ffprobeStub

	scanned, skipped, errCount := app.processMusicBatchForTest(t, context.Background(), []scanner.ScanFile{
		{Path: trackPath, Ext: "m4a", Size: 5},
	})
	if scanned != 1 || skipped != 0 || errCount != 0 {
		t.Fatalf("first scan result scanned=%d skipped=%d errors=%d, want 1/0/0", scanned, skipped, errCount)
	}

	ffprobeStub.results[trackPath] = testMusicMetadataWithTags(ffprobe.FormatTags{
		Title:  "Changed Artist",
		Artist: "Solo Artist",
	})

	scanned, skipped, errCount = app.processMusicBatchForTest(t, context.Background(), []scanner.ScanFile{
		{Path: trackPath, Ext: "m4a", Size: 8},
	})
	if scanned != 1 || skipped != 0 || errCount != 0 {
		t.Fatalf("second scan result scanned=%d skipped=%d errors=%d, want 1/0/0", scanned, skipped, errCount)
	}

	got := scannertest.CountRows(t, app.tx.DB, `
		SELECT COUNT(*)
		FROM track_musicians AS tm
		INNER JOIN tracks AS t ON t.id = tm.track_id
		INNER JOIN musicians AS m ON m.id = tm.musician_id
		WHERE t.file_path = ? AND m.name = ?
	`, trackPath, "Solo Artist")
	if got != 1 {
		t.Fatalf("solo track_musicians count = %d, want 1", got)
	}
	got = scannertest.CountRows(t, app.tx.DB, `
		SELECT COUNT(*)
		FROM track_musicians AS tm
		INNER JOIN tracks AS t ON t.id = tm.track_id
		INNER JOIN musicians AS m ON m.id = tm.musician_id
		WHERE t.file_path = ? AND m.name IN (?, ?)
	`, trackPath, "Artist One", "Artist Two")
	if got != 0 {
		t.Fatalf("stale split track_musicians count = %d, want 0", got)
	}
}

func TestArtistSuffixCredits(t *testing.T) {
	for _, suffix := range []string{"Jr", "Sr", "II", "III", "IV", "V", "Vi"} {
		for _, value := range []string{suffix, strings.ToLower(suffix), " \t" + strings.ToUpper(suffix) + " \t"} {
			for _, period := range []string{"", "."} {
				credit := strings.TrimSpace(value) + period
				input := "Artist, " + " \t" + credit + " \t"
				want := []string{"Artist, " + credit}
				if period == "" && (suffix == "V" || suffix == "Vi") {
					want = []string{"Artist", credit}
				}
				t.Run(input, func(t *testing.T) {
					got := parseCompoundArtistCredits(input)
					if !slices.Equal(got.parts, want) {
						t.Fatalf("parts = %q, want %q", got.parts, want)
					}
				})
			}
		}
	}
}

// A comma credit whose second name is one bare word, as a name suffix can
// be, stays whole.
func TestBareArtistCreditsStayWhole(t *testing.T) {
	for _, second := range []string{"V", "Vi"} {
		t.Run(second, func(t *testing.T) {
			s := setupMusicScanner(t)
			combined := "Jungkook, " + second
			scanTaggedTrack(t, s, newMusicScanContext(nil), filepath.Join(t.TempDir(), "track.m4a"), 1, ffprobe.FormatTags{Title: "Track", Artist: combined})
			if got := trackCreditNames(t, s); !slices.Equal(got, []string{combined}) {
				t.Fatalf("credits = %q, want %q whole", got, combined)
			}
		})
	}
}

func TestArtistSortCreditPositions(t *testing.T) {
	cases := []struct {
		value string
		count int
		want  []string
	}{
		{"Ramos, Anthony & Odom, Leslie, Jr.", 2, []string{"Ramos, Anthony", "Odom, Leslie, Jr."}},
		{"Same & Same", 2, []string{"Same", "Same"}},
		{" & Middle & ", 3, []string{"", "Middle", ""}},
		{"& Middle &", 3, []string{"", "Middle", ""}},
		{"First, , Third", 3, []string{"First", "", "Third"}},
		{"First, Jr., Second", 2, []string{"First, Jr.", "Second"}},
		{"First, Jr. & Second, III", 2, []string{"First, Jr.", "Second, III"}},
		{"First One, Second Two, Jr. & Third Three", 3, []string{"First One", "Second Two, Jr.", "Third Three"}},
		{"Last, First, Other, Second", 2, nil},
		{"One & Two & Three", 2, nil},
	}
	for _, tc := range cases {
		got := parseArtistSortCredits(tc.value, tc.count)
		if !slices.Equal(got, tc.want) {
			t.Fatalf("%q: %q, want %q", tc.value, got, tc.want)
		}
	}
	credits := parseCompoundArtistCredits("Artist One, Artist Two, Artist One")
	if !slices.Equal(credits.occurrences, []string{"Artist One", "Artist Two", "Artist One"}) || len(credits.parts) != 2 {
		t.Fatalf("occurrences lost: %+v", credits)
	}
}

func TestSplitFeaturedFindsEveryMarker(t *testing.T) {
	cases := []struct {
		value, main, featured string
	}{
		{"Juanes feat. Nelly Furtado", "Juanes", "Nelly Furtado"},
		{"Juanes Feat. Nelly Furtado", "Juanes", "Nelly Furtado"},
		{"Juanes feat Nelly Furtado", "Juanes feat Nelly Furtado", ""},
		{"Little Feat & Friends", "Little Feat & Friends", ""},
		{"Juanes ft. Nelly Furtado", "Juanes", "Nelly Furtado"},
		{"Juanes featuring Nelly Furtado", "Juanes", "Nelly Furtado"},
		{"Juanes FEATURING Nelly Furtado", "Juanes", "Nelly Furtado"},
		{"Juanes (feat. Nelly Furtado)", "Juanes", "Nelly Furtado"},
		{"Juanes [ft. Nelly Furtado]", "Juanes", "Nelly Furtado"},
		{"Juanes(feat. Nelly Furtado)", "Juanes", "Nelly Furtado"},
		{"A & B feat. C, D", "A & B", "C, D"},
		{"Featherstone", "Featherstone", ""},
		{"The Featherstones feat", "The Featherstones feat", ""},
		{"Soft Cell", "Soft Cell", ""},
		{"Left Boy", "Left Boy", ""},
		{"Craft Spells", "Craft Spells", ""},
		{"feat. Nobody", "feat. Nobody", ""},
		{"Juanes feat. ", "Juanes feat.", ""},
		{"Earth, Wind & Fire", "Earth, Wind & Fire", ""},
		{"Lead (feat. Guest (UK))", "Lead", "Guest (UK)"},
		{"A (feat. B) & C", "A & C", "B"},
		{"A (feat. B), C", "A, C", "B"},
		{"A [ft. B] C", "A C", "B"},
		{"A (feat. B", "A", "B"},
		{"A (feat. B) & C (feat. D)", "A & C", "B & D"},
		{"A (feat. B) (feat. C)", "A", "B & C"},
		{"A feat. B (feat. C)", "A", "B & C"},
		{"(feat. B) C", "(feat. B) C", ""},
	}
	for _, tc := range cases {
		main, featured := splitFeatured(tc.value)
		if main != tc.main || featured != tc.featured {
			t.Errorf("splitFeatured(%q) = %q, %q, want %q, %q", tc.value, main, featured, tc.main, tc.featured)
		}
	}
}

func TestFeaturedClausesKeepTheTagOrder(t *testing.T) {
	main, clauses := featuredClauses("A (feat. B) & C [ft. D, E]")
	if main != "A & C" || !slices.Equal(clauses, []string{"B", "D, E"}) {
		t.Fatalf("featuredClauses = %q, %q", main, clauses)
	}
	moved := map[string]bool{
		"A feat. B":                 false,
		"A & C (feat. B)":           false,
		"A (feat. B) (feat. C)":     false,
		"A (feat. B), C":            true,
		"A (feat. B) & C (feat. D)": true,
		"Simon & Garfunkel":         false,
		// "ring" must not be found inside the marker.
		"Lead Artist (featuring Guest Artist), Ring": true,
		// Nothing split: a credit that keeps its marker is never moved.
		"(feat. B) C": false,
	}
	for tag, want := range moved {
		if featuredCreditsMoved(tag) != want {
			t.Errorf("featuredCreditsMoved(%q) = %v, want %v", tag, !want, want)
		}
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
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			main, clauses := featuredSorts(tc.sort, tc.tag, tc.main, tc.clauses)
			if main != tc.wantMain || !slices.Equal(clauses, tc.wantClauses) {
				t.Errorf("featuredSorts = %q, %q, want %q, %q", main, clauses, tc.wantMain, tc.wantClauses)
			}
		})
	}
}

func TestCompoundCreditsFindAKnownNameRepeated(t *testing.T) {
	credits := compoundCredits("Simon & Garfunkel, Guest, Simon & Garfunkel", "")
	if !slices.Equal(credits.parts, []string{"Simon & Garfunkel", "Guest"}) || !credits.hasDuplicate {
		t.Fatalf("parts = %q, duplicate = %v, want one Simon & Garfunkel and a duplicate", credits.parts, credits.hasDuplicate)
	}
	if len(credits.occurrences) != 3 {
		t.Fatalf("occurrences = %q, want all three in the tag's order", credits.occurrences)
	}
	if !shouldSplitCompoundArtistCredits(credits) {
		t.Fatal("a repeated known name does not split locally, unlike any other repeated credit")
	}
}

func TestCompoundCreditsKeepKnownNamesWhole(t *testing.T) {
	cases := map[string][]string{
		"Earth, Wind & Fire":                {"Earth, Wind & Fire"},
		"simon & garfunkel":                 {"simon & garfunkel"},
		"Artist One & Artist Two":           {"Artist One", "Artist Two"},
		"Gamma Delta, Epsilon Zeta feat. O": {"Gamma Delta", "Epsilon Zeta feat. O"},
		"Guest, Simon & Garfunkel":          {"Guest", "Simon & Garfunkel"},
		"Earth, Wind & Fire & Guest Star":   {"Earth, Wind & Fire", "Guest Star"},
		"Artist One, Earth, Wind & Fire":    {"Artist One", "Earth, Wind & Fire"},
		"Simon & Garfunkel, Hall & Oates":   {"Simon & Garfunkel", "Hall & Oates"},
		"Earth, Wind":                       {"Earth", "Wind"},
	}
	for value, want := range cases {
		got := compoundCredits(value, "").parts
		if !slices.Equal(got, want) {
			t.Errorf("compoundCredits(%q).parts = %q, want %q", value, got, want)
		}
	}
}

// A credit naming the track's album artist beside others is a guest on the
// artist's own album, so it splits whatever the compound rule says; a credit
// that is the album artist, or names none, keeps the compound rule.
func TestAlbumArtistAnchorsACompoundCredit(t *testing.T) {
	for _, tc := range []struct {
		name, artist, sort, albumArtist string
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveTrackMusicians(tc.artist, tc.sort, tc.listed, tc.oneArtist, tc.albumArtist)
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

// A scanned guest track on the artist's album credits both artists, the
// first named as the track's artist, with no row for the duet.
func TestProcessMusicBatchSplitsAGuestCreditOnTheAlbumArtistsAlbum(t *testing.T) {
	s := setupMusicScanner(t)
	path := filepath.Join(t.TempDir(), "track.m4a")
	scanTaggedTrack(t, s, newMusicScanContext(nil), path, 1, ffprobe.FormatTags{Title: "Because of You", Artist: "Kelly Clarkson & Reba McEntire", AlbumArtist: "Reba McEntire", Album: "Reba Duets"})
	if got, want := trackCreditNames(t, s), []string{"Kelly Clarkson", "Reba McEntire"}; !slices.Equal(got, want) {
		t.Fatalf("credits = %q, want %q", got, want)
	}
	var primary string
	err := s.tx.DB.QueryRow("SELECT m.name FROM tracks t JOIN musicians m ON m.id = t.musician_id WHERE t.file_path = ?", path).Scan(&primary)
	if err != nil {
		t.Fatal(err)
	}
	if primary != "Kelly Clarkson" {
		t.Fatalf("track artist = %q, want Kelly Clarkson", primary)
	}
	if n := scannertest.CountRows(t, s.tx.DB, "SELECT COUNT(*) FROM musicians WHERE name = ?", "Kelly Clarkson & Reba McEntire"); n != 0 {
		t.Fatalf("duet musician rows = %d, want 0", n)
	}
}

// A single ARTISTS value that is the whole credit names one artist, so the
// album artist does not split it.
func TestProcessMusicBatchKeepsACreditTheARTISTSTagNamesWhole(t *testing.T) {
	s := setupMusicScanner(t)
	scanTaggedTrack(t, s, newMusicScanContext(nil), filepath.Join(t.TempDir(), "track.m4a"), 1, ffprobe.FormatTags{Title: "Take the A Train", Artist: "Duke Ellington & The Washingtonians", Artists: "Duke Ellington & The Washingtonians", AlbumArtist: "Duke Ellington", Album: "Early Ellington"})
	if got, want := trackCreditNames(t, s), []string{"Duke Ellington & The Washingtonians"}; !slices.Equal(got, want) {
		t.Fatalf("credits = %q, want %q", got, want)
	}
}

// The single ARTISTS value names the lead, so it keeps a compound main part
// whole beside a featured artist too.
func TestProcessMusicBatchKeepsTheARTISTSLeadWholeBesideAGuest(t *testing.T) {
	s := setupMusicScanner(t)
	scanTaggedTrack(t, s, newMusicScanContext(nil), filepath.Join(t.TempDir(), "track.m4a"), 1, ffprobe.FormatTags{Title: "Take the A Train", Artist: "Duke Ellington & The Washingtonians feat. Ella Fitzgerald", Artists: "Duke Ellington & The Washingtonians", AlbumArtist: "Duke Ellington", Album: "Early Ellington"})
	if got, want := trackCreditNames(t, s), []string{"Duke Ellington & The Washingtonians", "Ella Fitzgerald"}; !slices.Equal(got, want) {
		t.Fatalf("credits = %q, want %q", got, want)
	}
}

// Two MusicBrainz artist ids in a Vorbis list, which keeps every id, pair with
// the two credits the anchor gives.
func TestAnchoredCreditsPairTheirArtistIDs(t *testing.T) {
	s := setupMusicScanner(t)
	anitta, shakira := testArtistMBID("Anitta"), testArtistMBID("Shakira")
	s.ffprobe = &scannertest.CountingProbe{Default: testMusicMetadataWithTags(ffprobe.FormatTags{Title: "Choka Choka", Artist: "Anitta & Shakira", AlbumArtist: "Anitta", Album: "EQUILIBRIVM", MusicBrainzArtistID: anitta + ";" + shakira})}
	path := filepath.Join(t.TempDir(), "track.flac")
	n, _, failures := s.processMusicFixtureBatch(t, context.Background(), newMusicScanContext(nil), []scanner.ScanFile{{Path: path, Ext: "flac", Size: 1}})
	if n != 1 || failures != 0 {
		t.Fatalf("scanned=%d failures=%d", n, failures)
	}
	for name, id := range map[string]string{"Anitta": anitta, "Shakira": shakira} {
		n := scannertest.CountRows(t, s.tx.DB, "SELECT COUNT(*) FROM music_credit_ids c JOIN musicians m ON m.id = c.musician_id WHERE m.name = ? AND c.musicbrainz_id = ?", name, id)
		if n != 1 {
			t.Fatalf("%s credit ids with %s = %d, want 1", name, id, n)
		}
	}
}
