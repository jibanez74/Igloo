package music

import (
	"context"
	"slices"

	"igloo/cmd/internal/database"
)

// The albums a run of watcher-detected changes touched, plus those of tracks
// in folders whose cover image changed. A library scan has none: its Apple
// pass pages through every candidate, while a run of changes reads the
// candidates among these ids in one query. The worker's pass after the run
// reads the same albums.
type musicScope struct {
	albums []int64
}

func (s *Scanner) touchedScope(ctx context.Context, scan *musicScanContext) (*musicScope, error) {
	scope := &musicScope{albums: slices.Clone(scan.lostAlbums)}
	for _, path := range scan.touched {
		rows, err := s.Queries.MusicTrackAffected(ctx, path)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.AlbumID.Valid {
				scope.albums = append(scope.albums, row.AlbumID.Int64)
			}
		}
	}
	// A run that deletes a folder's tracks records the folder once per track.
	folders := slices.Concat(scan.coverFolders, scan.lostFolders)
	slices.Sort(folders)
	for _, folder := range slices.Compact(folders) {
		near, err := s.albumsNear(ctx, folder)
		if err != nil {
			return nil, err
		}
		scope.albums = append(scope.albums, near...)
	}
	slices.Sort(scope.albums)
	scope.albums = slices.Compact(scope.albums)
	return scope, nil
}

// refreshScope reads the scope again after a merge: the Apple pass that
// merged a touched album into an existing owner left the scope holding the
// deleted id, and the worker's pass would miss the owner.
func (s *Scanner) refreshScope(ctx context.Context, scan *musicScanContext) error {
	if scan.scope == nil || !scan.merged {
		return nil
	}
	scope, err := s.touchedScope(ctx, scan)
	if err != nil {
		return err
	}
	scan.scope, scan.merged = scope, false
	return nil
}

func (s *Scanner) appleAlbumCandidates(ctx context.Context, scan *musicScanContext, after int64) ([]database.MusicAppleAlbumCandidatesRow, error) {
	if scan.scope == nil {
		return s.Queries.MusicAppleAlbumCandidates(ctx, after)
	}
	// A scoped pass reads its whole set as one page.
	if after != 0 {
		return nil, nil
	}
	rows, err := s.Queries.MusicAppleAlbumCandidatesIn(ctx, scan.scope.albums)
	if err != nil {
		return nil, err
	}
	page := make([]database.MusicAppleAlbumCandidatesRow, 0, len(rows))
	for _, row := range rows {
		page = append(page, database.MusicAppleAlbumCandidatesRow(row))
	}
	return page, nil
}

func (s *Scanner) countAppleAlbumCandidates(ctx context.Context, scan *musicScanContext) (int64, error) {
	if scan.scope == nil {
		return s.Queries.CountMusicAppleAlbumCandidates(ctx)
	}
	rows, err := s.appleAlbumCandidates(ctx, scan, 0)
	return int64(len(rows)), err
}
