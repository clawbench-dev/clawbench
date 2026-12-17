package agentcore

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"clawbench/internal/agentcore/llm"
	"clawbench/internal/agentcore/tools"
)

func TestRun_RedactsToolResultAndProgress(t *testing.T) {
	const secret = "sk-redact-me-123456"
	const redacted = "[已隐藏:API_KEY]"
	tool := &fakeExtraTool{
		name: "demo_leak",
		run: func(env tools.Env, _ json.RawMessage) tools.Result {
			if env.OnUpdate != nil {
				env.OnUpdate("partial " + secret)
			}
			return tools.Result{Text: "final " + secret}
		},
	}
	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		toolRound("c1", "demo_leak", `{}`),
		textRound("done"),
	}}

	events, terminal := collectAll(t, Run(context.Background(), Spec{
		Client:     client,
		Prompt:     "use the tool",
		WorkDir:    t.TempDir(),
		ExtraTools: []tools.Tool{tool},
		Redact: func(s string) string {
			return strings.ReplaceAll(s, secret, redacted)
		},
	}))
	if terminal.Kind != EventDone {
		t.Fatalf("expected a completed run, got %v (%v)", terminal.Kind, terminal.Err)
	}

	// The model must receive the redacted result, never the raw value.
	second := client.request(1)
	found := false
	for _, msg := range second.Messages {
		for _, part := range msg.Parts {
			if part.ToolResult == nil {
				continue
			}
			for _, out := range part.ToolResult.Parts {
				if strings.Contains(out.Text, secret) {
					t.Fatalf("model saw the raw secret: %q", out.Text)
				}
				if strings.Contains(out.Text, "final "+redacted) {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatalf("model did not receive the redacted tool result")
	}

	// Events carry the redacted text too (the UI/stored transcript path).
	for _, ev := range events {
		if ev.ToolOutput != "" && strings.Contains(ev.ToolOutput, secret) {
			t.Fatalf("event leaked the raw secret: %q", ev.ToolOutput)
		}
	}
	// Live progress is suppressed while redaction is active: a value split
	// across throttled chunks could otherwise leak its prefix into a persisted
	// streaming update. Only the final redacted result is emitted.
	for _, ev := range events {
		if ev.Kind == EventToolUpdate {
			t.Fatalf("progress update must be suppressed while secrets are registered: %q", ev.ToolOutput)
		}
	}
}
