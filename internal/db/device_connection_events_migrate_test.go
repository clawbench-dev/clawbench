package db

import (
	"database/sql"
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// openMigratedDB opens an in-memory database and installs the store globals
// the migration helpers read (store.DBReady / WriteExec / ReadDB).
func openMigratedDB(t *testing.T) *sql.DB {
	t.Helper()
	// A shared-cache in-memory database: the rebuild pins one connection
	// (store.WriteDBRaw().Conn) while later reads go through the pool, so the
	// pool needs room for both — the production pool has 2 connections, and a
	// plain ":memory:" database (per-connection) cannot serve that at all.
	d, err := sql.Open("sqlite", "file:device_events_"+t.Name()+"?mode=memory&cache=shared")
	require.NoError(t, err)
	d.SetMaxOpenConns(2)
	restore := store.SetDBForTest(d, d)
	t.Cleanup(func() {
		restore()
		_ = d.Close()
	})
	return d
}

// TestWidenDeviceConnectionEventsCheckIfNeededRebuildsNarrowTable: an install
// whose audit table still carries the four-action CHECK gets the table
// rebuilt (connect / disconnect become storable) without losing rows, and a
// second run is a no-op.
func TestWidenDeviceConnectionEventsCheckIfNeededRebuildsNarrowTable(t *testing.T) {
	d := openMigratedDB(t)

	// The pre-upgrade shape: the CHECK names only the four original actions.
	_, err := d.Exec(`CREATE TABLE device_connection_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		project_id INTEGER NOT NULL DEFAULT 0,
		device_id TEXT NOT NULL DEFAULT '',
		service_id TEXT NOT NULL DEFAULT '',
		action TEXT NOT NULL CHECK (action IN ('probe', 'scan', 'pair', 'revoke')),
		actor TEXT NOT NULL DEFAULT '',
		ok INTEGER NOT NULL DEFAULT 0,
		detail TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO device_connection_events(device_id, action, actor, ok, detail)
		VALUES('d1', 'scan', 'user', 1, 'subnet=10.0.0.0/24; devices=2')`)
	require.NoError(t, err)

	// The narrow CHECK refuses the new action — the reason the rebuild exists.
	_, err = d.Exec(`INSERT INTO device_connection_events(device_id, action) VALUES('d1', 'connect')`)
	require.Error(t, err, "the old CHECK must reject 'connect' before the migration")
	_, err = d.Exec(`INSERT INTO device_connection_events(device_id, action) VALUES('d1', 'stream')`)
	require.Error(t, err, "the old CHECK must reject 'stream' before the migration")

	require.NoError(t, widenDeviceConnectionEventsCheckIfNeeded())

	// The existing row survived.
	var n int
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM device_connection_events`).Scan(&n))
	assert.Equal(t, 1, n)

	// The new actions are now storable.
	_, err = d.Exec(`INSERT INTO device_connection_events(device_id, action, actor, ok) VALUES('d1', 'connect', 'device', 1)`)
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO device_connection_events(device_id, action, actor, ok) VALUES('d1', 'disconnect', 'device', 1)`)
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO device_connection_events(device_id, action, actor, ok) VALUES('d1', 'stream', 'user', 1)`)
	require.NoError(t, err, "the rebuilt CHECK must accept 'stream' too")

	// Idempotent: running it again is a no-op with the same row count.
	require.NoError(t, widenDeviceConnectionEventsCheckIfNeeded())
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM device_connection_events`).Scan(&n))
	assert.Equal(t, 4, n)

	// The two indexes were recreated on the renamed table (they are dropped
	// with the old table).
	var idx int
	require.NoError(t, d.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND tbl_name='device_connection_events' AND name IN ('idx_device_connection_events_device','idx_device_connection_events_project')`,
	).Scan(&idx))
	assert.Equal(t, 2, idx)
}

// TestWidenDeviceConnectionEventsCheckIfNeededIsNoopOnFreshShape: a database
// created with the current DDL already names 'stream', so nothing is rebuilt.
func TestWidenDeviceConnectionEventsCheckIfNeededIsNoopOnFreshShape(t *testing.T) {
	d := openMigratedDB(t)
	_, err := d.Exec(`CREATE TABLE device_connection_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		project_id INTEGER NOT NULL DEFAULT 0,
		device_id TEXT NOT NULL DEFAULT '',
		service_id TEXT NOT NULL DEFAULT '',
		action TEXT NOT NULL CHECK (action IN ('probe', 'scan', 'pair', 'revoke', 'connect', 'disconnect', 'stream')),
		actor TEXT NOT NULL DEFAULT '',
		ok INTEGER NOT NULL DEFAULT 0,
		detail TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO device_connection_events(device_id, action) VALUES('d1', 'connect')`)
	require.NoError(t, err)

	require.NoError(t, widenDeviceConnectionEventsCheckIfNeeded())

	var n int
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM device_connection_events`).Scan(&n))
	assert.Equal(t, 1, n)
}

// TestWidenDeviceConnectionEventsCheckKeepsAutoincrementHighWater: the rebuild
// is a DROP + RENAME, which resets sqlite_sequence to max(id). If the newest
// row had already been deleted (the audit retention cleaner does that), the
// next insert would reuse an id that was handed out before. The migration must
// carry the high-water mark across.
func TestWidenDeviceConnectionEventsCheckKeepsAutoincrementHighWater(t *testing.T) {
	d := openMigratedDB(t)

	_, err := d.Exec(`CREATE TABLE device_connection_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		project_id INTEGER NOT NULL DEFAULT 0,
		device_id TEXT NOT NULL DEFAULT '',
		service_id TEXT NOT NULL DEFAULT '',
		action TEXT NOT NULL CHECK (action IN ('probe', 'scan', 'pair', 'revoke')),
		actor TEXT NOT NULL DEFAULT '',
		ok INTEGER NOT NULL DEFAULT 0,
		detail TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	// Three rows, then delete the newest one — the sequence stays at 3 while
	// max(id) is 2.
	_, err = d.Exec(`INSERT INTO device_connection_events(id, device_id, action) VALUES (1, 'd1', 'scan')`)
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO device_connection_events(id, device_id, action) VALUES (2, 'd1', 'scan')`)
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO device_connection_events(id, device_id, action) VALUES (3, 'd1', 'scan')`)
	require.NoError(t, err)
	_, err = d.Exec(`DELETE FROM device_connection_events WHERE id = 3`)
	require.NoError(t, err)

	require.NoError(t, widenDeviceConnectionEventsCheckIfNeeded())

	// The next insert must take id 4, NOT reuse 3.
	_, err = d.Exec(`INSERT INTO device_connection_events(device_id, action) VALUES ('d1', 'connect')`)
	require.NoError(t, err)
	var maxID int64
	require.NoError(t, d.QueryRow(`SELECT MAX(id) FROM device_connection_events`).Scan(&maxID))
	assert.Equal(t, int64(4), maxID, "the rebuild must not hand out an id that was used before")
}
