package sessionexport

import (
	"testing"
	"time"

	"clawbench/internal/model"

	"github.com/stretchr/testify/require"
)

func ts() time.Time { return time.Date(2026, 11, 20, 14, 3, 11, 0, time.UTC) }

func TestRenderIncludesMessageIDAndToolDetail(t *testing.T) {
	msgs := []model.ChatMessage{
		{ID: 47912, Role: "user", Content: "帮我把按钮改成纯图标", CreatedAt: ts()},
		{ID: 47913, Role: "assistant", CreatedAt: ts(), Content: `{"blocks":[` +
			`{"type":"thinking","think_id":"th_1"},` +
			`{"type":"text","text":"改动如下"},` +
			`{"type":"tool_use","id":"tc_1","name":"bash","done":true,"status":"success","input":{},"output":""}]}`},
	}
	out := Render(msgs, Options{
		SessionID:  "s1",
		Title:      "设置页图标",
		Backend:    "claude",
		ExportedAt: ts(),
		ToolCalls: []ToolCall{{
			MessageID: 47913, ToolID: "tc_1", Name: "bash",
			Input: `{"command":"grep -rn icon"}`, Output: "a.vue:12: icon",
			Status: "success", Done: true, DurationMs: 1240,
		}},
	})

	require.Contains(t, out, "# SESSION s1")
	require.Contains(t, out, "# MESSAGES: 2")
	// 消息头带 message_id：搜索给的号与文件里的是同一个。
	require.Contains(t, out, "[message_id=47912] 1/2  user")
	require.Contains(t, out, "[message_id=47913] 2/2  assistant")
	require.Contains(t, out, "帮我把按钮改成纯图标")
	require.Contains(t, out, "改动如下")
	// 工具调用的输入输出取自侧表，而不是内容块里的空壳。
	require.Contains(t, out, "---- tool: bash  (done success · 1240ms · id=tc_1) ----")
	require.Contains(t, out, `INPUT:
{"command":"grep -rn icon"}`)
	require.Contains(t, out, "OUTPUT:\na.vue:12: icon")
	// 思考过程刻意不导出（th_1 只出现在 thinking 块里）。
	require.NotContains(t, out, "th_1")
	require.NotContains(t, out, "---- thinking")
	// 文件头自带格式图例：模型不用先读样板再猜记号。
	require.Contains(t, out, "# FORMAT:")
	require.Contains(t, out, "[message_id=<id>] <n>/<total>")
	require.Contains(t, out, "---- tool: <name>")
}

func TestRenderToolWithoutSideTableUsesInlineInput(t *testing.T) {
	msgs := []model.ChatMessage{{
		ID: 5, Role: "assistant", CreatedAt: ts(),
		Content: `{"blocks":[{"type":"tool_use","id":"tc_ask","name":"AskUserQuestion","done":false,"input":{"问":["答"]}}]}`,
	}}
	out := Render(msgs, Options{SessionID: "s"})

	// 交互类工具的 input 是内联存的，没有 chat_tool_calls 行，不能因此丢参数。
	require.Contains(t, out, "---- tool: AskUserQuestion  (unfinished")
	require.Contains(t, out, `{"问":["答"]}`)
	require.Contains(t, out, "OUTPUT: (empty)")
}

func TestRenderPlainMessageAndFiles(t *testing.T) {
	msgs := []model.ChatMessage{{
		ID: 7, Role: "user", Content: "看下这个", CreatedAt: ts(),
		Files: []model.FileEntry{{Path: "/p/a.png"}, {URL: "https://example.com/x"}},
	}}
	out := Render(msgs, Options{SessionID: "s"})

	require.Contains(t, out, "# TITLE: (untitled)")
	require.Contains(t, out, "FILES: /p/a.png, https://example.com/x")
	require.Contains(t, out, "看下这个")
}

func TestRenderGroupSpeakerName(t *testing.T) {
	msgs := []model.ChatMessage{
		{ID: 1, Role: "assistant", AgentID: "member-1", Content: "我来说", CreatedAt: ts()},
		{ID: 2, Role: "assistant", AgentID: "ghost", Content: "被删掉的成员", CreatedAt: ts()},
	}
	out := Render(msgs, Options{SessionID: "g", Speakers: map[string]string{"member-1": "张三"}})

	require.Contains(t, out, "assistant(张三)")
	// 查不到名字时抄 id，不能写成无名氏。
	require.Contains(t, out, "assistant(ghost)")
}

func TestRenderScheduledAndInjectedMarkers(t *testing.T) {
	msgs := []model.ChatMessage{
		{ID: 1, Role: "user", Source: "scheduled", Content: "日报", CreatedAt: ts()},
		{ID: 2, Role: "user", Injected: true, Content: "改口", CreatedAt: ts()},
	}
	out := Render(msgs, Options{SessionID: "s"})

	require.Contains(t, out, "user [scheduled task]")
	require.Contains(t, out, "user [injected mid-turn]")
}

func TestRenderKeepsUnknownBlockVerbatim(t *testing.T) {
	msgs := []model.ChatMessage{{
		ID: 3, Role: "assistant", CreatedAt: ts(),
		Content: `{"blocks":[{"type":"card","payload":{"x":1}}]}`,
	}}
	out := Render(msgs, Options{SessionID: "s"})

	require.Contains(t, out, `{"type":"card","payload":{"x":1}}`)
}

func TestRenderEmptySession(t *testing.T) {
	out := Render(nil, Options{SessionID: "s"})

	require.Contains(t, out, "# SESSION s")
	require.Contains(t, out, "# MESSAGES: 0")
}
