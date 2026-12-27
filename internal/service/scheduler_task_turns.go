package service

import (
	"context"
	"fmt"
	"log/slog"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/ws"
)

// taskTurnSpec is everything one execution's turn loop needs once its session,
// execution row and first prompt have been prepared.
//
// It exists because a run resumed after a server restart must go through the
// EXACT same loop as a fresh run: retries, the cancel branch, the terminal
// bookkeeping and the completion notification are all part of "what a task run
// is". The two callers differ only in that preparation, never here.
type taskTurnSpec struct {
	Task        *model.ScheduledTask
	ProjectPath string
	BackendName string
	SessionID   string
	ExecutionID int64
	TriggerType string
	// ChatReq is the FIRST turn's request. Retries rebuild their own from the
	// session, exactly as they did before this split.
	ChatReq ai.ChatRequest
	// CountRun is false for a run resumed after a restart: the interrupted
	// attempt already incremented run_count when it was cancelled, and this turn
	// finishes that same run instead of starting a new one. Counting again would
	// make a "limited" task exhaust its budget one run early.
	CountRun bool
}

// maxUnattendedAskNudges is how many times a scheduled (unattended) run nudges
// the model after it wrote an ask card: nobody can answer, so the model is told
// to decide on its own and carry on, bounded so a model that keeps asking
// cannot spin the run forever (after the cap the reply is taken as the output).
const maxUnattendedAskNudges = 2

// messageHasAskCard reports whether an assistant message carries a question
// card (a `card` block named `ask`, not from a sub-agent).
func messageHasAskCard(sessionID string, msgID int64) bool {
	if msgID <= 0 || sessionID == "" {
		return false
	}
	var content string
	if err := store.ReadDB().QueryRow(
		`SELECT content FROM chat_history WHERE id = ? AND session_id = ?`, msgID, sessionID,
	).Scan(&content); err != nil {
		return false
	}
	blocks, ok := parseContentBlocks(content)
	if !ok {
		return false
	}
	for _, b := range blocks {
		if b.ParentToolCallID == "" && b.Type == blockTypeCard && b.Name == cardNameAsk {
			return true
		}
	}
	return false
}

// settleExecutionStatus writes the run's terminal status.
//
// Always keyed on the execution row, never on the session: one session can hold
// many executions (a resumed run finishes a row its session already shares with
// the interrupted attempt and everything before it), so a session-wide UPDATE
// relabels history. ExecutionID is set by both callers, so there is no path
// where this has to fall back to the session-scoped form. Same reasoning as
// markExecutionRestartInterrupted.
func settleExecutionStatus(spec taskTurnSpec, status string) error {
	return UpdateExecutionStatusByID(spec.ExecutionID, status)
}

// settleTaskAttempt persists one attempt's output and classifies its outcome.
// An empty return means the turn ended cleanly.
func settleTaskAttempt(at *activeTurn, taskID int64, sessionID string,
	executor *SessionExecutor, eventCh <-chan ai.StreamEvent,
) string {
	if at.runResult.ReceivedTerminal {
		// Finalize persists blocks to DB, saves metadata and drains remaining
		// events — shared with the interactive paths so the persisted shape
		// cannot drift. It also updates at.runResult with the persisted MsgID and
		// blocks the completion path needs.
		return at.runTurnFinalize().AbnormalReason
	}
	// If the event channel closed without a terminal event (done/error), the CLI
	// process likely crashed or was killed (e.g. SIGKILL, OOM). Finalize is
	// skipped so the partial content is persisted and the orphaned row finalized
	// by hand, matching the historical behavior.
	slog.Warn(
		"task execution ended without terminal event (CLI process crashed?)",
		slog.Int64("task_id", taskID),
		slog.String("session_id", sessionID),
	)
	abandonTurn(executor, eventCh, sessionID, "", at.runResult.Blocks)
	r := at.runResult
	return classifyTurnAbnormality(r.CancelReason, r.ReceivedTerminal, r.Empty, r.Blocks)
}

// finishCancelledTask handles a task execution whose context was cancelled.
func (s *Scheduler) finishCancelledTask(spec taskTurnSpec, at *activeTurn) {
	sessionID := spec.SessionID
	task := spec.Task
	projectPath := spec.ProjectPath
	executionID := spec.ExecutionID
	executor := at.executor
	eventCh := at.eventCh
	slog.Info(
		"task execution cancelled",
		slog.Int64("task_id", task.ID),
		slog.String("session_id", sessionID),
	)
	_ = settleExecutionStatus(spec, statusCancelled)
	s.runningExecutions.Delete(sessionID)
	SetSessionRunning(sessionID, false, true)
	// Stop the client's stream FIRST: this event is what closes the
	// frontend's streaming bubble, and it must not wait behind the DB
	// work below (a busy write can take up to the busy_timeout).
	// Same wire value as statusCancelled; the client keys the closed
	// bubble on it either way.
	ws.EmitToSession(sessionID, ai.StreamEvent{Type: statusCancelled})
	// Persist any batched tool-call/context-state writes accumulated since
	// the last flush window, so the cancelled task's final content survives,
	// then finalize the orphaned streaming row since executor.Finalize() was
	// skipped. cancelReason="user": this is a user-initiated/graceful cancel
	// — suppress the misleading "Finalization failed, AI response may be
	// incomplete" warning block (the stream is truncated by intent, not by
	// a DB failure).
	//
	// This MUST run before emitTaskEvent. That event's response preview and
	// message id are read back out of the assistant row, and the row only
	// carries `cancelled:true` (and stops being a streaming row, which the
	// preview query filters out) once this has stamped it. Emitting first
	// made the notification describe the interrupted reply as if it had
	// finished normally.
	abandonTurn(executor, eventCh, sessionID, cancelReasonUser, at.runResult.Blocks)
	emitTaskEvent(fmt.Sprintf("%d", task.ID), statusCancelled, fmt.Sprintf("%d", executionID), sessionID, projectPath, task.Name)
	// Only update stats, not status — don't overwrite user-initiated pauses (ISS-013)
	UpdateTaskStats(task)
}

// finishFailedTask reports an execution that ended abnormally with no retry
// budget left.
func (s *Scheduler) finishFailedTask(spec taskTurnSpec) {
	sessionID := spec.SessionID
	task := spec.Task
	projectPath := spec.ProjectPath
	executionID := spec.ExecutionID
	_ = settleExecutionStatus(spec, statusFailed)
	s.runningExecutions.Delete(sessionID)
	SetSessionRunning(sessionID, false, true)
	ws.EmitToSession(sessionID, ai.StreamEvent{Type: "error", Error: "task execution ended unexpectedly"})
	emitTaskEvent(fmt.Sprintf("%d", task.ID), statusFailed, fmt.Sprintf("%d", executionID), sessionID, projectPath, task.Name)
	// Only update stats, not status — don't overwrite user-initiated pauses (ISS-013)
	UpdateTaskStats(task)
}

// runTaskTurns runs the AI turn(s) of one execution and writes the outcome.
//
// The local aliases inside are deliberate: this body was moved verbatim out of
// executeTask, and keeping the original names is what makes the split a pure
// move (no behavior change) instead of a rewrite.
func (s *Scheduler) runTaskTurns(ctx context.Context, spec taskTurnSpec) { //nolint:gocyclo // 多轮任务执行的顺序流程
	// The scheduler drives the two-phase turn API itself (runTurnStart + settle
	// or abandon), so it does NOT pass through runTurn — and it must NOT count
	// here either: the two callers already own the goroutine for the whole
	// execution, including the DB work that happens BEFORE this call (session,
	// execution row, request builder). Counting in both places would make one
	// execution look like two in-flight turns. See beginTurn and
	// Scheduler.executeTask.

	task := spec.Task
	projectPath := spec.ProjectPath
	backendName := spec.BackendName
	sessionID := spec.SessionID
	executionID := spec.ExecutionID
	triggerType := spec.TriggerType
	chatReq := spec.ChatReq
	effectiveModel := spec.ChatReq.Model
	effectiveThinking := spec.ChatReq.ThinkingEffort

	// Run the turn through the shared implementation. The scheduler emits its
	// own stream_start (its subscribers assert on the exact id), and it handles
	// the abort/terminal branches below itself because a task failure must also
	// update the execution row and emit task events — behavior the interactive
	// paths do not have.
	//
	// The turn is repeated when it ends abnormally (agent crash, empty reply,
	// backend error) and the user enabled auto-continue. The task prompt has
	// already been consumed by then, so a retry sends a localized "continue"
	// instead of re-running the task from scratch.
	//
	// Everything that belongs to the EXECUTION rather than to one attempt — the
	// session, the execution row, the registered cancel context and the
	// "running" event — is set up once above. Only the turn itself repeats, and
	// the execution row stays "running" across attempts: marking it failed
	// mid-retry would count the run as finished in the unread query and push a
	// notification for a task that is still going.
	// Turns of this execution: 1 = the first turn, later ones are either a
	// retry (after an abnormal end) or a nudge (the model asked the user a
	// question in an unattended run). Only retries consume the auto-continue
	// budget; a nudge turn does not.
	turns := 0
	retries := 0
	askNudges := 0
	nudgeNext := false
	for {
		turns++

		// Retries resume the existing CLI/ACP session instead of starting a
		// new one. The first attempt already persisted an assistant row, so
		// BuildChatRequest resolves resume=true and the agent keeps the context
		// it had built before it died. (For pi, `Resume && SessionID != ""`
		// outranks ScheduledExecution, so --no-session cannot discard it.)
		turnReq := chatReq
		switch {
		case nudgeNext:
			// Unattended run, yet the model wrote an ask card: nobody can
			// answer, so nudge it to decide on its own and carry on.
			nudgeNext = false
			turnReq = BuildChatRequest(UnattendedNudge, sessionID, projectPath, backendName,
				task.AgentID, effectiveModel, effectiveThinking, "", projectPath, false, WithUnattendedPrompt())
		case turns > 1:
			retries++
			// No unattended note here: a retry resumes the same session, whose
			// earlier turn already carried it (and the auto-continue prompt is
			// asserted verbatim by the retry tests).
			turnReq = BuildChatRequest(AutoContinuePrompt(), sessionID, projectPath, backendName,
				task.AgentID, effectiveModel, effectiveThinking, "", projectPath, false)
		}

		// The "running" event rides OnStarted rather than being emitted after this
		// call: runTurnStart's last step is the blocking event loop, so emitting it
		// afterwards sent "running" once the task had already finished (subscribers
		// saw started → completed with nothing in between). OnStarted fires after
		// the backend and placeholder exist but before the loop, so the event is
		// both truthful and correctly ordered. It also preserves ISS-128: a turn
		// that fails before starting never reaches the hook, so no "running" event
		// is emitted for it — only "failed".
		at := runTurnStart(TurnSpec{
			Ctx:         ctx,
			Mode:        ModeScheduled,
			ProjectPath: projectPath,
			BackendName: backendName,
			SessionID:   sessionID,
			AgentID:     task.AgentID,
			ChatReq:     turnReq,
			FileDir:     projectPath,
			TaskID:      task.ID,
			ExecutionID: executionID,
			TriggerType: triggerType,
			OnStarted: func() {
				// Only the first attempt announces "running". A retry is a
				// continuation of the same execution, so re-emitting would make
				// the task list flicker back into a state it never left.
				if turns == 1 {
					emitTaskEvent(fmt.Sprintf("%d", task.ID), "running", fmt.Sprintf("%d", executionID), sessionID, projectPath, task.Name)
				}
			},
		})

		// Backend creation / stream start failed. ISS-128: no "running" event may
		// be emitted for a task that fails before it starts, or the frontend shows a
		// running state that immediately fails. So the failure branch comes first
		// and emits only "failed". (OnStarted never ran in this case.)
		//
		// Deliberately never retried: these failures are deterministic (missing
		// binary, unusable working directory), so retrying could only spin.
		if !at.started() {
			at.release()
			slog.Error("failed to start task execution", slog.String("err", at.earlyFails.Err))
			_ = settleExecutionStatus(spec, statusFailed)
			SetSessionRunning(sessionID, false, true)
			ws.EmitToSession(sessionID, ai.StreamEvent{Type: "error", Error: "task execution failed"})
			emitTaskEvent(fmt.Sprintf("%d", task.ID), statusFailed, fmt.Sprintf("%d", executionID), sessionID, projectPath, task.Name)
			return
		}

		executor := at.executor
		eventCh := at.eventCh

		// If context was cancelled, mark execution as cancelled and update stats
		if ctx.Err() == context.Canceled {
			at.release()
			s.finishCancelledTask(spec, at)
			return
		}

		// The attempt is over. Persist what it produced, then classify the
		// outcome to decide whether to resume.
		abnormal := settleTaskAttempt(at, task.ID, sessionID, executor, eventCh)
		msgID := at.msgID
		at.release()

		// Clean finish — unless the model asked the user a question. A scheduled
		// run is unattended, so nobody can answer: nudge it to decide on its own
		// (bounded, same cap as the workflow node nudge) instead of treating a
		// question card as a finished run.
		if abnormal == "" {
			if askNudges < maxUnattendedAskNudges && msgID > 0 && messageHasAskCard(sessionID, msgID) {
				askNudges++
				nudgeNext = true
				continue
			}
			break
		}

		// Abnormal end. Resume it when the user opted in and the budget allows.
		// retries is the number of RETRIES already spent: turns counts turns
		// (the first turn is 1 and is not a retry), while max_retries counts
		// resumes. Passing turns here would spend one retry too few.
		//
		// shouldRetryTurn excludes permanent failures (an exhausted quota, a
		// signed-out agent): those fall straight through to the failure report
		// below instead of burning the retry budget on a request that cannot
		// succeed.
		if AutoContinueEnabled() && shouldRetryTurn(abnormal) && AutoContinueAttemptsAllowed(retries, model.ChatAutoContinueMaxRetries) {
			if autoContinueSleep(ctx, autoContinueDelay) && ctx.Err() == nil {
				// Close the failed turn's bubble before resuming, mirroring the
				// interactive runner. Without this per-turn boundary the live
				// preview's streaming bubble keeps its spinner until the whole
				// task's terminal `done`. at.msgID is the placeholder row the
				// finalize just wrote to (0 when the turn never opened one).
				emitTurnFinalize(sessionID, at.msgID)
				if _, err := PrepareAutoContinueNotice(sessionID, projectPath); err != nil {
					slog.Error("task auto-continue: failed to persist continue notice",
						slog.Int64("task_id", task.ID),
						slog.String("session_id", sessionID),
						slog.String("err", err.Error()))
				} else {
					slog.Info("task auto-continue: resuming abnormally terminated execution",
						slog.Int64("task_id", task.ID),
						slog.String("session_id", sessionID),
						slog.Int("attempt", turns),
						slog.String("reason", abnormal))
					continue
				}
			} else {
				slog.Info("task auto-continue: cancelled during delay",
					slog.Int64("task_id", task.ID),
					slog.String("session_id", sessionID),
					slog.Int("attempt", turns))
			}
		}

		// No retry available — report the failure.
		s.finishFailedTask(spec)
		return
	}

	// Mark execution as completed
	_ = settleExecutionStatus(spec, statusCompleted)

	// Remove from runningExecutions BEFORE emitting task_update event.
	// Without this, the frontend's loadTasks() (triggered by the WS event)
	// sees runningCount > 0 via GetRunningCounts(), causing the task list
	// to show "running" even though the execution is already completed.
	s.runningExecutions.Delete(sessionID)
	// defer also calls Delete — that's harmless (double-delete is a no-op)
	// and serves as a safety net for error/cancel paths.

	// Send terminal "done" event to WS chat_stream subscribers so that
	// useTaskExecStream (live preview) stops streaming. Without this,
	// the frontend stays in streaming state indefinitely.
	SetSessionRunning(sessionID, false, true) // skip event — we emit directly
	ws.EmitToSession(sessionID, ai.StreamEvent{Type: "done"})

	emitTaskEvent(fmt.Sprintf("%d", task.ID), statusCompleted, fmt.Sprintf("%d", executionID), sessionID, projectPath, task.Name)

	// Update task execution stats
	// Read current DB status to avoid overwriting user-initiated changes (e.g. pause).
	// See ISS-013: using task.Status (in-memory snapshot) can revert "paused" back to "active".
	newStatus := s.advanceTaskAfterRun(task, spec.CountRun)
	if task.IsEventTriggered() {
		slog.Info("event task execution completed",
			slog.Int64("task_id", task.ID),
			slog.String("session_id", sessionID))
		return
	}

	slog.Info(
		"task execution completed",
		slog.Int64("task_id", task.ID),
		slog.String("session_id", sessionID),
		slog.String("status", newStatus),
	)
}
