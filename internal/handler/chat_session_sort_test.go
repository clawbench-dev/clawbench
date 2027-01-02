package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/service"
	"clawbench/internal/store"
)

// TestServeSessions_SortParams covers the list API's sort=/hide_empty= wiring:
// the mode picks the ordering, hide_empty drops message-less sessions, and the
// response cursor carries every sort key for the next page.
func TestServeSessions_SortParams(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	older, err := service.CreateSession(env.ProjectDir, "claude", "Older", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", older, "user", "hi", nil, false, "T")
	require.NoError(t, err)
	placeholder, err := service.CreateSession(env.ProjectDir, "claude", "NewSession", "claude", "", "default", "chat")
	require.NoError(t, err)
	// Distinct timestamps: created_at ties within one second fall back to id
	// order and would make the assertions nondeterministic.
	_, err = store.WriteExec("UPDATE chat_sessions SET created_at = '2025-01-01 00:00:00', updated_at = '2025-03-01 00:00:00' WHERE id = ?", older)
	require.NoError(t, err)
	_, err = store.WriteExec("UPDATE chat_sessions SET created_at = '2025-02-01 00:00:00', updated_at = '2025-02-01 00:00:00' WHERE id = ?", placeholder)
	require.NoError(t, err)

	list := func(query string) ([]string, map[string]any) {
		req := newRequest(t, http.MethodGet, "/api/ai/sessions?limit=30"+query, nil)
		req = withProjectCookie(req, env.ProjectDir)
		w := callHandler(ServeSessions, req)
		assertOK(t, w)
		var page struct {
			Sessions []struct {
				ID      string `json:"id"`
				IsEmpty bool   `json:"isEmpty"`
			} `json:"sessions"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
		ids := make([]string, 0, len(page.Sessions))
		for _, s := range page.Sessions {
			ids = append(ids, s.ID)
		}
		raw := map[string]any{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		return ids, raw
	}

	// Default sort is created (newest first): the fresh placeholder leads.
	ids, raw := list("")
	assert.Equal(t, []string{placeholder, older}, ids, "default ordering is newest-created first")
	assert.Contains(t, raw, "nextCursorSortOrder", "cursor carries the manual sort order")
	assert.NotContains(t, raw, "nextCursorEmpty", "the empty flag is gone — empty sessions are filtered, not sorted")

	// sort=recent puts the session with a message first.
	ids, _ = list("&sort=recent")
	assert.Equal(t, []string{older, placeholder}, ids, "sort=recent orders by last activity")

	// hide_empty=1 drops the placeholder under every mode, and reports how many
	// sessions it hid (the footer banner's count).
	for _, q := range []string{"&sort=recent&hide_empty=1", "&sort=created&hide_empty=1", "&sort=manual&hide_empty=1"} {
		ids, raw := list(q)
		assert.Equal(t, []string{older}, ids, "hide_empty=1 must drop the placeholder (%s)", q)
		assert.Equal(t, float64(1), raw["hiddenEmptyCount"], "hide_empty=1 reports the hidden count (%s)", q)
	}
	// Without hide_empty the key is absent (no banner to render).
	_, raw = list("")
	assert.NotContains(t, raw, "hiddenEmptyCount", "hiddenEmptyCount only present when hide_empty=1")

	// The global endpoint accepts the same parameters.
	req := newRequest(t, http.MethodGet, "/api/ai/sessions/global?limit=30&sort=recent&hide_empty=1", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeGlobalSessions, req)
	assertOK(t, w)
	var gpage struct {
		Sessions []struct {
			ID string `json:"id"`
		} `json:"sessions"`
		HiddenEmptyCount *int `json:"hiddenEmptyCount"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &gpage))
	require.Len(t, gpage.Sessions, 1)
	assert.Equal(t, older, gpage.Sessions[0].ID, "global list honors hide_empty too")
	require.NotNil(t, gpage.HiddenEmptyCount, "global list reports the hidden count")
	assert.Equal(t, 1, *gpage.HiddenEmptyCount)
}

// TestServeGlobalSessions_GroupByProject covers the group_by_project=1 flag:
// the caller's project (cookie) leads, other projects follow, and the response
// cursor carries the frozen project order so the next page continues it.
func TestServeGlobalSessions_GroupByProject(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	otherDir := t.TempDir()
	otherID, err := service.CreateSession(otherDir, "claude", "Other", "claude", "", "default", "chat")
	require.NoError(t, err)
	localID, err := service.CreateSession(env.ProjectDir, "claude", "Local", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = store.WriteExec("UPDATE chat_sessions SET updated_at = '2025-06-01 00:00:00' WHERE id = ?", otherID)
	require.NoError(t, err)
	_, err = store.WriteExec("UPDATE chat_sessions SET updated_at = '2025-01-01 00:00:00' WHERE id = ?", localID)
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/ai/sessions/global?limit=1&group_by_project=1", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeGlobalSessions, req)
	assertOK(t, w)
	var page struct {
		Sessions []struct {
			ID string `json:"id"`
		} `json:"sessions"`
		HasMore              bool   `json:"hasMore"`
		NextCursor           string `json:"nextCursor"`
		NextCursorID         string `json:"nextCursorId"`
		NextCursorProjectID  int64  `json:"nextCursorProjectId"`
		NextCursorProjectOrd string `json:"nextCursorProjectOrder"`
		NextCursorPin        int    `json:"nextCursorPinned"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	require.Len(t, page.Sessions, 1)
	assert.Equal(t, localID, page.Sessions[0].ID, "the caller's project leads even with older activity")
	assert.True(t, page.HasMore)
	assert.NotZero(t, page.NextCursorProjectID)
	parts := strings.Split(page.NextCursorProjectOrd, ",")
	require.Len(t, parts, 2, "the cursor carries the frozen project ranking")
	assert.Equal(t, strconv.FormatInt(page.NextCursorProjectID, 10), parts[0], "the caller's project ranks first")
	order := page.NextCursorProjectOrd
	req2 := newRequest(t, http.MethodGet, "/api/ai/sessions/global?limit=1&group_by_project=1&cursor="+url.QueryEscape(page.NextCursor)+
		"&cursor_id="+url.QueryEscape(page.NextCursorID)+
		"&cursor_pinned="+strconv.Itoa(page.NextCursorPin)+
		"&cursor_project_id="+strconv.FormatInt(page.NextCursorProjectID, 10)+
		"&cursor_project_order="+url.QueryEscape(order), nil)
	req2 = withProjectCookie(req2, env.ProjectDir)
	w2 := callHandler(ServeGlobalSessions, req2)
	assertOK(t, w2)
	var page2 struct {
		Sessions []struct {
			ID string `json:"id"`
		} `json:"sessions"`
		HasMore bool `json:"hasMore"`
	}
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &page2))
	require.Len(t, page2.Sessions, 1)
	assert.Equal(t, otherID, page2.Sessions[0].ID, "the next page moves on to the other project")
	assert.False(t, page2.HasMore)
}

// TestServeGlobalSessions_GroupedPagingNotAffectedByNewMessage: chatting in
// the current project between pages must not drop the rest of the list.
func TestServeGlobalSessions_GroupedPagingNotAffectedByNewMessage(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	otherDir := t.TempDir()
	otherA, err := service.CreateSession(otherDir, "claude", "Other A", "claude", "", "default", "chat")
	require.NoError(t, err)
	otherB, err := service.CreateSession(otherDir, "claude", "Other B", "claude", "", "default", "chat")
	require.NoError(t, err)
	localID, err := service.CreateSession(env.ProjectDir, "claude", "Local", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = store.WriteExec("UPDATE chat_sessions SET updated_at = '2025-06-01 00:00:00' WHERE id = ?", otherA)
	require.NoError(t, err)
	_, err = store.WriteExec("UPDATE chat_sessions SET updated_at = '2025-05-01 00:00:00' WHERE id = ?", otherB)
	require.NoError(t, err)
	_, err = store.WriteExec("UPDATE chat_sessions SET updated_at = '2025-01-01 00:00:00' WHERE id = ?", localID)
	require.NoError(t, err)

	get := func(q string) (ids []string, raw map[string]any) {
		req := newRequest(t, http.MethodGet, "/api/ai/sessions/global?"+q, nil)
		req = withProjectCookie(req, env.ProjectDir)
		w := callHandler(ServeGlobalSessions, req)
		assertOK(t, w)
		var page struct {
			Sessions []struct {
				ID string `json:"id"`
			} `json:"sessions"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		for _, s := range page.Sessions {
			ids = append(ids, s.ID)
		}
		return ids, raw
	}

	ids, raw := get("limit=2&group_by_project=1&sort=recent")
	require.Equal(t, []string{localID, otherA}, ids)
	// A message in the current project bumps its activity past everything.
	_, err = store.WriteExec("UPDATE chat_sessions SET updated_at = '2025-09-01 00:00:00' WHERE id = ?", localID)
	require.NoError(t, err)

	order := fmt.Sprint(raw["nextCursorProjectOrder"])
	ids2, _ := get("limit=2&group_by_project=1&sort=recent&cursor=" + url.QueryEscape(fmt.Sprint(raw["nextCursor"])) +
		"&cursor_id=" + url.QueryEscape(fmt.Sprint(raw["nextCursorId"])) +
		"&cursor_pinned=0" +
		"&cursor_project_id=" + fmt.Sprint(raw["nextCursorProjectId"]) +
		"&cursor_project_order=" + url.QueryEscape(order))
	assert.Equal(t, []string{otherB}, ids2, "the remaining row must still be reachable")
}
