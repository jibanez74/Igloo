package show

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/scanner"

	"golang.org/x/text/unicode/norm"
)

type showMove struct {
	scanner.Move
	before, local localEpisodeFile
}

// applyMoves re-keys episode files renamed or moved within their season, so
// they keep their row and links. A renamed show folder keeps its show, seasons
// and watch progress once the old folder is gone, the new one has no show,
// and every file that left it went to the same new folder. Files moved to
// another season, and split show folders, are imported anew. A file renamed
// to other episode numbers is processed again, which links it to them.
func (s *Scanner) applyMoves(ctx context.Context, scan *showScanContext, report *scanReport, reconciliation *scanner.Reconciliation, root string, files []scanner.ScanFile) {
	groups := make(map[string][]showMove)
	// destinations includes files moved to another season, so a folder split
	// across two does not move.
	destinations := make(map[string][]string)
	var folders []string
	for _, file := range files {
		_, cataloged := scan.index[file.Path]
		if cataloged {
			continue
		}
		move, found := reconciliation.MovedFrom(file.Path)
		if !found {
			continue
		}
		before, err := parseFile(root, filepath.Clean(move.From.Path))
		if err != nil {
			continue
		}
		after, err := parseFile(root, file.Path)
		if err != nil {
			continue
		}
		destinations[before.showPath] = append(destinations[before.showPath], after.showPath)
		if after.season != before.season {
			continue
		}
		_, grouped := groups[before.showPath]
		if !grouped {
			folders = append(folders, before.showPath)
		}
		groups[before.showPath] = append(groups[before.showPath], showMove{Move: move, before: before, local: after})
	}
	moved := 0
	for _, folder := range folders {
		contextErr := ctx.Err()
		if contextErr != nil {
			return
		}
		moves := groups[folder]
		target := moves[0].local
		split := slices.ContainsFunc(destinations[folder], func(destination string) bool { return destination != target.showPath })
		if split {
			continue
		}
		renamed := target.showPath != folder
		if renamed {
			followed := s.moveShow(ctx, reconciliation, folder, moves[0].before, target)
			if !followed {
				continue
			}
		}
		for _, move := range moves {
			committed := s.moveFile(ctx, scan, report, reconciliation, move)
			if committed {
				moved++
			}
		}
	}
	if moved > 0 {
		s.Logger.Info("episode files moved", "files", moved)
	}
}

var errShowRenamedAway = errors.New("matched show renamed to another title or year")

// moveShow: a matched show moves while the new name agrees with its match
// (same title; same year, no year, or a year its first air date bears out, as
// Sonarr's {Series TitleYear} folders add). Any other rename of a matched
// show imports as a new show and searches again, since shows have no
// Identify. An unmatched show is searched again at once.
func (s *Scanner) moveShow(ctx context.Context, reconciliation *scanner.Reconciliation, folder string, before, target localEpisodeFile) bool {
	gone := reconciliation.Gone(folder)
	if !gone {
		return false
	}
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		show, err := q.MoveShowDirectory(ctx, database.MoveShowDirectoryParams{NewPath: target.showPath, LocalName: target.title, PremiereYear: helpers.NullInt64(int64(target.year)), DirectoryPath: folder})
		if err != nil {
			return err
		}
		if !show.TmdbID.Valid {
			return q.MarkShowRetry(ctx, show.ID)
		}
		agrees := keepsMatch(before, target, show.FirstAirDate.String)
		if !agrees {
			return errShowRenamedAway
		}
		return nil
	}, nil)
	unmoved := errors.Is(err, sql.ErrNoRows) || errors.Is(err, errShowRenamedAway)
	if unmoved {
		return false
	}
	if err != nil {
		s.Logger.Warn("show folder move failed; its files are imported as new", "from", folder, "to", target.showPath, "error", err)
		return false
	}
	s.Logger.Info("show folder moved", "from", folder, "to", target.showPath)
	return true
}

func keepsMatch(before, target localEpisodeFile, firstAirDate string) bool {
	// Case or composed/decomposed differences (macOS keeps either) are the
	// same title.
	if !strings.EqualFold(norm.NFC.String(before.title), norm.NFC.String(target.title)) {
		return false
	}
	airYear := ""
	if len(firstAirDate) >= 4 {
		airYear = firstAirDate[:4]
	}
	added := before.year == 0 && strconv.Itoa(target.year) == airYear
	return target.year == before.year || target.year == 0 || added
}

func (s *Scanner) moveFile(ctx context.Context, scan *showScanContext, report *scanReport, reconciliation *scanner.Reconciliation, move showMove) bool {
	old := filepath.Clean(move.From.Path)
	entry := scan.index[old]
	relink := !slices.Equal(move.before.episodes, move.local.episodes)
	titles := episodeTitles(filepath.Base(move.To), len(move.local.episodes))
	retitled := !relink && !slices.Equal(episodeTitles(filepath.Base(old), len(move.before.episodes)), titles)
	moved, err := reconciliation.MoveConfirmed(ctx, s.tx, move.Move, &report.Report, func(q *database.Queries) (bool, error) {
		rows, err := q.MoveShowFile(ctx, database.MoveShowFileParams{NewPath: move.To, FileName: filepath.Base(move.To), ID: move.From.ID, FilePath: move.From.Path})
		if err != nil || rows == 0 || !retitled {
			return rows > 0, err
		}
		// The new title names the file's unmatched episodes and has them tried
		// again at once.
		err = q.ResetShowFileEpisodeRetries(ctx, move.From.ID)
		for order, id := range entry.Episodes {
			if err != nil || order >= len(titles) {
				break
			}
			key, _ := titleKey(titles[order])
			if key == "" {
				continue
			}
			err = q.NameUnmatchedShowEpisode(ctx, database.NameUnmatchedShowEpisodeParams{Name: titles[order], ID: id})
		}
		return err == nil, err
	}, func() {
		s.InvalidateCommittedShowFile(entry.ID, entry.Episodes)
	})
	contextErr := ctx.Err()
	if contextErr != nil {
		return false
	}
	if err != nil {
		s.Logger.Warn("episode move failed; the file is imported as new", "from", move.From.Path, "to", move.To, "error", err)
		return false
	}
	if !moved {
		return false
	}
	delete(scan.index, old)
	entry.FilePath = move.To
	if relink {
		entry.FileFingerprint = scanner.FileFingerprint{}
	}
	scan.index[move.To] = entry
	s.Logger.Debug("episode file moved", "from", move.From.Path, "to", move.To)
	return true
}
