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

// TestSessionSort_EmptyLastSinksPlaceholder covers the core requirement: a
// freshly created session with no messages sinks below every conversation that
// has content, and returns to its normal place once the first message lands.
func TestSessionSort_EmptyLastSinksPlaceholder(t *testing.T) {
	setupDB(t)
	projectPath := "/test/sort-empty"

	old := helperCreateSession(t, projectPath, "claude", "Old")
	addUserMessage(t, projectPath, old)
	setSessionTimes(t, old, "2025-01-01 00:00:00", "2025-01-01 00:00:00")

	// The placeholder is the newest row — without the rule it would lead.
	placeholder := helperCreateSession(t, projectPath, "claude", "NewSession")
	setSessionTimes(t, placeholder, "2025-06-01 00:00:00", "2025-06-01 00:00:00")

	spec := service.SessionSortSpec{Mode: service.SessionSortRecent, EmptyLast: true}
	got, err := service.GetSessions(projectPath, "", spec)
	require.NoError(t, err)
	assert.Equal(t, []string{old, placeholder}, idsOf(got), "empty session must sink to the bottom")
	assert.True(t, got[1].IsEmpty, "the placeholder must be flagged empty")

	// The same rule in created mode and in manual mode.
	for _, mode := range []string{service.SessionSortCreated, service.SessionSortManual} {
		got, err = service.GetSessions(projectPath, "", service.SessionSortSpec{Mode: mode, EmptyLast: true})
		require.NoError(t, err)
		assert.Equal(t, []string{old, placeholder}, idsOf(got), "mode %s: empty session must sink", mode)
	}

	// A first message makes it a real conversation again: it leads by activity.
	addUserMessage(t, projectPath, placeholder)
	setSessionTimes(t, placeholder, "2025-06-01 00:00:00", "2025-07-01 00:00:00")
	got, err = service.GetSessions(projectPath, "", spec)
	require.NoError(t, err)
	assert.Equal(t, []string{placeholder, old}, idsOf(got), "a session with a message is no longer empty")
	assert.False(t, got[0].IsEmpty)
}

// TestSessionSort_EmptyLastPinnedStaysOnTop: pinned rows are a fixed block —
// the empty rule sorts within a pinned group, never above it.
func TestSessionSort_EmptyLastPinnedStaysOnTop(t *testing.T) {
	setupDB(t)
	projectPath := "/test/sort-empty-pinned"

	filled := helperCreateSession(t, projectPath, "claude", "Filled")
	addUserMessage(t, projectPath, filled)
	setSessionTimes(t, filled, "2025-01-01 00:00:00", "2025-01-01 00:00:00")
	placeholder := helperCreateSession(t, projectPath, "claude", "Placeholder")
	setSessionTimes(t, placeholder, "2025-02-01 00:00:00", "2025-02-01 00:00:00")
	require.NoError(t, service.UpdateSessionPinned(placeholder, true))

	got, err := service.GetSessions(projectPath, "",
		service.SessionSortSpec{Mode: service.SessionSortRecent, EmptyLast: true})
	require.NoError(t, err)
	assert.Equal(t, []string{placeholder, filled}, idsOf(got), "a pinned empty session stays in the pinned block")
}

// TestSessionSortPaged_EmptyLastCursorWalksAllRows: the keyset cursor must
// carry the empty flag, or page 2 would repeat the empty rows of page 1.
func TestSessionSortPaged_EmptyLastCursorWalksAllRows(t *testing.T) {
	setupDB(t)
	projectPath := "/test/sort-empty-paged"

	filled := []string{}
	for i := range 3 {
		id := helperCreateSession(t, projectPath, "claude", fmt.Sprintf("F%d", i))
		addUserMessage(t, projectPath, id)
		setSessionTimes(t, id, fmt.Sprintf("2025-01-%02d 00:00:00", i+1), fmt.Sprintf("2025-02-%02d 00:00:00", i+1))
		filled = append(filled, id)
	}
	empties := []string{}
	for i := range 2 {
		id := helperCreateSession(t, projectPath, "claude", fmt.Sprintf("E%d", i))
		setSessionTimes(t, id, fmt.Sprintf("2025-03-%02d 00:00:00", i+1), fmt.Sprintf("2025-03-%02d 00:00:00", i+1))
		empties = append(empties, id)
	}

	spec := service.SessionSortSpec{Mode: service.SessionSortRecent, EmptyLast: true}
	seen := []string{}
	var cursor, cursorID string
	var cursorPinned *bool
	var cursorEmpty *bool
	for page := 0; page < 5; page++ {
		spec.Cursor, spec.CursorID = cursor, cursorID
		spec.CursorPinned, spec.CursorEmpty = cursorPinned, cursorEmpty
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
		e := last.IsEmpty
		cursorPinned, cursorEmpty = &p, &e
	}

	// Newest filled first, then the empties (newest first among themselves).
	want := []string{filled[2], filled[1], filled[0], empties[1], empties[0]}
	assert.Equal(t, want, seen, "paging with the empty-aware cursor must cover every row exactly once, empty last")
}

// TestSessionSortPaged_ManualCursorWalksAllRows covers manual mode's full
// keyset (pinned, empty, sort_order, updated_at, id) across pages.
func TestSessionSortPaged_ManualCursorWalksAllRows(t *testing.T) {
	setupDB(t)
	projectPath := "/test/sort-manual-paged"

	ids := []string{}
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
	var cursorPinned, cursorEmpty *bool
	var cursorSortOrder *int
	for page := 0; page < 6; page++ {
		spec := service.SessionSortSpec{
			Mode: service.SessionSortManual, EmptyLast: true,
			Cursor: cursor, CursorID: cursorID,
			CursorPinned: cursorPinned, CursorEmpty: cursorEmpty, CursorSortOrder: cursorSortOrder,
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
		p, e, so := last.Pinned, last.IsEmpty, last.SortOrder
		cursorPinned, cursorEmpty, cursorSortOrder = &p, &e, &so
	}
	assert.Equal(t, []string{ids[4], ids[2], ids[0], ids[3], ids[1]}, seen)
}

// TestSessionSortGlobal_EmptyLast covers the global list: the empty rule
// applies there too, and manual mode falls back to recent activity (there is
// no cross-project drag order).
func TestSessionSortGlobal_EmptyLast(t *testing.T) {
	setupDB(t)
	projA, projB := "/test/global-sort-a", "/test/global-sort-b"

	filled := helperCreateSession(t, projA, "claude", "Filled")
	addUserMessage(t, projA, filled)
	setSessionTimes(t, filled, "2025-01-01 00:00:00", "2025-01-01 00:00:00")
	placeholder := helperCreateSession(t, projB, "claude", "Placeholder")
	setSessionTimes(t, placeholder, "2025-06-01 00:00:00", "2025-06-01 00:00:00")

	spec := service.SessionSortSpec{Mode: service.SessionSortManual, EmptyLast: true}
	rows, _, err := service.GetGlobalSessionsPaged(10, "", "", nil, spec)
	require.NoError(t, err)
	assert.Equal(t, []string{filled, placeholder}, idsOf(rows))
}
