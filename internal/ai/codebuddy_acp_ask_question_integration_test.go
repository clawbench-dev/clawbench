//go:build integration

package ai

import (
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ===========================================================================
// ACP 提问工具可用性实证（CodeBuddy ACP）
// ===========================================================================
//
// 背景：该集成测试记录 CodeBuddy ACP 对 AskUserQuestion 工具的实际支持情况，
// 并验证旧 XML 文本能否原样通过 ACP。XML 检查只覆盖传输层，不代表平台会把它
// 转成卡片；当前卡片约定是 cb-card 块。
//
//   - TestCodebuddyACP_AskUserQuestionTool_NotAvailable：命令 CodeBuddy 用它的
//     AskUserQuestion 工具提问。期望观测：ACP 模式暴露的工具列表里没有该工具，
//     agent 会说明缺少工具，而不是发起工具调用。测试断言工具调用未出现在 ACP
//     数据流中；如果 CodeBuddy 后续改变行为，断言会报告变化。
//   - TestCodebuddyACP_AskQuestionXML_OverACP：传输层回归检查，要求旧 XML 文本
//     原样出现在 ACP 内容事件中。它不验证旧 XML 能被解析或显示成卡片。
//
// 运行：
//
//	go test -v -run 'TestCodebuddyACP_Ask(Question|UserQuestion)' -tags integration \
//	    -timeout 300s ./internal/ai/
//
// 需要本机安装 codebuddy CLI 且已登录。

// requireCodebuddyACP verifies the codebuddy ACP subcommand is available.
func requireCodebuddyACP(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("codebuddy"); err != nil {
		t.Skip("codebuddy CLI not available, skipping CodeBuddy ACP ask-question integration test")
	}
}

// setupCodebuddyAskQuestionEnv starts a real CodeBuddy ACP backend with
// auto-approve enabled (so ordinary tool permissions never block the turn).
func setupCodebuddyAskQuestionEnv(t *testing.T) (*ACPBackend, *acpTestEnv, string) {
	t.Helper()
	agent := codebuddyACPAgent()
	env := setupACPTestEnvForAgent(t, agent)
	backend, err := NewACPBackend(agent)
	require.NoError(t, err, "NewACPBackend should succeed")

	// Auto-approve ordinary tool permissions so only the question flow itself
	// can block the turn.
	SetAutoApproveGetter(func(_ string) bool { return true })
	t.Cleanup(func() { SetAutoApproveGetter(func(_ string) bool { return false }) })

	sessionID := acpSessionID()
	t.Cleanup(func() { env.closeConn(t, sessionID) })
	return backend, env, sessionID
}

// TestCodebuddyACP_AskUserQuestionTool_NotAvailable asks CodeBuddy (real ACP
// process) to call its AskUserQuestion tool. It does NOT assert the tool
// exists — it empirically reports whether CodeBuddy ACP exposes it, asserting
// the observable facts that hold today:
//   - the turn completes (stream reaches done),
//   - no AskUserQuestion tool_use was emitted on the ACP wire.
//
// If a future CodeBuddy ACP starts exposing AskUserQuestion (e.g. mapped to an
// ACP permission/elicitation request), the second assertion fails and prints
// the full agent output so the new behavior is visible immediately.
func TestCodebuddyACP_AskUserQuestionTool_NotAvailable(t *testing.T) {
	requireCodebuddyACP(t)
	backend, _, sessionID := setupCodebuddyAskQuestionEnv(t)

	ctx, cancel := contextWithTimeout(t, 150*time.Second)
	defer cancel()

	ch, err := backend.ExecuteStream(ctx, ChatRequest{
		Prompt: "请使用你的 AskUserQuestion 工具问我一个问题：\"你更喜欢哪个颜色，红还是蓝？\"。" +
			"你必须真的调用 AskUserQuestion 这个工具，不要用 XML，不要直接把问题写在回复文字里。",
		SessionID:          sessionID,
		WorkDir:            acpTestWorkDir(),
		ScheduledExecution: true,
	})
	require.NoError(t, err, "ExecuteStream should not return error")

	events := collectACPEvents(t, ch, 150*time.Second)
	requireDoneEvent(t, events)

	// Dump what the agent actually did for debugging / future regression signal.
	toolUses := findACPEvents(events, "tool_use")
	content := concatACPContent(events)
	t.Logf("agent tool_use count=%d", len(toolUses))
	for _, e := range toolUses {
		t.Logf("  tool_use: name=%q id=%q", e.Tool.Name, e.Tool.ID)
	}
	t.Logf("agent reply text: %q", truncate(content, 800))

	// The turn must complete (no deadlock waiting on an unanswered tool).
	// CodeBuddy ACP does not expose AskUserQuestion today — the model says so
	// instead of calling it. Assert no such tool call appeared on the wire.
	askToolCalls := 0
	for _, e := range toolUses {
		if strings.EqualFold(e.Tool.Name, "AskUserQuestion") {
			askToolCalls++
		}
	}
	assert.Zerof(t, askToolCalls,
		"CodeBuddy ACP emitted AskUserQuestion tool_use (%d); tool availability changed — update this test",
		askToolCalls)

	// The model should have produced some text response (either a refusal note
	// explaining the tool is missing, or a fallback question).
	assert.NotEmpty(t, strings.TrimSpace(content), "expected an agent response")
}

// TestCodebuddyACP_AskQuestionXML_OverACP checks only whether legacy XML text
// passes through the ACP content stream unchanged. It does not verify XML card
// parsing or rendering; current cards use cb-card blocks.
func TestCodebuddyACP_AskQuestionXML_OverACP(t *testing.T) {
	requireCodebuddyACP(t)
	backend, _, sessionID := setupCodebuddyAskQuestionEnv(t)

	ctx, cancel := contextWithTimeout(t, 150*time.Second)
	defer cancel()

	ch, err := backend.ExecuteStream(ctx, ChatRequest{
		Prompt: "问我一个选择题（你更喜欢哪个颜色，红还是蓝？）。" +
			"必须严格使用以下 XML 格式来提问，除了这段 XML 不要输出别的：\n" +
			"<ask-question>\n<item>\n<header>颜色</header>\n<multi-select>false</multi-select>\n" +
			"<question>你更喜欢哪个颜色？</question>\n" +
			"<option><label>红</label></option>\n<option><label>蓝</label></option>\n</item>\n</ask-question>",
		SessionID:          sessionID,
		WorkDir:            acpTestWorkDir(),
		ScheduledExecution: true,
	})
	require.NoError(t, err, "ExecuteStream should not return error")

	events := collectACPEvents(t, ch, 150*time.Second)
	requireDoneEvent(t, events)

	content := concatACPContent(events)
	t.Logf("agent reply text: %q", truncate(content, 800))

	// Legacy XML text must survive the ACP transport unchanged.
	require.Contains(t, content, "<ask-question>",
		"expected the agent's legacy XML text to pass through ACP")
	require.Contains(t, content, "</ask-question>",
		"expected the closing legacy XML text to pass through ACP")
}
