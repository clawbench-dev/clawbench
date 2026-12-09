package mcpserver

import (
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// textForTest 是测试里读取工具返回值的唯一入口。
//
// 全部工具的 Out 类型都是 any（见 result.go），SDK 因此不再填 StructuredContent，
// 返回值只存在于 TextContent 的紧凑 JSON 里——模型看到的就是这份文本。
func textForTest(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	var text string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	require.NotEmpty(t, text, "工具成功时应返回文本结果")
	return text
}

// decodeForTest 把工具返回的文本结果解成 map[string]any。
func decodeForTest(t *testing.T, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(textForTest(t, res)), &out))
	return out
}
