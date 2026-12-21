package scanner

import (
	"crypto/rand"
	"igloo/cmd/internal/logger"
	"maps"
	"path/filepath"
	"slices"
	"time"
)

// ScanState and ScanPhase mirror the enums in docs/openapi.json.
type ScanState string

const (
	StateIdle                ScanState = "idle"
	StateRunning             ScanState = "running"
	StateCompleted           ScanState = "completed"
	StateCompletedWithIssues ScanState = "completed-with-issues"
	StateCanceled            ScanState = "canceled"
	StateFailed              ScanState = "failed"
)

type ScanPhase string

const (
	PhaseIdle       ScanPhase = "idle"
	PhaseDiscovery  ScanPhase = "discovery"
	PhaseLocal      ScanPhase = "local"
	PhaseRetryWait  ScanPhase = "retry-wait"
	PhaseCleanup    ScanPhase = "cleanup"
	PhaseEnrichment ScanPhase = "enrichment"
)

type ScanScope string

const (
	ScopeLibrary ScanScope = "library"
	ScopeChanges ScanScope = "changes"
)

// Issue texts shared by scanners are user-facing: no directory paths or raw
// errors. ReasonFileDeferredNextScan must stay in step with FileQuietPeriod.
const (
	ReasonDiscoveryEntry       = "A library entry could not be inspected. Existing records are preserved."
	ReasonLibraryUnavailable   = "The library directory is unavailable."
	ReasonDiscoveryInterrupted = "Library discovery was interrupted; missing files were not removed."
	ReasonCleanupUnsafe        = "Cleanup stopped because the library could not be safely checked."
	ReasonFileDeferredNextScan = "The file is still changing or has not been quiet for 60 seconds. It is retried on the next scan."
	ReasonFileDeferredWatched  = "The file is still changing. The library watcher retries it once it is quiet."
	ReasonCleanupSkippedEmpty  = "The library looked empty, so nothing was removed. If its files are really gone, run a library scan."
	ReasonCleanupKeptUnmounted = "This disk or share was not mounted, so its missing files were kept. If they are really gone, run a library scan."
	ReasonInternalError        = "The scan stopped on an internal error; the server log has the details."
)

const MaxPublishedIssues = 100

// Progress contains no directory paths or raw errors.
type Progress struct {
	RunID           string     `json:"run_id"`
	State           ScanState  `json:"state"`
	Phase           ScanPhase  `json:"phase"`
	Scope           ScanScope  `json:"scope"`
	StartedAt       *time.Time `json:"started_at"`
	UpdatedAt       *time.Time `json:"updated_at"`
	FinishedAt      *time.Time `json:"finished_at"`
	ActiveFiles     []string   `json:"active_files"`
	IssueCount      int        `json:"issue_count"`
	Issues          []Issue    `json:"issues"`
	CatalogRevision int64      `json:"catalog_revision"`
}

type Counts struct {
	Total               int `json:"total"`
	Processed           int `json:"processed"`
	Imported            int `json:"imported"`
	Updated             int `json:"updated"`
	Unchanged           int `json:"unchanged"`
	Failed              int `json:"failed"`
	Deferred            int `json:"deferred"`
	Deleted             int `json:"deleted"`
	EnrichmentTotal     int `json:"enrichment_total"`
	EnrichmentProcessed int `json:"enrichment_processed"`
	Enriched            int `json:"enriched"`
	EnrichmentFailed    int `json:"enrichment_failed"`
	EnrichmentUnmatched int `json:"enrichment_unmatched"`
}

// Revision counts the catalog changes a scanner made across its runs, so a
// client that compares it sees a change even from runs it never saw. Each
// scanner keeps one beside its status, under the same lock.
type Revision struct {
	total   int64
	run     string
	counted int
}

// Stamp counts what progress's run changed since its last stamp. The sum of
// counts and additionalChanges must never shrink within a run: a change that
// lowers a counter (a match taken back out of Enriched) must add as much back
// through additionalChanges, or later changes are not counted.
func (r *Revision) Stamp(progress *Progress, counts Counts, additionalChanges int) {
	if progress.RunID != r.run {
		r.run, r.counted = progress.RunID, 0
	}
	changed := counts.Imported + counts.Updated + counts.Deleted + counts.Enriched + additionalChanges
	if changed > r.counted {
		r.total += int64(changed - r.counted)
		r.counted = changed
	}
	progress.CatalogRevision = r.total
}

func (r *Revision) Add(progress *Progress, n int) {
	r.total += int64(n)
	progress.CatalogRevision = r.total
}

type Issue struct {
	Filename string    `json:"filename"`
	Phase    ScanPhase `json:"phase"`
	Reason   string    `json:"reason"`
}

func BeginProgress(phase ScanPhase, scope ScanScope) Progress {
	now := time.Now().UTC()
	return Progress{RunID: rand.Text(), State: StateRunning, Phase: phase, Scope: scope, StartedAt: &now, UpdatedAt: &now}
}

// Clone shares nothing with p. A zero value reports idle.
func (p Progress) Clone() Progress {
	if p.StartedAt != nil {
		value := *p.StartedAt
		p.StartedAt = &value
	}
	if p.UpdatedAt != nil {
		value := *p.UpdatedAt
		p.UpdatedAt = &value
	}
	if p.FinishedAt != nil {
		value := *p.FinishedAt
		p.FinishedAt = &value
	}
	p.ActiveFiles = append([]string{}, p.ActiveFiles...)
	p.Issues = append([]Issue{}, p.Issues...)
	if p.State == "" {
		p.State, p.Phase, p.Scope = StateIdle, PhaseIdle, ScopeLibrary
	}
	return p
}

// Owned by the scan goroutine; only Publish's snapshot crosses goroutines.
type Report struct {
	issues map[string]Issue
	active map[string]bool
	// issueVersion changes whenever a mutation can change the published Issues;
	// Publish rebuilds the sorted, truncated slice only then, staying off an
	// O(n log n) sort per file when most files raise an issue (every file
	// deferred after a recursive chmod).
	issueVersion    uint64
	publishedIssues uint64
	publishedLast   string
	moves           int
	// carried: issues an earlier run left that this run lists after its own;
	// see Outstanding.
	carried      map[string]Issue
	carriedOrder []string
	carriedDirty bool
}

// A move leaves content alone so no counter shows it, but the catalog
// changed: the revision counts it.
func (r *Report) Moves() int {
	return r.moves
}

func NewReport() Report {
	return Report{issues: make(map[string]Issue), active: make(map[string]bool), carried: make(map[string]Issue)}
}

func (r *Report) Kept(kept Kept) {
	if kept.Files == 0 {
		return
	}
	if len(kept.MountPoints) == 0 {
		r.Issue("", PhaseCleanup, kept.Reason)
		return
	}
	for _, point := range kept.MountPoints {
		r.Issue(point, PhaseCleanup, kept.Reason)
	}
}

func (r *Report) Issue(path string, phase ScanPhase, reason string) {
	key := string(phase) + ":" + path
	filename := ""
	if path != "" {
		filename = filepath.Base(path)
	}
	entry := Issue{Filename: filename, Phase: phase, Reason: reason}
	r.dropCarried(key)
	existing, ok := r.issues[key]
	if ok && existing == entry {
		return
	}
	r.issues[key] = entry
	r.markIssueChanged(key)
}

func (r *Report) DropIssue(path string, phase ScanPhase) {
	key := string(phase) + ":" + path
	r.dropCarried(key)
	_, ok := r.issues[key]
	if !ok {
		return
	}
	delete(r.issues, key)
	r.markIssueChanged(key)
}

func (r *Report) carry(key string, issue Issue) {
	r.carried[key] = issue
	r.carriedDirty = true
	r.issueVersion++
}

func (r *Report) dropCarried(key string) {
	_, carried := r.carried[key]
	if !carried {
		return
	}
	delete(r.carried, key)
	r.carriedDirty = true
	r.issueVersion++
}

// markIssueChanged skips the change when the published slice is full of the
// run's own issues and key sorts after its last: the published slice would be
// the same.
func (r *Report) markIssueChanged(key string) {
	beyondPublished := r.publishedLast != "" && key > r.publishedLast
	if beyondPublished {
		return
	}
	r.issueVersion++
}

func (r *Report) Activate(path string) {
	r.active[path] = true
}

func (r *Report) Deactivate(path string) {
	delete(r.active, path)
}

func (r *Report) Publish(progress *Progress) {
	now := time.Now().UTC()
	progress.UpdatedAt = &now
	progress.ActiveFiles = make([]string, 0, len(r.active))
	for path := range r.active {
		progress.ActiveFiles = append(progress.ActiveFiles, filepath.Base(path))
	}
	slices.Sort(progress.ActiveFiles)
	progress.IssueCount = len(r.issues) + len(r.carried)
	if r.issueVersion == r.publishedIssues {
		return
	}
	keys := slices.AppendSeq(make([]string, 0, len(r.issues)), maps.Keys(r.issues))
	slices.Sort(keys)
	limit := min(MaxPublishedIssues, len(keys))
	progress.Issues = make([]Issue, 0, limit)
	for _, key := range keys[:limit] {
		progress.Issues = append(progress.Issues, r.issues[key])
	}
	r.publishedIssues = r.issueVersion
	r.publishedLast = ""
	if limit == MaxPublishedIssues {
		r.publishedLast = keys[limit-1]
		return
	}
	if r.carriedDirty {
		r.carriedOrder = slices.AppendSeq(make([]string, 0, len(r.carried)), maps.Keys(r.carried))
		slices.Sort(r.carriedOrder)
		r.carriedDirty = false
	}
	for _, key := range r.carriedOrder[:min(MaxPublishedIssues-limit, len(r.carriedOrder))] {
		progress.Issues = append(progress.Issues, r.carried[key])
	}
}

// Finish: cancellation wins, an earlier failure stays, and issues the run only
// carried describe an earlier run so do not count.
func (r *Report) Finish(progress *Progress, canceled bool) {
	if canceled {
		progress.State = StateCanceled
	}
	if progress.State == StateRunning {
		progress.State = StateCompleted
		own := len(r.issues) > 0
		if own {
			progress.State = StateCompletedWithIssues
		}
	}
	r.active = make(map[string]bool)
	now := time.Now().UTC()
	progress.FinishedAt = &now
}

const ProgressLogInterval = 10 * time.Second

func StartProgressLog(log logger.LoggerInterface, interval time.Duration, report func()) func() {
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		defer RecoverPanic(log, "scan progress log", nil)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				report()
			}
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}
