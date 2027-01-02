//nolint:errcheck,gocyclo,gosec,goconst,noctx // legacy file, nolint-only approach for diff stability
package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"clawbench/internal/chatcontent"
	"clawbench/internal/dbschema"

	"clawbench/internal/store"

	"clawbench/internal/agentcore"
	"clawbench/internal/ai"
	"clawbench/internal/grouprouting"
	"clawbench/internal/model"
	"clawbench/internal/platform"
	"clawbench/internal/ws"
)

// chatMessageColumns is the SELECT list scanned by scanChatMessage.
const chatMessageColumns = "id, role, content, files, backend, streaming, created_at, indexed, agent_id, injected, source"

// scanChatMessage reads one chat_history row in chatMessageColumns order,
// applies the bool and files-JSON conversions, and stamps sessionID.
func scanChatMessage(scan func(dest ...any) error, sessionID string) (model.ChatMessage, error) {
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
		msg.Files = unmarshalFilesJSON(filesJSON.String)
	}
	msg.SessionID = sessionID
	return msg, nil
}

// scanChatMessageRows reads every row of a chat_history result set.
func scanChatMessageRows(rows *sql.Rows, sessionID string) ([]model.ChatMessage, error) {
	messages := []model.ChatMessage{}
	for rows.Next() {
		msg, err := scanChatMessage(rows.Scan, sessionID)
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

// GetChatHistory retrieves all chat messages for a given project path, backend, and session.
// Returns full content (no stripping). Used by non-chat-panel callers (fork, RAG, etc.).
func GetChatHistory(projectPath, backend, sessionID string) ([]model.ChatMessage, error) {
	// 工作流运行会话（主会话）是壳，自己没有聊天记录：别从这里拿它的行。
	if workflowRunSessionOwnHistoryEmpty(sessionID) {
		return []model.ChatMessage{}, nil
	}
	projectID, err := store.ProjectIDForPath(projectPath)
	if err != nil {
		return nil, err
	}
	rows, err := store.ReadDB().Query(
		"SELECT "+chatMessageColumns+" FROM chat_history WHERE project_id = ? AND session_id = ? ORDER BY id ASC",
		projectID, sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	messages := []model.ChatMessage{}
	for rows.Next() {
		msg, err := scanChatMessage(rows.Scan, sessionID)
		if err != nil {
			return nil, err
		}
		messages = append(messages, msg)
	}
	return messages, rows.Err()
}

// GetChatHistoryPaged retrieves chat messages with pagination.
// limit=0 means no limit (all messages).
// beforeID: if > 0, only return messages with id < beforeID (cursor-based for lazy load).
// When beforeID == 0 and limit > 0, returns the most recent (limit) messages.
// Returns messages in chronological (ASC) order.
// Also returns the total message count for the session. Queued messages are NOT
// part of chat_history any more (they live in queued_messages until dequeued),
// so the total and the returned rows are both pure conversation history — the
// caller no longer has to subtract a queued count to compute hasMore.
func GetChatHistoryPaged(projectPath, backend, sessionID string, limit int, beforeID int) ([]model.ChatMessage, int, error) {
	// 工作流运行会话（主会话）是壳，自己没有聊天记录：聚合读走 GetWorkflowRunHistoryPaged。
	if workflowRunSessionOwnHistoryEmpty(sessionID) {
		return []model.ChatMessage{}, 0, nil
	}
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return []model.ChatMessage{}, 0, idErr
	}
	messages := []model.ChatMessage{}
	totalCount, countErr := GetChatMessageCount(sessionID)
	if countErr != nil {
		// A count failure must not silently truncate pagination: fall back to
		// "unknown total" (0). Callers that only use the count for hasMore treat
		// 0 as "load everything", so nothing is lost; callers that expose the
		// total to the UI surface it as 0 alongside the returned query error.
		slog.Warn("GetChatHistoryPaged: GetChatMessageCount failed", "session_id", sessionID, "err", countErr)
		totalCount = 0
	}

	if limit > 0 && beforeID > 0 {
		// Cursor-based: load messages older than beforeID
		query := `SELECT ` + chatMessageColumns + ` FROM (
			SELECT ` + chatMessageColumns + ` FROM chat_history
			WHERE project_id = ? AND session_id = ? AND id < ?
			ORDER BY id DESC LIMIT ?
		) sub ORDER BY id ASC`
		rows, err := store.ReadDB().Query(query, projectID, sessionID, beforeID, limit)
		if err != nil {
			return messages, totalCount, err
		}
		defer rows.Close()
		msgs, err := scanMessages(rows, sessionID)
		return msgs, totalCount, err
	}

	if limit > 0 {
		// Initial load: get the most recent (limit) messages
		query := `SELECT ` + chatMessageColumns + ` FROM (
			SELECT ` + chatMessageColumns + ` FROM chat_history
			WHERE project_id = ? AND session_id = ?
			ORDER BY id DESC LIMIT ?
		) sub ORDER BY id ASC`
		rows, err := store.ReadDB().Query(query, projectID, sessionID, limit)
		if err != nil {
			return messages, totalCount, err
		}
		defer rows.Close()
		msgs, err := scanMessages(rows, sessionID)
		return msgs, totalCount, err
	}

	// No limit: return all messages in chronological order
	query := "SELECT " + chatMessageColumns + " FROM chat_history WHERE project_id = ? AND session_id = ? ORDER BY id ASC"
	rows, err := store.ReadDB().Query(query, projectID, sessionID)
	if err != nil {
		return messages, totalCount, err
	}
	defer rows.Close()
	msgs, err := scanMessages(rows, sessionID)
	return msgs, totalCount, err
}

// scanMessages scans rows into a ChatMessage slice.
func scanMessages(rows *sql.Rows, sessionID string) ([]model.ChatMessage, error) {
	return scanChatMessageRows(rows, sessionID)
}

// workflowRunSessionOwnHistoryEmpty 报告这条会话是不是工作流运行会话（主会话）——
// 主会话只是壳：它关联一次运行的所有节点会话，自己**一条 chat_history 都不该有**
// （节点的提示词、追问、回答、产出全在各自的节点会话里；运行进度、暂停原因、
// 哪一步在跑全在 workflow_runs / workflow_run_nodes）。
//
// 两条防线：写入口（insertChatMessageTx）直接拒绝往主会话写消息；下面这几个
// 读入口对主会话返回空——想拿主会话的聊天记录「干活」的代码拿不到东西，只能走
// GetWorkflowRunHistoryPaged（聚合节点会话）或运行详情。加新读路径时用这个函数
// 判断，别自己查 chat_history。
func workflowRunSessionOwnHistoryEmpty(sessionID string) bool {
	return IsWorkflowRunSession(sessionID)
}

// GetChatMessageCount returns the number of messages in a session (including streaming).
func GetChatMessageCount(sessionID string) (int, error) {
	if workflowRunSessionOwnHistoryEmpty(sessionID) {
		return 0, nil
	}
	var count int
	if err := store.ReadDB().QueryRow("SELECT COUNT(*) FROM chat_history WHERE session_id = ?", sessionID).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// GetFinalizedMessageCount returns the number of finalized (non-streaming) messages in a session.
// Used to determine whether a session has real content worth preserving for RAG.
func GetFinalizedMessageCount(sessionID string) (int, error) {
	if workflowRunSessionOwnHistoryEmpty(sessionID) {
		return 0, nil
	}
	var count int
	if err := store.ReadDB().QueryRow("SELECT COUNT(*) FROM chat_history WHERE session_id = ? AND streaming = 0", sessionID).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// indexSummaryMaxRunes caps the fallback preview derived from an assistant
// reply's own text when no reading summary has been stored yet. It is
// deliberately shorter than model.ResponsePreviewMaxRunes: the index row is a
// one-line scannable preview, and the frontend truncates to 100 code points for
// display anyway — this just bounds what crosses the wire.
const indexSummaryMaxRunes = 200

// GetConversationIndex returns lightweight rows for every finalized message in a
// session — both user messages and assistant replies — ordered by id ASC, for the
// conversation index navigation feature.
//
// User rows carry {id, role, content, files, createdAt}. Assistant rows carry
// {id, role, preview, createdAt}: a bounded preview extracted from the reply's
// own conclusion so a row is never blank for a reply that does have text. The
// assistant content column is read (and discarded) only to derive that preview.
//
// Excludes in-flight (streaming) rows, whose content is still being written.
// Queued messages are absent by construction: they live in queued_messages
// until they are dequeued into chat_history.
func GetConversationIndex(sessionID string) ([]model.ChatMessage, error) {
	if workflowRunSessionOwnHistoryEmpty(sessionID) {
		return []model.ChatMessage{}, nil
	}
	// Resolve the session's group-chat policy ONCE, before the rows cursor is
	// opened: IsGroupSession issues its own query, and calling it inside the
	// loop would need a second read connection while the cursor still holds the
	// first (deadlock on the 1-connection test pool, needless contention in prod).
	isGroup := IsGroupSession(sessionID)
	rows, err := store.ReadDB().Query(
		`SELECT h.id, h.role,
		        CASE WHEN h.role = 'assistant' AND COALESCE(h.preview, '') <> '' THEN '' ELSE h.content END,
		        h.files, h.created_at, COALESCE(h.agent_id, ''), COALESCE(h.preview, '')
		 FROM chat_history h
		 WHERE h.session_id = ? AND h.streaming = 0
		 ORDER BY h.id ASC`,
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	messages := []model.ChatMessage{}
	for rows.Next() {
		var msg model.ChatMessage
		var filesJSON sql.NullString
		var storedPreview string
		if err := rows.Scan(&msg.ID, &msg.Role, &msg.Content, &filesJSON, &msg.CreatedAt, &msg.AgentID, &storedPreview); err != nil {
			return nil, err
		}
		if msg.Role == roleAssistant {
			// The assistant's content column is the heavy one (full block JSON);
			// replace it with the stored preview line before it leaves this
			// function so the response stays lightweight. Rows written before
			// the preview column (or by a path that does not fill it) fall back
			// to deriving the line here.
			text := storedPreview
			if text == "" {
				if blocks, perr := parseMessageBlocks(msg.Content); perr == nil && len(blocks) > 0 {
					text = assistantConclusionWithPolicy(isGroup, blocks)
				} else {
					// Plain-text assistant content (no block JSON) — use it as-is.
					text = ExtractPlainText(msg.Content)
				}
				text = truncateIndexText(text, indexSummaryMaxRunes)
			}
			msg.Content = ""
			msg.Preview = text
		} else if filesJSON.Valid && filesJSON.String != "" {
			msg.Files = unmarshalFilesJSON(filesJSON.String)
		}
		messages = append(messages, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return messages, nil
}

// truncateIndexText caps text at maxRunes, appending an ellipsis when anything
// was cut (see chatcontent.TruncateRunes).
func truncateIndexText(text string, maxRunes int) string {
	return chatcontent.TruncateRunes(text, maxRunes)
}

// GetMessageContent returns the plain text content of a message by its ID,
// scoped to the specified session. Returns empty string if not found.
func GetMessageContent(id int64, sessionID string) (string, error) {
	var content string
	err := store.ReadDB().QueryRow("SELECT content FROM chat_history WHERE id = ? AND session_id = ?", id, sessionID).Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return ExtractPlainText(content), nil
}

// GetMessageByID fetches a single chat message by its database ID.
// Returns the complete message including all content blocks (text, thinking, tool_use).
func GetMessageByID(id int64) (*model.ChatMessage, error) {
	var msg model.ChatMessage
	var filesJSON sql.NullString
	var streaming int
	var indexed int
	var injected int

	// project_path is resolved through projects so the wire type keeps carrying a
	// path even though the column is now an id.
	err := store.ReadDB().QueryRow(
		`SELECT h.id, h.role, h.content, h.files, h.backend, h.streaming, h.created_at, h.indexed, h.session_id,
		        COALESCE(p.path, ''), h.agent_id, h.injected
		   FROM chat_history h
		   LEFT JOIN projects p ON p.id = h.project_id
		  WHERE h.id = ?`,
		id,
	).Scan(&msg.ID, &msg.Role, &msg.Content, &filesJSON, &msg.Backend, &streaming, &msg.CreatedAt, &indexed, &msg.SessionID, &msg.ProjectPath, &msg.AgentID, &injected)
	if err != nil {
		return nil, err
	}
	msg.Streaming = streaming != 0
	msg.Indexed = indexed != 0
	msg.Injected = injected != 0
	if filesJSON.Valid && filesJSON.String != "" {
		msg.Files = unmarshalFilesJSON(filesJSON.String)
	}
	return &msg, nil
}

// GetMessagesBySessionID fetches all messages for a session by session_id alone.
// Unlike GetChatHistory, this does not require projectPath or backend — session_id is globally unique.
// Returns messages in chronological order with their full content blocks.
// Callers (fork context, recent preview) want completed history;
// queued messages are absent by construction (they live in queued_messages
// until dequeued), so no queued filter is needed.
func GetMessagesBySessionID(sessionID string) ([]model.ChatMessage, error) {
	if workflowRunSessionOwnHistoryEmpty(sessionID) {
		return []model.ChatMessage{}, nil
	}
	rows, err := store.ReadDB().Query(
		"SELECT "+chatMessageColumns+" FROM chat_history WHERE session_id = ? AND streaming = 0 ORDER BY id ASC",
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMessages(rows, sessionID)
}

// GetFinalizedMessageIDs returns the ids of a session's finalized messages, in
// chronological order.
//
// Id-only on purpose: the share-creation path needs the id SET to validate a
// selection, not the bodies — loading every content blob just to check membership
// read megabytes it never used.
func GetFinalizedMessageIDs(sessionID string) ([]int64, error) {
	if workflowRunSessionOwnHistoryEmpty(sessionID) {
		return []int64{}, nil
	}
	rows, err := store.ReadDB().Query(
		"SELECT id FROM chat_history WHERE session_id = ? AND streaming = 0 ORDER BY id ASC",
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// GetMessagesByIDsInSession loads the named messages, keeping only rows that
// belong to sessionID (the session predicate is what stops a caller from reading
// another conversation's rows by guessing an id).
//
// Returns only FINALIZED messages, like GetMessagesBySessionIDRaw. Ids that no
// longer exist are simply absent from the result — the caller decides whether
// that is an error (creation) or a skip (public read).
//
// Chunked to stay under SQLite's bind-variable limit.
func GetMessagesByIDsInSession(sessionID string, messageIDs []int64) ([]model.ChatMessage, error) {
	messages := make([]model.ChatMessage, 0, len(messageIDs))
	for start := 0; start < len(messageIDs); start += shareIDChunk {
		end := min(start+shareIDChunk, len(messageIDs))
		chunk := messageIDs[start:end]

		query := "SELECT " + chatMessageColumns +
			" FROM chat_history WHERE session_id = ? AND streaming = 0 AND id IN (" + sqlPlaceholders(len(chunk)) + ")" +
			" ORDER BY id ASC"
		args := make([]any, 0, len(chunk)+1)
		args = append(args, sessionID)
		for _, id := range chunk {
			args = append(args, id)
		}

		rows, queryErr := store.ReadDB().Query(query, args...)
		chunkMessages, err := scanRawMessages(rows, queryErr, sessionID)
		if err != nil {
			return nil, err
		}
		messages = append(messages, chunkMessages...)
	}
	// Chunks are per-id and the selection is arbitrary, so the overall order has
	// to be restored once at the end.
	sort.Slice(messages, func(i, j int) bool { return messages[i].ID < messages[j].ID })
	return messages, nil
}

// scanRawMessages reads chat_history rows WITHOUT the summary-stripping
// enrichment that scanMessages applies: the share payload needs the real blocks.
// Closes rows before returning.
func scanRawMessages(rows *sql.Rows, queryErr error, sessionID string) ([]model.ChatMessage, error) {
	if queryErr != nil {
		return nil, queryErr
	}
	defer func() { _ = rows.Close() }()

	messages := make([]model.ChatMessage, 0)
	for rows.Next() {
		msg, err := scanChatMessage(rows.Scan, sessionID)
		if err != nil {
			return nil, err
		}
		messages = append(messages, msg)
	}
	return messages, rows.Err()
}

// GetAssistantRawContents returns the raw (unmodified) content JSON of the
// most recent finalized assistant messages in a session, newest first
// (ORDER BY id DESC LIMIT previewAssistantContentLimit). Callers that need the
// real content blocks — e.g. push notification previews — use this function.
func GetAssistantRawContents(sessionID string) ([]string, error) {
	rows, err := GetAssistantRawContentsWithIDs(sessionID)
	if err != nil {
		return nil, err
	}
	contents := make([]string, len(rows))
	for i, r := range rows {
		contents[i] = r.Content
	}
	return contents, nil
}

// AssistantRawContent pairs one finalized assistant message's chat_history id
// with its raw (unmodified) content JSON.
//
// The id is what makes a notification deep-link land on the message the preview
// was taken from: the preview walks newest-first past messages that yield no
// text, so "the newest assistant row" is not necessarily the row the user was
// told about.
type AssistantRawContent struct {
	ID      int64
	Content string
}

// GetAssistantRawContentsWithIDs is GetAssistantRawContents plus each row's id,
// same ordering (newest first) and same limit.
func GetAssistantRawContentsWithIDs(sessionID string) ([]AssistantRawContent, error) {
	if workflowRunSessionOwnHistoryEmpty(sessionID) {
		return nil, nil
	}
	rows, err := store.ReadDB().Query(
		"SELECT id, content FROM chat_history WHERE session_id = ? AND role = 'assistant' AND streaming = 0 ORDER BY id DESC LIMIT ?",
		sessionID, previewAssistantContentLimit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var contents []AssistantRawContent
	for rows.Next() {
		var row AssistantRawContent
		if err := rows.Scan(&row.ID, &row.Content); err != nil {
			return nil, err
		}
		contents = append(contents, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return contents, nil
}

// unmarshalFilesJSON deserializes a files JSON column value ([{"path":"...","isDir":true/false}]).
func unmarshalFilesJSON(raw string) []model.FileEntry {
	var entries []model.FileEntry
	if err := json.Unmarshal([]byte(raw), &entries); err == nil {
		return entries
	}
	return nil
}

// jsonNull is the string form of the JSON null literal. Columns holding a JSON
// blob written by json.Marshal of a nil slice render as "null"; callers compare
// against this constant to treat that as an absent/empty value.
const jsonNull = "null"

// ExtractPlainText extracts plain text from message content in any storage
// shape (plain text, block JSON, bare array, ACP wrapper, nested dirty JSON).
// The implementation lives in internal/chatcontent so the start-up data
// migration and the runtime derive text the same way.
func ExtractPlainText(content string) string {
	return chatcontent.ExtractPlainText(content)
}

// AddChatMessage adds a message to the chat history for a given project path,
// backend, and session.
//
// Ordering note: a queued user message is NOT inserted here at enqueue time any
// more. It is materialized by MaterializeQueuedMessage only when the drain loop
// dequeues it (or mid-turn injection delivers it), which is immediately before
// its assistant reply is created. DB id order therefore equals conversational
// order, and replies need no anchor.
func AddChatMessage(projectPath, backend, sessionID, role, content string, files []model.FileEntry, streaming bool, fallbackTitle string) (int64, error) {
	return AddChatMessageWithAgent(projectPath, backend, sessionID, role, content, files, streaming, fallbackTitle, "")
}

// AddChatMessageWithAgent is AddChatMessage plus speaker attribution.
//
// agentID is written to chat_history.agent_id. For a group-chat member turn it
// is the member session ROW id (see design §4.3), NOT a real agent id; for
// ordinary single-agent turns it is empty.
func AddChatMessageWithAgent(projectPath, backend, sessionID, role, content string, files []model.FileEntry, streaming bool, fallbackTitle, agentID string, source ...string) (int64, error) {
	// Guard: reject messages to archived sessions
	var isArchived int
	if err := store.ReadDB().QueryRow("SELECT archived FROM chat_sessions WHERE id = ?", sessionID).Scan(&isArchived); err == nil && isArchived == 1 {
		return 0, fmt.Errorf("cannot add message to archived session %s", sessionID)
	}

	streamingInt := 0
	if streaming {
		streamingInt = 1
	}

	// Resolved before store.WriteBegin: store.ProjectIDForPath may write on a cache miss and
	// the write mutex is held for the transaction below.
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return 0, idErr
	}

	// Use transaction under write mutex to ensure data consistency
	var msgID int64
	var titled bool
	tx, txErr := store.WriteBegin()
	if txErr != nil {
		return 0, txErr
	}
	defer store.WriteUnlock()
	defer tx.Rollback()

	msgID, titled, txErr = insertChatMessageTx(tx, projectID, backend, sessionID, role, content, files, streamingInt, fallbackTitle, agentID, false, source...)
	if txErr != nil {
		return 0, txErr
	}

	if txErr := tx.Commit(); txErr != nil {
		return 0, txErr
	}

	// Schedule the AI rename AFTER the commit: the local title is already
	// durable, so the background call reads a consistent history, and a failure
	// there cannot roll back the user's message. Only the message that earned
	// the local title triggers it.
	if titled {
		ScheduleAutoRename(sessionID, content, files)
	}

	slog.Info("chat: persisted message",
		slog.String("session", sessionID),
		slog.String("role", role),
		slog.Int64("msgID", msgID),
		slog.Bool("streaming", streaming))
	return msgID, nil
}

// MessageSourceWorkflowPrompt marks a chat_history row that is a workflow
// node's own prompt for this turn. The row stays an ordinary user message (the
// model answers it, and the built-in backend replays it as history); the tag
// only tells the UI to fold it into one system-style line whose click opens
// the full prompt in a modal.
const MessageSourceWorkflowPrompt = "workflow_prompt"

// AddSystemMessage appends a role='system' timeline row to a session.
//
// System events record membership changes ("X joined the discussion") so the
// host and every member learn about them (decisions #40/#44). They belong to
// nobody: agent_id is empty, which is what keeps them out of the author filter
// in buildInjectionText and lets the frontend render them as a centered row.
//
// Unread counts are unaffected by construction — they count role='assistant'
// only. Requires N1's widened CHECK (role IN ('user','assistant','system')).
func AddSystemMessage(projectPath, sessionID, text string) (int64, error) {
	return AddChatMessageWithAgent(projectPath, groupBackend(sessionID), sessionID, "system", text, nil, false, "", "")
}

// ErrChatQuoteNotFound is returned when the addressed quote entry does not
// exist on the given message (wrong id, or the message carries no quotes).
var ErrChatQuoteNotFound = errors.New("chat quote not found")

// UpdateChatQuoteNote replaces the annotation on one quote attachment of a
// user message.
//
// Scoped by session_id as well as message id so a caller cannot edit another
// session's message by guessing an id. Only user rows are eligible: an
// assistant message never carries user-authored quotes.
//
// The entry is addressed by its stable quote id, NOT by array index — the index
// the client saw can drift (entries are added/removed), and a wrong index would
// silently rewrite the wrong quote's note.
//
// Concurrency: a streaming turn already built its prompt from the in-memory
// files at launch, so this cannot retroactively change what the AI saw. A
// still-queued row (queued=1) IS re-read by the drain loop, so the edit lands in
// its prompt — the user fixing their note before it runs. The UPDATE and the
// dequeue SELECT serialize on the write mutex, so there is no torn read.
func UpdateChatQuoteNote(sessionID string, messageID int64, quoteID, note string) ([]model.FileEntry, error) {
	if sessionID == "" || messageID <= 0 || quoteID == "" {
		return nil, ErrChatQuoteNotFound
	}

	// Guard: reject edits to archived sessions, mirroring AddChatMessage.
	var isArchived int
	if err := store.ReadDB().QueryRow("SELECT archived FROM chat_sessions WHERE id = ?", sessionID).Scan(&isArchived); err == nil && isArchived == 1 {
		return nil, fmt.Errorf("cannot edit a message in archived session %s", sessionID)
	}

	tx, txErr := store.WriteBegin()
	if txErr != nil {
		return nil, txErr
	}
	defer store.WriteUnlock()
	defer tx.Rollback()

	var role, filesJSON string
	if err := tx.QueryRow(
		"SELECT role, COALESCE(files, '') FROM chat_history WHERE id = ? AND session_id = ?",
		messageID, sessionID,
	).Scan(&role, &filesJSON); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrChatQuoteNotFound
		}
		return nil, err
	}
	if role != "user" {
		return nil, ErrChatQuoteNotFound
	}

	entries := unmarshalFilesJSON(filesJSON)

	found := false
	for i := range entries {
		if entries[i].IsQuote() && entries[i].ID == quoteID {
			entries[i].Note = note
			found = true
			break
		}
	}
	if !found {
		return nil, ErrChatQuoteNotFound
	}

	data, err := json.Marshal(entries)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec("UPDATE chat_history SET files = ? WHERE id = ? AND session_id = ?", string(data), messageID, sessionID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return entries, nil
}

// insertChatMessageTx performs the chat_history INSERT plus the shared
// session touches (updated_at refresh and first-user-message title generation)
// inside the caller's transaction.
//
// It returns the LastInsertId (msgID) and whether this call wrote the session's
// local title (titled), so the caller can schedule the AI rename for exactly the
// message that earned the title. The caller owns Commit/Rollback.
func insertChatMessageTx(tx *sql.Tx, projectID int64, backend, sessionID, role, content string, files []model.FileEntry, streamingInt int, fallbackTitle, agentID string, injected bool, source ...string) (int64, bool, error) {
	var filesJSON string
	if len(files) > 0 {
		data, _ := json.Marshal(files)
		filesJSON = string(data)
	}

	injectedInt := 0
	if injected {
		injectedInt = 1
	}
	// Variadic for the same reason as AddQueuedMessage: only the in-chat
	// scheduled path tags its message, every other caller leaves it empty.
	msgSource := ""
	if len(source) > 0 {
		msgSource = source[0]
	}
	// The conversation index reads this line instead of parsing the message
	// body. Only assistant replies need it; resolve the group policy from the
	// session row inside the same transaction.
	//
	// 工作流运行会话（主会话）只是壳，**一条聊天记录都不该写**：节点对话都在
	// 各自的节点会话里，运行进度看 workflow_runs / workflow_run_nodes。这里
	// 是唯一的写入口，所以守卫就放在这：任何路径想往主会话写一条消息都会被
	// 拒绝，而不是悄悄写进去、又变成「主会话里怎么有聊天记录」。
	preview := ""
	var sessionType string
	if serr := tx.QueryRow("SELECT COALESCE(session_type, '') FROM chat_sessions WHERE id = ?", sessionID).Scan(&sessionType); serr != nil && !errors.Is(serr, sql.ErrNoRows) {
		// Fail closed: a failed lookup must never let a write slip into a run
		// session just because its type could not be read. The one exception is
		// a minimal schema without the column (test fixtures) — there is no run
		// session type to be fooled about, so treat it as an ordinary session.
		if !strings.Contains(serr.Error(), "no such column") {
			return 0, false, fmt.Errorf("read session type for %s: %w", sessionID, serr)
		}
	}
	if sessionType == store.SessionTypeWorkflow || sessionType == store.SessionTypeWorkflowCron {
		return 0, false, fmt.Errorf("workflow run session %s has no chat history of its own", sessionID)
	}
	if role == "assistant" {
		preview = ChatMessagePreview(content, IsGroupSessionType(sessionType))
	}
	result, txErr := tx.Exec(
		"INSERT INTO chat_history (project_id, backend, session_id, role, content, preview, files, streaming, indexed, agent_id, injected, source) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)",
		projectID, backend, sessionID, role, content, preview, filesJSON, streamingInt, agentID, injectedInt, msgSource,
	)
	if txErr != nil {
		return 0, false, txErr
	}

	// Update session's updated_at timestamp
	if _, txErr = tx.Exec("UPDATE chat_sessions SET updated_at = CURRENT_TIMESTAMP WHERE id = ?", sessionID); txErr != nil {
		return 0, false, txErr
	}

	titled := false
	if role == "user" {
		var err error
		titled, err = maybeAutoTitleSessionTx(tx, sessionID, content, files, fallbackTitle)
		if err != nil {
			return 0, false, err
		}
	}

	msgID, err := result.LastInsertId()
	return msgID, titled, err
}

// Session title sources, ordered by priority (higher rank wins). The stored
// title is always the effective title; priority is enforced only on WRITE, so
// every read path keeps returning chat_sessions.title unchanged.
//
// 会话标题来源，按优先级排序（rank 高者胜）。title 列始终保存有效标题；优先级只在
// 写入时门控，因此所有读取路径照常返回 chat_sessions.title，无需改动。
const (
	// TitleSourcePlaceholder: auto placeholder (e.g. "New Session 3"),
	// replaceable by the first user message.
	TitleSourcePlaceholder = "placeholder"
	// TitleSourceAuto: derived from the first user message / attachments.
	TitleSourceAuto = "auto"
	// TitleSourceCustom: deliberately chosen by the user (manual rename,
	// meaningful title at creation, task name, fork, imported title).
	TitleSourceCustom = "custom"
)

// titleSourceRank maps a title_source value to its priority. An empty or
// unknown value (e.g. a minimal test schema without the column) ranks 0, which
// preserves the historical "auto-title may overwrite" behavior.
func titleSourceRank(source string) int {
	switch source {
	case TitleSourceAuto:
		return 1
	case TitleSourceCustom:
		return 2
	default: // "" or TitleSourcePlaceholder
		return 0
	}
}

// maybeAutoTitleSessionTx sets the session title from a user message, unless the
// title was deliberately chosen (title_source='custom'): a manual rename, or a
// meaningful title supplied at creation (task, continue, imported session).
//
// The gate is title_source, not the message count. A placeholder title (rank 0)
// may be replaced; once the title becomes 'auto' (rank 1) its rank blocks every
// later message, so only the session's FIRST user message ever re-titles it.
//
// Two kinds of session are placeholder and therefore auto-title:
//
//   - A freshly created blank session — its "New Session 3" placeholder is
//     replaced by what the user actually asked.
//   - A FORK, whose copied history means its own first message is never message
//     #1. Gating on `count == 1` (as this used to) left a fork showing the
//     inherited "🔀 <source title>" prefix forever, never describing its own
//     topic; forks now leave the title replaceable so the first message after
//     the fork point names it. A fork's title is still locked the moment the
//     user renames it by hand (that writes 'custom', rank 2).
//
// The deliberate-title paths (task, continue-from-execution, ACP import) all
// write 'custom', so broadening the gate to "any message while placeholder"
// cannot clobber them.
//
// The returned bool reports whether a title was actually written by THIS call.
// Callers use it to decide whether to schedule the AI rename (service.
// session_auto_title.go): the AI layer must only run for the same one message
// that earned the local title, not on every message of the session.
func maybeAutoTitleSessionTx(tx *sql.Tx, sessionID, content string, files []model.FileEntry, fallbackTitle string) (bool, error) {
	var source string
	columnMissing := false
	// Best-effort read. A missing column means a minimal test schema; anything
	// else is unexpected and worth surfacing, since it would silently overwrite a
	// locked title.
	if err := tx.QueryRow("SELECT COALESCE(title_source, '') FROM chat_sessions WHERE id = ?", sessionID).Scan(&source); err != nil {
		if strings.Contains(err.Error(), "no such column") {
			columnMissing = true
		} else {
			slog.Warn("chat: could not read title_source; auto-title may overwrite a locked title",
				slog.String("session", sessionID), slog.String("err", err.Error()))
		}
	}
	if columnMissing {
		// No title_source to gate on, so the message count is the only signal
		// available. Keep the historical "first message only" rule exactly — with
		// no column every message would otherwise look like a placeholder.
		var count int
		if txErr := tx.QueryRow("SELECT COUNT(*) FROM chat_history WHERE session_id = ?", sessionID).Scan(&count); txErr != nil || count != 1 {
			// A read failure here means "cannot prove this is the first message",
			// so skip titling rather than risk clobbering a locked title.
			return false, nil //nolint:nilerr // best-effort title; a failed count read must not fail the message insert
		}
	} else if titleSourceRank(source) >= titleSourceRank(TitleSourceAuto) {
		// Already auto-titled or deliberately named — never clobber.
		return false, nil
	}
	title := sessionTitleSourceText(tx, sessionID, content)
	if title == "" && len(files) > 0 {
		title = titleFromFileEntries(files)
	}
	if title == "" {
		title = fallbackTitle
	}
	if runes := []rune(title); len(runes) > 50 {
		title = string(runes[:50]) + "..."
	}
	if _, err := tx.Exec("UPDATE chat_sessions SET title = ?, title_source = ? WHERE id = ?", title, TitleSourceAuto, sessionID); err != nil {
		return false, err
	}
	return true, nil
}

// sessionTitleSourceText returns the text a session title should be derived
// from. For a GROUP session the user's message may carry the @ protocol,
// including `private` (密送) notes — those must never become the title (a note
// addressed to one member would be exposed to everyone who sees the session
// list). The protocol is stripped for group sessions only: a single chat has no
// protocol, so a message that merely DISCUSSES the tag syntax keeps its text.
//
// A read failure falls back to the raw text: titling is best-effort and must
// never fail the message insert, and the pre-existing behavior is preserved.
func sessionTitleSourceText(tx *sql.Tx, sessionID, content string) string {
	plain := ExtractPlainText(content)
	var sessionType string
	if err := tx.QueryRow("SELECT COALESCE(session_type, '') FROM chat_sessions WHERE id = ?", sessionID).Scan(&sessionType); err != nil {
		return plain
	}
	if sessionType == store.SessionTypeGroup {
		return strings.TrimSpace(grouprouting.StripProtocolTags(plain))
	}
	return plain
}

// applyAutoTitle sets the session title from a user message outside a
// transaction. Used by the enqueue path, which persists into queued_messages
// (not chat_history) and therefore cannot use maybeAutoTitleSessionTx's
// chat_history count fallback: it wraps the same logic in its own transaction.
//
// It returns whether the title was written, so the caller can schedule the AI
// rename for exactly this message.
func applyAutoTitle(sessionID, content string, files []model.FileEntry, fallbackTitle string) (bool, error) {
	tx, err := store.WriteBegin()
	if err != nil {
		return false, err
	}
	defer store.WriteUnlock()
	defer tx.Rollback()
	titled, err := maybeAutoTitleSessionTx(tx, sessionID, content, files, fallbackTitle)
	if err != nil {
		return false, err
	}
	return titled, tx.Commit()
}

// AutoTitleFromText names a placeholder-titled session from a piece of text that
// is NOT a chat message — a workflow run session has no chat rows of its own
// (the run input lives in workflow_runs.input), but the run session is still
// titled the way a single chat is named by its first message: locally from the
// text first, then (when enabled) overwritten by the AI rename. Only a
// placeholder title is touched; a title the user renamed stays.
func AutoTitleFromText(sessionID, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	tx, err := store.WriteBegin()
	if err != nil {
		slog.Warn("auto-title: begin tx failed", slog.String("session", sessionID), slog.String("err", err.Error()))
		return
	}
	defer store.WriteUnlock()
	defer tx.Rollback()
	titled, err := maybeAutoTitleSessionTx(tx, sessionID, text, nil, "")
	if err != nil {
		slog.Warn("auto-title: failed", slog.String("session", sessionID), slog.String("err", err.Error()))
		return
	}
	if err := tx.Commit(); err != nil {
		slog.Warn("auto-title: commit failed", slog.String("session", sessionID), slog.String("err", err.Error()))
		return
	}
	if titled {
		ScheduleAutoRename(sessionID, text, nil)
	}
}

// titleFromFileEntries builds a session title from file entries by extracting
// basenames and joining them with commas. Returns empty string if no files.
//
// Quote entries have no meaningful basename (their Path is a label, empty for
// a quote taken from a chat message), so the first line of the quoted text is
// used instead. Without this a quote-only message would title itself from a
// bare filename or fall through to the generic fallback, even though the
// quoted text is right there and far more descriptive.
func titleFromFileEntries(files []model.FileEntry) string {
	if len(files) == 0 {
		return ""
	}
	names := make([]string, 0, len(files))
	for _, f := range files {
		// An item's title (or its first text line) names it far better than an
		// empty basename ever could — an item has no path at all.
		if f.IsItem() {
			name := strings.Join(strings.Fields(f.Title), " ")
			if name == "" {
				name = firstNonEmptyLine(f.Text)
			}
			if name != "" {
				names = append(names, name)
			}
			continue
		}
		if f.IsQuote() {
			if line := firstNonEmptyLine(f.Text); line != "" {
				names = append(names, line)
				continue
			}
			// Empty quoted text (e.g. a quote staged before typing) still has
			// the source label to fall back on, which beats no title at all.
			// Deliberately falls through to the basename below.
		}
		name := filepath.Base(f.Path)
		if name != "" && name != "." {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return strings.Join(names, ", ")
}

// firstNonEmptyLine returns the first line of s that has non-whitespace
// content, trimmed, capped at maxTitleLineRunes so one long quoted line cannot
// blow up the title. Empty when every line is blank.
func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if runes := []rune(line); len(runes) > maxTitleLineRunes {
			return string(runes[:maxTitleLineRunes])
		}
		return line
	}
	return ""
}

// maxTitleLineRunes caps a title derived from a quote's first line.
const maxTitleLineRunes = 50

// ConversationProject is a project that has at least one conversation on record.
type ConversationProject struct {
	// Path is the project directory as stored with the session. It is returned
	// even when the directory no longer exists on disk.
	Path string `json:"path"`
	// SessionCount is the number of sessions recorded for the project.
	SessionCount int `json:"session_count"`
	// LastActiveAt is the most recent session creation time, "2006-01-02 15:04:05" UTC.
	LastActiveAt string `json:"last_active_at"`
	// Exists reports whether the directory is still present on disk. A deleted
	// project is still listed — its history remains searchable — but the flag
	// lets the caller tell the two apart.
	Exists bool `json:"exists"`
}

// GetConversationProjects lists every project that has conversation history,
// newest activity first.
//
// The source is the union of chat_sessions and the denormalized chat_metadata
// ledger: chat_sessions drops rows when a session is hard-deleted, while
// chat_metadata is written at message time and survives session deletion. Using
// both means a project whose sessions were all deleted still appears as long as
// any message was ever recorded for it.
//
// Paths whose directory no longer exists are INCLUDED (Exists=false). Unlike
// GetRecentProjects, which purges vanished directories from the recent list,
// this endpoint exists to make old history discoverable, so a deleted project
// must stay listed.
func GetConversationProjects() ([]ConversationProject, error) {
	rows, err := store.ReadDB().QueryContext(context.Background(), `
		SELECT p.path, COUNT(*), MAX(agg.last_at) FROM (
			SELECT project_id, created_at AS last_at FROM chat_sessions
			 WHERE project_id != 0 AND session_type IN (`+store.VisibleSessionTypeInClause+`)
			UNION ALL
			SELECT project_id, created_at AS last_at FROM chat_metadata WHERE project_id != 0
		) agg
		JOIN projects p ON p.id = agg.project_id
		GROUP BY agg.project_id
		ORDER BY MAX(agg.last_at) DESC, p.path ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	projects := make([]ConversationProject, 0, 16)
	for rows.Next() {
		var p ConversationProject
		if err := rows.Scan(&p.Path, &p.SessionCount, &p.LastActiveAt); err != nil {
			return nil, err
		}
		if info, statErr := os.Stat(p.Path); statErr == nil && info.IsDir() {
			p.Exists = true
		}
		projects = append(projects, p)
	}
	return projects, rows.Err()
}

// GetRecentProjects returns the most recent project paths as a flat list.
//
// It filters out paths whose directories no longer exist on disk (removing
// those rows from the database) and caps the result at the configured limit.
// Callers that need to know which paths belong to the same git repository use
// GetRecentProjectGroups instead; this flat form exists for callers that only
// need the most recent path, such as the default-project fallback.
func GetRecentProjects() ([]string, error) {
	limit := model.RecentProjectsMaxCount
	if limit <= 0 {
		limit = 10
	}

	valid, err := loadRecentProjectRows(context.Background())
	if err != nil {
		return nil, err
	}

	paths := make([]string, 0, limit)
	for _, r := range valid {
		if len(paths) >= limit {
			break
		}
		paths = append(paths, r.path)
	}
	return paths, nil
}

// AddRecentProject upserts a project path and prunes old entries beyond configured limit.
func AddRecentProject(projectPath string) error {
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return idErr
	}
	_, err := store.WriteExec(
		"INSERT INTO recent_projects (project_id, accessed_at) VALUES (?, CURRENT_TIMESTAMP) "+
			"ON CONFLICT(project_id) DO UPDATE SET accessed_at = CURRENT_TIMESTAMP",
		projectID,
	)
	if err != nil {
		return err
	}
	limit := model.RecentProjectsMaxCount
	if limit <= 0 {
		limit = 10
	}
	_, err = store.WriteExec(
		"DELETE FROM recent_projects WHERE id NOT IN (SELECT id FROM recent_projects ORDER BY accessed_at DESC LIMIT ?)",
		limit,
	)
	return err
}

// RemoveRecentProject deletes a project path from the recent projects list.
// If the removed project was the default, its is_default flag is cleared first.
func RemoveRecentProject(projectPath string) error {
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return idErr
	}
	_, _ = store.WriteExec("UPDATE recent_projects SET is_default = 0 WHERE project_id = ? AND is_default = 1", projectID)
	_, err := store.WriteExec("DELETE FROM recent_projects WHERE project_id = ?", projectID)
	return err
}

// GetDefaultProject returns the project path marked as default (is_default=1),
// or falls back to the most recently accessed project, or the user's home directory,
// or the first root path. This is the server-side source of truth for project selection.
// It does NOT update accessed_at (avoids the self-reinforcing loop).
func GetDefaultProject() (string, error) {
	// 1. Try is_default=1 row
	var path string
	err := store.ReadDB().QueryRow(
		`SELECT p.path FROM recent_projects r JOIN projects p ON p.id = r.project_id
		  WHERE r.is_default = 1 LIMIT 1`,
	).Scan(&path)
	if err == nil {
		// Verify directory still exists
		if info, statErr := os.Stat(path); statErr == nil && info.IsDir() {
			return path, nil
		}
		// Stale default — clear it
		_, _ = store.WriteExec("UPDATE recent_projects SET is_default = 0 WHERE is_default = 1")
	}

	// 2. Fall back to most recently accessed (DO NOT update accessed_at)
	recents, err := GetRecentProjects()
	if err == nil && len(recents) > 0 {
		return recents[0], nil
	}

	// 3. Home directory
	if homeDir := platform.UserHomeDir(); homeDir != "" {
		return homeDir, nil
	}

	// 4. First root path
	if len(model.RootPaths) > 0 {
		return model.RootPaths[0], nil
	}

	return "", fmt.Errorf("no project path available")
}

// SetDefaultProject marks the given project path as the default project.
// It clears any existing default first (only one row can have is_default=1).
// This should only be called on user-initiated project switches.
func SetDefaultProject(projectPath string) error {
	// Clear existing default
	_, _ = store.WriteExec("UPDATE recent_projects SET is_default = 0 WHERE is_default = 1")
	// Ensure the project exists in recent_projects (upsert with accessed_at update)
	if err := AddRecentProject(projectPath); err != nil {
		return err
	}
	// Set the new default
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return idErr
	}
	_, err := store.WriteExec("UPDATE recent_projects SET is_default = 1 WHERE project_id = ?", projectID)
	return err
}

// generateSessionID generates a standard UUID v4 format session ID.
func generateSessionID() string {
	return generateUUID("", dbschema.TableChatSessions, "id")
}

// unreadCountSubquery is the per-session unread-reply count, correlated on the
// outer session alias `s`. Shared by GetSessions, GetSessionsPaged and
// GetOverviewSessions so all three agree on what "unread" means — if they
// drifted, the badge and the list would disagree about the same session.
//
// GROUP sessions take a different branch, and that is the whole point of the
// CASE: in a group every member speech is its own assistant row, so counting
// rows made the badge light up (and climb) after every single member — during a
// discussion the user is watching, they would see the session flip unread
// between speakers. What the user actually owes a group is ONE thing: a turn.
// So a group is unread exactly when its last finished turn handed the floor
// back and the user has not read it since (awaiting_user_at), and the count is
// 0 or 1 — never a message tally.
//
// It is a correlated scalar subquery, NOT a grouped LEFT JOIN. The join form
// materialized every assistant message in the project (archived sessions
// included) into a temp B-tree and then grouped it, only to join a handful of
// surviving rows back — with 15.9k assistant messages in one project that
// measured ~79ms per call, on a read pool of just 2 connections. The correlated
// form seeks per listed session via idx_history_sess_unread and measures ~0ms.
// Both forms return identical rows (verified against a real DB).
//
// Two details are load-bearing, and both are asserted by tests:
//
//  1. h.project_id = s.project_id must stay. It is redundant for rows
//     written by current code, but historic rows can disagree (messages
//     persisted under the cookie's project instead of the session's, ISS-420).
//     Dropping it would count those as unread here while UpdateLastRead anchors
//     on a different set — the two sides must agree or the badge never clears.
//  2. idx_history_sess_unread must exist. The subquery always mentions
//     project_id (see point 1), and idx_history_unread also leads with
//     project_id — so without a session_id-leading alternative the planner
//     picks idx_history_unread and rescans the whole project once per listed
//     session (~186ms vs 0.01ms measured on a 15.9k-message project). The
//     index is what makes the seek win; it is not merely an optimisation.
//
// COUNT never returns NULL, so no COALESCE is needed (the old LEFT JOIN did
// need one, because a missed join yields NULL).
const unreadCountSubquery = `CASE
			WHEN s.session_type = '` + store.SessionTypeGroup + `' THEN
				CASE WHEN s.awaiting_user_at IS NOT NULL THEN 1 ELSE 0 END
			ELSE (SELECT COUNT(*) FROM chat_history h
				WHERE h.session_id = s.id
				  AND h.project_id = s.project_id
				  AND h.role = 'assistant' AND h.streaming = 0
				  AND (s.last_read_at IS NULL OR COALESCE(h.completed_at, h.created_at) > s.last_read_at)
			) END AS unread_count`

// sessionsQueryBase is the prefix of GetSessions' query, up to (not including)
// the backend filter and ORDER BY. Package-level so the query-plan test can
// EXPLAIN the query production actually runs — asserting on unreadCountSubquery
// alone would miss a caller that switched back to the grouped-join form.
const sessionsQueryBase = `SELECT s.id, s.title, s.backend, s.agent_id, s.agent_source, s.model, s.session_type, s.source_session_id, s.pinned, s.sort_order, s.created_at, s.updated_at, s.last_read_at, s.agent_takeover_from, ` + sessionEmptyExpr + ` AS is_empty,
		` + unreadCountSubquery + `
		FROM chat_sessions s
		WHERE s.project_id = ? AND s.archived = 0 AND s.session_type IN (` + store.VisibleSessionTypeInClause + `)`

// overviewSessionsQuery is GetOverviewSessions' full query. Package-level for
// the same reason as sessionsQueryBase.
const overviewSessionsQuery = `SELECT s.id, s.title, s.backend, s.agent_id, s.agent_source, s.model, s.session_type, s.source_session_id, s.created_at, s.updated_at, s.last_read_at, COALESCE(p.path, ''), s.agent_takeover_from,
		` + unreadCountSubquery + `
		FROM chat_sessions s
		LEFT JOIN projects p ON p.id = s.project_id
		WHERE s.archived = 0 AND s.session_type IN (` + store.VisibleSessionTypeInClause + `)
		ORDER BY s.updated_at DESC, s.id DESC`

// pagedSessionsQueryBase is the prefix of GetSessionsPaged' query, up to (not
// including) the backend/tag/cursor filters and ORDER BY/LIMIT. Package-level
// for the same reason as sessionsQueryBase.
const pagedSessionsQueryBase = `SELECT s.id, s.title, s.backend, s.agent_id, s.agent_source, s.model, s.session_type, s.source_session_id, s.pinned, s.sort_order, s.created_at, s.updated_at, s.last_read_at, COALESCE(p.path, ''), s.agent_takeover_from, s.project_id, ` + sessionEmptyExpr + ` AS is_empty,
		` + unreadCountSubquery + `
		FROM chat_sessions s
		LEFT JOIN projects p ON p.id = s.project_id
		WHERE s.project_id = ? AND s.archived = 0 AND s.session_type IN (` + store.VisibleSessionTypeInClause + `)`

// legacySortSpec is the ordering used when a caller passes no explicit spec:
// the pre-menu behavior (drag order leads, then the timestamp column the
// chat.session_sort_recent switch selects), with no empty-session rule.
// Production handlers always pass an explicit spec.
func legacySortSpec() SessionSortSpec {
	return SessionSortSpec{Mode: SessionSortLegacy}
}

// effectiveSortSpec returns the caller's spec, or the legacy default when the
// variadic argument was omitted.
func effectiveSortSpec(spec []SessionSortSpec) SessionSortSpec {
	if len(spec) > 0 {
		return spec[0]
	}
	return legacySortSpec()
}

// GetSessions retrieves chat sessions for a given project path, ordered by
// pinned DESC, sort_order ASC, then a timestamp DESC — pinned sessions are a
// fixed block at the top, then the user's manual drag order, and rows the user
// has never dragged (all still sort_order 0) fall back to creation order by
// default, or to most-recent-activity-first when chat.session_sort_recent is
// enabled (see sessionOrderColumn). If backend is non-empty, filters by
// backend; otherwise returns all backends.
//
// Only returns interactive sessions (session_type in chat/group; excludes
// scheduled and hidden group_member rows).
//
// The unread count is unreadCountSubquery — see its doc comment for why it is a
// correlated subquery rather than a grouped join.
func GetSessions(projectPath, backend string, spec ...SessionSortSpec) ([]model.ChatSession, error) {
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return []model.ChatSession{}, idErr
	}
	sessions := []model.ChatSession{}
	query := sessionsQueryBase
	args := []interface{}{projectID}
	if backend != "" {
		query += " AND s.backend = ?"
		args = append(args, backend)
	}
	spec0 := effectiveSortSpec(spec)
	if spec0.HideEmpty {
		query += sessionHideEmptyFilter
	}
	query += " ORDER BY " + sessionListOrderBy(spec0, true)

	rows, err := store.ReadDB().Query(query, args...)
	if err != nil {
		return sessions, err
	}
	defer rows.Close()

	for rows.Next() {
		var s model.ChatSession
		var lastRead sql.NullTime
		var sourceSessionID sql.NullString
		var isEmpty int
		if err := rows.Scan(&s.ID, &s.Title, &s.Backend, &s.AgentID, &s.AgentSource, &s.Model, &s.SessionType, &sourceSessionID, &s.Pinned, &s.SortOrder, &s.CreatedAt, &s.UpdatedAt, &lastRead, &s.AgentTakeoverFrom, &isEmpty, &s.UnreadCount); err != nil {
			return nil, err
		}
		s.IsEmpty = isEmpty != 0
		if lastRead.Valid {
			s.LastReadAt = &lastRead.Time
		}
		if sourceSessionID.Valid {
			s.SourceSessionID = sourceSessionID.String
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}

// GetOverviewSessions returns all non-archived chat sessions across every
// project (for the floating window overview panel), including per-session
// unread counts. Unread is computed per-project (matched by project_path) so
// sessions in different projects don't interfere.
//
// The unread count is unreadCountSubquery — see its doc comment for why it is a
// correlated subquery rather than a grouped join.
func GetOverviewSessions() ([]model.ChatSession, error) {
	sessions := []model.ChatSession{}
	query := overviewSessionsQuery
	rows, err := store.ReadDB().Query(query)
	if err != nil {
		return sessions, err
	}
	defer rows.Close()
	for rows.Next() {
		var s model.ChatSession
		var lastRead sql.NullTime
		var sourceSessionID sql.NullString
		if err := rows.Scan(&s.ID, &s.Title, &s.Backend, &s.AgentID, &s.AgentSource, &s.Model, &s.SessionType, &sourceSessionID, &s.CreatedAt, &s.UpdatedAt, &lastRead, &s.ProjectPath, &s.AgentTakeoverFrom, &s.UnreadCount); err != nil {
			return nil, err
		}
		if lastRead.Valid {
			s.LastReadAt = &lastRead.Time
		}
		if sourceSessionID.Valid {
			s.SourceSessionID = sourceSessionID.String
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}

// GetSessionsPaged retrieves chat sessions with cursor-based pagination,
// ordered by pinned DESC, sort_order ASC, then a timestamp DESC — pinned
// sessions are a fixed block at the top, then the user's manual drag order, and
// rows never dragged fall back to creation order by default, or to
// most-recent-activity-first when chat.session_sort_recent is enabled (see
// sessionOrderColumn). limit=0 means no limit (returns all sessions).
//
// The cursor is the full sort key of the last row of the previous page, not
// just its timestamp. Ordering is (pinned DESC, sort_order ASC, <ts> DESC,
// id DESC), so the keyset predicate must compare all four columns
// lexicographically:
//
//	pinned < cursorPinned
//	OR (pinned = cursorPinned AND (sort_order > cursorSortOrder
//	      OR (sort_order = cursorSortOrder AND (<ts> < cursor
//	            OR (<ts> = cursor AND id < cursorID)))))
//
// The cursor column must match the ORDER BY column exactly, and that column
// depends on chat.session_sort_recent: feeding a created_at cursor into an
// updated_at filter (or vice versa) makes `<ts> < cursor` match rows already
// returned on the previous page, duplicating the list.
// cursorSortOrder and cursorPinned are optional: when either is nil the legacy
// timestamp-only predicate is used, so callers that do not track the full sort
// key still page without error.
//
// Returns sessions and hasMore flag.
// GetSessionsPaged returns a keyset-paginated page of active chat sessions for
// projectPath. tagName, when non-empty, restricts the page to sessions carrying
// a tag of that name visible in this project (global, or this project's own).
func GetSessionsPaged(projectPath, backend string, limit int, cursor string, cursorID string, cursorSortOrder *int, cursorPinned *bool, tagName string, spec ...SessionSortSpec) ([]model.ChatSession, bool, error) {
	// No limit: return all sessions
	if limit <= 0 {
		sessions, err := GetSessions(projectPath, backend, spec...)
		if err != nil {
			return nil, false, err
		}
		if tagName != "" {
			sessions, err = FilterSessionsByTag(sessions, projectPath, tagName)
			if err != nil {
				return nil, false, err
			}
		}
		return sessions, false, nil
	}

	// Build main query with cursor and limit+1.
	// The unread count is unreadCountSubquery — see its doc comment for why it
	// is a correlated subquery rather than a grouped join.
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return nil, false, idErr
	}
	query := pagedSessionsQueryBase
	args := []interface{}{projectID}
	if backend != "" {
		query += " AND s.backend = ?"
		args = append(args, backend)
	}
	if tagName != "" {
		// EXISTS rather than a JOIN: a join would multiply rows per tag and
		// break the LIMIT/keyset arithmetic below. The visibility predicate
		// mirrors ListSessionTags so a session can only be matched by a
		// definition it can actually see (global, or its own project's).
		query += ` AND EXISTS (
			SELECT 1 FROM session_tag_links l
			JOIN session_tags t ON t.id = l.tag_id
			WHERE l.session_id = s.id
			  AND t.name = ? COLLATE NOCASE
			  AND (t.scope = 'global' OR t.project_id = ?))`
		args = append(args, tagName, projectID)
	}

	if len(spec) > 0 {
		s := spec[0]
		if s.HideEmpty {
			query += sessionHideEmptyFilter
		}
		s.Cursor = cursor
		s.CursorID = cursorID
		s.CursorPinned = cursorPinned
		s.CursorSortOrder = cursorSortOrder
		if cursor != "" && cursorID != "" {
			if pred, predArgs, ok := sessionListCursorPredicate(s, true); ok {
				query += " AND " + pred
				args = append(args, predArgs...)
			} else {
				// Partial cursor (a caller that did not track the full sort key):
				// keep the legacy timestamp + id predicate.
				orderCol := "s." + SessionCursorColumn(s)
				query += " AND (" + orderCol + " < ? OR (" + orderCol + " = ? AND s.id < ?))"
				args = append(args, cursor, cursor, cursorID)
			}
		}
		query += " ORDER BY " + sessionListOrderBy(s, true) + " LIMIT ?"
		args = append(args, limit+1)
		return queryPagedSessions(query, args, limit)
	}

	if cursor != "" && cursorID != "" {
		// The keyset predicate must compare the same column the ORDER BY uses,
		// or the page boundary lands in the wrong place (duplicates / gaps).
		orderCol := sessionOrderColumn()
		if cursorSortOrder != nil && cursorPinned != nil {
			// Full keyset: pinned is the leading sort column (descending), then
			// sort_order (ascending), then the timestamp DESC / id DESC. A row is
			// "after" the cursor when it sits in a later pinned group, or in the
			// same group with a greater sort_order, or with the same sort_order
			// and an older timestamp / smaller id.
			pinnedInt := 0
			if *cursorPinned {
				pinnedInt = 1
			}
			query += " AND (s.pinned < ? OR (s.pinned = ? AND (s.sort_order > ? OR (s.sort_order = ? AND (" + orderCol + " < ? OR (" + orderCol + " = ? AND s.id < ?))))))"
			args = append(args, pinnedInt, pinnedInt, *cursorSortOrder, *cursorSortOrder, cursor, cursor, cursorID)
		} else {
			// Legacy cursor (timestamp + id only), for callers that do not
			// track the full sort key.
			query += " AND (" + orderCol + " < ? OR (" + orderCol + " = ? AND s.id < ?))"
			args = append(args, cursor, cursor, cursorID)
		}
	}
	query += " ORDER BY s.pinned DESC, s.sort_order ASC, " + sessionOrderColumn() + " DESC, s.id DESC LIMIT ?"
	args = append(args, limit+1)

	return queryPagedSessions(query, args, limit)
}

// queryPagedSessions runs a paged-session query built from either
// pagedSessionsQueryBase or globalPagedSessionsQueryBase (same column list),
// scans limit+1 rows to compute hasMore, and returns the page.
func queryPagedSessions(query string, args []interface{}, limit int) ([]model.ChatSession, bool, error) {
	rows, err := store.ReadDB().Query(query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	sessions := []model.ChatSession{}
	for rows.Next() {
		var s model.ChatSession
		var lastRead sql.NullTime
		var sourceSessionID sql.NullString
		var isEmpty int
		if err := rows.Scan(&s.ID, &s.Title, &s.Backend, &s.AgentID, &s.AgentSource, &s.Model, &s.SessionType, &sourceSessionID, &s.Pinned, &s.SortOrder, &s.CreatedAt, &s.UpdatedAt, &lastRead, &s.ProjectPath, &s.AgentTakeoverFrom, &s.ProjectID, &isEmpty, &s.UnreadCount); err != nil {
			return nil, false, err
		}
		s.IsEmpty = isEmpty != 0
		if lastRead.Valid {
			s.LastReadAt = &lastRead.Time
		}
		if sourceSessionID.Valid {
			s.SourceSessionID = sourceSessionID.String
		}
		sessions = append(sessions, s)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := len(sessions) > limit
	if hasMore {
		sessions = sessions[:limit]
	}
	return sessions, hasMore, nil
}

// globalPagedSessionsQueryBase is the prefix of GetGlobalSessionsPaged's query:
// every project's visible non-archived sessions, carrying their owning project
// path so the global list can label each row. Ordering is pinned first, then
// the same timestamp column the per-project list uses (created_at by default,
// updated_at when chat.session_sort_recent is on), then id as a stable tiebreak.
const globalPagedSessionsQueryBase = `SELECT s.id, s.title, s.backend, s.agent_id, s.agent_source, s.model, s.session_type, s.source_session_id, s.pinned, s.sort_order, s.created_at, s.updated_at, s.last_read_at, COALESCE(p.path, ''), s.agent_takeover_from, s.project_id, ` + sessionEmptyExpr + ` AS is_empty,
		` + unreadCountSubquery + `
		FROM chat_sessions s
		LEFT JOIN projects p ON p.id = s.project_id
		WHERE s.archived = 0 AND s.session_type IN (` + store.VisibleSessionTypeInClause + `)`

// globalTagFilterSQL narrows the global list to sessions carrying a tag of the
// given name. A tag definition is visible to a session when it is global or
// belongs to that session's own project (mirrors ListGlobalTagsInUse).
const globalTagFilterSQL = ` AND EXISTS (
			SELECT 1 FROM session_tag_links l
			JOIN session_tags t ON t.id = l.tag_id
			WHERE l.session_id = s.id
			  AND t.name = ? COLLATE NOCASE
			  AND (t.scope = 'global' OR t.project_id = s.project_id))`

// ErrIncompleteCursor is returned when a grouped global-list page is requested
// with a cursor that lacks a sort key (the project id). Falling back to the
// timestamp-only predicate would walk a different order and silently skip rows.
var ErrIncompleteCursor = errors.New("incomplete session list cursor")

// GlobalProjectOrder computes the grouped global list's FROZEN project
// ranking for one paging session: the caller's project first (when known),
// then the remaining projects by their most recent session activity
// (MAX(updated_at) of their visible, non-archived sessions), newest first,
// project id descending as the tiebreak. The first page computes it and the
// client echoes it back with the cursor, so scrolling is not disturbed by a
// message sent in the meantime.
func GlobalProjectOrder(currentProjectID int64) ([]int64, error) {
	rows, err := store.ReadDB().Query(`
		SELECT s.project_id
		  FROM chat_sessions s
		 WHERE s.archived = 0
		   AND s.session_type IN (` + store.VisibleSessionTypeInClause + `)
		 GROUP BY s.project_id
		 ORDER BY MAX(s.updated_at) DESC, s.project_id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	order := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		order = append(order, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if currentProjectID != 0 {
		// Lift the caller's project to the front, keeping the rest in place.
		lifted := make([]int64, 0, len(order)+1)
		lifted = append(lifted, currentProjectID)
		for _, id := range order {
			if id != currentProjectID {
				lifted = append(lifted, id)
			}
		}
		order = lifted
	}
	return order, nil
}

// GetGlobalSessionsPaged returns one page of every project's sessions, pinned
// first then most recent (per sessionOrderColumn), with a keyset cursor on
// (pinned, timestamp, id). When spec.ProjectOrder is non-empty the list is
// grouped by project in that frozen order and each group keeps the same
// order. limit <= 0 returns an empty page (callers must page).
func GetGlobalSessionsPaged(limit int, cursor string, cursorID string, cursorPinned *bool, spec ...SessionSortSpec) ([]model.ChatSession, bool, error) {
	if limit <= 0 {
		return []model.ChatSession{}, false, nil
	}
	query := globalPagedSessionsQueryBase
	args := []interface{}{}
	if len(spec) > 0 {
		s := spec[0]
		if s.HideEmpty {
			query += sessionHideEmptyFilter
		}
		s.Cursor = cursor
		s.CursorID = cursorID
		s.CursorPinned = cursorPinned
		if s.TagName != "" {
			query += globalTagFilterSQL
			args = append(args, s.TagName)
		}
		if cursor != "" && cursorID != "" {
			if pred, predArgs, ok := sessionListCursorPredicate(s, false); ok {
				query += " AND " + pred
				args = append(args, predArgs...)
			} else if len(s.ProjectOrder) > 0 {
				// Grouped list with an incomplete cursor: the timestamp-only
				// fallback would walk a different order and silently skip rows,
				// so refuse instead of degrading.
				return nil, false, fmt.Errorf("%w: grouped cursor needs cursor_project_id", ErrIncompleteCursor)
			} else {
				orderCol := "s." + SessionCursorColumn(s)
				query += " AND (" + orderCol + " < ? OR (" + orderCol + " = ? AND s.id < ?))"
				args = append(args, cursor, cursor, cursorID)
			}
		}
		query += " ORDER BY " + sessionListOrderBy(s, false) + " LIMIT ?"
		args = append(args, limit+1)
		return queryPagedSessions(query, args, limit)
	}
	if cursor != "" && cursorID != "" {
		orderCol := sessionOrderColumn()
		if cursorPinned != nil {
			pinnedInt := 0
			if *cursorPinned {
				pinnedInt = 1
			}
			query += " AND (s.pinned < ? OR (s.pinned = ? AND (" + orderCol + " < ? OR (" + orderCol + " = ? AND s.id < ?))))"
			args = append(args, pinnedInt, pinnedInt, cursor, cursor, cursorID)
		} else {
			query += " AND (" + orderCol + " < ? OR (" + orderCol + " = ? AND s.id < ?))"
			args = append(args, cursor, cursor, cursorID)
		}
	}
	query += " ORDER BY s.pinned DESC, " + sessionOrderColumn() + " DESC, s.id DESC LIMIT ?"
	args = append(args, limit+1)

	return queryPagedSessions(query, args, limit)
}

// GetWorkflowAgentsForSessions returns the agent ids used by each workflow run
// session's latest snapshot, in node order. Used by the global session list to
// draw the same stacked-agent preview the project list gets from its workflow
// endpoints. Non-workflow / unknown sessions are absent from the map.
func GetWorkflowAgentsForSessions(sessionIDs []string) map[string][]string {
	out := map[string][]string{}
	if len(sessionIDs) == 0 {
		return out
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(sessionIDs)), ",")
	args := make([]any, len(sessionIDs))
	for i, id := range sessionIDs {
		args[i] = id
	}
	rows, err := store.ReadDB().Query(
		"SELECT session_id, snapshot_json FROM workflow_runs WHERE session_id IN ("+placeholders+") ORDER BY started_at ASC",
		args...,
	)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var sid, snap string
		if err := rows.Scan(&sid, &snap); err != nil {
			continue
		}
		var parsed struct {
			Nodes []struct {
				Type    string `json:"type"`
				AgentID string `json:"agentId"`
			} `json:"nodes"`
		}
		if err := json.Unmarshal([]byte(snap), &parsed); err != nil {
			continue
		}
		seen := map[string]bool{}
		agents := make([]string, 0, 2)
		for _, n := range parsed.Nodes {
			if n.Type != "agent" || n.AgentID == "" || seen[n.AgentID] {
				continue
			}
			seen[n.AgentID] = true
			agents = append(agents, n.AgentID)
		}
		if len(agents) > 0 {
			out[sid] = agents
		}
	}
	// A mid-iteration error means the snapshot list is incomplete; return what
	// we parsed (the caller degrades to no preview) rather than failing.
	_ = rows.Err()
	return out
}

// GetWorkflowRunBriefsForSessions returns, for each workflow run session, the
// state of its latest run: status, round, and the nodes currently running or
// waiting for the user. Used by the session list endpoints (project list and
// global list alike) so a run row renders its state from the row itself.
// Non-workflow / unknown sessions are absent from the map.
func GetWorkflowRunBriefsForSessions(sessionIDs []string) map[string]*model.WorkflowRunBrief { //nolint:gocognit // 批量查询 + 节点台账拼接，顺序分支多
	out := map[string]*model.WorkflowRunBrief{}
	if len(sessionIDs) == 0 {
		return out
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(sessionIDs)), ",")
	args := make([]any, len(sessionIDs))
	for i, id := range sessionIDs {
		args[i] = id
	}
	// Latest run per session: ORDER BY started_at ASC, so the last row seen
	// for a session wins. A session normally has exactly one run.
	rows, err := store.ReadDB().Query(
		"SELECT id, session_id, workflow_id, status, wait_reason, round, state_json FROM workflow_runs WHERE session_id IN ("+placeholders+") ORDER BY started_at ASC, id ASC",
		args...,
	)
	if err != nil {
		return out
	}
	defer rows.Close()
	runIDs := make([]string, 0, len(sessionIDs))
	ledgers := map[string]map[string]string{}
	for rows.Next() {
		var id, sid, wfID, status, waitReason, stateJSON string
		var round int
		if scanErr := rows.Scan(&id, &sid, &wfID, &status, &waitReason, &round, &stateJSON); scanErr != nil {
			continue
		}
		out[sid] = &model.WorkflowRunBrief{ID: id, WorkflowID: wfID, Status: status, Phase: status, WaitReason: waitReason, Round: round}
		runIDs = append(runIDs, id)
		if m := workflowLedgerNodeStatuses(stateJSON); m != nil {
			ledgers[id] = m
		}
	}
	_ = rows.Err()
	if len(runIDs) == 0 {
		return out
	}

	nodePH := strings.TrimSuffix(strings.Repeat("?,", len(runIDs)), ",")
	nodeArgs := make([]any, 0, len(runIDs))
	for _, id := range runIDs {
		nodeArgs = append(nodeArgs, id)
	}
	nodeRows, err := store.ReadDB().Query(
		"SELECT id, run_id, node_id, node_name, status, agent_id, error, session_id FROM workflow_run_nodes WHERE run_id IN ("+nodePH+") AND status IN ('running','paused') ORDER BY started_at ASC, rowid ASC, iteration ASC, exec_seq ASC, node_id ASC",
		nodeArgs...,
	)
	if err != nil {
		return out
	}
	defer nodeRows.Close()
	byRunID := map[string]*model.WorkflowRunBrief{}
	for _, b := range out {
		byRunID[b.ID] = b
	}
	for nodeRows.Next() {
		var n model.WorkflowRunNodeBrief
		var runID string
		if err := nodeRows.Scan(&n.ID, &runID, &n.NodeID, &n.NodeName, &n.Status, &n.AgentID, &n.Error, &n.SessionID); err != nil {
			continue
		}
		b := byRunID[runID]
		if b == nil {
			continue
		}
		// 节点行是历史（同一步每次执行一行）：同一步被后续轮次跑成功后，早先那条
		// paused 的记录还留着。以账本 nodeStatuses 为准：账本说这一步现在是别的状态
		// 就丢弃这条历史行（老数据没账本时退回看行自己的状态）。注意不能只认
		// paused——账本说 running 的行才是「正在执行」的子行。
		if ledger := ledgers[runID]; ledger != nil {
			if st, has := ledger[n.NodeID]; has && st != n.Status {
				continue
			}
		}
		// 已取消的运行不显示「等你处理」：它停着但不再催你（能点「继续」接着跑）。
		if b.Status == "cancelled" {
			continue
		}
		b.Nodes = append(b.Nodes, n)
		if n.Status == "paused" {
			b.PausedCount++
		}
	}
	// Phase：running 且有节点停住等你处理 → waiting（「部分暂停 · 等你处理」）。
	for _, b := range out {
		if b.Status == "running" && b.PausedCount > 0 {
			b.Phase = "waiting"
		}
	}
	_ = nodeRows.Err()
	return out
}

// workflowLedgerNodeStatuses 解析运行账本 state_json 里的 nodeStatuses
// （节点 id → 状态）。解析不了 / 没有这个键返回 nil。
//
// 账本才是「每个节点现在什么状态」的权威：workflow_run_nodes 是历史记录，
// 同一步每次执行一行，早先那条 paused 的行不会因为后续轮次成功而改掉。
func workflowLedgerNodeStatuses(stateJSON string) map[string]string {
	if strings.TrimSpace(stateJSON) == "" {
		return nil
	}
	var state struct {
		NodeStatuses map[string]string `json:"nodeStatuses"`
	}
	if err := json.Unmarshal([]byte(stateJSON), &state); err != nil || state.NodeStatuses == nil {
		return nil
	}
	return state.NodeStatuses
}

// FilterSessionsByTag narrows an in-memory session slice to those carrying a
// tag of the given name visible in projectPath. Only used by the unpaginated
// path (limit <= 0); the paged path pushes the same predicate into SQL.
func FilterSessionsByTag(sessions []model.ChatSession, projectPath, tagName string) ([]model.ChatSession, error) {
	if len(sessions) == 0 {
		return sessions, nil
	}
	ids := make([]string, 0, len(sessions))
	for i := range sessions {
		ids = append(ids, sessions[i].ID)
	}
	m, err := GetTagsForSessions(ids)
	if err != nil {
		return nil, err
	}
	out := sessions[:0:0]
	for i := range sessions {
		for _, t := range m[sessions[i].ID] {
			if strings.EqualFold(t.Name, tagName) && (t.Scope == SessionTagScopeGlobal || t.ProjectPath == projectPath) {
				out = append(out, sessions[i])
				break
			}
		}
	}
	return out, nil
}

// ListProjectTagsInUse returns the tags actually carried by at least one active
// chat session in projectPath, most-used first, then by name.
//
// This is what the session-list filter bar shows: unlike ListSessionTags (the
// dialog's candidate list, which includes every global tag), a tag nobody in
// this project uses would be a filter that always yields an empty list.
//
// Grouping is by NAME (COLLATE NOCASE), not by definition id, and the count is
// the number of DISTINCT sessions carrying any visible definition of that name.
// That mirrors the filter's predicate exactly (`t.name = ? COLLATE NOCASE AND
// (t.scope='global' OR t.project_path=?)`), so the count on a chip always equals
// the number of sessions clicking it returns. Grouping by t.id instead would
// report one definition's count while the filter returned the union of both —
// a chip reading "2" that lists 3 sessions.
func ListProjectTagsInUse(projectPath string) ([]SessionTag, error) {
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return nil, idErr
	}
	rows, err := store.ReadDB().Query(`
		SELECT MIN(t.name) AS name,
		       MIN(CASE WHEN t.scope = 'global' THEN 0 ELSE 1 END) AS is_project,
		       COUNT(DISTINCT s.id) AS cnt
		FROM session_tags t
		JOIN session_tag_links l ON l.tag_id = t.id
		JOIN chat_sessions s ON s.id = l.session_id
		WHERE (t.scope = 'global' OR t.project_id = ?)
		  AND s.project_id = ? AND s.archived = 0 AND s.session_type IN (`+store.VisibleSessionTypeInClause+`)
		GROUP BY t.name COLLATE NOCASE
		ORDER BY cnt DESC, name COLLATE NOCASE`, projectID, projectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	tags := []SessionTag{}
	for rows.Next() {
		var t SessionTag
		var isProject int
		if err := rows.Scan(&t.Name, &isProject, &t.Count); err != nil {
			return nil, err
		}
		// One chip per name. When a global and a project definition share the
		// name, report the global scope — matching ListSessionTags, which
		// prefers the global definition (ORDER BY ... scope ASC).
		if isProject == 0 {
			t.Scope = SessionTagScopeGlobal
			t.ProjectPath = ""
		} else {
			t.Scope = SessionTagScopeProject
			t.ProjectPath = projectPath
		}
		tags = append(tags, t)
	}
	return tags, rows.Err()
}

// ListGlobalTagsInUse returns the tags actually carried by at least one active
// chat session in ANY project, most-used first, then by name. This is the
// global list's filter bar: a tag definition is visible to a session when it
// is global or belongs to that session's own project, so the count on a chip
// equals the number of sessions clicking it returns.
func ListGlobalTagsInUse() ([]SessionTag, error) {
	rows, err := store.ReadDB().Query(`
		SELECT MIN(t.name) AS name,
		       MIN(CASE WHEN t.scope = 'global' THEN 0 ELSE 1 END) AS is_project,
		       COUNT(DISTINCT s.id) AS cnt
		FROM session_tags t
		JOIN session_tag_links l ON l.tag_id = t.id
		JOIN chat_sessions s ON s.id = l.session_id
		WHERE (t.scope = 'global' OR t.project_id = s.project_id)
		  AND s.archived = 0 AND s.session_type IN (` + store.VisibleSessionTypeInClause + `)
		GROUP BY t.name COLLATE NOCASE
		ORDER BY cnt DESC, name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	tags := []SessionTag{}
	for rows.Next() {
		var t SessionTag
		var isProject int
		if err := rows.Scan(&t.Name, &isProject, &t.Count); err != nil {
			return nil, err
		}
		if isProject == 0 {
			t.Scope = SessionTagScopeGlobal
			t.ProjectPath = ""
		} else {
			t.Scope = SessionTagScopeProject
		}
		tags = append(tags, t)
	}
	return tags, rows.Err()
}

// UpdateLastRead sets the last_read_at timestamp for a session to now.
// Must run synchronously so that subsequent GetSessions queries (triggered by
// loadSessionsOnce after switchSession) see the updated last_read_at.
// Previously ran asynchronously (goroutine), which caused a race: the session
// list still showed unread messages after the user opened the session.
func UpdateLastRead(sessionID string) {
	// Set last_read_at to at least the newest finalized assistant message's
	// timestamp, but never below now. The unread query compares
	// COALESCE(h.completed_at, h.created_at) > s2.last_read_at with
	// second-precision SQLite DATETIME — if a message finalized in the same
	// second as the mark-read call, CURRENT_TIMESTAMP would still leave it
	// "unread". Anchoring last_read_at to the newest message timestamp makes the
	// comparison robust (last_read_at >= that timestamp ⇒ not unread). The
	// subquery MUST use the same COALESCE expression as the unread queries, or
	// the two sides disagree about which replies have been seen.
	//
	// MAX(CURRENT_TIMESTAMP, ...) is essential: on the cancel path the frontend
	// marks the session read when the "cancelled" session_update arrives, which
	// is emitted BEFORE the executor finalizes the interrupted reply
	// (streaming=1 → 0). At that instant the only finalized assistant row is the
	// PREVIOUS turn's, so a bare COALESCE would anchor last_read_at backwards to
	// that older timestamp — the interrupted reply then flips the session back
	// to unread as soon as it is finalized, even though the user is looking at
	// it. Taking the max with CURRENT_TIMESTAMP keeps the anchor monotonic.
	// Falls back to CURRENT_TIMESTAMP when no finalized assistant message exists.
	//
	// Note this anchors at most to "now": a reply still streaming when the read
	// happens is excluded (streaming = 0), so it will legitimately register as
	// unread once it lands. That is intended — the frontend re-marks the session
	// read on the completion event when the user is actually looking at it.
	//
	// awaiting_user_at is cleared in the SAME statement, and that is not a
	// style choice. The two writes must be atomic against markGroupUserTurn:
	// a group turn can finish while the user is opening the group, and if the
	// clear ran as a second statement, the order could be
	// "SET flag" → "SET flag = NULL", silently swallowing the turn's hand-back.
	// Nothing would re-raise it (the turn is over), so the badge would be lost
	// for good. One statement means a finishing turn either wins (flag set
	// after the read → badge lit) or loses (flag cleared after → the user was
	// reading at that instant), and both are correct.
	//
	// Clearing unconditionally is harmless for non-group rows, where the column
	// is always NULL.
	store.WriteExec(`
		UPDATE chat_sessions
		SET last_read_at = MAX(
			CURRENT_TIMESTAMP,
			COALESCE(
				(SELECT MAX(COALESCE(completed_at, created_at)) FROM chat_history
				 WHERE session_id = ? AND role = 'assistant' AND streaming = 0),
				CURRENT_TIMESTAMP
			)
		),
		awaiting_user_at = NULL
		WHERE id = ?`, sessionID, sessionID)
	// Broadcast a status change so connected clients (e.g. the Android floating
	// window) can refresh their unread counts. WS-only: no push notification and
	// no pending event — reading a session must not create a notification.
	EmitSessionEventWSOnly(sessionID, "read", false)
}

// SessionLookupOutcome classifies a project-path lookup so callers can tell a
// missing session from a failing database.
type SessionLookupOutcome int

const (
	SessionFound SessionLookupOutcome = iota
	SessionMissing
	SessionLookupError
)

// LookupSessionProjectPathActive resolves an active session's project path with
// the failure cause preserved: SessionMissing means the row does not exist (or
// is archived), SessionLookupError means the query itself failed.
//
// The distinction matters for ownership checks. The path is resolved through a
// LEFT JOIN on projects, and an unmappable path is backfilled to the 0 sentinel
// — which never has a projects row (the table is AUTOINCREMENT). Such an
// orphaned session therefore resolves to "" with SessionFound, while a missing
// session resolves to "" with SessionMissing. Comparing the path unconditionally
// rejects the orphan; callers use the outcome to keep reporting 404 for a
// session that does not exist and 500 for a broken database, instead of
// collapsing all three into "forbidden".
func LookupSessionProjectPathActive(sessionID string) (string, SessionLookupOutcome) {
	var projectPath string
	err := store.ReadDB().QueryRow(
		`SELECT COALESCE(p.path, '') FROM chat_sessions s
		   LEFT JOIN projects p ON p.id = s.project_id
		  WHERE s.id = ? AND s.archived = 0`, sessionID,
	).Scan(&projectPath)
	switch {
	case err == nil:
		return projectPath, SessionFound
	case errors.Is(err, sql.ErrNoRows):
		return "", SessionMissing
	default:
		return "", SessionLookupError
	}
}

// LookupSessionProjectPathAny is LookupSessionProjectPathActive WITHOUT the
// archived filter — for READ-ONLY endpoints that must describe an archived
// session (the read-only shell in the chat panel, tool/thinking details, the
// group roster of an archived group).
//
// A soft-deleted row (deleted_at set) is still SessionMissing: delete is not a
// reversible archive, and the retention purge owns those rows until they are
// gone. Writes must keep using LookupSessionProjectPathActive — an archived
// session takes no new messages or settings changes.
func LookupSessionProjectPathAny(sessionID string) (string, SessionLookupOutcome) {
	var projectPath string
	err := store.ReadDB().QueryRow(
		`SELECT COALESCE(p.path, '') FROM chat_sessions s
		   LEFT JOIN projects p ON p.id = s.project_id
		  WHERE s.id = ? AND s.deleted_at IS NULL`, sessionID,
	).Scan(&projectPath)
	switch {
	case err == nil:
		return projectPath, SessionFound
	case errors.Is(err, sql.ErrNoRows):
		return "", SessionMissing
	default:
		return "", SessionLookupError
	}
}

// GetLatestSessionID returns the ID and backend of the most recently updated chat session
// for a project. Returns sql.ErrNoRows if no sessions exist.
func GetLatestSessionID(projectPath string) (sessionID, backend string, err error) {
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return "", "", idErr
	}
	err = store.ReadDB().QueryRow(
		`SELECT id, backend FROM chat_sessions
		 WHERE project_id = ? AND archived = 0 AND session_type IN (`+store.VisibleSessionTypeInClause+`)
		 ORDER BY updated_at DESC, id DESC LIMIT 1`,
		projectID,
	).Scan(&sessionID, &backend)
	return
}

// GetSessionModel returns the model ID of a session, or empty string if not found or archived.
func GetSessionModel(sessionID string) string {
	return sessionModelQuery(sessionID, false)
}

// GetSessionModelAny is GetSessionModel WITHOUT the archived filter — for the
// read-only chat shell, which describes an archived conversation's chips.
func GetSessionModelAny(sessionID string) string {
	return sessionModelQuery(sessionID, true)
}

func sessionModelQuery(sessionID string, includeArchived bool) string {
	var modelID string
	q := "SELECT model FROM chat_sessions WHERE id = ?"
	if !includeArchived {
		q += " AND archived = 0"
	}
	err := store.ReadDB().QueryRow(q, sessionID).Scan(&modelID)
	if err != nil {
		return ""
	}
	return modelID
}

// UpdateSessionModel updates the model field for a session.
// Called when the user selects a different model so that subsequent loads
// restore the user's choice instead of the agent default.
func UpdateSessionModel(sessionID, modelID string) error {
	_, err := store.WriteExec("UPDATE chat_sessions SET model = ? WHERE id = ?", modelID, sessionID)
	return err
}

// GetSessionAutoApprove returns whether auto-approve mode is enabled for a session.
func GetSessionAutoApprove(sessionID string) bool {
	var val int
	err := store.ReadDB().QueryRow("SELECT auto_approve FROM chat_sessions WHERE id = ? AND archived = 0", sessionID).Scan(&val)
	if err != nil {
		return false
	}
	return val == 1
}

// UpdateSessionAutoApprove updates the auto_approve flag for a session.
func UpdateSessionAutoApprove(sessionID string, enabled bool) error {
	val := 0
	if enabled {
		val = 1
	}
	_, err := store.WriteExec("UPDATE chat_sessions SET auto_approve = ? WHERE id = ?", val, sessionID)
	return err
}

// SaveMetadata persists message metadata to the chat_metadata table.
// This enables SQL-based analytical queries (token usage, cost, model stats)
// while the same metadata remains embedded in chat_history.content JSON for
// backward compatibility with the frontend.
//
// chat_metadata is a standalone usage ledger: it carries no foreign key to
// chat_history so a row survives the message/session being deleted. The
// project/backend/agent attribution is denormalized here at write time so the
// stats query never has to join back to a possibly-deleted session.
//
// Three normalizations happen here so the ledger is SUM-able as-is:
//
//   - CUMULATIVE COST → per-turn delta. ACP's usage_update.cost is defined as
//     the session's running total, so writing it verbatim made SUM(cost_usd)
//     count the running total once per message (measured 2.8× on Claude).
//     The raw total is kept in cost_session_total so the NEXT turn (even after
//     a server restart) can diff against it.
//   - total_tokens ≥ input+output. Parsers that omit the upstream total (or
//     report an older snapshot) used to leave 0 here, which the stats panel
//     then rendered as "no usage" while still counting the row in the totals.
//   - created_at comes from the message's own completion time, NOT
//     CURRENT_TIMESTAMP. INSERT OR REPLACE used to re-stamp every re-save, so
//     a metadata refresh moved a month-old message into today's window.
func SaveMetadata(messageID int64, meta *ai.Metadata) error {
	if messageID <= 0 || meta == nil {
		return nil
	}
	isError := 0
	if meta.IsError {
		isError = 1
	}
	// usageByCategory is a map — persist as a JSON string column.
	var categoryJSON string
	if len(meta.UsageByCategory) > 0 {
		if b, err := json.Marshal(meta.UsageByCategory); err == nil {
			categoryJSON = string(b)
		}
	}
	attr, err := resolveLedgerAttribution(messageID)
	if err != nil {
		return err
	}
	// Model: a request that never reported a model name (Claude/Codex often
	// leave _meta.model empty) still knows which model actually responded.
	// Without this fallback those rows collapse into the "(empty)" bucket in
	// the model dimension — 27% of Claude's tokens in a production DB.
	modelName := meta.Model
	if modelName == "" {
		modelName = meta.ResponseModelID
	}
	// total_tokens invariant: SUM over the ledger must never under-count a row
	// that clearly consumed tokens.
	totalTokens := meta.TotalTokens
	if totalTokens < meta.InputTokens+meta.OutputTokens {
		totalTokens = meta.InputTokens + meta.OutputTokens
	}
	costUSD, costTotal, costCumulative := normalizeLedgerCost(attr.sessionID, messageID, meta)
	_, err = store.WriteExec(
		`
		INSERT OR REPLACE INTO chat_metadata
			(message_id, mode, thinking_effort, model, input_tokens, output_tokens,
			 duration_ms, wall_ms, cost_usd, stop_reason, is_error, error_message,
			 cached_read_tokens, cached_write_tokens, thought_tokens, total_tokens,
			 cache_creation_tokens, cache_hit_tokens, cache_miss_tokens, credit,
			 usage_by_category, session_id,
			 request_id, trace_id, agent_message_id, message_request_id, request_model_name,
			 response_model_id, finish_reason, outcome, agent_phase,
			 project_id, backend, agent_id, clawbench_session_id,
			 cost_session_total, cost_cumulative, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
		        COALESCE(NULLIF(?, ''), CURRENT_TIMESTAMP))`,
		messageID, meta.Mode, meta.ThinkingEffort, modelName,
		meta.InputTokens, meta.OutputTokens, meta.DurationMs, meta.WallMs,
		costUSD, meta.StopReason, isError, meta.ErrorMessage,
		meta.CachedReadTokens, meta.CachedWriteTokens, meta.ThoughtTokens, totalTokens,
		meta.CacheCreationTokens, meta.CacheHitTokens, meta.CacheMissTokens, meta.Credit,
		categoryJSON, meta.SessionID,
		meta.RequestID, meta.TraceID, meta.MessageID, meta.MessageRequestID, meta.RequestModelName,
		meta.ResponseModelID, meta.FinishReason, meta.Outcome, meta.AgentPhase,
		attr.projectID, attr.backend, attr.agentID, attr.sessionID,
		costTotal, costCumulative, attr.occurredAt,
	)
	return err
}

// ledgerAttribution is the denormalized attribution resolved from the message's
// own chat_history row at ledger-write time.
type ledgerAttribution struct {
	projectID int64
	backend   string
	agentID   string
	sessionID string
	// occurredAt is the message's completion time (falling back to its creation
	// time), used as the ledger's created_at so the stats window reflects when
	// the usage actually happened.
	occurredAt string
}

// resolveLedgerAttribution reads the attribution columns for messageID.
//
// A missing chat_history row (ErrNoRows) is benign — the message was already
// deleted — and leaves the columns empty. Any other error is propagated rather
// than swallowed: writing a row with project_id = 0 would make it permanently
// invisible to every project-scoped stats query, i.e. silent under-counting.
//
// The AGENT is resolved from chat_history.agent_id first. For a group-chat
// member turn that column holds the member's session ROW id (see
// AddChatMessageWithAgent), while chat_history.session_id holds the GROUP id
// whose agent_id is the HOST. Reading the session's agent therefore credited
// every member's consumption to the host — 25% of the tokens in a production
// DB. Member rows are resolved one hop further to their real agent; an
// unresolvable (deleted) member falls back to the session agent rather than
// leaving a dangling row id that matches no agent at all.
func resolveLedgerAttribution(messageID int64) (ledgerAttribution, error) {
	var (
		attr       ledgerAttribution
		historyAgt string
		sessionAgt string
	)
	err := store.ReadDB().QueryRow(
		`SELECT h.project_id, h.backend, h.session_id, COALESCE(s.agent_id, ''), COALESCE(h.agent_id, ''),
		        COALESCE(NULLIF(h.completed_at, ''), h.created_at)
		 FROM chat_history h
		 LEFT JOIN chat_sessions s ON s.id = h.session_id
		 WHERE h.id = ?`, messageID,
	).Scan(&attr.projectID, &attr.backend, &attr.sessionID, &sessionAgt, &historyAgt, &attr.occurredAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ledgerAttribution{}, nil
		}
		return ledgerAttribution{}, fmt.Errorf("resolve metadata attribution for message %d: %w", messageID, err)
	}
	attr.agentID = sessionAgt
	if historyAgt == "" {
		return attr, nil
	}
	// chat_history.agent_id is a member session row id for group turns and
	// empty for single-agent turns, so a non-empty value always needs the
	// extra hop.
	var memberAgent string
	if err := store.ReadDB().QueryRow(
		"SELECT COALESCE(agent_id, '') FROM chat_sessions WHERE id = ?", historyAgt,
	).Scan(&memberAgent); err == nil && memberAgent != "" {
		attr.agentID = memberAgent
	}
	return attr, nil
}

// normalizeLedgerCost converts a reported cost into the per-turn delta the
// ledger stores, and reports the raw session total plus whether the source was
// cumulative.
//
// ACP's usage_update.cost is "Total cumulative cost for session" (acp-go-sdk
// types_gen.go), so a verbatim write makes SUM(cost_usd) count the running
// total once per message. CLI backends (pi, claude --output-format stream-json)
// report a per-turn cost and are stored as-is.
//
// The previous session total comes from the ledger itself, not from the
// connection's in-memory cache, so the diff stays correct across a server
// restart or an ACP reconnect.
//
// The baseline is partitioned by the AGENT CONNECTION, not by the timeline
// session. In a group chat every member has its own ACP connection and therefore
// its own cost counter, while all their messages land on one group timeline —
// partitioning by timeline would diff member A's total against member B's,
// producing nonsense deltas (and occasionally billing an entire session again
// when the counters happen to decrease). ai.Metadata.SessionID is the external
// ACP session id, which identifies exactly one connection.
func normalizeLedgerCost(sessionID string, messageID int64, meta *ai.Metadata) (cost, sessionTotal float64, cumulative int) {
	if !meta.CostCumulative {
		return meta.CostUSD, 0, 0
	}
	reported := meta.CostSessionTotal
	if reported <= 0 {
		reported = meta.CostUSD
	}
	var prev float64
	// Prefer the agent connection id; fall back to the ClawBench session when
	// the agent never reported one.
	partition := meta.SessionID
	if partition == "" {
		partition = sessionID
	}
	if partition != "" {
		// The baseline is the PREVIOUS turn's reported total, not the session
		// maximum: an agent can restart its counter mid-session (a model switch
		// does — measured drops from 0.47 to 0.21 coincide with
		// claude-sonnet-4-6 → MiniMax), and a MAX baseline would then make
		// every later turn diff against a value that can never be reached
		// again, re-counting its whole amount.
		//
		// Only rows that actually recorded a cumulative value qualify: ACP
		// interleaves cost-less turns (a naked usage_update leaves cost 0), and
		// diffing against one of those would bill the whole running total
		// again. The next informative turn's cumulative value already includes
		// whatever those skipped turns consumed, so diffing against the last
		// RECORDED total captures it exactly once.
		//
		// COALESCE keeps the fallback usable: rows written before the agent
		// connection id was recorded carry an empty session_id, and matching
		// those against the partition above would lose the baseline entirely.
		err := store.ReadDB().QueryRow(
			`SELECT COALESCE(cost_session_total, 0) FROM chat_metadata
			 WHERE COALESCE(NULLIF(session_id, ''), clawbench_session_id) = ?
			   AND message_id <> ? AND cost_cumulative = 1
			 ORDER BY message_id DESC LIMIT 1`,
			partition, messageID,
		).Scan(&prev)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("save metadata: read previous session cost failed",
				slog.String("session", partition), slog.String("err", err.Error()))
			prev = 0
		}
	}
	delta := reported - prev
	if delta < 0 {
		// The agent restarted its counter (new session/epoch): the whole
		// reported amount belongs to this turn.
		delta = reported
	}
	return delta, reported, 1
}

// GetLatestUserModel returns the most recent model the user explicitly chose
// for the given agent+project. Returns "" if no user preference exists
// (caller should fall back to agent defaults).
// Used by tasks to respect the user's global model preference.
//
// Only interactive chat rows count (session_type='chat'). A GROUP row must NOT
// win this lookup: its agent_id is its HOST, and the HTTP handler persists the
// request's modelId onto the group row BEFORE the group branch
// (handler/chat.go UpdateSessionModel), so a group send with an explicit model
// would otherwise masquerade as the host agent's latest user preference and
// silently change the default model a task uses. group_member rows are hidden
// and carry no model; scheduled rows never get a user-chosen model either, so
// restricting to 'chat' loses no real preference.
func GetLatestUserModel(agentID, projectPath string) string {
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return ""
	}
	var modelID string
	err := store.ReadDB().QueryRow(
		"SELECT model FROM chat_sessions WHERE agent_id = ? AND project_id = ? AND archived = 0 AND model != '' AND session_type = ? ORDER BY updated_at DESC LIMIT 1",
		agentID, projectID, store.SessionTypeChat,
	).Scan(&modelID)
	if err != nil {
		return ""
	}
	return modelID
}

// agentSource 的合法取值：default（自动分配的智能体）/ user（用户手动选的）。
const (
	AgentSourceDefault = "default"
	AgentSourceUser    = "user"
)

// CreateSession creates a new chat session and returns its ID.
// agentSource tracks how the agent was chosen: "default" (auto-assigned) or "user" (manually selected).
// sessionType is "chat" or "scheduled"; empty string defaults to "chat".
//
// The title is treated as a placeholder that the first user message may
// replace (auto-titling). Callers that pass a deliberately chosen title
// (task name, fork title, user-supplied name) should use
// CreateSessionWithLockedTitle instead so it is not overwritten.
//
// When the agent is configured with AutoApprove=true, the session's
// chat_sessions.auto_approve flag is initialized to 1 at creation time, so the
// choice survives a frontend reload instead of living only in in-memory UI
// state. This is a creation-time snapshot: toggling the agent default later
// does not rewrite existing sessions.
func CreateSession(projectPath, backend, title, agentID, modelName, agentSource, sessionType string) (string, error) {
	return createSession(projectPath, backend, title, agentID, modelName, agentSource, sessionType, false)
}

// CreateSessionWithLockedTitle creates a session whose title was deliberately
// chosen by the caller (e.g. a task name, a fork/continue title, or a
// user-supplied name at creation). It marks chat_sessions.title_source='custom'
// so the first-message auto-title does not overwrite it.
func CreateSessionWithLockedTitle(projectPath, backend, title, agentID, modelName, agentSource, sessionType string) (string, error) {
	return createSession(projectPath, backend, title, agentID, modelName, agentSource, sessionType, true)
}

func createSession(projectPath, backend, title, agentID, modelName, agentSource, sessionType string, lockTitle bool) (string, error) {
	if sessionType == "" {
		sessionType = "chat"
	}
	sessionID := generateSessionID()
	if sessionID == "" {
		return "", fmt.Errorf("failed to generate unique session ID after 10 attempts")
	}
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return "", idErr
	}
	// sort_order is left at its default 0: a new session ties the current top
	// row and wins on the updated_at DESC tiebreak (it was just created, so it
	// is the most recently active row), landing at the top of the manual order
	// (#492) without disturbing the rows the user dragged.
	_, err := store.WriteExec(
		"INSERT INTO chat_sessions (id, project_id, backend, title, agent_id, agent_source, model, session_type, external_session_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		sessionID, projectID, backend, title, agentID, agentSource, modelName, sessionType, "",
	)
	if err != nil {
		return "", err
	}
	if lockTitle {
		markSessionTitleRenamed(sessionID)
	} else {
		markSessionTitlePlaceholder(sessionID)
	}
	applyAgentAutoApproveDefault(sessionID, agentID)
	slog.Info("session created",
		slog.String("session", sessionID),
		slog.String("backend", backend),
		slog.String("agent", agentID),
		slog.String("type", sessionType),
		slog.String("source", agentSource))
	return sessionID, nil
}

// markSessionTitleRenamed sets chat_sessions.title_source='custom' so the
// first-message auto-title does not overwrite a deliberately chosen title.
// Implemented as a guarded UPDATE (not part of the INSERT) so session creation
// does not depend on the column being present in minimal schemas; failure is
// non-fatal.
func markSessionTitleRenamed(sessionID string) {
	if _, err := store.WriteExec("UPDATE chat_sessions SET title_source = ? WHERE id = ?", TitleSourceCustom, sessionID); err != nil {
		slog.Warn("failed to mark session title as custom",
			slog.String("session", sessionID),
			slog.String("err", err.Error()))
	}
}

// markSessionTitlePlaceholder sets chat_sessions.title_source='placeholder' for
// a session created with an auto placeholder title, so the first user message
// may replace it. Guarded UPDATE like markSessionTitleRenamed; failure is
// non-fatal (an empty/unknown source also ranks as placeholder).
func markSessionTitlePlaceholder(sessionID string) {
	if _, err := store.WriteExec("UPDATE chat_sessions SET title_source = ? WHERE id = ?", TitleSourcePlaceholder, sessionID); err != nil {
		slog.Warn("failed to mark session title as placeholder",
			slog.String("session", sessionID),
			slog.String("err", err.Error()))
	}
}

// applyAgentAutoApproveDefault initializes a freshly created session's
// chat_sessions.auto_approve from the agent's configured default. Called by
// every session-creation path (new session, fork, continue-from-execution) so
// the agent-level "auto-approve new sessions" preference is persisted
// consistently instead of living only in frontend display state.
//
// Implemented as a guarded UPDATE rather than part of the INSERT so session
// creation does not depend on the auto_approve column being present in minimal
// schemas. Failure is non-fatal: the session exists, only the flag is missing.
func applyAgentAutoApproveDefault(sessionID, agentID string) {
	agent := model.GetAgent(agentID)
	if agent == nil || !agent.AutoApprove {
		return
	}
	if _, err := store.WriteExec("UPDATE chat_sessions SET auto_approve = 1 WHERE id = ?", sessionID); err != nil {
		slog.Warn("failed to initialize session auto-approve from agent default",
			slog.String("session", sessionID),
			slog.String("agent", agentID),
			slog.String("err", err.Error()))
	}
}

// UpdateSessionSourceID sets the source_session_id for a chat session.
// Used by acp-load to track the ACP session origin (format: "acp:{acpSessionId}").
func UpdateSessionSourceID(sessionID, sourceSessionID string) error {
	_, err := store.WriteExec("UPDATE chat_sessions SET source_session_id = ? WHERE id = ?", sourceSessionID, sessionID)
	return err
}

// SetSessionTitleLocked updates the title of a chat session and marks its
// source as deliberately chosen (title_source='custom') so the first-message
// auto-title will not overwrite it. Used by the manual rename endpoint and by
// ACP session import, where the title is derived from the CLI's own transcript.
func SetSessionTitleLocked(sessionID, title string) error {
	_, err := store.WriteExec("UPDATE chat_sessions SET title = ?, title_source = ? WHERE id = ?", title, TitleSourceCustom, sessionID)
	return err
}

// UpdateSessionPinned sets the pinned marker for a session.
//
// Pinning is now purely a visual marker (a corner wedge): since #492 the list
// order is the user's manual drag order (sort_order), so pinning no longer
// moves a row. It is still persisted separately so the marker survives a
// reload and a drag reorder does not clear it.
//
// Deliberately does NOT touch updated_at: pinning is a UI preference, not
// session activity. updated_at drives the relative-time label in the session
// list and GetLatestSessionID's "most recent session" pick, so bumping it would
// make an old pinned session read as "just now" and hijack the default session.
func UpdateSessionPinned(sessionID string, pinned bool) error {
	_, err := store.WriteExec("UPDATE chat_sessions SET pinned = ? WHERE id = ?", pinned, sessionID)
	return err
}

// ReorderSessions persists a manual drag order for one project's chat sessions.
// ids is the visible order the user just dropped; the i-th id becomes
// sort_order i (0 = top of the NON-pinned block).
//
// Pinned sessions are excluded from the reorder: they are a fixed block at the
// top (pinned DESC leads the ORDER BY), so their sort_order is irrelevant to
// their position and rewriting it would only lose the order they had before
// being pinned. Any pinned id posted by the client is ignored, which also makes
// the endpoint safe against a client that has not yet adopted the pinned-block
// rule.
//
// Scoped to projectPath, session_type='chat' and archived=0 so a stale or
// malicious id cannot renumber a session in another project, a scheduled task,
// or an archived row. The archived filter is what keeps this cheap: the list
// only ever shows non-archived rows, but a project accumulates far more
// archived ones (measured: 3 visible vs 1990 archived), and renumbering those
// would rewrite ~2000 rows per drag for no visible effect. Ids that do not
// match are silently ignored (a row archived between load and drop simply
// disappears from the list).
//
// Non-pinned, non-archived sessions NOT in ids are renumbered to len(ids),
// len(ids)+1, ... in their previous relative order. The client posts every row
// it displays, so this set is normally empty — it is a safety net for a row
// created between the client's load and the drop, keeping it below the dragged
// block instead of letting it interleave (a fresh session defaults to
// sort_order 0 and would otherwise sort above the whole dragged prefix).
//
// Deliberately does NOT touch updated_at — see UpdateSessionPinned for why a UI
// preference must not hijack the "most recent session" pick.
func ReorderSessions(projectPath string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return idErr
	}
	// One statement, so a crash cannot leave the project half-renumbered. The
	// `posted` CTE carries the target order; `rest` numbers the remaining
	// visible rows by their current order, starting at len(ids). Both the CTE
	// and the UPDATE carry the same (pinned, archived) filter as the read query,
	// so only rows the user can actually see are touched.
	var posted strings.Builder
	args := make([]any, 0, len(ids)*2+4)
	for i, id := range ids {
		if i > 0 {
			posted.WriteString(",")
		}
		posted.WriteString("(?,?)")
		args = append(args, id, i)
	}
	args = append(args, projectID, len(ids), projectID)

	query := `WITH posted(id, ord) AS (VALUES ` + posted.String() + `),
		rest AS (
			SELECT s.id AS rid, ROW_NUMBER() OVER (ORDER BY s.sort_order ASC, ` + sessionOrderColumn() + ` DESC, s.id DESC) - 1 AS rn
			FROM chat_sessions s
			WHERE s.project_id = ? AND s.session_type IN (` + store.VisibleSessionTypeInClause + `) AND s.pinned = 0 AND s.archived = 0
			  AND s.id NOT IN (SELECT id FROM posted)
		)
		UPDATE chat_sessions SET sort_order = COALESCE(
			(SELECT ord FROM posted WHERE posted.id = chat_sessions.id),
			(SELECT ? + rn FROM rest WHERE rest.rid = chat_sessions.id)
		)
		WHERE project_id = ? AND session_type IN (` + store.VisibleSessionTypeInClause + `) AND pinned = 0 AND archived = 0`

	_, err := store.WriteExec(query, args...)
	return err
}

// ArchiveSession archives a chat session.
// Sets archived=1 on the session record and updates updated_at so it serves as the archive timestamp.
// Messages in chat_history are NOT archived — session-level archiving is sufficient
// since all message queries are scoped to sessions, and archived sessions are excluded.
// Data remains for RAG search but is hidden from UI, and is kept forever.
func ArchiveSession(projectPath, backend, sessionID string) error {
	// Archive the session record, update timestamp to mark archive time.
	// backend param kept for API compatibility but not used in WHERE —
	// session ID (UUID) is already unique; filtering by backend could cause
	// silent no-op when the client sends a wrong/empty backend value.
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return idErr
	}
	// deleted_at = NULL: archive and delete share the archived flag, so an
	// archive must explicitly clear a stale deletion marker (e.g. a session
	// deleted and then restored by an older build).
	_, err := store.WriteExec("UPDATE chat_sessions SET archived = 1, deleted_at = NULL, updated_at = CURRENT_TIMESTAMP WHERE project_id = ? AND id = ?", projectID, sessionID)
	if err != nil {
		return err
	}
	// An archived conversation cannot accept new messages, so its waiting timed
	// messages are cancelled now rather than discovered at delivery time — the
	// user is told immediately, and un-archiving does not resurrect them.
	if cancelErr := CancelPendingScheduledMessages(sessionID, ScheduledReasonSessionArchived); cancelErr != nil {
		slog.Warn("archive: failed to cancel scheduled messages",
			slog.String("session", sessionID), slog.String("error", cancelErr.Error()))
	}
	if WorkflowRunCancelHook != nil {
		WorkflowRunCancelHook(sessionID)
	}
	agentcore.ForgetDeferredSession(sessionID)
	return nil
}

// ErrSessionNotDeleted reports that DeleteSession matched no row: the session
// does not exist, belongs to another project, or was already deleted. Callers
// use it to keep delete idempotent while skipping side effects (RAG purge,
// teardown, broadcast) that only make sense for the first successful delete.
var ErrSessionNotDeleted = errors.New("session not found or already deleted")

// DeleteSession soft-deletes a chat session: it disappears from the session
// list, from search, and cannot be resumed, but the rows stay in the database
// until the cleanup worker physically removes them after the retention period.
//
// It reuses the archived flag (so every "visible session" query hides the row
// without a second predicate) and records the deletion time in deleted_at,
// which is what the cleanup worker ages out. Archive is the same flag with
// deleted_at NULL and is kept forever.
//
// Returns ErrSessionNotDeleted when the UPDATE affects zero rows (already
// deleted, nonexistent, or in another project) so callers can stop before
// repeating side effects.
func DeleteSession(projectPath, sessionID string) error {
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return idErr
	}
	tx, err := store.WriteBegin()
	if err != nil {
		return err
	}
	// writeMu is held from WriteBegin until the explicit WriteUnlock below:
	// the WorkflowRunCancelHook takes the same global write lock (it cancels
	// the run via store.WriteExec), and writeMu is a non-reentrant Mutex — a
	// hook called while still holding it wedges every writer in the process
	// (no CPU, no error: messages stop getting replies).
	unlocked := false
	defer func() {
		_ = tx.Rollback() // no-op after Commit
		if !unlocked {
			store.WriteUnlock()
		}
	}()

	res, err := tx.Exec(
		"UPDATE chat_sessions SET archived = 1, deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE project_id = ? AND id = ? AND deleted_at IS NULL",
		projectID, sessionID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrSessionNotDeleted
	}
	// A task bound to this conversation ("in-chat" mode) must not keep pointing
	// at a deleted session for the whole retention window — clear it now so the
	// next run falls back to standalone execution.
	_, _ = tx.Exec("UPDATE scheduled_tasks SET target_session_id = '' WHERE target_session_id = ?", sessionID)
	// The share link is a frozen copy of the messages being deleted; leaving it
	// readable for the retention window would defeat the deletion.
	_, _ = tx.Exec("DELETE FROM session_shares WHERE session_id = ?", sessionID)
	// Tag links have no FK to chat_sessions, and the tag's session count counts
	// links regardless of visibility — drop them now instead of inflating the
	// count until the purge.
	_, _ = tx.Exec("DELETE FROM session_tag_links WHERE session_id = ?", sessionID)
	// Undelivered queued messages belong to this conversation; the drain loop
	// only ever runs for visible sessions, so they would linger forever.
	_, _ = tx.Exec("DELETE FROM queued_messages WHERE session_id = ?", sessionID)
	// /btw side questions and a group's undelivered private notes are part of
	// the conversation too; HardDeleteSession clears them immediately and the
	// delete path must not leave them until the retention purge.
	_, _ = tx.Exec("DELETE FROM btw_questions WHERE session_id = ?", sessionID)
	_, _ = tx.Exec("DELETE FROM group_pending_bcc WHERE group_id = ?", sessionID)
	// A deleted conversation cannot accept new messages either; cancel its
	// waiting timed messages in the same transaction (calling the helper here
	// would re-lock the write mutex and deadlock).
	_, _ = tx.Exec(
		`UPDATE scheduled_messages SET status = ?, error = ?
		  WHERE session_id = ? AND status = ?`,
		ScheduledStatusCancelled, ScheduledReasonSessionDeleted, sessionID, ScheduledStatusPending,
	)
	if err := tx.Commit(); err != nil {
		return err
	}
	// Release the global writeMu BEFORE the workflow hook: it cancels the run
	// through store.WriteExec, which locks writeMu again — non-reentrant, so
	// calling it while still holding the lock deadlocks the whole process.
	store.WriteUnlock()
	unlocked = true
	if WorkflowRunCancelHook != nil {
		WorkflowRunCancelHook(sessionID)
	}
	agentcore.ForgetDeferredSession(sessionID)
	return nil
}

// GetSessionCount returns the number of chat sessions for a given project.
// Only counts sessions with session_type='chat' (excludes scheduled sessions).
func GetSessionCount(projectPath string) (int, error) {
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return 0, idErr
	}
	var count int
	err := store.ReadDB().QueryRow("SELECT COUNT(*) FROM chat_sessions WHERE project_id = ? AND archived = 0 AND session_type IN ("+store.VisibleSessionTypeInClause+")", projectID).Scan(&count)
	return count, err
}

// GetHiddenEmptySessionCount returns how many visible sessions of a project are
// empty (message-less) — i.e. how many the "隐藏空会话" switch is dropping from
// the list. Same scope and filters as GetSessions (visible types, non-archived,
// optional tag), so the count matches exactly what the list omits.
func GetHiddenEmptySessionCount(projectPath, tagName string) (int, error) {
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return 0, idErr
	}
	query := "SELECT COUNT(*) FROM chat_sessions s WHERE s.project_id = ? AND s.archived = 0 AND s.session_type IN (" + store.VisibleSessionTypeInClause + ") AND " + sessionEmptyExpr
	args := []interface{}{projectID}
	if tagName != "" {
		query += ` AND EXISTS (
			SELECT 1 FROM session_tag_links l
			JOIN session_tags t ON t.id = l.tag_id
			WHERE l.session_id = s.id
			  AND t.name = ? COLLATE NOCASE
			  AND (t.scope = 'global' OR t.project_id = ?))`
		args = append(args, tagName, projectID)
	}
	var count int
	err := store.ReadDB().QueryRow(query, args...).Scan(&count)
	return count, err
}

// GetGlobalHiddenEmptySessionCount is GetHiddenEmptySessionCount across every
// project (the global session list's hidden count).
func GetGlobalHiddenEmptySessionCount(tagName string) (int, error) {
	query := "SELECT COUNT(*) FROM chat_sessions s WHERE s.archived = 0 AND s.session_type IN (" + store.VisibleSessionTypeInClause + ") AND " + sessionEmptyExpr
	args := []interface{}{}
	if tagName != "" {
		query += globalTagFilterSQL
		args = append(args, tagName)
	}
	var count int
	err := store.ReadDB().QueryRow(query, args...).Scan(&count)
	return count, err
}

// NextSessionNumber returns the auto-title number for a new unnamed session.
//
// The number is max(existing numbered unnamed-session titles) + 1, so the
// unnamed sessions in a project are numbered 1, 2, 3, ... based on the largest
// number currently in use. Explicitly-named sessions never affect it, and a
// number that still exists is never reused; once no numbered unnamed session
// remains the count resets to 1.
//
// baseTitle is the localized base auto-title (e.g. "新会话"). A session whose
// title matches "baseTitle N" is treated as unnamed with number N.
func NextSessionNumber(projectPath, baseTitle string) (int, error) {
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return 0, idErr
	}
	prefix := baseTitle + " "
	rows, err := store.ReadDB().Query(
		`SELECT title FROM chat_sessions
		 WHERE project_id = ? AND archived = 0 AND session_type = 'chat'`,
		projectID,
	)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	maxN := 0
	for rows.Next() {
		var title string
		if err := rows.Scan(&title); err != nil {
			return 0, err
		}
		if !strings.HasPrefix(title, prefix) {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(title, prefix))
		if err != nil {
			continue
		}
		if n > maxN {
			maxN = n
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	return maxN + 1, nil
}

// FirstMessage is the earliest message of a session, used to lazily populate
// the browse-mode detail preview without loading the whole session.
type FirstMessage struct {
	MessageID int64
	Role      string
	Content   string
	// AgentID is the group-chat speaker (member row id) of this message, or ""
	// for a single-agent message. The detail preview maps it to a display name.
	AgentID   string
	CreatedAt time.Time
}

// GetSessionFirstMessage returns the earliest message of a session (by
// created_at then id), including archived sessions. Content is returned as
// plain text. Returns a zero FirstMessage (nil error) when the session has no
// messages.
func GetSessionFirstMessage(sessionID string) (*FirstMessage, error) {
	var msg FirstMessage
	var content string
	err := store.ReadDB().QueryRow(
		`SELECT id, role, content, COALESCE(agent_id, ''), created_at FROM chat_history
		 WHERE session_id = ? ORDER BY created_at ASC, id ASC LIMIT 1`,
		sessionID,
	).Scan(&msg.MessageID, &msg.Role, &content, &msg.AgentID, &msg.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	msg.Content = ExtractPlainText(content)
	return &msg, nil
}

// ContextState holds persisted session context info (mode, thinking effort, usage)
// for restoring display after server restart. Stored as JSON in chat_sessions.context_state.
type ContextState struct {
	Mode           *ModeStatePersist      `json:"mode,omitempty"`
	ThinkingEffort *ThinkingEffortPersist `json:"thinkingEffort,omitempty"`
	// ConfigOptions holds the user's picks among the agent's own generic config
	// options (issue #746), keyed by the wire config id the agent advertised.
	// Persisted so the choice survives a restart, a model switch and the
	// connection being absent or busy — the value is re-applied at the start of
	// the next turn.
	ConfigOptions *ConfigOptionsPersist `json:"configOptions,omitempty"`
	Usage         *UsageStatePersist    `json:"usage,omitempty"`
	// TokenRate is the model's output speed on the session's MOST RECENT turn.
	// Kept outside Usage because it is turn-scoped, not a context-window fact:
	// merging it into the usage snapshot would make a reconnecting client read
	// an old turn's speed as part of the current window.
	TokenRate *TokenRateStat `json:"tokenRate,omitempty"`
}

// ConfigOptionsPersist is the DB-persisted form of the user's picks among the
// agent's generic config options.
type ConfigOptionsPersist struct {
	Values map[string]string `json:"values"`
}

// TokenRateStat is the measured output speed of one turn.
//
// GenMs is shipped alongside the rate so the UI can explain what the number
// was measured over ("latest reply actually generated for 4.2s"). Both fields
// come from the executor's generation-span accounting; nothing here is
// estimated from wall time.
type TokenRateStat struct {
	TokensPerSecond float64 `json:"tokensPerSecond"`
	GenMs           int     `json:"genMs,omitempty"`
}

// ModeStatePersist is the DB-persisted form of ai.ModeState.
type ModeStatePersist struct {
	CurrentModeID  string    `json:"currentModeId"`
	AvailableModes []ModeDef `json:"availableModes,omitempty"`
}

// ModeDef is a lightweight mode descriptor for DB persistence.
type ModeDef struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	// Level is the shared permission level (model.ModeLevelReadOnly …) or empty
	// for a mode off the scale. Copied verbatim on the way IN and out of
	// context_state: dropping it here is what made a session with a persisted
	// mode list lose the shared name and fall back to the agent's own label.
	Level string `json:"level,omitempty"`
}

// ThinkingEffortPersist is the DB-persisted form of ai.ThinkingEffortState.
type ThinkingEffortPersist struct {
	CurrentID       string              `json:"currentId"`
	AvailableLevels []ThinkingEffortDef `json:"availableLevels,omitempty"`
	// UserPicked marks CurrentID as a value the USER chose rather than the one
	// the agent reported for itself (issue #552).
	//
	// This distinction is the whole point: ACP agents re-report their own
	// per-model default (OpenCode says "low" for most models) on every model
	// switch. Treating that as a user choice pinned every new session to low,
	// and re-sending it at prompt time made it stick. Only an explicit pick
	// may be replayed into the agent; an agent-reported value is display-only.
	UserPicked bool `json:"userPicked,omitempty"`
	// ModelID is the model the pick was made under. A pick belongs to that
	// model: after switching models it must not be replayed, or the session
	// would silently carry model A's effort onto model B (which may not even
	// offer it — OpenCode rejects the RPC with -32602 in that case).
	ModelID string `json:"modelId,omitempty"`
}

// ThinkingEffortDef is a lightweight thinking effort descriptor for DB persistence.
type ThinkingEffortDef struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	// Level is the shared effort level (model.EffortLevelLow …) or empty for an
	// id neither table knows. Carried through context_state for the same reason
	// as ModeDef.Level: the persisted list is what the drawer renders after a
	// restart, before any agent has re-reported its options.
	Level string `json:"level,omitempty"`
}

// UsageStatePersist is the DB-persisted form of ai.UsageState.
// Type alias ensures compile-time parity with ws.ContextStateUsage (also ai.UsageState)
// — both must serialize identical JSON shapes for DB/WS consistency.
type UsageStatePersist = ai.UsageState

// PersistContextStateFromEvent extracts context state from a StreamEvent
// and persists it to DB using atomic json_set() partial updates.
// This is called from SessionExecutor.forwardEvent so that mode, thinking effort,
// and usage state survive server restarts.
func PersistContextStateFromEvent(sessionID string, event ai.StreamEvent) {
	if sessionID == "" {
		return
	}
	if patches := buildContextStatePatch(event); len(patches) > 0 {
		patchContextStateMerge(sessionID, patches, true)
	}
}

// buildContextStatePatch extracts a chat_sessions.context_state patch map from
// a stream event, or nil if the event carries no persistent context state.
// Shared by the immediate persistence path (PersistContextStateFromEvent) and
// the batched flush path (SessionExecutor.pendingContextPatches) so the
// marshaling stays identical.
func buildContextStatePatch(event ai.StreamEvent) map[string]string {
	switch event.Type {
	case "mode_update":
		if event.Mode == nil {
			return nil
		}
		modeJSON, err := json.Marshal(ModeStatePersist{
			CurrentModeID:  event.Mode.CurrentModeID,
			AvailableModes: convertModeDefsFromAI(event.Mode.AvailableModes),
		})
		if err != nil {
			slog.Warn("persist context state: marshal mode", "session", event.Mode.CurrentModeID, "error", err)
			return nil
		}
		return map[string]string{"mode": string(modeJSON)}

	case "thinking_effort_update":
		if event.ThinkingEffort == nil {
			return nil
		}
		// UserPicked is deliberately NOT set here. An event carries whatever the
		// AGENT reports (its per-model default included), so persisting it as a
		// user pick is exactly the bug this field exists to prevent: the next
		// turn would replay it as if the user had chosen it. Explicit picks go
		// through PersistThinkingEffortPick instead.
		effortJSON, err := json.Marshal(ThinkingEffortPersist{
			CurrentID:       event.ThinkingEffort.CurrentID,
			AvailableLevels: convertThinkingEffortDefsFromAI(event.ThinkingEffort.AvailableLevels),
		})
		if err != nil {
			slog.Warn("persist context state: marshal thinking effort", "session", event.ThinkingEffort.CurrentID, "error", err)
			return nil
		}
		return map[string]string{"thinkingEffort": string(effortJSON)}

	case "usage_update":
		if event.Usage == nil {
			return nil
		}
		// UsageStatePersist is a type alias of ai.UsageState, so marshaling the
		// event payload directly carries every field (including the per-agent
		// _meta extensions: cache hit/miss/creation, credit, usageByCategory).
		usageJSON, err := json.Marshal(event.Usage)
		if err != nil {
			slog.Warn("persist context state: marshal usage", "session", event.Usage.TotalTokens, "error", err)
			return nil
		}
		return map[string]string{"usage": string(usageJSON)}
	}
	return nil
}

// convertModeDefsFromAI converts ai.ModeDef slices to service.ModeDef for DB persistence.
func convertModeDefsFromAI(modes []ai.ModeDef) []ModeDef {
	if len(modes) == 0 {
		return nil
	}
	result := make([]ModeDef, len(modes))
	for i, m := range modes {
		result[i] = ModeDef{ID: m.ID, Name: m.Name, Level: m.Level}
	}
	return result
}

// convertThinkingEffortDefsFromAI converts ai.ThinkingEffortDef slices to service.ThinkingEffortDef for DB persistence.
func convertThinkingEffortDefsFromAI(levels []ai.ThinkingEffortDef) []ThinkingEffortDef {
	if len(levels) == 0 {
		return nil
	}
	result := make([]ThinkingEffortDef, len(levels))
	for i, l := range levels {
		result[i] = ThinkingEffortDef{ID: l.ID, Name: l.Name, Level: l.Level}
	}
	return result
}

// SaveContextState persists the context_state JSON for a session.
// Best-effort: errors are logged but not returned, since losing context state
// is non-critical (the display will be restored once the ACP agent reconnects).
func SaveContextState(sessionID string, state *ContextState) {
	if state == nil || sessionID == "" {
		return
	}
	data, err := json.Marshal(state)
	if err != nil {
		slog.Warn("saveContextState: marshal failed", "err", err)
		return
	}
	if _, err := store.WriteExec("UPDATE chat_sessions SET context_state = ? WHERE id = ?", string(data), sessionID); err != nil {
		slog.Warn("saveContextState: write failed", "err", err, "sid", sessionID)
	}
}

// PatchContextStateMerge updates specific fields of the context_state JSON using
// SQLite json_set() for atomic partial updates. This avoids the read-merge-write
// race condition where concurrent mode+usage updates could overwrite each other.
// Each call only modifies the fields provided; other fields in the JSON remain intact.
// If the column is empty/NULL, json_set operates on a fresh '{}' object.
// Best-effort: errors are logged but not returned.
func PatchContextStateMerge(sessionID string, patches map[string]string) {
	patchContextStateMerge(sessionID, patches, false)
}

func patchContextStateMerge(sessionID string, patches map[string]string, fromStream bool) {
	if sessionID == "" || len(patches) == 0 {
		return
	}
	// usage is a partial update, not a full snapshot: an agent notification
	// carrying only used=0/size=0/cost must never regress a previously-known
	// context window persisted in the DB. Merge it against the stored usage
	// (read-modify-write) before applying the json_set chain — mirror of the
	// in-memory MergeUsageState in internal/ai. Otherwise a naked trailing
	// usage_update wipes context_state.usage to {used:0,size:0} forever.
	if rawUsage, ok := patches["usage"]; ok {
		patches = mergeUsagePatchIntoDB(sessionID, patches, rawUsage)
	}
	// mode is also written from two places with different shapes: a mode_update
	// event carries the full snapshot (currentModeId + availableModes), while a
	// user pick carries only currentModeId. json_set replaces the whole '$.mode'
	// object, so the pick would otherwise erase the advertised list and leave
	// the picker empty until the next session/new. Merge the stored list in when
	// the incoming patch does not describe one.
	if rawMode, ok := patches["mode"]; ok {
		patches = mergeModePatchIntoDB(sessionID, patches, rawMode)
	}
	// Build json_set chain: json_set(context_state, '$.mode', json('...'), '$.usage', json('...'))
	// Start from '{}' if column is empty, so json_set works on a valid JSON object.
	query := "UPDATE chat_sessions SET context_state = json_set(CASE WHEN context_state = '' OR context_state IS NULL THEN '{}' ELSE context_state END"
	args := []any{}
	for key, val := range patches {
		if fromStream && key == "thinkingEffort" {
			// Check for a user pick at the write itself: the session can receive
			// a new pick while an older agent report is waiting for its flush.
			// The json_type guard keeps json_patch from replacing a non-object
			// stored value (dirty/legacy row) — that would drop the other fields
			// of the stored pick AND lose this update's currentId.
			query += `, '$.thinkingEffort', CASE
				WHEN json_type(NULLIF(context_state, ''), '$.thinkingEffort') = 'object'
					AND json_extract(NULLIF(context_state, ''), '$.thinkingEffort.userPicked') = 1
				THEN json_patch(json_extract(context_state, '$.thinkingEffort'), json_remove(json(?), '$.currentId'))
				ELSE json(?) END`
			args = append(args, val, val)
			continue
		}
		query += fmt.Sprintf(", '$.%s', json(?)", key)
		args = append(args, val)
	}
	query += ") WHERE id = ?"
	args = append(args, sessionID)
	if _, err := store.WriteExec(query, args...); err != nil {
		slog.Warn("patchContextStateMerge: write failed", "err", err, "sid", sessionID)
	}
}

// tokenRateContextKey is the context_state field carrying the latest turn's
// output speed (TokenRateStat). Top-level, deliberately NOT under "usage": the
// value is turn-scoped, and mixing it into the usage snapshot would make it
// look like part of the context window.
const tokenRateContextKey = "tokenRate"

// PersistSessionTokenRate records the latest turn's output speed on the session
// row. It ALWAYS writes: a turn with no measurable speed clears the previous
// value, because the UI presents this as "the latest reply's speed" and a
// leftover number from an older reply would be a lie.
func PersistSessionTokenRate(sessionID string, meta *ai.Metadata) {
	if sessionID == "" {
		return
	}
	payload := "null"
	if meta != nil && meta.TokensPerSecond > 0 {
		if b, err := json.Marshal(TokenRateStat{TokensPerSecond: meta.TokensPerSecond, GenMs: meta.GenMs}); err == nil {
			payload = string(b)
		}
	}
	PatchContextStateMerge(sessionID, map[string]string{tokenRateContextKey: payload})
}

// GetSessionTokenRate returns the latest measured output speed for a session,
// or nil when the latest turn had none.
//
// Deliberately not filtered by archived=0: the settings drawer still describes
// an archived / removed group member, and refusing to answer would silently
// drop the row there. The query tolerates an empty context_state column (a
// brand-new session) by substituting '{}'.
func GetSessionTokenRate(sessionID string) *TokenRateStat {
	if sessionID == "" {
		return nil
	}
	var raw string
	err := store.ReadDB().QueryRow(
		"SELECT COALESCE(json_extract(CASE WHEN context_state = '' OR context_state IS NULL THEN '{}' ELSE context_state END, '$."+tokenRateContextKey+"'), '') FROM chat_sessions WHERE id = ?",
		sessionID,
	).Scan(&raw)
	if err != nil || raw == "" || raw == "null" {
		return nil
	}
	var stat TokenRateStat
	if err := json.Unmarshal([]byte(raw), &stat); err != nil || stat.TokensPerSecond <= 0 {
		return nil
	}
	return &stat
}

// forkContextKey is the context_state field carrying the background text a
// fork injected into its target session. See SetForkContext.
const forkContextKey = "fork_context"

// builtinSummaryKey is where the built-in backend's compaction state lives in
// chat_sessions.context_state.
//
// It is stored per session rather than recomputed every turn: re-summarizing
// the same history on each turn would cost a model call per turn and would
// summarize an already-summarized conversation, degrading the facts each time.
const builtinSummaryKey = "builtin_summary"

// builtinSummary is the persisted compaction state for a session.
//
// The summary text alone is not enough: it says WHAT was folded away but not
// WHERE it stopped. Without the boundary the next turn cannot tell which stored
// messages the summary already stands for, so it would either replay them (undo
// the compaction) or drop messages that came after it (lose real content).
type builtinSummary struct {
	// Text is the summary itself.
	Text string `json:"text"`
	// UpToMessageID is the highest chat_history id the summary covers.
	// Messages with a lower id are represented by the summary and must not be
	// replayed.
	UpToMessageID int64 `json:"upToMessageId"`
	// CoversThroughTurn is UpToMessageID as a POSITION in the replayed turn
	// list (1-based: how many prior turns the summary stands for), or 0 when the
	// boundary is only known as an id.
	//
	// Two boundaries exist because two things can shift the ids out from under a
	// stored summary: deleting a message, and rewinding to an earlier point.
	// Both remove rows, and a summary that covered them must keep covering the
	// turns it was actually built from — reading the boundary back as "skip
	// every id" then silently skipped the turns the engine deliberately kept
	// verbatim. The position survives both edits; the id is kept as the fallback
	// for summaries written before this field existed.
	CoversThroughTurn int `json:"coversThroughTurn,omitempty"`
}

// SetBuiltinSummary stores a compaction summary plus the boundary it covers.
//
// Best-effort like the fork context: losing it degrades to "the next turn
// compacts again", which costs a model call but never a wrong answer.
func SetBuiltinSummary(sessionID string, s builtinSummary) {
	if sessionID == "" || strings.TrimSpace(s.Text) == "" {
		return
	}
	payload, err := json.Marshal(s)
	if err != nil {
		slog.Warn("setBuiltinSummary: marshal failed", "err", err, "sid", sessionID)
		return
	}
	PatchContextStateMerge(sessionID, map[string]string{builtinSummaryKey: string(payload)})
}

// GetBuiltinSummary returns the stored compaction state for a session.
//
// An unreadable value reads as "never compacted": the next turn then replays the
// full history and compacts again, which is slower but never wrong.
func GetBuiltinSummary(sessionID string) builtinSummary {
	if sessionID == "" || !store.ReadDBReady() {
		return builtinSummary{}
	}
	var raw string
	if err := store.ReadDB().QueryRow(
		"SELECT COALESCE(json_extract(context_state, '$."+builtinSummaryKey+"'), '') FROM chat_sessions WHERE id = ?",
		sessionID,
	).Scan(&raw); err != nil {
		return builtinSummary{}
	}
	if raw == "" {
		return builtinSummary{}
	}
	// json_extract returns the JSON encoding of the stored value; decode it so
	// the caller gets the object rather than a quoted literal.
	var s builtinSummary
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return builtinSummary{}
	}
	return s
}

// clearBuiltinSummarySQL drops the compaction state from context_state.
//
// The CASE guard mirrors PatchContextStateMerge: json_extract/json_remove reject
// an empty or NULL column, and the WHERE clause keeps an untouched row from
// being rewritten (a pointless UPDATE would still touch updated_at and reorder
// the session list).
const clearBuiltinSummarySQL = `UPDATE chat_sessions
   SET context_state = json_remove(CASE WHEN context_state = '' OR context_state IS NULL THEN '{}' ELSE context_state END, '$."` + builtinSummaryKey + `"')
 WHERE id = ? AND json_extract(CASE WHEN context_state = '' OR context_state IS NULL THEN '{}' ELSE context_state END, '$."` + builtinSummaryKey + `"') IS NOT NULL`

// ClearBuiltinSummary removes a session's compaction state.
//
// Called when history is rewritten underneath it. A summary is a boundary into
// one specific history: once the turns it stood for are gone (a rewind, a
// replaced transcript) it describes work that no longer exists, and replaying
// it makes the model believe the user's discarded turns still happened — the
// mirror image of the "claims work it never did" defect this state exists to
// prevent. Dropping it costs one redundant summary later, never a wrong answer.
func ClearBuiltinSummary(sessionID string) {
	if sessionID == "" {
		return
	}
	if _, err := store.WriteExec(clearBuiltinSummarySQL, sessionID); err != nil {
		slog.Warn("clearBuiltinSummary: write failed", "err", err, "sid", sessionID)
	}
}

// invalidateBuiltinSummaryAfterCut drops the compaction state when the boundary
// it covers was cut away: history was truncated at anchorID (every row after it
// deleted) and the summary stood for rows at or after that point.
//
// The id boundary is checked first because it is exact. A summary written before
// the position field existed carries only CoversThroughTurn, so the surviving
// turns are counted and compared against it; a summary that claims more turns
// than still exist covers ones that are gone.
func invalidateBuiltinSummaryAfterCut(sessionID string, anchorID int64) {
	s := GetBuiltinSummary(sessionID)
	if s.Text == "" {
		return
	}
	var stale bool
	switch {
	case s.UpToMessageID > 0:
		stale = s.UpToMessageID > anchorID
	case s.CoversThroughTurn > 0:
		stale = s.CoversThroughTurn > countReplayableTurns(sessionID, anchorID)
	}
	if !stale {
		return
	}
	ClearBuiltinSummary(sessionID)
	slog.Info("builtin: dropped compaction summary that covered the truncated turns",
		slog.String("session", sessionID),
		slog.Int64("anchor_message", anchorID),
		slog.Int64("summary_up_to", s.UpToMessageID),
		slog.Int("summary_covers_turns", s.CoversThroughTurn))
}

// GetBuiltinContextTokens returns the context size the last turn ended with, as
// the provider measured it, or 0 when there is none.
//
// It reads context_state.usage.used rather than keeping a second copy: the
// built-in backend's usage_update already carries the measured size there, so
// one source means the engine's gate and the panel can never disagree.
//
// It is the FLOOR the engine's turn-start compaction gate uses. Without it that
// gate has only the character-based estimate, which read 452,035 (45% of a
// 1,000,000 window) for a session the provider was already rejecting at
// 1,049,910 tokens — so compaction never fired and the request overflowed.
func GetBuiltinContextTokens(sessionID string) int {
	if sessionID == "" || !store.ReadDBReady() {
		return 0
	}
	state := GetContextState(sessionID)
	if state == nil || state.Usage == nil || state.Usage.Used <= 0 {
		return 0
	}
	return state.Usage.Used
}

// SetForkContext stores the rendered background a fork injects into a session.
//
// It lives in chat_sessions.context_state rather than a dedicated column for the
// same reason seen_cursor/host_member_id/group_mode do: no schema migration, and
// a JSON field is enough for a value that is written once and read until the
// first successful turn consumes it.
//
// An empty text is a no-op: a source with nothing renderable must not leave an
// empty marker behind (the caller then also skips the "history injected" line,
// so nothing claims an injection that did not happen).
func SetForkContext(sessionID, text string) {
	if sessionID == "" || strings.TrimSpace(text) == "" {
		return
	}
	payload, err := json.Marshal(text)
	if err != nil {
		slog.Warn("setForkContext: marshal failed", "err", err, "sid", sessionID)
		return
	}
	PatchContextStateMerge(sessionID, map[string]string{forkContextKey: string(payload)})
}

// GetForkContext returns the pending fork background for a session, or "".
func GetForkContext(sessionID string) string {
	if sessionID == "" || !store.ReadDBReady() {
		return ""
	}
	var raw string
	if err := store.ReadDB().QueryRow(
		"SELECT COALESCE(json_extract(context_state, '$.fork_context'), '') FROM chat_sessions WHERE id = ?",
		sessionID,
	).Scan(&raw); err != nil {
		return ""
	}
	if raw == "" {
		return ""
	}
	// json_extract returns the JSON encoding of the string; decode it so callers
	// get the text itself rather than a quoted literal.
	var text string
	if err := json.Unmarshal([]byte(raw), &text); err != nil {
		return raw
	}
	return text
}

// forkNoteKey is the context_state field carrying an extra instruction to
// prepend to the forked session's first turn (e.g. "this came from a workflow
// node, do not write handoff cards"). Kept separate from fork_context so the
// copied message rows stay visible as a normal conversation while the note still
// rides the prompt.
const forkNoteKey = "fork_note"

// SetForkNote stores the first-turn note for a forked session.
func SetForkNote(sessionID, text string) {
	if sessionID == "" || strings.TrimSpace(text) == "" {
		return
	}
	payload, err := json.Marshal(text)
	if err != nil {
		slog.Warn("setForkNote: marshal failed", "err", err, "sid", sessionID)
		return
	}
	PatchContextStateMerge(sessionID, map[string]string{forkNoteKey: string(payload)})
}

// GetForkNote returns the pending first-turn note for a session, or "".
func GetForkNote(sessionID string) string {
	if sessionID == "" || !store.ReadDBReady() {
		return ""
	}
	var raw string
	if err := store.ReadDB().QueryRow(
		"SELECT COALESCE(json_extract(CASE WHEN context_state = '' OR context_state IS NULL THEN '{}' ELSE context_state END, '$.fork_note'), '') FROM chat_sessions WHERE id = ?",
		sessionID,
	).Scan(&raw); err != nil || raw == "" {
		return ""
	}
	var text string
	if err := json.Unmarshal([]byte(raw), &text); err != nil {
		return raw
	}
	return text
}

// ClearForkNote drops a session's pending first-turn note.
func ClearForkNote(sessionID string) {
	if sessionID == "" || !store.DBReady() {
		return
	}
	if _, err := store.WriteExec(
		"UPDATE chat_sessions SET context_state = json_remove(context_state, '$.fork_note') WHERE id = ? AND json_valid(NULLIF(context_state, '')) AND json_extract(context_state, '$.fork_note') IS NOT NULL",
		sessionID,
	); err != nil {
		slog.Warn("clearForkNote: write failed", "err", err, "sid", sessionID)
	}
}

// ClearForkContext drops a session's pending fork background.
//
// Called after a SUCCESSFUL turn for single-chat targets. The read gate alone
// cannot express "already consumed": a failed turn writes an assistant warning
// row (persistTurnWarning), so any assistant-count-based gate either expires the
// background after one failure (count > 0) or re-injects it forever (first row
// stays a warning). Clearing on success is the marker that actually means
// "someone has digested this".
//
// Group targets do NOT need it: each member's own seen_cursor only advances on a
// successful turn (decision #69), which already expresses the same thing per
// speaker.
func ClearForkContext(sessionID string) {
	if sessionID == "" || !store.DBReady() {
		return
	}
	if _, err := store.WriteExec(
		"UPDATE chat_sessions SET context_state = json_remove(context_state, '$.fork_context') WHERE id = ? AND json_extract(context_state, '$.fork_context') IS NOT NULL",
		sessionID,
	); err != nil {
		slog.Warn("clearForkContext: write failed", "err", err, "sid", sessionID)
	}
}

// backendForkKey marks a session whose AI-side session is a backend fork that
// has not completed a turn yet. See SetBackendForkPending.
const backendForkKey = "fork_backend"

// SetBackendForkPending marks a freshly forked session whose AI side is the
// agent's OWN fork. BuildChatRequest carries a text fallback while the marker is
// set: if the agent has lost the fork by the first turn, the history is replayed
// instead of silently starting empty.
func SetBackendForkPending(sessionID string) {
	if sessionID == "" {
		return
	}
	PatchContextStateMerge(sessionID, map[string]string{backendForkKey: "true"})
}

// IsBackendForkPending reports whether the session is waiting for its first turn
// on a backend fork.
func IsBackendForkPending(sessionID string) bool {
	if sessionID == "" || !store.ReadDBReady() {
		return false
	}
	var pending bool
	if err := store.ReadDB().QueryRow(
		"SELECT COALESCE(json_extract(context_state, '$.fork_backend'), 0) FROM chat_sessions WHERE id = ?",
		sessionID,
	).Scan(&pending); err != nil {
		return false
	}
	return pending
}

// ClearBackendForkPending drops the marker after a clean turn. Like
// ClearForkContext, the write is what marks the fallback as consumed.
func ClearBackendForkPending(sessionID string) {
	if sessionID == "" || !store.DBReady() {
		return
	}
	if _, err := store.WriteExec(
		"UPDATE chat_sessions SET context_state = json_remove(context_state, '$.fork_backend') WHERE id = ? AND json_extract(context_state, '$.fork_backend') IS NOT NULL",
		sessionID,
	); err != nil {
		slog.Warn("clearBackendForkPending: write failed", "err", err, "sid", sessionID)
	}
}

// mergeUsagePatchIntoDB merges an incoming usage patch against the usage
// currently stored in chat_sessions.context_state so a partial (naked
// used=0/size=0) notification never regresses a known context window. When the
// stored state is absent or the incoming patch is strictly more informative,
// the patch is kept as-is. Returns the (possibly updated) patch map.
func mergeUsagePatchIntoDB(sessionID string, patches map[string]string, rawUsage string) map[string]string {
	var incoming ai.UsageState
	if err := json.Unmarshal([]byte(rawUsage), &incoming); err != nil {
		slog.Warn("mergeUsagePatch: unmarshal incoming usage failed", "err", err, "sid", sessionID)
		return patches
	}
	var stored ai.UsageState
	storedRaw := ""
	// NOTE on the read-modify-write window: this non-atomic SELECT→UPDATE is
	// safe only because each session's usage writes flow through a single
	// SessionExecutor flush loop (single writer per session); concurrent usage
	// writers on the same session would need a lock here.
	// COALESCE on both reads below: json_extract returns SQL NULL when the key
	// is absent, and scanning NULL into a string FAILS. The failure path returns
	// the patch untouched, so the write still lands — but the merge protection
	// is skipped, and the log fills with a warning on every write for a session
	// that has no usage key yet (a fresh session, or one whose turns all ended
	// abnormally). Treating "no key" as the empty string is the state the code
	// below already handles.
	if err := store.ReadDB().QueryRow("SELECT COALESCE(json_extract(context_state, '$.usage'), '') FROM chat_sessions WHERE id = ?", sessionID).Scan(&storedRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// Session row does not exist (deleted/never created) — nothing to
			// merge or protect; the subsequent UPDATE is a harmless no-op.
			return patches
		}
		slog.Warn("mergeUsagePatch: read stored usage failed", "err", err, "sid", sessionID)
		return patches
	}
	if storedRaw == "" || storedRaw == jsonNull {
		// No prior state — nothing to protect, write the incoming patch as-is.
		return patches
	}
	if err := json.Unmarshal([]byte(storedRaw), &stored); err != nil {
		slog.Warn("mergeUsagePatch: unmarshal stored usage failed", "err", err, "sid", sessionID)
		return patches
	}
	merged := ai.MergeUsageState(&stored, &incoming)
	mergedJSON, err := json.Marshal(merged)
	if err != nil {
		slog.Warn("mergeUsagePatch: marshal merged usage failed", "err", err, "sid", sessionID)
		return patches
	}
	patches["usage"] = string(mergedJSON)
	return patches
}

// mergeModePatchIntoDB keeps the stored availableModes when the incoming mode
// patch carries only a currentModeId.
//
// Why: context_state.mode is written by two producers with different shapes —
// buildContextStatePatch (a mode_update event, full snapshot) and
// persistContextStateModeChange (a user pick, currentModeId only). PatchContext
// StateMerge sets '$.mode' wholesale, so a pick silently dropped the list and
// the mode picker rendered empty until the agent reported again. The picker
// then looked like it had reverted, because the chip had a value the list could
// not resolve.
//
// The stored list is only reused when the incoming patch has none: a real
// snapshot always wins, so an agent that narrows its mode list still takes
// effect.
func mergeModePatchIntoDB(sessionID string, patches map[string]string, rawMode string) map[string]string {
	var incoming ModeStatePersist
	if err := json.Unmarshal([]byte(rawMode), &incoming); err != nil {
		slog.Warn("mergeModePatch: unmarshal incoming mode failed", "err", err, "sid", sessionID)
		return patches
	}
	if incoming.CurrentModeID == "" || len(incoming.AvailableModes) > 0 {
		return patches
	}
	var stored ModeStatePersist
	storedRaw := ""
	if err := store.ReadDB().QueryRow("SELECT COALESCE(json_extract(context_state, '$.mode'), '') FROM chat_sessions WHERE id = ?", sessionID).Scan(&storedRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return patches
		}
		slog.Warn("mergeModePatch: read stored mode failed", "err", err, "sid", sessionID)
		return patches
	}
	if storedRaw == "" || storedRaw == jsonNull {
		return patches
	}
	if err := json.Unmarshal([]byte(storedRaw), &stored); err != nil {
		slog.Warn("mergeModePatch: unmarshal stored mode failed", "err", err, "sid", sessionID)
		return patches
	}
	if len(stored.AvailableModes) == 0 {
		return patches
	}
	incoming.AvailableModes = stored.AvailableModes
	mergedJSON, err := json.Marshal(incoming)
	if err != nil {
		slog.Warn("mergeModePatch: marshal merged mode failed", "err", err, "sid", sessionID)
		return patches
	}
	patches["mode"] = string(mergedJSON)
	return patches
}

// GetContextState reads and parses the context_state JSON for a session.
// Returns nil if the column is empty or parsing fails.
func GetContextState(sessionID string) *ContextState {
	return contextStateQuery(sessionID, false)
}

// GetContextStateAny is GetContextState WITHOUT the archived filter — for the
// read-only chat shell (its chips must not go blank the moment a session is
// archived) and GET /api/ai/session/settings on an archived session.
func GetContextStateAny(sessionID string) *ContextState {
	return contextStateQuery(sessionID, true)
}

func contextStateQuery(sessionID string, includeArchived bool) *ContextState {
	var raw string
	q := "SELECT COALESCE(context_state, '') FROM chat_sessions WHERE id = ?"
	if !includeArchived {
		q += " AND archived = 0"
	}
	if err := store.ReadDB().QueryRow(q, sessionID).Scan(&raw); err != nil || raw == "" {
		return nil
	}
	var state ContextState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		slog.Warn("getContextState: unmarshal failed", "err", err, "sid", sessionID)
		return nil
	}
	return &state
}

// GetSessionModeID returns the mode a session last ran, or "" when none was
// ever persisted.
//
// Used by the ACP spawn path to seed a fresh connection's current mode: without
// it, a respawned connection has no mode, so reapplyConfigAfterResume has
// nothing to re-apply and the agent silently keeps its own default (Always Ask)
// until something else sets a mode. Same priority every other path uses —
// session value beats agent default.
func GetSessionModeID(sessionID string) string {
	if cs := GetContextState(sessionID); cs != nil && cs.Mode != nil {
		return cs.Mode.CurrentModeID
	}
	return ""
}

// PersistConfigOptionPicks records the user's picks among the agent's own
// generic config options (issue #746).
//
// Merged into whatever is stored, not replaced: the drawer sends one option at
// a time, and a replace would drop the others. Picks are kept even when no ACP
// connection exists — the value is applied at the start of the next turn (see
// ai.ChatRequest.ConfigOptions), which is what makes "change it while the agent
// is busy" work instead of being silently discarded.
func PersistConfigOptionPicks(sessionID string, picks map[string]string) {
	if sessionID == "" || len(picks) == 0 {
		return
	}
	merged := GetSessionConfigOptionPicks(sessionID)
	if merged == nil {
		merged = make(map[string]string, len(picks))
	}
	for id, value := range picks {
		if id == "" {
			continue
		}
		if value == "" {
			// An empty value CLEARS the pick (the option went away or the user
			// reset it), rather than storing a blank that would be replayed.
			delete(merged, id)
			continue
		}
		merged[id] = value
	}
	payload, err := json.Marshal(ConfigOptionsPersist{Values: merged})
	if err != nil {
		slog.Warn("persist config options: marshal", "sid", sessionID, "err", err)
		return
	}
	PatchContextStateMerge(sessionID, map[string]string{"configOptions": string(payload)})
}

// GetSessionConfigOptionPicks returns the session's stored picks among the
// agent's generic config options, or nil when nothing is stored.
func GetSessionConfigOptionPicks(sessionID string) map[string]string {
	state := GetContextState(sessionID)
	if state == nil || state.ConfigOptions == nil || len(state.ConfigOptions.Values) == 0 {
		return nil
	}
	out := make(map[string]string, len(state.ConfigOptions.Values))
	for id, value := range state.ConfigOptions.Values {
		out[id] = value
	}
	return out
}

// PersistModePick records the mode a session is set to (a user pick or the mode
// a turn is about to run with).
//
// Only currentModeId is written: the availableModes list belongs to whatever
// the agent advertised, and mergeModePatchIntoDB keeps the stored list when the
// incoming patch carries none (see patchContextStateMerge).
//
// Lives here next to PersistThinkingEffortPick — the two are written from the
// same places (the session update endpoints and the workflow node's own
// configuration) and splitting them across packages is how they drifted.
func PersistModePick(sessionID, modeID string) {
	if sessionID == "" {
		return
	}
	// ModeStatePersist carries two strings, so the marshal cannot fail; the
	// shape still goes through json.Marshal so the stored JSON matches the one
	// buildContextStatePatch writes (mergeModePatchIntoDB reads both).
	patchJSON, _ := json.Marshal(&ModeStatePersist{CurrentModeID: modeID})
	PatchContextStateMerge(sessionID, map[string]string{"mode": string(patchJSON)})
}

// PersistThinkingEffortPick records an EXPLICIT user effort pick for a session.
//
// Only this path may mark the value as user-picked. Agent-reported values flow
// through PersistContextStateFromEvent, which never sets the flag — otherwise
// the agent's per-model default ("low" for most OpenCode models) would be
// replayed on every later turn as if the user had chosen it (issue #552).
//
// modelID is the model the pick was made under. It is persisted so a later
// model switch can tell "this pick belongs to another model" apart from "the
// user chose this for the model now running".
//
// An empty effortID CLEARS the stored pick (used when a model switch
// invalidates it), leaving no user choice so the per-model/global default
// decides the next turn.
func PersistThinkingEffortPick(sessionID, effortID, modelID string) {
	if sessionID == "" {
		return
	}
	if effortID == "" {
		PatchContextStateMerge(sessionID, map[string]string{"thinkingEffort": "{}"})
		return
	}
	payload, err := json.Marshal(ThinkingEffortPersist{
		CurrentID:  effortID,
		UserPicked: true,
		ModelID:    modelID,
	})
	if err != nil {
		slog.Warn("persist thinking effort pick: marshal", "sid", sessionID, "err", err)
		return
	}
	PatchContextStateMerge(sessionID, map[string]string{"thinkingEffort": string(payload)})
}

// UserThinkingEffortPick returns the session's explicit effort pick and the
// model it was made under.
//
// ok is false when the stored value came from the agent rather than the user,
// or when nothing is stored at all. Callers must treat that as "no user
// choice" and fall back to the model's remembered/default effort — NOT as "the
// current effort", which is what made the agent's low default sticky.
func UserThinkingEffortPick(sessionID string) (effortID, modelID string, ok bool) {
	state := GetContextState(sessionID)
	if state == nil || state.ThinkingEffort == nil {
		return "", "", false
	}
	if !state.ThinkingEffort.UserPicked {
		return "", "", false
	}
	return state.ThinkingEffort.CurrentID, state.ThinkingEffort.ModelID, state.ThinkingEffort.CurrentID != ""
}

// GetSessionInfo fetches session metadata (title, backend, agent_id, model)
// in a single query instead of separate queries.
func GetSessionInfo(sessionID string) (*store.SessionInfo, error) {
	info := &store.SessionInfo{}
	err := store.ReadDB().QueryRow(
		`SELECT title, backend, agent_id, model
		 FROM chat_sessions WHERE id = ? AND archived = 0`,
		sessionID,
	).Scan(&info.Title, &info.Backend, &info.AgentID, &info.Model)
	if err != nil {
		return nil, err
	}
	return info, nil
}

// SessionHasAssistant checks if a session already has finalized assistant replies (for Claude --resume).
func SessionHasAssistant(sessionID string) bool {
	return GetAssistantMessageCount(sessionID) > 0
}

// GetAssistantMessageCount returns the number of finalized assistant messages in a session.
// Used to determine when to re-inject the system prompt for CLI backends without --system-prompt.
func GetAssistantMessageCount(sessionID string) int {
	var count int
	store.ReadDB().QueryRow("SELECT COUNT(*) FROM chat_history WHERE session_id = ? AND role = 'assistant' AND streaming = 0", sessionID).Scan(&count)
	return count
}

// LastChatMessageID returns the id of the newest persisted row in a session, or
// 0 when the session has no rows yet.
//
// It exists for the turns that AUTO-START (auto-continue after an abnormal
// finish, a single-chat cruise confirmation) — they also persist their user
// message before building the request, but never see its id because the
// persistence happens inside the turn runner. The newest row IS that message,
// so passing this as WithCurrentMessageID gives the built-in backend the same
// "stop replaying just before this row" bound a direct send gets. Without it
// the replayed history included the message being answered and the model saw
// the same question twice.
func LastChatMessageID(sessionID string) int64 {
	var id int64
	store.ReadDB().QueryRow("SELECT COALESCE(MAX(id), 0) FROM chat_history WHERE session_id = ?", sessionID).Scan(&id)
	return id
}

// UpdateStreamingMessageByID updates the content of a SPECIFIC streaming
// assistant row, identified by BOTH its session and its id.
//
// Why this exists: UpdateStreamingMessage locates the row by
// `session_id + streaming=1 ORDER BY id DESC LIMIT 1`. That is only correct
// when a session has exactly one in-flight stream. A group turn can run
// several members CONCURRENTLY on one shared timeline (parallel speaking), so
// "the latest streaming row" would let one member's write land on another's
// row. Callers that own a specific placeholder id (the executor, via
// cfg.StreamingMessageID) must use this variant instead.
//
// The session predicate is defense-in-depth, not decoration: FlushStreamingNow
// iterates EVERY registered executor, so a stale executor whose row id happens
// to collide with a live row in another session must not be able to write it.
//
// streaming is left untouched (this is an in-flight content flush, not a
// finalize), matching UpdateStreamingMessage.
func UpdateStreamingMessageByID(sessionID string, messageID int64, content string) error {
	if messageID <= 0 || sessionID == "" {
		return nil
	}
	_, err := store.WriteExec(
		"UPDATE chat_history SET content = ? WHERE id = ? AND session_id = ? AND streaming = 1",
		content, messageID, sessionID,
	)
	return err
}

// UpdateStreamingMessage updates the content of the latest streaming assistant message for a session.
// Uses subquery with ORDER BY id DESC LIMIT 1 to target only the most recent streaming=1 row,
// preventing accidental updates to stale streaming rows left by failed finalizations.
//
// Only valid when the session has ONE in-flight stream (single chat, or a
// sequential group turn). For concurrent streams on one timeline use
// UpdateStreamingMessageByID.
func UpdateStreamingMessage(projectPath, backend, sessionID, content string) error {
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return idErr
	}
	_, err := store.WriteExec(
		`UPDATE chat_history SET content = ? WHERE id = (
			SELECT id FROM chat_history
			WHERE project_id = ? AND backend = ? AND session_id = ? AND role = 'assistant' AND streaming = 1
			ORDER BY id DESC LIMIT 1
		)`,
		content, projectID, backend, sessionID,
	)
	return err
}

// SessionHasRealAssistantContent checks whether a session has at least one
// finalized assistant message with real AI content (text, tool_use, or thinking
// blocks — not just a cancellation/error warning placeholder).
// Used by buildChatRequest to distinguish "first message interrupted before AI
// responded" from "stream interrupted after AI produced content".
func SessionHasRealAssistantContent(sessionID string) bool {
	var content string
	err := store.ReadDB().QueryRow(
		"SELECT content FROM chat_history WHERE session_id = ? AND role = 'assistant' AND streaming = 0 ORDER BY id ASC LIMIT 1",
		sessionID,
	).Scan(&content)
	if err != nil || content == "" {
		return false
	}
	// Error messages stored by handler are plain text (not JSON blocks format).
	// They represent backend failures, not real AI content.
	if !strings.HasPrefix(strings.TrimSpace(content), "{") {
		return false
	}
	var parsed struct {
		Blocks []struct {
			Type string `json:"type"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(content), &parsed); err != nil {
		return false
	}
	for _, b := range parsed.Blocks {
		if b.Type != "warning" {
			return true
		}
	}
	return false
}

// CreateStreamingMessageWithAgent creates a fresh streaming assistant placeholder
// and returns its id, with speaker attribution (agentID = member row id for group
// turns, "" otherwise). Used when a mid-turn injection splits an assistant reply:
// the "after" half needs its own streaming row so it finalizes independently of
// the "before" half, and it must keep its speaker.
//
// No anchor is needed: the injected question is materialized into chat_history
// at injection time (before this row is created), so the new row's higher id
// already places it directly below that question.
func CreateStreamingMessageWithAgent(projectPath, backend, sessionID, agentID string) (int64, error) {
	emptyContent, err := json.Marshal(map[string]any{"blocks": []any{}})
	if err != nil {
		return 0, err
	}
	return AddChatMessageWithAgent(projectPath, backend, sessionID, "assistant", string(emptyContent), nil, true, "", agentID)
}

// FinalizeStreamingMessageByID finalizes a SPECIFIC streaming assistant row,
// identified by BOTH its session and its id. The concurrency-safe counterpart
// of FinalizeStreamingMessage: a group turn running several members
// concurrently on one timeline must finalize each member's own placeholder, not
// "the latest streaming row" (which may belong to a sibling). Returns the row
// id (0 if the row was not found or not streaming).
func FinalizeStreamingMessageByID(sessionID string, messageID int64, content string) (int64, error) {
	return finalizeStreamingMessageByID(sessionID, messageID, content, true)
}

// FinalizeCancelledStreamingMessageByID is FinalizeCancelledStreamingMessage by
// explicit session+id. See FinalizeStreamingMessageByID for why the id variant
// is required under concurrent streams.
func FinalizeCancelledStreamingMessageByID(sessionID string, messageID int64, content string) (int64, error) {
	return finalizeStreamingMessageByID(sessionID, messageID, content, false)
}

// finalizeStreamingMessageByID performs the shared finalize write against an
// explicit session+row id. stampCompletedAt carries the same meaning as in
// finalizeStreamingMessage (normal completion vs user cancel).
func finalizeStreamingMessageByID(sessionID string, messageID int64, content string, stampCompletedAt bool) (int64, error) {
	if messageID <= 0 || sessionID == "" {
		return 0, nil
	}
	// Both values are compile-time constants chosen by the branch below, never
	// caller input, so building the SET clause by concatenation is safe.
	completedAtSet := "completed_at = CURRENT_TIMESTAMP"
	if !stampCompletedAt {
		completedAtSet = "completed_at = NULL"
	}
	preview := chatMessagePreviewForSession(sessionID, content)
	result, err := store.WriteExec(
		"UPDATE chat_history SET content = ?, preview = ?, streaming = 0, indexed = 0, "+completedAtSet+
			" WHERE id = ? AND session_id = ? AND streaming = 1",
		content, preview, messageID, sessionID,
	)
	if err != nil {
		return 0, err
	}
	rowsAffected, _ := result.RowsAffected()
	if rowsAffected == 0 {
		return 0, nil
	}
	return messageID, nil
}

// FinalizeStreamingMessage marks the latest streaming assistant message as complete and updates its content.
// Also marks the message as unindexed (indexed=0) so the RAG indexer picks it up.
// Uses subquery with ORDER BY id DESC LIMIT 1 to target only the most recent streaming=1 row,
// preventing accidental finalization of stale streaming rows left by previous failed finalizations.
// Returns the message ID of the finalized message (0 if not found).
//
// Only valid when the session has ONE in-flight stream. For concurrent streams
// on one timeline use FinalizeStreamingMessageByID.
//
// Stamps completed_at with CURRENT_TIMESTAMP — the moment the reply actually
// landed. created_at cannot serve that purpose: it is written when the turn
// starts, so a session read mid-turn would have last_read_at past created_at
// and the finished reply would never register as unread. See the column's
// comment in database.go.
//
// A user-cancelled turn must NOT take this path — see
// FinalizeCancelledStreamingMessage.
func FinalizeStreamingMessage(projectPath, backend, sessionID, content string) (int64, error) {
	return finalizeStreamingMessage(projectPath, backend, sessionID, content, true)
}

// FinalizeCancelledStreamingMessage finalizes a reply the user cancelled while
// watching it. Identical to FinalizeStreamingMessage except that it leaves
// completed_at NULL.
//
// Why the distinction: the cancel action lives in the session the user is
// looking at, so the frontend marks that session read as soon as the
// "cancelled" event arrives — BEFORE the executor finalizes the interrupted
// reply (the agent process has to tear down first, which can take seconds).
// Stamping completed_at at finalize time would move the reply's timestamp past
// that read and flip the session back to unread even though the user is staring
// at it — reintroducing exactly the bug e76a6d960 fixed. Leaving completed_at
// NULL lets the unread query fall back to created_at (the turn start, which
// precedes the cancel-time read), so the session stays read.
//
// A normal completion must not take this path: there the user may well have
// switched away before the reply landed, so the landing time is what decides
// whether it is unread.
func FinalizeCancelledStreamingMessage(projectPath, backend, sessionID, content string) (int64, error) {
	return finalizeStreamingMessage(projectPath, backend, sessionID, content, false)
}

// finalizeStreamingMessage performs the shared finalize write. stampCompletedAt
// selects whether the row records the moment it landed (normal completion) or
// stays NULL (user cancel, so the unread query falls back to created_at).
func finalizeStreamingMessage(projectPath, backend, sessionID, content string, stampCompletedAt bool) (int64, error) {
	// Both values are compile-time constants chosen by the branch below, never
	// caller input, so building the SET clause by concatenation is safe.
	completedAtSet := "completed_at = CURRENT_TIMESTAMP"
	if !stampCompletedAt {
		completedAtSet = "completed_at = NULL"
	}
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return 0, idErr
	}
	preview := chatMessagePreviewForSession(sessionID, content)
	result, err := store.WriteExec(
		`UPDATE chat_history SET content = ?, preview = ?, streaming = 0, indexed = 0, `+completedAtSet+` WHERE id = (
			SELECT id FROM chat_history
			WHERE project_id = ? AND backend = ? AND session_id = ? AND role = 'assistant' AND streaming = 1
			ORDER BY id DESC LIMIT 1
		)`,
		content, preview, projectID, backend, sessionID,
	)
	if err != nil {
		return 0, err
	}
	rowsAffected, _ := result.RowsAffected()
	if rowsAffected == 0 {
		return 0, nil
	}
	// Look up the message ID for the just-finalized row
	var msgID int64
	err = store.ReadDB().QueryRow(
		"SELECT id FROM chat_history WHERE project_id = ? AND backend = ? AND session_id = ? AND role = 'assistant' AND streaming = 0 ORDER BY id DESC LIMIT 1",
		projectID, backend, sessionID,
	).Scan(&msgID)
	if err != nil {
		return 0, nil //nolint:nilerr // message finalized but ID lookup failed — non-fatal
	}
	return msgID, nil
}

// GetStreamingMessageID returns the ID of the current or most recent assistant message for a session.
// Prefers the actively streaming message (streaming=1) so that stream_start events
// and tool call detail APIs reference the correct message ID during streaming.
// Falls back to the latest finalized message (streaming=0) if no active stream exists.
// Returns 0 if not found.
func GetStreamingMessageID(sessionID string) int64 {
	var id int64
	// Prefer actively streaming message
	err := store.ReadDB().QueryRow(
		"SELECT id FROM chat_history WHERE session_id = ? AND role = 'assistant' AND streaming = 1 ORDER BY id DESC LIMIT 1",
		sessionID,
	).Scan(&id)
	if err == nil {
		return id
	}
	// Fallback: latest finalized message
	err = store.ReadDB().QueryRow(
		"SELECT id FROM chat_history WHERE session_id = ? AND role = 'assistant' AND streaming = 0 ORDER BY id DESC LIMIT 1",
		sessionID,
	).Scan(&id)
	if err != nil {
		return 0
	}
	return id
}

// GetLiveRunStates returns EVERY in-flight stream for a session, newest row
// first. A session normally has one, but a group turn can run several members
// CONCURRENTLY on one timeline (parallel speaking), and a client that subscribes
// mid-flight must be told about all of them or it recovers only one bubble.
//
// Unlike GetStreamingMessageID this does NOT fall back to a finalized message:
// the caller's whole purpose is "a turn is running, hand me its state", and
// emitting a stream_start for an idle session would open a phantom placeholder.
// An empty result means nothing is streaming.
//
// Each entry resolves its own question (the greatest user id below that
// streaming row), so each recovered bubble is anchored to the right question.
// The question is resolved by id order, NOT by a queue id: a queued message is
// materialized into chat_history immediately before the reply it produces, so
// id order IS the conversation order (the old queue-id lookup also broke for
// rows whose queue_id was empty). QuestionID is 0 for a run with no preceding
// user row (e.g. some scheduled runs).
//
// SpeakerID MUST travel with the re-emitted stream_start: the subscribe-time
// recovery is how a client that switched away and back learns about a live
// turn, and without the speaker the placeholder it creates is speakerless —
// the group speaker header then stays missing for the rest of the turn (the
// frontend's db_load merge can heal it only because it also adopts agentId;
// see rebuildFromDb). Question carries the whole question row (same
// UserMessageData the live broadcast sends) for the same reason: the recovery
// user_message is the only payload a late subscriber gets for the bubble.
func GetLiveRunStates(sessionID string) []ws.LiveStreamState {
	states := queryLiveStreamRows(sessionID)

	// A streaming=1 row is NOT proof that a turn is running: the row survives a
	// crash, a graceful restart (until InitDB rewrites it), and any path that
	// finalizes the runner without rewriting its placeholder. Reporting those as
	// live makes the client render a bubble that says "working" forever — the
	// reported "session shows running but nothing is executing". The runner
	// registry is the authority on "is a turn actually in flight", so drop rows
	// whose session has no runner.
	//
	// A group turn registers its runner under the GROUP id (RunGroupTurnDrain
	// registers there, not per member row), so one check on the session id
	// covers every concurrent member stream on that timeline.
	if len(states) > 0 && !IsSessionRunning(sessionID) && !IsWorkflowRunSessionRunning(sessionID) {
		return nil
	}

	// Resolve each stream's question independently (id order is the conversation
	// order — see GetLiveRunState). Done AFTER the row cursor is closed: the read
	// pool is small (2 connections), and issuing a second query while a cursor is
	// still open holds one connection per in-flight stream.
	for i := range states {
		var qID int64
		var qContent string
		var qFilesJSON, qSource, qAgentID sql.NullString
		var qInjected int
		var qSessionID string
		// Read EVERY column the live broadcast carries: this recovery
		// user_message is the ONLY thing a late subscriber gets for the
		// question bubble (a client on another session never sees the live
		// event — the hub drops it with reason=no_subscribers), so a field
		// left out here makes the recovered bubble differ from the live one
		// until a reload. It is the same UserMessageData struct either way.
		// 问题也在同一个会话集合里找：工作流节点轮的提问落在节点会话里。
		qArgs := append(liveStreamSessionArgs(sessionID), states[i].MessageID)
		if qErr := store.ReadDB().QueryRow(
			"SELECT id, content, files, injected, source, agent_id, session_id FROM chat_history WHERE session_id IN ("+liveStreamSessionInClause(sessionID)+
				") AND role = 'user' AND id < ? ORDER BY id DESC LIMIT 1",
			qArgs...,
		).Scan(&qID, &qContent, &qFilesJSON, &qInjected, &qSource, &qAgentID, &qSessionID); qErr == nil {
			q := &ai.UserMessageData{
				MessageID: qID,
				Content:   qContent,
				Injected:  qInjected != 0,
				Source:    qSource.String,
				SpeakerID: qAgentID.String,
				SessionID: qSessionID,
			}
			if qFilesJSON.Valid && qFilesJSON.String != "" {
				q.Files = unmarshalFilesJSON(qFilesJSON.String)
			}
			states[i].Question = q
		}
	}
	return states
}

// queryLiveStreamRows reads the streaming assistant rows for a session (newest
// first) and closes its cursor before returning, so the caller may issue further
// queries without holding a read-pool connection.
func queryLiveStreamRows(sessionID string) []ws.LiveStreamState {
	// 工作流运行会话的流式行落在**节点会话**里（一次执行一条会话），所以它的
	// 订阅补发要跨会话查：只查运行会话自己的 chat_history 永远查不到，运行中
	// 切过来或者重连回来就看不到那个正在生成的气泡。
	rows, err := store.ReadDB().Query(
		`SELECT id, COALESCE(agent_id, '') FROM chat_history
		  WHERE session_id IN (`+liveStreamSessionInClause(sessionID)+`)
		    AND role = 'assistant' AND streaming = 1 ORDER BY id DESC`,
		liveStreamSessionArgs(sessionID)...,
	)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var states []ws.LiveStreamState
	for rows.Next() {
		var st ws.LiveStreamState
		if err := rows.Scan(&st.MessageID, &st.SpeakerID); err != nil || st.MessageID <= 0 {
			continue
		}
		states = append(states, st)
	}
	// A mid-iteration error means the list is partial; returning it would make
	// the caller believe fewer streams are live than there are. Drop the whole
	// result so the caller falls back to a full reload.
	if err := rows.Err(); err != nil {
		slog.Warn("queryLiveStreamRows: rows error, returning no live state",
			slog.String("session", sessionID), slog.String("err", err.Error()))
		return nil
	}
	return states
}

// isWorkflowRunSessionRunning reports whether a workflow RUN session still has
// an active node turn. A workflow turn registers its runner under the hidden
// NODE session id, not the run timeline id — without this check
// GetLiveRunStates treated every workflow run as dead and dropped the
// subscribe-time stream_start recovery (the permission card only appeared
// after switching away and back).
func IsWorkflowRunSessionRunning(runSessionID string) bool {
	if runSessionID == "" || !store.ReadDBReady() {
		return false
	}
	if t := GetSessionType(runSessionID); t != store.SessionTypeWorkflow && t != store.SessionTypeWorkflowCron {
		return false
	}
	rows, err := store.ReadDB().Query(
		`SELECT n.session_id FROM workflow_run_nodes n
		   JOIN workflow_runs r ON r.id = n.run_id
		  WHERE r.session_id = ? AND n.status = 'running' AND n.session_id != ''`,
		runSessionID,
	)
	if err != nil {
		return false
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var sid string
		if err := rows.Scan(&sid); err != nil {
			continue
		}
		if IsSessionRunning(sid) {
			return true
		}
	}
	if rows.Err() != nil {
		return false
	}
	return false
}

// UpdateMessageContent updates the content of a specific message by its ID.
func UpdateMessageContent(messageID int, content string) error {
	_, err := store.WriteExec("UPDATE chat_history SET content = ? WHERE id = ?", content, messageID)
	return err
}

// UpdateExternalSessionID sets the external session ID for a ClawBench session.
func UpdateExternalSessionID(sessionID, externalID string) error {
	_, err := store.WriteExec("UPDATE chat_sessions SET external_session_id = ? WHERE id = ?", externalID, sessionID)
	if err != nil {
		return err
	}
	slog.Info("external_session_id updated",
		slog.String("session", sessionID),
		slog.String("external_session_id", externalID))
	return nil
}

// ClearExternalSessionID clears the external session ID for a ClawBench session.
// Called when the agent behind a session changes — ACP manages its own session
// mapping internally, so an external_session_id from a previous agent must not
// leak into the ACP connection pool's GetOrCreateConn pre-population logic.
//
// Also called by ACP session recovery when the agent answers that the session no
// longer exists. There the clear is load-bearing rather than hygienic: the pool
// falls back to this column when its in-memory id is empty, so a failed write
// makes the rebuild retry the dead id. Hence the log — a silent failure would
// leave only "NewSessionFallback failed" with no hint why.
func ClearExternalSessionID(sessionID string) {
	if _, err := store.WriteExec("UPDATE chat_sessions SET external_session_id = '' WHERE id = ?", sessionID); err != nil {
		slog.Warn("clearExternalSessionID: write failed, a stale ACP session id may be retried",
			slog.String("session", sessionID), slog.String("err", err.Error()))
	}
}

// GetAgentTakeoverFrom returns the display name of the agent this session was
// taken over FROM when that agent was deleted (empty = never taken over).
//
// Read by BuildChatRequest: together with an empty external_session_id it means
// "the replacement agent has not established its own native session yet", so the
// turn must start a FRESH one instead of resuming (see the takeover branch
// there). Deliberately a small dedicated read rather than a field on the session
// row — the value is only needed on the rare turn that has no external id.
func GetAgentTakeoverFrom(sessionID string) string {
	var name string
	if err := store.ReadDB().QueryRow(
		"SELECT COALESCE(agent_takeover_from, '') FROM chat_sessions WHERE id = ?", sessionID,
	).Scan(&name); err != nil {
		return ""
	}
	return name
}

// MarkSessionCompacted flags a session whose context was just compacted by the
// agent (auto compaction or a user-issued /compact). The next turn re-injects
// the system prompt once, then clears the flag — see ConsumeSessionCompacted.
//
// Best-effort: losing the flag degrades to the pre-existing behavior (no extra
// injection) rather than failing the turn, so errors are logged only.
func MarkSessionCompacted(sessionID string) {
	if sessionID == "" {
		return
	}
	if _, err := store.WriteExec("UPDATE chat_sessions SET compacted = 1 WHERE id = ?", sessionID); err != nil {
		slog.Warn("markSessionCompacted: write failed", "err", err, "sid", sessionID)
		return
	}
	slog.Info("session compacted: system prompt will be re-injected on the next turn",
		slog.String("session", sessionID))
}

// ConsumeSessionCompacted reports whether the session was compacted since the
// last turn and clears the flag in the same statement.
//
// Read-and-clear is deliberate: the requirement is "inject on the NEXT message
// only". A plain read would keep re-injecting for every later turn until some
// other path cleared it, and a clear-then-read pair would drop the flag when two
// sends race. One conditional UPDATE makes the check and the clear atomic:
// RowsAffected == 1 means this caller is the one that observed the flag, so
// exactly one turn re-injects.
func ConsumeSessionCompacted(sessionID string) bool {
	if sessionID == "" || !store.DBReady() {
		return false
	}
	res, err := store.WriteExec("UPDATE chat_sessions SET compacted = 0 WHERE id = ? AND compacted = 1", sessionID)
	if err != nil {
		slog.Warn("consumeSessionCompacted: write failed", "err", err, "sid", sessionID)
		return false
	}
	affected, err := res.RowsAffected()
	if err != nil {
		slog.Warn("consumeSessionCompacted: rows affected failed", "err", err, "sid", sessionID)
		return false
	}
	return affected == 1
}

// HardDeleteSession removes a session and all its associated data regardless
// of deletion status. Used by ACP LoadSession to clean up existing sessions
// before recreating them with fresh replay data, and by DestroySession for
// user-initiated permanent deletion.
// Deletes in order: chat_tool_calls → tts_summaries →
// chat_history → task_executions → chat_sessions.
//
// chat_metadata (the usage ledger) is deliberately NOT deleted: it records
// tokens/cost that were really consumed, and must survive so usage statistics
// do not under-count. It has no foreign key to chat_history, so removing the
// history rows leaves it intact.
func HardDeleteSession(sessionID string) error {
	tx, err := store.WriteBegin()
	if err != nil {
		return err
	}
	// writeMu is held from WriteBegin until the explicit WriteUnlock below:
	// the WorkflowRunCancelHook takes the same non-reentrant write lock, so
	// calling it while still holding it deadlocks every writer in the process.
	unlocked := false
	defer func() {
		_ = tx.Rollback() // no-op after Commit
		if !unlocked {
			store.WriteUnlock()
		}
	}()

	_, _ = tx.Exec("DELETE FROM chat_tool_calls WHERE session_id = ?", sessionID)
	_, _ = tx.Exec("DELETE FROM chat_thinking WHERE session_id = ?", sessionID)
	// Delete tts_summaries before chat_history (it references chat_history.id)
	_, _ = tx.Exec("DELETE FROM tts_summaries WHERE message_id IN (SELECT id FROM chat_history WHERE session_id = ?)", sessionID)
	_, _ = tx.Exec("DELETE FROM chat_history WHERE session_id = ?", sessionID)
	// A task bound to this conversation ("in-chat" mode) must not keep a
	// dangling binding: clear it so the next run falls back to the standalone
	// behavior (one new session) instead of failing on every tick.
	_, _ = tx.Exec("UPDATE scheduled_tasks SET target_session_id = '' WHERE target_session_id = ?", sessionID)
	// Execution history belongs to the TASK, not to the conversation: detach the
	// rows instead of deleting them, so a task's run log does not silently lose
	// an entry every time a bound conversation is removed. The rows carry no
	// message content (the detail view joins chat_history, which is gone), so
	// this keeps the log without keeping the conversation's data.
	_, _ = tx.Exec("UPDATE task_executions SET session_id = '' WHERE session_id = ?", sessionID)
	// Future-dated messages for a conversation that no longer exists would only
	// fail at delivery time; drop them with the session.
	_, _ = tx.Exec("DELETE FROM scheduled_messages WHERE session_id = ?", sessionID)
	// Revoke the conversation share link: the frozen snapshot is a copy of the
	// messages being deleted, so leaving it readable would defeat the deletion.
	// (Archived sessions keep their share — their messages survive.)
	_, _ = tx.Exec("DELETE FROM session_shares WHERE session_id = ?", sessionID)
	// Drop the session's tag links too: the link table has no FK to
	// chat_sessions, so without this the rows would linger forever. The tag
	// definitions themselves are preserved (other sessions may use them).
	_, _ = tx.Exec("DELETE FROM session_tag_links WHERE session_id = ?", sessionID)
	// /btw side questions belong to the conversation they were asked about;
	// without this they would linger as orphan markers.
	_, _ = tx.Exec("DELETE FROM btw_questions WHERE session_id = ?", sessionID)
	// A group's member rows are independent chat_sessions rows (session_type
	// 'group_member', group_id = the group). Deleting only the group row would
	// leave every member row behind forever, orphaned and invisible (decision
	// #48). Cascade them in the SAME transaction as the group row, before it is
	// deleted (the group_id link points at the row being removed).
	// The member rows are also the session ids their turns record deferred
	// tools under (group_member_turn passes the member row id as the
	// ClawbenchSessionID), so collect them for the in-memory cleanup below.
	memberIDs, err := queryStringColumnTx(context.Background(), tx, "SELECT id FROM chat_sessions WHERE group_id = ? AND session_type = ?", sessionID, groupMemberSessionType)
	if err != nil {
		return fmt.Errorf("collect group member sessions: %w", err)
	}
	_, _ = tx.Exec("DELETE FROM chat_sessions WHERE group_id = ? AND session_type = ?", sessionID, groupMemberSessionType)
	// A group's undelivered private notes belong to the group; without this
	// they would linger forever (the table has no FK to chat_sessions).
	_, _ = tx.Exec("DELETE FROM group_pending_bcc WHERE group_id = ?", sessionID)
	_, err = tx.Exec("DELETE FROM chat_sessions WHERE id = ?", sessionID)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Release the global writeMu BEFORE the workflow hook (see DeleteSession).
	store.WriteUnlock()
	unlocked = true
	if WorkflowRunCancelHook != nil {
		WorkflowRunCancelHook(sessionID)
	}
	agentcore.ForgetDeferredSession(sessionID)
	for _, id := range memberIDs {
		agentcore.ForgetDeferredSession(id)
	}
	return nil
}

// ReplayMessage is a single message from a LoadSession replay, ready to persist.
type ReplayMessage struct {
	Role      string
	Content   string // JSON: {"blocks":[...], "metadata":{...}}
	ExtMsgID  string // external ACP messageId
	ToolCalls []model.ContentBlock
}

// ReplaceSessionHistory atomically replaces a session's chat history with the
// given messages (and their tool calls). It deletes the session's prior history
// and child rows (tool calls, thinking) then inserts
// the new messages, all in one transaction — on any error the transaction rolls
// back so the original history is preserved. Returns the number of messages
// inserted.
//
// chat_metadata (the usage ledger) is intentionally NOT deleted. Replayed
// messages carry no usage data (only {"transport":"acp"}), so replacing the
// history cannot double-count; keeping the ledger preserves the real token/cost
// consumed by the messages being replaced.
func ReplaceSessionHistory(sessionID, projectPath, backend string, messages []ReplayMessage) (int, error) {
	// Resolved before store.WriteBegin: store.ProjectIDForPath writes on a cache miss, and
	// the write mutex is held for the whole transaction below.
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return 0, idErr
	}
	tx, err := store.WriteBegin()
	if err != nil {
		return 0, err
	}
	defer store.WriteUnlock()
	defer tx.Rollback()

	_, _ = tx.Exec("DELETE FROM chat_tool_calls WHERE session_id = ?", sessionID)
	_, _ = tx.Exec("DELETE FROM chat_thinking WHERE session_id = ?", sessionID)
	_, _ = tx.Exec("DELETE FROM tts_summaries WHERE message_id IN (SELECT id FROM chat_history WHERE session_id = ?)", sessionID)
	// The replayed history replaces the whole conversation, so the /btw markers
	// anchored into the old message ids no longer point at anything.
	_, _ = tx.Exec("DELETE FROM btw_questions WHERE session_id = ?", sessionID)
	// Same reason: the compaction boundary described the transcript being
	// deleted. Left behind, it would suppress turns of the NEW history by
	// position and hand the model a summary of work that no longer exists.
	_, _ = tx.Exec(clearBuiltinSummarySQL, sessionID)
	if _, err := tx.Exec("DELETE FROM chat_history WHERE session_id = ?", sessionID); err != nil {
		return 0, err
	}

	var replaySessionType string
	_ = tx.QueryRow("SELECT COALESCE(session_type, '') FROM chat_sessions WHERE id = ?", sessionID).Scan(&replaySessionType)
	replayIsGroup := IsGroupSessionType(replaySessionType)
	for _, m := range messages {
		preview := ""
		if m.Role == "assistant" {
			preview = ChatMessagePreview(m.Content, replayIsGroup)
		}
		res, err := tx.Exec(
			"INSERT INTO chat_history (project_id, backend, session_id, role, content, preview, streaming, indexed, external_message_id) VALUES (?, ?, ?, ?, ?, ?, 0, 0, ?)",
			projectID, backend, sessionID, m.Role, m.Content, preview, m.ExtMsgID,
		)
		if err != nil {
			return 0, err
		}
		msgID, _ := res.LastInsertId()
		for i := range m.ToolCalls {
			tc := &m.ToolCalls[i]
			inputJSON, _ := json.Marshal(tc.Input)
			// Inline the tool-call upsert on tx (not UpsertToolCall, which acquires
			// writeMu and writes via the global db handle — both would deadlock and
			// break the transaction's atomicity).
			if _, err := tx.Exec(`
				INSERT INTO chat_tool_calls (message_id, session_id, tool_id, name, input, output, status, done, summary, duration_ms)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(tool_id, message_id) DO UPDATE SET
					input = excluded.input,
					output = CASE WHEN excluded.output != '' THEN excluded.output ELSE chat_tool_calls.output END,
					status = excluded.status,
					done = excluded.done,
					summary = excluded.summary,
					duration_ms = CASE WHEN excluded.duration_ms > 0 THEN excluded.duration_ms ELSE chat_tool_calls.duration_ms END
			`, msgID, sessionID, tc.ID, tc.Name, string(inputJSON), tc.Output, tc.Status, tc.Done, tc.Summary, tc.DurationMs); err != nil {
				slog.Warn("service: failed to persist replay tool call", "session_id", sessionID, "tool_id", tc.ID, "error", err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(messages), nil
}
