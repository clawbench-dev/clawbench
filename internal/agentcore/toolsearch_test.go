package agentcore

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"clawbench/internal/agentcore/llm"
	"clawbench/internal/agentcore/tools"
)

// fakeDeferredTool is a caller-supplied tool that opts into deferred
// declaration (what every MCP tool does).
type fakeDeferredTool struct {
	name string
}

func (t *fakeDeferredTool) Name() string         { return t.name }
func (t *fakeDeferredTool) Snippet() string      { return "an MCP tool" }
func (t *fakeDeferredTool) Guidelines() []string { return nil }
func (t *fakeDeferredTool) Deferred() bool       { return true }
func (t *fakeDeferredTool) Spec() tools.Spec {
	return tools.Spec{
		Name:        t.name,
		Description: "updates a todo item",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id": map[string]any{"type": "number"},
			},
			"required": []any{"id"},
		},
	}
}
func (t *fakeDeferredTool) Run(env tools.Env, args json.RawMessage) tools.Result {
	return tools.Result{Text: "updated"}
}

// TestDeferredToolsAreListedButNotDeclared pins the core of the mechanism: a
// deferred tool appears in the prompt's tool list, is NOT declared to the
// model, and tool_search is declared instead.
func TestDeferredToolsAreListedButNotDeclared(t *testing.T) {
	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{textRound("ok")}}
	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:     client,
		Prompt:     "hi",
		WorkDir:    t.TempDir(),
		ExtraTools: []tools.Tool{&fakeDeferredTool{name: "mcp__todo__update_todo"}},
	}))
	if terminal.Kind != EventDone {
		t.Fatalf("expected a completed run, got %v", terminal.Kind)
	}

	req := client.request(0)
	names := toolNames(req.Tools)
	if contains(names, "mcp__todo__update_todo") {
		t.Fatalf("a deferred tool must not be declared up front, got %v", names)
	}
	if !contains(names, toolSearchName) {
		t.Fatalf("tool_search must be declared when deferred tools exist, got %v", names)
	}
	if !strings.Contains(req.System, "- mcp__todo__update_todo: an MCP tool (call tool_search to load its parameters)") {
		t.Fatalf("an unloaded deferred tool must be listed with the search hint, got:\n%s", req.System)
	}
	if !strings.Contains(req.System, "<rules>") || !strings.Contains(req.System, "call tool_search with a keyword") {
		t.Fatalf("the rules section must point at tool_search, got:\n%s", req.System)
	}
}

// TestToolSearchLoadsDeclarationForNextRound pins the two-step: tool_search
// returns the schema and the tool is declared from the next round on.
func TestToolSearchLoadsDeclarationForNextRound(t *testing.T) {
	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		toolRound("s1", toolSearchName, `{"query":"todo"}`),
		textRound("done"),
	}}
	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:     client,
		Prompt:     "update todo 5",
		WorkDir:    t.TempDir(),
		ExtraTools: []tools.Tool{&fakeDeferredTool{name: "mcp__todo__update_todo"}},
	}))
	if terminal.Kind != EventDone {
		t.Fatalf("expected a completed run, got %v", terminal.Kind)
	}

	if client.roundCount() < 2 {
		t.Fatalf("expected a second round after tool_search, got %d", client.roundCount())
	}
	second := client.request(1)
	if !contains(toolNames(second.Tools), "mcp__todo__update_todo") {
		t.Fatalf("the loaded tool must be declared from the next round, got %v", toolNames(second.Tools))
	}
	// The tool_search result must carry the schema so the model can call it.
	found := false
	for _, msg := range second.Messages {
		for _, part := range msg.Parts {
			if part.ToolResult == nil {
				continue
			}
			for _, out := range part.ToolResult.Parts {
				if strings.Contains(out.Text, "updates a todo item") && strings.Contains(out.Text, `"id"`) {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatalf("tool_search result must include the description and schema, got %+v", second.Messages)
	}
}

// TestNoDeferredToolsNoToolSearch keeps tool_search out of the list when no
// deferred tool exists — a session with only built-in tools pays nothing.
func TestNoDeferredToolsNoToolSearch(t *testing.T) {
	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{textRound("ok")}}
	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:     client,
		Prompt:     "hi",
		WorkDir:    t.TempDir(),
		ExtraTools: []tools.Tool{&fakeExtraTool{name: "mcp__demo__echo"}},
	}))
	if terminal.Kind != EventDone {
		t.Fatalf("expected a completed run, got %v", terminal.Kind)
	}
	if contains(toolNames(client.request(0).Tools), toolSearchName) {
		t.Fatalf("tool_search must not be declared without deferred tools")
	}
}

// TestToolSearchEmptyQueryListsAll pins the browse mode: no query lists the
// loadable tools without loading any.
func TestToolSearchEmptyQueryListsAll(t *testing.T) {
	r := &runner{
		toolList:       []tools.Tool{&fakeDeferredTool{name: "mcp__todo__update_todo"}, &fakeDeferredTool{name: "mcp__kb__search"}},
		loadedDeferred: map[string]bool{},
	}
	ts := &toolSearchTool{r: r}
	res := ts.Run(tools.Env{}, json.RawMessage(`{}`))
	if res.IsError {
		t.Fatalf("empty query must not be an error: %s", res.Text)
	}
	if !strings.Contains(res.Text, "mcp__todo__update_todo") || !strings.Contains(res.Text, "mcp__kb__search") {
		t.Fatalf("empty query must list every loadable tool, got:\n%s", res.Text)
	}
	if len(r.loadedDeferred) != 0 {
		t.Fatalf("listing must not load anything, got %v", r.loadedDeferred)
	}
}

// TestToolSearchNoMatchSaysSo pins the miss path: the model is told what it
// could have searched for instead of getting an empty success.
func TestToolSearchNoMatchSaysSo(t *testing.T) {
	r := &runner{
		toolList:       []tools.Tool{&fakeDeferredTool{name: "mcp__todo__update_todo"}},
		loadedDeferred: map[string]bool{},
	}
	ts := &toolSearchTool{r: r}
	res := ts.Run(tools.Env{}, json.RawMessage(`{"query":"nonexistent"}`))
	if res.IsError {
		t.Fatalf("a miss is a normal answer, not an error: %s", res.Text)
	}
	if !strings.Contains(res.Text, "mcp__todo__update_todo") {
		t.Fatalf("a miss must name the loadable tools, got:\n%s", res.Text)
	}
	if len(r.loadedDeferred) != 0 {
		t.Fatalf("a miss must not load anything")
	}
}

// TestDeferredLoadedPersistsAcrossTurns pins the conversation-level memory:
// a tool loaded in one turn is declared on the next turn of the same session
// without searching again.
func TestDeferredLoadedPersistsAcrossTurns(t *testing.T) {
	store := NewDeferredStore()
	extra := []tools.Tool{&fakeDeferredTool{name: "mcp__todo__update_todo"}}

	// Turn 1: search loads the tool.
	first := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		toolRound("s1", toolSearchName, `{"query":"todo"}`),
		textRound("done"),
	}}
	collect(t, Run(context.Background(), Spec{
		Client:             first,
		Prompt:             "turn one",
		WorkDir:            t.TempDir(),
		ClawbenchSessionID: "sess-1",
		DeferredMemory:     store,
		ExtraTools:         extra,
	}))

	// Turn 2: a fresh runner, same session — no search needed.
	second := &scriptedClient{rounds: []func(llm.Request) []llm.Event{textRound("done")}}
	collect(t, Run(context.Background(), Spec{
		Client:             second,
		Prompt:             "turn two",
		WorkDir:            t.TempDir(),
		ClawbenchSessionID: "sess-1",
		DeferredMemory:     store,
		ExtraTools:         extra,
	}))
	if !contains(toolNames(second.request(0).Tools), "mcp__todo__update_todo") {
		t.Fatalf("a tool loaded in an earlier turn must stay declared, got %v", toolNames(second.request(0).Tools))
	}

	// Another session must not inherit it.
	other := &scriptedClient{rounds: []func(llm.Request) []llm.Event{textRound("done")}}
	collect(t, Run(context.Background(), Spec{
		Client:             other,
		Prompt:             "other session",
		WorkDir:            t.TempDir(),
		ClawbenchSessionID: "sess-2",
		DeferredMemory:     store,
		ExtraTools:         extra,
	}))
	if contains(toolNames(other.request(0).Tools), "mcp__todo__update_todo") {
		t.Fatalf("the loaded set must be per conversation")
	}
}

// TestUnloadedDeferredToolCallIsRefused pins the guard: calling a deferred tool
// whose declaration was never loaded is refused with a pointer to tool_search
// (the model has never seen its parameters).
func TestUnloadedDeferredToolCallIsRefused(t *testing.T) {
	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		toolRound("c1", "mcp__todo__update_todo", `{"id":5}`),
		textRound("done"),
	}}
	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:     client,
		Prompt:     "update todo 5",
		WorkDir:    t.TempDir(),
		ExtraTools: []tools.Tool{&fakeDeferredTool{name: "mcp__todo__update_todo"}},
	}))
	if terminal.Kind != EventDone {
		t.Fatalf("expected a completed run, got %v", terminal.Kind)
	}
	second := client.request(1)
	found := false
	for _, msg := range second.Messages {
		for _, part := range msg.Parts {
			if part.ToolResult == nil {
				continue
			}
			for _, out := range part.ToolResult.Parts {
				if strings.Contains(out.Text, "not loaded yet") && strings.Contains(out.Text, "tool_search") {
					found = true
				}
				if strings.Contains(out.Text, "updated") {
					t.Fatalf("an unloaded deferred tool must not run, got %q", out.Text)
				}
			}
		}
	}
	if !found {
		t.Fatalf("the refusal must tell the model to call tool_search first, got %+v", second.Messages)
	}
}

// TestMatchDeferredToolsScoresAndCaps pins the documented rule: name hits beat
// description hits, ties break on the name, and the result is capped.
func TestMatchDeferredToolsScoresAndCaps(t *testing.T) {
	cands := make([]tools.Tool, 0, 20)
	for i := 0; i < 15; i++ {
		cands = append(cands, &fakeDeferredTool{name: "mcp__todo__tool" + string(rune('a'+i))})
	}
	// A description-only hit: its name has nothing to do with "todo", but the
	// description does.
	cands = append(cands, &fakeDeferredTool{name: "mcp__kb__search"})
	// fakeDeferredTool's Spec description says "updates a todo item", so the
	// kb tool matches "todo" on description only (score 1).

	got := matchDeferredTools(cands, "todo", 12)
	if len(got) != 12 {
		t.Fatalf("expected the result to be capped at 12, got %d", len(got))
	}
	for _, tl := range got {
		if tl.Name() == "mcp__kb__search" {
			t.Fatalf("a description-only hit must not outrank name hits, got %v", got)
		}
	}
	// Name matches are sorted by name among equal scores.
	if got[0].Name() != "mcp__todo__toola" || got[1].Name() != "mcp__todo__toolb" {
		t.Fatalf("ties must break on the name, got %s, %s", got[0].Name(), got[1].Name())
	}
}

// TestLoadedDeferredToolLosesTheSearchHint pins the prompt side: once a tool
// is loaded, its <tools> line must not tell the model to search for it again.
func TestLoadedDeferredToolLosesTheSearchHint(t *testing.T) {
	store := NewDeferredStore()
	store.MarkDeferredLoaded("sess-x", "mcp__todo__update_todo")
	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{textRound("ok")}}
	collect(t, Run(context.Background(), Spec{
		Client:             client,
		Prompt:             "hi",
		WorkDir:            t.TempDir(),
		ClawbenchSessionID: "sess-x",
		DeferredMemory:     store,
		ExtraTools:         []tools.Tool{&fakeDeferredTool{name: "mcp__todo__update_todo"}},
	}))
	sys := client.request(0).System
	if !strings.Contains(sys, "- mcp__todo__update_todo: an MCP tool\n") {
		t.Fatalf("a loaded tool must be listed without the search hint, got:\n%s", sys)
	}
	if strings.Contains(sys, "mcp__todo__update_todo: an MCP tool (call tool_search") {
		t.Fatalf("a loaded tool must not carry the search hint, got:\n%s", sys)
	}
}

// TestDeferredLoadUpdatesMeasuredTokens pins the size gate: after a search adds
// declarations, the provider's measurement anchor must grow by the delta so
// the compaction gate sees the bigger prompt.
func TestDeferredLoadUpdatesMeasuredTokens(t *testing.T) {
	r := &runner{
		toolList:       []tools.Tool{&fakeDeferredTool{name: "mcp__todo__update_todo"}},
		loadedDeferred: map[string]bool{},
		measured:       1000,
		measuredAt:     0,
	}
	r.toolSpecsTokens = 0
	r.measured = 1000
	r.markDeferredLoaded("mcp__todo__update_todo")
	r.refreshToolSpecsTokens()
	if r.toolSpecsTokens == 0 {
		t.Fatalf("loading a tool must add its declaration cost")
	}
	if r.measured != 1000+r.toolSpecsTokens {
		t.Fatalf("measured must grow by the declaration delta, got %d (delta %d)", r.measured, r.toolSpecsTokens)
	}
}

// TestDeferredStoreForget pins the session cleanup hook.
func TestDeferredStoreForget(t *testing.T) {
	s := NewDeferredStore()
	s.MarkDeferredLoaded("a", "mcp__x__y")
	if len(s.LoadedDeferred("a")) != 1 {
		t.Fatalf("expected one loaded tool")
	}
	s.Forget("a")
	if len(s.LoadedDeferred("a")) != 0 {
		t.Fatalf("Forget must drop the session's record")
	}
}

// TestToolSearchRebuildsSystemPrompt pins the loop-top rebuild: after a search
// loads a tool, the NEXT round's system prompt no longer tells the model to
// search for it (while the first round still did).
func TestToolSearchRebuildsSystemPrompt(t *testing.T) {
	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		toolRound("s1", toolSearchName, `{"query":"todo"}`),
		textRound("done"),
	}}
	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:     client,
		Prompt:     "update todo 5",
		WorkDir:    t.TempDir(),
		ExtraTools: []tools.Tool{&fakeDeferredTool{name: "mcp__todo__update_todo"}},
	}))
	if terminal.Kind != EventDone {
		t.Fatalf("expected a completed run, got %v", terminal.Kind)
	}
	first := client.request(0).System
	second := client.request(1).System
	if !strings.Contains(first, "- mcp__todo__update_todo: an MCP tool (call tool_search to load its parameters)") {
		t.Fatalf("round 1 must carry the search hint, got:\n%s", first)
	}
	if strings.Contains(second, "mcp__todo__update_todo: an MCP tool (call tool_search") {
		t.Fatalf("round 2 must drop the search hint after loading, got:\n%s", second)
	}
	if !strings.Contains(second, "- mcp__todo__update_todo: an MCP tool\n") {
		t.Fatalf("round 2 must still list the tool (without the hint), got:\n%s", second)
	}
}
