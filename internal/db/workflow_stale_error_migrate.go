package db

import (
	"log/slog"

	"clawbench/internal/store"
)

// migWorkflowStaleRunError 是「清掉旧状态模型残留的运行/节点错误」的账本名。
const migWorkflowStaleRunError = "migWorkflowStaleRunError"

// MigrateWorkflowStaleRunErrors 清掉旧状态模型（有失败、有失败分支）写下的
// 残留错误文案。那些句子在新模型里已经不可能再产生（节点取消/没交接一律
// 落 paused），但一直挂在 workflow_runs.error 上——界面把 error 非空当成
// 「这条运行当前停着的原因」画成红色横幅，于是旧话压住了真正的暂停原因。
//
// 只认这几条旧文案，改完就没有可匹配的行（幂等）：
//   - 运行：「…失败且没有可走的失败分支…」→ 清空（运行已 paused，原因看节点）；
//   - 节点：「已取消; …没有命中任何出边」→ cancelled（当时就是被用户停掉的）；
//   - 节点：「这一步不在暂停状态，不能提交交接卡」→ 清空（旧代码把提交被拒
//     写进了原因列，那不是暂停原因）。
func MigrateWorkflowStaleRunErrors() bool {
	if _, err := store.WriteExec(
		`UPDATE workflow_runs SET error = '' WHERE error LIKE '%没有可走的失败分支%'`,
	); err != nil {
		slog.Error("workflow stale error: clear run failure text failed", "err", err)
		return false
	}
	if _, err := store.WriteExec(
		`UPDATE workflow_run_nodes SET error = 'cancelled' WHERE error LIKE '已取消; %没有命中任何出边%'`,
	); err != nil {
		slog.Error("workflow stale error: normalize node cancelled failed", "err", err)
		return false
	}
	if _, err := store.WriteExec(
		`UPDATE workflow_run_nodes SET error = '' WHERE error = '这一步不在暂停状态，不能提交交接卡'`,
	); err != nil {
		slog.Error("workflow stale error: clear node submit-rejected failed", "err", err)
		return false
	}
	return true
}
