package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	applogger "igloo/cmd/internal/logger"
	"igloo/cmd/internal/musicbrainz"
	"igloo/sqlc"

	"github.com/alexedwards/scs/sqlite3store"
	"github.com/alexedwards/scs/v2"
	sqlite3 "github.com/mattn/go-sqlite3"
)

func (app *Application) InitDB() error {
	dbPath := app.Config.DBPath

	dir := filepath.Dir(dbPath)
	_, err := helpers.GetOrCreateDir(dir)
	if err != nil {
		return fmt.Errorf("failed to create database directory %s for %s: %w", dir, dbPath, err)
	}

	_, err = os.Stat(dbPath)
	if err == nil {
		app.Logger.Info("opening existing database", "path", dbPath)
	} else if os.IsNotExist(err) {
		app.Logger.Info("creating new database", "path", dbPath)
	} else {
		return fmt.Errorf("failed to stat database path %s: %w", dbPath, err)
	}

	err = ensureDatabasePathWritable(dbPath, err == nil)
	if err != nil {
		return err
	}

	db, err := sql.Open(sqliteDriverName, "file:"+dbPath+"?_foreign_keys=on&_busy_timeout=5000")
	if err != nil {
		return fmt.Errorf("failed to open database %s: %w", dbPath, err)
	}

	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	err = db.Ping()
	if err != nil {
		db.Close()
		return fmt.Errorf("failed to connect to database %s: %w", dbPath, err)
	}

	_, err = db.Exec("PRAGMA journal_mode=WAL;")
	if err != nil {
		db.Close()
		return fmt.Errorf("failed to enable WAL journal mode for database %s: %w", dbPath, err)
	}

	app.DB = db
	return nil
}

// database/sql discards the single connection whenever a transaction's context is
// canceled (client hang-up), and its replacement would run on SQLite defaults.
const sqliteDriverName = "sqlite3_igloo"

// synchronous=NORMAL pairs with WAL so commits skip the fsync. The WAL is never
// shrunk, so journal_size_limit (4x what checkpoints leave) bounds it.
const sqliteConnectionPragmas = "PRAGMA synchronous=NORMAL; PRAGMA temp_store=MEMORY; PRAGMA cache_size=-16000; PRAGMA journal_size_limit=16777216;"

func init() {
	sql.Register(sqliteDriverName, &sqlite3.SQLiteDriver{
		ConnectHook: func(conn *sqlite3.SQLiteConn) error {
			_, err := conn.Exec(sqliteConnectionPragmas, nil)
			if err != nil {
				return fmt.Errorf("apply connection pragmas: %w", err)
			}
			return nil
		},
	})
}

// database/sql discards the connection of a transaction whose context is
// canceled, and the web client aborts requests constantly; each discard costs a
// reconnect, a cold page cache and re-prepared statements. Queries still take
// the request's context. The transaction holds the only connection, so callers
// must defer tx.Rollback right away, and roll back before writing a success
// response so a slow client never holds it. Cancellation reaches the wait for
// the connection but is detached once the transaction begins.
func (app *Application) beginReadTx(ctx context.Context) (*sql.Tx, error) {
	txCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	detach := context.AfterFunc(ctx, cancel)

	tx, err := app.DB.BeginTx(txCtx, &sql.TxOptions{ReadOnly: true})
	detached := detach()
	if err != nil {
		cancel()
		return nil, err
	}
	if !detached {
		_ = tx.Rollback()
		return nil, ctx.Err()
	}
	return tx, nil
}

func ensureDatabasePathWritable(dbPath string, databaseExists bool) error {
	dir := filepath.Dir(dbPath)

	probe, err := os.CreateTemp(dir, ".igloo-db-write-test-*")
	if err != nil {
		return fmt.Errorf("database directory is not writable for %s (%s): %w", dbPath, dir, err)
	}

	probePath := probe.Name()

	err = probe.Close()
	if err != nil {
		os.Remove(probePath)
		return fmt.Errorf("failed to close database directory write check for %s (%s): %w", dbPath, dir, err)
	}

	err = os.Remove(probePath)
	if err != nil {
		return fmt.Errorf("failed to remove database directory write check file for %s (%s): %w", dbPath, dir, err)
	}

	if !databaseExists {
		return nil
	}

	f, err := os.OpenFile(dbPath, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("database file is not writable at %s: %w", dbPath, err)
	}

	closeErr := f.Close()
	if closeErr != nil {
		return fmt.Errorf("failed to close database write check for %s: %w", dbPath, closeErr)
	}
	return nil
}

func (app *Application) InitTables() error {
	_, err := app.DB.Exec(sqlc.Schema)
	if err != nil {
		return err
	}

	app.Logger.Info("database tables initialized successfully")
	return nil
}

// Keeps sqlite_stat1 current so the planner uses real selectivity. Mask 0x10002
// also checks tables this connection has not queried yet: a plain optimize
// skips them, and a library analyzed with one album planned every search for one
// album.
func (app *Application) RefreshQueryPlannerStats(ctx context.Context) error {
	// Returned unwrapped: callers already name the operation.
	_, err := app.DB.ExecContext(ctx, "PRAGMA analysis_limit=400; PRAGMA optimize=0x10002;")
	return err
}

func (app *Application) InitSettings(ctx context.Context) error {
	settings, err := app.Queries.GetSettings(ctx)
	if err == nil {
		app.Logger.Info("loaded existing settings from database")
		app.SetSettings(&settings)

		// The env value only seeds a fresh database, so a CPU device left in Settings
		// looks like a broken pipeline; say so at startup.
		storedDevice := hardwareAccelerationDeviceOrDefault(settings)
		envDevice := strings.ToLower(strings.TrimSpace(os.Getenv(envHardwareAccelerationDevice)))
		if envDevice != "" && envDevice != storedDevice {
			app.Logger.Warn("stored hardware acceleration device differs from HARDWARE_ACCELERATION_DEVICE; the stored setting is what transcodes use",
				"stored", storedDevice,
				"env", envDevice,
			)
		}
		return nil
	}

	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	app.Logger.Info("no settings found, creating default settings...")

	// The seed never passes Settings validation.
	device := strings.ToLower(app.Config.HardwareAccelerationDevice)
	if !validateHardwareAccelerationDevice(device) {
		app.Logger.Warn("HARDWARE_ACCELERATION_DEVICE is not cpu, apple, nvidia, or intel; seeding cpu",
			"value", app.Config.HardwareAccelerationDevice,
		)
		device = helpers.HARDWARE_ACCELERATION_DEVICE_CPU
	}

	musicBrainzURL, err := musicbrainz.NormalizeBaseURL(app.Config.MusicBrainzURL)
	if strings.TrimSpace(app.Config.MusicBrainzURL) == "" {
		musicBrainzURL = musicbrainz.DefaultURL
	} else if err != nil {
		// No value: a refused URL's credentials or query would be logged.
		app.Logger.Warn("MUSICBRAINZ_URL is not an http or https address without credentials, query or fragment; seeding the official service")
		musicBrainzURL = musicbrainz.DefaultURL
	}

	params := database.CreateSettingsParams{
		TmdbKey:                    helpers.NullString(app.Config.TmdbAPIKey),
		SpotifyClientID:            helpers.NullString(app.Config.SpotifyClientID),
		SpotifyClientSecret:        helpers.NullString(app.Config.SpotifyClientSecret),
		EnableAppleLookups:         app.Config.EnableAppleLookups,
		EnableMusicbrainz:          app.Config.EnableMusicBrainz,
		MusicbrainzUrl:             musicBrainzURL,
		TheaudiodbKey:              helpers.NullString(app.Config.TheAudioDBKey),
		FanarttvKey:                helpers.NullString(app.Config.FanartTVKey),
		HardwareAccelerationDevice: helpers.NullString(device),
		EnableWatcher:              app.Config.EnableWatcher,
		DownloadImages:             app.Config.DownloadImages,
		MoviesDir:                  helpers.NullString(app.Config.MoviesDir),
		ShowsDir:                   helpers.NullString(app.Config.ShowsDir),
		MusicDir:                   helpers.NullString(app.Config.MusicDir),
		StaticDir:                  app.Config.StaticDir,
		TranscodeDir:               app.Config.TranscodeDir,
	}

	settings, err = app.Queries.CreateSettings(ctx, params)
	if err != nil {
		return err
	}

	app.Logger.Info("default settings created successfully")

	app.SetSettings(&settings)
	return nil
}

func (app *Application) InitDirs() error {
	settings := app.CurrentSettings()

	created, err := helpers.GetOrCreateDir(settings.StaticDir)
	if err != nil {
		return fmt.Errorf("failed to initialize static directory: %w", err)
	}

	if created {
		app.Logger.Info("created static directory", "path", settings.StaticDir)
	}

	transcodeDir := settings.TranscodeDir
	if transcodeDir != "" {
		created, err = helpers.GetOrCreateDir(transcodeDir)
		if err != nil {
			return fmt.Errorf("failed to initialize transcode directory: %w", err)
		}

		if created {
			app.Logger.Info("created transcode directory", "path", transcodeDir)
		}
	}

	app.validateMediaDir("movies", &settings.MoviesDir)
	app.validateMediaDir("shows", &settings.ShowsDir)
	app.validateMediaDir("music", &settings.MusicDir)

	app.Logger.Info("directories initialized successfully")
	return nil
}

func (app *Application) validateMediaDir(mediaType string, dir *sql.NullString) {
	if !dir.Valid || strings.TrimSpace(dir.String) == "" {
		*dir = sql.NullString{}
		return
	}

	dir.String = strings.TrimSpace(dir.String)
	validationErr := helpers.ValidateDir(dir.String)
	if validationErr != nil {
		app.Logger.Warn("disabling inaccessible media directory", "type", mediaType, "path", dir.String, "error", validationErr)
		*dir = sql.NullString{}
	}
}

func (app *Application) InitLogger() error {
	logToStdout := app.Config.LogToStdout
	logsDir := app.Config.LogsDir
	if !logToStdout {
		_, err := helpers.GetOrCreateDir(logsDir)
		if err != nil {
			return fmt.Errorf("failed to create logs directory: %w", err)
		}
	}

	logger, closer, err := applogger.New(&applogger.LoggerConfig{
		Debug:   app.Config.Debug,
		Stdout:  logToStdout,
		LogDir:  logsDir,
		LogFile: "igloo.log",
	})

	if err != nil {
		return err
	}

	app.Logger = logger
	app.LoggerCloser = closer

	app.Logger.Info("logger initialized successfully")
	return nil
}

func (app *Application) InitDefaultUser(ctx context.Context) error {
	_, err := app.Queries.GetAdminUser(ctx)
	if err == nil {
		return nil
	}

	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	app.Logger.Info("no admin user found, creating default admin user...")

	password := app.Config.DefaultAdminPassword
	if password == "" {
		return errors.New("DEFAULT_ADMIN_PASSWORD must be set before creating the initial administrator")
	}

	hashedPassword, err := helpers.HashPassword(password)
	if err != nil {
		return fmt.Errorf("failed to hash password: %v", err)
	}

	_, err = app.Queries.CreateUser(ctx, database.CreateUserParams{
		Name:     app.Config.DefaultAdminName,
		Email:    app.Config.DefaultAdminEmail,
		Password: hashedPassword,
		IsAdmin:  true,
	})
	if err != nil {
		return fmt.Errorf("failed to create default admin user: %v", err)
	}

	app.Logger.Info("default admin user created successfully")
	return nil
}

func (app *Application) InitSession() {
	sessionManager := scs.New()
	sessionManager.Store = newCachedSessionStore(sqlite3store.New(app.DB))
	sessionManager.Codec = newMemoSessionCodec()
	sessionManager.Lifetime = 30 * 24 * time.Hour
	sessionManager.Cookie.HttpOnly = true
	sessionManager.Cookie.SameSite = http.SameSiteLaxMode
	sessionManager.Cookie.Secure = app.Config.SessionCookieSecure
	sessionManager.ErrorFunc = func(w http.ResponseWriter, r *http.Request, err error) {
		app.Logger.Error("session middleware failed", "error", err)
		w.Header().Del("Content-Length")
		w.Header().Del("Content-Encoding")
		helpers.ErrorJSON(w, errors.New(internalServerErrorMessage))
		writer, ok := w.(*sessionErrorResponseWriter)
		if ok {
			writer.failed = true
		}
	}

	app.SessionManager = sessionManager

	app.Logger.Info("session manager initialized successfully", "cookie_secure", sessionManager.Cookie.Secure)
}

// Streams that began before Settings moved the transcode directory still write to
// the old one, and a crash leaves them there. The configured directory is where
// the first move leads away from.
func (app *Application) cleanupHLSTempDirsAtStartup() {
	stored, configured := app.CurrentSettings().TranscodeDir, app.Config.TranscodeDir
	cleanupStaleHLSTempDirs(app.Logger, stored)
	if configured != stored {
		// Another server may use it now, so nothing goes there without a working lock.
		sweepHLSTempDirs(app.Logger, configured, false)
	}
}

// Startup only, before this server streams. The directories of another server's
// live streams are locked and stay.
func cleanupStaleHLSTempDirs(logger applogger.LoggerInterface, transcodeDir string) {
	sweepHLSTempDirs(logger, transcodeDir, true)
}

func sweepHLSTempDirs(logger applogger.LoggerInterface, transcodeDir string, withoutLocks bool) {
	if strings.TrimSpace(transcodeDir) == "" {
		return
	}

	entries, err := os.ReadDir(transcodeDir)
	listFailed := err != nil && !errors.Is(err, os.ErrNotExist)
	if listFailed {
		logger.Warn("failed to list stale HLS temp dirs", "path", transcodeDir, "error", err)
	}

	removed, inUse := 0, 0
	for _, entry := range entries {
		suffix, prefixed := strings.CutPrefix(entry.Name(), hlsSessionDirPrefix)
		number, _ := strconv.ParseUint(suffix, 10, 32)
		// The names os.MkdirTemp generates.
		madeByIgloo := prefixed && suffix == strconv.FormatUint(number, 10) && entry.IsDir()
		if !madeByIgloo {
			continue
		}

		// Not filepath.Join: it drops a "link/.." the listing followed.
		dir := transcodeDir + string(filepath.Separator) + entry.Name()
		lock, err := lockHLSSessionDir(dir)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			inUse++
			continue
		}
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			logger.Warn("kept HLS temp dir that could not be locked", "path", dir, "error", err)
			continue
		}
		if !withoutLocks {
			// NFS on macOS grants every directory lock, so one counts only when it
			// keeps a second one out.
			second, err := lockHLSSessionDir(dir)
			_ = second.Close()
			if !errors.Is(err, syscall.EWOULDBLOCK) {
				_ = lock.Close()
				continue
			}
		}
		// Without locks every directory goes: kept ones would fill the disk, a
		// crash at a time.
		err = os.RemoveAll(dir)
		_ = lock.Close()
		if err != nil {
			logger.Warn("failed to remove stale HLS temp dir", "path", dir, "error", err)
			continue
		}
		removed++
	}
	if removed > 0 || inUse > 0 {
		logger.Info("cleaned up stale HLS temp dirs", "path", transcodeDir, "count", removed, "in_use", inUse)
	}
}
