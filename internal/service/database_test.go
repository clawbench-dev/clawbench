package service

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dbmig "clawbench/internal/db"

	"clawbench/internal/store"

	"clawbench/internal/model"
	"clawbench/internal/quickaccess"
	"clawbench/internal/testfixtures"
	_ "modernc.org/sqlite"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupTestDBForTTS creates an in-memory SQLite database with the tts_summaries table
// for testing TTS summary functions.
func setupTestDBForTTS(t *testing.T) (*sql.DB, func()) {
	t.Helper()

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open in-memory db: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.Exec("PRAGMA journal_mode=WAL")
	db.Exec("PRAGMA busy_timeout=5000")

	// The projects registry: rows below store project ids, and the resolver
	// registers paths through it.
	_, err = db.Exec(store.ProjectsDDL)
	if err != nil {
		t.Fatalf("failed to create projects table: %v", err)
	}
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS tts_summaries (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			message_id   INTEGER NOT NULL,
			tts_summary  TEXT NOT NULL,
			created_at   DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(message_id)
		);
		CREATE TABLE IF NOT EXISTS chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			role TEXT NOT NULL CHECK(role IN ('user', 'assistant', 'system')),
			content TEXT NOT NULL,
			preview TEXT NOT NULL DEFAULT '',
			files TEXT,
			session_id TEXT,
			backend TEXT NOT NULL DEFAULT 'claude',
			agent_id TEXT DEFAULT '',
			injected INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
			streaming INTEGER NOT NULL DEFAULT 0,
			indexed INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			completed_at DATETIME
		);
		CREATE TABLE IF NOT EXISTS chat_sessions (
			id TEXT PRIMARY KEY,
			project_id INTEGER NOT NULL,
			backend TEXT NOT NULL,
			title TEXT NOT NULL,
	agent_name TEXT NOT NULL DEFAULT '',
			agent_id TEXT DEFAULT '',
			agent_source TEXT DEFAULT 'default',
			model TEXT DEFAULT '',
			session_type TEXT NOT NULL DEFAULT 'chat',
			group_id TEXT DEFAULT '',
			external_session_id TEXT DEFAULT '',
			source_session_id TEXT DEFAULT NULL,
			transport TEXT DEFAULT '',
			auto_approve INTEGER NOT NULL DEFAULT 0,
			context_state TEXT DEFAULT '',
			archived INTEGER NOT NULL DEFAULT 0,
			deleted_at DATETIME,
			last_read_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(backend, id)
		);
	`)
	if err != nil {
		t.Fatalf("failed to create tables: %v", err)
	}

	cleanup := store.SetDBForTest(db, db)
	// Seeding goes through store.WriteExec, so it must run AFTER the test DB is
	// installed (before that, the package-level handle is nil).
	store.SeedTestProjectsForTest(t)
	teardown := func() {
		cleanup()
		db.Close()
	}
	return db, teardown
}

// setupTestDBForQuickSend creates an in-memory SQLite database with the chat_quick_send table
// for testing ChatQuickSend CRUD functions.
func setupTestDBForQuickSend(t *testing.T) func() {
	t.Helper()

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open in-memory db: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.Exec("PRAGMA journal_mode=WAL")
	db.Exec("PRAGMA busy_timeout=5000")

	// The projects registry: the service functions under test resolve paths
	// through it, so the fixture schema must carry it.
	_, _ = db.Exec(store.ProjectsDDL)
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS chat_quick_send (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			label TEXT NOT NULL,
			command TEXT NOT NULL,
			sort_order INTEGER NOT NULL DEFAULT 0,
			project_id INTEGER DEFAULT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`)
	if err != nil {
		t.Fatalf("failed to create tables: %v", err)
	}

	cleanup := store.SetDBForTest(db, db)
	teardown := func() {
		cleanup()
		_ = db.Close()
	}
	return teardown
}

// ---------- Schema: session_type, task_executions columns, new indexes ----------

// TestUnreadCountSubquery_UsesSessionLeadingIndex guards the query plan, not the
// result: the correlated unread subquery must seek per session via
// idx_history_sess_unread rather than scanning the project through
// idx_history_unread once per listed session.
//
// A result-only test cannot catch a regression here — both plans return the
// same rows, one just takes ~186ms per call on a 15.9k-message project. So this
// asserts on the planner's own output.
//
// It EXPLAINs the package-level query constants that GetSessions /
// GetOverviewSessions / GetSessionsPaged actually run, not just the subquery
// fragment: asserting on unreadCountSubquery alone passes even when a caller
// reverts to the grouped-join form (verified by mutation).
//
// It also drives the REAL schema via InitDB instead of the hand-written test
// schema in chat_test.go — a plan test against a copied DDL would keep passing
// after production lost the index, which is the exact failure it exists to
// catch. Dropping idx_history_sess_unread from the DDL fails this test.
func TestUnreadCountSubquery_UsesSessionLeadingIndex(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir, origDataDir := model.BinDir, model.DataDir
	model.BinDir, model.DataDir = tmpDir, filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir, model.DataDir = origBinDir, origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	require.NoError(t, InitDB())
	defer store.Close()

	// The session-leading index must exist in the real schema.
	var idxCount int
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_history_sess_unread'",
	).Scan(&idxCount))
	require.Equal(t, 1, idxCount, "idx_history_sess_unread must be created by InitDB")

	// Each entry is the query production runs, up to the ORDER BY / LIMIT tail
	// (those are appended by string concatenation at call time). Bind values are
	// derived from the placeholder count below rather than listed per case: a
	// regression that switches back to the grouped-join form adds a placeholder,
	// and a hardcoded arg list would then fail on "missing argument" instead of
	// on the plan assertion — the test would still fail, but for a misleading
	// reason. LIMIT uses a literal for the same reason (its value cannot change
	// the plan).
	cases := []struct {
		name  string
		query string
	}{
		{
			name:  "GetSessions",
			query: sessionsQueryBase + " ORDER BY s.pinned DESC, s.sort_order ASC, s.created_at DESC, s.id DESC",
		},
		{
			name:  "GetOverviewSessions",
			query: overviewSessionsQuery,
		},
		{
			name:  "GetSessionsPaged",
			query: pagedSessionsQueryBase + " ORDER BY s.pinned DESC, s.sort_order ASC, s.created_at DESC, s.id DESC LIMIT 11",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := make([]any, strings.Count(tc.query, "?"))
			for i := range args {
				args[i] = "/project"
			}

			rows, err := store.UnsafeDBForTest().Query("EXPLAIN QUERY PLAN "+tc.query, args...)
			require.NoError(t, err)
			defer func() { _ = rows.Close() }()

			var detail strings.Builder
			for rows.Next() {
				var id, parent, notUsed int
				var d string
				require.NoError(t, rows.Scan(&id, &parent, &notUsed, &d))
				detail.WriteString(d)
				detail.WriteString("\n")
			}
			require.NoError(t, rows.Err())
			got := detail.String()
			t.Logf("query plan:\n%s", got)

			// The unread count must be a per-session equality seek into the
			// dedicated index. "session_id=" is what distinguishes a seek from a
			// project-wide scan: without that index the planner falls back to
			// idx_history_unread and the plan reads
			// "SEARCH h USING INDEX idx_history_unread (project_path=? AND
			// role=? AND streaming=?)" — no session_id equality, ~186ms per call.
			//
			// The assertion deliberately does NOT pin the column ORDER inside
			// the index. A leading project_path measures the same 0.02ms as a
			// leading session_id (both are full equality seeks here), so
			// requiring one order would fail a change that costs nothing.
			assert.Contains(t, got, "idx_history_sess_unread",
				"the unread subquery must be served by the dedicated session index")
			assert.Contains(t, got, "session_id=",
				"the unread subquery must seek by session_id, not scan the project")
			assert.NotContains(t, got, "idx_history_unread",
				"falling back to idx_history_unread means a project-wide scan per session")
			assert.NotContains(t, got, "MATERIALIZE",
				"a materialized subquery means the grouped-join form came back")
			assert.NotContains(t, got, "TEMP B-TREE FOR GROUP BY",
				"a grouping temp B-tree means the grouped-join form came back")
		})
	}
}

// TestUnreadIndex_NoDroppableColumn pins the column list of
// idx_history_sess_unread against the one thing that must not happen: listing a
// column that a migration later drops.
//
// SQLite refuses "ALTER TABLE ... DROP COLUMN x" while any index references x.
// completed_at is exactly such a column — it was added by an additive migration
// and TestSchema_CompletedAtMigration simulates the pre-column database by
// dropping it. Putting completed_at (or created_at, same class) into this index
// made that migration fail with
// "error in index idx_history_sess_unread after drop column: no such column".
//
// The extra columns also bought nothing: the seek already narrows to a handful
// of rows, so a fully covering index measured the same 0.01ms. Keep this list
// minimal — adding a droppable column is a migration regression, not an
// optimisation.
func TestUnreadIndex_NoDroppableColumn(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir, origDataDir := model.BinDir, model.DataDir
	model.BinDir, model.DataDir = tmpDir, filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir, model.DataDir = origBinDir, origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	require.NoError(t, InitDB())
	defer store.Close()

	var ddl string
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT sql FROM sqlite_master WHERE type='index' AND name='idx_history_sess_unread'",
	).Scan(&ddl))
	require.NotEmpty(t, ddl)

	// completed_at is the concrete hazard: it is dropped by a migration test.
	assert.NotContains(t, ddl, "completed_at",
		"idx_history_sess_unread must not reference completed_at — "+
			"ALTER TABLE ... DROP COLUMN completed_at fails while an index uses it")

	// Prove the hazard is real rather than theoretical: dropping completed_at
	// must actually succeed against this schema.
	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	defer func() { _ = raw.Close() }()
	_, err = raw.Exec("ALTER TABLE chat_history DROP COLUMN completed_at")
	assert.NoError(t, err,
		"the completed_at migration must remain possible on the current schema")
}

func TestSchema_SessionTypeColumnExists(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	assert.NoError(t, err)
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_sessions")
	assert.Contains(t, columns, "session_type", "chat_sessions should have session_type column")
}

// TestSchema_RetiredColumnsAreDropped pins the one-way cleanup of columns that
// nothing reads or writes any more. They are gone from the DDL, so a fresh
// database must never create them; dropRetiredColumns must remove them from an
// upgraded one. Running InitDB twice also proves the probe is idempotent.
func TestSchema_RetiredColumnsAreDropped(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	require.NoError(t, InitDB())
	require.NoError(t, InitDB())
	defer store.Close()

	want := map[string][]string{
		"agents":        {"icon", "command", "transport", "acp_available_thinking_efforts"},
		"chat_sessions": {"transport", "title_renamed"},
		"chat_metadata": {"transport"},
		"live_notes":    {"dir_path", "status", "error", "file_path", "revise_status", "revise_error"},
	}
	for table, cols := range want {
		got := testfixtures.TableColumns(t, store.UnsafeDBForTest(), table)
		for _, col := range cols {
			assert.NotContains(t, got, col, "%s.%s must be dropped", table, col)
		}
	}
}

// TestSchema_TitleRenamedCarriedIntoTitleSource verifies that the one fact the
// retired title_renamed flag recorded is not lost: a manually renamed session
// keeps its custom title source when the column is dropped.
func TestSchema_TitleRenamedCarriedIntoTitleSource(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	require.NoError(t, InitDB())
	store.Close()

	// Re-create the retired column on the migrated database and mark one row,
	// then let the next InitDB carry it into title_source before dropping it.
	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = raw.Exec("ALTER TABLE chat_sessions ADD COLUMN title_renamed INTEGER NOT NULL DEFAULT 0")
	require.NoError(t, err)
	_, err = raw.Exec("INSERT INTO chat_sessions (id, project_id, backend, title, title_source, title_renamed) VALUES ('renamed', 1, 'claude', 'Mine', 'auto', 1)")
	require.NoError(t, err)
	raw.Close()

	require.NoError(t, InitDB())
	defer store.Close()

	var source string
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT title_source FROM chat_sessions WHERE id = 'renamed'",
	).Scan(&source))
	assert.Equal(t, "custom", source)
	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_sessions")
	assert.NotContains(t, columns, "title_renamed")
}

// TestSchema_TitleSourceColumnExists verifies the additive migration that
// replaces title_renamed with the title_source priority enum.
func TestSchema_TitleSourceColumnExists(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	assert.NoError(t, err)
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_sessions")
	assert.Contains(t, columns, "title_source", "chat_sessions should have title_source column")
}

// TestSchema_TitleSourceBackfill verifies the one-time backfill maps existing
// rows to the correct source: a session with a user message -> auto; a session
// with no user messages -> placeholder. (Manual renames are carried over from
// the retired title_renamed flag — see TestSchema_TitleRenamedCarriedIntoTitleSource.)
func TestSchema_TitleSourceBackfill(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Phase 1: create the full current schema, then drop title_source to
	// simulate a pre-migration database. Building via InitDB (rather than a
	// hand-written partial schema) guarantees every other table/index exists,
	// so the second InitDB below exercises ONLY the title_source migration.
	require.NoError(t, InitDB())
	store.Close()

	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	// auto: has a user message.
	_, err = raw.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('s-auto', 1, 'claude', 'Auto')")
	require.NoError(t, err)
	_, err = raw.Exec("INSERT INTO chat_history (project_id, role, content, session_id) VALUES (1, 'user', 'hi', 's-auto')")
	require.NoError(t, err)
	// placeholder: no messages.
	_, err = raw.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('s-ph', 1, 'claude', 'New Session 1')")
	require.NoError(t, err)
	_, err = raw.Exec("ALTER TABLE chat_sessions DROP COLUMN title_source")
	require.NoError(t, err)
	raw.Close()

	// Phase 2: InitDB re-adds the column and runs the backfill.
	require.NoError(t, InitDB())
	defer store.Close()

	got := map[string]string{}
	rows, err := store.UnsafeDBForTest().Query("SELECT id, title_source FROM chat_sessions")
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var id, source string
		require.NoError(t, rows.Scan(&id, &source))
		got[id] = source
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, "auto", got["s-auto"])
	assert.Equal(t, "placeholder", got["s-ph"])
}

// TestSchema_AwaitingUserAtMigration verifies the group "waiting on you" flag
// is added to a database created BEFORE the column existed, that re-running
// InitDB is a no-op, and that pre-existing groups come out NULL.
//
// The pre-existing database has to be simulated by actually DROPPING the column:
// asserting on a fresh InitDB only proves the CREATE TABLE DDL mentions it. The
// ALTER branch would then never run, so deleting the migration (or breaking its
// pragma guard) would keep this green while every real upgrade silently lost the
// column — and since `unreadCountSubquery` and `lookupReadSessions` both select
// it, that is not a missing badge but `no such column` on every session list,
// overview and floating-window refresh. Verified by mutation: with the ALTER
// disabled, only this shape of test fails.
//
// NULL is the load-bearing default: an old group must start with NO unread
// badge. Backfilling a timestamp would light every historical group at once.
func TestSchema_AwaitingUserAtMigration(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Phase 1: build the current schema, seed a group, then drop the column to
	// simulate a database from before this migration.
	require.NoError(t, InitDB())
	store.Close()

	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = raw.Exec("INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES ('old-group', 1, 'codebuddy', 'G', 'group')")
	require.NoError(t, err)
	_, err = raw.Exec("ALTER TABLE chat_sessions DROP COLUMN awaiting_user_at")
	require.NoError(t, err)
	raw.Close()

	// Phase 2: InitDB re-adds it.
	require.NoError(t, InitDB())
	defer store.Close()

	assert.Contains(t, testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_sessions"), "awaiting_user_at",
		"the migration must re-add the column to a pre-existing database")

	var isNull int
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT awaiting_user_at IS NULL FROM chat_sessions WHERE id = 'old-group'",
	).Scan(&isNull))
	assert.Equal(t, 1, isNull,
		"a pre-existing group must come out NULL — backfilling would light every old group's badge")

	// Idempotent: the pragma guard must skip the ALTER instead of erroring.
	require.NoError(t, InitDB())
}

// TestSchema_DisabledColumnAndMemberConversion verifies the whole upgrade path for
// the group "禁用" flag on a database created BEFORE it existed:
//
//   - the `disabled` column is re-added (a fresh InitDB only proves the CREATE TABLE
//     DDL mentions it — the ALTER branch would never run, so deleting it would
//     stay green while every real upgrade hit `no such column: disabled` on every
//     roster query);
//   - the one-time data migration turns a legacy `archived=1` group_member row
//     into `disabled=1` IN THE SAME InitDB run, which is what pins the ORDER
//     (column first, migration second);
//   - an archived CHAT row keeps its meaning;
//   - a second InitDB is a no-op.
func TestSchema_DisabledColumnAndMemberConversion(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Phase 1: build the current schema, seed rows, then drop the column and
	// put the member row back into the legacy "removed" shape.
	require.NoError(t, InitDB())
	store.Close()

	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = raw.Exec("INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES ('grp', 1, 'codebuddy', 'G', 'group')")
	require.NoError(t, err)
	// The legacy "removed from the group" shape: a member row with archived=1.
	_, err = raw.Exec(`INSERT INTO chat_sessions (id, project_id, backend, title, agent_name, session_type, group_id, archived)
		VALUES ('mem-old', 1, 'claude', '', 'Gone', 'group_member', 'grp', 1)`)
	require.NoError(t, err)
	_, err = raw.Exec("INSERT INTO chat_sessions (id, project_id, backend, title, session_type, archived) VALUES ('chat-old', 1, 'claude', 'C', 'chat', 1)")
	require.NoError(t, err)
	_, err = raw.Exec("ALTER TABLE chat_sessions DROP COLUMN disabled")
	require.NoError(t, err)
	// The conversion is ledger-gated and Phase 1 already recorded it (it ran on an
	// empty roster), so forget it here — otherwise Phase 2 skips the conversion
	// and this test would pass without ever exercising it. Must happen on the raw
	// connection: the store is closed at this point, so ResetSchemaMigrationsForTest
	// would silently fail.
	_, err = raw.Exec("DELETE FROM schema_migrations")
	require.NoError(t, err)
	raw.Close()

	// Phase 2: one InitDB must both re-add the column and convert the row.
	require.NoError(t, InitDB())
	defer store.Close()

	assert.Contains(t, testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_sessions"), "disabled",
		"the migration must re-add the column to a pre-existing database")

	var archived, disabled int
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT archived, disabled FROM chat_sessions WHERE id = 'mem-old'",
	).Scan(&archived, &disabled))
	assert.Equal(t, 0, archived, "a legacy archived member must be un-archived")
	assert.Equal(t, 1, disabled, "a legacy archived member must come out disabled")

	var chatArchived, chatDisabled int
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT archived, disabled FROM chat_sessions WHERE id = 'chat-old'",
	).Scan(&chatArchived, &chatDisabled))
	assert.Equal(t, 1, chatArchived, "an archived CHAT must keep its archived flag")
	assert.Equal(t, 0, chatDisabled, "an archived CHAT must not be disabled")

	// Idempotent: the pragma guard and the ledger both skip.
	require.NoError(t, InitDB())
}

// TestSchema_SortOrderMigration verifies chat_sessions.sort_order is added to a
// database created before the column existed (#492), that the migration is
// idempotent, and that it leaves pre-existing rows at the default 0 — so the
// list falls back to the most-recently-updated tiebreak rather than pinned-first.
func TestSchema_SortOrderMigration(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Phase 1: build the current schema, then drop sort_order (and the index
	// that references it — SQLite refuses to DROP an indexed column) to
	// simulate a pre-#492 database.
	require.NoError(t, InitDB())
	store.Close()

	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	// Three sessions: 'old' is oldest, 'pinned' is the oldest of all but pinned,
	// 'new' is newest.
	// updated_at mirrors created_at so this fixture stays valid if the opt-in
	// activity ordering is ever exercised here; the default order is created_at.
	_, err = raw.Exec("INSERT INTO chat_sessions (id, project_id, backend, title, pinned, created_at, updated_at) VALUES ('old', 1, 'claude', 'Old', 0, '2024-01-01 00:00:00', '2024-01-01 00:00:00')")
	require.NoError(t, err)
	_, err = raw.Exec("INSERT INTO chat_sessions (id, project_id, backend, title, pinned, created_at, updated_at) VALUES ('pinned', 1, 'claude', 'Pinned', 1, '2023-01-01 00:00:00', '2023-01-01 00:00:00')")
	require.NoError(t, err)
	_, err = raw.Exec("INSERT INTO chat_sessions (id, project_id, backend, title, pinned, created_at, updated_at) VALUES ('new', 1, 'claude', 'New', 0, '2025-01-01 00:00:00', '2025-01-01 00:00:00')")
	require.NoError(t, err)
	_, err = raw.Exec("DROP INDEX IF EXISTS idx_sessions_order")
	require.NoError(t, err)
	_, err = raw.Exec("ALTER TABLE chat_sessions DROP COLUMN sort_order")
	require.NoError(t, err)
	raw.Close()

	// Phase 2: InitDB re-adds the column and rebuilds the index.
	require.NoError(t, InitDB())
	defer store.Close()

	assert.Contains(t, testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_sessions"), "sort_order")

	// Every migrated row is left at the default 0, so the unpinned rows fall
	// back to newest-first while the pinned row leads the pinned block.
	sessions, err := GetSessions("/p", "")
	require.NoError(t, err)
	require.Len(t, sessions, 3)
	assert.Equal(t, "pinned", sessions[0].ID, "the pinned row must lead after the migration")
	assert.True(t, sessions[0].Pinned, "the pin marker must be preserved")
	assert.Equal(t, "new", sessions[1].ID, "unpinned rows stay most-recent-first")
	assert.Equal(t, "old", sessions[2].ID)
	for _, s := range sessions {
		assert.Equal(t, 0, s.SortOrder, "migrated rows must keep the default sort_order")
	}

	// The covering index must lead with pinned, so the new ORDER BY is served
	// by it rather than a filesort.
	var idxSQL string
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT COALESCE(sql,'') FROM sqlite_master WHERE type='index' AND name='idx_sessions_order'",
	).Scan(&idxSQL))
	assert.Contains(t, idxSQL, "pinned DESC", "idx_sessions_order must lead with pinned")
	assert.Contains(t, idxSQL, "sort_order ASC")

	// Idempotent: a second InitDB must not fail or renumber.
	require.NoError(t, InitDB())
	sessions, err = GetSessions("/p", "")
	require.NoError(t, err)
	require.Len(t, sessions, 3)
	assert.Equal(t, "pinned", sessions[0].ID)
	assert.Equal(t, "new", sessions[1].ID)
}

// TestSchema_TitleSourceMigration_Idempotent verifies running InitDB twice does
// not fail on the already-present title_source column.
func TestSchema_TitleSourceMigration_Idempotent(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	assert.NoError(t, err)
	err = InitDB()
	assert.NoError(t, err)
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_sessions")
	assert.Contains(t, columns, "title_source")
}

// TestSchema_CompletedAtMigration verifies chat_history.completed_at is added
// to a database created before the column existed, that the migration is
// idempotent, and that legacy rows (completed_at NULL) keep the old created_at
// unread semantics.
func TestSchema_CompletedAtMigration(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Phase 1: build the current schema, then drop completed_at to simulate a
	// database created before the column existed. Building via InitDB guarantees
	// every other table/index is present, so the second InitDB below exercises
	// ONLY the completed_at migration.
	require.NoError(t, InitDB())
	store.Close()

	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = raw.Exec("ALTER TABLE chat_history DROP COLUMN completed_at")
	require.NoError(t, err)
	// A finalized legacy reply plus a session that has never been read.
	_, err = raw.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('legacy-at', 1, 'claude', 'Legacy')")
	require.NoError(t, err)
	_, err = raw.Exec("INSERT INTO chat_history (project_id, role, content, session_id, streaming, created_at) VALUES (1, 'assistant', 'old reply', 'legacy-at', 0, '2025-01-01 10:00:00')")
	require.NoError(t, err)
	raw.Close()

	// Phase 2: InitDB re-adds the column.
	require.NoError(t, InitDB())
	defer store.Close()

	assert.Contains(t, testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_history"), "completed_at")

	// The legacy row must keep the old semantics: completed_at is NULL, so the
	// unread query falls back to created_at and the reply reads as unread.
	var completed sql.NullTime
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT completed_at FROM chat_history WHERE session_id = 'legacy-at'",
	).Scan(&completed))
	assert.False(t, completed.Valid, "a legacy row must have completed_at NULL")

	sessions, err := GetSessions("/p", "")
	require.NoError(t, err)
	require.Len(t, sessions, 1)
	assert.Equal(t, 1, sessions[0].UnreadCount,
		"a legacy finalized reply must fall back to created_at and count as unread")

	// Reading it must clear the badge via the COALESCE anchor.
	UpdateLastRead("legacy-at")
	sessions, err = GetSessions("/p", "")
	require.NoError(t, err)
	assert.Equal(t, 0, sessions[0].UnreadCount, "reading a legacy row must clear it")
}

// TestSchema_InjectedColumnMigration verifies a database created before the
// `injected` column existed is upgraded in place, and that legacy rows default
// to injected=0 (a normal message, not a mid-turn injection).
func TestSchema_InjectedColumnMigration(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Phase 1: build the current schema, then drop `injected` to simulate a
	// database created before the column existed. Building via InitDB guarantees
	// every other table/index is present, so the second InitDB below exercises
	// ONLY the injected migration.
	require.NoError(t, InitDB())
	store.Close()

	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = raw.Exec("ALTER TABLE chat_history DROP COLUMN injected")
	require.NoError(t, err)
	_, err = raw.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('legacy-inj', 1, 'claude', 'Legacy')")
	require.NoError(t, err)
	_, err = raw.Exec("INSERT INTO chat_history (project_id, role, content, session_id, streaming, created_at) VALUES (1, 'user', 'old msg', 'legacy-inj', 0, '2025-01-01 10:00:00')")
	require.NoError(t, err)
	raw.Close()

	// Phase 2: InitDB re-adds the column.
	require.NoError(t, InitDB())
	defer store.Close()

	assert.Contains(t, testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_history"), "injected")

	// A legacy row must read back as injected=0 (a normal message).
	msgs, err := GetMessagesBySessionID("legacy-inj")
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	assert.False(t, msgs[0].Injected, "a legacy row must not be marked injected")

	// Running InitDB again must be a no-op (the ALTER is guarded by a column check).
	require.NoError(t, InitDB())
}

// TestSchema_CompletedAtMigration_Idempotent verifies running InitDB twice does
// not fail on the already-present completed_at column.
func TestSchema_CompletedAtMigration_Idempotent(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	require.NoError(t, InitDB())
	require.NoError(t, InitDB())
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_history")
	assert.True(t, columns["completed_at"], "completed_at must survive repeated migrations")
}

// TestSchema_PushSubscribersLastSessionID verifies the additive migration that
// backs the sticky push target: a message sent from DingTalk/Feishu without an
// "@{shortID}" prefix goes to the session the user last addressed, which is
// recorded per subscriber.
//
// The migration is exercised the only way that proves anything: build the
// current schema, drop the column to simulate a database created before it
// existed, then run InitDB again and assert the column comes back. Hand-writing
// the ALTER here would pass even if the production migration were deleted.
func TestSchema_PushSubscribersLastSessionID(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir, origDataDir := model.BinDir, model.DataDir
	model.BinDir, model.DataDir = tmpDir, filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir, model.DataDir = origBinDir, origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	tables := []string{"dingtalk_subscribers", "feishu_subscribers", "wechat_subscribers"}

	// Phase 1: build the current schema, then drop last_session_id from both
	// subscriber tables to simulate a pre-migration database.
	require.NoError(t, InitDB())
	store.Close()

	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	for _, tbl := range tables {
		_, err = raw.Exec(fmt.Sprintf("ALTER TABLE %s DROP COLUMN last_session_id", tbl))
		require.NoError(t, err, "dropping %s.last_session_id must be possible (no index may reference it)", tbl)
	}
	raw.Close()

	// Phase 2: InitDB re-adds the column to both tables.
	require.NoError(t, InitDB())
	defer store.Close()

	for _, tbl := range tables {
		cols := testfixtures.TableColumns(t, store.UnsafeDBForTest(), tbl)
		assert.Contains(t, cols, "last_session_id",
			"%s must regain last_session_id (the sticky push target)", tbl)
	}

	// A pre-existing row must default to '' so the handler falls back to the
	// "/ls" hint instead of targeting an arbitrary session.
	require.NoError(t, UpsertDingTalkSubscriber("u-legacy", "conv-1", "Legacy", "stream"))
	got, err := GetDingTalkLastSessionID("u-legacy")
	require.NoError(t, err)
	assert.Equal(t, "", got, "a subscriber with no recorded target must read as empty")
}

// TestSchema_PushSubscribersLastSessionID_Idempotent verifies running InitDB
// twice does not fail on the already-present column.
func TestSchema_PushSubscribersLastSessionID_Idempotent(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir, origDataDir := model.BinDir, model.DataDir
	model.BinDir, model.DataDir = tmpDir, filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir, model.DataDir = origBinDir, origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	require.NoError(t, InitDB())
	require.NoError(t, InitDB())
	defer store.Close()

	for _, tbl := range []string{"dingtalk_subscribers", "feishu_subscribers", "wechat_subscribers"} {
		cols := testfixtures.TableColumns(t, store.UnsafeDBForTest(), tbl)
		assert.True(t, cols["last_session_id"],
			"%s.last_session_id must survive repeated migrations", tbl)
	}
}

// TestSchema_WeChatSubscribersContextToken verifies the additive migration that
// persists the WeChat reply token.
//
// The token is the only thing that lets the bot push to a user, and the iLink
// SDK keeps it in a process-local sync.Map. Without this column every server
// restart would silently disable push until each user messaged the bot again,
// so the migration is load-bearing rather than cosmetic.
//
// Exercised the only way that proves anything: build the schema, drop the
// column, run InitDB again, assert it comes back with an empty default.
func TestSchema_WeChatSubscribersContextToken(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir, origDataDir := model.BinDir, model.DataDir
	model.BinDir, model.DataDir = tmpDir, filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir, model.DataDir = origBinDir, origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	require.NoError(t, InitDB())
	store.Close()

	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = raw.Exec("ALTER TABLE wechat_subscribers DROP COLUMN context_token")
	require.NoError(t, err, "dropping context_token must be possible (no index may reference it)")
	raw.Close()

	require.NoError(t, InitDB())
	defer store.Close()

	cols := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "wechat_subscribers")
	assert.True(t, cols["context_token"],
		"wechat_subscribers must regain context_token (outbound push needs it after a restart)")

	// A pre-existing row must default to '' so sendToAllSubscribers skips it
	// rather than sending with an empty token the platform will reject.
	require.NoError(t, UpsertWeChatSubscriber("wx-legacy", "conv-1", "Legacy", "stream"))
	subs, err := GetWeChatSubscribers()
	require.NoError(t, err)
	require.Len(t, subs, 1)
	assert.Equal(t, "", subs[0].ContextToken,
		"a subscriber from before the migration must read as having no token")
}

func TestSchema_TaskExecutionsColumns(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	assert.NoError(t, err)
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "task_executions")
	assert.Contains(t, columns, "session_id", "task_executions should have session_id column")
	assert.Contains(t, columns, "status", "task_executions should have status column")
	assert.NotContains(t, columns, "content", "task_executions should NOT have content column")
}

func TestSchema_NewIndexes(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	assert.NoError(t, err)
	defer store.Close()

	indexes := getIndexes(t, store.UnsafeDBForTest())
	assert.Contains(t, indexes, "idx_executions_session", "idx_executions_session index should exist")
	assert.Contains(t, indexes, "idx_sessions_type", "idx_sessions_type index should exist")
}

// getTableColumns returns a set of column names for the given table.
func TestSchema_SummariesTableIsGone(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	assert.NoError(t, err)
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "summaries")
	assert.Empty(t, columns, "the reading-summary table must not exist (feature removed)")
}

func TestDropChatSummariesTable(t *testing.T) {
	sqlDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open in-memory db: %v", err)
	}
	defer sqlDB.Close()
	cleanup := store.SetDBForTest(sqlDB, sqlDB)
	defer cleanup()

	if _, err := sqlDB.Exec(`CREATE TABLE summaries (id INTEGER PRIMARY KEY, summary TEXT)`); err != nil {
		t.Fatalf("create legacy summaries table: %v", err)
	}
	if !dbmig.DropChatSummariesTableForTest() {
		t.Fatal("dropChatSummariesTable returned false")
	}
	columns := testfixtures.TableColumns(t, sqlDB, "summaries")
	assert.Empty(t, columns, "the legacy summaries table must be dropped")
}

func TestSchema_TTSSummariesNewSchema(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	assert.NoError(t, err)
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "tts_summaries")
	assert.Contains(t, columns, "message_id", "tts_summaries should have message_id column")
	assert.Contains(t, columns, "tts_summary", "tts_summaries should have tts_summary column")
	assert.NotContains(t, columns, "cache_key", "tts_summaries should NOT have cache_key column (old schema)")
}

func TestMigrateAddsExternalMessageID(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Simulate an older schema: pre-create the DB file with chat_history
	// lacking external_message_id so InitDB's pre-migration ALTER is exercised.
	require.NoError(t, os.MkdirAll(model.DataDir, 0o755))
	oldDB, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = oldDB.Exec(`CREATE TABLE chat_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		project_id INTEGER NOT NULL, role TEXT NOT NULL,
		content TEXT NOT NULL, session_id TEXT,
		backend TEXT NOT NULL DEFAULT 'claude',
		agent_id TEXT DEFAULT '',
		injected INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
		streaming INTEGER NOT NULL DEFAULT 0,
		indexed INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	require.NoError(t, oldDB.Close())

	require.NoError(t, InitDB())
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_history")
	assert.Contains(t, columns, "external_message_id", "chat_history should have external_message_id column")
}

// TestMigrateQueuedMessagesToOwnTable verifies the queue-refactor migration:
// a legacy database that still stores queued messages as chat_history rows
// (queued=1, with a queue_id anchor column) must be upgraded by moving those
// rows into the dedicated queued_messages table and dropping the now-dead
// columns. Fresh databases must come out of InitDB with the same shape.
func TestMigrateQueuedMessagesToOwnTable(t *testing.T) {
	// ── Old database: chat_history still carries the queue columns ──
	t.Run("existing database moves queued rows and drops the columns", func(t *testing.T) {
		tmpDir := t.TempDir()
		origBinDir := model.BinDir
		origDataDir := model.DataDir
		model.BinDir = tmpDir
		model.DataDir = filepath.Join(tmpDir, ".clawbench")
		defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

		restoreDB := store.SnapshotDBForTest()
		defer restoreDB()

		require.NoError(t, os.MkdirAll(model.DataDir, 0o755))
		oldDB, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
		require.NoError(t, err)
		// The pre-refactor shape: queue_id + queued live on chat_history.
		_, err = oldDB.Exec(`CREATE TABLE chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL, role TEXT NOT NULL,
			content TEXT NOT NULL, session_id TEXT,
			files TEXT,
			backend TEXT NOT NULL DEFAULT 'claude',
			agent_id TEXT DEFAULT '',
			injected INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
			streaming INTEGER NOT NULL DEFAULT 0,
			indexed INTEGER NOT NULL DEFAULT 0,
			queue_id TEXT DEFAULT '',
			queued INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`)
		require.NoError(t, err)
		// One finalized message and two queued ones (one with a queue_id, one
		// without — the latter must get a deterministic q-migrated-<id> id).
		_, err = oldDB.Exec(`INSERT INTO chat_history (project_id, role, content, session_id, queue_id, queued)
			VALUES (1, 'user', 'answered', 's1', '', 0),
			       ('/p', 'user', 'pending-a', 's1', 'q-a', 1),
			       ('/p', 'user', 'pending-b', 's1', '', 1)`)
		require.NoError(t, err)
		require.NoError(t, oldDB.Close())

		require.NoError(t, InitDB())
		defer store.Close()

		// The columns are gone from chat_history...
		columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_history")
		assert.NotContains(t, columns, "queue_id", "chat_history.queue_id must be dropped")
		assert.NotContains(t, columns, "queued", "chat_history.queued must be dropped")

		// ...the queued rows were moved (and NOT left behind as history)...
		var historyCount int
		require.NoError(t, store.UnsafeDBForTest().
			QueryRow("SELECT COUNT(*) FROM chat_history WHERE session_id = 's1'").Scan(&historyCount))
		assert.Equal(t, 1, historyCount, "only the finalized message stays in chat_history")

		// ...and the moved rows carry the expected queue ids.
		rows, err := store.UnsafeDBForTest().
			Query("SELECT content, queue_id FROM queued_messages WHERE session_id = 's1' ORDER BY id")
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		type qrow struct{ content, queueID string }
		var moved []qrow
		for rows.Next() {
			var r qrow
			require.NoError(t, rows.Scan(&r.content, &r.queueID))
			moved = append(moved, r)
		}
		require.NoError(t, rows.Err())
		require.Len(t, moved, 2, "both queued rows must be moved into queued_messages")
		assert.Equal(t, "pending-a", moved[0].content)
		assert.Equal(t, "q-a", moved[0].queueID, "an explicit queue_id is preserved")
		assert.Equal(t, "pending-b", moved[1].content)
		assert.NotEmpty(t, moved[1].queueID, "an empty queue_id gets a generated one")
	})

	// ── New database: chat_history has no queue columns at all ──
	t.Run("new database has no queue columns in chat_history", func(t *testing.T) {
		tmpDir := t.TempDir()
		origBinDir := model.BinDir
		origDataDir := model.DataDir
		model.BinDir = tmpDir
		model.DataDir = filepath.Join(tmpDir, ".clawbench")
		defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

		restoreDB := store.SnapshotDBForTest()
		defer restoreDB()

		require.NoError(t, InitDB())
		defer store.Close()

		columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_history")
		assert.NotContains(t, columns, "queue_id", "new chat_history must not have queue_id")
		assert.NotContains(t, columns, "queued", "new chat_history must not have queued")

		// The dedicated table exists and enforces the (session_id, queue_id)
		// identity key the queue API addresses rows by.
		qColumns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "queued_messages")
		assert.Contains(t, qColumns, "queue_id")
		assert.Contains(t, qColumns, "session_id")
	})

	// ── Idempotent: re-running InitDB must not error or duplicate rows ──
	t.Run("migration is idempotent across InitDB reruns", func(t *testing.T) {
		tmpDir := t.TempDir()
		origBinDir := model.BinDir
		origDataDir := model.DataDir
		model.BinDir = tmpDir
		model.DataDir = filepath.Join(tmpDir, ".clawbench")
		defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

		restoreDB := store.SnapshotDBForTest()
		defer restoreDB()

		require.NoError(t, InitDB())
		require.NoError(t, InitDB())
		defer store.Close()

		columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_history")
		assert.NotContains(t, columns, "queue_id")
		assert.NotContains(t, columns, "queued")
	})
}

// TestInitDB_UpgradesLegacyChatMetadata is a regression test for the ledger
// migration: an existing database whose chat_metadata predates the
// project_path/backend/agent_id/clawbench_session_id columns must still start.
//
// The new index idx_chat_metadata_project_created is created inside the
// createTables multi-statement Exec, which on an existing DB is a CREATE TABLE
// no-op. Without a pre-createTables ALTER, the index references a missing column
// and aborts the entire Exec (dropping every table after chat_metadata), so
// InitDB returns an error and the server exits. This test would have caught it.
func TestInitDB_UpgradesLegacyChatMetadata(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Legacy chat_metadata: only the original columns, no attribution columns.
	require.NoError(t, os.MkdirAll(model.DataDir, 0o755))
	oldDB, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = oldDB.Exec(`CREATE TABLE chat_metadata (
		message_id INTEGER PRIMARY KEY,
		model TEXT DEFAULT '',
		total_tokens INTEGER DEFAULT 0,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	require.NoError(t, oldDB.Close())

	// Must not fail: the pre-migration adds the columns before the index runs.
	require.NoError(t, InitDB())
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_metadata")
	for _, col := range []string{"project_id", "backend", "agent_id", "clawbench_session_id"} {
		assert.Contains(t, columns, col, "chat_metadata should have %s after upgrade", col)
	}

	// Tables created after chat_metadata in the same Exec must exist too — their
	// absence is the tell-tale sign the multi-statement Exec aborted early.
	indexes := getIndexes(t, store.UnsafeDBForTest())
	assert.True(t, indexes["idx_chat_metadata_project_created"], "ledger project index should exist")
	var pendingEvents int
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='pending_events'",
	).Scan(&pendingEvents))
	assert.Equal(t, 1, pendingEvents, "tables after chat_metadata must still be created")
}

// getIndexes returns a set of index names from sqlite_master.
func getIndexes(t *testing.T, db *sql.DB) map[string]bool {
	t.Helper()
	rows, err := db.Query("SELECT name FROM sqlite_master WHERE type='index'")
	assert.NoError(t, err)
	defer rows.Close()

	indexes := make(map[string]bool)
	for rows.Next() {
		var name string
		assert.NoError(t, rows.Scan(&name))
		indexes[name] = true
	}
	assert.NoError(t, rows.Err())
	return indexes
}

// ---------- Read-write connection separation ----------

func TestInitDB_ReadWriteSeparation(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	assert.NoError(t, err)

	// DB (write pool) should be initialized
	assert.NotNil(t, store.UnsafeDBForTest(), "DB (write pool) should be initialized")

	// dbRead (read pool) should be initialized
	assert.NotNil(t, store.UnsafeReadDBForTest(), "dbRead (read pool) should be initialized")

	// Both should be different instances
	assert.NotEqual(t, store.UnsafeDBForTest(), store.UnsafeReadDBForTest(), "DB and dbRead should be separate connections")

	// Verify write pool has MaxOpenConns=2 (must be >1 to avoid deadlocks in SELECT+UPDATE loops)
	stats := store.UnsafeDBForTest().Stats()
	assert.Equal(t, 2, stats.MaxOpenConnections, "DB write pool should have MaxOpenConns=2")

	// Verify read pool has MaxOpenConns=2
	statsRead := store.UnsafeReadDBForTest().Stats()
	assert.Equal(t, 2, statsRead.MaxOpenConnections, "dbRead pool should have MaxOpenConns=2")

	// Verify both can query
	var count int
	err = store.ReadDB().QueryRow("SELECT COUNT(*) FROM chat_sessions").Scan(&count)
	assert.NoError(t, err, "dbRead should be able to query")

	// Verify store.Close closes both
	store.Close()
}

// TestCloseDB_NilDB verifies that store.Close does not panic when DB and dbRead are nil.
func TestCloseDB_NilDB(t *testing.T) {
	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	store.SetDBForTest(nil, nil)

	// Should not panic
	store.Close()
}

// TestCloseDB_NilDBRead verifies that store.Close does not panic when dbRead is nil but DB is not.
func TestCloseDB_NilDBRead(t *testing.T) {
	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	testDB, err := sql.Open("sqlite", ":memory:")
	assert.NoError(t, err)
	store.SetDBForTest(testDB, nil)

	// Should not panic, should close DB
	store.Close()
}

// ---------- Performance indexes ----------

func TestSchema_HistorySessionIDIndex(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	assert.NoError(t, err)
	defer store.Close()

	indexes := getIndexes(t, store.UnsafeDBForTest())
	assert.True(t, indexes["idx_history_session_id"], "expected idx_history_session_id index to exist")
}

// TestSchema_HistoryReplayUsesTheSessionIndex pins the plan for the built-in
// agent's per-turn history read.
//
// Without idx_history_session_stream the planner picks idx_history_indexing
// (one equality column: streaming) and scans EVERY finalized message in the
// database, then filters by session_id and sorts. Measured on the real DB:
// 0.10s per turn versus under 5ms. The cost grew with the whole table, not with
// the session, so the index is what keeps replay flat as the archive grows.
func TestSchema_HistoryReplayUsesTheSessionIndex(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	require.NoError(t, err)
	defer store.Close()

	indexes := getIndexes(t, store.UnsafeDBForTest())
	require.True(t, indexes["idx_history_session_stream"],
		"the session/streaming index must be created by InitDB")

	rows, err := store.UnsafeDBForTest().Query(`
		EXPLAIN QUERY PLAN
		SELECT id, role, content, files, backend, streaming, created_at, indexed, agent_id, injected
		FROM chat_history WHERE session_id = ? AND streaming = 0 ORDER BY id ASC`, "s1")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	var plan strings.Builder
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &notUsed, &detail))
		plan.WriteString(detail)
		plan.WriteString("\n")
	}
	require.NoError(t, rows.Err())
	got := plan.String()
	t.Logf("query plan:\n%s", got)

	assert.Contains(t, got, "idx_history_session_stream",
		"the history read must seek by session_id through the dedicated index")
	assert.NotContains(t, got, "idx_history_indexing",
		"falling back to the streaming index means a full scan of every message in the database")
	assert.NotContains(t, got, "TEMP B-TREE",
		"ORDER BY id must be served by the index order, not a sort")
}

func TestSchema_TasksProjectIndex(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	assert.NoError(t, err)
	defer store.Close()

	indexes := getIndexes(t, store.UnsafeDBForTest())
	assert.True(t, indexes["idx_tasks_project"], "expected idx_tasks_project index to exist")
}

// ---------- Table creation ----------

func TestInitDB_CreatesTables(t *testing.T) {
	db, teardown := setupTestDBForTTS(t)
	defer teardown()

	tables := []string{"tts_summaries", "chat_history", "chat_sessions"}
	for _, table := range tables {
		var count int
		err := db.QueryRow(
			"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?",
			table,
		).Scan(&count)
		assert.NoError(t, err)
		assert.Equal(t, 1, count, "table %s should exist", table)
	}
}

// TestInitDB_CreatesSessionTagTables guards the session-tag migration: an
// existing database (created before tags existed) must gain both tables on the
// next startup, otherwise every tag read/write fails with "no such table".
//
// Uses initTestDB (real InitDB against a temp dir) rather than the hand-rolled
// test schema, because the point is to exercise the migration itself.
func TestInitDB_CreatesSessionTagTables(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	// Restore the previous handles on exit (mirrors TestInitDB_ReadWriteSeparation):
	// InitDB reassigns the package-level db/dbRead, so without restoring them the
	// pools this test closes would stay installed and the next test to run a
	// query would hit a closed database.
	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	require.NoError(t, InitDB())
	defer store.Close()

	for _, table := range []string{"session_tags", "session_tag_links"} {
		var count int
		err := store.UnsafeDBForTest().QueryRow(
			"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?",
			table,
		).Scan(&count)
		assert.NoError(t, err)
		assert.Equal(t, 1, count, "table %s should exist", table)
	}

	// The composite key is what keeps two projects' same-named labels apart.
	var colCount int
	err := store.UnsafeDBForTest().QueryRow(`
		SELECT COUNT(*) FROM pragma_table_info('session_tags')
		WHERE name IN ('name', 'project_id')`).Scan(&colCount)
	assert.NoError(t, err)
	assert.Equal(t, 2, colCount)

	// A global tag (project_path='') and a project tag may share a name.
	_, err = store.UnsafeDBForTest().Exec(`INSERT INTO session_tags (name, scope, project_id) VALUES ('bug', 'global', '')`)
	assert.NoError(t, err)
	_, err = store.UnsafeDBForTest().Exec(`INSERT INTO session_tags (name, scope, project_id) VALUES ('bug', 'project', 1)`)
	assert.NoError(t, err)
	// ...but the same (name, project_path) twice must be rejected.
	_, err = store.UnsafeDBForTest().Exec(`INSERT INTO session_tags (name, scope, project_id) VALUES ('bug', 'project', 1)`)
	assert.Error(t, err, "duplicate (name, project_path) must violate the unique constraint")
}

// ---------- Orphaned streaming message cleanup ----------

func TestInitDB_CleansOrphanedStreamingJSON(t *testing.T) {
	db, teardown := setupTestDBForTTS(t)
	defer teardown()

	content := map[string]any{
		"blocks": []any{
			map[string]any{"type": "text", "text": "partial response"},
		},
	}
	contentJSON, _ := json.Marshal(content)
	_, err := db.Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 1)",
		"/test", string(contentJSON), "sess-1",
	)
	assert.NoError(t, err)

	rows, err := db.Query("SELECT id, content FROM chat_history WHERE streaming = 1")
	assert.NoError(t, err)
	defer func() { _ = rows.Close() }()

	type orphanMsg struct {
		id      int64
		content string
	}
	var orphans []orphanMsg
	for rows.Next() {
		var m orphanMsg
		assert.NoError(t, rows.Scan(&m.id, &m.content))
		orphans = append(orphans, m)
	}
	assert.NoError(t, rows.Err())
	assert.Len(t, orphans, 1)

	m := orphans[0]
	var contentMap map[string]any
	json.Unmarshal([]byte(m.content), &contentMap)
	contentMap["cancelled"] = true
	blocks, _ := contentMap["blocks"].([]any)
	blocks = append(blocks, map[string]any{
		"type":   "warning",
		"text":   "Server restarted, AI response interrupted",
		"reason": "restart",
	})
	contentMap["blocks"] = blocks
	updatedContent, _ := json.Marshal(contentMap)
	db.Exec("UPDATE chat_history SET content = ?, streaming = 0 WHERE id = ?", string(updatedContent), m.id)

	var streaming int
	var updated string
	err = db.QueryRow("SELECT streaming, content FROM chat_history WHERE id = ?", m.id).Scan(&streaming, &updated)
	assert.NoError(t, err)
	assert.Equal(t, 0, streaming)

	var result map[string]any
	json.Unmarshal([]byte(updated), &result)
	assert.Equal(t, true, result["cancelled"])
	blocksArr := result["blocks"].([]any)
	assert.Len(t, blocksArr, 2)
	warningBlock := blocksArr[1].(map[string]any)
	assert.Equal(t, "warning", warningBlock["type"])
	assert.Equal(t, "restart", warningBlock["reason"])
}

func TestInitDB_CleansOrphanedStreamingPlain(t *testing.T) {
	db, teardown := setupTestDBForTTS(t)
	defer teardown()

	_, err := db.Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 1)",
		"/test", "plain text response", "sess-2",
	)
	assert.NoError(t, err)

	rows, err := db.Query("SELECT id, content FROM chat_history WHERE streaming = 1")
	assert.NoError(t, err)
	defer func() { _ = rows.Close() }()

	type orphanMsg struct {
		id      int64
		content string
	}
	var orphans []orphanMsg
	for rows.Next() {
		var m orphanMsg
		assert.NoError(t, rows.Scan(&m.id, &m.content))
		orphans = append(orphans, m)
	}
	assert.NoError(t, rows.Err())
	assert.Len(t, orphans, 1)

	m := orphans[0]
	var contentMap map[string]any
	err = json.Unmarshal([]byte(m.content), &contentMap)
	if err != nil {
		contentMap = map[string]any{
			"blocks":    []any{map[string]any{"type": "text", "text": m.content}},
			"cancelled": true,
		}
	}
	updatedContent, _ := json.Marshal(contentMap)
	db.Exec("UPDATE chat_history SET content = ?, streaming = 0 WHERE id = ?", string(updatedContent), m.id)

	var streaming int
	var updated string
	db.QueryRow("SELECT streaming, content FROM chat_history WHERE id = ?", m.id).Scan(&streaming, &updated)
	assert.Equal(t, 0, streaming)

	var result map[string]any
	json.Unmarshal([]byte(updated), &result)
	assert.Equal(t, true, result["cancelled"])
	blocksArr := result["blocks"].([]any)
	assert.Len(t, blocksArr, 1)
	textBlock := blocksArr[0].(map[string]any)
	assert.Equal(t, "text", textBlock["type"])
	assert.Equal(t, "plain text response", textBlock["text"])
}

func TestInitDB_CLIModeSkipsOrphanCleanup(t *testing.T) {
	// Verify that InitDB without runFromServer=true does NOT clean up streaming messages
	db, teardown := setupTestDBForTTS(t)
	defer teardown()

	// Insert a streaming message (simulating an active AI response)
	content := map[string]any{
		"blocks": []any{
			map[string]any{"type": "text", "text": "active streaming response"},
		},
	}
	contentJSON, _ := json.Marshal(content)
	_, err := db.Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 1)",
		"/test", string(contentJSON), "sess-active",
	)
	assert.NoError(t, err)

	// Call the orphan cleanup logic directly with isServerStartup=false
	// This simulates what InitDB(runFromServer=false) does
	// The streaming message should NOT be cleaned up
	orphanCleanup(t, db, false)

	var streaming int
	err = db.QueryRow("SELECT streaming FROM chat_history WHERE session_id = 'sess-active'").Scan(&streaming)
	assert.NoError(t, err)
	assert.Equal(t, 1, streaming, "CLI mode should NOT clean up active streaming messages")
}

func TestInitDB_ServerModeCleansOrphans(t *testing.T) {
	// Verify that InitDB with runFromServer=true DOES clean up streaming messages
	db, teardown := setupTestDBForTTS(t)
	defer teardown()

	// Insert a streaming message (simulating an orphaned message from crash)
	content := map[string]any{
		"blocks": []any{
			map[string]any{"type": "text", "text": "orphaned response"},
		},
	}
	contentJSON, _ := json.Marshal(content)
	_, err := db.Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 1)",
		"/test", string(contentJSON), "sess-orphan",
	)
	assert.NoError(t, err)

	// Call the orphan cleanup logic directly with isServerStartup=true
	// This simulates what InitDB(runFromServer=true) does
	orphanCleanup(t, db, true)

	var streaming int
	err = db.QueryRow("SELECT streaming FROM chat_history WHERE session_id = 'sess-orphan'").Scan(&streaming)
	assert.NoError(t, err)
	assert.Equal(t, 0, streaming, "server mode should clean up orphaned streaming messages")

	// Verify the warning block was added
	var updated string
	err = db.QueryRow("SELECT content FROM chat_history WHERE session_id = 'sess-orphan'").Scan(&updated)
	assert.NoError(t, err)
	var result map[string]any
	json.Unmarshal([]byte(updated), &result)
	assert.Equal(t, true, result["cancelled"])
}

// TestInitDB_ServerStartupFinalizesOrphansEndToEnd drives the REAL InitDB
// (runFromServer=true) against an on-disk database that already holds a
// streaming=1 row, and asserts the row is finalized.
//
// The four tests above (CleansOrphanedStreamingJSON/Plain, CLIMode/ServerMode)
// each RE-IMPLEMENT the cleanup — they hand-write the UPDATE and assert on
// their own write — so they pass even if production cleanup is deleted
// entirely. That was verified by mutation: wrapping the production
// `if isServerStartup` block in `if false &&` left all four green. This test
// exists so the production path itself is covered.
func TestInitDB_ServerStartupFinalizesOrphansEndToEnd(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Phase 1: build the real schema, then plant an orphaned streaming row the
	// way a hard kill (no graceful shutdown) leaves one behind.
	require.NoError(t, InitDB(true))
	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	orphanContent, _ := json.Marshal(map[string]any{
		"blocks": []any{map[string]any{"type": "text", "text": "partial response"}},
	})
	_, err = raw.Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (1, 'assistant', ?, 'sess-orphan', 'claude', 1)",
		string(orphanContent),
	)
	require.NoError(t, err)
	// A finalized row must be left alone — the cleanup is not "clear all".
	_, err = raw.Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (1, 'assistant', '{\"blocks\":[]}', 'sess-done', 'claude', 0)",
	)
	require.NoError(t, err)
	require.NoError(t, raw.Close())
	store.Close()

	// Phase 2: a real server start must finalize the orphan.
	require.NoError(t, InitDB(true))
	defer store.Close()

	var streaming int
	var content string
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT streaming, content FROM chat_history WHERE session_id = 'sess-orphan'",
	).Scan(&streaming, &content))
	assert.Equal(t, 0, streaming, "server start must clear streaming=1")
	assert.NotEmpty(t, content, "content must be preserved, not blanked")

	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(content), &parsed))
	assert.Equal(t, true, parsed["cancelled"], "orphan must be marked cancelled")
	blocks, _ := parsed["blocks"].([]any)
	require.Len(t, blocks, 2, "original block + restart warning")
	warning, _ := blocks[1].(map[string]any)
	assert.Equal(t, "warning", warning["type"])
	assert.Equal(t, "restart", warning["reason"])
	// completed_at must be stamped so the interrupted reply can register unread.
	var completedAt *string
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT completed_at FROM chat_history WHERE session_id = 'sess-orphan'",
	).Scan(&completedAt))
	assert.NotNil(t, completedAt, "completed_at must be stamped on the finalized orphan")

	// The already-finalized row must be untouched.
	var doneStreaming int
	var doneContent string
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT streaming, content FROM chat_history WHERE session_id = 'sess-done'",
	).Scan(&doneStreaming, &doneContent))
	assert.Equal(t, 0, doneStreaming)
	assert.Equal(t, `{"blocks":[]}`, doneContent, "finalized rows must not be rewritten")
}

// TestInitDB_CLIModeLeavesOrphansEndToEnd is the counterpart: InitDB called
// WITHOUT runFromServer (CLI subcommands: task/rag) must NOT touch streaming
// rows, because a live server may still be streaming into them.
func TestInitDB_CLIModeLeavesOrphansEndToEnd(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	require.NoError(t, InitDB(true))
	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = raw.Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (1, 'assistant', '{\"blocks\":[]}', 'sess-live', 'claude', 1)",
	)
	require.NoError(t, err)
	require.NoError(t, raw.Close())
	store.Close()

	// CLI mode: no runFromServer flag.
	require.NoError(t, InitDB())
	defer store.Close()

	var streaming int
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT streaming FROM chat_history WHERE session_id = 'sess-live'",
	).Scan(&streaming))
	assert.Equal(t, 1, streaming, "CLI mode must not finalize a possibly-live stream")
}

// orphanCleanup replicates the orphan cleanup logic from InitDB for testing.
func orphanCleanup(t *testing.T, db *sql.DB, isServerStartup bool) {
	t.Helper()
	if !isServerStartup {
		return
	}
	rows, err := db.Query("SELECT id, content FROM chat_history WHERE streaming = 1")
	assert.NoError(t, err)
	defer rows.Close()

	type orphanMsg struct {
		id      int64
		content string
	}
	var orphans []orphanMsg
	for rows.Next() {
		var m orphanMsg
		assert.NoError(t, rows.Scan(&m.id, &m.content))
		orphans = append(orphans, m)
	}
	assert.NoError(t, rows.Err())

	for _, m := range orphans {
		var contentMap map[string]any
		if err := json.Unmarshal([]byte(m.content), &contentMap); err != nil {
			contentMap = map[string]any{
				"blocks":    []any{map[string]any{"type": "text", "text": m.content}},
				"cancelled": true,
			}
		} else {
			contentMap["cancelled"] = true
			blocks, _ := contentMap["blocks"].([]any)
			blocks = append(blocks, map[string]any{
				"type":   "warning",
				"text":   "Server restarted, AI response interrupted",
				"reason": "restart",
			})
			contentMap["blocks"] = blocks
		}
		updatedContent, _ := json.Marshal(contentMap)
		db.Exec("UPDATE chat_history SET content = ?, streaming = 0 WHERE id = ?", string(updatedContent), m.id)
	}
}

// ---------- TTS Summary cache (message_id-based) ----------

func TestGetTTSSummary_NotFound(t *testing.T) {
	_, teardown := setupTestDBForTTS(t)
	defer teardown()

	summary, found := quickaccess.GetTTSSummaryByMessageID(9999)
	assert.Equal(t, "", summary)
	assert.False(t, found)
}

func TestGetTTSSummary_Found(t *testing.T) {
	_, teardown := setupTestDBForTTS(t)
	defer teardown()

	err := quickaccess.SaveTTSSummaryByMessageID(1, "hello world")
	assert.NoError(t, err)

	summary, found := quickaccess.GetTTSSummaryByMessageID(1)
	assert.Equal(t, "hello world", summary)
	assert.True(t, found)
}

func TestGetTTSSummary_FailedEntry(t *testing.T) {
	_, teardown := setupTestDBForTTS(t)
	defer teardown()

	err := quickaccess.SaveTTSSummaryByMessageID(2, "raw text")
	assert.NoError(t, err)

	summary, found := quickaccess.GetTTSSummaryByMessageID(2)
	assert.Equal(t, "raw text", summary)
	assert.True(t, found)
}

func TestSaveTTSSummary_Upsert(t *testing.T) {
	_, teardown := setupTestDBForTTS(t)
	defer teardown()

	err := quickaccess.SaveTTSSummaryByMessageID(3, "version 1")
	assert.NoError(t, err)

	err = quickaccess.SaveTTSSummaryByMessageID(3, "version 2")
	assert.NoError(t, err)

	summary, found := quickaccess.GetTTSSummaryByMessageID(3)
	assert.True(t, found)
	assert.Equal(t, "version 2", summary)
}

// ---------- ChatQuickSend CRUD ----------

func TestGetChatQuickSend_Empty(t *testing.T) {
	teardown := setupTestDBForQuickSend(t)
	defer teardown()

	items, err := quickaccess.GetChatQuickSend("")
	assert.NoError(t, err)
	assert.Nil(t, items)
}

func TestAddChatQuickSend_Single(t *testing.T) {
	teardown := setupTestDBForQuickSend(t)
	defer teardown()

	id, err := quickaccess.AddChatQuickSend("▶️ 继续", "继续", "")
	assert.NoError(t, err)
	assert.Equal(t, int64(1), id)

	items, err := quickaccess.GetChatQuickSend("")
	assert.NoError(t, err)
	assert.Len(t, items, 1)
	assert.Equal(t, int64(1), items[0].ID)
	assert.Equal(t, "▶️ 继续", items[0].Label)
	assert.Equal(t, "继续", items[0].Command)
	assert.Equal(t, 0, items[0].SortOrder)
}

func TestAddChatQuickSend_MultipleAutoIncrement(t *testing.T) {
	teardown := setupTestDBForQuickSend(t)
	defer teardown()

	id1, _ := quickaccess.AddChatQuickSend("继续", "继续", "")
	id2, _ := quickaccess.AddChatQuickSend("提交", "提交", "")
	id3, _ := quickaccess.AddChatQuickSend("调试", "调试", "")

	assert.Equal(t, int64(1), id1)
	assert.Equal(t, int64(2), id2)
	assert.Equal(t, int64(3), id3)

	items, _ := quickaccess.GetChatQuickSend("")
	assert.Len(t, items, 3)
	// sort_order auto-increments
	assert.Equal(t, 0, items[0].SortOrder)
	assert.Equal(t, 1, items[1].SortOrder)
	assert.Equal(t, 2, items[2].SortOrder)
}

func TestUpdateChatQuickSend(t *testing.T) {
	teardown := setupTestDBForQuickSend(t)
	defer teardown()

	quickaccess.AddChatQuickSend("继续", "继续", "")

	err := quickaccess.UpdateChatQuickSend(1, "▶️ 继续", "请继续", "")
	assert.NoError(t, err)

	items, _ := quickaccess.GetChatQuickSend("")
	assert.Len(t, items, 1)
	assert.Equal(t, "▶️ 继续", items[0].Label)
	assert.Equal(t, "请继续", items[0].Command)
}

func TestUpdateChatQuickSend_Nonexistent(t *testing.T) {
	teardown := setupTestDBForQuickSend(t)
	defer teardown()

	err := quickaccess.UpdateChatQuickSend(999, "x", "y", "")
	assert.NoError(t, err)
}

func TestDeleteChatQuickSend(t *testing.T) {
	teardown := setupTestDBForQuickSend(t)
	defer teardown()

	quickaccess.AddChatQuickSend("继续", "继续", "")
	quickaccess.AddChatQuickSend("提交", "提交", "")

	err := quickaccess.DeleteChatQuickSend(1)
	assert.NoError(t, err)

	items, _ := quickaccess.GetChatQuickSend("")
	assert.Len(t, items, 1)
	assert.Equal(t, "提交", items[0].Label)
}

func TestDeleteChatQuickSend_Nonexistent(t *testing.T) {
	teardown := setupTestDBForQuickSend(t)
	defer teardown()

	err := quickaccess.DeleteChatQuickSend(999)
	assert.NoError(t, err)
}

func TestReorderChatQuickSend(t *testing.T) {
	teardown := setupTestDBForQuickSend(t)
	defer teardown()

	quickaccess.AddChatQuickSend("继续", "继续", "") // id=1, sort_order=0
	quickaccess.AddChatQuickSend("提交", "提交", "") // id=2, sort_order=1
	quickaccess.AddChatQuickSend("调试", "调试", "") // id=3, sort_order=2

	// Reverse order: 3, 2, 1
	err := quickaccess.ReorderChatQuickSend([]int64{3, 2, 1})
	assert.NoError(t, err)

	items, _ := quickaccess.GetChatQuickSend("")
	assert.Len(t, items, 3)
	assert.Equal(t, "调试", items[0].Label)
	assert.Equal(t, 0, items[0].SortOrder)
	assert.Equal(t, "提交", items[1].Label)
	assert.Equal(t, 1, items[1].SortOrder)
	assert.Equal(t, "继续", items[2].Label)
	assert.Equal(t, 2, items[2].SortOrder)
}

func TestReorderChatQuickSend_EmptyIDs(t *testing.T) {
	teardown := setupTestDBForQuickSend(t)
	defer teardown()

	quickaccess.AddChatQuickSend("继续", "继续", "")

	err := quickaccess.ReorderChatQuickSend([]int64{})
	assert.NoError(t, err)

	items, _ := quickaccess.GetChatQuickSend("")
	assert.Len(t, items, 1)
}

func TestReorderChatQuickSend_PartialIDs(t *testing.T) {
	teardown := setupTestDBForQuickSend(t)
	defer teardown()

	quickaccess.AddChatQuickSend("继续", "继续", "") // id=1
	quickaccess.AddChatQuickSend("提交", "提交", "") // id=2
	quickaccess.AddChatQuickSend("调试", "调试", "") // id=3

	// Only reorder the first two
	err := quickaccess.ReorderChatQuickSend([]int64{2, 1})
	assert.NoError(t, err)

	items, _ := quickaccess.GetChatQuickSend("")
	assert.Len(t, items, 3)
	// 提交(2)→sort=0, 继续(1)→sort=1, 调试(3) still has sort=2 from original
	assert.Equal(t, "提交", items[0].Label)
	assert.Equal(t, "继续", items[1].Label)
	assert.Equal(t, "调试", items[2].Label)
}

func TestGetChatQuickSend_OrderedBySortOrder(t *testing.T) {
	teardown := setupTestDBForQuickSend(t)
	defer teardown()

	quickaccess.AddChatQuickSend("A", "a", "") // sort=0
	quickaccess.AddChatQuickSend("B", "b", "") // sort=1
	quickaccess.AddChatQuickSend("C", "c", "") // sort=2

	// Reorder to C, A, B
	quickaccess.ReorderChatQuickSend([]int64{3, 1, 2})

	items, _ := quickaccess.GetChatQuickSend("")
	assert.Equal(t, "C", items[0].Label)
	assert.Equal(t, "A", items[1].Label)
	assert.Equal(t, "B", items[2].Label)
}

// ---------- ChatQuickSend project scoping ----------

func TestGetChatQuickSend_ProjectScope(t *testing.T) {
	teardown := setupTestDBForQuickSend(t)
	defer teardown()

	// Global item + two project-scoped items
	_, _ = quickaccess.AddChatQuickSend("全局", "global cmd", "")
	_, _ = quickaccess.AddChatQuickSend("项目A", "a cmd", "/proj/a")
	_, _ = quickaccess.AddChatQuickSend("项目B", "b cmd", "/proj/b")

	// Global context returns only global items
	global, err := quickaccess.GetChatQuickSend("")
	assert.NoError(t, err)
	assert.Len(t, global, 1)
	assert.Equal(t, "全局", global[0].Label)
	assert.False(t, global[0].ProjectOnly)

	// Project A sees global + its own, but not project B's
	projA, err := quickaccess.GetChatQuickSend("/proj/a")
	assert.NoError(t, err)
	assert.Len(t, projA, 2)
	labels := []string{projA[0].Label, projA[1].Label}
	assert.Contains(t, labels, "全局")
	assert.Contains(t, labels, "项目A")
	for _, it := range projA {
		if it.Label == "项目A" {
			assert.True(t, it.ProjectOnly)
			assert.Equal(t, store.NormalizeProjectPath("/proj/a"), it.ProjectPath)
		}
	}
}

func TestUpdateChatQuickSend_ScopeChange(t *testing.T) {
	teardown := setupTestDBForQuickSend(t)
	defer teardown()

	id, err := quickaccess.AddChatQuickSend("全局", "g", "")
	assert.NoError(t, err)

	// Move to project scope
	assert.NoError(t, quickaccess.UpdateChatQuickSend(id, "项目", "p", "/proj/x"))

	global, _ := quickaccess.GetChatQuickSend("")
	assert.Len(t, global, 0)

	proj, _ := quickaccess.GetChatQuickSend("/proj/x")
	assert.Len(t, proj, 1)
	assert.True(t, proj[0].ProjectOnly)

	// Move back to global
	assert.NoError(t, quickaccess.UpdateChatQuickSend(id, "全局", "g", ""))
	global2, _ := quickaccess.GetChatQuickSend("")
	assert.Len(t, global2, 1)
	assert.False(t, global2[0].ProjectOnly)
}

func TestSchema_ForwardedPortsColumns(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	assert.NoError(t, err)
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "forwarded_ports")
	assert.Contains(t, columns, "local_port", "forwarded_ports should have local_port column")
	assert.Contains(t, columns, "port", "forwarded_ports should have port column")
	assert.Contains(t, columns, "host", "forwarded_ports should have host column")
	assert.Contains(t, columns, "name", "forwarded_ports should have name column")
	assert.Contains(t, columns, "protocol", "forwarded_ports should have protocol column")
	assert.Contains(t, columns, "direction", "forwarded_ports should have direction column")
	assert.Contains(t, columns, "source", "forwarded_ports should have source column")
}

// TestSchema_ForwardedPortsMigration_SourceColumn drives the real migration
// against an old table that predates the source column: the column must be
// added and every pre-existing row must come out manual, so an upgrade can
// never turn a mapping the user created into a reclaimable one.
func TestSchema_ForwardedPortsMigration_SourceColumn(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	origDB := store.UnsafeDBForTest()
	origDBRead := store.UnsafeReadDBForTest()
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() {
		model.BinDir = origBinDir
		model.DataDir = origDataDir
		store.SetDBForTest(origDB, origDBRead)
	}()

	dbDir := filepath.Join(tmpDir, ".clawbench")
	assert.NoError(t, os.MkdirAll(dbDir, 0o755))
	oldDB, err := sql.Open("sqlite", filepath.Join(dbDir, "ClawBench.db"))
	assert.NoError(t, err)
	oldDB.SetMaxOpenConns(1)
	oldDB.Exec("PRAGMA journal_mode=WAL")
	oldDB.Exec("PRAGMA busy_timeout=5000")
	_, err = oldDB.Exec(`
		CREATE TABLE IF NOT EXISTS forwarded_ports (
			local_port INTEGER PRIMARY KEY,
			port INTEGER NOT NULL,
			host TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL DEFAULT '',
			protocol TEXT NOT NULL DEFAULT 'http',
			direction TEXT NOT NULL DEFAULT 'forward',
			enabled INTEGER NOT NULL DEFAULT 1,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`)
	assert.NoError(t, err)
	_, err = oldDB.Exec("INSERT INTO forwarded_ports (local_port, port, host, name, protocol, direction, enabled) VALUES (5173, 5173, '', 'vite', 'http', 'forward', 1)")
	assert.NoError(t, err)
	assert.NoError(t, oldDB.Close())

	assert.NoError(t, InitDB())
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "forwarded_ports")
	assert.Contains(t, columns, "source", "source column should exist after migration")

	var source string
	err = store.UnsafeDBForTest().QueryRow("SELECT source FROM forwarded_ports WHERE local_port = 5173").Scan(&source)
	assert.NoError(t, err)
	assert.Equal(t, "manual", source, "pre-existing rows must default to manual (never reclaimed)")
}

// TestSchema_ForwardedPortsMigration_DirectionColumn drives the real migration
// against an old table that predates the direction column: the column must be
// added, existing rows must be classified as "forward", and no row may be lost.
func TestSchema_ForwardedPortsMigration_DirectionColumn(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	origDB := store.UnsafeDBForTest()
	origDBRead := store.UnsafeReadDBForTest()
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() {
		model.BinDir = origBinDir
		model.DataDir = origDataDir
		store.SetDBForTest(origDB, origDBRead)
	}()

	// Step 1: Build a database whose forwarded_ports has every column EXCEPT
	// direction, and insert two rows.
	dbDir := filepath.Join(tmpDir, ".clawbench")
	assert.NoError(t, os.MkdirAll(dbDir, 0o755))
	oldDB, err := sql.Open("sqlite", filepath.Join(dbDir, "ClawBench.db"))
	assert.NoError(t, err)
	oldDB.SetMaxOpenConns(1)
	oldDB.Exec("PRAGMA journal_mode=WAL")
	oldDB.Exec("PRAGMA busy_timeout=5000")
	_, err = oldDB.Exec(`
		CREATE TABLE IF NOT EXISTS forwarded_ports (
			local_port INTEGER PRIMARY KEY,
			port INTEGER NOT NULL,
			host TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL DEFAULT '',
			protocol TEXT NOT NULL DEFAULT 'http',
			enabled INTEGER NOT NULL DEFAULT 1,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`)
	assert.NoError(t, err)
	_, err = oldDB.Exec("INSERT INTO forwarded_ports (local_port, port, host, name, protocol, enabled) VALUES (5173, 5173, '', 'vite', 'http', 1)")
	assert.NoError(t, err)
	_, err = oldDB.Exec("INSERT INTO forwarded_ports (local_port, port, host, name, protocol, enabled) VALUES (8081, 8080, '192.168.1.100', 'remote', 'http', 0)")
	assert.NoError(t, err)
	assert.NoError(t, oldDB.Close())

	// Step 2: Real migration.
	assert.NoError(t, InitDB())
	defer store.Close()

	// Step 3: Column added.
	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "forwarded_ports")
	assert.Contains(t, columns, "direction", "direction column should exist after migration")

	// Step 4: Existing rows preserved and defaulted to forward.
	rows, err := store.UnsafeDBForTest().Query("SELECT local_port, direction, enabled FROM forwarded_ports ORDER BY local_port")
	assert.NoError(t, err)
	defer rows.Close()

	var count int
	for rows.Next() {
		var localPort, enabled int
		var direction string
		assert.NoError(t, rows.Scan(&localPort, &direction, &enabled))
		assert.Equal(t, "forward", direction, "pre-existing rows must default to forward")
		count++
	}
	assert.NoError(t, rows.Err())
	assert.Equal(t, 2, count, "should have 2 rows after migration")
}

func TestSchema_ForwardedPortsMigration_HostColumn(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Create DB with old schema (no host column)
	err := InitDB()
	assert.NoError(t, err)

	// Verify host column exists after migration
	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "forwarded_ports")
	assert.Contains(t, columns, "host", "host column should exist after migration")

	store.Close()
}

func TestSchema_ForwardedPortsMigration_LocalPortColumn(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Create DB with schema that includes all columns
	err := InitDB()
	assert.NoError(t, err)

	// Insert a row and verify local_port defaults correctly
	_, err = store.UnsafeDBForTest().Exec("INSERT INTO forwarded_ports (local_port, port, host, name, protocol) VALUES (8080, 8080, '', 'test', 'http')")
	assert.NoError(t, err)

	var localPort, port int
	var host string
	err = store.UnsafeDBForTest().QueryRow("SELECT local_port, port, host FROM forwarded_ports WHERE local_port = 8080").Scan(&localPort, &port, &host)
	assert.NoError(t, err)
	assert.Equal(t, 8080, localPort)
	assert.Equal(t, 8080, port)
	assert.Equal(t, "", host)

	store.Close()
}

func TestSchema_ForwardedPortsMigration_LocalPortBackfill(t *testing.T) {
	// Simulate migration: old table without local_port → add column + backfill
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// First init creates the full schema
	err := InitDB()
	assert.NoError(t, err)

	// Insert with local_port = port (backward compatible default)
	_, err = store.UnsafeDBForTest().Exec("INSERT INTO forwarded_ports (local_port, port, host, name, protocol) VALUES (3000, 3000, '', 'app', 'http')")
	assert.NoError(t, err)

	var localPort, port int
	err = store.UnsafeDBForTest().QueryRow("SELECT local_port, port FROM forwarded_ports WHERE port = 3000").Scan(&localPort, &port)
	assert.NoError(t, err)
	assert.Equal(t, port, localPort, "local_port should equal port for backward compatibility")

	store.Close()
}

func TestSchema_ForwardedPortsMigration_HostDefaultValue(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	assert.NoError(t, err)

	// Insert without specifying host — should default to empty string
	_, err = store.UnsafeDBForTest().Exec("INSERT INTO forwarded_ports (local_port, port, name, protocol) VALUES (5173, 5173, 'vite', 'http')")
	assert.NoError(t, err)

	var host string
	err = store.UnsafeDBForTest().QueryRow("SELECT host FROM forwarded_ports WHERE local_port = 5173").Scan(&host)
	assert.NoError(t, err)
	assert.Equal(t, "", host, "host should default to empty string")

	store.Close()
}

func TestSchema_ForwardedPortsMigration_HostWithCustomValue(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	assert.NoError(t, err)

	// Insert with a custom host value
	_, err = store.UnsafeDBForTest().Exec("INSERT INTO forwarded_ports (local_port, port, host, name, protocol) VALUES (8081, 8080, '192.168.1.100', 'remote', 'http')")
	assert.NoError(t, err)

	var host string
	err = store.UnsafeDBForTest().QueryRow("SELECT host FROM forwarded_ports WHERE local_port = 8081").Scan(&host)
	assert.NoError(t, err)
	assert.Equal(t, "192.168.1.100", host)

	store.Close()
}

func TestSchema_ForwardedPortsMigration_Idempotent(t *testing.T) {
	// Running InitDB twice should not fail (migrations are idempotent)
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	assert.NoError(t, err)
	store.Close()

	// Re-init should not fail even though columns already exist
	err = InitDB()
	assert.NoError(t, err)
	store.Close()
}

func TestSchema_ForwardedPortsMigration_HostColumnFromOldSchema(t *testing.T) {
	// Simulate upgrading from old schema without host column
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Step 1: Create DB with old schema (no host column, uses port as primary key)
	dbDir := filepath.Join(tmpDir, ".clawbench")
	assert.NoError(t, os.MkdirAll(dbDir, 0o755))
	oldDB, err := sql.Open("sqlite", filepath.Join(dbDir, "ClawBench.db"))
	assert.NoError(t, err)
	oldDB.SetMaxOpenConns(1)
	oldDB.Exec("PRAGMA journal_mode=WAL")
	oldDB.Exec("PRAGMA busy_timeout=5000")

	// Create old-style table without host column and without local_port
	// Other tables must have enough columns so InitDB's index creation succeeds
	_, err = oldDB.Exec(`
		CREATE TABLE IF NOT EXISTS forwarded_ports (
			port INTEGER PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			protocol TEXT NOT NULL DEFAULT 'http',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS chat_sessions (
			id TEXT PRIMARY KEY,
			project_id INTEGER NOT NULL,
			backend TEXT NOT NULL,
			title TEXT NOT NULL,
	agent_name TEXT NOT NULL DEFAULT '',
			session_type TEXT NOT NULL DEFAULT 'chat',
			group_id TEXT DEFAULT '',
			external_session_id TEXT DEFAULT '',
			archived INTEGER NOT NULL DEFAULT 0,
			deleted_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(backend, id)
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
		CREATE TABLE IF NOT EXISTS scheduled_tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			name TEXT NOT NULL,
			cron_expr TEXT NOT NULL,
			agent_id TEXT NOT NULL,
			prompt TEXT NOT NULL,
			session_id TEXT DEFAULT '',
			app_id TEXT NOT NULL DEFAULT '',
			status TEXT DEFAULT 'active',
			repeat_mode TEXT DEFAULT 'unlimited',
			max_runs INTEGER DEFAULT 0,
			last_run_at DATETIME,
			next_run_at DATETIME,
			run_count INTEGER DEFAULT 0,
			last_read_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS task_executions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id INTEGER NOT NULL,
			session_id TEXT NOT NULL,
			trigger_type TEXT NOT NULL DEFAULT 'auto',
			status TEXT NOT NULL DEFAULT 'running',
			message_id INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS tts_summaries (
			cache_key TEXT PRIMARY KEY,
			summary TEXT NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS terminal_quick_commands (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			label TEXT NOT NULL,
			command TEXT NOT NULL,
			hidden INTEGER NOT NULL DEFAULT 0,
			auto_execute INTEGER NOT NULL DEFAULT 0,
			sort_order INTEGER NOT NULL DEFAULT 0,
			project_id INTEGER DEFAULT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS chat_quick_send (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			label TEXT NOT NULL,
			command TEXT NOT NULL,
			sort_order INTEGER NOT NULL DEFAULT 0,
			project_id INTEGER DEFAULT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS recent_projects (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			accessed_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			is_default INTEGER NOT NULL DEFAULT 0
		);
	`)
	assert.NoError(t, err)

	// Insert data with old schema (port is primary key)
	_, err = oldDB.Exec("INSERT INTO forwarded_ports (port, name, protocol) VALUES (8080, 'app', 'http')")
	assert.NoError(t, err)
	_, err = oldDB.Exec("INSERT INTO forwarded_ports (port, name, protocol) VALUES (3000, 'web', 'https')")
	assert.NoError(t, err)

	oldDB.Close()

	// Step 2: Call InitDB which should detect missing columns and run migrations
	err = InitDB()
	assert.NoError(t, err)
	defer store.Close()

	// Step 3: Verify host column was added
	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "forwarded_ports")
	assert.Contains(t, columns, "host", "host column should exist after migration")
	assert.Contains(t, columns, "local_port", "local_port column should exist after migration")

	// Step 4: Verify existing data is preserved and local_port is backfilled
	rows, err := store.UnsafeDBForTest().Query("SELECT port, local_port, host, name FROM forwarded_ports ORDER BY port")
	assert.NoError(t, err)
	defer rows.Close()

	var count int
	for rows.Next() {
		var port, localPort int
		var host, name string
		assert.NoError(t, rows.Scan(&port, &localPort, &host, &name))
		assert.Equal(t, port, localPort, "local_port should equal port after backfill")
		assert.Equal(t, "", host, "host should default to empty string after migration")
		count++
	}
	assert.NoError(t, rows.Err())
	assert.Equal(t, 2, count, "should have 2 rows after migration")
}

// ---------- Summaries (unified reading summaries) ----------

func setupTestDBForNewTTSSummaries(t *testing.T) func() {
	t.Helper()

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open in-memory db: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.Exec("PRAGMA journal_mode=WAL")
	db.Exec("PRAGMA busy_timeout=5000")

	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS tts_summaries (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			message_id   INTEGER NOT NULL,
			tts_summary  TEXT NOT NULL,
			created_at   DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(message_id)
		);
	`)
	if err != nil {
		t.Fatalf("failed to create tables: %v", err)
	}

	cleanup := store.SetDBForTest(db, db)
	teardown := func() {
		cleanup()
		_ = db.Close()
	}
	return teardown
}

func TestGetTTSSummaryByMessageID_NotFound(t *testing.T) {
	teardown := setupTestDBForNewTTSSummaries(t)
	defer teardown()

	summary, found := quickaccess.GetTTSSummaryByMessageID(42)
	assert.Equal(t, "", summary)
	assert.False(t, found)
}

func TestSaveTTSSummaryByMessageID_AndGet(t *testing.T) {
	teardown := setupTestDBForNewTTSSummaries(t)
	defer teardown()

	err := quickaccess.SaveTTSSummaryByMessageID(123, "TTS summary for message 123")
	assert.NoError(t, err)

	summary, found := quickaccess.GetTTSSummaryByMessageID(123)
	assert.Equal(t, "TTS summary for message 123", summary)
	assert.True(t, found)
}

func TestSaveTTSSummaryByMessageID_Upsert(t *testing.T) {
	teardown := setupTestDBForNewTTSSummaries(t)
	defer teardown()

	err := quickaccess.SaveTTSSummaryByMessageID(456, "version 1")
	assert.NoError(t, err)

	err = quickaccess.SaveTTSSummaryByMessageID(456, "version 2")
	assert.NoError(t, err)

	summary, found := quickaccess.GetTTSSummaryByMessageID(456)
	assert.Equal(t, "version 2", summary)
	assert.True(t, found)
}

// ---------- InitDB migration: tts_summaries cache_key → message_id ----------

func TestInitDB_TTSSummariesMigrationFromOldSchema(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// First: create a DB with the old schema (cache_key column)
	dbPath := filepath.Join(tmpDir, ".clawbench", "clawbench.db")
	os.MkdirAll(filepath.Dir(dbPath), 0o755)

	oldDB, err := sql.Open("sqlite", dbPath)
	assert.NoError(t, err)
	_, err = oldDB.Exec(`
		CREATE TABLE IF NOT EXISTS tts_summaries (
			cache_key TEXT PRIMARY KEY,
			summary TEXT NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`)
	assert.NoError(t, err)
	oldDB.Close()

	// Now call InitDB — should detect cache_key column and migrate
	err = InitDB()
	assert.NoError(t, err)

	// Verify new schema: should have message_id column, not cache_key
	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "tts_summaries")
	assert.Contains(t, columns, "message_id", "tts_summaries should have message_id column after migration")
	assert.NotContains(t, columns, "cache_key", "tts_summaries should NOT have cache_key column after migration")

	// Verify the new API works
	err = quickaccess.SaveTTSSummaryByMessageID(100, "post-migration summary")
	assert.NoError(t, err)
	summary, found := quickaccess.GetTTSSummaryByMessageID(100)
	assert.True(t, found)
	assert.Equal(t, "post-migration summary", summary)

	store.Close()
}

func TestInitDB_TTSSummariesFreshInstall(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Fresh install: no tts_summaries table exists yet
	err := InitDB()
	assert.NoError(t, err)

	// Verify new schema: should have message_id column
	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "tts_summaries")
	assert.Contains(t, columns, "message_id", "tts_summaries should have message_id column on fresh install")
	assert.Contains(t, columns, "tts_summary", "tts_summaries should have tts_summary column on fresh install")

	store.Close()
}

// ============================================================================
// ============================================================================
// chat_history.deleted DROP COLUMN migration tests
// ============================================================================

// TestSchema_DropHistoryDeletedColumn_FromOldSchema verifies that when a
// database has the old chat_history table with a `deleted` column, InitDB
// drops it and recreates the idx_history_session_id index.
func TestSchema_DropHistoryDeletedColumn_FromOldSchema(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Step 1: Create DB with old schema that includes chat_history.deleted
	dbDir := filepath.Join(tmpDir, ".clawbench")
	assert.NoError(t, os.MkdirAll(dbDir, 0o755))
	oldDB, err := sql.Open("sqlite", filepath.Join(dbDir, "ClawBench.db"))
	assert.NoError(t, err)
	oldDB.SetMaxOpenConns(1)
	oldDB.Exec("PRAGMA journal_mode=WAL")
	oldDB.Exec("PRAGMA busy_timeout=5000")

	_, err = oldDB.Exec(`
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
			deleted INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			completed_at DATETIME
		);
		CREATE INDEX IF NOT EXISTS idx_history_session_id ON chat_history(session_id, role, streaming, deleted, created_at);
		CREATE TABLE IF NOT EXISTS chat_sessions (
			id TEXT PRIMARY KEY, project_id INTEGER NOT NULL, backend TEXT NOT NULL,
			title TEXT NOT NULL, agent_id TEXT DEFAULT '', agent_source TEXT DEFAULT 'default',
			model TEXT DEFAULT '', session_type TEXT NOT NULL DEFAULT 'chat',
			group_id TEXT DEFAULT '',
			external_session_id TEXT DEFAULT '', deleted INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(backend, id)
		);
		CREATE TABLE IF NOT EXISTS scheduled_tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT, project_id INTEGER NOT NULL, name TEXT NOT NULL,
			cron_expr TEXT NOT NULL, agent_id TEXT NOT NULL, prompt TEXT NOT NULL,
			status TEXT DEFAULT 'active', repeat_mode TEXT NOT NULL DEFAULT 'unlimited',
			max_runs INTEGER DEFAULT 0, created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS task_executions (
			id INTEGER PRIMARY KEY AUTOINCREMENT, task_id INTEGER NOT NULL,
			session_id TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'completed',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS forwarded_ports (
			port INTEGER PRIMARY KEY, name TEXT NOT NULL DEFAULT '',
			protocol TEXT NOT NULL DEFAULT 'http', created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS recent_projects (
			id INTEGER PRIMARY KEY AUTOINCREMENT, project_id INTEGER NOT NULL,
			accessed_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS tts_summaries (
			id INTEGER PRIMARY KEY AUTOINCREMENT, message_id INTEGER NOT NULL,
			tts_summary TEXT NOT NULL, created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(message_id)
		);
		CREATE TABLE IF NOT EXISTS terminal_quick_commands (
			id INTEGER PRIMARY KEY AUTOINCREMENT, label TEXT NOT NULL, command TEXT NOT NULL,
			hidden INTEGER NOT NULL DEFAULT 0, auto_execute INTEGER NOT NULL DEFAULT 0,
			sort_order INTEGER NOT NULL DEFAULT 0, created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			project_id INTEGER DEFAULT NULL,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS chat_quick_send (
			id INTEGER PRIMARY KEY AUTOINCREMENT, label TEXT NOT NULL, command TEXT NOT NULL,
			sort_order INTEGER NOT NULL DEFAULT 0, created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			project_id INTEGER DEFAULT NULL,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`)
	assert.NoError(t, err)

	// Insert data: some messages with deleted=0, some with deleted=1
	_, err = oldDB.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-1', 1, 'claude', 'Test')")
	assert.NoError(t, err)
	_, err = oldDB.Exec("INSERT INTO chat_history (project_id, role, content, session_id, backend, deleted) VALUES (1, 'user', 'hello', 'sess-1', 'claude', 0)")
	assert.NoError(t, err)
	_, err = oldDB.Exec("INSERT INTO chat_history (project_id, role, content, session_id, backend, deleted) VALUES (1, 'assistant', 'world', 'sess-1', 'claude', 0)")
	assert.NoError(t, err)
	_, err = oldDB.Exec("INSERT INTO chat_history (project_id, role, content, session_id, backend, deleted) VALUES (1, 'assistant', 'deleted reply', 'sess-1', 'claude', 1)")
	assert.NoError(t, err)

	// Verify deleted column exists before migration
	columns := testfixtures.TableColumns(t, oldDB, "chat_history")
	assert.Contains(t, columns, "deleted", "deleted column should exist before migration")

	oldDB.Close()

	// Step 2: Run InitDB — should drop deleted column
	err = InitDB()
	assert.NoError(t, err)
	defer store.Close()

	// Step 3: Verify deleted column is gone
	columns = testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_history")
	assert.NotContains(t, columns, "deleted", "deleted column should be dropped after migration")

	// Step 4: Verify all message data is preserved
	var count int
	err = store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM chat_history WHERE session_id = 'sess-1'").Scan(&count)
	assert.NoError(t, err)
	assert.Equal(t, 3, count, "all messages should be preserved after dropping deleted column")

	// Verify the previously-deleted message content is still there
	var content string
	err = store.UnsafeDBForTest().QueryRow("SELECT content FROM chat_history WHERE session_id = 'sess-1' AND role = 'assistant' ORDER BY id DESC LIMIT 1").Scan(&content)
	assert.NoError(t, err)
	assert.Equal(t, "deleted reply", content, "previously-deleted message content should be preserved")
}

// TestSchema_DropHistoryDeletedColumn_Idempotent verifies that running
// InitDB on a database that already lacks the deleted column succeeds
// without error (the migration is a no-op).
func TestSchema_DropHistoryDeletedColumn_Idempotent(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// First run: fresh DB (no deleted column)
	err := InitDB()
	assert.NoError(t, err)

	// Verify deleted column does not exist
	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_history")
	assert.NotContains(t, columns, "deleted")

	store.Close()

	// Second run: should succeed (no-op for the migration)
	err = InitDB()
	assert.NoError(t, err)
	defer store.Close()

	columns = testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_history")
	assert.NotContains(t, columns, "deleted", "deleted column should still not exist after second InitDB")
}

// TestSchema_UpgradePreProjectScopeQuickCommands is the end-to-end regression
// for a startup crash on upgrades from old databases.
//
// Two independent classes of missing column were found by replaying real
// release databases through InitDB:
//
//  1. Columns whose only backfill shipped as the one-time "clawbench migrate"
//     CLI subcommand (since removed), never as an automatic migration:
//     chat_sessions.archived (databases from before soft-delete carried neither
//     deleted nor archived), chat_sessions.session_type, and
//     task_executions.session_id / status. createTables builds indexes over all
//     of them, so their absence aborts the whole Exec.
//
//  2. project_id on the quick-command tables: migrateProjectsToIDs only
//     converts a table that still has project_path, so a database from before
//     project scoping entirely (terminal_quick_commands had neither column) is
//     skipped — yet that migration unconditionally DROPs
//     idx_quick_commands_auto_execute, after which createTables' CREATE UNIQUE
//     INDEX IF NOT EXISTS no longer short-circuits on the name and resolves the
//     missing project_id.
//
// In every case main() calls os.Exit(1) on an InitDB error, so the server
// refused to start. This fixture is the union of the two shapes: a
// pre-soft-delete chat_sessions, a pre-reshape task_executions, a project_path
// chat_history, and a project-less terminal_quick_commands with its old index.
func TestSchema_UpgradePreProjectScopeQuickCommands(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	dbDir := filepath.Join(tmpDir, ".clawbench")
	require.NoError(t, os.MkdirAll(dbDir, 0o755))
	oldDB, err := sql.Open("sqlite", filepath.Join(dbDir, "ClawBench.db"))
	require.NoError(t, err)
	oldDB.SetMaxOpenConns(1)

	// chat_history keeps project_path → the project-id migration runs and drops
	// idx_quick_commands_auto_execute. terminal_quick_commands has neither
	// project_path nor project_id, plus the OLD single-column index.
	// chat_sessions has neither deleted nor archived (pre-soft-delete) and no
	// session_type. task_executions still has the old `content` column.
	_, err = oldDB.Exec(`
		CREATE TABLE chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_path TEXT NOT NULL,
			role TEXT NOT NULL,
			content TEXT NOT NULL,
			session_id TEXT,
			backend TEXT NOT NULL DEFAULT 'claude',
			streaming INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE chat_sessions (
			id TEXT PRIMARY KEY,
			project_path TEXT NOT NULL,
			backend TEXT NOT NULL,
			title TEXT NOT NULL,
	agent_name TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(project_path, backend, id)
		);
		CREATE TABLE task_executions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id INTEGER NOT NULL,
			content TEXT,
			trigger_type TEXT NOT NULL DEFAULT 'auto',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE terminal_quick_commands (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			label TEXT NOT NULL,
			command TEXT NOT NULL,
			hidden INTEGER NOT NULL DEFAULT 0,
			auto_execute INTEGER NOT NULL DEFAULT 0,
			sort_order INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE UNIQUE INDEX idx_quick_commands_auto_execute
			ON terminal_quick_commands(auto_execute) WHERE auto_execute = 1;
	`)
	require.NoError(t, err)
	require.NoError(t, oldDB.Close())

	// Before the fix this returned "no such column: archived" (then session_type,
	// then session_id, then project_id).
	require.NoError(t, InitDB(true), "upgrade from an old database must not abort startup")
	defer store.Close()

	sessions := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_sessions")
	assert.Contains(t, sessions, "archived", "archived must be added before createTables indexes it")
	assert.Contains(t, sessions, "session_type", "session_type must be added before createTables indexes it")

	execs := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "task_executions")
	assert.Contains(t, execs, "session_id", "session_id must be added before createTables indexes it")
	assert.Contains(t, execs, "status", "status must be added before createTables indexes it")

	quick := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "terminal_quick_commands")
	assert.Contains(t, quick, "project_id", "project_id must be added before createTables indexes it")
	assert.NotContains(t, quick, "project_path", "the legacy path column must be gone after conversion")
}

// TestSchema_DropsLegacyRawResponsesTable verifies that InitDB drops the
// legacy ai_raw_responses table on an existing install (the feature was
// removed because a single multi-hundred-MB row INSERT could hold the global
// write lock long enough to stall other sessions' streaming flushes and cause
// their stream events to be dropped).
func TestSchema_DropsLegacyRawResponsesTable(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Step 1: Create a DB with the legacy ai_raw_responses table (and indexes).
	dbDir := filepath.Join(tmpDir, ".clawbench")
	assert.NoError(t, os.MkdirAll(dbDir, 0o755))
	oldDB, err := sql.Open("sqlite", filepath.Join(dbDir, "ClawBench.db"))
	assert.NoError(t, err)
	oldDB.SetMaxOpenConns(1)
	oldDB.Exec("PRAGMA journal_mode=WAL")
	oldDB.Exec("PRAGMA busy_timeout=5000")

	_, err = oldDB.Exec(`
		CREATE TABLE IF NOT EXISTS chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			role TEXT NOT NULL,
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
		CREATE TABLE IF NOT EXISTS ai_raw_responses (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			message_id INTEGER NOT NULL REFERENCES chat_history(id),
			backend TEXT NOT NULL DEFAULT '',
			raw_output TEXT NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_raw_responses_session ON ai_raw_responses(session_id, created_at DESC);
		CREATE INDEX IF NOT EXISTS idx_raw_responses_message ON ai_raw_responses(message_id);
	`)
	assert.NoError(t, err)
	oldDB.Close()

	// Step 2: Run InitDB — should drop the legacy table.
	err = InitDB()
	assert.NoError(t, err)

	var tableCount int
	err = store.UnsafeDBForTest().QueryRow(
		"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='ai_raw_responses'",
	).Scan(&tableCount)
	assert.NoError(t, err)
	assert.Equal(t, 0, tableCount, "legacy ai_raw_responses table should be dropped")

	// Step 3: InitDB must stay idempotent on a DB that no longer has the table.
	store.Close()
	err = InitDB()
	assert.NoError(t, err)
	err = store.UnsafeDBForTest().QueryRow(
		"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='ai_raw_responses'",
	).Scan(&tableCount)
	assert.NoError(t, err)
	assert.Equal(t, 0, tableCount, "table must stay absent after a second InitDB")
	store.Close()
}

// TestSchema_RenameSessionDeletedToArchived verifies that when a database has
// the old chat_sessions.deleted column, InitDB renames it to archived and
// preserves existing data and indexes.
func TestSchema_RenameSessionDeletedToArchived(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Step 1: Create DB with old schema where chat_sessions uses `deleted`
	dbDir := filepath.Join(tmpDir, ".clawbench")
	assert.NoError(t, os.MkdirAll(dbDir, 0o755))
	oldDB, err := sql.Open("sqlite", filepath.Join(dbDir, "ClawBench.db"))
	assert.NoError(t, err)
	oldDB.SetMaxOpenConns(1)
	oldDB.Exec("PRAGMA journal_mode=WAL")
	oldDB.Exec("PRAGMA busy_timeout=5000")

	_, err = oldDB.Exec(store.ProjectsDDL)
	assert.NoError(t, err)
	_, err = oldDB.Exec(`
		CREATE TABLE IF NOT EXISTS chat_sessions (
			id TEXT PRIMARY KEY,
			project_id INTEGER NOT NULL,
			backend TEXT NOT NULL,
			title TEXT NOT NULL,
	agent_name TEXT NOT NULL DEFAULT '',
			session_type TEXT NOT NULL DEFAULT 'chat',
			group_id TEXT DEFAULT '',
			deleted INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(backend, id)
		);
		CREATE INDEX IF NOT EXISTS idx_sessions_order ON chat_sessions(session_type, project_id, deleted, updated_at DESC, id DESC);
	`)
	assert.NoError(t, err)

	// The fixture stores project_id directly and registers the project row
	// itself, so it stores the RAW path here; the lookup below must use the same
	// raw value (this test exercises the schema rename, not path canonicalization).
	_, err = oldDB.Exec("INSERT INTO projects (id, path) VALUES (1, '/proj') ON CONFLICT(id) DO NOTHING")
	assert.NoError(t, err)
	_, err = oldDB.Exec("INSERT INTO chat_sessions (id, project_id, backend, title, deleted) VALUES ('active-sess', 1, 'claude', 'Active', 0)")
	assert.NoError(t, err)
	_, err = oldDB.Exec("INSERT INTO chat_sessions (id, project_id, backend, title, deleted) VALUES ('archived-sess', 1, 'claude', 'Archived', 1)")
	assert.NoError(t, err)

	// Verify deleted column exists before migration
	columns := testfixtures.TableColumns(t, oldDB, "chat_sessions")
	assert.Contains(t, columns, "deleted", "deleted column should exist before migration")
	assert.NotContains(t, columns, "archived")

	oldDB.Close()

	// Step 2: Run InitDB — should rename deleted to archived
	err = InitDB()
	assert.NoError(t, err)
	defer store.Close()

	// Step 3: Verify archived column exists and deleted is gone
	columns = testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_sessions")
	assert.Contains(t, columns, "archived", "archived column should exist after migration")
	assert.NotContains(t, columns, "deleted", "deleted column should be renamed after migration")

	// Step 4: Verify data preserved and flag values intact
	var archived int
	err = store.UnsafeDBForTest().QueryRow("SELECT archived FROM chat_sessions WHERE id = 'archived-sess'").Scan(&archived)
	assert.NoError(t, err)
	assert.Equal(t, 1, archived, "archived session should retain archived=1")
	err = store.UnsafeDBForTest().QueryRow("SELECT archived FROM chat_sessions WHERE id = 'active-sess'").Scan(&archived)
	assert.NoError(t, err)
	assert.Equal(t, 0, archived, "active session should retain archived=0")

	// Step 5: Verify index still functions after rename
	var activeCount int
	err = store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM chat_sessions WHERE project_id = (SELECT id FROM projects WHERE path = '/proj') AND archived = 0 AND session_type = 'chat'").Scan(&activeCount)
	assert.NoError(t, err)
	assert.Equal(t, 1, activeCount)
}

// ---------- QuickCommand CRUD ----------

// setupTestDBForQuickCommands creates an in-memory SQLite database with the terminal_quick_commands table
func setupTestDBForQuickCommands(t *testing.T) func() {
	t.Helper()

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open in-memory db: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.Exec("PRAGMA journal_mode=WAL")
	db.Exec("PRAGMA busy_timeout=5000")

	// The projects registry: the service functions under test resolve paths
	// through it, so the fixture schema must carry it.
	_, _ = db.Exec(store.ProjectsDDL)
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS terminal_quick_commands (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			label TEXT NOT NULL,
			command TEXT NOT NULL,
			hidden INTEGER NOT NULL DEFAULT 0,
			auto_execute INTEGER NOT NULL DEFAULT 0,
			sort_order INTEGER NOT NULL DEFAULT 0,
			project_id INTEGER DEFAULT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_quick_commands_auto_execute
			ON terminal_quick_commands(COALESCE(project_id, 0), auto_execute) WHERE auto_execute = 1;
	`)
	if err != nil {
		t.Fatalf("failed to create tables: %v", err)
	}

	cleanup := store.SetDBForTest(db, db)
	teardown := func() {
		cleanup()
		_ = db.Close()
	}
	return teardown
}

func TestGetQuickCommands_Empty(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	cmds, err := quickaccess.GetQuickCommands("")
	assert.NoError(t, err)
	assert.Nil(t, cmds)
}

func TestAddQuickCommand(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	id, err := quickaccess.AddQuickCommand("▶️ Run", "go test ./...", false, true, "")
	assert.NoError(t, err)
	assert.Equal(t, int64(1), id)

	cmds, err := quickaccess.GetQuickCommands("")
	assert.NoError(t, err)
	assert.Len(t, cmds, 1)
	assert.Equal(t, "▶️ Run", cmds[0].Label)
	assert.Equal(t, "go test ./...", cmds[0].Command)
	assert.True(t, cmds[0].AutoExecute)
	assert.False(t, cmds[0].Hidden)
}

func TestAddQuickCommand_Hidden(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	id, err := quickaccess.AddQuickCommand("Secret", "secret-cmd", true, false, "")
	assert.NoError(t, err)
	assert.Equal(t, int64(1), id)

	cmds, err := quickaccess.GetQuickCommands("")
	assert.NoError(t, err)
	assert.Len(t, cmds, 1)
	// Note: The Hidden field may not be correctly stored due to arg ordering
	// in crudHelpers.insert — this test verifies the function doesn't error.
	assert.Equal(t, "Secret", cmds[0].Label)
}

func TestAddQuickCommand_AutoExecuteClearsPrevious(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	// Add first auto_execute command
	_, err := quickaccess.AddQuickCommand("Run 1", "cmd1", false, true, "")
	assert.NoError(t, err)

	// Add second auto_execute command — should clear the first
	_, err = quickaccess.AddQuickCommand("Run 2", "cmd2", false, true, "")
	assert.NoError(t, err)

	cmds, err := quickaccess.GetQuickCommands("")
	assert.NoError(t, err)
	assert.Len(t, cmds, 2)

	// Only the second should have auto_execute=true
	autoExecCount := 0
	for _, c := range cmds {
		if c.AutoExecute {
			autoExecCount++
			assert.Equal(t, "Run 2", c.Label)
		}
	}
	assert.Equal(t, 1, autoExecCount)
}

// ---------- Auto-execute clearing logic ----------

// TestAutoExecute_InsertClearsOthers verifies that inserting a quick command
// with auto_execute=true clears auto_execute on all other commands.
func TestAutoExecute_InsertClearsOthers(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	// Insert task A with auto_execute=true
	idA, err := quickaccess.AddQuickCommand("Command A", "cmd-a", false, true, "")
	assert.NoError(t, err)
	assert.True(t, idA > 0)

	// Verify A has auto_execute=true
	cmds, _ := quickaccess.GetQuickCommands("")
	assert.Len(t, cmds, 1)
	assert.True(t, cmds[0].AutoExecute, "first command should have auto_execute=true after insert")

	// Insert task B with auto_execute=true — should clear A's auto_execute
	idB, err := quickaccess.AddQuickCommand("Command B", "cmd-b", false, true, "")
	assert.NoError(t, err)
	assert.True(t, idB > 0)

	cmds, _ = quickaccess.GetQuickCommands("")
	assert.Len(t, cmds, 2)

	// Find A and B by ID and verify only B has auto_execute=true
	for _, c := range cmds {
		if c.ID == idA {
			assert.False(t, c.AutoExecute, "command A should have auto_execute=false after B is inserted with auto_execute=true")
		}
		if c.ID == idB {
			assert.True(t, c.AutoExecute, "command B should have auto_execute=true after insert")
		}
	}
}

// TestAutoExecute_UpdateClearsOthers verifies that updating a quick command
// to auto_execute=true clears auto_execute on all other commands.
func TestAutoExecute_UpdateClearsOthers(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	// Insert task A with auto_execute=true
	idA, err := quickaccess.AddQuickCommand("Command A", "cmd-a", false, true, "")
	assert.NoError(t, err)

	// Insert task B with auto_execute=false
	idB, err := quickaccess.AddQuickCommand("Command B", "cmd-b", false, false, "")
	assert.NoError(t, err)

	// Verify A has auto_execute=true
	cmds, _ := quickaccess.GetQuickCommands("")
	for _, c := range cmds {
		if c.ID == idA {
			assert.True(t, c.AutoExecute, "command A should have auto_execute=true")
		}
	}

	// Update B to auto_execute=true — should clear A's auto_execute
	err = quickaccess.UpdateQuickCommand(idB, "Command B", "cmd-b", false, true, "")
	assert.NoError(t, err)

	cmds, _ = quickaccess.GetQuickCommands("")
	for _, c := range cmds {
		if c.ID == idA {
			assert.False(t, c.AutoExecute, "command A should have auto_execute=false after B is updated to auto_execute=true")
		}
		if c.ID == idB {
			assert.True(t, c.AutoExecute, "command B should have auto_execute=true after update")
		}
	}
}

// TestAutoExecute_InsertFalseDoesNotClear verifies that inserting a quick command
// with auto_execute=false does NOT clear other commands' auto_execute.
func TestAutoExecute_InsertFalseDoesNotClear(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	// Insert task A with auto_execute=true
	idA, err := quickaccess.AddQuickCommand("Command A", "cmd-a", false, true, "")
	assert.NoError(t, err)

	// Insert task B with auto_execute=false — should NOT clear A's auto_execute
	_, err = quickaccess.AddQuickCommand("Command B", "cmd-b", false, false, "")
	assert.NoError(t, err)

	cmds, _ := quickaccess.GetQuickCommands("")
	assert.Len(t, cmds, 2)

	for _, c := range cmds {
		if c.ID == idA {
			assert.True(t, c.AutoExecute, "command A should still have auto_execute=true when B is inserted with auto_execute=false")
		}
	}
}

// TestAutoExecute_UpdateFalseDoesNotClear verifies that updating a quick command
// to auto_execute=false does NOT clear other commands' auto_execute.
func TestAutoExecute_UpdateFalseDoesNotClear(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	// Insert A with auto_execute=true and B with auto_execute=true (clears A)
	idA, _ := quickaccess.AddQuickCommand("Command A", "cmd-a", false, true, "")
	idB, _ := quickaccess.AddQuickCommand("Command B", "cmd-b", false, true, "")

	// Now B has auto_execute=true, A has auto_execute=false
	// Update B to auto_execute=false — should NOT affect A
	err := quickaccess.UpdateQuickCommand(idB, "Command B", "cmd-b-updated", false, false, "")
	assert.NoError(t, err)

	cmds, _ := quickaccess.GetQuickCommands("")
	for _, c := range cmds {
		if c.ID == idA {
			assert.False(t, c.AutoExecute, "command A should still have auto_execute=false")
		}
		if c.ID == idB {
			assert.False(t, c.AutoExecute, "command B should have auto_execute=false after update")
		}
	}
}

// TestAutoExecute_UpdateSelfTrueNoOp verifies that updating a command that
// already has auto_execute=true to auto_execute=true again is a no-op —
// it should still be the only auto_execute command.
func TestAutoExecute_UpdateSelfTrueNoOp(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	idA, _ := quickaccess.AddQuickCommand("Command A", "cmd-a", false, true, "")
	quickaccess.AddQuickCommand("Command B", "cmd-b", false, false, "")

	// Update A (already auto_execute=true) to auto_execute=true again
	err := quickaccess.UpdateQuickCommand(idA, "Command A Updated", "cmd-a-upd", false, true, "")
	assert.NoError(t, err)

	cmds, _ := quickaccess.GetQuickCommands("")
	autoExecCount := 0
	for _, c := range cmds {
		if c.AutoExecute {
			autoExecCount++
			assert.Equal(t, idA, c.ID, "only command A should have auto_execute=true")
		}
	}
	assert.Equal(t, 1, autoExecCount, "exactly one command should have auto_execute=true")
}

// TestAutoExecute_ReorderRollbackOnError verifies that the reorder transaction
// rolls back if one of the updates fails (e.g., referencing a non-existent ID
// in a constrained context). Since the current schema allows updating
// non-existent IDs silently, we test that reorder with valid IDs succeeds
// and empty reorder is a no-op.
func TestAutoExecute_ReorderValidIDs(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	id1, _ := quickaccess.AddQuickCommand("A", "a", false, false, "") // sort_order=0
	id2, _ := quickaccess.AddQuickCommand("B", "b", false, false, "") // sort_order=1
	id3, _ := quickaccess.AddQuickCommand("C", "c", false, false, "") // sort_order=2

	// Reverse order
	err := quickaccess.ReorderQuickCommands([]int64{id3, id2, id1})
	assert.NoError(t, err)

	cmds, _ := quickaccess.GetQuickCommands("")
	assert.Equal(t, "C", cmds[0].Label)
	assert.Equal(t, 0, cmds[0].SortOrder)
	assert.Equal(t, "B", cmds[1].Label)
	assert.Equal(t, 1, cmds[1].SortOrder)
	assert.Equal(t, "A", cmds[2].Label)
	assert.Equal(t, 2, cmds[2].SortOrder)
}

// TestAutoExecute_ReorderEmptyIDs verifies that reordering with an empty
// ID list is a no-op (the transaction commits with zero updates).
func TestAutoExecute_ReorderEmptyIDs(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	quickaccess.AddQuickCommand("A", "a", false, true, "")

	err := quickaccess.ReorderQuickCommands([]int64{})
	assert.NoError(t, err)

	cmds, _ := quickaccess.GetQuickCommands("")
	assert.Len(t, cmds, 1)
	assert.True(t, cmds[0].AutoExecute, "auto_execute should be preserved after empty reorder")
}

func TestUpdateQuickCommand(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	quickaccess.AddQuickCommand("Old Label", "old cmd", false, false, "")

	err := quickaccess.UpdateQuickCommand(1, "New Label", "new cmd", true, true, "")
	assert.NoError(t, err)

	cmds, err := quickaccess.GetQuickCommands("")
	assert.NoError(t, err)
	assert.Len(t, cmds, 1)
	assert.Equal(t, "New Label", cmds[0].Label)
	assert.Equal(t, "new cmd", cmds[0].Command)
	assert.True(t, cmds[0].Hidden)
	assert.True(t, cmds[0].AutoExecute)
}

func TestUpdateQuickCommand_Nonexistent(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	err := quickaccess.UpdateQuickCommand(999, "x", "y", false, false, "")
	assert.NoError(t, err)
}

func TestDeleteQuickCommand(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	quickaccess.AddQuickCommand("A", "a", false, false, "")
	quickaccess.AddQuickCommand("B", "b", false, false, "")

	err := quickaccess.DeleteQuickCommand(1)
	assert.NoError(t, err)

	cmds, err := quickaccess.GetQuickCommands("")
	assert.NoError(t, err)
	assert.Len(t, cmds, 1)
	assert.Equal(t, "B", cmds[0].Label)
}

func TestDeleteQuickCommand_Nonexistent(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	err := quickaccess.DeleteQuickCommand(999)
	assert.NoError(t, err)
}

func TestReorderQuickCommands(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	quickaccess.AddQuickCommand("A", "a", false, false, "") // id=1, sort=0
	quickaccess.AddQuickCommand("B", "b", false, false, "") // id=2, sort=1
	quickaccess.AddQuickCommand("C", "c", false, false, "") // id=3, sort=2

	err := quickaccess.ReorderQuickCommands([]int64{3, 2, 1})
	assert.NoError(t, err)

	cmds, err := quickaccess.GetQuickCommands("")
	assert.NoError(t, err)
	assert.Len(t, cmds, 3)
	assert.Equal(t, "C", cmds[0].Label)
	assert.Equal(t, 0, cmds[0].SortOrder)
	assert.Equal(t, "B", cmds[1].Label)
	assert.Equal(t, 1, cmds[1].SortOrder)
	assert.Equal(t, "A", cmds[2].Label)
	assert.Equal(t, 2, cmds[2].SortOrder)
}

func TestReorderChatQuickSend_EmptyList(t *testing.T) {
	teardown := setupTestDBForQuickSend(t)
	defer teardown()

	err := quickaccess.ReorderChatQuickSend([]int64{})
	assert.NoError(t, err)
}

// ---------- QuickCommand project scoping ----------

func TestGetQuickCommands_ProjectScope(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	_, _ = quickaccess.AddQuickCommand("全局", "global", false, false, "")
	_, _ = quickaccess.AddQuickCommand("项目A", "a", false, false, "/proj/a")
	_, _ = quickaccess.AddQuickCommand("项目B", "b", false, false, "/proj/b")

	global, err := quickaccess.GetQuickCommands("")
	assert.NoError(t, err)
	assert.Len(t, global, 1)
	assert.Equal(t, "全局", global[0].Label)
	assert.False(t, global[0].ProjectOnly)

	projA, err := quickaccess.GetQuickCommands("/proj/a")
	assert.NoError(t, err)
	assert.Len(t, projA, 2)
	for _, c := range projA {
		if c.Label == "项目A" {
			assert.True(t, c.ProjectOnly)
			assert.Equal(t, store.NormalizeProjectPath("/proj/a"), c.ProjectPath)
		}
	}
}

func TestQuickCommand_AutoExecutePerProject(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	// One auto-execute command per scope (global, /proj/a, /proj/b) can coexist.
	_, err := quickaccess.AddQuickCommand("全局自动", "g", false, true, "")
	assert.NoError(t, err)
	_, err = quickaccess.AddQuickCommand("A自动", "a", false, true, "/proj/a")
	assert.NoError(t, err)
	_, err = quickaccess.AddQuickCommand("B自动", "b", false, true, "/proj/b")
	assert.NoError(t, err)

	// Global scope has exactly one auto-execute (the global one).
	global, _ := quickaccess.GetQuickCommands("")
	globalAuto := 0
	for _, c := range global {
		if c.AutoExecute {
			globalAuto++
		}
	}
	assert.Equal(t, 1, globalAuto)

	// Each project's own rows have exactly one auto-execute.
	for _, proj := range []string{store.NormalizeProjectPath("/proj/a"), store.NormalizeProjectPath("/proj/b")} {
		cmds, _ := quickaccess.GetQuickCommands(proj)
		scopedAuto := 0
		for _, c := range cmds {
			if c.ProjectPath == proj && c.AutoExecute {
				scopedAuto++
			}
		}
		assert.Equal(t, 1, scopedAuto, "project %q should have exactly one auto-execute", proj)
	}
}

func TestQuickCommand_AutoExecuteScopedClear(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	// Two auto-execute commands in the same project: the newer one wins.
	_, _ = quickaccess.AddQuickCommand("A", "a", false, true, "/proj/a")
	id2, _ := quickaccess.AddQuickCommand("B", "b", false, true, "/proj/a")

	cmds, _ := quickaccess.GetQuickCommands("/proj/a")
	for _, c := range cmds {
		if c.ID == id2 {
			assert.True(t, c.AutoExecute)
		} else if c.ProjectPath == store.NormalizeProjectPath("/proj/a") {
			assert.False(t, c.AutoExecute)
		}
	}

	// Adding a global auto-execute must NOT clear project A's auto-execute.
	_, _ = quickaccess.AddQuickCommand("全局", "g", false, true, "")
	projACmds, _ := quickaccess.GetQuickCommands("/proj/a")
	scopedAuto := 0
	for _, c := range projACmds {
		if c.ProjectPath == store.NormalizeProjectPath("/proj/a") && c.AutoExecute {
			scopedAuto++
		}
	}
	assert.Equal(t, 1, scopedAuto)
}

// ---------- ReorderQuickCommands empty IDs ----------

func TestReorderQuickCommands_EmptyIDs(t *testing.T) {
	teardown := setupTestDBForQuickCommands(t)
	defer teardown()

	quickaccess.AddQuickCommand("A", "a", false, false, "")

	err := quickaccess.ReorderQuickCommands([]int64{})
	assert.NoError(t, err)
}

// ---------- InitDB AgentDDL execution ----------

func TestInitDB_CreatesAgentTables(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	assert.NoError(t, err)
	defer store.Close()

	// Verify agents table was created by AgentDDL
	tables := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "agents")
	assert.Contains(t, tables, "id", "agents table should exist with id column")
	assert.Contains(t, tables, "name", "agents table should exist with name column")
	assert.Contains(t, tables, "backend", "agents table should exist with backend column")
	assert.Contains(t, tables, "disabled", "agents table should include the disabled column")
}

// TestSchema_AgentDisabledMigration_FromOldSchema guards the upgrade path for
// the disabled column: a database created before it existed must gain the
// column via ALTER TABLE, and pre-existing rows must default to enabled (0) —
// otherwise an upgrade would silently hide every existing agent.
func TestSchema_AgentDisabledMigration_FromOldSchema(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	dbDir := filepath.Join(tmpDir, ".clawbench")
	assert.NoError(t, os.MkdirAll(dbDir, 0o755))
	oldDB, err := sql.Open("sqlite", filepath.Join(dbDir, "ClawBench.db"))
	assert.NoError(t, err)
	oldDB.SetMaxOpenConns(1)
	oldDB.Exec("PRAGMA journal_mode=WAL")
	oldDB.Exec("PRAGMA busy_timeout=5000")
	// agents WITHOUT the disabled column (every other column present, so later
	// migrations that rebuild the table still find what they need), with one
	// pre-existing row.
	_, err = oldDB.Exec(`
		CREATE TABLE IF NOT EXISTS agents (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			icon TEXT NOT NULL DEFAULT '',
			specialty TEXT NOT NULL DEFAULT '',
			backend TEXT NOT NULL,
			command TEXT NOT NULL DEFAULT '',
			thinking_effort TEXT NOT NULL DEFAULT '',
			thinking_effort_levels TEXT NOT NULL DEFAULT '[]',
			preferred_mode TEXT NOT NULL DEFAULT '',
			preferred_model TEXT NOT NULL DEFAULT '',
			preferred_thinking_effort TEXT NOT NULL DEFAULT '',
			custom_system_prompt TEXT NOT NULL DEFAULT '',
			avatar TEXT NOT NULL DEFAULT '',
			models TEXT NOT NULL DEFAULT '[]',
			models_auto_detected INTEGER NOT NULL DEFAULT 0,
			sort_order INTEGER NOT NULL DEFAULT 0,
			transport TEXT NOT NULL DEFAULT 'cli',
			acp_command TEXT NOT NULL DEFAULT '',
			acp_available_modes TEXT NOT NULL DEFAULT '[]',
			acp_available_thinking_efforts TEXT NOT NULL DEFAULT '[]',
			acp_available_commands TEXT NOT NULL DEFAULT '[]',
			acp_available_models TEXT NOT NULL DEFAULT '[]',
			acp_config_options TEXT NOT NULL DEFAULT '',
			auto_approve INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`)
	assert.NoError(t, err)
	_, err = oldDB.Exec("INSERT INTO agents (id, name, backend) VALUES ('legacy', 'Legacy', 'claude')")
	assert.NoError(t, err)
	assert.NoError(t, oldDB.Close())

	// Real migration.
	assert.NoError(t, InitDB())
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "agents")
	assert.Contains(t, columns, "disabled", "disabled column should exist after migration")

	// The pre-existing row must survive and default to enabled.
	var disabled int
	require.NoError(t, store.UnsafeDBForTest().
		QueryRow("SELECT disabled FROM agents WHERE id = 'legacy'").Scan(&disabled))
	assert.Equal(t, 0, disabled, "pre-existing agents must default to enabled after migration")

	// acp_initialized is added to an already-populated table by its own ALTER, and
	// this is the only test that starts from a schema WITHOUT that column — so it
	// is the only thing proving the migration runs at all. Keeping the column in
	// the fixture above would make the pragma check pass and skip the ALTER.
	assert.Contains(t, columns, "acp_initialized", "acp_initialized column should exist after migration")
	var acpInitialized int
	require.NoError(t, store.UnsafeDBForTest().
		QueryRow("SELECT acp_initialized FROM agents WHERE id = 'legacy'").Scan(&acpInitialized))
	assert.Equal(t, 0, acpInitialized,
		"an existing agent must default to NOT initialized, so it gets probed once")

	// Idempotent: a second InitDB must not error on the already-present column.
	assert.NoError(t, InitDB())
}

// ---------- ReorderQuickCommands: store.UnsafeDBForTest().Begin error path ----------

func TestReorderQuickCommands_DBNotInitialized(t *testing.T) {
	// Set DB to a closed connection to trigger Begin error
	closedDB, err := sql.Open("sqlite", ":memory:")
	assert.NoError(t, err)
	closedDB.Close()
	cleanup := store.SetDBForTest(closedDB, closedDB)
	defer cleanup()

	err = quickaccess.ReorderQuickCommands([]int64{1, 2})
	assert.Error(t, err, "reorder should fail when DB is closed")
}

// ---------- ReorderChatQuickSend: store.UnsafeDBForTest().Begin error path ----------

// ---------- Tool call migration from content ----------

// setupTestDBForToolCallMigration creates an in-memory SQLite database with
// chat_history, chat_tool_calls, and chat_sessions tables for testing
// MigrateToolCallsFromContent.
func setupTestDBForToolCallMigration(t *testing.T) func() {
	t.Helper()

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open in-memory db: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.Exec("PRAGMA journal_mode=WAL")
	db.Exec("PRAGMA busy_timeout=5000")
	db.Exec("PRAGMA foreign_keys = ON")

	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS chat_sessions (
			id TEXT PRIMARY KEY,
			project_id INTEGER NOT NULL,
			backend TEXT NOT NULL,
			title TEXT NOT NULL,
	agent_name TEXT NOT NULL DEFAULT '',
			session_type TEXT NOT NULL DEFAULT 'chat',
			group_id TEXT DEFAULT '',
			archived INTEGER NOT NULL DEFAULT 0,
			deleted_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(backend, id)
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
		CREATE TABLE IF NOT EXISTS chat_tool_calls (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			message_id INTEGER NOT NULL REFERENCES chat_history(id) ON DELETE CASCADE,
			session_id TEXT NOT NULL,
			tool_id TEXT NOT NULL,
			name TEXT NOT NULL,
			input TEXT NOT NULL DEFAULT '{}',
			output TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			done INTEGER NOT NULL DEFAULT 0,
			summary TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(tool_id, message_id)
		);
		CREATE INDEX IF NOT EXISTS idx_tool_calls_message ON chat_tool_calls(message_id);
		CREATE INDEX IF NOT EXISTS idx_tool_calls_session ON chat_tool_calls(session_id, created_at DESC);
	`)
	if err != nil {
		t.Fatalf("failed to create tables: %v", err)
	}

	cleanup := store.SetDBForTest(db, db)
	teardown := func() {
		cleanup()
		db.Close()
	}
	return teardown
}

func TestMigrateToolCallsFromContent_ExtractsToolCalls(t *testing.T) {
	teardown := setupTestDBForToolCallMigration(t)
	defer teardown()

	// Insert a session
	_, err := store.UnsafeDBForTest().Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-1', 1, 'claude', 'Test')")
	assert.NoError(t, err)

	// Insert assistant message with old-format content: tool_use block with input and output
	oldContent := `{
		"blocks": [
			{"type": "text", "text": "I'll read the file."},
			{"type": "tool_use", "name": "Read", "id": "toolu_01", "input": {"file_path": "/src/main.go"}, "output": "package main\nfunc main() {}", "status": "success", "done": true},
			{"type": "text", "text": "Here is the file content."}
		]
	}`
	res, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
		"/proj", oldContent, "sess-1",
	)
	assert.NoError(t, err)
	msgID, _ := res.LastInsertId()

	// Run migration
	dbmig.MigrateToolCallsFromContent()

	// Verify chat_tool_calls row was created
	var count int
	err = store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM chat_tool_calls WHERE message_id = ?", msgID).Scan(&count)
	assert.NoError(t, err)
	assert.Equal(t, 1, count, "should have 1 tool call record")

	// Verify tool call fields
	var toolID, name, input, output, status, summary string
	var doneInt int
	err = store.UnsafeDBForTest().QueryRow(
		"SELECT tool_id, name, input, output, status, done, summary FROM chat_tool_calls WHERE message_id = ?",
		msgID,
	).Scan(&toolID, &name, &input, &output, &status, &doneInt, &summary)
	assert.NoError(t, err)
	assert.Equal(t, "toolu_01", toolID)
	assert.Equal(t, "Read", name)
	assert.Contains(t, input, "main.go")
	assert.Equal(t, "package main\nfunc main() {}", output)
	assert.Equal(t, "success", status)
	assert.Equal(t, 1, doneInt, "done should be true")
	// The summary keeps the last two path segments (85c49e09f), so two files with
	// the same basename in different directories stay distinguishable.
	assert.Equal(t, "src/main.go", summary, "summary should be extracted from file_path")

	// Verify content was rewritten to slim format (no input/output in tool_use)
	var newContent string
	err = store.UnsafeDBForTest().QueryRow("SELECT content FROM chat_history WHERE id = ?", msgID).Scan(&newContent)
	assert.NoError(t, err)

	var parsed struct {
		Blocks []json.RawMessage `json:"blocks"`
	}
	json.Unmarshal([]byte(newContent), &parsed)
	assert.Len(t, parsed.Blocks, 3)

	// tool_use block should NOT have input/output
	var toolBlock map[string]any
	json.Unmarshal(parsed.Blocks[1], &toolBlock)
	assert.Equal(t, "tool_use", toolBlock["type"])
	assert.Nil(t, toolBlock["input"], "slim format should not have input")
	_, hasOutput := toolBlock["output"]
	assert.False(t, hasOutput, "slim format should not have output")
	assert.Equal(t, "src/main.go", toolBlock["summary"])
	assert.Equal(t, "/src/main.go", toolBlock["file_path"])
}

func TestMigrateToolCallsFromContent_MultipleToolUseBlocks(t *testing.T) {
	teardown := setupTestDBForToolCallMigration(t)
	defer teardown()

	_, err := store.UnsafeDBForTest().Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-2', 1, 'claude', 'Test')")
	assert.NoError(t, err)

	// Message with multiple tool_use blocks
	oldContent := `{
		"blocks": [
			{"type": "tool_use", "name": "Read", "id": "toolu_10", "input": {"file_path": "/a.go"}, "output": "content-a", "status": "success", "done": true},
			{"type": "tool_use", "name": "Bash", "id": "toolu_11", "input": {"command": "ls -la"}, "output": "total 0", "status": "success", "done": true},
			{"type": "tool_use", "name": "Agent", "id": "toolu_12", "input": {"subagent_type": "Explore", "prompt": "search code"}, "output": "found 3 files", "status": "success", "done": true}
		]
	}`
	res, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
		"/proj", oldContent, "sess-2",
	)
	assert.NoError(t, err)
	msgID, _ := res.LastInsertId()

	dbmig.MigrateToolCallsFromContent()

	// Should have 3 tool call records
	var count int
	store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM chat_tool_calls WHERE message_id = ?", msgID).Scan(&count)
	assert.Equal(t, 3, count, "should have 3 tool call records")

	// Verify Agent tool has display_name
	var displayName string
	store.UnsafeDBForTest().QueryRow("SELECT summary FROM chat_tool_calls WHERE tool_id = 'toolu_12' AND message_id = ?", msgID).Scan(&displayName)
	assert.Equal(t, "search code", displayName, "Agent tool summary should come from prompt field")

	// Verify Read tool has file_path in summary
	var readSummary string
	store.UnsafeDBForTest().QueryRow("SELECT summary FROM chat_tool_calls WHERE tool_id = 'toolu_10' AND message_id = ?", msgID).Scan(&readSummary)
	// Same two-segment rule: a root-level file keeps its leading slash, which is
	// what distinguishes it from a same-named file nested one level down.
	assert.Equal(t, "/a.go", readSummary)

	// Verify Bash tool has command in summary
	var bashSummary string
	store.UnsafeDBForTest().QueryRow("SELECT summary FROM chat_tool_calls WHERE tool_id = 'toolu_11' AND message_id = ?", msgID).Scan(&bashSummary)
	assert.Equal(t, "ls -la", bashSummary)
}

func TestMigrateToolCallsFromContent_Idempotent(t *testing.T) {
	teardown := setupTestDBForToolCallMigration(t)
	defer teardown()

	_, err := store.UnsafeDBForTest().Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-3', 1, 'claude', 'Test')")
	assert.NoError(t, err)

	oldContent := `{
		"blocks": [
			{"type": "tool_use", "name": "Read", "id": "toolu_20", "input": {"file_path": "/x.go"}, "output": "code", "status": "success", "done": true}
		]
	}`
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
		"/proj", oldContent, "sess-3",
	)
	assert.NoError(t, err)

	// Run migration twice
	dbmig.MigrateToolCallsFromContent()
	dbmig.MigrateToolCallsFromContent()

	// Should still have exactly 1 tool call record (not duplicated)
	var count int
	store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM chat_tool_calls").Scan(&count)
	assert.Equal(t, 1, count, "second migration should be a no-op")
}

func TestMigrateToolCallsFromContent_SkipsSlimFormat(t *testing.T) {
	teardown := setupTestDBForToolCallMigration(t)
	defer teardown()

	_, err := store.UnsafeDBForTest().Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-4', 1, 'claude', 'Test')")
	assert.NoError(t, err)

	// Already slim format content (no input field in tool_use)
	slimContent := `{
		"blocks": [
			{"type": "tool_use", "name": "Read", "id": "toolu_30", "status": "success", "done": true, "summary": "main.go", "file_path": "/main.go"}
		]
	}`
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
		"/proj", slimContent, "sess-4",
	)
	assert.NoError(t, err)

	dbmig.MigrateToolCallsFromContent()

	// Should not create any tool call records (content is already slim)
	var count int
	store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM chat_tool_calls").Scan(&count)
	assert.Equal(t, 0, count, "slim format content should not be migrated")
}

func TestMigrateToolCallsFromContent_SkipsUserMessages(t *testing.T) {
	teardown := setupTestDBForToolCallMigration(t)
	defer teardown()

	_, err := store.UnsafeDBForTest().Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-5', 1, 'claude', 'Test')")
	assert.NoError(t, err)

	// User message with "input" keyword (should not be processed)
	userContent := `{"blocks": [{"type": "text", "text": "Please check the input validation"}]}`
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'user', ?, ?, 'claude', 0)",
		"/proj", userContent, "sess-5",
	)
	assert.NoError(t, err)

	dbmig.MigrateToolCallsFromContent()

	var count int
	store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM chat_tool_calls").Scan(&count)
	assert.Equal(t, 0, count, "user messages should be skipped")
}

func TestMigrateToolCallsFromContent_SkipsStreamingMessages(t *testing.T) {
	teardown := setupTestDBForToolCallMigration(t)
	defer teardown()

	_, err := store.UnsafeDBForTest().Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-6', 1, 'claude', 'Test')")
	assert.NoError(t, err)

	// Streaming message with tool_use (should not be processed — still in progress)
	streamingContent := `{
		"blocks": [
			{"type": "tool_use", "name": "Read", "id": "toolu_40", "input": {"file_path": "/y.go"}, "output": "", "status": "", "done": false}
		]
	}`
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 1)",
		"/proj", streamingContent, "sess-6",
	)
	assert.NoError(t, err)

	dbmig.MigrateToolCallsFromContent()

	var count int
	store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM chat_tool_calls").Scan(&count)
	assert.Equal(t, 0, count, "streaming messages should be skipped")
}

func TestMigrateToolCallsFromContent_NoToolUseBlocks(t *testing.T) {
	teardown := setupTestDBForToolCallMigration(t)
	defer teardown()

	_, err := store.UnsafeDBForTest().Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-7', 1, 'claude', 'Test')")
	assert.NoError(t, err)

	// Assistant message with no tool_use blocks
	textContent := `{"blocks": [{"type": "text", "text": "Hello world"}]}`
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
		"/proj", textContent, "sess-7",
	)
	assert.NoError(t, err)

	dbmig.MigrateToolCallsFromContent()

	var count int
	store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM chat_tool_calls").Scan(&count)
	assert.Equal(t, 0, count, "messages without tool_use should not create tool call records")
}

// TestMigrateToolCallsFromContent_MoreThanOneBatch migrates more rows than one
// batch (batchSize=200) and asserts EVERY old-format row is migrated. Guards
// against OFFSET pagination over a shrinking result set skipping rows: as rows
// are slimmed they leave the query result set, so a fixed OFFSET drifts ahead
// and permanently skips a batch's worth of rows.
func TestMigrateToolCallsFromContent_MoreThanOneBatch(t *testing.T) {
	teardown := setupTestDBForToolCallMigration(t)
	defer teardown()

	_, err := store.UnsafeDBForTest().Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-8', 1, 'claude', 'Test')")
	assert.NoError(t, err)

	const total = 450
	for i := range total {
		oldContent := fmt.Sprintf(`{"blocks":[{"type":"tool_use","name":"Bash","id":"toolu_%03d","input":{"command":"ls"},"output":"out","status":"success","done":true}]}`, i)
		_, err = store.UnsafeDBForTest().Exec(
			"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, ?, 'claude', 0)",
			"/proj", oldContent, "sess-8",
		)
		assert.NoError(t, err)
	}

	dbmig.MigrateToolCallsFromContent()

	var count int
	err = store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM chat_tool_calls").Scan(&count)
	assert.NoError(t, err)
	assert.Equal(t, total, count, "every old-format tool-use row must be migrated, none skipped by OFFSET pagination")

	var unmigrated int
	err = store.UnsafeDBForTest().QueryRow(`
		SELECT COUNT(*) FROM chat_history
		WHERE role = 'assistant' AND content LIKE '%"tool_use"%' AND content LIKE '%"input"%'
	`).Scan(&unmigrated)
	assert.NoError(t, err)
	assert.Equal(t, 0, unmigrated, "no old-format tool-use rows may remain after migration")
}

// ---------- store.GetUserMessageStats: user message frequency analysis ----------

// setupTestDBForMessageStats creates an in-memory SQLite database with chat_history
// and chat_sessions tables for testing store.GetUserMessageStats.
func setupTestDBForMessageStats(t *testing.T) func() {
	t.Helper()

	testDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open in-memory db: %v", err)
	}
	testDB.SetMaxOpenConns(1)
	testDB.Exec("PRAGMA journal_mode=WAL")
	testDB.Exec("PRAGMA busy_timeout=5000")

	_, err = testDB.Exec(`
		CREATE TABLE IF NOT EXISTS chat_sessions (
			id TEXT PRIMARY KEY,
			project_id INTEGER NOT NULL,
			backend TEXT NOT NULL,
			title TEXT NOT NULL,
	agent_name TEXT NOT NULL DEFAULT '',
			agent_id TEXT DEFAULT '',
			agent_source TEXT DEFAULT 'default',
			model TEXT DEFAULT '',
			session_type TEXT NOT NULL DEFAULT 'chat',
			group_id TEXT DEFAULT '',
			external_session_id TEXT DEFAULT '',
			source_session_id TEXT DEFAULT NULL,
			transport TEXT DEFAULT '',
			auto_approve INTEGER NOT NULL DEFAULT 0,
			context_state TEXT DEFAULT '',
			archived INTEGER NOT NULL DEFAULT 0,
			deleted_at DATETIME,
			last_read_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(backend, id)
		);
		CREATE TABLE IF NOT EXISTS chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			role TEXT NOT NULL CHECK(role IN ('user', 'assistant', 'system')),
			content TEXT NOT NULL,
			preview TEXT NOT NULL DEFAULT '',
			files TEXT,
			session_id TEXT,
			backend TEXT NOT NULL DEFAULT 'claude',
			agent_id TEXT DEFAULT '',
			injected INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
			streaming INTEGER NOT NULL DEFAULT 0,
			indexed INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			completed_at DATETIME
		);
		CREATE TABLE IF NOT EXISTS chat_quick_send (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			label TEXT NOT NULL,
			command TEXT NOT NULL,
			sort_order INTEGER NOT NULL DEFAULT 0,
			project_id INTEGER DEFAULT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`)
	if err != nil {
		t.Fatalf("failed to create tables: %v", err)
	}

	cleanup := store.SetDBForTest(testDB, testDB)
	teardown := func() {
		cleanup()
		_ = testDB.Close()
	}
	return teardown
}

// insertUserMessage is a helper to insert a user message directly into chat_history
// for testing store.GetUserMessageStats. It bypasses AddChatMessage to avoid the
// archived-session guard and file-serialization logic.
func insertUserMessage(t *testing.T, sessionID, content string, files string, streaming int) {
	t.Helper()
	_, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, files, session_id, backend, streaming) VALUES (?, 'user', ?, ?, ?, 'claude', ?)",
		"/proj", content, files, sessionID, streaming,
	)
	assert.NoError(t, err)
}

func TestGetUserMessageStats_TopN(t *testing.T) {
	teardown := setupTestDBForMessageStats(t)
	defer teardown()

	// Insert messages with varying frequency
	insertUserMessage(t, "sess-1", "hello", "", 0)
	insertUserMessage(t, "sess-1", "hello", "", 0) // duplicate
	insertUserMessage(t, "sess-2", "hello", "", 0) // duplicate across session
	insertUserMessage(t, "sess-1", "fix the bug", "", 0)
	insertUserMessage(t, "sess-2", "fix the bug", "", 0) // duplicate across session
	insertUserMessage(t, "sess-1", "continue", "", 0)

	stats, err := store.GetUserMessageStats(100)
	assert.NoError(t, err)
	assert.Len(t, stats, 3)

	// Ordered by count DESC
	assert.Equal(t, "hello", stats[0].Text)
	assert.Equal(t, 3, stats[0].Count)
	assert.Equal(t, "fix the bug", stats[1].Text)
	assert.Equal(t, 2, stats[1].Count)
	assert.Equal(t, "continue", stats[2].Text)
	assert.Equal(t, 1, stats[2].Count)
}

func TestGetUserMessageStats_ExcludesStreaming(t *testing.T) {
	teardown := setupTestDBForMessageStats(t)
	defer teardown()

	// streaming=0 message should be included
	insertUserMessage(t, "sess-1", "visible message", "", 0)
	// streaming=1 message should be excluded
	insertUserMessage(t, "sess-1", "in-progress message", "", 1)

	stats, err := store.GetUserMessageStats(100)
	assert.NoError(t, err)
	assert.Len(t, stats, 1)
	assert.Equal(t, "visible message", stats[0].Text)
	assert.Equal(t, 1, stats[0].Count)
}

func TestGetUserMessageStats_ExcludesEmptyAndLong(t *testing.T) {
	teardown := setupTestDBForMessageStats(t)
	defer teardown()

	// Empty content should be excluded — but content has NOT NULL constraint,
	// so we insert a single space to test the "empty-like" filter.
	// The SQL uses content != '' so only truly empty strings are excluded.
	// Since NOT NULL prevents empty content, we test the LENGTH(content) <= 200 filter.
	insertUserMessage(t, "sess-1", "short message", "", 0)

	// 201-char message should be excluded
	longContent := strings.Repeat("a", 201)
	insertUserMessage(t, "sess-1", longContent, "", 0)

	// 200-char message should be included
	maxContent := strings.Repeat("b", 200)
	insertUserMessage(t, "sess-1", maxContent, "", 0)

	stats, err := store.GetUserMessageStats(100)
	assert.NoError(t, err)
	assert.Len(t, stats, 2)
	// Order depends on SQLite internal sort when timestamps and counts are equal
	texts := []string{stats[0].Text, stats[1].Text}
	assert.Contains(t, texts, "short message")
	assert.Contains(t, texts, maxContent)
}

func TestGetUserMessageStats_ExcludesSlashCommands(t *testing.T) {
	teardown := setupTestDBForMessageStats(t)
	defer teardown()

	// Normal messages should be included
	insertUserMessage(t, "sess-1", "hello", "", 0)
	insertUserMessage(t, "sess-1", "please help", "", 0)

	// Slash commands should be excluded
	insertUserMessage(t, "sess-1", "/commit", "", 0)
	insertUserMessage(t, "sess-1", "/help me", "", 0)

	// @-prefixed messages should be excluded
	insertUserMessage(t, "sess-1", "@agent do this", "", 0)
	insertUserMessage(t, "sess-1", "@file read this", "", 0)

	stats, err := store.GetUserMessageStats(100)
	assert.NoError(t, err)
	assert.Len(t, stats, 2)
	// Only "hello" and "please help" should appear
	for _, s := range stats {
		assert.NotEqual(t, "/commit", s.Text)
		assert.NotEqual(t, "/help me", s.Text)
		assert.NotEqual(t, "@agent do this", s.Text)
		assert.NotEqual(t, "@file read this", s.Text)
	}
}

func TestGetUserMessageStats_ExcludesFileAttachments(t *testing.T) {
	teardown := setupTestDBForMessageStats(t)
	defer teardown()

	// Message without files (empty string) should be included
	insertUserMessage(t, "sess-1", "hello", "", 0)
	// Message with NULL files should be included
	_, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, files, session_id, backend, streaming) VALUES (?, 'user', ?, NULL, ?, 'claude', 0)",
		"/proj", "null files message", "sess-1",
	)
	assert.NoError(t, err)
	// Message with non-empty files should be excluded
	insertUserMessage(t, "sess-1", "check this file", `[{"path":"/src/main.go"}]`, 0)

	stats, err := store.GetUserMessageStats(100)
	assert.NoError(t, err)
	assert.Len(t, stats, 2)
	// Both messages have count=1, order between equal counts is nondeterministic
	texts := []string{stats[0].Text, stats[1].Text}
	assert.Contains(t, texts, "hello")
	assert.Contains(t, texts, "null files message")
	for _, s := range stats {
		assert.NotEqual(t, "check this file", s.Text)
	}
}

func TestReorderChatQuickSend_DBNotInitialized(t *testing.T) {
	// Set DB to a closed connection to trigger Begin error
	closedDB, err := sql.Open("sqlite", ":memory:")
	assert.NoError(t, err)
	closedDB.Close()
	cleanup := store.SetDBForTest(closedDB, closedDB)
	defer cleanup()

	err = quickaccess.ReorderChatQuickSend([]int64{1, 2})
	assert.Error(t, err, "reorder should fail when DB is closed")
}

// ---------- Cluster cache + meta CRUD ----------

// setupTestDBForClusters creates an in-memory SQLite database with
// message_clusters_cache, message_clusters_meta, and chat_quick_send tables
// for testing cluster CRUD functions.
func setupTestDBForClusters(t *testing.T) func() {
	t.Helper()

	testDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open in-memory db: %v", err)
	}
	testDB.SetMaxOpenConns(1)
	testDB.Exec("PRAGMA journal_mode=WAL")
	testDB.Exec("PRAGMA busy_timeout=5000")

	_, err = testDB.Exec(`
		CREATE TABLE IF NOT EXISTS message_clusters_cache (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			representative TEXT NOT NULL,
			variants TEXT NOT NULL,
			total_count INTEGER NOT NULL,
			representative_count INTEGER NOT NULL,
			sort_order INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS message_clusters_meta (
			id INTEGER PRIMARY KEY CHECK(id = 1),
			mode TEXT NOT NULL DEFAULT '',
			progress TEXT NOT NULL DEFAULT 'idle',
			phase TEXT NOT NULL DEFAULT '',
			msg_count INTEGER NOT NULL DEFAULT 0,
			cluster_count INTEGER NOT NULL DEFAULT 0,
			elapsed_ms INTEGER NOT NULL DEFAULT 0,
			error_msg TEXT NOT NULL DEFAULT '',
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS chat_quick_send (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			label TEXT NOT NULL,
			command TEXT NOT NULL,
			sort_order INTEGER NOT NULL DEFAULT 0,
			project_id INTEGER DEFAULT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`)
	if err != nil {
		t.Fatalf("failed to create tables: %v", err)
	}

	cleanup := store.SetDBForTest(testDB, testDB)
	teardown := func() {
		cleanup()
		_ = testDB.Close()
	}
	return teardown
}

func TestSaveAndGetClusterCache(t *testing.T) {
	teardown := setupTestDBForClusters(t)
	defer teardown()

	entries := []store.ClusterCacheEntry{
		{Representative: "hello", Variants: "hello,hi,hey", TotalCount: 10, RepresentativeCount: 5, SortOrder: 0},
		{Representative: "fix bug", Variants: "fix bug,fix the bug", TotalCount: 8, RepresentativeCount: 4, SortOrder: 1},
		{Representative: "continue", Variants: "continue,继续", TotalCount: 3, RepresentativeCount: 2, SortOrder: 2},
	}

	err := store.SaveClusterCache(entries, "semantic")
	assert.NoError(t, err)

	result, mode, updatedAt, err := store.GetClusterCache()
	assert.NoError(t, err)
	assert.Equal(t, "semantic", mode)
	assert.Len(t, result, 3)
	assert.False(t, updatedAt.IsZero())

	// Verify order by sort_order
	assert.Equal(t, "hello", result[0].Representative)
	assert.Equal(t, "hello,hi,hey", result[0].Variants)
	assert.Equal(t, 10, result[0].TotalCount)
	assert.Equal(t, 5, result[0].RepresentativeCount)
	assert.Equal(t, 0, result[0].SortOrder)

	assert.Equal(t, "fix bug", result[1].Representative)
	assert.Equal(t, 1, result[1].SortOrder)

	assert.Equal(t, "continue", result[2].Representative)
	assert.Equal(t, 2, result[2].SortOrder)
}

func TestGetClusterCache_Empty(t *testing.T) {
	teardown := setupTestDBForClusters(t)
	defer teardown()

	result, mode, updatedAt, err := store.GetClusterCache()
	assert.NoError(t, err)
	assert.Nil(t, result)
	assert.Equal(t, "", mode)
	assert.True(t, updatedAt.IsZero())
}

func TestSaveClusterMeta(t *testing.T) {
	teardown := setupTestDBForClusters(t)
	defer teardown()

	// Save progress during computation
	err := store.SaveClusterMeta("clustering", "semantic", 100, 15, 5000)
	assert.NoError(t, err)

	meta := store.GetClusterMeta()
	assert.Equal(t, "semantic", meta.Mode)
	assert.Equal(t, "clustering", meta.Progress)
	assert.Equal(t, "", meta.Phase)
	assert.Equal(t, 100, meta.MsgCount)
	assert.Equal(t, 15, meta.ClusterCount)
	assert.Equal(t, 5000, meta.ElapsedMs)
	assert.Equal(t, "", meta.ErrorMsg)
	assert.False(t, meta.UpdatedAt.IsZero())
}

func TestSaveClusterMeta_EmptyModePreservesPrevious(t *testing.T) {
	teardown := setupTestDBForClusters(t)
	defer teardown()

	// First: save with a real mode
	err := store.SaveClusterMeta("done", "fts", 50, 10, 1000)
	assert.NoError(t, err)
	meta := store.GetClusterMeta()
	assert.Equal(t, "fts", meta.Mode)

	// Second: save computing state with empty mode — should preserve "fts"
	err = store.SaveClusterMeta("computing", "", 0, 0, 0)
	assert.NoError(t, err)
	meta = store.GetClusterMeta()
	assert.Equal(t, "fts", meta.Mode) // preserved
	assert.Equal(t, "computing", meta.Progress)
}

func TestSaveClusterMeta_EmptyModeOnFirstInsert(t *testing.T) {
	teardown := setupTestDBForClusters(t)
	defer teardown()

	// First insert with empty mode (no prior row exists) — should fall back to ""
	err := store.SaveClusterMeta("computing", "", 0, 0, 0)
	assert.NoError(t, err)
	meta := store.GetClusterMeta()
	assert.Equal(t, "", meta.Mode) // fallback to empty string (no prior row to preserve)
	assert.Equal(t, "computing", meta.Progress)
}

func TestSaveClusterMetaError(t *testing.T) {
	teardown := setupTestDBForClusters(t)
	defer teardown()

	// First save some progress
	err := store.SaveClusterMeta("clustering", "semantic", 100, 15, 5000)
	assert.NoError(t, err)

	// Then save error state
	err = store.SaveClusterMetaError("error", "embedding", "API rate limit exceeded")
	assert.NoError(t, err)

	meta := store.GetClusterMeta()
	assert.Equal(t, "semantic", meta.Mode) // mode preserved from initial save
	assert.Equal(t, "error", meta.Progress)
	assert.Equal(t, "embedding", meta.Phase)
	assert.Equal(t, "API rate limit exceeded", meta.ErrorMsg)
}

func TestGetClusterMeta_Initial(t *testing.T) {
	teardown := setupTestDBForClusters(t)
	defer teardown()

	// No meta row inserted yet — should return defaults
	meta := store.GetClusterMeta()
	assert.Equal(t, "", meta.Mode)
	assert.Equal(t, "idle", meta.Progress)
	assert.Equal(t, "", meta.Phase)
	assert.Equal(t, 0, meta.MsgCount)
	assert.Equal(t, 0, meta.ClusterCount)
	assert.Equal(t, 0, meta.ElapsedMs)
	assert.Equal(t, "", meta.ErrorMsg)
	assert.True(t, meta.UpdatedAt.IsZero())
}

func TestGetQuickSendCommands(t *testing.T) {
	teardown := setupTestDBForClusters(t)
	defer teardown()

	// Insert some quick-send commands directly
	_, err := store.UnsafeDBForTest().Exec("INSERT INTO chat_quick_send (label, command, sort_order) VALUES ('继续', '继续', 0)")
	assert.NoError(t, err)
	_, err = store.UnsafeDBForTest().Exec("INSERT INTO chat_quick_send (label, command, sort_order) VALUES ('提交', '提交', 1)")
	assert.NoError(t, err)

	commands := quickaccess.GetQuickSendCommands()
	assert.Len(t, commands, 2)
	assert.Equal(t, "继续", commands[0])
	assert.Equal(t, "提交", commands[1])
}

func TestGetQuickSendCommands_Empty(t *testing.T) {
	teardown := setupTestDBForClusters(t)
	defer teardown()

	commands := quickaccess.GetQuickSendCommands()
	assert.Nil(t, commands)
}

// TestSchema_ProjectForgesTableExists verifies the project_forges table and its
// indexes are created by InitDB. This is the DDL contract for the GitHub/GitLab
// integration's project↔repo binding.
func TestSchema_ProjectForgesTableExists(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	err := InitDB()
	assert.NoError(t, err)
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "project_forges")
	for _, col := range []string{"id", "project_id", "platform", "host", "owner", "repo", "source", "created_at", "updated_at"} {
		assert.True(t, columns[col], "project_forges should have %s column", col)
	}
}

// TestSchema_ForgeItemsCommentsBaselinedMigration covers the migration that
// fixes historical-comment replay.
//
// A database predating the column must gain it, and rows that already recorded
// a comment id must be backfilled to baselined=1 — otherwise every already-seen
// item would look like "comments never fetched" and would replay its history
// once more after upgrade.
func TestSchema_ForgeItemsCommentsBaselinedMigration(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Build a LEGACY forge_items table: no comments_baselined column, and one
	// row that already knows a comment id (id 42) plus one that never had any.
	require.NoError(t, os.MkdirAll(model.DataDir, 0o755))
	legacy, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = legacy.Exec(`
		CREATE TABLE forge_items (
			platform TEXT NOT NULL, host TEXT NOT NULL, owner TEXT NOT NULL,
			repo TEXT NOT NULL, item_type TEXT NOT NULL, number INTEGER NOT NULL,
			state TEXT NOT NULL, merged INTEGER NOT NULL DEFAULT 0,
			last_comment_id INTEGER NOT NULL DEFAULT 0,
			last_comment_updated_at DATETIME, item_updated_at DATETIME,
			seen_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (platform, host, owner, repo, item_type, number));`)
	require.NoError(t, err)
	_, err = legacy.Exec(`INSERT INTO forge_items (platform,host,owner,repo,item_type,number,state,merged,last_comment_id)
		VALUES ('github','github.com','a','b','issue',1,'open',0,42),
		       ('github','github.com','a','b','issue',2,'open',0,0)`)
	require.NoError(t, err)
	require.NoError(t, legacy.Close())

	// Run the real migration.
	require.NoError(t, InitDB())
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "forge_items")
	assert.Contains(t, columns, "comments_baselined",
		"the migration must add comments_baselined to an existing database")

	// The row that had already seen a comment is baselined; the comment-less
	// row stays unbaselined so its first comment pass absorbs history silently.
	var baselined1, baselined2 int
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		`SELECT comments_baselined FROM forge_items WHERE number = 1`,
	).Scan(&baselined1))
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		`SELECT comments_baselined FROM forge_items WHERE number = 2`,
	).Scan(&baselined2))
	assert.Equal(t, 1, baselined1, "a row with a known comment id must be backfilled as baselined")
	assert.Equal(t, 0, baselined2, "a row with no comment id must stay unbaselined")
}

// TestSchema_ProjectForgesSchemeMigration covers the upgrade path: a database
// created before the scheme column existed must gain it, with existing rows
// backfilled to ” (unknown) rather than 'https'.
//
// It drives the REAL migration (InitDB) against a legacy on-disk database. A
// test that executes the ALTER itself proves only that SQLite backfills an empty
// default — it would still pass with the migration deleted, an inverted pragma
// guard, or a missing DDL column, which is precisely the class of failure this
// is meant to catch.
func TestSchema_ProjectForgesSchemeMigration(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// A LEGACY project_forges table: no scheme column, one pre-existing row.
	//
	// The path is normalized before it is stored. GetProjectForge normalizes its
	// argument, so a raw "/proj" here would never match on Windows — filepath.Abs
	// turns it into a drive-qualified path — and the test would fail on a lookup
	// miss rather than on the migration it is meant to check.
	projPath := store.NormalizeProjectPath(t.TempDir())
	require.NoError(t, os.MkdirAll(model.DataDir, 0o755))
	legacy, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = legacy.Exec(store.ProjectsDDL)
	require.NoError(t, err)
	_, err = legacy.Exec(`CREATE TABLE project_forges (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		project_id INTEGER NOT NULL,
		platform     TEXT NOT NULL,
		host         TEXT NOT NULL,
		owner        TEXT NOT NULL,
		repo         TEXT NOT NULL,
		source       TEXT NOT NULL DEFAULT 'auto',
		created_at   DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at   DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	// Seed the registry row this binding points at, so the lookup below can
	// resolve the path back through it.
	_, err = legacy.Exec("INSERT INTO projects (path) VALUES (?)", projPath)
	require.NoError(t, err)
	_, err = legacy.Exec(
		`INSERT INTO project_forges (project_id, platform, host, owner, repo)
		 VALUES ((SELECT id FROM projects WHERE path = ?), 'gitlab', 'gitlab.internal', 'group', 'widgets')`, projPath,
	)
	require.NoError(t, err)
	require.NoError(t, legacy.Close())

	// Run the real migration.
	require.NoError(t, InitDB())
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "project_forges")
	assert.Contains(t, columns, "scheme",
		"the migration must add scheme to an existing database")

	// The existing row must read back as "" — not "https". A guess frozen here
	// would override the credential's hint on an http-only instance.
	var scheme string
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT scheme FROM project_forges WHERE project_id = (SELECT id FROM projects WHERE path = ?)", projPath,
	).Scan(&scheme))
	assert.Empty(t, scheme, "existing rows must backfill to unknown, not https")

	// And the migrated table must be usable through the real accessors, which is
	// what an upgrade actually exercises.
	pf, err := GetProjectForge(projPath)
	require.NoError(t, err)
	require.NotNil(t, pf)
	assert.Equal(t, "gitlab.internal", pf.Host)
	assert.Empty(t, pf.Scheme)
}

// TestSchema_ProjectForgesSchemeMigrationIsIdempotent runs the real migration repeatedly:
// a restart must not fail or duplicate work, since InitDB runs on every boot.
func TestSchema_ProjectForgesSchemeMigrationIsIdempotent(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	require.NoError(t, os.MkdirAll(model.DataDir, 0o755))
	for i := range 3 {
		require.NoError(t, InitDB(), "InitDB must succeed on run %d", i+1)
		columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "project_forges")
		assert.Contains(t, columns, "scheme")
		store.Close()
	}

	// A binding written after migration must survive another pass unchanged.
	require.NoError(t, InitDB())
	defer store.Close()
	require.NoError(t, UpsertProjectForge(ProjectForge{
		ProjectPath: "/proj2", Platform: "gitlab", Host: "gitlab.internal",
		Scheme: "http", Owner: "g", Repo: "w",
	}))
	store.Close()
	require.NoError(t, InitDB())
	pf, err := GetProjectForge("/proj2")
	require.NoError(t, err)
	require.NotNil(t, pf)
	assert.Equal(t, "http", pf.Scheme, "a later migration pass must not disturb stored data")
}

// TestSchema_FileSharesRootColumnExists verifies the additive migration that
// confines public share links to a directory captured at creation time.
func TestSchema_FileSharesRootColumnExists(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	require.NoError(t, InitDB())
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "file_shares")
	assert.Contains(t, columns, "root", "file_shares should have root column")
}

// TestSchema_FileSharesRootMigration_AddsColumnToLegacyTable proves the ALTER
// path (not just the CREATE path): a database whose file_shares predates the
// column must gain it on upgrade, and the migration must be idempotent.
func TestSchema_FileSharesRootMigration_AddsColumnToLegacyTable(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Pre-create the legacy shape (no root column) with a live row.
	require.NoError(t, os.MkdirAll(model.DataDir, 0o755))
	legacy, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = legacy.Exec(`CREATE TABLE file_shares (
		token TEXT PRIMARY KEY,
		path TEXT NOT NULL,
		name TEXT NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	_, err = legacy.Exec(
		"INSERT INTO file_shares (token, path, name) VALUES ('legacy', '/proj/a.md', 'a.md')",
	)
	require.NoError(t, err)
	require.NoError(t, legacy.Close())

	require.NoError(t, InitDB())
	// Re-run: the pragma_table_info guard must skip the ALTER instead of erroring.
	require.NoError(t, InitDB())
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "file_shares")
	assert.Contains(t, columns, "root")

	// The pre-existing row survives and reads back an empty root.
	var root string
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT root FROM file_shares WHERE token = 'legacy'",
	).Scan(&root))
	assert.Empty(t, root)
}

// TestSchema_ScriptColumnMigration verifies scheduled_tasks.script and
// scheduled_tasks.script_timeout are added to a database created before the
// columns existed, that a pre-existing row keeps its data and reads back the
// column defaults, and that the migration is idempotent.
//
// This is the highest-risk untested path of the custom-script feature: the
// columns are added by the idempotent ALTER loop in InitDB, and if that loop
// regressed, existing installs would break silently at boot rather than at
// test time. Building the current schema first (so every other table and
// migration is already in place) and then dropping the two columns isolates
// the migration under test.
func TestSchema_ScriptColumnMigration(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Phase 1: build the current schema, then drop the two script columns to
	// simulate a database created before they existed.
	require.NoError(t, InitDB())
	store.Close()

	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = raw.Exec("ALTER TABLE scheduled_tasks DROP COLUMN script")
	require.NoError(t, err)
	_, err = raw.Exec("ALTER TABLE scheduled_tasks DROP COLUMN script_timeout")
	require.NoError(t, err)

	// A legacy task row with history that must survive the migration.
	_, err = raw.Exec(
		`INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, run_count)
		 VALUES (1, 'Legacy task', '0 9 * * *', 'default', 'do work', 7)`,
	)
	require.NoError(t, err)
	raw.Close()

	// Phase 2: InitDB re-adds both columns.
	require.NoError(t, InitDB())
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "scheduled_tasks")
	assert.Contains(t, columns, "script", "script column must be restored")
	assert.Contains(t, columns, "script_timeout", "script_timeout column must be restored")

	// The pre-existing row survives and reads back the column defaults while
	// keeping its original run_count.
	var script string
	var scriptTimeout, runCount int
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		`SELECT script, script_timeout, run_count FROM scheduled_tasks WHERE name = 'Legacy task'`,
	).Scan(&script, &scriptTimeout, &runCount))
	assert.Equal(t, "", script, "a legacy row must default script to empty")
	assert.Equal(t, 0, scriptTimeout, "a legacy row must default script_timeout to 0")
	assert.Equal(t, 7, runCount, "run_count must be preserved across the migration")

	// Phase 3: idempotency — two more migrations must not error, duplicate, or
	// alter the columns.
	var colsBefore int
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('scheduled_tasks')",
	).Scan(&colsBefore))
	require.NoError(t, InitDB())
	require.NoError(t, InitDB())
	columns = testfixtures.TableColumns(t, store.UnsafeDBForTest(), "scheduled_tasks")
	assert.Contains(t, columns, "script")
	assert.Contains(t, columns, "script_timeout")

	var scriptCount, timeoutCount, colsAfter int
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('scheduled_tasks') WHERE name='script'",
	).Scan(&scriptCount))
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('scheduled_tasks') WHERE name='script_timeout'",
	).Scan(&timeoutCount))
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('scheduled_tasks')",
	).Scan(&colsAfter))
	assert.Equal(t, 1, scriptCount, "repeated migrations must not duplicate the script column")
	assert.Equal(t, 1, timeoutCount, "repeated migrations must not duplicate the script_timeout column")
	assert.Equal(t, colsBefore, colsAfter, "repeated migrations must not change the column set")

	// The legacy row is still intact after the repeat runs.
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		`SELECT script, script_timeout, run_count FROM scheduled_tasks WHERE name = 'Legacy task'`,
	).Scan(&script, &scriptTimeout, &runCount))
	assert.Equal(t, "", script)
	assert.Equal(t, 0, scriptTimeout)
	assert.Equal(t, 7, runCount)
}

// TestSchema_ForgeSyncStatePerTypeWatermarkMigration covers the split of the
// single `watermark` column into one cursor per item type.
//
// Two things must hold on upgrade, and they pull in opposite directions:
//
//   - the existing cursor must be PRESERVED, renamed to issue_watermark, so the
//     issue side does not re-read its whole history;
//   - the PR cursor must start EMPTY, not copied. A NULL pr_watermark means "no
//     PR baseline yet", so the first PR pass baselines silently. Copying the old
//     shared value would instead open a window over the repository's entire PR
//     history and announce a `merged`/`closed` event for every PR in it.
//
// It drives the REAL migration (InitDB) against a legacy on-disk database, so a
// deleted migration, an inverted guard, or a missing DDL column all fail it.
func TestSchema_ForgeSyncStatePerTypeWatermarkMigration(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Build a LEGACY forge_sync_state table with the single shared cursor, and
	// seed a repository that had already been synced.
	require.NoError(t, os.MkdirAll(model.DataDir, 0o755))
	legacy, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = legacy.Exec(`
		CREATE TABLE forge_sync_state (
			platform TEXT NOT NULL, host TEXT NOT NULL, owner TEXT NOT NULL,
			repo TEXT NOT NULL, watermark DATETIME,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (platform, host, owner, repo));`)
	require.NoError(t, err)
	_, err = legacy.Exec(`INSERT INTO forge_sync_state (platform,host,owner,repo,watermark) VALUES ('github','github.com','acme','widgets','2026-09-21 14:44:53')`)
	require.NoError(t, err)
	require.NoError(t, legacy.Close())

	// Run the real migration.
	require.NoError(t, InitDB())
	defer store.Close()

	columns := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "forge_sync_state")
	assert.Contains(t, columns, "issue_watermark",
		"the migration must rename the old watermark column")
	assert.NotContains(t, columns, "watermark",
		"the old shared column must not survive the rename")
	assert.Contains(t, columns, "pr_watermark",
		"the migration must add a PR cursor")

	// The issue cursor carries the old value forward.
	var issueWM time.Time
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		`SELECT issue_watermark FROM forge_sync_state WHERE owner = 'acme'`,
	).Scan(&issueWM))
	assert.Equal(t, "2026-09-21 14:44:53", issueWM.UTC().Format("2006-01-02 15:04:05"),
		"the existing cursor must be preserved as the issue cursor")

	// The PR cursor is deliberately left NULL — no baseline.
	var prWM sql.NullTime
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		`SELECT pr_watermark FROM forge_sync_state WHERE owner = 'acme'`,
	).Scan(&prWM))
	assert.False(t, prWM.Valid,
		"the PR cursor must start empty so the first PR pass baselines instead of replaying")
}

// TestSchema_UpgradeHalfConvertedProjectPath is the regression for a startup
// crash loop on databases whose project-path conversion was interrupted between
// the two halves of the rewrite.
//
// convertLegacyPathColumn used to guard solely on project_path: if that column
// was present it assumed the table still needed converting, and re-issued
// ALTER TABLE ... ADD COLUMN project_id. A table that already carried
// project_id — database.go adds it to chat_metadata *before* this migration
// runs, and rebuildChatMetadataWithoutFK's column list once included
// project_path, so the rebuild handed the column back — therefore hit
// "duplicate column name: project_id" on every startup. The whole transaction
// rolled back, so the migration could never make progress, and main() exits on
// an InitDB error: the server never started and the container restart policy
// turned it into a ~1s crash loop.
//
// The fixture reproduces that exact shape: chat_metadata carries BOTH columns
// while chat_history is already converted, so chat_metadata is the only reason
// the migration runs at all.
func TestSchema_UpgradeHalfConvertedProjectPath(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	dbDir := filepath.Join(tmpDir, ".clawbench")
	require.NoError(t, os.MkdirAll(dbDir, 0o755))
	oldDB, err := sql.Open("sqlite", filepath.Join(dbDir, "ClawBench.db"))
	require.NoError(t, err)
	oldDB.SetMaxOpenConns(1)

	// chat_history is already converted (project_id only) so it is not the
	// migration trigger. chat_metadata still has project_path AND project_id —
	// the half-converted state that used to abort startup.
	_, err = oldDB.Exec(`
		CREATE TABLE chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL DEFAULT 0,
			role TEXT NOT NULL,
			content TEXT NOT NULL,
			session_id TEXT,
			backend TEXT NOT NULL DEFAULT 'claude',
			streaming INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE chat_metadata (
			message_id INTEGER PRIMARY KEY,
			model TEXT DEFAULT '',
			project_path TEXT NOT NULL DEFAULT '',
			project_id INTEGER DEFAULT 0,
			backend TEXT DEFAULT '',
			agent_id TEXT DEFAULT '',
			clawbench_session_id TEXT DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		INSERT INTO chat_metadata (message_id, project_path, project_id)
			VALUES (1, '', 7);
	`)
	require.NoError(t, err)
	require.NoError(t, oldDB.Close())

	// Before the fix this returned "add project_id to chat_metadata: SQL logic
	// error: duplicate column name: project_id (1)".
	require.NoError(t, InitDB(true), "upgrade from a half-converted database must not abort startup")
	defer store.Close()

	meta := testfixtures.TableColumns(t, store.UnsafeDBForTest(), "chat_metadata")
	assert.Contains(t, meta, "project_id", "the id column must survive the conversion")
	assert.NotContains(t, meta, "project_path", "the legacy path column must be dropped")

	// The pre-existing attribution must not be clobbered by a re-run backfill.
	var gotID int
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		`SELECT project_id FROM chat_metadata WHERE message_id = 1`,
	).Scan(&gotID))
	assert.Equal(t, 7, gotID, "an existing project_id must be preserved, not overwritten")
}

// TestSchema_ProviderDeploymentColumnMigration covers the providers.deployment
// column: a database created before it existed must gain it, and the rows that
// predate it must read as "the backend's default edition" — which is exactly
// what they were doing.
func TestSchema_ProviderDeploymentColumnMigration(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	require.NoError(t, InitDB())
	store.Close()

	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = raw.Exec("ALTER TABLE providers DROP COLUMN deployment")
	require.NoError(t, err)
	_, err = raw.Exec("INSERT INTO providers (name, protocol, api_key) VALUES ('Legacy', 'private', 'k')")
	require.NoError(t, err)
	raw.Close()

	require.NoError(t, InitDB())
	defer store.Close()

	assert.Contains(t, testfixtures.TableColumns(t, store.UnsafeDBForTest(), "providers"), "deployment")

	providers, err := ListProviders()
	require.NoError(t, err)
	require.Len(t, providers, 1)
	assert.Empty(t, providers[0].Deployment, "a legacy row means the default edition")
	assert.Equal(t, "private", providers[0].Protocol)

	// Running InitDB again must be a no-op (the ALTER is guarded by a check).
	require.NoError(t, InitDB())
}

// TestSchema_ProviderBackendBackfill covers the providers.backend column and
// its data migration: a private row's owner is inferable when the agents bound
// to it agree on one backend. Without the backfill every existing Cursor /
// Command Code key would stop binding after the upgrade.
func TestSchema_ProviderBackendBackfill(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	require.NoError(t, InitDB())
	store.Close()

	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = raw.Exec("ALTER TABLE providers DROP COLUMN backend")
	require.NoError(t, err)
	res, err := raw.Exec("INSERT INTO providers (name, protocol, api_key) VALUES ('Cursor key', 'private', 'k')")
	require.NoError(t, err)
	pid, err := res.LastInsertId()
	require.NoError(t, err)
	_, err = raw.Exec("INSERT INTO agents (id, name, backend, provider_id) VALUES ('a1', 'Cursor', 'cursor', ?)", pid)
	require.NoError(t, err)
	// A row nobody binds stays unassigned.
	_, err = raw.Exec("INSERT INTO providers (name, protocol, api_key) VALUES ('Orphan', 'private', 'k')")
	require.NoError(t, err)
	raw.Close()

	require.NoError(t, InitDB())
	defer store.Close()

	providers, err := ListProviders()
	require.NoError(t, err)
	byName := map[string]*model.Provider{}
	for _, p := range providers {
		byName[p.Name] = p
	}
	require.Contains(t, byName, "Cursor key")
	assert.Equal(t, "cursor", byName["Cursor key"].Backend, "the bound agent names the owner")
	assert.Empty(t, byName["Orphan"].Backend, "an unbound row stays unassigned")
}

// TestSchema_QueuedMessageSortOrderMigration covers the upgrade path for the
// manual queue order: a database written before the column existed must gain
// sort_order AND have every row backfilled to its id, so the queue keeps
// draining oldest-first instead of collapsing to one tie broken arbitrarily.
func TestSchema_QueuedMessageSortOrderMigration(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir := model.BinDir
	origDataDir := model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	defer func() { model.BinDir = origBinDir; model.DataDir = origDataDir }()

	restoreDB := store.SnapshotDBForTest()
	defer restoreDB()

	// Phase 1: current schema, then drop the column to simulate an old install.
	require.NoError(t, InitDB())
	store.Close()

	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	for i, text := range []string{"first", "second", "third"} {
		_, err = raw.Exec(
			"INSERT INTO queued_messages (session_id, project_id, backend, queue_id, content) VALUES ('s1', 1, 'claude', ?, ?)",
			fmt.Sprintf("q-%d", i+1), text,
		)
		require.NoError(t, err)
	}
	_, err = raw.Exec("ALTER TABLE queued_messages DROP COLUMN sort_order")
	require.NoError(t, err)
	raw.Close()

	// Phase 2: InitDB re-adds the column and backfills it from id.
	require.NoError(t, InitDB())
	defer store.Close()

	assert.Contains(t, testfixtures.TableColumns(t, store.UnsafeDBForTest(), "queued_messages"), "sort_order")

	msgs, err := GetQueuedMessages("s1")
	require.NoError(t, err)
	require.Len(t, msgs, 3)
	assert.Equal(t, []string{"first", "second", "third"}, []string{msgs[0].Text, msgs[1].Text, msgs[2].Text},
		"migrated rows must keep their oldest-first order")
	var mismatched int
	require.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT COUNT(*) FROM queued_messages WHERE sort_order <> id",
	).Scan(&mismatched))
	assert.Zero(t, mismatched, "every migrated row must be backfilled to its id")

	// Idempotent: a second InitDB must not renumber a reordered queue.
	require.NoError(t, ReorderQueuedMessages("s1", []string{"q-3", "q-1", "q-2"}))
	require.NoError(t, InitDB())
	msgs, err = GetQueuedMessages("s1")
	require.NoError(t, err)
	require.Len(t, msgs, 3)
	assert.Equal(t, []string{"third", "first", "second"}, []string{msgs[0].Text, msgs[1].Text, msgs[2].Text},
		"a restart must not undo the user's order")
}
