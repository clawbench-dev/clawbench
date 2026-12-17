package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/model"
)

// TestCompaction_NoticeLandsInTheBubble pins the fix for a /compact turn that
// ended with an empty assistant message.
//
// The notice used to travel as a timeline system row, which left the bubble
// with no content at all: the executor classified the turn as empty and
// stamped "AI returned no content" on it, and auto-continue then treated that
// as an abnormally ended turn and resumed the agent — which read the literal
// "/compact" text as its task and started working (observed: a user sent
// /compact and got 800 tool calls in reply).
//
// So the notice must arrive as ordinary content, and the turn must NOT come
// out empty.
func TestCompaction_NoticeLandsInTheBubble(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	e := NewSessionExecutor(context.Background(), RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "/compact"},
	})

	// The two events the built-in backend now emits for a compaction: the
	// internal signal (summary + boundary) and the notice as content.
	e.handleNonTerminalEvent(ai.StreamEvent{
		Type:    "compacted",
		Summary: "the earlier conversation was about X",
	})
	e.handleNonTerminalEvent(ai.StreamEvent{
		Type:    "content",
		Content: "为适应上下文窗口，早先的对话已压缩为摘要（折叠了 311 条消息；当前上下文约占 1%）。",
	})

	result := e.buildResult(true, time.Now())
	if result.Empty {
		t.Fatal("a /compact turn with a notice must not be classified as empty")
	}
	if len(result.Blocks) == 0 {
		t.Fatal("the bubble must carry the notice, got no blocks")
	}
	if result.Blocks[0].Type != "text" || !strings.Contains(result.Blocks[0].Text, "311") {
		t.Fatalf("the notice must be the bubble's text, got %+v", result.Blocks[0])
	}
}

// TestCompaction_NoSystemRowIsWritten pins the other half: the executor must
// not ALSO write a timeline system row for the compaction, or the user would
// see the same sentence twice (once as a centered row, once as the reply).
func TestCompaction_NoSystemRowIsWritten(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	e := NewSessionExecutor(context.Background(), RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "/compact"},
	})

	before := countSystemRows(t, sid)
	e.handleNonTerminalEvent(ai.StreamEvent{
		Type: "compacted",
		// Even if a caller still attaches a notice, the executor must ignore it:
		// the bubble carries it now, and a second copy would read as a duplicate.
		SystemMessage: &ai.SystemMessageData{Content: "MUST NOT BECOME A ROW"},
		Summary:       "s",
	})
	if got := countSystemRows(t, sid); got != before {
		t.Fatalf("a compaction must not write a system row, went from %d to %d", before, got)
	}
}

// countSystemRows counts the role='system' rows a session currently has.
func countSystemRows(t *testing.T, sessionID string) int {
	t.Helper()
	msgs, err := GetMessagesBySessionID(sessionID)
	if err != nil {
		t.Fatalf("read messages: %v", err)
	}
	n := 0
	for _, m := range msgs {
		if m.Role == "system" {
			n++
		}
	}
	return n
}

// TestCompaction_NoticeSurvivesAsContentJSON pins that the notice is what the
// persisted content JSON actually holds — the reload path reads this, not the
// live blocks.
func TestCompaction_NoticeSurvivesAsContentJSON(t *testing.T) {
	setupExecutorDB(t)
	model.Agents = map[string]*model.Agent{
		"test-agent": {ID: "test-agent", Name: "Test", Backend: "test"},
	}
	defer func() { model.Agents = nil }()

	sid := setupExecutorSession(t, "test-agent")
	e := NewSessionExecutor(context.Background(), RunConfig{
		Mode:        ModeInteractive,
		ProjectPath: "/test",
		BackendName: "test",
		SessionID:   sid,
		AgentID:     "test-agent",
		ChatRequest: ai.ChatRequest{Prompt: "/compact"},
	})
	e.handleNonTerminalEvent(ai.StreamEvent{Type: "content", Content: "compacted notice"})

	content, _ := e.buildContentJSON(e.blocks, RunResult{ReceivedTerminal: true}, nil)
	var parsed struct {
		Blocks []model.ContentBlock `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(content), &parsed); err != nil {
		t.Fatalf("content must be valid JSON: %v", err)
	}
	if len(parsed.Blocks) != 1 || parsed.Blocks[0].Text != "compacted notice" {
		t.Fatalf("the persisted content must carry the notice, got %+v", parsed.Blocks)
	}
}
