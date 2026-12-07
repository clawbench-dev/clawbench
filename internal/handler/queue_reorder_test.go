package handler

import (
	"net/http"
	"testing"

	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// queueTextsFor returns the queued texts in send order.
func queueTextsFor(t *testing.T, sessionID string) []string {
	t.Helper()
	msgs, err := service.GetQueuedMessages(sessionID)
	require.NoError(t, err)
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Text)
	}
	return out
}

func TestQueueReorderHandler_AppliesOrder(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-reorder-ok"
	createQueueSession(t, env, sessionID)
	for _, m := range []struct{ id, text string }{
		{"q-1", "first"}, {"q-2", "second"}, {"q-3", "third"},
	} {
		_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, m.text, nil, m.id, "")
		require.NoError(t, err)
	}

	req := newRequest(t, http.MethodPost, "/api/ai/queue/reorder?session_id="+sessionID,
		map[string]any{"queueIds": []string{"q-3", "q-1", "q-2"}})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueReorderHandler, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"reordered":true`)
	assert.Equal(t, []string{"third", "first", "second"}, queueTextsFor(t, sessionID))
}

// A stale list (the queue changed under the client) must be refused with 409
// and change nothing: a partial write would pin the wrong message to the next
// turn.
func TestQueueReorderHandler_StaleOrderIs409(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-reorder-stale"
	createQueueSession(t, env, sessionID)
	for _, m := range []struct{ id, text string }{
		{"q-1", "first"}, {"q-2", "second"},
	} {
		_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, m.text, nil, m.id, "")
		require.NoError(t, err)
	}

	req := newRequest(t, http.MethodPost, "/api/ai/queue/reorder?session_id="+sessionID,
		map[string]any{"queueIds": []string{"q-2", "q-1", "q-3"}})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueReorderHandler, req)

	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), `"reason":"stale"`)
	assert.Equal(t, []string{"first", "second"}, queueTextsFor(t, sessionID))
}

func TestQueueReorderHandler_RequiresSessionID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/ai/queue/reorder", map[string]any{"queueIds": []string{"q-1"}})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueReorderHandler, req)
	assertQueueErrorKey(t, w, http.StatusBadRequest, "SessionIdRequired")
}

func TestQueueReorderHandler_RejectsEmptyList(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-reorder-empty-body"
	createQueueSession(t, env, sessionID)

	req := newRequest(t, http.MethodPost, "/api/ai/queue/reorder?session_id="+sessionID,
		map[string]any{"queueIds": []string{}})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(QueueReorderHandler, req)
	assertQueueErrorKey(t, w, http.StatusBadRequest, "InvalidRequestBody")
}

func TestQueueReorderHandler_CrossProject_403(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID := "q-reorder-foreign"
	createQueueSession(t, env, sessionID)
	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sessionID, "queued", nil, "q-1", "")
	require.NoError(t, err)

	other := t.TempDir()
	req := newRequest(t, http.MethodPost, "/api/ai/queue/reorder?session_id="+sessionID,
		map[string]any{"queueIds": []string{"q-1"}})
	req = withProjectCookie(req, other)
	w := callHandler(QueueReorderHandler, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestQueueReorderHandler_MethodNotAllowed(t *testing.T) {
	req := newRequest(t, http.MethodGet, "/api/ai/queue/reorder", nil)
	w := callHandler(QueueReorderHandler, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}
