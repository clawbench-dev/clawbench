package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/require"
)

// newTestGateway 起一个假主进程，并把令牌写进临时数据目录。
func newTestGateway(t *testing.T, handler http.HandlerFunc) (*Gateway, string) {
	t.Helper()
	dir := t.TempDir()
	token, err := GenerateToken()
	require.NoError(t, err)

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	require.NoError(t, WriteTokenFile(dir, srv.URL, token))
	return NewGateway(srv.URL, dir, ""), token
}

func TestGatewaySendsTokenAndProjectCookie(t *testing.T) {
	var gw *Gateway
	var token string
	gw, token = newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, token, r.Header.Get("X-ClawBench-MCP-Token"))
		c, err := r.Cookie(ProjectCookieName())
		require.NoError(t, err, "必须携带项目 cookie")
		require.Equal(t, url.QueryEscape(gw.Project()), c.Value)
		_ = json.NewEncoder(w).Encode(map[string]string{"ok": "yes"})
	})

	var out struct {
		OK string `json:"ok"`
	}
	require.NoError(t, gw.Get(context.Background(), "/api/health", &out))
	require.Equal(t, "yes", out.OK)
}

func TestGatewayRereadsTokenPerRequest(t *testing.T) {
	dir := t.TempDir()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("X-ClawBench-MCP-Token"))
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	require.NoError(t, WriteTokenFile(dir, srv.URL, "token-1"))
	gw := NewGateway(srv.URL, dir, "")
	require.NoError(t, gw.Get(context.Background(), "/x", nil))

	// 主进程重启换令牌：子进程不重启也要跟上。
	require.NoError(t, WriteTokenFile(dir, srv.URL, "token-2"))
	require.NoError(t, gw.Get(context.Background(), "/x", nil))

	require.Equal(t, []string{"token-1", "token-2"}, seen)
}

func TestGatewayErrorIsSanitized(t *testing.T) {
	var token string
	gw, token := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		// 即便后端把令牌写进错误体，也不能传到调用方。
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "denied: " + token})
	})
	err := gw.Get(context.Background(), "/x", nil)
	require.Error(t, err)
	var ge *GatewayError
	require.ErrorAs(t, err, &ge)
	require.Equal(t, http.StatusForbidden, ge.Status)
	require.NotContains(t, err.Error(), token, "错误文本绝不能出现令牌")
	require.Contains(t, err.Error(), "denied")
}

func TestGatewayPostBody(t *testing.T) {
	gw, _ := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "v", body["k"])
		_ = json.NewEncoder(w).Encode(map[string]string{"done": "1"})
	})
	var out struct {
		Done string `json:"done"`
	}
	require.NoError(t, gw.Post(context.Background(), "/x", map[string]string{"k": "v"}, &out))
	require.Equal(t, "1", out.Done)
}

func TestGatewayMissingTokenFile(t *testing.T) {
	gw := NewGateway("http://127.0.0.1:1", t.TempDir(), "")
	err := gw.Get(context.Background(), "/x", nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "主进程可能未启动")
}

func TestProjectCookieNameScoped(t *testing.T) {
	orig := model.ServerPort
	t.Cleanup(func() { model.ServerPort = orig })
	model.ServerPort = 20000
	require.Equal(t, "clawbench_project", ProjectCookieName())
	model.ServerPort = 21999
	require.Equal(t, "cb21999_clawbench_project", ProjectCookieName())
}
