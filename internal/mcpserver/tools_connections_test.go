package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// connectConnectionTools 把 connections 模块挂到一个内存传输的 server 上，
// 返回已连接的客户端会话。
func connectConnectionTools(t *testing.T, gw *Gateway) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "clawbench", Version: "test"}, nil)
	toolsConnections(srv, gw)
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _ = srv.Run(ctx, st) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close(); wg.Wait() })
	return session
}

func connectionToolGateway(t *testing.T, h http.HandlerFunc) *Gateway {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	require.NoError(t, WriteTokenFile(dir, srv.URL, "tok-connection"))
	return NewGateway(srv.URL, dir, "", "")
}

// TestTestMappingToolSendsLocalPort 钉住探测按映射的 local_port 走，
// body 是 {"local_port": n}，不是旧的 device_id / service_id。
func TestTestMappingToolSendsLocalPort(t *testing.T) {
	var got map[string]any
	var gotPath, gotMethod string
	gw := connectionToolGateway(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod = r.URL.Path, r.Method
		require.Equal(t, "tok-connection", r.Header.Get("X-ClawBench-MCP-Token"))
		require.NoError(t, json.NewDecoder(r.Body).Decode(&got))
		_ = json.NewEncoder(w).Encode(map[string]any{"local_port": 18080, "reachable": true, "via": "device"})
	})

	session := connectConnectionTools(t, gw)
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "test_mapping", Arguments: json.RawMessage(`{"local_port":18080}`),
	})
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.Equal(t, "/api/connections/test", gotPath)
	require.Equal(t, http.MethodPost, gotMethod)
	require.Equal(t, map[string]any{"local_port": float64(18080)}, got)

	// via 字段必须原样带给模型：否则它会把设备上跑的探测说成服务端自己拨的。
	text := result.Content[0].(*mcp.TextContent).Text
	require.Contains(t, text, `"via":"device"`)
	require.Contains(t, text, `"reachable":true`)
}

func TestTestMappingRequiresLocalPort(t *testing.T) {
	called := false
	gw := connectionToolGateway(t, func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	session := connectConnectionTools(t, gw)
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "test_mapping", Arguments: json.RawMessage(`{}`),
	})
	require.NoError(t, err)
	require.True(t, result.IsError, "不给 local_port 必须报错")
	require.False(t, called, "参数不合法时不该打到主进程")
}

// TestListDevicesCarriesLocalID 钉住设备清单的形状：去掉 network_id、带上 local_id。
func TestListDevicesCarriesLocalID(t *testing.T) {
	gw := connectionToolGateway(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/connections/devices", r.URL.Path)
		require.Equal(t, http.MethodGet, r.Method)
		_ = json.NewEncoder(w).Encode(map[string]any{"devices": []map[string]any{
			{
				"id": "dev-1", "local_id": "install-abc", "name": "desk", "kind": "native", "platform": "darwin-arm64",
				"capabilities": []string{"tcp_probe", "lan_scan"}, "online": true, "revoked": false, "generation": 1,
			},
		}})
	})
	session := connectConnectionTools(t, gw)
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "list_devices", Arguments: json.RawMessage(`{}`),
	})
	require.NoError(t, err)
	require.False(t, result.IsError)
	text := result.Content[0].(*mcp.TextContent).Text
	require.Contains(t, text, `"local_id":"install-abc"`)
	require.NotContains(t, text, "network_id")
}

// TestConnectionToolsRemoved 钉住合掉的那五个工具确实不再注册（网络 / 服务两层已删）。
func TestConnectionToolsRemoved(t *testing.T) {
	withTempRegistry(t, toolsConnections)
	names := map[string]bool{}
	for _, d := range collectAll() {
		names[d.tool.Name] = true
	}
	for _, gone := range []string{
		"list_networks", "list_device_services", "register_device_service",
		"update_device_service", "delete_device_service", "test_device_service",
	} {
		require.False(t, names[gone], "%s 应已随「设备与服务」页签一起删除", gone)
	}
	for _, kept := range []string{"list_devices", "scan_device_network", "test_mapping"} {
		require.True(t, names[kept], "%s 必须保留", kept)
	}
	require.Len(t, names, 3)
}
