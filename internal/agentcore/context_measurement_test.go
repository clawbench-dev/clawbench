package agentcore

import (
	"context"
	"errors"
	"strings"
	"testing"

	"clawbench/internal/agentcore/llm"
	"clawbench/internal/model"
)

// errTooLong stands for the provider's "prompt is too long" rejection: the
// round fails and the turn ends with an error event instead of a terminal one.
var errTooLong = errors.New("prompt is too long")

// usageRound answers with text and a provider-measured prompt size.
//
// The numbers matter more than the reply: they are what the engine anchors its
// context size on.
func usageRound(text string, promptTokens int) func(llm.Request) []llm.Event {
	return func(llm.Request) []llm.Event {
		return []llm.Event{
			{Kind: llm.KindText, Text: text},
			{Kind: llm.KindUsage, Usage: &llm.Usage{
				InputTokens: promptTokens, OutputTokens: 5, PromptTotal: promptTokens,
			}},
			{Kind: llm.KindDone},
		}
	}
}

// TestRun_UsageCarriesTheRestOfTheProvidersReport pins that everything the
// provider reports survives the engine's per-round accumulation: thinking
// tokens, the responding model, the request id and the finish reason. The
// engine used to sum only input/output/cache, so the message detail modal had
// nothing to show for a built-in turn.
func TestRun_UsageCarriesTheRestOfTheProvidersReport(t *testing.T) {
	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		func(llm.Request) []llm.Event {
			return []llm.Event{
				{Kind: llm.KindText, Text: "ok"},
				{Kind: llm.KindUsage, Usage: &llm.Usage{
					InputTokens: 100, OutputTokens: 40, PromptTotal: 100,
					CacheReadTokens: 60, CacheWriteTokens: 5, ThoughtTokens: 12,
					ResponseModelID: "gpt-x-2025", RequestID: "resp-1", FinishReason: "stop",
				}},
				{Kind: llm.KindDone},
			}
		},
	}}

	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:        client,
		Prompt:        "hi",
		WorkDir:       t.TempDir(),
		ContextWindow: 1000,
	}))
	if terminal.Kind != EventDone {
		t.Fatalf("expected done, got %v (%v)", terminal.Kind, terminal.Err)
	}
	u := terminal.TotalUsage
	if u.ThoughtTokens != 12 {
		t.Fatalf("thinking tokens dropped: %+v", u)
	}
	if u.ResponseModelID != "gpt-x-2025" || u.RequestID != "resp-1" || u.FinishReason != "stop" {
		t.Fatalf("response identity dropped: %+v", u)
	}
}

// TestRun_UsageIdentityKeepsTheLastRound pins that the identity fields describe
// the LAST round, not the first: a gateway may route round 1 to one model and
// round 2 to another, and the modal must name the one that wrote the reply.
func TestRun_UsageIdentityKeepsTheLastRound(t *testing.T) {
	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		func(llm.Request) []llm.Event {
			return []llm.Event{
				{Kind: llm.KindUsage, Usage: &llm.Usage{
					InputTokens: 10, PromptTotal: 10, ResponseModelID: "first-model", RequestID: "r1",
				}},
				{Kind: llm.KindToolCallStart, ToolCall: &llm.ToolCall{ID: "c1", Name: "no_such_tool"}},
				{Kind: llm.KindDone},
			}
		},
		func(llm.Request) []llm.Event {
			return []llm.Event{
				{Kind: llm.KindText, Text: "done"},
				{Kind: llm.KindUsage, Usage: &llm.Usage{
					InputTokens: 20, PromptTotal: 20, ResponseModelID: "second-model", RequestID: "r2",
				}},
				{Kind: llm.KindDone},
			}
		},
	}}

	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:        client,
		Prompt:        "hi",
		WorkDir:       t.TempDir(),
		ContextWindow: 1000,
	}))
	u := terminal.TotalUsage
	if u.ResponseModelID != "second-model" || u.RequestID != "r2" {
		t.Fatalf("identity must describe the last round, got %+v", u)
	}
	if u.InputTokens != 30 {
		t.Fatalf("counters must still sum across rounds, got %d", u.InputTokens)
	}
}

// TestRun_ContextTokensUsesMeasuredPrompt pins the fix for the reported defect:
// the panel showed 45% of a 1,000,000-token window for a session the provider
// was already rejecting at 1,049,910 tokens, because the number was a
// character-based estimate of the whole conversation.
//
// The provider's own count must win, and it must still be usable as a
// percentage.
func TestRun_ContextTokensUsesMeasuredPrompt(t *testing.T) {
	const measured = 1_049_910
	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		usageRound("ok", measured),
	}}

	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:        client,
		Prompt:        "hi",
		WorkDir:       t.TempDir(),
		ContextWindow: 1_000_000,
	}))

	if terminal.Kind != EventDone {
		t.Fatalf("expected done, got %v (%v)", terminal.Kind, terminal.Err)
	}
	// The provider counted the prompt; the reply appended after it is the only
	// thing the engine adds on its own, so the reported size is at least the
	// measurement.
	if terminal.ContextTokens < measured {
		t.Fatalf("the measured prompt must be reported, got %d (want >= %d)",
			terminal.ContextTokens, measured)
	}
	// It must be close to the measurement, not the estimate: the estimate for
	// this tiny conversation is a few hundred tokens.
	if terminal.ContextTokens > measured+2000 {
		t.Fatalf("the delta must stay small, got %d for a measured %d",
			terminal.ContextTokens, measured)
	}
}

// TestRun_UsageEventCarriesContextSizePerRound pins the fix for the second
// reported defect: a session whose turns all ended abnormally had ZERO usage
// rows, so the next turn started with no measurement at all.
//
// A turn that is interrupted (a server restart) or rejected (an over-long
// prompt) never emits its terminal frame, and the terminal frame was the only
// place the context size was ever reported. So the size must ride every round's
// usage event, not just the end of the turn.
func TestRun_UsageEventCarriesContextSizePerRound(t *testing.T) {
	const measured = 900_000
	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		// Round 1: measured, then asks for a tool.
		func(llm.Request) []llm.Event {
			return []llm.Event{
				{Kind: llm.KindText, Text: "reading"},
				{Kind: llm.KindUsage, Usage: &llm.Usage{InputTokens: measured, PromptTotal: measured}},
				{Kind: llm.KindToolCallStart, ToolCall: &llm.ToolCall{ID: "c1", Name: "read"}},
				{Kind: llm.KindToolCallDelta, ToolCall: &llm.ToolCall{Arguments: `{"path":"a.txt"}`}},
				{Kind: llm.KindDone},
			}
		},
		// Round 2 fails: the provider rejects the prompt. The turn ends with an
		// error event, so the terminal frame never carries the size — whatever
		// round 1 reported is all the caller can persist.
		func(llm.Request) []llm.Event {
			return []llm.Event{
				{Kind: llm.KindError, Err: errTooLong},
			}
		},
	}}

	root := t.TempDir()
	writeFile(t, root, "body")

	var usageSizes []int
	for ev := range Run(context.Background(), Spec{
		Client:        client,
		Prompt:        "go",
		WorkDir:       root,
		Policy:        model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow: 1_000_000,
	}) {
		if ev.Kind == EventUsage {
			usageSizes = append(usageSizes, ev.ContextTokens)
		}
	}

	if len(usageSizes) == 0 {
		t.Fatal("every round's usage event must report the context size")
	}
	if usageSizes[0] < measured {
		t.Fatalf("the round's measured prompt must be reported, got %d (want >= %d)",
			usageSizes[0], measured)
	}
}

// TestRun_UsageEventReportsWindow pins that the window rides the per-round
// event too: without it the caller cannot turn the size into a percentage, and
// the frame is dropped (see the translator).
func TestRun_UsageEventReportsWindow(t *testing.T) {
	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		usageRound("ok", 5000),
	}}

	var window int
	for ev := range Run(context.Background(), Spec{
		Client:        client,
		Prompt:        "hi",
		WorkDir:       t.TempDir(),
		ContextWindow: 128_000,
	}) {
		if ev.Kind == EventUsage {
			window = ev.WindowTokens
		}
	}

	if window != 128_000 {
		t.Fatalf("the per-round usage event must carry the window, got %d", window)
	}
}

// TestRun_ForceCompactCompactsBelowTheThreshold pins the manual "/compact"
// path: the user asked for it, so it must run even when the size gate would
// say the conversation still fits.
//
// Without this there was no way to compact a built-in session that sits under
// the 75% threshold while the endpoint is already refusing its prompt
// (measured: 662,619 estimated against a 1,000,000 window, provider rejecting
// at 1,049,382). The command only existed for ACP agents.
//
// The window is set so the conversation sits UNDER the trigger (75%) but OVER
// the keep budget (40%): that is the band the forced path exists for. Above the
// trigger the automatic gate would already have compacted.
func TestRun_ForceCompactCompactsBelowTheThreshold(t *testing.T) {
	client := &summaryClient{
		rounds:         []func(llm.Request) []llm.Event{textRound("done")},
		summaryReplies: []string{"SUMMARY OF EVERYTHING"},
	}

	// manyTurns(20, 400) is ~4.3k estimated tokens.
	//   trigger    = 0.75 * 8000 = 6000  (above the conversation: gate is quiet)
	//   keepBudget = 0.40 * 8000 = 3200  (below it: folding can make progress)
	const window = 8000

	var compacted []Event
	_, _ = RunSync(context.Background(), Spec{
		Client:        client,
		Prompt:        "/compact",
		History:       manyTurns(20, 400),
		WorkDir:       t.TempDir(),
		Policy:        model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow: window,
		ForceCompact:  true,
		Summarize:     withSummary(client),
	}, func(ev Event) {
		if ev.Kind == EventCompacted {
			compacted = append(compacted, ev)
		}
	})

	if len(compacted) == 0 {
		t.Fatal("a forced compaction must run even below the size threshold")
	}
	if client.summaryCount() == 0 {
		t.Fatal("the forced compaction must reach the summarizer")
	}
}

// TestRun_ForceCompactIsOffByDefault pins the other direction: an ordinary turn
// must not compact a conversation that fits. Without this, every turn would pay
// for a summary call.
func TestRun_ForceCompactIsOffByDefault(t *testing.T) {
	client := &summaryClient{
		rounds:         []func(llm.Request) []llm.Event{textRound("ok")},
		summaryReplies: []string{"SUMMARY"},
	}

	_, _ = RunSync(context.Background(), Spec{
		Client:        client,
		Prompt:        "hi",
		History:       manyTurns(2, 100),
		WorkDir:       t.TempDir(),
		Policy:        model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow: 10_000_000,
	}, nil)

	if client.summaryCount() != 0 {
		t.Fatal("an ordinary turn must not compact a conversation that fits")
	}
}

// TestRun_ForceCompactEndsTheTurn pins that "/compact" is a COMMAND, not a
// prompt: after compacting, the turn ends and no model round runs.
//
// Without this the agent read the literal text "/compact" as its task and
// started working — a user who sent /compact got 800 tool calls in reply. An
// ACP agent behaves the same way: its /compact is a command, and the turn ends
// when the command is done.
func TestRun_ForceCompactEndsTheTurn(t *testing.T) {
	client := &summaryClient{
		rounds:         []func(llm.Request) []llm.Event{textRound("must never be reached")},
		summaryReplies: []string{"SUMMARY"},
	}

	var done Event
	_, _ = RunSync(context.Background(), Spec{
		Client:        client,
		Prompt:        "/compact",
		History:       manyTurns(20, 400),
		WorkDir:       t.TempDir(),
		Policy:        model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow: 8000,
		ForceCompact:  true,
		Summarize:     withSummary(client),
	}, func(ev Event) {
		if ev.Kind == EventDone {
			done = ev
		}
	})

	if done.Kind != EventDone {
		t.Fatalf("the run must finish normally, got %v (%v)", done.Kind, done.Err)
	}
	if client.summaryCount() == 0 {
		t.Fatal("the forced compaction must reach the summarizer")
	}
	if len(client.roundRequests) != 0 {
		t.Fatalf("the command must not run a model round, got %d", len(client.roundRequests))
	}
}

// TestRun_ForceCompactStillReportsTheSize pins that the terminal event of a
// /compact turn still carries the context size: the panel reads it, and after
// a compaction the number has just dropped — that is exactly what the user is
// watching for.
func TestRun_ForceCompactStillReportsTheSize(t *testing.T) {
	client := &summaryClient{
		rounds:         []func(llm.Request) []llm.Event{textRound("unused")},
		summaryReplies: []string{"SUMMARY"},
	}

	var done Event
	_, _ = RunSync(context.Background(), Spec{
		Client:        client,
		Prompt:        "/compact",
		History:       manyTurns(20, 400),
		WorkDir:       t.TempDir(),
		Policy:        model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow: 8000,
		ForceCompact:  true,
		Summarize:     withSummary(client),
	}, func(ev Event) {
		if ev.Kind == EventDone {
			done = ev
		}
	})

	if done.ContextTokens <= 0 || done.WindowTokens != 8000 {
		t.Fatalf("a known window must report the size, got %d/%d",
			done.ContextTokens, done.WindowTokens)
	}
	// The summary replaced most of the conversation, so the reported size must
	// be well below the pre-compaction estimate.
	if done.ContextTokens >= 4000 {
		t.Fatalf("the size must reflect the compaction, got %d", done.ContextTokens)
	}
}

// TestRun_ForceCompactReportsNothingToCompact pins the reported defect: a
// /compact on a conversation that already fits the keep budget folded nothing,
// so no event was emitted at all — and a /compact turn runs no model round, so
// the assistant bubble stayed empty and the executor stamped "AI returned no
// content" on it.
//
// Measured on the reported session: window 1,000,000 → keep budget 400,000,
// while the whole replayed conversation estimated 146,448. Nothing to fold, so
// nothing came back.
func TestRun_ForceCompactReportsNothingToCompact(t *testing.T) {
	client := &summaryClient{
		rounds:         []func(llm.Request) []llm.Event{textRound("unused")},
		summaryReplies: []string{"SUMMARY"},
	}

	var compacted []Event
	_, _ = RunSync(context.Background(), Spec{
		Client:  client,
		Prompt:  "/compact",
		History: manyTurns(4, 200), // tiny: far inside the keep budget
		WorkDir: t.TempDir(),
		Policy:  model.ToolPolicy{Allow: []string{model.CapFSRead}},
		// keep budget = 0.4 * 1,000,000 = 400,000, conversation ~1k.
		ContextWindow: 1_000_000,
		ForceCompact:  true,
		Summarize:     withSummary(client),
	}, func(ev Event) {
		if ev.Kind == EventCompacted {
			compacted = append(compacted, ev)
		}
	})

	if len(compacted) != 1 {
		t.Fatalf("a /compact with nothing to fold must still report it, got %d events", len(compacted))
	}
	if compacted[0].Dropped != 0 {
		t.Fatalf("nothing was folded, so Dropped must be 0, got %d", compacted[0].Dropped)
	}
	if compacted[0].Summary != "" {
		t.Fatalf("nothing was folded, so there is no summary, got %q", compacted[0].Summary)
	}
	if client.summaryCount() != 0 {
		t.Fatalf("nothing to fold must not spend a summarizer call, got %d", client.summaryCount())
	}
}

// TestRun_ForceCompactUnknownWindowStillReports pins the same requirement on
// the other early return: an unknown window cannot compact, and ending the turn
// silently leaves the bubble empty.
func TestRun_ForceCompactUnknownWindowStillReports(t *testing.T) {
	client := &summaryClient{
		rounds:         []func(llm.Request) []llm.Event{textRound("unused")},
		summaryReplies: []string{"SUMMARY"},
	}

	var compacted int
	_, _ = RunSync(context.Background(), Spec{
		Client:       client,
		Prompt:       "/compact",
		History:      manyTurns(6, 200),
		WorkDir:      t.TempDir(),
		Policy:       model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ForceCompact: true,
		// ContextWindow deliberately 0 (unknown).
	}, func(ev Event) {
		if ev.Kind == EventCompacted {
			compacted++
		}
	})

	if compacted != 1 {
		t.Fatalf("an unknown window must still report that nothing was compacted, got %d", compacted)
	}
	if client.summaryCount() != 0 {
		t.Fatal("an unknown window must not compact, even when forced")
	}
}

// TestRun_ForceCompactNeedsAWindow pins the fail-safe direction: an unknown
// window means no compaction at all (the same rule the automatic gate follows),
// so a forced command on an unknown-window model is a no-op rather than a
// conversation silently summarized away.
func TestRun_ForceCompactNeedsAWindow(t *testing.T) {
	client := &summaryClient{
		rounds:         []func(llm.Request) []llm.Event{textRound("ok")},
		summaryReplies: []string{"SUMMARY"},
	}

	_, _ = RunSync(context.Background(), Spec{
		Client:       client,
		Prompt:       "/compact",
		History:      manyTurns(6, 200),
		WorkDir:      t.TempDir(),
		Policy:       model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ForceCompact: true,
		// ContextWindow deliberately 0 (unknown).
	}, nil)

	if client.summaryCount() != 0 {
		t.Fatal("an unknown window must not compact, even when forced")
	}
}

// TestRun_ContextTokensCountsOnlyTheDeltaAfterMeasurement pins the anchor
// arithmetic: what the provider counted stays exact, and only the messages
// appended since are estimated.
//
// Without the anchor the whole conversation is re-estimated every time, which
// is the direction that under-counts a tool-heavy transcript.
func TestRun_ContextTokensCountsOnlyTheDeltaAfterMeasurement(t *testing.T) {
	big := strings.Repeat("x", 4000) // ~1000 estimated tokens as a tool result
	root := t.TempDir()
	writeFile(t, root, big)

	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		// Round 1: measured at a fixed number, then asks for a big file.
		func(llm.Request) []llm.Event {
			return []llm.Event{
				{Kind: llm.KindText, Text: "reading"},
				{Kind: llm.KindUsage, Usage: &llm.Usage{InputTokens: 500_000, PromptTotal: 500_000}},
				{Kind: llm.KindToolCallStart, ToolCall: &llm.ToolCall{ID: "c1", Name: "read"}},
				{Kind: llm.KindToolCallDelta, ToolCall: &llm.ToolCall{Arguments: `{"path":"a.txt"}`}},
				{Kind: llm.KindDone},
			}
		},
		usageRound("done", 0), // no usage reported: the anchor must still work
	}}

	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:        client,
		Prompt:        "read it",
		WorkDir:       root,
		Policy:        model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow: 2_000_000,
	}))

	if terminal.Kind != EventDone {
		t.Fatalf("expected done, got %v (%v)", terminal.Kind, terminal.Err)
	}
	// The measurement plus the ~1000-token tool result and the replies. The
	// estimate of this conversation is far smaller than the measurement, so a
	// value below it means the anchor was dropped.
	if terminal.ContextTokens < 500_000 {
		t.Fatalf("the anchor must survive the tool round, got %d", terminal.ContextTokens)
	}
	if terminal.ContextTokens > 520_000 {
		t.Fatalf("only the delta may be estimated, got %d", terminal.ContextTokens)
	}
}

// TestRun_TurnStartGateUsesPriorMeasurement pins the turn-boundary half of the
// fix: the engine has no measurement of its own until a round returns, so the
// gate that runs BEFORE the first request must use the size the previous turn
// ended at — otherwise a conversation already over the window is replayed once
// more and the request fails with the provider's own error.
func TestRun_TurnStartGateUsesPriorMeasurement(t *testing.T) {
	client := &summaryClient{
		rounds:         []func(llm.Request) []llm.Event{textRound("ok")},
		summaryReplies: []string{"SUMMARY OF EVERYTHING"},
	}

	var compacted []Event
	_, _ = RunSync(context.Background(), Spec{
		Client:  client,
		Prompt:  "next",
		History: manyTurns(4, 200),
		WorkDir: t.TempDir(),
		Policy:  model.ToolPolicy{Allow: []string{model.CapFSRead}},
		// The estimate of this history is a few thousand tokens — nowhere near
		// the trigger. The prior measurement is what makes it overflow.
		ContextWindow:      10_000,
		PriorContextTokens: 900_000,
		Summarize:          withSummary(client),
	}, func(ev Event) {
		if ev.Kind == EventCompacted {
			compacted = append(compacted, ev)
		}
	})

	if len(compacted) == 0 {
		t.Fatal("a prior measurement over the window must trigger compaction before the first request")
	}
	if client.summaryCount() == 0 {
		t.Fatal("the compaction must reach the summarizer")
	}
}

// TestRun_PriorMeasurementDoesNotOverrideTheEstimateDown pins the direction:
// the prior number is a FLOOR, not a replacement. A conversation that already
// fits must not be compacted because a stale measurement says it does not.
func TestRun_PriorMeasurementDoesNotOverrideTheEstimateDown(t *testing.T) {
	client := &summaryClient{rounds: []func(llm.Request) []llm.Event{textRound("ok")}}

	_, _ = RunSync(context.Background(), Spec{
		Client:             client,
		Prompt:             "hi",
		History:            manyTurns(2, 100),
		WorkDir:            t.TempDir(),
		Policy:             model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow:      1_000_000,
		PriorContextTokens: 10,
	}, nil)

	if client.summaryCount() != 0 {
		t.Fatal("a tiny prior measurement must not trigger compaction")
	}
}

// TestRun_CompactionKeepsTheMeasurementUsable pins that a compaction pass
// re-bases the anchor instead of throwing it away: after folding, the reported
// size must still be on the measured scale and must have shrunk, so the panel
// and the next gate agree.
//
// The failure it forbids: dropping the anchor on a rewrite makes the panel fall
// back to the character-based estimate — the very number that read 45% for a
// prompt the provider was rejecting.
func TestRun_CompactionKeepsTheMeasurementUsable(t *testing.T) {
	big := strings.Repeat("x", 40000) // ~10k estimated tokens per read
	root := t.TempDir()
	writeFile(t, root, big)

	rounds := []func(llm.Request) []llm.Event{
		// Round 1: the provider measures the prompt far over the window and the
		// model asks for a large read.
		func(llm.Request) []llm.Event {
			return []llm.Event{
				{Kind: llm.KindText, Text: "reading"},
				{Kind: llm.KindUsage, Usage: &llm.Usage{InputTokens: 900_000, PromptTotal: 900_000}},
				{Kind: llm.KindToolCallStart, ToolCall: &llm.ToolCall{ID: "c1", Name: "read"}},
				{Kind: llm.KindToolCallDelta, ToolCall: &llm.ToolCall{Arguments: `{"path":"a.txt"}`}},
				{Kind: llm.KindDone},
			}
		},
		textRound("done"),
	}
	client := &summaryClient{rounds: rounds, summaryReplies: []string{"SUMMARY"}}

	var done Event
	var compacted int
	_, _ = RunSync(context.Background(), Spec{
		Client:        client,
		Prompt:        "go",
		History:       manyTurns(20, 2000),
		WorkDir:       root,
		Policy:        model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow: 100_000,
		Summarize:     withSummary(client),
	}, func(ev Event) {
		switch ev.Kind {
		case EventCompacted:
			compacted++
		case EventDone:
			done = ev
		}
	})

	if compacted == 0 {
		t.Fatal("a measured 900k prompt over a 100k window must compact")
	}
	// The provider's measurement is the scale; compaction folded most of the
	// conversation away, so the reported size must be far below it. A dropped
	// anchor would report the tiny estimate instead, which is the bug this
	// change is about.
	if done.ContextTokens <= 0 {
		t.Fatalf("a known window must report a size, got %d", done.ContextTokens)
	}
	if done.ContextTokens >= 900_000 {
		t.Fatalf("compaction must shrink the reported size, got %d", done.ContextTokens)
	}
}

// TestUsage_PromptSize pins the per-protocol arithmetic behind the anchor.
func TestUsage_PromptSize(t *testing.T) {
	tests := []struct {
		name string
		u    llm.Usage
		want int
	}{
		{
			"explicit total wins",
			llm.Usage{InputTokens: 1, PromptTotal: 1234},
			1234,
		},
		{
			"openai input already includes the cache",
			llm.Usage{InputTokens: 1000, CacheReadTokens: 800},
			1000,
		},
		{
			"anthropic input excludes the cache",
			llm.Usage{InputTokens: 200, CacheReadTokens: 800, CacheWriteTokens: 50},
			1050,
		},
		{
			"nothing reported",
			llm.Usage{},
			0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.u.PromptSize(); got != tc.want {
				t.Fatalf("PromptSize() = %d, want %d", got, tc.want)
			}
		})
	}
}
