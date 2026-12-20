package db

import (
	"database/sql"
	"encoding/json"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupInteractiveCardMigrationDB builds an in-memory chat_history table and
// installs it as the process-wide handle.
func setupInteractiveCardMigrationDB(t *testing.T) {
	t.Helper()
	memDB, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	memDB.SetMaxOpenConns(1)
	_, err = memDB.Exec(`
		CREATE TABLE chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT, role TEXT, content TEXT
		);`)
	require.NoError(t, err)
	restore := store.SetDBForTest(memDB, memDB)
	t.Cleanup(func() {
		restore()
		_ = memDB.Close()
	})
}

func readMigratedContent(t *testing.T, id int64) string {
	t.Helper()
	var content string
	require.NoError(t, store.ReadDB().QueryRow(`SELECT content FROM chat_history WHERE id = ?`, id).Scan(&content))
	return content
}

func TestMigrateInteractiveToolCardsConvertsAskAndConfirm(t *testing.T) {
	setupInteractiveCardMigrationDB(t)
	prevLang := model.Language
	model.Language = "zh"
	t.Cleanup(func() { model.Language = prevLang })

	askContent := `{"blocks":[` +
		`{"type":"text","text":"先问一句："},` +
		`{"type":"tool_use","name":"AskUserQuestion","id":"ask-1","done":true,"input":{"questions":[` +
		`{"header":"方案","question":"选哪个？","multiSelect":false,"options":[{"label":"A","description":"快"},"B"]}` +
		`]}},` +
		`{"type":"text","text":"其余照旧"}` +
		`],"metadata":{"model":"m"}}`
	permContent := `{"blocks":[` +
		`{"type":"tool_use","name":"PermissionApproval","id":"perm_tc-1","done":true,"status":"success","output":"Approved","input":{` +
		`"toolName":"Bash","toolInput":"{\"command\":\"ls -la\"}","options":[` +
		`{"optionId":"allow-once","name":"Allow once","kind":"allow_once"},` +
		`{"optionId":"reject","name":"Reject","kind":"reject_once"}]}}]}`

	res1, err := store.UnsafeDBForTest().Exec(`INSERT INTO chat_history (session_id, role, content) VALUES ('s1','assistant',?)`, askContent)
	require.NoError(t, err)
	askID, _ := res1.LastInsertId()
	res2, err := store.UnsafeDBForTest().Exec(`INSERT INTO chat_history (session_id, role, content) VALUES ('s1','assistant',?)`, permContent)
	require.NoError(t, err)
	permID, _ := res2.LastInsertId()

	require.True(t, MigrateInteractiveToolCards())

	// --- AskUserQuestion → ask 卡（保留前后文本块与 metadata，选项归一成 {label, description}）
	var askDoc struct {
		Blocks   []map[string]any `json:"blocks"`
		Metadata map[string]any   `json:"metadata"`
	}
	require.NoError(t, json.Unmarshal([]byte(readMigratedContent(t, askID)), &askDoc))
	require.Len(t, askDoc.Blocks, 3)
	assert.Equal(t, "先问一句：", askDoc.Blocks[0]["text"])
	card := askDoc.Blocks[1]
	assert.Equal(t, "card", card["type"])
	assert.Equal(t, "ask", card["name"])
	assert.Equal(t, "ask-1", card["id"])
	assert.Equal(t, "message", card["channel"])
	assert.Equal(t, "settled", card["state"])
	assert.Equal(t, "等待你的回答", card["text"])
	questions, _ := card["input"].(map[string]any)["questions"].([]any)
	require.Len(t, questions, 1)
	q := questions[0].(map[string]any)
	assert.Equal(t, "q1", q["id"], "a missing question id is filled in")
	assert.Equal(t, "选哪个？", q["question"])
	opts := q["options"].([]any)
	require.Len(t, opts, 2)
	assert.Equal(t, "A", opts[0].(map[string]any)["label"])
	assert.Equal(t, "快", opts[0].(map[string]any)["description"])
	assert.Equal(t, "B", opts[1].(map[string]any)["label"], "a bare-string option becomes a label")
	assert.Equal(t, "其余照旧", askDoc.Blocks[2]["text"])
	assert.Equal(t, "m", askDoc.Metadata["model"], "the rest of the row is written back as stored")

	// --- PermissionApproval → confirm 卡（选项 id 原样保留，答案记下选中的选项）
	var permDoc struct {
		Blocks []map[string]any `json:"blocks"`
	}
	require.NoError(t, json.Unmarshal([]byte(readMigratedContent(t, permID)), &permDoc))
	require.Len(t, permDoc.Blocks, 1)
	pcard := permDoc.Blocks[0]
	assert.Equal(t, "card", pcard["type"])
	assert.Equal(t, "confirm", pcard["name"])
	assert.Equal(t, "perm_tc-1", pcard["id"])
	assert.Equal(t, "waiter", pcard["channel"])
	assert.Equal(t, "settled", pcard["state"])
	input := pcard["input"].(map[string]any)
	assert.Equal(t, "Bash", input["title"])
	assert.Equal(t, "ls -la", input["detail"])
	popts := input["options"].([]any)
	require.Len(t, popts, 2)
	assert.Equal(t, "allow-once", popts[0].(map[string]any)["id"])
	assert.Equal(t, "reject", popts[1].(map[string]any)["id"])
	answers, _ := pcard["answers"].([]any)
	require.Len(t, answers, 1)
	assert.Equal(t, []any{"allow-once"}, answers[0].(map[string]any)["selected"])

	// 幂等：再跑一次没有任何变化。
	before := readMigratedContent(t, askID)
	require.True(t, MigrateInteractiveToolCards())
	assert.Equal(t, before, readMigratedContent(t, askID))
}

// 没有任何那个形状的行时是空操作（不报错、不改数据）。
func TestMigrateInteractiveToolCardsLeavesOtherRowsAlone(t *testing.T) {
	setupInteractiveCardMigrationDB(t)
	content := `{"blocks":[{"type":"tool_use","name":"Read","id":"t1","done":true}]}`
	res, err := store.UnsafeDBForTest().Exec(`INSERT INTO chat_history (session_id, role, content) VALUES ('s1','assistant',?)`, content)
	require.NoError(t, err)
	id, _ := res.LastInsertId()

	require.True(t, MigrateInteractiveToolCards())
	assert.Equal(t, content, readMigratedContent(t, id))
}

// 没有 input / questions 的老块改不成卡片：留在原样（不写坏、不删块）。
func TestMigrateInteractiveToolCardsKeepsUnconvertibleBlocks(t *testing.T) {
	setupInteractiveCardMigrationDB(t)
	content := `{"blocks":[{"type":"tool_use","name":"AskUserQuestion","id":"ask-x","done":true}]}`
	res, err := store.UnsafeDBForTest().Exec(`INSERT INTO chat_history (session_id, role, content) VALUES ('s1','assistant',?)`, content)
	require.NoError(t, err)
	id, _ := res.LastInsertId()

	require.True(t, MigrateInteractiveToolCards())
	assert.Equal(t, content, readMigratedContent(t, id))
}
