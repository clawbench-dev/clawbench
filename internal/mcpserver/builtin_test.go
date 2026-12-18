package mcpserver

import (
	"os"
	"strings"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// builtinWithDataDir 把 model.DataDir 指向临时目录（LoadEnabled 读它）。
func builtinWithDataDir(t *testing.T, dir string) {
	t.Helper()
	orig := model.DataDir
	model.DataDir = dir
	t.Cleanup(func() { model.DataDir = orig })
}

// builtinWithMCPSnapshot 临时发布一份全局 MCP 快照，结束后清空。
func builtinWithMCPSnapshot(t *testing.T, servers ...model.MCPServer) {
	t.Helper()
	model.PublishMCPSnapshot(model.MCPConfig{Servers: servers})
	t.Cleanup(func() { model.PublishMCPSnapshot(model.MCPConfig{}) })
}

// 工具默认全开 → 追加内置服务，指向当前可执行文件 + 正确的参数。
func TestBuiltinMCPServer_AppendsWhenToolsEnabled(t *testing.T) {
	builtinWithDataDir(t, t.TempDir())
	builtinWithMCPSnapshot(t) // 全局里没有同名服务

	s, ok, reason := BuiltinServer("ag")
	require.True(t, ok, "工具默认全开时应挂内置服务")
	assert.Empty(t, reason)
	assert.Equal(t, "clawbench", s.Name)
	assert.Equal(t, model.MCPTransportStdio, s.Transport)
	exe, _ := os.Executable()
	assert.Equal(t, exe, s.Command)
	assert.Equal(t, []string{"--mcp-server", "--data-dir", model.DataDir, "--agent-id", "ag"}, s.Args)
	// 桌面壳会注入 ELECTRON_RUN_AS_NODE=1，内置服务必须显式覆盖为空串，
	// 否则子进程以 Node 模式启动、握手不通。
	require.NotNil(t, s.Env)
	v, present := s.Env["ELECTRON_RUN_AS_NODE"]
	assert.True(t, present, "必须显式覆盖 ELECTRON_RUN_AS_NODE")
	assert.Equal(t, "", v, "置空串可让 Electron 不进入 Node 模式")
}

// 用户已经在全局快照里配了同名服务 → 不追加，尊重用户。
func TestBuiltinMCPServer_UserOverrideWins(t *testing.T) {
	builtinWithDataDir(t, t.TempDir())
	builtinWithMCPSnapshot(t, model.MCPServer{Name: "clawbench", Transport: model.MCPTransportHTTP, URL: "http://x"})

	_, ok, reason := BuiltinServer("ag")
	assert.False(t, ok, "用户自己配了同名服务时不追加内置的")
	assert.Empty(t, reason, "这是尊重用户，不需要向模型解释")
}

// 同名判断看的是全局快照，不是过滤后的列表：即使调用方传进来的 existing
// 里没有 clawbench，全局里有也不能重复追加。
func TestBuiltinMCPServer_GlobalSnapshotSeesUserOverride(t *testing.T) {
	builtinWithDataDir(t, t.TempDir())
	builtinWithMCPSnapshot(t, model.MCPServer{Name: "clawbench", Transport: model.MCPTransportHTTP, URL: "http://x"})

	// existing（过滤后）为空，若按过滤后的列表判断会误挂。
	_, ok, _ := BuiltinServer("ag")
	assert.False(t, ok, "必须查全局快照，过滤后的列表看不到用户同名服务")
}

// 一个工具都没启用 → 不挂，且这不是「出错」，不需要解释。
func TestBuiltinMCPServer_NoneEnabled(t *testing.T) {
	dir := t.TempDir()
	builtinWithDataDir(t, dir)
	builtinWithMCPSnapshot(t)
	all := toolNames()
	parts := make([]string, 0, len(all))
	for _, n := range all {
		parts = append(parts, `"`+n+`"`)
	}
	body := `{"disabled":[` + strings.Join(parts, ",") + `]}`
	require.NoError(t, os.WriteFile(model.DataDir+"/mcp-tools.json", []byte(body), 0o600))

	_, ok, reason := BuiltinServer("ag")
	assert.False(t, ok, "工具全关时不挂内置服务")
	assert.Empty(t, reason, "用户主动全关是有意的，不必解释")
}

// 开关文件损坏 → 不挂，且给出 reason 让模型能说明原因。
func TestBuiltinMCPServer_LoadErrorSkipsWithReason(t *testing.T) {
	dir := t.TempDir()
	builtinWithDataDir(t, dir)
	builtinWithMCPSnapshot(t)
	require.NoError(t, os.WriteFile(model.DataDir+"/mcp-tools.json", []byte(`{broken`), 0o600))

	_, ok, reason := BuiltinServer("ag")
	assert.False(t, ok, "读开关失败时按没有内置服务处理，而不是报错")
	assert.Contains(t, reason, "工具开关", "失败原因要转达给模型")
}
