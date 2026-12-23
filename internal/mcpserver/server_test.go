package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// TestRunMissingTokenFile 确认令牌文件不存在时报错清晰。
func TestRunMissingTokenFile(t *testing.T) {
	err := Run(context.Background(), t.TempDir(), "", "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "请先启动 ClawBench 主服务")
}

// fakeHost 起一个假主进程，按路径返回预设的 JSON，并校验每个请求都带了令牌。
func fakeHost(t *testing.T, token string, routes map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, token, r.Header.Get("X-ClawBench-MCP-Token"))
		body, ok := routes[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// connectSession 用内存传输把一份 registry 注册结果接到 MCP 客户端上。
func connectSession(t *testing.T, gw *Gateway, enabled map[string]bool) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "clawbench", Version: "test"}, nil)
	registerAll(srv, gw, enabled)

	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	go func() { _ = srv.Run(ctx, st) }()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func listNames(t *testing.T, s *mcp.ClientSession) []string {
	t.Helper()
	tools, err := s.ListTools(context.Background(), nil)
	require.NoError(t, err)
	names := make([]string, 0, len(tools.Tools))
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	return names
}

// TestToolsListFiltersByEnabled 是工具级开关的核心：没启用的工具对模型完全不存在。
func TestToolsListFiltersByEnabled(t *testing.T) {
	s := connectSession(t, &Gateway{}, map[string]bool{"list_projects": true})
	require.Equal(t, []string{"list_projects"}, listNames(t, s))

	// 全部启用时，清单与目录一致。
	all := connectSession(t, &Gateway{}, nil)
	require.ElementsMatch(t, toolNames(), listNames(t, all))

	// 一个都不启用：工具列表为空（模型什么都调不了）。
	none := connectSession(t, &Gateway{}, map[string]bool{})
	require.Empty(t, listNames(t, none))
}

// TestEnabledToolEndToEnd 跑通「MCP 客户端 → 服务端 → 令牌 → 主进程 HTTP」。
func TestEnabledToolEndToEnd(t *testing.T) {
	dir := t.TempDir()
	host := fakeHost(t, "tok-e2e", map[string]any{
		"/api/conversation-projects": map[string]any{"projects": []any{}},
	})
	require.NoError(t, WriteTokenFile(dir, host.URL, "tok-e2e"))
	gw := NewGateway(host.URL, dir, "", "")

	s := connectSession(t, gw, map[string]bool{"list_projects": true})
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_projects"})
	require.NoError(t, err)
	require.False(t, res.IsError, "list_projects 不应失败: %s", textForTestOrEmpty(res))
	require.NotEmpty(t, textForTestOrEmpty(res))
}

// TestToolFailureIsReported 确认主进程报错时工具返回错误而不是崩掉，且错误里没有令牌。
func TestToolFailureIsReported(t *testing.T) {
	dir := t.TempDir()
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"error":"bad request"}`)
	}))
	t.Cleanup(host.Close)
	require.NoError(t, WriteTokenFile(dir, host.URL, "secret-tok"))

	gw := NewGateway(host.URL, dir, "", "")
	s := connectSession(t, gw, map[string]bool{"list_projects": true})

	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_projects"})
	require.NoError(t, err)
	require.True(t, res.IsError)
	body, _ := json.Marshal(res.Content)
	require.Contains(t, string(body), "401")
	require.NotContains(t, string(body), "secret-tok")
}

func textForTestOrEmpty(res *mcp.CallToolResult) string {
	var text string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	return text
}

func TestTokenPathInDataDir(t *testing.T) {
	require.Equal(t, filepath.Join("/data", "mcp-gateway.json"), TokenPath("/data"))
}
