package workflow

import (
	"database/sql"
	"errors"
	"log/slog"
	"sync/atomic"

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
//
// 前提：广播必须在写入**已提交之后**调用，不得包在事务里。当前 store 的写都是
// 各自独立的 autocommit，写完立刻读池能读到；以后若把写包进 WriteBegin，广播
// 会先于提交发出、前端重拉拿到旧值。

// WorkflowRunUpdateEvent 是事件的 wire 名。前端按字面量匹配
// （web/src/components/workflow/runUpdates.ts），改名要两边一起改。
const WorkflowRunUpdateEvent = "workflow_run_update"

// WorkflowRunUpdateData 是 `workflow_run_update` 事件的载荷。
//
// 它是提示不是快照：status 取的是广播那一刻回查到的值（并发写时可能比触发
// 这次广播的写入更新）。前端只用 run_id / session_id 判断「是不是我看的
// 这条」，拿到后重新拉详情，不要拿这里的 status 当最终状态渲染。
type WorkflowRunUpdateData struct {
	RunID      string `json:"run_id"`
	WorkflowID string `json:"workflow_id"`
	SessionID  string `json:"session_id"`
	Status     string `json:"status"`
}

// runUpdateSink 是测试接缝：非 nil 时取代真正的 WS 广播（断言发出去的帧长
// 什么样）。用原子指针：广播发生在引擎协程里，测试写普通变量对它不可见
// （与 internal/service/data_changed.go 同一做法）。
var runUpdateSink atomic.Pointer[func(ws.ServerMessage)]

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
		// 行不存在（测试/异常路径）静默跳过；真正的查询失败才记一笔。
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("workflow: read run for broadcast failed", "run", runID, "err", err)
		}
		return
	}
	msg := ws.ServerMessage{
		Type:  ws.MessageTypeEvent,
		Event: WorkflowRunUpdateEvent,
		Data:  runUpdatePayload(runID, workflowID, sessionID, status),
	}
	if sink := runUpdateSink.Load(); sink != nil {
		(*sink)(msg)
		return
	}
	mgr := ws.GetManager()
	if mgr == nil {
		return
	}
	mgr.BroadcastEphemeral(msg)
}
