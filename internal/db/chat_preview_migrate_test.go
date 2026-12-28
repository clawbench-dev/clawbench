package db

import (
	"database/sql"
	"encoding/json"
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// setupPreviewMigrateDB 建一个只有预览回填所需几张表的内存库。
func setupPreviewMigrateDB(t *testing.T) *sql.DB {
	t.Helper()
	d, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	d.SetMaxOpenConns(1)
	_, err = d.Exec(`
		CREATE TABLE chat_sessions (
			id TEXT PRIMARY KEY,
			project_id INTEGER NOT NULL,
			backend TEXT NOT NULL,
			title TEXT NOT NULL,
			session_type TEXT NOT NULL DEFAULT 'chat',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			role TEXT NOT NULL,
			content TEXT NOT NULL,
			preview TEXT NOT NULL DEFAULT '',
			session_id TEXT,
			backend TEXT NOT NULL DEFAULT 'claude',
			streaming INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`)
	require.NoError(t, err)
	restore := store.SetDBForTest(d, d)
	t.Cleanup(func() {
		restore()
		_ = d.Close()
	})
	return d
}

func TestMigrateChatMessagePreviews_BackfillsLegacyRows(t *testing.T) {
	d := setupPreviewMigrateDB(t)

	sessionID := "sess-preview-migrate"
	_, err := d.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, 1, 'claude', 't')", sessionID)
	require.NoError(t, err)
	res, err := d.Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (1, 'assistant', ?, ?, 'claude', 0)",
		`{"blocks":[{"type":"text","text":"迁移出来的结论"}]}`,
		sessionID,
	)
	require.NoError(t, err)
	msgID, _ := res.LastInsertId()

	require.True(t, MigrateChatMessagePreviews())

	var preview string
	require.NoError(t, d.QueryRow("SELECT preview FROM chat_history WHERE id = ?", msgID).Scan(&preview))
	assert.Equal(t, "迁移出来的结论", preview)

	// Idempotent: a second run leaves the filled row alone.
	require.True(t, MigrateChatMessagePreviews())
	require.NoError(t, d.QueryRow("SELECT preview FROM chat_history WHERE id = ?", msgID).Scan(&preview))
	assert.Equal(t, "迁移出来的结论", preview)
}

// 会话行已经不存在的消息不写预览：猜出来的群聊策略可能把私聊提及写进索引。
func TestMigrateChatMessagePreviews_SkipsOrphanRows(t *testing.T) {
	d := setupPreviewMigrateDB(t)

	res, err := d.Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (1, 'assistant', ?, 'ghost-session', 'claude', 0)",
		`{"blocks":[{"type":"text","text":"孤儿行的结论"}]}`,
	)
	require.NoError(t, err)
	msgID, _ := res.LastInsertId()

	require.True(t, MigrateChatMessagePreviews())

	var preview string
	require.NoError(t, d.QueryRow("SELECT preview FROM chat_history WHERE id = ?", msgID).Scan(&preview))
	assert.Empty(t, preview, "a row without a session has no trusted policy; leave it for read-time fallback")
}

// 群会话走群聊的协议策略：私聊提及不进索引预览。
func TestMigrateChatMessagePreviews_GroupRowsUseGroupPolicy(t *testing.T) {
	d := setupPreviewMigrateDB(t)

	_, err := d.Exec("INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES ('grp', 1, 'claude', 'g', 'group')")
	require.NoError(t, err)
	res, err := d.Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (1, 'assistant', ?, 'grp', 'claude', 0)",
		jsonContent(t, "公开内容 "+gmPriv("SECRET", "A")),
	)
	require.NoError(t, err)
	msgID, _ := res.LastInsertId()

	require.True(t, MigrateChatMessagePreviews())

	var preview string
	require.NoError(t, d.QueryRow("SELECT preview FROM chat_history WHERE id = ?", msgID).Scan(&preview))
	assert.Contains(t, preview, "公开内容")
	assert.NotContains(t, preview, "SECRET", "a group preview must not leak a private mention")
}

// jsonContent 是一条文本块消息的真实落库 JSON（正确转义的 JSON 字符串）。
func jsonContent(t *testing.T, text string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"blocks": []map[string]any{{"type": "text", "text": text}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
