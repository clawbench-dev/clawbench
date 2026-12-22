package codex

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/ai"
)

// codex-acp sends terminal bytes in _meta, even for reads, searches and
// directory listings. The last frame often carries just an exit code.
//
// The merger has two kinds of input and they mean different things:
//
//   - a delta (terminal_output_delta / terminal_output / mcp_output_delta) is
//     one more chunk to APPEND to what the call has produced so far;
//   - a content snapshot (tool_call_update.content with text or a diff) is the
//     COMPLETE current body of the call, so it REPLACES everything appended
//     before it. Edits report their diff at start and only the status at
//     completion, which is why the snapshot has to survive to the end.
//
// Only the final frame (status completed/failed) turns the accumulated body
// into rawOutput, and only when the frame's own rawOutput carries nothing more
// than an exit code — an adapter that ships a full result object must win.
type toolOutput struct {
	text  strings.Builder
	total int
}

func (o *toolOutput) append(data string) {
	o.total += len(data)
	if left := ai.MaxToolOutputBytes - o.text.Len(); left > 0 {
		o.text.WriteString(data[:min(left, len(data))])
	}
}

func (o *toolOutput) result() json.RawMessage {
	text := o.text.String()
	if o.total > len(text) {
		suffix := fmt.Sprintf("\n[truncated: original %d bytes]", o.total)
		end := ai.MaxToolOutputBytes - len(suffix)
		for end > 0 && !utf8.RuneStart(text[end]) {
			end--
		}
		text = text[:end] + suffix
	}
	raw, _ := json.Marshal(text)
	return raw
}

func outputDelta(meta acp.Meta) string {
	for _, key := range []string{"terminal_output_delta", "terminal_output", "mcp_output_delta"} {
		if _, ok := meta[key]; !ok {
			continue
		}
		var chunk struct {
			Data string `json:"data"`
		}
		if meta.Get(key, &chunk) == nil && chunk.Data != "" {
			return chunk.Data
		}
	}
	return ""
}

// A content collection replaces the previous one. In particular, edits
// report their diffs at start and only the status at completion.
func contentOutput(content []acp.ToolCallContent) *toolOutput {
	var out toolOutput
	for _, block := range content {
		switch {
		case block.Diff != nil:
			diff := block.Diff
			out.append(diff.Path + "\n")
			if diff.OldText != nil && *diff.OldText != "" {
				out.append("- ")
				out.append(*diff.OldText)
				out.append("\n")
			}
			if diff.NewText != "" {
				out.append("+ ")
				out.append(diff.NewText)
				out.append("\n")
			}
		case block.Content != nil && block.Content.Content.Text != nil:
			if out.total != 0 {
				out.append("\n")
			}
			out.append(block.Content.Content.Text.Text)
		}
	}
	if out.total == 0 {
		return nil
	}
	return &out
}

func hasResult(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == `""` {
		return false
	}
	var fields map[string]json.RawMessage
	if raw[0] != '{' || json.Unmarshal(raw, &fields) != nil {
		return true
	}
	_, exitOnly := fields["exit_code"]
	return len(fields) > 1 || (len(fields) == 1 && !exitOnly)
}

type toolOutputs map[acp.ToolCallId]*toolOutput

// merge folds one tool frame into the per-call accumulator `outputs`:
//
//   - a delta (terminal_output_delta / terminal_output / mcp_output_delta in
//     _meta) APPENDS its chunk;
//   - a content snapshot REPLACES the accumulator with the complete body
//     (an edit's diff arrives this way; the terminal frame for it carries no
//     content, so the earlier snapshot must be kept — that is what the replace
//     semantics accomplish);
//   - only a terminal frame (completed/failed) emits rawOutput, and only when
//     the frame itself did not already carry a real result object (an
//     exit_code-only rawOutput is not a result — codex ships those with the
//     output in the deltas).
func (outputs toolOutputs) merge(id acp.ToolCallId, status acp.ToolCallStatus, meta acp.Meta,
	content []acp.ToolCallContent, raw json.RawMessage,
) json.RawMessage {
	if id == "" {
		return nil
	}
	if delta := outputDelta(meta); delta != "" {
		if outputs[id] == nil {
			outputs[id] = &toolOutput{}
		}
		outputs[id].append(delta)
	}
	if snapshot := contentOutput(content); snapshot != nil {
		outputs[id] = snapshot
	}
	if status != acp.ToolCallStatusCompleted && status != acp.ToolCallStatusFailed {
		return nil
	}
	out := outputs[id]
	delete(outputs, id)
	if out == nil || hasResult(raw) {
		return nil
	}
	return out.result()
}

// turnState is the merge state for one ACP session. It is keyed by session
// because a pooled connection serves several sessions at once and tool call
// ids are only unique within a session (codex's short call_00_* ids repeat
// across threads). A shared outputs/finished map by toolCallId let one
// session's delta land in another session's result.
type turnState struct {
	outputs toolOutputs
	// On replay the opening frame can already be terminal. The adapter then
	// omits the unchanged status from the frame carrying the command result.
	finished map[acp.ToolCallId]acp.ToolCallStatus
}

// apply folds one update into this turn state.
func (t *turnState) apply(update acp.SessionUpdate) acp.SessionUpdate {
	switch {
	case update.UserMessageChunk != nil:
		clear(t.outputs)
		clear(t.finished)
	case update.ToolCall != nil:
		tc := *update.ToolCall
		delete(t.outputs, tc.ToolCallId)
		delete(t.finished, tc.ToolCallId)
		if tc.Status == acp.ToolCallStatusCompleted || tc.Status == acp.ToolCallStatusFailed {
			t.finished[tc.ToolCallId] = tc.Status
		}
		if result := t.outputs.merge(tc.ToolCallId, tc.Status, tc.Meta, tc.Content, tc.RawOutput); result != nil {
			tc.RawOutput = result
			update.ToolCall = &tc
		}
	case update.ToolCallUpdate != nil:
		tc := *update.ToolCallUpdate
		status, hasStatus := tc.Status.Value()
		if previous, ok := t.finished[tc.ToolCallId]; ok {
			delete(t.finished, tc.ToolCallId)
			if !hasStatus {
				status = previous
				tc.Status = acp.PatchSet(status)
				update.ToolCallUpdate = &tc
			}
		}
		meta, _ := tc.Meta.Value()
		content, _ := tc.Content.Value()
		raw, _ := tc.RawOutput.Value()
		if result := t.outputs.merge(tc.ToolCallId, status, meta, content, raw); result != nil {
			tc.RawOutput = acp.PatchSet(result)
			update.ToolCallUpdate = &tc
		}
	}
	return update
}

func newTurnState() *turnState {
	return &turnState{
		outputs:  make(toolOutputs),
		finished: make(map[acp.ToolCallId]acp.ToolCallStatus),
	}
}

// newToolOutputMerger returns a merger for one ordered stream (a replay or a
// single session). It allocates a fresh turn state; a turn boundary is the
// user_message_chunk seen by the stream itself.
func newToolOutputMerger() ai.ToolOutputMerger {
	state := newTurnState()
	return state.apply
}

// newSessionToolOutputMerger returns a merger shared by every session on a
// pooled connection. State is per session id; StartTurn is called at a real
// turn boundary (prompt start / new route) so a previous turn's leftovers are
// dropped for that session without waiting for a user_message_chunk the agent
// may never replay.
func newSessionToolOutputMerger() ai.SessionToolOutputMerger {
	states := make(map[string]*turnState)
	stateFor := func(sessionID string) *turnState {
		st, ok := states[sessionID]
		if !ok {
			st = newTurnState()
			states[sessionID] = st
		}
		return st
	}
	return ai.SessionToolOutputMerger{
		Apply: func(sessionID string, update acp.SessionUpdate) acp.SessionUpdate {
			return stateFor(sessionID).apply(update)
		},
		StartTurn: func(sessionID string) {
			delete(states, sessionID)
		},
	}
}
