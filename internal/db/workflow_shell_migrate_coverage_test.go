package db

import (
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// shellSchema 建出 MigrateWorkflowRunShellSessions 涉及的全部表（含 RAG 与 TTS）。
func shellSchema(t *testing.T) {
	t.Helper()
	for _, ddl := range []string{
		`CREATE TABLE chat_sessions (id TEXT PRIMARY KEY, session_type TEXT NOT NULL DEFAULT 'chat')`,
		`CREATE TABLE chat_history (id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, role TEXT NOT NULL, content TEXT NOT NULL)`,
		`CREATE TABLE chat_tool_calls (id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, tool_id TEXT NOT NULL)`,
		`CREATE TABLE chat_thinking (id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, text TEXT NOT NULL)`,
		`CREATE TABLE card_settlements (id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, card_id TEXT NOT NULL)`,
		`CREATE TABLE tts_summaries (id INTEGER PRIMARY KEY AUTOINCREMENT, message_id INTEGER NOT NULL)`,
		`CREATE TABLE rag_chunks (id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL)`,
		`CREATE TABLE rag_chunks_fts (rowid INTEGER PRIMARY KEY)`,
		`CREATE TABLE rag_vec (rowid INTEGER PRIMARY KEY)`,
	} {
		_, err := store.WriteExec(ddl)
		require.NoError(t, err)
	}
}

// TTS / RAG 三张表（FTS、向量、主表）按 session_id / message_id 挂在主会话上
// 的也一并清掉；节点会话的索引块不动。
func TestMigrateWorkflowRunShellSessions_RagAndTTSTables(t *testing.T) {
	setupTestDBForMigrations(t)
	shellSchema(t)

	_, err := store.WriteExec(`INSERT INTO chat_sessions (id, session_type) VALUES ('s_run', 'workflow'), ('s_node', 'workflow_node')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO chat_history (session_id, role, content) VALUES ('s_run', 'system', 'x'), ('s_node', 'assistant', 'y')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO tts_summaries (message_id) VALUES (1), (2)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO rag_chunks (id, session_id) VALUES (10, 's_run'), (11, 's_node')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO rag_chunks_fts (rowid) VALUES (10), (11)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO rag_vec (rowid) VALUES (10), (11)`)
	require.NoError(t, err)

	require.True(t, MigrateWorkflowRunShellSessions())

	count := func(q string) int {
		var n int
		require.NoError(t, store.ReadDB().QueryRow(q).Scan(&n))
		return n
	}
	require.Equal(t, 1, count(`SELECT COUNT(*) FROM tts_summaries`), "主会话消息的 TTS 摘要要清掉，节点会话的留着")
	require.Equal(t, 1, count(`SELECT COUNT(*) FROM rag_chunks`), "节点会话的索引块不动")
	require.Equal(t, 1, count(`SELECT COUNT(*) FROM rag_chunks_fts`))
	require.Equal(t, 1, count(`SELECT COUNT(*) FROM rag_vec`))
}

// 每一张表的 DELETE 失败（触发器拦下）都要如实返回 false，不能装作洗完了。
func TestMigrateWorkflowRunShellSessions_DeleteFailures(t *testing.T) {
	tables := []string{"tts_summaries", "rag_chunks_fts", "rag_vec", "rag_chunks", "chat_tool_calls", "chat_history"}
	for _, table := range tables {
		t.Run(table, func(t *testing.T) {
			setupTestDBForMigrations(t)
			shellSchema(t)
			_, err := store.WriteExec(`INSERT INTO chat_sessions (id, session_type) VALUES ('s_run', 'workflow')`)
			require.NoError(t, err)
			_, err = store.WriteExec(`INSERT INTO chat_history (session_id, role, content) VALUES ('s_run', 'system', 'x')`)
			require.NoError(t, err)
			_, err = store.WriteExec(`INSERT INTO rag_chunks (id, session_id) VALUES (10, 's_run')`)
			require.NoError(t, err)
			_, err = store.WriteExec(`INSERT INTO rag_chunks_fts (rowid) VALUES (10)`)
			require.NoError(t, err)
			_, err = store.WriteExec(`INSERT INTO rag_vec (rowid) VALUES (10)`)
			require.NoError(t, err)
			_, err = store.WriteExec(`INSERT INTO chat_tool_calls (session_id, tool_id) VALUES ('s_run', 't1')`)
			require.NoError(t, err)
			_, err = store.WriteExec(`INSERT INTO tts_summaries (message_id) VALUES (1)`)
			require.NoError(t, err)
			_, err = store.WriteExec(`CREATE TRIGGER block_del BEFORE DELETE ON ` + table + ` BEGIN SELECT RAISE(ABORT, 'blocked'); END`)
			require.NoError(t, err)

			require.False(t, MigrateWorkflowRunShellSessions())
		})
	}
}

// 停在 pending 的运行删除失败（触发器拦下）→ 返回 false。
func TestMigrateWorkflowPendingRuns_DeleteFailures(t *testing.T) {
	for _, table := range []string{"chat_sessions", "workflow_runs"} {
		t.Run(table, func(t *testing.T) {
			setupTestDBForMigrations(t)
			_, err := store.WriteExec(`CREATE TABLE chat_sessions (id TEXT PRIMARY KEY, session_type TEXT NOT NULL DEFAULT 'chat')`)
			require.NoError(t, err)
			_, err = store.WriteExec(`CREATE TABLE workflow_runs (id TEXT PRIMARY KEY, status TEXT NOT NULL, session_id TEXT NOT NULL DEFAULT '')`)
			require.NoError(t, err)
			_, err = store.WriteExec(`INSERT INTO chat_sessions (id, session_type) VALUES ('s_pend', 'workflow')`)
			require.NoError(t, err)
			_, err = store.WriteExec(`INSERT INTO workflow_runs (id, status, session_id) VALUES ('r_pend', 'pending', 's_pend')`)
			require.NoError(t, err)
			_, err = store.WriteExec(`CREATE TRIGGER block_del BEFORE DELETE ON ` + table + ` BEGIN SELECT RAISE(ABORT, 'blocked'); END`)
			require.NoError(t, err)

			require.False(t, MigrateWorkflowPendingRuns())
		})
	}
}

// 表缺失（UPDATE 全部失败）→ 迁移如实报 false。
func TestMigrateWorkflowEdgeDefault_MissingTablesFail(t *testing.T) {
	setupTestDBForMigrations(t)
	require.False(t, MigrateWorkflowEdgeDefault())
}
