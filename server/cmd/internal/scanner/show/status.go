package show

import (
	"igloo/cmd/internal/scanner"
)

// Local counts are physical files; enrichment counts are entities (shows,
// seasons, episodes), so they do not add up to the file totals.
type Status struct {
	scanner.Progress
	scanner.Counts
	Episodes          int `json:"episodes"`
	PendingEnrichment int `json:"pending_enrichment"`
}

type showScanEntry struct {
	scanner.FileFingerprint
	ID             int64
	SeasonID       int64
	FilePath       string
	HasFingerprint bool
	Episodes       []int64
}

type showScanContext struct {
	changes  *scanner.Changes
	index    map[string]showScanEntry
	seasons  map[int64]bool
	episodes map[int64]bool
}

func newShowScanContext(index map[string]showScanEntry) *showScanContext {
	return &showScanContext{index: index, seasons: make(map[int64]bool), episodes: make(map[int64]bool)}
}

func (scan *showScanContext) touch(seasonID int64, episodes []int64) {
	scan.seasons[seasonID] = true
	for _, episode := range episodes {
		scan.episodes[episode] = true
	}
}

// scanReport is owned by the scan goroutine; syncCounts copies the episode
// totals from the scan context before every publish.
type scanReport struct {
	scanner.Report
	status Status
	scan   *showScanContext
}

func newScanReport(status Status) *scanReport {
	return &scanReport{Report: scanner.NewReport(), status: status}
}

func (r *scanReport) syncCounts() {
	if r.scan == nil {
		return
	}
	r.status.Episodes = len(r.scan.episodes)
}

func (s *Scanner) Status() Status {
	s.statusMu.RLock()
	defer s.statusMu.RUnlock()
	result := s.status
	result.Progress = result.Progress.Clone()
	return result
}

func (s *Scanner) beginReport(scope scanner.ScanScope) {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	s.status = Status{Progress: scanner.BeginProgress(scanner.PhaseDiscovery, scope)}
	s.revision.Stamp(&s.status.Progress, s.status.Counts, 0)
}

func (s *Scanner) publish(report *scanReport) {
	report.syncCounts()
	report.Publish(&report.status.Progress)
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	s.status = report.status
	s.revision.Stamp(&s.status.Progress, s.status.Counts, report.Moves())
}

func (s *Scanner) phase(report *scanReport, phase scanner.ScanPhase) {
	if report.status.Phase != phase {
		s.Logger.Info("show scan phase", "run", report.status.RunID, "phase", phase)
	}
	report.status.Phase = phase
	s.publish(report)
}
