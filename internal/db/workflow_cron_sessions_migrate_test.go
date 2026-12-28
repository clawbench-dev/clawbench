package db

import (
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// TestMigrateWorkflowCronSessions：历史里 trigger='cron' 的工作流运行会话从
// 可见的 'workflow' 改成隐藏的 'workflow_cron'，手动运行与会话其他行不动。
func TestMigrateWorkflowCronSessions(t *testing.T) {
	setupTestDBForMigrations(t)

	_, err := store.WriteExec(`CREATE TABLE chat_sessions (
		id TEXT PRIMARY KEY, project_id INTEGER NOT NULL, backend TEXT NOT NULL,
		title TEXT NOT NULL, session_type TEXT NOT NULL DEFAULT 'chat'
	)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TABLE workflow_runs (
		id TEXT PRIMARY KEY, workflow_id TEXT NOT NULL, workflow_name TEXT NOT NULL DEFAULT '',
		project_id INTEGER NOT NULL DEFAULT 0, snapshot_json TEXT NOT NULL DEFAULT '{}',
		state_json TEXT NOT NULL DEFAULT '{}', input TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL, wait_reason TEXT NOT NULL DEFAULT '', unattended INTEGER NOT NULL DEFAULT 0,
		trigger TEXT NOT NULL DEFAULT 'manual', trigger_ref TEXT NOT NULL DEFAULT '',
		session_id TEXT NOT NULL DEFAULT '', total_nodes INTEGER NOT NULL DEFAULT 0,
		done_nodes INTEGER NOT NULL DEFAULT 0, skipped_nodes INTEGER NOT NULL DEFAULT 0,
		current_node TEXT NOT NULL DEFAULT '', round INTEGER NOT NULL DEFAULT 0,
		error TEXT NOT NULL DEFAULT '', started_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		finished_at TEXT NOT NULL DEFAULT '', updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)

	for _, row := range []struct {
		id, st string
	}{
		{"s_cron", store.SessionTypeWorkflow},
		{"s_manual", store.SessionTypeWorkflow},
		{"s_chat", store.SessionTypeChat},
	} {
		_, err = store.WriteExec(
			`INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES (?, 1, 'workflow', 't', ?)`,
			row.id, row.st)
		require.NoError(t, err)
	}
	_, err = store.WriteExec(`INSERT INTO workflow_runs (id, workflow_id, status, trigger, session_id) VALUES ('r1', 'wf', 'succeeded', 'cron', 's_cron')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_runs (id, workflow_id, status, trigger, session_id) VALUES ('r2', 'wf', 'succeeded', 'manual', 's_manual')`)
	require.NoError(t, err)

	require.True(t, MigrateWorkflowCronSessions())

	st := func(id string) string {
		var s string
		require.NoError(t, store.ReadDB().QueryRow("SELECT session_type FROM chat_sessions WHERE id = ?", id).Scan(&s))
		return s
	}
	require.Equal(t, store.SessionTypeWorkflowCron, st("s_cron"), "cron 运行会话改成隐藏类型")
	require.Equal(t, store.SessionTypeWorkflow, st("s_manual"), "手动运行会话仍是可见的 workflow")
	require.Equal(t, store.SessionTypeChat, st("s_chat"), "普通会话不动")

	// 幂等：再跑一次没有可改的行。
	require.True(t, MigrateWorkflowCronSessions())
}
