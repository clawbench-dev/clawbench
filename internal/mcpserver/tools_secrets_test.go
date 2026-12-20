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

type secretsHost struct {
	mu      sync.Mutex
	lastRun map[string]any
}

func newSecretsHost(t *testing.T) (*secretsHost, *Gateway) {
	t.Helper()
	h := &secretsHost{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		switch {
		case r.URL.Path == "/api/secrets/tools/list" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"text": "- API_KEY: Call API", "isError": false,
			})
		case r.URL.Path == "/api/secrets/tools/http" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"text": "HTTP 200\ntoken=[已隐藏:API_KEY]", "isError": false,
			})
		case r.URL.Path == "/api/secrets/tools/run" && r.Method == http.MethodPost:
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			h.lastRun = body
			_ = json.NewEncoder(w).Encode(map[string]any{
				"text": "key=[已隐藏:API_KEY]", "isError": false,
			})
		case r.URL.Path == "/api/secrets/tools/request" && r.Method == http.MethodPost:
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"text": "The user saved credential " + body["name"].(string), "isError": false,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	require.NoError(t, WriteTokenFile(dir, srv.URL, "tok"))
	return h, NewGateway(srv.URL, dir, "", "")
}

func connectSecrets(t *testing.T, gw *Gateway) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "clawbench", Version: "test"}, nil)
	toolsSecrets(srv, gw)
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	go func() { _ = srv.Run(ctx, st) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestSecretsToolsAreRegistered(t *testing.T) {
	_, gw := newSecretsHost(t)
	session := connectSecrets(t, gw)
	tools, err := session.ListTools(context.Background(), nil)
	require.NoError(t, err)
	names := map[string]bool{}
	for _, tl := range tools.Tools {
		names[tl.Name] = true
	}
	require.True(t, names["secret_list"])
	require.True(t, names["secret_http"])
	require.True(t, names["secret_run"])
	require.True(t, names["secret_request"])
}

func TestSecretsToolsCallThroughGateway(t *testing.T) {
	host, gw := newSecretsHost(t)
	session := connectSecrets(t, gw)
	ctx := context.Background()

	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "secret_list"})
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.Contains(t, textOf(res), "API_KEY")

	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "secret_http",
		Arguments: map[string]any{"url": "https://example.invalid/$API_KEY", "headers": map[string]any{"Authorization": "Bearer $API_KEY"}},
	})
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.Contains(t, textOf(res), "[已隐藏:API_KEY]")

	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "secret_run",
		Arguments: map[string]any{"command": "echo $API_KEY", "description": "print key"},
	})
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.Contains(t, textOf(res), "[已隐藏:API_KEY]")

	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "secret_request",
		Arguments: map[string]any{"name": "NEW_KEY", "description": "d", "reason": "r"},
	})
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.Contains(t, textOf(res), "NEW_KEY")

	host.mu.Lock()
	defer host.mu.Unlock()
	require.Equal(t, "echo $API_KEY", host.lastRun["command"])
}

func textOf(res *mcp.CallToolResult) string {
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			return tc.Text
		}
	}
	return ""
}
