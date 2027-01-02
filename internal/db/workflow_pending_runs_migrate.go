package db

import (
	"log/slog"

	"clawbench/internal/store"
)

// migWorkflowPendingRuns 是「删掉停在待开始的手动运行」的账本名。
const migWorkflowPendingRuns = "migWorkflowPendingRuns"

// MigrateWorkflowPendingRuns 删掉停在 pending 的手动运行及其运行会话。
//
// pending 这个运行状态已经删掉了：初始输入改在点「运行」时的弹窗里填，
// 填好就带进创建请求里直接开跑，不再有「建出来先停着等填输入」的运行。
// 老库里残留的 pending 行没有跑过、没有消息，留着只会出现在运行列表里
// 显示成未知状态，直接清掉（连同那条空的运行会话）。
func MigrateWorkflowPendingRuns() bool {
	if _, err := store.WriteExec(
		`DELETE FROM chat_sessions
		  WHERE id IN (SELECT session_id FROM workflow_runs WHERE status = 'pending' AND session_id != '')`,
	); err != nil {
		slog.Error("workflow pending runs migration: delete sessions failed", "err", err)
		return false
	}
	if _, err := store.WriteExec(`DELETE FROM workflow_runs WHERE status = 'pending'`); err != nil {
		slog.Error("workflow pending runs migration: delete runs failed", "err", err)
		return false
	}
	return true
}
