package service

import (
	"clawbench/internal/store"
)

// WeChatSubscriber represents a personal-WeChat (iLink Bot) user subscribed to
// push notifications.
type WeChatSubscriber struct {
	ID        int64  `json:"id"`
	UserID    string `json:"user_id"`
	UserName  string `json:"user_name"`
	Source    string `json:"source"` // always "stream": WeChat has no manual subscribers
	CreatedAt string `json:"created_at"`
	// ContextToken is the per-user reply token the platform mints on an inbound
	// message. WeChat refuses an outbound message without it, so it is
	// persisted here rather than left to the SDK's process-local cache.
	ContextToken string `json:"-"`
}

// GetWeChatSubscribers returns all subscribed WeChat users, including their
// context tokens (needed for outbound push after a restart).
func GetWeChatSubscribers() ([]WeChatSubscriber, error) {
	rows, err := weChatSubscriberStore.list()
	if err != nil || rows == nil {
		return nil, err
	}
	subs := make([]WeChatSubscriber, 0, len(rows))
	for _, r := range rows {
		subs = append(subs, WeChatSubscriber{
			ID: r.ID, UserID: r.UserID, UserName: r.UserName, Source: r.Source, CreatedAt: r.CreatedAt,
		})
	}
	// The context token is WeChat-only and read separately so the shared row
	// projection stays free of a column the other channels do not have.
	tokens, err := weChatContextTokens()
	if err != nil {
		return nil, err
	}
	for i := range subs {
		subs[i].ContextToken = tokens[subs[i].UserID]
	}
	return subs, nil
}

// weChatContextTokens reads the per-user reply tokens keyed by user_id.
func weChatContextTokens() (map[string]string, error) {
	rows, err := store.ReadDB().Query(`SELECT user_id, context_token FROM wechat_subscribers`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	tokens := map[string]string{}
	for rows.Next() {
		var uid, tok string
		if err := rows.Scan(&uid, &tok); err != nil {
			return nil, err
		}
		tokens[uid] = tok
	}
	return tokens, rows.Err()
}

// UpsertWeChatSubscriber inserts or updates a WeChat subscriber.
//
// The upsert clause deliberately does NOT touch context_token: this runs on
// every inbound message, and a concurrent SetWeChatContextToken must not be
// blanked by it. context_token is written only by SetWeChatContextToken.
func UpsertWeChatSubscriber(userID, conversationID, userName, source string) error {
	return weChatSubscriberStore.upsert(userID, conversationID, userName, source)
}

// DeleteWeChatSubscriber removes a subscriber by WeChat user id.
func DeleteWeChatSubscriber(userID string) error {
	return weChatSubscriberStore.delete(userID)
}

// GetWeChatLastSessionID returns the session the user last addressed from
// WeChat, or "" when none was recorded. This is the sticky target for messages
// that carry no "@{shortID}" prefix.
func GetWeChatLastSessionID(userID string) (string, error) {
	return weChatSubscriberStore.getLastSessionID(userID)
}

// SetWeChatLastSessionID records the user's sticky target. It is called only
// after a message was successfully routed to that session, so a failed send
// never moves the target.
func SetWeChatLastSessionID(userID, sessionID string) error {
	return weChatSubscriberStore.setLastSessionID(userID, sessionID)
}

// SetWeChatContextToken stores the reply token from the user's latest inbound
// message. Persisting it is what keeps outbound push working across a server
// restart; the SDK's own cache is process-local.
//
// The row is expected to exist (UpsertSubscriber runs on every inbound
// message, before this). A missing row is reported as an error rather than
// silently inserting a partial subscriber.
func SetWeChatContextToken(userID, token string) error {
	return weChatSubscriberStore.setColumn("context_token", token, userID)
}

// ClearWeChatContextTokens blanks every stored reply token. Called on logout:
// context tokens are scoped to the bot account that received them, so they are
// useless (and misleading) once a different account logs in.
//
// Subscriber rows are kept on purpose — their last_session_id is a user
// preference that survives a re-login of the same bot.
func ClearWeChatContextTokens() error {
	if !store.DBReady() {
		return nil
	}
	_, err := store.WriteExec(`UPDATE wechat_subscribers SET context_token = ''`)
	return err
}
