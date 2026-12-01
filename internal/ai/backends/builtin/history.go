package builtin

import (
	"context"
	"encoding/json"
	"errors"

	"clawbench/internal/agentcore/llm"
	"clawbench/internal/ai"
)

// isCancellation reports whether err means "the turn was stopped", not
// "something broke".
func isCancellation(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// compile-time assertion that the backend satisfies the interface.
var _ ai.AIBackend = (*Backend)(nil)

// historyReplay is one turn's replayed messages plus the stored id each of them
// came from.
//
// The two lists must stay parallel: a compaction reports an INDEX into Messages
// and the caller records the id at that index. Building them in one pass is what
// makes a mismatch impossible — before, two separate loops had to agree about
// which turns were replayable, and an assistant turn with tool calls now expands
// into two messages.
type historyReplay struct {
	Messages []llm.Message
	IDs      []int64
}

// buildHistoryReplay renders the prior conversation for the model.
//
// The built-in backend keeps no external session, so unlike every CLI backend
// there is nothing to resume: the model's context is rebuilt from ClawBench's
// own history each turn. That is a deliberate trade — the transcript and the
// model's context are the same data, so they cannot disagree.
//
// Tool calls are replayed as REAL tool_use / tool_result blocks rather than
// prose. The difference matters: a text line that says "I ran the tests" is
// something the model can also invent, while a tool block is evidence it cannot
// fabricate. Without them the model saw a transcript of its own claims and
// continued the fiction (see the 2026-11-20 incident: a 14-second turn wrote a
// complete fake work log with zero tool calls).
//
// ForkContext is prepended as its own user message rather than concatenated
// into the prompt: the model then sees "here is earlier context" as a distinct
// block instead of an odd opening paragraph of the user's question.
func buildHistoryReplay(req ai.ChatRequest) historyReplay {
	var out historyReplay
	if req.ForkContext != "" {
		out.Messages = append(out.Messages, llm.TextMessage(llm.RoleUser, req.ForkContext))
		// Synthetic: no stored id, so a boundary that lands on it writes none.
		out.IDs = append(out.IDs, 0)
	}
	for _, m := range req.History {
		switch m.Role {
		case "user":
			if m.Text == "" {
				continue
			}
			out.Messages = append(out.Messages, llm.TextMessage(llm.RoleUser, m.Text))
			out.IDs = append(out.IDs, m.ID)

		case "assistant":
			// One stored turn is several wire messages: the text of each step
			// rides with the calls it introduced, and the results answer them
			// before the next step begins. Collapsing this into "all text, then
			// all calls" is what taught the model to narrate an entire turn —
			// final answer included — before making its first call.
			out = appendAssistantSegments(out, m)
		}
	}
	return trimIncompleteTail(out)
}

// appendAssistantSegments expands ONE stored assistant turn into the wire
// messages it represents, appending to out: per step, an assistant message
// carrying that step's text and calls, then (when the step made calls) one
// message with the results answering them in the same order.
//
// A separate results message is what both protocols expect (Anthropic merges it
// into a user turn; OpenAI emits one role="tool" message per result).
//
// Every appended message carries the SAME stored id: they all belong to one
// stored turn, so the index/id pairing a compaction boundary relies on stays
// intact.
func appendAssistantSegments(out historyReplay, m ai.HistoryMessage) historyReplay {
	for _, seg := range m.Segments {
		parts := make([]llm.Part, 0, len(seg.Tools)+1)
		if seg.Text != "" {
			parts = append(parts, llm.Part{Text: seg.Text})
		}
		for _, t := range seg.Tools {
			parts = append(parts, llm.Part{ToolCall: &llm.ToolCall{
				ID:        t.ID,
				Name:      t.Name,
				Arguments: toolArguments(t.Input),
			}})
		}
		if len(parts) == 0 {
			continue
		}
		out.Messages = append(out.Messages, llm.Message{Role: llm.RoleAssistant, Parts: parts})
		out.IDs = append(out.IDs, m.ID)
		if len(seg.Tools) == 0 {
			continue
		}
		out.Messages = append(out.Messages, llm.Message{Role: llm.RoleTool, Parts: toolResultParts(seg.Tools)})
		out.IDs = append(out.IDs, m.ID)
	}
	return out
}

// toolResultParts renders one step's tool outputs as result blocks, in the order
// the calls were made. An empty output becomes "(no output)" rather than an
// empty block: the model reads a blank result as "the tool said nothing", which
// is a different claim from "it produced nothing".
func toolResultParts(tools []ai.HistoryToolCall) []llm.Part {
	results := make([]llm.Part, 0, len(tools))
	for _, t := range tools {
		text := t.Output
		if text == "" {
			text = "(no output)"
		}
		results = append(results, llm.Part{ToolResult: &llm.ToolResult{
			CallID:  t.ID,
			Parts:   []llm.Part{{Text: text}},
			IsError: t.IsError,
		}})
	}
	return results
}

// trimIncompleteTail drops trailing tool rounds that never produced an answer.
//
// Such a turn only exists when the previous turn was cancelled after a tool
// call. It carries no answer the next turn needs, and replaying it makes the
// last assistant message a bare tool_use — which Anthropic rejects when
// extended thinking is on, because we cannot replay the thinking signature that
// must lead it (signatures are not stored).
//
// A turn with several steps expands into one assistant + one tool message PER
// STEP, so a cancelled turn can leave SEVERAL trailing pairs. Stripping only
// the last one would leave the one before it bare, which is the exact shape
// this exists to remove — hence the loop.
func trimIncompleteTail(r historyReplay) historyReplay {
	for len(r.Messages) >= 2 {
		n := len(r.Messages)
		if r.Messages[n-1].Role != llm.RoleTool {
			break
		}
		prev := r.Messages[n-2]
		if prev.Role != llm.RoleAssistant || messageHasText(prev) {
			break
		}
		r.Messages = r.Messages[:n-2]
		r.IDs = r.IDs[:n-2]
	}
	return r
}

// messageHasText reports whether an assistant message says anything. A step
// that only called tools carries no text; one that narrates before calling has
// both, and is a real answer the model should see.
func messageHasText(m llm.Message) bool {
	for _, p := range m.Parts {
		if p.Text != "" {
			return true
		}
	}
	return false
}

// toolArguments guarantees the object both protocols require.
//
// A malformed blob would make the Anthropic request invalid (its `input` is a
// JSON object, not a string). Falling back to {} keeps the call/result pairing
// and lets the model see that the call existed, which is the point of replay.
func toolArguments(raw string) string {
	if raw == "" || !json.Valid([]byte(raw)) {
		return "{}"
	}
	if raw[0] != '{' {
		return "{}"
	}
	return raw
}
