package scanner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"igloo/cmd/internal/database"
)

type CatalogFile struct {
	ID          int64
	Path        string
	Fingerprint FileFingerprint
}

// Call MarkSeen before processing and ConfirmMissing right before commit.
type Reconciliation struct {
	root       string
	identity   os.FileInfo
	candidates []CatalogFile
	seen       map[string]bool
	stat       func(string) (os.FileInfo, error)
	names      func(string) ([]string, error)
	moves      map[moveKey][]int
	moved      map[int64]bool
}

func NewReconciliation(ctx context.Context, directory string, files []CatalogFile) (*Reconciliation, error) {
	root, err := filepath.Abs(directory)
	if err != nil {
		return nil, err
	}
	identity, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	r := &Reconciliation{root: root, identity: identity, seen: make(map[string]bool), stat: os.Stat, names: readDirNames, moved: make(map[int64]bool)}
	err = r.ValidateRoot(ctx)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		path, err := filepath.Abs(file.Path)
		if err != nil {
			return nil, err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return nil, err
		}
		contained := relative != "." && !escapesRoot(relative)
		if contained {
			r.candidates = append(r.candidates, file)
		}
	}
	return r, nil
}

type Kept struct {
	Files       int
	Reason      string
	MountPoints []string
}

// Guard: a catch-up (a whole-library walk the server started on its own)
// keeps files that look unmounted rather than deleted, since an unmounted
// filesystem leaves an empty readable mount point. It keeps every file when
// the walk found none, else the missing files beneath a recorded mount point
// that is not mounted now (a disk up late after a power cut). Mount points
// are recorded by path because device numbers change across boots. Other
// runs add the mount points they walked (a run of changes may have imported
// a disk's first files), so a disk still missing stays protected; an admin's
// scan deletes every missing file and replaces the record with what it walked.
func (r *Reconciliation) Guard(ctx context.Context, tx TxRunner, changes *Changes, mountPoints func() ([]string, error)) (Kept, error) {
	points, err := mountPoints()
	if err != nil {
		return Kept{}, err
	}
	resolved, err := filepath.EvalSymlinks(r.root)
	if err != nil {
		return Kept{}, err
	}
	mounted := MountPointsBeneath(points, resolved)
	recorded, err := tx.Queries.ListLibraryMountPoints(ctx, r.root)
	if err != nil {
		return Kept{}, err
	}
	walked := r.walked(mounted)
	record := append(slices.Clone(recorded), walked...)
	manual := changes == nil || changes.Manual
	if manual {
		record = walked
	}
	kept := Kept{}
	guarded := changes.Guarded()
	if guarded {
		kept = r.keep(recorded, mounted)
	}
	slices.Sort(record)
	record = slices.Compact(record)
	unchanged := slices.Equal(record, recorded)
	if unchanged {
		return kept, nil
	}
	err = tx.Run(ctx, func(q *database.Queries) error {
		err := q.DeleteLibraryMountPoints(ctx, r.root)
		if err != nil {
			return err
		}
		for _, point := range record {
			err = q.InsertLibraryMountPoint(ctx, database.InsertLibraryMountPointParams{Root: r.root, MountPoint: point})
			if err != nil {
				return err
			}
		}
		return nil
	}, nil)
	return kept, err
}

// walked returns the mount points the run walked through; mounts it never
// reaches (ZFS .zfs snapshots) stay out of the record.
func (r *Reconciliation) walked(points []string) []string {
	var relatives []string
	for path := range r.seen {
		relative, err := filepath.Rel(r.root, path)
		if err == nil {
			relatives = append(relatives, relative)
		}
	}
	var walked []string
	for _, point := range points {
		reached := point == "."
		for _, relative := range relatives {
			reached = reached || PathWithin(point, relative)
		}
		if reached {
			walked = append(walked, point)
		}
	}
	return walked
}

func (r *Reconciliation) keep(recorded, mounted []string) Kept {
	if len(r.candidates) == 0 {
		return Kept{}
	}
	if len(r.seen) == 0 {
		kept := Kept{Files: len(r.candidates), Reason: ReasonCleanupSkippedEmpty}
		r.candidates = nil
		return kept
	}
	var unmounted []string
	for _, point := range recorded {
		stillMounted := slices.Contains(mounted, point)
		if !stillMounted {
			unmounted = append(unmounted, point)
		}
	}
	if len(unmounted) == 0 {
		return Kept{}
	}
	kept := Kept{Reason: ReasonCleanupKeptUnmounted}
	held := make(map[string]bool)
	remaining := make([]CatalogFile, 0, len(r.candidates))
	for _, file := range r.candidates {
		point := r.mountPointOf(file, unmounted)
		seen := r.saw(file)
		if point == "" || seen || r.moved[file.ID] {
			remaining = append(remaining, file)
			continue
		}
		kept.Files++
		if !held[point] {
			held[point] = true
			kept.MountPoints = append(kept.MountPoints, filepath.Join(r.root, point))
		}
	}
	r.candidates = remaining
	return kept
}

func (r *Reconciliation) mountPointOf(file CatalogFile, points []string) string {
	absolute, err := filepath.Abs(file.Path)
	if err != nil {
		return ""
	}
	relative, err := filepath.Rel(r.root, absolute)
	if err != nil {
		return ""
	}
	for _, point := range points {
		beneath := point == "." || PathWithin(point, relative)
		if beneath {
			return point
		}
	}
	return ""
}

func (r *Reconciliation) MarkSeen(path string) {
	absolute, err := filepath.Abs(path)
	if err == nil {
		r.seen[absolute] = true
	}
}

func (r *Reconciliation) Seen(path string) bool {
	absolute, err := filepath.Abs(path)
	return err == nil && r.seen[absolute]
}

func (r *Reconciliation) saw(file CatalogFile) bool {
	absolute, err := filepath.Abs(file.Path)
	return err == nil && r.seen[absolute]
}

func (r *Reconciliation) Unseen() []CatalogFile {
	files := make([]CatalogFile, 0)
	for _, file := range r.candidates {
		seen := r.saw(file)
		if !seen && !r.moved[file.ID] {
			files = append(files, file)
		}
	}
	return files
}

func (r *Reconciliation) ValidateRoot(ctx context.Context) error {
	err := ctx.Err()
	if err != nil {
		return err
	}
	// O_DIRECTORY rejects a raced FIFO replacement without blocking.
	directory, err := os.OpenFile(r.root, os.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer directory.Close()
	info, err := directory.Stat()
	if err != nil {
		return err
	}
	same := info.IsDir() && os.SameFile(r.identity, info)
	if !same {
		return fmt.Errorf("library root changed: %s", r.root)
	}
	_, err = directory.Readdirnames(1)
	empty := errors.Is(err, io.EOF)
	if err != nil && !empty {
		return err
	}
	current, err := r.stat(r.root)
	if err != nil {
		return err
	}
	same = os.SameFile(r.identity, current)
	if !same {
		return fmt.Errorf("library root changed: %s", r.root)
	}
	return ctx.Err()
}

func (r *Reconciliation) ConfirmMissing(ctx context.Context, file CatalogFile) (bool, error) {
	err := r.ValidateRoot(ctx)
	if err != nil {
		return false, err
	}
	path, err := filepath.Abs(file.Path)
	if err != nil {
		return false, err
	}
	missing := r.Gone(path)
	err = r.ValidateRoot(ctx)
	return missing && err == nil, err
}

// Gone: path does not stat, or stats only through another spelling of a name
// (a case-only rename on a case-insensitive filesystem). An inaccessible path
// is not evidence of deletion.
func (r *Reconciliation) Gone(path string) bool {
	_, err := r.stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil {
		return false
	}
	return !listedAsWritten(r.root, path, r.names)
}

var errDeletionSkipped = errors.New("deletion skipped")

func (r *Reconciliation) DeleteUnseen(ctx context.Context, del func(CatalogFile) (bool, error)) (int, error) {
	err := r.ValidateRoot(ctx)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, file := range r.Unseen() {
		committed, err := del(file)
		if err != nil {
			return deleted, err
		}
		if committed {
			deleted++
		}
	}
	return deleted, ctx.Err()
}

// committed runs under the scanner mutex once the deletion is durable; del
// returns false when the catalog row no longer matches.
func (r *Reconciliation) DeleteConfirmed(
	ctx context.Context,
	tx TxRunner,
	file CatalogFile,
	del func(*database.Queries) (bool, error),
	committed func(),
) (bool, error) {
	return r.whileMissing(ctx, tx, file, del, committed)
}

// whileMissing runs change in a transaction while file is confirmed missing,
// before and again right before commit. committed runs under the scanner
// mutex once durable.
func (r *Reconciliation) whileMissing(
	ctx context.Context,
	tx TxRunner,
	file CatalogFile,
	change func(*database.Queries) (bool, error),
	committed func(),
) (bool, error) {
	missing, err := r.ConfirmMissing(ctx, file)
	if err != nil || !missing {
		return false, err
	}
	err = tx.Run(ctx, func(qtx *database.Queries) error {
		changed, err := change(qtx)
		if err != nil {
			return err
		}
		if !changed {
			return errDeletionSkipped
		}
		missing, err := r.ConfirmMissing(ctx, file)
		if err != nil {
			return err
		}
		if !missing {
			return errDeletionSkipped
		}
		return nil
	}, committed)
	skipped := errors.Is(err, errDeletionSkipped)
	if skipped {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}
