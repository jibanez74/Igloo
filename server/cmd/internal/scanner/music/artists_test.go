package music

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"igloo/cmd/internal/database"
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

// The albums a stage leaves its artists to are listed in one query: each
// album once, for every artist.
func TestMusicianAlbumsListsEveryArtistsAlbumsOnce(t *testing.T) {
	f := newProviderFixture(t)
	f.tracks(t, "First", "Band", 1, ffprobe.FormatTags{})
	f.tracks(t, "Second", "Band", 1, ffprobe.FormatTags{})
	f.tracks(t, "Third", "Other", 1, ffprobe.FormatTags{})
	f.tracks(t, "Fourth", "Unlisted", 1, ffprobe.FormatTags{})
	f.scan(t)
	var rows []database.GetMusicianLookupRow
	for _, name := range []string{"Band", "Other"} {
		row, err := f.s.Queries.GetMusicianLookup(context.Background(), f.artist(t, name).id)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}

	albums, err := f.s.musicianAlbums(context.Background(), rows)
	if err != nil {
		t.Fatal(err)
	}
	var want []int64
	for _, title := range []string{"First", "Second", "Third"} {
		want = append(want, f.mbAlbum(t, title).id)
	}
	slices.Sort(want)
	if !slices.Equal(albums, want) {
		t.Fatalf("albums = %v, want %v", albums, want)
	}
	if albums, err = f.s.musicianAlbums(context.Background(), nil); err != nil || len(albums) != 0 {
		t.Fatalf("no artists: albums %v, err %v", albums, err)
	}
}

// Deleting an album takes its tracks' votes for their artists' MusicBrainz
// ids with it: an artist credited elsewhere takes the id its other credits
// carry, unless its match was fixed on MusicBrainz.
func TestDeletingAnAlbumVotesItsArtistsIDsAgain(t *testing.T) {
	const deletedID, keptID = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	for _, fixed := range []bool{false, true} {
		t.Run(map[bool]string{false: "automatic", true: "fixed"}[fixed], func(t *testing.T) {
			f := newProviderFixture(t)
			f.tracks(t, "Deleted", "Band", 2, ffprobe.FormatTags{MusicBrainzArtistID: deletedID})
			f.tracks(t, "Kept", "Band", 1, ffprobe.FormatTags{MusicBrainzArtistID: keptID})
			f.scan(t)
			band := f.artist(t, "Band")
			if band.musicbrainzID.String != deletedID {
				t.Fatalf("id = %v, want the one most credits carry", band.musicbrainzID)
			}
			want := keptID
			if fixed {
				want = "33333333-3333-4333-8333-333333333333"
				_, err := f.s.tx.DB.Exec(`INSERT INTO music_musician_metadata (musician_id, musicbrainz_id) VALUES (?1, ?2)
					ON CONFLICT (musician_id) DO UPDATE SET musicbrainz_id = ?2`, band.id, want)
				if err == nil {
					_, err = f.s.tx.DB.Exec(`UPDATE musicians SET match_locked = 'musicbrainz', musicbrainz_id = ?2 WHERE id = ?1`, band.id, want)
				}
				if err != nil {
					t.Fatal(err)
				}
			}

			var album int64
			err := f.s.tx.DB.QueryRow(`SELECT id FROM albums WHERE title = 'Deleted'`).Scan(&album)
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.s.Queries.DeleteAlbum(context.Background(), album)
			if err != nil {
				t.Fatal(err)
			}
			if band = f.artist(t, "Band"); band.musicbrainzID.String != want {
				t.Fatalf("id after the delete = %v, want %s", band.musicbrainzID, want)
			}
		})
	}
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
	f.s.AudioDB = nil
	f.tracks(t, "Demo", "Solo Act", 1, untagged)
	f.tracks(t, "Tape", "Common Name", 1, untagged)
	f.tracks(t, "Hits", "Famous Name", 1, untagged)
	f.mb.artists = map[string][]musicbrainz.Artist{
		"Solo Act":    {{ID: "other", Name: "Solo"}, {ID: "solo-id", Name: "Solo  Act!"}},
		"Common Name": {{ID: "a", Name: "Other", Aliases: []string{"common name"}, Score: 100}, {ID: "b", Name: "Common Name", Score: 90}},
		"Famous Name": {{ID: "famous-id", Name: "Famous Name", Score: 100}, {ID: "namesake", Name: "Famous Name", Score: 67}},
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
	famous := f.artist(t, "Famous Name")
	if famous.musicbrainzID.String != "famous-id" || famous.mbStatus.String != musicStatusMatched {
		t.Fatalf("Famous Name = %v %v", famous.musicbrainzID, famous.mbStatus)
	}
	status := f.s.Status().Lookups
	if *status.Stage != StageArtists || status.Matched != 2 || status.Unmatched != 1 {
		t.Fatalf("lookups = %+v", status)
	}

	// A settled artist is not searched again.
	f.mb.artistCalls = nil
	f.scan(t)
	if len(f.mb.artistCalls) != 0 {
		t.Fatalf("artist searches = %v", f.mb.artistCalls)
	}
}

// An artist no one is called is searched among the artists' other names; one
// a search of names found, picked or not, is not.
func TestArtistsStageSearchesOtherNamesWhenNoArtistIsCalledTheName(t *testing.T) {
	f := newProviderFixture(t)
	f.s.AudioDB = nil
	f.tracks(t, "En Vivo", "Los Enanitos Verdes", 1, untagged)
	f.tracks(t, "Tape", "Common Name", 1, untagged)
	f.tracks(t, "Demo", "Nobody Known", 1, untagged)
	f.tracks(t, "Split", "Shared Alias", 1, untagged)
	first := musicbrainz.Artist{ID: "first", Name: "Shared Alias Band", Aliases: []string{"Shared Alias"}, Score: 100}
	f.mb.artists = map[string][]musicbrainz.Artist{
		"Los Enanitos Verdes": {{ID: "other", Name: "Los Verdes"}},
		"Common Name":         {{ID: "a", Name: "Common Name", Score: 100}, {ID: "b", Name: "Common Name", Score: 100}},
		"Shared Alias":        {first},
	}
	f.mb.aliases = map[string][]musicbrainz.Artist{
		"Los Enanitos Verdes": {{ID: "enanitos-id", Name: "Enanitos Verdes", Aliases: []string{"Los Enanitos Verdes"}, Score: 100}},
		"Common Name":         {{ID: "c", Name: "Other", Aliases: []string{"Common Name"}, Score: 100}},
		"Shared Alias":        {first, {ID: "second", Name: "Another Act", Aliases: []string{"Shared Alias"}, Score: 100}},
	}

	f.scan(t)

	enanitos := f.artist(t, "Los Enanitos Verdes")
	if enanitos.musicbrainzID.String != "enanitos-id" || enanitos.mbStatus.String != musicStatusMatched {
		t.Fatalf("Los Enanitos Verdes = %v %v", enanitos.musicbrainzID, enanitos.mbStatus)
	}
	common := f.artist(t, "Common Name")
	if common.musicbrainzID.Valid || common.mbReason.String != artistReasonAmbiguous {
		t.Fatalf("Common Name = %v %v, want ambiguous", common.musicbrainzID, common.mbReason)
	}
	nobody := f.artist(t, "Nobody Known")
	if nobody.musicbrainzID.Valid || nobody.mbReason.String != artistReasonNoMatch {
		t.Fatalf("Nobody Known = %v %v, want no match", nobody.musicbrainzID, nobody.mbReason)
	}
	// The one artist the search of names found known by the name is not the
	// only one: the search of other names finds two.
	shared := f.artist(t, "Shared Alias")
	if shared.musicbrainzID.Valid || shared.mbReason.String != artistReasonAmbiguous {
		t.Fatalf("Shared Alias = %v %v, want ambiguous", shared.musicbrainzID, shared.mbReason)
	}
	calls := slices.Clone(f.mb.artistCalls)
	slices.Sort(calls)
	want := []string{"Common Name", "Los Enanitos Verdes", "Nobody Known", "Shared Alias", "alias Los Enanitos Verdes", "alias Nobody Known", "alias Shared Alias"}
	if !slices.Equal(calls, want) {
		t.Fatalf("artist searches = %v, want %v", calls, want)
	}
}

// A release from before an artist's rename credits the earlier name: the
// artist called the new one takes the credit's id all the same.
func TestMusicBrainzCreditGivesARenamedArtistItsID(t *testing.T) {
	f := newProviderFixture(t)
	f.s.AudioDB = nil
	f.tracks(t, "Need You Now", "Lady A", 2, untagged)
	f.mb.search = map[[2]string][]musicbrainz.Release{{"Need You Now", "Lady A"}: {{
		ID: "release", Title: "Need You Now", Status: "Official", GroupID: "group", PrimaryType: "Album", TrackCount: 2, Score: 100,
		Credits: []musicbrainz.Credit{{Name: "Lady Antebellum", ArtistName: "Lady A", ArtistID: "lady-a-id"}},
	}}}

	f.scan(t)

	artist := f.artist(t, "Lady A")
	if artist.musicbrainzID.String != "lady-a-id" {
		t.Fatalf("Lady A id = %v, want the credit's", artist.musicbrainzID)
	}
	if len(f.mb.artistCalls) != 0 {
		t.Fatalf("artist searches = %v, want none for a credited artist", f.mb.artistCalls)
	}
}

// A name the release writes goes before an artist's own name: the artist it
// credits outright keeps its id beside a renamed one, and an own name whose
// key is empty names nobody.
func TestSaveCreditArtistIDsTakesTheWrittenNameFirst(t *testing.T) {
	f := newProviderFixture(t)
	f.s.AudioDB = nil
	f.s.MusicBrainz = nil
	f.tracks(t, "Shared", "Lady A", 1, untagged)
	f.tracks(t, "Dots", "...", 1, untagged)
	f.scan(t)
	ctx := context.Background()
	credits := []musicbrainz.Credit{
		{Name: "Lady Antebellum", ArtistName: "Lady A", ArtistID: "country-id"},
		{Name: "Lady A", ArtistName: "Lady A", ArtistID: "blues-id"},
	}
	err := saveCreditArtistIDs(ctx, f.s.Queries, f.mbAlbum(t, "Shared").id, credits)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.artist(t, "Lady A").musicbrainzID.String; got != "blues-id" {
		t.Fatalf("Lady A id = %q, want the id of the credit written Lady A", got)
	}

	err = saveCreditArtistIDs(ctx, f.s.Queries, f.mbAlbum(t, "Dots").id, []musicbrainz.Credit{{Name: "Chk Chk Chk", ArtistName: "!!!", ArtistID: "chk-id"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.artist(t, "..."); got.musicbrainzID.Valid {
		t.Fatalf("... id = %v, want none", got.musicbrainzID)
	}
}

// A search by name that returns after the artist got an id elsewhere, as
// from the credits of an album an admin fixed, leaves that id alone.
func TestArtistSearchKeepsAnIDSetMeanwhile(t *testing.T) {
	f := newProviderFixture(t)
	f.s.AudioDB = nil
	f.tracks(t, "Demo", "Solo Act", 1, untagged)
	f.scan(t)
	ctx := context.Background()
	id := f.artist(t, "Solo Act").id
	row, err := f.s.Queries.GetMusicianLookup(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if row.MusicbrainzID.Valid {
		t.Fatalf("id = %v, want none before the search", row.MusicbrainzID)
	}

	err = f.s.Queries.SaveMusicianMusicBrainzID(ctx, database.SaveMusicianMusicBrainzIDParams{MusicianID: id, MusicbrainzID: sql.NullString{String: "credited-id", Valid: true}})
	if err != nil {
		t.Fatal(err)
	}
	err = f.s.Queries.ReconcileMusicArtistMusicBrainzID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	status, changed, err := f.s.saveArtistSearch(ctx, 1, row, []musicbrainz.Artist{{ID: "namesake-id", Name: "Solo Act"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if status != lookupSkipped || changed {
		t.Fatalf("status %q changed %v, want skipped", status, changed)
	}
	if got := f.artist(t, "Solo Act").musicbrainzID.String; got != "credited-id" {
		t.Fatalf("id = %q, want the credited one kept", got)
	}
}

func TestPickArtist(t *testing.T) {
	for name, tc := range map[string]struct {
		found      []musicbrainz.Artist
		id, reason string
	}{
		"none":        {reason: artistReasonNoMatch},
		"other names": {found: []musicbrainz.Artist{{ID: "x", Name: "Pink Floyd"}}, reason: artistReasonNoMatch},
		"the one":     {found: []musicbrainz.Artist{{ID: "x", Name: "Other"}, {ID: "p", Name: "P!nk"}}, id: "p"},
		"by alias":    {found: []musicbrainz.Artist{{ID: "p", Name: "Alecia Moore", Aliases: []string{"Pink", "P!nk"}}}, id: "p"},
		// Two artists share the name, whatever the search's order.
		"namesakes": {found: []musicbrainz.Artist{{ID: "p", Name: "P!nk"}, {ID: "q", Name: "Pnk"}}, reason: artistReasonAmbiguous},
		// The search rates one sure and its namesakes far below, in any order.
		"clear lead":        {found: []musicbrainz.Artist{{ID: "q", Name: "Pnk", Score: 67}, {ID: "p", Name: "P!nk", Score: 100}}, id: "p"},
		"lead at the limit": {found: []musicbrainz.Artist{{ID: "p", Name: "P!nk", Score: 100}, {ID: "q", Name: "Pnk", Score: 75}, {ID: "r", Name: "PINK", Score: 74}}, id: "p"},
		"small lead":        {found: []musicbrainz.Artist{{ID: "p", Name: "P!nk", Score: 100}, {ID: "q", Name: "Pnk", Score: 76}}, reason: artistReasonAmbiguous},
		"tie":               {found: []musicbrainz.Artist{{ID: "p", Name: "P!nk", Score: 100}, {ID: "q", Name: "Pnk", Score: 100}}, reason: artistReasonAmbiguous},
		"lead not sure":     {found: []musicbrainz.Artist{{ID: "p", Name: "P!nk", Score: 90}, {ID: "q", Name: "Pnk", Score: 50}}, reason: artistReasonAmbiguous},
		"alias lead":        {found: []musicbrainz.Artist{{ID: "p", Name: "Alecia Moore", Aliases: []string{"P!nk"}, Score: 100}, {ID: "q", Name: "Pnk", Score: 64}}, id: "p"},
		// A sure artist called the name is taken beside its band, known by the
		// name; a sure band known by the name needs the artist called it far below.
		"called over known":      {found: []musicbrainz.Artist{{ID: "b", Name: "P!nk and the Band", Aliases: []string{"P!nk"}, Score: 95}, {ID: "p", Name: "P!nk", Score: 100}}, id: "p"},
		"called ties with known": {found: []musicbrainz.Artist{{ID: "b", Name: "P!nk and the Band", Aliases: []string{"P!nk"}, Score: 100}, {ID: "p", Name: "P!nk", Score: 100}}, id: "p"},
		"called beside namesake": {found: []musicbrainz.Artist{{ID: "b", Name: "P!nk and the Band", Aliases: []string{"P!nk"}, Score: 95}, {ID: "p", Name: "P!nk", Score: 100}, {ID: "q", Name: "Pnk", Score: 80}}, reason: artistReasonAmbiguous},
		"known over called":      {found: []musicbrainz.Artist{{ID: "b", Name: "P!nk and the Band", Aliases: []string{"P!nk"}, Score: 100}, {ID: "p", Name: "P!nk", Score: 80}}, reason: artistReasonAmbiguous},
		// A higher-rated artist of another name does not count as a namesake.
		"other name rated higher": {found: []musicbrainz.Artist{{ID: "x", Name: "Pink Floyd", Score: 100}, {ID: "p", Name: "P!nk", Score: 100}, {ID: "q", Name: "Pnk", Score: 70}}, id: "p"},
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

// Saving the same art again writes nothing, so the artist keeps its
// updated_at.
func TestApplyMusicianArtLeavesAnUnchangedArtistAlone(t *testing.T) {
	f := newProviderFixture(t)
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{})
	f.art.audioDB = map[string]theaudiodb.Artist{testArtistMBID("Band"): {Thumb: "https://r2.theaudiodb.com/thumb.jpg", Fanart: "https://r2.theaudiodb.com/fanart.jpg"}}
	f.scan(t)
	band := f.artist(t, "Band")
	_, err := f.s.tx.DB.Exec(`UPDATE musicians SET updated_at = '2000-01-01 00:00:00' WHERE id = ?`, band.id)
	if err != nil {
		t.Fatal(err)
	}

	err = f.s.Queries.ApplyMusicianArt(context.Background(), band.id)
	if err != nil {
		t.Fatal(err)
	}
	var updated string
	err = f.s.tx.DB.QueryRow(`SELECT updated_at FROM musicians WHERE id = ?`, band.id).Scan(&updated)
	if err != nil || updated != "2000-01-01 00:00:00" {
		t.Fatalf("updated_at = %q, err %v: an unchanged artist was written", updated, err)
	}
}

// A photo a scan's provider gave the artist stays; the background, which
// only the stage gives, is set.
// TheAudioDB's photo wins over the one the artist's Spotify match gave.
func TestArtistArtStageWinsOverASpotifyPhoto(t *testing.T) {
	f := newProviderFixture(t)
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{})
	f.scan(t)
	band := f.artist(t, "Band")
	ctx := context.Background()
	spotify := "https://i.scdn.co/image/band"
	err := f.s.Queries.SaveMusicianSpotify(ctx, database.SaveMusicianSpotifyParams{MusicianID: band.id, Thumb: sql.NullString{String: spotify, Valid: true}})
	if err != nil {
		t.Fatal(err)
	}
	err = f.s.Queries.ApplyMusicianArt(ctx, band.id)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.artist(t, "Band").thumb.String; got != spotify {
		t.Fatalf("photo = %q, want Spotify's while TheAudioDB has none", got)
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
	if band.thumb.String != "https://r2.theaudiodb.com/thumb.jpg" || band.fanart.String != "https://r2.theaudiodb.com/fanart.jpg" {
		t.Fatalf("Band = thumb %v fanart %v, want TheAudioDB's", band.thumb, band.fanart)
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

// fanart.tv failing, or refusing, never costs what TheAudioDB found.
func TestArtistArtStageKeepsTheAudioDBWhenFanartTVFails(t *testing.T) {
	for name, fanartErr := range map[string]error{"failing": errors.New("connection reset"), "refusing": providerhttp.ErrUnavailable} {
		t.Run(name, func(t *testing.T) {
			f := newProviderFixture(t)
			f.setSettings(func(s *LookupSettings) { s.FanartKey = "key" })
			f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{})
			f.art.audioDB = map[string]theaudiodb.Artist{testArtistMBID("Band"): {Thumb: "https://r2.theaudiodb.com/thumb.jpg", Biography: "A band."}}
			f.art.fanartErr = fanartErr

			f.scan(t)

			band := f.artist(t, "Band")
			if band.thumb.String != "https://r2.theaudiodb.com/thumb.jpg" || band.summary.String != "A band." || band.audioDBStatus.String != musicStatusMatched {
				t.Fatalf("Band = thumb %v summary %v outcome %v", band.thumb, band.summary, band.audioDBStatus)
			}
			wantFanart := sql.NullString{String: musicStatusFailed, Valid: true}
			if errors.Is(fanartErr, providerhttp.ErrUnavailable) {
				wantFanart = sql.NullString{}
			}
			if band.fanartStatus != wantFanart {
				t.Fatalf("fanart.tv outcome = %v, want %v", band.fanartStatus, wantFanart)
			}
			// A refusal waits for the retry pass; a failure for its backoff.
			if wantFanart.Valid {
				f.retryQueued(t)
			} else {
				f.retryQueued(t, "Album")
			}
		})
	}
}

// What fanart.tv gave for the artist's old id goes with it: when fanart.tv
// is left out since, when it fails for the new id, and when a key change
// forgot the id it was for.
func TestArtistArtStageForgetsFanartTVImagesOfAnOldID(t *testing.T) {
	for name, change := range map[string]func(*providerFixture){
		"left out": func(f *providerFixture) { f.setSettings(func(s *LookupSettings) { s.FanartKey = "" }) },
		"failing":  func(f *providerFixture) { f.art.fanartErr = errors.New("connection reset") },
		"key forgot": func(f *providerFixture) {
			f.setSettings(func(s *LookupSettings) { s.FanartKey = "" })
			f.forgetOutcomes(t, "fanarttv")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newProviderFixture(t)
			f.setSettings(func(s *LookupSettings) { s.FanartKey = "key" })
			f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{})
			f.art.fanartArtists = map[string]fanarttv.Artist{testArtistMBID("Band"): {Background: "https://assets.fanart.tv/bg.jpg"}}
			f.scan(t)
			band := f.artist(t, "Band")
			if band.fanart.String != "https://assets.fanart.tv/bg.jpg" {
				t.Fatalf("fanart = %v", band.fanart)
			}

			change(f)
			_, err := f.s.tx.DB.Exec(`UPDATE musicians SET musicbrainz_id = 'moved' WHERE id = ?`, band.id)
			if err != nil {
				t.Fatal(err)
			}
			err = f.s.artistArtStage(context.Background(), []int64{band.id})
			if err != nil {
				t.Fatal(err)
			}
			if band = f.artist(t, "Band"); band.fanart.Valid {
				t.Fatalf("fanart = %v, want the old id's gone", band.fanart)
			}
		})
	}
}

// An artist that lost its MusicBrainz id, as when the tag that gave it is
// removed and no search finds another, loses the photo, background and
// biography found for that id, and no provider is asked. Should the id come
// back, the artist is looked up again.
func TestArtistArtStageDropsTheArtOfALostID(t *testing.T) {
	f := newProviderFixture(t)
	f.setSettings(func(s *LookupSettings) { s.FanartKey = "key" })
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{})
	id := testArtistMBID("Band")
	f.art.audioDB = map[string]theaudiodb.Artist{id: {Thumb: "https://r2.theaudiodb.com/thumb.jpg", Biography: "A band."}}
	f.art.fanartArtists = map[string]fanarttv.Artist{id: {Background: "https://assets.fanart.tv/bg.jpg"}}
	f.scan(t)
	band := f.artist(t, "Band")
	if !band.thumb.Valid || !band.fanart.Valid || !band.summary.Valid {
		t.Fatalf("Band = thumb %v fanart %v summary %v", band.thumb, band.fanart, band.summary)
	}

	_, err := f.s.tx.DB.Exec(`UPDATE musicians SET musicbrainz_id = NULL WHERE id = ?`, band.id)
	if err != nil {
		t.Fatal(err)
	}
	f.art.reset()
	err = f.s.artistArtStage(context.Background(), []int64{band.id})
	if err != nil {
		t.Fatal(err)
	}
	band = f.artist(t, "Band")
	if band.thumb.Valid || band.fanart.Valid || band.summary.Valid || band.audioDBStatus.Valid || band.fanartStatus.Valid {
		t.Fatalf("Band = thumb %v fanart %v summary %v outcomes %v %v, want everything gone", band.thumb, band.fanart, band.summary, band.audioDBStatus, band.fanartStatus)
	}
	if requests := f.art.requests(); len(requests) != 0 {
		t.Fatalf("requests = %v, want none for an artist with no id", requests)
	}
	row, err := f.s.Queries.GetMusicianLookup(context.Background(), band.id)
	if err != nil {
		t.Fatal(err)
	}
	if holdsArtistArt(row) {
		t.Fatal("the artist is still read by every pass")
	}

	_, err = f.s.tx.DB.Exec(`UPDATE musicians SET musicbrainz_id = ? WHERE id = ?`, id, band.id)
	if err != nil {
		t.Fatal(err)
	}
	err = f.s.artistArtStage(context.Background(), []int64{band.id})
	if err != nil {
		t.Fatal(err)
	}
	if band = f.artist(t, "Band"); band.thumb.String != "https://r2.theaudiodb.com/thumb.jpg" || band.summary.String != "A band." {
		t.Fatalf("Band = thumb %v summary %v, want the art back with the id", band.thumb, band.summary)
	}
}

// Art dropped for another id takes the outcomes that found it along: an id
// whose fanart.tv background went when the tags named another, which
// TheAudioDB covered alone, gets it back with the id.
func TestArtistArtStageAsksAgainForAnIDThatComesBack(t *testing.T) {
	const other = "a0b1c2d3-0000-4000-8000-0000000000ff"
	f := newProviderFixture(t)
	f.setSettings(func(s *LookupSettings) { s.FanartKey = "key" })
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{})
	id := testArtistMBID("Band")
	f.art.audioDB = map[string]theaudiodb.Artist{
		id:    {Thumb: "https://r2.theaudiodb.com/thumb.jpg"},
		other: {Thumb: "https://r2.theaudiodb.com/other.jpg", Fanart: "https://r2.theaudiodb.com/other-bg.jpg"},
	}
	f.art.fanartArtists = map[string]fanarttv.Artist{id: {Background: "https://assets.fanart.tv/bg.jpg"}}
	f.scan(t)
	band := f.artist(t, "Band")
	if band.fanart.String != "https://assets.fanart.tv/bg.jpg" {
		t.Fatalf("fanart = %v", band.fanart)
	}

	for _, mbid := range []string{other, id} {
		_, err := f.s.tx.DB.Exec(`UPDATE musicians SET musicbrainz_id = ? WHERE id = ?`, mbid, band.id)
		if err != nil {
			t.Fatal(err)
		}
		err = f.s.artistArtStage(context.Background(), []int64{band.id})
		if err != nil {
			t.Fatal(err)
		}
	}
	if band = f.artist(t, "Band"); band.thumb.String != "https://r2.theaudiodb.com/thumb.jpg" || band.fanart.String != "https://assets.fanart.tv/bg.jpg" {
		t.Fatalf("Band = thumb %v fanart %v, want the returning id's art back", band.thumb, band.fanart)
	}
}

// Refresh Metadata forgets the artist's outcomes but not its art: a lookup
// that then fails keeps the photo, background and biography still found for
// its id.
func TestArtistArtStageKeepsArtWhenALookupAfterARefreshFails(t *testing.T) {
	f := newProviderFixture(t)
	f.setSettings(func(s *LookupSettings) { s.FanartKey = "key" })
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{})
	id := testArtistMBID("Band")
	f.art.audioDB = map[string]theaudiodb.Artist{id: {Thumb: "https://r2.theaudiodb.com/thumb.jpg", Biography: "A band."}}
	f.art.fanartArtists = map[string]fanarttv.Artist{id: {Background: "https://assets.fanart.tv/bg.jpg"}}
	f.scan(t)
	band := f.artist(t, "Band")

	err := f.s.Queries.DeleteMusicianLookupOutcomes(context.Background(), band.id)
	if err != nil {
		t.Fatal(err)
	}
	f.art.err = errors.New("HTTP 500")
	err = f.s.artistArtStage(context.Background(), []int64{band.id})
	if err != nil {
		t.Fatal(err)
	}
	band = f.artist(t, "Band")
	if band.thumb.String != "https://r2.theaudiodb.com/thumb.jpg" || band.fanart.String != "https://assets.fanart.tv/bg.jpg" || band.summary.String != "A band." {
		t.Fatalf("Band = thumb %v fanart %v summary %v, want them kept", band.thumb, band.fanart, band.summary)
	}
	if band.audioDBStatus.String != musicStatusFailed {
		t.Fatalf("TheAudioDB outcome = %v", band.audioDBStatus)
	}
	if status := f.s.Status().Lookups; status.Matched != 0 || status.Failed != 1 {
		t.Fatalf("lookups = %+v, want the kept art counted as a failed lookup", status)
	}
}

// An artist TheAudioDB has no art for, whose fanart.tv lookup was refused,
// could not be looked up: it counts as failed, not as without art.
func TestArtistArtStageCountsAFanartTVRefusalAsFailed(t *testing.T) {
	f := newProviderFixture(t)
	f.s.lookupRetryDelay = time.Hour
	f.setSettings(func(s *LookupSettings) { s.FanartKey = "key" })
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{})
	f.s.CoverArt = nil
	f.art.fanartErr = providerhttp.ErrUnavailable

	f.scan(t)

	if status := f.s.Status().Lookups; *status.Stage != StageArtistArt || status.Failed != 1 || status.Unmatched != 0 {
		t.Fatalf("lookups = %+v", status)
	}
	f.retryQueued(t, "Album")
}

func TestArtistArtStageSkipsWhatTheServiceKeepsRefusing(t *testing.T) {
	f := newProviderFixture(t)
	f.s.lookupRetryDelay = time.Hour
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{})
	f.s.CoverArt = nil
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
