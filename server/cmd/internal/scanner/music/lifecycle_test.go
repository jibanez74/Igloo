package music

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/itunes"
	"igloo/cmd/internal/must"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/scannertest"

	"github.com/mattn/go-sqlite3"
)

func TestRunMusicScanLogsCancellationFromFinalPartialBatch(t *testing.T) {
	app := setupMusicScanner(t)

	musicDir := t.TempDir()
	trackPath := filepath.Join(musicDir, "Canceled Track.m4a")
	scannertest.WriteFile(t, trackPath, "test")

	ctx, cancel := context.WithCancel(context.Background())
	ffprobeStub := &scannertest.CountingProbe{Hook: func(context.Context, string) (*ffprobe.FfprobeResult, error) {
		cancel()
		return nil, context.Canceled
	}}
	logger := &scannertest.Logger{}
	app.ScanContext = ctx
	app.Ffprobe = ffprobeStub
	app.Logger = logger
	app.CurrentMusicDirectory = func() sql.NullString {
		return sql.NullString{String: musicDir, Valid: true}
	}

	app.scan(app.CurrentMusicDirectory().String)

	if ffprobeStub.Calls() != 1 {
		t.Fatalf("audio metadata calls = %d, want 1", ffprobeStub.Calls())
	}

	assertMusicInterrupted(t, app)
	if scannertest.CountRows(t, app.tx.DB, "SELECT count(*) FROM tracks") != 0 {
		t.Fatal("canceled scan persisted the track")
	}
}

func TestRunMusicScanWalksAudioFilesAndSkipsUnchangedFiles(t *testing.T) {
	app := setupMusicScanner(t)

	musicDir := t.TempDir()
	m4aPath := filepath.Join(musicDir, "Album", "Track One.m4a")
	mp3Path := filepath.Join(musicDir, "Album", "Track Two.MP3")
	flacPath := filepath.Join(musicDir, "Nested", "Track Three.flac")
	ignoredPath := filepath.Join(musicDir, "Album", "cover.jpg")

	scannertest.WriteFile(t, m4aPath, "m4a")
	scannertest.WriteFile(t, mp3Path, "mp3")
	scannertest.WriteFile(t, flacPath, "flac")
	scannertest.WriteFile(t, ignoredPath, "jpg")

	ffprobeStub := newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{
		m4aPath: testMusicMetadataWithTags(ffprobe.FormatTags{
			Title:  "Track One",
			Artist: "Walk Artist",
			Album:  "Walk Album",
			Track:  "1/3",
		}),
		mp3Path: testMusicMetadataWithTags(ffprobe.FormatTags{
			Title:  "Track Two",
			Artist: "Walk Artist",
			Album:  "Walk Album",
			Track:  "2/3",
		}),
		flacPath: testMusicMetadataWithTags(ffprobe.FormatTags{
			Title:  "Track Three",
			Artist: "Walk Artist",
			Album:  "Walk Album",
			Track:  "3/3",
		}),
	})
	app.Ffprobe = ffprobeStub
	app.CurrentMusicDirectory = func() sql.NullString {
		return sql.NullString{String: musicDir, Valid: true}
	}

	app.scan(app.CurrentMusicDirectory().String)

	got := scannertest.CountRows(t, app.tx.DB, "SELECT COUNT(*) FROM tracks")
	if got != 3 {
		t.Fatalf("track count after first scan = %d, want 3", got)
	}
	got = scannertest.CountRows(t, app.tx.DB, "SELECT COUNT(*) FROM tracks WHERE file_path = ?", ignoredPath)
	if got != 0 {
		t.Fatalf("ignored file track count = %d, want 0", got)
	}
	if ffprobeStub.totalAudioCalls() != 3 {
		t.Fatalf("audio metadata calls = %d, want 3", ffprobeStub.totalAudioCalls())
	}
	if ffprobeStub.totalMetadataCalls() != 0 {
		t.Fatalf("generic metadata calls = %d, want 0", ffprobeStub.totalMetadataCalls())
	}

	app.scan(app.CurrentMusicDirectory().String)

	if ffprobeStub.totalAudioCalls() != 3 {
		t.Fatalf("audio metadata calls after unchanged rescan = %d, want 3", ffprobeStub.totalAudioCalls())
	}

	scannertest.WriteFile(t, mp3Path, "mp3 changed")
	newSize := int64(len("mp3 changed"))
	ffprobeStub.results[mp3Path] = testMusicMetadataWithTags(ffprobe.FormatTags{
		Title:  "Track Two Updated",
		Artist: "Walk Artist",
		Album:  "Walk Album",
		Track:  "2/3",
	})

	app.scan(app.CurrentMusicDirectory().String)

	if ffprobeStub.totalAudioCalls() != 4 {
		t.Fatalf("audio metadata calls after changed rescan = %d, want 4", ffprobeStub.totalAudioCalls())
	}
	if ffprobeStub.audioCallsFor(mp3Path) != 2 {
		t.Fatalf("changed file audio calls = %d, want 2", ffprobeStub.audioCallsFor(mp3Path))
	}

	var title string
	var size int64
	err := app.tx.DB.QueryRow("SELECT title, size FROM tracks WHERE file_path = ?", mp3Path).Scan(&title, &size)
	must.NoErr(t, err, "get updated track")
	if title != "Track Two Updated" || size != newSize {
		t.Fatalf("updated track title/size = %q/%d, want %q/%d", title, size, "Track Two Updated", newSize)
	}
}

func TestStartRejectsUnconfiguredDirectories(t *testing.T) {
	for _, directory := range []sql.NullString{{}, {String: "/music"}, {Valid: true}} {
		s := New(Dependencies{
			CurrentMusicDirectory: func() sql.NullString { return directory },
		})
		result := s.Start()
		if result.Status != scanner.StartNotConfigured {
			t.Fatalf("Start(%+v) = %+v, want not configured", directory, result)
		}
	}
}

func TestStartReleasesGuard(t *testing.T) {
	s := setupMusicScanner(t)
	directory := t.TempDir()
	s.CurrentMusicDirectory = func() sql.NullString {
		return sql.NullString{String: directory, Valid: true}
	}
	s.launcher.Wait = &sync.WaitGroup{}

	for i := 0; i < 2; i++ {
		result := s.Start()
		if result.Status != scanner.StartStarted {
			t.Fatalf("Start %d = %+v, want started", i, result)
		}
		scannertest.WaitForGroup(t, s.launcher.Wait, 5*time.Second, "music scan")
	}
}

func TestStartCapturesDirectoryAndUsesInstanceGuard(t *testing.T) {
	first := setupMusicScanner(t)
	directory := t.TempDir()
	path := filepath.Join(directory, "track.m4a")
	scannertest.WriteFile(t, path, "audio")
	calls := atomic.Int32{}
	first.CurrentMusicDirectory = func() sql.NullString {
		if calls.Add(1) == 1 {
			return sql.NullString{String: directory, Valid: true}
		}
		return sql.NullString{String: "/changed/music", Valid: true}
	}
	probe := scannertest.NewGateProbe(testMusicMetadata())
	first.Ffprobe = probe
	defer func() { probe.Release(); scannertest.WaitForGroup(t, first.launcher.Wait, 5*time.Second, "music scan") }()
	result := first.Start()
	if result.Status != scanner.StartStarted || result.Directory != directory {
		t.Fatalf("first start: %+v", result)
	}
	got := probe.WaitEntered(t, 5*time.Second, "scan probing the captured directory")
	if got != path || calls.Load() != 1 {
		t.Fatalf("probed %q, directory calls=%d", got, calls.Load())
	}
	result = first.Start()
	if result.Status != scanner.StartAlreadyRunning {
		t.Fatalf("overlapping start: %+v", result)
	}
	second := setupMusicScanner(t)
	second.CurrentMusicDirectory = func() sql.NullString { return sql.NullString{String: directory, Valid: true} }
	second.Ffprobe = &scannertest.CountingProbe{Default: testMusicMetadata()}
	result = second.Start()
	if result.Status != scanner.StartStarted {
		t.Fatalf("independent scanner start: %+v", result)
	}
	scannertest.WaitForGroup(t, second.launcher.Wait, 5*time.Second, "music scan")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	second.ScanContext = ctx
	must.Eq(t, "status after shutdown", second.Start().Status, scanner.StartAlreadyRunning)
	count := scannertest.CountRows(t, second.tx.DB, "SELECT count(*) FROM tracks")
	if count != 1 {
		t.Fatalf("independent scanner wrote %d tracks", count)
	}
}

func TestStartReleasesGuardAfterFailures(t *testing.T) {
	for _, phase := range []string{"index", "walk", "probe"} {
		t.Run(phase, func(t *testing.T) {
			s := setupMusicScanner(t)
			directory := t.TempDir()
			s.CurrentMusicDirectory = func() sql.NullString { return sql.NullString{String: directory, Valid: true} }
			switch phase {
			case "index":
				_, err := s.tx.DB.Exec("DROP TABLE tracks")
				must.NoErr(t, err)
			case "walk":
				directory = filepath.Join(directory, "absent")
			case "probe":
				scannertest.WriteFile(t, filepath.Join(directory, "fail.m4a"), "audio")
				s.Ffprobe = &scannertest.Probe{Callback: func(context.Context, string) (*ffprobe.FfprobeResult, error) { return nil, errors.New("probe failure") }}
			}
			for i := 0; i < 2; i++ {
				result := s.Start()
				if result.Status != scanner.StartStarted {
					t.Fatalf("start %d: %+v", i, result)
				}
				scannertest.WaitForGroup(t, s.launcher.Wait, 5*time.Second, "music scan")
			}
		})
	}
}

func assertMusicInterrupted(t *testing.T, s *Scanner) {
	t.Helper()
	logs := s.Logger.(*scannertest.Logger)
	interrupted := 0
	for _, entry := range logs.WarnEntries {
		if entry.Msg == "music library scan interrupted" {
			interrupted++
		}
	}
	if s.Status().State != scanner.StateCanceled {
		t.Errorf("interrupted scan reported state %q", s.Status().State)
	}
	if interrupted != 1 || len(logs.WarnEntries) != interrupted || len(logs.ErrorEntries) != 0 {
		t.Fatalf("interrupted=%d warnings=%+v errors=%+v", interrupted, logs.WarnEntries, logs.ErrorEntries)
	}
}

func TestShutdownDuringIndexLoading(t *testing.T) {
	s := setupMusicScanner(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.ScanContext = ctx
	directory := t.TempDir()
	s.CurrentMusicDirectory = func() sql.NullString { return sql.NullString{String: directory, Valid: true} }
	conn, err := s.tx.DB.Conn(context.Background())
	must.NoErr(t, err)
	defer conn.Close()
	result := s.Start()
	if result.Status != scanner.StartStarted {
		t.Fatal(result)
	}
	deadline := time.Now().Add(5 * time.Second)
	for s.tx.DB.Stats().WaitCount == 0 {
		if time.Now().After(deadline) {
			t.Fatal("index query did not wait for database")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	scannertest.WaitForGroup(t, s.launcher.Wait, 5*time.Second, "music scan")
	assertMusicInterrupted(t, s)
}

// A cancellation in the final partial batch is covered by
// TestRunMusicScanLogsCancellationFromFinalPartialBatch; this drives it
// through a full batch, by explicit cancel and by context expiry.
func TestShutdownDuringProbeBatches(t *testing.T) {
	const count = scanner.BatchSize + 1
	for _, expiry := range []bool{false, true} {
		t.Run(fmt.Sprintf("expiry=%v", expiry), func(t *testing.T) {
			s := setupMusicScanner(t)
			directory := t.TempDir()
			for i := 0; i < count; i++ {
				scannertest.WriteFile(t, filepath.Join(directory, fmt.Sprintf("%03d.m4a", i)), "audio")
			}
			// The first probe ends the scan context either way; an expiring
			// context stands in for a deadline so it lands mid-probe instead
			// of whenever a timer fires relative to the scan's progress.
			var ctx context.Context
			var end func()
			if expiry {
				expiring := newExpiringContext()
				ctx, end = expiring, expiring.expire
			} else {
				ctx, end = context.WithCancel(context.Background())
			}
			defer end()
			s.ScanContext = ctx
			s.CurrentMusicDirectory = func() sql.NullString { return sql.NullString{String: directory, Valid: true} }
			calls := 0
			s.Ffprobe = &scannertest.Probe{Callback: func(ctx context.Context, _ string) (*ffprobe.FfprobeResult, error) {
				calls++
				end()
				<-ctx.Done()
				return nil, ctx.Err()
			}}
			result := s.Start()
			if result.Status != scanner.StartStarted {
				t.Fatal(result)
			}
			scannertest.WaitForGroup(t, s.launcher.Wait, 5*time.Second, "music scan")
			assertMusicInterrupted(t, s)
			if calls != 1 {
				t.Fatalf("probe calls=%d", calls)
			}
			rows := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM tracks")
			if rows != 0 {
				t.Fatalf("canceled scan wrote %d tracks", rows)
			}
		})
	}
}

// expiringContext is a context whose deadline passes when the test calls
// expire: Done closes and Err reports context.DeadlineExceeded.
type expiringContext struct {
	context.Context
	done   chan struct{}
	expire func()
}

func newExpiringContext() *expiringContext {
	c := &expiringContext{Context: context.Background(), done: make(chan struct{})}
	c.expire = sync.OnceFunc(func() { close(c.done) })
	return c
}

func (c *expiringContext) Done() <-chan struct{} { return c.done }

func (c *expiringContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func TestShutdownWaitingForPersistence(t *testing.T) {
	s := setupMusicScanner(t)
	directory := t.TempDir()
	scannertest.WriteFile(t, filepath.Join(directory, "track.m4a"), "audio")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.ScanContext = ctx
	s.CurrentMusicDirectory = func() sql.NullString { return sql.NullString{String: directory, Valid: true} }
	// Released up front: the probe only reports that the scan got past it.
	probe := scannertest.NewGateProbe(testMusicMetadataWithTags(ffprobe.FormatTags{Title: "Track"}))
	probe.Release()
	s.Ffprobe = probe
	s.tx.Mu.Lock()
	result := s.Start()
	if result.Status != scanner.StartStarted {
		s.tx.Mu.Unlock()
		t.Fatal(result)
	}
	probe.WaitEntered(t, 5*time.Second, "music scan reaching persistence")
	cancel()
	s.tx.Mu.Unlock()
	scannertest.WaitForGroup(t, s.launcher.Wait, 5*time.Second, "music scan")
	assertMusicInterrupted(t, s)
	rows := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM tracks")
	if rows != 0 {
		t.Fatalf("canceled persistence wrote %d tracks", rows)
	}
}

func TestShutdownDuringTrackTransaction(t *testing.T) {
	musicDir := t.TempDir()
	// A file database survives database/sql discarding a canceled connection.
	s := setupMusicScannerDatabase(t, filepath.Join(t.TempDir(), "music.db")+"?_foreign_keys=on")
	db := s.tx.DB
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conn, err := db.Conn(context.Background())
	must.NoErr(t, err)
	err = conn.Raw(func(raw any) error {
		return raw.(*sqlite3.SQLiteConn).RegisterFunc("interrupt_music", func() int { cancel(); return 0 }, false)
	})
	conn.Close()
	must.NoErr(t, err)
	_, err = db.Exec("CREATE TRIGGER interrupt_track AFTER INSERT ON tracks BEGIN SELECT interrupt_music(); END")
	must.NoErr(t, err)
	invalidations := 0
	s.Ffprobe = &scannertest.CountingProbe{Default: testMusicMetadata()}
	s.InvalidateCommittedTrack = func(int64) { invalidations++ }
	scan := newMusicScanContext(nil)
	scanned, _, failures := s.processMusicFixtureBatch(t, ctx, scan, []scanner.ScanFile{{Path: musicDir + "/interrupt.m4a", Ext: "m4a", Size: 1}})
	if scanned != 0 || failures != 0 || invalidations != 0 {
		t.Fatalf("scanned=%d failures=%d invalidations=%d", scanned, failures, invalidations)
	}
	expected := newMusicScanContext(nil)
	expected.startedAt = scan.startedAt
	expected.appleBreaker = scan.appleBreaker
	if !reflect.DeepEqual(scan, expected) {
		t.Fatal("canceled transaction published caches")
	}
	for _, table := range []string{"tracks", "musicians", "albums", "musician_albums"} {
		count := scannertest.CountRows(t, db, "SELECT count(*) FROM "+table)
		if count != 0 {
			t.Fatalf("canceled transaction left %d rows in %s", count, table)
		}
	}
}

// scanChanges runs one run of watcher-detected changes synchronously.
func (s *Scanner) scanChanges(directory string, changes scanner.Changes) {
	s.beginReport(changes.Scope())
	s.runMusicScan(directory, &changes)
}

// recordLookups replaces the worker's pass with one that records what it
// was asked to look up; the function it returns waits for the passes asked
// for so far and hands their requests over.
func recordLookups(t *testing.T, s *Scanner) func() []lookupRequest {
	t.Helper()
	// A finished scan may have resumed a pass that still reads run.
	scannertest.WaitForGroup(t, s.launcher.Wait, 5*time.Second, "music lookups")
	var mu sync.Mutex
	var requests []lookupRequest
	s.lookups.run = func(_ context.Context, request lookupRequest) lookupRequest {
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, request)
		return lookupRequest{}
	}
	return func() []lookupRequest {
		t.Helper()
		scannertest.WaitForGroup(t, s.launcher.Wait, 5*time.Second, "music lookups")
		mu.Lock()
		defer mu.Unlock()
		recorded := requests
		requests = nil
		return recorded
	}
}

// A run of changes resumes the worker with the albums it touched; a library
// scan resumes it with every album.
func TestMusicChangesRunKeepsLookupsToTheTouchedAlbum(t *testing.T) {
	s := setupMusicScanner(t)
	requests := recordLookups(t, s)
	root := t.TempDir()
	tags := func(title, artist, album, track string) *ffprobe.FfprobeResult {
		return testMusicMetadataWithTags(ffprobe.FormatTags{Title: title, Artist: artist, Album: album, Track: track})
	}
	a1 := scannertest.WriteFile(t, filepath.Join(root, "Artist A", "Album A", "01.flac"), "a1")
	a2 := filepath.Join(root, "Artist A", "Album A", "02.flac")
	b1 := scannertest.WriteFile(t, filepath.Join(root, "Artist B", "Album B", "01.flac"), "b1")
	s.Ffprobe = newMusicScannerFfprobeByPath(map[string]*ffprobe.FfprobeResult{
		a1: tags("One", "Artist A", "Album A", "1"),
		a2: tags("Two", "Artist A", "Album A", "2"),
		b1: tags("Uno", "Artist B", "Album B", "1"),
	})
	s.scan(root)
	if got := requests(); len(got) != 1 || !got[0].full {
		t.Fatalf("library scan asked for %+v, want one full pass", got)
	}

	scannertest.WriteFile(t, a2, "a2")
	s.scanChanges(root, scanner.Changes{Paths: []string{"Artist A/Album A/02.flac"}})
	status := s.Status()
	if status.Scope != scanner.ScopeChanges || status.Total != 1 || status.Imported != 1 {
		t.Fatalf("changes run: scope=%s %+v", status.Scope, status.Counts)
	}
	var albumA int64
	err := s.tx.DB.QueryRow(`SELECT id FROM albums WHERE title = 'Album A'`).Scan(&albumA)
	must.NoErr(t, err)
	got := requests()
	if len(got) != 1 || got[0].full || len(got[0].albums) != 1 || !got[0].albums[albumA] {
		t.Fatalf("a run of changes asked for %+v; only the touched album %d may be looked up", got, albumA)
	}
}

func TestMusicChangesRunRemovesOnlyTheReportedTracks(t *testing.T) {
	s := setupMusicScanner(t)
	root := t.TempDir()
	a1 := scannertest.WriteFile(t, filepath.Join(root, "Album A", "01.flac"), "a1")
	b1 := scannertest.WriteFile(t, filepath.Join(root, "Album B", "01.flac"), "b1")
	s.Ffprobe = &scannertest.CountingProbe{Default: testMusicMetadata()}
	s.scan(root)
	for _, path := range []string{a1, b1} {
		err := os.Remove(path)
		must.NoErr(t, err)
	}
	s.scanChanges(root, scanner.Changes{Paths: []string{"Album A"}})
	if s.Status().Deleted != 1 || scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM tracks") != 1 {
		t.Fatalf("deleted=%d", s.Status().Deleted)
	}
	var kept string
	err := s.tx.DB.QueryRow("SELECT file_path FROM tracks").Scan(&kept)
	if err != nil || kept != b1 {
		t.Fatalf("kept %q, want the unreported %q: %v", kept, b1, err)
	}

	s.scanChanges(root, scanner.Changes{CatchUp: true})
	status := s.Status()
	if status.Deleted != 0 || status.IssueCount != 1 || status.Issues[0].Reason != scanner.ReasonCleanupSkippedEmpty {
		t.Fatalf("catch-up over an empty root: %+v", status)
	}
}

// A disk mounted inside the library that has not come up leaves its empty
// mount point; the catch-up keeps its tracks, with their likes and playlist
// entries.
func TestMusicCatchUpKeepsTheTracksOfADiskThatIsNotMounted(t *testing.T) {
	s := setupMusicScanner(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	must.NoErr(t, err)
	disk := filepath.Join(root, "disk2")
	scannertest.WriteFile(t, filepath.Join(root, "disk1", "Album A", "01.flac"), "a1")
	scannertest.WriteFile(t, filepath.Join(disk, "Album B", "01.flac"), "b1")
	s.Ffprobe = &scannertest.CountingProbe{Default: testMusicMetadata()}
	s.mountPoints = func() ([]string, error) { return []string{disk}, nil }
	s.scan(root)
	err = os.RemoveAll(filepath.Join(disk, "Album B"))
	must.NoErr(t, err)
	s.mountPoints = func() ([]string, error) { return nil, nil }

	s.scanChanges(root, scanner.Changes{CatchUp: true})
	status := s.Status()
	if status.Deleted != 0 || scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM tracks") != 2 {
		t.Fatalf("catch-up removed tracks: deleted=%d", status.Deleted)
	}
	if status.IssueCount != 1 || status.Issues[0].Reason != scanner.ReasonCleanupKeptUnmounted {
		t.Fatalf("issues = %+v", status.Issues)
	}
}

func TestMusicChangesRunHandsBackDeferredTracks(t *testing.T) {
	s := setupMusicScanner(t)
	root := t.TempDir()
	path := scannertest.WriteFile(t, filepath.Join(root, "Album", "01.flac"), "fresh")
	info, err := os.Stat(path)
	must.NoErr(t, err)
	s.Ffprobe = &scannertest.CountingProbe{Default: testMusicMetadata()}
	s.Now = func() time.Time { return info.ModTime().Add(time.Second) }
	var deferred []string
	s.scanChanges(root, scanner.Changes{
		Paths: []string{"Album/01.flac"},
		OnDeferred: func(path string, eligible time.Time) {
			if !eligible.IsZero() {
				t.Errorf("music hands back no eligible time; got %v", eligible)
			}
			deferred = append(deferred, path)
		},
	})
	status := s.Status()
	if status.Deferred != 1 || status.Imported != 0 || !slices.Equal(deferred, []string{"Album/01.flac"}) {
		t.Fatalf("deferred=%q %+v", deferred, status.Counts)
	}
	if len(status.Issues) != 1 || status.Issues[0].Reason != scanner.ReasonFileDeferredWatched {
		t.Fatalf("issue = %+v", status.Issues)
	}
}

// The Apple pass of a run of changes can merge a touched album into an owner
// it did not touch; the worker's pass after the run looks the owner up.
func TestMusicChangesRunFollowsAlbumMergesIntoTheOwner(t *testing.T) {
	root := t.TempDir()
	apple := &appleStub{albums: map[int64]itunes.Album{11: cryPretty(map[int64]bool{101: false, 102: false})}}
	s, _, probe := setupAppleScanner(t, apple)
	requests := recordLookups(t, s)
	original := writePurchase(t, probe, filepath.Join(root, "Cry Pretty", "01.m4a"), itunes.CatalogIDs{Track: 101, Album: 11}, cryPrettyTags("Cry Pretty", "1/13"))
	s.scan(root)
	requests()
	albumOf := func(path string) int64 {
		t.Helper()
		var id int64
		err := s.tx.DB.QueryRow("SELECT album_id FROM tracks WHERE file_path = ?", path).Scan(&id)
		must.NoErr(t, err)
		return id
	}
	owner := albumOf(original)

	deluxeTags := cryPrettyTags("Ghosts on the Stereo", "2/13")
	deluxeTags.Album = "Cry Pretty (Deluxe)"
	deluxe := writePurchase(t, probe, filepath.Join(root, "Cry Pretty (Deluxe)", "02.m4a"), itunes.CatalogIDs{Track: 102, Album: 11}, deluxeTags)
	s.scanChanges(root, scanner.Changes{Paths: []string{"Cry Pretty (Deluxe)"}})

	status := s.Status()
	if status.Scope != scanner.ScopeChanges || status.Imported != 1 || status.State != scanner.StateCompleted {
		t.Fatalf("changes run: scope=%s state=%s %+v", status.Scope, status.State, status.Counts)
	}
	if albums := scannertest.CountRows(t, s.tx.DB, "SELECT count(*) FROM albums"); albums != 1 || albumOf(deluxe) != owner {
		t.Fatalf("albums = %d, deluxe track on %d, want both on the owner %d", albums, albumOf(deluxe), owner)
	}
	got := requests()
	if len(got) != 1 || len(got[0].albums) != 1 || !got[0].albums[owner] {
		t.Fatalf("the worker was asked for %+v, want the owner %d the merge kept", got, owner)
	}
}

func TestMusicChangesRunThatOnlyRemovesTracksCompletes(t *testing.T) {
	s := setupMusicScanner(t)
	root := t.TempDir()
	path := scannertest.WriteFile(t, filepath.Join(root, "Album", "01.flac"), "a1")
	s.Ffprobe = &scannertest.CountingProbe{Default: testMusicMetadata()}
	s.scan(root)
	err := os.Remove(path)
	must.NoErr(t, err)
	s.scanChanges(root, scanner.Changes{Paths: []string{"Album/01.flac"}})
	status := s.Status()
	if status.State != scanner.StateCompleted || status.Deleted != 1 {
		t.Fatalf("deletion-only run: state=%s %+v issues=%+v", status.State, status.Counts, status.Issues)
	}
}

// A library scan's failed track stays in the status through a run of changes
// that does not look at it.
func TestMusicChangesRunKeepsTheIssuesOfFilesItDidNotLookAt(t *testing.T) {
	s := setupMusicScanner(t)
	s.Ffprobe = &scannertest.CountingProbe{Default: testMusicMetadata(), Hook: func(_ context.Context, path string) (*ffprobe.FfprobeResult, error) {
		if filepath.Base(path) == "bad.flac" {
			return nil, errors.New("unreadable")
		}
		return testMusicMetadata(), nil
	}}
	root := t.TempDir()
	scannertest.WriteFile(t, filepath.Join(root, "Album", "bad.flac"), "bad")
	s.scan(root)
	scannertest.WriteFile(t, filepath.Join(root, "Album", "new.flac"), "new")
	s.scanChanges(root, scanner.Changes{Paths: []string{"Album/new.flac"}})
	status := s.Status()
	if status.IssueCount != 1 || status.Issues[0].Filename != "bad.flac" {
		t.Fatalf("after a run of changes elsewhere: %+v", status.Issues)
	}
}

// Each iteration scans 120 changed files against real SQLite. Rewriting the
// fixture files happens with the timer stopped, so only fingerprinting,
// database writes, resolution, and transaction cache publication are measured.
func BenchmarkMusicScan(b *testing.B) {
	for _, distinct := range []bool{false, true} {
		name := "RepeatedAlbum"
		if distinct {
			name = "DistinctTracks"
		}
		b.Run(name, func(b *testing.B) {
			musicDir := b.TempDir()
			s := setupMusicScanner(b)
			results := make(map[string]*ffprobe.FfprobeResult)
			files := make([]scanner.ScanFile, 120)
			for i := range files {
				path := filepath.Join(musicDir, fmt.Sprintf("%d.m4a", i))
				tags := ffprobe.FormatTags{Title: fmt.Sprintf("Track %d", i), Artist: "Artist", Album: "Album", Genre: "Rock"}
				if distinct {
					tags.Artist = fmt.Sprintf("Artist %d", i)
					tags.Album = fmt.Sprintf("Album %d", i)
				}
				results[path] = testMusicMetadataWithTags(tags)
				files[i] = scanner.ScanFile{Path: path, Ext: "m4a", Size: 1}
			}
			s.Ffprobe = newMusicScannerFfprobeByPath(results)
			b.ReportAllocs()
			b.ResetTimer()
			for n := 0; n < b.N; n++ {
				b.StopTimer()
				for i := range files {
					files[i].Size = int64(n + 1)
				}
				prepareMusicFixtures(b, files)
				b.StartTimer()
				scanned, _, failures := s.processBatchCounts(context.Background(), newMusicScanContext(nil), files)
				if scanned != len(files) || failures != 0 {
					b.Fatalf("scanned=%d failures=%d", scanned, failures)
				}
			}
		})
	}
}

func TestRunMusicScanReadsNewFormatsAndSkipsSystemFoldersAndITunesLPBundles(t *testing.T) {
	app := setupMusicScanner(t)
	musicDir := t.TempDir()
	album := filepath.Join(musicDir, "Format Band", "Format Test")
	tracks := map[string]string{
		// A leading dot alone is a name, not a system folder or companion file.
		filepath.Join(musicDir, "Metallica", "...And Justice for All", "01 Blackened.flac"): "audio/flac",
		filepath.Join(musicDir, ".38 Special - Hold On Loosely.mp3"):                        "audio/mpeg",
		filepath.Join(album, "01 Opus.opus"):                                                "audio/ogg",
		filepath.Join(album, "02 Vorbis.ogg"):                                               "audio/ogg",
		filepath.Join(album, "03 Wave.wav"):                                                 "audio/wav",
		filepath.Join(album, "04 Aiff.aiff"):                                                "audio/aiff",
		filepath.Join(album, "05 Aif.AIF"):                                                  "audio/aiff",
		filepath.Join(album, "06 Aifc.aifc"):                                                "audio/aiff",
	}
	skipped := []string{
		filepath.Join(album, "._01 Opus.opus"),
		filepath.Join(musicDir, ".Trashes", "501", "Old.mp3"),
		filepath.Join(album, "iTunes LP.itlp", "audio", "intro.m4a"),
		filepath.Join(album, "iTunes LP.itlp", "sound.aif"),
	}
	results := map[string]*ffprobe.FfprobeResult{}
	for path := range tracks {
		scannertest.WriteFile(t, path, filepath.Base(path))
		results[path] = testMusicMetadataWithTags(ffprobe.FormatTags{Title: filepath.Base(path), Artist: "Format Band", Album: "Format Test"})
	}
	for _, path := range skipped {
		scannertest.WriteFile(t, path, "not audio")
	}
	// A skipped file reaching ffprobe fails the stub, which the scan reports.
	app.Ffprobe = newMusicScannerFfprobeByPath(results)

	app.scan(musicDir)

	status := app.Status()
	if status.Imported != len(tracks) || status.Failed != 0 || status.Total != len(tracks) {
		t.Fatalf("imported, failed, total = %d, %d, %d, want %d, 0, %d", status.Imported, status.Failed, status.Total, len(tracks), len(tracks))
	}
	for path, mime := range tracks {
		got := scannertest.CountRows(t, app.tx.DB, "SELECT COUNT(*) FROM tracks WHERE file_path = ? AND mime_type = ?", path, mime)
		if got != 1 {
			t.Errorf("track %s with %s: %d rows, want 1", filepath.Base(path), mime, got)
		}
	}

	// A run of changes the watcher reports inside a bundle or a system folder
	// skips it too, for the folder itself and for a file below it.
	bundle := filepath.Join(album, "iTunes LP.itlp")
	app.scanChanges(musicDir, scanner.Changes{Paths: append([]string{bundle}, skipped...)})
	status = app.Status()
	if status.Total != 0 || status.Failed != 0 {
		t.Fatalf("changes run total, failed = %d, %d, want 0, 0", status.Total, status.Failed)
	}
}

type panickingProbe struct{ ffprobe.FfprobeInterface }

func (panickingProbe) GetAudioMetadata(context.Context, string) (*ffprobe.FfprobeResult, error) {
	panic("probe exploded")
}

// A music scan that panics ends failed and still resumes the lookups it
// paused, as the deferred resume runs after the recovery.
func TestMusicScanThatPanicsFailsAndResumesTheLookups(t *testing.T) {
	f := newArtFixture(t)
	f.track(t, "Band/Album/01.flac", "Album")
	f.s.Ffprobe = panickingProbe{}
	f.s.lookups.request(lookupRequest{full: true})
	f.wait(t)

	f.s.scan(f.musicDir)
	status := f.s.Status()
	must.Eq(t, "state", status.State, scanner.StateFailed)
	reported := slices.ContainsFunc(status.Issues, func(issue scanner.Issue) bool { return issue.Reason == scanner.ReasonInternalError })
	if !reported {
		t.Errorf("issues = %+v, want the internal error", status.Issues)
	}
	must.Eq(t, "logged panics", f.s.Logger.(*scannertest.Logger).ErrorCount("music scan panicked"), 1)
	// A request runs only if the scan resumed the lookups; paused, it would
	// stay pending.
	f.s.lookups.request(lookupRequest{full: true})
	f.wait(t)
	must.Eq(t, "lookups after the scan", f.s.Status().Lookups.State, LookupIdle)
}
