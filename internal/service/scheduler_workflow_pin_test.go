package service

import (
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// A workflow run writes many assistant replies (one per node), each in its own
// node session — the run session is a shell with no chat_history of its own. So
// it has no single "this run's reply". The execution detail page joins
// chat_history on task_executions.message_id; leaving it 0 rendered a bare
// "No text output" over a run that answered at length (that is what the browser
// walkthrough hit). Settling must pin the run's LAST assistant reply — taken
// across its node sessions — so the result is viewable.
func TestSettleWorkflowTaskRun_PinsLastAssistantMessage(t *testing.T) {
	setupSchedulerExecDB(t)
	_, err := store.WriteExec(`ALTER TABLE task_executions ADD COLUMN workflow_run_id TEXT NOT NULL DEFAULT ''`)
	require.NoError(t, err)
	for _, ddl := range []string{dbschema.WorkflowRunsDDL, dbschema.WorkflowRunNodesDDL} {
		_, err = store.WriteExec(ddl)
		require.NoError(t, err)
	}

	_, err = store.WriteExec(`INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, repeat_mode, status)
		VALUES (0, 'wf task', '* * * * *', '', '', 'unlimited', 'active')`)
	require.NoError(t, err)

	// 主会话（壳，没有聊天记录）+ 两条节点会话。
	_, err = store.WriteExec(`INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES ('run-sess', 0, 'workflow', 'wf', 'workflow')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES ('node-1', 0, 'claude', 'step 1', 'workflow_node')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES ('node-2', 0, 'claude', 'step 2', 'workflow_node')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_runs (id, workflow_id, snapshot_json, status, session_id) VALUES ('wfr_pin', 'wf', '{}', 'succeeded', 'run-sess')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_run_nodes (id, run_id, node_id, node_name, status, session_id) VALUES
		('exec-1', 'wfr_pin', 'n1', 'step 1', 'succeeded', 'node-1'),
		('exec-2', 'wfr_pin', 'n2', 'step 2', 'succeeded', 'node-2')`)
	require.NoError(t, err)

	for _, row := range []struct{ session, role, content string }{
		{"node-1", "assistant", `{"blocks":[]}`},
		{"node-2", "assistant", `{"blocks":[{"type":"text","text":"final"}]}`},
	} {
		_, err = store.WriteExec(
			`INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (0, ?, ?, ?, 'builtin', 0)`,
			row.role, row.content, row.session,
		)
		require.NoError(t, err)
	}

	_, err = store.WriteExec(`INSERT INTO task_executions (task_id, session_id, trigger_type, status, workflow_run_id)
		VALUES (1, 'run-sess', 'auto', 'running', 'wfr_pin')`)
	require.NoError(t, err)

	SettleWorkflowTaskRun("wfr_pin", "completed", "")

	var status string
	var msgID int64
	require.NoError(t, store.ReadDB().QueryRow(
		`SELECT status, message_id FROM task_executions WHERE workflow_run_id = 'wfr_pin'`).Scan(&status, &msgID))
	require.Equal(t, "completed", status)
	require.NotZero(t, msgID, "settling must pin the run's last assistant reply")

	var content, sid string
	require.NoError(t, store.ReadDB().QueryRow(`SELECT content, session_id FROM chat_history WHERE id = ?`, msgID).Scan(&content, &sid))
	require.Contains(t, content, "final")
	require.Equal(t, "node-2", sid, "pin comes from the run's node sessions, not the run session")
}

// A timed-out (cancelled) workflow run settles its execution row to failed,
// and can later be resumed to completion. The second settle must NOT rewrite
// that verdict or notify again.
func TestSettleWorkflowTaskRun_DoesNotRewriteSettledExecution(t *testing.T) {
	setupSchedulerExecDB(t)
	_, err := store.WriteExec(`ALTER TABLE task_executions ADD COLUMN workflow_run_id TEXT NOT NULL DEFAULT ''`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, repeat_mode, status)
		VALUES (0, 'wf task', '* * * * *', '', '', 'unlimited', 'active')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO task_executions (task_id, session_id, trigger_type, status, workflow_run_id)
		VALUES (1, 'run-sess', 'auto', 'failed', 'wfr_settled')`)
	require.NoError(t, err)

	SettleWorkflowTaskRun("wfr_settled", "completed", "")

	var status string
	require.NoError(t, store.ReadDB().QueryRow(
		`SELECT status FROM task_executions WHERE workflow_run_id = 'wfr_settled'`).Scan(&status))
	require.Equal(t, "failed", status, "an already-settled execution keeps its verdict")
}
