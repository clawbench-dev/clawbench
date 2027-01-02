package db

import (
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// TestMigrateWorkflowRunShellSessions：主会话（workflow / workflow_cron）名下的
// chat_history 行及其工具 / 思考明细被删掉；节点会话与普通会话的行一条不动；
// 再跑一遍是空操作。
func TestMigrateWorkflowRunShellSessions(t *testing.T) {
	setupTestDBForMigrations(t)

	_, err := store.WriteExec(`CREATE TABLE chat_sessions (
		id TEXT PRIMARY KEY, session_type TEXT NOT NULL DEFAULT 'chat'
	)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TABLE chat_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, role TEXT NOT NULL, content TEXT NOT NULL
	)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TABLE chat_tool_calls (
		id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, tool_id TEXT NOT NULL
	)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TABLE chat_thinking (
		id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, text TEXT NOT NULL
	)`)
	require.NoError(t, err)
	// 派生表：按 session_id 挂在主会话上的也要清（测试 schema 里只建这两张，
	// 其余表不存在时迁移要能跳过）。
	_, err = store.WriteExec(`CREATE TABLE queued_messages (
		id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, content TEXT NOT NULL
	)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TABLE card_settlements (
		id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, card_id TEXT NOT NULL
	)`)
	require.NoError(t, err)

	_, err = store.WriteExec(`INSERT INTO chat_sessions (id, session_type) VALUES
		('s_run', 'workflow'), ('s_cron', 'workflow_cron'), ('s_node', 'workflow_node'), ('s_chat', 'chat')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO chat_history (session_id, role, content) VALUES
		('s_run', 'system', '运行开始'),
		('s_run', 'user', '用户输入'),
		('s_cron', 'system', '运行完成'),
		('s_node', 'assistant', '节点产出'),
		('s_chat', 'user', '普通消息')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO chat_tool_calls (session_id, tool_id) VALUES ('s_run', 't1'), ('s_node', 't2')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO chat_thinking (session_id, text) VALUES ('s_run', 'x'), ('s_node', 'y')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO queued_messages (session_id, content) VALUES ('s_run', 'q'), ('s_node', 'q2')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO card_settlements (session_id, card_id) VALUES ('s_run', 'c1'), ('s_node', 'c2')`)
	require.NoError(t, err)

	require.True(t, MigrateWorkflowRunShellSessions())
	require.True(t, MigrateWorkflowRunShellSessions(), "再跑一遍是空操作")

	count := func(q string, args ...any) int {
		var n int
		require.NoError(t, store.ReadDB().QueryRow(q, args...).Scan(&n))
		return n
	}
	require.Equal(t, 0, count(`SELECT COUNT(*) FROM chat_history WHERE session_id IN ('s_run', 's_cron')`),
		"主会话名下的聊天记录全删")
	require.Equal(t, 1, count(`SELECT COUNT(*) FROM chat_history WHERE session_id = 's_node'`), "节点会话不动")
	require.Equal(t, 1, count(`SELECT COUNT(*) FROM chat_history WHERE session_id = 's_chat'`), "普通会话不动")
	require.Equal(t, 1, count(`SELECT COUNT(*) FROM chat_tool_calls WHERE session_id = 's_node'`))
	require.Equal(t, 0, count(`SELECT COUNT(*) FROM chat_tool_calls WHERE session_id = 's_run'`))
	require.Equal(t, 1, count(`SELECT COUNT(*) FROM chat_thinking WHERE session_id = 's_node'`))
	require.Equal(t, 0, count(`SELECT COUNT(*) FROM chat_thinking WHERE session_id = 's_run'`))
	require.Equal(t, 1, count(`SELECT COUNT(*) FROM queued_messages WHERE session_id = 's_node'`))
	require.Equal(t, 0, count(`SELECT COUNT(*) FROM queued_messages WHERE session_id = 's_run'`), "主会话的遗留排队消息要清掉")
	require.Equal(t, 1, count(`SELECT COUNT(*) FROM card_settlements WHERE session_id = 's_node'`))
	require.Equal(t, 0, count(`SELECT COUNT(*) FROM card_settlements WHERE session_id = 's_run'`))
}

// 迁移必须登记进 dataMigrations。
func TestMigrateWorkflowRunShellSessions_Registered(t *testing.T) {
	found := false
	for _, m := range dataMigrations {
		if m.name == migWorkflowRunShellSessions {
			found = true
		}
	}
	require.True(t, found, "MigrateWorkflowRunShellSessions 必须登记进 dataMigrations")
}
