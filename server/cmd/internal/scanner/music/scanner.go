package music

import (
	"context"
	"database/sql"
	"sync"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/itunes"
	"igloo/cmd/internal/logger"
	"igloo/cmd/internal/scanner"
)

type AppleProvider interface {
	LookupAlbums(ctx context.Context, ids []int64) (map[int64]itunes.Album, error)
}

type Dependencies struct {
	Now                      func() time.Time
	DB                       *sql.DB
	Queries                  *database.Queries
	Logger                   logger.LoggerInterface
	Ffprobe                  ffprobe.FfprobeInterface
	Apple                    AppleProvider
	AppleLookupsEnabled      func() bool
	ScanContext              context.Context
	Wait                     *sync.WaitGroup
	ScannerDBMu              *sync.Mutex
	CurrentMusicDirectory    func() sql.NullString
	InvalidateCommittedTrack func(trackID int64)
	ScanFinished             func(scoped bool)
	Pictures                 PictureExtractor
	// Album art is copied under the static directory, never into a library.
	StaticDir      func() string
	LibraryDirs    func() []string
	LookupsChanged func()
	MusicBrainz    func(baseURL string) MusicBrainzService
	LookupSettings func() LookupSettings
	CoverArt       CoverArtService
	AudioDB        func(key string) AudioDBService
	Fanart         func(key string) FanartService
	Spotify        func(clientID, clientSecret string) SpotifyService
}

type Scanner struct {
	Dependencies
	launcher         scanner.Launcher
	tx               scanner.TxRunner
	mountPoints      func() ([]string, error)
	outstanding      scanner.Outstanding
	lookupRetryDelay time.Duration
	retryMu          sync.Mutex
	retryAlbums      map[int64]bool
	retryTimer       *time.Timer
	lookups          *lookups
	statusMu         sync.RWMutex
	status           Status
	lookupStatus     LookupStatus
	revision         scanner.Revision
}

func New(deps Dependencies) *Scanner {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.ScanContext == nil {
		deps.ScanContext = context.Background()
	}
	if deps.Wait == nil {
		deps.Wait = &sync.WaitGroup{}
	}
	if deps.ScannerDBMu == nil {
		deps.ScannerDBMu = &sync.Mutex{}
	}
	if deps.CurrentMusicDirectory == nil {
		deps.CurrentMusicDirectory = func() sql.NullString { return sql.NullString{} }
	}
	if deps.AppleLookupsEnabled == nil {
		deps.AppleLookupsEnabled = func() bool { return true }
	}
	if deps.InvalidateCommittedTrack == nil {
		deps.InvalidateCommittedTrack = func(int64) {}
	}
	if deps.StaticDir == nil {
		deps.StaticDir = func() string { return "" }
	}
	if deps.LibraryDirs == nil {
		deps.LibraryDirs = func() []string { return nil }
	}
	if deps.LookupsChanged == nil {
		deps.LookupsChanged = func() {}
	}
	if deps.LookupSettings == nil {
		deps.LookupSettings = func() LookupSettings { return LookupSettings{} }
	}
	s := &Scanner{
		Dependencies:     deps,
		launcher:         scanner.Launcher{Wait: deps.Wait, Logger: deps.Logger, Finished: deps.ScanFinished},
		tx:               scanner.TxRunner{DB: deps.DB, Mu: deps.ScannerDBMu, Queries: deps.Queries},
		mountPoints:      scanner.MountPoints,
		lookupRetryDelay: lookupRetryDelay,
	}
	s.launcher.Context = func() context.Context { return s.ScanContext }
	s.lookups = &lookups{ctx: s.launcher.Context, wait: deps.Wait, run: s.runLookups}
	return s
}
