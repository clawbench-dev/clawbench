package mcpserver

import (
	"context"
	"net/http"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// newAgentConfigSession 注册专家工具与「专家相关全局配置」工具。
func newAgentConfigSession(t *testing.T, host *agentHost) *mcp.ClientSession {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, WriteTokenFile(dir, host.srv.URL, "tok-agent"))
	gw := NewGateway(host.srv.URL, dir, "", "")

	srv := mcp.NewServer(&mcp.Implementation{Name: "clawbench", Version: "test"}, nil)
	toolsAgent(srv, gw)
	toolsAgentConfig(srv, gw)

	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	go func() { _ = srv.Run(ctx, st) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// harnessPayload 是假主进程的 GET /api/harnesses 响应：框架级工具预算在这里。
func harnessPayload() map[string]any {
	return map[string]any{
		"harnesses": []any{
			map[string]any{
				"id": "codebuddy", "name": "CodeBuddy",
				"toolBudgets": map[string]any{"maxRounds": 5, "maxParallelSubagents": 3},
			},
		},
	}
}

// TestGetAgent_ShowsSkillsToolPolicyAndProvider 确认详情把新增的几块如实带出。
func TestGetAgent_ShowsSkillsToolPolicyAndProvider(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		switch {
		case method == http.MethodGet && path == "/api/agents":
			return agentListPayload()
		case method == http.MethodGet && path == "/api/harnesses":
			return harnessPayload()
		}
		return nil
	}
	session := newAgentSession(t, host)

	out := callOK(t, session, "get_agent", map[string]any{"agent_id": "codebuddy"})
	require.Equal(t, []any{"deploy", "review"}, out["skillAllow"])
	policy := out["toolPolicy"].(map[string]any)
	require.Equal(t, []any{"fs.read"}, policy["allow"])
	require.Equal(t, true, policy["restrictToWorkDir"])
	budgets := policy["toolBudgets"].(map[string]any)
	require.EqualValues(t, 5, budgets["maxRounds"], "预算来自智能体运行框架，不是专家行")
	require.EqualValues(t, 3, budgets["maxParallelSubagents"])
	require.EqualValues(t, 7, out["providerId"])
	require.Equal(t, "bottts", out["avatarStyle"])
	require.Equal(t, true, out["hasAvatar"])
	require.NotContains(t, out, "avatar", "头像原图不返回")
}

func TestUpdateAgent_NewFieldsReachPatch(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		switch {
		case method == http.MethodGet && path == "/api/agents":
			return agentListPayload()
		case method == http.MethodPatch && path == "/api/agents":
			return map[string]any{"id": "codebuddy", "name": "CB", "backend": "codebuddy"}
		}
		return nil
	}
	session := newAgentSession(t, host)

	callOK(t, session, "update_agent", map[string]any{
		"agent_id":       "codebuddy",
		"skill_allow":    []any{},
		"skill_unpicked": []any{"scanned-skill"},
		"provider_id":    0,
		"avatar":         "",
	})
	calls := host.callsFor(http.MethodPatch, "/api/agents")
	require.Len(t, calls, 1)
	body := calls[0].Body
	require.Equal(t, []any{}, body["skill_allow"], "空数组是合法值（什么都没显式勾）")
	require.Equal(t, []any{"scanned-skill"}, body["skill_unpicked"], "显式取消的技能名也要透传")
	require.Contains(t, body, "provider_id", "解绑也要显式发 null")
	require.Nil(t, body["provider_id"])
	require.Equal(t, "", body["avatar"])
}

// TestUpdateAgent_ToolPolicyMergesCurrent 是关键回归：只改 allow 不能把沙箱
// 开关清零。
func TestUpdateAgent_ToolPolicyMergesCurrent(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, body map[string]any) any {
		switch {
		case method == http.MethodGet && path == "/api/agents":
			return agentListPayload()
		case method == http.MethodGet && path == "/api/harnesses":
			return harnessPayload()
		case method == http.MethodPatch && path == "/api/agents":
			return map[string]any{"id": "codebuddy", "name": "CB", "backend": "codebuddy", "harnessId": "codebuddy", "toolPolicy": body["tool_policy"]}
		}
		return nil
	}
	session := newAgentSession(t, host)

	out := callOK(t, session, "update_agent", map[string]any{
		"agent_id": "codebuddy",
		"tool_policy": map[string]any{
			"allow": []any{"fs.read", "exec"},
		},
	})
	// 返回值也带上合并后的授权，模型不用再 get_agent 就能确认。
	policyOut := out["agent"].(map[string]any)["toolPolicy"].(map[string]any)
	require.EqualValues(t, 5, policyOut["toolBudgets"].(map[string]any)["maxRounds"])
	calls := host.callsFor(http.MethodPatch, "/api/agents")
	require.Len(t, calls, 1)
	policy := calls[0].Body["tool_policy"].(map[string]any)
	require.Equal(t, []any{"fs.read", "exec"}, policy["allow"])
	require.Equal(t, true, policy["restrictToWorkDir"], "没传的沙箱开关必须沿用当前值")
	require.NotContains(t, policy, "maxRounds", "预算不在专家这一层了")
}

// TestUpdateAgent_ToolBudgetsGoToTheHarness 确认预算写到框架上（同一框架下所有
// 专家共用），只传了的字段合并，其余沿用当前值。
func TestUpdateAgent_ToolBudgetsGoToTheHarness(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, body map[string]any) any {
		switch {
		case method == http.MethodGet && path == "/api/agents":
			return agentListPayload()
		case method == http.MethodGet && path == "/api/harnesses":
			return harnessPayload()
		case method == http.MethodPatch && path == "/api/harnesses":
			return map[string]any{"harness": map[string]any{"id": "codebuddy"}}
		case method == http.MethodPatch && path == "/api/agents":
			return map[string]any{"id": "codebuddy", "name": "CB", "backend": "codebuddy", "harnessId": "codebuddy"}
		}
		return nil
	}
	session := newAgentSession(t, host)

	callOK(t, session, "update_agent", map[string]any{
		"agent_id":     "codebuddy",
		"tool_budgets": map[string]any{"maxToolCalls": 40},
	})
	hCalls := host.callsFor(http.MethodPatch, "/api/harnesses")
	require.Len(t, hCalls, 1)
	require.Equal(t, "codebuddy", hCalls[0].Body["id"])
	budgets := hCalls[0].Body["tool_budgets"].(map[string]any)
	require.EqualValues(t, 40, budgets["maxToolCalls"])
	require.EqualValues(t, 5, budgets["maxRounds"], "没传的预算沿用框架当前值")
	require.EqualValues(t, 3, budgets["maxParallelSubagents"])
	// 预算不进专家 PATCH body；只改预算时连专家 PATCH 都不发。
	aCalls := host.callsFor(http.MethodPatch, "/api/agents")
	require.Empty(t, aCalls, "预算只写框架，不该再改专家行")
}

func TestUpdateAgent_ToolPolicyRejectsUnknownCapability(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		if method == http.MethodGet && path == "/api/agents" {
			return agentListPayload()
		}
		return nil
	}
	session := newAgentSession(t, host)

	msg := callErr(t, session, "update_agent", map[string]any{
		"agent_id":    "codebuddy",
		"tool_policy": map[string]any{"allow": []any{"root"}},
	})
	require.Contains(t, msg, "tool_policy.allow")
	require.Empty(t, host.callsFor(http.MethodPatch, "/api/agents"))
}

func TestUpdateAgent_RejectsBadAvatar(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		if method == http.MethodGet && path == "/api/agents" {
			return agentListPayload()
		}
		return nil
	}
	session := newAgentSession(t, host)

	msg := callErr(t, session, "update_agent", map[string]any{
		"agent_id": "codebuddy",
		"avatar":   "not-an-image",
	})
	require.Contains(t, msg, "avatar")
	require.Empty(t, host.callsFor(http.MethodPatch, "/api/agents"))
}

func TestSetDefaultAgent(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		switch {
		case method == http.MethodGet && path == "/api/agents":
			return agentListPayload()
		case method == http.MethodPatch && path == "/api/config":
			return map[string]any{"needs_restart": false}
		}
		return nil
	}
	session := newAgentConfigSession(t, host)

	out := callOK(t, session, "set_default_agent", map[string]any{"agent_id": "mine"})
	require.Equal(t, "mine", out["default_agent"])

	calls := host.callsFor(http.MethodPatch, "/api/config")
	require.Len(t, calls, 1)
	require.Equal(t, []string{"default_agent"}, keysOf(calls[0].Body))
	require.Equal(t, "mine", calls[0].Body["default_agent"])
}

func TestSetDefaultAgentUnknownID(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		if method == http.MethodGet && path == "/api/agents" {
			return agentListPayload()
		}
		return nil
	}
	session := newAgentConfigSession(t, host)

	msg := callErr(t, session, "set_default_agent", map[string]any{"agent_id": "ghost"})
	require.Contains(t, msg, "ghost")
	require.Empty(t, host.callsFor(http.MethodPatch, "/api/config"))
}

func TestRefreshAgentModels(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		switch {
		case method == http.MethodGet && path == "/api/agents":
			return agentListPayload()
		case method == http.MethodPost && path == "/api/harnesses/codebuddy/refresh-models":
			return map[string]any{"models": []any{
				map[string]any{"id": "gpt-5"}, map[string]any{"id": "claude-4"},
			}}
		}
		return nil
	}
	session := newAgentConfigSession(t, host)

	out := callOK(t, session, "refresh_agent_models", map[string]any{"agent_id": "codebuddy"})
	require.Equal(t, []any{"gpt-5", "claude-4"}, out["models"])
	require.EqualValues(t, 2, out["count"])
}

func TestListModelProviders(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		if method == http.MethodGet && path == "/api/providers" {
			return map[string]any{"providers": []any{
				map[string]any{
					"id": 7, "name": "MiniMax", "protocol": "anthropic", "baseUrl": "https://api.example.com",
					"models": []any{"abab6"}, "hasKey": true, "agentCount": 2,
				},
			}}
		}
		return nil
	}
	session := newAgentConfigSession(t, host)

	out := callOK(t, session, "list_model_providers", nil)
	providers := out["providers"].([]any)
	require.Len(t, providers, 1)
	p := providers[0].(map[string]any)
	require.EqualValues(t, 7, p["id"])
	require.Equal(t, true, p["hasKey"])
	require.NotContains(t, p, "apiKey", "密钥永不返回")
}
