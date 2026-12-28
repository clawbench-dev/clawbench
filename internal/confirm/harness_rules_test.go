package confirm

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// TestHarnessPatchRequiresConfirm 钉住「改智能体运行框架要弹确认」。
//
// update_agent 的 tool_budgets 只发 PATCH /api/harnesses（预算在框架上、
// 同一框架下所有专家共用）。不登记这条规则，AI 一次静默调用就能把并发上限
// 与命令超时放开——rules.go 开头那句「只加工具不在这里登记，等于这个动作
// 不弹窗就能执行」说的正是这个。
func TestHarnessPatchRequiresConfirm(t *testing.T) {
	rule, ok := Match(http.MethodPatch, "/api/harnesses")
	require.True(t, ok, "PATCH /api/harnesses 必须命中确认规则")
	assert.Equal(t, "修改智能体运行框架配置", rule.Title)
	// 读与新建不弹：只有「改已有框架」才是危险动作。
	_, ok = Match(http.MethodGet, "/api/harnesses")
	assert.False(t, ok, "GET 不弹")
	_, ok = Match(http.MethodPost, "/api/harnesses")
	assert.False(t, ok, "新建不弹")
}

func harnessPatchReq(t *testing.T, body map[string]any) *http.Request {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPatch, "/api/harnesses", bytes.NewReader(raw))
	require.NoError(t, err)
	return req
}

// TestDescribeHarness 弹窗要说清「改的是哪台、动了哪几样」，否则用户只能闭眼点允许。
func TestDescribeHarness(t *testing.T) {
	t.Run("falls back to the id when the harness is unknown", func(t *testing.T) {
		req := harnessPatchReq(t, map[string]any{
			"id":           "ghost-harness",
			"tool_budgets": map[string]any{"maxParallelSubagents": 1},
		})
		desc := describeHarness(req)
		assert.Contains(t, desc, "ghost-harness", "查不到名字时退回 id，不能为空")
		assert.Contains(t, desc, "工具预算", "要说清动的是预算")
	})

	t.Run("names the harness and every field being changed", func(t *testing.T) {
		withHarness(t, &model.Harness{ID: "h-rename", Vendor: "custom-acp", Name: "我的工具"})
		req := harnessPatchReq(t, map[string]any{
			"id":           "h-rename",
			"name":         "Renamed",
			"acp_command":  "x --acp",
			"tool_budgets": map[string]any{},
		})
		desc := describeHarness(req)
		assert.Contains(t, desc, "「我的工具」", "用框架的显示名")
		assert.Contains(t, desc, "名称")
		assert.Contains(t, desc, "启动命令")
		assert.Contains(t, desc, "工具预算")
	})

	t.Run("empty body yields empty detail", func(t *testing.T) {
		req := harnessPatchReq(t, map[string]any{})
		assert.Equal(t, "", describeHarness(req), "读不出 id 时不硬编描述")
	})
}

// withHarness 往内存表里放一条框架，测试结束删掉（与 confirm 其它用例一样的做法）。
func withHarness(t *testing.T, h *model.Harness) {
	t.Helper()
	model.AddHarness(h)
	t.Cleanup(func() { model.DeleteHarness(h.ID) })
}

// Describe 里 /api/harnesses 这一支要真的把框架描述拼进去——弹窗只写
// 「修改智能体运行框架配置」时用户不知道改的是哪台。
func TestDescribeRoutesHarnessPatch(t *testing.T) {
	withHarness(t, &model.Harness{ID: "h-route", Vendor: "custom-acp", Name: "我的工具"})
	req := harnessPatchReq(t, map[string]any{
		"id":   "h-route",
		"name": "Renamed",
	})
	desc := Describe(Rule{Title: "修改智能体运行框架配置"}, req)
	assert.Contains(t, desc, "「我的工具」", "描述里要点出被改的框架")
	assert.Contains(t, desc, "名称")
}

// 请求体读不出来时退回「没有描述」，不能挡住弹窗。
func TestDescribeHarnessBodyReadError(t *testing.T) {
	req := harnessPatchReq(t, map[string]any{"id": "h-x"})
	req.Body = failingReader{}
	assert.Equal(t, "", describeHarness(req))
}

// 只带 id、不带任何待改字段：只说清是哪台，不硬编「改了某某」。
func TestDescribeHarnessNoFieldChanges(t *testing.T) {
	withHarness(t, &model.Harness{ID: "h-nofields", Vendor: "custom-acp", Name: "空改"})
	desc := describeHarness(harnessPatchReq(t, map[string]any{"id": "h-nofields"}))
	assert.Equal(t, "智能体运行框架「空改」", desc)
}
