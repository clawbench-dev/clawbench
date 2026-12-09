package mcpserver

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// addTool 是 mcp.AddTool 的薄封装，签名与它完全一致，泛型推断不受影响。
//
// 唯一的区别：把「工具名 → 处理器」和完整定义记进当前进程的登记表，再交给 SDK。
// 这样按开关过滤时，注册期就能拿到完整的定义 + 处理器，只把启用的注册到对外
// 服务的 server 上（SDK 本身不导出工具表或处理器，见 registry.go 顶部说明）。
//
// 工具文件把 `mcp.AddTool(srv, ...)` 换成 `addTool(srv, ...)` 即可，参数与行为不变。
func addTool[In, Out any](srv *mcp.Server, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	mcp.AddTool(srv, tool, h)
	recordRegistration(tool, func(dst *mcp.Server) { mcp.AddTool(dst, tool, h) })
}
