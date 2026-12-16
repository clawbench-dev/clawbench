package handler

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/store"

	"clawbench/internal/model"
	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── ServeForkSession: POST /api/ai/session/fork ────────────────────────

func TestServeForkSession_NormalFlow(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Create a source session with messages
	sessID, err := service.CreateSession(env.ProjectDir, "claude", "Original", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "user", "Hello", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "assistant", "Hi!", nil, false, "")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]string{"sessionId": sessID})
	req = withProjectCookie(req, env.ProjectDir)
	req.AddCookie(&http.Cookie{Name: model.ScopedCookieName("chat_session_id"), Value: sessID})

	w := callHandler(ServeForkSession, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.True(t, result["ok"].(bool))
	assert.NotEmpty(t, result["sessionId"])
	assert.NotEqual(t, sessID, result["sessionId"])
	assert.NotNil(t, result["sessionCount"])

	// Verify forked session title has 🔀 prefix
	newSessID := result["sessionId"].(string)
	title, err := service.GetSessionTitle(newSessID)
	require.NoError(t, err)
	assert.Contains(t, title, "🔀")
}

func TestServeForkSession_MethodNotAllowed(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/ai/session/fork", nil)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ServeForkSession, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeForkSession_MissingSessionID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]string{})
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ServeForkSession, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeForkSession_WithAgentID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Register an agent so resolveAgentConfig succeeds
	model.Agents["codebuddy"] = &model.Agent{ID: "codebuddy", Backend: "codebuddy"}
	t.Cleanup(func() { delete(model.Agents, "codebuddy") })

	sessID, err := service.CreateSession(env.ProjectDir, "claude", "Original", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "user", "Hello", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "assistant", "Hi!", nil, false, "")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]any{"sessionId": sessID, "agentId": "codebuddy"})
	req = withProjectCookie(req, env.ProjectDir)
	req.AddCookie(&http.Cookie{Name: model.ScopedCookieName("chat_session_id"), Value: sessID})

	w := callHandler(ServeForkSession, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.True(t, result["ok"].(bool))

	// Verify the forked session has the override agent
	newSessID := result["sessionId"].(string)
	var agentID string
	err = store.UnsafeDBForTest().QueryRow("SELECT agent_id FROM chat_sessions WHERE id = ?", newSessID).Scan(&agentID)
	require.NoError(t, err)
	assert.Equal(t, "codebuddy", agentID)
}

func TestServeForkSession_InvalidAgentID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessID, err := service.CreateSession(env.ProjectDir, "claude", "Original", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "user", "Hello", nil, false, "")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]any{"sessionId": sessID, "agentId": "nonexistent-agent"})
	req = withProjectCookie(req, env.ProjectDir)
	req.AddCookie(&http.Cookie{Name: model.ScopedCookieName("chat_session_id"), Value: sessID})

	w := callHandler(ServeForkSession, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// A fork with an explicit DISABLED agent override creates a new session, so it
// must be rejected like the other new-entry paths (the picker hides disabled
// agents, but the server is the authoritative gate).
func TestServeForkSession_DisabledAgentID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	model.Agents["disabled-agent"] = &model.Agent{ID: "disabled-agent", Backend: "codebuddy", Disabled: true}
	t.Cleanup(func() { delete(model.Agents, "disabled-agent") })

	sessID, err := service.CreateSession(env.ProjectDir, "claude", "Original", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "user", "Hello", nil, false, "")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]any{"sessionId": sessID, "agentId": "disabled-agent"})
	req = withProjectCookie(req, env.ProjectDir)
	req.AddCookie(&http.Cookie{Name: model.ScopedCookieName("chat_session_id"), Value: sessID})

	w := callHandler(ServeForkSession, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "AgentDisabled", resp["msgKey"])
}

func TestServeForkSession_SessionNotFound(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]string{"sessionId": "nonexistent"})
	req = withProjectCookie(req, env.ProjectDir)
	req.AddCookie(&http.Cookie{Name: model.ScopedCookieName("chat_session_id"), Value: "nonexistent"})

	w := callHandler(ServeForkSession, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServeForkSession_UsesCookieSessionID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessID, err := service.CreateSession(env.ProjectDir, "claude", "Original", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "user", "Hello", nil, false, "")
	require.NoError(t, err)

	// No sessionId in body, but cookie is set
	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]string{})
	req = withProjectCookie(req, env.ProjectDir)
	req.AddCookie(&http.Cookie{Name: model.ScopedCookieName("chat_session_id"), Value: sessID})

	w := callHandler(ServeForkSession, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.True(t, result["ok"].(bool))
}

// TestServeForkSession_BodySessionIDWithoutCookie is a regression test for
// "分叉会话失败" reported after switching projects: ServeProject clears the
// chat_session_id cookie, so the next fork has a body sessionId but no cookie.
// The handler used to resolve the session id BEFORE decoding the body, so it
// returned 400 SessionIdRequired and the UI showed the generic fork-failure
// toast even though the client sent a valid sessionId.
func TestServeForkSession_BodySessionIDWithoutCookie(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessID, err := service.CreateSession(env.ProjectDir, "claude", "Original", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "user", "Hello", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "assistant", "Hi!", nil, false, "")
	require.NoError(t, err)

	// Body carries the sessionId; NO chat_session_id cookie is present.
	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]string{"sessionId": sessID})
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ServeForkSession, req)
	require.Equal(t, http.StatusOK, w.Code, "body sessionId must be honored without a cookie: %s", w.Body.String())

	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.True(t, result["ok"].(bool))
	assert.NotEmpty(t, result["sessionId"])
}

// TestServeForkSession_EmptyBodyAndNoCookie confirms the guard still fires when
// neither source supplies a session id — the fix must not make the endpoint
// accept an anonymous fork.
func TestServeForkSession_EmptyBodyAndNoCookie(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]string{})
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ServeForkSession, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeForkSession_SessionLimitReturns409(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	origMax := model.SessionMaxCount
	model.SessionMaxCount = 1
	t.Cleanup(func() { model.SessionMaxCount = origMax })

	sessID, err := service.CreateSession(env.ProjectDir, "claude", "Original", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "user", "Hello", nil, false, "")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]string{"sessionId": sessID})
	req = withProjectCookie(req, env.ProjectDir)
	req.AddCookie(&http.Cookie{Name: model.ScopedCookieName("chat_session_id"), Value: sessID})

	w := callHandler(ServeForkSession, req)
	assert.Equal(t, http.StatusConflict, w.Code)
}

func TestServeForkSession_SessionCountIncremented(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessID, err := service.CreateSession(env.ProjectDir, "claude", "Original", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "user", "Hello", nil, false, "")
	require.NoError(t, err)

	countBefore, err := service.GetSessionCount(env.ProjectDir)
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]string{"sessionId": sessID})
	req = withProjectCookie(req, env.ProjectDir)
	req.AddCookie(&http.Cookie{Name: model.ScopedCookieName("chat_session_id"), Value: sessID})

	w := callHandler(ServeForkSession, req)
	require.Equal(t, http.StatusOK, w.Code)

	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, float64(countBefore+1), result["sessionCount"])

	countAfter, err := service.GetSessionCount(env.ProjectDir)
	require.NoError(t, err)
	assert.Equal(t, countBefore+1, countAfter)
}

func TestServeForkSession_BodySessionIdOverridesCookie(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sess1, err := service.CreateSession(env.ProjectDir, "claude", "Session 1", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sess1, "user", "From session 1", nil, false, "")
	require.NoError(t, err)

	sess2, err := service.CreateSession(env.ProjectDir, "claude", "Session 2", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sess2, "user", "From session 2", nil, false, "")
	require.NoError(t, err)

	// Cookie points to sess1, but body specifies sess2
	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]string{"sessionId": sess2})
	req = withProjectCookie(req, env.ProjectDir)
	req.AddCookie(&http.Cookie{Name: model.ScopedCookieName("chat_session_id"), Value: sess1})

	w := callHandler(ServeForkSession, req)
	require.Equal(t, http.StatusOK, w.Code)

	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	newSessID := result["sessionId"].(string)

	// Forked session should have sess2's messages, not sess1's
	msgs, err := service.GetChatHistory(env.ProjectDir, "claude", newSessID)
	require.NoError(t, err)
	assert.Len(t, msgs, 1)
	assert.Contains(t, msgs[0].Content, "From session 2")
}

func TestServeForkSession_WithBeforeMessageID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessID, err := service.CreateSession(env.ProjectDir, "claude", "Original", "claude", "", "default", "chat")
	require.NoError(t, err)
	user1ID, err := service.AddChatMessage(env.ProjectDir, "claude", sessID, "user", "First", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "assistant", "Answer 1", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "user", "Second", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "assistant", "Answer 2", nil, false, "")
	require.NoError(t, err)

	// Fork with beforeMessageId = first user message
	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]any{"sessionId": sessID, "beforeMessageId": user1ID})
	req = withProjectCookie(req, env.ProjectDir)
	req.AddCookie(&http.Cookie{Name: model.ScopedCookieName("chat_session_id"), Value: sessID})

	w := callHandler(ServeForkSession, req)
	require.Equal(t, http.StatusOK, w.Code)

	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.True(t, result["ok"].(bool))

	newSessID := result["sessionId"].(string)
	msgs, err := service.GetChatHistory(env.ProjectDir, "claude", newSessID)
	require.NoError(t, err)
	assert.Len(t, msgs, 2) // first user message + its assistant reply
	assert.Equal(t, "First", msgs[0].Content)
	assert.Equal(t, "Answer 1", msgs[1].Content)

	// Title should be based on the source session title (auto-set from first message)
	title, err := service.GetSessionTitle(newSessID)
	require.NoError(t, err)
	assert.Contains(t, title, "🔀")
	assert.Contains(t, title, "First")
}

func TestServeForkSession_BeforeMessageID_LongContentTruncated(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessID, err := service.CreateSession(env.ProjectDir, "claude", "Original", "claude", "", "default", "chat")
	require.NoError(t, err)
	// Create a user message with content longer than 50 runes
	longContent := strings.Repeat("你好世界", 20) // 80 runes
	userID, err := service.AddChatMessage(env.ProjectDir, "claude", sessID, "user", longContent, nil, false, "")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]any{"sessionId": sessID, "beforeMessageId": userID})
	req = withProjectCookie(req, env.ProjectDir)
	req.AddCookie(&http.Cookie{Name: model.ScopedCookieName("chat_session_id"), Value: sessID})

	w := callHandler(ServeForkSession, req)
	require.Equal(t, http.StatusOK, w.Code)

	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.True(t, result["ok"].(bool))

	newSessID := result["sessionId"].(string)
	title, err := service.GetSessionTitle(newSessID)
	require.NoError(t, err)
	// Title should contain truncated content (50 runes + "...")
	assert.Contains(t, title, "...")
	// Title should start with 🔀 prefix
	assert.Contains(t, title, "🔀")
}

func TestServeForkSession_BeforeMessageID_EmptyContentFallsBackToSessionTitle(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessID, err := service.CreateSession(env.ProjectDir, "claude", "MySessionTitle", "claude", "", "default", "chat")
	require.NoError(t, err)
	userID, err := service.AddChatMessage(env.ProjectDir, "claude", sessID, "user", "Hello", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "assistant", "Reply", nil, false, "")
	require.NoError(t, err)

	// Delete the chat_metadata and chat_tool_calls rows that might reference the message,
	// then delete the message itself. GetMessageContent will return ("", nil) for ErrNoRows.
	// Then when ForkSession tries to find the message, it also won't find it and
	// returns "not found in session" error. This tests the InvalidForkPoint error path.
	_, _ = store.UnsafeDBForTest().Exec("DELETE FROM chat_metadata WHERE message_id = ?", userID)
	_, _ = store.UnsafeDBForTest().Exec("DELETE FROM chat_tool_calls WHERE message_id = ?", userID)
	_, _ = store.UnsafeDBForTest().Exec("DELETE FROM chat_history WHERE id = ?", userID)

	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]any{"sessionId": sessID, "beforeMessageId": userID})
	req = withProjectCookie(req, env.ProjectDir)
	req.AddCookie(&http.Cookie{Name: model.ScopedCookieName("chat_session_id"), Value: sessID})

	w := callHandler(ServeForkSession, req)
	// ForkSession will fail because the message was deleted → "not found in session"
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeForkSession_BeforeMessageID_NotFoundInSession(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessID, err := service.CreateSession(env.ProjectDir, "claude", "Original", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "user", "Hello", nil, false, "")
	require.NoError(t, err)

	// Use a beforeMessageId that doesn't exist in the session
	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]any{"sessionId": sessID, "beforeMessageId": 99999})
	req = withProjectCookie(req, env.ProjectDir)
	req.AddCookie(&http.Cookie{Name: model.ScopedCookieName("chat_session_id"), Value: sessID})

	w := callHandler(ServeForkSession, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeForkSession_BeforeMessageID_AssistantMessage(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessID, err := service.CreateSession(env.ProjectDir, "claude", "Original", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "user", "Hello", nil, false, "")
	require.NoError(t, err)
	asstID, err := service.AddChatMessage(env.ProjectDir, "claude", sessID, "assistant", "World", nil, false, "")
	require.NoError(t, err)

	// Fork from an assistant message should succeed
	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]any{"sessionId": sessID, "beforeMessageId": asstID})
	req = withProjectCookie(req, env.ProjectDir)
	req.AddCookie(&http.Cookie{Name: model.ScopedCookieName("chat_session_id"), Value: sessID})

	w := callHandler(ServeForkSession, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.True(t, result["ok"].(bool))

	// Title should use preceding user message content, not assistant content
	newSessID := result["sessionId"].(string)
	title, err := service.GetSessionTitle(newSessID)
	require.NoError(t, err)
	assert.Contains(t, title, "Hello")
}

func TestServeForkSession_BeforeMessageID_StreamingMessage(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessID, err := service.CreateSession(env.ProjectDir, "claude", "Original", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "user", "Hello", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessID, "assistant", "Streaming...", nil, true, "")
	require.NoError(t, err)

	// Get the streaming message ID
	var streamingID int64
	err = store.UnsafeDBForTest().QueryRow("SELECT id FROM chat_history WHERE session_id = ? AND streaming = 1", sessID).Scan(&streamingID)
	require.NoError(t, err)

	// Fork from a streaming message should return 400
	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]any{"sessionId": sessID, "beforeMessageId": streamingID})
	req = withProjectCookie(req, env.ProjectDir)
	req.AddCookie(&http.Cookie{Name: model.ScopedCookieName("chat_session_id"), Value: sessID})

	w := callHandler(ServeForkSession, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// A group CAN be forked now (into a single chat by default). The result must
// carry no copied rows (their agent_id values are member row ids that do not
// exist in the new session) and must record the source as background instead.
func TestServeForkSession_GroupSourceProducesBackground(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	groupID, hostID, err := service.CreateGroup(env.ProjectDir, "讨论组", "codebuddy", "codebuddy", "Host")
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(env.ProjectDir, "codebuddy", groupID, "assistant", "群里的发言", nil, false, "", hostID)
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]string{"sessionId": groupID})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeForkSession, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp struct {
		SessionID  string `json:"sessionId"`
		TargetKind string `json:"targetKind"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, service.ForkTargetChat, resp.TargetKind)

	assert.Contains(t, service.GetForkContext(resp.SessionID), "群里的发言")
	msgs, err := service.GetMessagesBySessionIDRaw(resp.SessionID)
	require.NoError(t, err)
	// Exactly one row: the injection notice. No source rows were copied.
	require.Len(t, msgs, 1)
	assert.Equal(t, "system", msgs[0].Role)
	assert.Contains(t, msgs[0].Content, "讨论组")
}

// A group target is created with the chosen members and receives the source
// history as background; the notice names the source session.
func TestServeForkSession_GroupTarget(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	srcID, err := service.CreateSession(env.ProjectDir, "codebuddy", "源会话", "codebuddy", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(env.ProjectDir, "codebuddy", srcID, "user", "源会话里的提问", nil, false, "", "")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]any{
		"sessionId":      srcID,
		"targetKind":     "group",
		"hostAgentId":    "codebuddy",
		"memberAgentIds": []string{"codebuddy"},
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeForkSession, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp struct {
		SessionID  string `json:"sessionId"`
		TargetKind string `json:"targetKind"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, service.ForkTargetGroup, resp.TargetKind)
	assert.Equal(t, "group", service.GetSessionType(resp.SessionID))
	assert.Contains(t, service.GetForkContext(resp.SessionID), "源会话里的提问")

	msgs, err := service.GetMessagesBySessionIDRaw(resp.SessionID)
	require.NoError(t, err)
	require.Len(t, msgs, 1, "only the injection notice")
	assert.Equal(t, "system", msgs[0].Role)
	// Locale-independent assertion: the notice names the source session. The
	// exact wording is i18n-driven (English by default in tests).
	assert.Contains(t, msgs[0].Content, "源会话")
}

// An unknown targetKind is rejected rather than silently falling back.
func TestServeForkSession_InvalidTargetKind(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	srcID, err := service.CreateSession(env.ProjectDir, "codebuddy", "源会话", "codebuddy", "", "default", "chat")
	require.NoError(t, err)
	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]any{
		"sessionId":  srcID,
		"targetKind": "team",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeForkSession, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestServeForkSession_OtherProjectIsRejected pins the project boundary on the
// fork endpoint: a session that belongs to another project must not be forkable
// from this project, and no new session may be created from it.
func TestServeForkSession_OtherProjectIsRejected(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	other := filepath.Join(filepath.Dir(env.ProjectDir), "other-project")
	sessID, err := service.CreateSession(other, "claude", "Other", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(other, "claude", sessID, "user", "Hello", nil, false, "")
	require.NoError(t, err)

	beforeCount, _ := service.GetSessionCount(env.ProjectDir)

	req := newRequest(t, http.MethodPost, "/api/ai/session/fork", map[string]string{"sessionId": sessID})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeForkSession, req)

	// Cross-project fork is a permission failure, matching session rewind (403).
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	afterCount, _ := service.GetSessionCount(env.ProjectDir)
	assert.Equal(t, beforeCount, afterCount, "a rejected fork must not create a session")
}
