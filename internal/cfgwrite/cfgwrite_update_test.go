package cfgwrite

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateAt_NoWriteLeavesFileUntouched(t *testing.T) {
	dir := withDataDir(t)
	cfgPath := filepath.Join(dir, "config", "config.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(cfgPath), 0o755))
	require.NoError(t, os.WriteFile(cfgPath, []byte("port: 20000\n"), 0o600))

	called := false
	out, err := UpdateAt(cfgPath, func(raw map[string]any) (bool, error) {
		called = true
		assert.Equal(t, 20000, raw["port"])
		raw["port"] = 30000
		return false, nil
	})
	require.NoError(t, err)
	assert.True(t, called)
	// The returned map carries the caller's in-memory change...
	assert.Equal(t, 30000, out["port"])
	// ...but nothing was written to disk.
	raw := readYAML(t, dir)
	assert.Equal(t, 20000, raw["port"])
	_, err = os.Stat(cfgPath + ".bak")
	assert.True(t, os.IsNotExist(err), "no write means no backup")
}

func TestUpdateAt_WritesWhenAskedAndBacksUp(t *testing.T) {
	dir := withDataDir(t)
	cfgPath := filepath.Join(dir, "config", "config.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(cfgPath), 0o755))
	require.NoError(t, os.WriteFile(cfgPath, []byte("port: 20000\n"), 0o600))

	out, err := UpdateAt(cfgPath, func(raw map[string]any) (bool, error) {
		raw["port"] = 30000
		raw["helper_model"] = map[string]any{"tasks_cleared": true, "model": "m"}
		return true, nil
	})
	require.NoError(t, err)
	assert.Equal(t, 30000, out["port"])

	raw := readYAML(t, dir)
	assert.Equal(t, 30000, raw["port"])
	hm, ok := raw["helper_model"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, hm, "tasks_cleared", "transient control keys are dropped on the UpdateAt write path too")

	info, err := os.Stat(cfgPath)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	_, err = os.Stat(cfgPath + ".bak")
	assert.NoError(t, err, "a write must keep the previous file as .bak")
}

func TestUpdateAt_StripsLeakedAutoPasswordFromFileAndBackup(t *testing.T) {
	dir := withDataDir(t)
	cfgPath := filepath.Join(dir, "config", "config.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(cfgPath), 0o755))
	require.NoError(t, os.WriteFile(cfgPath, []byte("port: 20000\npassword: auto-secret\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "auto-password"), []byte("auto-secret\n"), 0o600))

	_, err := UpdateAt(cfgPath, func(raw map[string]any) (bool, error) {
		raw["mail"] = map[string]any{"enabled": true}
		return true, nil
	})
	require.NoError(t, err)

	raw := readYAML(t, dir)
	assert.NotContains(t, raw, "password", "the leaked auto password must not be persisted")
	bak, err := os.ReadFile(cfgPath + ".bak")
	require.NoError(t, err)
	assert.NotContains(t, string(bak), "auto-secret", "the backup must be built from the stripped map")
}

func TestUpdateAt_KeepsRealPassword(t *testing.T) {
	dir := withDataDir(t)
	cfgPath := filepath.Join(dir, "config", "config.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(cfgPath), 0o755))
	require.NoError(t, os.WriteFile(cfgPath, []byte("password: real-hash\n"), 0o600))
	// auto-password holds a different value → must not strip.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "auto-password"), []byte("other\n"), 0o600))

	_, err := UpdateAt(cfgPath, func(raw map[string]any) (bool, error) {
		raw["x"] = 1
		return true, nil
	})
	require.NoError(t, err)
	assert.Equal(t, "real-hash", readYAML(t, dir)["password"])

	// No auto-password file at all → also must not strip.
	require.NoError(t, os.Remove(filepath.Join(dir, "auto-password")))
	_, err = UpdateAt(cfgPath, func(raw map[string]any) (bool, error) {
		raw["x"] = 2
		return true, nil
	})
	require.NoError(t, err)
	assert.Equal(t, "real-hash", readYAML(t, dir)["password"])
}

func TestUpdateAt_MissingAndEmptyAndCorruptFiles(t *testing.T) {
	dir := withDataDir(t)
	cfgPath := filepath.Join(dir, "config", "config.yaml")

	// Missing file → empty map.
	out, err := UpdateAt(cfgPath, func(raw map[string]any) (bool, error) {
		assert.NotNil(t, raw)
		assert.Empty(t, raw)
		return false, nil
	})
	require.NoError(t, err)
	assert.NotNil(t, out)

	// Empty file → empty map.
	require.NoError(t, os.WriteFile(cfgPath, nil, 0o600))
	_, err = UpdateAt(cfgPath, func(raw map[string]any) (bool, error) {
		assert.Empty(t, raw)
		return false, nil
	})
	require.NoError(t, err)

	// Corrupt YAML → parse error.
	require.NoError(t, os.WriteFile(cfgPath, []byte("not: [valid"), 0o600))
	_, err = UpdateAt(cfgPath, func(raw map[string]any) (bool, error) { return false, nil })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse existing config.yaml")
}

func TestUpdateAt_ReadFailureWhenConfigPathIsADirectory(t *testing.T) {
	dir := withDataDir(t)
	cfgPath := filepath.Join(dir, "config", "config.yaml")
	require.NoError(t, os.MkdirAll(cfgPath, 0o755))

	_, err := UpdateAt(cfgPath, func(raw map[string]any) (bool, error) { return false, nil })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read config.yaml")
}

func TestUpdateAt_FnErrorPropagates(t *testing.T) {
	dir := withDataDir(t)
	cfgPath := filepath.Join(dir, "config", "config.yaml")

	sentinel := assert.AnError
	_, err := UpdateAt(cfgPath, func(raw map[string]any) (bool, error) { return true, sentinel })
	assert.ErrorIs(t, err, sentinel)
	_, statErr := os.Stat(cfgPath)
	assert.True(t, os.IsNotExist(statErr), "a failing fn must not write")
}

func TestUpdateAt_WriteFailures(t *testing.T) {
	dir := withDataDir(t)

	// Config dir path is a file → MkdirAll fails.
	cfgPath := filepath.Join(dir, "blocked", "config.yaml")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "blocked"), []byte("x"), 0o600))
	_, err := UpdateAt(cfgPath, func(raw map[string]any) (bool, error) { return false, nil })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create config directory")

	// Temp path is a directory → write fails.
	cfgPath2 := filepath.Join(dir, "config", "config.yaml")
	require.NoError(t, os.MkdirAll(cfgPath2+".tmp", 0o755))
	_, err = UpdateAt(cfgPath2, func(raw map[string]any) (bool, error) { return true, nil })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to write temp config")
	require.NoError(t, os.RemoveAll(cfgPath2+".tmp"))
}

// A directory sitting at the lock path makes lockConfigDir fail, and every
// write path must surface that error instead of writing without the lock.
func TestWriters_FailWhenLockPathIsADirectory(t *testing.T) {
	dir := withDataDir(t)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "config", ".config.lock"), 0o755))

	err := Patch(map[string]any{"mail": map[string]any{"enabled": true}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to open config lock")

	err = WriteRaw(map[string]any{"config_version": 2})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to open config lock")

	cfgPath := filepath.Join(dir, "config", "config.yaml")
	_, err = UpdateAt(cfgPath, func(raw map[string]any) (bool, error) { return true, nil })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to open config lock")
}

func TestUpdateAt_NullDocumentYieldsEmptyMap(t *testing.T) {
	dir := withDataDir(t)
	cfgPath := filepath.Join(dir, "config", "config.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(cfgPath), 0o755))
	require.NoError(t, os.WriteFile(cfgPath, []byte("null\n"), 0o600))

	_, err := UpdateAt(cfgPath, func(raw map[string]any) (bool, error) {
		require.NotNil(t, raw)
		raw["port"] = 20000
		return true, nil
	})
	require.NoError(t, err)
	assert.Equal(t, 20000, readYAML(t, dir)["port"])
}

func TestWriteFile0600_FailsWhenPathIsDirectory(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub"), 0o755))
	assert.Error(t, writeFile0600(filepath.Join(dir, "sub"), []byte("x")))
}

func TestUpdate_UsesDataDirConfig(t *testing.T) {
	dir := withDataDir(t)
	out, err := Update(func(raw map[string]any) (bool, error) {
		raw["config_version"] = 3
		return true, nil
	})
	require.NoError(t, err)
	assert.Equal(t, 3, out["config_version"])
	assert.Equal(t, 3, readYAML(t, dir)["config_version"])
}

func TestUpdateAt_ReadsBackAppendedFile(t *testing.T) {
	// UpdateAt against an explicit path (not under model.DataDir) is what the
	// startup loader uses for its CWD-relative fallback.
	cfgPath := filepath.Join(t.TempDir(), "sub", "config.yaml")
	_, err := UpdateAt(cfgPath, func(raw map[string]any) (bool, error) {
		raw["port"] = 21000
		return true, nil
	})
	require.NoError(t, err)
	data, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), "port: 21000")
}

func TestLockConfigDir_FailsWhenLockPathIsADirectory(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".config.lock"), 0o755))
	unlock, err := lockConfigDir(dir)
	require.Error(t, err)
	assert.Nil(t, unlock)
	assert.Contains(t, err.Error(), "failed to open config lock")
}

func TestStripLeakedAutoPassword(t *testing.T) {
	dir := withDataDir(t)
	orig := model.DataDir
	t.Cleanup(func() { model.DataDir = orig })

	// No password key.
	raw := map[string]any{}
	assert.False(t, stripLeakedAutoPassword(raw))

	// Password present but no auto-password file.
	raw = map[string]any{"password": "p"}
	assert.False(t, stripLeakedAutoPassword(raw))

	// Matching auto-password → stripped.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "auto-password"), []byte("p\n"), 0o600))
	assert.True(t, stripLeakedAutoPassword(raw))
	assert.NotContains(t, raw, "password")
}
