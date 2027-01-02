package workflow

import (
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"clawbench/internal/service"
)

// restart_resume.go 是「工作流运行被服务重启打断后自动续跑」的启动 worker。
//
// 与单聊/群聊的 service/restart_resume.go 和定时任务的
// service/task_restart_resume.go 同一套路，但触发信号用运行自己的暂停类型
// 表达，不另设一列：
//   - 运行被服务重启打断时，收尾写的是 status=paused + wait_reason=restart
//     （节点原因也是 restart）。优雅关闭时由 executeRun 读 IsShuttingDown 写，
//     硬杀留下的 running 行由启动时的 markRunningRunsPaused 补写。手动暂停
//     （manual）、等用户处理（node）、取消（cancelled）都不是 restart；
//   - 受 chat.auto_continue_enabled 开关管（与单聊、定时任务同一个 opt-in：
//     自动续跑会不经用户同意花 token）；
//   - 在主监听端口绑定之后延迟几秒再起，给客户端重连订阅的时间（与
//     service.defaultRestartResumeDelay 同一个值、同一个理由）。
//
// 续跑本身复用现成的 ResumeRun：被打断的节点发续跑短提示词（任务书已经在
// 模型上下文里），已成功 / 已跳过的节点复用产出。

// defaultRestartResumeDelay 与 service 里的同名延迟一致：等客户端重连订阅，
// 恢复轮次一开始的流式输出才有人看得到。
const defaultRestartResumeDelay = 5 * time.Second

// StartRestartResume 在服务启动时调用一次：挑出被重启打断的运行并自动续跑。
// 返回它挑中的运行 id（开关关着或没东西可续时为 nil）——返回值让测试能断言
// 闸门而不必和 goroutine 赛跑。
func StartRestartResume() []string {
	return startRestartResume(defaultRestartResumeDelay, ResumeRun)
}

// startRestartResume 是可注入延迟与续跑函数的版本（测试用）。
func startRestartResume(delay time.Duration, resume func(string) (*Run, error)) []string {
	ids := restartInterruptedRunIDs()
	if len(ids) == 0 {
		return nil
	}
	if !service.AutoContinueEnabled() {
		slog.Info("workflow restart resume: skipped, auto-continue is disabled",
			slog.Int("runs", len(ids)))
		return nil
	}
	slog.Info("workflow restart resume: resuming interrupted runs",
		slog.Int("count", len(ids)),
		slog.Duration("delay", delay))
	go func() {
		time.Sleep(delay)
		for _, id := range ids {
			// 每个运行前都检查：关闭流程若在循环中开始，剩下的不能再起（与
			// service.StartRestartResume 同一个理由）。
			if service.IsShuttingDown() {
				slog.Info("workflow restart resume: aborted, server is shutting down",
					slog.String("run", id))
				return
			}
			resumeRunSafely(id, resume)
		}
	}()
	return ids
}

// restartInterruptedRunIDs 返回「被服务重启打断」的运行 id：暂停着且
// wait_reason = restart。已成功的、用户取消的（cancelled）、手动暂停（manual）、
// 等你处理（node）都不在内——取消是用户的明确决定，自动拉起来违背它。
func restartInterruptedRunIDs() []string {
	rows, err := readDB().Query(
		`SELECT id FROM workflow_runs WHERE status = 'paused' AND wait_reason = ? ORDER BY started_at, id`,
		WaitReasonRestart,
	)
	if err != nil {
		slog.Warn("workflow restart resume: could not scan interrupted runs", "err", err)
		return nil
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			continue
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		slog.Warn("workflow restart resume: scan was partial", "err", err)
	}
	return ids
}

// resumeRunSafely 给单个运行的续跑套一层 panic barrier：这条链路跑在裸
// goroutine 里，未捕获的 panic 会带走整个进程，也会让后面的运行全都不续。
func resumeRunSafely(runID string, resume func(string) (*Run, error)) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("workflow restart resume: panic while resuming run",
				slog.String("run", runID),
				slog.Any("panic", r),
				slog.String("stack", string(debug.Stack())))
		}
	}()
	// 定时触发的工作流运行，它的 task_executions 行在重启时已经被结算成
	// failed（优雅关闭时 CancelRun → SettleWorkflowTaskRun 写 failed，硬杀
	// 留下的 running 行被启动时的 cleanZombieExecutions 扫成 failed）。这里
	// 把它放回 running，续跑跑完的 SettleWorkflowTaskRun 才能正常落定结果、
	// 发通知——它只改还处于 running 的行。
	reopenTaskExecution(runID)
	if _, err := resume(runID); err != nil {
		slog.Warn("workflow restart resume: run not resumed",
			slog.String("run", runID),
			slog.String("err", err.Error()))
	}
}

// reopenTaskExecution 把这条运行关联的任务执行记录放回 running（非定时运行
// 没有这一行，更新 0 行、无副作用）。顺带清掉 task_executions 上的
// restart_interrupted 章：那条续跑链路（service.StartTaskRestartResume）不认
// 工作流任务，留着只会多打一条「agent not available」的误导日志。
func reopenTaskExecution(runID string) {
	if !dbReady() || runID == "" {
		return
	}
	if _, err := writeExec(
		`UPDATE task_executions SET status = 'running', restart_interrupted = 0
		  WHERE workflow_run_id = ? AND status IN ('failed', 'cancelled', 'running')`, runID,
	); err != nil {
		// 没有 task_executions 表（最小测试库）就当没有这一行，不刷警告。
		if !strings.Contains(err.Error(), "no such table") {
			slog.Warn("workflow restart resume: reopen task execution failed", "run", runID, "err", err)
		}
	}
}
