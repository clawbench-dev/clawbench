package workflow

import (
	"log/slog"
	"sync"
	"time"
)

// wait_timeout.go 是定时触发的「等待提问/确认」超时（规格 9.5）。
//
// 定时运行没人盯着：到点后停在等待态最多 CronWaitTimeout，超时按「无人应答」
// 处理——运行失败并写一条说明，执行记录同步落 failed。人工触发的运行不设上限。

// waitTimers 持有每个运行的等待超时定时器（一个运行最多一个）。
var waitTimers = struct {
	sync.Mutex
	m map[string]*time.Timer
}{m: map[string]*time.Timer{}}

// settleTaskHook 是「定时运行结束 → 回写执行记录」的接缝（测试替换）。
var settleTaskHook = notifyTaskSettled

// scheduleWaitTimeout 给定时运行的等待态挂一个超时；人工运行直接返回。
// 再次进入等待会替换旧定时器；运行离开等待态时由 stopWaitTimeout 取消。
func scheduleWaitTimeout(run *Run) {
	if run == nil || run.Trigger != TriggerCron {
		return
	}
	timeout := settings().CronWaitTimeout
	if timeout <= 0 {
		return
	}
	waitTimers.Lock()
	if old := waitTimers.m[run.ID]; old != nil {
		old.Stop()
	}
	waitTimers.m[run.ID] = time.AfterFunc(timeout, func() { onWaitTimeout(run.ID) })
	waitTimers.Unlock()
}

// stopWaitTimeout 取消运行的等待超时（运行恢复或结束时调用）。
func stopWaitTimeout(runID string) {
	waitTimers.Lock()
	if t := waitTimers.m[runID]; t != nil {
		t.Stop()
		delete(waitTimers.m, runID)
	}
	waitTimers.Unlock()
}

// onWaitTimeout 在定时运行的暂停超时后把它落成「已取消 · 无人应答」。
//
// 只处理仍在暂停态的运行：期间用户继续了或中止了，状态已经变了，什么都不做。
func onWaitTimeout(runID string) {
	stopWaitTimeout(runID)
	run, err := getRun(runID)
	if err != nil || run == nil {
		return
	}
	if run.Status != RunPaused {
		return
	}
	msg := "定时运行等待超时（无人应答），已停止"
	status := RunCancelled
	fin := now()
	// 账本里还停在 running / paused 的节点要一起收尾（已暂停不是终态，留着它
	// 这条运行永远不是终态）。
	errCode := reasonWaitTimeout
	ok, err := setRunStatusIf(runID, []RunStatus{RunPaused}, status,
		runUpdate{Error: &errCode, FinishedAt: &fin, State: stateWithOpenNodesPaused(&run.State)})
	if err != nil {
		slog.Warn("workflow: wait timeout settle failed", "run", runID, "err", err)
		return
	}
	if !ok {
		// 期间状态已经变了（用户继续了 / 被取消了）：不做收尾。
		return
	}
	markRunningNodesPaused(runID, reasonWaitTimeout)
	emitSystem(runProjectPath(run), run.SessionID, msg)
	emitRunDone(run.SessionID)
	run.Status = status
	run.Error = errCode
	settleTaskHook(run, runResult{status: status, errMsg: errCode})
	slog.Info("workflow: scheduled run timed out while waiting", "run", runID)
}
