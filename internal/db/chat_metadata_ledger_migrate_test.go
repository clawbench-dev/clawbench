package db_test

import (
	"database/sql"
	"testing"

	"clawbench/internal/db"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupTestDBForLedgerMigration creates an in-memory DB with the LEGACY
// chat_metadata schema (foreign key → chat_history ON DELETE CASCADE) plus the
// denormalized attribution columns already present, mirroring the state right
// before migrateChatMetadataLedger runs in InitDB.
func setupTestDBForLedgerMigration(t *testing.T) func() {
	t.Helper()
	memDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open in-memory memDB: %v", err)
	}
	memDB.SetMaxOpenConns(1)
	memDB.Exec("PRAGMA journal_mode=WAL")
	memDB.Exec("PRAGMA busy_timeout=5000")
	memDB.Exec("PRAGMA foreign_keys = ON")

	_, err = memDB.Exec(`
		CREATE TABLE IF NOT EXISTS projects (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	path TEXT NOT NULL,
	forge_bind_opt_out INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(path)
);
CREATE TABLE IF NOT EXISTS chat_sessions (
			id TEXT PRIMARY KEY,
			project_id INTEGER NOT NULL,
			backend TEXT NOT NULL,
			title TEXT NOT NULL,
	agent_name TEXT NOT NULL DEFAULT '',
			agent_id TEXT DEFAULT '',
			archived INTEGER NOT NULL DEFAULT 0,
			deleted_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			role TEXT NOT NULL CHECK(role IN ('user', 'assistant', 'system')),
			content TEXT NOT NULL,
			preview TEXT NOT NULL DEFAULT '',
			session_id TEXT,
			backend TEXT NOT NULL DEFAULT 'claude',
			agent_id TEXT DEFAULT '',
			injected INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
			streaming INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			completed_at DATETIME
		);
		CREATE TABLE IF NOT EXISTS chat_metadata (
			message_id INTEGER PRIMARY KEY,
			mode TEXT DEFAULT '',
			thinking_effort TEXT DEFAULT '',
			transport TEXT DEFAULT '',
			model TEXT DEFAULT '',
			input_tokens INTEGER DEFAULT 0,
			output_tokens INTEGER DEFAULT 0,
			duration_ms INTEGER DEFAULT 0,
			wall_ms INTEGER DEFAULT 0,
			cost_usd REAL DEFAULT 0,
			stop_reason TEXT DEFAULT '',
			is_error INTEGER DEFAULT 0,
			error_message TEXT DEFAULT '',
			cached_read_tokens INTEGER DEFAULT 0,
			cached_write_tokens INTEGER DEFAULT 0,
			thought_tokens INTEGER DEFAULT 0,
			total_tokens INTEGER DEFAULT 0,
			cache_creation_tokens INTEGER DEFAULT 0,
			cache_hit_tokens INTEGER DEFAULT 0,
			cache_miss_tokens INTEGER DEFAULT 0,
			credit REAL DEFAULT 0,
			usage_by_category TEXT DEFAULT '',
			session_id TEXT DEFAULT '',
			request_id TEXT DEFAULT '',
			trace_id TEXT DEFAULT '',
			agent_message_id TEXT DEFAULT '',
			message_request_id TEXT DEFAULT '',
			request_model_name TEXT DEFAULT '',
			response_model_id TEXT DEFAULT '',
			finish_reason TEXT DEFAULT '',
			outcome TEXT DEFAULT '',
			agent_phase TEXT DEFAULT '',
			project_id INTEGER DEFAULT 0,
			backend TEXT DEFAULT '',
			agent_id TEXT DEFAULT '',
			clawbench_session_id TEXT DEFAULT '',
			cost_session_total REAL DEFAULT 0,
			cost_cumulative INTEGER DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY (message_id) REFERENCES chat_history(id) ON DELETE CASCADE
		);
		CREATE INDEX IF NOT EXISTS idx_chat_metadata_model ON chat_metadata(model);
		CREATE INDEX IF NOT EXISTS idx_chat_metadata_created ON chat_metadata(created_at);
	`)
	if err != nil {
		t.Fatalf("failed to create tables: %v", err)
	}
	cleanup := store.SetDBForTest(memDB, memDB)
	return func() { cleanup(); memDB.Close() }
}

// TestMigrateChatMetadataLedger_RemovesFKAndBackfills covers the core migration:
// the cascade FK is dropped (so usage survives message deletion) and the
// denormalized attribution is backfilled from the still-present rows.
func TestMigrateChatMetadataLedger_RemovesFKAndBackfills(t *testing.T) {
	teardown := setupTestDBForLedgerMigration(t)
	defer teardown()

	_, err := store.UnsafeDBForTest().Exec("INSERT INTO projects (id, path) VALUES (1, '/proj') ON CONFLICT(id) DO NOTHING")
	require.NoError(t, err)
	_, err = store.UnsafeDBForTest().Exec("INSERT INTO chat_sessions (id, project_id, backend, title, agent_id) VALUES ('s1', 1, 'codebuddy', 'T', 'codebuddy')")
	require.NoError(t, err)
	res, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, backend, session_id, role, content, streaming) VALUES (1, 'codebuddy', 's1', 'assistant', '{}', 0)",
	)
	require.NoError(t, err)
	msgID, _ := res.LastInsertId()

	// Legacy row: attribution columns still empty.
	_, err = store.UnsafeDBForTest().Exec("INSERT INTO chat_metadata (message_id, model, total_tokens) VALUES (?, 'glm', 42)", msgID)
	require.NoError(t, err)

	var fkBefore int
	require.NoError(t, store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM pragma_foreign_key_list('chat_metadata')").Scan(&fkBefore))
	require.Equal(t, 1, fkBefore, "legacy schema must start with the cascade FK")

	require.NoError(t, db.MigrateChatMetadataLedger())

	var fkAfter int
	require.NoError(t, store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM pragma_foreign_key_list('chat_metadata')").Scan(&fkAfter))
	assert.Equal(t, 0, fkAfter, "FK must be removed so the ledger is standalone")

	var projectID int64
	var backend, agentID, clawSID string
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT project_id, backend, agent_id, clawbench_session_id FROM chat_metadata WHERE message_id = ?", msgID,
	).Scan(&projectID, &backend, &agentID, &clawSID))
	assert.Equal(t, int64(1), projectID)
	assert.Equal(t, "codebuddy", backend)
	assert.Equal(t, "codebuddy", agentID)
	assert.Equal(t, "s1", clawSID)

	// Row data preserved through the table rebuild.
	var total int64
	require.NoError(t, store.UnsafeDBForTest().QueryRow("SELECT total_tokens FROM chat_metadata WHERE message_id = ?", msgID).Scan(&total))
	assert.Equal(t, int64(42), total)

	// The ledger row now survives deletion of its message.
	_, err = store.UnsafeDBForTest().Exec("DELETE FROM chat_history WHERE id = ?", msgID)
	require.NoError(t, err)
	var remaining int
	require.NoError(t, store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM chat_metadata WHERE message_id = ?", msgID).Scan(&remaining))
	assert.Equal(t, 1, remaining, "ledger row must survive message deletion after migration")

	// Indexes recreated on the rebuilt table.
	var idx int
	require.NoError(t, store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_chat_metadata_project_created'").Scan(&idx))
	assert.Equal(t, 1, idx)
}

// TestMigrateChatMetadataLedger_Idempotent asserts a second run is a no-op and
// does not disturb already-backfilled rows.
func TestMigrateChatMetadataLedger_Idempotent(t *testing.T) {
	teardown := setupTestDBForLedgerMigration(t)
	defer teardown()

	_, err := store.UnsafeDBForTest().Exec("INSERT INTO chat_sessions (id, project_id, backend, title, agent_id) VALUES ('s1', 1, 'claude', 'T', 'agent-x')")
	require.NoError(t, err)
	res, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, backend, session_id, role, content, streaming) VALUES (1, 'claude', 's1', 'assistant', '{}', 0)",
	)
	require.NoError(t, err)
	msgID, _ := res.LastInsertId()
	_, err = store.UnsafeDBForTest().Exec("INSERT INTO chat_metadata (message_id, total_tokens) VALUES (?, 7)", msgID)
	require.NoError(t, err)

	require.NoError(t, db.MigrateChatMetadataLedger())
	require.NoError(t, db.MigrateChatMetadataLedger())

	var count int
	require.NoError(t, store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM chat_metadata").Scan(&count))
	assert.Equal(t, 1, count, "second run must not duplicate rows")

	var agentID string
	require.NoError(t, store.UnsafeDBForTest().QueryRow("SELECT agent_id FROM chat_metadata WHERE message_id = ?", msgID).Scan(&agentID))
	assert.Equal(t, "agent-x", agentID)
}

// TestMigrateChatMetadataLedger_NoTableIsNoop covers the early return when
// chat_metadata does not exist (fresh DB before createTables).
func TestMigrateChatMetadataLedger_NoTableIsNoop(t *testing.T) {
	sqlDB, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	cleanup := store.SetDBForTest(sqlDB, sqlDB)
	defer func() { cleanup(); sqlDB.Close() }()

	assert.NoError(t, db.MigrateChatMetadataLedger())
}

// TestMigrateChatMetadataLedger_SkipsBackfillWhenAttributionPresent covers the
// early return when the table is already standalone AND every row already
// carries attribution (a plain second startup).
func TestMigrateChatMetadataLedger_SkipsBackfillWhenAttributionPresent(t *testing.T) {
	sqlDB, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	_, err = sqlDB.Exec(`
		CREATE TABLE chat_metadata (
			message_id INTEGER PRIMARY KEY,
			model TEXT DEFAULT '',
			total_tokens INTEGER DEFAULT 0,
			project_id INTEGER DEFAULT 0,
			backend TEXT DEFAULT '',
			agent_id TEXT DEFAULT '',
			clawbench_session_id TEXT DEFAULT '',
			cost_session_total REAL DEFAULT 0,
			cost_cumulative INTEGER DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			role TEXT NOT NULL,
			content TEXT NOT NULL,
			session_id TEXT,
			backend TEXT NOT NULL DEFAULT 'claude',
			agent_id TEXT DEFAULT '',
			injected INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
			streaming INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)
	`)
	require.NoError(t, err)
	// Already attributed — nothing to backfill.
	_, err = sqlDB.Exec("INSERT INTO chat_metadata (message_id, project_id, backend, agent_id, clawbench_session_id) VALUES (1, 1, 'claude', 'a', 's1')")
	require.NoError(t, err)

	cleanup := store.SetDBForTest(sqlDB, sqlDB)
	defer func() { cleanup(); sqlDB.Close() }()

	assert.NoError(t, db.MigrateChatMetadataLedger())

	var projectID int64
	require.NoError(t, sqlDB.QueryRow("SELECT project_id FROM chat_metadata WHERE message_id = 1").Scan(&projectID))
	assert.Equal(t, int64(1), projectID, "already-attributed row must be untouched")
}

// TestMigrateChatMetadataLedger_OrphanRowsStayEmpty covers rows whose
// chat_history parent is already gone: they cannot be backfilled and must not
// be dropped by the rebuild.
func TestMigrateChatMetadataLedger_OrphanRowsStayEmpty(t *testing.T) {
	teardown := setupTestDBForLedgerMigration(t)
	defer teardown()

	// Insert a metadata row with no matching chat_history row. The legacy
	// schema enforces the FK, so temporarily disable enforcement to simulate a
	// row orphaned before enforcement existed.
	_, err := store.UnsafeDBForTest().Exec("PRAGMA foreign_keys = OFF")
	require.NoError(t, err)
	_, err = store.UnsafeDBForTest().Exec("INSERT INTO chat_metadata (message_id, total_tokens) VALUES (9999, 11)")
	require.NoError(t, err)
	_, err = store.UnsafeDBForTest().Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	require.NoError(t, db.MigrateChatMetadataLedger())

	var count int
	require.NoError(t, store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM chat_metadata WHERE message_id = 9999").Scan(&count))
	assert.Equal(t, 1, count, "orphan ledger row must survive the rebuild")

	var projectID int64
	require.NoError(t, store.UnsafeDBForTest().QueryRow("SELECT project_id FROM chat_metadata WHERE message_id = 9999").Scan(&projectID))
	assert.Zero(t, projectID, "orphan cannot be attributed")
}

// TestMigrateChatMetadataLedger_EmptyHistoryProjectNotRescanned guards the
// idempotency of the backfill: a row whose chat_history.project_path is itself
// empty cannot be attributed, so the predicate must exclude it rather than match
// it again on every startup.
func TestMigrateChatMetadataLedger_EmptyHistoryProjectNotRescanned(t *testing.T) {
	teardown := setupTestDBForLedgerMigration(t)
	defer teardown()

	res, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, backend, session_id, role, content, streaming) VALUES (0, 'claude', 's1', 'assistant', '{}', 0)",
	)
	require.NoError(t, err)
	msgID, _ := res.LastInsertId()
	_, err = store.UnsafeDBForTest().Exec("INSERT INTO chat_metadata (message_id, total_tokens) VALUES (?, 3)", msgID)
	require.NoError(t, err)

	require.NoError(t, db.MigrateChatMetadataLedger())

	var projectID int64
	require.NoError(t, store.UnsafeDBForTest().QueryRow("SELECT project_id FROM chat_metadata WHERE message_id = ?", msgID).Scan(&projectID))
	assert.Zero(t, projectID, "unattributable row stays empty")

	// The backfill predicate must now exclude this row (h.project_id == 0).
	var stillNeeds int
	require.NoError(t, store.UnsafeDBForTest().QueryRow(`
		SELECT COUNT(*) FROM chat_metadata m
		WHERE m.project_id = 0
		  AND EXISTS (SELECT 1 FROM chat_history h WHERE h.id = m.message_id AND h.project_id != 0)
	`).Scan(&stillNeeds))
	assert.Equal(t, 0, stillNeeds, "empty-project row must not be rescanned on later startups")
}
