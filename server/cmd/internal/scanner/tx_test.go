package scanner

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/must"
	"igloo/cmd/internal/scanner/scannertest"

	_ "github.com/mattn/go-sqlite3"
)

// A transaction that cannot even begin is reported as such, and neither the
// unit of work nor the committed hook runs.
func TestTxRunnerReportsBeginFailure(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	must.NoErr(t, err)
	err = db.Close()
	must.NoErr(t, err)
	runner := TxRunner{DB: db, Mu: &sync.Mutex{}}
	ran, committed := false, false
	err = runner.Run(context.Background(), func(*database.Queries) error {
		ran = true
		return nil
	}, func() { committed = true })
	if err == nil || !strings.HasPrefix(err.Error(), "failed to start transaction: ") || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("begin failure error = %v", err)
	}
	if ran || committed {
		t.Fatalf("work ran=%v committed=%v without a transaction", ran, committed)
	}
}

// Shutdown can cancel a unit of work while it runs: nothing of it is kept, and
// the single connection is free for the next one.
func TestTxRunnerCanceledDuringTheWorkCommitsNothing(t *testing.T) {
	// A file: database/sql may close the connection of a canceled transaction,
	// and an in-memory database goes with it.
	db, queries := scannertest.OpenDB(t, filepath.Join(t.TempDir(), "test.db")+"?_foreign_keys=on")
	runner := TxRunner{DB: db, Mu: &sync.Mutex{}, Queries: queries}
	ctx, cancel := context.WithCancel(context.Background())
	committed := false
	insert := func(q *database.Queries) error {
		_, err := q.GetOrCreateGenre(context.Background(), database.GetOrCreateGenreParams{Tag: "Drama", GenreType: "movie"})
		return err
	}
	err := runner.Run(ctx, func(q *database.Queries) error {
		insertErr := insert(q)
		cancel()
		return insertErr
	}, func() { committed = true })
	if err == nil || committed {
		t.Fatalf("a canceled transaction reported err=%v committed=%t", err, committed)
	}
	must.Eq(t, "rows kept", scannertest.CountRows(t, db, "SELECT count(*) FROM genres"), 0)
	err = runner.Run(context.Background(), insert, nil)
	must.NoErr(t, err, "the next transaction")
	must.Eq(t, "rows after the next", scannertest.CountRows(t, db, "SELECT count(*) FROM genres"), 1)
}
