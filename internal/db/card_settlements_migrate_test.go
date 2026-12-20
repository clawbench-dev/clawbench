package db

import (
	"database/sql"
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupCardSettlementMigrationDB builds an in-memory DB with the new table and
// the retired card_decisions table, and installs it as the process-wide handle.
func setupCardSettlementMigrationDB(t *testing.T) func() {
	t.Helper()
	memDB, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	memDB.SetMaxOpenConns(1)
	_, _ = memDB.Exec("PRAGMA journal_mode=WAL")
	_, err = memDB.Exec(`
		CREATE TABLE card_settlements (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL, card_id TEXT NOT NULL, tag TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'settled', verb TEXT NOT NULL DEFAULT '',
			answers TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '', data TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP, notified_at DATETIME,
			UNIQUE(session_id, card_id)
		);
		CREATE TABLE card_decisions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL, card_id TEXT NOT NULL, action TEXT NOT NULL,
			title TEXT NOT NULL DEFAULT '', phase TEXT NOT NULL, data TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP, notified_at DATETIME
		);`)
	require.NoError(t, err)
	restore := store.SetDBForTest(memDB, memDB)
	t.Cleanup(func() {
		restore()
		_ = memDB.Close()
	})
	return restore
}

func TestMigrateCardSettlementsCopiesRowsAndDropsOldTable(t *testing.T) {
	setupCardSettlementMigrationDB(t)
	_, err := store.UnsafeDBForTest().Exec(
		`INSERT INTO card_decisions (session_id, card_id, action, title, phase, data, notified_at)
		 VALUES ('s1', 'card-1', 'todo', 'Buy milk', 'dismissed', '{"x":1}', NULL),
		        ('s1', 'card-2', 'todo', '', 'completed', '', CURRENT_TIMESTAMP)`)
	require.NoError(t, err)

	require.True(t, MigrateCardSettlements())

	rows, err := store.UnsafeDBForTest().Query(
		`SELECT card_id, tag, kind, state, verb, title, data, notified_at IS NULL FROM card_settlements ORDER BY card_id`)
	require.NoError(t, err)
	defer rows.Close()
	type row struct {
		cardID, tag, kind, state, verb, title, data string
		unnotified                                  bool
	}
	var got []row
	for rows.Next() {
		var r row
		require.NoError(t, rows.Scan(&r.cardID, &r.tag, &r.kind, &r.state, &r.verb, &r.title, &r.data, &r.unnotified))
		got = append(got, r)
	}
	require.NoError(t, rows.Err())
	require.Len(t, got, 2)
	assert.Equal(t, row{"card-1", "todo", "action", "settled", "dismiss", "Buy milk", `{"x":1}`, true}, got[0])
	assert.Equal(t, row{"card-2", "todo", "action", "settled", "complete", "", "", false}, got[1])

	// The old table is gone, and a second run is a harmless no-op.
	var n int
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='card_decisions'`).Scan(&n))
	assert.Equal(t, 0, n)
	assert.True(t, MigrateCardSettlements())
}

func TestMigrateCardSettlementsNoOldTableIsDone(t *testing.T) {
	memDB, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	restore := store.SetDBForTest(memDB, memDB)
	t.Cleanup(func() {
		restore()
		_ = memDB.Close()
	})
	if !MigrateCardSettlements() {
		t.Fatal("a fresh database with no old table must count as done")
	}
}
