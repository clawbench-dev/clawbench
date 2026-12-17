package agentcore

import (
	"context"
	"strings"
	"testing"

	"clawbench/internal/agentcore/llm"
	"clawbench/internal/model"
)

// overflowRound answers a round with the provider's "prompt is too long"
// refusal, which is what a real endpoint returns for an over-long prompt.
//
// It is a stream event rather than a Stream() error on purpose: that is the
// shape the clients produce (the SSE body carries the provider's error frame),
// and it is the path recoverFromOverflow has to catch.
func overflowRound(message string) func(llm.Request) []llm.Event {
	return func(llm.Request) []llm.Event {
		return []llm.Event{
			{Kind: llm.KindError, Err: &llm.HTTPError{Status: 400, Body: message}},
		}
	}
}

// TestRun_OverflowRefusalCompactsAndRetries pins the recovery path: a prompt the
// provider refuses as too long must be folded and re-sent once, instead of
// failing the turn on the spot.
//
// Without it the turn dies and auto-continue re-sends the SAME prompt, so the
// user sees the same error twice and nothing was gained. Measured on a real
// session: every turn ended this way, all five usage rows were zero, and no
// compaction was ever attempted.
func TestRun_OverflowRefusalCompactsAndRetries(t *testing.T) {
	client := &summaryClient{
		rounds: []func(llm.Request) []llm.Event{
			overflowRound(`{"error":{"message":"prompt is too long: 1049015 tokens > 1048576 maximum"}}`),
			textRound("the answer after folding"),
		},
		summaryReplies: []string{"SUMMARY OF EVERYTHING"},
	}

	var compacted int
	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:  client,
		Prompt:  "go",
		History: manyTurns(20, 2000),
		WorkDir: t.TempDir(),
		Policy:  model.ToolPolicy{Allow: []string{model.CapFSRead}},
		// A window large enough that the size gate would NOT fire: the refusal
		// is the only signal, which is the whole point of this path.
		ContextWindow: 10_000_000,
		Summarize:     withSummary(client),
	}))

	if terminal.Kind != EventDone {
		t.Fatalf("the turn must recover and finish, got %v (%v)", terminal.Kind, terminal.Err)
	}
	if client.summaryCount() == 0 {
		t.Fatal("an overflow refusal must trigger a compaction")
	}
	if client.roundCount() != 2 {
		t.Fatalf("the refused round must be retried exactly once, got %d rounds", client.roundCount())
	}
	_ = compacted
}

// TestRun_OverflowRefusalRetriesOnlyOnce pins the bound: a second refusal means
// folding cannot help, so the turn ends with the provider's own error rather
// than looping on summarizer calls.
func TestRun_OverflowRefusalRetriesOnlyOnce(t *testing.T) {
	client := &summaryClient{
		rounds: []func(llm.Request) []llm.Event{
			overflowRound("prompt is too long: 1049015 tokens > 1048576 maximum"),
			overflowRound("prompt is too long: 1049015 tokens > 1048576 maximum"),
			textRound("must never be reached"),
		},
		summaryReplies: []string{"SUMMARY"},
	}

	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:        client,
		Prompt:        "go",
		History:       manyTurns(20, 2000),
		WorkDir:       t.TempDir(),
		Policy:        model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow: 10_000_000,
		Summarize:     withSummary(client),
	}))

	if terminal.Kind != EventError {
		t.Fatalf("a second refusal must end the turn, got %v", terminal.Kind)
	}
	if client.roundCount() != 2 {
		t.Fatalf("only one retry may run, got %d rounds", client.roundCount())
	}
	if client.summaryCount() != 1 {
		t.Fatalf("only one compaction may run, got %d", client.summaryCount())
	}
}

// TestRun_UnrelatedErrorDoesNotCompact pins the exclusion: a rate limit or an
// auth failure must NOT be mistaken for an overflow, or the conversation would
// lose context for nothing and retry into the same limit.
func TestRun_UnrelatedErrorDoesNotCompact(t *testing.T) {
	client := &summaryClient{
		rounds: []func(llm.Request) []llm.Event{
			func(llm.Request) []llm.Event {
				return []llm.Event{{Kind: llm.KindError, Err: &llm.HTTPError{
					Status: 429, Body: "rate limit exceeded: too many requests",
				}}}
			},
		},
		summaryReplies: []string{"SUMMARY"},
	}

	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:        client,
		Prompt:        "go",
		History:       manyTurns(20, 2000),
		WorkDir:       t.TempDir(),
		Policy:        model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow: 10_000_000,
		Summarize:     withSummary(client),
	}))

	if terminal.Kind != EventError {
		t.Fatalf("a rate limit must fail the turn, got %v", terminal.Kind)
	}
	if client.summaryCount() != 0 {
		t.Fatal("a rate limit must not trigger a compaction")
	}
}

// TestRun_OverflowRecoveryKeepsTheConversationUsable pins that the retried
// round actually carries the folded conversation: the model must see the
// summary instead of the history that did not fit.
func TestRun_OverflowRecoveryKeepsTheConversationUsable(t *testing.T) {
	client := &summaryClient{
		rounds: []func(llm.Request) []llm.Event{
			overflowRound("prompt is too long"),
			textRound("ok"),
		},
		summaryReplies: []string{"UNIQUE-SUMMARY-MARKER"},
	}

	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:        client,
		Prompt:        "go",
		History:       manyTurns(20, 2000),
		WorkDir:       t.TempDir(),
		Policy:        model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow: 10_000_000,
		Summarize:     withSummary(client),
	}))
	if terminal.Kind != EventDone {
		t.Fatalf("expected done, got %v (%v)", terminal.Kind, terminal.Err)
	}

	// The retried round is the second request; it must carry the summary.
	retry := client.roundRequests[1]
	found := false
	for _, m := range retry.Messages {
		for _, p := range m.Parts {
			if strings.Contains(p.Text, "UNIQUE-SUMMARY-MARKER") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("the retried round must carry the summary of what was folded")
	}
}

// TestRun_OverflowRecoveryWithoutAWindow pins that the recovery does not need a
// known window: the provider's refusal IS the measurement. A model whose window
// the catalog does not know would otherwise have no path out at all.
func TestRun_OverflowRecoveryWithoutAWindow(t *testing.T) {
	client := &summaryClient{
		rounds: []func(llm.Request) []llm.Event{
			overflowRound("prompt is too long"),
			textRound("ok"),
		},
		summaryReplies: []string{"SUMMARY"},
	}

	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:  client,
		Prompt:  "go",
		History: manyTurns(20, 2000),
		WorkDir: t.TempDir(),
		Policy:  model.ToolPolicy{Allow: []string{model.CapFSRead}},
		// ContextWindow deliberately 0 (unknown).
		Summarize: withSummary(client),
	}))

	if terminal.Kind != EventDone {
		t.Fatalf("recovery must work without a known window, got %v (%v)", terminal.Kind, terminal.Err)
	}
	if client.summaryCount() == 0 {
		t.Fatal("the refusal must still trigger a compaction")
	}
}
