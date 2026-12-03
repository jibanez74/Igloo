package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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

// sqliteDriverName is go-sqlite3 with sqliteConnectionPragmas applied to every
// connection it opens. They are connection-scoped, and although the pool holds
// a single connection, database/sql discards it whenever a transaction's
// context is canceled, as when a client hangs up mid-request; the connection
// that replaces it would otherwise run on SQLite's defaults until a restart.
const sqliteDriverName = "sqlite3_igloo"

// synchronous=NORMAL pairs with WAL so a commit skips the fsync (only an
// OS-level crash can lose the latest commits), and temp_store=MEMORY keeps the
// listings' sorters off the disk. The WAL file is reused, never shrunk, so
// without journal_size_limit it stays as large as the largest transaction
// until shutdown; 16 MiB is four times what checkpoints normally leave.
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

// beginReadTx starts a read-only transaction whose connection outlives a
// canceled request. database/sql discards the connection of a transaction
// whose own context is canceled, and the web client aborts every request a
// view stops observing; each discard costs a reconnect, an empty page cache
// and every statement prepared again. The queries inside still take the
// request's context, so an abort stops the work and the handler rolls back.
// database/sql no longer ends this transaction for the caller, and it holds
// the only connection: every caller defers tx.Rollback as soon as the begin
// succeeds, and may commit earlier to hand the connection back sooner.
//
// The wait for the connection still ends with the request: its cancellation
// reaches the transaction's context until the transaction has begun, and is
// detached from then on.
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
		// The request ended as the transaction began, so the
		// transaction's context is canceled with it.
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

// RefreshQueryPlannerStats keeps sqlite_stat1 current so the planner picks the
// library listing indexes on their real selectivity instead of on built-in
// guesses. PRAGMA optimize only analyzes the tables that have changed enough to
// need it, and analysis_limit bounds how much of each index it samples, so this
// stays cheap even on a large library. It runs at startup, at shutdown and,
// through requestPlannerStatsRefresh, after every scanner run, since a scan is
// when tables grow.
//
// Mask 0x10002 also checks tables this connection has not queried yet. A plain
// optimize skips them, so a startup after a library outgrew its statistics
// kept them: a library analyzed while it held one album planned every search
// for one album, scanning the whole table for each match.
func (app *Application) RefreshQueryPlannerStats(ctx context.Context) error {
	// Returned unwrapped: every caller already names this operation in its own
	// error or log message, so wrapping here would repeat the same prefix twice.
	_, err := app.DB.ExecContext(ctx, "PRAGMA analysis_limit=400; PRAGMA optimize=0x10002;")
	return err
}

func (app *Application) InitSettings(ctx context.Context) error {
	settings, err := app.Queries.GetSettings(ctx)
	if err == nil {
		app.Logger.Info("loaded existing settings from database")
		app.SetSettings(&settings)

		// The env value only seeds a fresh database, so once the row exists
		// an edit in Settings silently outlives every later change to .env.
		// Say so at startup: a server left on CPU by mistake transcodes 4K
		// at a fraction of realtime and looks like a broken pipeline.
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

	// The seed is the one device value the Settings validation never sees, and
	// the playback settings answer it back inside a fixed enum.
	device := strings.ToLower(app.Config.HardwareAccelerationDevice)
	if !validateHardwareAccelerationDevice(device) {
		app.Logger.Warn("HARDWARE_ACCELERATION_DEVICE is not cpu, apple, nvidia, or intel; seeding cpu",
			"value", app.Config.HardwareAccelerationDevice,
		)
		device = helpers.HARDWARE_ACCELERATION_DEVICE_CPU
	}

	// Like the device, the URL seed never passes the Settings validation.
	musicBrainzURL, err := musicbrainz.NormalizeBaseURL(app.Config.MusicBrainzURL)
	if strings.TrimSpace(app.Config.MusicBrainzURL) == "" {
		musicBrainzURL = musicbrainz.DefaultURL
	} else if err != nil {
		// No value: a URL refused for its credentials or query would log them.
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
	debug := app.Config.Debug
	logToStdout := app.Config.LogToStdout

	logsDir := app.Config.LogsDir

	if !logToStdout {
		_, err := helpers.GetOrCreateDir(logsDir)
		if err != nil {
			return fmt.Errorf("failed to create logs directory: %w", err)
		}
	}

	logger, closer, err := applogger.New(&applogger.LoggerConfig{
		Debug:   debug,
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
		return fmt.Errorf("%s must be set before creating the initial administrator", envDefaultAdminPassword)
	}

	hashedPassword, err := helpers.HashPassword(password)
	if err != nil {
		return fmt.Errorf("failed to hash password: %v", err)
	}

	params := database.CreateUserParams{
		Name:     app.Config.DefaultAdminName,
		Email:    app.Config.DefaultAdminEmail,
		Password: hashedPassword,
		IsAdmin:  true,
		Avatar:   sql.NullString{Valid: false},
	}

	_, err = app.Queries.CreateUser(ctx, params)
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
		// The handler's headers describe the body this error replaces.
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

func cleanupStaleHLSTempDirs(logger applogger.LoggerInterface, transcodeDir string) {
	if strings.TrimSpace(transcodeDir) == "" {
		return
	}

	pattern := filepath.Join(transcodeDir, "igloo-hls-*")
	matches, err := filepath.Glob(pattern)
	if err != nil {
		logger.Warn("failed to glob stale HLS temp dirs", "error", err)
		return
	}
	for _, dir := range matches {
		err = os.RemoveAll(dir)
		if err != nil {
			logger.Warn("failed to remove stale HLS temp dir", "path", dir, "error", err)
		}
	}
	if len(matches) > 0 {
		logger.Info("cleaned up stale HLS temp dirs from previous run", "count", len(matches))
	}
}
