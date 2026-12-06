package music

import (
	"context"
	"database/sql"
	"path/filepath"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/scanner"
)

func (s *Scanner) cleanupMissingMusic(ctx context.Context, scan *musicScanContext, reconciliation *scanner.Reconciliation) (int, error) {
	return reconciliation.DeleteUnseen(ctx, func(file scanner.CatalogFile) (bool, error) {
		return s.deleteMissingTrack(ctx, scan, reconciliation, file)
	})
}

func (s *Scanner) deleteMissingTrack(ctx context.Context, scan *musicScanContext, reconciliation *scanner.Reconciliation, file scanner.CatalogFile) (bool, error) {
	var left sql.NullInt64
	deleted, err := reconciliation.DeleteConfirmed(ctx, s.tx, file, func(qtx *database.Queries) (bool, error) {
		album, artists, found, err := trackContributions(ctx, qtx, file.Path)
		if err != nil || !found {
			return false, err
		}
		left = album

		rows, err := qtx.DeleteMissingTrack(ctx, database.DeleteMissingTrackParams{ID: file.ID, FilePath: file.Path})
		if err != nil {
			return false, err
		}
		if rows == 0 {
			return false, nil
		}

		for _, id := range artists {
			err = reconcileArtist(ctx, qtx, id)
			if err != nil {
				return false, err
			}
		}
		if album.Valid {
			err = albumLostTrack(ctx, qtx, album.Int64)
			if err != nil {
				return false, err
			}
		}
		return true, nil
	}, func() {
		s.InvalidateCommittedTrack(file.ID)
	})
	if err != nil || !deleted {
		return false, err
	}
	delete(scan.trackIndex, filepath.Clean(file.Path))
	if left.Valid {
		scan.leave(left.Int64)
	}
	scan.leaveFolder(file.Path)
	return true, nil
}
