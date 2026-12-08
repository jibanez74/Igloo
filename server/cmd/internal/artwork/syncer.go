// Package artwork keeps a copy of the library's artwork in the static
// directory while the download_images setting is on, and points each image
// column at its copy once the copy is saved, so the API serves it in place of
// the provider's image. Turning the setting off points the columns back at
// the provider and deletes the copies.
package artwork

import (
	"context"
	"database/sql"
	"net/http"
	"sync"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/logger"
	"igloo/cmd/internal/scanner"
)

const (
	pageSize            = 500
	downloadWorkers     = 4
	applyBatchSize      = 50
	failureRetryAfter   = 24 * time.Hour
	progressLogInterval = 10 * time.Second
	// Only a full pass finds the copies of deleted rows, copies under an old name
	// and copies deleted by hand.
	fullPassInterval = 24 * time.Hour
)

type Dependencies struct {
	DB      *sql.DB
	Queries *database.Queries
	Logger  logger.LoggerInterface
	// Must be the shared scanner write mutex; New's private default is for tests.
	ScannerDBMu      *sync.Mutex
	Context          context.Context
	Wait             *sync.WaitGroup
	Enabled          func() bool
	StaticDir        func() string
	LibraryDirs      func() []string
	TmdbImageBaseURL func() string
	HTTPClient       *http.Client
	Now              func() time.Time
}

type Syncer struct {
	queries          *database.Queries
	logger           logger.LoggerInterface
	tx               scanner.TxRunner
	ctx              context.Context
	wait             *sync.WaitGroup
	enabled          func() bool
	staticDir        func() string
	libraryDirs      func() []string
	tmdbImageBaseURL func() string
	client           *http.Client
	now              func() time.Time

	mu          sync.Mutex
	running     bool
	pending     bool
	pendingFull bool

	// Only the pass goroutine reads and writes these.
	failures     map[string]time.Time
	lastFullPass time.Time
	// A pass of changes reads no copy it does not list, so it checks these to tell
	// an unmounted static directory from one it can download into.
	copyDirs map[string]bool
	// Nothing can make copies while the setting stays off, so passes after scans
	// skip the cleanup until the setting or directory changes.
	cleanedDir       string
	reportedOverlaps string
}

func New(deps Dependencies) *Syncer {
	if deps.ScannerDBMu == nil {
		deps.ScannerDBMu = &sync.Mutex{}
	}
	if deps.Context == nil {
		deps.Context = context.Background()
	}
	if deps.Wait == nil {
		deps.Wait = &sync.WaitGroup{}
	}
	if deps.Enabled == nil {
		deps.Enabled = func() bool { return false }
	}
	if deps.StaticDir == nil {
		deps.StaticDir = func() string { return "" }
	}
	if deps.LibraryDirs == nil {
		deps.LibraryDirs = func() []string { return nil }
	}
	if deps.TmdbImageBaseURL == nil {
		deps.TmdbImageBaseURL = func() string { return helpers.TMDB_IMAGE_BASE_URL }
	}
	if deps.HTTPClient == nil {
		deps.HTTPClient = &http.Client{Timeout: helpers.PROVIDER_HTTP_TIMEOUT}
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}

	return &Syncer{
		queries:          deps.Queries,
		logger:           deps.Logger,
		tx:               scanner.TxRunner{DB: deps.DB, Mu: deps.ScannerDBMu, Queries: deps.Queries},
		ctx:              deps.Context,
		wait:             deps.Wait,
		enabled:          deps.Enabled,
		staticDir:        deps.StaticDir,
		libraryDirs:      deps.LibraryDirs,
		tmdbImageBaseURL: deps.TmdbImageBaseURL,
		client:           deps.HTTPClient,
		now:              deps.Now,
		failures:         make(map[string]time.Time),
		copyDirs:         make(map[string]bool),
	}
}

// Request asks for a full pass. Requests made while a pass runs share one pass
// after it, full if any asked for full.
func (s *Syncer) Request() {
	s.request(true)
}

func (s *Syncer) RequestChanges() {
	s.request(false)
}

func (s *Syncer) request(full bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.running {
		s.pending = true
		s.pendingFull = s.pendingFull || full
		return
	}

	shuttingDown := s.ctx.Err() != nil
	if shuttingDown {
		return
	}

	s.running = true
	s.wait.Go(func() { s.loop(full) })
}

func (s *Syncer) loop(full bool) {
	for {
		s.pass(s.ctx, full)

		s.mu.Lock()
		again := s.pending && s.ctx.Err() == nil
		full = s.pendingFull
		s.pending = false
		s.pendingFull = false
		if !again {
			s.running = false
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
	}
}
