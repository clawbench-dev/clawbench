package service

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/db"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// setupContinuationDB 起一套生产 schema 的库（db.InitDB，避免手抄 DDL 与生产漂移）。
func setupContinuationDB(t *testing.T) {
	t.Helper()
	tmpDir := t.TempDir()
	origBinDir, origDataDir := model.BinDir, model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	t.Cleanup(func() {
		model.BinDir = origBinDir
		model.DataDir = origDataDir
	})
	restoreDB := store.SnapshotDBForTest()
	t.Cleanup(restoreDB)
	require.NoError(t, db.InitDB())
	t.Cleanup(store.Close)
}

// discardContinuedSession 是续接中途失败时的回滚：半成品会话连同它复制出来的
// 子行都要清掉。留着那行（source_session_id 已写）会让去重检查永远返回这条坏
// 会话，「继续对话」再也点不动。
func TestDiscardContinuedSessionRemovesRowAndChildren(t *testing.T) {
	setupContinuationDB(t)

	sid, err := CreateSession("/project", "claude", "半成品", "", "", "user", "chat")
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO chat_history (project_id, session_id, role, content) VALUES (0, ?, 'user', '半成品消息')`, sid)
	require.NoError(t, err)

	discardContinuedSession(sid)

	var n int
	require.NoError(t, store.ReadDB().QueryRow(`SELECT COUNT(*) FROM chat_sessions WHERE id = ?`, sid).Scan(&n))
	assert.Equal(t, 0, n, "半成品会话行要删掉")
	require.NoError(t, store.ReadDB().QueryRow(`SELECT COUNT(*) FROM chat_history WHERE session_id = ?`, sid).Scan(&n))
	assert.Equal(t, 0, n, "它复制出来的消息也要删掉")

	// 空 id 直接返回，不报错也不动别的行。
	discardContinuedSession("")
}

// 一个源会话都没有时直接返回空 id 映射，不发查询。
func TestCopyMessagesFromSessionsEmptyInput(t *testing.T) {
	setupContinuationDB(t)

	idMap, err := copyMessagesFromSessions(nil, "target")
	require.NoError(t, err)
	assert.Empty(t, idMap)
}

// copiedCardIDs 只认带卡片的合法 JSON；正文不是 JSON（模型输出的普通文本）
// 直接跳过，不影响其它消息里的卡片。
func TestCopiedCardIDsSkipsMalformedContent(t *testing.T) {
	setupContinuationDB(t)

	src, err := CreateSession("/project", "claude", "源", "", "", "user", "chat")
	require.NoError(t, err)
	dst, err := CreateSession("/project", "claude", "目标", "", "", "user", "chat")
	require.NoError(t, err)

	insert := func(content string) int64 {
		res, ierr := store.WriteExec(
			`INSERT INTO chat_history (project_id, session_id, role, content, streaming) VALUES (0, ?, 'assistant', ?, 0)`,
			src, content)
		require.NoError(t, ierr)
		id, _ := res.LastInsertId()
		return id
	}
	plain := insert("这是一段普通文本，不是 JSON")
	broken := insert(`{"blocks":[{"type":"card"`) // 截断的 JSON
	good := insert(`{"blocks":[{"type":"card","id":"c1","name":"确认卡"}]}`)
	nonCard := insert(`{"blocks":[{"type":"text","text":"正文"}]}`)

	idMap := map[int64]int64{plain: 101, broken: 102, good: 103, nonCard: 104}
	got, err := copiedCardIDs(idMap, src)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"c1": "确认卡"}, got, "只有合法的卡片块会被收进来")
	assert.Equal(t, dst, dst)
}
