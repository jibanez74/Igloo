package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/must"
)

func TestCleanupStaleHLSTempDirsUsesConfiguredTranscodeDir(t *testing.T) {
	transcodeDir := t.TempDir()
	staleDir, err := os.MkdirTemp(transcodeDir, "igloo-hls-*")
	must.NoErr(t, err, "create stale HLS dir")

	app := &Application{}
	setupTestLogger(t, app)

	cleanupStaleHLSTempDirs(app.Logger, transcodeDir)

	if _, err := os.Stat(staleDir); !os.IsNotExist(err) {
		t.Fatalf("expected stale HLS dir to be removed, stat err=%v", err)
	}
}

func TestCleanupStaleHLSTempDirsSkipsBlankDirectory(t *testing.T) {
	workingDir := t.TempDir()
	changeWorkingDirectory(t, workingDir)

	staleDir, err := os.MkdirTemp(workingDir, "igloo-hls-*")
	must.NoErr(t, err, "create stale HLS dir")

	app := &Application{}
	setupTestLogger(t, app)
	cleanupStaleHLSTempDirs(app.Logger, "")

	if _, err := os.Stat(staleDir); err != nil {
		t.Fatalf("expected directory in working directory to remain: %v", err)
	}
}

func makeHLSTestDir(t *testing.T, elem ...string) string {
	t.Helper()
	dir := filepath.Join(elem...)
	err := os.MkdirAll(dir, 0o755)
	must.NoErr(t, err, "create directory")
	return dir
}

func TestCleanupStaleHLSTempDirs_TakesThePathLiterally(t *testing.T) {
	for _, name := range []string{"tv [4k]", "open [bracket", "star*", "question?", `back\slash`, "with space"} {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			app := setupTestApp(t)
			root := filepath.Join(parent, name)
			stale := makeHLSTestDir(t, root, "igloo-hls-1234567890")
			neighbours := []string{
				makeHLSTestDir(t, parent, "starfish", "igloo-hls-1"),
				makeHLSTestDir(t, parent, "questions", "igloo-hls-2"),
				makeHLSTestDir(t, parent, "tv 4", "igloo-hls-3"),
			}

			cleanupStaleHLSTempDirs(app.Logger, root)

			requireNoFile(t, stale)
			for _, neighbour := range neighbours {
				_, err := os.Stat(neighbour)
				must.NoErr(t, err, "a neighbouring directory was removed")
			}
		})
	}
}

func TestCleanupStaleHLSTempDirs_RemovesOnlyWhatIglooMade(t *testing.T) {
	app := setupTestApp(t)
	root := t.TempDir()
	stale := makeHLSTestDir(t, root, "igloo-hls-4294967295")
	err := os.WriteFile(filepath.Join(stale, "segment_0.m4s"), []byte("segment"), 0o644)
	must.NoErr(t, err)
	target := makeHLSTestDir(t, t.TempDir(), "igloo-hls-5")
	link := filepath.Join(root, "igloo-hls-6")
	err = os.Symlink(target, link)
	must.NoErr(t, err)
	file := filepath.Join(root, "igloo-hls-7")
	err = os.WriteFile(file, nil, 0o644)
	must.NoErr(t, err)
	kept := []string{
		target, link, file,
		makeHLSTestDir(t, root, "igloo-hls-"),
		makeHLSTestDir(t, root, "igloo-hls-backup"),
		makeHLSTestDir(t, root, "igloo-hls-0001"),
		makeHLSTestDir(t, root, "igloo-hls-4294967296"),
		makeHLSTestDir(t, root, "igloo-hls-12-old"),
		makeHLSTestDir(t, root, "my-igloo-hls-8"),
		makeHLSTestDir(t, root, "9"),
		makeHLSTestDir(t, root, "nested", "igloo-hls-10"),
		makeHLSTestDir(t, root, subtitleTrackCacheDirName),
	}

	cleanupStaleHLSTempDirs(app.Logger, root)

	requireNoFile(t, stale)
	for _, path := range kept {
		_, err := os.Lstat(path)
		must.NoErr(t, err, "the cleanup removed what Igloo did not make")
	}
}

// os.ReadDir follows a link before "..", and what it lists there is what goes.
func TestCleanupStaleHLSTempDirs_RemovesFromTheDirectoryItListed(t *testing.T) {
	app := setupTestApp(t)
	parent := t.TempDir()
	current := makeHLSTestDir(t, parent, "pool", "current")
	stale := makeHLSTestDir(t, parent, "pool", "transcode", "igloo-hls-1")
	other := makeHLSTestDir(t, parent, "transcode", "igloo-hls-1")
	link := filepath.Join(parent, "current")
	err := os.Symlink(current, link)
	must.NoErr(t, err)

	cleanupStaleHLSTempDirs(app.Logger, link+"/../transcode")

	requireNoFile(t, stale)
	_, err = os.Stat(other)
	must.NoErr(t, err, "the cleanup removed from another directory")
}

func TestCleanupStaleHLSTempDirs_KeepsADirectoryItCannotLock(t *testing.T) {
	tests := []struct {
		name    string
		refusal error
		wantLog string
	}{
		{"held by a live server", syscall.EWOULDBLOCK, "level=INFO"},
		{"out of memory", syscall.ENOMEM, "level=WARN"},
		{"out of lock records", syscall.ENOLCK, "level=WARN"},
		{"interrupted", syscall.EINTR, "level=WARN"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			refuseHLSSessionDirLocks(t, tt.refusal)
			var logs bytes.Buffer
			root := t.TempDir()
			unknown := makeHLSTestDir(t, root, "igloo-hls-1")

			cleanupStaleHLSTempDirs(slog.New(slog.NewTextHandler(&logs, nil)), root)

			_, err := os.Stat(unknown)
			must.NoErr(t, err)
			logged := strings.Contains(logs.String(), tt.wantLog) && strings.Contains(logs.String(), root)
			if !logged {
				t.Fatalf("log = %q, want %s and the directory", logs.String(), tt.wantLog)
			}
		})
	}
}

// The 0700 directory of a server under another account, still empty while its
// stream waits for a transcode slot, could be removed though not opened.
func TestCleanupStaleHLSTempDirs_KeepsADirectoryItMayNotOpen(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may open every directory")
	}
	app := setupTestApp(t)
	root := t.TempDir()
	closed := makeHLSTestDir(t, root, "igloo-hls-1")
	err := os.Chmod(closed, 0)
	must.NoErr(t, err)

	cleanupStaleHLSTempDirs(app.Logger, root)

	_, err = os.Stat(closed)
	must.NoErr(t, err)
}

// The configured directory of a server that keeps its streams elsewhere often
// does not exist, and must not log a warning on every start.
func TestCleanupStaleHLSTempDirs_WarnsOnlyOfADirectoryItCannotList(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	missing := filepath.Join(t.TempDir(), "missing")

	cleanupStaleHLSTempDirs(logger, missing)
	must.Eq(t, "log for a missing directory", logs.String(), "")

	err := os.WriteFile(missing, nil, 0o644)
	must.NoErr(t, err)
	cleanupStaleHLSTempDirs(logger, missing)
	if !strings.Contains(logs.String(), "failed to list stale HLS temp dirs") {
		t.Fatalf("log for a file in the directory's place = %q, want a warning", logs.String())
	}
}

func TestCleanupHLSTempDirsAtStartup_CleansTheStoredAndTheConfiguredDirectory(t *testing.T) {
	app := setupTestApp(t)
	stored, configured, unrelated := t.TempDir(), t.TempDir(), t.TempDir()
	app.Config.TranscodeDir = configured
	app.SetSettings(&database.Setting{TranscodeDir: stored})
	inStored := makeHLSTestDir(t, stored, "igloo-hls-1")
	inConfigured := makeHLSTestDir(t, configured, "igloo-hls-2")
	inUnrelated := makeHLSTestDir(t, unrelated, "igloo-hls-3")

	app.cleanupHLSTempDirsAtStartup()

	requireNoFile(t, inStored)
	requireNoFile(t, inConfigured)
	_, err := os.Stat(inUnrelated)
	must.NoErr(t, err)
}

// Once Settings has moved away, another server may stream in the configured
// directory, and without working locks nothing tells its directories from
// leftovers.
func TestCleanupHLSTempDirsAtStartup_WithoutLocksLeavesTheConfiguredDirectoryAlone(t *testing.T) {
	answers := map[string]error{
		"no directory locks, as SMB on macOS":             syscall.EISDIR,
		"every lock granted to everyone, as NFS on macOS": nil,
	}
	for name, answer := range answers {
		t.Run(name, func(t *testing.T) {
			refuseHLSSessionDirLocks(t, answer)
			app := setupTestApp(t)
			stored, configured := t.TempDir(), t.TempDir()
			app.Config.TranscodeDir = configured
			app.SetSettings(&database.Setting{TranscodeDir: stored})
			inStored := makeHLSTestDir(t, stored, "igloo-hls-1")
			inConfigured := makeHLSTestDir(t, configured, "igloo-hls-2")

			app.cleanupHLSTempDirsAtStartup()

			requireNoFile(t, inStored)
			_, err := os.Stat(inConfigured)
			must.NoErr(t, err)
		})
	}
}

func TestInitLogger_CreatesRuntimeLogsDirWhenFileLogging(t *testing.T) {
	logsDir := filepath.Join(t.TempDir(), "logs")
	app := &Application{
		Config: RuntimeConfig{
			LogsDir:     logsDir,
			LogToStdout: false,
		},
	}

	err := app.InitLogger()
	must.NoErr(t, err, "InitLogger failed")
	if app.LoggerCloser != nil {
		defer app.LoggerCloser()
	}

	info, err := os.Stat(logsDir)
	must.NoErr(t, err, "expected logs directory to exist")
	if !info.IsDir() {
		t.Fatalf("expected %s to be a directory", logsDir)
	}
}

func TestInitDB(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")

	app := &Application{Config: RuntimeConfig{DBPath: dbPath}}
	setupTestLogger(t, app)

	err := app.InitDB()
	must.NoErr(t, err, "InitDB failed")
	defer app.DB.Close()

	err = app.DB.Ping()
	if err != nil {
		t.Errorf("Database ping failed: %v", err)
	}

	var journalMode string
	err = app.DB.QueryRow("PRAGMA journal_mode;").Scan(&journalMode)
	if err != nil {
		t.Errorf("Failed to query journal mode: %v", err)
	}

	if journalMode != "wal" {
		t.Errorf("Expected journal_mode 'wal', got '%s'", journalMode)
	}

	var foreignKeys int
	err = app.DB.QueryRow("PRAGMA foreign_keys;").Scan(&foreignKeys)
	if err != nil {
		t.Errorf("Failed to query foreign_keys: %v", err)
	}

	if foreignKeys != 1 {
		t.Errorf("Expected foreign_keys to be 1, got %d", foreignKeys)
	}

	var busyTimeout int
	err = app.DB.QueryRow("PRAGMA busy_timeout;").Scan(&busyTimeout)
	if err != nil {
		t.Errorf("Failed to query busy_timeout: %v", err)
	}

	if busyTimeout != 5000 {
		t.Errorf("Expected busy_timeout 5000, got %d", busyTimeout)
	}

	// 1 is NORMAL. Paired with WAL this drops the per-commit fsync, which the
	// scanners pay once per movie and per track.
	var synchronous int
	err = app.DB.QueryRow("PRAGMA synchronous;").Scan(&synchronous)
	if err != nil {
		t.Errorf("Failed to query synchronous: %v", err)
	}

	if synchronous != 1 {
		t.Errorf("Expected synchronous NORMAL (1), got %d", synchronous)
	}

	// 2 is MEMORY, which keeps the library listings' sorters off disk.
	var tempStore int
	err = app.DB.QueryRow("PRAGMA temp_store;").Scan(&tempStore)
	if err != nil {
		t.Errorf("Failed to query temp_store: %v", err)
	}

	if tempStore != 2 {
		t.Errorf("Expected temp_store MEMORY (2), got %d", tempStore)
	}

	stats := app.DB.Stats()
	if stats.MaxOpenConnections != 1 {
		t.Errorf("Expected max open connections 1, got %d", stats.MaxOpenConnections)
	}
}

// database/sql discards the pinned connection whenever a transaction's context
// is canceled, and the one it opens in its place must not run on SQLite's
// defaults. A second connection stands in for that replacement.
func TestInitDB_EveryConnectionGetsTheConnectionSettings(t *testing.T) {
	app := &Application{Config: RuntimeConfig{DBPath: filepath.Join(t.TempDir(), "test.db")}}
	setupTestLogger(t, app)

	err := app.InitDB()
	must.NoErr(t, err, "InitDB failed")
	defer app.DB.Close()

	app.DB.SetMaxOpenConns(2)
	ctx := context.Background()
	first, err := app.DB.Conn(ctx)
	must.NoErr(t, err, "reserve first connection")
	defer first.Close()
	second, err := app.DB.Conn(ctx)
	must.NoErr(t, err, "open second connection")
	defer second.Close()

	for _, setting := range []struct {
		pragma string
		want   int
	}{
		{"synchronous", 1},
		{"temp_store", 2},
		{"cache_size", -16000},
		{"journal_size_limit", 16 << 20},
		{"foreign_keys", 1},
		{"busy_timeout", 5000},
	} {
		var got int
		err = second.QueryRowContext(ctx, "PRAGMA "+setting.pragma).Scan(&got)
		if err != nil {
			t.Fatalf("read %s: %v", setting.pragma, err)
		}
		if got != setting.want {
			t.Errorf("new connection %s = %d, want %d", setting.pragma, got, setting.want)
		}
	}
}

// A temporary table lives and dies with its connection, so it tells whether
// the pool still holds the connection a transaction ran on.
func TestBeginReadTxKeepsTheConnectionWhenTheRequestIsCanceled(t *testing.T) {
	tests := []struct {
		name     string
		begin    func(app *Application, ctx context.Context) (*sql.Tx, error)
		wantKept bool
	}{
		{
			name: "transaction on the request context",
			begin: func(app *Application, ctx context.Context) (*sql.Tx, error) {
				return app.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			},
		},
		{
			name: "beginReadTx",
			begin: func(app *Application, ctx context.Context) (*sql.Tx, error) {
				return app.beginReadTx(ctx)
			},
			wantKept: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := &Application{Config: RuntimeConfig{DBPath: filepath.Join(t.TempDir(), "test.db")}}
			setupTestLogger(t, app)
			err := app.InitDB()
			must.NoErr(t, err, "InitDB failed")
			defer app.DB.Close()

			_, err = app.DB.Exec("CREATE TEMP TABLE connection_marker (id INTEGER)")
			must.NoErr(t, err, "mark the connection")

			ctx, cancel := context.WithCancel(context.Background())
			tx, err := tt.begin(app, ctx)
			must.NoErr(t, err, "begin")
			var one int
			err = tx.QueryRowContext(ctx, "SELECT 1").Scan(&one)
			must.NoErr(t, err, "query inside the transaction")

			cancel()
			// A handler is inside SQLite when an abort lands, which leaves
			// database/sql time to roll the transaction back itself. That
			// is the rollback that discards the connection.
			// database/sql does that on a goroutine of its own, so the case
			// that expects it waits as long as a loaded machine may need;
			// the loop ends as soon as it has happened.
			wait := 200 * time.Millisecond
			if !tt.wantKept {
				wait = 5 * time.Second
			}
			rolledBackByPool := false
			deadline := time.Now().Add(wait)
			for time.Now().Before(deadline) && !rolledBackByPool {
				err = tx.QueryRowContext(context.Background(), "SELECT 1").Scan(&one)
				rolledBackByPool = errors.Is(err, sql.ErrTxDone)
				time.Sleep(time.Millisecond)
			}
			if rolledBackByPool == tt.wantKept {
				t.Fatalf("rolled back by the pool = %t, want %t", rolledBackByPool, !tt.wantKept)
			}

			// The request's own queries stop with it either way.
			err = tx.QueryRowContext(ctx, "SELECT 1").Scan(&one)
			if err == nil {
				t.Error("a query on the canceled request context succeeded")
			}
			_ = tx.Rollback()

			var marker int
			err = app.DB.QueryRow("SELECT COUNT(*) FROM temp.connection_marker").Scan(&marker)
			kept := err == nil
			if kept != tt.wantKept {
				t.Errorf("connection kept = %t, want %t (last error: %v)", kept, tt.wantKept, err)
			}
		})
	}
}

// A request that waits for the only connection must stop waiting when its
// client goes away, as it did when the transaction took the request's context.
func TestBeginReadTxStopsWaitingForTheConnectionWhenTheRequestIsCanceled(t *testing.T) {
	app := &Application{Config: RuntimeConfig{DBPath: filepath.Join(t.TempDir(), "test.db")}}
	setupTestLogger(t, app)
	err := app.InitDB()
	must.NoErr(t, err, "InitDB failed")
	defer app.DB.Close()

	busy, err := app.DB.Conn(context.Background())
	must.NoErr(t, err, "take the only connection")
	defer busy.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	began := make(chan error, 1)
	go func() {
		tx, beginErr := app.beginReadTx(ctx)
		if beginErr == nil {
			_ = tx.Rollback()
		}
		began <- beginErr
	}()

	deadline := time.Now().Add(5 * time.Second)
	for app.DB.Stats().WaitCount == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if app.DB.Stats().WaitCount == 0 {
		t.Fatal("the transaction never waited for the connection")
	}

	cancel()
	select {
	case err = <-began:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("begin error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Error("the canceled request is still waiting for the connection")
		_ = busy.Close()
		err = <-began
		t.Logf("after the connection was released, begin returned: %v", err)
	}
}

func TestRefreshQueryPlannerStats(t *testing.T) {
	app := newTestDBApp(t)
	db := app.DB

	_, err := db.Exec(
		"INSERT INTO users (name, email, password) VALUES ('Stats', 'stats@example.com', 'hash')",
	)
	must.NoErr(t, err, "Failed to seed a user")

	err = app.RefreshQueryPlannerStats(t.Context())
	must.NoErr(t, err, "RefreshQueryPlannerStats failed")

	// PRAGMA optimize creates sqlite_stat1 the first time it decides a table is
	// worth analyzing. Without it the planner costs every query on built-in guesses.
	var statsTable string
	err = db.QueryRow(
		"SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'sqlite_stat1'",
	).Scan(&statsTable)
	must.NoErr(t, err, "Expected sqlite_stat1 to exist after refreshing statistics")
}

func TestInitDB_DefaultPath(t *testing.T) {
	tmpDir := t.TempDir()
	changeWorkingDirectory(t, tmpDir)
	t.Setenv("DB_PATH", "")

	dbFile := filepath.Join(tmpDir, defaultDBPath)

	config, err := NewRuntimeConfig()
	must.NoErr(t, err, "NewRuntimeConfig failed")
	app := &Application{Config: config}
	setupTestLogger(t, app)

	err = app.InitDB()
	must.NoErr(t, err, "InitDB failed")
	defer app.DB.Close()

	if _, statErr := os.Stat(dbFile); os.IsNotExist(statErr) {
		t.Errorf("Database file was not created at %s", dbFile)
	}
}

func TestInitDB_ReturnsPathForUnwritableDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write to directories without user write permissions")
	}

	tmpDir := t.TempDir()
	dbDir := filepath.Join(tmpDir, "db")
	if err := os.Mkdir(dbDir, 0o500); err != nil {
		t.Fatalf("failed to create database directory: %v", err)
	}
	defer os.Chmod(dbDir, 0o700)

	dbFile := filepath.Join(dbDir, "igloo.db")
	app := &Application{Config: RuntimeConfig{DBPath: dbFile}}
	setupTestLogger(t, app)

	err := app.InitDB()
	if err == nil {
		app.DB.Close()
		t.Fatal("expected InitDB to fail for an unwritable database directory")
	}

	msg := err.Error()
	for _, want := range []string{"database directory is not writable", dbDir, dbFile} {
		if !strings.Contains(msg, want) {
			t.Fatalf("expected error %q to contain %q", msg, want)
		}
	}
}

func TestInitSettings_CreatesDefaultSettings(t *testing.T) {
	app := setupTestApp(t)

	clearSettingsRow(t, app)
	clearRuntimeConfigEnv(t)
	config, err := NewRuntimeConfig()
	must.NoErr(t, err, "NewRuntimeConfig failed")
	app.Config = config
	ctx := context.Background()

	err = app.InitSettings(ctx)
	must.NoErr(t, err, "InitSettings failed")

	if app.settings == nil {
		t.Fatal("Settings should not be nil after InitSettings")
	}

	if app.settings.StaticDir != defaultStaticDir {
		t.Errorf("Expected StaticDir %q, got %q", defaultStaticDir, app.settings.StaticDir)
	}
	if app.settings.TranscodeDir != defaultTranscodeDir {
		t.Errorf("Expected TranscodeDir %q, got %q", defaultTranscodeDir, app.settings.TranscodeDir)
	}

	if app.settings.HardwareAccelerationDevice.String != "cpu" {
		t.Errorf("Expected HardwareAccelerationDevice 'cpu', got '%s'", app.settings.HardwareAccelerationDevice.String)
	}
	if !app.settings.HardwareAccelerationDevice.Valid {
		t.Error("Expected HardwareAccelerationDevice to be valid")
	}

	if app.settings.EnableWatcher != false {
		t.Error("Expected EnableWatcher to be false by default")
	}
	if !app.settings.EnableAppleLookups {
		t.Error("Expected EnableAppleLookups to be true by default")
	}
	if !app.settings.EnableMusicbrainz || app.settings.MusicbrainzUrl != "https://musicbrainz.org" {
		t.Errorf("Expected MusicBrainz on the official service by default, got %v %q", app.settings.EnableMusicbrainz, app.settings.MusicbrainzUrl)
	}
	if app.settings.DownloadImages != false {
		t.Error("Expected DownloadImages to be false by default")
	}

	if app.settings.TmdbKey.Valid {
		t.Error("Expected TmdbKey to be invalid when not set")
	}
	if app.settings.MoviesDir.Valid {
		t.Errorf("Expected MoviesDir to be disabled by default, got %q", app.settings.MoviesDir.String)
	}
	if app.settings.ShowsDir.Valid {
		t.Errorf("Expected ShowsDir to be disabled by default, got %q", app.settings.ShowsDir.String)
	}
	if app.settings.MusicDir.Valid {
		t.Errorf("Expected MusicDir to be disabled by default, got %q", app.settings.MusicDir.String)
	}

	var settingsCount int
	err = app.DB.QueryRow(`SELECT COUNT(*) FROM settings`).Scan(&settingsCount)
	must.NoErr(t, err, "Failed to count settings rows")
	if settingsCount != 1 {
		t.Fatalf("Expected exactly one settings row, got %d", settingsCount)
	}
}

func TestInitSettings_UsesEnvVars(t *testing.T) {
	app := setupTestApp(t)

	clearSettingsRow(t, app)
	clearRuntimeConfigEnv(t)

	t.Setenv("TMDB_API_KEY", "test-tmdb-key")
	t.Setenv("HARDWARE_ACCELERATION_DEVICE", "nvidia")
	t.Setenv("ENABLE_WATCHER", "true")
	t.Setenv("DOWNLOAD_IMAGES", "true")
	t.Setenv("ENABLE_APPLE_LOOKUPS", "false")
	t.Setenv("ENABLE_MUSICBRAINZ", "false")
	t.Setenv("MUSICBRAINZ_URL", "http://mirror.lan:5000/")
	t.Setenv("THEAUDIODB_API_KEY", " audiodb-key ")
	t.Setenv("FANARTTV_API_KEY", "fanart-key")
	t.Setenv("MOVIES_DIR", "/host/movies")
	t.Setenv("SHOWS_DIR", "/host/shows")
	t.Setenv("MUSIC_DIR", "/host/music")
	t.Setenv("STATIC_DIR", "/host/static")
	t.Setenv("TRANSCODE_DIR", "/host/transcode")
	config, err := NewRuntimeConfig()
	must.NoErr(t, err, "NewRuntimeConfig failed")
	app.Config = config

	ctx := context.Background()
	err = app.InitSettings(ctx)
	must.NoErr(t, err, "InitSettings failed")

	if app.settings.TmdbKey.String != "test-tmdb-key" || !app.settings.TmdbKey.Valid {
		t.Errorf("Expected TmdbKey 'test-tmdb-key' (valid), got '%s' (valid=%v)", app.settings.TmdbKey.String, app.settings.TmdbKey.Valid)
	}
	if app.settings.HardwareAccelerationDevice.String != "nvidia" || !app.settings.HardwareAccelerationDevice.Valid {
		t.Errorf("Expected HardwareAccelerationDevice 'nvidia' (valid), got '%s' (valid=%v)", app.settings.HardwareAccelerationDevice.String, app.settings.HardwareAccelerationDevice.Valid)
	}
	if app.settings.MoviesDir.String != "/host/movies" || !app.settings.MoviesDir.Valid {
		t.Errorf("Expected MoviesDir %q (valid), got %q (valid=%v)", "/host/movies", app.settings.MoviesDir.String, app.settings.MoviesDir.Valid)
	}
	if app.settings.ShowsDir.String != "/host/shows" || !app.settings.ShowsDir.Valid {
		t.Errorf("Expected ShowsDir %q (valid), got %q (valid=%v)", "/host/shows", app.settings.ShowsDir.String, app.settings.ShowsDir.Valid)
	}
	if app.settings.MusicDir.String != "/host/music" || !app.settings.MusicDir.Valid {
		t.Errorf("Expected MusicDir %q (valid), got %q (valid=%v)", "/host/music", app.settings.MusicDir.String, app.settings.MusicDir.Valid)
	}

	if app.settings.StaticDir != "/host/static" {
		t.Errorf("Expected StaticDir %q, got %q", "/host/static", app.settings.StaticDir)
	}
	if app.settings.TranscodeDir != "/host/transcode" {
		t.Errorf("Expected TranscodeDir %q, got %q", "/host/transcode", app.settings.TranscodeDir)
	}

	if app.settings.EnableWatcher != true {
		t.Error("Expected EnableWatcher to be true")
	}
	if app.settings.DownloadImages != true {
		t.Error("Expected DownloadImages to be true")
	}
	if app.settings.EnableAppleLookups {
		t.Error("Expected EnableAppleLookups to be false")
	}
	if app.settings.EnableMusicbrainz || app.settings.MusicbrainzUrl != "http://mirror.lan:5000" {
		t.Errorf("Expected MusicBrainz off on the mirror, got %v %q", app.settings.EnableMusicbrainz, app.settings.MusicbrainzUrl)
	}
	if app.settings.TheaudiodbKey.String != "audiodb-key" || app.settings.FanarttvKey.String != "fanart-key" {
		t.Errorf("Expected the TheAudioDB and fanart.tv keys seeded, got %q %q", app.settings.TheaudiodbKey.String, app.settings.FanarttvKey.String)
	}
}

// The MusicBrainz URL seed never passes the Settings validation, so one that
// is no http or https address, or carries credentials, seeds the official
// service. The warning leaves the value out: it may hold a secret.
func TestInitSettings_SeedsTheOfficialMusicBrainzForABadURL(t *testing.T) {
	for _, raw := range []string{"musicbrainz.org", "https://user:secret@mirror.lan", "https://mirror.lan/?token=secret"} {
		t.Run(raw, func(t *testing.T) {
			app := setupTestApp(t)
			clearSettingsRow(t, app)
			clearRuntimeConfigEnv(t)
			t.Setenv("MUSICBRAINZ_URL", raw)
			config, err := NewRuntimeConfig()
			must.NoErr(t, err)
			app.Config = config
			var logs bytes.Buffer
			app.Logger = slog.New(slog.NewTextHandler(&logs, nil))

			err = app.InitSettings(context.Background())
			must.NoErr(t, err)
			if app.settings.MusicbrainzUrl != "https://musicbrainz.org" {
				t.Fatalf("seeded %q, want the official service", app.settings.MusicbrainzUrl)
			}
			if !strings.Contains(logs.String(), "MUSICBRAINZ_URL") || strings.Contains(logs.String(), "secret") || strings.Contains(logs.String(), "musicbrainz.org") {
				t.Fatalf("logs = %s", logs.String())
			}
		})
	}
}

// The playback settings answer the stored device inside a fixed enum, so a
// first-run seed outside it is stored as cpu rather than echoed back.
func TestInitSettings_SeedsCPUForAnUnknownDevice(t *testing.T) {
	for _, tt := range []struct {
		env  string
		want string
	}{
		{env: "vaapi", want: "cpu"},
		{env: "NVIDIA", want: "nvidia"},
	} {
		t.Run(tt.env, func(t *testing.T) {
			app := setupTestApp(t)
			clearSettingsRow(t, app)
			clearRuntimeConfigEnv(t)
			t.Setenv("HARDWARE_ACCELERATION_DEVICE", tt.env)
			config, err := NewRuntimeConfig()
			must.NoErr(t, err, "NewRuntimeConfig failed")
			app.Config = config

			err = app.InitSettings(context.Background())
			must.NoErr(t, err, "InitSettings failed")
			if got := app.settings.HardwareAccelerationDevice; got.String != tt.want || !got.Valid {
				t.Fatalf("stored device = %q (valid=%v), want %q", got.String, got.Valid, tt.want)
			}
		})
	}
}

func TestInitSettings_ExistingSettingsIgnoreConfigSeeds(t *testing.T) {
	app := setupTestApp(t)

	clearSettingsRow(t, app)

	const (
		existingMoviesDir = "/media/movies"
		existingShowsDir  = "/media/shows"
		existingMusicDir  = "/media/music"
	)

	params := database.CreateSettingsParams{
		TmdbKey:                    sql.NullString{String: "existing-key", Valid: true},
		SpotifyClientID:            sql.NullString{String: "existing-spotify-id", Valid: true},
		SpotifyClientSecret:        sql.NullString{String: "existing-spotify-secret", Valid: true},
		HardwareAccelerationDevice: sql.NullString{String: "cpu", Valid: true},
		EnableAppleLookups:         false,
		EnableWatcher:              false,
		DownloadImages:             false,
		MoviesDir:                  sql.NullString{String: existingMoviesDir, Valid: true},
		ShowsDir:                   sql.NullString{String: existingShowsDir, Valid: true},
		MusicDir:                   sql.NullString{String: existingMusicDir, Valid: true},
		StaticDir:                  defaultStaticDir,
		TranscodeDir:               defaultTranscodeDir,
	}
	_, err := app.Queries.CreateSettings(context.Background(), params)
	must.NoErr(t, err, "Failed to create test settings")

	// Config carries the first-run seeds; with a row already present none of
	// them may reach the loaded settings.
	app.Config.TmdbAPIKey = "override-key"
	app.Config.SpotifyClientID = "override-spotify-id"
	app.Config.SpotifyClientSecret = "override-spotify-secret"
	app.Config.HardwareAccelerationDevice = "nvidia"
	app.Config.EnableAppleLookups = true
	app.Config.EnableWatcher = true
	app.Config.DownloadImages = true
	app.Config.MoviesDir = "/override/movies"
	app.Config.ShowsDir = "/override/shows"
	app.Config.MusicDir = "/override/music"
	app.Config.StaticDir = "/override/static"
	app.Config.TranscodeDir = "/override/transcode"

	err = app.InitSettings(context.Background())
	must.NoErr(t, err, "InitSettings failed")

	if app.settings.TmdbKey.String != "existing-key" {
		t.Errorf("Expected existing tmdb key, got %q", app.settings.TmdbKey.String)
	}
	if app.settings.SpotifyClientID.String != "existing-spotify-id" {
		t.Errorf("Expected existing spotify client id, got %q", app.settings.SpotifyClientID.String)
	}
	if app.settings.SpotifyClientSecret.String != "existing-spotify-secret" {
		t.Errorf("Expected existing spotify client secret, got %q", app.settings.SpotifyClientSecret.String)
	}
	if app.settings.HardwareAccelerationDevice.String != "cpu" {
		t.Errorf("Expected existing hardware mode, got %q", app.settings.HardwareAccelerationDevice.String)
	}
	if app.settings.EnableWatcher {
		t.Error("Expected existing EnableWatcher to remain false")
	}
	if app.settings.DownloadImages {
		t.Error("Expected existing DownloadImages to remain false")
	}
	if app.settings.EnableAppleLookups {
		t.Error("Expected existing EnableAppleLookups to remain false")
	}
	if app.settings.MoviesDir.String != existingMoviesDir {
		t.Errorf("Expected MoviesDir to remain fixed at %q, got %q", existingMoviesDir, app.settings.MoviesDir.String)
	}
	if !app.settings.MoviesDir.Valid {
		t.Error("Expected MoviesDir.Valid to remain true")
	}
	if app.settings.ShowsDir.String != existingShowsDir {
		t.Errorf("Expected ShowsDir to remain fixed at %q, got %q", existingShowsDir, app.settings.ShowsDir.String)
	}
	if !app.settings.ShowsDir.Valid {
		t.Error("Expected ShowsDir.Valid to remain true")
	}
	if app.settings.MusicDir.String != existingMusicDir {
		t.Errorf("Expected MusicDir to remain fixed at %q, got %q", existingMusicDir, app.settings.MusicDir.String)
	}
	if !app.settings.MusicDir.Valid {
		t.Error("Expected MusicDir.Valid to remain true")
	}
	if app.settings.StaticDir != defaultStaticDir {
		t.Errorf("Expected StaticDir to remain fixed at %q, got %q", defaultStaticDir, app.settings.StaticDir)
	}
	if app.settings.TranscodeDir != defaultTranscodeDir {
		t.Errorf("Expected TranscodeDir to remain fixed at %q, got %q", defaultTranscodeDir, app.settings.TranscodeDir)
	}
}

// The stored device only outlives the env seed silently when they differ; the
// schema stores device names in lower case, so the env value's case is not a
// difference.
func TestInitSettings_WarnsWhenStoredDeviceDiffersFromEnv(t *testing.T) {
	tests := []struct {
		name     string
		stored   string
		env      string
		wantWarn bool
	}{
		{name: "env unset", stored: "nvidia", env: "", wantWarn: false},
		{name: "same device in another case", stored: "nvidia", env: " NVIDIA ", wantWarn: false},
		{name: "different device", stored: "cpu", env: "nvidia", wantWarn: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			app := setupTestApp(t)
			seedServerPlaybackSettings(t, app, tc.stored, 0)
			t.Setenv("HARDWARE_ACCELERATION_DEVICE", tc.env)

			var buf bytes.Buffer
			app.Logger = slog.New(slog.NewTextHandler(&buf, nil))

			err := app.InitSettings(context.Background())
			must.NoErr(t, err, "InitSettings failed")

			warned := strings.Contains(buf.String(), "stored hardware acceleration device differs")
			if warned != tc.wantWarn {
				t.Fatalf("warned = %v, want %v; log:\n%s", warned, tc.wantWarn, buf.String())
			}
		})
	}
}

func TestInitSettings_Idempotent(t *testing.T) {
	app := setupTestApp(t)

	ctx := context.Background()

	err := app.InitSettings(ctx)
	must.NoErr(t, err, "First InitSettings call failed")

	firstSettingsID := app.settings.ID

	err = app.InitSettings(ctx)
	must.NoErr(t, err, "Second InitSettings call failed")

	if app.settings.ID != firstSettingsID {
		t.Errorf("Expected same settings ID %d, got %d", firstSettingsID, app.settings.ID)
	}

	var settingsCount int
	err = app.DB.QueryRow(`SELECT COUNT(*) FROM settings`).Scan(&settingsCount)
	must.NoErr(t, err, "Failed to count settings rows")
	if settingsCount != 1 {
		t.Fatalf("Expected exactly one settings row after repeated InitSettings calls, got %d", settingsCount)
	}
}

func TestInitSession_CookieSecureFollowsConfig(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(fmt.Sprintf("secure=%t", secure), func(t *testing.T) {
			app := setupTestApp(t)
			app.Config.SessionCookieSecure = secure
			app.InitSession()

			must.Eq(t, "cookie secure", app.SessionManager.Cookie.Secure, secure)
		})
	}
}

func TestInitDefaultUser_RequiresConfiguredPassword(t *testing.T) {
	app := setupTestApp(t)

	err := app.InitDefaultUser(context.Background())
	if err == nil {
		t.Fatal("expected missing bootstrap password to fail")
	}
	if !strings.Contains(err.Error(), "DEFAULT_ADMIN_PASSWORD") {
		t.Fatalf("expected error to mention DEFAULT_ADMIN_PASSWORD, got %v", err)
	}
}

func TestInitDefaultUser_UsesConfiguredCredentials(t *testing.T) {
	app := setupTestApp(t)
	app.Config.DefaultAdminName = "First Admin"
	app.Config.DefaultAdminEmail = "first-admin@example.com"
	app.Config.DefaultAdminPassword = "long-unique-bootstrap-password"

	err := app.InitDefaultUser(context.Background())
	must.NoErr(t, err, "InitDefaultUser failed")

	adminID, err := app.Queries.GetAdminUser(context.Background())
	must.NoErr(t, err, "GetAdminUser failed")
	admin, err := app.Queries.GetUser(context.Background(), adminID)
	must.NoErr(t, err)
	if admin.Name != app.Config.DefaultAdminName || admin.Email != app.Config.DefaultAdminEmail {
		t.Fatalf("admin credentials = (%q, %q), want (%q, %q)", admin.Name, admin.Email, app.Config.DefaultAdminName, app.Config.DefaultAdminEmail)
	}
}

func TestInitDirs(t *testing.T) {
	tmpDir := t.TempDir()
	app := setupTestApp(t)

	moviesDir := filepath.Join(tmpDir, "movies")
	if err := os.Mkdir(moviesDir, 0o755); err != nil {
		t.Fatalf("failed to create movies directory: %v", err)
	}

	missingShowsDir := filepath.Join(tmpDir, "shows")
	musicFile := filepath.Join(tmpDir, "music-file")
	if err := os.WriteFile(musicFile, []byte("not a directory"), 0o644); err != nil {
		t.Fatalf("failed to create music file: %v", err)
	}

	app.SetSettings(&database.Setting{
		StaticDir:    filepath.Join(tmpDir, "static"),
		TranscodeDir: filepath.Join(tmpDir, "transcode"),
		MoviesDir: sql.NullString{
			String: moviesDir,
			Valid:  true,
		},
		ShowsDir: sql.NullString{
			String: missingShowsDir,
			Valid:  true,
		},
		MusicDir: sql.NullString{
			String: musicFile,
			Valid:  true,
		},
	})

	err := app.InitDirs()
	must.NoErr(t, err, "InitDirs failed")

	for _, dir := range []string{
		app.settings.StaticDir,
		app.settings.TranscodeDir,
	} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Errorf("expected directory %s to exist: %v", dir, err)
			continue
		}
		if !info.IsDir() {
			t.Errorf("expected %s to be a directory", dir)
		}
	}

	if !app.settings.MoviesDir.Valid || app.settings.MoviesDir.String != moviesDir {
		t.Errorf("expected existing movies directory to remain configured, got %q (valid=%v)", app.settings.MoviesDir.String, app.settings.MoviesDir.Valid)
	}
	if app.settings.ShowsDir.Valid {
		t.Errorf("expected missing shows directory to be disabled, got %q", app.settings.ShowsDir.String)
	}
	if app.settings.MusicDir.Valid {
		t.Errorf("expected non-directory music path to be disabled, got %q", app.settings.MusicDir.String)
	}
	if _, err := os.Stat(missingShowsDir); !os.IsNotExist(err) {
		t.Errorf("expected missing shows directory not to be created, stat err=%v", err)
	}
}

// A library analyzed while it held one album grew to forty before the server
// stopped without refreshing its statistics. The next start has queried
// nothing yet, so a plain PRAGMA optimize would skip the table and keep
// planning for one album: a full scan of albums for every match.
func TestRefreshQueryPlannerStatsReanalyzesTablesThatGrew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "igloo.db")
	ctx := context.Background()

	seed := openSearchStatsTestApp(t, path)
	err := seed.InitTables()
	must.NoErr(t, err, "InitTables failed")
	_, err = seed.DB.ExecContext(ctx, `
INSERT INTO albums (title, sort_title) VALUES ('First', 'first');
ANALYZE;
WITH RECURSIVE n(i) AS (SELECT 2 UNION ALL SELECT i + 1 FROM n WHERE i < 40)
INSERT INTO albums (title, sort_title) SELECT 'Album ' || i, 'album ' || i FROM n;`)
	must.NoErr(t, err, "seed albums")
	err = seed.DB.Close()
	must.NoErr(t, err, "close database")

	app := openSearchStatsTestApp(t, path)
	err = app.RefreshQueryPlannerStats(t.Context())
	must.NoErr(t, err, "RefreshQueryPlannerStats failed")

	var stat string
	err = app.DB.QueryRowContext(ctx, "SELECT stat FROM sqlite_stat1 WHERE tbl = 'albums' AND idx = 'sqlite_autoindex_albums_1'").Scan(&stat)
	must.NoErr(t, err, "read albums statistics")
	isFresh := strings.HasPrefix(stat, "40 ")
	if !isFresh {
		t.Errorf("albums statistics = %q, want them taken over 40 rows", stat)
	}
}
