package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 内置 MCP 自己的工具开关：哪些工具声明给模型、各自多大、是否危险。
//
// 这是「配置的配置」：写入后要等下一次对话才会生效（工具清单在一次会话
// 开头就定死了），所以它不会当场改变模型手里的工具。

func init() {
	register(toolsMCPTools)
}

// mcpToolView 是一个内置工具的开关状态。
type mcpToolView struct {
	Name         string `json:"name" jsonschema:"工具名"`
	Label        string `json:"label" jsonschema:"中文标签"`
	Group        string `json:"group" jsonschema:"分组：history / session / kb / usage / task / todo / workflow / agent / skill / memory / mcp / profile / secret / device / proxy / browser"`
	Description  string `json:"description,omitempty" jsonschema:"工具说明"`
	ReadOnly     bool   `json:"read_only" jsonschema:"是否只读"`
	NeedsConfirm bool   `json:"needs_confirm" jsonschema:"执行前是否需要用户确认"`
	Bytes        int    `json:"bytes" jsonschema:"工具定义占用的上下文字节数"`
	Enabled      bool   `json:"enabled" jsonschema:"当前是否暴露给模型"`
}

// MCPToolsResult 是 list_mcp_tools / update_mcp_tools 的返回值。
type MCPToolsResult struct {
	Tools        []mcpToolView `json:"tools" jsonschema:"全部内置工具及其开关状态"`
	EnabledCount int           `json:"enabled_count" jsonschema:"已启用的数量"`
	TotalCount   int           `json:"total_count" jsonschema:"工具总数"`
	Note         string        `json:"note,omitempty" jsonschema:"生效时机说明"`
}

// mcpToolsWire 是 GET/PUT /api/mcp/tools 的响应。
type mcpToolsWire struct {
	Tools []struct {
		Name         string `json:"name"`
		Label        string `json:"label"`
		Group        string `json:"group"`
		Description  string `json:"description"`
		ReadOnly     bool   `json:"readOnly"`
		NeedsConfirm bool   `json:"needsConfirm"`
		Bytes        int    `json:"bytes"`
		Enabled      bool   `json:"enabled"`
	} `json:"tools"`
	EnabledCount int `json:"enabledCount"`
	TotalCount   int `json:"totalCount"`
}

// UpdateMCPToolsArgs 是 update_mcp_tools 的参数。
type UpdateMCPToolsArgs struct {
	Enabled []string `json:"enabled" jsonschema:"完整的新启用列表，未包含的工具会被关闭；空数组表示全部关闭"`
}

func buildMCPToolsResult(w mcpToolsWire) MCPToolsResult {
	out := MCPToolsResult{
		Tools:        make([]mcpToolView, 0, len(w.Tools)),
		EnabledCount: w.EnabledCount,
		TotalCount:   w.TotalCount,
		Note:         "Takes effect on the next conversation; the current session keeps the tool list it started with.",
	}
	for _, t := range w.Tools {
		out.Tools = append(out.Tools, mcpToolView{
			Name: t.Name, Label: t.Label, Group: t.Group, Description: t.Description,
			ReadOnly: t.ReadOnly, NeedsConfirm: t.NeedsConfirm, Bytes: t.Bytes, Enabled: t.Enabled,
		})
	}
	return out
}

func toolsMCPTools(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "list_mcp_tools",
		Description: "List the built-in ClawBench tools and whether each is exposed to the model, with group, size and " +
			"whether it needs user confirmation. Disabled tools are not declared to the model at all.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		var wire mcpToolsWire
		if err := gw.Get(ctx, "/api/mcp/tools", &wire); err != nil {
			return nil, nil, err
		}
		res, err := textResult(buildMCPToolsResult(wire))
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "update_mcp_tools",
		Description: "Replace the set of built-in tools exposed to the model (full replacement; tools not listed are " +
			"turned off). Read list_mcp_tools first. Disabling a tool does not remove the user-confirmation gate from " +
			"the tools that need it, and the change only applies to the NEXT conversation. " +
			"Requires UI confirmation (403 = declined, 409 = timed out/away; blocks up to ~2 min).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args UpdateMCPToolsArgs) (*mcp.CallToolResult, any, error) {
		// nil 与空数组必须分开：缺字段是调用方写错，空数组才是「全部关闭」。
		// SDK 解出的 nil 分不清「没传」与「传了 null」，统一按缺字段处理。
		if args.Enabled == nil {
			return nil, nil, fmt.Errorf("缺少 enabled：传完整列表；要全部关闭请传空数组")
		}
		names := make([]string, 0, len(args.Enabled))
		for _, n := range args.Enabled {
			n = strings.TrimSpace(n)
			if n != "" {
				names = append(names, n)
			}
		}
		var wire mcpToolsWire
		if err := gw.Put(ctx, "/api/mcp/tools", map[string]any{"enabled": names}, &wire); err != nil {
			return nil, nil, fmt.Errorf("写入工具开关失败，配置未变更: %w", err)
		}
		res, err := textResult(buildMCPToolsResult(wire))
		return res, nil, err
	})
}
