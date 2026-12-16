package service

import (
	"database/sql"
	"log/slog"

	"clawbench/internal/store"
)

// subscriberStore runs the per-channel *_subscribers table operations
// (list / upsert / delete / sticky target / config merge). The three channels
// differ only in table/column names and whether a "manual" source may exist.
type subscriberStore struct {
	table string
	// chanCol is the per-channel conversation column (chat_id, conversation_id).
	chanCol string
	// preserveManual keeps an existing source='manual' row manual on conflict
	// and is required for Merge (config) subscribers to work. WeChat has no
	// manual source, so it clears the flag: a stream re-subscribe wins.
	preserveManual bool
}

var (
	feishuSubscriberStore   = subscriberStore{table: "feishu_subscribers", chanCol: "chat_id", preserveManual: true}
	dingTalkSubscriberStore = subscriberStore{table: "dingtalk_subscribers", chanCol: "conversation_id", preserveManual: true}
	// WeChat has no manual (config) subscribers: the upsert overwrites source
	// unconditionally.
	weChatSubscriberStore = subscriberStore{table: "wechat_subscribers", chanCol: "conversation_id", preserveManual: false}
)

// subscriberRow is the shared projection of one subscriber row.
type subscriberRow struct {
	ID        int64
	UserID    string
	ChannelID string
	UserName  string
	Source    string
	CreatedAt string
}

func (s subscriberStore) list() ([]subscriberRow, error) {
	if !store.ReadDBReady() {
		return nil, nil
	}
	rows, err := store.ReadDB().Query(
		`SELECT id, user_id, ` + s.chanCol + `, user_name, source, created_at
		 FROM ` + s.table + ` ORDER BY created_at ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var subs []subscriberRow
	for rows.Next() {
		var r subscriberRow
		if err := rows.Scan(&r.ID, &r.UserID, &r.ChannelID, &r.UserName, &r.Source, &r.CreatedAt); err != nil {
			return nil, err
		}
		subs = append(subs, r)
	}
	return subs, rows.Err()
}

func (s subscriberStore) upsert(userID, channelID, userName, source string) error {
	if !store.DBReady() {
		return nil
	}
	sourceExpr := "excluded.source"
	if s.preserveManual {
		sourceExpr = "CASE WHEN " + s.table + ".source = 'manual' THEN 'manual' ELSE excluded.source END"
	}
	_, err := store.WriteExec(
		`INSERT INTO `+s.table+` (user_id, `+s.chanCol+`, user_name, source)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(user_id) DO UPDATE SET
			`+s.chanCol+` = excluded.`+s.chanCol+`,
			user_name = excluded.user_name,
			source = `+sourceExpr,
		userID, channelID, userName, source,
	)
	if err != nil {
		slog.Warn(s.table+": upsert failed", "error", err, "user_id", userID)
	}
	return err
}

func (s subscriberStore) delete(userID string) error {
	if !store.DBReady() {
		return nil
	}
	result, err := store.WriteExec(`DELETE FROM `+s.table+` WHERE user_id = ?`, userID)
	if err != nil {
		return err
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// getLastSessionID returns the user's sticky target, or "" when none was
// recorded. An empty result is a normal state (never addressed a session, or a
// database from before the column existed) and the caller must fall back to
// the "/ls" hint rather than pick a session on the user's behalf.
func (s subscriberStore) getLastSessionID(userID string) (string, error) {
	if !store.ReadDBReady() {
		return "", nil
	}
	var sessionID string
	err := store.ReadDB().QueryRow(
		`SELECT last_session_id FROM `+s.table+` WHERE user_id = ?`, userID,
	).Scan(&sessionID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return sessionID, nil
}

// setLastSessionID records the user's sticky target. It is called only after a
// message was successfully routed to that session, so a failed send never
// moves the target.
//
// The row is expected to exist (UpsertSubscriber runs on every inbound
// message); a missing row is reported as an error rather than silently
// inserting a partial subscriber.
func (s subscriberStore) setLastSessionID(userID, sessionID string) error {
	return s.setColumn("last_session_id", sessionID, userID)
}

// setColumn updates one column of an existing subscriber row; a missing row is
// sql.ErrNoRows.
func (s subscriberStore) setColumn(column, value, userID string) error {
	if !store.DBReady() {
		return nil
	}
	result, err := store.WriteExec(
		`UPDATE `+s.table+` SET `+column+` = ? WHERE user_id = ?`,
		value, userID,
	)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// mergeConfigSubscribers merges config.yaml static users into the DB. Users
// from config are upserted with source='manual'. Users already in DB with
// source='manual' but no longer in config are removed.
func (s subscriberStore) mergeConfigSubscribers(users []string) {
	if !store.DBReady() {
		return
	}

	// Get existing manual subscribers
	rows, err := store.ReadDB().Query(
		`SELECT user_id FROM ` + s.table + ` WHERE source = 'manual'`,
	)
	if err != nil {
		slog.Warn(s.table+": query manual failed", "error", err)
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
		slog.Warn(s.table+": rows iteration failed", "error", err)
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
		if err := s.upsert(u, "", "", sourceManual); err != nil {
			slog.Warn(s.table+": merge upsert failed", "error", err, "user_id", u)
		}
	}

	// Remove manual subscribers no longer in config
	for _, u := range existingManual {
		if !configSet[u] {
			if _, err := store.WriteExec(`DELETE FROM `+s.table+` WHERE user_id = ? AND source = 'manual'`, u); err != nil {
				slog.Warn(s.table+": merge delete failed", "error", err, "user_id", u)
			}
		}
	}

	if len(users) > 0 {
		slog.Info(s.table+": merged config users", "count", len(users))
	}
}
