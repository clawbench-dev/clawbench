package compaction

import (
	"fmt"
	"strings"
	"testing"

	"clawbench/internal/agentcore/llm"
)

// userMsg and assistantMsg build single-text-part messages.
func userMsg(text string) llm.Message      { return llm.TextMessage(llm.RoleUser, text) }
func assistantMsg(text string) llm.Message { return llm.TextMessage(llm.RoleAssistant, text) }

// TestEstimateTokens_BiasesUp pins the direction of the estimate's error.
//
// Over-estimating compacts slightly early, which is harmless. Under-estimating
// lets a conversation run past the window, which is a hard API failure mid-turn.
// The bias must therefore always point up.
func TestEstimateTokens_BiasesUp(t *testing.T) {
	if got := EstimateTokens(""); got != 0 {
		t.Fatalf("empty text must be 0 tokens, got %d", got)
	}
	// Latin: roughly one token per four characters. 400 chars ≈ 100 tokens; a
	// real tokenizer gives 80-110, so 100 must not be below the low end.
	got := EstimateTokens(strings.Repeat("abcd", 100))
	if got < 90 {
		t.Fatalf("latin estimate must not be optimistic, got %d for 400 chars", got)
	}
	// CJK: roughly one token per character.
	got = EstimateTokens(strings.Repeat("中文", 100))
	if got < 190 {
		t.Fatalf("CJK estimate must count per character, got %d for 200 chars", got)
	}
}

// TestMessageTokens_CountsToolPayloads pins that tool arguments and results are
// counted. They are where the bulk of a long turn's tokens actually live, so a
// counter that skipped them would never trigger compaction during a tool loop.
func TestMessageTokens_CountsToolPayloads(t *testing.T) {
	big := strings.Repeat("x", 4000)
	msg := llm.Message{Role: llm.RoleTool, Parts: []llm.Part{
		{ToolResult: &llm.ToolResult{CallID: "c1", Parts: []llm.Part{{Text: big}}}},
	}}
	if got := MessageTokens(msg); got < 900 {
		t.Fatalf("a 4000-char tool result must count, got %d tokens", got)
	}

	callMsg := llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
		{ToolCall: &llm.ToolCall{ID: "c1", Name: "write", Arguments: big}},
	}}
	if got := MessageTokens(callMsg); got < 900 {
		t.Fatalf("a 4000-char tool argument must count, got %d tokens", got)
	}
}

// TestMessageTokens_CountsImages pins that an image is not treated as free.
func TestMessageTokens_CountsImages(t *testing.T) {
	msg := llm.Message{Role: llm.RoleUser, Parts: []llm.Part{
		{Image: &llm.Image{MediaType: "image/png", Data: []byte{1}}},
	}}
	if got := MessageTokens(msg); got < 500 {
		t.Fatalf("an image must carry a token estimate, got %d", got)
	}
}

// TestShouldCompact_UnknownWindowNeverCompacts pins the fail-safe direction for
// an unknown model.
//
// A model absent from the catalog is usually a self-hosted endpoint with a
// generous window. Guessing a small one would compact conversations that fit
// perfectly, losing information for no reason.
func TestShouldCompact_UnknownWindowNeverCompacts(t *testing.T) {
	huge := []llm.Message{userMsg(strings.Repeat("x", 100000))}
	if ShouldCompact("", huge, 0) {
		t.Fatal("an unknown window must never trigger compaction")
	}
	if ShouldCompact("", huge, -1) {
		t.Fatal("a negative window must never trigger compaction")
	}
}

// TestShouldCompact_TriggersBeforeTheLimit pins the ratio: compaction must fire
// while there is still room for the turn to run.
func TestShouldCompact_TriggersBeforeTheLimit(t *testing.T) {
	window := 10000
	// 74% full: must NOT compact yet.
	near := []llm.Message{userMsg(strings.Repeat("x", int(float64(window)*0.74)*4))}
	if ShouldCompact("", near, window) {
		t.Fatalf("74%% full must not compact (trigger is %.0f%%)", TriggerRatio*100)
	}
	// 80% full: must compact.
	over := []llm.Message{userMsg(strings.Repeat("x", int(float64(window)*0.80)*4))}
	if !ShouldCompact("", over, window) {
		t.Fatalf("80%% full must compact (trigger is %.0f%%)", TriggerRatio*100)
	}
}

// TestSplitPoint_KeepsRecentExchanges pins the "summary + recent verbatim" rule.
func TestSplitPoint_KeepsRecentExchangesWithinBudget(t *testing.T) {
	msgs := make([]llm.Message, 0, 10)
	for range 5 {
		msgs = append(msgs, userMsg("q"), assistantMsg("a"))
	}
	// Each exchange is exactly 10 tokens. A 25-token budget fits 2 exchanges,
	// so the split lands at the 4th exchange's start (index 6).
	split := SplitPoint(msgs, 25)
	if split != 6 {
		t.Fatalf("expected split at 6 (keeping the newest exchanges that fit), got %d", split)
	}
	if kept := len(msgs[split:]); kept != 4 {
		t.Fatalf("the kept tail must be 2 exchanges (4 messages), got %d messages", kept)
	}

	// A budget large enough for everything keeps the whole conversation.
	if got := SplitPoint(msgs, 1_000_000); got != 0 {
		t.Fatalf("a budget that fits everything must yield 0, got %d", got)
	}
}

// TestSplitPoint_NeverSeparatesToolCallFromResult pins the invariant that makes
// a compacted conversation still valid.
//
// Cutting between an assistant's tool call and the tool result that answers it
// produces a conversation both wire protocols reject outright — the result
// references a call id that is no longer there.
func TestSplitPoint_NeverSeparatesToolCallFromResult(t *testing.T) {
	msgs := []llm.Message{
		userMsg("first question"),
		assistantMsg("first answer"),
		// This exchange contains a full tool round: ask, result, answer.
		userMsg("read the file"),
		{Role: llm.RoleAssistant, Parts: []llm.Part{
			{ToolCall: &llm.ToolCall{ID: "c1", Name: "read", Arguments: `{"path":"a"}`}},
		}},
		{Role: llm.RoleTool, Parts: []llm.Part{
			{ToolResult: &llm.ToolResult{CallID: "c1", Parts: []llm.Part{{Text: "file body"}}}},
		}},
		assistantMsg("the file says X"),
	}

	// A budget that fits only the newest exchange must split at the second
	// exchange's start, never inside it.
	split := SplitPoint(msgs, 15)
	if split != 2 {
		t.Fatalf("expected the split at the second exchange's start (2), got %d", split)
	}
	if msgs[split].Role != llm.RoleUser || isToolResultOnly(msgs[split]) {
		t.Fatalf("the split must land on a user message, got role %q", msgs[split].Role)
	}
	// The kept tail must contain the tool call AND its result — never one
	// without the other.
	var sawCall, sawResult bool
	for _, m := range msgs[split:] {
		for _, p := range m.Parts {
			if p.ToolCall != nil {
				sawCall = true
			}
			if p.ToolResult != nil {
				sawResult = true
			}
		}
	}
	if !sawCall || !sawResult {
		t.Fatalf("the kept tail must contain both the tool call and its result (call=%v result=%v)", sawCall, sawResult)
	}
}

// TestSplitPoint_TooFewExchangesCompactsNothing pins that a short conversation
// is left alone.
func TestSplitPoint_TooFewExchangesCompactsNothing(t *testing.T) {
	msgs := []llm.Message{userMsg("q"), assistantMsg("a")}
	if got := SplitPoint(msgs, 10); got != 0 {
		t.Fatalf("a single exchange must not be compacted, got split %d", got)
	}
	if got := SplitPoint(nil, 100); got != 0 {
		t.Fatalf("an empty conversation must yield split 0, got %d", got)
	}
	if got := SplitPoint(msgs, 0); got != 0 {
		t.Fatalf("a zero budget must yield split 0, got %d", got)
	}
}

// TestRenderForSummary_OmitsFullToolOutput pins that the summarizer input does
// not include whole file contents.
//
// A summary that receives the entire conversation it is meant to replace has
// not saved anything: the summarizer's own context would overflow instead.
func TestRenderForSummary_OmitsFullToolOutput(t *testing.T) {
	big := strings.Repeat("FILE-CONTENT-", 500)
	msgs := []llm.Message{
		userMsg("read it"),
		{Role: llm.RoleAssistant, Parts: []llm.Part{
			{ToolCall: &llm.ToolCall{ID: "c1", Name: "read", Arguments: `{"path":"big.txt"}`}},
		}},
		{Role: llm.RoleTool, Parts: []llm.Part{
			{ToolResult: &llm.ToolResult{CallID: "c1", Parts: []llm.Part{{Text: big}}}},
		}},
	}

	rendered := RenderForSummary(msgs)
	// pi's cap: 2000 characters of the result plus the labels around it.
	if len(rendered) > 2400 {
		t.Fatalf("rendered summary input must be bounded, got %d chars", len(rendered))
	}
	if !strings.Contains(rendered, "read") {
		t.Fatal("the tool NAME must survive so the summary records what was done")
	}
	if !strings.Contains(rendered, "more characters truncated") {
		t.Fatal("a cut result must say how much was removed")
	}
	if strings.Count(rendered, "FILE-CONTENT-") > 160 {
		t.Fatal("the tool output must be truncated, not sent in full")
	}
}

// TestDigestSummary_KeepsFactsAndDropsFileBodies pins the no-summarizer
// fallback.
//
// It cannot produce good prose, but it must preserve what a later turn needs:
// what was asked and which tools ran. Losing those makes the fallback useless.
func TestDigestSummary_KeepsFactsAndDropsFileBodies(t *testing.T) {
	rendered := RenderForSummary([]llm.Message{
		userMsg("find the config"),
		{Role: llm.RoleAssistant, Parts: []llm.Part{
			{ToolCall: &llm.ToolCall{ID: "c1", Name: "grep", Arguments: `{"pattern":"config"}`}},
		}},
		{Role: llm.RoleTool, Parts: []llm.Part{
			{ToolResult: &llm.ToolResult{CallID: "c1", Parts: []llm.Part{{Text: "config.go:12: config = load()"}}}},
		}},
	})

	got := DigestSummary(rendered)
	if !strings.Contains(got, "find the config") {
		t.Fatalf("the user's question must survive, got:\n%s", got)
	}
	if !strings.Contains(got, "grep") {
		t.Fatalf("the tool that ran must survive, got:\n%s", got)
	}
	if strings.Contains(got, "load()") {
		t.Fatalf("tool output must be dropped (it is what makes a summary large), got:\n%s", got)
	}
}

// TestDigestSummary_EmptyForNothing pins that an empty input yields an empty
// summary, which the runner treats as "compaction did not help".
func TestDigestSummary_EmptyForNothing(t *testing.T) {
	if got := DigestSummary("   \n  \n"); got != "" {
		t.Fatalf("empty input must yield an empty summary, got %q", got)
	}
}

// TestToolResultSplitPoint_FoldsInsideOneExchange pins the single-turn path.
//
// A turn that reads several large files exceeds any window without the
// conversation ever ending, so a turn-boundary-only design waits forever.
func TestToolResultSplitPoint_FoldsInsideOneExchange(t *testing.T) {
	old := KeepRecentToolRounds
	KeepRecentToolRounds = 1
	defer func() { KeepRecentToolRounds = old }()

	msgs := make([]llm.Message, 0, 7) // one prompt + 3 × (call, result)
	msgs = append(msgs, userMsg("read three files"))
	for i := range 3 {
		id := string(rune('a' + i))
		msgs = append(
			msgs,
			llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
				{ToolCall: &llm.ToolCall{ID: id, Name: "read", Arguments: `{"path":"f"}`}},
			}},
			llm.Message{Role: llm.RoleTool, Parts: []llm.Part{
				{ToolResult: &llm.ToolResult{CallID: id, Parts: []llm.Part{{Text: strings.Repeat("x", 5000)}}}},
			}},
		)
	}

	cut := ToolResultSplitPoint(msgs)
	if cut <= 0 {
		t.Fatal("three tool rounds with only one kept must produce a cut")
	}
	// The cut must land on a tool-result message.
	if !isToolResultOnly(msgs[cut]) {
		t.Fatalf("the cut must land on a tool result, got role %q", msgs[cut].Role)
	}

	folded := FoldToolResults(msgs, cut)
	if len(folded) != len(msgs) {
		t.Fatalf("folding must preserve message count (the calls stay), got %d vs %d", len(folded), len(msgs))
	}
	// Folded results shrink; kept ones do not.
	before := ConversationTokens("", msgs)
	after := ConversationTokens("", folded)
	if after >= before {
		t.Fatalf("folding must reduce tokens, got %d -> %d", before, after)
	}
	// Every call must still have a result referencing it — the API rejects a
	// call whose result is missing.
	calls := map[string]bool{}
	results := map[string]bool{}
	for _, m := range folded {
		for _, p := range m.Parts {
			if p.ToolCall != nil {
				calls[p.ToolCall.ID] = true
			}
			if p.ToolResult != nil {
				results[p.ToolResult.CallID] = true
			}
		}
	}
	for id := range calls {
		if !results[id] {
			t.Fatalf("call %q lost its result, which the API rejects", id)
		}
	}
}

// TestToolResultSplitPoint_NothingToFold pins the guards.
func TestToolResultSplitPoint_NothingToFold(t *testing.T) {
	if got := ToolResultSplitPoint(nil); got != 0 {
		t.Fatalf("an empty conversation must yield 0, got %d", got)
	}
	// A single tool round is not worth folding.
	msgs := []llm.Message{
		userMsg("read"),
		{Role: llm.RoleTool, Parts: []llm.Part{
			{ToolResult: &llm.ToolResult{CallID: "c1", Parts: []llm.Part{{Text: "body"}}}},
		}},
	}
	if got := ToolResultSplitPoint(msgs); got != 0 {
		t.Fatalf("one tool round must not be folded, got %d", got)
	}
}

// TestFoldToolResults_NoOpForInvalidCut pins that a bad cut changes nothing
// rather than silently emptying the conversation.
func TestFoldToolResults_NoOpForInvalidCut(t *testing.T) {
	msgs := []llm.Message{userMsg("q")}
	if got := FoldToolResults(msgs, 0); len(got) != 1 {
		t.Fatal("cut 0 must be a no-op")
	}
	if got := FoldToolResults(msgs, 99); len(got) != 1 {
		t.Fatal("an out-of-range cut must be a no-op")
	}
}

// TestSummaryMessage_IsFramedUnmistakably pins that the model can tell a
// summary from something the user actually said.
func TestSummaryMessage_IsFramedUnmistakably(t *testing.T) {
	msg := SummaryMessage("the user wants X")
	if msg.Role != llm.RoleUser {
		t.Fatalf("the summary must be a user message (a mid-conversation system message is not expressible everywhere), got %q", msg.Role)
	}
	text := msg.Parts[0].Text
	if !strings.Contains(text, "compacted") || !strings.Contains(text, "the user wants X") {
		t.Fatalf("the summary must be framed and included, got %q", text)
	}
	if !strings.HasPrefix(text, "[") || !strings.Contains(text, "[End of summary") {
		t.Fatalf("the summary must be bracketed so the model can tell where it ends, got %q", text)
	}
}

// TestToolResultSplitPoint_KeepsExactlyKResults pins the arithmetic a reviewer
// suspected was off by one: the cut is the index of the K-th NEWEST result, and
// folding replaces only results BEFORE that index, so exactly K stay verbatim.
//
// It matters because the kept tail is what the model can still read; folding one
// extra result silently removes evidence from the turn being answered.
func TestToolResultSplitPoint_KeepsExactlyKResults(t *testing.T) {
	old := KeepRecentToolRounds
	KeepRecentToolRounds = 2
	defer func() { KeepRecentToolRounds = old }()

	msgs := make([]llm.Message, 0, 9)
	msgs = append(msgs, userMsg("read four files"))
	for i := range 4 {
		id := string(rune('a' + i))
		msgs = append(
			msgs,
			llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
				{ToolCall: &llm.ToolCall{ID: id, Name: "read", Arguments: `{}`}},
			}},
			llm.Message{Role: llm.RoleTool, Parts: []llm.Part{
				{ToolResult: &llm.ToolResult{CallID: id, Parts: []llm.Part{{Text: strings.Repeat("x", 5000)}}}},
			}},
		)
	}

	cut := ToolResultSplitPoint(msgs)
	folded := FoldToolResults(msgs, cut)

	// Walk the results newest-first and count the ones that kept their body.
	kept := 0
	for i := len(folded) - 1; i >= 0; i-- {
		m := folded[i]
		if len(m.Parts) != 1 || m.Parts[0].ToolResult == nil {
			continue
		}
		body := m.Parts[0].ToolResult.Parts[0].Text
		if len(body) >= 5000 {
			kept++
		}
	}
	if kept != KeepRecentToolRounds {
		t.Fatalf("expected the last %d results verbatim, got %d (cut=%d)", KeepRecentToolRounds, kept, cut)
	}
}

// TestSummaryTokenBudget_FollowsPiButShrinksForSmallWindows pins the ceiling:
// pi's 0.8 * reserveTokens is 13107, but a 13k summary cannot fit a small
// window, so the budget is capped at a quarter of it.
func TestSummaryTokenBudget_FollowsPiButShrinksForSmallWindows(t *testing.T) {
	if got := SummaryTokenBudget(0); got != MaxSummaryTokens {
		t.Fatalf("unknown window must use the full budget, got %d", got)
	}
	if got := SummaryTokenBudget(65536); got != MaxSummaryTokens {
		t.Fatalf("a large window must use pi's ceiling, got %d", got)
	}
	if got := SummaryTokenBudget(4000); got != 1000 {
		t.Fatalf("a 4k window must cap the summary at a quarter, got %d", got)
	}
}

// TestSummaryMessage_RoundTrips pins the marker used to split the previous
// summary out of the messages before the update prompt.
func TestSummaryMessage_RoundTrips(t *testing.T) {
	msg := SummaryMessage("## Goal\nship it")
	text, ok := SummaryText(msg)
	if !ok || text != "## Goal\nship it" {
		t.Fatalf("summary text = %q, ok=%v", text, ok)
	}
	previous, rest := SplitSummary([]llm.Message{msg, userMsg("next")})
	if previous != "## Goal\nship it" || len(rest) != 1 || rest[0].Parts[0].Text != "next" {
		t.Fatalf("split = %q, %+v", previous, rest)
	}
	if _, ok := SummaryText(userMsg("just a user message")); ok {
		t.Fatal("a normal user message must not look like a summary")
	}
}

// TestSplitPoint_IgnoresTheSummaryAsAnExchange pins the fix that lets a turn
// fold its own tool results: the synthetic summary is context, not a user turn.
func TestSplitPoint_IgnoresTheSummaryAsAnExchange(t *testing.T) {
	msgs := []llm.Message{
		SummaryMessage("old context"),
		userMsg("do the thing"),
		assistantMsg("working"),
	}
	if got := SplitPoint(msgs, 1000); got != 0 {
		t.Fatalf("one real exchange must not be split at the summary, got %d", got)
	}
}

// TestRemoveSummary_DropsOnlyTheFrontSummary pins that a stale summary is
// removed when the new one replaces it, while a later message that merely looks
// like one (a user quoting the marker) is left alone.
func TestRemoveSummary_DropsOnlyTheFrontSummary(t *testing.T) {
	second := SummaryMessage("second")
	msgs := []llm.Message{SummaryMessage("old"), userMsg("hi"), second}
	out := RemoveSummary(msgs)
	if len(out) != 2 || out[0].Parts[0].Text != "hi" {
		t.Fatalf("only the front summary may be removed, got %+v", out)
	}
	if out[1].Parts[0].Text != second.Parts[0].Text {
		t.Fatalf("a later marker-looking message must survive, got %+v", out)
	}
}

// TestSplitSummary_EmptyAndPlain covers the two "no summary here" shapes.
func TestSplitSummary_EmptyAndPlain(t *testing.T) {
	if prev, rest := SplitSummary(nil); prev != "" || len(rest) != 0 {
		t.Fatalf("nil = %q, %+v", prev, rest)
	}
	if prev, rest := SplitSummary([]llm.Message{userMsg("hi")}); prev != "" || len(rest) != 1 {
		t.Fatalf("plain message = %q, %+v", prev, rest)
	}
}

// TestSummaryText_ToleratesAMissingCloseMarker pins the fallback: a stored
// summary written before the marker existed must still yield its body.
func TestSummaryText_ToleratesAMissingCloseMarker(t *testing.T) {
	m := llm.TextMessage(llm.RoleUser, summaryOpenMarker+"\n\nbody only")
	text, ok := SummaryText(m)
	if !ok || text != "body only" {
		t.Fatalf("text = %q, ok=%v", text, ok)
	}
}

// TestSummaryText_RejectsAQuotedMarker pins the exact shape: the marker alone,
// without the blank line SummaryMessage writes, is not a summary.
func TestSummaryText_RejectsAQuotedMarker(t *testing.T) {
	m := llm.TextMessage(llm.RoleUser, summaryOpenMarker+" but not a summary")
	if _, ok := SummaryText(m); ok {
		t.Fatal("a quoted marker without the blank line must not be treated as a summary")
	}
}

// TestToolResultSplitPoint_KeptTailKeepsCallsAndResultsTogether pins the wire
// invariant of the tool-results path: every kept result still has the assistant
// call that issued it in the same tail. Cutting between them is what the API
// rejects.
func TestToolResultSplitPoint_KeptTailKeepsCallsAndResultsTogether(t *testing.T) {
	msgs := make([]llm.Message, 0, 8)
	for i := range 4 {
		id := fmt.Sprintf("c%d", i)
		msgs = append(
			msgs,
			llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
				{ToolCall: &llm.ToolCall{ID: id, Name: "read", Arguments: `{"path":"f"}`}},
			}},
			llm.Message{Role: llm.RoleTool, Parts: []llm.Part{
				{ToolResult: &llm.ToolResult{CallID: id, Parts: []llm.Part{{Text: strings.Repeat("x", 100)}}}},
			}},
		)
	}
	cut := ToolResultSplitPoint(msgs)
	if cut <= 0 {
		t.Fatal("expected a cut with more results than KeepRecentToolRounds")
	}
	// Mirrors compactOnce's tool-results path.
	prefix := append([]llm.Message{}, msgs[:cut]...)
	recent := append(FoldToolResults(prefix, cut), msgs[cut:]...)

	calls := map[string]bool{}
	for _, m := range recent {
		for _, p := range m.Parts {
			if p.ToolCall != nil {
				calls[p.ToolCall.ID] = true
			}
		}
	}
	for _, m := range recent {
		for _, p := range m.Parts {
			if p.ToolResult != nil && !calls[p.ToolResult.CallID] {
				t.Fatalf("kept result %q has no matching call in the tail", p.ToolResult.CallID)
			}
		}
	}
}

// TestToolResultCutToWindow_CutsOnlyWhenItGainsRoom pins the single-turn rule
// a forked session exposed: its history was ONE assistant turn of 2400 tool
// rounds, so there was no exchange boundary to split at, and compaction folded
// nothing on every turn.
//
// The cut keeps as many of the NEWEST results as fit and folds the rest — but
// only when folding actually removes as much as the conversation is over. A cut
// that removes less is a summary call per round that lands back at the same
// size.
func TestToolResultCutToWindow_CutsOnlyWhenItGainsRoom(t *testing.T) {
	turnWithRounds := func(rounds int, size int) []llm.Message {
		msgs := make([]llm.Message, 0, 1+2*rounds)
		msgs = append(msgs, userMsg("carry on"))
		for i := range rounds {
			id := string(rune('a' + i))
			msgs = append(
				msgs,
				llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
					{ToolCall: &llm.ToolCall{ID: id, Name: "read", Arguments: `{"path":"f"}`}},
				}},
				llm.Message{Role: llm.RoleTool, Parts: []llm.Part{
					{ToolResult: &llm.ToolResult{CallID: id, Parts: []llm.Part{{Text: strings.Repeat("x", size)}}}},
				}},
			)
		}
		return msgs
	}

	// 8 rounds of ~2.5k tokens each (10k runes of ASCII): over by more than the
	// newest rounds cost, so the fold gains real room.
	msgs := turnWithRounds(8, 10000)
	cut := ToolResultCutToWindow(msgs, 2000, 5000)
	if cut <= 0 {
		t.Fatal("a single turn of many large rounds must be foldable")
	}
	// The engine reaches this rule through SplitPoint itself: one exchange, no
	// boundary, and the fallback is what makes the turn shrinkable at all.
	excess := ConversationTokens("", msgs) - 20000
	if viaSplit := SplitPointWithWindow(msgs, 2000, excess); viaSplit != cut {
		t.Fatalf("SplitPointWithWindow must route a single exchange here, got %d want %d", viaSplit, cut)
	}
	if !isToolResultOnly(msgs[cut]) {
		t.Fatalf("the cut must land on a tool result, got role %q", msgs[cut].Role)
	}
	// The newest result must survive: it is what the model is reading now.
	if after := FoldToolResults(msgs, cut); !messageHasTheText(after[len(after)-1], strings.Repeat("x", 10000)) ||
		messageHasTheText(after[len(after)-1], foldNoteText) || len(after) != len(msgs) {
		t.Fatal("folding must keep every call paired and the newest result verbatim")
	}

	// One small round over a huge excess is not worth a summary call.
	if got := ToolResultCutToWindow(turnWithRounds(6, 100), 2000, 200000); got != 0 {
		t.Fatalf("a cut that removes less than the excess must not happen, got %d", got)
	}
	// No tool results at all is a no-op, not a panic.
	if got := ToolResultCutToWindow([]llm.Message{userMsg("q"), assistantMsg("a")}, 10, 100); got != 0 {
		t.Fatalf("nothing to fold must yield 0, got %d", got)
	}
}

// foldNoteText is the marker FoldToolResults writes in place of a folded body.
const foldNoteText = "[tool output omitted to fit the context window; it was folded into the summary above]"

// messageHasTheText reports whether m carries the given text part.
func messageHasTheText(m llm.Message, text string) bool {
	for _, p := range m.Parts {
		if p.Text == text {
			return true
		}
		if p.ToolResult != nil {
			for _, rp := range p.ToolResult.Parts {
				if rp.Text == text {
					return true
				}
			}
		}
	}
	return false
}

// TestSettings_TriggerTokens pins the trigger rule: the EARLIER of the 75%
// ratio and "window minus reserve". The reserve only ever moves the trigger
// earlier on a small window, never later.
func TestSettings_TriggerTokens(t *testing.T) {
	// A 128k window: 75% (98304) beats 128000-16384 (111616), so the ratio wins.
	if got := (Settings{}).TriggerTokens(128000); got != 96000 {
		t.Fatalf("128k window trigger = %d, want 96000 (75%%)", got)
	}
	// A 32k window: 75% is 24576, but 32768-16384 is 16384 — the reserve wins,
	// leaving 16k for the reply instead of 8k.
	if got := (Settings{}).TriggerTokens(32000); got != 15616 {
		t.Fatalf("32k window trigger = %d, want 15616 (window - reserve)", got)
	}
	// A tiny window where the reserve swallows it: the ratio is the sanity floor.
	if got := (Settings{}).TriggerTokens(8000); got != 6000 {
		t.Fatalf("8k window trigger = %d, want 6000 (75%% floor)", got)
	}
	// An explicit reserve moves the trigger only when it is the EARLIER of the
	// two: 4k on a 32k window still leaves 28k > 24k (75%), so the ratio wins;
	// 10k leaves 22k < 24k, so the reserve wins. -1 means no reserve at all.
	if got := (Settings{ReserveTokens: 4000}).TriggerTokens(32000); got != 24000 {
		t.Fatalf("small reserve trigger = %d, want 24000 (75%% still earlier)", got)
	}
	if got := (Settings{ReserveTokens: 10000}).TriggerTokens(32000); got != 22000 {
		t.Fatalf("large reserve trigger = %d, want 22000 (window - reserve)", got)
	}
	if got := (Settings{ReserveTokens: -1}).TriggerTokens(32000); got != 24000 {
		t.Fatalf("no-reserve trigger = %d, want 24000 (75%%)", got)
	}
}

// TestSettings_DisabledAndKeepBudget pins the other two knobs.
func TestSettings_KeepBudget(t *testing.T) {
	if got := (Settings{KeepRecentTokens: 5000}).KeepBudgetWith(128000); got != 5000 {
		t.Fatalf("explicit keep budget = %d, want 5000", got)
	}
	if got := (Settings{KeepRecentTokens: -1}).KeepBudgetWith(128000); got != 1 {
		t.Fatalf("no-budget sentinel = %d, want 1 (not 0, which disables compaction)", got)
	}
	// The sentinel must actually let SplitPoint cut at the newest exchange's
	// start, not bail out with 0.
	msgs := make([]llm.Message, 0, 8)
	for range 4 {
		msgs = append(msgs, userMsg("q"), assistantMsg("a"))
	}
	if split := SplitPointWithWindow(msgs, (Settings{KeepRecentTokens: -1}).KeepBudgetWith(10000), 100); split != 6 {
		t.Fatalf("no-budget split = %d, want 6 (newest exchange only)", split)
	}
	if got := (Settings{}).KeepBudgetWith(10000); got != 4000 {
		t.Fatalf("default keep budget = %d, want 40%% of the window (4000)", got)
	}
}

// TestFindTurnSplit_CutsInsideTheOversizedNewestTurn pins pi's split turn: when
// the newest turn alone exceeds the keep budget, the cut lands INSIDE it at a
// message boundary, never on a tool result.
func TestFindTurnSplit_CutsInsideTheOversizedNewestTurn(t *testing.T) {
	msgs := []llm.Message{
		userMsg("old question"),
		assistantMsg("old answer"),
		userMsg("big turn"),
		assistantMsg(strings.Repeat("a", 4000)),
		{Role: llm.RoleAssistant, Parts: []llm.Part{
			{ToolCall: &llm.ToolCall{ID: "c1", Name: "read", Arguments: `{"path":"f"}`}},
		}},
		{Role: llm.RoleTool, Parts: []llm.Part{
			{ToolResult: &llm.ToolResult{CallID: "c1", Parts: []llm.Part{{Text: strings.Repeat("x", 4000)}}}},
		}},
	}
	ts := FindTurnSplit(msgs, 500)
	if !ts.SplitTurn || ts.Cut <= 0 {
		t.Fatalf("an oversized newest turn must yield a split turn, got %+v", ts)
	}
	if ts.TurnStart != 2 {
		t.Fatalf("turn start = %d, want 2", ts.TurnStart)
	}
	if isToolResultOnly(msgs[ts.Cut]) {
		t.Fatal("the cut must never land on a tool result")
	}
	if ts.Cut >= len(msgs) {
		t.Fatalf("the cut must leave a kept tail, got %d", ts.Cut)
	}
	// A newest turn that FITS the budget must not be split.
	if ts := FindTurnSplit(msgs, 1_000_000); ts.SplitTurn {
		t.Fatalf("a fitting turn must not be split, got %+v", ts)
	}
	// One single user message with nothing after it: nothing to cut.
	if ts := FindTurnSplit([]llm.Message{userMsg(strings.Repeat("q", 4000))}, 10); ts.SplitTurn {
		t.Fatalf("a lone message must not be split, got %+v", ts)
	}
}

// TestToolSpecsTokens_CountsDeclarations pins that the tool schema size is part
// of the estimate: the provider counts it in every prompt.
func TestToolSpecsTokens_CountsDeclarations(t *testing.T) {
	specs := []llm.ToolSpec{
		{Name: "read", Description: "read a file", Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{"type": "string", "description": "the file path"},
			},
		}},
	}
	got := ToolSpecsTokens(specs)
	if got < 10 {
		t.Fatalf("tool declarations must count toward the estimate, got %d", got)
	}
	if ToolSpecsTokens(nil) != 0 {
		t.Fatal("no tools must cost nothing")
	}
}
