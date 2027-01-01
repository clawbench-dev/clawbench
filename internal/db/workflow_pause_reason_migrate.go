package db

import (
	"log/slog"

	"clawbench/internal/store"
)

// migWorkflowPauseReason is the ledger name of the pause-reason code migration.
const migWorkflowPauseReason = "migWorkflowPauseReason"

// MigrateWorkflowPauseReasonCodes 把工作流节点 / 运行的暂停原因从中文句子
// 改成原因代码（界面按当前语言翻译，见 web/src/utils/workflowPauseReason.ts）。
//
// 老数据里的中文句子翻译不回去（也不该猜），能认出的只有「运行超时」「等待
// 超时，无人应答」「已取消」这几条固定文案；其余原样留着，界面认不出就照旧
// 显示原文。幂等：改过之后不再有可匹配的行。
func MigrateWorkflowPauseReasonCodes() bool {
	if _, err := store.WriteExec(
		`UPDATE workflow_run_nodes SET error = 'run_timeout' WHERE error = '运行超时'`,
	); err != nil {
		slog.Error("workflow pause reason: normalize node timeout failed", "err", err)
		return false
	}
	if _, err := store.WriteExec(
		`UPDATE workflow_run_nodes SET error = 'wait_timeout' WHERE error = '等待超时，无人应答'`,
	); err != nil {
		slog.Error("workflow pause reason: normalize node wait timeout failed", "err", err)
		return false
	}
	if _, err := store.WriteExec(
		`UPDATE workflow_run_nodes SET error = 'cancelled' WHERE error = '已取消'`,
	); err != nil {
		slog.Error("workflow pause reason: normalize node cancelled failed", "err", err)
		return false
	}
	if _, err := store.WriteExec(
		`UPDATE workflow_runs SET error = 'run_timeout' WHERE error = '运行超时'`,
	); err != nil {
		slog.Error("workflow pause reason: normalize run timeout failed", "err", err)
		return false
	}
	return true
}
