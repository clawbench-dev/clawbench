package bootmigrate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunFiles_NoLegacyDir(t *testing.T) {
	binDir := t.TempDir()
	dataDir := t.TempDir()

	RunFiles(binDir, dataDir, true)

	entries, _ := os.ReadDir(dataDir)
	assert.Empty(t, entries)
}

func TestRunFiles_OldAndNewSameDir(t *testing.T) {
	binDir := t.TempDir()
	dataDir := filepath.Join(binDir, ".clawbench")
	require.NoError(t, os.MkdirAll(dataDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "ClawBench.db"), []byte("db"), 0o644))

	RunFiles(binDir, dataDir, true)

	_, err := os.Stat(filepath.Join(dataDir, "ClawBench.db"))
	assert.NoError(t, err)
}

func TestRunFiles_LegacyLayoutIsMovedIntoDataDir(t *testing.T) {
	binDir := t.TempDir()
	dataDir := t.TempDir()

	oldDataDir := filepath.Join(binDir, ".clawbench")
	require.NoError(t, os.MkdirAll(filepath.Join(oldDataDir, "logs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(oldDataDir, "ClawBench.db"), []byte("db"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(oldDataDir, "logs", "server.log"), []byte("log"), 0o644))

	oldConfigDir := filepath.Join(binDir, "config")
	require.NoError(t, os.MkdirAll(oldConfigDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(oldConfigDir, "config.yaml"), []byte("port: 20000\n"), 0o644))

	RunFiles(binDir, dataDir, true)

	// Data files are now in the data directory.
	require.FileExists(t, filepath.Join(dataDir, "ClawBench.db"))
	require.FileExists(t, filepath.Join(dataDir, "logs", "server.log"))
	require.FileExists(t, filepath.Join(dataDir, "config", "config.yaml"))

	// The old copies are gone.
	_, err := os.Stat(oldDataDir)
	assert.True(t, os.IsNotExist(err), " emptied legacy data dir is removed")
	_, err = os.Stat(oldConfigDir)
	assert.True(t, os.IsNotExist(err))
}

// 目标处已经有同名条目时不能覆盖：用户数据优先，旧的那份留在原地。
func TestRunFiles_CollisionIsLeftAlone(t *testing.T) {
	binDir := t.TempDir()
	dataDir := t.TempDir()

	oldDataDir := filepath.Join(binDir, ".clawbench")
	require.NoError(t, os.MkdirAll(oldDataDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(oldDataDir, "ClawBench.db"), []byte("old"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "ClawBench.db"), []byte("current"), 0o644))

	RunFiles(binDir, dataDir, true)

	got, err := os.ReadFile(filepath.Join(dataDir, "ClawBench.db"))
	require.NoError(t, err)
	assert.Equal(t, "current", string(got), "the current data directory must not be overwritten")
	got, err = os.ReadFile(filepath.Join(oldDataDir, "ClawBench.db"))
	require.NoError(t, err)
	assert.Equal(t, "old", string(got), "the colliding legacy file stays where it is")
}

func TestRunFiles_LayoutMoveCanBeDisabled(t *testing.T) {
	binDir := t.TempDir()
	dataDir := t.TempDir()

	oldDataDir := filepath.Join(binDir, ".clawbench")
	require.NoError(t, os.MkdirAll(oldDataDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(oldDataDir, "ClawBench.db"), []byte("db"), 0o644))

	RunFiles(binDir, dataDir, false)

	_, err := os.Stat(filepath.Join(dataDir, "ClawBench.db"))
	assert.True(t, os.IsNotExist(err), "an explicit --data-dir must not pull the legacy layout in")
}

// CleanConfig 是 cfgmigrate 的入口；这里只钉住「确实接上了」，规则本身在
// internal/cfgmigrate 里测试。
func TestCleanConfigDelegatesToCfgrMigate(t *testing.T) {
	raw := map[string]any{
		"webdav": map[string]any{"root": "/srv/share"},
	}
	assert.True(t, CleanConfig(raw), "the WebDAV rule must report a change")
	dav := raw["webdav"].(map[string]any)
	assert.Equal(t, false, dav["enabled"], "an old config with a root and no enabled must be pinned off")
}
