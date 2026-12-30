package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"clawbench/internal/store"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/ws"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- SessionExecutor handleNonTerminalEvent coverage ---

func TestSessionExecutor_HandleNonTerminalEvent_SessionCaptureEmpty(t *testing.T) {
	ctx := context.Background()
	cfg := RunConfig{
		Mode:        ModeScheduled,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   "sess-cap",
		AgentID:     "test",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	// Empty session_capture should not capture
	event := ai.StreamEvent{Type: "session_capture", Content: ""}
	executor.handleNonTerminalEvent(event)
}

func TestSessionExecutor_HandleNonTerminalEvent_MetadataCapture(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	ctx := context.Background()
	cfg := RunConfig{
		Mode:        ModeScheduled,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	event := ai.StreamEvent{Type: "metadata", Meta: &ai.Metadata{InputTokens: 500, SessionID: "ext-123"}}
	executor.handleNonTerminalEvent(event)
	assert.NotNil(t, executor.responseMetadata)
	assert.Equal(t, 500, executor.responseMetadata.InputTokens)
}

func TestSessionExecutor_HandleNonTerminalEvent_MetadataWithoutSessionID(t *testing.T) {
	ctx := context.Background()
	cfg := RunConfig{
		Mode:        ModeScheduled,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   "sess-meta2",
		AgentID:     "test",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	event := ai.StreamEvent{Type: "metadata", Meta: &ai.Metadata{InputTokens: 100}}
	executor.handleNonTerminalEvent(event)
	assert.NotNil(t, executor.responseMetadata)
	assert.Equal(t, 100, executor.responseMetadata.InputTokens)
}

func TestSessionExecutor_HandleNonTerminalEvent_IncrementalPersistence(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	ctx := context.Background()
	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	// The first event flushes immediately because lastFlush starts as the zero
	// value (time.Since(zero) is huge). Subsequent events within flushInterval
	// are rate-limited. Explicitly flush to verify the accumulated content is
	// persisted to the streaming message row.
	for range 5 {
		event := ai.StreamEvent{Type: "content", Content: "msg"}
		executor.handleNonTerminalEvent(event)
	}
	executor.flushStreamingMessage()
	// Verify by checking DB
	var content string
	err := store.ReadDB().QueryRow(
		"SELECT content FROM chat_history WHERE session_id = ? AND streaming = 1",
		sid,
	).Scan(&content)
	require.NoError(t, err)
	assert.Contains(t, content, "msg")
}

// subscribeExecutorClient installs a test WS manager, connects one client and
// subscribes it to the session so events forwarded by the executor land in
// that client's buffer. It returns the subscription and a cleanup func.
func subscribeExecutorClient(t *testing.T, sessionID string) (*ws.ClientSubscription, func()) {
	t.Helper()
	orig := ws.GetManager()
	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "executor-extra-client", "")
	mgr.StreamHub().Subscribe("executor-extra-client", sessionID)
	cleanup := func() {
		mgr.StreamHub().UnsubscribeAll("executor-extra-client")
		ws.SetManagerForTest(orig)
	}
	return sub, cleanup
}

func TestSessionExecutor_HandleNonTerminalEvent_InteractiveSSEForward(t *testing.T) {
	sub, cleanup := subscribeExecutorClient(t, "sess-sse")
	defer cleanup()

	ctx := context.Background()
	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   "sess-sse",
		AgentID:     "test",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	event := ai.StreamEvent{Type: "content", Content: "hello SSE"}
	executor.handleNonTerminalEvent(event)

	// Content deltas are coalesced on the way out; flush so the frame reaches
	// the subscribed client, then assert it really was forwarded.
	executor.flushCoalesced()
	require.Eventually(t, func() bool {
		return clientReceivedContent(sub, "hello SSE")
	}, 2*time.Second, 10*time.Millisecond, "content event must be forwarded to subscribed WS client")
}

// clientReceivedContent reports whether the client's replay buffer holds a
// chat_stream content frame carrying want.
func clientReceivedContent(sub *ws.ClientSubscription, want string) bool {
	for _, ev := range sub.GetBufferedEvents() {
		data, ok := ev.Data.(ws.ChatStreamData)
		if !ok || data.EventType != "content" {
			continue
		}
		if m, ok := data.Payload.(map[string]string); ok && m["content"] == want {
			return true
		}
	}
	return false
}

func TestSessionExecutor_HandleNonTerminalEvent_SSESendFailure(t *testing.T) {
	// A cancelled executor context must not stop handleNonTerminalEvent from
	// accumulating/forwarding what the backend already emitted.
	sub, cleanup := subscribeExecutorClient(t, "sess-sse-fail")
	defer cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   "sess-sse-fail",
		AgentID:     "test",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)
	cancel()

	event := ai.StreamEvent{Type: "content", Content: "hello"}
	executor.handleNonTerminalEvent(event)
	executor.flushCoalesced()

	assert.True(t, clientReceivedContent(sub, "hello"),
		"event emitted before ctx cancellation must still be forwarded")
}

func TestSessionExecutor_HandleNonTerminalEvent_ToolUseMetaExtraction(t *testing.T) {
	sub, cleanup := subscribeExecutorClient(t, "sess-tool-meta")
	defer cleanup()

	ctx := context.Background()
	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   "sess-tool-meta",
		AgentID:     "test",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	event := ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "Read", ID: "tool-1", Input: `{"file_path":"/src/main.go"}`},
	}
	executor.handleNonTerminalEvent(event)

	// The forwarded tool_use frame must carry ToolMeta extracted from Input.
	var frame ws.ChatStreamData
	found := false
	for _, ev := range sub.GetBufferedEvents() {
		if d, ok := ev.Data.(ws.ChatStreamData); ok && d.EventType == "tool_use" {
			frame = d
			found = true
		}
	}
	require.True(t, found, "tool_use must be forwarded to the subscribed client")
	payload, ok := frame.Payload.(map[string]any)
	require.True(t, ok, "payload type %T", frame.Payload)
	assert.Equal(t, "tool-1", payload["id"])
	assert.Equal(t, "/src/main.go", payload["file_path"], "ToolMeta.FilePath must be attached to the forwarded frame")
}

// --- SessionExecutor RunWithChannel additional coverage ---

func TestSessionExecutor_RunWithChannel_ErrorEvent(t *testing.T) {
	events := []ai.StreamEvent{
		{Type: "content", Content: "partial"},
		{Type: "error", Error: "something went wrong"},
	}
	result := runExecutorWithEvents(t, events, ModeScheduled)

	assert.True(t, result.ReceivedTerminal)
	// Error event should be accumulated as a warning block
	found := false
	for _, b := range result.Blocks {
		if b.Type == "warning" {
			found = true
		}
	}
	assert.True(t, found, "expected warning block to be accumulated from error event")
}

func TestSessionExecutor_RunWithChannel_ContentProducesTextBlock(t *testing.T) {
	events := []ai.StreamEvent{
		{Type: "content", Content: "first content"},
		{Type: "done"},
	}
	result := runExecutorWithEvents(t, events, ModeScheduled)

	require.True(t, result.ReceivedTerminal)
	require.Len(t, result.Blocks, 1)
	assert.Equal(t, "text", result.Blocks[0].Type)
	assert.Equal(t, "first content", result.Blocks[0].Text)
	// A non-empty completed turn must not be classified empty and carries no
	// cancel reason in scheduled mode.
	assert.False(t, result.Empty)
	assert.Empty(t, result.CancelReason)
}

// --- drainRemainingEvents ---

func TestDrainRemainingEvents_NilAndEmptyChannel(t *testing.T) {
	ctx := context.Background()
	cfg := RunConfig{SessionID: "test", BackendName: "test", ProjectPath: "/test", AgentID: "test", ChatRequest: ai.ChatRequest{Prompt: "hello"}}

	// nil channel: early return, no panic.
	executor := NewSessionExecutor(ctx, cfg)
	executor.drainRemainingEvents(nil)
	assert.Empty(t, executor.blocks)
	// drainAndPersistCancelledMetadata must also treat a nil channel as a no-op
	// (it can be called from a cancel path whose event channel was never
	// created), without touching responseMetadata.
	executor.drainAndPersistCancelledMetadata(nil)
	assert.Nil(t, executor.responseMetadata)

	// closed empty channel: loop exits immediately, no panic.
	executor2 := NewSessionExecutor(ctx, cfg)
	ch := make(chan ai.StreamEvent)
	close(ch)
	executor2.drainRemainingEvents(ch)
	assert.Empty(t, executor2.blocks)
}

func TestDrainRemainingEvents_SkipsContentButKeepsToolEvents(t *testing.T) {
	ctx := context.Background()
	cfg := RunConfig{SessionID: "test", BackendName: "test", ProjectPath: "/test", AgentID: "test", ChatRequest: ai.ChatRequest{Prompt: "hello"}}
	executor := NewSessionExecutor(ctx, cfg)
	ch := make(chan ai.StreamEvent, 3)
	// A content event must NOT be accumulated by the drain path (it only handles
	// tool/session_capture/metadata), while a tool event in the same batch must be.
	ch <- ai.StreamEvent{Type: "content", Content: "not accumulated"}
	ch <- ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "Read", ID: "drain-mixed-tool", Input: `{"file_path":"/c.go"}`},
	}
	close(ch)

	executor.drainRemainingEvents(ch)

	require.Len(t, executor.blocks, 1, "content must be skipped, tool_use accumulated")
	assert.Equal(t, "tool_use", executor.blocks[0].Type)
	assert.Equal(t, "drain-mixed-tool", executor.blocks[0].ID)
}

func TestDrainRemainingEvents_ToolUseEvents(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	ctx := context.Background()
	cfg := RunConfig{
		Mode:               ModeInteractive,
		ProjectPath:        "/test",
		BackendName:        "test",
		SessionID:          sid,
		AgentID:            "test-agent",
		ChatRequest:        ai.ChatRequest{Prompt: "hello"},
		StreamingMessageID: msgID,
	}
	executor := NewSessionExecutor(ctx, cfg)

	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "Read", ID: "tool-drain-1", Input: `{"file_path":"/src/main.go"}`},
	}
	close(ch)

	executor.drainRemainingEvents(ch)

	// Verify tool call block was accumulated
	found := false
	for _, b := range executor.blocks {
		if b.Type == "tool_use" && b.ID == "tool-drain-1" {
			found = true
			assert.Equal(t, "Read", b.Name)
		}
	}
	assert.True(t, found, "tool_use event should be accumulated into blocks")

	// Verify tool call was persisted to DB
	record, err := GetToolCall("tool-drain-1", msgID)
	require.NoError(t, err)
	require.NotNil(t, record, "tool call should be persisted via drainRemainingEvents")
	assert.Equal(t, "Read", record.Name)
}

func TestDrainRemainingEvents_ToolResultEvents(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	ctx := context.Background()
	cfg := RunConfig{
		Mode:               ModeInteractive,
		ProjectPath:        "/test",
		BackendName:        "test",
		SessionID:          sid,
		AgentID:            "test-agent",
		ChatRequest:        ai.ChatRequest{Prompt: "hello"},
		StreamingMessageID: msgID,
	}
	executor := NewSessionExecutor(ctx, cfg)

	// Pre-populate a tool_use block so tool_result can find it
	ai.AccumulateBlock(&executor.blocks, ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "Bash", ID: "tool-drain-2", Input: `{"command":"ls"}`},
	})

	ch := make(chan ai.StreamEvent, 1)
	ch <- ai.StreamEvent{
		Type: "tool_result",
		Tool: &ai.ToolCall{Name: "Bash", ID: "tool-drain-2", Output: "file1.go", Done: true, Status: "success"},
	}
	close(ch)

	executor.drainRemainingEvents(ch)

	// Verify tool result was accumulated into the existing block
	found := false
	for _, b := range executor.blocks {
		if b.Type == "tool_use" && b.ID == "tool-drain-2" {
			found = true
			assert.Equal(t, "file1.go", b.Output)
			assert.True(t, b.Done)
		}
	}
	assert.True(t, found, "tool_result should update existing block")
}

func TestDrainRemainingEvents_SessionCaptureEvent(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	ctx := context.Background()
	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{Type: "session_capture", Content: "ext-drain-captured"}
	close(ch)

	executor.drainRemainingEvents(ch)

	// Verify external session ID was persisted
	extID := store.GetExternalSessionID(sid)
	assert.Equal(t, "ext-drain-captured", extID)
}

func TestDrainRemainingEvents_MetadataWithSessionID(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	ctx := context.Background()
	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{Type: "metadata", Meta: &ai.Metadata{SessionID: "ext-drain-meta"}}
	close(ch)

	executor.drainRemainingEvents(ch)

	// Verify external session ID from metadata was persisted
	extID := store.GetExternalSessionID(sid)
	assert.Equal(t, "ext-drain-meta", extID)
}

func TestDrainRemainingEvents_MetadataWithNilMeta(t *testing.T) {
	ctx := context.Background()
	cfg := RunConfig{SessionID: "test", BackendName: "test", ProjectPath: "/test", AgentID: "test", ChatRequest: ai.ChatRequest{Prompt: "hello"}}
	executor := NewSessionExecutor(ctx, cfg)

	ch := make(chan ai.StreamEvent, 1)
	ch <- ai.StreamEvent{Type: "metadata", Meta: nil}
	close(ch)

	executor.drainRemainingEvents(ch)
}

// A metadata event that arrives after the event loop exited is the ONLY usage
// record a cancelled ACP turn ever produces (ACPConn.emitCancelledTurnUsage
// emits it once ctx is done). Before this, the drain only read SessionID off
// such an event and threw the usage away — so every cancelled turn reached
// chat_metadata as an all-zero row.
func TestDrainRemainingEvents_AdoptsMetadataUsage(t *testing.T) {
	ctx := context.Background()
	cfg := RunConfig{SessionID: "test", BackendName: "test", ProjectPath: "/test", AgentID: "test", ChatRequest: ai.ChatRequest{Prompt: "hello"}}
	executor := NewSessionExecutor(ctx, cfg)

	ch := make(chan ai.StreamEvent, 1)
	ch <- ai.StreamEvent{Type: "metadata", Meta: &ai.Metadata{
		InputTokens:  38229,
		OutputTokens: 10,
		Credit:       3.85,
		StopReason:   "cancelled",
	}}
	close(ch)

	executor.drainRemainingEvents(ch)

	require.NotNil(t, executor.responseMetadata, "the drained metadata must be adopted")
	assert.Equal(t, 38229, executor.responseMetadata.InputTokens)
	assert.Equal(t, 10, executor.responseMetadata.OutputTokens)
	assert.InDelta(t, 3.85, executor.responseMetadata.Credit, 1e-9)
	assert.Equal(t, "cancelled", executor.responseMetadata.StopReason)
}

// Merging, not replacing: the metadata buildResult already produced carries
// WallMs and the session-level model/transport, which the drained event has no
// way to know. Filling only empty fields keeps both halves.
func TestDrainRemainingEvents_MergesIntoExistingMetadata(t *testing.T) {
	ctx := context.Background()
	cfg := RunConfig{SessionID: "test", BackendName: "test", ProjectPath: "/test", AgentID: "test", ChatRequest: ai.ChatRequest{Prompt: "hello"}}
	executor := NewSessionExecutor(ctx, cfg)
	executor.responseMetadata = &ai.Metadata{WallMs: 1234, Model: "glm-5.1", InputTokens: 500}

	ch := make(chan ai.StreamEvent, 1)
	ch <- ai.StreamEvent{Type: "metadata", Meta: &ai.Metadata{
		InputTokens:  0, // a drained event with no counters must not erase the recorded one
		OutputTokens: 42,
		Credit:       1.5,
		Model:        "stale-model",
	}}
	close(ch)

	executor.drainRemainingEvents(ch)

	assert.Equal(t, 1234, executor.responseMetadata.WallMs, "WallMs is computed by the executor and has no counterpart in the event")
	assert.Equal(t, "glm-5.1", executor.responseMetadata.Model, "the recorded model must win over the event's")
	assert.Equal(t, 500, executor.responseMetadata.InputTokens, "a zero in the event must never erase a recorded value")
	assert.Equal(t, 42, executor.responseMetadata.OutputTokens)
	assert.InDelta(t, 1.5, executor.responseMetadata.Credit, 1e-9)
}

// --- buildContentJSON additional coverage ---

func TestSessionExecutor_BuildContentJSON_EmptyWithUserCancel(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	result := RunResult{CancelReason: "user"}
	meta := &ai.Metadata{}
	content, blocks := executor.buildContentJSON(nil, result, meta)

	assert.NotEmpty(t, content)
	assert.Empty(t, blocks, "user cancel should not add warning blocks")
	assert.Contains(t, content, "cancelled")
}

func TestSessionExecutor_BuildContentJSON_EmptyWithContextCancel(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	result := RunResult{}
	meta := &ai.Metadata{}
	content, blocks := executor.buildContentJSON(nil, result, meta)

	assert.NotEmpty(t, content)
	assert.Len(t, blocks, 1)
	assert.Equal(t, "warning", blocks[0].Type)
	assert.Contains(t, content, "cancelled")
}

func TestSessionExecutor_BuildContentJSON_WithBlocksAndCancel(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	blocks := []model.ContentBlock{{Type: "text", Text: "partial"}}
	result := RunResult{CancelReason: "user", Blocks: blocks}
	meta := &ai.Metadata{}
	content, finalBlocks := executor.buildContentJSON(blocks, result, meta)

	assert.NotEmpty(t, content)
	assert.Contains(t, content, "cancelled")
	assert.Len(t, finalBlocks, 1) // original block, no extra warning when blocks present + cancel
}

func TestSessionExecutor_BuildContentJSON_WithBlocks_RestartCancel(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	blocks := []model.ContentBlock{{Type: "text", Text: "partial response"}}
	result := RunResult{CancelReason: cancelReasonRestart, Blocks: blocks}
	meta := &ai.Metadata{}
	content, finalBlocks := executor.buildContentJSON(blocks, result, meta)

	// Restart interrupt keeps the partial content AND appends a restart warning
	// block (so the frontend shows the "服务重启，AI 响应中断" banner with the
	// continue button after reload), and marks the message cancelled.
	assert.Contains(t, content, `"cancelled":true`)
	require.Len(t, finalBlocks, 2, "original partial block + restart warning block")
	assert.Equal(t, "text", finalBlocks[0].Type)
	assert.Equal(t, "partial response", finalBlocks[0].Text)
	assert.Equal(t, "warning", finalBlocks[1].Type)
	assert.Equal(t, ai.ReasonRestart, finalBlocks[1].Reason)
	assert.Contains(t, content, `"reason":"restart"`)
}

func TestSessionExecutor_BuildContentJSON_DefaultEmptyReason(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	ctx := context.Background()

	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	result := RunResult{}
	meta := &ai.Metadata{}
	content, blocks := executor.buildContentJSON(nil, result, meta)

	assert.NotEmpty(t, content)
	assert.Len(t, blocks, 1)
	assert.Equal(t, "warning", blocks[0].Type)
	assert.Equal(t, ai.ReasonEmpty, blocks[0].Reason)
}

// --- injectSessionMetadata additional coverage ---

func TestSessionExecutor_InjectSessionMetadata_NilModeAndEffort(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	ctx := context.Background()
	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	meta := &ai.Metadata{}
	executor.injectSessionMetadata(meta)

	// No command and not the built-in backend: there is no transport to report.
	// The value is derived, never defaulted to a mode the agent cannot run.
	assert.Equal(t, "", meta.Transport)
}

func TestSessionExecutor_InjectSessionMetadata_WithSessionModel(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	_ = UpdateSessionModel(sid, "custom-model")

	ctx := context.Background()
	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	meta := &ai.Metadata{}
	executor.injectSessionMetadata(meta)

	assert.Equal(t, "custom-model", meta.Model)
}

// TestSessionExecutor_InjectSessionMetadata_FromTheTurnRequest pins the fix for
// the blank "模式" and "思考深度" rows in the message detail modal of a built-in
// agent: it has no ACP connection, so the connection cache was always empty.
// The turn's own request carries what it actually ran with.
func TestSessionExecutor_InjectSessionMetadata_FromTheTurnRequest(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"builtin-test": {ID: "builtin-test", Name: "Builtin", Backend: "builtin", BuiltinBackend: true},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "builtin-test")
	executor := NewSessionExecutor(context.Background(), RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "builtin",
		SessionID:   sid,
		AgentID:     "builtin-test",
		ChatRequest: ai.ChatRequest{Prompt: "hi", Mode: model.ModeRead, ThinkingEffort: "high"},
	})

	meta := &ai.Metadata{}
	executor.injectSessionMetadata(meta)

	assert.Equal(t, model.ModeRead, meta.Mode)
	assert.Equal(t, "high", meta.ThinkingEffort)
	assert.Equal(t, model.TransportInProcess, meta.Transport)
}

// An empty mode/effort in the request must stay empty: a turn that ran with no
// effort must not be recorded as if the user had picked one.
func TestSessionExecutor_InjectSessionMetadata_EmptyRequestLeavesThemEmpty(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"builtin-test": {ID: "builtin-test", Name: "Builtin", Backend: "builtin", BuiltinBackend: true},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "builtin-test")
	executor := NewSessionExecutor(context.Background(), RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "builtin",
		SessionID:   sid,
		AgentID:     "builtin-test",
		ChatRequest: ai.ChatRequest{Prompt: "hi"},
	})

	meta := &ai.Metadata{}
	executor.injectSessionMetadata(meta)

	assert.Equal(t, "", meta.ThinkingEffort)
	// The mode falls back to the built-in agent's own default (the one a turn
	// with no explicit mode narrows its grant with), so a scheduled task — which
	// builds its request without a mode — is not recorded blank.
	assert.Equal(t, model.ModeFull, meta.Mode)
}

// ACP agents keep reporting their own mode: the request-carried fallback must
// not overwrite it, and an agent that is not built-in must not get a guessed
// mode when nothing else knows one.
func TestSessionExecutor_InjectSessionMetadata_NonBuiltinDoesNotGuessMode(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"acp-test": {ID: "acp-test", Name: "ACP", Backend: "codebuddy", AcpCommand: "x acp", PreferredMode: "code"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "acp-test")
	executor := NewSessionExecutor(context.Background(), RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "codebuddy",
		SessionID:   sid,
		AgentID:     "acp-test",
		ChatRequest: ai.ChatRequest{Prompt: "hi"},
	})

	meta := &ai.Metadata{}
	executor.injectSessionMetadata(meta)

	assert.Equal(t, "", meta.Mode)
	assert.Equal(t, "", meta.ThinkingEffort)
}

// A backend that reports no metadata leaves responseMetadata nil; Finalize calls
// this unconditionally. Dereferencing it took the whole turn down, so a nil
// metadata must be an explicit no-op rather than "impossible".
func TestSessionExecutor_InjectSessionMetadata_NilMetadataIsNoOp(t *testing.T) {
	setupExecutorDB(t)
	defer func() { model.Agents = nil }()

	executor := NewSessionExecutor(context.Background(), RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   "nil-metadata-session",
		AgentID:     "test-agent",
	})

	assert.NotPanics(t, func() { executor.injectSessionMetadata(nil) })
}

// --- captureExternalSessionID additional coverage ---

func TestSessionExecutor_CaptureExternalSessionID_AlreadySet(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	ctx := context.Background()
	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	// First capture
	executor.captureExternalSessionID("ext-first")
	extID := store.GetExternalSessionID(sid)
	assert.Equal(t, "ext-first", extID)

	// Second capture with different ID — should NOT overwrite
	// (existingExtID != e.cfg.SessionID, so it should be kept)
	executor.captureExternalSessionID("ext-second")
	extID = store.GetExternalSessionID(sid)
	assert.Equal(t, "ext-first", extID, "should not overwrite existing external session ID")
}

// --- upsertToolCallToDB coverage ---

// A tool_result frame forwarded to clients must carry the extracted ToolMeta
// (file_path etc.) on its chat_stream payload — that is what the frontend uses
// to render the tool card without re-parsing input.
func TestSessionExecutor_HandleNonTerminalEvent_ToolResultMetaExtraction(t *testing.T) {
	sub, cleanup := subscribeExecutorClient(t, "sess-tool-result")
	defer cleanup()

	ctx := context.Background()
	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   "sess-tool-result",
		AgentID:     "test",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	event := ai.StreamEvent{
		Type: "tool_result",
		Tool: &ai.ToolCall{Name: "Read", ID: "tool-2", Output: "file contents", Input: `{"file_path":"/src/main.go"}`, Done: true, Status: "success"},
	}
	executor.handleNonTerminalEvent(event)

	var frame ws.ChatStreamData
	found := false
	for _, ev := range sub.GetBufferedEvents() {
		if d, ok := ev.Data.(ws.ChatStreamData); ok && d.EventType == "tool_result" {
			frame = d
			found = true
		}
	}
	require.True(t, found, "tool_result must be forwarded to the subscribed client")
	payload, ok := frame.Payload.(map[string]any)
	require.True(t, ok, "payload type %T", frame.Payload)
	assert.Equal(t, "tool-2", payload["id"])
	assert.Equal(t, "/src/main.go", payload["file_path"], "ToolMeta.FilePath must be attached to the forwarded frame")
}

// --- Finalize with metadata save ---

func TestSessionExecutor_Finalize_SavesMetadata(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	ctx := context.Background()
	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(ctx, cfg)

	result := RunResult{
		ReceivedTerminal: true,
		Blocks:           []model.ContentBlock{{Type: "text", Text: "ok"}},
		Metadata:         &ai.Metadata{InputTokens: 100, OutputTokens: 50, CostUSD: 0.01},
	}
	finalized := executor.Finalize(result, nil)
	assert.True(t, finalized.MsgID > 0)

	// Verify metadata was saved
	var inputTokens int
	err := store.ReadDB().QueryRow("SELECT input_tokens FROM chat_metadata WHERE message_id = ?", finalized.MsgID).Scan(&inputTokens)
	require.NoError(t, err)
	assert.Equal(t, 100, inputTokens)
}

// --- buildResult empty response detection ---

func TestSessionExecutor_BuildResult_EmptyWithCancelReason(t *testing.T) {
	// When blocks is empty but there IS a cancel reason, Empty should be false
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	ctx := context.Background()
	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}

	SetCancelReason(sid, "user")

	events := []ai.StreamEvent{{Type: "done"}}
	ch := make(chan ai.StreamEvent, len(events))
	for _, e := range events {
		ch <- e
	}
	close(ch)

	executor := NewSessionExecutor(ctx, cfg)
	result := executor.RunWithChannel(ch)

	// Empty blocks + cancel reason = NOT marked as Empty
	assert.False(t, result.Empty, "should not be marked Empty when there's a cancel reason")
	assert.Equal(t, "user", result.CancelReason)
}

// --- Scheduled mode: no cancel reason lookup ---

func TestSessionExecutor_BuildResult_ScheduledNoCancelReasonLookup(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	ctx := context.Background()
	cfg := RunConfig{
		Mode:        ModeScheduled,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}

	events := []ai.StreamEvent{{Type: "done"}}
	ch := make(chan ai.StreamEvent, len(events))
	for _, e := range events {
		ch <- e
	}
	close(ch)

	executor := NewSessionExecutor(ctx, cfg)
	result := executor.RunWithChannel(ch)

	assert.True(t, result.Empty, "should be marked Empty when no blocks and no cancel in scheduled mode")
	assert.Empty(t, result.CancelReason, "scheduled mode should not have cancel reason")
}

// --- upsertToolCallToDB with StreamingMessageID set and matching block ---

func TestSessionExecutor_UpsertToolCallToDB_WithStreamingMessageID(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	ctx := context.Background()
	cfg := RunConfig{
		Mode:               ModeInteractive,
		ProjectPath:        "/test",
		BackendName:        "test",
		SessionID:          sid,
		AgentID:            "test-agent",
		ChatRequest:        ai.ChatRequest{Prompt: "hello"},
		StreamingMessageID: 0, // will be set by AddChatMessage
	}
	executor := NewSessionExecutor(ctx, cfg)

	// Create a streaming assistant message to get a valid StreamingMessageID
	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)
	executor.cfg.StreamingMessageID = msgID

	// Accumulate a tool_use block first
	toolEvent := ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "Read", ID: "tool-upsert-1", Input: `{"file_path":"/src/main.go"}`},
	}
	ai.AccumulateBlock(&executor.blocks, toolEvent)

	// Now call upsertToolCallToDB — should find the block and persist it
	executor.upsertToolCallToDB(toolEvent)

	// Verify the tool call was persisted
	record, err := GetToolCall("tool-upsert-1", msgID)
	require.NoError(t, err)
	require.NotNil(t, record, "tool call should be persisted in DB")
	assert.Equal(t, "Read", record.Name)
	assert.Equal(t, sid, record.SessionID)
}

func TestSessionExecutor_UpsertToolCallToDB_NoMatchingBlock(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	ctx := context.Background()
	cfg := RunConfig{
		Mode:               ModeInteractive,
		ProjectPath:        "/test",
		BackendName:        "test",
		SessionID:          sid,
		AgentID:            "test-agent",
		ChatRequest:        ai.ChatRequest{Prompt: "hello"},
		StreamingMessageID: msgID,
	}
	executor := NewSessionExecutor(ctx, cfg)

	// Tool event with no matching block in executor.blocks
	toolEvent := ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "Bash", ID: "tool-no-match"},
	}
	executor.upsertToolCallToDB(toolEvent)

	// Should not have persisted — no matching block
	record, err := GetToolCall("tool-no-match", msgID)
	require.NoError(t, err)
	assert.Nil(t, record, "should not persist tool call without matching block")
}

// --- buildResult AskUserQuestion persistence ---

func TestSessionExecutor_BuildResult_AskUserQuestionPersisted(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	ctx := context.Background()
	cfg := RunConfig{
		Mode:               ModeInteractive,
		ProjectPath:        "/test",
		BackendName:        "test",
		SessionID:          sid,
		AgentID:            "test-agent",
		ChatRequest:        ai.ChatRequest{Prompt: "hello"},
		StreamingMessageID: msgID,
	}
	executor := NewSessionExecutor(ctx, cfg)

	// Set up blocks with an AskUserQuestion block (prefixed with "ask-")
	executor.blocks = []model.ContentBlock{
		{Type: "tool_use", ID: "ask-001", Name: "AskUserQuestion", Input: map[string]any{"question": "Continue?"}, Output: "", Status: "pending", Summary: "Asking user", Done: false},
		{Type: "text", Text: "partial response"},
	}

	// buildResult processes the blocks (pure transformation, no DB side effects).
	wallStart := time.Now()
	result := executor.buildResult(true, wallStart)

	// AskUserQuestion tool calls are persisted only in Finalize, not buildResult.
	// Simulate the full pipeline by calling persistToolCalls on the result blocks.
	executor.persistToolCalls(result.Blocks)

	// Verify the AskUserQuestion tool call was persisted
	record, err := GetToolCall("ask-001", msgID)
	require.NoError(t, err)
	require.NotNil(t, record, "AskUserQuestion tool call should be persisted after persistToolCalls")
	assert.Equal(t, "AskUserQuestion", record.Name)
	_ = result
}

// --- handleNonTerminalEvent upserts tool call when StreamingMessageID set ---

func TestSessionExecutor_HandleNonTerminalEvent_UpsertToolCall(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	ctx := context.Background()
	cfg := RunConfig{
		Mode:               ModeInteractive,
		ProjectPath:        "/test",
		BackendName:        "test",
		SessionID:          sid,
		AgentID:            "test-agent",
		ChatRequest:        ai.ChatRequest{Prompt: "hello"},
		StreamingMessageID: msgID,
	}
	executor := NewSessionExecutor(ctx, cfg)

	// tool_use event should be accumulated and upserted to DB
	event := ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "Bash", ID: "tool-handle-1", Input: `{"command":"ls"}`},
	}
	executor.handleNonTerminalEvent(event)

	// Verify tool call was persisted
	record, err := GetToolCall("tool-handle-1", msgID)
	require.NoError(t, err)
	require.NotNil(t, record, "tool call should be persisted via handleNonTerminalEvent")
	assert.Equal(t, "Bash", record.Name)
}

// --- UpsertToolCall and GetToolCall direct tests ---

func TestSessionExecutor_TrackToolDuration(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	ctx := context.Background()
	cfg := RunConfig{
		Mode:               ModeInteractive,
		ProjectPath:        "/test",
		BackendName:        "test",
		SessionID:          sid,
		AgentID:            "test-agent",
		ChatRequest:        ai.ChatRequest{Prompt: "hello"},
		StreamingMessageID: msgID,
	}
	executor := NewSessionExecutor(ctx, cfg)

	// Tool starts (done=false) — records the start time
	executor.handleNonTerminalEvent(ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "Bash", ID: "tool-dur-1", Input: `{"command":"ls"}`, Done: false},
	})
	// 故意等待：要测的是工具耗时统计（duration），所以时间间隔就是被测对象。
	time.Sleep(30 * time.Millisecond)
	// Tool completes via tool_result — computes duration
	executor.handleNonTerminalEvent(ai.StreamEvent{
		Type: "tool_result",
		Tool: &ai.ToolCall{Name: "Bash", ID: "tool-dur-1", Output: "ok", Status: "success"},
	})

	// The accumulated block should carry the duration
	require.Len(t, executor.blocks, 1, "expected one accumulated block")
	block := executor.blocks[0]
	assert.True(t, block.Done)
	assert.GreaterOrEqual(t, block.DurationMs, 25, "block duration should reflect elapsed wall-clock time")

	// The persisted tool call record should carry the duration. Tool-call
	// upserts are batched into the flush window, so flush before reading.
	executor.flushStreamingMessage()
	record, err := GetToolCall("tool-dur-1", msgID)
	require.NoError(t, err)
	require.NotNil(t, record)
	assert.GreaterOrEqual(t, record.DurationMs, 25, "DB duration should reflect elapsed wall-clock time")
}

func TestSessionExecutor_TrackToolDuration_StartEventAlreadyDone(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	ctx := context.Background()
	cfg := RunConfig{
		Mode:               ModeInteractive,
		ProjectPath:        "/test",
		BackendName:        "test",
		SessionID:          sid,
		AgentID:            "test-agent",
		ChatRequest:        ai.ChatRequest{Prompt: "hello"},
		StreamingMessageID: msgID,
	}
	executor := NewSessionExecutor(ctx, cfg)

	// Backends that emit a single done tool_use without a start event:
	// duration stays 0 (unknown) rather than a garbage value.
	executor.handleNonTerminalEvent(ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "Read", ID: "tool-dur-2", Input: `{"file_path":"/a.go"}`, Done: true},
	})

	record, err := GetToolCall("tool-dur-2", msgID)
	require.NoError(t, err)
	require.NotNil(t, record)
	assert.Equal(t, 0, record.DurationMs)
}

func TestSessionExecutor_TrackToolDuration_InterimThenFinal(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	ctx := context.Background()
	cfg := RunConfig{
		Mode:               ModeInteractive,
		ProjectPath:        "/test",
		BackendName:        "test",
		SessionID:          sid,
		AgentID:            "test-agent",
		ChatRequest:        ai.ChatRequest{Prompt: "hello"},
		StreamingMessageID: msgID,
	}
	executor := NewSessionExecutor(ctx, cfg)

	// Claude-style flow: start → input complete (done=true, interim duration) → tool_result (final).
	executor.handleNonTerminalEvent(ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "Edit", ID: "tool-dur-3", Input: `{"file_path":"/a.go"}`, Done: false},
	})
	// 故意等待：同上，时间间隔就是被测的耗时。
	time.Sleep(10 * time.Millisecond)
	executor.handleNonTerminalEvent(ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "Edit", ID: "tool-dur-3", Input: `{"file_path":"/a.go"}`, Done: true},
	})
	// 故意等待：同上，时间间隔就是被测的耗时。
	time.Sleep(40 * time.Millisecond)
	executor.handleNonTerminalEvent(ai.StreamEvent{
		Type: "tool_result",
		Tool: &ai.ToolCall{Name: "Edit", ID: "tool-dur-3", Output: "done", Status: "success"},
	})

	// The final duration should cover the full span (start → tool_result), not just input streaming.
	require.Len(t, executor.blocks, 1)
	block := executor.blocks[0]
	assert.GreaterOrEqual(t, block.DurationMs, 40, "final duration should reflect full elapsed time")

	// Tool-call upserts are batched into the flush window, so flush before reading.
	executor.flushStreamingMessage()
	record, err := GetToolCall("tool-dur-3", msgID)
	require.NoError(t, err)
	require.NotNil(t, record)
	assert.GreaterOrEqual(t, record.DurationMs, 40, "DB duration should be the final value")
}

// --- UpsertToolCall and GetToolCall direct tests ---

func TestUpsertToolCall_InsertAndGet(t *testing.T) {
	setupExecutorDB(t)

	sid := "test-session-upsert"
	_, err := CreateSession("/test", "test", "Test", "test", sid, "default", "chat")
	require.NoError(t, err)

	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	// Insert
	err = UpsertToolCall(msgID, sid, "toolu_direct_1", "Read", json.RawMessage(`{"file_path":"/tmp/test.go"}`), "contents here", "success", "test.go", true, 0)
	require.NoError(t, err)

	// Get
	record, err := GetToolCall("toolu_direct_1", msgID)
	require.NoError(t, err)
	require.NotNil(t, record)
	assert.Equal(t, "Read", record.Name)
	assert.Equal(t, "contents here", record.Output)
	assert.Equal(t, "success", record.Status)
	assert.True(t, record.Done)
	assert.Equal(t, sid, record.SessionID)
}

func TestUpsertToolCall_UpdateExisting(t *testing.T) {
	setupExecutorDB(t)

	sid := "test-session-update"
	_, err := CreateSession("/test", "test", "Test", "test", sid, "default", "chat")
	require.NoError(t, err)

	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	// Insert
	err = UpsertToolCall(msgID, sid, "toolu_update_1", "Bash", json.RawMessage(`{"command":"ls"}`), "", "running", "", false, 0)
	require.NoError(t, err)

	// Update with output
	err = UpsertToolCall(msgID, sid, "toolu_update_1", "Bash", json.RawMessage(`{"command":"ls"}`), "file1.go\nfile2.go", "completed", "listing", true, 0)
	require.NoError(t, err)

	// Get updated record
	record, err := GetToolCall("toolu_update_1", msgID)
	require.NoError(t, err)
	require.NotNil(t, record)
	assert.Equal(t, "completed", record.Status)
	assert.Equal(t, "file1.go\nfile2.go", record.Output)
	assert.Equal(t, "listing", record.Summary)
	assert.True(t, record.Done)
}

func TestGetToolCall_NotFound(t *testing.T) {
	setupExecutorDB(t)

	record, err := GetToolCall("nonexistent", 99999)
	require.NoError(t, err)
	assert.Nil(t, record)
}

// A database failure must surface as an error, not as (nil, nil) — which a
// caller would read as "this tool call does not exist".
func TestGetToolCall_ClosedDBError(t *testing.T) {
	setupExecutorDB(t)

	closedDB, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	require.NoError(t, closedDB.Close())
	t.Cleanup(store.SetReadDBForTest(closedDB))

	record, err := GetToolCall("toolu_err", 1)
	assert.Error(t, err)
	assert.Nil(t, record)
}

func TestUpsertToolCall_EmptyOutputNotOverwritten(t *testing.T) {
	setupExecutorDB(t)

	sid := "test-session-output"
	_, err := CreateSession("/test", "test", "Test", "test", sid, "default", "chat")
	require.NoError(t, err)

	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	// Insert with output
	err = UpsertToolCall(msgID, sid, "toolu_output_1", "Read", json.RawMessage(`{}`), "existing output", "success", "", true, 0)
	require.NoError(t, err)

	// Update with empty output — should keep existing output
	err = UpsertToolCall(msgID, sid, "toolu_output_1", "Read", json.RawMessage(`{}`), "", "updated", "", true, 0)
	require.NoError(t, err)

	record, err := GetToolCall("toolu_output_1", msgID)
	require.NoError(t, err)
	require.NotNil(t, record)
	assert.Equal(t, "existing output", record.Output, "empty output should not overwrite existing output")
	assert.Equal(t, "updated", record.Status)
}

// --- SessionHasRealAssistantContent tests ---

func TestSessionHasRealAssistantContent_EmptyPlaceholder(t *testing.T) {
	setupExecutorDB(t)
	sid, err := CreateSession("/test", "claude", "test-real-content-empty", "", "", "claude", "chat")
	require.NoError(t, err)

	// Finalize an empty placeholder (cancelled stream, no AI content)
	emptyBlocks, _ := json.Marshal(map[string]any{
		"blocks":    []any{},
		"metadata":  nil,
		"cancelled": true,
	})
	_, err = AddChatMessage("/test", "claude", sid, "assistant", string(emptyBlocks), nil, false, "")
	require.NoError(t, err)

	assert.False(t, SessionHasRealAssistantContent(sid), "empty cancelled placeholder should not count as real content")
}

func TestSessionHasRealAssistantContent_WarningOnly(t *testing.T) {
	setupExecutorDB(t)
	sid, err := CreateSession("/test", "claude", "test-real-content-warning", "", "", "claude", "chat")
	require.NoError(t, err)

	// Finalize a warning-only placeholder (context cancelled)
	warningBlocks, _ := json.Marshal(map[string]any{
		"blocks": []any{
			map[string]any{"type": "warning", "text": "AI response cancelled", "reason": "context_cancel"},
		},
		"metadata":  nil,
		"cancelled": true,
	})
	_, err = AddChatMessage("/test", "claude", sid, "assistant", string(warningBlocks), nil, false, "")
	require.NoError(t, err)

	assert.False(t, SessionHasRealAssistantContent(sid), "warning-only placeholder should not count as real content")
}

func TestSessionHasRealAssistantContent_RealTextBlock(t *testing.T) {
	setupExecutorDB(t)
	sid, err := CreateSession("/test", "claude", "test-real-content-text", "", "", "claude", "chat")
	require.NoError(t, err)

	// Finalize a message with real content
	realBlocks, _ := json.Marshal(map[string]any{
		"blocks": []any{
			map[string]any{"type": "text", "text": "Hello, I can help you with that."},
		},
		"metadata": map[string]any{"session_id": "ext-123"},
	})
	_, err = AddChatMessage("/test", "claude", sid, "assistant", string(realBlocks), nil, false, "")
	require.NoError(t, err)

	assert.True(t, SessionHasRealAssistantContent(sid), "message with text block should count as real content")
}

func TestSessionHasRealAssistantContent_ToolUseBlock(t *testing.T) {
	setupExecutorDB(t)
	sid, err := CreateSession("/test", "claude", "test-real-content-tool", "", "", "claude", "chat")
	require.NoError(t, err)

	// Tool use block counts as real content even if there's no text
	toolBlocks, _ := json.Marshal(map[string]any{
		"blocks": []any{
			map[string]any{"type": "tool_use", "id": "tu-1", "name": "Read"},
			map[string]any{"type": "warning", "text": "AI response cancelled", "reason": "context_cancel"},
		},
		"cancelled": true,
	})
	_, err = AddChatMessage("/test", "claude", sid, "assistant", string(toolBlocks), nil, false, "")
	require.NoError(t, err)

	assert.True(t, SessionHasRealAssistantContent(sid), "message with tool_use block should count as real content")
}

func TestSessionHasRealAssistantContent_PlainTextError(t *testing.T) {
	setupExecutorDB(t)
	sid, err := CreateSession("/test", "claude", "test-real-content-err", "", "", "claude", "chat")
	require.NoError(t, err)

	// Error messages from handler are plain text (not JSON)
	_, err = AddChatMessage("/test", "claude", sid, "assistant", "Backend create failed: exit 1", nil, false, "")
	require.NoError(t, err)

	assert.False(t, SessionHasRealAssistantContent(sid), "plain text error message should not count as real content")
}

func TestSessionHasRealAssistantContent_NoAssistantMessages(t *testing.T) {
	setupExecutorDB(t)
	sid, err := CreateSession("/test", "claude", "test-real-content-none", "", "", "claude", "chat")
	require.NoError(t, err)

	// Only user message, no assistant messages
	_, err = AddChatMessage("/test", "claude", sid, "user", "hello", nil, false, "")
	require.NoError(t, err)

	assert.False(t, SessionHasRealAssistantContent(sid), "session without assistant messages should not have real content")
}

// --- drainAndPersistCancelledMetadata (abandoned-turn usage) ---

// The abandoned-turn path (scheduler cancel / CLI crash) never reaches Finalize,
// so this drain is the ONLY place a cancelled turn's usage can be read. It used
// to discard the events (`for range eventCh {}`), which left every cancelled
// scheduled task with an all-zero metadata row even though the agent had billed
// for the model calls it completed.
func TestDrainAndPersistCancelledMetadata_SavesUsage(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	ctx := context.Background()
	executor := NewSessionExecutor(ctx, RunConfig{
		Mode:               ModeInteractive,
		ProjectPath:        "/test",
		BackendName:        "test",
		SessionID:          sid,
		AgentID:            "test-agent",
		ChatRequest:        ai.ChatRequest{Prompt: "hello"},
		StreamingMessageID: msgID,
	})

	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{Type: "metadata", Meta: &ai.Metadata{
		InputTokens:  1200,
		OutputTokens: 340,
		TotalTokens:  1540,
		StopReason:   "cancelled",
	}}
	close(ch)

	executor.drainAndPersistCancelledMetadata(ch)

	var input, output, total int
	err = store.ReadDB().QueryRow(
		`SELECT input_tokens, output_tokens, total_tokens FROM chat_metadata WHERE message_id = ?`, msgID,
	).Scan(&input, &output, &total)
	require.NoError(t, err, "metadata row must exist after an abandoned turn")
	assert.Equal(t, 1200, input)
	assert.Equal(t, 340, output)
	assert.Equal(t, 1540, total)
}

// A cancelled turn writes the same session-level fields as one that finished.
// The drain path never ran injectSessionMetadata before, so its message detail
// modal showed mode / thinking effort / transport blank.
func TestDrainAndPersistCancelledMetadata_StampsSessionFields(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"builtin-test": {ID: "builtin-test", Name: "Builtin", Backend: "builtin", BuiltinBackend: true},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "builtin-test")
	msgID, err := AddChatMessage("/test", "builtin", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	executor := NewSessionExecutor(context.Background(), RunConfig{
		Mode:               ModeInteractive,
		ProjectPath:        "/test",
		BackendName:        "builtin",
		SessionID:          sid,
		AgentID:            "builtin-test",
		ChatRequest:        ai.ChatRequest{Prompt: "hello", Mode: model.ModeWrite, ThinkingEffort: "low"},
		StreamingMessageID: msgID,
	})

	ch := make(chan ai.StreamEvent, 1)
	ch <- ai.StreamEvent{Type: "metadata", Meta: &ai.Metadata{
		InputTokens: 10, OutputTokens: 5, StopReason: "cancelled",
	}}
	close(ch)

	executor.drainAndPersistCancelledMetadata(ch)

	var mode, effort, transport string
	require.NoError(t, store.ReadDB().QueryRow(
		`SELECT COALESCE(mode, ''), COALESCE(thinking_effort, ''), COALESCE(backend, '')
		   FROM chat_metadata WHERE message_id = ?`, msgID,
	).Scan(&mode, &effort, &transport))
	assert.Equal(t, model.ModeWrite, mode)
	assert.Equal(t, "low", effort)
}

func TestDrainAndPersistCancelledMetadata_StampsWallClock(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	ctx := context.Background()
	executor := NewSessionExecutor(ctx, RunConfig{
		Mode:               ModeInteractive,
		ProjectPath:        "/test",
		BackendName:        "test",
		SessionID:          sid,
		AgentID:            "test-agent",
		ChatRequest:        ai.ChatRequest{Prompt: "hello"},
		StreamingMessageID: msgID,
	})
	// The abandoned path never calls buildResult, so nothing else ever sets this.
	// Simulate a turn that has been running for 90 seconds.
	executor.wallStart = time.Now().Add(-90 * time.Second).UnixMilli()

	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{Type: "metadata", Meta: &ai.Metadata{
		InputTokens: 100,
		StopReason:  "cancelled",
	}}
	close(ch)

	executor.drainAndPersistCancelledMetadata(ch)

	var wallMs int64
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT wall_ms FROM chat_metadata WHERE message_id = ?", msgID,
	).Scan(&wallMs))
	// A cancelled turn still consumed real wall-clock time; recording 0 would
	// drop it from the runtime statistics entirely.
	assert.GreaterOrEqual(t, wallMs, int64(89_000), "cancelled turn must record its runtime")
}

// A runtime already stamped by buildResult must survive the drain: overwriting
// it with "now - wallStart" would only add the post-finalize drain time.
func TestDrainAndPersistCancelledMetadata_KeepsExistingWallClock(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	ctx := context.Background()
	executor := NewSessionExecutor(ctx, RunConfig{
		Mode:               ModeInteractive,
		ProjectPath:        "/test",
		BackendName:        "test",
		SessionID:          sid,
		AgentID:            "test-agent",
		ChatRequest:        ai.ChatRequest{Prompt: "hello"},
		StreamingMessageID: msgID,
	})
	executor.wallStart = time.Now().Add(-5 * time.Minute).UnixMilli()
	executor.responseMetadata = &ai.Metadata{WallMs: 1234}

	ch := make(chan ai.StreamEvent, 1)
	close(ch)

	executor.drainAndPersistCancelledMetadata(ch)

	var wallMs int64
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT wall_ms FROM chat_metadata WHERE message_id = ?", msgID,
	).Scan(&wallMs))
	assert.Equal(t, int64(1234), wallMs)
}

func TestDrainAndPersistCancelledMetadata_NoUsageWritesNothing(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	ctx := context.Background()
	executor := NewSessionExecutor(ctx, RunConfig{
		Mode:               ModeInteractive,
		ProjectPath:        "/test",
		BackendName:        "test",
		SessionID:          sid,
		AgentID:            "test-agent",
		ChatRequest:        ai.ChatRequest{Prompt: "hello"},
		StreamingMessageID: msgID,
	})

	// No metadata event at all (cancelled before the first model call).
	ch := make(chan ai.StreamEvent)
	close(ch)
	executor.drainAndPersistCancelledMetadata(ch)

	var count int
	err = store.ReadDB().QueryRow(
		`SELECT COUNT(*) FROM chat_metadata WHERE message_id = ?`, msgID,
	).Scan(&count)
	require.NoError(t, err)
	// An all-zero row would only inflate the message count in the stats panel.
	assert.Zero(t, count, "a turn with no usage must not write a metadata row")
}

// The abandoned-turn drain is only useful if the cancel path actually calls it.
// Driving abandonTurn end-to-end with a metadata event still sitting in the
// closed channel pins that wiring behaviorally: if the call site reverted to
// discarding the channel, no chat_metadata row would exist for the turn.
func TestAbandonTurn_DrainsMetadataInsteadOfDiscarding(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	msgID, err := AddChatMessage("/test", "test", sid, "assistant", `{"blocks":[]}`, nil, true, "")
	require.NoError(t, err)

	executor := NewSessionExecutor(context.Background(), RunConfig{
		Mode:               ModeScheduled,
		ProjectPath:        "/test",
		BackendName:        "test",
		SessionID:          sid,
		AgentID:            "test-agent",
		ChatRequest:        ai.ChatRequest{Prompt: "hello"},
		StreamingMessageID: msgID,
	})

	// The producer's final metadata event arrives after RunWithChannel exited.
	ch := make(chan ai.StreamEvent, 1)
	ch <- ai.StreamEvent{Type: "metadata", Meta: &ai.Metadata{
		InputTokens:  777,
		OutputTokens: 33,
		StopReason:   "cancelled",
	}}
	close(ch)

	abandonTurn(executor, ch, sid, cancelReasonUser, nil)

	var input, output int
	err = store.ReadDB().QueryRow(
		"SELECT input_tokens, output_tokens FROM chat_metadata WHERE message_id = ?", msgID,
	).Scan(&input, &output)
	require.NoError(t, err, "abandonTurn must persist the drained usage metadata")
	assert.Equal(t, 777, input)
	assert.Equal(t, 33, output)
}

// --- terminal reason: a turn ended by a stall watchdog ---

// buildExecutorForContentJSON sets up an executor on a live context, so the
// "cancelled"/"deadline" branches that key off e.ctx.Err() do not fire.
func buildExecutorForContentJSON(t *testing.T) *SessionExecutor {
	t.Helper()
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	t.Cleanup(func() { model.Agents = nil })

	sid := setupExecutorSession(t, "test-agent")
	cfg := RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	return NewSessionExecutor(context.Background(), cfg)
}

// TestSessionExecutor_BuildContentJSON_StallTerminalExplainsTheCutoff: a turn
// closed by the stall watchdog has content but no natural end. Without the
// warning block it persisted as a normal completion — the user's report was
// literally "the reply stopped mid-sentence and nothing said why".
func TestSessionExecutor_BuildContentJSON_StallTerminalExplainsTheCutoff(t *testing.T) {
	executor := buildExecutorForContentJSON(t)
	executor.receivedTerminal = true
	executor.terminalReason = ai.ReasonStalled

	blocks := []model.ContentBlock{{Type: "text", Text: "找"}}
	content, finalBlocks := executor.buildContentJSON(blocks, RunResult{ReceivedTerminal: true}, &ai.Metadata{})

	require.Len(t, finalBlocks, 2, "the warning block must be appended to the partial reply")
	warn := finalBlocks[1]
	assert.Equal(t, blockTypeWarning, warn.Type)
	assert.Equal(t, ai.ReasonStalled, warn.Reason)
	assert.NotEmpty(t, warn.Text)

	// ReasonStalled must classify as retryable, or the user gets a dead end
	// instead of the "continue" affordance.
	assert.Equal(t, ai.ReasonStalled, classifyTurnAbnormality("", true, false, finalBlocks))
	assert.True(t, shouldRetryTurn(ai.ReasonStalled), "a stalled turn must be resumable, unlike a budget timeout")

	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(content), &parsed))
	assert.Contains(t, parsed, "blocks")
}

// TestSessionExecutor_BuildContentJSON_BackgroundStoppedExplainsTheCutoff:
// an agent-stopped background reply must not claim the AI stopped making
// progress, and must not be retried like a watchdog stall.
func TestSessionExecutor_BuildContentJSON_BackgroundStoppedExplainsTheCutoff(t *testing.T) {
	executor := buildExecutorForContentJSON(t)
	executor.receivedTerminal = true
	executor.terminalReason = ai.ReasonBackgroundStopped

	blocks := []model.ContentBlock{{Type: "text", Text: "部分内容"}}
	_, finalBlocks := executor.buildContentJSON(blocks, RunResult{ReceivedTerminal: true}, &ai.Metadata{})

	require.Len(t, finalBlocks, 2, "the warning block must be appended to the partial reply")
	warn := finalBlocks[1]
	assert.Equal(t, blockTypeWarning, warn.Type)
	assert.Equal(t, ai.ReasonBackgroundStopped, warn.Reason)
	assert.Contains(t, warn.Text, "background")
	assert.NotContains(t, warn.Text, "stopped making progress")
	abnormal := classifyTurnAbnormality("", true, false, finalBlocks)
	assert.Equal(t, "", abnormal)
	assert.False(t, shouldRetryTurn(abnormal))
}

// TestSessionExecutor_BuildContentJSON_CleanFinishAddsNoWarning: the reason is
// empty on an ordinary turn, and no block may be invented for it.
func TestSessionExecutor_BuildContentJSON_CleanFinishAddsNoWarning(t *testing.T) {
	executor := buildExecutorForContentJSON(t)
	executor.receivedTerminal = true

	blocks := []model.ContentBlock{{Type: "text", Text: "all done"}}
	_, finalBlocks := executor.buildContentJSON(blocks, RunResult{ReceivedTerminal: true}, &ai.Metadata{})

	require.Len(t, finalBlocks, 1, "a clean finish must not gain a warning block")
	assert.Equal(t, "text", finalBlocks[0].Type)
	assert.Empty(t, classifyTurnAbnormality("", true, false, finalBlocks), "a clean turn is not abnormal")
}

// A turn that timed out (deadline exceeded) with partial blocks already
// accumulated must get a timeout warning appended; this covers the deadline
// branch of buildContentJSON deterministically (no wall-clock race).
func TestSessionExecutor_BuildContentJSON_WithBlocks_DeadlineExceeded(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	executor := NewSessionExecutor(ctx, RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	})

	blocks := []model.ContentBlock{{Type: "text", Text: "partial"}}
	content, finalBlocks := executor.buildContentJSON(blocks, RunResult{Blocks: blocks}, &ai.Metadata{})

	require.Len(t, finalBlocks, 2, "partial text + timeout warning")
	assert.Equal(t, "text", finalBlocks[0].Type)
	assert.Equal(t, blockTypeWarning, finalBlocks[1].Type)
	assert.Equal(t, ai.ReasonTimeout, finalBlocks[1].Reason)
	assert.Contains(t, content, "timed out")
}
