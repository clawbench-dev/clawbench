package agentcore

import (
	"context"
	"strings"
	"testing"

	"clawbench/internal/agentcore/compaction"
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

// TestCompactionBudget_DoesNotScaleTheSentinelOrUserBudget pins the other two
// values KeepBudgetWith returns in the same int as the window-derived budget.
//
// KeepRecentTokens < 0 is the sentinel 1 ("keep only the newest exchange") and
// KeepRecentTokens > 0 is a user's explicit token count already in the
// estimate's scale. Scaling the sentinel by estimate/measured (< 1 at the 75%
// trigger) rounds it to 0, and 0 is the "cannot compact" value both split
// functions bail on — the pass would silently stop firing, which is exactly
// what the main fix must not introduce.
func TestCompactionBudget_DoesNotScaleTheSentinelOrUserBudget(t *testing.T) {
	// ~60k estimated tokens of history; a measurement 13x above the estimate
	// (the real tool-heavy ratio) keeps scale far below 1.
	history := manyTurns(60, 2000)

	for _, tc := range []struct {
		name string
		keep int
	}{
		// Sentinel: must survive as a positive budget so compaction still runs.
		{"sentinel", -1},
		// Explicit user budget: must not be scaled at all.
		{"explicit", 5000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &summaryClient{
				rounds:         []func(llm.Request) []llm.Event{textRound("ok")},
				summaryReplies: []string{"SUMMARY"},
			}
			var compacted []Event
			_, _ = RunSync(context.Background(), Spec{
				Client:             client,
				Prompt:             "go on",
				History:            history,
				WorkDir:            t.TempDir(),
				Policy:             model.ToolPolicy{Allow: []string{model.CapFSRead}},
				ContextWindow:      1_000_000,
				PriorContextTokens: 800_000,
				CompactSettings:    compaction.Settings{KeepRecentTokens: tc.keep},
				Summarize:          withSummary(client),
			}, func(ev Event) {
				if ev.Kind == EventCompacted {
					compacted = append(compacted, ev)
				}
			})
			if len(compacted) == 0 {
				t.Fatalf("KeepRecentTokens=%d must still compact at 80%% of the window", tc.keep)
			}
			if tc.keep > 0 {
				// keepBudget 5000 unscaled: the kept tail stays about that size,
				// so the pass must keep a substantial part of the 60k history
				// rather than collapse to the newest exchange.
				if compacted[0].SummaryTokens < 4000 {
					t.Fatalf("an explicit keep budget must not be scaled down: after=%d", compacted[0].SummaryTokens)
				}
			}
		})
	}
}

// The window-derived budget is clamped to at least 1 estimated token. Without
// the clamp a conversation whose measured count is orders of magnitude above
// the estimate scales the budget to 0, and 0 is the "cannot compact" value the
// split functions bail on — the pass would silently stop firing.
func TestCompactionBudget_ClampsScaledKeepToAtLeastOne(t *testing.T) {
	r := &runner{
		spec: Spec{
			ContextWindow: 100, // KeepBudget(100) = 40, scaled down below 1
		},
		messages: manyTurns(2, 100),
		measured: 1_000_000, // measured >> estimate → scale ≈ 0
	}
	r.measuredAt = len(r.messages)

	keep, excess := r.compactionBudget("")
	if keep != 1 {
		t.Fatalf("a scaled keep budget below 1 must clamp to 1, got %d", keep)
	}
	if excess <= 0 {
		t.Fatalf("the conversation is far over the window, excess must be positive, got %d", excess)
	}
}
