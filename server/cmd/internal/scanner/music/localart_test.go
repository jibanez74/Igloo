package music

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/scannertest"
)

// Minimal files that sniff as their image type.
var (
	jpegBytes = append([]byte{0xff, 0xd8, 0xff, 0xe0}, []byte("jpeg body")...)
	pngBytes  = append([]byte("\x89PNG\r\n\x1a\n"), []byte("png body")...)
)

// fakePictures stands in for FFmpeg: it writes picture as the extracted
// image and records each request.
type fakePictures struct {
	mu      sync.Mutex
	picture []byte
	calls   []string
	err     error
	hook    func()
	// failing fails the extraction from tracks of these base names.
	failing map[string]error
}

func (f *fakePictures) ExtractAttachedPicture(_ context.Context, source string, index int, dest string) error {
	f.mu.Lock()
	f.calls = append(f.calls, filepath.Base(source)+"#"+string(rune('0'+index)))
	hook, err := f.hook, f.err
	if failure, ok := f.failing[filepath.Base(source)]; ok {
		err = failure
	}
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if err != nil {
		return err
	}
	return os.WriteFile(dest, f.picture, 0o644)
}

func (f *fakePictures) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// artFixture is a scanner with a library and a static directory of their
// own, and the tracks it probes.
type artFixture struct {
	s         *Scanner
	musicDir  string
	staticDir string
	probes    map[string]*ffprobe.FfprobeResult
	pictures  *fakePictures
}

func newArtFixture(t *testing.T) *artFixture {
	t.Helper()
	f := &artFixture{
		s:         setupMusicScanner(t),
		musicDir:  t.TempDir(),
		staticDir: t.TempDir(),
		probes:    make(map[string]*ffprobe.FfprobeResult),
		pictures:  &fakePictures{picture: pngBytes},
	}
	f.s.Ffprobe = newMusicScannerFfprobeByPath(f.probes)
	f.s.Pictures = f.pictures
	f.s.StaticDir = func() string { return f.staticDir }
	f.s.LibraryDirs = func() []string { return []string{f.musicDir} }
	f.s.CurrentMusicDirectory = func() sql.NullString { return sql.NullString{String: f.musicDir, Valid: true} }
	return f
}

// track writes an audio file at rel, tagged with album, embedding pictures
// as the given attached-picture streams.
func (f *artFixture) track(t *testing.T, rel, album string, pictures ...ffprobe.Stream) string {
	t.Helper()
	path := filepath.Join(f.musicDir, filepath.FromSlash(rel))
	scannertest.WriteFile(t, path, "audio "+rel)
	metadata := testMusicMetadataWithTags(ffprobe.FormatTags{Title: filepath.Base(rel), Artist: "Art Band", Album: album, Track: "1"})
	metadata.Streams = append(metadata.Streams, pictures...)
	f.probes[path] = metadata
	return path
}

func (f *artFixture) image(t *testing.T, rel string, content []byte) string {
	t.Helper()
	path := filepath.Join(f.musicDir, filepath.FromSlash(rel))
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(path, content, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// scan runs a library scan and waits for the background pass it resumes.
func (f *artFixture) scan(t *testing.T) {
	t.Helper()
	f.s.scan(f.musicDir)
	f.wait(t)
}

func (f *artFixture) wait(t *testing.T) {
	t.Helper()
	scannertest.WaitForGroup(t, f.s.launcher.Wait, 5*time.Second, "music lookups")
}

type albumArt struct {
	id          int64
	cover       sql.NullString
	coverLocal  sql.NullString
	fingerprint sql.NullString
}

func (f *artFixture) album(t *testing.T, title string) albumArt {
	t.Helper()
	var art albumArt
	err := f.s.tx.DB.QueryRow(`SELECT a.id, a.cover, a.cover_local, m.local_cover_fingerprint FROM albums a
		LEFT JOIN music_album_metadata m ON m.album_id = a.id WHERE a.title = ?`, title).
		Scan(&art.id, &art.cover, &art.coverLocal, &art.fingerprint)
	if err != nil {
		t.Fatalf("read album %q: %v", title, err)
	}
	return art
}

// copied reads the copy a cover_local URL names.
func (f *artFixture) copied(t *testing.T, art albumArt) []byte {
	t.Helper()
	if !art.coverLocal.Valid {
		t.Fatal("album has no local cover")
	}
	rest := strings.TrimPrefix(art.coverLocal.String, helpers.STATIC_URL_PREFIX)
	rel, _, _ := strings.Cut(rest, "?v=")
	content, err := os.ReadFile(filepath.Join(f.staticDir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read copy: %v", err)
	}
	return content
}

func picture(index int, comment string) ffprobe.Stream {
	return ffprobe.Stream{Index: index, CodecType: "video", CodecName: "mjpeg", Disposition: ffprobe.StreamDisposition{AttachedPic: 1}, Tags: ffprobe.StreamTags{Comment: comment}}
}

func TestEmbeddedPicturePrefersTheFrontCover(t *testing.T) {
	audio := ffprobe.Stream{Index: 0, CodecType: "audio"}
	tests := []struct {
		name    string
		streams []ffprobe.Stream
		want    sql.NullInt64
	}{
		{"none", []ffprobe.Stream{audio}, sql.NullInt64{}},
		{"first without a role", []ffprobe.Stream{audio, picture(1, ""), picture(2, "Other")}, sql.NullInt64{Int64: 1, Valid: true}},
		{"any cover over no role", []ffprobe.Stream{audio, picture(1, "Artist"), picture(2, "Cover (back)")}, sql.NullInt64{Int64: 2, Valid: true}},
		{"front over back", []ffprobe.Stream{audio, picture(1, "Cover (back)"), picture(2, "Cover (front)")}, sql.NullInt64{Int64: 2, Valid: true}},
		{"a video that is not a picture", []ffprobe.Stream{audio, {Index: 1, CodecType: "video"}}, sql.NullInt64{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := embeddedPicture(tt.streams)
			if got != tt.want {
				t.Fatalf("embeddedPicture = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIsDiscFolder(t *testing.T) {
	for name, want := range map[string]bool{
		"CD1": true, "cd 2": true, "Disc 1": true, "Disk_3": true, "Vol. 2": true, "Volume 10": true, "Part 1": true,
		"Disc": false, "CDs": false, "The River": false, "Disc One": false, "1": false,
	} {
		got := isDiscFolder(name)
		if got != want {
			t.Errorf("isDiscFolder(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestLocalArtCopiesTheBestNamedFolderImage(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album", picture(1, "Cover (front)"))
	f.image(t, "Band/Album/folder.png", pngBytes)
	f.image(t, "Band/Album/Cover.JPG", jpegBytes)
	f.image(t, "Band/Album/back.jpg", pngBytes)
	f.scan(t)

	art := f.album(t, "Album")
	wantPrefix := helpers.STATIC_URL_PREFIX + "local/albums/" + itoa(art.id) + "/cover-"
	if !strings.HasPrefix(art.coverLocal.String, wantPrefix) || !strings.Contains(art.coverLocal.String, ".jpg?v=") {
		t.Fatalf("cover_local = %q, want %q<hash>.jpg?v=<hash>", art.coverLocal.String, wantPrefix)
	}
	if art.cover != art.coverLocal {
		t.Fatalf("cover = %v, want the local cover %v", art.cover, art.coverLocal)
	}
	if !bytes.Equal(f.copied(t, art), jpegBytes) {
		t.Fatal("the copy is not Cover.JPG")
	}
	if f.pictures.callCount() != 0 {
		t.Fatal("a folder image was found, yet a picture was extracted")
	}
	status := f.s.Status().Lookups
	if status.State != LookupIdle || status.Stage == nil || *status.Stage != StageLocalArt || status.Total != 1 || status.Processed != 1 || status.Matched != 1 {
		t.Fatalf("lookups = %+v, want one matched album and idle", status)
	}
}

func TestLocalArtLooksInTheAlbumFolderThenItsDiscFolders(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Floyd/The Wall/CD1/01.flac", "The Wall")
	f.track(t, "Floyd/The Wall/CD2/01.flac", "The Wall")
	f.image(t, "Floyd/The Wall/CD2/cover.jpg", pngBytes)
	f.image(t, "Floyd/The Wall/folder.jpg", jpegBytes)
	f.track(t, "Bruce/The River/Disc 1/01.flac", "The River")
	f.track(t, "Bruce/The River/Disc 2/01.flac", "The River")
	f.image(t, "Bruce/The River/Disc 1/cover.jpg", jpegBytes)
	f.scan(t)

	wall := f.album(t, "The Wall")
	if !bytes.Equal(f.copied(t, wall), jpegBytes) {
		t.Fatal("The Wall did not take the album folder's image over a disc folder's")
	}
	river := f.album(t, "The River")
	if !bytes.Equal(f.copied(t, river), jpegBytes) {
		t.Fatal("The River did not take its disc folder's image")
	}
}

func TestLocalArtSkipsTheImageOfAFolderSharedByAlbums(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Singles/one.flac", "First Single")
	f.track(t, "Singles/two.flac", "Second Single", picture(1, ""))
	f.image(t, "Singles/cover.jpg", jpegBytes)
	f.scan(t)

	first := f.album(t, "First Single")
	if first.coverLocal.Valid {
		t.Fatalf("an album sharing its folder took its image: %v", first.coverLocal)
	}
	second := f.album(t, "Second Single")
	if !bytes.Equal(f.copied(t, second), pngBytes) {
		t.Fatal("the album sharing its folder did not fall back to its embedded picture")
	}
	if got := f.pictures.calls; len(got) != 1 || got[0] != "two.flac#1" {
		t.Fatalf("extracted %v, want two.flac#1", got)
	}
	status := f.s.Status().Lookups
	if status.Matched != 1 || status.Unmatched != 1 {
		t.Fatalf("lookups = %+v, want one matched and one unmatched", status)
	}
}

func TestLocalArtKeepsAnUnchangedCopyAndFollowsAChangedImage(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	image := f.image(t, "Band/Album/cover.jpg", jpegBytes)
	f.scan(t)
	first := f.album(t, "Album")

	f.s.runLookups(context.Background(), lookupRequest{full: true})
	again := f.album(t, "Album")
	if again != first {
		t.Fatalf("an unchanged image changed the album: %+v, then %+v", first, again)
	}

	// A copy deleted by hand is made again.
	err := os.RemoveAll(filepath.Join(f.staticDir, "local"))
	if err != nil {
		t.Fatal(err)
	}
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	if !bytes.Equal(f.copied(t, f.album(t, "Album")), jpegBytes) {
		t.Fatal("a deleted copy was not made again")
	}

	err = os.Remove(image)
	if err != nil {
		t.Fatal(err)
	}
	f.image(t, "Band/Album/cover.png", pngBytes)
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	changed := f.album(t, "Album")
	if changed.coverLocal == first.coverLocal || !strings.Contains(changed.coverLocal.String, ".png?v=") {
		t.Fatalf("cover_local = %v after the image changed, want a new png copy", changed.coverLocal)
	}
	entries, err := os.ReadDir(filepath.Join(f.staticDir, "local", "albums", itoa(changed.id)))
	if err != nil || len(entries) != 1 {
		t.Fatalf("the album folder holds %v (%v), want only the new copy", entries, err)
	}
}

// The watcher reports a folder's cover images beside its tracks: a run of
// changes that names only an image reads the art of the albums in its folder,
// and of no other album.
func TestChangedCoverImageUpdatesItsAlbumsArt(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	f.track(t, "Band/Double/CD1/01.flac", "Double")
	f.track(t, "Band/Double/CD2/01.flac", "Double")
	f.track(t, "Band/Other/01.flac", "Other")
	f.scan(t)
	for _, title := range []string{"Album", "Double", "Other"} {
		if art := f.album(t, title); art.coverLocal.Valid {
			t.Fatalf("%s has art before any image: %v", title, art.coverLocal)
		}
	}
	// Other's image is on disk, but no run of changes names it.
	f.image(t, "Band/Other/cover.jpg", jpegBytes)

	change := func(paths ...string) {
		t.Helper()
		result := f.s.StartChanges(scanner.Changes{Paths: paths})
		if result.Status != scanner.StartStarted {
			t.Fatalf("start = %+v", result)
		}
		f.wait(t)
	}
	image := f.image(t, "Band/Album/Cover.JPG", jpegBytes)
	f.image(t, "Band/Double/folder.png", pngBytes)
	f.image(t, "Band/Album/booklet.jpg", pngBytes)
	change("Band/Album/Cover.JPG", "Band/Double/folder.png", "Band/Album/booklet.jpg")
	if !bytes.Equal(f.copied(t, f.album(t, "Album")), jpegBytes) {
		t.Fatal("Album did not take the image added to its folder")
	}
	if !bytes.Equal(f.copied(t, f.album(t, "Double")), pngBytes) {
		t.Fatal("Double did not take the image added above its disc folders")
	}
	if art := f.album(t, "Other"); art.coverLocal.Valid {
		t.Fatalf("an album outside the changed folders was read: %v", art.coverLocal)
	}
	status := f.s.Status()
	if status.Total != 0 || status.Lookups.Total != 2 || status.Lookups.Matched != 2 {
		t.Fatalf("status = %+v, want no track read and two albums' art", status)
	}

	err := os.WriteFile(image, pngBytes, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	change("Band/Album/Cover.JPG")
	if !bytes.Equal(f.copied(t, f.album(t, "Album")), pngBytes) {
		t.Fatal("Album kept the image its folder's was replaced")
	}

	err = os.Remove(image)
	if err != nil {
		t.Fatal(err)
	}
	change("Band/Album/Cover.JPG")
	if art := f.album(t, "Album"); art.coverLocal.Valid {
		t.Fatalf("Album kept the copy of a deleted image: %v", art.coverLocal)
	}

	// An image that is no cover names no album: the worker reads none.
	lookups := recordLookups(t, f.s)
	change("Band/Album/booklet.jpg", "Band/Other/back.png")
	for _, request := range lookups() {
		if request.full || len(request.albums) != 0 {
			t.Fatalf("lookups = %+v, want no album", request)
		}
	}
}

// A run of changes that deletes the track an album's art came from reads
// that album's art again, whether tracks are left or not.
func TestDeletedTrackTakesItsAlbumsArtWithIt(t *testing.T) {
	f := newArtFixture(t)
	embedded := f.track(t, "Band/Album/01.flac", "Album", picture(1, "Cover (front)"))
	f.track(t, "Band/Album/02.flac", "Album")
	only := f.track(t, "Band/Single/01.flac", "Single", picture(1, "Cover (front)"))
	f.scan(t)
	for _, title := range []string{"Album", "Single"} {
		if art := f.album(t, title); !art.coverLocal.Valid {
			t.Fatalf("%s has no art from its embedded picture", title)
		}
	}

	for _, path := range []string{embedded, only} {
		err := os.Remove(path)
		if err != nil {
			t.Fatal(err)
		}
	}
	rel := func(path string) string {
		r, err := filepath.Rel(f.musicDir, path)
		if err != nil {
			t.Fatal(err)
		}
		return filepath.ToSlash(r)
	}
	result := f.s.StartChanges(scanner.Changes{Paths: []string{rel(embedded), rel(only)}})
	if result.Status != scanner.StartStarted {
		t.Fatalf("start = %+v", result)
	}
	f.wait(t)
	for _, title := range []string{"Album", "Single"} {
		if art := f.album(t, title); art.coverLocal.Valid || art.fingerprint.Valid {
			t.Fatalf("%s kept the art of its deleted track: %+v", title, art)
		}
	}
}

// A folder two albums share gives its cover image to neither; a run of
// changes that deletes one album's track there gives it to the other.
func TestDeletedTrackLeavesItsFoldersCoverToTheAlbumLeft(t *testing.T) {
	f := newArtFixture(t)
	gone := f.track(t, "Mixed/01.flac", "Other")
	f.track(t, "Mixed/02.flac", "Album")
	f.track(t, "Mixed/03.flac", "Album")
	f.image(t, "Mixed/cover.jpg", jpegBytes)
	f.scan(t)
	if art := f.album(t, "Album"); art.coverLocal.Valid {
		t.Fatalf("Album took the cover of a folder it shares: %v", art.coverLocal)
	}

	err := os.Remove(gone)
	if err != nil {
		t.Fatal(err)
	}
	result := f.s.StartChanges(scanner.Changes{Paths: []string{"Mixed/01.flac"}})
	if result.Status != scanner.StartStarted {
		t.Fatalf("start = %+v", result)
	}
	f.wait(t)
	if !bytes.Equal(f.copied(t, f.album(t, "Album")), jpegBytes) {
		t.Fatal("Album did not take the cover of the folder it now has alone")
	}
}

// A run of changes that moves a track out of a folder it shared with
// another album gives that album the folder's cover; the moved track keeps
// its row and its album.
func TestMovedTrackLeavesItsFoldersCoverToTheAlbumLeft(t *testing.T) {
	f := newArtFixture(t)
	old := f.track(t, "Mixed/01.flac", "Other")
	f.track(t, "Mixed/02.flac", "Album")
	f.track(t, "Mixed/03.flac", "Album")
	f.image(t, "Mixed/cover.jpg", jpegBytes)
	f.scan(t)
	var trackID int64
	err := f.s.tx.DB.QueryRow(`SELECT id FROM tracks WHERE file_path=?`, old).Scan(&trackID)
	if err != nil {
		t.Fatal(err)
	}

	moved := filepath.Join(f.musicDir, "Elsewhere", "01.flac")
	err = os.MkdirAll(filepath.Dir(moved), 0o755)
	if err != nil {
		t.Fatal(err)
	}
	err = os.Rename(old, moved)
	if err != nil {
		t.Fatal(err)
	}
	f.probes[moved] = f.probes[old]
	result := f.s.StartChanges(scanner.Changes{Paths: []string{"Mixed/01.flac", "Elsewhere/01.flac"}})
	if result.Status != scanner.StartStarted {
		t.Fatalf("start = %+v", result)
	}
	f.wait(t)
	var movedID int64
	var album string
	err = f.s.tx.DB.QueryRow(`SELECT t.id, a.title FROM tracks t JOIN albums a ON a.id=t.album_id WHERE t.file_path=?`, moved).Scan(&movedID, &album)
	if err != nil || movedID != trackID || album != "Other" {
		t.Fatalf("moved track = %d on %q (%v), want row %d kept on Other", movedID, album, err, trackID)
	}
	if !bytes.Equal(f.copied(t, f.album(t, "Album")), jpegBytes) {
		t.Fatal("Album did not take the cover of the folder it now has alone")
	}
}

// A run of changes that moves the track an album's art came from into
// another album's folder reads the art of the album it left too: an untagged
// file's album comes from its folder.
func TestMovedTrackTakesItsArtToItsNewAlbum(t *testing.T) {
	f := newArtFixture(t)
	old := f.track(t, "Band/Album/01.flac", "", picture(1, "Cover (front)"))
	f.probes[old].Format.Tags.Artist = ""
	f.scan(t)
	if art := f.album(t, "Album"); !art.coverLocal.Valid {
		t.Fatal("Album has no art from its embedded picture")
	}

	moved := filepath.Join(f.musicDir, "Band", "Other", "01.flac")
	err := os.MkdirAll(filepath.Dir(moved), 0o755)
	if err != nil {
		t.Fatal(err)
	}
	err = os.Rename(old, moved)
	if err != nil {
		t.Fatal(err)
	}
	f.probes[moved] = f.probes[old]
	result := f.s.StartChanges(scanner.Changes{Paths: []string{"Band/Album/01.flac", "Band/Other/01.flac"}})
	if result.Status != scanner.StartStarted {
		t.Fatalf("start = %+v", result)
	}
	f.wait(t)
	if art := f.album(t, "Album"); art.coverLocal.Valid {
		t.Fatalf("Album kept the art of the track that left it: %+v", art)
	}
	if art := f.album(t, "Other"); !art.coverLocal.Valid {
		t.Fatal("the album the track moved to has no art")
	}
}

func TestWatchedExtensionsAreTheTracksAndTheCoverImages(t *testing.T) {
	watched := WatchedExtensions()
	for _, ext := range []string{"flac", "mp3", "m4a", "jpg", "jpeg", "png", "webp"} {
		if !watched[ext] {
			t.Errorf("%s is not watched", ext)
		}
	}
	if watched["gif"] || watched["nfo"] || watched[".jpg"] {
		t.Errorf("watched = %v", watched)
	}
	if len(helpers.ValidAudioExtensions) != len(watched)-len(coverExtensions) {
		t.Errorf("the audio extensions changed: %v", helpers.ValidAudioExtensions)
	}
}

func TestLocalArtGoesAwayWithItsSource(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	image := f.image(t, "Band/Album/cover.jpg", jpegBytes)
	f.scan(t)
	art := f.album(t, "Album")
	_, err := f.s.tx.DB.Exec(`UPDATE albums SET cover_source = 'https://covers.example/a.jpg' WHERE id = ?`, art.id)
	if err != nil {
		t.Fatal(err)
	}
	if f.album(t, "Album").cover != art.coverLocal {
		t.Fatal("a provider cover replaced the album's own")
	}

	err = os.Remove(image)
	if err != nil {
		t.Fatal(err)
	}
	f.s.runLookups(context.Background(), lookupRequest{albums: map[int64]bool{art.id: true}})
	gone := f.album(t, "Album")
	if gone.coverLocal.Valid || gone.fingerprint.Valid || gone.cover.String != "https://covers.example/a.jpg" {
		t.Fatalf("album = %+v, want the provider cover back", gone)
	}
	_, err = os.Stat(filepath.Join(f.staticDir, "local", "albums", itoa(art.id)))
	if !os.IsNotExist(err) {
		t.Fatalf("the album's folder is still there: %v", err)
	}
}

func TestLocalArtFullPassPrunesFoldersNoAlbumPointsAt(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	f.image(t, "Band/Album/cover.jpg", jpegBytes)
	f.scan(t)
	art := f.album(t, "Album")
	stray := scannertest.WriteFile(t, filepath.Join(f.staticDir, "local", "albums", "999", "cover.jpg"), "old")
	kept := scannertest.WriteFile(t, filepath.Join(f.staticDir, "local", "albums", "notes", "readme.txt"), "mine")

	f.s.runLookups(context.Background(), lookupRequest{albums: map[int64]bool{art.id: true}})
	_, err := os.Stat(stray)
	if err != nil {
		t.Fatalf("a pass of some albums pruned: %v", err)
	}

	f.s.runLookups(context.Background(), lookupRequest{full: true})
	_, err = os.Stat(stray)
	if !os.IsNotExist(err) {
		t.Fatalf("the folder of a deleted album survived a full pass: %v", err)
	}
	_, err = os.Stat(kept)
	if err != nil {
		t.Fatalf("a full pass removed a folder that is not an album's: %v", err)
	}
	f.copied(t, f.album(t, "Album"))
}

func TestLocalArtNeverWritesIntoALibrary(t *testing.T) {
	f := newArtFixture(t)
	f.staticDir = filepath.Join(f.musicDir, "static")
	f.track(t, "Band/Album/01.flac", "Album")
	f.image(t, "Band/Album/cover.jpg", jpegBytes)
	f.scan(t)

	if f.album(t, "Album").coverLocal.Valid {
		t.Fatal("album art was copied into the library")
	}
	_, err := os.Stat(filepath.Join(f.staticDir, "local"))
	if !os.IsNotExist(err) {
		t.Fatalf("the stage wrote into the library: %v", err)
	}
}

func TestLocalArtRefusesALinkedFolder(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	f.image(t, "Band/Album/cover.jpg", jpegBytes)
	elsewhere := t.TempDir()
	err := os.Symlink(elsewhere, filepath.Join(f.staticDir, "local"))
	if err != nil {
		t.Fatal(err)
	}
	f.scan(t)

	if f.album(t, "Album").coverLocal.Valid {
		t.Fatal("album art was copied through a symlink")
	}
	if f.s.Status().Lookups.Failed != 1 {
		t.Fatalf("lookups = %+v, want the album failed", f.s.Status().Lookups)
	}
}

func TestLocalArtTriesTheNextSourceWhenOneFails(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album", picture(1, "Cover (front)"))
	f.image(t, "Band/Album/cover.jpg", []byte("not an image"))
	f.scan(t)

	if !bytes.Equal(f.copied(t, f.album(t, "Album")), pngBytes) {
		t.Fatal("an unreadable folder image did not fall back to the embedded picture")
	}
}

func TestLocalArtIsLeftAloneByTheArtworkSyncer(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	f.image(t, "Band/Album/cover.jpg", jpegBytes)
	f.scan(t)
	art := f.album(t, "Album")
	q := f.s.Queries
	ctx := context.Background()

	_, err := f.s.tx.DB.Exec(`UPDATE albums SET cover_source = 'https://covers.example/a.jpg', spotify_id = 'abc' WHERE id = ?`, art.id)
	if err != nil {
		t.Fatal(err)
	}
	n, err := q.SetAlbumCoverArtwork(ctx, database.SetAlbumCoverArtworkParams{
		ID: art.id, Value: helpers.NullString("/api/static/albums/abc/album_cover.jpg?v=1"), Source: helpers.NullString("https://covers.example/a.jpg"), Key: "abc",
	})
	if err != nil || n != 0 {
		t.Fatalf("the syncer pointed an album with art of its own at a download: %d rows, %v", n, err)
	}
	_, err = q.RevertAlbumCoverArtwork(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, list := range []func() (int, error){
		func() (int, error) {
			rows, err := q.ListAlbumArtwork(ctx, database.ListAlbumArtworkParams{PageSize: 10})
			return len(rows), err
		},
		func() (int, error) {
			rows, err := q.ListPendingAlbumArtwork(ctx, database.ListPendingAlbumArtworkParams{PageSize: 10})
			return len(rows), err
		},
		func() (int, error) {
			rows, err := q.ListAlbumArtworkInFolders(ctx, `["abc"]`)
			return len(rows), err
		},
	} {
		n, err := list()
		if err != nil || n != 0 {
			t.Fatalf("the syncer lists an album with art of its own: %d rows, %v", n, err)
		}
	}
	if f.album(t, "Album").cover != art.coverLocal {
		t.Fatal("the album's own cover did not survive the syncer's writes")
	}
}

func TestLocalArtStageStoppedByCancelRecordsNothing(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album", picture(1, ""))
	f.s.StaticDir = func() string { return "" }
	f.scan(t)
	art := f.album(t, "Album")
	f.s.StaticDir = func() string { return f.staticDir }

	ctx, cancel := context.WithCancel(context.Background())
	f.pictures.hook = cancel
	rest := f.s.runLookups(ctx, lookupRequest{albums: map[int64]bool{art.id: true}})
	if f.album(t, "Album").coverLocal.Valid {
		t.Fatal("a canceled pass recorded a cover")
	}
	if !rest.albums[art.id] {
		t.Fatalf("a canceled pass handed back %+v, want the album it stopped on", rest)
	}
}

func TestLocalArtCopiesIntoANewStaticDirectory(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	f.image(t, "Band/Album/cover.jpg", jpegBytes)
	f.scan(t)

	f.staticDir = t.TempDir()
	f.s.RequestLookups()
	f.wait(t)
	if !bytes.Equal(f.copied(t, f.album(t, "Album")), jpegBytes) {
		t.Fatal("the copy was not made in the new static directory")
	}
}

func itoa(id int64) string {
	return strconv.FormatInt(id, 10)
}

// skipIfRoot skips a test that makes a file or folder unreadable with mode 0,
// which does not restrict root.
func skipIfRoot(t *testing.T) {
	t.Helper()
	isRoot := os.Geteuid() == 0
	if isRoot {
		t.Skip("file permissions do not restrict root")
	}
}

func TestLocalArtKeepsTheCopyWhileTheFolderCannotBeRead(t *testing.T) {
	for _, hide := range []string{"unreadable", "missing"} {
		t.Run(hide, func(t *testing.T) {
			f := newArtFixture(t)
			f.track(t, "Band/Album/01.flac", "Album")
			f.image(t, "Band/Album/cover.jpg", jpegBytes)
			f.scan(t)
			before := f.album(t, "Album")

			folder := filepath.Join(f.musicDir, "Band", "Album")
			if hide == "unreadable" {
				skipIfRoot(t)
				err := os.Chmod(folder, 0)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(folder, 0o755) })
			} else {
				err := os.Rename(filepath.Join(f.musicDir, "Band"), filepath.Join(f.musicDir, "Elsewhere"))
				if err != nil {
					t.Fatal(err)
				}
			}
			f.s.runLookups(context.Background(), lookupRequest{full: true})
			after := f.album(t, "Album")
			if after != before {
				t.Fatalf("album = %+v with its folder %s, want the copy kept: %+v", after, hide, before)
			}
			if f.s.Status().Lookups.Failed != 1 {
				t.Fatalf("lookups = %+v, want the album failed", f.s.Status().Lookups)
			}
		})
	}
}

func TestLocalArtCopiesAgainInAStaticDirectoryUsedBefore(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	image := f.image(t, "Band/Album/cover.jpg", jpegBytes)
	f.scan(t)
	first := f.staticDir

	f.staticDir = t.TempDir()
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	changed := append(append([]byte{}, jpegBytes...), []byte(" changed")...)
	err := os.WriteFile(image, changed, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Minute)
	err = os.Chtimes(image, future, future)
	if err != nil {
		t.Fatal(err)
	}
	f.s.runLookups(context.Background(), lookupRequest{full: true})

	f.staticDir = first
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	if !bytes.Equal(f.copied(t, f.album(t, "Album")), changed) {
		t.Fatal("the old directory's stale copy was taken for current")
	}
}

func TestLocalArtDoesNotCopyAFallbackAgainEachPass(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album", picture(1, "Cover (front)"))
	f.image(t, "Band/Album/cover.jpg", []byte("not an image"))
	f.scan(t)
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	if f.pictures.callCount() != 1 {
		t.Fatalf("extracted %d times, want once: an unchanged fallback is kept", f.pictures.callCount())
	}
}

func TestLocalArtStopsWhenTheLibraryRootsChange(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "One/First/01.flac", "First", picture(1, ""))
	f.track(t, "Two/Second/01.flac", "Second", picture(1, ""))
	f.s.StaticDir = func() string { return "" }
	f.scan(t)
	f.s.StaticDir = func() string { return f.staticDir }

	var mu sync.Mutex
	roots := []string{f.musicDir}
	f.s.LibraryDirs = func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(roots)
	}
	f.pictures.hook = func() {
		mu.Lock()
		roots = append(roots, filepath.Join(f.staticDir, "local"))
		mu.Unlock()
	}
	rest := f.s.runLookups(context.Background(), lookupRequest{full: true})
	if !rest.full {
		t.Fatalf("a pass stopped by new roots handed back %+v, want a full pass", rest)
	}
	if f.album(t, "First").coverLocal.Valid || f.album(t, "Second").coverLocal.Valid {
		t.Fatal("a pass wrote after the library roots changed")
	}
	copies, _ := filepath.Glob(filepath.Join(f.staticDir, "local", "albums", "*", "cover-*"))
	if len(copies) != 0 {
		t.Fatalf("a pass wrote %v after the library roots changed", copies)
	}
}

func TestLocalArtStopsWhenTheStaticDirectoryLinkIsRetargeted(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "One/First/01.flac", "First", picture(1, ""))
	f.s.StaticDir = func() string { return "" }
	f.scan(t)

	link := filepath.Join(t.TempDir(), "static")
	err := os.Symlink(f.staticDir, link)
	if err != nil {
		t.Fatal(err)
	}
	f.s.StaticDir = func() string { return link }
	other := t.TempDir()
	var once sync.Once
	f.pictures.hook = func() {
		once.Do(func() {
			err := os.Remove(link)
			if err == nil {
				err = os.Symlink(other, link)
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
	rest := f.s.runLookups(context.Background(), lookupRequest{full: true})
	if !rest.full || rest.after != 0 {
		t.Fatalf("a pass stopped by a retargeted static directory handed back %+v, want a full pass from the first album", rest)
	}
	if f.album(t, "First").coverLocal.Valid {
		t.Fatal("a pass published a copy after the static directory link moved")
	}
}

// A pass stopped by a settings change starts over: the albums it read
// before the stop hold copies in the directory it checked, which a
// retargeted static_dir link no longer serves.
func TestLocalArtPassStoppedBySettingsStartsOver(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "One/First/01.flac", "First", picture(1, ""))
	f.track(t, "Two/Second/01.flac", "Second", picture(1, ""))
	f.s.StaticDir = func() string { return "" }
	f.scan(t)

	link := filepath.Join(t.TempDir(), "static")
	err := os.Symlink(f.staticDir, link)
	if err != nil {
		t.Fatal(err)
	}
	f.s.StaticDir = func() string { return link }
	other := t.TempDir()
	calls := 0
	var mu sync.Mutex
	f.pictures.hook = func() {
		mu.Lock()
		defer mu.Unlock()
		calls++
		// The second album's extraction: the first album already has its
		// copy in the directory the pass checked.
		if calls != 2 {
			return
		}
		err := os.Remove(link)
		if err == nil {
			err = os.Symlink(other, link)
		}
		if err != nil {
			t.Error(err)
		}
	}
	rest := f.s.runLookups(context.Background(), lookupRequest{full: true})
	if !f.album(t, "First").coverLocal.Valid {
		t.Fatal("the first album was not copied before the link moved")
	}
	if !rest.full || rest.after != 0 {
		t.Fatalf("handed back %+v, want a full pass from the first album", rest)
	}
	f.s.runLookups(context.Background(), rest)
	first := f.album(t, "First")
	if !first.coverLocal.Valid {
		t.Fatal("the next pass did not copy the first album again")
	}
	rel := strings.TrimPrefix(strings.SplitN(first.coverLocal.String, "?", 2)[0], helpers.STATIC_URL_PREFIX)
	_, err = os.Stat(filepath.Join(other, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("the first album's copy is not in the directory the link leads to now: %v", err)
	}
}

func TestRemoveUnderStaysInTheStaticDirectory(t *testing.T) {
	staticDir := t.TempDir()
	elsewhere := t.TempDir()
	media := scannertest.WriteFile(t, filepath.Join(elsewhere, "albums", "5", "01.flac"), "audio")
	err := os.Symlink(elsewhere, filepath.Join(staticDir, "local"))
	if err != nil {
		t.Fatal(err)
	}

	err = removeUnder(staticDir, filepath.Join(localCoverDir, "5"))
	if err == nil {
		t.Fatal("removeUnder followed a symlink out of the static directory")
	}
	removeOtherFiles(staticDir, filepath.Join(localCoverDir, "5"), "keep.jpg")
	_, err = os.Stat(media)
	if err != nil {
		t.Fatalf("a removal reached through a swapped folder: %v", err)
	}
}

// os.Root follows a link that stays inside the static directory, so the
// managed folders are opened one by one and a linked one is refused.
func TestRemovalsRefuseALinkInsideTheStaticDirectory(t *testing.T) {
	staticDir := t.TempDir()
	media := scannertest.WriteFile(t, filepath.Join(staticDir, "media", "5", "01.flac"), "audio")
	albums := filepath.Join(staticDir, localCoverDir)
	err := os.MkdirAll(albums, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	err = os.Symlink(filepath.Join("..", "..", "media", "5"), filepath.Join(albums, "5"))
	if err != nil {
		t.Fatal(err)
	}

	removeOtherFiles(staticDir, filepath.Join(localCoverDir, "5"), "keep.jpg")
	_, err = os.Stat(media)
	if err != nil {
		t.Fatalf("stale-copy cleanup followed a link inside the static directory: %v", err)
	}
	err = removeUnder(staticDir, filepath.Join(localCoverDir, "5"))
	if err != nil {
		t.Fatalf("removeUnder: %v", err)
	}
	_, err = os.Stat(media)
	if err != nil {
		t.Fatalf("removeUnder followed a link inside the static directory: %v", err)
	}
	_, err = os.Lstat(filepath.Join(albums, "5"))
	if !os.IsNotExist(err) {
		t.Fatalf("the link itself was not removed: %v", err)
	}

	err = removeUnder(t.TempDir(), filepath.Join(localCoverDir, "7"))
	if err != nil {
		t.Fatalf("removeUnder of a folder already gone: %v", err)
	}

	// A real managed folder is still cleaned.
	stale := scannertest.WriteFile(t, filepath.Join(albums, "6", "cover-old.jpg"), "old")
	kept := scannertest.WriteFile(t, filepath.Join(albums, "6", "keep.jpg"), "new")
	removeOtherFiles(staticDir, filepath.Join(localCoverDir, "6"), "keep.jpg")
	_, err = os.Stat(stale)
	if !os.IsNotExist(err) {
		t.Fatalf("the stale copy survived: %v", err)
	}
	_, err = os.Stat(kept)
	if err != nil {
		t.Fatalf("the kept copy was removed: %v", err)
	}
}

func TestLocalArtTreatsALoneDiscLikeFolderAsTheAlbum(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Sabbath/Vol. 4/01.flac", "Vol. 4")
	f.image(t, "Sabbath/Vol. 4/cover.jpg", jpegBytes)
	f.image(t, "Sabbath/folder.jpg", pngBytes)
	f.scan(t)
	if !bytes.Equal(f.copied(t, f.album(t, "Vol. 4")), jpegBytes) {
		t.Fatal("an album named like a disc took its artist folder's image")
	}
}

func TestLocalArtSkippedStageReadsNoAlbum(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	f.s.StaticDir = func() string { return "" }
	f.scan(t)
	status := f.s.Status().Lookups
	if status.Total != 0 || status.Processed != 0 {
		t.Fatalf("lookups = %+v, want no album read by a stage that cannot run", status)
	}
}

func TestLookupsOfSomeAlbumsAddTheirFolderNeighbors(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	f.track(t, "Band/Album/02.flac", "Stray")
	f.track(t, "Band/Other/01.flac", "Other")
	f.track(t, "Multi/Set/CD1/01.flac", "Set")
	f.track(t, "Multi/Set/CD2/01.flac", "Set Bonus")
	f.scan(t)

	ids, err := f.s.withNeighborAlbums(context.Background(), []int64{f.album(t, "Stray").id, f.album(t, "Set Bonus").id})
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{f.album(t, "Album").id, f.album(t, "Stray").id, f.album(t, "Set").id, f.album(t, "Set Bonus").id}
	slices.Sort(want)
	if !slices.Equal(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
}

func TestLocalArtGivesEachVersionANameOfItsOwn(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	image := f.image(t, "Band/Album/cover.jpg", jpegBytes)
	f.scan(t)
	first := f.album(t, "Album")

	changed := append(append([]byte{}, jpegBytes...), []byte(" changed")...)
	err := os.WriteFile(image, changed, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Minute)
	err = os.Chtimes(image, future, future)
	if err != nil {
		t.Fatal(err)
	}
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	second := f.album(t, "Album")
	firstName, _, _ := strings.Cut(first.coverLocal.String, "?")
	secondName, _, _ := strings.Cut(second.coverLocal.String, "?")
	if firstName == secondName {
		t.Fatalf("a new version of a .jpg reused the name %q", firstName)
	}
	if !bytes.Equal(f.copied(t, second), changed) {
		t.Fatal("the new copy does not hold the new bytes")
	}
	copies, _ := filepath.Glob(filepath.Join(f.staticDir, "local", "albums", itoa(second.id), "*"))
	if len(copies) != 1 {
		t.Fatalf("the album folder holds %v, want only the new copy", copies)
	}
}

func TestLocalArtSkipsAnImageItCannotLookAt(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	f.image(t, "Band/Album/folder.png", pngBytes)
	locked := filepath.Join(t.TempDir(), "locked")
	scannertest.WriteFile(t, filepath.Join(locked, "cover.jpg"), "hidden")
	err := os.Symlink(filepath.Join(locked, "cover.jpg"), filepath.Join(f.musicDir, "Band", "Album", "cover.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	skipIfRoot(t)
	err = os.Chmod(locked, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	f.scan(t)
	if !bytes.Equal(f.copied(t, f.album(t, "Album")), pngBytes) {
		t.Fatal("an image that cannot be looked at kept the album from its next one")
	}
}

func TestLocalArtShowsTheProviderCoverWhenTheCopyIsGoneAndTheFolderUnreadable(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	f.image(t, "Band/Album/cover.jpg", jpegBytes)
	f.scan(t)
	art := f.album(t, "Album")
	_, err := f.s.tx.DB.Exec(`UPDATE albums SET cover_source = 'https://covers.example/a.jpg' WHERE id = ?`, art.id)
	if err != nil {
		t.Fatal(err)
	}

	folder := filepath.Join(f.musicDir, "Band", "Album")
	skipIfRoot(t)
	err = os.Chmod(folder, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(folder, 0o755) })
	f.staticDir = t.TempDir()
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	moved := f.album(t, "Album")
	if moved.coverLocal.Valid || moved.cover.String != "https://covers.example/a.jpg" {
		t.Fatalf("album = %+v, want the provider cover while the copy cannot be made again", moved)
	}

	err = os.Chmod(folder, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	if !bytes.Equal(f.copied(t, f.album(t, "Album")), jpegBytes) {
		t.Fatal("the copy was not made again once the folder could be read")
	}
}

// A merged-away album's Apple type moves to its owner even when the owner
// holds a metadata row for its local cover alone; its Spotify values, which
// describe its own Spotify match, stay behind.
func TestAlbumMergeKeepsTheFallbackDateBesideALocalCover(t *testing.T) {
	s := setupMusicScanner(t)
	ctx := context.Background()
	db := s.tx.DB
	for _, query := range []string{
		`INSERT INTO albums (id, title, sort_title) VALUES (1, 'Owner', 'owner'), (2, 'Redundant', 'redundant'), (3, 'Dated', 'dated')`,
		`INSERT INTO music_album_metadata (album_id, local_cover_fingerprint) VALUES (1, 'abc')`,
		`INSERT INTO music_album_metadata (album_id, apple_album_type, spotify_date, local_cover_fingerprint) VALUES (2, 'single', '2001-02-03', NULL), (3, 'album', NULL, 'def')`,
	} {
		_, err := db.Exec(query)
		if err != nil {
			t.Fatal(err)
		}
	}
	err := s.Queries.MoveMusicAlbumFallback(ctx, database.MoveMusicAlbumFallbackParams{Owner: 1, Redundant: 2})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Queries.MoveMusicAlbumFallback(ctx, database.MoveMusicAlbumFallbackParams{Owner: 3, Redundant: 2})
	if err != nil {
		t.Fatal(err)
	}
	var owner, typed, ownerFingerprint string
	var ownerDate sql.NullString
	err = db.QueryRow(`SELECT apple_album_type, spotify_date, local_cover_fingerprint FROM music_album_metadata WHERE album_id = 1`).Scan(&owner, &ownerDate, &ownerFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	err = db.QueryRow(`SELECT apple_album_type FROM music_album_metadata WHERE album_id = 3`).Scan(&typed)
	if err != nil {
		t.Fatal(err)
	}
	if owner != "single" || ownerDate.Valid || ownerFingerprint != "abc" || typed != "album" {
		t.Fatalf("owner type %q date %v fingerprint %q, typed owner %q; want the moved type, no Spotify date, the fingerprint kept, the own type kept", owner, ownerDate, ownerFingerprint, typed)
	}
}

func TestLocalArtCopiesAnImageOnceItCanBeOpened(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album", picture(1, ""))
	image := f.image(t, "Band/Album/cover.jpg", jpegBytes)
	skipIfRoot(t)
	err := os.Chmod(image, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.scan(t)
	if !bytes.Equal(f.copied(t, f.album(t, "Album")), pngBytes) {
		t.Fatal("an image that cannot be opened did not give way to the embedded picture")
	}
	err = os.Chmod(image, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	if !bytes.Equal(f.copied(t, f.album(t, "Album")), jpegBytes) {
		t.Fatal("the image was not copied once it could be opened")
	}
}

func TestLocalArtKeepsTheCopyWhileTheStaticDirectoryCannotBeRead(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	f.image(t, "Band/Album/cover.jpg", jpegBytes)
	f.scan(t)
	before := f.album(t, "Album")

	folder := filepath.Join(f.musicDir, "Band", "Album")
	copies := filepath.Join(f.staticDir, "local", "albums", itoa(before.id))
	skipIfRoot(t)
	for _, dir := range []string{folder, copies} {
		err := os.Chmod(dir, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	}
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	if after := f.album(t, "Album"); after != before {
		t.Fatalf("album = %+v, want the copy kept while neither side can be read: %+v", after, before)
	}
}

// A full pass a scan interrupts resumes above the last album it read, so
// runs of changes arriving one after another never send it back to the
// start.
func TestLocalArtFullPassResumesWhereAPauseStoppedIt(t *testing.T) {
	f := newArtFixture(t)
	for _, album := range []string{"A", "B", "C"} {
		f.track(t, "Band/"+album+"/01.flac", album, picture(1, ""))
	}
	f.s.StaticDir = func() string { return "" }
	f.scan(t)
	f.s.StaticDir = func() string { return f.staticDir }

	ctx, cancel := context.WithCancel(context.Background())
	f.pictures.hook = func() {
		if f.pictures.callCount() == 2 {
			cancel()
		}
	}
	rest := f.s.runLookups(ctx, lookupRequest{full: true})
	first := f.album(t, "A")
	if !rest.full || rest.after != first.id {
		t.Fatalf("an interrupted pass handed back %+v, want a full pass after album %d", rest, first.id)
	}

	f.pictures.hook = nil
	rest.merge(albumsRequest([]int64{f.album(t, "C").id}))
	left := f.s.runLookups(context.Background(), rest)
	if !left.empty() {
		t.Fatalf("the resumed pass left %+v", left)
	}
	if f.pictures.callCount() != 4 {
		t.Fatalf("extracted %d times, want 4: A once, B twice (interrupted, then again), C once", f.pictures.callCount())
	}
	for _, album := range []string{"A", "B", "C"} {
		if !f.album(t, album).coverLocal.Valid {
			t.Fatalf("album %s has no cover after the resumed pass", album)
		}
	}
}

func TestLocalArtKeepsTheCopyWhenTheTracksAreGone(t *testing.T) {
	f := newArtFixture(t)
	track := f.track(t, "Band/Album/01.flac", "Album")
	image := f.image(t, "Band/Album/cover.jpg", jpegBytes)
	f.scan(t)
	before := f.album(t, "Album")

	// A disk mounted on the album's folder that is not mounted: the folder
	// is there and empty.
	for _, path := range []string{track, image} {
		err := os.Remove(path)
		if err != nil {
			t.Fatal(err)
		}
	}
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	if after := f.album(t, "Album"); after != before {
		t.Fatalf("album = %+v with its tracks gone, want the copy kept: %+v", after, before)
	}
}

func TestLocalArtTriesABetterSourceAgainAfterAFailureThatMayPass(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album", picture(1, ""))
	f.track(t, "Band/Album/02.flac", "Album", picture(1, ""))
	f.pictures.failing = map[string]error{"01.flac": errors.New("ffmpeg timed out")}
	f.scan(t)
	if !f.album(t, "Album").coverLocal.Valid {
		t.Fatal("the second track's picture was not used")
	}

	calls := f.pictures.callCount()
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	if got := f.pictures.calls[calls]; got != "01.flac#1" {
		t.Fatalf("the next pass extracted %q first, want the better source tried again", got)
	}

	// A source that fails for its content is not retried.
	f.pictures.failing = map[string]error{"01.flac": helpers.ErrUnsupportedImageType}
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	calls = f.pictures.callCount()
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	if f.pictures.callCount() != calls {
		t.Fatalf("a pass extracted %d more times, want none once the fallback is settled", f.pictures.callCount()-calls)
	}
}

func TestLocalArtKeepsTheCopyWhenATrackLinkLeadsNowhere(t *testing.T) {
	f := newArtFixture(t)
	elsewhere := filepath.Join(t.TempDir(), "disk")
	scannertest.WriteFile(t, filepath.Join(elsewhere, "01.flac"), "audio")
	link := filepath.Join(f.musicDir, "Band", "Album", "01.flac")
	err := os.MkdirAll(filepath.Dir(link), 0o755)
	if err != nil {
		t.Fatal(err)
	}
	err = os.Symlink(filepath.Join(elsewhere, "01.flac"), link)
	if err != nil {
		t.Fatal(err)
	}
	f.probes[link] = testMusicMetadataWithTags(ffprobe.FormatTags{Title: "01", Artist: "Art Band", Album: "Album", Track: "1"})
	image := f.image(t, "Band/Album/cover.jpg", jpegBytes)
	f.scan(t)
	before := f.album(t, "Album")
	if !before.coverLocal.Valid {
		t.Fatal("no copy to keep")
	}

	err = os.RemoveAll(elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	err = os.Remove(image)
	if err != nil {
		t.Fatal(err)
	}
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	if after := f.album(t, "Album"); after != before {
		t.Fatalf("album = %+v with its track's disk away, want the copy kept: %+v", after, before)
	}
}

func TestLocalArtDoesNotRewriteTheCopyItKeeps(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album", picture(1, ""))
	f.track(t, "Band/Album/02.flac", "Album", picture(1, ""))
	f.pictures.failing = map[string]error{"01.flac": errors.New("ffmpeg timed out")}
	f.scan(t)
	art := f.album(t, "Album")
	rest := strings.TrimPrefix(art.coverLocal.String, helpers.STATIC_URL_PREFIX)
	rel, _, _ := strings.Cut(rest, "?v=")
	path := filepath.Join(f.staticDir, filepath.FromSlash(rel))
	past := time.Now().Add(-time.Hour)
	err := os.Chtimes(path, past, past)
	if err != nil {
		t.Fatal(err)
	}
	// A filesystem may round the time set; compare with what it kept.
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	// The retried pass copies the same fallback bytes again.
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(before.ModTime()) {
		t.Fatal("the file behind the album's URL was written again")
	}
	if f.album(t, "Album") != art {
		t.Fatal("the album changed though its copy did not")
	}
}

// A full pass paused before a static_dir link moved starts over: the albums
// up to its cursor hold copies in the directory the link led to before.
func TestLocalArtResumedPassStartsOverWhenTheStaticDirectoryMoved(t *testing.T) {
	for _, moved := range []bool{false, true} {
		t.Run(strconv.FormatBool(moved), func(t *testing.T) {
			f := newArtFixture(t)
			for _, album := range []string{"A", "B"} {
				f.track(t, "Band/"+album+"/01.flac", album, picture(1, ""))
			}
			f.s.StaticDir = func() string { return "" }
			f.scan(t)
			f.s.StaticDir = func() string { return f.staticDir }

			dir, err := helpers.ResolvedPath(f.staticDir)
			if err != nil {
				t.Fatal(err)
			}
			if moved {
				dir = t.TempDir()
			}
			f.s.runLookups(context.Background(), lookupRequest{full: true, after: f.album(t, "A").id, dir: dir})
			if got := f.album(t, "A").coverLocal.Valid; got != moved {
				t.Fatalf("album A below the cursor copied = %v, want %v", got, moved)
			}
			if !f.album(t, "B").coverLocal.Valid {
				t.Fatal("album B above the cursor was not copied")
			}
		})
	}
}

// A static_dir link moved after the last album's check, which an unchanged
// album never reaches, still stops the pass before it reports success.
func TestLocalArtPassChecksTheStaticDirectoryBeforeItEnds(t *testing.T) {
	for _, full := range []bool{false, true} {
		t.Run(strconv.FormatBool(full), func(t *testing.T) {
			f := newArtFixture(t)
			f.track(t, "Band/Album/01.flac", "Album")
			f.image(t, "Band/Album/cover.jpg", jpegBytes)
			link := filepath.Join(t.TempDir(), "static")
			err := os.Symlink(f.staticDir, link)
			if err != nil {
				t.Fatal(err)
			}
			f.s.StaticDir = func() string { return link }
			f.scan(t)
			art := f.album(t, "Album")
			if !art.coverLocal.Valid {
				t.Fatal("the album was not copied")
			}

			// Moved once the stage has resolved the link and read the roots.
			var once sync.Once
			f.s.LibraryDirs = func() []string {
				once.Do(func() {
					err := os.Remove(link)
					if err == nil {
						err = os.Symlink(t.TempDir(), link)
					}
					if err != nil {
						t.Error(err)
					}
				})
				return []string{f.musicDir}
			}
			request := albumsRequest([]int64{art.id})
			if full {
				request = lookupRequest{full: true}
			}
			rest := f.s.runLookups(context.Background(), request)
			if !rest.full || rest.after != 0 {
				t.Fatalf("a pass whose static directory moved handed back %+v, want a full pass from the first album", rest)
			}
		})
	}
}

func TestLocalArtPruneTriesEveryOrphanFolder(t *testing.T) {
	skipIfRoot(t)
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	f.image(t, "Band/Album/cover.jpg", jpegBytes)
	f.scan(t)
	albums := filepath.Join(f.staticDir, localCoverDir)
	// Folder 2 cannot be emptied; folder 3, after it, can.
	stuck := scannertest.WriteFile(t, filepath.Join(albums, "2", "inner", "cover-old.jpg"), "old")
	scannertest.WriteFile(t, filepath.Join(albums, "3", "cover-old.jpg"), "old")
	err := os.Chmod(filepath.Dir(stuck), 0o500)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(stuck), 0o755) })

	art := &localArt{staticDir: f.staticDir, roots: []string{f.musicDir}, current: func() bool { return true }, owners: map[string]int64{}}
	removed, err := f.s.pruneLocalCovers(context.Background(), art)
	if err == nil {
		t.Fatal("a folder that could not be removed was not reported")
	}
	if removed != 1 {
		t.Fatalf("removed %d folders, want 1", removed)
	}
	_, err = os.Stat(filepath.Join(albums, "3"))
	if !os.IsNotExist(err) {
		t.Fatalf("the folder after the stuck one was not removed: %v", err)
	}
}

// A tag editor can replace a track's picture and keep its size and times;
// the content digest the scan stored still tells the copy is stale.
func TestLocalArtFollowsAnEmbeddedPictureReplacedInPlace(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album", picture(1, ""))
	f.scan(t)
	if !bytes.Equal(f.copied(t, f.album(t, "Album")), pngBytes) {
		t.Fatal("the embedded picture was not copied")
	}

	f.pictures.picture = jpegBytes
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	if !bytes.Equal(f.copied(t, f.album(t, "Album")), pngBytes) {
		t.Fatal("a track the scan found unchanged was extracted again")
	}
	_, err := f.s.tx.DB.Exec(`UPDATE track_file_fingerprints SET sha256 = randomblob(32)`)
	if err != nil {
		t.Fatal(err)
	}
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	if !bytes.Equal(f.copied(t, f.album(t, "Album")), jpegBytes) {
		t.Fatal("a track whose content changed kept the old picture's copy")
	}
}

func TestLocalArtFollowsAFolderImageReplacedWithTheSameSizeAndTime(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	image := f.image(t, "Band/Album/cover.jpg", jpegBytes)
	f.scan(t)
	info, err := os.Stat(image)
	if err != nil {
		t.Fatal(err)
	}

	replacement := bytes.Clone(jpegBytes)
	replacement[len(replacement)-1] ^= 0xff
	staged := f.image(t, "Band/Album/staged", replacement)
	err = os.Chtimes(staged, info.ModTime(), info.ModTime())
	if err == nil {
		err = os.Rename(staged, image)
	}
	if err != nil {
		t.Fatal(err)
	}
	f.s.runLookups(context.Background(), lookupRequest{full: true})
	if !bytes.Equal(f.copied(t, f.album(t, "Album")), replacement) {
		t.Fatal("an image replaced with the same size and modification time kept the old copy")
	}
}

func TestLocalArtExtractsOutsideTheStaticDirectory(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album", picture(1, ""))
	var dest string
	f.s.Pictures = extractorFunc(func(ctx context.Context, source string, index int, path string) error {
		dest = path
		return f.pictures.ExtractAttachedPicture(ctx, source, index, path)
	})
	f.scan(t)
	if !f.album(t, "Album").coverLocal.Valid {
		t.Fatal("the embedded picture was not copied")
	}
	rel, err := filepath.Rel(f.staticDir, dest)
	if err != nil || !strings.HasPrefix(rel, "..") {
		t.Fatalf("FFmpeg wrote to %s, inside the static directory", dest)
	}
	_, err = os.Stat(filepath.Dir(dest))
	if !os.IsNotExist(err) {
		t.Fatalf("the staging folder %s was left behind: %v", filepath.Dir(dest), err)
	}
}

type extractorFunc func(ctx context.Context, source string, index int, dest string) error

func (f extractorFunc) ExtractAttachedPicture(ctx context.Context, source string, index int, dest string) error {
	return f(ctx, source, index, dest)
}

// A managed folder swapped for a link, even one to a folder elsewhere in the
// static directory, takes no write.
func TestSaveManagedCopyRefusesALinkInsideTheStaticDirectory(t *testing.T) {
	staticDir := t.TempDir()
	media := filepath.Join(staticDir, "media", "5")
	err := os.MkdirAll(media, 0o755)
	if err == nil {
		err = os.MkdirAll(filepath.Join(staticDir, localCoverDir), 0o755)
	}
	if err == nil {
		err = os.Symlink(filepath.Join("..", "..", "media", "5"), filepath.Join(staticDir, localCoverDir, "5"))
	}
	if err != nil {
		t.Fatal(err)
	}

	_, err = saveManagedCopy(staticDir, filepath.Join(localCoverDir, "5"), "cover-1", jpegBytes)
	if !errors.Is(err, errLinkedLocalCoverDir) {
		t.Fatalf("saveManagedCopy through a link: %v, want errLinkedLocalCoverDir", err)
	}
	entries, _ := os.ReadDir(media)
	if len(entries) != 0 {
		t.Fatalf("a write followed the link: %v", entries)
	}

	name, err := saveManagedCopy(staticDir, filepath.Join(localCoverDir, "6"), "cover-1", jpegBytes)
	if err != nil || name != "cover-1.jpg" {
		t.Fatalf("saveManagedCopy into a new folder = %q, %v", name, err)
	}
	entries, _ = os.ReadDir(filepath.Join(staticDir, localCoverDir, "6"))
	if len(entries) != 1 {
		t.Fatalf("the folder holds %v, want only the copy", entries)
	}
}

// The cursor of a resumed pass is checked against the directory its stage
// works in: a link moved between the two cannot skip the albums below it.
func TestLocalArtResumedPassChecksTheDirectoryItWritesTo(t *testing.T) {
	f := newArtFixture(t)
	for _, album := range []string{"A", "B"} {
		f.track(t, "Band/"+album+"/01.flac", album, picture(1, ""))
	}
	f.s.StaticDir = func() string { return "" }
	f.scan(t)

	link := filepath.Join(t.TempDir(), "static")
	err := os.Symlink(f.staticDir, link)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := helpers.ResolvedPath(link)
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	calls := 0
	var mu sync.Mutex
	// The link moves on the second read of the setting, after the first
	// one was resolved.
	f.s.StaticDir = func() string {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls == 2 {
			err := os.Remove(link)
			if err == nil {
				err = os.Symlink(other, link)
			}
			if err != nil {
				t.Error(err)
			}
		}
		return link
	}
	rest := f.s.runLookups(context.Background(), lookupRequest{full: true, after: f.album(t, "A").id, dir: dir})
	if !rest.full || rest.after != 0 {
		t.Fatalf("a pass whose link moved under it handed back %+v, want a full pass from the first album", rest)
	}
	f.s.runLookups(context.Background(), rest)
	first := f.album(t, "A")
	if !first.coverLocal.Valid {
		t.Fatal("album A below the cursor was never copied")
	}
	rel := strings.TrimPrefix(strings.SplitN(first.coverLocal.String, "?", 2)[0], helpers.STATIC_URL_PREFIX)
	_, err = os.Stat(filepath.Join(other, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("album A's copy is not in the directory the link leads to now: %v", err)
	}
}

// A FIFO in a cover file's place fails the read at once instead of holding
// the worker until something writes to it.
func TestReadCappedRefusesAFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cover.jpg")
	err := syscall.Mkfifo(path, 0o600)
	if err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := readCapped(path, maxLocalCoverSize)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("read a FIFO as a cover")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readCapped blocked on a FIFO")
	}
}
