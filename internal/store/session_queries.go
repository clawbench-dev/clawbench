package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// Session archive filter values for session search. "all" includes both active
// and archived sessions.
const (
	SessionArchiveFilterAll      = "all"
	SessionArchiveFilterActive   = "active"
	SessionArchiveFilterArchived = "archived"
)

// Session sort order values for session search. "relevance" keeps the
// search-engine ordering (score desc); the time orders re-sort the result set
// by the session's displayed timestamp.
const (
	SessionSortRelevance = "relevance"
	SessionSortNewest    = "newest"
	SessionSortOldest    = "oldest"
)

// Session-type values stored in chat_sessions.session_type. This package is
// the CANONICAL home: service derives its groupSessionType /
// groupMemberSessionType aliases from here, because store cannot import
// service (the reverse dependency would be a cycle).
const (
	// SessionTypeChat is an ordinary interactive 1:1 conversation.
	SessionTypeChat = "chat"
	// SessionTypeGroup is a group chat's timeline row (owns the messages; it
	// never runs a turn itself — its host member does).
	SessionTypeGroup = "group"
	// SessionTypeGroupMember is a HIDDEN chat_sessions row binding one group
	// member to its ACP connection (group_id set). It must never surface in a
	// user-facing session list/count/search, and it must never be treated as
	// retention-expired either: its row id attributes past speech in the group
	// timeline (decision #48). Muting a member keeps the row (disabled=1), and
	// legacy pre-disable databases may still hold archived=1 member rows until the
	// one-time conversion runs, so the retention query excludes the whole type.
	SessionTypeGroupMember = "group_member"
	// SessionTypeScheduled is one task execution's session; listed only via
	// the explicit "task" type filter, never alongside conversations.
	SessionTypeScheduled = "scheduled"
	// SessionTypeWorkflow is one workflow run's visible timeline. It aggregates
	// the node speeches and is listed alongside conversations.
	SessionTypeWorkflow = "workflow"
	// SessionTypeWorkflowNode is a HIDDEN chat_sessions row that owns one
	// workflow node's backend connection (and its external session id). It
	// stores no messages; the run timeline does. Must never surface in a list.
	SessionTypeWorkflowNode = "workflow_node"
	// SessionTypeDelegateMember is a HIDDEN chat_sessions row holding one
	// delegation member's private conversation; group_id is the lead session.
	// Unlike a group member it owns its messages.
	SessionTypeDelegateMember = "delegate_member"
)

// MemberSessionTypeInClause is the SQL IN-list of hidden rows that bind an agent
// to someone else's conversation through group_id.
const MemberSessionTypeInClause = "('" + SessionTypeGroupMember + "', '" + SessionTypeDelegateMember + "')"

// VisibleSessionTypeInClause is the SQL IN-list of user-visible session types
// ('chat', 'group') for embedding in const queries. Every query that lists,
// counts, or searches conversations must use this instead of inlining the
// literals: a whitelist here is fail-closed (a new session_type is invisible
// until added), whereas a `!= 'group_member'` blacklist silently starts
// leaking it. Keep in sync with visibleSessionTypes.
const VisibleSessionTypeInClause = "'" + SessionTypeChat + "', '" + SessionTypeGroup + "', '" + SessionTypeWorkflow + "'"

// visibleSessionTypes is VisibleSessionTypeInClause as a slice: the DB types
// selected by the "all" type filter, returned by SessionTypeFilterTypes and
// bound as parameters by the Go-side query builders. Keep in sync with the
// clause.
var visibleSessionTypes = []string{SessionTypeChat, SessionTypeGroup, SessionTypeWorkflow}

// NormalizeSessionArchiveFilter maps a raw filter string to a known value,
// defaulting to "all" for empty/unknown input.
func NormalizeSessionArchiveFilter(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case SessionArchiveFilterActive:
		return SessionArchiveFilterActive
	case SessionArchiveFilterArchived:
		return SessionArchiveFilterArchived
	default:
		return SessionArchiveFilterAll
	}
}

// NormalizeSessionSortOrder maps a raw sort string to a known value, defaulting
// to "relevance" for empty/unknown input.
func NormalizeSessionSortOrder(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case SessionSortNewest:
		return SessionSortNewest
	case SessionSortOldest:
		return SessionSortOldest
	default:
		return SessionSortRelevance
	}
}

// Session type filter values for session search. "task" is the user-facing name
// for sessions whose stored session_type is 'scheduled' (one per task
// execution); "chat" is a 1:1 conversation and "group" an AI group chat. The
// three are MUTUALLY EXCLUSIVE: selecting "chat" lists only 1:1 sessions, never
// group chats (they get their own entry so a user can find one or the other
// without the other mixed in). "all" is the union of the visible types.
const (
	SessionTypeFilterAll   = "all"
	SessionTypeFilterChat  = "chat"
	SessionTypeFilterGroup = "group"
	SessionTypeFilterTask  = "task"
)

// NormalizeSessionTypeFilter maps a raw type filter to a known value, defaulting
// to "all" for empty/unknown input.
func NormalizeSessionTypeFilter(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case SessionTypeFilterChat:
		return SessionTypeFilterChat
	case SessionTypeFilterGroup:
		return SessionTypeFilterGroup
	case SessionTypeFilterTask:
		return SessionTypeFilterTask
	default:
		return SessionTypeFilterAll
	}
}

// SessionTypeFilterTypes returns the DB session_type values a filter selects,
// in a stable order. It is the single source of the filter→types mapping, so
// the SQL builders (browse + title) and the RAG content-channel post-filter
// cannot drift apart. "all" is the visible set (chat + group), NOT everything:
// hidden group_member and task executions stay out.
func SessionTypeFilterTypes(filter string) []string {
	switch NormalizeSessionTypeFilter(filter) {
	case SessionTypeFilterChat:
		return []string{SessionTypeChat}
	case SessionTypeFilterGroup:
		return []string{SessionTypeGroup}
	case SessionTypeFilterTask:
		return []string{SessionTypeScheduled}
	default:
		return visibleSessionTypes
	}
}

// SessionTypeMatchesFilter reports whether a stored session_type is selected by
// the given filter. It is the Go-side mirror of SessionTypeFilterTypes for
// callers that hold a session's type rather than building SQL (the RAG content
// channel filters after aggregation, since rag_chunks carries no type column).
// An empty stored value is treated as the schema default 'chat'.
func SessionTypeMatchesFilter(storedType, filter string) bool {
	if storedType == "" {
		storedType = SessionTypeChat
	}
	for _, t := range SessionTypeFilterTypes(filter) {
		if storedType == t {
			return true
		}
	}
	return false
}

// RecentSession is a lightweight listing row used by session search's "browse
// all" mode (empty query): every chat session for the project, newest first,
// including archived ones that can still be resumed/restored. It deliberately
// carries no message content — the browse list must stay cheap, so the first
// message is fetched lazily only when a session's detail view is opened.
type RecentSession struct {
	ID          string
	Title       string
	Backend     string
	ProjectPath string
	Archived    bool
	CreatedAt   time.Time
	// SessionType is the raw stored value: "chat" or "scheduled". Browse mode
	// only ever lists "chat" rows, but the field is populated so callers can
	// render a type badge without special-casing browse mode.
	SessionType string
}

// GetRecentSessions returns chat sessions for a project in the given time
// order, including archived ones. When projectPath is empty it returns sessions
// across all projects (CLI global browse). limit <= 0 returns all sessions.
// archiveFilter narrows to active/archived (or all); fromTime/toTime (both
// optional, "2006-01-02 15:04:05" local text) bound the session creation time;
// sortOrder selects newest/oldest time ordering (relevance falls back to newest
// here, since browse mode has no search score).
//
// typeFilter narrows by session type via SessionTypeFilterTypes: "chat" lists
// 1:1 conversations only, "group" lists group chats only, "task" lists task
// executions, and "all" is the union of the user-visible conversations
// (chat + group). The three concrete types are mutually exclusive — a filter
// never mixes them — and hidden group_member rows are never listed.
//
// Cursor pagination: pass the last row's created_at (formatted "2006-01-02
// 15:04:05") and id to fetch the next page. The returned bool reports whether
// more rows remain after this page.
//
//nolint:errcheck,gocyclo,noctx // legacy query moved from service; rationale documented at the call site
func GetRecentSessions(projectPath string, limit int, archiveFilter, typeFilter, sortOrder, fromTime, toTime, cursor, cursorID string) ([]RecentSession, bool, error) {
	// Browse mode never mixes session types: each selection lists exactly one
	// type ("chat" = 1:1 only, "group" = group chats only, "task" = scheduled
	// executions), and "all" is the union of the user-visible conversations
	// (chat + group). See SessionTypeFilterTypes for the single source of this
	// mapping.
	sessionTypes := SessionTypeFilterTypes(typeFilter)
	query := `SELECT s.id, s.title, s.backend, COALESCE(p.path, ''), s.archived, s.created_at, s.session_type
		FROM chat_sessions s
		LEFT JOIN projects p ON p.id = s.project_id
		WHERE s.session_type IN (` + sqlPlaceholders(len(sessionTypes)) + `)
		  AND s.deleted_at IS NULL`
	args := make([]interface{}, 0, len(sessionTypes))
	for _, t := range sessionTypes {
		args = append(args, t)
	}
	if projectPath != "" {
		projectID, idErr := ProjectIDForPath(projectPath)
		if idErr != nil {
			return nil, false, idErr
		}
		query += " AND s.project_id = ?"
		args = append(args, projectID)
	}
	switch NormalizeSessionArchiveFilter(archiveFilter) {
	case SessionArchiveFilterActive:
		query += " AND s.archived = 0"
	case SessionArchiveFilterArchived:
		query += " AND s.archived = 1"
	}
	if fromTime != "" {
		query += " AND s.created_at >= ?"
		args = append(args, fromTime)
	}
	if toTime != "" {
		query += " AND s.created_at <= ?"
		args = append(args, toTime)
	}
	oldestFirst := NormalizeSessionSortOrder(sortOrder) == SessionSortOldest
	if cursor != "" && cursorID != "" {
		// Tie-break on id so rows sharing a timestamp are neither skipped nor
		// duplicated across pages.
		if oldestFirst {
			query += " AND (s.created_at > ? OR (s.created_at = ? AND s.id > ?))"
		} else {
			query += " AND (s.created_at < ? OR (s.created_at = ? AND s.id < ?))"
		}
		args = append(args, cursor, cursor, cursorID)
	}
	if oldestFirst {
		query += " ORDER BY s.created_at ASC, s.id ASC"
	} else {
		query += " ORDER BY s.created_at DESC, s.id DESC"
	}
	if limit > 0 {
		// Fetch one extra row to detect whether a further page exists.
		query += " LIMIT ?"
		args = append(args, limit+1)
	}

	rows, err := dbRead.Query(query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	sessions := []RecentSession{}
	for rows.Next() {
		var s RecentSession
		var archived int
		if err := rows.Scan(&s.ID, &s.Title, &s.Backend, &s.ProjectPath, &archived, &s.CreatedAt, &s.SessionType); err != nil {
			return nil, false, err
		}
		s.Archived = archived != 0
		sessions = append(sessions, s)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}

	hasMore := false
	if limit > 0 && len(sessions) > limit {
		hasMore = true
		sessions = sessions[:limit]
	}
	return sessions, hasMore, nil
}

// SearchSessionsByTitle matches sessions whose title contains every term, newest
// first.
//
// Session search indexes message content, so a session the user renamed — or
// one whose auto-title was truncated to 50 runes — is unreachable by the words
// in its name. This is the name channel that runs alongside the content
// channel; callers merge the two.
//
// terms are matched with AND: each must appear somewhere in the title, so a
// multi-term query narrows instead of widening. Terms are supplied by the
// caller rather than derived here because segmentation lives in the rag package
// (which imports this one), and both channels must split a query identically.
// An empty terms slice returns no matches — callers that want the whole project
// use GetRecentSessions.
//
// The filters mirror the content channel's (project, archive, type, time range,
// plus the single-session and excluded-session scopes) so both channels draw
// from the same population. sessionID narrows to one session, excludeSessionID
// drops one — the latter is how the /cb-chatsearch command keeps the current
// conversation out of its own results.
//
// The match is case-insensitive for ASCII and literal for everything else:
// SQLite's LIKE folds A-Z only, and a Chinese title has no case.
// limit <= 0 returns every match.
//
//nolint:errcheck,gocyclo,noctx // legacy query moved from service; rationale documented at the call site
func SearchSessionsByTitle(projectPath string, terms []string, limit int, archiveFilter, typeFilter, fromTime, toTime, sessionID, excludeSessionID string) ([]RecentSession, error) {
	if len(terms) == 0 {
		return []RecentSession{}, nil
	}
	// No DB (RAG running standalone, or early startup): there are no titles to
	// search, and querying would dereference a nil handle.
	if !DBReady() {
		return []RecentSession{}, nil
	}

	sessionTypes := SessionTypeFilterTypes(typeFilter)
	query := `SELECT s.id, s.title, s.backend, COALESCE(p.path, ''), s.archived, s.created_at, s.session_type
		FROM chat_sessions s
		LEFT JOIN projects p ON p.id = s.project_id
		WHERE s.session_type IN (` + sqlPlaceholders(len(sessionTypes)) + `)
		  AND s.deleted_at IS NULL`
	args := make([]interface{}, 0, len(sessionTypes))
	for _, t := range sessionTypes {
		args = append(args, t)
	}
	if projectPath != "" {
		projectID, idErr := ProjectIDForPath(projectPath)
		if idErr != nil {
			return nil, idErr
		}
		query += " AND s.project_id = ?"
		args = append(args, projectID)
	}
	switch NormalizeSessionArchiveFilter(archiveFilter) {
	case SessionArchiveFilterActive:
		query += " AND s.archived = 0"
	case SessionArchiveFilterArchived:
		query += " AND s.archived = 1"
	}
	if fromTime != "" {
		query += " AND s.created_at >= ?"
		args = append(args, fromTime)
	}
	if toTime != "" {
		query += " AND s.created_at <= ?"
		args = append(args, toTime)
	}
	if sessionID != "" {
		query += " AND s.id = ?"
		args = append(args, sessionID)
	}
	if excludeSessionID != "" {
		query += " AND s.id != ?"
		args = append(args, excludeSessionID)
	}
	// One LIKE per term, ANDed: every term must appear somewhere in the title.
	// ESCAPE '\' keeps a literal % / _ in the query from acting as a wildcard.
	for _, term := range terms {
		query += " AND s.title LIKE ? ESCAPE '\\'"
		args = append(args, "%"+escapeLikePattern(term)+"%")
	}
	query += " ORDER BY s.created_at DESC, s.id DESC"
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := dbRead.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	sessions := []RecentSession{}
	for rows.Next() {
		var s RecentSession
		var archived int
		if err := rows.Scan(&s.ID, &s.Title, &s.Backend, &s.ProjectPath, &archived, &s.CreatedAt, &s.SessionType); err != nil {
			return nil, err
		}
		s.Archived = archived != 0
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}

// sqlPlaceholders returns "?, ?, ..." with n placeholders for an IN (...) list.
// n is at least 1 at every call site (SessionTypeFilterTypes never returns an
// empty slice), so no empty-list guard is needed.
func sqlPlaceholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// escapeLikePattern escapes the SQL LIKE wildcards in s so it matches
// literally. Callers must pair it with `ESCAPE '\'` — without the clause the
// backslashes are treated as ordinary characters and the escape is inert.
func escapeLikePattern(s string) string {
	r := strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_")
	return r.Replace(s)
}

// EscapeLikePatternForTest exposes escapeLikePattern so the external test
// package can assert the escaping directly. Must only be called from _test.go.
func EscapeLikePatternForTest(s string) string { return escapeLikePattern(s) }

// GetSessionTitlesBatchIncludeArchived fetches titles for multiple sessions
// including archived ones. Used by RAG search to show titles even for
// archived sessions whose chunks are still indexed.
//
//nolint:errcheck,noctx // legacy query moved from service; rationale documented at the call site
func GetSessionTitlesBatchIncludeArchived(sessionIDs []string) (map[string]string, error) {
	if len(sessionIDs) == 0 {
		return map[string]string{}, nil
	}

	placeholders := ""
	args := make([]any, len(sessionIDs))
	for i, id := range sessionIDs {
		if i > 0 {
			placeholders += ","
		}
		placeholders += "?"
		args[i] = id
	}

	rows, err := dbRead.Query("SELECT id, title FROM chat_sessions WHERE id IN ("+placeholders+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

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

// UnindexedMessage represents a chat message that has not yet been indexed by RAG.
type UnindexedMessage struct {
	ID          int64  `json:"id"`
	Content     string `json:"content"`
	Role        string `json:"role"`
	SessionID   string `json:"session_id"`
	ProjectPath string `json:"project_path"`
	Backend     string `json:"backend"`
	// SessionType is the owning session's session_type. The indexer needs it to
	// apply the session's group-chat protocol policy (a private note must not be
	// embedded into a searchable chunk; a single chat's prose must not be
	// truncated).
	SessionType string `json:"session_type"`
	// AgentID is the group-chat speaker (member row id) that produced this
	// message, or "" for a single-agent message. Carried into the chunk so a
	// search hit can name the member who said it.
	AgentID   string    `json:"agent_id"`
	CreatedAt time.Time `json:"created_at"`
}

// GetUnindexedMessages fetches chat messages that have not been indexed by RAG.
// Returns up to limit messages ordered by creation time DESC (newest first).
// Delegation members are left out: their conversations are hidden from search.
//
//nolint:errcheck,noctx // legacy query moved from service; rationale documented at the call site
func GetUnindexedMessages(limit int) ([]UnindexedMessage, error) {
	rows, err := dbRead.Query(
		`SELECT h.id, h.content, h.role, h.session_id, COALESCE(p.path, ''), h.backend, COALESCE(s.session_type, ''), COALESCE(h.agent_id, ''), h.created_at
		   FROM chat_history h
		   LEFT JOIN projects p ON p.id = h.project_id
		   LEFT JOIN chat_sessions s ON s.id = h.session_id
		  WHERE h.indexed = 0 AND h.streaming = 0
		    -- 只索引用户可见的会话：群成员行与工作流节点会话是内部连接绑定行
		    -- （节点会话现在自己存消息，不排除就会被当成一条普通对话索引进知识库，
		    -- 而它在会话列表里根本看不见）。LEFT JOIN 的 NULL（孤儿行）照旧放行，
		    -- 用 COALESCE 把未知类型当成可见。
		    AND COALESCE(s.session_type, '') IN (`+VisibleSessionTypeInClause+`, '')
		  ORDER BY h.created_at DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var messages []UnindexedMessage
	for rows.Next() {
		var m UnindexedMessage
		if err := rows.Scan(&m.ID, &m.Content, &m.Role, &m.SessionID, &m.ProjectPath, &m.Backend, &m.SessionType, &m.AgentID, &m.CreatedAt); err != nil {
			return nil, err
		}
		messages = append(messages, m)
	}
	return messages, rows.Err()
}

// MarkMessageIndexed marks a chat message as indexed by RAG.
func MarkMessageIndexed(messageID int64) error {
	_, err := WriteExec("UPDATE chat_history SET indexed = 1 WHERE id = ?", messageID)
	return err
}

// MarkMessagesIndexed marks multiple chat messages as indexed by RAG in a single query.
func MarkMessagesIndexed(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	placeholders := strings.Repeat("?,", len(ids)-1) + "?"
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	_, err := WriteExec("UPDATE chat_history SET indexed = 1 WHERE id IN ("+placeholders+")", args...)
	return err
}

// ResetAllIndexed resets all chat messages' indexed flag back to 0,
// so the RAG indexer will re-index them from scratch.
// Streaming (in-progress) messages are intentionally excluded because
// FinalizeStreamingMessage always sets indexed=0 upon completion,
// so they will be picked up by the indexer naturally.
func ResetAllIndexed() (int64, error) {
	result, err := WriteExec("UPDATE chat_history SET indexed = 0 WHERE streaming = 0")
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const notDelegateMember = " AND session_id NOT IN (SELECT id FROM chat_sessions WHERE session_type = ?)"

// UnindexedCount returns the number of messages waiting to be indexed by RAG.
//
//nolint:noctx // legacy query moved from service; rationale documented at the call site
func UnindexedCount() (int, error) {
	var count int
	err := dbRead.QueryRow("SELECT COUNT(*) FROM chat_history WHERE indexed = 0 AND streaming = 0"+notDelegateMember, SessionTypeDelegateMember).Scan(&count)
	return count, err
}

// TotalMessageCount returns the total number of finalized (non-streaming) messages.
//
//nolint:noctx // legacy query moved from service; rationale documented at the call site
func TotalMessageCount() (int, error) {
	var count int
	err := dbRead.QueryRow("SELECT COUNT(*) FROM chat_history WHERE streaming = 0"+notDelegateMember, SessionTypeDelegateMember).Scan(&count)
	return count, err
}

// IndexedMessageCount returns the number of messages that have been indexed by RAG.
//
//nolint:noctx // legacy query moved from service; rationale documented at the call site
func IndexedMessageCount() (int, error) {
	var count int
	err := dbRead.QueryRow("SELECT COUNT(*) FROM chat_history WHERE indexed = 1 AND streaming = 0").Scan(&count)
	return count, err
}

// MessageIndexCounts returns (total, indexed) message counts in a single query.
//
//nolint:noctx // legacy query moved from service; rationale documented at the call site
func MessageIndexCounts() (total int, indexed int, err error) {
	err = dbRead.QueryRow(
		"SELECT COUNT(*), COALESCE(SUM(CASE WHEN indexed = 1 THEN 1 ELSE 0 END), 0) FROM chat_history WHERE streaming = 0",
	).Scan(&total, &indexed)
	return
}

// GetExpiredDeletedSessions returns session IDs of soft-deleted sessions
// whose deleted_at is older than the cutoff. Archived sessions (archived=1,
// deleted_at NULL) are never returned: archive is permanent.
//
//nolint:errcheck,noctx // legacy query moved from service; rationale documented at the call site
func GetExpiredDeletedSessions(cutoff time.Time) ([]string, error) {
	// Exclude hidden group member rows (session_type='group_member'). A disabled
	// member keeps its row and must be retained: its past speech in the group
	// timeline is attributed by its row id (decision #48). Member rows are never
	// soft-deleted on their own — deleting a group sets deleted_at on the group
	// row, and PurgeDeletedData cascades the member rows with it.
	rows, err := dbRead.Query("SELECT id FROM chat_sessions WHERE deleted_at IS NOT NULL AND deleted_at < ? AND session_type NOT IN (?, ?)", cutoff, SessionTypeGroupMember, SessionTypeDelegateMember)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// PurgeDeletedData hard-deletes soft-deleted sessions and their associated data.
// Deletes in order: chat_tool_calls → tts_summaries → chat_history →
// task_executions → chat_sessions.
// Returns counts of purged sessions and messages.
//
// chat_metadata (the usage ledger) is deliberately left untouched — see
// HardDeleteSession. Its rows have no foreign key to chat_history, so the
// usage history for purged sessions remains queryable.
//
//nolint:errcheck,noctx // legacy query moved from service; rationale documented at the call site
func PurgeDeletedData(sessionIDs []string) (sessionsPurged int64, messagesPurged int64, err error) {
	if len(sessionIDs) == 0 {
		return 0, 0, nil
	}

	tx, err := WriteBegin()
	if err != nil {
		return 0, 0, err
	}
	defer WriteUnlock()
	defer tx.Rollback()

	// Build placeholders for IN clause: (?, ?, ...)
	placeholders := ""
	args := make([]any, len(sessionIDs))
	for i, id := range sessionIDs {
		if i > 0 {
			placeholders += ","
		}
		placeholders += "?"
		args[i] = id
	}

	// Re-filter inside the transaction: only rows still carrying deleted_at may
	// lose their messages. The caller's list comes from a separate read, and a
	// session restored in between must not be emptied while its row survives
	// (the final chat_sessions DELETE has the same guard).
	filtered, err := stillDeletedInTx(tx, placeholders, args)
	if err != nil {
		return 0, 0, err
	}
	if len(filtered) == 0 {
		return 0, 0, nil
	}
	sessionIDs = filtered
	placeholders = ""
	args = make([]any, len(sessionIDs))
	for i, id := range sessionIDs {
		if i > 0 {
			placeholders += ","
		}
		placeholders += "?"
		args[i] = id
	}

	// Revoke conversation share links first: the snapshot is a copy of the
	// messages about to be purged.
	_, _ = tx.Exec("DELETE FROM session_shares WHERE session_id IN ("+placeholders+")", args...)

	// Delete chat_tool_calls for these sessions
	_, _ = tx.Exec("DELETE FROM chat_tool_calls WHERE session_id IN ("+placeholders+")", args...)

	// Delete chat_thinking for these sessions
	_, _ = tx.Exec("DELETE FROM chat_thinking WHERE session_id IN ("+placeholders+")", args...)

	// Delete tts_summaries before chat_history (it references chat_history.id)
	_, _ = tx.Exec("DELETE FROM tts_summaries WHERE message_id IN (SELECT id FROM chat_history WHERE session_id IN ("+placeholders+"))", args...)

	// Delete chat_history for these sessions (includes archived sessions' messages)
	result, err := tx.Exec("DELETE FROM chat_history WHERE session_id IN ("+placeholders+")", args...)
	if err != nil {
		return 0, 0, err
	}
	messagesPurged, _ = result.RowsAffected()

	// Detach task execution history instead of deleting it (same contract as
	// HardDeleteSession): the rows belong to the TASK, and dropping them would
	// silently shorten a task's run log whenever a conversation it ran in is
	// purged. They carry no message content — the detail view joins
	// chat_history, which is deleted above.
	_, _ = tx.Exec("UPDATE task_executions SET session_id = '' WHERE session_id IN ("+placeholders+")", args...)

	// Clear in-chat bindings pointing at the purged conversations. Without
	// this, a task keeps a target that no longer exists and fails on every
	// tick with no way for the user to notice (the deletion never went through
	// the API, so no confirmation was shown).
	_, _ = tx.Exec("UPDATE scheduled_tasks SET target_session_id = '' WHERE target_session_id IN ("+placeholders+")", args...)

	// Delete session tag links for purged sessions. The link table has no FK to
	// chat_sessions, so without this the rows survive the purge forever and the
	// tag's session count stays permanently inflated (HardDeleteSession does the
	// same cleanup; this retention path was missed).
	_, _ = tx.Exec("DELETE FROM session_tag_links WHERE session_id IN ("+placeholders+")", args...)

	// Delete /btw side questions for purged sessions (no FK to chat_sessions).
	_, _ = tx.Exec("DELETE FROM btw_questions WHERE session_id IN ("+placeholders+")", args...)

	// Undelivered queued messages have no FK either; the drain loop never runs
	// for a deleted session, so they would survive forever.
	_, _ = tx.Exec("DELETE FROM queued_messages WHERE session_id IN ("+placeholders+")", args...)

	// Pending scheduled messages for a conversation that is about to disappear
	// would only fail at delivery time; drop them with the session (mirrors
	// HardDeleteSession).
	_, _ = tx.Exec("DELETE FROM scheduled_messages WHERE session_id IN ("+placeholders+")", args...)

	// Cascade a group's member rows (session_type 'group_member', group_id =
	// the group) BEFORE the group row itself, mirroring HardDeleteSession
	// (decision #48). Without this the member rows become permanent orphans:
	// the parent row is gone, and GetExpiredDeletedSessions deliberately
	// excludes member rows, so they can never be reaped by a later pass.
	_, _ = tx.Exec("DELETE FROM chat_sessions WHERE session_type = ? AND group_id IN ("+placeholders+")", append([]any{SessionTypeGroupMember}, args...)...)
	err = DeleteDelegateMembers(tx, placeholders, args)
	if err != nil {
		return 0, 0, err
	}

	// Delete pending bcc notes for the group (no FK, so the cascade above does
	// not catch them; HardDeleteSession also cleans them via the group's session
	// id, and this path was missed).
	_, _ = tx.Exec("DELETE FROM group_pending_bcc WHERE group_id IN ("+placeholders+")", args...)

	// Delete the session records. The deleted_at guard keeps an ID that was
	// re-used or restored between the query and this transaction from being
	// physically removed by mistake.
	result, err = tx.Exec("DELETE FROM chat_sessions WHERE id IN ("+placeholders+") AND deleted_at IS NOT NULL", args...)
	if err != nil {
		return 0, 0, err
	}
	sessionsPurged, _ = result.RowsAffected()

	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return sessionsPurged, messagesPurged, nil
}

// DeleteDelegateMembers removes the private timelines before their session rows.
// Unlike group members, these rows own their own messages.
func DeleteDelegateMembers(tx *sql.Tx, placeholders string, args []any) error {
	memberIDs := "SELECT id FROM chat_sessions WHERE session_type = 'delegate_member' AND group_id IN (" + placeholders + ")"
	var count int
	if err := tx.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM ("+memberIDs+")", args...).Scan(&count); err != nil || count == 0 {
		return err
	}
	if err := deleteDelegateHistory(tx, memberIDs, args); err != nil {
		return err
	}
	_, err := tx.ExecContext(context.Background(), "DELETE FROM chat_sessions WHERE id IN ("+memberIDs+")", args...)
	return err
}

// CleanDeletedDelegateMember removes writes made by a turn that was still
// finalizing when its lead and member sessions were permanently deleted.
func CleanDeletedDelegateMember(sessionID string) error {
	tx, err := WriteBegin()
	if err != nil {
		return err
	}
	defer WriteUnlock()
	defer func() { _ = tx.Rollback() }()
	if err := deleteDelegateHistory(tx, "SELECT ? WHERE NOT EXISTS (SELECT 1 FROM chat_sessions WHERE id=?)", []any{sessionID, sessionID}); err != nil {
		return err
	}
	return tx.Commit()
}

func deleteDelegateHistory(tx *sql.Tx, memberIDs string, args []any) error {
	for _, query := range []string{
		"DELETE FROM queued_messages WHERE session_id IN (" + memberIDs + ")",
		"DELETE FROM chat_tool_calls WHERE session_id IN (" + memberIDs + ")",
		"DELETE FROM chat_thinking WHERE session_id IN (" + memberIDs + ")",
		"DELETE FROM tts_summaries WHERE message_id IN (SELECT id FROM chat_history WHERE session_id IN (" + memberIDs + "))",
		"DELETE FROM chat_history WHERE session_id IN (" + memberIDs + ")",
	} {
		if _, err := tx.ExecContext(context.Background(), query, args...); err != nil {
			return err
		}
	}
	return nil
}

// stillDeletedInTx re-reads the candidate ids inside the transaction; a session
// restored in between must not be purged.
func stillDeletedInTx(tx *sql.Tx, placeholders string, args []any) ([]string, error) {
	rows, err := tx.QueryContext(
		context.Background(),
		"SELECT id FROM chat_sessions WHERE deleted_at IS NOT NULL AND id IN ("+placeholders+")",
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	filtered := make([]string, 0, len(args))
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		filtered = append(filtered, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return filtered, nil
}
