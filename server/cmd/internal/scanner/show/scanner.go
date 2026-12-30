package show

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/logger"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/tmdb"
)

type Dependencies struct {
	Now                   func() time.Time
	DB                    *sql.DB
	Queries               *database.Queries
	Logger                logger.LoggerInterface
	Ffprobe               ffprobe.FfprobeInterface
	Tmdb                  tmdb.TmdbInterface
	ScanContext           context.Context
	Wait                  *sync.WaitGroup
	ScannerDBMu           *sync.Mutex
	CurrentShowsDirectory func() sql.NullString
	// InvalidateCommittedShowFile runs under the scanner mutex after a file's
	// rows commit, with the episode ids it backs (and backed before a relink).
	InvalidateCommittedShowFile func(fileID int64, episodeIDs []int64, sameFile bool)
	ScanFinished                func(scoped bool)
}

const (
	scanWorkers      = 2
	reasonRejected   = "The file could not be read or its name does not identify a season and episode. Existing records are preserved."
	reasonEnrichment = "TMDB metadata could not be applied. The local entry is usable and the next scan retries it."
	reasonUnmatched  = "TMDB returned no matching show. Rename the folder or wait for a later scan; repeated misses back off."
	reasonStopped    = "TMDB enrichment stopped after provider failures. Pending shows will retry on a later scan."
	// Both leave the local season, episodes and files as they are.
	reasonSeasonUnlisted   = "TMDB does not list this season under this number. Its episodes are matched by the titles in their file names, and the season is asked for again on later scans."
	reasonEpisodeUnmatched = "TMDB has no episode that this file's title or number identifies. The local entry is usable; a file name carrying TMDB's title for the episode is matched on the next scan, and repeated misses back off. An admin can pick the episode with Fix Match on the show page."

	seasonPlaceholderNameFormat  = "Season %d"
	episodePlaceholderNameFormat = "Episode %d"
)

var errStaleCatalogRow = errors.New("show catalog row changed during the scan")

type Scanner struct {
	Dependencies
	launcher    scanner.Launcher
	tx          scanner.TxRunner
	mountPoints func() ([]string, error)
	outstanding scanner.Outstanding
	statusMu    sync.RWMutex
	status      Status
	revision    scanner.Revision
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
	if deps.CurrentShowsDirectory == nil {
		deps.CurrentShowsDirectory = func() sql.NullString { return sql.NullString{} }
	}
	if deps.InvalidateCommittedShowFile == nil {
		deps.InvalidateCommittedShowFile = func(int64, []int64, bool) {}
	}
	s := &Scanner{
		Dependencies: deps,
		launcher:     scanner.Launcher{Wait: deps.Wait, Logger: deps.Logger, Finished: deps.ScanFinished},
		tx:           scanner.TxRunner{DB: deps.DB, Mu: deps.ScannerDBMu, Queries: deps.Queries},
		mountPoints:  scanner.MountPoints,
	}
	s.launcher.Context = func() context.Context { return s.ScanContext }
	return s
}

func (s *Scanner) Start() scanner.StartResult {
	return s.launcher.Start(s.CurrentShowsDirectory, nil, s.beginReport, s.runShowScan)
}

func (s *Scanner) StartChanges(changes scanner.Changes) scanner.StartResult {
	return s.launcher.Start(s.CurrentShowsDirectory, &changes, s.beginReport, s.runShowScan)
}

func (s *Scanner) runShowScan(directory string, changes *scanner.Changes) {
	report := newScanReport(s.Status())
	ctx := s.ScanContext
	stopProgressLog := scanner.StartProgressLog(s.Logger, scanner.ProgressLogInterval, func() {
		status := s.Status()
		s.Logger.Info("show scan progress", "run", status.RunID, "phase", status.Phase, "processed", status.Processed, "total", status.Total, "enriched", status.Enriched)
	})
	defer func() {
		stopProgressLog()
		contextErr := ctx.Err()
		if contextErr != nil {
			// Warn, not Info: an interrupted run leaves jobs undispatched, so whole
			// shows can be missing with no other sign, and Warn is flushed to
			// disk on shutdown.
			s.Logger.Warn("show library scan interrupted", "phase", report.status.Phase, "processed", report.status.Processed, "total", report.status.Total, "error", contextErr)
		}
		report.Finish(&report.status.Progress, contextErr != nil)
		s.outstanding.Keep(&report.Report)
		s.publish(report)
		now := *report.status.FinishedAt
		s.Logger.Info("show scan finished", "run", report.status.RunID, "state", report.status.State, "elapsed", now.Sub(*report.status.StartedAt), "processed", report.status.Processed, "total", report.status.Total, "imported", report.status.Imported, "updated", report.status.Updated, "unchanged", report.status.Unchanged, "failed", report.status.Failed, "deferred", report.status.Deferred, "deleted", report.status.Deleted, "episodes", report.status.Episodes, "enriched", report.status.Enriched, "enrichment_failed", report.status.EnrichmentFailed, "enrichment_unmatched", report.status.EnrichmentUnmatched, "pending_enrichment", report.status.PendingEnrichment)
	}()
	// Runs first, so the finalizer above publishes the run as failed.
	defer scanner.RecoverPanic(s.Logger, "show scan", func() {
		report.status.State = scanner.StateFailed
		report.Issue("", report.status.Phase, scanner.ReasonInternalError)
	})
	fail := func(err error, reason string) {
		contextErr := ctx.Err()
		if contextErr != nil {
			return
		}
		s.Logger.Error("show scan failed", "phase", report.status.Phase, "error", err)
		report.status.State = scanner.StateFailed
		report.Issue("", report.status.Phase, reason)
	}

	root, err := filepath.Abs(directory)
	if err != nil {
		fail(err, scanner.ReasonLibraryUnavailable)
		return
	}
	s.Logger.Info("show scan phase", "run", report.status.RunID, "phase", scanner.PhaseDiscovery, "directory", root)

	paths := changes.Resolve(root)
	s.outstanding.Carry(&report.Report, changes, paths)
	index, catalog, err := s.loadScanIndex(ctx, changes, paths)
	if err != nil {
		fail(err, "Unable to read the TV catalog.")
		return
	}
	scan := newShowScanContext(index)
	scan.changes = changes
	report.scan = scan

	reconciliation, err := scanner.NewReconciliation(ctx, root, catalog)
	if err != nil {
		fail(err, scanner.ReasonLibraryUnavailable)
		return
	}

	files := make([]scanner.ScanFile, 0)
	onError := func(path string, err error) {
		s.Logger.Warn("show walk error", "path", path, "error", err)
		report.Issue(path, scanner.PhaseDiscovery, scanner.ReasonDiscoveryEntry)
	}
	onFile := func(file scanner.ScanFile) error {
		file.Path = filepath.Clean(file.Path)
		reconciliation.MarkSeen(file.Path)
		if strings.HasPrefix(filepath.Base(file.Path), ".") {
			return nil
		}
		files = append(files, file)
		report.status.Total = len(files)
		if len(files)%scanner.DiscoveryPublishInterval == 0 {
			s.publish(report)
		}
		return nil
	}
	allowed := func(path string) bool { return AllowDirectory(root, path) }
	err = scanner.WalkRun(ctx, root, changes, paths, helpers.ValidVideoExtensions, onError, onFile, allowed)
	if err != nil {
		fail(err, "The library directory could not be read.")
		return
	}
	s.outstanding.Unread(&report.Report, changes, reconciliation.Seen)

	s.phase(report, scanner.PhaseLocal)
	s.applyMoves(ctx, scan, report, reconciliation, root, files)
	s.processLocal(ctx, scan, report, root, files)
	if ctx.Err() != nil {
		return
	}

	s.phase(report, scanner.PhaseCleanup)
	kept, err := reconciliation.Guard(ctx, s.tx, changes, s.mountPoints)
	if err != nil {
		fail(err, "Missing TV files could not be reconciled.")
		return
	}
	if kept.Files > 0 {
		s.Logger.Warn("show cleanup kept files that looked unmounted", "directory", root, "files", kept.Files, "mount_points", kept.MountPoints)
		report.Kept(kept)
	}
	err = s.cleanup(ctx, reconciliation, report)
	if err != nil {
		fail(err, "Missing TV files could not be reconciled.")
		return
	}
	if ctx.Err() != nil {
		return
	}

	s.phase(report, scanner.PhaseEnrichment)
	err = s.enrich(ctx, report)
	if err != nil {
		fail(err, "TV metadata could not be updated.")
		return
	}

	pending, err := s.Queries.CountShowRetries(ctx)
	if err != nil {
		fail(err, "Unable to read pending TV enrichment.")
		return
	}
	report.status.PendingEnrichment = int(pending)
	s.publish(report)
}

func (s *Scanner) loadScanIndex(ctx context.Context, changes *scanner.Changes, paths []string) (map[string]showScanEntry, []scanner.CatalogFile, error) {
	var rows []database.GetShowScanIndexRow
	var links []database.GetShowScanEpisodeLinksRow
	var err error
	if changes.Scoped() {
		rows, err = scanner.LoadUnder(ctx, paths, func(ctx context.Context, path, lower, upper string) ([]database.GetShowScanIndexUnderRow, error) {
			return s.Queries.GetShowScanIndexUnder(ctx, database.GetShowScanIndexUnderParams{Path: path, Lower: lower, Upper: upper})
		}, func(row database.GetShowScanIndexUnderRow) database.GetShowScanIndexRow {
			return database.GetShowScanIndexRow(row)
		})
		if err != nil {
			return nil, nil, err
		}
		links, err = scanner.LoadUnder(ctx, paths, func(ctx context.Context, path, lower, upper string) ([]database.GetShowScanEpisodeLinksUnderRow, error) {
			return s.Queries.GetShowScanEpisodeLinksUnder(ctx, database.GetShowScanEpisodeLinksUnderParams{Path: path, Lower: lower, Upper: upper})
		}, func(link database.GetShowScanEpisodeLinksUnderRow) database.GetShowScanEpisodeLinksRow {
			return database.GetShowScanEpisodeLinksRow(link)
		})
	} else {
		rows, err = s.Queries.GetShowScanIndex(ctx)
		if err != nil {
			return nil, nil, err
		}
		links, err = s.Queries.GetShowScanEpisodeLinks(ctx)
	}
	if err != nil {
		return nil, nil, err
	}
	index, catalog := showScanIndex(rows, links)
	return index, catalog, nil
}

func showScanIndex(rows []database.GetShowScanIndexRow, links []database.GetShowScanEpisodeLinksRow) (map[string]showScanEntry, []scanner.CatalogFile) {
	episodes := make(map[int64][]int64, len(rows))
	for _, link := range links {
		episodes[link.FileID] = append(episodes[link.FileID], link.EpisodeID)
	}
	index := make(map[string]showScanEntry, len(rows))
	catalog := make([]scanner.CatalogFile, 0, len(rows))
	for _, row := range rows {
		entry := showScanEntry{ID: row.ID, SeasonID: row.SeasonID, FilePath: row.FilePath, HasFingerprint: row.MtimeNs.Valid, Episodes: episodes[row.ID]}
		if entry.HasFingerprint {
			entry.FileFingerprint = scanner.StoredFingerprint(row.Size, row.MtimeNs, row.CtimeNs, row.Device, row.Inode)
		}
		index[filepath.Clean(row.FilePath)] = entry
		catalog = append(catalog, scanner.CatalogFile{ID: row.ID, Path: row.FilePath, Fingerprint: entry.FileFingerprint})
	}
	return index, catalog
}

type probeJob struct {
	file     scanner.ScanFile
	baseline showScanEntry
	changes  *scanner.Changes
}

type probeResult struct {
	job        probeJob
	local      localEpisodeFile
	inspection *scanner.FileInspection
	info       *ffprobe.FfprobeResult
	err        error
}

// prepareFile never touches the database. Parsing comes first so a malformed
// name never opens the file.
func (s *Scanner) prepareFile(ctx context.Context, root string, job probeJob) probeResult {
	result := probeResult{job: job}
	result.local, result.err = parseFile(root, job.file.Path)
	if result.err != nil {
		return result
	}
	var previous *scanner.FileFingerprint
	if job.baseline.HasFingerprint {
		previous = &job.baseline.FileFingerprint
	}
	result.inspection, result.err = scanner.InspectFileMetadata(ctx, job.file.Path, previous, s.Now, job.changes.QuietPeriod())
	if result.err != nil || result.inspection.Outcome != scanner.FileNeedsProcessing {
		return result
	}
	info, err := s.Ffprobe.GetMetadata(ctx, job.file.Path)
	if err != nil {
		result.err = err
		return result
	}
	if info == nil {
		result.err = errors.New("ffprobe returned no metadata")
		return result
	}
	result.err = result.inspection.Validate(ctx)
	if result.err == nil {
		result.info = info
	}
	return result
}

func (s *Scanner) processLocal(ctx context.Context, scan *showScanContext, report *scanReport, root string, files []scanner.ScanFile) {
	jobs := make([]probeJob, 0, len(files))
	for _, file := range files {
		jobs = append(jobs, probeJob{file: file, baseline: scan.index[file.Path], changes: scan.changes})
	}
	scanner.RunWorkers(ctx, scanWorkers, jobs, func() bool { return true },
		func(ctx context.Context, job probeJob) probeResult { return s.prepareFile(ctx, root, job) },
		func(job probeJob) {
			report.Activate(job.file.Path)
			s.publish(report)
		},
		func(result probeResult) {
			report.Deactivate(result.job.file.Path)
			contextErr := ctx.Err()
			if contextErr == nil {
				if result.err == nil && result.info != nil {
					result.err = s.persistFile(ctx, scan, result)
				}
				canceledDuringPersist := result.err != nil && ctx.Err() != nil
				if !canceledDuringPersist {
					s.recordLocal(report, scan, root, result)
				}
			}
			closeErr := result.inspection.Close()
			if closeErr != nil {
				s.Logger.Warn("close show inspection", "path", result.job.file.Path, "error", closeErr)
			}
			s.publish(report)
		})
}

func (s *Scanner) recordLocal(report *scanReport, scan *showScanContext, root string, result probeResult) {
	path := result.job.file.Path
	report.status.Processed++
	var deferral *scanner.FileDeferral
	deferred := errors.As(result.err, &deferral)
	if !deferred && result.err == nil && result.inspection.Outcome == scanner.FileDeferred {
		deferred = true
		deferral = &scanner.FileDeferral{Reason: result.inspection.Reason}
	}
	switch {
	case deferred:
		report.status.Deferred++
		var eligibleAt time.Time
		if result.inspection != nil {
			eligibleAt = result.inspection.EligibleAt
		}
		scan.changes.Deferred(root, path, eligibleAt)
		report.Issue(path, scanner.PhaseLocal, scan.changes.DeferredReason(scanner.ReasonFileDeferredNextScan))
		s.Logger.Debug("deferred show file", "path", path, "reason", deferral.Reason)
	case errors.Is(result.err, errStaleCatalogRow):
	case result.err != nil:
		report.status.Failed++
		report.Issue(path, scanner.PhaseLocal, reasonRejected)
		s.Logger.Warn("rejected show file", "path", path, "error", result.err)
	case result.inspection.Outcome == scanner.FileUnchanged:
		report.status.Unchanged++
		scan.touch(result.job.baseline.SeasonID, result.job.baseline.Episodes)
	case result.job.baseline.ID != 0:
		report.status.Updated++
	default:
		report.status.Imported++
	}
}

func (s *Scanner) persistFile(ctx context.Context, scan *showScanContext, result probeResult) error {
	local, file, baseline, inspection, info := result.local, result.job.file, result.job.baseline, result.inspection, result.info
	sameFile := baseline.HasFingerprint && baseline.SameContent(inspection.Fingerprint)
	var entry showScanEntry
	// evicted covers episodes the file backed before or after this commit: a
	// reader can refill the former's caches after a move re-keyed the file.
	var evicted []int64
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		current, err := q.GetShowFileByPath(ctx, file.Path)
		missing := errors.Is(err, sql.ErrNoRows)
		if err != nil && !missing {
			return err
		}
		if current.ID != baseline.ID || current.FilePath != baseline.FilePath {
			return errStaleCatalogRow
		}
		show, err := q.UpsertLocalShow(ctx, database.UpsertLocalShowParams{DirectoryPath: local.showPath, LocalName: local.title, PremiereYear: helpers.NullInt64(int64(local.year)), Name: local.title})
		if err != nil {
			return err
		}
		season, err := q.UpsertLocalShowSeason(ctx, database.UpsertLocalShowSeasonParams{ShowID: show.ID, SeasonNumber: int64(local.season), Name: fmt.Sprintf(seasonPlaceholderNameFormat, local.season)})
		if err != nil {
			return err
		}
		if current.ID != 0 && current.SeasonID != season.ID {
			return errors.New("file season ownership changed")
		}
		seconds, _ := helpers.ParseDurationSeconds(info.Format.Duration)
		duration := helpers.NullFloat64(seconds)
		stored, err := q.UpsertShowFile(ctx, database.UpsertShowFileParams{SeasonID: season.ID, FilePath: file.Path, FileName: filepath.Base(file.Path), Size: inspection.Fingerprint.Size, Container: file.Ext, MimeType: helpers.VideoMimeTypes[file.Ext], Duration: duration})
		if err != nil {
			return err
		}
		id := stored.ID
		count, err := scanner.ReplaceStreams(ctx, q, id, info.Streams, &showStreamTables)
		if err != nil {
			return err
		}
		if count == 0 {
			return errors.New("no accepted video stream")
		}
		err = scanner.ReplaceChapters(ctx, q, id, info.Chapters, &showStreamTables)
		if err != nil {
			return err
		}
		former, err := q.GetShowFileEpisodeIDs(ctx, id)
		if err != nil {
			return err
		}
		err = q.DeleteShowFileLinks(ctx, id)
		if err != nil {
			return err
		}
		linked := make([]int64, 0, len(local.episodes))
		// A confirmed TMDB match survives a technical change: a new mtime says
		// nothing about which entity the file is, and re-queueing would rewrite
		// every descriptive row.
		for order, number := range local.episodes {
			name := fmt.Sprintf(episodePlaceholderNameFormat, number)
			ep, err := q.UpsertLocalShowEpisode(ctx, database.UpsertLocalShowEpisodeParams{SeasonID: season.ID, EpisodeNumber: int64(number), Name: name})
			if err != nil {
				return err
			}
			err = q.LinkShowEpisodeFile(ctx, database.LinkShowEpisodeFileParams{EpisodeID: ep.ID, FileID: id, SeasonID: season.ID, EpisodeOrder: int64(order)})
			if err != nil {
				return err
			}
			linked = append(linked, ep.ID)
		}
		if !show.TmdbID.Valid {
			err = q.MarkShowRetry(ctx, show.ID)
			if err != nil {
				return err
			}
		}
		if !season.TmdbID.Valid {
			err = q.MarkShowSeasonRetry(ctx, season.ID)
			if err != nil {
				return err
			}
		}
		err = q.PruneShowSeasonEpisodes(ctx, season.ID)
		if err != nil {
			return err
		}
		f := inspection.Fingerprint
		err = q.UpsertShowFingerprint(ctx, database.UpsertShowFingerprintParams{FileID: id, MtimeNs: f.MtimeNS, CtimeNs: f.CtimeNS, Device: f.Device, Inode: f.Inode})
		if err != nil {
			return err
		}
		entry = showScanEntry{FileFingerprint: f, ID: id, SeasonID: season.ID, FilePath: file.Path, HasFingerprint: true, Episodes: linked}
		evicted = slices.Concat(former, linked)
		slices.Sort(evicted)
		evicted = slices.Compact(evicted)
		err = refreshEpisodeNames(ctx, q, evicted, linked, former)
		if err != nil {
			return err
		}
		return inspection.Validate(ctx)
	}, func() {
		// Evicting before commit lets a concurrent reader republish the
		// pre-rescan file before the new rows land.
		s.InvalidateCommittedShowFile(entry.ID, evicted, sameFile)
	})
	if err != nil {
		return err
	}
	scan.index[file.Path] = entry
	scan.touch(entry.SeasonID, entry.Episodes)
	return nil
}

// Re-read only the affected episodes after the file and its links have changed.
// A rename to a placeholder alone keeps the previous local name. When a copy
// disappears, only the remaining files can name the episode. An episode the
// file already backed (kept) and that keeps its name was only reprocessed:
// nothing new identifies it, so its miss backoff stays.
func refreshEpisodeNames(ctx context.Context, q *database.Queries, affected, linked, kept []int64) error {
	for _, id := range affected {
		copies, err := q.GetShowEpisodeCopies(ctx, id)
		if err != nil {
			return err
		}
		if len(copies) == 0 || copies[0].TmdbID.Valid {
			continue
		}
		stillLinked := slices.Contains(linked, id)
		title := firstCopyTitle(copies)
		name := localEpisodeName(copies[0].EpisodeNumber, title)
		rename := name != copies[0].Name && (title != "" || !stillLinked)
		if rename {
			err = q.NameUnmatchedShowEpisode(ctx, database.NameUnmatchedShowEpisodeParams{Name: name, ID: id})
			if err != nil {
				return err
			}
		}
		if !stillLinked && !rename {
			continue
		}
		if !rename && slices.Contains(kept, id) {
			err = q.EnsureShowEpisodeRetry(ctx, id)
		} else {
			err = q.MarkShowEpisodeRetry(ctx, id)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func firstCopyTitle(copies []database.GetShowEpisodeCopiesRow) string {
	for _, copy := range copies {
		title := episodeFileTitle(copy.FileName, copy.FileEpisodes, copy.EpisodeOrder)
		if title != "" {
			return title
		}
	}
	return ""
}

func (s *Scanner) cleanup(ctx context.Context, r *scanner.Reconciliation, report *scanReport) error {
	deleted, err := r.DeleteUnseen(ctx, func(file scanner.CatalogFile) (bool, error) {
		return s.deleteMissing(ctx, r, file)
	})
	report.status.Deleted += deleted
	return err
}

func (s *Scanner) deleteMissing(ctx context.Context, r *scanner.Reconciliation, file scanner.CatalogFile) (bool, error) {
	// The delete cascades the episode links, so read the ids the caches key on
	// first and evict only once the deletion is durable.
	var episodeIDs []int64
	return r.WhileMissing(ctx, s.tx, file, func(q *database.Queries) (bool, error) {
		linked, err := q.GetShowFileEpisodeIDs(ctx, file.ID)
		if err != nil {
			return false, err
		}
		episodeIDs = linked
		seasonID, err := q.DeleteMissingShowFile(ctx, database.DeleteMissingShowFileParams{ID: file.ID, FilePath: file.Path})
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		err = q.PruneShowSeasonEpisodes(ctx, seasonID)
		if err != nil {
			return false, err
		}
		err = refreshEpisodeNames(ctx, q, episodeIDs, nil, nil)
		if err != nil {
			return false, err
		}
		showID, err := q.PruneShowSeason(ctx, seasonID)
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		err = q.PruneShow(ctx, showID)
		if err != nil {
			return false, err
		}
		return true, nil
	}, func() {
		s.InvalidateCommittedShowFile(file.ID, episodeIDs, false)
	})
}
