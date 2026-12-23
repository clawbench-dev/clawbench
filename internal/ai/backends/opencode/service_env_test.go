package opencode

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/ai"
)

// isolateServiceConfig points every lookup rule at an empty temp directory so
// the developer's real service.json cannot influence a test. It returns the
// directory OPENCODE_CONFIG_DIR points to.
func isolateServiceConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("OPENCODE_CONFIG_DIR", dir)
	return dir
}

func writeServiceConfig(t *testing.T, dir, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "service.json"), []byte(content), 0o600))
}

// `opencode acp` does not apply service.json's env itself, so the spawn hook
// must carry the free-model switch over — and nothing else from that file.
func TestSpawnEnv_ForwardsDisableFreeModels(t *testing.T) {
	dir := isolateServiceConfig(t)
	writeServiceConfig(t, dir, `{
		"password": "secret",
		"env": {"OPENCODE_DISABLE_FREE_MODELS": "1", "OPENAI_API_KEY": "sk-other"}
	}`)

	assert.Equal(t, []string{
		"OPENCODE_PERMISSION=" + permissionEnvValue,
		"OPENCODE_DISABLE_FREE_MODELS=1",
	}, spawnEnv(ai.ACPSpawnContext{}))
}

// An edit must reach the next spawn (a model refresh), not wait for a restart.
func TestServiceConfigEnv_RereadsOnEverySpawn(t *testing.T) {
	dir := isolateServiceConfig(t)
	assert.Empty(t, serviceConfigEnv(), "no service.json")

	writeServiceConfig(t, dir, `{"env":{"OPENCODE_DISABLE_FREE_MODELS":"true"}}`)
	assert.Equal(t, []string{"OPENCODE_DISABLE_FREE_MODELS=true"}, serviceConfigEnv())

	writeServiceConfig(t, dir, `{"env":{}}`)
	assert.Empty(t, serviceConfigEnv(), "switch removed")
}

// A broken or unrelated file must never break the spawn.
func TestServiceConfigEnv_IgnoresUnusableConfig(t *testing.T) {
	for name, content := range map[string]string{
		"malformed":  `{"env":`,
		"wrong type": `{"env":"OPENCODE_DISABLE_FREE_MODELS=1"}`,
		"no env":     `{"password":"secret"}`,
	} {
		t.Run(name, func(t *testing.T) {
			writeServiceConfig(t, isolateServiceConfig(t), content)
			assert.Empty(t, serviceConfigEnv())
		})
	}

	t.Run("unreadable", func(t *testing.T) {
		// A directory in the file's place fails to read on every platform.
		require.NoError(t, os.Mkdir(filepath.Join(isolateServiceConfig(t), "service.json"), 0o750))
		assert.Empty(t, serviceConfigEnv())
	})
}

func TestServiceConfigPath_FollowsOpenCodeLookupOrder(t *testing.T) {
	home, xdg, custom := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("OPENCODE_CONFIG_DIR", "")
	assert.Equal(t, filepath.Join(home, ".config", "opencode", "service.json"), serviceConfigPath())

	t.Setenv("XDG_CONFIG_HOME", xdg)
	assert.Equal(t, filepath.Join(xdg, "opencode", "service.json"), serviceConfigPath())

	t.Setenv("OPENCODE_CONFIG_DIR", custom)
	assert.Equal(t, filepath.Join(custom, "service.json"), serviceConfigPath())
}
