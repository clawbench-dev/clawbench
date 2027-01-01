package db

import (
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// TestMigrateWorkflowPauseReasonCodes：几条固定的中文暂停原因归一成代码，
// 其它句子原样留着；再跑一遍是空操作。
func TestMigrateWorkflowPauseReasonCodes(t *testing.T) {
	setupTestDBForMigrations(t)

	_, err := store.WriteExec(`CREATE TABLE workflow_runs (
		id TEXT PRIMARY KEY, status TEXT NOT NULL, error TEXT NOT NULL DEFAULT ''
	)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TABLE workflow_run_nodes (
		id TEXT PRIMARY KEY, status TEXT NOT NULL, error TEXT NOT NULL DEFAULT ''
	)`)
	require.NoError(t, err)

	_, err = store.WriteExec(`INSERT INTO workflow_run_nodes (id, status, error) VALUES
		('n1', 'paused', '运行超时'),
		('n2', 'paused', '等待超时，无人应答'),
		('n3', 'paused', '已取消'),
		('n4', 'paused', '还没写出交接卡')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_runs (id, status, error) VALUES
		('r1', 'paused', '运行超时'),
		('r2', 'paused', '边 e5 超过循环上限 3 次')`)
	require.NoError(t, err)

	require.True(t, MigrateWorkflowPauseReasonCodes())
	require.True(t, MigrateWorkflowPauseReasonCodes(), "再跑一遍是空操作")

	errOf := func(table, id string) string {
		var e string
		require.NoError(t, store.ReadDB().QueryRow(`SELECT error FROM `+table+` WHERE id = ?`, id).Scan(&e))
		return e
	}
	require.Equal(t, "run_timeout", errOf("workflow_run_nodes", "n1"))
	require.Equal(t, "wait_timeout", errOf("workflow_run_nodes", "n2"))
	require.Equal(t, "cancelled", errOf("workflow_run_nodes", "n3"))
	require.Equal(t, "还没写出交接卡", errOf("workflow_run_nodes", "n4"), "认不出的老句子原样留着")
	require.Equal(t, "run_timeout", errOf("workflow_runs", "r1"))
	require.Equal(t, "边 e5 超过循环上限 3 次", errOf("workflow_runs", "r2"))
}

// TestMigrateWorkflowPauseReason_Registered：迁移必须登记在 dataMigrations 里。
func TestMigrateWorkflowPauseReason_Registered(t *testing.T) {
	found := false
	for _, m := range dataMigrations {
		if m.name == migWorkflowPauseReason {
			found = true
		}
	}
	require.True(t, found, "MigrateWorkflowPauseReasonCodes 必须登记进 dataMigrations")
}
