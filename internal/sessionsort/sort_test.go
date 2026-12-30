package sessionsort_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
	"clawbench/internal/sessionsort"
)

func TestNormalizeSessionSortMode(t *testing.T) {
	assert.Equal(t, sessionsort.SessionSortCreated, sessionsort.NormalizeSessionSortMode(sessionsort.SessionSortCreated))
	assert.Equal(t, sessionsort.SessionSortManual, sessionsort.NormalizeSessionSortMode(sessionsort.SessionSortManual))
	// Empty / unknown / legacy all fall back to recent.
	assert.Equal(t, sessionsort.SessionSortRecent, sessionsort.NormalizeSessionSortMode(""))
	assert.Equal(t, sessionsort.SessionSortRecent, sessionsort.NormalizeSessionSortMode("bogus"))
}

func TestSessionListOrderBy_RecentAndCreated(t *testing.T) {
	assert.Equal(t,
		"s.pinned DESC, s.updated_at DESC, s.id DESC",
		sessionsort.SessionListOrderBy(sessionsort.SessionSortSpec{Mode: sessionsort.SessionSortRecent}, true))
	assert.Equal(t,
		"s.pinned DESC, s.created_at DESC, s.id DESC",
		sessionsort.SessionListOrderBy(sessionsort.SessionSortSpec{Mode: sessionsort.SessionSortCreated}, true))
	// Unknown mode behaves as recent.
	assert.Equal(t,
		"s.pinned DESC, s.updated_at DESC, s.id DESC",
		sessionsort.SessionListOrderBy(sessionsort.SessionSortSpec{Mode: "bogus"}, true))
}

func TestSessionListOrderBy_EmptyLastAddsTheEmptyKey(t *testing.T) {
	got := sessionsort.SessionListOrderBy(
		sessionsort.SessionSortSpec{Mode: sessionsort.SessionSortRecent, EmptyLast: true}, true)
	assert.Equal(t,
		"s.pinned DESC, "+sessionsort.SessionEmptyExpr+" ASC, s.updated_at DESC, s.id DESC", got)
}

func TestSessionListOrderBy_ManualWithAndWithoutDragOrder(t *testing.T) {
	// Project list: drag order leads, then activity.
	assert.Equal(t,
		"s.pinned DESC, s.sort_order ASC, s.updated_at DESC, s.id DESC",
		sessionsort.SessionListOrderBy(sessionsort.SessionSortSpec{Mode: sessionsort.SessionSortManual}, true))
	// Global list has no per-project drag order: manual falls back to activity.
	assert.Equal(t,
		"s.pinned DESC, s.updated_at DESC, s.id DESC",
		sessionsort.SessionListOrderBy(sessionsort.SessionSortSpec{Mode: sessionsort.SessionSortManual}, false))
}

func TestSessionListOrderBy_LegacyFollowsTheSwitch(t *testing.T) {
	orig := model.ChatSessionSortRecent
	t.Cleanup(func() { model.ChatSessionSortRecent = orig })

	model.ChatSessionSortRecent = false
	assert.Equal(t,
		"s.pinned DESC, s.sort_order ASC, s.created_at DESC, s.id DESC",
		sessionsort.SessionListOrderBy(sessionsort.SessionSortSpec{Mode: sessionsort.SessionSortLegacy}, true))

	model.ChatSessionSortRecent = true
	assert.Equal(t,
		"s.pinned DESC, s.sort_order ASC, s.updated_at DESC, s.id DESC",
		sessionsort.SessionListOrderBy(sessionsort.SessionSortSpec{Mode: sessionsort.SessionSortLegacy}, true))
}

func TestSessionListCursorPredicate_MissingKeysReportFalse(t *testing.T) {
	pinned, empty, sortOrder := true, false, 3
	base := sessionsort.SessionSortSpec{
		Mode:            sessionsort.SessionSortManual,
		EmptyLast:       true,
		Cursor:          "2025-01-01 00:00:00",
		CursorID:        "sess-1",
		CursorPinned:    &pinned,
		CursorEmpty:     &empty,
		CursorSortOrder: &sortOrder,
	}

	// Each key is required; dropping any one makes the predicate incomplete so
	// the caller keeps its legacy timestamp-only predicate.
	noPinned := base
	noPinned.CursorPinned = nil
	_, _, ok := sessionsort.SessionListCursorPredicate(noPinned, true)
	assert.False(t, ok, "pinned key missing")

	noEmpty := base
	noEmpty.CursorEmpty = nil
	_, _, ok = sessionsort.SessionListCursorPredicate(noEmpty, true)
	assert.False(t, ok, "empty key missing")

	noOrder := base
	noOrder.CursorSortOrder = nil
	_, _, ok = sessionsort.SessionListCursorPredicate(noOrder, true)
	assert.False(t, ok, "sort_order key missing")

	noCursor := base
	noCursor.Cursor = ""
	_, _, ok = sessionsort.SessionListCursorPredicate(noCursor, true)
	assert.False(t, ok, "timestamp cursor missing")

	noID := base
	noID.CursorID = ""
	_, _, ok = sessionsort.SessionListCursorPredicate(noID, true)
	assert.False(t, ok, "id cursor missing")

	// With every key present the predicate is built.
	cond, args, ok := sessionsort.SessionListCursorPredicate(base, true)
	require.True(t, ok)
	assert.Contains(t, cond, "s.pinned < ?")
	// 5 keys, each appearing twice in the nested predicate except the innermost.
	assert.Len(t, args, 9)
}

func TestSessionListCursorPredicate_GlobalHasNoSortOrderKey(t *testing.T) {
	// The global list has no drag order, so sort_order is not a key: the
	// cursor's sort_order is never consulted and a missing one is fine.
	pinned, empty := false, true
	spec := sessionsort.SessionSortSpec{
		Mode:         sessionsort.SessionSortManual,
		EmptyLast:    true,
		Cursor:       "2025-01-01 00:00:00",
		CursorID:     "sess-1",
		CursorPinned: &pinned,
		CursorEmpty:  &empty,
	}
	cond, args, ok := sessionsort.SessionListCursorPredicate(spec, false)
	require.True(t, ok)
	assert.NotContains(t, cond, "s.sort_order")
	assert.Len(t, args, 7)
}

func TestSessionListCursorPredicate_DirectionFollowsDesc(t *testing.T) {
	// Descending key (pinned, timestamp, id) uses `<`, ascending (empty,
	// sort_order) uses `>`.
	pinned, empty, sortOrder := true, false, 0
	spec := sessionsort.SessionSortSpec{
		Mode:            sessionsort.SessionSortManual,
		EmptyLast:       true,
		Cursor:          "2025-01-01 00:00:00",
		CursorID:        "sess-1",
		CursorPinned:    &pinned,
		CursorEmpty:     &empty,
		CursorSortOrder: &sortOrder,
	}
	cond, _, ok := sessionsort.SessionListCursorPredicate(spec, true)
	require.True(t, ok)
	assert.Contains(t, cond, "s.pinned < ?")
	assert.Contains(t, cond, sessionsort.SessionEmptyExpr+" > ?")
	assert.Contains(t, cond, "s.sort_order > ?")
	assert.Contains(t, cond, "s.updated_at < ?")
	assert.Contains(t, cond, "s.id < ?")
}

func TestSessionCursorColumn(t *testing.T) {
	orig := model.ChatSessionSortRecent
	t.Cleanup(func() { model.ChatSessionSortRecent = orig })

	model.ChatSessionSortRecent = false
	assert.Equal(t, "created_at", sessionsort.SessionCursorColumn(sessionsort.SessionSortSpec{Mode: sessionsort.SessionSortLegacy}))
	model.ChatSessionSortRecent = true
	assert.Equal(t, "updated_at", sessionsort.SessionCursorColumn(sessionsort.SessionSortSpec{Mode: sessionsort.SessionSortLegacy}))

	assert.Equal(t, "created_at", sessionsort.SessionCursorColumn(sessionsort.SessionSortSpec{Mode: sessionsort.SessionSortCreated}))
	assert.Equal(t, "updated_at", sessionsort.SessionCursorColumn(sessionsort.SessionSortSpec{Mode: sessionsort.SessionSortRecent}))
}

func TestOrderColumn(t *testing.T) {
	orig := model.ChatSessionSortRecent
	t.Cleanup(func() { model.ChatSessionSortRecent = orig })

	model.ChatSessionSortRecent = false
	assert.Equal(t, "s.created_at", sessionsort.OrderColumn())
	model.ChatSessionSortRecent = true
	assert.Equal(t, "s.updated_at", sessionsort.OrderColumn())
}

func TestBoolToInt(t *testing.T) {
	assert.Equal(t, 1, sessionsort.BoolToInt(true))
	assert.Equal(t, 0, sessionsort.BoolToInt(false))
}
