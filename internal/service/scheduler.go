//nolint:govet,goconst,rowserrcheck // shadowed err is acceptable in sequential blocks; status strings are domain constants; legacy store.ReadDB().Query pattern
package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"clawbench/internal/store"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/push"
	"clawbench/internal/summarize"
	"clawbench/internal/ws"

	"github.com/robfig/cron/v3"
)

// GlobalScheduler is the singleton scheduler instance, set during startup.
var GlobalScheduler *Scheduler

// MessageSourceScheduled marks a chat_history row produced by a scheduled run
// posted into an existing conversation ("in-chat" mode). Stored in
// chat_history.source and carried on the user_message event so the bubble can
// say where it came from, instead of looking like something the user typed.
const MessageSourceScheduled = "scheduled"

// Running execution phases. A task run goes through "script" (the optional
// pre-AI shell script) before "ai" (the AI turn). Only "ai" counts as a
// user-visible run.
const (
	RunningPhaseScript = "script"
	RunningPhaseAI     = "ai"
)

// RunningExecution tracks a currently executing task instance.
type RunningExecution struct {
	ID          string
	TaskID      int64
	CancelFunc  context.CancelFunc
	StartedAt   time.Time
	TriggerType string // "auto" | "manual"
	// Phase is RunningPhaseScript or RunningPhaseAI.
	Phase string
	// ExecID is the task_executions row id this run owns (0 when unknown).
	// It is the only unambiguous handle on the row: ID is the session id for
	// the AI phase, and a session accumulates one execution per run, so
	// anything that has to touch "this run's row" must use ExecID.
	ExecID int64
}

// ErrTasksDisabled is returned by manual triggers while the tasks master switch
// is off. Handlers map it to a 409 so the client can show "feature disabled"
// instead of a generic internal error.
var ErrTasksDisabled = errors.New("scheduled tasks are disabled")

// Scheduler manages cron-scheduled AI tasks.
type Scheduler struct {
	cron              *cron.Cron
	entries           map[int64]cron.EntryID // task ID -> cron entry ID
	mu                sync.Mutex
	runningExecutions sync.Map // key: executionID, value: *RunningExecution
	taskRunning       sync.Map // key: taskID (int64), value: struct{}{} — atomic check-and-set to prevent duplicate executions (ISS-187)
	// disabled is the tasks master switch. Read on every trigger (cron, event,
	// mail, manual) and at the top of executeTask, so a run that was already
	// queued when the switch went off still refuses to start.
	//
	// Default false, NOT derived from config, because tests build a Scheduler
	// directly and expect triggers to work without starting it.
	disabled atomic.Bool
	// timezone is the IANA zone cron expressions are interpreted in ("" = the
	// server's local zone). Guarded by mu. It is applied by prefixing each
	// expression with CRON_TZ= at registration, so changing it re-registers the
	// entries instead of recreating the cron instance.
	timezone string
}

// SetEnabled starts or stops task execution according to the master switch.
//
// Turning it OFF stops the cron scheduler, cancels every running execution and
// discards queued forge events. Turning it back ON restarts cron, which
// recomputes every entry's next activation from "now" — robfig/cron does that
// on Start — so runs missed while the switch was off are NOT replayed.
//
// Idempotent: a repeated call with the same value does nothing, so the PATCH
// path and any other caller can both apply the config without fighting.
func (s *Scheduler) SetEnabled(enabled bool) {
	if s == nil {
		return
	}
	if enabled {
		if !s.disabled.Swap(false) {
			return
		}
		s.cron.Start()
		slog.Info("scheduler enabled")
		return
	}
	if s.disabled.Swap(true) {
		return
	}
	s.cron.Stop()
	// Deliberately NOT CancelAllRunning: that marks executions
	// restart_interrupted so the NEXT process resumes them. A run cancelled by
	// the switch must not come back after a restart ("恢复后不补跑").
	s.cancelAllRunning(false)
	DiscardQueuedForgeEvents()
	slog.Info("scheduler disabled: running executions cancelled, queued events discarded")
}

// TasksDisabled reports whether task execution is currently switched off.
func (s *Scheduler) TasksDisabled() bool {
	return s == nil || s.disabled.Load()
}

// SetTimezone changes the zone cron expressions are interpreted in and
// re-registers every cron task under it. An empty zone means the server's local
// zone. An unknown zone is rejected and leaves the current zone untouched.
//
// The zone is applied by prefixing each expression with `CRON_TZ=`, which the
// standard parser understands; that keeps the change to "remove + add entries"
// instead of rebuilding the cron instance (and its ID bookkeeping).
func (s *Scheduler) SetTimezone(zone string) error {
	if s == nil {
		return nil
	}
	zone = strings.TrimSpace(zone)
	if zone != "" {
		if _, err := time.LoadLocation(zone); err != nil {
			return fmt.Errorf("unknown timezone %q: %w", zone, err)
		}
	}

	// Load before taking the lock: GetTasks does database IO and holding mu
	// across it would block every trigger.
	tasks, err := GetTasks("")
	if err != nil {
		return fmt.Errorf("load tasks for timezone change: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timezone == zone {
		return nil
	}
	// Startup calls this BEFORE LoadTasksFromDB, when nothing is registered
	// yet. Re-registering here would make the loader add every task a second
	// time, so an empty scheduler only records the zone; new registrations pick
	// it up through cronSpec.
	if len(s.entries) == 0 {
		s.timezone = zone
		return nil
	}

	// Two phases, because the old shape (remove, then add, per task) turned a
	// single bad expression into a permanently dead job: the entry was gone but
	// the row stayed `active`, and nothing re-registers an active task — so the
	// user saw a task that never runs again until they edited it by hand.
	//
	// Phase 1 parses every expression under the NEW zone without touching the
	// cron instance. registerTaskLocked ignores cronSpec, so its own validation
	// cannot catch a broken `CRON_TZ=`/`TZ=` prefix — that only shows up in the
	// effective spec. Parsing here makes the whole switch all-or-nothing for
	// validation failures.
	prevZone := s.timezone
	s.timezone = zone
	type pendingReg struct {
		task     *model.ScheduledTask
		schedule cron.Schedule
	}
	pending := make([]pendingReg, 0, len(s.entries))
	var invalid []string
	for i := range tasks {
		task := &tasks[i]
		if task.Status != "active" || task.HasEventSource() {
			continue
		}
		schedule, perr := cron.ParseStandard(s.cronSpec(task.CronExpr))
		if perr != nil {
			invalid = append(invalid, fmt.Sprintf("task %d (%q): %v", task.ID, task.CronExpr, perr))
			continue
		}
		pending = append(pending, pendingReg{task: task, schedule: schedule})
	}
	if len(invalid) > 0 {
		// Nothing was removed yet, so every task keeps running on its previous
		// entry — under the OLD zone, which is still the honest description of
		// how they will fire.
		s.timezone = prevZone
		return fmt.Errorf("timezone %q rejected, tasks left on the previous zone: %s",
			zone, strings.Join(invalid, "; "))
	}

	for id, entryID := range s.entries {
		s.cron.Remove(entryID)
		delete(s.entries, id)
	}
	for _, p := range pending {
		task := p.task
		entryID := s.cron.Schedule(p.schedule, s.cronJob(task))
		s.entries[task.ID] = entryID
		// Keep the stored next_run_at in step with the new zone: the history
		// list shows it directly, and a stale value would look like the change
		// did nothing until the next tick.
		if next := p.schedule.Next(time.Now()); !next.IsZero() {
			_, _ = store.WriteExec(
				"UPDATE scheduled_tasks SET next_run_at = ? WHERE id = ?", next, task.ID,
			)
		}
	}
	slog.Info("scheduler timezone updated", slog.String("timezone", zone),
		slog.Int("re_registered", len(pending)))
	return nil
}

// cronSpec applies the scheduler's zone to a cron expression. A task that
// already carries its own TZ=/CRON_TZ= prefix keeps it (the task's explicit
// choice wins over the global setting).
func (s *Scheduler) cronSpec(expr string) string {
	if s.timezone == "" {
		return expr
	}
	trimmed := strings.TrimSpace(expr)
	if strings.HasPrefix(trimmed, "TZ=") || strings.HasPrefix(trimmed, "CRON_TZ=") {
		return expr
	}
	return "CRON_TZ=" + s.timezone + " " + expr
}

// NewScheduler creates a new Scheduler instance.
func NewScheduler() *Scheduler {
	return &Scheduler{
		cron:    cron.New(),
		entries: make(map[int64]cron.EntryID),
	}
}

// Start begins the cron scheduler.
func (s *Scheduler) Start() {
	s.cron.Start()
	slog.Info("scheduler started")
}

// Stop halts the cron scheduler.
func (s *Scheduler) Stop() {
	s.cron.Stop()
	slog.Info("scheduler stopped")
}

// GetRunningExecutions returns the running execution views for a specific task.
// All phases are returned so the UI can show a script-phase row too.
func (s *Scheduler) GetRunningExecutions(taskID int64) []model.RunningExecutionView {
	var result []model.RunningExecutionView
	s.runningExecutions.Range(func(key, value any) bool {
		exec, ok := value.(*RunningExecution) // ISS-280: check type assertion
		if !ok || exec == nil {
			slog.Warn("unexpected type in runningExecutions, deleting entry", slog.Any("key", key), slog.Any("value", value))
			s.runningExecutions.Delete(key)
			return true
		}
		if exec.TaskID == taskID {
			result = append(result, model.RunningExecutionView{
				ID:          exec.ID,
				StartedAt:   exec.StartedAt,
				TriggerType: exec.TriggerType,
				Phase:       exec.Phase,
			})
		}
		return true
	})
	return result
}

// GetRunningCounts returns a map of taskID -> running execution count.
//
// Only "ai"-phase entries are counted. The script phase runs before the AI
// call and is not a user-visible task run: if it were counted, the frontend's
// useTaskTab.loadTasks would see runningCount go 0 -> 1 -> 0 and fire a false
// "task completed" toast for a run that produced nothing.
func (s *Scheduler) GetRunningCounts() map[int64]int {
	counts := make(map[int64]int)
	s.runningExecutions.Range(func(key, value any) bool {
		exec, ok := value.(*RunningExecution) // ISS-280: check type assertion
		if !ok || exec == nil {
			slog.Warn("unexpected type in runningExecutions, deleting entry", slog.Any("key", key), slog.Any("value", value))
			s.runningExecutions.Delete(key)
			return true
		}
		if exec.Phase == RunningPhaseAI {
			counts[exec.TaskID]++
		}
		return true
	})
	return counts
}

// HasRunningExecutions checks if a task has any running executions.
func (s *Scheduler) HasRunningExecutions(taskID int64) bool {
	found := false
	s.runningExecutions.Range(func(key, value any) bool {
		v, ok := value.(*RunningExecution) // ISS-280: check type assertion
		if !ok || v == nil {
			slog.Warn("unexpected type in runningExecutions, deleting entry", slog.Any("key", key), slog.Any("value", value))
			s.runningExecutions.Delete(key)
			return true
		}
		if v.TaskID == taskID {
			found = true
			return false
		}
		return true
	})
	return found
}

// MarkTaskRunning atomically marks a task as running. Used for testing to simulate
// a running task without actually executing the AI backend.
func (s *Scheduler) MarkTaskRunning(taskID int64) {
	s.taskRunning.Store(taskID, struct{}{})
}

// AddRunningExecution adds a RunningExecution entry to the in-memory map.
// Used for testing running execution management without spawning a CLI backend.
// The cancelFunc is called when CancelExecution or CancelAllExecutions is invoked.
func (s *Scheduler) AddRunningExecution(exec *RunningExecution) {
	s.runningExecutions.Store(exec.ID, exec)
}

// RemoveRunningExecution removes a RunningExecution entry from the in-memory map.
// Used for testing cleanup.
func (s *Scheduler) RemoveRunningExecution(execID string) {
	s.runningExecutions.Delete(execID)
}

// TriggerTaskLoadOrStore exposes taskRunning.LoadOrStore for testing.
// Returns (value, loaded) where loaded=true means the task was already marked running.
func (s *Scheduler) TriggerTaskLoadOrStore(taskID int64) (any, bool) {
	return s.taskRunning.LoadOrStore(taskID, struct{}{})
}

// TaskCount returns the number of registered cron tasks.
func (s *Scheduler) TaskCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

// UnmarkTaskRunning removes the running flag for a task. Used for testing cleanup.
func (s *Scheduler) UnmarkTaskRunning(taskID int64) {
	s.taskRunning.Delete(taskID)
}

// CancelExecution cancels a specific running execution by its ID.
// Returns error if the execution is not found or already finished.
func (s *Scheduler) CancelExecution(executionID string) error {
	val, ok := s.runningExecutions.Load(executionID)
	if !ok {
		return fmt.Errorf("execution not found: %s", executionID)
	}
	exec, ok := val.(*RunningExecution) // ISS-280: check type assertion
	if !ok || exec == nil {
		s.runningExecutions.Delete(executionID)
		return fmt.Errorf("invalid execution entry: %s", executionID)
	}
	exec.CancelFunc()
	slog.Info(
		"cancelled running execution",
		slog.String("exec_id", executionID),
		slog.Int64("task_id", exec.TaskID),
	)
	return nil
}

// CancelAllExecutions cancels all running executions for a specific task.
func (s *Scheduler) CancelAllExecutions(taskID int64) {
	s.runningExecutions.Range(func(key, value any) bool {
		exec, ok := value.(*RunningExecution) // ISS-280: check type assertion
		if !ok || exec == nil {
			slog.Warn("unexpected type in runningExecutions, deleting entry", slog.Any("key", key))
			s.runningExecutions.Delete(key)
			return true
		}
		if exec.TaskID == taskID {
			exec.CancelFunc()
			slog.Info(
				"cancelled running execution for task",
				slog.String("exec_id", exec.ID),
				slog.Int64("task_id", taskID),
			)
		}
		return true
	})
}

// CancelAllRunning cancels every running execution across all tasks. Called by
// the graceful-shutdown path so scheduled-task executors can run Finalize
// (streaming=0 + final content) before the DB closes — without it, a long-
// running CLI task would keep streaming into a DB that is about to close.
func (s *Scheduler) CancelAllRunning() {
	s.cancelAllRunning(true)
}

// cancelAllRunning is the shared implementation. markRestartInterrupted is true
// only for the graceful-shutdown path: those runs SHOULD be picked up by the
// next process, while a run cancelled by turning the tasks switch off must not
// be replayed.
func (s *Scheduler) cancelAllRunning(markRestartInterrupted bool) {
	if s == nil {
		return
	}
	s.runningExecutions.Range(func(key, value any) bool {
		exec, ok := value.(*RunningExecution)
		if !ok || exec == nil {
			slog.Warn("unexpected type in runningExecutions, deleting entry", slog.Any("key", key))
			s.runningExecutions.Delete(key)
			return true
		}
		exec.CancelFunc()
		// Only the AI phase owns a resumable execution row. A script-phase entry
		// is keyed "script-<id>" and has not written a row yet, so marking it
		// would update nothing; its run is re-evaluated on the next tick anyway.
		if markRestartInterrupted && exec.Phase == RunningPhaseAI {
			// ExecID == 0 means AddTaskExecution failed for this run, so there is
			// no row to flag. Say so: the alternative is a run that silently
			// neither resumes nor explains why.
			if exec.ExecID <= 0 {
				slog.Warn("cannot mark execution as restart-interrupted: no execution row",
					slog.String("session_id", exec.ID), slog.Int64("task_id", exec.TaskID))
			}
			markExecutionRestartInterrupted(exec.ExecID)
		}
		slog.Info(
			"cancelled running execution",
			slog.String("exec_id", exec.ID),
			slog.Int64("task_id", exec.TaskID),
			slog.Bool("restart_resume", markRestartInterrupted),
		)
		return true
	})
}

// markExecutionRestartInterrupted records that THIS execution was cut short by
// the graceful shutdown, so the next process can pick it up again.
//
// Keyed on the row's own primary key, NOT on session_id: one session can hold
// many executions over its life, so a session-wide UPDATE stamped every past
// run of that session as interrupted — and the startup resume then woke them
// all up again, re-running work that had already finished.
//
// The caller passes RunningExecution.ExecID, NOT RunningExecution.ID: for the
// AI phase ID holds the SESSION id (see executeTask), and binding that into an
// int64 would mark nothing at all.
//
// Written to the DB rather than to the RunningExecution struct on purpose: the
// executor goroutine reads that struct concurrently (a plain field would be a
// data race), and the row is the only thing both processes share.
func markExecutionRestartInterrupted(execID int64) {
	if execID <= 0 {
		return
	}
	if _, err := store.WriteExec(
		"UPDATE task_executions SET restart_interrupted = 1 WHERE id = ?", execID,
	); err != nil {
		slog.Warn(
			"failed to mark execution as restart-interrupted",
			slog.Int64("execution", execID),
			slog.String("err", err.Error()),
		)
	}
}

// LoadTasksFromDB loads active tasks from the database and registers them.
// If projectPath is empty, loads tasks from all projects.
func (s *Scheduler) LoadTasksFromDB(projectPath string) error {
	// Clean up zombie executions: on restart, any execution still marked as
	// "running" in the DB is a zombie (the in-memory runningExecutions map is
	// empty, so no CLI process is actually alive for it). Mark them as "failed".
	s.cleanZombieExecutions()

	tasks, err := GetTasks(projectPath)
	if err != nil {
		return err
	}
	for i := range tasks {
		task := &tasks[i]
		if task.Status != "active" {
			continue
		}
		// Event-triggered tasks (forge events, new mail, webhooks) are never
		// registered with cron: they are driven at dispatch time. Skipping them
		// here prevents a failed cron registration on every startup.
		if task.HasEventSource() {
			continue
		}
		// Validate agent_id against loaded agents. A workflow task has no agent
		// of its own (each node carries one), so it must not be skipped here.
		if task.TargetKind != "workflow" && !model.HasAgent(task.AgentID) {
			// Skip registration but do NOT pause — the agent may not be loaded yet
			// (e.g., if agents haven't been loaded yet). The task stays active in DB and
			// will be registered on next restart when agents are available.
			// Runtime validation in executeTask() handles genuinely invalid agents.
			slog.Warn(
				"skipping task with unavailable agent_id",
				slog.Int64("task_id", task.ID),
				slog.String("name", task.Name),
				slog.String("agent_id", task.AgentID),
			)
			continue
		}
		// Detect missed executions: if next_run_at is in the past, the server
		// was likely down when the cron should have fired.
		if task.NextRunAt != nil && task.NextRunAt.Before(time.Now()) {
			slog.Warn(
				"detected missed scheduled execution",
				slog.Int64("task_id", task.ID),
				slog.String("name", task.Name),
				slog.Time("missed_run", *task.NextRunAt),
			)
		}
		if err := s.registerTask(task); err != nil {
			slog.Warn(
				"failed to register task on load",
				slog.Int64("task_id", task.ID),
				slog.String("err", err.Error()),
			)
		}
	}
	return nil
}

// cleanZombieExecutions marks all "running" executions as "failed".
// Called on startup when no in-memory state exists — any DB row still
// marked "running" belongs to a CLI process that died with the previous
// server instance.
func (s *Scheduler) cleanZombieExecutions() {
	result, err := store.WriteExec("UPDATE task_executions SET status = 'failed' WHERE status = 'running'")
	if err != nil {
		slog.Error("failed to clean zombie executions", slog.String("err", err.Error()))
		return
	}
	if n, _ := result.RowsAffected(); n > 0 {
		slog.Info(
			"cleaned up zombie task executions",
			slog.Int64("count", n),
		)
	}
}

// AddTask creates a new task, persists it, and registers it with cron.
func (s *Scheduler) AddTask(task *model.ScheduledTask) error {
	now := time.Now()
	task.CreatedAt = now
	task.UpdatedAt = now
	task.Status = "active"

	// Event-triggered tasks have no cron schedule: they are driven by forge
	// events. Validating their event configuration replaces cron parsing, and
	// they are never registered with the cron scheduler.
	if task.HasEventSource() {
		if err := validateTaskTrigger(task); err != nil {
			return err
		}
		if err := insertTask(task); err != nil {
			return err
		}
		return nil
	}

	// Calculate next run time
	schedule, err := cron.ParseStandard(s.cronSpec(task.CronExpr))
	if err != nil {
		return fmt.Errorf("invalid cron expression: %w", err)
	}
	nextRun := schedule.Next(now)
	task.NextRunAt = &nextRun

	// Persist to database (auto-increment ID)
	if err := insertTask(task); err != nil {
		return err
	}

	// Register with cron
	return s.registerTask(task)
}

// RemoveTask removes a task from cron and hard-deletes it from the database.
// Also archives associated chat sessions and removes task_executions rows.
func (s *Scheduler) RemoveTask(id int64) {
	s.mu.Lock()
	if entryID, ok := s.entries[id]; ok {
		s.cron.Remove(entryID)
		delete(s.entries, id)
	}
	s.mu.Unlock()

	// Cascade: archive associated chat sessions
	rows, err := store.ReadDB().Query(`
		SELECT te.session_id, COALESCE(p.path, ''), cs.backend
		FROM task_executions te
		JOIN chat_sessions cs ON cs.id = te.session_id
		LEFT JOIN projects p ON p.id = cs.project_id
		WHERE te.task_id = ?`, id)
	if err != nil {
		slog.Error(
			"failed to query sessions for task removal",
			slog.Int64("task_id", id),
			slog.String("err", err.Error()),
		)
	} else {
		defer func() { _ = rows.Close() }()
		// Collect all sessions first before updating (avoids deadlock with SetMaxOpenConns(1))
		type sessionInfo struct {
			sessionID   string
			projectPath string
			backend     string
		}
		var sessions []sessionInfo
		for rows.Next() {
			var si sessionInfo
			if rows.Scan(&si.sessionID, &si.projectPath, &si.backend) == nil {
				sessions = append(sessions, si)
			}
		}
		// Now archive each session
		for _, si := range sessions {
			if err := ArchiveSession(si.projectPath, si.backend, si.sessionID); err != nil {
				slog.Error(
					"failed to archive session during task removal",
					slog.String("session_id", si.sessionID),
					slog.String("err", err.Error()),
				)
			}
		}
	}

	// Delete task_executions rows
	_, _ = store.WriteExec("DELETE FROM task_executions WHERE task_id = ?", id)

	// Hard-delete the task
	_, _ = store.WriteExec("DELETE FROM scheduled_tasks WHERE id = ?", id)
}

// PauseTask removes a task from cron but keeps it in the database as paused.
func (s *Scheduler) PauseTask(id int64) {
	s.mu.Lock()
	if entryID, ok := s.entries[id]; ok {
		s.cron.Remove(entryID)
		delete(s.entries, id)
	}
	s.mu.Unlock()

	// Clear next_run_at so a paused task no longer shows a stale "next run"
	// time in the UI. It is recomputed on ResumeTask (or the next manual trigger).
	_, _ = store.WriteExec("UPDATE scheduled_tasks SET status = 'paused', next_run_at = NULL, updated_at = CURRENT_TIMESTAMP WHERE id = ?", id)
}

// ResumeTask re-registers a paused task with cron.
func (s *Scheduler) ResumeTask(id int64) error {
	task, err := GetTaskByID(id)
	if err != nil {
		return err
	}
	if task.Status != "paused" {
		return fmt.Errorf("task is not paused")
	}

	// Event-source tasks (forge events, mail, webhooks) have no cron entry to
	// restore; flipping the status back to active is enough (the dispatcher
	// reads status from the DB).
	if task.HasEventSource() {
		_, _ = store.WriteExec("UPDATE scheduled_tasks SET status = 'active', updated_at = CURRENT_TIMESTAMP WHERE id = ?", id)
		task.Status = "active"
		return nil
	}

	schedule, err := cron.ParseStandard(task.CronExpr)
	if err != nil {
		return fmt.Errorf("invalid cron expression: %w", err)
	}
	nextRun := schedule.Next(time.Now())

	_, _ = store.WriteExec("UPDATE scheduled_tasks SET status = 'active', next_run_at = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?", nextRun, id)
	task.Status = "active"

	return s.registerTask(task)
}

// TriggerTask runs a task immediately in a background goroutine, regardless of its status.
func (s *Scheduler) TriggerTask(id int64) error {
	if s.TasksDisabled() {
		return ErrTasksDisabled
	}
	task, err := GetTaskByID(id)
	if err != nil {
		return fmt.Errorf("task not found: %w", err)
	}
	// Atomically check-and-set task running flag (ISS-187).
	if _, loaded := s.taskRunning.LoadOrStore(id, struct{}{}); loaded {
		return fmt.Errorf("task %d already has a running execution", id)
	}
	go s.executeTask(task, task.ProjectPath, sourceManual, nil, nil, nil)
	return nil
}

// triggerTaskWithContext runs an event-triggered task synchronously, attaching
// the forge event context to its prompt. It blocks until the execution finishes
// so the caller's event queue drains strictly in order.
//
// It returns false when the task could not be started because another run
// (cron, manual, or a previous event) holds the running flag. The caller must
// requeue the event in that case — dropping it would lose the event, which is
// the bug this whole queue exists to avoid.
func (s *Scheduler) triggerTaskWithContext(id int64, triggerType string, ec EventContext) bool {
	// Switched off: consume the event instead of retrying it. Returning false
	// would make the forge queue hold it and retry for minutes, and replaying
	// it after the switch comes back would be exactly the "补跑" we must not do.
	if s.TasksDisabled() {
		slog.Debug("event task suppressed: tasks are disabled", slog.Int64("task_id", id))
		return true
	}
	task, err := GetTaskByID(id)
	if err != nil {
		slog.Warn("event task not found", slog.Int64("task_id", id), slog.String("err", err.Error()))
		return true // nothing to retry: the task is gone
	}
	if _, loaded := s.taskRunning.LoadOrStore(id, struct{}{}); loaded {
		slog.Info("event task deferred: already running", slog.Int64("task_id", id))
		return false
	}
	s.executeTask(task, task.ProjectPath, triggerType, &ec, nil, nil)
	return true
}

// TriggerTaskWithMailContext starts an email-triggered run in the background.
//
// Unlike the forge path it does NOT block: mail has no cross-event ordering
// requirement, and a run takes minutes — blocking the sync worker on it would
// stall the next folder. It returns false when the task is already running so
// the caller can release its dedupe claim and retry on the next sync.
func (s *Scheduler) TriggerTaskWithMailContext(id int64, mc MailEventContext) bool {
	// Same reasoning as triggerTaskWithContext: consume, never retry, never
	// replay after the switch comes back.
	if s.TasksDisabled() {
		slog.Debug("mail task suppressed: tasks are disabled", slog.Int64("task_id", id))
		return true
	}
	task, err := GetTaskByID(id)
	if err != nil {
		slog.Warn("mail task not found", slog.Int64("task_id", id), slog.String("err", err.Error()))
		return true // nothing to retry: the task is gone
	}
	if _, loaded := s.taskRunning.LoadOrStore(id, struct{}{}); loaded {
		slog.Info("mail task deferred: already running", slog.Int64("task_id", id))
		return false
	}
	go s.executeTask(task, task.ProjectPath, "email", nil, &mc, nil)
	return true
}

// UpdateTask updates an existing task's configuration and re-registers if needed.
func (s *Scheduler) UpdateTask(task *model.ScheduledTask) error {
	// Update timestamp
	task.UpdatedAt = time.Now()

	// Event-triggered tasks carry no cron schedule. Validate the event
	// configuration and drop any stale cron entry (a task may have been switched
	// from cron to event), then persist.
	if task.HasEventSource() {
		if err := validateTaskTrigger(task); err != nil {
			return err
		}
		s.mu.Lock()
		if entryID, ok := s.entries[task.ID]; ok {
			s.cron.Remove(entryID)
			delete(s.entries, task.ID)
		}
		s.mu.Unlock()
		task.NextRunAt = nil
		return updateTask(task)
	}

	// Recalculate next run time if cron expression changed
	schedule, err := cron.ParseStandard(task.CronExpr)
	if err != nil {
		return fmt.Errorf("invalid cron expression: %w", err)
	}
	nextRun := schedule.Next(time.Now())
	task.NextRunAt = &nextRun

	// If task is active (or reactivated from completed), remove old cron entry and re-register atomically
	if task.Status == "active" {
		s.mu.Lock()
		if entryID, ok := s.entries[task.ID]; ok {
			s.cron.Remove(entryID)
			delete(s.entries, task.ID)
		}
		// Re-register while holding lock to ensure atomicity
		if err := s.registerTaskLocked(task); err != nil {
			s.mu.Unlock()
			return fmt.Errorf("failed to re-register task: %w", err)
		}
		s.mu.Unlock()
	} else if task.Status != "active" {
		// Remove from cron if task is not active (completed/paused)
		s.mu.Lock()
		if entryID, ok := s.entries[task.ID]; ok {
			s.cron.Remove(entryID)
			delete(s.entries, task.ID)
		}
		s.mu.Unlock()
	}

	// Persist to database
	if err := updateTask(task); err != nil {
		return err
	}

	slog.Info(
		"updated task",
		slog.Int64("task_id", task.ID),
		slog.String("name", task.Name),
		slog.String("status", task.Status),
	)
	return nil
}

// Forge event subscription keys.
//
// An event is identified by BOTH the item kind and the transition, so "a new
// issue" and "a new PR" are distinct triggers. Keys are "<kind>.<transition>",
// e.g. "issue.opened", "pr.merged". Tasks stored before the split carried the
// bare transition ("opened"); those are rewritten once by the startup DB
// migration MigrateForgeEventKeys, so the matcher only knows this vocabulary.
const (
	forgeEventKindIssue = "issue"
	forgeEventKindPR    = "pr"
)

// forgeEventTransitions lists the subscribable transitions per kind. merged is
// PR-only: an issue has no merge, so offering issue.merged would create a
// trigger that can never fire.
var forgeEventTransitions = map[string][]string{
	forgeEventKindIssue: {"opened", "closed", "reopened", "commented"},
	forgeEventKindPR:    {"opened", "closed", "merged", "reopened", "commented"},
}

// forgeRepoTargetedTransitions are events that belong to the REPOSITORY rather
// than to an issue or PR.
//
// A pipeline run is not attached to any item: it is triggered by a push to a
// branch, a tag, or a schedule, none of which is an issue or a PR. Scoping it
// under a kind would be a lie — it would render as "PR #0" and imply the run
// belongs to a change request. These are therefore subscribed with the BARE
// key (e.g. "pipeline_done") and matched only against the bare key.
var forgeRepoTargetedTransitions = []string{"pipeline_done"}

// forgeEventKey builds the canonical kind-scoped subscription key.
func forgeEventKey(kind, transition string) string { return kind + "." + transition }

// validForgeEventTypes is the set of event types an event task may subscribe to:
// every kind-scoped key, plus the repository-targeted events (bare by design —
// a pipeline run belongs to no issue or PR).
var validForgeEventTypes = func() map[string]bool {
	out := make(map[string]bool)
	for kind, transitions := range forgeEventTransitions {
		for _, tr := range transitions {
			out[forgeEventKey(kind, tr)] = true
		}
	}
	for _, tr := range forgeRepoTargetedTransitions {
		out[tr] = true
	}
	return out
}()

// OfferedForgeEventTypesForTest exposes the offered vocabulary so a test can
// assert exactly which keys the UI presents.
func OfferedForgeEventTypesForTest() []string {
	out := make([]string, 0)
	for kind, transitions := range forgeEventTransitions {
		for _, tr := range transitions {
			out = append(out, forgeEventKey(kind, tr))
		}
	}
	// Repository-targeted events are offered in their bare form.
	out = append(out, forgeRepoTargetedTransitions...)
	return out
}

// ValidateEventSubscription checks a comma-separated event subscription. It is
// exported so the HTTP layer can reject a bad configuration as a 400 before
// AddTask/UpdateTask would turn it into a 500.
func ValidateEventSubscription(eventTypes string) error {
	types := model.SplitEventTypes(eventTypes)
	if len(types) == 0 {
		return fmt.Errorf("event task must subscribe to at least one event type")
	}
	for _, t := range types {
		if !validForgeEventTypes[t] {
			return fmt.Errorf("unknown event type %q", t)
		}
	}
	return nil
}

// validateEventTask checks an event-triggered task's configuration. It replaces
// cron-expression validation for event tasks.
func validateEventTask(task *model.ScheduledTask) error {
	return ValidateEventSubscription(task.EventTypes)
}

// validateTaskTrigger dispatches to the validator for the task's trigger kind.
// Cron tasks need no validation here: their cron expression is parsed by the
// caller, which reports the more specific error.
func validateTaskTrigger(task *model.ScheduledTask) error {
	switch {
	case task.IsEventTriggered():
		return validateEventTask(task)
	case task.IsEmailTriggered():
		return validateEmailTask(task)
	case task.IsWebhookTriggered():
		return validateWebhookTask(task)
	default:
		return nil
	}
}

// registerTask adds a task's cron job to the scheduler.
func (s *Scheduler) registerTask(task *model.ScheduledTask) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.registerTaskLocked(task)
}

// registerTaskLocked adds a task's cron job to the scheduler.
// The caller must hold s.mu lock.
func (s *Scheduler) registerTaskLocked(task *model.ScheduledTask) error {
	// Event-triggered tasks have no cron entry: they are matched against forge
	// events at dispatch time, so registering them here would fail cron parsing.
	if task.HasEventSource() {
		return nil
	}
	schedule, err := cron.ParseStandard(task.CronExpr)
	if err != nil {
		return fmt.Errorf("invalid cron expression: %w", err)
	}

	// Capture task by value for the closure
	taskID := task.ID

	entryID := s.cron.Schedule(schedule, s.cronJob(task))

	// Lock is already held by caller
	s.entries[taskID] = entryID

	slog.Info(
		"registered cron task",
		slog.Int64("task_id", taskID),
		slog.String("cron", task.CronExpr),
	)
	return nil
}

// cronJob builds the job closure for one task.
//
// Shared by registerTaskLocked and SetTimezone's re-registration, so the two
// cannot drift: a task that survives a timezone change must keep exactly the
// trigger semantics it had before (DB reload, single-flight claim, "auto"
// trigger type). Duplicating the body is how a re-registered task silently
// loses one of them.
func (s *Scheduler) cronJob(task *model.ScheduledTask) cron.Job {
	taskID := task.ID
	projectPath := task.ProjectPath
	return cron.FuncJob(func() {
		// Reload task from DB to get latest state
		current, err := GetTaskByID(taskID)
		if err != nil || current.Status != "active" {
			return
		}
		// Atomically check-and-set task running flag to prevent duplicate
		// executions from concurrent cron ticks (ISS-187).
		// LoadOrStore returns (value, loaded) — if loaded=true, another tick
		// already claimed this task.
		if _, loaded := s.taskRunning.LoadOrStore(taskID, struct{}{}); loaded {
			slog.Info(
				"skipping cron trigger: task already running",
				slog.Int64("task_id", taskID),
			)
			return
		}
		s.executeTask(current, projectPath, sourceAuto, nil, nil, nil)
	})
}

// UpdateTaskStats increments run_count and updates last_run_at for a task.
// It does NOT update the status column — status changes must be handled
// separately to avoid overwriting user-initiated state changes (e.g. pause).
// See ISS-013.
func UpdateTaskStats(task *model.ScheduledTask) {
	now := time.Now()
	_, _ = store.WriteExec("UPDATE scheduled_tasks SET last_run_at = ?, run_count = run_count + 1, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		now, task.ID)
}

// emitTaskEvent broadcasts a task_update event to connected clients.
func emitTaskEvent(taskID, status, executionID, sessionID, projectPath, taskName string) {
	data := &ws.TaskUpdateData{
		TaskID:      taskID,
		Status:      status,
		ExecutionID: executionID,
		SessionID:   sessionID,
		ProjectPath: projectPath,
	}
	// For completed/failed/cancelled tasks, include session title (task name) and response preview
	var responsePreviewRaw string
	var messageID int64
	if status == "completed" || status == "cancelled" || status == "failed" {
		if taskName != "" {
			data.SessionTitle = taskName
		}
		if sessionID != "" {
			responsePreviewRaw, messageID = getExecutionResponsePreviewWithMessageID(executionID, sessionID)
			data.ResponsePreview = responsePreviewRaw
			data.MessageID = messageID
			if responsePreviewRaw != "" {
				data.ResponsePreviewPlain = truncatePreview(summarize.StripMarkdown(responsePreviewRaw))
			}
			data.LastUserMessage, data.LastUserHasFiles = GetLastUserMessageMeta(context.Background(), sessionID)
			data.AgentID = store.GetSessionAgentID(sessionID)
		}
	}
	// For running tasks, include task name as session title
	if status == "running" && taskName != "" {
		data.SessionTitle = taskName
	}

	// One event id shared by the record and the broadcast, so a re-emitted task
	// event is deduped by the notifications table's UNIQUE event_id (the same
	// identity pending_events uses).
	eventID := ws.GenerateEventID()

	// The success/failure toggles decide whether this run produces a
	// NOTIFICATION (center row + push + IM). The WS broadcast below still
	// happens: the task list and dock badge are driven by it, and muting
	// notifications must not freeze the UI. "running" and "cancelled" are not
	// success or failure and are never muted here.
	notify := taskNotificationsAllowed(status)

	// Notification-center log. Deliberately BEFORE the mgr == nil guard: the log
	// records what happened, which does not depend on a WS manager existing.
	// Independent of the push_mode gate below too: that decides whether to
	// PUSH, this decides whether to RECORD. A user with push disabled still
	// wants the task history.
	if notify {
		RecordTaskNotification(eventID, taskID, status, executionID, sessionID, projectPath, taskName, data)
	}

	mgr := ws.GetManager()
	if mgr == nil {
		return
	}
	msg := ws.ServerMessage{
		Type:  ws.MessageTypeEvent,
		ID:    eventID,
		Event: "task_update",
		Data:  data,
	}
	// Write-ahead: persist before broadcast so event log has no gaps
	// Skip when push_mode is "disabled" — no notifications desired
	if notify && model.ConfigInstance.PushMode != model.PushModeDisabled {
		StoreNotifiableEvent(msg)
	}
	mgr.BroadcastEvent(msg)

	if notify {
		pushTaskEventToIM(msg.ID, taskID, status, data.SessionTitle, responsePreviewRaw, data.ProjectPath)
	}
}

// getExecutionResponsePreviewWithMessageID reads the preview of the reply the
// execution is pinned to.
//
// Deliberately NOT the session's newest assistant message: an in-chat run shares
// the conversation with the user's own turns, so "newest" can be a message this
// run never produced — the same mismatch that made a history row render another
// run's answer. The history query reads this same pin, which is what keeps the
// notification and the history row describing one reply.
//
// No fallback when the pin is absent: an execution with no pin produced no reply
// this system can name, and falling back to the session would reintroduce the
// mismatch (a failed run's notification would quote the user's last chat reply).
func getExecutionResponsePreviewWithMessageID(executionID, sessionID string) (string, int64) {
	execID, err := strconv.ParseInt(executionID, 10, 64)
	if err != nil || execID <= 0 {
		return "", 0
	}
	var messageID int64
	if err := store.ReadDB().QueryRow(
		"SELECT message_id FROM task_executions WHERE id = ?", execID,
	).Scan(&messageID); err != nil || messageID <= 0 {
		return "", 0
	}
	var content string
	if err := store.ReadDB().QueryRow(
		"SELECT content FROM chat_history WHERE id = ?", messageID,
	).Scan(&content); err != nil {
		return "", messageID
	}
	var stored struct {
		Blocks []model.ContentBlock `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(content), &stored); err != nil {
		return "", messageID
	}
	return extractPreviewFromBlocksRaw(sessionID, stored.Blocks), messageID
}

// taskNotificationsAllowed reports whether this task status may produce a
// notification. Only success and failure are configurable; every other status
// (running, cancelled) keeps its existing behavior.
func taskNotificationsAllowed(status string) bool {
	switch status {
	case statusCompleted:
		return model.FeaturePolicy.TasksNotifyOnSuccess
	case statusFailed:
		return model.FeaturePolicy.TasksNotifyOnFailure
	default:
		return true
	}
}

// pushTaskEventToIM forwards a task event to whichever IM backend is running.
//
// Extracted from emitTaskEvent: the three-way backend dispatch pushed that
// function over the cyclomatic-complexity limit, and this chain is mechanical
// (try each backend, drop the pending event on the first success).
func pushTaskEventToIM(eventID, taskID, status, taskName, responsePreviewRaw, projectPath string) {
	// Pass raw (untruncated) preview — each backend applies its own limit.
	// If push succeeds, remove from pending_events to avoid duplicate
	// Android notification when the app comes back online.
	if push.TaskEvent(taskID, status, taskName, responsePreviewRaw, projectPath) {
		_ = DeletePendingEvent(eventID)
	}
}

// abandonTurn tears down a scheduled turn that will NOT be finalized normally:
// it flushes the batched writes accumulated since the last window, finalizes the
// streaming row left behind, unregisters the executor, and drains the event
// channel so the producer goroutine can exit.
//
// cancelReason is forwarded to FinalizeOrphanedMessages; passing "user" for a
// user-initiated cancel suppresses the misleading "Finalization failed, AI
// response may be incomplete" warning block, because that truncation was
// intentional rather than a DB failure.
//
// produced is the turn's accumulated blocks. The orphan finalize below persists
// them into the streaming placeholder, and this is the only chance to pin the
// execution to that row: Finalize never ran, so its MsgID is still 0. Without
// the pin a cancelled or crashed run shows "no text output" in the history
// while the conversation plainly holds its partial answer.
//
// The background drain is not optional: parser sends are not context-aware, so
// a producer that fills the channel with no consumer would block forever and
// leak the goroutine along with the agent process.
func abandonTurn(executor *SessionExecutor, eventCh <-chan ai.StreamEvent, sessionID, cancelReason string, produced []model.ContentBlock) {
	executor.flushStreamingMessage()
	// Drain BEFORE finalizing so the turn's last metadata (usage/credit) is
	// captured, then persist it. The producer emits a metadata event for a
	// cancelled ACP prompt AFTER the executor's event loop has already exited
	// on ctx.Done (see ACPConn.emitCancelledTurnUsage), so this drain is the
	// only reader it ever has on this path.
	//
	// Discarding the events (the previous `for range eventCh {}`) dropped the
	// cancelled turn's tokens and cost, leaving every cancelled scheduled task
	// with an all-zero metadata row — the same defect the interactive cancel
	// path had, and the reason /api/tasks showed no usage for cancelled runs.
	executor.drainAndPersistCancelledMetadata(eventCh)
	FinalizeOrphanedMessages(sessionID, cancelReason)
	executor.unregisterActiveStream()
	// The placeholder is where the partial reply was just written; it is also
	// the row id the turn would have reported had it reached Finalize.
	pinExecutionReply(executor.cfg.ExecutionID, executor.cfg.StreamingMessageID, produced)
}

// executeTask runs a task by invoking the AI backend and inserting
// the result as an assistant message in the original session.
//
// eventCtx, when non-nil, carries the forge event that triggered this run: its
// variables are rendered into the prompt and its payload is persisted on the
// execution record for traceability.
// triggerContextBlock returns the read-only block prepended to a task prompt
// for the trigger that fired it, plus the URL/summary persisted on the
// execution row. Empty block means the trigger injects no context (cron /
// manual runs).
func triggerContextBlock(mailCtx *MailEventContext, eventCtx *EventContext, webhookCtx *WebhookEventContext) (block, url, summary string) {
	switch {
	case mailCtx != nil:
		block = RenderMailEventContext(*mailCtx)
		return block, mailCtx.URL, block
	case eventCtx != nil:
		block = RenderEventContext(*eventCtx)
		return block, eventCtx.URL, block
	case webhookCtx != nil:
		block = RenderWebhookEventContext(*webhookCtx)
		return block, webhookCtx.URL, block
	}
	return "", "", ""
}

// renderTriggerPrompt returns the task's prompt with the trigger's template
// placeholders substituted (NOT including the context block — that is prepended
// by the caller so placeholders can never expand the injected body).
func renderTriggerPrompt(task *model.ScheduledTask, mailCtx *MailEventContext, webhookCtx *WebhookEventContext) string {
	switch {
	case mailCtx != nil:
		return applyMailTemplateVars(task.Prompt, *mailCtx)
	case webhookCtx != nil:
		return applyWebhookTemplateVars(task.Prompt, *webhookCtx)
	}
	return task.Prompt
}

func (s *Scheduler) executeTask(task *model.ScheduledTask, projectPath string, triggerType string, eventCtx *EventContext, mailCtx *MailEventContext, webhookCtx *WebhookEventContext) { //nolint:gocognit,gocyclo // task execution with session lifecycle
	// Counted from the FIRST statement, not from the runTurn boundary inside
	// runTaskTurns: before a turn exists this body creates the session, writes
	// the execution row, builds the chat request (BuildStandaloneTaskRequest
	// reads the session's history) and registers the cancel context. That is the
	// same pre-turn window LaunchSessionExecution counts its goroutine for, and
	// a fixture that restored the global handles inside it had nothing to wait
	// on. See beginTurn.
	//
	// All three trigger paths (manual / mail goroutines, the event drain and the
	// cron tick, the last two calling this synchronously) own this execution for
	// its whole life, so there is exactly one count per execution: runTaskTurns
	// deliberately does NOT count again.
	doneTurn := beginTurn()
	defer doneTurn()

	// Ensure taskRunning flag is always cleaned up, even on early-return
	// paths (agent not found, session creation failure, backend creation failure).
	// Without this, the task is permanently stuck — no future execution possible (ISS-303).
	defer s.taskRunning.Delete(task.ID)

	// A run that was already queued (manual goroutine, event drain) when the
	// switch went off must not start. The deferred delete above releases the
	// per-task flag so the task is usable again once the switch comes back.
	if s.TasksDisabled() {
		slog.Info("task run skipped: tasks are disabled", slog.Int64("task_id", task.ID))
		return
	}

	// The context is hoisted to the top because the optional pre-AI script and
	// the AI turn share it: cancelling the run (CancelExecution /
	// CancelAllExecutions / graceful shutdown) must terminate whichever phase
	// is active, including a script still running before the session exists.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// A workflow task has no agent of its own: the nodes carry their own. Skip
	// the agent/backend checks for it (they would PauseTask on the empty
	// agent_id), run the same pre-AI gate below, and branch after it. The
	// branch must stay before the AI path because GetAgent runs before the
	// gate — putting the branch after the gate would never be reached.
	isWorkflow := task.TargetKind == "workflow"
	var agent *model.Agent
	var backendName string
	if !isWorkflow {
		agent = model.GetAgent(task.AgentID)
		if agent == nil {
			slog.Error(
				"agent not found for task, pausing",
				slog.String("agent_id", task.AgentID),
				slog.Int64("task_id", task.ID),
				slog.String("name", task.Name),
			)
			s.PauseTask(task.ID)
			return
		}

		// An agent with no backend cannot run a turn: the backend name selects the
		// AI implementation, the session row's backend column and every per-backend
		// branch downstream. This used to fall back to a literal "codebuddy", which
		// silently ran the task under an unrelated backend and wrote the resulting
		// session under that name — the failure then looked like a codebuddy bug.
		// Such a row should not exist; if it does, stop and say so.
		backendName = agent.Backend
		if backendName == "" {
			slog.Error(
				"task run aborted: agent has no backend",
				slog.String("agent_id", agent.ID),
				slog.Int64("task_id", task.ID),
				slog.String("name", task.Name),
			)
			s.PauseTask(task.ID)
			return
		}
	}

	// ── Pre-AI gating script phase ───────────────────────────────────────
	// An optional script runs BEFORE the session/AI as a gate: exit code 0
	// opens it and the AI turn runs, anything else (non-zero, timeout) closes
	// it and the run is skipped without spawning a session.
	//
	// Every trigger kind can carry one. For an email task it runs after the
	// account/folder/substring gates and the dedupe claim, so a gate-closed
	// message is judged exactly once; for a forge event it runs after the
	// subscription match and queueing. The trigger's own fields are handed to
	// the script through the environment (see gateScriptInput), so a script can
	// make decisions the substring gates cannot express.
	//
	// The script's result is always persisted on the execution row (exit code,
	// stdout, stderr) so the run's history can show what the gate saw, and its
	// output is substituted into the prompt through the template variables.
	var scriptRes *ScriptResult
	if task.Script != "" {
		// Register the script as a cancellable running execution so a user
		// cancel reaches the script's context (CancelExecution looks up by the
		// map key, hence the synthetic "script-<id>" id — there is no session
		// to key on yet). Phase "script" keeps it out of GetRunningCounts.
		//
		// Deliberately NO task_update event here. A "running" task_update is a
		// user-visible notification (browser notification; DingTalk/Feishu
		// "任务已启动"), and a gated run must not announce itself before the
		// gate has decided. The script row is still discoverable through
		// GetRunningExecutions (GET /api/tasks/{id}) for the UI to label it.
		scriptExecID := fmt.Sprintf("script-%d", task.ID)
		s.runningExecutions.Store(scriptExecID, &RunningExecution{
			ID:          scriptExecID,
			TaskID:      task.ID,
			CancelFunc:  cancel,
			StartedAt:   time.Now(),
			TriggerType: triggerType,
			Phase:       RunningPhaseScript,
		})

		res := runGateScript(ctx, task, projectPath, mailCtx, eventCtx, webhookCtx)
		s.runningExecutions.Delete(scriptExecID)
		scriptRes = &res

		// The gate is closed for anything but a clean exit 0, and for a cancel.
		if res.Outcome != ScriptSucceeded {
			status := "skipped"
			if res.Outcome == ScriptCanceled {
				status = "cancelled"
			}
			// No session exists, so the execution row carries an empty
			// session_id (AddTaskExecutionWithStatus allows it).
			execID, err := AddTaskExecutionWithStatus(task.ID, "", triggerType, status)
			if err != nil {
				slog.Error("failed to record script-gated execution",
					slog.Int64("task_id", task.ID), slog.String("err", err.Error()))
			} else if err := SetTaskExecutionScriptResult(execID, res); err != nil {
				slog.Warn("failed to persist script result",
					slog.Int64("execution_id", execID), slog.String("err", err.Error()))
			}
			// A script that keeps failing closes the gate on every tick: the
			// task advances its schedule and increments run_count while doing
			// nothing visible (a skipped run is a deliberate no-op and emits no
			// event). Without this warning that failure mode is silent, so log
			// a distinct signal once the streak reaches the threshold.
			maybeWarnPersistentScriptGateFailure(task, res)
			s.finishScriptOnlyRun(task, status)
			if status == "cancelled" {
				// When the row was not written, execID is 0: emitting "0" would
				// make the notification deep-link to a non-existent execution.
				// An empty id tells the client there is nothing to open.
				execIDArg := ""
				if err == nil {
					execIDArg = fmt.Sprintf("%d", execID)
				}
				emitTaskEvent(fmt.Sprintf("%d", task.ID), "cancelled", execIDArg, "", projectPath, task.Name)
			}
			// A gate-closed run emits nothing: it is a deliberate no-op.
			return
		}
	}

	// Workflow tasks: the gate above has passed, so create the run and return.
	// The run continues in the plugin's engine; SettleWorkflowTaskRun settles
	// the execution row and the notification when it ends.
	//
	// The workflow's input is the SAME rendered prompt the prompt path would
	// have used: the trigger context block and the substituted placeholders are
	// what the run is about. Passing the raw task.Prompt dropped the request
	// body (and the mail/forge context) on the floor for workflow tasks.
	if isWorkflow {
		input := renderTriggerPrompt(task, mailCtx, webhookCtx)
		if block, _, _ := triggerContextBlock(mailCtx, eventCtx, webhookCtx); block != "" {
			input = block + "\n\n" + input
		}
		s.startWorkflowTask(ctx, task, projectPath, triggerType, input)
		return
	}

	// Where this run's conversation comes from: an existing conversation the
	// task is bound to ("in-chat" mode) or a fresh ⏰ session per run.
	//
	// An in-chat run uses the CONVERSATION's backend and agent, not the task's
	// stored ones: a turn resumes the agent-side session that conversation was
	// created with, so running it under a different agent would fail to resume
	// or fork the context. The task form keeps the two in sync; this is the
	// runtime guarantee that they cannot drift.
	inChat := task.TargetSessionID != ""
	var sessionID string
	if inChat {
		sid, sessBackend, sessAgent, rerr := resolveInChatTargetSession(task, projectPath)
		if rerr != nil {
			// The binding is broken (conversation deleted, moved to another
			// project, or no longer a plain conversation). Record the run so the
			// task page shows why nothing happened, instead of leaving the user
			// wondering whether the task fired at all.
			slog.Error(
				"in-chat task run aborted: target session unusable",
				slog.Int64("task_id", task.ID),
				slog.String("target_session_id", task.TargetSessionID),
				slog.String("err", rerr.Error()),
			)
			execID, aerr := AddTaskExecutionWithStatus(task.ID, "", triggerType, statusFailed)
			if aerr != nil {
				slog.Error("failed to record aborted in-chat execution", slog.String("err", aerr.Error()))
			}
			execIDArg := ""
			if aerr == nil {
				execIDArg = fmt.Sprintf("%d", execID)
			}
			emitTaskEvent(fmt.Sprintf("%d", task.ID), statusFailed, execIDArg, "", projectPath, task.Name)
			s.advanceTaskAfterRun(task, true)
			return
		}
		sessionID = sid
		backendName = sessBackend
		if sessAgent != "" {
			if a := model.GetAgent(sessAgent); a != nil {
				agent = a
			}
		}
	} else {
		// Create a chat session for this execution, prefixed with clock emoji.
		// The task name is a deliberately chosen title, so lock it against
		// first-message auto-titling (otherwise the task prompt would replace it).
		var cerr error
		sessionID, cerr = CreateSessionWithLockedTitle(projectPath, backendName, "⏰ "+task.Name, task.AgentID, "", "default", "scheduled")
		if cerr != nil {
			slog.Error(
				"failed to create session for task",
				slog.Int64("task_id", task.ID),
				slog.String("err", cerr.Error()),
			)
			return
		}
	}

	// Panic recovery: if the task execution panics after the streaming placeholder
	// is created (line AddChatMessage streaming=true), the message stays streaming=1
	// in DB forever. This handler finalizes it with an error, matching the pattern
	// in handler/chat.go:443-461 for interactive sessions.
	//
	// declared before the execution row is inserted so this handler can settle
	// THAT row (0 = the insert failed, so there is nothing to settle).
	var execIDForPanic int64
	defer func() {
		if r := recover(); r != nil {
			slog.Error(
				"task execution panicked",
				slog.Int64("task_id", task.ID),
				slog.String("session_id", sessionID),
				slog.Any("panic", r),
				slog.String("stack", string(debug.Stack())),
			)
			// Finalize the streaming placeholder message to prevent streaming=1 leak
			errMsg := "Task internal error, please retry"
			errContent, _ := json.Marshal(map[string]any{"blocks": []any{map[string]string{"type": "error", "text": errMsg}}})
			if _, finalizeErr := FinalizeStreamingMessage(projectPath, backendName, sessionID, string(errContent)); finalizeErr != nil {
				slog.Warn("failed to finalize streaming message on panic", slog.String("error", finalizeErr.Error()))
			}
			// Mark execution as failed. Keyed on the row, not the session: a
			// panic can hit a restart-resumed run too, and that session holds
			// older executions a session-wide UPDATE would relabel.
			_ = UpdateExecutionStatusByID(execIDForPanic, "failed")
			s.runningExecutions.Delete(sessionID)
			emitTaskEvent(fmt.Sprintf("%d", task.ID), "failed", "", sessionID, projectPath, task.Name)
		}
	}()

	// The session is marked running further down, when its real execution
	// context is adopted (see RegisterExternalExecution). Marking it here first
	// would register a placeholder whose cancel func nothing watches: a user
	// cancel landing in that window would cancel the placeholder, broadcast
	// "cancelled", and then the adoption below would re-register the session and
	// the task would run to completion anyway.
	slog.Info(
		"executing task",
		slog.Int64("task_id", task.ID),
		slog.String("session_id", sessionID),
		slog.String("name", task.Name),
	)

	// A scheduled run is unattended: no user is present to approve permission
	// requests, so auto-approve is enabled for the DURATION of the execution
	// and the session's previous setting is restored when it ends.
	//
	// The restore matters for in-chat runs in particular: that conversation
	// belongs to the user and the setting is persistent, so leaving it on
	// would silently auto-approve every later manual turn. It matters for the
	// standalone ⏰ session too — the user can continue chatting in it from the
	// execution details.
	prevAutoApprove := GetSessionAutoApprove(sessionID)
	if !prevAutoApprove {
		ApplySessionAutoApprove(sessionID, true)
		defer ApplySessionAutoApprove(sessionID, false)
	}

	// Record execution linked to the session
	executionID, err := AddTaskExecution(task.ID, sessionID, triggerType)
	if err != nil {
		slog.Error("failed to record task execution", slog.String("err", err.Error()))
	}
	execIDForPanic = executionID

	// Render the final prompt. For event-triggered runs the forge event context
	// is prepended as a fixed, read-only block; the task's own prompt follows as
	// the user's instruction. The prompt's {{code}} / {{stdout}} / {{stderr}} /
	// {{output}} variables are then substituted with the gating script's result
	// (a task with no script leaves them untouched). The substituted prompt is
	// what lands in the session history via AddChatMessage below, so the user
	// can see exactly what the AI was given.
	// Template substitution (mail/webhook placeholders, then the gating
	// script's {{output}} family) runs on the task's OWN prompt, and the
	// read-only trigger context block is prepended afterwards. Substituting over
	// the already-spliced string would let a crafted payload expand itself: a
	// 4000-char webhook body repeating {{webhookBody}} becomes a megabyte-sized
	// prompt and the length cap means nothing.
	renderedPrompt := renderTriggerPrompt(task, mailCtx, webhookCtx)
	if scriptRes != nil {
		renderedPrompt = renderScriptPrompt(renderedPrompt, *scriptRes)
		// Persist the script result on the AI-phase execution row too, so the
		// execution detail can show the gate's output alongside the answer.
		if executionID != 0 {
			if err := SetTaskExecutionScriptResult(executionID, *scriptRes); err != nil {
				slog.Warn("failed to record script result on execution",
					slog.Int64("execution_id", executionID), slog.String("err", err.Error()))
			}
		}
	}
	if block, payloadURL, payloadSummary := triggerContextBlock(mailCtx, eventCtx, webhookCtx); block != "" {
		renderedPrompt = block + "\n\n" + renderedPrompt
		// Persist the trigger payload on the execution so the notification can
		// deep-link back to the originating item (or, for webhook/mail, show
		// what was sent).
		if executionID != 0 {
			if err := SetTaskExecutionEventPayload(executionID, payloadURL, payloadSummary); err != nil {
				slog.Warn("failed to record trigger payload on execution",
					slog.Int64("execution_id", executionID), slog.String("err", err.Error()))
			}
		}
	}

	// In-chat mode: hand the prompt to the conversation's own run queue instead
	// of writing it and driving a request from here. The queue is what makes
	// this safe — it serializes the task against whatever the user is typing,
	// resumes the conversation's agent session, and reports the turn's outcome
	// back through EnqueueAndWait. Everything below this point is the
	// standalone path (one session per run, no resume).
	if inChat {
		s.runTaskInChat(ctx, cancel, task, projectPath, backendName, sessionID, executionID, renderedPrompt, triggerType)
		return
	}

	// Write user message (the prompt)
	if _, err := AddChatMessage(projectPath, backendName, sessionID, "user", renderedPrompt, nil, false, task.Name); err != nil {
		slog.Error("failed to write user message for task", slog.String("err", err.Error()))
	}

	promptForAI := renderedPrompt
	// A scheduled run is unattended: nobody can answer a question, so tell the
	// model not to ask. Prepended to the prompt only (the persisted user row is
	// renderedPrompt), same transient mechanism as the cruise addendum.
	promptForAI = UnattendedNoAskNote + "\n\n" + promptForAI

	// Build chat request — no session resume, standalone execution.
	//
	// Anti-recursion relies on the prompt layer alone: the task-management
	// instructions are injected only when the user explicitly types /cb-task,
	// so they never appear in a scheduled execution's context. ScheduledExecution
	// is still set below, but it only controls backend session handling (pi's
	// --no-session) — it is NOT a handler-level guard.
	systemPrompt := agent.RuntimeSystemPrompt
	// Scheduled tasks build the request directly instead of going through
	// BuildChatRequest, so the cross-agent skill table must be appended here
	// too — otherwise a task would run without the skills a chat turn sees.
	systemPrompt = AppendSkillsSection(systemPrompt, task.AgentID, projectPath)
	// Confirmed memories, same as a chat turn: a task that forgets what a chat
	// remembers is the drift this call exists to prevent.
	systemPrompt = AppendMemorySection(systemPrompt, projectPath)
	// Replace {{PROJECT_PATH}} per-request with the actual project path for this task
	if projectPath != "" {
		systemPrompt = strings.ReplaceAll(systemPrompt, "{{PROJECT_PATH}}", projectPath)
	}
	// The project's own AGENTS.md / CLAUDE.md, same as a chat turn. A task runs
	// with WorkDir = projectPath, so the chain is exactly the project's own.
	if isBuiltinBackend(agent.Backend) && !agent.SkipProjectContext {
		systemPrompt = AppendProjectContextSection(systemPrompt, projectPath, projectPath)
	}
	// The human user's identity (nickname + self-description), same as a chat
	// turn: a scheduled task should know who it is working for.
	systemPrompt = AppendUserIdentitySection(systemPrompt)

	// Respect user's global model preference (from most recent session).
	// Falls back to agent defaults when no user preference exists.
	userModel := GetLatestUserModel(task.AgentID, projectPath)
	effectiveModel := userModel
	if effectiveModel == "" {
		effectiveModel = agent.DefaultModelID()
	}
	// Respect the user's configured effort for THIS model (issue #552), with the
	// same priority a chat turn uses: per-model pick > supported global default >
	// let the agent decide. Reading agent.ThinkingEffort directly would ignore
	// both the per-model memory and PreferredThinkingEffort.
	effectiveThinking := EffectiveThinkingEffortForModel(agent, effectiveModel, agent.SupportsACP())

	chatReq := ai.ChatRequest{
		Prompt:             promptForAI,
		SessionID:          sessionID,
		ClawbenchSessionID: sessionID,
		WorkDir:            projectPath,
		// Same root AppendSkillsSection already used for this task's prompt
		// table above. Without it the built-in agent's skill_list/skill_read
		// would see GLOBAL skills only, so a task scoped to a project would be
		// told about a project skill it cannot open — the exact drift this
		// field exists to prevent.
		ProjectPath:        projectPath,
		SystemPrompt:       systemPrompt,
		Model:              effectiveModel,
		AgentID:            task.AgentID,
		ThinkingEffort:     effectiveThinking,
		Resume:             false,
		ScheduledExecution: true,
	}

	// Execute AI backend (no timeout - let AI run indefinitely). ctx/cancel were
	// created at the top of the function and are shared with the script phase.

	// Adopt this execution into the session registry so a user cancel actually
	// reaches it, and mark the session running in the same step.
	//
	// This is the ONLY place a scheduled run becomes "running": the context
	// registered here is the one the run actually uses, so "running" and
	// "cancellable" refer to the same execution. It is also what makes scheduled
	// sessions cancellable at all — previously their cancel func lived only in
	// the scheduler's own map, so a user cancel could not reach it. Skipping the
	// earlier placeholder registration is what keeps the ACP idle sweep away
	// while still leaving no window where a cancel lands on the wrong context.
	// skipEvent semantics: the scheduler emits its own task events, so no
	// session_update is broadcast here (ISS-128 also requires no "running" event
	// for a task that fails before it starts).
	RegisterExternalExecution(ctx, cancel, sessionID)

	// Clear the running state when this execution ends.
	defer func() {
		SetSessionRunning(sessionID, false, true)
	}()

	running := &RunningExecution{
		ID:          sessionID,
		TaskID:      task.ID,
		CancelFunc:  cancel,
		StartedAt:   time.Now(),
		TriggerType: triggerType,
		Phase:       RunningPhaseAI,
		ExecID:      executionID,
	}
	s.runningExecutions.Store(sessionID, running)
	defer func() {
		s.runningExecutions.Delete(sessionID)
	}()

	// Everything from here on belongs to the EXECUTION rather than to one
	// attempt: the session, the execution row and the first prompt are already
	// prepared, so the shared runner takes over. A restart-resumed execution
	// enters the same runner from the other side (see ResumeTaskExecution).
	s.runTaskTurns(ctx, taskTurnSpec{
		Task:        task,
		ProjectPath: projectPath,
		BackendName: backendName,
		SessionID:   sessionID,
		ExecutionID: executionID,
		TriggerType: triggerType,
		ChatReq:     chatReq,
		CountRun:    true,
	})
}

// TaskNamesBoundToSession lists the tasks that run inside this conversation
// ("in-chat" mode), for the delete-session confirmation.
//
// Deleting such a conversation is allowed — refusing would force the user to
// edit every task first — but the user must be told which tasks will be
// affected, because those tasks silently switch to the standalone behavior
// (one new session per run) once the binding is cleared.
func TaskNamesBoundToSession(sessionID string) ([]string, error) {
	rows, err := store.ReadDB().Query(
		"SELECT name FROM scheduled_tasks WHERE target_session_id = ? ORDER BY name",
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// InspectInChatTargetSession validates that sessionID is usable as an in-chat
// task target in projectPath and returns the conversation's backend, agent and
// archived flag.
//
// Shared by the runtime path (resolveInChatTargetSession) and the task API
// (create/edit validation) so a binding the API accepts is exactly one the
// executor can run. The caller decides what to do with archived conversations:
// the API rejects nothing there (restoring is a run-time action), while the
// executor restores before writing.
func InspectInChatTargetSession(sessionID, projectPath string) (backend, agentID string, archived bool, err error) {
	var projectID int64
	var sessionType string
	var archivedInt int
	var deleted int
	err = store.ReadDB().QueryRow(
		`SELECT backend, agent_id, archived, (deleted_at IS NOT NULL), project_id, session_type FROM chat_sessions WHERE id = ?`,
		sessionID,
	).Scan(&backend, &agentID, &archivedInt, &deleted, &projectID, &sessionType)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, fmt.Errorf("session %s does not exist", sessionID)
	}
	if err != nil {
		return "", "", false, err
	}
	if deleted != 0 {
		// A deleted conversation is not an archive: the task must fall back to
		// standalone execution instead of resurrecting it.
		return "", "", false, fmt.Errorf("session %s is deleted", sessionID)
	}
	if sessionType != store.SessionTypeChat {
		return "", "", false, fmt.Errorf("session %s is not a conversation (type %s)", sessionID, sessionType)
	}
	projectIDForPath, perr := store.ProjectIDForPath(projectPath)
	if perr != nil {
		return "", "", false, perr
	}
	if projectID != projectIDForPath {
		return "", "", false, fmt.Errorf("session %s belongs to another project", sessionID)
	}
	return backend, agentID, archivedInt == 1, nil
}

// resolveInChatTargetSession loads and validates the conversation a task is
// bound to ("in-chat" mode) and returns its backend and agent.
//
// The conversation's own identity is returned, not the task's: a turn can only
// resume the agent-side session the conversation was created with. Binding
// checks here are the runtime half of the form's validation — a task can
// outlive the conversation (deleted, moved to another project) or the
// conversation can change shape (turned into a group), and either way the run
// must stop with a recorded reason instead of writing into the wrong place.
//
// An archived conversation is restored: the task is still armed and the user
// expects its results, so hiding them in the archive would be a silent failure.
func resolveInChatTargetSession(task *model.ScheduledTask, projectPath string) (sessionID, backend, agentID string, err error) {
	var isArchived bool
	backend, agentID, isArchived, err = InspectInChatTargetSession(task.TargetSessionID, projectPath)
	if err != nil {
		return "", "", "", err
	}
	if isArchived {
		slog.Info("in-chat task: restoring archived target session",
			slog.Int64("task_id", task.ID),
			slog.String("session_id", task.TargetSessionID))
		if rerr := restoreArchivedSession(task.TargetSessionID); rerr != nil {
			return "", "", "", rerr
		}
	}
	return task.TargetSessionID, backend, agentID, nil
}

// runTaskInChat runs one in-chat execution: post the prompt into the bound
// conversation, wait for that message's turn, and record the outcome exactly
// like the standalone path does.
//
// The session's "running" state and its cancel are owned by the queue/runner
// (EnqueueAndMaybeStart), so this function deliberately does NOT register the
// session itself — that would create the second source of truth the session
// runner exists to prevent. It only registers the TASK's running entry, which
// is what the task page lists and what CancelExecution cancels.
func (s *Scheduler) runTaskInChat(
	ctx context.Context,
	cancel context.CancelFunc,
	task *model.ScheduledTask,
	projectPath, backendName, sessionID string,
	executionID int64,
	prompt, triggerType string,
) {
	// Keyed by the EXECUTION, not the session: two tasks can be bound to the
	// same conversation, and a session key would let the second overwrite the
	// first's cancel func (making the first uncancellable and cancelling the
	// wrong run). The standalone path can key on the session because it gives
	// every run its own.
	runKey := strconv.FormatInt(executionID, 10)
	if executionID == 0 {
		// The execution row failed to insert; there is no id to key on. Keep it
		// cancellable through the session id, accepting the (already degraded)
		// collision.
		runKey = sessionID
	}
	running := &RunningExecution{
		ID:          sessionID,
		TaskID:      task.ID,
		CancelFunc:  cancel,
		StartedAt:   time.Now(),
		TriggerType: triggerType,
		Phase:       RunningPhaseAI,
		ExecID:      executionID,
	}
	s.runningExecutions.Store(runKey, running)
	defer s.runningExecutions.Delete(runKey)

	// "running" is emitted before the wait: a message queued behind the user's
	// own turn is still a running task, and the task page must show it (and
	// offer cancel) during that wait.
	emitTaskEvent(fmt.Sprintf("%d", task.ID), "running", fmt.Sprintf("%d", executionID), sessionID, projectPath, task.Name)

	res, err := EnqueueAndWait(ctx, EnqueueStartConfig{
		SessionID:   sessionID,
		ProjectPath: projectPath,
		BackendName: backendName,
		// AgentID is intentionally empty: ResolveAgentID then uses the
		// conversation's agent, which is the one its history belongs to.
		Message: prompt,
		// Tags the bubble so the user can tell a task run from something they
		// typed themselves (see chat_history.source).
		Source: MessageSourceScheduled,
		// The execution id rides on the queued row so the turn that eventually
		// runs this message pins its reply to this execution. The turn may be
		// started much later by the drain loop (this message can queue behind the
		// user's own turn) or by the reaper after a restart, and neither has
		// anything but the row.
		ExecutionID: executionID,
	})
	if err != nil {
		slog.Error("in-chat task: failed to post message",
			slog.Int64("task_id", task.ID),
			slog.String("session_id", sessionID),
			slog.String("err", err.Error()))
		_ = UpdateExecutionStatusByID(executionID, statusFailed)
		emitTaskEvent(fmt.Sprintf("%d", task.ID), statusFailed, fmt.Sprintf("%d", executionID), sessionID, projectPath, task.Name)
		UpdateTaskStats(task)
		return
	}

	// The reply is pinned by the turn itself (see pinExecutionReply), which
	// covers this path and every other one. Nothing to record here.

	switch {
	case res.CancelReason == cancelReasonDropped:
		// The queue was abandoned before this message ran (the user cancelled
		// their own turn, or an earlier turn failed). Nothing was executed, so
		// this is a failed run, not a cancellation the user asked for.
		slog.Warn("in-chat task run dropped with the queue",
			slog.Int64("task_id", task.ID),
			slog.String("session_id", sessionID))
		_ = UpdateExecutionStatusByID(executionID, statusFailed)
		emitTaskEvent(fmt.Sprintf("%d", task.ID), statusFailed, fmt.Sprintf("%d", executionID), sessionID, projectPath, task.Name)
		UpdateTaskStats(task)

	case res.CancelReason != "" && ctx.Err() != nil:
		// OUR context was cancelled: the user pressed cancel on this task (or
		// the server is shutting down). That is a cancellation by request.
		slog.Info("in-chat task execution cancelled",
			slog.Int64("task_id", task.ID),
			slog.String("session_id", sessionID))
		_ = UpdateExecutionStatusByID(executionID, statusCancelled)
		emitTaskEvent(fmt.Sprintf("%d", task.ID), statusCancelled, fmt.Sprintf("%d", executionID), sessionID, projectPath, task.Name)
		// Only stats, not status — do not overwrite a user-initiated pause.
		UpdateTaskStats(task)

	case res.CancelReason != "":
		// The turn was stopped from the CONVERSATION's side: the user pressed
		// stop on their own turn, or the conversation was deleted/archived.
		// The task never produced its answer, so this is a failed run, not a
		// cancellation the user asked for from the task page.
		slog.Warn("in-chat task turn was cancelled from the conversation",
			slog.Int64("task_id", task.ID),
			slog.String("session_id", sessionID),
			slog.String("reason", res.CancelReason))
		_ = UpdateExecutionStatusByID(executionID, statusFailed)
		emitTaskEvent(fmt.Sprintf("%d", task.ID), statusFailed, fmt.Sprintf("%d", executionID), sessionID, projectPath, task.Name)
		UpdateTaskStats(task)

	case res.Err != "" || res.AbnormalReason != "":
		slog.Warn("in-chat task execution failed",
			slog.Int64("task_id", task.ID),
			slog.String("session_id", sessionID),
			slog.String("err", res.Err),
			slog.String("abnormal", res.AbnormalReason))
		_ = UpdateExecutionStatusByID(executionID, statusFailed)
		emitTaskEvent(fmt.Sprintf("%d", task.ID), statusFailed, fmt.Sprintf("%d", executionID), sessionID, projectPath, task.Name)
		UpdateTaskStats(task)

	default:
		_ = UpdateExecutionStatusByID(executionID, statusCompleted)
		emitTaskEvent(fmt.Sprintf("%d", task.ID), statusCompleted, fmt.Sprintf("%d", executionID), sessionID, projectPath, task.Name)
		s.advanceTaskAfterRun(task, true)
	}
}

// advanceTaskAfterRun applies the post-run bookkeeping shared by the AI
// completion path and the script-only (skipped) path: run_count, last_run_at,
// next_run_at and the repeat-mode-driven status transition. Sharing it is what
// keeps a task's schedule from drifting between a run that reached the AI and
// one that was skipped before it.
//
// It returns the resulting task status.
//
// countRun is false when the run being finished is a CONTINUATION of an earlier
// attempt that already incremented run_count — a restart-interrupted execution
// resumed at startup. The schedule and status still advance; only the counter
// stands still, so a "limited" task does not exhaust its budget on one run.
//
// Callers that aborted the run before it produced a result (a user cancel)
// must NOT use this: they record the run with UpdateTaskStats instead, matching
// the AI-phase cancel path. See the cancel branch in executeTask.
func (s *Scheduler) advanceTaskAfterRun(task *model.ScheduledTask, countRun bool) string {
	counted := 0
	if countRun {
		counted = 1
	}

	// Event-triggered tasks (forge events AND new mail) do not participate in
	// cron completion semantics: there is no next cron run and no repeat-mode
	// exhaustion. They simply record the run and stay active so the next
	// matching event fires again.
	//
	// This must test HasEventSource, not IsEventTriggered: an email task has an
	// empty cron_expr, so falling through to the cron branch made
	// ParseStandard("") fail and paused the task — every email task stopped
	// firing after its first completed run.
	if task.HasEventSource() {
		_, _ = store.WriteExec("UPDATE scheduled_tasks SET last_run_at = ?, run_count = run_count + ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
			time.Now(), counted, task.ID)
		return task.Status
	}

	// Read current DB status to avoid overwriting user-initiated changes (e.g. pause).
	// See ISS-013: using task.Status (in-memory snapshot) can revert "paused" back to "active".
	var currentStatus string
	if err := store.ReadDB().QueryRow("SELECT status FROM scheduled_tasks WHERE id = ?", task.ID).Scan(&currentStatus); err != nil {
		slog.Warn("failed to read current task status, falling back to snapshot", "error", err)
		currentStatus = task.Status
	}
	newStatus := currentStatus

	// Check repeat mode — for "limited", read current DB value to decide completion
	if task.RepeatMode == "limited" {
		var currentCount int
		if err := store.ReadDB().QueryRow("SELECT run_count FROM scheduled_tasks WHERE id = ?", task.ID).Scan(&currentCount); err == nil {
			if currentCount+counted >= task.MaxRuns {
				newStatus = "completed"
			}
		}
	}
	if task.RepeatMode == "once" {
		newStatus = "completed"
	}

	schedule, err := cron.ParseStandard(task.CronExpr)
	if err != nil {
		slog.Error("failed to parse cron expression for next run calculation, pausing task",
			slog.Int64("task_id", task.ID),
			slog.String("cron_expr", task.CronExpr),
			slog.String("error", err.Error()))
		// Pause the task to prevent zombie cron entries (ISS-200).
		// Without this, the original cron entry keeps firing on the old schedule
		// while the DB shows no next_run_at, creating an inconsistent state.
		newStatus = "paused"
	}
	var nextRunAt *time.Time
	if newStatus == "active" && schedule != nil {
		nr := schedule.Next(time.Now())
		nextRunAt = &nr
	} else if newStatus == "active" && schedule == nil {
		slog.Error("nil cron schedule, cannot calculate next run",
			slog.Int64("task_id", task.ID))
	} else {
		// Task completed, remove from cron
		s.mu.Lock()
		if entryID, ok := s.entries[task.ID]; ok {
			s.cron.Remove(entryID)
			delete(s.entries, task.ID)
		}
		s.mu.Unlock()
	}

	if nextRunAt != nil {
		_, _ = store.WriteExec("UPDATE scheduled_tasks SET last_run_at = ?, next_run_at = ?, run_count = run_count + ?, status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
			time.Now(), nextRunAt, counted, newStatus, task.ID)
	} else {
		_, _ = store.WriteExec("UPDATE scheduled_tasks SET last_run_at = ?, next_run_at = NULL, run_count = run_count + ?, status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
			time.Now(), counted, newStatus, task.ID)
	}
	return newStatus
}

// scriptOutputCap bounds how much of the script's stdout/stderr is injected
// into the prompt, so a runaway script cannot blow up the context. It is also
// the cap applied at capture time by cappedBuffer, so the two cannot drift.
const scriptOutputCap = 64 * 1024

// scriptTruncationMarker is appended in place of the dropped tail when a
// stream is cut, so the model knows the output it sees is incomplete.
const scriptTruncationMarker = "\n…[output truncated]"

// scriptGateFailureWarnThreshold is how many consecutive non-zero script exits
// it takes before a gate-closed task is reported as silently stuck. One failure
// is an ordinary "condition not met"; a streak means the script itself is
// broken (a bad command exits 127 forever) and the task will never do anything.
const scriptGateFailureWarnThreshold = 3

// maybeWarnPersistentScriptGateFailure emits the observability signal for a
// gating script that keeps closing the gate. A skipped run is deliberately
// silent (no session, no notification), so without this a broken script — one
// that always exits non-zero, e.g. a command that does not exist — leaves the
// task ticking forever with nothing to show for it.
//
// Gated on ScriptFailed so a timeout or a cancel (a different problem: the
// script never finished, or the user stopped it) is not folded into "your
// script keeps failing". A spawn failure (exit_code == -1) IS a genuine
// "cannot run this script" and counts.
func maybeWarnPersistentScriptGateFailure(task *model.ScheduledTask, res ScriptResult) {
	if res.Outcome != ScriptFailed {
		return
	}
	n := countConsecutiveScriptGateFailures(task.ID)
	if n < scriptGateFailureWarnThreshold {
		return
	}
	slog.Warn(
		"gating script keeps failing; task is running without doing anything",
		slog.Int64("task_id", task.ID),
		slog.String("task_name", task.Name),
		slog.Int("consecutive_failures", n),
		slog.Int("exit_code", res.ExitCode),
	)
}

// countConsecutiveScriptGateFailures returns the length of the current streak of
// script-phase runs that closed the gate with a genuine non-zero exit.
//
// It scans backwards over the task's most recent executions and stops at the
// first row that is NOT such a failure, so a passing gate resets the streak.
// Two deliberate choices:
//
//   - The filter is on the recorded OUTCOME, not on `script_exit_code != 0`. A
//     cancellation and a timeout both persist exit_code = -1 (RunTaskScript
//     initializes it to -1 and only overwrites it for a real *exec.ExitError),
//     so an exit-code-only test would count "the user cancelled 3 times" as
//     "the script keeps failing" and mis-attribute the warning. Only
//     script_outcome = 'failed' counts.
//   - The window is bounded (LIMIT 50) so a long-lived task does not scan its
//     whole history on every tick. A ≥50 streak still reports ≥3.
func countConsecutiveScriptGateFailures(taskID int64) int {
	if !store.ReadDBReady() {
		return 0
	}
	rows, err := store.ReadDB().Query(`
		SELECT script_outcome
		FROM task_executions
		WHERE task_id = ?
		ORDER BY id DESC
		LIMIT 50`, taskID)
	if err != nil {
		return 0
	}
	defer func() { _ = rows.Close() }()

	streak := 0
	for rows.Next() {
		var outcome sql.NullString
		if err := rows.Scan(&outcome); err != nil {
			return streak
		}
		// Anything that is not a genuine failure — a pass, a cancel, a timeout,
		// or a legacy row written before this column existed — ends the streak.
		if !outcome.Valid || outcome.String != scriptOutcomeName(ScriptFailed) {
			return streak
		}
		streak++
	}
	return streak
}

// finishScriptOnlyRun applies the bookkeeping for a run that ended in the
// script phase and never reached the AI.
//
// A skip is a completed decision ("nothing to do"), so it advances the
// schedule exactly as a completed run would and the task keeps ticking. A
// cancel is an aborted run, not a decision: it records the run via
// UpdateTaskStats and leaves status and next_run_at alone, matching the
// AI-phase cancel path (ISS-013) — otherwise cancelling a `once` task during
// its script would burn the single run and mark the task completed without the
// AI ever executing.
func (s *Scheduler) finishScriptOnlyRun(task *model.ScheduledTask, status string) {
	if status == "cancelled" {
		UpdateTaskStats(task)
		slog.Info(
			"task run cancelled in script phase",
			slog.Int64("task_id", task.ID),
			slog.String("run_status", status),
		)
		return
	}
	newStatus := s.advanceTaskAfterRun(task, true)
	slog.Info(
		"task run ended in script phase",
		slog.Int64("task_id", task.ID),
		slog.String("run_status", status),
		slog.String("task_status", newStatus),
	)
}

// Script prompt template variables. The prompt may reference any of them and
// they are replaced with the gating script's result before the AI is called.
const (
	scriptVarCode   = "{{code}}"
	scriptVarStdout = "{{stdout}}"
	scriptVarStderr = "{{stderr}}"
	scriptVarOutput = "{{output}}"
)

// renderScriptPrompt substitutes the script template variables in prompt with
// the gating script's result. Output is capped at scriptOutputCap (the same
// constant the capture used) so a runaway producer cannot blow up the context.
//
// {{output}} is the merged stdout+stderr stream, for prompts that just want
// "everything the script said" without caring which stream it came from.
func renderScriptPrompt(prompt string, res ScriptResult) string {
	stdout := truncateScriptOutput(res.Stdout, res.StdoutTruncated)
	stderr := truncateScriptOutput(res.Stderr, res.StderrTruncated)
	combined := combineScriptOutput(stdout, stderr, res.StdoutTruncated || res.StderrTruncated)

	// Replace {{output}} first: it is the longest name and does not share a
	// prefix with the others, but a single pass over a replacer keeps the
	// substitution unambiguous and avoids re-substituting injected output.
	return strings.NewReplacer(
		scriptVarOutput, combined,
		scriptVarStdout, stdout,
		scriptVarStderr, stderr,
		scriptVarCode, strconv.Itoa(res.ExitCode),
	).Replace(prompt)
}

// combineScriptOutput merges the two streams for {{output}}, labeling stderr
// only when it is non-empty so a clean run reads as plain output.
func combineScriptOutput(stdout, stderr string, truncated bool) string {
	var b strings.Builder
	if stdout != "" {
		b.WriteString(stdout)
	}
	if stderr != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("--- stderr ---\n")
		b.WriteString(stderr)
	}
	if truncated && b.Len() > 0 {
		b.WriteString(scriptTruncationMarker)
	}
	return b.String()
}

// truncateScriptOutput caps a script stream at scriptOutputCap bytes, appending
// a marker when it was cut so the model knows the output is incomplete.
//
// This is a second line of defense only: cappedBuffer already bounds the
// capture, and `truncated` is its record of having dropped bytes. Deriving the
// marker from len(s) >= cap instead would false-positive on a stream that
// happened to end exactly at the cap, and would also miss the case where the
// marker is itself part of the retained prefix.
func truncateScriptOutput(s string, truncated bool) string {
	if !truncated && len(s) <= scriptOutputCap {
		return strings.TrimRight(s, "\n")
	}
	if len(s) > scriptOutputCap {
		s = s[:scriptOutputCap]
	}
	return strings.TrimRight(s, "\n") + scriptTruncationMarker
}

// taskFullColumns is the full SELECT list (28 columns + unread_count) scanned
// by scanScheduledTask. Kept in one place so every full-row read lists the
// columns in the same order the scanner expects.
const taskFullColumns = `s.id, COALESCE(p.path, ''), s.name, s.cron_expr, s.agent_id, s.prompt, s.script, s.script_timeout, s.session_id, s.target_session_id, s.target_kind, s.workflow_id,
	s.trigger_mode, s.event_types,
	s.mail_account_id, s.mail_folder, s.mail_from, s.mail_subject, s.mail_body, s.mail_has_attachment, s.app_id, s.webhook_token,
	s.status, s.repeat_mode, s.max_runs, s.last_run_at, s.next_run_at, s.run_count,
	s.last_read_at, s.created_at, s.updated_at,
	(SELECT COUNT(*) FROM task_executions e
	 WHERE e.task_id = s.id AND e.read_at IS NULL AND e.status NOT IN ('running', 'skipped')) AS unread_count`

// scanScheduledTask scans one full scheduled_tasks row into t (taskFullColumns
// order) and applies the bool/null-time conversions.
func scanScheduledTask(t *model.ScheduledTask, scan func(dest ...any) error) error {
	var lastRun, nextRun, lastRead sql.NullTime
	var hasAttachment int
	if err := scan(&t.ID, &t.ProjectPath, &t.Name, &t.CronExpr, &t.AgentID, &t.Prompt, &t.Script, &t.ScriptTimeout, &t.SessionID, &t.TargetSessionID, &t.TargetKind, &t.WorkflowID, &t.TriggerMode, &t.EventTypes,
		&t.MailAccountID, &t.MailFolder, &t.MailFrom, &t.MailSubject, &t.MailBody, &hasAttachment, &t.AppID, &t.WebhookToken, &t.Status, &t.RepeatMode, &t.MaxRuns, &lastRun, &nextRun, &t.RunCount, &lastRead, &t.CreatedAt, &t.UpdatedAt, &t.UnreadCount); err != nil {
		return err
	}
	if lastRun.Valid {
		t.LastRunAt = &lastRun.Time
	}
	if nextRun.Valid {
		t.NextRunAt = &nextRun.Time
	}
	t.MailHasAttachment = hasAttachment != 0
	if lastRead.Valid {
		t.LastReadAt = &lastRead.Time
	}
	return nil
}

// GetTasks retrieves all tasks for a project path. If projectPath is empty, retrieves all tasks.
func GetTasks(projectPath string) ([]model.ScheduledTask, error) {
	var tasks []model.ScheduledTask
	var query string
	var args []interface{}

	if projectPath == "" {
		query = `SELECT ` + taskFullColumns + `
			FROM scheduled_tasks s
			LEFT JOIN projects p ON p.id = s.project_id
			ORDER BY s.created_at DESC`
	} else {
		projectID, idErr := store.ProjectIDForPath(projectPath)
		if idErr != nil {
			return nil, idErr
		}

		query = `SELECT ` + taskFullColumns + `
			FROM scheduled_tasks s
			LEFT JOIN projects p ON p.id = s.project_id
			WHERE s.project_id = ? ORDER BY s.created_at DESC`
		args = []interface{}{projectID}
	}

	rows, err := store.ReadDB().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var t model.ScheduledTask

		if err := scanScheduledTask(&t, rows.Scan); err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

// GetTaskByID retrieves a single task by its ID.
func GetTaskByID(id int64) (*model.ScheduledTask, error) {
	var t model.ScheduledTask

	row := store.ReadDB().QueryRow(
		`SELECT `+taskFullColumns+`
		FROM scheduled_tasks s
		LEFT JOIN projects p ON p.id = s.project_id
		WHERE s.id = ?`,
		id,
	)
	if err := scanScheduledTask(&t, row.Scan); err != nil {
		return nil, err
	}
	return &t, nil
}

// insertTask inserts a new task into the database and sets the auto-generated ID.
func insertTask(task *model.ScheduledTask) error {
	projectID, idErr := store.ProjectIDForPath(task.ProjectPath)
	if idErr != nil {
		return idErr
	}
	result, err := store.WriteExec(
		`INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, script, script_timeout, session_id, target_session_id, target_kind, workflow_id, trigger_mode, event_types,
			mail_account_id, mail_folder, mail_from, mail_subject, mail_body, mail_has_attachment, app_id, webhook_token,
			status, repeat_mode, max_runs, next_run_at, run_count, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		projectID, task.Name, task.CronExpr, task.AgentID, task.Prompt, task.Script, task.ScriptTimeout, task.SessionID, task.TargetSessionID, targetKindOrDefault(task), task.WorkflowID, triggerModeOrDefault(task), task.EventTypes,
		task.MailAccountID, task.MailFolder, task.MailFrom, task.MailSubject, task.MailBody, boolInt(task.MailHasAttachment), task.AppID, task.WebhookToken,
		task.Status, task.RepeatMode, task.MaxRuns, task.NextRunAt, task.RunCount, task.CreatedAt, task.UpdatedAt,
	)
	if err != nil {
		return err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return err
	}
	task.ID = id
	return nil
}

// updateTask updates an existing task in the database.
func updateTask(task *model.ScheduledTask) error {
	_, err := store.WriteExec(
		`UPDATE scheduled_tasks SET name=?, cron_expr=?, agent_id=?, prompt=?, script=?, script_timeout=?, session_id=?, target_session_id=?, target_kind=?, workflow_id=?, trigger_mode=?, event_types=?,
			mail_account_id=?, mail_folder=?, mail_from=?, mail_subject=?, mail_body=?, mail_has_attachment=?, webhook_token=?,
			status=?, repeat_mode=?, max_runs=?, next_run_at=?, run_count=?, updated_at=CURRENT_TIMESTAMP WHERE id=?`,
		task.Name, task.CronExpr, task.AgentID, task.Prompt, task.Script, task.ScriptTimeout, task.SessionID, task.TargetSessionID, targetKindOrDefault(task), task.WorkflowID, triggerModeOrDefault(task), task.EventTypes,
		task.MailAccountID, task.MailFolder, task.MailFrom, task.MailSubject, task.MailBody, boolInt(task.MailHasAttachment), task.WebhookToken,
		task.Status, task.RepeatMode, task.MaxRuns, task.NextRunAt, task.RunCount, task.ID,
	)
	return err
}

// AddTaskExecution records a task execution linked to a chat session.
// Returns the auto-generated execution ID.
func AddTaskExecution(taskID int64, sessionID string, triggerType string) (int64, error) {
	result, err := store.WriteExec(
		"INSERT INTO task_executions (task_id, session_id, trigger_type, status) VALUES (?, ?, ?, 'running')",
		taskID, sessionID, triggerType,
	)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// AddTaskExecutionWithStatus records a task execution with an explicit status.
// Unlike AddTaskExecution it accepts an empty sessionID, which the script
// skip/cancel paths need: those runs never create a chat session, so the
// execution row has no session to point at.
func AddTaskExecutionWithStatus(taskID int64, sessionID, triggerType, status string) (int64, error) {
	result, err := store.WriteExec(
		"INSERT INTO task_executions (task_id, session_id, trigger_type, status) VALUES (?, ?, ?, ?)",
		taskID, sessionID, triggerType, status,
	)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// UpdateExecutionStatus updates the status of every execution row of a
// session.
//
// Deprecated for new callers: one session accumulates one execution row per
// run, so this relabels the session's whole history. Every task terminal path
// now resolves to UpdateExecutionStatusByID via settleExecutionStatus; this is
// kept because it is exported and its tests document the historical shape.
func UpdateExecutionStatus(sessionID string, status string) error {
	_, err := store.WriteExec(
		"UPDATE task_executions SET status = ? WHERE session_id = ?",
		status, sessionID,
	)
	return err
}

// UpdateExecutionStatusByID settles ONE execution row, addressed by its primary
// key. This is the form every task run must use: it knows its own row, and its
// session may already hold older executions a session-wide write would relabel.
func UpdateExecutionStatusByID(execID int64, status string) error {
	if execID <= 0 {
		return nil
	}
	_, err := store.WriteExec(
		"UPDATE task_executions SET status = ? WHERE id = ?",
		status, execID,
	)
	return err
}

// SetExecutionMessageID writes the pin. Callers should use pinExecutionReply,
// which owns the "only when the run actually produced a reply" rule; this stays
// exported for tests that need a pin without a live run.
func SetExecutionMessageID(execID, messageID int64) error {
	if execID <= 0 || messageID <= 0 {
		return nil
	}
	_, err := store.WriteExec(
		"UPDATE task_executions SET message_id = ? WHERE id = ?",
		messageID, execID,
	)
	return err
}

// pinExecutionStart records the row a scheduled run is writing into the moment
// that row exists, before any content arrives. The execution history joins
// chat_history on this pin, so a run viewed while it is still going can only
// show what it produced before the page opened if the pin is already set —
// waiting for Finalize left message_id 0 for the entire run.
//
// Fills an EMPTY pin only. A retry creates a new row, and taking the pin then
// would point the history at an attempt that may die silently, hiding the
// answer an earlier attempt already produced (pinExecutionReply's rule). Once
// the retry actually produces content, pinExecutionReply moves the pin there.
func pinExecutionStart(executionID, messageID int64) {
	if executionID <= 0 || messageID <= 0 {
		return
	}
	if _, err := store.WriteExec(
		"UPDATE task_executions SET message_id = ? WHERE id = ? AND message_id = 0",
		messageID, executionID,
	); err != nil {
		slog.Warn("failed to pin task execution to its streaming reply",
			slog.Int64("execution_id", executionID),
			slog.Int64("message_id", messageID),
			slog.String("err", err.Error()))
	}
}

// pinExecutionReply records which assistant row a scheduled run's reply landed
// in. Together with pinExecutionStart it is the only writer of
// task_executions.message_id during a run.
//
// It runs where the reply CONTENT lands, never at the end of a path: the reply
// row's id is fixed when the streaming placeholder is created
// (RunConfig.StreamingMessageID) and every flush/finalize writes into that same
// row, so the id is already final when the content arrives. Deciding it later —
// asking the session for its newest assistant message — is what let one run
// render another run's reply, and let a run with an answer render "no text
// output" because the newest row happened to be empty.
//
// An attempt that produced no content blocks does NOT overwrite the pin: a
// retry that dies without saying anything must not hide the answer an earlier
// attempt produced. So the pin means "the last reply this run actually
// produced", not "the last attempt".
func pinExecutionReply(executionID, messageID int64, blocks []model.ContentBlock) {
	if executionID <= 0 || messageID <= 0 || len(blocks) == 0 {
		return
	}
	if err := SetExecutionMessageID(executionID, messageID); err != nil {
		slog.Warn("failed to pin task execution to its reply",
			slog.Int64("execution_id", executionID),
			slog.Int64("message_id", messageID),
			slog.String("err", err.Error()))
	}
}

// TaskExecutionBySession 是一次执行按会话反查出来的归属：哪条任务、哪一次执行。
type TaskExecutionBySession struct {
	TaskID      int64
	TaskName    string
	ExecutionID int64
	// CreatedAt is when this execution ran (task_executions.created_at, SQLite's
	// "YYYY-MM-DD HH:MM:SS" text). The read-only shell's top strip shows it as
	// the run's actual execution time — "第 N 次执行" was an ordinal the user
	// cannot relate to anything, while the time is what they see in the task's
	// execution log.
	CreatedAt string
}

// FindTaskExecutionBySession 按会话 id 找「哪条任务的哪一次执行」。
//
// 只读壳要在顶部条上写「定时任务「xxx」· 执行时间」，而
// GET /api/ai/chat 的响应里没有这层关系。同一会话可能对应多条执行（会话内执行
// 绑定到一条普通对话，每次跑都记一行），取最新那条。普通会话返回 nil。
func FindTaskExecutionBySession(sessionID string) *TaskExecutionBySession {
	if sessionID == "" {
		return nil
	}
	var out TaskExecutionBySession
	err := store.ReadDB().QueryRow(
		`SELECT te.id, te.task_id, COALESCE(t.name, ''), COALESCE(te.created_at, '')
		   FROM task_executions te
		   LEFT JOIN scheduled_tasks t ON t.id = te.task_id
		  WHERE te.session_id = ?
		  ORDER BY te.id DESC LIMIT 1`, sessionID,
	).Scan(&out.ExecutionID, &out.TaskID, &out.TaskName, &out.CreatedAt)
	if err != nil {
		return nil
	}
	return &out
}

// SetTaskExecutionEventPayload records the forge event that triggered an
// execution, so a notification can deep-link back to the originating item and
// the run can be traced to its cause.
func SetTaskExecutionEventPayload(executionID int64, eventURL, eventSummary string) error {
	_, err := store.WriteExec(
		"UPDATE task_executions SET event_url = ?, event_summary = ? WHERE id = ?",
		eventURL, eventSummary, executionID,
	)
	return err
}

// SetTaskExecutionScriptResult records the gating script's result on an
// execution, so the detail view can show the exit code and both output streams
// without re-running the script or digging through the chat transcript. The
// stored output is already capped at scriptOutputCap by the capture.
func SetTaskExecutionScriptResult(executionID int64, res ScriptResult) error {
	_, err := store.WriteExec(
		`UPDATE task_executions
		 SET script_exit_code = ?, script_outcome = ?, script_stdout = ?, script_stderr = ?, script_duration_ms = ?
		 WHERE id = ?`,
		res.ExitCode, scriptOutcomeName(res.Outcome), res.Stdout, res.Stderr, res.Duration.Milliseconds(), executionID,
	)
	return err
}

// MarkTaskExecutionsRead marks every finished execution of a task as read.
//
// This is the "mark all read" action. It writes per-execution read_at rather
// than bumping a task-level watermark, because the unread model is per item: a
// watermark cannot express "this one read, that one not", and it would silently
// absorb a run that finished after it was written.
//
// Running executions are skipped: their outcome is not known yet, and marking
// them read would hide the completion the user is waiting for.
func MarkTaskExecutionsRead(taskID int64) error {
	_, err := store.WriteExec(
		`UPDATE task_executions SET read_at = CURRENT_TIMESTAMP
		 WHERE task_id = ? AND read_at IS NULL AND status != 'running'`,
		taskID,
	)
	if err != nil {
		return err
	}
	emitTaskReadEvent(taskID)
	return nil
}

// MarkExecutionRead marks a single execution as read by setting its read_at timestamp.
func MarkExecutionRead(executionID string) error {
	_, err := store.WriteExec(
		"UPDATE task_executions SET read_at = CURRENT_TIMESTAMP WHERE id = ?",
		executionID,
	)
	if err != nil {
		return err
	}
	// Resolve the owning task so the read event can carry task_id. An
	// execution whose task row is gone has nothing to dismiss.
	var taskID int64
	if scanErr := store.ReadDB().QueryRow(
		"SELECT task_id FROM task_executions WHERE id = ?", executionID,
	).Scan(&taskID); scanErr == nil {
		emitTaskReadEvent(taskID)
	}
	return nil
}

// emitTaskReadEvent broadcasts a WS-only task_update{status:"read"} so every
// connected client can dismiss the native notification for that task.
//
// Symmetric with the session path (chat.go UpdateLastRead →
// EmitSessionEventWSOnly): "read" is a UI-sync signal, not a notification — it
// must NOT produce a push or a pending event, or marking a task read would
// itself generate a fresh notification. `read` is deliberately absent from
// IsNotifiableEvent / NativeNotificationPolicy so the client treats it as a
// dismissal cue only. Best-effort: a lookup failure (task deleted mid-flight)
// simply skips the broadcast.
//
// Known limitation (shared with the session path): because the event is
// WS-only, a client that is OFFLINE when the read happens never learns to
// dismiss its stale notification. That does not affect the reported scenario —
// the reader is the one holding the app open, so its WS is connected.
func emitTaskReadEvent(taskID int64) {
	mgr := ws.GetManager()
	if mgr == nil {
		return
	}
	// Guard the read pool: ReadDB() wraps a possibly-nil *sql.DB, and QueryRow
	// on it panics rather than erroring. The callers' WriteExec would normally
	// fail first, but this keeps the "best-effort" contract honest.
	if !store.ReadDBReady() {
		return
	}
	// Targeted query rather than GetTaskByID: only the project path is needed,
	// and the full-row scan is brittle (it fails on any legacy NULL column).
	var projectPath string
	if err := store.ReadDB().QueryRow(
		`SELECT COALESCE(p.path, '') FROM scheduled_tasks s
		 LEFT JOIN projects p ON p.id = s.project_id WHERE s.id = ?`, taskID,
	).Scan(&projectPath); err != nil {
		return
	}
	data := &ws.TaskUpdateData{
		TaskID:      strconv.FormatInt(taskID, 10),
		Status:      "read",
		ProjectPath: projectPath,
	}
	mgr.BroadcastEvent(ws.ServerMessage{
		Type:  ws.MessageTypeEvent,
		ID:    ws.GenerateEventID(),
		Event: "task_update",
		Data:  data,
	})
}

// DeleteTaskExecution deletes a single task execution and archives the
// associated chat session. Running executions cannot be deleted.
func DeleteTaskExecution(executionID int64) error {
	// Fetch execution details
	var sessionID string
	var taskID int64
	var status string
	err := store.ReadDB().QueryRow(
		"SELECT session_id, task_id, status FROM task_executions WHERE id = ?",
		executionID,
	).Scan(&sessionID, &taskID, &status)
	if err != nil {
		return fmt.Errorf("execution not found: %w", err)
	}

	if status == "running" {
		return fmt.Errorf("cannot delete a running execution")
	}

	// Hard-delete the execution row first (conditional on status to prevent TOCTOU race).
	// This must happen BEFORE archiving the session: if the conditional DELETE fails
	// (execution became running between the store.ReadDB() check and this DELETE), the session
	// must remain intact to avoid inconsistent state.
	result, err := store.WriteExec("DELETE FROM task_executions WHERE id = ? AND status != 'running'", executionID)
	if err != nil {
		return fmt.Errorf("failed to delete execution: %w", err)
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		return fmt.Errorf("cannot delete a running execution")
	}

	// Only archive the associated chat session AFTER successful execution deletion.
	var projectPath, backend string
	err = store.ReadDB().QueryRow(
		`SELECT COALESCE(p.path, ''), s.backend FROM chat_sessions s
		   LEFT JOIN projects p ON p.id = s.project_id
		  WHERE s.id = ?`,
		sessionID,
	).Scan(&projectPath, &backend)
	if err == nil {
		if err := ArchiveSession(projectPath, backend, sessionID); err != nil {
			slog.Error(
				"failed to archive session during execution deletion",
				slog.String("session_id", sessionID),
				slog.String("err", err.Error()),
			)
		}
	}

	// Decrement run_count on the parent task (clamp to 0)
	_, _ = store.WriteExec("UPDATE scheduled_tasks SET run_count = MAX(run_count - 1, 0), updated_at = CURRENT_TIMESTAMP WHERE id = ?", taskID)

	return nil
}

// DeleteAllTaskExecutions deletes all non-running executions for a task
// and archives the associated chat sessions.
func DeleteAllTaskExecutions(taskID int64) error {
	// Collect all non-running executions with their session info
	rows, err := store.ReadDB().Query(`
		SELECT te.id, te.session_id, COALESCE(p.path, ''), cs.backend
		FROM task_executions te
		JOIN chat_sessions cs ON cs.id = te.session_id
		LEFT JOIN projects p ON p.id = cs.project_id
		WHERE te.task_id = ? AND te.status != 'running'`, taskID)
	if err != nil {
		return fmt.Errorf("failed to query executions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	type execInfo struct {
		id          int64
		sessionID   string
		projectPath string
		backend     string
	}
	var execs []execInfo
	for rows.Next() {
		var ei execInfo
		if rows.Scan(&ei.id, &ei.sessionID, &ei.projectPath, &ei.backend) == nil {
			execs = append(execs, ei)
		}
	}

	// Archive chat sessions
	for _, ei := range execs {
		if err := ArchiveSession(ei.projectPath, ei.backend, ei.sessionID); err != nil {
			slog.Error(
				"failed to archive session during bulk execution deletion",
				slog.String("session_id", ei.sessionID),
				slog.String("err", err.Error()),
			)
		}
	}

	// Hard-delete all non-running execution rows
	_, _ = store.WriteExec("DELETE FROM task_executions WHERE task_id = ? AND status != 'running'", taskID)

	// Reset run_count to match remaining (running) executions
	var runningCount int
	_ = store.ReadDB().QueryRow("SELECT COUNT(*) FROM task_executions WHERE task_id = ?", taskID).Scan(&runningCount)
	_, _ = store.WriteExec("UPDATE scheduled_tasks SET run_count = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?", runningCount, taskID)

	return nil
}

// HasUnreadTasks checks if any task for the given project has unread executions.
func HasUnreadTasks(projectPath string) (bool, error) {
	var count int
	var err error
	if projectPath == "" {
		err = store.ReadDB().QueryRow(
			`SELECT COUNT(*) FROM scheduled_tasks s
			 WHERE (SELECT COUNT(*) FROM task_executions e
			      WHERE e.task_id = s.id AND e.read_at IS NULL AND e.status NOT IN ('running', 'skipped')) > 0`,
		).Scan(&count)
	} else {
		projectID, idErr := store.ProjectIDForPath(projectPath)
		if idErr != nil {
			return false, idErr
		}
		err = store.ReadDB().QueryRow(
			`SELECT COUNT(*) FROM scheduled_tasks s
			 WHERE s.project_id = ?
			 AND (SELECT COUNT(*) FROM task_executions e
			      WHERE e.task_id = s.id AND e.read_at IS NULL AND e.status NOT IN ('running', 'skipped')) > 0`,
			projectID,
		).Scan(&count)
	}
	return count > 0, err
}

// triggerModeOrDefault normalizes an empty trigger mode to "cron" so existing
// tasks (and callers that do not set it) keep their cron behavior.
func triggerModeOrDefault(task *model.ScheduledTask) string {
	if task.TriggerMode == "" {
		return "cron"
	}
	return task.TriggerMode
}

// targetKindOrDefault normalizes the execution target. An empty value is the
// schema default "prompt"; only an explicit "workflow" takes the other path.
func targetKindOrDefault(task *model.ScheduledTask) string {
	if task.TargetKind == "" {
		return "prompt"
	}
	return task.TargetKind
}

// —— 应用自建任务的按归属查询 ——
//
// 托管应用可以给自己注册定时任务（见 internal/handler/apps_task.go）。这些
// 函数让应用只能看见、只能力操作自己的那张子集：每条查询都带 app_id，不依赖
// 调用方记得先过滤。
//
// 用 app_id 而不是"取全部再在 handler 里筛"：过滤写在 SQL 里，漏写的可能就
// 只有这一处，而漏在 handler 里每加一个入口就多一次机会。

// ListTasksByAppID 列出某个应用建的全部任务（含已暂停的，应用要看得到自己
// 建了什么）。按创建时间倒序，与用户在任务面板里看到的口径一致。
func ListTasksByAppID(appID string) ([]*model.ScheduledTask, error) {
	if !store.DBReady() {
		return nil, fmt.Errorf("database is not ready")
	}
	rows, err := store.ReadDB().Query(
		`SELECT s.id, COALESCE(p.path, ''), s.name, s.cron_expr, s.agent_id, s.prompt, s.script, s.script_timeout,
		        s.session_id, s.trigger_mode, s.event_types, s.app_id,
		        s.status, s.repeat_mode, s.max_runs, s.last_run_at, s.next_run_at, s.run_count,
		        s.created_at, s.updated_at
		 FROM scheduled_tasks s
		 LEFT JOIN projects p ON p.id = s.project_id
		 WHERE s.app_id = ?
		 ORDER BY s.created_at DESC`,
		appID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []*model.ScheduledTask
	for rows.Next() {
		var t model.ScheduledTask
		var lastRun, nextRun sql.NullTime
		if err := rows.Scan(
			&t.ID, &t.ProjectPath, &t.Name, &t.CronExpr, &t.AgentID, &t.Prompt, &t.Script, &t.ScriptTimeout,
			&t.SessionID, &t.TriggerMode, &t.EventTypes, &t.AppID,
			&t.Status, &t.RepeatMode, &t.MaxRuns, &lastRun, &nextRun, &t.RunCount,
			&t.CreatedAt, &t.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if lastRun.Valid {
			t.LastRunAt = &lastRun.Time
		}
		if nextRun.Valid {
			t.NextRunAt = &nextRun.Time
		}
		out = append(out, &t)
	}
	return out, rows.Err()
}

// TaskAppID 返回一个任务的归属应用（"" = 用户建的）。
// 任务不存在时返回错误——调用方要能把"没有这条任务"和"这条任务不属于你"分开
// 处理（对外都报 404，但内部要知道是哪一种）。
func TaskAppID(taskID int64) (string, error) {
	// 数据库没起来时不能说"这个任务不存在"——那是把"暂时读不到"和"真的没有"
	// 混为一谈，调用方会据此报一个错误的原因。返回明确的错误，让上层报 500。
	if !store.DBReady() {
		return "", fmt.Errorf("database is not ready")
	}
	var appID string
	err := store.ReadDB().QueryRow(
		`SELECT app_id FROM scheduled_tasks WHERE id = ?`, taskID,
	).Scan(&appID)
	return appID, err
}

// DeleteTasksByAppID 删掉某个应用建的全部任务，返回删掉的数量。
//
// 走的是和用户点删除同一条路（Scheduler.RemoveTask）：它会摘 cron 条目、
// 归档执行过的会话、清 task_executions。**不要**在这里另写一条裸 DELETE——
// 那样 cron 里会留着一个指向已删行的条目，触发时报"任务不存在"。
// taskIDsByApp 收齐某个应用建的全部任务 id。
// 先把 id 收齐再删：SetMaxOpenConns(1) 下在遍历 rows 的同时写库会卡死。
func taskIDsByApp(appID string) ([]int64, error) {
	rows, err := store.ReadDB().Query(`SELECT id FROM scheduled_tasks WHERE app_id = ?`, appID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

func DeleteTasksByAppID(appID string) (int, error) {
	if appID == "" {
		return 0, fmt.Errorf("app id is required")
	}
	if !store.DBReady() {
		return 0, fmt.Errorf("database is not ready")
	}
	ids, err := taskIDsByApp(appID)
	if err != nil {
		return 0, err
	}

	sched := GlobalScheduler
	if sched == nil {
		// 没有调度器时也要把行删掉：应用已经删了，留着任务只会被读到。
		for _, id := range ids {
			_, _ = store.WriteExec("DELETE FROM task_executions WHERE task_id = ?", id)
			_, _ = store.WriteExec("DELETE FROM scheduled_tasks WHERE id = ?", id)
		}
		return len(ids), nil
	}
	for _, id := range ids {
		sched.RemoveTask(id)
	}
	return len(ids), nil
}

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

// WorkflowRunCancelHook 取消某条运行会话对应的未结束运行。
//
// 归档/删除一条运行会话后，那条运行再也收不到回答或取消操作，却仍是非终态
// （例如 paused，等你处理）——工作流的「有未结束运行就只读」判断会一直成立，
// 流程就再也编不了。会话离开可见列表时必须把运行结束掉，这件事在工作流
// 插件里（引擎与运行表只在那边），service 只暴露这个窄钩子，与
// SetWorkflowTaskRunner 同一套做法。
var WorkflowRunCancelHook func(sessionID string)

// SetWorkflowRunCancelHook installs the hook from the workflow plugin's init().
func SetWorkflowRunCancelHook(fn func(sessionID string)) {
	WorkflowRunCancelHook = fn
}

// WorkflowCardAnswerHook 把节点会话里提问卡的答案交给工作流引擎续跑。
//
// 普通会话的提问卡答案由 EnqueueCardAnswerMessage 作为一条用户消息发出、
// 直接起一轮对话；工作流节点会话不同：阻塞方是 workflow 引擎里的那次节点
// 执行，答案必须走 AnswerQuestion 才会把节点标回 pending 并重新调度。返回
// true 表示已由工作流引擎接管，调用方不再按普通聊天消息发送。
var WorkflowCardAnswerHook func(sessionID, content string) bool

// SetWorkflowCardAnswerHook installs the hook from the workflow plugin's init().
func SetWorkflowCardAnswerHook(fn func(sessionID, content string) bool) {
	WorkflowCardAnswerHook = fn
}

// WorkflowHandoffHook 把节点会话里交接卡（handoff）的「提交到下一步」交给
// 工作流引擎：那一步的产出就是卡里的交接内容、走向就是卡里的 routes，节点
// 随之收尾并判定出边（或从这一步重跑）。返回空串表示已接受；非空串是拒绝
// 原因（给用户看，调用方回 409 且不落结算行）。
var WorkflowHandoffHook func(sessionID, cardID string) string

// SetWorkflowHandoffHook installs the hook from the workflow plugin's init().
func SetWorkflowHandoffHook(fn func(sessionID, cardID string) string) {
	WorkflowHandoffHook = fn
}

// WorkflowNodeSessionChatHook 把一条「定时投给节点会话」的消息送进那次节点
// 执行（插件侧才知道该执行还在不在）。返回非空 reason 表示这次投递被取消，
// 调用方把它记到定时消息上（如到点时那次执行已经结束）。
//
// 普通会话的定时投递走 EnqueueAndMaybeStart；节点会话是隐藏行，直接投会给它
// 起一条脱离工作流的普通对话，所以这里单独一条窄钩子。
var WorkflowNodeSessionChatHook func(sessionID, content string, files []model.FileEntry) string

// SetWorkflowNodeSessionChatHook installs the hook from the workflow plugin's init().
func SetWorkflowNodeSessionChatHook(fn func(sessionID, content string, files []model.FileEntry) string) {
	WorkflowNodeSessionChatHook = fn
}

// WorkflowRunnableHook 报告一条流程当前能不能运行：空串 = 能跑，非空是第一条
// 待处理问题（给用户看）。半成品流程能保存，但定时任务不允许绑定它。
// 判定逻辑只在 workflow 插件里（checkWorkflow），这里只留一条窄钩子。
var WorkflowRunnableHook func(workflowID string) string

// SetWorkflowRunnableHook installs the hook from the workflow plugin's init().
func SetWorkflowRunnableHook(fn func(workflowID string) string) {
	WorkflowRunnableHook = fn
}

// HasActiveWorkflowRun reports whether this task already has an unfinished
// workflow run. taskRunning is an in-memory flag released when executeTask
// returns, and a workflow trigger returns as soon as the run is created, so the
// old LoadOrStore check cannot answer this question.
func HasActiveWorkflowRun(taskID int64) bool {
	var n int
	err := store.ReadDB().QueryRow(
		`SELECT COUNT(*) FROM workflow_runs
		 WHERE trigger_ref = ? AND status IN ('pending','running','paused')`,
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
	// Only the execution row that is still 'running' gets settled: a run that
	// was cancelled (e.g. a timed wait_timeout) settles its row to failed and
	// can later be resumed to completion — that second settle must not rewrite
	// an already-finished verdict. The same guard keeps a resumed run from
	// re-notifying a verdict that was already reported.
	res, err := store.WriteExec(`UPDATE task_executions SET status = ? WHERE id = ? AND status = 'running'`, status, execID)
	if err != nil {
		slog.Warn("workflow task: failed to settle execution", slog.Int64("execution_id", execID), slog.String("err", err.Error()))
	}
	if n, rerr := res.RowsAffected(); rerr == nil && n == 0 {
		// Already settled: leave the verdict and do not re-notify.
		if GlobalScheduler != nil {
			GlobalScheduler.runningExecutions.Delete(fmt.Sprintf("%d", execID))
		}
		return
	}
	// Pin the execution to the run's LAST assistant reply so the execution
	// detail page has something to show. A workflow run writes many replies
	// (one per node), each in its own node session — the run session is a shell
	// with no chat_history of its own — so there is no single "this run's reply"
	// the way a prompt task has; the last one carries the conclusion (or the
	// judge's verdict on a failure). Without the pin the detail page renders a
	// bare "No text output" over a run that answered at length.
	// Fills an EMPTY pin only: the run never gets a retry pinned elsewhere,
	// and re-pinning on a settle would overwrite a live view's anchor.
	if sessionID != "" {
		pinExecutionStart(execID, lastWorkflowRunAssistantMessageID(sessionID))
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

// lastWorkflowRunAssistantMessageID returns the newest finalized assistant
// message across a workflow run's node sessions (0 when there is none).
//
// The run session itself holds no chat rows: every node execution writes to its
// own node session, and workflow_run_nodes records which sessions the run used
// (internal/wfhistory). The newest message id is the last node's conclusion.
func lastWorkflowRunAssistantMessageID(runSessionID string) int64 {
	var lastMsgID int64
	for _, sid := range WorkflowRunAggregateSessionIDs(runSessionID) {
		var id int64
		if err := store.ReadDB().QueryRow(
			`SELECT id FROM chat_history WHERE session_id = ? AND role = 'assistant' AND streaming = 0 ORDER BY id DESC LIMIT 1`,
			sid,
		).Scan(&id); err == nil && id > lastMsgID {
			lastMsgID = id
		}
	}
	return lastMsgID
}

// startWorkflowTask is the scheduler-side half of a workflow trigger. It records
// the execution row, asks the plugin to create the run, links the two, and
// returns without waiting for the run to finish.
func (s *Scheduler) startWorkflowTask(ctx context.Context, task *model.ScheduledTask, projectPath, triggerType, input string) {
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
		Input:       input,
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

// GetTaskByWebhookToken resolves the task a public webhook call addresses.
//
// An unknown or empty token yields an error; callers must answer 404 without
// distinguishing "no such token" from "token belongs to a deleted task" so the
// endpoint cannot be used to probe for valid tokens.
//
// Lives here (not in webhook_task_trigger_aliases.go) because it reads
// taskFullColumns / scanScheduledTask, which are this file's.
func GetTaskByWebhookToken(token string) (*model.ScheduledTask, error) {
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("webhook token is empty")
	}
	var t model.ScheduledTask
	// The trailing `<> ''` predicate is what lets SQLite use the partial index
	// idx_tasks_webhook_token (created with the same WHERE clause); without it
	// every public webhook call is a full table scan.
	row := store.ReadDB().QueryRow(
		`SELECT `+taskFullColumns+`
		FROM scheduled_tasks s
		LEFT JOIN projects p ON p.id = s.project_id
		WHERE s.webhook_token = ? AND s.webhook_token <> ''`,
		token,
	)
	if err := scanScheduledTask(&t, row.Scan); err != nil {
		return nil, err
	}
	return &t, nil
}

// RegenerateWebhookToken issues a fresh token for a webhook task, invalidating
// the old URL. Returns the new token.
func RegenerateWebhookToken(taskID int64) (string, error) {
	token, err := GenerateWebhookToken()
	if err != nil {
		return "", err
	}
	if _, err := store.WriteExec(
		"UPDATE scheduled_tasks SET webhook_token = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		token, taskID,
	); err != nil {
		return "", err
	}
	return token, nil
}

// TriggerTaskWithWebhookContext starts one webhook-triggered run in the
// background.
//
// Like the mail path it does NOT block: the HTTP caller is waiting for a quick
// answer and a run takes minutes. The outcome tells the HTTP layer what
// happened, so it can answer honestly instead of reporting success for a run
// that never started.
func (s *Scheduler) TriggerTaskWithWebhookContext(id int64, wc WebhookEventContext) WebhookTriggerOutcome {
	if s.TasksDisabled() {
		slog.Debug("webhook task suppressed: tasks are disabled", slog.Int64("task_id", id))
		return WebhookTriggerDropped
	}
	task, err := GetTaskByID(id)
	if err != nil {
		slog.Warn("webhook task not found", slog.Int64("task_id", id), slog.String("err", err.Error()))
		return WebhookTriggerDropped
	}
	if _, loaded := s.taskRunning.LoadOrStore(id, struct{}{}); loaded {
		slog.Info("webhook task deferred: already running", slog.Int64("task_id", id))
		return WebhookTriggerBusy
	}
	go s.executeTask(task, task.ProjectPath, "webhook", nil, nil, &wc)
	return WebhookTriggered
}
