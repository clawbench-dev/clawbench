package service

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"sync/atomic"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/cardreq"
	"clawbench/internal/grouprouting"
	"clawbench/internal/summarize"
	"clawbench/internal/ws"
)

// run_turn.go holds the ONE implementation of "run a single AI turn".
//
// It exists because that flow used to be written three times — in the
// /api/ai/chat handler, in the queue/push execution path, and in the scheduler —
// and the copies drifted. The drift is not hypothetical: the enqueue self-heal
// was added to only one copy, and the chat handler's request builder carried a
// resume guard the queue path lacked. A fix applied to one copy silently missed
// the others, so every behavioral guarantee had to be re-established per copy.
//
// The API is deliberately two-phase (start + finalize) because the scheduler
// must handle an aborted turn specially: on cancel it flushes, finalizes orphan
// rows, and unregisters the active stream itself instead of calling Finalize.
// Exposing the executor handle lets that caller keep its behavior while still
// sharing the whole start-up path.

// TurnSpec describes one AI turn to execute.
type TurnSpec struct {
	// Ctx is the execution context. runTurnStart derives a per-turn child
	// context from it so "interrupt and send" can stop just this turn while a
	// caller that runs several turns (the drain loop) keeps its context alive.
	Ctx context.Context

	// Mode selects interactive vs scheduled semantics inside the executor.
	Mode ExecutionMode

	// Identity / location.
	ProjectPath string
	BackendName string
	SessionID   string
	AgentID     string

	// TimelineSessionID, when non-empty, redirects message persistence and WS
	// broadcast to a different session than the one owning the connection.
	// Group chat sets it to the group session while SessionID is the member row
	// (whose backend connection and external_session_id are used).
	//
	// Empty means "same as SessionID" — every pre-existing caller keeps its
	// exact behavior.
	TimelineSessionID string

	// PersistSessionID, when non-empty, splits the two things TimelineSessionID
	// used to do at once: chat_history rows go HERE while events are still
	// broadcast on TimelineSessionID.
	//
	// A workflow node turn needs exactly that split. One node execution is one
	// ordinary session of its own (its own chat_history, its own backend
	// connection), but the run panel the user is looking at is subscribed to
	// the RUN session — so the stream must keep arriving there while the
	// messages land on the node session. Without the split the run timeline
	// would stay empty until a reload.
	//
	// Empty means "same as TimelineSessionID".
	PersistSessionID string

	// SpeakerID is the member session row id of whoever produced this turn's
	// output. It is written to chat_history.agent_id (speaker attribution) and
	// broadcast on stream_start. Empty for ordinary single-agent turns.
	//
	// It is DISTINCT from AgentID (the real agent id used for backend
	// resolution): never pass SpeakerID where AgentID is expected.
	SpeakerID string

	// SuppressRecommendation skips the post-finalize recommendation for this
	// turn. The group orchestrator sets it for member turns: they write to the
	// GROUP timeline, so firing per member would emit a recommendation for every
	// member's reply — the group turn fires once at the end instead (decision
	// #55). Carrying it on the spec keeps the executor free of any group
	// knowledge (it must not query session_type).
	SuppressRecommendation bool

	// ChatReq is the already-built request. Callers build it via
	// BuildChatRequest / BuildChatRequestForQueue so resume and fork handling
	// stays in one place.
	ChatReq ai.ChatRequest

	// FileDir is the working directory handed to the executor.
	FileDir string

	// LocalizeError formats user-facing error strings. Nil means "use the raw
	// error text" (the scheduler and the service-layer paths do this; the HTTP
	// handler passes its i18n implementation).
	LocalizeError func(err error, key string, args map[string]any) string

	// Scheduled-only fields, forwarded to the executor so it can record
	// progress against the task execution row.
	TaskID      int64
	ExecutionID int64
	TriggerType string

	// DrainOnFinalize controls whether Finalize drains leftover events from the
	// stream channel. The interactive paths pass their channel (tool calls the
	// debouncer flushed after the event loop exited are still pending); the
	// scheduler historically passed nil, skipping the drain.
	//
	// NOTE: this preserves the pre-existing difference rather than silently
	// changing scheduled-task behavior. The two should probably be unified —
	// see the follow-up noted in the plan — but that is a behavior change and
	// does not belong in a pure dedupe.
	DrainOnFinalize bool

	// OnStarted is invoked once the turn is genuinely under way: the backend is
	// created, the stream has started, the placeholder exists, and stream_start
	// has been broadcast — but BEFORE the blocking event loop runs.
	//
	// The scheduler needs this hook: it emits a "running" task event, and that
	// event is only truthful after the turn starts. runTurnStart cannot return
	// early to let the caller emit it, because its final step is the blocking
	// RunWithChannel; a caller that emitted "running" after runTurnStart returned
	// would send it once the task had already finished, so subscribers saw
	// started → completed with no running in between.
	//
	// Nil means no callback.
	OnStarted func()
}

// TurnResult is the outcome of one AI turn.
//
// CancelReason uses the executor's vocabulary ("user", "interrupt", "cancel",
// "disconnect", ""); callers map it to their own result type. Err is a
// user-facing message (localized when LocalizeError was provided).
type TurnResult struct {
	CancelReason string
	// StopReason is what the agent itself reported ("" when it reports none).
	StopReason string
	Err        string
	Empty      bool
	// Asked is true when the turn emitted a question card and is therefore
	// waiting for the user's answer. The workflow engine maps it to
	// waiting_input; a normal completion leaves it false.
	Asked bool

	// ReceivedTerminal is true when the backend sent a terminal event
	// (done/error). False means the event channel closed without one — the
	// agent process likely crashed — which callers must treat as a failure
	// rather than a clean finish.
	ReceivedTerminal bool

	// AbnormalReason is non-empty when the turn did not finish cleanly. It names
	// either a resumable failure (see retryableWarningReasons) or a permanent one
	// (abnormalTerminalFailure — an exhausted quota, a signed-out agent), which
	// must not be resumed. An empty value means a CLEAN FINISH and nothing else:
	// callers use "" to decide whether to push a "turn answered" notification or
	// to start an auto-cruise round, so a permanent failure must never be
	// reported as empty.
	//
	// Use shouldRetryTurn to decide whether to auto-continue.
	//
	// Only ever set on the finalized path: an early failure (backend create /
	// stream start / placeholder) returns earlyFails without going through
	// runTurnFinalize, because those failures are deterministic and retrying
	// them would spin.
	AbnormalReason string

	// MsgID is the streaming assistant placeholder row id (0 if it could not be
	// created).
	MsgID int64

	// GoalSatisfied is true when this turn's final output carried the
	// auto-cruise completion signal (the goal-satisfied block). Single-chat
	// cruise reads it to decide whether a CONFIRMATION round ends the run
	// (see cruise.go). It is a per-turn fact: a signal in an ordinary reply
	// does NOT end the run — only a confirmation round's signal does — but the
	// field itself is reported for every turn so the caller owns that policy.
	GoalSatisfied bool
}

// activeTurn is a started-but-not-yet-finalized turn. It carries the handles a
// caller needs to finish (or abort) the turn itself.
type activeTurn struct {
	executor   *SessionExecutor
	eventCh    <-chan ai.StreamEvent
	turnCtx    context.Context
	turnCancel context.CancelFunc
	msgID      int64
	runResult  RunResult
	spec       TurnSpec
	earlyFails TurnResult
	// turnID is the id RegisterSessionTurnCancel handed out for this turn.
	// Cards opened while it ran were stamped with this id's owner token, and
	// finalize closes exactly those (see cancelTurnCards). Captured at start
	// because runTurnStart unregisters the turn before finalize runs.
	turnID uint64
}

// started reports whether the turn got as far as running the event loop. A turn
// that failed early has no executor and must not be finalized.
func (at *activeTurn) started() bool { return at.executor != nil }

// release cancels the per-turn context. Callers must invoke it AFTER reading
// turnCtx.Err() for outcome classification — cancelling first would make every
// turn look like a user cancel.
func (at *activeTurn) release() {
	if at.turnCancel != nil {
		at.turnCancel()
	}
}

// Localization keys for the two early failures. Kept here so every caller
// surfaces the same key for the same failure.
const (
	reasonBackendCreateFailed = "BackendCreateFailed"
	reasonStreamStartFailed   = "StreamStartFailed"
)

// localize renders an error message via the caller's localizer, falling back to
// the raw error text when none was supplied.
//
// The caller owns the wording on purpose: the HTTP handler localizes via its
// i18n table, while the service paths prefix the raw error ("create backend: …",
// "start stream: …"). Both are user-visible strings with existing tests, so the
// shared implementation must not impose one format.
func (s TurnSpec) localize(err error, key string, args map[string]any) string {
	if s.LocalizeError != nil {
		return s.LocalizeError(err, key, args)
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

// serviceLocalizeError reproduces the service layer's historical error wording.
// Used by the queue/push execution path so its messages stay byte-identical
// after the run logic moved into the shared implementation.
func serviceLocalizeError(_ error, key string, args map[string]any) string {
	errText := ""
	if args != nil {
		if e, ok := args["Error"]; ok {
			if es, ok := e.(string); ok {
				errText = es
			}
		}
	}
	switch key {
	case reasonBackendCreateFailed:
		return "create backend: " + errText
	case reasonStreamStartFailed:
		return "start stream: " + errText
	default:
		return errText
	}
}

// buildWarningContent renders the canonical warning-block payload for a failed
// turn. Single chat's failTurn and the group member path share it so the two
// cannot drift in what they persist (decision #51).
func buildWarningContent(errMsg string) string {
	errContent, _ := json.Marshal(map[string]any{
		contentKeyBlocks: []any{map[string]string{
			contentKeyType:   blockTypeWarning,
			contentKeyText:   errMsg,
			contentKeyReason: ai.ReasonBackendExit,
		}},
	})
	return string(errContent)
}

// persistTurnWarning writes a warning row for a failed turn to the given
// timeline, attributed to speakerID (empty for single chat). Best-effort: a
// write failure is logged, never propagated — the failure being reported is
// already more important than this record of it.
func persistTurnWarning(projectPath, backend, timelineSessionID, speakerID, errMsg string) {
	if _, saveErr := AddChatMessageWithAgent(projectPath, backend, timelineSessionID, roleAssistant, buildWarningContent(errMsg), nil, false, "", speakerID); saveErr != nil {
		slog.Error("failed to save error message", slog.String("err", saveErr.Error()))
	}
}

// failTurn emits the error event, persists a warning row, and returns the
// result. Shared by both early-failure branches (backend creation and stream
// start) so they cannot drift in what they report or persist.
func (s TurnSpec) failTurn(err error, key string) TurnResult {
	errMsg := s.localize(err, key, map[string]any{"Error": err.Error()})
	emitDrainEvent(s.effectiveTimelineSessionID(), ai.StreamEvent{Type: eventTypeError, Error: errMsg})
	persistTurnWarning(s.ProjectPath, s.BackendName, s.effectivePersistSessionID(), s.SpeakerID, errMsg)
	return TurnResult{Err: errMsg}
}

// runTurnStart performs the first phase of a turn: create the backend, start the
// stream, create the streaming placeholder, register the per-turn cancel, and
// run the event loop.
//
// The returned activeTurn always carries a usable executor unless the turn
// failed early, in which case activeTurn.earlyFails is set and the caller must
// return it directly (no executor was created).
func runTurnStart(spec TurnSpec) *activeTurn {
	runStart := time.Now()
	spec.ChatReq.AwaitBackground = spec.ChatReq.AwaitBackground || spec.ExecutionID > 0

	// Per-turn context: lets "interrupt and send" stop just THIS turn while the
	// caller's context stays alive for the next queued message.
	turnCtx, cancelTurn := context.WithCancelCause(spec.Ctx)
	turnCancel := func() { cancelTurn(nil) }
	turnID := registerSessionTurnCancel(spec.SessionID, turnCancel, func() {
		cancelTurn(ai.ErrUserStoppedTurn)
	})

	// NOTE: turnCancel is deliberately NOT deferred here. The outcome
	// classification reads turnCtx.Err() to tell a user cancel from a normal
	// finish, so cancelling before that read would misreport every turn as
	// cancelled. Callers release it via activeTurn.release().
	//
	// turnID is kept on the activeTurn because the cards this turn opens carry
	// it as their owner, and finalize needs it after the turn is unregistered.
	at := &activeTurn{
		turnCtx:    turnCtx,
		turnCancel: turnCancel,
		spec:       spec,
		turnID:     turnID,
	}

	agentID := ResolveAgentID(spec.SessionID, spec.AgentID)

	slog.Info("acp perf: executeStreamRun.start",
		"session_id", spec.SessionID,
		"backend", spec.BackendName,
		"agent_id", agentID,
		"resume", spec.ChatReq.Resume,
		"mode", int(spec.Mode))

	backend, err := ai.NewBackendForAgent(spec.BackendName, agentID)
	if err != nil {
		slog.Error("failed to create backend",
			slog.String("backend", spec.BackendName), slog.String("err", err.Error()))
		at.earlyFails = spec.failTurn(err, reasonBackendCreateFailed)
		return at
	}

	slog.Info("acp perf: executeStreamRun.ExecuteStream_start",
		"session_id", spec.SessionID,
		"after_backend_create", time.Since(runStart))

	eventCh, err := backend.ExecuteStream(turnCtx, spec.ChatReq)
	if err != nil {
		slog.Error("failed to start stream", slog.String("err", err.Error()))
		at.earlyFails = spec.failTurn(err, reasonStreamStartFailed)
		return at
	}
	at.eventCh = eventCh

	// Create the streaming placeholder. Its id is what FinalizeStreamingMessage
	// updates, so a failure here means the reply has nowhere to land. The
	// placeholder lands on the TIMELINE session (group for group turns) and is
	// attributed to the speaker (member row id; empty for single-agent turns).
	emptyContent, _ := json.Marshal(map[string]any{contentKeyBlocks: []any{}})
	streamingMsgID, err := AddChatMessageWithAgent(spec.ProjectPath, spec.BackendName, spec.effectivePersistSessionID(),
		roleAssistant, string(emptyContent), nil, true, "", spec.SpeakerID)
	if err != nil {
		slog.Error("failed to create streaming assistant placeholder",
			slog.String("session", spec.SessionID),
			slog.String("err", err.Error()))
		at.earlyFails = spec.failTurn(err, reasonStreamStartFailed)
		// The stream is already producing into eventCh but no executor will
		// consume it. Drain in the background until the producer closes it, or
		// the producer goroutine blocks forever on a full channel and leaks.
		drainEventChannel(eventCh)
		return at
	}
	at.msgID = streamingMsgID
	slog.Info("chat: created streaming assistant placeholder",
		slog.String("session", spec.SessionID),
		slog.Int64("streamingMsgID", streamingMsgID))

	// A scheduled run is readable while it is still writing: the execution
	// history joins chat_history on this pin, so it must exist as soon as the
	// row does. Waiting for Finalize left message_id 0 for the whole run, and
	// the detail page — which only receives events from the moment it
	// subscribes — showed nothing that had already been produced. Fills an
	// empty pin only: a retry must not take it from an attempt that answered
	// (see pinExecutionStart).
	pinExecutionStart(spec.ExecutionID, streamingMsgID)

	// Broadcast stream_start so subscribed clients (including ones that opened
	// the session mid-stream) learn the streaming message id and can create a
	// placeholder if none exists yet. This makes the assistant bubble purely
	// data-driven: any client, at any time, sees a placeholder whenever the DB
	// has a streaming=1 row or a stream_start event arrives. It is broadcast on
	// the TIMELINE session and carries the speaker for group attribution.
	ws.EmitToSession(spec.effectiveTimelineSessionID(), ai.StreamEvent{
		Type: "stream_start",
		StreamStart: &ai.StreamStartData{
			MessageID: streamingMsgID,
			SpeakerID: spec.SpeakerID,
			SessionID: spec.effectivePersistSessionID(),
		},
	})

	execCfg := RunConfig{
		Mode:                   spec.Mode,
		ProjectPath:            spec.ProjectPath,
		BackendName:            spec.BackendName,
		SessionID:              spec.SessionID,
		TimelineSessionID:      spec.effectiveTimelineSessionID(),
		PersistSessionID:       spec.effectivePersistSessionID(),
		SpeakerID:              spec.SpeakerID,
		SuppressRecommendation: spec.SuppressRecommendation,
		AgentID:                agentID,
		ChatRequest:            spec.ChatReq,
		FileDir:                spec.FileDir,
		StreamingMessageID:     streamingMsgID,
		LocalizeError:          spec.LocalizeError,
		TaskID:                 spec.TaskID,
		ExecutionID:            spec.ExecutionID,
		TriggerType:            spec.TriggerType,
	}
	at.executor = NewSessionExecutor(turnCtx, execCfg)
	// The turn is under way but not yet run. Fired before the blocking event
	// loop so a caller's "started" notification precedes the work it describes.
	if spec.OnStarted != nil {
		spec.OnStarted()
	}
	at.runResult = at.executor.RunWithChannel(eventCh)
	// The turn is over: its cancel reason has been read, so stop advertising it
	// as interruptible. Anything arriving now belongs to the next turn.
	UnregisterSessionTurnCancel(spec.SessionID)
	return at
}

// isExplicitCancelReason reports whether a cancel reason was recorded ON PURPOSE
// by whoever stopped the turn. Those must reach the caller verbatim: folding
// them into the generic "cancel" would erase the distinction the drain loop and
// the group orchestrator act on.
//
//   - cancelReasonUser: the user abandoned the turn (drops the queue);
//   - cancelReasonInterrupt: "interrupt and send" — stop this reply, keep the
//     queue and run the next message;
//   - cancelReasonMemberStop: stop ONE group member's speech — the round, the
//     other members and the queue all continue.
func isExplicitCancelReason(reason string) bool {
	switch reason {
	case cancelReasonUser, cancelReasonInterrupt, cancelReasonMemberStop:
		return true
	}
	return false
}

// runTurnFinalize performs the second phase: persist to DB, emit metadata, and
// classify the outcome.
func (at *activeTurn) runTurnFinalize() TurnResult {
	finalizeCh := at.eventCh
	if !at.spec.DrainOnFinalize {
		finalizeCh = nil
	}
	at.runResult = at.executor.Finalize(at.runResult, finalizeCh)
	// The turn is over on this session, and this is the one place where that
	// becomes true for every runTurn caller (interactive, group member,
	// scheduler, queue/push, selftest, voice). Close the cards IT opened — see
	// cancelTurnCards.
	cancelTurnCards(at.turnID)
	emitDrainEvent(at.spec.effectiveTimelineSessionID(), ai.StreamEvent{Type: contentKeyMetadata, Meta: at.runResult.Metadata})
	// Hand the client the row's FINAL content before the terminal event.
	//
	// Until this existed, a client that watched a turn to the end kept its own
	// live copy and had to reconcile it against the DB snapshot afterwards.
	// The two copies are NOT the same shape: Finalize turns each ```cb-card
	// fence into a `card` block and trims the surrounding text, while the live
	// copy still carries the raw fence. The reconciliation compared text to
	// guess whether the snapshot described the same reply, and when it guessed
	// "unrelated" it prepended the DB copy — the reply rendered twice
	// ("the text before the card repeats after it"), healed only by a session
	// switch that rebuilt everything from the DB.
	//
	// With this event the client ADOPTS the server's copy and never reconciles
	// a finished turn again. Emitted after Finalize (so it is exactly what the
	// row holds, including warning blocks Finalize appended) and before the
	// terminal event (so the bubble is still streaming and the content applies
	// to it). Blocks keep the full thinking text; only the persisted copy is
	// slimmed.
	if at.msgID > 0 && len(at.runResult.Blocks) > 0 {
		emitDrainEvent(at.spec.effectiveTimelineSessionID(), ai.StreamEvent{
			Type:               eventTypeFinalBlocks,
			StreamingMessageID: at.msgID,
			Blocks:             at.runResult.Blocks,
		})
	}

	runResult := at.runResult
	result := TurnResult{
		CancelReason:     runResult.CancelReason,
		ReceivedTerminal: runResult.ReceivedTerminal,
		Asked:            runResult.Asked,
		MsgID:            at.msgID,
	}
	if runResult.Metadata != nil {
		result.StopReason = runResult.Metadata.StopReason
	}
	// A reason the executor recorded on purpose passes through verbatim; only a
	// bare context cancel degrades to the generic "cancel".
	switch {
	case isExplicitCancelReason(runResult.CancelReason):
		result.CancelReason = runResult.CancelReason
	case at.turnCtx.Err() == context.Canceled:
		result.CancelReason = "cancel"
	case at.turnCtx.Err() == context.DeadlineExceeded:
		result.Err = "AI response timed out (30 min)"
	case runResult.Empty:
		result.Empty = true
	}

	// Classify AFTER the switch so it sees the executor's raw cancel reason and
	// the finalized blocks (the warning blocks that carry a backend reason are
	// only present after Finalize). Auto-continue policy lives in
	// classifyTurnAbnormality — see auto_continue.go for the exclusions.
	result.AbnormalReason = classifyTurnAbnormality(
		runResult.CancelReason, runResult.ReceivedTerminal, runResult.Empty, runResult.Blocks,
	)

	// The auto-cruise completion signal, read from this turn's FINAL answer.
	// ExtractLastAnswerFromBlocks is the same extractor the summary/preview
	// paths use (text after the last tool call), so a tag buried in an earlier
	// tool-call narration does not count. Only a clean turn can carry it: a
	// cancelled/empty turn has no conclusion to confirm.
	if result.CancelReason == "" && result.Err == "" && !result.Empty {
		result.GoalSatisfied = grouprouting.Parse(
			summarize.ExtractLastAnswerFromBlocks(runResult.Blocks),
		).GoalSatisfied
	}

	slog.Info("ai stream run done",
		slog.String("session", at.spec.SessionID),
		slog.Int("blocks", len(runResult.Blocks)),
		slog.String("cancel_reason", runResult.CancelReason),
		slog.Int("wall_ms", runResult.WallMs),
		slog.Int("mode", int(at.spec.Mode)))

	// Consume a fork's injected background on the FIRST successful turn.
	//
	// The read gate in BuildChatRequest ("no real assistant content yet") cannot
	// express this on its own: a failed turn persists an assistant WARNING row,
	// so counting assistant rows either expires the background after one failure
	// or, if gated on the first row only, re-injects it forever. Clearing here is
	// the marker that means "someone has digested it".
	//
	// Keyed on SessionID, NOT the timeline: a group member's SessionID is its own
	// member row, which never holds fork_context (a group target stores the
	// background on the GROUP row, shared by every member). So this is a no-op
	// for group turns, and each member's own seen_cursor is what marks that
	// member as having consumed it.
	if result.CancelReason == "" && result.Err == "" && !result.Empty {
		ClearForkContext(at.spec.SessionID)
		ClearForkNote(at.spec.SessionID)
		// A backend-native fork's text fallback is only for its first turn; the
		// agent-side session now holds the context, so stop carrying it.
		ClearBackendForkPending(at.spec.SessionID)
	}

	return result
}

// effectiveTimelineSessionID returns TimelineSessionID when set, else
// SessionID. See TurnSpec.TimelineSessionID.
func (s TurnSpec) effectiveTimelineSessionID() string {
	if s.TimelineSessionID != "" {
		return s.TimelineSessionID
	}
	return s.SessionID
}

// effectivePersistSessionID is where this turn's chat_history rows are written.
// See TurnSpec.PersistSessionID.
func (s TurnSpec) effectivePersistSessionID() string {
	if s.PersistSessionID != "" {
		return s.PersistSessionID
	}
	return s.effectiveTimelineSessionID()
}

// cancelTurnCards closes the answerable cards the given turn opened and left
// waiting for the user, and returns how many it closed.
//
// Why the turn owns this: a card's producer blocks on the user (an ACP
// permission request, a blocking elicitation, an MCP tool confirmation), and
// several of them register with NO deadline. When the turn that opened the card
// ends, the caller waiting on the answer is (usually) gone — the ACP Prompt RPC
// returned, the agent gave up on the request — so the card can only linger: the
// session list keeps its shield lit, PendingSessionIDs keeps reporting the
// session as waiting, and the waiter goroutine stays blocked on a channel
// nothing will write meaningfully to. Answering it later has no effect, so
// leaving it answerable is not a kindness, it just hides that it is already
// dead.
//
// Ownership, not a session window: each card is stamped at Open time with the
// owner token of the turn running on its session (internal/cardreq's
// SetOwnerLookup, injected at startup as CurrentTurnOwner). A turn closes only
// its own cards. The previous attempt used "cards of this session registered
// after my start", which two real timings broke:
//
//   - A parallel group runs several members' turns at once on ONE group
//     timeline (group_orchestrator.go runParallelGroup). A sibling that
//     registers a card after this turn began — but in its OWN turn — fell
//     inside the window, so the first member to finish killed the other's
//     permission card and silently dropped its tool call. In a group chat the
//     card's owner is the GROUP turn (registered under the group id, which is
//     also the session id the producers register on), so a member turn's
//     own id matches nothing and siblings never touch each other.
//   - A card that arrives AFTER its turn ended. That is the background-task
//     timing (e2e/specs/antigravity-background.spec.ts): the agent answers
//     end_turn, the turn finalizes, and only then does it send
//     session/request_permission for a task still running. No turn is running
//     at that moment, so the card has NO owner and this function never closes
//     it — the ACP side is still waiting on its connection's inbound context,
//     and the user must still be able to approve the background task. Such
//     cards end the ordinary ways: answered, expired (confirm/secret 2 min),
//     or cancelled when the connection that waits on them dies
//     (internal/ai/acp_client.go RequestPermission's ctx branch).
//
// This is why the pre-existing note in acp_client.go ("deliberately leave a
// still-waiting permission card alone") was right, and why it only looked wrong
// while cleanup was session-shaped: with ownership, "not mine to close" and
// "still answerable" are the same statement again.
//
// Call it as the turn ends, before anything else can start on the turn's
// session; the turn id captured at runTurnStart is what identifies our cards
// (the registration is already cleared by then, and it would be anyway for a
// group member row, which has no runner).
func cancelTurnCards(turnID uint64) int {
	owner := TurnOwnerID(turnID)
	if owner == "" {
		return 0
	}
	return cardreq.Default().CancelByOwner(owner)
}

// Turn-activity counters. TEST SEAM, not application state.
//
// A turn outlives the request that started it: the HTTP handler returns as soon
// as the session is claimed and the goroutine keeps writing to the DB afterwards
// — the streaming placeholder, the in-turn flushes, and Finalize (streaming=0,
// metadata, the created-files notification). The runner registry cannot answer
// "is anything still running" for that window, because CancelSession takes the
// runner out of it BEFORE the goroutine has unwound (session_runtime.go,
// takeRunner). So test fixtures that restore the process-global DB handles at
// teardown had no exact signal to wait for and had to guess with a sleep.
//
// started is monotonic: a fixture records it at setup and can answer "this test
// started no turn at all" without paying any wait.
//
// inFlight is a NESTING count, not a goroutine count. A funnel counts the whole
// DB-touching life of the run it owns, and runTurn separately counts the turn
// inside it, so a run that reaches runTurn contributes TWO while that turn runs.
// Where the funnel runs its turns one at a time and never nests them, the
// reading is a CONSTANT 2 and never 2 + N: the interactive handler goroutine
// holds 1 for its whole goroutine (chat.go:772) and each turn — the first one,
// every drained message, every auto-continue retry — adds 1 only for its own
// duration (its drain loop at chat.go:870 is sequential, one message at a
// time), so the reading returns to 2 after each one. LaunchSessionExecution has
// the same shape (session_command.go:291, drain loop at :335 is sequential too).
// A group drain loop is the exception among the counted paths: it is 1 plus one
// per member turn running RIGHT NOW — not a serial 2, because a parallel group
// launches its members concurrently through an errgroup
// (group_orchestrator.go:1057), at most maxParallelLaunches = 3 at a time
// (group_orchestrator.go:1008), so its peak is 1 + min(members,
// maxParallelLaunches): a two-member parallel group reads 3, and 4 is the
// ceiling for a group of 3+, not a formula that holds on its own. Only the
// scheduler funnels count exactly once per execution, because runTaskTurns
// drives the two-phase API itself and never enters runTurn.
//
// So "back at zero" means "no turn is running" only on a path whose funnel is
// counted — it is NOT the same reading everywhere. known gap: the IM/push group
// drain goroutine (session_command.go:672) takes no BeginSessionRunActivity, so
// on that path a member turn reads 0 + the number of members running, and
// between member turns the count falls back to 0 while the loop is still
// reading and writing the DB — a fixture that waits for zero there would tear
// the handles down mid-run. Reported separately, not fixed here: counting that
// goroutine is a behavior change, not a comment fix. A magnitude is meaningful
// only on a path known to count once, so any sample or delta against these
// numbers assumes exactly that — it does not hold in general, and a baseline
// comparison on an interactive path counts the same goroutine twice.
//
// What a count covers is the whole DB-touching lifetime of its run, not the
// runTurn call, and the distinction is not pedantic: every funnel except runTurn
// touches the DB before a turn exists (executeTask creates the session and
// writes the execution row; resumeExecution rewrites that row and closes the
// previous attempt's streaming reply; LaunchSessionExecution, the interactive
// goroutine and the group drain loop build requests that read the session's
// history; RunBackgroundTurn resolves its target), and several keep writing
// after their last turn returns (the interactive handler goroutine and
// LaunchSessionExecution end in a queue drain loop, and the group handler
// goroutine is that loop; executeTask settles the execution row and emits task
// events). Counting only runTurn left a window a
// test binary really fell into — a nil-pointer panic inside
// LaunchSessionExecution's goroutine, before its first turn had started.
//
// The bookkeeping therefore sits on the funnels that OWN one run from end to
// end, not at every caller: runTurn (every in-service caller),
// Scheduler.executeTask, its restart counterpart Scheduler.resumeExecution (a
// separate funnel — it goes runResumedExecution → runTaskTurns and never passes
// through executeTask), RunBackgroundTurn, LaunchSessionExecution, and — via
// BeginSessionRunActivity — the handler's two long-lived turn goroutines. Two of
// these own an execution rather than a goroutine: executeTask is also called
// synchronously by the cron tick and the event drain, and resumeExecution runs
// on the startup goroutine that walks the interrupted rows one at a time. That
// is why the unit is "one run", not "one goroutine".
var (
	turnStartedCount  atomic.Uint64
	turnInFlightCount atomic.Int64
)

// beginTurn records that a session-run goroutine is in flight. The returned func
// must be called (deferred) once the goroutine is done touching the DB.
func beginTurn() func() {
	turnStartedCount.Add(1)
	turnInFlightCount.Add(1)
	return func() { turnInFlightCount.Add(-1) }
}

// BeginSessionRunActivity marks a session-run goroutine as in flight and returns
// the function that clears it, for callers outside this package.
//
// internal/handler owns two such goroutines (the interactive turn and the group
// drain loop) and both read the DB before calling RunTurn, so they cannot rely on
// RunTurn to count them. Pair every call with a defer.
func BeginSessionRunActivity() func() {
	return beginTurn()
}

// TurnActivityForTest reports (turns started so far, turns currently in flight).
// Test-only: production code has no use for either number.
func TurnActivityForTest() (started uint64, inFlight int) {
	return turnStartedCount.Load(), int(turnInFlightCount.Load())
}

// runTurn runs one complete AI turn. It does NOT send a terminal WS event — the
// caller decides what terminal event to emit, because that differs between the
// interactive drain loop and the scheduler.
func runTurn(spec TurnSpec) TurnResult {
	// Covers start + finalize: the whole lifetime of this goroutine's DB use.
	doneTurn := beginTurn()
	defer doneTurn()

	at := runTurnStart(spec)
	// Released after classification (runTurnFinalize reads turnCtx.Err()) and
	// also on the early-failure paths, so the context never leaks.
	defer at.release()
	if !at.started() {
		return at.earlyFails
	}
	return at.runTurnFinalize()
}

// drainEventChannel consumes a stream channel in the background until the
// producer closes it.
//
// Needed on paths that abandon an already-started stream (early failure after
// ExecuteStream succeeded): parser sends are not context-aware, so a producer
// that fills the channel with no consumer blocks forever, leaking the goroutine
// and holding the agent process open.
func drainEventChannel(ch <-chan ai.StreamEvent) {
	go func() {
		for range ch {
		}
	}()
}

// resolveFileDir resolves a project path to an absolute working directory.
// ACP ResumeSession/NewSession fails when handed cwd="", so every caller must
// pass an absolute path. Shared so the three entry points cannot diverge.
func resolveFileDir(projectPath string) string {
	if absDir, err := filepath.Abs(projectPath); err == nil {
		return absDir
	}
	return projectPath
}

// RunTurn executes one complete AI turn. Exported entry point for
// internal/handler, which needs to run a turn with its own i18n localizer;
// behaviorally identical to the internal runTurn.
func RunTurn(spec TurnSpec) TurnResult {
	return runTurn(spec)
}

// ResolveFileDir resolves a project path to an absolute working directory.
// Exported for internal/handler, which must pass the same working directory the
// service paths use or ACP resume breaks.
func ResolveFileDir(projectPath string) string {
	return resolveFileDir(projectPath)
}
