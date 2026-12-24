package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"clawbench/internal/store"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/ws"

	"github.com/google/uuid"
)

// activeStreams tracks all in-flight SessionExecutor instances. It lets the
// graceful-shutdown path (FlushStreamingNow) force a final persistence of
// accumulated blocks (including thinking) for every actively streaming session,
// so a server restart mid-stream loses at most the last few hundred ms instead
// of the whole tail. Entries are registered in NewSessionExecutor and removed
// when the executor finishes (after Finalize has persisted the final content).
var activeStreams sync.Map // key: sessionID (string), value: *SessionExecutor

// ExecutionMode distinguishes between interactive chat and task execution.
type ExecutionMode int

// Sentinel errors for RunResult.Err
var (
	errBackendCreate = errors.New("failed to create AI backend")
)

const (
	// ModeInteractive is for normal user-driven chat sessions with WS streaming.
	ModeInteractive ExecutionMode = iota
	// ModeScheduled is for automated task execution without a user present.
	ModeScheduled

	// contentKeyBlocks is the JSON key for content blocks in serialized messages.
	contentKeyBlocks = "blocks"
	// contentKeyMetadata is the JSON key for response metadata.
	contentKeyMetadata = "metadata"
	// cancelReasonUser is the cancel reason when the user explicitly cancels.
	cancelReasonUser = "user"
	// cancelReasonInterrupt stops the CURRENT turn so the next queued message can
	// run, without ending the session or dropping the queue. Set by
	// InterruptSessionTurn (the "interrupt and send" action on a queued message).
	//
	// It is deliberately distinct from cancelReasonUser: the user did not
	// abandon the reply, they redirected it, so the interrupted turn must NOT be
	// stamped "cancelled" and the queue must survive.
	cancelReasonInterrupt = "interrupt"
	// cancelReasonRestart is set during graceful server shutdown before the
	// session context is cancelled — the executor persists a restart warning so
	// the frontend shows the interrupted-response banner after reload.
	cancelReasonRestart = "restart"
	// cancelReasonMemberStop stops ONE group member's current speech. The group
	// round keeps running (the other members and the queue are untouched), so it
	// is NOT a turn-level cancel: the orchestrator only skips that speaker and
	// the bubble is stamped `stopped` instead of `cancelled`.
	//
	// Distinct from cancelReasonInterrupt ("interrupt and send"), which ends the
	// whole turn and keeps the queue.
	cancelReasonMemberStop = "member_stop"
	// contentKeyStopped is the JSON key marking a member speech the user stopped
	// on purpose. Deliberately NOT the `cancelled` key: that one means "the user
	// abandoned this turn" and carries a different badge.
	contentKeyStopped = "stopped"
	// blockTypeWarning is the content block type for warning messages.
	blockTypeWarning = "warning"
	// blockTypeThinking is the content block type for thinking (reasoning) text.
	blockTypeThinking = "thinking"
	// eventTypeContentReset clears accumulated blocks from a failed Prompt before retry.
	eventTypeContentReset = "content_reset"
	// eventTypeDone is the stream event type for stream completion.
	eventTypeDone = "done"
	// eventTypeFinalBlocks carries a finished turn's final content blocks so the
	// client can adopt them instead of reconciling its live copy against the DB
	// snapshot. Emitted by runTurnFinalize right after Finalize.
	eventTypeFinalBlocks = "final_blocks"

	// aiInternalErrorMessage is the fallback shown to the user when a turn
	// panics; the emitter and the test that pins the message share one copy so
	// the wording cannot drift.
	aiInternalErrorMessage = "AI internal error, please retry"
	// eventTypeError is the stream event type for errors.
	eventTypeError = "error"
	// eventTypeSessionUpdate is the stream event type for session updates.
	eventTypeSessionUpdate = "session_update"
	// eventTypeUserMessage announces a persisted user message to every session
	// subscriber (cross-device sync). Used by the direct send, the queue/push
	// path and auto-continue.
	eventTypeUserMessage = "user_message"
	// eventTypeSystemMessage announces a role='system' timeline row (a group
	// membership change) to the group's subscribers so it appears live instead
	// of only after a reload (decisions #40/#43). Distinct from user_message:
	// the frontend renders it as a centered row, not a user bubble.
	eventTypeSystemMessage = "system_message"
	// eventTypeQueueCancel removes pending queue bubbles on every subscriber
	// after the queue was cleared (user cancel, stop command, abort drain).
	eventTypeQueueCancel = "queue_cancel"
	// eventTypeToolUse is the stream event type for tool calls.
	eventTypeToolUse = "tool_use"
	// eventTypeToolResult is the stream event type for tool results.
	eventTypeToolResult = "tool_result"
	// roleAssistant is the assistant role for chat messages.
	roleAssistant = "assistant"
	// roleUser is the user role for chat messages.
	roleUser = "user"
	// contentKeyText is the JSON key for text in content blocks.
	contentKeyText = "text"
	// contentKeyContent is the JSON key for the "content" field, shared by the
	// stream event type, the coalescable-delta set, and several payload maps.
	contentKeyContent = "content"
	// contentKeyType is the JSON key for type in content blocks.
	contentKeyType = "type"
	// contentKeyReason is the JSON key for reason in content blocks.
	contentKeyReason = "reason"
	// contentKeyTitle is the JSON key for title in payload maps.
	contentKeyTitle = "title"
	// sourceManual / sourceAuto are the two provenance values shared by task
	// triggers, subscription sources and the STT mode settings: set by hand
	// versus derived automatically.
	sourceManual = "manual"
	sourceAuto   = "auto"

	// flushInterval rate-limits streaming persistence of the assistant message.
	// ACP backends emit bursts of incremental events (thinking/content deltas)
	// at thousands per minute; flushing full-block JSON + SQLite on every N
	// events saturates the consumer and the 512-slot stream channel fills,
	// dropping events. Persisting at most once per 500ms keeps the DB fresh
	// for reload-on-refresh without stalling the event loop.
	//
	// The flush aggregates three kinds of writes that used to happen per-event:
	//   - tool-call upserts (chat_tool_calls) — tracked by pendingToolCalls
	//   - context-state persistence (chat_sessions.context_state) — tracked by
	//     pendingContextPatches
	//   - the streaming row content (chat_history.content) — rewritten only when
	//     the marshaled content changed (lastWrittenContent comparison)
	// Consolidating them into the same 500ms window turns thousands of
	// per-event SQLite writes into a handful of batched ones, so the event-loop
	// goroutine no longer stalls the consumer on full-block JSON marshal +
	// SQLite, and the 512-slot stream channel stops dropping events.
	flushInterval = 500 * time.Millisecond

	// wsCoalesceInterval bounds how long a content/thinking delta may sit in the
	// coalescer before it is pushed to WS clients.
	//
	// Deliberately separate from flushInterval and much shorter: the 500ms window
	// is about DB write amplification, where a stale row is harmless (the
	// frontend renders from WS, not the DB). This one is about frame count, and
	// it directly bounds how long a token can be invisible on screen.
	//
	// 50ms matches the existing tool-call debounce (ai/acp_debounce.go) and sits
	// well under the frontend's own 300ms render throttle, so coalescing adds no
	// perceptible latency and cannot cause an extra render.
	wsCoalesceInterval = 50 * time.Millisecond
	// waitStreamsPollInterval is the polling period for WaitStreamsDrained.
	// Far below the 500ms flush window and the shutdown deadline, so it adds
	// no meaningful latency to a graceful stop.
	waitStreamsPollInterval = 25 * time.Millisecond

	// slowFinalizeThreshold is how long Finalize may take before its phase
	// breakdown is logged. Finalize sits between the agent stopping and the
	// terminal WS event the frontend waits on, so a slow one is exactly the
	// "cancel hangs for seconds" symptom. Normal finalize is well under this.
	slowFinalizeThreshold = 500 * time.Millisecond

	// slowCancelThreshold is how long CancelSession may spend on the caller's
	// goroutine (the WS read loop) before it is reported. Cancelling the agent
	// context is instant; anything beyond that is event bookkeeping and push
	// I/O, which is what makes the cancel request itself feel slow.
	slowCancelThreshold = 200 * time.Millisecond
)

// finalizeTimer accumulates per-phase durations for one Finalize call and logs
// them as a single structured line. Finalize runs on the critical path of a
// user cancel: the UI cannot clear its "stopping" state until the terminal
// event is emitted after Finalize returns. Splitting the phases is what
// distinguishes "the agent ignored the cancel" from "the agent stopped
// instantly and we then spent seconds writing to disk".
//
// Phases are recorded individually rather than as a running total so a caller
// can add a new phase without renumbering the existing ones.
type finalizeTimer struct {
	sessionID string
	start     time.Time
	phases    []any // slog attrs, in execution order
}

func newFinalizeTimer(sessionID string) *finalizeTimer {
	return &finalizeTimer{sessionID: sessionID, start: time.Now()}
}

// phase records the duration of one named step. The returned func is called
// when the step finishes.
func (ft *finalizeTimer) phase(name string) func() {
	began := time.Now()
	return func() {
		ft.phases = append(ft.phases, slog.Duration(name, time.Since(began)))
	}
}

// done logs the phase breakdown when the total exceeds slowFinalizeThreshold.
// Below the threshold the log would be noise: Finalize is on every turn's
// completion path, and a fast one needs no explanation.
func (ft *finalizeTimer) done(cancelReason string, blockCount int) {
	total := time.Since(ft.start)
	if total < slowFinalizeThreshold {
		return
	}
	attrs := make([]any, 0, 4+len(ft.phases))
	attrs = append(
		attrs,
		slog.String("session", ft.sessionID),
		slog.String("cancel_reason", cancelReason),
		slog.Int("blocks", blockCount),
		slog.Duration("total", total),
	)
	attrs = append(attrs, ft.phases...)
	slog.Warn("finalize: slow", attrs...)
}

// RunConfig configures a single SessionExecutor execution.
type RunConfig struct {
	Mode ExecutionMode

	// --- Common fields ---
	ProjectPath        string
	BackendName        string
	SessionID          string
	AgentID            string
	ChatRequest        ai.ChatRequest
	FileDir            string
	StreamingMessageID int64 // ID of the streaming assistant message placeholder (for tool call DB upsert)

	// TimelineSessionID mirrors TurnSpec.TimelineSessionID: the session whose
	// timeline this run broadcasts on. Empty means SessionID.
	TimelineSessionID string

	// PersistSessionID mirrors TurnSpec.PersistSessionID: the session whose
	// chat_history this run writes to, when it is not the broadcast one. Empty
	// means TimelineSessionID (the pre-split behavior).
	PersistSessionID string

	// SpeakerID mirrors TurnSpec.SpeakerID (member row id) for attribution.
	SpeakerID string

	// SuppressRecommendation mirrors TurnSpec.SuppressRecommendation: skip the
	// post-finalize summarization/recommendation for this run. Set for group
	// member turns, which write to the group timeline and are summarized once
	// by the orchestrator instead (decision #55). Keeps the executor free of
	// group knowledge.
	SuppressRecommendation bool

	// --- ModeInteractive only ---
	// LocalizeError formats error messages for display.
	// If nil, err.Error() is used. The handler provides an i18n implementation;
	// the scheduler provides nil (raw error strings).
	LocalizeError func(err error, key string, args map[string]any) string

	// --- ModeScheduled only ---
	TaskID      int64  // associated scheduled_tasks.id (0 for interactive)
	ExecutionID int64  // associated task_executions.id (0 for interactive)
	TriggerType string // "auto" | "manual"
}

// RunResult captures the outcome of a single SessionExecutor execution.
type RunResult struct {
	// Err is non-nil if the execution failed to start or encountered a fatal error.
	Err error
	// CancelReason is "user", "disconnect", or "" (normal completion).
	CancelReason string
	// Empty is true if the AI produced no content blocks.
	Empty bool
	// Asked is true when this turn emitted a question card (the model used the
	// ask-question tag and the interactive conversion produced a card). The
	// workflow engine uses it to move the node into waiting_input instead of
	// treating the turn as a normal completion.
	Asked bool
	// ReceivedTerminal is true if a "done" or "error" event was received from
	// the backend. False indicates the channel closed without a terminal event,
	// which typically means the CLI process crashed (OOM, SIGKILL).
	ReceivedTerminal bool

	// Blocks is the final accumulated content blocks from the AI response.
	Blocks []model.ContentBlock
	// Metadata contains token usage, cost, duration, and other response metadata.
	Metadata *ai.Metadata

	// WallMs is the wall-clock duration of the execution in milliseconds.
	WallMs int
	// FirstContentMs is the time to first content event for performance diagnosis.
	FirstContentMs int
	// MsgID is the database message ID after finalization (0 if not yet finalized).
	MsgID int64
}

// SessionExecutor handles the full lifecycle of a single AI session execution.
// It unifies the event loop logic for both interactive chat and tasks,
// with mode-specific behavior controlled by RunConfig.
//
// The caller is responsible for:
//   - Creating and managing the context (including cancel functions)
//   - Setting session running state (TrySetSessionRunning / SetSessionRunning)
//   - Handling post-execution logic (WS terminal events, drain loop, task status updates)
type SessionExecutor struct {
	cfg RunConfig
	ctx context.Context
	// cardIDPrefix prefixes every card block this executor creates. It is
	// derived once per message id so buildResult and Finalize agree; when no
	// id exists (bare tests) a uuid keeps two executors from colliding.
	cardIDPrefix string

	// mu guards the accumulated state below. It is normally owned by the single
	// event-loop goroutine (handleNonTerminalEvent/buildResult/Finalize all run
	// there), but FlushStreamingNow on the graceful-shutdown path reads the same
	// state concurrently from another goroutine — the mutex makes that read safe.
	mu sync.Mutex

	// Internal state accumulated during execution
	blocks           []model.ContentBlock
	responseMetadata *ai.Metadata
	receivedTerminal bool
	// asked records that the turn emitted a question card. Set by
	// postProcessBlocks (interactive mode only) and copied to RunResult.Asked.
	asked bool
	// terminalReason is why the backend ended the turn when it did not end on
	// its own (a done event's Reason). Empty for an ordinary completion. It
	// becomes a warning block so the reply is not presented as whole.
	terminalReason string
	wallStart      int64 // unix millis at execution start
	// toolStarts tracks the start time of each tool call (by tool ID) so the
	// wall-clock duration can be computed when the tool completes.
	toolStarts map[string]time.Time
	// genMs accumulates the time the model actually spent emitting output.
	// genSpanStart is the start of the CURRENT streaming burst, or the zero
	// time when the model is not talking (waiting on a tool result, or the
	// turn is over). Only the event-loop goroutine touches both fields.
	genMs        int64
	genSpanStart time.Time
	// toolPending records that a tool call was announced and the model has not
	// produced output since; toolStartAt is when it was announced. The next
	// delta (or the tool_result) then closes the burst at toolStartAt, so the
	// stretch the tool occupied stays out of the denominator — including for
	// backends that never emit tool_result, where that delta is the only
	// evidence the tool finished.
	toolPending bool
	toolStartAt time.Time
	// lastFlush is the last time flushStreamingMessage wrote to the DB.
	// Used to rate-limit streaming persistence (flushInterval) so a burst of
	// incremental events (e.g. ACP thinking deltas) does not saturate the
	// consumer with full-block JSON marshal + SQLite writes.
	lastFlush time.Time
	// forceIncludeThinking is set by the graceful-shutdown flush
	// (FlushStreamingNow → flushStreamingLocked(true)). Once set, subsequent
	// rate-limited flushes keep thinking in the content instead of stripping it
	// — otherwise a flush(false) racing the process exit would overwrite the
	// just-persisted thinking with a thinking-less body while chat_thinking
	// already holds records the frontend would never lazy-load.
	forceIncludeThinking bool

	// pendingToolCalls tracks tool-call IDs whose DB row (chat_tool_calls)
	// has not yet been upserted. Per-event upsert calls were moved into the
	// 500ms flush window. Storing IDs (not pointers into e.blocks) is safe
	// across append reallocations — the flush re-scans e.blocks for the latest
	// block state. The set makes the batch idempotent when a tool receives many
	// incremental updates before the flush runs.
	pendingToolCalls map[string]struct{}

	// pendingContextPatches accumulates mode/thinking-effort/usage state changes
	// that need persisting into chat_sessions.context_state. Deduplicated by
	// field key so a burst of usage_update events writes once per flush window.
	pendingContextPatches map[string]string

	// lastWrittenContent is the content JSON most recently written to the
	// streaming row. flushStreamingLocked skips the full-row UPDATE when the
	// freshly-marshaled content equals this value, so an unchanged stream does
	// not re-marshal + re-write every 500ms. Comparing marshaled output (rather
	// than a dirty flag) is robust to direct e.blocks mutations in tests and
	// keeps the write count proportional to actual changes.
	lastWrittenContent string

	// thinkingFlushed tracks, per thinking block (by think_id), how much of its
	// text has been persisted to chat_thinking as incremental seq chunks. The
	// streaming flush appends only b.Text[flushedBytes:] at the next seq, so a
	// long running thinking block (tens of KB) is never re-written in full on
	// every 500ms window. Persisted in memory (single writer inside the event
	// loop, under e.mu) — not re-derived from the DB on each flush.
	thinkingFlushed map[string]*thinkingFlushState

	// coalescer merges consecutive content/thinking deltas into one WS frame.
	// Driven exclusively by the event-loop goroutine (handleNonTerminalEvent and
	// the ticker in RunWithChannel), so it needs no lock of its own.
	coalescer *streamCoalescer

	// connKey is the session id the stream_seq numbers are keyed by (set at
	// construction; timelineSID() needs the executor to be complete, so it is
	// cached rather than recomputed per event).
	connKey string

	// steerSplit records that this turn's reply was split at a mid-turn
	// injection. The injection could only have been made from this session's own
	// UI, so the user is provably looking at it: Finalize must re-anchor
	// last_read_at for the "after" half too, exactly as the split does for the
	// "before" half. Without this the after-half's completed_at (stamped seconds
	// later, at the end of the turn) overtakes the anchor the split wrote and
	// flips the session back to unread while the user is still reading it.
	steerSplit bool
}

// thinkingFlushState is the per-block incremental flush cursor. nextSeq is the
// seq value the next delta chunk will be stored at; flushedBytes is the length
// of b.Text already persisted (everything before it is durable).
type thinkingFlushState struct {
	nextSeq      int
	flushedBytes int
}

// effectiveTimelineSessionID returns TimelineSessionID when set, else
// SessionID. Persistence and WS broadcast use this; connection state
// (external_session_id, transport, model, cancel reason) uses SessionID.
func (c RunConfig) effectiveTimelineSessionID() string {
	if c.TimelineSessionID != "" {
		return c.TimelineSessionID
	}
	return c.SessionID
}

// NewSessionExecutor creates a new executor for the given configuration.
// The caller retains ownership of the context — the executor does NOT derive
// a new context with its own cancel function. This prevents double-cancel
// hierarchies where the cancellation infrastructure can't reach the executor's
// inner context.
func NewSessionExecutor(ctx context.Context, cfg RunConfig) *SessionExecutor {
	e := &SessionExecutor{
		cfg:                   cfg,
		ctx:                   ctx,
		toolStarts:            make(map[string]time.Time),
		pendingToolCalls:      make(map[string]struct{}),
		pendingContextPatches: make(map[string]string),
		thinkingFlushed:       make(map[string]*thinkingFlushState),
	}
	// The coalescer forwards merged deltas through the real WS fan-out. Injected
	// as a callback so the coalescer stays free of executor state and can be
	// unit-tested on its own.
	// Coalesced deltas go through the delivery-aware sink when the WS layer is
	// activated: a frame whose subscriber queue was full is then resent in place
	// instead of vanishing ("a few list items are missing"). Without activation
	// the plain emit path is used, exactly as before.
	e.coalescer = &streamCoalescer{emit: e.emitStreamEvent, sessionID: e.timelineSID(), deliver: e.deliverCoalesced}
	// Every event this executor forwards carries the timeline's stream_seq, so
	// that a stretch of content that never reached the client (a full channel on
	// the ACP notification goroutine, a WebSocket queue that was full) is
	// detectable instead of silently absent from the reply.
	e.connKey = e.timelineSID()
	// Resolve the streaming row ONCE when the caller did not supply one. The
	// production caller (run_turn.go) always passes the placeholder id it just
	// created, because content writes must target THAT row even when several
	// streams share a timeline (parallel group speaking). This fallback exists
	// for callers that build a RunConfig without the id (chiefly tests); it
	// resolves against the TIMELINE session (where the row lives) rather than
	// the connection session. Resolving here, before any concurrent write, is
	// what makes the later by-id writes consistent. Guarded on DBReady so a
	// bare executor in an isolated unit test (no DB) stays a no-op.
	if e.cfg.StreamingMessageID <= 0 && store.DBReady() {
		e.cfg.StreamingMessageID = GetStreamingMessageID(e.persistSID())
	}
	e.refreshCardIDPrefix()
	// Register so graceful shutdown can flush this stream's accumulated blocks.
	// Removed by unregisterActiveStream once the executor has finished.
	activeStreams.Store(cfg.SessionID, e)
	return e
}

// timelineSID is the session this run broadcasts WS events on. It equals
// cfg.SessionID unless a caller redirected it (group turn → group session,
// workflow node turn → the run session).
//
// Connection semantics (external_session_id, transport, model, cancel reason,
// context_state, activeStreams registry) MUST keep using cfg.SessionID.
func (e *SessionExecutor) timelineSID() string {
	return e.cfg.effectiveTimelineSessionID()
}

// persistSID is the session this run's chat_history rows (and the thinking /
// tool-call rows hanging off them) belong to. It equals timelineSID() unless
// PersistSessionID split them apart — a workflow node turn writes to its own
// node session while broadcasting on the run session.
func (e *SessionExecutor) persistSID() string {
	if e.cfg.PersistSessionID != "" {
		return e.cfg.PersistSessionID
	}
	return e.timelineSID()
}

// emitStreamEvent is the coalescer's sink: the actual per-event WS fan-out.
// Split out from forwardEvent so the coalescer's buffer boundary and the
// transport are separable (and so emit never re-enters the coalescer).
func (e *SessionExecutor) emitStreamEvent(event ai.StreamEvent) {
	ws.EmitToSession(e.timelineSID(), event)
}

// deliverCoalesced hands one flushed batch to the WS delivery layer.
//
// Returns the number of frames the client did not receive. Only the frame-level
// queue is involved here: the batch has already been numbered at creation, so a
// resend carries the same numbers and the client sees a continuous stream.
// Without an activated delivery layer this is a no-op and emitStreamEvent (the
// coalescer's own emit) does the fan-out.
func (e *SessionExecutor) deliverCoalesced(sessionID string, events []ai.StreamEvent) int {
	if !ai.SessionHasSubscriber(sessionID) {
		// Nobody subscribed: the client loads history when it subscribes, so this
		// is not a loss a user ever saw.
		for _, ev := range events {
			_ = ai.DeliverSessionEvent(sessionID, ev)
		}
		return 0
	}
	for _, ev := range events {
		if !ai.DeliverSessionEvent(sessionID, ev) {
			// No delivery layer wired (tests): fall back to the plain fan-out,
			// which is what the coalescer's own emit did.
			e.emitStreamEvent(ev)
		}
	}
	return 0
}

// flushCoalesced pushes any buffered delta to WS clients immediately.
func (e *SessionExecutor) flushCoalesced() {
	e.coalescer.flush()
}

// unregisterActiveStream removes the executor from the active-streams registry.
// Called after the executor has finished (RunWithChannel terminal or Finalize),
// so a graceful shutdown does not flush an already-finalized stream.
func (e *SessionExecutor) unregisterActiveStream() {
	activeStreams.Delete(e.cfg.SessionID)
}

// FlushStreamingNow forces a final persistence of accumulated content for every
// actively streaming session. It is called by the server's graceful-shutdown
// path (SIGINT/SIGTERM) BEFORE the HTTP server is drained, so a restart loses
// only the content that arrived within the last rate-limit window.
//
// Each active executor is flushed with includeThinking=true: thinking blocks are
// written into the streaming row content (slimmed) and recorded into
// chat_thinking, so a restarted server keeps the reasoning content that the
// per-500ms flush skips. The flush is mutex-guarded against the event-loop
// goroutine and sets a sticky flag so no racing rate-limited flush can strip
// the thinking back out.
//
// This is a one-shot best-effort snapshot: executors that finish concurrently
// after being iterated still finalize normally; executors that keep streaming
// while the process is shutting down are left as streaming=1 rows, which the
// startup orphan-cleanup marks as cancelled (preserving whatever was flushed).
func FlushStreamingNow() {
	activeStreams.Range(func(key, value any) bool {
		if e, ok := value.(*SessionExecutor); ok {
			e.flushStreamingLocked(true)
		}
		return true
	})
}

// WaitStreamsDrained blocks until every active SessionExecutor has finished
// (i.e. Finalize has persisted the streaming=0 completion marker to the DB),
// or ctx is done. It is called by the graceful-shutdown path AFTER
// FlushStreamingNow so the AI goroutines get a chance to drain their event
// channels and finalize the final few hundred ms of output instead of having
// the process exit mid-Finalize (which leaves streaming=1 rows behind).
//
// The activeStreams registry has exactly the right semantics for this wait:
// entries are registered in NewSessionExecutor (after the streaming placeholder
// row exists) and removed by Finalize AFTER FinalizeStreamingMessage has set
// streaming=0. So an empty registry means every known stream has been fully
// persisted.
//
// One caveat, and it is about the START of a turn, not its end: an entry is
// absent both BEFORE NewSessionExecutor runs and after Finalize. A turn that has
// claimed its session but not yet built its executor (placeholder insert,
// backend create, ExecuteStream) is invisible here, so "the registry is empty"
// does not mean "no turn is running" — a caller that needs that guarantee (test
// fixtures restoring global state) must also check service.TurnActivityForTest.
// The reverse direction is exact: entries are removed by unregisterActiveStream
// as the LAST statement of Finalize and by abandonTurn, never on RunWithChannel's
// exit, so an empty registry really does mean every known stream is persisted.
//
// Polling is used instead of a condition variable because the registry is a
// sync.Map with no add/remove hooks; 25ms is far below the 500ms flush window
// and a 5s shutdown deadline, so it adds no meaningful latency.
func WaitStreamsDrained(ctx context.Context) {
	for {
		empty := true
		activeStreams.Range(func(_, _ any) bool {
			empty = false
			return false // stop iteration at first entry
		})
		if empty {
			return
		}
		select {
		case <-ctx.Done():
			slog.Warn("WaitStreamsDrained: deadline reached with streams still active",
				slog.Int("active", activeStreamCount()))
			return
		case <-time.After(waitStreamsPollInterval):
		}
	}
}

// activeStreamCount returns the number of entries in the active-streams
// registry, used for shutdown diagnostics.
func activeStreamCount() int {
	n := 0
	activeStreams.Range(func(_, _ any) bool {
		n++
		return true
	})
	return n
}

// WaitSessionStreamDrained blocks until the SessionExecutor for the given
// session has finished (its Finalize has persisted the streaming=0 marker), or
// the timeout elapses. Unlike WaitStreamsDrained (which waits for ALL sessions),
// this waits only for one session's executor.
//
// It is used by the rewind handler: CancelSession cancels the Go context but is
// asynchronous — the executor goroutine still drains its event channel and runs
// Finalize afterwards. Truncating the history in that window lets a late
// FinalizeStreamingMessage / UpdateStreamingMessage land on the preserved anchor
// row. Waiting for the executor to unregister closes that window.
//
// On timeout it logs a warning and returns (best-effort — same exposure as
// Archive/Destroy which do not wait at all).
func WaitSessionStreamDrained(sessionID string, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for {
		if _, ok := activeStreams.Load(sessionID); !ok {
			return
		}
		if time.Now().After(deadline) {
			slog.Warn("WaitSessionStreamDrained: deadline reached with session stream still active",
				slog.String("session", sessionID))
			return
		}
		time.Sleep(waitStreamsPollInterval)
	}
}

// handleNonTerminalEvent processes a single non-terminal stream event.
//
//nolint:gocyclo,gocognit // one branch per event type (content_reset, tool, metadata, context-state, flush gate); the dispatch is inherently a flat switch and splitting it would scatter the ordering invariants documented inline
func (e *SessionExecutor) handleNonTerminalEvent(event ai.StreamEvent) {
	// Measure "the model was talking" before any type-specific handling: the
	// accounting must see the raw event stream, not what is forwarded (deltas
	// are coalesced on the way out, never here).
	e.trackGenerationSpan(event, time.Now())

	// No flush-before-dispatch here on purpose. Every client-visible emission in
	// this executor goes through forwardEvent → coalescer.add, and the coalescer
	// itself flushes any buffered delta before emitting a non-delta event. That
	// makes the ordering invariant (a barrier must not overtake buffered text)
	// hold by construction, in one place, rather than being re-asserted at each
	// call site. Types below that return without forwarding (session_capture,
	// compact_detected) emit nothing, so they cannot reorder anything.

	// content_reset: clear accumulated blocks from a failed Prompt before retry.
	// Sent by ACPBackend.ExecuteStream when the first Prompt fails due to peer
	// disconnect and the retry Prompt will re-emit the full response. Without
	// this, AccumulateBlock would append the retry's content onto the stale
	// partial content from the first attempt, producing duplicated text.
	if event.Type == eventTypeContentReset {
		e.mu.Lock()
		slog.Warn("session executor: content_reset, clearing accumulated blocks",
			slog.String("session", e.cfg.SessionID),
			slog.Int("blocks_before", len(e.blocks)))
		e.blocks = nil
		e.responseMetadata = nil
		e.lastFlush = time.Time{}
		e.toolStarts = make(map[string]time.Time)
		e.pendingToolCalls = make(map[string]struct{})
		e.pendingContextPatches = make(map[string]string)
		e.lastWrittenContent = ""
		e.thinkingFlushed = make(map[string]*thinkingFlushState)
		e.resetGenerationSpans()
		e.mu.Unlock()
		// Reset the streaming message in DB to empty so stale partial content
		// doesn't persist if the retry Prompt fails or the server crashes.
		emptyContent, _ := json.Marshal(map[string]any{contentKeyBlocks: []any{}}) // safe: known structure
		if err := UpdateStreamingMessageByID(e.persistSID(), e.cfg.StreamingMessageID, string(emptyContent)); err != nil {
			slog.Error("failed to reset streaming message after content_reset",
				slog.String("session", e.cfg.SessionID),
				slog.String("err", err.Error()))
		}
		// Delete stale tool call rows from the first (failed) Prompt.
		// The retry will re-insert them as fresh entries via upsertToolCallToDB.
		if e.cfg.StreamingMessageID > 0 {
			if _, err := store.WriteExec("DELETE FROM chat_tool_calls WHERE message_id = ?", e.cfg.StreamingMessageID); err != nil {
				slog.Error("failed to delete stale tool calls after content_reset",
					slog.Int64("message_id", e.cfg.StreamingMessageID),
					slog.String("err", err.Error()))
			}
			// Also delete thinking rows the periodic flush wrote for the first
			// (failed) Prompt. Without this, a crash after the retry would leave
			// the stale thinking behind — the frontend would lazy-load it by the
			// (unchanged) message_id + think_id and show reasoning from the
			// failed attempt.
			if _, err := store.WriteExec("DELETE FROM chat_thinking WHERE message_id = ?", e.cfg.StreamingMessageID); err != nil {
				slog.Error("failed to delete stale thinking after content_reset",
					slog.Int64("message_id", e.cfg.StreamingMessageID),
					slog.String("err", err.Error()))
			}
		}
		// Forward to WS clients so the frontend clears its rendered partial content.
		e.forwardEvent(event)
		return
	}

	// session_capture: persist external session ID
	if event.Type == "session_capture" {
		if event.Content != "" {
			e.captureExternalSessionID(event.Content)
		}
		return
	}

	// steer_boundary: a mid-turn injected message just entered the running turn.
	// Split the assistant reply here so the injected question renders between the
	// "before" and "after" halves instead of below a reply that is still
	// streaming. Handled before the generic forward/accumulate path because the
	// split itself owns persisting and announcing the new row.
	if event.Type == "steer_boundary" {
		e.splitAtSteerBoundary(event)
		return
	}

	// compact_detected: the agent just compacted this session's context. Persist
	// the flag so the NEXT turn re-injects the system prompt, then swallow the
	// event — it is an internal signal, not client-visible content.
	if event.Type == "compact_detected" {
		MarkSessionCompacted(e.cfg.SessionID)
		return
	}

	// system_message: a backend-emitted timeline note. Today the only producer
	// is the built-in agent announcing that a turn used up its step budget.
	// It is persisted and announced exactly like the compaction notice, and the
	// raw event is swallowed: the generic forward path would send it without a
	// database row, so a reload would lose it.
	if event.Type == eventTypeSystemMessage {
		if event.SystemMessage != nil && event.SystemMessage.Content != "" {
			if id, err := AddSystemMessage(e.cfg.ProjectPath, e.persistSID(), event.SystemMessage.Content); err != nil {
				slog.Warn("system message: persist failed", "err", err, "sid", e.cfg.SessionID)
			} else {
				ws.EmitToSession(e.timelineSID(), ai.StreamEvent{
					Type:          eventTypeSystemMessage,
					SystemMessage: &ai.SystemMessageData{MessageID: id, Content: event.SystemMessage.Content},
				})
			}
		}
		return
	}

	// compacted: the built-in backend just folded older turns into a summary.
	// Persist the summary WITH its boundary so the next turn replays only what
	// came after it; without the boundary the same history would be compacted
	// again on every turn.
	//
	// The event is forwarded (unlike compact_detected) because the user must see
	// it: "it forgot what I said" and "it summarized what I said" look identical
	// from the outside, and only one of them is a problem.
	if event.Type == "compacted" {
		if event.Summary != "" {
			// The boundary is what the ENGINE folded, not "everything finalized
			// so far" — see builtinSummaryFromCompaction. Without it, the same
			// history is compacted again on every turn; with the wrong one, the
			// turns the engine deliberately kept are silently dropped next turn.
			SetBuiltinSummary(e.cfg.SessionID,
				builtinSummaryFromCompaction(event, e.cfg.ChatRequest.History))
		}
		// The "compacted" type is an internal signal and is swallowed here.
		//
		// The user-visible notice is NOT carried on this event: the backend
		// emits it as ordinary content, so it lands in the assistant bubble.
		// That is the fix for a /compact turn ending with an empty reply — a
		// system-row notice left the bubble with no content, the executor
		// stamped "AI returned no content" on it, and auto-continue treated
		// that as an abnormally ended turn and resumed the agent (which then
		// read the literal "/compact" text as its task and started working).
		return
	}

	// Inject per-tool duration into completion events before forwarding,
	// so WS clients and AccumulateBlock both see it.
	if event.Type == eventTypeToolUse || event.Type == eventTypeToolResult {
		e.trackToolDuration(&event)
	}

	// Accumulate block BEFORE forwarding, so a thinking block's freshly minted
	// think_id can ride the very event that opens it. Guarded so
	// FlushStreamingNow (shutdown goroutine) can read e.blocks concurrently
	// without a data race.
	//
	// Reordering is safe for event ordering: what guarantees a client sees
	// events in order is the coalescer (a non-delta flushes buffered text
	// before emitting), not the order of these two calls. The lock is released
	// before forwarding because forwardEvent fans out to WS clients and must
	// not run under e.mu.
	e.mu.Lock()
	// A tool call ends the parent's current reasoning (AccumulateBlock closes
	// the block). Record it before mutating so the transition can be announced
	// to live clients below — without that frame the frontend keeps the block
	// spinning until the turn ends.
	closedThinking := event.Type == eventTypeToolUse && event.Tool != nil &&
		ai.HasOpenThinking(e.blocks, event.Tool.ParentToolCallID)
	thinkID := ai.AccumulateBlock(&e.blocks, event)
	// Queue tool-call upserts for the next flush window instead of writing per
	// event — a burst of incremental tool_use updates would otherwise issue one
	// SQLite write per event and stall the consumer.
	if event.Type == eventTypeToolUse || event.Type == eventTypeToolResult {
		if event.Tool != nil && event.Tool.ID != "" {
			e.pendingToolCalls[event.Tool.ID] = struct{}{}
		}
	}
	e.mu.Unlock()

	// Stamp the block's identity onto the event: the one that opens the block
	// and every delta of it, so the coalescer can tell blocks apart. Empty for
	// all other event types.
	if thinkID != "" {
		event.ThinkID = thinkID
	}

	// Commit this block's thinking text BEFORE telling clients it is done.
	//
	// thinking_done is a client's cue to fetch the full reasoning from
	// chat_thinking. The periodic flush is rate-limited to 500ms, so without
	// this the event routinely arrives first and the client caches a PREFIX of
	// the block — the reported truncated reasoning (observed: 760 of 844 chars
	// cached; another case 17124 of 18887), which then never refetched because
	// the cache looked populated.
	//
	// Safe here: AccumulateBlock (above) has already seen every delta — the
	// coalescer only merges the OUTBOUND frames and never writes e.blocks — so
	// flushing now writes the block's complete text. A separate lock scope is
	// required because forwardEvent must not run under e.mu; flushPendingThinking
	// takes no lock of its own (its callers hold e.mu), so this cannot deadlock.
	if event.Type == "thinking_done" {
		e.mu.Lock()
		e.flushPendingThinking()
		e.mu.Unlock()
	}

	// A tool call just closed this parent's thinking block (AccumulateBlock).
	// Announce it so a live client stops the spinner NOW instead of at turn
	// end — "reason, then act" rounds emit no text chunk, so no thinking_done
	// would ever arrive for them. Flush the block's text first, exactly like
	// the explicit thinking_done branch above: the event is the client's cue to
	// fetch the reasoning, and the rate-limited flush may not have written it.
	if closedThinking {
		e.mu.Lock()
		e.flushPendingThinking()
		e.mu.Unlock()
		e.forwardEvent(ai.StreamEvent{
			Type:             "thinking_done",
			ParentToolCallID: event.Tool.ParentToolCallID,
			MemberName:       event.MemberName,
			MemberColor:      event.MemberColor,
		})
	}

	// Forward event to WS clients via StreamHub
	e.forwardEvent(event)

	// metadata capture
	//
	// Accumulated rather than replaced. A backend may report accounting
	// incrementally, and replacing kept only whatever arrived last; the token
	// counters therefore SUM (each frame reports one model round) while every
	// other field is filled in only when still empty. The terminal frame below
	// merges on top of this.
	if event.Type == contentKeyMetadata && event.Meta != nil {
		e.mu.Lock()
		if e.responseMetadata == nil {
			e.responseMetadata = &ai.Metadata{}
		}
		e.addMetadataUsage(e.responseMetadata, event.Meta)
		e.mu.Unlock()
		if event.Meta.SessionID != "" {
			e.captureExternalSessionID(event.Meta.SessionID)
		}
	}

	// Context-state persistence (mode/thinking-effort/usage) is deferred to the
	// next flush window so a burst of usage_update events writes once instead of
	// per event. The event is queued into the pending map; the flush writes
	// chat_sessions.context_state atomically.
	if event.Type == "mode_update" || event.Type == "thinking_effort_update" || event.Type == "usage_update" {
		e.persistContextStateToPending(event)
	}

	// Incremental persistence (rate-limited). Persisting every N events is too
	// aggressive for ACP backends that emit bursts of incremental deltas — the
	// full-block JSON marshal + SQLite write stalls the consumer and the stream
	// channel fills, dropping events. Persist at most once per flushInterval.
	// Not under e.mu: flushStreamingLocked takes e.mu itself, and lastFlush is
	// only touched by this single event-loop goroutine.
	if time.Since(e.lastFlush) >= flushInterval {
		e.flushStreamingMessage()
		e.lastFlush = time.Now()
	}
}

// forwardEvent forwards an event to WS clients via StreamHub, coalescing
// consecutive content/thinking deltas into a single frame.
// Context-state persistence (mode, thinking effort, usage) is deferred to the
// flush window via persistContextStateToPending — see handleNonTerminalEvent.
func (e *SessionExecutor) forwardEvent(event ai.StreamEvent) {
	forwardEvent := event
	if forwardEvent.StreamSeq == 0 {
		// Numbered here when the backend did not (the built-in agent, CLI
		// parsers): a numbered stretch after an unnumbered one is what lets the
		// delivery layer, and the client, tell that something is missing.
		ai.NumberStreamEventForSession(&forwardEvent, e.connKey)
	}
	if (event.Type == eventTypeToolUse || event.Type == eventTypeToolResult) && event.Tool != nil {
		meta := ai.ExtractToolCallMeta(event)
		forwardEvent.ToolMeta = &meta
	}
	// Stamp the owning streaming row so the frontend can route this event to
	// the correct bubble when several streams share a timeline (parallel group
	// speaking). cfg.StreamingMessageID is written only from this same event
	// loop (NewSessionExecutor before the executor is shared, and the steer
	// split), so reading it here needs no lock — taking e.mu would serialize
	// every event behind a flush's DB I/O and stall the stream.
	if forwardEvent.StreamingMessageID == 0 {
		forwardEvent.StreamingMessageID = e.cfg.StreamingMessageID
	}

	// Deltas are buffered and merged; every other type is an ordering barrier
	// the coalescer flushes before emitting. The ordering guarantee lives in the
	// coalescer, so this stays a single call.
	e.coalescer.add(forwardEvent)
}

// RunWithChannel executes the event loop against a pre-built event channel.
// This is the core event processing logic shared by both interactive and scheduled modes.
// The caller is responsible for creating the backend and obtaining the event channel.
func (e *SessionExecutor) RunWithChannel(eventCh <-chan ai.StreamEvent) RunResult {
	e.wallStart = time.Now().UnixMilli()
	wallStart := time.Now()

	// flushTicker guarantees that sparse-but-ongoing streams (e.g. a long tool
	// call with few content events) still get persisted periodically, even when
	// no event trips the rate-limited flush in handleNonTerminalEvent.
	flushTicker := time.NewTicker(flushInterval)
	defer flushTicker.Stop()

	// coalesceTicker releases buffered content/thinking deltas on a short window.
	// Separate from flushTicker: that one bounds DB write amplification (500ms,
	// a stale row is invisible to the user), this one bounds how long a token
	// can stay off-screen.
	coalesceTicker := time.NewTicker(wsCoalesceInterval)
	defer coalesceTicker.Stop()

	// The terminal "done"/"error"/"cancelled" events are NOT emitted from here —
	// the handler (handler/chat.go markDoneAndSendFinal) and the scheduler send
	// them after RunWithChannel AND Finalize have returned. Any delta still
	// buffered at that point would arrive AFTER the terminal event, and the
	// frontend has already left streaming state by then, so its content handler
	// would drop it (no streaming message to append to). Flushing on exit closes
	// that window.
	//
	// A defer (rather than a flush before each of the three returns below)
	// covers every exit path, including ones added later. It is safe after the
	// return value is computed: flushing only performs WS fan-out and does not
	// touch e.blocks or any field buildResult reads.
	defer e.flushCoalesced()
	// NOTE: unregistration is deferred to Finalize (after streaming=0 is
	// written). Registering here in NewSessionExecutor and unregistering only
	// there keeps the activeStreams registry a faithful "stream not yet fully
	// persisted" set, so WaitStreamsDrained can reliably wait for finalization
	// during graceful shutdown. Unregistering on RunWithChannel exit would open
	// a window where the executor is absent from the registry while its
	// Finalize (the actual durability point) has not run yet.

	for {
		select {
		case event, ok := <-eventCh:
			if !ok {
				// Channel closed without a terminal event — CLI process crash
				return e.buildResult(false, wallStart)
			}
			if event.Type == eventTypeDone || event.Type == eventTypeError {
				e.handleTerminalEvent(event)
				return e.buildResult(true, wallStart)
			}

			e.handleNonTerminalEvent(event)

		case <-e.ctx.Done():
			return e.buildResult(e.receivedTerminal, wallStart)

		case <-flushTicker.C:
			if len(e.blocks) > 0 {
				e.flushStreamingMessage()
				e.lastFlush = time.Now()
			}

		case <-coalesceTicker.C:
			// Release buffered deltas. A no-op when nothing is pending (a long
			// tool call with no output), so this costs a nil check per window.
			e.flushCoalesced()
		}
	}
}

// handleTerminalEvent records the terminal state of the turn (stop reason and
// run-level metadata) and, for "error" events, persists the failure block and
// forwards it to WS clients as a non-terminal warning. Kept out of
// RunWithChannel's select loop so the event loop stays readable.
func (e *SessionExecutor) handleTerminalEvent(event ai.StreamEvent) {
	e.receivedTerminal = true
	// A terminal event may name WHY the turn ended when it did not end
	// on its own — today only a stall watchdog closing an adopted
	// turn (ReasonStalled). Recorded before the metadata merge so the
	// bubble can explain itself: without it a turn that was cut off
	// looks identical to one that finished typing.
	if event.Type == eventTypeDone && event.Reason != "" {
		e.mu.Lock()
		e.terminalReason = event.Reason
		e.mu.Unlock()
	}
	// The terminal event carries the run's own accounting: the stop
	// reason and the TOTALS across every round. Nothing else reports
	// those — the per-round metadata events each carry one round, so
	// ignoring this Meta recorded only the LAST round's token counts
	// and left stop_reason empty in the ledger, which is why a turn
	// that hit its budget looked identical to one that answered.
	if event.Meta != nil {
		e.mu.Lock()
		if e.responseMetadata == nil {
			e.responseMetadata = &ai.Metadata{}
		}
		ai.MergeMetadata(e.responseMetadata, event.Meta)
		e.mu.Unlock()
	}
	// For "error" events, AccumulateBlock handles them.
	// We process the error event but still finalize.
	if event.Type == eventTypeError {
		ai.AccumulateBlock(&e.blocks, event)
		e.upsertToolCallToDB(event)
		// Forward the failure to WS clients as a NON-TERMINAL warning.
		//
		// Without this the error only ever reached the DB (as the
		// warning block AccumulateBlock just appended), so a client
		// saw an empty reply until some unrelated loadHistory
		// rebuilt the array — the "no assistant message until I
		// switch away and back" defect.
		//
		// It must be a warning, not the raw "error" event: "error"
		// is terminal for the frontend (it stops the stream and
		// clears `loading`), but the RUN is not necessarily over —
		// auto-continue retries an abnormally terminated turn and
		// the drain loop may still have queued messages. Ending the
		// client's stream here would desync it from a backend that
		// keeps working. Warning also matches what every CLI
		// backend already emits for the same failure
		// ("AI backend exited abnormally"), and the block type the
		// message is persisted as.
		//
		// Forwarded BEFORE buildResult/finalize, so it lands on the
		// still-streaming placeholder (the terminal event that
		// closes it is sent later by the drain loop / handler).
		e.forwardEvent(warningFromTerminalError(event))
	}
}

// warningFromTerminalError turns a terminal error event into the non-terminal
// warning that is forwarded to clients.
//
// It COPIES the event instead of re-listing the fields it thinks a banner
// needs. The hand-written copy that used to live at the call site silently
// dropped LoginCmd, and later Backend/LoginQR: an auth_required banner then
// arrived live with no buttons at all and only gained them after a reload
// rebuilt the block from the DB ("switch away and back and it appears"). Any
// new field on the error event must survive this hop, and a copy cannot forget
// one.
func warningFromTerminalError(event ai.StreamEvent) ai.StreamEvent {
	warn := event
	warn.Type = blockTypeWarning
	warn.Content = event.Error
	warn.Error = ""
	// These belong to other event kinds; carrying them on a warning would make
	// the payload describe two things at once.
	warn.Meta = nil
	warn.Tool = nil
	warn.QueueEvent = nil
	return warn
}

// refreshCardIDPrefix keeps card ids stable within one message and distinct
// across messages. Called at construction and after a steer split.
//
// With no message id the prefix carries a uuid. The ownership check cannot
// trace such a card (there is no message to look up), so it accepts it; the
// uuid keeps two id-less executors from overwriting each other's decisions.
func (e *SessionExecutor) refreshCardIDPrefix() {
	if e.cfg.StreamingMessageID > 0 {
		e.cardIDPrefix = fmt.Sprintf("card-%d", e.cfg.StreamingMessageID)
		return
	}
	e.cardIDPrefix = "card-local-" + uuid.New().String()
}

// postProcessBlocks applies finalize post-processing on blocks:
// declared-card conversion, rejected-tool removal, thinking-block merging,
// terminal thinking completion, and terminal tool completion.
// Shared by buildResult and Finalize to prevent divergence.
// NOTE: persistToolCalls must be called separately after Finalize
// uses postProcessBlocks, to avoid double-persisting from buildResult.
//
// Every caller is a TERMINAL path (buildResult on done/error/ctx.Done, Finalize,
// and the steer split's "before" half), which is what makes MarkAllThinkingDone
// and CloseUnfinishedTools correct here: nothing can still be running once the
// turn is over. Neither is applied on the streaming flush path, where done=false
// is a real, current fact.
func (e *SessionExecutor) postProcessBlocks(blocks []model.ContentBlock, allowCards bool) []model.ContentBlock {
	// Declared card tags become card blocks. A cancelled turn produced no
	// usable answer, so its tags must not become cards the user can act on.
	if allowCards {
		blocks = ai.ConvertCardBlocks(blocks, e.cardIDPrefix)
	}

	// Ask detection (interactive mode only): a turn that produced an
	// answerable ask card is waiting for the user's answer. The workflow engine
	// maps it to waiting_input instead of treating the turn as a completion.
	// A card written by a sub-agent is not the main answer asking the user.
	if e.cfg.Mode == ModeInteractive {
		for i := range blocks {
			b := &blocks[i]
			if b.ParentToolCallID == "" && b.Type == "card" && b.Name == "ask" { //nolint:goconst // card type name, not a config constant
				e.asked = true
				break
			}
		}
	}

	// Common block post-processing (idempotent, cheap)
	blocks = ai.RemoveRejectedToolBlocks(blocks)
	blocks = ai.MergeConsecutiveThinkingBlocks(blocks)
	// Merge first (it drops empty-text blocks), then close everything that
	// survives: a turn ending on reasoning never receives thinking_done, so its
	// last block would otherwise persist as done=false and render as a spinner.
	blocks = ai.MarkAllThinkingDone(blocks)
	// Same for tools: a cancelled turn / crashed agent / steer split never
	// delivers the tool_result of a call that was still in flight, and an open
	// block here makes the transcript (which renders a settled row as done) and
	// the detail drawer (which reads chat_tool_calls) disagree forever.
	ai.CloseUnfinishedTools(blocks)

	return blocks
}

// persistToolCalls writes every tool block of the finalized row to
// chat_tool_calls. Must be called after every postProcessBlocks call that
// writes blocks to the DB (Finalize and the steer split's "before" half).
//
// It re-writes blocks the streaming flush already wrote on purpose: that flush
// ran while the tools were still RUNNING, so a tool that never finished kept
// done=false in the table even though the row is now settled — and the detail
// drawer, the only reader of that table, would spin forever on it. The same
// pass persists the blocks that only exist after conversion
// (ConvertCardBlocks mints card-N-M blocks the event loop never saw).
func (e *SessionExecutor) persistToolCalls(blocks []model.ContentBlock) {
	if e.cfg.StreamingMessageID <= 0 || e.persistSID() == "" {
		return
	}
	for i := range blocks {
		b := &blocks[i]
		if b.Type != "tool_use" || b.ID == "" {
			continue
		}
		inputJSON, _ := json.Marshal(b.Input)
		if err := UpsertToolCall(
			e.cfg.StreamingMessageID, e.persistSID(),
			b.ID, b.Name, inputJSON,
			b.Output, b.Status, b.Summary, b.Done, b.DurationMs,
		); err != nil {
			slog.Warn("upsert terminal tool call failed",
				slog.String("toolID", b.ID),
				slog.String("err", err.Error()))
		}
	}
}

// buildResult constructs the final RunResult from the executor's accumulated state.
func (e *SessionExecutor) buildResult(receivedTerminal bool, wallStart time.Time) RunResult {
	// The turn is over: whatever burst is still open ends NOW (the last delta
	// can arrive many seconds after the model stopped talking if the producer
	// flushes late). Idempotent with the tool-event path.
	e.closeGenerationSpan(time.Now())

	e.mu.Lock()
	defer e.mu.Unlock()
	wallMs := int(time.Since(wallStart).Milliseconds())

	// Apply finalize post-processing on blocks
	blocks := e.postProcessBlocks(e.blocks, true)

	// Inject WallMs into metadata
	if e.responseMetadata == nil {
		e.responseMetadata = &ai.Metadata{}
	}
	e.responseMetadata.WallMs = wallMs
	// GenMs is the denominator for output speed; Finalize turns it into
	// TokensPerSecond once late usage frames have been drained.
	e.responseMetadata.GenMs = int(e.genMs)
	if extID := store.GetExternalSessionID(e.cfg.SessionID); extID != "" {
		e.responseMetadata.SessionID = extID
	}

	// Determine cancel reason (interactive mode only)
	cancelReason := ""
	if e.cfg.Mode == ModeInteractive {
		cancelReason = GetAndClearCancelReason(e.cfg.SessionID)
		// A group MEMBER turn: the interrupt is recorded on the GROUP session
		// (the endpoint interrupts by group id), but this executor's own slot is
		// keyed by the MEMBER row — so it reads empty and would fall through to
		// the generic ctx-cancel branch, stamping a deliberately-cut-short
		// member speech as "cancelled" (i.e. "the user abandoned the reply",
		// the opposite of interrupt). Fall back to the timeline (group) slot.
		//
		// Only "interrupt" is taken: a group-level "user" cancel must keep the
		// drain loop's own classification (it drops the queue), and the member
		// executor's job here is only to avoid the cancelled badge.
		//
		// READ WITHOUT CLEARING: RunGroupTurnDrain consumes the group slot AFTER
		// runLoop to translate the group-level reason for the drain loop. If this
		// read cleared it, that translation would see "" and the drain loop would
		// drop the queue instead of running the next message.
		if cancelReason == "" && e.cfg.TimelineSessionID != "" {
			if groupReason := GetCancelReason(e.cfg.TimelineSessionID); groupReason == cancelReasonInterrupt {
				cancelReason = groupReason
			}
		}
	}

	// Determine if empty
	empty := len(blocks) == 0 && receivedTerminal && cancelReason == ""

	return RunResult{
		ReceivedTerminal: receivedTerminal,
		CancelReason:     cancelReason,
		Empty:            empty,
		Asked:            e.asked,
		Blocks:           blocks,
		Metadata:         e.responseMetadata,
		WallMs:           wallMs,
	}
}

// addMetadataUsage folds one incremental metadata frame into the turn's
// accounting.
//
// Token counters SUM: a backend that reports each model round separately (the
// in-process agent does) would otherwise leave only the last round's numbers.
// Every other field is filled in only when still empty — that is what
// MergeMetadata is for — so a later frame can add usage without erasing the
// model, transport or stop reason an earlier one already set. The caller holds
// e.mu.
func (e *SessionExecutor) addMetadataUsage(dst, src *ai.Metadata) {
	dst.InputTokens += src.InputTokens
	dst.OutputTokens += src.OutputTokens
	ai.MergeMetadata(dst, src)
}

// captureExternalSessionID persists the external session ID if not already set.
func (e *SessionExecutor) captureExternalSessionID(externalID string) {
	if externalID == "" {
		return
	}
	existingExtID := store.GetExternalSessionID(e.cfg.SessionID)
	if existingExtID == "" {
		if err := UpdateExternalSessionID(e.cfg.SessionID, externalID); err != nil {
			slog.Error("failed to save external session ID",
				slog.String("session", e.cfg.SessionID),
				slog.String("external_id", externalID),
				slog.String("err", err.Error()))
		}
	}
}

// trackGenerationSpan records whether the model is currently producing output.
//
// A span opens on the first content/thinking delta. Several spans add up. The
// alternative denominator (wall time) charges tool execution to the model and
// makes a fast model look slow.
//
// One rule decides every boundary: a span covers exactly the stretches whose
// tokens count toward OutputTokens, and nothing else.
//
//   - tool_use must NOT close a span. A tool_use event with done=true means the
//     model has finished writing the call and the tool is only now starting
//     (see trackToolDuration), so the time spent generating the tool's
//     ARGUMENTS sits BEFORE that event and those tokens are already in
//     OutputTokens. Closing there dropped that stretch out of the denominator
//     while leaving its tokens in the numerator, which reported absurd speeds on
//     long agentic turns (one 151-step turn read 260 tok/s: 150 model calls'
//     worth of "writing a tool call" divided by a few seconds of prose).
//   - the tool's own run must not be in it either. Two boundaries close the
//     span, whichever arrives first: tool_result, and the first delta after the
//     call (some backends never emit tool_result, so that delta is the only
//     evidence the tool finished). Both close at the tool's START time, not
//     "now" — the stretch between the call announcement and its result belongs
//     to the tool, and charging it here would let tool execution back in.
//
// `now` is passed in rather than read here so tests can feed synthetic times.
// Only the event-loop goroutine calls this.
func (e *SessionExecutor) trackGenerationSpan(event ai.StreamEvent, now time.Time) {
	switch event.Type {
	case contentKeyContent, blockTypeThinking:
		if event.Content == "" {
			return
		}
		// Resumed after a tool call: the stretch since the call belonged to the
		// tool, so close the open burst at the call's start before opening a
		// fresh one below.
		if e.toolPending {
			e.toolPending = false
			e.closeGenerationSpan(e.toolStartAt)
		}
		if e.genSpanStart.IsZero() {
			e.genSpanStart = now
		}
	case eventTypeToolUse:
		if event.Tool != nil {
			e.toolPending = true
			e.toolStartAt = now
		}
	case eventTypeToolResult:
		if e.toolPending {
			e.toolPending = false
			e.closeGenerationSpan(e.toolStartAt)
		}
	}
}

// closeGenerationSpan ends the open burst, if any, and adds it to genMs.
// Idempotent: the tool path, buildResult and the abandoned-turn path all call
// it.
func (e *SessionExecutor) closeGenerationSpan(now time.Time) {
	if e.genSpanStart.IsZero() {
		return
	}
	if d := now.Sub(e.genSpanStart); d > 0 {
		e.genMs += d.Milliseconds()
	}
	e.genSpanStart = time.Time{}
}

// resetGenerationSpans drops everything measured so far. Used when the text
// being discarded is not the text the user will see: a failed prompt about to
// be retried (content_reset) and the "before" half of a mid-turn split.
func (e *SessionExecutor) resetGenerationSpans() {
	e.genMs = 0
	e.genSpanStart = time.Time{}
	e.toolPending = false
	e.toolStartAt = time.Time{}
}

// trackToolDuration records tool start times and injects the computed wall-clock
// duration into completion events. The duration is cumulative from the first
// tool_use event for a tool ID:
//   - tool_use done=false: marks the start.
//   - tool_use done=true: input streaming is complete and the tool begins
//     executing — an interim (cumulative) duration is injected so backends
//     that never emit tool_result still get a value. The start is kept.
//   - tool_result: the tool actually finished — the final duration is injected
//     and the start is released.
//
// The duration propagates to the WS payload, the accumulated block, and the
// chat_tool_calls upsert. If no start was recorded (e.g. the first event is
// already done), duration stays 0 (unknown).
func (e *SessionExecutor) trackToolDuration(event *ai.StreamEvent) {
	if event.Tool == nil || event.Tool.ID == "" {
		return
	}
	if event.Type == eventTypeToolResult {
		if start, ok := e.toolStarts[event.Tool.ID]; ok {
			event.Tool.DurationMs = int(time.Since(start).Milliseconds())
			delete(e.toolStarts, event.Tool.ID)
		}
		return
	}
	if event.Tool.Done {
		if start, ok := e.toolStarts[event.Tool.ID]; ok {
			event.Tool.DurationMs = int(time.Since(start).Milliseconds())
		}
		return
	}
	if _, ok := e.toolStarts[event.Tool.ID]; !ok {
		e.toolStarts[event.Tool.ID] = time.Now()
	}
}

// upsertToolCallToDB persists tool call data to the chat_tool_calls table.
// Only runs for tool_use and tool_result events when StreamingMessageID is set.
// This legacy per-event path is kept for callers that need immediate
// persistence (drainRemainingEvents). The event-loop path defers upserts to
// the batched flush (flushPendingToolCalls) instead.
func (e *SessionExecutor) upsertToolCallToDB(event ai.StreamEvent) {
	if event.Tool == nil || e.cfg.StreamingMessageID == 0 || e.persistSID() == "" {
		return
	}
	// Find the matching block in accumulated blocks
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := len(e.blocks) - 1; i >= 0; i-- {
		if e.blocks[i].Type == eventTypeToolUse && e.blocks[i].ID == event.Tool.ID {
			block := &e.blocks[i]
			inputJSON, _ := json.Marshal(block.Input)
			if err := UpsertToolCall(
				e.cfg.StreamingMessageID, e.persistSID(),
				block.ID, block.Name, inputJSON,
				block.Output, block.Status, block.Summary, block.Done, block.DurationMs,
			); err != nil {
				slog.Warn("upsert tool call failed",
					slog.String("toolID", block.ID),
					slog.String("err", err.Error()))
			}
			return
		}
	}
}

// findToolBlock returns a pointer to the accumulated block for the given tool
// ID, or nil. The caller must hold e.mu. Used by the batched tool-call flush to
// read the latest block state at flush time (pendingToolCalls stores IDs, so
// this re-scan is robust to append reallocations).
func (e *SessionExecutor) findToolBlock(toolID string) *model.ContentBlock {
	for i := len(e.blocks) - 1; i >= 0; i-- {
		if e.blocks[i].Type == eventTypeToolUse && e.blocks[i].ID == toolID {
			return &e.blocks[i]
		}
	}
	return nil
}

// persistContextStateToPending extracts a context_state patch from a stream
// event and queues it for the next batched flush. Mirrors
// PersistContextStateFromEvent but defers the DB write.
func (e *SessionExecutor) persistContextStateToPending(event ai.StreamEvent) {
	patches := buildContextStatePatch(event)
	if len(patches) == 0 {
		return
	}
	e.mu.Lock()
	for k, v := range patches {
		e.pendingContextPatches[k] = v
	}
	e.mu.Unlock()
}

// flushPendingToolCalls upserts every queued tool-call row in one pass and
// clears the queue. Runs inside the flush window (under e.mu).
func (e *SessionExecutor) flushPendingToolCalls() {
	if e.cfg.StreamingMessageID == 0 || e.persistSID() == "" || len(e.pendingToolCalls) == 0 {
		return
	}
	for toolID := range e.pendingToolCalls {
		block := e.findToolBlock(toolID)
		if block == nil {
			continue
		}
		inputJSON, _ := json.Marshal(block.Input)
		if err := UpsertToolCall(
			e.cfg.StreamingMessageID, e.timelineSID(),
			block.ID, block.Name, inputJSON,
			block.Output, block.Status, block.Summary, block.Done, block.DurationMs,
		); err != nil {
			slog.Warn("flush tool call failed",
				slog.String("toolID", block.ID),
				slog.String("err", err.Error()))
		}
	}
	e.pendingToolCalls = make(map[string]struct{})
}

// flushPendingContextState applies every queued context_state patch in one
// atomic UPDATE and clears the queue. Runs inside the flush window.
func (e *SessionExecutor) flushPendingContextState() {
	if len(e.pendingContextPatches) == 0 {
		return
	}
	patchContextStateMerge(e.cfg.SessionID, e.pendingContextPatches, true)
	e.pendingContextPatches = make(map[string]string)
}

// flushPendingThinking persists the thinking-block text that grew since the
// last flush window into chat_thinking as incremental seq chunks, so a hard
// crash loses at most the thinking that grew since the last flush instead of
// the whole block. The chat_history.content row never carries thinking full
// text — the text lives here in chat_thinking, exactly like tool calls live in
// chat_tool_calls. DONE blocks are referenced from the content row by a slim
// think_id marker (see flushStreamingLocked) for mid-stream refresh recovery.
//
// Incremental semantics: each thinking block tracks (nextSeq, flushedBytes) in
// e.thinkingFlushed. Each flush appends only b.Text[flushedBytes:] as the next
// seq chunk and advances the cursor on success. A long running block (tens of
// KB) is therefore never rewritten in full every 500ms — each flush writes only
// the delta since the previous window. Failure does not advance the cursor, so
// the next flush retries the same seq idempotently (AppendThinkingSegment is
// ON CONFLICT upsert).
//
// ThinkID stability: a thinking block gets a stable ID on first flush and
// reuses it on every subsequent flush, so the same (message_id, think_id)
// always refers to the latest text. Finalize reuses these IDs via
// slimThinkingInContent (blocks that already carry think_id are not
// regenerated), so no orphan rows and no duplicates.
func (e *SessionExecutor) flushPendingThinking() {
	// No DB initialized (e.g. a bare executor in an isolated unit test) — there
	// is nothing to persist to. Existing callers are all behind the same guard
	// in flushStreamingLocked, but the thinking_done path calls this directly, so
	// the check must live here too or that path panics on a DB-less executor.
	if !store.DBReady() {
		return
	}
	if e.cfg.StreamingMessageID == 0 || e.timelineSID() == "" {
		return
	}
	// Once the graceful-shutdown forced flush has run, persistThinkingToDB (in
	// flushStreamingLocked) owns thinking persistence entirely: it deletes all
	// chunks and rewrites the full text as a single seq=0 row on every flush.
	// Incremental appends here would be deleted moments later by that rewrite —
	// skip them so force mode stays full-rewrite and normal mode stays
	// incremental.
	if e.forceIncludeThinking {
		return
	}
	for i := range e.blocks {
		b := &e.blocks[i]
		if b.Type != blockTypeThinking {
			continue
		}
		// Stable ID: generate on first appearance, reuse afterwards.
		if b.ThinkID == "" {
			b.ThinkID = generateThinkingID()
		}
		if b.Text == "" {
			continue
		}
		st := e.thinkingFlushed[b.ThinkID]
		if st == nil {
			st = &thinkingFlushState{}
			e.thinkingFlushed[b.ThinkID] = st
		}
		// Nothing grew since the last flush (or content_reset shrank the block
		// past the cursor — defensive; content_reset clears the map anyway).
		if len(b.Text) <= st.flushedBytes {
			continue
		}
		delta := b.Text[st.flushedBytes:]
		if err := AppendThinkingSegment(e.cfg.StreamingMessageID, e.persistSID(), b.ThinkID, st.nextSeq, delta); err != nil {
			slog.Warn("flush thinking delta failed",
				slog.String("thinkID", b.ThinkID),
				slog.Int("seq", st.nextSeq),
				slog.String("err", err.Error()))
			continue // do not advance — retry same seq next window
		}
		st.flushedBytes = len(b.Text)
		st.nextSeq++
	}
}

// thinkingPersisted reports whether at least one seq chunk for thinkID was
// successfully appended to chat_thinking (flushedBytes > 0). flushPendingThinking
// creates the state entry before the first append attempt, so flushedBytes — not
// entry existence — is the success signal (an AppendThinkingSegment failure
// leaves it 0). Used by flushStreamingLocked to decide whether a done thinking
// block is safe to reference with a slim content marker (no row to lazy-load
// means the marker would 404 on expand).
func (e *SessionExecutor) thinkingPersisted(thinkID string) bool {
	st := e.thinkingFlushed[thinkID]
	return st != nil && st.flushedBytes > 0
}

// flushStreamingMessage persists the current accumulated blocks to the database,
// along with queued tool-call upserts, context-state patches, and the full
// thinking text.
//
// The content row never carries thinking full text — the full thinking text is
// written separately to chat_thinking by flushPendingThinking (stable think_id
// upsert) on the same flush window, so a hard crash loses at most the thinking
// that grew since the last flush. DONE thinking blocks additionally get a slim
// {think_id, done:true} marker in the content row (see flushStreamingLocked) so
// a page refresh mid-stream can recover the completed reasoning via lazy-load.
// Finalization (persistThinkingToDB) produces the final slim markers in the
// completed message's content.
//
// Batched writes (tool-call upserts + context-state patches + thinking text)
// are flushed every interval regardless of content changes so a burst of
// tool/usage events that did not alter the content JSON still reaches the DB
// promptly. The streaming row itself is only rewritten when the marshaled
// content actually changed.
// splitAtSteerBoundary finalizes the assistant reply accumulated so far and
// opens a new streaming message for the content that follows a mid-turn
// injection. It is the executor half of the "split at the insertion point"
// feature; the ACP layer detects the boundary (see mapACPSessionUpdate's
// UserMessageChunk branch) and the backend policy registers the echo it expects.
//
// Why split at all: without it the injected question is persisted with a higher
// DB id than the streaming assistant row, so it renders BELOW a reply that is
// still being generated — the user sees their message with nothing after it.
// Splitting makes the DB id order match the conversational order:
//
//	Q1(1) → assistant·before(2) → Q2 injected(3) → assistant·after(4)
//
// which needs no UI special-casing: the plain id sort is already correct.
//
// Failure is non-fatal by design. A split is a presentation improvement; if the
// "before" row cannot be finalized or the "after" row cannot be created, we log
// and keep accumulating into the ORIGINAL streaming row, degrading to the
// previous single-message behavior rather than losing content.
func (e *SessionExecutor) splitAtSteerBoundary(event ai.StreamEvent) {
	if event.SteerBoundary == nil {
		return
	}
	queueID := event.SteerBoundary.ClientUserMessageID

	// No DB (bare executor in a unit test): nothing to split, but the event must
	// still not reach the generic path (it would be accumulated as a block).
	if !store.DBReady() {
		return
	}

	if !e.splitAtSteerBoundaryLocked(queueID) {
		return
	}

	// The user injected this message from THIS session's own UI, so they are
	// provably looking at it — a stronger signal than the cancel path's, which
	// only assumes presence. Finalizing the "before" half just stamped its
	// completed_at, moving that row's timestamp past last_read_at and flipping
	// the session the user is staring at back to unread. Re-anchor last_read_at
	// now that the stamp exists.
	//
	// MAX(CURRENT_TIMESTAMP, newest completed_at) inside UpdateLastRead makes
	// this robust to the same-second race: the anchor can never land before the
	// row it must cover. Called after the lock is released — the split holds
	// e.mu across its DB writes, and this adds another write plus a WS
	// broadcast that have no reason to run under it.
	//
	// The AFTER half is finalized much later (at the end of the turn), so its
	// completed_at is necessarily newer than this anchor. Remember the split so
	// Finalize re-anchors again once that stamp exists — otherwise the session
	// flips back to unread a few seconds later, which is the same bug one row
	// further along.
	e.steerSplit = true
	UpdateLastRead(e.cfg.SessionID)
}

// splitAtSteerBoundaryLocked performs the split and reports whether the
// "before" half was finalized (i.e. whether its completed_at was stamped, and
// therefore whether the caller must re-anchor last_read_at). Caller must NOT
// hold e.mu.
func (e *SessionExecutor) splitAtSteerBoundaryLocked(queueID string) bool {
	// Serialize against the accumulator and the flush ticker. The split replaces
	// e.blocks and the streaming-row identity, so it must not interleave with a
	// concurrent flush.
	e.mu.Lock()
	defer e.mu.Unlock()

	// Flush batched side-writes for the "before" half first, so tool-call rows
	// and thinking text produced before the injection belong to it.
	e.flushPendingToolCalls()
	e.flushPendingContextState()
	e.flushPendingThinking()

	// Finalize the "before" half: write its content and clear streaming=1. The
	// row keeps its id (lower than the injected question's), which is exactly the
	// ordering we want.
	beforeContent := e.buildSplitContentLocked()
	beforeID := e.cfg.StreamingMessageID
	if _, err := FinalizeStreamingMessageByID(e.persistSID(), beforeID, beforeContent); err != nil {
		slog.Error("session executor: failed to finalize assistant half at steer boundary; "+
			"continuing in the original row (no split)",
			slog.String("session", e.cfg.SessionID),
			slog.Int64("before_msg_id", beforeID),
			slog.String("err", err.Error()))
		// Nothing was finalized, so no completed_at was stamped and the session's
		// unread state is unchanged — the caller must not re-anchor.
		return false
	}

	// Open the "after" half: a fresh streaming assistant row. Its id is higher
	// than the injected question's (the question was materialized into
	// chat_history at injection time), so it lands directly below that question
	// with no anchor.
	afterID, err := CreateStreamingMessageWithAgent(e.cfg.ProjectPath, e.cfg.BackendName, e.persistSID(), e.cfg.SpeakerID)
	if err != nil {
		// The "before" half is already durable; the rest of the turn simply keeps
		// appending to it via UpdateStreamingMessage's "latest streaming row"
		// lookup... except there is now no streaming row, so the remaining content
		// would be lost. Re-open one to stay safe.
		slog.Error("session executor: failed to create assistant half at steer boundary; "+
			"reopening a row so remaining content is not lost",
			slog.String("session", e.cfg.SessionID),
			slog.String("err", err.Error()))
		if fallbackID, ferr := CreateStreamingMessageWithAgent(e.cfg.ProjectPath, e.cfg.BackendName, e.persistSID(), e.cfg.SpeakerID); ferr == nil {
			e.resetForSplitLocked(fallbackID)
		}
		// The "before" half IS finalized (its completed_at was stamped) even
		// though the split degraded — the unread flip must still be corrected.
		return true
	}

	slog.Info("session executor: split assistant reply at steer boundary",
		slog.String("session", e.cfg.SessionID),
		slog.Int64("before_msg_id", beforeID),
		slog.Int64("after_msg_id", afterID),
		slog.String("client_user_message_id", queueID))

	// Announce the split so every subscribed client (including one that opened
	// the session mid-turn) creates the second bubble immediately instead of
	// waiting for a reload.
	e.forwardEvent(ai.StreamEvent{
		Type:        "stream_split",
		StreamSplit: &ai.StreamSplitData{MessageID: afterID},
	})

	e.resetForSplitLocked(afterID)
	return true
}

// resetForSplitLocked re-points the executor at a newly created streaming row
// and clears all per-message accumulation, so the "after" half starts empty.
// Caller holds e.mu.
func (e *SessionExecutor) resetForSplitLocked(newMessageID int64) {
	e.cfg.StreamingMessageID = newMessageID
	e.refreshCardIDPrefix()
	e.blocks = nil
	e.responseMetadata = nil
	e.lastWrittenContent = ""
	e.lastFlush = time.Time{}
	e.toolStarts = make(map[string]time.Time)
	e.pendingToolCalls = make(map[string]struct{})
	e.pendingContextPatches = make(map[string]string)
	// Thinking is per-message (chat_thinking rows key off message_id); the
	// "before" half's thinking was already flushed above, so the "after" half
	// starts its own cursors.
	e.thinkingFlushed = make(map[string]*thinkingFlushState)
	// The "before" half is a separate message with no metadata of its own; the
	// generation time measured so far belongs to it, not to the half that is
	// about to start streaming.
	e.resetGenerationSpans()
}

// buildSplitContentLocked renders the accumulated blocks as the content JSON for
// the "before" half. Thinking text is split out into chat_thinking exactly like
// a normal finalize, so the completed half is indistinguishable from any other
// finalized assistant message. Caller holds e.mu.
func (e *SessionExecutor) buildSplitContentLocked() string {
	blocks := e.postProcessBlocks(e.blocks, true)
	// Mirror Finalize: ConvertCardBlocks creates card blocks that
	// the normal upsert path never saw, and CloseUnfinishedTools closed the tools
	// this half will never see a result for — persist the whole set against the
	// "before" row, or the completed half renders a question as plain text after
	// a reload and its unfinished tools keep spinning in the detail drawer.
	e.persistToolCalls(blocks)
	content, _ := e.buildContentJSON(blocks, RunResult{Blocks: blocks}, e.responseMetadata)
	return persistThinkingToDB(content, e.cfg.StreamingMessageID, e.persistSID())
}

// flushStreamingMessage writes the accumulated blocks to the database.
func (e *SessionExecutor) flushStreamingMessage() {
	// No DB initialized (e.g. a bare executor in an isolated unit test) — there
	// is nothing to persist to. Guarding here keeps the rate-limited streaming
	// flush safe on every non-terminal event without assuming a DB exists.
	if !store.DBReady() {
		return
	}
	e.flushStreamingLocked(false)
}

// flushStreamingLocked writes the accumulated blocks to the database.
// includeThinking controls how thinking blocks are persisted in the content
// row:
//   - false (rate-limited flushes): thinking full text is excluded from content;
//     the text is upserted to chat_thinking by flushPendingThinking. Every block
//     that reached chat_thinking gets a slim {think_id} marker at its natural
//     position: {done:true} once it finished, {in_progress:true} while it is
//     still streaming. The in_progress marker is what makes a session switch
//     lossless — see ContentBlock.InProgress.
//   - true (graceful-shutdown forced flush): the full thinking text is embedded
//     in content, then slimThinkingInContent extracts it into chat_thinking —
//     the one-shot durability point where the text may not have been flushed yet.
//
// The content is written as a non-slimmed JSON body; when includeThinking is
// true the thinking blocks are also recorded into chat_thinking keyed by
// message id + think_id (mirroring Finalize's persistThinkingToDB, which is a
// no-op when there is nothing to slim). Full finalization (streaming=0, RAG
// index, summarization) still happens in Finalize.
//
// The graceful-shutdown forced flush (includeThinking=true) always writes the
// streaming row: shutdown is a one-shot durability point and the cost of one
// re-marshal is irrelevant there. Rate-limited flushes skip the row write when
// nothing changed (marshaled content equals the last written value).
func (e *SessionExecutor) flushStreamingLocked(includeThinking bool) {
	// No DB initialized (e.g. a bare executor in an isolated unit test) — there
	// is nothing to persist to. Guarding here keeps the forced flush safe on the
	// graceful-shutdown path without assuming a DB exists.
	if !store.DBReady() {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	// Batched side-writes always run: tool-call upserts and context-state
	// patches are independent of the content row. Thinking full text is also
	// flushed here (stably ID'd upserts to chat_thinking), so a hard crash
	// loses only the thinking that grew since the last flush window.
	e.flushPendingToolCalls()
	e.flushPendingContextState()
	e.flushPendingThinking()

	// Once the graceful-shutdown flush runs, keep thinking in every subsequent
	// flush. Otherwise a flush(false) racing the process exit would overwrite
	// the just-persisted thinking with a thinking-less body while chat_thinking
	// already holds records the frontend would never lazy-load (missing
	// think_id), losing the thinking permanently.
	if includeThinking {
		e.forceIncludeThinking = true
	}

	serializedBlocks := make([]model.ContentBlock, 0, len(e.blocks))
	for _, b := range e.blocks {
		if b.Type == blockTypeThinking {
			// The full thinking text NEVER goes into the rate-limited content row
			// (it lives in chat_thinking via flushPendingThinking). What goes in
			// is a slim {think_id} marker, in one of two shapes:
			//
			//   done:true            — the block finished. Renders as a collapsed
			//                          chip; the /thinking lazy-load recovers the text.
			//   in_progress:true     — the block is STILL streaming. Renders as a
			//                          chip that lazy-loads the prefix so far and
			//                          keeps appending live deltas into the SAME
			//                          block.
			//
			// The in_progress marker is what makes a session switch lossless. An
			// in-progress block used to be omitted entirely, which cost two
			// user-visible symptoms from one cause: (1) the streaming row carried
			// no trace of the block, so rebuildFromDb on switch-back dropped the
			// already-streamed prefix; (2) the next delta, finding no block to
			// merge into, opened a second one — and a frontend-created block has
			// no `done`, so it rendered as a spinner forever. The earlier fix
			// (done-gating the marker) only addressed the opposite hazard — a
			// done:false marker rendering as an empty spinner — and left this
			// one, because the block was absent rather than mislabeled.
			//
			// Both shapes require a chat_thinking row to lazy-load; a marker with
			// nothing behind it would 404 on expand.
			if e.forceIncludeThinking {
				serializedBlocks = append(serializedBlocks, b)
			} else if b.ThinkID != "" && e.thinkingPersisted(b.ThinkID) {
				if b.Done {
					// ParentToolCallID must ride along so a reload keeps a
					// sub-agent's thinking grouped under its parent Agent card.
					serializedBlocks = append(serializedBlocks, model.ContentBlock{
						Type:             blockTypeThinking,
						ThinkID:          b.ThinkID,
						Done:             true,
						ParentToolCallID: b.ParentToolCallID,
					})
				} else {
					serializedBlocks = append(serializedBlocks, model.ContentBlock{
						Type:             blockTypeThinking,
						ThinkID:          b.ThinkID,
						InProgress:       true,
						ParentToolCallID: b.ParentToolCallID,
					})
				}
			}
			continue
		}
		serializedBlocks = append(serializedBlocks, b)
	}
	// Stored (slim) shape: the executor accumulates full blocks for the live
	// turn, but chat_history keeps tool input/output in chat_tool_calls. The
	// slim conversion is explicit (model.SlimBlocks) — ContentBlock marshals
	// itself in full, so nothing is dropped by accident.
	contentMap := map[string]any{contentKeyBlocks: model.SlimBlocks(serializedBlocks)}
	if e.responseMetadata != nil {
		contentMap[contentKeyMetadata] = e.responseMetadata
	}
	blocksJSON, _ := json.Marshal(contentMap)
	content := string(blocksJSON)

	// Rate-limited flush with no content change: skip the full-row UPDATE. The
	// content comparison uses the marshaled JSON so any direct mutation of
	// e.blocks (including from tests) is picked up. The forced shutdown flush
	// always writes the streaming row.
	if !includeThinking && content == e.lastWrittenContent {
		return
	}
	if err := UpdateStreamingMessageByID(e.persistSID(), e.cfg.StreamingMessageID, content); err != nil {
		slog.Error("failed to update streaming message",
			slog.String("session", e.cfg.SessionID),
			slog.String("err", err.Error()))
		return
	}
	e.lastWrittenContent = content
	if e.forceIncludeThinking {
		// Persist thinking blocks into chat_thinking and slim the persisted
		// content (remove thinking text, keep think_id) — identical to what
		// Finalize does, so the streaming row and chat_thinking stay consistent
		// across a restart. Finalize is idempotent over this.
		if slimContent := persistThinkingToDB(content, e.cfg.StreamingMessageID, e.persistSID()); slimContent != content {
			_ = UpdateStreamingMessageByID(e.persistSID(), e.cfg.StreamingMessageID, slimContent)
		}
		// flushPendingThinking is guarded off while forceIncludeThinking is set
		// (persistThinkingToDB above fully owns thinking persistence in force
		// mode), so no cursor realignment is needed here.
	}
}

// injectSessionMetadata populates mode, thinking effort, transport, and model
// into the response metadata from session-level state.
func (e *SessionExecutor) injectSessionMetadata(meta *ai.Metadata) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	// Metadata may be absent: a backend that reports none leaves responseMetadata
	// nil, and every field below is a plain assignment into it. Callers therefore
	// must not be required to synthesize an empty struct, and this function is a
	// no-op without one.
	if meta == nil {
		return
	}
	if s := ai.GetACPConnManager().GetCachedStateByClawbenchSID(e.cfg.SessionID); s.Mode != nil || s.Effort != nil {
		if s.Mode != nil && s.Mode.CurrentModeID != "" {
			meta.Mode = s.Mode.CurrentModeID
		}
		if s.Effort != nil && s.Effort.CurrentID != "" {
			meta.ThinkingEffort = s.Effort.CurrentID
		}
	}
	// The built-in agent has no ACP connection, so the cache above is always
	// empty for it and both rows stayed blank in the message detail modal. The
	// turn's own request already carries the mode and effort it actually ran
	// with (BuildChatRequest resolved pick > session > agent default), so that
	// is the truthful source — it describes what this turn did rather than what
	// the session happens to have stored now.
	//
	// Filled only when still empty: an ACP agent can change its own mode during
	// a turn (a tool that leaves plan mode), and its reported value is newer
	// than the one the request carried.
	if meta.Mode == "" && e.cfg.ChatRequest.Mode != "" {
		meta.Mode = e.cfg.ChatRequest.Mode
	}
	if meta.ThinkingEffort == "" && e.cfg.ChatRequest.ThinkingEffort != "" {
		meta.ThinkingEffort = e.cfg.ChatRequest.ThinkingEffort
	}
	// One more source for the built-in agent: the scheduled-task path builds its
	// own request and carries no mode at all, so it would still read blank. A
	// built-in turn narrows the grant with exactly this value (ToolPolicy.ForMode,
	// with the agent's default standing in for "unspecified"), so naming it
	// describes what the turn really ran with. ACP agents are deliberately left
	// alone here — their mode comes from the connection, and guessing the
	// agent's preferred mode would claim something the turn never applied.
	if meta.Mode == "" {
		if agent := model.GetAgent(e.cfg.AgentID); agent != nil && agent.BuiltinBackend {
			meta.Mode = agent.EffectiveModeID()
		}
	}
	meta.Transport = ""
	if agent := model.GetAgent(e.cfg.AgentID); agent != nil {
		meta.Transport = agent.DeriveTransport()
	}

	if sessionModel := GetSessionModel(e.cfg.SessionID); sessionModel != "" {
		meta.Model = sessionModel
	}

	if extID := store.GetExternalSessionID(e.cfg.SessionID); extID != "" {
		meta.SessionID = extID
	}
}

// buildContentJSON serializes blocks and metadata into the DB content format,
// handling empty-response warnings and cancellation markers.
//
// The returned content is the PERSISTED shape (model.SlimBlocks: tool input and
// output live in chat_tool_calls); the returned blocks stay complete, because
// the caller hands them to the WS terminal path / result. The two are different
// on purpose — the slim conversion is spelled out here instead of hiding in a
// MarshalJSON, so neither side can be changed by accident.
func (e *SessionExecutor) buildContentJSON(blocks []model.ContentBlock, result RunResult, meta *ai.Metadata) (string, []model.ContentBlock) {
	// Interrupt: the user redirected the turn ("interrupt and send"), they did
	// not abandon it. Persist whatever was produced WITHOUT the cancelled badge —
	// stamping "cancelled" would tell the user their reply was thrown away when
	// in fact it was cut short on purpose and the next message is already
	// running. The queue survives (see drainHandleTerminal).
	if result.CancelReason == cancelReasonInterrupt {
		// An interrupt that produced nothing must still say something: an empty
		// blocks array renders as a blank bubble with no explanation. Report it
		// as an empty result (not a cancellation — the user asked to move on).
		if len(blocks) == 0 {
			blocks = append(blocks, model.ContentBlock{
				Type:   blockTypeWarning,
				Text:   "AI returned no content",
				Reason: ai.ReasonEmpty,
			})
		}
		contentMap := map[string]any{contentKeyBlocks: model.SlimBlocks(blocks), contentKeyMetadata: meta}
		blocksJSON, _ := json.Marshal(contentMap)
		return string(blocksJSON), blocks
	}

	// User-initiated cancel: just mark cancelled, never add a warning block.
	// The frontend renders a clean "cancelled" badge — no alarming warning needed.
	if result.CancelReason == cancelReasonUser {
		contentMap := map[string]any{contentKeyBlocks: model.SlimBlocks(blocks), contentKeyMetadata: meta, statusCancelled: true}
		blocksJSON, _ := json.Marshal(contentMap)
		return string(blocksJSON), blocks
	}

	// "Stop this member" (group chat): only this speaker was cut short, the round
	// continues with the others. Persist what was said WITHOUT the cancelled
	// badge — the user stopped one voice, not the discussion — and stamp
	// `stopped` so the bubble says "已停止发言" instead of "已取消".
	if result.CancelReason == cancelReasonMemberStop {
		contentMap := map[string]any{contentKeyBlocks: model.SlimBlocks(blocks), contentKeyMetadata: meta, contentKeyStopped: true}
		blocksJSON, _ := json.Marshal(contentMap)
		return string(blocksJSON), blocks
	}

	// Graceful-shutdown/restart interrupt with partial content: append a restart
	// warning block so the frontend renders the interrupted banner ("继续"
	// button) on reload — mirrors the startup orphan-cleanup behavior.
	if result.CancelReason == cancelReasonRestart {
		blocks = append(blocks, model.ContentBlock{
			Type:   blockTypeWarning,
			Text:   "Server restarted, AI response interrupted",
			Reason: ai.ReasonRestart,
		})
		contentMap := map[string]any{contentKeyBlocks: model.SlimBlocks(blocks), contentKeyMetadata: meta, statusCancelled: true}
		blocksJSON, _ := json.Marshal(contentMap)
		return string(blocksJSON), blocks
	}

	if len(blocks) == 0 {
		var errMsg string
		var reason string
		switch {
		case e.ctx.Err() == context.Canceled:
			errMsg, reason = "AI response cancelled", ai.ReasonContextCancel
		case e.ctx.Err() == context.DeadlineExceeded:
			errMsg, reason = "AI response timed out (30 min)", ai.ReasonTimeout
		default:
			errMsg, reason = "AI returned no content", ai.ReasonEmpty
		}
		blocks = append(blocks, model.ContentBlock{Type: blockTypeWarning, Text: errMsg, Reason: reason})
		contentMap := map[string]any{contentKeyBlocks: model.SlimBlocks(blocks), contentKeyMetadata: meta}
		if e.ctx.Err() == context.Canceled {
			contentMap[statusCancelled] = true
		}
		blocksJSON, _ := json.Marshal(contentMap)
		return string(blocksJSON), blocks
	}

	contentMap := map[string]any{contentKeyBlocks: model.SlimBlocks(blocks), "metadata": meta}
	if e.ctx.Err() == context.Canceled {
		contentMap["cancelled"] = true
	} else if e.ctx.Err() == context.DeadlineExceeded {
		blocks = append(blocks, model.ContentBlock{Type: blockTypeWarning, Text: "AI response timed out (30 min)", Reason: ai.ReasonTimeout})
	} else if e.terminalReason != "" {
		// The turn ended without being cancelled and without the backend saying
		// it finished. A watchdog stall closed it because the agent stopped
		// producing anything; an agent-stopped background reply says so instead.
		// ReasonStalled is in retryableWarningReasons so the user gets a
		// "continue" instead of a reply that appears to just stop mid-sentence.
		text := "AI stopped making progress, reply may be incomplete"
		if e.terminalReason == ai.ReasonBackgroundStopped {
			text = "AI stopped this background reply, it may be incomplete"
		}
		blocks = append(blocks, model.ContentBlock{
			Type:   blockTypeWarning,
			Text:   text,
			Reason: e.terminalReason,
		})
	}
	contentMap[contentKeyBlocks] = model.SlimBlocks(blocks)
	blocksJSON, _ := json.Marshal(contentMap)
	return string(blocksJSON), blocks
}

// drainRemainingEvents reads all remaining events from the channel until it is
// closed. It processes tool_use/tool_result events that arrive after the main
// event loop exited (e.g., debouncer flushAll on cancel), persisting them via
// AccumulateBlock + upsertToolCallToDB.
//
// It also processes session_capture and metadata events to persist the external
// session ID, even when the stream was cancelled before the main loop processed
// these events. This prevents resume failures on subsequent prompts.
//
// A drained metadata event is MERGED into the executor's own metadata rather
// than dropped or substituted. It can be the turn's only usage record: ACP
// emits a metadata event for a cancelled prompt after the executor's event loop
// has already exited on ctx.Done (see ACPConn.emitCancelledTurnUsage), and the
// drain is the only place it is ever read. Merging (not replacing) preserves
// the WallMs and session-level model/transport that buildResult already wrote,
// and filling only empty fields keeps the loop's own richer values — a drained
// event must never pull a recorded figure back down to zero.
//
// Draining until close (rather than a one-shot non-blocking scan) guarantees
// the producer's channel sends never block forever on a full buffer, so the
// producer goroutine can always exit and close the channel.
func (e *SessionExecutor) drainRemainingEvents(eventCh <-chan ai.StreamEvent) {
	if eventCh == nil {
		return
	}
	for event := range eventCh {
		switch event.Type {
		case eventTypeToolUse, eventTypeToolResult:
			e.trackToolDuration(&event)
			// e.blocks is only touched by this executor's goroutines; a
			// concurrent FlushStreamingNow read is safe via e.mu.
			e.mu.Lock()
			ai.AccumulateBlock(&e.blocks, event)
			e.mu.Unlock()
			e.upsertToolCallToDB(event)
		case "session_capture":
			if event.Content != "" {
				e.captureExternalSessionID(event.Content)
			}
		case contentKeyMetadata:
			if event.Meta == nil {
				continue
			}
			e.mu.Lock()
			if e.responseMetadata == nil {
				e.responseMetadata = &ai.Metadata{}
			}
			e.addMetadataUsage(e.responseMetadata, event.Meta)
			e.mu.Unlock()
			if event.Meta.SessionID != "" {
				e.captureExternalSessionID(event.Meta.SessionID)
			}
		}
	}
}

// drainAndPersistCancelledMetadata drains the channel to close and saves the
// turn's metadata, for the cancel path that never reaches Finalize.
//
// The abandoned-turn path (scheduler cancel / crash) has no RunResult to
// finalize, so it used to just discard whatever was still in the channel. That
// dropped the usage record a cancelled ACP prompt emits after the event loop
// exits — every cancelled scheduled task ended up with an all-zero metadata
// row even though the agent had billed for the calls it completed.
//
// The drain itself is not optional and must run to CLOSE (not a one-shot scan):
// parser sends are not context-aware, so a producer filling the channel with no
// consumer would block forever and leak the goroutine along with the agent
// process.
func (e *SessionExecutor) drainAndPersistCancelledMetadata(eventCh <-chan ai.StreamEvent) {
	if eventCh == nil {
		return
	}
	e.drainRemainingEvents(eventCh)
	e.mu.Lock()
	meta := e.responseMetadata
	msgID := e.cfg.StreamingMessageID
	wallStart := e.wallStart
	e.mu.Unlock()
	if meta == nil || msgID <= 0 {
		return
	}
	// buildResult never ran on this path, so nothing has stamped the runtime.
	// Without it a cancelled turn — which can have run for minutes — records
	// wall_ms = 0 and silently disappears from the runtime statistics.
	if meta.WallMs == 0 && wallStart > 0 {
		meta.WallMs = int(time.Now().UnixMilli() - wallStart)
	}
	// Same generation accounting as the normal Finalize path: this turn never
	// reaches buildResult in every case, so close the span here and derive the
	// speed for the message + the session row.
	e.closeGenerationSpan(time.Now())
	meta.GenMs = int(e.genMs)
	if rate, ok := ai.DeriveTokensPerSecond(meta.OutputTokens, meta.GenMs); ok {
		meta.TokensPerSecond = rate
	}
	PersistSessionTokenRate(e.cfg.SessionID, meta)
	// Same session-level fields the normal path stamps (mode, effort, transport,
	// model). Without them a cancelled turn's message detail modal showed those
	// rows blank while the identical turn that finished showed them.
	e.injectSessionMetadata(meta)
	if err := SaveMetadata(msgID, meta); err != nil {
		slog.Warn("failed to save cancelled turn metadata",
			slog.Int64("msg_id", msgID), slog.String("err", err.Error()))
	}
}

// Finalize persists the RunResult to the database: builds the content JSON,
// finalizes the streaming message, saves metadata, and drains remaining events.
// Returns the finalized RunResult with DB message ID.
//
// This replaces the old finalizeStreamRun function from handler/chat.go.
// The caller is still responsible for WS terminal events and drain loop logic.
func (e *SessionExecutor) Finalize(result RunResult, eventCh <-chan ai.StreamEvent) RunResult {
	ft := newFinalizeTimer(e.timelineSID())

	// Drain remaining events first (tool calls flushed by debouncer after the
	// main event loop exited on cancel). This updates e.blocks so that
	// buildContentJSON includes the latest tool call data.
	//
	// NOTE: not holding e.mu here — drainRemainingEvents blocks until the
	// producer closes the channel, and it takes e.mu itself around the
	// AccumulateBlock calls. Holding e.mu across the blocking drain would
	// deadlock against a producer goroutine that tries to take e.mu.
	// This phase is the one that can block on a spawned child holding stdout
	// open (see CLIBackend's streamDrainGrace / cmd.WaitDelay), so it is timed
	// separately from the DB work below.
	doneDrain := ft.phase("drain_events")
	e.drainRemainingEvents(eventCh)
	doneDrain()

	// Use e.blocks (may have been updated by drain) instead of result.Blocks
	// snapshot. Snapshot under lock so FlushStreamingNow (shutdown goroutine)
	// can read e.blocks concurrently without a data race. From here on this
	// function owns the local `blocks` slice.
	e.mu.Lock()
	blocks := e.blocks
	e.mu.Unlock()
	responseMetadata := result.Metadata

	// Flush any batched side-writes that have not hit a flush window yet
	// (e.g. a tool event that arrived just before the terminal event). Without
	// this, tool-call rows and context-state patches queued since the last flush
	// would be lost once the streaming row is finalized and the executor exits.
	doneFlush := ft.phase("flush_pending")
	e.flushStreamingMessage()
	doneFlush()

	// Apply the same post-processing as buildResult.
	// buildResult runs postProcessBlocks on a local copy of e.blocks,
	// but Finalize uses e.blocks directly (for drained events) — so the
	// conversion must be applied here too, otherwise the DB stores the original
	// unconverted blocks (a `cb-card` fence still as plain text, no `card` block
	// at all) and the frontend renders the fence as a code block instead of the
	// card it declares.
	donePost := ft.phase("post_process")
	blocks = e.postProcessBlocks(blocks, result.CancelReason == "")

	// Persist the terminal tool-call rows (see persistToolCalls): converted ask
	// blocks, plus every tool the streaming flush wrote while it was still
	// running. Only done here (in Finalize), not in buildResult, to avoid
	// duplicate writes from the two postProcessBlocks calls.
	e.persistToolCalls(blocks)

	e.injectSessionMetadata(responseMetadata)
	donePost()

	// Output speed for this turn. GenMs was measured by the event loop (only
	// the time the model spent streaming, never tool execution); deriving the
	// rate here — after the drain — means late usage frames are included.
	//
	// The result rides in TWO places on purpose:
	//   - message metadata → the single-chat popup reads it from the message it
	//     already has (live via the WS metadata event, and after a reload from
	//     the persisted content JSON);
	//   - chat_sessions.context_state of THIS row → a group member row has no
	//     chat_history of its own (its speech lives on the group timeline), so
	//     the settings drawer can only learn its speed from the member row.
	if responseMetadata != nil {
		if rate, ok := ai.DeriveTokensPerSecond(responseMetadata.OutputTokens, responseMetadata.GenMs); ok {
			responseMetadata.TokensPerSecond = rate
		}
		PersistSessionTokenRate(e.cfg.SessionID, responseMetadata)
	}

	// Rewrite a cumulative cost into this turn's delta BEFORE the content JSON is
	// built, so the message-detail modal and the ledger agree. ACP reports the
	// session's running total, and leaving it in the embedded metadata made the
	// per-message view show "this reply cost $3.36" when that was the session's
	// total so far. The computation is the same one SaveMetadata runs below, and
	// it is idempotent (the baseline excludes this message id).
	if cost, total, cumulative := normalizeLedgerCost(e.cfg.SessionID, e.cfg.StreamingMessageID, responseMetadata); cumulative == 1 {
		responseMetadata.CostUSD = cost
		responseMetadata.CostSessionTotal = total
	}

	doneBuild := ft.phase("build_content_json")
	content, blocks := e.buildContentJSON(blocks, result, responseMetadata)
	doneBuild()

	// Split thinking text out of the DB content into chat_thinking (lazy-load).
	// The WS terminal event keeps full blocks (result.Blocks); only the
	// persisted content is slimmed. StreamingMessageID is the streaming row.
	doneThinking := ft.phase("persist_thinking")
	dbContent := persistThinkingToDB(content, e.cfg.StreamingMessageID, e.persistSID())
	// Finalize is terminal: no rate-limited flush runs after this point. Clear
	// the incremental cursor so a concurrent graceful-shutdown forced flush
	// racing this Finalize cannot append stale chunks for think_ids whose rows
	// persistThinkingToDB just rewrote.
	e.thinkingFlushed = make(map[string]*thinkingFlushState)
	doneThinking()

	// A user-cancelled turn must not stamp completed_at: the user was looking at
	// the session when they cancelled, so the frontend already marked it read
	// before this finalize ran. Stamping the landing time would push the reply
	// past that read and flip the session back to unread. See
	// FinalizeCancelledStreamingMessage.
	var msgID int64
	var err error
	doneFinalize := ft.phase("finalize_row")
	// Finalize by explicit id (not "the latest streaming row"): a group turn can
	// run several members concurrently on one shared timeline, so locating by
	// session would let one member's finalize land on a sibling's row.
	if result.CancelReason == cancelReasonUser {
		msgID, err = FinalizeCancelledStreamingMessageByID(e.persistSID(), e.cfg.StreamingMessageID, dbContent)
	} else {
		msgID, err = FinalizeStreamingMessageByID(e.persistSID(), e.cfg.StreamingMessageID, dbContent)
	}
	doneFinalize()
	if err != nil {
		slog.Error("failed to finalize streaming message",
			slog.String("session", e.cfg.SessionID),
			slog.String("err", err.Error()))
	}

	// Fire the post-turn recommendation. SetSessionRunning(false) uses
	// skipEvent=true (the caller emits its own terminal event), so this hook is
	// never reached via that path; call it here, right after the message is
	// finalized and streaming=0 is persisted.
	doneRecommend := ft.phase("recommend")
	if msgID > 0 && !e.cfg.SuppressRecommendation {
		// Group member turns write to the GROUP timeline, so firing here would
		// emit a recommendation for every member's reply. The group orchestrator
		// sets SuppressRecommendation for member turns and fires once at the end
		// instead (decision #55). The flag keeps this executor free of group
		// knowledge — it must not query session_type.
		triggerPostTurnRecommendation(e.ctx, e.persistSID())
	}
	doneRecommend()

	// Save metadata to dedicated table for analytical queries
	doneMeta := ft.phase("save_metadata")
	if msgID > 0 && responseMetadata != nil {
		if saveErr := SaveMetadata(msgID, responseMetadata); saveErr != nil {
			slog.Warn("failed to save message metadata", slog.Int64("msg_id", msgID), slog.String("err", saveErr.Error()))
		}
	}
	doneMeta()

	// Pin the execution to the row this reply just landed in. Deliberately
	// BEFORE the final blocks are swapped in: the decision is "did the turn
	// produce anything", and the final slice may carry only a warning block
	// buildContentJSON appended for a stalled/truncated answer.
	pinExecutionReply(e.cfg.ExecutionID, msgID, result.Blocks)

	// Update result with finalized blocks and metadata
	result.Blocks = blocks
	result.Metadata = responseMetadata
	result.MsgID = msgID
	result.Asked = e.asked

	// The reply was split at a mid-turn injection, so the user is provably
	// looking at this session. The split re-anchored last_read_at for the
	// "before" half, but THIS row's completed_at was only just stamped — and it
	// is newer than that anchor. Without a second re-anchor the session flips
	// back to unread seconds after the split, while the user is still reading.
	//
	// Only on a clean finalize: a cancelled turn stamps no completed_at (see
	// FinalizeCancelledStreamingMessage), and the cancel path already owns its
	// own anchoring rules.
	if e.steerSplit && result.CancelReason == "" {
		UpdateLastRead(e.cfg.SessionID)
	}

	// Stream is fully persisted — stop tracking it for graceful shutdown flushes.
	// RunWithChannel may already have unregistered on its own exit; no-op there.
	e.unregisterActiveStream()

	ft.done(result.CancelReason, len(blocks))

	return result
}
