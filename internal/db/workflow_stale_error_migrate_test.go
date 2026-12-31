package db

import (
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// TestMigrateWorkflowStaleRunErrors：旧状态模型写下的残留错误文案被清掉 /
// 归一，新模型的正常原因不受影响；再跑一遍是空操作。
func TestMigrateWorkflowStaleRunErrors(t *testing.T) {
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
		('n1', 'paused', '已取消; 「修改润色」没有命中任何出边'),
		('n2', 'paused', '这一步不在暂停状态，不能提交交接卡'),
		('n3', 'paused', 'no_edge'),
		('n4', 'paused', '')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_runs (id, status, error) VALUES
		('r1', 'paused', '「本地预检」失败且没有可走的失败分支：已取消; 「本地预检」没有命中任何出边'),
		('r2', 'paused', 'run_timeout')`)
	require.NoError(t, err)

	require.True(t, MigrateWorkflowStaleRunErrors())
	require.True(t, MigrateWorkflowStaleRunErrors(), "再跑一遍是空操作")

	errOf := func(table, id string) string {
		var e string
		require.NoError(t, store.ReadDB().QueryRow(`SELECT error FROM `+table+` WHERE id = ?`, id).Scan(&e))
		return e
	}
	require.Equal(t, "cancelled", errOf("workflow_run_nodes", "n1"))
	require.Equal(t, "", errOf("workflow_run_nodes", "n2"))
	require.Equal(t, "no_edge", errOf("workflow_run_nodes", "n3"), "新模型的原因代码不动")
	require.Equal(t, "", errOf("workflow_run_nodes", "n4"))
	require.Equal(t, "", errOf("workflow_runs", "r1"))
	require.Equal(t, "run_timeout", errOf("workflow_runs", "r2"), "新模型的原因代码不动")
}

// TestMigrateWorkflowStaleRunError_Registered：迁移必须登记在 dataMigrations 里。
func TestMigrateWorkflowStaleRunError_Registered(t *testing.T) {
	found := false
	for _, m := range dataMigrations {
		if m.name == migWorkflowStaleRunError {
			found = true
		}
	}
	require.True(t, found, "MigrateWorkflowStaleRunErrors 必须登记进 dataMigrations")
}
