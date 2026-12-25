package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"clawbench/internal/dbutil"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// Queued-message storage.
//
// A queued user message lives in its own table (queued_messages) until it is
// dequeued or injected. Only then is it materialized into chat_history, so the
// user row gets its DB id immediately before the assistant reply it produces —
// DB id order equals conversational order, and replies need no queue anchor.
//
// Claim operations are the delicate part. ClaimNextAndMaterialize (and its
// ByID / ByQueueID variants) DELETE the queue row AND INSERT the chat_history
// user row in ONE transaction under the global write mutex. That closes the
// window in which a crash between the two writes would either lose the message
// (deleted but not materialized) or duplicate it (materialized but still
// queued). At every instant the message exists in exactly one place.

// QueuedRow is one row of the queued_messages table.
type QueuedRow struct {
	ID        int64
	SessionID string
	// ProjectID is the stored key; ProjectPath is the same project resolved back
	// to a path for callers that speak paths (the wire type, AI request builders,
	// ownership checks). Both are carried so materializing a claimed row never
	// has to look the project up — that lookup writes on a cache miss, and the
	// claim/materialize path runs inside a transaction holding the write mutex.
	ProjectID   int64
	ProjectPath string
	Backend     string
	QueueID     string
	Content     string
	Files       []model.FileEntry
	// Source names the producer when it is not the user typing here (see
	// chat_history.source). Carried through the claim so the materialized row
	// keeps it.
	Source string
	// ExecutionID is the scheduled execution that posted this message (0 for a
	// message the user typed). Carried through the claim so the turn can pin its
	// reply to that execution, even when the drain loop or the reaper launches
	// it long after the enqueue.
	ExecutionID int64
	// SortOrder is the row's place in the session's manual send order. It is
	// written on enqueue (MAX+1) and rewritten 1..N by a drag; queries order by
	// (sort_order, id), so a queue that was never reordered still drains
	// oldest-first.
	SortOrder int64
	CreatedAt time.Time
}

// ToModel converts a QueuedRow to the wire type used by the queue API and by
// callers that build an AI request from a drained message.
func (r QueuedRow) ToModel() model.QueuedMessage {
	paths := make([]string, 0, len(r.Files))
	for _, f := range r.Files {
		// Quotes and items carry no path of their own (a label / pictures), so
		// emitting Path would put a bogus "" in the legacy channel.
		if f.IsQuote() || f.IsItem() {
			continue
		}
		paths = append(paths, f.Path)
	}
	createdAt := ""
	if !r.CreatedAt.IsZero() {
		createdAt = r.CreatedAt.Format(time.RFC3339)
	}
	return model.QueuedMessage{
		ID:        r.ID,
		QueueID:   r.QueueID,
		Text:      r.Content,
		FilePaths: paths,
		Files:     r.Files,
		Source:    r.Source,
		CreatedAt: createdAt,
	}
}

// NewQueueID mints a queue id for a message whose caller did not supply one.
//
// Exported so the enqueue paths can mint the id BEFORE inserting: the stored id
// is what queue_drain/queue_inject later carry, so a caller that also broadcasts
// queue_added must know it up front. Format mirrors newPushQueueID so ids from
// every path look alike; uniqueness comes from the timestamp plus nanoseconds.
func NewQueueID() string {
	return "q-" + time.Now().Format("20060102150405") + "-" + fmt.Sprintf("%d", time.Now().UnixNano())
}

// newQueueID is the internal alias used as AddQueuedMessage's empty-id fallback.
func newQueueID() string { return NewQueueID() }

// AddQueuedMessage inserts a user message into the session's queue. It does NOT
// touch chat_history: the message is materialized only when it is dequeued (or
// injected mid-turn).
//
// User requests can name a session while they wait. Internal delegate
// deliveries must leave the title available for the first user request.
//
// A caller that passes an empty queueID gets a generated one, but it must NOT
// rely on that: the stored id is what the later queue_drain/queue_inject events
// carry, so a caller that also broadcasts queue_added has to know it up front.
// Call NewQueueID for that (EnqueueAndMaybeStart and the chat handler do) — the
// fallback here only keeps a direct call safe from writing an empty id.
//
// Returns the queued_messages row id.
func AddQueuedMessage(projectPath, backend, sessionID, content string, files []model.FileEntry, queueID, fallbackTitle string, source ...string) (int64, error) {
	// Non-user producers (scheduled runs and delegation) supply a source.
	msgSource := ""
	if len(source) > 0 {
		msgSource = source[0]
	}
	return addQueuedMessage(projectPath, backend, sessionID, content, files, queueID, fallbackTitle, msgSource, 0)
}

// AddQueuedMessageForExecution is AddQueuedMessage for a message a scheduled
// execution is posting into someone else's conversation. The execution id is
// stored on the queued row because the turn that eventually runs the message
// may be started much later — by the drain loop, after the user's own turn, or
// by the reaper after a restart — and neither has anything but the row. The
// turn pins its reply to that execution (see pinExecutionReply).
func AddQueuedMessageForExecution(projectPath, backend, sessionID, content string, files []model.FileEntry, queueID, fallbackTitle, source string, executionID int64) (int64, error) {
	return addQueuedMessage(projectPath, backend, sessionID, content, files, queueID, fallbackTitle, source, executionID)
}

func addQueuedMessage(projectPath, backend, sessionID, content string, files []model.FileEntry, queueID, fallbackTitle, msgSource string, executionID int64) (int64, error) {
	if queueID == "" {
		queueID = newQueueID()
	}

	// Guard: reject messages to archived sessions, mirroring AddChatMessage.
	var isArchived int
	if err := store.ReadDB().QueryRowContext(context.Background(), "SELECT archived FROM chat_sessions WHERE id = ?", sessionID).Scan(&isArchived); err == nil && isArchived == 1 {
		return 0, fmt.Errorf("cannot add message to archived session %s", sessionID)
	}

	var filesJSON string
	if len(files) > 0 {
		data, _ := json.Marshal(files)
		filesJSON = string(data)
	}

	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return 0, idErr
	}
	res, err := store.WriteExec(
		// sort_order is allocated in the same statement: MAX+1 under the write
		// mutex keeps enqueues strictly after everything already queued, while
		// staying independent of id (a reorder rewrites it 1..N).
		`INSERT INTO queued_messages (session_id, project_id, backend, queue_id, content, files, source, execution_id, sort_order)
		 SELECT ?, ?, ?, ?, ?, ?, ?, ?, COALESCE(MAX(sort_order), 0) + 1 FROM queued_messages WHERE session_id = ?`,
		sessionID, projectID, backend, queueID, content, filesJSON, msgSource, executionID, sessionID,
	)
	if err != nil {
		return 0, err
	}
	rowID, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if msgSource == delegateMessageSource {
		return rowID, nil
	}

	// Title the session now — the queued message is still the user's request,
	// and a session whose first message is queued would otherwise stay "New
	// Session N" until the drain loop runs. Best-effort: a title failure must
	// not fail the enqueue.
	titled, err := applyAutoTitle(sessionID, content, files, fallbackTitle)
	if err != nil {
		slog.Warn("queue: failed to auto-title session at enqueue",
			slog.String("session", sessionID), slog.String("error", err.Error()))
	}
	// The queued message is not in chat_history yet, so the AI rename must be
	// handed the message (and its attachments) explicitly;
	// CollectSessionUserMessages appends it.
	if titled {
		ScheduleAutoRename(sessionID, content, files)
	}

	return rowID, nil
}

// Internal deliveries share storage and the consumer with the user's queue.
// All user operations, including cancellation, must use the same projection.
const userQueueFilter = "source <> 'delegate'"

// claimQueuedRowTx selects the next queued row for a session and deletes it,
// inside the caller's transaction. The SELECT and DELETE are guarded by the
// global write mutex (held by store.WriteBegin), so two concurrent claimers can never
// take the same row.
//
// orderClause / whereClause let the three public variants share this body:
//   - next:   manual user order first, then internal deliveries in arrival order
//   - by id:  WHERE id = ?
//   - by qid: WHERE queue_id = ?
//
// Returns ok=false when nothing matched (queue empty, or the row was already
// claimed). A real DB error is returned as err.
func claimQueuedRowTx(tx *sql.Tx, sessionID string, where string, args ...any) (QueuedRow, bool, error) {
	query := `SELECT q.id, q.session_id, q.project_id, COALESCE(p.path, ''), q.backend, q.queue_id, q.content, q.files, q.source, q.execution_id, q.sort_order, q.created_at
		FROM queued_messages q
		LEFT JOIN projects p ON p.id = q.project_id
		WHERE q.session_id = ?`
	qargs := []any{sessionID}
	if where != "" {
		// The predicate must be qualified with the queued_messages alias: the
		// join brings in `projects`, which also has an `id` column, so an
		// unqualified `id = ?` is ambiguous and the claim fails.
		query += " AND " + where
		qargs = append(qargs, args...)
	}
	// Older clients could reorder internal rows. Ignore their sort_order.
	query += ` ORDER BY q.source = 'delegate', CASE WHEN q.source <> 'delegate' THEN q.sort_order END, q.id LIMIT 1`

	var row QueuedRow
	var filesJSON sql.NullString
	err := tx.QueryRowContext(context.Background(), query, qargs...).Scan(
		&row.ID, &row.SessionID, &row.ProjectID, &row.ProjectPath, &row.Backend, &row.QueueID, &row.Content, &filesJSON, &row.Source, &row.ExecutionID, &row.SortOrder, &row.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return QueuedRow{}, false, nil
	}
	if err != nil {
		return QueuedRow{}, false, err
	}
	if filesJSON.Valid && filesJSON.String != "" {
		row.Files = unmarshalFilesJSON(filesJSON.String)
	}

	res, err := tx.ExecContext(context.Background(), "DELETE FROM queued_messages WHERE id = ?", row.ID)
	if err != nil {
		return QueuedRow{}, false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		// Lost the race despite the mutex (defensive): another claimer removed it.
		return QueuedRow{}, false, nil
	}
	return row, true, nil
}

// materializeQueuedRowTx inserts the claimed queue row into chat_history as a
// normal user message, inside the caller's transaction. The returned id is the
// chat_history message id — allocated NOW, so it sits immediately before the
// assistant reply the run is about to create.
//
// injected marks a mid-turn injection (the message joined the running reply
// rather than starting its own turn); it is persisted so the frontend can show
// the "回复已并入上一轮" hint on the bubble, surviving a reload.
func materializeQueuedRowTx(tx *sql.Tx, row QueuedRow, injected bool) (int64, error) {
	// fallbackTitle is empty on purpose: the title was already applied at
	// enqueue time (AddQueuedMessage). maybeAutoTitleSessionTx short-circuits
	// once title_source is 'auto', so passing "" here cannot blank the title.
	// The AI rename was likewise already scheduled at enqueue — its `titled`
	// result is discarded here on purpose.
	msgID, _, err := insertChatMessageTx(tx, row.ProjectID, row.Backend, row.SessionID, "user", row.Content, row.Files, 0, "", "", injected, row.Source)
	return msgID, err
}

// ClaimNextAndMaterialize claims the next queued message for a session and
// inserts it into chat_history in a single transaction. It returns the claimed
// row and the new chat_history message id.
//
// ok=false means the queue was empty (or the row was already claimed). err is a
// real DB failure and must be treated as retryable by the drain loop, never as
// "queue empty" — that would silently lose messages.
func ClaimNextAndMaterialize(sessionID string) (QueuedRow, int64, bool, error) {
	return runOwner{}.claimAndMaterialize(sessionID, "", nil, false)
}

// ClaimByIDAndMaterialize claims a specific queued_messages row by its table id.
// Used when the caller already knows which row it inserted (idle-path enqueue).
func ClaimByIDAndMaterialize(sessionID string, queueRowID int64) (QueuedRow, int64, bool, error) {
	return runOwner{}.claimAndMaterialize(sessionID, "q.id = ?", []any{queueRowID}, false)
}

// ClaimByQueueIDAndMaterialize also supports internal delivery recovery by ID.
// Only user-visible messages can join an existing reply.
func ClaimByQueueIDAndMaterialize(sessionID, queueID string, injected bool) (QueuedRow, int64, bool, error) {
	if injected {
		return claimQueuedForInjection(sessionID, queueID, true)
	}
	return runOwner{}.claimAndMaterialize(sessionID, "q.queue_id = ?", []any{queueID}, injected)
}

// Split-reply backends inject with the history flag off, so the source
// restriction belongs in the claim regardless of the flag.
func claimQueuedForInjection(sessionID, queueID string, mergeOnly bool) (QueuedRow, int64, bool, error) {
	return runOwner{}.claimAndMaterialize(sessionID, "q.queue_id = ? AND q."+userQueueFilter, []any{queueID}, mergeOnly)
}

// Check under the same write lock as pause/resume. The row alone cannot
// identify an old owner that waited for the lock through BOTH operations.
func (owner runOwner) queueBlockedTx(tx *sql.Tx, sessionID string) (bool, error) {
	if staleRun(owner.ctx, sessionID) {
		return true, nil
	}
	if QueuePaused == nil {
		return false, nil
	}
	var paused bool
	err := tx.QueryRowContext(context.Background(), `SELECT EXISTS(
		SELECT 1 FROM delegate_pauses WHERE lead_session_id IN
		(?, (SELECT lead_session_id FROM delegate_members WHERE session_id=?)))`, sessionID, sessionID).Scan(&paused)
	return paused, err
}

// AddClaimedUserMessage persists a direct send only if the claim survived
// until the write. A zero ID without an error sends it down the queue path.
func AddClaimedUserMessage(owner context.Context, projectPath, backend, sessionID, content string, files []model.FileEntry, fallbackTitle string) (int64, error) {
	if QueuePaused == nil {
		return AddChatMessage(projectPath, backend, sessionID, "user", content, files, false, fallbackTitle)
	}
	projectID, err := store.ProjectIDForPath(projectPath)
	if err != nil {
		return 0, err
	}
	tx, err := store.WriteBegin()
	if err != nil {
		return 0, err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()
	blocked, err := runOwner{ctx: owner}.queueBlockedTx(tx, sessionID)
	if err != nil || blocked {
		return 0, err
	}
	var archived bool
	if scanErr := tx.QueryRowContext(context.Background(), "SELECT archived FROM chat_sessions WHERE id=?", sessionID).Scan(&archived); scanErr != nil {
		return 0, scanErr
	}
	if archived {
		return 0, fmt.Errorf("cannot add message to archived session %s", sessionID)
	}
	id, titled, err := insertChatMessageTx(tx, projectID, backend, sessionID, "user", content, files, 0, fallbackTitle, "", false)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if titled {
		ScheduleAutoRename(sessionID, content, files)
	}
	return id, nil
}

func (owner runOwner) claimAndMaterialize(sessionID, where string, args []any, injected bool) (QueuedRow, int64, bool, error) {
	tx, err := store.WriteBegin()
	if err != nil {
		return QueuedRow{}, 0, false, err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()

	blocked, err := owner.queueBlockedTx(tx, sessionID)
	if err != nil || blocked {
		if blocked && owner.ctx != nil {
			err = errRunPaused
		}
		return QueuedRow{}, 0, false, err
	}
	row, ok, err := claimQueuedRowTx(tx, sessionID, where, args...)
	if err != nil || !ok {
		return QueuedRow{}, 0, false, err
	}

	msgID, err := materializeQueuedRowTx(tx, row, injected)
	if err != nil {
		return QueuedRow{}, 0, false, err
	}

	if err := tx.Commit(); err != nil {
		return QueuedRow{}, 0, false, err
	}
	return row, msgID, true, nil
}

// RequeueMaterialized undoes a claim+materialize: it removes the chat_history
// user row and puts the message back into queued_messages, in one transaction.
//
// Used when a mid-turn insertion is declined AFTER the message was claimed and
// materialized. Without this the user's message would be visible in history but
// never answered (the injection was refused), and the drain loop would never
// pick it up (it only reads queued_messages).
func RequeueMaterialized(row QueuedRow, msgID int64) error {
	tx, err := store.WriteBegin()
	if err != nil {
		return err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()

	// Only remove a row that is still a plain user message and not streaming:
	// if the drain loop somehow already took it, deleting it would destroy real
	// conversation content.
	res, err := tx.ExecContext(context.Background(), "DELETE FROM chat_history WHERE id = ? AND session_id = ? AND role = 'user' AND streaming = 0", msgID, row.SessionID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("requeue: chat_history row %d not found or no longer a plain user message", msgID)
	}

	var filesJSON string
	if len(row.Files) > 0 {
		data, _ := json.Marshal(row.Files)
		filesJSON = string(data)
	}
	if _, err := tx.ExecContext(
		context.Background(),
		// sort_order is restored too: a declined injection must return to the
		// place the user put it, not to the end of the queue.
		"INSERT INTO queued_messages (session_id, project_id, backend, queue_id, content, files, source, sort_order, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		row.SessionID, row.ProjectID, row.Backend, row.QueueID, row.Content, filesJSON, row.Source, row.SortOrder, row.CreatedAt,
	); err != nil {
		return err
	}

	return tx.Commit()
}

// ClearQueuedMessages drops user work only. Delegation may already have
// marked its batch delivered and will not post a second copy.
//
// NOTE: this function only deletes rows — it does NOT emit queue_cancel.
// Callers are responsible for emitting the WS event so other devices remove
// their pending bubbles.
func ClearQueuedMessages(sessionID string) error {
	_, err := store.WriteExec("DELETE FROM queued_messages WHERE session_id = ? AND "+userQueueFilter, sessionID)
	return err
}

// ClearQueuedMessagesAndNotify drops user work on stop unless the session
// was paused. Producers waiting on removed messages must be woken.
func ClearQueuedMessagesAndNotify(sessionID string) error {
	ids, err := deleteUserQueue(sessionID, &runOwner{})
	if err == nil {
		notifyQueuedMessagesDropped(ids)
	}
	return err
}

// ClearUserQueue handles explicit user deletion or rewind, just like deleting
// a single queued message. It returns the exact IDs to broadcast.
func ClearUserQueue(sessionID string) ([]string, error) {
	ids, err := deleteUserQueue(sessionID, nil)
	if err == nil {
		notifyQueuedMessagesDropped(ids)
	}
	return ids, err
}

// clearRunQueue returns only the rows this drain actually deleted. A pause
// must prevent both the deletion and any dropped-message notifications.
func clearRunQueue(owner context.Context, sessionID string) ([]string, error) {
	return deleteUserQueue(sessionID, &runOwner{ctx: owner})
}

func deleteUserQueue(sessionID string, run *runOwner) ([]string, error) {
	tx, err := store.WriteBegin()
	if err != nil {
		return nil, err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()
	if run != nil {
		if blocked, checkErr := run.queueBlockedTx(tx, sessionID); checkErr != nil || blocked {
			return nil, checkErr
		}
	}
	ids, err := queuedQueueIDs(tx, sessionID)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(context.Background(), "DELETE FROM queued_messages WHERE session_id = ? AND "+userQueueFilter, sessionID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return ids, nil
}

// GetQueuedQueueIDs returns the non-empty IDs eligible for queue_cancel.
func GetQueuedQueueIDs(sessionID string) ([]string, error) {
	return queuedQueueIDs(store.ReadDB(), sessionID)
}

func queuedQueueIDs(q dbutil.Reader, sessionID string) ([]string, error) {
	rows, err := q.QueryContext(
		context.Background(),
		"SELECT queue_id FROM queued_messages WHERE session_id = ? AND queue_id != '' AND "+userQueueFilter+" ORDER BY sort_order, id",
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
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

// GetQueuedCount includes internal deliveries so the consumer wakes for them.
func GetQueuedCount(sessionID string) int {
	var count int
	_ = store.ReadDB().QueryRowContext(context.Background(), "SELECT COUNT(*) FROM queued_messages WHERE session_id = ?", sessionID).Scan(&count)
	return count
}

// ErrQueueOrderMismatch is returned by ReorderQueuedMessages when the supplied
// order is not exactly the session's current queue.
//
// Strict on purpose: a client that drags while another device enqueues or
// drains would otherwise write a partial order that silently pins an unsent
// message to a slot, or moves a message that is already gone. The caller
// answers 409 and the client re-reads the queue.
var ErrQueueOrderMismatch = errors.New("queue order does not match the queued messages")

// ReorderQueuedMessages rewrites the manual send order of a session's queue.
//
// orderedQueueIDs must be a permutation of the user-visible queue ids —
// same length, same members, no duplicates. Rows are written 1..N under the
// write mutex, so a concurrent drain sees either the old order or the new one,
// never a half-applied mix.
func ReorderQueuedMessages(sessionID string, orderedQueueIDs []string) error {
	if sessionID == "" {
		return fmt.Errorf("reorder: empty session id")
	}
	tx, err := store.WriteBegin()
	if err != nil {
		return err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()

	// Read the current order inside the same transaction: the comparison below
	// and the updates must see one consistent snapshot.
	current, err := queuedQueueIDs(tx, sessionID)
	if err != nil {
		return err
	}

	if !sameQueueIDs(current, orderedQueueIDs) {
		return ErrQueueOrderMismatch
	}
	for i, id := range orderedQueueIDs {
		if _, uErr := tx.ExecContext(
			context.Background(),
			"UPDATE queued_messages SET sort_order = ? WHERE session_id = ? AND queue_id = ? AND "+userQueueFilter,
			i+1, sessionID, id,
		); uErr != nil {
			return uErr
		}
	}
	return tx.Commit()
}

// sameQueueIDs reports whether a and b are the same multiset of queue ids.
func sameQueueIDs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	remaining := make(map[string]int, len(a))
	for _, id := range a {
		remaining[id]++
	}
	for _, id := range b {
		if remaining[id] == 0 {
			return false
		}
		remaining[id]--
	}
	return true
}

// GetQueuedMessages returns the user-visible queue in send order.
func GetQueuedMessages(sessionID string) ([]model.QueuedMessage, error) {
	rows, err := store.ReadDB().QueryContext(
		context.Background(),
		`SELECT q.id, q.session_id, q.project_id, COALESCE(p.path, ''), q.backend, q.queue_id, q.content, q.files, q.source, q.sort_order, q.created_at
		   FROM queued_messages q
		   LEFT JOIN projects p ON p.id = q.project_id
		  WHERE q.session_id = ? AND q.`+userQueueFilter+` ORDER BY q.sort_order, q.id`,
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []model.QueuedMessage{}
	for rows.Next() {
		var row QueuedRow
		var filesJSON sql.NullString
		if err := rows.Scan(&row.ID, &row.SessionID, &row.ProjectID, &row.ProjectPath, &row.Backend, &row.QueueID, &row.Content, &filesJSON, &row.Source, &row.SortOrder, &row.CreatedAt); err != nil {
			return nil, err
		}
		if filesJSON.Valid && filesJSON.String != "" {
			row.Files = unmarshalFilesJSON(filesJSON.String)
		}
		out = append(out, row.ToModel())
	}
	return out, rows.Err()
}

// CancelQueuedMessage deletes a single queued message by queue_id. The row is
// truly removed so a canceled message can never resurface.
func CancelQueuedMessage(sessionID, queueID string) error {
	_, err := CancelUserQueuedMessage(sessionID, queueID)
	return err
}

// CancelUserQueuedMessage wakes a waiting producer only if its row was removed.
func CancelUserQueuedMessage(sessionID, queueID string) (bool, error) {
	removed, err := CancelQueuedMessageIfPresent(sessionID, queueID)
	if removed {
		notifyQueuedMessagesDropped([]string{queueID})
	}
	return removed, err
}

// CancelQueuedMessageIfPresent deletes one queued message and reports whether
// the row was still queued.
//
// The boolean is what lets a waiter tell the two cancel cases apart: true means
// the message never started (nothing else to do), false means it was already
// claimed and is running (the caller must cancel the session's turn instead).
func CancelQueuedMessageIfPresent(sessionID, queueID string) (bool, error) {
	res, err := store.WriteExec("DELETE FROM queued_messages WHERE session_id = ? AND queue_id = ? AND "+userQueueFilter, sessionID, queueID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// GetQueuedMessage returns one queued message by its queue id.
//
// found=false means the row is gone or belongs to an internal delivery. Callers
// use it to decide BEFORE writing whether an edit would leave the entry
// unsendable, without having to read the row back out of an update.
func GetQueuedMessage(sessionID, queueID string) (model.QueuedMessage, bool, error) {
	if sessionID == "" || queueID == "" {
		return model.QueuedMessage{}, false, nil
	}
	row, found, err := userQueuedRow(store.ReadDB(), sessionID, queueID)
	if !found {
		return model.QueuedMessage{}, false, err
	}
	return row.ToModel(), true, nil
}

func userQueuedRow(db dbutil.Reader, sessionID, queueID string) (QueuedRow, bool, error) {
	var row QueuedRow
	var filesJSON sql.NullString
	err := db.QueryRowContext(
		context.Background(),
		`SELECT id, queue_id, content, files, source, created_at
		   FROM queued_messages WHERE session_id = ? AND queue_id = ? AND `+userQueueFilter,
		sessionID, queueID,
	).Scan(&row.ID, &row.QueueID, &row.Content, &filesJSON, &row.Source, &row.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return QueuedRow{}, false, nil
	}
	if err != nil {
		return QueuedRow{}, false, err
	}
	if filesJSON.Valid && filesJSON.String != "" {
		row.Files = unmarshalFilesJSON(filesJSON.String)
	}
	return row, true, nil
}

// UpdateQueuedMessage rewrites a still-queued message in place, addressed by
// (session_id, queue_id), and returns the updated row.
//
// ok=false means no row matched: the drain loop claimed it between the client
// rendering the queue and the user saving. That MUST NOT be reported as success.
// The message has already been sent with the OLD text, so answering "saved"
// would leave the user believing an edit landed that never will.
//
// files == nil keeps the existing attachments; a non-nil (possibly empty) slice
// REPLACES them. The distinction matters because "no attachment change" and
// "remove every attachment" are different user intents, and a caller that only
// edits text must not silently drop the images it never looked at. The caller is
// responsible for validating paths (handler's validateQueueFiles) and this
// function applies model.DedupeFileEntries so a replace cannot persist the same
// attachment twice.
//
// The SELECT and UPDATE run in one transaction under the global write mutex,
// which is the same lock claimQueuedRowTx takes. Without it a claim could land
// between the two statements: the SELECT would return the row, the UPDATE would
// match nothing, and the caller would get a "success" carrying text that is not
// in any row anywhere.
func UpdateQueuedMessage(sessionID, queueID, content string, files []model.FileEntry) (model.QueuedMessage, bool, error) {
	if sessionID == "" || queueID == "" {
		return model.QueuedMessage{}, false, nil
	}

	tx, err := store.WriteBegin()
	if err != nil {
		return model.QueuedMessage{}, false, err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()

	row, found, err := userQueuedRow(tx, sessionID, queueID)
	if !found {
		return model.QueuedMessage{}, false, err
	}

	// nil means "leave attachments alone" (a text-only edit); anything else —
	// including an empty slice — replaces them. The column is only written when
	// a replacement was supplied: rewriting it from the parsed value would turn
	// an unreadable stored blob into an empty list, i.e. a text edit would
	// silently drop attachments.
	if files == nil {
		if _, uErr := tx.ExecContext(
			context.Background(),
			"UPDATE queued_messages SET content = ? WHERE id = ?", content, row.ID,
		); uErr != nil {
			return model.QueuedMessage{}, false, uErr
		}
	} else {
		row.Files = model.DedupeFileEntries(files)
		var newFilesJSON string
		if len(row.Files) > 0 {
			data, mErr := json.Marshal(row.Files)
			if mErr != nil {
				return model.QueuedMessage{}, false, mErr
			}
			newFilesJSON = string(data)
		}
		if _, uErr := tx.ExecContext(
			context.Background(),
			"UPDATE queued_messages SET content = ?, files = ? WHERE id = ?", content, newFilesJSON, row.ID,
		); uErr != nil {
			return model.QueuedMessage{}, false, uErr
		}
	}

	if cErr := tx.Commit(); cErr != nil {
		return model.QueuedMessage{}, false, cErr
	}

	row.Content = content
	return row.ToModel(), true, nil
}

// loadQueuedParts reads the user-visible messages of a session in queue
// (sort_order) order. The caller must already hold the write mutex/transaction
// so no drain can claim a row between this read and the delete that follows the
// merge.
func loadQueuedParts(tx *sql.Tx, sessionID string) ([]QueuedRow, error) {
	rows, err := tx.QueryContext(
		context.Background(),
		`SELECT q.id, q.session_id, q.project_id, COALESCE(p.path, ''), q.backend, q.queue_id, q.content, q.files, q.sort_order, q.created_at
		   FROM queued_messages q
		   LEFT JOIN projects p ON p.id = q.project_id
		  WHERE q.session_id = ? AND q.`+userQueueFilter+` ORDER BY q.sort_order, q.id`,
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var parts []QueuedRow
	for rows.Next() {
		var row QueuedRow
		var filesJSON sql.NullString
		if scanErr := rows.Scan(&row.ID, &row.SessionID, &row.ProjectID, &row.ProjectPath, &row.Backend, &row.QueueID, &row.Content, &filesJSON, &row.SortOrder, &row.CreatedAt); scanErr != nil {
			return nil, scanErr
		}
		if filesJSON.Valid && filesJSON.String != "" {
			row.Files = unmarshalFilesJSON(filesJSON.String)
		}
		parts = append(parts, row)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, rowsErr
	}
	return parts, nil
}

// mergeQueuedFiles concatenates the attachments of the merged rows in queue
// order, keeping the first occurrence of each identity (the same rule
// model.DedupeFileEntries applies).
func mergeQueuedFiles(parts []QueuedRow) []model.FileEntry {
	var merged []model.FileEntry
	for _, r := range parts {
		merged = append(merged, r.Files...)
	}
	return model.DedupeFileEntries(merged)
}

// MergeQueuedMessages collapses a session's user-visible messages into ONE
// queued message: the old rows are deleted and a single row carrying all the
// text and attachments is inserted, in one transaction under the write mutex.
//
// Atomicity is the whole point. Doing this as "insert merged + delete each old
// row" from the client leaves windows where a crash (or a concurrent enqueue)
// produces duplicates or loses a message. Here the old rows are only gone if
// the merged row committed.
//
// Content is the rows' text joined in queue order with a
// blank line between parts; empty parts (attachment-only entries) are skipped so
// a file-only message does not inject stray blank lines. Attachments are
// concatenated in the same order and deduped by identity (model.DedupeFileEntries).
//
// Returns ok=false when the session has fewer than two queued messages (there is
// nothing to merge) — that is not an error. On success the returned row's
// QueueID is the (newly minted or supplied) merged id, and oldQueueIDs lists the
// ids that were removed so the caller can broadcast queue_cancel for them.
func MergeQueuedMessages(sessionID, queueID string) (merged QueuedRow, oldQueueIDs []string, ok bool, err error) { //nolint:gocyclo // single transaction: validate, read, join text, merge files, insert, delete originals, commit — each step has its own error branch
	if sessionID == "" {
		return QueuedRow{}, nil, false, fmt.Errorf("merge: empty session id")
	}
	if queueID == "" {
		queueID = newQueueID()
	}

	tx, err := store.WriteBegin()
	if err != nil {
		return QueuedRow{}, nil, false, err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()

	// Read the whole queue inside the transaction: the write mutex is held, so
	// no drain can claim a row between this SELECT and the DELETE below.
	parts, err := loadQueuedParts(tx, sessionID)
	if err != nil {
		return QueuedRow{}, nil, false, err
	}

	if len(parts) < 2 {
		return QueuedRow{}, nil, false, nil
	}

	// Join non-empty text in queue order with a blank line between parts.
	var texts []string
	for _, r := range parts {
		if strings.TrimSpace(r.Content) != "" {
			texts = append(texts, r.Content)
		}
	}
	mergedContent := strings.Join(texts, "\n\n")

	mergedFiles := mergeQueuedFiles(parts)

	// Merging is only meaningful if the result carries something. Two
	// attachment-only messages whose attachments are identical (the identity
	// dedupe collapses them) become a queue row the user cannot send, and one
	// the UI renders as "attachment" while opening it shows nothing. Decline
	// instead: the originals stay queued.
	if mergedContent == "" && len(mergedFiles) == 0 {
		return QueuedRow{}, nil, false, nil
	}

	head := parts[0]
	var filesJSON string
	if len(mergedFiles) > 0 {
		data, mErr := json.Marshal(mergedFiles)
		if mErr != nil {
			return QueuedRow{}, nil, false, mErr
		}
		filesJSON = string(data)
	}

	res, err := tx.ExecContext(
		context.Background(),
		// The merged row takes the head's sort_order: it must stay where the
		// user saw the first of the merged messages, not jump to the end.
		"INSERT INTO queued_messages (session_id, project_id, backend, queue_id, content, files, sort_order) VALUES (?, ?, ?, ?, ?, ?, ?)",
		sessionID, head.ProjectID, head.Backend, queueID, mergedContent, filesJSON, head.SortOrder,
	)
	if err != nil {
		return QueuedRow{}, nil, false, err
	}
	newRowID, err := res.LastInsertId()
	if err != nil {
		return QueuedRow{}, nil, false, err
	}

	// Delete exactly the rows we read. A `WHERE session_id = ?` would also sweep
	// a row inserted by a concurrent enqueue — but the write mutex is held, so
	// no insert can interleave; matching by id keeps the intent explicit and
	// cannot touch a row this transaction did not account for.
	oldQueueIDs = make([]string, 0, len(parts))
	for _, r := range parts {
		if r.QueueID != "" {
			oldQueueIDs = append(oldQueueIDs, r.QueueID)
		}
		if _, delErr := tx.ExecContext(context.Background(), "DELETE FROM queued_messages WHERE id = ?", r.ID); delErr != nil {
			return QueuedRow{}, nil, false, delErr
		}
	}

	if err := tx.Commit(); err != nil {
		return QueuedRow{}, nil, false, err
	}

	return QueuedRow{
		ID:          newRowID,
		SessionID:   sessionID,
		ProjectID:   head.ProjectID,
		ProjectPath: head.ProjectPath,
		Backend:     head.Backend,
		QueueID:     queueID,
		Content:     mergedContent,
		Files:       mergedFiles,
		CreatedAt:   time.Now(),
	}, oldQueueIDs, true, nil
}

// UpdateQueuedMessageQuoteNote rewrites the files JSON of a still-queued message,
// addressed by (session_id, queue_id). It is the queue-side counterpart of
// UpdateChatQuoteNote: a quote note edited while the message is still waiting
// has no chat_history row to update, but the drain loop re-reads queued_messages
// when it materializes the row, so the edit lands in the prompt.
//
// Returns ErrChatQuoteNotFound when the message is not queued or carries no such
// quote entry.
func UpdateQueuedMessageQuoteNote(sessionID, queueID, quoteID, note string) ([]model.FileEntry, error) {
	if sessionID == "" || queueID == "" || quoteID == "" {
		return nil, ErrChatQuoteNotFound
	}
	tx, err := store.WriteBegin()
	if err != nil {
		return nil, err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()

	var filesJSON sql.NullString
	if qErr := tx.QueryRowContext(
		context.Background(),
		"SELECT files FROM queued_messages WHERE session_id = ? AND queue_id = ? AND "+userQueueFilter,
		sessionID, queueID,
	).Scan(&filesJSON); qErr != nil {
		if errors.Is(qErr, sql.ErrNoRows) {
			return nil, ErrChatQuoteNotFound
		}
		return nil, qErr
	}

	entries := unmarshalFilesJSON(filesJSON.String)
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
	if _, err := tx.ExecContext(context.Background(), "UPDATE queued_messages SET files = ? WHERE session_id = ? AND queue_id = ? AND "+userQueueFilter, string(data), sessionID, queueID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return entries, nil
}
