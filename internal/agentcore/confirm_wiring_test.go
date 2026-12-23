package agentcore

import (
	"context"
	"encoding/json"
	"testing"

	"clawbench/internal/agentcore/llm"
	"clawbench/internal/agentcore/tools"
)

type stubConfirmer struct {
	called    bool
	sessionID string
}

func (c *stubConfirmer) Request(_ context.Context, sessionID, _, _, _ string) error {
	c.called = true
	c.sessionID = sessionID
	return nil
}

// TestRun_PassesConfirmToTools pins that the per-run Confirmer and the
// conversation id reach the tool execution environment: a mutating tool relies
// on both to show its confirmation card in the right session.
func TestRun_PassesConfirmToTools(t *testing.T) {
	conf := &stubConfirmer{}
	var gotSession string
	var gotConfirm tools.Confirmer

	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		toolRound("c1", "probe", `{}`),
		textRound("done"),
	}}
	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:             client,
		Prompt:             "go",
		WorkDir:            t.TempDir(),
		ClawbenchSessionID: "sess-9",
		Confirm:            conf,
		ExtraTools: []tools.Tool{&fakeExtraTool{name: "probe", run: func(env tools.Env, _ json.RawMessage) tools.Result {
			gotSession = env.SessionID
			gotConfirm = env.Confirm
			return tools.Result{Text: "ok"}
		}}},
	}))
	if terminal.Kind != EventDone {
		t.Fatalf("expected a completed run, got %v (%v)", terminal.Kind, terminal.Err)
	}
	if gotSession != "sess-9" {
		t.Fatalf("Env.SessionID = %q, want sess-9", gotSession)
	}
	if gotConfirm == nil {
		t.Fatal("Spec.Confirm must reach tools.Env.Confirm")
	}
	if err := gotConfirm.Request(context.Background(), gotSession, "probe", "t", "d"); err != nil {
		t.Fatalf("the confirmer must be callable: %v", err)
	}
	if !conf.called || conf.sessionID != "sess-9" {
		t.Fatalf("the confirmer must be the one the spec carried: %+v", conf)
	}
}
