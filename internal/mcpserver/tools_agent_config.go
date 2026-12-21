package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 智能体相关的全局配置：默认智能体、模型提供商清单、刷新模型列表。
//
// 模型提供商本身（增删改、密钥）不在 MCP 里：密钥一旦作为工具参数传进来，
// 就会留在聊天记录里。这里只读清单，供 update_agent 绑定 provider_id 用。

func init() {
	register(toolsAgentConfig)
}

// providerView 是 GET /api/providers 里工具需要的字段。
type providerView struct {
	ID           int64    `json:"id" jsonschema:"提供商 ID，供 update_agent 的 provider_id 使用"`
	Name         string   `json:"name" jsonschema:"显示名"`
	Protocol     string   `json:"protocol" jsonschema:"协议（anthropic / openai / gemini 等）"`
	Backend      string   `json:"backend,omitempty" jsonschema:"限定后端时才有"`
	BaseURL      string   `json:"baseUrl,omitempty" jsonschema:"接口地址；空表示用官方服务"`
	Models       []string `json:"models" jsonschema:"该提供商可用的模型 ID"`
	DefaultModel string   `json:"defaultModel,omitempty" jsonschema:"默认模型"`
	HasKey       bool     `json:"hasKey" jsonschema:"是否已配置密钥（值本身不会返回）"`
	AgentCount   int      `json:"agentCount" jsonschema:"有多少智能体绑定了它"`
}

type providerListResponse struct {
	Providers []providerView `json:"providers"`
}

// SetDefaultAgentArgs 是 set_default_agent 的参数。
type SetDefaultAgentArgs struct {
	AgentID string `json:"agent_id" jsonschema:"要设为默认的智能体 ID"`
}

// SetDefaultAgentResult 是 set_default_agent 的返回值。
type SetDefaultAgentResult struct {
	DefaultAgent string `json:"default_agent" jsonschema:"新的默认智能体 ID"`
}

// RefreshAgentModelsArgs 是 refresh_agent_models 的参数。
type RefreshAgentModelsArgs struct {
	AgentID string `json:"agent_id" jsonschema:"要刷新模型列表的智能体 ID"`
}

// RefreshAgentModelsResult 是 refresh_agent_models 的返回值。
type RefreshAgentModelsResult struct {
	AgentID string   `json:"agent_id" jsonschema:"智能体 ID"`
	Models  []string `json:"models" jsonschema:"刷新后的模型 ID 列表"`
	Count   int      `json:"count" jsonschema:"模型数量"`
}

func toolsAgentConfig(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "list_model_providers",
		Description: "List configured model providers (id, name, protocol, base URL, models, whether a key is stored). " +
			"Use the id with update_agent's provider_id. Keys are never returned; changing a key is a settings-page action.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		var out providerListResponse
		if err := gw.Get(ctx, "/api/providers", &out); err != nil {
			return nil, nil, err
		}
		res, err := textResult(out)
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "set_default_agent",
		Description: "Make an agent the global default (the one new conversations start with). The agent must exist, be " +
			"enabled and not be project-scoped. Requires UI confirmation (403 = declined, 409 = timed out/away).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args SetDefaultAgentArgs) (*mcp.CallToolResult, any, error) {
		id := strings.TrimSpace(args.AgentID)
		if id == "" {
			return nil, nil, fmt.Errorf("agent_id 不能为空")
		}
		// 先确认存在，否则主进程的 400 文本对模型不够直观。
		if _, err := fetchAgentByID(ctx, gw, id); err != nil {
			return nil, nil, err
		}
		if err := gw.Patch(ctx, "/api/config", map[string]any{"default_agent": id}, nil); err != nil {
			return nil, nil, fmt.Errorf("设置默认智能体失败，配置未变更: %w", err)
		}
		res, err := textResult(SetDefaultAgentResult{DefaultAgent: id})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "refresh_agent_models",
		Description: "Re-discover the model list of one agent from its backend (ACP agents spawn a short probe, so this can " +
			"take a few seconds). Use it after changing the provider binding or when the model list looks stale.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args RefreshAgentModelsArgs) (*mcp.CallToolResult, any, error) {
		id := strings.TrimSpace(args.AgentID)
		if id == "" {
			return nil, nil, fmt.Errorf("agent_id 不能为空")
		}
		rec, err := fetchAgentByID(ctx, gw, id)
		if err != nil {
			return nil, nil, err
		}
		// The model list belongs to the HARNESS the agent runs on (the per-agent
		// refresh endpoint is gone), so the refresh targets that instance.
		if strings.TrimSpace(rec.HarnessID) == "" {
			return nil, nil, fmt.Errorf("智能体 %s 没有绑定 Harness，无法刷新模型列表", id)
		}
		var out struct {
			Models []struct {
				ID string `json:"id"`
			} `json:"models"`
		}
		path := harnessSubPath(rec.HarnessID, "/refresh-models")
		if err := gw.Post(ctx, path, map[string]any{}, &out); err != nil {
			return nil, nil, err
		}
		ids := make([]string, 0, len(out.Models))
		for _, m := range out.Models {
			ids = append(ids, m.ID)
		}
		res, err := textResult(RefreshAgentModelsResult{AgentID: id, Models: ids, Count: len(ids)})
		return res, nil, err
	})
}
