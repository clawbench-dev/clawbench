package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// fakeToolGateway 起一个假主进程，按 path 分派，其余处理器断言不了的漏网请求直接让测试失败。
type fakeToolGateway struct {
	routes map[string]http.HandlerFunc
	seen   []string
}

// newToolsTestServer 建一个注册好本模块工具的 SDK server，和一个按路由分派的假主进程。
func newToolsTestServer(t *testing.T, routes map[string]http.HandlerFunc) (*mcp.ClientSession, *fakeToolGateway) {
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
	cs := connectTools(t, gw)
	return cs, fg
}

// connectTools 把工具注册到真实 SDK server 上，并通过内存传输接一个客户端。
// 这样入参校验、出参 schema 校验与 JSON 序列化都走 SDK 的真实路径。
func connectTools(t *testing.T, gw *Gateway) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	toolsSearch(srv, gw)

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

// callTool 调一个工具并把结构化输出解成 map，便于逐字段断言。
func callToolJSON(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (map[string]any, error) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return nil, err
	}
	if res.IsError {
		var parts []string
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				parts = append(parts, tc.Text)
			}
		}
		return nil, fmt.Errorf("tool error: %s", strings.Join(parts, " "))
	}
	return decodeForTest(t, res), nil
}

func TestToolsSearchRegisteredAll(t *testing.T) {
	cs := connectTools(t, &Gateway{})

	// 从客户端看到的就是模型看到的工具清单：名字、描述与参数说明都要到位。
	listed, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	got := map[string]*mcp.Tool{}
	for _, tool := range listed.Tools {
		got[tool.Name] = tool
	}
	want := []string{
		"search_conversations", "list_projects", "get_message", "export_session", "search_sessions",
		"search_knowledge_base", "list_kb_collections", "list_kb_documents", "query_usage",
	}
	require.Len(t, listed.Tools, len(want), "工具清单不能多也不能少")
	for _, name := range want {
		tool, ok := got[name]
		require.True(t, ok, "缺少工具 %s", name)
		require.NotEmpty(t, tool.Description, "%s 必须有英文描述", name)

		var schema map[string]any
		b, err := json.Marshal(tool.InputSchema)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(b, &schema))
		props, _ := schema["properties"].(map[string]any)
		for key, raw := range props {
			prop := raw.(map[string]any)
			require.NotEmpty(t, prop["description"], "%s.%s 的参数要有说明", name, key)
		}
	}

	// 能限定项目的工具都要暴露 project 参数。
	for _, name := range []string{"search_conversations", "search_sessions", "query_usage"} {
		b, _ := json.Marshal(got[name].InputSchema)
		var schema map[string]any
		require.NoError(t, json.Unmarshal(b, &schema))
		require.Contains(t, schema["properties"].(map[string]any), "project", "%s 应支持 project", name)
	}
}

func TestSearchConversationsTrimsFields(t *testing.T) {
	cs, fg := newToolsTestServer(t, map[string]http.HandlerFunc{
		"/api/rag/search": func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, http.MethodPost, r.Method)
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, "部署方式", body["q"])
			require.EqualValues(t, 10, body["limit"], "不传 limit 时默认 10")
			require.Equal(t, "sess-cur", body["exclude_session_id"])
			_, _ = w.Write([]byte(`{"mode":"hybrid","total":1,"results":[
				{"chunk_text":"我们决定用 A 方案部署","session_id":"s1","session_title":"部署讨论",
				 "message_id":42,"role":"user","project_path":"/p/a","backend":"claude",
				 "score":0.9,"chunk_id":7,"created_at":"2026-12-01T03:04:05Z"}]}`))
		},
	})

	out, err := callToolJSON(t, cs, "search_conversations", map[string]any{
		"query": "部署方式", "exclude_session_id": "sess-cur",
	})
	require.NoError(t, err)
	require.Equal(t, "hybrid", out["mode"])
	require.EqualValues(t, 1, out["count"])

	hits := out["hits"].([]any)
	hit := hits[0].(map[string]any)
	require.Equal(t, "s1", hit["session_id"])
	require.Equal(t, "部署讨论", hit["session_title"])
	require.EqualValues(t, 42, hit["message_id"])
	require.Equal(t, "我们决定用 A 方案部署", hit["passage"])
	require.Equal(t, "2026-12-01T03:04:05Z", hit["created_at"])
	// 内部字段与当前项目下的重复项目路径都不该出现。
	for _, k := range []string{"chunk_id", "score", "backend", "project"} {
		require.NotContains(t, hit, k, "不应下发内部字段 %s", k)
	}
	require.Equal(t, []string{"POST /api/rag/search"}, fg.seen)
}

func TestSearchConversationsProjectAllDropsCookie(t *testing.T) {
	var gotCookie bool
	cs, _ := newToolsTestServer(t, map[string]http.HandlerFunc{
		"/api/rag/search": func(w http.ResponseWriter, r *http.Request) {
			_, err := r.Cookie(ProjectCookieName())
			gotCookie = err == nil
			// 跨项目时两条来自不同项目，都要带上 project 以便模型区分。
			_, _ = w.Write([]byte(`{"mode":"fts","results":[
				{"chunk_text":"a","session_id":"s1","session_title":"t1","message_id":1,"role":"user","project_path":"/p/a"},
				{"chunk_text":"b","session_id":"s2","session_title":"t2","message_id":2,"role":"assistant","project_path":"/p/b"}]}`))
		},
	})

	out, err := callToolJSON(t, cs, "search_conversations", map[string]any{"query": "x", "project": "all"})
	require.NoError(t, err)
	require.False(t, gotCookie, "project=all 必须不带项目 cookie，主进程据此跨项目")
	hits := out["hits"].([]any)
	require.Equal(t, "/p/a", hits[0].(map[string]any)["project"])
	require.Equal(t, "/p/b", hits[1].(map[string]any)["project"])
}

func TestSearchConversationsEmptyQueryAndBackendError(t *testing.T) {
	cs, fg := newToolsTestServer(t, map[string]http.HandlerFunc{
		"/api/rag/search": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"RAGNotAvailable"}`))
		},
	})

	_, err := callToolJSON(t, cs, "search_conversations", map[string]any{"query": "x"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "not available", "503 要翻成模型能看懂的话")
	require.Contains(t, err.Error(), "RAGNotAvailable", "业务错误码要透传")

	before := len(fg.seen)
	_, err = callToolJSON(t, cs, "search_conversations", map[string]any{"query": "   "})
	require.Error(t, err)
	require.Contains(t, err.Error(), "query must not be empty")
	require.Len(t, fg.seen, before, "空查询不该打到主进程")
}

func TestSearchConversationsForbiddenNoProject(t *testing.T) {
	cs, _ := newToolsTestServer(t, map[string]http.HandlerFunc{
		"/api/rag/search": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"NoProjectSelected"}`))
		},
	})
	_, err := callToolJSON(t, cs, "search_conversations", map[string]any{"query": "x"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "list_projects", "没选项目时要指向补救动作")
}

func TestListProjects(t *testing.T) {
	cs, _ := newToolsTestServer(t, map[string]http.HandlerFunc{
		"/api/conversation-projects": func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, http.MethodGet, r.Method)
			_, _ = w.Write([]byte(`{"projects":[
				{"path":"/home/me/clawbench","session_count":12,"last_active_at":"2026-12-08 10:00:00","exists":true},
				{"path":"/tmp/old","session_count":3,"last_active_at":"2026-11-01 00:00:00","exists":false}]}`))
		},
	})
	out, err := callToolJSON(t, cs, "list_projects", nil)
	require.NoError(t, err)
	require.EqualValues(t, 2, out["count"])
	list := out["projects"].([]any)
	first := list[0].(map[string]any)
	require.Equal(t, "/home/me/clawbench", first["path"])
	require.Equal(t, "clawbench", first["name"], "目录名由路径推出")
	require.EqualValues(t, 12, first["session_count"])
	require.Equal(t, true, first["exists"])
	require.Equal(t, false, list[1].(map[string]any)["exists"])
}

func TestGetMessage(t *testing.T) {
	cs, fg := newToolsTestServer(t, map[string]http.HandlerFunc{
		"/api/rag/message": func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, "42", r.URL.Query().Get("id"))
			_, _ = w.Write([]byte(`{"id":42,"role":"assistant","content":"好的","sessionId":"s1",
				"projectPath":"/p","streaming":false,"indexed":true,"createdAt":"2026-12-01T03:04:05Z",
				"files":[{"path":"/p/a.png"}]}`))
		},
	})
	out, err := callToolJSON(t, cs, "get_message", map[string]any{"id": 42})
	require.NoError(t, err)
	require.EqualValues(t, 42, out["id"])
	require.Equal(t, "s1", out["session_id"])
	require.Equal(t, "好的", out["content"])
	require.Equal(t, []any{"/p/a.png"}, out["files"])
	for _, k := range []string{"streaming", "indexed", "projectPath"} {
		require.NotContains(t, out, k)
	}
	require.Equal(t, []string{"GET /api/rag/message"}, fg.seen)
}

func TestExportSession(t *testing.T) {
	cs, fg := newToolsTestServer(t, map[string]http.HandlerFunc{
		"/api/rag/session-export": func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, http.MethodPost, r.Method, "session-export 是 POST")
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, "s1", body["session_id"])
			// 导出文件写在当前项目里，项目 cookie 必须带着。
			_, err := r.Cookie(ProjectCookieName())
			require.NoError(t, err)
			_, _ = w.Write([]byte(`{"path":"/p/.clawbench/exports/s1.txt","message_count":184,"byte_size":3120445}`))
		},
	})
	out, err := callToolJSON(t, cs, "export_session", map[string]any{"session_id": "s1"})
	require.NoError(t, err)
	require.Equal(t, "/p/.clawbench/exports/s1.txt", out["path"])
	require.EqualValues(t, 184, out["message_count"])
	require.EqualValues(t, 3120445, out["byte_size"])
	// 会话内容不进上下文：回来的只有路径、规模与几条查找提示。
	require.Len(t, out, 4)
	hints := out["hints"].([]any)
	require.NotEmpty(t, hints)
	require.Contains(t, hints[1], "[message_id=", "提示里要有可直接照抄的 grep 记号")
	require.Contains(t, hints[2], "---- tool: ")
	require.Equal(t, []string{"POST /api/rag/session-export"}, fg.seen)

	before := len(fg.seen)
	_, err = callToolJSON(t, cs, "export_session", map[string]any{"session_id": "   "})
	require.Error(t, err)
	require.Contains(t, err.Error(), "session_id must not be empty")
	require.Len(t, fg.seen, before, "空 session_id 不该打到主进程")
}

func TestSearchSessionsEmptyQueryBrowsesRecent(t *testing.T) {
	cs, _ := newToolsTestServer(t, map[string]http.HandlerFunc{
		"/api/rag/session-search": func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, "", body["q"], "空查询要原样发空串，主进程据此走浏览态")
			require.Equal(t, "archived", body["archived"])
			require.Equal(t, "oldest", body["sort"])
			_, _ = w.Write([]byte(`{"mode":"recent","total":1,"sessions":[
				{"session_id":"s1","session_title":"上周的讨论","session_type":"chat","project_path":"/p",
				 "created_at":"2026-12-01T00:00:00Z","match_count":0,"chunks":[]}]}`))
		},
	})
	out, err := callToolJSON(t, cs, "search_sessions", map[string]any{
		"archived": "archived", "sort": "oldest",
	})
	require.NoError(t, err)
	hits := out["hits"].([]any)
	require.Len(t, hits, 1)
	require.Equal(t, "上周的讨论", hits[0].(map[string]any)["session_title"])
}

func TestSearchSessions(t *testing.T) {
	cs, _ := newToolsTestServer(t, map[string]http.HandlerFunc{
		"/api/rag/session-search": func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, http.MethodPost, r.Method, "session-search 是 POST，不是 GET")
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, "部署", body["q"])
			require.Equal(t, "chat", body["session_type"])
			_, _ = w.Write([]byte(`{"total":1,"sessions":[
				{"session_id":"s1","session_title":"部署讨论","session_type":"chat","project_path":"/p",
				 "created_at":"2026-12-01T00:00:00Z","match_count":2,"title_match":true,"title_only":false,
				 "chunks":[{"message_id":9,"role":"user","chunk_text":"用哪个方案","chunk_id":1,"score":1}]}]}`))
		},
	})
	out, err := callToolJSON(t, cs, "search_sessions", map[string]any{"query": "部署", "session_type": "chat"})
	require.NoError(t, err)
	hits := out["hits"].([]any)
	require.Len(t, hits, 1)
	hit := hits[0].(map[string]any)
	require.Equal(t, "部署讨论", hit["session_title"])
	require.EqualValues(t, 2, hit["match_count"])
	ps := hit["passages"].([]any)
	require.EqualValues(t, 9, ps[0].(map[string]any)["message_id"])
	require.Equal(t, "用哪个方案", ps[0].(map[string]any)["text"])
}

func TestSearchKnowledgeBase(t *testing.T) {
	cs, _ := newToolsTestServer(t, map[string]http.HandlerFunc{
		"/api/kb/search": func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, http.MethodPost, r.Method, "kb/search 是 POST")
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, "年假", body["q"])
			require.EqualValues(t, 8, body["limit"])
			require.Equal(t, []any{float64(3)}, body["collection_ids"])
			_, _ = w.Write([]byte(`{"mode":"hybrid","total":1,"results":[
				{"chunk_id":5,"document_id":7,"document_title":"员工手册.pdf","collection_id":3,
				 "collection_name":"制度","location":"p.12","chunk_text":"年假 15 天","score":0.8}]}`))
		},
	})
	out, err := callToolJSON(t, cs, "search_knowledge_base", map[string]any{"query": "年假", "collection_ids": []int{3}})
	require.NoError(t, err)
	hits := out["hits"].([]any)
	hit := hits[0].(map[string]any)
	require.Equal(t, "员工手册.pdf", hit["document_title"])
	require.Equal(t, "制度", hit["collection_name"])
	require.Equal(t, "p.12", hit["location"])
	require.Equal(t, "年假 15 天", hit["passage"])
	// document_id 要留着：模型拿它去 delete_kb_document / 引用统计；
	// 其余内部字段与分数不下发。
	require.EqualValues(t, 7, hit["document_id"])
	for _, k := range []string{"chunk_id", "collection_id", "score"} {
		require.NotContains(t, hit, k)
	}
}

func TestListKBCollectionsAndDocuments(t *testing.T) {
	cs, _ := newToolsTestServer(t, map[string]http.HandlerFunc{
		"/api/kb/collections": func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"collections":[
				{"id":3,"name":"制度","scope":"project","doc_count":4,"failed_count":1}]}`))
		},
		"/api/kb/documents": func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, "3", r.URL.Query().Get("collection_id"))
			_, _ = w.Write([]byte(`{"documents":[
				{"id":7,"title":"员工手册.pdf","status":"ready","chunk_count":30,"tags":"制度","size_bytes":100}]}`))
		},
	})

	cols, err := callToolJSON(t, cs, "list_kb_collections", nil)
	require.NoError(t, err)
	c := cols["collections"].([]any)[0].(map[string]any)
	require.EqualValues(t, 3, c["id"])
	require.Equal(t, "制度", c["name"])
	require.EqualValues(t, 1, c["failed_count"])

	docs, err := callToolJSON(t, cs, "list_kb_documents", map[string]any{"collection_id": 3})
	require.NoError(t, err)
	d := docs["documents"].([]any)[0].(map[string]any)
	require.Equal(t, "员工手册.pdf", d["title"])
	require.EqualValues(t, 30, d["chunk_count"])
	require.NotContains(t, d, "size_bytes", "内部字段不下发")

	_, err = callToolJSON(t, cs, "list_kb_documents", map[string]any{"collection_id": 0})
	require.Error(t, err)
	require.Contains(t, err.Error(), "list_kb_collections")
}

func TestQueryUsageParamsAndTrim(t *testing.T) {
	cs, _ := newToolsTestServer(t, map[string]http.HandlerFunc{
		"/api/usage/stats": func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			require.Equal(t, "2026-12-01T00:00:00Z", q.Get("start"))
			require.Equal(t, "2026-12-08T00:00:00Z", q.Get("end"), "until=12-07 要含整天，即次日起")
			require.Equal(t, "all", q.Get("scope"))
			require.Equal(t, []string{"project", "model"}, q["dims"])
			require.Contains(t, q["metrics"], "total")
			_, _ = w.Write([]byte(`{"totals":{"input":100,"output":50,"total":150,"credit":1.5,"costUsd":0.02,"messageCnt":3,"durationMs":9},
				"rows":[{"key":{"project":"/p/a","model":"m1"},"input":100,"output":50,"total":150,"credit":1.5,"costUsd":0.02,"messageCnt":3}]}`))
		},
	})
	out, err := callToolJSON(t, cs, "query_usage", map[string]any{
		"since": "2026-12-01", "until": "2026-12-07", "project": "all", "group_by": "project, model",
	})
	require.NoError(t, err)
	require.Equal(t, "all", out["scope"])
	totals := out["totals"].(map[string]any)
	require.EqualValues(t, 150, totals["total_tokens"])
	require.NotContains(t, totals, "durationMs", "内部字段不下发")
	rows := out["rows"].([]any)
	require.Equal(t, "/p/a", rows[0].(map[string]any)["group"].(map[string]any)["project"])
}

func TestQueryUsageWithoutGroupByOmitsRows(t *testing.T) {
	cs, _ := newToolsTestServer(t, map[string]http.HandlerFunc{
		"/api/usage/stats": func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			require.Equal(t, "project", q.Get("scope"))
			require.NotEmpty(t, q["dims"], "接口要求 dims 必填")
			_, _ = w.Write([]byte(`{"totals":{"total":10},"rows":[{"key":{"backend":"b"},"total":10}]}`))
		},
	})
	out, err := callToolJSON(t, cs, "query_usage", map[string]any{"since": "2026-12-01", "until": "2026-12-02"})
	require.NoError(t, err)
	require.NotContains(t, out, "rows", "没要分组就不下发明细行")
	require.EqualValues(t, 10, out["totals"].(map[string]any)["total_tokens"])
}

func TestQueryUsageValidation(t *testing.T) {
	cs, fg := newToolsTestServer(t, map[string]http.HandlerFunc{})
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"bad since", map[string]any{"since": "last week", "until": "2026-12-07"}, "since"},
		{"bad until", map[string]any{"since": "2026-12-01", "until": "07/12/2026"}, "until"},
		{"reversed", map[string]any{"since": "2026-12-08", "until": "2026-12-07"}, "later"},
		{"bad dim", map[string]any{"since": "2026-12-01", "until": "2026-12-07", "group_by": "country"}, "group_by"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := callToolJSON(t, cs, "query_usage", tc.args)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}
	require.Empty(t, fg.seen, "参数不合法时不该打到主进程")
}

func TestErrFromGatewayMapping(t *testing.T) {
	require.EqualError(t, errFromGateway(plainErr{}), "plain")
	require.Contains(t, errFromGateway(&GatewayError{Status: http.StatusNotFound, Message: "MessageNotFound"}).Error(), "not found")
	require.Contains(t, errFromGateway(&GatewayError{Status: http.StatusBadRequest, Message: "InvalidRequestBody"}).Error(), "rejected")
	require.Contains(t, errFromGateway(&GatewayError{Status: http.StatusForbidden, Message: "AccessDenied"}).Error(), "access denied")
}

type plainErr struct{}

func (plainErr) Error() string { return "plain" }
