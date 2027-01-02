package workflow

import (
	"context"
	"sync"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// restart_resume_test.go 覆盖「工作流被服务重启打断后自动续跑」这条链路：
// 暂停类型就是信号（wait_reason=restart）、开关闸门、以及真的接着跑。

// withAutoContinue 临时改自动续跑开关（service.AutoContinueEnabled 读它）。
func withAutoContinue(t *testing.T, on bool) {
	t.Helper()
	prev := model.ChatAutoContinueEnabled
	model.ChatAutoContinueEnabled = on
	t.Cleanup(func() { model.ChatAutoContinueEnabled = prev })
}

// 启动兜底：只有「重启那一刻还在 running 且没有节点在等人」的运行落
// wait_reason=restart；有 paused 节点（等你回答 / 点交接）的落 node——那是
// 等人，不是被打断，重启后不该自动拉起来。
func TestMarkRunningRunsPaused_WaitReasonSplitsRestartAndNode(t *testing.T) {
	useFixtureDB(t)

	running := &Run{ID: "r_run", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning, SessionID: "s1"}
	running.State.NodeStatuses = map[string]NodeStatus{"a": NodeRunning}
	require.NoError(t, insertRun(running))

	waiting := &Run{ID: "r_wait", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning, SessionID: "s2"}
	waiting.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused}
	require.NoError(t, insertRun(waiting))

	_, err := markRunningRunsPaused()
	require.NoError(t, err)

	got, err := getRun("r_run")
	require.NoError(t, err)
	require.Equal(t, RunPaused, got.Status)
	require.Equal(t, WaitReasonRestart, got.WaitReason, "重启打断的运行写 restart")

	gotWait, err := getRun("r_wait")
	require.NoError(t, err)
	require.Equal(t, RunPaused, gotWait.Status)
	require.Equal(t, WaitReasonNode, gotWait.WaitReason, "等你处理的运行写 node，不是 restart")
}

// 服务正在关闭时被中断的运行：收尾是「已暂停 · 服务重启中断」（wait_reason =
// restart，节点原因 restart），不是 cancelled——重启后才能识别出来自动续跑。
func TestExecuteRun_ShutdownMarksRestartPause(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	prev := service.ResetShuttingDownForTest()
	t.Cleanup(func() {
		service.ResetShuttingDownForTest()
		if prev {
			service.MarkShuttingDown()
		}
	})
	service.MarkShuttingDown()

	run := &Run{
		ID: "r_shutdown", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning,
		ProjectID: projectID, SessionID: "sess_sd", TotalNodes: 1,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodeRunning}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Status: NodeRunning,
	}))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	executeRun(ctx, run, nil)

	got, err := getRun(run.ID)
	require.NoError(t, err)
	require.Equal(t, RunPaused, got.Status, "服务重启打断不是取消")
	require.Equal(t, WaitReasonRestart, got.WaitReason)
	row, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.Equal(t, NodePaused, row.Status)
	require.Equal(t, reasonRestart, row.Error, "节点原因写服务重启中断")
}

// 开关关着：不续跑。
func TestStartRestartResume_DisabledSkips(t *testing.T) {
	useFixtureDB(t)
	withAutoContinue(t, false)

	run := &Run{ID: "r_gate", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunPaused, SessionID: "s1", WaitReason: WaitReasonRestart}
	require.NoError(t, insertRun(run))

	called := 0
	ids := startRestartResume(time.Millisecond, func(id string) (*Run, error) {
		called++
		return nil, nil
	})
	require.Nil(t, ids)
	time.Sleep(20 * time.Millisecond)
	require.Equal(t, 0, called, "开关关着不续跑")
}

// 开关开着：只续 wait_reason=restart 的暂停运行；没有这个类型的运行不碰。
func TestStartRestartResume_ResumesRestartPausedRunsOnly(t *testing.T) {
	useFixtureDB(t)
	withAutoContinue(t, true)

	stamped := &Run{ID: "r_resume", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunPaused, SessionID: "s1", WaitReason: WaitReasonRestart}
	require.NoError(t, insertRun(stamped))
	manual := &Run{ID: "r_manual", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunPaused, SessionID: "s2", WaitReason: WaitReasonManual}
	require.NoError(t, insertRun(manual))

	var mu sync.Mutex
	var resumed []string
	ids := startRestartResume(time.Millisecond, func(id string) (*Run, error) {
		mu.Lock()
		resumed = append(resumed, id)
		mu.Unlock()
		return nil, nil
	})
	require.Equal(t, []string{"r_resume"}, ids)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(resumed)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	require.Equal(t, []string{"r_resume"}, resumed)
	mu.Unlock()
}

// 续跑前把定时任务那条执行记录放回 running（重启时它已被结算成 failed），
// 否则续跑跑完的结算只改 running 行、落不上结果。没有 task_executions 表时
// 静默跳过。
func TestReopenTaskExecution(t *testing.T) {
	useFixtureDB(t)
	_, err := writeExec(`CREATE TABLE task_executions (
		id INTEGER PRIMARY KEY AUTOINCREMENT, status TEXT NOT NULL,
		restart_interrupted INTEGER NOT NULL DEFAULT 0, workflow_run_id TEXT NOT NULL DEFAULT '')`)
	require.NoError(t, err)
	_, err = writeExec(`INSERT INTO task_executions (status, restart_interrupted, workflow_run_id) VALUES ('failed', 1, 'r_reopen'), ('completed', 0, 'r_other')`)
	require.NoError(t, err)

	reopenTaskExecution("r_reopen")

	var status string
	var flag int
	require.NoError(t, readDB().QueryRow(`SELECT status, restart_interrupted FROM task_executions WHERE workflow_run_id = 'r_reopen'`).Scan(&status, &flag))
	require.Equal(t, "running", status)
	require.Equal(t, 0, flag, "工作流的章清掉，别让任务续跑链路再来处理这条")

	require.NoError(t, readDB().QueryRow(`SELECT status FROM task_executions WHERE workflow_run_id = 'r_other'`).Scan(&status))
	require.Equal(t, "completed", status, "别的执行不动")
}

// 端到端：被重启打断（wait_reason=restart + 节点 paused + 原因 restart）的运行，
// 自动续跑后真的接着跑完。取消（cancelled）、手动暂停（manual）、等你处理（node）、
// 已完成的都不续——取消是用户的明确决定，自动拉起来违背它。
func TestStartRestartResume_ResumesRunToCompletion(t *testing.T) {
	t.Run("paused-restart", func(t *testing.T) {
		useWorkflowRunDB(t)
		quietStreamsAll(t)
		useFakeAgents(t)
		withAutoContinue(t, true)
		project := newProjectDir(t)
		projectID, err := store.ProjectIDForPath(project)
		require.NoError(t, err)

		run := &Run{
			ID: "r_e2e", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunPaused,
			ProjectID: projectID, SessionID: "s_e2e", TotalNodes: 1, Unattended: true,
			WaitReason: WaitReasonRestart,
		}
		run.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused}
		run.State.Rounds = map[string]int{"a": 0}
		run.State.ensure()
		require.NoError(t, insertRun(run))
		require.NoError(t, insertRunNode(&RunNode{
			RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", AgentID: "claude",
			Status: NodePaused, Error: reasonRestart, SessionID: "ns_e2e",
		}))

		ids := startRestartResume(time.Millisecond, ResumeRun)
		require.Equal(t, []string{run.ID}, ids)

		// 续跑发生在后台 goroutine 里：等它真的把这次运行跑完（不能只看
		// engineRegistry——句柄还没登记时会被当成「已停」）。
		var done *Run
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			got, gerr := getRun(run.ID)
			require.NoError(t, gerr)
			if got != nil && got.Status == RunSucceeded {
				done = got
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		require.NotNil(t, done, "运行应在自动续跑后跑到 succeeded")
	})

	for _, tc := range []struct {
		name       string
		status     RunStatus
		waitReason string
	}{
		{"cancelled", RunCancelled, ""},
		{"paused-manual", RunPaused, WaitReasonManual},
		{"paused-node", RunPaused, WaitReasonNode},
		{"succeeded", RunSucceeded, ""},
	} {
		t.Run("skip-"+tc.name, func(t *testing.T) {
			useWorkflowRunDB(t)
			withAutoContinue(t, true)
			run := &Run{
				ID: "r_skip", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: tc.status,
				SessionID: "s_skip", TotalNodes: 1, WaitReason: tc.waitReason,
			}
			run.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused}
			run.State.ensure()
			require.NoError(t, insertRun(run))

			called := 0
			ids := startRestartResume(time.Millisecond, func(id string) (*Run, error) {
				called++
				return nil, nil
			})
			require.Nil(t, ids, "取消 / 手动暂停 / 等你处理 / 已完成的运行都不该自动续跑")
			time.Sleep(20 * time.Millisecond)
			require.Equal(t, 0, called)
		})
	}
}
