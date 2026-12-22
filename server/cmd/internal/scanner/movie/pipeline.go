package movie

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/scanner"
)

const (
	// Raising scanWorkers needs a TMDB rate limiter first.
	scanWorkers         = 2
	slowOperation       = 5 * time.Second
	deferredRetryWindow = 120 * time.Second
	maxDeferredRetries  = 2
)

const (
	// Movie retries a deferred file within the run, unlike
	// scanner.ReasonFileDeferredNextScan.
	reasonDeferredInRun = "The file is still changing or has not been quiet for 60 seconds. It remains deferred until a later attempt."
	reasonFailed        = "Unable to inspect, probe, or save this movie. Any previous record was preserved."
	reasonEnrichment    = "Descriptions could not be updated. Local movie data remains available; enrichment will retry later."
	reasonUnmatched     = "TMDB returned no matching movie. You can use Identify or retry on a later scan."
	reasonStopped       = "TMDB enrichment stopped after provider failures. Pending movies will retry on a later scan."
)

type fileState uint8

const (
	fileUnprocessed fileState = iota
	fileDeferred
	fileFailed
	fileUnchanged
	fileImported
)

type localFile struct {
	file     scanner.ScanFile
	state    fileState
	eligible time.Time
	retries  int
}

type probeJob struct {
	index    int
	file     scanner.ScanFile
	baseline movieScanEntry
	changes  *scanner.Changes
}

type probeResult struct {
	job        probeJob
	inspection *scanner.FileInspection
	resolved   *localMovie
	err        error
}

// Defer logSlow with time.Now() so the start is captured at the defer.
func (s *Scanner) logSlow(message string, started time.Time, args ...any) {
	elapsed := time.Since(started)
	if elapsed >= slowOperation {
		s.Logger.Info(message, append(args, "elapsed", elapsed)...)
	}
}

func (s *Scanner) closeInspection(inspection *scanner.FileInspection, path string) {
	err := inspection.Close()
	if err != nil {
		s.Logger.Warn("close movie inspection", "path", path, "error", err)
	}
}

// prepareFile never touches the database, so a worker never waits behind the
// coordinator's transaction.
func (s *Scanner) prepareFile(ctx context.Context, job probeJob) probeResult {
	defer s.logSlow("slow movie inspection/probe", time.Now(), "path", job.file.Path)
	result := probeResult{job: job}
	var previous *scanner.FileFingerprint
	if job.baseline.HasFingerprint {
		previous = &job.baseline.FileFingerprint
	}
	result.inspection, result.err = scanner.InspectFileMetadata(ctx, job.file.Path, previous, s.Now, job.changes.QuietPeriod())
	if result.err != nil || result.inspection.Outcome != scanner.FileNeedsProcessing {
		return result
	}
	job.file.Size = result.inspection.Fingerprint.Size
	result.resolved, result.err = s.resolveLocalMovie(ctx, job.file, job.baseline)
	validationErr := result.inspection.Validate(ctx)
	if validationErr != nil {
		result.err = validationErr
	}
	if result.err == nil {
		result.resolved.inspection = result.inspection
	}
	return result
}

func (s *Scanner) runMovieScan(directory string, changes *scanner.Changes) {
	report := newScanReport(s.Status())
	ctx := s.ScanContext
	stopProgressLog := scanner.StartProgressLog(s.Logger, scanner.ProgressLogInterval, func() {
		status := s.Status()
		s.Logger.Info("movie scan progress", "run", status.RunID, "phase", status.Phase, "processed", status.Processed, "total", status.Total, "enriched", status.Enriched)
	})
	defer func() {
		stopProgressLog()
		contextErr := ctx.Err()
		if contextErr != nil {
			// Warn, not Info: an interrupted run leaves jobs undispatched, so whole
			// movies can be missing with no other sign, and Warn is flushed to
			// disk on shutdown.
			s.Logger.Warn("movie scan interrupted", "phase", report.status.Phase, "processed", report.status.Processed, "total", report.status.Total, "error", contextErr)
		}
		report.Finish(&report.status.Progress, contextErr != nil)
		s.outstanding.Keep(&report.Report)
		s.publish(report)
		now := *report.status.FinishedAt
		s.Logger.Info("movie scan finished", "run", report.status.RunID, "state", report.status.State, "elapsed", now.Sub(*report.status.StartedAt), "processed", report.status.Processed, "total", report.status.Total, "imported", report.status.Imported, "updated", report.status.Updated, "unchanged", report.status.Unchanged, "failed", report.status.Failed, "deferred", report.status.Deferred, "deleted", report.status.Deleted, "enriched", report.status.Enriched, "pending", report.status.PendingEnrichment)
	}()
	// Runs first, so the finalizer above publishes the run as failed.
	defer scanner.RecoverPanic(s.Logger, "movie scan", func() {
		report.status.State = scanner.StateFailed
		report.Issue("", report.status.Phase, scanner.ReasonInternalError)
	})
	fail := func(err error, reason string) {
		contextErr := ctx.Err()
		if contextErr != nil {
			return
		}
		s.Logger.Error("movie scan failed", "phase", report.status.Phase, "error", err)
		report.status.State = scanner.StateFailed
		report.Issue("", report.status.Phase, reason)
	}
	s.Logger.Info("movie scan phase", "run", report.status.RunID, "phase", scanner.PhaseDiscovery, "directory", directory)
	paths := changes.Resolve(directory)
	s.outstanding.Carry(&report.Report, changes, paths)
	index, catalog, err := s.loadMovieScanIndex(ctx, changes, paths)
	if err != nil {
		fail(err, "Unable to read the movie catalog.")
		return
	}
	scan := newMovieScanContext(index)
	scan.changes = changes
	if changes.Scoped() {
		pending, err := s.Queries.CountMoviesPendingEnrichment(ctx)
		if err != nil {
			fail(err, "Unable to read the movie catalog.")
			return
		}
		scan.pending = int(pending)
	}
	report.scan = scan
	reconciliation, err := scanner.NewReconciliation(ctx, directory, catalog)
	if err != nil {
		fail(err, scanner.ReasonLibraryUnavailable)
		return
	}
	files := make([]localFile, 0)
	onError := func(path string, err error) {
		s.Logger.Warn("movie discovery failed", "path", path, "error", err)
		report.Issue(path, scanner.PhaseDiscovery, scanner.ReasonDiscoveryEntry)
	}
	onFile := func(file scanner.ScanFile) error {
		file.Path = filepath.Clean(file.Path)
		// Before the skip: a trailer left behind still shows the library is
		// mounted, so a catch-up may remove its film.
		reconciliation.MarkSeen(file.Path)
		extra := isExtra(directory, file.Path)
		if extra {
			return nil
		}
		files = append(files, localFile{file: file})
		report.status.Total = len(files)
		if len(files)%scanner.DiscoveryPublishInterval == 0 {
			s.publish(report)
		}
		return nil
	}
	allowed := func(path string) bool { return AllowDirectory(directory, path) }
	err = scanner.WalkRun(ctx, directory, changes, paths, helpers.ValidVideoExtensions, onError, onFile, allowed)
	if err != nil {
		fail(err, scanner.ReasonDiscoveryInterrupted)
		return
	}
	s.outstanding.Unread(&report.Report, changes, reconciliation.Seen)
	s.phase(report, scanner.PhaseLocal)
	s.applyMoves(ctx, scan, report, reconciliation, files)
	indexes := make([]int, len(files))
	for i := range files {
		indexes[i] = i
	}
	s.processLocal(ctx, scan, report, files, indexes, time.Time{})
	contextErr := ctx.Err()
	if contextErr != nil {
		return
	}
	// A watcher run hands its deferred files back instead of holding the
	// launcher through the retry window; the watcher retries them.
	handsBack := changes.HandsBackDeferred()
	if !handsBack {
		s.retryDeferred(ctx, scan, report, files)
	} else {
		for _, file := range files {
			if file.state == fileDeferred {
				changes.Deferred(directory, file.file.Path, file.eligible)
			}
		}
	}
	contextErr = ctx.Err()
	if contextErr != nil {
		return
	}
	s.phase(report, scanner.PhaseCleanup)
	kept, err := reconciliation.Guard(ctx, s.tx, changes, s.mountPoints)
	if err != nil {
		fail(err, scanner.ReasonCleanupUnsafe)
		return
	}
	if kept.Files > 0 {
		s.Logger.Warn("movie cleanup kept files that looked unmounted", "directory", directory, "files", kept.Files, "mount_points", kept.MountPoints)
		report.Kept(kept)
	}
	report.status.Deleted, err = s.cleanupMissingMovie(ctx, scan, reconciliation)
	if err != nil {
		fail(err, scanner.ReasonCleanupUnsafe)
		return
	}
	s.phase(report, scanner.PhaseEnrichment)
	s.enrichMovies(ctx, scan, report, files)
}

func (s *Scanner) processLocal(ctx context.Context, scan *movieScanContext, report *scanReport, files []localFile, indexes []int, dispatchBefore time.Time) {
	jobs := make([]probeJob, 0, len(indexes))
	for _, index := range indexes {
		file := files[index].file
		jobs = append(jobs, probeJob{index: index, file: file, baseline: scan.movieIndex[file.Path], changes: scan.changes})
	}
	withinWindow := func() bool {
		return dispatchBefore.IsZero() || !s.Now().After(dispatchBefore)
	}
	scanner.RunWorkers(ctx, scanWorkers, jobs, withinWindow, s.prepareFile,
		func(job probeJob) {
			if files[job.index].state == fileDeferred {
				files[job.index].retries++
			}
			report.Activate(job.file.Path)
			s.publish(report)
		},
		func(result probeResult) {
			report.Deactivate(result.job.file.Path)
			contextErr := ctx.Err()
			if contextErr == nil {
				if result.err == nil && result.resolved != nil {
					result.err = s.persistLocalMovie(ctx, scan, result.resolved)
				}
				canceledDuringPersist := result.err != nil && ctx.Err() != nil
				if !canceledDuringPersist {
					s.recordLocal(report, &files[result.job.index], result)
				}
			}
			s.closeInspection(result.inspection, result.job.file.Path)
			s.publish(report)
		})
}

func (s *Scanner) recordLocal(report *scanReport, file *localFile, result probeResult) {
	if file.state == fileUnprocessed {
		report.status.Processed++
	}
	if file.state == fileDeferred {
		report.status.Deferred--
	}
	report.DropIssue(file.file.Path, scanner.PhaseLocal)
	var deferred *scanner.FileDeferral
	isDeferred := errors.As(result.err, &deferred)
	switch {
	case isDeferred:
		file.state, file.eligible = fileDeferred, time.Time{}
	case result.err != nil:
		file.state = fileFailed
		report.status.Failed++
		report.Issue(file.file.Path, scanner.PhaseLocal, reasonFailed)
		s.Logger.Warn("failed to process movie", "path", file.file.Path, "error", result.err)
	case result.inspection.Outcome == scanner.FileDeferred:
		file.state, file.eligible = fileDeferred, result.inspection.EligibleAt
	case result.inspection.Outcome == scanner.FileUnchanged:
		file.state = fileUnchanged
		report.status.Unchanged++
	default:
		file.state = fileImported
		if result.job.baseline.ID == 0 {
			report.status.Imported++
		} else {
			report.status.Updated++
		}
	}
	if file.state == fileDeferred {
		report.status.Deferred++
		if file.eligible.IsZero() {
			file.eligible = s.Now().Add(result.job.changes.QuietPeriod())
		}
		report.Issue(file.file.Path, scanner.PhaseLocal, result.job.changes.DeferredReason(reasonDeferredInRun))
		s.Logger.Info("deferred movie", "path", file.file.Path, "eligible_at", file.eligible)
	}
}

func (s *Scanner) retryDeferred(ctx context.Context, scan *movieScanContext, report *scanReport, files []localFile) {
	deadline := s.Now().Add(deferredRetryWindow)
	for {
		contextErr := ctx.Err()
		if contextErr != nil {
			return
		}
		var earliest time.Time
		for _, file := range files {
			retryable := file.state == fileDeferred && file.retries < maxDeferredRetries && !file.eligible.After(deadline)
			if retryable && (earliest.IsZero() || file.eligible.Before(earliest)) {
				earliest = file.eligible
			}
		}
		if earliest.IsZero() || s.Now().After(deadline) {
			return
		}
		delay := earliest.Sub(s.Now())
		if delay > 0 {
			s.phase(report, scanner.PhaseRetryWait)
			err := s.waitForRetry(ctx, delay)
			if err != nil {
				return
			}
		}
		indexes := make([]int, 0)
		now := s.Now()
		for i := range files {
			file := &files[i]
			retryable := file.state == fileDeferred && file.retries < maxDeferredRetries && !file.eligible.After(now)
			if retryable {
				indexes = append(indexes, i)
			}
		}
		s.phase(report, scanner.PhaseLocal)
		s.processLocal(ctx, scan, report, files, indexes, deadline)
	}
}
