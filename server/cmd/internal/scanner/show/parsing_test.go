package show

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseFile(t *testing.T) {
	for _, tc := range []struct {
		path     string
		episodes []int
		season   int
	}{
		{"Show (2020)/Season 1/Show.s01e02.mkv", []int{2}, 1},
		{"Show/Season 1/S01E02-E04.mp4", []int{2, 3, 4}, 1},
		{"Show/Season 1/S01E02E03.avi", []int{2, 3}, 1},
		{"Show/season 01/1x02.webm", []int{2}, 1},
		{"Breaking Bad/Season 2/Breaking Bad - S02E09 - 4 Days Out.mkv", []int{9}, 2},
		{"Show/Season 1/Show.S01E02.[1920x1080].mkv", []int{2}, 1},
		{"Show/Season 1/S01E02  -   4 Days Out.mkv", []int{2}, 1},
		{"Show/Season 1/S01E02\t-\t4 Days Out.mkv", []int{2}, 1},
		{"Show/Season 1/1x02 - 4 Days Out.mkv", []int{2}, 1},
		{"Show/Season 1/S01E02-E04 - 4 Days Out.mkv", []int{2, 3, 4}, 1},
		{"Show/Season 1/S01E02E03 - 1984.mkv", []int{2, 3}, 1},
		{"Show/Season 1/S01E02 - 1984.mkv", []int{2}, 1},
		{"Show/Season 1/1920x1080 S01E02.mkv", []int{2}, 1},
		{"Show/Season 1/[1920x1080] S01E02.mkv", []int{2}, 1},
		{"Show/Season 1/S01E02 1920x1080.mkv", []int{2}, 1},
		{"Show/Season 1/1920X1080 1x02 [1280x720].mkv", []int{2}, 1},
		{"Show/Season 1/[640x480][1920x1080]S01E02-E04[3840X2160].mkv", []int{2, 3, 4}, 1},
		{"Show/Season 1/[720x1280] S01E02 [480x640].mkv", []int{2}, 1},
		{"Show/Specials/S00E01.mkv", []int{1}, 0},
		{"Show/Season 0/S00E01-E03.mkv", []int{1, 2, 3}, 0},
		{"Show/Show.S01E01.mkv", []int{1}, 1},
		{"Show (2020)/Show.1x02.mkv", []int{2}, 1},
		{"Show/Show.S00E01.mkv", []int{1}, 0},
		{"Show/S01/S01E01.mkv", []int{1}, 1},
		{"Show/s1/S01E01E02.mkv", []int{1, 2}, 1},
		{"Show/Season 1 - The Beginning/S01E01.mkv", []int{1}, 1},
		{"Show/Season 01 - Title/1x02.mkv", []int{2}, 1},
	} {
		t.Run(tc.path, func(t *testing.T) {
			got, err := parseFile("/tv", filepath.Join("/tv", tc.path))
			if err != nil || !reflect.DeepEqual(got.episodes, tc.episodes) || got.season != tc.season {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
	for _, path := range []string{
		"Show/Season 1/1920x1080.mkv",
		"Show/Season 1/[1920X1080].mkv",
		"Show/Season 1/[640x480] [1920x1080].mkv",
		"Show/Season 1/S01E01 1x03 [1920x1080].mkv",
		"Show/Season 1/[1920x1080] S01E01 S01E02.mkv",
		"Show/Season 1/S01E01 - 4 Days Out 1x03.mkv",
		"Show/Season 1/S01E01-03 [1920x1080].mkv",
		"Show/Season 1/S01E01-E [1920x1080].mkv",
		"Show/Season 1/S01E01- 03.mkv",
		"Show/Season 1/S01E01 -03.mkv",
		"Show/Season 1/S01E01\t-03.mkv",
		"Show/Season 1/S01E01-\t03.mkv",
		"Show/Season 1/[1920x1080] S02E01.mkv",
		"Show/Season 1/[1920x1080] S01E04-E02.mkv",
		"Show/Season 1/[1920x1080] S01E01 E03.mkv",
		"Show/Season 1/S01E01E99999.mkv",
		"Show/Season 1/S01E99999 - 4 Days Out.mkv",
		"Show/Season 1/S00001E01.mkv",
		"Show/Season 1/10001x02.mkv",
		"Show/Season 1/1x00002.mkv",
		"Show/Season 1/S01E01 19200x1080.mkv",
		"Show/Season 1/S01E01 1920x10800.mkv",
		"Show/Season 1/S01E01 a1920x1080.mkv",
		"Show/Season 1/S01E01 1920x1080p.mkv",
		"Show/Season 1/S01E01 99x1080.mkv",
		"Show/Season 1/S01E01 1920x99.mkv",
		"Show/Season 1/Season1920x1080.mkv",
		"Show/Season 1/1920x1080p.mkv",
		"Show/Season 1/[1920x1080] S01E01E99999.mkv",
		"Show/Season 1/[1920x1080] aS01E01.mkv",
		"Show/Season 1/S01E04-E02.mkv", "Show/Season 1/S02E01.mkv", "Show/Season 1/S01E01-S02E02.mkv", "Show/Season 1/S01E01 1x03.mkv", "Show/Season 1/S01E01E01.mkv", "Show/Season 1/S01E01-03.mkv", "Show/Season 1/S01E01-E.mkv", "Show/Season 1/S01E00.mkv", "Show/Season 1/S01E01E00.mkv", "Show/Season 1/S01E01 E03.mkv", "Show/Season 1/S01E01_E03.mkv", "Show/Season 1/2020-01-02.mkv", "Show/Season 1/001.mkv", "Show/Season 1/extras/S01E01.mkv", ".backup/Show/Season 1/S01E01.mkv", "Show/Season 1/.S01E01.mkv", "Show/Specials/S01E01.mkv", "Show/S01/S02E01.mkv", "Show/Season1/S01E01.mkv", "Show/Season 1 -Title/S01E01.mkv", "Show/Season/S01E01.mkv", "S01E01.mkv", "Show/.S01E01.mkv", "Show/Season 1/Sub/S01E01.mkv",
	} {
		t.Run(path, func(t *testing.T) {
			_, err := parseFile("/tv", filepath.Join("/tv", path))
			if err == nil {
				t.Fatal("accepted malformed path")
			}
		})
	}
}

func TestParseShowTitle(t *testing.T) {
	for _, tc := range []struct {
		folder, title, full string
		year                int
	}{
		{"Show (2020)", "Show", "", 2020},
		{"Show", "Show", "", 0},
		{"Space 1999", "Space", "Space 1999", 1999},
		{"Show.Name_2020", "Show Name", "Show Name 2020", 2020},
		{"1984", "1984", "", 0},
		{"The Office (US) (2005)", "The Office (US)", "", 2005},
		{"Blade Runner 2049 (2017)", "Blade Runner 2049", "", 2017},
	} {
		t.Run(tc.folder, func(t *testing.T) {
			title, year, full := parseShowTitle(tc.folder)
			if title != tc.title || year != tc.year || full != tc.full {
				t.Fatalf("title=%q year=%d full=%q", title, year, full)
			}
		})
	}
}

func TestParseSeasonDirectoryAndAllowDirectory(t *testing.T) {
	for _, tc := range []struct {
		name   string
		season int
		ok     bool
	}{
		{"Season 1", 1, true}, {"season 01", 1, true}, {"Season 0", 0, true}, {"Specials", 0, true}, {"SPECIALS", 0, true},
		{"S01", 1, true}, {"s1", 1, true}, {"Season 12 - The Long Winter", 12, true},
		{"Season1", 0, false}, {"Season 1 -Title", 0, false}, {"Season 1 - ", 0, false}, {"Seasons 1", 0, false}, {"S", 0, false}, {"Season", 0, false}, {"Extras", 0, false}, {"Series 1", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			season, ok := parseSeasonDirectory(tc.name)
			if ok != tc.ok || season != tc.season {
				t.Fatalf("season=%d ok=%v", season, ok)
			}
			if AllowDirectory("/tv", filepath.Join("/tv/Show", tc.name)) != tc.ok {
				t.Fatal("allowDirectory disagrees with parseSeasonDirectory")
			}
		})
	}
	for path, want := range map[string]bool{"Show": true, ".hidden": false, "Show/.git": false, "Show/Season 1/Sub": false, "Show/Specials": true} {
		if AllowDirectory("/tv", filepath.Join("/tv", path)) != want {
			t.Fatalf("AllowDirectory(%q) != %v", path, want)
		}
	}
}

// The names are the forms Sonarr writes, taken from a real library.
func TestEpisodeTitles(t *testing.T) {
	for _, tc := range []struct {
		name     string
		episodes int
		titles   []string
	}{
		{"Superman The Animated Series (1996) - S04E01 - The Demon Reborn.mkv", 1, []string{"The Demon Reborn"}},
		{"Show - S01E01 - The DVD Story.mkv", 1, []string{"The DVD Story"}},
		{"Show.S01E01.The.DVD.Story.DVDRip.x264.mkv", 1, []string{"The DVD Story"}},
		{"Show.S01E01.Pilot.DVD.XviD-GRP.mkv", 1, []string{"Pilot"}},
		{"Show - S01E01 - Pilot DVD-480p.mkv", 1, []string{"Pilot"}},
		{"Show.S01E01.WEB.H264-GRP.mkv", 1, nil},
		{"Show.S01E01.Pilot.WEB.h264-GRP.mkv", 1, []string{"Pilot"}},
		{"Show.S01E01.Pilot.AMZN.WEB-DL.DDP5.1.H.264-GRP.mkv", 1, []string{"Pilot"}},
		{"Show.S01E01.HEVC.x265-GRP.mkv", 1, nil},
		{"Show.S01E01.Pilot.XviD-GRP.avi", 1, []string{"Pilot"}},
		{"Show - S01E01 - The Web of Lies x265.mkv", 1, []string{"The Web of Lies"}},
		{"Show - S01E01 - Charlotte's Web WEBDL-720p.mkv", 1, []string{"Charlotte's Web"}},
		{"Show - S01E02 - Proper Preparation and Planning WEB-DL.mkv", 1, []string{"Proper Preparation and Planning"}},
		{"Show (2010) - S02E03 - A Proper Goodbye WEBDL-1080p.mkv", 1, []string{"A Proper Goodbye"}},
		{"Show (2010) - S02E04 - The Repack Job.mkv", 1, []string{"The Repack Job"}},
		{"Show.S01E01.Pilot.PROPER.HDTV.x264-GRP.mkv", 1, []string{"Pilot"}},
		{"Show.S01E01.Pilot.WEB.DDP5.1.H.264-GRP.mkv", 1, []string{"Pilot"}},
		{"Show.S01E01.Pilot.NF.WEBRip.x264-GRP.mkv", 1, []string{"Pilot"}},
		{"Show - S01E05 - Finale Remux-1080p.mkv", 1, []string{"Finale"}},
		{"Show - S01E01 - Dark Web.h264-GRP.mkv", 1, []string{"Dark Web"}},
		{"Friends - S06E03 - The One with Unagi-1080p.mkv", 1, []string{"The One with Unagi"}},
		{"Show - S01E02 - Catch-22 WEBDL-1080p.mkv", 1, []string{"Catch-22"}},
		{"Superman The Animated Series (1996) - S04E02 - Legacy (1).mkv", 1, []string{"Legacy (1)"}},
		{"Bluey (2018) - S03E50 - Surprise! WEBDL-1080p.mkv", 1, []string{"Surprise!"}},
		{"Friends (1994) - S06E20 - The One with Mac and C.H.E.E.S.E. Bluray-1080p.mkv", 1, []string{"The One with Mac and C.H.E.E.S.E"}},
		{"Mickey Mouse Clubhouse (2006) - S04E13 - Donald Jr. WEBDL-720p.mkv", 1, []string{"Donald Jr"}},
		{"Pinky and the Brain (1995) - S01E01 - Das Mouse SDTV.mkv", 1, []string{"Das Mouse"}},
		{"Seinfeld (1989) - S01E01 - The Seinfeld Chronicles Bluray-2160p Remux.mkv", 1, []string{"The Seinfeld Chronicles"}},
		{"The Mandalorian (2019) - S01E01 - Chapter 1 The Mandalorian Bluray-2160p Remux DV HDR [FraMeSToR].mkv", 1, []string{"Chapter 1 The Mandalorian"}},
		{"Show - S01E02 - Title [1080p].mkv", 1, []string{"Title"}},
		{"Show - S01E02 - Title 1920x1080.mkv", 1, []string{"Title"}},
		{"Breaking Bad - S02E09 - 4 Days Out.mkv", 1, []string{"4 Days Out"}},
		{"1x02 - 1984.mkv", 1, []string{"1984"}},
		{"Show.S01E02.Episode.Title.1080p.WEB.x264-GRP.mkv", 1, []string{"Episode Title"}},
		{"Friends (1994) - S09E23-E24 - The One in Barbados (1) + The One in Barbados (2) Bluray-1080p.mkv", 2, []string{"The One in Barbados (1)", "The One in Barbados (2)"}},
		{"Pinky and the Brain (1995) - S01E03-E05 - Tokyo Grows + That Smarts + Brainstem SDTV.mkv", 3, []string{"Tokyo Grows", "That Smarts", "Brainstem"}},
		{"Show - S01E02-E03 - One Shared Title.mkv", 2, nil},
		{"Show - S01E02 - A + B.mkv", 1, []string{"A + B"}},
		{"S01E02.mkv", 1, nil},
		{"Show.S01E02.1080p.WEB.x264-GRP.mkv", 1, nil},
		{"Show - S01E02 - WEBDL-1080p.mkv", 1, nil},
		{"Show - S01E02 - .mkv", 1, nil},
		{"No numbering.mkv", 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := episodeTitles(tc.name, tc.episodes)
			if !reflect.DeepEqual(got, tc.titles) {
				t.Fatalf("titles = %q, want %q", got, tc.titles)
			}
		})
	}
}
