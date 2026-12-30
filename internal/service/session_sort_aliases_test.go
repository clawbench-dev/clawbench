package service

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"clawbench/internal/sessionsort"
)

// 这些转发函数是调用方零改动的门面（实现在 internal/sessionsort）。每条都得
// 真的走一遍：它们的覆盖率只算在 service 包自己头上，转发的分支没被调用就是
// 差异覆盖率门槛上的红行。
func TestSessionSortAliasesForward(t *testing.T) {
	assert.Equal(t, sessionsort.SessionSortRecent, NormalizeSessionSortMode("bogus"))
	assert.Equal(t, sessionsort.SessionSortManual, NormalizeSessionSortMode(SessionSortManual))
	assert.Equal(t, SessionSortRecent, sessionsort.SessionSortRecent)
	assert.Equal(t, SessionSortCreated, sessionsort.SessionSortCreated)
	assert.Equal(t, SessionSortLegacy, sessionsort.SessionSortLegacy)

	recent := SessionSortSpec{Mode: SessionSortRecent}
	assert.Equal(t,
		sessionsort.SessionListOrderBy(recent, true),
		sessionListOrderBy(recent, true))
	assert.Equal(t, "updated_at", SessionCursorColumn(recent))
	// sessionOrderColumn 走的是 chat.session_sort_recent 开关，默认关 → created_at。
	assert.Equal(t, "s.created_at", sessionOrderColumn())
	assert.Equal(t, 1, boolToInt(true))
	assert.Equal(t, 0, boolToInt(false))

	// sessionEmptyExpr 是转发过来的常量，与实现包一致。
	assert.Equal(t, sessionsort.SessionEmptyExpr, sessionEmptyExpr)

	// 游标键缺失时转发出去仍是「不完整」，调用方据此回落到旧的时间戳谓词。
	_, _, ok := sessionListCursorPredicate(SessionSortSpec{Mode: SessionSortRecent}, true)
	assert.False(t, ok)

	pinned, empty := true, false
	spec := SessionSortSpec{
		Mode: SessionSortRecent, EmptyLast: true,
		Cursor: "2025-01-01 00:00:00", CursorID: "s1",
		CursorPinned: &pinned, CursorEmpty: &empty,
	}
	cond, args, ok := sessionListCursorPredicate(spec, true)
	assert.True(t, ok)
	assert.NotEmpty(t, cond)
	assert.NotEmpty(t, args)
}

// WorkflowNodeTargets 是 internal/wfhistory 的转发门面；调用方在 handler，
// 这里直接走一遍，保证转发函数自身也被执行（差异覆盖率按包算）。
func TestWorkflowNodeTargetsAliasForwards(t *testing.T) {
	// 没有库就返回空表（降级路径），不 panic。
	assert.Empty(t, WorkflowNodeTargets(nil))
	assert.Empty(t, WorkflowNodeTargets([]string{"no-such-node-session"}))
}
