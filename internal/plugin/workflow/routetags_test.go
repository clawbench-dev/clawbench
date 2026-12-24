package workflow

import (
	"encoding/json"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/require"
)

// envelopeJSON builds the persisted envelope with real JSON escaping, so the
// fence text inside the block is exactly what a message would carry.
func envelopeJSON(t *testing.T, text string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"blocks":   []map[string]any{{"type": "text", "text": text}},
		"metadata": map[string]any{"model": "mock-pro"},
	})
	require.NoError(t, err)
	return string(raw)
}

func TestPlainTextFromContent_Envelope(t *testing.T) {
	// 现在的落库形状：{"blocks":[…],"metadata":{…}}。
	want := "Done.\n" + routeBlock("pass")
	envelope, err := json.Marshal(map[string]any{
		"blocks": []map[string]any{
			{"type": "thinking", "text": "想"},
			{"type": "tool_use", "name": "Read"},
			{"type": "text", "text": want},
		},
		"metadata": map[string]any{"model": "m"},
	})
	require.NoError(t, err)
	require.Equal(t, "Done.", plainTextFromContentWith(t, map[string]any{"blocks": []map[string]any{{"type": "text", "text": "Done."}}}))
	require.Equal(t, want, plainTextFromContent(string(envelope)))

	// 裸数组（早期形状）不再解析，退回原文。
	require.Equal(t, `[{"type":"text","text":"正文"}]`, plainTextFromContent(`[{"type":"text","text":"正文"}]`))

	require.Equal(t, "纯文本", plainTextFromContent("纯文本"))
}

// plainTextFromContentWith marshals v and runs plainTextFromContent on it.
func plainTextFromContentWith(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return plainTextFromContent(string(raw))
}

func TestMarshalBlocks_PreservesMetadata(t *testing.T) {
	original := envelopeJSON(t, "Done.\n"+routeBlock("pass"))
	blocks, ok := parseContentBlocks(original)
	require.True(t, ok)
	for i := range blocks {
		if blocks[i].Type == "text" {
			blocks[i].Text = stripRouteTags(blocks[i].Text)
		}
	}
	out, err := marshalBlocks(blocks, original)
	require.NoError(t, err)
	require.NotContains(t, out, "workflow-route")
	require.Contains(t, out, `"metadata"`)
	require.Contains(t, out, "mock-pro")
}

// 落库消息里的引擎块必须真的被删掉（改库按「解码块 → 删块 → 条件写回」）。
func TestStripTagFromMessage(t *testing.T) {
	db := useFixtureDB(t)

	_, err := db.Exec(`CREATE TABLE chat_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL,
		content TEXT NOT NULL, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP)`)
	require.NoError(t, err)

	blocks := []model.ContentBlock{{Type: "text", Text: "好的。\n" + clarifyDoneBlock()}}
	content, err := marshalBlocks(blocks, `{"blocks":[]}`)
	require.NoError(t, err)

	res, err := db.Exec(`INSERT INTO chat_history (session_id, content) VALUES ('s', ?)`, content)
	require.NoError(t, err)
	msgID, err := res.LastInsertId()
	require.NoError(t, err)

	stripClarifyFromMessage(msgID)

	var got string
	require.NoError(t, db.QueryRow(`SELECT content FROM chat_history WHERE id = ?`, msgID).Scan(&got))
	require.NotContains(t, got, "clarify-done")
	require.Contains(t, got, "好的。")
}

// cleanNodeOutput 是节点写回前的统一收尾：真实路径（runner）用它删块。
func TestCleanNodeOutput_StripsClarifyFromMessage(t *testing.T) {
	db := useFixtureDB(t)
	_, err := db.Exec(`CREATE TABLE chat_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL,
		content TEXT NOT NULL, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP)`)
	require.NoError(t, err)

	blocks := []model.ContentBlock{{Type: "text", Text: "好的。\n" + clarifyDoneBlock()}}
	content, err := marshalBlocks(blocks, `{"blocks":[]}`)
	require.NoError(t, err)
	res, err := db.Exec(`INSERT INTO chat_history (session_id, content) VALUES ('s', ?)`, content)
	require.NoError(t, err)
	msgID, err := res.LastInsertId()
	require.NoError(t, err)

	e := newEngine(&Run{ID: "r"}, "/tmp/proj", "s")
	out := e.cleanNodeOutput(nodeOutcome{Status: NodeSucceeded, Output: "好的。\n" + clarifyDoneBlock(), MsgID: msgID})
	require.True(t, out.ClarifyDone)
	require.Equal(t, "好的。", out.Output)

	var got string
	require.NoError(t, db.QueryRow(`SELECT content FROM chat_history WHERE id = ?`, msgID).Scan(&got))
	require.NotContains(t, got, "clarify-done")
}
