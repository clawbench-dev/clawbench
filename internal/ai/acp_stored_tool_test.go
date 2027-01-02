package ai

import (
	"encoding/json"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
)

func stubBehavior(t *testing.T, b *ACPBehavior) {
	t.Helper()
	restore := LookupACPBehaviorFn
	t.Cleanup(func() { LookupACPBehaviorFn = restore })
	LookupACPBehaviorFn = func(backend string) *ACPBehavior {
		if backend == "mapped" {
			return b
		}
		return nil
	}
}

func TestPresentStoredToolCall_MapsInputAndResolvesOutput(t *testing.T) {
	stubBehavior(t, &ACPBehavior{
		CanonicalToolInput: func(raw json.RawMessage) (string, json.RawMessage, bool) {
			switch string(raw) {
			case `{"Path":"a","Content":"x"}`:
				return "Write", json.RawMessage(`{"file_path":"a","content":"x"}`), true
			case `{"broken":true}`:
				return "Write", json.RawMessage(`[]`), true
			}
			return "", nil, false
		},
		ResolveToolOutput: func(out string) string {
			if out == "link" {
				return "body"
			}
			return out
		},
	})
	cases := []struct{ name, backend, stored, input, output, wantInput, wantOutput string }{
		{"mapped", "mapped", "Write", `{"Path":"a","Content":"x"}`, "link", `{"file_path":"a","content":"x"}`, "body"},
		{"write stored as an edit shows as added text", "mapped", "Edit", `{"Path":"a","Content":"x"}`, " {} ", `{"file_path":"a","new_string":"x"}`, ""},
		{"input that is not an object survives", "mapped", "Edit", `{"broken":true}`, "", `[]`, ""},
		{"unrecognized input is kept", "mapped", "Read", `{"file_path":"a"}`, "text", `{"file_path":"a"}`, "text"},
		{"mcp arguments belong to the server", "mapped", "mcp__s__t", `{"Path":"a","Content":"x"}`, "ok", `{"Path":"a","Content":"x"}`, "ok"},
		{"backend without hooks", "plain", "Edit", `{"Path":"a","Content":"x"}`, "{}", `{"Path":"a","Content":"x"}`, "{}"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, out := PresentStoredToolCall(c.backend, c.stored, json.RawMessage(c.input), c.output)
			assert.JSONEq(t, c.wantInput, string(in))
			assert.Equal(t, c.wantOutput, out)
		})
	}
}

func TestSetACPToolOutput_EmptyObjectDoesNotHideContent(t *testing.T) {
	content := []acp.ToolCallContent{acp.ToolContent(acp.TextBlock("from content"))}

	tool := &ToolCall{}
	setACPToolOutput(tool, json.RawMessage(`{}`), content)
	assert.Equal(t, "from content", tool.Output)

	tool = &ToolCall{}
	setACPToolOutput(tool, json.RawMessage(`{}`), nil)
	assert.Empty(t, tool.Output)

	tool = &ToolCall{}
	setACPToolOutput(tool, json.RawMessage(`{"output":"from raw"}`), content)
	assert.Equal(t, "from raw", tool.Output)
}

func TestSumPromptUsage(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	a := &acp.Usage{InputTokens: 1, OutputTokens: 2, TotalTokens: 10, CachedReadTokens: n(3), ThoughtTokens: n(4)}
	b := &acp.Usage{InputTokens: 10, OutputTokens: 20, TotalTokens: 100, CachedWriteTokens: n(5), ThoughtTokens: n(40)}

	assert.Same(t, b, sumPromptUsage(nil, b))
	assert.Same(t, a, sumPromptUsage(a, nil))
	assert.Equal(t, &acp.Usage{
		InputTokens: 11, OutputTokens: 22, TotalTokens: 110,
		CachedReadTokens: n(3), CachedWriteTokens: n(5), ThoughtTokens: n(44),
	}, sumPromptUsage(a, b))
	assert.Equal(t, int64(1), a.InputTokens, "inputs are not modified")
}
