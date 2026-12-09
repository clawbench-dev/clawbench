package builtin

import (
	"os"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withDataDir 把 model.DataDir 指向临时目录（LoadEnabled 读它）。
func withDataDir(t *testing.T, dir string) {
	t.Helper()
	orig := model.DataDir
	model.DataDir = dir
	t.Cleanup(func() { model.DataDir = orig })
}

// 只读工具全开（默认值）→ 追加内置服务，指向当前可执行文件 + 正确的参数。
func TestBuiltinMCPServer_AppendsWhenToolsEnabled(t *testing.T) {
	withDataDir(t, t.TempDir())

	s, ok := builtinMCPServer(nil)
	require.True(t, ok, "默认只读全开时应挂内置服务")
	assert.Equal(t, "clawbench", s.Name)
	assert.Equal(t, model.MCPTransportStdio, s.Transport)
	exe, _ := os.Executable()
	assert.Equal(t, exe, s.Command)
	assert.Equal(t, []string{"--mcp-server", "--data-dir", model.DataDir}, s.Args)
}

// 用户已经配了同名服务 → 不追加，尊重用户。
func TestBuiltinMCPServer_UserOverrideWins(t *testing.T) {
	withDataDir(t, t.TempDir())
	existing := []model.MCPServer{{Name: "clawbench", Transport: model.MCPTransportHTTP, URL: "http://x"}}

	_, ok := builtinMCPServer(existing)
	assert.False(t, ok, "用户自己配了同名服务时不追加内置的")
}

// 一个工具都没启用 → 不挂（挂了也只会白起一个进程）。
func TestBuiltinMCPServer_NoneEnabled(t *testing.T) {
	dir := t.TempDir()
	withDataDir(t, dir)
	require.NoError(t, os.WriteFile(model.DataDir+"/mcp-tools.json", []byte(`{"enabled":[]}`), 0o600))

	_, ok := builtinMCPServer(nil)
	assert.False(t, ok, "工具全关时不挂内置服务")
}

// 开关文件损坏 → 不挂，但也不能 panic（调用方按「没有内置服务」继续）。
func TestBuiltinMCPServer_LoadErrorSkips(t *testing.T) {
	dir := t.TempDir()
	withDataDir(t, dir)
	require.NoError(t, os.WriteFile(model.DataDir+"/mcp-tools.json", []byte(`{broken`), 0o600))

	_, ok := builtinMCPServer(nil)
	assert.False(t, ok, "读开关失败时按没有内置服务处理，而不是报错")
}
