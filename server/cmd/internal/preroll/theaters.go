package preroll

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"igloo/cmd/internal/logger"
	"igloo/cmd/internal/tmdb"
)

const (
	theatersSuccessTTL     = 3 * time.Hour
	theatersFailureTTL     = 10 * time.Minute
	theatersRefreshTimeout = 20 * time.Second
	theatersConcurrency    = 4
)

type TheaterSource interface {
	GetMoviesInTheaters(ctx context.Context) ([]*tmdb.TmdbMovie, error)
	GetTmdbMovieByID(ctx context.Context, movie *tmdb.TmdbMovie) error
}

type TheatersPool struct {
	source TheaterSource
	logger logger.LoggerInterface
	now    func() time.Time

	mu         sync.Mutex
	trailers   []Trailer
	expiresAt  time.Time
	refreshing chan struct{}
}

func NewTheatersPool(source TheaterSource, log logger.LoggerInterface) *TheatersPool {
	return &TheatersPool{source: source, logger: log, now: time.Now}
}

// A refresh runs detached, on its own timeout, so it caches even when the
// triggering request stops waiting; that caller gets the stale list.
func (p *TheatersPool) Trailers(ctx context.Context) []Trailer {
	if p == nil || p.source == nil {
		return nil
	}

	p.mu.Lock()
	fresh := p.now().Before(p.expiresAt)
	if fresh {
		cached := cloneTrailers(p.trailers)
		p.mu.Unlock()
		return cached
	}
	stale := cloneTrailers(p.trailers)
	done := p.refreshing
	if done == nil {
		done = make(chan struct{})
		p.refreshing = done
		go p.refresh(done)
	}
	p.mu.Unlock()

	select {
	case <-done:
		p.mu.Lock()
		resolved := cloneTrailers(p.trailers)
		p.mu.Unlock()
		return resolved
	case <-ctx.Done():
		return stale
	}
}

func (p *TheatersPool) Reset() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.trailers = nil
	p.expiresAt = time.Time{}
	p.mu.Unlock()
}

func (p *TheatersPool) refresh(done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), theatersRefreshTimeout)
	defer cancel()

	trailers, err := p.resolve(ctx)

	p.mu.Lock()
	ttl := theatersSuccessTTL
	if err != nil {
		p.logger.Warn("failed to resolve in-theaters trailers", "error", err)
		ttl = theatersFailureTTL
	} else {
		p.trailers = trailers
		if len(trailers) == 0 {
			ttl = theatersFailureTTL
		}
	}
	p.expiresAt = p.now().Add(ttl)
	p.refreshing = nil
	close(done)
	p.mu.Unlock()
}

func (p *TheatersPool) resolve(ctx context.Context) ([]Trailer, error) {
	movies, err := p.source.GetMoviesInTheaters(ctx)
	if err != nil {
		return nil, err
	}

	results := make([]*Trailer, len(movies))
	lookupErrs := make([]error, len(movies))
	asked := 0
	permits := make(chan struct{}, theatersConcurrency)
	var wait sync.WaitGroup
	for index, listed := range movies {
		if listed == nil || listed.TmdbID == 0 {
			continue
		}
		asked++
		permits <- struct{}{}
		wait.Go(func() {
			defer func() { <-permits }()
			results[index], lookupErrs[index] = p.resolveMovie(ctx, listed.TmdbID, listed.Title)
		})
	}
	wait.Wait()

	trailers := make([]Trailer, 0, len(movies))
	for _, trailer := range results {
		if trailer != nil {
			trailers = append(trailers, *trailer)
		}
	}
	if len(trailers) > 0 {
		return trailers, nil
	}
	ctxErr := ctx.Err()
	if ctxErr != nil {
		return nil, ctxErr
	}
	// The list may come from TMDB's cache during an outage. Finding nothing
	// because every lookup failed must not replace the trailers found before.
	failed := slices.DeleteFunc(lookupErrs, func(err error) bool { return err == nil })
	if asked > 0 && len(failed) == asked {
		return nil, failed[0]
	}
	return trailers, nil
}

func (p *TheatersPool) resolveMovie(ctx context.Context, tmdbID int, listedTitle string) (*Trailer, error) {
	movie := tmdb.TmdbMovie{TmdbID: tmdbID}
	err := p.source.GetTmdbMovieByID(ctx, &movie)
	if err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			p.logger.Debug("in-theaters trailer lookup failed", "tmdb_id", tmdbID, "error", err)
		}
		return nil, err
	}

	key, found := BestYouTubeTrailerKey(movie.Videos.Results)
	if !found {
		return nil, nil
	}
	title := strings.TrimSpace(movie.Title)
	if title == "" {
		title = listedTitle
	}
	return &Trailer{
		Title:      title,
		YouTubeKey: key,
		Source:     SourceTheaters,
		TmdbID:     int64(tmdbID),
	}, nil
}

func BestYouTubeTrailerKey(videos []tmdb.TmdbVideoResult) (string, bool) {
	bestKey := ""
	bestScore := 0
	for _, video := range videos {
		isYouTube := strings.EqualFold(video.Site, "YouTube") && video.Key != ""
		if !isYouTube {
			continue
		}
		score := 0
		switch strings.ToLower(video.Type) {
		case "trailer":
			score = 4
		case "teaser":
			score = 2
		default:
			continue
		}
		if video.Official {
			score++
		}
		if score > bestScore {
			bestScore = score
			bestKey = video.Key
		}
	}
	return bestKey, bestKey != ""
}

func cloneTrailers(trailers []Trailer) []Trailer {
	if len(trailers) == 0 {
		return nil
	}
	cloned := make([]Trailer, len(trailers))
	copy(cloned, trailers)
	return cloned
}
