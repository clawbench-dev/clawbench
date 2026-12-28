package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestToolsWorkflowRegistered(t *testing.T) {
	cs := newTaskToolClient(t, &taskFakeMain{})
	list, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	names := make(map[string]bool, len(list.Tools))
	for _, tool := range list.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{
		"list_workflows", "get_workflow", "check_workflow",
		"create_workflow", "update_workflow", "delete_workflow",
	} {
		require.True(t, names[want], "缺少工具 %s", want)
	}
}

func TestListWorkflowsMapsSummary(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"workflows":[{"id":"wf1","name":"需求评审","description":"三步走","nodeCount":3,"edgeCount":2,"agents":["a1"],"lastRun":{"status":"waiting_input","doneNodes":1,"totalNodes":3,"startedAt":"2026-12-13T10:00:00Z"},"updatedAt":"2026-12-13T10:01:00Z"}]}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "list_workflows", nil)
	require.False(t, isErr, text)

	req := main.last(t)
	require.Equal(t, http.MethodGet, req.Method)
	require.Equal(t, "/api/workflows", req.Path)

	require.Contains(t, text, `"id":"wf1"`)
	require.Contains(t, text, `"node_count":3`)
	require.Contains(t, text, `"status":"waiting_input"`)
	require.Contains(t, text, `"done_nodes":1`)
	require.NotContains(t, text, "nodeCount")
}

func TestGetWorkflowReturnsGraph(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"id":"wf1","name":"评审","graph":{"version":1,"nodes":[{"id":"n1","type":"agent","name":"执行","x":40,"y":60,"agentId":"a1","prompt":"做{{prev}}"}],"edges":[]},"nodeCount":1,"agents":["a1"]}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "get_workflow", map[string]any{"id": "wf1"})
	require.False(t, isErr, text)
	require.Equal(t, "/api/workflows/wf1", main.last(t).Path)

	// 图原样透传（camelCase 字段不能改名，改回去才能直接交给 update_workflow）。
	var out struct {
		ID    string `json:"id"`
		Graph struct {
			Nodes []struct {
				ID      string `json:"id"`
				AgentID string `json:"agentId"`
				Prompt  string `json:"prompt"`
			} `json:"nodes"`
		} `json:"graph"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &out))
	require.Equal(t, "wf1", out.ID)
	require.Len(t, out.Graph.Nodes, 1)
	require.Equal(t, "a1", out.Graph.Nodes[0].AgentID)
}

func TestCreateWorkflowBodyAndAutoLayout(t *testing.T) {
	main := &taskFakeMain{route: func(method, _ string, _ map[string]any) (int, string) {
		require.Equal(t, http.MethodPost, method)
		return 0, `{"id":"wf9","name":"发布流程","description":"","graph":{"version":1,"nodes":[],"edges":[]},"nodeCount":0}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "create_workflow", map[string]any{
		"name":        "发布流程",
		"description": "先问再做再评",
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "n1", "type": "agent", "name": "澄清", "agentId": "a1", "prompt": "问清楚"},
				{"id": "n2", "type": "agent", "name": "执行", "agentId": "a1", "prompt": "做"},
				{"id": "n3", "type": "agent", "name": "评审", "agentId": "a2", "prompt": "评"},
			},
			"edges": []map[string]any{
				{"id": "e1", "from": "n1", "to": "n2"},
				{"id": "e2", "from": "n2", "to": "n3"},
			},
		},
	})
	require.False(t, isErr, text)
	require.Equal(t, "/api/workflows", main.last(t).Path)

	body := main.last(t).Body
	require.Equal(t, "发布流程", body["name"])
	require.Equal(t, "先问再做再评", body["description"])
	graph, ok := body["graph"].(map[string]any)
	require.True(t, ok, "graph 必须是对象")
	require.Equal(t, float64(1), graph["version"])

	nodes, ok := graph["nodes"].([]any)
	require.True(t, ok)
	require.Len(t, nodes, 3)
	// 没给坐标 → 按层次竖向自动排：n1 在 (60,40)，n2 在 (60,180)，n3 在 (60,320)。
	wantY := []float64{40, 180, 320}
	for i, raw := range nodes {
		n := raw.(map[string]any)
		require.Equal(t, float64(60), n["x"], "节点 %d 的 x", i)
		require.Equal(t, wantY[i], n["y"], "节点 %d 的 y", i)
	}
	// 显式字段原样带过去。
	first := nodes[0].(map[string]any)
	require.Equal(t, "a1", first["agentId"])
	// 未填的可选字段不进 JSON（后端拒绝未知键，也不该塞零值）。
	require.NotContains(t, first, "model")
	// 节点级「交接前问我」叫 confirmBeforeHandoff（缺省关），旧的 confirm / confirmBeforeNext 键不再出现。
	require.NotContains(t, first, "confirm")
	require.NotContains(t, first, "confirmBeforeHandoff", "没填的可选字段不进 JSON")
}

func TestCreateWorkflowKeepsGivenCoordinates(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"id":"wf1","name":"x","graph":{"version":1,"nodes":[],"edges":[]},"nodeCount":0}`
	}}
	cs := newTaskToolClient(t, main)

	_, isErr := callTaskTool(t, cs, "create_workflow", map[string]any{
		"name": "x",
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "n1", "type": "agent", "agentId": "a1", "prompt": "p", "x": 11, "y": 22},
				{"id": "n2", "type": "agent", "agentId": "a1", "prompt": "p"},
			},
			"edges": []map[string]any{{"id": "e1", "from": "n1", "to": "n2"}},
		},
	})
	require.False(t, isErr)

	graph := main.last(t).Body["graph"].(map[string]any)
	nodes := graph["nodes"].([]any)
	// 只要有一个节点带了坐标就不重排（用户/AI 摆好的位置不能被覆盖）。
	require.Equal(t, float64(11), nodes[0].(map[string]any)["x"])
	require.Equal(t, float64(22), nodes[0].(map[string]any)["y"])
}

func TestUpdateWorkflowPartialPut(t *testing.T) {
	main := &taskFakeMain{route: func(method, _ string, _ map[string]any) (int, string) {
		require.Equal(t, http.MethodPut, method)
		return 0, `{"id":"wf1","name":"新名字","description":"","graph":{"version":1,"nodes":[],"edges":[]},"nodeCount":0}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "update_workflow", map[string]any{
		"id":   "wf1",
		"name": "新名字",
	})
	require.False(t, isErr, text)
	req := main.last(t)
	require.Equal(t, "/api/workflows/wf1", req.Path)
	require.Equal(t, "新名字", req.Body["name"])
	// 没传的字段不能进请求体，否则会把说明/图清掉。
	require.NotContains(t, req.Body, "description")
	require.NotContains(t, req.Body, "graph")
}

func TestUpdateWorkflowGraphReplace(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"id":"wf1","name":"n","graph":{"version":1,"nodes":[],"edges":[]},"nodeCount":0}`
	}}
	cs := newTaskToolClient(t, main)

	_, isErr := callTaskTool(t, cs, "update_workflow", map[string]any{
		"id":          "wf1",
		"description": "",
		"graph": map[string]any{
			"nodes": []map[string]any{{"id": "n1", "type": "agent", "agentId": "a1", "prompt": "hi"}},
		},
	})
	require.False(t, isErr)
	body := main.last(t).Body
	require.Equal(t, "", body["description"], "空串要真的传过去才能清空说明")
	graph := body["graph"].(map[string]any)
	nodes := graph["nodes"].([]any)
	require.Equal(t, "hi", nodes[0].(map[string]any)["prompt"])
}

func TestUpdateWorkflowRequiresAField(t *testing.T) {
	main := &taskFakeMain{}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "update_workflow", map[string]any{"id": "wf1"})
	require.True(t, isErr)
	require.Contains(t, text, "没有要修改的字段")
}

func TestCheckWorkflowMapsIssues(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 0, `{"runnable":false,"issues":[{"nodeId":"n2","message":"节点「执行」还没有选择专家"}]}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "check_workflow", map[string]any{"id": "wf1"})
	require.False(t, isErr, text)
	require.Equal(t, "/api/workflows/wf1/check", main.last(t).Path)
	require.Contains(t, text, `"runnable":false`)
	require.Contains(t, text, `"node_id":"n2"`)
	require.Contains(t, text, "还没有选择专家")
}

func TestDeleteWorkflowUsesDelete(t *testing.T) {
	main := &taskFakeMain{route: func(method, _ string, _ map[string]any) (int, string) {
		require.Equal(t, http.MethodDelete, method)
		return 0, `{"ok":true}`
	}}
	cs := newTaskToolClient(t, main)

	text, isErr := callTaskTool(t, cs, "delete_workflow", map[string]any{"id": "wf1"})
	require.False(t, isErr, text)
	require.Equal(t, "/api/workflows/wf1", main.last(t).Path)
	require.Contains(t, text, `"ok":true`)
}

func TestWorkflowToolsRequireID(t *testing.T) {
	main := &taskFakeMain{}
	cs := newTaskToolClient(t, main)
	for _, name := range []string{"get_workflow", "check_workflow", "update_workflow", "delete_workflow"} {
		text, isErr := callTaskTool(t, cs, name, map[string]any{"id": "  "})
		require.True(t, isErr, "%s 空 id 应报错", name)
		require.Contains(t, strings.TrimSpace(text), "工作流 id 不能为空")
	}
	require.Empty(t, main.requests, "空 id 不应发出请求")
}

func TestWorkflowToolsRejectSuspiciousID(t *testing.T) {
	main := &taskFakeMain{}
	cs := newTaskToolClient(t, main)
	for _, id := range []string{"../tasks/1", "wf1/check", "wf1?x=1"} {
		text, isErr := callTaskTool(t, cs, "get_workflow", map[string]any{"id": id})
		require.True(t, isErr, "%q 应被拒绝", id)
		require.Contains(t, text, "非法字符")
	}
	require.Empty(t, main.requests, "非法 id 不应发出请求")
}

func TestAutoLayoutBranchAndCycle(t *testing.T) {
	nodes := []workflowNodeInput{
		{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"},
	}
	edges := []workflowEdgeInput{
		{From: "a", To: "b"}, {From: "a", To: "c"}, {From: "b", To: "d"}, {From: "d", To: "b"},
	}
	applyAutoLayout(nodes, edges)
	// 竖向：入口在最上，同层（b、c）左右并排、整层居中；d 在下一层；回边 d→b 不能让 b 重排。
	require.Equal(t, float64(40), nodes[0].Y)
	require.Equal(t, float64(180), nodes[1].Y)
	require.Equal(t, float64(180), nodes[2].Y)
	require.NotEqual(t, nodes[1].X, nodes[2].X, "同层节点不能叠在一起")
	require.Equal(t, float64(320), nodes[3].Y)
}

func TestWorkflowToolsExposeSchema(t *testing.T) {
	cs := newTaskToolClient(t, &taskFakeMain{})
	list, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	for _, tool := range list.Tools {
		if tool.Name != "create_workflow" {
			continue
		}
		raw, err := json.Marshal(tool.InputSchema)
		require.NoError(t, err)
		schema := string(raw)
		// 模型靠 schema 知道图长什么样：节点字段和连线字段都要出现。
		for _, key := range []string{"agentId", "prompt", "from", "to", "condition"} {
			require.Contains(t, schema, `"`+key+`"`, "schema 缺少字段 %s", key)
		}
		return
	}
	t.Fatal("create_workflow 未注册")
}
