package confirm

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"clawbench/internal/cardreq"
	"clawbench/internal/middleware"

	"github.com/stretchr/testify/require"
)

const testToken = "tok-confirm-test"

// guardEnv 装好一个隔离的 broker、已配置的 MCP 令牌和会话归属钩子，返回恢复函数。
//
// 归属钩子默认：请求头里的会话存在，且只有它以 s1 这个名字在跑 —— 跟生产里
// 最常见的「外部 CLI 带着会话参数回调」一致。
func guardEnv(t *testing.T, online bool) {
	t.Helper()
	orig := defaultBroker
	origExists := sessionExists
	origRunning := runningSessions
	origUnattended := sessionUnattended
	b := newTestBroker(online)
	defaultBroker = b
	middleware.SetMCPToken(testToken)
	sessionExists = func(id string) bool { return id == "s1" }
	runningSessions = func(agentID string) []string { return []string{"s1"} }
	sessionUnattended = func(string) bool { return false }
	t.Cleanup(func() {
		defaultBroker = orig
		sessionExists = origExists
		runningSessions = origRunning
		sessionUnattended = origUnattended
		middleware.SetMCPToken("")
		cardreq.Default().ResetForTest()
	})
}

// mcpReq 造一条 MCP 回调请求（带令牌、本机地址、会话头）。
func mcpReq(method, path string, body []byte) *http.Request {
	var r *http.Request
	if body == nil {
		r = httptest.NewRequest(method, path, http.NoBody)
	} else {
		r = httptest.NewRequest(method, path, bytes.NewReader(body))
	}
	r.RemoteAddr = "127.0.0.1:5555"
	r.Header.Set(middleware.MCPTokenHeader, testToken)
	r.Header.Set(middleware.SessionIDHeader, "s1")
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

func TestGuardNonConfirmablePassesThrough(t *testing.T) {
	guardEnv(t, true)
	called := false
	h := Guard(okHandler(&called))
	rec := httptest.NewRecorder()
	h(rec, mcpReq(http.MethodGet, "/api/tasks/1", nil))
	require.True(t, called, "不在需确认清单里的请求必须直接放行")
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
	guardEnv(t, true)
	var gotBody map[string]any
	h := Guard(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&gotBody))
		w.WriteHeader(http.StatusNoContent)
	})
	body := []byte(`{"id":"agent-1"}`)

	go func() {
		card := openPending(t, "s1")
		require.NoError(t, answer("s1", card.CardID, optionAllow))
	}()
	rec := httptest.NewRecorder()
	h(rec, mcpReq(http.MethodPatch, "/api/agents", body))

	require.Equal(t, http.StatusNoContent, rec.Code)
	require.Equal(t, "agent-1", gotBody["id"], "预读描述后必须把请求体原样放回")
}

func TestGuardDeniedReturns403(t *testing.T) {
	guardEnv(t, true)
	called := false
	h := Guard(okHandler(&called))
	go func() {
		card := openPending(t, "s1")
		require.NoError(t, answer("s1", card.CardID, optionDeny))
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

// 归不到会话：不弹卡、不放行，409 并把原因给模型（它据此重试）。
func TestGuardUnattributedSessionReturns409(t *testing.T) {
	guardEnv(t, true)
	sessionExists = func(string) bool { return false }
	runningSessions = func(string) []string { return []string{"a", "b"} }
	called := false
	rec := httptest.NewRecorder()
	Guard(okHandler(&called))(rec, mcpReq(http.MethodDelete, "/api/tasks/1", nil))
	require.False(t, called)
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Contains(t, rec.Body.String(), "无法确定这次操作属于哪个会话")
	require.Zero(t, cardreq.Default().Count(), "归不到会话不该留下任何待答卡片")
}

// 请求头里的会话认不出来时，退回「只有它在跑」的那一个。
func TestGuardFallsBackToSingleRunningSession(t *testing.T) {
	guardEnv(t, true)
	sessionExists = func(string) bool { return false }
	runningSessions = func(string) []string { return []string{"s9"} }
	h := Guard(okHandler(new(bool)))
	go func() {
		card := openPending(t, "s9")
		require.NoError(t, answer("s9", card.CardID, optionAllow))
	}()
	rec := httptest.NewRecorder()
	h(rec, mcpReq(http.MethodDelete, "/api/tasks/1", nil))
	require.Equal(t, http.StatusOK, rec.Code)
}

// 详情在请求那一刻就生成：标题来自规则，正文说清动的是谁。
func TestGuardDetailDescribesMail(t *testing.T) {
	guardEnv(t, true)
	h := Guard(okHandler(new(bool)))
	done := make(chan cardreq.PendingCard, 1)
	go func() {
		card := openPending(t, "s1")
		done <- card
		require.NoError(t, answer("s1", card.CardID, optionDeny))
	}()
	rec := httptest.NewRecorder()
	h(rec, mcpReq(http.MethodPost, "/api/mail/send", []byte(`{"to":["a@b.c"],"subject":"周报"}`)))
	require.Equal(t, http.StatusForbidden, rec.Code)
	card := <-done
	require.Equal(t, "发送邮件", card.Title)
	require.Contains(t, card.Detail, "收件人：a@b.c")
	require.Contains(t, card.Detail, "主题：周报")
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
	require.False(t, called, "令牌没配好时不能放行需确认动作")
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

// 再确认：真浏览器（不带令牌头）的需确认动作照常放行，不弹确认。
func TestGuardNoTokenIsBrowser(t *testing.T) {
	guardEnv(t, true)
	called := false
	r := mcpReq(http.MethodDelete, "/api/tasks/1", nil)
	r.Header.Del(middleware.MCPTokenHeader)
	rec := httptest.NewRecorder()
	Guard(okHandler(&called))(rec, r)
	require.True(t, called, "浏览器自己点删除不该被 token 校验拦下")
}

// 无人值守：需确认的 MCP 动作一律直接拒绝（403），不弹卡、不等待。
func TestGuardUnattendedRefusesWithoutAsking(t *testing.T) {
	guardEnv(t, true)
	sessionUnattended = func(id string) bool { return id == "s1" }
	called := false
	h := Guard(okHandler(&called))
	start := time.Now()
	rec := httptest.NewRecorder()
	h(rec, mcpReq(http.MethodDelete, "/api/tasks/9", nil))
	require.False(t, called, "无人值守时绝不能放行")
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Less(t, time.Since(start), 500*time.Millisecond, "必须立刻返回，不能等确认")
	require.Contains(t, rec.Body.String(), "无人值守")
	require.Zero(t, cardreq.Default().Count(), "无人值守不该弹出任何确认卡")
}

// 无人值守的判断只看这次调用所属的会话：别的会话在无人值守，不影响这里弹卡。
func TestGuardUnattendedIsPerSession(t *testing.T) {
	guardEnv(t, true)
	sessionUnattended = func(id string) bool { return id != "s1" }
	called := false
	h := Guard(okHandler(&called))
	go func() {
		card := openPending(t, "s1")
		require.NoError(t, answer("s1", card.CardID, optionAllow))
	}()
	rec := httptest.NewRecorder()
	h(rec, mcpReq(http.MethodDelete, "/api/tasks/9", nil))
	require.True(t, called, "这个会话不是无人值守，照常弹卡放行")
	require.Equal(t, http.StatusOK, rec.Code)
}
