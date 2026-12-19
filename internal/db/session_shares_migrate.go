package db

import (
	"context"
	"fmt"

	"clawbench/internal/store"
)

// migrateSessionSharesToIDOnly rebuilds session_shares without the snapshot
// columns and DISCARDS every existing row.
//
// Dropping the rows is not optional: a legacy row's selection lived inside the
// payload being thrown away, so keeping the row would leave message_ids at its
// '[]' default — which the reader interprets as "nothing left to show" (404) at
// best, and as "share everything" at worst if the sentinel ever changed.
//
// Rebuild rather than a chain of ALTER TABLE DROP COLUMN: the table is empty
// afterwards, so the copy is free, and a rebuild makes the result byte-identical
// to what a fresh install gets from SessionSharesDDL (column order, NOT NULL,
// defaults). DROP TABLE takes the index with it, so the index is recreated
// inside the same transaction.
func migrateSessionSharesToIDOnly() error {
	ctx := context.Background()
	tx, err := store.WriteBegin()
	if err != nil {
		return err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM session_shares`); err != nil {
		return fmt.Errorf("clear legacy session shares: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE session_shares_new (
		token TEXT PRIMARY KEY,
		session_id TEXT NOT NULL,
		message_ids TEXT NOT NULL DEFAULT '[]',
		expires_at DATETIME,
		password_hash TEXT NOT NULL DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		return fmt.Errorf("create session_shares_new: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE session_shares`); err != nil {
		return fmt.Errorf("drop legacy session_shares: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `ALTER TABLE session_shares_new RENAME TO session_shares`); err != nil {
		return fmt.Errorf("rename session_shares_new: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_session_shares_session ON session_shares(session_id)`); err != nil {
		return fmt.Errorf("recreate idx_session_shares_session: %w", err)
	}
	return tx.Commit()
}
