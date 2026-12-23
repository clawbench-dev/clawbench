package bootmigrate

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCopyDirAndCopyFile(t *testing.T) {
	src := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(src, "sub", "deep"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(src, "a.txt"), []byte("hello"), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(src, "sub", "b.txt"), []byte("world"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(src, "sub", "deep", "c.txt"), []byte("!"), 0o644))

	dst := filepath.Join(t.TempDir(), "out")
	require.NoError(t, copyDir(src, dst))
	got, err := os.ReadFile(filepath.Join(dst, "a.txt"))
	require.NoError(t, err)
	assert.Equal(t, "hello", string(got))
	got, err = os.ReadFile(filepath.Join(dst, "sub", "deep", "c.txt"))
	require.NoError(t, err)
	assert.Equal(t, "!", string(got))

	// copyFile 成功。
	outFile := filepath.Join(t.TempDir(), "f.txt")
	require.NoError(t, copyFile(filepath.Join(src, "a.txt"), outFile, 0o644))
	data, err := os.ReadFile(outFile)
	require.NoError(t, err)
	assert.Equal(t, "hello", string(data))

	// copyDir：dst 父路径是普通文件 → MkdirAll 失败。
	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o600))
	require.Error(t, copyDir(src, filepath.Join(blocker, "dst")))

	// copyDir：src 不存在 → ReadDir 失败。
	require.Error(t, copyDir(filepath.Join(t.TempDir(), "missing"), filepath.Join(t.TempDir(), "dst2")))

	// copyFile：src 不存在 → Open 失败。
	require.Error(t, copyFile(filepath.Join(t.TempDir(), "missing"), filepath.Join(t.TempDir(), "o"), 0o644))

	// copyFile：dst 是已存在目录 → OpenFile 失败。
	dstDir := t.TempDir()
	require.Error(t, copyFile(filepath.Join(src, "a.txt"), dstDir, 0o644))

	// copyFile：从目录复制时 io.Copy 失败（平台支持时）。
	_ = copyFile(src, filepath.Join(t.TempDir(), "dircopy"), 0o644)
}

func TestMovePathAndChildrenErrors(t *testing.T) {
	// movePath：src 不存在且 rename 失败 → Stat 报错。
	missing := filepath.Join(t.TempDir(), "missing")
	dstParent := filepath.Join(t.TempDir(), "dst")
	require.NoError(t, os.MkdirAll(dstParent, 0o755))
	require.Error(t, movePath(missing, filepath.Join(dstParent, "x")))

	// movePath 成功（同文件系统 rename）。
	srcFile := filepath.Join(t.TempDir(), "s.txt")
	require.NoError(t, os.WriteFile(srcFile, []byte("data"), 0o600))
	dstFile := filepath.Join(dstParent, "s.txt")
	require.NoError(t, movePath(srcFile, dstFile))
	_, err := os.Stat(srcFile)
	assert.True(t, os.IsNotExist(err))
	_, err = os.Stat(dstFile)
	assert.NoError(t, err)

	// moveChildren：dst 父路径是普通文件 → MkdirAll 失败返回 nil。
	oldData := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(oldData, "x"), []byte("x"), 0o600))
	blocker := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o600))
	assert.Nil(t, moveChildren(oldData, filepath.Join(blocker, "dst")))

	// moveChildren：单个条目搬移失败时记录并继续（只读目标目录）。
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		src := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(src, "y"), []byte("y"), 0o600))
		dst := t.TempDir()
		require.NoError(t, os.Chmod(dst, 0o500))
		t.Cleanup(func() { _ = os.Chmod(dst, 0o700) })
		moved := moveChildren(src, dst)
		assert.Empty(t, moved)
		_, statErr := os.Stat(filepath.Join(src, "y"))
		assert.NoError(t, statErr)
	}

	// migrateLegacyLayout：新旧 config 目录同时存在 → 记 warn 保留旧目录。
	binDir := t.TempDir()
	dataDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(binDir, "config"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dataDir, "config"), 0o755))
	migrateLegacyLayout(binDir, dataDir)

	// migrateLegacyLayout：搬 config 目录失败 → 记 warn（只读 dataDir）。
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		binDir2 := t.TempDir()
		dataDir2 := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(binDir2, "config"), 0o755))
		require.NoError(t, os.Chmod(dataDir2, 0o500))
		t.Cleanup(func() { _ = os.Chmod(dataDir2, 0o700) })
		migrateLegacyLayout(binDir2, dataDir2)
		_, statErr := os.Stat(filepath.Join(binDir2, "config"))
		assert.NoError(t, statErr)
	}
}

func TestMigrateAppManifestEdgeCases(t *testing.T) {
	dataDir := t.TempDir()
	apps := filepath.Join(dataDir, "apps")
	require.NoError(t, os.MkdirAll(apps, 0o755))
	// 普通文件、点目录、无清单目录、坏 JSON、数组、无 card、旧写法。
	require.NoError(t, os.WriteFile(filepath.Join(apps, "file.txt"), []byte("x"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(apps, ".hidden"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(apps, "empty"), 0o755))
	for name, body := range map[string]string{
		"badjson": "{bad",
		"array":   "[]",
		"nocard":  `{"name":"x"}`,
		"legacy":  `{"name":"x","card":{"type":"note"}}`,
	} {
		dir := filepath.Join(apps, name)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, appManifestFileName), []byte(body), 0o644))
	}

	migrateAppManifests(dataDir)

	raw, err := os.ReadFile(filepath.Join(apps, "legacy", appManifestFileName))
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"cards"`)
	// 坏清单保持原样。
	raw, err = os.ReadFile(filepath.Join(apps, "badjson", appManifestFileName))
	require.NoError(t, err)
	assert.Equal(t, "{bad", string(raw))

	// 目录只读时写回失败只记 warn，不影响其他清单。
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		dataDir2 := t.TempDir()
		apps2 := filepath.Join(dataDir2, "apps", "ro")
		require.NoError(t, os.MkdirAll(apps2, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(apps2, appManifestFileName), []byte(`{"card":{"type":"x"}}`), 0o644))
		require.NoError(t, os.Chmod(apps2, 0o500))
		t.Cleanup(func() { _ = os.Chmod(apps2, 0o700) })
		migrateAppManifests(dataDir2)
	}

	// rewriteManifestCard：对象但坏 JSON。
	_, _, err = rewriteManifestCard([]byte(`{"card":`))
	require.Error(t, err)
	_, _, err = rewriteManifestCard([]byte(`[]`))
	assert.True(t, errors.Is(err, errManifestNotObject))

	// writeFileAtomic 错误分支。
	require.Error(t, writeFileAtomic(filepath.Join(t.TempDir(), "missing", "f.json"), []byte("{}"), 0o644))
	dirTarget := t.TempDir()
	require.Error(t, writeFileAtomic(dirTarget, []byte("{}"), 0o644))
}

func TestRunFilesErrors(t *testing.T) {
	// 空 dataDir 直接返回 nil。
	require.NoError(t, RunFiles(t.TempDir(), "", false))

	// 主密钥文件转不动 → 返回包装后的错误。
	dataDir := t.TempDir()
	setDataDir(t, dataDir)
	// 把 secret.key 做成目录，MigrateKeyFile 读它时报错。
	require.NoError(t, os.MkdirAll(filepath.Join(dataDir, "secret.key"), 0o700))
	err := RunFiles("", dataDir, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "master key file could not be converted")
	_ = model.DataDir
}
