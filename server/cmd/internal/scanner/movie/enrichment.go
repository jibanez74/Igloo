package movie

import (
	"context"
	"errors"
	"sort"
	"time"

	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/tmdbmatch"
	"igloo/cmd/internal/tmdb"
)

type enrichmentJob struct {
	file     scanner.ScanFile
	baseline movieScanEntry
	changes  *scanner.Changes
}

type enrichmentResult struct {
	job         enrichmentJob
	resolved    *enrichedMovie
	inspection  *scanner.FileInspection
	err         error
	providerErr error
}

// prepareEnrichment never touches the database; the persisting transaction
// re-checks the catalog identity it was given.
func (s *Scanner) prepareEnrichment(ctx context.Context, job enrichmentJob) enrichmentResult {
	defer s.logSlow("slow movie enrichment", time.Now(), "path", job.file.Path)
	result := enrichmentResult{job: job}
	result.inspection, result.err = scanner.InspectFileMetadata(ctx, job.file.Path, nil, s.Now, job.changes.QuietPeriod())
	if result.err != nil {
		return result
	}
	changed := result.inspection.Outcome == scanner.FileDeferred || result.inspection.Fingerprint != job.baseline.FileFingerprint
	if changed {
		result.err = &scanner.FileDeferral{Reason: scanner.FileChanged}
		return result
	}
	searchTitle, year := tmdbSearchTitle(job.file.Path)
	// An extension-only name has nothing to search for: record a miss rather
	// than query TMDB with an empty title.
	var details *tmdb.TmdbMovie
	var err error
	searchable := searchTitle != "" || job.baseline.TmdbID.Valid
	if searchable {
		details, err = s.lookupTmdbMovie(ctx, job.file.Path, searchTitle, year, job.baseline.TmdbID)
	}
	result.err, result.providerErr = err, err
	if err == nil {
		result.resolved = &enrichedMovie{baseline: job.baseline, inspection: result.inspection, tmdbMovie: details}
	}
	return result
}

func tmdbSearchTitle(path string) (string, int) {
	titleYear := movieTitleYear(path)
	searchTitle := tmdbmatch.NormalizeTitleForSearch(titleYear.Title)
	if searchTitle == "" {
		searchTitle = titleYear.Title
	}
	return searchTitle, titleYear.Year
}

func (s *Scanner) enrichMovies(ctx context.Context, scan *movieScanContext, report *scanReport, files []localFile) {
	now := s.Now()
	candidates := make([]enrichmentJob, 0)
	for _, file := range files {
		if file.state != fileImported && file.state != fileUnchanged {
			continue
		}
		entry := scan.movieIndex[file.file.Path]
		if entry.ID != 0 && entry.enrichmentEligible(now) {
			candidates = append(candidates, enrichmentJob{file: file.file, baseline: entry, changes: scan.changes})
		}
	}
	// Publish the total only once a provider exists, or the run shows a
	// progress bar stuck at 0/N.
	if s.Tmdb == nil {
		return
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].file.Path < candidates[j].file.Path })
	report.status.EnrichmentTotal = len(candidates)
	s.publish(report)
	breaker := &scanner.ProviderBreaker{Classify: tmdb.ProviderFailure}
	scanner.RunWorkers(ctx, scanWorkers, candidates, func() bool { return !breaker.Stopped }, s.prepareEnrichment,
		func(job enrichmentJob) {
			report.Activate(job.file.Path)
			s.publish(report)
		},
		func(result enrichmentResult) {
			report.Deactivate(result.job.file.Path)
			contextErr := ctx.Err()
			if contextErr == nil {
				report.status.EnrichmentProcessed++
				breaker.Observe(result.providerErr)
				if breaker.Stopped {
					report.Issue("", scanner.PhaseEnrichment, reasonStopped)
				}
				outcome := enrichmentSkipped
				if result.err == nil {
					outcome, result.err = s.persistEnrichment(ctx, scan, result.resolved)
				}
				canceledDuringPersist := result.err != nil && ctx.Err() != nil
				if !canceledDuringPersist {
					s.recordEnrichment(report, result, outcome)
				}
			}
			s.closeInspection(result.inspection, result.job.file.Path)
			s.publish(report)
		})
}

// A deferral (file changed or still in its quiet period) leaves the movie
// pending for a later scan: not a failure, no issue raised.
func (s *Scanner) recordEnrichment(report *scanReport, result enrichmentResult, outcome enrichmentOutcome) {
	var deferred *scanner.FileDeferral
	isDeferred := errors.As(result.err, &deferred)
	switch {
	case isDeferred:
		s.Logger.Debug("deferred movie enrichment", "path", result.job.file.Path, "reason", deferred.Reason)
	case result.err != nil:
		report.status.EnrichmentFailed++
		report.Issue(result.job.file.Path, scanner.PhaseEnrichment, reasonEnrichment)
		s.Logger.Warn("movie enrichment failed", "path", result.job.file.Path, "error", result.err)
	case outcome == enrichmentUnmatched:
		report.status.EnrichmentUnmatched++
		report.Issue(result.job.file.Path, scanner.PhaseEnrichment, reasonUnmatched)
	}
}
