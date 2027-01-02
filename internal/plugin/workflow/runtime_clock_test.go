package workflow

import (
	"context"
	"testing"
	"time"

	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// runtime_clock_test.go 覆盖「单次运行总时长」（规格 9.7）：只算非等待时间。

// fixedClock 把 clockNow 固定在 t，测试里手动往后拨。
func fixedClock(t *testing.T) *time.Time {
	t.Helper()
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	old := clockNow
	clockNow = func() time.Time { return now }
	t.Cleanup(func() { clockNow = old })
	return &now
}

func TestActiveTime_CountsOnlyNonWaiting(t *testing.T) {
	now := fixedClock(t)
	state := &RunState{}
	state.ensure()
	state.ActiveStartedAt = now.Format(time.RFC3339)

	// 跑 10 分钟。
	settleActive(state, now.Add(10*time.Minute))
	require.Equal(t, 600, state.ActiveSec)

	// 等 30 分钟：进入等待时结算，等待期间不增长。
	enterWait(state, now.Add(10*time.Minute))
	require.Equal(t, 600, state.ActiveSec)
	require.NotEmpty(t, state.WaitStartedAt)

	*now = now.Add(40 * time.Minute) // 等待已 30 分钟
	require.Equal(t, 10*time.Minute, activeElapsed(state, *now))

	// 恢复：从恢复那一刻续算。
	leaveWait(state, *now)
	settleActive(state, now.Add(5*time.Minute))
	require.Equal(t, 900, state.ActiveSec, "10 分钟 + 恢复后 5 分钟")
}

func TestRunElapsed_NotResetByResume(t *testing.T) {
	now := fixedClock(t)
	state := &RunState{}
	state.ensure()
	state.ActiveStartedAt = now.Format(time.RFC3339)

	// 跑 10 分钟后停下等待：已结算 600 秒，等待中不再增长。
	settleActive(state, now.Add(10*time.Minute))
	enterWait(state, now.Add(10*time.Minute))
	require.Equal(t, 10*time.Minute, runElapsed(state, true, now.Add(40*time.Minute)))

	// 点「继续」：超时上限那段清零（ActiveSec），总耗时不清零。
	state.ActiveSec = 0
	state.WaitStartedAt = ""
	state.ActiveStartedAt = now.Add(40 * time.Minute).Format(time.RFC3339)
	require.Equal(t, 10*time.Minute, runElapsed(state, true, now.Add(40*time.Minute)))
	require.Equal(t, 12*time.Minute, runElapsed(state, true, now.Add(42*time.Minute)))

	// 已结束（不再增长）：只算已结算的累计值。
	settleActive(state, now.Add(42*time.Minute))
	require.Equal(t, 12*time.Minute, runElapsed(state, false, now.Add(2*time.Hour)))
}

func TestRunTimedOut(t *testing.T) {
	now := fixedClock(t)
	restore := SetSettingsForTest(Settings{Concurrency: 1, RunTimeout: 2 * time.Hour})
	defer restore()

	state := &RunState{}
	state.ensure()
	state.ActiveStartedAt = now.Format(time.RFC3339)
	settleActive(state, *now)
	require.False(t, runTimedOut(state, *now, nil))

	// 等 5 小时也不超时。
	enterWait(state, *now)
	require.False(t, runTimedOut(state, now.Add(5*time.Hour), nil))

	// 恢复后累计满 2 小时 → 超时。
	leaveWait(state, now.Add(5*time.Hour))
	require.False(t, runTimedOut(state, now.Add(5*time.Hour+119*time.Minute), nil))
	require.True(t, runTimedOut(state, now.Add(5*time.Hour+120*time.Minute), nil))
}

func TestEngine_RunTimeoutFailsRun(t *testing.T) {
	useFixtureDB(t)
	now := fixedClock(t)
	restore := SetSettingsForTest(Settings{Concurrency: 1, RunTimeout: 90 * time.Minute})
	defer restore()

	g := lineGraph("a", "b", "c").normalized()
	run := &Run{ID: "r1", WorkflowID: "wf", Snapshot: g, Status: RunRunning, TotalNodes: 3}
	require.NoError(t, insertRun(run))
	run.State.ActiveSec = 90 * 60 // 已经用满
	run.State.ActiveStartedAt = now.Format(time.RFC3339)

	e := newFakeEngine(t, run, &fakeExec{results: map[string]nodeOutcome{}})
	res := e.drive(context.Background(), run)
	require.Equal(t, RunPaused, res.status)
	require.Equal(t, reasonRunTimeout, res.errMsg)
}

func TestEngine_RunTimeoutNotTriggeredBelowLimit(t *testing.T) {
	useFixtureDB(t)
	now := fixedClock(t)
	restore := SetSettingsForTest(Settings{Concurrency: 1, RunTimeout: 90 * time.Minute})
	defer restore()

	run := &Run{ID: "r1", WorkflowID: "wf", Snapshot: lineGraph("a", "b").normalized(), Status: RunRunning, TotalNodes: 2}
	require.NoError(t, insertRun(run))
	run.State.ActiveSec = 89 * 60
	run.State.ActiveStartedAt = now.Format(time.RFC3339)

	e := newFakeEngine(t, run, &fakeExec{results: map[string]nodeOutcome{}})
	res := e.drive(context.Background(), run)
	require.Equal(t, RunSucceeded, res.status)
}

// 用户主动点「继续」时累计计时清零：一次超时之后再点继续，要重新给满总时长上限。
// 不清零的话，继续后第一个节点一跑完就被超时按回暂停（「跑完一步又停」）。
func TestResumeRun_ResetsActiveClock(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	now := fixedClock(t)
	restore := SetSettingsForTest(Settings{Concurrency: 1, RunTimeout: 90 * time.Minute})
	defer restore()
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	run := &Run{
		ID: "r_resume_clock", WorkflowID: "wf", Snapshot: agentGraph("a", "b"), Status: RunPaused,
		ProjectID: projectID, SessionID: "sess_rc", TotalNodes: 2, Unattended: true,
	}
	run.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused, "b": NodePending}
	run.State.ActiveSec = 90 * 60 // 已经用满（上一次就是这样被超时暂停的）
	run.State.ActiveStartedAt = now.Format(time.RFC3339)
	run.State.ensure()
	require.NoError(t, insertRun(run))

	_, err = ResumeRun(run.ID)
	require.NoError(t, err)
	done := waitRunSettled(t, run.ID)
	require.Equal(t, RunSucceeded, done.Status, "继续后要把剩下的节点跑完，不该再被超时按回暂停")
	require.Equal(t, 0, done.State.ActiveSec, "继续时累计计时清零（之后这一小段不足 1 秒）")
}

func TestSettings_DefaultsAndConfig(t *testing.T) {
	// 空配置 → 默认 3 / 2h / 30min。
	restore := SetSettingsForTest(Settings{})
	settings() // no-op 读值
	restore()
	s := loadSettings()
	require.Equal(t, DefaultConcurrency, s.Concurrency)
	require.Equal(t, DefaultRunTimeout, s.RunTimeout)
	require.Equal(t, DefaultCronWaitTimeout, s.CronWaitTimeout)
}

func TestRunElapsed_NilStateIsZero(t *testing.T) {
	require.Equal(t, time.Duration(0), runElapsed(nil, true, time.Now()))
}
