package service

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
	rows, err := feishuSubscriberStore.list()
	if err != nil || rows == nil {
		return nil, err
	}
	subs := make([]FeishuSubscriber, 0, len(rows))
	for _, r := range rows {
		subs = append(subs, FeishuSubscriber{
			ID: r.ID, UserID: r.UserID, ChatID: r.ChannelID,
			UserName: r.UserName, Source: r.Source, CreatedAt: r.CreatedAt,
		})
	}
	return subs, nil
}

// UpsertFeishuSubscriber inserts or updates a Feishu subscriber.
// If the user already exists, chat_id and user_name are updated.
func UpsertFeishuSubscriber(userID, chatID, userName, source string) error {
	return feishuSubscriberStore.upsert(userID, chatID, userName, source)
}

// DeleteFeishuSubscriber removes a subscriber by Feishu open_id.
func DeleteFeishuSubscriber(userID string) error {
	return feishuSubscriberStore.delete(userID)
}

// GetFeishuLastSessionID returns the session the user last addressed from
// Feishu, or "" when none was recorded. This is the sticky target for messages
// that carry no "@{shortID}" prefix.
func GetFeishuLastSessionID(userID string) (string, error) {
	return feishuSubscriberStore.getLastSessionID(userID)
}

// SetFeishuLastSessionID records the user's sticky target.
func SetFeishuLastSessionID(userID, sessionID string) error {
	return feishuSubscriberStore.setLastSessionID(userID, sessionID)
}

// MergeFeishuConfigSubscribers merges config.yaml static users into the DB.
func MergeFeishuConfigSubscribers(users []string) {
	feishuSubscriberStore.mergeConfigSubscribers(users)
}
