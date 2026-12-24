package builtin

import (
	"encoding/json"
	"time"

	"clawbench/internal/agentcore"
	"clawbench/internal/agentcore/llm"
	"clawbench/internal/ai"
	"clawbench/internal/i18n"
	"clawbench/internal/model"
)

// emitTimeout bounds how long one event may wait for the consumer.
//
// A chat turn's consumer is the session executor, which reads until the
// channel closes; it only stops early when the turn was cancelled. Waiting
// forever on a dead consumer would leak the goroutine and the model call, so
// the event is dropped after this and the loop keeps draining.
// It is a variable only so a test can shorten it; nothing in production
// assigns to it.
var emitTimeout = 30 * time.Second

// translator converts agentcore events into ai.StreamEvent values.
//
// It is stateful for one reason: the frontend's thinking block must be CLOSED
// before text or a tool call is appended. ai.AccumulateBlock closes a thinking
// block when a tool_use arrives, but a plain text delta after reasoning leaves
// the block open — which the UI renders as a spinner with no body, and which
// the periodic flush persists as in_progress, so a reload adopts it too.
type translator struct {
	// reasoningOpen holds the parents whose reasoning block is currently open
	// ("" for top-level, a task call id for a sub-agent). The close event must
	// carry the same parent id, or the accumulator marks another parent's
	// block done and this one keeps spinning.
	//
	// A SET, not one slot: parallel sub-agents reason interleaved, and keeping
	// a single open parent meant every switch closed the other's block and
	// reopened a fresh one — each child's thinking arrived as a string of
	// fragments. Each block is now closed only by its own parent's transition
	// (text / tool call / EventReasoningDone).
	reasoningOpen map[string]bool
	// locale is the UI language the budget notice is written in. Empty falls
	// back to the product default rather than emitting a raw message id.
	locale string
}

// translate maps one agentcore event to the ai.StreamEvents to forward.
//
// It returns a slice because closing an open reasoning block is its own event,
// so one input event can produce two outputs.
func (t *translator) translate(ev agentcore.Event) []ai.StreamEvent {
	var out []ai.StreamEvent
	t.closeReasoningBefore(ev, &out)

	switch ev.Kind {
	case agentcore.EventText:
		out = append(out, ai.StreamEvent{
			Type:             "content",
			Content:          ev.Text,
			ParentToolCallID: ev.ParentToolCallID,
		})

	case agentcore.EventReasoning:
		if t.reasoningOpen == nil {
			t.reasoningOpen = make(map[string]bool, 2)
		}
		t.reasoningOpen[ev.ParentToolCallID] = true
		out = append(out, ai.StreamEvent{
			Type:             "thinking",
			Content:          ev.Reasoning,
			ParentToolCallID: ev.ParentToolCallID,
		})

	case agentcore.EventReasoningDone:
		// The close (if one was open for this parent) was emitted above.

	case agentcore.EventInjected:
		// The message entered the conversation between two model rounds. The
		// service layer finalizes the assistant row accumulated so far and opens
		// a new one, so the injected user bubble lands between the two halves
		// instead of below a reply that is still streaming.
		out = append(out, ai.StreamEvent{
			Type:          "steer_boundary",
			SteerBoundary: &ai.SteerBoundaryData{ClientUserMessageID: ev.ClientUserMessageID},
		})

	case agentcore.EventToolStart:
		out = append(out, ai.StreamEvent{
			Type:             "tool_use",
			ParentToolCallID: ev.ParentToolCallID,
			Tool: &ai.ToolCall{
				ID:               ev.ToolCallID,
				Name:             ev.ToolName,
				ParentToolCallID: ev.ParentToolCallID,
				// Input is deliberately empty here: the arguments are still
				// streaming. The completion event carries the full JSON; the
				// partial event (EventToolArgsPartial) fills the readable fields
				// in as they arrive so the card is not blank for the whole round.
				Done: false,
			},
		})

	case agentcore.EventToolArgsPartial:
		// Arguments are still streaming but the first fields are readable. Send
		// them so the card shows the command / file immediately instead of an
		// empty spinner until the whole model round finishes (a round can ask
		// for hundreds of calls and take minutes to write). The output fields
		// stay empty: nothing has run yet.
		out = append(out, ai.StreamEvent{
			Type:             "tool_use",
			ParentToolCallID: ev.ParentToolCallID,
			Tool: &ai.ToolCall{
				ID:               ev.ToolCallID,
				Name:             ev.ToolName,
				Input:            ev.ToolInput,
				Done:             false,
				ParentToolCallID: ev.ParentToolCallID,
			},
		})

	case agentcore.EventToolArgs:
		// Arguments are final but the tool has not run yet. Carrying them here
		// is what lets the card show the command / file while it executes —
		// the start event had none, and the end event arrives minutes later.
		// Queued says the call is still waiting for an earlier call of the same
		// batch: its card shows what it WILL run, without pretending to run.
		out = append(out, ai.StreamEvent{
			Type:             "tool_use",
			ParentToolCallID: ev.ParentToolCallID,
			Tool: &ai.ToolCall{
				ID:               ev.ToolCallID,
				Name:             ev.ToolName,
				Input:            toolInputJSON(ev.ToolInput),
				ParentToolCallID: ev.ParentToolCallID,
				Queued:           ev.ToolQueued,
				Done:             false,
			},
		})

	case agentcore.EventToolUpdate:
		// A running tool's output so far. It rides the same tool_use frame as
		// the final result, with Done still false: the block is updated in
		// place (AccumulateBlock replaces Output), so the card grows instead of
		// gaining a second block.
		out = append(out, ai.StreamEvent{
			Type:             "tool_use",
			ParentToolCallID: ev.ParentToolCallID,
			Tool: &ai.ToolCall{
				ID:               ev.ToolCallID,
				Name:             ev.ToolName,
				Input:            toolInputJSON(ev.ToolInput),
				Output:           ev.ToolOutput,
				Done:             false,
				ParentToolCallID: ev.ParentToolCallID,
			},
		})

	case agentcore.EventToolEnd:
		out = append(out, ai.StreamEvent{
			Type:             "tool_use",
			ParentToolCallID: ev.ParentToolCallID,
			Tool: &ai.ToolCall{
				ID:               ev.ToolCallID,
				Name:             ev.ToolName,
				Input:            toolInputJSON(ev.ToolInput),
				Output:           ev.ToolOutput,
				Status:           toolStatus(ev.ToolIsError),
				Done:             true,
				NotFoundThisRun:  ev.ToolNotFound,
				DurationMs:       int(ev.ToolDuration / time.Millisecond),
				ParentToolCallID: ev.ParentToolCallID,
			},
		})

	case agentcore.EventUsage:
		out = append(out, usageEvents(ev)...)
		return out

	case agentcore.EventCompacted:
		out = append(out, t.compactedEvents(ev)...)

	case agentcore.EventDone:
		out = append(out, t.doneEvents(ev)...)

	case agentcore.EventError:
		out = append(out, ai.StreamEvent{
			Type:   "error",
			Error:  errorText(ev.Err),
			Reason: reasonFor(ev.Err),
		})
	}
	return out
}

// usageEvents is the EventUsage branch of translate.
//
// The per-round token totals are NOT forwarded as a `metadata` frame.
//
// One metadata frame per model round is a REPLACEMENT in the executor
// (e.responseMetadata = event.Meta), and the terminal `done` frame only fills
// fields that are still empty. So a turn with tool calls — several rounds —
// recorded the LAST round's tokens, and the `done` total was ignored: usage
// and cost were understated on every multi-round turn.
//
// The CONTEXT SIZE is different and IS forwarded: it is a snapshot of how full
// the window is right now, which only gets better with more frequent updates.
// Persisting it per round is what keeps the next turn from starting with no
// measurement at all — a turn that ends abnormally (an over-long prompt
// rejected by the provider, a server restart) never emits the terminal frame,
// so the number would otherwise be lost and the next turn's compaction gate
// would read the character estimate instead (measured: 52% reported for a
// 1,049,015-token prompt).
//
// Only used/size travel here. The token totals stay turn-scoped so this frame
// cannot overwrite the running total with one round's figure.
func usageEvents(ev agentcore.Event) []ai.StreamEvent {
	if ev.WindowTokens <= 0 {
		return nil
	}
	return []ai.StreamEvent{{
		Type: "usage_update",
		Usage: &ai.UsageState{
			Used: ev.ContextTokens,
			Size: ev.WindowTokens,
		},
	}}
}

// compactedEvents is the EventCompacted branch of translate, split out for the
// same reason toolStatus was: the switch there was one branch over the gocyclo
// limit with it inline.
//
// Two things ride this event: the summary (persisted by the executor so the
// next turn starts compacted) and a user-visible notice.
//
// The notice is deliberately NOT the summary itself. A summary is written for
// the model — dense, factual, and often long — so showing it in the transcript
// would read as an unprompted essay. The user needs to know THAT it happened
// and at what scale.
//
// The notice travels as CONTENT (the assistant bubble's text), not as a
// timeline system row. A /compact turn runs no model round, so the bubble had
// nothing in it at all: the executor classified the turn as empty and stamped
// a "AI returned no content" warning on it, and auto-continue then treated
// that as an abnormally ended turn and resumed the agent — which read the
// literal "/compact" text as its task and started working. Putting the notice
// in the bubble fixes both: the turn has content, and the user sees what
// happened where the reply would have been.
func (t *translator) compactedEvents(ev agentcore.Event) []ai.StreamEvent {
	out := []ai.StreamEvent{{
		Type:    "compacted",
		Summary: ev.Summary,
		// The boundary the executor records. Without it the executor had to
		// write its own newest message id, which marked the turns the engine
		// kept verbatim as "already summarized".
		CompactedThroughHistory:   ev.CompactedThroughHistory,
		CompactedThroughMessageID: ev.CompactedThroughMessageID,
	}}
	if notice := t.compactionNotice(ev.Dropped, ev.SummaryTokens, ev.WindowTokens); notice != "" {
		out = append(out, ai.StreamEvent{Type: "content", Content: notice})
	}
	return out
}

// toolStatus renders the completion status of a tool call.
//
// Split out of translate so the mapping lives in one place; the switch there
// was one branch over the gocyclo limit with it inline.
func toolStatus(isError bool) string {
	if isError {
		return "error"
	}
	return "success"
}

// closeReasoningBefore closes an open reasoning block for any event that
// appends visible content, ends the turn, or splits the reply. An
// EventReasoningDone from a sub-agent closes its own parent's block even
// though it appends nothing.
func (t *translator) closeReasoningBefore(ev agentcore.Event, out *[]ai.StreamEvent) {
	switch ev.Kind {
	case agentcore.EventText, agentcore.EventToolStart, agentcore.EventToolUpdate,
		agentcore.EventToolEnd, agentcore.EventToolArgsPartial, agentcore.EventDone, agentcore.EventError,
		agentcore.EventReasoningDone, agentcore.EventInjected:
		t.closeReasoning(ev.ParentToolCallID, out)
	}
}

// closeReasoning closes the reasoning block belonging to parent, if one is
// open. It is a no-op when that parent has no open block: with parallel
// sub-agents every parent keeps its own block, so one agent's completion must
// not mark another's done — and must not chop the other's stream either.
func (t *translator) closeReasoning(parent string, out *[]ai.StreamEvent) {
	if !t.reasoningOpen[parent] {
		return
	}
	delete(t.reasoningOpen, parent)
	*out = append(*out, ai.StreamEvent{Type: "thinking_done", ParentToolCallID: parent})
}

// toolInputJSON normalizes a tool call's argument blob for the frontend.
//
// A malformed blob would make AccumulateBlock drop the input silently; sending
// it as a JSON string keeps the card readable instead of showing an empty input.
// Shared by the args and end events so both carry the same shape.
func toolInputJSON(raw string) string {
	if raw == "" || json.Valid([]byte(raw)) {
		return raw
	}
	// Marshaling a string cannot fail, so the error is not a branch: a malformed
	// blob always reaches the frontend as a quoted string.
	quoted, _ := json.Marshal(raw)
	return string(quoted)
}

// doneEvents renders the terminal frame.
//
// A budget stop ends the turn the same way a finished one does, so without a
// note the user cannot tell "it gave up" from "it answered". The note is a
// system timeline row (same channel as the compaction notice) because it is not
// part of the model's answer. The done event still carries the stop reason and
// the totals so the ledger records why the turn ended.
func (t *translator) doneEvents(ev agentcore.Event) []ai.StreamEvent {
	var out []ai.StreamEvent
	for _, notice := range t.doneNotices(ev) {
		out = append(out, ai.StreamEvent{
			Type:          "system_message",
			SystemMessage: &ai.SystemMessageData{Content: notice},
		})
	}
	// Context usage for the bottom bar's panel. The engine reports the size of
	// the conversation it just finished and the model's window; the frontend's
	// usage chip keys on size > 0, so without this a built-in agent had no
	// context panel at all (ACP agents report their own).
	//
	// It goes BEFORE the done event: the turn's terminal frame is what makes the
	// UI finalize the reply, and a usage frame arriving after it would land on a
	// turn the client already closed.
	u := newTurnUsage(ev.TotalUsage)
	if ev.WindowTokens > 0 {
		out = append(out, ai.StreamEvent{
			Type:  "usage_update",
			Usage: u.usageState(ev.ContextTokens, ev.WindowTokens),
		})
	}
	return append(out, ai.StreamEvent{Type: "done", Meta: u.metadata(ev.StopReason)})
}

// turnUsage is the built-in backend's token accounting for one turn, in the
// shape every other backend reports.
//
// The engine keeps the provider's raw counters per protocol: OpenAI-style
// prompt_tokens already INCLUDES the cached part, Anthropic's input_tokens
// does not. The ledger, the usage stats page and the context panel all read one
// convention instead — full prompt in inputTokens, cacheHit = the cached part,
// cacheMiss = the rest of the prompt — so the numbers are normalized here, once,
// where the raw counters are still available. Without it a built-in turn's hit
// rate was computed against the uncached remainder on the Anthropic protocol
// (reading 100%) and its miss column stayed 0 in the ledger.
type turnUsage struct {
	// Input is the FULL prompt the provider measured, cached part included.
	Input int
	// Output is the provider's output count; Thought is the thinking part of it.
	Output  int
	Thought int
	// CacheRead / CacheWrite are the provider's cache counters as reported.
	CacheRead  int
	CacheWrite int
	// CacheHit / CacheMiss split the prompt: read from cache vs. billed fresh.
	CacheHit  int
	CacheMiss int
	// Response identity, copied from the provider's response: which model
	// actually answered, the provider's request id, and why the reply ended.
	ResponseModelID string
	RequestID       string
	FinishReason    string
}

func newTurnUsage(u llm.Usage) turnUsage {
	prompt := u.PromptSize()
	t := turnUsage{
		Input:           prompt,
		Output:          u.OutputTokens,
		Thought:         u.ThoughtTokens,
		CacheRead:       u.CacheReadTokens,
		CacheWrite:      u.CacheWriteTokens,
		CacheHit:        u.CacheReadTokens,
		ResponseModelID: u.ResponseModelID,
		RequestID:       u.RequestID,
		FinishReason:    u.FinishReason,
	}
	// The provider's own miss counter wins when it reports one (DeepSeek does);
	// otherwise the miss is the rest of the prompt. A provider that reports no
	// prompt size at all leaves the split unknown rather than inventing a miss
	// count (the panel then hides the hit-rate row instead of showing a
	// fabricated 0%).
	switch {
	case u.CacheMissTokens > 0:
		t.CacheMiss = u.CacheMissTokens
	case prompt > 0:
		if miss := prompt - u.CacheReadTokens - u.CacheWriteTokens; miss > 0 {
			t.CacheMiss = miss
		}
	}
	return t
}

// usageState renders the turn's accounting for the usage_update frame, which is
// what the bottom bar's context panel reads.
func (t turnUsage) usageState(used, size int) *ai.UsageState {
	return &ai.UsageState{
		Used:              used,
		Size:              size,
		InputTokens:       t.Input,
		OutputTokens:      t.Output,
		TotalTokens:       t.Input + t.Output,
		CachedReadTokens:  t.CacheRead,
		CachedWriteTokens: t.CacheWrite,
		ThoughtTokens:     t.Thought,
		CacheHitTokens:    t.CacheHit,
		CacheMissTokens:   t.CacheMiss,
	}
}

// metadata renders the same accounting for the terminal frame, which is what
// the message metadata (and the chat_metadata ledger) persists.
func (t turnUsage) metadata(stopReason string) *ai.Metadata {
	return &ai.Metadata{
		Transport:         "builtin",
		StopReason:        stopReason,
		InputTokens:       t.Input,
		OutputTokens:      t.Output,
		TotalTokens:       t.Input + t.Output,
		CachedReadTokens:  t.CacheRead,
		CachedWriteTokens: t.CacheWrite,
		ThoughtTokens:     t.Thought,
		CacheHitTokens:    t.CacheHit,
		CacheMissTokens:   t.CacheMiss,
		ResponseModelID:   t.ResponseModelID,
		RequestID:         t.RequestID,
		FinishReason:      t.FinishReason,
	}
}

// doneNotices renders the system lines a turn's ending needs.
//
// Two different facts can be true at once — the step budget ran out, and the
// last reply was cut off by the output cap — so this returns a list rather than
// one message. A normal completion returns none.
func (t *translator) doneNotices(ev agentcore.Event) []string {
	var out []string
	// StopOutputLimit already says the cap was hit and that nothing ran; the
	// generic "may be incomplete" line would only repeat it.
	if ev.Truncated && ev.StopReason != agentcore.StopOutputLimit {
		out = append(out, t.localize("BuiltinTruncatedNotice"))
	}
	switch ev.StopReason {
	case agentcore.StopMaxRounds:
		out = append(out, t.localize("BuiltinMaxRoundsNotice", map[string]any{"Rounds": ev.Limit}))
	case agentcore.StopMaxToolCalls:
		out = append(out, t.localize("BuiltinMaxToolCallsNotice", map[string]any{"ToolCalls": ev.Limit}))
	case agentcore.StopOutputLimit:
		out = append(out, t.localize("BuiltinOutputLimitNotice"))
	}
	return out
}

// localize renders one message id in the UI language.
func (t *translator) localize(id string, data ...map[string]any) string {
	locale := t.locale
	if locale == "" {
		locale = model.DefaultLanguage
	}
	return i18n.T(i18n.LocalizerForLocale(locale), id, data...)
}

// compactionNotice renders the user-facing line shown when the conversation was
// compacted.
//
// It names the scale (how many messages were folded away and how full the
// context now is) because "it forgot" and "it summarized" look identical from
// the outside, and only one of them is a problem.
//
// Localized like every other notice this backend writes: the text is persisted
// to the transcript in the active locale, so a hardcoded English line read as a
// bug to a Chinese UI (and did — this was the only notice in the file that
// skipped t.localize).
//
// dropped == 0 is the "nothing to fold" case: a /compact whose conversation
// already fits the keep budget. It still needs a line, or the turn ends with an
// empty bubble (the reported defect).
func (t *translator) compactionNotice(dropped, afterTokens, windowTokens int) string {
	if dropped == 0 {
		return t.localize("BuiltinNothingToCompactNotice")
	}
	if windowTokens <= 0 {
		return t.localize("BuiltinCompactedNoticeNoWindow", map[string]any{"Dropped": dropped})
	}
	pct := afterTokens * 100 / windowTokens
	return t.localize("BuiltinCompactedNotice", map[string]any{"Dropped": dropped, "Pct": pct})
}

// errorText renders a terminal error for the transcript.
func errorText(err error) string {
	if err == nil {
		return "the run failed without a message"
	}
	return err.Error()
}

// reasonFor classifies a terminal error into the structured reason codes the
// frontend localizes. A cancellation is not a failure: it must say so, or the
// user sees "something went wrong" after pressing stop.
func reasonFor(err error) string {
	if err == nil {
		return ai.ReasonRequestFailed
	}
	if isCancellation(err) {
		return ai.ReasonUserCancel
	}
	return ai.ReasonRequestFailed
}
