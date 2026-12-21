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

func TestConnectionToolsRequireAndForwardExplicitDeviceServiceIDs(t *testing.T) {
	var got map[string]any
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/connections/test", r.URL.Path)
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "tok-connection", r.Header.Get("X-ClawBench-MCP-Token"))
		require.NoError(t, json.NewDecoder(r.Body).Decode(&got))
		_ = json.NewEncoder(w).Encode(map[string]any{"device_id": "device-b", "service_id": "service-42", "reachable": true})
	}))
	defer httpServer.Close()
	dir := t.TempDir()
	require.NoError(t, WriteTokenFile(dir, httpServer.URL, "tok-connection"))
	gw := NewGateway(httpServer.URL, dir, "", "")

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
	defer session.Close()

	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "test_device_service", Arguments: json.RawMessage(`{"device_id":"device-b","service_id":"service-42"}`)})
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.Equal(t, map[string]any{"device_id": "device-b", "service_id": "service-42"}, got)
	_ = session.Close()
	wg.Wait()
}

// TestTestDeviceServiceToolReportsWhoRanTheProbe: the tool must pass through
// the handler's "via" field so the model cannot claim the device ran a
// server-side probe.
func TestTestDeviceServiceToolReportsWhoRanTheProbe(t *testing.T) {
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"device_id": "device-b", "service_id": "service-42", "reachable": true, "via": "device",
		})
	}))
	defer httpServer.Close()
	dir := t.TempDir()
	require.NoError(t, WriteTokenFile(dir, httpServer.URL, "tok-connection"))
	gw := NewGateway(httpServer.URL, dir, "", "")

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
	defer session.Close()

	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "test_device_service", Arguments: json.RawMessage(`{"device_id":"device-b","service_id":"service-42"}`)})
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.NotEmpty(t, result.Content)
	text := result.Content[0].(*mcp.TextContent).Text
	require.Contains(t, text, `"via":"device"`)
	_ = session.Close()
	wg.Wait()
}
