package confirm

import (
	"fmt"
	"net/http"

	"clawbench/internal/middleware"
)

// 这次 MCP 调用属于哪个会话。
//
// 需确认卡要弹在它所属的那个会话里，所以卡片之前必须先回答这个问题。三条来源
// 按可靠性排序（与“会话归属”一节一致）：
//
//  1. 请求头 X-ClawBench-Session-ID（只在令牌校验通过后认）：内置专家从工具
//     参数带（clawbench_session_id），外部 CLI 从内置服务的启动参数 --session-id
//     带；
//  2. 这个请求声称的专家当前正在跑的会话恰好只有一个 → 归给它；
//  3. 整个主进程当前正在跑的会话恰好只有一个 → 归给它（外部 CLI 没带会话参数
//     时，通常就是这个情形）；
//  4. 其余一律归不到：拒绝并把原因告诉模型，绝不猜（猜错就把卡弹进别人的会话）。
var (
	// sessionExists 由 main 注入：这个会话 ID 是否存在（含归档，只要还认得出来）。
	sessionExists = func(string) bool { return false }
	// runningSessions 由 main 注入：当前正在跑回合的会话；agentID 为空表示不限。
	runningSessions = func(string) []string { return nil }
	// sessionUnattended 由 main 注入：这个会话此刻是不是无人值守在跑（定时任务、
	// 工作流无人值守运行、单聊/群聊的无人值守开关）。无人值守时没人能点确认卡，
	// 需确认的 MCP 动作一律直接拒绝，不弹卡也不等 2 分钟。
	sessionUnattended = func(string) bool { return false }
)

// SetSessionUnattendedLookup 注入「这个会话此刻是否无人值守」的查询。
func SetSessionUnattendedLookup(fn func(sessionID string) bool) {
	if fn != nil {
		sessionUnattended = fn
	}
}

// SessionUnattended reports whether the session is running unattended right now
// (the injected lookup). Other MCP paths that would pop a card nobody can
// answer (secret_request) consult this too, so both gates agree.
func SessionUnattended(sessionID string) bool {
	return sessionID != "" && sessionUnattended(sessionID)
}

// SetSessionExists 注入「会话是否存在」的查询。
func SetSessionExists(fn func(sessionID string) bool) {
	if fn != nil {
		sessionExists = fn
	}
}

// SetRunningSessionsLookup 注入「正在跑的会话」查询。agentID 为空表示不限。
func SetRunningSessionsLookup(fn func(agentID string) []string) {
	if fn != nil {
		runningSessions = fn
	}
}

// ResolveSession 决定这次 MCP 调用属于哪个会话。第二个返回值是给人看的原因
// （日志里说明凭什么归到的，或为什么归不到）。
//
// 导出的原因：拿不到会话的 MCP 路径不止需确认这一处——凭证请求
// （internal/handler/secret_actions.go）同样要把卡片放进「它所属的会话」，
// 两条路必须用同一套归因规则，否则同一张卡在两次调用里会落到不同会话。
func ResolveSession(r *http.Request) (string, string) {
	if sid, ok := middleware.MCPSessionID(r); ok && sessionExists(sid) {
		return sid, "header"
	}
	agentID, _ := middleware.MCPAgentID(r)
	if ids := runningSessions(agentID); len(ids) == 1 {
		return ids[0], fmt.Sprintf("only running session for agent %q", agentID)
	}
	if agentID == "" {
		if ids := runningSessions(""); len(ids) == 1 {
			return ids[0], "only running session"
		}
	}
	return "", fmt.Sprintf("no session header and %d running sessions (agent %q)",
		len(runningSessions(agentID)), agentID)
}
