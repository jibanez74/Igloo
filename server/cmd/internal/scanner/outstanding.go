package scanner

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Outstanding keeps the file issues a scanner's last run left: a run of
// changes looks only at the watcher's paths, so without it a library scan's
// failed and deferred files would vanish from status while still failing.
// Runs are sequential, so it needs no lock.
type Outstanding struct {
	issues map[string]Issue
}

// carriedPhases stay true until a run looks at their path again. Discovery
// issues are excluded (a fixed directory is not among the next run's paths),
// and so are enrichment issues (a run may settle them without naming the key).
var carriedPhases = map[ScanPhase]bool{PhaseLocal: true, PhaseCleanup: true}

// Carry lists in a run of changes' report the last run's issues at paths
// outside the run's; those at or beneath its paths are its to raise or settle,
// unless unreadable (see Unread). A whole-library walk carries nothing.
// Carried issues do not make the state completed-with-issues.
func (o *Outstanding) Carry(report *Report, changes *Changes, paths []string) {
	scoped := changes.Scoped()
	if !scoped {
		return
	}
	changed := make(map[string]bool, len(paths))
	for _, path := range paths {
		changed[path] = true
	}
	for key, issue := range o.issues {
		path, stays := lasting(key)
		if !stays {
			continue
		}
		lookedAt := covered(changed, path)
		if lookedAt {
			continue
		}
		report.carry(key, issue)
	}
}

// Unread carries back, after the walk, issues at or beneath paths the run
// could not read, for files it did not see that still exist. One gone since,
// as a broken symlink's, is the cleanup's to remove.
func (o *Outstanding) Unread(report *Report, changes *Changes, seen func(path string) bool) {
	scoped := changes.Scoped()
	if !scoped {
		return
	}
	unread := make(map[string]bool)
	for key := range report.issues {
		phase, path, _ := strings.Cut(key, ":")
		discovery := ScanPhase(phase) == PhaseDiscovery && path != ""
		if discovery {
			unread[path] = true
		}
	}
	if len(unread) == 0 {
		return
	}
	for key, issue := range o.issues {
		path, stays := lasting(key)
		_, own := report.issues[key]
		_, carried := report.carried[key]
		if !stays || own || carried {
			continue
		}
		beneath := covered(unread, path)
		if !beneath || seen(path) {
			continue
		}
		_, err := os.Stat(path)
		gone := errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
		if !gone {
			report.carry(key, issue)
		}
	}
}

func lasting(key string) (string, bool) {
	phase, path, _ := strings.Cut(key, ":")
	return path, path != "" && carriedPhases[ScanPhase(phase)]
}

func covered(changed map[string]bool, path string) bool {
	for {
		if changed[path] {
			return true
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
}

func (o *Outstanding) Keep(report *Report) {
	o.issues = make(map[string]Issue, len(report.issues)+len(report.carried))
	maps.Copy(o.issues, report.carried)
	maps.Copy(o.issues, report.issues)
}
