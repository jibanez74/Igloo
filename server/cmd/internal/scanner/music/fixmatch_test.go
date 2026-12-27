package music

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/musicbrainz"
	"igloo/cmd/internal/must"
	"igloo/cmd/internal/providerhttp"
	"igloo/cmd/internal/scanner/scannertest"
	spotifyapi "igloo/cmd/internal/spotify"
	"igloo/cmd/internal/theaudiodb"
)

func lockOf(t *testing.T, s *Scanner, table string, id int64) sql.NullString {
	t.Helper()
	var lock sql.NullString
	err := s.tx.DB.QueryRow(`SELECT match_locked FROM `+table+` WHERE id = ?`, id).Scan(&lock)
	must.NoErr(t, err)
	return lock
}

// fixedRelease is the edition of Pablo Honey a Fix match picks: its group
// holds a longer edition too.
func fixedRelease(id string, tracks int) musicbrainz.Release {
	return musicbrainz.Release{
		ID: id, Title: "Pablo Honey", Status: "Official", Date: "1993-02-22", GroupID: "group-pablo", PrimaryType: "EP",
		Credits: []musicbrainz.Credit{{Name: "Adele", ArtistID: "adele-id"}}, TrackCount: tracks,
	}
}

// A fixed MusicBrainz match takes the group's release closest to the album's
// tracks, and its values win over the tags' and the search's; the worker
// never searches for the album again, and the next scan keeps the match.
func TestFixAlbumMatchLocksAMusicBrainzMatch(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "21", "Adele", 3, ffprobe.FormatTags{Date: "2011-01-24"})
	f.mb.search = map[[2]string][]musicbrainz.Release{{"21", "Adele"}: {adeleRelease("three", 3, "2011-01-19")}}
	f.scan(t)
	album := f.mbAlbum(t, "21")
	if album.releaseID.String != "three" {
		t.Fatalf("release = %v, want the searched one", album.releaseID)
	}

	f.mb.groups = map[string][]musicbrainz.Release{"group-pablo": {fixedRelease("long", 12), fixedRelease("short", 3)}}
	f.mb.reset()
	err := f.s.FixAlbumMatch(context.Background(), album.id, musicProviderMusicBrainz, "group-pablo")
	must.NoErr(t, err)
	f.wait(t)

	album = f.mbAlbum(t, "21")
	if album.releaseID.String != "short" || album.groupID.String != "group-pablo" {
		t.Fatalf("release = %v group %v, want the 3-track edition of the fixed group", album.releaseID, album.groupID)
	}
	if album.releaseDate.String != "1993-02-22" || album.year.Int64 != 1993 || album.albumType.String != "single" || album.totalTracks.Int64 != 3 {
		t.Fatalf("date %v year %v type %v tracks %v, want the fixed release's over the tags'", album.releaseDate, album.year, album.albumType, album.totalTracks)
	}
	if album.status.String != musicStatusMatched || album.reason.String != musicReasonManual || album.candidate.String != "short" {
		t.Fatalf("outcome = %v %v %v", album.status, album.reason, album.candidate)
	}
	if lock := lockOf(t, f.s, "albums", album.id); lock.String != musicProviderMusicBrainz {
		t.Fatalf("lock = %v", lock)
	}
	if calls := f.mb.requests(); !slices.Equal(calls, []string{"group group-pablo"}) {
		t.Fatalf("requests = %v, want the group alone", calls)
	}

	f.mb.reset()
	f.scan(t)
	if calls := f.mb.requests(); len(calls) != 0 {
		t.Fatalf("a scan sent %v for a fixed album", calls)
	}
	if album = f.mbAlbum(t, "21"); album.releaseID.String != "short" {
		t.Fatalf("release = %v after a scan", album.releaseID)
	}
}

// Fix match scores the group's releases against the track count Apple gives,
// as the worker does, not against the files alone: an album missing tracks
// still takes the edition Apple lists.
func TestFixAlbumMatchScoresWithTheProviderTrackCount(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "21", "Adele", 3, ffprobe.FormatTags{Date: "2011-01-24"})
	f.scan(t)
	album := f.mbAlbum(t, "21")
	_, err := f.s.tx.DB.Exec(`INSERT INTO music_album_metadata (album_id, apple_total_tracks) VALUES (?, 12)
ON CONFLICT(album_id) DO UPDATE SET apple_total_tracks = 12`, album.id)
	must.NoErr(t, err)

	f.mb.groups = map[string][]musicbrainz.Release{"group-pablo": {fixedRelease("short", 3), fixedRelease("long", 12)}}
	err = f.s.FixAlbumMatch(context.Background(), album.id, musicProviderMusicBrainz, "group-pablo")
	must.NoErr(t, err)
	f.wait(t)
	if album = f.mbAlbum(t, "21"); album.releaseID.String != "long" {
		t.Fatalf("release = %v, want the 12-track edition Apple's count names", album.releaseID)
	}
}

// Spotify's count does not pick the fixed release: the fix drops the Spotify
// match, which may be the wrong edition the admin is correcting.
func TestFixAlbumMatchIgnoresTheSpotifyCountItDrops(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "21", "Adele", 3, ffprobe.FormatTags{Date: "2011-01-24"})
	f.scan(t)
	album := f.mbAlbum(t, "21")
	_, err := f.s.tx.DB.Exec(`INSERT INTO music_album_metadata (album_id, spotify_total_tracks) VALUES (?, 12)
ON CONFLICT(album_id) DO UPDATE SET spotify_total_tracks = 12`, album.id)
	must.NoErr(t, err)

	f.mb.groups = map[string][]musicbrainz.Release{"group-pablo": {fixedRelease("long", 12), fixedRelease("short", 3)}}
	err = f.s.FixAlbumMatch(context.Background(), album.id, musicProviderMusicBrainz, "group-pablo")
	must.NoErr(t, err)
	f.wait(t)
	if album = f.mbAlbum(t, "21"); album.releaseID.String != "short" {
		t.Fatalf("release = %v, want the 3-track edition the files are", album.releaseID)
	}
}

// deadlineMusicBrainz records the deadline each group request was sent with.
type deadlineMusicBrainz struct {
	*fakeMusicBrainz
	deadlines []time.Time
}

func (d *deadlineMusicBrainz) GroupReleases(ctx context.Context, groupID string) ([]musicbrainz.Release, error) {
	deadline, _ := ctx.Deadline()
	d.deadlines = append(d.deadlines, deadline)
	return d.fakeMusicBrainz.GroupReleases(ctx, groupID)
}

// A fix's provider request has a budget of its own: through the priority
// lane, an unbounded one would hold the worker's requests back for as long as
// the service kept refusing it.
func TestFixAlbumMatchBoundsItsProviderRequest(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "21", "Adele", 3, ffprobe.FormatTags{Date: "2011-01-24"})
	f.scan(t)
	album := f.mbAlbum(t, "21")

	f.mb.groups = map[string][]musicbrainz.Release{"group-pablo": {fixedRelease("short", 3)}}
	service := &deadlineMusicBrainz{fakeMusicBrainz: f.mb}
	f.s.MusicBrainz = func(string) MusicBrainzService { return service }
	sent := time.Now()
	err := f.s.FixAlbumMatch(context.Background(), album.id, musicProviderMusicBrainz, "group-pablo")
	must.NoErr(t, err)
	f.wait(t)
	if len(service.deadlines) != 1 || service.deadlines[0].IsZero() || service.deadlines[0].After(sent.Add(fixLookupBudget+time.Second)) {
		t.Fatalf("deadlines = %v, want one within %v", service.deadlines, fixLookupBudget)
	}
}

// A refresh fetches a fixed match again by its release, and a reset drops it
// for the worker to search again.
func TestRefreshAndResetOfAFixedAlbum(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "21", "Adele", 3, ffprobe.FormatTags{Date: "2011-01-24"})
	f.mb.search = map[[2]string][]musicbrainz.Release{{"21", "Adele"}: {adeleRelease("three", 3, "2011-01-19")}}
	f.mb.groups = map[string][]musicbrainz.Release{"group-pablo": {fixedRelease("short", 3)}}
	f.scan(t)
	id := f.mbAlbum(t, "21").id
	err := f.s.FixAlbumMatch(context.Background(), id, musicProviderMusicBrainz, "group-pablo")
	must.NoErr(t, err)
	f.wait(t)

	moved := fixedRelease("short", 3)
	moved.Date = "1994-01-01"
	f.mb.releases = map[string]musicbrainz.Release{"short": moved}
	f.mb.reset()
	err = f.s.RefreshAlbum(context.Background(), id)
	must.NoErr(t, err)
	f.wait(t)
	if calls := f.mb.requests(); !slices.Equal(calls, []string{"release short"}) {
		t.Fatalf("refresh sent %v, want the fixed release alone", calls)
	}
	album := f.mbAlbum(t, "21")
	if album.releaseDate.String != "1994-01-01" || album.reason.String != musicReasonManual {
		t.Fatalf("date %v reason %v, want the refetched release", album.releaseDate, album.reason)
	}

	// MusicBrainz no longer lists the fixed release: the match stays.
	f.mb.releases = nil
	err = f.s.RefreshAlbum(context.Background(), id)
	must.NoErr(t, err)
	f.wait(t)
	album = f.mbAlbum(t, "21")
	if album.releaseID.String != "short" || album.status.String != musicStatusUnmatched {
		t.Fatalf("release %v outcome %v, want the fixed release kept", album.releaseID, album.status)
	}

	err = f.s.ResetAlbumMatch(context.Background(), id)
	must.NoErr(t, err)
	f.wait(t)
	album = f.mbAlbum(t, "21")
	if album.releaseID.String != "three" || album.releaseDate.String != "2011-01-24" || album.reason.String != musicBrainzReasonSearch {
		t.Fatalf("release %v date %v reason %v, want the search's match under the tags' date", album.releaseID, album.releaseDate, album.reason)
	}
	if lock := lockOf(t, f.s, "albums", id); lock.Valid {
		t.Fatalf("lock = %v after a reset", lock)
	}
}

// A fix that takes a Spotify id an empty album or an uncredited artist held,
// fixed there, clears that fix with the id, as the Spotify stage does.
func TestFixMatchTakesTheIDAnEmptyFixedHolderKept(t *testing.T) {
	f := newSpotifyFixture(t)
	f.song(t, "Test Artist/Test Album/01.flac", "One", "1")
	f.scan(t)
	_, err := f.s.tx.DB.Exec(`
		INSERT INTO albums (id, title, sort_title, musician, spotify_id, match_locked) VALUES (90, 'Old Album', 'Old Album', 'Old Artist', 'album', 'spotify');
		INSERT INTO musicians (id, name, sort_name, spotify_id, match_locked) VALUES (90, 'Old Artist', 'Old Artist', 'sp-artist', 'spotify');`)
	must.NoErr(t, err)
	f.spotify.add(testAlbum(spotifyTrack("t1", "One", 1, 1, 180250, false)))
	f.spotify.artistsByID["sp-artist"] = &spotifyapi.FullArtist{SimpleArtist: spotifyapi.SimpleArtist{ID: "sp-artist", Name: "Test Artist"}}
	ctx := context.Background()

	err = f.s.FixAlbumMatch(ctx, spotifyAlbumFor(t, f.s, "Test Album").id, musicProviderSpotify, "album")
	must.NoErr(t, err)
	var artistID int64
	err = f.s.tx.DB.QueryRow(`SELECT id FROM musicians WHERE name = 'Test Artist'`).Scan(&artistID)
	must.NoErr(t, err)
	err = f.s.FixMusicianMatch(ctx, artistID, musicProviderSpotify, "sp-artist")
	must.NoErr(t, err)
	f.wait(t)
	if kept := scannertest.CountRows(t, f.s.tx.DB, `SELECT (SELECT count(*) FROM albums WHERE id = 90 AND (spotify_id IS NOT NULL OR match_locked IS NOT NULL)) + (SELECT count(*) FROM musicians WHERE id = 90 AND (spotify_id IS NOT NULL OR match_locked IS NOT NULL))`); kept != 0 {
		t.Fatalf("%d empty holders kept their Spotify id or fix", kept)
	}
}

func TestFixAlbumMatchErrors(t *testing.T) {
	f := newSpotifyFixture(t)
	f.song(t, "Test Artist/Test Album/01.flac", "One", "1")
	f.tracks(t, "Other Album", "Other", 1, ffprobe.FormatTags{})
	f.scan(t)
	id := spotifyAlbumFor(t, f.s, "Test Album").id
	other := spotifyAlbumFor(t, f.s, "Other Album").id
	f.spotify.add(testAlbum(spotifyTrack("t1", "One", 1, 1, 180250, false)))
	ctx := context.Background()

	cases := []struct {
		name     string
		album    int64
		provider string
		id       string
		want     error
	}{
		{"MusicBrainz off", id, musicProviderMusicBrainz, "group", ErrMatchProviderOff},
		{"unknown Spotify album", id, musicProviderSpotify, "missing", ErrMatchUnknown},
		{"missing album", 999, musicProviderSpotify, "album", ErrMatchEntityNotFound},
	}
	for _, tc := range cases {
		err := f.s.FixAlbumMatch(ctx, tc.album, tc.provider, tc.id)
		if !errors.Is(err, tc.want) {
			t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}

	err := f.s.FixAlbumMatch(ctx, other, musicProviderSpotify, "album")
	must.NoErr(t, err)
	f.wait(t)
	err = f.s.FixAlbumMatch(ctx, id, musicProviderSpotify, "album")
	if !errors.Is(err, ErrMatchClaimed) {
		t.Fatalf("err = %v, want the album another one holds refused", err)
	}

	f.spotify.err = &spotifyapi.StatusError{StatusCode: http.StatusBadRequest, Message: "Invalid base62 id"}
	err = f.s.FixAlbumMatch(ctx, id, musicProviderSpotify, "not an id")
	if !errors.Is(err, ErrMatchUnknown) {
		t.Fatalf("err = %v, want a malformed id refused as unknown", err)
	}

	f.spotify.err = errors.New("offline")
	err = f.s.FixAlbumMatch(ctx, id, musicProviderSpotify, "album")
	if !errors.Is(err, ErrMatchProviderFailed) {
		t.Fatalf("err = %v, want a provider failure", err)
	}
	for _, fn := range []func(context.Context, int64) error{f.s.ResetAlbumMatch, f.s.RefreshAlbum} {
		err = fn(ctx, 999)
		if !errors.Is(err, ErrMatchEntityNotFound) {
			t.Fatalf("err = %v, want not found", err)
		}
	}
}

// A fixed Spotify match pairs the album's tracks at once and drops the
// MusicBrainz match; tracks that disagree with it never drop it, as they drop
// a match the stage found.
func TestFixAlbumMatchOnSpotifyPairsTracksAndHolds(t *testing.T) {
	f := newSpotifyFixture(t)
	paths := []string{
		f.song(t, "Test Artist/Test Album/01.flac", "Alpha", "1"),
		f.song(t, "Test Artist/Test Album/02.flac", "Beta", "2"),
		f.song(t, "Test Artist/Test Album/03.flac", "Gamma", "3"),
	}
	f.scan(t)
	id := spotifyAlbumFor(t, f.s, "Test Album").id
	_, err := f.s.tx.DB.Exec(`INSERT INTO music_album_metadata(album_id, musicbrainz_release_id, musicbrainz_release_group_id, musicbrainz_date)
		VALUES (?, 'wrong', 'wrong-group', '1970-01-01') ON CONFLICT(album_id) DO UPDATE SET musicbrainz_release_id='wrong',
		musicbrainz_release_group_id='wrong-group', musicbrainz_date='1970-01-01'`, id)
	must.NoErr(t, err)
	f.spotify.add(testAlbum(spotifyTrack("t1", "Alpha", 1, 1, 180250, true), spotifyTrack("x2", "Other", 1, 2, 999000, false),
		spotifyTrack("x3", "Else", 1, 3, 999000, false)))

	err = f.s.FixAlbumMatch(context.Background(), id, musicProviderSpotify, "album")
	must.NoErr(t, err)
	f.wait(t)

	album := spotifyAlbumFor(t, f.s, "Test Album")
	if album.spotifyID.String != "album" || album.reason.String != musicReasonManual || album.releaseDate.String != "2011-09-16" {
		t.Fatalf("album = %+v, want the fixed Spotify match and its date", album)
	}
	assertLinked(t, trackLinkFor(t, f.s, paths[0]), "t1", true, 1)
	var releaseID sql.NullString
	err = f.s.tx.DB.QueryRow(`SELECT musicbrainz_release_id FROM albums WHERE id = ?`, id).Scan(&releaseID)
	if err != nil || releaseID.Valid {
		t.Fatalf("release = %v (%v), want the MusicBrainz match dropped", releaseID, err)
	}

	// Two of the three tracks pair with nothing: a match the stage found
	// would go, a fixed one stays.
	err = f.s.RefreshAlbum(context.Background(), id)
	must.NoErr(t, err)
	f.wait(t)
	if album = spotifyAlbumFor(t, f.s, "Test Album"); album.spotifyID.String != "album" || album.reason.String != musicReasonManual {
		t.Fatalf("album = %+v after a refresh, want the fixed match and its outcome kept", album)
	}
	assertLinked(t, trackLinkFor(t, f.s, paths[0]), "t1", true, 1)

	// Spotify no longer lists the album: a refresh keeps the pairing.
	f.spotify.mu.Lock()
	delete(f.spotify.byID, "album")
	f.spotify.mu.Unlock()
	err = f.s.RefreshAlbum(context.Background(), id)
	must.NoErr(t, err)
	f.wait(t)
	assertLinked(t, trackLinkFor(t, f.s, paths[0]), "t1", true, 1)
	album = spotifyAlbumFor(t, f.s, "Test Album")
	if album.spotifyID.String != "album" || album.status.String != musicStatusUnmatched || album.reason.String != spotifyReasonNoMatch {
		t.Fatalf("album = %+v, want the fixed match kept with a no_match outcome", album)
	}
	if lock := lockOf(t, f.s, "albums", id); lock.String != musicProviderSpotify {
		t.Fatalf("lock = %v", lock)
	}

	// Spotify lists the album again, and a new track to pair fetches it: the
	// miss gives way to the fix's outcome.
	f.spotify.add(testAlbum(spotifyTrack("t1", "Alpha", 1, 1, 180250, true), spotifyTrack("x2", "Other", 1, 2, 999000, false),
		spotifyTrack("x3", "Else", 1, 3, 999000, false)))
	f.song(t, "Test Artist/Test Album/04.flac", "Delta", "4")
	f.scan(t)
	f.wait(t)
	album = spotifyAlbumFor(t, f.s, "Test Album")
	if album.spotifyID.String != "album" || album.status.String != musicStatusMatched || album.reason.String != musicReasonManual {
		t.Fatalf("album = %+v, want the fix's outcome back once Spotify lists the album again", album)
	}
}

// A fixed MusicBrainz artist wins over the id the tags carry, and the worker
// fetches its photo; a reset gives the tags' id back.
func TestFixMusicianMatchOnMusicBrainz(t *testing.T) {
	f := newProviderFixture(t)
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{})
	f.art.audioDB = map[string]theaudiodb.Artist{"fixed-id": {Thumb: "https://r2.theaudiodb.com/fixed.jpg", Biography: "The right band."}}
	f.mb.artists = map[string][]musicbrainz.Artist{"Band": {{ID: "fixed-id", Name: "Band"}}}
	f.scan(t)
	band := f.artist(t, "Band")

	f.art.reset()
	err := f.s.FixMusicianMatch(context.Background(), band.id, musicProviderMusicBrainz, "fixed-id")
	must.NoErr(t, err)
	f.wait(t)

	band = f.artist(t, "Band")
	if band.musicbrainzID.String != "fixed-id" || band.thumb.String != "https://r2.theaudiodb.com/fixed.jpg" || band.summary.String != "The right band." {
		t.Fatalf("Band = id %v thumb %v summary %v", band.musicbrainzID, band.thumb, band.summary)
	}
	if band.mbStatus.String != musicStatusMatched || band.mbReason.String != musicReasonManual {
		t.Fatalf("outcome = %v %v", band.mbStatus, band.mbReason)
	}
	if calls := f.art.requests(); !slices.Contains(calls, "audiodb fixed-id") {
		t.Fatalf("requests = %v, want the fixed id's art", calls)
	}

	// A refresh fetches the art again and keeps the fix's outcome.
	err = f.s.RefreshMusician(context.Background(), band.id)
	must.NoErr(t, err)
	f.wait(t)
	band = f.artist(t, "Band")
	if band.musicbrainzID.String != "fixed-id" || band.mbReason.String != musicReasonManual || band.audioDBStatus.String != musicStatusMatched {
		t.Fatalf("Band after a refresh = id %v outcome %v %v, audiodb %v", band.musicbrainzID, band.mbStatus, band.mbReason, band.audioDBStatus)
	}

	err = f.s.FixMusicianMatch(context.Background(), band.id, musicProviderMusicBrainz, "nobody")
	if !errors.Is(err, ErrMatchUnknown) {
		t.Fatalf("err = %v, want an unknown artist refused", err)
	}
	f.mb.err = fmt.Errorf("musicbrainz: %w", providerhttp.ErrBadRequest)
	err = f.s.FixMusicianMatch(context.Background(), band.id, musicProviderMusicBrainz, "not an id")
	f.mb.err = nil
	if !errors.Is(err, ErrMatchUnknown) {
		t.Fatalf("err = %v, want a malformed id refused as unknown", err)
	}

	err = f.s.ResetMusicianMatch(context.Background(), band.id)
	must.NoErr(t, err)
	f.wait(t)
	band = f.artist(t, "Band")
	if band.musicbrainzID.String != testArtistMBID("Band") {
		t.Fatalf("id = %v after a reset, want the tags'", band.musicbrainzID)
	}
	if lock := lockOf(t, f.s, "musicians", band.id); lock.Valid {
		t.Fatalf("lock = %v after a reset", lock)
	}
}

// The worker reads artists from their albums, so a refresh, fix or reset of
// an artist credited only on tracks with no album asks for a full pass, which
// reads every artist.
func TestArtistWithNoAlbumAsksForAFullPass(t *testing.T) {
	f := newProviderFixture(t)
	path := filepath.Join(f.musicDir, "loose.flac")
	scannertest.WriteFile(t, path, "audio loose")
	f.probes[path] = testMusicMetadataWithTags(ffprobe.FormatTags{Title: "Song", Artist: "Loner", Track: "1"})
	f.scan(t)
	loner := f.artist(t, "Loner")
	requests := recordLookups(t, f.s)

	for name, act := range map[string]func() error{
		"refresh": func() error { return f.s.RefreshMusician(context.Background(), loner.id) },
		"reset":   func() error { return f.s.ResetMusicianMatch(context.Background(), loner.id) },
	} {
		err := act()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := requests()
		if len(got) != 1 || !got[0].full {
			t.Fatalf("%s asked for %+v, want one full pass", name, got)
		}
	}
}

// A fixed Spotify artist's photo comes first, and a refresh fetches it again
// by its id.
func TestFixMusicianMatchOnSpotify(t *testing.T) {
	f := newSpotifyFixture(t)
	f.song(t, "Test Artist/Test Album/01.flac", "One", "1")
	f.scan(t)
	var id int64
	err := f.s.tx.DB.QueryRow(`SELECT id FROM musicians WHERE name = 'Test Artist'`).Scan(&id)
	must.NoErr(t, err)
	artist := &spotifyapi.FullArtist{SimpleArtist: spotifyapi.SimpleArtist{ID: "sp-artist", Name: "Test Artist"}, Images: []spotifyapi.Image{{URL: "https://i.scdn.co/image/one"}}}
	f.spotify.artistsByID["sp-artist"] = artist

	err = f.s.FixMusicianMatch(context.Background(), id, musicProviderSpotify, "sp-artist")
	must.NoErr(t, err)
	f.wait(t)
	var spotifyID, thumb sql.NullString
	read := func() {
		t.Helper()
		err := f.s.tx.DB.QueryRow(`SELECT spotify_id, thumb_source FROM musicians WHERE id = ?`, id).Scan(&spotifyID, &thumb)
		must.NoErr(t, err)
	}
	read()
	if spotifyID.String != "sp-artist" || thumb.String != "https://i.scdn.co/image/one" {
		t.Fatalf("artist = %v %v", spotifyID, thumb)
	}

	artist.Images = []spotifyapi.Image{{URL: "https://i.scdn.co/image/two"}}
	f.spotify.reset()
	err = f.s.RefreshMusician(context.Background(), id)
	must.NoErr(t, err)
	f.wait(t)
	read()
	if thumb.String != "https://i.scdn.co/image/two" {
		t.Fatalf("thumb = %v after a refresh", thumb)
	}
	if calls := f.spotify.requests(); !slices.Contains(calls, "artist id sp-artist") || slices.Contains(calls, "artist Test Artist") {
		t.Fatalf("requests = %v, want the artist fetched by id, not searched", calls)
	}
	var reason sql.NullString
	err = f.s.tx.DB.QueryRow(`SELECT reason FROM music_provider_matches WHERE entity_type = 'musician' AND entity_id = ? AND provider = 'spotify'`, id).Scan(&reason)
	if err != nil || reason.String != musicReasonManual {
		t.Fatalf("reason = %v (%v) after a refresh, want the fix's", reason, err)
	}
}

// A fixed release the service no longer lists stays, and the save reports no
// catalog change, so clients are not told to refresh for nothing.
func TestAFixedReleaseKeptThroughAMissChangesNothing(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "21", "Adele", 3, ffprobe.FormatTags{})
	f.scan(t)
	ctx := context.Background()
	id := f.mbAlbum(t, "21").id
	f.mb.groups = map[string][]musicbrainz.Release{"group-pablo": {fixedRelease("short", 3)}}
	err := f.s.FixAlbumMatch(ctx, id, musicProviderMusicBrainz, "group-pablo")
	must.NoErr(t, err)
	f.wait(t)
	row, err := f.s.Queries.GetMusicAlbumMusicBrainzLookup(ctx, id)
	if err != nil || !row.MatchLocked.Valid || !row.MatchedReleaseID.Valid {
		t.Fatalf("row = %+v (%v), want a fixed release", row, err)
	}

	miss := musicBrainzMatch{outcome: resolvedMatch{status: musicStatusUnmatched}}
	status, changed, err := f.s.saveMusicBrainz(ctx, 1, row, miss, nil)
	if err != nil || status != musicStatusUnmatched || changed {
		t.Fatalf("save = %q changed=%v (%v), want unmatched and no change", status, changed, err)
	}
	if album := f.mbAlbum(t, "21"); album.releaseID.String != "short" {
		t.Fatalf("release = %v, want the fixed one kept", album.releaseID)
	}
}

// A lookup that finds the album unlocked saves nothing once an admin fixed
// its match meanwhile.
func TestWorkerSavesNothingForAMatchFixedDuringItsLookup(t *testing.T) {
	f := newMBFixture(t)
	f.tracks(t, "21", "Adele", 3, ffprobe.FormatTags{})
	f.scan(t)
	ctx := context.Background()
	id := f.mbAlbum(t, "21").id
	row, err := f.s.Queries.GetMusicAlbumMusicBrainzLookup(ctx, id)
	must.NoErr(t, err)
	_, err = f.s.Queries.SetMusicAlbumMatchLock(ctx, database.SetMusicAlbumMatchLockParams{MatchLocked: sql.NullString{String: musicProviderSpotify, Valid: true}, ID: id})
	must.NoErr(t, err)
	status, _, err := f.s.saveMusicBrainz(ctx, 1, row, matchedRelease(adeleRelease("three", 3, "2011-01-19"), musicBrainzReasonSearch, sql.NullInt64{}), nil)
	if err != nil || status != lookupSkipped {
		t.Fatalf("status = %v (%v), want nothing saved", status, err)
	}
	if album := f.mbAlbum(t, "21"); album.releaseID.Valid {
		t.Fatalf("release = %v", album.releaseID)
	}

	musician, err := f.s.Queries.GetMusicianLookup(ctx, f.artistID(t, "Adele"))
	must.NoErr(t, err)
	_, err = f.s.Queries.SetMusicianMatchLock(ctx, database.SetMusicianMatchLockParams{MatchLocked: sql.NullString{String: musicProviderSpotify, Valid: true}, ID: musician.ID})
	must.NoErr(t, err)
	status, _, err = f.s.saveArtistSearch(ctx, 1, musician, []musicbrainz.Artist{{ID: "other", Name: "Adele"}}, nil)
	if err != nil || status != lookupSkipped {
		t.Fatalf("status = %v (%v), want skipped", status, err)
	}
}

func (f *mbFixture) artistID(t *testing.T, name string) int64 {
	t.Helper()
	var id int64
	err := f.s.tx.DB.QueryRow(`SELECT id FROM musicians WHERE name = ?`, name).Scan(&id)
	must.NoErr(t, err)
	return id
}
