package mcpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/require"
)

// withDataDir 把 model.DataDir 指向临时目录（ServeTools 读它）。
func withDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	orig := model.DataDir
	model.DataDir = dir
	t.Cleanup(func() { model.DataDir = orig })
	return dir
}

func TestLoadEnabledCreatesDefaults(t *testing.T) {
	dir := withDataDir(t)

	// 文件不存在：全部启用，并落盘（内容是「一个都没禁用」）。
	enabled, err := LoadEnabled(dir)
	require.NoError(t, err)
	for _, name := range toolNames() {
		require.True(t, enabled[name], "%s 默认应启用", name)
	}
	data, readErr := os.ReadFile(ToolsPath(dir))
	require.NoError(t, readErr, "默认值应写入 mcp-tools.json")
	require.Contains(t, string(data), `"disabled": []`)
}

// 新加的工具对已存在的数据目录也默认启用：文件里记的是「禁用名单」，
// 没写进去的名字就是开着的。这是「除非用户自己禁用，否则全部启用」的落点。
func TestLoadEnabledNewToolIsOnByDefault(t *testing.T) {
	dir := withDataDir(t)
	require.NoError(t, os.WriteFile(ToolsPath(dir), []byte(`{"disabled":["delete_task"]}`), 0o600))

	enabled, err := LoadEnabled(dir)
	require.NoError(t, err)
	require.False(t, enabled["delete_task"])
	for _, name := range toolNames() {
		if name == "delete_task" {
			continue
		}
		require.True(t, enabled[name], "%s 不在禁用名单里就应启用", name)
	}
}

func TestLoadEnabledIgnoresUnknownNames(t *testing.T) {
	dir := withDataDir(t)
	require.NoError(t, os.WriteFile(ToolsPath(dir), []byte(`{"disabled":["list_tasks","tool_that_no_longer_exists"]}`), 0o600))
	enabled, err := LoadEnabled(dir)
	require.NoError(t, err)
	require.NotContains(t, enabled, "list_tasks")
	require.NotContains(t, enabled, "tool_that_no_longer_exists")
	require.True(t, enabled["query_usage"], "未知名字不该影响其它工具")
}

func TestLoadEnabledBrokenFileFailsLoud(t *testing.T) {
	dir := withDataDir(t)
	require.NoError(t, os.WriteFile(ToolsPath(dir), []byte(`{not json`), 0o600))
	_, err := LoadEnabled(dir)
	require.Error(t, err, "损坏的配置文件必须报错，不能静默回落默认值")
}

// EnabledSnapshot 回答「这个工具此刻能用吗」，因此**不能顺手建文件**：
// 创建 mcp-tools.json 是工具服务启动时的事，读一眼开关的调用方（提示词拼装）
// 不该改数据目录。
func TestEnabledSnapshotDoesNotCreateFile(t *testing.T) {
	dir := withDataDir(t)

	enabled, err := EnabledSnapshot(dir)
	require.NoError(t, err)
	require.True(t, enabled["export_session"], "文件不存在按全部启用算")
	_, statErr := os.Stat(ToolsPath(dir))
	require.ErrorIs(t, statErr, os.ErrNotExist, "只读开关不该把默认文件写出来")
}

func TestEnabledSnapshotReadsDisabledList(t *testing.T) {
	dir := withDataDir(t)
	require.NoError(t, os.WriteFile(ToolsPath(dir), []byte(`{"disabled":["export_session"]}`), 0o600))

	enabled, err := EnabledSnapshot(dir)
	require.NoError(t, err)
	require.False(t, enabled["export_session"])
	require.True(t, enabled["query_usage"])

	_, err = EnabledSnapshot("")
	require.Error(t, err, "空数据目录必须报错")
}

func TestSaveEnabledIgnoresUnknown(t *testing.T) {
	dir := withDataDir(t)
	require.NoError(t, SaveEnabled(dir, []string{"list_tasks", "bogus"}))
	enabled, err := LoadEnabled(dir)
	require.NoError(t, err)
	require.True(t, enabled["list_tasks"])
	require.NotContains(t, enabled, "bogus")
	require.False(t, enabled["delete_task"], "未包含在名单里的工具就是被禁用的")
}

// 空数组表示「一个都不开」，不是「全部开」。
func TestSaveEnabledEmptyMeansNone(t *testing.T) {
	dir := withDataDir(t)
	require.NoError(t, SaveEnabled(dir, []string{}))
	enabled, err := LoadEnabled(dir)
	require.NoError(t, err)
	require.Empty(t, enabled)
}

func TestServeToolsGetPut(t *testing.T) {
	dir := withDataDir(t)

	// GET 首次会按默认值创建并返回。
	rec := httptest.NewRecorder()
	ServeTools(rec, httptest.NewRequest(http.MethodGet, "/api/mcp/tools", http.NoBody))
	require.Equal(t, http.StatusOK, rec.Code)
	var got ToolsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, 94, got.TotalCount) // 41 原有 + 23 browser_* + 2 记忆 + 5 知识库写 + 7 端口映射 + 3 桥接器/映射探测 + 1 skill_write + 7 工作流 + 4 待办 + 1 start_chat
	require.Greater(t, got.EnabledCount, 0)

	// PUT 3 个 → 返回同样的结构，且其中只有这 3 个 enabled。
	body := `{"enabled":["list_projects","list_tasks","query_usage"]}`
	rec = httptest.NewRecorder()
	ServeTools(rec, httptest.NewRequest(http.MethodPut, "/api/mcp/tools", strings.NewReader(body)))
	require.Equal(t, http.StatusOK, rec.Code)
	var saved ToolsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &saved))
	require.Equal(t, 3, saved.EnabledCount)
	for _, tool := range saved.Tools {
		require.Equal(t, tool.Name == "list_projects" || tool.Name == "list_tasks" || tool.Name == "query_usage", tool.Enabled, tool.Name)
	}

	// 落盘后 LoadEnabled 也是这 3 个。
	enabled, err := LoadEnabled(dir)
	require.NoError(t, err)
	require.Len(t, enabled, 3)
}

func TestServeToolsPutRequiresEnabledField(t *testing.T) {
	withDataDir(t)
	rec := httptest.NewRecorder()
	ServeTools(rec, httptest.NewRequest(http.MethodPut, "/api/mcp/tools", strings.NewReader(`{}`)))
	require.Equal(t, http.StatusBadRequest, rec.Code, "缺 enabled 字段不能当成清空")
}

func TestServeToolsMethodNotAllowed(t *testing.T) {
	withDataDir(t)
	rec := httptest.NewRecorder()
	ServeTools(rec, httptest.NewRequest(http.MethodPost, "/api/mcp/tools", http.NoBody))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	require.Equal(t, "GET, PUT", rec.Header().Get("Allow"))
}
