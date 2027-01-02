package service

import (
	"testing"

	"github.com/stretchr/testify/require"

	"clawbench/internal/store"
)

// 会话列表的运行摘要只该带「现在真的停在等你处理」的节点。
//
// 节点行是历史（同一步每次执行一行）：同一步被后续轮次跑成功后，早先那条
// paused 的记录还留在表里。只看行状态会把历史当现状——列表行挂着一个早已
// 被取代的「已暂停」节点、pausedCount 也对不上账本。
func TestGetWorkflowRunBriefs_OnlyCountsNodesPausedInTheLedger(t *testing.T) {
	cleanup := notificationWriteTestDB(t)
	defer cleanup()

	_, err := store.WriteExec(`CREATE TABLE IF NOT EXISTS workflow_runs (
		id TEXT PRIMARY KEY, workflow_id TEXT NOT NULL, workflow_name TEXT NOT NULL DEFAULT '',
		project_id INTEGER NOT NULL DEFAULT 0, snapshot_json TEXT NOT NULL DEFAULT '{}',
		state_json TEXT NOT NULL DEFAULT '{}', input TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'paused', wait_reason TEXT NOT NULL DEFAULT '',
		trigger TEXT NOT NULL DEFAULT 'manual', trigger_ref TEXT NOT NULL DEFAULT '',
		session_id TEXT NOT NULL DEFAULT '', total_nodes INTEGER NOT NULL DEFAULT 0,
		done_nodes INTEGER NOT NULL DEFAULT 0, skipped_nodes INTEGER NOT NULL DEFAULT 0,
		current_node TEXT NOT NULL DEFAULT '', round INTEGER NOT NULL DEFAULT 0,
		error TEXT NOT NULL DEFAULT '', started_at DATETIME, finished_at TEXT NOT NULL DEFAULT '',
		updated_at DATETIME)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TABLE IF NOT EXISTS workflow_run_nodes (
		id TEXT PRIMARY KEY, run_id TEXT NOT NULL, node_id TEXT NOT NULL,
		node_name TEXT NOT NULL DEFAULT '', node_type TEXT NOT NULL DEFAULT 'agent',
		agent_id TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
		iteration INTEGER NOT NULL DEFAULT 0, exec_seq INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'running', session_id TEXT NOT NULL DEFAULT '',
		message_id INTEGER NOT NULL DEFAULT 0, input_prompt TEXT NOT NULL DEFAULT '',
		output TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '',
		started_at DATETIME, finished_at TEXT NOT NULL DEFAULT '')`)
	require.NoError(t, err)

	// 账本：a 已经 succeeded（后续轮次跑成功），b 才是现在停在 paused 的那一步。
	stateJSON := `{"nodeStatuses":{"a":"succeeded","b":"paused"}}`
	_, err = store.WriteExec(
		`INSERT INTO workflow_runs (id, workflow_id, session_id, status, state_json) VALUES ('wfr-1', 'wf-1', 'run-session', 'paused', ?)`,
		stateJSON,
	)
	require.NoError(t, err)
	// a 的历史行还是 paused（旧轮次留下的），b 的 paused 行是现状。
	_, err = store.WriteExec(
		`INSERT INTO workflow_run_nodes (id, run_id, node_id, node_name, status, error, session_id) VALUES ('wfn-a-old', 'wfr-1', 'a', '实施', 'paused', 'timeout', 'node-a')`,
	)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO workflow_run_nodes (id, run_id, node_id, node_name, status, error, session_id) VALUES ('wfn-b', 'wfr-1', 'b', '评审', 'paused', 'no_handoff', 'node-b')`,
	)
	require.NoError(t, err)

	briefs := GetWorkflowRunBriefsForSessions([]string{"run-session"})
	b := briefs["run-session"]
	require.NotNil(t, b)
	require.Equal(t, 1, b.PausedCount, "只有账本说 paused 的那一步算等你处理")
	require.Len(t, b.Nodes, 1)
	require.Equal(t, "b", b.Nodes[0].NodeID, "历史 paused 行不能进列表摘要")

	// 已取消的运行停着但不再催你：节点行还是 paused，摘要里也不挂节点子行。
	_, err = store.WriteExec(`UPDATE workflow_runs SET status = 'cancelled' WHERE id = 'wfr-1'`)
	require.NoError(t, err)
	briefs = GetWorkflowRunBriefsForSessions([]string{"run-session"})
	b = briefs["run-session"]
	require.NotNil(t, b)
	require.Equal(t, 0, b.PausedCount, "已取消的运行不报已暂停")
	require.Empty(t, b.Nodes, "已取消的运行不挂节点子行")
}

// 正在执行的节点同样以账本为准：账本说 running 的那一步要挂进列表摘要，
// 同一步早先留下的历史行（paused / succeeded）不能顶替它，也不能把它筛掉。
func TestGetWorkflowRunBriefs_KeepsRunningNodeFromTheLedger(t *testing.T) {
	cleanup := notificationWriteTestDB(t)
	defer cleanup()

	_, err := store.WriteExec(`CREATE TABLE IF NOT EXISTS workflow_runs (
		id TEXT PRIMARY KEY, workflow_id TEXT NOT NULL, workflow_name TEXT NOT NULL DEFAULT '',
		project_id INTEGER NOT NULL DEFAULT 0, snapshot_json TEXT NOT NULL DEFAULT '{}',
		state_json TEXT NOT NULL DEFAULT '{}', input TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'paused', wait_reason TEXT NOT NULL DEFAULT '',
		trigger TEXT NOT NULL DEFAULT 'manual', trigger_ref TEXT NOT NULL DEFAULT '',
		session_id TEXT NOT NULL DEFAULT '', total_nodes INTEGER NOT NULL DEFAULT 0,
		done_nodes INTEGER NOT NULL DEFAULT 0, skipped_nodes INTEGER NOT NULL DEFAULT 0,
		current_node TEXT NOT NULL DEFAULT '', round INTEGER NOT NULL DEFAULT 0,
		error TEXT NOT NULL DEFAULT '', started_at DATETIME, finished_at TEXT NOT NULL DEFAULT '',
		updated_at DATETIME)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TABLE IF NOT EXISTS workflow_run_nodes (
		id TEXT PRIMARY KEY, run_id TEXT NOT NULL, node_id TEXT NOT NULL,
		node_name TEXT NOT NULL DEFAULT '', node_type TEXT NOT NULL DEFAULT 'agent',
		agent_id TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
		iteration INTEGER NOT NULL DEFAULT 0, exec_seq INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'running', session_id TEXT NOT NULL DEFAULT '',
		message_id INTEGER NOT NULL DEFAULT 0, input_prompt TEXT NOT NULL DEFAULT '',
		output TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '',
		started_at DATETIME, finished_at TEXT NOT NULL DEFAULT '')`)
	require.NoError(t, err)

	// 账本：a 正在执行。
	_, err = store.WriteExec(
		`INSERT INTO workflow_runs (id, workflow_id, session_id, status, state_json) VALUES ('wfr-2', 'wf-1', 'run-session-2', 'running', ?)`,
		`{"nodeStatuses":{"a":"running"}}`,
	)
	require.NoError(t, err)
	// a 早先那次执行的 paused 行还留在表里，不能冒充现状。
	_, err = store.WriteExec(
		`INSERT INTO workflow_run_nodes (id, run_id, node_id, node_name, status, error, session_id) VALUES ('wfn-a-old', 'wfr-2', 'a', '实施', 'paused', 'timeout', 'node-a-old')`,
	)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO workflow_run_nodes (id, run_id, node_id, node_name, status, session_id) VALUES ('wfn-a-now', 'wfr-2', 'a', '实施', 'running', 'node-a-now')`,
	)
	require.NoError(t, err)

	briefs := GetWorkflowRunBriefsForSessions([]string{"run-session-2"})
	b := briefs["run-session-2"]
	require.NotNil(t, b)
	require.Equal(t, 0, b.PausedCount, "running 的节点不算已暂停")
	require.Len(t, b.Nodes, 1, "账本说 running 的节点要挂进列表摘要")
	require.Equal(t, "wfn-a-now", b.Nodes[0].ID, "只留账本说 running 的那条执行行")
	require.Equal(t, "running", b.Nodes[0].Status)
}
