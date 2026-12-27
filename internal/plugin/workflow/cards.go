package workflow

import (
	"encoding/json"
	"log/slog"

	"clawbench/internal/model"
)

// cards.go 是节点停在等待态时的落点：把节点与运行置成「等你回答」、写记录
// 状态。确认卡（WorkflowConfirm）已删除——交接由 AI 写的 handoff 卡片完成
// （见 handoff.go），状态机在 service.go 的 AnswerQuestion / SubmitHandoff。

// enterAskCard 把节点停进「等回答」（规格 9.5）。
//
// 允许提问的节点可以连续多轮问答：每回答一次就续跑，直到模型不再提问。
// 不再限制最多一次或固定轮数——聊多久由用户和智能体自己决定。
func (e *engine) enterAskCard(run *Run, state *runState, n Node, row *RunNode, out nodeOutcome) runResult {
	state.AskCounts[n.ID]++
	state.NodeStatuses[n.ID] = NodeWaitingInput
	enterWait(state, clockNow())
	run.Status = RunWaitingInput
	if err := writeExec1(
		`UPDATE workflow_run_nodes SET status = 'waiting_input', message_id = ? WHERE id = ? AND exec_seq = ?`,
		out.MsgID, row.ID, row.ExecSeq,
	); err != nil {
		slog.Warn("workflow: mark node waiting_input failed", "node_row", row.ID, "err", err)
	}
	// 先把节点行写成 waiting_input 再广播（persistProgress 里会广播）：
	// 反过来的话前端收到事件立刻重拉，拿到的还是 running 的旧快照。
	e.persistProgress(run, state)
	return runResult{status: RunWaitingInput}
}

// enterHandoffWait 把节点停在交接卡上等用户点「提交到下一步」（规格 9.5）。
//
// 节点与运行都进 waiting_input（与「等你回答」同一个等待态）：用户可以接着
// 在会话里聊，AI 再出一张新交接卡时会被重新接手。
func (e *engine) enterHandoffWait(run *Run, state *runState, n Node, row *RunNode, out nodeOutcome) runResult {
	state.NodeStatuses[n.ID] = NodeWaitingInput
	enterWait(state, clockNow())
	run.Status = RunWaitingInput
	if err := writeExec1(
		`UPDATE workflow_run_nodes SET status = 'waiting_input', message_id = ? WHERE id = ? AND exec_seq = ?`,
		out.MsgID, row.ID, row.ExecSeq,
	); err != nil {
		slog.Warn("workflow: mark node waiting_input failed", "node_row", row.ID, "err", err)
	}
	e.persistProgress(run, state)
	return runResult{status: RunWaitingInput}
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
