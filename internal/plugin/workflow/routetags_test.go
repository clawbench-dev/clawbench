package workflow

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// 落库内容的两种形状都要解析：对象信封（现在）与裸数组（早期）。

func TestPlainTextFromContent_Envelope(t *testing.T) {
	// 现在的落库形状：{"blocks":[…],"metadata":{…}}。以前只认裸数组，解析
	// 失败后把整段 JSON 当正文，标签被 \u003c 转义，路由永远匹配不上。
	envelope := `{"blocks":[{"type":"thinking","text":"想"},{"type":"tool_use","name":"Read"},{"type":"text","text":"Done. <clawbench-route value=\"pass\"/>"}],"metadata":{"model":"m"}}`
	require.Equal(t, "Done. <clawbench-route value=\"pass\"/>", plainTextFromContent(envelope))

	bare := `[{"type":"text","text":"正文"}]`
	require.Equal(t, "正文", plainTextFromContent(bare))

	require.Equal(t, "纯文本", plainTextFromContent("纯文本"))
}

func TestMarshalBlocks_PreservesMetadata(t *testing.T) {
	original := `{"blocks":[{"type":"text","text":"Done. <clawbench-route value=\"pass\"/>"}],"metadata":{"model":"mock-pro"}}`
	blocks, ok := parseContentBlocks(original)
	require.True(t, ok)
	for i := range blocks {
		if blocks[i].Type == "text" {
			blocks[i].Text = stripRouteTags(blocks[i].Text)
		}
	}
	out, err := marshalBlocks(blocks, original)
	require.NoError(t, err)
	require.NotContains(t, out, routeTagOpen)
	require.Contains(t, out, `"metadata"`)
	require.Contains(t, out, "mock-pro")
}
