package service_test

import (
	"strconv"
	"strings"
	"testing"

	"clawbench/internal/store"

	"clawbench/internal/model"
	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------- ForkSession: normal flow ----------

func TestForkSession_NormalFlow(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original Session")

	// Add messages to the source session (AddChatMessage auto-updates title to first user message)
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Hello AI", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "Hi there!", nil, false, "")
	assert.NoError(t, err)

	// Fork with title prefix from handler (i18n would be "[Fork] " in English)
	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Hello AI", 0, "")
	assert.NoError(t, err)
	assert.NotEmpty(t, newSessID)
	assert.NotEqual(t, sessID, newSessID)

	// New session title should match the title passed from handler
	title, err := store.GetSessionTitle(newSessID)
	assert.NoError(t, err)
	assert.Equal(t, "[Fork] Hello AI", title)

	// New session should have source_session_id set
	var sourceID *string
	err = store.UnsafeDBForTest().QueryRow("SELECT source_session_id FROM chat_sessions WHERE id = ?", newSessID).Scan(&sourceID)
	assert.NoError(t, err)
	assert.NotNil(t, sourceID)
	assert.Equal(t, sessID, *sourceID)

	// Messages should be copied
	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Len(t, msgs, 2)
	assert.Equal(t, "user", msgs[0].Role)
	assert.Equal(t, "Hello AI", msgs[0].Content)
	assert.Equal(t, "assistant", msgs[1].Role)
	assert.Equal(t, "Hi there!", msgs[1].Content)
}

// ---------- ForkSession: copies /btw questions, re-anchored ----------

// A fork copies the /btw markers so the branched conversation keeps its side
// questions, re-anchored to the copied message they sat after (the ids change
// on copy). A marker whose anchor was truncated away by the fork point is
// skipped, matching the tool/thinking copy.
func TestForkSession_CopiesBtwQuestionsReanchored(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")

	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Hello", nil, false, "")
	assert.NoError(t, err)
	asstID, err := service.AddChatMessage("/project", "claude", sessID, "assistant", "Hi", nil, false, "")
	assert.NoError(t, err)
	laterID, err := service.AddChatMessage("/project", "claude", sessID, "user", "again", nil, false, "")
	assert.NoError(t, err)

	// One marker anchored to the first assistant reply, one to a later message.
	for _, anchor := range []int64{asstID, laterID} {
		_, err := store.UnsafeDBForTest().Exec(
			`INSERT INTO btw_questions (session_id, project_id, anchor_message_id, question, answer)
			 VALUES (?, 1, ?, ?, 'a')`,
			sessID, anchor, "q-"+strconv.FormatInt(anchor, 10),
		)
		assert.NoError(t, err)
	}

	// Fork at the assistant reply, so the later user message (and its marker)
	// is beyond the fork point and must be dropped.
	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Original", asstID, "")
	assert.NoError(t, err)

	got, err := service.ListBtwQuestions(newSessID)
	assert.NoError(t, err)
	require.Len(t, got, 1, "only the marker whose anchor was copied survives")

	// The copied marker is re-anchored to the fork's own message id, not the
	// source id.
	newMsgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	require.Len(t, newMsgs, 2)
	assert.Equal(t, newMsgs[1].ID, got[0].AnchorMessageID)
	assert.NotEqual(t, asstID, got[0].AnchorMessageID)
	assert.Equal(t, "q-"+strconv.FormatInt(asstID, 10), got[0].Question)
}

// ---------- ForkSession: does NOT copy external_session_id ----------

func TestForkSession_NoExternalSessionID(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	err := service.UpdateExternalSessionID(sessID, "ext-cli-session-123")
	assert.NoError(t, err)

	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Original", 0, "")
	assert.NoError(t, err)

	// Forked session should NOT inherit external_session_id
	extID := store.GetExternalSessionID(newSessID)
	assert.NotEqual(t, "ext-cli-session-123", extID)
}

// ---------- ForkSession: session not found ----------

func TestForkSession_SessionNotFound(t *testing.T) {
	setupDB(t)

	_, err := service.ForkSession("nonexistent-session-id", "/project", "[Fork] Session", 0, "")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

// ---------- ForkSession: project mismatch ----------

func TestForkSession_ProjectMismatch(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")

	_, err := service.ForkSession(sessID, "/other-project", "[Fork] Original", 0, "")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "does not belong")
}

// ---------- ForkSession: session count limit ----------

func TestForkSession_SessionCountLimit(t *testing.T) {
	setupDB(t)

	origMax := model.SessionMaxCount
	model.SessionMaxCount = 1
	t.Cleanup(func() { model.SessionMaxCount = origMax })

	sessID := helperCreateSession(t, "/project", "claude", "Original")

	_, err := service.ForkSession(sessID, "/project", "[Fork] Original", 0, "")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "session limit")
}

// ---------- ForkSession: skips streaming messages ----------

func TestForkSession_SkipsStreamingMessages(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")

	// Add finalized + streaming messages
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "prompt", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "final", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "streaming...", nil, true, "")
	assert.NoError(t, err)

	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] prompt", 0, "")
	assert.NoError(t, err)

	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Len(t, msgs, 2) // user + finalized assistant only
	assert.Equal(t, "user", msgs[0].Role)
	assert.Equal(t, "assistant", msgs[1].Role)
	assert.Equal(t, "final", msgs[1].Content)
}

// ---------- ForkSession: archived source ----------

func TestForkSession_ArchivedSource(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")

	// Archive the source session
	err := service.ArchiveSession("/project", "claude", sessID)
	assert.NoError(t, err)

	// Should fail because archived=0 filter
	_, err = service.ForkSession(sessID, "/project", "[Fork] Original", 0, "")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

// ---------- ForkSession: inherits agent/model from source ----------

func TestForkSession_InheritsAgentAndModel(t *testing.T) {
	setupDB(t)

	// Create session with specific agent and model
	sessID, err := service.CreateSession("/project", "claude", "Original", "claude-agent", "claude-sonnet-4-6", "user", "chat")
	assert.NoError(t, err)

	_, err = service.AddChatMessage("/project", "claude", sessID, "user", "prompt", nil, false, "")
	assert.NoError(t, err)

	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] prompt", 0, "")
	assert.NoError(t, err)

	info, err := service.GetSessionInfo(newSessID)
	assert.NoError(t, err)
	assert.Equal(t, "claude", info.Backend)
	assert.Equal(t, "claude-agent", info.AgentID)
	assert.Equal(t, "claude-sonnet-4-6", info.Model)
}

// ---------- ForkSession: empty session (no messages) ----------

func TestForkSession_EmptySession(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Empty Session")

	// Fork without any messages
	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Empty Session", 0, "")
	assert.NoError(t, err)
	assert.NotEmpty(t, newSessID)

	// Forked session should have no messages
	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Empty(t, msgs)
}

// ---------- ForkSession: messages with files ----------

func TestForkSession_MessagesWithFiles(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "With Files")

	// Add a message with files
	files := []model.FileEntry{{Path: "/src/main.go"}, {Path: "/src/util.ts"}}
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Review these files", files, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "Looks good", nil, false, "")
	assert.NoError(t, err)

	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Review these files", 0, "")
	assert.NoError(t, err)

	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Len(t, msgs, 2)
	assert.Equal(t, []model.FileEntry{{Path: "/src/main.go"}, {Path: "/src/util.ts"}}, msgs[0].Files)
}

// ---------- ForkSession: fork of a forked session ----------

func TestForkSession_ForkOfFork(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Hello", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "World", nil, false, "")
	assert.NoError(t, err)

	// First fork
	fork1ID, err := service.ForkSession(sessID, "/project", "[Fork] Hello", 0, "")
	assert.NoError(t, err)

	// Fork the forked session
	fork2ID, err := service.ForkSession(fork1ID, "/project", "[Fork] [Fork] Hello", 0, "")
	assert.NoError(t, err)

	// Both forks should be independent
	assert.NotEqual(t, sessID, fork1ID)
	assert.NotEqual(t, fork1ID, fork2ID)
	assert.NotEqual(t, sessID, fork2ID)

	// fork2's source_session_id should point to fork1, not original
	var sourceID *string
	err = store.UnsafeDBForTest().QueryRow("SELECT source_session_id FROM chat_sessions WHERE id = ?", fork2ID).Scan(&sourceID)
	assert.NoError(t, err)
	assert.NotNil(t, sourceID)
	assert.Equal(t, fork1ID, *sourceID)

	// All messages should be copied through (user + assistant = 2)
	msgs, err := service.GetChatHistory("/project", "claude", fork2ID)
	assert.NoError(t, err)
	assert.Len(t, msgs, 2)
}

// ---------- ForkSession: session type is chat ----------

func TestForkSession_SessionTypeIsChat(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Hi", nil, false, "")
	assert.NoError(t, err)

	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Hi", 0, "")
	assert.NoError(t, err)

	var sessionType string
	err = store.UnsafeDBForTest().QueryRow("SELECT session_type FROM chat_sessions WHERE id = ?", newSessID).Scan(&sessionType)
	assert.NoError(t, err)
	assert.Equal(t, "chat", sessionType)
}

// ---------- ForkSession: copied messages get new IDs ----------

func TestForkSession_CopiedMessagesGetNewIDs(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	origMsgID, err := service.AddChatMessage("/project", "claude", sessID, "user", "Hello", nil, false, "")
	assert.NoError(t, err)

	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Hello", 0, "")
	assert.NoError(t, err)

	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Len(t, msgs, 1)

	// The copied message should have a different ID from the original
	assert.NotEqual(t, origMsgID, msgs[0].ID)
}

// ---------- ForkSession: with beforeMessageID truncation ----------

func TestForkSession_BeforeMessageID(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")

	// Create a conversation: user1 → asst1 → user2 → asst2 → user3 → asst3
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "First question", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "First answer", nil, false, "")
	assert.NoError(t, err)
	user2ID, err := service.AddChatMessage("/project", "claude", sessID, "user", "Second question", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "Second answer", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "user", "Third question", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "Third answer", nil, false, "")
	assert.NoError(t, err)

	// Fork from user2 (second user message) — should include user1, asst1, user2, asst2
	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Second question", user2ID, "")
	assert.NoError(t, err)
	assert.NotEmpty(t, newSessID)

	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Len(t, msgs, 4) // user1 + asst1 + user2 + asst2
	assert.Equal(t, "user", msgs[0].Role)
	assert.Equal(t, "First question", msgs[0].Content)
	assert.Equal(t, "assistant", msgs[1].Role)
	assert.Equal(t, "First answer", msgs[1].Content)
	assert.Equal(t, "user", msgs[2].Role)
	assert.Equal(t, "Second question", msgs[2].Content)
	assert.Equal(t, "assistant", msgs[3].Role)
	assert.Equal(t, "Second answer", msgs[3].Content)
}

// ---------- ForkSession: beforeMessageID = first user message ----------

func TestForkSession_BeforeMessageID_FirstMessage(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")

	user1ID, err := service.AddChatMessage("/project", "claude", sessID, "user", "Only user message", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "Response", nil, false, "")
	assert.NoError(t, err)

	// Fork from the first (and only) user message — includes user + assistant reply
	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Only user message", user1ID, "")
	assert.NoError(t, err)

	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Len(t, msgs, 2) // user message + assistant reply
	assert.Equal(t, "user", msgs[0].Role)
	assert.Equal(t, "Only user message", msgs[0].Content)
	assert.Equal(t, "assistant", msgs[1].Role)
	assert.Equal(t, "Response", msgs[1].Content)
}

// ---------- ForkSession: beforeMessageID = last user message (equivalent to full fork) ----------

func TestForkSession_BeforeMessageID_LastMessage(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")

	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Q1", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "A1", nil, false, "")
	assert.NoError(t, err)
	user2ID, err := service.AddChatMessage("/project", "claude", sessID, "user", "Q2", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "A2", nil, false, "")
	assert.NoError(t, err)

	// Fork from the last user message — includes all messages (Q1 + A1 + Q2 + A2)
	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Q2", user2ID, "")
	assert.NoError(t, err)

	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Len(t, msgs, 4) // Q1 + A1 + Q2 + A2 (all messages including the last assistant reply)
}

// ---------- ForkSession: beforeMessageID = non-existent message ----------

func TestForkSession_BeforeMessageID_NotFound(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Hello", nil, false, "")
	assert.NoError(t, err)

	_, err = service.ForkSession(sessID, "/project", "[Fork] Hello", 99999, "")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not found in session")
}

// ---------- ForkSession: beforeMessageID = assistant message ----------

func TestForkSession_BeforeMessageID_AssistantMessage(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")

	// Create a conversation: user1 → asst1 → user2 → asst2 → user3 → asst3
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "First question", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "First answer", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "user", "Second question", nil, false, "")
	assert.NoError(t, err)
	asst2ID, err := service.AddChatMessage("/project", "claude", sessID, "assistant", "Second answer", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "user", "Third question", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "Third answer", nil, false, "")
	assert.NoError(t, err)

	// Fork from asst2 — should include user1 + asst1 + user2 + asst2
	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Second question", asst2ID, "")
	assert.NoError(t, err)
	assert.NotEmpty(t, newSessID)

	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Len(t, msgs, 4) // user1 + asst1 + user2 + asst2
	assert.Equal(t, "user", msgs[0].Role)
	assert.Equal(t, "First question", msgs[0].Content)
	assert.Equal(t, "assistant", msgs[1].Role)
	assert.Equal(t, "First answer", msgs[1].Content)
	assert.Equal(t, "user", msgs[2].Role)
	assert.Equal(t, "Second question", msgs[2].Content)
	assert.Equal(t, "assistant", msgs[3].Role)
	assert.Equal(t, "Second answer", msgs[3].Content)
}

// ---------- ForkSession: beforeMessageID = last assistant message ----------

func TestForkSession_BeforeMessageID_LastAssistantMessage(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")

	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Q1", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "A1", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "user", "Q2", nil, false, "")
	assert.NoError(t, err)
	asst2ID, err := service.AddChatMessage("/project", "claude", sessID, "assistant", "A2", nil, false, "")
	assert.NoError(t, err)

	// Fork from last assistant message — should include all 4 messages
	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Q2", asst2ID, "")
	assert.NoError(t, err)

	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Len(t, msgs, 4) // Q1 + A1 + Q2 + A2
	assert.Equal(t, "A2", msgs[3].Content)
}

// ---------- ForkSession: beforeMessageID = streaming message ----------

func TestForkSession_BeforeMessageID_StreamingMessage(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Hello", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "Streaming...", nil, true, "")
	assert.NoError(t, err)

	// Get the streaming assistant message ID
	var streamingID int64
	err = store.UnsafeDBForTest().QueryRow("SELECT id FROM chat_history WHERE session_id = ? AND streaming = 1", sessID).Scan(&streamingID)
	assert.NoError(t, err)

	// Fork from a streaming message should fail
	_, err = service.ForkSession(sessID, "/project", "[Fork] Hello", streamingID, "")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "streaming message")
}

// ---------- ForkSession: copies chat_tool_calls and chat_thinking ----------

func TestForkSession_CopiesToolCallsAndThinking(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Hello", nil, false, "")
	assert.NoError(t, err)
	asstID, err := service.AddChatMessage("/project", "claude", sessID, "assistant",
		`{"blocks":[{"type":"tool_use","id":"toolu_01","name":"Read","done":true},{"type":"thinking","think_id":"th_01","done":true}]}`,
		nil, false, "")
	assert.NoError(t, err)
	assert.NoError(t, service.UpsertToolCall(asstID, sessID, "toolu_01", "Read", []byte(`{"file_path":"/a.go"}`), "contents", "success", "a.go", true, 0))
	assert.NoError(t, service.UpsertThinking(asstID, sessID, "th_01", "deep text"))

	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Hello", 0, "")
	assert.NoError(t, err)

	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	var forkAsstID int64
	for _, m := range msgs {
		if m.Role == "assistant" {
			forkAsstID = m.ID
		}
	}

	rec, err := service.GetToolCall("toolu_01", forkAsstID)
	assert.NoError(t, err)
	assert.NotNil(t, rec, "tool call must be copied into fork")
	if rec != nil {
		assert.Equal(t, "contents", rec.Output)
		assert.Equal(t, newSessID, rec.SessionID)
	}

	th, err := service.GetThinking("th_01", forkAsstID)
	assert.NoError(t, err)
	assert.NotNil(t, th, "thinking must be copied into fork")
	if th != nil {
		assert.Equal(t, "deep text", th.Text)
		assert.Equal(t, newSessID, th.SessionID)
	}
}

// ---------- ForkSession: truncation skips detail rows beyond the cut ----------

func TestForkSession_TruncationSkipsDetailRows(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	user1ID, err := service.AddChatMessage("/project", "claude", sessID, "user", "First", nil, false, "")
	assert.NoError(t, err)
	asst1ID, err := service.AddChatMessage("/project", "claude", sessID, "assistant",
		`{"blocks":[{"type":"tool_use","id":"toolu_keep","name":"Read","done":true},{"type":"thinking","think_id":"th_keep","done":true}]}`,
		nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "user", "Second", nil, false, "")
	assert.NoError(t, err)
	asst2ID, err := service.AddChatMessage("/project", "claude", sessID, "assistant",
		`{"blocks":[{"type":"tool_use","id":"toolu_cut","name":"Bash","done":true},{"type":"thinking","think_id":"th_cut","done":true}]}`,
		nil, false, "")
	assert.NoError(t, err)
	assert.NoError(t, service.UpsertToolCall(asst1ID, sessID, "toolu_keep", "Read", []byte(`{"file_path":"/a.go"}`), "keep-out", "success", "a.go", true, 0))
	assert.NoError(t, service.UpsertThinking(asst1ID, sessID, "th_keep", "keep text"))
	assert.NoError(t, service.UpsertToolCall(asst2ID, sessID, "toolu_cut", "Bash", []byte(`{"command":"ls"}`), "cut-out", "success", "ls", true, 0))
	assert.NoError(t, service.UpsertThinking(asst2ID, sessID, "th_cut", "cut text"))

	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] First", user1ID, "")
	assert.NoError(t, err)

	// Only the first exchange's rows are copied into the fork.
	var toolCount, thinkCount int
	db := store.UnsafeDBForTest()
	err = db.QueryRow("SELECT COUNT(*) FROM chat_tool_calls WHERE session_id = ?", newSessID).Scan(&toolCount)
	assert.NoError(t, err)
	assert.Equal(t, 1, toolCount, "only rows before the cut should be copied")
	err = db.QueryRow("SELECT COUNT(*) FROM chat_thinking WHERE session_id = ?", newSessID).Scan(&thinkCount)
	assert.NoError(t, err)
	assert.Equal(t, 1, thinkCount, "only rows before the cut should be copied")

	// The kept tool call + thinking must be retrievable under the fork's new message id.
	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	var forkAsst1ID int64
	for _, m := range msgs {
		if m.Role == "assistant" {
			forkAsst1ID = m.ID
		}
	}
	rec, err := service.GetToolCall("toolu_keep", forkAsst1ID)
	assert.NoError(t, err)
	assert.NotNil(t, rec)
	th, err := service.GetThinking("th_keep", forkAsst1ID)
	assert.NoError(t, err)
	assert.NotNil(t, th)
	if th != nil {
		assert.Equal(t, "keep text", th.Text)
	}
}

// ---------- ForkSession: beforeMessageID = 0 (backward compatible, copies all) ----------

func TestForkSession_BeforeMessageID_Zero(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Q1", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "A1", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "user", "Q2", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "A2", nil, false, "")
	assert.NoError(t, err)

	// beforeMessageID=0 should copy all messages (backward compatible)
	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Q1", 0, "")
	assert.NoError(t, err)

	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Len(t, msgs, 4)
}

// ---------- ForkSession: user message with no assistant reply (last message) ----------

func TestForkSession_BeforeMessageID_NoAssistantReply(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Q1", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "A1", nil, false, "")
	assert.NoError(t, err)
	user2ID, err := service.AddChatMessage("/project", "claude", sessID, "user", "Q2 (no reply yet)", nil, false, "")
	assert.NoError(t, err)
	// No assistant reply after user2 — this is the last message

	// Fork from user2 — no assistant reply, so cut at user2
	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Q2", user2ID, "")
	assert.NoError(t, err)

	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Len(t, msgs, 3) // Q1 + A1 + Q2 (no assistant reply for Q2)
}

// ---------- ForkSession: overrideAgentID overrides agent/backend/model ----------

func TestForkSession_OverrideAgentID(t *testing.T) {
	setupDB(t)

	// Ensure model.Agents is initialized
	model.Agents = make(map[string]*model.Agent)
	model.AgentList = nil
	t.Cleanup(func() { model.Agents = nil; model.AgentList = nil })

	// Create source session with agent "claude" and a model
	sessID := helperCreateSession(t, "/project", "claude", "Original")
	// Set model on the source session
	_, err := store.UnsafeDBForTest().Exec("UPDATE chat_sessions SET model = 'claude-sonnet-4' WHERE id = ?", sessID)
	assert.NoError(t, err)

	_, err = service.AddChatMessage("/project", "claude", sessID, "user", "Hello", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "Hi!", nil, false, "")
	assert.NoError(t, err)

	// Register an override agent in model.Agents
	model.Agents["codebuddy"] = &model.Agent{ID: "codebuddy", Backend: "codebuddy"}

	// Fork with override agent
	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Hello", 0, "codebuddy")
	assert.NoError(t, err)

	// Verify the forked session has the override agent
	var backend, agentID, agentSource, modelName string
	err = store.UnsafeDBForTest().QueryRow(
		"SELECT backend, agent_id, agent_source, model FROM chat_sessions WHERE id = ?", newSessID,
	).Scan(&backend, &agentID, &agentSource, &modelName)
	assert.NoError(t, err)
	assert.Equal(t, "codebuddy", agentID)
	assert.Equal(t, "user", agentSource)
	assert.Equal(t, "codebuddy", backend)
	assert.Equal(t, "", modelName, "model should be cleared when agent is overridden")
}

// ---------- ForkSession: overrideAgentID empty preserves source agent ----------

func TestForkSession_OverrideAgentID_Empty(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Hello", nil, false, "")
	assert.NoError(t, err)

	// Fork without override — should inherit source session's agent
	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Hello", 0, "")
	assert.NoError(t, err)

	var backend, agentID, agentSource string
	err = store.UnsafeDBForTest().QueryRow(
		"SELECT backend, agent_id, agent_source FROM chat_sessions WHERE id = ?", newSessID,
	).Scan(&backend, &agentID, &agentSource)
	assert.NoError(t, err)
	// Source session has empty agent_id (created with helperCreateSession which passes "")
	assert.Equal(t, "claude", backend)
	assert.Equal(t, "", agentID)
	assert.Equal(t, "default", agentSource)
}

// ---------- ForkSession: overrideAgentID unknown agent is ignored ----------

func TestForkSession_OverrideAgentID_Unknown(t *testing.T) {
	setupDB(t)

	// Ensure model.Agents is initialized (but empty — no "nonexistent-agent")
	model.Agents = make(map[string]*model.Agent)
	model.AgentList = nil
	t.Cleanup(func() { model.Agents = nil; model.AgentList = nil })

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Hello", nil, false, "")
	assert.NoError(t, err)

	// Fork with unknown override agent — should be silently ignored (inherits source)
	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] Hello", 0, "nonexistent-agent")
	assert.NoError(t, err)

	var backend string
	err = store.UnsafeDBForTest().QueryRow(
		"SELECT backend FROM chat_sessions WHERE id = ?", newSessID,
	).Scan(&backend)
	assert.NoError(t, err)
	assert.Equal(t, "claude", backend, "unknown agent should be ignored, source backend preserved")
}

// ---------- ForkSession: title stays replaceable (#477 follow-up) ----------

// A fork inherits the source title as a PLACEHOLDER, so the first message after
// the fork point names the branch. The source's title describes the source's
// topic, not the branch's, and a fork copies history — so gating auto-titling on
// "first message of the session" (count == 1) never fired for a fork and it kept
// the "🔀 <source title>" prefix forever.
func TestForkSession_FirstMessageAfterForkRenamesSession(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original Session")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "梳理日志上报链路", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "好的", nil, false, "")
	assert.NoError(t, err)

	newSessID, err := service.ForkSession(sessID, "/project", "🔀 梳理日志上报链路", 0, "")
	assert.NoError(t, err)

	// The fork inherits the source title until the branch says what it is for.
	title, err := store.GetSessionTitle(newSessID)
	assert.NoError(t, err)
	assert.Equal(t, "🔀 梳理日志上报链路", title)

	_, err = service.AddChatMessage("/project", "claude", newSessID, "user", "改成看采样和聚合", nil, false, "")
	assert.NoError(t, err)

	title, err = store.GetSessionTitle(newSessID)
	assert.NoError(t, err)
	assert.Equal(t, "改成看采样和聚合", title,
		"the first message after the fork point should name the branch")
}

// Only the FIRST message after the copied history re-titles. Once the title
// becomes 'auto' its rank blocks later messages, so a long forked conversation
// keeps the title its opening message earned instead of drifting to whatever
// was asked most recently.
func TestForkSession_OnlyFirstMessageAfterForkRenames(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original Session")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "original question", nil, false, "")
	assert.NoError(t, err)

	newSessID, err := service.ForkSession(sessID, "/project", "🔀 original question", 0, "")
	assert.NoError(t, err)

	_, err = service.AddChatMessage("/project", "claude", newSessID, "user", "branch question", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", newSessID, "user", "a later question", nil, false, "")
	assert.NoError(t, err)

	title, err := store.GetSessionTitle(newSessID)
	assert.NoError(t, err)
	assert.Equal(t, "branch question", title, "a later message must not re-title the fork")
}

// The user's own rename wins. A manual rename writes title_source='custom'
// (rank 2), which outranks the auto title (rank 1), so the fork's first message
// must leave it alone.
func TestForkSession_ManualRenameSurvivesFirstMessage(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original Session")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "hello", nil, false, "")
	assert.NoError(t, err)

	newSessID, err := service.ForkSession(sessID, "/project", "🔀 hello", 0, "")
	assert.NoError(t, err)

	require.NoError(t, service.SetSessionTitleLocked(newSessID, "我的分支"))

	_, err = service.AddChatMessage("/project", "claude", newSessID, "user", "this must not become the title", nil, false, "")
	assert.NoError(t, err)

	title, err := store.GetSessionTitle(newSessID)
	assert.NoError(t, err)
	assert.Equal(t, "我的分支", title, "a manual rename must survive the fork's first message")
}

// A fork records title_source='placeholder', not 'custom': that is what makes
// the first message able to replace it. Guards the regression directly, since
// the behavior above would also pass if the fork happened to have no history.
func TestForkSession_TitleSourceIsPlaceholder(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original Session")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "hi", nil, false, "")
	assert.NoError(t, err)

	newSessID, err := service.ForkSession(sessID, "/project", "🔀 hi", 0, "")
	assert.NoError(t, err)

	var source string
	err = store.UnsafeDBForTest().QueryRow(
		"SELECT COALESCE(title_source, '') FROM chat_sessions WHERE id = ?", newSessID,
	).Scan(&source)
	assert.NoError(t, err)
	assert.Equal(t, "placeholder", source,
		"a fork title is inherited, not chosen — it must stay replaceable")
}

// ---------- Fork context: all entry points render the same history ----------

// The fork block and the /btw block are produced by two different entry points
// but must render the same history; only the envelope differs. If a future edit
// re-inlines the options in one of them, this comparison catches the drift.
func TestForkContextEntryPoints_RenderTheSameHistory(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Hello AI", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "Hi there!", nil, false, "")
	require.NoError(t, err)

	const (
		forkHeader    = "[Below is the conversation history from before this session. Continue based on this context.]\n\n"
		forkFooter    = "[End of conversation history. Now answer the user's new question.]\n\n"
		btwChatHeader = "[Below is the current conversation between the user and the AI coding agent. Use it as background to answer the user's side question.]\n\n"
		btwChatFooter = "[End of conversation history. Now answer the user's side question.]\n\n"
	)

	forkOut := service.BuildForkContext(sessID)
	require.NotEmpty(t, forkOut)
	require.True(t, strings.HasPrefix(forkOut, forkHeader), "fork block must carry the fork envelope")
	require.True(t, strings.HasSuffix(forkOut, forkFooter))

	btwOut := service.BuildBtwContext(sessID)
	require.NotEmpty(t, btwOut)
	require.True(t, strings.HasPrefix(btwOut, btwChatHeader), "/btw must carry its own envelope")
	require.True(t, strings.HasSuffix(btwOut, btwChatFooter))

	forkBody := strings.TrimSuffix(strings.TrimPrefix(forkOut, forkHeader), forkFooter)
	btwBody := strings.TrimSuffix(strings.TrimPrefix(btwOut, btwChatHeader), btwChatFooter)
	assert.Equal(t, forkBody, btwBody, "the two entry points must render the same history")
	assert.Contains(t, forkBody, "User: Hello AI")
	assert.Contains(t, forkBody, "Assistant: Hi there!")
}

// ---------- ForkSession: from a workflow NODE session ----------

// 工作流节点会话（隐藏行）可以被分叉出来接着干别的：新会话是一条普通单聊，
// 节点那段聊天记录**照常复制进来给用户看**；只是后台照旧把它当背景注入，并
// 额外带一条「别再写交接卡」的首轮提示（fork_note）。复制过来的消息里
// agent_id 是那条隐藏节点会话的 id，必须清空；source 标签跟着复制（提示词仍
// 折成细条）。
func TestForkSession_FromWorkflowNodeSessionCopiesRowsWithForkNote(t *testing.T) {
	setupDB(t)

	nodeSess, err := service.CreateSessionWithLockedTitle(
		"/project", "claude", "流程 · 步骤", "claude", "", "workflow", "workflow_node",
	)
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent("/project", "claude", nodeSess, "user", "这一步的提示词", nil, false, "", nodeSess, service.MessageSourceWorkflowPrompt)
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent("/project", "claude", nodeSess, "assistant",
		`{"blocks":[{"type":"text","text":"这一步的产出"}]}`, nil, false, "", nodeSess)
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent("/project", "claude", nodeSess, "user", "追问一句", nil, false, "", nodeSess)
	require.NoError(t, err)

	newSessID, err := service.ForkSession(nodeSess, "/project", "🔀 流程 · 步骤", 0, "")
	require.NoError(t, err)
	assert.Equal(t, "chat", service.GetSessionType(newSessID))

	// 用户看得到节点那段聊天记录（复制消息行）。
	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	require.NoError(t, err)
	require.Len(t, msgs, 3)
	for _, m := range msgs {
		assert.Empty(t, m.AgentID, "copied rows must not carry the hidden node-session speaker id")
	}
	assert.Equal(t, service.MessageSourceWorkflowPrompt, msgs[0].Source)

	// 后台照旧把它当背景注入：复制行的 fork 由 BuildForkContext 懒渲染。
	bg := service.BuildForkContext(newSessID)
	assert.Contains(t, bg, "这一步的产出")
	assert.Contains(t, bg, "追问一句")

	// 新会话不属于任何运行：首轮带一条提示，别再写交接卡。
	note := service.GetForkNote(newSessID)
	assert.Contains(t, note, "handoff")
	assert.Contains(t, note, "不要")
	assert.Equal(t, "", service.GetForkContext(newSessID), "copied rows need no stored background")
}

// 清空 agent_id 只对工作流节点会话来源生效：普通单聊分叉原样保留 agent_id。
func TestForkSession_ChatSourceKeepsSpeakerAgent(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessageWithAgent("/project", "claude", sessID, "assistant", "发言", nil, false, "", "some-speaker")
	require.NoError(t, err)

	newSessID, err := service.ForkSession(sessID, "/project", "🔀 分叉", 0, "")
	require.NoError(t, err)

	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	assert.Equal(t, "some-speaker", msgs[0].AgentID, "ordinary chat forks keep their agent_id")
}

// 节点那一轮只留下 warning 行（失败/取消）时，懒渲染（要求有真实 assistant 内容）
// 不会触发：分叉时要把背景直接存下来兜底，否则外部后端只拿到 note、看不到历史。
func TestForkSession_WorkflowNodeNoRealReplyFallsBackToStoredBackground(t *testing.T) {
	setupDB(t)

	nodeSess, err := service.CreateSessionWithLockedTitle(
		"/project", "claude", "流程 · 步骤", "claude", "", "workflow", "workflow_node",
	)
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent("/project", "claude", nodeSess, "user", "追问一句", nil, false, "", nodeSess)
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent("/project", "claude", nodeSess, "assistant",
		`{"blocks":[{"type":"warning","text":"backend exploded"}]}`, nil, false, "", nodeSess)
	require.NoError(t, err)

	newSessID, err := service.ForkSession(nodeSess, "/project", "🔀 流程 · 步骤", 0, "")
	require.NoError(t, err)
	assert.False(t, service.SessionHasRealAssistantContent(newSessID), "a warning row is not real content")

	bg := service.GetForkContext(newSessID)
	assert.Contains(t, bg, "追问一句", "the copied history must still reach an external backend")
	assert.Contains(t, service.GetForkNote(newSessID), "handoff")
}

// 节点分叉成新群聊：提示放进背景信封头部，且背景为空时不拼。
func TestForkSession_WorkflowNodeToGroup_NoteInsideBackgroundHeader(t *testing.T) {
	setupDB(t)
	project := "/tmp/fork-node-group-note-test"
	_, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	nodeSess, err := service.CreateSessionWithLockedTitle(
		project, "claude", "流程 · 步骤", "claude", "", "workflow", "workflow_node",
	)
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(project, "claude", nodeSess, "assistant", "节点的产出", nil, false, "", nodeSess)
	require.NoError(t, err)

	groupID, err := service.ForkSessionTo(service.ForkRequest{
		SourceSessionID: nodeSess,
		ProjectPath:     project,
		Title:           "🔀 流程 · 步骤",
		Target:          service.ForkTargetGroup,
		HostAgentID:     "claude",
		MemberSpecs:     []service.GroupMemberSpec{{AgentID: "claude", Backend: "claude"}},
	})
	require.NoError(t, err)
	bg := service.GetForkContext(groupID)
	idxHeader := strings.Index(bg, "Below is the conversation history")
	idxNote := strings.Index(bg, "handoff")
	idxBody := strings.Index(bg, "节点的产出")
	require.GreaterOrEqual(t, idxHeader, 0)
	require.GreaterOrEqual(t, idxNote, 0)
	require.GreaterOrEqual(t, idxBody, 0)
	assert.Less(t, idxHeader, idxNote, "the note sits inside the envelope header")
	assert.Less(t, idxNote, idxBody, "the note comes before the history body")
}
