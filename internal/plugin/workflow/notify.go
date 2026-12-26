package workflow

import (
	"log/slog"

	"clawbench/internal/ws"
)

// notify.go 把运行/节点状态的变化推给前端（WebSocket）。
//
// 以前前端靠每 3 秒轮询一次详情来跟进「哪个节点在跑、哪个停下来等人」。
// 现在服务端在运行行 / 节点行落库后广播一条轻量提示 `workflow_run_update`，
// 前端收到后重拉自己关心的运行（会话列表、运行面板、只读快照页共用这个事件）。
//
// 走 BroadcastEphemeral（临时提示）：不落库、不进断线重放缓冲、不弹通知——
// 断线期间漏了不要紧，前端在重连（clawbench-reconnect）后会补拉一次。

// WorkflowRunUpdateEvent 是事件的 wire 名。前端按字面量匹配
// （web/src/components/workflow/runUpdates.ts），改名要两边一起改。
const WorkflowRunUpdateEvent = "workflow_run_update"

// WorkflowRunUpdateData 是 `workflow_run_update` 事件的载荷。
type WorkflowRunUpdateData struct {
	RunID      string `json:"run_id"`
	WorkflowID string `json:"workflow_id"`
	SessionID  string `json:"session_id"`
	Status     string `json:"status"`
}

// runUpdateBroadcaster 是广播接缝（测试替换，断言「落库后会广播」）。
// 本包的用例不许 t.Parallel()：这个接缝是包级变量，并行用例会互相串。
var runUpdateBroadcaster = broadcastRunUpdate

// runUpdatePayload 组装载荷（纯函数，单测直接断言 JSON 字段名）。
func runUpdatePayload(runID, workflowID, sessionID, status string) *WorkflowRunUpdateData {
	return &WorkflowRunUpdateData{
		RunID:      runID,
		WorkflowID: workflowID,
		SessionID:  sessionID,
		Status:     status,
	}
}

// broadcastRunUpdate 广播一条 workflow_run_update。
//
// 只查四个字段，不走 getRun —— getRun 会把整张快照图和账本 JSON 解析一遍，
// 而状态跃迁一次会连续触发好几次广播，那个开销不值得。
func broadcastRunUpdate(runID string) {
	if !dbReady() || runID == "" {
		return
	}
	var workflowID, sessionID, status string
	err := readDB().QueryRow(
		`SELECT workflow_id, session_id, status FROM workflow_runs WHERE id = ?`, runID,
	).Scan(&workflowID, &sessionID, &status)
	if err != nil {
		slog.Warn("workflow: read run for broadcast failed", "run", runID, "err", err)
		return
	}
	mgr := ws.GetManager()
	if mgr == nil {
		return
	}
	mgr.BroadcastEphemeral(ws.ServerMessage{
		Type:  ws.MessageTypeEvent,
		Event: WorkflowRunUpdateEvent,
		Data:  runUpdatePayload(runID, workflowID, sessionID, status),
	})
}
