package service_test

import (
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"clawbench/internal/store"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/ws"

	_ "modernc.org/sqlite"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// schedulerSchema is the same schema used in chat_test.go but scoped locally
// to avoid variable name conflicts within the same test package.
const schedulerSchema = `
CREATE TABLE IF NOT EXISTS chat_history (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id INTEGER NOT NULL,
	role TEXT NOT NULL CHECK(role IN ('user', 'assistant', 'system')),
	content TEXT NOT NULL,
			preview TEXT NOT NULL DEFAULT '',
	files TEXT,
	session_id TEXT,
	backend TEXT NOT NULL DEFAULT 'claude',
	agent_id TEXT DEFAULT '',
	injected INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
	streaming INTEGER NOT NULL DEFAULT 0,
	indexed INTEGER NOT NULL DEFAULT 0,
	queue_id TEXT DEFAULT '',
	queued INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	completed_at DATETIME
);
CREATE TABLE IF NOT EXISTS projects (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	path TEXT NOT NULL,
	forge_bind_opt_out INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(path)
);
CREATE TABLE IF NOT EXISTS chat_sessions (
	id TEXT PRIMARY KEY,
	project_id INTEGER NOT NULL,
	backend TEXT NOT NULL,
	title TEXT NOT NULL,
	agent_name TEXT NOT NULL DEFAULT '',
	agent_id TEXT DEFAULT '',
	agent_source TEXT DEFAULT 'default',
	model TEXT DEFAULT '',
	session_type TEXT NOT NULL DEFAULT 'chat',
	group_id TEXT DEFAULT '',
	external_session_id TEXT DEFAULT '',
	title_renamed INTEGER NOT NULL DEFAULT 0,
	title_source TEXT NOT NULL DEFAULT '',
	archived INTEGER NOT NULL DEFAULT 0,
	deleted_at DATETIME,
	sort_order INTEGER NOT NULL DEFAULT 0,
	last_read_at DATETIME,
	awaiting_user_at DATETIME,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(backend, id)
);
CREATE TABLE IF NOT EXISTS scheduled_tasks (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id INTEGER NOT NULL,
	name TEXT NOT NULL,
	cron_expr TEXT NOT NULL,
	agent_id TEXT NOT NULL,
	prompt TEXT NOT NULL,
	script TEXT NOT NULL DEFAULT '',
	script_timeout INTEGER NOT NULL DEFAULT 0,
	session_id TEXT,
	target_session_id TEXT NOT NULL DEFAULT '',
	target_kind TEXT NOT NULL DEFAULT 'prompt',
	workflow_id TEXT NOT NULL DEFAULT '',
	trigger_mode TEXT NOT NULL DEFAULT 'cron',
	event_types TEXT NOT NULL DEFAULT '',
	mail_account_id INTEGER NOT NULL DEFAULT 0,
	mail_folder TEXT NOT NULL DEFAULT '',
	mail_from TEXT NOT NULL DEFAULT '',
	mail_subject TEXT NOT NULL DEFAULT '',
	mail_body TEXT NOT NULL DEFAULT '',
	mail_has_attachment INTEGER NOT NULL DEFAULT 0,
	webhook_token TEXT NOT NULL DEFAULT '',
			app_id TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'active',
	repeat_mode TEXT NOT NULL DEFAULT 'unlimited',
	max_runs INTEGER DEFAULT 0,
	last_run_at DATETIME,
	next_run_at DATETIME,
	run_count INTEGER DEFAULT 0,
	last_read_at DATETIME,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS task_executions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	task_id INTEGER NOT NULL,
	session_id TEXT NOT NULL,
	trigger_type TEXT NOT NULL DEFAULT 'auto',
	status TEXT NOT NULL DEFAULT 'running',
	read_at DATETIME,
	message_id INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_executions_task ON task_executions(task_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_history_session ON chat_history(project_id, backend, session_id, created_at);
CREATE INDEX IF NOT EXISTS idx_sessions_project_backend ON chat_sessions(project_id, backend);
CREATE INDEX IF NOT EXISTS idx_executions_session ON task_executions(session_id);
`

func setupSchedulerDB(t *testing.T) *sql.DB { //nolint:unparam // test helper: DB used implicitly via global state
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	assert.NoError(t, err)
	db.SetMaxOpenConns(1) // Required for :memory: SQLite — all queries must use the same connection
	_, err = db.Exec(schedulerSchema)
	assert.NoError(t, err)
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		db.Close()
	})
	return db
}

func setupScheduler(t *testing.T) (*service.Scheduler, func()) {
	t.Helper()
	setupSchedulerDB(t)
	s := service.NewScheduler()
	return s, func() { s.Stop() }
}

// helperTask returns a valid ScheduledTask for testing.
func helperTask(overrides ...func(*model.ScheduledTask)) *model.ScheduledTask {
	task := &model.ScheduledTask{
		ProjectPath: "/test-project",
		Name:        "Test Task",
		CronExpr:    "0 * * * *", // every hour
		AgentID:     "agent1",
		Prompt:      "test prompt",
		RepeatMode:  "unlimited",
	}
	for _, fn := range overrides {
		fn(task)
	}
	return task
}

// ---------- NewScheduler ----------

func TestNewScheduler(t *testing.T) {
	s := service.NewScheduler()
	assert.NotNil(t, s)
}

func TestTaskCount_Empty(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	assert.Equal(t, 0, s.TaskCount())
}

func TestTaskCount_AfterAddTask(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	err := s.LoadTasksFromDB("")
	assert.NoError(t, err)

	task := helperTask()
	err = s.AddTask(task)
	assert.NoError(t, err)

	assert.Equal(t, 1, s.TaskCount())
}

func TestTaskCount_AfterRemoveTask(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	err := s.LoadTasksFromDB("")
	assert.NoError(t, err)

	task := helperTask()
	err = s.AddTask(task)
	assert.NoError(t, err)
	assert.Equal(t, 1, s.TaskCount())

	// Get the task ID from DB
	tasks, err := service.GetTasks("")
	assert.NoError(t, err)
	assert.Len(t, tasks, 1)

	s.RemoveTask(tasks[0].ID)
	assert.Equal(t, 0, s.TaskCount())
}

// ---------- Start / Stop ----------

func TestSchedulerStartStop(t *testing.T) {
	s := service.NewScheduler()
	s.Start()
	s.Stop()
	// Should not panic
}

func TestSchedulerStopWithoutStart(t *testing.T) {
	s := service.NewScheduler()
	s.Stop()
	// Should not panic even if never started
}

// ---------- GetTasks ----------

func TestGetTasks_Empty(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	tasks, err := service.GetTasks("/project")
	assert.NoError(t, err)
	assert.Empty(t, tasks)
}

func TestGetTasks_AllProjects(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	_, _ = store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj1"), "Task 1", "0 * * * *", "agent1", "prompt1", "", "active", "unlimited", now, now,
	)
	_, _ = store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj2"), "Task 2", "0 * * * *", "agent1", "prompt2", "", "active", "unlimited", now, now,
	)

	tasks, err := service.GetTasks("")
	assert.NoError(t, err)
	assert.Len(t, tasks, 2)

	tasks, err = service.GetTasks("/proj1")
	assert.NoError(t, err)
	assert.Len(t, tasks, 1)
	assert.Equal(t, int64(1), tasks[0].ID)
}

func TestGetTasks_OrdersByCreatedAtDesc(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	_, _ = store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "First", "0 * * * *", "agent1", "p", "", "active", "unlimited", now.Add(-1*time.Hour), now,
	)
	_, _ = store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Second", "0 * * * *", "agent1", "p", "", "active", "unlimited", now, now,
	)

	tasks, err := service.GetTasks("/proj")
	assert.NoError(t, err)
	assert.Len(t, tasks, 2)
	// newer first (higher auto-increment ID = created later)
	assert.True(t, tasks[0].ID > tasks[1].ID, "newer task should come first")
}

// ---------- GetTaskByID ----------

func TestGetTaskByID(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, max_runs, run_count, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Task 1", "0 * * * *", "agent1", "prompt1", "sess-1", "active", "unlimited", 0, 3, now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	task, err := service.GetTaskByID(taskID)
	assert.NoError(t, err)
	assert.Equal(t, taskID, task.ID)
	assert.Equal(t, store.NormalizeProjectPath("/proj"), task.ProjectPath)
	assert.Equal(t, "Task 1", task.Name)
	assert.Equal(t, "0 * * * *", task.CronExpr)
	assert.Equal(t, "agent1", task.AgentID)
	assert.Equal(t, "prompt1", task.Prompt)
	assert.Equal(t, "sess-1", task.SessionID)
	assert.Equal(t, "active", task.Status)
	assert.Equal(t, "unlimited", task.RepeatMode)
	assert.Equal(t, 3, task.RunCount)
}

func TestGetTaskByID_NotFound(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	_, err := service.GetTaskByID(99999)
	assert.Error(t, err)
	assert.Equal(t, sql.ErrNoRows, err)
}

// ---------- AddTask ----------

func TestAddTask(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	task := helperTask()
	err := s.AddTask(task)
	assert.NoError(t, err)
	assert.NotZero(t, task.ID, "ID should be auto-generated")
	assert.Equal(t, "active", task.Status)
	assert.NotNil(t, task.NextRunAt, "NextRunAt should be calculated")
	assert.False(t, task.CreatedAt.IsZero(), "CreatedAt should be set")
	assert.False(t, task.UpdatedAt.IsZero(), "UpdatedAt should be set")

	// Verify persisted in DB
	persisted, err := service.GetTaskByID(task.ID)
	assert.NoError(t, err)
	assert.Equal(t, task.Name, persisted.Name)
	// The read path resolves the project through the registry, which stores the
	// canonical path — the input literal is not necessarily canonical (on Windows
	// filepath.Abs("/test-project") is drive-rooted).
	assert.Equal(t, store.NormalizeProjectPath(task.ProjectPath), persisted.ProjectPath)
}

func TestAddTask_InvalidCronExpr(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	task := helperTask(func(t *model.ScheduledTask) {
		t.CronExpr = "invalid-cron"
	})
	err := s.AddTask(task)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid cron expression")
}

func TestAddTask_SetsStatusToActive(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	task := helperTask(func(t *model.ScheduledTask) {
		t.Status = "paused" // try to set a different status
	})
	err := s.AddTask(task)
	assert.NoError(t, err)
	assert.Equal(t, "active", task.Status, "AddTask should always set status to active")
}

func TestAddTask_GeneratesUniqueIDs(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	task1 := helperTask()
	task2 := helperTask()
	assert.NoError(t, s.AddTask(task1))
	assert.NoError(t, s.AddTask(task2))
	assert.NotEqual(t, task1.ID, task2.ID, "each task should get a unique ID")
}

func TestAddTask_AutoIncrementID(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	task := helperTask()
	assert.NoError(t, s.AddTask(task))
	assert.True(t, task.ID > 0, "auto-increment ID should be a positive integer")
}

// ---------- RemoveTask ----------

func TestRemoveTask(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	task := helperTask()
	assert.NoError(t, s.AddTask(task))

	s.RemoveTask(task.ID)

	// Task should be hard-deleted from DB
	_, err := service.GetTaskByID(task.ID)
	assert.Error(t, err, "hard-deleted task should not be found")

	// Should not appear in GetTasks
	tasks, err := service.GetTasks(task.ProjectPath)
	assert.NoError(t, err)
	assert.Empty(t, tasks)
}

func TestRemoveTask_NonExistentDoesNotPanic(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	// Removing a task that was never added should not panic
	s.RemoveTask(99999)
}

// ---------- PauseTask ----------

func TestPauseTask(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	task := helperTask()
	assert.NoError(t, s.AddTask(task))

	assert.NotNil(t, task.NextRunAt, "active task should have a next run time")
	s.PauseTask(task.ID)

	// Task should be marked as paused in DB
	persisted, err := service.GetTaskByID(task.ID)
	assert.NoError(t, err)
	assert.Equal(t, "paused", persisted.Status)
	// Paused tasks should no longer show a stale next run time in the UI
	assert.Nil(t, persisted.NextRunAt, "paused task should have nil next_run_at")

	// Paused tasks should still appear in GetTasks (not deleted)
	tasks, err := service.GetTasks(task.ProjectPath)
	assert.NoError(t, err)
	assert.Len(t, tasks, 1)
}

func TestPauseTask_NonExistentDoesNotPanic(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	s.PauseTask(99999)
	// Should not panic
}

// ---------- ResumeTask ----------

func TestNextRunAt_TimeZoneRoundTrip(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	task := helperTask()
	assert.NoError(t, s.AddTask(task))

	// Write a next_run_at in a non-UTC fixed offset (simulating a server whose
	// local timezone is UTC+8). The absolute instant must survive the SQLite
	// DATETIME round-trip unchanged — otherwise the "next run" shown in the UI
	// would drift by the UTC offset. The zone abbreviation is letter-only (CST,
	// as real IANA zones like Asia/Shanghai produce) so the driver's time parser
	// recognizes it; a digit-bearing FixedZone name like "UTC+8" is not a real
	// server timezone.
	loc := time.FixedZone("CST", 8*60*60)
	written := time.Date(2026, 12, 31, 8, 0, 0, 0, loc) // 08:00 +0800 == 00:00 UTC
	_, err := store.WriteExec("UPDATE scheduled_tasks SET next_run_at = ? WHERE id = ?", written, task.ID)
	assert.NoError(t, err)

	persisted, err := service.GetTaskByID(task.ID)
	assert.NoError(t, err)
	assert.NotNil(t, persisted.NextRunAt)
	// Equal compares the instant regardless of the time.Location each side
	// carries — proves no wall-clock offset was introduced by the round-trip.
	assert.True(t, persisted.NextRunAt.Equal(written), "next_run_at must survive the SQLite round-trip as the same instant")
}

func TestResumeTask(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	task := helperTask()
	assert.NoError(t, s.AddTask(task))

	s.PauseTask(task.ID)

	err := s.ResumeTask(task.ID)
	assert.NoError(t, err)

	persisted, err := service.GetTaskByID(task.ID)
	assert.NoError(t, err)
	assert.Equal(t, "active", persisted.Status)
	// Resume should recompute a fresh next run time (was cleared by pause)
	assert.NotNil(t, persisted.NextRunAt, "resumed task should have a recomputed next_run_at")
	assert.True(t, persisted.NextRunAt.After(time.Now()), "resumed next_run_at should be in the future")
}

func TestResumeTask_NotPaused(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	task := helperTask()
	assert.NoError(t, s.AddTask(task))

	// Task is active, not paused - should error
	err := s.ResumeTask(task.ID)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not paused")
}

func TestResumeTask_NonExistent(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	err := s.ResumeTask(99999)
	assert.Error(t, err)
}

func TestResumeTask_AfterRemove(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	task := helperTask()
	assert.NoError(t, s.AddTask(task))

	s.RemoveTask(task.ID)

	// Deleted task no longer exists, so resume should fail
	err := s.ResumeTask(task.ID)
	assert.Error(t, err)
}

// ---------- UpdateTask ----------

func TestUpdateTask(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	task := helperTask()
	assert.NoError(t, s.AddTask(task))

	// Update the task
	task.Name = "Updated Name"
	task.Prompt = "updated prompt"
	err := s.UpdateTask(task)
	assert.NoError(t, err)

	persisted, err := service.GetTaskByID(task.ID)
	assert.NoError(t, err)
	assert.Equal(t, "Updated Name", persisted.Name)
	assert.Equal(t, "updated prompt", persisted.Prompt)
}

func TestUpdateTask_ChangeCronExpr(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	task := helperTask()
	assert.NoError(t, s.AddTask(task))

	task.CronExpr = "0 0 * * *" // daily
	err := s.UpdateTask(task)
	assert.NoError(t, err)

	persisted, err := service.GetTaskByID(task.ID)
	assert.NoError(t, err)
	assert.Equal(t, "0 0 * * *", persisted.CronExpr)
}

func TestUpdateTask_InvalidCronExpr(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	task := helperTask()
	assert.NoError(t, s.AddTask(task))

	task.CronExpr = "not-valid"
	err := s.UpdateTask(task)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid cron expression")
}

func TestUpdateTask_PausedTaskDoesNotReregister(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	task := helperTask()
	assert.NoError(t, s.AddTask(task))
	s.PauseTask(task.ID)

	// Reload the task from DB so Status reflects the paused state
	pausedTask, err := service.GetTaskByID(task.ID)
	assert.NoError(t, err)

	// Update a paused task - should not re-register with cron
	pausedTask.Name = "Updated Paused"
	err = s.UpdateTask(pausedTask)
	assert.NoError(t, err)

	persisted, err := service.GetTaskByID(task.ID)
	assert.NoError(t, err)
	assert.Equal(t, "Updated Paused", persisted.Name)
	// Task stays paused in DB since we updated a paused task
	assert.Equal(t, "paused", persisted.Status)
}

// ---------- LoadTasksFromDB ----------

func TestLoadTasksFromDB(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	// Insert tasks directly into DB
	now := time.Now()
	_, _ = store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Active Task", "0 * * * *", "agent1", "p", "", "active", "unlimited", now, now,
	)
	_, _ = store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Paused Task", "0 * * * *", "agent1", "p", "", "paused", "unlimited", now, now,
	)

	err := s.LoadTasksFromDB("/proj")
	assert.NoError(t, err)

	// Active task should be loaded; paused task should be skipped
	// Get the active task's ID
	var activeID int64
	store.UnsafeDBForTest().QueryRow("SELECT id FROM scheduled_tasks WHERE status = 'active' AND project_id = (SELECT id FROM projects WHERE path = ?)", store.NormalizeProjectPath("/proj")).Scan(&activeID)

	// We verify by checking that the active task can be removed without error
	s.RemoveTask(activeID)

	_, err = service.GetTaskByID(activeID)
	assert.Error(t, err, "hard-deleted task should not be found")
}

func TestLoadTasksFromDB_AllProjects(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	_, _ = store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj1"), "Task 1", "0 * * * *", "agent1", "p", "", "active", "unlimited", now, now,
	)
	_, _ = store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj2"), "Task 2", "0 * * * *", "agent1", "p", "", "active", "unlimited", now, now,
	)

	err := s.LoadTasksFromDB("") // empty = all projects
	assert.NoError(t, err)

	// Both tasks should be loaded — verify by getting their IDs and removing them
	var id1, id2 int64
	store.UnsafeDBForTest().QueryRow("SELECT id FROM scheduled_tasks WHERE project_id = (SELECT id FROM projects WHERE path = ?)", store.NormalizeProjectPath("/proj1")).Scan(&id1)
	store.UnsafeDBForTest().QueryRow("SELECT id FROM scheduled_tasks WHERE project_id = (SELECT id FROM projects WHERE path = ?)", store.NormalizeProjectPath("/proj2")).Scan(&id2)

	s.RemoveTask(id1)
	s.RemoveTask(id2)

	_, err1 := service.GetTaskByID(id1)
	_, err2 := service.GetTaskByID(id2)
	assert.Error(t, err1, "hard-deleted task should not be found")
	assert.Error(t, err2, "hard-deleted task should not be found")
}

func TestLoadTasksFromDB_InvalidCronSkipped(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	_, _ = store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Bad Cron", "invalid", "agent1", "p", "", "active", "unlimited", now, now,
	)

	// Should not error — invalid cron tasks are logged and skipped
	err := s.LoadTasksFromDB("/proj")
	assert.NoError(t, err)
}

func TestLoadTasksFromDB_EmptyDB(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	err := s.LoadTasksFromDB("/proj")
	assert.NoError(t, err)
}

// ---------- AddTaskExecution ----------

func TestAddTaskExecution(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	// Insert a task
	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Task", "0 * * * *", "agent1", "p", "", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	_, err = service.AddTaskExecution(taskID, "session-abc", "auto")
	assert.NoError(t, err)

	// Verify the execution was recorded
	var count int
	err = store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM task_executions WHERE task_id = ?", taskID).Scan(&count)
	assert.NoError(t, err)
	assert.Equal(t, 1, count)

	var fetchedSessionID string
	err = store.UnsafeDBForTest().QueryRow("SELECT session_id FROM task_executions WHERE task_id = ?", taskID).Scan(&fetchedSessionID)
	assert.NoError(t, err)
	assert.Equal(t, "session-abc", fetchedSessionID)
}

func TestAddTaskExecution_MultipleExecutions(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Task", "0 * * * *", "agent1", "p", "", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	_, err = service.AddTaskExecution(taskID, "session-1", "auto")
	assert.NoError(t, err)
	_, err = service.AddTaskExecution(taskID, "session-2", "auto")
	assert.NoError(t, err)

	var count int
	err = store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM task_executions WHERE task_id = ?", taskID).Scan(&count)
	assert.NoError(t, err)
	assert.Equal(t, 2, count)
}

func TestUpdateExecutionStatus(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Task", "0 * * * *", "agent1", "p", "", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	_, err = service.AddTaskExecution(taskID, "session-abc", "auto")
	assert.NoError(t, err)

	// Verify default status is 'running'
	var status string
	err = store.UnsafeDBForTest().QueryRow("SELECT status FROM task_executions WHERE session_id = ?", "session-abc").Scan(&status)
	assert.NoError(t, err)
	assert.Equal(t, "running", status)

	// Update to cancelled
	err = service.UpdateExecutionStatus("session-abc", "cancelled")
	assert.NoError(t, err)

	err = store.UnsafeDBForTest().QueryRow("SELECT status FROM task_executions WHERE session_id = ?", "session-abc").Scan(&status)
	assert.NoError(t, err)
	assert.Equal(t, "cancelled", status)
}

func TestUpdateTaskStats(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, run_count, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Stats Task", "0 * * * *", "agent1", "p", "", "active", "unlimited", 0, now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	task, err := service.GetTaskByID(taskID)
	assert.NoError(t, err)
	assert.Equal(t, 0, task.RunCount)

	service.UpdateTaskStats(task)

	updated, err := service.GetTaskByID(taskID)
	assert.NoError(t, err)
	assert.Equal(t, 1, updated.RunCount)
	assert.NotNil(t, updated.LastRunAt)
	// Status should remain "active" since UpdateTaskStats no longer overwrites it
	assert.Equal(t, "active", updated.Status)
}

// TestUpdateTaskStats_DoesNotOverwritePausedStatus verifies ISS-013 fix:
// UpdateTaskStats must NOT overwrite a user-initiated "paused" status.
func TestUpdateTaskStats_DoesNotOverwritePausedStatus(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, run_count, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Paused Task", "0 * * * *", "agent1", "p", "", "paused", "unlimited", 0, now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	// Simulate the in-memory task snapshot still having "active" status
	// (stale from before the user paused it)
	task, err := service.GetTaskByID(taskID)
	assert.NoError(t, err)
	assert.Equal(t, "paused", task.Status)

	// UpdateTaskStats should NOT change "paused" back to anything else
	service.UpdateTaskStats(task)

	updated, err := service.GetTaskByID(taskID)
	assert.NoError(t, err)
	assert.Equal(t, 1, updated.RunCount)
	assert.NotNil(t, updated.LastRunAt)
	// Status must still be "paused" — not overwritten
	assert.Equal(t, "paused", updated.Status)
}

// ---------- insertTask / updateTask (tested indirectly via AddTask / UpdateTask) ----------

func TestInsertUpdateTask(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	task := helperTask(func(t *model.ScheduledTask) {
		t.Name = "Original"
	})
	assert.NoError(t, s.AddTask(task))
	originalID := task.ID

	// Update via UpdateTask
	task.Name = "Updated"
	assert.NoError(t, s.UpdateTask(task))

	persisted, err := service.GetTaskByID(originalID)
	assert.NoError(t, err)
	assert.Equal(t, "Updated", persisted.Name)
	assert.Equal(t, originalID, persisted.ID, "ID should not change on update")
}

// ---------- Lifecycle: full workflow ----------

func TestSchedulerFullLifecycle(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	// 1. Add task
	task := helperTask(func(t *model.ScheduledTask) {
		t.Name = "Lifecycle Task"
	})
	assert.NoError(t, s.AddTask(task))
	assert.Equal(t, "active", task.Status)

	// 2. Pause
	s.PauseTask(task.ID)
	paused, _ := service.GetTaskByID(task.ID)
	assert.Equal(t, "paused", paused.Status)

	// 3. Resume
	assert.NoError(t, s.ResumeTask(task.ID))
	resumed, _ := service.GetTaskByID(task.ID)
	assert.Equal(t, "active", resumed.Status)

	// 4. Update
	resumed.Name = "Updated Task"
	assert.NoError(t, s.UpdateTask(resumed))
	updated, _ := service.GetTaskByID(task.ID)
	assert.Equal(t, "Updated Task", updated.Name)

	// 5. Remove
	s.RemoveTask(task.ID)
	_, err := service.GetTaskByID(task.ID)
	assert.Error(t, err, "hard-deleted task should not be found")
}

// ---------- LoadTasksFromDB after scheduler restart ----------

func TestSchedulerRestartLoadsTasks(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	// Use first scheduler to add a task
	s1 := service.NewScheduler()
	s1.Start()
	task := helperTask()
	assert.NoError(t, s1.AddTask(task))
	s1.Stop()

	// Simulate restart: create a new scheduler and load from DB
	s2 := service.NewScheduler()
	s2.Start()
	defer s2.Stop()

	err := s2.LoadTasksFromDB(task.ProjectPath)
	assert.NoError(t, err)

	// Task should be registered; verify by pausing it
	s2.PauseTask(task.ID)
	persisted, _ := service.GetTaskByID(task.ID)
	assert.Equal(t, "paused", persisted.Status)
}

// ---------- Run count atomic increment ----------

func TestRunCount_AtomicIncrement(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	// Insert a task directly
	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, run_count, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "RC Task", "0 * * * *", "agent1", "p", "", "active", "unlimited", 0, now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	// Run 10 sequential atomic SQL increments.
	for range 10 {
		_, err := store.UnsafeDBForTest().Exec("UPDATE scheduled_tasks SET run_count = run_count + 1 WHERE id = ?", taskID)
		assert.NoError(t, err)
	}

	// All 10 increments should be accounted for
	task, err := service.GetTaskByID(taskID)
	assert.NoError(t, err)
	assert.Equal(t, 10, task.RunCount, "run_count should be exactly 10 after 10 sequential increments")
}

// ---------- RemoveTask cascade deletes sessions (Task 7) ----------

func TestRemoveTask_CascadeDeletesSessions(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	// Create a task
	task := helperTask(func(t *model.ScheduledTask) {
		t.ProjectPath = "/cascade-proj"
	})
	assert.NoError(t, s.AddTask(task))

	// Create a scheduled chat session
	sessionID, err := service.CreateSession("/cascade-proj", "claude", "Exec 1", "agent1", "", "default", "scheduled")
	assert.NoError(t, err)

	// Add messages to the session
	_, err = service.AddChatMessage("/cascade-proj", "claude", sessionID, "user", "test prompt", nil, false, "Exec 1")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/cascade-proj", "claude", sessionID, "assistant", "test response", nil, false, "Exec 1")
	assert.NoError(t, err)

	// Create a task_execution linked to this session
	_, err = service.AddTaskExecution(task.ID, sessionID, "auto")
	assert.NoError(t, err)

	// Verify the session exists
	var sessionArchived int
	err = store.UnsafeDBForTest().QueryRow("SELECT archived FROM chat_sessions WHERE id = ?", sessionID).Scan(&sessionArchived)
	assert.NoError(t, err)
	assert.Equal(t, 0, sessionArchived, "session should not be archived before RemoveTask")

	// Remove the task — should cascade-delete sessions
	s.RemoveTask(task.ID)

	// Verify session is archived
	err = store.UnsafeDBForTest().QueryRow("SELECT archived FROM chat_sessions WHERE id = ?", sessionID).Scan(&sessionArchived)
	assert.NoError(t, err)
	assert.Equal(t, 1, sessionArchived, "session should be archived after RemoveTask")

	// Verify task_executions rows are deleted
	var execCount int
	err = store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM task_executions WHERE task_id = ?", task.ID).Scan(&execCount)
	assert.NoError(t, err)
	assert.Equal(t, 0, execCount, "task_executions should be deleted after RemoveTask")

	// Verify task is hard-deleted
	_, err = service.GetTaskByID(task.ID)
	assert.Error(t, err, "hard-deleted task should not be found")
}

// ---------- PurgeDeletedData cleans task_executions (Task 8) ----------

func TestPurgeDeletedData_CleansTaskExecutions(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	// Create a scheduled chat session
	sessionID, err := service.CreateSession("/purge-proj", "claude", "Exec 1", "agent1", "", "default", "scheduled")
	assert.NoError(t, err)

	// Add messages
	service.AddChatMessage("/purge-proj", "claude", sessionID, "user", "prompt", nil, false, "Exec 1")

	// Create task_execution
	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		"/purge-proj", "Purge Task", "0 * * * *", "agent1", "p", "", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	_, err = service.AddTaskExecution(taskID, sessionID, "auto")
	assert.NoError(t, err)

	// Verify task_execution exists
	var execCount int
	err = store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM task_executions WHERE session_id = ?", sessionID).Scan(&execCount)
	assert.NoError(t, err)
	assert.Equal(t, 1, execCount)

	// Delete the session and backdate its deletion time
	_ = service.DeleteSession("/purge-proj", sessionID)
	oldTime := time.Now().Add(-100 * 24 * time.Hour) // 100 days ago
	_, _ = store.UnsafeDBForTest().Exec("UPDATE chat_sessions SET deleted_at = ? WHERE id = ?", oldTime, sessionID)

	// Get expired sessions and purge
	cutoff := time.Now().Add(-90 * 24 * time.Hour)
	expiredIDs, err := store.GetExpiredDeletedSessions(cutoff)
	assert.NoError(t, err)
	assert.Contains(t, expiredIDs, sessionID)

	sessionsPurged, messagesPurged, err := store.PurgeDeletedData(expiredIDs)
	assert.NoError(t, err)
	assert.Equal(t, int64(1), sessionsPurged)
	assert.True(t, messagesPurged >= 1)

	// Verify task_executions rows are also deleted
	err = store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM task_executions WHERE session_id = ?", sessionID).Scan(&execCount)
	assert.NoError(t, err)
	assert.Equal(t, 0, execCount, "task_executions should be purged along with the session")
}

// ---------- DeleteTaskExecution ----------

func TestDeleteTaskExecution(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	// Create a task
	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, run_count, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "DelExec Task", "0 * * * *", "agent1", "p", "", "active", "unlimited", 3, now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	// Create a scheduled chat session
	sessionID, err := service.CreateSession("/proj", "claude", "Del Exec", "agent1", "", "default", "scheduled")
	assert.NoError(t, err)

	// Add messages
	_, err = service.AddChatMessage("/proj", "claude", sessionID, "user", "prompt", nil, false, "Del Exec")
	assert.NoError(t, err)
	_, err = service.AddChatMessage("/proj", "claude", sessionID, "assistant", "response", nil, false, "Del Exec")
	assert.NoError(t, err)

	// Create an execution linked to this session (mark as completed to allow deletion)
	_, err = service.AddTaskExecution(taskID, sessionID, "auto")
	assert.NoError(t, err)
	service.UpdateExecutionStatus(sessionID, "completed")

	// Get the execution ID
	var execID int64
	err = store.UnsafeDBForTest().QueryRow("SELECT id FROM task_executions WHERE session_id = ?", sessionID).Scan(&execID)
	assert.NoError(t, err)

	// Delete the execution
	err = service.DeleteTaskExecution(execID)
	assert.NoError(t, err)

	// Verify execution is hard-deleted
	var execCount int
	err = store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM task_executions WHERE id = ?", execID).Scan(&execCount)
	assert.NoError(t, err)
	assert.Equal(t, 0, execCount, "execution should be hard-deleted")

	// Verify session is archived
	var sessionArchived int
	err = store.UnsafeDBForTest().QueryRow("SELECT archived FROM chat_sessions WHERE id = ?", sessionID).Scan(&sessionArchived)
	assert.NoError(t, err)
	assert.Equal(t, 1, sessionArchived, "session should be archived")

	// Verify run_count was decremented
	task, err := service.GetTaskByID(taskID)
	assert.NoError(t, err)
	assert.Equal(t, 2, task.RunCount, "run_count should be decremented from 3 to 2")
}

func TestDeleteTaskExecution_NotFound(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	err := service.DeleteTaskExecution(99999)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "execution not found")
}

func TestDeleteTaskExecution_RunningExecution(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	// Create a task and a running execution
	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, run_count, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Running Task", "0 * * * *", "agent1", "p", "", "active", "unlimited", 1, now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	sessionID, err := service.CreateSession("/proj", "claude", "Running Exec", "agent1", "", "default", "scheduled")
	assert.NoError(t, err)

	_, err = service.AddTaskExecution(taskID, sessionID, "auto")
	assert.NoError(t, err)

	// Mark execution as running
	err = service.UpdateExecutionStatus(sessionID, "running")
	assert.NoError(t, err)

	var execID int64
	err = store.UnsafeDBForTest().QueryRow("SELECT id FROM task_executions WHERE session_id = ?", sessionID).Scan(&execID)
	assert.NoError(t, err)

	// Attempt to delete a running execution should fail
	err = service.DeleteTaskExecution(execID)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "cannot delete a running execution")

	// Verify execution still exists
	var execCount int
	err = store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM task_executions WHERE id = ?", execID).Scan(&execCount)
	assert.NoError(t, err)
	assert.Equal(t, 1, execCount, "running execution should not be deleted")

	// Verify session is NOT archived (operation order fix: DELETE runs first,
	// so if DELETE fails, session must remain intact)
	var sessionArchived int
	err = store.UnsafeDBForTest().QueryRow("SELECT archived FROM chat_sessions WHERE id = ?", sessionID).Scan(&sessionArchived)
	assert.NoError(t, err)
	assert.Equal(t, 0, sessionArchived, "session should NOT be archived when execution deletion is rejected")

	// Verify run_count is NOT decremented
	task, err := service.GetTaskByID(taskID)
	assert.NoError(t, err)
	assert.Equal(t, 1, task.RunCount, "run_count should not be decremented when deletion is rejected")
}

func TestDeleteTaskExecution_RunCountClampToZero(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	// Create a task with run_count = 0
	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, run_count, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Zero Count", "0 * * * *", "agent1", "p", "", "active", "unlimited", 0, now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	sessionID, err := service.CreateSession("/proj", "claude", "Zero Exec", "agent1", "", "default", "scheduled")
	assert.NoError(t, err)

	_, err = service.AddTaskExecution(taskID, sessionID, "auto")
	assert.NoError(t, err)
	service.UpdateExecutionStatus(sessionID, "completed")

	var execID int64
	err = store.UnsafeDBForTest().QueryRow("SELECT id FROM task_executions WHERE session_id = ?", sessionID).Scan(&execID)
	assert.NoError(t, err)

	// Delete the execution — run_count should clamp to 0 (not go negative)
	err = service.DeleteTaskExecution(execID)
	assert.NoError(t, err)

	task, err := service.GetTaskByID(taskID)
	assert.NoError(t, err)
	assert.Equal(t, 0, task.RunCount, "run_count should clamp to 0, not go negative")
}

// ---------- DeleteAllTaskExecutions ----------

func TestDeleteAllTaskExecutions(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	// Create a task with run_count = 3
	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, run_count, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "DelAll Task", "0 * * * *", "agent1", "p", "", "active", "unlimited", 3, now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	// Create 3 sessions and executions (mark as completed to allow deletion)
	for i := range 3 {
		sessionID, err := service.CreateSession("/proj", "claude", fmt.Sprintf("Exec %d", i), "agent1", "", "default", "scheduled")
		assert.NoError(t, err)
		service.AddChatMessage("/proj", "claude", sessionID, "user", "prompt", nil, false, fmt.Sprintf("Exec %d", i))
		_, err = service.AddTaskExecution(taskID, sessionID, "auto")
		assert.NoError(t, err)
		service.UpdateExecutionStatus(sessionID, "completed")
	}

	// Verify 3 executions exist
	var execCount int
	err = store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM task_executions WHERE task_id = ?", taskID).Scan(&execCount)
	assert.NoError(t, err)
	assert.Equal(t, 3, execCount)

	// Delete all executions
	err = service.DeleteAllTaskExecutions(taskID)
	assert.NoError(t, err)

	// Verify all executions are deleted
	err = store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM task_executions WHERE task_id = ?", taskID).Scan(&execCount)
	assert.NoError(t, err)
	assert.Equal(t, 0, execCount, "all executions should be deleted")

	// Verify run_count reset to 0
	task, err := service.GetTaskByID(taskID)
	assert.NoError(t, err)
	assert.Equal(t, 0, task.RunCount, "run_count should be reset to 0")
}

func TestDeleteAllTaskExecutions_PreservesRunning(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, run_count, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Mixed Task", "0 * * * *", "agent1", "p", "", "active", "unlimited", 2, now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	// One completed, one running
	completedSession, _ := service.CreateSession("/proj", "claude", "Completed", "agent1", "", "default", "scheduled")
	service.AddTaskExecution(taskID, completedSession, "auto")
	service.UpdateExecutionStatus(completedSession, "completed")

	runningSession, _ := service.CreateSession("/proj", "claude", "Running", "agent1", "", "default", "scheduled")
	service.AddTaskExecution(taskID, runningSession, "auto")
	// Status is already 'running' from AddTaskExecution

	// Delete all — should only delete the completed one
	err = service.DeleteAllTaskExecutions(taskID)
	assert.NoError(t, err)

	// Running execution should still exist
	var runningCount int
	err = store.UnsafeDBForTest().QueryRow("SELECT COUNT(*) FROM task_executions WHERE task_id = ? AND status = 'running'", taskID).Scan(&runningCount)
	assert.NoError(t, err)
	assert.Equal(t, 1, runningCount, "running execution should be preserved")

	// run_count should be 1 (matching the remaining running execution)
	task, err := service.GetTaskByID(taskID)
	assert.NoError(t, err)
	assert.Equal(t, 1, task.RunCount, "run_count should be set to the count of remaining executions")
}

func TestDeleteAllTaskExecutions_NoExecutions(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, run_count, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Empty Task", "0 * * * *", "agent1", "p", "", "active", "unlimited", 0, now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	// Delete all with no executions — should not error
	err = service.DeleteAllTaskExecutions(taskID)
	assert.NoError(t, err)
}

// ── HasUnreadTasks ──

func TestHasUnreadTasks_NoTasks(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	hasUnread, err := service.HasUnreadTasks("/proj")
	assert.NoError(t, err)
	assert.False(t, hasUnread, "should be false when no tasks exist")
}

func TestHasUnreadTasks_NoExecutions(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	_, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Task", "0 * * * *", "agent1", "p", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)

	hasUnread, err := service.HasUnreadTasks("/proj")
	assert.NoError(t, err)
	assert.False(t, hasUnread, "should be false when no executions exist")
}

func TestHasUnreadTasks_UnreadExecution(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Task", "0 * * * *", "agent1", "p", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	// Add execution with read_at = NULL (unread)
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO task_executions (task_id, session_id, trigger_type, status, created_at) VALUES (?, ?, ?, ?, ?)",
		taskID, "session-1", "auto", "completed", now,
	)
	assert.NoError(t, err)

	hasUnread, err := service.HasUnreadTasks("/proj")
	assert.NoError(t, err)
	assert.True(t, hasUnread, "should be true when unread execution exists")
}

func TestHasUnreadTasks_ReadExecution(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Task", "0 * * * *", "agent1", "p", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	// Add execution with read_at set (read)
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO task_executions (task_id, session_id, trigger_type, status, read_at, created_at) VALUES (?, ?, ?, ?, ?, ?)",
		taskID, "session-1", "auto", "completed", now, now,
	)
	assert.NoError(t, err)

	hasUnread, err := service.HasUnreadTasks("/proj")
	assert.NoError(t, err)
	assert.False(t, hasUnread, "should be false when all executions are read")
}

func TestHasUnreadTasks_ScopedByProjectPath(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	// Task in /proj-a with unread execution
	resultA, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj-a"), "Task A", "0 * * * *", "agent1", "p", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)
	taskIDA, _ := resultA.LastInsertId()
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO task_executions (task_id, session_id, trigger_type, status, created_at) VALUES (?, ?, ?, ?, ?)",
		taskIDA, "session-a1", "auto", "completed", now,
	)
	assert.NoError(t, err)

	// Task in /proj-b with no executions
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj-b"), "Task B", "0 * * * *", "agent1", "p", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)

	hasUnreadA, err := service.HasUnreadTasks("/proj-a")
	assert.NoError(t, err)
	assert.True(t, hasUnreadA, "/proj-a should have unread")

	hasUnreadB, err := service.HasUnreadTasks("/proj-b")
	assert.NoError(t, err)
	assert.False(t, hasUnreadB, "/proj-b should not have unread")
}

func TestHasUnreadTasks_EmptyProjectPath(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Task", "0 * * * *", "agent1", "p", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO task_executions (task_id, session_id, trigger_type, status, created_at) VALUES (?, ?, ?, ?, ?)",
		taskID, "session-1", "auto", "completed", now,
	)
	assert.NoError(t, err)

	// Empty project path should check all projects
	hasUnread, err := service.HasUnreadTasks("")
	assert.NoError(t, err)
	assert.True(t, hasUnread, "empty project path should find unread across all projects")
}

func TestHasUnreadTasks_RunningExecutionNotUnread(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Task", "0 * * * *", "agent1", "p", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	// Add a running execution — should NOT be counted as unread
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO task_executions (task_id, session_id, trigger_type, status, created_at) VALUES (?, ?, ?, ?, ?)",
		taskID, "session-running", "auto", "running", now,
	)
	assert.NoError(t, err)

	hasUnread, err := service.HasUnreadTasks("/proj")
	assert.NoError(t, err)
	assert.False(t, hasUnread, "running execution should not count as unread")

	// Now mark it as completed — should become unread
	service.UpdateExecutionStatus("session-running", "completed")
	hasUnread, err = service.HasUnreadTasks("/proj")
	assert.NoError(t, err)
	assert.True(t, hasUnread, "completed execution should count as unread")
}

// TestHasUnreadTasks_SkippedExecutionNotUnread guards the Phase 2 exclusion: a
// content-free skip produced nothing to read, so it must not raise the badge.
func TestHasUnreadTasks_SkippedExecutionNotUnread(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, '', ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Task", "0 * * * *", "agent1", "p", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	// A skipped execution has an empty session_id and must not count as unread.
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO task_executions (task_id, session_id, trigger_type, status, created_at) VALUES (?, '', 'auto', 'skipped', ?)",
		taskID, now,
	)
	assert.NoError(t, err)

	hasUnread, err := service.HasUnreadTasks("/proj")
	assert.NoError(t, err)
	assert.False(t, hasUnread, "a skipped execution must not count as unread")

	// The task's own unread count must agree.
	tasks, err := service.GetTasks("/proj")
	assert.NoError(t, err)
	require.Len(t, tasks, 1)
	assert.Zero(t, tasks[0].UnreadCount, "a skipped execution must not inflate the task's unread count")
}

// ---------- ISS-200: Cron re-parse failure pauses task ----------

func TestCronReparseFailure_SetsStatusToPaused(t *testing.T) {
	// Verify that when cron.ParseStandard fails, the status should be "paused"
	// to prevent zombie active tasks (ISS-200).
	// The actual fix is in executeTask(), but we verify the expected behavior
	// by simulating the scenario at the DB level.

	_, cleanup := setupScheduler(t)
	defer cleanup()

	// Insert a task with a valid cron expression and session_id
	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, run_count, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Cron Task", "0 * * * *", "agent1", "p", "", "active", "unlimited", 1, now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	// Simulate what executeTask would do on cron re-parse failure:
	// Set status to "paused" (the fix for ISS-200)
	_, err = store.UnsafeDBForTest().Exec(
		"UPDATE scheduled_tasks SET status = ?, next_run_at = NULL, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		"paused", taskID,
	)
	assert.NoError(t, err)

	// Verify the task is now paused
	task, err := service.GetTaskByID(taskID)
	assert.NoError(t, err)
	assert.Equal(t, "paused", task.Status, "task should be paused when cron re-parse fails (ISS-200)")
	assert.Nil(t, task.NextRunAt, "paused task should have nil next_run_at")
}

func TestCronReparseFailure_InvalidExprCannotBeResumed(t *testing.T) {
	// If a task has an invalid cron expression and gets paused,
	// resuming it should fail because the expression can't be parsed.

	s, cleanup := setupScheduler(t)
	defer cleanup()

	// Insert a task with an invalid cron expression directly into DB
	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Broken Cron", "not-a-valid-cron", "agent1", "p", "", "paused", "unlimited", now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	// Attempt to resume — should fail because UpdateTask re-parses the cron expression
	pausedTask, err := service.GetTaskByID(taskID)
	assert.NoError(t, err)
	err = s.UpdateTask(pausedTask)
	assert.Error(t, err, "resuming a task with invalid cron should fail")
	assert.Contains(t, err.Error(), "invalid cron expression")
}

// ---------- GetRunningExecutions ----------

func TestGetRunningExecutions_Empty(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	result := s.GetRunningExecutions(1)
	assert.Empty(t, result, "should return empty slice when no running executions")
}

func TestGetRunningExecutions_WithMatchingExecutions(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	s.AddRunningExecution(&service.RunningExecution{
		ID:          "exec-1",
		TaskID:      1,
		CancelFunc:  func() {},
		StartedAt:   now,
		TriggerType: "auto",
	})
	s.AddRunningExecution(&service.RunningExecution{
		ID:          "exec-2",
		TaskID:      1,
		CancelFunc:  func() {},
		StartedAt:   now,
		TriggerType: "manual",
	})
	s.AddRunningExecution(&service.RunningExecution{
		ID:          "exec-3",
		TaskID:      2,
		CancelFunc:  func() {},
		StartedAt:   now,
		TriggerType: "auto",
	})

	result := s.GetRunningExecutions(1)
	assert.Len(t, result, 2, "should return executions for matching taskID only")

	// Verify fields — order from sync.Map is non-deterministic, so collect IDs
	ids := map[string]bool{}
	for _, v := range result {
		ids[v.ID] = true
		assert.Equal(t, now, v.StartedAt)
		assert.Contains(t, []string{"auto", "manual"}, v.TriggerType)
	}
	assert.True(t, ids["exec-1"])
	assert.True(t, ids["exec-2"])

	// Different taskID should return only its own
	result2 := s.GetRunningExecutions(2)
	assert.Len(t, result2, 1)
	assert.Equal(t, "exec-3", result2[0].ID)

	// Non-existent taskID returns empty
	result3 := s.GetRunningExecutions(99)
	assert.Empty(t, result3)
}

// ---------- GetRunningCounts ----------

func TestGetRunningCounts_Empty(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	counts := s.GetRunningCounts()
	assert.Empty(t, counts, "should return empty map when no running executions")
}

func TestGetRunningCounts_MultipleTasks(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	s.AddRunningExecution(&service.RunningExecution{
		ID: "exec-1", TaskID: 1, CancelFunc: func() {}, StartedAt: time.Now(), TriggerType: "auto", Phase: service.RunningPhaseAI,
	})
	s.AddRunningExecution(&service.RunningExecution{
		ID: "exec-2", TaskID: 1, CancelFunc: func() {}, StartedAt: time.Now(), TriggerType: "manual", Phase: service.RunningPhaseAI,
	})
	s.AddRunningExecution(&service.RunningExecution{
		ID: "exec-3", TaskID: 2, CancelFunc: func() {}, StartedAt: time.Now(), TriggerType: "auto", Phase: service.RunningPhaseAI,
	})

	counts := s.GetRunningCounts()
	assert.Equal(t, 2, counts[1], "task 1 should have 2 running executions")
	assert.Equal(t, 1, counts[2], "task 2 should have 1 running execution")
	_, exists := counts[99]
	assert.False(t, exists, "non-existent task should not appear in counts")
}

// ---------- HasRunningExecutions ----------

func TestHasRunningExecutions_Empty(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	assert.False(t, s.HasRunningExecutions(1), "should return false when no running executions")
}

func TestHasRunningExecutions_WithMatchingTaskID(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	s.AddRunningExecution(&service.RunningExecution{
		ID: "exec-1", TaskID: 1, CancelFunc: func() {}, StartedAt: time.Now(), TriggerType: "auto",
	})

	assert.True(t, s.HasRunningExecutions(1), "should return true when task has running execution")
	assert.False(t, s.HasRunningExecutions(2), "should return false for different taskID")
}

// ---------- MarkTaskRunning / UnmarkTaskRunning ----------

func TestMarkUnmarkTaskRunning(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	// Initially not running
	assert.False(t, s.HasRunningExecutions(1))

	// Mark as running
	s.MarkTaskRunning(1)

	// Verify via TriggerTask-style LoadOrStore check (loaded=true means already running)
	_, loaded := s.TriggerTaskLoadOrStore(1)
	assert.True(t, loaded, "task should be marked as running after MarkTaskRunning")

	// Unmark
	s.UnmarkTaskRunning(1)

	// Verify it's gone — LoadOrStore should return loaded=false
	_, loaded = s.TriggerTaskLoadOrStore(1)
	assert.False(t, loaded, "task should no longer be running after UnmarkTaskRunning")
	// Clean up the entry that LoadOrStore just created
	s.UnmarkTaskRunning(1)
}

// ---------- CancelExecution ----------

func TestCancelExecution_NotFound(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	err := s.CancelExecution("nonexistent")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "execution not found")
}

func TestCancelExecution_Found(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	cancelled := false
	cancelFunc := func() { cancelled = true }

	s.AddRunningExecution(&service.RunningExecution{
		ID:          "exec-1",
		TaskID:      1,
		CancelFunc:  cancelFunc,
		StartedAt:   time.Now(),
		TriggerType: "auto",
	})

	err := s.CancelExecution("exec-1")
	assert.NoError(t, err)
	assert.True(t, cancelled, "cancel function should have been called")

	// Execution should still be in the map (CancelExecution doesn't remove it)
	assert.True(t, s.HasRunningExecutions(1))
}

// ---------- CancelAllExecutions ----------

func TestCancelAllExecutions(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	var cancelled1, cancelled2, cancelled3 bool

	s.AddRunningExecution(&service.RunningExecution{
		ID: "exec-1", TaskID: 1, CancelFunc: func() { cancelled1 = true }, StartedAt: time.Now(), TriggerType: "auto",
	})
	s.AddRunningExecution(&service.RunningExecution{
		ID: "exec-2", TaskID: 1, CancelFunc: func() { cancelled2 = true }, StartedAt: time.Now(), TriggerType: "manual",
	})
	s.AddRunningExecution(&service.RunningExecution{
		ID: "exec-3", TaskID: 2, CancelFunc: func() { cancelled3 = true }, StartedAt: time.Now(), TriggerType: "auto",
	})

	// Cancel all for task 1 — should not cancel task 2's execution
	s.CancelAllExecutions(1)

	assert.True(t, cancelled1, "exec-1 cancel func should be called")
	assert.True(t, cancelled2, "exec-2 cancel func should be called")
	assert.False(t, cancelled3, "exec-3 (different task) should NOT be cancelled")
}

func TestCancelAllExecutions_NoMatchingTask(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	cancelled := false
	s.AddRunningExecution(&service.RunningExecution{
		ID: "exec-1", TaskID: 1, CancelFunc: func() { cancelled = true }, StartedAt: time.Now(), TriggerType: "auto",
	})

	// Cancel all for a task that has no executions — should not panic
	s.CancelAllExecutions(99)
	assert.False(t, cancelled, "no cancel func should be called for unrelated task")
}

// ---------- CancelAllRunning ----------

func TestCancelAllRunning(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	var cancelled1, cancelled2, cancelled3 bool

	s.AddRunningExecution(&service.RunningExecution{
		ID: "exec-1", TaskID: 1, CancelFunc: func() { cancelled1 = true }, StartedAt: time.Now(), TriggerType: "auto",
	})
	s.AddRunningExecution(&service.RunningExecution{
		ID: "exec-2", TaskID: 1, CancelFunc: func() { cancelled2 = true }, StartedAt: time.Now(), TriggerType: "manual",
	})
	s.AddRunningExecution(&service.RunningExecution{
		ID: "exec-3", TaskID: 2, CancelFunc: func() { cancelled3 = true }, StartedAt: time.Now(), TriggerType: "auto",
	})

	// Cancel everything regardless of task — shutdown path semantics.
	s.CancelAllRunning()

	assert.True(t, cancelled1, "exec-1 cancel func should be called")
	assert.True(t, cancelled2, "exec-2 cancel func should be called")
	assert.True(t, cancelled3, "exec-3 (different task) should ALSO be cancelled")
}

func TestCancelAllRunning_NilScheduler(t *testing.T) {
	// Nil receiver must be a safe no-op (shutdown path guards with this).
	var s *service.Scheduler
	assert.NotPanics(t, func() { s.CancelAllRunning() })
}

func TestCancelAllRunning_Empty(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	// No running executions — must not panic.
	assert.NotPanics(t, func() { s.CancelAllRunning() })
}

// ---------- cleanZombieExecutions ----------

func TestCleanZombieExecutions(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	// Create a task
	now := time.Now()
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Zombie Task", "0 * * * *", "agent1", "p", "", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)
	taskID, _ := result.LastInsertId()

	// Insert a "running" execution (zombie)
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO task_executions (task_id, session_id, trigger_type, status) VALUES (?, ?, ?, 'running')",
		taskID, "zombie-session-1", "auto",
	)
	assert.NoError(t, err)

	// Insert a "completed" execution (not a zombie)
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO task_executions (task_id, session_id, trigger_type, status) VALUES (?, ?, ?, 'completed')",
		taskID, "completed-session-1", "auto",
	)
	assert.NoError(t, err)

	// Run cleanZombieExecutions via LoadTasksFromDB (which calls it internally)
	s := service.NewScheduler()
	err = s.LoadTasksFromDB("/proj")
	assert.NoError(t, err)
	s.Stop()

	// Verify the zombie was cleaned up (status changed to "failed")
	var zombieStatus string
	err = store.UnsafeDBForTest().QueryRow("SELECT status FROM task_executions WHERE session_id = ?", "zombie-session-1").Scan(&zombieStatus)
	assert.NoError(t, err)
	assert.Equal(t, "failed", zombieStatus, "zombie execution should be marked as failed")

	// Verify the completed execution was NOT affected
	var completedStatus string
	err = store.UnsafeDBForTest().QueryRow("SELECT status FROM task_executions WHERE session_id = ?", "completed-session-1").Scan(&completedStatus)
	assert.NoError(t, err)
	assert.Equal(t, "completed", completedStatus, "completed execution should not be affected")
}

func TestCleanZombieExecutions_NoZombies(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	// Insert a task with no executions
	now := time.Now()
	_, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Clean Task", "0 * * * *", "agent1", "p", "", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)

	// Should not panic or error
	s := service.NewScheduler()
	err = s.LoadTasksFromDB("/proj")
	assert.NoError(t, err)
	s.Stop()
}

// ---------- AddRunningExecution / RemoveRunningExecution ----------

func TestAddRemoveRunningExecution(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	exec := &service.RunningExecution{
		ID:          "test-exec",
		TaskID:      42,
		CancelFunc:  func() {},
		StartedAt:   time.Now(),
		TriggerType: "manual",
	}

	// Add
	s.AddRunningExecution(exec)
	assert.True(t, s.HasRunningExecutions(42))
	result := s.GetRunningExecutions(42)
	assert.Len(t, result, 1)
	assert.Equal(t, "test-exec", result[0].ID)
	assert.Equal(t, "manual", result[0].TriggerType)

	// Remove
	s.RemoveRunningExecution("test-exec")
	assert.False(t, s.HasRunningExecutions(42))
}

// ── Event-triggered tasks: cron decoupling (review R1) ──

func eventTask(name string) *model.ScheduledTask {
	return &model.ScheduledTask{
		ProjectPath: "/proj", Name: name, CronExpr: "", AgentID: "agent1",
		Prompt: "analyze", TriggerMode: "event", EventTypes: "issue.closed,pr.closed,pr.merged",
		RepeatMode: "unlimited",
	}
}

// TestAddTask_EventTaskNeedsNoCron is the core R1 guard: an event task has no
// cron expression and must still be creatable.
func TestAddTask_EventTaskNeedsNoCron(t *testing.T) {
	setupSchedulerDB(t)
	s := service.NewScheduler()

	task := eventTask("event-task")
	err := s.AddTask(task)
	require.NoError(t, err, "an event task must not require a cron expression")
	assert.NotZero(t, task.ID)

	// Persisted with the event configuration intact.
	got, err := service.GetTaskByID(task.ID)
	require.NoError(t, err)
	assert.Equal(t, "event", got.TriggerMode)
	assert.Equal(t, "issue.closed,pr.closed,pr.merged", got.EventTypes)
	assert.True(t, got.IsEventTriggered())
}

func TestAddTask_EventTaskRejectsNoEventTypes(t *testing.T) {
	setupSchedulerDB(t)
	s := service.NewScheduler()

	task := eventTask("bad")
	task.EventTypes = ""
	assert.Error(t, s.AddTask(task), "an event task with no event types must be rejected")
}

func TestAddTask_EventTaskRejectsUnknownEventType(t *testing.T) {
	setupSchedulerDB(t)
	s := service.NewScheduler()

	task := eventTask("bad")
	task.EventTypes = "issue.closed,bogus"
	assert.Error(t, s.AddTask(task), "an unknown event type must be rejected")
}

// TestLoadTasksFromDB_SkipsEventTasks verifies event tasks are never registered
// with cron on startup.
func TestLoadTasksFromDB_SkipsEventTasks(t *testing.T) {
	setupSchedulerDB(t)
	s := service.NewScheduler()

	task := eventTask("event-task")
	require.NoError(t, s.AddTask(task))

	// Reloading must not error (a cron registration attempt would fail on the
	// empty cron expression).
	require.NoError(t, s.LoadTasksFromDB("/proj"))
}

func TestResumeTask_EventTaskNeedsNoCron(t *testing.T) {
	setupSchedulerDB(t)
	s := service.NewScheduler()

	task := eventTask("event-task")
	require.NoError(t, s.AddTask(task))
	s.PauseTask(task.ID)

	require.NoError(t, s.ResumeTask(task.ID), "resuming an event task must not parse cron")

	got, err := service.GetTaskByID(task.ID)
	require.NoError(t, err)
	assert.Equal(t, "active", got.Status)
}

func TestUpdateTask_EventTaskNeedsNoCron(t *testing.T) {
	setupSchedulerDB(t)
	s := service.NewScheduler()

	task := eventTask("event-task")
	require.NoError(t, s.AddTask(task))

	task.EventTypes = "issue.opened,pr.opened"
	task.Prompt = "updated"
	require.NoError(t, s.UpdateTask(task), "updating an event task must not parse cron")

	got, err := service.GetTaskByID(task.ID)
	require.NoError(t, err)
	assert.Equal(t, "issue.opened,pr.opened", got.EventTypes)
	assert.Equal(t, "updated", got.Prompt)
}

// TestUpdateTask_SwitchingCronToEventDropsCronEntry verifies a task can be
// converted from cron to event and its stale cron entry is removed.
func TestUpdateTask_SwitchingCronToEventDropsCronEntry(t *testing.T) {
	setupSchedulerDB(t)
	s := service.NewScheduler()

	task := &model.ScheduledTask{
		ProjectPath: "/proj", Name: "t", CronExpr: "0 * * * *", AgentID: "agent1",
		Prompt: "p", RepeatMode: "unlimited",
	}
	require.NoError(t, s.AddTask(task))

	task.TriggerMode = "event"
	task.CronExpr = ""
	task.EventTypes = "issue.closed,pr.closed"
	require.NoError(t, s.UpdateTask(task))

	got, err := service.GetTaskByID(task.ID)
	require.NoError(t, err)
	assert.Equal(t, "event", got.TriggerMode)
	assert.Nil(t, got.NextRunAt, "an event task has no next cron run")
}

// TestAddTask_CronTaskStillRequiresCron ensures the cron path is unchanged.
func TestAddTask_CronTaskStillRequiresCron(t *testing.T) {
	setupSchedulerDB(t)
	s := service.NewScheduler()

	task := &model.ScheduledTask{
		ProjectPath: "/proj", Name: "cron-task", CronExpr: "not a cron",
		AgentID: "agent1", Prompt: "p", RepeatMode: "unlimited",
	}
	assert.Error(t, s.AddTask(task), "a cron task with an invalid expression must be rejected")
}

func TestScheduledTask_EventTypeList(t *testing.T) {
	task := &model.ScheduledTask{EventTypes: " closed , merged ,"}
	assert.Equal(t, []string{"closed", "merged"}, task.EventTypeList())
	assert.Nil(t, (&model.ScheduledTask{}).EventTypeList())
}

// ── Per-execution unread model ──

// TestMarkTaskExecutionsRead_PerExecution: "mark all read" must write read_at on
// each execution, not move a task-level watermark. A watermark could not express
// "this one read, that one not".
func TestMarkTaskExecutionsRead_PerExecution(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	res, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Task", "0 * * * *", "agent1", "p", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)
	taskID, _ := res.LastInsertId()

	// One finished, one still running.
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO task_executions (task_id, session_id, trigger_type, status, created_at) VALUES (?, ?, 'auto', 'completed', ?)",
		taskID, "sess-1", now,
	)
	assert.NoError(t, err)
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO task_executions (task_id, session_id, trigger_type, status, created_at) VALUES (?, ?, 'auto', 'running', ?)",
		taskID, "sess-2", now,
	)
	assert.NoError(t, err)

	assert.NoError(t, service.MarkTaskExecutionsRead(taskID))

	var finishedRead, runningRead int
	assert.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT COUNT(*) FROM task_executions WHERE status='completed' AND read_at IS NOT NULL",
	).Scan(&finishedRead))
	assert.NoError(t, store.UnsafeDBForTest().QueryRow(
		"SELECT COUNT(*) FROM task_executions WHERE status='running' AND read_at IS NOT NULL",
	).Scan(&runningRead))

	assert.Equal(t, 1, finishedRead, "the finished execution must be marked read")
	assert.Equal(t, 0, runningRead, "a running execution must not be marked read — its outcome is unknown")
}

// TestUnread_IgnoresLastReadAtWatermark is the regression for the model change:
// a task-level watermark used to suppress unread for executions older than it,
// which silently swallowed runs the user had never opened.
func TestUnread_IgnoresLastReadAtWatermark(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	now := time.Now()
	older := now.Add(-time.Hour)
	res, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, session_id, status, repeat_mode, last_read_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, '', ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Task", "0 * * * *", "agent1", "p", "active", "unlimited", now, now, now,
	)
	assert.NoError(t, err)
	taskID, _ := res.LastInsertId()

	// An execution that finished BEFORE the watermark and was never opened.
	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO task_executions (task_id, session_id, trigger_type, status, read_at, created_at) VALUES (?, ?, 'auto', 'completed', NULL, ?)",
		taskID, "sess-old", older,
	)
	assert.NoError(t, err)

	// Under the old watermark rule this counted as read. It must now be unread:
	// the user was never shown it.
	tasks, err := service.GetTasks("/proj")
	assert.NoError(t, err)
	require.Len(t, tasks, 1)
	assert.Equal(t, 1, tasks[0].UnreadCount,
		"an unopened execution older than the watermark is still unread")
}

// TestMarkTaskExecutionsRead_BroadcastsReadEvent: marking a task read must
// broadcast a WS-only task_update{status:"read"} so clients can dismiss the
// native notification (the Android/Electron stale-notification defect). The
// event is the task-side mirror of UpdateLastRead's session "read" broadcast.
func TestMarkTaskExecutionsRead_BroadcastsReadEvent(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	defer ws.SetManagerForTest(nil)

	now := time.Now()
	res, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Task", "0 * * * *", "agent1", "p", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)
	taskID, _ := res.LastInsertId()

	_, err = store.UnsafeDBForTest().Exec(
		"INSERT INTO task_executions (task_id, session_id, trigger_type, status, created_at) VALUES (?, ?, 'auto', 'completed', ?)",
		taskID, "sess-1", now,
	)
	assert.NoError(t, err)

	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "test-client-task-read", "")

	assert.NoError(t, service.MarkTaskExecutionsRead(taskID))

	buffered := sub.GetBufferedEvents()
	require.NotEmpty(t, buffered, "expected a task_update broadcast after marking read")
	assert.Equal(t, "task_update", buffered[0].Event)
	data, ok := buffered[0].Data.(*ws.TaskUpdateData)
	require.True(t, ok, "expected TaskUpdateData")
	assert.Equal(t, "read", data.Status)
	assert.Equal(t, fmt.Sprintf("%d", taskID), data.TaskID)
	// NormalizeProjectPath, not the raw literal: on Windows the fixture path
	// canonicalizes to an absolute drive path (D:\proj), so comparing to
	// "/proj" fails there while passing on POSIX.
	assert.Equal(t, store.NormalizeProjectPath("/proj"), data.ProjectPath)
}

// TestMarkExecutionRead_BroadcastsReadEvent: the per-execution read path must
// broadcast the same dismissal event, carrying the owning task's id.
func TestMarkExecutionRead_BroadcastsReadEvent(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()

	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	defer ws.SetManagerForTest(nil)

	now := time.Now()
	res, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, status, repeat_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		store.ProjectIDForTest(t, "/proj"), "Task", "0 * * * *", "agent1", "p", "active", "unlimited", now, now,
	)
	assert.NoError(t, err)
	taskID, _ := res.LastInsertId()

	execRes, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO task_executions (task_id, session_id, trigger_type, status, created_at) VALUES (?, ?, 'auto', 'completed', ?)",
		taskID, "sess-1", now,
	)
	assert.NoError(t, err)
	execID, _ := execRes.LastInsertId()

	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "test-client-exec-read", "")

	assert.NoError(t, service.MarkExecutionRead(fmt.Sprintf("%d", execID)))

	buffered := sub.GetBufferedEvents()
	require.NotEmpty(t, buffered, "expected a task_update broadcast after marking an execution read")
	data, ok := buffered[0].Data.(*ws.TaskUpdateData)
	require.True(t, ok, "expected TaskUpdateData")
	assert.Equal(t, "read", data.Status)
	assert.Equal(t, fmt.Sprintf("%d", taskID), data.TaskID)
}

// TestMarkTaskExecutionsRead_ReadEventIsNotNotifiable: "read" must never be
// persisted as a pending event or pushed. It is a dismissal cue only — if it
// were notifiable, marking read would itself generate a fresh notification.
func TestMarkTaskExecutionsRead_ReadEventIsNotNotifiable(t *testing.T) {
	assert.False(t, service.IsNotifiableEvent("task_update",
		&ws.TaskUpdateData{TaskID: "1", Status: "read"}),
		"task_update read must not be a notifiable/persisted event")
}

// ---------- App-owned tasks ----------

// TestDeleteTasksByAppID_RemovesOnlyThatAppsTasks 确认删应用时只删应用自己的
// 任务，用户手建的一条不动。
func TestDeleteTasksByAppID_RemovesOnlyThatAppsTasks(t *testing.T) {
	s, cleanup := setupScheduler(t)
	defer cleanup()

	prev := service.GlobalScheduler
	service.GlobalScheduler = s
	t.Cleanup(func() { service.GlobalScheduler = prev })

	appTask := helperTask(func(t2 *model.ScheduledTask) { t2.AppID = "demo-app"; t2.Name = "app" })
	require.NoError(t, s.AddTask(appTask))
	userTask := helperTask(func(t2 *model.ScheduledTask) { t2.Name = "user" })
	require.NoError(t, s.AddTask(userTask))

	n, err := service.DeleteTasksByAppID("demo-app")
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	_, err = service.GetTaskByID(appTask.ID)
	assert.Error(t, err, "the app's task must be gone")
	if _, err := service.GetTaskByID(userTask.ID); err != nil {
		t.Fatalf("the user's task was deleted too: %v", err)
	}

	// 删完之后再也查不到它（cron 条目也随 RemoveTask 一起摘掉）。
	again, err := service.DeleteTasksByAppID("demo-app")
	require.NoError(t, err)
	assert.Zero(t, again, "second delete is a no-op")
}

// TestDeleteTasksByAppID_RejectsEmpty 确认空前缀不会把全部任务删掉。
func TestDeleteTasksByAppID_RejectsEmpty(t *testing.T) {
	_, cleanup := setupScheduler(t)
	defer cleanup()
	if _, err := service.DeleteTasksByAppID(""); err == nil {
		t.Fatal("empty app id must be refused")
	}
}
