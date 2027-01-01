package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"clawbench/internal/dbschema"

	"clawbench/internal/agentcore"
	"clawbench/internal/agentstore"
	"clawbench/internal/ai"
	"clawbench/internal/kb"
	"clawbench/internal/rag"
	"clawbench/internal/skill"
	"clawbench/internal/store"
)

// Sentinel errors returned by DeleteProjectData so the handler can map them to
// distinct HTTP statuses without string matching.
var (
	// ErrProjectNotFound: no project row has the given id.
	ErrProjectNotFound = errors.New("project not found")
	// ErrProjectDeleteForbidden: the id is the reserved global-scope sentinel.
	ErrProjectDeleteForbidden = errors.New("project cannot be deleted")
	// ErrProjectHasRunningSessions: a session in the project is currently
	// running; deleting would strand its runner.
	ErrProjectHasRunningSessions = errors.New("project has running sessions")
)

// projectScopedDeleteTables are the tables whose ownership is the project
// itself (no session linkage), so a plain project_id match is exact.
var projectScopedDeleteTables = []string{
	dbschema.TableChatQuickSend,
	dbschema.TableRecentProjects,
	"file_shares",
	dbschema.TableProjectForges,
	dbschema.TableSessionTags,
	"scheduled_tasks",
	dbschema.TableTerminalQuickCommands,
	// Command history is scoped per project too (global rows have project_id
	// NULL and are deliberately untouched). Without this the rows survive the
	// project forever: project_id no longer resolves, so nothing can list them.
	"terminal_command_history",
	// Meeting records and everything hanging off them. Without these the rows
	// become unreachable orphans: project_id no longer resolves after the
	// project is gone, so nothing can list or delete them again.
	"live_notes",
	"live_notes_segments",
	"live_notes_chat",
	// The file timeline and the screen-share log are keyed by the share token
	// and scoped by project_id like the rest of the meeting tables; omitting
	// them left them behind for good (no other statement deletes from either).
	"live_notes_files",
	"live_notes_screen",
	"live_notes_shots",
}

// projectTokenScopedDeleteTables are meeting tables keyed by the share token
// with NO project_id column. They are deleted by a token subquery, and must go
// BEFORE live_notes (which the generic list removes) disappears.
var projectTokenScopedDeleteTables = []string{
	"live_notes_artifacts",
	"live_notes_audio",
	// Diarization results are keyed by (token, channel) and carry no
	// project_id; the token subquery is the only thing that can remove them.
	// They must go before live_notes, same as the other token-scoped tables.
	"live_notes_diarization",
}

// sessionLinkedDeleteTables carry BOTH session_id and project_id. They are
// deleted by `session_id IN (project's sessions) OR project_id = ?`: a row's
// project_id is not guaranteed to equal its session's project (historic rows
// were persisted under the request cookie's project — see the ISS-420 note on
// idx_history_sess_unread), so a project_id-only match would leave rows behind
// while deleting their session. Matching both sides covers either attribution.
var sessionLinkedDeleteTables = []string{
	dbschema.TableChatHistory,
	dbschema.TableChatMetadata,
	dbschema.TableChatRecommendations,
	dbschema.TableQueuedMessages,
	dbschema.TableBtwQuestions,
	dbschema.TableScheduledMessages,
}

// DeleteProjectData permanently removes a project and every row scoped to it.
//
// Scope: all project-scoped data plus the child rows that hang off the project's
// sessions, tasks and tags. The directory on disk is NOT touched — this is a
// data operation, not a filesystem one.
//
// What is deliberately NOT touched: global session tags (project_id = 0), which
// are visible in every project and belong to no single one.
//
// Refuses to run when the project has a running session (the runner would be
// orphaned) or when the id is the global-scope sentinel. Whether the project is
// the caller's CURRENT project is the handler's concern, checked against the
// request cookie.
func DeleteProjectData(id int64) error {
	if id == store.GlobalScopeProjectID {
		return ErrProjectDeleteForbidden
	}

	path, ok, err := store.ProjectPathForID(id)
	if err != nil {
		return fmt.Errorf("resolve project path: %w", err)
	}
	if !ok {
		return ErrProjectNotFound
	}

	deletedAgentIDs, err := deleteProjectRows(id)
	if err != nil {
		return err
	}

	// Reload the agent roster so agents deleted above (those scoped to this
	// project) disappear from the live in-memory map immediately. Without this
	// they would linger until the next rescan and remain selectable in pickers
	// (the /api/agents list reads the in-memory list, not the DB). Failures are
	// logged, not returned — the rows are already gone.
	for _, agentID := range deletedAgentIDs {
		// A deleted agent's recorded capability outlives its row, and a re-scan
		// re-creates the agent under the SAME id and backend — nothing else
		// would notice the leftover record, so the old model list would come
		// back with it.
		ai.GetAgentCapabilityRegistry().Forget(agentID)
	}
	if err := agentstore.LoadAgentsIntoMemory(); err != nil {
		slog.Warn("failed to reload agents after project delete",
			slog.Int64("project_id", id), slog.String("err", err.Error()))
	}

	// Post-commit, best-effort: drop the caches that key off this project so a
	// later re-registration of the same directory starts clean, and purge the
	// RAG index. Failures here are logged, not returned: the project rows are
	// already gone, so reporting the delete as failed would be a lie and would
	// invite a retry that finds nothing to delete.
	store.ForgetProjectPath(path)
	if err := rag.DeleteProjectData(id); err != nil {
		slog.Warn("failed to purge RAG data for deleted project",
			slog.Int64("project_id", id), slog.String("path", path), slog.String("err", err.Error()))
	}
	// Knowledge base collections scoped to this project, plus their stored
	// copies. Best-effort for the same reason as RAG: the rows are already gone.
	kb.DeleteProjectData(id)
	// 删项目会连带删掉它名下的知识库，那些库的编号要从所有专家的清单里
	// 摘掉——否则以后新建一个库拿到同一个编号时，旧勾选会套到新库上。
	if _, err := agentstore.PruneKBCollections(kb.CollectionExists); err != nil {
		slog.Warn("failed to prune knowledge-base checklists for deleted project",
			slog.Int64("project_id", id), slog.String("err", err.Error()))
	}
	// Skill sources scoped to this project (git repositories and user
	// directories) live in config.yaml and on disk, not in a table, so the row
	// deletions above do not touch them. Left behind they would be unreachable —
	// the settings page lists only the current project's own — while the
	// background sync kept cloning/pulling them forever.
	if err := skill.ForgetProjectSkills(id); err != nil {
		slog.Warn("failed to forget project skill sources",
			slog.Int64("project_id", id), slog.String("err", err.Error()))
	}
	if rs := rag.StoreForCleanup(); rs != nil {
		rs.InvalidateProjectPathCache(path)
	}
	return nil
}

// deleteProjectRows runs every row deletion in one transaction. Split out of
// DeleteProjectData so the guard clauses and the post-commit cleanup do not
// share the function's cyclomatic budget.
//
// The running-session guard is re-checked HERE, after acquiring the write lock,
// rather than only in the caller: between the caller's check and this lock a run
// could have started, and deleting the session rows out from under a live
// runner is exactly the orphan the guard exists to prevent.
func deleteProjectRows(id int64) ([]string, error) {
	tx, err := store.WriteBegin()
	if err != nil {
		return nil, err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()

	hasRunning, err := projectHasRunningSession(id)
	if err != nil {
		return nil, fmt.Errorf("check running sessions: %w", err)
	}
	if hasRunning {
		return nil, ErrProjectHasRunningSessions
	}

	ctx := context.Background()
	err = deleteSessionOwnedRows(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	err = deleteProjectOwnedRows(ctx, tx, id)
	if err != nil {
		return nil, err
	}

	// Collect the session ids first: their deferred-tool records live in
	// process memory and have to be dropped after the commit (same as
	// DeleteSession does for a single session).
	sessionIDs, err := queryStringColumnTx(ctx, tx, "SELECT id FROM chat_sessions WHERE project_id = ?", id)
	if err != nil {
		return nil, fmt.Errorf("collect project sessions: %w", err)
	}

	// The project's own sessions, then the registry row.
	_, err = tx.ExecContext(ctx, "DELETE FROM chat_sessions WHERE project_id = ?", id)
	if err != nil {
		return nil, fmt.Errorf("delete chat sessions: %w", err)
	}

	deletedAgents, err := deleteScopedAgents(ctx, tx, id)
	if err != nil {
		return nil, err
	}

	_, err = tx.ExecContext(ctx, "DELETE FROM projects WHERE id = ?", id)
	if err != nil {
		return nil, fmt.Errorf("delete project row: %w", err)
	}

	err = tx.Commit()
	if err != nil {
		return nil, fmt.Errorf("commit project delete: %w", err)
	}
	for _, sid := range sessionIDs {
		agentcore.ForgetDeferredSession(sid)
	}
	return deletedAgents, nil
}

// queryStringColumnTx runs a single-column string query inside tx and returns
// the column values. The rows are always closed and their iteration error is
// checked; a query, scan or iteration error is reported to the caller.
func queryStringColumnTx(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// historyPredicate matches a chat_history row that belongs to the project.
//
// A row belongs to the project if EITHER its session does, or its own
// project_id says so. The two can disagree (historic rows persisted under the
// request cookie's project — see the ISS-420 note on idx_history_sess_unread),
// so both sides are matched. This predicate is reused verbatim for the
// tts_summaries delete below: it keys on chat_history.id, so it must cover
// EXACTLY the same row set or a mis-attributed message leaves its TTS cache
// behind.
const historyPredicate = "session_id IN (SELECT id FROM chat_sessions WHERE project_id = ?) OR project_id = ?"

// deleteSessionOwnedRows removes every child row of the project's sessions.
//
// Order matters: every child row that references chat_history / chat_sessions
// / scheduled_tasks / session_tags must go before its parent, since the deletes
// in deleteProjectRows are keyed on the parent still existing.
func deleteSessionOwnedRows(ctx context.Context, tx *sql.Tx, id int64) error {
	sessionChildren := []struct {
		query string
		args  []any
	}{
		{"DELETE FROM chat_tool_calls WHERE session_id IN (SELECT id FROM chat_sessions WHERE project_id = ?)", []any{id}},
		{"DELETE FROM chat_thinking WHERE session_id IN (SELECT id FROM chat_sessions WHERE project_id = ?)", []any{id}},
		{"DELETE FROM tts_summaries WHERE message_id IN (SELECT id FROM chat_history WHERE " + historyPredicate + ")", []any{id, id}},
		{"DELETE FROM task_executions WHERE task_id IN (SELECT id FROM scheduled_tasks WHERE project_id = ?)", []any{id}},
		{"DELETE FROM session_shares WHERE session_id IN (SELECT id FROM chat_sessions WHERE project_id = ?)", []any{id}},
		// group_pending_bcc has NO project_id and no FK to chat_sessions — it is
		// keyed by the GROUP session id. Without this the rows survive the
		// project deletion forever (they are only cleaned by HardDeleteSession
		// and the archived-session reaper, neither of which runs here).
		{"DELETE FROM group_pending_bcc WHERE group_id IN (SELECT id FROM chat_sessions WHERE project_id = ?)", []any{id}},
	}
	for _, c := range sessionChildren {
		if _, err := tx.ExecContext(ctx, c.query, c.args...); err != nil {
			return fmt.Errorf("delete child rows: %w", err)
		}
	}

	// Tag links are matched on BOTH sides (the session's links and the project's
	// own tag definitions), so this query takes the id twice.
	if _, err := tx.ExecContext(
		ctx,
		"DELETE FROM session_tag_links WHERE session_id IN (SELECT id FROM chat_sessions WHERE project_id = ?) OR tag_id IN (SELECT id FROM session_tags WHERE project_id = ?)",
		id, id,
	); err != nil {
		return fmt.Errorf("delete session tag links: %w", err)
	}

	// Tables with both a session_id and a project_id: match either attribution.
	for _, table := range sessionLinkedDeleteTables {
		if _, err := tx.ExecContext(
			ctx,
			"DELETE FROM "+table+" WHERE "+historyPredicate,
			id, id,
		); err != nil {
			return fmt.Errorf("delete from %s: %w", table, err)
		}
	}
	return nil
}

// deleteProjectOwnedRows removes the tables owned by the project directly: the
// meeting tables keyed by share token first (they have no project_id column),
// then the ones carrying project_id.
func deleteProjectOwnedRows(ctx context.Context, tx *sql.Tx, id int64) error {
	for _, table := range projectTokenScopedDeleteTables {
		if _, err := tx.ExecContext(
			ctx,
			"DELETE FROM "+table+" WHERE token IN (SELECT token FROM live_notes WHERE project_id = ?)", id,
		); err != nil {
			return fmt.Errorf("delete from %s: %w", table, err)
		}
	}
	for _, table := range projectScopedDeleteTables {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE project_id = ?", id); err != nil {
			return fmt.Errorf("delete from %s: %w", table, err)
		}
	}
	return nil
}

// deleteScopedAgents removes the agents scoped to the project being deleted.
//
// They normally go with the project — leaving them would strand rows pointing at
// a project that no longer exists. BUT an agent may have been scoped to this
// project AFTER being used to create sessions/tasks in ANOTHER project (scoping
// only gates new entries; existing sessions are deliberately left alone).
// Deleting it outright would orphan those cross-project references, and
// resolveAgentConfig would then fail so the session could no longer run — a
// state the manual delete path (AgentInUse) explicitly refuses to allow. So any
// still-referenced agent is promoted back to GLOBAL (project_id = NULL) first;
// agents with no remaining references are deleted.
//
// Called AFTER this project's chat_sessions are deleted, so the references the
// promote step matches are necessarily from OTHER projects.
func deleteScopedAgents(ctx context.Context, tx *sql.Tx, id int64) ([]string, error) {
	if _, err := tx.ExecContext(ctx, `
		UPDATE agents SET project_id = NULL
		WHERE project_id = ?
		  AND (id IN (SELECT agent_id FROM chat_sessions WHERE agent_id <> '')
		       OR id IN (SELECT agent_id FROM scheduled_tasks WHERE agent_id <> ''))
	`, id); err != nil {
		return nil, fmt.Errorf("promote still-referenced project-scoped agents: %w", err)
	}
	// Collected BEFORE the delete: the ids are what the caller must forget from
	// the capability registry afterwards.
	deleted, err := agentIDsScopedTo(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM agents WHERE project_id = ?", id); err != nil {
		return nil, fmt.Errorf("delete project-scoped agents: %w", err)
	}
	return deleted, nil
}

// agentIDsScopedTo lists the agents a project owns right now, i.e. the ones the
// following DELETE is about to remove.
func agentIDsScopedTo(ctx context.Context, tx *sql.Tx, id int64) ([]string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT id FROM agents WHERE project_id = ?", id)
	if err != nil {
		return nil, fmt.Errorf("list project-scoped agents: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var agentID string
		if err := rows.Scan(&agentID); err != nil {
			return nil, fmt.Errorf("scan project-scoped agent: %w", err)
		}
		ids = append(ids, agentID)
	}
	return ids, rows.Err()
}

// projectHasRunningSession reports whether any session of the project is
// currently running.
func projectHasRunningSession(projectID int64) (bool, error) {
	running := GetRunningSessionIDs()
	if len(running) == 0 {
		return false, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(running)), ",")
	args := make([]any, 0, len(running)+1)
	args = append(args, projectID)
	for _, id := range running {
		args = append(args, id)
	}
	var count int
	err := store.ReadDB().QueryRowContext(
		context.Background(),
		"SELECT COUNT(*) FROM chat_sessions WHERE project_id = ? AND id IN ("+placeholders+")",
		args...,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}
