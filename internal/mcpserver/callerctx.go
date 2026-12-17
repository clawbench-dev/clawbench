package mcpserver

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 调用方标识（哪一次对话、哪个智能体）的处理。
//
// 内置智能体调 MCP 工具时，会把这两个标识塞进工具参数里
// （internal/agentcore/mcptools/tool.go 的 withCallerContext），供应用服务端
// 做审计归属。但内置工具的参数 schema 是 SDK 按 Go 结构体生成的，默认
// additionalProperties: false —— 两个多出来的键让**每一次**工具调用都在校验
// 阶段被拒：
//
//	validating "arguments": validating root: unexpected additional properties
//	["clawbench_agent_id" "clawbench_session_id"]
//
// 也就是内置智能体手里 49 个内置工具全部失效（外部 CLI 不注入这两个键，不受
// 影响，所以一直没暴露）。
//
// 修法：在内置 MCP 服务端加一层接收中间件，在 SDK 校验之前把两个键摘掉；顺手
// 把它们放进 context，需要调用方身份的工具有处可取（记忆工具用它记来源）。
// 参数名必须与 internal/agentcore/mcptools/tool.go 的 callerSessionKey /
// callerAgentKey 一致。
const (
	callerSessionKey = "clawbench_session_id"
	callerAgentKey   = "clawbench_agent_id"
)

type callerCtxKey struct{}

// callerInfo 是一次工具调用带来的调用方标识。两项都可能为空：后台回合、
// 测试里直接构造的请求、外部 CLI 都没有。
type callerInfo struct {
	sessionID string
	agentID   string
}

// callerContextMiddleware 摘掉隐藏的调用方参数并把它们放进 context。
func callerContextMiddleware() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "tools/call" {
				return next(ctx, method, req)
			}
			call, ok := req.(*mcp.CallToolRequest)
			if !ok || call.Params == nil {
				return next(ctx, method, req)
			}
			args, info := stripCallerKeys(call.Params.Arguments)
			call.Params.Arguments = args
			if info.sessionID != "" || info.agentID != "" {
				ctx = context.WithValue(ctx, callerCtxKey{}, info)
			}
			return next(ctx, method, req)
		}
	}
}

// stripCallerKeys 删掉参数里的两个调用方键，返回剩下的参数与取出的标识。
//
// 两个键都不在时原样返回（不重新序列化）；参数不是合法 JSON 对象时也原样
// 返回——那是模型给错了参数，让 SDK 照常报错比在这里吞掉更清楚。
func stripCallerKeys(raw json.RawMessage) (json.RawMessage, callerInfo) {
	if len(raw) == 0 {
		return raw, callerInfo{}
	}
	obj := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return raw, callerInfo{}
	}
	var info callerInfo
	stripped := false
	if v, ok := obj[callerSessionKey]; ok {
		info.sessionID = rawJSONString(v)
		delete(obj, callerSessionKey)
		stripped = true
	}
	if v, ok := obj[callerAgentKey]; ok {
		info.agentID = rawJSONString(v)
		delete(obj, callerAgentKey)
		stripped = true
	}
	if !stripped {
		return raw, info
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return raw, info
	}
	return out, info
}

// rawJSONString 取一个 JSON 字符串的值；不是字符串时返回空串（隐藏参数的值
// 由内置智能体注入，一定是字符串，这里只是不信任模型自己写的参数）。
func rawJSONString(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}

// callerFromContext 取这次调用的调用方标识。
func callerFromContext(ctx context.Context) callerInfo {
	if ctx == nil {
		return callerInfo{}
	}
	info, _ := ctx.Value(callerCtxKey{}).(callerInfo)
	return info
}

// newServer 创建一个挂了调用方标识中间件的 MCP 服务端。
//
// 生产路径（Run）必须用它，否则内置工具又会被多出来的参数键全部拒掉。
// 纯登记用的临时 server（registry.go 的 collectAll / registerAll）不需要。
func newServer(impl *mcp.Implementation) *mcp.Server {
	srv := mcp.NewServer(impl, nil)
	srv.AddReceivingMiddleware(callerContextMiddleware())
	return srv
}
