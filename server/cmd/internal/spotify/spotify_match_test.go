package spotify

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestMatchErrorFormatsDebugInfo(t *testing.T) {
	err := newMatchError(MatchDebugInfo{
		Lookup:          "album",
		Input:           "Abbey Road",
		SearchQuery:     "abbey road query",
		Strategy:        "album_field_search",
		CandidateName:   "Abbey Load",
		CandidateArtist: "The Beetles",
		Score:           42,
		Threshold:       76,
		Reason:          "score_below_threshold",
	}, errors.New("boom"))

	msg := err.Error()
	for _, want := range []string{
		"spotify album match failed",
		`input="Abbey Road"`,
		`search="abbey road query"`,
		`candidate="Abbey Load"`,
		`candidate_artist="The Beetles"`,
		"score=42",
		"threshold=76",
		"strategy=album_field_search",
		"reason=score_below_threshold",
		"error=boom",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("Error() = %q, missing %q", msg, want)
		}
	}

	minimal := newMatchError(MatchDebugInfo{Lookup: "artist", Input: "Q"}, nil)
	got := minimal.Error()
	if got != `spotify artist match failed input="Q"` {
		t.Fatalf("minimal Error() = %q, want only lookup and input", got)
	}
}

func TestMatchErrorUnwrapsToCause(t *testing.T) {
	cause := errors.New("api down")
	err := newMatchError(MatchDebugInfo{Lookup: "artist", Input: "Q"}, cause)
	if !errors.Is(err, cause) {
		t.Fatalf("expected errors.Is to reach the wrapped cause through %v", err)
	}
}

func TestAsMatchError(t *testing.T) {
	base := newMatchError(MatchDebugInfo{Lookup: "artist", Input: "Q", Reason: "no_results"}, nil)
	wrapped := fmt.Errorf("scan artist failed: %w", base)

	matchErr, ok := errors.AsType[*MatchError](wrapped)
	if !ok {
		t.Fatalf("expected errors.AsType to find MatchError in %v", wrapped)
	}
	if matchErr.Info.Reason != "no_results" {
		t.Fatalf("reason = %q, want no_results", matchErr.Info.Reason)
	}

	_, ok = errors.AsType[*MatchError](errors.New("plain error"))
	if ok {
		t.Fatal("expected errors.AsType to reject a plain error")
	}
}

func TestScoreArtistName(t *testing.T) {
	got := scoreArtistName("Beyoncé", "Beyonce")
	if got != 100 {
		t.Fatalf("diacritic-normalized exact match = %d, want 100", got)
	}

	got = scoreArtistName("The Beatles", "Beatles")
	if got < spotifyArtistThreshold {
		t.Fatalf("stop-word-insensitive token match = %d, want >= threshold %d", got, spotifyArtistThreshold)
	}

	got = scoreArtistName("Hall & Oates", "Daryl Hall & John Oates")
	if got < spotifyArtistThreshold {
		t.Fatalf("canonical duo name = %d, want >= threshold %d", got, spotifyArtistThreshold)
	}

	got = scoreArtistName("Oates Hall", "Hall Oates")
	if got < spotifyArtistThreshold {
		t.Fatalf("out-of-order full token overlap = %d, want >= threshold %d", got, spotifyArtistThreshold)
	}

	// A single-token query matching only the first token of a longer candidate is
	// ambiguous ("Beyonce" vs "Beyonce Smith") and must stay below the threshold.
	got = scoreArtistName("Beyonce", "Beyonce Smith")
	if got >= spotifyArtistThreshold {
		t.Fatalf("single-token prefix match = %d, want < threshold %d", got, spotifyArtistThreshold)
	}

	// A candidate covering only part of the query's tokens is a compound-credit
	// mismatch and must stay below the threshold.
	got = scoreArtistName("Charlie Puth & Coco Jones", "Charlie Puth")
	if got >= spotifyArtistThreshold {
		t.Fatalf("truncated candidate = %d, want < threshold %d", got, spotifyArtistThreshold)
	}

	got = scoreArtistName("Red Hot Chili Peppers", "Red Vines")
	if got >= spotifyArtistThreshold {
		t.Fatalf("partial token overlap = %d, want < threshold %d", got, spotifyArtistThreshold)
	}

	exact := scoreArtistName("Guns N' Roses", "Guns N' Roses")
	superset := scoreArtistName("Guns N' Roses", "Guns N' Roses Tribute")
	if exact <= superset {
		t.Fatalf("exact match (%d) must outrank superset candidate (%d)", exact, superset)
	}

	got = scoreArtistName("", "Anyone")
	if got != 0 {
		t.Fatalf("empty query = %d, want 0", got)
	}
}

func TestScoreTitle(t *testing.T) {
	got := scoreTitle("Abbey Road", "abbey road")
	if got != 100 {
		t.Fatalf("case-insensitive exact match = %d, want 100", got)
	}

	got = scoreTitle("Meteora (Deluxe Edition)", "Meteora")
	if got < spotifyTrackThreshold {
		t.Fatalf("noise-token edition variant = %d, want >= threshold %d", got, spotifyTrackThreshold)
	}

	// A candidate missing real (non-noise) query tokens is a different release and
	// must stay below the threshold.
	got = scoreTitle("Meteora Live Around the World", "Meteora")
	if got >= spotifyTrackThreshold || got == 0 {
		t.Fatalf("truncated candidate = %d, want partial score < threshold %d", got, spotifyTrackThreshold)
	}

	got = scoreTitle("My Album", "Completely Different")
	if got >= spotifyTrackThreshold {
		t.Fatalf("unrelated candidate = %d, want < threshold %d", got, spotifyTrackThreshold)
	}

	got = scoreTitle("Road Abbey", "Abbey Road")
	if got < spotifyTrackThreshold {
		t.Fatalf("out-of-order full token overlap = %d, want >= threshold %d", got, spotifyTrackThreshold)
	}

	// A title made only of noise tokens has nothing left to compare against.
	got = scoreTitle("Deluxe Edition", "Meteora")
	if got != 0 {
		t.Fatalf("noise-only query vs unrelated candidate = %d, want 0", got)
	}
}

func TestScoreTrackTitle(t *testing.T) {
	tests := []struct {
		query, candidate string
		agrees           bool
	}{
		{"Present Without a Bow (feat. Leon Bridges)", "Present Without A Bow", true},
		{"Party for Two (feat. Mark McGrath)", "Party For Two - Remastered 2023", true},
		{`We Have All The Time in The World (From "On Her Majesty's Secret Service" Soundtrack)`, "We Have All the Time in the World", true},
		{"Half of My Heart (with Taylor Swift)", "Half of My Heart", true},
		{"Paranoid Android", "Paranoid Android - 2017 Remaster", true},
		{"Song (Live)", "Song - Live", true},
		{"Song - Radio Edit", "Song", true},
		{"Live and Let Die", "Live and Let Die", true},
		{"Orgullecida (Alternate Take)", "Orgullecida", false},
		{"Chan Chan (Monitor Mix)", "Chan Chan", false},
		{"Beauty and the Beast (Finale)", "Beauty and the Beast", false},
		{"Step Up (Live) [Bonus Track]", "Step Up", false},
		{"Song (Radio Mix)", "Song (Club Mix)", false},
		// A featured artist's name is no version word.
		{"Track (feat. Mix Master Mike)", "Track", true},
	}
	for _, tc := range tests {
		score := scoreTrackTitle(tc.query, tc.candidate)
		if (score >= spotifyTrackThreshold) != tc.agrees {
			t.Errorf("scoreTrackTitle(%q, %q) = %d, want agreement %v", tc.query, tc.candidate, score, tc.agrees)
		}
	}
}

// The accepted cases are albums from a library scan that Spotify lists
// under a slightly different title.
func TestTokenizeComparisonTextDropsEmptyInput(t *testing.T) {
	got := tokenizeComparisonText("!!!", nil)
	if got != nil {
		t.Fatalf("tokenize(%q) = %v, want nil", "!!!", got)
	}
	got = tokenizeComparisonText("the and", artistStopWords)
	if len(got) != 0 {
		t.Fatalf("tokenize stop-words-only = %v, want empty", got)
	}
}

// The index penalty in selectBestArtistMatch must not stop a later, better
// candidate from beating an earlier partial match.
func TestSelectBestArtistMatch(t *testing.T) {
	tests := []struct {
		name       string
		query      string
		candidates []string
		wantName   string
		wantReason string
	}{
		{"no candidates", "Beyonce", nil, "", MatchReasonNoResults},
		{"diacritic variant at a later index", "Beyonce", []string{"Beyonce Smith", "Beyoncé"}, "Beyoncé", MatchReasonAccepted},
		{"punctuation variant at a later index", "Guns N Roses", []string{"Guns Tribute", "Guns N' Roses"}, "Guns N' Roses", MatchReasonAccepted},
		{"best candidate below threshold", "Red Hot Chili Peppers", []string{"Red Vines", "Chili Sauce"}, "Red Vines", MatchReasonScoreBelowThreshold},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			artists := make([]FullArtist, 0, len(tc.candidates))
			for _, name := range tc.candidates {
				var artist FullArtist
				artist.Name = name
				artists = append(artists, artist)
			}

			artist, info := selectBestArtistMatch(tc.query, artists, strategyArtistSearch)
			if info.Reason != tc.wantReason || info.CandidateName != tc.wantName {
				t.Fatalf("info = %+v, want reason %s candidate %q", info, tc.wantReason, tc.wantName)
			}
			accepted := artist != nil
			if accepted != (tc.wantReason == MatchReasonAccepted) {
				t.Fatalf("artist = %v for reason %s", artist, info.Reason)
			}
			if accepted && artist.Name != tc.wantName {
				t.Fatalf("artist.Name = %q, want %q", artist.Name, tc.wantName)
			}
		})
	}
}

func TestMatchAlbumTracks(t *testing.T) {
	track := func(id, name string, disc, number, durationMs int) SimpleTrack {
		return SimpleTrack{ID: ID(id), Name: name, DiscNumber: Numeric(disc), TrackNumber: Numeric(number), Duration: Numeric(durationMs)}
	}
	okComputer := []SimpleTrack{
		track("t1", "Airbag", 1, 1, 287880),
		track("t2", "Paranoid Android", 1, 2, 387213),
		track("t3", "Subterranean Homesick Alien", 1, 3, 267480),
	}
	twoDiscs := []SimpleTrack{
		track("d1t1", "Opening", 1, 1, 200000),
		track("d1t2", "Second Song", 1, 2, 210000),
		track("d2t1", "Disc Two Opener", 2, 1, 220000),
	}

	tests := []struct {
		name         string
		query        TrackQuery
		tracks       []SimpleTrack
		wantID       string
		wantReason   string
		wantStrategy string
	}{
		{"empty album list", TrackQuery{Title: "Airbag", Number: 1}, nil, "", MatchReasonNoResults, strategyTrackPosition},
		{"position with an agreeing title", TrackQuery{Title: "Paranoid Android", Disc: 1, Number: 2, DurationMs: 300000}, okComputer, "t2", MatchReasonAccepted, strategyTrackPosition},
		{"position with an agreeing length but a file-name title", TrackQuery{Title: "02 - Track 2", Disc: 1, Number: 2, DurationMs: 386500}, okComputer, "t2", MatchReasonAccepted, strategyTrackPosition},
		{"position without disc on a single-disc album", TrackQuery{Title: "Airbag", Number: 1, DurationMs: 287000}, okComputer, "t1", MatchReasonAccepted, strategyTrackPosition},
		{"position disagreeing on title and length falls back to the title", TrackQuery{Title: "Subterranean Homesick Alien", Disc: 1, Number: 1, DurationMs: 100000}, okComputer, "t3", MatchReasonAccepted, strategyTrackTitle},
		{"no position falls back to the title", TrackQuery{Title: "Paranoid Android (Remastered)", DurationMs: 387000}, okComputer, "t2", MatchReasonAccepted, strategyTrackTitle},
		{"untagged disc on a multi-disc album is ambiguous and uses the title", TrackQuery{Title: "Disc Two Opener", Number: 1, DurationMs: 220000}, twoDiscs, "d2t1", MatchReasonAccepted, strategyTrackTitle},
		{"tagged disc on a multi-disc album uses the position", TrackQuery{Title: "untitled", Disc: 2, Number: 1, DurationMs: 220500}, twoDiscs, "d2t1", MatchReasonAccepted, strategyTrackPosition},
		{"a bonus track missing from Spotify is rejected with the nearest title", TrackQuery{Title: "Hidden Bonus Jam", Disc: 1, Number: 13, DurationMs: 500000}, okComputer, "", MatchReasonScoreBelowThreshold, strategyTrackTitle},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pairing := MatchAlbumTracks([]TrackQuery{tc.query}, nil, tc.tracks)[0]
			matched, info := pairing.Track, pairing.Info
			if info.Reason != tc.wantReason || info.Strategy != tc.wantStrategy || info.Lookup != lookupTrack {
				t.Fatalf("info = %+v, want reason %s strategy %s", info, tc.wantReason, tc.wantStrategy)
			}
			accepted := matched != nil
			if accepted != (tc.wantReason == MatchReasonAccepted) {
				t.Fatalf("track = %v for reason %s", matched, info.Reason)
			}
			if accepted && string(matched.ID) != tc.wantID {
				t.Fatalf("track.ID = %q, want %q", matched.ID, tc.wantID)
			}
			if tc.wantReason != MatchReasonNoResults && info.CandidateName == "" {
				t.Fatalf("info = %+v, want a candidate name", info)
			}
		})
	}

	t.Run("a length-decided position still records the title score", func(t *testing.T) {
		info := MatchAlbumTracks([]TrackQuery{{Title: "02 - Track 2", Disc: 1, Number: 2, DurationMs: 386500}}, nil, okComputer)[0].Info
		if info.CandidateName != "Paranoid Android" || info.Score >= spotifyTrackThreshold {
			t.Fatalf("info = %+v, want the candidate with its real (low) title score", info)
		}
	})
	// Several files of one album, each wanting a Spotify track.
	pair := func(t *testing.T, pending []TrackQuery, held []HeldTrack, tracks []SimpleTrack) []string {
		t.Helper()
		results := MatchAlbumTracks(pending, held, tracks)
		got := make([]string, len(results))
		for i, result := range results {
			got[i] = result.Info.Reason
			if result.Track != nil {
				got[i] = string(result.Track.ID)
			}
		}
		return got
	}
	album := []SimpleTrack{
		track("aria", "Aria", 1, 6, 62000),
		track("box", "How Does a Moment Last Forever (Music Box)", 1, 3, 63000),
		track("chan", "Chan Chan", 1, 1, 256000),
		track("bottle", "Message In A Bottle (Taylor's Version) [From The Vault]", 1, 25, 226000),
	}
	cases := []struct {
		name    string
		pending []TrackQuery
		held    []HeldTrack
		want    []string
	}{
		{
			"a title claim beats a claim on length alone",
			[]TrackQuery{{Title: "Aria", Disc: 1, Number: 3, DurationMs: 62400}, {Title: "How Does a Moment Last Forever (Music Box)", Disc: 1, Number: 6, DurationMs: 63100}},
			nil,
			[]string{"aria", "box"},
		},
		{
			"a second file wanting a taken track misses as claimed",
			[]TrackQuery{{Title: "Chan Chan", Disc: 1, Number: 1, DurationMs: 256000}, {Title: "Chan Chan (Monitor Mix)", Disc: 2, Number: 1, DurationMs: 250000}, {Title: "Chan Chan (Edit)", Disc: 2, Number: 2, DurationMs: 200000}},
			nil,
			[]string{"chan", MatchReasonScoreBelowThreshold, MatchReasonTrackClaimed},
		},
		{
			"a held track is taken",
			[]TrackQuery{{Title: "A Message From Taylor", Disc: 1, Number: 31, DurationMs: 30000}},
			[]HeldTrack{{TrackQuery: TrackQuery{Title: "Message In A Bottle (Taylor's Version) [From The Vault]", Disc: 1, Number: 25, DurationMs: 226000}, ID: "bottle"}},
			[]string{MatchReasonTrackClaimed},
		},
		{
			"a duplicate file shares the track",
			[]TrackQuery{{Title: "Chan Chan", Disc: 1, Number: 1, DurationMs: 256300}, {Title: "Chan Chan", Disc: 1, Number: 1, DurationMs: 255900}},
			nil,
			[]string{"chan", "chan"},
		},
		{
			"a duplicate of a held file shares the track",
			[]TrackQuery{{Title: "Chan Chan", Disc: 1, Number: 1, DurationMs: 256300}},
			[]HeldTrack{{TrackQuery: TrackQuery{Title: "Chan Chan", Disc: 1, Number: 1, DurationMs: 256000}, ID: "chan"}},
			[]string{"chan"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := pair(t, tc.pending, tc.held, album)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("pairings = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("a claimed miss records the track it lost", func(t *testing.T) {
		results := MatchAlbumTracks([]TrackQuery{{Title: "Chan Chan", Number: 1, DurationMs: 256000}, {Title: "Chan Chan (Edit)", DurationMs: 200000}}, nil, album)
		info := results[1].Info
		if info.CandidateName != "Chan Chan" || info.Score < spotifyTrackThreshold {
			t.Fatalf("info = %+v, want the lost candidate with its agreeing score", info)
		}
	})
}
