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

func newToolOutputMerger() ai.ToolOutputMerger {
	outputs := make(toolOutputs)
	// On replay the opening frame can already be terminal. The adapter then
	// omits the unchanged status from the frame carrying the command result.
	finished := make(map[acp.ToolCallId]acp.ToolCallStatus)
	return func(update acp.SessionUpdate) acp.SessionUpdate {
		switch {
		case update.UserMessageChunk != nil:
			clear(outputs)
			clear(finished)
		case update.ToolCall != nil:
			tc := *update.ToolCall
			delete(outputs, tc.ToolCallId)
			delete(finished, tc.ToolCallId)
			if tc.Status == acp.ToolCallStatusCompleted || tc.Status == acp.ToolCallStatusFailed {
				finished[tc.ToolCallId] = tc.Status
			}
			if result := outputs.merge(tc.ToolCallId, tc.Status, tc.Meta, tc.Content, tc.RawOutput); result != nil {
				tc.RawOutput = result
				update.ToolCall = &tc
			}
		case update.ToolCallUpdate != nil:
			tc := *update.ToolCallUpdate
			status, hasStatus := tc.Status.Value()
			if previous, ok := finished[tc.ToolCallId]; ok {
				delete(finished, tc.ToolCallId)
				if !hasStatus {
					status = previous
					tc.Status = acp.PatchSet(status)
					update.ToolCallUpdate = &tc
				}
			}
			meta, _ := tc.Meta.Value()
			content, _ := tc.Content.Value()
			raw, _ := tc.RawOutput.Value()
			if result := outputs.merge(tc.ToolCallId, status, meta, content, raw); result != nil {
				tc.RawOutput = acp.PatchSet(result)
				update.ToolCallUpdate = &tc
			}
		}
		return update
	}
}
