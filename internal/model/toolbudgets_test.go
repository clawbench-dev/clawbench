package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ToolBudgets 是挂在「智能体运行框架」上的五个预算旋钮（轮次 / 工具调用 /
// 子智能体 / 并发 / 命令超时）。零值表示「不限」，所以归一化与校验的边界必须
// 钉住：负数夹到 0、超时封顶、校验拒绝负数。
func TestToolBudgets_NormalizedClampsNegativesAndTimeout(t *testing.T) {
	got := ToolBudgets{
		MaxRounds:            -1,
		MaxToolCalls:         -2,
		MaxSubagents:         -3,
		MaxParallelSubagents: -4,
		BashTimeoutSec:       -5,
	}.Normalized()
	assert.Equal(t, ToolBudgets{}, got, "负数一律夹成 0（不限）")

	over := ToolBudgets{BashTimeoutSec: MaxBashTimeoutSec + 10}.Normalized()
	assert.Equal(t, MaxBashTimeoutSec, over.BashTimeoutSec, "超时不能超过上限")

	keep := ToolBudgets{MaxRounds: 3, MaxToolCalls: 40, MaxSubagents: 5, MaxParallelSubagents: 2, BashTimeoutSec: 30}
	assert.Equal(t, keep, keep.Normalized(), "合法值原样返回")
}

func TestValidateToolBudgets_RejectsNegativeAndOverLimit(t *testing.T) {
	require.NoError(t, ValidateToolBudgets(ToolBudgets{}))

	cases := []struct {
		name string
		b    ToolBudgets
		want string
	}{
		{"maxRounds", ToolBudgets{MaxRounds: -1}, "maxRounds"},
		{"maxToolCalls", ToolBudgets{MaxToolCalls: -1}, "maxToolCalls"},
		{"maxSubagents", ToolBudgets{MaxSubagents: -1}, "maxSubagents"},
		{"maxParallelSubagents", ToolBudgets{MaxParallelSubagents: -1}, "maxParallelSubagents"},
		{"bashTimeoutSec negative", ToolBudgets{BashTimeoutSec: -1}, "bashTimeoutSec"},
		{"bashTimeoutSec over", ToolBudgets{BashTimeoutSec: MaxBashTimeoutSec + 1}, "bashTimeoutSec"},
	}
	for _, tc := range cases {
		err := ValidateToolBudgets(tc.b)
		require.Error(t, err, tc.name)
		assert.Contains(t, err.Error(), tc.want, tc.name)
	}
}

func TestToolBudgets_EncodeDecodeRoundTrip(t *testing.T) {
	encoded, err := EncodeToolBudgets(ToolBudgets{MaxRounds: 3, MaxToolCalls: 40, BashTimeoutSec: MaxBashTimeoutSec + 1})
	require.NoError(t, err)
	// 编码前先归一化：超时被夹到上限。
	got := DecodeToolBudgets(encoded)
	assert.Equal(t, 3, got.MaxRounds)
	assert.Equal(t, 40, got.MaxToolCalls)
	assert.Equal(t, MaxBashTimeoutSec, got.BashTimeoutSec)

	// 空串与 "null" 都降级成零值（不限），而不是报错。
	assert.Equal(t, ToolBudgets{}, DecodeToolBudgets(""))
	assert.Equal(t, ToolBudgets{}, DecodeToolBudgets("null"))
	// 读不出来的值同样降级成零值。
	assert.Equal(t, ToolBudgets{}, DecodeToolBudgets("{not json"))
}

func TestToolPolicy_WithBudgetsOverridesAgentColumns(t *testing.T) {
	p := ToolPolicy{
		Allow:                []string{CapFSRead},
		MaxRounds:            1,
		MaxToolCalls:         2,
		MaxSubagents:         3,
		MaxParallelSubagents: 4,
		BashTimeoutSec:       5,
	}
	b := ToolBudgets{MaxRounds: 10, MaxToolCalls: 20, MaxSubagents: 30, MaxParallelSubagents: 40, BashTimeoutSec: 50}
	got := p.WithBudgets(b)
	// 预算以框架为准：专家行上的旧值被整体覆盖。
	assert.Equal(t, 10, got.MaxRounds)
	assert.Equal(t, 20, got.MaxToolCalls)
	assert.Equal(t, 30, got.MaxSubagents)
	assert.Equal(t, 40, got.MaxParallelSubagents)
	assert.Equal(t, 50, got.BashTimeoutSec)
	// 能力位不是预算，原样保留。
	assert.Equal(t, []string{CapFSRead}, got.Allow)
	// 原值不被改动。
	assert.Equal(t, 1, p.MaxRounds)
}

func TestToolPolicy_BudgetsReadsTheFiveKnobs(t *testing.T) {
	p := ToolPolicy{MaxRounds: 1, MaxToolCalls: 2, MaxSubagents: 3, MaxParallelSubagents: 4, BashTimeoutSec: 5}
	assert.Equal(t, ToolBudgets{MaxRounds: 1, MaxToolCalls: 2, MaxSubagents: 3, MaxParallelSubagents: 4, BashTimeoutSec: 5}, p.Budgets())
}
