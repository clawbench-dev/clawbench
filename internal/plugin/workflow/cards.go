package workflow

import (
	"encoding/json"
	"fmt"
	"log/slog"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"
)

// cards.go 是确认点 / 提问卡片的落点：把节点停在等待态、写卡片消息、登记
// 记录状态。状态机放行 / 打回在 service.go 的 ConfirmNode / AnswerQuestion。

// cardPreviewChars 是确认卡预览的字数上限。
const cardPreviewChars = 800

// enterConfirm 把节点停进确认点（规格 9.5）。
//
// 节点与运行都进 waiting_approval，出边判定推迟到人工放行之后。
func (e *engine) enterConfirm(run *Run, state *runState, n Node, row *RunNode, out nodeOutcome) runResult {
	state.NodeStatuses[n.ID] = NodeWaitingApproval
	enterWait(state, clockNow())
	run.Status = RunWaitingApproval
	e.persistProgress(run, state)
	// 返工预算已经用完：这张卡不再是「通过 / 打回」，而是「放行还是中止」
	// （规格 8.5.5）。以前这里恒写 "confirm"，预算用尽后仍出普通确认卡，
	// 用户只能一直打回到硬上限才失败，永远见不到预算卡。
	kind := "confirm"
	if budgetExhausted(run, n.ID) {
		kind = "budget"
	}
	e.writeConfirmCard(run, n, out.Output, kind, routeTargetName(run.Snapshot, n.ID))
	if err := writeExec1(
		`UPDATE workflow_run_nodes SET status = 'waiting_approval' WHERE id = ? AND exec_seq = ?`,
		row.ID, row.ExecSeq,
	); err != nil {
		slog.Warn("workflow: mark node waiting_approval failed", "node_row", row.ID, "err", err)
	}
	return runResult{status: RunWaitingApproval}
}

// enterAskCard 把节点停进「等回答」（规格 9.5）。
//
// 普通节点最多问一次：回答后必须完成。第二次提问按失败处理，而不是再停一次
// ——内置智能体没有外部会话，连续追问要在提示词里不断累加，而且定时运行会
// 一直卡到等待超时。入口澄清节点例外（9.5.1）：它最多问 5 轮。
func (e *engine) enterAskCard(run *Run, state *runState, n Node, row *RunNode, out nodeOutcome) runResult {
	state.AskCounts[n.ID]++
	// 入口澄清就是靠多轮对话干活的，轮次上限由 finishNode 判定；普通节点仍
	// 然只允许问一次。
	if state.AskCounts[n.ID] > 1 && !n.Clarify {
		msg := fmt.Sprintf("「%s」回答后仍继续提问，已失败", n.Name)
		state.NodeStatuses[n.ID] = NodeFailed
		e.countNode(state, n.ID)
		e.persistProgress(run, state)
		if err := writeExec1(
			`UPDATE workflow_run_nodes SET status = 'failed', error = ? WHERE id = ? AND exec_seq = ?`,
			msg, row.ID, row.ExecSeq,
		); err != nil {
			slog.Warn("workflow: mark repeated-ask node failed", "node_row", row.ID, "err", err)
		}
		return runResult{status: RunFailed, errMsg: msg}
	}
	state.NodeStatuses[n.ID] = NodeWaitingInput
	enterWait(state, clockNow())
	run.Status = RunWaitingInput
	e.persistProgress(run, state)
	if err := writeExec1(
		`UPDATE workflow_run_nodes SET status = 'waiting_input', message_id = ? WHERE id = ? AND exec_seq = ?`,
		out.MsgID, row.ID, row.ExecSeq,
	); err != nil {
		slog.Warn("workflow: mark node waiting_input failed", "node_row", row.ID, "err", err)
	}
	return runResult{status: RunWaitingInput}
}

// writeConfirmCard 写一张 WorkflowConfirm 卡片消息。
//
// kind=budget 是「返工次数已用完」的第二张卡，语义变成人工放行一次。
func (e *engine) writeConfirmCard(run *Run, n Node, output, kind, targetName string) {
	title := fmt.Sprintf("「%s」完成，等你确认", n.Name)
	if kind == "budget" {
		title = fmt.Sprintf("「%s」的返工次数已用完，放行还是中止？", n.Name)
	}
	input := confirmCardInput{
		RunID:    run.ID,
		NodeID:   n.ID,
		Title:    title,
		Preview:  clipText(output, cardPreviewChars),
		RejectTo: targetName,
		Kind:     kind,
	}
	in, err := json.Marshal(input)
	if err != nil {
		slog.Warn("workflow: marshal confirm card failed", "node", n.ID, "err", err)
		return
	}
	var fields map[string]any
	if err := json.Unmarshal(in, &fields); err != nil {
		slog.Warn("workflow: decode confirm card input failed", "node", n.ID, "err", err)
		return
	}
	block := model.ContentBlock{
		Type:   "tool_use",
		Name:   confirmToolName,
		ID:     "wfconfirm_" + n.ID,
		Input:  fields,
		Output: "",
		Done:   false,
	}
	if _, err := writeCardMessage(e.projectPath, run.SessionID, block); err != nil {
		slog.Warn("workflow: write confirm card failed", "run", run.ID, "err", err)
	}
}

// findConfirmMessage 找运行会话里最新一条含 WorkflowConfirm 且 input.nodeId 匹配的
// assistant 消息 id 与块下标。
func findConfirmMessage(sessionID, nodeID string) (msgID int64, blockIdx int, content string, ok bool) {
	return cardHooks.findCardMessage(sessionID, nodeID)
}

// 读消息走接缝：生产用 service 的查询，测试可以直接查 chat_history。
var cardHooks = struct {
	findCardMessage      func(sessionID, nodeID string) (int64, int, string, bool)
	updateMessageContent func(messageID int, content string) error
}{
	findCardMessage:      defaultFindCardMessage,
	updateMessageContent: service.UpdateMessageContent,
}

func defaultFindCardMessage(sessionID, nodeID string) (int64, int, string, bool) {
	msgs, err := store.GetMessagesBySessionIDRaw(sessionID)
	if err != nil {
		slog.Warn("workflow: load run messages failed", "session", sessionID, "err", err)
		return 0, 0, "", false
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role != "assistant" {
			continue
		}
		if idx, ok := findCardInContent(m.Content, nodeID); ok {
			return m.ID, idx, m.Content, true
		}
	}
	return 0, 0, "", false
}

// findCardInContent 在一条消息的块里找 WorkflowConfirm 且 nodeId 匹配的那一块。
func findCardInContent(content, nodeID string) (blockIdx int, ok bool) {
	blocks, okb := parseContentBlocks(content)
	if !okb {
		return 0, false
	}
	for j, b := range blocks {
		if b.Name != confirmToolName {
			continue
		}
		if b.Input == nil || b.Input["nodeId"] != nodeID {
			continue
		}
		return j, true
	}
	return 0, false
}

// writeConfirmResult 把确认结果写回那张卡片（output + done），落库。
func writeConfirmResult(run *Run, nodeID, action, comment string) {
	msgID, idx, content, ok := findConfirmMessage(run.SessionID, nodeID)
	if !ok {
		slog.Warn("workflow: confirm card not found", "run", run.ID, "node", nodeID)
		return
	}
	blocks, okb := parseContentBlocks(content)
	if !okb || idx >= len(blocks) {
		return
	}
	payload, err := json.Marshal(map[string]string{"action": action, "comment": comment})
	if err != nil {
		return
	}
	blocks[idx].Output = string(payload)
	blocks[idx].Done = true
	blocks[idx].Status = "success"
	newContent, err := marshalBlocks(blocks, content)
	if err != nil {
		slog.Warn("workflow: marshal confirm result failed", "err", err)
		return
	}
	if err := cardHooks.updateMessageContent(int(msgID), newContent); err != nil {
		slog.Warn("workflow: update confirm card failed", "msg", msgID, "err", err)
	}
}

// routeTargetName 返回确认卡的打回目标名（没有目标返回空）。
func routeTargetName(g Graph, nodeID string) string {
	n := nodeByID(g, nodeID)
	if n == nil || n.Confirm.RejectTo == "" {
		return ""
	}
	if t := nodeByID(g, n.Confirm.RejectTo); t != nil {
		return t.Name
	}
	return n.Confirm.RejectTo
}

// writeExec1 是 store.WriteExec 的薄包装（cards.go 里只写一行）。
func writeExec1(q string, args ...any) error {
	_, err := writeExec(q, args...)
	return err
}
