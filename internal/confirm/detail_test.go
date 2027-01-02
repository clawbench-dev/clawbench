package confirm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func putToolSwitchesRequest(t *testing.T, enabled []string) *http.Request {
	t.Helper()
	body, err := json.Marshal(map[string]any{"enabled": enabled})
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPut, "/api/mcp/tools", bytes.NewReader(body))
	require.NoError(t, err)
	return req
}

func withToolSwitches(t *testing.T, cur map[string]bool) {
	t.Helper()
	orig := mcpToolSwitchesLookup
	mcpToolSwitchesLookup = func() map[string]bool { return cur }
	t.Cleanup(func() { mcpToolSwitchesLookup = orig })
}

// PUT /api/mcp/tools 是整表替换：模型每次把仍然启用的几十个名字一起发来，所以弹窗
// 不能照抄请求体（「启用 64 个工具：…」被截断后看不出关了谁），要跟当前生效的开关
// 做差分，只报变化的名字。
func TestDescribeMCPToolSwitchesDiffsAgainstCurrentSwitches(t *testing.T) {
	withToolSwitches(t, map[string]bool{"memory_write": true, "list_skills": true, "bash": true})

	// 关掉 memory_write：请求里只剩还启用的那两个。
	desc := describeMCPToolSwitches(putToolSwitchesRequest(t, []string{"list_skills", "bash"}))
	assert.Equal(t, "关闭内置工具：memory_write", desc)

	// 打开一个原本关着的。
	mcpToolSwitchesLookup = func() map[string]bool {
		return map[string]bool{"memory_write": true, "list_skills": false, "bash": true}
	}
	desc = describeMCPToolSwitches(putToolSwitchesRequest(t, []string{"memory_write", "list_skills", "bash"}))
	assert.Equal(t, "开启内置工具：list_skills", desc)

	// 同时开一个、关一个：两段都点名。
	desc = describeMCPToolSwitches(putToolSwitchesRequest(t, []string{"memory_write", "list_skills"}))
	assert.Equal(t, "开启内置工具：list_skills；关闭内置工具：bash", desc)

	// 原样提交：没变。
	desc = describeMCPToolSwitches(putToolSwitchesRequest(t, []string{"memory_write", "bash"}))
	assert.Equal(t, "内置工具开关无变化", desc)
}

// 名字多于几个时收成「等 N 个」，让差分本身不被弹窗一行的长度截断吃掉。
func TestDescribeMCPToolSwitchesKeepsLongDiffsReadable(t *testing.T) {
	cur := map[string]bool{}
	for i := range 12 {
		cur[fmt.Sprintf("tool_%c", 'a'+i)] = true
	}
	withToolSwitches(t, cur)
	enabledNow := make([]string, 0, 4)
	for i := range 4 {
		enabledNow = append(enabledNow, fmt.Sprintf("tool_%c", 'a'+i))
	}

	desc := describeMCPToolSwitches(putToolSwitchesRequest(t, enabledNow))
	assert.Equal(t, "关闭内置工具：tool_e、tool_f、tool_g、tool_h、tool_i、tool_j 等 8 个", desc)
	assert.LessOrEqual(t, len([]rune(desc)), maxDetailRunes, "must fit the dialog's one-line detail")
}

// 没有开关快照（启动早期/测试）或请求缺 enabled 字段时的说法：前者退回只说规模，
// 后者不是一次开关变更，不描述（服务端会 400）。
func TestDescribeMCPToolSwitchesWithoutSnapshot(t *testing.T) {
	orig := mcpToolSwitchesLookup
	mcpToolSwitchesLookup = nil
	t.Cleanup(func() { mcpToolSwitchesLookup = orig })

	assert.Equal(t, "关闭全部内置工具", describeMCPToolSwitches(putToolSwitchesRequest(t, []string{})))
	assert.Equal(t, "内置工具开关改为启用 2 个工具", describeMCPToolSwitches(putToolSwitchesRequest(t, []string{"a", "b"})))

	req, err := http.NewRequest(http.MethodPut, "/api/mcp/tools", bytes.NewReader([]byte(`{}`)))
	require.NoError(t, err)
	assert.Equal(t, "", describeMCPToolSwitches(req))
}

// Describe 把差分拼进弹窗详情，并且不超过一行（maxDetailRunes）。
func TestDescribeMcpToolSwitchesThroughRule(t *testing.T) {
	withToolSwitches(t, map[string]bool{"memory_write": true, "list_skills": true})
	rule, ok := Match(http.MethodPut, "/api/mcp/tools")
	require.True(t, ok)
	desc := Describe(rule, putToolSwitchesRequest(t, []string{"list_skills"}))
	assert.Contains(t, desc, "关闭内置工具：memory_write")
	assert.LessOrEqual(t, len([]rune(desc)), maxDetailRunes)
}

func TestDescribeStartChat(t *testing.T) {
	body, err := json.Marshal(map[string]any{"title": "周报整理", "agentId": "a1"})
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, "/api/ai/sessions", bytes.NewReader(body))
	require.NoError(t, err)
	rule, ok := Match(http.MethodPost, "/api/ai/sessions")
	require.True(t, ok)
	desc := Describe(rule, req)
	assert.Contains(t, desc, "会话「周报整理」")
	assert.Contains(t, desc, "a1", "查不到专家名时退回 id")

	// 没写名字：说「新会话」，不报错。
	body, err = json.Marshal(map[string]any{})
	require.NoError(t, err)
	req, err = http.NewRequest(http.MethodPost, "/api/ai/sessions", bytes.NewReader(body))
	require.NoError(t, err)
	assert.Contains(t, Describe(rule, req), "新会话")
}

func TestDescribeWorkflowRun(t *testing.T) {
	orig := workflowNameLookup
	workflowNameLookup = func(id string) (string, bool) {
		if id == "wf1" {
			return "发布流程", true
		}
		return "", false
	}
	t.Cleanup(func() { workflowNameLookup = orig })

	rule, ok := Match(http.MethodPost, "/api/workflows/wf1/run")
	require.True(t, ok)
	req, err := http.NewRequest(http.MethodPost, "/api/workflows/wf1/run", bytes.NewReader([]byte(`{}`)))
	require.NoError(t, err)
	assert.Contains(t, Describe(rule, req), "工作流「发布流程」")

	// 查不到名字退回 id。
	req, err = http.NewRequest(http.MethodPost, "/api/workflows/wf-x/run", bytes.NewReader([]byte(`{}`)))
	require.NoError(t, err)
	assert.Contains(t, Describe(rule, req), "wf-x")
}
