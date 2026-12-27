package movie

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/must"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/scannertest"
	"igloo/cmd/internal/tmdb"

	_ "github.com/mattn/go-sqlite3"
)

func TestStartStatusesAndGuardRelease(t *testing.T) {
	testScanner := setupMovieScanner(t)

	notConfigured := testScanner.scanner.Start()
	must.Eq(t, "unconfigured Start status", notConfigured.Status, scanner.StartNotConfigured)

	testScanner.moviesDir = sql.NullString{String: t.TempDir(), Valid: true}
	path := filepath.Join(testScanner.moviesDir.String, "Lifecycle.2024.mkv")
	scannertest.WriteFile(t, path, "movie")
	wait := &sync.WaitGroup{}
	testScanner.scanner.launcher.Wait = wait
	ctx, cancel := context.WithCancel(context.Background())
	testScanner.scanner.ScanContext = ctx
	probe := scannertest.NewGateProbe(movieScannerMetadataFixture("120"))
	testScanner.scanner.Ffprobe = probe
	defer func() {
		cancel()
		probe.Release()
		scannertest.WaitForGroup(t, wait, 5*time.Second, "movie scan stop")
	}()

	started := testScanner.scanner.Start()
	if started.Status != scanner.StartStarted || started.Directory != testScanner.moviesDir.String {
		t.Fatalf("configured Start result = %+v, want started for %q", started, testScanner.moviesDir.String)
	}

	probe.WaitEntered(t, 5*time.Second, "movie scan reaching probing")
	alreadyRunning := testScanner.scanner.Start()
	must.Eq(t, "concurrent Start status", alreadyRunning.Status, scanner.StartAlreadyRunning)

	probe.Release()
	scannertest.WaitForGroup(t, wait, 5*time.Second, "movie scan stop")
	restarted := testScanner.scanner.Start()
	must.Eq(t, "Start after scan completion", restarted.Status, scanner.StartStarted)
	scannertest.WaitForGroup(t, wait, 5*time.Second, "movie scan stop")
	cancel()
	must.Eq(t, "Start after shutdown", testScanner.scanner.Start().Status, scanner.StartAlreadyRunning)
}

// A panic in a worker reaches the scan goroutine, which reports the run failed
// and frees the launcher instead of stopping the server.
func TestScanThatPanicsFailsAndFreesTheLauncher(t *testing.T) {
	testScanner := setupMovieScanner(t)
	s := testScanner.scanner
	root := createMovieLibrary(t, 3)
	testScanner.moviesDir = sql.NullString{String: root, Valid: true}
	wait := &sync.WaitGroup{}
	s.launcher.Wait = wait
	logs := &scannertest.Logger{}
	s.Logger, s.launcher.Logger = logs, logs
	s.Ffprobe = &scannertest.CountingProbe{Default: movieScannerMetadataFixture("120")}
	s.Tmdb = &stubMovieScannerTmdb{searchHook: func(context.Context, string, int) ([]tmdb.TmdbMovie, error) {
		panic("search exploded")
	}}

	started := s.Start()
	must.Eq(t, "Start status", started.Status, scanner.StartStarted)
	scannertest.WaitForGroup(t, wait, 5*time.Second, "movie scan stop")

	status := s.Status()
	failed := status.State == scanner.StateFailed && status.Imported == 3 && status.FinishedAt != nil
	if !failed {
		t.Fatalf("status after a panicking run = %+v, want failed after importing 3", status)
	}
	reported := slices.ContainsFunc(status.Issues, func(issue scanner.Issue) bool { return issue.Reason == scanner.ReasonInternalError })
	if !reported {
		t.Errorf("issues = %+v, want the internal error", status.Issues)
	}
	must.Eq(t, "logged panics", logs.ErrorCount("movie scan panicked"), 1)

	s.Tmdb = nil
	restarted := s.Start()
	must.Eq(t, "Start after a panicking run", restarted.Status, scanner.StartStarted)
	scannertest.WaitForGroup(t, wait, 5*time.Second, "movie scan stop")
}

func TestNewDefaultsOptionalDependencies(t *testing.T) {
	testScanner := setupMovieScanner(t)

	moviesDir := t.TempDir()
	path := filepath.Join(moviesDir, "Bare.Deps.2024.mkv")
	scannertest.WriteFile(t, path, "movie")

	// Only the required dependencies. Everything else must be defaulted by New,
	// or the scan below panics on a nil mutex, wait group, or context.
	bare := New(Dependencies{
		DB:      testScanner.db,
		Queries: testScanner.queries,
		Logger:  &scannertest.Logger{},
		Ffprobe: &scannertest.CountingProbe{Default: movieScannerMetadataFixture("120")},
	})

	if bare.ScanContext == nil || bare.launcher.Wait == nil || bare.tx.Mu == nil {
		t.Fatal("New left an optional dependency nil")
	}
	if bare.CurrentMoviesDirectory == nil || bare.InvalidateCommittedMovie == nil {
		t.Fatal("New left an optional callback nil")
	}

	directory := bare.CurrentMoviesDirectory()
	if directory.Valid {
		t.Fatalf("default movies directory = %+v, want unset", directory)
	}

	result := bare.Start()
	if result.Status != scanner.StartNotConfigured {
		t.Fatalf("Start() status = %d, want scanner.StartNotConfigured", result.Status)
	}

	// Drive the write path directly, since Start short-circuits without a
	// configured directory: this is what would panic on a nil ScannerDBMu.
	resolved, err := bare.resolveMovieFile(context.Background(), scanner.ScanFile{Path: path, Ext: "mkv", Size: 5})
	must.NoErr(t, err, "resolve movie with bare dependencies")

	resolved.inspection, err = scanner.InspectFileMetadata(context.Background(), path, nil, testScanner.scanner.Now, scanner.FileQuietPeriod)
	must.NoErr(t, err)
	defer resolved.inspection.Close()
	err = bare.persistLocalMovie(context.Background(), newMovieScanContext(nil), resolved.localMovie)
	must.NoErr(t, err, "persist movie with bare dependencies")

	got := scannertest.CountRows(t, testScanner.db, "SELECT COUNT(*) FROM movies WHERE file_path = ?", path)
	if got != 1 {
		t.Fatalf("expected the movie to persist, got %d rows", got)
	}
}

func TestProcessMoviesBatchRollbackLeavesScanIndexUnpolluted(t *testing.T) {
	testScanner := setupMovieScanner(t)

	moviesDir := t.TempDir()
	path := filepath.Join(moviesDir, "Audio.Only.2020.mkv")
	scannertest.WriteFile(t, path, "movie")

	// No video stream, so persistLocalMovie fails inside its transaction.
	// The scan index is only published after a commit, so the rollback must
	// leave the file unrecorded and eligible for the next scan.
	testScanner.scanner.Ffprobe = &scannertest.CountingProbe{
		Default: &ffprobe.FfprobeResult{
			Format: ffprobe.Format{Duration: "120"},
			Streams: []ffprobe.Stream{
				{Index: 0, CodecName: "aac", CodecType: "audio", Channels: 2},
			},
		},
	}

	scan := newMovieScanContext(nil)
	scanned, skipped, errCount, _ := testScanner.scanner.processMoviesBatch(context.Background(), scan, []scanner.ScanFile{
		{Path: path, Ext: "mkv", Size: 5},
	})

	if scanned != 0 || skipped != 0 || errCount != 1 {
		t.Fatalf("scan result scanned=%d skipped=%d errors=%d, want 0/0/1", scanned, skipped, errCount)
	}

	_, indexed := scan.movieIndex[filepath.Clean(path)]
	if indexed {
		t.Fatal("rolled-back transaction recorded the movie as scanned in the scan index")
	}
}
