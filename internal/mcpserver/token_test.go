package mcpserver

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWriteReadTokenFile(t *testing.T) {
	dir := t.TempDir()
	token, err := GenerateToken()
	require.NoError(t, err)
	require.Len(t, token, 64, "32 字节随机数的 hex 应为 64 个字符")

	require.NoError(t, WriteTokenFile(dir, "http://127.0.0.1:20000", token))

	path := TokenPath(dir)
	info, err := os.Stat(path)
	require.NoError(t, err)
	// Windows 上权限位不生效，只核对 Unix。
	if os.PathSeparator == '/' {
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	tf, err := ReadTokenFile(dir)
	require.NoError(t, err)
	require.Equal(t, token, tf.Token)
	require.Equal(t, "http://127.0.0.1:20000", tf.BaseURL)
	require.NotEmpty(t, tf.ProjectCookie, "项目 cookie 名要写进令牌文件，应用 MCP 进程直接用它")
}

func TestWriteTokenFileOverwrites(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, WriteTokenFile(dir, "http://127.0.0.1:20000", "a"))
	require.NoError(t, WriteTokenFile(dir, "http://127.0.0.1:21000", "b"))

	tf, err := ReadTokenFile(dir)
	require.NoError(t, err)
	require.Equal(t, "b", tf.Token)
	require.Equal(t, "http://127.0.0.1:21000", tf.BaseURL)

	// rename 方案不应留下临时文件。
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, TokenFileName, entries[0].Name())
}

func TestWriteTokenFileRejects(t *testing.T) {
	dir := t.TempDir()
	require.Error(t, WriteTokenFile(dir, "http://127.0.0.1:20000", ""), "空令牌必须拒绝")
	require.Error(t, WriteTokenFile(dir, "not-a-url", "tok"), "无 host 的 base_url 必须拒绝")
}

func TestReadTokenFileMissing(t *testing.T) {
	_, err := ReadTokenFile(t.TempDir())
	require.Error(t, err)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestReadTokenFileIncomplete(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, TokenFileName), []byte(`{"token":"x"}`), 0o600))
	_, err := ReadTokenFile(dir)
	require.Error(t, err)
}
