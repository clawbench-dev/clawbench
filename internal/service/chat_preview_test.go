package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFinalizeStreamingMessage_StoresPreview(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()

	sessionID := "sess-preview-finalize"
	_, err := db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, 1, 'claude', 't')", sessionID)
	require.NoError(t, err)
	_, err = db.Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (1, 'assistant', '{\"blocks\":[]}', ?, 'claude', 1)",
		sessionID,
	)
	require.NoError(t, err)

	content := `{"blocks":[{"type":"tool_use","name":"Bash"},{"type":"text","text":"修复完成，测试通过"}]}`
	msgID, err := FinalizeStreamingMessage("/test", "claude", sessionID, content)
	require.NoError(t, err)
	require.NotZero(t, msgID)

	var preview string
	require.NoError(t, db.QueryRow("SELECT preview FROM chat_history WHERE id = ?", msgID).Scan(&preview))
	assert.Equal(t, "修复完成，测试通过", preview)
}

func TestAddChatMessage_StoresPreviewForAssistant(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()

	sessionID := "sess-preview-add"
	_, err := db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, 1, 'claude', 't')", sessionID)
	require.NoError(t, err)

	content := `{"blocks":[{"type":"text","text":"这条回复的结论"}]}`
	msgID, err := AddChatMessage("/test", "claude", sessionID, "assistant", content, nil, false, "")
	require.NoError(t, err)
	require.NotZero(t, msgID)

	var preview string
	require.NoError(t, db.QueryRow("SELECT preview FROM chat_history WHERE id = ?", msgID).Scan(&preview))
	assert.Equal(t, "这条回复的结论", preview)

	userID, err := AddChatMessage("/test", "claude", sessionID, "user", "你好", nil, false, "")
	require.NoError(t, err)
	require.NoError(t, db.QueryRow("SELECT preview FROM chat_history WHERE id = ?", userID).Scan(&preview))
	assert.Empty(t, preview, "user rows carry no preview")
}

func TestGetConversationIndex_UsesStoredPreview(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()

	sessionID := "sess-preview-index"
	_, err := db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, 1, 'claude', 't')", sessionID)
	require.NoError(t, err)
	_, err = db.Exec(
		"INSERT INTO chat_history (project_id, role, content, preview, session_id, backend, streaming) VALUES (1, 'assistant', ?, '已存好的一行预览', ?, 'claude', 0)",
		`{"blocks":[{"type":"text","text":"正文里的结论完全不同"}]}`,
		sessionID,
	)
	require.NoError(t, err)

	msgs, err := GetConversationIndex(sessionID)
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	assert.Equal(t, "已存好的一行预览", msgs[0].Preview)
	assert.Empty(t, msgs[0].Content, "assistant content must not leave the server")
}

func TestMigrateChatMessagePreviews_BackfillsLegacyRows(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()

	sessionID := "sess-preview-migrate"
	_, err := db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, 1, 'claude', 't')", sessionID)
	require.NoError(t, err)
	res, err := db.Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (1, 'assistant', ?, ?, 'claude', 0)",
		`{"blocks":[{"type":"text","text":"迁移出来的结论"}]}`,
		sessionID,
	)
	require.NoError(t, err)
	msgID, _ := res.LastInsertId()

	require.True(t, MigrateChatMessagePreviews())

	var preview string
	require.NoError(t, db.QueryRow("SELECT preview FROM chat_history WHERE id = ?", msgID).Scan(&preview))
	assert.Equal(t, "迁移出来的结论", preview)

	// Idempotent: a second run leaves the filled row alone.
	require.True(t, MigrateChatMessagePreviews())
	require.NoError(t, db.QueryRow("SELECT preview FROM chat_history WHERE id = ?", msgID).Scan(&preview))
	assert.Equal(t, "迁移出来的结论", preview)
}

func TestGetConversationIndex_FallsBackWhenPreviewMissing(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()

	sessionID := "sess-preview-fallback"
	_, err := db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, 1, 'claude', 't')", sessionID)
	require.NoError(t, err)
	_, err = db.Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (1, 'assistant', ?, ?, 'claude', 0)",
		`{"blocks":[{"type":"text","text":"回退解析出来的结论"}]}`,
		sessionID,
	)
	require.NoError(t, err)

	msgs, err := GetConversationIndex(sessionID)
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	assert.Equal(t, "回退解析出来的结论", msgs[0].Preview, "rows without a stored preview must still render")
}

func TestChatMessagePreview_GroupStripsPrivateMentions(t *testing.T) {
	content := `{"blocks":[{"type":"text","text":"公开内容 <clawbench-mention targets=\"A\" private>SECRET</clawbench-mention>"}]}`

	groupPreview := ChatMessagePreview(content, true)
	assert.Contains(t, groupPreview, "公开内容")
	assert.NotContains(t, groupPreview, "SECRET", "a group preview must not leak a private mention")

	singlePreview := ChatMessagePreview(content, false)
	assert.Contains(t, singlePreview, "SECRET", "single-chat previews keep the literal text")
}

func TestMigrateChatMessagePreviews_SkipsOrphanRows(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()

	res, err := db.Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (1, 'assistant', ?, 'ghost-session', 'claude', 0)",
		`{"blocks":[{"type":"text","text":"孤儿行的结论"}]}`,
	)
	require.NoError(t, err)
	msgID, _ := res.LastInsertId()

	require.True(t, MigrateChatMessagePreviews())

	var preview string
	require.NoError(t, db.QueryRow("SELECT preview FROM chat_history WHERE id = ?", msgID).Scan(&preview))
	assert.Empty(t, preview, "a row without a session has no trusted policy; leave it for read-time fallback")
}
