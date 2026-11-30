package music

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"time"

	"igloo/cmd/internal/fanarttv"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/musicbrainz"
	"igloo/cmd/internal/providerhttp"
	"igloo/cmd/internal/theaudiodb"
)

// untagged is an artist id tag that is no id, so the artist has none.
var untagged = ffprobe.FormatTags{MusicBrainzArtistID: "untagged"}

type artistRow struct {
	id                    int64
	musicbrainzID         sql.NullString
	thumb, thumbSource    sql.NullString
	fanart, summary       sql.NullString
	mbStatus, mbReason    sql.NullString
	audioDBStatus, adbWhy sql.NullString
	fanartStatus          sql.NullString
}

func (f *providerFixture) artist(t *testing.T, name string) artistRow {
	t.Helper()
	var a artistRow
	err := f.s.tx.DB.QueryRow(`SELECT m.id, m.musicbrainz_id, m.thumb, m.thumb_source, m.fanart, m.summary,
		mb.status, mb.reason, adb.status, adb.reason, ftv.status
		FROM musicians m
		LEFT JOIN music_provider_matches mb ON mb.entity_type = 'musician' AND mb.entity_id = m.id AND mb.provider = 'musicbrainz'
		LEFT JOIN music_provider_matches adb ON adb.entity_type = 'musician' AND adb.entity_id = m.id AND adb.provider = 'theaudiodb'
		LEFT JOIN music_provider_matches ftv ON ftv.entity_type = 'musician' AND ftv.entity_id = m.id AND ftv.provider = 'fanarttv'
		WHERE m.name = ?`, name).Scan(&a.id, &a.musicbrainzID, &a.thumb, &a.thumbSource, &a.fanart, &a.summary,
		&a.mbStatus, &a.mbReason, &a.audioDBStatus, &a.adbWhy, &a.fanartStatus)
	if err != nil {
		t.Fatalf("read artist %q: %v", name, err)
	}
	return a
}

// A matched release credits its artists, whose ids then need no search; an
// id the artist's tags carry wins.
func TestMatchedReleaseCreditsGiveArtistsTheirIDs(t *testing.T) {
	f := newProviderFixture(t)
	f.tracks(t, "21", "Adele", 2, untagged)
	f.tracks(t, "25", "Tagged", 1, ffprobe.FormatTags{})
	release := adeleRelease("r21", 2, "2011-01-19")
	tagged := adeleRelease("r25", 1, "2015-11-20")
	tagged.Title, tagged.Credits = "25", []musicbrainz.Credit{{Name: "Tagged", ArtistID: "credited-id"}}
	f.mb.search = map[[2]string][]musicbrainz.Release{{"21", "Adele"}: {release}, {"25", "Tagged"}: {tagged}}

	f.scan(t)

	if got := f.artist(t, "Adele"); got.musicbrainzID.String != "adele-id" {
		t.Fatalf("Adele's id = %v, want the release credit's", got.musicbrainzID)
	}
	if got := f.artist(t, "Tagged"); got.musicbrainzID.String != testArtistMBID("Tagged") {
		t.Fatalf("Tagged's id = %v, want its tags'", got.musicbrainzID)
	}
	if len(f.mb.artistCalls) != 0 {
		t.Fatalf("artist searches = %v", f.mb.artistCalls)
	}
	if !slices.Contains(f.art.requests(), "audiodb adele-id") {
		t.Fatalf("requests = %v, want Adele looked up on TheAudioDB", f.art.requests())
	}
}

func TestArtistsStageSearchesForArtistsWithNoID(t *testing.T) {
	f := newProviderFixture(t)
	f.s.audioDB = nil
	f.tracks(t, "Demo", "Solo Act", 1, untagged)
	f.tracks(t, "Tape", "Common Name", 1, untagged)
	f.mb.artists = map[string][]musicbrainz.Artist{
		"Solo Act":    {{ID: "other", Name: "Solo", Score: 100}, {ID: "solo-id", Name: "Solo  Act!", Score: 90}},
		"Common Name": {{ID: "a", Name: "Common Name", Score: 100}, {ID: "b", Name: "Other", Aliases: []string{"common name"}, Score: 100}},
	}

	f.scan(t)

	solo := f.artist(t, "Solo Act")
	if solo.musicbrainzID.String != "solo-id" || solo.mbStatus.String != musicStatusMatched {
		t.Fatalf("Solo Act = %v %v", solo.musicbrainzID, solo.mbStatus)
	}
	common := f.artist(t, "Common Name")
	if common.musicbrainzID.Valid || common.mbStatus.String != musicStatusUnmatched || common.mbReason.String != artistReasonAmbiguous {
		t.Fatalf("Common Name = %v %v %v", common.musicbrainzID, common.mbStatus, common.mbReason)
	}
	status := f.s.Status().Lookups
	if *status.Stage != StageArtists || status.Matched != 1 || status.Unmatched != 1 {
		t.Fatalf("lookups = %+v", status)
	}

	// A settled artist is not searched again.
	f.mb.artistCalls = nil
	f.scan(t)
	if len(f.mb.artistCalls) != 0 {
		t.Fatalf("artist searches = %v", f.mb.artistCalls)
	}
}

func TestPickArtist(t *testing.T) {
	for name, tc := range map[string]struct {
		found      []musicbrainz.Artist
		id, reason string
	}{
		"none":        {reason: artistReasonNoMatch},
		"other names": {found: []musicbrainz.Artist{{ID: "x", Name: "Pink Floyd", Score: 100}}, reason: artistReasonNoMatch},
		"the one":     {found: []musicbrainz.Artist{{ID: "x", Name: "Other", Score: 100}, {ID: "p", Name: "P!nk", Score: 80}}, id: "p"},
		"by alias":    {found: []musicbrainz.Artist{{ID: "p", Name: "Alecia Moore", Aliases: []string{"Pink", "P!nk"}, Score: 70}}, id: "p"},
		"rated above": {found: []musicbrainz.Artist{{ID: "p", Name: "P!nk", Score: 100}, {ID: "q", Name: "Pnk", Score: 60}}, id: "p"},
		"rated alike": {found: []musicbrainz.Artist{{ID: "p", Name: "P!nk", Score: 100}, {ID: "q", Name: "Pnk", Score: 100}}, reason: artistReasonAmbiguous},
	} {
		artist, reason := pickArtist("P!nk", tc.found)
		if artist.ID != tc.id || reason != tc.reason {
			t.Errorf("%s: pick = %q %q, want %q %q", name, artist.ID, reason, tc.id, tc.reason)
		}
	}
}

func TestArtistArtStageGivesPhotoBackgroundAndBiography(t *testing.T) {
	f := newProviderFixture(t)
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{})
	id := testArtistMBID("Band")
	f.art.audioDB = map[string]theaudiodb.Artist{id: {Thumb: "https://r2.theaudiodb.com/thumb.jpg", Fanart: "https://r2.theaudiodb.com/fanart.jpg", Biography: "A band."}}

	f.scan(t)

	band := f.artist(t, "Band")
	if band.thumb.String != "https://r2.theaudiodb.com/thumb.jpg" || band.fanart.String != "https://r2.theaudiodb.com/fanart.jpg" || band.summary.String != "A band." {
		t.Fatalf("Band = thumb %v fanart %v summary %v", band.thumb, band.fanart, band.summary)
	}
	if band.audioDBStatus.String != musicStatusMatched || band.fanartStatus.Valid {
		t.Fatalf("outcomes = %v %v", band.audioDBStatus, band.fanartStatus)
	}
	status := f.s.Status().Lookups
	if *status.Stage != StageArtistArt || status.Matched != 1 {
		t.Fatalf("lookups = %+v", status)
	}
	if !slices.Contains(f.keys, "audiodb ") {
		t.Fatalf("keys = %v, want the blank key, which is the public one", f.keys)
	}

	// TheAudioDB no longer knows the artist's new id: what it gave goes.
	f.art.reset()
	_, err := f.s.tx.DB.Exec(`UPDATE musicians SET musicbrainz_id = 'moved' WHERE id = ?`, band.id)
	if err != nil {
		t.Fatal(err)
	}
	err = f.s.artistArtStage(context.Background(), []int64{band.id})
	if err != nil {
		t.Fatal(err)
	}
	band = f.artist(t, "Band")
	if band.thumb.Valid || band.fanart.Valid || band.summary.Valid || band.audioDBStatus.String != musicStatusUnmatched {
		t.Fatalf("Band = thumb %v fanart %v summary %v outcome %v", band.thumb, band.fanart, band.summary, band.audioDBStatus)
	}
}

// A photo a scan's provider gave the artist stays; the background, which
// only the stage gives, is set.
func TestArtistArtStageKeepsAProviderPhoto(t *testing.T) {
	f := newProviderFixture(t)
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{})
	f.scan(t)
	band := f.artist(t, "Band")
	spotify := "https://i.scdn.co/image/band"
	_, err := f.s.tx.DB.Exec(`UPDATE musicians SET thumb_source = ? WHERE id = ?`, spotify, band.id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.s.tx.DB.Exec(`DELETE FROM music_provider_matches WHERE provider = 'theaudiodb'`)
	if err != nil {
		t.Fatal(err)
	}
	f.art.audioDB = map[string]theaudiodb.Artist{testArtistMBID("Band"): {Thumb: "https://r2.theaudiodb.com/thumb.jpg", Fanart: "https://r2.theaudiodb.com/fanart.jpg"}}

	err = f.s.artistArtStage(context.Background(), []int64{band.id})
	if err != nil {
		t.Fatal(err)
	}
	band = f.artist(t, "Band")
	if band.thumb.String != spotify || band.fanart.String != "https://r2.theaudiodb.com/fanart.jpg" {
		t.Fatalf("Band = thumb %v fanart %v", band.thumb, band.fanart)
	}
}

func TestArtistArtStageAsksFanartTVForWhatTheAudioDBLacks(t *testing.T) {
	f := newProviderFixture(t)
	f.setSettings(func(s *LookupSettings) { s.FanartKey = "key"; s.AudioDBKey = "personal" })
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{})
	id := testArtistMBID("Band")
	f.art.audioDB = map[string]theaudiodb.Artist{id: {Thumb: "https://r2.theaudiodb.com/thumb.jpg"}}
	f.art.fanartArtists = map[string]fanarttv.Artist{id: {Thumb: "https://assets.fanart.tv/thumb.jpg", Background: "https://assets.fanart.tv/bg.jpg"}}

	f.scan(t)

	band := f.artist(t, "Band")
	if band.thumb.String != "https://r2.theaudiodb.com/thumb.jpg" || band.fanart.String != "https://assets.fanart.tv/bg.jpg" {
		t.Fatalf("Band = thumb %v fanart %v, want TheAudioDB's photo and fanart.tv's background", band.thumb, band.fanart)
	}
	if band.fanartStatus.String != musicStatusMatched || !slices.Contains(f.keys, "audiodb personal") {
		t.Fatalf("fanart.tv outcome %v keys %v", band.fanartStatus, f.keys)
	}
}

func TestArtistArtStageSkipsWhatTheServiceKeepsRefusing(t *testing.T) {
	f := newProviderFixture(t)
	f.s.lookupRetryDelay = time.Hour
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{})
	f.s.coverArt = nil
	f.art.err = providerhttp.ErrUnavailable

	f.scan(t)

	if band := f.artist(t, "Band"); band.audioDBStatus.Valid {
		t.Fatalf("outcome = %v: a refusal is not the artist's fault", band.audioDBStatus)
	}
	if status := f.s.Status().Lookups; *status.Stage != StageArtistArt || status.Failed != 1 {
		t.Fatalf("lookups = %+v", status)
	}
	f.retryQueued(t, "Album")
}
