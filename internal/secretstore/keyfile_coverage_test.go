package secretstore

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateKeyFileBranches(t *testing.T) {
	orig := model.DataDir
	t.Cleanup(func() { model.DataDir = orig })

	// 无数据目录。
	model.DataDir = ""
	require.ErrorIs(t, MigrateKeyFile(), ErrNoDataDir)

	// 文件不存在：幂等返回 nil。
	model.DataDir = t.TempDir()
	require.NoError(t, MigrateKeyFile())

	// 已是 JSON key set：不改写。
	path := keyFileFor(model.DataDir)
	ks := keySet{Active: encodeKey(bytes.Repeat([]byte{7}, keySize))}
	require.NoError(t, writeKeySet(path, ks))
	require.NoError(t, MigrateKeyFile())
	got := readKeySetFile(t, path)
	assert.Equal(t, ks.Active, got.Active)

	// 带空白包裹的原始 32 字节密钥：trim 后迁移为 JSON。
	raw := bytes.Repeat([]byte{0x5a}, keySize)
	require.NoError(t, os.WriteFile(path, append([]byte("\n  "), append(raw, []byte(" \n")...)...), 0o600))
	require.NoError(t, MigrateKeyFile())
	migrated := readKeySetFile(t, path)
	active, err := migrated.active()
	require.NoError(t, err)
	assert.Equal(t, raw, active)

	// 读文件失败（路径是目录）。
	dir := t.TempDir()
	model.DataDir = filepath.Join(dir, "asdir")
	require.NoError(t, os.MkdirAll(keyFileFor(model.DataDir), 0o700))
	err = MigrateKeyFile()
	require.Error(t, err)

	// 改写失败（目录只读）。
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		model.DataDir = t.TempDir()
		p := keyFileFor(model.DataDir)
		require.NoError(t, os.WriteFile(p, raw, 0o600))
		require.NoError(t, os.Chmod(model.DataDir, 0o500))
		t.Cleanup(func() { _ = os.Chmod(model.DataDir, 0o700) })
		err = MigrateKeyFile()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "rewrite master key file")
	}
}

func TestKeySetAndKeyFileErrors(t *testing.T) {
	// decodeKey：非法 base64 / 长度不对。
	_, err := decodeKey("!!!not-base64")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not valid base64")
	_, err = decodeKey(encodeKey([]byte("short")))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be 32 bytes")

	// active 为空。
	_, err = (keySet{}).active()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no active key")

	// parseKeySet 校验 retired key。
	good := encodeKey(bytes.Repeat([]byte{1}, keySize))
	_, err = parseKeySet([]byte(`{"active":"` + good + `","retired":["bad!"]}`))
	require.Error(t, err)
	_, err = parseKeySet([]byte(`{"active":"` + good + `","retired":["` + encodeKey([]byte("x")) + `"]}`))
	require.Error(t, err)

	// decryptKeySet 遇到损坏的 active 直接报错。
	_, err = decryptKeySet("ciphertext", keySet{Active: "bad!"})
	require.Error(t, err)

	// readExistingKey：路径是目录时返回读错误。
	dir := t.TempDir()
	_, ok, err := readExistingKey(dir)
	require.Error(t, err)
	assert.False(t, ok)

	// tightenKeyPath 对不存在的路径静默返回。
	tightenKeyPath(filepath.Join(dir, "missing"), keyFileMode)

	// 宽松权限会被收紧到 0600。
	if runtime.GOOS != "windows" {
		p := filepath.Join(dir, "loose.key")
		require.NoError(t, os.WriteFile(p, []byte(`{"active":"`+good+`"}`), 0o644))
		require.NoError(t, os.Chmod(p, 0o644))
		ks, ok, err := readExistingKey(p)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, good, ks.Active)
		info, err := os.Stat(p)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	// writeKeySet：父目录是普通文件时 MkdirAll 失败。
	blocker := filepath.Join(dir, "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o600))
	err = writeKeySet(filepath.Join(blocker, "secret.key"), keySet{Active: good})
	require.Error(t, err)

	// 目录只读时 CreateTemp 失败。
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		ro := filepath.Join(dir, "ro")
		require.NoError(t, os.MkdirAll(ro, 0o700))
		require.NoError(t, os.Chmod(ro, 0o500))
		t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
		err = writeKeySet(filepath.Join(ro, "secret.key"), keySet{Active: good})
		require.Error(t, err)
	}

	// DataDir 指向普通文件：loadKeySet 读路径报错。
	orig := model.DataDir
	t.Cleanup(func() { model.DataDir = orig })
	model.DataDir = blocker
	_, err = loadKeySet()
	require.Error(t, err)
}

func TestRotateErrorBranches(t *testing.T) {
	t.Run("corrupt key file", func(t *testing.T) {
		setup(t)
		path := keyFileFor(model.DataDir)
		require.NoError(t, os.WriteFile(path, []byte("{broken"), 0o600))
		_, err := Rotate()
		require.Error(t, err)
	})

	t.Run("closed database", func(t *testing.T) {
		db := setup(t)
		require.NoError(t, db.Close())
		_, err := Rotate()
		require.Error(t, err)
	})

	t.Run("missing secrets table", func(t *testing.T) {
		db := setup(t)
		_, err := db.Exec(`DROP TABLE secrets`)
		require.NoError(t, err)
		_, err = Rotate()
		require.Error(t, err)
	})

	t.Run("update rejected by trigger", func(t *testing.T) {
		db := setup(t)
		require.NoError(t, Put("MY_SECRET", "desc", "value"))
		_, err := db.Exec(`CREATE TRIGGER block_update BEFORE UPDATE ON secrets BEGIN SELECT RAISE(ABORT, 'blocked'); END`)
		require.NoError(t, err)
		_, err = Rotate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "blocked")
	})

	t.Run("read-only data dir", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("chmod based test")
		}
		setup(t)
		require.NoError(t, Put("MY_SECRET", "desc", "value"))
		dir := model.DataDir
		require.NoError(t, os.Chmod(dir, 0o500))
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		_, err := Rotate()
		require.Error(t, err)
		assert.True(t, strings.Contains(err.Error(), "permission denied") || strings.Contains(err.Error(), "read-only"), err.Error())
	})
}
