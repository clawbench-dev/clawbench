package db

import (
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// TestMigrateWorkflowPendingRuns：停在 pending 的手动运行连同它的空运行会话
// 一起删掉；其他状态的运行与无关会话不动；再跑一遍是空操作。
func TestMigrateWorkflowPendingRuns(t *testing.T) {
	setupTestDBForMigrations(t)

	_, err := store.WriteExec(`CREATE TABLE chat_sessions (
		id TEXT PRIMARY KEY, session_type TEXT NOT NULL DEFAULT 'chat', title TEXT NOT NULL DEFAULT ''
	)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TABLE workflow_runs (
		id TEXT PRIMARY KEY, status TEXT NOT NULL, session_id TEXT NOT NULL DEFAULT ''
	)`)
	require.NoError(t, err)

	_, err = store.WriteExec(`INSERT INTO chat_sessions (id, session_type) VALUES
		('s_pend', 'workflow'), ('s_paused', 'workflow'), ('s_chat', 'chat')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_runs (id, status, session_id) VALUES
		('r_pend', 'pending', 's_pend'),
		('r_paused', 'paused', 's_paused'),
		('r_running', 'running', ''),
		('r_old_pend', 'pending', '')`)
	require.NoError(t, err)

	require.True(t, MigrateWorkflowPendingRuns())
	require.True(t, MigrateWorkflowPendingRuns(), "再跑一遍是空操作")

	count := func(q string) int {
		var n int
		require.NoError(t, store.ReadDB().QueryRow(q).Scan(&n))
		return n
	}
	require.Equal(t, 0, count(`SELECT COUNT(*) FROM workflow_runs WHERE status = 'pending'`))
	require.Equal(t, 2, count(`SELECT COUNT(*) FROM workflow_runs`), "paused / running 的运行不动")
	require.Equal(t, 2, count(`SELECT COUNT(*) FROM chat_sessions`), "pending 运行的会话被删，其余会话不动")
	require.Equal(t, 1, count(`SELECT COUNT(*) FROM chat_sessions WHERE id = 's_chat'`))
}

// TestMigrateWorkflowPendingRuns_Registered：迁移必须登记在 dataMigrations 里。
func TestMigrateWorkflowPendingRuns_Registered(t *testing.T) {
	found := false
	for _, m := range dataMigrations {
		if m.name == migWorkflowPendingRuns {
			found = true
		}
	}
	require.True(t, found, "MigrateWorkflowPendingRuns 必须登记进 dataMigrations")
}
