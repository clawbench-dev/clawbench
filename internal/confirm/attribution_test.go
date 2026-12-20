package confirm

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"clawbench/internal/middleware"

	"github.com/stretchr/testify/require"
)

// resolveEnv 装好令牌与会话归属钩子，返回恢复函数。请求带不带会话头由每个
// 用例自己决定。
func resolveEnv(t *testing.T, headers map[string]string, exists []string, running []string) *http.Request {
	t.Helper()
	origExists := sessionExists
	origRunning := runningSessions
	middleware.SetMCPToken(testToken)
	sessionExists = func(id string) bool {
		for _, s := range exists {
			if s == id {
				return true
			}
		}
		return false
	}
	runningSessions = func(string) []string { return running }
	t.Cleanup(func() {
		sessionExists = origExists
		runningSessions = origRunning
		middleware.SetMCPToken("")
	})
	r := httptest.NewRequest(http.MethodPost, "/api/x", http.NoBody)
	r.RemoteAddr = "127.0.0.1:5555"
	r.Header.Set(middleware.MCPTokenHeader, testToken)
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

// 归因规则：请求头 > 该智能体唯一在跑的会话 > 主进程唯一在跑的会话 > 归不到。
// 凭证请求复用同一套（internal/handler/secret_actions.go），所以这里把四条
// 都钉住，而不只是中用的那条。
func TestResolveSessionSources(t *testing.T) {
	t.Run("header wins", func(t *testing.T) {
		r := resolveEnv(t, map[string]string{middleware.SessionIDHeader: "s1"}, []string{"s1"}, []string{"s1", "s2"})
		sid, why := ResolveSession(r)
		require.Equal(t, "s1", sid)
		require.Equal(t, "header", why)
	})

	t.Run("header of a session that does not exist is ignored", func(t *testing.T) {
		r := resolveEnv(t, map[string]string{middleware.SessionIDHeader: "ghost"}, []string{"s1"}, []string{"s1"})
		sid, _ := ResolveSession(r)
		require.Equal(t, "s1", sid, "认不出的会话头不能把卡片弹进不存在的会话")
	})

	t.Run("session header without a valid token is ignored", func(t *testing.T) {
		r := resolveEnv(t, map[string]string{middleware.SessionIDHeader: "s1"}, []string{"s1", "s9"}, []string{"s1", "s9"})
		r.Header.Set(middleware.MCPTokenHeader, "wrong")
		sid, why := ResolveSession(r)
		require.Empty(t, sid)
		require.Contains(t, why, "no session header")
	})

	t.Run("single running session", func(t *testing.T) {
		r := resolveEnv(t, nil, []string{"s1"}, []string{"s1"})
		sid, why := ResolveSession(r)
		require.Equal(t, "s1", sid)
		require.Contains(t, why, "only running session")
	})

	t.Run("several running sessions are never guessed", func(t *testing.T) {
		r := resolveEnv(t, nil, []string{"s1", "s2"}, []string{"s1", "s2"})
		sid, why := ResolveSession(r)
		require.Empty(t, sid, "多会话在跑时必须归不到，不能猜")
		require.Contains(t, why, "2 running sessions")
	})
}
