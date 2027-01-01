package service

import (
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// A workflow task writes MANY assistant replies (one per node) into ONE run
// session, so it has no single "this run's reply". The execution detail page
// joins chat_history on task_executions.message_id; leaving it 0 rendered a
// bare "No text output" over a run that answered at length (that is what the
// browser walkthrough hit). Settling must pin the run's LAST assistant reply
// so the result is viewable.
func TestSettleWorkflowTaskRun_PinsLastAssistantMessage(t *testing.T) {
	setupSchedulerExecDB(t)
	_, err := store.WriteExec(`ALTER TABLE task_executions ADD COLUMN workflow_run_id TEXT NOT NULL DEFAULT ''`)
	require.NoError(t, err)

	_, err = store.WriteExec(`INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, repeat_mode, status)
		VALUES (0, 'wf task', '* * * * *', '', '', 'unlimited', 'active')`)
	require.NoError(t, err)

	for _, row := range []struct{ role, content string }{
		{"assistant", `{"blocks":[]}`},
		{"system", "step"},
		{"assistant", `{"blocks":[{"type":"text","text":"final"}]}`},
	} {
		_, err = store.WriteExec(
			`INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (0, ?, ?, 'run-sess', 'builtin', 0)`,
			row.role, row.content,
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

	var content string
	require.NoError(t, store.ReadDB().QueryRow(`SELECT content FROM chat_history WHERE id = ?`, msgID).Scan(&content))
	require.Contains(t, content, "final")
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
