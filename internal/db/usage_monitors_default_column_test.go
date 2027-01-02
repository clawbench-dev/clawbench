package db

import (
	"database/sql"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// legacyUsageMonitorsDDL is the usage_monitors table as it was created before
// the "show by default" flag was removed: real databases still carry the column.
const legacyUsageMonitorsDDL = `
CREATE TABLE usage_monitors (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL COLLATE NOCASE,
	provider TEXT NOT NULL DEFAULT 'command',
	command TEXT NOT NULL DEFAULT '',
	secret TEXT NOT NULL DEFAULT '',
	interval_seconds INTEGER NOT NULL DEFAULT 60,
	timeout_seconds INTEGER NOT NULL DEFAULT 10,
	enabled INTEGER NOT NULL DEFAULT 1,
	notify_threshold INTEGER NOT NULL DEFAULT 80,
	notify_exhausted INTEGER NOT NULL DEFAULT 1,
	notify_state TEXT NOT NULL DEFAULT '{}',
	is_default INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
)`

// TestDropRetiredColumns_UsageMonitorsDefault drops the dead is_default column
// an existing database still has, keeps the rows intact, and is a no-op on a
// database that already uses the current DDL.
func TestDropRetiredColumns_UsageMonitorsDefault(t *testing.T) {
	d, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	d.SetMaxOpenConns(1)
	defer func() { _ = d.Close() }()

	_, err = d.Exec(legacyUsageMonitorsDDL + `;
		INSERT INTO usage_monitors (name, provider, enabled, is_default)
		VALUES ('Claude Code', 'claude', 1, 1)
	`)
	require.NoError(t, err)
	restore := store.SetDBForTest(d, d)
	t.Cleanup(restore)

	require.NoError(t, dropRetiredColumns())
	assert.False(t, tableHasColumn("usage_monitors", "is_default"), "column is_default must be dropped")

	var name string
	require.NoError(t, d.QueryRow(`SELECT name FROM usage_monitors WHERE id = 1`).Scan(&name))
	assert.Equal(t, "Claude Code", name)

	// Running again is a no-op, and a fresh table from the current DDL has no column.
	require.NoError(t, dropRetiredColumns())
	_, err = d.Exec(dbschema.UsageMonitorsDDL)
	require.NoError(t, err)
	assert.False(t, tableHasColumn("usage_monitors", "is_default"))
}
