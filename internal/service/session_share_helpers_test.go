package service

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"clawbench/internal/store"

	"clawbench/internal/cardsettle"
	"clawbench/internal/dbschema"
	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// This file is in package service (not service_test) because it drives the
// unexported helpers and the block inliner directly. Going through
// BuildSessionSharePayload would only reach the branches a fixture happens to
// hit; these helpers are the ones that decide what a public snapshot contains,
// so each fallback is asserted on its own.

// ─── In-package DB fixtures ──────────────────────────────────────────────────
//
// The service_test package has its own richer fixtures; these are the minimal
// copies needed to reach the unexported functions from inside the package.

const helperProjectRoot = "/home/u/proj"

func setupShareHelperDB(t *testing.T) *sql.DB {
	t.Helper()

	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)

	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS projects (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	path TEXT NOT NULL,
	forge_bind_opt_out INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(path)
);
CREATE TABLE IF NOT EXISTS chat_sessions (
			id TEXT PRIMARY KEY,
			project_id INTEGER NOT NULL DEFAULT 0,
			backend TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			agent_name TEXT NOT NULL DEFAULT '',
			agent_id TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			transport TEXT NOT NULL DEFAULT '',
			auto_approve INTEGER NOT NULL DEFAULT 0,
			archived INTEGER NOT NULL DEFAULT 0,
			deleted_at DATETIME
		)`,
		`CREATE TABLE IF NOT EXISTS chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL DEFAULT 0,
			role TEXT NOT NULL,
			content TEXT NOT NULL DEFAULT '',
			preview TEXT NOT NULL DEFAULT '',
			files TEXT,
			session_id TEXT NOT NULL DEFAULT '',
			backend TEXT NOT NULL DEFAULT '',
			agent_id TEXT DEFAULT '',
			injected INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
			streaming INTEGER NOT NULL DEFAULT 0,
			indexed INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS chat_tool_calls (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			message_id INTEGER NOT NULL,
			session_id TEXT NOT NULL DEFAULT '',
			tool_id TEXT NOT NULL,
			name TEXT NOT NULL DEFAULT '',
			input TEXT NOT NULL DEFAULT '{}',
			output TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			done INTEGER NOT NULL DEFAULT 0,
			summary TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(tool_id, message_id)
		)`,
		`CREATE TABLE IF NOT EXISTS chat_thinking (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			message_id INTEGER NOT NULL,
			session_id TEXT NOT NULL DEFAULT '',
			think_id TEXT NOT NULL,
			seq INTEGER NOT NULL DEFAULT 0,
			text TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(think_id, message_id, seq)
		)`,
		dbschema.SessionSharesDDL,
		dbschema.ShareViewsDDL,
	} {
		_, err = db.Exec(ddl)
		require.NoError(t, err)
	}

	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(cleanup)
	return db
}

func seedHelperSession(t *testing.T, db *sql.DB, sessionID string) {
	t.Helper()
	_, err := db.Exec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, model)
		 VALUES (?, ?, 'codebuddy', 'Fix the login bug', 'codebuddy', 'claude-sonnet-4')`,
		sessionID, helperProjectRoot,
	)
	require.NoError(t, err)
}

func seedHelperMessage(t *testing.T, db *sql.DB, sessionID, role, content string) int64 {
	t.Helper()
	res, err := db.Exec(
		`INSERT INTO chat_history (project_id, session_id, role, content, backend)
		 VALUES (?, ?, ?, ?, 'codebuddy')`,
		helperProjectRoot, sessionID, role, content,
	)
	require.NoError(t, err)
	id, err := res.LastInsertId()
	require.NoError(t, err)
	return id
}

// ─── clipRunes ───────────────────────────────────────────────────────────────

func TestClipRunes_NonPositiveReturnsEmpty(t *testing.T) {
	assert.Empty(t, clipRunes("abc", 0))
	assert.Empty(t, clipRunes("abc", -1))
}

// ─── inlineMessageContent fallbacks ──────────────────────────────────────────

// A body that starts with "{" but is not valid JSON must fall back to the
// original instead of being dropped.
func TestInlineMessageContent_InvalidJSONFallsBack(t *testing.T) {
	msg := model.ChatMessage{ID: 1, Content: `{not json at /p/a`}
	assert.Equal(t, `{not json at /p/a`, inlineMessageContent(msg, nil, map[thinkingKey]string(nil)))
}

func TestInlineMessageContent_NoBlocksKeyFallsBack(t *testing.T) {
	msg := model.ChatMessage{ID: 1, Content: `{"foo":"/p/a"}`}
	assert.Equal(t, `{"foo":"/p/a"}`, inlineMessageContent(msg, nil, map[thinkingKey]string(nil)))
}

func TestInlineMessageContent_BlocksNotAnArrayFallsBack(t *testing.T) {
	msg := model.ChatMessage{ID: 1, Content: `{"blocks":null}`}
	assert.Equal(t, `{"blocks":null}`, inlineMessageContent(msg, nil, map[thinkingKey]string(nil)))
}

// A non-object entry in the blocks array is skipped, not fatal.
func TestInlineMessageContent_NonObjectBlockIsSkipped(t *testing.T) {
	msg := model.ChatMessage{ID: 1, Content: `{"blocks":[123,{"type":"text","text":"/p/a"}]}`}
	got := inlineMessageContent(msg, nil, map[thinkingKey]string(nil))
	assert.Contains(t, got, "/p/a", "text blocks are served verbatim")
	assert.Contains(t, got, "123", "the non-object entry must survive untouched")
}

// Content is never rewritten: the reader sees exactly what was stored, paths
// included. (The old sanitizer replaced the project root with "./"; see
// BuildSessionSharePayload for why that was removed.)
func TestInlineMessageContent_DoesNotRewritePaths(t *testing.T) {
	msg := model.ChatMessage{ID: 3, Content: `{"blocks":[
		{"type":"text","text":"t /home/u/proj/a"},
		{"type":"warning","text":"w /home/u/proj/b"},
		{"type":"error","text":"e /home/u/proj/c"}
	],"metadata":{"url":"https://x/home/u/proj/d"}}`}

	got := inlineMessageContent(msg, nil, map[thinkingKey]string(nil))
	assert.Contains(t, got, "/home/u/proj/a")
	assert.Contains(t, got, "/home/u/proj/b")
	assert.Contains(t, got, "/home/u/proj/c")
	assert.Contains(t, got, "https://x/home/u/proj/d", "metadata is carried verbatim too")
}

func TestInlineMessageContent_ThinkingWithoutThinkIDIsLeftAlone(t *testing.T) {
	msg := model.ChatMessage{ID: 7, Content: `{"blocks":[{"type":"thinking","done":true}]}`}
	got := inlineMessageContent(msg, nil, map[thinkingKey]string{{7, ""}: "secret"})
	assert.NotContains(t, got, "secret", "a thinking block with no think_id cannot be matched")
}

func TestInlineMessageContent_ToolWithoutIDIsLeftAlone(t *testing.T) {
	msg := model.ChatMessage{ID: 7, Content: `{"blocks":[{"type":"tool_use","name":"Read"}]}`}
	got := inlineMessageContent(msg, map[toolCallKey]ToolCallRecord{{7, ""}: {Output: "leak"}}, map[thinkingKey]string(nil))
	assert.NotContains(t, got, "leak", "a tool_use block with no id cannot be matched to a side row")
}

// Tool input is arbitrary JSON: it must be restored whole, not walked.
func TestInlineMessageContent_InlinesToolInputVerbatim(t *testing.T) {
	msg := model.ChatMessage{ID: 5, Content: `{"blocks":[{"type":"tool_use","id":"t1"}]}`}
	calls := map[toolCallKey]ToolCallRecord{
		{5, "t1"}: {
			MessageID:  5,
			ToolID:     "t1",
			Input:      json.RawMessage(`{"files":["/p/a.ts",{"nested":"/p/b.ts"}],"count":2,"flag":false}`),
			Output:     "output /p/c.ts",
			Status:     "success",
			Done:       true,
			DurationMs: 9,
			Summary:    "summary /p/d.ts",
		},
	}

	got := inlineMessageContent(msg, calls, map[thinkingKey]string(nil))
	assert.Contains(t, got, "/p/a.ts")
	assert.Contains(t, got, "/p/b.ts", "nested maps inside arrays survive")
	assert.Contains(t, got, `"count":2`)
	assert.Contains(t, got, "output /p/c.ts")
	assert.Contains(t, got, "summary /p/d.ts")
	assert.Contains(t, got, `"duration_ms":9`)
}

// ─── GetSessionMessagesForSelection guards ───────────────────────────────────

func TestGetSessionMessagesForSelection_EmptySessionIDIsAnError(t *testing.T) {
	_, err := GetSessionMessagesForSelection("")
	require.Error(t, err)
}

func TestGetSessionMessagesForSelection_QueryErrorSurfaces(t *testing.T) {
	db := setupShareHelperDB(t)
	defer func() { _ = db.Close() }()

	_, err := db.Exec("DROP TABLE chat_history")
	require.NoError(t, err)

	_, err = GetSessionMessagesForSelection("s1")
	require.Error(t, err)
}

// ─── BuildSessionSharePayload error propagation ──────────────────────────────

// Each side table is read separately, so a failure in any one must abort the
// payload rather than silently shipping one missing that data.
func TestBuildSessionSharePayload_SideTableErrorsSurface(t *testing.T) {
	cases := []struct {
		name  string
		table string
	}{
		{"messages", "chat_history"},
		{"tool calls", "chat_tool_calls"},
		{"thinking", "chat_thinking"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := setupShareHelperDB(t)
			defer func() { _ = db.Close() }()

			seedHelperSession(t, db, "s1")
			id := seedHelperMessage(t, db, "s1", "user", "hi")
			_, err := db.Exec("DROP TABLE " + tc.table)
			require.NoError(t, err)

			_, _, err = BuildSessionSharePayload("s1", []int64{id}, time.Time{})
			require.Error(t, err, "a missing %s table must fail the payload", tc.table)
		})
	}
}

// A closed DB must not turn into a silent success anywhere in the read path.
func TestSessionShareReads_ClosedDBSurfacesErrors(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	require.NoError(t, db.Close())
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(cleanup)

	_, err = GetSessionMessagesForSelection("s1")
	require.Error(t, err)

	_, err = loadToolCallsByMessage([]int64{1})
	require.Error(t, err)

	_, err = loadThinkingByMessage([]int64{1})
	require.Error(t, err)
}

// 分享页调不了要登录的接口：卡片的结果（已答 / 允许 / 过期…）必须随快照走，
// 只读卡片渲染的就是块上的兜底文案，所以那一行也要换成结果。
func TestApplyShareCardStatesFillsOutcomeAndFallbackText(t *testing.T) {
	prevLang := model.Language
	model.Language = "zh"
	t.Cleanup(func() { model.Language = prevLang })

	content := `{"blocks":[` +
		`{"type":"card","id":"card-ask","name":"ask","text":"等待你的回答","input":{"questions":[{"id":"q1","question":"Q"}]}},` +
		`{"type":"card","id":"perm_1","name":"confirm","text":"需要你确认","input":{"title":"删除任务","options":[{"id":"allow","label":"允许"},{"id":"deny","label":"拒绝"}]}},` +
		`{"type":"card","id":"card-open","name":"ask","text":"等待你的回答","input":{"questions":[]}}]}`

	settlements := map[string]cardsettle.CardSettlement{
		"card-ask": {
			CardID: "card-ask", Tag: "ask", Kind: "answer", State: "settled",
			Answers: []model.CardAnswer{{ID: "q1", Selected: []string{"A"}}},
		},
		"perm_1": {
			CardID: "perm_1", Tag: "confirm", Kind: "answer", State: "settled",
			Answers: []model.CardAnswer{{ID: "decision", Selected: []string{"allow"}}},
		},
	}

	out := applyShareCardStates(content, settlements)
	var doc struct {
		Blocks []map[string]any `json:"blocks"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &doc))
	require.Len(t, doc.Blocks, 3)

	assert.Equal(t, "settled", doc.Blocks[0]["state"])
	assert.Equal(t, "已回答", doc.Blocks[0]["text"], "a settled ask card reads as answered")
	assert.NotNil(t, doc.Blocks[0]["answers"])

	assert.Equal(t, "settled", doc.Blocks[1]["state"])
	assert.Equal(t, "允许", doc.Blocks[1]["text"], "a confirmation shows the chosen option")

	assert.Nil(t, doc.Blocks[2]["state"], "an unsettled card is left alone")
	assert.Equal(t, "等待你的回答", doc.Blocks[2]["text"])

	// 过期与取消各有说法。
	out = applyShareCardStates(content, map[string]cardsettle.CardSettlement{
		"card-ask": {CardID: "card-ask", State: "expired"},
		"perm_1":   {CardID: "perm_1", State: "cancelled"},
	})
	require.NoError(t, json.Unmarshal([]byte(out), &doc))
	assert.Equal(t, "已过期", doc.Blocks[0]["text"])
	assert.Equal(t, "已取消", doc.Blocks[1]["text"])

	// 没有任何卡片块的行原样返回（不会重新序列化）。
	assert.Equal(t, `{"blocks":[{"type":"text","text":"hi"}]}`, applyShareCardStates(`{"blocks":[{"type":"text","text":"hi"}]}`, settlements))
}
