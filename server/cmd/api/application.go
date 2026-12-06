package main

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"net/http"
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
	CoverArt                *coverart.Client
	AudioDB                 *theaudiodb.Client
	Fanart                  *fanarttv.Client
	PrerollTheaters         *preroll.TheatersPool
	TmdbImageBaseURL        string
	TmdbImageHTTPClient     *http.Client
	YouTubeThumbBaseURL     string
	YouTubeThumbHTTPClient  *http.Client
	SessionManager          *scs.SessionManager
	Wait                    *sync.WaitGroup
	Router                  *chi.Mux
	Server                  *http.Server
	ScannerDBMu             sync.Mutex
	SearchVocab             searchVocabCache
	SearchStatements        searchStatements
	HLSSessionCache         *cache.Cache
	HLSSessionGroup         singleflight.Group
	HLSTranscodeLimiterMu   sync.Mutex
	HLSCPUTranscodeLimiter  *hlsTranscodeLimiter
	HLSHWTranscodeLimiter   *hlsTranscodeLimiter
	PersonalHLSMu           sync.Mutex
	PersonalHLSReservations map[int64]int
	// In-flight reservations whose start will retire the owner's cached
	// windows; those windows keep serving but are not counted against the cap,
	// since the reservation stands in for them.
	PersonalHLSReplacing map[hlsPlaybackWindow]int
	// Cancelled when shutdown begins: no HLS session starts or is published
	// after, and a start parked for a transcode permit gives up.
	HLSShutdown      context.Context
	beginHLSShutdown context.CancelFunc

	HLSMaxPersonalSessionsPerUser int
	SubtitleVTTCache              *cache.Cache
	SubtitleExtractGroup          singleflight.Group
	RoomHLSTombstone              *cache.Cache
	RoomHLSMu                     sync.Mutex
	WatchRoomHub                  *WatchRoomHub
	QuickConnect                  *QuickConnectBroker
	AuthLimiter                   *rateLimiter
	DeviceLastSeen                *cache.Cache
	DeviceAuthCache               *cache.Cache
	SessionVersionCache           *cache.Cache
	WatchRoomAuthCache            *watchRoomAuthCache
	StreamFileCache               *generationCache[streamFile]
	MovieStreamsCache             *generationCache[movieStreams]
	DeviceExpiryCancel            context.CancelFunc
	ScanCancel                    context.CancelFunc
	ScanContext                   context.Context
	MovieScanner                  interface {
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

	SubtitleVTTCacheMu         sync.Mutex
	SubtitleVTTCacheGeneration uint64

	SubtitleStreamSlots chan struct{}
	// One copy of a track is shared between streams that ask for it; the
	// extract slots let one source (and one small source) copy at a time.
	SubtitleTrackCacheGroup       singleflight.Group
	SubtitleTrackExtractSlot      chan struct{}
	SubtitleTrackSmallExtractSlot chan struct{}
	// Generation counts cache invalidations: a copy begun before one is not
	// published. Removing holds directories an invalidation is still removing;
	// their copies are not served.
	SubtitleTrackCacheMu         sync.Mutex
	SubtitleTrackCacheGeneration uint64
	SubtitleTrackCacheRemoving   map[string]int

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
				Name:         movieLibrary.directory,
				Directory:    func() sql.NullString { return app.CurrentSettings().MoviesDir },
				Extensions:   helpers.ValidVideoExtensions,
				StartChanges: func(changes scanner.Changes) scanner.StartResult { return app.MovieScanner.StartChanges(changes) },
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
	app.RoomHLSMu.Lock()
	for _, roomID := range roomIDs {
		app.markRoomHLSSessionDeleted(roomID)
	}
	app.RoomHLSMu.Unlock()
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
// member list.
func (app *Application) endDeletedUserRooms(ctx context.Context, rooms deletedUserRooms) {
	// Committed: a client hanging up must not cancel the member-list read the
	// announcements need.
	ctx = context.WithoutCancel(ctx)
	app.invalidateDeletedWatchRooms(rooms.owned)
	for _, roomID := range rooms.owned {
		app.CleanupRoomHLSSession(roomID)
	}
	for _, roomID := range rooms.joined {
		app.WatchRoomAuthCache.invalidateRoom(roomID)
		app.announceWatchRoomMembers(ctx, roomID)
	}
}

// A cache missing from this list serves pre-rescan data until its TTL expires.
// A method so the test harness wires the same list.
func (app *Application) invalidateCommittedMovie(movieID int64) {
	// Track copies first, so a new WebVTT generation cannot convert an old copy.
	app.invalidateSubtitleTrackCache(mediaKindMovie, movieID)
	app.invalidateSubtitleVTTCache(mediaKindMovie, movieID)
	app.StreamFileCache.invalidate(movieStreamFileKey(movieID))
	app.MovieStreamsCache.invalidate(movieStreamsKey(movieID))
	app.invalidateHLSSessionsForFile(mediaKindMovie, movieID)
}

// The subtitle cache and HLS sessions key on the physical file, so one call
// covers every episode a combined file backs; the direct-stream cache keys per
// episode, so the scanner passes the ids it linked (or read before the cascade
// removed the links). No MovieStreamsCache twin: it only serves watch-room
// pins.
func (app *Application) invalidateCommittedShowFile(fileID int64, episodeIDs []int64) {
	// Track copies first, so a new WebVTT generation cannot convert an old copy.
	app.invalidateSubtitleTrackCache(mediaKindEpisode, fileID)
	app.invalidateSubtitleVTTCache(mediaKindEpisode, fileID)
	for _, episodeID := range episodeIDs {
		app.StreamFileCache.invalidate(episodeStreamFileKey(episodeID))
	}
	app.invalidateHLSSessionsForFile(mediaKindEpisode, fileID)
}

func (app *Application) initRuntimeCaches() {
	app.HLSCPUTranscodeLimiter = newHLSTranscodeLimiter(hlsTranscodePoolCPU, configuredHLSMaxCPUTranscodes())
	app.HLSHWTranscodeLimiter = newHLSTranscodeLimiter(hlsTranscodePoolHardware, configuredHLSMaxHWTranscodes())
	app.HLSMaxPersonalSessionsPerUser = configuredHLSMaxPersonalSessionsPerUser()
	app.PersonalHLSReservations = make(map[int64]int)
	app.PersonalHLSReplacing = make(map[hlsPlaybackWindow]int)
	app.HLSShutdown, app.beginHLSShutdown = context.WithCancel(context.Background())

	// Eviction tears a session down off the sweep goroutine, tracked in
	// app.Wait so shutdown drains FFmpeg kills; CleanupOnce dedupes with
	// explicit removals. Every Set picks its own TTL.
	hlsCache := cache.New(hlsRoomSessionTTL, hlsSessionCacheSweep)
	hlsCache.OnEvicted(func(_ string, val interface{}) {
		session, ok := val.(*HLSSession)
		if ok {
			app.Wait.Go(func() {
				cleanupHLSSession(session)
			})
		}
	})
	app.HLSSessionCache = hlsCache

	app.SubtitleVTTCache = cache.New(subtitleCacheTTL, subtitleCacheCleanup)
	app.SubtitleStreamSlots = make(chan struct{}, subtitleStreamMaxOpen)
	app.SubtitleTrackExtractSlot = make(chan struct{}, 1)
	app.SubtitleTrackSmallExtractSlot = make(chan struct{}, 1)
	// Captures app.Tmdb, so the TMDB step must run first; nil gives an empty pool.
	app.PrerollTheaters = preroll.NewTheatersPool(app.Tmdb, app.Logger)
	app.RoomHLSTombstone = cache.New(hlsRoomSessionTTL, hlsSessionCacheSweep)

	app.QuickConnect = NewQuickConnectBroker()
	app.AuthLimiter = newRateLimiter()

	app.DeviceLastSeen = cache.New(deviceLastSeenTTL, deviceLastSeenTTL)

	app.DeviceAuthCache = cache.New(deviceAuthCacheTTL, deviceAuthCacheTTL)

	app.SessionVersionCache = cache.New(sessionVersionCacheTTL, sessionVersionCacheSweep)

	app.WatchRoomAuthCache = newWatchRoomAuthCache()

	app.StreamFileCache = newGenerationCache[streamFile](streamFileCacheTTL, streamFileCacheSweep)

	app.MovieStreamsCache = newGenerationCache[movieStreams](movieStreamsCacheTTL, movieStreamsCacheSweep)
}
