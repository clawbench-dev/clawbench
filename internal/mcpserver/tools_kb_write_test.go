package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// connectKBWriteTools 把知识库写工具注册到真实 SDK server 上，并接一个客户端。
// 与 connectTools 同构，但只注册这一个模块（它的工具数量与 tools_search 无关）。
func connectKBWriteTools(t *testing.T, gw *Gateway) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	toolsKBWrite(srv, gw)

	clientT, serverT := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := srv.Connect(ctx, serverT, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ss.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil)
	cs, err := client.Connect(ctx, clientT, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// newKBWriteTestServer 起一个按路径分派的假主进程，只挂知识库写接口。
func newKBWriteTestServer(t *testing.T, routes map[string]http.HandlerFunc) (*mcp.ClientSession, *fakeToolGateway) {
	t.Helper()
	fg := &fakeToolGateway{routes: routes}
	gw, _ := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		fg.seen = append(fg.seen, r.Method+" "+r.URL.Path)
		h, ok := fg.routes[r.URL.Path]
		if !ok {
			t.Errorf("意外请求 %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"no route"}`))
			return
		}
		h(w, r)
	})
	return connectKBWriteTools(t, gw), fg
}

func TestKBWriteToolsAreRegistered(t *testing.T) {
	cs := connectKBWriteTools(t, &Gateway{})
	listed, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)

	got := map[string]*mcp.Tool{}
	for _, tool := range listed.Tools {
		got[tool.Name] = tool
	}
	want := []string{
		"create_kb_collection", "delete_kb_collection", "add_kb_document",
		"delete_kb_document", "reindex_kb_collection",
	}
	require.Len(t, listed.Tools, len(want), "工具清单不能多也不能少")
	for _, name := range want {
		tool, ok := got[name]
		require.True(t, ok, "缺少工具 %s", name)
		require.NotEmpty(t, tool.Description, "%s 必须有说明", name)
		// 每个参数都要有说明，模型才知道该传什么。
		var schema map[string]any
		b, err := json.Marshal(tool.InputSchema)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(b, &schema))
		props, _ := schema["properties"].(map[string]any)
		for key, raw := range props {
			require.NotEmpty(t, raw.(map[string]any)["description"], "%s.%s 的参数要有说明", name, key)
		}
	}
}

// 这一组全是需确认动作：元数据里必须标 NeedsConfirm，且不能同时标只读。
func TestKBWriteToolsAreDangerous(t *testing.T) {
	for _, name := range []string{
		"create_kb_collection", "delete_kb_collection", "add_kb_document",
		"delete_kb_document", "reindex_kb_collection",
	} {
		meta, ok := toolMetas[name]
		require.True(t, ok, "%s 缺少元数据", name)
		require.True(t, meta.NeedsConfirm, "%s 应为需确认操作", name)
		require.False(t, meta.ReadOnly, "%s 不应标为只读", name)
	}
}

func TestCreateKBCollection(t *testing.T) {
	cs, _ := newKBWriteTestServer(t, map[string]http.HandlerFunc{
		"/api/kb/collections": func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, http.MethodPost, r.Method)
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, "制度", body["name"])
			require.Equal(t, "project", body["scope"], "缺省 scope 走 project")
			_, _ = w.Write([]byte(`{"id":9,"name":"制度","scope":"project","description":"","doc_count":0,"failed_count":0}`))
		},
	})

	out, err := callToolJSON(t, cs, "create_kb_collection", map[string]any{"name": "制度"})
	require.NoError(t, err)
	require.EqualValues(t, 9, out["id"])
	require.Equal(t, "制度", out["name"])

	// 空名称与非法 scope 在发请求前就被拒。
	_, err = callToolJSON(t, cs, "create_kb_collection", map[string]any{"name": "  "})
	require.Error(t, err)
	_, err = callToolJSON(t, cs, "create_kb_collection", map[string]any{"name": "x", "scope": "everywhere"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "global or project")
}

func TestDeleteKBCollectionAndDocument(t *testing.T) {
	cs, fg := newKBWriteTestServer(t, map[string]http.HandlerFunc{
		"/api/kb/collections": func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, http.MethodDelete, r.Method)
			require.Equal(t, "9", r.URL.Query().Get("id"))
			_, _ = w.Write([]byte(`{"deleted":true}`))
		},
		"/api/kb/documents": func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, http.MethodDelete, r.Method)
			require.Equal(t, "7", r.URL.Query().Get("id"))
			_, _ = w.Write([]byte(`{"deleted":true}`))
		},
	})

	out, err := callToolJSON(t, cs, "delete_kb_collection", map[string]any{"collection_id": 9})
	require.NoError(t, err)
	require.Equal(t, true, out["ok"])

	out, err = callToolJSON(t, cs, "delete_kb_document", map[string]any{"document_id": 7})
	require.NoError(t, err)
	require.Equal(t, true, out["ok"])
	require.Contains(t, fg.seen, "DELETE /api/kb/collections")
	require.Contains(t, fg.seen, "DELETE /api/kb/documents")

	// id 必须来自列表：0 或负数不发请求。
	_, err = callToolJSON(t, cs, "delete_kb_collection", map[string]any{"collection_id": 0})
	require.Error(t, err)
	_, err = callToolJSON(t, cs, "delete_kb_document", map[string]any{"document_id": -1})
	require.Error(t, err)
}

func TestAddKBDocument(t *testing.T) {
	cs, _ := newKBWriteTestServer(t, map[string]http.HandlerFunc{
		"/api/kb/documents": func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, http.MethodPost, r.Method)
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.EqualValues(t, 3, body["collection_id"])
			require.Equal(t, "docs/handbook.md", body["path"])
			_, _ = w.Write([]byte(`{"id":7,"collection_id":3,"title":"handbook.md","status":"pending","chunk_count":0}`))
		},
	})

	out, err := callToolJSON(t, cs, "add_kb_document", map[string]any{
		"collection_id": 3, "path": "docs/handbook.md",
	})
	require.NoError(t, err)
	require.EqualValues(t, 7, out["id"])
	require.Equal(t, "pending", out["status"])

	_, err = callToolJSON(t, cs, "add_kb_document", map[string]any{"collection_id": 3, "path": "  "})
	require.Error(t, err)
}

func TestReindexKBCollection(t *testing.T) {
	cs, _ := newKBWriteTestServer(t, map[string]http.HandlerFunc{
		"/api/kb/reindex": func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, http.MethodPost, r.Method)
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.EqualValues(t, 3, body["collection_id"])
			_, _ = w.Write([]byte(`{"queued":true}`))
		},
	})

	out, err := callToolJSON(t, cs, "reindex_kb_collection", map[string]any{"collection_id": 3})
	require.NoError(t, err)
	require.Equal(t, true, out["queued"])
	require.Equal(t, true, out["ok"])

	_, err = callToolJSON(t, cs, "reindex_kb_collection", map[string]any{"collection_id": 0})
	require.Error(t, err)
}

// deleted:false 表示这次什么都没删（服务端照实说了），模型不能被告诉「成功了」。
func TestKBDeleteReportsWhenNothingWasDeleted(t *testing.T) {
	cs, _ := newKBWriteTestServer(t, map[string]http.HandlerFunc{
		"/api/kb/collections": func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"deleted":false}`))
		},
	})
	_, err := callToolJSON(t, cs, "delete_kb_collection", map[string]any{"collection_id": 9})
	require.Error(t, err)
	require.Contains(t, err.Error(), "did not delete")
}

// 主进程拒绝（403 = 用户点了不允许）时，模型必须看到拒绝原因而不是「成功了」。
func TestKBWriteToolsSurfaceGatewayRefusal(t *testing.T) {
	cs, _ := newKBWriteTestServer(t, map[string]http.HandlerFunc{
		"/api/kb/collections": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"操作未执行：用户拒绝"}`))
		},
	})

	_, err := callToolJSON(t, cs, "delete_kb_collection", map[string]any{"collection_id": 9})
	require.Error(t, err)
	require.Contains(t, err.Error(), "access denied")
	require.Contains(t, err.Error(), "用户拒绝")
}
