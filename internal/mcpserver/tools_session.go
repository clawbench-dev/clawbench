package mcpserver

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 会话（单聊）启动工具：开一条新会话并发第一条消息，让它立刻跑起来。
//
// 底层只走现有接口，不新增服务端接口：
//   - POST /api/ai/sessions {title, agentId} 建会话（带名字时服务端会把标题
//     锁成自定义，首条消息不会把它覆盖成「按消息内容起名」）；
//   - POST /api/ai/chat?session_id=<id> {message} 发首条消息并开始这一轮。
//
// 两个接口都在需确认清单里登记了（internal/confirm/rules.go）：建会话那一步
// 由用户点确认，弹窗写明会话名与专家。
func init() {
	register(toolsSession)
}

func toolsSession(srv *mcp.Server, gw *Gateway) {
	registerStartChat(srv, gw)
}

type startChatArgs struct {
	Name    string `json:"name" jsonschema:"新会话的名称（必填，会作为会话标题并锁定，首条消息不会覆盖它）"`
	Message string `json:"message" jsonschema:"第一条消息：会话建好后立刻用这句话开始这一轮对话（必填）"`
	AgentID string `json:"agent_id,omitempty" jsonschema:"用哪个专家（agent id，从 list_agents 取）；不填用默认专家"`
}

type startChatOut struct {
	SessionID string `json:"session_id" jsonschema:"新会话的 id"`
	Title     string `json:"title" jsonschema:"会话标题"`
	Started   bool   `json:"started" jsonschema:"是否已开始这一轮对话"`
	MsgID     int64  `json:"msg_id,omitempty" jsonschema:"首条用户消息的 id"`
}

func registerStartChat(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "start_chat",
		Description: "启动一条新的单聊会话：用指定名称建会话，并立刻发第一条消息让它跑起来。" +
			"要指定用哪个专家就传 agent_id（先用 list_agents 查真实 id），不填用默认专家。" +
			"执行前会弹确认卡让用户点允许。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args startChatArgs) (*mcp.CallToolResult, any, error) {
		name := strings.TrimSpace(args.Name)
		if name == "" {
			return nil, nil, fmt.Errorf("会话名称不能为空")
		}
		message := strings.TrimSpace(args.Message)
		if message == "" {
			return nil, nil, fmt.Errorf("第一条消息不能为空")
		}
		createBody := map[string]any{"title": name}
		if id := strings.TrimSpace(args.AgentID); id != "" {
			createBody["agentId"] = id
		}
		var created struct {
			SessionID string `json:"sessionId"`
			Title     string `json:"title"`
		}
		if err := gw.Post(ctx, "/api/ai/sessions", createBody, &created); err != nil {
			return nil, nil, err
		}
		if created.SessionID == "" {
			return nil, nil, fmt.Errorf("建会话没有返回 sessionId")
		}
		if created.Title == "" {
			created.Title = name
		}
		var sent struct {
			Started bool  `json:"started"`
			MsgID   int64 `json:"msgId"`
		}
		chatPath := "/api/ai/chat?session_id=" + url.QueryEscape(created.SessionID)
		if err := gw.Post(ctx, chatPath, map[string]any{"message": message}, &sent); err != nil {
			return nil, nil, err
		}
		res, err := textResult(startChatOut{
			SessionID: created.SessionID, Title: created.Title,
			Started: sent.Started, MsgID: sent.MsgID,
		})
		return res, nil, err
	})
}
