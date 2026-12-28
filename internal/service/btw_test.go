package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/store"

	"clawbench/internal/builtintask"
	"clawbench/internal/livenotes"
	"clawbench/internal/model"
	"clawbench/internal/testfixtures"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withBtwAgent points the built-in agent (and its provider) at a test server.
//
// /btw answers through RunBuiltinAgentTask, which resolves the agent's own
// provider binding — NOT the shared summary model. The policy is empty on
// purpose: that is what /btw asks for, and a test that granted tools here would
// stop covering the "no tools" contract.
func withBtwAgent(t *testing.T, baseURL string) {
	t.Helper()
	testfixtures.WithBuiltinAgent(t, baseURL, model.ToolPolicy{})
}

// sseAnswer is a one-round SSE reply in the OpenAI streaming format, which is
// what the built-in agent's client reads.
func sseAnswer(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	payload, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"delta": map[string]any{"content": text}}},
	})
	_, _ = io.WriteString(w, "data: "+string(payload)+"\n\n")
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

// The /btw budget targets 100K tokens at ~80% using the most conservative
// chars-per-token ratio in the codebase (CJK ~1.5). This guards the arithmetic
// and the "must exceed the fork default" relationship: /btw spends a whole
// context window, while the fork injection shares one with the live conversation.
func TestBtwContextBudget_TargetsEightyPercentOf100k(t *testing.T) {
	const targetTokens = 100_000
	const utilization = 0.8
	// Conservative ratio: CJK ~1.5 chars/token (rag.estimateTokens).
	const conservativeCharsPerToken = 1.5

	want := int(float64(targetTokens) * utilization * conservativeCharsPerToken)
	assert.Equal(t, want, btwContextBudgetChars, "120000 chars = 80K tokens at the conservative ratio")
	assert.Greater(t, btwContextBudgetChars, model.DefaultForkContextBudget,
		"/btw should allow more history than the fork injection default")
}

func TestBuildBtwContext_EmptySession(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	// No history → empty context; the question is still answerable.
	assert.Equal(t, "", BuildBtwContext("no-such-session"))
}

func TestBuildBtwContext_IncludesHistoryAndEnvelope(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-btw", "t", TitleSourcePlaceholder)
	insertAutoRenameUserMessage(t, 201, "sess-btw", "为什么并发一高就慢")
	_, err := store.WriteExec(
		"INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (?, 1, 'assistant', ?, ?, 0)",
		202, `{"blocks":[{"type":"text","text":"让我查一下连接池"}]}`, "sess-btw",
	)
	require.NoError(t, err)

	out := BuildBtwContext("sess-btw")
	assert.Contains(t, out, "为什么并发一高就慢")
	assert.Contains(t, out, "让我查一下连接池")
	// Envelope tells the model this is background, not a task to continue.
	assert.Contains(t, out, "side question")
	// Roles are capitalized for the model, matching the handler fork path.
	assert.Contains(t, out, "User: ")
}

// /btw is asked WHILE the agent is replying, so the in-flight row must be part
// of the context — that half-written reply is usually what the question is
// about. It must also be MARKED as partial: without the marker the model reads a
// sentence cut mid-thought as a finished answer.
func TestBuildBtwContext_IncludesStreamingReplyMarkedPartial(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-btw-live", "t", TitleSourcePlaceholder)
	insertAutoRenameUserMessage(t, 501, "sess-btw-live", "重构一下这个函数")
	_, err := store.WriteExec(
		"INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (?, 1, 'assistant', ?, ?, 1)",
		502, `{"blocks":[{"type":"text","text":"我先把参数收敛成结构体"}]}`, "sess-btw-live",
	)
	require.NoError(t, err)

	out := BuildBtwContext("sess-btw-live")
	assert.Contains(t, out, "我先把参数收敛成结构体", "the in-flight reply is the subject of the question")
	assert.Contains(t, out, forkStreamingSuffix, "a partial reply must be labeled as such")
}

// The finalized-only view is what every other caller keeps: a fork/rewind point
// must not inherit a half-written reply.
func TestBuildBtwContext_IncludeStreamingIsOptIn(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-btw-optin", "t", TitleSourcePlaceholder)
	insertAutoRenameUserMessage(t, 601, "sess-btw-optin", "问题")
	_, err := store.WriteExec(
		"INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (?, 1, 'assistant', ?, ?, 1)",
		602, `{"blocks":[{"type":"text","text":"半截回复"}]}`, "sess-btw-optin",
	)
	require.NoError(t, err)

	// Default (fork/rewind) view drops it.
	plain := BuildForkContextWithOptions("sess-btw-optin", ForkContextOptions{PlainTextFallback: true})
	assert.NotContains(t, plain, "半截回复")
	assert.NotContains(t, plain, forkStreamingSuffix)

	// Opting in keeps it.
	withLive := BuildForkContextWithOptions("sess-btw-optin", ForkContextOptions{PlainTextFallback: true, IncludeStreaming: true})
	assert.Contains(t, withLive, "半截回复")
}

func TestAnswerBtwQuestion_EmptyQuestion(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	_, err := AnswerBtwQuestion(context.Background(), "sess", "   ")
	assert.ErrorIs(t, err, ErrBtwEmptyQuestion)
}

func TestAnswerBtwQuestion_ModelNotConfigured(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()
	testfixtures.WithAgentMap(t)

	// No agent row at all: there is no endpoint to ask.
	_, err := AnswerBtwQuestion(context.Background(), "sess", "why?")
	require.Error(t, err)
	// The question is still recorded, with the reason in the row, so the chat
	// list can render its marker.
	rec := lastBtwRecord(t, "sess")
	assert.NotEmpty(t, rec.Error)
	assert.Empty(t, rec.Answer)
}

// A built-in agent with no provider bound cannot run either: /btw must report
// that rather than hanging on an empty URL.
func TestAnswerBtwQuestion_AgentWithoutProvider(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()
	testfixtures.WithAgentMap(t)
	model.Agents[builtintask.BuiltinAgentID] = &model.Agent{
		ID: builtintask.BuiltinAgentID, Name: "Btw No Provider", Backend: builtintask.BuiltinAgentID,
	}

	_, err := AnswerBtwQuestion(context.Background(), "sess-noprovider", "why?")
	require.Error(t, err)
	assert.NotEmpty(t, lastBtwRecord(t, "sess-noprovider").Error)
}

// lastBtwRecord returns the only stored question for a session.
func lastBtwRecord(t *testing.T, sessionID string) BtwQuestion {
	t.Helper()
	stored, err := ListBtwQuestions(sessionID)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	return stored[0]
}

func TestAnswerBtwQuestion_Success(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	var capturedBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		capturedBody = string(body)
		sseAnswer(w, "  连接池只有 2 个连接。  ")
	}))
	defer srv.Close()
	withBtwAgent(t, srv.URL)

	insertSessionWithTitle(t, "sess-answer", "t", TitleSourcePlaceholder)
	insertAutoRenameUserMessage(t, 301, "sess-answer", "上下文里的一句话")

	rec, err := AnswerBtwQuestion(context.Background(), "sess-answer", "连接池是多大？")
	require.NoError(t, err)
	// The answer is trimmed before it reaches the drawer.
	assert.Equal(t, "连接池只有 2 个连接。", rec.Answer)
	assert.Contains(t, capturedBody, "上下文里的一句话")
	assert.Contains(t, capturedBody, "连接池是多大？")
	// The question comes AFTER the history: the compressed conversation is the
	// prefix, the question is the tail.
	assert.Less(t, strings.Index(capturedBody, "上下文里的一句话"), strings.Index(capturedBody, "连接池是多大？"))
	assert.Contains(t, capturedBody, "8192")
	// The record names the agent's own model, not the shared summary model.
	assert.Equal(t, "test-model", rec.Model)
	// The record is persisted with the anchor at the last message (301).
	assert.NotZero(t, rec.ID, "record must be persisted")
	assert.Equal(t, int64(301), rec.AnchorMessageID)
	assert.Equal(t, "sess-answer", rec.SessionID)
	assert.Equal(t, store.NormalizeProjectPath("/test"), rec.ProjectPath)
	assert.Empty(t, rec.Error)

	stored, err := ListBtwQuestions("sess-answer")
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Equal(t, "连接池是多大？", stored[0].Question)
	assert.Equal(t, "连接池只有 2 个连接。", stored[0].Answer)
	assert.Equal(t, int64(301), stored[0].AnchorMessageID)
}

// /btw must declare NO tools: a side question is asked mid-reply, and an agent
// that wanders the project before answering makes the user wait for work they
// did not ask for.
func TestAnswerBtwQuestion_DeclaresNoTools(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	var declared []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var sent struct {
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &sent)
		for _, tool := range sent.Tools {
			declared = append(declared, tool.Function.Name)
		}
		sseAnswer(w, "答案")
	}))
	defer srv.Close()
	withBtwAgent(t, srv.URL)

	insertSessionWithTitle(t, "sess-notools", "t", TitleSourcePlaceholder)
	insertAutoRenameUserMessage(t, 401, "sess-notools", "问一句")

	_, err := AnswerBtwQuestion(context.Background(), "sess-notools", "为什么？")
	require.NoError(t, err)
	assert.Empty(t, declared, "a /btw run must be offered no tools at all")
}

// A model failure is still recorded: the user asked the question, so the anchor
// must exist and the drawer must be able to explain why it failed.
func TestAnswerBtwQuestion_FailureIsPersisted(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	withBtwAgent(t, srv.URL)

	insertSessionWithTitle(t, "sess-fail", "t", TitleSourcePlaceholder)
	insertAutoRenameUserMessage(t, 501, "sess-fail", "一句话")

	rec, err := AnswerBtwQuestion(context.Background(), "sess-fail", "为什么会失败？")
	require.Error(t, err)
	assert.NotZero(t, rec.ID, "a failed question must still be persisted")
	assert.Empty(t, rec.Answer)
	assert.NotEmpty(t, rec.Error, "the failure reason must be stored")
	assert.Equal(t, int64(501), rec.AnchorMessageID)

	stored, listErr := ListBtwQuestions("sess-fail")
	require.NoError(t, listErr)
	require.Len(t, stored, 1)
	assert.NotEmpty(t, stored[0].Error)
}

// Anchor 0: a question asked before the session had any message must still be
// recorded, anchored to 0 (the client renders it at the top of the list).
func TestAnswerBtwQuestion_NoMessagesAnchorsToZero(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sseAnswer(w, "ok")
	}))
	defer srv.Close()
	withBtwAgent(t, srv.URL)

	insertSessionWithTitle(t, "sess-empty", "t", TitleSourcePlaceholder)

	rec, err := AnswerBtwQuestion(context.Background(), "sess-empty", "空会话也能问？")
	require.NoError(t, err)
	assert.Equal(t, int64(0), rec.AnchorMessageID)
}

// The list is chronological (oldest first) so the client can group by anchor
// and keep the questions in the order they were asked.
func TestListBtwQuestions_Chronological(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-order", "t", TitleSourcePlaceholder)
	for i, q := range []string{"第一个", "第二个", "第三个"} {
		_, err := store.WriteExec(
			`INSERT INTO btw_questions (session_id, project_id, anchor_message_id, question, answer)
			 VALUES (?, 1, ?, ?, 'a')`,
			"sess-order", 600+i, q,
		)
		require.NoError(t, err)
	}

	got, err := ListBtwQuestions("sess-order")
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, []string{"第一个", "第二个", "第三个"}, []string{got[0].Question, got[1].Question, got[2].Question})
}

// The list is scoped to one session.
func TestListBtwQuestions_ScopedToSession(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-a", "t", TitleSourcePlaceholder)
	insertSessionWithTitle(t, "sess-b", "t", TitleSourcePlaceholder)
	for _, sid := range []string{"sess-a", "sess-b"} {
		_, err := store.WriteExec(
			`INSERT INTO btw_questions (session_id, project_id, anchor_message_id, question) VALUES (?, 1, 1, ?)`,
			sid, "q-"+sid,
		)
		require.NoError(t, err)
	}

	got, err := ListBtwQuestions("sess-a")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "q-sess-a", got[0].Question)
}

// HardDeleteSession must remove the session's /btw rows (no FK to chat_sessions,
// so without the explicit delete they would linger as orphans).
func TestHardDeleteSession_RemovesBtwQuestions(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-del", "t", TitleSourcePlaceholder)
	_, err := store.WriteExec(
		`INSERT INTO btw_questions (session_id, project_id, anchor_message_id, question) VALUES ('sess-del', 1, 1, 'q')`,
	)
	require.NoError(t, err)

	require.NoError(t, HardDeleteSession("sess-del"))

	var count int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM btw_questions WHERE session_id = 'sess-del'").Scan(&count))
	assert.Equal(t, 0, count, "hard delete must remove btw rows")
}

// Rewind removes the messages after the anchor; /btw markers anchored into that
// removed range must go with them, while a marker at or before the anchor stays.
func TestTruncateSessionAfterMessage_RemovesBtwInRemovedRange(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-rw", "t", TitleSourcePlaceholder)
	for id := int64(701); id <= 704; id++ {
		_, err := store.WriteExec(
			"INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (?, 1, 'assistant', '{}', 'sess-rw', 0)",
			id,
		)
		require.NoError(t, err)
	}
	// Anchored at the anchor message (701, survives) and at a removed one (703).
	for _, anchor := range []int64{701, 703} {
		_, err := store.WriteExec(
			`INSERT INTO btw_questions (session_id, project_id, anchor_message_id, question) VALUES ('sess-rw', 1, ?, 'q')`,
			anchor,
		)
		require.NoError(t, err)
	}

	_, err := TruncateSessionAfterMessage("sess-rw", 701)
	require.NoError(t, err)

	var anchors []int64
	rows, err := store.ReadDB().Query("SELECT anchor_message_id FROM btw_questions WHERE session_id = 'sess-rw' ORDER BY anchor_message_id")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var a int64
		require.NoError(t, rows.Scan(&a))
		anchors = append(anchors, a)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []int64{701}, anchors, "only the marker inside the removed range is deleted")
}

func TestAnswerBtwQuestion_ModelFailure(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	withBtwAgent(t, srv.URL)

	_, err := AnswerBtwQuestion(context.Background(), "sess", "why?")
	if err == nil {
		t.Fatal("expected error on model failure")
	}
	assert.False(t, errors.Is(err, ErrBtwEmptyQuestion))
	assert.False(t, errors.Is(err, livenotes.ErrSummaryModelNotConfigured))
}

// BuildBtwContext must reuse the fork compressor: oversized assistant entries
// are DROPPED (not truncated), which is what produces the omission notice.
// Users entries are truncated instead, so an overflow made only of user
// messages carries no notice — that asymmetry is the compressor's contract.
func TestBuildBtwContext_OmissionNoticeOnOverflow(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	insertSessionWithTitle(t, "sess-big", "t", TitleSourcePlaceholder)
	insertAutoRenameUserMessage(t, 401, "sess-big", "最新的一条问题")
	// Five large assistant replies; each is ~50k chars, so only two fit the
	// 120k budget and the rest are dropped.
	big := strings.Repeat("这是一段很长的历史内容。", 4000)
	for i := range 5 {
		_, err := store.WriteExec(
			"INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (?, 1, 'assistant', ?, ?, 0)",
			int64(410+i), `{"blocks":[{"type":"text","text":"`+big+`"}]}`, "sess-big",
		)
		require.NoError(t, err)
	}

	out := BuildBtwContext("sess-big")
	require.NotEmpty(t, out)
	assert.Contains(t, out, "were omitted")
	assert.Contains(t, out, "最新的一条问题")
	// The rendered context stays within the /btw budget.
	assert.LessOrEqual(t, len([]rune(out)), btwContextBudgetChars)
}

// ── group chats ──────────────────────────────────────────────────────────────

// insertBtwGroup creates a group timeline row plus one member row per name and
// returns name -> member row id (the speaker id chat_history.agent_id carries).
func insertBtwGroup(t *testing.T, groupID string, names ...string) map[string]string {
	t.Helper()
	ensureTestProject(t)
	_, err := store.WriteExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES (?, ?, 'claude', '群', ?)`,
		groupID, testProjectID, groupSessionType,
	)
	require.NoError(t, err)

	ids := make(map[string]string, len(names))
	for i, name := range names {
		memberID := groupID + "-m" + string(rune('1'+i))
		_, err := store.WriteExec(
			`INSERT INTO chat_sessions (id, project_id, backend, title, agent_name, agent_id, session_type, group_id)
			 VALUES (?, ?, 'claude', '', ?, 'claude', ?, ?)`,
			memberID, testProjectID, name, groupMemberSessionType, groupID,
		)
		require.NoError(t, err)
		ids[name] = memberID
	}
	return ids
}

// insertBtwGroupRow appends one timeline row. agentID is the speaker's member
// row id for assistant rows and "" otherwise.
func insertBtwGroupRow(t *testing.T, id int64, groupID, role, agentID, content string, streaming int) {
	t.Helper()
	_, err := store.WriteExec(
		`INSERT INTO chat_history (id, project_id, role, content, session_id, streaming, agent_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, testProjectID, role, content, groupID, streaming, agentID,
	)
	require.NoError(t, err)
}

// A group /btw must read the group timeline, not the single-chat view: speaker
// names are the whole point ("what did 阿岚 mean?"), orchestration rows are
// noise, and a private note (密送) addressed to one member must never enter the
// model's context.
func TestBuildBtwContext_GroupUsesSpeakerNamesAndDropsPrivateNotes(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	ids := insertBtwGroup(t, "grp-btw", "阿岚", "小舟")
	insertBtwGroupRow(t, 801, "grp-btw", "system", "", "轮到用户发言", 0)
	insertBtwGroupRow(t, 802, "grp-btw", "user", "", "{\"blocks\":[{\"type\":\"text\",\"text\":\"```cb-schedule\\n{\\\"schedule\\\":\\\"group-mention\\\",\\\"data\\\":{\\\"targets\\\":[\\\"阿岚\\\"],\\\"private\\\":true,\\\"text\\\":\\\"只给阿岚的秘密\\\"}}\\n```\\n大家看这个方案\"}]}", 0)
	insertBtwGroupRow(t, 803, "grp-btw", "assistant", ids["阿岚"], `{"blocks":[{"type":"text","text":"我觉得可以，先做缓存层"}]}`, 0)
	insertBtwGroupRow(t, 804, "grp-btw", "assistant", ids["小舟"], `{"blocks":[{"type":"text","text":"缓存层要定失效策略"}]}`, 0)

	out := BuildBtwContext("grp-btw")
	require.NotEmpty(t, out)

	// Speaker attribution: each member's speech is labeled with its own name.
	assert.Contains(t, out, "阿岚: ")
	assert.Contains(t, out, "小舟: ")
	assert.Contains(t, out, "我觉得可以，先做缓存层")
	// The user's public prose survives, the private note does not.
	assert.Contains(t, out, "大家看这个方案")
	assert.NotContains(t, out, "只给阿岚的秘密", "a private note must not reach the model")
	// Orchestration rows are not conversation.
	assert.NotContains(t, out, "轮到用户发言")
	// The envelope says this is a group discussion, not a 1:1 coding session.
	assert.Contains(t, out, "group chat")
	assert.Contains(t, out, "speaker's name")
}

// /btw is asked while members are still speaking, so an in-flight speech row is
// part of the context — and must be marked partial so the model does not read a
// half sentence as a finished position.
func TestBuildBtwContext_GroupIncludesStreamingSpeechMarkedPartial(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	ids := insertBtwGroup(t, "grp-live", "阿岚")
	insertBtwGroupRow(t, 901, "grp-live", "user", "", `{"blocks":[{"type":"text","text":"先讨论一下"}]}`, 0)
	insertBtwGroupRow(t, 902, "grp-live", "assistant", ids["阿岚"], `{"blocks":[{"type":"text","text":"我的想法是先"}]}`, 1)

	out := BuildBtwContext("grp-live")
	assert.Contains(t, out, "我的想法是先")
	assert.Contains(t, out, forkStreamingSuffix)
}

// The group prompt tells the model the transcript is a multi-member discussion
// and that private notes are absent — otherwise it invents a plausible "someone
// said privately..." answer instead of saying the note is not visible.
func TestAnswerBtwQuestion_GroupUsesGroupSystemPrompt(t *testing.T) {
	_, cleanup := setupRecommendTest(t)
	defer cleanup()

	var capturedBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		capturedBody = string(body)
		sseAnswer(w, "阿岚想先做缓存层。")
	}))
	defer srv.Close()
	withBtwAgent(t, srv.URL)

	ids := insertBtwGroup(t, "grp-answer", "阿岚")
	insertBtwGroupRow(t, 1001, "grp-answer", "user", "", `{"blocks":[{"type":"text","text":"这个方案怎么定"}]}`, 0)
	insertBtwGroupRow(t, 1002, "grp-answer", "assistant", ids["阿岚"], `{"blocks":[{"type":"text","text":"先做缓存层"}]}`, 0)

	rec, err := AnswerBtwQuestion(context.Background(), "grp-answer", "阿岚是什么意思？")
	require.NoError(t, err)
	assert.Equal(t, "阿岚想先做缓存层。", rec.Answer)

	assert.Contains(t, capturedBody, "several AI members")
	assert.Contains(t, capturedBody, "Private notes")
	assert.Contains(t, capturedBody, "阿岚: ")
	assert.Contains(t, capturedBody, "阿岚是什么意思？")
	// The anchor is still the last timeline row of the GROUP session.
	assert.Equal(t, int64(1002), rec.AnchorMessageID)
	assert.Equal(t, "grp-answer", rec.SessionID)
}
