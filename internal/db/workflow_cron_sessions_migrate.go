package db

import (
	"log/slog"

	"clawbench/internal/store"
)

// migWorkflowCronSessions is the ledger name of the workflow-cron session split.
const migWorkflowCronSessions = "migWorkflowCronSessions"

// MigrateWorkflowCronSessions converts every CRON-triggered workflow run's
// session from the visible 'workflow' type to the hidden 'workflow_cron' type.
//
// Why: a workflow run session is one chat_sessions row per run, and the
// visible whitelist (store.VisibleSessionTypeInClause) included 'workflow', so
// every scheduled run left a row in the conversation list — one row per cron
// tick, indistinguishable from a manually started run. A scheduled run is
// reached from the task detail (its task_executions row points at the session),
// so it must stay out of the list, like a task execution's own 'scheduled'
// session.
//
// The link is workflow_runs: trigger='cron' rows name the session they own.
// New cron runs are created with 'workflow_cron' directly (see
// internal/plugin/workflow/service.go CreateRun), so this only has to fix
// history. Idempotent: after it runs no 'workflow' session has a cron run
// pointing at it.
func MigrateWorkflowCronSessions() bool {
	res, err := store.WriteExec(
		`UPDATE chat_sessions SET session_type = ?
		  WHERE session_type = ?
		    AND id IN (SELECT session_id FROM workflow_runs WHERE trigger = 'cron' AND session_id != '')`,
		store.SessionTypeWorkflowCron, store.SessionTypeWorkflow,
	)
	if err != nil {
		slog.Error("workflow cron session migration failed", "err", err)
		return false
	}
	if n, nErr := res.RowsAffected(); nErr == nil && n > 0 {
		slog.Info("converted cron workflow run sessions to workflow_cron", "rows", n)
	}
	return true
}
