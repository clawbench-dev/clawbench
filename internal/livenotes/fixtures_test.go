package livenotes

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/store"

	"clawbench/internal/db"

	"github.com/stretchr/testify/assert"
)

// setupGroupDB builds a real database (full schema) in a private data
// directory. Copied from internal/service/group_store_test.go: the diarize
// tests need a complete schema because they write through the same helpers the
// server does.

func setupGroupDB(t *testing.T) {
	t.Helper()
	tmpDir := t.TempDir()
	// The data directory deliberately does NOT live under t.TempDir(): SQLite's
	// WAL files (and any worker an earlier test left running) can be touched
	// while the framework walks the temp tree, and t.TempDir's own RemoveAll
	// then fails the test with "directory not empty".
	dataDir, err := os.MkdirTemp("", "clawbench-groupdata-*")
	if err != nil {
		t.Fatalf("data dir: %v", err)
	}
	origBinDir, origDataDir := model.BinDir, model.DataDir
	model.BinDir = tmpDir
	model.DataDir = dataDir
	t.Cleanup(func() {
		model.BinDir = origBinDir
		model.DataDir = origDataDir
		_ = os.RemoveAll(dataDir)
	})
	restoreDB := store.SnapshotDBForTest()
	t.Cleanup(restoreDB)
	// The migration hooks belong to the service package (db_hooks.go). These
	// tests only exercise the schema, so the no-op hooks are the right stand-in:
	// a hook that does nothing is recorded as applied, which is exactly what a
	// schema-only fixture wants.
	db.InstallNoopMigrationHooksForTest()
	if err := db.InitDB(); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { store.Close() })
}

// resolveCanon resolves symlinks so a test-constructed path and the value the
// DB stored compare equal on platforms where /tmp is a symlink.
func resolveCanon(t *testing.T, p string) string {
	t.Helper()
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// withLanguage pins the configured UI language for one test. Copied from
// internal/service/live_notify_test.go: meeting artifact wording is rendered
// from it (there is no request in scope on the background path).
func withLanguage(t *testing.T, lang string) {
	t.Helper()
	prev := model.Language
	model.Language = lang
	t.Cleanup(func() { model.Language = prev })
}

// getTableColumns returns the column names of one table. Copied from
// internal/service/database_test.go.
func getTableColumns(t *testing.T, d *sql.DB, table string) map[string]bool {
	t.Helper()
	rows, err := d.Query("PRAGMA table_info('" + table + "')")
	assert.NoError(t, err)
	defer rows.Close()

	cols := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull int
		var dfltVal sql.NullString
		var pk int
		assert.NoError(t, rows.Scan(&cid, &name, &typ, &notNull, &dfltVal, &pk))
		cols[name] = true
	}
	assert.NoError(t, rows.Err())
	return cols
}
