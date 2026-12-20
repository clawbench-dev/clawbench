package db

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"log/slog"
	"strconv"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupInteractiveCardMigrationDB builds an in-memory chat_history +
// chat_tool_calls pair and installs it as the process-wide handle.
func setupInteractiveCardMigrationDB(t *testing.T) {
	t.Helper()
	memDB, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	memDB.SetMaxOpenConns(1)
	_, err = memDB.Exec(`
		CREATE TABLE chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT, role TEXT, content TEXT,
			streaming INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE chat_tool_calls (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			message_id INTEGER NOT NULL,
			session_id TEXT NOT NULL,
			tool_id TEXT NOT NULL,
			name TEXT NOT NULL,
			input TEXT NOT NULL DEFAULT '{}',
			output TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			done INTEGER NOT NULL DEFAULT 0,
			summary TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0,
			UNIQUE(tool_id, message_id)
		);`)
	require.NoError(t, err)
	restore := store.SetDBForTest(memDB, memDB)
	t.Cleanup(func() {
		restore()
		_ = memDB.Close()
	})
}

// insertToolCall stores one chat_tool_calls row: the payload a slimmed
// tool_use block no longer carries.
func insertToolCall(t *testing.T, messageID int64, toolID, name, input, output string) {
	t.Helper()
	_, err := store.UnsafeDBForTest().Exec(
		`INSERT INTO chat_tool_calls (message_id, session_id, tool_id, name, input, output) VALUES (?, 's1', ?, ?, ?, ?)`,
		messageID, toolID, name, input, output)
	require.NoError(t, err)
}

// countToolCalls reports how many chat_tool_calls rows the message still has.
func countToolCalls(t *testing.T, messageID int64) int {
	t.Helper()
	var n int
	require.NoError(t, store.ReadDB().QueryRow(
		`SELECT COUNT(*) FROM chat_tool_calls WHERE message_id = ?`, messageID).Scan(&n))
	return n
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

	// A tool_use row for the converted block — even when the block still carries
	// its own input — and one for an unrelated tool call that must survive.
	insertToolCall(t, askID, "ask-1", "AskUserQuestion", `{"questions":[]}`, "")
	insertToolCall(t, permID, "read-1", "Read", `{"file_path":"/tmp/x"}`, "ok")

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

	// 转成卡的那块在 chat_tool_calls 里不该留孤儿行；同一消息里别的工具行仍在。
	assert.Equal(t, 0, countToolCalls(t, askID), "the converted block's tool call row is dropped")
	assert.Equal(t, 1, countToolCalls(t, permID), "an unrelated tool call row survives")
}

// 老库先跑过 MigrateToolCallsFromContent：块已被瘦身（没有 input/output），
// 载荷在 chat_tool_calls 里。迁移要能从那取回 input/output 再转成卡，并把那
// 一行删掉。
func TestMigrateInteractiveToolCardsReadsStrippedBlocksFromToolCalls(t *testing.T) {
	setupInteractiveCardMigrationDB(t)
	prevLang := model.Language
	model.Language = "zh"
	t.Cleanup(func() { model.Language = prevLang })

	// 瘦身形状：tool_use 块只剩身份字段，input/output 已搬进 chat_tool_calls。
	askContent := `{"blocks":[` +
		`{"type":"text","text":"先问一句："},` +
		`{"type":"tool_use","name":"AskUserQuestion","id":"ask-slim","done":true,"status":"success"},` +
		`{"type":"tool_use","name":"Read","id":"read-slim","done":true,"status":"success"}` +
		`],"metadata":{"model":"m"}}`
	permContent := `{"blocks":[` +
		`{"type":"tool_use","name":"PermissionApproval","id":"perm-slim","done":true,"status":"success"}` +
		`]}`

	res1, err := store.UnsafeDBForTest().Exec(`INSERT INTO chat_history (session_id, role, content) VALUES ('s1','assistant',?)`, askContent)
	require.NoError(t, err)
	askID, _ := res1.LastInsertId()
	res2, err := store.UnsafeDBForTest().Exec(`INSERT INTO chat_history (session_id, role, content) VALUES ('s1','assistant',?)`, permContent)
	require.NoError(t, err)
	permID, _ := res2.LastInsertId()

	insertToolCall(t, askID, "ask-slim", "AskUserQuestion",
		`{"questions":[{"header":"方案","question":"选哪个？","options":[{"label":"A"},{"label":"B"}]}]}`, "")
	insertToolCall(t, askID, "read-slim", "Read", `{"file_path":"/tmp/x"}`, "ok")
	insertToolCall(t, permID, "perm-slim", "PermissionApproval",
		`{"toolName":"Bash","toolInput":"{\"command\":\"ls -la\"}","options":[`+
			`{"optionId":"allow-once","name":"Allow once","kind":"allow_once"},`+
			`{"optionId":"reject","name":"Reject","kind":"reject_once"}]}`, "Approved")

	require.True(t, MigrateInteractiveToolCards())

	var askDoc struct {
		Blocks []map[string]any `json:"blocks"`
	}
	require.NoError(t, json.Unmarshal([]byte(readMigratedContent(t, askID)), &askDoc))
	require.Len(t, askDoc.Blocks, 3)
	assert.Equal(t, "先问一句：", askDoc.Blocks[0]["text"])
	card := askDoc.Blocks[1]
	assert.Equal(t, "card", card["type"])
	assert.Equal(t, "ask", card["name"])
	assert.Equal(t, "ask-slim", card["id"])
	questions := card["input"].(map[string]any)["questions"].([]any)
	require.Len(t, questions, 1)
	assert.Equal(t, "选哪个？", questions[0].(map[string]any)["question"])
	assert.Equal(t, "tool_use", askDoc.Blocks[2]["type"], "a non-interactive block is left alone")
	assert.Equal(t, "Read", askDoc.Blocks[2]["name"])

	var permDoc struct {
		Blocks []map[string]any `json:"blocks"`
	}
	require.NoError(t, json.Unmarshal([]byte(readMigratedContent(t, permID)), &permDoc))
	require.Len(t, permDoc.Blocks, 1)
	pcard := permDoc.Blocks[0]
	assert.Equal(t, "confirm", pcard["name"])
	assert.Equal(t, "settled", pcard["state"], "the stored output puts the card in settled state")
	pinput := pcard["input"].(map[string]any)
	assert.Equal(t, "Bash", pinput["title"])
	assert.Equal(t, "ls -la", pinput["detail"])
	answers, _ := pcard["answers"].([]any)
	require.Len(t, answers, 1)
	assert.Equal(t, []any{"allow-once"}, answers[0].(map[string]any)["selected"])

	// 转换过的那两行删掉，没转的 Read 行还在。
	assert.Equal(t, 1, countToolCalls(t, askID), "only the untouched Read row remains for the ask message")
	assert.Equal(t, 0, countToolCalls(t, permID))

	// 幂等：再跑一次不动内容也不动 chat_tool_calls。
	beforeAsk := readMigratedContent(t, askID)
	beforePerm := readMigratedContent(t, permID)
	require.True(t, MigrateInteractiveToolCards())
	assert.Equal(t, beforeAsk, readMigratedContent(t, askID))
	assert.Equal(t, beforePerm, readMigratedContent(t, permID))
	assert.Equal(t, 1, countToolCalls(t, askID))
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

// 没有 input / questions 的老块改不成卡片：留在原样（不写坏、不删块），
// 它在 chat_tool_calls 里的那一行也不能删——载荷只在那里。
func TestMigrateInteractiveToolCardsKeepsUnconvertibleBlocks(t *testing.T) {
	setupInteractiveCardMigrationDB(t)
	content := `{"blocks":[{"type":"tool_use","name":"AskUserQuestion","id":"ask-x","done":true}]}`
	res, err := store.UnsafeDBForTest().Exec(`INSERT INTO chat_history (session_id, role, content) VALUES ('s1','assistant',?)`, content)
	require.NoError(t, err)
	id, _ := res.LastInsertId()
	insertToolCall(t, id, "ask-x", "AskUserQuestion", `{"questions":[]}`, "")

	require.True(t, MigrateInteractiveToolCards())
	assert.Equal(t, content, readMigratedContent(t, id))
	assert.Equal(t, 1, countToolCalls(t, id), "an unconverted block keeps its tool call row")
}

// 迁移扫描跟同类的 MigrateToolCallsFromContent 用同一套条件：只有
// assistant 的、已经落定的行。用户消息理论上不会是那种形状，但两条迁移的
// 口径要一致。
func TestMigrateInteractiveToolCardsOnlyScansAssistantRows(t *testing.T) {
	setupInteractiveCardMigrationDB(t)
	content := `{"blocks":[{"type":"tool_use","name":"AskUserQuestion","id":"ask-1","done":true,"input":{"questions":[{"question":"选哪个？","options":["A"]}]}}]}`

	userRes, err := store.UnsafeDBForTest().Exec(
		`INSERT INTO chat_history (session_id, role, content) VALUES ('s1','user',?)`, content)
	require.NoError(t, err)
	userID, _ := userRes.LastInsertId()

	streamingRes, err := store.UnsafeDBForTest().Exec(
		`INSERT INTO chat_history (session_id, role, content, streaming) VALUES ('s1','assistant',?,1)`, content)
	require.NoError(t, err)
	streamingID, _ := streamingRes.LastInsertId()

	require.True(t, MigrateInteractiveToolCards())
	assert.Equal(t, content, readMigratedContent(t, userID), "a user row is not a tool block row")
	assert.Equal(t, content, readMigratedContent(t, streamingID), "a streaming row is still being written")
}

// chat_tool_calls 只在块真的被瘦身过（自己不带 input）时才查：先跑过的老库
// 里块自带 input，逐行各查一次表是白花的 N+1。这里把那张表删掉——块自带
// payload 的行照样能转，说明那次查询根本没发生。
func TestMigrateInteractiveToolCardsOnlyReadsToolCallsForSlimmedBlocks(t *testing.T) {
	setupInteractiveCardMigrationDB(t)
	prevLang := model.Language
	model.Language = "zh"
	t.Cleanup(func() { model.Language = prevLang })

	// No id on the block, so the write has nothing to delete from the table
	// either — only the lookup would touch it.
	content := `{"blocks":[{"type":"tool_use","name":"AskUserQuestion","done":true,` +
		`"input":{"questions":[{"question":"选哪个？","options":["A"]}]}}]}`
	res, err := store.UnsafeDBForTest().Exec(
		`INSERT INTO chat_history (session_id, role, content) VALUES ('s1','assistant',?)`, content)
	require.NoError(t, err)
	id, _ := res.LastInsertId()

	// No chat_tool_calls table at all: a lookup would fail the whole run.
	_, err = store.UnsafeDBForTest().Exec(`DROP TABLE chat_tool_calls`)
	require.NoError(t, err)

	require.True(t, MigrateInteractiveToolCards())

	var doc struct {
		Blocks []map[string]any `json:"blocks"`
	}
	require.NoError(t, json.Unmarshal([]byte(readMigratedContent(t, id)), &doc))
	require.Len(t, doc.Blocks, 1)
	assert.Equal(t, "card", doc.Blocks[0]["type"])
	assert.Equal(t, "ask", doc.Blocks[0]["name"])
}

// 改不成卡的老块留在库里就是一张普通工具卡，界面上看不出为什么；迁移只跑
// 一次（ledger 记完就不再来），所以至少要留一行日志说清是哪条消息、哪个工具。
func TestMigrateInteractiveToolCardsWarnsAboutUnconvertibleBlock(t *testing.T) {
	setupInteractiveCardMigrationDB(t)

	prev := slog.Default()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	// 瘦身块，且 chat_tool_calls 里没有它的行：两种来源都拿不到 input。
	content := `{"blocks":[{"type":"tool_use","name":"AskUserQuestion","id":"ask-orphan","done":true,"status":"success"}]}`
	res, err := store.UnsafeDBForTest().Exec(
		`INSERT INTO chat_history (session_id, role, content) VALUES ('s1','assistant',?)`, content)
	require.NoError(t, err)
	id, _ := res.LastInsertId()

	require.True(t, MigrateInteractiveToolCards())
	assert.Equal(t, content, readMigratedContent(t, id))

	logged := buf.String()
	assert.Contains(t, logged, "legacy tool block left unconverted")
	assert.Contains(t, logged, "message_id="+strconv.FormatInt(id, 10))
	assert.Contains(t, logged, "tool=AskUserQuestion")
	assert.Contains(t, logged, "no payload")
}

// 老审批块的 output 只有 "Approved…" / "Cancelled…" 两种。别的文本没有记下
// 任何决定，迁移成 cancelled —— 否则它会以「已作答但选了什么没人知道」的卡
// 出现（allowID 因为「第一个没有 kind 的选项也算 allow」几乎总有值，不能靠它
// 猜成通过）。
func TestMigrateInteractiveToolCardsUnrecognisedApprovalOutputIsCancelled(t *testing.T) {
	setupInteractiveCardMigrationDB(t)
	prevLang := model.Language
	model.Language = "zh"
	t.Cleanup(func() { model.Language = prevLang })

	content := `{"blocks":[{"type":"tool_use","name":"PermissionApproval","id":"perm-odd","done":true,"status":"success",` +
		`"output":"No response from user","input":{"toolName":"Bash","toolInput":"{\"command\":\"ls\"}","options":[` +
		`{"optionId":"allow-once","name":"Allow once","kind":"allow_once"},` +
		`{"optionId":"reject","name":"Reject","kind":"reject_once"}]}}]}`
	res, err := store.UnsafeDBForTest().Exec(
		`INSERT INTO chat_history (session_id, role, content) VALUES ('s1','assistant',?)`, content)
	require.NoError(t, err)
	id, _ := res.LastInsertId()

	require.True(t, MigrateInteractiveToolCards())

	var doc struct {
		Blocks []map[string]any `json:"blocks"`
	}
	require.NoError(t, json.Unmarshal([]byte(readMigratedContent(t, id)), &doc))
	require.Len(t, doc.Blocks, 1)
	card := doc.Blocks[0]
	assert.Equal(t, "confirm", card["name"])
	assert.Equal(t, "cancelled", card["state"], "text that names no decision is not an approval")
	_, hasAnswers := card["answers"]
	assert.False(t, hasAnswers, "no option can be named as the chosen one")
}
