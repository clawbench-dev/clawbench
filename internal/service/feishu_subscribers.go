package service

import (
	"database/sql"
	"log/slog"

	"clawbench/internal/store"
)

// FeishuSubscriber represents a Feishu user subscribed to push notifications.
type FeishuSubscriber struct {
	ID        int64  `json:"id"`
	UserID    string `json:"user_id"`
	ChatID    string `json:"chat_id"`
	UserName  string `json:"user_name"`
	Source    string `json:"source"` // "stream" (auto) or "manual" (config/panel)
	CreatedAt string `json:"created_at"`
}

// GetFeishuSubscribers returns all subscribed Feishu users.
func GetFeishuSubscribers() ([]FeishuSubscriber, error) {
	if !store.ReadDBReady() {
		return nil, nil
	}
	rows, err := store.ReadDB().Query(
		`SELECT id, user_id, chat_id, user_name, source, created_at
		 FROM feishu_subscribers ORDER BY created_at ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var subs []FeishuSubscriber
	for rows.Next() {
		var s FeishuSubscriber
		if err := rows.Scan(&s.ID, &s.UserID, &s.ChatID, &s.UserName, &s.Source, &s.CreatedAt); err != nil {
			return nil, err
		}
		subs = append(subs, s)
	}
	return subs, rows.Err()
}

// UpsertFeishuSubscriber inserts or updates a Feishu subscriber.
// If the user already exists, chat_id and user_name are updated.
func UpsertFeishuSubscriber(userID, chatID, userName, source string) error {
	if !store.DBReady() {
		return nil
	}
	_, err := store.WriteExec(
		`INSERT INTO feishu_subscribers (user_id, chat_id, user_name, source)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(user_id) DO UPDATE SET
			chat_id = excluded.chat_id,
			user_name = excluded.user_name,
			source = CASE WHEN feishu_subscribers.source = 'manual' THEN 'manual' ELSE excluded.source END`,
		userID, chatID, userName, source,
	)
	if err != nil {
		slog.Warn("feishu_subscribers: upsert failed", "error", err, "user_id", userID)
	}
	return err
}

// DeleteFeishuSubscriber removes a subscriber by Feishu open_id.
func DeleteFeishuSubscriber(userID string) error {
	if !store.DBReady() {
		return nil
	}
	result, err := store.WriteExec(`DELETE FROM feishu_subscribers WHERE user_id = ?`, userID)
	if err != nil {
		return err
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// GetFeishuLastSessionID returns the session the user last addressed from
// Feishu, or "" when none was recorded. This is the sticky target for messages
// that carry no "@{shortID}" prefix.
//
// An empty result is a normal state (never addressed a session, or a database
// from before the column existed) and the caller must fall back to the "/ls"
// hint rather than pick a session on the user's behalf.
func GetFeishuLastSessionID(userID string) (string, error) {
	if !store.ReadDBReady() {
		return "", nil
	}
	var sessionID string
	err := store.ReadDB().QueryRow(
		`SELECT last_session_id FROM feishu_subscribers WHERE user_id = ?`, userID,
	).Scan(&sessionID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return sessionID, nil
}

// SetFeishuLastSessionID records the user's sticky target. It is called only
// after a message was successfully routed to that session, so a failed send
// never moves the target.
//
// The row is expected to exist (UpsertSubscriber runs on every inbound
// message); a missing row is reported as an error rather than silently
// inserting a partial subscriber.
func SetFeishuLastSessionID(userID, sessionID string) error {
	if !store.DBReady() {
		return nil
	}
	result, err := store.WriteExec(
		`UPDATE feishu_subscribers SET last_session_id = ? WHERE user_id = ?`,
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

// MergeFeishuConfigSubscribers merges config.yaml static users into the DB.
// Users from config are upserted with source='manual'. Users already in DB
// with source='manual' but no longer in config are removed.
func MergeFeishuConfigSubscribers(users []string) {
	if !store.DBReady() {
		return
	}

	// Get existing manual subscribers
	rows, err := store.ReadDB().Query(
		`SELECT user_id FROM feishu_subscribers WHERE source = 'manual'`,
	)
	if err != nil {
		slog.Warn("feishu_subscribers: query manual failed", "error", err)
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
		slog.Warn("feishu_subscribers: rows iteration failed", "error", err)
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
		if err := UpsertFeishuSubscriber(u, "", "", sourceManual); err != nil {
			slog.Warn("feishu_subscribers: merge upsert failed", "error", err, "user_id", u)
		}
	}

	// Remove manual subscribers no longer in config
	for _, u := range existingManual {
		if !configSet[u] {
			if _, err := store.WriteExec(`DELETE FROM feishu_subscribers WHERE user_id = ? AND source = 'manual'`, u); err != nil {
				slog.Warn("feishu_subscribers: merge delete failed", "error", err, "user_id", u)
			}
		}
	}

	if len(users) > 0 {
		slog.Info("feishu_subscribers: merged config users", "count", len(users))
	}
}
