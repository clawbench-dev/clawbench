package service_test

import (
	"database/sql"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/store"

	"clawbench/internal/model"
	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------- ContinueFromExecution: dedup check ----------

func TestContinueFromExecution_CheckNotContinued(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Daily Review", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Daily Review")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	exists, sessionID, err := service.CheckContinueSession(execID)
	assert.NoError(t, err)
	assert.False(t, exists)
	assert.Empty(t, sessionID)
}

func TestContinueFromExecution_CheckAlreadyContinued(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Daily Review", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Daily Review")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	// Continue the execution
	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)
	assert.NotEmpty(t, newSessID)

	// Check should now find it
	exists, foundSessID, err := service.CheckContinueSession(execID)
	assert.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, newSessID, foundSessID)
}

// ---------- ContinueFromExecution: normal flow ----------

func TestContinueFromExecution_NormalFlow(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Daily Code Review", "claude")
	sessID := helperCreateScheduledSessionWithDetails(t, "/project", "claude", "Daily Code Review", "claude-agent", "claude-sonnet-4-6", "high")
	// Set external session ID on the source session (simulates CLI having assigned one)
	err := service.UpdateExternalSessionID(sessID, "ext-session-123")
	assert.NoError(t, err)
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	// Add messages to the scheduled session
	_, err = service.AddChatMessage("/project", "claude", sessID, "user", "Review the code", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "Code looks good", nil, false, "")
	assert.NoError(t, err)

	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)
	assert.NotEmpty(t, newSessID)

	// New session should be a chat session
	var sessionType string
	err = store.UnsafeDBForTest().QueryRow("SELECT session_type FROM chat_sessions WHERE id = ?", newSessID).Scan(&sessionType)
	assert.NoError(t, err)
	assert.Equal(t, "chat", sessionType)

	// New session should have the task name with [MM-DD HH:MM] prefix as title
	title, err := store.GetSessionTitle(newSessID)
	assert.NoError(t, err)
	assert.Contains(t, title, "Daily Code Review")
	assert.Regexp(t, `^⏰ \[\d{2}-\d{2} \d{2}:\d{2}\] Daily Code Review$`, title)

	// New session should inherit agent/model/thinking
	info, err := service.GetSessionInfo(newSessID)
	assert.NoError(t, err)
	assert.Equal(t, "claude", info.Backend)
	assert.Equal(t, "claude-agent", info.AgentID)
	assert.Equal(t, "claude-sonnet-4-6", info.Model)
	// ThinkingEffort is no longer persisted to DB

	// New session should have source_session_id
	var sourceSessID *string
	err = store.UnsafeDBForTest().QueryRow("SELECT source_session_id FROM chat_sessions WHERE id = ?", newSessID).Scan(&sourceSessID)
	assert.NoError(t, err)
	assert.NotNil(t, sourceSessID)
	assert.Equal(t, sessID, *sourceSessID)

	// External session ID should be inherited from source session
	assert.Equal(t, "ext-session-123", store.GetExternalSessionID(newSessID))

	// Messages should be copied
	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Len(t, msgs, 2)
	assert.Equal(t, "user", msgs[0].Role)
	assert.Equal(t, "Review the code", msgs[0].Content)
	assert.Equal(t, "assistant", msgs[1].Role)
	assert.Equal(t, "Code looks good", msgs[1].Content)
}

// ---------- ContinueFromExecution: dedup (already continued) ----------

func TestContinueFromExecution_AlreadyContinued(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Task", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Task")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	newSessID1, alreadyExists1, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)
	assert.False(t, alreadyExists1)

	// Second call should return the same session with alreadyExists=true
	newSessID2, alreadyExists2, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)
	assert.Equal(t, newSessID1, newSessID2)
	assert.True(t, alreadyExists2)
}

// ---------- ContinueFromExecution: delete then re-continue (restores) ----------

func TestContinueFromExecution_DeletedThenRecontinue(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Task", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Task")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	newSessID1, alreadyExists1, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)
	assert.False(t, alreadyExists1)

	// Delete the continued session
	err = service.ArchiveSession("/project", "claude", newSessID1)
	assert.NoError(t, err)

	// Should restore the archived session, not create a new one
	newSessID2, alreadyExists2, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)
	assert.Equal(t, newSessID1, newSessID2) // Same session ID (restored)
	assert.True(t, alreadyExists2)

	// Session should no longer be archived
	var archived int
	err = store.UnsafeDBForTest().QueryRow("SELECT archived FROM chat_sessions WHERE id = ?", newSessID2).Scan(&archived)
	assert.NoError(t, err)
	assert.Equal(t, 0, archived)
}

// ---------- ContinueFromExecution: session count limit ----------

func TestContinueFromExecution_SessionCountLimit(t *testing.T) {
	setupDB(t)

	// Set max session count
	origMax := model.SessionMaxCount
	model.SessionMaxCount = 1
	t.Cleanup(func() { model.SessionMaxCount = origMax })

	// Create a chat session to fill the limit
	helperCreateSession(t, "/project", "claude", "Existing")

	taskID := helperCreateScheduledTask(t, "Task", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Task")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	_, _, err := service.ContinueFromExecution(execID, "/project")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "session limit")
}

// ---------- ContinueFromExecution: running status rejection ----------

func TestContinueFromExecution_RunningExecution(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Task", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Task")
	execID := helperCreateTaskExecution(t, taskID, sessID, "running")

	_, _, err := service.ContinueFromExecution(execID, "/project")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "running")
}

// ---------- ContinueFromExecution: copy scope ----------

func TestContinueFromExecution_SkipsStreamingMessages(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Task", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Task")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	// Add finalized + streaming messages
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "prompt", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "final", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "streaming...", nil, true, "")
	assert.NoError(t, err)

	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)

	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Len(t, msgs, 2) // user + finalized assistant only
	assert.Equal(t, "user", msgs[0].Role)
	assert.Equal(t, "assistant", msgs[1].Role)
	assert.Equal(t, "final", msgs[1].Content)
}

// ---------- ContinueFromExecution: archived source session ----------

func TestContinueFromExecution_ArchivedSource(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Task", "claude")
	sessID := helperCreateScheduledSessionWithDetails(t, "/project", "claude", "Task", "agent-1", "model-1", "low")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	// Add messages before deleting
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "prompt", nil, false, "")
	assert.NoError(t, err)

	// Archive the source session
	err = service.ArchiveSession("/project", "claude", sessID)
	assert.NoError(t, err)

	// Should still be able to continue (source metadata still readable)
	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)
	assert.NotEmpty(t, newSessID)

	// Inherited fields should still be correct
	info, err := service.GetSessionInfo(newSessID)
	assert.NoError(t, err)
	assert.Equal(t, "claude", info.Backend)
	assert.Equal(t, "agent-1", info.AgentID)
	assert.Equal(t, "model-1", info.Model)
	// ThinkingEffort is no longer persisted to DB
}

// ---------- ContinueFromExecution: execution not found ----------

func TestContinueFromExecution_ExecutionNotFound(t *testing.T) {
	setupDB(t)

	_, _, err := service.ContinueFromExecution(99999, "/project")
	assert.Error(t, err)
}

// ---------- ContinueFromExecution: project mismatch ----------

func TestContinueFromExecution_ProjectMismatch(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Task", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Task")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	// Wrong project path
	_, _, err := service.ContinueFromExecution(execID, "/other-project")
	assert.Error(t, err)
}

// ---------- ContinueFromExecution: field inheritance ----------

func TestContinueFromExecution_FieldInheritance(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Task", "codebuddy")
	sessID := helperCreateScheduledSessionWithDetails(t, "/project", "codebuddy", "Task", "cb-agent", "gpt-4o", "medium")
	// Set external session ID (codebuddy uses ClawBench UUID directly, so external_session_id stays empty)
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)

	info, err := service.GetSessionInfo(newSessID)
	assert.NoError(t, err)
	assert.Equal(t, "codebuddy", info.Backend)
	assert.Equal(t, "cb-agent", info.AgentID)
	assert.Equal(t, "gpt-4o", info.Model)
	// ThinkingEffort is no longer persisted to DB

	// Project path should be inherited
	var projPath string
	err = store.UnsafeDBForTest().QueryRow("SELECT COALESCE(p.path, '') FROM chat_sessions s LEFT JOIN projects p ON p.id = s.project_id WHERE s.id = ?", newSessID).Scan(&projPath)
	assert.NoError(t, err)
	assert.Equal(t, store.NormalizeProjectPath("/project"), projPath)

	// External session ID should be inherited from source session
	// (source session's external_session_id is empty — not yet captured)
	assert.Equal(t, "", store.GetExternalSessionID(newSessID))
}

// ---------- ContinueFromExecution: original session unaffected ----------

func TestContinueFromExecution_OriginalSessionUnaffected(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Task", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Task")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "prompt", nil, false, "")
	assert.NoError(t, err)

	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)

	// Original session should still be scheduled type
	var origType string
	err = store.UnsafeDBForTest().QueryRow("SELECT session_type FROM chat_sessions WHERE id = ?", sessID).Scan(&origType)
	assert.NoError(t, err)
	assert.Equal(t, "scheduled", origType)

	// Original session's source_session_id should be NULL
	var origSource *string
	err = store.UnsafeDBForTest().QueryRow("SELECT source_session_id FROM chat_sessions WHERE id = ?", sessID).Scan(&origSource)
	assert.NoError(t, err)
	assert.Nil(t, origSource)

	// New session should NOT affect original messages
	origMsgs, err := service.GetChatHistory("/project", "claude", sessID)
	assert.NoError(t, err)
	assert.Len(t, origMsgs, 1)

	// New session should be completely separate
	newMsgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Len(t, newMsgs, 1)
}

// ---------- ContinueFromExecution: no messages to copy ----------

func TestContinueFromExecution_NoMessages(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Task", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Task")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	// No messages added — should still create the session
	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)
	assert.NotEmpty(t, newSessID)

	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Empty(t, msgs)
}

// TestContinueFromExecution_FirstMessageRenamesSession: a continued session's
// "⏰ [time] task" title identifies which run it came from, but not what the user
// wants to do with it — so the first message after the continuation names the
// session, exactly like a fork. The time prefix is replaced wholesale rather
// than kept, so both derived-session kinds behave identically.
func TestContinueFromExecution_FirstMessageRenamesSession(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Daily Review", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Daily Review")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	// No messages to copy — the continued session starts with empty history.
	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)

	// Until the branch says what it is for, it carries the run identifier.
	titleBefore, err := store.GetSessionTitle(newSessID)
	assert.NoError(t, err)
	assert.Regexp(t, `^⏰ \[\d{2}-\d{2} \d{2}:\d{2}\] Daily Review$`, titleBefore)

	_, err = service.AddChatMessage("/project", "claude", newSessID, "user", "follow up question", nil, false, "Daily Review")
	assert.NoError(t, err)

	titleAfter, err := store.GetSessionTitle(newSessID)
	assert.NoError(t, err)
	assert.Equal(t, "follow up question", titleAfter,
		"the first message after the continuation should name the session")
}

// Only the FIRST message after the continuation re-titles: once the title is
// 'auto' its rank blocks later messages.
func TestContinueFromExecution_OnlyFirstMessageRenames(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Daily Review", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Daily Review")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)

	_, err = service.AddChatMessage("/project", "claude", newSessID, "user", "first question", nil, false, "Daily Review")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", newSessID, "user", "later question", nil, false, "Daily Review")
	assert.NoError(t, err)

	title, err := store.GetSessionTitle(newSessID)
	assert.NoError(t, err)
	assert.Equal(t, "first question", title, "a later message must not re-title the session")
}

// A manual rename still wins — it writes title_source='custom' (rank 2), which
// outranks the auto title (rank 1).
func TestContinueFromExecution_ManualRenameSurvivesFirstMessage(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Daily Review", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Daily Review")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)

	require.NoError(t, service.SetSessionTitleLocked(newSessID, "我的跟进"))

	_, err = service.AddChatMessage("/project", "claude", newSessID, "user", "this must not become the title", nil, false, "Daily Review")
	assert.NoError(t, err)

	title, err := store.GetSessionTitle(newSessID)
	assert.NoError(t, err)
	assert.Equal(t, "我的跟进", title, "a manual rename must survive the first message")
}

// A continued session records title_source='placeholder': that is what makes the
// first message able to replace the run-identifier title.
func TestContinueFromExecution_TitleSourceIsPlaceholder(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Daily Review", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Daily Review")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)

	var source string
	err = store.UnsafeDBForTest().QueryRow(
		"SELECT COALESCE(title_source, '') FROM chat_sessions WHERE id = ?", newSessID,
	).Scan(&source)
	assert.NoError(t, err)
	assert.Equal(t, "placeholder", source,
		"a continued session's run-identifier title is inherited, not chosen")
}

// ========== Test Helpers ==========

// helperCreateScheduledTask creates a task and returns its ID.
func helperCreateScheduledTask(t *testing.T, name, agentID string) int64 {
	t.Helper()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, status) VALUES (?, ?, '0 8 * * *', ?, 'Do task', 'active')",
		store.ProjectIDForTest(t, "/project"), name, agentID,
	)
	assert.NoError(t, err)
	id, err := result.LastInsertId()
	assert.NoError(t, err)
	return id
}

// helperCreateTaskExecution creates a task execution row and returns its ID.
func helperCreateTaskExecution(t *testing.T, taskID int64, sessionID, status string) int64 {
	t.Helper()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO task_executions (task_id, session_id, status) VALUES (?, ?, ?)",
		taskID, sessionID, status,
	)
	assert.NoError(t, err)
	id, err := result.LastInsertId()
	assert.NoError(t, err)
	return id
}

// helperCreateScheduledSessionWithDetails creates a scheduled session with full metadata.
func helperCreateScheduledSessionWithDetails(t *testing.T, projectPath, backend, title, agentID, modelName, _ string) string {
	t.Helper()
	id, err := service.CreateSession(projectPath, backend, title, agentID, modelName, "default", "scheduled")
	assert.NoError(t, err)
	assert.NotEmpty(t, id)
	// ThinkingEffort is no longer persisted to DB; parameter kept for API compatibility
	return id
}

// ========== ContinueFromExecution: copies chat_tool_calls and chat_thinking ==========

func TestContinueFromExecution_CopiesToolCallsAndThinking(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Daily Review", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Daily Review")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Review", nil, false, "")
	assert.NoError(t, err)
	asstID, err := service.AddChatMessage("/project", "claude", sessID, "assistant",
		`{"blocks":[{"type":"tool_use","id":"toolu_c01","name":"Bash","done":true},{"type":"thinking","think_id":"th_c01","done":true}]}`,
		nil, false, "")
	assert.NoError(t, err)
	assert.NoError(t, service.UpsertToolCall(asstID, sessID, "toolu_c01", "Bash", []byte(`{"command":"ls"}`), "out", "success", "ls", true, 0))
	assert.NoError(t, service.UpsertThinking(asstID, sessID, "th_c01", "continued thought"))

	newSessID, exists, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)
	assert.False(t, exists)
	assert.NotEmpty(t, newSessID)

	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	var newAsstID int64
	for _, m := range msgs {
		if m.Role == "assistant" {
			newAsstID = m.ID
		}
	}
	rec, err := service.GetToolCall("toolu_c01", newAsstID)
	assert.NoError(t, err)
	assert.NotNil(t, rec, "tool call must be copied into continued session")
	th, err := service.GetThinking("th_c01", newAsstID)
	assert.NoError(t, err)
	assert.NotNil(t, th, "thinking must be copied into continued session")
	if th != nil {
		assert.Equal(t, "continued thought", th.Text)
	}
}

// ========== restoreArchivedSession (tested via DB) ==========

// TestRestoreDeletedSession_NonExistent verifies that restoring a non-existent
// session does not error (UPDATE on non-existent row is a no-op).
func TestRestoreDeletedSession_NonExistent(t *testing.T) {
	setupDB(t)

	// Directly call the equivalent of restoreArchivedSession via DB
	_, err := store.UnsafeDBForTest().Exec(
		"UPDATE chat_sessions SET archived = 0, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		"non-existent-session-id",
	)
	assert.NoError(t, err)
}

// TestRestoreDeletedSession_AlreadyRestored verifies that restoring an
// already-active session (archived=0) is idempotent — no error, no side effect.
func TestRestoreDeletedSession_AlreadyRestored(t *testing.T) {
	setupDB(t)

	sid := helperCreateSession(t, "/project", "claude", "Active")
	// Session is already active (archived=0)
	_, err := store.UnsafeDBForTest().Exec(
		"UPDATE chat_sessions SET archived = 0, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		sid,
	)
	assert.NoError(t, err)

	var archived int
	err = store.UnsafeDBForTest().QueryRow("SELECT archived FROM chat_sessions WHERE id = ?", sid).Scan(&archived)
	assert.NoError(t, err)
	assert.Equal(t, 0, archived, "session should still be active")
}

// ========== CheckContinueSession: archived session auto-restore ==========

// TestCheckContinueSession_AutoRestoresDeletedSession verifies that
// CheckContinueSession finds a archived continued session and
// auto-restores it (sets archived=0), returning exists=true.
func TestCheckContinueSession_AutoRestoresDeletedSession(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Task", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Task")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	// Continue the execution to create a continued session
	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)

	// Archive the continued session
	err = service.ArchiveSession("/project", "claude", newSessID)
	assert.NoError(t, err)

	// CheckContinueSession should find and auto-restore the archived session
	exists, foundID, err := service.CheckContinueSession(execID)
	assert.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, newSessID, foundID)

	// Verify the session is restored (archived=0)
	var archived int
	err = store.UnsafeDBForTest().QueryRow("SELECT archived FROM chat_sessions WHERE id = ?", newSessID).Scan(&archived)
	assert.NoError(t, err)
	assert.Equal(t, 0, archived, "session should be restored (archived=0)")
}

// ========== Dedup query: ORDER BY with both active and archived sessions ==========

// TestContinueFromExecution_DedupPrefersActiveOverDeleted verifies that
// when both an active and a archived continued session exist for the same
// source_session_id, the dedup query (ORDER BY archived ASC, updated_at DESC LIMIT 1)
// returns the active one, so no unnecessary restore happens.
func TestContinueFromExecution_DedupPrefersActiveOverDeleted(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Task", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Task")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	// First continuation creates session A
	sessA, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)

	// Archive session A
	err = service.ArchiveSession("/project", "claude", sessA)
	assert.NoError(t, err)

	// Manually create session B (simulating a second continued session)
	// by directly inserting into the DB with a different ID
	sessB := "manual-continued-session-b"
	_ = store.UnsafeDBForTest().QueryRow("SELECT id FROM chat_sessions WHERE id = ?", sessB).Scan(new(string))
	// sessB shouldn't exist yet
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, source_session_id, external_session_id) VALUES (?, ?, ?, ?, ?, ?, ?, 'chat', ?, ?)",
		sessB, "/project", "claude", "Manual B", "", "default", "", sessID, sessID,
	)
	assert.NoError(t, err)

	// Now dedup: ORDER BY archived ASC should prefer sessB (archived=0) over sessA (archived=1)
	exists, foundID, err := service.CheckContinueSession(execID)
	assert.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, sessB, foundID, "active session B should be preferred over archived session A")
}

// ========== ContinueFromExecution with empty external_session_id ==========

// TestContinueFromExecution_EmptyExternalSessionID verifies that when the source
// session has an empty external_session_id (e.g., session_capture was missed),
// the continued session still gets created with the empty value.
// buildChatRequest handles this by clearing effectiveSessionID (no --resume).
func TestContinueFromExecution_EmptyExternalSessionID(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Task", "pi")
	sessID := helperCreateScheduledSession(t, "/project", "pi", "Task")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	// Clear external_session_id to simulate missed session_capture
	err := service.UpdateExternalSessionID(sessID, "")
	assert.NoError(t, err)

	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)
	assert.NotEmpty(t, newSessID)

	// Continued session should have empty external_session_id (inherited from source)
	extID := store.GetExternalSessionID(newSessID)
	assert.Equal(t, "", extID, "continued session should inherit empty external_session_id")
}

// ========== Restored session preserves all chat history ==========

// TestContinueFromExecution_RestoredSessionPreservesHistory verifies that
// when a continued session is archived and then restored, all chat history
// is still present. This was a key bug: the old code archived
// chat_history rows, but now only the session record is archived.
func TestContinueFromExecution_RestoredSessionPreservesHistory(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Task", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Task")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	// Add messages to source session
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "Review the code", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "Code looks good", nil, false, "")
	assert.NoError(t, err)

	// Continue the execution
	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)

	// Verify the continued session has messages
	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	assert.NoError(t, err)
	assert.Len(t, msgs, 2)

	// Add an extra message to the continued session
	_, err = service.AddChatMessage("/project", "claude", newSessID, "user", "Tell me more", nil, false, "")
	assert.NoError(t, err)

	// Archive the continued session
	err = service.ArchiveSession("/project", "claude", newSessID)
	assert.NoError(t, err)

	// Restore via ContinueFromExecution
	restoredID, alreadyExists, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)
	assert.Equal(t, newSessID, restoredID)
	assert.True(t, alreadyExists)

	// Verify chat history is intact after restore
	// GetChatHistory works even for archived sessions since chat_history has no deleted column
	msgs, err = service.GetChatHistory("/project", "claude", restoredID)
	assert.NoError(t, err)
	assert.Len(t, msgs, 3, "restored session should have all 3 messages (2 copied + 1 added)")
	assert.Equal(t, "user", msgs[0].Role)
	assert.Equal(t, "Review the code", msgs[0].Content)
	assert.Equal(t, "assistant", msgs[1].Role)
	assert.Equal(t, "Code looks good", msgs[1].Content)
	assert.Equal(t, "user", msgs[2].Role)
	assert.Equal(t, "Tell me more", msgs[2].Content)
}

// ========== Archived source session external_session_id read ==========

// TestContinueFromExecution_ArchivedSourceReadsExternalSessionID verifies
// that ContinueFromExecution can read external_session_id from a archived
// source session (the query does not filter by archived=0).
func TestContinueFromExecution_ArchivedSourceReadsExternalSessionID(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Task", "opencode")
	sessID := helperCreateScheduledSession(t, "/project", "opencode", "Task")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	// Set external_session_id on the source session
	err := service.UpdateExternalSessionID(sessID, "opencode-sess-xyz")
	assert.NoError(t, err)

	// Archive the source session
	err = service.ArchiveSession("/project", "opencode", sessID)
	assert.NoError(t, err)

	// Continue should still be able to read external_session_id from the archived source
	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)
	assert.Equal(t, "opencode-sess-xyz", store.GetExternalSessionID(newSessID),
		"continued session should inherit external_session_id from archived source")
}

// ========== Title format edge cases ==========

// TestContinueFromExecution_TitleFormatWithExplicitTimestamp verifies the
// [MM-DD HH:MM] title prefix with a known execution timestamp.
func TestContinueFromExecution_TitleFormatWithExplicitTimestamp(t *testing.T) {
	setupDB(t)

	taskID := helperCreateScheduledTask(t, "Daily Review", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Daily Review")

	// Insert execution with a known created_at
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO task_executions (task_id, session_id, status, created_at) VALUES (?, ?, 'completed', '2026-03-15 08:30:00')",
		taskID, sessID,
	)
	assert.NoError(t, err)
	execID, _ := result.LastInsertId()

	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	assert.NoError(t, err)

	title, err := store.GetSessionTitle(newSessID)
	assert.NoError(t, err)
	assert.Equal(t, "⏰ [03-15 08:30] Daily Review", title)
}

// Regression test: copied messages must NOT have ISO 8601 UTC timestamps
// (e.g. "2026-05-29T01:59:53Z") because the Go SQLite driver converts DATETIME
// to that format when reading. When written back, the format breaks string-based
// time comparisons with CURRENT_TIMESTAMP format ("YYYY-MM-DD HH:MM:SS"),
// causing phantom unread badges. The fix: let the database assign CURRENT_TIMESTAMP
// as created_at instead of copying the ISO-format value.
func TestContinueFromExecution_CreatedAtFormatConsistent(t *testing.T) {
	setupDB(t)
	projectPath := "/project"

	taskID := helperCreateScheduledTask(t, "Format Test", "claude")
	sessID := helperCreateScheduledSession(t, projectPath, "claude", "Format Test")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	// Add messages (AddChatMessage uses DEFAULT CURRENT_TIMESTAMP → "YYYY-MM-DD HH:MM:SS")
	_, err := service.AddChatMessage(projectPath, "claude", sessID, "user", "prompt", nil, false, "")
	assert.NoError(t, err)
	_, err = service.AddChatMessage(projectPath, "claude", sessID, "assistant", "response", nil, false, "")
	assert.NoError(t, err)

	newSessID, _, err := service.ContinueFromExecution(execID, projectPath)
	assert.NoError(t, err)

	// Verify: copied messages' created_at should NOT contain 'T' or 'Z' (ISO format markers)
	var hasBadFormat int
	err = store.UnsafeDBForTest().QueryRow(
		"SELECT COUNT(*) FROM chat_history WHERE session_id = ? AND (created_at LIKE '%T%' OR created_at LIKE '%Z%')",
		newSessID,
	).Scan(&hasBadFormat)
	assert.NoError(t, err)
	assert.Equal(t, 0, hasBadFormat, "copied messages should use CURRENT_TIMESTAMP format, not ISO 8601")

	// Verify: unread count query should return 0 for the continued session
	// (last_read_at is set at creation time, and created_at uses the same format)
	var unreadCount int
	err = store.UnsafeDBForTest().QueryRow(
		`
		SELECT COALESCE(unread.cnt, 0) FROM chat_sessions s
		LEFT JOIN (
			SELECT h.session_id, COUNT(*) AS cnt
			FROM chat_history h
			JOIN chat_sessions s2 ON s2.id = h.session_id
			WHERE h.project_id = (SELECT id FROM projects WHERE path = ?)
			  AND h.role = 'assistant' AND h.streaming = 0
			  AND (s2.last_read_at IS NULL OR h.created_at > s2.last_read_at)
			GROUP BY h.session_id
		) unread ON unread.session_id = s.id
		WHERE s.id = ?`,
		projectPath, newSessID,
	).Scan(&unreadCount)
	assert.NoError(t, err)
	assert.Equal(t, 0, unreadCount, "continued session should have 0 unread messages after creation")
}

// ========== CheckContinueSession: execution not found ==========

func TestCheckContinueSession_ExecutionNotFound(t *testing.T) {
	setupDB(t)

	exists, sessionID, err := service.CheckContinueSession(99999)
	assert.Error(t, err)
	assert.False(t, exists)
	assert.Empty(t, sessionID)
}

// ========== ContinueFromExecution: task not found ==========

func TestContinueFromExecution_TaskNotFound(t *testing.T) {
	setupDB(t)

	// Create an execution referencing a non-existent task
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Task")
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO task_executions (task_id, session_id, status) VALUES (99999, ?, 'completed')",
		sessID,
	)
	assert.NoError(t, err)
	execID, _ := result.LastInsertId()

	_, _, err = service.ContinueFromExecution(execID, "/project")
	assert.Error(t, err)
}

// ========== CheckContinueSession: closed DB connection ==========

func TestCheckContinueSession_ClosedDB(t *testing.T) {
	setupDB(t)

	// Use a closed DB connection — this triggers a real error from the SQL driver
	closedDB, err := sql.Open("sqlite", ":memory:")
	assert.NoError(t, err)
	closedDB.Close()
	cleanup := store.SetDBForTest(closedDB, closedDB)
	t.Cleanup(cleanup)

	exists, sessionID, err := service.CheckContinueSession(1)
	assert.Error(t, err)
	assert.False(t, exists)
	assert.Empty(t, sessionID)
}

// ========== restoreArchivedSession: DB error path ==========

func TestRestoreDeletedSession_DBError(t *testing.T) {
	setupDB(t)

	// Set DB to a closed connection to trigger an error
	closedDB, err := sql.Open("sqlite", ":memory:")
	assert.NoError(t, err)
	closedDB.Close()
	cleanup := store.SetDBForTest(closedDB, closedDB)
	t.Cleanup(cleanup)

	// restoreArchivedSession is private, but we can test the equivalent DB call
	_, err = store.UnsafeDBForTest().Exec(
		"UPDATE chat_sessions SET archived = 0, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		"some-session-id",
	)
	assert.Error(t, err, "should fail with closed DB")
}

// ---------- ForkSession: group source (was decision #74's refusal) ----------

// A group timeline IS forkable now, but into a single chat it must NOT copy the
// message rows: their agent_id values are member row ids that do not exist in
// the new session (the exact defect that motivated the old blanket refusal).
// The history is carried as background text on the target instead.
func TestForkSession_GroupToChat_UsesBackgroundNotCopiedRows(t *testing.T) {
	setupDB(t)
	project := "/tmp/fork-group-test"
	_, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	groupID, hostID, err := service.CreateGroup(project, "讨论组", "claude", "claude", "Host")
	require.NoError(t, err)

	_, err = service.AddSystemMessage(project, groupID, "轮到用户发言")
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(project, "claude", groupID, "user", "用户提问", nil, false, "", "")
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(project, "claude", groupID, "assistant", "主持人回答", nil, false, "", hostID)
	require.NoError(t, err)

	newID, err := service.ForkSession(groupID, project, "forked", 0, "")
	require.NoError(t, err, "a group session must be forkable")

	// No rows copied.
	msgs, err := store.GetMessagesBySessionIDRaw(newID)
	require.NoError(t, err)
	assert.Empty(t, msgs, "group fork must not copy message rows")

	// Background captured, with speaker names and without system rows.
	bg := service.GetForkContext(newID)
	assert.Contains(t, bg, "用户提问")
	assert.Contains(t, bg, "主持人回答")
	assert.NotContains(t, bg, "轮到用户发言", "system rows are orchestration, not conversation")

	// Lineage recorded for the session-list fork tree.
	var source string
	require.NoError(t, store.ReadDB().QueryRow("SELECT COALESCE(source_session_id, '') FROM chat_sessions WHERE id = ?", newID).Scan(&source))
	assert.Equal(t, groupID, source)
}

// The legacy chat→chat path is unchanged: messages ARE copied and no background
// is written.
func TestForkSession_ChatToChat_StillCopiesMessages(t *testing.T) {
	setupDB(t)
	project := "/tmp/fork-chat-copy-test"
	_, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	sid, err := service.CreateSession(project, "claude", "T", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(project, "claude", sid, "user", "hello", nil, false, "", "")
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(project, "claude", sid, "assistant", "hi", nil, false, "", "")
	require.NoError(t, err)

	newID, err := service.ForkSession(sid, project, "forked", 0, "")
	require.NoError(t, err)

	msgs, err := store.GetMessagesBySessionIDRaw(newID)
	require.NoError(t, err)
	assert.Len(t, msgs, 2, "chat fork keeps copying rows")
	assert.Equal(t, "", service.GetForkContext(newID), "copied rows need no background")
}

// A chat source forked INTO a group: members are new, no rows are copied, and
// the source history becomes background.
func TestForkSessionTo_GroupTarget(t *testing.T) {
	setupDB(t)
	project := "/tmp/fork-to-group-test"
	_, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	sid, err := service.CreateSession(project, "claude", "T", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(project, "claude", sid, "user", "背景里的提问", nil, false, "", "")
	require.NoError(t, err)

	groupID, err := service.ForkSessionTo(service.ForkRequest{
		SourceSessionID: sid,
		ProjectPath:     project,
		Title:           "🔀 T",
		Target:          service.ForkTargetGroup,
		HostAgentID:     "claude",
		MemberSpecs:     []service.GroupMemberSpec{{AgentID: "claude", Backend: "claude"}},
	})
	require.NoError(t, err)

	assert.Equal(t, "group", service.GetSessionType(groupID))
	assert.Contains(t, service.GetForkContext(groupID), "背景里的提问")

	msgs, err := store.GetMessagesBySessionIDRaw(groupID)
	require.NoError(t, err)
	assert.Empty(t, msgs, "the new group starts empty; history is background only")

	var source string
	require.NoError(t, store.ReadDB().QueryRow("SELECT COALESCE(source_session_id, '') FROM chat_sessions WHERE id = ?", groupID).Scan(&source))
	assert.Equal(t, sid, source)
}

// A member row is a hidden connection carrier with no timeline; forking it
// would produce an empty session, so it is refused.
func TestForkSessionTo_RefusesMemberRow(t *testing.T) {
	setupDB(t)
	project := "/tmp/fork-member-test"
	_, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	_, hostID, err := service.CreateGroup(project, "讨论组", "claude", "claude", "Host")
	require.NoError(t, err)

	_, err = service.ForkSession(hostID, project, "forked", 0, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "group member")
}

// The guard must not over-reach: an ordinary chat still forks.
func TestForkSession_AllowsChat(t *testing.T) {
	setupDB(t)
	project := "/tmp/fork-chat-test"
	_, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	sid, err := service.CreateSession(project, "claude", "T", "claude", "", "default", "chat")
	require.NoError(t, err)
	_, err = service.AddChatMessage(project, "claude", sid, "user", "hello", nil, false, "T")
	require.NoError(t, err)

	forked, err := service.ForkSession(sid, project, "forked", 0, "")
	require.NoError(t, err)
	assert.NotEmpty(t, forked)
}

// 工作流节点会话分叉成普通单聊：复制消息行（用户看得到），首轮另带一条
// 「别再写交接卡」的提示。
func TestForkSession_WorkflowNodeToChat_CopiesRowsWithForkNote(t *testing.T) {
	setupDB(t)
	project := "/tmp/fork-node-bg-test"
	_, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	nodeSess, err := service.CreateSessionWithLockedTitle(
		project, "claude", "流程 · 步骤", "claude", "", "workflow", "workflow_node",
	)
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(project, "claude", nodeSess, "user", "任务书正文", nil, false, "", nodeSess, service.MessageSourceWorkflowPrompt)
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(project, "claude", nodeSess, "assistant", "节点的产出", nil, false, "", nodeSess)
	require.NoError(t, err)

	newID, err := service.ForkSession(nodeSess, project, "forked", 0, "")
	require.NoError(t, err)
	require.Equal(t, "chat", service.GetSessionType(newID))

	msgs, err := store.GetMessagesBySessionIDRaw(newID)
	require.NoError(t, err)
	require.Len(t, msgs, 2, "the node's conversation is copied so the user can read it")
	assert.Contains(t, service.GetForkNote(newID), "handoff")
}

// 节点会话也可以分叉成新群聊：背景注入同样带上，消息行不复制。
func TestForkSession_WorkflowNodeToGroup_UsesBackground(t *testing.T) {
	setupDB(t)
	project := "/tmp/fork-node-group-test"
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
	require.Equal(t, "group", service.GetSessionType(groupID))
	assert.Contains(t, service.GetForkContext(groupID), "节点的产出")
	assert.Contains(t, service.GetForkContext(groupID), "handoff")
}

// ---------- ContinueFromExecution: workflow run ----------

// helperSetupWorkflowTables installs the production workflow DDL (never a hand
// trimmed copy, so a new column cannot silently break these tests).
func helperSetupWorkflowTables(t *testing.T) {
	t.Helper()
	db := store.UnsafeDBForTest()
	for _, ddl := range []string{dbschema.WorkflowRunsDDL, dbschema.WorkflowRunNodesDDL} {
		_, err := db.Exec(ddl)
		require.NoError(t, err)
	}
}

// helperRegisterAgent swaps in a small, self-contained agent roster for the
// duration of one test and restores the previous one on cleanup. Restores
// DefaultAgentID too: GetDefaultAgentID prefers it over AgentList[0], and other
// tests in this package set it.
func helperRegisterAgents(t *testing.T, agents ...*model.Agent) {
	t.Helper()
	origAgents, origList, origDefault := model.Agents, model.AgentList, model.DefaultAgentID
	m := make(map[string]*model.Agent, len(agents))
	for _, a := range agents {
		m[a.ID] = a
	}
	model.ReplaceAgents(m, agents)
	model.DefaultAgentID = agents[0].ID
	t.Cleanup(func() {
		model.ReplaceAgents(origAgents, origList)
		model.DefaultAgentID = origDefault
	})
}

// 工作流定时任务续接：运行会话是调度记录（没有正文），正文在节点会话里。
// 续接必须把「运行会话 + 它用过的所有节点会话」整套复制成一条普通单聊，
// 并按原消息 id 顺序合并；身份取最后一步的节点会话（不能继承 backend='workflow'）。
func TestContinueFromExecution_WorkflowRunCopiesNodeSessions(t *testing.T) {
	setupDB(t)
	helperSetupWorkflowTables(t)
	helperRegisterAgents(t, &model.Agent{ID: "builtin", Backend: "builtin"})
	project := "/project"
	_, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	taskID := helperCreateScheduledTask(t, "爽文", "builtin")
	runSess, err := service.CreateSession(project, "workflow", "爽文相关", "", "", "workflow", store.SessionTypeWorkflowCron)
	require.NoError(t, err)

	node1, err := service.CreateSessionWithLockedTitle(project, "builtin", "爽文 · 起草", "builtin", "", "workflow", store.SessionTypeWorkflowNode)
	require.NoError(t, err)
	node2, err := service.CreateSessionWithLockedTitle(project, "builtin", "爽文 · 定稿", "builtin", "", "workflow", store.SessionTypeWorkflowNode)
	require.NoError(t, err)
	require.NoError(t, service.UpdateExternalSessionID(node1, "ext-draft"))
	require.NoError(t, service.UpdateExternalSessionID(node2, "ext-final"))
	// 最后一步的思考深度/模式选择与流程级自动同意审批：续接后应跟着走。
	service.PersistThinkingEffortPick(node2, "high", "")
	service.PersistModePick(node2, "plan")
	require.NoError(t, service.UpdateSessionAutoApprove(node2, true))

	// 运行会话：调度系统行；节点会话：提示词 + 正文。
	_, err = service.AddChatMessage(project, "workflow", runSess, "system", "运行开始", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(project, "workflow", node1, "user", "写一篇爽文", nil, false, "", node1, service.MessageSourceWorkflowPrompt)
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(project, "builtin", node1, "assistant", "草稿正文", nil, false, "", node1)
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(project, "workflow", node2, "user", "请定稿", nil, false, "", node2, service.MessageSourceWorkflowPrompt)
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(project, "builtin", node2, "assistant", "定稿正文", nil, false, "", node2)
	require.NoError(t, err)
	_, err = service.AddChatMessage(project, "workflow", runSess, "system", "运行完成", nil, false, "")
	require.NoError(t, err)

	pid, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_runs (id, workflow_id, project_id, snapshot_json, status, session_id) VALUES ('wfr1', 'wf1', ?, '{}', 'succeeded', ?)`, pid, runSess)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_run_nodes (id, run_id, node_id, status, session_id) VALUES ('n1', 'wfr1', 'a', 'succeeded', ?), ('n2', 'wfr1', 'b', 'succeeded', ?)`, node1, node2)
	require.NoError(t, err)

	execID := helperCreateTaskExecution(t, taskID, runSess, "completed")
	newID, already, err := service.ContinueFromExecution(execID, project)
	require.NoError(t, err)
	require.False(t, already)
	require.Equal(t, "chat", service.GetSessionType(newID))

	// 身份来自最后一步（定稿），不是运行会话的 backend='workflow'。
	info, err := service.GetSessionInfo(newID)
	require.NoError(t, err)
	assert.Equal(t, "builtin", info.Backend)
	assert.Equal(t, "builtin", info.AgentID)
	// external_session_id 刻意不继承（与 ForkSession 一致）：否则会和新会话
	// 共用最后一步的 ACP 会话。
	assert.Empty(t, store.GetExternalSessionID(newID), "must not share the last node's external session")

	msgs, err := store.GetMessagesBySessionIDRaw(newID)
	require.NoError(t, err)
	require.Len(t, msgs, 6, "运行会话 + 两条节点会话的全部消息按顺序合并")
	assert.Equal(t, "运行开始", msgs[0].Content)
	assert.Equal(t, "写一篇爽文", msgs[1].Content)
	assert.Equal(t, "草稿正文", msgs[2].Content)
	assert.Equal(t, "请定稿", msgs[3].Content)
	assert.Equal(t, "定稿正文", msgs[4].Content)
	assert.Equal(t, "运行完成", msgs[5].Content)
	assert.Equal(t, service.MessageSourceWorkflowPrompt, msgs[1].Source, "prompt tag follows the message")
	for _, m := range msgs {
		assert.Empty(t, m.AgentID, "节点会话的发言人 id 不该带进普通单聊")
	}

	// 最后一步的思考深度 / 模式 / 自动同意审批跟着走。
	cs := service.GetContextState(newID)
	require.NotNil(t, cs)
	require.NotNil(t, cs.ThinkingEffort)
	assert.Equal(t, "high", cs.ThinkingEffort.CurrentID)
	require.NotNil(t, cs.Mode)
	assert.Equal(t, "plan", cs.Mode.CurrentModeID)
	var autoApprove int
	require.NoError(t, store.ReadDB().QueryRow("SELECT auto_approve FROM chat_sessions WHERE id = ?", newID).Scan(&autoApprove))
	assert.Equal(t, 1, autoApprove)

	// 首轮提示：别再写交接卡（历史里每一步都有一张）。
	assert.Equal(t, service.WorkflowRunContinueNote, service.GetForkNote(newID))

	// 第二次续接走去重，拿回同一条会话。
	again, exists, err := service.ContinueFromExecution(execID, project)
	require.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, newID, again)
}

// 工作流运行一个节点都没跑（在首个节点前就失败/取消）：续接退回默认专家，
// 不能继承 backend='workflow'。
func TestContinueFromExecution_WorkflowRunWithoutNodeSessions(t *testing.T) {
	setupDB(t)
	helperSetupWorkflowTables(t)
	helperRegisterAgents(t, &model.Agent{ID: "fallback-agent", Backend: "fallback-agent"})
	_, err := store.ProjectIDForPath("/project")
	require.NoError(t, err)

	taskID := helperCreateScheduledTask(t, "爽文", "builtin")
	runSess, err := service.CreateSession("/project", "workflow", "爽文", "", "", "workflow", store.SessionTypeWorkflowCron)
	require.NoError(t, err)
	_, err = service.AddChatMessage("/project", "workflow", runSess, "system", "运行失败", nil, false, "")
	require.NoError(t, err)
	execID := helperCreateTaskExecution(t, taskID, runSess, "failed")

	newID, _, err := service.ContinueFromExecution(execID, "/project")
	require.NoError(t, err)
	info, err := service.GetSessionInfo(newID)
	require.NoError(t, err)
	assert.Equal(t, "fallback-agent", info.AgentID)
	assert.Equal(t, "fallback-agent", info.Backend, "不能继承 workflow 这个假后端名")
}

// 最后一步的节点会话建出来了却一条消息都没写（刚建就被取消）：身份仍按
// workflow_run_nodes 的执行顺序取到最后一步，不能退回上一步。
func TestContinueFromExecution_WorkflowRunLastNodeWithoutMessages(t *testing.T) {
	setupDB(t)
	helperSetupWorkflowTables(t)
	project := "/project"
	pid, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	helperRegisterAgents(t,
		&model.Agent{ID: "draft-agent", Backend: "draft-agent"},
		&model.Agent{ID: "final-agent", Backend: "final-agent"},
	)

	taskID := helperCreateScheduledTask(t, "爽文", "draft-agent")
	runSess, err := service.CreateSession(project, "workflow", "爽文", "", "", "workflow", store.SessionTypeWorkflowCron)
	require.NoError(t, err)
	node1, err := service.CreateSessionWithLockedTitle(project, "draft-agent", "起草", "draft-agent", "", "workflow", store.SessionTypeWorkflowNode)
	require.NoError(t, err)
	node2, err := service.CreateSessionWithLockedTitle(project, "final-agent", "定稿", "final-agent", "", "workflow", store.SessionTypeWorkflowNode)
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(project, "draft-agent", node1, "assistant", "草稿", nil, false, "", node1)
	require.NoError(t, err)

	_, err = store.WriteExec(`INSERT INTO workflow_runs (id, workflow_id, project_id, snapshot_json, status, session_id) VALUES ('wfr1', 'wf1', ?, '{}', 'cancelled', ?)`, pid, runSess)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_run_nodes (id, run_id, node_id, status, session_id, started_at) VALUES ('n1', 'wfr1', 'a', 'succeeded', ?, '2026-01-01 00:00:01'), ('n2', 'wfr1', 'b', 'cancelled', ?, '2026-01-01 00:00:02')`, node1, node2)
	require.NoError(t, err)

	execID := helperCreateTaskExecution(t, taskID, runSess, "cancelled")
	newID, _, err := service.ContinueFromExecution(execID, project)
	require.NoError(t, err)
	info, err := service.GetSessionInfo(newID)
	require.NoError(t, err)
	assert.Equal(t, "final-agent", info.AgentID, "last step is decided by the node execution order, not by where the last message sits")
	assert.Equal(t, "final-agent", info.Backend)
}

// 续接的默认专家回落：项目里配置的默认专家不可用时，退到第一个「本项目可见且
// 没被禁用」的专家；一个都没有就返回空串（让发送时如实报错，不硬编一个）。
func TestContinueFromExecution_WorkflowRunFallsBackToVisibleAgent(t *testing.T) {
	setupDB(t)
	helperSetupWorkflowTables(t)
	_, err := store.ProjectIDForPath("/project")
	require.NoError(t, err)

	// 默认专家被禁用 → 跳过它，选下一个可见的。
	helperRegisterAgents(t,
		&model.Agent{ID: "disabled-default", Backend: "disabled-default", Disabled: true},
		&model.Agent{ID: "usable", Backend: "usable"},
	)

	taskID := helperCreateScheduledTask(t, "爽文", "usable")
	runSess, err := service.CreateSession("/project", "workflow", "爽文", "", "", "workflow", store.SessionTypeWorkflowCron)
	require.NoError(t, err)
	_, err = service.AddChatMessage("/project", "workflow", runSess, "system", "运行失败", nil, false, "")
	require.NoError(t, err)
	execID := helperCreateTaskExecution(t, taskID, runSess, "failed")

	newID, _, err := service.ContinueFromExecution(execID, "/project")
	require.NoError(t, err)
	info, err := service.GetSessionInfo(newID)
	require.NoError(t, err)
	assert.Equal(t, "usable", info.AgentID, "禁用的默认专家要跳过")
	assert.Equal(t, "usable", info.Backend)
}

// 一个可用专家都没有时，续接出来的会话不带专家（backend 也留空，不写 workflow）。
func TestContinueFromExecution_WorkflowRunNoUsableAgentLeavesEmpty(t *testing.T) {
	setupDB(t)
	helperSetupWorkflowTables(t)
	_, err := store.ProjectIDForPath("/project")
	require.NoError(t, err)
	helperRegisterAgents(t, &model.Agent{ID: "all-disabled", Backend: "all-disabled", Disabled: true})

	taskID := helperCreateScheduledTask(t, "爽文", "all-disabled")
	runSess, err := service.CreateSession("/project", "workflow", "爽文", "", "", "workflow", store.SessionTypeWorkflowCron)
	require.NoError(t, err)
	_, err = service.AddChatMessage("/project", "workflow", runSess, "system", "运行失败", nil, false, "")
	require.NoError(t, err)
	execID := helperCreateTaskExecution(t, taskID, runSess, "failed")

	newID, _, err := service.ContinueFromExecution(execID, "/project")
	require.NoError(t, err)
	info, err := service.GetSessionInfo(newID)
	require.NoError(t, err)
	assert.Empty(t, info.AgentID)
	assert.Empty(t, info.Backend, "不能留下 workflow 这个假后端名")
}

// 最后一步的节点会话把 configOptions 也选过：续接要一并继承（与 mode /
// thinkingEffort 同一路）。
func TestContinueFromExecution_InheritsConfigOptionsFromLastNode(t *testing.T) {
	setupDB(t)
	helperSetupWorkflowTables(t)
	helperRegisterAgents(t, &model.Agent{ID: "builtin", Backend: "builtin"})
	project := "/project"
	pid, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	taskID := helperCreateScheduledTask(t, "爽文", "builtin")
	runSess, err := service.CreateSession(project, "workflow", "爽文", "", "", "workflow", store.SessionTypeWorkflowCron)
	require.NoError(t, err)
	node1, err := service.CreateSessionWithLockedTitle(project, "builtin", "定稿", "builtin", "", "workflow", store.SessionTypeWorkflowNode)
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent(project, "builtin", node1, "assistant", "定稿正文", nil, false, "", node1)
	require.NoError(t, err)
	// 最后一步存了一组 configOptions 选择。
	service.PersistConfigOptionPicks(node1, map[string]string{"sandbox": "workspace-write"})
	require.NotNil(t, service.GetContextState(node1), "节点会话要先存下 configOptions")

	_, err = store.WriteExec(`INSERT INTO workflow_runs (id, workflow_id, project_id, snapshot_json, status, session_id) VALUES ('wfr1', 'wf1', ?, '{}', 'succeeded', ?)`, pid, runSess)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_run_nodes (id, run_id, node_id, status, session_id) VALUES ('n1', 'wfr1', 'a', 'succeeded', ?)`, node1)
	require.NoError(t, err)
	execID := helperCreateTaskExecution(t, taskID, runSess, "completed")

	newID, _, err := service.ContinueFromExecution(execID, project)
	require.NoError(t, err)
	cs := service.GetContextState(newID)
	require.NotNil(t, cs)
	require.NotNil(t, cs.ConfigOptions, "configOptions 要跟着续接过来")
	assert.Equal(t, "workspace-write", cs.ConfigOptions.Values["sandbox"])
}
