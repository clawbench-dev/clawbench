package handler

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/service"
	"clawbench/internal/store"
)

// TestServeSessions_SortParams covers the list API's sort=/empty_last= wiring:
// the mode picks the ordering, empty_last sinks message-less sessions, and the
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
	// Last row of the created page is `older` (has a message) → flag 0.
	assert.Equal(t, float64(0), raw["nextCursorEmpty"], "cursor carries the empty flag of the last row")
	assert.Contains(t, raw, "nextCursorSortOrder", "cursor carries the manual sort order")

	// sort=recent puts the session with a message first.
	ids, _ = list("&sort=recent")
	assert.Equal(t, []string{older, placeholder}, ids, "sort=recent orders by last activity")

	// empty_last=1 sinks the placeholder under every mode.
	for _, q := range []string{"&sort=recent&empty_last=1", "&sort=created&empty_last=1", "&sort=manual&empty_last=1"} {
		ids, _ = list(q)
		assert.Equal(t, []string{older, placeholder}, ids, "empty_last=1 must sink the placeholder (%s)", q)
	}

	// The global endpoint accepts the same parameters.
	req := newRequest(t, http.MethodGet, "/api/ai/sessions/global?limit=30&sort=recent&empty_last=1", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeGlobalSessions, req)
	assertOK(t, w)
	var gpage struct {
		Sessions []struct {
			ID string `json:"id"`
		} `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &gpage))
	require.Len(t, gpage.Sessions, 2)
	assert.Equal(t, older, gpage.Sessions[0].ID, "global list honours empty_last too")
}
