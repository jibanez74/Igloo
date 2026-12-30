package movie

import (
	"context"
	"database/sql"
	"sync"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/logger"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/tmdb"
)

// DB, Queries, Logger and Ffprobe are required. Tmdb is optional: without it
// movies are indexed from filenames alone. New defaults the rest.
type Dependencies struct {
	Now         func() time.Time
	DB          *sql.DB
	Queries     *database.Queries
	Logger      logger.LoggerInterface
	Ffprobe     ffprobe.FfprobeInterface
	Tmdb        tmdb.TmdbInterface
	ScanContext context.Context
	Wait        *sync.WaitGroup
	// Must be the shared scanner write mutex; New's private default is for tests.
	ScannerDBMu                 *sync.Mutex
	CurrentMoviesDirectory      func() sql.NullString
	InvalidateCommittedMovie    func(movieID int64, sameFile bool)
	InvalidateDeletedWatchRooms func(roomIDs []int64)
	// The movie of these rooms has another file under its path now.
	StopWatchRooms func(roomIDs []int64)
	// ScanFinished runs when each run ends, to download the artwork it
	// brought; scoped marks a run of watcher-detected changes.
	ScanFinished func(scoped bool)
}

type Scanner struct {
	Dependencies
	waitForRetry func(context.Context, time.Duration) error
	launcher     scanner.Launcher
	tx           scanner.TxRunner
	mountPoints  func() ([]string, error)
	outstanding  scanner.Outstanding
	statusMu     sync.RWMutex
	status       Status
	revision     scanner.Revision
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
	if deps.CurrentMoviesDirectory == nil {
		deps.CurrentMoviesDirectory = func() sql.NullString { return sql.NullString{} }
	}
	if deps.InvalidateCommittedMovie == nil {
		deps.InvalidateCommittedMovie = func(int64, bool) {}
	}
	if deps.StopWatchRooms == nil {
		deps.StopWatchRooms = func([]int64) {}
	}
	if deps.InvalidateDeletedWatchRooms == nil {
		deps.InvalidateDeletedWatchRooms = func([]int64) {}
	}
	s := &Scanner{
		Dependencies: deps,
		waitForRetry: helpers.SleepContext,
		launcher:     scanner.Launcher{Wait: deps.Wait, Logger: deps.Logger, Finished: deps.ScanFinished},
		tx:           scanner.TxRunner{DB: deps.DB, Mu: deps.ScannerDBMu, Queries: deps.Queries},
		mountPoints:  scanner.MountPoints,
	}
	s.launcher.Context = func() context.Context { return s.ScanContext }
	return s
}
