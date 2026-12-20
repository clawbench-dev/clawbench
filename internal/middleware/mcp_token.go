package middleware

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
)

// MCPTokenHeader 是 MCP 子进程回调主进程时携带的令牌头。
const MCPTokenHeader = "X-ClawBench-MCP-Token" //nolint:gosec // 这是请求头名，不是凭证

// AgentIDHeader 是 MCP 子进程回调主进程时声称的「我是哪个智能体」。
//
// 值与内置服务启动命令里的 --agent-id 同源。它**只在令牌校验通过时才算数**
// （见 MCPAgentID）：单独认这个头等于让浏览器也能冒充任意智能体。
const AgentIDHeader = "X-ClawBench-Agent-ID"

// SessionIDHeader 是 MCP 子进程回调主进程时声称的「哪个会话在调用」。
//
// 需确认卡（internal/confirm）靠它把卡片放进正确的会话：外部 CLI 从内置服务
// 的启动参数（--session-id）拿到，内置智能体从工具参数（clawbench_session_id）
// 拿到。与 AgentIDHeader 同一信任级别——只在令牌校验通过时才算数。
const SessionIDHeader = "X-ClawBench-Session-ID"

// mcpToken 是当前生效的 MCP 令牌，由主进程启动时通过 SetMCPToken 写入。
//
// 用包级变量而不是注入到每个 handler：令牌只有一个来源（启动时写的令牌文件），
// 中间件在请求到达时现读即可，不需要把整个依赖链改一遍。
var mcpToken string

// SetMCPToken 设置当前 MCP 令牌。传空串表示不启用（无令牌时一律拒绝）。
func SetMCPToken(token string) {
	mcpToken = token
}

// MCPAuth 是三值判断的结果：一封请求到底是不是 MCP 子进程发起的。
//
// 区分「根本没带令牌」和「带了但不对」是安全上的关键：前者是普通浏览器，
// 后者是冒充/伪造。确认闸（internal/confirm）只对 Valid 拦危险动作，
// 对 Invalid **直接拒绝**，绝不能当成浏览器放行。
type MCPAuth int

const (
	// MCPAuthNone：没带 X-ClawBench-MCP-Token，按普通浏览器请求处理。
	MCPAuthNone MCPAuth = iota
	// MCPAuthValid：带了令牌且本机、Origin、令牌值全部校验通过。
	MCPAuthValid
	// MCPAuthAttemptedInvalid：带了令牌头，但校验不通过（值错、非本机、Origin 不对）。
	// 或者是「令牌根本没配置」（主进程写令牌失败），此时任何令牌都无从校验。
	MCPAuthAttemptedInvalid
)

// IsMCPTokenRequest 判断请求是否是合法的 MCP 子进程回调。
//
// 三条必须同时成立：
//   - 来自本机（127.0.0.1 / ::1）；
//   - 请求头里的令牌与当前令牌常量时间相等；
//   - 不是浏览器发起的（Origin 为空或是本机地址）。
//
// 第三条挡的是「网页跨站调用本机端口」：浏览器会带上 Origin，
// 而 MCP 子进程用 http 客户端发请求根本不带 Origin。
// 只卡令牌不卡 Origin 的话，恶意网页读不到响应，但 GET 类副作用请求照样能打出去。
func IsMCPTokenRequest(r *http.Request) bool {
	return ClassifyMCPToken(r) == MCPAuthValid
}

// ClassifyMCPToken 是三值版本，供确认闸区分「浏览器」与「冒充者」。
//
//   - 没带令牌头 → MCPAuthNone（真浏览器，放行）；
//   - 带了且全部规则成立 → MCPAuthValid（要确认）；
//   - 带了但不成立，或令牌根本没配置 → MCPAuthAttemptedInvalid（拒绝）。
func ClassifyMCPToken(r *http.Request) MCPAuth {
	if r == nil {
		return MCPAuthNone
	}
	got := r.Header.Get(MCPTokenHeader)
	if got == "" {
		return MCPAuthNone
	}
	// 令牌没配置：任何令牌都无从校验，按「无效尝试」处理，fail-closed。
	if mcpToken == "" {
		return MCPAuthAttemptedInvalid
	}
	if !IsLocalhost(r) || !originAllowed(r.Header.Get("Origin")) {
		return MCPAuthAttemptedInvalid
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(mcpToken)) != 1 {
		return MCPAuthAttemptedInvalid
	}
	return MCPAuthValid
}

// MCPAgentID 返回这次 MCP 回调声称的智能体身份。
//
// 只有令牌校验通过（ClassifyMCPToken == MCPAuthValid）时才认这个头：单独认
// 它等于让任何能发 HTTP 请求的人冒充任意智能体。令牌校验失败时返回 false，
// 调用方应按「不知道是谁」处理。
//
// 第二个返回值 false 有两种情况，对调用方是同一件事：这不是 MCP 回调（浏览
// 器），或者子进程没带身份（老配置、第三方服务没写 {{AGENT_ID}} 占位符）。
func MCPAgentID(r *http.Request) (string, bool) {
	if ClassifyMCPToken(r) != MCPAuthValid {
		return "", false
	}
	id := r.Header.Get(AgentIDHeader)
	if id == "" {
		return "", false
	}
	return id, true
}

// MCPSessionID 返回这次 MCP 回调声称的会话 ID。
//
// 与 MCPAgentID 同一条规矩：令牌校验不通过时返回 false，调用方按「不知道是
// 哪个会话」处理——绝不因为一个可伪造的头头把卡片放进别人的会话。
func MCPSessionID(r *http.Request) (string, bool) {
	if ClassifyMCPToken(r) != MCPAuthValid {
		return "", false
	}
	id := r.Header.Get(SessionIDHeader)
	if id == "" {
		return "", false
	}
	return id, true
}

// originAllowed 只放行「没有 Origin」与「Origin 指向本机」两种情况。
func originAllowed(origin string) bool {
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
