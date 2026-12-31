package workflow

import (
	"encoding/json"
	"log/slog"

	"clawbench/internal/model"
)

// cards.go 是节点停在「已暂停」时的落点：把节点与运行置成 paused、写原因。
// 确认卡（WorkflowConfirm）已删除——交接由 AI 写的 handoff 卡片完成
// （见 handoff.go），状态机在 service.go 的 AnswerQuestion / SubmitHandoff。

// enterPaused 把节点停进「已暂停」（原因写 error 列），并让运行进入暂停态。
//
// 一个落点覆盖所有「没交出交接卡」的情况：模型提问（等你回答）、交接卡写好后
// 等用户点「提交到下一步」（等你确认交接）、交互式下没写交接卡、卡写坏、走向
// 没命中任何连线。原因决定界面显示什么、点「继续」时引擎发哪句话。
func (e *engine) enterPaused(run *Run, state *runState, n Node, row *RunNode, reason string) runResult {
	state.NodeStatuses[n.ID] = NodePaused
	enterWait(state, clockNow())
	run.Status = RunPaused
	if row != nil {
		if err := writeExec1(
			`UPDATE workflow_run_nodes SET status = 'paused', error = ? WHERE id = ? AND exec_seq = ?`,
			reason, row.ID, row.ExecSeq,
		); err != nil {
			slog.Warn("workflow: mark node paused failed", "node_row", row.ID, "err", err)
		}
	}
	// 先把节点行写成 paused 再广播（persistProgress 里会广播）：反过来的话前端
	// 收到事件立刻重拉，拿到的还是 running 的旧快照。
	e.persistProgress(run, state)
	return runResult{status: RunPaused, waitReason: WaitReasonNode, errMsg: reason}
}

// writeExec1 是 store.WriteExec 的薄包装（cards.go 里只写一行）。
func writeExec1(q string, args ...any) error {
	_, err := writeExec(q, args...)
	return err
}

// marshalBlocks 把改过的块写回信封形状（保留 metadata 等其它字段）。
// original 不是信封（空串等）时写成只含 blocks 的信封。
func marshalBlocks(blocks []model.ContentBlock, original string) (string, error) {
	newBlocks, err := json.Marshal(blocks)
	if err != nil {
		return "", err
	}
	var top map[string]json.RawMessage
	if uerr := json.Unmarshal([]byte(original), &top); uerr != nil || top == nil {
		top = map[string]json.RawMessage{}
	}
	top["blocks"] = newBlocks
	out, err := json.Marshal(top)
	if err != nil {
		return "", err
	}
	return string(out), nil
}
