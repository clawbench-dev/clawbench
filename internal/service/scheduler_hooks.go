package service

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/store"
)

// WorkflowTaskRequest is what the workflow plugin needs to start a run from a
// scheduled task. The scheduler owns the task row and the execution ledger;
// the plugin owns the workflow engine, so the two meet here instead of the
// engine moving into internal/service (which would break the layering rule that
// service only holds session runtime).
type WorkflowTaskRequest struct {
	TaskID      int64
	TaskName    string
	ProjectPath string
	WorkflowID  string
	Input       string
	TriggerType string
}

// WorkflowTaskStart is the result of starting one workflow run: the run id, its
// visible session id, and a cancel func wired to the scheduler's context.
type WorkflowTaskStart struct {
	RunID     string
	SessionID string
	Cancel    func()
}

// WorkflowTaskRunner starts a workflow run. It must create the run row and its
// run session, then return immediately; the engine continues in the background.
// Set by the workflow plugin from its init(), because the scheduler starts
// before plugins register their routes.
var WorkflowTaskRunner func(ctx context.Context, req WorkflowTaskRequest) (WorkflowTaskStart, error)

// SetWorkflowTaskRunner installs the plugin hook. Called once at process start.
func SetWorkflowTaskRunner(fn func(ctx context.Context, req WorkflowTaskRequest) (WorkflowTaskStart, error)) {
	WorkflowTaskRunner = fn
}

// HasActiveWorkflowRun reports whether this task already has an unfinished
// workflow run. taskRunning is an in-memory flag released when executeTask
// returns, and a workflow trigger returns as soon as the run is created, so the
// old LoadOrStore check cannot answer this question.
func HasActiveWorkflowRun(taskID int64) bool {
	var n int
	err := store.ReadDB().QueryRow(
		`SELECT COUNT(*) FROM workflow_runs
		 WHERE trigger_ref = ? AND status IN ('pending','running','waiting_input','waiting_approval')`,
		fmt.Sprintf("%d", taskID),
	).Scan(&n)
	if err != nil {
		// Fail closed: starting a second run is worse than skipping a tick.
		slog.Warn("workflow task: active-run check failed", slog.Int64("task_id", taskID), slog.String("err", err.Error()))
		return true
	}
	return n > 0
}

// SettleWorkflowTaskRun finishes the task execution linked to a workflow run.
// The plugin calls it when the run reaches a terminal state; the scheduler is
// not waiting, so this is the only place the execution row and the task
// notification are settled.
func SettleWorkflowTaskRun(runID, status, errMsg string) {
	var execID, taskID int64
	var sessionID string
	err := store.ReadDB().QueryRow(
		`SELECT id, task_id, session_id FROM task_executions
		 WHERE workflow_run_id = ? ORDER BY id DESC LIMIT 1`, runID,
	).Scan(&execID, &taskID, &sessionID)
	if err != nil {
		slog.Warn("workflow task: execution row not found", slog.String("run_id", runID), slog.String("err", err.Error()))
		return
	}
	if _, err := store.WriteExec(`UPDATE task_executions SET status = ? WHERE id = ?`, status, execID); err != nil {
		slog.Warn("workflow task: failed to settle execution", slog.Int64("execution_id", execID), slog.String("err", err.Error()))
	}
	if GlobalScheduler != nil {
		GlobalScheduler.runningExecutions.Delete(fmt.Sprintf("%d", execID))
	}
	var name, projectPath string
	_ = store.ReadDB().QueryRow(
		`SELECT t.name, COALESCE(p.path, '') FROM scheduled_tasks t
		 LEFT JOIN projects p ON p.id = t.project_id WHERE t.id = ?`, taskID,
	).Scan(&name, &projectPath)
	if errMsg != "" {
		slog.Warn("workflow task finished with error",
			slog.Int64("task_id", taskID), slog.String("run_id", runID), slog.String("status", status), slog.String("err", errMsg))
	}
	emitTaskEvent(fmt.Sprintf("%d", taskID), status, fmt.Sprintf("%d", execID), sessionID, projectPath, name)
}

// startWorkflowTask is the scheduler-side half of a workflow trigger. It records
// the execution row, asks the plugin to create the run, links the two, and
// returns without waiting for the run to finish.
func (s *Scheduler) startWorkflowTask(ctx context.Context, task *model.ScheduledTask, projectPath, triggerType string) {
	if WorkflowTaskRunner == nil {
		// The plugin registers from init(), but a build without it (tests,
		// nofrp-style variants) must still be honest rather than silently
		// dropping the tick.
		s.recordWorkflowTriggerFailure(task, triggerType, "workflow module is not ready")
		return
	}
	if HasActiveWorkflowRun(task.ID) {
		slog.Info("workflow task skipped: previous run is still active", slog.Int64("task_id", task.ID))
		return
	}

	execID, err := AddTaskExecutionWithStatus(task.ID, "", triggerType, "running")
	if err != nil {
		slog.Error("workflow task: failed to create execution row", slog.Int64("task_id", task.ID), slog.String("err", err.Error()))
		return
	}

	start, err := WorkflowTaskRunner(ctx, WorkflowTaskRequest{
		TaskID:      task.ID,
		TaskName:    task.Name,
		ProjectPath: projectPath,
		WorkflowID:  task.WorkflowID,
		Input:       task.Prompt,
		TriggerType: triggerType,
	})
	if err != nil {
		_, _ = store.WriteExec(`UPDATE task_executions SET status = ? WHERE id = ?`, statusFailed, execID)
		emitTaskEvent(fmt.Sprintf("%d", task.ID), statusFailed, fmt.Sprintf("%d", execID), "", projectPath, task.Name)
		slog.Error("workflow task: start failed", slog.Int64("task_id", task.ID), slog.String("err", err.Error()))
		s.advanceTaskAfterRun(task, true)
		return
	}

	if _, err := store.WriteExec(
		`UPDATE task_executions SET session_id = ?, workflow_run_id = ? WHERE id = ?`,
		start.SessionID, start.RunID, execID,
	); err != nil {
		slog.Warn("workflow task: failed to link execution", slog.Int64("execution_id", execID), slog.String("err", err.Error()))
	}
	if start.Cancel != nil {
		s.runningExecutions.Store(fmt.Sprintf("%d", execID), &RunningExecution{
			ID:          fmt.Sprintf("%d", execID),
			TaskID:      task.ID,
			CancelFunc:  start.Cancel,
			StartedAt:   time.Now(),
			TriggerType: triggerType,
			Phase:       RunningPhaseAI,
			ExecID:      execID,
		})
	}
	emitTaskEvent(fmt.Sprintf("%d", task.ID), "running", fmt.Sprintf("%d", execID), start.SessionID, projectPath, task.Name)
	s.advanceTaskAfterRun(task, true)
}

func (s *Scheduler) recordWorkflowTriggerFailure(task *model.ScheduledTask, triggerType, msg string) {
	execID, err := AddTaskExecutionWithStatus(task.ID, "", triggerType, statusFailed)
	if err != nil {
		slog.Error("workflow task: failed to record failure", slog.Int64("task_id", task.ID), slog.String("err", err.Error()))
		return
	}
	// The execution row exists (the error path returned above), so its id is
	// always the event's execution reference.
	execIDArg := fmt.Sprintf("%d", execID)
	emitTaskEvent(fmt.Sprintf("%d", task.ID), statusFailed, execIDArg, "", "", task.Name)
	slog.Error("workflow task not started", slog.Int64("task_id", task.ID), slog.String("reason", msg))
	s.advanceTaskAfterRun(task, true)
}
