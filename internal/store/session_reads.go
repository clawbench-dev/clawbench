package store

import (
	"database/sql"
	"encoding/json"

	"clawbench/internal/model"
)

// Read-only session queries.
//
// These used to live in internal/service/chat.go. They are plain SELECTs over
// chat_sessions / chat_history with no runtime state involved, and a dozen
// other modules needed them — which is what made chat.go the second most
// referenced file in the service package. Moving them here fixes the direction:
// store is already the bottom layer every one of those modules depends on.

// TitleSourceCustom: deliberately chosen by the user (manual rename, meaningful
// title at creation, task name, fork, imported title). Same value as the
// constant in internal/service/chat.go, which re-exports this one.
const TitleSourceCustom = "custom"

// SessionInfo is one session's metadata as the UI and the API need it.
type SessionInfo struct {
	Title       string
	Backend     string
	AgentID     string
	Model       string
	AutoApprove bool
	ProjectPath string // populated by GetSessionFullInfo only
	// SessionType is the raw chat_sessions.session_type ('chat' / 'group' /
	// 'scheduled' / 'group_member'), COALESCEd to '' when NULL. Carried on the
	// same snapshot as the rest so a caller that must branch on it does not need
	// a second query — and cannot see a different row between the two reads.
	SessionType string
	// Archived is chat_sessions.archived (archived=1 AND deleted_at NULL is an
	// archive; deleted_at set is a soft delete). Only the includeArchived
	// lookup can see such a row, so it is the only place this is non-zero.
	Archived bool
	// Deleted is chat_sessions.deleted_at IS NOT NULL: a soft-deleted row is
	// NOT readable even by the includeArchived lookup (delete is not a
	// reversible archive).
	Deleted bool
}

// GetSessionFullInfo returns one active (non-archived) session's metadata, or
// nil when the session does not exist or is archived.
func GetSessionFullInfo(sessionID string) *SessionInfo {
	return SessionFullInfo(sessionID, false)
}

// GetSessionFullInfoAny is GetSessionFullInfo WITHOUT the archived filter.
//
// A conversation share outlives archiving (archiving keeps every message), and
// the public payload builder runs without a project cookie, so it has no other
// way to learn the project root. Ownership checks must NOT use this — they go
// through requireOwnedSession, which keeps rejecting archived sessions.
func GetSessionFullInfoAny(sessionID string) *SessionInfo {
	return SessionFullInfo(sessionID, true)
}

// SessionFullInfo is the shared body of GetSessionFullInfo and
// GetSessionFullInfoAny.
func SessionFullInfo(sessionID string, includeArchived bool) *SessionInfo {
	info := &SessionInfo{}
	query := `SELECT s.backend, COALESCE(p.path, ''), s.title, s.agent_id, s.model, s.auto_approve, COALESCE(s.session_type, ''),
		             COALESCE(s.archived, 0), (s.deleted_at IS NOT NULL)
		   FROM chat_sessions s
		   LEFT JOIN projects p ON p.id = s.project_id
		  WHERE s.id = ?`
	if !includeArchived {
		query += " AND s.archived = 0"
	}
	var archived, deleted int
	err := ReadDB().QueryRow(query, sessionID).
		Scan(&info.Backend, &info.ProjectPath, &info.Title, &info.AgentID, &info.Model, &info.AutoApprove, &info.SessionType, &archived, &deleted)
	if err != nil {
		return nil
	}
	info.Archived = archived != 0
	info.Deleted = deleted != 0
	return info
}

// GetSessionBackend returns a session's backend, or "" when not found.
func GetSessionBackend(sessionID string) string {
	var backend string
	err := ReadDB().QueryRow("SELECT backend FROM chat_sessions WHERE id = ? AND archived = 0", sessionID).Scan(&backend)
	if err != nil {
		return ""
	}
	return backend
}

// GetSessionProjectPath returns the project path of an active session, or ""
// when not found.
func GetSessionProjectPath(sessionID string) string {
	var projectPath string
	err := ReadDB().QueryRow(
		`SELECT COALESCE(p.path, '') FROM chat_sessions s
		   LEFT JOIN projects p ON p.id = s.project_id
		  WHERE s.id = ? AND s.archived = 0`, sessionID,
	).Scan(&projectPath)
	if err != nil {
		return ""
	}
	return projectPath
}

// GetSessionProjectPathIncludeArchived is GetSessionProjectPath without the
// archived filter.
func GetSessionProjectPathIncludeArchived(sessionID string) string {
	var projectPath string
	err := ReadDB().QueryRow(
		`SELECT COALESCE(p.path, '') FROM chat_sessions s
		   LEFT JOIN projects p ON p.id = s.project_id
		  WHERE s.id = ?`, sessionID,
	).Scan(&projectPath)
	if err != nil {
		return ""
	}
	return projectPath
}

// GetSessionProjectPathAny returns a session's project_path whether or not the
// session is archived, plus whether the session exists at all.
//
// This exists for ownership/attribution checks that must still work on an
// archived session: GetSessionFullInfo filters archived=0, so using it to
// resolve "which project owns this session" would silently degrade to an empty
// path for an archived row (which is how a tag could get filed under no project
// at all and become unreachable).
func GetSessionProjectPathAny(sessionID string) (string, bool) {
	var projectPath string
	err := ReadDB().QueryRow(
		`SELECT COALESCE(p.path, '') FROM chat_sessions s
		   LEFT JOIN projects p ON p.id = s.project_id
		  WHERE s.id = ?`, sessionID,
	).Scan(&projectPath)
	if err != nil {
		return "", false
	}
	return projectPath, true
}

// GetSessionAgentID returns the agent_id of an active (non-archived) session.
func GetSessionAgentID(sessionID string) string {
	return sessionAgentIDQuery(sessionID, false)
}

// GetSessionAgentIDAny is GetSessionAgentID WITHOUT the archived filter — for
// the read-only chat shell / session settings on an archived session.
func GetSessionAgentIDAny(sessionID string) string {
	return sessionAgentIDQuery(sessionID, true)
}

func sessionAgentIDQuery(sessionID string, includeArchived bool) string {
	var agentID string
	// A miss leaves agentID empty, which is the answer for a session that is
	// gone or archived — same shape as the other lookups here.
	q := "SELECT agent_id FROM chat_sessions WHERE id = ?"
	if !includeArchived {
		q += " AND archived = 0"
	}
	_ = ReadDB().QueryRow(q, sessionID).Scan(&agentID)
	return agentID
}

// GetExternalSessionID returns the backend's own session id for a session (the
// value an ACP/CLI backend resumes by), or "".
func GetExternalSessionID(sessionID string) string {
	if !ReadDBReady() {
		return ""
	}
	var externalID string
	err := ReadDB().QueryRow("SELECT external_session_id FROM chat_sessions WHERE id = ?", sessionID).Scan(&externalID)
	if err != nil {
		return ""
	}
	return externalID
}

// GetSessionTitle returns the title of an active (non-archived) session, or an
// error when the session does not exist.
func GetSessionTitle(sessionID string) (string, error) {
	var title string
	err := ReadDB().QueryRow("SELECT title FROM chat_sessions WHERE id = ? AND archived = 0", sessionID).Scan(&title)
	if err != nil {
		return "", err
	}
	return title, nil
}

// GetSessionTitleRenamed reports whether the session title was set manually by
// the user (title_source='custom'), which suppresses first-message
// auto-titling. Derived from title_source, the source of truth.
func GetSessionTitleRenamed(sessionID string) (bool, error) {
	var source string
	err := ReadDB().QueryRow("SELECT COALESCE(title_source, '') FROM chat_sessions WHERE id = ?", sessionID).Scan(&source)
	if err != nil {
		return false, err
	}
	return source == TitleSourceCustom, nil
}

// GetSessionTitlesBatch returns the titles of the given ACTIVE (non-archived)
// sessions, keyed by id. Sessions that do not exist, are archived, or have an
// empty title are omitted. The archived-inclusive variant is
// GetSessionTitlesBatchIncludeArchived in session_queries.go.
func GetSessionTitlesBatch(sessionIDs []string) (map[string]string, error) {
	if len(sessionIDs) == 0 {
		return map[string]string{}, nil
	}
	query := `SELECT id, title FROM chat_sessions WHERE id IN (` + sqlPlaceholders(len(sessionIDs)) + `) AND archived = 0`
	args := make([]any, len(sessionIDs))
	for i, id := range sessionIDs {
		args[i] = id
	}
	rows, err := ReadDB().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	titles := make(map[string]string, len(sessionIDs))
	for rows.Next() {
		var id, title string
		if err := rows.Scan(&id, &title); err != nil {
			continue
		}
		if title != "" {
			titles[id] = title
		}
	}
	return titles, rows.Err()
}

// ChatMessageColumns is the SELECT list scanned by ScanChatMessage.
const ChatMessageColumns = "id, role, content, files, backend, streaming, created_at, indexed, agent_id, injected, source"

// ScanChatMessage reads one chat_history row in ChatMessageColumns order.
func ScanChatMessage(scan func(dest ...any) error, sessionID string) (model.ChatMessage, error) {
	var msg model.ChatMessage
	var filesJSON sql.NullString
	var streaming, indexed, injected int
	if err := scan(&msg.ID, &msg.Role, &msg.Content, &filesJSON, &msg.Backend, &streaming,
		&msg.CreatedAt, &indexed, &msg.AgentID, &injected, &msg.Source); err != nil {
		return model.ChatMessage{}, err
	}
	msg.Streaming = streaming != 0
	msg.Indexed = indexed != 0
	msg.Injected = injected != 0
	if filesJSON.Valid && filesJSON.String != "" {
		msg.Files = UnmarshalFilesJSON(filesJSON.String)
	}
	msg.SessionID = sessionID
	return msg, nil
}

// ScanChatMessageRows reads every row of a chat_history result set.
func ScanChatMessageRows(rows *sql.Rows, sessionID string) ([]model.ChatMessage, error) {
	messages := []model.ChatMessage{}
	for rows.Next() {
		msg, err := ScanChatMessage(rows.Scan, sessionID)
		if err != nil {
			return nil, err
		}
		messages = append(messages, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return messages, nil
}

// UnmarshalFilesJSON decodes a chat_history.files column (a FileEntry array).
func UnmarshalFilesJSON(raw string) []model.FileEntry {
	var entries []model.FileEntry
	if err := json.Unmarshal([]byte(raw), &entries); err == nil {
		return entries
	}
	return nil
}

// GetMessagesBySessionIDRaw returns a session's finalized messages, oldest
// first.
func GetMessagesBySessionIDRaw(sessionID string) ([]model.ChatMessage, error) {
	return getMessagesBySessionIDRaw(sessionID, false)
}

// GetMessagesBySessionIDRawIncludingStreaming is GetMessagesBySessionIDRaw plus
// the session's in-flight replies (streaming=1).
//
// Only the "/btw" side question wants this: it is asked WHILE the agent is
// replying, and the user's question is usually about the reply being written
// ("what does that mean?"). Every other caller must keep the finalized-only
// view — a fork/rewind point is a completed position in the conversation, and a
// half-written reply injected as history would be indistinguishable from a
// finished answer.
func GetMessagesBySessionIDRawIncludingStreaming(sessionID string) ([]model.ChatMessage, error) {
	return getMessagesBySessionIDRaw(sessionID, true)
}

func getMessagesBySessionIDRaw(sessionID string, includeStreaming bool) ([]model.ChatMessage, error) {
	const base = "SELECT " + ChatMessageColumns + " FROM chat_history WHERE session_id = ?"
	query := base + " AND streaming = 0 ORDER BY id ASC"
	if includeStreaming {
		query = base + " ORDER BY id ASC"
	}
	rows, err := ReadDB().Query(query, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return ScanChatMessageRows(rows, sessionID)
}

// GetMessagesBySessionIDRawAfter returns a session's finalized messages newer
// than afterID, oldest first.
func GetMessagesBySessionIDRawAfter(sessionID string, afterID int64) ([]model.ChatMessage, error) {
	rows, err := ReadDB().Query(
		"SELECT "+ChatMessageColumns+" FROM chat_history WHERE session_id = ? AND streaming = 0 AND id > ? ORDER BY id ASC",
		sessionID, afterID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return ScanChatMessageRows(rows, sessionID)
}
