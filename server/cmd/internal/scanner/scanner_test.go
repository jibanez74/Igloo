package scanner

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"igloo/cmd/internal/must"
	"igloo/cmd/internal/scanner/scannertest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
)

func TestNormalizedScanCacheKey(t *testing.T) {
	tests := []struct {
		name     string
		parts    []string
		expected string
	}{
		{"single lowercases and trims", []string{"  Foo "}, "foo"},
		{"multiple joined with NUL", []string{"Foo", "Bar"}, "foo\x00bar"},
		{"order matters", []string{"Bar", "Foo"}, "bar\x00foo"},
		{"empty parts", []string{"", ""}, "\x00"},
		{"no parts", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NormalizedScanCacheKey(tt.parts...)
			if got != tt.expected {
				t.Errorf("NormalizedScanCacheKey(%q) = %q, want %q", tt.parts, got, tt.expected)
			}
		})
	}
}

func TestLauncherAdmitsOneScanAtATime(t *testing.T) {
	var scans sync.WaitGroup
	launcher := Launcher{Wait: &scans}
	directory := sql.NullString{String: "/library", Valid: true}
	release := make(chan struct{})

	var mu sync.Mutex
	started := 0
	var callers sync.WaitGroup
	for i := 0; i < 50; i++ {
		callers.Go(func() {
			result := launcher.Start(fixedDirectory(directory), nil, func(ScanScope) {}, func(string, *Changes) { <-release })
			if result.Status == StartStarted {
				mu.Lock()
				started++
				mu.Unlock()
			}
		})
	}
	callers.Wait()
	close(release)
	scans.Wait()

	if started != 1 {
		t.Fatalf("expected exactly one scan to start, got %d", started)
	}

	result := launcher.Start(fixedDirectory(directory), nil, func(ScanScope) {}, func(string, *Changes) {})
	scans.Wait()
	if result.Status != StartStarted {
		t.Fatalf("a finished scan must let the next one start, got status %d", result.Status)
	}
}

// A panic that escapes a run is logged, Finished still runs, and the queued
// scan and later ones start as after any run.
func TestLauncherSurvivesARunThatPanics(t *testing.T) {
	var scans sync.WaitGroup
	logs := &scannertest.Logger{}
	var events []string
	launcher := Launcher{Wait: &scans, Logger: logs, Finished: func(scoped bool) {
		events = append(events, fmt.Sprintf("finished scoped=%t", scoped))
	}}
	directory := fixedDirectory(sql.NullString{String: "/library", Valid: true})
	release := make(chan struct{})

	result := launcher.Start(directory, &Changes{Paths: []string{"a.mkv"}}, func(ScanScope) {}, func(string, *Changes) {
		<-release
		panic("run exploded")
	})
	must.Eq(t, "changes status", result.Status, StartStarted)
	result = launcher.Start(directory, nil, func(ScanScope) {}, func(string, *Changes) { events = append(events, "library") })
	must.Eq(t, "library scan status", result.Status, StartQueued)
	close(release)
	scans.Wait()

	got := strings.Join(events, ",")
	must.Eq(t, "events", got, "finished scoped=true,library,finished scoped=false")
	must.Eq(t, "logged panics", logs.ErrorCount("library scan panicked"), 1)
	result = launcher.Start(directory, nil, func(ScanScope) {}, func(string, *Changes) {})
	scans.Wait()
	must.Eq(t, "status after the panic", result.Status, StartStarted)
}

// A scan whose begin panics on Start is refused, so the watcher keeps its
// changes, and the launcher is free for the next request.
func TestLauncherStartWhoseBeginPanicsIsRefused(t *testing.T) {
	var scans sync.WaitGroup
	launcher := Launcher{Wait: &scans, Logger: &scannertest.Logger{}}
	directory := fixedDirectory(sql.NullString{String: "/library", Valid: true})
	ran := false
	result := launcher.Start(directory, &Changes{Paths: []string{"a.mkv"}}, func(ScanScope) { panic("begin exploded") }, func(string, *Changes) { ran = true })
	scans.Wait()
	if result.Status != StartAlreadyRunning || ran {
		t.Fatalf("status=%d ran=%t, want refused and nothing run", result.Status, ran)
	}
	result = launcher.Start(directory, nil, func(ScanScope) {}, func(string, *Changes) {})
	scans.Wait()
	must.Eq(t, "status after the panic", result.Status, StartStarted)
}

// A queued scan whose directory read or begin panics starts nothing and frees
// the launcher for the next request.
func TestLauncherHandoffThatPanicsFreesTheLauncher(t *testing.T) {
	for _, step := range []string{"directory", "begin"} {
		t.Run(step, func(t *testing.T) {
			var scans sync.WaitGroup
			launcher := Launcher{Wait: &scans, Logger: &scannertest.Logger{}}
			reads := 0
			directory := func() sql.NullString {
				reads++
				if step == "directory" && reads > 1 {
					panic("directory exploded")
				}
				return sql.NullString{String: "/library", Valid: true}
			}
			begin := func(ScanScope) {
				if step == "begin" {
					panic("begin exploded")
				}
			}
			release := make(chan struct{})
			result := launcher.Start(fixedDirectory(sql.NullString{String: "/library", Valid: true}), &Changes{Paths: []string{"a.mkv"}}, func(ScanScope) {}, func(string, *Changes) { <-release })
			must.Eq(t, "changes status", result.Status, StartStarted)
			queuedRan := false
			result = launcher.Start(directory, nil, begin, func(string, *Changes) { queuedRan = true })
			must.Eq(t, "queued status", result.Status, StartQueued)
			close(release)
			scans.Wait()

			if queuedRan {
				t.Fatal("a scan whose handoff panicked ran")
			}
			result = launcher.Start(fixedDirectory(sql.NullString{String: "/library", Valid: true}), nil, func(ScanScope) {}, func(string, *Changes) {})
			scans.Wait()
			must.Eq(t, "status after the panic", result.Status, StartStarted)
		})
	}
}

// Finished runs once after every run, between a run of changes and the
// library scan queued behind it, so each can request work that follows a run.
func TestLauncherFinishedRunsAfterEachRun(t *testing.T) {
	var scans sync.WaitGroup
	var mu sync.Mutex
	var events []string
	record := func(event string) {
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
	}
	launcher := Launcher{Wait: &scans, Finished: func(scoped bool) {
		if scoped {
			record("finished changes")
			return
		}
		record("finished")
	}}
	directory := sql.NullString{String: "/library", Valid: true}
	release := make(chan struct{})

	result := launcher.Start(fixedDirectory(directory), &Changes{Paths: []string{"a.mkv"}}, func(ScanScope) {}, func(string, *Changes) {
		<-release
		record("changes")
	})
	if result.Status != StartStarted {
		t.Fatalf("changes status = %d", result.Status)
	}
	result = launcher.Start(fixedDirectory(directory), nil, func(ScanScope) {}, func(string, *Changes) { record("library") })
	if result.Status != StartQueued {
		t.Fatalf("library scan status = %d, want queued", result.Status)
	}
	close(release)
	scans.Wait()

	// A catch-up walks the whole library, so it is not a run of changes.
	result = launcher.Start(fixedDirectory(directory), &Changes{CatchUp: true}, func(ScanScope) {}, func(string, *Changes) { record("catch-up") })
	if result.Status != StartStarted {
		t.Fatalf("catch-up status = %d", result.Status)
	}
	scans.Wait()

	got := strings.Join(events, ",")
	if got != "changes,finished changes,library,finished,catch-up,finished" {
		t.Fatalf("events = %q, want each run followed by finished, scoped for the run of changes", got)
	}
}

func TestWalkMediaLibrary(t *testing.T) {
	root := t.TempDir()

	// valid files
	scannertest.WriteFile(t, filepath.Join(root, "movie.mkv"), "a")
	scannertest.WriteFile(t, filepath.Join(root, "nested", "clip.mp4"), "bb")
	// filtered out by extension
	scannertest.WriteFile(t, filepath.Join(root, "notes.txt"), "ccc")

	validExts := map[string]bool{"mkv": true, "mp4": true}

	var got []ScanFile
	var walkErrors int
	err := WalkMediaLibraryContext(context.Background(), root, validExts,
		func(string, error) { walkErrors++ },
		func(f ScanFile) error {
			got = append(got, f)
			return nil
		},
	)
	must.NoErr(t, err, "WalkMediaLibraryContext returned error")
	if walkErrors != 0 {
		t.Fatalf("unexpected walk errors: %d", walkErrors)
	}

	sort.Slice(got, func(i, j int) bool { return got[i].Path < got[j].Path })
	want := []ScanFile{
		{Path: filepath.Join(root, "movie.mkv"), Ext: "mkv", Size: 1},
		{Path: filepath.Join(root, "nested", "clip.mp4"), Ext: "mp4", Size: 2},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("files = %+v, want %+v", got, want)
	}
}

func TestWalkMediaLibraryContextStopsWhenCanceled(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "movie.mkv")
	scannertest.WriteFile(t, path, "movie")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	err := WalkMediaLibraryContext(ctx, root, map[string]bool{"mkv": true}, func(string, error) {}, func(ScanFile) error {
		called = true
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("WalkMediaLibraryContext error = %v, want context canceled", err)
	}
	if called {
		t.Fatal("expected no files to be processed after cancellation")
	}
}

func TestWalkMediaLibraryMissingRoot(t *testing.T) {
	err := WalkMediaLibraryContext(context.Background(), filepath.Join(t.TempDir(), "does-not-exist"),
		map[string]bool{"mkv": true},
		func(string, error) {},
		func(ScanFile) error { return nil },
	)
	if err == nil {
		t.Fatal("expected an error walking a missing root")
	}
}

func TestWalkMediaLibraryPropagatesOnFileError(t *testing.T) {
	root := t.TempDir()
	scannertest.WriteFile(t, filepath.Join(root, "a.mkv"), "x")
	scannertest.WriteFile(t, filepath.Join(root, "b.mkv"), "y")

	sentinel := errors.New("stop")
	count := 0
	err := WalkMediaLibraryContext(context.Background(), root, map[string]bool{"mkv": true},
		func(string, error) {},
		func(ScanFile) error {
			count++
			return sentinel
		},
	)
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}
	if count != 1 {
		t.Fatalf("expected walk to stop after first onFile error, got %d calls", count)
	}
}

func TestWalkMediaLibrarySymlinksAndSpecialFiles(t *testing.T) {
	for _, ext := range []string{"m4a", "mkv"} {
		t.Run(ext, func(t *testing.T) {
			root := t.TempDir()
			targets := t.TempDir()
			target := filepath.Join(targets, "target")
			scannertest.WriteFile(t, target, "target content with a different size than its link")
			regular := filepath.Join(root, "regular."+ext)
			scannertest.WriteFile(t, regular, "regular")
			link := filepath.Join(root, "linked."+ext)
			broken := filepath.Join(root, "broken."+ext)
			directory := filepath.Join(root, "directory."+ext)
			fifo := filepath.Join(root, "fifo."+ext)
			err := syscall.Mkfifo(fifo, 0600)
			must.NoErr(t, err)
			for path, dest := range map[string]string{link: target, broken: filepath.Join(targets, "missing"), directory: targets, filepath.Join(root, "fifo-link."+ext): fifo} {
				err = os.Symlink(dest, path)
				must.NoErr(t, err)
			}
			// A directory link must never expose descendants to the walker.
			scannertest.WriteFile(t, filepath.Join(targets, "hidden."+ext), "hidden")
			var failures []error
			var files []ScanFile
			err = WalkMediaLibraryContext(context.Background(), root, map[string]bool{ext: true}, func(_ string, err error) { failures = append(failures, err) }, func(file ScanFile) error { files = append(files, file); return nil })
			must.NoErr(t, err)
			expected := []ScanFile{{Path: link, Ext: ext}, {Path: regular, Ext: ext, Size: 7}}
			info, err := os.Stat(target)
			must.NoErr(t, err)
			expected[0].Size = info.Size()
			if !reflect.DeepEqual(files, expected) {
				t.Fatalf("files=%+v, want %+v", files, expected)
			}
			if len(failures) != 1 || !strings.Contains(failures[0].Error(), broken) || !errors.Is(failures[0], os.ErrNotExist) {
				t.Fatalf("walk errors=%v", failures)
			}
		})
	}
}

// An overlay reads through to the scan-lifetime cache but keeps its own
// writes private until the transaction that made them commits and merges.
func TestScanCacheOverlayIsolatesWritesUntilMerged(t *testing.T) {
	base := NewScanCache[string, int]()
	base.Set("committed", 1)
	overlay := base.Overlay()
	value, ok := overlay.Get("committed")
	if !ok || value != 1 {
		t.Fatalf("overlay Get(committed) = %d, %v, want the base entry", value, ok)
	}
	overlay.Set("pending", 2)
	_, ok = base.Get("pending")
	if ok {
		t.Fatal("overlay write reached the base cache before merge")
	}
	value, ok = overlay.Get("pending")
	if !ok || value != 2 {
		t.Fatalf("overlay Get(pending) = %d, %v, want its own write", value, ok)
	}
	_, ok = overlay.Get("missing")
	if ok {
		t.Fatal("missing key reported as present")
	}
	base.MergeFrom(overlay)
	value, ok = base.Get("pending")
	if !ok || value != 2 {
		t.Fatalf("base Get(pending) after merge = %d, %v", value, ok)
	}
}

// Once the server is stopping, a request is refused and a queued scan is
// dropped, so shutdown waits only for the run that is ending.
func TestLauncherStartsNothingOnceItsContextEnds(t *testing.T) {
	var scans sync.WaitGroup
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := 0
	launcher := Launcher{Wait: &scans, Finished: func(bool) { finished++ }, Context: func() context.Context { return ctx }}
	directory := fixedDirectory(sql.NullString{String: "/library", Valid: true})
	release := make(chan struct{})
	begun, ran := 0, 0
	begin := func(ScanScope) { begun++ }

	result := launcher.Start(directory, &Changes{Paths: []string{"a.mkv"}}, begin, func(string, *Changes) { <-release })
	must.Eq(t, "changes status", result.Status, StartStarted)
	result = launcher.Start(directory, nil, begin, func(string, *Changes) { ran++ })
	must.Eq(t, "library scan status", result.Status, StartQueued)
	cancel()
	close(release)
	scans.Wait()
	must.Eq(t, "queued scans begun", begun, 1)
	must.Eq(t, "queued scans run", ran, 0)
	must.Eq(t, "finished callbacks", finished, 0)

	// Refused rather than not configured: the watcher keeps its changes.
	result = launcher.Start(directory, &Changes{Paths: []string{"a.mkv"}}, begin, func(string, *Changes) { ran++ })
	scans.Wait()
	must.Eq(t, "status after the end", result.Status, StartAlreadyRunning)
	must.Eq(t, "scans run after the end", ran, 0)
}

// finish reads the queued scan's directory without the lock, so the server can
// begin to stop during that read.
func TestLauncherDropsAQueuedScanCanceledWhileItReadsItsDirectory(t *testing.T) {
	var scans sync.WaitGroup
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	launcher := Launcher{Wait: &scans, Context: func() context.Context { return ctx }}
	library := sql.NullString{String: "/library", Valid: true}
	release := make(chan struct{})
	begun, reads := 0, 0
	begin := func(ScanScope) { begun++ }

	launcher.Start(fixedDirectory(library), &Changes{Paths: []string{"a.mkv"}}, begin, func(string, *Changes) { <-release })
	result := launcher.Start(func() sql.NullString {
		reads++
		if reads == 2 {
			cancel()
		}
		return library
	}, nil, begin, func(string, *Changes) {})
	must.Eq(t, "library scan status", result.Status, StartQueued)
	close(release)
	scans.Wait()
	must.Eq(t, "directory reads", reads, 2)
	must.Eq(t, "scans begun", begun, 1)
}
