package confirm

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"clawbench/internal/middleware"

	"github.com/stretchr/testify/require"
)

const testToken = "tok-confirm-test"

// guardEnv 装好一个隔离的 broker 与已配置的 MCP 令牌，返回恢复函数。
func guardEnv(t *testing.T, online bool) *Broker {
	t.Helper()
	orig := defaultBroker
	b, _ := newTestBroker(online)
	defaultBroker = b
	middleware.SetMCPToken(testToken)
	t.Cleanup(func() {
		defaultBroker = orig
		middleware.SetMCPToken("")
	})
	return b
}

func mcpReq(method, path string, body []byte) *http.Request {
	var r *http.Request
	if body == nil {
		r = httptest.NewRequest(method, path, http.NoBody)
	} else {
		r = httptest.NewRequest(method, path, bytes.NewReader(body))
	}
	r.RemoteAddr = "127.0.0.1:5555"
	r.Header.Set(middleware.MCPTokenHeader, testToken)
	return r
}

func okHandler(called *bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		*called = true
		// 放行时 handler 必须还能读到完整的请求体（中间件预读过一遍）。
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(http.StatusOK)
	}
}

func TestGuardNonDangerousPassesThrough(t *testing.T) {
	guardEnv(t, true)
	called := false
	h := Guard(okHandler(&called))
	rec := httptest.NewRecorder()
	h(rec, mcpReq(http.MethodGet, "/api/tasks/1", nil))
	require.True(t, called, "非危险请求必须直接放行")
	require.Equal(t, http.StatusOK, rec.Code)
}

func TestGuardBrowserRequestNotPrompted(t *testing.T) {
	guardEnv(t, true)
	called := false
	h := Guard(okHandler(&called))
	r := mcpReq(http.MethodDelete, "/api/tasks/1", nil)
	r.Header.Del(middleware.MCPTokenHeader) // 浏览器：没有 MCP 令牌
	rec := httptest.NewRecorder()
	h(rec, r)
	require.True(t, called, "真人自己点删除不该再问自己一遍")
}

func TestGuardAllowedProceedsWithBody(t *testing.T) {
	b := guardEnv(t, true)
	var gotBody map[string]any
	h := Guard(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&gotBody))
		w.WriteHeader(http.StatusNoContent)
	})
	body := []byte(`{"id":"agent-1"}`)

	go func() {
		id := waitOnePending(t, b)
		require.NoError(t, b.ResolveByUser(id, true))
	}()
	rec := httptest.NewRecorder()
	h(rec, mcpReq(http.MethodPatch, "/api/agents", body))

	require.Equal(t, http.StatusNoContent, rec.Code)
	require.Equal(t, "agent-1", gotBody["id"], "预读描述后必须把请求体原样放回")
}

func TestGuardDeniedReturns403(t *testing.T) {
	b := guardEnv(t, true)
	called := false
	h := Guard(okHandler(&called))
	go func() {
		id := waitOnePending(t, b)
		require.NoError(t, b.ResolveByUser(id, false))
	}()
	rec := httptest.NewRecorder()
	h(rec, mcpReq(http.MethodDelete, "/api/tasks/9", nil))
	require.False(t, called, "拒绝时 handler 绝不能执行")
	require.Equal(t, http.StatusForbidden, rec.Code)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Contains(t, resp["error"], "用户拒绝执行")
}

func TestGuardOfflineReturns409(t *testing.T) {
	guardEnv(t, false)
	called := false
	h := Guard(okHandler(&called))
	start := time.Now()
	rec := httptest.NewRecorder()
	h(rec, mcpReq(http.MethodPost, "/api/mail/send", []byte(`{"to":["a@b.c"]}`)))
	require.False(t, called)
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Less(t, time.Since(start), 500*time.Millisecond, "不在线必须立刻返回")
	require.Contains(t, rec.Body.String(), "不在线")
}

// 真 WS 管理器：没有连接时兜底推送返回 false，按「不在线」处理——
// 覆盖「判在线与推送之间客户端断开」那条竞态路径。
func TestGuardPublishFailsWhenNoClients(t *testing.T) {
	b := NewBroker() // 用真实的 hasClient / publish（依赖 ws.GetManager）
	orig := defaultBroker
	defaultBroker = b
	middleware.SetMCPToken(testToken)
	t.Cleanup(func() {
		defaultBroker = orig
		middleware.SetMCPToken("")
	})

	called := false
	rec := httptest.NewRecorder()
	Guard(okHandler(&called))(rec, mcpReq(http.MethodDelete, "/api/tasks/1", nil))
	require.False(t, called)
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Zero(t, b.Pending())
}

func TestGuardDetailDescribesMail(t *testing.T) {
	b := guardEnv(t, true)
	h := Guard(okHandler(new(bool)))
	go func() {
		id := waitOnePending(t, b)
		// 详情在请求那一刻就生成了：从 pending 的 event 里取。
		b.mu.Lock()
		ev := b.pending[id].event
		b.mu.Unlock()
		require.Equal(t, "发送邮件", ev.Title)
		require.Contains(t, ev.Detail, "收件人：a@b.c")
		require.Contains(t, ev.Detail, "主题：周报")
		require.NoError(t, b.ResolveByUser(id, false))
	}()
	rec := httptest.NewRecorder()
	h(rec, mcpReq(http.MethodPost, "/api/mail/send", []byte(`{"to":["a@b.c"],"subject":"周报"}`)))
	require.Equal(t, http.StatusForbidden, rec.Code)
}

// 令牌值错误：这是冒充者，必须直接 401，绝不能当成浏览器放行。
func TestGuardWrongTokenRejected(t *testing.T) {
	guardEnv(t, true)
	called := false
	r := mcpReq(http.MethodDelete, "/api/tasks/1", nil)
	r.Header.Set(middleware.MCPTokenHeader, "wrong-token")
	rec := httptest.NewRecorder()
	Guard(okHandler(&called))(rec, r)
	require.False(t, called, "令牌错时 handler 绝不能执行")
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

// Origin 不对：浏览器跨站伪造带令牌头，也必须拒。
func TestGuardBadOriginRejected(t *testing.T) {
	guardEnv(t, true)
	called := false
	r := mcpReq(http.MethodPost, "/api/mail/send", []byte(`{"to":["a@b.c"]}`))
	r.Header.Set("Origin", "https://evil.example.com")
	rec := httptest.NewRecorder()
	Guard(okHandler(&called))(rec, r)
	require.False(t, called)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

// 令牌没配好（主进程写令牌失败）：带令牌的请求 fail-closed，不当浏览器放行。
func TestGuardUnconfiguredTokenRejected(t *testing.T) {
	guardEnv(t, true)
	middleware.SetMCPToken("") // 模拟未配置
	called := false
	rec := httptest.NewRecorder()
	Guard(okHandler(&called))(rec, mcpReq(http.MethodDelete, "/api/tasks/1", nil))
	require.False(t, called, "令牌没配好时不能放行危险动作")
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

// 再确认：真浏览器（不带令牌头）的危险动作照常放行，不弹确认。
func TestGuardNoTokenIsBrowser(t *testing.T) {
	guardEnv(t, true)
	called := false
	r := mcpReq(http.MethodDelete, "/api/tasks/1", nil)
	r.Header.Del(middleware.MCPTokenHeader)
	rec := httptest.NewRecorder()
	Guard(okHandler(&called))(rec, r)
	require.True(t, called, "浏览器自己点删除不该被 token 校验拦下")
}
