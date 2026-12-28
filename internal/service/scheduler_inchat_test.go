package service

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/ws"

	"github.com/stretchr/testify/require"
)

// setupInChatTaskTables adds the two task tables to the shared session-command
// fixture. They are created here rather than in that fixture because only these
// tests need them.
func setupInChatTaskTables(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS scheduled_tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			name TEXT NOT NULL,
			cron_expr TEXT NOT NULL,
			agent_id TEXT NOT NULL,
			prompt TEXT NOT NULL,
			script TEXT NOT NULL DEFAULT '',
			script_timeout INTEGER NOT NULL DEFAULT 0,
			session_id TEXT DEFAULT '',
			target_session_id TEXT NOT NULL DEFAULT '',			app_id TEXT NOT NULL DEFAULT '',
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
			status TEXT DEFAULT 'active',
			repeat_mode TEXT DEFAULT 'unlimited',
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
			event_url TEXT NOT NULL DEFAULT '',
			event_summary TEXT NOT NULL DEFAULT '',
			script_exit_code INTEGER,
			script_stdout TEXT NOT NULL DEFAULT '',
			script_stderr TEXT NOT NULL DEFAULT '',
			script_duration_ms INTEGER,
			read_at DATETIME,
			message_id INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`)
	require.NoError(t, err)
}

func TestInspectInChatTargetSession_Valid(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	setupInChatTaskTables(t, db)

	// 项目 id 由路径决定，而路径的写法随平台变（Windows 的盘符/分隔符），
	// 所以先按生产口径取一次 id，再拿它造会话。
	projectDir := t.TempDir()
	projectID, err := store.ProjectIDForPath(projectDir)
	require.NoError(t, err)
	_, err = db.Exec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type) VALUES ('s-chat', ?, 'claude', 'T', 'agent-1', 'chat')",
		projectID,
	)
	require.NoError(t, err)

	backend, agentID, archived, err := InspectInChatTargetSession("s-chat", projectDir)
	require.NoError(t, err)
	require.Equal(t, "claude", backend)
	require.Equal(t, "agent-1", agentID)
	require.False(t, archived)
}

func TestInspectInChatTargetSession_RejectsMissingGroupAndOtherProject(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	setupInChatTaskTables(t, db)

	projectDir := t.TempDir()
	projectID, err := store.ProjectIDForPath(projectDir)
	require.NoError(t, err)
	otherDir := t.TempDir()
	otherID, err := store.ProjectIDForPath(otherDir)
	require.NoError(t, err)
	_, err = db.Exec(`
		INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES
			('s-group', ?, 'claude', 'G', 'group'),
			('s-other', ?, 'claude', 'O', 'chat')
	`, projectID, otherID)
	require.NoError(t, err)

	_, _, _, err = InspectInChatTargetSession("nope", projectDir)
	require.Error(t, err, "a missing session must be rejected")

	_, _, _, err = InspectInChatTargetSession("s-group", projectDir)
	require.Error(t, err, "a group is not a conversation and must be rejected")

	_, _, _, err = InspectInChatTargetSession("s-other", projectDir)
	require.Error(t, err, "a conversation from another project must be rejected")
}

// An archived conversation is still a valid binding: the task is armed and its
// results must not vanish into the archive, so the run restores it first.
func TestResolveInChatTargetSession_RestoresArchived(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	setupInChatTaskTables(t, db)

	projectDir := t.TempDir()
	projectID, err := store.ProjectIDForPath(projectDir)
	require.NoError(t, err)
	_, err = db.Exec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, archived, session_type) VALUES ('s-arch', ?, 'claude', 'T', 'agent-1', 1, 'chat')",
		projectID,
	)
	require.NoError(t, err)

	task := &model.ScheduledTask{ID: 7, TargetSessionID: "s-arch"}
	sid, backend, agentID, err := resolveInChatTargetSession(task, projectDir)
	require.NoError(t, err)
	require.Equal(t, "s-arch", sid)
	require.Equal(t, "claude", backend)
	require.Equal(t, "agent-1", agentID)

	var archived int
	require.NoError(t, db.QueryRow("SELECT archived FROM chat_sessions WHERE id = 's-arch'").Scan(&archived))
	require.Equal(t, 0, archived, "the run must bring the conversation back into the list")
}

func TestTaskNamesBoundToSession(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	setupInChatTaskTables(t, db)

	_, err := db.Exec(`
		INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, target_session_id) VALUES
			(1, '每日 AI 要闻', '0 8 * * *', 'a', 'p', 's-bound'),
			(1, '周报汇总', '0 9 * * 1', 'a', 'p', 's-bound'),
			(1, '独立任务', '0 9 * * *', 'a', 'p', '')
	`)
	require.NoError(t, err)

	names, err := TaskNamesBoundToSession("s-bound")
	require.NoError(t, err)
	require.Len(t, names, 2)

	names, err = TaskNamesBoundToSession("s-free")
	require.NoError(t, err)
	require.Empty(t, names)
}

// HardDeleteSession must clear the binding (so the task falls back to the
// standalone behavior) and detach — not delete — the run history.
func TestHardDeleteSession_ClearsInChatBindingAndKeepsHistory(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	setupInChatTaskTables(t, db)

	_, err := db.Exec(`
		INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES ('s-doomed', 1, 'claude', 'T', 'chat');
		INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, target_session_id) VALUES (1, 'task', '0 8 * * *', 'a', 'p', 's-doomed');
		INSERT INTO task_executions (task_id, session_id, status) VALUES (1, 's-doomed', 'completed');
	`)
	require.NoError(t, err)

	require.NoError(t, HardDeleteSession("s-doomed"))

	var target string
	require.NoError(t, db.QueryRow("SELECT target_session_id FROM scheduled_tasks WHERE id = 1").Scan(&target))
	require.Equal(t, "", target, "the binding must be cleared so the task keeps working")

	var execSessionID string
	require.NoError(t, db.QueryRow("SELECT session_id FROM task_executions WHERE id = 1").Scan(&execSessionID))
	require.Equal(t, "", execSessionID, "the run log must survive with its conversation detached")
}

// EnqueueAndWait must return the outcome of ITS OWN message, not of whatever
// else the session's queue happens to contain.
func TestEnqueueAndWait_ReturnsOwnTurnResult(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	setupInChatTaskTables(t, db)

	_, err := db.Exec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type) VALUES ('s-wait', 1, 'claude', 'T', 'agent-1', 'chat')",
	)
	require.NoError(t, err)
	defer FinishSessionRun("s-wait")

	restore := SetLaunchSessionExecutionForTest(func(cfg LaunchConfig) {
		// Simulate another message finishing first: the waiter must ignore it.
		cfg.OnTurnDone("q-other", 1, DrainResult{MsgID: 11})
		cfg.OnTurnDone(cfg.QueueID, 2, DrainResult{MsgID: 22})
	})
	defer SetLaunchSessionExecutionForTest(restore)

	res, err := EnqueueAndWait(context.Background(), EnqueueStartConfig{
		SessionID:   "s-wait",
		ProjectPath: "/proj",
		BackendName: "claude",
		Message:     "run",
	})
	require.NoError(t, err)
	require.EqualValues(t, 22, res.MsgID)
}

// A cancel that lands while the message is still queued removes the row (and
// tells clients to drop the pending bubble) instead of leaving it to run later.
func TestEnqueueAndWait_CancelWhileQueued_RemovesRow(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	setupInChatTaskTables(t, db)

	_, err := db.Exec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type) VALUES ('s-busy', 1, 'claude', 'T', 'agent-1', 'chat')",
	)
	require.NoError(t, err)

	// Occupy the session so the enqueued message stays queued (never launched).
	_, created := TryClaimSessionRun("s-busy")
	require.True(t, created)
	defer FinishSessionRun("s-busy")

	ctx, cancel := context.WithCancel(context.Background())
	go func() { cancel() }()

	res, err := EnqueueAndWait(ctx, EnqueueStartConfig{
		SessionID:   "s-busy",
		ProjectPath: "/proj",
		BackendName: "claude",
		Message:     "run",
	})
	require.NoError(t, err)
	require.Equal(t, "user", res.CancelReason)

	count := GetQueuedCount("s-busy")
	require.Equal(t, 0, count, "the queued row must be removed so it cannot run later")
}

// ── runTaskInChat: outcome mapping ──
//
// These drive the real EnqueueAndWait path with a stubbed launch, so they pin
// the part that decides what the task page and the schedule bookkeeping see:
// which turn outcome becomes completed / cancelled / failed, and that every
// finished attempt still counts as a run.

func newInChatRunFixture(t *testing.T) (*Scheduler, *model.ScheduledTask, int64) {
	t.Helper()
	db := setupTestDBForSessionCommand(t)
	t.Cleanup(func() { _ = db.Close() })
	setupInChatTaskTables(t, db)

	_, err := db.Exec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type) VALUES ('s-inchat', 1, 'claude', 'T', 'agent-1', 'chat')",
	)
	require.NoError(t, err)

	task := &model.ScheduledTask{
		ProjectPath: "/proj",
		Name:        "每日要闻",
		CronExpr:    "0 8 * * *",
		AgentID:     "agent-1",
		Prompt:      "p",
		RepeatMode:  "unlimited",
		Status:      "active",
	}
	require.NoError(t, insertTask(task))

	execID, err := AddTaskExecution(task.ID, "s-inchat", "auto")
	require.NoError(t, err)

	s := NewScheduler()
	t.Cleanup(s.Stop)
	t.Cleanup(func() { FinishSessionRun("s-inchat") })
	return s, task, execID
}

func stubTurn(t *testing.T, res DrainResult) {
	t.Helper()
	restore := SetLaunchSessionExecutionForTest(func(cfg LaunchConfig) {
		cfg.OnTurnStart(cfg.QueueID)
		cfg.OnTurnDone(cfg.QueueID, 1, res)
	})
	t.Cleanup(func() { SetLaunchSessionExecutionForTest(restore) })
}

func TestRunTaskInChat_CleanTurnCompletesAndAdvances(t *testing.T) {
	s, task, execID := newInChatRunFixture(t)
	stubTurn(t, DrainResult{MsgID: 5})

	ctx, cancel := context.WithCancel(context.Background())
	s.runTaskInChat(ctx, cancel, task, "/proj", "claude", "s-inchat", execID, "prompt", "auto")

	require.Equal(t, statusCompleted, executionStatusOf(t, execID))
	require.EqualValues(t, 1, taskRunCountOf(t, task.ID), "a completed run must count once")
	require.NotNil(t, taskNextRunOf(t, task.ID), "the schedule must advance")
}

func TestRunTaskInChat_ErrorMarksFailedButStillCounts(t *testing.T) {
	s, task, execID := newInChatRunFixture(t)
	stubTurn(t, DrainResult{Err: "backend exploded"})

	ctx, cancel := context.WithCancel(context.Background())
	s.runTaskInChat(ctx, cancel, task, "/proj", "claude", "s-inchat", execID, "prompt", "auto")

	require.Equal(t, statusFailed, executionStatusOf(t, execID))
	require.EqualValues(t, 1, taskRunCountOf(t, task.ID))
}

// A cancel that comes from the task's own context is the user pressing cancel
// on the task: recorded as cancelled.
func TestRunTaskInChat_CancelledByTaskContext(t *testing.T) {
	s, task, execID := newInChatRunFixture(t)
	stubTurn(t, DrainResult{CancelReason: "user"})

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the task's own context was cancelled (CancelExecution / shutdown)
	s.runTaskInChat(ctx, cancel, task, "/proj", "claude", "s-inchat", execID, "prompt", "auto")

	require.Equal(t, statusCancelled, executionStatusOf(t, execID))
	require.EqualValues(t, 1, taskRunCountOf(t, task.ID))
}

// A cancel from the CONVERSATION's side (the user stopped their own turn, or
// the conversation was deleted) is NOT a task cancellation: the run produced
// nothing, so it must be recorded as failed.
func TestRunTaskInChat_CancelledFromConversationIsFailed(t *testing.T) {
	s, task, execID := newInChatRunFixture(t)
	stubTurn(t, DrainResult{CancelReason: "user"})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel() // task context stays live
	s.runTaskInChat(ctx, cancel, task, "/proj", "claude", "s-inchat", execID, "prompt", "auto")

	require.Equal(t, statusFailed, executionStatusOf(t, execID))
	require.EqualValues(t, 1, taskRunCountOf(t, task.ID))
}

// A message dropped with the queue never ran: the task must be marked failed,
// not cancelled-by-request, and it must not look like a successful run.
func TestRunTaskInChat_QueueDroppedIsFailed(t *testing.T) {
	s, task, execID := newInChatRunFixture(t)
	stubTurn(t, DrainResult{CancelReason: cancelReasonDropped})

	ctx, cancel := context.WithCancel(context.Background())
	s.runTaskInChat(ctx, cancel, task, "/proj", "claude", "s-inchat", execID, "prompt", "auto")

	require.Equal(t, statusFailed, executionStatusOf(t, execID))
	require.EqualValues(t, 1, taskRunCountOf(t, task.ID))
}

// The execution id must reach the turn that runs the message, or the reply is
// never pinned and the run's history shows nothing. The turn can start long
// after the enqueue (the message queues behind the user's own turn, or the
// reaper picks it up after a restart), so the id rides on the queued row.
func TestRunTaskInChat_HandsTheExecutionIDToTheTurn(t *testing.T) {
	s, task, execID := newInChatRunFixture(t)

	var handed int64
	restore := SetLaunchSessionExecutionForTest(func(cfg LaunchConfig) {
		handed = cfg.ExecutionID
		cfg.OnTurnStart(cfg.QueueID)
		cfg.OnTurnDone(cfg.QueueID, 1, DrainResult{MsgID: 5})
	})
	t.Cleanup(func() { SetLaunchSessionExecutionForTest(restore) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.runTaskInChat(ctx, cancel, task, "/proj", "claude", "s-inchat", execID, "prompt", "auto")

	require.Equal(t, execID, handed, "the turn must know which execution its reply belongs to")
}

// A cancelled in-chat run must report the cancel only AFTER its turn settled.
//
// The pin is written during finalize, on the turn's own goroutine. Emitting the
// task event as soon as the cancel was signaled made the notification carry no
// preview and message id 0, while the history row (same pin) described the reply
// — two surfaces telling different stories about one run.
func TestRunTaskInChat_WaitsForTheTurnToSettleBeforeReportingCancel(t *testing.T) {
	s, task, execID := newInChatRunFixture(t)

	origMgr := ws.GetManager()
	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	t.Cleanup(func() { ws.SetManagerForTest(origMgr) })
	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "sched-inchat-cancel", "")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	started := make(chan struct{})
	var pinned int64
	restore := SetLaunchSessionExecutionForTest(func(cfg LaunchConfig) {
		cfg.OnTurnStart(cfg.QueueID)
		close(started)
		go func() {
			// Stand in for the executor: the cancel stops the turn, which then
			// persists its partial reply, pins it, and reports the outcome. The
			// delay makes "report before the turn settled" observable — without
			// it the two orderings would race and the test could pass either way.
			<-ctx.Done()
			time.Sleep(50 * time.Millisecond)
			res, err := store.WriteExec(
				"INSERT INTO chat_history (project_id, role, content, session_id, backend) VALUES (1, 'assistant', ?, 's-inchat', 'claude')",
				`{"blocks":[{"type":"text","text":"取消前已经写出的内容"}]}`,
			)
			if err != nil {
				return
			}
			pinned, _ = res.LastInsertId()
			_ = SetExecutionMessageID(execID, pinned)
			cfg.OnTurnDone(cfg.QueueID, 1, DrainResult{MsgID: pinned})
		}()
	})
	t.Cleanup(func() { SetLaunchSessionExecutionForTest(restore) })

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runTaskInChat(ctx, cancel, task, "/proj", "claude", "s-inchat", execID, "prompt", "auto")
	}()

	<-started // the turn is running, so the cancel takes the "settle first" branch
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the run did not terminate after cancelling the turn")
	}

	require.NotZero(t, pinned, "the fake turn must have pinned its reply")

	var cancelled *ws.TaskUpdateData
	for _, ev := range sub.GetBufferedEvents() {
		if data, ok := ev.Data.(*ws.TaskUpdateData); ok && data.Status == "cancelled" {
			cancelled = data
		}
	}
	require.NotNil(t, cancelled, "the cancel path must emit a cancelled task_update")
	require.Equal(t, pinned, cancelled.MessageID,
		"the event must be emitted after the turn pinned its reply, not before")
	require.Contains(t, cancelled.ResponsePreview, "取消前已经写出的内容")
}

func executionStatusOf(t *testing.T, execID int64) string {
	t.Helper()
	var status string
	require.NoError(t, store.ReadDB().QueryRow("SELECT status FROM task_executions WHERE id = ?", execID).Scan(&status))
	return status
}

func taskRunCountOf(t *testing.T, taskID int64) int {
	t.Helper()
	var n int
	require.NoError(t, store.ReadDB().QueryRow("SELECT run_count FROM scheduled_tasks WHERE id = ?", taskID).Scan(&n))
	return n
}

func taskNextRunOf(t *testing.T, taskID int64) *string {
	t.Helper()
	var next sql.NullString
	require.NoError(t, store.ReadDB().QueryRow("SELECT next_run_at FROM scheduled_tasks WHERE id = ?", taskID).Scan(&next))
	if !next.Valid {
		return nil
	}
	return &next.String
}

// A waiter whose message is dropped with the queue (a turn failed / the user
// cancelled their own turn) must be woken instead of blocking forever.
func TestEnqueueAndWait_WakesWhenQueueIsDropped(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	setupInChatTaskTables(t, db)

	_, err := db.Exec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type) VALUES ('s-drop', 1, 'claude', 'T', 'agent-1', 'chat')",
	)
	require.NoError(t, err)

	// Occupy the session so the message stays queued and never launches.
	_, created := TryClaimSessionRun("s-drop")
	require.True(t, created)
	defer FinishSessionRun("s-drop")

	type outcome struct {
		res DrainResult
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, waitErr := EnqueueAndWait(context.Background(), EnqueueStartConfig{
			SessionID:   "s-drop",
			ProjectPath: "/proj",
			BackendName: "claude",
			Message:     "run",
		})
		done <- outcome{res, waitErr}
	}()

	// Let the enqueue land, then simulate the drain loop abandoning the queue.
	require.Eventually(t, func() bool { return GetQueuedCount("s-drop") == 1 }, 2*time.Second, 10*time.Millisecond)
	clearQueueAndEmitCancel(DrainConfig{SessionID: "s-drop"})

	select {
	case got := <-done:
		require.NoError(t, got.err)
		require.Equal(t, cancelReasonDropped, got.res.CancelReason)
	case <-time.After(3 * time.Second):
		t.Fatal("EnqueueAndWait must not block after its message is dropped with the queue")
	}
}

// The single-message cancel path (DELETE /api/ai/queue?queueId=) must wake the
// waiter too — it deletes the row directly and never goes through the drain
// loop's clearing helper.
func TestCancelQueuedMessage_WakesWaiter(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()
	setupInChatTaskTables(t, db)

	_, err := db.Exec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, session_type) VALUES ('s-cancel-q', 1, 'claude', 'T', 'agent-1', 'chat')",
	)
	require.NoError(t, err)

	_, created := TryClaimSessionRun("s-cancel-q")
	require.True(t, created)
	defer FinishSessionRun("s-cancel-q")

	done := make(chan DrainResult, 1)
	go func() {
		res, waitErr := EnqueueAndWait(context.Background(), EnqueueStartConfig{
			SessionID:   "s-cancel-q",
			ProjectPath: "/proj",
			BackendName: "claude",
			Message:     "run",
		})
		if waitErr == nil {
			done <- res
		}
	}()

	require.Eventually(t, func() bool { return GetQueuedCount("s-cancel-q") == 1 }, 2*time.Second, 10*time.Millisecond)
	ids, err := GetQueuedQueueIDs("s-cancel-q")
	require.NoError(t, err)
	require.Len(t, ids, 1)
	require.NoError(t, CancelQueuedMessage("s-cancel-q", ids[0]))

	select {
	case res := <-done:
		require.Equal(t, cancelReasonDropped, res.CancelReason)
	case <-time.After(3 * time.Second):
		t.Fatal("EnqueueAndWait must not block after its message is cancelled individually")
	}
}
