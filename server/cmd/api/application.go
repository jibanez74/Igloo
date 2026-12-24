package main

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"slices"
	"sync"

	"igloo/cmd/internal/artwork"
	"igloo/cmd/internal/coverart"
	"igloo/cmd/internal/database"
	"igloo/cmd/internal/fanarttv"
	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/itunes"
	applogger "igloo/cmd/internal/logger"
	"igloo/cmd/internal/musicbrainz"
	"igloo/cmd/internal/preroll"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/movie"
	"igloo/cmd/internal/scanner/music"
	"igloo/cmd/internal/scanner/show"
	"igloo/cmd/internal/scanner/watch"
	"igloo/cmd/internal/theaudiodb"
	"igloo/cmd/internal/tmdb"

	"github.com/alexedwards/scs/v2"
	"github.com/go-chi/chi/v5"
	"github.com/patrickmn/go-cache"
	"golang.org/x/sync/singleflight"
)

type Application struct {
	DB      *sql.DB
	Queries *database.Queries

	// Outside startup use CurrentSettings/SetSettings, or withSettingsWrite for
	// read-modify-write. Never nil: InitSettings fails the boot without a row.
	settingsMu sync.RWMutex
	settings   *database.Setting
	// Serializes withSettingsWrite, so settingsMu is held only to swap the pointer.
	settingsWriteMu sync.Mutex

	Config RuntimeConfig

	FrontendAssets     fs.FS
	frontendAssetsOnce sync.Once
	frontendAssets     map[string]*frontendAsset
	Logger             applogger.LoggerInterface
	LoggerCloser       func() error
	Ffprobe            ffprobe.FfprobeInterface
	FFmpeg             ffmpeg.FFmpegInterface
	// Credentials are read from current settings at each use, so new ones need
	// no restart.
	SpotifyFor func(clientID, clientSecret string) spotifyClient
	Tmdb       tmdb.TmdbInterface
	// Long-lived so the pacing its hosts built up outlasts a pass.
	MusicBrainz *musicbrainz.Client
	// AudioDB paces each key it is given.
	CoverArt               *coverart.Client
	AudioDB                *theaudiodb.Client
	Fanart                 *fanarttv.Client
	PrerollTheaters        *preroll.TheatersPool
	TmdbImageBaseURL       string
	TmdbImageHTTPClient    *http.Client
	YouTubeThumbBaseURL    string
	YouTubeThumbHTTPClient *http.Client
	SessionManager         *scs.SessionManager
	Wait                   *sync.WaitGroup
	Router                 *chi.Mux
	Server                 *http.Server
	ScannerDBMu            sync.Mutex
	SearchVocab            searchVocabCache
	SearchStatements       searchStatements
	HLS                    *hlsSessionRegistry
	SubtitleVTTCache       *generationCache[[]byte]
	SubtitleExtractGroup   singleflight.Group
	WatchRoomHub           *WatchRoomHub
	QuickConnect           *QuickConnectBroker
	AuthLimiter            *rateLimiter
	DeviceLastSeen         *cache.Cache
	DeviceAuthCache        *cache.Cache
	SessionVersionCache    *cache.Cache
	WatchRoomAuthCache     *watchRoomAuthCache
	StreamFileCache        *generationCache[streamFile]
	MovieStreamsCache      *generationCache[movieStreams]
	DeviceExpiryCancel     context.CancelFunc
	ScanCancel             context.CancelFunc
	ScanContext            context.Context
	MovieScanner           interface {
		Start() scanner.StartResult
		StartChanges(scanner.Changes) scanner.StartResult
		Status() movie.Status
	}
	ShowScanner interface {
		Start() scanner.StartResult
		StartChanges(scanner.Changes) scanner.StartResult
		Status() show.Status
	}
	MusicScanner interface {
		Start() scanner.StartResult
		StartChanges(scanner.Changes) scanner.StartResult
		Status() music.Status

		RequestLookups()
	}

	MusicMatches interface {
		FixAlbumMatch(ctx context.Context, albumID int64, provider, id string) error
		ResetAlbumMatch(ctx context.Context, albumID int64) error
		RefreshAlbum(ctx context.Context, albumID int64) error
		FixMusicianMatch(ctx context.Context, musicianID int64, provider, id string) error
		ResetMusicianMatch(ctx context.Context, musicianID int64) error
		RefreshMusician(ctx context.Context, musicianID int64) error
	}

	Watcher *watch.Watcher

	Artwork interface {
		Request()
		RequestChanges()
		Revert(ctx context.Context) error
	}

	SubtitleStreamSlots chan struct{}
	// One copy of a track is shared between streams that ask for it; the
	// extract slots let one source (and one small source) copy at a time.
	// CopyGroup shares the file read itself with WebVTT requests, which take
	// no slot.
	SubtitleTrackCacheGroup       singleflight.Group
	SubtitleTrackCopyGroup        singleflight.Group
	SubtitleTrackExtractSlot      chan struct{}
	SubtitleTrackSmallExtractSlot chan struct{}
	// Sequence numbers the invalidations: MovedAt is the last of the whole
	// cache and InvalidatedAt the last of each file's copies. A copy begun
	// before either is not published, and a request that read the file's rows
	// before InvalidatedAt neither finds nor makes one. An InvalidatedAt
	// entry is never dropped, since work begun before it would then count as
	// current. Removing holds directories an invalidation is still removing;
	// their copies are neither served nor made.
	SubtitleTrackCacheMu            sync.Mutex
	SubtitleTrackCacheSequence      uint64
	SubtitleTrackCacheMovedAt       uint64
	SubtitleTrackCacheInvalidatedAt map[subtitleTrackFile]uint64
	SubtitleTrackCacheRemoving      map[string]int

	plannerStatsMu      sync.Mutex
	plannerStatsRunning bool
	plannerStatsRerun   bool

	plannerStatsRefresh func(context.Context) error
}

//go:embed all:webdist
var FrontendFS embed.FS

func InitApp() (initializedApp *Application, err error) {
	config, err := NewRuntimeConfig()
	if err != nil {
		return nil, fmt.Errorf("failed to load runtime config: %v", err)
	}

	app := Application{
		Config:         config,
		FrontendAssets: FrontendFS,
		Wait:           &sync.WaitGroup{},
	}
	defer func() {
		if err != nil {
			app.cleanupStartupResources()
		}
	}()

	ctx := context.Background()

	// Logger comes first so later startup failures are captured consistently.
	err = app.InitLogger()
	if err != nil {
		return nil, fmt.Errorf("failed to initialize logger: %v", err)
	}

	err = app.InitDB()
	if err != nil {
		return nil, fmt.Errorf("failed to initialize database: %v", err)
	}

	err = app.InitTables()
	if err != nil {
		return nil, fmt.Errorf("failed to initialize database tables: %v", err)
	}

	err = app.RefreshQueryPlannerStats(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to refresh query planner statistics: %v", err)
	}

	app.Queries, err = database.Prepare(ctx, app.DB)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare database queries: %v", err)
	}

	app.SearchStatements, err = prepareSearchStatements(ctx, app.DB)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare search queries: %v", err)
	}

	err = app.InitSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize settings: %v", err)
	}

	app.WatchRoomHub = NewWatchRoomHub()

	// Directory paths come from settings, so this must run after InitSettings.
	err = app.InitDirs()
	if err != nil {
		return nil, fmt.Errorf("failed to initialize directories: %v", err)
	}

	settings := app.CurrentSettings()
	cleanupStaleHLSTempDirs(app.Logger, settings.TranscodeDir)

	err = app.InitDefaultUser(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize default user: %v", err)
	}

	app.InitSession()

	ffprobeApp, err := ffprobe.New()
	if err != nil {
		return nil, fmt.Errorf("failed to initialize ffprobe: %v", err)
	}
	app.Ffprobe = ffprobeApp

	ffmpegApp, err := ffmpeg.New()
	if err != nil {
		return nil, fmt.Errorf("failed to initialize ffmpeg: %v", err)
	}
	app.FFmpeg = ffmpegApp
	app.logFFmpegCheckFailures("ffmpeg check failed at startup", nil)

	if settings.TmdbKey.Valid {
		tmdb, err := tmdb.New(settings.TmdbKey.String)
		if err != nil {
			app.Logger.Warn("failed to initialize tmdb client", "error", err)
		} else {
			app.Tmdb = tmdb
			app.Logger.Info("tmdb client initialized successfully")
		}
	}

	app.SpotifyFor = (&spotifyClients{}).get

	app.initRuntimeCaches()
	app.ScanContext, app.ScanCancel = context.WithCancel(context.Background())
	app.initArtwork()

	app.initScanners(itunes.New())

	app.InitRouter()
	return &app, nil
}

func (app *Application) logFFmpegCheckFailures(message string, alreadyLogged []ffmpeg.ProbeFailure) {
	for _, failure := range app.FFmpeg.Capabilities().ProbeFailures {
		logged := slices.Contains(alreadyLogged, failure)
		if !logged {
			app.Logger.Warn(message, "check", failure.Check, "error", failure.Error)
		}
	}
}

// One slow start used to keep hardware encoding off until the next one.
func (app *Application) recheckFFmpeg(ctx context.Context) {
	startupFailures := app.FFmpeg.Capabilities().ProbeFailures
	rechecked := app.FFmpeg.RecheckCapabilities(ctx)
	if !rechecked {
		return
	}

	app.logFFmpegCheckFailures("ffmpeg check failed on the second try", startupFailures)
	device := ffmpeg.ResolveHLSDevice(app.CurrentSettings().HardwareAccelerationDevice.String, app.FFmpeg.Capabilities())
	app.Logger.Info("repeated the ffmpeg checks that timed out at startup",
		"configured_hw_device", device.Configured,
		"effective_hw_device", device.Effective,
		"hw_fallback_reason", device.Reason,
	)
}

// The scanners capture these dependencies at construction, so swapping one
// afterwards means calling this again.
func (app *Application) initScanners(musicApple music.AppleProvider) {
	if app.MusicBrainz == nil {
		app.MusicBrainz = musicbrainz.New()
	}
	if app.CoverArt == nil {
		app.CoverArt = coverart.New()
	}
	if app.AudioDB == nil {
		app.AudioDB = theaudiodb.New()
	}
	if app.Fanart == nil {
		app.Fanart = fanarttv.New()
	}
	musicScanner := music.New(music.Dependencies{
		DB:       app.DB,
		Queries:  app.Queries,
		Logger:   app.Logger,
		Ffprobe:  app.Ffprobe,
		Apple:    musicApple,
		Pictures: app.FFmpeg,
		AppleLookupsEnabled: func() bool {
			return app.CurrentSettings().EnableAppleLookups
		},
		ScanContext: app.ScanContext,
		Wait:        app.Wait,
		ScannerDBMu: &app.ScannerDBMu,
		CurrentMusicDirectory: func() sql.NullString {
			return app.CurrentSettings().MusicDir
		},
		InvalidateCommittedTrack: func(trackID int64) {
			app.StreamFileCache.invalidate(trackStreamFileKey(trackID))
		},
		ScanFinished: app.scanFinished,
		StaticDir: func() string {
			return app.CurrentSettings().StaticDir
		},
		LibraryDirs: app.libraryDirs,

		LookupsChanged: func() { app.syncArtworkAfterScan(true) },
		MusicBrainz: func(baseURL string) music.MusicBrainzService {
			return app.MusicBrainz.Service(baseURL)
		},
		LookupSettings: func() music.LookupSettings {
			settings := app.CurrentSettings()
			return music.LookupSettings{
				Enabled:             settings.EnableMusicbrainz,
				MusicBrainzURL:      settings.MusicbrainzUrl,
				AudioDBKey:          settings.TheaudiodbKey.String,
				FanartKey:           settings.FanarttvKey.String,
				SpotifyClientID:     settings.SpotifyClientID.String,
				SpotifyClientSecret: settings.SpotifyClientSecret.String,
			}
		},
		CoverArt: app.CoverArt,
		AudioDB: func(key string) music.AudioDBService {
			return app.AudioDB.Service(key)
		},
		Fanart: func(key string) music.FanartService {
			return app.Fanart.Service(key)
		},
		Spotify: func(clientID, clientSecret string) music.SpotifyService {
			if app.SpotifyFor == nil {
				return nil
			}
			return app.SpotifyFor(clientID, clientSecret)
		},
	})
	app.MusicScanner, app.MusicMatches = musicScanner, musicScanner

	app.ShowScanner = show.New(show.Dependencies{
		DB:          app.DB,
		Queries:     app.Queries,
		Logger:      app.Logger,
		Ffprobe:     app.Ffprobe,
		Tmdb:        app.Tmdb,
		ScanContext: app.ScanContext,
		Wait:        app.Wait,
		ScannerDBMu: &app.ScannerDBMu,
		CurrentShowsDirectory: func() sql.NullString {
			return app.CurrentSettings().ShowsDir
		},
		InvalidateCommittedShowFile: app.invalidateCommittedShowFile,
		ScanFinished:                app.scanFinished,
	})

	app.MovieScanner = movie.New(movie.Dependencies{
		DB:          app.DB,
		Queries:     app.Queries,
		Logger:      app.Logger,
		Ffprobe:     app.Ffprobe,
		Tmdb:        app.Tmdb,
		ScanContext: app.ScanContext,
		Wait:        app.Wait,
		ScannerDBMu: &app.ScannerDBMu,
		CurrentMoviesDirectory: func() sql.NullString {
			return app.CurrentSettings().MoviesDir
		},
		InvalidateCommittedMovie:    app.invalidateCommittedMovie,
		InvalidateDeletedWatchRooms: app.invalidateDeletedWatchRooms,
		ScanFinished:                app.scanFinished,
	})

	// The watcher reads scanner fields at each run, so a scanner swapped by a
	// test still gets fed.
	app.Watcher = watch.New(watch.Dependencies{
		Context: app.ScanContext,
		Wait:    app.Wait,
		Logger:  app.Logger,
		Libraries: []watch.Library{
			{
				Name:           movieLibrary.directory,
				Directory:      func() sql.NullString { return app.CurrentSettings().MoviesDir },
				Extensions:     helpers.ValidVideoExtensions,
				AllowDirectory: movie.AllowDirectory,
				StartChanges:   func(changes scanner.Changes) scanner.StartResult { return app.MovieScanner.StartChanges(changes) },
			},
			{
				Name:           showLibrary.directory,
				Directory:      func() sql.NullString { return app.CurrentSettings().ShowsDir },
				Extensions:     helpers.ValidVideoExtensions,
				AllowDirectory: show.AllowDirectory,
				StartChanges:   func(changes scanner.Changes) scanner.StartResult { return app.ShowScanner.StartChanges(changes) },
			},
			{
				Name:           musicLibrary.directory,
				Directory:      func() sql.NullString { return app.CurrentSettings().MusicDir },
				Extensions:     music.WatchedExtensions(),
				AllowDirectory: music.AllowDirectory,
				StartChanges:   func(changes scanner.Changes) scanner.StartResult { return app.MusicScanner.StartChanges(changes) },
			},
		},
	})
}

func (app *Application) initArtwork() {
	app.Artwork = artwork.New(artwork.Dependencies{
		DB:          app.DB,
		Queries:     app.Queries,
		Logger:      app.Logger,
		ScannerDBMu: &app.ScannerDBMu,
		Context:     app.ScanContext,
		Wait:        app.Wait,
		Enabled: func() bool {
			return app.CurrentSettings().DownloadImages
		},
		StaticDir: func() string {
			return app.CurrentSettings().StaticDir
		},
		LibraryDirs:      app.libraryDirs,
		TmdbImageBaseURL: app.tmdbImageBaseURL,
		HTTPClient:       app.TmdbImageHTTPClient,
	})
}

func (app *Application) libraryDirs() []string {
	settings := app.CurrentSettings()
	var dirs []string
	for _, dir := range []sql.NullString{settings.MoviesDir, settings.ShowsDir, settings.MusicDir} {
		if dir.Valid && dir.String != "" {
			dirs = append(dirs, dir.String)
		}
	}
	return dirs
}

func (app *Application) syncArtwork() {
	if app.Artwork == nil {
		return
	}
	app.Artwork.Request()
}

// Runs on the run's goroutine before the launcher counts the scanner idle, so
// it only asks for work. A run is when tables grow, so it also asks for a
// planner statistics refresh.
func (app *Application) scanFinished(scoped bool) {
	app.syncArtworkAfterScan(scoped)
	app.requestPlannerStatsRefresh()
}

// Own goroutine: ANALYZE can take seconds, and a scanner held for it would
// refuse watcher runs. A request during a refresh makes it run once more, so
// the last scanner to finish gets statistics after its writes. Shutdown cancels
// ScanContext, then closeDatabase takes the final statistics.
func (app *Application) requestPlannerStatsRefresh() {
	app.plannerStatsMu.Lock()
	defer app.plannerStatsMu.Unlock()

	if app.plannerStatsRunning {
		app.plannerStatsRerun = true
		return
	}
	app.plannerStatsRunning = true
	app.Wait.Go(app.refreshPlannerStats)
}

func (app *Application) refreshPlannerStats() {
	defer scanner.RecoverPanic(app.Logger, "query planner statistics refresh", func() {
		app.plannerStatsMu.Lock()
		defer app.plannerStatsMu.Unlock()
		app.plannerStatsRunning, app.plannerStatsRerun = false, false
	})
	refresh := app.plannerStatsRefresh
	if refresh == nil {
		refresh = app.RefreshQueryPlannerStats
	}
	for {
		err := refresh(app.ScanContext)
		canceled := app.ScanContext.Err() != nil
		if err != nil && !canceled {
			app.Logger.Error("failed to refresh query planner statistics", "error", err)
		}

		app.plannerStatsMu.Lock()
		rerun := app.plannerStatsRerun && !canceled
		app.plannerStatsRerun = false
		if !rerun {
			app.plannerStatsRunning = false
			app.plannerStatsMu.Unlock()
			return
		}
		app.plannerStatsMu.Unlock()
	}
}

func (app *Application) syncArtworkAfterScan(scoped bool) {
	if app.Artwork == nil {
		return
	}
	if scoped {
		app.Artwork.RequestChanges()
		return
	}
	app.Artwork.Request()
}

// Runs before a settings save answers, so the client's refetch finds none of
// the copies the requested pass will delete. A failure is only logged: that
// pass reverts them too.
func (app *Application) revertArtwork(ctx context.Context) {
	if app.Artwork == nil {
		return
	}
	err := app.Artwork.Revert(ctx)
	if err != nil {
		app.Logger.Error("failed to point artwork back at its providers", "error", err)
	}
}

// Runs after scanner deletion commits, before movie cache eviction, so even
// rooms without a cached session reject late HLS fills.
func (app *Application) invalidateDeletedWatchRooms(roomIDs []int64) {
	for _, roomID := range roomIDs {
		app.WatchRoomAuthCache.invalidateRoom(roomID)
	}
	app.HLS.markRoomsDeleted(roomIDs)
	for _, roomID := range roomIDs {
		app.WatchRoomHub.deleteRoom(roomID)
	}
}

type deletedUserRooms struct {
	owned  []int64
	joined []int64
}

func listDeletedUserRooms(ctx context.Context, qtx *database.Queries, userID int64) (deletedUserRooms, error) {
	owned, err := qtx.ListWatchRoomIDsByOwnerID(ctx, userID)
	if err != nil {
		return deletedUserRooms{}, err
	}
	joined, err := qtx.ListWatchRoomIDsByMemberID(ctx, userID)
	if err != nil {
		return deletedUserRooms{}, err
	}
	return deletedUserRooms{owned: owned, joined: joined}, nil
}

// Owned rooms are gone by cascade: members get room_deleted and each room's HLS
// session is torn down here, since nothing else would stop it before its
// 30-minute idle expiry. Rooms the user was only invited to announce the new
// member list. Runs after the delete committed, on the user row read before it.
func (app *Application) cleanupDeletedUser(ctx context.Context, user database.User, rooms deletedUserRooms) {
	// Committed: a client hanging up must not cancel the member-list read the
	// announcements need.
	ctx = context.WithoutCancel(ctx)
	app.invalidateDeletedWatchRooms(rooms.owned)
	for _, roomID := range rooms.owned {
		app.HLS.stopRoom(roomID)
	}
	for _, roomID := range rooms.joined {
		app.WatchRoomAuthCache.invalidateRoom(roomID)
		app.announceWatchRoomMembers(ctx, roomID)
	}
	app.forgetDeletedSessionUser(user.ID)
	app.HLS.stopOwner(user.ID)
	app.forgetUserDevices(user.ID)
	if user.Avatar.Valid {
		app.deleteUploadedAvatar(user.ID, user.Avatar.String)
	}
}

// A cache missing from this list serves pre-rescan data until its TTL expires.
// A method so the test harness wires the same list.
func (app *Application) invalidateCommittedMovie(movieID int64) {
	// Track copies first, so a new WebVTT generation cannot convert an old copy.
	app.invalidateSubtitleTrackCache(mediaKindMovie, movieID)
	app.SubtitleVTTCache.invalidatePrefix(helpers.SubtitleCachePrefix(string(mediaKindMovie), movieID))
	app.StreamFileCache.invalidate(movieStreamFileKey(movieID))
	app.MovieStreamsCache.invalidate(movieStreamsKey(movieID))
	app.HLS.invalidateFile(mediaKindMovie, movieID)
}

// The subtitle cache and HLS sessions key on the physical file, so one call
// covers every episode a combined file backs; the direct-stream cache keys per
// episode, so the scanner passes the ids it linked (or read before the cascade
// removed the links). No MovieStreamsCache twin: it only serves watch-room
// pins.
func (app *Application) invalidateCommittedShowFile(fileID int64, episodeIDs []int64) {
	// Track copies first, so a new WebVTT generation cannot convert an old copy.
	app.invalidateSubtitleTrackCache(mediaKindEpisode, fileID)
	app.SubtitleVTTCache.invalidatePrefix(helpers.SubtitleCachePrefix(string(mediaKindEpisode), fileID))
	for _, episodeID := range episodeIDs {
		app.StreamFileCache.invalidate(episodeStreamFileKey(episodeID))
	}
	app.HLS.invalidateFile(mediaKindEpisode, fileID)
}

func (app *Application) initRuntimeCaches() {
	app.HLS = newHLSSessionRegistry(hlsRegistryConfig{
		Logger:                     app.Logger,
		Wait:                       app.Wait,
		TranscodeRoot:              app.hlsTranscodeRoot,
		MaxCPUTranscodes:           configuredHLSMaxCPUTranscodes(),
		MaxHWTranscodes:            configuredHLSMaxHWTranscodes(),
		MaxPersonalSessionsPerUser: configuredHLSMaxPersonalSessionsPerUser(),
		Throttle:                   configuredHLSThrottle(),
	})

	app.SubtitleVTTCache = newSlidingGenerationCache[[]byte](subtitleCacheTTL, subtitleCacheCleanup)
	app.SubtitleStreamSlots = make(chan struct{}, subtitleStreamMaxOpen)
	app.SubtitleTrackExtractSlot = make(chan struct{}, 1)
	app.SubtitleTrackSmallExtractSlot = make(chan struct{}, 1)
	// Captures app.Tmdb, so the TMDB step must run first; nil gives an empty pool.
	app.PrerollTheaters = preroll.NewTheatersPool(app.Tmdb, app.Logger)

	app.QuickConnect = NewQuickConnectBroker()
	app.AuthLimiter = newRateLimiter()

	app.DeviceLastSeen = cache.New(deviceLastSeenTTL, deviceLastSeenTTL)

	app.DeviceAuthCache = cache.New(deviceAuthCacheTTL, deviceAuthCacheTTL)

	app.SessionVersionCache = cache.New(sessionVersionCacheTTL, sessionVersionCacheSweep)

	app.WatchRoomAuthCache = newWatchRoomAuthCache()

	app.StreamFileCache = newGenerationCache[streamFile](streamFileCacheTTL, streamFileCacheSweep)

	app.MovieStreamsCache = newGenerationCache[movieStreams](movieStreamsCacheTTL, movieStreamsCacheSweep)
}
