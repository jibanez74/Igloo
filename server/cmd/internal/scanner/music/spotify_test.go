package music

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/scannertest"
	spotifyapi "igloo/cmd/internal/spotify"
)

// fakeSpotify answers the Spotify stages from maps and records every request.
type fakeSpotify struct {
	mu sync.Mutex
	// searches answers album searches by title, whatever the artist; byID
	// answers album lookups, an absent id being a 404; artists answers artist
	// searches by lowercased name, an absent name being a definitive miss.
	searches map[string][]spotifyapi.SimpleAlbum
	byID     map[spotifyapi.ID]*spotifyapi.FullAlbum
	artists  map[string]*spotifyapi.FullArtist
	// artistsByID answers artist lookups by id, an absent id being a 404.
	artistsByID map[spotifyapi.ID]*spotifyapi.FullArtist
	// byArtist answers a field search by "title | artist" ahead of searches;
	// plain answers plain-text searches by query.
	byArtist map[string][]spotifyapi.SimpleAlbum
	plain    map[string][]spotifyapi.SimpleAlbum
	// err, when set, answers every request; onRequest runs before each.
	err       error
	onRequest func()
	calls     []string
}

func newFakeSpotify() *fakeSpotify {
	return &fakeSpotify{
		searches: map[string][]spotifyapi.SimpleAlbum{}, byID: map[spotifyapi.ID]*spotifyapi.FullAlbum{}, artists: map[string]*spotifyapi.FullArtist{},
		byArtist: map[string][]spotifyapi.SimpleAlbum{}, plain: map[string][]spotifyapi.SimpleAlbum{},
		artistsByID: map[spotifyapi.ID]*spotifyapi.FullArtist{},
	}
}

// add lists album under its title and its id.
func (f *fakeSpotify) add(album *spotifyapi.FullAlbum) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searches[album.Name] = append(f.searches[album.Name], album.SimpleAlbum)
	f.byID[album.ID] = album
}

func (f *fakeSpotify) record(call string) error {
	f.mu.Lock()
	hook := f.onRequest
	f.calls = append(f.calls, call)
	err := f.err
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	return err
}

func (f *fakeSpotify) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeSpotify) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

func (f *fakeSpotify) SearchAlbumsByArtist(_ context.Context, title, artist string) ([]spotifyapi.SimpleAlbum, error) {
	err := f.record("search " + title + " | " + artist)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	albums, keyed := f.byArtist[title+" | "+artist]
	if keyed {
		return slices.Clone(albums), nil
	}
	return slices.Clone(f.searches[title]), nil
}

func (f *fakeSpotify) SearchAlbums(_ context.Context, query string) ([]spotifyapi.SimpleAlbum, error) {
	err := f.record("plain " + query)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.plain[query]), nil
}

func (f *fakeSpotify) GetAlbum(_ context.Context, id spotifyapi.ID) (*spotifyapi.FullAlbum, error) {
	err := f.record("album " + id.String())
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	album, ok := f.byID[id]
	if !ok {
		return nil, &spotifyapi.StatusError{StatusCode: http.StatusNotFound, Message: "non existing id"}
	}
	return album, nil
}

func (f *fakeSpotify) SearchArtistByName(_ context.Context, name string) (*spotifyapi.FullArtist, error) {
	err := f.record("artist " + name)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	artist, ok := f.artists[strings.ToLower(name)]
	if !ok {
		return nil, &spotifyapi.MatchError{Info: spotifyapi.MatchDebugInfo{Reason: spotifyapi.MatchReasonNoResults}}
	}
	return artist, nil
}

func (f *fakeSpotify) GetArtist(_ context.Context, id spotifyapi.ID) (*spotifyapi.FullArtist, error) {
	err := f.record("artist id " + id.String())
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	artist, ok := f.artistsByID[id]
	if !ok {
		return nil, &spotifyapi.StatusError{StatusCode: http.StatusNotFound, Message: "non existing id"}
	}
	return artist, nil
}

// albumRequests are the requests about albums, the artist searches left out.
func (f *fakeSpotify) albumRequests() []string {
	var albums []string
	for _, call := range f.requests() {
		if !strings.HasPrefix(call, "artist ") {
			albums = append(albums, call)
		}
	}
	return albums
}

type spotifyFixture struct {
	*mbFixture
	spotify *fakeSpotify
	// credentials are the ones each client was built with.
	credentials []string
}

// newSpotifyFixture turns the keyless stages off, so the Spotify stages are
// the only ones that look anything up.
func newSpotifyFixture(t *testing.T) *spotifyFixture {
	t.Helper()
	f := &spotifyFixture{mbFixture: newMBFixture(t), spotify: newFakeSpotify()}
	f.settings = LookupSettings{SpotifyClientID: "client-id", SpotifyClientSecret: "client-secret"}
	f.s.spotify = func(clientID, clientSecret string) SpotifyService {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.credentials = append(f.credentials, clientID+":"+clientSecret)
		return f.spotify
	}
	return f
}

// song writes one track of Test Album by Test Artist at rel.
func (f *spotifyFixture) song(t *testing.T, rel, title, track string) string {
	t.Helper()
	path := filepath.Join(f.musicDir, filepath.FromSlash(rel))
	scannertest.WriteFile(t, path, "audio "+rel)
	f.probes[path] = testMusicMetadataWithTags(albumTags(title, track))
	return path
}

func spotifyTrack(id, name string, disc, number, durationMs int, explicit bool) spotifyapi.SimpleTrack {
	return spotifyapi.SimpleTrack{ID: spotifyapi.ID(id), Name: name, DiscNumber: spotifyapi.Numeric(disc), TrackNumber: spotifyapi.Numeric(number), Duration: spotifyapi.Numeric(durationMs), Explicit: explicit}
}

// testAlbum is Test Album by Test Artist on Spotify, holding tracks.
func testAlbum(tracks ...spotifyapi.SimpleTrack) *spotifyapi.FullAlbum {
	return &spotifyapi.FullAlbum{
		SimpleAlbum: spotifyapi.SimpleAlbum{
			ID: "album", Name: "Test Album", AlbumType: "album", TotalTracks: spotifyapi.Numeric(len(tracks)),
			Artists:     []spotifyapi.SimpleArtist{{ID: "artist", Name: "Test Artist"}},
			Images:      []spotifyapi.Image{{URL: "https://i.scdn.co/image/album"}},
			ReleaseDate: "2011-09-16", ReleaseDatePrecision: "day",
		},
		Tracks: tracks,
	}
}

// albumTags are the tags every track of Test Album shares; the fixture's
// probed length is 180250 ms.
func albumTags(title, track string) ffprobe.FormatTags {
	return ffprobe.FormatTags{Title: title, Artist: "Test Artist", Album: "Test Album", Track: track}
}

type trackLinkRow struct {
	spotifyID  sql.NullString
	explicit   bool
	trackIndex int64
	status     sql.NullString
	reason     sql.NullString
	candidate  sql.NullString
	score      sql.NullInt64
}

func trackLinkFor(t *testing.T, s *Scanner, path string) trackLinkRow {
	t.Helper()
	var row trackLinkRow
	err := s.tx.DB.QueryRow(`
		SELECT t.spotify_id, t.explicit, t.track_index, m.status, m.reason, m.candidate, m.score
		FROM tracks t LEFT JOIN music_provider_matches m ON m.entity_type = 'track' AND m.entity_id = t.id AND m.provider = 'spotify'
		WHERE t.file_path = ?`, path).Scan(&row.spotifyID, &row.explicit, &row.trackIndex, &row.status, &row.reason, &row.candidate, &row.score)
	if err != nil {
		t.Fatalf("track link for %s: %v", path, err)
	}
	return row
}

func assertLinked(t *testing.T, row trackLinkRow, spotifyID string, explicit bool, trackIndex int64) {
	t.Helper()
	if row.spotifyID.String != spotifyID || row.explicit != explicit || row.trackIndex != trackIndex || row.status.String != musicStatusMatched {
		t.Fatalf("link = %+v, want %s explicit=%v index=%d matched", row, spotifyID, explicit, trackIndex)
	}
}

// spotifyAlbumRow is what a Spotify match stores on an album.
type spotifyAlbumRow struct {
	id                                       int64
	spotifyID, cover, albumType, releaseDate sql.NullString
	spotifyDate, spotifyCover                sql.NullString
	status, reason, candidate                sql.NullString
	totalTracks, score                       sql.NullInt64
}

func spotifyAlbumFor(t *testing.T, s *Scanner, title string) spotifyAlbumRow {
	t.Helper()
	var row spotifyAlbumRow
	err := s.tx.DB.QueryRow(`
		SELECT a.id, a.spotify_id, a.cover_source, a.album_type, a.release_date, md.spotify_date, md.spotify_cover,
			m.status, m.reason, m.candidate, a.total_tracks, m.score
		FROM albums a
		LEFT JOIN music_album_metadata md ON md.album_id = a.id
		LEFT JOIN music_provider_matches m ON m.entity_type = 'album' AND m.entity_id = a.id AND m.provider = 'spotify'
		WHERE a.title = ?`, title).Scan(&row.id, &row.spotifyID, &row.cover, &row.albumType, &row.releaseDate, &row.spotifyDate, &row.spotifyCover,
		&row.status, &row.reason, &row.candidate, &row.totalTracks, &row.score)
	if err != nil {
		t.Fatalf("album %s: %v", title, err)
	}
	return row
}

// The worker searches for an album neither Apple nor MusicBrainz matched,
// gives it the Spotify match's values, and pairs its tracks with Spotify's
// list: by position and title, by position and length, then by title alone.
// The track number stays the file's.
func TestSpotifyStageMatchesAnAlbumAndPairsItsTracks(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.add(testAlbum(
		spotifyTrack("t1", "Opening Song", 1, 1, 180250, true),
		spotifyTrack("t2", "Second Song", 1, 2, 181000, false),
		spotifyTrack("t3", "Third Song", 1, 3, 240000, false),
	))
	byPosition := f.song(t, "a/01.m4a", "Opening Song", "1/3")
	byLength := f.song(t, "a/02.m4a", "02 - Track 2", "2/3")
	byTitle := f.song(t, "a/03.m4a", "Third Song", "")

	f.scan(t)

	assertLinked(t, trackLinkFor(t, f.s, byPosition), "t1", true, 1)
	assertLinked(t, trackLinkFor(t, f.s, byLength), "t2", false, 2)
	assertLinked(t, trackLinkFor(t, f.s, byTitle), "t3", false, 0)
	album := spotifyAlbumFor(t, f.s, "Test Album")
	matched := album.spotifyID.String == "album" && album.status.String == musicStatusMatched && album.score.Valid &&
		album.cover.String == "https://i.scdn.co/image/album" && album.albumType.String == "album" && album.totalTracks.Int64 == 3 &&
		album.releaseDate.String == "2011-09-16" && album.spotifyDate.String == "2011-09-16"
	if !matched {
		t.Fatalf("album = %+v, want the Spotify match with its cover, type, count and date", album)
	}
	want := []string{"search Test Album | Test Artist", "album album"}
	if got := f.spotify.albumRequests(); !slices.Equal(got, want) {
		t.Fatalf("requests = %q, want %q", got, want)
	}
	if !slices.Equal(f.credentials, []string{"client-id:client-secret", "client-id:client-secret"}) {
		t.Fatalf("clients built with %q, want one per stage from the settings", f.credentials)
	}

	// A settled album asks nothing more.
	f.spotify.reset()
	f.scan(t)
	if got := f.spotify.albumRequests(); len(got) != 0 {
		t.Fatalf("requests after a settled pass = %q, want none", got)
	}
}

func TestSpotifyStageRecordsExtrasAsUnmatched(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.add(testAlbum(spotifyTrack("t1", "Opening Song", 1, 1, 180250, false)))
	f.song(t, "a/01.m4a", "Opening Song", "1")
	extra := f.song(t, "a/09.m4a", "Hidden Bonus Jam", "9")

	f.scan(t)

	row := trackLinkFor(t, f.s, extra)
	if row.spotifyID.Valid || row.status.String != musicStatusUnmatched || row.reason.String != spotifyapi.MatchReasonScoreBelowThreshold {
		t.Fatalf("extra track = %+v, want an unmatched score_below_threshold outcome", row)
	}
	if row.candidate.String != "Opening Song" || !row.score.Valid || row.score.Int64 >= 70 {
		t.Fatalf("extra track = %+v, want the nearest title recorded with its score", row)
	}
	// The outcome is final: a later pass fetches nothing.
	f.spotify.reset()
	f.scan(t)
	if got := f.spotify.albumRequests(); len(got) != 0 {
		t.Fatalf("requests = %q, want none", got)
	}
}

func TestSpotifyStageGivesEachSpotifyTrackToOneFile(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.add(testAlbum(
		spotifyTrack("t1", "Chan Chan", 1, 1, 180250, false),
		spotifyTrack("t2", "Second Song", 1, 2, 240000, false),
	))
	original := f.song(t, "a/01.m4a", "Chan Chan", "1")
	bonus := f.song(t, "a/03.m4a", "Chan Chan (Exclusivo)", "3")
	duplicate := f.song(t, "a/01 copy.m4a", "Chan Chan", "1")

	f.scan(t)

	assertLinked(t, trackLinkFor(t, f.s, original), "t1", false, 1)
	// A copy of the same file is the same recording and shares the track.
	assertLinked(t, trackLinkFor(t, f.s, duplicate), "t1", false, 1)
	row := trackLinkFor(t, f.s, bonus)
	if row.spotifyID.Valid || row.status.String != musicStatusUnmatched || row.reason.String != spotifyapi.MatchReasonTrackClaimed {
		t.Fatalf("bonus track = %+v, want an unmatched track_claimed outcome", row)
	}
	if row.candidate.String != "Chan Chan" || !row.score.Valid || row.score.Int64 < 70 {
		t.Fatalf("bonus track = %+v, want the track it lost recorded with its score", row)
	}
}

// A new match whose tracks contradict it is never stored.
func TestSpotifyStageRejectsAMatchItsTracksContradict(t *testing.T) {
	for _, tc := range []struct {
		name  string
		album *spotifyapi.FullAlbum
	}{
		{"a same-titled album holding none of the files", testAlbum(
			spotifyTrack("x1", "Malena", 1, 1, 240000, false),
			spotifyTrack("x2", "Negracha", 1, 2, 250000, true),
			spotifyTrack("x3", "Tus Ojos", 1, 3, 250000, true),
		)},
		// Its one track pairs, but a one-track release is not an edition of
		// a three-track album.
		{"the album's lead single", func() *spotifyapi.FullAlbum {
			single := testAlbum(spotifyTrack("t1", "Forget You", 1, 1, 180250, false))
			single.AlbumType = "single"
			return single
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSpotifyFixture(t)
			f.spotify.add(tc.album)
			var paths []string
			for i, title := range []string{"Forget You", "Nothin' On You", "California Gurls"} {
				paths = append(paths, f.song(t, fmt.Sprintf("a/%02d.m4a", i+1), title, fmt.Sprint(i+1)))
			}

			f.scan(t)

			album := spotifyAlbumFor(t, f.s, "Test Album")
			untouched := !album.spotifyID.Valid && !album.cover.Valid && !album.albumType.Valid && !album.totalTracks.Valid && !album.spotifyDate.Valid
			if !untouched || album.status.String != musicStatusUnmatched || album.reason.String != musicSpotifyReasonTracksDisagree {
				t.Fatalf("album = %+v, want nothing stored and an unmatched tracks_disagree outcome", album)
			}
			for _, path := range paths {
				link := trackLinkFor(t, f.s, path)
				if link.spotifyID.Valid || link.explicit || link.status.Valid {
					t.Fatalf("track %s = %+v, want no pairing and no outcome", path, link)
				}
			}
			f.spotify.reset()
			f.scan(t)
			if got := f.spotify.albumRequests(); len(got) != 0 {
				t.Fatalf("requests = %q, want the outcome final", got)
			}
		})
	}
}

// Files added to a matched album that its Spotify list does not hold drop
// the match, and everything it stored goes with it.
func TestSpotifyStageDropsAMatchItsNewTracksContradict(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.add(testAlbum(
		spotifyTrack("t1", "Opening Song", 1, 1, 180250, true),
		spotifyTrack("t2", "Second Song", 1, 2, 240000, false),
		spotifyTrack("t3", "Third Song", 1, 3, 240000, false),
	))
	first := f.song(t, "a/01.m4a", "Opening Song", "1")
	f.scan(t)
	assertLinked(t, trackLinkFor(t, f.s, first), "t1", true, 1)

	var added []string
	for i, title := range []string{"Malena", "Negracha", "Tus Ojos"} {
		added = append(added, f.song(t, fmt.Sprintf("a/%02d.m4a", i+4), title, fmt.Sprint(i+4)))
	}
	f.spotify.reset()
	f.scan(t)

	album := spotifyAlbumFor(t, f.s, "Test Album")
	cleared := !album.spotifyID.Valid && !album.cover.Valid && !album.albumType.Valid && !album.totalTracks.Valid &&
		!album.spotifyDate.Valid && !album.spotifyCover.Valid && !album.releaseDate.Valid
	if !cleared || album.status.String != musicStatusUnmatched || album.reason.String != musicSpotifyReasonTracksDisagree {
		t.Fatalf("album = %+v, want its Spotify values cleared and an unmatched tracks_disagree outcome", album)
	}
	for _, path := range append(added, first) {
		link := trackLinkFor(t, f.s, path)
		if link.spotifyID.Valid || link.explicit || link.status.Valid {
			t.Fatalf("track %s = %+v, want no pairing and no outcome", path, link)
		}
	}
	if got := f.spotify.albumRequests(); !slices.Equal(got, []string{"album album"}) {
		t.Fatalf("requests = %q, want one fetch of the matched album", got)
	}
}

// When the files that paired with an album's match are deleted, or retagged
// into another album by a run of changes, the stage judges the match again
// on the tracks left, and drops one they contradict.
func TestSpotifyStageDropsAMatchWhenItsPairedFilesLeave(t *testing.T) {
	for _, how := range []string{"deleted", "retagged"} {
		t.Run(how, func(t *testing.T) {
			f := newSpotifyFixture(t)
			f.spotify.add(testAlbum(
				spotifyTrack("t1", "Opening Song", 1, 1, 180250, false),
				spotifyTrack("t2", "Second Song", 1, 2, 240000, false),
				spotifyTrack("t3", "Third Song", 1, 3, 240000, false),
				spotifyTrack("t4", "Fourth Song", 1, 4, 240000, false),
			))
			var paired, rels []string
			for i, title := range []string{"Opening Song", "Second Song", "Third Song", "Malena", "Negracha", "Tus Ojos"} {
				rel := fmt.Sprintf("a/%02d.m4a", i+1)
				path := f.song(t, rel, title, fmt.Sprint(i+1))
				if i < 2 {
					paired, rels = append(paired, path), append(rels, rel)
				}
			}
			f.scan(t)
			if album := spotifyAlbumFor(t, f.s, "Test Album"); album.spotifyID.String != "album" {
				t.Fatalf("album = %+v, want the match half its files pair", album)
			}

			f.spotify.reset()
			if how == "deleted" {
				for _, path := range paired {
					err := os.Remove(path)
					if err != nil {
						t.Fatal(err)
					}
				}
				f.scan(t)
			} else {
				for i, path := range paired {
					scannertest.WriteFile(t, path, "retagged "+path)
					tags := albumTags(fmt.Sprintf("Song %d", i+1), fmt.Sprint(i+1))
					tags.Album = "Elsewhere"
					f.probes[path] = testMusicMetadataWithTags(tags)
				}
				result := f.s.StartChanges(scanner.Changes{Paths: rels})
				if result.Status != scanner.StartStarted {
					t.Fatalf("start = %+v", result)
				}
				f.wait(t)
			}

			album := spotifyAlbumFor(t, f.s, "Test Album")
			if album.spotifyID.Valid || album.cover.Valid || album.status.String != musicStatusUnmatched || album.reason.String != musicSpotifyReasonTracksDisagree {
				t.Fatalf("album = %+v, want the match and its values dropped as tracks_disagree", album)
			}
		})
	}
}

// Reopening an album for its match to be judged again clears its unmatched
// tracks' outcomes only: a failed one keeps its retry time.
func TestReopenSpotifyPairingKeepsFailedRetries(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.add(testAlbum(
		spotifyTrack("t1", "Opening Song", 1, 1, 180250, false),
		spotifyTrack("t2", "Second Song", 1, 2, 240000, false),
	))
	var paths []string
	for i, title := range []string{"Opening Song", "Second Song", "Malena", "Negracha"} {
		paths = append(paths, f.song(t, fmt.Sprintf("a/%02d.m4a", i+1), title, fmt.Sprint(i+1)))
	}
	f.scan(t)
	album := spotifyAlbumFor(t, f.s, "Test Album")
	if album.spotifyID.String != "album" {
		t.Fatalf("album = %+v", album)
	}
	// One paired file is gone from the pairing and one unpaired file's
	// lookup failed.
	_, err := f.s.tx.DB.Exec(`UPDATE tracks SET spotify_id=NULL WHERE file_path=?;
		UPDATE music_provider_matches SET status='failed', retry_after=4102444800
		WHERE provider='spotify' AND entity_type='track' AND entity_id=(SELECT id FROM tracks WHERE file_path=?)`, paths[0], paths[3])
	if err != nil {
		t.Fatal(err)
	}
	var albumID int64
	err = f.s.tx.DB.QueryRow(`SELECT id FROM albums WHERE title='Test Album'`).Scan(&albumID)
	if err != nil {
		t.Fatal(err)
	}
	err = f.s.queries.ReopenMusicAlbumSpotifyPairing(context.Background(), albumID)
	if err != nil {
		t.Fatal(err)
	}
	if link := trackLinkFor(t, f.s, paths[2]); link.status.Valid {
		t.Fatalf("unmatched track kept its outcome: %+v", link)
	}
	if link := trackLinkFor(t, f.s, paths[3]); link.status.String != musicStatusFailed {
		t.Fatalf("failed track = %+v, want its failed outcome kept", link)
	}
}

func TestSpotifyStageKeepsABiggerLocalEditionMatched(t *testing.T) {
	f := newSpotifyFixture(t)
	// The files are an anniversary edition holding the whole Spotify album
	// plus extras; few of them pair, but every Spotify track does.
	f.spotify.add(testAlbum(
		spotifyTrack("t1", "Opening Song", 1, 1, 180250, false),
		spotifyTrack("t2", "Vicenta", 1, 2, 180250, false),
		spotifyTrack("t3", "La Pluma", 1, 3, 180250, false),
	))
	for i, title := range []string{"Opening Song", "Vicenta", "La Pluma", "Mandinga", "Candela", "Orgullecida", "Chan Chan"} {
		f.song(t, fmt.Sprintf("a/%02d.m4a", i+1), title, fmt.Sprint(i+1))
	}

	f.scan(t)

	album := spotifyAlbumFor(t, f.s, "Test Album")
	if album.spotifyID.String != "album" || album.status.String != musicStatusMatched {
		t.Fatalf("album = %+v, want the match kept", album)
	}
	assertLinked(t, trackLinkFor(t, f.s, filepath.Join(f.musicDir, "a", "03.m4a")), "t3", false, 3)
}

// A file added to a matched album pairs after one fetch of its list, and a
// list Spotify no longer has settles the new file as unmatched.
func TestSpotifyStagePairsFilesAddedToAMatchedAlbum(t *testing.T) {
	f := newSpotifyFixture(t)
	album := testAlbum(
		spotifyTrack("t1", "Opening Song", 1, 1, 180250, false),
		spotifyTrack("t2", "Second Song", 1, 2, 180250, true),
	)
	f.spotify.add(album)
	f.song(t, "a/01.m4a", "Opening Song", "1/2")
	f.scan(t)

	second := f.song(t, "a/02.m4a", "Second Song", "2/2")
	f.spotify.reset()
	f.scan(t)
	assertLinked(t, trackLinkFor(t, f.s, second), "t2", true, 2)
	if got := f.spotify.albumRequests(); !slices.Equal(got, []string{"album album"}) {
		t.Fatalf("requests = %q, want one fetch and no search", got)
	}

	// A fetch that fails leaves the new file failed, fetched again only
	// once the wait its second failure starts has passed. A failure counts
	// once per run, which the run's start names to the millisecond, so the
	// clock moves on between the two.
	base, tick := scannertest.SettledNow(), time.Duration(0)
	f.s.now = func() time.Time {
		tick += time.Second
		return base.Add(tick)
	}
	f.spotify.err = errors.New("connection reset")
	third := f.song(t, "a/03.m4a", "Bonus", "3")
	for range 2 {
		f.scan(t)
	}
	if row := trackLinkFor(t, f.s, third); row.status.String != musicStatusFailed {
		t.Fatalf("new file after failed fetches = %+v, want failed", row)
	}
	f.spotify.reset()
	f.scan(t)
	if got := f.spotify.albumRequests(); len(got) != 0 {
		t.Fatalf("requests while the file waits = %q, want none", got)
	}
	f.spotify.err = nil
	_, err := f.s.tx.DB.Exec(`UPDATE music_provider_matches SET retry_after = NULL WHERE entity_type = 'track'`)
	if err != nil {
		t.Fatal(err)
	}

	// The album has since left Spotify: the fetch is a 404, which settles the
	// new files instead of leaving them to be fetched every pass, and keeps
	// the match, though most of its tracks now pair with nothing.
	delete(f.spotify.byID, album.ID)
	for i, title := range []string{"Malena", "Negracha"} {
		f.song(t, fmt.Sprintf("a/%02d.m4a", i+4), title, fmt.Sprint(i+4))
	}
	f.scan(t)
	row := trackLinkFor(t, f.s, third)
	if row.spotifyID.Valid || row.status.String != musicStatusUnmatched || row.reason.String != spotifyapi.MatchReasonNoResults {
		t.Fatalf("new file = %+v, want unmatched/no_results", row)
	}
	if spotifyAlbumFor(t, f.s, "Test Album").spotifyID.String != "album" {
		t.Fatal("the gone list dropped a match its tracks still agree with")
	}
	f.spotify.reset()
	f.scan(t)
	if got := f.spotify.albumRequests(); len(got) != 0 {
		t.Fatalf("requests = %q, want the gone album fetched once", got)
	}
}

// Spotify is only asked about albums neither Apple nor MusicBrainz matched,
// and, while MusicBrainz lookups run, only once MusicBrainz found no release.
func TestSpotifyStageLeavesAlbumsMatchedElsewhere(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.add(testAlbum(spotifyTrack("t1", "Opening Song", 1, 1, 180250, false)))
	f.song(t, "a/01.m4a", "Opening Song", "1")
	f.settings.SpotifyClientID = ""
	f.scan(t)
	f.settings.SpotifyClientID = "client-id"
	id := spotifyAlbumFor(t, f.s, "Test Album").id
	setMusicBrainz := func(status string) {
		t.Helper()
		_, err := f.s.tx.DB.Exec(`DELETE FROM music_provider_matches WHERE entity_type = 'album' AND provider = 'musicbrainz'`)
		if err != nil {
			t.Fatal(err)
		}
		candidate := sql.NullString{}
		if status == "stale" {
			status, candidate = musicStatusUnmatched, sql.NullString{String: "an-earlier-release", Valid: true}
		}
		if status != "" {
			_, err = f.s.tx.DB.Exec(`INSERT INTO music_provider_matches (entity_type, entity_id, provider, status, candidate) VALUES ('album', ?, 'musicbrainz', ?, ?)`, id, status, candidate)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, step := range []struct {
		name          string
		apple         bool
		musicBrainzOn bool
		mbStatus      string
		searched      bool
	}{
		{"matched on Apple", true, false, "", false},
		{"matched on MusicBrainz, now off", false, false, musicStatusMatched, false},
		{"MusicBrainz on, not answered yet", false, true, "", false},
		{"MusicBrainz on, failed", false, true, musicStatusFailed, false},
		{"MusicBrainz off, never asked", false, false, "", true},
		{"MusicBrainz on, no release", false, true, musicStatusUnmatched, true},
		// Its tags name a release now, which MusicBrainz has yet to answer for.
		{"MusicBrainz on, no release for an id the tags no longer name", false, true, "stale", false},
	} {
		t.Run(step.name, func(t *testing.T) {
			_, err := f.s.tx.DB.Exec(`DELETE FROM music_provider_matches WHERE entity_type IN ('album', 'track') AND provider = 'spotify'`)
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.s.tx.DB.Exec(`UPDATE albums SET spotify_id = NULL, apple_id = CASE WHEN ? THEN 11 END WHERE id = ?`, step.apple, id)
			if err != nil {
				t.Fatal(err)
			}
			setMusicBrainz(step.mbStatus)
			f.settings.Enabled = step.musicBrainzOn
			f.spotify.reset()
			err = f.s.spotifyAlbumStage(context.Background(), []int64{id})
			if err != nil {
				t.Fatal(err)
			}
			if searched := len(f.spotify.albumRequests()) > 0; searched != step.searched {
				t.Fatalf("searched = %v (%q), want %v", searched, f.spotify.albumRequests(), step.searched)
			}
		})
	}
}

// Two local albums of one Spotify album stay apart: the second records the
// match as claimed.
func TestSpotifyStageNeverMergesAlbums(t *testing.T) {
	f := newSpotifyFixture(t)
	album := testAlbum(spotifyTrack("t1", "Opening Song", 1, 1, 180250, false))
	f.spotify.add(album)
	f.song(t, "a/01.m4a", "Opening Song", "1")
	other := filepath.Join(f.musicDir, "b", "01.m4a")
	scannertest.WriteFile(t, other, "audio b")
	tags := albumTags("Opening Song", "1")
	tags.Album = "Test Album (Deluxe Edition)"
	f.probes[other] = testMusicMetadataWithTags(tags)

	f.scan(t)

	first, second := spotifyAlbumFor(t, f.s, "Test Album"), spotifyAlbumFor(t, f.s, tags.Album)
	if first.spotifyID.String != "album" || first.status.String != musicStatusMatched {
		t.Fatalf("first = %+v, want the match", first)
	}
	if second.spotifyID.Valid || second.status.String != musicStatusUnmatched || second.reason.String != spotifyReasonClaimed || second.candidate.String != "album" {
		t.Fatalf("second = %+v, want an unmatched claimed outcome naming the Spotify id", second)
	}
	if scannertest.CountRows(t, f.s.tx.DB, "SELECT count(*) FROM albums") != 2 {
		t.Fatal("the albums were merged")
	}

	// A settled claim is not asked again while the id is held, and is once
	// its holder lets go of it.
	f.spotify.reset()
	f.scan(t)
	if got := f.spotify.albumRequests(); len(got) != 0 {
		t.Fatalf("requests while the id is held = %q, want none", got)
	}
	_, err := f.s.tx.DB.Exec(`UPDATE albums SET spotify_id = NULL WHERE id = ?`, first.id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.s.tx.DB.Exec(`UPDATE music_provider_matches SET status = 'unmatched', reason = 'tracks_disagree' WHERE entity_type = 'album' AND entity_id = ? AND provider = 'spotify'`, first.id)
	if err != nil {
		t.Fatal(err)
	}
	f.scan(t)
	if got := spotifyAlbumFor(t, f.s, tags.Album).spotifyID.String; got != "album" {
		t.Fatalf("second album after the release = %q, want the released id", got)
	}
}

// An album no search agrees with is unmatched after searching by its artist,
// then by its title alone, then by plain text; a compilation skips the
// search by artist.
func TestSpotifyStageRecordsAMiss(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.searches["Test Album"] = []spotifyapi.SimpleAlbum{{ID: "other", Name: "Test Album", AlbumType: "album", Artists: []spotifyapi.SimpleArtist{{Name: "Someone Else"}}}}
	f.song(t, "a/01.m4a", "Opening Song", "1")
	compilation := filepath.Join(f.musicDir, "va", "01.m4a")
	scannertest.WriteFile(t, compilation, "audio va")
	vaTags := albumTags("Song", "1")
	vaTags.Album, vaTags.AlbumArtist = "Now 99 (Deluxe Edition)", "Various Artists"
	f.probes[compilation] = testMusicMetadataWithTags(vaTags)

	f.scan(t)

	album := spotifyAlbumFor(t, f.s, "Test Album")
	if album.spotifyID.Valid || album.status.String != musicStatusUnmatched || album.reason.String != spotifyReasonNoMatch {
		t.Fatalf("album = %+v, want an unmatched no_match outcome", album)
	}
	requests := f.spotify.albumRequests()
	slices.Sort(requests)
	want := []string{"plain Now 99", "plain Test Album Test Artist", "search Now 99 | ", "search Test Album | ", "search Test Album | Test Artist"}
	if !slices.Equal(requests, want) {
		t.Fatalf("requests = %q, want %q", requests, want)
	}
}

// A failed search is retried once its wait has passed; the stage stops at
// once on rejected credentials and records nothing for what it left.
func TestSpotifyStageFailures(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.add(testAlbum(spotifyTrack("t1", "Opening Song", 1, 1, 180250, false)))
	f.song(t, "a/01.m4a", "Opening Song", "1")
	f.spotify.err = errors.New("connection reset")

	f.scan(t)

	album := spotifyAlbumFor(t, f.s, "Test Album")
	if album.spotifyID.Valid || album.status.String != musicStatusFailed {
		t.Fatalf("album = %+v, want a failed outcome", album)
	}
	f.spotify.err = nil
	f.scan(t)
	if spotifyAlbumFor(t, f.s, "Test Album").spotifyID.String != "album" {
		t.Fatal("the next pass did not retry the failed album")
	}

	rejected := newSpotifyFixture(t)
	rejected.song(t, "a/01.m4a", "Opening Song", "1")
	rejected.song(t, "b/01.m4a", "Other Song", "1")
	rejected.spotify.err = &spotifyapi.TokenError{StatusCode: http.StatusBadRequest, Reason: "invalid_client"}
	rejected.scan(t)
	if got := rejected.spotify.requests(); len(got) != 2 {
		t.Fatalf("requests = %q, want one per stage before the breaker stopped it", got)
	}
	if scannertest.CountRows(t, rejected.s.tx.DB, "SELECT count(*) FROM music_provider_matches WHERE provider = 'spotify'") != 0 {
		t.Fatal("rejected credentials recorded outcomes")
	}
	if issues := rejected.s.Status().Issues; len(issues) != 0 {
		t.Fatalf("issues = %+v, want the scan's own report untouched", issues)
	}
}

// Without both credentials no client is built and nothing is asked.
func TestSpotifyStagesNeedCredentials(t *testing.T) {
	f := newSpotifyFixture(t)
	f.settings.SpotifyClientSecret = ""
	f.song(t, "a/01.m4a", "Opening Song", "1")

	f.scan(t)

	if len(f.credentials) != 0 || len(f.spotify.requests()) != 0 {
		t.Fatalf("clients=%q requests=%q, want none", f.credentials, f.spotify.requests())
	}
}

type spotifyArtistRow struct {
	spotifyID, thumbSource sql.NullString
	status, reason         sql.NullString
}

func spotifyArtistFor(t *testing.T, s *Scanner, name string) spotifyArtistRow {
	t.Helper()
	var row spotifyArtistRow
	err := s.tx.DB.QueryRow(`SELECT m.spotify_id, m.thumb_source, o.status, o.reason FROM musicians m
		LEFT JOIN music_provider_matches o ON o.entity_type = 'musician' AND o.entity_id = m.id AND o.provider = 'spotify'
		WHERE m.name = ?`, name).Scan(&row.spotifyID, &row.thumbSource, &row.status, &row.reason)
	if err != nil {
		t.Fatalf("artist %s: %v", name, err)
	}
	return row
}

func spotifyArtist(id, name, image string) *spotifyapi.FullArtist {
	return &spotifyapi.FullArtist{SimpleArtist: spotifyapi.SimpleArtist{ID: spotifyapi.ID(id), Name: name}, Images: []spotifyapi.Image{{URL: image}}}
}

// An artist with no photo from TheAudioDB or fanart.tv gets Spotify's; a
// photo TheAudioDB finds later wins over it.
func TestSpotifyArtistStageGivesAPhotoTheKeylessProvidersLack(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.artists["test artist"] = spotifyArtist("artist", "Test Artist", "https://i.scdn.co/image/artist")
	f.song(t, "a/01.m4a", "Opening Song", "1")

	f.scan(t)

	artist := spotifyArtistFor(t, f.s, "Test Artist")
	if artist.spotifyID.String != "artist" || artist.thumbSource.String != "https://i.scdn.co/image/artist" || artist.status.String != musicStatusMatched {
		t.Fatalf("artist = %+v, want the Spotify match and photo", artist)
	}
	f.spotify.reset()
	f.scan(t)
	if got := f.spotify.requests(); len(got) != 0 {
		t.Fatalf("requests after a match = %q, want none", got)
	}

	var id int64
	err := f.s.tx.DB.QueryRow(`SELECT id FROM musicians WHERE name = 'Test Artist'`).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	err = f.s.queries.SaveMusicianAudioDB(context.Background(), saveAudioDBThumb(id, "https://theaudiodb.com/artist.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	err = f.s.queries.ApplyMusicianArt(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got := spotifyArtistFor(t, f.s, "Test Artist").thumbSource.String; got != "https://theaudiodb.com/artist.jpg" {
		t.Fatalf("photo = %q, want TheAudioDB's to win", got)
	}
}

// An artist TheAudioDB has a photo for is not searched; a Spotify artist
// another local artist holds is recorded as claimed, and no artist merges.
func TestSpotifyArtistStageSkipsPhotosAndNeverMerges(t *testing.T) {
	f := newSpotifyFixture(t)
	shared := spotifyArtist("artist", "Test Artist", "https://i.scdn.co/image/artist")
	f.spotify.artists["test artist"] = shared
	f.spotify.artists["test artist (band)"] = shared
	f.spotify.artists["pictured"] = spotifyArtist("pictured", "Pictured", "https://i.scdn.co/image/pictured")
	for i, artist := range []string{"Test Artist", "Test Artist (Band)", "Pictured"} {
		path := filepath.Join(f.musicDir, fmt.Sprint(i), "01.m4a")
		scannertest.WriteFile(t, path, "audio "+artist)
		tags := albumTags("Song", "1")
		tags.Artist, tags.Album = artist, "Album "+artist
		f.probes[path] = testMusicMetadataWithTags(tags)
	}
	f.s.scan(f.musicDir)
	f.wait(t)

	first, second := spotifyArtistFor(t, f.s, "Test Artist"), spotifyArtistFor(t, f.s, "Test Artist (Band)")
	claimed := first.spotifyID.String == "artist" && !second.spotifyID.Valid && !second.thumbSource.Valid &&
		second.status.String == musicStatusUnmatched && second.reason.String == spotifyReasonClaimed
	if !claimed {
		t.Fatalf("artists = %+v and %+v, want the second recorded as claimed", first, second)
	}
	if scannertest.CountRows(t, f.s.tx.DB, "SELECT count(*) FROM musicians") != 3 {
		t.Fatal("the artists were merged")
	}

	// TheAudioDB's photo keeps an artist from Spotify.
	_, err := f.s.tx.DB.Exec(`DELETE FROM music_provider_matches WHERE entity_type = 'musician'`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.s.tx.DB.Exec(`UPDATE musicians SET spotify_id = NULL`)
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	err = f.s.tx.DB.QueryRow(`SELECT id FROM musicians WHERE name = 'Pictured'`).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	err = f.s.queries.SaveMusicianAudioDB(context.Background(), saveAudioDBThumb(id, "https://theaudiodb.com/pictured.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	f.spotify.reset()
	err = f.s.spotifyArtistStage(context.Background(), []int64{id})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.spotify.requests(); len(got) != 0 {
		t.Fatalf("requests = %q, want an artist with a photo left alone", got)
	}
}

// A cover the Cover Art Archive finds wins over the one the album's Spotify
// match gave it.
func TestSpotifyCoverGivesWayToTheCoverArtArchive(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.add(testAlbum(spotifyTrack("t1", "Opening Song", 1, 1, 180250, false)))
	f.song(t, "a/01.m4a", "Opening Song", "1")
	f.scan(t)
	album := spotifyAlbumFor(t, f.s, "Test Album")
	if album.cover.String != "https://i.scdn.co/image/album" {
		t.Fatalf("cover = %v, want Spotify's", album.cover)
	}
	ctx := context.Background()
	err := f.s.queries.SaveMusicAlbumCoverArt(ctx, saveCAACover(album.id, "https://coverartarchive.org/front"))
	if err != nil {
		t.Fatal(err)
	}
	err = applyAlbumValues(ctx, f.s.queries, album.id)
	if err != nil {
		t.Fatal(err)
	}
	if got := spotifyAlbumFor(t, f.s, "Test Album").cover.String; got != "https://coverartarchive.org/front" {
		t.Fatalf("cover = %q, want the archive's", got)
	}
}

func saveAudioDBThumb(musicianID int64, url string) database.SaveMusicianAudioDBParams {
	return database.SaveMusicianAudioDBParams{MusicianID: musicianID, Thumb: sql.NullString{String: url, Valid: true}}
}

func saveCAACover(albumID int64, url string) database.SaveMusicAlbumCoverArtParams {
	return database.SaveMusicAlbumCoverArtParams{AlbumID: albumID, CaaCover: sql.NullString{String: url, Valid: true}}
}

// An album Apple matched is Apple's: files added to it are never paired with
// a Spotify match it had before.
func TestSpotifyStageLeavesAnAppleMatchedAlbumsTracksAlone(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.add(testAlbum(
		spotifyTrack("t1", "Opening Song", 1, 1, 180250, false),
		spotifyTrack("t2", "Second Song", 1, 2, 180250, true),
	))
	f.song(t, "a/01.m4a", "Opening Song", "1")
	f.scan(t)
	_, err := f.s.tx.DB.Exec(`UPDATE albums SET apple_id = 11 WHERE spotify_id = 'album'`)
	if err != nil {
		t.Fatal(err)
	}
	second := f.song(t, "a/02.m4a", "Second Song", "2")
	f.spotify.reset()
	f.scan(t)
	if got := f.spotify.albumRequests(); len(got) != 0 {
		t.Fatalf("requests = %q, want none for an Apple-matched album", got)
	}
	if row := trackLinkFor(t, f.s, second); row.spotifyID.Valid || row.status.Valid {
		t.Fatalf("new file = %+v, want no Spotify pairing or outcome", row)
	}
}

// Clearing an album's Spotify pairings, or pairing a track Apple paired,
// leaves the explicit flag Apple gave alone.
func TestSpotifyPairingsKeepApplesExplicitFlag(t *testing.T) {
	s := setupMusicScanner(t)
	ctx := context.Background()
	_, err := s.tx.DB.Exec(`
		INSERT INTO albums(id, title, sort_title) VALUES (1, 'A', 'A');
		INSERT INTO tracks(id, title, sort_title, file_path, file_name, container, mime_type, codec, size, track_index, duration, disc, channels, channel_layout, bit_rate, profile, album_id, apple_id, spotify_id, explicit)
		VALUES (1, 'One', 'One', '/m/1.m4a', '1.m4a', 'm4a', 'audio/mp4', 'aac', 1, 1, 1, 1, '2', 'stereo', 1, 'LC', 1, 101, 'sp1', true),
		       (2, 'Two', 'Two', '/m/2.m4a', '2.m4a', 'm4a', 'audio/mp4', 'aac', 1, 2, 1, 1, '2', 'stereo', 1, 'LC', 1, NULL, 'sp2', true);`)
	if err != nil {
		t.Fatal(err)
	}
	err = s.queries.LinkMusicTrackSpotify(ctx, database.LinkMusicTrackSpotifyParams{SpotifyID: sql.NullString{String: "sp1b", Valid: true}, Explicit: false, ID: 1})
	if err != nil {
		t.Fatal(err)
	}
	err = s.queries.ClearMusicAlbumTrackLinks(ctx, sql.NullInt64{Int64: 1, Valid: true})
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]bool{1: true, 2: false} {
		var spotifyID sql.NullString
		var explicit bool
		err = s.tx.DB.QueryRow(`SELECT spotify_id, explicit FROM tracks WHERE id = ?`, id).Scan(&spotifyID, &explicit)
		if err != nil {
			t.Fatal(err)
		}
		if spotifyID.Valid || explicit != want {
			t.Fatalf("track %d = %v explicit %v, want no Spotify id and explicit %v", id, spotifyID, explicit, want)
		}
	}
}

// An Apple merge drops the pairings the redundant album's tracks made with
// its own Spotify match, which goes with it.
func TestAppleMergeDropsTheRedundantAlbumsSpotifyPairings(t *testing.T) {
	s := setupMusicScanner(t)
	ctx := context.Background()
	_, err := s.tx.DB.Exec(`
		INSERT INTO albums(id, title, sort_title, spotify_id) VALUES (1, 'Owner', 'Owner', 'sp-owner'), (2, 'Redundant', 'Redundant', 'sp-other');
		INSERT INTO tracks(id, title, sort_title, file_path, file_name, container, mime_type, codec, size, track_index, duration, disc, channels, channel_layout, bit_rate, profile, album_id, spotify_id, explicit)
		VALUES (1, 'One', 'One', '/m/1.m4a', '1.m4a', 'm4a', 'audio/mp4', 'aac', 1, 1, 1, 1, '2', 'stereo', 1, 'LC', 1, 't-owner', true),
		       (2, 'Two', 'Two', '/m/2.m4a', '2.m4a', 'm4a', 'audio/mp4', 'aac', 1, 1, 1, 1, '2', 'stereo', 1, 'LC', 2, 't-other', true);
		INSERT INTO music_provider_matches(entity_type, entity_id, provider, status) VALUES ('track', 1, 'spotify', 'matched'), ('track', 2, 'spotify', 'matched');`)
	if err != nil {
		t.Fatal(err)
	}
	err = s.tx.Run(ctx, func(q *database.Queries) error {
		return s.mergeMusicAlbum(ctx, q, newMusicScanContext(nil), 2, 1)
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var moved sql.NullString
	err = s.tx.DB.QueryRow(`SELECT spotify_id FROM tracks WHERE id = 2 AND album_id = 1`).Scan(&moved)
	if err != nil || moved.Valid {
		t.Fatalf("moved track spotify_id = %v (%v), want none", moved, err)
	}
	outcomes := scannertest.CountRows(t, s.tx.DB, `SELECT count(*) FROM music_provider_matches WHERE entity_type = 'track' AND provider = 'spotify'`)
	kept := scannertest.CountRows(t, s.tx.DB, `SELECT count(*) FROM tracks WHERE id = 1 AND spotify_id = 't-owner'`)
	if outcomes != 1 || kept != 1 {
		t.Fatalf("outcomes = %d, owner pairing kept = %d, want the owner's alone", outcomes, kept)
	}
}

// A multi-disc album counts every disc's tracks, so its whole edition beats
// one disc's worth.
func TestSpotifyStageCountsEveryDisc(t *testing.T) {
	f := newSpotifyFixture(t)
	var tracks []spotifyapi.SimpleTrack
	for disc := 1; disc <= 2; disc++ {
		for n := 1; n <= 2; n++ {
			title := fmt.Sprintf("Song %d-%d", disc, n)
			tracks = append(tracks, spotifyTrack(fmt.Sprintf("t%d%d", disc, n), title, disc, n, 180250, false))
			path := filepath.Join(f.musicDir, "a", fmt.Sprintf("%d-%02d.m4a", disc, n))
			scannertest.WriteFile(t, path, "audio "+title)
			tags := albumTags(title, fmt.Sprintf("%d/2", n))
			tags.Disc = fmt.Sprintf("%d/2", disc)
			f.probes[path] = testMusicMetadataWithTags(tags)
		}
	}
	standard := testAlbum(tracks[:2]...)
	standard.ID = "standard"
	deluxe := testAlbum(tracks...)
	deluxe.ID = "deluxe"
	f.spotify.add(standard)
	f.spotify.add(deluxe)

	f.scan(t)

	if got := spotifyAlbumFor(t, f.s, "Test Album").spotifyID.String; got != "deluxe" {
		t.Fatalf("matched %q, want the four-track edition", got)
	}
}

func TestNeedsSpotifyArtistWaitsForTheKeylessAnswer(t *testing.T) {
	const mbid = "11111111-1111-4111-8111-111111111111"
	now := scannertest.SettledNow()
	ns := func(value string) sql.NullString { return sql.NullString{String: value, Valid: value != ""} }
	for _, tc := range []struct {
		name                      string
		artist                    string
		uncredited                bool
		mbid, audioDB, adbFor     string
		fanart, fanartFor         string
		mbStatus, mbFor           string
		keylessOn, fanartOn, want bool
	}{
		{name: "keyless off", want: true},
		{name: "credited on no track", uncredited: true},
		{name: "Various Artists", artist: "Various Artists"},
		{name: "id, TheAudioDB not asked yet", mbid: mbid, keylessOn: true},
		{name: "id, TheAudioDB failed", mbid: mbid, audioDB: musicStatusFailed, adbFor: mbid, keylessOn: true, want: true},
		{name: "id, TheAudioDB failed for another id", mbid: mbid, audioDB: musicStatusFailed, adbFor: "another", keylessOn: true},
		{name: "id, TheAudioDB failed, fanart.tv not asked", mbid: mbid, audioDB: musicStatusFailed, adbFor: mbid, keylessOn: true, fanartOn: true, want: true},
		{name: "id, fanart.tv failed", mbid: mbid, audioDB: musicStatusMatched, adbFor: mbid, fanart: musicStatusFailed, fanartFor: mbid, keylessOn: true, fanartOn: true, want: true},
		{name: "id, TheAudioDB answered for another id", mbid: mbid, audioDB: musicStatusUnmatched, adbFor: "another", keylessOn: true},
		{name: "id, TheAudioDB has no photo", mbid: mbid, audioDB: musicStatusMatched, adbFor: mbid, keylessOn: true, want: true},
		{name: "id, fanart.tv not answered", mbid: mbid, audioDB: musicStatusMatched, adbFor: mbid, keylessOn: true, fanartOn: true},
		{name: "id, fanart.tv has no photo", mbid: mbid, audioDB: musicStatusMatched, adbFor: mbid, fanart: musicStatusUnmatched, fanartFor: mbid, keylessOn: true, fanartOn: true, want: true},
		{name: "no id, MusicBrainz not asked yet", keylessOn: true},
		{name: "no id, MusicBrainz search failed", mbStatus: musicStatusFailed, mbFor: "Band", keylessOn: true},
		{name: "no id, MusicBrainz found no artist", mbStatus: musicStatusUnmatched, mbFor: "Band", keylessOn: true, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			artist := tc.artist
			if artist == "" {
				artist = "Band"
			}
			row := database.GetMusicianLookupRow{
				Name: artist, Credited: !tc.uncredited, MusicbrainzID: ns(tc.mbid),
				AudiodbStatus: ns(tc.audioDB), AudiodbCandidate: ns(tc.adbFor),
				FanarttvStatus: ns(tc.fanart), FanarttvCandidate: ns(tc.fanartFor),
				MbStatus: ns(tc.mbStatus), MbCandidate: ns(tc.mbFor),
			}
			if got := needsSpotifyArtist(row, tc.keylessOn, tc.fanartOn, now); got != tc.want {
				t.Fatalf("needsSpotifyArtist = %v, want %v", got, tc.want)
			}
		})
	}
}

// An artist holding a Spotify id is fetched again by it when its outcome is
// gone or a failed fetch is due again, never while a settled one stands.
func TestNeedsSpotifyArtistRefetchesAHeldID(t *testing.T) {
	now := scannertest.SettledNow()
	past := sql.NullInt64{Int64: now.Add(-time.Minute).Unix(), Valid: true}
	future := sql.NullInt64{Int64: now.Add(time.Hour).Unix(), Valid: true}
	for _, tc := range []struct {
		name       string
		artist     string
		status     string
		retryAfter sql.NullInt64
		want       bool
	}{
		{name: "outcome gone", want: true},
		{name: "Various Artists fixed on Spotify, outcome gone", artist: "Various Artists", want: true},
		{name: "failed, retry due", status: musicStatusFailed, retryAfter: past, want: true},
		{name: "failed, retry not due", status: musicStatusFailed, retryAfter: future},
		{name: "matched", status: musicStatusMatched},
		{name: "unmatched", status: musicStatusUnmatched},
	} {
		t.Run(tc.name, func(t *testing.T) {
			artist := tc.artist
			if artist == "" {
				artist = "Band"
			}
			row := database.GetMusicianLookupRow{
				Name: artist, Credited: true, SpotifyID: sql.NullString{String: "artist", Valid: true},
				SpotifyStatus: sql.NullString{String: tc.status, Valid: tc.status != ""}, SpotifyRetryAfter: tc.retryAfter,
			}
			if got := needsSpotifyArtist(row, true, true, now); got != tc.want {
				t.Fatalf("needsSpotifyArtist = %v, want %v", got, tc.want)
			}
		})
	}
}

// An album its last track left keeps no claim on Spotify.
func TestSpotifyStageSkipsAnAlbumWithNoTracks(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.add(testAlbum(spotifyTrack("t1", "Opening Song", 1, 1, 180250, false)))
	_, err := f.s.tx.DB.Exec(`INSERT INTO albums (id, title, sort_title, musician) VALUES (7, 'Test Album', 'Test Album', 'Test Artist')`)
	if err != nil {
		t.Fatal(err)
	}
	err = f.s.spotifyAlbumStage(context.Background(), []int64{7})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.spotify.albumRequests(); len(got) != 0 {
		t.Fatalf("requests = %q, want none for an empty album", got)
	}
}

// A failed track's wait holds back only the fetch: with a list in hand the
// track pairs like any other, while a 404's empty list leaves it waiting and
// out of the tracks that judge the match. A paired track whose Spotify track
// the list no longer has pairs again.
func TestPairAlbumTracksAndWaitingTracks(t *testing.T) {
	now := scannertest.SettledNow()
	later := sql.NullInt64{Int64: now.Add(time.Hour).Unix(), Valid: true}
	failed := sql.NullString{String: musicStatusFailed, Valid: true}
	matched := sql.NullString{String: musicStatusMatched, Valid: true}
	rows := []database.MusicAlbumTracksToLinkRow{
		{ID: 1, Title: "A", Disc: 1, TrackIndex: 1, Duration: 1000, SpotifyID: sql.NullString{String: "x1", Valid: true}, Status: matched},
		{ID: 2, Title: "B", Disc: 1, TrackIndex: 2, Duration: 1000, Status: failed, RetryAfter: later},
		{ID: 3, Title: "Waiting", Disc: 1, TrackIndex: 3, Duration: 1000, Status: failed, RetryAfter: later},
		{ID: 4, Title: "C", Disc: 1, TrackIndex: 4, Duration: 1000},
	}
	tracks := []spotifyapi.SimpleTrack{spotifyTrack("x1", "A", 1, 1, 1000, false), spotifyTrack("x2", "B", 1, 2, 1000, false), spotifyTrack("x4", "C", 1, 4, 1000, false)}
	pairing := pairAlbumTracks(rows, tracks, false, now)
	if len(pairing.pending) != 3 || pairing.pairings[0].Track == nil || pairing.pairings[0].Track.ID != "x2" || pairing.contradicted {
		t.Fatalf("pending = %+v pairings = %+v contradicted = %v, want the waiting tracks paired from the list in hand", pairing.pending, pairing.pairings, pairing.contradicted)
	}

	pairing = pairAlbumTracks(rows, nil, true, now)
	if len(pairing.pending) != 1 || pairing.pending[0].ID != 4 {
		t.Fatalf("pending after a 404 = %+v, want only the new file", pairing.pending)
	}
	// An empty list Spotify did send is no 404: the paired track pairs again.
	pairing = pairAlbumTracks(rows, []spotifyapi.SimpleTrack{}, false, now)
	if len(pairing.pending) != 4 || pairing.pending[0].ID != 1 {
		t.Fatalf("pending after an empty list = %+v, want every track", pairing.pending)
	}

	tracks = []spotifyapi.SimpleTrack{spotifyTrack("y1", "A", 1, 1, 1000, false), spotifyTrack("x4", "C", 1, 4, 1000, false)}
	pairing = pairAlbumTracks(rows, tracks, false, now)
	if pairing.pending[0].ID != 1 || pairing.pairings[0].Track == nil || pairing.pairings[0].Track.ID != "y1" {
		t.Fatalf("pending = %+v pairings = %+v, want the re-listed track paired again", pairing.pending, pairing.pairings)
	}
}

// A live album prefers Spotify's live edition, which says so in its title.
func TestSpotifyStagePrefersTheLiveEditionForALiveAlbum(t *testing.T) {
	f := newSpotifyFixture(t)
	studio := testAlbum(spotifyTrack("s1", "Opening Song", 1, 1, 180250, false))
	studio.ID, studio.Name = "studio", "Demo"
	live := testAlbum(spotifyTrack("l1", "Opening Song", 1, 1, 180250, false))
	live.ID, live.Name = "live", "Demo (Live)"
	f.spotify.searches["Demo"] = []spotifyapi.SimpleAlbum{studio.SimpleAlbum, live.SimpleAlbum}
	f.spotify.byID[studio.ID], f.spotify.byID[live.ID] = studio, live
	path := filepath.Join(f.musicDir, "a", "01.m4a")
	scannertest.WriteFile(t, path, "audio a")
	tags := albumTags("Opening Song", "1")
	tags.Album = "Demo (Live)"
	f.probes[path] = testMusicMetadataWithTags(tags)

	f.scan(t)

	if got := spotifyAlbumFor(t, f.s, "Demo (Live)").spotifyID.String; got != "live" {
		t.Fatalf("matched %q, want the live edition", got)
	}
}

// The searches after the first one find what it missed: the field search by
// title alone, and the plain-text search, which finds a title the album field
// misses. A title that is all notes searches nothing.
func TestSpotifyStageFallsBackToLaterSearches(t *testing.T) {
	album := testAlbum(spotifyTrack("t1", "Opening Song", 1, 1, 180250, false))
	for _, tc := range []struct {
		name     string
		setup    func(*fakeSpotify)
		requests int
	}{
		{"by title alone", func(f *fakeSpotify) {
			f.byArtist["Test Album | Test Artist"] = nil
			f.searches["Test Album"] = []spotifyapi.SimpleAlbum{album.SimpleAlbum}
		}, 2},
		{"by plain text", func(f *fakeSpotify) {
			f.plain["Test Album Test Artist"] = []spotifyapi.SimpleAlbum{album.SimpleAlbum}
		}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSpotifyFixture(t)
			f.spotify.byID[album.ID] = album
			tc.setup(f.spotify)
			f.song(t, "a/01.m4a", "Opening Song", "1")

			f.scan(t)

			if got := spotifyAlbumFor(t, f.s, "Test Album").spotifyID.String; got != "album" {
				t.Fatalf("spotify_id = %q, want the album the later search found", got)
			}
			searches := 0
			for _, call := range f.spotify.albumRequests() {
				if !strings.HasPrefix(call, "album ") {
					searches++
				}
			}
			if searches != tc.requests {
				t.Fatalf("searches = %d (%q), want %d", searches, f.spotify.albumRequests(), tc.requests)
			}
		})
	}

	t.Run("a title that is all notes", func(t *testing.T) {
		f := newSpotifyFixture(t)
		path := filepath.Join(f.musicDir, "b", "01.m4a")
		scannertest.WriteFile(t, path, "audio b")
		tags := albumTags("Opening Song", "1")
		tags.Album = "[+ Digital Booklet]"
		f.probes[path] = testMusicMetadataWithTags(tags)

		f.scan(t)

		if got := f.spotify.albumRequests(); len(got) != 0 {
			t.Fatalf("requests = %q, want none", got)
		}
		if got := spotifyAlbumFor(t, f.s, tags.Album); got.status.String != musicStatusUnmatched || got.reason.String != spotifyReasonNoMatch {
			t.Fatalf("album = %+v, want unmatched no_match", got)
		}
	})
}

// What a lookup found under settings a save changed meanwhile is not saved.
func TestSpotifyStageSavesNothingFoundUnderOldSettings(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.add(testAlbum(spotifyTrack("t1", "Opening Song", 1, 1, 180250, false)))
	f.song(t, "a/01.m4a", "Opening Song", "1")
	f.settings.SpotifyClientID = ""
	f.scan(t)
	f.settings.SpotifyClientID = "client-id"
	f.spotify.onRequest = func() { f.setSettings(func(s *LookupSettings) { s.SpotifyClientSecret = "rotated" }) }
	id := spotifyAlbumFor(t, f.s, "Test Album").id

	err := f.s.spotifyAlbumStage(context.Background(), []int64{id})
	if err != nil {
		t.Fatal(err)
	}

	if got := spotifyAlbumFor(t, f.s, "Test Album"); got.spotifyID.Valid || got.status.Valid {
		t.Fatalf("album = %+v, want nothing saved", got)
	}
}

func TestAlbumContradictedCountsOnlyHeldTracksTheListHas(t *testing.T) {
	tracks := []spotifyapi.SimpleTrack{spotifyTrack("x1", "A", 1, 1, 1, false), spotifyTrack("x2", "B", 1, 2, 1, false), spotifyTrack("x3", "C", 1, 3, 1, false)}
	held := []spotifyapi.HeldTrack{{ID: "gone1"}, {ID: "gone2"}}
	pairings := []spotifyapi.TrackPairing{{}}
	if !albumContradicted(3, held, pairings, tracks) {
		t.Fatal("tracks Spotify no longer lists kept the match")
	}
	held = []spotifyapi.HeldTrack{{ID: "x1"}, {ID: "x2"}}
	if albumContradicted(3, held, pairings, tracks) {
		t.Fatal("two listed tracks of three did not keep the match")
	}
}

// An album its last track left, or an artist no track credits, lets go of
// its Spotify id for the one that took its place, so neither stays claimed,
// and of a match fixed on Spotify, which with no id would keep it from ever
// being matched again.
func TestSpotifyStageTakesTheIDAnEmptyHolderKept(t *testing.T) {
	for _, fixed := range []bool{false, true} {
		t.Run(map[bool]string{false: "automatic", true: "fixed"}[fixed], func(t *testing.T) {
			testSpotifyStageTakesTheIDAnEmptyHolderKept(t, fixed)
		})
	}
}

func testSpotifyStageTakesTheIDAnEmptyHolderKept(t *testing.T, fixed bool) {
	f := newSpotifyFixture(t)
	f.spotify.add(testAlbum(spotifyTrack("t1", "Opening Song", 1, 1, 180250, false)))
	f.spotify.artists["test artist"] = spotifyArtist("artist", "Test Artist", "https://i.scdn.co/image/artist")
	lock := "NULL"
	if fixed {
		lock = "'spotify'"
	}
	_, err := f.s.tx.DB.Exec(`
		INSERT INTO albums (id, title, sort_title, musician, spotify_id, match_locked) VALUES (90, 'Old Album', 'Old Album', 'Old Artist', 'album', ` + lock + `);
		INSERT INTO music_album_metadata (album_id, spotify_cover) VALUES (90, 'https://i.scdn.co/image/album');
		INSERT INTO musicians (id, name, sort_name, spotify_id, match_locked) VALUES (90, 'Old Artist', 'Old Artist', 'artist', ` + lock + `);`)
	if err != nil {
		t.Fatal(err)
	}
	f.song(t, "a/01.m4a", "Opening Song", "1")

	f.scan(t)

	if got := spotifyAlbumFor(t, f.s, "Test Album"); got.spotifyID.String != "album" || got.status.String != musicStatusMatched {
		t.Fatalf("album = %+v, want the id the empty album kept", got)
	}
	if got := spotifyArtistFor(t, f.s, "Test Artist"); got.spotifyID.String != "artist" {
		t.Fatalf("artist = %+v, want the id the uncredited artist kept", got)
	}
	var albumID, artistID, cover sql.NullString
	err = f.s.tx.DB.QueryRow(`SELECT a.spotify_id, md.spotify_cover, m.spotify_id FROM albums a JOIN music_album_metadata md ON md.album_id = a.id, musicians m WHERE a.id = 90 AND m.id = 90`).Scan(&albumID, &cover, &artistID)
	if err != nil || albumID.Valid || cover.Valid || artistID.Valid {
		t.Fatalf("empty holders = album %v cover %v artist %v (%v), want their Spotify values gone", albumID, cover, artistID, err)
	}
	if locked := scannertest.CountRows(t, f.s.tx.DB, `SELECT (SELECT count(*) FROM albums WHERE id = 90 AND match_locked IS NOT NULL) + (SELECT count(*) FROM musicians WHERE id = 90 AND match_locked IS NOT NULL)`); locked != 0 {
		t.Fatalf("%d empty holders kept a Spotify fix with no id", locked)
	}
	// The former holders wait for the id as claimed entities do.
	for entity, want := range map[string]string{"album": "album", "musician": "artist"} {
		var status, reason, candidate sql.NullString
		err = f.s.tx.DB.QueryRow(`SELECT status, reason, candidate FROM music_provider_matches WHERE entity_type = ? AND entity_id = 90 AND provider = 'spotify'`, entity).Scan(&status, &reason, &candidate)
		if err != nil || status.String != musicStatusUnmatched || reason.String != spotifyReasonClaimed || candidate.String != want {
			t.Fatalf("former %s holder outcome = %v %v %v (%v), want claimed for %q", entity, status, reason, candidate, err, want)
		}
	}
}

// A paired track whose re-pairing finds nothing loses the stale link.
func TestSpotifyStageDropsALinkTheListNoLongerHas(t *testing.T) {
	f := newSpotifyFixture(t)
	album := testAlbum(
		spotifyTrack("t1", "Opening Song", 1, 1, 180250, true),
		spotifyTrack("t2", "Second Song", 1, 2, 180250, false),
		spotifyTrack("t3", "Third Song", 1, 3, 180250, false),
	)
	f.spotify.add(album)
	first := f.song(t, "a/01.m4a", "Opening Song", "1")
	f.song(t, "a/02.m4a", "Second Song", "2")
	f.song(t, "a/03.m4a", "Third Song", "3")
	f.scan(t)
	assertLinked(t, trackLinkFor(t, f.s, first), "t1", true, 1)

	// Spotify re-lists the album without the first track; a new file brings
	// the album back.
	album.Tracks = append([]spotifyapi.SimpleTrack{spotifyTrack("t9", "Something Else", 1, 9, 400000, false)}, album.Tracks[1:]...)
	f.song(t, "a/04.m4a", "Fourth Song", "4")
	f.scan(t)

	row := trackLinkFor(t, f.s, first)
	if row.spotifyID.Valid || row.explicit || row.status.String != musicStatusUnmatched {
		t.Fatalf("first track = %+v, want its link and explicit flag gone and an unmatched outcome", row)
	}
}

// A track total no file could hold is read as a broken tag, not summed into
// an overflow that stops the stage.
func TestSpotifyLookupSurvivesAnAbsurdTrackTotal(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.add(testAlbum(spotifyTrack("t1", "Opening Song", 1, 1, 180250, false)))
	for disc, total := range []string{"9223372036854775807", "1"} {
		path := filepath.Join(f.musicDir, "a", fmt.Sprintf("%d.m4a", disc+1))
		scannertest.WriteFile(t, path, "audio "+total)
		tags := albumTags("Opening Song", "1/"+total)
		tags.Disc = fmt.Sprint(disc + 1)
		f.probes[path] = testMusicMetadataWithTags(tags)
	}

	f.scan(t)

	if got := spotifyAlbumFor(t, f.s, "Test Album").status; !got.Valid {
		t.Fatal("the album was never looked up")
	}
}

// A disc whose files carry no total still counts them, beside the total
// another disc's tags give.
func TestSpotifyLookupCountsEachDiscByItsFilesOrItsTagTotal(t *testing.T) {
	f := newSpotifyFixture(t)
	f.tracks(t, "Greatest Hits", "Bon Jovi", 2, ffprobe.FormatTags{Disc: "1", TrackTotal: "13"})
	f.tracks(t, "Greatest Hits", "Bon Jovi", 5, ffprobe.FormatTags{Disc: "2"})

	f.scan(t)

	row, err := f.s.queries.GetMusicAlbumSpotifyLookup(context.Background(), spotifyAlbumFor(t, f.s, "Greatest Hits").id)
	if err != nil {
		t.Fatal(err)
	}
	if row.TrackCount != 7 || row.KnownTracks != 18 {
		t.Fatalf("files = %d, known tracks = %d, want 7 files and disc 1's 13 with disc 2's 5", row.TrackCount, row.KnownTracks)
	}
}

// An artist that lost its last credit while its search ran gets nothing.
func TestSpotifyArtistStageSavesNothingForAnUncreditedArtist(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.artists["test artist"] = spotifyArtist("artist", "Test Artist", "https://i.scdn.co/image/artist")
	f.song(t, "a/01.m4a", "Opening Song", "1")
	f.settings.SpotifyClientID = ""
	f.scan(t)
	f.settings.SpotifyClientID = "client-id"
	var id int64
	err := f.s.tx.DB.QueryRow(`SELECT id FROM musicians WHERE name = 'Test Artist'`).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	f.spotify.onRequest = func() {
		_, err := f.s.tx.DB.Exec(`DELETE FROM tracks WHERE id IN (SELECT track_id FROM track_musicians WHERE musician_id = ?)`, id)
		if err != nil {
			t.Error(err)
		}
	}

	err = f.s.spotifyArtistStage(context.Background(), []int64{id})
	if err != nil {
		t.Fatal(err)
	}

	if got := spotifyArtistFor(t, f.s, "Test Artist"); got.spotifyID.Valid || got.status.Valid {
		t.Fatalf("artist = %+v, want nothing saved", got)
	}
}

// A claimant its tracks contradict takes nothing, so the empty album that
// holds the id keeps it.
func TestSpotifyStageReleasesAnEmptyHolderOnlyForAKeptMatch(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.add(testAlbum(
		spotifyTrack("x1", "Malena", 1, 1, 240000, false),
		spotifyTrack("x2", "Negracha", 1, 2, 250000, true),
		spotifyTrack("x3", "Tus Ojos", 1, 3, 250000, true),
	))
	_, err := f.s.tx.DB.Exec(`INSERT INTO albums (id, title, sort_title, musician, spotify_id) VALUES (90, 'Old Album', 'Old Album', 'Old Artist', 'album')`)
	if err != nil {
		t.Fatal(err)
	}
	for i, title := range []string{"Forget You", "Nothin' On You", "California Gurls"} {
		f.song(t, fmt.Sprintf("a/%02d.m4a", i+1), title, fmt.Sprint(i+1))
	}

	f.scan(t)

	if got := spotifyAlbumFor(t, f.s, "Test Album"); got.spotifyID.Valid || got.reason.String != musicSpotifyReasonTracksDisagree {
		t.Fatalf("claimant = %+v, want tracks_disagree and no id", got)
	}
	if got := spotifyAlbumFor(t, f.s, "Old Album"); got.spotifyID.String != "album" || got.status.Valid {
		t.Fatalf("empty holder = %+v, want its id kept and no outcome", got)
	}
}

// Tracks an earlier pairing settled, as a 404 settles them, are not counted
// against the match when a later list pairs the new file.
func TestSpotifyStageJudgesOnlyTheTracksItPairs(t *testing.T) {
	f := newSpotifyFixture(t)
	album := testAlbum(
		spotifyTrack("t1", "One", 1, 1, 180250, false),
		spotifyTrack("t2", "Two", 1, 2, 180250, false),
		spotifyTrack("t3", "Three", 1, 3, 180250, false),
		spotifyTrack("t4", "Four", 1, 4, 180250, false),
		spotifyTrack("t5", "Five", 1, 5, 180250, false),
	)
	f.spotify.add(album)
	first := f.song(t, "a/01.m4a", "One", "1")
	f.scan(t)
	assertLinked(t, trackLinkFor(t, f.s, first), "t1", false, 1)

	delete(f.spotify.byID, album.ID)
	for i, title := range []string{"Two", "Three", "Four"} {
		f.song(t, fmt.Sprintf("a/%02d.m4a", i+2), title, fmt.Sprint(i+2))
	}
	f.scan(t)

	f.spotify.byID[album.ID] = album
	last := f.song(t, "a/05.m4a", "Five", "5")
	f.scan(t)

	if got := spotifyAlbumFor(t, f.s, "Test Album"); got.spotifyID.String != "album" {
		t.Fatalf("album = %+v, want the match kept", got)
	}
	assertLinked(t, trackLinkFor(t, f.s, last), "t5", false, 5)
}

// A lookup whose album went away while it ran is counted as processed only.
func TestSpotifyStageCountsAnAlbumGoneDuringItsLookupAsSkipped(t *testing.T) {
	f := newSpotifyFixture(t)
	f.spotify.add(testAlbum(spotifyTrack("t1", "Opening Song", 1, 1, 180250, false)))
	f.song(t, "a/01.m4a", "Opening Song", "1")
	f.settings.SpotifyClientID = ""
	f.scan(t)
	f.settings.SpotifyClientID = "client-id"
	id := spotifyAlbumFor(t, f.s, "Test Album").id
	f.spotify.onRequest = func() {
		_, err := f.s.tx.DB.Exec(`DELETE FROM albums WHERE id = ?`, id)
		if err != nil {
			t.Error(err)
		}
	}

	err := f.s.spotifyAlbumStage(context.Background(), []int64{id})
	if err != nil {
		t.Fatal(err)
	}

	status := f.s.Status().Lookups
	if status.Processed != 1 || status.Matched+status.Unmatched+status.Failed != 0 {
		t.Fatalf("lookups = %+v, want one processed and nothing else counted", status)
	}
}

// Wrong files added two at a time still judge the match together: no batch
// reaches three tracks, but every track of the album counts.
func TestSpotifyStageJudgesFilesThatTrickleIn(t *testing.T) {
	f := newSpotifyFixture(t)
	var tracks []spotifyapi.SimpleTrack
	for i := 1; i <= 6; i++ {
		tracks = append(tracks, spotifyTrack(fmt.Sprintf("x%d", i), fmt.Sprintf("Other %d", i), 1, i, 240000+i*1000, false))
	}
	f.spotify.add(testAlbum(tracks...))
	for batch := 0; batch < 3; batch++ {
		for n := 1; n <= 2; n++ {
			i := batch*2 + n
			f.song(t, fmt.Sprintf("a/%02d.m4a", i), fmt.Sprintf("Mine %d", i), fmt.Sprint(i))
		}
		f.scan(t)
	}

	if got := spotifyAlbumFor(t, f.s, "Test Album"); got.spotifyID.Valid || got.reason.String != musicSpotifyReasonTracksDisagree {
		t.Fatalf("album = %+v, want the wrong match dropped as tracks_disagree", got)
	}
}

// Apple's track count wins, and an Apple match without one leaves the other
// providers' counts in force.
func TestTrackCountRanksAppleThenMusicBrainzThenSpotify(t *testing.T) {
	s := setupMusicScanner(t)
	ctx := context.Background()
	_, err := s.tx.DB.Exec(`INSERT INTO albums (id, title, sort_title) VALUES (1, 'A', 'A')`)
	if err != nil {
		t.Fatal(err)
	}
	total := func() int64 {
		t.Helper()
		var n sql.NullInt64
		err := s.tx.DB.QueryRow(`SELECT total_tracks FROM albums WHERE id = 1`).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		return n.Int64
	}
	err = s.queries.SaveMusicAlbumSpotify(ctx, database.SaveMusicAlbumSpotifyParams{AlbumID: 1, TotalTracks: sql.NullInt64{Int64: 8, Valid: true}})
	if err == nil {
		err = s.queries.ReconcileMusicAlbumProviderTotal(ctx, 1)
	}
	if err != nil || total() != 8 {
		t.Fatalf("Spotify's count = %d (%v), want 8", total(), err)
	}
	err = saveAppleAlbum(ctx, s.queries, 1, "album", 0)
	if err == nil {
		err = s.queries.SaveMusicAlbumMusicBrainz(ctx, database.SaveMusicAlbumMusicBrainzParams{AlbumID: 1, TotalTracks: sql.NullInt64{Int64: 12, Valid: true}})
	}
	if err == nil {
		err = s.queries.ReconcileMusicAlbumProviderTotal(ctx, 1)
	}
	if err != nil || total() != 12 {
		t.Fatalf("count after Apple without one and MusicBrainz = %d (%v), want 12", total(), err)
	}
	err = saveAppleAlbum(ctx, s.queries, 1, "album", 13)
	if err != nil || total() != 13 {
		t.Fatalf("count after Apple's = %d (%v), want 13", total(), err)
	}
}

func TestJoinedCreditsFollowTheLocalForm(t *testing.T) {
	names := []string{"Dolly Parton", "Linda Ronstadt", "Emmylou Harris"}
	for local, want := range map[string]string{
		"Dolly Parton, Linda Ronstadt & Emmylou Harris": "Dolly Parton, Linda Ronstadt & Emmylou Harris",
		"Dolly Parton, Linda Ronstadt, Emmylou Harris":  "Dolly Parton, Linda Ronstadt, Emmylou Harris",
		"Dolly Parton": "Dolly Parton & Linda Ronstadt & Emmylou Harris",
	} {
		if got := joinedCredits(names, local); got != want {
			t.Errorf("joinedCredits(%q) = %q, want %q", local, got, want)
		}
	}
}

// Files an earlier list left unpaired try a refreshed one, so the match is
// judged by the list as it is now.
func TestSpotifyStageRepairsEarlierMissesAgainstAFreshList(t *testing.T) {
	f := newSpotifyFixture(t)
	album := testAlbum(
		spotifyTrack("o1", "Malena", 1, 1, 300000, false),
		spotifyTrack("o2", "Negracha", 1, 2, 300000, false),
	)
	f.spotify.add(album)
	first := f.song(t, "a/01.m4a", "One", "1")
	second := f.song(t, "a/02.m4a", "Two", "2")
	f.scan(t)
	if row := trackLinkFor(t, f.s, first); row.status.String != musicStatusUnmatched {
		t.Fatalf("first track = %+v, want unmatched against the first list", row)
	}

	album.Tracks = []spotifyapi.SimpleTrack{
		spotifyTrack("t1", "One", 1, 1, 180250, false),
		spotifyTrack("t2", "Two", 1, 2, 180250, false),
		spotifyTrack("t3", "Three", 1, 3, 180250, false),
	}
	album.TotalTracks = 3
	third := f.song(t, "a/03.m4a", "Three", "3")
	f.scan(t)

	got := spotifyAlbumFor(t, f.s, "Test Album")
	if got.spotifyID.String != "album" || got.totalTracks.Int64 != 3 || got.status.String != musicStatusMatched {
		t.Fatalf("album = %+v, want the match kept with the refreshed list's count", got)
	}
	assertLinked(t, trackLinkFor(t, f.s, first), "t1", false, 1)
	assertLinked(t, trackLinkFor(t, f.s, second), "t2", false, 2)
	assertLinked(t, trackLinkFor(t, f.s, third), "t3", false, 3)
}

// A search result whose album Spotify no longer has is no match, not a
// failure retried on the backoff.
func TestSpotifyStageTreatsADelistedSearchHitAsNoMatch(t *testing.T) {
	f := newSpotifyFixture(t)
	album := testAlbum(spotifyTrack("t1", "Opening Song", 1, 1, 180250, false))
	f.spotify.searches["Test Album"] = []spotifyapi.SimpleAlbum{album.SimpleAlbum}
	f.song(t, "a/01.m4a", "Opening Song", "1")

	f.scan(t)

	if got := spotifyAlbumFor(t, f.s, "Test Album"); got.status.String != musicStatusUnmatched || got.reason.String != spotifyReasonNoMatch {
		t.Fatalf("album = %+v, want unmatched no_match", got)
	}
}
