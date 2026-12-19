package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"clawbench/internal/rag"
	"clawbench/internal/store"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/testfixtures"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── PendingApproval annotation on ServeSessions GET ────────────────────────

func TestServeSessions_Get_AnnotatesPendingApprovalFromACP(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Create two sessions
	sessionA, err := service.CreateSession(env.ProjectDir, "claude", "A", "claude", "", "default", "chat")
	require.NoError(t, err)
	sessionB, err := service.CreateSession(env.ProjectDir, "claude", "B", "claude", "", "default", "chat")
	require.NoError(t, err)

	// Inject an ACP connection for sessionA with a pending permission entry.
	mgr := ai.GetACPConnManager()
	client := ai.NewClawBenchACPClient()
	conn := &ai.ACPConn{}
	conn.SetClientForTest(client)
	conn.SetSessionMappingForTest(sessionA, "acp-session-a")
	mgr.SetConnForTest(sessionA, conn)
	t.Cleanup(func() { mgr.CloseConn(sessionA) })

	// Register pending permission keyed on the ACP session ID
	key := ai.PermissionKey("acp-session-a", "toolcall-x")
	client.RegisterPendingPermissionForTest(key, &ai.PendingPermissionForTest{
		SessionID:  "acp-session-a",
		ToolCallID: "toolcall-x",
	})

	req := newRequest(t, http.MethodGet, "/api/ai/sessions", nil)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ServeSessions, req)
	assertOK(t, w)

	var result struct {
		Sessions []model.ChatSession `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Len(t, result.Sessions, 2)

	byID := map[string]model.ChatSession{}
	for _, s := range result.Sessions {
		byID[s.ID] = s
	}
	assert.True(t, byID[sessionA].PendingApproval, "sessionA should have PendingApproval=true")
	assert.False(t, byID[sessionB].PendingApproval, "sessionB should have PendingApproval=false")
}

func TestServeSessions_Get_NoPendingApprovalsReturnsFalse(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "no-approval", "claude", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/ai/sessions", nil)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ServeSessions, req)
	assertOK(t, w)

	var result struct {
		Sessions []model.ChatSession `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Len(t, result.Sessions, 1)
	assert.Equal(t, sessionID, result.Sessions[0].ID)
	assert.False(t, result.Sessions[0].PendingApproval)
}

// ── ArchiveSession: ACP connection close on ACP-transport sessions ──────────

func TestArchiveSession_ClosesACPConnForACPTransport(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Register an ACP-capable agent so ArchiveSession's model.Agents lookup hits the
	// "acp-stdio" branch.
	origAgents := model.Agents
	t.Cleanup(func() { model.Agents = origAgents })

	model.Agents = map[string]*model.Agent{
		"acp-test-agent": {
			ID:         "acp-test-agent",
			Backend:    "claude",
			Transport:  "cli",
			AcpCommand: "claude --acp",
		},
	}

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "acp-session", "acp-test-agent", "", "default", "chat")
	require.NoError(t, err)

	mgr := ai.GetACPConnManager()
	client := ai.NewClawBenchACPClient()
	conn := &ai.ACPConn{}
	conn.SetClientForTest(client)
	conn.SetSessionMappingForTest(sessionID, "acp-session-mapped")
	mgr.SetConnForTest(sessionID, conn)
	// Don't defer cleanup — ArchiveSession should close it.

	req := newRequest(t, http.MethodDelete, "/api/ai/session/archive?session_id="+sessionID, nil)
	withProjectCookie(req, env.ProjectDir)

	w := callHandler(ArchiveSession, req)
	assertOK(t, w)

	// After archiving, the ACP connection for this session should be gone.
	// CloseConn runs in a goroutine, so wait briefly for it to complete.
	assert.Eventually(t, func() bool { return mgr.GetConn(sessionID) == nil }, 2*time.Second, 10*time.Millisecond, "ACP connection should be closed by ArchiveSession")
}

func TestArchiveSession_SkipsACPCloseForCLITransport(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	origAgents := model.Agents
	t.Cleanup(func() { model.Agents = origAgents })

	// CLI-transport agent — ArchiveSession should NOT attempt CloseConn
	model.Agents = map[string]*model.Agent{
		"cli-agent": {
			ID:        "cli-agent",
			Backend:   "claude",
			Transport: "cli",
		},
	}

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "cli-session", "cli-agent", "", "default", "chat")
	require.NoError(t, err)

	mgr := ai.GetACPConnManager()
	client := ai.NewClawBenchACPClient()
	conn := &ai.ACPConn{}
	conn.SetClientForTest(client)
	conn.SetSessionMappingForTest(sessionID, "acp-session-cli")
	mgr.SetConnForTest(sessionID, conn)
	t.Cleanup(func() { mgr.CloseConn(sessionID) })

	req := newRequest(t, http.MethodDelete, "/api/ai/session/archive?session_id="+sessionID, nil)
	withProjectCookie(req, env.ProjectDir)

	w := callHandler(ArchiveSession, req)
	assertOK(t, w)
	// Connection may still exist since transport=cli skips the close path
}

func TestArchiveSession_UnknownAgentSkipsACPClose(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	origAgents := model.Agents
	t.Cleanup(func() { model.Agents = origAgents })

	// Empty Agents registry — model.Agents[agentID] lookup will fail
	model.Agents = map[string]*model.Agent{}

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "unknown-agent-session", "unknown-agent-id", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodDelete, "/api/ai/session/archive?session_id="+sessionID, nil)
	withProjectCookie(req, env.ProjectDir)

	w := callHandler(ArchiveSession, req)
	assertOK(t, w)
}

// ── ServeAISessionUpdate (PATCH /api/ai/session/update) ────────────────────

// ── ArchiveSession: empty session → hard-delete ─────────────────────────────

func TestArchiveSession_EmptySessionHardDeletes(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Create a session with no messages
	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "empty-session", "claude", "", "default", "chat")
	require.NoError(t, err)

	// Verify it has zero finalized messages
	count, err := service.GetFinalizedMessageCount(sessionID)
	require.NoError(t, err)
	assert.Equal(t, 0, count)

	req := newRequest(t, http.MethodDelete, "/api/ai/session/archive?session_id="+sessionID+"&backend=claude", nil)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ArchiveSession, req)
	assertOK(t, w)

	var result map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, true, result["ok"])
	assert.Equal(t, true, result["destroyed"], "empty session should be hard-deleted (destroyed=true)")

	// The archived session itself is physically gone; the project keeps exactly
	// one session — the replacement the server created because the removal
	// emptied it (see backfillSessionAfterRemoval). Clients switch to that one
	// instead of inventing their own, which is what used to leave two.
	count, err = service.GetSessionCount(env.ProjectDir)
	require.NoError(t, err)
	assert.Equal(t, 1, count, "the emptied project must be backfilled with one replacement session")
	sessions, err := service.GetSessions(env.ProjectDir, "")
	require.NoError(t, err)
	require.Len(t, sessions, 1)
	assert.NotEqual(t, sessionID, sessions[0].ID, "the archived session must not be the surviving one")
	assert.Equal(t, sessions[0].ID, result["replacementSessionId"],
		"the response must name the surviving session so the client switches to it")
}

func TestArchiveSession_SessionWithMessagesSoftDeletes(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "has-messages", "claude", "", "default", "chat")
	require.NoError(t, err)

	// Add a message so it's not empty
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "hello", nil, false, "")
	require.NoError(t, err)
	count, err := service.GetFinalizedMessageCount(sessionID)
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	req := newRequest(t, http.MethodDelete, "/api/ai/session/archive?session_id="+sessionID+"&backend=claude", nil)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ArchiveSession, req)
	assertOK(t, w)

	var result map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, true, result["ok"])
	assert.Equal(t, false, result["destroyed"], "session with messages should be soft-archived (destroyed=false)")

	// Session should still exist (archived=1), not hard-deleted — messages still accessible
	count, err = service.GetChatMessageCount(sessionID)
	require.NoError(t, err)
	assert.Equal(t, 1, count)
}

func TestArchiveSession_EmptySessionHardDelete_RAGPurgeErrorStillDestroys(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "rag-err", "claude", "", "default", "chat")
	require.NoError(t, err)

	// Point the RAG global at a store whose DB is already closed, so the direct
	// chunk purge fails. The empty-session hard-delete path must log the warning
	// and still destroy the session.
	brokenStore, err := rag.NewSQLiteStoreForTest(":memory:")
	require.NoError(t, err)
	require.NoError(t, brokenStore.Close())

	origStore := rag.GlobalStore
	rag.GlobalStore = brokenStore
	defer func() { rag.GlobalStore = origStore }()

	req := newRequest(t, http.MethodDelete, "/api/ai/session/archive?session_id="+sessionID+"&backend=claude", nil)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ArchiveSession, req)
	assertOK(t, w)

	var result map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, true, result["destroyed"], "session must still be destroyed when RAG purge fails")

	// The destroyed row is gone; the emptied project holds its replacement.
	count, err := service.GetSessionCount(env.ProjectDir)
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	assert.NotEqual(t, sessionID, result["replacementSessionId"])
}

func TestArchiveSession_EmptySessionHardDelete_RAGPurgeChunksLogged(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "rag-chunks", "claude", "", "default", "chat")
	require.NoError(t, err)

	// A real store with chunks for this session: the hard-delete path purges
	// them, logs the count, and still destroys the session.
	rs, err := rag.NewSQLiteStoreForTest(":memory:")
	require.NoError(t, err)
	defer func() { _ = rs.Close() }()
	require.NoError(t, rs.InsertChunks([]rag.Chunk{{
		SessionID: sessionID, MessageID: 1, ChunkText: "x",
		ChunkTextSegmented: "x", ChunkIndex: 0, TokenCount: 1,
	}}))

	origStore := rag.GlobalStore
	rag.GlobalStore = rs
	defer func() { rag.GlobalStore = origStore }()

	req := newRequest(t, http.MethodDelete, "/api/ai/session/archive?session_id="+sessionID+"&backend=claude", nil)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ArchiveSession, req)
	assertOK(t, w)

	var result map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, true, result["destroyed"])

	remaining, err := rs.ChunkCount()
	require.NoError(t, err)
	assert.Equal(t, 0, remaining, "the session's RAG chunks must be purged")

	// The destroyed row is gone; the emptied project holds its replacement.
	count, err := service.GetSessionCount(env.ProjectDir)
	require.NoError(t, err)
	assert.Equal(t, 1, count)
}

func TestArchiveSession_CountErrorFallsBackToSoftArchive(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "count-error-session", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "important content", nil, false, "")
	require.NoError(t, err)

	// Force the read pool (used by GetFinalizedMessageCount) to fail. The write
	// pool stays healthy, so ArchiveSession's UPDATE/HardDeleteSession would
	// succeed if the empty-session branch were wrongly taken.
	closedDB, err := testfixtures.InMemoryDB()
	require.NoError(t, err)
	_ = closedDB.Close()
	cleanup := store.SetDBForTest(store.UnsafeDBForTest(), closedDB)
	defer cleanup()

	req := newRequest(t, http.MethodDelete, "/api/ai/session/archive?session_id="+sessionID+"&backend=claude", nil)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ArchiveSession, req)
	assertOK(t, w)

	var result map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, true, result["ok"])
	assert.Equal(t, false, result["destroyed"], "count failure must NOT hard-delete a session that may have content")

	// The session must still exist with its messages intact.
	cleanup()
	count, err := service.GetChatMessageCount(sessionID)
	require.NoError(t, err)
	assert.Equal(t, 1, count, "session content must survive a count failure during archive")

	var archived int
	require.NoError(t, store.UnsafeDBForTest().QueryRow("SELECT archived FROM chat_sessions WHERE id = ?", sessionID).Scan(&archived))
	assert.Equal(t, 1, archived, "session should be soft-archived when the count query fails")
}

func TestArchiveSession_RunningSessionCancelledBeforeArchive(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "running-archive", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "hello", nil, false, "")
	require.NoError(t, err)

	// Mark the session as running — archive must cancel it (force-clear) first.
	service.SetSessionRunning(sessionID, true)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false) })

	req := newRequest(t, http.MethodDelete, "/api/ai/session/archive?session_id="+sessionID+"&backend=claude", nil)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ArchiveSession, req)
	assertOK(t, w)

	var result map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, true, result["ok"])
	assert.Equal(t, false, result["destroyed"])
	assert.False(t, service.IsSessionRunning(sessionID), "running state should be cleared after archive")
}

func TestDestroySession_RunningSessionCancelledBeforeDestroy(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "running-destroy", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "hello", nil, false, "")
	require.NoError(t, err)

	service.SetSessionRunning(sessionID, true)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false) })

	req := newRequest(t, http.MethodDelete, "/api/ai/session/destroy?session_id="+sessionID, nil)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(DestroySession, req)
	assertOK(t, w)

	var result map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, true, result["ok"])
	assert.Equal(t, true, result["destroyed"])

	// The session is hidden (soft-deleted) and the emptied project holds the
	// replacement session the server created.
	count, err := service.GetSessionCount(env.ProjectDir)
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	assert.NotEqual(t, sessionID, result["replacementSessionId"])
}

func TestServeAISessionUpdate_InvalidJSON(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update?session_id=abc", nil)
	w := callHandler(ServeAISessionUpdate, req)
	assertStatus(t, w, http.StatusBadRequest)
}

func TestServeAISessionUpdate_EmptyBody(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "Patch target", "claude", "", "default", "chat")
	require.NoError(t, err)

	// Empty payload — none of the if branches should fire, but the response
	// should still be 200 OK.
	req := newRequest(t, http.MethodPatch, "/api/ai/session/update?session_id="+sessionID, map[string]any{})
	w := callHandler(ServeAISessionUpdate, req)
	assertOK(t, w)
	var result map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, true, result["ok"])
}

func TestServeAISessionUpdate_ModelID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "Patch model", "claude", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update?session_id="+sessionID, map[string]any{
		"modelId": "claude-sonnet-4-6",
	})
	w := callHandler(ServeAISessionUpdate, req)
	assertOK(t, w)

	// Verify the model was persisted
	got := service.GetSessionModel(sessionID)
	assert.Equal(t, "claude-sonnet-4-6", got)
}

// A client that still sends `transport` must not tear down the ACP connection:
// the field is accepted for compatibility and ignored, because every ACP agent
// keeps running over ACP.
func TestServeAISessionUpdate_TransportFieldIsIgnored(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	origAgents := model.Agents
	t.Cleanup(func() { model.Agents = origAgents })

	model.Agents = map[string]*model.Agent{
		"acp-agent": {ID: "acp-agent", Backend: "claude", Transport: "acp-stdio", AcpCommand: "claude --acp"},
	}

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "patch-transport", "acp-agent", "", "default", "chat")
	require.NoError(t, err)

	mgr := ai.GetACPConnManager()
	client := ai.NewClawBenchACPClient()
	conn := &ai.ACPConn{}
	conn.SetClientForTest(client)
	conn.SetSessionMappingForTest(sessionID, "acp-session-x")
	mgr.SetConnForTest(sessionID, conn)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update?session_id="+sessionID, map[string]any{
		"transport": "cli",
	})
	w := callHandler(ServeAISessionUpdate, req)
	assertOK(t, w)
	assert.NotNil(t, mgr.GetConn(sessionID), "transport=cli must not close the ACP connection any more")
}

func TestServeAISessionUpdate_TransportFieldAcceptsACP(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	origAgents := model.Agents
	t.Cleanup(func() { model.Agents = origAgents })

	model.Agents = map[string]*model.Agent{
		"acp-agent": {ID: "acp-agent", Backend: "claude", Transport: "cli", AcpCommand: "claude --acp"},
	}

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "patch-transport-other", "acp-agent", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update?session_id="+sessionID, map[string]any{
		"transport": "acp-stdio",
	})
	w := callHandler(ServeAISessionUpdate, req)
	assertOK(t, w)
}

func TestServeAISessionUpdate_ModeIDWithoutConn(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "patch-mode", "claude", "", "default", "chat")
	require.NoError(t, err)

	// No ACP conn — the mode branch should be a no-op (conn == nil), but
	// the handler should still return 200.
	req := newRequest(t, http.MethodPatch, "/api/ai/session/update?session_id="+sessionID, map[string]any{
		"modeId": "code",
	})
	w := callHandler(ServeAISessionUpdate, req)
	assertOK(t, w)
}

func TestServeAISessionUpdate_ThinkingEffortWithoutConn(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "patch-effort", "claude", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update?session_id="+sessionID, map[string]any{
		"thinkingEffort": "high",
	})
	w := callHandler(ServeAISessionUpdate, req)
	assertOK(t, w)
}

func TestServeAISessionUpdate_AutoApprove(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "patch-auto", "claude", "", "default", "chat")
	require.NoError(t, err)

	// First send autoApprove=true
	autoApprove := true
	req := newRequest(t, http.MethodPatch, "/api/ai/session/update?session_id="+sessionID, map[string]any{
		"autoApprove": autoApprove,
	})
	w := callHandler(ServeAISessionUpdate, req)
	assertOK(t, w)

	got := service.GetSessionAutoApprove(sessionID)
	assert.True(t, got)

	// Toggle to false
	autoApprove = false
	req = newRequest(t, http.MethodPatch, "/api/ai/session/update?session_id="+sessionID, map[string]any{
		"autoApprove": autoApprove,
	})
	w = callHandler(ServeAISessionUpdate, req)
	assertOK(t, w)

	got = service.GetSessionAutoApprove(sessionID)
	assert.False(t, got)
}

func TestServeAISessionUpdate_Title(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "patch-title", "claude", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update?session_id="+sessionID, map[string]any{
		"title": "My Custom Session Name",
	})
	w := callHandler(ServeAISessionUpdate, req)
	assertOK(t, w)

	got, err := store.GetSessionTitle(sessionID)
	require.NoError(t, err)
	assert.Equal(t, "My Custom Session Name", got)
}

// TestServeAISessionUpdate_WhitespaceTitleIgnored verifies a whitespace-only
// title is treated as "no rename": it must not blank the title nor latch the
// title_renamed flag (which would permanently disable auto-titling).
func TestServeAISessionUpdate_WhitespaceTitleIgnored(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "Original Title", "claude", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update?session_id="+sessionID, map[string]any{
		"title": "   ",
	})
	w := callHandler(ServeAISessionUpdate, req)
	assertOK(t, w)

	got, err := store.GetSessionTitle(sessionID)
	require.NoError(t, err)
	assert.Equal(t, "Original Title", got, "whitespace-only title must be ignored")

	renamed, err := store.GetSessionTitleRenamed(sessionID)
	require.NoError(t, err)
	assert.False(t, renamed, "whitespace-only title must not latch title_renamed")
}

// TestServeAISessionUpdate_TitleMarksRenamed verifies that a manual rename sets
// title_source=custom so the first-message auto-title will not clobber it.
func TestServeAISessionUpdate_TitleMarksRenamed(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "New Session", "claude", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update?session_id="+sessionID, map[string]any{
		"title": "User Chosen Name",
	})
	w := callHandler(ServeAISessionUpdate, req)
	assertOK(t, w)

	renamed, err := store.GetSessionTitleRenamed(sessionID)
	require.NoError(t, err)
	assert.True(t, renamed, "manual rename must mark the title custom")

	// The first user message must not overwrite the user's title.
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "this is a long first message", nil, false, "NewSession")
	require.NoError(t, err)

	got, err := store.GetSessionTitle(sessionID)
	require.NoError(t, err)
	assert.Equal(t, "User Chosen Name", got)
}

// TestServeAISessionUpdate_TitleViaBodySessionID verifies that the rename
// target is taken from the body sessionId when present, even when the
// chat_session_id cookie points at a DIFFERENT session. This is the
// "renamed title gets clobbered" bug: the frontend sends {sessionId, title} in
// the body, so resolving the target from the cookie would rename the wrong
// session and leave the intended one unlocked for the first message to
// overwrite.
func TestServeAISessionUpdate_TitleViaBodySessionID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	target, err := service.CreateSession(env.ProjectDir, "claude", "New Session 1", "claude", "", "default", "chat")
	require.NoError(t, err)
	other, err := service.CreateSession(env.ProjectDir, "claude", "New Session 2", "claude", "", "default", "chat")
	require.NoError(t, err)

	// No query param. Cookie points at `other`; body points at `target`.
	req := newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId": target,
		"title":     "Renamed Target",
	})
	req = withProjectCookie(req, env.ProjectDir)
	req = withSessionCookie(req, other)
	w := callHandler(ServeAISessionUpdate, req)
	assertOK(t, w)

	gotTarget, err := store.GetSessionTitle(target)
	require.NoError(t, err)
	assert.Equal(t, "Renamed Target", gotTarget, "body sessionId must win over the cookie")

	gotOther, err := store.GetSessionTitle(other)
	require.NoError(t, err)
	assert.Equal(t, "New Session 2", gotOther, "the cookie's session must be untouched")

	// And the target's first message must not overwrite the rename.
	_, err = service.AddChatMessage(env.ProjectDir, "claude", target, "user", "first message", nil, false, "NewSession")
	require.NoError(t, err)
	gotTarget, err = store.GetSessionTitle(target)
	require.NoError(t, err)
	assert.Equal(t, "Renamed Target", gotTarget)
}

// TestServeAISessionUpdate_BodySessionIDUnknown verifies a body sessionId that
// does not exist is rejected instead of silently falling back to the cookie.
func TestServeAISessionUpdate_BodySessionIDUnknown(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId": "does-not-exist",
		"title":     "Whatever",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeAISessionUpdate, req)
	assertStatus(t, w, http.StatusNotFound)
}

// TestServeAISessionUpdate_BodySessionIDForeignProject verifies the project
// ownership guard: a body sessionId belonging to another project is rejected.
func TestServeAISessionUpdate_BodySessionIDForeignProject(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	foreign := filepath.Join(env.WatchDir, "other-project")
	require.NoError(t, os.MkdirAll(foreign, 0o755))
	sessionID, err := service.CreateSession(foreign, "claude", "Foreign", "claude", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId": sessionID,
		"title":     "Should Not Apply",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeAISessionUpdate, req)
	assertStatus(t, w, http.StatusForbidden)
}

func TestServeAISessionUpdate_AutoApproveWithACPConn(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "patch-auto-acp", "claude", "", "default", "chat")
	require.NoError(t, err)

	mgr := ai.GetACPConnManager()
	client := ai.NewClawBenchACPClient()
	conn := &ai.ACPConn{}
	conn.SetClientForTest(client)
	conn.SetSessionMappingForTest(sessionID, "acp-session-aa")
	mgr.SetConnForTest(sessionID, conn)
	t.Cleanup(func() { mgr.CloseConn(sessionID) })

	autoApprove := true
	req := newRequest(t, http.MethodPatch, "/api/ai/session/update?session_id="+sessionID, map[string]any{
		"autoApprove": autoApprove,
	})
	w := callHandler(ServeAISessionUpdate, req)
	assertOK(t, w)
}

func TestServeSessionsOverview_MethodNotAllowed(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/ai/sessions/overview", nil)
	w := callHandler(ServeSessionsOverview, req)

	assertStatus(t, w, http.StatusMethodNotAllowed)
}

func TestServeSessionsOverview_DBError(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	db := store.UnsafeDBForTest()
	require.NoError(t, db.Close())

	req := newRequest(t, http.MethodGet, "/api/ai/sessions/overview", nil)
	w := callHandler(ServeSessionsOverview, req)

	assertStatus(t, w, http.StatusInternalServerError)
}

func TestServeSessionsOverview_EmptyResult(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/ai/sessions/overview", nil)
	w := callHandler(ServeSessionsOverview, req)

	assertOK(t, w)
	var result struct {
		Projects []any `json:"projects"`
		Total    int   `json:"total"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, 0, result.Total)
	assert.Empty(t, result.Projects)
}

// ── DestroySession: DB removal + agent connection teardown ──

func TestDestroySession_ClosesACPConnAndSoftDeletes(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	origAgents := model.Agents
	t.Cleanup(func() { model.Agents = origAgents })

	model.Agents = map[string]*model.Agent{
		"acp-test-agent": {
			ID:         "acp-test-agent",
			Backend:    "claude",
			Transport:  "cli",
			AcpCommand: "claude --acp",
		},
	}

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "destroy-me", "acp-test-agent", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sessionID, "user", "hello", nil, false, "NewSession")
	require.NoError(t, err)

	mgr := ai.GetACPConnManager()
	client := ai.NewClawBenchACPClient()
	conn := &ai.ACPConn{}
	conn.SetClientForTest(client)
	conn.SetSessionMappingForTest(sessionID, "acp-session-destroy")
	mgr.SetConnForTest(sessionID, conn)
	// Don't defer cleanup — DestroySession should close it.

	req := newRequest(t, http.MethodDelete, "/api/ai/session/destroy?session_id="+sessionID, nil)
	withProjectCookie(req, env.ProjectDir)

	w := callHandler(DestroySession, req)
	assertOK(t, w)

	// The ACP connection is removed from the manager. Which teardown ran (plain
	// close vs session/delete) depends on session.delete_acp_on_destroy and is
	// covered by TestDestroySession_DeletesAgentSessionWhenSettingOn; here the
	// global config is the zero value, so this is the close path.
	assert.Eventually(t, func() bool { return mgr.GetConn(sessionID) == nil }, 2*time.Second, 10*time.Millisecond, "ACP connection should be closed by DestroySession")

	// Delete is a soft delete: the row stays (archived=1, deleted_at set) until
	// the cleanup worker's retention expires, so history is still there now.
	var nSessions, nHistory, archived, deleted int
	db := store.UnsafeDBForTest()
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM chat_sessions WHERE id = ?", sessionID).Scan(&nSessions))
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM chat_history WHERE session_id = ?", sessionID).Scan(&nHistory))
	require.NoError(t, db.QueryRow("SELECT archived, (deleted_at IS NOT NULL) FROM chat_sessions WHERE id = ?", sessionID).Scan(&archived, &deleted))
	assert.Equal(t, 1, nSessions, "chat_sessions row must remain until retention expires")
	assert.Equal(t, 1, nHistory, "chat_history rows must remain until retention expires")
	assert.Equal(t, 1, archived, "deleted session must be hidden from lists (archived=1)")
	assert.Equal(t, 1, deleted, "deleted_at must record the deletion time")
}

func TestDestroySession_NoSessionID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodDelete, "/api/ai/session/destroy", nil)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(DestroySession, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestDestroySession_BadMethod(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/ai/session/destroy", nil)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(DestroySession, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// DestroySession is scoped to a selected project: without a project cookie the
// handler refuses before touching the row. The cross-project overview used to
// be the one cookie-less caller; that entry point is gone, so the check is back.
func TestDestroySession_RequiresProjectCookie(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	otherDir := filepath.Join(env.WatchDir, "another-project")
	require.NoError(t, os.MkdirAll(otherDir, 0o755))
	sessionID, err := service.CreateSession(otherDir, "claude", "foreign-session", "claude", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodDelete, "/api/ai/session/destroy?session_id="+sessionID, nil)
	w := callHandler(DestroySession, req)
	assert.Equal(t, http.StatusForbidden, w.Code)

	var nSessions int
	require.NoError(t, store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM chat_sessions WHERE id = ?", sessionID).Scan(&nSessions))
	assert.Equal(t, 1, nSessions, "a cookie-less destroy must not delete anything")
}

func TestServeAISessionUpdate_ThinkingEffort_UsesAdvertisedWireID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	agent := &model.Agent{ID: "effort-wire-agent", Backend: "claude", Transport: "acp-stdio", AcpCommand: "claude --acp"}
	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "patch-effort-wire", agent.ID, "", "default", "chat")
	require.NoError(t, err)

	conn := ai.NewACPConnForTest(agent, sessionID)
	conn.SetAliveForTest()
	conn.SetSessionMappingForTest(sessionID, "acp-sid-effort-wire")
	// claude-agent-acp advertises its effort option as "effort" (issue #429);
	// a caller passing the legacy spelling must still resolve to it.
	conn.SetWireConfigIDsForTest(map[string]string{"thought_level": "effort"})

	var (
		mu   sync.Mutex
		sent []string // captured wire config ids
	)
	conn.SetConfigOptionFnForTest(func(_ context.Context, _, configID, _ string) error {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, configID)
		return nil
	})
	ai.GetACPConnManager().SetConnForTest(sessionID, conn)
	t.Cleanup(func() { ai.GetACPConnManager().CloseConn(sessionID) })

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update?session_id="+sessionID, map[string]any{
		"thinkingEffort": "high",
	})
	w := callHandler(ServeAISessionUpdate, req)
	assertOK(t, w)

	// The forward is async; wait for the RPC to land.
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(sent) == 1
	}, 2*time.Second, 5*time.Millisecond, "PATCH must forward the effort change to the ACP agent")

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"effort"}, sent, "handler must send the agent-advertised wire id, not the legacy hardcoded one")
}

func TestServeAISessionUpdate_ThinkingEffort_FallbackWhenUnadvertised(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	agent := &model.Agent{ID: "effort-fallback-agent", Backend: "claude", Transport: "acp-stdio", AcpCommand: "claude --acp"}
	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "patch-effort-fallback", agent.ID, "", "default", "chat")
	require.NoError(t, err)

	conn := ai.NewACPConnForTest(agent, sessionID)
	conn.SetAliveForTest()
	conn.SetSessionMappingForTest(sessionID, "acp-sid-effort-fallback")
	// No advertised ids → historical hardcoded "thinkingEffort" is used.

	var (
		mu   sync.Mutex
		sent []string
	)
	conn.SetConfigOptionFnForTest(func(_ context.Context, _, configID, _ string) error {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, configID)
		return nil
	})
	ai.GetACPConnManager().SetConnForTest(sessionID, conn)
	t.Cleanup(func() { ai.GetACPConnManager().CloseConn(sessionID) })

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update?session_id="+sessionID, map[string]any{
		"thinkingEffort": "medium",
	})
	w := callHandler(ServeAISessionUpdate, req)
	assertOK(t, w)

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(sent) == 1
	}, 2*time.Second, 5*time.Millisecond, "PATCH must forward the effort change to the ACP agent")

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"thinkingEffort"}, sent, "unadvertised agent keeps the historical wire id")
}

// ── newUnnamedSessionTitle ───────────────────────────────────────────────────

// TestNewUnnamedSessionTitle_NumberedPerProject covers the success path: an
// existing unnamed session titled with the localized base pushes the next
// number to 2, and the number is per project.
func TestNewUnnamedSessionTitle_NumberedPerProject(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/ai/chat", nil)
	req = withProjectCookie(req, env.ProjectDir)

	// Numbering is derived from existing titles matching "<base> <n>", so seed a
	// session whose title is exactly what this function would have produced.
	base := T(req, "NewSession")
	_, err := service.CreateSession(env.ProjectDir, "claude", base+" 1", "claude", "", "default", "chat")
	require.NoError(t, err)

	got := newUnnamedSessionTitle(req, env.ProjectDir)
	assert.Equal(t, base+" 2", got, "the next unnamed session must be numbered 2")

	// A different project has its own sequence and starts at 1.
	otherProject := t.TempDir()
	otherReq := newRequest(t, http.MethodGet, "/api/ai/chat", nil)
	otherReq = withProjectCookie(otherReq, otherProject)
	assert.Equal(t, base+" 1", newUnnamedSessionTitle(otherReq, otherProject),
		"numbering is per project, so an untouched project starts at 1")
}

// TestNewUnnamedSessionTitle_DBFailureFallsBackToUnnumbered is the guard for the
// error branch: when the numbering query fails, the title must degrade to the
// plain localized "NewSession" label rather than surfacing an error or an empty
// title. A blank title would leave the session unnamed in the UI with no way to
// identify it.
func TestNewUnnamedSessionTitle_DBFailureFallsBackToUnnumbered(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Force the read pool (used by NextSessionNumber) to fail.
	closedDB, err := testfixtures.InMemoryDB()
	require.NoError(t, err)
	_ = closedDB.Close()
	cleanup := store.SetDBForTest(store.UnsafeDBForTest(), closedDB)
	defer cleanup()

	req := newRequest(t, http.MethodGet, "/api/ai/chat", nil)
	req = withProjectCookie(req, env.ProjectDir)

	got := newUnnamedSessionTitle(req, env.ProjectDir)
	assert.NotEmpty(t, got, "a failed numbering query must still yield a usable title")
	assert.Equal(t, T(req, "NewSession"), got,
		"the fallback must be the unnumbered localized label, not an error string")
}
