package service

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/store"
	"clawbench/internal/ws"
)

// background_turn.go adopts a turn the AGENT started on its own.
//
// A background task (run_in_background Bash, a detached sub-agent) finishes long
// after the user's turn returned. CodeBuddy then opens a NEW turn on the idle
// session and streams its content — see internal/ai/acp_background_turn.go for
// the protocol side. Without a consumer that whole turn is dropped and the
// session goes silent forever (issue #644: the agent promises "I'll wake you up
// when it's done" and nothing ever appears).
//
// The AI layer hands over a stream channel with the frames already routed to it.
// Everything below is the ordinary turn lifecycle minus the parts that need a
// user message: placeholder row, stream_start, event loop, finalize, terminal
// events. The result is an ordinary assistant message in the timeline, so the
// frontend needs no special case.

// backgroundTurnQuietTimeout bounds an adopted turn by SILENCE, not by age.
//
// It used to be a flat 30-minute cap on the whole turn, and that cap ended the
// turns that were working: a CodeBuddy background drain waiting on a CI pipeline
// spent 17 minutes inside one tool call and was killed at the cap, mid-work, with
// "AI response timed out (30 min)" (message 86249).
//
// The turn is now ended when it stops producing frames for this long. Every
// frame either side produces counts, so a long CI wait, a long build or a long
// model turn all keep it alive; a turn whose agent died mid-tool goes quiet and
// is closed. A turn running a background task of its own gets the longer
// allowance below.
//
// Budgets measured in silence also stay comparable between environments: part of
// this window is the agent's own silence tolerance, which is configured on its
// side and cannot be read from here.
const backgroundTurnQuietTimeout = 30 * time.Minute

// backgroundTurnQuietTimeoutWithTask relaxes the quiet window while the agent
// has a background task of its own running. That silence is expected — the
// agent is deliberately waiting for the task — and the task's result arrives as
// an unsolicited turn of its own when it finishes. The window is only widened,
// never removed: a turn whose process died while a task was registered must
// still be closed.
const backgroundTurnQuietTimeoutWithTask = 2 * time.Hour

// backgroundTurnBackstopInterval is how often the backstop re-reads the turn's
// activity. It only decides how late the close is, never whether one happens.
const backgroundTurnBackstopInterval = 10 * time.Second

// SessionDetachesBackgroundWork is limited to ordinary one-to-one chats.
func SessionDetachesBackgroundWork(sessionID string) bool {
	return GetSessionType(sessionID) == store.SessionTypeChat
}

// backgroundTurnBackstop reports how overdue an adopted turn is, negative while
// it is still alive. A var so tests can shrink the window instead of waiting.
var backgroundTurnBackstop = func(sessionID string) time.Duration {
	return ai.BackgroundTurnBackstop(
		sessionID, backgroundTurnQuietTimeout, backgroundTurnQuietTimeoutWithTask,
	)
}

// RunBackgroundTurn consumes an agent-initiated turn and writes it into the
// session timeline.
//
// events is the stream channel the ACP layer routed the turn's frames to; end
// releases that route and is idempotent (the ACP layer also calls it when this
// function returns, so an early return cannot leak the route).
func RunBackgroundTurn(handoff context.Context, sessionID string, events <-chan ai.StreamEvent, end func()) {
	if end != nil {
		defer end()
	}
	// An adopted turn builds its executor directly instead of going through
	// runTurn, so it needs its own in-flight record. It also waits for the
	// agent's first frame, which is why a fixture must cancel the session rather
	// than merely wait: see beginTurn.
	doneTurn := beginTurn()
	defer doneTurn()

	if sessionID == "" || events == nil {
		return
	}

	// Never adopt an agent-initiated turn once shutdown has begun.
	//
	// CancelAllSessions removes every runner, so the claim below would SUCCEED
	// for a session that was just interrupted: the agent's background drain
	// announces a turn right after its prompt was cancelled, the host opens a
	// fresh placeholder row, and the process exits before that turn produces
	// anything. The next startup sees a streaming=1 row and marks it as another
	// restart-interrupted reply — so ONE restart leaves TWO warning bubbles (the
	// real interrupted turn plus this orphan). Same guard, same reason, as the
	// restart-resume worker (see startRestartResume).
	if IsShuttingDown() {
		slog.Info("background turn: dropped, server is shutting down",
			"session", sessionID)
		return
	}

	target, ok := resolveBackgroundTurnTarget(sessionID)
	if !ok {
		return
	}
	projectPath, backend, timeline := target.projectPath, target.backend, target.timeline
	speakerID, isGroupMember := target.speakerID, target.isGroupMember

	// Claim the id that owns the session's activity. A group run registers its
	// runner under the GROUP id, so claiming the member row would succeed while
	// a discussion is in flight and inject this turn into the middle of it —
	// claiming the group is what makes "is it idle" and "take it" one step.
	// A user turn may also have started in the same instant the agent announced
	// its own; the agent's premise is that the session is idle, so losing that
	// race is safe: the live turn owns the stream route (the ACP layer refused
	// to adopt when a route already existed) and these frames belong to it.
	claimID := sessionID
	if isGroupMember {
		claimID = timeline
	}
	// Register the turn with the claim so its cards and user-stop handler have
	// an owner as soon as the session is announced running.
	owner, turnID, claimed := claimBackgroundRunner(handoff, claimID, func() bool {
		return ai.CancelAdoptedBackgroundTurn(sessionID, events)
	})
	if !claimed {
		slog.Info("background turn: session already running, dropping agent-initiated turn",
			"session", sessionID, "claim", claimID)
		return
	}

	ctx, cancel := context.WithCancel(owner)
	defer cancel()
	if handoff != nil {
		stop := context.AfterFunc(handoff, cancel)
		defer stop()
	}
	// Every way out settles the run.
	var result RunResult
	replied := false
	defer func() {
		settleBackgroundRun(owner, claimID, result, replied)
		// Messages queued while this turn was running have no drain loop behind
		// them; hand them to the normal consumer so they are not stranded until
		// the next manual send. Only when there are any: a consumer announces
		// the session as running before it looks.
		//
		// Members are excluded: a member row is not a standalone chat, and
		// EnsureConsumer's single-agent branch would answer the group's queued
		// message with that member alone (the group orchestrator owns that path).
		if !isGroupMember && GetQueuedCount(sessionID) > 0 {
			EnsureConsumer(sessionID)
		}
	}()

	// One goroutine enforces the backstop for this turn; see the constants above.
	// It runs for the turn's whole lifetime — including the wait for the first
	// frame, because a turn that never starts is exactly the case the old flat
	// cap covered.
	go watchBackgroundTurnBackstop(ctx, sessionID, cancel)

	// Wait for the turn's first frame before creating anything: a turn that
	// produces nothing at all (the agent announces and closes immediately) must
	// not leave a blank assistant bubble behind.
	first, ok := awaitFirstBackgroundEvent(ctx, events)
	if !ok {
		return
	}
	if !backgroundTurnFirstFrameUsable(sessionID, timeline, first) {
		return
	}

	// The wait above can last arbitrarily long (a background drain is silent
	// until its task produces output), so shutdown may have started since the
	// entry check. Persisting a placeholder now would leave the same
	// streaming=1 orphan for the next startup to label as a second restart
	// interruption. Nothing has been written yet — return, and the deferred
	// calls release the claim and the route.
	if IsShuttingDown() {
		slog.Info("background turn: dropped before persisting, server is shutting down",
			"session", sessionID)
		return
	}

	emptyContent, _ := json.Marshal(map[string]any{contentKeyBlocks: []any{}})
	msgID, err := AddChatMessageWithAgent(projectPath, backend, timeline,
		roleAssistant, string(emptyContent), nil, true, "", speakerID)
	if err != nil {
		slog.Error("background turn: failed to create streaming placeholder",
			"session", sessionID, "err", err.Error())
		return
	}
	emitDrainEvent(timeline, ai.StreamEvent{
		Type:        "stream_start",
		StreamStart: &ai.StreamStartData{MessageID: msgID, SpeakerID: speakerID},
	})

	executor := NewSessionExecutor(ctx, RunConfig{
		Mode:               ModeInteractive,
		ProjectPath:        projectPath,
		BackendName:        backend,
		SessionID:          sessionID,
		TimelineSessionID:  timeline,
		SpeakerID:          speakerID,
		AgentID:            ResolveAgentID(sessionID, ""),
		StreamingMessageID: msgID,
		// A group member's turn gets its recommendation from the orchestrator at
		// the end of the discussion; firing per member here would emit one per
		// background turn on the shared group timeline (decision #55).
		SuppressRecommendation: isGroupMember,
	})
	result = executor.RunWithChannel(replayFirstBackgroundEvent(ctx, first, events))
	result = executor.Finalize(result, nil)
	// This turn is over too. Close the cards IT opened (by owner, not by a
	// blanket sweep of the session — see cancelTurnCards: a permission card
	// that arrives after a turn ended belongs to a background task that is
	// still running and must stay answerable).
	cancelTurnCards(turnID)

	replied = true

	slog.Info("background turn: finished",
		"session", sessionID, "msg_id", msgID,
		"cancel_reason", result.CancelReason, "empty", result.Empty)
}

// settleBackgroundRun ends an adopted turn's claim: it accounts for a stop the
// way the drain loop does for a user turn, then announces the end.
//
// The recorded cancel reason is consumed here because an executor may never
// have read it: the turn can be stopped before its first frame, and a group
// member's stop is recorded on the group. Left behind, it would mark the
// session's next reply as cancelled.
func settleBackgroundRun(owner context.Context, claimID string, result RunResult, replied bool) {
	defer ConcludeSessionRun(owner, claimID)()
	awaitPendingStop(owner)
	if owner.Err() != nil {
		if reason := GetAndClearCancelReason(claimID); reason != "" {
			result.CancelReason = reason
		}
	}
	switch {
	case replied:
		emitBackgroundTurnTerminal(claimID, result)
	case result.CancelReason == "" || result.CancelReason == cancelReasonInterrupt:
		// No reply, so no terminal event, but clients were told that the
		// session is running. A cancel has announced itself.
		EmitSessionEventWSOnly(claimID, statusCompleted, false)
	}
}

// dropQueuedMessages removes the given messages from the queue and tells
// clients and waiting producers.
func dropQueuedMessages(sessionID string, queueIDs []string) {
	var dropped []string
	for _, id := range queueIDs {
		if removed, err := CancelQueuedMessageIfPresent(sessionID, id); err == nil && removed {
			dropped = append(dropped, id)
		}
	}
	if len(dropped) == 0 {
		return
	}
	notifyQueuedMessagesDropped(dropped)
	emitDrainEvent(sessionID, ai.StreamEvent{
		Type:       eventTypeQueueCancel,
		QueueEvent: &ai.QueueEventData{SessionID: sessionID, QueueIDs: dropped},
	})
}

// watchBackgroundTurnBackstop cancels the adopted turn once the agent has been
// silent past the quiet window, and returns when the turn ends for any reason.
//
// Cancelling (rather than killing the agent process) is deliberate: the process
// is shared with the user's conversation. The turn then unwinds through the
// ordinary cancelled path, so the bubble closes and the session is freed.
func watchBackgroundTurnBackstop(ctx context.Context, sessionID string, cancel context.CancelFunc) {
	// Checked often enough that a test-scale window is honored, cheap enough to
	// ignore: one map lookup and two atomic reads per tick.
	ticker := time.NewTicker(backgroundTurnBackstopInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			overdue := backgroundTurnBackstop(sessionID)
			if overdue < 0 {
				continue
			}
			slog.Warn("background turn: no frames past the quiet window, ending it",
				"session", sessionID,
				"overdue", overdue.String(),
				"quiet_window", backgroundTurnQuietTimeout.String(),
				"quiet_window_with_task", backgroundTurnQuietTimeoutWithTask.String())
			cancel()
			return
		}
	}
}

// awaitFirstBackgroundEvent blocks until the adopted turn produces its first
// frame (or the turn is cancelled).
func awaitFirstBackgroundEvent(ctx context.Context, events <-chan ai.StreamEvent) (ai.StreamEvent, bool) {
	select {
	case ev, ok := <-events:
		return ev, ok
	case <-ctx.Done():
		return ai.StreamEvent{}, false
	}
}

// backgroundTurnFirstFrameUsable reports whether the first frame means the turn
// produced something, i.e. whether a bubble should be opened for it.
//
// A terminal frame as the very first frame means nothing was produced: it is
// forwarded as-is (done / error / cancelled) so the client closes the run, but no
// row is created. A terminal carrying a reason means the turn was ended rather
// than finishing (a stall watchdog firing before the agent emitted a single
// frame); there is no bubble to explain that on, so the log line is the only
// record — without it this failure is invisible everywhere.
func backgroundTurnFirstFrameUsable(sessionID, timeline string, first ai.StreamEvent) bool {
	if first.Type != eventTypeDone && first.Type != eventTypeError && first.Type != statusCancelled {
		return true
	}
	if first.Reason != "" {
		slog.Warn("background turn: ended before producing content",
			"session", sessionID, "reason", first.Reason)
	}
	ws.EmitToSession(timeline, first)
	return false
}

// replayFirstBackgroundEvent re-yields the already-consumed first frame, then
// forwards the rest and closes the output so the executor sees an ordinary
// stream. The forwarder exits on ctx — the turn ended or was cancelled — so it
// cannot outlive the turn.
func replayFirstBackgroundEvent(ctx context.Context, first ai.StreamEvent, rest <-chan ai.StreamEvent) <-chan ai.StreamEvent {
	out := make(chan ai.StreamEvent, 1)
	out <- first
	go func() {
		defer close(out)
		for {
			select {
			case ev, ok := <-rest:
				if !ok {
					return
				}
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

// emitBackgroundTurnTerminal closes the adopted turn's bubble.
//
// A cancelled turn must never report "completed" — the user just stopped it and
// CancelSession has already announced the cancel. A clean turn follows the
// interactive sequence: push (which also claims the once-per-run guard) and only
// then the "completed" broadcast, so a concurrent cancel cannot be contradicted.
func emitBackgroundTurnTerminal(timeline string, result RunResult) {
	emitDrainEvent(timeline, ai.StreamEvent{Type: contentKeyMetadata, Meta: result.Metadata})
	if result.CancelReason != "" {
		ws.EmitToSession(timeline, ai.StreamEvent{Type: statusCancelled})
		return
	}
	EmitTurnTerminal(timeline)
}

// resolveBackgroundTurnTarget resolves where an adopted turn's message belongs.
//
// The timeline is where the message becomes visible: a group member's background
// turn belongs to the group, not to its hidden member row, and it must carry the
// member as its speaker.
//
// ok is false when the session is gone (archived or deleted while the background
// task ran): there is nobody to write to, and the ACP layer's sends are
// non-blocking, so the frames are dropped rather than blocking the agent.
func resolveBackgroundTurnTarget(sessionID string) (backgroundTurnTarget, bool) {
	projectPath := GetSessionProjectPathAnyPath(sessionID)
	backend := store.GetSessionBackend(sessionID)
	if projectPath == "" || backend == "" {
		slog.Info("background turn: session unavailable, dropping agent-initiated turn",
			"session", sessionID, "backend", backend)
		return backgroundTurnTarget{}, false
	}
	timeline := ResolveGroupTimelineID(sessionID)
	if timeline != sessionID {
		return backgroundTurnTarget{
			projectPath: projectPath, backend: backend,
			timeline: timeline, speakerID: sessionID, isGroupMember: true,
		}, true
	}
	return backgroundTurnTarget{projectPath: projectPath, backend: backend, timeline: timeline}, true
}

// backgroundTurnTarget describes where an adopted turn's message belongs.
type backgroundTurnTarget struct {
	projectPath   string
	backend       string
	timeline      string
	speakerID     string
	isGroupMember bool
}
