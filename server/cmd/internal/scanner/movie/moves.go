package movie

import (
	"context"
	"database/sql"
	"path/filepath"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/scanner"
)

// applyMoves re-keys a cataloged file renamed or moved within the library, so
// it keeps watch progress, playlists, watch rooms and its TMDB match. The new
// ctime makes processing probe it again, catching edits that kept size and
// mtime.
func (s *Scanner) applyMoves(ctx context.Context, scan *movieScanContext, report *scanReport, reconciliation *scanner.Reconciliation, files []localFile) {
	moved := 0
	for _, file := range files {
		contextErr := ctx.Err()
		if contextErr != nil {
			return
		}
		path := file.file.Path
		_, cataloged := scan.movieIndex[path]
		if cataloged {
			continue
		}
		move, found := reconciliation.MovedFrom(path)
		if !found {
			continue
		}
		committed := s.moveMovie(ctx, scan, report, reconciliation, move)
		if committed {
			moved++
		}
	}
	if moved > 0 {
		s.Logger.Info("movie files moved", "files", moved)
	}
}

// moveMovie re-keys one movie. A rename is how a wrong or missing match gets
// fixed, so an unmatched movie that now searches differently is searched at
// once, skipping its miss backoff.
func (s *Scanner) moveMovie(ctx context.Context, scan *movieScanContext, report *scanReport, reconciliation *scanner.Reconciliation, move scanner.Move) bool {
	old := filepath.Clean(move.From.Path)
	entry := scan.movieIndex[old]
	oldTitle, oldYear := tmdbSearchTitle(old)
	newTitle, newYear := tmdbSearchTitle(move.To)
	searchAgain := !entry.TmdbID.Valid && (oldTitle != newTitle || oldYear != newYear)
	titleYear := movieTitleYear(move.To)
	moved, err := reconciliation.MoveConfirmed(ctx, s.tx, move, &report.Report, func(q *database.Queries) (bool, error) {
		rows, err := q.MoveMovieFile(ctx, database.MoveMovieFileParams{
			NewPath: move.To, FileName: filepath.Base(move.To), Title: titleYear.Title, Year: helpers.NullInt64(int64(titleYear.Year)),
			ID: move.From.ID, FilePath: move.From.Path,
		})
		if err != nil || rows == 0 {
			return false, err
		}
		if searchAgain {
			err = q.ClearMovieTmdbRetry(ctx, move.From.ID)
		}
		return true, err
	}, func() {
		s.InvalidateCommittedMovie(move.From.ID, true)
	})
	contextErr := ctx.Err()
	if contextErr != nil {
		return false
	}
	if err != nil {
		s.Logger.Warn("movie move failed; the file is imported as new", "from", move.From.Path, "to", move.To, "error", err)
		return false
	}
	if !moved {
		return false
	}
	scan.deleteEntry(old)
	entry.FilePath = move.To
	if searchAgain {
		entry.PendingRetry, entry.RetryAttempts, entry.LastAttemptAt = false, 0, sql.NullInt64{}
	}
	scan.setEntry(move.To, entry)
	s.Logger.Debug("movie file moved", "from", move.From.Path, "to", move.To)
	return true
}
