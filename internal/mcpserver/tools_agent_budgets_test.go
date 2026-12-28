package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// 工具预算搬到框架层之后的错误分支：拿不到专家、专家没有框架、框架查不到、
// 预算填了负数。这些都是「写错不会报错、只会静默把预算丢掉」的路径。

// TestUpdateAgent_ToolBudgetsMissingHarness：专家行没有 harnessId 时要明确
// 报错，不能把预算丢进某个空 id 的 PATCH。
func TestUpdateAgent_ToolBudgetsMissingHarness(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		switch {
		case method == http.MethodGet && path == "/api/agents":
			return map[string]any{
				"agents": []any{map[string]any{
					"id": "solo", "name": "Solo", "backend": "custom-acp", "harnessId": "",
				}},
				"defaultAgent": "solo",
			}
		case method == http.MethodGet && path == "/api/harnesses":
			return map[string]any{"harnesses": []any{}}
		}
		return nil
	}
	session := newAgentSession(t, host)

	msg := callErr(t, session, "update_agent", map[string]any{
		"agent_id":     "solo",
		"tool_budgets": map[string]any{"maxRounds": 5},
	})
	require.Contains(t, msg, "没有智能体运行框架")
	require.Empty(t, host.callsFor(http.MethodPatch, "/api/harnesses"))
}

// TestUpdateAgent_ToolBudgetsHarnessNotFound：专家指向的框架不在列表里时报
// 「找不到」，而不是静默跳过。
func TestUpdateAgent_ToolBudgetsHarnessNotFound(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		switch {
		case method == http.MethodGet && path == "/api/agents":
			return map[string]any{
				"agents": []any{map[string]any{
					"id": "codebuddy", "name": "CB", "backend": "codebuddy", "harnessId": "ghost",
				}},
				"defaultAgent": "codebuddy",
			}
		case method == http.MethodGet && path == "/api/harnesses":
			return map[string]any{"harnesses": []any{}}
		}
		return nil
	}
	session := newAgentSession(t, host)

	msg := callErr(t, session, "update_agent", map[string]any{
		"agent_id":     "codebuddy",
		"tool_budgets": map[string]any{"maxRounds": 5},
	})
	require.Contains(t, msg, "ghost")
}

// TestUpdateAgent_ToolBudgetsNegativeRejected：负数预算是非法输入，拒绝且
// 不发任何 PATCH。
func TestUpdateAgent_ToolBudgetsNegativeRejected(t *testing.T) {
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

	msg := callErr(t, session, "update_agent", map[string]any{
		"agent_id":     "codebuddy",
		"tool_budgets": map[string]any{"maxRounds": -1},
	})
	require.Contains(t, msg, "maxRounds")
	require.Empty(t, host.callsFor(http.MethodPatch, "/api/harnesses"))
	require.Empty(t, host.callsFor(http.MethodPatch, "/api/agents"))
}

// TestUpdateAgent_ToolPolicyRestrictToWorkDirCanBeTurnedOff：只改沙箱开关时
// 其余字段沿用当前值，开关本身能被显式设成 false（零值不能当成「没传」）。
func TestUpdateAgent_ToolPolicyRestrictToWorkDirCanBeTurnedOff(t *testing.T) {
	host := newAgentHost(t)
	host.handle = func(method, path string, _ map[string]any) any {
		switch {
		case method == http.MethodGet && path == "/api/agents":
			return agentListPayload()
		case method == http.MethodGet && path == "/api/harnesses":
			return harnessPayload()
		case method == http.MethodPatch && path == "/api/agents":
			return map[string]any{"id": "codebuddy", "name": "CB", "backend": "codebuddy", "harnessId": "codebuddy"}
		}
		return nil
	}
	session := newAgentSession(t, host)

	callOK(t, session, "update_agent", map[string]any{
		"agent_id":    "codebuddy",
		"tool_policy": map[string]any{"restrictToWorkDir": false},
	})
	aCalls := host.callsFor(http.MethodPatch, "/api/agents")
	require.Len(t, aCalls, 1)
	policy := aCalls[0].Body["tool_policy"].(map[string]any)
	require.Equal(t, false, policy["restrictToWorkDir"])
	// 没传的 allow 沿用当前值（agentListPayload 里是 ["fs.read"]）。
	require.Equal(t, []any{"fs.read"}, policy["allow"])
}

// TestBrowserExtraToolsErrorsPropagate：cookies / network_requests /
// network_request 三个新工具在网关报错时要把错误交回去，而不是吞掉。
func TestBrowserExtraToolsErrorsPropagate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"BrowserDisabled"}`, http.StatusConflict)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	require.NoError(t, WriteTokenFile(dir, srv.URL, "tok"))
	session := connectBrowser(t, NewGateway(srv.URL, dir, "", ""))

	for _, name := range []string{"browser_cookies", "browser_network_requests"} {
		res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: map[string]any{}})
		require.NoError(t, err, name)
		require.True(t, res.IsError, name+" 网关 409 必须变成工具失败结果")
		body, _ := json.Marshal(res.Content)
		require.Contains(t, string(body), "409", name)
	}
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "browser_network_request", Arguments: map[string]any{"index": 0},
	})
	require.NoError(t, err)
	require.True(t, res.IsError)
	body, _ := json.Marshal(res.Content)
	require.Contains(t, string(body), "409")
}
