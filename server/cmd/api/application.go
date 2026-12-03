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

	// settings is the in-memory copy of the settings row, read concurrently and
	// replaced by the admin writers. Outside startup go through
	// CurrentSettings/SetSettings, or withSettingsWrite for a read-modify-write.
	// InitSettings fails the boot without a row, so it is never nil.
	settingsMu sync.RWMutex
	settings   *database.Setting
	// settingsWriteMu serializes withSettingsWrite, so settingsMu is held only
	// to swap the pointer.
	settingsWriteMu sync.Mutex

	Config RuntimeConfig
	// FrontendAssets is the filesystem ServeFrontend serves the SPA from:
	// the embedded webdist in production, a test filesystem in tests. The
	// decoded assets are cached per application on first use.
	FrontendAssets     fs.FS
	frontendAssetsOnce sync.Once
	frontendAssets     map[string]*frontendAsset
	Logger             applogger.LoggerInterface
	LoggerCloser       func() error
	Ffprobe            ffprobe.FfprobeInterface
	FFmpeg             ffmpeg.FFmpegInterface
	// SpotifyFor returns the Spotify client for a pair of app credentials.
	// The request pickers and the music worker read the credentials from the
	// current settings at each use, so new ones need no restart.
	SpotifyFor func(clientID, clientSecret string) spotifyClient
	Tmdb       tmdb.TmdbInterface
	// MusicBrainz is long-lived so the pacing its hosts built up outlasts a
	// pass; the settings pick the service URL at each one.
	MusicBrainz *musicbrainz.Client
	// CoverArt, AudioDB and Fanart read the art and biographies the music
	// worker looks up after MusicBrainz; AudioDB paces each key it is given.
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
	// PersonalHLSReplacing counts the in-flight reservations whose start will
	// retire the cached windows of each owner, media and playback UUID. Those
	// windows keep serving meanwhile but are not counted against the cap, where
	// the reservation already stands in for them.
	PersonalHLSReplacing map[hlsPlaybackWindow]int
	// HLSShutdown is cancelled when shutdown begins (beginHLSShutdown): from
	// then on no HLS session starts or is published, and a start parked for a
	// transcode permit gives up.
	HLSShutdown      context.Context
	beginHLSShutdown context.CancelFunc

	// HLSMaxPersonalSessionsPerUser caps concurrent personal HLS sessions per
	// user; zero falls back to hlsMaxPersonalSessionsPerUserDefault.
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
		// RequestLookups asks the background worker for a pass over every
		// album, which copies each album's own art under the static
		// directory.
		RequestLookups()
	}
	// MusicMatches is the music scanner's Fix match side: it applies, resets
	// and refreshes album and artist matches beside the background worker.
	MusicMatches interface {
		FixAlbumMatch(ctx context.Context, albumID int64, provider, id string) error
		ResetAlbumMatch(ctx context.Context, albumID int64) error
		RefreshAlbum(ctx context.Context, albumID int64) error
		FixMusicianMatch(ctx context.Context, musicianID int64, provider, id string) error
		ResetMusicianMatch(ctx context.Context, musicianID int64) error
		RefreshMusician(ctx context.Context, musicianID int64) error
	}
	// Watcher follows the library roots while enable_watcher is on; Sync
	// starts and stops it.
	Watcher *watch.Watcher
	// Artwork keeps the library artwork downloaded while download_images is
	// on; Request starts a full pass, RequestChanges a pass of the folders
	// with images still to download, and Revert points the image columns back
	// at their sources at once.
	Artwork interface {
		Request()
		RequestChanges()
		Revert(ctx context.Context) error
	}

	// Orders WebVTT publication and renewal against technical invalidation.
	SubtitleVTTCacheMu         sync.Mutex
	SubtitleVTTCacheGeneration uint64

	// SubtitleStreamSlots bounds the subtitle streams open at once; each
	// holds an FFmpeg process for as long as its player plays.
	SubtitleStreamSlots chan struct{}
	// SubtitleTrackCacheGroup shares a copy of one track into the cache
	// between the streams that ask for it. SubtitleTrackExtractSlot lets one
	// copy of any source run at a time, and SubtitleTrackSmallExtractSlot one
	// more of a source under subtitleTrackSmallSourceBytes.
	SubtitleTrackCacheGroup       singleflight.Group
	SubtitleTrackExtractSlot      chan struct{}
	SubtitleTrackSmallExtractSlot chan struct{}
	// SubtitleTrackCacheMu guards SubtitleTrackCacheGeneration, which counts
	// the cache's invalidations: a copy begun before one is not published;
	// and SubtitleTrackCacheRemoving, the cache directories an invalidation
	// is still removing, whose copies are no longer served.
	SubtitleTrackCacheMu         sync.Mutex
	SubtitleTrackCacheGeneration uint64
	SubtitleTrackCacheRemoving   map[string]int

	// plannerStats coalesces the statistics refreshes scanner runs ask for:
	// one runs at a time, and a request while it runs asks for one more.
	plannerStatsMu      sync.Mutex
	plannerStatsRunning bool
	plannerStatsRerun   bool
	// plannerStatsRefresh runs one refresh; nil means RefreshQueryPlannerStats.
	// Tests replace it to count runs.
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

	// Remove any leftover HLS temp directories from a previous run that did not
	// shut down cleanly (crash, SIGKILL from systemd, power loss, etc.).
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
	// The scanners request an artwork pass when each run ends.
	app.initArtwork()
	// Apple lookups take no credentials, so the client always exists; the
	// enable_apple_lookups setting gates its use at each music scan.
	app.initScanners(itunes.New())

	app.InitRouter()

	return &app, nil
}

// initScanners wires the three library scanners from what InitApp has set up
// by this point: logger, prepared queries, settings, ffprobe, the TMDB,
// Spotify and iTunes clients, the scan context and the runtime caches. The
// scanners capture those dependencies at construction, so swapping one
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
		DB:      app.DB,
		Queries: app.Queries,
		Logger:  app.Logger,
		Ffprobe: app.Ffprobe,
		Apple:   musicApple,
		// Album art embedded in tracks is copied with FFmpeg.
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
		// The worker hands covers back to their provider when an album's own
		// art goes away; the artwork pass downloads those.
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

	// The watcher reads the scanner fields at each run, so a test that swaps
	// a scanner after this still feeds the new one.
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
				Extensions:     helpers.ValidAudioExtensions,
				AllowDirectory: music.AllowDirectory,
				StartChanges:   func(changes scanner.Changes) scanner.StartResult { return app.MusicScanner.StartChanges(changes) },
			},
		},
	})
}

// initArtwork wires the artwork syncer, which reads the settings live and
// fetches TMDB images from the same place the image proxy does.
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

// libraryDirs lists the configured library roots.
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

// syncArtwork requests an artwork pass, which downloads what is missing while
// download_images is on and removes the downloads while it is off.
func (app *Application) syncArtwork() {
	if app.Artwork == nil {
		return
	}
	app.Artwork.Request()
}

// scanFinished runs after every scanner run, on the run's goroutine, before
// the launcher counts the scanner idle again, so it only asks for work. A run
// is when tables grow (a library's first scan most of all), so it asks for a
// planner statistics refresh besides the artwork pass.
func (app *Application) scanFinished(scoped bool) {
	app.syncArtworkAfterScan(scoped)
	app.requestPlannerStatsRefresh()
}

// requestPlannerStatsRefresh refreshes the planner statistics on a goroutine
// of its own: ANALYZE can take seconds on a large library, and a scanner kept
// running for it would refuse watcher runs and hold up a queued scan. A request
// while a refresh runs makes it run once more, so the last of several scanners
// finishing together still gets statistics taken after its writes. Shutdown
// cancels ScanContext, which interrupts a refresh, and waits for app.Wait;
// closeDatabase then takes the final statistics.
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

// syncArtworkAfterScan requests the artwork pass that follows a scanner run:
// a run of watcher-detected changes asks for a pass of changes, which leaves
// what it cannot see to the next full pass, and any other run for a full one.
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

// revertArtwork points the image columns back at their sources before a
// settings save answers, so the client's refetch finds none of the copies
// the pass it requests will delete or leave behind. A failure is only
// logged: that pass reverts them too.
func (app *Application) revertArtwork(ctx context.Context) {
	if app.Artwork == nil {
		return
	}
	err := app.Artwork.Revert(ctx)
	if err != nil {
		app.Logger.Error("failed to point artwork back at its providers", "error", err)
	}
}

// invalidateDeletedWatchRooms runs after scanner deletion commits, before movie
// cache eviction, so even rooms without a cached session reject late HLS fills.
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

// deletedUserRooms are the watch rooms a user deletion changes: the ones the
// user owned, which the cascade deletes, and the ones they were invited to,
// which lose a member.
type deletedUserRooms struct {
	owned  []int64
	joined []int64
}

// listDeletedUserRooms reads, inside the deleting transaction, the rooms the
// cascade is about to change.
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

// endDeletedUserRooms runs after a user deletion commits. The cascade removed
// the rooms the user owned, so their members get room_deleted, and each room's
// HLS session is torn down here: unlike a deleted movie's, nothing else would
// stop it before its 30-minute idle expiry. The rooms the user was invited to
// tell their members the new member list; the user's own sockets are closed
// with their credentials.
func (app *Application) endDeletedUserRooms(ctx context.Context, rooms deletedUserRooms) {
	// The deletion is committed: a client that hangs up must not cancel the
	// member-list read the rooms' announcements need.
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

// invalidateCommittedMovie drops everything derived from one movie's rows after
// the scanner commits a rescan or deletion. It is a method rather than a closure so
// the test harness can wire the same list; a cache missing from here serves
// pre-rescan data until its TTL expires.
func (app *Application) invalidateCommittedMovie(movieID int64) {
	// Block old track copies before a new WebVTT generation can read them.
	app.invalidateSubtitleTrackCache(mediaKindMovie, movieID)
	app.invalidateSubtitleVTTCache(mediaKindMovie, movieID)
	app.StreamFileCache.invalidate(movieStreamFileKey(movieID))
	app.MovieStreamsCache.invalidate(movieStreamsKey(movieID))
	app.invalidateHLSSessionsForFile(mediaKindMovie, movieID)
}

// invalidateCommittedShowFile is the TV twin of invalidateCommittedMovie. The
// subtitle cache and HLS sessions are keyed on the physical file, so one call
// covers every episode a combined file backs; the direct-stream cache is keyed
// per episode, so the scanner passes the ids it linked (or, on deletion, the
// ids it read before the cascade removed the links). There is no
// MovieStreamsCache twin: that cache only serves watch-room track pins, and
// rooms do not play episodes.
func (app *Application) invalidateCommittedShowFile(fileID int64, episodeIDs []int64) {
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

	// Eviction tears an aged-out session down off the sweep goroutine, tracked in
	// app.Wait so shutdown drains in-flight FFmpeg kills; CleanupOnce dedupes it
	// with explicit removals. The default TTL is unused: every Set picks its own.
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

	// Cache extracted WebVTT payloads to avoid repeated subtitle conversion work.
	app.SubtitleVTTCache = cache.New(subtitleCacheTTL, subtitleCacheCleanup)
	app.SubtitleStreamSlots = make(chan struct{}, subtitleStreamMaxOpen)
	app.SubtitleTrackExtractSlot = make(chan struct{}, 1)
	app.SubtitleTrackSmallExtractSlot = make(chan struct{}, 1)
	// Reads app.Tmdb as initialized above and yields an empty pool while it is nil.
	app.PrerollTheaters = preroll.NewTheatersPool(app.Tmdb, app.Logger)
	app.RoomHLSTombstone = cache.New(hlsRoomSessionTTL, hlsSessionCacheSweep)

	app.QuickConnect = NewQuickConnectBroker()
	app.AuthLimiter = newRateLimiter()

	// Throttles devices.last_used_at writes to at most one per device per TTL.
	app.DeviceLastSeen = cache.New(deviceLastSeenTTL, deviceLastSeenTTL)

	// Keeps bearer-token resolution off SQLite on the media hot path.
	app.DeviceAuthCache = cache.New(deviceAuthCacheTTL, deviceAuthCacheTTL)

	// Keeps the per-request session version check off SQLite, like the
	// session reads themselves.
	app.SessionVersionCache = cache.New(sessionVersionCacheTTL, sessionVersionCacheSweep)

	app.WatchRoomAuthCache = newWatchRoomAuthCache()

	// Keeps the per-range-request file lookup off SQLite.
	app.StreamFileCache = newGenerationCache[streamFile](streamFileCacheTTL, streamFileCacheSweep)

	// Keeps the watch-room stream-pin checks off SQLite on the same hot path.
	app.MovieStreamsCache = newGenerationCache[movieStreams](movieStreamsCacheTTL, movieStreamsCacheSweep)
}
