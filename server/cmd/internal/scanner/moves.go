package scanner

import (
	"context"
	"os"
	"path/filepath"

	"igloo/cmd/internal/database"
)

// moveKey is what a rename keeps of a file: inode, size and mtime. The device
// is left out because device numbers change across reboots.
type moveKey struct {
	inode string
	size  int64
	mtime int64
}

func moveKeyOf(fingerprint FileFingerprint) (moveKey, bool) {
	known := fingerprint.Inode != ""
	return moveKey{inode: fingerprint.Inode, size: fingerprint.Size, mtime: fingerprint.MtimeNS}, known
}

type Move struct {
	From CatalogFile
	To   string
}

// MovedFrom pairs a file the catalog lacks at path with the cataloged file of
// this run that has the same inode, size and mtime among those not seen at
// their own paths nor already moved. Unstat-able files and keys shared by two
// cataloged files pair with nothing.
func (r *Reconciliation) MovedFrom(path string) (Move, bool) {
	if r.moves == nil {
		r.moves = make(map[moveKey][]int)
		for i, file := range r.candidates {
			key, known := moveKeyOf(file.Fingerprint)
			if known {
				r.moves[key] = append(r.moves[key], i)
			}
		}
	}
	if len(r.moves) == 0 {
		return Move{}, false
	}
	info, err := os.Stat(path)
	if err != nil {
		return Move{}, false
	}
	key, known := moveKeyOf(FingerprintOf(info))
	if !known {
		return Move{}, false
	}
	// Filtered here, not at index build: music pairs each batch while the walk
	// is still seeing files.
	var pair []CatalogFile
	for _, index := range r.moves[key] {
		file := r.candidates[index]
		seen := r.Seen(file.Path)
		if !seen && !r.moved[file.ID] {
			pair = append(pair, file)
		}
	}
	if len(pair) != 1 {
		return Move{}, false
	}
	same := filepath.Clean(pair[0].Path) == filepath.Clean(path)
	if same {
		return Move{}, false
	}
	return Move{From: pair[0], To: path}, true
}

// MoveConfirmed re-keys inside a transaction once the old path is confirmed
// missing, and confirms again right before commit, as WhileMissing does: a
// file still at its old path was copied or linked, not moved.
func (r *Reconciliation) MoveConfirmed(
	ctx context.Context,
	tx TxRunner,
	move Move,
	report *Report,
	rekey func(*database.Queries) (bool, error),
	committed func(),
) (bool, error) {
	moved, err := r.WhileMissing(ctx, tx, move.From, rekey, committed)
	if err != nil || !moved {
		return false, err
	}
	r.moved[move.From.ID] = true
	report.moves++
	return true, nil
}
