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

// mcpToolsHost 是 /api/mcp/tools 的假主进程。
type mcpToolsHost struct {
	mu      sync.Mutex
	enabled []string
	puts    [][]string
}

func newMCPToolsHost(t *testing.T) (*mcpToolsHost, *Gateway) {
	t.Helper()
	h := &mcpToolsHost{enabled: []string{"list_tasks"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/mcp/tools", r.URL.Path)
		h.mu.Lock()
		defer h.mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(h.payload())
		case http.MethodPut:
			var body struct {
				Enabled []string `json:"enabled"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			if body.Enabled == nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"缺少 enabled 字段"}`))
				return
			}
			h.puts = append(h.puts, body.Enabled)
			h.enabled = body.Enabled
			_ = json.NewEncoder(w).Encode(h.payload())
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	require.NoError(t, WriteTokenFile(dir, srv.URL, "tok"))
	return h, NewGateway(srv.URL, dir, "", "")
}

func (h *mcpToolsHost) payload() map[string]any {
	enabled := map[string]bool{}
	for _, n := range h.enabled {
		enabled[n] = true
	}
	tools := []any{
		map[string]any{"name": "list_tasks", "label": "列出定时任务", "group": "task", "readOnly": true, "needsConfirm": false, "bytes": 120, "enabled": enabled["list_tasks"]},
		map[string]any{"name": "delete_task", "label": "删除定时任务", "group": "task", "readOnly": false, "needsConfirm": true, "bytes": 140, "enabled": enabled["delete_task"]},
	}
	count := 0
	for _, t := range tools {
		if t.(map[string]any)["enabled"].(bool) {
			count++
		}
	}
	return map[string]any{"tools": tools, "enabledCount": count, "totalCount": len(tools)}
}

func connectMCPTools(t *testing.T, gw *Gateway) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "clawbench", Version: "test"}, nil)
	toolsMCPTools(srv, gw)
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	go func() { _ = srv.Run(ctx, st) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestListMCPTools(t *testing.T) {
	_, gw := newMCPToolsHost(t)
	session := connectMCPTools(t, gw)

	out := callOK(t, session, "list_mcp_tools", nil)
	require.EqualValues(t, 1, out["enabled_count"])
	require.EqualValues(t, 2, out["total_count"])
	tools := out["tools"].([]any)
	require.Len(t, tools, 2)
	first := tools[0].(map[string]any)
	require.Equal(t, "list_tasks", first["name"])
	require.True(t, first["read_only"].(bool))
	require.True(t, first["enabled"].(bool))
}

func TestUpdateMCPToolsReplacesList(t *testing.T) {
	host, gw := newMCPToolsHost(t)
	session := connectMCPTools(t, gw)

	out := callOK(t, session, "update_mcp_tools", map[string]any{
		"enabled": []any{"delete_task", "  ", "list_tasks"},
	})
	require.EqualValues(t, 2, out["enabled_count"])

	host.mu.Lock()
	defer host.mu.Unlock()
	require.Len(t, host.puts, 1)
	require.Equal(t, []string{"delete_task", "list_tasks"}, host.puts[0], "空白项应被丢弃")
}

func TestUpdateMCPToolsAllowsEmptyList(t *testing.T) {
	host, gw := newMCPToolsHost(t)
	session := connectMCPTools(t, gw)

	out := callOK(t, session, "update_mcp_tools", map[string]any{"enabled": []any{}})
	require.EqualValues(t, 0, out["enabled_count"])

	host.mu.Lock()
	defer host.mu.Unlock()
	require.Len(t, host.puts, 1)
	require.Empty(t, host.puts[0], "空数组必须原样发出（= 全部关闭）")
}

func TestUpdateMCPToolsRequiresEnabledField(t *testing.T) {
	host, gw := newMCPToolsHost(t)
	session := connectMCPTools(t, gw)

	msg := callErr(t, session, "update_mcp_tools", map[string]any{})
	require.Contains(t, msg, "enabled")
	host.mu.Lock()
	defer host.mu.Unlock()
	require.Empty(t, host.puts, "缺字段不能发 PUT")
}
