package music

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/musicbrainz"
	"igloo/cmd/internal/providerhttp"
	"igloo/cmd/internal/scanner/musicmatch"
	"igloo/cmd/internal/scanner/scannertest"
)

// fakeMusicBrainz answers from maps and records every request.
type fakeMusicBrainz struct {
	mu       sync.Mutex
	releases map[string]musicbrainz.Release
	groups   map[string][]musicbrainz.Release
	// search answers by title and artist; an absent key finds nothing.
	search map[[2]string][]musicbrainz.Release
	// words answers a search by any word of the artist, by title and artist.
	words map[[2]string][]musicbrainz.Release
	// artists answers an artist search by name; an absent name finds
	// nothing.
	artists map[string][]musicbrainz.Artist
	// aliases answers a search of artists' other names, by name.
	aliases map[string][]musicbrainz.Artist
	// err, when set, answers every request.
	err   error
	calls []string
	// artistCalls are the artist searches, apart from the album requests.
	artistCalls []string
}

func (f *fakeMusicBrainz) record(call string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	return f.err
}

func (f *fakeMusicBrainz) Release(_ context.Context, id string) (musicbrainz.Release, error) {
	err := f.record("release " + id)
	if err != nil {
		return musicbrainz.Release{}, err
	}
	release, ok := f.releases[id]
	if !ok {
		return musicbrainz.Release{}, providerhttp.ErrNotFound
	}
	return release, nil
}

func (f *fakeMusicBrainz) GroupReleases(_ context.Context, groupID string) ([]musicbrainz.Release, error) {
	err := f.record("group " + groupID)
	if err != nil {
		return nil, err
	}
	return f.groups[groupID], nil
}

func (f *fakeMusicBrainz) SearchReleases(_ context.Context, title, artist string) ([]musicbrainz.Release, error) {
	err := f.record(fmt.Sprintf("search %q %q", title, artist))
	if err != nil {
		return nil, err
	}
	return f.search[[2]string{title, artist}], nil
}

func (f *fakeMusicBrainz) SearchReleasesByArtistWords(_ context.Context, title, artist string) ([]musicbrainz.Release, error) {
	err := f.record(fmt.Sprintf("words %q %q", title, artist))
	if err != nil {
		return nil, err
	}
	return f.words[[2]string{title, artist}], nil
}

func (f *fakeMusicBrainz) SearchArtists(_ context.Context, name string) ([]musicbrainz.Artist, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.artistCalls = append(f.artistCalls, name)
	if f.err != nil {
		return nil, f.err
	}
	return f.artists[name], nil
}

func (f *fakeMusicBrainz) SearchArtistsByAlias(_ context.Context, name string) ([]musicbrainz.Artist, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.artistCalls = append(f.artistCalls, "alias "+name)
	if f.err != nil {
		return nil, f.err
	}
	return f.aliases[name], nil
}

func (f *fakeMusicBrainz) Artist(_ context.Context, id string) (musicbrainz.Artist, error) {
	err := f.record("artist " + id)
	if err != nil {
		return musicbrainz.Artist{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, found := range f.artists {
		for _, artist := range found {
			if artist.ID == id {
				return artist, nil
			}
		}
	}
	return musicbrainz.Artist{}, providerhttp.ErrNotFound
}

func (f *fakeMusicBrainz) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeMusicBrainz) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

type mbFixture struct {
	*artFixture
	mb       *fakeMusicBrainz
	settings LookupSettings
	baseURLs []string
	mu       sync.Mutex
}

func newMBFixture(t *testing.T) *mbFixture {
	t.Helper()
	f := &mbFixture{artFixture: newArtFixture(t), mb: &fakeMusicBrainz{}, settings: LookupSettings{Enabled: true, MusicBrainzURL: "https://musicbrainz.org"}}
	f.s.MusicBrainz = func(baseURL string) MusicBrainzService {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.baseURLs = append(f.baseURLs, baseURL)
		return f.mb
	}
	f.s.LookupSettings = func() LookupSettings {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.settings
	}
	return f
}

// tracks writes count tracks of album by artist, each tagged by tags; tracks
// of another disc are other files.
func (f *mbFixture) tracks(t *testing.T, album, artist string, count int, tags ffprobe.FormatTags) {
	t.Helper()
	for i := 1; i <= count; i++ {
		rel := filepath.Join(artist, album, fmt.Sprintf("%s%02d.m4a", tags.Disc, i))
		path := filepath.Join(f.musicDir, rel)
		scannertest.WriteFile(t, path, "audio "+rel)
		trackTags := tags
		trackTags.Title, trackTags.Artist, trackTags.AlbumArtist, trackTags.Album = fmt.Sprintf("Song %d", i), artist, artist, album
		trackTags.Track = fmt.Sprint(i)
		// A tagged artist id leaves the artist stages nothing to search for,
		// so the album stage's line is the latest.
		if trackTags.MusicBrainzArtistID == "" {
			trackTags.MusicBrainzArtistID = testArtistMBID(artist)
		}
		f.probes[path] = testMusicMetadataWithTags(trackTags)
	}
}

// testArtistMBID is a UUID that stands for the artist in tests.
func testArtistMBID(artist string) string {
	sum := sha256.Sum256([]byte(artist))
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

type mbAlbum struct {
	id                            int64
	releaseID, groupID            sql.NullString
	releaseDate                   sql.NullString
	year, totalTracks             sql.NullInt64
	albumType                     sql.NullString
	status, reason, candidate     sql.NullString
	attempts                      int64
	fallbackRelease, fallbackType sql.NullString
}

func (f *mbFixture) mbAlbum(t *testing.T, title string) mbAlbum {
	t.Helper()
	var a mbAlbum
	err := f.s.tx.DB.QueryRow(`SELECT a.id, a.musicbrainz_release_id, a.musicbrainz_release_group_id, a.release_date, a.year,
		a.total_tracks, a.album_type, o.status, o.reason, o.candidate, COALESCE(o.attempts, 0), md.musicbrainz_release_id, md.musicbrainz_album_type
		FROM albums a
		LEFT JOIN music_provider_matches o ON o.entity_type = 'album' AND o.entity_id = a.id AND o.provider = 'musicbrainz'
		LEFT JOIN music_album_metadata md ON md.album_id = a.id
		WHERE a.title = ?`, title).Scan(&a.id, &a.releaseID, &a.groupID, &a.releaseDate, &a.year, &a.totalTracks, &a.albumType,
		&a.status, &a.reason, &a.candidate, &a.attempts, &a.fallbackRelease, &a.fallbackType)
	if err != nil {
		t.Fatalf("read album %q: %v", title, err)
	}
	return a
}

func adeleRelease(id string, tracks int, date string) musicbrainz.Release {
	return musicbrainz.Release{
		ID: id, Title: "21", Status: "Official", Date: date, GroupID: "group-21", PrimaryType: "Album",
		Credits:    []musicbrainz.Credit{{Name: "Adele", ArtistID: "adele-id"}},
		TrackCount: tracks, Score: 100,
	}
}

func TestMusicBrainzStageMatchesASearchAndStoresTheFallbacks(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "21 (Deluxe Edition)", "Adele", 3, ffprobe.FormatTags{})
	f.mb.search = map[[2]string][]musicbrainz.Release{
		{"21", "Adele"}: {adeleRelease("bonus", 15, "2011-02-22"), adeleRelease("three", 3, "2011-01-19")},
	}

	f.scan(t)

	album := f.mbAlbum(t, "21 (Deluxe Edition)")
	if album.status.String != musicStatusMatched || album.reason.String != musicBrainzReasonSearch || album.candidate.Valid {
		t.Fatalf("outcome = %v %v candidate %v", album.status, album.reason, album.candidate)
	}
	if album.releaseID.String != "three" || album.groupID.String != "group-21" {
		t.Fatalf("release = %v group %v, want the 3-track release", album.releaseID, album.groupID)
	}
	if album.releaseDate.String != "2011-01-19" || album.year.Int64 != 2011 {
		t.Fatalf("date = %v year %v, want the release's as fallback", album.releaseDate, album.year)
	}
	if album.albumType.String != "album" || album.totalTracks.Int64 != 3 {
		t.Fatalf("type = %v tracks %v", album.albumType, album.totalTracks)
	}
	status := f.s.Status().Lookups
	if status.Stage == nil || *status.Stage != StageMusicBrainz || status.Total != 1 || status.Processed != 1 || status.Matched != 1 {
		t.Fatalf("lookups = %+v", status)
	}
	if len(f.baseURLs) != 1 || f.baseURLs[0] != "https://musicbrainz.org" {
		t.Fatalf("service urls = %v", f.baseURLs)
	}

	// A settled album is not looked up again.
	f.mb.reset()
	f.scan(t)
	if calls := f.mb.requests(); len(calls) != 0 {
		t.Fatalf("second pass sent %v", calls)
	}
}

func TestMusicBrainzStageKeepsWhatTheTagsSay(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "21", "Adele", 2, ffprobe.FormatTags{Date: "2011-01-24", MusicBrainzReleaseID: "f1c6b4cb-0b33-4a1e-a6a0-cf6b4a0d7a2e"})
	f.mb.releases = map[string]musicbrainz.Release{"f1c6b4cb-0b33-4a1e-a6a0-cf6b4a0d7a2e": adeleRelease("f1c6b4cb-0b33-4a1e-a6a0-cf6b4a0d7a2e", 11, "2013-03-07")}

	f.scan(t)

	if calls := f.mb.requests(); len(calls) != 1 || calls[0] != "release f1c6b4cb-0b33-4a1e-a6a0-cf6b4a0d7a2e" {
		t.Fatalf("requests = %v, want the tag release only", calls)
	}
	album := f.mbAlbum(t, "21")
	if album.reason.String != musicBrainzReasonRelease || album.candidate.String != "f1c6b4cb-0b33-4a1e-a6a0-cf6b4a0d7a2e" {
		t.Fatalf("outcome = %v candidate %v", album.reason, album.candidate)
	}
	if album.releaseDate.String != "2011-01-24" || album.groupID.String != "group-21" {
		t.Fatalf("date = %v group %v, want the tag date and the release's group", album.releaseDate, album.groupID)
	}
}

func TestMusicBrainzStageLooksAnAlbumUpAgainWhenItsTagsNameAnotherRelease(t *testing.T) {
	row := database.GetMusicAlbumMusicBrainzLookupRow{Status: sql.NullString{String: musicStatusMatched, Valid: true}}
	now := time.Unix(1_000, 0)
	if needsMusicBrainz(row, now) {
		t.Fatal("a searched match with no tag id is final")
	}
	row.TagReleaseGroupID = "g"
	if !needsMusicBrainz(row, now) {
		t.Fatal("a tag group the lookup did not start from must be looked up")
	}
	row.Candidate = sql.NullString{String: "group g", Valid: true}
	if needsMusicBrainz(row, now) {
		t.Fatal("the group the lookup started from is settled")
	}
	row.TagReleaseID = "r"
	if !needsMusicBrainz(row, now) {
		t.Fatal("a tag release wins over the group the lookup started from")
	}
	row = database.GetMusicAlbumMusicBrainzLookupRow{Status: sql.NullString{String: musicStatusFailed, Valid: true}, RetryAfter: sql.NullInt64{Int64: 2_000, Valid: true}}
	if needsMusicBrainz(row, now) || !needsMusicBrainz(row, time.Unix(2_000, 0)) {
		t.Fatal("a failed lookup waits for its retry time")
	}
	row.TagReleaseID = "r2"
	if !needsMusicBrainz(row, now) {
		t.Fatal("a failure waits only for the id it was looking up")
	}
	row.TagReleaseID = ""
	row.RetryAfter = sql.NullInt64{}
	if !needsMusicBrainz(row, now) {
		t.Fatal("a first failure is retried on the next pass")
	}
}

func TestMusicBrainzStagePicksTheGroupsClosestRelease(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "Own the Night", "Lady A", 2, ffprobe.FormatTags{MusicBrainzReleaseGroupID: "a0b1c2d3-0000-4000-8000-000000000001"})
	f.mb.groups = map[string][]musicbrainz.Release{"a0b1c2d3-0000-4000-8000-000000000001": {
		{ID: "deluxe", Title: "Own the Night (Deluxe)", GroupID: "a0b1c2d3-0000-4000-8000-000000000001", TrackCount: 15, PrimaryType: "Album"},
		{ID: "two", Title: "Own the Night", GroupID: "a0b1c2d3-0000-4000-8000-000000000001", TrackCount: 2, PrimaryType: "Album"},
	}}

	f.scan(t)

	album := f.mbAlbum(t, "Own the Night")
	if album.releaseID.String != "two" || album.reason.String != musicBrainzReasonGroup {
		t.Fatalf("release = %v reason %v", album.releaseID, album.reason)
	}
	if calls := f.mb.requests(); len(calls) != 1 {
		t.Fatalf("requests = %v, want the group browse only", calls)
	}
}

func TestMusicBrainzStageFallsThroughAnUnknownTagID(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "21", "Adele", 1, ffprobe.FormatTags{MusicBrainzReleaseID: "00000000-0000-4000-8000-000000000000"})
	f.mb.search = map[[2]string][]musicbrainz.Release{{"21", "Adele"}: {adeleRelease("one", 1, "2011")}}

	f.scan(t)

	album := f.mbAlbum(t, "21")
	// The tag id still wins over the match it fell through to.
	if album.reason.String != musicBrainzReasonSearch || album.fallbackRelease.String != "one" || album.releaseID.String != "00000000-0000-4000-8000-000000000000" {
		t.Fatalf("reason %v fallback %v release %v", album.reason, album.fallbackRelease, album.releaseID)
	}
	f.mb.reset()
	f.scan(t)
	if calls := f.mb.requests(); len(calls) != 0 {
		t.Fatalf("the settled tag id was looked up again: %v", calls)
	}
}

// A tag release MusicBrainz does not know falls back to the tag release
// group, so the outcome depends on the group too: tags that come to name
// another group look the album up again.
func TestMusicBrainzStageLooksAgainWhenTheFallbackGroupChanges(t *testing.T) {
	const group, otherGroup = "a0b1c2d3-0000-4000-8000-000000000001", "a0b1c2d3-0000-4000-8000-000000000002"
	f := newMBFixture(t)
	f.tracks(t, "21", "Adele", 1, ffprobe.FormatTags{MusicBrainzReleaseID: "00000000-0000-4000-8000-000000000000", MusicBrainzReleaseGroupID: group})
	f.mb.groups = map[string][]musicbrainz.Release{group: {adeleRelease("one", 1, "2011")}}

	f.scan(t)

	album := f.mbAlbum(t, "21")
	if album.reason.String != musicBrainzReasonGroup || album.fallbackRelease.String != "one" {
		t.Fatalf("reason %v fallback %v", album.reason, album.fallbackRelease)
	}
	needs := func() bool {
		t.Helper()
		row, err := f.s.Queries.GetMusicAlbumMusicBrainzLookup(context.Background(), album.id)
		if err != nil {
			t.Fatal(err)
		}
		return needsMusicBrainz(row, time.Now())
	}
	if needs() {
		t.Fatal("the settled album is looked up again")
	}
	_, err := f.s.tx.DB.Exec(`UPDATE music_track_metadata SET mb_release_group_id = ? WHERE track_id IN (SELECT id FROM tracks WHERE album_id = ?)`, otherGroup, album.id)
	if err != nil {
		t.Fatal(err)
	}
	if !needs() {
		t.Fatal("a corrected group tag left the old group's match settled")
	}
}

// A group id written into the release tag and then moved to the group tag
// is another basis: the group is asked for once the tag is corrected.
func TestMusicBrainzStageLooksAgainWhenAReleaseTagMovesToTheGroupTag(t *testing.T) {
	const group = "a0b1c2d3-0000-4000-8000-000000000001"
	f := newMBFixture(t)
	f.tracks(t, "21", "Adele", 1, ffprobe.FormatTags{MusicBrainzReleaseID: group})
	f.scan(t)
	album := f.mbAlbum(t, "21")
	_, err := f.s.tx.DB.Exec(`UPDATE music_track_metadata SET mb_release_id = NULL, mb_release_group_id = ? WHERE track_id IN (SELECT id FROM tracks WHERE album_id = ?)`, group, album.id)
	if err != nil {
		t.Fatal(err)
	}
	row, err := f.s.Queries.GetMusicAlbumMusicBrainzLookup(context.Background(), album.id)
	if err != nil {
		t.Fatal(err)
	}
	if !needsMusicBrainz(row, time.Now()) {
		t.Fatal("the id moved to the group tag left the release tag's outcome settled")
	}
}

func TestMusicBrainzStageComparesTheBestMatchWithItsGroup(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "21", "Adele", 2, ffprobe.FormatTags{})
	f.mb.search = map[[2]string][]musicbrainz.Release{{"21", "Adele"}: {adeleRelease("eleven", 11, "2011")}}
	f.mb.groups = map[string][]musicbrainz.Release{"group-21": {adeleRelease("eleven", 11, "2011"), adeleRelease("two", 2, "2011")}}

	f.scan(t)

	if album := f.mbAlbum(t, "21"); album.releaseID.String != "two" {
		t.Fatalf("release = %v, want the group's 2-track edition", album.releaseID)
	}
}

func TestMusicBrainzStageCountsAPartialAlbumByItsTagTotal(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "Have a Nice Day", "Bon Jovi", 2, ffprobe.FormatTags{TrackTotal: "13"})
	single := musicbrainz.Release{ID: "single", Title: "Have a Nice Day", Status: "Official", Date: "2005", GroupID: "single-group", PrimaryType: "Single",
		Credits: []musicbrainz.Credit{{Name: "Bon Jovi"}}, TrackCount: 2, Score: 100}
	album := single
	album.ID, album.GroupID, album.PrimaryType, album.TrackCount = "album", "album-group", "Album", 13
	f.mb.search = map[[2]string][]musicbrainz.Release{{"Have a Nice Day", "Bon Jovi"}: {single, album}}

	f.scan(t)

	got := f.mbAlbum(t, "Have a Nice Day")
	if got.releaseID.String != "album" || got.groupID.String != "album-group" || got.albumType.String != "album" {
		t.Fatalf("release = %v group %v type %v, want the 13-track album", got.releaseID, got.groupID, got.albumType)
	}
	calls := f.mb.requests()
	if len(calls) != 1 {
		t.Fatalf("requests = %v, want the one search", calls)
	}
}

// A file count says the album has no fewer tracks, never that it has no more.
func TestMusicBrainzStageMatchesALongerReleaseOfAPartialAlbum(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "Mount Pleasant", "Kelsea Ballerini", 1, ffprobe.FormatTags{})
	ep := musicbrainz.Release{ID: "ep", Title: "Mount Pleasant", Status: "Official", GroupID: "ep-group", PrimaryType: "EP",
		Credits: []musicbrainz.Credit{{Name: "Kelsea Ballerini"}}, TrackCount: 5, Score: 100}
	f.mb.search = map[[2]string][]musicbrainz.Release{{"Mount Pleasant", "Kelsea Ballerini"}: {ep}}
	f.mb.groups = map[string][]musicbrainz.Release{"ep-group": {ep}}

	f.scan(t)

	album := f.mbAlbum(t, "Mount Pleasant")
	if album.releaseID.String != "ep" || album.reason.String != musicBrainzReasonSearch {
		t.Fatalf("release = %v reason %v, want the 5-track EP the file is from", album.releaseID, album.reason)
	}
}

// needYouNow is an edition of a twelve-track album's release group.
func needYouNow(id, status string, tracks int) musicbrainz.Release {
	return musicbrainz.Release{
		ID: id, Title: "Need You Now", Status: status, GroupID: "album-group", PrimaryType: "Album",
		Credits: []musicbrainz.Credit{{Name: "Lady A"}}, TrackCount: tracks, Score: 100,
	}
}

func TestMusicBrainzStageLeavesARejectedEditionOutOfItsGroup(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "Need You Now", "Lady A", 12, ffprobe.FormatTags{TrackTotal: "12"})
	editions := []musicbrainz.Release{needYouNow("official", "Official", 22), needYouNow("promo", "Promotion", 15)}
	f.mb.search = map[[2]string][]musicbrainz.Release{{"Need You Now", "Lady A"}: editions}
	f.mb.groups = map[string][]musicbrainz.Release{"album-group": editions}

	f.scan(t)

	album := f.mbAlbum(t, "Need You Now")
	if album.releaseID.String != "official" {
		t.Fatalf("release = %v, want the official edition: the search left the promo out", album.releaseID)
	}
}

func TestMusicBrainzStageBrowsesTheGroupOfARejectedEdition(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "Need You Now", "Lady A", 12, ffprobe.FormatTags{TrackTotal: "12"})
	promo := needYouNow("promo", "Promotion", 3)
	f.mb.search = map[[2]string][]musicbrainz.Release{
		{"Need You Now", "Lady A"}: {promo},
		{"Need You Now", ""}:       {promo},
	}
	f.mb.groups = map[string][]musicbrainz.Release{"album-group": {promo, needYouNow("official", "Official", 12)}}

	f.scan(t)

	calls := f.mb.requests()
	want := []string{`search "Need You Now" "Lady A"`, `search "Need You Now" ""`, "group album-group"}
	if fmt.Sprint(calls) != fmt.Sprint(want) {
		t.Fatalf("requests = %v, want %v", calls, want)
	}
	album := f.mbAlbum(t, "Need You Now")
	if album.releaseID.String != "official" || album.reason.String != musicBrainzReasonSearch {
		t.Fatalf("release = %v reason %v, want the group's official edition", album.releaseID, album.reason)
	}
}

// The group read is the one of the best release left out of either search.
func TestMusicBrainzStageBrowsesTheGroupOfTheBestRejectedEdition(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "Need You Now", "Lady A", 12, ffprobe.FormatTags{TrackTotal: "12"})
	sampler := needYouNow("sampler", "Promotion", 3)
	sampler.GroupID = "sampler-group"
	promo := needYouNow("promo", "Promotion", 8)
	f.mb.search = map[[2]string][]musicbrainz.Release{
		{"Need You Now", "Lady A"}: {sampler},
		{"Need You Now", ""}:       {sampler, promo},
	}
	f.mb.groups = map[string][]musicbrainz.Release{
		"sampler-group": {sampler},
		"album-group":   {promo, needYouNow("official", "Official", 12)},
	}

	f.scan(t)

	calls := f.mb.requests()
	want := []string{`search "Need You Now" "Lady A"`, `search "Need You Now" ""`, "group album-group"}
	if fmt.Sprint(calls) != fmt.Sprint(want) {
		t.Fatalf("requests = %v, want %v", calls, want)
	}
	album := f.mbAlbum(t, "Need You Now")
	if album.releaseID.String != "official" {
		t.Fatalf("release = %v, want the official edition of the closer promo's group", album.releaseID)
	}
}

// A disc whose files carry no total still counts them, beside the total
// another disc's tags give.
func TestMusicBrainzLookupCountsEachDiscByItsFilesOrItsTagTotal(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "Greatest Hits", "Bon Jovi", 2, ffprobe.FormatTags{Disc: "1", TrackTotal: "13"})
	f.tracks(t, "Greatest Hits", "Bon Jovi", 5, ffprobe.FormatTags{Disc: "2"})

	f.scan(t)

	row, err := f.s.Queries.GetMusicAlbumMusicBrainzLookup(context.Background(), f.mbAlbum(t, "Greatest Hits").id)
	if err != nil {
		t.Fatal(err)
	}
	album := musicBrainzLocalAlbum(row)
	if album.Tracks != 18 || !album.TracksAtLeast {
		t.Fatalf("tracks = %d, at least %v, want disc 1's 13 and at least disc 2's 5 files", album.Tracks, album.TracksAtLeast)
	}
}

func TestMusicBrainzStageLeavesAStudioNamesakeOfALiveAlbumUnmatched(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "Paula Fernandes (Ao Vivo)", "Paula Fernandes", 17, ffprobe.FormatTags{})
	debut := musicbrainz.Release{ID: "debut", Title: "Paula Fernandes", Status: "Official", Date: "1993", GroupID: "debut-group", PrimaryType: "Album",
		Credits: []musicbrainz.Credit{{Name: "Paula Fernandes"}}, TrackCount: 10, Score: 100}
	f.mb.search = map[[2]string][]musicbrainz.Release{
		{"Paula Fernandes", "Paula Fernandes"}: {debut},
		{"Paula Fernandes", ""}:                {debut},
	}
	f.mb.groups = map[string][]musicbrainz.Release{"debut-group": {debut}}

	f.scan(t)

	calls := f.mb.requests()
	want := []string{`search "Paula Fernandes" "Paula Fernandes"`, `search "Paula Fernandes" ""`, `search "Paula Fernandes (Ao Vivo)" ""`, "group debut-group"}
	if fmt.Sprint(calls) != fmt.Sprint(want) {
		t.Fatalf("requests = %v, want %v", calls, want)
	}
	album := f.mbAlbum(t, "Paula Fernandes (Ao Vivo)")
	if album.status.String != musicStatusUnmatched || album.reason.String != musicBrainzReasonNoMatch || album.releaseID.Valid {
		t.Fatalf("album = %+v, want no match", album)
	}
}

func TestLikelyReleasesLeavesOutAnotherKindOfRelease(t *testing.T) {
	cases := []struct {
		name    string
		title   string
		tracks  int
		atLeast bool
		release musicbrainz.Release
		likely  bool
	}{
		{"an album's title single", "Have a Nice Day", 13, false, musicbrainz.Release{PrimaryType: "Single", Status: "Official", TrackCount: 2}, false},
		{"an EP far shorter than the album", "Need You Now", 12, false, musicbrainz.Release{PrimaryType: "EP", Status: "Official", TrackCount: 4}, false},
		{"an EP one track short", "Mount Pleasant", 7, false, musicbrainz.Release{PrimaryType: "EP", Status: "Official", TrackCount: 6}, true},
		{"a single for a store single", "Zombie - Single", 1, false, musicbrainz.Release{PrimaryType: "Single", Status: "Official", TrackCount: 4}, true},
		{"an EP for a store EP", "Sessions - EP", 5, false, musicbrainz.Release{PrimaryType: "EP", Status: "Official", TrackCount: 9}, true},
		{"a promotional sampler", "Need You Now", 12, false, musicbrainz.Release{PrimaryType: "Album", Status: "Promotion", TrackCount: 3}, false},
		{"a promotional single that is the single", "Hell Right - Single", 1, false, musicbrainz.Release{PrimaryType: "Single", Status: "Promotion", TrackCount: 1}, true},
		{"a promotional copy of the album", "Lost Highway", 12, false, musicbrainz.Release{PrimaryType: "Album", Status: "Promotion", TrackCount: 12}, true},
		{"a bootleg with extras", "Have a Nice Day", 13, false, musicbrainz.Release{PrimaryType: "Album", Status: "Bootleg", TrackCount: 18}, false},
		{"a studio namesake of a live album", "Paula Fernandes (Ao Vivo)", 17, false, musicbrainz.Release{PrimaryType: "Album", Status: "Official", TrackCount: 10}, false},
		{"a live album MusicBrainz types no live", "MTV Unplugged (Live)", 12, false, musicbrainz.Release{PrimaryType: "Album", Status: "Official", TrackCount: 12}, true},
		{"another edition of the live album", "MTV Unplugged (Live)", 12, false, musicbrainz.Release{PrimaryType: "Album", SecondaryTypes: []string{"Live"}, Status: "Official", TrackCount: 22}, true},
		{"a live album by its title", "MTV Unplugged (Live)", 12, false, musicbrainz.Release{Title: "MTV Unplugged (live)", PrimaryType: "Album", Status: "Official", TrackCount: 22}, true},
		{"another edition of a studio album", "21", 11, false, musicbrainz.Release{PrimaryType: "Album", Status: "Official", TrackCount: 15}, true},
		{"a single of unknown length", "Have a Nice Day", 13, false, musicbrainz.Release{PrimaryType: "Single", Status: "Official"}, true},
		{"one file of a longer EP", "Mount Pleasant", 1, true, musicbrainz.Release{PrimaryType: "EP", Status: "Official", TrackCount: 5}, true},
		{"a few files of a longer promotional copy", "Lost Highway", 3, true, musicbrainz.Release{PrimaryType: "Album", Status: "Promotion", TrackCount: 12}, true},
		{"a single shorter than the files", "Have a Nice Day", 13, true, musicbrainz.Release{PrimaryType: "Single", Status: "Official", TrackCount: 2}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			album := musicmatch.Album{Title: tc.title, Tracks: tc.tracks, TracksAtLeast: tc.atLeast}
			kept := likelyReleases(album, []musicbrainz.Release{tc.release})
			likely := len(kept) == 1
			if likely != tc.likely {
				t.Fatalf("likely = %v, want %v", likely, tc.likely)
			}
		})
	}
}

func TestMusicBrainzStageRecordsAMissAndSearchesByTitleAlone(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "Lost Tapes", "Nobody Known", 1, ffprobe.FormatTags{})

	f.scan(t)

	calls := f.mb.requests()
	want := []string{`search "Lost Tapes" "Nobody Known"`, `words "Lost Tapes" "Nobody Known"`, `search "Lost Tapes" ""`}
	if fmt.Sprint(calls) != fmt.Sprint(want) {
		t.Fatalf("requests = %v, want %v", calls, want)
	}
	album := f.mbAlbum(t, "Lost Tapes")
	if album.status.String != musicStatusUnmatched || album.reason.String != musicBrainzReasonNoMatch || album.releaseID.Valid || album.albumType.Valid {
		t.Fatalf("album = %+v", album)
	}
	if status := f.s.Status().Lookups; status.Unmatched != 1 {
		t.Fatalf("lookups = %+v", status)
	}
}

// The searches that follow a miss, each one a miss the 2026-12-05 library run
// had: an artist the service knows by another form of the name, a title a
// store wrote the artist's name into, and a soundtrack whose note the service
// writes as a subtitle.
func TestMusicBrainzStageSearchesPastTheFirstMiss(t *testing.T) {
	release := func(title, artist string, tracks int) musicbrainz.Release {
		return musicbrainz.Release{ID: "found", Title: title, Status: "Official", Date: "2004", GroupID: "found-group", PrimaryType: "Album",
			Credits: []musicbrainz.Credit{{Name: artist}}, TrackCount: tracks, Score: 100}
	}
	namesake := release("Beauty and the Beast", "The Dark Orchestra", 11)
	namesake.ID = "namesake"
	cases := []struct {
		name          string
		album, artist string
		search, words map[[2]string][]musicbrainz.Release
		want          []string
	}{
		{
			name: "by the artist's words when the name finds nothing", album: "En Vivo", artist: "Los Enanitos Verdes",
			words: map[[2]string][]musicbrainz.Release{{"En Vivo", "Los Enanitos Verdes"}: {release("En vivo", "Los Bunkers", 2), release("En vivo", "Enanitos Verdes", 2)}},
			want:  []string{`search "En Vivo" "Los Enanitos Verdes"`, `words "En Vivo" "Los Enanitos Verdes"`},
		},
		{
			name: "without the artist's name in the title", album: "MTV Unplugged: Katy Perry (Live)", artist: "Katy Perry",
			search: map[[2]string][]musicbrainz.Release{{"MTV Unplugged", "Katy Perry"}: {release("MTV Unplugged", "Katy Perry", 2)}},
			want: []string{
				`search "MTV Unplugged: Katy Perry" "Katy Perry"`, `words "MTV Unplugged: Katy Perry" "Katy Perry"`,
				`search "MTV Unplugged: Katy Perry" ""`, `search "MTV Unplugged" "Katy Perry"`,
			},
		},
		{
			name: "by the whole title when namesakes crowd the core's results", album: "Beauty and the Beast (Original Motion Picture Soundtrack)", artist: "Various Artists",
			search: map[[2]string][]musicbrainz.Release{
				{"Beauty and the Beast", ""}:                                      {namesake},
				{"Beauty and the Beast (Original Motion Picture Soundtrack)", ""}: {release("Beauty and the Beast: Original Motion Picture Soundtrack", "Various Artists", 2)},
			},
			want: []string{`search "Beauty and the Beast" ""`, `search "Beauty and the Beast (Original Motion Picture Soundtrack)" ""`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newMBFixture(t)
			f.tracks(t, tc.album, tc.artist, 2, ffprobe.FormatTags{})
			f.mb.search, f.mb.words = tc.search, tc.words

			f.scan(t)

			calls := f.mb.requests()
			if fmt.Sprint(calls) != fmt.Sprint(tc.want) {
				t.Fatalf("requests = %v, want %v", calls, tc.want)
			}
			album := f.mbAlbum(t, tc.album)
			if album.status.String != musicStatusMatched || album.releaseID.String != "found" || album.groupID.String != "found-group" {
				t.Fatalf("album = %+v, want the release found", album)
			}
		})
	}
}

// Releases under the artist's name show the service knows it, so a miss
// among them is not searched again by the name's words.
func TestMusicBrainzStageSkipsTheArtistsWordsWhenTheNameFoundReleases(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "Lost Tapes", "Nobody Known", 1, ffprobe.FormatTags{})
	other := musicbrainz.Release{ID: "other", Title: "Lost Tapes II", GroupID: "other-group", Credits: []musicbrainz.Credit{{Name: "Nobody Known"}}, TrackCount: 1}
	f.mb.search = map[[2]string][]musicbrainz.Release{{"Lost Tapes", "Nobody Known"}: {other}}

	f.scan(t)

	calls := f.mb.requests()
	want := []string{`search "Lost Tapes" "Nobody Known"`, `search "Lost Tapes" ""`}
	if fmt.Sprint(calls) != fmt.Sprint(want) {
		t.Fatalf("requests = %v, want %v", calls, want)
	}
}

func TestMusicBrainzStageOffOrWithoutAClientSendsNothing(t *testing.T) {
	f := newMBFixture(t)
	f.settings.Enabled = false
	f.tracks(t, "21", "Adele", 1, ffprobe.FormatTags{})

	f.scan(t)

	if calls := f.mb.requests(); len(calls) != 0 {
		t.Fatalf("requests = %v", calls)
	}
	if status := f.s.Status().Lookups; status.Stage == nil || *status.Stage != StageLocalArt {
		t.Fatalf("lookups = %+v, want the local-art line kept", status)
	}
	f.settings.Enabled = true
	f.s.MusicBrainz = nil
	f.s.RequestLookups()
	f.wait(t)
	if calls := f.mb.requests(); len(calls) != 0 {
		t.Fatalf("requests without a client = %v", calls)
	}
}

// retryQueued is the albums waiting for the retry pass, by title.
func (f *mbFixture) retryQueued(t *testing.T, titles ...string) {
	t.Helper()
	f.s.retryMu.Lock()
	defer f.s.retryMu.Unlock()
	want := map[int64]bool{}
	for _, title := range titles {
		want[f.mbAlbum(t, title).id] = true
	}
	if !maps.Equal(f.s.retryAlbums, want) || (len(want) > 0) != (f.s.retryTimer != nil) {
		t.Fatalf("retry albums = %v timer %v, want %v", f.s.retryAlbums, f.s.retryTimer != nil, want)
	}
}

// An album the service keeps refusing is skipped with nothing recorded, the
// pass goes on to the next, and the skipped ones get a pass of their own.
func TestMusicBrainzStageSkipsWhatTheServiceKeepsRefusing(t *testing.T) {
	f := newMBFixture(t)
	f.s.lookupRetryDelay = time.Hour
	f.tracks(t, "21", "Adele", 1, ffprobe.FormatTags{})
	f.tracks(t, "25", "Adele", 1, ffprobe.FormatTags{})
	f.mb.err = providerhttp.ErrUnavailable

	f.scan(t)

	if calls := f.mb.requests(); len(calls) != 2 {
		t.Fatalf("requests = %v, want one refused search per album", calls)
	}
	for _, title := range []string{"21", "25"} {
		if album := f.mbAlbum(t, title); album.status.Valid {
			t.Fatalf("%s recorded %v: a refusal is not the album's fault", title, album.status)
		}
	}
	if status := f.s.Status().Lookups; status.Processed != 2 || status.Failed != 2 {
		t.Fatalf("lookups = %+v, want both counted as failed", status)
	}
	f.retryQueued(t, "21", "25")

	// The retry pass looks them up.
	f.mb.err = nil
	f.mb.reset()
	f.s.retryLookups()
	f.wait(t)
	if calls := f.mb.requests(); len(calls) != 4 {
		t.Fatalf("requests = %v, want both albums searched", calls)
	}
	f.retryQueued(t)
}

// A refusal does not count toward an outage: the service answered.
func TestMusicBrainzRefusalsDoNotStopTheStage(t *testing.T) {
	f := newMBFixture(t)
	f.s.lookupRetryDelay = time.Hour
	titles := []string{"A1", "A2", "A3", "A4", "A5"}
	for _, title := range titles {
		f.tracks(t, title, "Band", 1, ffprobe.FormatTags{})
	}
	f.mb.err = providerhttp.ErrUnavailable

	f.scan(t)

	if calls := f.mb.requests(); len(calls) != len(titles) {
		t.Fatalf("requests = %v, want every album tried", calls)
	}
	f.retryQueued(t, titles...)
}

// An outage stops the stage; the albums it did not reach are retried later.
func TestMusicBrainzOutageRetriesTheAlbumsLeft(t *testing.T) {
	f := newMBFixture(t)
	f.s.lookupRetryDelay = time.Hour
	for _, title := range []string{"A1", "A2", "A3", "A4"} {
		f.tracks(t, title, "Band", 1, ffprobe.FormatTags{})
	}
	f.mb.err = errors.New("connection reset")

	f.scan(t)

	// A1 and A2 failed with outcomes of their own; A3 stopped the stage.
	f.retryQueued(t, "A3", "A4")
}

// The retry waits its delay, then asks the worker for a pass over the albums
// left, gathered from every stage that left some meanwhile.
func TestMusicBrainzRetryAsksForAPassAfterItsDelay(t *testing.T) {
	s := setupMusicScanner(t)
	s.lookupRetryDelay = 30 * time.Millisecond
	passes := make(chan lookupRequest, 1)
	s.lookups.run = func(_ context.Context, request lookupRequest) lookupRequest {
		passes <- request
		return lookupRequest{}
	}

	started := time.Now()
	s.retryLookupsLater([]int64{3, 1})
	s.retryLookupsLater([]int64{2})
	select {
	case request := <-passes:
		if elapsed := time.Since(started); elapsed < 30*time.Millisecond {
			t.Fatalf("the pass came after %v, before the delay", elapsed)
		}
		if request.full || !maps.Equal(request.albums, map[int64]bool{1: true, 2: true, 3: true}) {
			t.Fatalf("request = %+v, want albums 1, 2 and 3", request)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no pass after the retry delay")
	}
	scannertest.WaitForGroup(t, s.launcher.Wait, 5*time.Second, "retry pass")
	s.retryMu.Lock()
	defer s.retryMu.Unlock()
	if s.retryAlbums != nil || s.retryTimer != nil {
		t.Fatal("the retry stayed armed after its pass")
	}
}

func TestMusicBrainzStageCountsFailuresAndStopsAfterARun(t *testing.T) {
	f := newMBFixture(t)
	for _, title := range []string{"A1", "A2", "A3", "A4"} {
		f.tracks(t, title, "Band", 1, ffprobe.FormatTags{})
	}
	f.mb.err = errors.New("connection reset")

	f.scan(t)

	failed := 0
	for _, title := range []string{"A1", "A2", "A3", "A4"} {
		album := f.mbAlbum(t, title)
		if album.status.String == musicStatusFailed {
			failed++
			if album.attempts != 1 {
				t.Fatalf("%s attempts = %d", title, album.attempts)
			}
		}
	}
	// The third failure in a row stops the stage before its outcome.
	if failed != 2 {
		t.Fatalf("failed outcomes = %d, want 2", failed)
	}
	if status := f.s.Status().Lookups; status.Failed != 2 || status.Total != 4 {
		t.Fatalf("lookups = %+v", status)
	}
}

func TestMusicBrainzStageStopsForASettingsChange(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "A1", "Band", 1, ffprobe.FormatTags{})
	f.tracks(t, "A2", "Band", 1, ffprobe.FormatTags{})
	searched := 0
	f.s.MusicBrainz = func(string) MusicBrainzService {
		return searchHook{fakeMusicBrainz: f.mb, after: func() {
			searched++
			f.mu.Lock()
			f.settings.MusicBrainzURL = "http://mirror.lan:5000"
			f.mu.Unlock()
		}}
	}

	f.scan(t)

	if searched != 2 {
		t.Fatalf("searches = %d, want the first album's two, then a stop", searched)
	}
	if album := f.mbAlbum(t, "A2"); album.status.Valid {
		t.Fatalf("A2 was looked up on the old service: %v", album.status)
	}
}

// A settings change ends the stage with nothing left for the retry pass, not
// even an album refused before it: the save asked for a pass of its own.
func TestMusicBrainzSettingsChangeLeavesNothingToRetry(t *testing.T) {
	f := newMBFixture(t)
	f.s.lookupRetryDelay = time.Hour
	f.tracks(t, "A1", "Band", 1, ffprobe.FormatTags{})
	f.tracks(t, "A2", "Band", 1, ffprobe.FormatTags{})
	f.mb.err = providerhttp.ErrUnavailable
	searched := 0
	f.s.MusicBrainz = func(string) MusicBrainzService {
		return searchHook{fakeMusicBrainz: f.mb, after: func() {
			searched++
			if searched == 2 {
				f.mu.Lock()
				f.settings.MusicBrainzURL = "http://mirror.lan:5000"
				f.mu.Unlock()
			}
		}}
	}

	f.scan(t)

	if searched != 2 {
		t.Fatalf("searches = %d, want A1's refused one and A2's", searched)
	}
	f.retryQueued(t)
}

// searchHook runs after once each release search has answered.
type searchHook struct {
	*fakeMusicBrainz
	after func()
}

func (h searchHook) SearchReleases(ctx context.Context, title, artist string) ([]musicbrainz.Release, error) {
	defer h.after()
	return h.fakeMusicBrainz.SearchReleases(ctx, title, artist)
}

func TestMusicBrainzAlbumType(t *testing.T) {
	for _, tc := range []struct {
		primary   string
		secondary []string
		want      string
	}{
		{"Album", nil, "album"},
		{"Single", nil, "single"},
		{"EP", nil, "single"},
		{"Album", []string{"Compilation"}, "compilation"},
		{"Broadcast", nil, ""},
		{"", nil, ""},
	} {
		got := musicBrainzAlbumType(musicbrainz.Release{PrimaryType: tc.primary, SecondaryTypes: tc.secondary})
		if got != tc.want {
			t.Errorf("%s %v = %q, want %q", tc.primary, tc.secondary, got, tc.want)
		}
	}
}

// Apple's or Spotify's type wins over the MusicBrainz one, and the tracks'
// compilation flag over both.
func TestMusicBrainzTypeIsTheLastFallback(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "21", "Adele", 1, ffprobe.FormatTags{})
	f.mb.search = map[[2]string][]musicbrainz.Release{{"21", "Adele"}: {{ID: "x", Title: "21", Credits: []musicbrainz.Credit{{Name: "Adele"}}, PrimaryType: "Single", TrackCount: 1}}}
	f.scan(t)
	album := f.mbAlbum(t, "21")
	if album.albumType.String != "single" || album.fallbackType.String != "single" {
		t.Fatalf("type = %v", album.albumType)
	}

	ctx := context.Background()
	err := saveAppleAlbum(ctx, f.s.Queries, album.id, "album", 0)
	if err != nil {
		t.Fatal(err)
	}
	if album := f.mbAlbum(t, "21"); album.albumType.String != "album" {
		t.Fatalf("type = %v, want the provider's", album.albumType)
	}
}

// A dropped Spotify match takes the album's track count back to the one its
// MusicBrainz release gave, and a merge carries the MusicBrainz values over
// to an owner that has none, all from one release.
func TestMusicBrainzFallbacksSurviveADroppedMatchAndAMerge(t *testing.T) {
	s := setupMusicScanner(t)
	ctx := context.Background()
	db := s.tx.DB
	_, err := db.Exec(`INSERT INTO albums (id, title, sort_title, spotify_id, total_tracks) VALUES (1, 'A', 'A', 'sp', 20), (2, 'B', 'B', NULL, NULL), (3, 'C', 'C', NULL, NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	for _, params := range []database.SaveMusicAlbumMusicBrainzParams{
		{AlbumID: 1, ReleaseID: sql.NullString{String: "r1", Valid: true}, TotalTracks: sql.NullInt64{Int64: 12, Valid: true}},
		{AlbumID: 2, ReleaseID: sql.NullString{String: "r2", Valid: true}, ReleaseGroupID: sql.NullString{String: "g2", Valid: true}, ReleaseDate: sql.NullString{String: "1999-01-02", Valid: true}},
		{AlbumID: 9},
	} {
		err = s.Queries.SaveMusicAlbumMusicBrainz(ctx, params)
		if err != nil {
			t.Fatal(err)
		}
	}
	var rows int
	err = db.QueryRow(`SELECT COUNT(*) FROM music_album_metadata WHERE album_id = 9`).Scan(&rows)
	if err != nil || rows != 0 {
		t.Fatalf("a missing album got a row: %d %v", rows, err)
	}

	err = s.Queries.ClearMusicAlbumSpotify(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Queries.ReconcileMusicAlbumProviderTotal(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	var total sql.NullInt64
	err = db.QueryRow(`SELECT total_tracks FROM albums WHERE id = 1`).Scan(&total)
	if err != nil || total.Int64 != 12 {
		t.Fatalf("total after the drop = %v %v, want the release's 12", total, err)
	}

	// 3 has a row of its own, for its local cover only.
	_, err = db.Exec(`INSERT INTO music_album_metadata (album_id, local_cover_fingerprint) VALUES (3, 'f')`)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Queries.MoveMusicAlbumFallback(ctx, database.MoveMusicAlbumFallbackParams{Owner: 3, Redundant: 2})
	if err != nil {
		t.Fatal(err)
	}
	err = reconcileAlbum(ctx, s.Queries, 3)
	if err != nil {
		t.Fatal(err)
	}
	var release, group, date sql.NullString
	err = db.QueryRow(`SELECT musicbrainz_release_id, musicbrainz_release_group_id, release_date FROM albums WHERE id = 3`).Scan(&release, &group, &date)
	if err != nil || release.String != "r2" || group.String != "g2" || date.String != "1999-01-02" {
		t.Fatalf("owner = %v %v %v %v, want the redundant album's release", release, group, date, err)
	}
	// An owner with a release of its own keeps all of its values.
	err = s.Queries.MoveMusicAlbumFallback(ctx, database.MoveMusicAlbumFallbackParams{Owner: 1, Redundant: 2})
	if err != nil {
		t.Fatal(err)
	}
	err = db.QueryRow(`SELECT musicbrainz_release_id, musicbrainz_release_group_id FROM music_album_metadata WHERE album_id = 1`).Scan(&release, &group)
	if err != nil || release.String != "r1" || group.Valid {
		t.Fatalf("owner = %v %v %v, want its own release and no group", release, group, err)
	}
}

// A full pass a scan stopped after the art of some albums resumes above them,
// yet its MusicBrainz stage still looks them up.
func TestMusicBrainzStageOfAResumedFullPassReadsEveryAlbum(t *testing.T) {
	f := newMBFixture(t)
	f.settings.Enabled = false
	f.tracks(t, "A1", "Band", 1, ffprobe.FormatTags{})
	f.tracks(t, "A2", "Band", 1, ffprobe.FormatTags{})
	f.scan(t)
	f.settings.Enabled = true
	last := f.mbAlbum(t, "A2").id

	rest := f.s.runLookups(context.Background(), lookupRequest{full: true, after: last, dir: f.s.resolveStaticDir().resolved})

	if !rest.empty() {
		t.Fatalf("rest = %+v", rest)
	}
	if calls := f.mb.requests(); len(calls) != 4 {
		t.Fatalf("requests = %v, want both albums searched", calls)
	}
	for _, title := range []string{"A1", "A2"} {
		if album := f.mbAlbum(t, title); album.status.String != musicStatusUnmatched {
			t.Fatalf("%s = %v", title, album.status)
		}
	}
}

// The count follows the album's MusicBrainz release while no other provider
// matched it, and theirs stays.
func TestMusicBrainzTrackCountFollowsTheRelease(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "21", "Adele", 1, ffprobe.FormatTags{MusicBrainzReleaseID: "a0b1c2d3-0000-4000-8000-000000000001"})
	f.mb.releases = map[string]musicbrainz.Release{
		"a0b1c2d3-0000-4000-8000-000000000001": adeleRelease("a0b1c2d3-0000-4000-8000-000000000001", 11, "2011"),
		"a0b1c2d3-0000-4000-8000-000000000002": adeleRelease("a0b1c2d3-0000-4000-8000-000000000002", 15, "2011"),
	}
	f.scan(t)
	album := f.mbAlbum(t, "21")
	if album.totalTracks.Int64 != 11 {
		t.Fatalf("total = %v", album.totalTracks)
	}

	// Retagged with another release, the album takes that one's count.
	_, err := f.s.tx.DB.Exec(`UPDATE music_track_metadata SET mb_release_id = 'a0b1c2d3-0000-4000-8000-000000000002'`)
	if err != nil {
		t.Fatal(err)
	}
	f.s.RequestLookups()
	f.wait(t)
	if album := f.mbAlbum(t, "21"); album.totalTracks.Int64 != 15 {
		t.Fatalf("total after the retag = %v, want 15", album.totalTracks)
	}

	// An Apple match's count wins.
	_, err = f.s.tx.DB.Exec(`UPDATE albums SET apple_id = 5; UPDATE music_track_metadata SET mb_release_id = 'a0b1c2d3-0000-4000-8000-000000000001'`)
	if err != nil {
		t.Fatal(err)
	}
	err = saveAppleAlbum(context.Background(), f.s.Queries, f.mbAlbum(t, "21").id, "album", 12)
	if err != nil {
		t.Fatal(err)
	}
	f.s.RequestLookups()
	f.wait(t)
	if album := f.mbAlbum(t, "21"); album.totalTracks.Int64 != 12 || album.fallbackRelease.String != "a0b1c2d3-0000-4000-8000-000000000001" {
		t.Fatalf("total = %v release %v, want Apple's 12 and the new release", album.totalTracks, album.fallbackRelease)
	}
}

// Retagged with another release group, the album is scored by its own tracks,
// not by the count the earlier match stored.
func TestMusicBrainzNewGroupIgnoresTheEarlierMatchsCount(t *testing.T) {
	f := newMBFixture(t)
	const g1, g2 = "a0b1c2d3-0000-4000-8000-0000000000a1", "a0b1c2d3-0000-4000-8000-0000000000a2"
	f.tracks(t, "21", "Adele", 2, ffprobe.FormatTags{MusicBrainzReleaseGroupID: g1})
	f.mb.groups = map[string][]musicbrainz.Release{
		g1: {{ID: "eleven", Title: "21", GroupID: g1, TrackCount: 11}},
		g2: {{ID: "g2-eleven", Title: "21", GroupID: g2, TrackCount: 11}, {ID: "g2-two", Title: "21", GroupID: g2, TrackCount: 2}},
	}
	f.scan(t)
	if album := f.mbAlbum(t, "21"); album.totalTracks.Int64 != 11 {
		t.Fatalf("total = %v", album.totalTracks)
	}

	_, err := f.s.tx.DB.Exec(`UPDATE music_track_metadata SET mb_release_group_id = ?`, g2)
	if err != nil {
		t.Fatal(err)
	}
	f.s.RequestLookups()
	f.wait(t)
	if album := f.mbAlbum(t, "21"); album.fallbackRelease.String != "g2-two" {
		t.Fatalf("release = %v, want the group's 2-track edition", album.fallbackRelease)
	}
}

// An Apple count equal to the earlier match's is still Apple's, and scores;
// an Apple match that gives no count leaves the files to count, never the
// earlier MusicBrainz match's.
func TestMusicBrainzKeepsAProvidersCountEqualToTheEarlierMatchs(t *testing.T) {
	for _, tc := range []struct {
		name       string
		appleCount int
		want       string
	}{
		{"Apple gives 11", 11, "g2-eleven"},
		{"Apple gives none", 0, "g2-two"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMBFixture(t)
			const g1, g2 = "a0b1c2d3-0000-4000-8000-0000000000b1", "a0b1c2d3-0000-4000-8000-0000000000b2"
			f.tracks(t, "21", "Adele", 2, ffprobe.FormatTags{MusicBrainzReleaseGroupID: g1})
			f.mb.groups = map[string][]musicbrainz.Release{
				g1: {{ID: "eleven", Title: "21", GroupID: g1, TrackCount: 11}},
				g2: {{ID: "g2-eleven", Title: "21", GroupID: g2, TrackCount: 11}, {ID: "g2-two", Title: "21", GroupID: g2, TrackCount: 2}},
			}
			f.scan(t)

			_, err := f.s.tx.DB.Exec(`UPDATE albums SET apple_id = 5; UPDATE music_track_metadata SET mb_release_group_id = ?`, g2)
			if err != nil {
				t.Fatal(err)
			}
			err = saveAppleAlbum(context.Background(), f.s.Queries, f.mbAlbum(t, "21").id, "album", tc.appleCount)
			if err != nil {
				t.Fatal(err)
			}
			f.s.RequestLookups()
			f.wait(t)
			if album := f.mbAlbum(t, "21"); album.fallbackRelease.String != tc.want {
				t.Fatalf("release = %v, want %s", album.fallbackRelease, tc.want)
			}
		})
	}
}
