package service

import (
	"clawbench/internal/model"
	"clawbench/internal/wfhistory"
)

// workflow_run_history_aliases.go 把「运行会话的跨会话聚合」接到独立包。
//
// 这组查询本身不碰会话运行时（不起回合、不管取消、不写 chat_history），按
// archguard 规则 5 它们搬去了 internal/wfhistory；这里留下 service 的入口名，
// 因为调用方（handler 的 /api/ai/chat、GetLiveRunStates）都是会话层的。
//
// 与 project_aliases.go 同一套做法：写成转发函数而不是 `var X = y.X` 的别名，
// 方向在调用点读得出来，也不是一个可被包内任何人重新赋值的绑定。

// IsWorkflowRunSessionWithHistory 报告这条会话是不是工作流**运行**会话（只有
// 它的历史是跨会话聚合出来的：一次节点执行 = 一条普通会话）。
func IsWorkflowRunSessionWithHistory(sessionID string) bool {
	return wfhistory.IsWorkflowRunSessionWithHistory(sessionID)
}

// GetWorkflowRunHistoryPaged 读一次运行的全部消息：运行会话 + 它的所有节点会话。
// 分页语义与 GetChatHistoryPaged 完全相同（limit=0 不限量；before_id 是游标）。
func GetWorkflowRunHistoryPaged(projectPath, sessionID string, limit int, beforeID int) ([]model.ChatMessage, int, error) {
	return wfhistory.GetWorkflowRunHistoryPaged(projectPath, sessionID, limit, beforeID)
}

// WorkflowRunAggregateSessionIDs 是聚合查询读的那批会话 id（运行会话 + 节点会话），
// 供调用方按会话补状态（卡片结算等）。
func WorkflowRunAggregateSessionIDs(runSessionID string) []string {
	return wfhistory.WorkflowRunAggregateSessionIDs(runSessionID)
}

// LastWorkflowNodeSession 返回一次运行最后一步的节点会话 id（没有返回 ""）。
// 定时任务续接用它决定新会话继承谁的专家/模型（见 ContinueFromExecution）。
func LastWorkflowNodeSession(runSessionID string) string {
	return wfhistory.LastNodeSession(runSessionID)
}

// WorkflowNodeTarget 是一条工作流节点会话所属的运行与那次节点执行。
type WorkflowNodeTarget = wfhistory.NodeTarget

// WorkflowNodeTargets 批量查节点会话的归属（运行会话、节点、那次执行）。
// 会话搜索命中节点会话时靠它把用户送到「那条运行 + 那个节点视图」。
func WorkflowNodeTargets(nodeSessionIDs []string) map[string]WorkflowNodeTarget {
	return wfhistory.NodeTargets(nodeSessionIDs)
}

// liveStreamSessionInClause / liveStreamSessionArgs 是订阅补发查询的会话清单：
// 普通会话就是它自己；工作流运行会话还要带上该运行下所有节点会话（流式行写在
// 节点会话里）。
func liveStreamSessionInClause(sessionID string) string {
	n := 1
	if wfhistory.IsWorkflowRunSessionWithHistory(sessionID) {
		n += len(wfhistory.NodeSessions(sessionID))
	}
	return sqlPlaceholders(n)
}

func liveStreamSessionArgs(sessionID string) []any {
	args := []any{sessionID}
	if wfhistory.IsWorkflowRunSessionWithHistory(sessionID) {
		for _, sid := range wfhistory.NodeSessions(sessionID) {
			args = append(args, sid)
		}
	}
	return args
}
