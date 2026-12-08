package scanner

import (
	"context"
	"database/sql"
	"fmt"
	"sync"

	"igloo/cmd/internal/database"
)

type TxRunner struct {
	DB      *sql.DB
	Mu      *sync.Mutex
	Queries *database.Queries
}

// Run commits only when fn returns nil; errors come back unchanged so callers
// can match sentinels. committed runs after a successful commit while the
// mutex is still held, so caches are invalidated before another write lands.
func (r TxRunner) Run(ctx context.Context, fn func(*database.Queries) error, committed func()) error {
	r.Mu.Lock()
	defer r.Mu.Unlock()
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to start transaction: %w", err)
	}
	defer tx.Rollback()
	err = fn(r.Queries.WithTx(tx))
	if err != nil {
		return err
	}
	err = tx.Commit()
	if err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	if committed != nil {
		committed()
	}
	return nil
}
