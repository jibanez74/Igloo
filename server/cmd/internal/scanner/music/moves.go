package music

import (
	"context"
	"crypto/sha256"
	"path/filepath"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/scanner"
)

// applyMoves re-keys each track the walk found under a path the catalog does
// not hold, when it is a cataloged file renamed or moved within the library,
// so it keeps its row: likes, playlist entries and its provider pairing. It
// runs on each batch before it is processed, so the rename is not imported
// as a new track. Processing then checks the file at its new path like any
// other: a renamed file's new ctime hashes it again, which records only the
// new fingerprint when its bytes are the same and reprocesses it when a
// tagger rewrote it, even with its modification time kept. A file whose name
// or folders can give it its title, album, artist or numbers forgets its
// digest instead, so processing, in this run or a later one when the new
// ctime defers it, resolves it again from its new path.
func (s *Scanner) applyMoves(ctx context.Context, scan *musicScanContext, report *scanReport, reconciliation *scanner.Reconciliation, root string, files []scanner.ScanFile) {
	moved := 0
	for _, file := range files {
		contextErr := ctx.Err()
		if contextErr != nil {
			return
		}
		path := filepath.Clean(file.Path)
		_, cataloged := scan.trackIndex[path]
		if cataloged {
			continue
		}
		move, found := reconciliation.MovedFrom(path)
		if !found {
			continue
		}
		_, intoDiscFolder := folderDisc(root, path)
		forgot := false
		committed, err := reconciliation.MoveConfirmed(ctx, s.tx, move, &report.Report, func(q *database.Queries) (bool, error) {
			rows, err := q.MoveTrackFile(ctx, database.MoveTrackFileParams{NewPath: path, FileName: filepath.Base(path), ID: move.From.ID, FilePath: move.From.Path})
			if err != nil || rows == 0 {
				return false, err
			}
			forgotten, err := q.ForgetTrackFingerprintHash(ctx, database.ForgetTrackFingerprintHashParams{ID: move.From.ID, IntoDiscFolder: intoDiscFolder})
			forgot = forgotten > 0
			return true, err
		}, func() {
			s.invalidateCommittedTrack(move.From.ID)
		})
		contextErr = ctx.Err()
		if contextErr != nil {
			return
		}
		if err != nil {
			s.logger.Warn("track move failed; the file is imported as new", "from", move.From.Path, "to", path, "error", err)
			continue
		}
		if !committed {
			continue
		}
		old := filepath.Clean(move.From.Path)
		scan.leaveFolder(old)
		fingerprint := scan.trackIndex[old]
		if forgot {
			fingerprint.SHA256 = [sha256.Size]byte{}
		}
		scan.trackIndex[path] = fingerprint
		delete(scan.trackIndex, old)
		moved++
		s.logger.Debug("track file moved", "from", move.From.Path, "to", path)
	}
	if moved > 0 {
		s.logger.Info("track files moved", "files", moved)
	}
}
