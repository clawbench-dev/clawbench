package workflow

import (
	"testing"

	"clawbench/internal/cardkit"

	"github.com/stretchr/testify/require"
)

// coverage_reason_text_test.go 覆盖交接卡解析失败的纯文本映射
// （handoff.go 的 handoffParseDetailText 等），这些分支只在错误路径上走，
// 没有经由服务层的用例覆盖。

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
