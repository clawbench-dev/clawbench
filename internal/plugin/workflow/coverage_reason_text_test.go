package workflow

import (
	"testing"

	"clawbench/internal/cardkit"

	"github.com/stretchr/testify/require"
)

// coverage_reason_text_test.go 覆盖暂停原因 / 交接卡解析失败的纯文本映射
// （runner.go 的 pauseReasonMessage、handoff.go 的 handoffParseDetailText），
// 这些分支只在错误路径上走，没有经由服务层的用例覆盖。

func TestPauseReasonMessage(t *testing.T) {
	for _, tc := range []struct{ reason, want string }{
		{reasonStoppedByUser, "已暂停（你点的）"},
		{reasonTimeout, "超时"},
		{reasonProcessExit, "进程异常退出"},
		{reasonRestart, "服务重启打断"},
		{reasonAsked, "等你回答"},
		{reasonHandoffConfirm, "等你确认交接"},
		{reasonNoHandoff, "还没写出交接卡"},
		{handoffParseReason(handoffParseBadAttr), "交接卡格式不对：不是合法的 JSON 或字段不符合交接卡格式"},
		{reasonNoEdge, "交出的走向没有命中任何连线"},
		{noAgentReason("ag-x"), "专家不存在：ag-x（改图或补专家）"},
		{reasonCancelled, "已取消"},
		{reasonWaitTimeout, "等待超时，无人应答"},
		{reasonRunTimeout, "运行超时"},
		{withDetail(reasonLoopLimit, "e1"), "超过循环上限：e1"},
		{reasonStuck, "调度卡住：没有任何节点可以推进"},
		{reasonNodeBusy, "节点会话正忙，拒绝并发执行"},
		{withDetail(reasonSessionCreate, "boom"), "创建节点会话失败：boom"},
		{withDetail(reasonRecordFailed, "boom"), "写节点记录失败：boom"},
		{withDetail(reasonPromptVar, "n1"), "提示词引用了不存在的节点：n1"},
		{withDetail(reasonBackendFailed, "boom"), "智能体出错：boom"},
		{"unknown_code", "unknown_code"},
	} {
		require.Equal(t, tc.want, pauseReasonMessage(tc.reason), "reason=%q", tc.reason)
	}
}

func TestHandoffParseDetailText(t *testing.T) {
	for _, tc := range []struct{ code, want string }{
		{handoffParseMissingAttr, "缺少 handoff 内容（handoff 为空或缺失）"},
		{handoffParseBadAttr, "不是合法的 JSON 或字段不符合交接卡格式"},
		{handoffParseBadFormat, "交接卡格式不合法"},
		{handoffParseNestedFence, "交接卡被包在普通代码块里，无法识别为 cb-card 块"},
		{handoffParseRawJSON, "交接卡没有放在 cb-card 围栏块里"},
		{"other", "other"},
	} {
		require.Equal(t, tc.want, handoffParseDetailText(tc.code), "code=%q", tc.code)
	}
}

func TestHandoffParseCodeForCardkitReason(t *testing.T) {
	require.Equal(t, handoffParseMissingAttr, handoffCardReasonCode(cardkit.ReasonMissingAttr))
	require.Equal(t, handoffParseBadAttr, handoffCardReasonCode(cardkit.ReasonBadAttribute))
	require.Equal(t, handoffParseBadFormat, handoffCardReasonCode("anything-else"))
}

func TestEffectiveNodeTimeoutSecFallback(t *testing.T) {
	// 引擎算好的 st.TimeoutSec 优先。
	require.Equal(t, 7, effectiveNodeTimeoutSec(nodeStart{TimeoutSec: 7, Node: Node{TimeoutSec: 99}}))
	// 没填就用节点自己的。
	require.Equal(t, 99, effectiveNodeTimeoutSec(nodeStart{Node: Node{TimeoutSec: 99}}))
	// 都没有用默认。
	require.Equal(t, DefaultTimeoutSec, effectiveNodeTimeoutSec(nodeStart{}))
}

func TestReasonFromTurnErr(t *testing.T) {
	require.Equal(t, reasonTimeout, reasonFromTurnErr("context deadline exceeded: request Timed Out"))
	require.Equal(t, reasonBackendFailed+":boom", reasonFromTurnErr("boom"))
}
