package ai

import (
	"strings"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAccumulateBlock_Content(t *testing.T) {
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: "Hello"})
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: " world"})
	assert.Len(t, blocks, 1)
	assert.Equal(t, "Hello world", blocks[0].Text)
}

func TestAccumulateBlock_Thinking(t *testing.T) {
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "Think"})
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: " more"})
	assert.Len(t, blocks, 1)
	assert.Equal(t, "Think more", blocks[0].Text)
}

func TestAccumulateBlock_ThinkingMintsStableID(t *testing.T) {
	// The block's identity is minted when it OPENS and reported to the caller, so
	// the executor can put it on the very event that opens the block. Every later
	// delta of the same block reports the same id, which is what
	// lets the WS coalescer tell two consecutive blocks apart.
	blocks := []model.ContentBlock{}

	id1 := AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "first"})
	require.NotEmpty(t, id1, "a thinking block must get an identity when it opens")
	require.Len(t, blocks, 1, "the opening delta appends a block")
	assert.Equal(t, id1, blocks[0].ThinkID, "the id must be stored on the block")
	assert.True(t, strings.HasPrefix(id1, "th_"), "id format, got %q", id1)

	id2 := AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: " second"})
	assert.Equal(t, id1, id2, "every delta of one block reports the same id")
	assert.Len(t, blocks, 1)
	assert.Equal(t, "first second", blocks[0].Text)

	// A tool_use separates blocks: the next thinking delta opens a NEW block and
	// must get a DIFFERENT id, or the two would merge under one key.
	AccumulateBlock(&blocks, StreamEvent{Type: "tool_use", Tool: &ToolCall{Name: "Read", ID: "t1"}})
	id3 := AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "third"})
	assert.NotEqual(t, id1, id3, "a new block must not reuse the previous block's id")
	assert.Len(t, blocks, 3)
}

// TestAccumulateBlock_NotFoundFlagReachesBlock pins that the not-found fact
// survives accumulation, on BOTH paths: the opening frame creates the block and
// the closing frame updates an existing one. A flag lost here is a flag the
// cleanup can never act on, and the failed call reappears in the transcript.
func TestAccumulateBlock_NotFoundFlagReachesBlock(t *testing.T) {
	// Path 1: the completion opens the block (no start frame seen).
	var blocks []model.ContentBlock
	AccumulateBlock(&blocks, StreamEvent{Type: "tool_use", Tool: &ToolCall{
		Name: "AskUserQuestion", ID: "t1", Status: "error", Done: true, NotFoundThisRun: true,
	}})
	require.Len(t, blocks, 1)
	assert.True(t, blocks[0].NotFoundThisRun)

	// Path 2: the completion updates a block the start frame already opened.
	var updated []model.ContentBlock
	AccumulateBlock(&updated, StreamEvent{Type: "tool_use", Tool: &ToolCall{Name: "AskUserQuestion", ID: "t2"}})
	assert.False(t, updated[0].NotFoundThisRun)
	AccumulateBlock(&updated, StreamEvent{Type: "tool_use", Tool: &ToolCall{
		Name: "AskUserQuestion", ID: "t2", Status: "error", Done: true, NotFoundThisRun: true,
	}})
	require.Len(t, updated, 1)
	assert.True(t, updated[0].NotFoundThisRun)
}

func TestAccumulateBlock_NonThinkingEventsReportNoID(t *testing.T) {
	// Only thinking carries an identity; everything else must leave the event's
	// ThinkID empty so it is not stamped onto unrelated frames.
	blocks := []model.ContentBlock{}

	id := AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: "text"})
	assert.Empty(t, id)

	id = AccumulateBlock(&blocks, StreamEvent{Type: "thinking_done"})
	assert.Empty(t, id)

	id = AccumulateBlock(&blocks, StreamEvent{Type: "tool_use", Tool: &ToolCall{Name: "Read", ID: "t1"}})
	assert.Empty(t, id)
}

func TestAccumulateBlock_EmptyContentDeltaIgnored(t *testing.T) {
	// An empty content delta must not open a text block. `Text` is serialized
	// with `omitempty`, so such a block lands in the DB with no `text` key at
	// all; the frontend then calls `text.length` on undefined and the whole
	// message fails to render (blank bubble). Reproduces message 65835, where
	// 63 text-less blocks were persisted across 12 messages.
	var blocks []model.ContentBlock
	AccumulateBlock(&blocks, StreamEvent{Type: "tool_use", Tool: &ToolCall{Name: "Bash", ID: "t1", Done: true}})
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: ""})
	require.Len(t, blocks, 1, "an empty content delta must not open a block")
	assert.Equal(t, "tool_use", blocks[0].Type)

	// A real delta afterwards still creates the text block normally.
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: "real"})
	require.Len(t, blocks, 2)
	assert.Equal(t, "real", blocks[1].Text)

	// An empty delta must not disturb an existing block either.
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: ""})
	require.Len(t, blocks, 2)
	assert.Equal(t, "real", blocks[1].Text)
}

func TestAccumulateBlock_EmptyThinkingDeltaDoesNotMintID(t *testing.T) {
	// An empty delta must not open a block (it would render as an empty spinner),
	// so it must not mint an identity either — a stray id would key a block that
	// has no content behind it.
	blocks := []model.ContentBlock{}
	id := AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: ""})
	assert.Empty(t, id)
	assert.Empty(t, blocks)
}

func TestAccumulateBlock_ToolUseStart(t *testing.T) {
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Read", ID: "t1", Input: `{"file_path":"/a.go"}`, Done: false},
	})
	assert.Len(t, blocks, 1)
	assert.Equal(t, "tool_use", blocks[0].Type)
	assert.Equal(t, "Read", blocks[0].Name)
	assert.Equal(t, "t1", blocks[0].ID)
	assert.False(t, blocks[0].Done)
	assert.Equal(t, "/a.go", blocks[0].Input["file_path"])
}

// TestAccumulateBlock_QueuedClearedWhenCallStarts pins the queued flag's
// lifecycle: announced → queued, started → not queued. Only raising it would
// leave a running call's card claiming it is still waiting.
func TestAccumulateBlock_QueuedClearedWhenCallStarts(t *testing.T) {
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Input: `{"command":"make"}`, Done: false, Queued: true},
	})
	assert.Len(t, blocks, 1)
	assert.True(t, blocks[0].Queued, "the announced call must be marked queued")

	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Input: `{"command":"make"}`, Done: false},
	})
	assert.Len(t, blocks, 1)
	assert.False(t, blocks[0].Queued, "the frame that starts the call must clear the flag")
}

func TestAccumulateBlock_ToolUseDone(t *testing.T) {
	blocks := []model.ContentBlock{}
	// Start event
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Read", ID: "t1", Input: `{"file_path":"/a.go"}`, Done: false},
	})
	// Done event (same ID, updates existing block)
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Read", ID: "t1", Input: `{"file_path":"/a.go"}`, Done: true},
	})
	assert.Len(t, blocks, 1)
	assert.True(t, blocks[0].Done)
}

func TestAccumulateBlock_ToolUseWithOutput(t *testing.T) {
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t2", Input: `{"command":"ls"}`, Done: true, Output: "file1.go\nfile2.go", Status: "success"},
	})
	assert.Len(t, blocks, 1)
	assert.Equal(t, "file1.go\nfile2.go", blocks[0].Output)
	assert.Equal(t, "success", blocks[0].Status)
}

func TestAccumulateBlock_ToolUseOutputUpdate(t *testing.T) {
	blocks := []model.ContentBlock{}
	// Start without output
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t2", Input: `{"command":"ls"}`, Done: false},
	})
	// Done event adds output/status
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t2", Done: true, Output: "output text", Status: "success"},
	})
	assert.Len(t, blocks, 1)
	assert.Equal(t, "output text", blocks[0].Output)
	assert.Equal(t, "success", blocks[0].Status)
}

func TestAccumulateBlock_ToolResultUpdatesExisting(t *testing.T) {
	blocks := []model.ContentBlock{}
	// First: tool_use without output
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Read", ID: "t3", Input: `{"file_path":"/a.go"}`, Done: true},
	})
	assert.Equal(t, "", blocks[0].Output)
	assert.Equal(t, "", blocks[0].Status)

	// Then: tool_result event fills in output/status
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_result",
		Tool: &ToolCall{ID: "t3", Output: "file contents here", Status: "success"},
	})
	assert.Len(t, blocks, 1) // No new block added
	assert.Equal(t, "file contents here", blocks[0].Output)
	assert.Equal(t, "success", blocks[0].Status)
}

func TestAccumulateBlock_ToolResultError(t *testing.T) {
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t4", Input: `{"command":"bad-cmd"}`, Done: true},
	})
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_result",
		Tool: &ToolCall{ID: "t4", Output: "command not found", Status: "error"},
	})
	assert.Equal(t, "command not found", blocks[0].Output)
	assert.Equal(t, "error", blocks[0].Status)
}

func TestAccumulateBlock_ToolResultNoMatch(t *testing.T) {
	blocks := []model.ContentBlock{}
	// tool_result for an ID that doesn't match any existing block — silently ignored
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_result",
		Tool: &ToolCall{ID: "nonexistent", Output: "output", Status: "success"},
	})
	assert.Len(t, blocks, 0)
}

func TestAccumulateBlock_ToolResultNilTool(t *testing.T) {
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "tool_result", Tool: nil})
	assert.Len(t, blocks, 0)
}

func TestAccumulateBlock_ToolUseNilTool(t *testing.T) {
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "tool_use", Tool: nil})
	assert.Len(t, blocks, 0)
}

func TestAccumulateBlock_Warning(t *testing.T) {
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "warning", Content: "slow response", Reason: "timeout"})
	assert.Len(t, blocks, 1)
	assert.Equal(t, "warning", blocks[0].Type)
	assert.Equal(t, "slow response", blocks[0].Text)
	assert.Equal(t, "timeout", blocks[0].Reason)
}

func TestAccumulateBlock_ContentAfterToolUse(t *testing.T) {
	// text after tool_use should NOT merge with text before tool_use
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: "before"})
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Read", ID: "t5", Input: `{}`, Done: true},
	})
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: "after"})
	assert.Len(t, blocks, 3)
	assert.Equal(t, "before", blocks[0].Text)
	assert.Equal(t, "tool_use", blocks[1].Type)
	assert.Equal(t, "after", blocks[2].Text)
}

func TestAccumulateBlock_MultipleToolResults(t *testing.T) {
	// Multiple tool_use blocks + tool_result events that match by ID
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "tool_use", Tool: &ToolCall{Name: "Read", ID: "t1", Input: `{}`, Done: true}})
	AccumulateBlock(&blocks, StreamEvent{Type: "tool_use", Tool: &ToolCall{Name: "Bash", ID: "t2", Input: `{}`, Done: true}})

	// tool_result for t2 arrives (out of order)
	AccumulateBlock(&blocks, StreamEvent{Type: "tool_result", Tool: &ToolCall{ID: "t2", Output: "bash output", Status: "success"}})
	// tool_result for t1
	AccumulateBlock(&blocks, StreamEvent{Type: "tool_result", Tool: &ToolCall{ID: "t1", Output: "read output", Status: "success"}})

	assert.Len(t, blocks, 2)
	assert.Equal(t, "read output", blocks[0].Output)
	assert.Equal(t, "success", blocks[0].Status)
	assert.Equal(t, "bash output", blocks[1].Output)
	assert.Equal(t, "success", blocks[1].Status)
}

func TestAccumulateBlock_ToolResultOverwritesEmptyOutput(t *testing.T) {
	// tool_use with empty output → tool_result fills it in
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Grep", ID: "t6", Input: `{"pattern":"TODO"}`, Done: true, Output: "", Status: ""},
	})
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_result",
		Tool: &ToolCall{ID: "t6", Output: "main.go:42: TODO fix this", Status: "success"},
	})
	assert.Equal(t, "main.go:42: TODO fix this", blocks[0].Output)
	assert.Equal(t, "success", blocks[0].Status)
}

func TestAccumulateBlock_ErrorEvent(t *testing.T) {
	// "error" event type creates a warning ContentBlock with Error and Reason
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "error", Error: "connection lost", Reason: "disconnect"})
	assert.Len(t, blocks, 1)
	assert.Equal(t, "warning", blocks[0].Type, "error event should produce a warning block")
	assert.Equal(t, "connection lost", blocks[0].Text)
	assert.Equal(t, "disconnect", blocks[0].Reason)
}

func TestAccumulateBlock_ToolUseMalformedJSON(t *testing.T) {
	// Malformed JSON input should result in an empty map, not a crash
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t7", Input: `{invalid json`, Done: true},
	})
	assert.Len(t, blocks, 1)
	assert.Equal(t, "tool_use", blocks[0].Type)
	assert.NotNil(t, blocks[0].Input, "input should be non-nil even with malformed JSON")
	assert.Empty(t, blocks[0].Input, "malformed JSON should produce empty input map")
}

func TestAccumulateBlock_ACPToolCallFlow(t *testing.T) {
	// Simulate the ACP tool_call flow observed in message 8858:
	// 1. tool_call: rawInput={}, title="task", status=pending → tool_use with empty input
	// 2. tool_call_update: rawInput={"description":"..."}, status="" → tool_use with input
	// 3. tool_call_update: rawInput=None, status="" → tool_use with empty input (no overwrite)
	// 4. tool_call_update: rawInput=None, status=completed → tool_result with output
	blocks := []model.ContentBlock{}

	// Step 1: Initial tool_call with empty input
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Agent", ID: "call_1", Input: `{}`, Done: false},
	})
	assert.Len(t, blocks, 1)
	assert.Equal(t, "Agent", blocks[0].Name)
	assert.Empty(t, blocks[0].Input, "initial input should be empty")
	assert.False(t, blocks[0].Done)

	// Step 2: tool_call_update with description/prompt (status="" or in_progress)
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Agent", ID: "call_1", Input: `{"description":"Explore project structure","prompt":"Explore the codebase"}`, Done: false},
	})
	assert.Len(t, blocks, 1, "should still be 1 block after update")
	assert.Equal(t, "Explore project structure", blocks[0].Input["description"], "input should be updated from tool_call_update")
	assert.Equal(t, "Explore the codebase", blocks[0].Input["prompt"], "prompt should be in input")

	// Step 3: tool_call_update with empty input (RawInput=None) — should NOT overwrite
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{ID: "call_1", Done: false},
	})
	assert.Len(t, blocks, 1, "should still be 1 block after empty update")
	assert.Equal(t, "Explore project structure", blocks[0].Input["description"], "input should persist after empty update")

	// Step 4: tool_result (completed) — should update output but keep input
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_result",
		Tool: &ToolCall{ID: "call_1", Output: "result text", Status: "success"},
	})
	assert.Len(t, blocks, 1, "should still be 1 block after tool_result")
	assert.Equal(t, "Explore project structure", blocks[0].Input["description"], "input should persist after tool_result")
	assert.Equal(t, "result text", blocks[0].Output)
	assert.Equal(t, "success", blocks[0].Status)
	assert.True(t, blocks[0].Done)
}

func TestAccumulateBlock_ToolResultPreservesInput(t *testing.T) {
	// When tool_result event carries input, AccumulateBlock should merge it
	// into the existing block (especially when the existing block has empty input)
	blocks := []model.ContentBlock{}

	// Step 1: tool_use with empty input (initial ACP tool_call)
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Input: `{}`, Done: false},
	})
	assert.Empty(t, blocks[0].Input)

	// Step 2: tool_result with output AND input
	// This happens when ACP tool_call_update status=completed carries rawInput
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_result",
		Tool: &ToolCall{ID: "t1", Input: `{"command":"ls -la"}`, Output: "file1.go\nfile2.go", Status: "success"},
	})
	assert.Len(t, blocks, 1)
	assert.Equal(t, "ls -la", blocks[0].Input["command"], "tool_result should merge input when existing is empty")
	assert.Equal(t, "file1.go\nfile2.go", blocks[0].Output)
	assert.Equal(t, "success", blocks[0].Status)
	assert.True(t, blocks[0].Done)
}

func TestAccumulateBlock_ThinkingAndContentInterleaved(t *testing.T) {
	// Thinking and content without tool_use boundaries should coalesce correctly
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "think1"})
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: "text1"})
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "think2"})
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: "text2"})

	// Without tool_use boundaries, same-type blocks coalesce:
	// thinking: "think1" then coalesce "think2" into first thinking block
	// content: "text1" then coalesce "text2" into first content block
	// But they interleave, so: thinking block, content block, and
	// the second thinking should coalesce into the first thinking block,
	// and second content into first content block.
	assert.Len(t, blocks, 2, "should have thinking and content blocks")
	assert.Equal(t, "thinking", blocks[0].Type)
	assert.Equal(t, "think1think2", blocks[0].Text, "thinking deltas should coalesce across content blocks")
	assert.Equal(t, "text", blocks[1].Type)
	assert.Equal(t, "text1text2", blocks[1].Text, "content deltas should coalesce across thinking blocks")
}

func TestAccumulateBlock_ThinkingDone(t *testing.T) {
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "hmm"})
	assert.False(t, blocks[0].Done, "thinking block should not be done initially")

	AccumulateBlock(&blocks, StreamEvent{Type: "thinking_done"})
	assert.True(t, blocks[0].Done, "thinking_done should mark the block as done")
	assert.Equal(t, "hmm", blocks[0].Text, "thinking_done should not alter text")
}

func TestAccumulateBlock_ThinkingDoneMarksLastOnly(t *testing.T) {
	// If multiple thinking blocks exist (separated by tool_use), thinking_done
	// only marks the last one. The FIRST block is already closed by the tool
	// call in between (a tool call ends the reasoning that led to it — see
	// TestAccumulateBlock_ToolUseClosesOpenThinking).
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "first"})
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Read", ID: "t1", Input: `{}`, Done: true},
	})
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "second"})
	assert.True(t, blocks[0].Done, "the tool call closed the first block")
	assert.False(t, blocks[2].Done, "the second block is still open before thinking_done")

	AccumulateBlock(&blocks, StreamEvent{Type: "thinking_done"})
	assert.True(t, blocks[0].Done, "first thinking block stays done")
	assert.True(t, blocks[2].Done, "last thinking block should be marked done")
}

// TestAccumulateBlock_ToolUseClosesOpenThinking pins the fix for the reported
// "好多深度思考卡在那里不加载": a thinking block was only closed by a text chunk
// (or a think-tool completion), so the most common agentic pattern —
// think, then call a tool, with no prose in between — left every block
// done=false until Finalize. The frontend renders done=false on a streaming
// message as a perpetual "输出中" spinner with an empty body, and the
// rate-limited flush persists it as `in_progress:true`, which a reload then
// adopts as still-streaming. Measured on one real team turn: 105 of 1098
// thinking blocks stuck open, EVERY one of them immediately followed by a
// tool_use of the same parent.
func TestAccumulateBlock_ToolUseClosesOpenThinking(t *testing.T) {
	var blocks []model.ContentBlock
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "reason"})
	require.Len(t, blocks, 1)
	assert.False(t, blocks[0].Done, "thinking block starts open")

	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Input: `{}`},
	})
	assert.True(t, blocks[0].Done, "the tool call must close the reasoning that led to it")
}

// TestAccumulateBlock_ToolUseClosesOnlyItsOwnParent: with concurrent sub-agents
// interleaving on the wire, agent A's tool call must not close agent B's open
// thinking block — B's live output would then sit behind a "done" chip.
func TestAccumulateBlock_ToolUseClosesOnlyItsOwnParent(t *testing.T) {
	var blocks []model.ContentBlock
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "A reasoning", ParentToolCallID: "A"})
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "B reasoning", ParentToolCallID: "B"})

	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Input: `{}`, ParentToolCallID: "A"},
	})

	require.Len(t, blocks, 3)
	assert.True(t, blocks[0].Done, "A called a tool — A's block closes")
	assert.False(t, blocks[1].Done, "B is still thinking — its block must stay open")
}

// TestAccumulateBlock_ToolUseClosesEveryOpenBlockOfTheParent: a turn that ran
// before this rule existed accumulated many open blocks for one parent (105 in
// one real turn). The next tool call must close ALL of them, not just the
// newest — otherwise the stale ones stay "输出中" until Finalize.
func TestAccumulateBlock_ToolUseClosesEveryOpenBlockOfTheParent(t *testing.T) {
	var blocks []model.ContentBlock
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "a", ParentToolCallID: "A"})
	AccumulateBlock(&blocks, StreamEvent{Type: "tool_use", Tool: &ToolCall{Name: "Read", ID: "t0", Input: `{}`, ParentToolCallID: "A"}})
	// Simulate the legacy stuck state: an earlier block left open.
	blocks[0].Done = false
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "b", ParentToolCallID: "A"})

	AccumulateBlock(&blocks, StreamEvent{Type: "tool_use", Tool: &ToolCall{Name: "Read", ID: "t1", Input: `{}`, ParentToolCallID: "A"}})

	require.Len(t, blocks, 4)
	assert.True(t, blocks[0].Done, "the stale block must be healed by the next tool call")
	assert.True(t, blocks[2].Done, "the block that led to this tool call must close")
}

func TestHasOpenThinking(t *testing.T) {
	var blocks []model.ContentBlock
	assert.False(t, HasOpenThinking(blocks, ""), "no blocks, nothing open")

	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "x", ParentToolCallID: "A"})
	assert.True(t, HasOpenThinking(blocks, "A"))
	assert.False(t, HasOpenThinking(blocks, "B"), "another parent has no block here")

	AccumulateBlock(&blocks, StreamEvent{Type: "thinking_done", ParentToolCallID: "A"})
	assert.False(t, HasOpenThinking(blocks, "A"), "closed by thinking_done")
}

func TestAccumulateBlock_ThinkingDoneNoThinkingBlock(t *testing.T) {
	// thinking_done with no thinking blocks should be a no-op
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking_done"})
	assert.Len(t, blocks, 0)
}

// TestAccumulateBlock_ThinkingDoneIsParentScoped pins the fix for the reported
// "headless thinking block stuck on 输出中": an unfiltered thinking_done marked
// whichever thinking block happened to be last, so with concurrent sub-agents
// agent A's completion closed agent B's block (B interleaved a delta after A's
// last one) while A's own stayed done=false.
func TestAccumulateBlock_ThinkingDoneIsParentScoped(t *testing.T) {
	var blocks []model.ContentBlock
	think := func(parent, txt string) {
		AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: txt, ParentToolCallID: parent})
	}
	// A starts, B interleaves, A emits one more delta, then A finishes. The
	// LAST thinking block belongs to B, so an unfiltered done would close B.
	think("A", "A reasoning")
	think("B", "B reasoning")
	think("A", " more A reasoning")
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking_done", ParentToolCallID: "A"})

	require.Len(t, blocks, 2)
	assert.Equal(t, "A", blocks[0].ParentToolCallID)
	assert.True(t, blocks[0].Done, "A emitted thinking_done — its own block must close")
	assert.Equal(t, "B", blocks[1].ParentToolCallID)
	assert.False(t, blocks[1].Done, "B never finished — its block must stay open")
}

// TestAccumulateBlock_ThinkingDoneMarksOwnMostRecent pins the two behaviors that
// together fix the reported "headless thinking block stuck on 输出中": a parent's
// deltas coalesce into ONE block, and thinking_done closes THAT block rather than
// whichever block happens to be last (a foreign agent's interleaved one).
func TestAccumulateBlock_ThinkingDoneMarksOwnMostRecent(t *testing.T) {
	var blocks []model.ContentBlock
	think := func(parent, txt string) {
		AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: txt, ParentToolCallID: parent})
	}
	think("A", "A first")
	think("B", "B interleaved")
	think("A", "A second")
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking_done", ParentToolCallID: "A"})

	require.Len(t, blocks, 2, "each agent's deltas coalesce into one block")
	assert.Equal(t, "A firstA second", blocks[0].Text, "A's deltas must coalesce into one block")
	assert.True(t, blocks[0].Done, "A emitted thinking_done — its block must close")
	assert.Equal(t, "B interleaved", blocks[1].Text)
	assert.False(t, blocks[1].Done, "B never finished — the unfiltered scan would have closed this one")
}

// TestAccumulateBlock_WhitespaceOnlyDeltaDoesNotOpenBlock covers the
// empty-chip defect: models emit lone space tokens between reasoning runs, and a
// space arriving right after a tool call (where there is nothing to merge into)
// used to open a thinking block whose entire content was that space. It
// rendered as an expandable 「深度思考」chip with nothing inside.
func TestAccumulateBlock_WhitespaceOnlyDeltaDoesNotOpenBlock(t *testing.T) {
	var blocks []model.ContentBlock
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "real reasoning", ParentToolCallID: "A"})
	AccumulateBlock(&blocks, StreamEvent{Type: "tool_use", Tool: &ToolCall{Name: "Bash", ID: "t1", ParentToolCallID: "A"}})

	// A lone space after the tool call: nothing to merge into, so this is the
	// exact shape that used to mint a block.
	id := AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: " ", ParentToolCallID: "A"})
	assert.Empty(t, id, "a whitespace-only delta must not mint an identity")
	assert.Len(t, blocks, 2, "it must not open a block either")
	assert.Equal(t, "tool_use", blocks[1].Type)

	// Other whitespace shapes behave the same.
	for _, ws := range []string{"  ", "\n", "\t", " \n\t "} {
		AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: ws, ParentToolCallID: "A"})
		assert.Len(t, blocks, 2, "whitespace %q must not open a block", ws)
	}

	// A real delta afterwards still opens one normally.
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "next", ParentToolCallID: "A"})
	require.Len(t, blocks, 3)
	assert.Equal(t, "next", blocks[2].Text)
}

// TestAccumulateBlock_WhitespaceStillAppendsToOpenBlock is the other half of the
// rule: a space BETWEEN two words must not be dropped, or the words glue
// together ("letme" instead of "let me"). Only OPENING a block is refused.
func TestAccumulateBlock_WhitespaceStillAppendsToOpenBlock(t *testing.T) {
	var blocks []model.ContentBlock
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "let", ParentToolCallID: "A"})
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: " ", ParentToolCallID: "A"})
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "me", ParentToolCallID: "A"})

	require.Len(t, blocks, 1)
	assert.Equal(t, "let me", blocks[0].Text, "the separating space must survive")
}

// TestAccumulateBlock_EmptyThinkingDeltaIgnored covers the other empty-spinner
// source: an empty thinking delta must not create a text-less block.
func TestAccumulateBlock_EmptyThinkingDeltaIgnored(t *testing.T) {
	var blocks []model.ContentBlock
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "", ParentToolCallID: "A"})
	assert.Empty(t, blocks, "an empty thinking delta must not open a block")

	// A real delta afterwards still creates the block normally.
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "real", ParentToolCallID: "A"})
	require.Len(t, blocks, 1)
	assert.Equal(t, "real", blocks[0].Text)
}

// TestMarkAllThinkingDone covers the terminal-path sweep: a turn ending on
// reasoning never receives thinking_done, so its last block would persist as
// done=false and render as a spinner.
func TestMarkAllThinkingDone(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "thinking", Text: "open", Done: false},
		{Type: "tool_use", ID: "t1", Done: true},
		{Type: "thinking", Text: "also open", Done: false},
		{Type: "text", Text: "reply"},
	}
	got := MarkAllThinkingDone(blocks)
	for _, b := range got {
		if b.Type == "thinking" {
			assert.True(t, b.Done, "every thinking block must be closed on a terminal path")
		}
	}
	// Non-thinking blocks are untouched.
	assert.Equal(t, "tool_use", got[1].Type)
	assert.Equal(t, "reply", got[3].Text)
}

func TestCloseUnfinishedTools(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "tool_use", ID: "t-running", Name: "Bash", Done: false},
		{Type: "tool_use", ID: "t-done", Name: "Read", Done: true, Status: "success"},
		{Type: "tool_use", ID: "t-perm", Name: "PermissionApproval", Done: false},
		{Type: "text", Text: "reply"},
	}

	CloseUnfinishedTools(blocks)

	// The still-running tool is the only one closed, and it is closed as
	// interrupted — never as a success nobody observed.
	assert.True(t, blocks[0].Done, "an in-flight tool cannot survive a terminal path")
	assert.Equal(t, ToolStatusInterrupted, blocks[0].Status)
	// A finished tool keeps its verdict.
	assert.True(t, blocks[1].Done)
	assert.Equal(t, "success", blocks[1].Status)
	// PermissionApproval is left open on purpose: its card renders "approved"
	// from done, and a cancelled turn approved nothing (same rule as the
	// frontend's cleanup paths).
	assert.False(t, blocks[2].Done, "a pending permission must not look approved")
	assert.Equal(t, "reply", blocks[3].Text)
}

func TestAccumulateBlock_ToolCallUpdateMergeInput(t *testing.T) {
	// When tool_call_update carries partial input, existing fields are preserved
	// and new fields are added/overwritten
	blocks := []model.ContentBlock{}

	// Initial tool_call with command
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Input: `{"command":"ls"}`, Done: false},
	})
	assert.Equal(t, "ls", blocks[0].Input["command"])

	// Update with description only — command should be preserved
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Input: `{"description":"list files"}`, Done: false},
	})
	assert.Len(t, blocks, 1)
	assert.Equal(t, "ls", blocks[0].Input["command"], "existing command field should be preserved on merge")
	assert.Equal(t, "list files", blocks[0].Input["description"], "new description field should be added")
}

func TestAccumulateBlock_ToolCallUpdateOverwritesField(t *testing.T) {
	// When tool_call_update provides a field that already exists, the update wins
	blocks := []model.ContentBlock{}

	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Edit", ID: "t1", Input: `{"file_path":"/old.go","old_string":"foo"}`, Done: false},
	})

	// Update with same key — new value overwrites
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Edit", ID: "t1", Input: `{"old_string":"bar","new_string":"baz"}`, Done: false},
	})
	assert.Len(t, blocks, 1)
	assert.Equal(t, "/old.go", blocks[0].Input["file_path"], "unrelated field should be preserved")
	assert.Equal(t, "bar", blocks[0].Input["old_string"], "old_string should be overwritten by update")
	assert.Equal(t, "baz", blocks[0].Input["new_string"], "new_string should be added")
}

func TestAccumulateBlock_ToolCallUpdateNameUpdate(t *testing.T) {
	// ACP agents may send name in tool_call_update events
	blocks := []model.ContentBlock{}

	// Initial call without name
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{ID: "t1", Input: `{"command":"ls"}`, Done: false},
	})
	assert.Equal(t, "", blocks[0].Name, "initial name should be empty")

	// Update provides name
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Done: false},
	})
	assert.Equal(t, "Bash", blocks[0].Name, "name should be updated from tool_call_update")
}

func TestAccumulateBlock_ToolCallUpdateEmptyNamePreservesExisting(t *testing.T) {
	// tool_call_update with empty name should not clear existing name
	blocks := []model.ContentBlock{}

	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Input: `{}`, Done: false},
	})

	// Update without name (Name="")
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{ID: "t1", Done: true},
	})
	assert.Equal(t, "Bash", blocks[0].Name, "name should be preserved when update has empty name")
}

func TestAccumulateBlock_ToolResultNameUpdate(t *testing.T) {
	// tool_result events can also update name
	blocks := []model.ContentBlock{}

	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{ID: "t1", Input: `{}`, Done: false},
	})

	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_result",
		Tool: &ToolCall{Name: "Read", ID: "t1", Output: "contents", Status: "success"},
	})
	assert.Equal(t, "Read", blocks[0].Name, "name should be updated from tool_result")
}

func TestAccumulateBlock_ToolResultEmptyNamePreservesExisting(t *testing.T) {
	// tool_result with empty name should not clear existing name
	blocks := []model.ContentBlock{}

	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Input: `{}`, Done: false},
	})

	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_result",
		Tool: &ToolCall{ID: "t1", Output: "output", Status: "success"},
	})
	assert.Equal(t, "Bash", blocks[0].Name, "name should be preserved when tool_result has empty name")
}

func TestAccumulateBlock_ToolResultReplacesInput(t *testing.T) {
	// tool_result with input replaces (does not merge) the existing input
	blocks := []model.ContentBlock{}

	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Input: `{"command":"ls"}`, Done: false},
	})

	// tool_result carries different input — replaces entirely
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_result",
		Tool: &ToolCall{ID: "t1", Input: `{"description":"list files"}`, Output: "output", Status: "success"},
	})
	assert.Equal(t, "list files", blocks[0].Input["description"], "input should be replaced by tool_result input")
	assert.Nil(t, blocks[0].Input["command"], "old command key should be gone after tool_result replace")
}

func TestAccumulateBlock_ThinkingAfterToolUseCreatesNewBlock(t *testing.T) {
	// Thinking after tool_use should NOT merge with thinking before tool_use
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "before"})
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Read", ID: "t1", Input: `{}`, Done: true},
	})
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "after"})

	assert.Len(t, blocks, 3)
	assert.Equal(t, "thinking", blocks[0].Type)
	assert.Equal(t, "before", blocks[0].Text)
	assert.Equal(t, "tool_use", blocks[1].Type)
	assert.Equal(t, "thinking", blocks[2].Type)
	assert.Equal(t, "after", blocks[2].Text)
}

func TestAccumulateBlock_TextAndThinkingWithToolUseBoundary(t *testing.T) {
	// Complex interleaving: text + thinking + tool_use + text + thinking
	// Text after tool_use creates new block; thinking after tool_use creates new block
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: "text1"})
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "think1"})
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Input: `{}`, Done: true},
	})
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: "text2"})
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "think2"})

	// Expected: text1, think1, tool_use, text2, think2
	assert.Len(t, blocks, 5)
	assert.Equal(t, "text1", blocks[0].Text)
	assert.Equal(t, "think1", blocks[1].Text)
	assert.Equal(t, "tool_use", blocks[2].Type)
	assert.Equal(t, "text2", blocks[3].Text)
	assert.Equal(t, "think2", blocks[4].Text)
}

func TestAccumulateBlock_ToolUseEmptyInputString(t *testing.T) {
	// tool_use with empty Input string should still create a valid input map
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Input: "", Done: false},
	})
	assert.Len(t, blocks, 1)
	assert.NotNil(t, blocks[0].Input, "input should be non-nil even with empty input string")
	assert.Empty(t, blocks[0].Input, "empty input string should produce empty input map")
}

func TestAccumulateBlock_MultipleToolUseDifferentIDs(t *testing.T) {
	// Multiple tool_use events with different IDs create separate blocks
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Read", ID: "t1", Input: `{"file_path":"/a.go"}`, Done: true},
	})
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Edit", ID: "t2", Input: `{"file_path":"/a.go","old_string":"x"}`, Done: true},
	})
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t3", Input: `{"command":"go test"}`, Done: true},
	})

	assert.Len(t, blocks, 3)
	assert.Equal(t, "t1", blocks[0].ID)
	assert.Equal(t, "t2", blocks[1].ID)
	assert.Equal(t, "t3", blocks[2].ID)
}

func TestAccumulateBlock_ToolUseStatusUpdate(t *testing.T) {
	// Status is updated via tool_call_update
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Input: `{}`, Done: false, Status: "pending"},
	})
	assert.Equal(t, "pending", blocks[0].Status)

	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{ID: "t1", Done: false, Status: "in_progress"},
	})
	assert.Equal(t, "in_progress", blocks[0].Status)
}

func TestAccumulateBlock_ToolUseOutputUpdatePreservesExisting(t *testing.T) {
	// tool_use update with empty output should not clear existing output
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Input: `{}`, Done: false, Output: "partial output"},
	})

	// Update without output (Output="")
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{ID: "t1", Done: true},
	})
	assert.Equal(t, "partial output", blocks[0].Output, "existing output should be preserved when update has empty output")
}

func TestAccumulateBlock_ContentOnEmptyBlocks(t *testing.T) {
	// Content event on empty blocks list creates a new text block
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: "first"})
	assert.Len(t, blocks, 1)
	assert.Equal(t, "text", blocks[0].Type)
	assert.Equal(t, "first", blocks[0].Text)
}

func TestAccumulateBlock_ThinkingOnEmptyBlocks(t *testing.T) {
	// Thinking event on empty blocks list creates a new thinking block
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "hmm"})
	assert.Len(t, blocks, 1)
	assert.Equal(t, "thinking", blocks[0].Type)
	assert.Equal(t, "hmm", blocks[0].Text)
}

func TestAccumulateBlock_UnknownEventType(t *testing.T) {
	// Unknown event type should be a no-op
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "metadata"})
	AccumulateBlock(&blocks, StreamEvent{Type: "done"})
	AccumulateBlock(&blocks, StreamEvent{Type: "unknown_type"})
	assert.Len(t, blocks, 0)
}

func TestAccumulateBlock_ToolUseSlimFields(t *testing.T) {
	// Verify that AccumulateBlock populates Summary, DisplayName, FilePath
	// on tool_use blocks from the merged input.
	t.Run("ReadPopulatesSummaryAndFilePath", func(t *testing.T) {
		blocks := []model.ContentBlock{}
		AccumulateBlock(&blocks, StreamEvent{
			Type: "tool_use",
			Tool: &ToolCall{Name: "Read", ID: "t1", Input: `{"file_path":"/src/main.go"}`, Done: true},
		})
		assert.Equal(t, "src/main.go", blocks[0].Summary, "summary should keep the last two path segments")
		assert.Equal(t, "/src/main.go", blocks[0].FilePath, "file_path should be extracted")
	})

	t.Run("AgentPopulatesDisplayName", func(t *testing.T) {
		blocks := []model.ContentBlock{}
		AccumulateBlock(&blocks, StreamEvent{
			Type: "tool_use",
			Tool: &ToolCall{Name: "Agent", ID: "t2", Input: `{"subagent_type":"Explore","prompt":"find files"}`, Done: true},
		})
		assert.Equal(t, "Explore", blocks[0].DisplayName, "display_name should be subagent_type")
		assert.Equal(t, "find files", blocks[0].Summary, "summary should be prompt for Agent tools")
	})

	t.Run("BashPopulatesSummaryFromCommand", func(t *testing.T) {
		blocks := []model.ContentBlock{}
		AccumulateBlock(&blocks, StreamEvent{
			Type: "tool_use",
			Tool: &ToolCall{Name: "Bash", ID: "t3", Input: `{"command":"go test ./..."}`, Done: true},
		})
		assert.Equal(t, "go test ./...", blocks[0].Summary, "summary should be command")
	})

	t.Run("MergeUpdateRefreshesSummary", func(t *testing.T) {
		blocks := []model.ContentBlock{}
		AccumulateBlock(&blocks, StreamEvent{
			Type: "tool_use",
			Tool: &ToolCall{Name: "Agent", ID: "t4", Input: `{}`, Done: false},
		})
		assert.Empty(t, blocks[0].Summary, "summary should be empty with no input fields")

		AccumulateBlock(&blocks, StreamEvent{
			Type: "tool_use",
			Tool: &ToolCall{Name: "Agent", ID: "t4", Input: `{"subagent_type":"Plan","description":"plan the feature"}`, Done: false},
		})
		assert.Equal(t, "Plan", blocks[0].DisplayName, "display_name should be updated after merge")
		assert.Equal(t, "plan the feature", blocks[0].Summary, "summary should be updated after merge")
	})

	t.Run("ToolResultRefreshesSummary", func(t *testing.T) {
		blocks := []model.ContentBlock{}
		AccumulateBlock(&blocks, StreamEvent{
			Type: "tool_use",
			Tool: &ToolCall{Name: "Read", ID: "t5", Input: `{}`, Done: false},
		})
		assert.Empty(t, blocks[0].Summary)

		AccumulateBlock(&blocks, StreamEvent{
			Type: "tool_result",
			Tool: &ToolCall{ID: "t5", Input: `{"file_path":"/app/Go"}`, Output: "contents", Status: "success"},
		})
		assert.Equal(t, "app/Go", blocks[0].Summary, "summary should be refreshed from tool_result input")
		assert.Equal(t, "/app/Go", blocks[0].FilePath)
	})
}

func TestMergeConsecutiveThinkingBlocks_Empty(t *testing.T) {
	assert.Nil(t, MergeConsecutiveThinkingBlocks(nil))
	assert.Empty(t, MergeConsecutiveThinkingBlocks([]model.ContentBlock{}))
}

func TestMergeConsecutiveThinkingBlocks_SingleBlock(t *testing.T) {
	blocks := []model.ContentBlock{{Type: "thinking", Text: "hello"}}
	result := MergeConsecutiveThinkingBlocks(blocks)
	assert.Len(t, result, 1)
	assert.Equal(t, "hello", result[0].Text)
}

func TestMergeConsecutiveThinkingBlocks_AdjacentThinking(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "thinking", Text: "part1"},
		{Type: "thinking", Text: "part2"},
		{Type: "thinking", Text: "part3"},
	}
	result := MergeConsecutiveThinkingBlocks(blocks)
	assert.Len(t, result, 1)
	assert.Equal(t, "part1part2part3", result[0].Text)
}

func TestMergeConsecutiveThinkingBlocks_AcrossToolUse(t *testing.T) {
	// Thinking blocks separated by tool_use are NOT merged — tool_use is a boundary
	blocks := []model.ContentBlock{
		{Type: "thinking", Text: "before"},
		{Type: "tool_use", ID: "t1"},
		{Type: "thinking", Text: "after"},
	}
	result := MergeConsecutiveThinkingBlocks(blocks)
	assert.Len(t, result, 3)
	assert.Equal(t, "thinking", result[0].Type)
	assert.Equal(t, "before", result[0].Text)
	assert.Equal(t, "tool_use", result[1].Type)
	assert.Equal(t, "thinking", result[2].Type)
	assert.Equal(t, "after", result[2].Text)
}

func TestMergeConsecutiveThinkingBlocks_PreservesNonThinking(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "hello"},
		{Type: "thinking", Text: "think1"},
		{Type: "thinking", Text: "think2"},
		{Type: "text", Text: "world"},
	}
	result := MergeConsecutiveThinkingBlocks(blocks)
	assert.Len(t, result, 3)
	assert.Equal(t, "text", result[0].Type)
	assert.Equal(t, "think1think2", result[1].Text)
	assert.Equal(t, "text", result[2].Type)
}

func TestMergeConsecutiveThinkingBlocks_WhitespaceOnlyDropped(t *testing.T) {
	// A whitespace-only block is not a thought — it renders as an expandable
	// 「深度思考」chip holding nothing. Finalization must not persist it.
	blocks := []model.ContentBlock{
		{Type: "thinking", Text: "real"},
		{Type: "tool_use", ID: "t1"},
		{Type: "thinking", Text: " "},
		{Type: "tool_use", ID: "t2"},
		{Type: "thinking", Text: "\n\t"},
		{Type: "text", Text: "answer"},
	}
	result := MergeConsecutiveThinkingBlocks(blocks)
	assert.Len(t, result, 4, "both whitespace-only blocks must be dropped")
	assert.Equal(t, "thinking", result[0].Type)
	assert.Equal(t, "tool_use", result[1].Type)
	assert.Equal(t, "tool_use", result[2].Type)
	assert.Equal(t, "answer", result[3].Text)
}

func TestMergeConsecutiveThinkingBlocks_BlankDoesNotAbsorbNextBlock(t *testing.T) {
	// A blank block must not survive to become the merge target of the next
	// thinking block: with two different parents that would move one agent's
	// reasoning under another agent's block.
	blocks := []model.ContentBlock{
		{Type: "thinking", Text: " ", ParentToolCallID: "A"},
		{Type: "thinking", Text: "B reasoning", ParentToolCallID: "B"},
	}
	result := MergeConsecutiveThinkingBlocks(blocks)
	require.Len(t, result, 1)
	assert.Equal(t, "B reasoning", result[0].Text)
	assert.Equal(t, "B", result[0].ParentToolCallID)
}

func TestMergeConsecutiveThinkingBlocks_DonePropagation(t *testing.T) {
	// If any merged thinking block is done, the combined block is done
	blocks := []model.ContentBlock{
		{Type: "thinking", Text: "part1", Done: false},
		{Type: "thinking", Text: "part2", Done: true},
	}
	result := MergeConsecutiveThinkingBlocks(blocks)
	assert.Len(t, result, 1)
	assert.True(t, result[0].Done, "merged block should be done if any source block is done")
}

func TestMergeConsecutiveThinkingBlocks_SkipsEmptyThinking(t *testing.T) {
	// Empty thinking blocks are not included in result
	blocks := []model.ContentBlock{
		{Type: "thinking", Text: ""},
		{Type: "text", Text: "content"},
	}
	result := MergeConsecutiveThinkingBlocks(blocks)
	assert.Len(t, result, 1)
	assert.Equal(t, "text", result[0].Type)
}

func TestMergeConsecutiveThinkingBlocks_ComplexSequence(t *testing.T) {
	// tool_use is a boundary — thinking blocks on opposite sides are NOT merged
	blocks := []model.ContentBlock{
		{Type: "thinking", Text: "think-a"},
		{Type: "tool_use", ID: "t1"},
		{Type: "thinking", Text: "think-b"},
		{Type: "text", Text: "response"},
		{Type: "thinking", Text: "think-c", Done: true},
		{Type: "thinking", Text: "think-d"},
	}
	result := MergeConsecutiveThinkingBlocks(blocks)
	assert.Len(t, result, 5)
	assert.Equal(t, "think-a", result[0].Text, "thinking before tool_use stays separate")
	assert.Equal(t, "tool_use", result[1].Type)
	assert.Equal(t, "think-b", result[2].Text, "thinking after tool_use stays separate")
	assert.Equal(t, "response", result[3].Text)
	assert.Equal(t, "think-cthink-d", result[4].Text, "consecutive thinking blocks at end are merged")
	assert.True(t, result[4].Done, "done flag from think-c should propagate")
}

func TestMergeConsecutiveThinkingBlocks_TwoBlocks(t *testing.T) {
	// Exactly 2 blocks — not skipped by the len<=1 fast path
	blocks := []model.ContentBlock{
		{Type: "thinking", Text: "a"},
		{Type: "thinking", Text: "b"},
	}
	result := MergeConsecutiveThinkingBlocks(blocks)
	assert.Len(t, result, 1)
	assert.Equal(t, "ab", result[0].Text)
}

// --- Sub-agent parent boundary tests ---

func TestAccumulateBlock_SubAgentThinkingDoesNotMergeIntoParent(t *testing.T) {
	var blocks []model.ContentBlock
	// Parent thinking
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "parent think"})
	// Child thinking (different parent) must start a NEW block
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "child think", ParentToolCallID: "call_a"})
	// More child thinking merges into the child block
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: " more", ParentToolCallID: "call_a"})

	require.Len(t, blocks, 2)
	assert.Equal(t, "", blocks[0].ParentToolCallID)
	assert.Equal(t, "parent think", blocks[0].Text)
	assert.Equal(t, "call_a", blocks[1].ParentToolCallID)
	assert.Equal(t, "child think more", blocks[1].Text)
}

func TestAccumulateBlock_TwoSubAgentsStaySeparate(t *testing.T) {
	var blocks []model.ContentBlock
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: "A", ParentToolCallID: "call_a"})
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: "B", ParentToolCallID: "call_b"})
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: "A2", ParentToolCallID: "call_a"})
	// call_a's second chunk merges back into ITS OWN block: the interleaved
	// call_b block belongs to another parent, so it is stepped over rather than
	// acting as a boundary. Only a same-parent tool_use separates.
	require.Len(t, blocks, 2)
	assert.Equal(t, "call_a", blocks[0].ParentToolCallID)
	assert.Equal(t, "AA2", blocks[0].Text)
	assert.Equal(t, "call_b", blocks[1].ParentToolCallID)
	assert.Equal(t, "B", blocks[1].Text)
}

// TestAccumulateBlock_InterleavedSubAgentThinkingCoalesces reproduces the
// reported symptom: one continuous thought (of a single sub-agent) appearing as
// several fragments, each separated by another sub-agent's interleaved events.
func TestAccumulateBlock_InterleavedSubAgentThinkingCoalesces(t *testing.T) {
	var blocks []model.ContentBlock
	think := func(parent, txt string) {
		AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: txt, ParentToolCallID: parent})
	}
	// A and B stream concurrently; each one's reasoning is continuous.
	think("A", "Let")
	think("B", "I will inspect the handler first")
	think("A", " me look at the key files: useChatSession")
	think("B", " then check the reducer")
	think("A", ".ts, chatBlocks.ts, ContentBlocks.vue.")

	// Exactly one thinking block per agent, each holding its full text.
	var aText, bText string
	aCount, bCount := 0, 0
	for _, b := range blocks {
		if b.Type != "thinking" {
			continue
		}
		switch b.ParentToolCallID {
		case "A":
			aCount++
			aText += b.Text
		case "B":
			bCount++
			bText += b.Text
		}
	}
	assert.Equal(t, 1, aCount, "agent A's continuous thought must not be fragmented")
	assert.Equal(t, 1, bCount, "agent B's continuous thought must not be fragmented")
	assert.Equal(t, "Let me look at the key files: useChatSession.ts, chatBlocks.ts, ContentBlocks.vue.", aText)
	assert.Equal(t, "I will inspect the handler first then check the reducer", bText)
}

// TestAccumulateBlock_OwnToolUseStillSeparatesThinking pins the boundary that
// must survive: a tool_use of the SAME parent separates that parent's thinking.
func TestAccumulateBlock_OwnToolUseStillSeparatesThinking(t *testing.T) {
	var blocks []model.ContentBlock
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "before", ParentToolCallID: "call_a"})
	AccumulateBlock(&blocks, StreamEvent{Type: "tool_use", Tool: &ToolCall{
		Name: "Read", ID: "t1", Input: `{}`, Done: true, ParentToolCallID: "call_a",
	}})
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "after", ParentToolCallID: "call_a"})
	// A foreign agent's interleaved block must not resurrect the merge either.
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "other", ParentToolCallID: "call_b"})

	require.Len(t, blocks, 4)
	assert.Equal(t, "before", blocks[0].Text)
	assert.Equal(t, "tool_use", blocks[1].Type)
	assert.Equal(t, "after", blocks[2].Text)
	assert.Equal(t, "other", blocks[3].Text)
}

func TestAccumulateBlock_ToolCallCarriesParent(t *testing.T) {
	var blocks []model.ContentBlock
	AccumulateBlock(&blocks, StreamEvent{Type: "tool_use", Tool: &ToolCall{
		Name: "Read", ID: "t1", ParentToolCallID: "call_parent",
	}})
	require.Len(t, blocks, 1)
	assert.Equal(t, "call_parent", blocks[0].ParentToolCallID)
}

func TestMergeConsecutiveThinkingBlocks_DoesNotMergeAcrossParent(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "thinking", Text: "p1"},
		{Type: "tool_use", Name: "Read", ID: "t1"},
		{Type: "thinking", Text: "c1", ParentToolCallID: "call_a"},
		{Type: "tool_use", Name: "Grep", ID: "t2"},
		{Type: "thinking", Text: "p2"},
	}
	merged := MergeConsecutiveThinkingBlocks(blocks)
	// p1 and p2 are top-level but separated by tool_use blocks → stay separate.
	// c1 stays distinct (different parent). Verify no parent-crossing merge.
	for _, b := range merged {
		if b.Type == "thinking" {
			assert.NotEqual(t, "p1c1", b.Text)
			assert.NotEqual(t, "c1p2", b.Text)
		}
	}
	// The sub-agent thinking block keeps its parent.
	var found bool
	for _, b := range merged {
		if b.Type == "thinking" && b.Text == "c1" {
			found = true
			assert.Equal(t, "call_a", b.ParentToolCallID)
		}
	}
	assert.True(t, found, "sub-agent thinking block should survive")
}

// ---------------------------------------------------------------------------
// Agent Team member attribution on an EXISTING tool block
// ---------------------------------------------------------------------------
//
// The member name arrives on a LATER frame of the same tool call: the opening
// spawn frame carries only the subagent TYPE. The update branch must therefore
// fill in the attribution, or the Agent card keeps the empty value it was
// created with and the frontend falls back to showing "general-purpose".

func TestAccumulateBlock_ToolUseLateMemberAttribution(t *testing.T) {
	blocks := []model.ContentBlock{}
	// Opening frame: no member attribution yet.
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Agent", ID: "call_a", Input: `{"subagent_type":"general-purpose"}`},
	})
	require.Len(t, blocks, 1)
	require.Empty(t, blocks[0].MemberName)

	// Later frame for the SAME tool call carries the member.
	AccumulateBlock(&blocks, StreamEvent{
		Type:        "tool_use",
		MemberName:  "android-reviewer",
		MemberColor: "blue",
		Tool:        &ToolCall{Name: "@android-reviewer", ID: "call_a", Input: `{"subagent_type":"general-purpose"}`},
	})

	require.Len(t, blocks, 1, "must update in place, not append a second block")
	assert.Equal(t, "android-reviewer", blocks[0].MemberName)
	assert.Equal(t, "blue", blocks[0].MemberColor)
}

// A block's member never changes, so a later frame must not overwrite an
// attribution that is already known — that would mis-attribute content when
// frames for different members are interleaved.
func TestAccumulateBlock_ToolUseMemberAttributionIsNotOverwritten(t *testing.T) {
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{
		Type:        "tool_use",
		MemberName:  "alpha",
		MemberColor: "blue",
		Tool:        &ToolCall{Name: "Agent", ID: "call_a", Input: `{}`},
	})
	AccumulateBlock(&blocks, StreamEvent{
		Type:        "tool_use",
		MemberName:  "beta",
		MemberColor: "green",
		Tool:        &ToolCall{Name: "Agent", ID: "call_a", Input: `{}`},
	})
	require.Len(t, blocks, 1)
	assert.Equal(t, "alpha", blocks[0].MemberName)
	assert.Equal(t, "blue", blocks[0].MemberColor)
}

// tool_result also updates an existing block, so it must carry the attribution
// through as well — a member's tool call can complete before any tool_use frame
// repeated the name.
func TestAccumulateBlock_ToolResultCarriesMemberAttribution(t *testing.T) {
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Input: `{"command":"ls"}`},
	})
	AccumulateBlock(&blocks, StreamEvent{
		Type:       "tool_result",
		MemberName: "alpha",
		Tool:       &ToolCall{Name: "Bash", ID: "t1", Output: "ok", Status: "success", Done: true},
	})
	require.Len(t, blocks, 1)
	assert.Equal(t, "alpha", blocks[0].MemberName)
}

// ---------------------------------------------------------------------------
// Late parent-link attribution
//
// A tool call's parent link can be resolved AFTER the call's first frame:
//   - a team member's frames carry only a member NAME, and the name → spawn-call
//     mapping is recorded when the Agent spawn frame arrives;
//   - an ordinary sub-agent (OpenCode v2 child session) resolves its link from a
//     session/title join that is likewise learned later.
// The link used to be written only when the block was CREATED, so a tool whose
// first frame arrived before the join stayed parentless forever. The frontend
// then could not place it under its Agent card and fell back to a name-keyed
// group, which is what made a member's tools appear to jump out of the
// transcript. Measured on one real message: 1010 member tool blocks had a member
// name and no parent.
// ---------------------------------------------------------------------------

func TestAccumulateBlock_ToolUseLateParentLink(t *testing.T) {
	// Team member: the first frame knows the member but not the spawning Agent.
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{
		Type:       "tool_use",
		MemberName: "review-core",
		Tool:       &ToolCall{Name: "Bash", ID: "t1", Input: `{"command":"ls"}`},
	})
	require.Len(t, blocks, 1)
	require.Empty(t, blocks[0].ParentToolCallID, "nothing resolves the link yet")

	// A later frame of the SAME call once the member → spawn-call join is known.
	AccumulateBlock(&blocks, StreamEvent{
		Type:       "tool_use",
		MemberName: "review-core",
		Tool:       &ToolCall{Name: "Bash", ID: "t1", Input: `{"command":"ls"}`, ParentToolCallID: "call_agent"},
	})

	require.Len(t, blocks, 1, "must update in place, not append a second block")
	assert.Equal(t, "call_agent", blocks[0].ParentToolCallID,
		"a late-resolved parent link must be adopted, or the tool stays at top level forever")
}

func TestAccumulateBlock_ToolResultLateParentLink(t *testing.T) {
	// The call can also FINISH before the link is known — the result frame is
	// then the only remaining chance to attribute it.
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Read", ID: "t1", Input: `{"file_path":"a.go"}`},
	})
	require.Empty(t, blocks[0].ParentToolCallID)

	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_result",
		Tool: &ToolCall{Name: "Read", ID: "t1", Output: "ok", Status: "success", Done: true, ParentToolCallID: "call_agent"},
	})

	require.Len(t, blocks, 1)
	assert.Equal(t, "call_agent", blocks[0].ParentToolCallID,
		"a call that finished before its link resolved must still be grouped")
	assert.True(t, blocks[0].Done)
}

func TestAccumulateBlock_ParentLinkIsNotOverwritten(t *testing.T) {
	// Ordinary sub-agent: its link resolves from a session/title join, and a
	// frame can arrive with an EMPTY link (the join missed). That must not pull
	// an already-grouped block back to the top level — and a different non-empty
	// link must not re-home it either: a block's parent never changes once known.
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Read", ID: "t1", Input: `{}`, ParentToolCallID: "call_first"},
	})
	require.Equal(t, "call_first", blocks[0].ParentToolCallID)

	// A frame that lost its attribution must be ignored for the link.
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Read", ID: "t1", Input: `{}`, ParentToolCallID: ""},
	})
	assert.Equal(t, "call_first", blocks[0].ParentToolCallID, "an empty link must not clear a known one")

	// A different non-empty link must not re-home it either.
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Read", ID: "t1", Input: `{}`, ParentToolCallID: "call_other"},
	})
	assert.Equal(t, "call_first", blocks[0].ParentToolCallID, "a known link is final")
}

func TestAccumulateBlock_OrdinarySubagentLinkFromFirstFrame(t *testing.T) {
	// The pre-existing behavior for ordinary sub-agents must be untouched: a
	// link present on the OPENING frame is stored immediately, with no member
	// attribution involved at all (this is the non-team path).
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{
		Type: "tool_use",
		Tool: &ToolCall{Name: "Bash", ID: "t1", Input: `{"command":"go test"}`, ParentToolCallID: "call_parent"},
	})
	require.Len(t, blocks, 1)
	assert.Equal(t, "call_parent", blocks[0].ParentToolCallID)
	assert.Empty(t, blocks[0].MemberName, "an ordinary sub-agent carries no member attribution")
}

// ---------------------------------------------------------------------------
// Late member attribution on text / thinking blocks
//
// A member's TEXT block can open on a frame that lost the member name (a
// resumed session's replayed frames keep the parent link but drop the
// `memberEvent` key) and only a later delta of the same block carries it. The
// tool_use branch already filled the attribution in that case; text and
// thinking did not, so those blocks kept the empty attribution they were born
// with. The frontend's member grouping keys on the name, so the block rendered
// flat in the lead's timeline — 36 such text blocks in one real message
// (87906), one per member narration line.
// ---------------------------------------------------------------------------

func TestAccumulateBlock_ContentLateMemberAttribution(t *testing.T) {
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: "接下来修改 ", ParentToolCallID: "call_agent"})
	require.Len(t, blocks, 1)
	require.Empty(t, blocks[0].MemberName)

	// A later delta of the SAME block carries the member.
	AccumulateBlock(&blocks, StreamEvent{
		Type:             "content",
		Content:          "store.ts。",
		ParentToolCallID: "call_agent",
		MemberName:       "alpha",
		MemberColor:      "blue",
	})

	require.Len(t, blocks, 1, "must append to the same block, not open a second one")
	assert.Equal(t, "接下来修改 store.ts。", blocks[0].Text)
	assert.Equal(t, "alpha", blocks[0].MemberName)
	assert.Equal(t, "blue", blocks[0].MemberColor)
}

func TestAccumulateBlock_ThinkingLateMemberAttribution(t *testing.T) {
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "thinking", Content: "reasoning", ParentToolCallID: "call_agent"})
	require.Len(t, blocks, 1)
	require.Empty(t, blocks[0].MemberName)

	AccumulateBlock(&blocks, StreamEvent{
		Type:             "thinking",
		Content:          " more",
		ParentToolCallID: "call_agent",
		MemberName:       "alpha",
		MemberColor:      "blue",
	})

	require.Len(t, blocks, 1)
	assert.Equal(t, "reasoning more", blocks[0].Text)
	assert.Equal(t, "alpha", blocks[0].MemberName)
	assert.Equal(t, "blue", blocks[0].MemberColor)
}

func TestAccumulateBlock_ContentMemberAttributionIsNotOverwritten(t *testing.T) {
	// Same rule as the tool branch: a known member never changes.
	blocks := []model.ContentBlock{}
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: "a", MemberName: "alpha", MemberColor: "blue"})
	AccumulateBlock(&blocks, StreamEvent{Type: "content", Content: "b", MemberName: "beta", MemberColor: "green"})
	require.Len(t, blocks, 1)
	assert.Equal(t, "alpha", blocks[0].MemberName)
	assert.Equal(t, "blue", blocks[0].MemberColor)
}
