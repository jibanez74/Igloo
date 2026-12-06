package music

import (
	"context"
	"slices"

	"igloo/cmd/internal/database"
)

// musicScope holds the albums of the tracks a run of watcher-detected changes
// touched, and of the tracks in the folders whose cover image changed, or in
// their disc folders. A
// library scan has none: its Apple pass pages through every candidate, while
// a run of changes reads the candidates among these ids in one query, so its
// only page is the whole set. The background worker's pass after the run
// reads the same albums.
type musicScope struct {
	albums []int64
}

// touchedScope reads the albums the run's tracks belong to now, after any
// merge this run made, the albums its deleted or moved tracks left, and the
// albums beside the cover images it names or the folders those tracks left.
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

// scopedPage returns one page of an enrichment pass's candidates: the page
// after `after` from all for a library scan, or for a run of changes the
// candidates among its scope from in, which is its only page.
func scopedPage[Row, In any](scope *musicScope, after int64, all func() ([]Row, error), in func(*musicScope) ([]In, error), convert func(In) Row) ([]Row, error) {
	if scope == nil {
		return all()
	}
	if after != 0 {
		return nil, nil
	}
	rows, err := in(scope)
	if err != nil {
		return nil, err
	}
	page := make([]Row, 0, len(rows))
	for _, row := range rows {
		page = append(page, convert(row))
	}
	return page, nil
}

// scopedCount counts an enrichment pass's candidates: countAll for a library
// scan, or the size of the only page for a run of changes.
func scopedCount[Row any](scope *musicScope, countAll func() (int64, error), firstPage func() ([]Row, error)) (int64, error) {
	if scope == nil {
		return countAll()
	}
	rows, err := firstPage()
	return int64(len(rows)), err
}

func (s *Scanner) appleAlbumCandidates(ctx context.Context, scan *musicScanContext, after int64) ([]database.MusicAppleAlbumCandidatesRow, error) {
	return scopedPage(scan.scope, after,
		func() ([]database.MusicAppleAlbumCandidatesRow, error) {
			return s.Queries.MusicAppleAlbumCandidates(ctx, after)
		},
		func(scope *musicScope) ([]database.MusicAppleAlbumCandidatesInRow, error) {
			return s.Queries.MusicAppleAlbumCandidatesIn(ctx, scope.albums)
		},
		func(row database.MusicAppleAlbumCandidatesInRow) database.MusicAppleAlbumCandidatesRow {
			return database.MusicAppleAlbumCandidatesRow(row)
		})
}

func (s *Scanner) countAppleAlbumCandidates(ctx context.Context, scan *musicScanContext) (int64, error) {
	return scopedCount(scan.scope,
		func() (int64, error) { return s.Queries.CountMusicAppleAlbumCandidates(ctx) },
		func() ([]database.MusicAppleAlbumCandidatesRow, error) { return s.appleAlbumCandidates(ctx, scan, 0) })
}
