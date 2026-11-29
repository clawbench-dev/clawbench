package service

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/ws"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The pin means "the last reply this run actually produced". An attempt that
// produced nothing must not take it away from an earlier one: a retry that dies
// silently used to leave the row rendering "no text output" over an answer the
// run had already given.
func TestPinExecutionReply_EmptyAttemptKeepsTheEarlierReply(t *testing.T) {
	setupSchedulerExecDB(t)

	execID, err := AddTaskExecution(1, "s-pin", "auto")
	require.NoError(t, err)
	require.NoError(t, SetExecutionMessageID(execID, 42))

	// A later attempt that produced no blocks must not overwrite the pin.
	pinExecutionReply(execID, 43, nil)
	assert.Equal(t, int64(42), pinnedMessageIDOf(t, execID),
		"an empty attempt must not hide the reply an earlier attempt produced")

	// A later attempt WITH content wins: the pin is the newest reply, not the
	// first one.
	pinExecutionReply(execID, 43, []model.ContentBlock{{Type: "text", Text: "第二次的结论"}})
	assert.Equal(t, int64(43), pinnedMessageIDOf(t, execID))
}

// The shared turn implementation (the in-chat path) must pin its reply too.
// Its ExecutionID arrives through TurnSpec, and Finalize is the only place that
// knows the row the content landed in.
func TestRunTurn_PinsReplyToTheExecution(t *testing.T) {
	backendName := fmt.Sprintf("test-run-turn-pin-%d", replyPinBackendSeq.Add(1))
	ai.RegisterBackend(backendName, func() ai.AIBackend { return &oneShotTextBackend{text: "本次运行的结论"} })

	setupSchedulerExecDB(t)
	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"pin-agent": {ID: "pin-agent", Name: "Pin Agent", Backend: backendName},
	}
	t.Cleanup(func() { model.Agents = origAgents })

	origMgr := ws.GetManager()
	ws.SetManagerForTest(ws.NewManagerForTest())
	t.Cleanup(func() { ws.SetManagerForTest(origMgr) })

	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type) VALUES ('s-pin-turn', 1, ?, 'T', 'pin-agent', 'chat')",
		backendName,
	)
	require.NoError(t, err)
	execID, err := AddTaskExecution(1, "s-pin-turn", "auto")
	require.NoError(t, err)

	res := runTurn(TurnSpec{
		Ctx:                   context.Background(),
		Mode:                  ModeInteractive,
		ProjectPath:           "/tmp",
		BackendName:           backendName,
		SessionID:             "s-pin-turn",
		AgentID:               "pin-agent",
		ChatReq:               ai.ChatRequest{Prompt: "hi"},
		DrainOnFinalize:       true,
		SuppressSummarization: true,
		ExecutionID:           execID,
	})
	require.Zero(t, res.Err)
	require.NotZero(t, res.MsgID, "the turn must have persisted its reply")

	assert.Equal(t, res.MsgID, pinnedMessageIDOf(t, execID),
		"the turn must pin its own reply, not leave it to the caller")
}

// A run's notification must quote the reply the run is pinned to, not the
// conversation's newest assistant message. Several runs share one conversation,
// so "newest" is another message as soon as anything else lands.
func TestGetExecutionResponsePreview_UsesThePinNotTheNewestMessage(t *testing.T) {
	setupSchedulerExecDB(t)

	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES ('s-preview', 1, 'claude', 'T', 'chat')",
	)
	require.NoError(t, err)

	insertReply := func(content string) int64 {
		t.Helper()
		res, err := store.WriteExec(
			"INSERT INTO chat_history (project_id, role, content, session_id, backend) VALUES (1, 'assistant', ?, 's-preview', 'claude')",
			content,
		)
		require.NoError(t, err)
		id, err := res.LastInsertId()
		require.NoError(t, err)
		return id
	}

	pinned := insertReply(`{"blocks":[{"type":"text","text":"本次运行的结论"}]}`)
	insertReply(`{"blocks":[{"type":"text","text":"用户在会话里后来的提问得到的回答"}]}`)

	execID, err := AddTaskExecution(1, "s-preview", "auto")
	require.NoError(t, err)
	require.NoError(t, SetExecutionMessageID(execID, pinned))

	preview, messageID := getExecutionResponsePreviewWithMessageID(fmt.Sprintf("%d", execID), "s-preview")
	assert.Equal(t, pinned, messageID, "the notification must point at the run's own reply")
	assert.Contains(t, preview, "本次运行的结论")
	assert.NotContains(t, preview, "用户后来", "the newest message belongs to another turn")

	// Unpinned (nothing produced): no preview at all, rather than borrowing the
	// conversation's newest answer.
	unpinnedExec, err := AddTaskExecution(1, "s-preview", "auto")
	require.NoError(t, err)
	preview, messageID = getExecutionResponsePreviewWithMessageID(fmt.Sprintf("%d", unpinnedExec), "s-preview")
	assert.Zero(t, messageID)
	assert.Empty(t, preview)
}

// The in-chat path: the execution id travels on the queued row, through the
// launch config, into the turn. Every link matters — without it an in-chat run's
// history shows nothing even though the reply sits in the conversation.
func TestExecuteStreamRunShared_PinsReplyToTheExecution(t *testing.T) {
	backendName := fmt.Sprintf("test-shared-run-pin-%d", replyPinBackendSeq.Add(1))
	ai.RegisterBackend(backendName, func() ai.AIBackend { return &oneShotTextBackend{text: "会话内的结论"} })

	setupSchedulerExecDB(t)
	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"pin-agent": {ID: "pin-agent", Name: "Pin Agent", Backend: backendName},
	}
	t.Cleanup(func() { model.Agents = origAgents })

	origMgr := ws.GetManager()
	ws.SetManagerForTest(ws.NewManagerForTest())
	t.Cleanup(func() { ws.SetManagerForTest(origMgr) })

	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type) VALUES ('s-shared-pin', 1, ?, 'T', 'pin-agent', 'chat')",
		backendName,
	)
	require.NoError(t, err)
	execID, err := AddTaskExecution(1, "s-shared-pin", "auto")
	require.NoError(t, err)

	res := executeStreamRunShared(context.Background(), LaunchConfig{
		SessionID:   "s-shared-pin",
		ProjectPath: "/tmp",
		BackendName: backendName,
		AgentID:     "pin-agent",
		Message:     "hi",
		ExecutionID: execID,
	})
	require.NotZero(t, res.msgID, "the turn must have persisted its reply")
	assert.Equal(t, res.msgID, pinnedMessageIDOf(t, execID),
		"the in-chat turn must pin its reply to the execution that posted the message")
}

func pinnedMessageIDOf(t *testing.T, execID int64) int64 {
	t.Helper()
	var id int64
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT message_id FROM task_executions WHERE id = ?", execID,
	).Scan(&id))
	return id
}

var replyPinBackendSeq atomic.Int32

// oneShotTextBackend answers every turn with one text block and a terminal
// event, which is all a pin test needs.
type oneShotTextBackend struct{ text string }

func (b *oneShotTextBackend) Name() string { return "test-one-shot-text" }

func (b *oneShotTextBackend) ExecuteStream(_ context.Context, _ ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{Type: "content", Content: b.text}
	ch <- ai.StreamEvent{Type: "done"}
	close(ch)
	return ch, nil
}
