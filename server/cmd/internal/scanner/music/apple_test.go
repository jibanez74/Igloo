package music

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/itunes"
	"igloo/cmd/internal/itunes/itunestest"
	"igloo/cmd/internal/must"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/scannertest"
)

// appleStub answers lookups from albums; an id it does not carry is not
// listed. err, when set, fails every lookup, and onLookup runs before each.
type appleStub struct {
	albums   map[int64]itunes.Album
	err      error
	lookups  [][]int64
	onLookup func()
}

func (a *appleStub) LookupAlbums(ctx context.Context, ids []int64) (map[int64]itunes.Album, error) {
	a.lookups = append(a.lookups, slices.Clone(ids))
	if a.onLookup != nil {
		a.onLookup()
	}
	contextErr := ctx.Err()
	if contextErr != nil {
		return nil, contextErr
	}
	if a.err != nil {
		return nil, a.err
	}
	listed := make(map[int64]itunes.Album)
	for _, id := range ids {
		album, found := a.albums[id]
		if found {
			listed[id] = album
		}
	}
	return listed, nil
}

// cryPretty is the stub collection most tests match: its songs are the track
// ids given, explicit when marked true.
func cryPretty(songs map[int64]bool) itunes.Album {
	tracks := make(map[int64]itunes.Track, len(songs))
	for id, explicit := range songs {
		tracks[id] = itunes.Track{Explicit: explicit}
	}
	return itunes.Album{ID: 11, Name: "Cry Pretty", ArtistName: "Carrie Underwood", TrackCount: 13, ArtworkURL100: "https://is1-ssl.mzstatic.com/image/thumb/cry/100x100bb.jpg", Tracks: tracks}
}

func cryPrettyTags(title, track string) ffprobe.FormatTags {
	return ffprobe.FormatTags{Title: title, Artist: "Carrie Underwood", Album: "Cry Pretty", Track: track}
}

// setupAppleScanner returns a scanner with the Apple stub, a fake Spotify
// that knows nothing until a test adds to it, and a probe the tests register
// their files with. The worker's Spotify stages stay off, so its passes look
// nothing up beside a test: scanAndLookUp turns them on.
func setupAppleScanner(t *testing.T, apple *appleStub) (*Scanner, *fakeSpotify, *musicScannerFfprobeByPath) {
	t.Helper()
	s := setupMusicScanner(t)
	spotify := newFakeSpotify()
	probe := newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{})
	s.Apple, s.Ffprobe = apple, probe
	s.Spotify = func(string, string) SpotifyService { return spotify }
	return s, spotify, probe
}

// scanAndLookUp runs a library scan with the worker's Spotify stages on and
// waits for the worker's pass after it, so the fake's requests show what the
// scan left to the worker. A test that goes on without waiting would let a
// later scan's pause cancel the pass mid-query, which drops the in-memory
// database's one connection.
func scanAndLookUp(t *testing.T, s *Scanner, dir string) {
	t.Helper()
	s.LookupSettings = func() LookupSettings {
		return LookupSettings{SpotifyClientID: "id", SpotifyClientSecret: "secret"}
	}
	s.scan(dir)
	scannertest.WaitForGroup(t, s.launcher.Wait, 5*time.Second, "music lookups")
}

// writePurchase writes an iTunes purchase carrying ids and registers its
// tags with the probe.
func writePurchase(t *testing.T, probe *musicScannerFfprobeByPath, path string, ids itunes.CatalogIDs, tags ffprobe.FormatTags) string {
	t.Helper()
	scannertest.WriteFile(t, path, string(itunestest.M4A(ids, false)))
	probe.results[path] = testMusicMetadataWithTags(tags)
	return path
}

type appleAlbumRow struct {
	appleID     sql.NullInt64
	spotifyID   sql.NullString
	cover       sql.NullString
	albumType   sql.NullString
	totalTracks sql.NullInt64
	provider    sql.NullString
	status      sql.NullString
	reason      sql.NullString
}

func appleAlbumFor(t *testing.T, s *Scanner, title string) appleAlbumRow {
	t.Helper()
	var row appleAlbumRow
	err := s.tx.DB.QueryRow(`
		SELECT a.apple_id, a.spotify_id, a.cover, a.album_type, a.total_tracks, m.provider, m.status, m.reason
		FROM albums a LEFT JOIN music_provider_matches m ON m.entity_type = 'album' AND m.entity_id = a.id
		WHERE a.title = ?`, title).Scan(&row.appleID, &row.spotifyID, &row.cover, &row.albumType, &row.totalTracks, &row.provider, &row.status, &row.reason)
	if err != nil {
		t.Fatalf("album %s: %v", title, err)
	}
	return row
}

type appleTrackRow struct {
	appleID   sql.NullInt64
	spotifyID sql.NullString
	explicit  bool
	provider  sql.NullString
	status    sql.NullString
	reason    sql.NullString
}

func appleTrackFor(t *testing.T, s *Scanner, path string) appleTrackRow {
	t.Helper()
	var row appleTrackRow
	err := s.tx.DB.QueryRow(`
		SELECT t.apple_id, t.spotify_id, t.explicit, m.provider, m.status, m.reason
		FROM tracks t LEFT JOIN music_provider_matches m ON m.entity_type = 'track' AND m.entity_id = t.id
		WHERE t.file_path = ?`, path).Scan(&row.appleID, &row.spotifyID, &row.explicit, &row.provider, &row.status, &row.reason)
	if err != nil {
		t.Fatalf("track %s: %v", path, err)
	}
	return row
}

func assertApplePaired(t *testing.T, row appleTrackRow, appleID int64, explicit bool) {
	t.Helper()
	if row.appleID.Int64 != appleID || row.explicit != explicit || row.provider.String != musicProviderApple || row.status.String != musicStatusMatched {
		t.Fatalf("track = %+v, want Apple track %d explicit=%v", row, appleID, explicit)
	}
}

func assertEnrichmentComplete(t *testing.T, status Status) {
	t.Helper()
	if status.EnrichmentTotal != status.EnrichmentProcessed {
		t.Fatalf("enrichment progress %d of %d", status.EnrichmentProcessed, status.EnrichmentTotal)
	}
}

func TestAppleMatchesAlbumsByCatalogID(t *testing.T) {
	dir := t.TempDir()
	apple := &appleStub{albums: map[int64]itunes.Album{11: cryPretty(map[int64]bool{101: false, 102: true})}}
	s, spotify, probe := setupAppleScanner(t, apple)
	first := writePurchase(t, probe, filepath.Join(dir, "01.m4a"), itunes.CatalogIDs{Track: 101, Album: 11}, cryPrettyTags("Cry Pretty", "1/13"))
	second := writePurchase(t, probe, filepath.Join(dir, "02.m4a"), itunes.CatalogIDs{Track: 102, Album: 11}, cryPrettyTags("Ghosts on the Stereo", "2/13"))

	scanAndLookUp(t, s, dir)

	album := appleAlbumFor(t, s, "Cry Pretty")
	want := appleAlbumRow{
		appleID:     sql.NullInt64{Int64: 11, Valid: true},
		cover:       sql.NullString{String: "https://is1-ssl.mzstatic.com/image/thumb/cry/640x640bb.jpg", Valid: true},
		albumType:   sql.NullString{String: "album", Valid: true},
		totalTracks: sql.NullInt64{Int64: 13, Valid: true},
		provider:    sql.NullString{String: musicProviderApple, Valid: true},
		status:      sql.NullString{String: musicStatusMatched, Valid: true},
	}
	if album != want {
		t.Fatalf("album = %+v, want %+v", album, want)
	}
	assertApplePaired(t, appleTrackFor(t, s, first), 101, false)
	assertApplePaired(t, appleTrackFor(t, s, second), 102, true)
	if got := spotify.albumRequests(); len(got) != 0 {
		t.Fatalf("Spotify requests about albums = %q, want none for an Apple match", got)
	}
	if !slices.EqualFunc(apple.lookups, [][]int64{{11}}, slices.Equal) {
		t.Fatalf("Apple lookups = %v, want one for collection 11", apple.lookups)
	}
	status := s.Status()
	if status.Enriched != 1 || status.EnrichmentFailed != 0 || status.EnrichmentUnmatched != 0 {
		t.Fatalf("tallies matched=%d failed=%d unmatched=%d, want the album matched", status.Enriched, status.EnrichmentFailed, status.EnrichmentUnmatched)
	}
	assertEnrichmentComplete(t, status)
}

// An album whose collection Apple no longer lists is recorded so, and the
// worker's Spotify stage looks it up after the scan.
func TestAppleLeavesUnlistedAlbumToTheWorker(t *testing.T) {
	dir := t.TempDir()
	apple := &appleStub{}
	s, spotify, probe := setupAppleScanner(t, apple)
	spotify.add(testAlbum(spotifyTrack("t1", "Opening Song", 1, 1, 180250, true)))
	path := writePurchase(t, probe, filepath.Join(dir, "01.m4a"), itunes.CatalogIDs{Track: 201, Album: 22}, albumTags("Opening Song", "1"))

	scanAndLookUp(t, s, dir)

	album := appleAlbumFor(t, s, "Test Album")
	if album.appleID.Valid || album.spotifyID.String != "album" {
		t.Fatalf("album = %+v, want the Spotify match", album)
	}
	wantOutcomes := []string{"apple:unmatched:not_listed", "spotify:matched:"}
	outcomes := albumOutcomes(t, s, "Test Album")
	if !slices.Equal(outcomes, wantOutcomes) {
		t.Fatalf("album outcomes = %v, want Apple's kept beside Spotify's match %v", outcomes, wantOutcomes)
	}
	track := spotifyTrackPairing(t, s, path)
	if track.appleID.Valid || track.spotifyID.String != "t1" || !track.explicit {
		t.Fatalf("track = %+v, want the Spotify pairing", track)
	}
	status := s.Status()
	if len(apple.lookups) != 1 || status.Enriched != 0 || status.EnrichmentUnmatched != 1 {
		t.Fatalf("Apple lookups=%v tallies matched=%d unmatched=%d, want the scan to count the album unmatched on Apple", apple.lookups, status.Enriched, status.EnrichmentUnmatched)
	}
	assertEnrichmentComplete(t, status)

	// Each outcome settles its own provider: the next scan asks Apple
	// nothing, and its pass searches Spotify for nothing.
	spotify.reset()
	scanAndLookUp(t, s, dir)
	if len(apple.lookups) != 1 || len(spotify.albumRequests()) != 0 {
		t.Fatalf("after a rescan Apple lookups=%v Spotify requests=%q, want no new lookup", apple.lookups, spotify.albumRequests())
	}
	assertAppleCandidates(t, s, "Apple's outcome", 0)
	// Spotify's outcome alone leaves the album to Apple.
	_, err := s.tx.DB.Exec(`DELETE FROM music_provider_matches WHERE entity_type = 'album' AND provider = 'apple'`)
	must.NoErr(t, err)
	assertAppleCandidates(t, s, "Spotify's outcome alone", 1)
}

// An album Apple did not list stays settled while its files carry only the
// collections asked about, and is asked again once a file carries another,
// as a re-bought album's do. Apple's first listed collection matches it even
// when most of its files carry the unlisted one.
func TestAppleAsksAgainWhenAnUnlistedAlbumGainsACollection(t *testing.T) {
	dir := t.TempDir()
	apple := &appleStub{albums: map[int64]itunes.Album{}}
	s, _, probe := setupAppleScanner(t, apple)
	first := writePurchase(t, probe, filepath.Join(dir, "01.m4a"), itunes.CatalogIDs{Track: 201, Album: 22}, albumTags("Opening Song", "1"))
	writePurchase(t, probe, filepath.Join(dir, "03.m4a"), itunes.CatalogIDs{Track: 203, Album: 22}, albumTags("Closing Song", "3"))

	scanAndLookUp(t, s, dir)
	scanAndLookUp(t, s, dir)

	if !slices.EqualFunc(apple.lookups, [][]int64{{22}}, slices.Equal) {
		t.Fatalf("Apple lookups = %v, want one for collection 22 over two scans", apple.lookups)
	}
	if outcomes := albumOutcomes(t, s, "Test Album"); !slices.Contains(outcomes, "apple:unmatched:not_listed") {
		t.Fatalf("album outcomes = %v, want Apple's not_listed", outcomes)
	}
	assertAppleCandidates(t, s, "the asked collection only", 0)

	apple.albums[33] = itunes.Album{ID: 33, Name: "Test Album", ArtistName: "Test Artist", TrackCount: 12,
		ArtworkURL100: "https://is1-ssl.mzstatic.com/image/thumb/test/100x100bb.jpg", Tracks: map[int64]itunes.Track{302: {Explicit: true}}}
	second := writePurchase(t, probe, filepath.Join(dir, "02.m4a"), itunes.CatalogIDs{Track: 302, Album: 33}, albumTags("Middle Song", "2"))
	scanAndLookUp(t, s, dir)

	if !slices.EqualFunc(apple.lookups, [][]int64{{22}, {22, 33}}, slices.Equal) {
		t.Fatalf("Apple lookups = %v, want the album asked again with its new collection", apple.lookups)
	}
	var appleID sql.NullInt64
	var cover, albumType sql.NullString
	var total sql.NullInt64
	err := s.tx.DB.QueryRow(`SELECT apple_id, cover, album_type, total_tracks FROM albums WHERE title = 'Test Album'`).Scan(&appleID, &cover, &albumType, &total)
	must.NoErr(t, err)
	if appleID.Int64 != 33 || cover.String != "https://is1-ssl.mzstatic.com/image/thumb/test/640x640bb.jpg" || albumType.String != "album" || total.Int64 != 12 {
		t.Fatalf("album apple_id=%v cover=%v type=%v total=%v, want collection 33's", appleID, cover, albumType, total)
	}
	if outcomes := albumOutcomes(t, s, "Test Album"); !slices.Contains(outcomes, "apple:matched:") {
		t.Fatalf("album outcomes = %v, want Apple's match", outcomes)
	}
	assertApplePaired(t, appleTrackFor(t, s, second), 302, true)
	if track := appleTrackFor(t, s, first); track.appleID.Valid || track.status.String != musicStatusUnmatched || track.reason.String != musicAppleReasonNotListed {
		t.Fatalf("old purchase = %+v, want unmatched as not listed", track)
	}
	assertAppleCandidates(t, s, "the album matched", 0)
}

// The not_listed outcome names every collection asked about, not just the
// one most files carry, so an album with several unlisted collections is not
// asked again on every scan; one that gains another unlisted collection is
// asked once more and then settles.
func TestAppleUnlistedAlbumWithSeveralCollectionsSettles(t *testing.T) {
	dir := t.TempDir()
	apple := &appleStub{albums: map[int64]itunes.Album{}}
	s, _, probe := setupAppleScanner(t, apple)
	writePurchase(t, probe, filepath.Join(dir, "01.m4a"), itunes.CatalogIDs{Track: 201, Album: 22}, albumTags("Opening Song", "1"))
	writePurchase(t, probe, filepath.Join(dir, "02.m4a"), itunes.CatalogIDs{Track: 402, Album: 44}, albumTags("Middle Song", "2"))

	scanAndLookUp(t, s, dir)
	scanAndLookUp(t, s, dir)
	if !slices.EqualFunc(apple.lookups, [][]int64{{22, 44}}, slices.Equal) {
		t.Fatalf("Apple lookups = %v, want one for both collections over two scans", apple.lookups)
	}

	writePurchase(t, probe, filepath.Join(dir, "03.m4a"), itunes.CatalogIDs{Track: 503, Album: 55}, albumTags("Closing Song", "3"))
	scanAndLookUp(t, s, dir)
	scanAndLookUp(t, s, dir)
	if !slices.EqualFunc(apple.lookups, [][]int64{{22, 44}, {22, 44, 55}}, slices.Equal) {
		t.Fatalf("Apple lookups = %v, want one more for the gained collection, then none", apple.lookups)
	}
	assertAppleCandidates(t, s, "every collection asked", 0)
}

// A listed collection no more files carry than any other stands for an album
// only as the album itself: a stray purchase retagged into the album does
// not, be it the album's title single, a compilation another local album
// holds, a same-titled album by another artist, a collection whose title
// shares only symbols with the album's ("÷" and "×" key to nothing, "+" and
// "&" alike), another Various Artists compilation of the same title, or one
// tied with the album's own unlisted collection. Such albums keep no Apple values and merge into
// nothing.
func TestAppleStrayPurchaseDoesNotTakeTheAlbum(t *testing.T) {
	dir := t.TempDir()
	apple := &appleStub{albums: map[int64]itunes.Album{
		10: {ID: 10, Name: "Other Song - Single", ArtistName: "Test Artist", TrackCount: 1, Tracks: map[int64]itunes.Track{1001: {}}},
		66: {ID: 66, Name: "Test Album - Single", ArtistName: "Test Artist", TrackCount: 1, Tracks: map[int64]itunes.Track{601: {}}},
		77: {ID: 77, Name: "Greatest Hits", ArtistName: "Various Artists", TrackCount: 2, Tracks: map[int64]itunes.Track{701: {}, 702: {}}},
		88: {ID: 88, Name: "Test Album", ArtistName: "Other Artist", TrackCount: 2, Tracks: map[int64]itunes.Track{801: {}, 802: {}}},
		99: {ID: 99, Name: "×", ArtistName: "Test Artist", TrackCount: 1, Tracks: map[int64]itunes.Track{901: {}, 902: {}}},
		98: {ID: 98, Name: "&", ArtistName: "Test Artist", TrackCount: 1, Tracks: map[int64]itunes.Track{981: {}}},
		97: {ID: 97, Name: "Christmas Classics", ArtistName: "Various Artists", TrackCount: 1, Tracks: map[int64]itunes.Track{971: {}}},
	}}
	s, _, probe := setupAppleScanner(t, apple)
	tags := func(album, artist, title, track string) ffprobe.FormatTags {
		return ffprobe.FormatTags{Title: title, Artist: artist, Album: album, Track: track}
	}
	purchase := func(folder, file string, track, collection int64, tags ffprobe.FormatTags) {
		writePurchase(t, probe, filepath.Join(dir, folder, file), itunes.CatalogIDs{Track: track, Album: collection}, tags)
	}
	// Local holders of collections 77 and 88.
	purchase("hits", "01.m4a", 701, 77, tags("Greatest Hits", "Various Artists", "Hit", "1"))
	purchase("other", "01.m4a", 801, 88, tags("Test Album", "Other Artist", "Theirs", "1"))
	// Test Album: two files of unlisted 22 and one stray of each kind.
	purchase("album", "01.m4a", 201, 22, albumTags("Opening Song", "1"))
	purchase("album", "02.m4a", 202, 22, albumTags("Middle Song", "2"))
	purchase("album", "03.m4a", 601, 66, albumTags("Test Album", "3"))
	purchase("album", "04.m4a", 702, 77, albumTags("Hit Two", "4"))
	purchase("album", "05.m4a", 802, 88, albumTags("Theirs Two", "5"))
	// ÷: unlisted 23 and a stray from ×, whose title keys to nothing too.
	purchase("divide", "01.m4a", 231, 23, tags("÷", "Test Artist", "Castle", "1"))
	purchase("divide", "02.m4a", 232, 23, tags("÷", "Test Artist", "Perfect", "2"))
	purchase("divide", "03.m4a", 901, 99, tags("÷", "Test Artist", "Sing", "3"))
	// ﾞ, a letter Key reduces to nothing: unlisted 26 and a stray from ×.
	purchase("mark", "01.m4a", 261, 26, tags("ﾞ", "Test Artist", "One", "1"))
	purchase("mark", "02.m4a", 262, 26, tags("ﾞ", "Test Artist", "Two", "2"))
	purchase("mark", "03.m4a", 902, 99, tags("ﾞ", "Test Artist", "Three", "3"))
	// +: unlisted 24 and a stray from &, which Key reads as "and" too.
	purchase("plus", "01.m4a", 241, 24, tags("+", "Test Artist", "Lego House", "1"))
	purchase("plus", "02.m4a", 242, 24, tags("+", "Test Artist", "Drunk", "2"))
	purchase("plus", "03.m4a", 981, 98, tags("+", "Test Artist", "And", "3"))
	// Christmas Classics, a compilation: unlisted 25 and a stray from
	// another compilation of that title.
	compilation := func(title, track string) ffprobe.FormatTags {
		tags := tags("Christmas Classics", "Singer "+track, title, track)
		tags.AlbumArtist = "Various Artists"
		return tags
	}
	purchase("xmas", "01.m4a", 251, 25, compilation("White Christmas", "1"))
	purchase("xmas", "02.m4a", 252, 25, compilation("Silent Night", "2"))
	purchase("xmas", "03.m4a", 971, 97, compilation("Jingle Bells", "3"))
	// Tie Album: unlisted 91 tied with a stray single 10, which sorts first.
	purchase("tie", "01.m4a", 911, 91, tags("Tie Album", "Test Artist", "Own", "1"))
	purchase("tie", "02.m4a", 1001, 10, tags("Tie Album", "Test Artist", "Other Song", "2"))

	scanAndLookUp(t, s, dir)

	albums := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM albums")
	if albums != 8 {
		t.Fatalf("albums = %d, want every album kept apart", albums)
	}
	for _, album := range []struct{ title, artist string }{{"Test Album", "Test Artist"}, {"÷", "Test Artist"}, {"ﾞ", "Test Artist"}, {"+", "Test Artist"}, {"Christmas Classics", "Various Artists"}, {"Tie Album", "Test Artist"}} {
		var appleID, total sql.NullInt64
		err := s.tx.DB.QueryRow(`SELECT apple_id, total_tracks FROM albums WHERE title = ? AND musician = ?`, album.title, album.artist).Scan(&appleID, &total)
		if err != nil {
			t.Fatalf("album %s: %v", album.title, err)
		}
		if appleID.Valid || total.Int64 == 1 {
			t.Fatalf("album %s apple_id=%v total=%v, want no stray collection's values", album.title, appleID, total)
		}
		var outcome string
		err = s.tx.DB.QueryRow(`SELECT m.status || ':' || coalesce(m.reason, '') FROM albums a
			JOIN music_provider_matches m ON m.entity_type = 'album' AND m.entity_id = a.id AND m.provider = 'apple'
			WHERE a.title = ? AND a.musician = ?`, album.title, album.artist).Scan(&outcome)
		if err != nil || outcome != "unmatched:not_listed" {
			t.Fatalf("album %s Apple outcome = %q (%v), want not_listed", album.title, outcome, err)
		}
	}
}

// assertAppleCandidates checks how many albums the Apple pass would look up.
func assertAppleCandidates(t *testing.T, s *Scanner, state string, want int64) {
	t.Helper()
	got, err := s.Queries.CountMusicAppleAlbumCandidates(t.Context())
	must.NoErr(t, err)
	if got != want {
		t.Fatalf("with %s: Apple candidates=%d, want %d", state, got, want)
	}
}

// spotifyTrackPairing reads a track's Apple and Spotify ids.
func spotifyTrackPairing(t *testing.T, s *Scanner, path string) appleTrackRow {
	t.Helper()
	var row appleTrackRow
	err := s.tx.DB.QueryRow(`SELECT apple_id, spotify_id, explicit FROM tracks WHERE file_path = ?`, path).Scan(&row.appleID, &row.spotifyID, &row.explicit)
	must.NoErr(t, err)
	return row
}

// albumOutcomes lists the album's provider outcomes as provider:status:reason,
// in provider order.
func albumOutcomes(t *testing.T, s *Scanner, title string) []string {
	t.Helper()
	rows, err := s.tx.DB.Query(`
		SELECT m.provider || ':' || m.status || ':' || coalesce(m.reason, '')
		FROM albums a JOIN music_provider_matches m ON m.entity_type = 'album' AND m.entity_id = a.id
		WHERE a.title = ? ORDER BY m.provider`, title)
	if err != nil {
		t.Fatalf("album %s outcomes: %v", title, err)
	}
	defer rows.Close()
	var outcomes []string
	for rows.Next() {
		var outcome string
		err = rows.Scan(&outcome)
		if err != nil {
			t.Fatalf("album %s outcome: %v", title, err)
		}
		outcomes = append(outcomes, outcome)
	}
	err = rows.Err()
	if err != nil {
		t.Fatalf("album %s outcomes: %v", title, err)
	}
	return outcomes
}

func TestAppleLookupFailureLeavesAlbumForNextScan(t *testing.T) {
	dir := t.TempDir()
	apple := &appleStub{err: errors.New("service unavailable")}
	s, _, probe := setupAppleScanner(t, apple)
	path := writePurchase(t, probe, filepath.Join(dir, "01.m4a"), itunes.CatalogIDs{Track: 101, Album: 11}, cryPrettyTags("Cry Pretty", "1/13"))

	s.scan(dir)

	album := appleAlbumFor(t, s, "Cry Pretty")
	if album.appleID.Valid || album.status.Valid {
		t.Fatalf("album = %+v, want it left pending", album)
	}
	if s.Status().EnrichmentFailed != 1 {
		t.Fatalf("failed tally=%d, want one failure", s.Status().EnrichmentFailed)
	}

	apple.err = nil
	apple.albums = map[int64]itunes.Album{11: cryPretty(map[int64]bool{101: false})}
	s.scan(dir)

	if appleAlbumFor(t, s, "Cry Pretty").appleID.Int64 != 11 {
		t.Fatal("the next scan did not match the album")
	}
	assertApplePaired(t, appleTrackFor(t, s, path), 101, false)
	if probe.audioCallsFor(path) != 1 {
		t.Fatalf("probes=%d, want the stored ids reused", probe.audioCallsFor(path))
	}
}

func TestAppleBreakerStopsAfterThreeFailedRequests(t *testing.T) {
	s := setupMusicScanner(t)
	// 160 pending albums, each with its own collection: four requests' worth.
	_, err := s.tx.DB.Exec(`
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 160)
		INSERT INTO albums(title, sort_title) SELECT 'Album ' || i, 'Album ' || i FROM n;
		INSERT INTO tracks(title, sort_title, file_path, file_name, container, mime_type, codec, size, track_index, duration, disc, channels, channel_layout, bit_rate, profile, album_id)
		SELECT 'Track', 'Track', '/music/' || id || '.m4a', id || '.m4a', 'm4a', 'audio/mp4', 'aac', 1, 1, 1, 1, '2', 'stereo', 1, 'LC', id FROM albums;
		INSERT INTO music_track_metadata(track_id, album_sort, apple_album_id)
		SELECT id, '', 1000 + id FROM tracks;`)
	must.NoErr(t, err)
	apple := &appleStub{err: errors.New("throttled")}
	s.Apple = apple
	scan := newMusicScanContext(nil)
	scan.appleEnabled = true
	report := newScanReport(Status{})
	report.scan = scan

	err = s.enrichFromApple(context.Background(), scan, report)
	must.NoErr(t, err, "enrich from Apple")
	if len(apple.lookups) != 3 || !scan.appleBreaker.Stopped {
		t.Fatalf("lookups=%d stopped=%v, want the breaker to stop after three", len(apple.lookups), scan.appleBreaker.Stopped)
	}
	issues := s.Status().Issues
	if len(issues) != 1 || issues[0].Reason != reasonAppleStopped {
		t.Fatalf("issues = %+v, want one Apple stop", issues)
	}
	if scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM music_provider_matches") != 0 {
		t.Fatal("failed lookups recorded outcomes")
	}
}

func TestAppleLookupsOffLeaveAlbumsToTheWorker(t *testing.T) {
	dir := t.TempDir()
	apple := &appleStub{albums: map[int64]itunes.Album{11: cryPretty(map[int64]bool{101: false})}}
	s, spotify, probe := setupAppleScanner(t, apple)
	s.AppleLookupsEnabled = func() bool { return false }
	spotify.add(testAlbum(spotifyTrack("t1", "Opening Song", 1, 1, 180250, false)))
	writePurchase(t, probe, filepath.Join(dir, "01.m4a"), itunes.CatalogIDs{Track: 101, Album: 11}, albumTags("Opening Song", "1"))

	scanAndLookUp(t, s, dir)

	if len(apple.lookups) != 0 || len(spotify.albumRequests()) != 2 {
		t.Fatalf("Apple lookups=%v Spotify requests=%q, want Spotify alone", apple.lookups, spotify.albumRequests())
	}
	if appleAlbumFor(t, s, "Test Album").spotifyID.String != "album" {
		t.Fatal("the album did not match on Spotify")
	}
	stored := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM music_track_metadata WHERE apple_track_id = 101 AND apple_album_id = 11")
	if stored != 1 {
		t.Fatal("the file's catalog ids were not kept for when lookups are turned on")
	}
}

func TestAppleAlbumKeepsFilesWithoutCatalogIDs(t *testing.T) {
	dir := t.TempDir()
	apple := &appleStub{albums: map[int64]itunes.Album{11: cryPretty(map[int64]bool{101: false, 103: true})}}
	s, _, probe := setupAppleScanner(t, apple)
	purchased := writePurchase(t, probe, filepath.Join(dir, "01.m4a"), itunes.CatalogIDs{Track: 101, Album: 11}, cryPrettyTags("Cry Pretty", "1/13"))
	// A rip without ids joins the album: it waits for Apple too, and stays
	// unpaired.
	ripped := filepath.Join(dir, "02.m4a")
	scannertest.WriteFile(t, ripped, "ripped audio")
	probe.results[ripped] = testMusicMetadataWithTags(cryPrettyTags("Bonus Demo", "14/13"))

	s.scan(dir)

	assertApplePaired(t, appleTrackFor(t, s, purchased), 101, false)
	rip := appleTrackFor(t, s, ripped)
	if rip.appleID.Valid || rip.provider.String != musicProviderApple || rip.status.String != musicStatusUnmatched || rip.reason.Valid {
		t.Fatalf("rip = %+v, want unmatched on Apple without a reason", rip)
	}

	// A file added later pairs with one more lookup.
	added := writePurchase(t, probe, filepath.Join(dir, "03.m4a"), itunes.CatalogIDs{Track: 103, Album: 11}, cryPrettyTags("Low", "3/13"))
	s.scan(dir)

	assertApplePaired(t, appleTrackFor(t, s, added), 103, true)
	if len(apple.lookups) != 2 {
		t.Fatalf("Apple lookups=%v, want one lookup per scan", apple.lookups)
	}
	assertEnrichmentComplete(t, s.Status())
}

func TestAppleTrackNotListedIsUnmatched(t *testing.T) {
	dir := t.TempDir()
	apple := &appleStub{albums: map[int64]itunes.Album{11: cryPretty(map[int64]bool{101: false})}}
	s, _, probe := setupAppleScanner(t, apple)
	writePurchase(t, probe, filepath.Join(dir, "01.m4a"), itunes.CatalogIDs{Track: 101, Album: 11}, cryPrettyTags("Cry Pretty", "1/13"))
	gone := writePurchase(t, probe, filepath.Join(dir, "02.m4a"), itunes.CatalogIDs{Track: 199, Album: 11}, cryPrettyTags("Album Only", "2/13"))

	s.scan(dir)

	track := appleTrackFor(t, s, gone)
	if track.appleID.Valid || track.status.String != musicStatusUnmatched || track.reason.String != musicAppleReasonNotListed {
		t.Fatalf("track = %+v, want unmatched as not listed", track)
	}
}

func TestAppleCollectionHeldByAnotherAlbumMergesThem(t *testing.T) {
	dir := t.TempDir()
	apple := &appleStub{albums: map[int64]itunes.Album{11: cryPretty(map[int64]bool{101: false, 102: false})}}
	s, _, probe := setupAppleScanner(t, apple)
	writePurchase(t, probe, filepath.Join(dir, "01.m4a"), itunes.CatalogIDs{Track: 101, Album: 11}, cryPrettyTags("Cry Pretty", "1/13"))
	other := cryPrettyTags("Ghosts on the Stereo", "2/13")
	other.AlbumArtist = "Carrie Underwood & Friends"
	other.Genre = "Pop"
	writePurchase(t, probe, filepath.Join(dir, "02.m4a"), itunes.CatalogIDs{Track: 102, Album: 11}, other)

	s.scan(dir)

	// The moved tracks bring the merged album's genres to the owner.
	genres := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM album_genres ag JOIN albums a ON a.id = ag.album_id JOIN genres g ON g.id = ag.genre_id WHERE a.apple_id = 11 AND g.tag = 'Pop'")
	if genres != 1 {
		t.Fatalf("owner's Pop links = %d, want the merged album's genre", genres)
	}
	albums := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM albums")
	aliases := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM music_album_identity i JOIN albums a ON a.id = i.album_id WHERE a.apple_id = 11")
	tracks := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM tracks t JOIN albums a ON a.id = t.album_id WHERE a.apple_id = 11 AND t.apple_id IS NOT NULL")
	if albums != 1 || aliases != 2 || tracks != 2 {
		t.Fatalf("albums=%d aliases=%d paired tracks=%d, want one album holding both", albums, aliases, tracks)
	}
	if s.Status().Enriched != 1 {
		t.Fatalf("matched tally = %d, want the merged album once", s.Status().Enriched)
	}
}

// A merge never deletes the album an admin fixed: it takes the collection
// from the album that held it, and keeps its lock and its match.
func TestAppleMergeKeepsTheFixedAlbum(t *testing.T) {
	dir := t.TempDir()
	apple := &appleStub{albums: map[int64]itunes.Album{11: cryPretty(map[int64]bool{101: false, 102: false})}}
	s, _, probe := setupAppleScanner(t, apple)
	appleOn := false
	s.AppleLookupsEnabled = func() bool { return appleOn }
	writePurchase(t, probe, filepath.Join(dir, "01.m4a"), itunes.CatalogIDs{Track: 101, Album: 11}, cryPrettyTags("Cry Pretty", "1/13"))
	other := cryPrettyTags("Ghosts on the Stereo", "2/13")
	other.AlbumArtist = "Carrie Underwood & Friends"
	writePurchase(t, probe, filepath.Join(dir, "02.m4a"), itunes.CatalogIDs{Track: 102, Album: 11}, other)
	s.scan(dir)

	// The second album, which Apple reaches after the first one claims the
	// collection, is fixed on MusicBrainz.
	var fixed int64
	err := s.tx.DB.QueryRow(`SELECT MAX(id) FROM albums`).Scan(&fixed)
	must.NoErr(t, err)
	_, err = s.tx.DB.Exec(`UPDATE albums SET match_locked='musicbrainz' WHERE id=?`, fixed)
	must.NoErr(t, err)
	_, err = s.tx.DB.Exec(`INSERT INTO music_album_metadata(album_id, musicbrainz_release_id) VALUES (?, 'fixed')
		ON CONFLICT(album_id) DO UPDATE SET musicbrainz_release_id='fixed'`, fixed)
	must.NoErr(t, err)

	appleOn = true
	s.scan(dir)

	var id, appleID int64
	var lock, releaseID sql.NullString
	err = s.tx.DB.QueryRow(`SELECT id, apple_id, match_locked, musicbrainz_release_id FROM albums`).Scan(&id, &appleID, &lock, &releaseID)
	must.NoErr(t, err, "want one album left")
	if id != fixed || appleID != 11 || lock.String != musicProviderMusicBrainz || releaseID.String != "fixed" {
		t.Fatalf("album %d apple %d lock %v release %v, want the fixed album %d holding the collection and its match", id, appleID, lock, releaseID, fixed)
	}
	tracks := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM tracks WHERE album_id = ? AND apple_id IS NOT NULL", fixed)
	if tracks != 2 {
		t.Fatalf("paired tracks = %d, want both on the fixed album", tracks)
	}
}

// An album its last track left keeps its row and its collection. When the
// files come back under a corrected title, the album they now make takes
// the collection and the empty one merges into it, so the old title does
// not come back.
func TestAppleEmptyHolderGivesTheCollectionToItsTracksNewAlbum(t *testing.T) {
	dir := t.TempDir()
	apple := &appleStub{albums: map[int64]itunes.Album{11: cryPretty(map[int64]bool{101: false, 102: false})}}
	s, _, probe := setupAppleScanner(t, apple)
	paths := []string{filepath.Join(dir, "01.m4a"), filepath.Join(dir, "02.m4a")}
	for i, path := range paths {
		tags := cryPrettyTags("Song", fmt.Sprintf("%d/13", i+1))
		tags.Album = "Cry Prety"
		writePurchase(t, probe, path, itunes.CatalogIDs{Track: int64(101 + i), Album: 11}, tags)
	}
	s.scan(dir)
	if row := appleAlbumFor(t, s, "Cry Prety"); row.appleID.Int64 != 11 {
		t.Fatalf("misspelled album = %+v, want it to hold the collection", row)
	}

	// Every file is retagged with the right title, which rewrites it.
	for i, path := range paths {
		scannertest.WriteFile(t, path, string(itunestest.M4A(itunes.CatalogIDs{Track: int64(101 + i), Album: 11}, true)))
		probe.results[path] = testMusicMetadataWithTags(cryPrettyTags("Song", fmt.Sprintf("%d/13", i+1)))
	}
	s.scan(dir)

	albums := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM albums")
	if albums != 1 {
		t.Fatalf("albums = %d, want the empty album merged away", albums)
	}
	row := appleAlbumFor(t, s, "Cry Pretty")
	if row.appleID.Int64 != 11 {
		t.Fatalf("corrected album = %+v, want it to hold the collection", row)
	}
	tracks := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM tracks t JOIN albums a ON a.id = t.album_id WHERE a.title = 'Cry Pretty' AND t.apple_id IS NOT NULL")
	if tracks != 2 {
		t.Fatalf("paired tracks on the corrected album = %d, want 2", tracks)
	}
}

// Between two fixed albums, the one with tracks keeps the collection: a
// fixed holder whose last track left merges into the fixed album its files
// now make. A fixed holder keeps it from an album that is not fixed, tracks
// or not, so the admin's fix survives.
func TestAppleEmptyFixedHolder(t *testing.T) {
	for _, tc := range []struct {
		name          string
		incomingFixed bool
		wantHolder    bool
	}{
		{name: "both fixed", incomingFixed: true},
		{name: "only the holder fixed", wantHolder: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			apple := &appleStub{albums: map[int64]itunes.Album{11: cryPretty(map[int64]bool{101: false, 102: false})}}
			s, _, probe := setupAppleScanner(t, apple)
			appleOn := false
			s.AppleLookupsEnabled = func() bool { return appleOn }
			first := writePurchase(t, probe, filepath.Join(dir, "01.m4a"), itunes.CatalogIDs{Track: 101, Album: 11}, cryPrettyTags("Cry Pretty", "1/13"))
			other := cryPrettyTags("Ghosts on the Stereo", "2/13")
			other.AlbumArtist = "Carrie Underwood & Friends"
			writePurchase(t, probe, filepath.Join(dir, "02.m4a"), itunes.CatalogIDs{Track: 102, Album: 11}, other)
			s.scan(dir)

			// The first album holds the collection, is fixed, and loses its
			// only file.
			var holder, incoming int64
			err := s.tx.DB.QueryRow(`SELECT MIN(id), MAX(id) FROM albums`).Scan(&holder, &incoming)
			must.NoErr(t, err)
			_, err = s.tx.DB.Exec(`UPDATE albums SET match_locked='musicbrainz', apple_id=11 WHERE id=?`, holder)
			must.NoErr(t, err)
			if tc.incomingFixed {
				_, err = s.tx.DB.Exec(`UPDATE albums SET match_locked='musicbrainz' WHERE id=?`, incoming)
				must.NoErr(t, err)
			}
			err = os.Remove(first)
			must.NoErr(t, err)

			appleOn = true
			s.scan(dir)

			var id, appleID int64
			var lock sql.NullString
			err = s.tx.DB.QueryRow(`SELECT id, apple_id, match_locked FROM albums`).Scan(&id, &appleID, &lock)
			must.NoErr(t, err, "want one album left")
			want := incoming
			if tc.wantHolder {
				want = holder
			}
			if id != want || appleID != 11 || lock.String != musicProviderMusicBrainz {
				t.Fatalf("album %d apple %d lock %v, want the fixed album %d holding the collection", id, appleID, lock, want)
			}
		})
	}
}

// A run of changes that only deletes a track still hands the worker the
// album an Apple merge moved the rest of that track's album into.
func TestAppleMergeInADeletionRunHandsTheOwnerToTheWorker(t *testing.T) {
	dir := t.TempDir()
	apple := &appleStub{albums: map[int64]itunes.Album{11: cryPretty(map[int64]bool{101: false, 102: false, 103: false})}}
	s, _, probe := setupAppleScanner(t, apple)
	s.CurrentMusicDirectory = func() sql.NullString { return sql.NullString{String: dir, Valid: true} }
	appleOn := false
	s.AppleLookupsEnabled = func() bool { return appleOn }
	// The album's files sit in two folders; another album holds the
	// collection.
	gone := writePurchase(t, probe, filepath.Join(dir, "One", "01.m4a"), itunes.CatalogIDs{Track: 101, Album: 11}, cryPrettyTags("Cry Pretty", "1/13"))
	writePurchase(t, probe, filepath.Join(dir, "Two", "02.m4a"), itunes.CatalogIDs{Track: 102, Album: 11}, cryPrettyTags("Cry Pretty", "2/13"))
	other := cryPrettyTags("Ghosts on the Stereo", "3/13")
	other.AlbumArtist = "Carrie Underwood & Friends"
	writePurchase(t, probe, filepath.Join(dir, "Three", "03.m4a"), itunes.CatalogIDs{Track: 103, Album: 11}, other)
	s.scan(dir)
	var owner int64
	err := s.tx.DB.QueryRow(`SELECT id FROM albums WHERE musician='Carrie Underwood & Friends'`).Scan(&owner)
	must.NoErr(t, err)
	_, err = s.tx.DB.Exec(`UPDATE albums SET apple_id=11 WHERE id=?`, owner)
	must.NoErr(t, err)
	requests := recordLookups(t, s)
	s.RequestLookups()
	requests()

	appleOn = true
	err = os.Remove(gone)
	must.NoErr(t, err)
	result := s.StartChanges(scanner.Changes{Paths: []string{"One/01.m4a"}})
	if result.Status != scanner.StartStarted {
		t.Fatalf("start = %+v", result)
	}
	got := requests()
	if albums := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM albums WHERE id<>? AND EXISTS(SELECT 1 FROM tracks WHERE album_id=albums.id)", owner); albums != 0 {
		t.Fatalf("%d other albums with tracks, want the album merged into the owner", albums)
	}
	if len(got) != 1 || !got[0].albums[owner] {
		t.Fatalf("lookups = %+v, want the owner %d handed to the worker", got, owner)
	}
}

func TestAppleAlbumPairsAcrossItsCollections(t *testing.T) {
	dir := t.TempDir()
	single := itunes.Album{ID: 12, Name: "Cry Pretty - Single", ArtistName: "Carrie Underwood", TrackCount: 1, Tracks: map[int64]itunes.Track{201: {Explicit: true}}}
	apple := &appleStub{albums: map[int64]itunes.Album{11: cryPretty(map[int64]bool{101: false, 102: false}), 12: single}}
	s, _, probe := setupAppleScanner(t, apple)
	writePurchase(t, probe, filepath.Join(dir, "01.m4a"), itunes.CatalogIDs{Track: 101, Album: 11}, cryPrettyTags("Cry Pretty", "1/13"))
	writePurchase(t, probe, filepath.Join(dir, "02.m4a"), itunes.CatalogIDs{Track: 102, Album: 11}, cryPrettyTags("Ghosts on the Stereo", "2/13"))
	fromSingle := writePurchase(t, probe, filepath.Join(dir, "03.m4a"), itunes.CatalogIDs{Track: 201, Album: 12}, cryPrettyTags("Cry Pretty (Single)", "1/1"))

	s.scan(dir)

	album := appleAlbumFor(t, s, "Cry Pretty")
	if album.appleID.Int64 != 11 || album.albumType.String != "album" || album.totalTracks.Int64 != 13 {
		t.Fatalf("album = %+v, want the collection most files carry", album)
	}
	assertApplePaired(t, appleTrackFor(t, s, fromSingle), 201, true)
	if len(apple.lookups) != 1 || len(apple.lookups[0]) != 2 {
		t.Fatalf("Apple lookups = %v, want both collections in one request", apple.lookups)
	}
}

func TestAppleMergePairsPendingTracksAcrossOwnerCollections(t *testing.T) {
	dir := t.TempDir()
	single := itunes.Album{ID: 12, Tracks: map[int64]itunes.Track{201: {Explicit: true}}}
	apple := &appleStub{albums: map[int64]itunes.Album{11: cryPretty(map[int64]bool{101: false, 102: true}), 12: single}}
	s, _, probe := setupAppleScanner(t, apple)
	olderTags := cryPrettyTags("Ghosts on the Stereo", "2/13")
	olderTags.Album = "Old album tags"
	older := writePurchase(t, probe, filepath.Join(dir, "01.m4a"), itunes.CatalogIDs{}, olderTags)
	original := writePurchase(t, probe, filepath.Join(dir, "02.m4a"), itunes.CatalogIDs{Track: 101, Album: 11}, cryPrettyTags("Cry Pretty", "1/13"))
	s.scan(dir)

	var olderID, ownerID int64
	err := s.tx.DB.QueryRow("SELECT id FROM albums WHERE title = ?", olderTags.Album).Scan(&olderID)
	must.NoErr(t, err)
	err = s.tx.DB.QueryRow("SELECT id FROM albums WHERE apple_id = 11").Scan(&ownerID)
	must.NoErr(t, err)
	if olderID >= ownerID {
		t.Fatalf("older album %d must precede owner %d", olderID, ownerID)
	}

	// Retagging makes the older album an Apple candidate before the owner,
	// which now also has an unpaired purchase from a different collection.
	writePurchase(t, probe, older, itunes.CatalogIDs{Track: 102, Album: 11}, olderTags)
	added := writePurchase(t, probe, filepath.Join(dir, "03.m4a"), itunes.CatalogIDs{Track: 201, Album: 12}, cryPrettyTags("Cry Pretty (Single)", "1/1"))
	s.scan(dir)

	albums := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM albums")
	owners := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM albums WHERE id = ? AND apple_id = 11", ownerID)
	if albums != 1 || owners != 1 {
		t.Fatal("merge did not retain the existing Apple owner")
	}
	tracks := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM tracks WHERE album_id = ?", ownerID)
	if tracks != 3 {
		t.Fatal("surviving album does not own all three tracks")
	}
	assertApplePaired(t, appleTrackFor(t, s, original), 101, false)
	assertApplePaired(t, appleTrackFor(t, s, older), 102, true)
	assertApplePaired(t, appleTrackFor(t, s, added), 201, true)
	lookupsMatch := slices.EqualFunc(apple.lookups, [][]int64{{11}, {11, 12}}, slices.Equal)
	if !lookupsMatch {
		t.Fatalf("Apple lookups = %v, want each collection once per scan", apple.lookups)
	}

	s.scan(dir)
	assertApplePaired(t, appleTrackFor(t, s, original), 101, false)
	assertApplePaired(t, appleTrackFor(t, s, older), 102, true)
	assertApplePaired(t, appleTrackFor(t, s, added), 201, true)
	status := s.Status()
	if status.Unchanged != 3 || len(apple.lookups) != 2 {
		t.Fatalf("unchanged=%d lookups=%v, want preserved pairings without another lookup", status.Unchanged, apple.lookups)
	}
}

// seedAppleMerge puts pending collection-11 albums before an existing owner
// with a pending collection-12 track. ownerID=101 puts it on the next page.
func seedAppleMerge(t *testing.T, s *Scanner, ownerID int64) {
	t.Helper()
	_, err := s.tx.DB.Exec(`
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < ?)
		INSERT INTO albums(id, title, sort_title) SELECT i, 'Album ' || i, 'Album ' || i FROM n;
		UPDATE albums SET apple_id = 11 WHERE id = ?;
		INSERT INTO music_provider_matches(entity_type, entity_id, provider, status)
		VALUES ('album', ?, 'apple', 'matched');
		INSERT INTO tracks(title, sort_title, file_path, file_name, container, mime_type, codec, size, track_index, duration, disc, channels, channel_layout, bit_rate, profile, album_id)
		SELECT 'Track', 'Track', '/music/' || id || '.m4a', id || '.m4a', 'm4a', 'audio/mp4', 'aac', 1, 1, 1, 1, '2', 'stereo', 1, 'LC', id FROM albums;
		INSERT INTO music_track_metadata(track_id, album_sort, apple_track_id, apple_album_id)
		SELECT id, '', CASE WHEN album_id = ? THEN 201 ELSE 101 END,
		CASE WHEN album_id = ? THEN 12 ELSE 11 END FROM tracks;`, ownerID, ownerID, ownerID, ownerID, ownerID)
	must.NoErr(t, err)
}

func TestAppleMergeDistinguishesUnansweredAndUnlistedOwnerCollection(t *testing.T) {
	for _, answered := range []bool{false, true} {
		name := "unanswered"
		if answered {
			name = "confirmed unlisted"
		}
		t.Run(name, func(t *testing.T) {
			s := setupMusicScanner(t)
			seedAppleMerge(t, s, 2)
			collection := cryPretty(map[int64]bool{101: false})
			answers := map[int64]*itunes.Album{11: &collection}
			if answered {
				answers[12] = nil
			}
			scan := newMusicScanContext(nil)
			err := s.settleAppleAlbum(context.Background(), scan, appleAlbum{id: 1, collections: []int64{11}, majority: true}, answers)
			must.NoErr(t, err)
			albums := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM albums")
			tracks := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM tracks WHERE album_id = 2")
			if albums != 1 || tracks != 2 {
				t.Fatal("valid merge was not committed")
			}
			if !answered {
				outcomes := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM music_provider_matches WHERE entity_type = 'track'")
				if outcomes != 0 {
					t.Fatal("unanswered owner collection persisted premature track outcomes")
				}
				answers[12] = &itunes.Album{ID: 12, Tracks: map[int64]itunes.Track{201: {Explicit: true}}}
				err = s.settleAppleAlbum(context.Background(), scan, appleAlbum{id: 2, matched: 11, collections: []int64{11, 12}}, answers)
				must.NoErr(t, err)
				assertApplePaired(t, appleTrackFor(t, s, "/music/2.m4a"), 201, true)
			} else {
				track := appleTrackFor(t, s, "/music/2.m4a")
				if track.appleID.Valid || track.provider.String != musicProviderApple || track.status.String != musicStatusUnmatched || track.reason.String != musicAppleReasonNotListed {
					t.Fatalf("track = %+v, want confirmed not_listed", track)
				}
			}
			assertApplePaired(t, appleTrackFor(t, s, "/music/1.m4a"), 101, false)
		})
	}
}

// An administrator can delete an unmatched candidate between reading the
// page and reading its collections; the delete cascades to its tracks, so it
// arrives with none. It is skipped, not indexed: a panic there would end the
// server, since scans run without recovery.
func TestAppleSkipsCandidateDeletedAfterListing(t *testing.T) {
	s := setupMusicScanner(t)
	scan := newMusicScanContext(nil)
	err := s.settleAppleAlbum(context.Background(), scan, appleAlbum{id: 99}, map[int64]*itunes.Album{})
	must.NoErr(t, err)
	outcomes := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM music_provider_matches")
	if outcomes != 0 {
		t.Fatalf("deleted candidate recorded %d outcomes", outcomes)
	}
}

// An administrator can delete an album while the pass waits on Apple, after
// its collections were read. Its settle skips it, listed or not, records
// nothing for it, and the scan goes on to settle the rest of the page.
func TestAppleSkipsAlbumDeletedDuringLookup(t *testing.T) {
	for _, listed := range []bool{true, false} {
		name := "unlisted collection"
		if listed {
			name = "listed collection"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			apple := &appleStub{albums: map[int64]itunes.Album{}}
			collection := int64(44)
			if listed {
				collection = 11
				apple.albums[11] = cryPretty(map[int64]bool{101: false})
			}
			s, _, probe := setupAppleScanner(t, apple)
			writePurchase(t, probe, filepath.Join(dir, "cry", "01.m4a"), itunes.CatalogIDs{Track: 101, Album: collection}, cryPrettyTags("Cry Pretty", "1/13"))
			writePurchase(t, probe, filepath.Join(dir, "other", "01.m4a"), itunes.CatalogIDs{Track: 201, Album: 22}, albumTags("Opening Song", "1"))
			apple.onLookup = func() {
				_, err := s.tx.DB.Exec(`DELETE FROM albums WHERE title = 'Cry Pretty'`)
				if err != nil {
					t.Error(err)
				}
			}

			scanAndLookUp(t, s, dir)

			status := s.Status()
			if status.State != scanner.StateCompleted {
				t.Fatalf("scan state = %s, want completed", status.State)
			}
			assertEnrichmentComplete(t, status)
			if status.Enriched != 0 || status.EnrichmentUnmatched != 1 {
				t.Fatalf("tallies matched=%d unmatched=%d, want only the remaining album counted", status.Enriched, status.EnrichmentUnmatched)
			}
			outcomes := albumOutcomes(t, s, "Test Album")
			if !slices.Contains(outcomes, "apple:unmatched:not_listed") {
				t.Fatalf("remaining album outcomes = %v, want Apple's not_listed", outcomes)
			}
			orphans := scannertest.CountRows(t, s.tx.DB, `SELECT count(*) FROM music_provider_matches m
				WHERE (m.entity_type = 'album' AND NOT EXISTS(SELECT 1 FROM albums a WHERE a.id = m.entity_id))
				OR (m.entity_type = 'track' AND NOT EXISTS(SELECT 1 FROM tracks t WHERE t.id = m.entity_id))`)
			if orphans != 0 {
				t.Fatalf("deleted album left %d outcomes", orphans)
			}
		})
	}
}

func TestAppleMergeDefersPairingUntilOwnerPageIsAnswered(t *testing.T) {
	for _, failOwnerLookup := range []bool{false, true} {
		name := "later page"
		if failOwnerLookup {
			name = "next scan after failed owner lookup"
		}
		t.Run(name, func(t *testing.T) {
			s := setupMusicScanner(t)
			seedAppleMerge(t, s, 101)
			apple := &appleStub{albums: map[int64]itunes.Album{
				11: cryPretty(map[int64]bool{101: false}),
				12: {ID: 12, Tracks: map[int64]itunes.Track{201: {Explicit: true}}},
			}}
			s.Apple = apple
			apple.onLookup = func() {
				if len(apple.lookups) != 2 {
					return
				}
				albums := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM albums")
				tracks := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM tracks WHERE album_id = 101")
				if albums != 1 || tracks != 101 {
					t.Fatal("first page did not commit merges into the owner outside its page")
				}
				outcomes := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM music_provider_matches WHERE entity_type = 'track'")
				if outcomes != 0 {
					t.Fatal("tracks received outcomes before the owner's collection was answered")
				}
				if failOwnerLookup {
					apple.err = errors.New("service unavailable")
				}
			}
			scan := newMusicScanContext(nil)
			scan.appleEnabled = true
			report := newScanReport(Status{})
			report.scan = scan
			err := s.enrichFromApple(context.Background(), scan, report)
			must.NoErr(t, err)
			lookupsMatch := slices.EqualFunc(apple.lookups, [][]int64{{11}, {12}}, slices.Equal)
			if !lookupsMatch {
				t.Fatalf("Apple lookups = %v, want deduplicated lookups across pages", apple.lookups)
			}
			if failOwnerLookup {
				outcomes := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM music_provider_matches WHERE entity_type = 'track'")
				if outcomes != 0 {
					t.Fatal("failed owner lookup persisted track outcomes")
				}
				apple.err = nil
				scan = newMusicScanContext(nil)
				scan.appleEnabled = true
				report = newScanReport(Status{})
				report.scan = scan
				err = s.enrichFromApple(context.Background(), scan, report)
				must.NoErr(t, err)
				lookupsMatch = slices.EqualFunc(apple.lookups, [][]int64{{11}, {12}, {11, 12}}, slices.Equal)
				if !lookupsMatch {
					t.Fatalf("Apple lookups = %v, want both collections retried next scan", apple.lookups)
				}
			}
			assertApplePaired(t, appleTrackFor(t, s, "/music/1.m4a"), 101, false)
			assertApplePaired(t, appleTrackFor(t, s, "/music/101.m4a"), 201, true)
			paired := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM music_provider_matches WHERE entity_type = 'track' AND provider = 'apple' AND status = 'matched'")
			if paired != 101 {
				t.Fatal("not all deferred tracks paired after the owner lookup succeeded")
			}
		})
	}
}

func TestShutdownDuringAppleLookup(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	apple := &appleStub{albums: map[int64]itunes.Album{11: cryPretty(map[int64]bool{101: false})}, onLookup: cancel}
	s, _, probe := setupAppleScanner(t, apple)
	s.ScanContext = ctx
	writePurchase(t, probe, filepath.Join(dir, "01.m4a"), itunes.CatalogIDs{Track: 101, Album: 11}, cryPrettyTags("Cry Pretty", "1/13"))

	s.scan(dir)

	if len(apple.lookups) != 1 || s.Status().State != scanner.StateCanceled {
		t.Fatalf("lookups=%d state=%s, want a cancelled run after one lookup", len(apple.lookups), s.Status().State)
	}
	if scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM music_provider_matches WHERE provider = 'apple'") != 0 {
		t.Fatal("a cancelled lookup recorded Apple outcomes")
	}
}

// The pass may have merged a touched album away before it panicked, so the
// touched albums no longer say what the worker has to read.
func TestAppleLookupPanicInAChangesRunResumesTheWorkerWithEveryAlbum(t *testing.T) {
	dir := t.TempDir()
	apple := &appleStub{onLookup: func() { panic("lookup exploded") }}
	s, _, probe := setupAppleScanner(t, apple)
	writePurchase(t, probe, filepath.Join(dir, "01.m4a"), itunes.CatalogIDs{Track: 101, Album: 11}, cryPrettyTags("Cry Pretty", "1/13"))
	requests := recordLookups(t, s)

	s.scanChanges(dir, scanner.Changes{Paths: []string{"01.m4a"}})

	must.Eq(t, "state", s.Status().State, scanner.StateFailed)
	must.Eq(t, "Apple lookups", len(apple.lookups), 1)
	got := requests()
	if len(got) != 1 || !got[0].full {
		t.Fatalf("lookups = %+v, want one full pass", got)
	}
}
