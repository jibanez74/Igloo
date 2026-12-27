package watch

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"igloo/cmd/internal/must"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/scannertest"
)

// probe never runs out, so a filesystem check that stalls on a busy machine
// delays a test instead of pausing its library, which drops the changes the
// test is about. A test of the pause sets its own.
var sessionTestTiming = timing{
	settle:    50 * time.Millisecond,
	maxBatch:  2 * time.Second,
	writeIdle: time.Second,
	quiet:     100 * time.Millisecond,
	retry:     100 * time.Millisecond,
	probe:     time.Hour,
}

var sessionTestPolling = pollTiming{
	interval: 100 * time.Millisecond,
	settle:   50 * time.Millisecond,
	recheck:  100 * time.Millisecond,
	quiet:    200 * time.Millisecond,
	holdCap:  5 * time.Second,
}

// fakeScanner records every run the watcher starts and answers with scripted
// statuses, StartStarted once the script runs out.
type fakeScanner struct {
	calls  chan scanner.Changes
	mu     sync.Mutex
	script []scanner.StartStatus
}

func newFakeScanner() *fakeScanner {
	return &fakeScanner{calls: make(chan scanner.Changes, 100)}
}

func (f *fakeScanner) start(changes scanner.Changes) scanner.StartResult {
	f.mu.Lock()
	status := scanner.StartStarted
	if len(f.script) > 0 {
		status, f.script = f.script[0], f.script[1:]
	}
	f.mu.Unlock()
	f.calls <- changes
	return scanner.StartResult{Status: status}
}

// next waits for the next run.
func (f *fakeScanner) next(t *testing.T) scanner.Changes {
	t.Helper()
	select {
	case changes := <-f.calls:
		return changes
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher started no run")
		return scanner.Changes{}
	}
}

// nextChanges skips catch-up runs and returns the next run of changes.
func (f *fakeScanner) nextChanges(t *testing.T) scanner.Changes {
	t.Helper()
	for {
		changes := f.next(t)
		if !changes.CatchUp {
			return changes
		}
	}
}

// quiet fails if a run starts within wait.
func (f *fakeScanner) quiet(t *testing.T, wait time.Duration) {
	t.Helper()
	select {
	case changes := <-f.calls:
		t.Fatalf("unexpected run: %+v", changes)
	case <-time.After(wait):
	}
}

type watcherFixture struct {
	watcher *Watcher
	scanner *fakeScanner
	root    string
	wait    *sync.WaitGroup
	cancel  context.CancelFunc
}

func newWatcherFixture(t *testing.T, configure func(*Library)) *watcherFixture {
	t.Helper()
	root := t.TempDir()
	fake := newFakeScanner()
	lib := Library{
		Name:         "movies",
		Directory:    func() sql.NullString { return sql.NullString{String: root, Valid: true} },
		Extensions:   map[string]bool{"mkv": true},
		StartChanges: fake.start,
	}
	if configure != nil {
		configure(&lib)
	}
	ctx, cancel := context.WithCancel(context.Background())
	wait := &sync.WaitGroup{}
	w := New(Dependencies{Context: ctx, Wait: wait, Logger: &scannertest.Logger{}, Libraries: []Library{lib}})
	w.timing, w.polling = sessionTestTiming, sessionTestPolling
	fixture := &watcherFixture{watcher: w, scanner: fake, root: root, wait: wait, cancel: cancel}
	t.Cleanup(func() {
		w.Sync(false)
		cancel()
		scannertest.WaitForGroup(t, wait, 5*time.Second, "watcher goroutines to exit")
	})
	return fixture
}

func (f *watcherFixture) path(parts ...string) string {
	return filepath.Join(append([]string{f.root}, parts...)...)
}

// pauses counts how often the watcher has paused a library for reason.
func (f *watcherFixture) pauses(reason string) int {
	logs := f.watcher.deps.Logger.(*scannertest.Logger)
	return logs.WarnCount("library watcher paused the library; nothing is removed until it is back", reason)
}

// waitForPause waits for one pause for reason more than the earlier ones.
func (f *watcherFixture) waitForPause(t *testing.T, reason string, earlier int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for f.pauses(reason) <= earlier {
		if time.Now().After(deadline) {
			t.Fatalf("the library was never paused: %s", reason)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// controlClock makes changes and refused runs wait for longer than a test
// runs, so that only the function it returns makes them due. Layout checks stay
// out of reach: one that stalls would hold up the test's events.
func (f *watcherFixture) controlClock() (advance func()) {
	f.watcher.timing.settle, f.watcher.timing.maxBatch, f.watcher.timing.retry = time.Hour, time.Hour, time.Hour
	f.watcher.polling.recheck = 1000 * time.Hour
	var ahead atomic.Int64
	f.watcher.deps.Now = func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
	return func() { ahead.Add(int64(2 * time.Hour)) }
}

func sortedPaths(changes scanner.Changes) []string {
	paths := slices.Clone(changes.Paths)
	slices.Sort(paths)
	return paths
}

func running(w *Watcher) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.active()
}

func TestWatcherOffMeansNothingRuns(t *testing.T) {
	before := scannertest.InotifyInstances(t)
	fixture := newWatcherFixture(t, nil)
	fixture.watcher.Sync(false)
	if running(fixture.watcher) || scannertest.InotifyInstances(t) != before {
		t.Fatal("a watcher that was never enabled must hold nothing")
	}

	fixture.watcher.Sync(true)
	catchUp := fixture.scanner.next(t)
	if !catchUp.CatchUp {
		t.Fatalf("turning the watcher on must catch up first, got %+v", catchUp)
	}
	if !running(fixture.watcher) || scannertest.InotifyInstances(t) != before+1 {
		t.Fatalf("running watcher: inotify descriptors %d, want %d", scannertest.InotifyInstances(t), before+1)
	}

	fixture.watcher.Sync(false)
	if running(fixture.watcher) || scannertest.InotifyInstances(t) != before {
		t.Fatal("turning the watcher off must close its inotify instance before returning")
	}
	scannertest.WriteFile(t, fixture.path("Ignored (2020)", "ignored.mkv"), "x")
	fixture.scanner.quiet(t, 300*time.Millisecond)
}

func TestWatcherAppliesCreatesWritesRenamesAndRemovals(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	scannertest.WriteFile(t, fixture.path("Old (2001)", "old.mkv"), "old")
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("expected the catch-up first")
	}

	// A copy into a new directory: the directory is watched, then its file.
	scannertest.WriteFile(t, fixture.path("New (2020)", "new.mkv"), "new")
	scannertest.WriteFile(t, fixture.path("New (2020)", "new.srt"), "subtitle")
	got := sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"New (2020)/new.mkv"}) {
		t.Fatalf("copy: %q", got)
	}

	// A file already present in a directory moved in is applied too.
	outside := t.TempDir()
	scannertest.WriteFile(t, filepath.Join(outside, "Moved (2019)", "moved.mkv"), "moved")
	err := os.Rename(filepath.Join(outside, "Moved (2019)"), fixture.path("Moved (2019)"))
	must.NoErr(t, err)
	got = sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"Moved (2019)/moved.mkv"}) {
		t.Fatalf("move in: %q", got)
	}

	// A rename dispatches both names in one run.
	err = os.Rename(fixture.path("New (2020)", "new.mkv"), fixture.path("New (2020)", "renamed.mkv"))
	must.NoErr(t, err)
	got = sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"New (2020)/new.mkv", "New (2020)/renamed.mkv"}) {
		t.Fatalf("rename: %q", got)
	}

	// Removing a directory removes everything beneath it, and its watches.
	err = os.RemoveAll(fixture.path("Old (2001)"))
	must.NoErr(t, err)
	got = sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Contains(got, "Old (2001)") {
		t.Fatalf("removal: %q", got)
	}

	// Writing into a watched file is applied once the writer closes it.
	handle, err := os.OpenFile(fixture.path("Moved (2019)", "moved.mkv"), os.O_WRONLY|os.O_APPEND, 0)
	must.NoErr(t, err)
	_, err = handle.WriteString(" more")
	must.NoErr(t, err)
	fixture.scanner.quiet(t, 400*time.Millisecond)
	err = handle.Close()
	must.NoErr(t, err)
	got = sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"Moved (2019)/moved.mkv"}) {
		t.Fatalf("rewrite: %q", got)
	}
}

func TestWatcherWaitsForAWriterThatChangedTheFileAttributes(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	path := scannertest.WriteFile(t, fixture.path("Movie (2001)", "movie.mkv"), "start")
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("expected the catch-up first")
	}
	handle, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	must.NoErr(t, err)
	_, err = handle.WriteString(" more")
	must.NoErr(t, err)
	err = os.Chmod(path, 0o600)
	must.NoErr(t, err)
	fixture.scanner.quiet(t, sessionTestTiming.writeIdle/2)
	err = handle.Close()
	must.NoErr(t, err)
	got := sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"Movie (2001)/movie.mkv"}) {
		t.Fatalf("after the close: %q", got)
	}
}

func TestWatcherRetriesABusyScannerAndDeferredFiles(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	fixture.scanner.script = []scanner.StartStatus{scanner.StartAlreadyRunning, scanner.StartStarted, scanner.StartAlreadyRunning}
	fixture.watcher.Sync(true)
	// The busy catch-up is retried.
	if !fixture.scanner.next(t).CatchUp || !fixture.scanner.next(t).CatchUp {
		t.Fatal("a refused catch-up must be retried")
	}

	scannertest.WriteFile(t, fixture.path("A (2000)", "a.mkv"), "a")
	first := fixture.scanner.nextChanges(t)
	retried := fixture.scanner.nextChanges(t)
	if !slices.Equal(first.Paths, retried.Paths) {
		t.Fatalf("a refused batch must come back unchanged: %q then %q", first.Paths, retried.Paths)
	}

	// A file the scanner deferred is dispatched again once eligible.
	retried.OnDeferred("A (2000)/a.mkv", time.Now().Add(200*time.Millisecond))
	again := fixture.scanner.nextChanges(t)
	if !slices.Equal(again.Paths, []string{"A (2000)/a.mkv"}) {
		t.Fatalf("deferred file: %q", again.Paths)
	}
}

func TestWatcherKeepsShowsToTheDirectoriesTheScannerWalks(t *testing.T) {
	fixture := newWatcherFixture(t, func(lib *Library) {
		lib.Name = "shows"
		lib.AllowDirectory = func(root, path string) bool {
			rel, _ := filepath.Rel(root, path)
			parts := strings.Split(rel, string(filepath.Separator))
			return len(parts) == 1 || len(parts) == 2 && strings.HasPrefix(parts[1], "Season ")
		}
	})
	fixture.watcher.Sync(true)
	fixture.scanner.next(t)
	scannertest.WriteFile(t, fixture.path("Show", "Season 1", "Extras", "x.mkv"), "x")
	fixture.scanner.quiet(t, 400*time.Millisecond)
	scannertest.WriteFile(t, fixture.path("Show", "Season 1", "S01E01.mkv"), "e")
	got := sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"Show/Season 1/S01E01.mkv"}) {
		t.Fatalf("show changes: %q", got)
	}
}

func TestWatcherPausesALibraryWhoseRootDisappears(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	scannertest.WriteFile(t, fixture.path("A (2000)", "a.mkv"), "a")
	fixture.watcher.Sync(true)
	fixture.scanner.next(t)

	err := os.RemoveAll(fixture.root)
	must.NoErr(t, err)
	// Nothing is dispatched for a library that is gone, not even removals.
	fixture.scanner.quiet(t, 500*time.Millisecond)

	// When it returns, the watcher arms it again and walks it once. It returns
	// whole, as a mounted disk does: a file written after the root reappeared
	// could report its own change after the walk.
	returned := t.TempDir()
	scannertest.WriteFile(t, filepath.Join(returned, "B (2001)", "b.mkv"), "b")
	err = os.Rename(returned, fixture.root)
	must.NoErr(t, err)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("a library that came back must be walked once")
	}
	scannertest.WriteFile(t, fixture.path("C (2002)", "c.mkv"), "c")
	got := sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"C (2002)/c.mkv"}) {
		t.Fatalf("after re-arming: %q", got)
	}
}

func TestWatcherPollsWithoutEvents(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	fixture.watcher.open = func(*sync.WaitGroup) (notifier, error) { return nil, errNotifierUnsupported }
	fixture.watcher.timing.maxBatch = 50 * time.Millisecond
	scannertest.WriteFile(t, fixture.path("Old (2001)", "old.mkv"), "old")
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("a polled library catches up once its snapshot is taken")
	}
	scannertest.WriteFile(t, fixture.path("New (2020)", "new.mkv"), "new")
	got := sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"New (2020)/new.mkv"}) {
		t.Fatalf("polled create: %q", got)
	}
	err := os.Remove(fixture.path("Old (2001)", "old.mkv"))
	must.NoErr(t, err)
	got = sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"Old (2001)/old.mkv"}) {
		t.Fatalf("polled removal: %q", got)
	}
	err = os.Rename(fixture.path("New (2020)", "new.mkv"), fixture.path("New (2020)", "renamed.mkv"))
	must.NoErr(t, err)
	got = sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"New (2020)/new.mkv", "New (2020)/renamed.mkv"}) {
		t.Fatalf("polled rename split across runs: %q", got)
	}
	temp := scannertest.WriteFile(t, fixture.path("New (2020)", "download.part"), "replacement")
	err = os.Rename(temp, fixture.path("New (2020)", "renamed.mkv"))
	must.NoErr(t, err)
	got = sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"New (2020)/renamed.mkv"}) {
		t.Fatalf("polled atomic replacement: %q", got)
	}
}

func TestWatcherReArmsWhenTheRootSettingChanges(t *testing.T) {
	var mu sync.Mutex
	first := t.TempDir()
	current := first
	fixture := newWatcherFixture(t, func(lib *Library) {
		lib.Directory = func() sql.NullString {
			mu.Lock()
			defer mu.Unlock()
			return sql.NullString{String: current, Valid: true}
		}
	})
	fixture.watcher.Sync(true)
	fixture.scanner.next(t)

	second := t.TempDir()
	mu.Lock()
	current = second
	mu.Unlock()
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("a new root must be walked once")
	}
	scannertest.WriteFile(t, filepath.Join(first, "Stale (2000)", "stale.mkv"), "x")
	fixture.scanner.quiet(t, 300*time.Millisecond)
	scannertest.WriteFile(t, filepath.Join(second, "Fresh (2001)", "fresh.mkv"), "x")
	got := sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"Fresh (2001)/fresh.mkv"}) {
		t.Fatalf("after the root changed: %q", got)
	}
}

// scriptedNotifier hands out watch descriptors without a kernel instance, so a
// test can fail additions or inject events.
type scriptedNotifier struct {
	mu     sync.Mutex
	next   int32
	addErr error
	out    chan rawEvent
	once   sync.Once
}

func newScriptedNotifier() *scriptedNotifier {
	return &scriptedNotifier{out: make(chan rawEvent, 16)}
}

func (n *scriptedNotifier) add(string) (int32, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.addErr != nil {
		return 0, n.addErr
	}
	n.next++
	return n.next, nil
}

func (n *scriptedNotifier) remove(int32) error      { return nil }
func (n *scriptedNotifier) events() <-chan rawEvent { return n.out }
func (n *scriptedNotifier) err() error              { return nil }
func (n *scriptedNotifier) close() error            { return nil }

func TestWatcherCatchesUpAfterLostEvents(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	scripted := newScriptedNotifier()
	fixture.watcher.open = func(*sync.WaitGroup) (notifier, error) { return scripted, nil }
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("expected the first catch-up")
	}
	scripted.out <- rawEvent{wd: -1, op: opOverflow}
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("a queue overflow must be followed by a catch-up")
	}
}

// lossyNotifier is the real inotify instance with a switch that holds its
// events back, so a test can drop them, as a full kernel queue does, or pass
// them on when it chooses.
type lossyNotifier struct {
	notifier
	// out is unbuffered: a completed send means the session has read the event.
	out    chan rawEvent
	losing atomic.Bool
	lost   chan rawEvent
	closed chan struct{}
}

func newLossyNotifier(t *testing.T) (*lossyNotifier, func(*sync.WaitGroup) (notifier, error)) {
	t.Helper()
	l := &lossyNotifier{out: make(chan rawEvent), lost: make(chan rawEvent, 4096), closed: make(chan struct{})}
	open := func(wait *sync.WaitGroup) (notifier, error) {
		inner, err := newNotifier(wait)
		if err != nil {
			return nil, err
		}
		l.notifier = inner
		wait.Go(func() {
			defer close(l.out)
			for event := range inner.events() {
				to := l.out
				if l.losing.Load() {
					to = l.lost
				}
				select {
				case to <- event:
				case <-l.closed:
					return
				}
			}
		})
		return l, nil
	}
	return l, open
}

func (l *lossyNotifier) events() <-chan rawEvent { return l.out }

func (l *lossyNotifier) close() error {
	close(l.closed)
	return l.notifier.close()
}

// lose drops events until one with want arrives.
func (l *lossyNotifier) lose(t *testing.T, want op) {
	t.Helper()
	for {
		event := l.nextLost(t)
		if event.op&want != 0 {
			return
		}
	}
}

// pass hands the session the events held back while losing, until it has read
// one with want.
func (l *lossyNotifier) pass(t *testing.T, want op) {
	t.Helper()
	for {
		event := l.nextLost(t)
		l.send(t, event)
		if event.op&want != 0 {
			return
		}
	}
}

func (l *lossyNotifier) nextLost(t *testing.T) rawEvent {
	t.Helper()
	select {
	case event := <-l.lost:
		return event
	case <-time.After(5 * time.Second):
		t.Fatal("the expected event never arrived")
		return rawEvent{}
	}
}

// send returns once the session has read event, which it handles before it
// reads anything else.
func (l *lossyNotifier) send(t *testing.T, event rawEvent) {
	t.Helper()
	select {
	case l.out <- event:
	case <-time.After(5 * time.Second):
		t.Fatal("the session never read the event")
	}
}

// dispatchLater returns once the session has dispatched at the clock that
// advance moved. The session reads an event only once the dispatch before it is
// over: the first send waits out the one under way, the third the one that ran
// at the moved clock, with any pending change long due.
func (l *lossyNotifier) dispatchLater(t *testing.T, advance func()) {
	t.Helper()
	ignored := rawEvent{wd: -1, op: opAttrib}
	l.send(t, ignored)
	advance()
	l.send(t, ignored)
	l.send(t, ignored)
}

func TestWatcherFollowsDirectoriesMovedWhileEventsWereLost(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	scannertest.WriteFile(t, fixture.path("Old (2001)", "old.mkv"), "old")
	scannertest.WriteFile(t, fixture.path("Gone (2002)", "gone.mkv"), "gone")
	lossy, open := newLossyNotifier(t)
	fixture.watcher.open = open
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("expected the first catch-up")
	}

	// A directory renamed inside the library keeps its inode, and with it its
	// watch descriptor; another moves out of the library.
	lossy.losing.Store(true)
	err := os.Rename(fixture.path("Old (2001)"), fixture.path("Renamed (2001)"))
	must.NoErr(t, err)
	lossy.lose(t, opMovedTo)
	outside := t.TempDir()
	err = os.Rename(fixture.path("Gone (2002)"), filepath.Join(outside, "Gone (2002)"))
	must.NoErr(t, err)
	lossy.lose(t, opMovedFrom)
	lossy.losing.Store(false)
	lossy.send(t, rawEvent{wd: -1, op: opOverflow})
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("a queue overflow must be followed by a catch-up")
	}

	scannertest.WriteFile(t, filepath.Join(outside, "Gone (2002)", "elsewhere.mkv"), "elsewhere")
	scannertest.WriteFile(t, fixture.path("Renamed (2001)", "new.mkv"), "new")
	got := sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"Renamed (2001)/new.mkv"}) {
		t.Fatalf("after the overflow: %q", got)
	}
	fixture.scanner.quiet(t, 300*time.Millisecond)
}

func TestWatcherPollsWhenTheWatchLimitIsReached(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	scripted := newScriptedNotifier()
	scripted.addErr = os.NewSyscallError("inotify_add_watch", syscall.ENOSPC)
	fixture.watcher.open = func(*sync.WaitGroup) (notifier, error) { return scripted, nil }
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("the polled library must still catch up")
	}
	scannertest.WriteFile(t, fixture.path("New (2020)", "new.mkv"), "new")
	got := sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"New (2020)/new.mkv"}) {
		t.Fatalf("polled create after the watch limit: %q", got)
	}
}

func TestWatcherPollsWhenTheNotifierStops(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	scripted := newScriptedNotifier()
	fixture.watcher.open = func(*sync.WaitGroup) (notifier, error) { return scripted, nil }
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("expected the first catch-up")
	}
	close(scripted.out)
	// Moving to the poller arms the library again, which walks it once.
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("a library moved to the poller must be walked once")
	}
	scannertest.WriteFile(t, fixture.path("New (2020)", "new.mkv"), "new")
	got := sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"New (2020)/new.mkv"}) {
		t.Fatalf("polled create after the notifier stopped: %q", got)
	}
}

func TestWatcherPausesOnUnmountUntilTheLibraryIsBack(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	scripted := newScriptedNotifier()
	fixture.watcher.open = func(*sync.WaitGroup) (notifier, error) { return scripted, nil }
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("expected the first catch-up")
	}
	// The root is the first directory watched.
	scripted.out <- rawEvent{wd: 1, op: opUnmount}
	// The root is still present, so the next layout check arms it again and
	// walks it once rather than trusting what it missed.
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("a library back after an unmount must be walked once")
	}
}

func TestWatcherIdlesALibraryWhoseDirectoryIsCleared(t *testing.T) {
	var mu sync.Mutex
	root := t.TempDir()
	configured := true
	fixture := newWatcherFixture(t, func(lib *Library) {
		lib.Directory = func() sql.NullString {
			mu.Lock()
			defer mu.Unlock()
			return sql.NullString{String: root, Valid: configured}
		}
	})
	fixture.watcher.Sync(true)
	fixture.scanner.next(t)

	mu.Lock()
	configured = false
	mu.Unlock()
	fixture.watcher.Sync(true)
	scannertest.WriteFile(t, filepath.Join(root, "Ignored (2020)", "ignored.mkv"), "x")
	fixture.scanner.quiet(t, 400*time.Millisecond)

	mu.Lock()
	configured = true
	mu.Unlock()
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("a library configured again must be walked once")
	}
}

func TestWatcherPausesALibraryWhoseRootDoesNotAnswer(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	fixture.watcher.timing.probe = time.Second
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	probes := make(chan struct{}, 10)
	fixture.watcher.resolve = func(root string) (string, error) {
		probes <- struct{}{}
		<-hang
		return resolveRoot(root)
	}
	fixture.watcher.Sync(true)
	scannertest.WaitForSignal(t, probes, 5*time.Second, "the root probe")
	// Nothing is dispatched for a library that does not answer, and the
	// hanging stat is not retried while it still hangs.
	fixture.waitForPause(t, "the library directory did not answer", 0)
	fixture.scanner.quiet(t, 1500*time.Millisecond)
	if len(probes) != 0 {
		t.Fatalf("%d more probes started while the first still hung", len(probes))
	}
	started := time.Now()
	fixture.watcher.Sync(false)
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("turning the watcher off waited %s on a root that does not answer", elapsed)
	}
}

func TestWatcherStartsNothingOnceTheScanContextEnded(t *testing.T) {
	before := scannertest.InotifyInstances(t)
	fixture := newWatcherFixture(t, nil)
	fixture.cancel()
	fixture.watcher.Sync(true)
	if running(fixture.watcher) || scannertest.InotifyInstances(t) != before {
		t.Fatal("a watcher whose scan context ended must not start a session")
	}
	fixture.scanner.quiet(t, 300*time.Millisecond)
}

// TestWatcherAppliesNothingDuringALibraryScan drives the scanners' real
// launcher: the watcher keeps collecting events while a library scan runs,
// but every run it asks for is refused until the scan ends, and what it saw
// meanwhile is applied afterwards.
func TestWatcherAppliesNothingDuringALibraryScan(t *testing.T) {
	var scans sync.WaitGroup
	launcher := &scanner.Launcher{Wait: &scans}
	var scanning, overlapped atomic.Bool
	runs := make(chan scanner.Changes, 100)
	requested := make(chan struct{}, 100)
	fixture := newWatcherFixture(t, func(lib *Library) {
		lib.StartChanges = func(changes scanner.Changes) scanner.StartResult {
			requested <- struct{}{}
			return launcher.Start(lib.Directory, &changes, func(scanner.ScanScope) {}, func(_ string, changes *scanner.Changes) {
				if scanning.Load() {
					overlapped.Store(true)
				}
				runs <- *changes
			})
		}
	})
	t.Cleanup(func() {
		// The watcher starts scans, so it stops before the wait for them.
		fixture.watcher.Sync(false)
		scans.Wait()
	})
	gate, release := newGate(t)
	scanning.Store(true)
	launcher.Start(func() sql.NullString { return sql.NullString{String: fixture.root, Valid: true} }, nil, func(scanner.ScanScope) {}, func(string, *scanner.Changes) {
		<-gate
		scanning.Store(false)
	})

	fixture.watcher.Sync(true)
	// The catch-up is asked for once the library is armed; it is refused.
	scannertest.WaitForSignal(t, requested, 5*time.Second, "the catch-up request")
	scannertest.WriteFile(t, fixture.path("New (2020)", "new.mkv"), "new")
	select {
	case changes := <-runs:
		t.Fatalf("a run started during the library scan: %+v", changes)
	case <-time.After(time.Second):
	}

	release()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case changes := <-runs:
			if overlapped.Load() {
				t.Fatal("a watcher run overlapped the library scan")
			}
			if slices.Equal(changes.Paths, []string{"New (2020)/new.mkv"}) {
				return
			}
		case <-deadline:
			t.Fatal("the change seen during the scan was never applied")
		}
	}
}

func TestWatcherSettlesPolledDeferralsAgain(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	fixture.watcher.open = func(*sync.WaitGroup) (notifier, error) { return nil, errNotifierUnsupported }
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("a polled library catches up once its snapshot is taken")
	}
	path := scannertest.WriteFile(t, fixture.path("New (2020)", "new.mkv"), "new")
	changes := fixture.scanner.nextChanges(t)
	if !slices.Equal(changes.Paths, []string{"New (2020)/new.mkv"}) {
		t.Fatalf("polled create: %q", changes.Paths)
	}
	// The scanner found the file changing again and deferred it; the
	// poller must see it hold still through its own quiet period before
	// the batch's shorter one may dispatch it.
	err := os.WriteFile(path, []byte("new, resumed"), 0o644)
	must.NoErr(t, err)
	changes.OnDeferred("New (2020)/new.mkv", time.Time{})
	fixture.scanner.quiet(t, sessionTestPolling.quiet*3/4)
	again := fixture.scanner.nextChanges(t)
	if !slices.Equal(again.Paths, []string{"New (2020)/new.mkv"}) {
		t.Fatalf("deferred polled file: %q", again.Paths)
	}
}

func TestProbeRootResolvesARelativeRoot(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	err := os.Mkdir(filepath.Join(dir, "lib"), 0o755)
	must.NoErr(t, err)
	want, err := filepath.EvalSymlinks(filepath.Join(dir, "lib"))
	must.NoErr(t, err)
	probe := probeRoot(resolveRoot, "lib")
	if probe.err != nil || probe.resolved != want {
		t.Fatalf("probeRoot(lib) = %+v, want %s", probe, want)
	}
}

func TestWatcherFollowsRetargetedParentSymlink(t *testing.T) {
	for _, polling := range []bool{false, true} {
		for _, broken := range []bool{false, true} {
			t.Run(fmt.Sprintf("polling=%v/broken=%v", polling, broken), func(t *testing.T) {
				oldParent, newParent := t.TempDir(), t.TempDir()
				oldRoot, newRoot := filepath.Join(oldParent, "media"), filepath.Join(newParent, "media")
				scannertest.WriteFile(t, filepath.Join(oldRoot, "old.mkv"), "old")
				scannertest.WriteFile(t, filepath.Join(newRoot, "Existing", "new.mkv"), "new")
				link := filepath.Join(t.TempDir(), "library")
				retargetSymlink(t, link, oldParent)
				fixture := newWatcherFixture(t, func(lib *Library) {
					lib.Directory = func() sql.NullString {
						return sql.NullString{String: filepath.Join(link, "media"), Valid: true}
					}
				})
				// The watcher resolves the root before it applies anything, so it
				// applies nothing between the two steps of the change below.
				var changing sync.Mutex
				fixture.watcher.resolve = func(root string) (string, error) {
					changing.Lock()
					defer changing.Unlock()
					return resolveRoot(root)
				}
				leaveOldParent := func(target string) {
					changing.Lock()
					defer changing.Unlock()
					scannertest.WriteFile(t, filepath.Join(oldRoot, "pending.mkv"), "obsolete")
					retargetSymlink(t, link, target)
				}
				if polling {
					fixture.watcher.open = func(*sync.WaitGroup) (notifier, error) { return nil, errNotifierUnsupported }
				}
				fixture.watcher.Sync(true)
				catchUp := fixture.scanner.next(t)
				if !catchUp.CatchUp {
					t.Fatal("expected initial catch-up")
				}
				fixture.scanner.quiet(t, 3*sessionTestPolling.interval)
				if broken {
					leaveOldParent(filepath.Join(t.TempDir(), "missing"))
					fixture.scanner.quiet(t, 5*sessionTestPolling.recheck)
					retargetSymlink(t, link, newParent)
				} else {
					leaveOldParent(newParent)
				}
				catchUp = fixture.scanner.next(t)
				if !catchUp.CatchUp {
					t.Fatal("retargeting must catch up before dispatching changes")
				}
				scannertest.WriteFile(t, filepath.Join(oldRoot, "obsolete.mkv"), "obsolete")
				scannertest.WriteFile(t, filepath.Join(newRoot, "fresh.mkv"), "fresh")
				got := fixture.scanner.next(t)
				if got.CatchUp || !slices.Equal(got.Paths, []string{"fresh.mkv"}) {
					t.Fatalf("after retargeting: %+v", got)
				}
				fixture.scanner.quiet(t, 3*sessionTestPolling.interval)
			})
		}
	}
}

func TestSessionRearmsRetargetedPollBeforeApplyingChanges(t *testing.T) {
	root := t.TempDir()
	stopped := false
	lib := &library{
		Library: Library{Directory: func() sql.NullString { return sql.NullString{String: root, Valid: true} }},
		root:    root, resolved: t.TempDir(), mode: modePoll, generation: 2,
		pending: newPending(defaultTiming), stopPoll: func() { stopped = true },
	}
	lib.pending.note("obsolete.mkv", changeRemoved, time.Now(), false)
	s := &session{
		ctx: context.Background(), deps: Dependencies{Now: time.Now, Logger: &scannertest.Logger{}},
		timing: defaultTiming, polling: defaultPollTiming, resolve: resolveRoot,
		notifier: newScriptedNotifier(), watches: make(map[int32]*watchedDir), dirs: make(map[string]int32),
		setups: make(chan setupResult), orphans: make(map[int32]bool),
	}
	s.handlePoll(pollReport{
		library: lib, generation: 2, retargeted: true,
		changes: []polledChange{{rel: "also-obsolete.mkv", kind: changeRemoved}},
	})
	if lib.mode != modeArming || !lib.pending.empty() {
		t.Fatalf("retarget did not start setting up inotify: %+v", lib)
	}
	s.handleSetup(<-s.setups)
	if !stopped || lib.mode != modeInotify || lib.resolved != root || !lib.catchUp || !lib.pending.empty() {
		t.Fatalf("retarget did not replace the poller and discard old changes: %+v", lib)
	}
	// Even a matching generation is stale after switching to inotify.
	s.handlePoll(pollReport{library: lib, generation: 2, offline: true})
	if lib.offline {
		t.Fatal("old poller paused the new inotify backend")
	}
}

func TestLayoutCheckPausesWhileAnEarlierProbeStillHangs(t *testing.T) {
	root := t.TempDir()
	lib := &library{root: root, resolved: root, mode: modeInotify, catchUp: true, pending: newPending(defaultTiming)}
	lib.pending.note("pending.mkv", changeRemoved, time.Now(), false)
	lib.probing.Store(true)
	s := &session{
		ctx: context.Background(), deps: Dependencies{Now: time.Now, Logger: &scannertest.Logger{}},
		timing: defaultTiming, polling: defaultPollTiming,
	}
	s.checkLayout(lib)
	if !lib.offline || lib.catchUp || !lib.pending.empty() {
		t.Fatal("a check that could not resolve the root left work eligible for dispatch")
	}
}

// A panic on the session goroutine ends the session as turning the watcher off
// would; the next Sync, at a settings save, starts a new one.
func TestWatcherSessionThatPanicsStopsUntilTheNextSync(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	logs := fixture.watcher.deps.Logger.(*scannertest.Logger)
	fixture.watcher.open = func(*sync.WaitGroup) (notifier, error) { panic("open exploded") }
	fixture.watcher.Sync(true)
	scannertest.WaitForSignal(t, fixture.watcher.session.done, 5*time.Second, "the session to end")
	if running(fixture.watcher) {
		t.Fatal("a session that panicked still counts as running")
	}
	must.Eq(t, "logged panics", logs.ErrorCount("library watcher panicked"), 1)

	fixture.watcher.open = newNotifier
	fixture.watcher.Sync(true)
	catchUp := fixture.scanner.next(t)
	if !catchUp.CatchUp || !running(fixture.watcher) {
		t.Fatalf("Sync after a panic: running=%t first run %+v", running(fixture.watcher), catchUp)
	}
}

// A setup walk that panics takes its library offline instead of leaving it
// arming, and the session goes on.
func TestWatcherSetupThatPanicsTakesTheLibraryOffline(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	logs := fixture.watcher.deps.Logger.(*scannertest.Logger)
	fixture.watcher.mountPoints = func() ([]string, error) { panic("mount table exploded") }
	fixture.watcher.Sync(true)
	fixture.waitForPause(t, errSetUpPanicked.Error(), 0)
	// Offline libraries are rechecked, so the setup may have panicked again.
	if logs.ErrorCount("library watcher setup of movies panicked") == 0 || !running(fixture.watcher) {
		t.Fatal("a setup panic stopped the session")
	}
	fixture.watcher.Sync(false)
	if logs.ErrorCount("library watcher panicked") != 0 {
		t.Fatal("the session itself panicked")
	}
}

// The setup's watches made before a panic come back with it, so the session
// releases them with the failed setup's.
func TestSetUpThatPanicsReturnsTheWatchesItMade(t *testing.T) {
	root := t.TempDir()
	scannertest.WriteFile(t, filepath.Join(root, "A (2000)", "a.mkv"), "a")
	allow := func(root, path string) bool { panic("allow exploded") }
	_, watches, err := guardedSetUp(t.Context(), newScriptedNotifier(), &scannertest.Logger{}, "movies", root, allow, map[string]bool{"mkv": true}, func() ([]string, error) { return nil, nil })
	if !errors.Is(err, errSetUpPanicked) || len(watches) != 1 || watches[0].path != root {
		t.Fatalf("err=%v watches=%+v, want the panic and the root's watch", err, watches)
	}
}

// A poller that panics pauses its library, which the next settings save arms
// again; a library that kept counting as polled would never be re-armed.
func TestWatcherPollerThatPanicsPausesTheLibraryUntilTheNextSync(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	logs := fixture.watcher.deps.Logger.(*scannertest.Logger)
	fixture.watcher.open = func(*sync.WaitGroup) (notifier, error) { return nil, errNotifierUnsupported }
	var calls atomic.Int32
	fixture.watcher.mountPoints = func() ([]string, error) {
		first := calls.Add(1) == 1
		if first {
			panic("mount table exploded")
		}
		return nil, nil
	}
	fixture.watcher.Sync(true)
	fixture.waitForPause(t, "movies", 0)
	must.Eq(t, "logged poller panics", logs.ErrorCount("library watcher poll of movies panicked"), 1)

	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("the settings save did not arm the library again")
	}
}

func TestBoundedCheckThatPanicsFreesTheLibrary(t *testing.T) {
	var busy atomic.Bool
	logs := &scannertest.Logger{}
	started := time.Now()
	_, answered := bounded(context.Background(), logs, &busy, time.Minute, func() int { panic("check exploded") })
	elapsed := time.Since(started)
	if answered || busy.Load() || elapsed > 5*time.Second {
		t.Fatalf("answered=%t busy=%t after %s, want no answer at once and the library free", answered, busy.Load(), elapsed)
	}
	must.Eq(t, "logged panics", logs.ErrorCount("library watcher check panicked"), 1)
}

func TestBoundedIsFreeAgainOnceItReturns(t *testing.T) {
	var busy atomic.Bool
	// A caller that acts on the answer, such as checkLayout re-arming the
	// library, runs the next bounded check at once; it must not find the
	// answered check still marked busy.
	for range 10000 {
		_, answered := bounded(context.Background(), &scannertest.Logger{}, &busy, time.Second, func() int { return 1 })
		if !answered {
			t.Fatal("a check that answered reported no answer")
		}
		if busy.Load() {
			t.Fatal("bounded returned while its finished check still held the library")
		}
	}
}

// lockedDirectory creates a directory the server cannot read, so inotify
// cannot watch it.
func lockedDirectory(t *testing.T, path string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	err := os.Mkdir(path, 0)
	must.NoErr(t, err)
	t.Cleanup(func() { _ = os.Chmod(path, 0o755) })
}

func TestWatcherSkipsDirectoriesItCannotRead(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	logger := fixture.watcher.deps.Logger.(*scannertest.Logger)
	scannertest.WriteFile(t, fixture.path("Open (2020)", "open.mkv"), "open")
	lockedDirectory(t, fixture.path("Locked (2019)"))
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("a library with an unreadable directory must still be armed and walked")
	}

	// A new directory nobody lets the server read is skipped too.
	lockedDirectory(t, fixture.path("Locked (2021)"))
	scannertest.WriteFile(t, fixture.path("Open (2020)", "new.mkv"), "new")
	got := sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"Open (2020)/new.mkv"}) {
		t.Fatalf("create beside an unreadable directory: %q", got)
	}
	if logger.WarnMentions("library watcher switched the library to polling", "movies") {
		t.Fatal("an unreadable directory moved the library to polling")
	}
	if !logger.WarnMentions("library watcher cannot read a directory; changes inside it need a library scan", "Locked (2021)") {
		t.Fatal("the unreadable directory was not logged")
	}
}

func TestWatcherPausesALibraryWhoseLayoutCheckHangs(t *testing.T) {
	const noAnswer = "the library directory did not answer"
	var hanging atomic.Bool
	var fixture *watcherFixture
	earlier := 0
	fixture = newWatcherFixture(t, func(lib *Library) {
		start := lib.StartChanges
		// The session starts the catch-up between two layout checks: the next
		// one hangs, and a pause after a slow start is not taken for its own.
		lib.StartChanges = func(changes scanner.Changes) scanner.StartResult {
			if hanging.CompareAndSwap(false, true) {
				earlier = fixture.pauses(noAnswer)
			}
			return start(changes)
		}
	})
	fixture.watcher.timing.probe = time.Second
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	entered := make(chan struct{}, 10)
	fixture.watcher.resolve = func(root string) (string, error) {
		if hanging.Load() {
			entered <- struct{}{}
			<-hang
		}
		return resolveRoot(root)
	}
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("expected the catch-up first")
	}
	scannertest.WaitForSignal(t, entered, 5*time.Second, "the layout check's root resolution")
	// The check gives up after the probe timeout and pauses the library;
	// nothing is dispatched for it meanwhile.
	scannertest.WriteFile(t, fixture.path("New (2020)", "new.mkv"), "new")
	fixture.waitForPause(t, noAnswer, earlier)
	fixture.scanner.quiet(t, 1500*time.Millisecond)
	started := time.Now()
	fixture.watcher.Sync(false)
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("turning the watcher off waited %s on a layout check that hangs", elapsed)
	}
}

// A retargeted inotify root is noticed before its next run of changes
// dispatches, not only at the next layout check: the old target's watches
// still report changes, which the scanner would resolve against the new one.
func TestWatcherChecksASymlinkedRootBeforeDispatching(t *testing.T) {
	oldRoot, newRoot := t.TempDir(), t.TempDir()
	scannertest.WriteFile(t, filepath.Join(newRoot, "existing.mkv"), "existing")
	link := filepath.Join(t.TempDir(), "library")
	retargetSymlink(t, link, oldRoot)
	fixture := newWatcherFixture(t, func(lib *Library) {
		lib.Directory = func() sql.NullString { return sql.NullString{String: link, Valid: true} }
	})
	fixture.watcher.polling.recheck = time.Hour
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("expected the catch-up first")
	}
	retargetSymlink(t, link, newRoot)
	scannertest.WriteFile(t, filepath.Join(oldRoot, "obsolete.mkv"), "obsolete")
	got := fixture.scanner.next(t)
	if !got.CatchUp {
		t.Fatalf("a change from the old target dispatched after the retarget: %+v", got)
	}
	scannertest.WriteFile(t, filepath.Join(newRoot, "fresh.mkv"), "fresh")
	got = fixture.scanner.next(t)
	if got.CatchUp || !slices.Equal(got.Paths, []string{"fresh.mkv"}) {
		t.Fatalf("after the retarget: %+v", got)
	}
}

// hookedNotifier is the real inotify instance with a hook run before each
// watch is added, and a record of the watches added and removed.
type hookedNotifier struct {
	notifier
	hook    func(path string)
	mu      sync.Mutex
	added   map[string]int32
	removed map[int32]bool
}

func newHookedNotifier(hook func(path string)) (*hookedNotifier, func(*sync.WaitGroup) (notifier, error)) {
	h := &hookedNotifier{hook: hook, added: make(map[string]int32), removed: make(map[int32]bool)}
	open := func(wait *sync.WaitGroup) (notifier, error) {
		inner, err := newNotifier(wait)
		if err != nil {
			return nil, err
		}
		h.notifier = inner
		return h, nil
	}
	return h, open
}

func (h *hookedNotifier) add(path string) (int32, error) {
	h.hook(path)
	wd, err := h.notifier.add(path)
	if err == nil {
		h.mu.Lock()
		h.added[path] = wd
		h.mu.Unlock()
	}
	return wd, err
}

func (h *hookedNotifier) remove(wd int32) error {
	h.mu.Lock()
	h.removed[wd] = true
	h.mu.Unlock()
	return h.notifier.remove(wd)
}

func (h *hookedNotifier) wd(t *testing.T, path string) int32 {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	wd, ok := h.added[path]
	if !ok {
		t.Fatalf("no watch was added for %s", path)
	}
	return wd
}

func (h *hookedNotifier) wasRemoved(wd int32) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.removed[wd]
}

func resolvedTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must.NoErr(t, err)
	return dir
}

func TestWatcherKeepsOtherLibrariesRunningWhileASetupHangs(t *testing.T) {
	hungRoot, root := resolvedTempDir(t), resolvedTempDir(t)
	hungDir := filepath.Join(hungRoot, "Hung (2020)")
	scannertest.WriteFile(t, filepath.Join(hungDir, "hung.mkv"), "hung")
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	entered := make(chan struct{}, 1)
	_, open := newHookedNotifier(func(path string) {
		if path == hungDir {
			entered <- struct{}{}
			<-hang
		}
	})
	hung := newFakeScanner()
	directoryOf := func(root string) func() sql.NullString {
		return func() sql.NullString { return sql.NullString{String: root, Valid: true} }
	}
	fixture := newWatcherFixture(t, func(lib *Library) { lib.Directory = directoryOf(root) })
	fixture.watcher.deps.Libraries = append(fixture.watcher.deps.Libraries, Library{
		Name: "hung", Directory: directoryOf(hungRoot), Extensions: map[string]bool{"mkv": true}, StartChanges: hung.start,
	})
	fixture.watcher.open = open
	fixture.watcher.Sync(true)
	scannertest.WaitForSignal(t, entered, 5*time.Second, "the hanging setup walk")

	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("the other library must be armed and walked")
	}
	scannertest.WriteFile(t, filepath.Join(root, "New (2020)", "new.mkv"), "new")
	got := sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"New (2020)/new.mkv"}) {
		t.Fatalf("create while another library's setup hangs: %q", got)
	}
	hung.quiet(t, 300*time.Millisecond)
	started := time.Now()
	fixture.watcher.Sync(false)
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("turning the watcher off waited %s on a setup that hangs", elapsed)
	}
}

// A setup that finishes after its library was armed again hands back watches
// nobody registered. The kernel answers a directory watched twice with the
// same watch, so they are released only once no setup is in flight, and a
// watch the newer setup registered stays.
func TestWatcherReleasesTheWatchesOfAStaleSetup(t *testing.T) {
	first, second := resolvedTempDir(t), resolvedTempDir(t)
	scannertest.WriteFile(t, filepath.Join(first, "A (2020)", "a.mkv"), "a")
	scannertest.WriteFile(t, filepath.Join(second, "B (2020)", "b.mkv"), "b")
	var mu sync.Mutex
	root := first
	fixture := newWatcherFixture(t, func(lib *Library) {
		lib.Directory = func() sql.NullString {
			mu.Lock()
			defer mu.Unlock()
			return sql.NullString{String: root, Valid: true}
		}
	})
	configure := func(next string) {
		mu.Lock()
		root = next
		mu.Unlock()
		fixture.watcher.Sync(true)
	}
	gate, release := newGate(t)
	entered := make(chan struct{}, 1)
	var gated atomic.Bool
	gated.Store(true)
	hooked, open := newHookedNotifier(func(path string) {
		if path == first && gated.CompareAndSwap(true, false) {
			entered <- struct{}{}
			<-gate
		}
	})
	fixture.watcher.open = open
	fixture.watcher.Sync(true)
	scannertest.WaitForSignal(t, entered, 5*time.Second, "the first setup")

	// Re-armed twice while the first setup still walks: once onto another
	// root, and back onto the first, whose new setup finishes first.
	configure(second)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("expected the second root's catch-up")
	}
	configure(first)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("expected the first root's catch-up")
	}
	release()

	secondWatches := []int32{hooked.wd(t, second), hooked.wd(t, filepath.Join(second, "B (2020)"))}
	deadline := time.Now().Add(5 * time.Second)
	for !hooked.wasRemoved(secondWatches[0]) || !hooked.wasRemoved(secondWatches[1]) {
		if time.Now().After(deadline) {
			t.Fatal("the watches of the root no longer configured were never released")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, path := range []string{first, filepath.Join(first, "A (2020)")} {
		if hooked.wasRemoved(hooked.wd(t, path)) {
			t.Fatalf("the stale setup released %s, which the newer setup registered", path)
		}
	}
	scannertest.WriteFile(t, filepath.Join(first, "A (2020)", "new.mkv"), "new")
	got := sortedPaths(fixture.scanner.nextChanges(t))
	if !slices.Equal(got, []string{"A (2020)/new.mkv"}) {
		t.Fatalf("create after the stale setup finished: %q", got)
	}
}

// newGate is a gate for a setup walk or a scan to wait on. The end of the test
// opens it too, so a failure strands neither.
func newGate(t *testing.T) (<-chan struct{}, func()) {
	t.Helper()
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	return gate, release
}

// A directory created after the setup walk listed its parent is reported by
// the parent's watch before the session registered it; the event is held and
// applied once the setup lands, so the new directory is watched too.
func TestWatcherWatchesADirectoryCreatedDuringTheSetupWalk(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	root, err := filepath.EvalSymlinks(fixture.root)
	must.NoErr(t, err)
	slow := filepath.Join(root, "Slow (2019)")
	scannertest.WriteFile(t, filepath.Join(slow, "slow.mkv"), "slow")
	gate, release := newGate(t)
	entered := make(chan struct{}, 1)
	lossy, open := newHookedLossyNotifier(t, func(path string) {
		if path == slow {
			entered <- struct{}{}
			<-gate
		}
	})
	fixture.watcher.open = open
	fixture.watcher.Sync(true)
	scannertest.WaitForSignal(t, entered, 5*time.Second, "the setup walk")
	lossy.losing.Store(true)
	scannertest.WriteFile(t, fixture.path("Late (2021)", "late.mkv"), "late")
	lossy.pass(t, opCreate)
	lossy.losing.Store(false)
	release()
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("expected the catch-up first")
	}
	scannertest.WriteFile(t, fixture.path("Late (2021)", "later.mkv"), "later")
	deadline := time.After(5 * time.Second)
	for {
		select {
		case changes := <-fixture.scanner.calls:
			if slices.Contains(changes.Paths, "Late (2021)/later.mkv") {
				return
			}
		case <-deadline:
			t.Fatal("a directory created during the setup walk was never watched")
		}
	}
}

// Events lost while a library is still being set up may hide a directory its
// walk already passed, so it is armed again once the setup lands; one
// catch-up follows.
func TestWatcherWalksAgainAfterEventsLostDuringTheSetup(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	root, err := filepath.EvalSymlinks(fixture.root)
	must.NoErr(t, err)
	slow := filepath.Join(root, "Slow (2019)")
	scannertest.WriteFile(t, filepath.Join(slow, "slow.mkv"), "slow")
	gate, release := newGate(t)
	entered := make(chan struct{}, 1)
	lossy, open := newHookedLossyNotifier(t, func(path string) {
		if path == slow {
			entered <- struct{}{}
			<-gate
		}
	})
	fixture.watcher.open = open
	fixture.watcher.Sync(true)
	scannertest.WaitForSignal(t, entered, 5*time.Second, "the setup walk")
	lossy.losing.Store(true)
	scannertest.WriteFile(t, fixture.path("Lost (2021)", "lost.mkv"), "lost")
	lossy.lose(t, opCreate)
	lossy.losing.Store(false)
	lossy.send(t, rawEvent{wd: -1, op: opOverflow})
	release()
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("expected the catch-up")
	}
	// A second catch-up owed would run before this change.
	scannertest.WriteFile(t, fixture.path("Lost (2021)", "later.mkv"), "later")
	got := fixture.scanner.next(t)
	if got.CatchUp || !slices.Equal(got.Paths, []string{"Lost (2021)/later.mkv"}) {
		t.Fatalf("create in a directory whose events were lost during the setup: %+v", got)
	}
}

// A removal seen before an overflow may be half of a rename whose new name
// was lost. Dispatched alone, it would delete an episode and its progress, so
// the library is armed again and its catch-up, which sees both names at once,
// comes first.
func TestWatcherHoldsChangesUntilTheCatchUpAfterLostEvents(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	advance := fixture.controlClock()
	root, err := filepath.EvalSymlinks(fixture.root)
	must.NoErr(t, err)
	episode := filepath.Join(root, "Show (2020)", "ep.mkv")
	scannertest.WriteFile(t, episode, "ep")
	gate, release := newGate(t)
	entered := make(chan struct{}, 1)
	var gated atomic.Bool
	lossy, open := newHookedLossyNotifier(t, func(path string) {
		if path == root && gated.CompareAndSwap(true, false) {
			entered <- struct{}{}
			<-gate
		}
	})
	fixture.watcher.open = open
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("expected the first catch-up")
	}

	gated.Store(true)
	lossy.losing.Store(true)
	err = os.Remove(episode)
	must.NoErr(t, err)
	lossy.pass(t, opDelete)
	lossy.losing.Store(false)
	lossy.send(t, rawEvent{wd: -1, op: opOverflow})
	scannertest.WaitForSignal(t, entered, 5*time.Second, "the setup after the lost events")
	lossy.dispatchLater(t, advance)
	if len(fixture.scanner.calls) > 0 {
		t.Fatalf("a run started before the catch-up: %+v", <-fixture.scanner.calls)
	}
	release()
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("the catch-up must come before the held removal")
	}
	lossy.dispatchLater(t, advance)
	if len(fixture.scanner.calls) > 0 {
		t.Fatalf("the removal seen before the lost events was applied: %+v", <-fixture.scanner.calls)
	}
}

// The catch-up comes first however often the scanner refuses it, and the
// changes seen meanwhile, long due by then, follow it in one run.
func TestWatcherHoldsChangesWhileTheCatchUpIsRefused(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	fixture.scanner.script = []scanner.StartStatus{scanner.StartAlreadyRunning, scanner.StartAlreadyRunning, scanner.StartAlreadyRunning}
	advance := fixture.controlClock()
	lossy, open := newLossyNotifier(t)
	fixture.watcher.open = open
	scannertest.WriteFile(t, fixture.path("old.mkv"), "old")
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("expected the first catch-up")
	}

	// Nothing is lost: the events are handed over one by one, so the session
	// has both changes before the clock moves.
	lossy.losing.Store(true)
	scannertest.WriteFile(t, fixture.path("new.mkv"), "new")
	lossy.pass(t, opCloseWrite)
	err := os.Remove(fixture.path("old.mkv"))
	must.NoErr(t, err)
	lossy.pass(t, opDelete)
	for range 2 {
		lossy.dispatchLater(t, advance)
		refused := fixture.scanner.next(t)
		if !refused.CatchUp || len(fixture.scanner.calls) > 0 {
			t.Fatalf("while the catch-up is refused, only it may be asked for: %+v and %d more", refused, len(fixture.scanner.calls))
		}
	}

	lossy.dispatchLater(t, advance)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("the catch-up must come before the held changes")
	}
	held := fixture.scanner.next(t)
	if held.CatchUp || !slices.Equal(held.Paths, []string{"new.mkv", "old.mkv"}) || len(fixture.scanner.calls) > 0 {
		t.Fatalf("the changes held back must follow in one run: %+v and %d more", held, len(fixture.scanner.calls))
	}
}

// A copy running while a library is set up writes far more events than the
// early buffer holds. A file's change needs no replay, since the catch-up
// after the setup walks the whole library, so the copy must not count as lost
// events and make the library walk again.
func TestWatcherWalksOnceWhileACopyRunsDuringTheSetup(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	root, err := filepath.EvalSymlinks(fixture.root)
	must.NoErr(t, err)
	slow := filepath.Join(root, "Slow (2019)")
	scannertest.WriteFile(t, filepath.Join(slow, "slow.mkv"), "slow")
	gate, release := newGate(t)
	entered := make(chan struct{}, 1)
	var rootWalks atomic.Int32
	lossy, open := newHookedLossyNotifier(t, func(path string) {
		switch path {
		case root:
			rootWalks.Add(1)
		case slow:
			if rootWalks.Load() == 1 {
				entered <- struct{}{}
				<-gate
			}
		}
	})
	fixture.watcher.open = open
	fixture.watcher.Sync(true)
	scannertest.WaitForSignal(t, entered, 5*time.Second, "the setup walk")
	lossy.losing.Store(true)
	// Two files written in turn, so the kernel cannot merge their events.
	files := make([]*os.File, 2)
	for i := range files {
		files[i], err = os.Create(filepath.Join(root, fmt.Sprintf("copy%d.mkv", i)))
		must.NoErr(t, err)
		defer files[i].Close()
	}
	for range earlyEventCap {
		for _, file := range files {
			_, err = file.Write([]byte("x"))
			must.NoErr(t, err)
		}
	}
	for _, file := range files {
		err = file.Close()
		must.NoErr(t, err)
		lossy.pass(t, opCloseWrite)
	}
	lossy.losing.Store(false)
	release()
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("expected the catch-up")
	}
	// A second catch-up owed would run before this change.
	scannertest.WriteFile(t, filepath.Join(root, "after.mkv"), "after")
	got := fixture.scanner.next(t)
	if got.CatchUp || !slices.Equal(got.Paths, []string{"after.mkv"}) {
		t.Fatalf("after the catch-up: %+v", got)
	}
	if walks := rootWalks.Load(); walks != 1 {
		t.Fatalf("the library was walked %d times", walks)
	}
}

// newHookedLossyNotifier is a hooked notifier whose events pass through a
// lossy one, so a test can both hold a walk and inject an overflow.
func newHookedLossyNotifier(t *testing.T, hook func(path string)) (*lossyNotifier, func(*sync.WaitGroup) (notifier, error)) {
	t.Helper()
	lossy, openLossy := newLossyNotifier(t)
	hooked, _ := newHookedNotifier(hook)
	open := func(wait *sync.WaitGroup) (notifier, error) {
		inner, err := openLossy(wait)
		if err != nil {
			return nil, err
		}
		hooked.notifier = inner
		return &eventsOf{hookedNotifier: hooked, out: lossy.events()}, nil
	}
	return lossy, open
}

// eventsOf serves a hooked notifier's watches with another channel's events.
type eventsOf struct {
	*hookedNotifier
	out <-chan rawEvent
}

func (e *eventsOf) events() <-chan rawEvent { return e.out }

// A disk that mounts beneath an inotify library after it armed, as one that
// came up late after a power cut does, covers watched directories without an
// event; the layout check arms the library again, once, which watches and
// walks what the disk brings.
func TestWatcherArmsAgainWhenADiskMountsBeneathTheRoot(t *testing.T) {
	fixture := newWatcherFixture(t, nil)
	root := resolvedTempDir(t)
	fixture.watcher.deps.Libraries[0].Directory = func() sql.NullString { return sql.NullString{String: root, Valid: true} }
	var mu sync.Mutex
	points := []string{"/"}
	fixture.watcher.mountPoints = func() ([]string, error) {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(points), nil
	}
	fixture.watcher.Sync(true)
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("expected the first catch-up")
	}
	fixture.scanner.quiet(t, 300*time.Millisecond)

	mu.Lock()
	points = append(points, filepath.Join(root, "disk2"))
	mu.Unlock()
	if !fixture.scanner.next(t).CatchUp {
		t.Fatal("a disk mounted beneath the root must arm the library again")
	}
	fixture.scanner.quiet(t, 500*time.Millisecond)
}

// A symlinked file is as settled as its target, unless the share the target is
// on does not answer: then the link itself counts, so the session never waits
// for that share twice.
func TestSessionInspectsASymlinkedFile(t *testing.T) {
	root, elsewhere := t.TempDir(), t.TempDir()
	target := scannertest.WriteFile(t, filepath.Join(elsewhere, "film.mkv"), "film")
	link := filepath.Join(root, "linked.mkv")
	must.NoErr(t, os.Symlink(target, link))
	time.Sleep(20 * time.Millisecond)
	must.NoErr(t, os.WriteFile(target, []byte("still copying"), 0o600))
	changed := func(info os.FileInfo, err error) time.Time {
		t.Helper()
		must.NoErr(t, err)
		return scanner.FingerprintOf(info).ChangedAt()
	}
	s := &session{ctx: t.Context(), deps: Dependencies{Logger: &scannertest.Logger{}}, timing: sessionTestTiming}
	lib := &library{resolved: root, mode: modeInotify}
	inspect := s.inspector(lib)

	changedAt, exists := inspect("linked.mkv")
	if !exists || !changedAt.Equal(changed(os.Stat(target))) {
		t.Fatalf("the symlink reported exists=%t changed at %v, want its target's time", exists, changedAt)
	}

	// An earlier check of a target still hangs.
	lib.following.Store(true)
	changedAt, exists = inspect("linked.mkv")
	if !exists || !changedAt.Equal(changed(os.Lstat(link))) {
		t.Fatalf("the symlink reported exists=%t changed at %v, want the link's own time", exists, changedAt)
	}
	lib.following.Store(false)

	must.NoErr(t, os.Remove(target))
	_, exists = inspect("linked.mkv")
	must.Eq(t, "a link without a target exists", exists, false)
}

// Stopping ends a walk that is under way, on the session goroutine or off it,
// instead of letting it read the rest of a large library.
func TestWatcherStopsAWalkUnderWay(t *testing.T) {
	for _, walk := range []string{"setup", "poll", "directory moved in"} {
		t.Run(walk, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var holding atomic.Bool
			var visited atomic.Int32
			fixture := newWatcherFixture(t, func(lib *Library) {
				lib.AllowDirectory = func(string, string) bool {
					if !holding.Load() {
						return true
					}
					// The third is in the middle of the walk.
					if visited.Add(1) == 3 {
						close(entered)
						<-release
					}
					return true
				}
			})
			if walk == "poll" {
				fixture.watcher.open = func(*sync.WaitGroup) (notifier, error) { return nil, errNotifierUnsupported }
			}
			tree := fixture.root
			if walk == "directory moved in" {
				fixture.watcher.Sync(true)
				fixture.scanner.next(t)
				tree = filepath.Join(t.TempDir(), "moved")
			}
			// Nested, so that every directory visited is one more to read.
			must.NoErr(t, os.MkdirAll(filepath.Join(tree, strings.Repeat("sub/", 20)), 0o755))
			holding.Store(true)
			if walk == "directory moved in" {
				must.NoErr(t, os.Rename(tree, fixture.path("moved")))
			} else {
				fixture.watcher.Sync(true)
			}
			scannertest.WaitForSignal(t, entered, 5*time.Second, "the walk")

			ctx := fixture.watcher.session.ctx
			stopped := make(chan struct{})
			go func() {
				defer close(stopped)
				fixture.watcher.Sync(false)
			}()
			<-ctx.Done()
			time.Sleep(20 * time.Millisecond) // the poller's own context ends just after it
			close(release)
			scannertest.WaitForSignal(t, stopped, 5*time.Second, "the watcher to stop")
			scannertest.WaitForGroup(t, fixture.wait, 5*time.Second, "the watcher goroutines")
			time.Sleep(100 * time.Millisecond) // setups and pollers are not waited for
			if visited.Load() > 5 {
				t.Fatalf("the walk visited %d directories after the watcher stopped", visited.Load())
			}
			logs := fixture.watcher.deps.Logger.(*scannertest.Logger)
			must.Eq(t, "switches to polling", logs.WarnCount("library watcher switched the library to polling", ""), 0)
		})
	}
}

// Shutdown ends only the context the session derives its own from.
func TestWatcherSessionEndsWithTheScanContext(t *testing.T) {
	before := scannertest.InotifyInstances(t)
	fixture := newWatcherFixture(t, nil)
	fixture.watcher.Sync(true)
	fixture.scanner.next(t)
	fixture.cancel()
	scannertest.WaitForGroup(t, fixture.wait, 5*time.Second, "the watcher goroutines")
	must.Eq(t, "inotify instances", scannertest.InotifyInstances(t), before)
}
