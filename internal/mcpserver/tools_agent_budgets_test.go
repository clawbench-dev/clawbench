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

// TestUpdateAgent_BudgetsNotWrittenWhenAgentPatchFails：预算在专家 PATCH
// 成功之后才发。以前是在 buildAgentPatch 里先发框架 PATCH，专家这一层被拒
// （用户点拒绝确认卡 / 400）时预算已经写进框架了——调用方看到失败，配置却
// 改了一半（同一框架下所有专家都受影响）。
func TestUpdateAgent_BudgetsNotWrittenWhenAgentPatchFails(t *testing.T) {
	var harnessPatched []map[string]any
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents":
			_ = json.NewEncoder(w).Encode(agentListPayload())
		case r.Method == http.MethodGet && r.URL.Path == "/api/harnesses":
			_ = json.NewEncoder(w).Encode(harnessPayload())
		case r.Method == http.MethodPatch && r.URL.Path == "/api/agents":
			// 用户点了拒绝确认卡：主进程 403。
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "操作未执行：用户拒绝执行此操作"})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/harnesses":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			harnessPatched = append(harnessPatched, body)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"harness": map[string]any{"id": "codebuddy"}})
		}
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	require.NoError(t, WriteTokenFile(dir, srv.URL, "tok-agent"))
	gw := NewGateway(srv.URL, dir, "", "")
	msrv := mcp.NewServer(&mcp.Implementation{Name: "clawbench", Version: "test"}, nil)
	toolsAgent(msrv, gw)
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	go func() { _ = msrv.Run(ctx, st) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })

	// 专家 PATCH 被拒（403）时，预算的框架 PATCH 不该已经发出去。
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "update_agent",
		Arguments: map[string]any{
			"agent_id":     "codebuddy",
			"tool_policy":  map[string]any{"restrictToWorkDir": true},
			"tool_budgets": map[string]any{"maxToolCalls": 40},
		},
	})
	require.NoError(t, err)
	require.True(t, res.IsError, "专家 PATCH 被拒时整个调用要失败")
	mu.Lock()
	defer mu.Unlock()
	require.Empty(t, harnessPatched, "专家这一层没写成功，预算就不该动")
}

// TestUpdateAgent_BudgetsBashTimeoutOverLimitRejected：超时上限 3600 秒本地
// 就说清（与 model.ValidateToolBudgets 同口径），不发任何 PATCH。
func TestUpdateAgent_BudgetsBashTimeoutOverLimitRejected(t *testing.T) {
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
		"tool_budgets": map[string]any{"bashTimeoutSec": 99999},
	})
	require.Contains(t, msg, "bashTimeoutSec")
	require.Contains(t, msg, "3600")
	require.Empty(t, host.callsFor(http.MethodPatch, "/api/harnesses"))
	require.Empty(t, host.callsFor(http.MethodPatch, "/api/agents"))
}
