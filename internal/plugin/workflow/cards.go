package workflow

import (
	"encoding/json"
	"fmt"
	"log/slog"

	"clawbench/internal/model"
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
	// 路由值必须随确认点一起落库：产出正文里的路由块已被删掉，人工放行后
	// 只能靠这里存下来的值判定条件出边。
	if len(out.Routes) > 0 {
		state.ensure()
		state.Routes[n.ID] = append([]string(nil), out.Routes...)
	} else {
		delete(state.Routes, n.ID)
	}
	enterWait(state, clockNow())
	run.Status = RunWaitingApproval
	e.persistProgress(run, state)
	e.writeConfirmCard(run, n, row.ID, out.Output)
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
// 允许提问的节点可以连续多轮问答：每回答一次就续跑，直到模型不再提问。
// 不再限制最多一次或固定轮数——聊多久由用户和智能体自己决定。
func (e *engine) enterAskCard(run *Run, state *runState, n Node, row *RunNode, out nodeOutcome) runResult {
	state.AskCounts[n.ID]++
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
// 卡片上「打回」是当场选目标的：RejectTargets 列出这个节点的全部上游专家
// 步骤（id + 名字），用户点打回时从里面挑一个。图里不再有打回目标配置项。
func (e *engine) writeConfirmCard(run *Run, n Node, execID, output string) {
	title := fmt.Sprintf("「%s」完成，等你确认", n.Name)
	input := confirmCardInput{
		RunID:         run.ID,
		NodeID:        n.ID,
		ExecID:        execID,
		Title:         title,
		Preview:       clipText(output, cardPreviewChars),
		RejectTargets: upstreamAgents(run.Snapshot, n.ID),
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
	updateMessageContent: defaultUpdateMessageContent,
}

// defaultUpdateMessageContent 直接写 chat_history 行（与 service.UpdateMessageContent
// 同一条 SQL；本包不引 service，写走自己的 store 接缝）。
func defaultUpdateMessageContent(messageID int, content string) error {
	_, err := writeExec(`UPDATE chat_history SET content = ? WHERE id = ?`, content, messageID)
	return err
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
func writeConfirmResult(run *Run, nodeID, action, comment, rejectTo string) {
	msgID, idx, content, ok := findConfirmMessage(run.SessionID, nodeID)
	if !ok {
		slog.Warn("workflow: confirm card not found", "run", run.ID, "node", nodeID)
		return
	}
	blocks, okb := parseContentBlocks(content)
	if !okb || idx >= len(blocks) {
		return
	}
	payload, err := json.Marshal(confirmResultPayload{Action: action, Comment: comment, RejectTo: rejectTo})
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

// confirmResultPayload 是写回卡片 output 的形状：approve/abort 不带 rejectTo。
type confirmResultPayload struct {
	Action   string `json:"action"`
	Comment  string `json:"comment"`
	RejectTo string `json:"rejectTo,omitempty"`
}

// upstreamAgents 返回一个节点的全部上游专家步骤（打回可选的候选，按图里的
// 节点顺序）。打回只能退回上游的节点重做。
func upstreamAgents(g Graph, nodeID string) []confirmTarget {
	idx := newNodeIndex(g)
	anc := idx.ancestors[nodeID]
	var out []confirmTarget
	for _, id := range idx.nodeID {
		if id == nodeID || !anc[id] {
			continue
		}
		n := idx.byID[id]
		if n.Type != NodeTypeAgent {
			continue
		}
		out = append(out, confirmTarget{ID: id, Name: nodeByName(g, id)})
	}
	return out
}

// writeExec1 是 store.WriteExec 的薄包装（cards.go 里只写一行）。
func writeExec1(q string, args ...any) error {
	_, err := writeExec(q, args...)
	return err
}
