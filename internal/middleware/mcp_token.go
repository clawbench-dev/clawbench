package middleware

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
)

// MCPTokenHeader 是 MCP 子进程回调主进程时携带的令牌头。
const MCPTokenHeader = "X-ClawBench-MCP-Token" //nolint:gosec // 这是请求头名，不是凭证

// mcpToken 是当前生效的 MCP 令牌，由主进程启动时通过 SetMCPToken 写入。
//
// 用包级变量而不是注入到每个 handler：令牌只有一个来源（启动时写的令牌文件），
// 中间件在请求到达时现读即可，不需要把整个依赖链改一遍。
var mcpToken string

// SetMCPToken 设置当前 MCP 令牌。传空串表示不启用（无令牌时一律拒绝）。
func SetMCPToken(token string) {
	mcpToken = token
}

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
	if r == nil || mcpToken == "" || !IsLocalhost(r) {
		return false
	}
	if !originAllowed(r.Header.Get("Origin")) {
		return false
	}
	got := r.Header.Get(MCPTokenHeader)
	if got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(mcpToken)) == 1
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
