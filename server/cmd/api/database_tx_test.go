package main

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"igloo/cmd/internal/must"
)

// A temporary table lives and dies with its connection, so it tells whether
// the pool still holds the connection a transaction ran on.
func TestBeginReadTxKeepsTheConnectionWhenTheRequestIsCanceled(t *testing.T) {
	tests := []struct {
		name     string
		begin    func(app *Application, ctx context.Context) (*sql.Tx, error)
		wantKept bool
	}{
		{
			name: "transaction on the request context",
			begin: func(app *Application, ctx context.Context) (*sql.Tx, error) {
				return app.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			},
		},
		{
			name: "beginReadTx",
			begin: func(app *Application, ctx context.Context) (*sql.Tx, error) {
				return app.beginReadTx(ctx)
			},
			wantKept: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := &Application{Config: RuntimeConfig{DBPath: filepath.Join(t.TempDir(), "test.db")}}
			setupTestLogger(t, app)
			err := app.InitDB()
			must.NoErr(t, err, "InitDB failed")
			defer app.DB.Close()

			_, err = app.DB.Exec("CREATE TEMP TABLE connection_marker (id INTEGER)")
			must.NoErr(t, err, "mark the connection")

			ctx, cancel := context.WithCancel(context.Background())
			tx, err := tt.begin(app, ctx)
			must.NoErr(t, err, "begin")
			var one int
			err = tx.QueryRowContext(ctx, "SELECT 1").Scan(&one)
			must.NoErr(t, err, "query inside the transaction")

			cancel()
			// database/sql rolls back on its own goroutine, and that rollback
			// discards the connection. The case that expects it waits as long
			// as a loaded machine may need.
			wait := 200 * time.Millisecond
			if !tt.wantKept {
				wait = 5 * time.Second
			}
			rolledBackByPool := false
			deadline := time.Now().Add(wait)
			for time.Now().Before(deadline) && !rolledBackByPool {
				err = tx.QueryRowContext(context.Background(), "SELECT 1").Scan(&one)
				rolledBackByPool = errors.Is(err, sql.ErrTxDone)
				time.Sleep(time.Millisecond)
			}
			if rolledBackByPool == tt.wantKept {
				t.Fatalf("rolled back by the pool = %t, want %t", rolledBackByPool, !tt.wantKept)
			}

			err = tx.QueryRowContext(ctx, "SELECT 1").Scan(&one)
			if err == nil {
				t.Error("a query on the canceled request context succeeded")
			}
			_ = tx.Rollback()

			var marker int
			err = app.DB.QueryRow("SELECT COUNT(*) FROM temp.connection_marker").Scan(&marker)
			kept := err == nil
			if kept != tt.wantKept {
				t.Errorf("connection kept = %t, want %t (last error: %v)", kept, tt.wantKept, err)
			}
		})
	}
}

func TestBeginReadTxStopsWaitingForTheConnectionWhenTheRequestIsCanceled(t *testing.T) {
	app := &Application{Config: RuntimeConfig{DBPath: filepath.Join(t.TempDir(), "test.db")}}
	setupTestLogger(t, app)
	err := app.InitDB()
	must.NoErr(t, err, "InitDB failed")
	defer app.DB.Close()

	busy, err := app.DB.Conn(context.Background())
	must.NoErr(t, err, "take the only connection")
	defer busy.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	began := make(chan error, 1)
	go func() {
		tx, beginErr := app.beginReadTx(ctx)
		if beginErr == nil {
			_ = tx.Rollback()
		}
		began <- beginErr
	}()

	deadline := time.Now().Add(5 * time.Second)
	for app.DB.Stats().WaitCount == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if app.DB.Stats().WaitCount == 0 {
		t.Fatal("the transaction never waited for the connection")
	}

	cancel()
	select {
	case err = <-began:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("begin error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Error("the canceled request is still waiting for the connection")
		_ = busy.Close()
		err = <-began
		t.Logf("after the connection was released, begin returned: %v", err)
	}
}
