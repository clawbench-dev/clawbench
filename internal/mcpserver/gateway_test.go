package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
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
	return NewGateway(srv.URL, dir, "", ""), token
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

// TestGatewayUsesProjectCookieNameFromTokenFile 钉住「cookie 名以令牌文件为准」。
//
// MCP 子进程只拿到 --data-dir，不知道主进程跑在哪个端口；主进程在非默认
// 端口时 cookie 名带 cb<port>_ 前缀，子进程自己推算（ProjectCookieName）
// 会推成裸名，主进程就把请求当成「没选项目」一律 403。令牌文件里的
// project_cookie 就是为此存在的，必须真的被用上。
func TestGatewayUsesProjectCookieNameFromTokenFile(t *testing.T) {
	const scopedName = "cb21999_clawbench_project"

	dir := t.TempDir()
	token, err := GenerateToken()
	require.NoError(t, err)

	var gotCookieName string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(scopedName)
		require.NoError(t, err, "必须用令牌文件里记的项目 cookie 名")
		gotCookieName = c.Name
		_ = json.NewEncoder(w).Encode(map[string]string{"ok": "yes"})
	}))
	t.Cleanup(srv.Close)

	// 手写令牌文件：WriteTokenFile 会按当前进程端口推算名字，这里要的是
	// 「主进程端口与子进程不同」的形状。
	data, err := json.Marshal(TokenFile{Token: token, BaseURL: srv.URL, ProjectCookie: scopedName})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(TokenPath(dir), data, 0o600))

	gw := NewGateway(srv.URL, dir, "", "")
	require.NotEmpty(t, gw.Project(), "测试进程的工作目录应当非空")
	require.NoError(t, gw.Get(context.Background(), "/api/health", nil))
	require.Equal(t, scopedName, gotCookieName)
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
	gw := NewGateway(srv.URL, dir, "", "")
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

func TestGatewayErrorIncludesDetails(t *testing.T) {
	gw, _ := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": "graph validation failed",
			"code":  400,
			"details": []map[string]string{
				{"nodeId": "n1", "message": "节点「澄清」还没有选择专家"},
				{"nodeId": "n2", "message": "节点「实现」的提示词是空的"},
			},
		})
	})
	err := gw.Get(context.Background(), "/x", nil)
	require.Error(t, err)
	var ge *GatewayError
	require.ErrorAs(t, err, &ge)
	require.Contains(t, ge.Message, "graph validation failed")
	require.Contains(t, ge.Message, "还没有选择专家")
	require.Contains(t, ge.Message, "提示词是空的")
}

func TestBusinessErrorWithoutDetails(t *testing.T) {
	require.Equal(t, "denied", businessError([]byte(`{"error":"denied"}`)))
	require.Equal(t, "boom", businessError([]byte(`{"message":"boom"}`)))
	require.Equal(t, "", businessError([]byte(`not json`)))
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
	gw := NewGateway("http://127.0.0.1:1", t.TempDir(), "", "")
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
