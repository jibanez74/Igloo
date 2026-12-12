package show

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/must"
	"igloo/cmd/internal/scanner/scannertest"

	_ "github.com/mattn/go-sqlite3"
)

func TestCatalogOwnershipAndRollback(t *testing.T) {
	db, q := scannertest.OpenDB(t, ":memory:?_foreign_keys=on")
	ctx := context.Background()
	a, err := q.UpsertLocalShow(ctx, database.UpsertLocalShowParams{DirectoryPath: "/tv/A", LocalName: "A", Name: "A"})
	must.NoErr(t, err)
	b, err := q.UpsertLocalShow(ctx, database.UpsertLocalShowParams{DirectoryPath: "/tv/B", LocalName: "A", Name: "A"})
	must.NoErr(t, err)
	_, err = db.Exec("UPDATE shows SET tmdb_id = 1")
	must.NoErr(t, err)
	if a.ID == b.ID {
		t.Fatal("folders collapsed")
	}
	season, err := q.UpsertLocalShowSeason(ctx, database.UpsertLocalShowSeasonParams{ShowID: a.ID, SeasonNumber: 1, Name: "Season 1"})
	must.NoErr(t, err)
	other, err := q.UpsertLocalShowSeason(ctx, database.UpsertLocalShowSeasonParams{ShowID: b.ID, SeasonNumber: 0, Name: "Specials"})
	must.NoErr(t, err)
	ep, err := q.UpsertLocalShowEpisode(ctx, database.UpsertLocalShowEpisodeParams{SeasonID: season.ID, EpisodeNumber: 1, Name: "Episode 1"})
	must.NoErr(t, err)
	ep2, err := q.UpsertLocalShowEpisode(ctx, database.UpsertLocalShowEpisodeParams{SeasonID: season.ID, EpisodeNumber: 2, Name: "Episode 2"})
	must.NoErr(t, err)
	foreignEpisode, err := q.UpsertLocalShowEpisode(ctx, database.UpsertLocalShowEpisodeParams{SeasonID: other.ID, EpisodeNumber: 1, Name: "Other episode"})
	must.NoErr(t, err)
	for _, path := range []string{"/tv/A/Season 1/S01E01E02.mkv", "/tv/A/Season 1/S01E01.mkv"} {
		f, err := q.UpsertShowFile(ctx, database.UpsertShowFileParams{SeasonID: season.ID, FilePath: path, FileName: path, Container: "mkv", MimeType: "video/x-matroska"})
		must.NoErr(t, err)
		err = q.LinkShowEpisodeFile(ctx, database.LinkShowEpisodeFileParams{EpisodeID: ep.ID, FileID: f.ID, SeasonID: season.ID})
		must.NoErr(t, err)
		err = q.LinkShowEpisodeFile(ctx, database.LinkShowEpisodeFileParams{EpisodeID: ep2.ID, FileID: f.ID, SeasonID: season.ID, EpisodeOrder: 1})
		must.NoErr(t, err)
		// Neither attempt collides with an existing relationship key: these
		// failures must come from ownership constraints, not uniqueness.
		for _, seasonID := range []int64{season.ID, other.ID} {
			err = q.LinkShowEpisodeFile(ctx, database.LinkShowEpisodeFileParams{EpisodeID: foreignEpisode.ID, FileID: f.ID, SeasonID: seasonID, EpisodeOrder: 2})
			if err == nil {
				t.Fatal("cross-season link accepted")
			}
		}
	}
	for _, statement := range []string{
		"INSERT INTO show_seasons(show_id,season_number,name) VALUES (1,-1,'bad')",
		"INSERT INTO show_episodes(season_id,episode_number,name) VALUES (1,0,'bad')",
		"INSERT INTO show_episode_files VALUES (1,1,1,0)",
		"INSERT INTO show_seasons(show_id,season_number,name) VALUES (1,1,'duplicate')",
	} {
		_, err = db.Exec(statement)
		if err == nil {
			t.Fatalf("accepted invalid statement: %s", statement)
		}
	}
	_, err = db.Exec("DELETE FROM show_files WHERE id=1")
	must.NoErr(t, err)
	err = q.PruneShowSeasonEpisodes(ctx, season.ID)
	must.NoErr(t, err)
	// Pruning is scoped to the touched season: the other season's unlinked
	// episode is not this file's business.
	if scannertest.CountRows(t, db, "SELECT count(*) FROM show_episodes") != 3 || scannertest.CountRows(t, db, "SELECT count(*) FROM show_episode_files") != 2 {
		t.Fatal("deleting a copy deleted logical episodes")
	}
	// A season that still owns files survives pruning; an emptied one is
	// removed and hands back its show for the same check.
	_, err = q.PruneShowSeason(ctx, season.ID)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("season with files was pruned", err)
	}
	_, err = db.Exec("DELETE FROM show_files")
	must.NoErr(t, err)
	err = q.PruneShowSeasonEpisodes(ctx, season.ID)
	must.NoErr(t, err)
	showID, err := q.PruneShowSeason(ctx, season.ID)
	if err != nil || showID != a.ID {
		t.Fatal("empty season not pruned", showID, err)
	}
	err = q.PruneShow(ctx, a.ID)
	if err != nil || scannertest.CountRows(t, db, "SELECT count(*) FROM shows") != 1 || scannertest.CountRows(t, db, "SELECT count(*) FROM show_episodes") != 1 {
		t.Fatal("empty show not pruned", err)
	}
	_, err = db.Exec("DELETE FROM shows")
	must.NoErr(t, err)
	for _, table := range []string{"show_seasons", "show_episodes", "show_files", "show_episode_files"} {
		if scannertest.CountRows(t, db, "SELECT count(*) FROM "+table) != 0 {
			t.Fatalf("cascade left %s", table)
		}
	}
}

// Capture the actual sqlc holder query so the plan check follows changes to it.
type holderQueryDB struct {
	*sql.DB
	query string
}

func (db *holderQueryDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	db.query = query
	return db.DB.QueryRowContext(ctx, query, args...)
}

func TestShowEpisodeHolderIndex(t *testing.T) {
	db, _ := scannertest.OpenDB(t, ":memory:?_foreign_keys=on")
	_, err := db.Exec(`
		INSERT INTO shows (directory_path, local_name, name) VALUES ('/tv/A', 'A', 'A'), ('/tv/B', 'B', 'B');
		INSERT INTO show_seasons (show_id, season_number, name) VALUES (1, 1, 'One'), (1, 2, 'Two'), (2, 1, 'One');
		WITH RECURSIVE numbers(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM numbers WHERE n < 1000)
		INSERT INTO show_episodes (season_id, episode_number, name, tmdb_id)
		SELECT 1, n, 'Episode', n FROM numbers;
		INSERT INTO show_episodes (season_id, episode_number, name, tmdb_id)
		VALUES (1, 1001, 'Split', 1), (2, 1, 'Copy', 1), (3, 1, 'Other show', 1);
		ANALYZE;`)
	must.NoErr(t, err)
	capture := &holderQueryDB{DB: db}
	holders, err := database.New(capture).CountShowEpisodeTmdbHolders(context.Background(), database.CountShowEpisodeTmdbHoldersParams{
		ShowID: 1, TmdbID: sql.NullInt64{Int64: 1, Valid: true}, ExceptEpisodeID: 1,
	})
	must.NoErr(t, err)
	must.Eq(t, "other holders in this show", holders, int64(2))

	rows, err := db.Query("EXPLAIN QUERY PLAN "+capture.query, 1, 1, 1)
	must.NoErr(t, err)
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		err = rows.Scan(&id, &parent, &unused, &detail)
		must.NoErr(t, err)
		plan = append(plan, detail)
	}
	must.NoErr(t, rows.Err())
	if !strings.Contains(strings.Join(plan, "\n"), "USING COVERING INDEX idx_show_episodes_season_tmdb (season_id=? AND tmdb_id=?)") {
		t.Fatalf("holder lookup plan: %v", plan)
	}
}
