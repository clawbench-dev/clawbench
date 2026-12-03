package service

import (
	"database/sql"
	"log/slog"

	"clawbench/internal/store"
)

// DingTalkSubscriber represents a DingTalk user subscribed to push notifications.
type DingTalkSubscriber struct {
	ID             int64  `json:"id"`
	UserID         string `json:"user_id"`
	ConversationID string `json:"conversation_id"`
	UserName       string `json:"user_name"`
	Source         string `json:"source"` // "stream" (auto) or "manual" (config/panel)
	CreatedAt      string `json:"created_at"`
}

// GetDingTalkSubscribers returns all subscribed DingTalk users.
func GetDingTalkSubscribers() ([]DingTalkSubscriber, error) {
	if !store.ReadDBReady() {
		return nil, nil
	}
	rows, err := store.ReadDB().Query(
		`SELECT id, user_id, conversation_id, user_name, source, created_at
		 FROM dingtalk_subscribers ORDER BY created_at ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var subs []DingTalkSubscriber
	for rows.Next() {
		var s DingTalkSubscriber
		if err := rows.Scan(&s.ID, &s.UserID, &s.ConversationID, &s.UserName, &s.Source, &s.CreatedAt); err != nil {
			return nil, err
		}
		subs = append(subs, s)
	}
	return subs, rows.Err()
}

// UpsertDingTalkSubscriber inserts or updates a DingTalk subscriber.
// If the user already exists, conversation_id and user_name are updated.
func UpsertDingTalkSubscriber(userID, conversationID, userName, source string) error {
	if !store.DBReady() {
		return nil
	}
	_, err := store.WriteExec(
		`INSERT INTO dingtalk_subscribers (user_id, conversation_id, user_name, source)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(user_id) DO UPDATE SET
			conversation_id = excluded.conversation_id,
			user_name = excluded.user_name,
			source = CASE WHEN dingtalk_subscribers.source = 'manual' THEN 'manual' ELSE excluded.source END`,
		userID, conversationID, userName, source,
	)
	if err != nil {
		slog.Warn("dingtalk_subscribers: upsert failed", "error", err, "user_id", userID)
	}
	return err
}

// DeleteDingTalkSubscriber removes a subscriber by DingTalk userId.
func DeleteDingTalkSubscriber(userID string) error {
	if !store.DBReady() {
		return nil
	}
	result, err := store.WriteExec(`DELETE FROM dingtalk_subscribers WHERE user_id = ?`, userID)
	if err != nil {
		return err
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// GetDingTalkLastSessionID returns the session the user last addressed from
// DingTalk, or "" when none was recorded. This is the sticky target for
// messages that carry no "@{shortID}" prefix.
//
// An empty result is a normal state (never addressed a session, or a database
// from before the column existed) and the caller must fall back to the "/ls"
// hint rather than pick a session on the user's behalf.
func GetDingTalkLastSessionID(userID string) (string, error) {
	if !store.ReadDBReady() {
		return "", nil
	}
	var sessionID string
	err := store.ReadDB().QueryRow(
		`SELECT last_session_id FROM dingtalk_subscribers WHERE user_id = ?`, userID,
	).Scan(&sessionID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return sessionID, nil
}

// SetDingTalkLastSessionID records the user's sticky target. It is called only
// after a message was successfully routed to that session, so a failed send
// never moves the target.
//
// The row is expected to exist (UpsertSubscriber runs on every inbound
// message); a missing row is reported as an error rather than silently
// inserting a partial subscriber.
func SetDingTalkLastSessionID(userID, sessionID string) error {
	if !store.DBReady() {
		return nil
	}
	result, err := store.WriteExec(
		`UPDATE dingtalk_subscribers SET last_session_id = ? WHERE user_id = ?`,
		sessionID, userID,
	)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// GetDingTalkBoundSessionID returns the session the user pinned with /bind, or
// "" when nothing is bound. A binding survives ordinary @{shortID} messages,
// unlike last_session_id.
func GetDingTalkBoundSessionID(userID string) (string, error) {
	if !store.ReadDBReady() {
		return "", nil
	}
	var sessionID string
	err := store.ReadDB().QueryRow(
		`SELECT bound_session_id FROM dingtalk_subscribers WHERE user_id = ?`, userID,
	).Scan(&sessionID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return sessionID, nil
}

// SetDingTalkBoundSessionID pins a session for the user. The subscriber row is
// expected to exist (every inbound message upserts it before routing).
func SetDingTalkBoundSessionID(userID, sessionID string) error {
	if !store.DBReady() {
		return nil
	}
	result, err := store.WriteExec(
		`UPDATE dingtalk_subscribers SET bound_session_id = ? WHERE user_id = ?`,
		sessionID, userID,
	)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ClearDingTalkBoundSessionID removes the user's pinned session.
func ClearDingTalkBoundSessionID(userID string) error {
	if !store.DBReady() {
		return nil
	}
	_, err := store.WriteExec(
		`UPDATE dingtalk_subscribers SET bound_session_id = '' WHERE user_id = ?`, userID,
	)
	return err
}

// SetDingTalkSyncSessionID pins the one session this user is bidirectionally
// syncing with DingTalk. Only an explicit "@{shortID}" message calls it; a new
// @ replaces the previous session, so a chat syncs exactly one session at a
// time. Sticky (last_session_id) and /bind targets remain addressing only.
func SetDingTalkSyncSessionID(userID, sessionID string) error {
	if !store.DBReady() {
		return nil
	}
	result, err := store.WriteExec(
		`UPDATE dingtalk_subscribers SET sync_session_id = ? WHERE user_id = ?`,
		sessionID, userID,
	)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// GetDingTalkSubscribersForSession returns the subscribers currently syncing
// sessionID (i.e. the last session each explicitly addressed with @短ID).
// IM-originated results, ask cards and the desktop-input mirror go only to
// these users; an empty result means the session has no DingTalk relationship
// and the caller must not broadcast a question to every subscriber.
func GetDingTalkSubscribersForSession(sessionID string) ([]DingTalkSubscriber, error) {
	if !store.ReadDBReady() || sessionID == "" {
		return nil, nil
	}
	rows, err := store.ReadDB().Query(
		`SELECT id, user_id, conversation_id, user_name, source, created_at
		 FROM dingtalk_subscribers
		 WHERE sync_session_id = ?
		 ORDER BY created_at ASC`, sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var subs []DingTalkSubscriber
	for rows.Next() {
		var s DingTalkSubscriber
		if err := rows.Scan(&s.ID, &s.UserID, &s.ConversationID, &s.UserName, &s.Source, &s.CreatedAt); err != nil {
			return nil, err
		}
		subs = append(subs, s)
	}
	return subs, rows.Err()
}

// GetDingTalkPushSubscribersForSession returns every user chat that has a
// relationship with sessionID and must therefore receive the session's
// IM-originated output (terminal push, question/approval cards, generated
// files, explicit delivery): the chat that explicitly @-addressed it (sync),
// the chat that pinned it with /bind, and the chat that last used it (sticky).
//
// This is deliberately WIDER than GetDingTalkSubscribersForSession, which
// stays sync-only and backs the desktop-input mirror: /bind and sticky address
// inbound messages without opting into bidirectional mirroring, but they still
// own the turn they started.
func GetDingTalkPushSubscribersForSession(sessionID string) ([]DingTalkSubscriber, error) {
	if !store.ReadDBReady() || sessionID == "" {
		return nil, nil
	}
	rows, err := store.ReadDB().Query(
		`SELECT id, user_id, conversation_id, user_name, source, created_at
		 FROM dingtalk_subscribers
		 WHERE sync_session_id = ? OR bound_session_id = ? OR last_session_id = ?
		 ORDER BY created_at ASC`, sessionID, sessionID, sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var subs []DingTalkSubscriber
	for rows.Next() {
		var s DingTalkSubscriber
		if err := rows.Scan(&s.ID, &s.UserID, &s.ConversationID, &s.UserName, &s.Source, &s.CreatedAt); err != nil {
			return nil, err
		}
		subs = append(subs, s)
	}
	return subs, rows.Err()
}

// MergeDingTalkConfigSubscribers merges config.yaml static users into the DB.
// Users from config are upserted with source='manual'. Users already in DB
// with source='manual' but no longer in config are removed.
func MergeDingTalkConfigSubscribers(users []string) {
	if !store.DBReady() {
		return
	}

	// Get existing manual subscribers
	rows, err := store.ReadDB().Query(
		`SELECT user_id FROM dingtalk_subscribers WHERE source = 'manual'`,
	)
	if err != nil {
		slog.Warn("dingtalk_subscribers: query manual failed", "error", err)
		return
	}
	defer func() { _ = rows.Close() }()

	var existingManual []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return
		}
		existingManual = append(existingManual, uid)
	}
	if err := rows.Err(); err != nil {
		slog.Warn("dingtalk_subscribers: rows iteration failed", "error", err)
		return
	}

	configSet := make(map[string]bool, len(users))
	for _, u := range users {
		configSet[u] = true
	}

	// Upsert config users
	for _, u := range users {
		if u == "" {
			continue
		}
		if err := UpsertDingTalkSubscriber(u, "", "", "manual"); err != nil {
			slog.Warn("dingtalk_subscribers: merge upsert failed", "error", err, "user_id", u)
		}
	}

	// Remove manual subscribers no longer in config
	for _, u := range existingManual {
		if !configSet[u] {
			if _, err := store.WriteExec(`DELETE FROM dingtalk_subscribers WHERE user_id = ? AND source = 'manual'`, u); err != nil {
				slog.Warn("dingtalk_subscribers: merge delete failed", "error", err, "user_id", u)
			}
		}
	}

	if len(users) > 0 {
		slog.Info("dingtalk_subscribers: merged config users", "count", len(users))
	}
}
