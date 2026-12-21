package music

import (
	"igloo/cmd/internal/scanner"
)

// Mirrors docs/openapi.json. Discovery and processing are interleaved, so Total
// grows during the local phase.
type Status struct {
	scanner.Progress
	scanner.Counts
	Lookups LookupStatus `json:"lookups"`
}

// Owned by the scan goroutine; syncCounts copies the provider tallies from the
// scan context before every publish.
type scanReport struct {
	scanner.Report
	status Status
	scan   *musicScanContext
}

func newScanReport(status Status) *scanReport {
	return &scanReport{Report: scanner.NewReport(), status: status}
}

func (r *scanReport) syncCounts() {
	if r.scan == nil {
		return
	}
	r.status.Enriched = r.scan.enrichmentCounts[musicStatusMatched]
	r.status.EnrichmentFailed = r.scan.enrichmentCounts[musicStatusFailed]
	r.status.EnrichmentUnmatched = r.scan.enrichmentCounts[musicStatusUnmatched]
}

func (r *scanReport) tracksLinked() int {
	if r.scan == nil {
		return 0
	}
	return r.scan.tracksLinked
}

func (s *Scanner) Status() Status {
	s.statusMu.RLock()
	defer s.statusMu.RUnlock()
	result := s.status
	result.Progress = result.Progress.Clone()
	result.Lookups = s.lookupStatus
	result.Lookups.State = s.lookups.state()
	if result.Lookups.Stage != nil {
		stage := *result.Lookups.Stage
		result.Lookups.Stage = &stage
	}
	return result
}

func (s *Scanner) beginReport(scope scanner.ScanScope) {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	s.status = Status{Progress: scanner.BeginProgress(scanner.PhaseLocal, scope)}
	s.revision.Stamp(&s.status.Progress, s.status.Counts, 0)
}

func (s *Scanner) publish(report *scanReport) {
	report.syncCounts()
	report.Publish(&report.status.Progress)
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	s.status = report.status
	s.revision.Stamp(&s.status.Progress, s.status.Counts, report.tracksLinked()+report.Moves())
}

func (s *Scanner) phase(report *scanReport, phase scanner.ScanPhase) {
	if report.status.Phase != phase {
		s.Logger.Info("music scan phase", "run", report.status.RunID, "phase", phase)
	}
	report.status.Phase = phase
	s.publish(report)
}
