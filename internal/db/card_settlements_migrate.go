package db

import (
	"context"
	"log/slog"

	"clawbench/internal/store"
)

// MigrateCardSettlements moves the old card_decisions rows into card_settlements
// (kind='action') and drops the retired table.
//
// The old table stored (action, title, phase, data) per card. In the new table
// the card's own action name is the tag column, the verb (dismiss / complete /
// reopen) is the verb column, the state is settled and data keeps the payload.
// Older phase spellings ("dismissed" / "completed" / "reopened") are folded
// back into the verb. An existing row for the same (session, card) wins, so a
// crash between the copy and the DROP leaves a safe re-run.
//
// Ledger-gated by data_migrations.go: after the DROP there is nothing to scan.
func MigrateCardSettlements() bool {
	if !store.DBReady() {
		return false
	}
	if !cardDecisionsTableExists() {
		return true
	}
	ctx := context.Background()
	tx, err := store.WriteDBRaw().BeginTx(ctx, nil)
	if err != nil {
		slog.Error("card settlements migration: begin failed", slog.String("err", err.Error()))
		return false
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO card_settlements
			(session_id, card_id, tag, kind, state, verb, answers, title, data, created_at, notified_at)
		SELECT session_id, card_id, action, 'action', 'settled',
		       CASE phase
		         WHEN 'dismissed' THEN 'dismiss'
		         WHEN 'completed' THEN 'complete'
		         WHEN 'reopened'  THEN 'reopen'
		         ELSE phase
		       END,
		       '', title, data, created_at, notified_at
		FROM card_decisions`); err != nil {
		slog.Error("card settlements migration: copy failed", slog.String("err", err.Error()))
		return false
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE card_decisions`); err != nil {
		slog.Error("card settlements migration: drop failed", slog.String("err", err.Error()))
		return false
	}
	if err := tx.Commit(); err != nil {
		slog.Error("card settlements migration: commit failed", slog.String("err", err.Error()))
		return false
	}
	return true
}

func cardDecisionsTableExists() bool {
	if !store.ReadDBReady() {
		return false
	}
	var n int
	if err := store.ReadDB().QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='card_decisions'`,
	).Scan(&n); err != nil {
		return false
	}
	return n > 0
}
