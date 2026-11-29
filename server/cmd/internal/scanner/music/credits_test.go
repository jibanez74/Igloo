package music

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/scannertest"
	spotifyapi "igloo/cmd/internal/spotify"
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
	if !shouldSplitCompoundArtistCreditsLocally(credits) {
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
		if !slices.Equal(credits.parts, want) || !shouldSplitCompoundArtistCreditsLocally(credits) {
			t.Fatalf("%q: parts = %#v, want %#v split locally", input, credits.parts, want)
		}
	}

	credits = parseCompoundArtistCredits("Earth, Wind & Fire")
	if shouldSplitCompoundArtistCreditsLocally(credits) {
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

func TestProcessMusicBatchSplitsAmpersandArtistAfterSpotifyNoMatch(t *testing.T) {
	app := setupMusicScanner(t)

	trackPath := filepath.Join(t.TempDir(), "Spotify Split Artist.m4a")
	app.ffprobe = newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{
		trackPath: testMusicMetadataWithTags(ffprobe.FormatTags{
			Title:  "Spotify Split Artist",
			Artist: "Artist One & Artist Two",
		}),
	})
	app.spotify = &musicScannerSpotifyStub{
		artistErr: &spotifyapi.MatchError{
			Info: spotifyapi.MatchDebugInfo{
				Lookup: "artist",
				Input:  "Artist One & Artist Two",
				Reason: "no_results",
			},
		},
	}

	scanned, skipped, errCount := app.processMusicBatchForTest(t, context.Background(), []scanner.ScanFile{
		{Path: trackPath, Ext: "m4a", Size: 5},
	})
	if scanned != 1 || skipped != 0 || errCount != 0 {
		t.Fatalf("scan result scanned=%d skipped=%d errors=%d, want 1/0/0", scanned, skipped, errCount)
	}

	got := scannertest.CountRows(t, app.tx.DB, "SELECT COUNT(*) FROM musicians WHERE name = ?", "Artist One & Artist Two")
	if got != 0 {
		t.Fatalf("combined musician count = %d, want 0", got)
	}
	got = scannertest.CountRows(t, app.tx.DB, "SELECT COUNT(*) FROM musicians WHERE name IN (?, ?)", "Artist One", "Artist Two")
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

func TestRepeatedCompoundCreditsFromPersistedMiss(t *testing.T) {
	fixtureDir := t.TempDir()
	musicDir := t.TempDir()
	s := setupMusicScanner(t)
	ctx := context.Background()
	combined := "One & Two"
	musicianIdentity, err := s.queries.UpsertMusician(ctx, database.UpsertMusicianParams{Name: combined, SortName: combined})
	if err != nil {
		t.Fatal(err)
	}
	musician, err := s.queries.GetMusicianByID(ctx, musicianIdentity.ID)
	if err != nil {
		t.Fatal(err)
	}
	err = s.queries.SaveMusicArtistIdentity(ctx, database.SaveMusicArtistIdentityParams{IdentityKey: scanner.NormalizedScanCacheKey(musician.Name), MusicianID: musician.ID})
	if err != nil {
		t.Fatal(err)
	}

	_, err = s.tx.DB.Exec("INSERT INTO music_provider_matches(provider, entity_type, entity_id, status, reason) VALUES ('spotify', 'musician', ?, 'unmatched', 'no_results')", musician.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.ffprobe = &scannertest.CountingProbe{Default: testMusicMetadataWithTags(ffprobe.FormatTags{Title: "Track", Artist: combined})}
	scan := newMusicScanContext(nil)
	for i := 0; i < 3; i++ {
		file := scanner.ScanFile{Path: fmt.Sprintf(musicDir+fixtureDir+"/%d.m4a", i), Ext: "m4a", Size: 1}
		scanned, _, failures := s.processMusicFixtureBatch(t, ctx, scan, []scanner.ScanFile{file})
		if scanned != 1 || failures != 0 {
			t.Fatalf("track %d: scanned=%d errors=%d", i, scanned, failures)
		}
		count := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM track_musicians tm JOIN musicians m ON m.id = tm.musician_id JOIN tracks t ON t.id = tm.track_id WHERE t.file_path = ? AND m.name IN ('One', 'Two')", file.Path)
		if count != 2 {
			t.Fatalf("track %d has %d split credits", i, count)
		}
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

func TestBareArtistCreditsAfterSpotifyNonMatch(t *testing.T) {
	fixtureDir := t.TempDir()
	for _, second := range []string{"V", "Vi"} {
		for _, reason := range []string{"offline", "no_results", "score_below_threshold"} {
			t.Run(second+"/"+reason, func(t *testing.T) {
				s := setupMusicScanner(t)
				combined := "Jungkook, " + second
				if reason != "offline" {
					s.spotify = &musicScannerSpotifyStub{artistErr: &spotifyapi.MatchError{Info: spotifyapi.MatchDebugInfo{Lookup: "artist", Input: combined, Reason: reason}}}
				}
				scanTaggedTrack(t, s, newMusicScanContext(nil), fixtureDir+"/track.m4a", 1, ffprobe.FormatTags{Title: "Track", Artist: combined})
				names := []string{combined}
				if reason != "offline" {
					names = []string{"Jungkook", second}
				}
				count := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM track_musicians")
				if count != len(names) {
					t.Fatalf("credit count = %d, want %d", count, len(names))
				}
				for _, name := range names {
					count = scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM track_musicians tm JOIN musicians m ON m.id=tm.musician_id WHERE m.name=?", name)
					if count != 1 {
						t.Fatalf("persisted credit %q count = %d", name, count)
					}
				}
			})
		}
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
		{"credits moved out of the tag order", "a & b & c", "A (feat. B), C", "A, C", []string{"B"}, "a & b & c", []string{""}},
		{"a clause count that differs", "a feat. b", "A (feat. B) (feat. C)", "A", []string{"B", "C"}, "a", []string{"", ""}},
		// A value for each name: the repeated guest comes before the main
		// credits it repeats, so sharing by position would shift them.
		{"a guest repeated before the main credits", "a & b & b & c", "A (feat. B), B & C", "A, B & C", []string{"B"}, "a & b & b & c", []string{""}},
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
	credits := compoundCredits("Simon & Garfunkel, Guest, Simon & Garfunkel")
	if !slices.Equal(credits.parts, []string{"Simon & Garfunkel", "Guest"}) || !credits.hasDuplicate {
		t.Fatalf("parts = %q, duplicate = %v, want one Simon & Garfunkel and a duplicate", credits.parts, credits.hasDuplicate)
	}
	if len(credits.occurrences) != 3 {
		t.Fatalf("occurrences = %q, want all three in the tag's order", credits.occurrences)
	}
	if !shouldSplitCompoundArtistCreditsLocally(credits) {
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
		got := compoundCredits(value).parts
		if !slices.Equal(got, want) {
			t.Errorf("compoundCredits(%q).parts = %q, want %q", value, got, want)
		}
	}
}
