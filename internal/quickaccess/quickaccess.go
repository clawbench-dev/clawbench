// Package quickaccess owns the small per-project convenience tables: the
// terminal's quick commands and key bindings, the chat composer's quick-send
// presets, and the per-message TTS summary cache.
//
// These are plain CRUD over tables whose DDL lives in internal/dbschema. They
// have nothing to do with schema creation or session runtime, which is why they
// left internal/service.
//
//nolint:noctx,govet,rowserrcheck // db global singleton, context not applicable; shadowed err is standard Go pattern
package quickaccess

import (
	"database/sql"

	"clawbench/internal/store"
)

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
