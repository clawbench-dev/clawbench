package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// recordedCall 是假主进程收到的一次请求。
type recordedCall struct {
	Method string
	Path   string
	Body   map[string]any
}

// agentHost 起一个假主进程：记录每个请求，按 path+method 交给 handler 作答。
// handler 返回 nil 表示「不关心，回 {}」。
type agentHost struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	calls  []recordedCall
	handle func(method, path string, body map[string]any) any
}

func newAgentHost(t *testing.T) *agentHost {
	t.Helper()
	h := &agentHost{t: t}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if len(raw) > 0 {
			require.NoError(h.t, json.Unmarshal(raw, &body))
		}
		h.mu.Lock()
		h.calls = append(h.calls, recordedCall{Method: r.Method, Path: r.URL.Path, Body: body})
		h.mu.Unlock()
		var out any = map[string]any{}
		if h.handle != nil {
			if v := h.handle(r.Method, r.URL.Path, body); v != nil {
				out = v
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(h.srv.Close)
	return h
}

// callsFor 返回满足条件的调用。
func (h *agentHost) callsFor(method, path string) []recordedCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []recordedCall
	for _, c := range h.calls {
		if c.Method == method && c.Path == path {
			out = append(out, c)
		}
	}
	return out
}

// newAgentSession 起 MCP 客户端，接到假主进程上，返回 session。
func newAgentSession(t *testing.T, host *agentHost) *mcp.ClientSession {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, WriteTokenFile(dir, host.srv.URL, "tok-agent"))
	gw := NewGateway(host.srv.URL, dir, "", "")

	srv := mcp.NewServer(&mcp.Implementation{Name: "clawbench", Version: "test"}, nil)
	toolsAgent(srv, gw)

	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	go func() { _ = srv.Run(ctx, st) }()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// callOK 调工具并要求成功，返回结构化结果（JSON）。
func callOK(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	require.False(t, res.IsError, "%s 不应失败: %v", name, res.Content)
	return decodeForTest(t, res)
}

// callErr 调工具并要求返回错误；返回错误正文文本。
func callErr(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	require.True(t, res.IsError, "%s 应当失败", name)
	raw, _ := json.Marshal(res.Content)
	return string(raw)
}

// agentListPayload 是假主进程的 GET /api/agents 响应。
func agentListPayload() map[string]any {
	return map[string]any{
		"agents": []any{
			map[string]any{
				"id": "codebuddy", "name": "CodeBuddy", "backend": "codebuddy",
				"harnessId": "codebuddy",
				"transport": "acp-stdio", "acpCommand": "codebuddy --acp",
				"preferredModel": "gpt-5",
				"models":         []any{map[string]any{"id": "gpt-5"}, map[string]any{"id": "claude-4"}},
				"disabled":       false,
				"skillAllow":     []any{"deploy", "review"},
				"toolPolicy":     map[string]any{"allow": []any{"fs.read"}, "maxRounds": 5, "restrictToWorkDir": true},
				"providerId":     7,
				"avatarStyle":    "bottts",
				"avatar":         "<svg></svg>",
			},
			map[string]any{
				"id": "mine", "name": "My Trae", "backend": "custom-acp",
				"harnessId": "custom-acp-1",
				"transport": "acp-stdio", "acpCommand": "trae acp",
				"models":   []any{},
				"disabled": true,
			},
		},
		"defaultAgent": "codebuddy",
		"acpStates":    map[string]any{},
	}
}

// TestListAgents_TrimsToSummary 确认列表只给精简字段，不倒整个配置。
func TestListAgents_TrimsToSummary(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		require.Equal(t, http.MethodGet, method)
		require.Equal(t, "/api/agents", path)
		return agentListPayload()
	}
	session := newAgentSession(t, host)

	out := callOK(t, session, "list_agents", nil)
	require.Equal(t, "codebuddy", out["defaultAgent"])
	agents, ok := out["agents"].([]any)
	require.True(t, ok)
	require.Len(t, agents, 2)

	first, _ := agents[0].(map[string]any)
	require.Equal(t, "codebuddy", first["id"])
	require.Equal(t, "codebuddy", first["backend"])
	require.Equal(t, []any{"gpt-5", "claude-4"}, first["models"])
	// 精简：不倒出命令、系统提示词、头像之类。
	require.NotContains(t, first, "acpCommand")
	require.NotContains(t, first, "customSystemPrompt")

	second, _ := agents[1].(map[string]any)
	require.Equal(t, true, second["disabled"], "停用状态要如实给出")
}

// TestGetAgent_ByIDAndNotFound 覆盖按 id 取详情与找不到时的可读报错。
func TestGetAgent_ByIDAndNotFound(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		if method == http.MethodGet && path == "/api/agents" {
			return agentListPayload()
		}
		return nil
	}
	session := newAgentSession(t, host)

	detail := callOK(t, session, "get_agent", map[string]any{"agent_id": "mine"})
	require.Equal(t, "My Trae", detail["name"])
	require.Equal(t, "trae acp", detail["acpCommand"])
	require.Equal(t, "acp-stdio", detail["transport"])
	require.Equal(t, false, detail["default"], "mine 不是默认智能体")
	require.Equal(t, true, detail["disabled"])

	def := callOK(t, session, "get_agent", map[string]any{"agent_id": "codebuddy"})
	require.Equal(t, true, def["default"])

	msg := callErr(t, session, "get_agent", map[string]any{"agent_id": "ghost"})
	require.Contains(t, msg, "ghost")
	require.Contains(t, msg, "list_agents")
}

// TestCreateAgent_CloneShape 确认克隆形态发 source_id + name、不带 acp_command。
func TestCreateAgent_CloneShape(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, body map[string]any) any {
		if method == http.MethodPost && path == "/api/agents" {
			return map[string]any{
				"id": "codebuddy-2", "name": body["name"], "backend": "codebuddy",
				"models": []any{map[string]any{"id": "gpt-5"}},
			}
		}
		return nil
	}
	session := newAgentSession(t, host)

	out := callOK(t, session, "create_agent", map[string]any{
		"name": "CodeBuddy 副本", "source_id": "codebuddy",
	})
	require.Equal(t, "codebuddy-2", out["agent"].(map[string]any)["id"])
	require.Contains(t, out["nextStep"], "self_test_agent", "返回值必须要求模型去自检")

	calls := host.callsFor(http.MethodPost, "/api/agents")
	require.Len(t, calls, 1)
	require.Equal(t, "codebuddy", calls[0].Body["source_id"])
	require.Equal(t, "CodeBuddy 副本", calls[0].Body["name"])
	require.NotContains(t, calls[0].Body, "acp_command", "克隆形态不能带 acp_command")
	require.NotContains(t, calls[0].Body, "backend", "后端由服务端决定，不能传")
}

// TestCreateAgent_CustomACPShape 确认自定义 ACP 形态发 name + acp_command、不带 source_id。
func TestCreateAgent_CustomACPShape(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, body map[string]any) any {
		if method == http.MethodPost && path == "/api/agents" {
			return map[string]any{
				"id": "trae", "name": body["name"], "backend": "custom-acp",
				"acpCommand": body["acp_command"], "models": []any{},
			}
		}
		return nil
	}
	session := newAgentSession(t, host)

	out := callOK(t, session, "create_agent", map[string]any{
		"name": "Trae", "acp_command": "trae acp",
	})
	agent := out["agent"].(map[string]any)
	require.Equal(t, "trae", agent["id"])
	require.Equal(t, "custom-acp", agent["backend"])

	calls := host.callsFor(http.MethodPost, "/api/agents")
	require.Len(t, calls, 1)
	require.Equal(t, "trae acp", calls[0].Body["acp_command"])
	require.Equal(t, "Trae", calls[0].Body["name"])
	require.NotContains(t, calls[0].Body, "source_id", "自定义形态不能带 source_id")
}

// TestCreateAgent_ShapeMustBeUnambiguous 确认两种形态都不给或都给时本地就拒绝，不发请求。
func TestCreateAgent_ShapeMustBeUnambiguous(t *testing.T) {
	host := newAgentHost(t)
	session := newAgentSession(t, host)

	msg := callErr(t, session, "create_agent", map[string]any{"name": "X"})
	require.Contains(t, msg, "source_id")
	require.Contains(t, msg, "acp_command")

	callErr(t, session, "create_agent", map[string]any{
		"name": "X", "source_id": "codebuddy", "acp_command": "trae acp",
	})

	callErr(t, session, "create_agent", map[string]any{"name": "  "})

	require.Empty(t, host.callsFor(http.MethodPost, "/api/agents"), "意图不明时不应请求主进程")
}

// TestUpdateAgent_PatchBodyAndFields 确认 PATCH 走对路径、只带传了的字段。
func TestUpdateAgent_PatchBodyAndFields(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		if method == http.MethodPatch && path == "/api/agents" {
			return map[string]any{"id": "codebuddy", "name": "CB", "backend": "codebuddy"}
		}
		return nil
	}
	session := newAgentSession(t, host)

	callOK(t, session, "update_agent", map[string]any{
		"agent_id": "codebuddy", "name": "CB", "disabled": true, "preferred_model": "gpt-5",
	})
	calls := host.callsFor(http.MethodPatch, "/api/agents")
	require.Len(t, calls, 1)
	require.Equal(t, "codebuddy", calls[0].Body["id"])
	require.Equal(t, "CB", calls[0].Body["name"])
	require.Equal(t, true, calls[0].Body["disabled"])
	require.Equal(t, "gpt-5", calls[0].Body["preferred_model"])
	// 没传的字段不能带进 body，否则零值会覆盖原值。
	require.NotContains(t, calls[0].Body, "specialty")
	require.NotContains(t, calls[0].Body, "project_scope")
	require.NotContains(t, calls[0].Body, "sort_order")

	// false 也是显式值，要能传出去（指针区分「没传」与「传了 false」）。
	callOK(t, session, "update_agent", map[string]any{"agent_id": "codebuddy", "disabled": false})
	calls = host.callsFor(http.MethodPatch, "/api/agents")
	require.Len(t, calls, 2)
	require.Equal(t, false, calls[1].Body["disabled"])
}

// TestUpdateAgent_RejectsEmptyPatch 确认没有可改字段时不发请求。
func TestUpdateAgent_RejectsEmptyPatch(t *testing.T) {
	host := newAgentHost(t)
	session := newAgentSession(t, host)

	msg := callErr(t, session, "update_agent", map[string]any{"agent_id": "codebuddy"})
	require.Contains(t, msg, "没有要修改的字段")
	require.Empty(t, host.callsFor(http.MethodPatch, "/api/agents"))
}

// TestDeleteAgent_SendsDeleteWithBody 确认删除走 DELETE 且 id 在请求体里。
func TestDeleteAgent_SendsDeleteWithBody(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		if method == http.MethodDelete && path == "/api/agents" {
			return map[string]any{
				"deleted": "mine", "sessions": 3, "tasks": 1, "groups": 2,
				"replacementAgentId": "codebuddy", "replacementName": "CodeBuddy",
			}
		}
		return nil
	}
	session := newAgentSession(t, host)

	out := callOK(t, session, "delete_agent", map[string]any{"agent_id": "mine"})
	require.Equal(t, "mine", out["deleted"])
	require.Equal(t, float64(3), out["sessions"])
	require.Equal(t, "CodeBuddy", out["replacementName"])

	calls := host.callsFor(http.MethodDelete, "/api/agents")
	require.Len(t, calls, 1)
	require.Equal(t, "mine", calls[0].Body["id"], "DELETE 的 id 在 body 里")

	// 没有 id 时本地就拒绝。
	callErr(t, session, "delete_agent", map[string]any{"agent_id": ""})
	require.Len(t, host.callsFor(http.MethodDelete, "/api/agents"), 1)
}

// TestSelfTests_HitCorrectPaths 确认两个自检走各自的路径、都是空 body 的 POST。
func TestSelfTests_HitCorrectPaths(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		switch {
		case method == http.MethodPost && path == "/api/agents/codebuddy/self-test":
			return map[string]any{
				"agentId": "codebuddy", "ok": false, "passed": 2, "failed": 1, "warned": 1,
				"checks": []any{
					map[string]any{"key": "acp_command", "status": "fail", "detail": "executable not found: codebuddy"},
					map[string]any{"key": "models", "status": "warn", "detail": "none reported yet"},
				},
			}
		case method == http.MethodPost && path == "/api/agents/codebuddy/self-test-deep":
			return map[string]any{
				"ok": true,
				"deep": map[string]any{
					"reply": "OK", "transport": "acp-stdio", "stopReason": "end_turn", "durationMs": 1234,
				},
				"static": map[string]any{"agentId": "codebuddy", "ok": true, "checks": []any{}},
			}
		}
		return nil
	}
	session := newAgentSession(t, host)

	static := callOK(t, session, "self_test_agent", map[string]any{"agent_id": "codebuddy"})
	require.Equal(t, false, static["ok"])
	require.Equal(t, float64(1), static["failed"])
	checks := static["checks"].([]any)
	require.Len(t, checks, 2)
	first := checks[0].(map[string]any)
	require.Equal(t, "fail", first["status"])
	require.Contains(t, first["detail"], "executable not found")

	deep := callOK(t, session, "deep_self_test_agent", map[string]any{"agent_id": "codebuddy"})
	require.Equal(t, true, deep["ok"])
	deepPayload := deep["deep"].(map[string]any)
	require.Equal(t, "OK", deepPayload["reply"])
	require.Equal(t, "acp-stdio", deepPayload["transport"])

	require.Len(t, host.callsFor(http.MethodPost, "/api/agents/codebuddy/self-test"), 1)
	require.Len(t, host.callsFor(http.MethodPost, "/api/agents/codebuddy/self-test-deep"), 1)
}

// TestSelfTest_DeepRefusalIsReadable 确认深度自检被拒时 ok=false 与 error 原样透出。
func TestSelfTest_DeepRefusalIsReadable(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		if method == http.MethodPost && path == "/api/agents/x/self-test-deep" {
			return map[string]any{
				"ok":     false,
				"error":  "The configuration checks failed; fix them before running a real turn.",
				"static": map[string]any{"agentId": "x", "ok": false, "failed": 1, "checks": []any{}},
			}
		}
		return nil
	}
	session := newAgentSession(t, host)
	out := callOK(t, session, "deep_self_test_agent", map[string]any{"agent_id": "x"})
	require.Equal(t, false, out["ok"])
	require.Contains(t, out["error"], "configuration checks failed")
}

// TestAgentTools_BackendErrorIsReadable 确认主进程 4xx 的业务错误文本可读，且不含令牌。
func TestAgentTools_BackendErrorIsReadable(t *testing.T) {
	host := newAgentHost(t)
	host.handle = nil
	host.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = fmt.Fprint(w, `{"error":"This agent has a conversation running; stop it before deleting","code":409,"msgKey":"AgentHasRunningSessions"}`)
	})
	session := newAgentSession(t, host)

	msg := callErr(t, session, "delete_agent", map[string]any{"agent_id": "busy"})
	require.Contains(t, msg, "409")
	require.Contains(t, msg, "conversation running")
	require.NotContains(t, msg, "tok-agent", "令牌绝不能出现在错误信息里")
}

// TestAgentTools_Registered 确认七个工具都注册上了。
func TestAgentTools_Registered(t *testing.T) {
	host := newAgentHost(t)
	session := newAgentSession(t, host)

	tools, err := session.ListTools(context.Background(), nil)
	require.NoError(t, err)
	names := make(map[string]bool, len(tools.Tools))
	for _, tool := range tools.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{
		"list_agents", "get_agent", "create_agent", "update_agent",
		"delete_agent", "self_test_agent", "deep_self_test_agent",
	} {
		require.True(t, names[want], "缺少工具 %s", want)
	}
}

// TestCreateAgent_DescriptionRequiresSelfTest 确认描述里写明了「创建后必须自检」，
// 这是「建好了但跑不起来」不被报成成功的关键，不能用返回值代替。
func TestCreateAgent_DescriptionRequiresSelfTest(t *testing.T) {
	host := newAgentHost(t)
	session := newAgentSession(t, host)

	tools, err := session.ListTools(context.Background(), nil)
	require.NoError(t, err)
	for _, tool := range tools.Tools {
		if tool.Name != "create_agent" {
			continue
		}
		require.Contains(t, tool.Description, "self_test_agent")
		require.Contains(t, tool.Description, "never claim success")
		return
	}
	t.Fatal("create_agent 未注册")
}
