package bootmigrate

import (
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/cfgmigrate"
	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setDataDir points model.DataDir at dir for the duration of the test: the
// master-key conversion resolves its path from there.
func setDataDir(t *testing.T, dir string) {
	t.Helper()
	orig := model.DataDir
	model.DataDir = dir
	t.Cleanup(func() { model.DataDir = orig })
}

func TestRunFiles_NoLegacyDir(t *testing.T) {
	binDir := t.TempDir()
	dataDir := t.TempDir()
	setDataDir(t, dataDir)

	require.NoError(t, RunFiles(binDir, dataDir, true))

	entries, _ := os.ReadDir(dataDir)
	assert.Empty(t, entries)
}

func TestRunFiles_OldAndNewSameDir(t *testing.T) {
	binDir := t.TempDir()
	dataDir := filepath.Join(binDir, ".clawbench")
	setDataDir(t, dataDir)
	require.NoError(t, os.MkdirAll(dataDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "ClawBench.db"), []byte("db"), 0o644))

	require.NoError(t, RunFiles(binDir, dataDir, true))

	_, err := os.Stat(filepath.Join(dataDir, "ClawBench.db"))
	assert.NoError(t, err)
}

func TestRunFiles_LegacyLayoutIsMovedIntoDataDir(t *testing.T) {
	binDir := t.TempDir()
	dataDir := t.TempDir()
	setDataDir(t, dataDir)

	oldDataDir := filepath.Join(binDir, ".clawbench")
	require.NoError(t, os.MkdirAll(filepath.Join(oldDataDir, "logs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(oldDataDir, "ClawBench.db"), []byte("db"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(oldDataDir, "logs", "server.log"), []byte("log"), 0o644))

	oldConfigDir := filepath.Join(binDir, "config")
	require.NoError(t, os.MkdirAll(oldConfigDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(oldConfigDir, "config.yaml"), []byte("port: 20000\n"), 0o644))

	require.NoError(t, RunFiles(binDir, dataDir, true))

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
	setDataDir(t, dataDir)

	oldDataDir := filepath.Join(binDir, ".clawbench")
	require.NoError(t, os.MkdirAll(oldDataDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(oldDataDir, "ClawBench.db"), []byte("old"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "ClawBench.db"), []byte("current"), 0o644))

	require.NoError(t, RunFiles(binDir, dataDir, true))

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
	setDataDir(t, dataDir)

	oldDataDir := filepath.Join(binDir, ".clawbench")
	require.NoError(t, os.MkdirAll(oldDataDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(oldDataDir, "ClawBench.db"), []byte("db"), 0o644))

	require.NoError(t, RunFiles(binDir, dataDir, false))

	_, err := os.Stat(filepath.Join(dataDir, "ClawBench.db"))
	assert.True(t, os.IsNotExist(err), "an explicit --data-dir must not pull the legacy layout in")
}

// ── 应用清单旧单张 card 写法 ───────────────────────────────────────────────

// 老清单的 `"card": {...}` 在启动时被改写成 `"cards": [...]`：读端现在开着
// DisallowUnknownFields，不改写的话这些应用会直接进「坏了」列表。
func TestRunFiles_RewritesLegacyCardManifest(t *testing.T) {
	binDir := t.TempDir()
	dataDir := t.TempDir()
	setDataDir(t, dataDir)

	appDir := filepath.Join(dataDir, "apps", "old-app")
	require.NoError(t, os.MkdirAll(appDir, 0o755))
	manifest := `{
  "id": "old-app",
  "name": "旧写法",
  "kind": "frontend",
  "card": {"tag": "old-card", "title": "旧", "prompt": "p", "promptScope": "always"}
}`
	require.NoError(t, os.WriteFile(filepath.Join(appDir, appManifestFileName), []byte(manifest), 0o644))

	require.NoError(t, RunFiles(binDir, dataDir, true))

	got, err := os.ReadFile(filepath.Join(appDir, appManifestFileName))
	require.NoError(t, err)
	text := string(got)
	assert.Contains(t, text, `"cards"`, "the manifest must carry the cards array now")
	assert.NotContains(t, text, `"card"`, "the old spelling must be gone")
	assert.Contains(t, text, `old-card`, "every other field must round-trip untouched")
	assert.Contains(t, text, `"name": "旧写法"`)
}

// 已经是 cards 的、同时写了两种写法的、解析不了的一律不动。
func TestRewriteManifestCard_LeavesOtherManifestsAlone(t *testing.T) {
	cases := map[string]struct {
		raw         string
		wantChanged bool
	}{
		"already cards": {
			raw: `{"id":"a","cards":[{"tag":"t"}]}`,
		},
		"both spellings": {
			raw: `{"id":"a","card":{"tag":"old"},"cards":[{"tag":"new"}]}`,
		},
		"no card at all": {
			raw: `{"id":"a","name":"n"}`,
		},
		"null card": {
			raw:         `{"id":"a","card":null}`,
			wantChanged: true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, changed, err := rewriteManifestCard([]byte(tc.raw))
			require.NoError(t, err)
			assert.Equal(t, tc.wantChanged, changed)
			if !changed {
				assert.Nil(t, got)
			}
		})
	}

	t.Run("not json", func(t *testing.T) {
		_, _, err := rewriteManifestCard([]byte("not json"))
		assert.Error(t, err)
	})
}

// 同时写了 card 和 cards 的清单是被校验拒绝的，迁移不能替它猜。
func TestRewriteManifestCard_NullCardBecomesNoCards(t *testing.T) {
	got, changed, err := rewriteManifestCard([]byte(`{"id":"a","card":null}`))
	require.NoError(t, err)
	require.True(t, changed)
	assert.NotContains(t, string(got), `"card"`)
	assert.NotContains(t, string(got), `"cards"`)
}

// CleanConfig 是 cfgmigrate 的入口；这里只钉住「确实接上了」，规则本身在
// internal/cfgmigrate 里测试。
func TestCleanConfigDelegatesToCfgMigrate(t *testing.T) {
	assert.False(t, CleanConfig(nil), "nil has nothing to clean")

	raw := map[string]any{}
	assert.True(t, CleanConfig(raw), "the version stamp is written")
	assert.Equal(t, cfgmigrate.ConfigVersion, raw[cfgmigrate.ConfigVersionKey])
}
