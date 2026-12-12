package service

import (
	"path/filepath"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/store"
)

// TestInitDB_CreatesMarketInstallsTable guards the provenance table the market
// package writes to: a missing table would make every install silently lose
// its source record, so the "可更新" marker would never appear.
func TestInitDB_CreatesMarketInstallsTable(t *testing.T) {
	tmpDir := t.TempDir()
	origBinDir, origDataDir := model.BinDir, model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	t.Cleanup(func() {
		model.BinDir = origBinDir
		model.DataDir = origDataDir
	})
	restoreDB := store.SnapshotDBForTest()
	t.Cleanup(restoreDB)
	t.Cleanup(func() { store.Close() })

	if err := InitDB(); err != nil {
		t.Fatalf("InitDB: %v", err)
	}

	var n int
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('market_installs')",
	).Scan(&n); err != nil {
		t.Fatalf("market_installs missing: %v", err)
	}
	if n < 8 {
		t.Fatalf("market_installs has %d columns, expected the full schema", n)
	}

	// The primary key is (kind, local_key): an upsert keeps one row per entry.
	for i, ver := range []string{"1.0.0", "1.1.0"} {
		if _, err := store.WriteExec(`
			INSERT INTO market_installs (kind, local_key, source_id, item_id, version, hash, installed_at, checked_at)
			VALUES ('mcp', 'github', 'official', 'io.github.x/github', ?, '', ?, 0)
			ON CONFLICT(kind, local_key) DO UPDATE SET version = excluded.version`,
			ver, int64(i+1)); err != nil {
			t.Fatalf("upsert %s: %v", ver, err)
		}
	}
	var count int
	var version string
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*), MAX(version) FROM market_installs WHERE kind = 'mcp' AND local_key = 'github'",
	).Scan(&count, &version); err != nil {
		t.Fatal(err)
	}
	if count != 1 || version != "1.1.0" {
		t.Fatalf("count=%d version=%s", count, version)
	}
}
