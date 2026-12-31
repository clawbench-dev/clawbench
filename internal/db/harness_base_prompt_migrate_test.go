package db

import (
	"database/sql"
	"path/filepath"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// TestInitDBMigratesLegacyHarnessBasePromptColumn pins the upgrade path for an
// existing database: the harnesses table was created before base_prompt
// existed, so InitDB must ALTER the column in and existing rows must read back
// as an empty string (the built-in default prompt).
func TestInitDBMigratesLegacyHarnessBasePromptColumn(t *testing.T) {
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() {
		store.Close()
		model.DataDir = origDataDir
	})

	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = raw.Exec(`CREATE TABLE harnesses (
		id TEXT PRIMARY KEY,
		vendor TEXT NOT NULL,
		name TEXT NOT NULL,
		acp_command TEXT NOT NULL DEFAULT '',
		detected INTEGER NOT NULL DEFAULT 0,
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
		tool_budgets TEXT NOT NULL DEFAULT '{}',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	_, err = raw.Exec(`INSERT INTO harnesses (id, vendor, name) VALUES ('builtin', 'builtin', 'ClawBench Agent')`)
	require.NoError(t, err)
	require.NoError(t, raw.Close())

	require.NoError(t, InitDB(true))

	var count int
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('harnesses') WHERE name='base_prompt'").Scan(&count))
	require.Equal(t, 1, count, "the column must be added to an existing harnesses table")

	var prompt string
	require.NoError(t, store.ReadDB().QueryRow("SELECT base_prompt FROM harnesses WHERE id='builtin'").Scan(&prompt))
	require.Equal(t, "", prompt, "an existing row defaults to the built-in prompt (empty override)")
}
