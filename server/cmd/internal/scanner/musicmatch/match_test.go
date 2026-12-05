package musicmatch

import (
	"testing"
)

// The titles are the albums a first-result MusicBrainz search found nothing
// for in the evaluation library, most because the store's notes stayed in
// the query.
func TestParseTitleCutsTheEvaluationMisses(t *testing.T) {
	cases := []struct {
		title, core            string
		single, live, soundtrk bool
	}{
		{"Hell Right (feat. Trace Adkins) - Single", "Hell Right", true, false, false},
		{"The Joker And The Queen (feat. Taylor Swift) - Single", "The Joker And The Queen", true, false, false},
		{"Eachother (feat. Jackson Browne, Marcus King & Lucius) - Single", "Eachother", true, false, false},
		{"Despacito (feat. Daddy Yankee) - Single", "Despacito", true, false, false},
		{"Cheap Thrills (feat. Sean Paul) - Single", "Cheap Thrills", true, false, false},
		{"Pictures - Single", "Pictures", true, false, false},
		{"Pictures - Single [+ Digital Booklet]", "Pictures", true, false, false},
		{"World On Fire (feat. Myles Kennedy & The Conspirators)", "World On Fire", false, false, false},
		{"The Marshall Mathers LP2 (Deluxe)", "The Marshall Mathers LP2", false, false, false},
		{"El Concierto Acústico (Edición 20 Aniversario)", "El Concierto Acústico", false, false, false},
		{"Taylor Swift (Bonus Track Version)", "Taylor Swift", false, false, false},
		{"Red (Taylor’s Version) [+ A Message from Taylor]", "Red (Taylor’s Version)", false, false, false},
		{"The Life of a Showgirl + “A Look Behind the Curtain”", "The Life of a Showgirl", false, false, false},
		{"Primera Fila - La Oreja de Van Gogh (En Directo)", "Primera Fila - La Oreja de Van Gogh", false, true, false},
		{"MTV Unplugged: Maná (Live)", "MTV Unplugged: Maná", false, true, false},
		{"Acústico MTV (Live)", "Acústico MTV", false, true, false},
		{"Paula Fernandes (Ao Vivo de São Paulo)", "Paula Fernandes", false, true, false},
		{"Lilo & Stitch (Original Motion Picture Soundtrack)", "Lilo & Stitch", false, false, true},
		{"Hamilton: An American Musical (Original Broadway Cast Recording)", "Hamilton: An American Musical", false, false, true},
		{"The Lion King (Original 1997 Broadway Cast Recording)", "The Lion King", false, false, true},
		{"Who Wants to Be a Millionaire? (Original Television Series Soundtrack)", "Who Wants to Be a Millionaire?", false, false, true},
		{"Mount Pleasant (from The Park)", "Mount Pleasant", false, false, false},
		// What names the album itself stays.
		{"Happy Birthday! (Instrumental) - Single", "Happy Birthday! (Instrumental)", true, false, false},
		{"Lo Demas Es Plastico, v2.0", "Lo Demas Es Plastico, v2.0", false, false, false},
		{"Daytime Friends - The Very Best of Kenny Rogers", "Daytime Friends - The Very Best of Kenny Rogers", false, false, false},
		{"Oro - Lo Nuevo y Lo Mejor", "Oro - Lo Nuevo y Lo Mejor", false, false, false},
		{"Number 1's: '70s Pop", "Number 1's: '70s Pop", false, false, false},
		{"Red (Taylor's Version)", "Red (Taylor's Version)", false, false, false},
		{"(What's the Story) Morning Glory?", "(What's the Story) Morning Glory?", false, false, false},
		{"(Deluxe)", "(Deluxe)", false, false, false},
		{"Abbey Road (Remastered) (Super Deluxe Edition)", "Abbey Road", false, false, false},
	}
	for _, tc := range cases {
		got := ParseTitle(tc.title)
		want := Title{Core: tc.core, Single: tc.single, Live: tc.live, Soundtrack: tc.soundtrk}
		if got != want {
			t.Errorf("ParseTitle(%q) = %+v, want %+v", tc.title, got, want)
		}
	}
}

func TestKey(t *testing.T) {
	for in, want := range map[string]string{
		"Maná":                     "mana",
		"Simon & Garfunkel":        "simonandgarfunkel",
		"P!nk":                     "pnk",
		"Red (Taylor’s Version)":   "redtaylorsversion",
		"Red (Taylor's Version)":   "redtaylorsversion",
		"Ｆｕｌｌ ｗｉｄｔｈ":               "fullwidth",
		"Various Artists":          "variousartists",
		"Guns N' Roses + Friends":  "gunsnrosesandfriends",
		"  Sigur Rós — ( ) Takk… ": "sigurrostakk",
	} {
		if got := Key(in); got != want {
			t.Errorf("Key(%q) = %q, want %q", in, got, want)
		}
	}
}

func adele21(id string, tracks, year int) Candidate {
	return Candidate{ID: id, Title: "21", Artist: "Adele", ArtistIDs: []string{"adele"}, Tracks: tracks, Year: year, Official: true, Type: "album", Relevance: 100}
}

func TestBestPicksTheEditionWithTheLibrarysTrackCount(t *testing.T) {
	album := Album{Title: "21", Artist: "Adele", Tracks: 11, Year: 2011}
	candidates := []Candidate{adele21("bonus", 15, 2011), adele21("standard", 11, 2011), adele21("reissue", 11, 2020)}

	best, score, ok := Best(album, candidates)
	if !ok || best.ID != "standard" {
		t.Fatalf("best = %q (%d, %v), want the 11-track 2011 release over the first result", best.ID, score, ok)
	}
}

// The evaluation's editions: the group was found, but no release had the
// library's track count, so the nearest count must win over the first.
func TestBestPrefersTheNearestTrackCount(t *testing.T) {
	cases := []struct {
		name    string
		want    int
		offered []int
		pick    int
	}{
		{"Miedo Escenico", 13, []int{17, 12, 10}, 12},
		{"Blown Away", 15, []int{12, 23, 14}, 14},
		{"Golden Hour", 14, []int{13, 9}, 13},
		{"Greatest Hits...So Far!!!", 24, []int{15, 25}, 25},
		{"1989 (Deluxe Edition)", 19, []int{13, 16}, 16},
		{"folklore", 16, []int{17, 18}, 17},
		{"Help!", 16, []int{14, 4}, 14},
	}
	for _, tc := range cases {
		album := Album{Title: tc.name, Artist: "Artist", Tracks: tc.want}
		var candidates []Candidate
		for i, tracks := range tc.offered {
			candidates = append(candidates, Candidate{ID: string(rune('a' + i)), Title: tc.name, Artist: "Artist", Tracks: tracks, Official: true, Type: "album"})
		}
		best, _, ok := Best(album, candidates)
		if !ok || best.Tracks != tc.pick {
			t.Errorf("%s: picked %d tracks (%v), want %d", tc.name, best.Tracks, ok, tc.pick)
		}
	}
}

func TestScoreNeedsTheTitleAndTheArtist(t *testing.T) {
	album := Album{Title: "Red (Taylor’s Version) [+ A Message from Taylor]", Artist: "Taylor Swift", Tracks: 31}
	cases := []struct {
		candidate Candidate
		ok        bool
	}{
		{Candidate{Title: "Red (Taylor's Version)", Artist: "Taylor Swift"}, true},
		{Candidate{Title: "Red", Artist: "Taylor Swift"}, false},
		{Candidate{Title: "Red (Deluxe Edition)", Artist: "Taylor Swift"}, false},
		{Candidate{Title: "Red (Taylor's Version)", Artist: "Taylor Swift Karaoke Band"}, true},
		{Candidate{Title: "Red (Taylor's Version)", Artist: "The Piano Guys"}, false},
	}
	for _, tc := range cases {
		_, ok := Score(album, tc.candidate)
		if ok != tc.ok {
			t.Errorf("Score(%q by %q) ok = %v, want %v", tc.candidate.Title, tc.candidate.Artist, ok, tc.ok)
		}
	}
}

func TestArtistAgreement(t *testing.T) {
	cases := []struct {
		local     string
		ids       []string
		candidate Candidate
		ok        bool
	}{
		{"Blake Shelton", nil, Candidate{Title: "T", Artist: "Blake Shelton feat. Trace Adkins"}, true},
		{"Elton John & Tim Rice, Hans Zimmer", nil, Candidate{Title: "T", Artist: "Elton John"}, true},
		{"Maná", nil, Candidate{Title: "T", Artist: "Mana"}, true},
		{"Various Artists", nil, Candidate{Title: "T", Artist: "Various Artists"}, true},
		{"", nil, Candidate{Title: "T", Artist: "Various Artists"}, true},
		{"Various Artists", nil, Candidate{Title: "T", Artist: "Disney", ArtistIDs: []string{VariousArtistsID}}, true},
		{"Various Artists", nil, Candidate{Title: "T", Artist: "Adele"}, false},
		{"Adele", nil, Candidate{Title: "T", Artist: "Various Artists"}, false},
		// An id the tags carry agrees even under another name.
		{"Lady A", []string{"lady-a"}, Candidate{Title: "T", Artist: "Lady Antebellum", ArtistIDs: []string{"lady-a"}}, true},
		{"Prince", []string{"prince"}, Candidate{Title: "T", Artist: "The Artist", ArtistIDs: []string{"prince"}}, true},
		// The artist's own name agrees under another credit.
		{"Kanye West", nil, Candidate{Title: "T", Artist: "Ye", ArtistName: "Kanye West"}, true},
		{"Kanye West", nil, Candidate{Title: "T", Artist: "Ye"}, false},
		{"Kanye West", nil, Candidate{Title: "T", Artist: "Ye", ArtistName: "Ye"}, false},
		// Two letters are too few to contain.
		{"U2", nil, Candidate{Title: "T", Artist: "U2 Tribute Band"}, false},
		{"U2", nil, Candidate{Title: "T", Artist: "U2"}, true},
	}
	for _, tc := range cases {
		_, ok := Score(Album{Title: "T", Artist: tc.local, ArtistIDs: tc.ids}, tc.candidate)
		if ok != tc.ok {
			t.Errorf("%q vs %q: ok = %v, want %v", tc.local, tc.candidate.Artist, ok, tc.ok)
		}
	}
}

func TestScoreWeighsTypeAndNotes(t *testing.T) {
	album := Album{Title: "Despacito", Artist: "Luis Fonsi"}
	single := Candidate{ID: "s", Title: "Despacito", Artist: "Luis Fonsi", Type: "single", Official: true}
	compilation := Candidate{ID: "c", Title: "Despacito", Artist: "Luis Fonsi", Type: "album", Official: true}
	best, _, _ := Best(album, []Candidate{single, compilation})
	if best.ID != "c" {
		t.Fatalf("an album title picked %q, want the album", best.ID)
	}
	best, _, _ = Best(Album{Title: "Despacito (feat. Daddy Yankee) - Single", Artist: "Luis Fonsi"}, []Candidate{compilation, single})
	if best.ID != "s" {
		t.Fatalf("a single picked %q, want the single", best.ID)
	}

	studio := Candidate{ID: "studio", Title: "MTV Unplugged", Artist: "Maná", Type: "album"}
	liveRelease := Candidate{ID: "live", Title: "MTV Unplugged", Artist: "Maná", Type: "album", SecondaryTypes: []string{"live"}}
	best, _, _ = Best(Album{Title: "MTV Unplugged (Live)", Artist: "Maná"}, []Candidate{studio, liveRelease})
	if best.ID != "live" {
		t.Fatalf("a live title picked %q", best.ID)
	}
	remix := Candidate{ID: "remix", Title: "Folklore", Artist: "X", Type: "album", SecondaryTypes: []string{"remix"}, Relevance: 100}
	plain := Candidate{ID: "plain", Title: "Folklore", Artist: "X", Type: "album", Relevance: 90}
	best, _, _ = Best(Album{Title: "Folklore", Artist: "X"}, []Candidate{remix, plain})
	if best.ID != "plain" {
		t.Fatalf("picked %q, want the release that is no remix", best.ID)
	}
}

func TestBestBreaksTies(t *testing.T) {
	album := Album{Title: "21", Artist: "Adele", Tracks: 11}
	a, b := adele21("b", 11, 2011), adele21("a", 11, 2011)
	best, _, _ := Best(album, []Candidate{a, b})
	if best.ID != "a" {
		t.Fatalf("tie on everything picked %q, want the lower id", best.ID)
	}
	later := adele21("later", 11, 2015)
	best, _, _ = Best(album, []Candidate{later, a})
	if best.ID != "b" {
		t.Fatalf("picked %q, want the earlier year", best.ID)
	}
	relevant := adele21("z", 11, 2015)
	relevant.Relevance = 100
	a.Relevance = 90
	best, _, _ = Best(album, []Candidate{a, relevant})
	if best.ID != "z" {
		t.Fatalf("picked %q, want the more relevant", best.ID)
	}
	_, _, ok := Best(album, nil)
	if ok {
		t.Fatal("no candidates must find nothing")
	}
}

func TestClosestTrustsTheCandidates(t *testing.T) {
	album := Album{Title: "Own the Night", Artist: "Lady A", Tracks: 12, Year: 2011}
	candidates := []Candidate{
		{ID: "a", Title: "Own the Night (Deluxe)", Artist: "Lady Antebellum", Tracks: 15},
		{ID: "b", Title: "Own the Night", Artist: "Lady Antebellum", Tracks: 12, Year: 2011},
	}
	best, _, ok := Closest(album, candidates)
	if !ok || best.ID != "b" {
		t.Fatalf("closest = %q, %v", best.ID, ok)
	}
}

func TestScoreAgreesOnTheWholeTitleWhenTheCoresDiffer(t *testing.T) {
	album := Album{Title: "Baby Driver (Music from the Motion Picture)", Artist: "Various Artists", Tracks: 30}
	subtitled := Candidate{Title: "Baby Driver: Music From the Motion Picture", Artist: "Various Artists", Tracks: 30}
	_, ok := Score(album, subtitled)
	if !ok {
		t.Fatal("a note written as a subtitle did not agree with the bracketed one")
	}
	other := Candidate{Title: "Baby Driver: Killer Tracks from the Motion Picture", Artist: "Various Artists", Tracks: 30}
	_, ok = Score(album, other)
	if ok {
		t.Fatal("another subtitle agreed")
	}
}

func TestWithoutArtist(t *testing.T) {
	cases := []struct {
		title, artist string
		want          string
		ok            bool
	}{
		{"MTV Unplugged: Katy Perry", "Katy Perry", "MTV Unplugged", true},
		{"MTV Unplugged: Maná (Live)", "Maná", "MTV Unplugged (Live)", true},
		{"André Rieu: At the Movies", "André Rieu", "At the Movies", true},
		{"Primera Fila - La Oreja de Van Gogh (En Directo)", "La Oreja de Van Gogh", "Primera Fila (En Directo)", true},
		{"Oro - Lo Nuevo y Lo Mejor", "Gente de Zona", "", false},
		{"Paula Fernandes (Ao Vivo)", "Paula Fernandes", "", false},
		{"Katy Perry: ", "Katy Perry", "", false},
		{"Greatest Hits: Volume 1", "", "", false},
	}
	for _, tc := range cases {
		got, ok := WithoutArtist(tc.title, tc.artist)
		if got != tc.want || ok != tc.ok {
			t.Errorf("WithoutArtist(%q, %q) = %q, %v, want %q, %v", tc.title, tc.artist, got, ok, tc.want, tc.ok)
		}
	}
}
