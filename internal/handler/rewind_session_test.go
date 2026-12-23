package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── ServeSessionRewind: POST /api/ai/session/rewind ──────────────────────

func TestServeSessionRewind_MethodNotAllowed(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/ai/session/rewind", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeSessionRewind_MissingProjectCookie(t *testing.T) {
	body := map[string]any{"sessionId": "s1", "beforeMessageId": 3}
	req := newRequest(t, http.MethodPost, "/api/ai/session/rewind", body)
	w := callHandler(ServeSessionRewind, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestServeSessionRewind_MissingSessionID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	body := map[string]any{"beforeMessageId": 3}
	req := newRequest(t, http.MethodPost, "/api/ai/session/rewind", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeSessionRewind_MissingBeforeMessageId(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessID, err := service.CreateSession(env.ProjectDir, "claude", "Session", "claude", "", "default", "chat")
	require.NoError(t, err)

	body := map[string]any{"sessionId": sessID}
	req := newRequest(t, http.MethodPost, "/api/ai/session/rewind", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeSessionRewind_WrongProject(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession("/other-project", "claude", "Other", "claude", "", "default", "chat")
	require.NoError(t, err)
	// Two messages so a rewind at beforeMessageId=1 would be a real truncation
	// if the ownership gate ever let the request through.
	_, err = service.AddChatMessage("/other-project", "claude", sessionID, "user", "Q", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage("/other-project", "claude", sessionID, "assistant", "A", nil, false, "")
	require.NoError(t, err)

	body := map[string]any{"sessionId": sessionID, "beforeMessageId": 1}
	req := newRequest(t, http.MethodPost, "/api/ai/session/rewind", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assert.Equal(t, http.StatusForbidden, w.Code)

	// The foreign session's history must be intact.
	msgs, err := service.GetChatHistory("/other-project", "claude", sessionID)
	require.NoError(t, err)
	assert.Len(t, msgs, 2, "a rejected cross-project rewind must not truncate the session")
}

func TestServeSessionRewind_NonexistentSession(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	body := map[string]any{"sessionId": "nonexistent-session", "beforeMessageId": 1}
	req := newRequest(t, http.MethodPost, "/api/ai/session/rewind", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestServeSessionRewind_SuccessTruncatesAndResetsSession(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "Rewind Session", "claude", "", "default", "chat")
	require.NoError(t, err)

	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "Q1", nil, false, "")
	require.NoError(t, err)
	asst1ID, err := service.AddChatMessage(env.ProjectDir, "claude", sessionID, "assistant", "A1", nil, false, "")
	require.NoError(t, err)
	// Deleted message stored in the real JSON-blocks format.
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", `{"blocks":[{"type":"text","text":"editable Q2"}]}`, nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "assistant", "A2", nil, false, "")
	require.NoError(t, err)

	// Simulate a stale AI-side mapping that must be cleared.
	require.NoError(t, service.UpdateExternalSessionID(sessionID, "ext-stale-session"))
	assert.Equal(t, "ext-stale-session", store.GetExternalSessionID(sessionID))

	// Inject a fake ACP connection into the pool. NewACPConnForTest is used
	// (rather than a bare &ai.ACPConn{}) because GetCachedStateByClawbenchSID
	// reads conn.agent to resolve agent-level capability state and returns an
	// empty state when the agent is nil.
	mgr := ai.GetACPConnManager()
	client := ai.NewClawBenchACPClient()
	conn := ai.NewACPConnForTest(&model.Agent{ID: "rewind-plan-agent", Backend: "claude"}, sessionID)
	conn.SetClientForTest(client)
	conn.SetSessionMappingForTest(sessionID, "ext-stale-session")
	// Seed a plan so the post-rewind assertion is meaningful: without seeding,
	// the connection is simply absent and the check would pass vacuously.
	conn.SetCachedPlanState(&ai.PlanState{Entries: []ai.PlanEntry{
		{Content: "Step 1", Priority: "high", Status: "completed"},
	}})
	mgr.SetConnForTest(sessionID, conn)

	// Sanity: the seeded plan is visible before the rewind (proves the
	// lookup path below actually reads connection state).
	require.NotNil(t, mgr.GetCachedStateByClawbenchSID(sessionID).Plan)

	body := map[string]any{"sessionId": sessionID, "beforeMessageId": asst1ID}
	req := newRequest(t, http.MethodPost, "/api/ai/session/rewind", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assertOK(t, w)

	var result map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.True(t, result["ok"].(bool))
	assert.Equal(t, sessionID, result["sessionId"])
	assert.Equal(t, float64(2), result["deletedCount"])
	assert.Equal(t, "editable Q2", result["restoredText"])

	// History truncated in place.
	msgs, err := service.GetChatHistory(env.ProjectDir, "claude", sessionID)
	require.NoError(t, err)
	assert.Len(t, msgs, 2)
	assert.Equal(t, "Q1", msgs[0].Content)
	assert.Equal(t, "A1", msgs[1].Content)

	// External session mapping cleared.
	assert.Equal(t, "", store.GetExternalSessionID(sessionID))

	// The rewind destroys the ACP connection, which is the ONLY place plan
	// progress lives (it is never persisted to the DB — no plan table, and
	// context_state carries only mode/thinkingEffort/usage). The frontend's
	// GET /api/ai/chat therefore reports planState=null after a rewind, which
	// it treats as "no plan". This is the contract that makes clearing the
	// plan panel on rewind correct — see issue #457 and the frontend's
	// rewindSession / onSessionEvent('rewound') handlers.
	assert.Nil(t, mgr.GetCachedStateByClawbenchSID(sessionID).Plan,
		"plan state must not survive a rewind: it is connection-scoped and the connection is gone")

	// ACP connection closed (goroutine — wait briefly).
	assert.Eventually(t, func() bool { return mgr.GetConn(sessionID) == nil },
		2*time.Second, 10*time.Millisecond, "ACP connection should be closed by rewind")
}

// TestServeSessionRewind_AnnouncesDataChanged 确认回退成功会通知页面去重取。
//
// 回退会把对话里的内容（含 AI 引用/落盘的文件、应用数据）一起退回去，而左侧
// 页签不会自己去查，界面就会一直停在回退前的样子。
func TestServeSessionRewind_AnnouncesDataChanged(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "Rewind announce", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "Q1", nil, false, "")
	require.NoError(t, err)
	asstID, err := service.AddChatMessage(env.ProjectDir, "claude", sessionID, "assistant", "A1", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "Q2", nil, false, "")
	require.NoError(t, err)

	var announced []string
	restore := service.SetDataChangedBroadcasterForTest(func(projectPath, scope, appID, sessionID string) {
		announced = append(announced, projectPath+"|"+scope+"|"+sessionID)
	})
	defer restore()

	body := map[string]any{"sessionId": sessionID, "beforeMessageId": asstID}
	req := newRequest(t, http.MethodPost, "/api/ai/session/rewind", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assertOK(t, w)

	require.Len(t, announced, 1, "a rewind must tell pages that project data may have changed")
	assert.Equal(t, env.ProjectDir+"|project|"+sessionID, announced[0])
}

func TestServeSessionRewind_NoConnIsStillOK(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "Rewind Session", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "Q1", nil, false, "")
	require.NoError(t, err)
	asstID, err := service.AddChatMessage(env.ProjectDir, "claude", sessionID, "assistant", "A1", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "Q2", nil, false, "")
	require.NoError(t, err)

	body := map[string]any{"sessionId": sessionID, "beforeMessageId": asstID}
	req := newRequest(t, http.MethodPost, "/api/ai/session/rewind", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assertOK(t, w)
}

func TestServeSessionRewind_NothingToRewind(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "Rewind Session", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "Q1", nil, false, "")
	require.NoError(t, err)
	asstID, err := service.AddChatMessage(env.ProjectDir, "claude", sessionID, "assistant", "A1", nil, false, "")
	require.NoError(t, err)

	// Anchor is the last message — nothing after it, and the mapping must NOT be cleared.
	require.NoError(t, service.UpdateExternalSessionID(sessionID, "ext-keep"))
	body := map[string]any{"sessionId": sessionID, "beforeMessageId": asstID}
	req := newRequest(t, http.MethodPost, "/api/ai/session/rewind", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	assert.Equal(t, "ext-keep", store.GetExternalSessionID(sessionID),
		"a no-op rewind must not clear the AI-side mapping")
}

func TestServeSessionRewind_NothingToRewindDoesNotCancelRunning(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "Rewind Session", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "Q1", nil, false, "")
	require.NoError(t, err)
	asstID, err := service.AddChatMessage(env.ProjectDir, "claude", sessionID, "assistant", "A1", nil, false, "")
	require.NoError(t, err)

	// Mark the session as running (simulates an in-flight AI turn answering the
	// anchor's question that has not yet produced a reply row after A1).
	service.SetSessionRunning(sessionID, true)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false) })

	// Nothing follows the anchor — a no-op rewind. The running session must NOT
	// be cancelled by this failed request.
	body := map[string]any{"sessionId": sessionID, "beforeMessageId": asstID}
	req := newRequest(t, http.MethodPost, "/api/ai/session/rewind", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	assert.True(t, service.IsSessionRunning(sessionID),
		"a nothing-to-rewind request must not cancel the running session")
}

func TestServeSessionRewind_InvalidAnchor(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "Rewind Session", "claude", "", "default", "chat")
	require.NoError(t, err)
	userID, err := service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "Q1", nil, false, "")
	require.NoError(t, err)

	// Anchor is a user message — invalid rewind point.
	body := map[string]any{"sessionId": sessionID, "beforeMessageId": userID}
	req := newRequest(t, http.MethodPost, "/api/ai/session/rewind", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeSessionRewind_InvalidAnchorDoesNotCancelRunning(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "Rewind Session", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "Q1", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "assistant", "A1", nil, false, "")
	require.NoError(t, err)
	user2ID, err := service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "Q2", nil, false, "")
	require.NoError(t, err)

	// Mark the session as running (simulates an in-flight AI turn).
	service.SetSessionRunning(sessionID, true)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false) })

	// Anchor is a user message — invalid. The running session must NOT be
	// cancelled by this failed request (anchor validation runs first).
	body := map[string]any{"sessionId": sessionID, "beforeMessageId": user2ID}
	req := newRequest(t, http.MethodPost, "/api/ai/session/rewind", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	assert.True(t, service.IsSessionRunning(sessionID),
		"an invalid rewind request must not cancel the running session")
}

func TestServeSessionRewind_SuccessCancelsRunningSession(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "Rewind Session", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "Q1", nil, false, "")
	require.NoError(t, err)
	asstID, err := service.AddChatMessage(env.ProjectDir, "claude", sessionID, "assistant", "A1", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "Q2", nil, false, "")
	require.NoError(t, err)

	// A running session must be cancelled and drained before truncation.
	service.SetSessionRunning(sessionID, true)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false) })

	body := map[string]any{"sessionId": sessionID, "beforeMessageId": asstID}
	req := newRequest(t, http.MethodPost, "/api/ai/session/rewind", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assertOK(t, w)

	assert.False(t, service.IsSessionRunning(sessionID),
		"a valid rewind of a running session must cancel it")
}

func TestServeSessionRewind_TruncateErrorIsMappedTo400(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Session exists but the anchor row was deleted between validation and
	// truncation (concurrent rewind race). TruncateSessionAfterMessage then
	// returns ErrRewindAnchorNotFound, which the handler maps to 400.
	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "Rewind Session", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "Q1", nil, false, "")
	require.NoError(t, err)
	asstID, err := service.AddChatMessage(env.ProjectDir, "claude", sessionID, "assistant", "A1", nil, false, "")
	require.NoError(t, err)

	// Directly exercising the handler path that maps a truncation error to 400:
	// validate passes, but a prior no-op rewind deleted the row.
	_, err = service.TruncateSessionAfterMessage(sessionID, asstID)
	require.NoError(t, err)

	body := map[string]any{"sessionId": sessionID, "beforeMessageId": asstID}
	req := newRequest(t, http.MethodPost, "/api/ai/session/rewind", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeSessionRewind_MalformedJSON(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := httptest.NewRequest(http.MethodPost, "/api/ai/session/rewind", strings.NewReader(`{not json`))
	req.Header.Set("Content-Type", "application/json")
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeSessionRewind_MethodNotAllowedForGet(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := httptest.NewRequest(http.MethodGet, "/api/ai/session/rewind", http.NoBody)
	req = withProjectCookie(req, "proj")
	w := callHandler(ServeSessionRewind, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// TestServeSessionRewind_RefusesGroup pins the handler mapping: a group rewind
// is rejected with a dedicated 400 (GroupNotRewindable), not the generic
// InvalidRewindPoint — so the client can explain WHY. Symmetric with
// ServeForkSession_RefusesGroup.
//
// The assertion is on the localized TEXT, not the msgKey: writeLocalizedErrorf
// echoes msgKey into the JSON body unconditionally, so asserting on
// "GroupNotRewindable" would pass even if both YAML entries were deleted.
func TestServeSessionRewind_RefusesGroup(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	groupID, _, err := service.CreateGroup(env.ProjectDir, "讨论组", "codebuddy", "codebuddy", "Host")
	require.NoError(t, err)

	body := map[string]any{"sessionId": groupID, "beforeMessageId": 1}
	req := newRequest(t, http.MethodPost, "/api/ai/session/rewind", body)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionRewind, req)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	// Default test locale is English; assert the resolved translation.
	assert.Contains(t, w.Body.String(), "A group chat cannot be rewound",
		"the localized GroupNotRewindable text must resolve (msgKey alone is always echoed)")
}
