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

// TestInitDBMigratesLegacyProvidersModelWindowsColumn pins the upgrade path for
// an existing database: the providers table is created before the column
// existed, so InitDB must ALTER it in and every pre-existing row must read
// back as "{}" (an empty reported-window map the readers treat as nil).
func TestInitDBMigratesLegacyProvidersModelWindowsColumn(t *testing.T) {
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() {
		store.Close()
		model.DataDir = origDataDir
	})

	raw, err := sql.Open("sqlite", filepath.Join(model.DataDir, "ClawBench.db"))
	require.NoError(t, err)
	_, err = raw.Exec(`CREATE TABLE providers (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL COLLATE NOCASE,
		protocol TEXT NOT NULL DEFAULT 'anthropic',
		base_url TEXT NOT NULL DEFAULT '',
		api_key TEXT NOT NULL DEFAULT '',
		auth_mode TEXT NOT NULL DEFAULT 'auto',
		preset_id TEXT NOT NULL DEFAULT '',
		models TEXT NOT NULL DEFAULT '[]',
		default_model TEXT NOT NULL DEFAULT '',
		wire_api TEXT NOT NULL DEFAULT 'responses',
		deployment TEXT NOT NULL DEFAULT '',
		backend TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL DEFAULT 'custom',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	_, err = raw.Exec(`INSERT INTO providers (name, protocol, base_url, api_key) VALUES ('legacy', 'openai', 'https://l.example/v1', 'k')`)
	require.NoError(t, err)
	require.NoError(t, raw.Close())

	require.NoError(t, InitDB(true))

	var count int
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('providers') WHERE name='model_windows'").Scan(&count))
	require.Equal(t, 1, count, "the column must be added to an existing providers table")

	var windows string
	require.NoError(t, store.ReadDB().QueryRow("SELECT model_windows FROM providers WHERE name='legacy'").Scan(&windows))
	require.Equal(t, "{}", windows, "an existing row defaults to the empty reported-window map")
}
