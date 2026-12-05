package music

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/fanarttv"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/providerhttp"
	"igloo/cmd/internal/theaudiodb"
)

// fakeArtProviders answers the Cover Art Archive, fanart.tv and TheAudioDB
// from maps and records every request.
type fakeArtProviders struct {
	mu sync.Mutex
	// caa and fanartCovers answer by release group; fanartArtists and
	// audioDB by artist id. An absent key is not found.
	caa           map[string]string
	fanartCovers  map[string]string
	fanartArtists map[string]fanarttv.Artist
	audioDB       map[string]theaudiodb.Artist
	// err, when set, answers every request; fanartErr every fanart.tv one.
	err, fanartErr error
	calls          []string
}

func (f *fakeArtProviders) record(call string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	return f.err
}

func (f *fakeArtProviders) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeArtProviders) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

func found[T any](values map[string]T, key string) (T, error) {
	value, ok := values[key]
	if !ok {
		return value, providerhttp.ErrNotFound
	}
	return value, nil
}

func (f *fakeArtProviders) GroupFront(_ context.Context, group string) (string, error) {
	err := f.record("caa " + group)
	if err != nil {
		return "", err
	}
	return found(f.caa, group)
}

func (f *fakeArtProviders) AlbumCover(_ context.Context, group string) (string, error) {
	err := f.record("fanart album " + group)
	if err == nil {
		err = f.fanartErr
	}
	if err != nil {
		return "", err
	}
	cover := f.fanartCovers[group]
	return cover, nil
}

func (f *fakeArtProviders) Artist(_ context.Context, id string) (fanarttv.Artist, error) {
	err := f.record("fanart artist " + id)
	if err == nil {
		err = f.fanartErr
	}
	if err != nil {
		return fanarttv.Artist{}, err
	}
	return found(f.fanartArtists, id)
}

// audioDBService is the fake's TheAudioDB side, whose Artist method differs
// from fanart.tv's.
type audioDBService struct{ fake *fakeArtProviders }

func (a audioDBService) Artist(_ context.Context, id string) (theaudiodb.Artist, error) {
	err := a.fake.record("audiodb " + id)
	if err != nil {
		return theaudiodb.Artist{}, err
	}
	return found(a.fake.audioDB, id)
}

type providerFixture struct {
	*mbFixture
	art *fakeArtProviders
	// keys are the keys the services were asked for.
	keys []string
}

// newCoverArtFixture leaves TheAudioDB out, so the cover-art stage's line is
// the latest.
func newCoverArtFixture(t *testing.T) *providerFixture {
	t.Helper()
	f := newProviderFixture(t)
	f.s.audioDB = nil
	return f
}

func newProviderFixture(t *testing.T) *providerFixture {
	t.Helper()
	f := &providerFixture{mbFixture: newMBFixture(t), art: &fakeArtProviders{}}
	f.s.coverArt = f.art
	f.s.fanart = func(key string) FanartService {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.keys = append(f.keys, "fanart "+key)
		return f.art
	}
	f.s.audioDB = func(key string) AudioDBService {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.keys = append(f.keys, "audiodb "+key)
		return audioDBService{fake: f.art}
	}
	return f
}

// forgetOutcomes deletes the provider's outcomes, as a settings save that
// changes its key does.
func (f *providerFixture) forgetOutcomes(t *testing.T, provider string) {
	t.Helper()
	err := f.s.queries.DeleteMusicProviderOutcomes(context.Background(), provider)
	if err != nil {
		t.Fatal(err)
	}
}

func (f *mbFixture) setSettings(change func(*LookupSettings)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(&f.settings)
}

type coverArtAlbum struct {
	id                         int64
	cover, coverSource, art    sql.NullString
	caaStatus, caaCandidate    sql.NullString
	fanartStatus, fanartReason sql.NullString
	caaCover, fanartCover      sql.NullString
}

func (f *providerFixture) coverArtAlbum(t *testing.T, title string) coverArtAlbum {
	t.Helper()
	var a coverArtAlbum
	err := f.s.tx.DB.QueryRow(`SELECT a.id, a.cover, a.cover_source, md.art_cover, caa.status, caa.candidate,
		ftv.status, ftv.reason, md.caa_cover, md.fanarttv_cover
		FROM albums a
		LEFT JOIN music_album_metadata md ON md.album_id = a.id
		LEFT JOIN music_provider_matches caa ON caa.entity_type = 'album' AND caa.entity_id = a.id AND caa.provider = 'coverartarchive'
		LEFT JOIN music_provider_matches ftv ON ftv.entity_type = 'album' AND ftv.entity_id = a.id AND ftv.provider = 'fanarttv'
		WHERE a.title = ?`, title).Scan(&a.id, &a.cover, &a.coverSource, &a.art, &a.caaStatus, &a.caaCandidate,
		&a.fanartStatus, &a.fanartReason, &a.caaCover, &a.fanartCover)
	if err != nil {
		t.Fatalf("read album %q: %v", title, err)
	}
	return a
}

const (
	testGroup      = "0f6c4b5e-1a2b-4c3d-8e9f-000000000001"
	testOtherGroup = "0f6c4b5e-1a2b-4c3d-8e9f-000000000002"
	caaFront       = "https://coverartarchive.org/release/r1/1-500.jpg"
)

func TestCoverArtStageGivesAnAlbumWithNoCoverItsGroupsFront(t *testing.T) {
	f := newCoverArtFixture(t)
	f.tracks(t, "Album", "Band", 2, ffprobe.FormatTags{MusicBrainzReleaseGroupID: testGroup})
	f.art.caa = map[string]string{testGroup: caaFront}

	f.scan(t)

	album := f.coverArtAlbum(t, "Album")
	if album.cover.String != caaFront || album.coverSource.String != caaFront || album.art.String != caaFront {
		t.Fatalf("cover = %v source %v art %v", album.cover, album.coverSource, album.art)
	}
	if album.caaStatus.String != musicStatusMatched || album.caaCandidate.String != testGroup {
		t.Fatalf("outcome = %v candidate %v", album.caaStatus, album.caaCandidate)
	}
	if album.fanartStatus.Valid {
		t.Fatalf("fanart.tv looked up without a key: %v", album.fanartStatus)
	}
	status := f.s.Status().Lookups
	if status.Stage == nil || *status.Stage != StageCoverArt || status.Matched != 1 || status.Total != 1 {
		t.Fatalf("lookups = %+v", status)
	}

	// A settled album is not looked up again.
	f.art.reset()
	f.scan(t)
	if calls := f.art.requests(); len(calls) != 0 {
		t.Fatalf("requests = %v", calls)
	}
}

// An album with a cover of its own, or one a scan's provider gave it, keeps
// it and asks the archive nothing.
func TestCoverArtStageLeavesOtherCoversAlone(t *testing.T) {
	f := newCoverArtFixture(t)
	f.tracks(t, "Provider", "Band", 1, ffprobe.FormatTags{MusicBrainzReleaseGroupID: testGroup})
	f.tracks(t, "Own", "Band", 1, ffprobe.FormatTags{MusicBrainzReleaseGroupID: testOtherGroup})
	f.image(t, "Band/Own/cover.jpg", jpegBytes)
	f.art.caa = map[string]string{testGroup: caaFront, testOtherGroup: caaFront}
	f.scan(t)
	provider := f.coverArtAlbum(t, "Provider")
	if provider.cover.String != caaFront {
		t.Fatalf("cover = %v", provider.cover)
	}
	if own := f.coverArtAlbum(t, "Own"); own.caaStatus.Valid || own.cover.String == caaFront {
		t.Fatalf("album with its own art looked up: %v cover %v", own.caaStatus, own.cover)
	}

	// Apple matches the album later; its cover stays, even when the album's
	// release group changes.
	apple := "https://is1-ssl.mzstatic.com/image/thumb/a/600x600bb.jpg"
	_, err := f.s.tx.DB.Exec(`UPDATE albums SET cover_source = ?, musicbrainz_release_group_id = ? WHERE id = ?`, apple, testOtherGroup, provider.id)
	if err != nil {
		t.Fatal(err)
	}
	f.art.reset()
	err = f.s.coverArtStage(context.Background(), []int64{provider.id})
	if err != nil {
		t.Fatal(err)
	}
	if calls := f.art.requests(); len(calls) != 0 {
		t.Fatalf("requests = %v", calls)
	}
	if got := f.coverArtAlbum(t, "Provider"); got.cover.String != apple {
		t.Fatalf("cover = %v, want Apple's", got.cover)
	}

	// Its own cover lost, the album gets its group's again.
	_, err = f.s.tx.DB.Exec(`UPDATE albums SET cover_source = NULL WHERE id = ?`, provider.id)
	if err != nil {
		t.Fatal(err)
	}
	err = f.s.coverArtStage(context.Background(), []int64{provider.id})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.coverArtAlbum(t, "Provider"); got.cover.String != caaFront || got.caaCandidate.String != testOtherGroup {
		t.Fatalf("cover = %v candidate %v", got.cover, got.caaCandidate)
	}
}

func TestCoverArtStageAsksFanartTVForWhatTheArchiveLacks(t *testing.T) {
	f := newCoverArtFixture(t)
	f.setSettings(func(s *LookupSettings) { s.FanartKey = "key" })
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{MusicBrainzReleaseGroupID: testGroup})
	fanartCover := "https://assets.fanart.tv/fanart/music/x/albumcover/a.jpg"
	f.art.fanartCovers = map[string]string{testGroup: fanartCover}

	f.scan(t)

	album := f.coverArtAlbum(t, "Album")
	if album.cover.String != fanartCover || album.caaStatus.String != musicStatusUnmatched || album.fanartStatus.String != musicStatusMatched {
		t.Fatalf("cover = %v caa %v fanart %v", album.cover, album.caaStatus, album.fanartStatus)
	}
	if !slices.Contains(f.keys, "fanart key") {
		t.Fatalf("keys = %v", f.keys)
	}

	// The archive's cover, once it has one, wins.
	_, err := f.s.tx.DB.Exec(`DELETE FROM music_provider_matches WHERE provider = 'coverartarchive'`)
	if err != nil {
		t.Fatal(err)
	}
	f.art.caa = map[string]string{testGroup: caaFront}
	f.art.reset()
	f.scan(t)
	if album = f.coverArtAlbum(t, "Album"); album.cover.String != caaFront || album.fanartCover.String != fanartCover {
		t.Fatalf("cover = %v fanart %v", album.cover, album.fanartCover)
	}
	if calls := f.art.requests(); !slices.Equal(calls, []string{"caa " + testGroup}) {
		t.Fatalf("requests = %v", calls)
	}
}

// A fanart.tv cover found for the album's old release group goes with it,
// even with fanart.tv left out since.
func TestCoverArtStageForgetsTheCoversOfAnOldGroup(t *testing.T) {
	f := newCoverArtFixture(t)
	f.setSettings(func(s *LookupSettings) { s.FanartKey = "key" })
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{MusicBrainzReleaseGroupID: testGroup})
	f.art.fanartCovers = map[string]string{testGroup: "https://assets.fanart.tv/old.jpg"}
	f.scan(t)
	album := f.coverArtAlbum(t, "Album")
	if album.cover.String != "https://assets.fanart.tv/old.jpg" {
		t.Fatalf("cover = %v", album.cover)
	}

	f.setSettings(func(s *LookupSettings) { s.FanartKey = "" })
	_, err := f.s.tx.DB.Exec(`UPDATE albums SET musicbrainz_release_group_id = ? WHERE id = ?`, testOtherGroup, album.id)
	if err != nil {
		t.Fatal(err)
	}
	err = f.s.coverArtStage(context.Background(), []int64{album.id})
	if err != nil {
		t.Fatal(err)
	}
	if album = f.coverArtAlbum(t, "Album"); album.cover.Valid || album.fanartCover.Valid {
		t.Fatalf("cover = %v fanart %v, want the old group's gone", album.cover, album.fanartCover)
	}
}

// An album whose release group is gone, as when MusicBrainz no longer finds
// it, keeps no cover found for that group: the stage drops it without asking,
// and a cover another provider found takes its place.
func TestCoverArtStageDropsTheCoversOfALostGroup(t *testing.T) {
	for _, forgotten := range []bool{false, true} {
		t.Run(map[bool]string{false: "outcomes kept", true: "outcomes forgotten"}[forgotten], func(t *testing.T) {
			testCoverArtStageDropsTheCoversOfALostGroup(t, forgotten)
		})
	}
}

// forgotten deletes the album's lookup outcomes first, as Refresh Metadata
// does, so no candidate tells which group the covers were found for.
func testCoverArtStageDropsTheCoversOfALostGroup(t *testing.T, forgotten bool) {
	f := newCoverArtFixture(t)
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{MusicBrainzReleaseGroupID: testGroup})
	f.art.caa = map[string]string{testGroup: caaFront}
	f.scan(t)
	album := f.coverArtAlbum(t, "Album")
	if album.cover.String != caaFront {
		t.Fatalf("cover = %v", album.cover)
	}
	if forgotten {
		err := f.s.queries.DeleteMusicAlbumLookupOutcomes(context.Background(), album.id)
		if err != nil {
			t.Fatal(err)
		}
	}

	const spotifyCover = "https://i.scdn.co/image/album"
	_, err := f.s.tx.DB.Exec(`UPDATE albums SET musicbrainz_release_group_id = NULL WHERE id = ?`, album.id)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.s.tx.DB.Exec(`UPDATE music_album_metadata SET spotify_cover = ? WHERE album_id = ?`, spotifyCover, album.id)
	if err != nil {
		t.Fatal(err)
	}
	f.art.reset()
	err = f.s.coverArtStage(context.Background(), []int64{album.id})
	if err != nil {
		t.Fatal(err)
	}
	album = f.coverArtAlbum(t, "Album")
	if album.caaCover.Valid || album.cover.String != spotifyCover || album.art.String != spotifyCover {
		t.Fatalf("archive %v cover %v art %v, want the lost group's cover gone for Spotify's", album.caaCover, album.cover, album.art)
	}
	if requests := f.art.requests(); len(requests) != 0 {
		t.Fatalf("requests = %v, want none for an album with no group", requests)
	}
	row, err := f.s.queries.GetMusicAlbumCoverArtLookup(context.Background(), album.id)
	if err != nil {
		t.Fatal(err)
	}
	if needsCoverArt(row, false, time.Now()) {
		t.Fatal("the album is still read by every pass")
	}

	// The group back, its cover comes back too.
	_, err = f.s.tx.DB.Exec(`UPDATE albums SET musicbrainz_release_group_id = ? WHERE id = ?`, testGroup, album.id)
	if err != nil {
		t.Fatal(err)
	}
	err = f.s.coverArtStage(context.Background(), []int64{album.id})
	if err != nil {
		t.Fatal(err)
	}
	if album = f.coverArtAlbum(t, "Album"); album.caaCover.String != caaFront || album.cover.String != caaFront {
		t.Fatalf("archive %v cover %v, want the regained group's cover back", album.caaCover, album.cover)
	}
}

// fanart.tv failing records its own outcome and never stops the stage or
// costs the archive's answer.
func TestCoverArtStageKeepsGoingWhenFanartTVFails(t *testing.T) {
	f := newCoverArtFixture(t)
	f.setSettings(func(s *LookupSettings) { s.FanartKey = "key" })
	titles := []string{"A1", "A2", "A3", "A4"}
	for i, title := range titles {
		f.tracks(t, title, "Band", 1, ffprobe.FormatTags{MusicBrainzReleaseGroupID: fmt.Sprintf("0f6c4b5e-1a2b-4c3d-8e9f-00000000001%d", i)})
	}
	f.art.fanartErr = errors.New("connection reset")

	f.scan(t)

	for _, title := range titles {
		album := f.coverArtAlbum(t, title)
		if album.caaStatus.String != musicStatusUnmatched || album.fanartStatus.String != musicStatusFailed {
			t.Fatalf("%s: archive %v fanart %v, want every album looked up", title, album.caaStatus, album.fanartStatus)
		}
	}

	f.art.fanartErr = providerhttp.ErrUnavailable
	_, err := f.s.tx.DB.Exec(`DELETE FROM music_provider_matches WHERE provider IN ('coverartarchive', 'fanarttv')`)
	if err != nil {
		t.Fatal(err)
	}
	f.scan(t)
	for _, title := range titles {
		album := f.coverArtAlbum(t, title)
		if album.caaStatus.String != musicStatusUnmatched || album.fanartStatus.Valid {
			t.Fatalf("%s: archive %v fanart %v, want the archive's answer kept and the refusal unrecorded", title, album.caaStatus, album.fanartStatus)
		}
	}
	// A refusal left no cover found: the albums could not be looked up.
	if status := f.s.Status().Lookups; *status.Stage != StageCoverArt || status.Failed != len(titles) || status.Unmatched != 0 {
		t.Fatalf("lookups = %+v, want every refused album failed", status)
	}
	f.retryQueued(t, titles...)
}

// An album whose group's art goes away loses the cover the stage gave it.
func TestCoverArtStageTakesBackACoverTheGroupLost(t *testing.T) {
	f := newCoverArtFixture(t)
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{MusicBrainzReleaseGroupID: testGroup})
	f.art.caa = map[string]string{testGroup: caaFront}
	f.scan(t)

	f.art.caa = nil
	album := f.coverArtAlbum(t, "Album")
	_, err := f.s.tx.DB.Exec(`UPDATE albums SET musicbrainz_release_group_id = ? WHERE id = ?`, testOtherGroup, album.id)
	if err != nil {
		t.Fatal(err)
	}
	err = f.s.coverArtStage(context.Background(), []int64{album.id})
	if err != nil {
		t.Fatal(err)
	}
	album = f.coverArtAlbum(t, "Album")
	if album.cover.Valid || album.art.Valid || album.caaStatus.String != musicStatusUnmatched {
		t.Fatalf("cover = %v art %v outcome %v", album.cover, album.art, album.caaStatus)
	}
}

// Refresh Metadata forgets the album's outcomes but not its covers: a lookup
// that then fails keeps the covers found for the album's group, and only a
// confirmed miss takes them away. A fanart.tv key change, which forgets the
// fanart.tv outcomes, keeps the fanart.tv cover the same way.
func TestCoverArtStageKeepsCoversWhenALookupAfterARefreshFails(t *testing.T) {
	t.Run("cover art archive", func(t *testing.T) {
		f := newCoverArtFixture(t)
		f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{MusicBrainzReleaseGroupID: testGroup})
		f.art.caa = map[string]string{testGroup: caaFront}
		f.scan(t)
		album := f.coverArtAlbum(t, "Album")

		refresh := func() {
			t.Helper()
			err := f.s.queries.DeleteMusicAlbumLookupOutcomes(context.Background(), album.id)
			if err != nil {
				t.Fatal(err)
			}
			err = f.s.coverArtStage(context.Background(), []int64{album.id})
			if err != nil {
				t.Fatal(err)
			}
		}
		f.art.err = errors.New("HTTP 500")
		refresh()
		album = f.coverArtAlbum(t, "Album")
		if album.cover.String != caaFront || album.caaCover.String != caaFront || album.caaStatus.String != musicStatusFailed {
			t.Fatalf("cover = %v caa %v outcome %v, want the cover kept", album.cover, album.caaCover, album.caaStatus)
		}
		if status := f.s.Status().Lookups; status.Matched != 0 || status.Failed != 1 {
			t.Fatalf("lookups = %+v, want the kept cover counted as a failed lookup", status)
		}

		f.art.err, f.art.caa = nil, nil
		refresh()
		album = f.coverArtAlbum(t, "Album")
		if album.cover.Valid || album.caaCover.Valid || album.caaStatus.String != musicStatusUnmatched {
			t.Fatalf("cover = %v caa %v outcome %v, want a confirmed miss to take it", album.cover, album.caaCover, album.caaStatus)
		}
	})
	t.Run("fanart.tv key change", func(t *testing.T) {
		const fanartCover = "https://assets.fanart.tv/album.jpg"
		f := newCoverArtFixture(t)
		f.setSettings(func(s *LookupSettings) { s.FanartKey = "key" })
		f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{MusicBrainzReleaseGroupID: testGroup})
		f.art.fanartCovers = map[string]string{testGroup: fanartCover}
		f.scan(t)
		album := f.coverArtAlbum(t, "Album")
		if album.cover.String != fanartCover {
			t.Fatalf("cover = %v", album.cover)
		}

		f.forgetOutcomes(t, musicProviderFanart)
		f.art.fanartErr = errors.New("connection reset")
		err := f.s.coverArtStage(context.Background(), []int64{album.id})
		if err != nil {
			t.Fatal(err)
		}
		album = f.coverArtAlbum(t, "Album")
		if album.cover.String != fanartCover || album.fanartCover.String != fanartCover {
			t.Fatalf("cover = %v fanart %v, want the cover kept", album.cover, album.fanartCover)
		}
	})
}

// An album the archive keeps refusing is skipped with nothing recorded and
// waits for the retry pass.
func TestCoverArtStageSkipsWhatTheArchiveKeepsRefusing(t *testing.T) {
	f := newCoverArtFixture(t)
	f.s.lookupRetryDelay = time.Hour
	f.tracks(t, "Album", "Band", 1, ffprobe.FormatTags{MusicBrainzReleaseGroupID: testGroup})
	f.art.err = providerhttp.ErrUnavailable

	f.scan(t)

	if album := f.coverArtAlbum(t, "Album"); album.caaStatus.Valid || album.cover.Valid {
		t.Fatalf("outcome = %v cover %v", album.caaStatus, album.cover)
	}
	if status := f.s.Status().Lookups; *status.Stage != StageCoverArt || status.Failed != 1 {
		t.Fatalf("lookups = %+v", status)
	}
	f.retryQueued(t, "Album")
}

type coverArtRow = database.GetMusicAlbumCoverArtLookupRow

func TestNeedsCoverArt(t *testing.T) {
	now := time.Unix(1_000, 0)
	valid := func(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
	settled := func() coverArtRow {
		return coverArtRow{
			MusicbrainzReleaseGroupID: valid(testGroup), CoverSource: valid(caaFront), ArtCover: valid(caaFront), CaaCover: valid(caaFront),
			CaaStatus: valid(musicStatusMatched), CaaCandidate: valid(testGroup),
		}
	}
	for name, tc := range map[string]struct {
		change func(*coverArtRow)
		fanart bool
		want   bool
	}{
		"settled":                       {change: func(*coverArtRow) {}},
		"no group, lost group's covers": {change: func(r *coverArtRow) { r.MusicbrainzReleaseGroupID = sql.NullString{} }, want: true},
		"no group, nothing found": {change: func(r *coverArtRow) {
			r.MusicbrainzReleaseGroupID, r.CaaCover = sql.NullString{}, sql.NullString{}
			r.CoverSource, r.ArtCover = sql.NullString{}, sql.NullString{}
		}},
		"fixed on Spotify, settled": {change: func(r *coverArtRow) {
			r.MatchLocked = valid(musicProviderSpotify)
			r.SpotifyCover = valid("https://i.scdn.co/image/album")
			r.CoverSource, r.ArtCover = r.SpotifyCover, r.SpotifyCover
		}},
		"own art":               {change: func(r *coverArtRow) { r.CoverLocal = valid("/api/static/local/x"); r.CaaStatus = sql.NullString{} }},
		"provider cover":        {change: func(r *coverArtRow) { r.CoverSource = valid("https://apple"); r.CaaStatus = sql.NullString{} }},
		"never looked up":       {change: func(r *coverArtRow) { r.CaaStatus = sql.NullString{} }, want: true},
		"another group":         {change: func(r *coverArtRow) { r.CaaCandidate = valid(testOtherGroup) }, want: true},
		"cover taken by a scan": {change: func(r *coverArtRow) { r.CoverSource = sql.NullString{} }, want: true},
		"failed, wait passed": {change: func(r *coverArtRow) {
			r.CaaStatus = valid(musicStatusFailed)
			r.CaaRetryAfter = sql.NullInt64{Int64: 999, Valid: true}
		}, want: true},
		"failed, waiting": {change: func(r *coverArtRow) {
			r.CaaStatus = valid(musicStatusFailed)
			r.CaaRetryAfter = sql.NullInt64{Int64: 2_000, Valid: true}
		}},
		"archive none, fanart due": {change: func(r *coverArtRow) {
			r.CaaCover = sql.NullString{}
			r.CoverSource, r.ArtCover = sql.NullString{}, sql.NullString{}
		}, fanart: true, want: true},
		"archive none, no key": {change: func(r *coverArtRow) {
			r.CaaCover = sql.NullString{}
			r.CoverSource, r.ArtCover = sql.NullString{}, sql.NullString{}
		}},
	} {
		row := settled()
		tc.change(&row)
		if got := needsCoverArt(row, tc.fanart, now); got != tc.want {
			t.Errorf("%s: needsCoverArt = %v, want %v", name, got, tc.want)
		}
	}
}
