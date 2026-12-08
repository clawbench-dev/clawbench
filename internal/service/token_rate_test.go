package service

import (
	"context"
	"testing"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/model"

	"github.com/stretchr/testify/require"
)

// The generation-span accounting is what makes the reported speed honest:
// tool execution and waiting time must never end up in the denominator, while
// the time spent generating tool ARGUMENTS must stay in it (their tokens are
// in the numerator). Synthetic timestamps keep this test deterministic — a
// sleep-based version would assert machine load, not behavior.
func TestSessionExecutor_TrackGenerationSpan(t *testing.T) {
	e := &SessionExecutor{}
	t0 := time.Unix(1_700_000_000, 0)

	// Talk for 100ms, then hand over to a tool.
	e.trackGenerationSpan(ai.StreamEvent{Type: "content", Content: "hello"}, t0)
	e.trackGenerationSpan(ai.StreamEvent{Type: "content", Content: " world"}, t0.Add(50*time.Millisecond))
	e.trackGenerationSpan(ai.StreamEvent{Type: eventTypeToolUse, Tool: &ai.ToolCall{ID: "tool-1"}}, t0.Add(100*time.Millisecond))
	// The tool starting does NOT close the span: the model may have spent the
	// stretch up to this very event writing the tool's arguments.
	require.Zero(t, e.genMs)
	require.False(t, e.genSpanStart.IsZero())

	// The tool then runs for 800ms. None of it may count: the burst is closed
	// at the tool's START (100ms), not at the result.
	e.trackGenerationSpan(ai.StreamEvent{Type: eventTypeToolResult, Tool: &ai.ToolCall{ID: "tool-1"}}, t0.Add(900*time.Millisecond))
	require.Equal(t, int64(100), e.genMs)

	// Second burst, closed by the turn ending (not by a tool).
	e.trackGenerationSpan(ai.StreamEvent{Type: "thinking", Content: "hmm"}, t0.Add(time.Second))
	e.closeGenerationSpan(t0.Add(1150 * time.Millisecond))
	require.Equal(t, int64(250), e.genMs)

	// Idempotent: a second close must not add anything.
	e.closeGenerationSpan(t0.Add(2 * time.Second))
	require.Equal(t, int64(250), e.genMs)
}

// The regression this accounting exists for, driven through the REAL event
// loop (not trackGenerationSpan directly): the model writes a tool call, the
// tool runs, the model resumes. Tool execution must stay out of GenMs.
//
// Deterministic by construction: the stream pauses until the test releases it,
// and the assertion is taken while the executor is STILL blocked inside the
// tool window. If tool execution were charged to the model, GenMs at that
// instant would already be growing; if it is excluded, GenMs cannot exceed the
// microseconds the two text events cost. No sleep, no dependence on machine
// speed.
func TestSessionExecutor_RunWithChannel_ToolExecutionStaysOutOfDenominator(t *testing.T) {
	ch := make(chan ai.StreamEvent, 8)
	cfg := RunConfig{
		Mode:        ModeScheduled,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   "sess-gen-span-tool",
		AgentID:     "test",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(context.Background(), cfg)
	// midTool is closed once the executor has consumed the tool_use event and
	// is parked waiting for the next one; release lets the stream continue.
	midTool := make(chan struct{})
	release := make(chan struct{})
	go func() {
		ch <- ai.StreamEvent{Type: "content", Content: "let me look"}
		ch <- ai.StreamEvent{Type: eventTypeToolUse, Tool: &ai.ToolCall{ID: "t1", Name: "bash", Done: true}}
		close(midTool)
		<-release
		ch <- ai.StreamEvent{Type: eventTypeToolResult, Tool: &ai.ToolCall{ID: "t1", Name: "bash", Done: true}}
		ch <- ai.StreamEvent{Type: "content", Content: "done"}
		ch <- ai.StreamEvent{Type: "done"}
		close(ch)
	}()

	// Snapshot GenMs at the moment the stream is parked inside the tool window.
	sampled := make(chan int64, 1)
	go func() {
		<-midTool
		executor.mu.Lock()
		gen := executor.genMs
		executor.mu.Unlock()
		sampled <- gen
		close(release)
	}()

	result := executor.RunWithChannel(ch)
	require.NotNil(t, result.Metadata)
	require.Equal(t, int64(0), <-sampled,
		"a span still open while the tool runs means tool execution is being charged to the model")
	require.Less(t, result.Metadata.GenMs, 1000,
		"the whole turn's text costs microseconds; GenMs near a second means the tool window leaked in (genMs=%d)",
		result.Metadata.GenMs)
}

// Same accounting for the backends that never emit tool_result: the first
// delta after the call is the only evidence the tool finished, and it must
// close the burst at the call's start rather than at its own arrival.
func TestSessionExecutor_TrackGenerationSpan_ResumeWithoutToolResult(t *testing.T) {
	e := &SessionExecutor{}
	t0 := time.Unix(1_700_000_000, 0)

	e.trackGenerationSpan(ai.StreamEvent{Type: "content", Content: "let me look"}, t0)
	// The model writes the call over the next 9s; the tool then runs for 30s
	// with no result event at all.
	e.trackGenerationSpan(ai.StreamEvent{Type: eventTypeToolUse, Tool: &ai.ToolCall{ID: "t1", Done: true}}, t0.Add(10*time.Second))
	// The model resumes: the burst closes at the call's start (10s), so the
	// 30s the tool occupied is excluded while the 9s of argument-writing stays.
	e.trackGenerationSpan(ai.StreamEvent{Type: "content", Content: "done"}, t0.Add(40*time.Second))
	e.closeGenerationSpan(t0.Add(41 * time.Second))

	require.Equal(t, int64(11_000), e.genMs,
		"10s of model output (1s prose + 9s arguments) plus 1s after the resume; the 30s tool run excluded")
}

// An empty delta must not open a span: agents emit empty chunks to mark block
// boundaries, and counting them would attribute pure waiting to the model.
func TestSessionExecutor_TrackGenerationSpan_IgnoresEmptyDeltas(t *testing.T) {
	e := &SessionExecutor{}
	t0 := time.Unix(1_700_000_000, 0)
	e.trackGenerationSpan(ai.StreamEvent{Type: "content", Content: ""}, t0)
	e.trackGenerationSpan(ai.StreamEvent{Type: "thinking", Content: ""}, t0.Add(time.Second))
	require.True(t, e.genSpanStart.IsZero(), "empty deltas must not open a generation span")
	require.Zero(t, e.genMs)
}

func TestSessionExecutor_ResetGenerationSpans(t *testing.T) {
	e := &SessionExecutor{genMs: 900}
	e.trackGenerationSpan(ai.StreamEvent{Type: "content", Content: "x"}, time.Now())
	e.resetGenerationSpans()
	require.Zero(t, e.genMs)
	require.True(t, e.genSpanStart.IsZero())
}

// Wiring: a real event loop must open/close spans on the raw stream. Only the
// lower bound is asserted (a busy machine can only make the window longer).
func TestSessionExecutor_RunWithChannel_MeasuresGenerationWindow(t *testing.T) {
	ch := make(chan ai.StreamEvent, 4)
	cfg := RunConfig{
		Mode:        ModeScheduled,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   "sess-gen-span",
		AgentID:     "test",
		ChatRequest: ai.ChatRequest{Prompt: "hello"},
	}
	executor := NewSessionExecutor(context.Background(), cfg)
	go func() {
		ch <- ai.StreamEvent{Type: "content", Content: "hello"}
		time.Sleep(40 * time.Millisecond)
		ch <- ai.StreamEvent{Type: "content", Content: " world"}
		ch <- ai.StreamEvent{Type: "done"}
		close(ch)
	}()

	result := executor.RunWithChannel(ch)
	require.NotNil(t, result.Metadata)
	require.Greater(t, result.Metadata.GenMs, 0, "a streamed reply must have a measured generation window")
}

// A turn that only ran tools (no streamed text) has no denominator at all.
func TestSessionExecutor_RunWithChannel_ToolOnlyTurnHasNoGenerationWindow(t *testing.T) {
	result := runExecutorWithEvents(t, []ai.StreamEvent{
		{Type: eventTypeToolUse, Tool: &ai.ToolCall{ID: "tool-1", Name: "bash", Done: true}},
		{Type: eventTypeToolResult, Tool: &ai.ToolCall{ID: "tool-1", Name: "bash", Done: true}},
		{Type: "done"},
	}, ModeScheduled)

	require.NotNil(t, result.Metadata)
	require.Zero(t, result.Metadata.GenMs)
}

// Finalize must publish the speed in the message metadata (read by the single
// chat popup) and on the session row (read by the settings drawer, which is the
// only path that works for a group member — its own row has no chat_history).
func TestSessionExecutor_Finalize_PersistsTokenRate(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	streamMsgID := GetStreamingMessageID(sid)
	executor := NewSessionExecutor(context.Background(), RunConfig{
		Mode:               ModeInteractive,
		ProjectPath:        "/test",
		BackendName:        "test",
		SessionID:          sid,
		AgentID:            "test-agent",
		ChatRequest:        ai.ChatRequest{Prompt: "hello"},
		StreamingMessageID: streamMsgID,
	})
	executor.blocks = []model.ContentBlock{{Type: "text", Text: "ok"}}

	finalized := executor.Finalize(RunResult{
		ReceivedTerminal: true,
		Metadata:         &ai.Metadata{OutputTokens: 100, GenMs: 2000},
	}, nil)

	require.InDelta(t, 50, finalized.Metadata.TokensPerSecond, 0.001)
	stat := GetSessionTokenRate(sid)
	require.NotNil(t, stat)
	require.InDelta(t, 50, stat.TokensPerSecond, 0.001)
	require.Equal(t, 2000, stat.GenMs)
}

// An unmeasurable turn clears the previous value: the UI labels the row as the
// LATEST reply's speed, so keeping an older number would be a lie.
func TestPersistSessionTokenRate_ClearsWhenUnmeasurable(t *testing.T) {
	setupExecutorDB(t)
	sid := setupExecutorSession(t, "test-agent")

	PersistSessionTokenRate(sid, &ai.Metadata{TokensPerSecond: 12.5, GenMs: 4000})
	stat := GetSessionTokenRate(sid)
	require.NotNil(t, stat)
	require.InDelta(t, 12.5, stat.TokensPerSecond, 0.001)

	PersistSessionTokenRate(sid, &ai.Metadata{})
	require.Nil(t, GetSessionTokenRate(sid), "the latest turn had no measurable speed, so the row must disappear")
}

func TestGetSessionTokenRate_UnknownSession(t *testing.T) {
	setupExecutorDB(t)
	require.Nil(t, GetSessionTokenRate("does-not-exist"))
	require.Nil(t, GetSessionTokenRate(""))
}
