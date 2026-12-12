package show

import (
	"testing"

	"igloo/cmd/internal/tmdb"
)

func TestTitleKey(t *testing.T) {
	for _, tc := range []struct {
		title, key string
		part       int
	}{
		{"The Demon Reborn", "demonreborn", 0},
		{"Finale(2)", "finale", 2},
		// Nobody titled a placeholder: it names no episode.
		{"Episode 5", "", 0},
		{"Episode #1.5", "", 0},
		{"TBA", "", 0},
		{"Legacy (1)", "legacy", 1},
		{"Legacy, Part II", "legacy", 2},
		{"Legacy: Part Two", "legacy", 2},
		{"Legacy - Pt. 2", "legacy", 2},
		{"Legacy (Part 2)", "legacy", 2},
		{"Road Rally Part 1", "roadrally", 1},
		{"Finale (2)!", "finale", 2},
		{"Finale, Part 2.", "finale", 2},
		// A title that is only a part marker is the title.
		{"Part One", "partone", 0},
		{"(1)", "1", 0},
		{"Café", "cafe", 0},
		{"Spy Game", "spygame", 0},
		{"Spygame", "spygame", 0},
		{"The Magic Xylophone", "magicxylophone", 0},
		{"Magic Xylophone", "magicxylophone", 0},
		{"The One with Ross's Denial", "onewithrossdenial", 0},
		{"The One with Ross' Denial", "onewithrossdenial", 0},
		{"Mickey’s Clubhouse Rocks", "mickeysclubhouserocks", 0},
		{"Mickey's Clubhouse Rocks", "mickeysclubhouserocks", 0},
		{"Pinky & The Fog", "pinkyandthefog", 0},
		{"Pinky and the Fog", "pinkyandthefog", 0},
		{"Doctor Daisy, M.D.", "doctordaisymd", 0},
		{"In Brightest Day...", "inbrightestday", 0},
		{"Apollo 13", "apollo13", 0},
		{"World War II", "worldwarii", 0},
		{"The", "the", 0},
		{"!!!", "", 0},
		{"", "", 0},
	} {
		t.Run(tc.title, func(t *testing.T) {
			key, part := titleKey(tc.title)
			if key != tc.key || part != tc.part {
				t.Fatalf("titleKey = %q part %d, want %q part %d", key, part, tc.key, tc.part)
			}
		})
	}
}

// remoteSeason numbers the named episodes from one, with ids
// season*1000+number.
func remoteSeason(season int, names ...string) *tmdb.TVSeason {
	remote := &tmdb.TVSeason{ID: 100 + season, SeasonNumber: season}
	for i, name := range names {
		remote.Episodes = append(remote.Episodes, tmdb.TVEpisode{ID: season*1000 + i + 1, SeasonNumber: season, EpisodeNumber: i + 1, Name: name})
	}
	return remote
}

// Each case is a numbering difference found in a real library.
func TestMatchEpisodes(t *testing.T) {
	type want struct {
		season, number, part int
	}
	none := want{season: -1}
	for _, tc := range []struct {
		name    string
		seasons []*tmdb.TVSeason
		locals  []localEpisode
		claims  map[int]int64
		want    []want
	}{
		{
			"season missing on TMDB",
			[]*tmdb.TVSeason{remoteSeason(3, "Unity", "The Demon Reborn", "Legacy (1)", "Legacy (2)")},
			[]localEpisode{{1, 4, 1, "The Demon Reborn"}, {2, 4, 2, "Legacy (1)"}, {3, 4, 3, "Legacy (2)"}},
			nil,
			[]want{{3, 2, 0}, {3, 3, 0}, {3, 4, 0}},
		},
		{
			"TMDB lists whole a two-parter the files split, shifting the season",
			[]*tmdb.TVSeason{remoteSeason(6, "The One That Could Have Been", "The One with Unagi", "The One Where Ross Dates a Student")},
			[]localEpisode{{1, 6, 1, "The One That Could Have Been (1)"}, {2, 6, 2, "The One That Could Have Been (2)"}, {3, 6, 3, "The One with Unagi"}, {4, 6, 4, "The One Where Ross Dates a Student"}},
			nil,
			[]want{{6, 1, 1}, {6, 1, 2}, {6, 2, 0}, {6, 3, 0}},
		},
		{
			"TMDB labels a part the file does not",
			[]*tmdb.TVSeason{remoteSeason(6, "The One with Rachel's Sister (1)", "The One Where Chandler Can't Cry (2)")},
			[]localEpisode{{1, 6, 1, "The One with Rachel's Sister"}, {2, 6, 2, "The One Where Chandler Can't Cry"}},
			nil,
			[]want{{6, 1, 0}, {6, 2, 0}},
		},
		{
			"different order",
			[]*tmdb.TVSeason{remoteSeason(2, "The Ultimate Thrill", "Cult of the Cat", "Critters")},
			[]localEpisode{{1, 2, 1, "The Ultimate Thrill"}, {2, 2, 2, "Critters"}, {3, 2, 3, "Cult of the Cat"}},
			nil,
			[]want{{2, 1, 0}, {2, 3, 0}, {2, 2, 0}},
		},
		{
			"a title TMDB does not have never takes the episode its neighbour's title names",
			[]*tmdb.TVSeason{remoteSeason(3, "Tina", "Surprise!")},
			[]localEpisode{{1, 3, 2, "The Sign"}, {2, 3, 3, "Surprise!"}},
			nil,
			[]want{none, {3, 2, 0}},
		},
		{
			"the title is found in the specials",
			[]*tmdb.TVSeason{remoteSeason(0, "The Sign"), remoteSeason(3, "Tina", "Surprise!")},
			[]localEpisode{{1, 3, 2, "The Sign"}, {2, 3, 3, "Surprise!"}},
			nil,
			[]want{{0, 1, 0}, {3, 2, 0}},
		},
		{
			"a title that differs falls back to the number",
			[]*tmdb.TVSeason{remoteSeason(1, "Guadalcanal/Leckie", "Basilone")},
			[]localEpisode{{1, 1, 1, "Part One"}, {2, 1, 2, "Part Two"}},
			nil,
			[]want{{1, 1, 0}, {1, 2, 0}},
		},
		{
			"no title matches by number",
			[]*tmdb.TVSeason{remoteSeason(1, "First", "Second")},
			[]localEpisode{{1, 1, 2, ""}, {2, 1, 3, ""}},
			nil,
			[]want{{1, 2, 0}, none},
		},
		{
			"an episode another local episode already holds is not taken by number",
			[]*tmdb.TVSeason{remoteSeason(1, "First", "Second")},
			[]localEpisode{{1, 1, 2, ""}, {2, 1, 1, ""}},
			map[int]int64{1002: 9, 1001: 2},
			[]want{none, {1, 1, 0}},
		},
		{
			"a repeated title settles on the local season, then the local number",
			[]*tmdb.TVSeason{remoteSeason(1, "Pilot", "Clip Show"), remoteSeason(2, "Clip Show", "Other", "Clip Show")},
			[]localEpisode{{1, 1, 1, "Pilot"}, {2, 1, 2, "Clip Show"}, {3, 2, 3, "Clip Show"}},
			nil,
			[]want{{1, 1, 0}, {1, 2, 0}, {2, 3, 0}},
		},
		{
			"a repeated title that nothing settles matches nothing, not even by number",
			[]*tmdb.TVSeason{remoteSeason(1, "Clip Show", "Clip Show", "Finale")},
			[]localEpisode{{1, 1, 3, "Clip Show"}, {2, 4, 1, "Clip Show"}},
			nil,
			[]want{none, none},
		},
		{
			"a special whose title names nothing is not guessed from its number",
			[]*tmdb.TVSeason{remoteSeason(0, "Learning to Fly", "Behind the Cape")},
			[]localEpisode{{1, 0, 1, "Brainiac Attacks!"}, {2, 0, 2, ""}},
			nil,
			[]want{none, {0, 2, 0}},
		},
		{
			"a placeholder title is no title: the number decides",
			[]*tmdb.TVSeason{remoteSeason(1, "One", "Real Title"), remoteSeason(3, "Episode 1", "Episode 2")},
			[]localEpisode{{1, 1, 2, "Episode 2"}},
			nil,
			[]want{{1, 2, 0}},
		},
		{
			"TBA is a placeholder too",
			[]*tmdb.TVSeason{remoteSeason(5, "One", "Two", "Real Title", "TBA")},
			[]localEpisode{{1, 5, 3, "TBA"}},
			nil,
			[]want{{5, 3, 0}},
		},
		{
			"an agreeing own number beats the same title elsewhere",
			[]*tmdb.TVSeason{remoteSeason(0, "Pilot"), remoteSeason(1, "Pilot (1)", "Pilot (2)")},
			[]localEpisode{{1, 1, 1, "Pilot"}},
			nil,
			[]want{{1, 1, 0}},
		},
		{
			"an agreeing own number beats an exact part elsewhere",
			[]*tmdb.TVSeason{remoteSeason(1, "Finale"), remoteSeason(2, "Opening", "Other", "Finale (2)")},
			[]localEpisode{{1, 1, 1, "Finale (2)"}},
			nil,
			[]want{{1, 1, 2}},
		},
		{
			"both parts on TMDB, one unparted file",
			[]*tmdb.TVSeason{remoteSeason(1, "Opening", "Finale (1)", "Finale (2)")},
			[]localEpisode{{1, 1, 2, "Finale"}, {2, 1, 9, "Finale"}},
			nil,
			[]want{{1, 2, 0}, none},
		},
		{
			"another part of the same title is not a title match",
			[]*tmdb.TVSeason{remoteSeason(1, "Finale (1)", "Finale (2)", "Epilogue")},
			[]localEpisode{{1, 1, 3, "Finale (3)"}},
			nil,
			[]want{{1, 3, 0}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			matches := matchEpisodes(tc.locals, newEpisodeCatalog(tc.seasons), tc.claims, nil)
			for i, local := range tc.locals {
				got := none
				match, matched := matches[local.id]
				if matched {
					got = want{match.remote.SeasonNumber, match.remote.EpisodeNumber, match.part}
				}
				if got != tc.want[i] {
					t.Errorf("S%02dE%02d %q = %+v, want %+v", local.season, local.number, local.title, got, tc.want[i])
				}
			}
		})
	}
}

// agrees decides whether an episode needs the rest of the show, so it must be
// true only when the title names the episode under the local number.
// A number does not take an episode whose title an unmatched episode outside
// the pass carries, whichever part it is; other numbers are unaffected.
func TestMatchEpisodesLeavesReservedTitlesAlone(t *testing.T) {
	catalog := newEpisodeCatalog([]*tmdb.TVSeason{remoteSeason(1, "Tina", "Surprise! (1)", "Third")})
	locals := []localEpisode{{1, 1, 1, ""}, {2, 1, 2, ""}, {3, 1, 3, "Unknown"}}
	matches := matchEpisodes(locals, catalog, nil, map[string]bool{"surprise": true})
	_, second := matches[2]
	if len(matches) != 2 || second || matches[1].remote.EpisodeNumber != 1 || matches[3].remote.EpisodeNumber != 3 {
		t.Fatalf("matches = %+v", matches)
	}
}

func TestEpisodeCatalogAgrees(t *testing.T) {
	catalog := newEpisodeCatalog([]*tmdb.TVSeason{remoteSeason(1, "Pilot", "Road Rally", "Finale (1)")})
	for _, tc := range []struct {
		local localEpisode
		want  bool
	}{
		{localEpisode{season: 1, number: 1, title: "Pilot"}, true},
		{localEpisode{season: 1, number: 1, title: "pilot!"}, true},
		{localEpisode{season: 1, number: 2, title: "Road Rally Part 1"}, true},
		{localEpisode{season: 1, number: 3, title: "Finale"}, true},
		{localEpisode{season: 1, number: 3, title: "Finale (2)"}, false},
		{localEpisode{season: 1, number: 2, title: "Pilot"}, false},
		{localEpisode{season: 1, number: 4, title: "Pilot"}, false},
		{localEpisode{season: 2, number: 1, title: "Pilot"}, false},
	} {
		got := catalog.agrees(tc.local)
		if got != tc.want {
			t.Errorf("agrees(%+v) = %v, want %v", tc.local, got, tc.want)
		}
	}
}
