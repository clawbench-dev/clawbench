package service_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"
)

// addUserMessage writes one finalized user message so the session stops being
// "empty" (empty = no chat_history rows at all).
func addUserMessage(t *testing.T, projectPath, sessionID string) {
	t.Helper()
	_, err := service.AddChatMessage(projectPath, "claude", sessionID, "user", "hi", nil, false, "T")
	require.NoError(t, err)
}

func setSessionTimes(t *testing.T, sessionID, createdAt, updatedAt string) {
	t.Helper()
	_, err := store.UnsafeDBForTest().Exec(
		"UPDATE chat_sessions SET created_at = ?, updated_at = ? WHERE id = ?", createdAt, updatedAt, sessionID)
	require.NoError(t, err)
}

func idsOf(sessions []model.ChatSession) []string {
	out := make([]string, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, s.ID)
	}
	return out
}

// TestSessionSort_RecentAndCreated covers the two timestamp modes: recent puts
// the most recently active row first, created puts the newest row first.
func TestSessionSort_RecentAndCreated(t *testing.T) {
	setupDB(t)
	projectPath := "/test/sort-modes"

	older := helperCreateSession(t, projectPath, "claude", "Older")
	newer := helperCreateSession(t, projectPath, "claude", "Newer")
	setSessionTimes(t, older, "2025-01-01 00:00:00", "2025-03-01 00:00:00")
	setSessionTimes(t, newer, "2025-02-01 00:00:00", "2025-02-01 00:00:00")

	recent, err := service.GetSessions(projectPath, "", service.SessionSortSpec{Mode: service.SessionSortRecent})
	require.NoError(t, err)
	assert.Equal(t, []string{older, newer}, idsOf(recent), "recent: last activity first")

	created, err := service.GetSessions(projectPath, "", service.SessionSortSpec{Mode: service.SessionSortCreated})
	require.NoError(t, err)
	assert.Equal(t, []string{newer, older}, idsOf(created), "created: newest first")
}

// TestSessionSort_ManualUsesDragOrder covers the manual mode: the user's drag
// order wins, and rows sharing sort_order fall back to activity.
func TestSessionSort_ManualUsesDragOrder(t *testing.T) {
	setupDB(t)
	projectPath := "/test/sort-manual"

	a := helperCreateSession(t, projectPath, "claude", "A")
	b := helperCreateSession(t, projectPath, "claude", "B")
	c := helperCreateSession(t, projectPath, "claude", "C")
	setSessionTimes(t, a, "2025-01-01 00:00:00", "2025-01-01 00:00:00")
	setSessionTimes(t, b, "2025-01-02 00:00:00", "2025-01-02 00:00:00")
	setSessionTimes(t, c, "2025-01-03 00:00:00", "2025-01-03 00:00:00")
	require.NoError(t, service.ReorderSessions(projectPath, []string{b, c, a}))

	manual, err := service.GetSessions(projectPath, "", service.SessionSortSpec{Mode: service.SessionSortManual})
	require.NoError(t, err)
	assert.Equal(t, []string{b, c, a}, idsOf(manual))
}

// TestSessionSort_HideEmptyDropsPlaceholder covers the core requirement: a
// freshly created session with no messages is dropped from the list, and
// reappears once the first message lands.
func TestSessionSort_HideEmptyDropsPlaceholder(t *testing.T) {
	setupDB(t)
	projectPath := "/test/sort-hide-empty"

	old := helperCreateSession(t, projectPath, "claude", "Old")
	addUserMessage(t, projectPath, old)
	setSessionTimes(t, old, "2025-01-01 00:00:00", "2025-01-01 00:00:00")

	// The placeholder is the newest row — without the rule it would lead.
	placeholder := helperCreateSession(t, projectPath, "claude", "NewSession")
	setSessionTimes(t, placeholder, "2025-06-01 00:00:00", "2025-06-01 00:00:00")

	spec := service.SessionSortSpec{Mode: service.SessionSortRecent, HideEmpty: true}
	got, err := service.GetSessions(projectPath, "", spec)
	require.NoError(t, err)
	assert.Equal(t, []string{old}, idsOf(got), "empty session must be hidden")

	// The same rule in created mode and in manual mode.
	for _, mode := range []string{service.SessionSortCreated, service.SessionSortManual} {
		got, err = service.GetSessions(projectPath, "", service.SessionSortSpec{Mode: mode, HideEmpty: true})
		require.NoError(t, err)
		assert.Equal(t, []string{old}, idsOf(got), "mode %s: empty session must be hidden", mode)
	}

	// Without the switch the placeholder is still listed (no ordering change).
	got, err = service.GetSessions(projectPath, "", service.SessionSortSpec{Mode: service.SessionSortRecent})
	require.NoError(t, err)
	assert.Equal(t, []string{placeholder, old}, idsOf(got), "empty session stays listed when not hiding")

	// A first message makes it a real conversation again: it shows up again.
	addUserMessage(t, projectPath, placeholder)
	setSessionTimes(t, placeholder, "2025-06-01 00:00:00", "2025-07-01 00:00:00")
	got, err = service.GetSessions(projectPath, "", spec)
	require.NoError(t, err)
	assert.Equal(t, []string{placeholder, old}, idsOf(got), "a session with a message is no longer empty")
}

// TestSessionSort_HideEmptyDropsPinnedPlaceholder: pinned rows are a fixed
// block, but hiding an empty session applies to them too.
func TestSessionSort_HideEmptyDropsPinnedPlaceholder(t *testing.T) {
	setupDB(t)
	projectPath := "/test/sort-hide-empty-pinned"

	filled := helperCreateSession(t, projectPath, "claude", "Filled")
	addUserMessage(t, projectPath, filled)
	setSessionTimes(t, filled, "2025-01-01 00:00:00", "2025-01-01 00:00:00")
	placeholder := helperCreateSession(t, projectPath, "claude", "Placeholder")
	setSessionTimes(t, placeholder, "2025-02-01 00:00:00", "2025-02-01 00:00:00")
	require.NoError(t, service.UpdateSessionPinned(placeholder, true))

	got, err := service.GetSessions(projectPath, "",
		service.SessionSortSpec{Mode: service.SessionSortRecent, HideEmpty: true})
	require.NoError(t, err)
	assert.Equal(t, []string{filled}, idsOf(got), "a pinned empty session is hidden as well")
}

// TestSessionSortPaged_HideEmptyCursorWalksAllRows: with empties dropped the
// cursor is the plain (pinned, timestamp, id) key and every filled row is
// returned exactly once.
func TestSessionSortPaged_HideEmptyCursorWalksAllRows(t *testing.T) {
	setupDB(t)
	projectPath := "/test/sort-hide-empty-paged"

	filled := make([]string, 0, 3)
	for i := range 3 {
		id := helperCreateSession(t, projectPath, "claude", fmt.Sprintf("F%d", i))
		addUserMessage(t, projectPath, id)
		setSessionTimes(t, id, fmt.Sprintf("2025-01-%02d 00:00:00", i+1), fmt.Sprintf("2025-02-%02d 00:00:00", i+1))
		filled = append(filled, id)
	}
	for i := range 2 {
		id := helperCreateSession(t, projectPath, "claude", fmt.Sprintf("E%d", i))
		setSessionTimes(t, id, fmt.Sprintf("2025-03-%02d 00:00:00", i+1), fmt.Sprintf("2025-03-%02d 00:00:00", i+1))
	}

	seen := []string{}
	var cursor, cursorID string
	var cursorPinned *bool
	spec := service.SessionSortSpec{Mode: service.SessionSortRecent, HideEmpty: true}
	for range 5 {
		spec.Cursor, spec.CursorID = cursor, cursorID
		spec.CursorPinned = cursorPinned
		rows, hasMore, err := service.GetSessionsPaged(projectPath, "", 2, cursor, cursorID, nil, cursorPinned, "", spec)
		require.NoError(t, err)
		for _, r := range rows {
			seen = append(seen, r.ID)
		}
		if !hasMore {
			break
		}
		last := rows[len(rows)-1]
		cursor = last.UpdatedAt.Format("2006-01-02 15:04:05")
		cursorID = last.ID
		p := last.Pinned
		cursorPinned = &p
	}

	// Newest filled first; the two empty rows never appear.
	want := []string{filled[2], filled[1], filled[0]}
	assert.Equal(t, want, seen, "paging must cover every filled row exactly once and no empty row")
}

// TestSessionSortPaged_ManualCursorWalksAllRows covers manual mode's full
// keyset (pinned, sort_order, updated_at, id) across pages.
func TestSessionSortPaged_ManualCursorWalksAllRows(t *testing.T) {
	setupDB(t)
	projectPath := "/test/sort-manual-paged"

	ids := make([]string, 0, 5)
	for i := range 5 {
		id := helperCreateSession(t, projectPath, "claude", fmt.Sprintf("M%d", i))
		addUserMessage(t, projectPath, id)
		setSessionTimes(t, id, fmt.Sprintf("2025-01-%02d 00:00:00", i+1), fmt.Sprintf("2025-01-%02d 00:00:00", i+1))
		ids = append(ids, id)
	}
	// Drag order: 4, 2, 0, 3, 1
	require.NoError(t, service.ReorderSessions(projectPath, []string{ids[4], ids[2], ids[0], ids[3], ids[1]}))

	seen := []string{}
	var cursor, cursorID string
	var cursorPinned *bool
	var cursorSortOrder *int
	for range 6 {
		spec := service.SessionSortSpec{
			Mode:   service.SessionSortManual,
			Cursor: cursor, CursorID: cursorID,
			CursorPinned: cursorPinned, CursorSortOrder: cursorSortOrder,
		}
		rows, hasMore, err := service.GetSessionsPaged(projectPath, "", 2, cursor, cursorID, cursorSortOrder, cursorPinned, "", spec)
		require.NoError(t, err)
		for _, r := range rows {
			seen = append(seen, r.ID)
		}
		if !hasMore {
			break
		}
		last := rows[len(rows)-1]
		cursor = last.UpdatedAt.Format("2006-01-02 15:04:05")
		cursorID = last.ID
		p, so := last.Pinned, last.SortOrder
		cursorPinned, cursorSortOrder = &p, &so
	}
	assert.Equal(t, []string{ids[4], ids[2], ids[0], ids[3], ids[1]}, seen)
}

// TestSessionSortGlobal_HideEmpty covers the global list: empty sessions are
// dropped there too, and manual mode falls back to recent activity (there is
// no cross-project drag order).
func TestSessionSortGlobal_HideEmpty(t *testing.T) {
	setupDB(t)
	projA, projB := "/test/global-sort-a", "/test/global-sort-b"

	filled := helperCreateSession(t, projA, "claude", "Filled")
	addUserMessage(t, projA, filled)
	setSessionTimes(t, filled, "2025-01-01 00:00:00", "2025-01-01 00:00:00")
	placeholder := helperCreateSession(t, projB, "claude", "Placeholder")
	setSessionTimes(t, placeholder, "2025-06-01 00:00:00", "2025-06-01 00:00:00")

	spec := service.SessionSortSpec{Mode: service.SessionSortManual, HideEmpty: true}
	rows, _, err := service.GetGlobalSessionsPaged(10, "", "", nil, spec)
	require.NoError(t, err)
	assert.Equal(t, []string{filled}, idsOf(rows))
}

// TestSessionSortGlobal_GroupByProject covers the grouped global list: the
// caller's project leads, the other projects follow by most recent activity,
// and inside each group the chosen sort still applies (pinned first, then the
// mode's timestamp).
func TestSessionSortGlobal_GroupByProject(t *testing.T) {
	setupDB(t)
	cur, old, mid := "/test/group-cur", "/test/group-old", "/test/group-mid"
	curID, err := service.ProjectIDForPath(cur)
	require.NoError(t, err)

	// Current project: two rows, newer first.
	c1 := helperCreateSession(t, cur, "claude", "C1")
	c2 := helperCreateSession(t, cur, "claude", "C2")
	setSessionTimes(t, c1, "2025-01-01 00:00:00", "2025-01-01 00:00:00")
	setSessionTimes(t, c2, "2025-01-02 00:00:00", "2025-01-02 00:00:00")
	// Mid project: its newest activity beats the old project's.
	m1 := helperCreateSession(t, mid, "claude", "M1")
	setSessionTimes(t, m1, "2025-05-01 00:00:00", "2025-05-01 00:00:00")
	// Old project: one pinned row and one normal row.
	o1 := helperCreateSession(t, old, "claude", "O1")
	o2 := helperCreateSession(t, old, "claude", "O2")
	setSessionTimes(t, o1, "2025-02-01 00:00:00", "2025-02-01 00:00:00")
	setSessionTimes(t, o2, "2025-03-01 00:00:00", "2025-03-01 00:00:00")
	require.NoError(t, service.UpdateSessionPinned(o1, true))

	order, err := service.GlobalProjectOrder(curID)
	require.NoError(t, err)
	spec := service.SessionSortSpec{Mode: service.SessionSortRecent, ProjectOrder: order}
	rows, _, err := service.GetGlobalSessionsPaged(10, "", "", nil, spec)
	require.NoError(t, err)
	assert.Equal(t, []string{c2, c1, m1, o1, o2}, idsOf(rows),
		"current project first, then other projects by activity, pinned first inside a group")

	// Paging walks the same order exactly once.
	seen := []string{}
	var cursor, cursorID string
	var cursorPinned *bool
	var cursorProjectID *int64
	for range 5 {
		s := spec
		s.Cursor, s.CursorID = cursor, cursorID
		s.CursorPinned = cursorPinned
		s.CursorProjectID = cursorProjectID
		page, hasMore, err := service.GetGlobalSessionsPaged(2, cursor, cursorID, cursorPinned, s)
		require.NoError(t, err)
		for _, r := range page {
			seen = append(seen, r.ID)
		}
		if !hasMore {
			break
		}
		last := page[len(page)-1]
		cursor = last.UpdatedAt.Format("2006-01-02 15:04:05")
		cursorID = last.ID
		p := last.Pinned
		cursorPinned = &p
		pid := last.ProjectID
		cursorProjectID = &pid
	}
	assert.Equal(t, []string{c2, c1, m1, o1, o2}, seen, "grouped cursor covers every row exactly once")
}

// TestSessionSortGlobal_GroupedPagingSurvivesActivityChange is the regression
// guard for the frozen project order: a message sent to the current project
// while the user is on page 1 must NOT drop the rest of another project's
// rows from the following pages (the first version compared against a live
// MAX(updated_at) and lost whole groups).
func TestSessionSortGlobal_GroupedPagingSurvivesActivityChange(t *testing.T) {
	setupDB(t)
	cur, other := "/test/frozen-cur", "/test/frozen-other"
	curID, err := service.ProjectIDForPath(cur)
	require.NoError(t, err)

	c1 := helperCreateSession(t, cur, "claude", "C1")
	setSessionTimes(t, c1, "2025-01-01 00:00:00", "2025-01-01 00:00:00")
	o1 := helperCreateSession(t, other, "claude", "O1")
	o2 := helperCreateSession(t, other, "claude", "O2")
	o3 := helperCreateSession(t, other, "claude", "O3")
	setSessionTimes(t, o1, "2025-02-01 00:00:00", "2025-02-01 00:00:00")
	setSessionTimes(t, o2, "2025-02-02 00:00:00", "2025-02-02 00:00:00")
	setSessionTimes(t, o3, "2025-02-03 00:00:00", "2025-02-03 00:00:00")

	order, err := service.GlobalProjectOrder(curID)
	require.NoError(t, err)
	spec := service.SessionSortSpec{Mode: service.SessionSortRecent, ProjectOrder: order}

	page1, hasMore, err := service.GetGlobalSessionsPaged(2, "", "", nil, spec)
	require.NoError(t, err)
	require.True(t, hasMore)
	assert.Equal(t, []string{c1, o3}, idsOf(page1))

	// The user chats in the current project while scrolling: its activity
	// jumps past every other project. With a frozen order nothing changes.
	setSessionTimes(t, c1, "2025-01-01 00:00:00", "2025-09-01 00:00:00")

	last := page1[len(page1)-1]
	pid := last.ProjectID
	pinned := last.Pinned
	next := spec
	next.Cursor = last.UpdatedAt.Format("2006-01-02 15:04:05")
	next.CursorID = last.ID
	next.CursorPinned = &pinned
	next.CursorProjectID = &pid
	page2, hasMore, err := service.GetGlobalSessionsPaged(10, next.Cursor, next.CursorID, next.CursorPinned, next)
	require.NoError(t, err)
	assert.False(t, hasMore)
	assert.Equal(t, []string{o2, o1}, idsOf(page2), "the rest of the other project must still be reachable")
}

// TestSessionSortGlobal_GroupedCursorIncompleteRefused: a grouped page with a
// cursor that lacks the project id must be refused, not silently walked in the
// timestamp-only order (which skips rows).
func TestSessionSortGlobal_GroupedCursorIncompleteRefused(t *testing.T) {
	setupDB(t)
	proj := "/test/grouped-cursor-refused"
	id := helperCreateSession(t, proj, "claude", "S1")
	setSessionTimes(t, id, "2025-01-01 00:00:00", "2025-01-01 00:00:00")
	spec := service.SessionSortSpec{Mode: service.SessionSortRecent, ProjectOrder: []int64{1}}
	pinned := false
	_, _, err := service.GetGlobalSessionsPaged(2, "2025-01-01 00:00:00", id, &pinned, spec)
	require.ErrorIs(t, err, service.ErrIncompleteCursor)
}

// TestGlobalProjectOrder covers the frozen ranking itself: the caller's
// project first, the rest by newest activity, and unknown projects excluded.
func TestGlobalProjectOrder(t *testing.T) {
	setupDB(t)
	a, b, c := "/test/order-a", "/test/order-b", "/test/order-c"
	aID, err := service.ProjectIDForPath(a)
	require.NoError(t, err)
	bID, err := service.ProjectIDForPath(b)
	require.NoError(t, err)
	cID, err := service.ProjectIDForPath(c)
	require.NoError(t, err)

	// a is the current project but has the oldest activity.
	sa := helperCreateSession(t, a, "claude", "A")
	sb := helperCreateSession(t, b, "claude", "B")
	sc := helperCreateSession(t, c, "claude", "C")
	setSessionTimes(t, sa, "2025-01-01 00:00:00", "2025-01-01 00:00:00")
	setSessionTimes(t, sb, "2025-02-01 00:00:00", "2025-02-01 00:00:00")
	setSessionTimes(t, sc, "2025-03-01 00:00:00", "2025-03-01 00:00:00")

	order, err := service.GlobalProjectOrder(aID)
	require.NoError(t, err)
	assert.Equal(t, []int64{aID, cID, bID}, order)

	// Without a current project the order is pure recency.
	order, err = service.GlobalProjectOrder(0)
	require.NoError(t, err)
	assert.Equal(t, []int64{cID, bID, aID}, order)
}

// TestSessionSort_HideEmptyKeepsWorkflowRunSession: 工作流运行会话（主会话）是壳，
// 自己一条聊天记录都没有，但它背后关联一整次运行，**永远不算空** —— 开「隐藏空
// 会话」时它必须留在列表里（不然整条运行就凭空消失了）。
func TestSessionSort_HideEmptyKeepsWorkflowRunSession(t *testing.T) {
	setupDB(t)
	projectPath := "/test/sort-hide-empty-workflow"

	empty := helperCreateSession(t, projectPath, "claude", "Empty")
	setSessionTimes(t, empty, "2025-01-01 00:00:00", "2025-01-01 00:00:00")

	runSession, err := service.CreateSession(projectPath, "workflow", "流程运行", "", "", "workflow", store.SessionTypeWorkflow)
	require.NoError(t, err)
	setSessionTimes(t, runSession, "2025-02-01 00:00:00", "2025-02-01 00:00:00")
	require.Equal(t, 0, countChatRows(t, runSession), "主会话自己没有聊天记录")

	spec := service.SessionSortSpec{Mode: service.SessionSortRecent, HideEmpty: true}
	got, err := service.GetSessions(projectPath, "", spec)
	require.NoError(t, err)
	assert.Equal(t, []string{runSession}, idsOf(got), "空会话被藏，工作流运行会话保留")

	// 分页路径同理。
	rows, hasMore, err := service.GetSessionsPaged(projectPath, "", 10, "", "", nil, nil, "", spec)
	require.NoError(t, err)
	assert.False(t, hasMore)
	assert.Equal(t, []string{runSession}, idsOf(rows))
}

func countChatRows(t *testing.T, sessionID string) int {
	t.Helper()
	var n int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM chat_history WHERE session_id = ?", sessionID).Scan(&n))
	return n
}
