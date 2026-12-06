package movie

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/tmdbmatch"
	"igloo/cmd/internal/tmdb"
)

type movieScanEntry struct {
	scanner.FileFingerprint
	ID             int64
	FilePath       string
	TmdbID         sql.NullInt64
	PendingRetry   bool
	RetryAttempts  int64
	LastAttemptAt  sql.NullInt64
	HasFingerprint bool
}

func (e movieScanEntry) pendingEnrichment() bool {
	return e.PendingRetry || !e.TmdbID.Valid
}

func (e movieScanEntry) enrichmentEligible(now time.Time) bool {
	return e.pendingEnrichment() && scanner.MissBackoffElapsed(e.RetryAttempts, e.LastAttemptAt, now)
}

type movieScanContext struct {
	changes  *scanner.Changes
	enriched int
	pending  int
	// movieIndex is written only after a successful commit, never inside a
	// transaction, so it is shared (not copied) across per-movie transactions.
	movieIndex map[string]movieScanEntry
	// genreIDs is written inside the per-movie transaction, so the clone overlay
	// isolates it until commit to avoid caching ids from a rolled-back one.
	genreIDs scanner.ScanCache[string, int64]
	// artistIDs: a person credited in many movies is upserted once per scan.
	// Same overlay isolation as genreIDs; artist rows are never deleted, so
	// cached ids stay valid.
	artistIDs scanner.ScanCache[int64, int64]
}

func newMovieScanContext(movieIndex map[string]movieScanEntry) *movieScanContext {
	if movieIndex == nil {
		movieIndex = make(map[string]movieScanEntry)
	}

	// Takes ownership of movieIndex: its keys are already cleaned and the
	// caller drops its reference.
	scan := &movieScanContext{
		movieIndex: movieIndex,
		genreIDs:   scanner.NewScanCache[string, int64](),
		artistIDs:  scanner.NewScanCache[int64, int64](),
	}
	for _, entry := range movieIndex {
		if entry.pendingEnrichment() {
			scan.pending++
		}
	}
	return scan
}

func (scan *movieScanContext) setEntry(path string, entry movieScanEntry) {
	scan.deleteEntry(path)
	if entry.pendingEnrichment() {
		scan.pending++
	}
	scan.movieIndex[path] = entry
}

func (scan *movieScanContext) deleteEntry(path string) {
	previous, exists := scan.movieIndex[path]
	if exists && previous.pendingEnrichment() {
		scan.pending--
	}
	delete(scan.movieIndex, path)
}

func (scan *movieScanContext) clone() *movieScanContext {
	return &movieScanContext{
		movieIndex: scan.movieIndex, // shared; never written inside the transaction
		genreIDs:   scan.genreIDs.Overlay(),
		artistIDs:  scan.artistIDs.Overlay(),
	}
}

func (scan *movieScanContext) mergeFrom(other *movieScanContext) {
	scan.genreIDs.MergeFrom(other.genreIDs)
	scan.artistIDs.MergeFrom(other.artistIDs)
}

type localMovie struct {
	baseline   movieScanEntry
	inspection *scanner.FileInspection
	params     database.UpsertMovieParams
	streams    []ffprobe.Stream
	chapters   []ffprobe.Chapter
}

type enrichedMovie struct {
	baseline   movieScanEntry
	inspection *scanner.FileInspection
	tmdbMovie  *tmdb.TmdbMovie
}

func (s *Scanner) resolveLocalMovie(ctx context.Context, file scanner.ScanFile, baseline movieScanEntry) (*localMovie, error) {
	titleYear := movieTitleYear(file.Path)
	info, err := s.Ffprobe.GetMetadata(ctx, file.Path)
	if err != nil {
		return nil, fmt.Errorf("ffprobe failed (required): %w", err)
	}

	durationSec, _ := helpers.ParseDurationSeconds(info.Format.Duration)
	params := database.UpsertMovieParams{
		Title:     titleYear.Title,
		Year:      helpers.NullInt64(int64(titleYear.Year)),
		FilePath:  file.Path,
		FileName:  filepath.Base(file.Path),
		Size:      file.Size,
		Container: file.Ext,
		MimeType:  helpers.VideoMimeTypes[file.Ext],
		Duration:  helpers.NullFloat64(durationSec),
		RunTime:   helpers.NullInt64(int64(math.Round(durationSec / 60))),
	}

	return &localMovie{
		baseline: baseline,
		params:   params,
		streams:  info.Streams,
		chapters: info.Chapters,
	}, nil
}

func movieTitleYear(path string) helpers.TitleYear {
	titleYear, err := helpers.TitleAndYearFromFileName(filepath.Base(path))
	if err != nil {
		baseName := filepath.Base(path)
		ext := filepath.Ext(baseName)
		titleYear = helpers.TitleYear{
			Title: strings.TrimSuffix(baseName, ext),
			Year:  0,
		}
	}

	return titleYear
}

func (s *Scanner) lookupTmdbMovie(ctx context.Context, path, searchTitle string, year int, identity sql.NullInt64) (*tmdb.TmdbMovie, error) {
	if s.Tmdb == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, scanner.TmdbLookupTimeout)
	defer cancel()
	movie := &tmdb.TmdbMovie{TmdbID: int(identity.Int64)}
	if !identity.Valid {
		interpretations := []tmdbmatch.Interpretation{{Title: searchTitle, Year: year}}
		fullTitle := ambiguousFullTitle(path, year)
		if fullTitle != "" {
			interpretations = append(interpretations, tmdbmatch.Interpretation{Title: fullTitle})
		}
		var candidates tmdbmatch.Candidates
		var searchErr error
		for _, interpretation := range interpretations {
			contextErr := ctx.Err()
			if contextErr != nil {
				return nil, contextErr
			}
			results, err := s.Tmdb.SearchMoviesByTitleAndYear(ctx, interpretation.Title, interpretation.Year)
			contextErr = ctx.Err()
			if contextErr != nil {
				return nil, contextErr
			}
			if err != nil {
				if !errors.Is(err, tmdb.ErrNoMoviesFound) {
					authentication, _ := tmdb.ProviderFailure(err)
					if authentication {
						return nil, err
					}
					s.Logger.Warn("TMDB movie search failed", "path", path, "error", err)
					searchErr = err
				}
				continue
			}
			for _, target := range interpretations {
				candidates.Add(tmdbmatch.Rank(results, target.Title, target.Year))
			}
		}
		best := candidates.Best()
		if best == nil {
			return nil, searchErr
		}
		movie = best.Movie
	}
	contextErr := ctx.Err()
	if contextErr != nil {
		return nil, contextErr
	}
	err := s.Tmdb.GetTmdbMovieByID(ctx, movie)
	contextErr = ctx.Err()
	if contextErr != nil {
		return nil, contextErr
	}
	if err != nil {
		return nil, err
	}
	return movie, nil
}

var parenthesizedYear = regexp.MustCompile(`\(\s*[0-9]{4}\s*\)`)

func ambiguousFullTitle(path string, year int) string {
	if year == 0 || parenthesizedYear.MatchString(filepath.Base(path)) {
		return ""
	}
	base := filepath.Base(path)
	full := tmdbmatch.NormalizeTitleForSearch(strings.TrimSuffix(base, filepath.Ext(base)))
	count := 0
	for token := range strings.FieldsSeq(full) {
		number, err := strconv.Atoi(token)
		if err == nil && len(token) == 4 && helpers.IsReasonableYear(number) {
			count++
		}
	}
	if count == 1 {
		return full
	}
	return ""
}
