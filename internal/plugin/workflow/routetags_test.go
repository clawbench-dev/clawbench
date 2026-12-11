package workflow

import (
	"testing"

	"clawbench/internal/model"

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

// 落库消息里的引擎标记必须真的被删掉。
//
// 回归：以前先对原始 JSON 做 strings.Contains(content, "<clawbench-…")，而
// json.Marshal 会把 `<` `>` 转义成 \u003c / \u003e —— 检查永远为假，标记就
// 一直留在气泡里（入口澄清的结束标记就是这么漏出来的）。
func TestStripTagFromMessage_EscapedJSON(t *testing.T) {
	db := useFixtureDB(t)

	_, err := db.Exec(`CREATE TABLE chat_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL,
		content TEXT NOT NULL, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP)`)
	require.NoError(t, err)

	blocks := []model.ContentBlock{{Type: "text", Text: "好的。\n<clawbench-clarify-done/>"}}
	content, err := marshalBlocks(blocks, `{"blocks":[]}`)
	require.NoError(t, err)
	require.Contains(t, content, `\u003c`, "落库形状确实是转义过的")

	res, err := db.Exec(`INSERT INTO chat_history (session_id, content) VALUES ('s', ?)`, content)
	require.NoError(t, err)
	msgID, err := res.LastInsertId()
	require.NoError(t, err)

	stripClarifyFromMessage(msgID)

	var got string
	require.NoError(t, db.QueryRow(`SELECT content FROM chat_history WHERE id = ?`, msgID).Scan(&got))
	require.NotContains(t, got, "clawbench-clarify-done")
	require.Contains(t, got, "好的。")
}

// cleanNodeOutput 是节点写回前的统一收尾：真实路径（runner）用它删标记。
func TestCleanNodeOutput_StripsClarifyFromMessage(t *testing.T) {
	db := useFixtureDB(t)
	_, err := db.Exec(`CREATE TABLE chat_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL,
		content TEXT NOT NULL, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP)`)
	require.NoError(t, err)

	blocks := []model.ContentBlock{{Type: "text", Text: "好的。\n<clawbench-clarify-done/>"}}
	content, err := marshalBlocks(blocks, `{"blocks":[]}`)
	require.NoError(t, err)
	res, err := db.Exec(`INSERT INTO chat_history (session_id, content) VALUES ('s', ?)`, content)
	require.NoError(t, err)
	msgID, err := res.LastInsertId()
	require.NoError(t, err)

	e := newEngine(&Run{ID: "r"}, "/tmp/proj", "s")
	out := e.cleanNodeOutput(nodeOutcome{Status: NodeSucceeded, Output: "好的。\n<clawbench-clarify-done/>", MsgID: msgID})
	require.True(t, out.ClarifyDone)
	require.Equal(t, "好的。", out.Output)

	var got string
	require.NoError(t, db.QueryRow(`SELECT content FROM chat_history WHERE id = ?`, msgID).Scan(&got))
	require.NotContains(t, got, "clawbench-clarify-done")
}
