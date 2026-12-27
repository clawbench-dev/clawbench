package db

import (
	"database/sql"
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// setupHarnessSplitDB builds a pre-split database: an agents table carrying the
// old AI-side columns (backend, acp_command, models, capability bits) plus an
// empty harnesses table, and points the store handles at it.
func setupHarnessSplitDB(t *testing.T) *sql.DB {
	t.Helper()
	d, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	d.SetMaxOpenConns(1)

	_, err = d.Exec(`
		CREATE TABLE agents (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			specialty TEXT NOT NULL DEFAULT '',
			backend TEXT NOT NULL,
			thinking_effort TEXT NOT NULL DEFAULT '',
			thinking_effort_levels TEXT NOT NULL DEFAULT '[]',
			sort_order INTEGER NOT NULL DEFAULT 0,
			models TEXT NOT NULL DEFAULT '[]',
			models_auto_detected INTEGER NOT NULL DEFAULT 0,
			acp_command TEXT NOT NULL DEFAULT '',
			acp_available_modes TEXT NOT NULL DEFAULT '[]',
			acp_thinking_efforts_by_model TEXT NOT NULL DEFAULT '{}',
			acp_available_commands TEXT NOT NULL DEFAULT '[]',
			acp_available_models TEXT NOT NULL DEFAULT '[]',
			acp_initialized INTEGER NOT NULL DEFAULT 0,
			acp_config_options TEXT NOT NULL DEFAULT '',
			acp_extra_config_options TEXT NOT NULL DEFAULT '{}',
			acp_mcp_http INTEGER NOT NULL DEFAULT 0,
			acp_mcp_sse INTEGER NOT NULL DEFAULT 0,
			acp_delete_session_probed INTEGER NOT NULL DEFAULT 0,
			acp_delete_session_confirmed INTEGER NOT NULL DEFAULT 0,
			acp_fork_session_probed INTEGER NOT NULL DEFAULT 0,
			acp_fork_session_confirmed INTEGER NOT NULL DEFAULT 0,
			harness_id TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE harnesses (
			id TEXT PRIMARY KEY,
			vendor TEXT NOT NULL,
			name TEXT NOT NULL,
			specialty TEXT NOT NULL DEFAULT '',
			acp_command TEXT NOT NULL DEFAULT '',
			detected INTEGER NOT NULL DEFAULT 0,
			sort_order INTEGER NOT NULL DEFAULT 0,
			models TEXT NOT NULL DEFAULT '[]',
			models_auto_detected INTEGER NOT NULL DEFAULT 0,
			thinking_effort_levels TEXT NOT NULL DEFAULT '[]',
			acp_available_modes TEXT NOT NULL DEFAULT '[]',
			acp_thinking_efforts_by_model TEXT NOT NULL DEFAULT '{}',
			acp_available_commands TEXT NOT NULL DEFAULT '[]',
			acp_available_models TEXT NOT NULL DEFAULT '[]',
			acp_initialized INTEGER NOT NULL DEFAULT 0,
			acp_config_options TEXT NOT NULL DEFAULT '',
			acp_extra_config_options TEXT NOT NULL DEFAULT '{}',
			acp_mcp_http INTEGER NOT NULL DEFAULT 0,
			acp_mcp_sse INTEGER NOT NULL DEFAULT 0,
			acp_load_session INTEGER NOT NULL DEFAULT 0,
			acp_list_sessions INTEGER NOT NULL DEFAULT 0,
			acp_delete_session_probed INTEGER NOT NULL DEFAULT 0,
			acp_delete_session_confirmed INTEGER NOT NULL DEFAULT 0,
			acp_fork_session_probed INTEGER NOT NULL DEFAULT 0,
			acp_fork_session_confirmed INTEGER NOT NULL DEFAULT 0,
			tool_budgets TEXT NOT NULL DEFAULT '{}'
		);
	`)
	require.NoError(t, err)

	restore := store.SetDBForTest(d, d)
	t.Cleanup(func() {
		restore()
		_ = d.Close()
	})
	return d
}

// One harness per vendor, and every agent of that vendor points at it.
func TestHarnessSplit_GroupsVendorsIntoOneHarness(t *testing.T) {
	d := setupHarnessSplitDB(t)

	_, err := d.Exec(`
		INSERT INTO agents (id, name, specialty, backend, sort_order, acp_command, models, acp_initialized)
		VALUES
			('claude', 'Claude', 'code', 'claude', 0, 'claude --acp', '[{"id":"sonnet","name":"Sonnet"}]', 1),
			('claude-2', 'Claude Two', 'code', 'claude', 1, 'claude --acp', '[]', 0),
			('kimi', 'Kimi', 'chat', 'kimi', 2, 'kimi --acp', '[]', 0)`)
	require.NoError(t, err)

	require.True(t, MigrateHarnessSplit())

	var count int
	require.NoError(t, d.QueryRow("SELECT COUNT(*) FROM harnesses").Scan(&count))
	assert.Equal(t, 2, count, "one harness per vendor")

	var vendor, cmd, models string
	require.NoError(t, d.QueryRow(
		"SELECT vendor, acp_command, models FROM harnesses WHERE id = 'claude'").Scan(&vendor, &cmd, &models))
	assert.Equal(t, "claude", vendor)
	assert.Equal(t, "claude --acp", cmd)
	assert.Contains(t, models, "sonnet", "the probed row's model list becomes the harness's")

	var harnessID string
	require.NoError(t, d.QueryRow("SELECT harness_id FROM agents WHERE id = 'claude-2'").Scan(&harnessID))
	assert.Equal(t, "claude", harnessID, "every agent of the vendor points at that vendor's harness")

	// detected=1: these harnesses were in use, so they plainly existed.
	var detected int
	require.NoError(t, d.QueryRow("SELECT detected FROM harnesses WHERE id = 'claude'").Scan(&detected))
	assert.Equal(t, 1, detected)
}

// A custom ACP agent carries its own spawn command, so each gets its own
// harness: merging them would hand every agent the last command written.
func TestHarnessSplit_CustomACPGetsOneHarnessPerAgent(t *testing.T) {
	d := setupHarnessSplitDB(t)

	_, err := d.Exec(`
		INSERT INTO agents (id, name, backend, acp_command)
		VALUES
			('custom-a', 'A', 'custom-acp', '/opt/a acp'),
			('custom-b', 'B', 'custom-acp', '/opt/b acp')`)
	require.NoError(t, err)

	require.True(t, MigrateHarnessSplit())

	var count int
	require.NoError(t, d.QueryRow("SELECT COUNT(*) FROM harnesses WHERE vendor = 'custom-acp'").Scan(&count))
	assert.Equal(t, 2, count, "one harness per custom ACP agent")

	for id, wantCmd := range map[string]string{"custom-a": "/opt/a acp", "custom-b": "/opt/b acp"} {
		var harnessID, cmd string
		require.NoError(t, d.QueryRow("SELECT harness_id FROM agents WHERE id = ?", id).Scan(&harnessID))
		assert.Equal(t, id, harnessID, "the custom agent's harness is its own id")
		require.NoError(t, d.QueryRow("SELECT acp_command FROM harnesses WHERE id = ?", harnessID).Scan(&cmd))
		assert.Equal(t, wantCmd, cmd, "each custom agent keeps its own command")
	}
}

// A capability column that an old database never received must not make the
// migration fail: it is read as its DDL default.
func TestHarnessSplit_ToleratesMissingCapabilityColumns(t *testing.T) {
	d, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	d.SetMaxOpenConns(1)
	_, err = d.Exec(`
		CREATE TABLE agents (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			backend TEXT NOT NULL,
			specialty TEXT NOT NULL DEFAULT '',
			sort_order INTEGER NOT NULL DEFAULT 0,
			harness_id TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE harnesses (
			id TEXT PRIMARY KEY,
			vendor TEXT NOT NULL,
			name TEXT NOT NULL,
			specialty TEXT NOT NULL DEFAULT '',
			acp_command TEXT NOT NULL DEFAULT '',
			detected INTEGER NOT NULL DEFAULT 0,
			sort_order INTEGER NOT NULL DEFAULT 0,
			models TEXT NOT NULL DEFAULT '[]',
			models_auto_detected INTEGER NOT NULL DEFAULT 0,
			thinking_effort_levels TEXT NOT NULL DEFAULT '[]',
			acp_available_modes TEXT NOT NULL DEFAULT '[]',
			acp_thinking_efforts_by_model TEXT NOT NULL DEFAULT '{}',
			acp_available_commands TEXT NOT NULL DEFAULT '[]',
			acp_available_models TEXT NOT NULL DEFAULT '[]',
			acp_initialized INTEGER NOT NULL DEFAULT 0,
			acp_config_options TEXT NOT NULL DEFAULT '',
			acp_extra_config_options TEXT NOT NULL DEFAULT '{}',
			acp_mcp_http INTEGER NOT NULL DEFAULT 0,
			acp_mcp_sse INTEGER NOT NULL DEFAULT 0,
			acp_load_session INTEGER NOT NULL DEFAULT 0,
			acp_list_sessions INTEGER NOT NULL DEFAULT 0,
			acp_delete_session_probed INTEGER NOT NULL DEFAULT 0,
			acp_delete_session_confirmed INTEGER NOT NULL DEFAULT 0,
			acp_fork_session_probed INTEGER NOT NULL DEFAULT 0,
			acp_fork_session_confirmed INTEGER NOT NULL DEFAULT 0,
			tool_budgets TEXT NOT NULL DEFAULT '{}'
		);
	`)
	require.NoError(t, err)
	restore := store.SetDBForTest(d, d)
	t.Cleanup(func() {
		restore()
		_ = d.Close()
	})

	_, err = d.Exec(`INSERT INTO agents (id, name, backend) VALUES ('legacy', 'Legacy', 'claude')`)
	require.NoError(t, err)

	require.True(t, MigrateHarnessSplit(), "a database without the capability columns must still migrate")

	var harnessID string
	require.NoError(t, d.QueryRow("SELECT harness_id FROM agents WHERE id = 'legacy'").Scan(&harnessID))
	assert.Equal(t, "claude", harnessID)
	var models string
	require.NoError(t, d.QueryRow("SELECT models FROM harnesses WHERE id = 'claude'").Scan(&models))
	assert.Equal(t, "[]", models, "a missing column reads as its DDL default")
}

// A database that was created after the split (no backend column) has nothing
// to convert — the migration is a no-op and reports done.
func TestHarnessSplit_AlreadySplitIsNoOp(t *testing.T) {
	d, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	d.SetMaxOpenConns(1)
	_, err = d.Exec(`
		CREATE TABLE agents (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			harness_id TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE harnesses (id TEXT PRIMARY KEY, vendor TEXT NOT NULL, name TEXT NOT NULL);
	`)
	require.NoError(t, err)
	restore := store.SetDBForTest(d, d)
	t.Cleanup(func() {
		restore()
		_ = d.Close()
	})
	_, err = d.Exec(`INSERT INTO agents (id, name, harness_id) VALUES ('a', 'A', 'h')`)
	require.NoError(t, err)

	assert.True(t, MigrateHarnessSplit())

	var count int
	require.NoError(t, d.QueryRow("SELECT COUNT(*) FROM harnesses").Scan(&count))
	assert.Zero(t, count, "an already-split database must not gain harness rows")
}

// The capability snapshot comes from the first PROBED row of the group, not
// blindly from the first row (whose list may be empty because it never ran).
func TestHarnessSplit_RepresentativePrefersTheProbedRow(t *testing.T) {
	d := setupHarnessSplitDB(t)

	_, err := d.Exec(`
		INSERT INTO agents (id, name, backend, sort_order, models, acp_initialized)
		VALUES
			('a-empty', 'Empty', 'claude', 0, '[]', 0),
			('a-probed', 'Probed', 'claude', 1, '[{"id":"sonnet","name":"Sonnet"}]', 1)`)
	require.NoError(t, err)

	require.True(t, MigrateHarnessSplit())

	var models string
	require.NoError(t, d.QueryRow("SELECT models FROM harnesses WHERE id = 'claude'").Scan(&models))
	assert.Contains(t, models, "sonnet", "the probed row's snapshot must win")
}
