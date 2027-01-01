package db

import (
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// 建出三个工作流表的空壳，字段只留迁移用到的那几列。
func createWorkflowMigrationTables(t *testing.T) {
	t.Helper()
	for _, ddl := range []string{
		`CREATE TABLE workflows (id TEXT PRIMARY KEY, graph_json TEXT)`,
		`CREATE TABLE workflow_runs (id TEXT PRIMARY KEY, snapshot_json TEXT, state_json TEXT, status TEXT, error TEXT DEFAULT '')`,
		`CREATE TABLE workflow_run_nodes (id TEXT PRIMARY KEY, status TEXT, error TEXT DEFAULT '')`,
	} {
		_, err := store.WriteExec(ddl)
		require.NoError(t, err)
	}
}

// 表根本不存在（新库缺表）：每个 UPDATE 都失败，迁移必须如实报 false，
// 不能装作洗完了。
func TestMigrateWorkflowGraphCleanup_MissingTablesFail(t *testing.T) {
	setupTestDBForMigrations(t)
	require.False(t, MigrateWorkflowGraphCleanup())
}

// 读出来的图 JSON 不是数组 / 是空白 / 解析不了：跳过这一行，其余行照常洗。
func TestMigrateWorkflowGraphCleanup_SkipsOddRows(t *testing.T) {
	setupTestDBForMigrations(t)
	createWorkflowMigrationTables(t)

	// nodes 不是数组（rawObjectList 失败）→ 原样返回；空串与空白跳过；非 JSON 跳过。
	_, err := store.WriteExec(`INSERT INTO workflows (id, graph_json) VALUES
		('w_odd', '{"nodes":5,"edges":[{"id":"e1","when":"always"}]}'),
		('w_blank', '   '),
		('w_bad', 'not json')`)
	require.NoError(t, err)
	// state_json 空白 / 非 JSON / JSON null 都跳过，不硬失败。
	_, err = store.WriteExec(`INSERT INTO workflow_runs (id, snapshot_json, state_json, status) VALUES
		('r_blank', '{}', '   ', 'paused'),
		('r_bad', '{}', 'not json', 'paused'),
		('r_null', '{}', 'null', 'paused')`)
	require.NoError(t, err)

	require.True(t, MigrateWorkflowGraphCleanup())

	var odd string
	require.NoError(t, store.ReadDB().QueryRow(`SELECT graph_json FROM workflows WHERE id = 'w_odd'`).Scan(&odd))
	// nodes 不是数组：node 部分没动，但 edges 的 when 照样删掉。
	require.Equal(t, `{"edges":[{"id":"e1"}],"nodes":5}`, odd)
	var state string
	require.NoError(t, store.ReadDB().QueryRow(`SELECT state_json FROM workflow_runs WHERE id = 'r_bad'`).Scan(&state))
	require.Equal(t, "not json", state)
}

// Scan 失败（列是 NULL）→ 读循环报错返回 false。
func TestMigrateWorkflowGraphCleanup_ScanFailure(t *testing.T) {
	setupTestDBForMigrations(t)
	createWorkflowMigrationTables(t)
	_, err := store.WriteExec(`INSERT INTO workflows (id, graph_json) VALUES ('w_null', NULL)`)
	require.NoError(t, err)
	require.False(t, MigrateWorkflowGraphCleanup())

	// state_json 为 NULL：图那两步正常，账本这一步 scan 失败。
	_, err = store.WriteExec(`DELETE FROM workflows`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_runs (id, snapshot_json, state_json, status) VALUES ('r_null2', '{}', NULL, 'paused')`)
	require.NoError(t, err)
	require.False(t, MigrateWorkflowGraphCleanup())
}

// 写回失败（触发器拦下 UPDATE）：迁移返回 false，数据不动。
func TestMigrateWorkflowGraphCleanup_UpdateFailure(t *testing.T) {
	setupTestDBForMigrations(t)
	createWorkflowMigrationTables(t)
	_, err := store.WriteExec(`CREATE TRIGGER block_wf BEFORE UPDATE ON workflows BEGIN SELECT RAISE(ABORT, 'blocked'); END`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflows (id, graph_json) VALUES ('w1', '{"nodes":[{"id":"n1","script":"x"}],"edges":[]}')`)
	require.NoError(t, err)
	require.False(t, MigrateWorkflowGraphCleanup())

	// 账本 state_json 的写回失败。
	_, err = store.WriteExec(`DROP TRIGGER block_wf`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TRIGGER block_run BEFORE UPDATE OF state_json ON workflow_runs BEGIN SELECT RAISE(ABORT, 'blocked'); END`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_runs (id, snapshot_json, state_json, status) VALUES ('r1', '{}', '{"rerun":{"n1":true}}', 'paused')`)
	require.NoError(t, err)
	require.False(t, MigrateWorkflowGraphCleanup())
}

// 状态归一的两条 UPDATE 失败（触发器拦下）→ 返回 false。
func TestMigrateWorkflowGraphCleanup_StatusNormalizeFailure(t *testing.T) {
	setupTestDBForMigrations(t)
	createWorkflowMigrationTables(t)
	_, err := store.WriteExec(`INSERT INTO workflow_runs (id, snapshot_json, state_json, status) VALUES ('r_f', '{}', '{}', 'failed')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TRIGGER block_run_status BEFORE UPDATE OF status ON workflow_runs BEGIN SELECT RAISE(ABORT, 'blocked'); END`)
	require.NoError(t, err)
	require.False(t, MigrateWorkflowGraphCleanup())

	_, err = store.WriteExec(`DROP TRIGGER block_run_status`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_run_nodes (id, status) VALUES ('n_f', 'failed')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TRIGGER block_node_status BEFORE UPDATE OF status ON workflow_run_nodes BEGIN SELECT RAISE(ABORT, 'blocked'); END`)
	require.NoError(t, err)
	require.False(t, MigrateWorkflowGraphCleanup())
}

// 暂停原因迁移：每条 UPDATE 失败（触发器拦下）都返回 false。
func TestMigrateWorkflowPauseReasonCodes_UpdateFailures(t *testing.T) {
	setupTestDBForMigrations(t)
	createWorkflowMigrationTables(t)
	_, err := store.WriteExec(`INSERT INTO workflow_run_nodes (id, status, error) VALUES
		('n1', 'paused', '运行超时'), ('n2', 'paused', '等待超时，无人应答'), ('n3', 'paused', '已取消')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_runs (id, status, error) VALUES ('r1', 'paused', '运行超时')`)
	require.NoError(t, err)
	for _, trg := range []string{
		`CREATE TRIGGER b1 BEFORE UPDATE OF error ON workflow_run_nodes WHEN NEW.error = 'run_timeout' BEGIN SELECT RAISE(ABORT, 'x'); END`,
		`CREATE TRIGGER b2 BEFORE UPDATE OF error ON workflow_run_nodes WHEN NEW.error = 'wait_timeout' BEGIN SELECT RAISE(ABORT, 'x'); END`,
		`CREATE TRIGGER b3 BEFORE UPDATE OF error ON workflow_run_nodes WHEN NEW.error = 'cancelled' BEGIN SELECT RAISE(ABORT, 'x'); END`,
		`CREATE TRIGGER b4 BEFORE UPDATE OF error ON workflow_runs WHEN NEW.error = 'run_timeout' BEGIN SELECT RAISE(ABORT, 'x'); END`,
	} {
		_, err := store.WriteExec(trg)
		require.NoError(t, err)
		require.False(t, MigrateWorkflowPauseReasonCodes(), trg)
	}
}

// 旧残留错误清理：每条 UPDATE 失败都返回 false。
func TestMigrateWorkflowStaleRunErrors_UpdateFailures(t *testing.T) {
	setupTestDBForMigrations(t)
	createWorkflowMigrationTables(t)
	_, err := store.WriteExec(`INSERT INTO workflow_runs (id, status, error) VALUES ('r1', 'paused', 'x 失败且没有可走的失败分支')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_run_nodes (id, status, error) VALUES
		('n1', 'paused', '已取消; 「a」没有命中任何出边'),
		('n2', 'paused', '这一步不在暂停状态，不能提交交接卡')`)
	require.NoError(t, err)

	_, err = store.WriteExec(`CREATE TRIGGER s1 BEFORE UPDATE OF error ON workflow_runs BEGIN SELECT RAISE(ABORT, 'x'); END`)
	require.NoError(t, err)
	require.False(t, MigrateWorkflowStaleRunErrors())

	_, err = store.WriteExec(`DROP TRIGGER s1`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TRIGGER s2 BEFORE UPDATE OF error ON workflow_run_nodes WHEN NEW.error = 'cancelled' BEGIN SELECT RAISE(ABORT, 'x'); END`)
	require.NoError(t, err)
	require.False(t, MigrateWorkflowStaleRunErrors())

	_, err = store.WriteExec(`DROP TRIGGER s2`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TRIGGER s3 BEFORE UPDATE OF error ON workflow_run_nodes WHEN NEW.error = '' BEGIN SELECT RAISE(ABORT, 'x'); END`)
	require.NoError(t, err)
	require.False(t, MigrateWorkflowStaleRunErrors())
}
