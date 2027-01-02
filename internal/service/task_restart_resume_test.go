package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/ws"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingTaskBackend answers every turn immediately and remembers the prompt,
// so a test can assert WHAT the resumed run was asked to do.
type recordingTaskBackend struct {
	name   string
	mu     sync.Mutex
	prompt string
	// emptyReply makes every turn answer with no content, which classifies the
	// attempt as abnormal and drives the run into the failure branch.
	emptyReply bool
}

func (b *recordingTaskBackend) Name() string { return b.name }

// resumeBackendSeq keeps every test's backend name unique: RegisterBackend
// panics on a duplicate name, and these tests all live in one process.
var resumeBackendSeq atomic.Int64

func newResumeBackend() *recordingTaskBackend {
	name := fmt.Sprintf("test-task-resume-%d", resumeBackendSeq.Add(1))
	b := &recordingTaskBackend{name: name}
	ai.RegisterBackend(name, func() ai.AIBackend { return b })
	return b
}

func (b *recordingTaskBackend) ExecuteStream(_ context.Context, req ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	b.mu.Lock()
	b.prompt = req.Prompt
	empty := b.emptyReply
	b.mu.Unlock()
	ch := make(chan ai.StreamEvent, 4)
	// An empty reply is the cheapest way to make a turn end abnormally without
	// a crash: no content, then done. Stays a valid backend for every other test.
	if !empty {
		ch <- ai.StreamEvent{Type: "content", Content: "continued"}
	}
	ch <- ai.StreamEvent{Type: "done"}
	close(ch)
	return ch, nil
}

func (b *recordingTaskBackend) lastPrompt() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.prompt
}

// blockingResumeBackend holds one turn open until the test releases it, so a
// test can observe the run while it is genuinely in flight (claim, cancel
// context, streaming row) instead of after it has already finished.
type blockingResumeBackend struct {
	name    string
	started chan struct{}
	proceed chan struct{}
}

func newBlockingResumeBackend() *blockingResumeBackend {
	name := fmt.Sprintf("test-task-resume-block-%d", resumeBackendSeq.Add(1))
	b := &blockingResumeBackend{
		name:    name,
		started: make(chan struct{}),
		proceed: make(chan struct{}),
	}
	ai.RegisterBackend(name, func() ai.AIBackend { return b })
	return b
}

func (b *blockingResumeBackend) Name() string { return b.name }

func (b *blockingResumeBackend) ExecuteStream(ctx context.Context, _ ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	ch := make(chan ai.StreamEvent, 2)
	ch <- ai.StreamEvent{Type: "content", Content: "continued"}
	close(b.started)
	go func() {
		defer close(ch)
		select {
		case <-b.proceed:
			ch <- ai.StreamEvent{Type: "done"}
		case <-ctx.Done():
			// Never the terminal event: the caller must see a cancelled turn,
			// which is what the shutdown path produces.
		}
	}()
	return ch, nil
}

// release lets the in-flight turn finish normally.
func (b *blockingResumeBackend) release() {
	select {
	case <-b.proceed:
	default:
		close(b.proceed)
	}
}

// awaitRun blocks until the backend has been entered.
func awaitRun(t *testing.T, started <-chan struct{}) {
	t.Helper()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the resumed run never reached the backend")
	}
}

// seedInterruptedExecution builds the state a restart leaves behind: a task, the
// session it was running in (with history, so the agent resumes it), and an
// execution row that the shutdown marked as interrupted.
func seedInterruptedExecution(t *testing.T, backend ai.AIBackend, taskStatus string) (*Scheduler, *model.ScheduledTask, string, int64) {
	t.Helper()
	setupSchedulerExecDB(t)

	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"test-agent": {
			ID:                  "test-agent",
			Name:                "Test Agent",
			Backend:             backend.Name(),
			RuntimeSystemPrompt: "test prompt",
		},
	}
	t.Cleanup(func() { model.Agents = origAgents })

	origMgr := ws.GetManager()
	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	t.Cleanup(func() { ws.SetManagerForTest(origMgr) })

	s := NewScheduler()
	t.Cleanup(s.Stop)

	const projectPath = "/tmp/task-restart-resume"
	task := &model.ScheduledTask{
		ProjectPath: projectPath,
		Name:        "Resume Task",
		CronExpr:    "0 * * * *",
		AgentID:     "test-agent",
		Prompt:      "do the thing",
		Status:      "active",
		RepeatMode:  "unlimited",
	}
	require.NoError(t, s.AddTask(task))

	sessionID, err := CreateSessionWithLockedTitle(projectPath, backend.Name(), "⏰ "+task.Name, "test-agent", "", "default", "scheduled")
	require.NoError(t, err)
	_, err = AddChatMessage(projectPath, backend.Name(), sessionID, "user", "do the thing", nil, false, "")
	require.NoError(t, err)
	_, err = AddChatMessage(projectPath, backend.Name(), sessionID, "assistant",
		`{"blocks":[{"type":"text","text":"partial work","done":true}]}`, nil, false, "")
	require.NoError(t, err)

	execID, err := AddTaskExecution(task.ID, sessionID, "event")
	require.NoError(t, err)
	// What the graceful shutdown leaves: cancelled + the exact restart marker.
	_, err = store.WriteExec(
		"UPDATE task_executions SET status = 'cancelled', restart_interrupted = 1 WHERE id = ?", execID,
	)
	require.NoError(t, err)
	// The cancel path already counted the run (UpdateTaskStats).
	_, err = store.WriteExec("UPDATE scheduled_tasks SET run_count = 1, status = ? WHERE id = ?", taskStatus, task.ID)
	require.NoError(t, err)
	task.Status = taskStatus

	return s, task, sessionID, execID
}

func executionRow(t *testing.T, execID int64) (status string, flag int) {
	t.Helper()
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT status, restart_interrupted FROM task_executions WHERE id = ?", execID,
	).Scan(&status, &flag))
	return status, flag
}

// TestResumeExecution_ContinuesTheSameRun is the behavior the feature exists
// for: the interrupted execution continues in the SAME session (so the agent
// keeps its context), on the SAME row (so the task list shows one run), with
// the "carry on from where you stopped" instruction rather than the original
// prompt replayed.
func TestResumeExecution_ContinuesTheSameRun(t *testing.T) {
	backend := newResumeBackend()
	s, task, sessionID, execID := seedInterruptedExecution(t, backend, "active")

	require.NoError(t, s.resumeExecution(execID))

	status, flag := executionRow(t, execID)
	assert.Equal(t, "completed", status, "the resumed run finishes the original execution row")
	assert.Equal(t, 0, flag, "the restart marker must be consumed")

	var sessions int
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM chat_sessions WHERE session_type = 'scheduled'",
	).Scan(&sessions))
	assert.Equal(t, 1, sessions, "the run must continue the existing session, not open a new one")

	var executions int
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM task_executions WHERE task_id = ?", task.ID,
	).Scan(&executions))
	assert.Equal(t, 1, executions, "the continuation must reuse the execution row, not add a second run")

	assert.Equal(t, UnattendedNoAskNote+"\n\n"+RestartResumePrompt(), backend.lastPrompt(),
		"the agent is told the run was interrupted and asked to re-check the current state — "+
			"a bare \"continue\" would let it redo effects the interrupted attempt already wrote")

	var runCount int
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT run_count FROM scheduled_tasks WHERE id = ?", task.ID,
	).Scan(&runCount))
	assert.Equal(t, 1, runCount, "finishing the same run must not count a second run")

	var noticeRows int
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM chat_history WHERE session_id = ? AND role = 'system'", sessionID,
	).Scan(&noticeRows))
	assert.Equal(t, 1, noticeRows, "the timeline gets exactly one recovery notice")

	assert.False(t, s.HasRunningExecutions(task.ID), "the claim must be released")
}

// TestResumeExecution_SettlesOnlyItsOwnRow: finishing a resumed run must write
// the terminal status to the execution row it continued — not to every row the
// session owns.
//
// A session accumulates one execution per run, so a session-scoped UPDATE here
// relabelled the session's whole history on every restart-resumed run. The
// older rows are seeded as completed/cancelled and must survive untouched.
func TestResumeExecution_SettlesOnlyItsOwnRow(t *testing.T) {
	backend := newResumeBackend()
	s, task, sessionID, execID := seedInterruptedExecution(t, backend, "active")

	olderCompleted, err := AddTaskExecution(task.ID, sessionID, "event")
	require.NoError(t, err)
	require.NoError(t, UpdateExecutionStatusByID(olderCompleted, statusCompleted))
	olderCancelled, err := AddTaskExecution(task.ID, sessionID, "event")
	require.NoError(t, err)
	require.NoError(t, UpdateExecutionStatusByID(olderCancelled, statusCancelled))

	require.NoError(t, s.resumeExecution(execID))

	status, _ := executionRow(t, execID)
	assert.Equal(t, statusCompleted, status, "the resumed row carries the run's terminal status")

	olderStatus, _ := executionRow(t, olderCompleted)
	assert.Equal(t, statusCompleted, olderStatus,
		"an older finished execution of the same session must keep its own status")
	olderCancelledStatus, _ := executionRow(t, olderCancelled)
	assert.Equal(t, statusCancelled, olderCancelledStatus,
		"an older cancelled execution of the same session must keep its own status")
}

// TestResumeExecution_UnfinishedTurnLeavesNoRunningRow pins the SYMPTOM the
// rest of this feature exists for: a run that never reaches a terminal write
// stayed "running" in the DB forever, so the task list showed a spinner nobody
// could stop and the next restart treated the row as interrupted work again.
//
// An empty reply walks the run into the failure branch, which is the ordinary
// way a resumed run ends badly. Auto-continue is off so the retry loop cannot
// turn one attempt into several.
func TestResumeExecution_UnfinishedTurnLeavesNoRunningRow(t *testing.T) {
	prev := model.ChatAutoContinueEnabled
	model.ChatAutoContinueEnabled = false
	t.Cleanup(func() { model.ChatAutoContinueEnabled = prev })

	backend := newResumeBackend()
	backend.emptyReply = true
	s, task, _, execID := seedInterruptedExecution(t, backend, "active")

	require.NoError(t, s.resumeExecution(execID))

	status, flag := executionRow(t, execID)
	assert.NotEqual(t, "running", status,
		"a resumed run that ends abnormally must not leave its execution row running")
	assert.Equal(t, "failed", status,
		"an empty reply is an abnormal end, so the run is reported as failed")
	assert.Equal(t, 0, flag, "the restart marker must still be consumed exactly once")
	assert.False(t, s.HasRunningExecutions(task.ID), "the claim must be released")
}

// TestResumeExecution_SkipsUnusableTargets covers the remaining ways a row can
// stop being resumable while the server was down. None of them is an error —
// they are decisions the user already made, and the marker is consumed either
// way so a later restart does not try again.
func TestResumeExecution_SkipsUnusableTargets(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, s *Scheduler, task *model.ScheduledTask, sessionID string)
	}{
		{
			name: "task deleted",
			mutate: func(t *testing.T, _ *Scheduler, task *model.ScheduledTask, _ string) {
				_, err := store.WriteExec("DELETE FROM scheduled_tasks WHERE id = ?", task.ID)
				require.NoError(t, err)
			},
		},
		{
			name: "agent removed",
			mutate: func(t *testing.T, _ *Scheduler, _ *model.ScheduledTask, _ string) {
				model.Agents = map[string]*model.Agent{}
			},
		},
		{
			name: "session archived",
			mutate: func(t *testing.T, _ *Scheduler, _ *model.ScheduledTask, sessionID string) {
				_, err := store.WriteExec("UPDATE chat_sessions SET archived = 1 WHERE id = ?", sessionID)
				require.NoError(t, err)
			},
		},
		{
			name: "task already running",
			mutate: func(t *testing.T, s *Scheduler, task *model.ScheduledTask, _ string) {
				s.taskRunning.Store(task.ID, struct{}{})
				t.Cleanup(func() { s.taskRunning.Delete(task.ID) })
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := newResumeBackend()
			s, task, sessionID, execID := seedInterruptedExecution(t, backend, "active")
			tc.mutate(t, s, task, sessionID)

			require.NoError(t, s.resumeExecution(execID))

			status, flag := executionRow(t, execID)
			assert.Equal(t, "cancelled", status, "a skipped resume leaves the row untouched")
			assert.Equal(t, 0, flag, "the marker is consumed even when nothing runs")
			assert.Empty(t, backend.lastPrompt(), "no turn may run for an unusable target")
		})
	}
}

// TestResumeExecution_IsCancellableByShutdown pins the consequence of the
// resumed run not being claimed by the session registry: the NEXT restart found
// nothing to cancel for it. CancelAllRunning walks that registry, so it neither
// cancelled the turn nor wrote the restart marker — the run was left "running"
// in the DB with a dead goroutine and was never resumed again.
func TestResumeExecution_IsCancellableByShutdown(t *testing.T) {
	blocking := newBlockingResumeBackend()
	s, task, sessionID, execID := seedInterruptedExecution(t, blocking, "active")

	done := make(chan struct{})
	go func() {
		defer close(done)
		require.NoError(t, s.resumeExecution(execID))
	}()

	awaitRun(t, blocking.started)

	require.True(t, s.HasRunningExecutions(task.ID),
		"the resumed run must be visible as running, or the shutdown cannot cancel it")
	assert.True(t, IsSessionRunning(sessionID),
		"the resumed run must hold the session, or a second turn can interleave with it")

	s.CancelAllRunning()
	blocking.release()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the resumed run did not stop after CancelAllRunning")
	}

	_, flag := executionRow(t, execID)
	assert.Equal(t, 1, flag,
		"cancelling the resumed run must stamp the restart marker, or the run is lost across the next restart")
	assert.False(t, s.HasRunningExecutions(task.ID), "the claim must be released")
}

// TestResumeExecution_FinalizesInterruptedReplyBeforeStarting pins the second
// half of the same defect: the previous attempt died in the middle of a stream,
// so its assistant row is still streaming=1. The resumed run never closed it, and
// the leftover row made the session look like it was streaming forever.
func TestResumeExecution_FinalizesInterruptedReplyBeforeStarting(t *testing.T) {
	backend := newResumeBackend()
	s, _, sessionID, execID := seedInterruptedExecution(t, backend, "active")

	// What the killed attempt left behind: an assistant row that never got a
	// terminal event.
	msgID, err := AddChatMessage("", backend.Name(), sessionID, "assistant",
		`{"blocks":[{"type":"text","text":"half a thought","done":true}]}`, nil, true, "")
	require.NoError(t, err)

	require.NoError(t, s.resumeExecution(execID))

	var streaming int
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT streaming FROM chat_history WHERE id = ?", msgID,
	).Scan(&streaming))
	assert.Equal(t, 0, streaming,
		"the interrupted attempt's row must be closed before the continuation starts")
}

// TestResumeTaskExecution_RoutesThroughGlobalScheduler covers the wiring main()
// uses: the startup worker must reach the live scheduler, and a missing one must
// be a no-op rather than a panic.
func TestResumeTaskExecution_RoutesThroughGlobalScheduler(t *testing.T) {
	prev := GlobalScheduler
	t.Cleanup(func() { GlobalScheduler = prev })

	GlobalScheduler = nil
	assert.NoError(t, ResumeTaskExecution(1))

	backend := newResumeBackend()
	s, _, _, execID := seedInterruptedExecution(t, backend, "active")
	GlobalScheduler = s

	require.NoError(t, ResumeTaskExecution(execID))
	status, _ := executionRow(t, execID)
	assert.Equal(t, "completed", status, "the row must be resumed through the global scheduler")
}

// TestResumeExecution_SkipsInactiveTask: a task the user paused (or that
// finished) while the server was down must not be resurrected.
func TestResumeExecution_SkipsInactiveTask(t *testing.T) {
	backend := newResumeBackend()
	s, task, _, execID := seedInterruptedExecution(t, backend, "paused")

	require.NoError(t, s.resumeExecution(execID))

	status, flag := executionRow(t, execID)
	assert.Equal(t, "cancelled", status, "a skipped resume leaves the row as it was")
	assert.Equal(t, 0, flag, "the marker is consumed even when the resume is skipped")
	assert.Empty(t, backend.lastPrompt(), "no turn may run for an inactive task")
	assert.False(t, s.HasRunningExecutions(task.ID))
}

// TestResumeExecution_IgnoresClearedFlag: only rows stamped by the shutdown are
// eligible. A user cancel or an ordinary failure must never be resumed.
func TestResumeExecution_IgnoresClearedFlag(t *testing.T) {
	backend := newResumeBackend()
	s, _, _, execID := seedInterruptedExecution(t, backend, "active")
	_, err := store.WriteExec("UPDATE task_executions SET restart_interrupted = 0 WHERE id = ?", execID)
	require.NoError(t, err)

	require.NoError(t, s.resumeExecution(execID))

	status, _ := executionRow(t, execID)
	assert.Equal(t, "cancelled", status)
	assert.Empty(t, backend.lastPrompt(), "a run without the restart marker is not resumed")
}

// TestStartTaskRestartResume_DisabledClearsFlags: the switch is the user's
// opt-in for spending tokens unattended, and turning it on later must not
// resurrect a restart that already happened.
func TestStartTaskRestartResume_DisabledClearsFlags(t *testing.T) {
	prev := model.ChatAutoContinueEnabled
	model.ChatAutoContinueEnabled = false
	t.Cleanup(func() { model.ChatAutoContinueEnabled = prev })

	_, _, _, execID := seedInterruptedExecution(t, newResumeBackend(), "active")

	ids := startTaskRestartResume(0, func(int64) error {
		t.Error("no execution may be resumed while the switch is off")
		return nil
	})
	assert.Nil(t, ids)

	_, flag := executionRow(t, execID)
	assert.Equal(t, 0, flag, "flags are consumed even when the feature is off")
}

// TestStartTaskRestartResume_SchedulesTheRow: with the switch on, the row is
// handed to the resume function exactly once.
func TestStartTaskRestartResume_SchedulesTheRow(t *testing.T) {
	prev := model.ChatAutoContinueEnabled
	model.ChatAutoContinueEnabled = true
	t.Cleanup(func() { model.ChatAutoContinueEnabled = prev })

	_, _, _, execID := seedInterruptedExecution(t, newResumeBackend(), "active")

	resumed := make(chan int64, 4)
	ids := startTaskRestartResume(0, func(id int64) error {
		resumed <- id
		return nil
	})
	require.Equal(t, []int64{execID}, ids)

	select {
	case got := <-resumed:
		assert.Equal(t, execID, got)
	case <-time.After(2 * time.Second):
		t.Fatal("the interrupted execution was never resumed")
	}
}

// TestCancelAllRunning_MarksAIExecutions: the marker has to be written by the
// shutdown itself — that is what makes the signal exact instead of a guess about
// which cancelled rows "look interrupted".
func TestCancelAllRunning_MarksAIExecutions(t *testing.T) {
	setupSchedulerExecDB(t)
	s := NewScheduler()
	t.Cleanup(s.Stop)

	const sessionID = "sess-shutdown-marker"
	execID, err := AddTaskExecution(1, sessionID, "auto")
	require.NoError(t, err)

	s.AddRunningExecution(&RunningExecution{
		ID: sessionID, TaskID: 1, CancelFunc: func() {}, StartedAt: time.Now(),
		TriggerType: "auto", Phase: RunningPhaseAI, ExecID: execID,
	})
	s.CancelAllRunning()

	_, flag := executionRow(t, execID)
	assert.Equal(t, 1, flag, "a graceful shutdown must mark its AI executions")
}

// TestCancelAllRunning_MarksOnlyTheRunningRow: the marker must name the row
// that was actually running, not every execution the session ever had.
//
// The row lookup used to be `WHERE session_id = ?`, so a session's older runs
// were stamped too and the next startup resumed finished work. Two historical
// rows plus one running row is the smallest shape that shows the difference.
func TestCancelAllRunning_MarksOnlyTheRunningRow(t *testing.T) {
	setupSchedulerExecDB(t)
	s := NewScheduler()
	t.Cleanup(s.Stop)

	const sessionID = "sess-shutdown-scope"
	oldCompleted, err := AddTaskExecution(1, sessionID, "auto")
	require.NoError(t, err)
	require.NoError(t, UpdateExecutionStatusByID(oldCompleted, statusCompleted))
	oldCancelled, err := AddTaskExecution(1, sessionID, "auto")
	require.NoError(t, err)
	require.NoError(t, UpdateExecutionStatusByID(oldCancelled, statusCancelled))
	running, err := AddTaskExecution(1, sessionID, "auto")
	require.NoError(t, err)

	s.AddRunningExecution(&RunningExecution{
		ID: sessionID, TaskID: 1, CancelFunc: func() {}, StartedAt: time.Now(),
		TriggerType: "auto", Phase: RunningPhaseAI, ExecID: running,
	})
	s.CancelAllRunning()

	_, flag := executionRow(t, running)
	assert.Equal(t, 1, flag, "the running execution must be marked for resume")

	_, oldCompletedFlag := executionRow(t, oldCompleted)
	assert.Equal(t, 0, oldCompletedFlag,
		"an already-finished execution of the same session must stay unmarked")
	_, oldCancelledFlag := executionRow(t, oldCancelled)
	assert.Equal(t, 0, oldCancelledFlag,
		"a previously cancelled execution of the same session must stay unmarked")
}

// TestStartTaskRestartResume_UsesProductionDefaults pins the exported entry
// point to the parameterized implementation.
//
// StartTaskRestartResume is what main calls at boot, and it is the only place
// the production delay and resume function are chosen. Every other case drives
// startTaskRestartResume directly, so a swap of those two arguments (or an
// accidental early return) would leave the whole suite green while startup
// resumed nothing.
func TestStartTaskRestartResume_UsesProductionDefaults(t *testing.T) {
	prev := model.ChatAutoContinueEnabled
	model.ChatAutoContinueEnabled = false // keeps the goroutine out of this test
	t.Cleanup(func() { model.ChatAutoContinueEnabled = prev })

	_, _, _, execID := seedInterruptedExecution(t, newResumeBackend(), "active")

	// The switch is off, so the production call must still find and consume the
	// row — that is the only observable side effect available without letting a
	// real resume run.
	ids := StartTaskRestartResume()
	assert.Nil(t, ids, "auto-continue is off, so nothing is scheduled")

	_, flag := executionRow(t, execID)
	assert.Equal(t, 0, flag, "the production entry point must reach interruptedExecutionIDs")
}

// A shutdown that lands during the delay must stop the remaining executions:
// resuming one after the DB starts closing leaves a fresh streaming row that
// the next boot resumes again.
func TestStartTaskRestartResume_AbortsOnShutdown(t *testing.T) {
	prev := model.ChatAutoContinueEnabled
	model.ChatAutoContinueEnabled = true
	t.Cleanup(func() { model.ChatAutoContinueEnabled = prev })

	prevShutdown := ResetShuttingDownForTest()
	if prevShutdown {
		t.Fatal("setup: the package must not already be marked as shutting down")
	}
	t.Cleanup(func() { ResetShuttingDownForTest() })

	_, _, _, execID := seedInterruptedExecution(t, newResumeBackend(), "active")

	resumed := make(chan int64, 4)
	ids := startTaskRestartResume(120*time.Millisecond, func(id int64) error {
		resumed <- id
		return nil
	})
	require.Equal(t, []int64{execID}, ids)
	MarkShuttingDown()

	select {
	case got := <-resumed:
		t.Fatalf("execution %d must not resume after shutdown began", got)
	case <-time.After(400 * time.Millisecond):
	}
}

// A panicking resume must not take the process down: this runs in a bare
// goroutine seconds after startup, against historical rows.
func TestResumeExecutionSafely_SwallowsPanic(t *testing.T) {
	assert.NotPanics(t, func() {
		resumeExecutionSafely(42, func(int64) error {
			panic("boom")
		})
	})
}

// A resume that returns an error is logged, not propagated: the loop must keep
// going with the remaining executions.
func TestResumeExecutionSafely_ContinuesPastAnError(t *testing.T) {
	assert.NotPanics(t, func() {
		resumeExecutionSafely(42, func(int64) error { return errors.New("nope") })
	})
}

// interruptedExecutionIDs is a no-op before the DB is up (early startup paths
// call the resume chain unconditionally).
func TestInterruptedExecutionIDs_WithoutDB(t *testing.T) {
	// A nil write handle is exactly the "not opened yet" state the guard checks.
	t.Cleanup(store.SetDBForTest(nil, nil))

	assert.Nil(t, interruptedExecutionIDs())
}

// The tasks master switch gates restart resume too. A run cut short by a
// restart must not be replayed while scheduled tasks are off — and the marker
// is cleared so switching them on later cannot resurrect that older run.
func TestStartTaskRestartResume_SkippedWhileTasksDisabled(t *testing.T) {
	backend := newResumeBackend()
	_, _, _, execID := seedInterruptedExecution(t, backend, "active")

	origTasks := model.TasksEnabled
	model.TasksEnabled = false
	t.Cleanup(func() { model.TasksEnabled = origTasks })

	assert.Nil(t, StartTaskRestartResume(), "nothing may be scheduled while tasks are disabled")

	_, flag := executionRow(t, execID)
	assert.Zero(t, flag, "the restart marker must be cleared so a later enable does not replay it")
	assert.Empty(t, backend.lastPrompt(), "no turn may run while tasks are disabled")
}

// An agent with an empty backend must NOT be resumed under a guessed backend.
//
// The previous fallback was a literal "codebuddy": the resumed turn then ran on
// an unrelated backend and every message it wrote was filed under that name, so
// the resulting breakage looked like a codebuddy defect instead of bad agent
// data. The resume now stops, marks the execution failed and says why.
func TestResumeExecution_EmptyBackendAborts(t *testing.T) {
	backend := newResumeBackend()
	s, _, _, execID := seedInterruptedExecution(t, backend, "active")

	model.Agents["test-agent"].Backend = ""

	require.NoError(t, s.resumeExecution(execID),
		"the caller gets no error: the refusal is logged and recorded on the execution row")

	status, _ := executionRow(t, execID)
	assert.Equal(t, statusFailed, status,
		"the row must not be left claiming to be running after an aborted resume")
	assert.Empty(t, backend.lastPrompt(), "no turn may run without a backend to run it on")
}

// 工作流任务没有自己的专家、由工作流插件按运行续跑：这条链路必须跳过它，
// 不能把它标成「agent 不可用」后把章消耗掉。
func TestResumeExecution_SkipsWorkflowTask(t *testing.T) {
	backend := newResumeBackend()
	_, task, _, execID := seedInterruptedExecution(t, backend, "active")
	_, err := store.WriteExec("UPDATE scheduled_tasks SET target_kind = 'workflow' WHERE id = ?", task.ID)
	require.NoError(t, err)
	// 工作流任务没有专家：若没跳过就会走到 agent 不可用的分支。
	model.Agents = map[string]*model.Agent{}

	s := NewScheduler()
	t.Cleanup(s.Stop)
	require.NoError(t, s.resumeExecution(execID))

	status, flag := executionRow(t, execID)
	assert.Equal(t, "cancelled", status, "跳过时执行行不动")
	assert.Equal(t, 0, flag, "章照样清掉")
	assert.Empty(t, backend.lastPrompt(), "工作流任务不能在这里起一轮")
}
