package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func init() { register(toolsDelegate) }

func filterDelegateTools(ctx context.Context, gw *Gateway, enabled map[string]bool) {
	var resp struct {
		Lead bool `json:"lead"`
	}
	if gw.sessionID != "" && gw.Get(ctx, "/api/delegate/context", &resp) == nil && resp.Lead {
		return
	}
	for name, meta := range toolMetas {
		if meta.Group == GroupDelegate {
			delete(enabled, name)
		}
	}
}

type delegateTaskInput struct {
	Member     string `json:"member" jsonschema:"分组内的成员名字"`
	Kind       string `json:"kind" jsonschema:"execute、discuss 或 review"`
	Task       string `json:"task" jsonschema:"具体任务"`
	Acceptance string `json:"acceptance,omitempty" jsonschema:"验收要求"`
}

type delegateTaskArgs struct {
	Tasks []delegateTaskInput `json:"tasks" jsonschema:"同一批次的任务"`
}

type delegateStatusArgs struct {
	TaskID string `json:"task_id,omitempty" jsonschema:"任务编号；不填则列出成员与最近任务"`
}

type delegateStopArgs struct {
	TaskID string `json:"task_id" jsonschema:"任务编号"`
}

type delegateApproveArgs struct {
	ApprovalID string `json:"approval_id" jsonschema:"平台发送的审批编号"`
	Decision   string `json:"decision" jsonschema:"approve、reject 或 ask_user"`
	Note       string `json:"note,omitempty" jsonschema:"审批说明"`
}

func toolsDelegate(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{Name: "delegate_task", Description: "按名字向成员异步委派任务，立即返回批次和任务编号。需要一起等结果的任务放在同一次调用里；调用后可以直接结束本轮，结果会自动送回，不要轮询。对同一成员再次派活会接着它原来的会话。"}, func(ctx context.Context, _ *mcp.CallToolRequest, args delegateTaskArgs) (*mcp.CallToolResult, any, error) {
		var out json.RawMessage
		if err := gw.Post(ctx, "/api/delegate/tasks", args, &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(out)
		return res, nil, err
	})
	addTool(srv, &mcp.Tool{Name: "delegate_status", Description: "列出成员的名字、智能体、区、用途、说明、当前状态及最近任务；指定 task_id 可读取单个任务的完整结果（最多三万字）。"}, func(ctx context.Context, _ *mcp.CallToolRequest, args delegateStatusArgs) (*mcp.CallToolResult, any, error) {
		path := "/api/delegate/sessions/" + url.PathEscape(gw.sessionID)
		if args.TaskID != "" {
			path += "?taskId=" + url.QueryEscape(args.TaskID)
		}
		var out json.RawMessage
		if err := gw.Get(ctx, path, &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(out)
		return res, nil, err
	})
	addTool(srv, &mcp.Tool{Name: "delegate_stop", Description: "停止指定任务，包括正在运行或排队的任务。"}, func(ctx context.Context, _ *mcp.CallToolRequest, args delegateStopArgs) (*mcp.CallToolResult, any, error) {
		if _, err := uuid.Parse(args.TaskID); err != nil {
			return nil, nil, fmt.Errorf("无效任务编号")
		}
		var out json.RawMessage
		if err := gw.Post(ctx, "/api/delegate/tasks/"+args.TaskID+"/stop", nil, &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(out)
		return res, nil, err
	})
	addTool(srv, &mcp.Tool{Name: "delegate_approve", Description: "处理成员审批请求：approve（允许）、reject（拒绝）、ask_user（交给用户）。发布、删除、付款等不可撤回操作应选 ask_user。"}, func(ctx context.Context, _ *mcp.CallToolRequest, args delegateApproveArgs) (*mcp.CallToolResult, any, error) {
		if _, err := uuid.Parse(args.ApprovalID); err != nil {
			return nil, nil, fmt.Errorf("无效审批编号")
		}
		var out json.RawMessage
		if err := gw.Post(ctx, "/api/delegate/approvals/"+args.ApprovalID, map[string]string{"decision": args.Decision, "note": args.Note}, &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(out)
		return res, nil, err
	})
}
