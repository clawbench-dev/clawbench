// Package agentcore is the built-in agent's execution engine.
//
// It is a plain Go loop: call the model, run the tools it asks for, feed the
// results back, repeat until the model answers without tool calls or a budget
// runs out. It imports nothing from ClawBench except model (for the tool
// policy) and the standard library, so it can be driven from a chat turn, a
// background task, or a test without dragging in the ACP stack or the HTTP
// server.
//
// The engine emits its own Event type rather than ai.StreamEvent. That keeps
// this package a leaf; the chat adapter (internal/ai/backends/builtin) owns the
// translation, which is the only place that needs to know both shapes.
package agentcore

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"clawbench/internal/agentcore/compaction"
	"clawbench/internal/agentcore/llm"
	"clawbench/internal/agentcore/tools"
	"clawbench/internal/model"
)

// Spec is one run: what to do, with what, and under which limits.
type Spec struct {
	// Client is the model endpoint.
	Client llm.Client
	// SystemPrompt is the agent's instructions, before the tool preamble.
	SystemPrompt string
	// Prompt is the user's message for this turn.
	Prompt string
	// History is the prior conversation, oldest first. Empty for a new session.
	History []llm.Message
	// HistoryMessageIDs is parallel to History: the caller's identifier for each
	// replayed turn (0 = synthetic). Compaction reports the boundary as one of
	// these ids so the caller can record how much of ITS OWN transcript the
	// summary stands for, rather than recomputing an index. Empty means the
	// caller keeps no per-message ids; the boundary is then index-only.
	HistoryMessageIDs []int64
	// SessionID is the caller's conversation id. It is sent as the provider's
	// prompt-cache key so the cache follows one conversation instead of every
	// request sharing a route. Empty means "no key" (the provider may still
	// cache by prefix automatically).
	SessionID string
	// ClawbenchSessionID 是 ClawBench 自己的对话 id。与上面的 SessionID 不同：
	// 那个是给模型供应商的缓存键（自托管后端上会被清空），这个是用户界面上那次
	// 对话的真实编号。只用于把「哪一次对话在调这个工具」传给工具（MCP 工具把
	// 它转给应用服务端，审计要记到对话）。
	ClawbenchSessionID string
	// AgentID 是这次回合的专家 id，和 ClawbenchSessionID 一起作为调用方身份。
	AgentID string
	// WorkDir confines every file path the tools touch.
	WorkDir string
	// AllowedPaths widens the confinement beyond WorkDir: a list of directories
	// (anything under them) and files (that exact file) the file tools may also
	// reach when the policy confines to the working directory.
	//
	// Empty means "WorkDir is the only allowed path" — the behavior this had
	// before the list existed. WorkDir stays the base for RELATIVE paths; this
	// list only widens what an absolute path may reach.
	AllowedPaths []string
	// Policy decides which tools exist at all.
	Policy model.ToolPolicy
	// Redact, when set, scrubs credential values from every tool result before
	// it reaches the UI, the stored transcript, or the model. The built-in
	// backend wires it to the turn's credential registry; nil leaves tool output
	// untouched.
	Redact func(string) string
	// RedactionActive reports whether Redact currently has values to scrub.
	// While true, live progress updates are suppressed: a value split across
	// throttled chunks cannot be safely redacted mid-stream, and progress is
	// persisted in streaming rows. Nil with Redact set means "always active".
	RedactionActive func() bool
	// ExtraTools are tools supplied by the caller — MCP servers today, whose
	// names all start with tools.MCPNamePrefix. They are appended to the
	// capability-derived list, so they travel the same declaration, event and
	// result path without this package knowing where they came from.
	//
	// A sub-agent inherits them (childSpec copies Spec), which is intended: a
	// delegated task often needs the same external tools.
	ExtraTools []tools.Tool
	// DeferredMemory, when set, remembers which deferred tools have been
	// loaded in earlier turns of the same conversation. Nil means the loaded
	// set lives only for this run.
	DeferredMemory DeferredMemory
	// Skills supplies the skills this agent may use, for the skill_list /
	// skill_read tools. Nil means "this run has no skill source": those tools
	// are then not declared at all.
	//
	// It is a lookup (not a slice) so a skill installed or git-synced mid-turn
	// appears on the next call, exactly as the injected table does.
	//
	// The tools built from it are NOT gated on Policy: reading a skill the user
	// ticked must keep working when the file tools are confined, which is why
	// they exist instead of pointing the model at read.
	Skills tools.SkillLookup
	// SkillWrite, when set, adds the skill_write tool: the one way this run may
	// change a managed skill. Nil means "read-only skills" (the default for
	// every turn that is not the self-improvement loop).
	//
	// It is a pointer because the hook is optional but NOT nil-able as a value:
	// setting it at all means "this run is allowed to edit managed skills".
	SkillWrite *tools.SkillWriter
	// SkillWriteCreate lets skill_write's create action through. Off by default
	// (the self-improve setting allow_create_skill decides).
	SkillWriteCreate bool
	// SkillWriteCreateDir is the directory a newly created skill is written
	// into (the managed skills root for the scope this run may write). Empty
	// means create has nowhere to write and is refused with an explanation.
	SkillWriteCreateDir string
	// SkillWriteMaxWrites caps how many successful skill_write calls one run
	// may make (0 = unlimited). It backs the self_improve.max_skill_writes
	// setting; the tool refuses further writes once the budget is spent.
	SkillWriteMaxWrites int
	// Confirm, when set, asks the user to approve a change before a mutating
	// tool (skill_write / memory_write) applies it. Nil means the run has no
	// interactive user to ask — the self-improvement pass writes directly.
	Confirm tools.Confirmer
	// ToolNotes explains tools that could not be attached, one line each (for
	// example an MCP server that failed to start). They reach the model so a
	// missing capability is explained rather than silently absent.
	ToolNotes []string
	// Depth is how many delegation levels deep this run is. 0 is the top-level
	// turn; a sub-agent runs at Depth+1. At maxSubagentDepth the task tool is
	// not registered at all, so recursion stops by absence rather than by a
	// call-time refusal the model can argue with.
	Depth int
	// Delegations are the resolved delegation models: each one's id (what the
	// model passes as task's `model` argument), its condition, and the client
	// + limits that sub-task must run with. The backend resolves them because
	// only it knows the providers; agentcore just swaps them in.
	//
	// Only EFFECTIVE entries (model and condition both present) reach here.
	// Empty means "no delegation model": the task tool has no `model` argument
	// and the prompt has no delegation section.
	Delegations []DelegationModel
	// Budget is the turn's shared spend ledger. A nil value is replaced by a
	// fresh one in Run; a sub-agent receives its parent's ledger so the two
	// cannot each spend the full cap.
	Budget *TurnBudget
	// ThinkingEffort is the reasoning level the user picked ("low", "medium",
	// "high"), or "" / "auto" for "let the model decide". It is advisory: a
	// model that does not support reasoning fails the call rather than silently
	// ignoring it, so the user sees which level was rejected.
	ThinkingEffort string
	// MaxOutputTokens caps one model reply. Zero uses the client's default.
	MaxOutputTokens int
	// PromptParts are extra parts appended to THIS turn's user message, after
	// its text. Only images use it: an attached picture must reach the model as
	// a picture, and the prompt text alone only names the file.
	//
	// Deliberately not part of History: earlier turns are replayed without their
	// images, so a long conversation does not re-send every screenshot on every
	// turn.
	PromptParts []llm.Part
	// Injections carries messages that join THIS turn after it has started (the
	// chat queue's "insert into the current reply" action). The engine reads it
	// between model rounds and emits EventInjected at that point.
	//
	// nil means the run cannot be joined — a background task or a sub-agent.
	// A sub-agent must NEVER inherit the parent's mailbox: it runs its own model
	// loop, and a message meant for the parent would be answered inside a task
	// card the user cannot reply to.
	Injections *InjectionMailbox
	// Timeout bounds the whole run. Zero means no extra bound beyond ctx.
	Timeout time.Duration

	// ContextWindow is the model's context window in tokens. Zero means
	// unknown, which disables compaction entirely (guessing a small window
	// would compact conversations that fit).
	ContextWindow int
	// PriorContextTokens is the context size the PREVIOUS turn ended with, as
	// the provider measured it. Zero means "no prior measurement".
	//
	// It exists because the engine has no measurement of its own until its
	// first round returns: at the start of a turn the conversation is rebuilt
	// from stored history, and the only local number is the character-based
	// estimate, which under-counts a tool-heavy transcript by more than half
	// (measured: 452k estimated for a 1,049,910-token prompt). Without this the
	// turn-start compaction gate reads 45% and lets the very first request
	// overflow. The stored size is a FLOOR for that gate only; the first round
	// replaces it with a fresh measurement.
	PriorContextTokens int
	// ForceCompact asks the run to compact the conversation BEFORE its first
	// model call, whatever the size gate says.
	//
	// It exists for the user-issued "/compact" command. The gate above is a
	// THRESHOLD (75% of the window), and a session can sit under it forever
	// while still being too big for the endpoint — measured: a tool-heavy
	// session estimated at 662,619 against a 1,000,000 window, where the
	// provider was already rejecting the prompt at 1,049,382 tokens. There was
	// no way for the user to say "compact anyway": the command only existed for
	// ACP agents, and for the built-in one the text reached the model as prose.
	//
	// With this set, the turn performs one compaction pass (or more, while the
	// conversation still shrinks) and then answers the user's prompt as usual.
	// The gate is bypassed, not weakened: a session that really fits is still
	// left alone by every other turn.
	ForceCompact bool
	// PriorSummary is a summary from an earlier compaction, carried in from the
	// stored session so it survives a turn boundary. When non-empty it replaces
	// the oldest history rather than being appended to it.
	PriorSummary string
	// Summarize produces a summary for compaction. When nil, compaction still
	// runs but falls back to a deterministic digest that records what happened
	// without asking a model — worse prose, same facts.
	Summarize SummarizeFunc
	// CompactInstructions is extra focus for the summary, given by the user
	// after "/compact". Appended to the instruction as "Additional focus: …".
	CompactInstructions string
	// CompactSettings are this run's compaction tunables (enabled, reserve,
	// keep-recent budget). Zero value = package defaults.
	CompactSettings compaction.Settings
}

// SummarizeKind selects the instruction a summarization call uses.
type SummarizeKind string

const (
	// SummarizeInitial is the FIRST compaction of a session (structured
	// checkpoint prompt).
	SummarizeInitial SummarizeKind = "initial"
	// SummarizeUpdate folds new messages into an existing summary.
	SummarizeUpdate SummarizeKind = "update"
	// SummarizeTurnPrefix summarizes the earlier part of a turn that is still
	// in progress (a split turn).
	SummarizeTurnPrefix SummarizeKind = "turn_prefix"
)

// SummaryRequest is one summarization call.
type SummaryRequest struct {
	// Conversation is the rendered text being folded away.
	Conversation string
	// PreviousSummary is the summary this pass replaces ("" on the first one).
	PreviousSummary string
	// Kind picks the instruction. The backend maps it to the matching prompt;
	// keeping it a kind rather than a prompt string keeps the prompt text in
	// one place.
	Kind SummarizeKind
	// Focus is the user's "/compact <words>" instructions, appended to the
	// instruction as "Additional focus: …" (pi's customInstructions).
	Focus string
}

// SummaryResult is what a Summarize call returns.
type SummaryResult struct {
	Text string
	// Usage is the provider's accounting for the summary call itself. It is
	// added to the turn's ledger so the cost of compacting is not invisible
	// (pi reports it the same way).
	Usage llm.Usage
}

// SummarizeFunc produces a summary for one compaction pass.
type SummarizeFunc func(ctx context.Context, req SummaryRequest) (SummaryResult, error)

// EventKind discriminates a run Event.
type EventKind string

const (
	// EventText is an incremental piece of the answer.
	EventText EventKind = "text"
	// EventReasoning is an incremental piece of the model's reasoning.
	EventReasoning EventKind = "reasoning"
	// EventToolStart announces a tool call before it runs.
	EventToolStart EventKind = "tool_start"
	// EventToolArgs carries a call's arguments once they are complete, just
	// before the tool runs. The start event cannot: arguments stream in after
	// it, so a tool that runs for minutes had no summary — no command, no file —
	// until its result arrived.
	EventToolArgs EventKind = "tool_args"
	// EventToolArgsPartial carries the arguments a call has streamed SO FAR,
	// while the model is still writing them. It is what lets the card show the
	// command / file the moment the first field lands instead of an empty card
	// with a spinner until the whole model round finishes: the start event has
	// no arguments by design, and EventToolArgs fires only after the round.
	// The payload is always valid JSON (a tolerant scan of the fragment), and
	// EventToolArgs still carries the authoritative final value.
	EventToolArgsPartial EventKind = "tool_args_partial"
	// EventToolUpdate reports a running tool's output SO FAR. It is not a
	// result: the call is still going, and the text is a prefix that may be
	// revised (a tool that keeps only the tail drops earlier bytes). The final
	// EventToolEnd carries the authoritative output.
	EventToolUpdate EventKind = "tool_update"
	// EventToolEnd reports a finished tool call.
	EventToolEnd EventKind = "tool_end"
	// EventUsage reports token accounting for one model round.
	//
	// ContextTokens and WindowTokens ride along so the caller can persist how
	// full the context is AFTER EACH ROUND rather than only when the turn ends.
	// That matters because a turn can end abnormally (the provider rejects an
	// over-long prompt, the server restarts) and the terminal event is then the
	// only place the number would ever have been written — leaving the next
	// turn with no measurement at all and a compaction gate that reads the
	// character estimate. Measured on a real session: a turn ran 4.4 hours and
	// was interrupted by a restart, so its usage rows were all zero and the next
	// turn's gate saw 52% for a 1,049,015-token prompt.
	EventUsage EventKind = "usage"
	// EventCompacted reports that the conversation was rewritten into a summary.
	// It is user-visible: silently forgetting earlier turns reads as the agent
	// breaking, so the UI is told what happened and how much was folded away.
	EventCompacted EventKind = "compacted"
	// EventDone is the terminal success event.
	EventDone EventKind = "done"
	// EventError is the terminal failure event.
	EventError EventKind = "error"
	// EventReasoningDone closes the reasoning block of the event's parent.
	//
	// It exists for sub-agents: their run ends by emitting EventDone, which the
	// parent's event pump deliberately swallows (a child's terminal event must
	// not end the parent's turn). Without an explicit close the child's last
	// reasoning block would stay "in progress" forever, which the UI renders as
	// a spinner with no body.
	EventReasoningDone EventKind = "reasoning_done"
	// EventInjected reports that a message injected mid-turn has just entered
	// the conversation, at the boundary between two model rounds. It is the
	// point where the assistant reply splits into a "before" and an "after"
	// half, so the caller can persist the two halves in conversational order.
	EventInjected EventKind = "injected"
)

// Event is one update from a run.
type Event struct {
	Kind EventKind

	Text      string
	Reasoning string

	// Tool fields, set on EventToolStart / EventToolEnd.
	ToolCallID  string
	ToolName    string
	ToolInput   string
	ToolOutput  string
	ToolIsError bool
	// ToolNotFound marks a call the model made to a tool this run does not
	// have (a hallucinated name). It is a FACT known here — the tool index was
	// consulted — not an inference from the error text, so downstream code can
	// drop the block without pattern-matching prose that any backend may word
	// differently.
	ToolNotFound bool
	ToolDuration time.Duration
	// ToolQueued marks an EventToolArgs for a call that is WAITING for an
	// earlier call in the same batch to finish.
	//
	// A round can request several calls at once, and the UI opens a card for
	// each while the arguments are still streaming. Only the first call of a
	// sequential batch starts immediately, so without this flag the other cards
	// either sat blank (no command, no file) until their turn came or, once
	// their arguments were announced, all looked like they were running at the
	// same time. The flag says "announced, not started": the UI paints a
	// waiting state, and the call's own args event (ToolQueued false, emitted
	// right before it runs) clears it.
	ToolQueued bool

	Usage *llm.Usage
	Err   error

	// ClientUserMessageID is set on EventInjected: the caller's id for the
	// message that just joined the turn. It is the split point for the reply.
	ClientUserMessageID string

	// ParentToolCallID is the id of the task call that spawned the sub-agent
	// which produced this event, or "" for top-level output. The event pump
	// stamps it on everything a child emits; the frontend groups those blocks
	// under the task card.
	ParentToolCallID string

	// Summary carries the compaction summary. It is set on EventCompacted (the
	// text that just replaced the dropped turns) and on EventDone (the latest
	// summary, so the caller can persist it across the turn boundary and the
	// next turn starts from the compacted state instead of re-summarizing the
	// same history).
	Summary string
	// Dropped is set on EventCompacted: how many messages the summary replaced.
	Dropped int
	// CompactedThroughHistory is set on EventCompacted: the INDEX in
	// Spec.History of the last stored message that was folded into the summary,
	// or -1 when no stored message was folded (only this turn's tool results
	// were, or the caller passed no history at all).
	//
	// It exists because Dropped alone cannot tell a caller WHAT to stop
	// replaying: the engine keeps the most recent turns verbatim, so "I folded
	// the older part" is not "everything finalized so far is now the summary".
	// A caller that wrote its own newest message id as the boundary dropped the
	// deliberately kept turns on the next turn — they were skipped as "covered"
	// while the summary did not mention them.
	CompactedThroughHistory int
	// CompactedThroughMessageID carries the same boundary as an opaque
	// caller-side identifier (ChatRequest.HistoryMessage.ID): the engine does
	// not interpret it, it only passes it back so the caller does not have to
	// rely on the two histories having the same indexes.
	CompactedThroughMessageID int64
	// SummaryTokens and WindowTokens are set on EventCompacted: the estimated
	// size after compaction and the model's window, so the UI can say how full
	// the context is. WindowTokens is also set on EventDone (see ContextTokens).
	SummaryTokens int
	WindowTokens  int
	// ContextTokens is set on EventDone: the size of the conversation that will
	// be replayed on the next turn (system prompt + summary + history + this
	// turn), as the provider measured it — its own count for the last request,
	// plus a local estimate of only what was appended since (see
	// runner.contextTokens). It is the same number the compaction threshold
	// reads, so the usage panel and the threshold agree on what "used" means.
	// Zero when the window is unknown — without a window there is no
	// percentage to show.
	ContextTokens int

	// StopReason is set on EventDone: why the run ended (see the Stop*
	// constants). "complete" is the normal case.
	StopReason string
	// Limit is set on EventDone when a budget stopped the run: the cap that
	// was hit. It is NOT the same as Rounds/ToolCalls — the closing summary is
	// one model call past the cap, so reporting the totals as the limit would
	// name a number the user never configured.
	Limit int
	// Truncated is set on EventDone when the run ended while the model's reply
	// was still cut off at the output cap (the continuation budget ran out).
	// The answer is then a prefix and the UI should say so.
	Truncated bool
	// Rounds and ToolCalls are set on EventDone: the run's totals.
	Rounds    int
	ToolCalls int
	// TotalUsage is set on EventDone: summed across every round, not just the
	// last one. EventUsage carries the per-round figure.
	TotalUsage llm.Usage
}

// RunResult summarizes a completed run. It is what an internal caller (a
// background task that has no user to stream to) gets back.
type RunResult struct {
	// Text is the model's final answer.
	Text string
	// Rounds is how many model calls the run made.
	Rounds int
	// ToolCalls is how many tools ran.
	ToolCalls int
	// Usage is the summed token usage across rounds.
	Usage llm.Usage
	// StopReason explains why the run ended: "complete" when the model
	// answered on its own, otherwise "max_rounds" / "max_tool_calls" /
	// "output_limit" / "timeout" / "cancelled" / "error".
	StopReason string
	// Summary is the latest compaction summary, or "" when the run never
	// compacted. A caller persists it so the next turn starts from the
	// compacted state instead of re-summarizing the same history.
	Summary string
	// Truncated reports that the run ended while the model's reply was still
	// cut off at the output cap: Text is a prefix, not a finished answer. A
	// caller that produces an artifact (rather than a chat turn) must not treat
	// it as complete.
	Truncated bool
}

// Stop reasons.
const (
	StopComplete     = "complete"
	StopMaxRounds    = "max_rounds"
	StopMaxToolCalls = "max_tool_calls"
	// StopOutputLimit means the model kept cutting its reply off at the
	// output cap while asking for tool calls, so none of them could run.
	StopOutputLimit = "output_limit"
	StopError       = "error"
)

// Run executes one turn, streaming events on the returned channel.
//
// The channel always closes. Exactly one terminal event (EventDone or
// EventError) is sent before it closes, so a consumer can distinguish "the run
// finished" from "the producer died".
//
// A caller that stops reading MUST keep draining the channel: the producer
// blocks on it, so abandoning it leaks the goroutine.
func Run(ctx context.Context, spec Spec) <-chan Event {
	if spec.Budget == nil {
		spec.Budget = NewTurnBudget()
	}
	ch := make(chan Event, 64)
	go func() {
		defer close(ch)
		r := &runner{spec: spec, ch: ch}
		// A panic anywhere below — a tool, a malformed provider response, a
		// bug in this package — must not take the server down. This agent runs
		// inside the ClawBench process, so an unrecovered panic is an outage
		// for every other session and feature; an ACP backend would only lose
		// its own child process. Turn it into the run's terminal error instead.
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("agentcore: panic during run",
					"panic", rec, "stack", string(debug.Stack()))
				// A panic after the terminal event (e.g. in a deferred cleanup)
				// must not emit a second one.
				if !r.terminated {
					r.discardInjections("panic")
					r.emit(Event{Kind: EventError, Err: fmt.Errorf("internal error: %v", rec)})
				}
			}
		}()
		r.run(ctx)
	}()
	return ch
}

// RunSync executes one turn and returns the result, discarding intermediate
// events. This is the entry point for background tasks, which have no UI.
//
// onEvent, when non-nil, still receives every event — that is how a task can
// log progress without being a chat turn.
func RunSync(ctx context.Context, spec Spec, onEvent func(Event)) (RunResult, error) {
	var (
		text   strings.Builder
		res    = RunResult{StopReason: StopComplete}
		runErr error
	)
	for ev := range Run(ctx, spec) {
		if onEvent != nil {
			onEvent(ev)
		}
		switch ev.Kind {
		case EventText:
			// A sub-agent's text is part of the transcript, not of the parent's
			// answer. A background task has no UI to group it under a card, so
			// including it here would paste the child's narration into the
			// generated artifact.
			if ev.ParentToolCallID == "" {
				text.WriteString(ev.Text)
			}
		case EventDone:
			res.StopReason = ev.StopReason
			res.Rounds = ev.Rounds
			res.ToolCalls = ev.ToolCalls
			res.Usage = ev.TotalUsage
			res.Summary = ev.Summary
			res.Truncated = ev.Truncated
		case EventError:
			res.StopReason = StopError
			runErr = ev.Err
		}
	}
	res.Text = text.String()
	return res, runErr
}

// runner holds the mutable state of one run.
type runner struct {
	spec Spec
	ch   chan<- Event

	messages  []llm.Message
	toolList  []tools.Tool
	toolIndex map[string]tools.Tool
	// loadedDeferred is the set of deferred tools whose declaration tool_search
	// has already handed to the model this run; they are declared from the next
	// round on. Per-run: a new turn starts with nothing loaded.
	loadedDeferred map[string]bool
	// deferredChanged marks that the loaded set grew since the system prompt
	// was built, so the <tools> section has to be rebuilt.
	deferredChanged bool
	// subagentSlots holds the fan-out decision for the calls of the batch being
	// executed, keyed by tool-call id: a positive value is the reserved ordinal
	// (1-based), 0 is a refusal by the per-turn cap.
	//
	// The decision is made by the batch scheduler BEFORE any tool goroutine
	// starts (reserveSubagentSlots), because a slot taken inside the goroutine
	// is first-come-first-served and the loser would be whoever lost a
	// scheduling race. Written only on the scheduler goroutine, read-only
	// afterwards from the task goroutines — the goroutine start is the happens-
	// before edge, so no lock is needed.
	subagentSlots map[string]int
	// skillReadMarks is the run's "which skills did skill_read open" set, shared
	// by skill_read (which marks) and skill_write (which refuses an unmarked
	// skill). One per run: a mark from another turn must not count.
	skillReadMarks *tools.SkillReadMarks
	// The run's own spend ledger. Written by this run's model rounds AND by
	// every sub-agent it spawns, which reports from its own goroutine — so
	// every write and read goes through addUsage / usageTotal under usageMu.
	// A bare `+=` here lost one report's numbers whenever two parallel
	// children finished at the same moment.
	usageMu sync.Mutex
	usage   llm.Usage
	// measured is the prompt size the provider reported for the last model
	// round, and measuredAt is how many messages r.messages held when that
	// round was sent. Together they are the anchor the context size is computed
	// from: measured for everything the provider actually counted, plus a local
	// estimate of only what has been appended since.
	//
	// This replaced an estimate of the WHOLE conversation, which was wrong by
	// more than 2x on a tool-heavy session (JSON, paths, punctuation cost far
	// more tokens per character than prose): the panel showed 45% of a
	// 1,000,000-token window while the provider answered "prompt is too long:
	// 1049910 tokens". Compaction gated on the same number, so it never fired.
	measured   int
	measuredAt int
	// prior is the context size the PREVIOUS turn ended with (Spec.
	// PriorContextTokens), scaled by any rewrite this run performed. It is a
	// FLOOR for the turn-start gate only: see contextTokens.
	prior int
	// overflowRecoveryAttempted records that the provider already refused this
	// run's prompt as too long and the conversation was folded once to recover.
	// One attempt only: a second refusal means folding cannot help, and
	// retrying would spend another summarizer call to fail the same way.
	overflowRecoveryAttempted bool
	// overflowFold marks the single compaction pass that runs while recovering
	// from an overflow refusal: the window number is not trustworthy then, so
	// the budget comes from the conversation itself (see compactionBudget).
	overflowFold bool
	// lengthRecoveryAttempted records that the one allowed "reply stopped below
	// the output cap → compact and continue" attempt has been spent.
	lengthRecoveryAttempted bool
	// toolSpecsTokens is the estimated cost of the tool declarations sent with
	// every request, so the size gate counts what the provider counts.
	toolSpecsTokens int
	// system is the prompt built for this run, kept so the terminal event can
	// report how much of the window the conversation occupies. Compaction uses
	// the same string, so the number the UI shows is the number that triggers
	// compaction.
	system string
	// summary is the most recent compaction summary, reported on EventDone so
	// the caller can persist it across the turn boundary.
	summary string
	// nudges counts how many times a model round produced neither text nor a
	// tool call and was answered with a continuation prompt. Capped so a
	// provider that keeps returning nothing cannot loop forever.
	nudges int
	// truncations counts how many times a reply was continued after the
	// endpoint cut it off at the output cap.
	truncations int
	// truncatedToolRounds counts consecutive rounds that were cut off at the
	// output cap WHILE asking for tool calls. Such a round runs nothing, so a
	// model that keeps re-issuing the same oversized batch makes no progress;
	// see maxTruncatedToolRounds.
	truncatedToolRounds int
	// lastTruncated records that the most recent round was cut off at the
	// output cap, so the terminal event can say the answer may be incomplete.
	lastTruncated bool
	// closed records that the budget's closing round already ran. A message
	// injected during that round gets a normal round instead of a second
	// hand-off: the closing prompt is a summary of what was done, not an answer
	// to the new question.
	closed bool
	// terminated records that a done/error event was already sent. The panic
	// guard reads it so a panic after the terminal event cannot emit a second.
	terminated bool
}

// maxEmptyRoundNudges bounds how many times one run asks the model to continue
// after a round that produced nothing visible.
//
// One is enough for the case this exists for (a reasoning-only round, or a
// reply truncated before any content arrived). More would just burn model calls
// against an endpoint that is consistently returning empty responses.
const maxEmptyRoundNudges = 1

// maxTruncationContinuations bounds how many times one run continues a reply
// that the endpoint cut off at its output cap.
//
// Each continuation is a full model round (and costs a round of the budget), so
// an unbounded loop would turn a too-small max_tokens into a very expensive
// turn. Two continuations cover a long answer split into three parts; past that
// the run ends and says the reply may be incomplete.
const maxTruncationContinuations = 2

// maxTruncatedToolRounds bounds how many rounds in a row may be cut off at the
// output cap while asking for tool calls.
//
// Such a round executes nothing, so a model that answers the refusal by
// re-issuing the same oversized batch makes no progress — and the round budget
// is unlimited by default, so it would spin until the user stops it. Three
// rounds is enough for a model that listens to the "one call per reply" hint
// and still splits a batch; past that the turn ends and says why.
const maxTruncatedToolRounds = 3

// truncationNudge asks the model to carry on from a cut-off reply.
//
// "Do not repeat" matters: without it the model usually restarts the answer
// from the beginning, which duplicates everything the user already read.
const truncationNudge = "Your previous reply was cut off by the output-token limit. " +
	"Continue from exactly where it stopped, without repeating anything you already wrote " +
	"and without starting over."

// emptyRoundNudge is sent when a round produced neither text nor a tool call.
//
// Such a round is a stall, not an answer: the model reasoned and then stopped,
// which used to end the turn with nothing visible. Naming both acceptable
// outcomes ("result" or "next tool call") keeps it from answering the nudge
// with another empty round.
const emptyRoundNudge = "Your previous reply contained no message to the user and no tool call. " +
	"Continue the user's task now: either take the next step with a tool call, " +
	"or, if the task is already finished, state the result in your reply."

// toolCallsExhausted reports whether the per-turn tool-call budget has been
// spent. A budget of zero means unlimited.
func (r *runner) toolCallsExhausted() bool {
	limit := r.spec.Policy.ToolCalls()
	return limit > 0 && r.spec.Budget.ToolCalls() >= limit
}

func (r *runner) run(ctx context.Context) { //nolint:gocognit,gocyclo // 一轮对话的主循环：事件分发与收尾是一条流程
	if r.spec.Client == nil {
		r.fail(fmt.Errorf("no model endpoint is configured for this agent"))
		return
	}

	runCtx := ctx
	if r.spec.Timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, r.spec.Timeout)
		defer cancel()
	}

	r.buildTools()
	system := r.prepareConversation()
	env := r.toolEnv(runCtx)

	// Compact once up front if the replayed history already overflows. Doing it
	// here (rather than only inside the loop) means the FIRST model call of the
	// turn is already sized correctly, instead of failing and being retried.
	//
	// A user-issued "/compact" (Spec.ForceCompact) takes the forced path
	// instead: it runs even when the size gate would say "it fits", because the
	// gate is a threshold and a session can sit below it while the endpoint is
	// already refusing the prompt.
	//
	// The forced path ENDS the turn. The command is the whole request — the
	// user asked for a compaction, not for work — and running a model round
	// afterwards made the agent read the literal text "/compact" as its task
	// and start doing things (observed: a user sent /compact and got 800 tool
	// calls in reply). ACP agents behave the same way: their /compact is a
	// command, not a prompt.
	if r.spec.ForceCompact {
		r.compactForced(runCtx, system)
		r.finish(StopComplete, 0)
		return
	}
	r.compactIfNeeded(runCtx, system)

	for {
		// A sub-agent may have loaded a tool while this turn was running, and
		// tool_search may have loaded one in the previous round: fold both into
		// this run's set and rebuild the prompt's tool lines to match.
		r.syncDeferredFromMemory()
		if r.deferredChanged {
			system = r.rebuildSystemPrompt()
			r.refreshToolSpecsTokens()
			r.deferredChanged = false
		}
		round, ok := r.beginRound(runCtx, system)
		if !ok {
			return
		}

		out, err := r.runModelRound(runCtx, system, true, round)
		if err != nil {
			// A refusal for an over-long prompt is recoverable: fold the
			// conversation and try the same round again. Without this the turn
			// dies on the spot — and auto-continue then re-sends the very same
			// prompt, so the user sees the same error twice and nothing was
			// gained (observed: a session whose every turn ended this way, with
			// all five usage rows zero and no compaction ever attempted).
			if r.recoverFromOverflow(runCtx, system, err) {
				continue
			}
			r.endRoundWithError(runCtx, err)
			return
		}

		r.lastTruncated = out.truncated
		// A cut-off round that asked for tools runs none of them, so this is the
		// only path where a model can repeat itself without making progress.
		if out.truncated && len(out.calls) > 0 {
			r.truncatedToolRounds++
		} else {
			r.truncatedToolRounds = 0
		}
		r.recordAssistantTurn(out.texts, out.calls, out.thinking)

		// No tool calls means the model is answering. That is the normal end —
		// but only when it actually finished saying something: a reply cut off
		// at the output cap is a prefix, and a round with no text at all is a
		// stall.
		if len(out.calls) == 0 {
			// A reply cut off BELOW the output cap is context pressure, not a
			// small max_tokens: the provider stopped early because the prompt
			// filled the window (pi's isRecoverableLength). Compact first, then
			// ask it to carry on — continuing against the same full window
			// would just be cut off again.
			if r.recoverTruncatedByCompacting(runCtx, system, out) {
				continue
			}
			if r.finishAfterAnswer(out) {
				return
			}
			continue
		}

		results := r.executeTools(env, out)
		if runCtx.Err() != nil {
			r.finishCancelled()
			return
		}
		r.recordToolResults(results)

		// A single turn can overflow the window on its own: reading a large file
		// or running a verbose command adds tens of thousands of tokens in one
		// step, and a few rounds of that exceed any window. Compacting here —
		// between rounds, never mid-exchange — is what keeps a long tool loop
		// from dying at round 3 of a task that would have finished at round 5.
		r.compactIfNeeded(runCtx, system)

		// Two conditions stop the loop before the next tool round: the model
		// kept exceeding the cap so every call was refused and nothing ran (stop
		// instead of re-refusing the same batch), or the per-turn tool budget is
		// spent. Either way the closing round says what happened.
		if reason := r.stopReason(); reason != "" {
			r.closed = true
			if r.finishWithClosing(runCtx, reason, system) {
				return
			}
			continue
		}
	}
}

// prepareConversation seeds r.messages with the stored history, an earlier
// compaction's summary (first), and this turn's prompt; returns the system
// prompt for the round. Split out of run() so its branch count stays readable.
func (r *runner) prepareConversation() string {
	// The conversation starts from the stored history plus this turn's prompt.
	// The history is NOT copied on purpose: compaction identifies the replayed
	// messages by their position at the front of the conversation (see
	// historyBoundary). Every step below REPLACES r.messages instead of writing
	// into it, so the caller's slice is never mutated; the defensive copy at the
	// top of foldToolResults covers the one helper that does slice its input.
	r.messages = r.spec.History
	// A summary from an earlier compaction replaces the turns it stood for.
	// It goes FIRST: everything after it is either recent (kept verbatim) or
	// this turn.
	if r.spec.PriorSummary != "" {
		r.messages = append([]llm.Message{compaction.SummaryMessage(r.spec.PriorSummary)}, r.messages...)
	}
	promptMsg := llm.TextMessage(llm.RoleUser, r.spec.Prompt)
	if len(r.spec.PromptParts) > 0 {
		promptMsg.Parts = append(promptMsg.Parts, r.spec.PromptParts...)
	}
	r.messages = append(r.messages, promptMsg)
	// The size the previous turn was measured at, kept as a floor for the gate
	// that runs before this turn's first request (see contextTokens).
	r.prior = r.spec.PriorContextTokens

	system := buildSystemPromptWithDelegation(r.spec.SystemPrompt, r.spec.WorkDir, r.toolList, r.spec.Policy, r.spec.ToolNotes, r.loadedDeferred, r.spec.Delegations)
	r.system = system
	return system
}

// rebuildSystemPrompt regenerates the system prompt after the loaded-deferred
// set changed (a tool_search loaded new tools). Without it the <tools> section
// keeps telling the model to search for a tool it can already call.
func (r *runner) rebuildSystemPrompt() string {
	r.system = buildSystemPromptWithDelegation(r.spec.SystemPrompt, r.spec.WorkDir, r.toolList, r.spec.Policy, r.spec.ToolNotes, r.loadedDeferred, r.spec.Delegations)
	return r.system
}

// toolEnv is the tool-execution environment for one run.
func (r *runner) toolEnv(ctx context.Context) tools.Env {
	return tools.Env{
		Root:              r.spec.WorkDir,
		AllowedPaths:      r.spec.AllowedPaths,
		ConfineToWorkDir:  r.spec.Policy.ConfinesToWorkDir(),
		CommandTimeoutSec: r.spec.Policy.CommandTimeout(),
		Ctx:               ctx,
		// 调用方身份：MCP 工具把它带给服务端（审计要记到对话）。
		SessionID: r.spec.ClawbenchSessionID,
		AgentID:   r.spec.AgentID,
		Confirm:   r.spec.Confirm,
	}
}

// endRoundWithError ends the turn after a failed model round: a cancelled
// context is reported as a cancellation, anything else as a failure.
func (r *runner) endRoundWithError(ctx context.Context, err error) {
	if ctx.Err() != nil {
		r.finishCancelled()
		return
	}
	r.fail(err)
}

// recoverFromOverflow tries to rescue a round the provider refused for being
// too long. It reports whether the loop should run another round.
//
// It fires at most once per run. The reasoning is pi's, which shipped this
// first: one retry is enough to tell "the conversation was too big and folding
// it helped" from "folding cannot help" (a single enormous message, or a model
// whose real window is smaller than the catalog claims), and a second attempt
// would just spend another summarizer call to fail the same way.
//
// It does not need a known window: the provider's refusal IS the measurement.
// That is the point — on a session where the local estimate reads 52% for a
// prompt the provider counts at 1,049,015 tokens, the size gate never fires,
// so this is the only path that can still recover.
func (r *runner) recoverFromOverflow(ctx context.Context, system string, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	if !r.compactEnabled() {
		// The user turned automatic compaction off; the overflow path is part
		// of it (only the manual /compact command bypasses the switch).
		return false
	}
	if r.overflowRecoveryAttempted {
		slog.Warn("agentcore: prompt still too long after compacting once, giving up",
			"err", err)
		return false
	}
	if !llm.IsContextOverflow(err) {
		return false
	}
	r.overflowRecoveryAttempted = true
	slog.Warn("agentcore: prompt rejected as too long, compacting and retrying once",
		"window", r.spec.ContextWindow,
		"messages", len(r.messages),
		"measured", r.measured,
		"err", err)
	// The window is NOT trustworthy on this path — the provider just refused a
	// prompt our numbers said fits, so the "excess over the window" the normal
	// budget computes is zero and compaction would fold nothing. Fold on a
	// fixed share of the conversation instead (see compactionBudget).
	r.overflowFold = true
	folded := r.compactOnce(ctx, system)
	r.overflowFold = false
	if !folded {
		slog.Warn("agentcore: nothing to fold after the overflow refusal",
			"messages", len(r.messages))
		return false
	}
	return true
}

// stopReason reports why the loop must stop before the next tool round, or ""
// when it may continue.
//
// The output-limit case exists because a cut-off round that asked for tools runs
// none of them, so the model can repeat itself without making progress. The
// budget case is the per-turn tool-call cap.
func (r *runner) stopReason() string {
	if r.truncatedToolRounds >= maxTruncatedToolRounds {
		return StopOutputLimit
	}
	if r.toolCallsExhausted() {
		return StopMaxToolCalls
	}
	return ""
}

// beginRound decides whether the turn can run another model round, and
// RESERVES that round's number (1-based) in the same step.
//
// The reservation is atomic (TurnBudget.TakeRound) because parallel sub-agents
// share one ledger: checking "is the cap spent?" and then counting the round
// as two steps lets every child in flight pass the check, and the turn
// overshoots MaxRounds by up to the number of concurrent children.
//
// It absorbs messages injected while the previous round was running — before
// the next model request, the only point at which the turn can see them — and
// emits the boundary event the caller uses to split the assistant reply.
//
// An injected message buys the round that answers it even when the budget is
// spent: the cap exists to stop runaway TOOL loops, and a human typing is not
// one. `closed` keeps the hand-off round from running twice when a message
// arrives during it.
//
// It reports ok=false when the turn ended here.
func (r *runner) beginRound(ctx context.Context, system string) (int, bool) {
	if ctx.Err() != nil {
		r.finishCancelled()
		return 0, false
	}
	injected := r.absorbInjections()
	// Both of these rounds run ABOVE the cap on purpose, so they take a number
	// without asking the budget.
	if injected || r.closed {
		return r.spec.Budget.AddRound(), true
	}
	if round, ok := r.spec.Budget.TakeRound(r.spec.Policy.Rounds()); ok {
		return round, true
	}
	r.closed = true
	if r.finishWithClosing(ctx, StopMaxRounds, system) {
		return 0, false
	}
	// A message arrived during the hand-off round: it gets its own round.
	return r.spec.Budget.AddRound(), true
}

// finishAfterAnswer handles a round that made no tool calls. It reports whether
// the turn ended; false means another round should run.
//
// Three things can keep a "finished" answer going: the endpoint cut it off (ask
// the model to carry on), the round produced nothing at all (nudge it), or a
// message was injected while it was streaming (answer that too).
func (r *runner) finishAfterAnswer(out roundOutput) bool {
	if r.continueTruncated(out) {
		return false
	}
	if r.nudgeEmptyRound(out.texts) {
		return false
	}
	return r.tryFinish(StopComplete, 0)
}

// absorbInjections appends the next injected message to the conversation and
// announces the boundary. It reports whether one was waiting.
func (r *runner) absorbInjections() bool {
	p, ok := r.spec.Injections.Pop()
	if !ok {
		return false
	}
	r.absorb(p)
	return true
}

// absorb records one injected message as a user turn and emits its boundary.
//
// The boundary goes out BEFORE the next model round produces anything, which is
// what lets the caller finalize the reply so far and open a new assistant row
// below the injected message.
func (r *runner) absorb(p PendingInjection) {
	r.messages = append(r.messages, llm.TextMessage(llm.RoleUser, p.Text))
	r.emit(Event{Kind: EventInjected, ClientUserMessageID: p.ClientUserMessageID})
}

// tryFinish ends the turn unless a message was injected after the last model
// round. It reports whether the turn ended.
//
// Popping and sealing happen under one lock: a concurrent Push either supplies
// the returned message (and therefore gets a round) or is refused (and stays in
// the queue). That is the property that keeps "the insertion reported success"
// from ever meaning "nobody answered it".
func (r *runner) tryFinish(reason string, limit int) bool {
	pending, ok, sealed := r.spec.Injections.PopOrSeal()
	if sealed {
		r.finish(reason, limit)
		return true
	}
	if ok {
		r.absorb(pending)
	}
	return false
}

// discardInjections seals the mailbox on a path that cannot run another round
// (cancellation, failure) and logs anything that was accepted but never
// answered.
//
// Those messages are already in chat_history and were announced to the user, so
// they remain visible and unanswered — the same outcome as cancelling a turn
// right after CodeBuddy accepted a steer. The log is the only trace that the
// model never saw them.
func (r *runner) discardInjections(reason string) {
	pending := r.spec.Injections.Seal()
	for _, p := range pending {
		slog.Warn("agentcore: turn ended before an injected message could be answered",
			"client_user_message_id", p.ClientUserMessageID, "reason", reason)
	}
}

// continueTruncated asks the model to carry on after the endpoint cut its reply
// off at the output cap. It reports whether the run should keep going.
//
// The partial reply is already in the conversation (recordAssistantTurn ran), so
// the model sees where it stopped. The cap exists so a model whose output limit
// is far too small cannot burn the whole round budget on continuations.
func (r *runner) continueTruncated(out roundOutput) bool {
	if !out.truncated || r.truncations >= maxTruncationContinuations {
		return false
	}
	r.truncations++
	slog.Info("agentcore: reply hit the output cap, asking the model to continue",
		"round", r.spec.Budget.Rounds(), "continuation", r.truncations)
	r.messages = append(r.messages, llm.TextMessage(llm.RoleUser, truncationNudge))
	return true
}

// recoverTruncatedByCompacting handles the "length stop below the cap" case:
// the reply was cut off, but it had NOT used the output budget the request
// allowed, so the cause is context pressure rather than a small max_tokens.
//
// It compacts once and then appends the continuation prompt (the partial reply
// stays in the conversation, so the model resumes from where it stopped instead
// of starting over). Returns true when it compacted and the loop should run
// another round. pi calls this isRecoverableLength; the guard fires at most once
// per turn because a second refusal means folding cannot help.
func (r *runner) recoverTruncatedByCompacting(ctx context.Context, system string, out roundOutput) bool {
	if !out.truncated || r.lengthRecoveryAttempted {
		return false
	}
	if r.spec.ContextWindow <= 0 || !r.compactEnabled() {
		return false
	}
	// Without a provider output count the stop cannot be told from a genuinely
	// exhausted budget; leave it to the plain continuation path.
	// This compares against the REQUESTED MaxOutputTokens (same as pi): if the
	// server enforces a smaller cap of its own, the condition holds and we may
	// compact once more than strictly needed — harmless, one summary call.
	if out.outputTokens <= 0 || r.spec.MaxOutputTokens <= 0 || out.outputTokens >= r.spec.MaxOutputTokens {
		return false
	}
	// If the continuation budget is already spent, the plain path will stop the
	// turn anyway — compacting here would spend a summary call and then
	// re-ask with no continuation prompt.
	if r.truncations >= maxTruncationContinuations {
		return false
	}
	r.lengthRecoveryAttempted = true
	if !r.compactOnce(ctx, system) {
		return false
	}
	slog.Info("agentcore: reply stopped below the output cap, compacted to continue",
		"output_tokens", out.outputTokens, "max_tokens", r.spec.MaxOutputTokens)
	r.truncations++
	r.messages = append(r.messages, llm.TextMessage(llm.RoleUser, truncationNudge))
	return true
}

// addUsage folds one spend report into the turn's ledger.
//
// The lock is what makes parallel sub-agents safe: each child reports its
// total from its own goroutine, and with several in flight two reports can
// land at the same instant. The identity fields (model that answered, request
// id, finish reason) are "last named wins", same as before.
func (r *runner) addUsage(u llm.Usage) {
	r.usageMu.Lock()
	defer r.usageMu.Unlock()
	r.usage.InputTokens += u.InputTokens
	r.usage.OutputTokens += u.OutputTokens
	r.usage.CacheReadTokens += u.CacheReadTokens
	r.usage.CacheWriteTokens += u.CacheWriteTokens
	r.usage.CacheMissTokens += u.CacheMissTokens
	r.usage.ThoughtTokens += u.ThoughtTokens
	if u.ResponseModelID != "" {
		r.usage.ResponseModelID = u.ResponseModelID
	}
	if u.RequestID != "" {
		r.usage.RequestID = u.RequestID
	}
	if u.FinishReason != "" {
		r.usage.FinishReason = u.FinishReason
	}
}

// usageTotal returns a copy of the turn's spend ledger.
func (r *runner) usageTotal() llm.Usage {
	r.usageMu.Lock()
	defer r.usageMu.Unlock()
	return r.usage
}

// recordMeasured stores the provider's own count for the request it just
// answered, together with how many messages that request carried.
//
// The count is the WHOLE prompt as the provider measured it, which is the only
// number that agrees with the window it enforces: system prompt, tool
// declarations and every replayed message included.
func (r *runner) recordMeasured(promptTokens int) {
	if promptTokens <= 0 {
		return
	}
	r.measured = promptTokens
	r.measuredAt = len(r.messages)
}

// forgetMeasured drops the measurement anchor.
//
// Called whenever r.messages is REWRITTEN rather than appended to: the anchor
// indexes into the old slice, so keeping it would make the delta cover a
// different set of messages than the provider counted.
func (r *runner) forgetMeasured() {
	r.measured = 0
	r.measuredAt = 0
}

// rebaseContext carries the context size across a REWRITE of r.messages.
//
// Both the provider's measurement and the inherited floor describe the
// conversation as it was BEFORE the rewrite, and the anchor indexes into the
// slice that was replaced. The local estimates of the two versions bracket the
// same change, so their RATIO is the scale factor: a conversation that shrank
// to a tenth of its estimated size is taken to have shrunk to a tenth of its
// measured size too.
//
// Subtracting the estimated difference instead would mix the two scales — the
// measurement is often twice the estimate, so removing "20k estimated" from a
// "900k measured" conversation leaves a number that is still far over the
// window and compaction would keep firing on a conversation that now fits.
func (r *runner) rebaseContext(beforeEstimate, afterEstimate int) {
	if beforeEstimate <= 0 || afterEstimate <= 0 {
		r.forgetMeasured()
		r.prior = 0
		return
	}
	// The two estimates come from ConversationTokens, which excludes the tool
	// declarations; the measured number (and the prior floor) include them.
	// Adding the declaration cost to both sides keeps the ratio on one scale.
	// Without it a search-loaded declaration would be scaled down with the
	// conversation on every rewrite and the gate would drift low.
	beforeEstimate += r.toolSpecsTokens
	afterEstimate += r.toolSpecsTokens
	scale := float64(afterEstimate) / float64(beforeEstimate)
	if r.measured > 0 {
		r.measured = int(float64(r.measured) * scale)
		r.measuredAt = len(r.messages)
	}
	if r.prior > 0 {
		r.prior = int(float64(r.prior) * scale)
	}
}

// contextTokens reports how large the conversation is, in tokens.
//
// Two sources, in order of trust:
//
//   - The provider's measurement of the last request (measured), plus a local
//     estimate of ONLY the messages appended since then. The delta is small —
//     a tool round or two — so the estimate's error stays small too, while the
//     bulk of the conversation is counted exactly.
//   - With no measurement yet, the inherited floor (prior: the size the previous
//     turn was measured at) when it is larger than the local estimate, else the
//     estimate itself. The floor exists because the estimate under-counts a
//     tool-heavy transcript by more than half: it read 452,035 for a prompt the
//     provider measured at 1,049,910.
//
// The floor is only ever a FLOOR. History may have been replayed with less than
// the previous turn held (a compaction boundary), so a value that replaced the
// estimate outright would report a size the conversation no longer has.
func (r *runner) contextTokens(system string) int {
	if r.measured > 0 {
		if r.measuredAt > len(r.messages) {
			// The anchor indexes past the slice: the messages were rewritten
			// without going through rebaseContext. Fall back rather than
			// reporting a negative delta.
			return r.localEstimate(system)
		}
		delta := 0
		for _, m := range r.messages[r.measuredAt:] {
			delta += compaction.MessageTokens(m)
		}
		return r.measured + delta
	}
	estimate := r.localEstimate(system)
	if r.prior > estimate {
		return r.prior
	}
	return estimate
}

// localEstimate is the character-based estimate of the whole request: system
// prompt, replayed conversation AND the tool declarations, which every request
// carries and the provider counts in the prompt (pi includes them too).
func (r *runner) localEstimate(system string) int {
	return compaction.ConversationTokens(system, r.messages) + r.toolSpecsTokens
}

// shouldCompact reports whether the conversation has reached the compaction
// threshold, and returns the size it measured.
func (r *runner) shouldCompact(system string) (int, bool) {
	used := r.contextTokens(system)
	if r.spec.ContextWindow <= 0 || len(r.messages) == 0 {
		return used, false
	}
	if r.spec.CompactSettings.Disabled {
		return used, false
	}
	// The measured number (provider count plus local delta) is compared against
	// the trigger, not the local estimate: see contextTokens for why.
	return used, used >= r.spec.CompactSettings.TriggerTokens(r.spec.ContextWindow)
}

// compactEnabled reports whether automatic compaction may run for this turn.
// The forced path (/compact) bypasses it on purpose: the user asked for it.
func (r *runner) compactEnabled() bool {
	return !r.spec.CompactSettings.Disabled
}

// recordAssistantTurn appends the model's reply to the conversation.
//
// Thinking goes FIRST: Anthropic requires the reasoning block to lead the
// assistant turn that carries the tool calls it justified.
//
// A round that produced neither text nor tool calls is NOT recorded: it carries
// no decision, and an assistant turn with nothing but reasoning is rejected by
// some providers once the continuation prompt is appended to the conversation.
func (r *runner) recordAssistantTurn(text []string, calls []llm.ToolCall, thinking *llm.Thinking) {
	if len(text) == 0 && len(calls) == 0 {
		return
	}
	parts := make([]llm.Part, 0, len(text)+len(calls)+1)
	if thinking != nil {
		parts = append(parts, llm.Part{Thinking: thinking})
	}
	for _, t := range text {
		parts = append(parts, llm.Part{Text: t})
	}
	for _, c := range calls {
		parts = append(parts, llm.Part{ToolCall: &llm.ToolCall{
			ID: c.ID, Name: c.Name, Arguments: c.Arguments,
		}})
	}
	if len(parts) > 0 {
		r.messages = append(r.messages, llm.Message{Role: llm.RoleAssistant, Parts: parts})
	}
}

// recordToolResults appends the tool outputs as one message; the clients split
// it per protocol (Anthropic merges blocks into a user message, OpenAI emits one
// tool message per result).
func (r *runner) recordToolResults(results []*llm.ToolResult) {
	parts := make([]llm.Part, 0, len(results))
	for _, res := range results {
		parts = append(parts, llm.Part{ToolResult: res})
	}
	r.messages = append(r.messages, llm.Message{Role: llm.RoleTool, Parts: parts})
}

// nudgeEmptyRound asks the model to continue after a round that produced
// neither text nor a tool call. It reports whether the run should keep going.
//
// Such a round is a stall, not an answer: the model reasoned and then stopped.
// Treating it as the answer is how a turn ends with nothing visible in it. The
// nudge is bounded so a provider that keeps returning nothing cannot loop.
func (r *runner) nudgeEmptyRound(text []string) bool {
	if hasVisibleText(text) || r.nudges >= maxEmptyRoundNudges {
		return false
	}
	r.nudges++
	slog.Info("agentcore: empty model round, asking the model to continue",
		"round", r.spec.Budget.Rounds())
	r.messages = append(r.messages, llm.TextMessage(llm.RoleUser, emptyRoundNudge))
	return true
}

// buildTools materializes the tool list from the policy.
//
// A capability the policy does not grant produces no tool at all — the model
// never learns it exists. That is the whole safety model: it is not a filter
// applied at call time (which a prompt injection can argue with), it is an
// absence.
func (r *runner) buildTools() {
	r.toolIndex = make(map[string]tools.Tool)
	if r.spec.Client == nil {
		return
	}
	policy := r.spec.Policy
	r.toolList = tools.All(policy.Has(model.CapFSRead), policy.Has(model.CapFSWrite), policy.Has(model.CapExec))

	// An image returned by read is only useful if the model can see it.
	// Filtering here (rather than at read time) keeps the tool list stable
	// while still telling the model the truth about its own abilities.
	if !r.spec.Client.SupportsVision() {
		r.toolList = filterVisionlessRead(r.toolList)
	}
	// Delegation is derived, not a capability of its own: a sub-agent with no
	// tools can only talk, which the parent can do itself. Depth is enforced by
	// the tool's ABSENCE, matching the rest of the safety model.
	if r.canDelegate() {
		r.toolList = append(r.toolList, &taskTool{r: r})
	}
	// Skill tools. Deliberately OUTSIDE the capability check above: a ticked
	// skill must stay readable in a sandboxed turn, which is the whole reason
	// these exist (pointing the model at `read` made the work-dir fence refuse
	// every skill outside the project). They are listed last so the prompt
	// shows the general file tools first.
	//
	// Only registered when the caller wired a lookup: a run that has no skill
	// source (a sub-agent of an agent with no skills, a bare unit test) would
	// otherwise advertise two tools that can only ever answer "nothing".
	if r.spec.Skills != nil {
		// One mark set for the whole run: skill_read records what it opened and
		// skill_write refuses to patch a skill this run never opened. The two
		// halves have to share it or the rule cannot be enforced.
		marks := r.skillReadMarks
		if marks == nil {
			marks = tools.NewSkillReadMarks()
			r.skillReadMarks = marks
		}
		r.toolList = append(r.toolList,
			tools.SkillListTool{Lookup: r.spec.Skills},
			tools.SkillReadTool{Lookup: r.spec.Skills, Marks: marks})
		if r.spec.SkillWrite != nil {
			r.toolList = append(r.toolList, tools.SkillWriteTool{
				Lookup:      r.spec.Skills,
				Writer:      *r.spec.SkillWrite,
				AllowCreate: r.spec.SkillWriteCreate,
				CreateDir:   r.spec.SkillWriteCreateDir,
				ReadMarks:   marks,
				MaxWrites:   r.spec.SkillWriteMaxWrites,
			}.ForRun())
		}
	}

	// Caller-supplied tools come last. A name that already exists is dropped
	// rather than appended: providers reject duplicate declarations, and the
	// built-in tool is the one whose behavior this package guarantees.
	seen := make(map[string]bool, len(r.toolList))
	for _, t := range r.toolList {
		seen[t.Name()] = true
	}
	for _, t := range r.spec.ExtraTools {
		if t == nil || t.Name() == "" || seen[t.Name()] {
			continue
		}
		// A caller-supplied tool that names a capability is dropped when THIS
		// run does not hold it: ExtraTools are assembled for the parent's
		// policy, and a sub-task may have narrowed its own (mode "read").
		if g, ok := t.(tools.CapabilityGated); ok && !policy.Has(g.RequiredCapability()) {
			continue
		}
		seen[t.Name()] = true
		r.toolList = append(r.toolList, t)
	}
	for _, t := range r.toolList {
		r.toolIndex[t.Name()] = t
	}
	r.registerDeferredTools()
	r.refreshToolSpecsTokens()
}

// registerDeferredTools wires up deferred (on-demand) tool declarations:
// MCP tools are listed by name only until tool_search loads their declaration.
// tool_search itself is declared in full — it is the one tool the model must
// always be able to see. Loaded tools are remembered for the whole
// conversation when the caller passed a DeferredMemory, so the model searches
// once per conversation, not per turn.
func (r *runner) registerDeferredTools() {
	r.loadedDeferred = make(map[string]bool)
	if r.spec.DeferredMemory != nil && r.spec.ClawbenchSessionID != "" {
		for _, name := range r.spec.DeferredMemory.LoadedDeferred(r.spec.ClawbenchSessionID) {
			r.loadedDeferred[name] = true
		}
	}
	if _, taken := r.toolIndex[toolSearchName]; !taken && r.hasDeferredTools() {
		r.toolList = append(r.toolList, &toolSearchTool{r: r})
		r.toolIndex[toolSearchName] = r.toolList[len(r.toolList)-1]
	}
}

// hasDeferredTools reports whether any tool opts into deferred declaration.
func (r *runner) hasDeferredTools() bool {
	for _, t := range r.toolList {
		if isDeferred(t) {
			return true
		}
	}
	return false
}

// isDeferred reports whether a tool withholds its declaration until loaded.
func isDeferred(t tools.Tool) bool {
	d, ok := t.(tools.Deferred)
	return ok && d.Deferred()
}

// declaredTools is the tool list whose full declaration is sent this round:
// everything except deferred tools that have not been loaded yet.
func (r *runner) declaredTools() []tools.Tool {
	out := make([]tools.Tool, 0, len(r.toolList))
	for _, t := range r.toolList {
		if isDeferred(t) && !r.loadedDeferred[t.Name()] {
			continue
		}
		out = append(out, t)
	}
	return out
}

// deferredTools are the tools tool_search can load.
func (r *runner) deferredTools() []tools.Tool {
	out := make([]tools.Tool, 0, len(r.toolList))
	for _, t := range r.toolList {
		if isDeferred(t) && !r.loadedDeferred[t.Name()] {
			out = append(out, t)
		}
	}
	return out
}

// markDeferredLoaded records that tool_search handed a tool's declaration to
// the model, so the next round declares it.
func (r *runner) markDeferredLoaded(name string) {
	if r.loadedDeferred == nil {
		r.loadedDeferred = make(map[string]bool)
	}
	if r.loadedDeferred[name] {
		return
	}
	r.loadedDeferred[name] = true
	r.deferredChanged = true
	if r.spec.DeferredMemory != nil && r.spec.ClawbenchSessionID != "" {
		r.spec.DeferredMemory.MarkDeferredLoaded(r.spec.ClawbenchSessionID, name)
	}
}

// syncDeferredFromMemory merges the conversation's loaded set (which a
// sub-agent may have extended while this turn was running) into this run's
// set. Called at each round boundary so a tool a child loaded becomes callable
// here without waiting for the next turn.
func (r *runner) syncDeferredFromMemory() {
	if r.spec.DeferredMemory == nil || r.spec.ClawbenchSessionID == "" {
		return
	}
	for _, name := range r.spec.DeferredMemory.LoadedDeferred(r.spec.ClawbenchSessionID) {
		if r.loadedDeferred == nil {
			r.loadedDeferred = make(map[string]bool)
		}
		if !r.loadedDeferred[name] {
			r.loadedDeferred[name] = true
			r.deferredChanged = true
		}
	}
}

// refreshToolSpecsTokens recomputes the declaration cost for the tools that are
// actually declared now (deferred tools only count once loaded).
func (r *runner) refreshToolSpecsTokens() {
	declared := r.declaredTools()
	specs := make([]llm.ToolSpec, 0, len(declared))
	for _, t := range declared {
		s := t.Spec()
		specs = append(specs, llm.ToolSpec{Name: s.Name, Description: s.Description, Parameters: s.Parameters})
	}
	old := r.toolSpecsTokens
	r.toolSpecsTokens = compaction.ToolSpecsTokens(specs)
	// The provider's measurement (r.measured) counted the declarations of the
	// previous request. When a search adds declarations the next request
	// carries more than that, so add the delta — otherwise the gate keeps
	// using the old, smaller number for the rest of the turn.
	if r.measured > 0 && r.toolSpecsTokens != old {
		r.measured += r.toolSpecsTokens - old
	}
}

// DeferredMemory is the conversation-wide record of loaded deferred tools.
//
// A deferred tool's declaration is only sent once tool_search loaded it, and
// the provider refuses calls to tools that are not declared in the current
// request — so without a record the model would have to search again on every
// turn of the same conversation. Implementations must be safe for concurrent
// use (a sub-agent may load a tool while the parent turn is running).
type DeferredMemory interface {
	// LoadedDeferred returns the deferred tool names already loaded for this
	// conversation.
	LoadedDeferred(sessionID string) []string
	// MarkDeferredLoaded records one loaded tool for this conversation.
	MarkDeferredLoaded(sessionID, name string)
}

// DeferredStore is an in-memory DeferredMemory, keyed by conversation id.
// A nil store is never used; callers that want no persistence leave
// Spec.DeferredMemory nil.
type DeferredStore struct {
	mu       sync.Mutex
	sessions map[string]map[string]bool
}

// NewDeferredStore returns an empty store.
func NewDeferredStore() *DeferredStore {
	return &DeferredStore{sessions: map[string]map[string]bool{}}
}

// LoadedDeferred implements DeferredMemory.
func (s *DeferredStore) LoadedDeferred(sessionID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.sessions[sessionID]
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	return out
}

// MarkDeferredLoaded implements DeferredMemory.
func (s *DeferredStore) MarkDeferredLoaded(sessionID, name string) {
	if sessionID == "" || name == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.sessions[sessionID]
	if set == nil {
		set = map[string]bool{}
		s.sessions[sessionID] = set
	}
	set[name] = true
}

// Forget drops a conversation's record (session deleted or archived).
func (s *DeferredStore) Forget(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, sessionID)
}

// DefaultDeferredStore is the process-wide record of loaded deferred tools,
// keyed by ClawBench session id. The built-in backend injects it into every
// turn so a tool searched once stays loaded for the whole conversation.
var DefaultDeferredStore = NewDeferredStore()

// ForgetDeferredSession drops one conversation's loaded-deferred record.
// Called by the service layer when a session is archived or deleted: the
// record is process memory keyed by session id and would otherwise grow with
// every session ever opened.
func ForgetDeferredSession(sessionID string) {
	DefaultDeferredStore.Forget(sessionID)
}

// canDelegate reports whether this run may spawn a sub-agent.
func (r *runner) canDelegate() bool {
	if r.spec.Depth >= maxSubagentDepth {
		return false
	}
	p := r.spec.Policy
	return p.Has(model.CapFSRead) || p.Has(model.CapFSWrite) || p.Has(model.CapExec)
}

// filterVisionlessRead swaps read for a variant that refuses images, so a
// text-only model gets a clear message instead of a corrupt picture.
func filterVisionlessRead(list []tools.Tool) []tools.Tool {
	out := make([]tools.Tool, 0, len(list))
	for _, t := range list {
		if t.Name() == "read" {
			out = append(out, tools.ReadToolNoVision{})
			continue
		}
		out = append(out, t)
	}
	return out
}

// runModelRound performs one streaming model call and collects its tool calls.
//
// allowTools false withholds the tool declarations for this round: the closing
// summary runs that way, because a model that could still call tools would ask
// for work the budget cannot pay for. A provider that emits a tool call anyway
// is ignored rather than announced, so the UI never shows a card whose result
// will never arrive.
func (r *runner) runModelRound(ctx context.Context, system string, allowTools bool, round int) (roundOutput, error) {
	return r.runModelRoundWith(ctx, system, allowTools, round, r.spec.MaxOutputTokens, r.spec.ThinkingEffort)
}

// runModelRoundWith is runModelRound with the per-request knobs exposed, so the
// closing round can ask for a short answer without reasoning.
func (r *runner) runModelRoundWith(ctx context.Context, system string, allowTools bool, round, maxTokens int, effort string) (roundOutput, error) {
	stream, err := r.spec.Client.Stream(ctx, llm.Request{
		System:          system,
		Messages:        r.messages,
		Tools:           r.toolSpecs(allowTools),
		MaxOutputTokens: maxTokens,
		ReasoningEffort: effort,
		SessionID:       r.spec.SessionID,
	})
	if err != nil {
		return roundOutput{}, err
	}

	acc := newRoundAccumulator(allowTools)
	acc.round = round
	for {
		// The channel is drained with an explicit select rather than a range:
		// a client whose Stream implementation ignores its context (a stalled
		// HTTP body, a stub, a future protocol) must not be able to wedge the
		// turn after the user pressed stop.
		var (
			ev llm.Event
			ok bool
		)
		select {
		case <-ctx.Done():
			go drainStream(stream)
			return roundOutput{}, ctx.Err()
		case ev, ok = <-stream:
			if !ok {
				return acc.result(round), nil
			}
		}
		if err := acc.apply(ev, r); err != nil {
			// Drain any remaining events so the producer can exit, then fail.
			go drainStream(stream)
			return roundOutput{}, err
		}
	}
}

// roundOutput is one model round's result.
type roundOutput struct {
	calls    []llm.ToolCall
	texts    []string
	thinking *llm.Thinking
	// truncated means the endpoint stopped at its output cap: the reply is a
	// prefix of what the model was writing.
	truncated bool
	// outputTokens is the provider's output count for this round. It tells a
	// reply cut off by context pressure (well below the requested cap) from one
	// that genuinely used its whole output budget (pi's isRecoverableLength).
	outputTokens int
}

// toolSpecs declares the tools for one round, or none when the round must not
// call any.
func (r *runner) toolSpecs(allowTools bool) []llm.ToolSpec {
	if !allowTools {
		return nil
	}
	specs := make([]llm.ToolSpec, 0, len(r.toolList))
	for _, t := range r.declaredTools() {
		s := t.Spec()
		specs = append(specs, llm.ToolSpec{Name: s.Name, Description: s.Description, Parameters: s.Parameters})
	}
	return specs
}

// roundAccumulator collects one model round's output as its events arrive.
//
// It is a separate type rather than locals in runModelRound so the event switch
// (one case per stream event, each with its own rule) does not live inside the
// read loop, where the two concerns made the function hard to follow and hard
// to keep under the complexity limit.
type roundAccumulator struct {
	// allowTools is false for the closing round: tool calls are dropped instead
	// of announced.
	allowTools bool
	// texts holds the round's text runs, one entry per contiguous run — NOT one
	// per stream delta. See the KindText case in apply for why the distinction
	// matters on the wire.
	texts []string
	calls []llm.ToolCall
	// partial holds each call's argument fragments by SLOT (the position of the
	// call in calls), not by the provider's index: a provider may number its
	// slots however it likes.
	partial []*strings.Builder
	// slotByProviderIndex maps a provider's call index to our slot. The two are
	// different numbers: providers stream parallel calls under their own
	// numbering, while calls is ordered by when they started.
	slotByProviderIndex map[int]int
	// lastSlot receives fragments that arrive with no index at all (a provider
	// that omits it); it is the previous behavior, kept only as a fallback.
	lastSlot int
	// partialAnnounced holds, per SLOT, the last partial argument JSON that was
	// announced during streaming, so a later fragment that reveals nothing new
	// (a nested field, a number) does not send a duplicate frame. Empty string
	// means nothing was announced for that call yet.
	partialAnnounced []string
	// partialSentAt is, per SLOT, when its last partial frame went out. The
	// throttle is PER CALL so every card gets its first readable field promptly
	// even when hundreds of calls stream interleaved — one shared window would
	// leave the later cards blank for most of the round.
	partialSentAt []time.Time
	// partialGlobalAt is when ANY partial frame last went out. A short global
	// minimum keeps a round of hundreds of interleaved calls from flooding the
	// client (per-call throttling alone would still allow one frame per call).
	partialGlobalAt time.Time
	// partialInterval / partialGlobalGap are the two windows above. Fields
	// rather than package vars: a test shrinks them on ITS accumulator, so no
	// run can observe another's setting (a shared var would race with Run).
	partialInterval  time.Duration
	partialGlobalGap time.Duration
	// round is this accumulator's 1-based round number, used to mint a stable
	// call id when a gateway omits it (so the start / partial / args / end
	// frames of one call all share one id).
	round     int
	reasoning strings.Builder
	signature string
	// truncated records that the stream ended at the output cap, so the reply
	// is a prefix rather than the whole answer.
	truncated bool
	// outputTokens is the provider's output count for this round (0 when none
	// was reported).
	outputTokens int
}

func newRoundAccumulator(allowTools bool) *roundAccumulator {
	return &roundAccumulator{
		allowTools:          allowTools,
		partial:             make([]*strings.Builder, 0, 4),
		slotByProviderIndex: make(map[int]int),
		lastSlot:            -1,
		partialAnnounced:    make([]string, 0, 4),
		partialSentAt:       make([]time.Time, 0, 4),
		partialInterval:     defaultPartialInterval,
		partialGlobalGap:    defaultPartialGlobalGap,
	}
}

// apply consumes one stream event and reports a terminal stream error.
func (a *roundAccumulator) apply(ev llm.Event, r *runner) error {
	switch ev.Kind {
	case llm.KindText:
		// One text DELTA is not one text BLOCK.
		//
		// Deltas arrive per token ("构建", "和", "重启"), and recording each as
		// its own entry made recordAssistantTurn hand the provider one message
		// part per token. The Anthropic wire renders each part as its own
		// content block, so from the second round on the model was sent its own
		// reply as dozens of two-character blocks. Gateways concatenate them
		// today, but a model that reads block boundaries as paragraph breaks
		// sees a fragmented transcript and can imitate that formatting.
		//
		// A round's text runs are contiguous, so merging into the last entry
		// loses nothing: recordAssistantTurn already places all text before all
		// calls of the round.
		if n := len(a.texts); n > 0 {
			a.texts[n-1] += ev.Text
		} else {
			a.texts = append(a.texts, ev.Text)
		}
		r.emit(Event{Kind: EventText, Text: ev.Text})

	case llm.KindReasoning:
		a.reasoning.WriteString(ev.Reasoning)
		r.emit(Event{Kind: EventReasoning, Reasoning: ev.Reasoning})

	case llm.KindReasoningSignature:
		// Needed to replay the block when this turn also calls tools.
		a.signature = ev.Signature

	case llm.KindToolCallStart:
		a.startToolCall(ev, r)

	case llm.KindToolCallDelta:
		a.appendToolArgs(ev, r)

	case llm.KindUsage:
		if ev.Usage != nil {
			a.outputTokens = ev.Usage.OutputTokens
			// The identity is not a counter: the LAST round that named a model
			// wins. A gateway may route round 1 to one model and round 2 to
			// another, and the message's "what answered" should be the one
			// that wrote the reply the user reads.
			r.addUsage(*ev.Usage)
			// The provider's own count for THIS request: the anchor every later
			// context-size number is computed from. Recorded before the turn's
			// reply is appended, so the anchor indexes the messages the provider
			// actually saw.
			r.recordMeasured(ev.Usage.PromptSize())
			// The size AFTER this round, so the caller can persist it right now
			// instead of waiting for a terminal event that may never come.
			r.emit(Event{
				Kind:          EventUsage,
				Usage:         ev.Usage,
				ContextTokens: r.contextTokens(r.system),
				WindowTokens:  r.spec.ContextWindow,
			})
		}

	case llm.KindError:
		return ev.Err

	case llm.KindDone:
		// Terminal; the channel closes next. The truncation flag rides the
		// done event.
		a.truncated = ev.Truncated
	}
	return nil
}

// startToolCall opens the slot for a call and announces it, so the UI can show
// a card before the arguments have finished streaming.
func (a *roundAccumulator) startToolCall(ev llm.Event, r *runner) {
	if !a.allowTools {
		// Tools were withheld for this round; a call here would open a card
		// that can never complete.
		return
	}
	slot := len(a.calls)
	if ev.ToolCall.Index != nil {
		a.slotByProviderIndex[*ev.ToolCall.Index] = slot
	}
	a.lastSlot = slot
	a.partial = append(a.partial, &strings.Builder{})
	a.partialAnnounced = append(a.partialAnnounced, "")
	a.partialSentAt = append(a.partialSentAt, time.Time{})
	id := ev.ToolCall.ID
	if id == "" {
		// Some gateways omit the id. Minting it HERE (not only in result)
		// keeps the start / partial / args / end frames of one call sharing a
		// single id, so the frontend's id-keyed merge sees ONE card instead of
		// an orphan empty one next to the finished call.
		id = fmt.Sprintf("call_%d_%d", a.round, slot)
	}
	a.calls = append(a.calls, llm.ToolCall{ID: id, Name: ev.ToolCall.Name})
	r.emit(Event{Kind: EventToolStart, ToolCallID: id, ToolName: ev.ToolCall.Name})
}

// appendToolArgs writes one argument fragment into the slot it belongs to.
func (a *roundAccumulator) appendToolArgs(ev llm.Event, r *runner) {
	if !a.allowTools || len(a.calls) == 0 {
		return
	}
	// Address the call by the provider's index. Parallel calls stream
	// INTERLEAVED (fragment for call 0, fragment for call 1, more for call
	// 0), so appending to "the last call started" splices two argument
	// objects into one invalid blob. Events with no index at all fall back
	// to the most recent call, which is what a single-call stream means.
	slot := a.lastSlot
	if idx := ev.ToolCall.Index; idx != nil {
		known, ok := a.slotByProviderIndex[*idx]
		if !ok {
			// A fragment for a call whose start was never seen. Creating it
			// here would announce a call the UI never opened; dropping it
			// keeps the round consistent (the call is reported with the
			// arguments it did receive).
			return
		}
		slot = known
	}
	if slot < 0 || slot >= len(a.partial) {
		return
	}
	_, _ = a.partial[slot].WriteString(ev.ToolCall.Arguments)
	a.announcePartialArgs(slot, r)
}

// defaultPartialInterval / defaultPartialGlobalGap are the two throttle windows
// for streaming partial arguments. The per-call window bounds one call's frame
// rate (and the O(size) rescan per fragment); the global gap bounds the whole
// round, so hundreds of interleaved calls cannot flood the client.
const (
	defaultPartialInterval  = 250 * time.Millisecond
	defaultPartialGlobalGap = 25 * time.Millisecond
)

// announcePartialArgs reports the fields of one call's arguments that have
// already arrived, so its card can show the command / file while the model is
// still writing the rest of the round. It is throttled per call (plus a short
// global gap) and skips repeated values; the final EventToolArgs remains the
// authoritative value.
func (a *roundAccumulator) announcePartialArgs(slot int, r *runner) {
	if slot < 0 || slot >= len(a.partial) || slot >= len(a.partialAnnounced) || slot >= len(a.partialSentAt) {
		return
	}
	now := time.Now()
	if !a.partialSentAt[slot].IsZero() && now.Sub(a.partialSentAt[slot]) < a.partialInterval {
		return
	}
	if !a.partialGlobalAt.IsZero() && now.Sub(a.partialGlobalAt) < a.partialGlobalGap {
		return
	}
	partial := partialToolInputJSON(a.partial[slot].String())
	if partial == "" || partial == a.partialAnnounced[slot] {
		return
	}
	a.partialAnnounced[slot] = partial
	a.partialSentAt[slot] = now
	a.partialGlobalAt = now
	r.emit(Event{
		Kind:       EventToolArgsPartial,
		ToolCallID: a.calls[slot].ID,
		ToolName:   a.calls[slot].Name,
		ToolInput:  partial,
	})
}

// result assembles the round's output once the stream has closed.
func (a *roundAccumulator) result(round int) roundOutput {
	for i := range a.calls {
		if i < len(a.partial) {
			a.calls[i].Arguments = a.partial[i].String()
		}
		if a.calls[i].ID == "" {
			// Some gateways omit the id. Minting a stable one here keeps the
			// result/call pairing intact downstream.
			a.calls[i].ID = fmt.Sprintf("call_%d_%d", round, i)
		}
	}
	var thinking *llm.Thinking
	if a.reasoning.Len() > 0 || a.signature != "" {
		// The signature alone is worth keeping: a Responses reasoning item whose
		// summary came back empty (a model asked not to summarize) still has an
		// encrypted payload, and without it the next round of a store=false turn
		// cannot send the block back.
		thinking = &llm.Thinking{Text: a.reasoning.String(), Signature: a.signature}
	}
	return roundOutput{calls: a.calls, texts: a.texts, thinking: thinking, truncated: a.truncated, outputTokens: a.outputTokens}
}

// drainStream consumes a stream to completion in the background.
//
// Used on the paths that stop reading early (cancellation, a terminal error
// event): the producer blocks on the channel, so abandoning it would leak both
// the goroutine and the in-flight HTTP response.
func drainStream(stream <-chan llm.Event) {
	for range stream {
	}
}

// compactIfNeeded rewrites the older part of the conversation into a summary
// when it no longer fits the model's window.
//
// It is called once before the first model round and again after each tool
// round. The two call sites cover the two ways a conversation grows: across
// turns (replayed history) and within one turn (tool results).
//
// It loops: one pass may not be enough when the kept tail is itself oversized
// (a small window with several long recent turns). A pass that folded history
// leaves strictly fewer messages behind, so the loop terminates that way; the
// pass count is compared against the conversation size BEFORE the loop instead
// of trusting each pass to make progress, because one pass does not always do
// so (see below). The cap is a belt-and-braces guard against a pathological
// estimate.
//
// A pass that removes no tokens ends the loop. That is not a theoretical case:
// once the conversation is [summary, kept tail, this turn], SplitPoint measures
// the keep budget from the newest exchange, which always "fits" on its own, so
// it returns the index of the previous summary — and the fold then summarizes
// that one message into a summary of the same size. Tokens after == tokens
// before, ShouldCompact still holds, and the next pass does the same thing. Each
// pass is a model call that spends the user's quota and replaces a summary with
// a slightly longer one, and since every turn starts compacted at that size, the
// user pays for all four passes again after EVERY message. Measured before the
// guard: a 20-tool-round turn made 69 summary calls in 0.18s.
//
// "Equal" counts as no progress, not just "larger": the fold can trade a
// message for a summary of exactly the same estimated size, which is the same
// non-convergence with a tidier name. The estimate is deterministic, so equal
// really does mean the next pass would reproduce it.
//
// Failure is non-fatal: a conversation that could not be compacted continues
// as-is and the model call will either succeed or fail with the provider's own
// error. Refusing to continue because a SUMMARY failed would turn a degraded
// turn into no turn at all.
func (r *runner) compactIfNeeded(ctx context.Context, system string) {
	if r.spec.ContextWindow <= 0 {
		return
	}

	before := compaction.ConversationTokens(system, r.messages)
	const maxPasses = 4
	for pass := range maxPasses {
		// The gate reads the same number the panel shows: the provider's own
		// measurement plus the delta since. Compaction that gates on a local
		// estimate fires on the wrong conversation — see contextTokens.
		if _, over := r.shouldCompact(system); !over {
			return
		}
		if !r.compactOnce(ctx, system) {
			// Nothing left to fold. The next model call may still overflow (one
			// enormous single message), but folding further would discard the
			// very thing the user just asked about.
			return
		}
		after := compaction.ConversationTokens(system, r.messages)
		if after >= before {
			// The pass only rewrote the conversation (folded a tool result into
			// a note, or replaced the previous summary with a longer one).
			// Another pass would call the summarizer again and land on the same
			// size, so stop here — the model call that follows decides whether
			// this is good enough. In practice the kept tail plus the summary
			// always fits; if it does not, the provider's own error is a more
			// useful outcome than four more summary calls.
			slog.Info("agentcore: compaction made no progress, stopping",
				"tokens_before", before, "tokens_after", after,
				"pass", pass+1, "window", r.spec.ContextWindow)
			return
		}
		before = after
	}
}

// compactForced runs compaction even when the size gate would not.
//
// Called once before the turn's first model call when the user asked for it
// (Spec.ForceCompact). Unlike compactIfNeeded it always makes at least one
// attempt: the whole point is that the gate's judgement is what the user is
// overriding.
//
// A conversation that fits is NOT summarized away: SplitPointWithWindow keeps
// the recent exchanges verbatim within the keep budget, so an early /compact
// costs one summary call and folds only what would have gone anyway.
func (r *runner) compactForced(ctx context.Context, system string) {
	if r.spec.ContextWindow <= 0 {
		// An unknown window means no compaction is possible at all. Report it
		// instead of ending the turn silently: a /compact turn runs no model
		// round, so with no event the assistant bubble stays empty and the
		// executor classifies the turn as empty.
		slog.Info("agentcore: forced compaction skipped, unknown window",
			"messages", len(r.messages))
		r.emitNothingToCompact(system)
		return
	}
	if !r.compactOnce(ctx, system) {
		slog.Info("agentcore: forced compaction folded nothing",
			"messages", len(r.messages), "window", r.spec.ContextWindow)
		r.emitNothingToCompact(system)
	}
}

// emitNothingToCompact reports that a /compact found nothing to fold.
//
// That happens whenever the conversation fits the keep budget (40% of the
// window): there is no older part to summarize, so no summary is produced and
// nothing is rewritten. The turn still needs CONTENT — a /compact turn runs no
// model round, so without a notice the bubble stays empty and the executor
// stamps "AI returned no content" on it (the reported defect: "压缩完毕以后，
// 输出数据没输出").
//
// Dropped == 0 is what marks this case; compactOnce only reports true after it
// folded at least one message.
func (r *runner) emitNothingToCompact(system string) {
	used, window := 0, 0
	if r.spec.ContextWindow > 0 {
		used = r.contextTokens(system)
		window = r.spec.ContextWindow
	}
	r.emit(Event{
		Kind:          EventCompacted,
		Dropped:       0,
		SummaryTokens: used,
		WindowTokens:  window,
	})
}

// compactionBudget returns the two numbers SplitPointWithWindow needs, in the
// ESTIMATE scale that it measures message sizes in.
//
// The gate runs on the measured number (see contextTokens), which on a
// tool-heavy transcript is more than twice the estimate. Mixing the two scales
// inside one decision is what makes it unsatisfiable: an excess of 890k
// measured against 4k of estimated folding reads as "folding gains nothing",
// and compaction reports nothing to fold on a conversation that is far over the
// window. Converting both numbers by the ratio between the scales keeps every
// comparison inside one scale.
func (r *runner) compactionBudget(system string) (keepBudget, excess int) {
	// Recovering from a provider's overflow refusal: the window number is not
	// trustworthy (the refusal proves the prompt did not fit a window our
	// catalog said was larger), so the normal "how far over the window are we"
	// arithmetic yields zero and nothing would be folded. Keep a recent share
	// of the conversation and fold the rest, with any gain counting as
	// progress — the retry after it is the real test.
	if r.overflowFold {
		estimate := compaction.ConversationTokens(system, r.messages)
		if estimate <= 0 {
			return 0, 0
		}
		return estimate / 5, 1
	}
	window := r.spec.ContextWindow
	if window <= 0 {
		return 0, 0
	}
	keepBudget = r.spec.CompactSettings.KeepBudgetWith(window)
	measured := r.contextTokens(system)
	over := measured - window
	if over < 0 {
		over = 0
	}
	estimate := compaction.ConversationTokens(system, r.messages)
	if estimate <= 0 || measured <= estimate {
		return keepBudget, over
	}
	// The keep budget is expressed in the window's tokens, so it has to be
	// converted BEFORE the split is chosen — not only when the conversation is
	// already past the window. The gate fires at 75% of the window, and there
	// measured sits above estimate by the transcript's token density: taking
	// the 40% budget (300k at a 750k window) unscaled compared it against a
	// 302k ESTIMATE total, so the split kept almost everything, the fold only
	// re-summarized the previous summary, the size never moved, and every
	// tool round paid for another dead pass (observed: tokens_before ==
	// tokens_after == 302384 at a 750000 window).
	//
	// Only the WINDOW-DERIVED budget is converted. KeepBudgetWith returns two
	// other things in the same int: the sentinel 1 for "keep only the newest
	// exchange" (KeepRecentTokens < 0) and a user's explicit token count
	// (KeepRecentTokens > 0), which is already in the estimate's own scale.
	// Scaling the sentinel turns it into 0, and 0 is the "cannot compact"
	// value both split functions bail on — the pass would silently stop firing.
	scale := float64(estimate) / float64(measured)
	scaledKeep := keepBudget
	if r.spec.CompactSettings.KeepRecentTokens == 0 {
		scaledKeep = int(float64(keepBudget) * scale)
		if scaledKeep < 1 {
			scaledKeep = 1
		}
	}
	return scaledKeep, int(float64(over) * scale)
}

// compactOnce performs one compaction pass. It reports whether anything was
// folded.
func (r *runner) compactOnce(ctx context.Context, system string) bool { //nolint:gocyclo // 压缩一次的多步判定，拆开看不出顺序
	// The replayed history occupies the front of the conversation. Everything
	// harvested below is re-appended as COPIES, so this identity is the only
	// record of which messages a caller could still replay.
	historySnapshot := r.historyPrefix()

	before := compaction.ConversationTokens(system, r.messages)
	keepBudget, excess := r.compactionBudget(system)
	split := compaction.SplitPointWithWindow(r.messages, keepBudget, excess)
	var (
		older  []llm.Message
		recent []llm.Message
		folded bool
		// turnPrefix is the earlier part of a turn split mid-way (pi's split
		// turn): summarized with its own prompt, then merged into the summary.
		turnPrefix []llm.Message
	)
	if split > 0 {
		// When the split lands at the START of the newest exchange and that
		// exchange alone exceeds the keep budget, cut INSIDE it instead (pi's
		// split turn): the recent part of the turn stays verbatim and only its
		// earlier half is summarized.
		if ts := compaction.FindTurnSplit(r.messages, keepBudget); ts.SplitTurn && ts.TurnStart == split {
			older = r.messages[:ts.TurnStart]
			turnPrefix = r.messages[ts.TurnStart:ts.Cut]
			recent = r.messages[ts.Cut:]
			folded = false
		} else {
			older, recent = r.messages[:split], r.messages[split:]
			// A split on a tool result is the single-turn path: only tool bodies
			// were folded, so the summary does NOT stand for the replayed history
			// and must not claim a boundary inside it (see historyBoundary).
			folded = compaction.IsToolResultOnly(r.messages[split])
		}
	} else if ts := compaction.FindTurnSplit(r.messages, keepBudget); ts.SplitTurn {
		// The newest turn alone is larger than the keep budget, so there is no
		// finished exchange to fold. Cut INSIDE the turn at a message boundary
		// (pi's split turn): everything before the turn start is history to
		// summarize, the earlier part of this turn gets the turn-prefix prompt,
		// and the kept tail stays verbatim.
		older = r.messages[:ts.TurnStart]
		turnPrefix = r.messages[ts.TurnStart:ts.Cut]
		recent = r.messages[ts.Cut:]
		// The tail kept verbatim starts inside the CURRENT turn, so nothing of
		// the replayed history survived: historyBoundary reads that off `kept`.
		folded = false
	} else {
		// No old exchange to fold and no message boundary to split at: this
		// single turn overflowed on its own. Cut inside it by folding the
		// earlier TOOL RESULTS, keeping the calls that asked for them (a call
		// without its result is what the API rejects).
		cut := compaction.ToolResultSplitPoint(r.messages)
		if cut <= 0 {
			return false
		}
		folded = true
		// The folded messages are the results before the cut. What is KEPT is
		// the whole conversation with those results replaced by short notes —
		// the calls stay, so the pairing the API validates stays intact.
		older = r.messages[:cut]
		// A copy: FoldToolResults builds its own slice, but the messages it does
		// not touch are COPIED OUT of whatever slice it is given, and this one may
		// be the caller's Spec.History.
		foldedPrefix := append([]llm.Message{}, r.messages[:cut]...)
		recent = compaction.FoldToolResults(foldedPrefix, cut)
		recent = append(recent, r.messages[cut:]...)
	}

	// The previous summary is the ONLY record of everything folded by earlier
	// compactions. Split it out of the messages being summarized so the backend
	// can UPDATE it (pi's update prompt) instead of writing a fresh summary
	// that knows nothing about the earlier part of the session. Passing it both
	// as a message AND as previous-summary would show it twice.
	dropped := len(older)
	previous, older := compaction.SplitSummary(older)

	// Summarize the history part. When `older` is empty (the conversation
	// before this turn held only the previous summary, or nothing at all),
	// summarize() returns "" without calling the model — the existing summary
	// is then carried forward verbatim instead of being replaced by the
	// turn-prefix text alone (pi: historyText = previousSummary ?? "No prior
	// history.").
	kind := SummarizeInitial
	if previous != "" {
		kind = SummarizeUpdate
	}
	summary, err := r.summarize(ctx, older, previous, kind)
	if err != nil {
		slog.Warn("agentcore: compaction failed, continuing without it",
			"err", err, "dropped", dropped)
		return false
	}
	if strings.TrimSpace(summary) == "" && strings.TrimSpace(previous) != "" {
		// Nothing new to fold on the history side: keep the stored summary.
		summary = previous
	}
	if len(turnPrefix) > 0 {
		// pi's split turn: the earlier part of an in-progress turn has no
		// ending to report, so it gets its own prompt and is merged after the
		// history summary instead of being fed to the update prompt.
		prefix, perr := r.summarize(ctx, turnPrefix, "", SummarizeTurnPrefix)
		if perr != nil {
			// A failed prefix summary must NOT drop the prefix: those messages
			// are neither in the summary nor in the kept tail, so continuing
			// would erase them silently. Abandon this pass instead; the
			// conversation is left untouched and the next model call decides.
			slog.Warn("agentcore: turn-prefix summary failed, abandoning this compaction",
				"err", perr)
			return false
		}
		if strings.TrimSpace(prefix) != "" {
			if strings.TrimSpace(summary) == "" {
				summary = prefix
			} else {
				summary = summary + "\n\n---\n\n**Turn Context (split turn):**\n\n" + prefix
			}
			older = append(older, turnPrefix...)
			// The turn prefix is folded away too, so it counts toward the
			// dropped total the notice and the tests report.
			dropped += len(turnPrefix)
		} else {
			// An empty prefix summary would drop those messages just like a
			// failed one; abandon instead of losing them.
			slog.Warn("agentcore: turn-prefix summary was empty, abandoning this compaction")
			return false
		}
	}
	if strings.TrimSpace(summary) == "" {
		slog.Warn("agentcore: compaction produced an empty summary, continuing without it",
			"dropped", dropped)
		return false
	}

	// The deterministic digest cannot update a previous summary — it only
	// rewrites the text it was given. Merge the old one in so a session without
	// a summarizer still accumulates instead of forgetting each compaction.
	// With a model the update prompt already carried the old summary, and
	// merging again would duplicate it.
	if r.spec.Summarize == nil {
		base := previous
		if base == "" {
			base = r.summary
		}
		if base != "" && base != summary {
			summary = mergeSummaries(base, summary, compaction.SummaryTokenBudget(r.spec.ContextWindow))
		}
	}

	// File lists are code-appended, never model-appended: a forgotten path is
	// silent context loss. They are cumulative across compactions — the
	// previous summary's tags are the only record of the files folded earlier.
	ops := compaction.ParseFileOps(previous)
	ops.Merge(compaction.ExtractFileOps(older))
	summary = compaction.AppendFileOps(compaction.StripFileOps(summary), ops)

	// HOW MUCH HISTORY the summary now stands for. Measured HERE, before the
	// conversation is rewritten: the kept tail is assembled from copies below, so
	// after the rewrite the replayed messages are no longer identifiable by
	// position.
	through, throughID := r.historyBoundary(historySnapshot, recent, folded)

	// The new summary replaces the old one. In the tool-results-only path the
	// old summary sits at the front of `recent` as well, and leaving it there
	// would give the model two summaries — the stale one still claiming to be
	// current context.
	if previous != "" {
		recent = compaction.RemoveSummary(recent)
	}
	r.messages = append([]llm.Message{compaction.SummaryMessage(summary)}, recent...)
	r.summary = summary

	after := compaction.ConversationTokens(system, r.messages)
	// The anchor indexed into the pre-rewrite slice: re-base it onto the new
	// conversation so the next gate and the panel keep using the provider's
	// number instead of falling back to the estimate.
	r.rebaseContext(before, after)
	slog.Info("agentcore: compacted conversation",
		"dropped", dropped, "kept", len(recent),
		"tokens_before", before, "tokens_after", after,
		"window", r.spec.ContextWindow, "tool_results_folded", folded,
		"history_through", through)

	r.emit(Event{
		Kind:                      EventCompacted,
		Summary:                   summary,
		Dropped:                   dropped,
		CompactedThroughHistory:   through,
		CompactedThroughMessageID: throughID,
		SummaryTokens:             after,
		WindowTokens:              r.spec.ContextWindow,
	})
	return true
}

// historyBoundary reports how much of Spec.History this compaction folded.
//
// It returns the index of the last folded history message (-1 when none was),
// plus that message's caller-side id when one was supplied.
//
// The answer cannot be read off `older`, because `older` is a slice of
// r.messages, and r.messages is NOT Spec.History: it is PriorSummary (at most
// one synthetic message) followed by Spec.History followed by this turn's
// messages — and every earlier pass REPLACED the front of it with a second
// synthetic message. So a second compaction's `older` contains the previous
// summary, and "len(older) minus one" would over-count the history by exactly
// the messages it did not fold.
//
// The reliable measure is what SURVIVED: the kept tail always begins with a
// contiguous run of history messages (SplitPoint cuts on an exchange boundary
// inside history, or — for the tool-results-only path — history is a prefix of
// the conversation). Whatever history is not in that run was folded, so the
// boundary is "history messages still present in the conversation after the
// summary", counted by identity. history is the snapshot taken before compactOnce
// touched r.messages, and kept is the tail that survives verbatim (recent).
func (r *runner) historyBoundary(history, kept []llm.Message, toolResultsOnly bool) (int, int64) {
	if len(history) == 0 {
		return -1, 0
	}
	if toolResultsOnly {
		// A fold inside one stored turn cannot be expressed as a turn boundary:
		// every message of that turn carries the SAME id, so claiming coverage
		// would skip the results this fold deliberately KEPT. Report no boundary
		// at all — the next turn replays and compacts again, which costs one
		// summary call but never drops content.
		return -1, 0
	}
	// Read the boundary off the KEPT tail, not off the front of r.messages: at
	// this point the conversation still holds every replayed message (the rewrite
	// happens after this call), so presence in r.messages says nothing about what
	// was folded. Only the surviving tail separates a folded turn from a kept one.
	//
	// Comparing POSITIONS against the front of r.messages instead (r.messages[i]
	// vs history[i]) was wrong whenever a prior summary led the conversation: that
	// synthetic message shifts the history by one, so the very first comparison
	// failed, the boundary came out as "nothing was folded", the caller stored a
	// summary with no boundary, and the next turn replayed the entire transcript
	// and compacted it again. Every turn then paid a summarizer call, and the
	// summary could never shrink the conversation.
	folded := len(history)
	for i := range kept {
		if idx := messageIndex(history, &kept[i]); idx >= 0 {
			folded = idx
			break
		}
	}
	if folded == 0 {
		// Every replayed turn is still in the kept tail: the summary describes
		// none of them, so claiming any as covered would drop content.
		return -1, 0
	}
	idx := folded - 1
	return idx, r.historyIDAt(idx)
}

// messageIndex returns the position of m in history by IDENTITY, or -1.
//
// Identity rather than equality: two turns can carry the same text, and only the
// element itself says whether compaction kept it.
func messageIndex(history []llm.Message, m *llm.Message) int {
	for i := range history {
		if &history[i] == m {
			return i
		}
	}
	return -1
}

// historyPrefix returns the messages at the front of the conversation that this
// call was REPLAYED from the caller's transcript.
//
// A prior summary leads the conversation, so the replayed turns start after it.
// Skipping it is what keeps the boundary an index into Spec.History: counting it
// would point the caller at a message it never sent.
func (r *runner) historyPrefix() []llm.Message {
	n := len(r.spec.History)
	if n == 0 {
		return nil
	}
	base := 0
	if r.spec.PriorSummary != "" {
		base = 1
	}
	// Folding inside one turn never removes history, so by the time compaction
	// runs the replayed turns are still all there; clamp defensively anyway.
	if base+n > len(r.messages) {
		n = len(r.messages) - base
	}
	if n <= 0 {
		return nil
	}
	return r.messages[base : base+n]
}

// historyIDAt returns the caller-supplied id of history message i, or 0.
func (r *runner) historyIDAt(i int) int64 {
	if i < 0 || i >= len(r.spec.HistoryMessageIDs) {
		return 0
	}
	return r.spec.HistoryMessageIDs[i]
}

// summarize turns the dropped messages into a summary.
//
// A caller-supplied Summarize is preferred (it can use the same endpoint with a
// dedicated prompt). Without one the deterministic digest below is used: it is
// worse prose but it is not worse INFORMATION, and a background task that never
// configured a summarizer still gets compaction instead of a hard failure.
//
// The provider usage of the summary call is folded into the turn's ledger here
// (zero for the digest fallback); the caller only gets the summary text.
func (r *runner) summarize(ctx context.Context, messages []llm.Message, previousSummary string, kind SummarizeKind) (string, error) {
	text := compaction.RenderForSummary(messages)
	if strings.TrimSpace(text) == "" {
		return "", nil
	}
	if r.spec.Summarize != nil {
		res, err := r.spec.Summarize(ctx, SummaryRequest{
			Conversation:    text,
			PreviousSummary: previousSummary,
			Kind:            kind,
			Focus:           r.spec.CompactInstructions,
		})
		if res.Usage.PromptSize() > 0 || res.Usage.OutputTokens > 0 {
			// The summary call spent tokens on the user's account — count them
			// even when the call failed or its summary was refused, or a failed
			// summary would look free.
			r.addUsage(res.Usage)
		}
		if err != nil {
			return "", err
		}
		return res.Text, nil
	}
	return compaction.DigestSummary(text), nil
}

// mergeSummaries combines a previous compaction summary with a new one.
//
// Used when one compaction pass is not enough and a second pass folds more
// turns: the first summary is the only record of everything folded earlier, so
// dropping it would forget the beginning of the conversation entirely.
//
// It is a plain concatenation rather than a model call: the two texts are
// already summaries, and asking a model to summarize a summary (of a summary)
// degrades the facts with every pass. Concatenating keeps both verbatim.
//
// The result is CAPPED. Unbounded concatenation would eventually make the
// summary itself overflow the window — the compaction would then be the thing
// that does not fit. Past the cap the OLDER half is dropped with a note, which
// loses the distant past while keeping the recent past and the boundary honest.
func mergeSummaries(previous, next string, limitTokens int) string {
	combined := strings.TrimSpace(previous) + "\n\n" + strings.TrimSpace(next)
	limit := limitTokens * 4 // rough runes-per-token, biased high
	if len([]rune(combined)) <= limit {
		return combined
	}
	note := "[The earliest part of this summary was dropped to stay within the context window.]\n\n"
	keep := limit - len([]rune(note))
	if keep < 0 {
		return note
	}
	// Keep the TAIL: the most recent part of the summary is what the next reply
	// depends on, exactly like the kept turns.
	runes := []rune(combined)
	return note + string(runes[len(runes)-keep:])
}

// executeTools runs one model round's calls and returns one result per call, in
// the order the model asked for them.
//
// Three policies meet here:
//
//   - A round cut off at the output cap executes NOTHING. Its arguments are a
//     prefix that may still parse as valid JSON, so a tool would happily write
//     half a file and report success. See rejectTruncatedCalls.
//   - Calls run concurrently only when EVERY call in the batch declares itself
//     parallel-safe (read-only tools). One mutating call makes the whole batch
//     sequential: two edits to the same file interleave, and a command's effect
//     is invisible to a read that runs beside it.
//   - Once the tool budget is spent, the rest of the batch is answered without
//     running: every remaining call would be refused for the same reason, and N
//     copies of that refusal is noise the model has to read back. Each call
//     still gets a result — the protocol requires one per call — and its card
//     closes.
//
// A sequential batch announces every call's arguments up front (marked queued)
// so the cards of the calls still waiting their turn are not blank; see
// announceQueuedCalls.
func (r *runner) executeTools(env tools.Env, out roundOutput) []*llm.ToolResult {
	if out.truncated {
		return r.rejectTruncatedCalls(out.calls)
	}
	if len(out.calls) > 1 {
		if r.batchParallelSafe(out.calls) {
			return r.runBatchConcurrently(env, out.calls)
		}
		r.announceQueuedCalls(out.calls)
	}

	results := make([]*llm.ToolResult, 0, len(out.calls))
	for _, c := range out.calls {
		if batchTerminated(results) {
			results = append(results, r.refuseTool(c, skippedCallRefusal))
			continue
		}
		results = append(results, r.executeTool(env, c))
	}
	return results
}

// truncatedCallRefusal is what the model reads instead of a tool result when the
// round that asked for the call was cut off at the output cap.
//
// The batch size is part of the message on purpose. A model that packed five
// large calls into one reply will pack them again when merely told to
// "re-issue", and each attempt truncates the same way — the turn then burns its
// whole round budget without running a single tool. Naming the cause (too many
// calls in one reply) and the remedy (one call per reply) is what breaks that
// loop.
func truncatedCallRefusal(name string, batch int) string {
	if batch > 1 {
		return fmt.Sprintf("Tool call %q was not executed: this reply asked for %d tool calls and hit the "+
			"output-token limit, so their arguments may be truncated. "+
			"Re-issue them ONE call per reply, with complete arguments.", name, batch)
	}
	return fmt.Sprintf("Tool call %q was not executed: the reply hit the output-token limit, so its "+
		"arguments may be truncated. Re-issue the call with complete arguments; "+
		"if the arguments are too long, split the work into smaller steps.", name)
}

// skippedCallRefusal is the result for a call left over after an earlier call
// in the same batch ended it.
const skippedCallRefusal = "This call was not executed: an earlier call in the same batch " +
	"ended the batch. Re-issue it if it is still needed."

// budgetExhaustedRefusal is the result for a call the turn cannot pay for.
const budgetExhaustedRefusal = "Tool call budget for this turn is exhausted; no further tools will run."

// rejectTruncatedCalls answers every call of a truncated round with an error
// instead of running it.
//
// The calls are NOT dropped silently: the assistant turn that requested them is
// already in the conversation, and every protocol requires one tool result per
// call. Emitting the pair (args, end) also closes the cards the streaming phase
// opened, which would otherwise spin forever.
func (r *runner) rejectTruncatedCalls(calls []llm.ToolCall) []*llm.ToolResult {
	results := make([]*llm.ToolResult, 0, len(calls))
	for _, c := range calls {
		results = append(results, r.refuseTool(c, truncatedCallRefusal(c.Name, len(calls))))
	}
	return results
}

// refuseTool reports a call that will not run, closing its card the same way a
// real execution does.
func (r *runner) refuseTool(c llm.ToolCall, text string) *llm.ToolResult {
	r.emit(Event{Kind: EventToolArgs, ToolCallID: c.ID, ToolName: c.Name, ToolInput: c.Arguments})
	r.emit(Event{
		Kind:        EventToolEnd,
		ToolCallID:  c.ID,
		ToolName:    c.Name,
		ToolInput:   c.Arguments,
		ToolOutput:  text,
		ToolIsError: true,
	})
	return &llm.ToolResult{CallID: c.ID, IsError: true, Parts: []llm.Part{{Text: text}}}
}

// batchParallelSafe reports whether every call in the batch may run at once.
//
// It fails closed twice over: an unknown tool name (a hallucinated call, which
// executeTool turns into an error) and a tool that does not declare itself
// parallel-safe both force a sequential batch.
func (r *runner) batchParallelSafe(calls []llm.ToolCall) bool {
	for _, c := range calls {
		tool, ok := r.toolIndex[c.Name]
		if !ok {
			return false
		}
		safe, ok := tool.(tools.ParallelSafe)
		if !ok || !safe.ParallelSafe() {
			return false
		}
	}
	return true
}

// announceQueuedCalls tells the UI what every call of a sequential batch is
// going to run, before the first one starts.
//
// The streaming phase already opened a card per call, but with no arguments:
// they only arrive with the round's completion. Announcing them all here means
// every waiting card shows its command / file immediately instead of sitting
// blank until its turn comes — the arguments are final at this point, so there
// is nothing to wait for. Each call is marked queued; its own args event (from
// executeTool) clears the flag the moment it actually starts, which is what
// keeps "waiting" from looking like "running".
func (r *runner) announceQueuedCalls(calls []llm.ToolCall) {
	for _, c := range calls {
		r.announceQueuedCall(c)
	}
}

// announceQueuedCall is announceQueuedCalls for one call: a sub-agent that is
// waiting for a concurrency slot is queued for the same reason, and its card
// must look the same.
func (r *runner) announceQueuedCall(c llm.ToolCall) {
	r.emit(Event{
		Kind:       EventToolArgs,
		ToolCallID: c.ID,
		ToolName:   c.Name,
		ToolInput:  c.Arguments,
		ToolQueued: true,
	})
}

// runBatchConcurrently executes a batch of parallel-safe calls at once.
//
// Results keep the model's order — the next model round must see one result per
// call, and the clients pair them by id but the conversation reads better in
// request order. Each call emits its own events as it runs, so the UI shows the
// calls finishing out of order, which is what actually happened.
//
// Sub-agent (`task`) calls are the one kind that is CAPPED (see
// Policy.ParallelSubagents): each running child holds a model stream of its
// own, so an unbounded fan-out meets the provider's rate limit head-on. The
// calls past the cap wait their turn — announced as queued, exactly like the
// calls of a sequential batch — and start as a slot frees. Nothing here is
// refused: the per-turn COUNT cap (MaxSubagents) is what refuses.
func (r *runner) runBatchConcurrently(env tools.Env, calls []llm.ToolCall) []*llm.ToolResult {
	results := make([]*llm.ToolResult, len(calls))
	var wg sync.WaitGroup
	start := func(run func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			run()
		}()
	}

	// Everything that is not a sub-agent starts at once, as it always has.
	var tasks []int
	for i, c := range calls {
		if c.Name == taskToolName {
			tasks = append(tasks, i)
			continue
		}
		start(func() { results[i] = r.executeToolSafely(env, c) })
	}
	if len(tasks) == 0 {
		wg.Wait()
		return results
	}

	// Which calls may become sub-agents — and which child ordinal each gets —
	// is decided here, in the order the model wrote them, before a single task
	// goroutine runs. See reserveSubagentSlots.
	r.reserveSubagentSlots(calls, tasks)

	// The calls beyond the cap are WAITING, not running: say so up front, so
	// their cards show the brief instead of an empty spinner until a slot
	// frees. The queued flag is cleared by the call's own args event, which
	// executeTool emits the moment it really starts.
	limit := r.spec.Policy.ParallelSubagents()
	for _, i := range tasks[min(limit, len(tasks)):] {
		r.announceQueuedCall(calls[i])
	}
	// A slot is taken before the goroutine starts, so the waiting ones stay
	// parked in request order and never pile up as blocked goroutines.
	slots := make(chan struct{}, limit)
	for _, i := range tasks {
		c := calls[i]
		slots <- struct{}{}
		start(func() {
			defer func() { <-slots }()
			results[i] = r.executeToolSafely(env, c)
		})
	}
	wg.Wait()
	return results
}

// batchTerminated reports whether a result already ended the batch: the tool
// budget is spent, so nothing further in this batch can run.
func batchTerminated(results []*llm.ToolResult) bool {
	return len(results) > 0 && results[len(results)-1].Terminate
}

// executeToolSafely runs one call of a CONCURRENT batch, turning a panic into
// that call's error result instead of an outage.
//
// Run's own recover covers the goroutine that drives the loop; a batch's calls
// run on goroutines of their own, and nothing recovers on those. This agent
// lives inside the ClawBench process, so an unrecovered panic in a tool — and
// `task` is now by far the largest body of code that runs there — would be an
// outage for every other session and feature. The recovery mirrors
// executeTool's result shape, and refuseTool's args+end pair closes the card.
func (r *runner) executeToolSafely(env tools.Env, c llm.ToolCall) (res *llm.ToolResult) {
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("agentcore: panic in concurrent tool call",
				"tool", c.Name, "call", c.ID, "panic", rec, "stack", string(debug.Stack()))
			res = r.refuseTool(c, fmt.Sprintf("The tool %q crashed: %v", c.Name, rec))
		}
	}()
	return r.executeTool(env, c)
}

// executeTool runs one call and reports it to the UI before and after.
func (r *runner) executeTool(env tools.Env, c llm.ToolCall) *llm.ToolResult {
	// Reserve atomically: a parallel batch reaches this line from several
	// goroutines, and a separate check-then-count would let the whole batch
	// through with one slot left.
	if !r.spec.Budget.TakeToolCall(r.spec.Policy.ToolCalls()) {
		// Terminate so the rest of this batch is answered without running: the
		// budget cannot pay for any of it, and N copies of the same refusal is
		// noise the model has to read back.
		res := r.refuseTool(c, budgetExhaustedRefusal)
		res.Terminate = true
		return res
	}

	// Arguments are complete now — tell the UI before running, so the tool
	// card can show WHAT is running (the command, the file) instead of a
	// bare tool name for the whole execution. This frame also clears the
	// "queued" state announceQueuedCalls set on a sequential batch.
	r.emit(Event{Kind: EventToolArgs, ToolCallID: c.ID, ToolName: c.Name, ToolInput: c.Arguments})

	start := time.Now()
	tool, ok := r.toolIndex[c.Name]
	var res tools.Result
	if !ok {
		// A hallucinated tool name. Telling the model which tools exist
		// lets it correct itself instead of retrying the same name.
		res = tools.Result{
			Text:    fmt.Sprintf("There is no tool named %q. Available tools: %s.", c.Name, r.availableToolNames()),
			IsError: true,
		}
	} else if isDeferred(tool) && !r.loadedDeferred[c.Name] {
		// A deferred tool the model has not loaded yet: its declaration was
		// not sent, so the model is guessing at its parameters. Refuse and
		// point it at tool_search instead of running a call it cannot see.
		res = tools.Result{
			Text: fmt.Sprintf("%q is an on-demand tool whose parameters are not loaded yet. "+
				"Call tool_search with a keyword matching its name first, then call it.", c.Name),
			IsError: true,
		}
	} else if violations := argViolations(tool, c); len(violations) > 0 {
		// The arguments do not match the declaration the model was shown.
		// Running anyway would decode a misspelled key as the zero value and
		// let the tool act on half an instruction (a write with content ""
		// overwrote a file with zero bytes and reported success). Refuse with
		// the violations so the model can correct itself.
		res = tools.Result{
			Text: "invalid arguments for " + c.Name + ": " + strings.Join(violations, "; ") +
				". Re-issue the call with arguments that match the tool's declared parameters.",
			IsError: true,
		}
		res.Text = r.redactText(res.Text)
	} else {
		// A tool that spawns sub-work needs to know which call it is running
		// under, so the sub-work's events can be attributed to this card.
		callEnv := env
		callEnv.CallID = c.ID
		// Progress for long commands. The tool reports what it has captured so
		// far; this turns each report into an event the UI can paint, so a
		// three-minute build is not a card that sits still and then jumps.
		callEnv.OnUpdate = func(partial string) {
			if r.redactionActive() {
				return
			}
			r.emitUpdate(Event{
				Kind:       EventToolUpdate,
				ToolCallID: c.ID,
				ToolName:   c.Name,
				ToolInput:  c.Arguments,
				ToolOutput: partial,
			})
		}
		res = tool.Run(callEnv, []byte(c.Arguments))
		res.Text = r.redactText(res.Text)
		if c.Name == toolSearchName {
			// Loading a declaration changes what the next round declares;
			// keep the size gate's estimate in step with the wire.
			r.refreshToolSpecsTokens()
		}
	}
	elapsed := time.Since(start)

	r.emit(Event{
		Kind:         EventToolEnd,
		ToolCallID:   c.ID,
		ToolName:     c.Name,
		ToolInput:    c.Arguments,
		ToolOutput:   res.Text,
		ToolIsError:  res.IsError,
		ToolNotFound: !ok,
		ToolDuration: elapsed,
	})

	parts := []llm.Part{{Text: res.Text}}
	// An image only travels to a model that can see it. A text-only model
	// already got a note from ReadToolNoVision, so reaching here with an
	// image means the client supports vision.
	if res.Image != nil {
		parts = append(parts, llm.Part{Image: &llm.Image{MediaType: res.Image.MediaType, Data: res.Image.Data}})
	}
	return &llm.ToolResult{CallID: c.ID, Parts: parts, IsError: res.IsError}
}

// argViolations checks one call's arguments against the tool's declared
// parameter schema. MCP tools are skipped: their schema belongs to an external
// server, which validates it itself, and its vocabulary is not ours.
func argViolations(tool tools.Tool, c llm.ToolCall) []string {
	if strings.HasPrefix(c.Name, tools.MCPNamePrefix) {
		return nil
	}
	return tools.ValidateArgs(tool.Spec(), []byte(c.Arguments))
}

// redactText applies the turn's credential scrubber to tool output. A nil
// scrubber (the common case: no credentials configured) is a no-op.
func (r *runner) redactText(s string) string {
	if r.spec.Redact == nil {
		return s
	}
	return r.spec.Redact(s)
}

func (r *runner) redactionActive() bool {
	if r.spec.Redact == nil {
		return false
	}
	if r.spec.RedactionActive == nil {
		return true
	}
	return r.spec.RedactionActive()
}

func (r *runner) availableToolNames() string {
	names := make([]string, 0, len(r.toolList))
	for _, t := range r.toolList {
		names = append(names, t.Name())
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// emitUpdate sends a progress event WITHOUT waiting.
//
// A progress report comes from the goroutine copying the command's output, so
// blocking here would stall the command itself: a full pipe stops the child
// process. Dropping a frame is harmless — the next update, and the final
// result, supersede it.
func (r *runner) emitUpdate(ev Event) {
	select {
	case r.ch <- ev:
	default:
	}
}

// emit sends an event, giving up if the consumer went away.
func (r *runner) emit(ev Event) {
	if ev.Kind == EventDone || ev.Kind == EventError {
		r.terminated = true
	}
	select {
	case r.ch <- ev:
	case <-time.After(emitGrace):
		// A consumer that has stopped reading for this long is gone. Dropping
		// the event is better than blocking the whole run forever, and the
		// terminal event below still closes the loop.
		slog.Warn("agentcore: consumer stopped reading, dropping event", "kind", ev.Kind)
	}
}

// emitGrace bounds how long one event may wait for a consumer.
const emitGrace = 30 * time.Second

// fail sends the terminal error event.
func (r *runner) fail(err error) {
	r.discardInjections("turn failed")
	r.emit(Event{Kind: EventError, Err: err})
}

// finishCancelled ends a run the user (or the turn timeout) stopped.
//
// A cancellation is an error rather than a done event so the caller can tell
// "the model finished" from "the user cut it short".
func (r *runner) finishCancelled() {
	r.discardInjections("turn cancelled")
	r.emit(Event{Kind: EventError, Err: context.Canceled})
}

// closingPrompt tells the model its budget is spent and asks for a written
// hand-off.
//
// It names the reason because "you have no tools" alone reads as a glitch; the
// model then either apologizes vaguely or pretends the work is finished. The
// three questions are the three things a user needs from a turn that stopped
// early: what got done, what is left, what would come next.
func closingPrompt(reason string) string {
	if reason == StopOutputLimit {
		return "Your replies kept hitting the model's output limit before the tool calls were complete, " +
			"so none of them ran this turn. Reply to the user in a few sentences: what you have actually " +
			"completed, what is still missing, and how the work should be split into smaller steps " +
			"(shorter prompts, and no more than one tool call per reply). Do not claim anything you did not actually do."
	}
	limit := "step budget for this turn"
	if reason == StopMaxToolCalls {
		limit = "tool-call budget for this turn"
	}
	return "You have used up this turn's " + limit + ", so no further tools can run. " +
		"Reply to the user in a few sentences: what you have actually completed, " +
		"what is still missing, and what the next step would be. " +
		"Do not claim anything you did not actually do."
}

// closingRoundMaxTokens caps the closing summary's reply. The round only has to
// carry a few sentences (what was done, what is missing, the next step), so a
// small cap is enough — and a small cap is what keeps a model that had been
// burning the full budget on reasoning from doing it once more and producing no
// visible text at all.
const closingRoundMaxTokens = 2048

// closingOutputLimit picks the cap for the closing round: never more than the
// small closing budget, and never more than the operator configured.
func closingOutputLimit(configured int) int {
	if configured <= 0 || configured > closingRoundMaxTokens {
		return closingRoundMaxTokens
	}
	return configured
}

// finishWithClosing ends a budget-stopped run with one last model call that has
// no tools.
//
// Without it the transcript stops on a tool result — the user sees a wall of
// `sed`/`grep` output and no answer, which reads as the agent dying mid-task.
// The call is best-effort: if it fails, the run still ends with the same stop
// reason and whatever the model already produced.
//
// It reports whether the run ended. false means a message was injected during
// the closing round, so the caller must run a normal round to answer it.
func (r *runner) finishWithClosing(ctx context.Context, reason, system string) bool {
	limit := r.spec.Policy.Rounds()
	if reason == StopMaxToolCalls {
		limit = r.spec.Policy.ToolCalls()
	}
	if ctx.Err() != nil {
		r.finishCancelled()
		return true
	}
	// A sub-agent does not get a closing round. Its budget is the parent's, so
	// a child that hit the cap must hand back what it has; the parent is the
	// one that writes the user-facing hand-off, and two closing rounds would
	// spend two extra calls past the cap.
	if r.spec.Depth > 0 {
		return r.tryFinish(reason, limit)
	}
	// Counted in Rounds because it really is a model call; the budget is
	// already spent, so this is deliberately the one call past the cap.
	//
	// It does NOT reuse the normal per-reply budget or the user's reasoning
	// level. This round exists to say what happened in a few sentences, and the
	// reason it runs at all is usually that the model kept spending the whole
	// budget on reasoning; giving it the same budget lets it do that again, and
	// the turn ends with no visible text — the one outcome this round is here
	// to prevent.
	round := r.spec.Budget.AddRound()
	r.messages = append(r.messages, llm.TextMessage(llm.RoleUser, closingPrompt(reason)))
	if out, err := r.runModelRoundWith(ctx, system, false, round, closingOutputLimit(r.spec.MaxOutputTokens), ""); err != nil {
		// Pressing stop during the closing round is still a cancellation, not
		// a completed turn that happened to run out of budget.
		if ctx.Err() != nil {
			r.finishCancelled()
			return true
		}
		slog.Warn("agentcore: closing round failed, ending without a summary",
			"err", err, "stop_reason", reason)
	} else {
		r.lastTruncated = out.truncated
	}
	return r.tryFinish(reason, limit)
}

// finish sends the terminal success event with the run's totals.
func (r *runner) finish(reason string, limit int) {
	// Only a known window can be a percentage. Reporting used tokens against
	// size 0 would render an empty bar at 0% instead of "no data", so both
	// fields stay zero when the catalog has no window for this model.
	//
	// The number is the provider's own measurement plus the local delta since
	// (see contextTokens), NOT a character-based estimate of the whole
	// conversation: the estimate read 45% of a 1,000,000-token window on a
	// session the provider was already rejecting at 1,049,910 tokens.
	used, window := 0, 0
	if r.spec.ContextWindow > 0 {
		used = r.contextTokens(r.system)
		window = r.spec.ContextWindow
	}
	r.emit(Event{
		Kind:          EventDone,
		StopReason:    reason,
		Limit:         limit,
		Truncated:     r.lastTruncated,
		Rounds:        r.spec.Budget.Rounds(),
		ToolCalls:     r.spec.Budget.ToolCalls(),
		TotalUsage:    r.usageTotal(),
		Summary:       r.summary,
		ContextTokens: used,
		WindowTokens:  window,
	})
}

// hasVisibleText reports whether a round produced anything the user can read.
//
// Whitespace-only output counts as nothing: some gateways emit a single newline
// before closing a stream, and that must not be mistaken for an answer.
func hasVisibleText(parts []string) bool {
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			return true
		}
	}
	return false
}
