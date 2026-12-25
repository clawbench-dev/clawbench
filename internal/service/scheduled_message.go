package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/store"
)

// Scheduled messages ("send this at 12:30").
//
// A scheduled message is a user message that waits for a future time and is
// then delivered through the SAME entry point as a manual send
// (EnqueueAndMaybeStart), so at delivery time it behaves exactly like a message
// typed just now: it lands in chat_history when the session is idle, or in
// queued_messages when a turn is already running.
//
// Why a separate table instead of a timestamp on queued_messages: the queue's
// claim path is what guarantees chat_history id order equals conversational
// order. A message that sits in the queue for six hours and is then materialized
// would get a chat_history id long after later messages, breaking that
// invariant. Keeping the waiting state out of the queue preserves it.
const (
	ScheduledStatusPending   = "pending"
	ScheduledStatusSending   = "sending" // claimed by the worker; never returned to clients
	ScheduledStatusSent      = "sent"
	ScheduledStatusCancelled = "cancelled"
	ScheduledStatusFailed    = "failed"
)

// Reason codes stored in scheduled_messages.error. The client maps them to
// localized text; the raw code is never shown.
const (
	ScheduledReasonCancelledByUser = "cancelled_by_user"
	ScheduledReasonSessionMissing  = "session_missing"
	ScheduledReasonSessionArchived = "session_archived"
	ScheduledReasonSessionDeleted  = "session_deleted"
	ScheduledReasonExpired         = "expired"
	ScheduledReasonDeliverFailed   = "deliver_failed"
	// ScheduledReasonNodeExecutionEnded：定时投给某条节点会话的消息到点时，
	// 那次节点执行早已结束（不能复活）。
	ScheduledReasonNodeExecutionEnded = "node_execution_ended"
)

// Limits. The lead time matches the product rule ("pick a time, up to a month
// ahead"); the lateness cap is what keeps a long server outage from firing a
// backlog of messages hours later, which would defeat the point of choosing a
// specific time (the typical reason is off-peak pricing).
const (
	ScheduledMaxLead     = 31 * 24 * time.Hour
	ScheduledMaxLateness = 6 * time.Hour
	// scheduledMessageTick is how often the worker looks for due rows. Ten
	// seconds keeps the delivery close to the chosen minute without a busy loop.
	scheduledMessageTick = 10 * time.Second
)

// Errors returned to the handler, which maps them to HTTP status codes.
var (
	ErrScheduledEmpty              = errors.New("scheduled message needs text or files")
	ErrScheduledSendAtInPast       = errors.New("send time is in the past")
	ErrScheduledSendAtTooFar       = errors.New("send time is more than a month away")
	ErrScheduledSessionUnavailable = errors.New("session is missing or archived")
	ErrScheduledNotFound           = errors.New("scheduled message not found or no longer pending")
)

// ScheduledMessageRow is one row of scheduled_messages.
type ScheduledMessageRow struct {
	ID           int64
	SessionID    string
	SessionTitle string
	ProjectID    int64
	Backend      string
	Content      string
	Files        []model.FileEntry
	SendAt       time.Time
	Status       string
	Error        string
	CreatedAt    time.Time
	SentAt       time.Time
}

// ToModel converts the row to the wire type.
func (r ScheduledMessageRow) ToModel() model.ScheduledMessage {
	out := model.ScheduledMessage{
		ID:           r.ID,
		SessionID:    r.SessionID,
		SessionTitle: r.SessionTitle,
		ProjectID:    r.ProjectID,
		Text:         r.Content,
		Files:        r.Files,
		SendAt:       r.SendAt.UTC().Format(time.RFC3339),
		Status:       r.Status,
		Error:        r.Error,
	}
	if !r.CreatedAt.IsZero() {
		out.CreatedAt = r.CreatedAt.UTC().Format(time.RFC3339)
	}
	if !r.SentAt.IsZero() {
		out.SentAt = r.SentAt.UTC().Format(time.RFC3339)
	}
	return out
}

// validateScheduledSendAt enforces the product limits. A few seconds in the
// past is tolerated: the client's clock and the round trip can put a
// "one minute from now" choice slightly behind by the time it arrives, and
// delivering immediately is the harmless outcome.
func validateScheduledSendAt(sendAt, now time.Time) error {
	if sendAt.Before(now.Add(-time.Minute)) {
		return ErrScheduledSendAtInPast
	}
	if sendAt.After(now.Add(ScheduledMaxLead)) {
		return ErrScheduledSendAtTooFar
	}
	return nil
}

// AddScheduledMessage stores a future-dated message.
func AddScheduledMessage(projectPath, backend, sessionID, content string, files []model.FileEntry, sendAt time.Time) (int64, error) {
	if strings.TrimSpace(content) == "" && len(files) == 0 {
		return 0, ErrScheduledEmpty
	}
	if err := validateScheduledSendAt(sendAt, time.Now()); err != nil {
		return 0, err
	}
	// GetSessionFullInfo already filters archived sessions, which is exactly the
	// rule here: an archived conversation cannot accept new messages.
	if store.GetSessionFullInfo(sessionID) == nil {
		return 0, ErrScheduledSessionUnavailable
	}
	projectID, err := store.ProjectIDForPath(projectPath)
	if err != nil {
		return 0, err
	}
	var filesJSON string
	if len(files) > 0 {
		data, marshalErr := json.Marshal(files)
		if marshalErr != nil {
			return 0, marshalErr
		}
		filesJSON = string(data)
	}
	res, err := store.WriteExec(
		`INSERT INTO scheduled_messages
			(session_id, project_id, backend, content, files, send_at, status, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		sessionID, projectID, backend, content, filesJSON,
		sendAt.UTC().Unix(), ScheduledStatusPending, time.Now().Unix(),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListScheduledMessages returns the entries of one conversation that are still
// waiting to send, oldest first. Finished entries (sent, failed) are not listed:
// a sent message is already in the conversation's history, and a cancelled one
// is deleted outright.
func ListScheduledMessages(sessionID string) ([]model.ScheduledMessage, error) {
	if sessionID == "" {
		return []model.ScheduledMessage{}, nil
	}
	rows, err := store.ReadDB().QueryContext(
		context.Background(),
		`SELECT s.id, s.session_id, COALESCE(cs.title, ''), s.project_id, s.backend,
		        s.content, s.files, s.send_at, s.status, s.error, s.created_at, s.sent_at
		   FROM scheduled_messages s
		   LEFT JOIN chat_sessions cs ON cs.id = s.session_id
		  WHERE s.session_id = ? AND s.status = ?
		  ORDER BY s.send_at ASC
		  LIMIT 200`,
		sessionID, ScheduledStatusPending,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []model.ScheduledMessage{}
	for rows.Next() {
		row, scanErr := scanScheduledRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row.ToModel())
	}
	return out, rows.Err()
}

// scanScheduledRow reads one row in the column order used by every query here.
func scanScheduledRow(rows *sql.Rows) (ScheduledMessageRow, error) {
	var row ScheduledMessageRow
	var filesJSON sql.NullString
	var sendAt, createdAt, sentAt int64
	err := rows.Scan(
		&row.ID, &row.SessionID, &row.SessionTitle, &row.ProjectID, &row.Backend,
		&row.Content, &filesJSON, &sendAt, &row.Status, &row.Error, &createdAt, &sentAt,
	)
	if err != nil {
		return row, err
	}
	if filesJSON.Valid && filesJSON.String != "" {
		row.Files = unmarshalFilesJSON(filesJSON.String)
	}
	row.SendAt = time.Unix(sendAt, 0)
	if createdAt > 0 {
		row.CreatedAt = time.Unix(createdAt, 0)
	}
	if sentAt > 0 {
		row.SentAt = time.Unix(sentAt, 0)
	}
	return row, nil
}

// CancelScheduledMessage deletes a still-pending entry.
//
// A cancelled message is not a record worth keeping: the user asked for it to
// disappear, and the send was never attempted. Deleting also keeps the pending
// list free of "已取消" rows that nobody asked to see again.
//
// Returns found=false when the row was already delivered (or never existed).
// That is the whole race resolution: the worker claims a due row with a
// conditional UPDATE, so exactly one of "cancel" and "deliver" wins, and the
// loser sees zero affected rows instead of acting on a stale read.
func CancelScheduledMessage(sessionID string, id int64) (bool, error) {
	res, err := store.WriteExec(
		"DELETE FROM scheduled_messages WHERE id = ? AND session_id = ? AND status = ?",
		id, sessionID, ScheduledStatusPending,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// UpdateScheduledSendAt moves a pending entry to a new time.
func UpdateScheduledSendAt(sessionID string, id int64, sendAt time.Time) (bool, error) {
	return UpdateScheduledMessage(sessionID, id, ScheduledUpdate{SendAt: &sendAt})
}

// ScheduledUpdate is the editable part of a pending entry. Nil means "leave
// this field alone", so the editor can save text and attachments without
// re-sending a time it did not touch (and vice versa).
type ScheduledUpdate struct {
	Content *string
	// Files is applied only when FilesSet is true: an empty slice is a real
	// edit (the user removed every attachment), which nil cannot express.
	Files    []model.FileEntry
	FilesSet bool
	SendAt   *time.Time
}

// UpdateScheduledMessage applies an edit to a pending entry. Returns found=false
// when the row is no longer pending (already delivered), same arbitration as
// cancel and reschedule.
func UpdateScheduledMessage(sessionID string, id int64, u ScheduledUpdate) (bool, error) {
	if u.Content != nil && strings.TrimSpace(*u.Content) == "" && (!u.FilesSet || len(u.Files) == 0) {
		return false, ErrScheduledEmpty
	}
	if u.SendAt != nil {
		if err := validateScheduledSendAt(*u.SendAt, time.Now()); err != nil {
			return false, err
		}
	}

	sets := []string{}
	args := []any{}
	if u.Content != nil {
		sets = append(sets, "content = ?")
		args = append(args, *u.Content)
	}
	if u.FilesSet {
		filesJSON := ""
		if len(u.Files) > 0 {
			data, err := json.Marshal(u.Files)
			if err != nil {
				return false, err
			}
			filesJSON = string(data)
		}
		sets = append(sets, "files = ?")
		args = append(args, filesJSON)
	}
	if u.SendAt != nil {
		sets = append(sets, "send_at = ?")
		args = append(args, u.SendAt.UTC().Unix())
	}
	if len(sets) == 0 {
		return false, nil
	}
	args = append(args, id, sessionID, ScheduledStatusPending)
	res, err := store.WriteExec(
		"UPDATE scheduled_messages SET "+strings.Join(sets, ", ")+
			" WHERE id = ? AND session_id = ? AND status = ?",
		args...,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// CancelPendingScheduledMessages marks every waiting entry of a session as
// cancelled with the given reason.
//
// Archiving is the caller: an archived conversation cannot take a new message,
// and the worker would otherwise only discover that at delivery time. Doing it
// here means the user sees "not sent (conversation archived)" immediately
// instead of hours later, and un-archiving cannot resurrect a message the user
// was already told would not be sent.
func CancelPendingScheduledMessages(sessionID, reason string) error {
	_, err := store.WriteExec(
		`UPDATE scheduled_messages SET status = ?, error = ?
		  WHERE session_id = ? AND status = ?`,
		ScheduledStatusCancelled, reason, sessionID, ScheduledStatusPending,
	)
	return err
}

// GetScheduledMessageStatus returns the stored status of one entry.
//
// The cancel handler uses it to tell "already sent/cancelled" from "the worker
// is delivering it right now": both refuse the cancel, but the user should be
// told which one happened.
func GetScheduledMessageStatus(sessionID string, id int64) (string, bool) {
	var status string
	err := store.ReadDB().QueryRowContext(
		context.Background(),
		"SELECT status FROM scheduled_messages WHERE id = ? AND session_id = ?", id, sessionID,
	).Scan(&status)
	if err != nil {
		return "", false
	}
	return status, true
}

// DeleteScheduledMessagesForSession drops every entry of a session. Called from
// the session hard-delete path (the table has no foreign key to chat_sessions,
// so nothing else would clean these rows up).
func DeleteScheduledMessagesForSession(sessionID string) error {
	_, err := store.WriteExec("DELETE FROM scheduled_messages WHERE session_id = ?", sessionID)
	return err
}

// StartScheduledMessageWorker starts the delivery loop and returns a stop
// function. One scan runs immediately so entries that came due while the
// process was down are handled at startup.
func StartScheduledMessageWorker() func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		DeliverDueScheduledMessages(time.Now())
		ticker := time.NewTicker(scheduledMessageTick)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case now := <-ticker.C:
				DeliverDueScheduledMessages(now)
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

// DeliverDueScheduledMessages delivers every entry whose time has come. It is
// the worker's single scan step, exported so tests can advance time without
// waiting for the ticker.
//
// Errors are per-row and never stop the loop: one bad session must not block
// the rest of the queue.
func DeliverDueScheduledMessages(now time.Time) {
	if !store.DBReady() {
		return
	}
	due, err := dueScheduledMessages(now)
	if err != nil {
		slog.Error("scheduled: failed to scan due messages", slog.String("error", err.Error()))
		return
	}
	for _, row := range due {
		deliverScheduledMessage(row, now)
	}
}

// dueScheduledMessages returns pending rows whose time has come, oldest first.
func dueScheduledMessages(now time.Time) ([]ScheduledMessageRow, error) {
	rows, err := store.ReadDB().QueryContext(
		context.Background(),
		`SELECT s.id, s.session_id, '', s.project_id, s.backend,
		        s.content, s.files, s.send_at, s.status, s.error, s.created_at, s.sent_at
		   FROM scheduled_messages s
		  WHERE s.status = ? AND s.send_at <= ?
		  ORDER BY s.send_at ASC
		  LIMIT 50`,
		ScheduledStatusPending, now.UTC().Unix(),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []ScheduledMessageRow
	for rows.Next() {
		row, scanErr := scanScheduledRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// deliverScheduledMessage claims one due row and hands it to the ordinary send
// path.
func deliverScheduledMessage(row ScheduledMessageRow, now time.Time) {
	if !claimScheduledMessage(row.ID) {
		// Cancelled (or claimed by another scan) between the read and here.
		return
	}
	// Too late to be the message the user asked for. Firing it hours after the
	// chosen time would usually cost more than it saves (off-peak pricing is the
	// typical reason for scheduling), so it is dropped with a visible reason.
	if now.Sub(row.SendAt) > ScheduledMaxLateness {
		finishScheduledMessage(row.ID, ScheduledStatusCancelled, ScheduledReasonExpired)
		return
	}
	info := store.GetSessionFullInfo(row.SessionID)
	if info == nil {
		reason := ScheduledReasonSessionMissing
		if _, exists := store.GetSessionProjectPathAny(row.SessionID); exists {
			reason = ScheduledReasonSessionArchived
		}
		finishScheduledMessage(row.ID, ScheduledStatusCancelled, reason)
		return
	}
	// 节点会话（隐藏行）：走工作流插件，才知道那次执行还在不在——直接
	// 投递会给它起一条脱离工作流的普通对话。
	//
	// 异步：插件的投递是同步跑完整轮 AI（节点超时默认 1800s），同步做会
	// 卡死调度 worker 的 10 秒扫描，把所有其它到期定时消息一起堵住。
	// 先记 sent（与普通路径「交给发送入口即算投递」同一语义），真正的
	// 失败由插件记日志。
	if GetSessionType(row.SessionID) == store.SessionTypeWorkflowNode {
		hook := WorkflowNodeSessionChatHook
		if hook == nil {
			finishScheduledMessage(row.ID, ScheduledStatusCancelled, ScheduledReasonSessionMissing)
			return
		}
		go func() {
			if reason := hook(row.SessionID, row.Content, row.Files); reason != "" {
				slog.Warn("scheduled: node session delivery cancelled",
					slog.Int64("id", row.ID), slog.String("session", row.SessionID), slog.String("reason", reason))
			}
		}()
		finishScheduledMessage(row.ID, ScheduledStatusSent, "")
		return
	}
	// A group is driven by its orchestrator, not by a single host turn — the
	// same branch POST /api/ai/queue takes. Without it the host would answer
	// alone and the other members would never see the message.
	var err error
	if IsGroupSession(row.SessionID) {
		_, err = EnqueueGroupMessage(row.SessionID, row.Content, row.Files, "")
	} else {
		_, _, err = EnqueueAndMaybeStart(EnqueueStartConfig{
			SessionID:   row.SessionID,
			ProjectPath: info.ProjectPath,
			BackendName: info.Backend,
			AgentID:     ResolveAgentID(row.SessionID, ""),
			Message:     row.Content,
			Files:       row.Files,
		})
	}
	if err != nil {
		slog.Error("scheduled: delivery failed",
			slog.Int64("id", row.ID),
			slog.String("session", row.SessionID),
			slog.String("error", err.Error()))
		finishScheduledMessage(row.ID, ScheduledStatusFailed, ScheduledReasonDeliverFailed)
		return
	}
	finishScheduledMessage(row.ID, ScheduledStatusSent, "")
}

// claimScheduledMessage atomically moves pending → sending. The conditional
// UPDATE is the cancel-vs-deliver arbiter; false means somebody else won.
func claimScheduledMessage(id int64) bool {
	res, err := store.WriteExec(
		"UPDATE scheduled_messages SET status = ? WHERE id = ? AND status = ?",
		ScheduledStatusSending, id, ScheduledStatusPending,
	)
	if err != nil {
		slog.Error("scheduled: claim failed", slog.Int64("id", id), slog.String("error", err.Error()))
		return false
	}
	n, err := res.RowsAffected()
	return err == nil && n > 0
}

// finishScheduledMessage writes the terminal state. A no-op error is logged
// rather than returned: the message was already handed to the send path, so
// failing the caller here cannot undo the delivery.
func finishScheduledMessage(id int64, status, reason string) {
	sentAt := int64(0)
	if status == ScheduledStatusSent {
		sentAt = time.Now().Unix()
	}
	if _, err := store.WriteExec(
		"UPDATE scheduled_messages SET status = ?, error = ?, sent_at = ? WHERE id = ?",
		status, reason, sentAt, id,
	); err != nil {
		slog.Error("scheduled: failed to record final state",
			slog.Int64("id", id), slog.String("status", status), slog.String("error", err.Error()))
	}
}

// ScheduledMessageErrorCode maps an error to a stable client-facing code.
func ScheduledMessageErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrScheduledEmpty):
		return "ScheduledEmpty"
	case errors.Is(err, ErrScheduledSendAtInPast):
		return "ScheduledSendAtInPast"
	case errors.Is(err, ErrScheduledSendAtTooFar):
		return "ScheduledSendAtTooFar"
	case errors.Is(err, ErrScheduledSessionUnavailable):
		return "ScheduledSessionUnavailable"
	case errors.Is(err, ErrScheduledNotFound):
		return "ScheduledNotFound"
	default:
		return "ScheduledFailed"
	}
}
