package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// MCPAgentID 只在令牌校验通过时认身份头。这一条是权限的基础：单独认这个头
// 等于让任何能发 HTTP 请求的人冒充任意专家。
func TestMCPAgentID_RequiresValidToken(t *testing.T) {
	SetMCPToken("tok-1")
	t.Cleanup(func() { SetMCPToken("") })

	t.Run("令牌合法 + 头存在 → 认", func(t *testing.T) {
		r := httptest.NewRequest("GET", "/api/kb/search", http.NoBody)
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set(MCPTokenHeader, "tok-1")
		r.Header.Set(AgentIDHeader, "agent-1")
		id, ok := MCPAgentID(r)
		assert.True(t, ok)
		assert.Equal(t, "agent-1", id)
	})

	t.Run("没有令牌头 → 不认（普通浏览器）", func(t *testing.T) {
		r := httptest.NewRequest("GET", "/api/kb/search", http.NoBody)
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set(AgentIDHeader, "agent-1")
		_, ok := MCPAgentID(r)
		assert.False(t, ok, "只有身份头没有令牌，不能认")
	})

	t.Run("令牌错 → 不认", func(t *testing.T) {
		r := httptest.NewRequest("GET", "/api/kb/search", http.NoBody)
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set(MCPTokenHeader, "wrong")
		r.Header.Set(AgentIDHeader, "agent-1")
		_, ok := MCPAgentID(r)
		assert.False(t, ok)
	})

	t.Run("令牌合法但没有身份头 → 不认（第三方服务没写占位符）", func(t *testing.T) {
		r := httptest.NewRequest("GET", "/api/kb/search", http.NoBody)
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set(MCPTokenHeader, "tok-1")
		_, ok := MCPAgentID(r)
		assert.False(t, ok)
	})

	t.Run("非本机 → 不认", func(t *testing.T) {
		r := httptest.NewRequest("GET", "/api/kb/search", http.NoBody)
		r.RemoteAddr = "10.0.0.9:1234"
		r.Header.Set(MCPTokenHeader, "tok-1")
		r.Header.Set(AgentIDHeader, "agent-1")
		_, ok := MCPAgentID(r)
		assert.False(t, ok)
	})

	t.Run("令牌未配置 → 不认", func(t *testing.T) {
		SetMCPToken("")
		r := httptest.NewRequest("GET", "/api/kb/search", http.NoBody)
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set(MCPTokenHeader, "anything")
		r.Header.Set(AgentIDHeader, "agent-1")
		_, ok := MCPAgentID(r)
		assert.False(t, ok, "令牌没配置时任何令牌都无从校验，fail-closed")
	})
}
