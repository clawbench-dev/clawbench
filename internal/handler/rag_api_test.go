package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"clawbench/internal/store"

	"clawbench/internal/cardsettle"
	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/rag"
	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------- ServeRAGSearch ----------

func TestServeRAGSearch_MethodNotAllowed(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/rag/search", nil)
	w := callHandlerWithAuth(ServeRAGSearch, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeRAGSearch_EmptyQuery(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/rag/search", map[string]any{"q": ""})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSearch, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeRAGSearch_MissingQuery(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/rag/search", map[string]any{})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSearch, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeRAGSearch_NilStoreReturns503(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// With nil GlobalStore/GlobalEmbedder, RAGSearch should return 503
	origStore := rag.GlobalStore
	origEmbedder := rag.GlobalEmbedder
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalEmbedder = origEmbedder
	})
	rag.GlobalStore = nil
	rag.GlobalEmbedder = nil

	req := newRequest(t, http.MethodPost, "/api/rag/search", map[string]any{"q": "test"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSearch, req)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestServeRAGSearch_EmptyResultsArray(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Setup a real SQLite ragStore + mock embedder
	origStore := rag.GlobalStore
	origEmbedder := rag.GlobalEmbedder
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalEmbedder = origEmbedder
	})

	ragStore := setupRAGStore(t)
	rag.GlobalStore = ragStore
	// Use a mock server that returns valid embeddings
	embedder := setupWorkingMockEmbedder(t)
	rag.GlobalEmbedder = embedder

	req := newRequest(t, http.MethodPost, "/api/rag/search", map[string]any{"q": "test"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	// Results should be an empty array, not null
	results, ok := result["results"].([]any)
	assert.True(t, ok, "results should be an array")
	assert.Empty(t, results)
}

// ---------- ServeRAGMessage ----------

func TestServeRAGMessage_MethodNotAllowed(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/rag/message?id=1", nil)
	w := callHandlerWithAuth(ServeRAGMessage, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeRAGMessage_MissingID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/rag/message", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGMessage, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeRAGMessage_InvalidID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/rag/message?id=notanumber", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGMessage, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeRAGMessage_NotFound(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/rag/message?id=99999", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGMessage, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServeRAGMessage_Found(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Insert a message
	msgID, err := service.AddChatMessage(env.ProjectDir, "claude", "", "user", "hello", nil, false, "NewSession")
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/rag/message?id="+fmt.Sprint(msgID), nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGMessage, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

// ---------- ServeRAGSessionExport ----------

func TestServeRAGSessionExport_MethodNotAllowed(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/rag/session-export", nil)
	w := callHandlerWithAuth(ServeRAGSessionExport, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeRAGSessionExport_RemoteNoProjectDenied(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/rag/session-export", map[string]any{"session_id": "some-session"})
	// Default RemoteAddr is 192.0.2.1 (non-localhost)
	w := callHandlerWithAuth(ServeRAGSessionExport, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestServeRAGSessionExport_EmptySessionID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/rag/session-export", map[string]any{"session_id": "   "})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionExport, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeRAGSessionExport_CrossProjectDenied(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid, err := service.CreateSession(env.ProjectDir, "claude", "Test Session", "", "", "default", "chat")
	require.NoError(t, err)

	// Try to export it with a different project cookie
	req := newRequest(t, http.MethodPost, "/api/rag/session-export", map[string]any{"session_id": sid})
	req = withProjectCookie(req, "/other/project/path")
	w := callHandlerWithAuth(ServeRAGSessionExport, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestServeRAGSessionExport_SessionNotFound(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/rag/session-export", map[string]any{"session_id": "no-such-session"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionExport, req)
	assert.Equal(t, http.StatusNotFound, w.Code, "漏了会话 id 传错时要给 404，不该说成无权访问")
}

func TestServeRAGSessionExport_RejectsPathLikeSessionID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// 会话 id 会成为文件名，带路径分隔符的一律拒绝，不能把文件写到 exports 外。
	req := newRequest(t, http.MethodPost, "/api/rag/session-export", map[string]any{"session_id": "../../etc/passwd"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionExport, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// exportSessionFixture 建一个会话、两条消息和一条带明细的工具调用，返回会话 id
// 与助手消息的 id。
func exportSessionFixture(t *testing.T, projectDir string) (sid string, toolMsgID int64) {
	t.Helper()
	sid, err := service.CreateSession(projectDir, "claude", "导出测试", "", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(projectDir, "claude", sid, "user", "为什么崩了", nil, false, "NewSession")
	require.NoError(t, err)
	toolMsgID, err = service.AddChatMessage(projectDir, "claude", sid, "assistant",
		`{"blocks":[`+
			`{"type":"thinking","think_id":"th_1"},`+
			`{"type":"text","text":"先查日志"},`+
			`{"type":"tool_use","id":"tc_1","name":"bash","done":true,"status":"success","input":{},"output":""}]}`,
		nil, false, "")
	require.NoError(t, err)
	require.NoError(t, service.UpsertToolCall(toolMsgID, sid, "tc_1", "bash",
		json.RawMessage(`{"command":"tail -n 5 app.log"}`), "panic: nil pointer", "success", "", true, 1240))
	return sid, toolMsgID
}

func TestServeRAGSessionExport_WritesTranscriptFile(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid, toolMsgID := exportSessionFixture(t, env.ProjectDir)

	req := newRequest(t, http.MethodPost, "/api/rag/session-export", map[string]any{"session_id": sid})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionExport, req)
	require.Equal(t, http.StatusOK, w.Code)

	var result struct {
		Path         string `json:"path"`
		MessageCount int    `json:"message_count"`
		ByteSize     int    `json:"byte_size"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	wantPath := filepath.Join(env.ProjectDir, ".clawbench", "exports", sid+".txt")
	require.Equal(t, wantPath, result.Path)
	require.Equal(t, 2, result.MessageCount)

	data, err := os.ReadFile(wantPath)
	require.NoError(t, err)
	require.Equal(t, len(data), result.ByteSize)
	text := string(data)

	// 正文与工具明细都在文件里，工具明细来自 chat_tool_calls。
	require.Contains(t, text, "为什么崩了")
	require.Contains(t, text, "先查日志")
	require.Contains(t, text, fmt.Sprintf("[message_id=%d]", toolMsgID))
	require.Contains(t, text, `{"command":"tail -n 5 app.log"}`)
	require.Contains(t, text, "panic: nil pointer")
	// 思考过程不导出。
	require.NotContains(t, text, "th_1")

	info, err := os.Stat(wantPath)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "导出文件不该对其他用户可读")
	}
}

func TestServeRAGSessionExport_ArchivedSessionStillExports(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid, _ := exportSessionFixture(t, env.ProjectDir)
	require.NoError(t, service.ArchiveSession(env.ProjectDir, "claude", sid))

	req := newRequest(t, http.MethodPost, "/api/rag/session-export", map[string]any{"session_id": sid})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionExport, req)
	require.Equal(t, http.StatusOK, w.Code)

	data, err := os.ReadFile(filepath.Join(env.ProjectDir, ".clawbench", "exports", sid+".txt"))
	require.NoError(t, err)
	require.Contains(t, string(data), "先查日志")
}

// 工作流运行会话（主会话）是壳：它自己没有聊天记录，导出时必须把各节点会话的
// 消息按时间合起来，否则导出的是一个空壳。
func TestServeRAGSessionExport_WorkflowRunAggregatesNodeSessions(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	runSid, err := service.CreateSession(env.ProjectDir, "workflow", "运行", "", "", "workflow", "workflow")
	require.NoError(t, err)
	nodeSid, err := service.CreateSession(env.ProjectDir, "claude", "运行 · 步骤", "claude", "", "workflow", "workflow_node")
	require.NoError(t, err)
	_, err = store.WriteExec(dbschema.WorkflowRunsDDL)
	require.NoError(t, err)
	_, err = store.WriteExec(dbschema.WorkflowRunNodesDDL)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO workflow_runs (id, workflow_id, snapshot_json, status, session_id) VALUES (?, ?, ?, ?, ?)`,
		"run-x", "wf-x", "{}", "succeeded", runSid)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO workflow_run_nodes (id, run_id, node_id, node_name, status, session_id) VALUES (?, ?, ?, ?, ?, ?)`,
		"exec-x", "run-x", "n1", "步骤", "succeeded", nodeSid)
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(env.ProjectDir, "claude", nodeSid, "assistant", "节点产出正文", nil, false, "", nodeSid)
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/rag/session-export", map[string]any{"session_id": runSid})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionExport, req)
	require.Equal(t, http.StatusOK, w.Code)

	var result struct {
		Path         string `json:"path"`
		MessageCount int    `json:"message_count"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Equal(t, 1, result.MessageCount, "主会话自己的聊天记录为空，导出的是节点会话的聚合")
	data, err := os.ReadFile(result.Path)
	require.NoError(t, err)
	require.Contains(t, string(data), "节点产出正文")
}

func TestServeRAGSessionExport_OverwritesSameSessionFile(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid, _ := exportSessionFixture(t, env.ProjectDir)
	for range 2 {
		req := newRequest(t, http.MethodPost, "/api/rag/session-export", map[string]any{"session_id": sid})
		req = withProjectCookie(req, env.ProjectDir)
		w := callHandlerWithAuth(ServeRAGSessionExport, req)
		require.Equal(t, http.StatusOK, w.Code)
	}

	entries, err := os.ReadDir(filepath.Join(env.ProjectDir, ".clawbench", "exports"))
	require.NoError(t, err)
	require.Len(t, entries, 1, "同一会话重复导出应覆盖同名文件，不该越导越多")
}

func TestServeRAGSessionExport_LocalhostCrossProject(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid, _ := exportSessionFixture(t, env.ProjectDir)

	// 本机 AI 令牌、无项目 cookie：跨项目访问放行，文件落在会话所在项目里。
	model.CookieToken = "instance-key"
	req := newRequest(t, http.MethodPost, "/api/rag/session-export", map[string]any{"session_id": sid})
	req.RemoteAddr = "127.0.0.1:12345"
	withAIToken(req)
	w := callHandlerWithAuth(ServeRAGSessionExport, req)
	require.Equal(t, http.StatusOK, w.Code)

	var result struct {
		Path string `json:"path"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.FileExists(t, result.Path)
}

// 导出的对话里已答的卡片要显示答案：存进库的卡片块不带结果（card_settlements
// 才是权威），导出前不回填的话每张卡都写着「等待中」、答案全丢。
func TestServeRAGSessionExport_CardsShowRecordedAnswers(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid, err := service.CreateSession(env.ProjectDir, "claude", "导出卡片", "", "", "default", "chat")
	require.NoError(t, err)
	// The block is stored exactly as a real turn stores it: no state, no answers.
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sid, "assistant",
		`{"blocks":[{"type":"card","id":"card-ask-9","name":"ask","channel":"message",`+
			`"input":{"questions":[{"id":"q1","header":"方案选择","question":"选哪个","multiSelect":false,`+
			`"options":[{"label":"方案 A"},{"label":"方案 B"}]}]},"text":"等待你的回答"}]}`,
		nil, false, "")
	require.NoError(t, err)
	settled, err := cardsettle.SettleCardAnswer(sid, "card-ask-9", "ask", "提问",
		[]model.CardAnswer{{ID: "q1", Selected: []string{"方案 B"}}}, "settled")
	require.NoError(t, err)
	require.True(t, settled)

	req := newRequest(t, http.MethodPost, "/api/rag/session-export", map[string]any{"session_id": sid})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionExport, req)
	require.Equal(t, http.StatusOK, w.Code)

	data, err := os.ReadFile(filepath.Join(env.ProjectDir, ".clawbench", "exports", sid+".txt"))
	require.NoError(t, err)
	text := string(data)
	require.Contains(t, text, "card: ask")
	require.Contains(t, text, "方案选择")
	require.Contains(t, text, "A: 方案 B", "导出的卡片必须带用户答了什么")
	require.NotContains(t, text, "等待中", "已答的卡片不该还写着等待中")
}

func TestPruneSessionExports_KeepsNewest(t *testing.T) {
	dir := t.TempDir()
	base := time.Now().Add(-time.Hour)
	for i := range 25 {
		path := filepath.Join(dir, fmt.Sprintf("s%02d.txt", i))
		require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
		mod := base.Add(time.Duration(i) * time.Minute)
		require.NoError(t, os.Chtimes(path, mod, mod))
	}
	// 非 .txt 文件不参与清理。
	require.NoError(t, os.WriteFile(filepath.Join(dir, "keep.log"), []byte("x"), 0o600))

	pruneSessionExports(dir, 20)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var txts []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".txt") {
			txts = append(txts, e.Name())
		}
	}
	require.Len(t, txts, 20, "只保留最近 20 个")
	for _, gone := range []string{"s00.txt", "s01.txt", "s02.txt", "s03.txt", "s04.txt"} {
		require.NotContains(t, txts, gone)
	}
	require.Contains(t, txts, "s24.txt")
	require.Contains(t, txts, "s05.txt")
	require.FileExists(t, filepath.Join(dir, "keep.log"))
}

func TestServeRAGMessage_CrossProjectDenied(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Insert a message in the test project
	msgID, err := service.AddChatMessage(env.ProjectDir, "claude", "", "user", "hello", nil, false, "NewSession")
	require.NoError(t, err)

	// Try to access it with a different project cookie
	req := newRequest(t, http.MethodGet, "/api/rag/message?id="+fmt.Sprint(msgID), nil)
	req = withProjectCookie(req, "/other/project/path")
	w := callHandlerWithAuth(ServeRAGMessage, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestServeRAGSearch_CrossProjectIsolation(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Setup a real SQLite ragStore + mock embedder
	origStore := rag.GlobalStore
	origEmbedder := rag.GlobalEmbedder
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalEmbedder = origEmbedder
	})

	ragStore := setupRAGStore(t)
	rag.GlobalStore = ragStore
	embedder := setupWorkingMockEmbedder(t)
	rag.GlobalEmbedder = embedder

	// Search with client-supplied project field — should be ignored,
	// cookie-derived project path should be used instead
	req := newRequest(t, http.MethodPost, "/api/rag/search", map[string]any{
		"q":       "test",
		"project": "/some/other/project", // This should be ignored
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

// ---------- RAG global search (localhost without project cookie) ----------

func TestServeRAGSearch_LocalhostGlobalSearch(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// Setup a real SQLite ragStore + mock embedder
	origStore := rag.GlobalStore
	origEmbedder := rag.GlobalEmbedder
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalEmbedder = origEmbedder
	})

	ragStore := setupRAGStore(t)
	rag.GlobalStore = ragStore
	embedder := setupWorkingMockEmbedder(t)
	rag.GlobalEmbedder = embedder

	// Local AI token, no project cookie — should succeed (global search)
	model.CookieToken = "instance-key"
	req := newRequest(t, http.MethodPost, "/api/rag/search", map[string]any{"q": "test"})
	req.RemoteAddr = "127.0.0.1:12345"
	withAIToken(req)
	w := callHandlerWithAuth(ServeRAGSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestServeRAGSearch_RemoteNoProjectDenied(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// Remote request without project cookie — should be denied
	req := newRequest(t, http.MethodPost, "/api/rag/search", map[string]any{"q": "test"})
	// Default RemoteAddr is 192.0.2.1 (non-localhost)
	w := callHandlerWithAuth(ServeRAGSearch, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// A loopback address alone no longer reaches the cross-project exemption at
// all: the auth middleware rejects it with 401 before the handler runs, so the
// 403 project-scope check is only reachable by a caller that already holds a
// valid token. This is the intended layering — the token gates entry, and the
// project cookie then narrows scope.
func TestServeRAGSearch_LocalhostNoTokenRejectedBeforeHandler(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.SessionToken = hashPassword("testpass")
	model.CookieToken = "instance-key"

	req := newRequest(t, http.MethodPost, "/api/rag/search", map[string]any{"q": "test"})
	req.RemoteAddr = "127.0.0.1:12345"
	w := callHandlerWithAuth(ServeRAGSearch, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// This isolates the handler's own exemption check by calling it directly (no
// auth middleware in front). The exemption must be granted by the AI token, not
// by the loopback address — otherwise any local process would get cross-project
// reads. The paired positive case is TestServeRAGSearch_LocalhostGlobalSearch.
func TestServeRAGSearch_ExemptionRequiresTokenNotJustLoopback(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.CookieToken = "instance-key"

	req := newRequest(t, http.MethodPost, "/api/rag/search", map[string]any{"q": "test"})
	req.RemoteAddr = "127.0.0.1:12345" // loopback, but no token
	w := callHandler(ServeRAGSearch, req)

	assert.Equal(t, http.StatusForbidden, w.Code,
		"loopback without an AI token must not get the project-cookie exemption")
}

func TestServeRAGMessage_LocalhostCrossProject(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Insert a message in the test project
	msgID, err := service.AddChatMessage(env.ProjectDir, "claude", "", "user", "hello", nil, false, "NewSession")
	require.NoError(t, err)

	// Local AI token, no project cookie — should succeed (cross-project access)
	model.CookieToken = "instance-key"
	req := newRequest(t, http.MethodGet, "/api/rag/message?id="+fmt.Sprint(msgID), nil)
	req.RemoteAddr = "127.0.0.1:12345"
	withAIToken(req)
	w := callHandlerWithAuth(ServeRAGMessage, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

// ---------- ServeRAGMessageIndexStatus ----------

func TestServeRAGMessageIndexStatus_MethodNotAllowed(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/rag/message-index-status?id=1", nil)
	w := callHandlerWithAuth(ServeRAGMessageIndexStatus, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeRAGMessageIndexStatus_MissingID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/rag/message-index-status", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGMessageIndexStatus, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeRAGMessageIndexStatus_NotFound(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/rag/message-index-status?id=99999", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGMessageIndexStatus, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServeRAGMessageIndexStatus_ReturnsFields(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Insert a message
	msgID, err := service.AddChatMessage(env.ProjectDir, "claude", "", "user", "hello", nil, false, "NewSession")
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/rag/message-index-status?id="+fmt.Sprint(msgID), nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGMessageIndexStatus, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result map[string]any
	err = json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	assert.Contains(t, result, "fts_indexed")
	assert.Contains(t, result, "vec_indexed")
	// Message not yet indexed by RAG
	assert.Equal(t, false, result["fts_indexed"])
	assert.Equal(t, false, result["vec_indexed"])
}

func TestServeRAGMessageIndexStatus_CrossProjectDenied(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	msgID, err := service.AddChatMessage(env.ProjectDir, "claude", "", "user", "hello", nil, false, "NewSession")
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/rag/message-index-status?id="+fmt.Sprint(msgID), nil)
	req = withProjectCookie(req, "/other/project/path")
	w := callHandlerWithAuth(ServeRAGMessageIndexStatus, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestServeRAGMessageIndexStatus_InvalidID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/rag/message-index-status?id=abc", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGMessageIndexStatus, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeRAGMessageIndexStatus_RemoteNoProjectDenied(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/rag/message-index-status?id=1", nil)
	// Default RemoteAddr is 192.0.2.1 (non-localhost)
	w := callHandlerWithAuth(ServeRAGMessageIndexStatus, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestServeRAGMessageIndexStatus_WithRAGStore(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	origStore := rag.GlobalStore
	t.Cleanup(func() { rag.GlobalStore = origStore })
	ragStore := setupRAGStore(t)
	rag.GlobalStore = ragStore

	msgID, err := service.AddChatMessage(env.ProjectDir, "claude", "", "user", "hello", nil, false, "NewSession")
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/rag/message-index-status?id="+fmt.Sprint(msgID), nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGMessageIndexStatus, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result map[string]any
	err = json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	assert.Contains(t, result, "fts_indexed")
	assert.Contains(t, result, "vec_indexed")
}

func TestServeRAGMessageIndexStatus_LocalhostNoProject(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	msgID, err := service.AddChatMessage(env.ProjectDir, "claude", "", "user", "hello", nil, false, "NewSession")
	require.NoError(t, err)

	model.CookieToken = "instance-key"
	req := newRequest(t, http.MethodGet, "/api/rag/message-index-status?id="+fmt.Sprint(msgID), nil)
	req.RemoteAddr = "127.0.0.1:12345"
	withAIToken(req)
	w := callHandlerWithAuth(ServeRAGMessageIndexStatus, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

// ---------- ServeRAGStatus ----------

func TestServeRAGStatus_MethodCheck(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/rag/status", nil)
	w := callHandlerWithAuth(ServeRAGStatus, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeRAGStatus_ReturnsFields(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/rag/status", nil)
	w := callHandlerWithAuth(ServeRAGStatus, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	assert.Contains(t, result, "available")
	assert.Contains(t, result, "mode")
	assert.Contains(t, result, "has_fts_data")
	assert.Contains(t, result, "has_vec_data")
	assert.Contains(t, result, "embedder_healthy")
	assert.Contains(t, result, "total_messages")
	assert.Contains(t, result, "indexed_messages")
	assert.Contains(t, result, "embedded_messages")
	assert.Contains(t, result, "fts_size_bytes")
	assert.Contains(t, result, "vec_size_bytes")
}

func TestServeRAGStatus_VectorDisabled(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// With nil GlobalStore (RAG not initialized), mode should be "none"
	req := newRequest(t, http.MethodGet, "/api/rag/status", nil)
	w := callHandlerWithAuth(ServeRAGStatus, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	// Nil ragStore: mode="none" (config-based — RAG not initialized)
	assert.Equal(t, "none", result["mode"])
	assert.Equal(t, false, result["has_vec_data"])
	assert.Equal(t, false, result["embedder_healthy"])
}

func TestServeRAGStatus_ProgressCounts(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Insert some messages
	_, err := service.AddChatMessage(env.ProjectDir, "claude", "", "user", "hello", nil, false, "NewSession")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", "", "user", "world", nil, false, "NewSession")
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/rag/status", nil)
	w := callHandlerWithAuth(ServeRAGStatus, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result map[string]any
	err = json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	// 2 messages inserted, none indexed yet
	assert.Equal(t, float64(2), result["total_messages"])
	assert.Equal(t, float64(0), result["indexed_messages"])
}

func TestServeRAGStatus_NilStore(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origStore := rag.GlobalStore
	origEmbedder := rag.GlobalEmbedder
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalEmbedder = origEmbedder
	})
	rag.GlobalStore = nil
	rag.GlobalEmbedder = nil

	req := newRequest(t, http.MethodGet, "/api/rag/status", nil)
	w := callHandlerWithAuth(ServeRAGStatus, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	assert.Equal(t, false, result["available"])
	assert.Equal(t, "none", result["mode"])
	assert.Equal(t, float64(0), result["embedded_messages"])
}

func TestServeRAGStatus_WithStore_HybridMode(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origStore := rag.GlobalStore
	origEmbedder := rag.GlobalEmbedder
	origVectorEnabled := model.ConfigInstance.RAG.VectorEnabled
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalEmbedder = origEmbedder
		model.ConfigInstance.RAG.VectorEnabled = origVectorEnabled
	})

	ragStore := setupRAGStore(t)
	rag.GlobalStore = ragStore
	rag.GlobalEmbedder = setupWorkingMockEmbedder(t)
	model.ConfigInstance.RAG.VectorEnabled = true
	rag.SetEmbedderHealthy(true)

	req := newRequest(t, http.MethodGet, "/api/rag/status", nil)
	w := callHandlerWithAuth(ServeRAGStatus, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	// Config-based mode: ragStore + VectorEnabled + embedder healthy → "hybrid"
	assert.Equal(t, "hybrid", result["mode"])
	assert.Contains(t, result, "embedded_messages")
}

func TestServeRAGStatus_WithStore_FtsOnlyMode(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origStore := rag.GlobalStore
	origEmbedder := rag.GlobalEmbedder
	origVectorEnabled := model.ConfigInstance.RAG.VectorEnabled
	origEmbedderHealthy := rag.EmbedderHealthy()
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalEmbedder = origEmbedder
		model.ConfigInstance.RAG.VectorEnabled = origVectorEnabled
		rag.SetEmbedderHealthy(origEmbedderHealthy)
	})

	ragStore := setupRAGStore(t)
	rag.GlobalStore = ragStore
	rag.GlobalEmbedder = nil
	model.ConfigInstance.RAG.VectorEnabled = false
	rag.SetEmbedderHealthy(false)

	req := newRequest(t, http.MethodGet, "/api/rag/status", nil)
	w := callHandlerWithAuth(ServeRAGStatus, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	// Config-based mode: ragStore + !VectorEnabled → "fts"
	assert.Equal(t, "fts", result["mode"])
	assert.Equal(t, false, result["embedder_healthy"])
}

// ---------- ServeRAGSessionSearch ----------

func TestServeRAGSessionSearch_MethodCheck(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/rag/session-search", nil)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeRAGSessionSearch_EmptyQueryBrowsesRecentSessions(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Insert sessions in non-chronological order to verify newest-first output.
	insertSession(t, env.ProjectDir, "sess-old", "Old session", "2024-01-01 10:00:00", false, "")
	insertSession(t, env.ProjectDir, "sess-new", "New session", "2024-03-01 10:00:00", false, "")
	insertSession(t, env.ProjectDir, "sess-arch", "Archived session", "2024-02-01 10:00:00", true, "")

	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result struct {
		Sessions []struct {
			SessionID  string `json:"session_id"`
			Title      string `json:"session_title"`
			Archived   bool   `json:"archived"`
			MatchCount int    `json:"match_count"`
		} `json:"sessions"`
		Total int    `json:"total"`
		Mode  string `json:"mode"`
	}
	err := json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)

	assert.Equal(t, 3, result.Total)
	assert.Equal(t, "recent", result.Mode)
	require.Len(t, result.Sessions, 3)
	// Newest first (reverse chronological).
	assert.Equal(t, "sess-new", result.Sessions[0].SessionID)
	assert.Equal(t, "sess-arch", result.Sessions[1].SessionID)
	assert.Equal(t, "sess-old", result.Sessions[2].SessionID)
	// Archived sessions are included.
	assert.True(t, result.Sessions[1].Archived)
	// Browse mode has no search hits, so no match count is reported.
	assert.Zero(t, result.Sessions[0].MatchCount)
	assert.Zero(t, result.Sessions[1].MatchCount)
	assert.Zero(t, result.Sessions[2].MatchCount)
}

func TestServeRAGSessionSearch_BrowseCursorPagination(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Four sessions; RAG.SearchLimit is 100 by default, so drive pagination by
	// passing an explicit small limit via config is not possible here. Instead
	// verify has_more is false when the whole set fits, and that a cursor
	// narrows the result set correctly.
	insertSession(t, env.ProjectDir, "s1", "S1", "2024-01-01 10:00:00", false, "")
	insertSession(t, env.ProjectDir, "s2", "S2", "2024-02-01 10:00:00", false, "")
	insertSession(t, env.ProjectDir, "s3", "S3", "2024-03-01 10:00:00", false, "")

	type resp struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
		} `json:"sessions"`
		HasMore bool `json:"has_more"`
	}

	// First page (all three fit) → has_more false.
	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	require.Equal(t, http.StatusOK, w.Code)
	var page1 resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page1))
	require.Len(t, page1.Sessions, 3)
	assert.False(t, page1.HasMore)

	// Cursor after s3 (newest) → only older rows remain.
	req = newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{
		"cursor":    "2024-03-01T10:00:00Z",
		"cursor_id": "s3",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w = callHandlerWithAuth(ServeRAGSessionSearch, req)
	require.Equal(t, http.StatusOK, w.Code)
	var page2 resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page2))
	require.Len(t, page2.Sessions, 2)
	assert.Equal(t, "s2", page2.Sessions[0].SessionID)
	assert.Equal(t, "s1", page2.Sessions[1].SessionID)
}

func TestServeRAGSessionSearch_EmptyQueryRemoteNoProjectDenied(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{})
	// Default RemoteAddr is 192.0.2.1 (non-localhost)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestServeRAGSessionSearch_BrowseArchiveFilter(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	insertSession(t, env.ProjectDir, "active-1", "Active", "2024-01-01 10:00:00", false, "")
	insertSession(t, env.ProjectDir, "arch-1", "Archived", "2024-02-01 10:00:00", true, "")

	type resp struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
			Archived  bool   `json:"archived"`
		} `json:"sessions"`
		Total int `json:"total"`
	}

	// Active only.
	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"archived": "active"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)
	var active resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &active))
	require.Len(t, active.Sessions, 1)
	assert.Equal(t, "active-1", active.Sessions[0].SessionID)
	assert.False(t, active.Sessions[0].Archived)

	// Archived only.
	req = newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"archived": "archived"})
	req = withProjectCookie(req, env.ProjectDir)
	w = callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)
	var arch resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &arch))
	require.Len(t, arch.Sessions, 1)
	assert.Equal(t, "arch-1", arch.Sessions[0].SessionID)
	assert.True(t, arch.Sessions[0].Archived)

	// All (default) includes both.
	req = newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{})
	req = withProjectCookie(req, env.ProjectDir)
	w = callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)
	var all resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &all))
	assert.Equal(t, 2, all.Total)
}

// TestServeRAGSessionSearch_TypeFilter covers the type filter in browse mode.
// Browse never mixes kinds: "all"/"chat" list conversations, only "task" lists
// task executions.
func TestServeRAGSessionSearch_BrowseTypeFilter(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	insertSession(t, env.ProjectDir, "conv", "Conversation", "2024-01-01 10:00:00", false, "")
	insertSession(t, env.ProjectDir, "job", "Task run", "2024-02-01 10:00:00", false, "scheduled")

	type resp struct {
		Sessions []struct {
			SessionID   string `json:"session_id"`
			SessionType string `json:"session_type"`
		} `json:"sessions"`
		Total int `json:"total"`
	}

	// Default → conversations only, and the type is reported for the badge.
	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)
	var all resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &all))
	require.Len(t, all.Sessions, 1)
	assert.Equal(t, "conv", all.Sessions[0].SessionID)
	assert.Equal(t, "chat", all.Sessions[0].SessionType)

	// Explicit "task" switches to task executions instead.
	req = newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"session_type": "task"})
	req = withProjectCookie(req, env.ProjectDir)
	w = callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)
	var task resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &task))
	require.Len(t, task.Sessions, 1)
	assert.Equal(t, "job", task.Sessions[0].SessionID)
	assert.Equal(t, "scheduled", task.Sessions[0].SessionType)
}

// TestServeRAGSessionSearch_BrowseGroupTypeFilter covers the new "group" type
// filter: the three concrete types are mutually exclusive, so "chat" no longer
// drags group chats in with it and "group" lists only group chats.
func TestServeRAGSessionSearch_BrowseGroupTypeFilter(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	insertSession(t, env.ProjectDir, "conv", "Conversation", "2024-01-01 10:00:00", false, "")
	insertSession(t, env.ProjectDir, "grp", "Group chat", "2024-02-01 10:00:00", false, "group")

	type resp struct {
		Sessions []struct {
			SessionID   string `json:"session_id"`
			SessionType string `json:"session_type"`
		} `json:"sessions"`
	}

	// Default "all" → both visible conversations (chat + group).
	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)
	var all resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &all))
	require.Len(t, all.Sessions, 2)

	// "chat" → the 1:1 conversation only, no group.
	req = newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"session_type": "chat"})
	req = withProjectCookie(req, env.ProjectDir)
	w = callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)
	var chat resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &chat))
	require.Len(t, chat.Sessions, 1)
	assert.Equal(t, "conv", chat.Sessions[0].SessionID)

	// "group" → the group chat only.
	req = newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"session_type": "group"})
	req = withProjectCookie(req, env.ProjectDir)
	w = callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)
	var group resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &group))
	require.Len(t, group.Sessions, 1)
	assert.Equal(t, "grp", group.Sessions[0].SessionID)
	assert.Equal(t, "group", group.Sessions[0].SessionType)
}

// TestServeRAGSessionSearch_WorkflowNodeTypeFilter covers the "workflow" type
// filter: it selects ONLY workflow NODE sessions (stored as workflow_node —
// one node execution's own conversation), and "all" includes them too so a
// plain search finds workflow content. The run session itself carries no node
// speech and is never listed by the "workflow" filter.
func TestServeRAGSessionSearch_WorkflowNodeTypeFilter(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	insertSession(t, env.ProjectDir, "conv", "Conversation", "2024-01-01 10:00:00", false, "")
	insertSession(t, env.ProjectDir, "run", "Workflow run", "2024-02-01 10:00:00", false, "workflow")
	insertSession(t, env.ProjectDir, "node", "流程 · 步骤", "2024-03-01 10:00:00", false, "workflow_node")

	type resp struct {
		Sessions []struct {
			SessionID      string `json:"session_id"`
			SessionType    string `json:"session_type"`
			WorkflowTarget *struct {
				RunSessionID string `json:"run_session_id"`
				NodeID       string `json:"node_id"`
				NodeName     string `json:"node_name"`
				ExecID       string `json:"exec_id"`
			} `json:"workflow_target"`
		} `json:"sessions"`
	}

	// "workflow" → the node session only.
	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"session_type": "workflow"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)
	var wf resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &wf))
	require.Len(t, wf.Sessions, 1)
	assert.Equal(t, "node", wf.Sessions[0].SessionID)
	assert.Equal(t, "workflow_node", wf.Sessions[0].SessionType)

	// "all" → visible sessions (chat + workflow run) plus the node session.
	req = newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"session_type": "all"})
	req = withProjectCookie(req, env.ProjectDir)
	w = callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)
	var all resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &all))
	ids := make([]string, 0, len(all.Sessions))
	for _, s := range all.Sessions {
		ids = append(ids, s.SessionID)
	}
	assert.ElementsMatch(t, []string{"conv", "run", "node"}, ids)
}

// TestServeRAGSessionSearch_WorkflowTargetEnriched covers the handler-side
// target lookup: a workflow NODE session result carries the run + node it
// belongs to, so the drawer can jump to that run's node view instead of
// opening the hidden session as a plain chat.
func TestServeRAGSessionSearch_WorkflowTargetEnriched(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	insertSession(t, env.ProjectDir, "run", "Workflow run", "2024-02-01 10:00:00", false, "workflow")
	insertSession(t, env.ProjectDir, "node", "流程 · 步骤", "2024-03-01 10:00:00", false, "workflow_node")
	_, err := store.WriteExec(dbschema.WorkflowRunsDDL)
	require.NoError(t, err)
	_, err = store.WriteExec(dbschema.WorkflowRunNodesDDL)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO workflow_runs (id, workflow_id, snapshot_json, status, session_id) VALUES (?, ?, ?, ?, ?)`,
		"run-1", "wf-1", "{}", "succeeded", "run")
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO workflow_run_nodes (id, run_id, node_id, node_name, status, session_id) VALUES (?, ?, ?, ?, ?, ?)`,
		"exec-1", "run-1", "n1", "步骤", "succeeded", "node")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"session_type": "workflow"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result struct {
		Sessions []struct {
			SessionID      string `json:"session_id"`
			WorkflowTarget *struct {
				RunSessionID string `json:"run_session_id"`
				NodeID       string `json:"node_id"`
				NodeName     string `json:"node_name"`
				ExecID       string `json:"exec_id"`
			} `json:"workflow_target"`
		} `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Len(t, result.Sessions, 1)
	require.NotNil(t, result.Sessions[0].WorkflowTarget)
	assert.Equal(t, "run", result.Sessions[0].WorkflowTarget.RunSessionID)
	assert.Equal(t, "n1", result.Sessions[0].WorkflowTarget.NodeID)
	assert.Equal(t, "步骤", result.Sessions[0].WorkflowTarget.NodeName)
	assert.Equal(t, "exec-1", result.Sessions[0].WorkflowTarget.ExecID)
}

// TestServeRAGSessionSearch_GroupMembersEnriched covers the handler-side member
// preview: a group result must carry group_members (so the drawer renders the
// stacked avatars) while a 1:1 result must not.
func TestServeRAGSessionSearch_GroupMembersEnriched(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	insertSession(t, env.ProjectDir, "conv", "Conversation", "2024-01-01 10:00:00", false, "")
	insertSession(t, env.ProjectDir, "grp", "Group chat", "2024-02-01 10:00:00", false, "group")

	projectID := store.ProjectIDForTest(t, env.ProjectDir)
	// Two active member rows bound to the group. The host pointer lives in the
	// group row's context_state, which is what drives isHost on the preview.
	_, err := store.UnsafeDBForTest().Exec(
		"UPDATE chat_sessions SET context_state = ? WHERE id = 'grp'",
		`{"host_member_id":"gm1"}`,
	)
	require.NoError(t, err)
	for _, m := range []struct{ id, agentID, name string }{
		{"gm1", "agent-host", "Host"},
		{"gm2", "agent-peer", "Peer"},
	} {
		_, err = store.UnsafeDBForTest().Exec(
			"INSERT INTO chat_sessions (id, project_id, backend, title, agent_name, agent_id, session_type, group_id, archived, created_at, updated_at) VALUES (?, ?, 'claude', '', ?, ?, 'group_member', 'grp', 0, '2024-02-01 10:00:00', '2024-02-01 10:00:00')",
			m.id, projectID, m.name, m.agentID,
		)
		require.NoError(t, err)
	}

	type member struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		IsHost bool   `json:"isHost"`
	}
	type sess struct {
		SessionID     string            `json:"session_id"`
		SessionType   string            `json:"session_type"`
		GroupMembers  []member          `json:"group_members"`
		GroupSpeakers map[string]string `json:"group_speakers"`
	}
	type resp struct {
		Sessions []sess `json:"sessions"`
	}

	// Browse path (empty query).
	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)
	var got resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Len(t, got.Sessions, 2)

	byID := map[string]sess{}
	for _, s := range got.Sessions {
		byID[s.SessionID] = s
	}
	// The group row carries both members, host first.
	require.Len(t, byID["grp"].GroupMembers, 2)
	assert.Equal(t, "gm1", byID["grp"].GroupMembers[0].ID)
	assert.True(t, byID["grp"].GroupMembers[0].IsHost)
	assert.Equal(t, "Host", byID["grp"].GroupMembers[0].Name)
	// The speaker roster resolves member row ids to names.
	assert.Equal(t, "Host", byID["grp"].GroupSpeakers["gm1"])
	assert.Equal(t, "Peer", byID["grp"].GroupSpeakers["gm2"])
	// The 1:1 conversation has no member preview or roster.
	assert.Empty(t, byID["conv"].GroupMembers)
	assert.Empty(t, byID["conv"].GroupSpeakers)
}

// TestServeRAGSessionSearch_GroupMembersEnrichedOnSearchPath covers the SECOND
// enrichment call site — the content-search branch (non-empty query). The browse
// test above exercises the other call site; deleting either must fail a test.
func TestServeRAGSessionSearch_GroupMembersEnrichedOnSearchPath(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	origStore := rag.GlobalStore
	origEmbedder := rag.GlobalEmbedder
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalEmbedder = origEmbedder
	})

	insertSession(t, env.ProjectDir, "grp", "Group chat", "2024-02-01 10:00:00", false, "group")
	projectID := store.ProjectIDForTest(t, env.ProjectDir)
	// GroupMembersForGroups reads the host pointer from the group row's
	// context_state via json_extract, so a real group row carries valid JSON.
	_, err := store.UnsafeDBForTest().Exec(
		"UPDATE chat_sessions SET context_state = ? WHERE id = 'grp'",
		`{"host_member_id":"gm1"}`,
	)
	require.NoError(t, err)
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_name, agent_id, session_type, group_id, archived, created_at, updated_at) VALUES ('gm1', ?, 'claude', '', 'Host', 'agent-host', 'group_member', 'grp', 0, '2024-02-01 10:00:00', '2024-02-01 10:00:00')",
		projectID,
	)
	require.NoError(t, err)

	ragStore := setupRAGStore(t)
	rag.GlobalStore = ragStore
	rag.GlobalEmbedder = nil // FTS-only; no embedder needed.
	require.NoError(t, ragStore.InsertChunks([]rag.Chunk{{
		SessionID: "grp", MessageID: 1, ChunkText: "database query optimization",
		ChunkTextSegmented: rag.SegmentText("database query optimization"),
		ChunkIndex:         0, TokenCount: 3, ProjectPath: env.ProjectDir,
		Backend: "claude", Role: "assistant", AgentID: "gm1",
	}}))

	type sess struct {
		SessionID     string            `json:"session_id"`
		GroupMembers  []json.RawMessage `json:"group_members"`
		GroupSpeakers map[string]string `json:"group_speakers"`
	}
	type resp struct {
		Sessions []sess `json:"sessions"`
	}

	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"q": "database"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)
	var got resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.Len(t, got.Sessions, 1)
	// The search branch must enrich too.
	require.Len(t, got.Sessions[0].GroupMembers, 1)
	assert.Equal(t, "Host", got.Sessions[0].GroupSpeakers["gm1"])
}

func TestServeRAGSessionSearch_BrowseSortOldest(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	insertSession(t, env.ProjectDir, "new", "New", "2024-03-01 10:00:00", false, "")
	insertSession(t, env.ProjectDir, "old", "Old", "2024-01-01 10:00:00", false, "")
	insertSession(t, env.ProjectDir, "mid", "Mid", "2024-02-01 10:00:00", false, "")

	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"sort": "oldest"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
		} `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Len(t, result.Sessions, 3)
	assert.Equal(t, "old", result.Sessions[0].SessionID)
	assert.Equal(t, "mid", result.Sessions[1].SessionID)
	assert.Equal(t, "new", result.Sessions[2].SessionID)
}

func TestServeRAGSessionSearch_BrowseOmitsMessageContent(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	insertSession(t, env.ProjectDir, "sess-c", "Session", "2024-01-01 10:00:00", false, "")
	_, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend) VALUES (?, 'user', 'First message here', ?, 'claude')",
		env.ProjectDir, "sess-c",
	)
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result struct {
		Sessions []struct {
			SessionID  string `json:"session_id"`
			MatchCount int    `json:"match_count"`
			Chunks     []struct {
				ChunkText string `json:"chunk_text"`
				Role      string `json:"role"`
			} `json:"chunks"`
		} `json:"sessions"`
	}
	err = json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	require.Len(t, result.Sessions, 1)
	assert.Zero(t, result.Sessions[0].MatchCount)
	// Browse mode must not attach message content: it is fetched lazily by the
	// detail view to keep the list query cheap.
	assert.Empty(t, result.Sessions[0].Chunks)
}

// ---------- ServeRAGSessionFirstMessage ----------

func TestServeRAGSessionFirstMessage_MethodCheck(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/rag/session-first-message?session_id=x", nil)
	w := callHandlerWithAuth(ServeRAGSessionFirstMessage, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeRAGSessionFirstMessage_MissingSessionID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/rag/session-first-message", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionFirstMessage, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeRAGSessionFirstMessage_ReturnsEarliestMessage(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	insertSession(t, env.ProjectDir, "sess-fm", "Session", "2024-01-01 10:00:00", false, "")
	_, err := store.UnsafeDBForTest().Exec(
		`INSERT INTO chat_history (project_id, role, content, session_id, backend, created_at) VALUES
		 (?, 'assistant', 'second', 'sess-fm', 'claude', '2024-01-02 10:00:00'),
		 (?, 'user', 'first', 'sess-fm', 'claude', '2024-01-01 10:00:00')`,
		store.ProjectIDForTest(t, env.ProjectDir), store.ProjectIDForTest(t, env.ProjectDir),
	)
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/rag/session-first-message?session_id=sess-fm", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionFirstMessage, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, "user", result.Role)
	assert.Equal(t, "first", result.Content)
}

func TestServeRAGSessionFirstMessage_ArchivedSessionAllowed(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	insertSession(t, env.ProjectDir, "sess-arch", "Archived", "2024-01-01 10:00:00", true, "")
	_, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend) VALUES (?, 'user', 'hello', 'sess-arch', 'claude')",
		env.ProjectDir,
	)
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/rag/session-first-message?session_id=sess-arch", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionFirstMessage, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result struct {
		Content string `json:"content"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, "hello", result.Content)
}

func TestServeRAGSessionFirstMessage_EmptySessionReturnsEmpty(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	insertSession(t, env.ProjectDir, "sess-empty", "Empty", "2024-01-01 10:00:00", false, "")

	req := newRequest(t, http.MethodGet, "/api/rag/session-first-message?session_id=sess-empty", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionFirstMessage, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result struct {
		MessageID int64  `json:"message_id"`
		Content   string `json:"content"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Zero(t, result.MessageID)
	assert.Empty(t, result.Content)
}

func TestServeRAGSessionFirstMessage_WrongProjectDenied(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	insertSession(t, env.ProjectDir, "sess-p", "Session", "2024-01-01 10:00:00", false, "")

	otherProject := filepath.Join(filepath.Dir(env.ProjectDir), "other-first-msg")
	_ = os.MkdirAll(otherProject, 0o755)

	req := newRequest(t, http.MethodGet, "/api/rag/session-first-message?session_id=sess-p", nil)
	req = withProjectCookie(req, otherProject)
	w := callHandlerWithAuth(ServeRAGSessionFirstMessage, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestServeRAGSessionFirstMessage_RemoteNoProjectDenied(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/rag/session-first-message?session_id=x", nil)
	// Default RemoteAddr is 192.0.2.1 (non-localhost)
	w := callHandlerWithAuth(ServeRAGSessionFirstMessage, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestServeRAGSessionSearch_BrowseModeDBError(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Drop chat_sessions so GetRecentSessions fails → RecentSessions returns an
	// error → the handler responds 503.
	_, err := store.UnsafeDBForTest().Exec("DROP TABLE chat_sessions")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestServeRAGSessionSearch_RemoteNoProjectDenied(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"q": "test"})
	// Default RemoteAddr is 192.0.2.1 (non-localhost)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// A nil ragStore means RAG is not configured, not that search is impossible: the
// title channel is plain SQL and still answers, so the request succeeds with
// title matches instead of a 503.
func TestServeRAGSessionSearch_NilStoreFallsBackToTitleSearch(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	origStore := rag.GlobalStore
	origEmbedder := rag.GlobalEmbedder
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalEmbedder = origEmbedder
	})
	rag.GlobalStore = nil
	rag.GlobalEmbedder = nil

	insertSession(t, env.ProjectDir, "sess-named", "数据库优化讨论", "2024-01-01 10:00:00", false, "")

	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"q": "数据库"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result struct {
		Sessions []struct {
			SessionID  string `json:"session_id"`
			TitleMatch bool   `json:"title_match"`
		} `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Len(t, result.Sessions, 1)
	assert.Equal(t, "sess-named", result.Sessions[0].SessionID)
	assert.True(t, result.Sessions[0].TitleMatch)
}

// A query matching no title still succeeds (empty result), rather than erroring.
func TestServeRAGSessionSearch_NilStoreNoTitleMatchIsEmpty(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	origStore := rag.GlobalStore
	origEmbedder := rag.GlobalEmbedder
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalEmbedder = origEmbedder
	})
	rag.GlobalStore = nil
	rag.GlobalEmbedder = nil

	insertSession(t, env.ProjectDir, "sess-named", "数据库优化讨论", "2024-01-01 10:00:00", false, "")

	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"q": "前端重构"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result struct {
		Sessions []any `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Empty(t, result.Sessions)
}

// The title channel must respect the project cookie: a session in another
// project is never returned, even when its title matches.
func TestServeRAGSessionSearch_TitleMatchRespectsProjectScope(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	origStore := rag.GlobalStore
	origEmbedder := rag.GlobalEmbedder
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalEmbedder = origEmbedder
	})
	rag.GlobalStore = nil
	rag.GlobalEmbedder = nil

	otherProject := filepath.Join(filepath.Dir(env.ProjectDir), "other-title-search")
	_ = os.MkdirAll(otherProject, 0o755)
	insertSession(t, otherProject, "sess-elsewhere", "数据库优化讨论", "2024-01-01 10:00:00", false, "")

	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"q": "数据库"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result struct {
		Sessions []any `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Empty(t, result.Sessions, "another project's session must not leak in")
}

func TestServeRAGSessionSearch_EmptyResultsArray(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	origStore := rag.GlobalStore
	origEmbedder := rag.GlobalEmbedder
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalEmbedder = origEmbedder
	})

	ragStore := setupRAGStore(t)
	rag.GlobalStore = ragStore
	embedder := setupWorkingMockEmbedder(t)
	rag.GlobalEmbedder = embedder

	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"q": "test"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var result map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &result)
	require.NoError(t, err)
	sessions, ok := result["sessions"].([]any)
	assert.True(t, ok, "sessions should be an array")
	assert.Empty(t, sessions)
}

func TestServeRAGSessionSearch_LocalhostGlobalSearch(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origStore := rag.GlobalStore
	origEmbedder := rag.GlobalEmbedder
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalEmbedder = origEmbedder
	})

	ragStore := setupRAGStore(t)
	rag.GlobalStore = ragStore
	embedder := setupWorkingMockEmbedder(t)
	rag.GlobalEmbedder = embedder

	model.CookieToken = "instance-key"
	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"q": "test"})
	req.RemoteAddr = "127.0.0.1:12345"
	withAIToken(req)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

// ---------- Time-range filtering ----------

// withFixedZone runs fn with time.Local pinned to the given offset, restoring
// it afterwards. The stored timestamps are UTC while the user picks days in
// their own zone, so the date-only branch is only exercised meaningfully under
// a non-UTC zone.
func withFixedZone(t *testing.T, offsetSeconds int, fn func()) {
	t.Helper()
	orig := time.Local
	time.Local = time.FixedZone("TEST", offsetSeconds)
	t.Cleanup(func() { time.Local = orig })
	fn()
}

func TestNormalizeTimeBound(t *testing.T) {
	// Empty and whitespace-only inputs mean "no bound".
	assert.Equal(t, "", normalizeTimeBound("", false))
	assert.Equal(t, "", normalizeTimeBound("   ", true))

	// Unparseable input passes through so the caller binds something predictable.
	assert.Equal(t, "not-a-date", normalizeTimeBound("not-a-date", false))

	// A date-only bound is a LOCAL calendar day, emitted as the matching UTC
	// instant. Pinned to UTC+8, "2024-03-01" therefore starts at 2024-02-29
	// 16:00 UTC — not 2024-03-01 00:00 UTC, which is what a naive parse (and
	// the original bug) produced.
	withFixedZone(t, 8*3600, func() {
		assert.Equal(t, "2024-02-29 16:00:00", normalizeTimeBound("2024-03-01", false))
		// The upper bound is the last second of the local day, with a
		// fractional suffix so it sorts after rag_chunks' "… +0000 UTC" text.
		assert.Equal(t, "2024-03-01 15:59:59.999999", normalizeTimeBound("2024-03-01", true))
	})

	// The two branches must agree: an RFC3339 instant that equals local
	// midnight must normalize to the same bound as the date-only form.
	withFixedZone(t, 8*3600, func() {
		localMidnight := time.Date(2024, 3, 1, 0, 0, 0, 0, time.Local)
		assert.Equal(t,
			normalizeTimeBound("2024-03-01", false),
			normalizeTimeBound(localMidnight.Format(time.RFC3339), false))
	})

	// A UTC-5 zone must produce a different instant than UTC+8 for the same
	// calendar day, proving the offset is actually applied.
	withFixedZone(t, -5*3600, func() {
		assert.Equal(t, "2024-03-01 05:00:00", normalizeTimeBound("2024-03-01", false))
	})

	// RFC3339 is an absolute instant: the same string normalizes identically
	// regardless of the machine's zone.
	assert.Equal(t, "2024-03-01 10:30:00", normalizeTimeBound("2024-03-01T10:30:00Z", false))
	withFixedZone(t, 8*3600, func() {
		assert.Equal(t, "2024-03-01 10:30:00", normalizeTimeBound("2024-03-01T10:30:00Z", false))
	})

	// endOfDay only widens date-only input; an explicit RFC3339 upper bound is
	// used verbatim (plus the suffix that keeps sub-second rows included).
	assert.Equal(t, "2024-03-01 10:30:00.999999", normalizeTimeBound("2024-03-01T10:30:00Z", true))
}

func TestNormalizeTimeBound_UpperBoundIncludesSuffixedRow(t *testing.T) {
	// rag_chunks stores "2026-09-10 15:59:59 +0000 UTC" (UTC with a suffix).
	// The end-of-day bound must sort at or after that text, otherwise the last
	// second of the range is silently dropped.
	withFixedZone(t, 8*3600, func() {
		// Local day 2026-09-10 in UTC+8 ends at 2026-09-10 15:59:59 UTC.
		bound := normalizeTimeBound("2026-09-10", true)
		stored := "2026-09-10 15:59:59 +0000 UTC"
		assert.LessOrEqual(t, stored, bound, "stored row must fall inside the upper bound")

		// And a row just past the boundary must stay outside.
		assert.Less(t, bound, "2026-09-10 16:00:00 +0000 UTC")
	})
}

func TestNormalizeTimeBound_MatchesStoredUTCFormat(t *testing.T) {
	// Regression guard: chat_sessions stores UTC (DEFAULT CURRENT_TIMESTAMP)
	// and rag_chunks stores UTC with a suffix. A session created at local 02:00
	// in UTC+8 is stored as the previous day 18:00 UTC, and must fall inside the
	// local day's window.
	withFixedZone(t, 8*3600, func() {
		from := normalizeTimeBound("2026-09-10", false)
		to := normalizeTimeBound("2026-09-10", true)

		// Local 2026-09-10 02:00 in UTC+8 → stored UTC text.
		localEarly := time.Date(2026, 9, 10, 2, 0, 0, 0, time.Local).UTC()
		stored := localEarly.Format("2006-01-02 15:04:05")
		assert.Equal(t, "2026-09-09 18:00:00", stored)
		assert.LessOrEqual(t, from, stored, "early local session must be inside the range")
		assert.LessOrEqual(t, stored, to, "early local session must be inside the range")

		// Local 2026-09-10 23:00 is stored as 15:00 UTC the same day.
		localLate := time.Date(2026, 9, 10, 23, 0, 0, 0, time.Local).UTC()
		assert.LessOrEqual(t, from, localLate.Format("2006-01-02 15:04:05"))
		assert.LessOrEqual(t, localLate.Format("2006-01-02 15:04:05"), to)

		// A session from the neighboring local day must stay outside.
		prevDay := time.Date(2026, 9, 9, 23, 59, 59, 0, time.Local).UTC().Format("2006-01-02 15:04:05")
		assert.Less(t, prevDay, from)
	})
}

func TestNormalizeTimeBound_DSTTransitionDay(t *testing.T) {
	// America/New_York springs forward on 2024-03-10 (02:00 → 03:00). A 24h
	// Add would overshoot into the next day; AddDate lands on local midnight.
	ny, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	orig := time.Local
	time.Local = ny
	defer func() { time.Local = orig }()

	assert.Equal(t, "2024-03-11 03:59:59.999999", normalizeTimeBound("2024-03-10", true))
}

func TestServeRAGSessionSearch_BrowseTimeRangeFilter(t *testing.T) {
	// Pin the zone: date-only bounds are read as local days, so the day
	// boundaries (and therefore which sessions fall inside) depend on the
	// machine's offset. UTC keeps the expected results stable.
	withFixedZone(t, 0, func() {
		env, teardown := setupTestEnv(t)
		defer teardown()
		browseTimeRangeFilter(t, env.ProjectDir)
	})
}

func browseTimeRangeFilter(t *testing.T, projectDir string) {
	t.Helper()

	insertSession(t, projectDir, "jan", "Jan", "2024-01-15 10:00:00", false, "")
	insertSession(t, projectDir, "feb", "Feb", "2024-02-15 10:00:00", false, "")
	insertSession(t, projectDir, "mar", "Mar", "2024-03-15 10:00:00", false, "")

	type resp struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
		} `json:"sessions"`
		Total int `json:"total"`
	}

	// Date-only bounds select the whole February window.
	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{
		"from": "2024-02-01",
		"to":   "2024-02-29",
	})
	req = withProjectCookie(req, projectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	require.Equal(t, http.StatusOK, w.Code)
	var feb resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &feb))
	require.Len(t, feb.Sessions, 1)
	assert.Equal(t, "feb", feb.Sessions[0].SessionID)

	// A single-day bound must include sessions created later that day (the
	// endOfDay expansion is what makes this work with the stored timestamp).
	req = newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{
		"from": "2024-03-15",
		"to":   "2024-03-15",
	})
	req = withProjectCookie(req, projectDir)
	w = callHandlerWithAuth(ServeRAGSessionSearch, req)
	require.Equal(t, http.StatusOK, w.Code)
	var day resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &day))
	require.Len(t, day.Sessions, 1)
	assert.Equal(t, "mar", day.Sessions[0].SessionID)

	// Lower bound only → everything from February onward.
	req = newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"from": "2024-02-01"})
	req = withProjectCookie(req, projectDir)
	w = callHandlerWithAuth(ServeRAGSessionSearch, req)
	require.Equal(t, http.StatusOK, w.Code)
	var fromFeb resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &fromFeb))
	assert.Equal(t, 2, fromFeb.Total)

	// Window with no sessions → empty list, not an error.
	req = newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{
		"from": "2025-01-01",
		"to":   "2025-12-31",
	})
	req = withProjectCookie(req, projectDir)
	w = callHandlerWithAuth(ServeRAGSessionSearch, req)
	require.Equal(t, http.StatusOK, w.Code)
	var empty resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &empty))
	assert.Equal(t, 0, empty.Total)
}

// ---------- ServeRAGRebuild ----------

func TestServeRAGRebuild_MethodNotAllowed(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/rag/rebuild", nil)
	w := callHandlerWithAuth(ServeRAGRebuild, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeRAGRebuild_NilStoreReturns503(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origStore := rag.GlobalStore
	t.Cleanup(func() { rag.GlobalStore = origStore })
	rag.GlobalStore = nil

	req := newRequest(t, http.MethodPost, "/api/rag/rebuild", nil)
	w := callHandlerWithAuth(ServeRAGRebuild, req)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// TestServeRAGRebuild_AcceptedWithoutBlocking is the core contract: the trigger
// must return 202 immediately instead of performing the rebuild inline.
//
// An inline rebuild takes minutes on a real ragStore and exceeds the frontend's 10s
// request timeout, which previously made a successful rebuild report as failure.
func TestServeRAGRebuild_AcceptedWithoutBlocking(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	origStore := rag.GlobalStore
	origCoord := rag.GlobalRebuildCoordinator
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalRebuildCoordinator = origCoord
	})

	ragStore := setupRAGStore(t)
	rag.GlobalStore = ragStore

	// Insert a message + chunk so the rebuild has real work.
	msgID, err := service.AddChatMessage(env.ProjectDir, "claude", "", "user", "hello world", nil, false, "NewSession")
	require.NoError(t, err)
	require.NoError(t, store.MarkMessageIndexed(msgID))
	require.NoError(t, ragStore.InsertChunks([]rag.Chunk{{
		SessionID: "sess-1", MessageID: msgID, ChunkText: "hello world",
		ChunkTextSegmented: rag.SegmentText("hello world"), ChunkIndex: 0, TokenCount: 2,
		ProjectPath: env.ProjectDir, Backend: "claude", Role: "user",
	}}))

	idx := rag.NewIndexer(ragStore, nil, model.RAGConfig{ChunkSize: 512, BatchSize: 50, PollInterval: "1h"})
	coord := rag.NewRebuildCoordinator(nil)
	coord.SetIndexer(idx)
	rag.GlobalRebuildCoordinator = coord

	start := time.Now()
	req := newRequest(t, http.MethodPost, "/api/rag/rebuild", nil)
	w := callHandlerWithAuth(ServeRAGRebuild, req)
	elapsed := time.Since(start)

	assert.Equal(t, http.StatusAccepted, w.Code)
	require.Less(t, elapsed, 2*time.Second,
		"the trigger must not wait for the rebuild to run")

	var result map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, "accepted", result["status"])
	// An empty body defaults to the FTS kind (bare POST must keep working).
	assert.Equal(t, "fts", result["kind"])

	assert.True(t, coord.IsRunning(), "the rebuild must be tracked after 202")
}

// TestServeRAGRebuild_KindSelection asserts each kind is routed to its own
// invalidation, so the UI can offer the three operations independently.
func TestServeRAGRebuild_KindSelection(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	for _, kind := range []string{"fts", "vector", "full"} {
		t.Run(kind, func(t *testing.T) {
			origStore := rag.GlobalStore
			origCoord := rag.GlobalRebuildCoordinator
			t.Cleanup(func() {
				rag.GlobalStore = origStore
				rag.GlobalRebuildCoordinator = origCoord
			})

			ragStore := setupRAGStore(t)
			rag.GlobalStore = ragStore
			msgID, err := service.AddChatMessage(env.ProjectDir, "claude", "", "user", "kind test", nil, false, "NewSession")
			require.NoError(t, err)
			require.NoError(t, store.MarkMessageIndexed(msgID))

			idx := rag.NewIndexer(ragStore, nil, model.RAGConfig{ChunkSize: 512, BatchSize: 50, PollInterval: "1h"})
			coord := rag.NewRebuildCoordinator(nil)
			coord.SetIndexer(idx)
			rag.GlobalRebuildCoordinator = coord

			// newRequest marshals the body itself; passing a reader would
			// double-encode and silently fall back to the default kind.
			req := newRequest(t, http.MethodPost, "/api/rag/rebuild", map[string]string{"kind": kind})
			w := callHandlerWithAuth(ServeRAGRebuild, req)
			require.Equal(t, http.StatusAccepted, w.Code, "kind %s must be accepted", kind)

			var result map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
			assert.Equal(t, kind, result["kind"])
			assert.Equal(t, kind, coord.GetStatus().Kind)
		})
	}
}

// TestServeRAGRebuild_UnknownKindRejected asserts a typo is a 400 rather than a
// silently-ignored request that appears to succeed.
func TestServeRAGRebuild_UnknownKindRejected(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origStore := rag.GlobalStore
	origCoord := rag.GlobalRebuildCoordinator
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalRebuildCoordinator = origCoord
	})

	ragStore := setupRAGStore(t)
	rag.GlobalStore = ragStore
	coord := rag.NewRebuildCoordinator(nil)
	coord.SetIndexer(rag.NewIndexer(ragStore, nil, model.RAGConfig{ChunkSize: 512, BatchSize: 50, PollInterval: "1h"}))
	rag.GlobalRebuildCoordinator = coord

	req := newRequest(t, http.MethodPost, "/api/rag/rebuild", map[string]string{"kind": "bogus"})
	w := callHandlerWithAuth(ServeRAGRebuild, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.False(t, coord.IsRunning(), "a rejected kind must not start anything")
}

// TestServeRAGRebuild_ConcurrencyConflict asserts all three kinds share ONE
// slot: previously the FTS and vector paths used separate flags and could run
// concurrently, which interleaved their writes.
func TestServeRAGRebuild_ConcurrencyConflict(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origStore := rag.GlobalStore
	origCoord := rag.GlobalRebuildCoordinator
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalRebuildCoordinator = origCoord
	})

	ragStore := setupRAGStore(t)
	rag.GlobalStore = ragStore

	idx := rag.NewIndexer(ragStore, nil, model.RAGConfig{ChunkSize: 512, BatchSize: 50, PollInterval: "1h"})
	coord := rag.NewRebuildCoordinator(nil)
	coord.SetIndexer(idx)
	rag.GlobalRebuildCoordinator = coord

	require.NoError(t, coord.Start(ragStore, rag.RebuildFTS), "first rebuild must start")

	// A DIFFERENT kind must also be rejected: one rebuild at a time, globally.
	req := newRequest(t, http.MethodPost, "/api/rag/rebuild", map[string]string{"kind": "vector"})
	w := callHandlerWithAuth(ServeRAGRebuild, req)

	assert.Equal(t, http.StatusConflict, w.Code)
}

// TestServeRAGRebuild_SegmenterUnavailable asserts the guard for the FTS kind:
// without a segmenter, re-segmentation would overwrite correctly split text with
// raw text (SegmentText degrades to an identity function).
//
// The refusal must be synchronous on the trigger, not discovered later by
// polling, and nothing may be marked stale.
func TestServeRAGRebuild_SegmenterUnavailable(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origStore := rag.GlobalStore
	origCoord := rag.GlobalRebuildCoordinator
	t.Cleanup(func() {
		rag.GlobalStore = origStore
		rag.GlobalRebuildCoordinator = origCoord
		rag.RestoreSegmenterForTest(nil)
	})

	ragStore := setupRAGStore(t)
	rag.GlobalStore = ragStore
	require.NoError(t, ragStore.InsertChunks([]rag.Chunk{{
		SessionID: "s", MessageID: 1, ChunkText: "hello", ChunkTextSegmented: "hello",
		ChunkIndex: 0, TokenCount: 1, ProjectPath: "/p", Backend: "claude", Role: "user",
	}}))

	coord := rag.NewRebuildCoordinator(nil)
	coord.SetIndexer(rag.NewIndexer(ragStore, nil, model.RAGConfig{ChunkSize: 512, BatchSize: 50, PollInterval: "1h"}))
	rag.GlobalRebuildCoordinator = coord
	rag.RestoreSegmenterForTest(nil)

	req := newRequest(t, http.MethodPost, "/api/rag/rebuild", nil)
	w := callHandlerWithAuth(ServeRAGRebuild, req)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)

	var result map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, "RAGSegmenterUnavailable", result["msgKey"])

	assert.False(t, coord.IsRunning(), "a refused trigger must not start a rebuild")

	// Nothing may have been queued: the refusal must precede the marking step.
	pending, err := ragStore.PendingResegmentCount()
	require.NoError(t, err)
	assert.Equal(t, 0, pending, "a refused rebuild must not mark chunks stale")
}

// TestServeRAGRebuildStatus_ReportsProgress covers the polling endpoint that
// replaces holding a request open for the duration of the rebuild.
func TestServeRAGRebuildStatus_ReportsProgress(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origCoord := rag.GlobalRebuildCoordinator
	t.Cleanup(func() { rag.GlobalRebuildCoordinator = origCoord })

	rag.GlobalRebuildCoordinator = rag.NewRebuildCoordinator(nil)

	req := newRequest(t, http.MethodGet, "/api/rag/rebuild/status", nil)
	w := callHandlerWithAuth(ServeRAGRebuildStatus, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var status map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &status))
	assert.Equal(t, "idle", status["status"])

	// Method must be enforced.
	req = newRequest(t, http.MethodPost, "/api/rag/rebuild/status", nil)
	w = callHandlerWithAuth(ServeRAGRebuildStatus, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// TestServeRAGRebuildStatus_NoCoordinatorReportsIdle asserts the disabled-RAG
// path reports idle rather than an error, so clients treat it uniformly.
func TestServeRAGRebuildStatus_NoCoordinatorReportsIdle(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origCoord := rag.GlobalRebuildCoordinator
	t.Cleanup(func() { rag.GlobalRebuildCoordinator = origCoord })
	rag.GlobalRebuildCoordinator = nil

	req := newRequest(t, http.MethodGet, "/api/rag/rebuild/status", nil)
	w := callHandlerWithAuth(ServeRAGRebuildStatus, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var status map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &status))
	assert.Equal(t, "idle", status["status"])
}

// ---------- scope: project / all (issue #883) ----------

// TestServeRAGSessionSearch_ScopeAllSpansProjects pins the core contract: the
// default scope stays on the cookie project, and scope=all drops the project
// filter so one search covers every project (browse mode first).
func TestServeRAGSessionSearch_ScopeAllSpansProjects(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	otherDir := filepath.Join(filepath.Dir(env.ProjectDir), "other-scope")
	_ = os.MkdirAll(otherDir, 0o755)
	insertSession(t, env.ProjectDir, "mine", "Mine", "2024-01-01 10:00:00", false, "")
	insertSession(t, otherDir, "theirs", "Theirs", "2024-02-01 10:00:00", false, "")

	type resp struct {
		Sessions []struct {
			SessionID   string `json:"session_id"`
			ProjectPath string `json:"project_path"`
		} `json:"sessions"`
		Total int `json:"total"`
	}

	// Default (scope omitted) → cookie project only.
	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	require.Equal(t, http.StatusOK, w.Code)
	var projectOnly resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &projectOnly))
	require.Len(t, projectOnly.Sessions, 1)
	assert.Equal(t, "mine", projectOnly.Sessions[0].SessionID)

	// scope=all → both projects, each row carrying its project path.
	req = newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"scope": "all"})
	req = withProjectCookie(req, env.ProjectDir)
	w = callHandlerWithAuth(ServeRAGSessionSearch, req)
	require.Equal(t, http.StatusOK, w.Code)
	var all resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &all))
	require.Len(t, all.Sessions, 2)
	assert.Equal(t, 2, all.Total)
	seen := map[string]string{}
	for _, s := range all.Sessions {
		seen[s.SessionID] = s.ProjectPath
	}
	assert.Equal(t, env.ProjectDir, seen["mine"])
	assert.Equal(t, otherDir, seen["theirs"])
}

// TestServeRAGSessionSearch_ScopeAllDropsMissingProjectDir: a hit whose project
// directory no longer exists cannot be opened (hotSwitchProject refuses it), so
// "all" scope must drop it instead of listing a dead row.
func TestServeRAGSessionSearch_ScopeAllDropsMissingProjectDir(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	goneDir := filepath.Join(filepath.Dir(env.ProjectDir), "gone-scope")
	_ = os.MkdirAll(goneDir, 0o755)
	insertSession(t, env.ProjectDir, "alive", "Alive", "2024-01-01 10:00:00", false, "")
	insertSession(t, goneDir, "dead", "Dead", "2024-02-01 10:00:00", false, "")
	require.NoError(t, os.RemoveAll(goneDir))

	type resp struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
		} `json:"sessions"`
		Total int `json:"total"`
	}

	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"scope": "all"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	require.Equal(t, http.StatusOK, w.Code)
	var all resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &all))
	require.Len(t, all.Sessions, 1)
	assert.Equal(t, "alive", all.Sessions[0].SessionID)
	assert.Equal(t, 1, all.Total)
}

// TestServeRAGSessionSearch_ScopeAllTitleChannel: the title channel honors
// scope=all too (it is the only channel that runs without RAG configured).
func TestServeRAGSessionSearch_ScopeAllTitleChannel(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	origStore := rag.GlobalStore
	t.Cleanup(func() { rag.GlobalStore = origStore })
	rag.GlobalStore = nil // no RAG store: title channel only

	otherDir := filepath.Join(filepath.Dir(env.ProjectDir), "other-title-scope")
	_ = os.MkdirAll(otherDir, 0o755)
	insertSession(t, otherDir, "t-other", "跨项目标题匹配", "2024-02-01 10:00:00", false, "")

	type resp struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
		} `json:"sessions"`
		Mode string `json:"mode"`
	}

	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"q": "跨项目标题", "scope": "all"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	require.Equal(t, http.StatusOK, w.Code)
	var all resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &all))
	require.Len(t, all.Sessions, 1)
	assert.Equal(t, "t-other", all.Sessions[0].SessionID)

	// Same query in the default scope finds nothing (other project).
	req = newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"q": "跨项目标题"})
	req = withProjectCookie(req, env.ProjectDir)
	w = callHandlerWithAuth(ServeRAGSessionSearch, req)
	require.Equal(t, http.StatusOK, w.Code)
	var none resp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &none))
	assert.Empty(t, none.Sessions)
}

// TestServeRAGSessionSearch_ScopeAllStillRequiresProjectCookie: scope=all does
// not bypass the project-selected guard — a remote caller without the cookie
// is still refused.
func TestServeRAGSessionSearch_ScopeAllStillRequiresProjectCookie(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/rag/session-search", map[string]any{"scope": "all"})
	w := callHandlerWithAuth(ServeRAGSessionSearch, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// TestServeRAGSessionFirstMessage_ProjectPathOverride: a cross-project search
// detail preview passes the session's own project_path; an exact match is
// accepted, a mismatch is refused.
func TestServeRAGSessionFirstMessage_ProjectPathOverride(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	otherDir := filepath.Join(filepath.Dir(env.ProjectDir), "other-first-msg-override")
	_ = os.MkdirAll(otherDir, 0o755)
	insertSession(t, otherDir, "sess-other", "Other", "2024-01-01 10:00:00", false, "")
	_, err := store.UnsafeDBForTest().Exec(
		`INSERT INTO chat_history (project_id, role, content, session_id, backend, created_at) VALUES
		 (?, 'user', 'hello from other', 'sess-other', 'claude', '2024-01-01 10:00:00')`,
		store.ProjectIDForTest(t, otherDir),
	)
	require.NoError(t, err)

	// Exact match → allowed.
	req := newRequest(t, http.MethodGet, "/api/rag/session-first-message?session_id=sess-other&project_path="+url.QueryEscape(otherDir), nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandlerWithAuth(ServeRAGSessionFirstMessage, req)
	require.Equal(t, http.StatusOK, w.Code)
	var result struct {
		Content string `json:"content"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, "hello from other", result.Content)

	// Mismatch → refused.
	req = newRequest(t, http.MethodGet, "/api/rag/session-first-message?session_id=sess-other&project_path="+url.QueryEscape(env.ProjectDir), nil)
	req = withProjectCookie(req, env.ProjectDir)
	w = callHandlerWithAuth(ServeRAGSessionFirstMessage, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// setupRAGStore creates a temporary SQLite ragStore for handler tests.
//
// The gse segmenter is a package-level global in the rag package and is normally
// installed at startup (rag.go), so handler tests must install it explicitly.
// FTS rebuild re-segments chunk text and refuses to run without it.
func setupRAGStore(t *testing.T) *rag.Store {
	t.Helper()
	if err := rag.InitSegmenter(); err != nil {
		t.Logf("Warning: gse segmenter not available: %v", err)
	}
	ragStore, err := rag.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ragStore.Close() })
	return ragStore
}

// insertSession inserts a chat session row for session-search browse tests.
// An empty sessionType defaults to 'chat'; pass "scheduled" for a task execution.
func insertSession(t *testing.T, projectPath, id, title, createdAt string, archived bool, sessionType string) {
	t.Helper()
	archivedInt := 0
	if archived {
		archivedInt = 1
	}
	if sessionType == "" {
		sessionType = "chat"
	}
	_, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, session_type, archived, created_at, updated_at) VALUES (?, ?, 'claude', ?, ?, ?, ?, ?)",
		id, store.ProjectIDForTest(t, projectPath), title, sessionType, archivedInt, createdAt, createdAt,
	)
	require.NoError(t, err)
}

// setupWorkingMockEmbedder creates a mock EmbeddingClient backed by a test server
// that returns valid 1024-dim embeddings using OpenAI /v1/embeddings format.
func setupWorkingMockEmbedder(t *testing.T) *rag.EmbeddingClient {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/embeddings":
			// Return a 1024-dim embedding in OpenAI format
			emb := make([]float64, 1024)
			for i := range emb {
				emb[i] = 0.01
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"embedding": emb, "index": 0},
				},
			})
		case "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "bge-m3"}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	client := rag.NewEmbeddingClient(server.URL, "bge-m3", "")
	client.HTTPClient = server.Client()
	return client
}
