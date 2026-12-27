package main

import (
	"context"
	"database/sql"

	"igloo/cmd/internal/database"
)

const beginTransactionLogMessage = "failed to begin transaction"

// inTx runs fn on a transaction and commits it when fn returns nil.
func (app *Application) inTx(ctx context.Context, fn func(*database.Queries) error) error {
	tx, err := app.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	err = fn(app.Queries.WithTx(tx))
	if err != nil {
		return err
	}
	return tx.Commit()
}

// database/sql discards the connection of a transaction whose context is
// canceled, and the web client aborts requests constantly; each discard costs a
// reconnect, a cold page cache and re-prepared statements. Queries still take
// the request's context. The transaction holds the only connection, so callers
// must defer tx.Rollback right away, and roll back before writing a success
// response so a slow client never holds it. Cancellation reaches the wait for
// the connection but is detached once the transaction begins.
func (app *Application) beginReadTx(ctx context.Context) (*sql.Tx, error) {
	txCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	detach := context.AfterFunc(ctx, cancel)

	tx, err := app.DB.BeginTx(txCtx, &sql.TxOptions{ReadOnly: true})
	detached := detach()
	if err != nil {
		cancel()
		return nil, err
	}
	if !detached {
		_ = tx.Rollback()
		return nil, ctx.Err()
	}
	return tx, nil
}

// Unlike deletes the row; like inserts only when nothing was removed (ON
// CONFLICT DO NOTHING), avoiding a read-then-write race.
func (app *Application) toggleLike(
	ctx context.Context,
	unlike func(*database.Queries) (int64, error),
	like func(*database.Queries) error,
) (isLiked bool, err error) {
	err = app.inTx(ctx, func(qtx *database.Queries) error {
		removed, err := unlike(qtx)
		if err != nil {
			return err
		}
		isLiked = removed == 0
		if !isLiked {
			return nil
		}
		return like(qtx)
	})
	if err != nil {
		return false, err
	}
	return isLiked, nil
}
