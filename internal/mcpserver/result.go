package mcpserver

import (
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// textResult 把任意值序列化成紧凑 JSON 文本结果。
//
// 全部工具的 Out 类型都设为 any：SDK 只有在 Out 类型不是 any（或显式给了
// OutputSchema）时才生成 outputSchema，而这份结构定义占了 tools/list 一半的体积。
// 代价是 SDK 不再自动生成文本内容，所以每个工具必须自己调本函数给出返回值，
// 否则模型什么都看不到。紧凑格式（不用 MarshalIndent）进一步省字节。
func textResult(v any) (*mcp.CallToolResult, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("序列化工具结果失败: %w", err)
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}, nil
}
