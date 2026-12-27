// Package compaction decides when a conversation no longer fits a model's
// context window, and rewrites the older part of it into a summary.
//
// It exists because the built-in agent owns its own context: unlike an external
// CLI (which compacts on its own and merely tells us afterwards), nothing here
// notices the window filling up. Before this package the history builder simply
// dropped the oldest turns once a character budget was exceeded — the agent
// silently forgot what was said instead of summarizing it.
//
// The package is deliberately leaf-shaped: it depends on llm (for the message
// shape) and the standard library, so it can be unit-tested without a database,
// a model endpoint, or the HTTP server.
package compaction

import (
	"fmt"
	"strings"

	"clawbench/internal/agentcore/llm"
)

// Tunables. They are variables rather than constants so a test can lower them
// without allocating megabyte-sized fixtures.
var (
	// TriggerRatio is the fraction of the model's context window at which a
	// conversation is compacted.
	//
	// 0.75 is deliberately below 1: the turn that triggers compaction still has
	// to run (a tool loop can add several rounds of output), and hitting the
	// limit mid-turn produces an API error the user cannot act on. Compacting
	// early costs one extra model call; compacting late costs a failed turn.
	TriggerRatio = 0.75

	// KeepRecentRatio is the fraction of the window reserved for turns kept
	// verbatim when compacting.
	//
	// The rest of the window is for the summary, the system prompt, the reply
	// and whatever tool results the next round adds. A fixed TURN COUNT cannot
	// work here: with long turns, "keep the last four" can be larger than the
	// whole window, so compaction would never get under it.
	KeepRecentRatio = 0.4

	// KeepRecentToolRounds is how many tool results inside the CURRENT exchange
	// are kept verbatim when a single turn overflows on its own.
	//
	// A turn that reads several large files exceeds any window without the
	// conversation ever ending, so waiting for the next exchange to compact
	// waits forever. Two rounds is enough to keep the reasoning that is
	// currently in play while discarding the file bodies already digested.
	KeepRecentToolRounds = 2

	// DefaultReserveTokens is the headroom kept free at the top of the window
	// for the reply and the next tool round (pi's reserveTokens default).
	//
	// It only moves the trigger on a SMALL window: the trigger is the earlier
	// of TriggerRatio (75%) and "window - reserve". On a 32k window, 75% leaves
	// 8k for the reply — not enough for a long answer plus a tool round — while
	// window - 16384 fires at 49%. On a 128k+ window the 75% cap wins, so the
	// documented "compact before the turn can hit the wall" rule is unchanged.
	DefaultReserveTokens = 16384

	// MaxSummaryTokens caps the summary's length.
	//
	// It matches pi's default: 0.8 * reserveTokens (16384) = 13107. A summary
	// capped at 1200 tokens could not carry the decisions, paths and open work
	// a long session needs; the point of a summary is to be the ONLY record of
	// everything it replaced.
	//
	// SummaryTokenBudget lowers this for a small window: a 13k-token summary
	// does not fit a 4k model at all.
	MaxSummaryTokens = 13107

	// SummarySystemPrompt is the fixed instruction that keeps the summarizer
	// from answering the conversation instead of summarizing it. Copied from
	// pi (pi-mono packages/coding-agent/src/core/compaction/utils.ts).
	SummarySystemPrompt = `You are a context summarization assistant. Your task is to read a conversation between a user and an AI coding assistant, then produce a structured summary following the exact format specified.

Do NOT continue the conversation. Do NOT respond to any questions in the conversation. ONLY output the structured summary.`

	// SummaryPrompt is the instruction given on the FIRST compaction. Copied
	// from pi (pi-mono packages/coding-agent/src/core/compaction/compaction.ts),
	// including the section list and the "preserve exact paths / names / errors"
	// rule. The conversation is placed ABOVE this text, which is why it opens
	// with "The messages above".
	SummaryPrompt = `The messages above are a conversation to summarize. Create a structured context checkpoint summary that another LLM will use to continue the work.

Use this EXACT format:

## Goal
[What is the user trying to accomplish? Can be multiple items if the session covers different tasks.]

## Constraints & Preferences
- [Any constraints, preferences, or requirements mentioned by user]
- [Or "(none)" if none were mentioned]

## Progress
### Done
- [x] [Completed tasks/changes]

### In Progress
- [ ] [Current work]

### Blocked
- [Issues preventing progress, if any]

## Key Decisions
- **[Decision]**: [Brief rationale]

## Next Steps
1. [Ordered list of what should happen next]

## Critical Context
- [Any data, examples, or references needed to continue]
- [Or "(none)" if not applicable]

Keep each section concise. Preserve exact file paths, function names, and error messages.`

	// UpdateSummaryPrompt is used when a previous summary exists. Rewriting the
	// summary from scratch would lose everything folded by earlier compactions;
	// this tells the model to UPDATE the old one instead. Also copied from pi.
	UpdateSummaryPrompt = `The messages above are NEW conversation messages to incorporate into the existing summary provided in <previous-summary> tags.

Update the existing structured summary with new information. RULES:
- PRESERVE all existing information from the previous summary
- ADD new progress, decisions, and context from the new messages
- UPDATE the Progress section: move items from "In Progress" to "Done" when completed
- UPDATE "Next Steps" based on what was accomplished
- PRESERVE exact file paths, function names, and error messages
- If something is no longer relevant, you may remove it

Use this EXACT format:

## Goal
[Preserve existing goals, add new ones if the task expanded]

## Constraints & Preferences
- [Preserve existing, add new ones discovered]

## Progress
### Done
- [x] [Include previously done items AND newly completed items]

### In Progress
- [ ] [Current work - update based on progress]

### Blocked
- [Current blockers - remove if resolved]

## Key Decisions
- **[Decision]**: [Brief rationale] (preserve all previous, add new)

## Next Steps
1. [Update based on current state]

## Critical Context
- [Preserve important context, add new if needed]

Keep each section concise. Preserve exact file paths, function names, and error messages.`

	// TurnPrefixSummaryPrompt summarizes the EARLIER PART of an ongoing turn
	// (pi's TURN_PREFIX_SUMMARIZATION_PROMPT). A split turn has no finished
	// exchange to summarize: the history is still in progress, and telling the
	// model to write a full "Goal / Progress / Next Steps" checkpoint for half
	// a turn makes it invent an ending. Copied from pi.
	TurnPrefixSummaryPrompt = `The messages above are earlier context from an ongoing conversation. Later messages are stored separately and do not need to be reconstructed.

Create a concise checkpoint of the user's request and the progress shown above. This checkpoint will be placed before the later messages so the conversation can continue with the necessary context.

## Original Request
[What did the user ask for?]

## Progress So Far
- [Key decisions and work completed in these messages]

## Context Needed to Continue
- [Information from these messages needed to understand the later work]

Only summarize information explicitly present above. Do not infer or recreate later messages.`
)

// SummaryTokenBudget returns the output-token ceiling for a summary.
//
// pi derives it from its reserve (0.8 * 16384). We have no reserve setting, so
// the same ceiling is used directly, but never more than a quarter of the
// window: on a 4k model a 13k summary cannot fit alongside the kept turns, and
// compaction would never get under the limit.
func SummaryTokenBudget(windowTokens int) int {
	if windowTokens <= 0 {
		return MaxSummaryTokens
	}
	if quarter := windowTokens / 4; quarter < MaxSummaryTokens {
		return quarter
	}
	return MaxSummaryTokens
}

// EstimateTokens approximates the token count of a string.
//
// This is a heuristic, and it is biased UP on purpose:
//
//   - CJK text is roughly one token per character (some tokenizers are worse).
//   - Latin text is roughly one token per four characters.
//
// Over-estimating makes compaction fire slightly early, which is harmless.
// Under-estimating lets a conversation run past the window, which is a hard
// failure. Every caller uses this as a budget, so the bias must point that way.
func EstimateTokens(s string) int {
	if s == "" {
		return 0
	}
	var cjk, other int
	for _, r := range s {
		if isCJK(r) {
			cjk++
		} else {
			other++
		}
	}
	// 1 token per CJK rune, 1 token per 4 other runes, rounded up.
	return cjk + (other+3)/4
}

// isCJK reports whether r is a Han character or a CJK punctuation/fullwidth form.
//
// Mirrors the ranges the i18n guard uses, so "is this Chinese text" has one
// definition in the codebase.
func isCJK(r rune) bool {
	switch {
	case r >= 0x4e00 && r <= 0x9fff: // CJK Unified Ideographs
		return true
	case r >= 0x3000 && r <= 0x303f: // CJK punctuation
		return true
	case r >= 0xff00 && r <= 0xffef: // Fullwidth forms
		return true
	case r >= 0xfe30 && r <= 0xfe4f: // CJK compatibility forms
		return true
	}
	return false
}

// MessageTokens estimates the token cost of one message, including a small
// per-message overhead for the role and framing tokens every API adds.
func MessageTokens(m llm.Message) int {
	// 4 tokens of framing per message is the figure OpenAI publishes for chat
	// completions; Anthropic's is similar. It matters only for conversations
	// with hundreds of short messages.
	total := 4
	for _, p := range m.Parts {
		switch {
		case p.Text != "":
			total += EstimateTokens(p.Text)
		case p.ToolCall != nil:
			total += EstimateTokens(p.ToolCall.Name) + EstimateTokens(p.ToolCall.Arguments) + 4
		case p.ToolResult != nil:
			for _, rp := range p.ToolResult.Parts {
				total += EstimateTokens(rp.Text)
			}
			total += 4
		case p.Image != nil:
			// An image's token cost depends on its resolution, which is not
			// knowable here. A flat estimate keeps a conversation full of
			// screenshots from being treated as free.
			total += 1000
		}
	}
	return total
}

// ConversationTokens estimates the token cost of a whole conversation.
func ConversationTokens(system string, messages []llm.Message) int {
	total := EstimateTokens(system)
	for _, m := range messages {
		total += MessageTokens(m)
	}
	return total
}

// ToolSpecsTokens estimates what the tool declarations cost on the wire.
//
// Every request carries the name, description and JSON schema of every
// declared tool, and the provider counts them in the prompt. pi includes them
// in its estimate (system.toolsAdded); a conversation with a few MCP servers
// attached can spend thousands of tokens on declarations alone, and ignoring
// them makes the gate fire late on exactly the sessions that can least afford
// it.
func ToolSpecsTokens(specs []llm.ToolSpec) int {
	total := 0
	for _, s := range specs {
		total += EstimateTokens(s.Name) + EstimateTokens(s.Description)
		if len(s.Parameters) > 0 {
			total += EstimateTokens(schemaText(s.Parameters)) + 4
		}
	}
	return total
}

// schemaText renders a JSON schema map to a stable text for estimation. The
// exact JSON is not needed — only its size — so a plain deterministic walk is
// enough and keeps the package free of encoding/json ordering concerns.
func schemaText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		var b strings.Builder
		for _, e := range t {
			b.WriteString(schemaText(e))
		}
		return b.String()
	case map[string]any:
		var b strings.Builder
		for k, e := range t {
			b.WriteString(k)
			b.WriteString(schemaText(e))
		}
		return b.String()
	default:
		return fmt.Sprint(v)
	}
}

// KeepBudget returns the token budget for turns kept verbatim.
func KeepBudget(windowTokens int) int {
	if windowTokens <= 0 {
		return 0
	}
	return int(float64(windowTokens) * KeepRecentRatio)
}

// Settings are the tunables of one compaction decision, as opposed to the
// package-level defaults above.
//
// They exist because a single ratio cannot be right for every window: 75% of a
// 128k window leaves 32k for the reply, while 75% of an 8k window leaves 2k —
// not enough for a long answer plus the tool round that follows it. pi exposes
// these as settings (enabled / reserveTokens / keepRecentTokens); this is the
// same shape without the per-model override table.
//
// A zero Settings means "package defaults": Enabled true, ReserveTokens
// DefaultReserveTokens, KeepRecentRatio 0.4. The caller fills it from config so
// a user can turn compaction off or move the trigger without recompiling.
type Settings struct {
	// Disabled turns automatic compaction off entirely. It is a negative field
	// (rather than Enabled) so the zero value — "no setting was filled in" —
	// keeps compaction ON, matching the behavior before settings existed.
	// Manual /compact still works: the user explicitly asked for it.
	Disabled bool
	// ReserveTokens is the headroom kept free at the top of the window. Zero
	// uses DefaultReserveTokens; a negative value means "no reserve" (trigger
	// at TriggerRatio only).
	ReserveTokens int
	// KeepRecentTokens is the budget kept verbatim after a compaction. Zero
	// uses KeepBudget(window) (KeepRecentRatio of the window); a negative value
	// means "no budget": everything older than the newest exchange may be
	// folded.
	KeepRecentTokens int
}

// TriggerTokens returns the context size at which compaction fires for window.
//
// It is the EARLIER of the ratio and the reserve: a 128k window triggers at
// 75% (96k), an 8k window at 8192-16384 → the reserve never leaves room, so it
// falls back to the ratio (75%). The reserve only ever moves the trigger EARLIER
// on a small window, never later: compacting early costs one summary call,
// compacting late costs the turn.
func (s Settings) TriggerTokens(windowTokens int) int {
	if windowTokens <= 0 {
		return 0
	}
	byRatio := int(float64(windowTokens) * TriggerRatio)
	reserve := s.ReserveTokens
	if reserve == 0 {
		reserve = DefaultReserveTokens
	}
	if reserve < 0 {
		return byRatio
	}
	if byReserve := windowTokens - reserve; byReserve < byRatio {
		// A reserve that swallows the whole window (tiny model) would trigger
		// on every message; the ratio is the floor of sanity. Documented for
		// users in docs/user-guide/configuration.md (reserve_tokens).
		if byReserve <= windowTokens/4 {
			return byRatio
		}
		return byReserve
	}
	return byRatio
}

// KeepBudgetWith returns the token budget for turns kept verbatim under these
// settings.
//
// A negative KeepRecentTokens ("no budget": fold everything except the newest
// exchange) returns 1, NOT 0. Zero is the "cannot compact" sentinel both
// SplitPointWithWindow and FindTurnSplit use to bail out, so returning 0 here
// silently disabled automatic compaction altogether — a plain text
// conversation then had no tool results to fold and nothing ever happened.
// A budget of 1 makes the backwards walk stop at the newest message and the
// cut land at the newest exchange's start, which is exactly "keep only the
// newest exchange".
func (s Settings) KeepBudgetWith(windowTokens int) int {
	if s.KeepRecentTokens > 0 {
		return s.KeepRecentTokens
	}
	if s.KeepRecentTokens < 0 {
		return 1
	}
	return KeepBudget(windowTokens)
}

// ShouldCompact reports whether a conversation should be compacted before the
// next model call.
//
// windowTokens <= 0 means the model's window is unknown. That returns false:
// guessing would compact conversations that fit perfectly, and an unknown model
// is usually a self-hosted endpoint with a generous window rather than a tiny
// one.
func ShouldCompact(system string, messages []llm.Message, windowTokens int) bool {
	if windowTokens <= 0 || len(messages) == 0 {
		return false
	}
	return float64(ConversationTokens(system, messages)) >= float64(windowTokens)*TriggerRatio
}

// SplitPoint returns the index of the first message that is kept verbatim.
//
// It keeps the most recent exchanges that fit within keepBudgetTokens, and at
// least one. Walking backwards from the newest message (rather than keeping a
// fixed count of turns) is what makes this converge: with a fixed count, a
// conversation of long turns can keep four turns that are themselves larger
// than the window, so compaction runs forever without getting under it.
//
// The walk stops at an exchange BOUNDARY, so a tool result is never separated
// from the assistant turn that asked for it. Cutting between a tool call and its
// result produces a conversation the API rejects outright.
//
// A return of 0 means "nothing to compact" (everything fits the keep budget).
//
// A single oversized turn has no exchange boundary, so it is cut inside itself
// by ToolResultCutToWindow; such a split lands on a TOOL-RESULT message, which
// callers use to tell the two cases apart (see IsToolResultOnly).
func SplitPoint(messages []llm.Message, keepBudgetTokens int) int {
	return SplitPointWithWindow(messages, keepBudgetTokens, keepBudgetTokens)
}

// SplitPointWithWindow is SplitPoint with the single-turn rule spelled out:
// when there is no older exchange, the turn is cut by ToolResultCutToWindow,
// which only cuts when folding gains at least excessTokens.
//
// excessTokens is how far over the window the conversation is. Callers pass
// "conversation - window"; SplitPoint passes keepBudgetTokens, which keeps its
// historical behavior for callers that only want a split point.
func SplitPointWithWindow(messages []llm.Message, keepBudgetTokens, excessTokens int) int {
	if len(messages) == 0 || keepBudgetTokens <= 0 {
		return 0
	}

	// Collect exchange STARTS, newest first. An exchange begins at a user
	// message that is not merely carrying tool results (both protocols deliver
	// tool results inside a user-role message, so a naive count would treat one
	// tool round as several exchanges).
	var starts []int
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != llm.RoleUser || isToolResultOnly(messages[i]) {
			continue
		}
		// A compaction summary is synthetic context, not a user turn. Counting
		// it as one made SplitPoint cut at the summary itself once the current
		// turn was large: the "older part" became just that summary, which has
		// nothing new to summarize, so the turn's own tool results were never
		// folded and compaction could not make progress.
		//
		// Only the FIRST message can be the summary (it is always prepended).
		// Skipping a later marker-looking message would drop a real user turn.
		if i == 0 {
			if _, isSummary := SummaryText(messages[i]); isSummary {
				continue
			}
		}
		starts = append(starts, i)
	}
	if len(starts) < 2 {
		// No older exchange to fold. This turn grew over the window on its own,
		// so the earlier tool rounds inside it are what has to go — but only
		// when they can BRING it under: a cut that removes less than the excess
		// is a summary call per round that lands in the same place next time.
		//
		// A forked session made this concrete: its history was ONE turn of 2400
		// tool rounds, so this returned 0 and every compaction folded nothing.
		return ToolResultCutToWindow(messages, keepBudgetTokens, excessTokens)
	}

	// starts[0] is the newest exchange's start, starts[1] the one before it, and
	// so on. Walk newest → oldest accumulating each exchange's cost; stop when
	// adding the next older exchange would exceed the keep budget. The split is
	// then that exchange's start — everything older is summarized, and the
	// exchanges already accumulated stay verbatim.
	kept := 0
	for i, start := range starts {
		// The exchange occupying [start, end) where end is the NEXT (newer)
		// exchange's start, or the end of the conversation for the newest one.
		end := len(messages)
		if i > 0 {
			end = starts[i-1]
		}
		cost := messagesTokens(messages[start:end])
		if i > 0 && kept+cost > keepBudgetTokens {
			// This older exchange does not fit. The newest one that DID fit is
			// starts[i-1], so the split is there — not here, or this exchange
			// would be dropped even though the accumulated ones alone already
			// exceed nothing.
			return starts[i-1]
		}
		kept += cost
	}
	// Every exchange fits the keep budget, yet the caller asked to compact (the
	// whole conversation exceeds the window). Split at the oldest boundary so
	// progress is made instead of looping.
	return starts[len(starts)-1]
}

// TurnSplit is a cut that lands INSIDE a turn rather than at an exchange
// boundary (pi's split turn).
//
// pi allows cutting at an assistant message: when the newest turn alone is
// larger than the keep budget, cutting only at exchange boundaries keeps the
// whole oversized turn verbatim and compaction cannot get under the window.
// The earlier part of that turn is then summarized separately with the
// turn-prefix prompt, because a half turn has no ending to report as "Done".
type TurnSplit struct {
	// Cut is the index of the first message kept verbatim.
	Cut int
	// TurnStart is the index of the user message that opened the split turn.
	TurnStart int
	// SplitTurn is false when the cut landed at an exchange boundary (nothing
	// to summarize separately) or when no useful cut exists.
	SplitTurn bool
}

// FindTurnSplit looks for a cut inside the NEWEST exchange when that exchange
// alone exceeds keepBudgetTokens.
//
// It walks backwards from the newest message accumulating size, and cuts at
// the closest message boundary that is not a tool result (a tool result must
// stay with the call that produced it). Returns Cut == 0 when the newest
// exchange fits the budget or no boundary inside it exists.
func FindTurnSplit(messages []llm.Message, keepBudgetTokens int) TurnSplit { //nolint:gocognit,gocyclo // 逐条消息累积预算并定位切点，拆分只会把状态搬进结构体
	if len(messages) == 0 || keepBudgetTokens <= 0 {
		return TurnSplit{}
	}
	// Find the newest exchange's start.
	turnStart := -1
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != llm.RoleUser || isToolResultOnly(messages[i]) {
			continue
		}
		if i == 0 {
			if _, isSummary := SummaryText(messages[i]); isSummary {
				continue
			}
		}
		turnStart = i
		break
	}
	if turnStart < 0 || turnStart >= len(messages)-1 {
		return TurnSplit{}
	}
	newestCost := messagesTokens(messages[turnStart:])
	if newestCost <= keepBudgetTokens {
		return TurnSplit{}
	}
	// Walk backwards inside the turn, keeping the newest messages until the
	// budget is spent; the cut lands on the message before the first kept one,
	// at a boundary that is not a tool result.
	kept := 0
	cut := -1
	for i := len(messages) - 1; i > turnStart; i-- {
		kept += MessageTokens(messages[i])
		if kept >= keepBudgetTokens {
			// The kept tail starts at i; cutting at i would drop message i-1
			// and keep i. Land the cut on i if it is a valid boundary.
			if isToolResultOnly(messages[i]) {
				// Step back to the nearest valid boundary at or before i.
				for j := i; j > turnStart; j-- {
					if !isToolResultOnly(messages[j]) {
						cut = j
						break
					}
				}
			} else {
				cut = i
			}
			break
		}
	}
	if cut <= turnStart {
		return TurnSplit{}
	}
	return TurnSplit{Cut: cut, TurnStart: turnStart, SplitTurn: true}
}

// ToolResultCutToWindow is the cut inside a single oversized turn that keeps as
// many recent tool results as needed to bring the turn to `keepBudgetTokens`.
//
// It is not "fold everything older than the last N rounds": on a long tool loop
// every round adds a large result, and folding all of them on the first pass
// would throw away the drill-down the model is in the middle of. The walk keeps
// the newest results while they still fit the budget, and stops at the first
// one that does not.
//
// Returns 0 when the newer results ALONE still exceed the budget, or when
// folding what remains would not remove at least excessTokens. Both mean this
// cut would not help: the conversation would come back to the same size after
// (the summary and the new round roughly replace what was folded), and a pass
// that removes nothing is exactly the loop this guard exists for.
func ToolResultCutToWindow(messages []llm.Message, keepBudgetTokens, excessTokens int) int {
	if excessTokens <= 0 {
		return 0
	}
	kept := 0
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if !isToolResultOnly(m) {
			continue
		}
		cost := MessageTokens(m)
		if kept+cost > keepBudgetTokens {
			// Every message before i is folded; the results kept are
			// messages[i+1:]. Folding them must actually gain room.
			var folded int
			for _, older := range messages[:i] {
				if isToolResultOnly(older) {
					folded += MessageTokens(older)
				}
			}
			if folded < excessTokens {
				return 0
			}
			return i
		}
		kept += cost
	}
	return 0
}

// messagesTokens sums the token estimate of a message range.
func messagesTokens(messages []llm.Message) int {
	total := 0
	for _, m := range messages {
		total += MessageTokens(m)
	}
	return total
}

// ToolResultSplitPoint finds a cut inside the CURRENT exchange, for the case a
// turn overflows its window on its own.
//
// A single turn that reads several large files exceeds any window without the
// conversation ever ending, so waiting for the next exchange is waiting
// forever. The cut lands on a tool-result message (never between a call and its
// result), keeping the last KeepRecentToolRounds results verbatim.
//
// Returns 0 when there is nothing to fold: fewer results than we keep, or no
// tool results at all.
func ToolResultSplitPoint(messages []llm.Message) int {
	// Collect the indexes of tool-result-bearing messages, newest first.
	var resultIdx []int
	for i := len(messages) - 1; i >= 0; i-- {
		if isToolResultOnly(messages[i]) {
			resultIdx = append(resultIdx, i)
		}
	}
	if len(resultIdx) <= KeepRecentToolRounds {
		return 0
	}
	// The kept tail starts at the earliest KEPT result. Everything before that
	// index is folded — including the assistant turn that asked for those
	// results, which is correct: its request is part of the folded record.
	return resultIdx[KeepRecentToolRounds-1]
}

// FoldToolResults replaces the tool results before `upTo` with a single
// assistant message recording what they were.
//
// This keeps the call/result pairing valid: the assistant turns that REQUESTED
// the folded results stay in place (their tool_use blocks are what the API
// pairs against), and their results are replaced by one summary line per call.
// Dropping a result while keeping its call is what the API rejects, so the
// replacement is a result-shaped message, not a deletion.
func FoldToolResults(messages []llm.Message, upTo int) []llm.Message {
	if upTo <= 0 || upTo > len(messages) {
		return messages
	}
	out := make([]llm.Message, 0, len(messages))
	for i, m := range messages {
		if i >= upTo || !isToolResultOnly(m) {
			out = append(out, m)
			continue
		}
		// Replace each result with a short note, preserving its call id.
		var parts []llm.Part
		for _, p := range m.Parts {
			if p.ToolResult == nil {
				continue
			}
			parts = append(parts, llm.Part{ToolResult: &llm.ToolResult{
				CallID:  p.ToolResult.CallID,
				IsError: p.ToolResult.IsError,
				Parts:   []llm.Part{{Text: "[tool output omitted to fit the context window; it was folded into the summary above]"}},
			}})
		}
		out = append(out, llm.Message{Role: llm.RoleTool, Parts: parts})
	}
	return out
}

// IsToolResultOnly reports whether a message carries only tool results.
//
// Exported for the engine: a split that lands on such a message came from the
// single-turn path, which folds tool bodies rather than whole exchanges, and
// that distinction decides how much history the summary claims to cover.
func IsToolResultOnly(m llm.Message) bool { return isToolResultOnly(m) }

// isToolResultOnly reports whether a message carries only tool results.
//
// Both wire protocols deliver tool results inside a user-role message
// (Anthropic literally; OpenAI as a trailing user message for images), so a
// naive "user message = new exchange" count would treat one tool round as
// several exchanges.
func isToolResultOnly(m llm.Message) bool {
	sawResult := false
	for _, p := range m.Parts {
		if p.ToolResult != nil {
			sawResult = true
			continue
		}
		if p.Text != "" {
			return false
		}
	}
	return sawResult
}

// summaryToolResultMaxRunes matches pi's serialization cap: tool results are
// the biggest contributors to a summary request (a read or a test run), so
// they are cut at 2000 characters — but ONLY here, while building the summary
// input. The live conversation keeps them in full.
const summaryToolResultMaxRunes = 2000

// RenderForSummary renders the messages being dropped into a single text block
// for the summarizer.
//
// Tool calls keep their FULL arguments (pi does the same): a path or a command
// is exactly the kind of fact the summary must preserve, and truncating it to
// 300 runes used to cut commands in half. Tool RESULTS are capped at 2000
// characters with an explicit "how much was cut" marker, so the summarizer can
// see that a file was large without paying for the whole body.
func RenderForSummary(messages []llm.Message) string {
	var b strings.Builder
	for _, m := range messages {
		for _, p := range m.Parts {
			switch {
			case p.ToolCall != nil:
				b.WriteString("[tool call] ")
				b.WriteString(p.ToolCall.Name)
				if args := strings.TrimSpace(p.ToolCall.Arguments); args != "" {
					b.WriteString(" ")
					b.WriteString(args)
				}
				b.WriteString("\n")
			case p.ToolResult != nil:
				b.WriteString("[tool result] ")
				text := toolResultText(p.ToolResult)
				if text == "" {
					b.WriteString("(empty)")
				} else {
					b.WriteString(truncateForSummary(text, summaryToolResultMaxRunes))
				}
				b.WriteString("\n")
			case p.Image != nil:
				b.WriteString("[image]\n")
			case p.Text != "":
				b.WriteString(roleLabel(m.Role))
				b.WriteString(": ")
				b.WriteString(p.Text)
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}

// toolResultText concatenates a tool result's text parts.
func toolResultText(tr *llm.ToolResult) string {
	var b strings.Builder
	for _, p := range tr.Parts {
		b.WriteString(p.Text)
	}
	return b.String()
}

// roleLabel renders a role for the summarizer prompt.
func roleLabel(role llm.Role) string {
	switch role {
	case llm.RoleUser:
		return "User"
	case llm.RoleAssistant:
		return "Assistant"
	default:
		return string(role)
	}
}

// truncate shortens s to at most n runes, marking the cut.
func truncate(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}

// truncateForSummary mirrors pi's summarization cap: keep the beginning and
// say exactly how much was removed. The marker matters — without it the
// summarizer cannot tell a short tool result from a cut one.
func truncateForSummary(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + fmt.Sprintf("\n\n[... %d more characters truncated]", len(runes)-n)
}

// SummaryMessage renders a compaction summary as the message that replaces the
// dropped turns.
//
// It is a user message rather than a system message on purpose: a system
// message in the middle of a conversation is not expressible in every wire
// format (Anthropic folds it into a user turn anyway, OpenAI accepts it but
// some gateways reject it). A user message works everywhere, and the framing
// makes its role unmistakable to the model.
func SummaryMessage(summary string) llm.Message {
	return llm.TextMessage(llm.RoleUser,
		summaryOpenMarker+"\n\n"+strings.TrimSpace(summary)+"\n\n"+summaryCloseMarker)
}

const (
	summaryOpenMarker  = "[Summary of the earlier conversation, which was compacted to fit the context window. Treat this as established context.]"
	summaryCloseMarker = "[End of summary. The conversation continues below.]"
)

// SummaryText returns the body carried by a synthetic summary message.
//
// The match requires the marker line AND the blank line after it, which is the
// exact shape SummaryMessage writes. A user message that merely quotes the
// marker is not a summary; treating it as one would drop real content.
func SummaryText(m llm.Message) (string, bool) {
	if m.Role != llm.RoleUser || len(m.Parts) != 1 {
		return "", false
	}
	text := m.Parts[0].Text
	prefix := summaryOpenMarker + "\n\n"
	if !strings.HasPrefix(text, prefix) {
		return "", false
	}
	body := strings.TrimPrefix(text, prefix)
	if i := strings.LastIndex(body, summaryCloseMarker); i >= 0 {
		body = body[:i]
	}
	return strings.TrimSpace(body), true
}

// SplitSummary removes the synthetic summary message from the front of messages
// and returns its body.
//
// Only the first message is considered: a compaction summary is always
// prepended, and scanning the whole slice would misfire on a user message that
// happens to quote the marker.
func SplitSummary(messages []llm.Message) (string, []llm.Message) {
	if len(messages) == 0 {
		return "", messages
	}
	if text, ok := SummaryText(messages[0]); ok {
		return text, messages[1:]
	}
	return "", messages
}

// RemoveSummary drops the synthetic summary at the FRONT of messages.
//
// It is used after a compaction prepends the NEW summary: the old one it just
// folded must not stay behind, or the model would see two summaries and treat
// the stale one as context. Only the front is considered — a summary is always
// prepended, and scanning the whole slice would delete a user message that
// happens to quote the marker.
func RemoveSummary(messages []llm.Message) []llm.Message {
	if len(messages) == 0 {
		return messages
	}
	if _, ok := SummaryText(messages[0]); ok {
		return messages[1:]
	}
	return messages
}
