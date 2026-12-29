package agentcore

import (
	"context"
	"strings"
	"testing"

	"clawbench/internal/agentcore/llm"
	"clawbench/internal/model"
)

// TestCompactionBudgetIsScaledBelowTheWindow pins the fix for a session that
// compacted over and over without shrinking.
//
// The gate fires at 75% of the window, where the measured count sits far above
// the character-based estimate (a tool-heavy transcript is measured at more than
// twice the estimate). The keep budget is expressed in WINDOW tokens, so it must
// be converted into the estimate scale before the split is chosen — even when
// the conversation is still below 100% of the window. Without the conversion the
// split kept nearly everything and the only older message left was the previous
// summary: tokens_before == tokens_after == 302384 on a 750000 window, every
// round paid for another summary call, and the conversation never shrank.
func TestCompactionBudgetIsScaledBelowTheWindow(t *testing.T) {
	client := &summaryClient{
		rounds:         []func(llm.Request) []llm.Event{textRound("ok")},
		summaryReplies: []string{"SUMMARY"},
	}
	// ~60 exchanges at ~1k estimated tokens each: ~60k estimated in total.
	history := manyTurns(60, 2000)

	var compacted []Event
	_, _ = RunSync(context.Background(), Spec{
		Client:        client,
		Prompt:        "go on",
		History:       history,
		WorkDir:       t.TempDir(),
		Policy:        model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow: 1_000_000,
		// 80% of the window: past the 75% gate but BELOW the window itself.
		PriorContextTokens: 800_000,
		PriorSummary:       strings.Repeat("summary of earlier work ", 100),
		Summarize:          withSummary(client),
	}, func(ev Event) {
		if ev.Kind == EventCompacted {
			compacted = append(compacted, ev)
		}
	})
	if len(compacted) == 0 {
		t.Fatal("a measurement past the trigger must compact")
	}
	// keepBudget = 40% of 1,000,000, scaled by estimate/measured ≈ 60k/800k →
	// ~30k estimated tokens kept. Unscaled, the 400k budget would keep every
	// exchange and fold only the previous summary.
	if got := compacted[0].Dropped; got < 20 {
		t.Fatalf("the pass folded only %d messages; the scaled budget must keep about half the history", got)
	}
	// A single pass must really shrink: the kept tail plus the summary has to be
	// far smaller than the conversation it replaced.
	if compacted[0].SummaryTokens > 45_000 {
		t.Fatalf("the pass left %d estimated tokens (from ~60k); budget was not scaled into the estimate scale",
			compacted[0].SummaryTokens)
	}
}
