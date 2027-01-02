//nolint:goconst // JSON field names are domain strings, not config constants
package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 工作流（流程）工具模块：让智能体直接读、建、改、删工作流。
//
// 底层走插件 HTTP 接口 /api/workflows（internal/plugin/workflow/routes.go），
// 图 JSON 的字段与 internal/plugin/workflow/types.go 一一对应：后端 parseGraph
// **拒绝未知键**，所以这里多写一个字段都会 400。改字段时两边一起改。
//
// 危险动作只有一个：删除。它登记在 internal/confirm/rules.go，执行前由用户
// 在界面上点确认；改图、改名是可逆动作，不弹窗（与任务工具同一口径）。
func init() {
	register(toolsWorkflow)
}

// ---------- 图输入（给模型的 schema）----------

// workflowConditionInput 对应 Edge.condition。
type workflowConditionInput struct {
	Type   string `json:"type" jsonschema:"条件类型：none（无条件，每次都走）或 prompt（条件边，必须填 prompt）"`
	Prompt string `json:"prompt,omitempty" jsonschema:"prompt 时的条件：用一句白话写什么情况下走这条边，专家按它判断"`
}

// workflowNodeInput 对应 types.Node。
type workflowNodeInput struct {
	ID                   string  `json:"id" jsonschema:"节点 id，图内唯一（如 n1、step1）"`
	Type                 string  `json:"type" jsonschema:"节点类型：agent（专家执行）；节点只有这一种"`
	Name                 string  `json:"name,omitempty" jsonschema:"节点显示名（如「澄清」「执行」「评审」）"`
	X                    float64 `json:"x,omitempty" jsonschema:"画布横坐标；全部节点都不填时工具会按层次自动排版"`
	Y                    float64 `json:"y,omitempty" jsonschema:"画布纵坐标；同上，可不填"`
	AgentID              string  `json:"agentId,omitempty" jsonschema:"agent 节点必填：执行它的专家 id（用 list_agents 查）"`
	Model                string  `json:"model,omitempty" jsonschema:"agent 节点可选：指定模型 id；不填用该专家的默认模型"`
	Prompt               string  `json:"prompt,omitempty" jsonschema:"agent 节点必填：提示词。可用 {{input}}（本次输入）{{prev}}（上一步产出）{{step:节点id}}（指定节点产出）{{now}}（当前时间）{{round}}（第几轮）{{trigger}}（手动/定时触发）{{project.path}}（项目目录）"`
	ThinkingEffort       string  `json:"thinkingEffort,omitempty" jsonschema:"agent 节点可选：思考深度（不填用该专家默认）"`
	ModeID               string  `json:"modeId,omitempty" jsonschema:"agent 节点可选：模式 id（不填用该专家默认）"`
	AllowQuestion        *bool   `json:"allowQuestion,omitempty" jsonschema:"agent 节点可选：这个步骤允不允许向用户提问（缺省 true）。只在交互式运行下生效；无人值守运行一律不许提问"`
	ConfirmBeforeHandoff *bool   `json:"confirmBeforeHandoff,omitempty" jsonschema:"agent 节点可选：交接前要不要先问用户（缺省 false）。开着：交互式运行下 AI 写出交接卡后停下来等用户点「提交到下一步」；无人值守运行一律不问"`
	TimeoutSec           int     `json:"timeoutSec,omitempty" jsonschema:"单节点超时秒数 60–7200，默认 1800"`
}

// workflowEdgeInput 对应 types.Edge。
type workflowEdgeInput struct {
	ID        string                  `json:"id" jsonschema:"边 id，图内唯一（如 e1）"`
	From      string                  `json:"from" jsonschema:"起点节点 id"`
	To        string                  `json:"to" jsonschema:"终点节点 id"`
	Condition *workflowConditionInput `json:"condition,omitempty" jsonschema:"可选：不填等于无条件（每次都走，多条无条件边即并行全走）；填 type=prompt 加 prompt 就是条件边，prompt 必填，留空保存会 400"`
	Label     string                  `json:"label,omitempty" jsonschema:"边上的文字（画布显示用），条件边会随条件一起给专家看"`
	MaxLoops  int                     `json:"maxLoops,omitempty" jsonschema:"回边（指向上游的边）循环上限 1–20，默认 3"`
}

// workflowGraphInput 对应 types.Graph（version 由工具补 1）。
type workflowGraphInput struct {
	Nodes []workflowNodeInput `json:"nodes" jsonschema:"节点列表（至少一个，id 唯一，从入口可达）"`
	Edges []workflowEdgeInput `json:"edges,omitempty" jsonschema:"连线列表（id 唯一，from/to 必须是节点 id）"`
}

// ---------- 主进程响应的所需字段 ----------

type rawRunBrief struct {
	Status     string `json:"status"`
	DoneNodes  int    `json:"doneNodes"`
	TotalNodes int    `json:"totalNodes"`
	StartedAt  string `json:"startedAt"`
}

type rawWorkflowSummary struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Description string             `json:"description"`
	NodeCount   int                `json:"nodeCount"`
	EdgeCount   int                `json:"edgeCount"`
	Agents      []string           `json:"agents"`
	LastRun     *rawRunBrief       `json:"lastRun"`
	Issues      []rawWorkflowIssue `json:"issues"`
	CreatedAt   string             `json:"createdAt"`
	UpdatedAt   string             `json:"updatedAt"`
}

type rawWorkflowDetail struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Description string             `json:"description"`
	Graph       json.RawMessage    `json:"graph"`
	NodeCount   int                `json:"nodeCount"`
	Agents      []string           `json:"agents"`
	Issues      []rawWorkflowIssue `json:"issues"`
	CreatedAt   string             `json:"createdAt"`
	UpdatedAt   string             `json:"updatedAt"`
}

type rawWorkflowIssue struct {
	NodeID  string `json:"nodeId"`
	EdgeID  string `json:"edgeId"`
	Message string `json:"message"`
}

// ---------- 输出（给模型看的结果）----------

type workflowRunOut struct {
	Status     string `json:"status"`
	DoneNodes  int    `json:"done_nodes"`
	TotalNodes int    `json:"total_nodes"`
	StartedAt  string `json:"started_at,omitempty"`
}

type workflowSummaryOut struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	NodeCount   int                `json:"node_count"`
	EdgeCount   int                `json:"edge_count"`
	Agents      []string           `json:"agents,omitempty"`
	LastRun     *workflowRunOut    `json:"last_run,omitempty"`
	Runnable    bool               `json:"runnable"`
	Issues      []workflowIssueOut `json:"issues,omitempty"`
	UpdatedAt   string             `json:"updated_at,omitempty"`
}

type workflowDetailOut struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	Graph       json.RawMessage    `json:"graph"`
	NodeCount   int                `json:"node_count"`
	Agents      []string           `json:"agents,omitempty"`
	Runnable    bool               `json:"runnable"`
	Issues      []workflowIssueOut `json:"issues,omitempty"`
	CreatedAt   string             `json:"created_at,omitempty"`
	UpdatedAt   string             `json:"updated_at,omitempty"`
}

type workflowIssueOut struct {
	NodeID  string `json:"node_id,omitempty"`
	EdgeID  string `json:"edge_id,omitempty"`
	Message string `json:"message"`
}

func toWorkflowSummaryOut(s rawWorkflowSummary) workflowSummaryOut {
	out := workflowSummaryOut{
		ID: s.ID, Name: s.Name, Description: s.Description,
		NodeCount: s.NodeCount, EdgeCount: s.EdgeCount,
		Agents: s.Agents, UpdatedAt: s.UpdatedAt,
		Runnable: len(s.Issues) == 0,
	}
	out.Issues = toWorkflowIssuesOut(s.Issues)
	if s.LastRun != nil {
		out.LastRun = &workflowRunOut{
			Status: s.LastRun.Status, DoneNodes: s.LastRun.DoneNodes,
			TotalNodes: s.LastRun.TotalNodes, StartedAt: s.LastRun.StartedAt,
		}
	}
	return out
}

func toWorkflowDetailOut(d rawWorkflowDetail) workflowDetailOut {
	out := workflowDetailOut{
		ID: d.ID, Name: d.Name, Description: d.Description, Graph: d.Graph,
		NodeCount: d.NodeCount, Agents: d.Agents, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
		Runnable: len(d.Issues) == 0,
	}
	out.Issues = toWorkflowIssuesOut(d.Issues)
	return out
}

func toWorkflowIssuesOut(in []rawWorkflowIssue) []workflowIssueOut {
	if len(in) == 0 {
		return nil
	}
	out := make([]workflowIssueOut, 0, len(in))
	for _, is := range in {
		out = append(out, workflowIssueOut(is))
	}
	return out
}

// workflowIDPath 拼 /api/workflows/{id}。
//
// id 只允许字母、数字、下划线和连字符（实际形如 wf_bfad226bd1abee6a615ad91c）：
// 模型给的东西不能直接拼进 URL，否则带 / 或 .. 就能打到别的接口上。
func workflowIDPath(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", fmt.Errorf("工作流 id 不能为空")
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return "", fmt.Errorf("工作流 id 含非法字符：%q", id)
		}
	}
	return "/api/workflows/" + id, nil
}

// graphBody 把输入图转成后端要的 JSON：补 version。坐标不在这里算——节点都
// 没给坐标时，服务端保存流程时会按竖向排版填好（internal/plugin/workflow 的
// applyAutoLayoutIfBlank）；给了坐标就尊重原样。
func graphBody(g workflowGraphInput) map[string]any {
	return map[string]any{
		"version": 1,
		"nodes":   g.Nodes,
		"edges":   g.Edges,
	}
}

// ---------- 注册 ----------

func toolsWorkflow(srv *mcp.Server, gw *Gateway) {
	registerListWorkflows(srv, gw)
	registerGetWorkflow(srv, gw)
	registerCheckWorkflow(srv, gw)
	registerCreateWorkflow(srv, gw)
	registerUpdateWorkflow(srv, gw)
	registerDeleteWorkflow(srv, gw)
	registerStartWorkflow(srv, gw)
}

// ---------- list_workflows ----------

type listWorkflowsArgs struct{}

type listWorkflowsResult struct {
	Workflows []workflowSummaryOut `json:"workflows" jsonschema:"当前项目的工作流"`
}

func registerListWorkflows(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "list_workflows",
		Description: "列出当前项目的工作流（流程）：id、名称、说明、节点数、用到的专家、最近一次运行。" +
			"要改某个流程先用 get_workflow 读它的图。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ listWorkflowsArgs) (*mcp.CallToolResult, any, error) {
		var resp struct {
			Workflows []rawWorkflowSummary `json:"workflows"`
		}
		if err := gw.Get(ctx, "/api/workflows", &resp); err != nil {
			return nil, nil, err
		}
		out := listWorkflowsResult{Workflows: make([]workflowSummaryOut, 0, len(resp.Workflows))}
		for _, s := range resp.Workflows {
			out.Workflows = append(out.Workflows, toWorkflowSummaryOut(s))
		}
		res, err := textResult(out)
		return res, nil, err
	})
}

// ---------- get_workflow ----------

type getWorkflowArgs struct {
	ID string `json:"id" jsonschema:"工作流 id（从 list_workflows 取）"`
}

func registerGetWorkflow(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name:        "get_workflow",
		Description: "读取一个工作流的完整图（节点 + 连线，含坐标）。改图前先读它，改完整张图再交给 update_workflow。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args getWorkflowArgs) (*mcp.CallToolResult, any, error) {
		path, err := workflowIDPath(args.ID)
		if err != nil {
			return nil, nil, err
		}
		var d rawWorkflowDetail
		if getErr := gw.Get(ctx, path, &d); getErr != nil {
			return nil, nil, getErr
		}
		res, err := textResult(toWorkflowDetailOut(d))
		return res, nil, err
	})
}

// ---------- check_workflow ----------

type checkWorkflowArgs struct {
	ID string `json:"id" jsonschema:"工作流 id"`
}

type checkWorkflowResult struct {
	Runnable bool               `json:"runnable" jsonschema:"能不能直接运行：true 表示没有结构错误和配置缺失"`
	Issues   []workflowIssueOut `json:"issues" jsonschema:"问题清单；为空表示没问题"`
}

func registerCheckWorkflow(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "check_workflow",
		Description: "检查一个工作流能不能跑：结构错误（缺入口、不可达、连线端点不存在…）+ 配置缺失（没选专家、提示词为空、专家或模型不存在）。" +
			"新建或修改后建议调用一次；runnable=false 时按 issues 里的 node_id 定位修改。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args checkWorkflowArgs) (*mcp.CallToolResult, any, error) {
		path, err := workflowIDPath(args.ID)
		if err != nil {
			return nil, nil, err
		}
		var resp struct {
			Runnable bool               `json:"runnable"`
			Issues   []rawWorkflowIssue `json:"issues"`
		}
		if getErr := gw.Get(ctx, path+"/check", &resp); getErr != nil {
			return nil, nil, getErr
		}
		out := checkWorkflowResult{Runnable: resp.Runnable, Issues: make([]workflowIssueOut, 0, len(resp.Issues))}
		for _, is := range resp.Issues {
			out.Issues = append(out.Issues, workflowIssueOut(is))
		}
		res, err := textResult(out)
		return res, nil, err
	})
}

// ---------- create_workflow ----------

type createWorkflowArgs struct {
	Name        string             `json:"name" jsonschema:"流程名（必填）"`
	Description string             `json:"description,omitempty" jsonschema:"流程说明（可选）"`
	Graph       workflowGraphInput `json:"graph" jsonschema:"流程图：nodes + edges（必填）"`
}

func registerCreateWorkflow(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "create_workflow",
		Description: "新建一个工作流（流程）。" +
			"graph.nodes 至少一个；节点只有专家一种，要填 agentId（先用 list_agents 查真实 id）和 prompt。" +
			"edges 的 from/to 必须是节点 id；指向上游的边就是循环（maxLoops 上限）。" +
			"坐标可以不填，工具会按层次自动摆好。" +
			"提示词里可用 {{input}}（本次输入）、{{prev}}（上一步的交接内容）、{{step:节点id}}（指定节点的交接内容）、{{now}}（当前时间）、{{round}}（这个节点第几轮）、{{trigger}}（手动/定时触发）、{{project.path}}（运行所属项目的目录）。节点之间的交接靠 AI 写在回复末尾的 handoff 交接卡（含交接内容与走向），交接卡的说明与示例由引擎自动追加，提示词里不用写。" +
			"交互模式下节点可以提问、会停下来等用户回答；节点开了 confirmBeforeHandoff 的，AI 写出交接卡后会停下来等用户点「提交到下一步」。无人值守时不问。" +
			"半成品图也能保存（没入口、没选专家、提示词为空等都存得下），但返回里的 runnable=false + issues 会列出还差什么，按它补齐后再交付。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args createWorkflowArgs) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.Name) == "" {
			return nil, nil, fmt.Errorf("流程名不能为空")
		}
		body := map[string]any{
			"name":  strings.TrimSpace(args.Name),
			"graph": graphBody(args.Graph),
		}
		if args.Description != "" {
			body["description"] = args.Description
		}
		var d rawWorkflowDetail
		if err := gw.Post(ctx, "/api/workflows", body, &d); err != nil {
			return nil, nil, err
		}
		res, err := textResult(toWorkflowDetailOut(d))
		return res, nil, err
	})
}

// ---------- update_workflow ----------

// updateWorkflowArgs 的指针字段表示「不传就不改」：PUT 接口按字段是否存在
// 决定是否覆盖，nil 不能变成零值发过去（否则会把说明清空）。
type updateWorkflowArgs struct {
	ID          string              `json:"id" jsonschema:"要修改的工作流 id"`
	Name        *string             `json:"name,omitempty" jsonschema:"新名称；不传表示不改"`
	Description *string             `json:"description,omitempty" jsonschema:"新说明；传空串清空说明；不传表示不改"`
	Graph       *workflowGraphInput `json:"graph,omitempty" jsonschema:"新的完整图（整张替换，不是增量）；不传表示不改图"`
}

func registerUpdateWorkflow(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "update_workflow",
		Description: "修改工作流的名称、说明或图（只传要改的字段）。" +
			"graph 是**整张替换**不是增量：先用 get_workflow 读原图，在返回的图上改完再整体传回来；只传一个节点会把其它节点删掉。" +
			"返回里的 runnable / issues 会告诉你这条流程还差什么才能跑（半成品也能保存）。删除工作流用 delete_workflow，不在这里。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args updateWorkflowArgs) (*mcp.CallToolResult, any, error) {
		path, err := workflowIDPath(args.ID)
		if err != nil {
			return nil, nil, err
		}
		body := map[string]any{}
		if args.Name != nil {
			if strings.TrimSpace(*args.Name) == "" {
				return nil, nil, fmt.Errorf("流程名不能为空")
			}
			body["name"] = strings.TrimSpace(*args.Name)
		}
		if args.Description != nil {
			body["description"] = *args.Description
		}
		if args.Graph != nil {
			body["graph"] = graphBody(*args.Graph)
		}
		if len(body) == 0 {
			return nil, nil, fmt.Errorf("没有要修改的字段：至少传 name / description / graph 之一")
		}
		var d rawWorkflowDetail
		if putErr := gw.Put(ctx, path, body, &d); putErr != nil {
			return nil, nil, putErr
		}
		res, err := textResult(toWorkflowDetailOut(d))
		return res, nil, err
	})
}

// ---------- start_workflow ----------

type startWorkflowArgs struct {
	ID    string `json:"id" jsonschema:"要运行的工作流 id（从 list_workflows 取）"`
	Input string `json:"input,omitempty" jsonschema:"本次运行的初始输入（节点里 {{input}} 的来源）；可空"`
	Name  string `json:"name,omitempty" jsonschema:"运行会话的标题；不填沿用流程名（同项目重名自动加序号）"`
}

type startWorkflowOut struct {
	RunID     string `json:"run_id" jsonschema:"运行 id"`
	SessionID string `json:"session_id" jsonschema:"运行会话 id"`
	Title     string `json:"title,omitempty" jsonschema:"运行会话标题（指定了 name 时是改名后的标题）"`
}

func registerStartWorkflow(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "start_workflow",
		Description: "运行一个工作流（流程）：立即建一次运行并开始跑，返回 run_id 与运行会话 session_id。" +
			"用 id 指定流程（先 list_workflows 查，或 check_workflow 确认 runnable）；input 是节点里 {{input}} 的来源，可空。" +
			"可用 name 指定运行会话的标题，不填沿用流程名。" +
			"执行前会弹确认卡让用户点允许。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args startWorkflowArgs) (*mcp.CallToolResult, any, error) {
		path, err := workflowIDPath(args.ID)
		if err != nil {
			return nil, nil, err
		}
		body := map[string]any{}
		if input := strings.TrimSpace(args.Input); input != "" {
			body["input"] = input
		}
		var started struct {
			RunID     string `json:"runId"`
			SessionID string `json:"sessionId"`
		}
		if postErr := gw.Post(ctx, path+"/run", body, &started); postErr != nil {
			return nil, nil, postErr
		}
		out := startWorkflowOut{RunID: started.RunID, SessionID: started.SessionID}
		if name := strings.TrimSpace(args.Name); name != "" && started.SessionID != "" {
			if patchErr := gw.Patch(ctx, "/api/ai/session/update",
				map[string]any{"sessionId": started.SessionID, "title": name}, nil); patchErr != nil {
				return nil, nil, patchErr
			}
			out.Title = name
		}
		res, err := textResult(out)
		return res, nil, err
	})
}

// ---------- delete_workflow ----------

type deleteWorkflowArgs struct {
	ID string `json:"id" jsonschema:"工作流 id"`
}

type deleteWorkflowResult struct {
	OK bool `json:"ok" jsonschema:"是否删除成功"`
}

func registerDeleteWorkflow(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "delete_workflow",
		Description: "删除一个工作流及其运行记录，不可恢复。只是暂时不用请别删（留着不影响任何东西）。" +
			"Destructive: requires UI confirmation (403 = declined, 409 = timed out/away; blocks up to ~2 min).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args deleteWorkflowArgs) (*mcp.CallToolResult, any, error) {
		path, err := workflowIDPath(args.ID)
		if err != nil {
			return nil, nil, err
		}
		var resp struct {
			OK bool `json:"ok"`
		}
		if delErr := gw.Delete(ctx, path, &resp); delErr != nil {
			return nil, nil, delErr
		}
		res, err := textResult(deleteWorkflowResult{OK: true})
		return res, nil, err
	})
}
