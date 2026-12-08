//nolint:noctx,govet,goconst,rowserrcheck // db global singleton, context not applicable; shadowed err is standard Go pattern; JSON/SQL field names are domain strings; legacy store.ReadDB().Query pattern
package service

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"

	"clawbench/internal/db"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// InitDB opens the database and applies the schema. The schema, the column
// probes and the one-time data migrations live in internal/db; cmd/server
// calls this once before any service state is created.
func InitDB(runFromServer ...bool) error {
	return db.InitDB(runFromServer...)
}

// ResetSchemaMigrationsForTest clears the migration ledger so tests can replay
// data migrations.
func ResetSchemaMigrationsForTest() {
	db.ResetSchemaMigrationsForTest()
}

// orphanMsg is one chat_history row that was still streaming when the
// previous process exited.
type orphanMsg struct {
	id        int64
	sessionID string
	content   string
}

// finalizeOrphanedStreamingMessages rewrites every chat_history row that still
// has streaming=1 into a finished, cancelled row. Any such row at startup can
// never be finalized because its stream no longer exists.
//
// The row is marked cancelled and a warning block is appended so the UI shows
// an interrupted state instead of silently completing.
func finalizeOrphanedStreamingMessagesAtStartup(orphans []orphanMsg) {
	for _, m := range orphans {
		var contentMap map[string]any
		if err := json.Unmarshal([]byte(m.content), &contentMap); err != nil {
			// Non-JSON content — wrap it
			contentMap = map[string]any{
				"blocks":    []any{map[string]any{"type": "text", "text": m.content}},
				"cancelled": true,
			}
		} else {
			contentMap["cancelled"] = true
			// Append warning block
			blocks, _ := contentMap["blocks"].([]any)
			blocks = append(blocks, map[string]any{
				"type":   "warning",
				"text":   "Server restarted, AI response interrupted",
				"reason": "restart",
			})
			contentMap["blocks"] = blocks
		}
		updatedContent, _ := json.Marshal(contentMap)
		// completed_at is stamped even for a restart-interrupted reply: the
		// row becomes visible (streaming=0) and the user has not seen it, so
		// it must be able to register as unread. Falling back to created_at
		// (turn start, possibly before last_read_at) would hide it.
		if _, err := store.WriteExec("UPDATE chat_history SET content = ?, streaming = 0, completed_at = CURRENT_TIMESTAMP WHERE id = ?", string(updatedContent), m.id); err != nil {
			slog.Error("failed to finalize orphaned streaming message", slog.Int64("id", m.id), slog.String("err", err.Error()))
		}
	}
	if len(orphans) > 0 {
		slog.Info("cleaned up orphaned streaming messages", slog.Int("count", len(orphans)))
	}
}

// scanOrphans returns a narrow view of the rows still streaming at startup. It
// has to run *inside* db.InitDB (the alert above is the same transaction
// boundary); db exposes it through SetStartupRecovery.
func scanOrphans() ([]orphanMsg, error) {
	rows, err := store.ReadDB().Query("SELECT id, COALESCE(session_id, ''), content FROM chat_history WHERE streaming = 1")
	if err != nil {
		return nil, fmt.Errorf("failed to query orphaned streaming messages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var orphans []orphanMsg
	for rows.Next() {
		var m orphanMsg
		if err := rows.Scan(&m.id, &m.sessionID, &m.content); err != nil {
			return nil, fmt.Errorf("failed to scan orphaned streaming message: %w", err)
		}
		orphans = append(orphans, m)
	}
	return orphans, nil
}

// runStartupRecovery is the isServerStartup half of InitDB's tail.
//
// TWO signals, because there are two ways a turn can be cut short:
//
//  1. streaming=1 at startup — the previous process DIED mid-turn. Exact:
//     a clean shutdown finalizes every active stream, and a user cancel
//     finalizes with streaming=0, so nothing else can leave one behind.
//  2. The session's LAST assistant row carries a restart warning block
//     ("Server restarted, AI response interrupted"). That is what a
//     GRACEFUL shutdown writes: the executor finalizes the row before the
//     process exits, so streaming is already 0 by the time the next
//     process starts. Without this signal a normal restart — the most
//     common way a turn is interrupted in practice — was never resumed,
//     while only hard kills (kill -9 / OOM) were.
//
// Signal 2 is checked on the session's LAST assistant row only, and only
// when no later row exists: a restart warning from three turns ago must
// not resurrect a conversation the user has since continued. The user
// continuing the conversation IS the "resume" — asking the AI to
// re-evaluate on top of that would duplicate the work.
//
// The set is drained (once) by the worker, so a session is resumed at
// most once per process start.
// Archived sessions are excluded from the RESUME set but NOT from the
// finalize above: their orphan row must still be rewritten to
// streaming=0, or the client keeps rendering a "working" bubble for a
// session the user put away. Only the resume decision is skipped.
func runStartupRecovery() error {
	orphans, err := scanOrphans()
	if err != nil {
		return err
	}
	finalizeOrphanedStreamingMessagesAtStartup(orphans)
	archived := archivedSessionSet(orphans)
	// An in-chat task run posts into a NORMAL conversation, so this scan
	// would also pick that conversation up and resume it interactively while
	// the task worker resumes the same run — two turns, or the same
	// instruction written again on the next boot. The task worker owns it
	// (it also settles the execution row); skip those here.
	taskOwned := sessionsOwnedByTaskResume()
	seenInterrupted := make(map[string]bool, len(orphans))
	interrupted := make([]string, 0, len(orphans))
	for _, m := range orphans {
		if m.sessionID == "" || seenInterrupted[m.sessionID] || archived[m.sessionID] || taskOwned[m.sessionID] {
			continue
		}
		seenInterrupted[m.sessionID] = true
		interrupted = append(interrupted, m.sessionID)
	}
	for _, sessionID := range sessionsEndingOnRestartWarning() {
		if sessionID == "" || seenInterrupted[sessionID] || taskOwned[sessionID] {
			continue
		}
		seenInterrupted[sessionID] = true
		interrupted = append(interrupted, sessionID)
	}
	recordInterruptedSessions(interrupted)
	if len(interrupted) > 0 {
		slog.Info("restart resume: sessions interrupted by the restart",
			slog.Int("count", len(interrupted)))
	}
	return nil
}

// GetTTSSummaryByMessageID looks up a TTS summary by message ID.
// Returns (ttsSummary, found).
func GetTTSSummaryByMessageID(messageID int64) (string, bool) {
	var ttsSummary string
	err := store.ReadDB().QueryRow(
		"SELECT tts_summary FROM tts_summaries WHERE message_id = ?",
		messageID,
	).Scan(&ttsSummary)
	if err != nil {
		return "", false
	}
	return ttsSummary, true
}

// SaveTTSSummaryByMessageID persists a TTS summary for a chat message.
func SaveTTSSummaryByMessageID(messageID int64, ttsSummary string) error {
	_, err := store.WriteExec(
		"INSERT OR REPLACE INTO tts_summaries (message_id, tts_summary, created_at) VALUES (?, ?, CURRENT_TIMESTAMP)",
		messageID, ttsSummary,
	)
	return err
}

// quickCommandExtra holds the additional fields needed for terminal_quick_commands
// beyond the shared (label, command, sort_order) triplet.
type quickCommandExtra struct {
	hidden, autoExec int
	projectPath      string
}

// chatQuickSendExtra holds the additional fields needed for chat_quick_send
// beyond the shared (label, command, sort_order) triplet.
type chatQuickSendExtra struct{ projectPath string }

// QuickCommandHelpers exposes the shared CRUD helpers for terminal_quick_commands.
//
// The scan list resolves project_id back to its path with a scalar subquery, so
// scanFn and the JSON contract (project_path / project_only) are unchanged even
// though the column now holds an id. A global row has project_id IS NULL, which
// COALESCE turns into ” — i.e. exactly the old "no project" reading.
var QuickCommandHelpers = crudHelpers[QuickCommand, quickCommandExtra]{
	table:     "terminal_quick_commands",
	scanCols:  "id, label, command, hidden, auto_execute, sort_order, COALESCE((SELECT path FROM projects WHERE projects.id = terminal_quick_commands.project_id), '')",
	insertSQL: "INSERT INTO terminal_quick_commands (label, command, hidden, auto_execute, sort_order, project_id) VALUES (?, ?, ?, ?, ?, ?)",
	updateSQL: "UPDATE terminal_quick_commands SET label = ?, command = ?, hidden = ?, auto_execute = ?, project_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
	scanFn: func(rows *sql.Rows) (QuickCommand, error) {
		var cmd QuickCommand
		var hidden, autoExec int
		var proj sql.NullString
		if err := rows.Scan(&cmd.ID, &cmd.Label, &cmd.Command, &hidden, &autoExec, &cmd.SortOrder, &proj); err != nil {
			return cmd, err
		}
		cmd.Hidden = hidden == 1
		cmd.AutoExecute = autoExec == 1
		cmd.ProjectPath = proj.String
		cmd.ProjectOnly = proj.Valid && proj.String != ""
		return cmd, nil
	},
	addFn: func(cmd QuickCommand) (label string, command string, sortOrder int, extra quickCommandExtra) {
		hidden := 0
		if cmd.Hidden {
			hidden = 1
		}
		autoExec := 0
		if cmd.AutoExecute {
			autoExec = 1
		}
		return cmd.Label, cmd.Command, cmd.SortOrder, quickCommandExtra{hidden: hidden, autoExec: autoExec, projectPath: cmd.ProjectPath}
	},
}

// ChatQuickSendHelpers exposes the shared CRUD helpers for chat_quick_send.
// See QuickCommandHelpers for why the scan list resolves the path back out.
var ChatQuickSendHelpers = crudHelpers[ChatQuickSendItem, chatQuickSendExtra]{
	table:     "chat_quick_send",
	scanCols:  "id, label, command, sort_order, COALESCE((SELECT path FROM projects WHERE projects.id = chat_quick_send.project_id), '')",
	insertSQL: "INSERT INTO chat_quick_send (label, command, sort_order, project_id) VALUES (?, ?, ?, ?)",
	updateSQL: "UPDATE chat_quick_send SET label = ?, command = ?, project_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
	scanFn: func(rows *sql.Rows) (ChatQuickSendItem, error) {
		var item ChatQuickSendItem
		var proj sql.NullString
		if err := rows.Scan(&item.ID, &item.Label, &item.Command, &item.SortOrder, &proj); err != nil {
			return item, err
		}
		item.ProjectPath = proj.String
		item.ProjectOnly = proj.Valid && proj.String != ""
		return item, nil
	},
	addFn: func(item ChatQuickSendItem) (label string, command string, sortOrder int, extra chatQuickSendExtra) {
		return item.Label, item.Command, item.SortOrder, chatQuickSendExtra{projectPath: item.ProjectPath}
	},
}

// crudHelpers[T, E] holds the table-specific operations needed for CRUD on typed struct [T].
// E carries table-specific extra data for Insert/Update beyond (label, command, sortOrder).
type crudHelpers[T any, E any] struct {
	table     string
	scanCols  string // columns for SELECT (must match field order in scanFn)
	scanFn    func(*sql.Rows) (T, error)
	addFn     func(T) (label string, command string, sortOrder int, extra E)
	insertSQL string
	updateSQL string
}

// list returns all rows from the helper's table for the given project scope,
// ordered by sort_order. Global rows (project_id IS NULL) are always included;
// when projectPath is non-empty, that project's scoped rows are included too.
func (h crudHelpers[T, E]) list(projectPath string) ([]T, error) {
	query := "SELECT " + h.scanCols + " FROM " + h.table
	var rows *sql.Rows
	var err error
	if projectPath == "" {
		query += " WHERE project_id IS NULL ORDER BY sort_order"
		rows, err = store.ReadDB().Query(query)
	} else {
		// Resolve path -> id WITHOUT creating a row: a read must not register a
		// project as a side effect. An unknown project has no scoped rows, so it
		// sees the global ones only — the same as before the id refactor.
		projectID, _, idErr := store.ProjectIDByPath(projectPath)
		if idErr != nil {
			return nil, idErr
		}
		query += " WHERE project_id IS NULL OR project_id = ? ORDER BY sort_order"
		rows, err = store.ReadDB().Query(query, projectID)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []T
	for rows.Next() {
		item, err := h.scanFn(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

// extraProjectPath returns the project path carried by a table-specific extra.
func extraProjectPath(e any) string {
	switch v := e.(type) {
	case quickCommandExtra:
		return v.projectPath
	case chatQuickSendExtra:
		return v.projectPath
	}
	return ""
}

// projectIDArg converts a project path to the value bound to project_id: nil for
// the global scope (so the column stays NULL and the partial unique index's
// COALESCE treats it as its own scope), otherwise the resolved id.
//
// This is a WRITE path, so it registers an unknown project (store.ProjectIDForPath
// upserts). That matters for the quick-command/quick-send tables: scoping a row
// to a project that has never had a session must still work, and the read side
// resolves the id back to a path through the same registry.
func projectIDArg(projectPath string) (any, error) {
	if projectPath == "" {
		return nil, nil
	}
	return store.ProjectIDForPath(projectPath)
}

// clearAutoExecuteForScope clears the auto_execute flag on other rows in the
// same project scope (global scope when projectPath is empty), enforcing the
// single-auto-execute-per-scope invariant. excludeID>0 skips that row (used by update).
func clearAutoExecuteForScope(table string, excludeID int64, projectPath string) error {
	projectID, err := projectIDArg(projectPath)
	if err != nil {
		return err
	}
	if projectID == nil {
		if excludeID > 0 {
			_, err := store.WriteExec("UPDATE "+table+" SET auto_execute = 0 WHERE auto_execute = 1 AND project_id IS NULL AND id != ?", excludeID)
			return err
		}
		_, err := store.WriteExec("UPDATE " + table + " SET auto_execute = 0 WHERE auto_execute = 1 AND project_id IS NULL")
		return err
	}
	if excludeID > 0 {
		_, err := store.WriteExec("UPDATE "+table+" SET auto_execute = 0 WHERE auto_execute = 1 AND project_id = ? AND id != ?", projectID, excludeID)
		return err
	}
	_, err = store.WriteExec("UPDATE "+table+" SET auto_execute = 0 WHERE auto_execute = 1 AND project_id = ?", projectID)
	return err
}

// insert adds a new row. For tables with an auto_execute column (E=quickCommandExtra),
// any existing auto_execute=1 rows in the same project scope are cleared first to
// enforce the single-active-invariant.
func (h crudHelpers[T, E]) insert(item T) (int64, error) {
	// Capture addFn result so we can inspect extra (for auto_execute check)
	// without calling the closure twice.
	label, command, sortOrder, extra := h.addFn(item)
	projectPath := extraProjectPath(extra)
	if e, ok := any(extra).(quickCommandExtra); ok && e.autoExec == 1 {
		if err := clearAutoExecuteForScope(h.table, 0, projectPath); err != nil {
			return 0, err
		}
	}
	var maxOrder sql.NullInt64
	_ = store.ReadDB().QueryRow("SELECT MAX(sort_order) FROM " + h.table).Scan(&maxOrder)
	if maxOrder.Valid {
		sortOrder = int(maxOrder.Int64) + 1
	}
	projectArg, err := projectIDArg(projectPath)
	if err != nil {
		return 0, err
	}
	var args []any
	if e, ok := any(extra).(quickCommandExtra); ok {
		args = []any{label, command, e.hidden, e.autoExec, sortOrder, projectArg}
	} else {
		args = []any{label, command, sortOrder, projectArg}
	}
	result, err := store.WriteExec(h.insertSQL, args...)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// update modifies an existing row by id. For tables with an auto_execute column,
// clears auto_execute on other rows in the same project scope to enforce the
// single-active-invariant.
func (h crudHelpers[T, E]) update(id int64, item T) error {
	label, command, _, extra := h.addFn(item)
	projectPath := extraProjectPath(extra)
	if e, ok := any(extra).(quickCommandExtra); ok && e.autoExec == 1 {
		if err := clearAutoExecuteForScope(h.table, id, projectPath); err != nil {
			return err
		}
	}
	projectArg, err := projectIDArg(projectPath)
	if err != nil {
		return err
	}
	var args []any
	if e, ok := any(extra).(quickCommandExtra); ok {
		args = []any{label, command, e.hidden, e.autoExec, projectArg, id}
	} else {
		args = []any{label, command, projectArg, id}
	}
	_, err = store.WriteExec(h.updateSQL, args...)
	return err
}

// delete removes a row by id.
func (h crudHelpers[T, E]) delete(id int64) error {
	_, err := store.WriteExec("DELETE FROM "+h.table+" WHERE id = ?", id)
	return err
}

// reorder updates sort_order for all rows matching the given id list.
func (h crudHelpers[T, E]) reorder(ids []int64) error {
	tx, err := store.WriteBegin() //nolint:noctx // DB global, context not applicable
	if err != nil {
		return err
	}
	defer store.WriteUnlock()
	for i, id := range ids {
		if _, err := tx.Exec("UPDATE "+h.table+" SET sort_order = ? WHERE id = ?", i, id); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// QuickCommand represents a terminal quick command stored in the database.
type QuickCommand struct {
	ID          int64  `json:"id"`
	Label       string `json:"label"`
	Command     string `json:"command"`
	Hidden      bool   `json:"hidden"`
	AutoExecute bool   `json:"auto_execute"`
	SortOrder   int    `json:"sort_order"`
	ProjectPath string `json:"project_path"`
	ProjectOnly bool   `json:"project_only"`
}

// GetQuickCommands returns quick commands for the given project scope,
// ordered by sort_order. projectPath=="" returns only global commands.
func GetQuickCommands(projectPath string) ([]QuickCommand, error) {
	return QuickCommandHelpers.list(projectPath)
}

// AddQuickCommand inserts a new quick command and returns its ID.
// If autoExecute is true, other commands' auto_execute flag in the same
// project scope is cleared first.
func AddQuickCommand(label, command string, hidden, autoExecute bool, projectPath string) (int64, error) {
	return QuickCommandHelpers.insert(QuickCommand{Label: label, Command: command, Hidden: hidden, AutoExecute: autoExecute, ProjectPath: projectPath})
}

// UpdateQuickCommand updates an existing quick command.
// If autoExecute is true, other commands' auto_execute flag in the same
// project scope is cleared first.
func UpdateQuickCommand(id int64, label, command string, hidden, autoExecute bool, projectPath string) error {
	return QuickCommandHelpers.update(id, QuickCommand{Label: label, Command: command, Hidden: hidden, AutoExecute: autoExecute, ProjectPath: projectPath})
}

// DeleteQuickCommand deletes a quick command by ID.
func DeleteQuickCommand(id int64) error {
	return QuickCommandHelpers.delete(id)
}

// ReorderQuickCommands updates sort_order for all commands based on the given ID order.
func ReorderQuickCommands(ids []int64) error {
	return QuickCommandHelpers.reorder(ids)
}

// ChatQuickSendItem represents a chat quick-send item stored in the database.
type ChatQuickSendItem struct {
	ID          int64  `json:"id"`
	Label       string `json:"label"`
	Command     string `json:"command"`
	SortOrder   int    `json:"sort_order"`
	ProjectPath string `json:"project_path"`
	ProjectOnly bool   `json:"project_only"`
}

// GetChatQuickSend returns quick-send items for the given project scope,
// ordered by sort_order. projectPath=="" returns only global items.
func GetChatQuickSend(projectPath string) ([]ChatQuickSendItem, error) {
	return ChatQuickSendHelpers.list(projectPath)
}

// AddChatQuickSend inserts a new quick-send item and returns its ID.
func AddChatQuickSend(label, command, projectPath string) (int64, error) {
	return ChatQuickSendHelpers.insert(ChatQuickSendItem{Label: label, Command: command, ProjectPath: projectPath})
}

// UpdateChatQuickSend updates an existing quick-send item.
func UpdateChatQuickSend(id int64, label, command, projectPath string) error {
	return ChatQuickSendHelpers.update(id, ChatQuickSendItem{Label: label, Command: command, ProjectPath: projectPath})
}

// DeleteChatQuickSend deletes a quick-send item by ID.
func DeleteChatQuickSend(id int64) error {
	return ChatQuickSendHelpers.delete(id)
}

// ReorderChatQuickSend updates sort_order for all items based on the given ID order.
func ReorderChatQuickSend(ids []int64) error {
	return ChatQuickSendHelpers.reorder(ids)
}

// GetQuickSendCommands returns all command strings from chat_quick_send ordered by sort_order.
func GetQuickSendCommands() []string {
	rows, err := store.ReadDB().Query("SELECT command FROM chat_quick_send ORDER BY sort_order")
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	var commands []string
	for rows.Next() {
		var cmd string
		if err := rows.Scan(&cmd); err != nil {
			return nil
		}
		commands = append(commands, cmd)
	}
	return commands
}

// KeyConfigItem represents a terminal key/symbol configuration entry.
type KeyConfigItem struct {
	ID        int64  `json:"id"`
	Type      string `json:"type"`
	KeyID     string `json:"key_id"`
	SortOrder int    `json:"sort_order"`
}

// GetKeyConfig returns all key config items of the given type, ordered by sort_order.
func GetKeyConfig(typeFilter string) ([]KeyConfigItem, error) {
	rows, err := store.ReadDB().Query("SELECT id, type, key_id, sort_order FROM terminal_key_config WHERE type = ? ORDER BY sort_order", typeFilter)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []KeyConfigItem
	for rows.Next() {
		var item KeyConfigItem
		if err := rows.Scan(&item.ID, &item.Type, &item.KeyID, &item.SortOrder); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

func archivedSessionSet(msgs []orphanMsg) map[string]bool {
	out := make(map[string]bool, len(msgs))
	if len(msgs) == 0 {
		return out
	}
	for _, m := range msgs {
		if m.sessionID == "" {
			continue
		}
		var archived int
		// A lookup failure leaves the session resumable: the per-session check in
		// ResumeInterruptedSession re-verifies archived state before claiming, so
		// a transient read error here cannot cause a wrong resume.
		if err := store.ReadDB().QueryRow(
			"SELECT archived FROM chat_sessions WHERE id = ?", m.sessionID,
		).Scan(&archived); err == nil && archived == 1 {
			out[m.sessionID] = true
		}
	}
	return out
}

// sessionsEndingOnRestartWarning returns the sessions whose LAST assistant row is
// a turn the previous process interrupted with a restart warning.
//
// This is the GRACEFUL-shutdown counterpart of the streaming=1 signal: a clean
// restart finalizes every active row before exiting, so streaming is already 0
// when the next process starts and the orphan scan alone sees nothing. The
// executor still appends a `type=warning, reason=restart` block, which is what
// this looks for.
//
// Scope is deliberately "the session's LAST assistant row" (the JOIN below). A
// restart warning from an earlier turn must not resurrect a conversation the
// user has since continued — continuing IS resuming, and adding another turn on
// top would redo work. Once the user sends anything after the warning, a newer
// assistant row exists and this query no longer matches the session.
//
// The warning block is matched on its JSON shape rather than by parsing every
// row: the reason field is written by exactly one place
// (session_executor.go's buildResult) and never appears in user text as
// `"reason":"restart"` — the frontend escapes it.
//
// The age window is essential, not cosmetic, but its job is to express the
// INTENT — "pick up what the restart just interrupted" — not to keep the result
// set small. A restart warning stays in the database forever, so without a bound
// a session the user walked away from days ago looks exactly like one the
// restart just cut off. The real gate against resuming stale work is
// "the session is still active" (archived sessions are filtered below), and the
// window is the second, independent bound: an un-archived old session must not
// be revived just because its last turn once ended on a restart.
//
// The value is user-configurable (chat.restart_resume_window_minutes) because
// how long "just interrupted" lasts is a preference, not a fact. 0 means no age
// bound.
//
// The timestamp the window measures against is completed_at, NOT created_at.
// created_at is stamped when the turn STARTS (the streaming placeholder row is
// inserted up front), so a turn that ran longer than the window — an agent
// working for hours — looked older than the window the instant the restart cut
// it off, and was silently never resumed. completed_at is stamped by the very
// finalize that writes this warning, i.e. it IS the interruption time, which is
// what "interrupted within the window" means. COALESCE keeps legacy rows that
// predate the column working (they fall back to the old, weaker anchor).
//
// Archived sessions are excluded HERE rather than only in the per-session check
// in ResumeInterruptedSession, so the recorded count reflects what will actually
// be resumed — otherwise the startup log claims N sessions while the worker
// silently skips most of them, which reads like a bug during incident triage.
func sessionsEndingOnRestartWarning() []string {
	windowMinutes := model.ChatRestartResumeWindowMinutes
	// A negative value is unrepresentable (PATCH rejects it); treat it as the
	// default rather than letting it invert the comparison.
	if windowMinutes < 0 {
		windowMinutes = model.DefaultRestartResumeWindowMinutes
	}

	query := `
		SELECT h.session_id
		  FROM chat_history h
		  JOIN (
		        SELECT session_id, MAX(id) AS last_id
		          FROM chat_history
		         WHERE role = 'assistant'
		         GROUP BY session_id
		       ) last ON last.session_id = h.session_id AND last.last_id = h.id
		  JOIN chat_sessions s ON s.id = h.session_id AND s.archived = 0
		 WHERE h.content LIKE '%"reason":"restart"%'
		   AND h.session_id IS NOT NULL
		   AND h.session_id <> ''`
	args := []any{}
	if windowMinutes > 0 {
		query += " AND COALESCE(h.completed_at, h.created_at) > datetime('now', ?)"
		args = append(args, fmt.Sprintf("-%d minutes", windowMinutes))
	}
	rows, err := store.ReadDB().Query(query, args...)
	if err != nil {
		// A failed scan must not abort startup: the streaming=1 signal above is
		// already recorded, and this is the secondary path.
		slog.Warn("restart resume: could not scan restart warnings",
			slog.String("err", err.Error()))
		return nil
	}
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var sessionID string
		if err := rows.Scan(&sessionID); err != nil {
			continue
		}
		out = append(out, sessionID)
	}
	if err := rows.Err(); err != nil {
		slog.Warn("restart resume: restart-warning scan was partial",
			slog.String("err", err.Error()))
		return nil
	}
	return out
}

// ReplaceKeyConfig replaces all items of the given type with the provided key IDs.
// The sort_order is set by the position in the slice.
func ReplaceKeyConfig(typeVal string, keyIDs []string) error {
	tx, err := store.WriteBegin()
	if err != nil {
		return err
	}
	defer store.WriteUnlock()
	if _, err := tx.Exec("DELETE FROM terminal_key_config WHERE type = ?", typeVal); err != nil {
		_ = tx.Rollback()
		return err
	}
	for i, keyID := range keyIDs {
		if _, err := tx.Exec("INSERT INTO terminal_key_config (type, key_id, sort_order) VALUES (?, ?, ?)", typeVal, keyID, i); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}
