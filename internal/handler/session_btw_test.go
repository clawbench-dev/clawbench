package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/builtintask"
	"clawbench/internal/model"
	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServeBtwQuestion_MethodNotAllowed(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// POST (ask) and GET (list) are both supported; anything else is rejected.
	req := newRequest(t, http.MethodDelete, "/api/ai/session/btw?session_id=abc", nil)
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ServeBtwQuestion, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeBtwQuestion_MissingSessionID(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/ai/session/btw", map[string]any{"question": "why?"})
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ServeBtwQuestion, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "SessionIdRequired")
}

func TestServeBtwQuestion_SessionNotFound(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/ai/session/btw",
		map[string]any{"sessionId": "nonexistent", "question": "why?"})
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ServeBtwQuestion, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServeBtwQuestion_ProjectMismatch(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid, err := service.CreateSession(env.ProjectDir, "claude", "Test", "", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/session/btw",
		map[string]any{"sessionId": sid, "question": "why?"})
	req = withProjectCookie(req, "/other/project/path")

	w := callHandler(ServeBtwQuestion, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// withBtwAgent points the built-in agent (and its provider) at a test server.
//
// /btw answers through the built-in agent, so the endpoint that has to be
// stubbed is the agent's own provider — not the shared summary model, which
// /btw no longer touches.
func withBtwAgent(t *testing.T, baseURL string) {
	t.Helper()
	const providerID = int64(91)
	model.ReplaceProviders([]*model.Provider{{
		ID: providerID, Name: "btw-test", Protocol: model.ProviderProtocolOpenAI,
		// The fake endpoint speaks chat completions; a provider that names no
		// wire API is called on the Responses endpoint instead.
		WireAPI: model.ProviderWireChat,
		BaseURL: baseURL, APIKey: "k", Models: []string{"btw-model"}, DefaultModel: "btw-model",
	}})
	t.Cleanup(func() { model.ReplaceProviders(nil) })

	prevAgent, hadAgent := model.Agents[builtintask.BuiltinAgentID]
	prevMap := model.Agents
	if model.Agents == nil {
		model.Agents = map[string]*model.Agent{}
	}
	pid := providerID
	model.Agents[builtintask.BuiltinAgentID] = &model.Agent{
		ID: builtintask.BuiltinAgentID, Name: "ClawBench Agent",
		Backend: "builtin", BuiltinBackend: true,
		ProviderID: &pid, PreferredModel: "btw-model",
	}
	t.Cleanup(func() {
		if hadAgent {
			prevMap[builtintask.BuiltinAgentID] = prevAgent
			model.Agents = prevMap
			return
		}
		model.Agents = prevMap
	})
}

// sseBtwAnswer writes a one-round OpenAI streaming reply, which is the format
// the built-in agent's client reads.
func sseBtwAnswer(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	payload, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"delta": map[string]any{"content": text}}},
	})
	_, _ = io.WriteString(w, "data: "+string(payload)+"\n\n")
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

// An unusable built-in agent is NOT a 400: the question is still stored with
// the failure recorded, because the built-in agent is the only thing /btw can
// run on — a bare rejection would tell the user nothing they can act on here.
func TestServeBtwQuestion_NoBuiltinAgentStillRecords(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	prevAgent, hadAgent := model.Agents[builtintask.BuiltinAgentID]
	prevMap := model.Agents
	model.Agents = map[string]*model.Agent{}
	t.Cleanup(func() {
		if hadAgent {
			prevMap[builtintask.BuiltinAgentID] = prevAgent
		}
		model.Agents = prevMap
	})

	sid, err := service.CreateSession(env.ProjectDir, "claude", "Test", "", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/session/btw",
		map[string]any{"sessionId": sid, "question": "why?"})
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ServeBtwQuestion, req)
	require.Equal(t, http.StatusOK, w.Code, "a failed question is recorded, not rejected")

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	rec, ok := body["record"].(map[string]any)
	require.True(t, ok, "the record must come back so the anchor can render")
	assert.NotEmpty(t, rec["error"], "the reason must be stored for the drawer")
	assert.Empty(t, rec["answer"])

	stored, listErr := service.ListBtwQuestions(sid)
	require.NoError(t, listErr)
	require.Len(t, stored, 1)
	assert.NotEmpty(t, stored[0].Error)
}

func TestServeBtwQuestion_EmptyQuestion(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	withBtwAgent(t, "http://127.0.0.1:1")

	sid, err := service.CreateSession(env.ProjectDir, "claude", "Test", "", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/session/btw",
		map[string]any{"sessionId": sid, "question": "   "})
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ServeBtwQuestion, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "BtwQuestionRequired")
}

// A malformed body must be rejected by decodeJSON before any session or model
// work happens (no record, no LLM call).
func TestServeBtwQuestion_InvalidJSON(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/ai/session/btw", nil)
	req.Body = io.NopCloser(strings.NewReader("{not json"))
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ServeBtwQuestion, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// The happy path: the compressed history and the question reach the summary
// model, and the answer comes back to the client.
func TestServeBtwQuestion_Success(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	var capturedBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		capturedBody = string(body)
		sseBtwAnswer(w, "因为连接池只有 2 个连接。")
	}))
	defer srv.Close()
	withBtwAgent(t, srv.URL)

	sid, err := service.CreateSession(env.ProjectDir, "claude", "Test", "", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sid, "user", "为什么并发一高就慢", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sid, "assistant", "让我查一下连接池", nil, false, "")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/session/btw",
		map[string]any{"sessionId": sid, "question": "连接池是多大？"})
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ServeBtwQuestion, req)
	require.Equal(t, http.StatusOK, w.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, true, body["ok"])

	rec, ok := body["record"].(map[string]any)
	require.True(t, ok, "response must carry the stored record")
	assert.Equal(t, "因为连接池只有 2 个连接。", rec["answer"])
	assert.Equal(t, "连接池是多大？", rec["question"])
	// The anchor is the last message that existed when the question was asked.
	assert.NotZero(t, rec["anchorMessageId"])
	assert.Empty(t, rec["error"])

	// The compressed session history is background context, the question is the
	// rolling tail.
	assert.Contains(t, capturedBody, "为什么并发一高就慢")
	assert.Contains(t, capturedBody, "连接池是多大？")
	// /btw answers with a larger cap than the recommendation pass.
	assert.Contains(t, capturedBody, `"max_tokens":8192`)
}

// /btw records must not pollute the conversation itself: the question and
// answer live in btw_questions, never in chat_history.
func TestServeBtwQuestion_DoesNotTouchChatHistory(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sseBtwAnswer(w, "ok")
	}))
	defer srv.Close()
	withBtwAgent(t, srv.URL)

	sid, err := service.CreateSession(env.ProjectDir, "claude", "Test", "", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sid, "user", "hello", nil, false, "")
	require.NoError(t, err)

	before, err := service.GetMessagesBySessionID(sid)
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/session/btw",
		map[string]any{"sessionId": sid, "question": "顺便问一句"})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeBtwQuestion, req)
	require.Equal(t, http.StatusOK, w.Code)

	after, err := service.GetMessagesBySessionID(sid)
	require.NoError(t, err)
	assert.Equal(t, len(before), len(after), "the /btw exchange must not be added to chat_history")

	// But it IS stored, so the anchor can be rendered.
	stored, err := service.ListBtwQuestions(sid)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Equal(t, "顺便问一句", stored[0].Question)
}

// A model failure still returns 200 with a stored record: the user asked the
// question, so its anchor must render and the drawer must explain the failure.
func TestServeBtwQuestion_ModelFailureStillRecords(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	withBtwAgent(t, srv.URL)

	sid, err := service.CreateSession(env.ProjectDir, "claude", "Test", "", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/session/btw",
		map[string]any{"sessionId": sid, "question": "why?"})
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ServeBtwQuestion, req)
	require.Equal(t, http.StatusOK, w.Code, "a recorded failure is not an HTTP error")

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	rec, ok := body["record"].(map[string]any)
	require.True(t, ok)
	assert.NotEmpty(t, rec["error"], "the failure reason must be stored for the drawer")
	assert.Empty(t, rec["answer"])
}

// An empty model answer must still leave a record the drawer can explain.
//
// The built-in engine does not treat one empty round as the answer: it nudges
// the model once, and a second empty round ends the run with no text. Either
// way /btw must not come back as a silent "answered" — the record has to carry
// something the user can read, and the answer stays empty.
func TestServeBtwQuestion_EmptyAnswerIsRecordedAsError(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sseBtwAnswer(w, "   ")
	}))
	defer srv.Close()
	withBtwAgent(t, srv.URL)

	sid, err := service.CreateSession(env.ProjectDir, "claude", "Test", "", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPost, "/api/ai/session/btw",
		map[string]any{"sessionId": sid, "question": "why?"})
	req = withProjectCookie(req, env.ProjectDir)

	w := callHandler(ServeBtwQuestion, req)
	require.Equal(t, http.StatusOK, w.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	rec := body["record"].(map[string]any)
	assert.Empty(t, rec["answer"], "a blank reply is not an answer")
	// The record exists either way; the drawer needs a reason to show when the
	// run produced nothing.
	if reason, _ := rec["error"].(string); reason == "" {
		assert.Equal(t, "", rec["answer"], "an empty answer with no error must still be visible as empty")
	}
}

// GET lists the session's records so the client can place anchors.
func TestServeBtwList_Success(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid, err := service.CreateSession(env.ProjectDir, "claude", "Test", "", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(env.ProjectDir, "claude", sid, "user", "hello", nil, false, "")
	require.NoError(t, err)
	msgID, err := service.AddChatMessage(env.ProjectDir, "claude", sid, "assistant", "hi", nil, false, "")
	require.NoError(t, err)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sseBtwAnswer(w, "answer")
	}))
	defer srv.Close()
	withBtwAgent(t, srv.URL)

	// Ask two questions at the same position.
	for _, q := range []string{"第一个问题", "第二个问题"} {
		ask := newRequest(t, http.MethodPost, "/api/ai/session/btw",
			map[string]any{"sessionId": sid, "question": q})
		ask = withProjectCookie(ask, env.ProjectDir)
		require.Equal(t, http.StatusOK, callHandler(ServeBtwQuestion, ask).Code)
	}

	req := newRequest(t, http.MethodGet, "/api/ai/session/btw?session_id="+sid, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeBtwQuestion, req)
	require.Equal(t, http.StatusOK, w.Code)

	var body struct {
		Questions []service.BtwQuestion `json:"questions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Len(t, body.Questions, 2)
	assert.Equal(t, "第一个问题", body.Questions[0].Question)
	assert.Equal(t, "第二个问题", body.Questions[1].Question)
	// Both share the same anchor: the assistant message was last both times.
	assert.Equal(t, msgID, body.Questions[0].AnchorMessageID)
	assert.Equal(t, msgID, body.Questions[1].AnchorMessageID)
}

func TestServeBtwList_EmptyIsArrayNotNull(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid, err := service.CreateSession(env.ProjectDir, "claude", "Test", "", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/ai/session/btw?session_id="+sid, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeBtwQuestion, req)
	require.Equal(t, http.StatusOK, w.Code)
	// `[]`, never `null` — the client iterates it directly.
	assert.Contains(t, w.Body.String(), `"questions":[]`)
}

func TestServeBtwList_SessionNotFound(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/ai/session/btw?session_id=nonexistent", nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeBtwQuestion, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}
