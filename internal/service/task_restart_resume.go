package service

import (
	"context"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/store"
)

// task_restart_resume.go resumes the scheduled-task executions a server restart
// cut short.
//
// It is the sibling of restart_resume.go, which deliberately handles only
// interactive sessions (chat + group). A task run is not a conversation: its
// unit of work is the task_executions row, and that row is what has to be
// carried across the restart. So this worker resumes at the EXECUTION level —
// same session, same execution row, same task — instead of inventing a new
// interactive turn.
//
// Why it has to exist at all: an event-triggered task (forge PR/issue, mail)
// consumes its trigger exactly once. A restart in the middle of the run fires
// nothing again, so without this the work is lost silently — the run shows as
// "cancelled" and nobody ever picks it back up. Cron tasks hit the same wall
// when the next tick is hours away.
//
// The trigger is EXACT, not a heuristic: CancelAllRunning (the graceful-shutdown
// path only) stamps restart_interrupted=1 on the row it is about to cancel. A
// user cancel, a timeout or an ordinary failure never sets it, so those runs are
// never resurrected.
//
// Like every "spend tokens without me asking" path this is gated on the
// auto-continue switch. It is deliberately NOT limited to one resume per run:
// the user asked for the same behavior interactive sessions have, and those
// resume again after every restart.

// StartTaskRestartResume resumes the task executions the previous process exit
// interrupted. Returns the execution ids it scheduled (nil when the feature is
// off or there was nothing to do) — the return value is what lets tests assert
// the gate without racing the goroutine.
func StartTaskRestartResume() []int64 {
	// The tasks master switch gates this too: a run interrupted by a restart
	// must not be resurrected while scheduled tasks are switched off. Clearing
	// the flags is deliberate — otherwise turning the switch on later would
	// replay a run from an older boot, which is exactly the "补跑" the switch
	// promises not to do.
	if !model.TasksEnabled {
		if ids := interruptedExecutionIDs(); len(ids) > 0 {
			clearInterruptedExecutions(ids)
			slog.Info("task restart resume: skipped, scheduled tasks are disabled",
				slog.Int("executions", len(ids)))
		}
		return nil
	}
	return startTaskRestartResume(defaultRestartResumeDelay, ResumeTaskExecution)
}

// startTaskRestartResume is the parameterized form: delay and the per-execution
// resume function are arguments rather than package state, so tests can drive it
// deterministically (same reasoning as startRestartResume).
func startTaskRestartResume(delay time.Duration, resume func(int64) error) []int64 {
	ids := interruptedExecutionIDs()
	if len(ids) == 0 {
		return nil
	}
	if !AutoContinueEnabled() {
		// Clear the flags even though nothing runs: they describe "interrupted
		// by the restart that just happened", and that restart is accounted for
		// now. Leaving them set would make a later switch-on resurrect a run
		// from an older boot.
		clearInterruptedExecutions(ids)
		slog.Info("task restart resume: skipped, auto-continue is disabled",
			slog.Int("executions", len(ids)))
		return nil
	}
	slog.Info("task restart resume: resuming interrupted executions",
		slog.Int("count", len(ids)),
		slog.Duration("delay", delay))
	go func() {
		time.Sleep(delay)
		for _, execID := range ids {
			// Checked per execution: a shutdown landing during the loop must
			// stop the remaining ones too (see startRestartResume for the
			// streaming-row consequence of claiming work after the drain).
			if IsShuttingDown() {
				slog.Info("task restart resume: aborted, server is shutting down",
					slog.Int64("execution", execID))
				return
			}
			resumeExecutionSafely(execID, resume)
		}
	}()
	return ids
}

// resumeExecutionSafely isolates one execution's resume behind a panic barrier.
// This chain runs in a bare goroutine seconds after startup against historical
// rows; an uncaught panic here would take down the whole process.
func resumeExecutionSafely(execID int64, resume func(int64) error) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("task restart resume: panic while resuming execution",
				slog.Int64("execution", execID),
				slog.Any("panic", r),
				slog.String("stack", string(debug.Stack())))
		}
	}()
	if err := resume(execID); err != nil {
		slog.Warn("task restart resume: execution not resumed",
			slog.Int64("execution", execID),
			slog.String("err", err.Error()))
	}
}

// interruptedExecutionIDs returns the executions the previous shutdown stamped
// as interrupted, oldest first.
func interruptedExecutionIDs() []int64 {
	if !store.DBReady() {
		return nil
	}
	rows, err := store.ReadDB().Query(
		"SELECT id FROM task_executions WHERE restart_interrupted = 1 ORDER BY id",
	)
	if err != nil {
		slog.Warn("task restart resume: could not scan interrupted executions",
			slog.String("err", err.Error()))
		return nil
	}
	defer func() { _ = rows.Close() }()

	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			continue
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		slog.Warn("task restart resume: scan was partial", slog.String("err", err.Error()))
	}
	return ids
}

// clearInterruptedExecutions drops the flags so a row is resumed at most once.
func clearInterruptedExecutions(ids []int64) {
	if len(ids) == 0 {
		return
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	if _, err := store.WriteExec(
		"UPDATE task_executions SET restart_interrupted = 0 WHERE id IN ("+placeholders+")", args...,
	); err != nil {
		slog.Warn("task restart resume: could not clear interrupted flags",
			slog.Int("executions", len(ids)),
			slog.String("err", err.Error()))
	}
}

// ResumeTaskExecution continues one interrupted execution through the global
// scheduler. Exported (and routed through GlobalScheduler) so the startup worker
// does not need to know how the scheduler is wired.
func ResumeTaskExecution(execID int64) error {
	if GlobalScheduler == nil {
		return nil
	}
	return GlobalScheduler.resumeExecution(execID)
}

// resumeTarget is an interrupted execution that passed every eligibility check
// and is ready to run again.
type resumeTarget struct {
	task        *model.ScheduledTask
	agent       *model.Agent
	sessionID   string
	triggerType string
}

// validateResumeTarget reads the row and answers "may this run continue?".
//
// Every rejection is a normal outcome (the user deleted the task, paused it, or
// removed the agent while the server was down), so it returns nil rather than an
// error and logs the reason once. It also consumes the restart marker: the
// interruption is accounted for at THIS startup whether or not the run resumes,
// which is what keeps a skipped row from being resurrected by a later restart.
func validateResumeTarget(execID int64) *resumeTarget {
	var (
		taskID      int64
		sessionID   string
		triggerType string
		flag        int
	)
	if err := store.ReadDB().QueryRow(
		"SELECT task_id, session_id, trigger_type, restart_interrupted FROM task_executions WHERE id = ?", execID,
	).Scan(&taskID, &sessionID, &triggerType, &flag); err != nil {
		return nil
	}
	if flag == 0 || sessionID == "" {
		return nil
	}
	clearInterruptedExecutions([]int64{execID})

	task, err := GetTaskByID(taskID)
	if err != nil {
		slog.Info("task restart resume: task no longer exists",
			slog.Int64("task_id", taskID), slog.Int64("execution", execID))
		return nil
	}
	if task.Status != taskStatusActive {
		// Paused, completed or deleted by the user while the server was down —
		// that decision outranks an automatic resume.
		slog.Info("task restart resume: task is not active",
			slog.Int64("task_id", task.ID), slog.String("status", task.Status))
		return nil
	}
	// A workflow task has no agent of its own and its execution is resumed by
	// the workflow plugin (StartRestartResume, keyed on
	// workflow_runs.restart_interrupted) — resuming it here would fail on the
	// missing agent and consume the flag. Skip quietly.
	if task.TargetKind == "workflow" {
		slog.Info("task restart resume: workflow task is resumed by the workflow plugin",
			slog.Int64("task_id", task.ID), slog.Int64("execution", execID))
		return nil
	}
	agent := model.GetAgent(task.AgentID)
	if agent == nil {
		slog.Info("task restart resume: agent not available",
			slog.Int64("task_id", task.ID), slog.String("agent_id", task.AgentID))
		return nil
	}
	// A session that was deleted (or archived) while the server was down has
	// nowhere to continue: resuming would stream into a row the user put away.
	var archived int
	if err := store.ReadDB().QueryRow(
		"SELECT archived FROM chat_sessions WHERE id = ?", sessionID,
	).Scan(&archived); err != nil || archived != 0 {
		slog.Info("task restart resume: session is gone or archived",
			slog.Int64("task_id", task.ID), slog.String("session_id", sessionID))
		return nil
	}
	return &resumeTarget{task: task, agent: agent, sessionID: sessionID, triggerType: triggerType}
}

// resumeAbandonReason is the cancel reason handed to FinalizeOrphanedMessages
// for the previous attempt's streaming row when a resumed run adopts the
// session. Anything but cancelReasonUser makes the finalizer stamp the partial
// reply as interrupted instead of asking the user to retry it by hand.
const resumeAbandonReason = "restart"

// resumeExecution continues a run that a restart cut short.
//
// The run is NOT replayed: the original prompt is already in the timeline and
// may have changed files. The agent is told the previous attempt was
// interrupted and asked to check the current state and carry on — the same
// instruction the interactive restart resume sends (RestartResumePrompt, NOT
// AutoContinuePrompt's bare "continue": a scheduled run may already have written
// half of its effects, so it must re-read the current state before acting).
//
// Everything that belongs to the run rather than to one attempt is preserved:
// the session (so the agent keeps its context), the execution row (so the task
// list shows one run instead of two) and the trigger type.
func (s *Scheduler) resumeExecution(execID int64) error {
	// The resumed run's counterpart of executeTask's beginTurn: everything from
	// here on (row updates, FinalizeOrphanedMessages, the resume notice, the
	// request builder and the turn itself) touches the DB, and it all runs on
	// this goroutine. Registered before runResumedExecution's recover, so the
	// count is still up while that recover writes the failed row (defers are
	// LIFO). See beginTurn.
	doneTurn := beginTurn()
	defer doneTurn()

	target := validateResumeTarget(execID)
	if target == nil {
		return nil
	}
	task, agent, sessionID, triggerType := target.task, target.agent, target.sessionID, target.triggerType

	// Claim the task so a cron tick or a fresh event cannot start a second run
	// while this one continues. Losing the claim means the task is already
	// running — that run supersedes the interrupted one.
	if _, loaded := s.taskRunning.LoadOrStore(task.ID, struct{}{}); loaded {
		slog.Info("task restart resume: task is already running",
			slog.Int64("task_id", task.ID))
		return nil
	}
	defer s.taskRunning.Delete(task.ID)

	// Put the row back to "running" before the turn starts, so the task list and
	// the unread query see one run in progress rather than a cancelled one.
	if _, err := store.WriteExec(
		"UPDATE task_executions SET status = 'running' WHERE id = ?", execID,
	); err != nil {
		return err
	}

	// Claim the session as running, exactly as executeTask does. Two things
	// depend on it and neither happens anywhere else on this path:
	//
	//   - the session registry now holds a context this run answers to, so the
	//     shutdown path can reach it again. A resumed run used to be claimed by
	//     nobody, so the NEXT restart could not cancel it: CancelAllRunning
	//     found no entry, wrote no restart marker, and the run stayed "running"
	//     in the DB with a dead goroutine — never resumed again.
	//   - losing the claim means something is already driving that session, and
	//     two turns writing to one session interleave their blocks.
	ctx, claimed := tryClaimSessionRun(sessionID)
	if !claimed {
		slog.Info("task restart resume: session is already running, leaving the interruption recorded",
			slog.Int64("task_id", task.ID),
			slog.String("session_id", sessionID))
		// The marker is deliberately NOT consumed: this run never got to
		// continue, so the interruption is still unaccounted for and the next
		// startup should try again. Undo the "running" write above so the row
		// keeps describing the interrupted run.
		if _, err := store.WriteExec(
			"UPDATE task_executions SET status = ?, restart_interrupted = 1 WHERE id = ?", statusCancelled, execID,
		); err != nil {
			slog.Warn("task restart resume: could not restore the interrupted marker",
				slog.Int64("execution", execID), slog.String("err", err.Error()))
		}
		return nil
	}
	// Own the claimed context: the run below gets cancelled exactly when someone
	// calls CancelSession / CancelAllRunning on this session, and the claim is
	// released (cancelling that context) when the run is over.
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	// Close the previous attempt's half-written reply before this attempt opens
	// its own row. The restart interrupted that attempt in the middle of a
	// stream, so its assistant row is still streaming=1; every "did this session
	// finish?" check reads those rows, and leaving one behind left a row that
	// nothing would ever close. The cancel path does the same thing in
	// abandonTurn — this path simply never ran it.
	//
	// AFTER the claim on purpose: finalizing closes whatever is streaming in the
	// session, and before the claim that could be the OTHER run's live row when
	// the claim is about to fail. Only the owner may close it.
	FinalizeOrphanedMessages(sessionID, resumeAbandonReason)
	// FinishClaimedSessionRun — not FinishSessionRun — so a run that retires
	// just before a fresh prompt claims the session does not cancel the new
	// owner's context.
	defer FinishClaimedSessionRun(ctx, sessionID)
	defer SetSessionRunning(sessionID, false, true)

	// Register the run so it shows as running for this task — in the task list
	// AND, more importantly, in CancelAllRunning's sweep. Without this entry a
	// shutdown finds nothing to cancel for a resumed run: it wrote no restart
	// marker, so the run was left "running" in the DB with a dead goroutine and
	// never came back. executeTask registers exactly the same shape.
	//
	// Keyed by session id like every AI-phase entry (executeTask does the same);
	// CancelExecution looks it up by that key.
	running := &RunningExecution{
		ID:          sessionID,
		TaskID:      task.ID,
		CancelFunc:  cancelRun,
		StartedAt:   time.Now(),
		TriggerType: triggerType,
		Phase:       RunningPhaseAI,
		ExecID:      execID,
	}
	s.runningExecutions.Store(sessionID, running)
	defer s.runningExecutions.Delete(sessionID)

	s.runResumedExecution(runCtx, execID, task, agent, sessionID, triggerType)
	return nil
}

// runResumedExecution is the body that continues an interrupted execution. It
// runs INSIDE the session claim taken by resumeExecution, which is what makes
// the run cancellable by the shutdown path and keeps a second turn off the
// session while this one is in flight.
func (s *Scheduler) runResumedExecution(ctx context.Context, execID int64, task *model.ScheduledTask,
	agent *model.Agent, sessionID, triggerType string,
) {
	// Killed ≠ cancelled, and resumeExecution did not check: closing the
	// previous process may have left the claim cancelled before this body even
	// started (claimRelease runs after the body returns).
	if ctx.Err() != nil {
		slog.Info("task restart resume: aborted before starting, server is shutting down",
			slog.Int64("execution", execID))
		return
	}

	defer func() {
		if r := recover(); r != nil {
			slog.Error("task restart resume: panic during resumed run",
				slog.Int64("task_id", task.ID),
				slog.String("session_id", sessionID),
				slog.Any("panic", r),
				slog.String("stack", string(debug.Stack())))
			_ = UpdateExecutionStatusByID(execID, statusFailed)
		}
	}()

	// Same rule as a fresh task run (see Scheduler.executeTask): an agent with no
	// backend stops here instead of resuming under a hard-coded "codebuddy". The
	// execution row is put back to failed so the run is not left claiming to be
	// in progress; a paused-on-restart row with this shape would otherwise
	// retry forever.
	backendName := agent.Backend
	if backendName == "" {
		slog.Error(
			"task restart resume: agent has no backend, aborting",
			slog.String("agent_id", agent.ID),
			slog.Int64("task_id", task.ID),
			slog.Int64("execution", execID),
		)
		_ = UpdateExecutionStatusByID(execID, statusFailed)
		return
	}
	// A scheduled run has nobody to approve permission requests; the session
	// already carries this flag, but re-asserting it costs one UPDATE and keeps
	// the resumed run from blocking on a prompt nobody will answer.
	if agent.SupportsACP() {
		if err := UpdateSessionAutoApprove(sessionID, true); err != nil {
			slog.Warn("task restart resume: failed to enable auto-approve",
				slog.String("session_id", sessionID), slog.String("err", err.Error()))
		}
	}

	// One row for the user ("the run was interrupted, continuing"), the
	// imperative instruction goes to the agent as the turn's prompt and is never
	// persisted — the same split restart_resume.go makes.
	notice := RestartResumeNotice()
	if msgID, err := AddSystemMessage(task.ProjectPath, sessionID, notice); err != nil {
		slog.Warn("task restart resume: failed to write the resume notice",
			slog.String("session_id", sessionID), slog.String("err", err.Error()))
	} else {
		emitGroupSystemMessage(sessionID, msgID, notice)
	}

	userModel := GetLatestUserModel(task.AgentID, task.ProjectPath)
	effectiveModel := userModel
	if effectiveModel == "" {
		effectiveModel = agent.DefaultModelID()
	}
	effectiveThinking := EffectiveThinkingEffortForModel(agent, effectiveModel, agent.SupportsACP())

	req := BuildChatRequest(
		RestartResumePrompt(), sessionID, task.ProjectPath, backendName, task.AgentID,
		effectiveModel, effectiveThinking, "", task.ProjectPath, false,
		WithUnattendedPrompt(),
	)
	// BuildChatRequest is the interactive builder; a resumed task run is still a
	// scheduled execution (pi's --no-session and the prompt layers key on it).
	req.ScheduledExecution = true

	slog.Info("task restart resume: resuming execution",
		slog.Int64("task_id", task.ID),
		slog.Int64("execution", execID),
		slog.String("session_id", sessionID),
		slog.String("name", task.Name))

	s.runTaskTurns(ctx, taskTurnSpec{
		Task:        task,
		ProjectPath: task.ProjectPath,
		BackendName: backendName,
		SessionID:   sessionID,
		ExecutionID: execID,
		// The run keeps the trigger it started with: the continuation is the same
		// execution, and the timeline notice already says why it was resumed.
		TriggerType: triggerType,
		ChatReq:     req,
		// The interrupted attempt already counted as a run (UpdateTaskStats on
		// the cancel path); this turn finishes that same run.
		CountRun: false,
	})
}
