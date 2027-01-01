package agentcore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"clawbench/internal/agentcore/compaction"
	"clawbench/internal/agentcore/llm"
	"clawbench/internal/model"
)

// TestRun_CompactionDisabledBySettings pins chat.compaction.enabled=false: the
// automatic gate must not fire, while the conversation still runs.
func TestRun_CompactionDisabledBySettings(t *testing.T) {
	client := &summaryClient{
		rounds:         []func(llm.Request) []llm.Event{textRound("answered")},
		summaryReplies: []string{"SUMMARY"},
	}
	terminal, kinds := collect(t, Run(context.Background(), Spec{
		Client:          client,
		Prompt:          "hi",
		History:         manyTurns(20, 2000),
		WorkDir:         t.TempDir(),
		Policy:          model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow:   8000,
		CompactSettings: compaction.Settings{Disabled: true},
		Summarize:       withSummary(client),
	}))
	if terminal.Kind != EventDone {
		t.Fatalf("the turn must still finish, got %v (%v)", terminal.Kind, terminal.Err)
	}
	if client.summaryCount() != 0 || containsKind(kinds, EventCompacted) {
		t.Fatal("disabled compaction must not summarize or report a compaction")
	}
}

// TestRun_ForceCompactWorksWhileAutomaticIsOff pins that the switch only gates
// AUTOMATIC compaction: a manual /compact still compacts.
func TestRun_ForceCompactWorksWhileAutomaticIsOff(t *testing.T) {
	client := &summaryClient{
		rounds:         []func(llm.Request) []llm.Event{textRound("must not be called")},
		summaryReplies: []string{"SUMMARY"},
	}
	events := collectCompacted(t, Spec{
		Client:          client,
		Prompt:          "/compact",
		History:         manyTurns(20, 400),
		WorkDir:         t.TempDir(),
		Policy:          model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow:   8000,
		ForceCompact:    true,
		CompactSettings: compaction.Settings{Disabled: true},
		Summarize:       withSummary(client),
	})
	if len(events) == 0 {
		t.Fatal("a manual /compact must work even with automatic compaction off")
	}
}

// TestRun_OverflowRecoveryRespectsTheSwitch pins that turning automatic
// compaction off also stops the overflow recovery path: it is automatic
// compaction too, and the settings text says the switch turns it off.
func TestRun_OverflowRecoveryRespectsTheSwitch(t *testing.T) {
	refuse := func(llm.Request) []llm.Event {
		return []llm.Event{
			{Kind: llm.KindError, Err: &llm.HTTPError{Status: 400, Body: `{"error":{"message":"prompt is too long: 1049015 tokens > 1048576 maximum"}}`}},
		}
	}
	client := &summaryClient{
		rounds:         []func(llm.Request) []llm.Event{refuse},
		summaryReplies: []string{"SUMMARY"},
	}
	terminal, kinds := collect(t, Run(context.Background(), Spec{
		Client:          client,
		Prompt:          "hi",
		History:         manyTurns(20, 2000),
		WorkDir:         t.TempDir(),
		Policy:          model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow:   10_000_000,
		CompactSettings: compaction.Settings{Disabled: true},
		Summarize:       withSummary(client),
	}))
	if containsKind(kinds, EventCompacted) || client.summaryCount() != 0 {
		t.Fatal("overflow recovery must not compact when automatic compaction is off")
	}
	if terminal.Kind != EventError {
		t.Fatalf("the provider's refusal must surface as the turn error, got %v", terminal.Kind)
	}
}

// TestRun_CompactInstructionsReachTheSummarizer pins that the words after
// "/compact" ride into the summary request as focus (pi's customInstructions).
func TestRun_CompactInstructionsReachTheSummarizer(t *testing.T) {
	client := &summaryClient{
		rounds:         []func(llm.Request) []llm.Event{textRound("ok")},
		summaryReplies: []string{"SUMMARY"},
	}
	var got []SummaryRequest
	_, _ = RunSync(context.Background(), Spec{
		Client:              client,
		Prompt:              "/compact keep the API notes",
		History:             manyTurns(20, 2000),
		WorkDir:             t.TempDir(),
		Policy:              model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow:       8000,
		ForceCompact:        true,
		CompactInstructions: "keep the API notes",
		Summarize: func(_ context.Context, req SummaryRequest) (SummaryResult, error) {
			got = append(got, req)
			return SummaryResult{Text: "SUMMARY"}, nil
		},
	}, nil)
	if len(got) == 0 {
		t.Fatal("a forced compaction must reach the summarizer")
	}
	if got[0].Focus != "keep the API notes" {
		t.Fatalf("the focus must reach the summarizer, got %q", got[0].Focus)
	}
	if got[0].Kind != SummarizeInitial {
		t.Fatalf("the first compaction must be SummarizeInitial, got %q", got[0].Kind)
	}
}

// TestRun_SummaryUsageIsCounted pins that the tokens a summary call spends are
// folded into the turn's ledger instead of vanishing.
func TestRun_SummaryUsageIsCounted(t *testing.T) {
	client := &summaryClient{
		rounds: []func(llm.Request) []llm.Event{textRound("ok")},
	}
	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:        client,
		Prompt:        "go",
		History:       manyTurns(20, 2000),
		WorkDir:       t.TempDir(),
		Policy:        model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow: 8000,
		Summarize: func(context.Context, SummaryRequest) (SummaryResult, error) {
			return SummaryResult{
				Text:  "SUMMARY",
				Usage: llm.Usage{InputTokens: 700, OutputTokens: 300},
			}, nil
		},
	}))
	if terminal.TotalUsage.InputTokens < 700 || terminal.TotalUsage.OutputTokens < 300 {
		t.Fatalf("the summary call's usage must be in the turn ledger, got %+v", terminal.TotalUsage)
	}
}

// TestRun_SplitTurnUsesTheTurnPrefixPrompt pins pi's split turn: when the
// CURRENT turn alone exceeds the keep budget (many tool rounds, no new user
// message), the cut lands INSIDE that turn, the earlier part of it is
// summarized with the turn-prefix kind and merged into the history summary,
// and the conversation actually SHRINKS.
func TestRun_SplitTurnUsesTheTurnPrefixPrompt(t *testing.T) {
	body := strings.Repeat("x", 400) // ~100 tokens per tool result
	root := t.TempDir()
	writeFile(t, root, body)

	const rounds = 24
	script := make([]func(llm.Request) []llm.Event, 0, rounds+1)
	for i := range rounds {
		script = append(script, toolRound(fmt.Sprintf("c%d", i), "read", `{"path":"a.txt"}`))
	}
	script = append(script, textRound("final"))
	client := &summaryClient{rounds: script}

	var kinds []SummarizeKind
	events := collectCompacted(t, Spec{
		Client:        client,
		Prompt:        "read it a few times",
		WorkDir:       root,
		Policy:        model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow: 4000,
		Summarize: func(_ context.Context, req SummaryRequest) (SummaryResult, error) {
			kinds = append(kinds, req.Kind)
			if req.Kind == SummarizeTurnPrefix {
				return SummaryResult{Text: "PREFIX SUMMARY"}, nil
			}
			return SummaryResult{Text: "HISTORY SUMMARY"}, nil
		},
	})
	if len(events) == 0 {
		t.Fatal("an oversized turn must be compacted")
	}
	var sawPrefix bool
	for _, k := range kinds {
		if k == SummarizeTurnPrefix {
			sawPrefix = true
		}
	}
	if !sawPrefix {
		t.Fatalf("a split turn must summarize its prefix with SummarizeTurnPrefix, got kinds %v", kinds)
	}
	if !strings.Contains(events[0].Summary, "PREFIX SUMMARY") {
		t.Fatalf("the turn-prefix summary must be merged into the summary, got %q", events[0].Summary)
	}
	if events[0].Dropped == 0 {
		t.Fatalf("a split-turn compaction must report dropped messages, got %d", events[0].Dropped)
	}
}

// TestRun_SplitTurnKeepsThePreviousSummary pins the data-loss bug a split turn
// had: when the conversation before this turn held only the stored summary,
// the history-side summarize() call gets an empty conversation and returns "",
// and the old code then replaced the stored summary with the turn-prefix text
// alone — the previous summary vanished.
func TestRun_SplitTurnKeepsThePreviousSummary(t *testing.T) {
	big := strings.Repeat("x", 40000)
	root := t.TempDir()
	writeFile(t, root, big)

	client := &summaryClient{
		rounds: []func(llm.Request) []llm.Event{
			toolRound("c1", "read", `{"path":"a.txt"}`),
			textRound("final"),
		},
		summaryReplies: []string{"SUMMARY"},
	}
	events := collectCompacted(t, Spec{
		Client:        client,
		Prompt:        "read the file",
		PriorSummary:  "OLD SUMMARY TEXT",
		WorkDir:       root,
		Policy:        model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow: 4000,
		Summarize: func(_ context.Context, req SummaryRequest) (SummaryResult, error) {
			if req.Kind == SummarizeTurnPrefix {
				return SummaryResult{Text: "PREFIX SUMMARY"}, nil
			}
			return SummaryResult{Text: "HISTORY SUMMARY"}, nil
		},
	})
	if len(events) == 0 {
		t.Fatal("an oversized turn must be compacted")
	}
	if !strings.Contains(events[0].Summary, "OLD SUMMARY TEXT") {
		t.Fatalf("the previous summary must survive a split turn, got %q", events[0].Summary)
	}
	if !strings.Contains(events[0].Summary, "PREFIX SUMMARY") {
		t.Fatalf("the turn-prefix summary must also be present, got %q", events[0].Summary)
	}
}

// TestRun_SplitTurnAbandonsWhenThePrefixSummaryFails pins the no-silent-loss
// rule: a failed turn-prefix summary must leave the conversation untouched
// instead of dropping the prefix messages from both the summary and the tail.
func TestRun_SplitTurnAbandonsWhenThePrefixSummaryFails(t *testing.T) {
	big := strings.Repeat("x", 40000)
	root := t.TempDir()
	writeFile(t, root, big)

	client := &summaryClient{
		rounds: []func(llm.Request) []llm.Event{
			toolRound("c1", "read", `{"path":"a.txt"}`),
			textRound("final"),
		},
		summaryReplies: []string{"SUMMARY"},
	}
	var prefixFailed bool
	events := collectCompacted(t, Spec{
		Client:        client,
		Prompt:        "read the file",
		WorkDir:       root,
		Policy:        model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow: 4000,
		Summarize: func(_ context.Context, req SummaryRequest) (SummaryResult, error) {
			if req.Kind == SummarizeTurnPrefix {
				prefixFailed = true
				return SummaryResult{}, errors.New("prefix summarizer exploded")
			}
			return SummaryResult{Text: "HISTORY SUMMARY"}, nil
		},
	})
	if !prefixFailed {
		t.Fatal("the turn-prefix summarizer must have been called")
	}
	if len(events) != 0 {
		t.Fatalf("a failed turn-prefix summary must abandon the pass, got %d compaction(s): %+v", len(events), events)
	}
}

// TestRun_RecoverableTruncationCompactsThenContinues pins pi's
// isRecoverableLength path: a reply cut off BELOW the requested output cap is
// context pressure, so the run compacts and asks the model to carry on instead
// of just appending a continuation prompt.
//
// The history is sized so the TURN-START gate stays quiet (under 75% of the
// window) — otherwise the compaction would have happened before the truncation
// and the assertion would pass even with the recovery path removed.
func TestRun_RecoverableTruncationCompactsThenContinues(t *testing.T) {
	truncatedBelowCap := func(llm.Request) []llm.Event {
		return []llm.Event{
			{Kind: llm.KindText, Text: "half an answer"},
			{Kind: llm.KindUsage, Usage: &llm.Usage{InputTokens: 500, OutputTokens: 50}},
			{Kind: llm.KindDone, Truncated: true},
		}
	}
	client := &summaryClient{
		rounds: []func(llm.Request) []llm.Event{
			truncatedBelowCap,
			textRound("the rest of the answer"),
		},
		summaryReplies: []string{"SUMMARY"},
	}
	// Window 4200: trigger = 75% (3150), keep budget = 40% (1680).
	// Two exchanges of 2000 chars each ≈ 2 × ~500 = ~1000 tokens per exchange,
	// ~2000 total: below the trigger, above the keep budget. The window is
	// sized with headroom over the tool declarations too (they grow with the
	// tool schema): the point is a gate that stays quiet until the truncation.
	terminal, kinds := collect(t, Run(context.Background(), Spec{
		Client:          client,
		Prompt:          "go",
		History:         manyTurns(2, 2000),
		WorkDir:         t.TempDir(),
		Policy:          model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow:   4200,
		MaxOutputTokens: 1000,
		Summarize:       withSummary(client),
	}))
	if terminal.Kind != EventDone {
		t.Fatalf("the run must survive, got %v (%v)", terminal.Kind, terminal.Err)
	}
	idxCompacted := indexOfKind(kinds, EventCompacted)
	idxText := indexOfKind(kinds, EventText)
	if idxCompacted < 0 {
		t.Fatal("a length stop below the cap must trigger a compaction")
	}
	if idxCompacted < idxText {
		t.Fatalf("the compaction must come AFTER the truncated round (compacted at %d, text at %d) — it is the recovery path, not the turn-start gate", idxCompacted, idxText)
	}
	if terminal.StopReason != StopComplete {
		t.Fatalf("expected a normal completion, got %q", terminal.StopReason)
	}
	if client.roundCount() != 2 {
		t.Fatalf("the reply must be continued after compacting, got %d rounds", client.roundCount())
	}
	// The continuation round must carry the nudge, not restart the answer.
	second := client.requestAt(1)
	last := second.Messages[len(second.Messages)-1]
	if last.Role != llm.RoleUser || !strings.Contains(last.Parts[0].Text, "cut off") {
		t.Fatalf("the continuation round must ask the model to carry on, got %+v", last)
	}
}

// indexOfKind returns the first position of kind in kinds, or -1.
func indexOfKind(kinds []EventKind, kind EventKind) int {
	for i, k := range kinds {
		if k == kind {
			return i
		}
	}
	return -1
}

// TestRun_TruncationAtTheCapDoesNotCompact pins the other side: a reply that
// DID use its whole output budget is a small max_tokens, not context pressure,
// so it takes the plain continuation path and compacts nothing.
func TestRun_TruncationAtTheCapDoesNotCompact(t *testing.T) {
	truncatedAtCap := func(llm.Request) []llm.Event {
		return []llm.Event{
			{Kind: llm.KindText, Text: "half an answer"},
			{Kind: llm.KindUsage, Usage: &llm.Usage{InputTokens: 500, OutputTokens: 1000}},
			{Kind: llm.KindDone, Truncated: true},
		}
	}
	client := &summaryClient{
		rounds: []func(llm.Request) []llm.Event{
			truncatedAtCap,
			textRound("the rest of the answer"),
		},
		summaryReplies: []string{"SUMMARY"},
	}
	_, kinds := collect(t, Run(context.Background(), Spec{
		Client:          client,
		Prompt:          "go",
		History:         manyTurns(2, 100),
		WorkDir:         t.TempDir(),
		Policy:          model.ToolPolicy{Allow: []string{model.CapFSRead}},
		ContextWindow:   8000,
		MaxOutputTokens: 1000,
		Summarize:       withSummary(client),
	}))
	// The history is small enough that the turn-start gate stays quiet; what
	// must NOT happen is a compaction triggered by the truncation itself.
	if containsKind(kinds, EventCompacted) {
		t.Fatal("a reply that used its whole output cap must not trigger compaction")
	}
}
