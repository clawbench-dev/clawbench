package service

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
	rows, err := dingTalkSubscriberStore.list()
	if err != nil || rows == nil {
		return nil, err
	}
	subs := make([]DingTalkSubscriber, 0, len(rows))
	for _, r := range rows {
		subs = append(subs, DingTalkSubscriber{
			ID: r.ID, UserID: r.UserID, ConversationID: r.ChannelID,
			UserName: r.UserName, Source: r.Source, CreatedAt: r.CreatedAt,
		})
	}
	return subs, nil
}

// UpsertDingTalkSubscriber inserts or updates a DingTalk subscriber.
// If the user already exists, conversation_id and user_name are updated.
func UpsertDingTalkSubscriber(userID, conversationID, userName, source string) error {
	return dingTalkSubscriberStore.upsert(userID, conversationID, userName, source)
}

// DeleteDingTalkSubscriber removes a subscriber by DingTalk userId.
func DeleteDingTalkSubscriber(userID string) error {
	return dingTalkSubscriberStore.delete(userID)
}

// GetDingTalkLastSessionID returns the session the user last addressed from
// DingTalk, or "" when none was recorded. This is the sticky target for
// messages that carry no "@{shortID}" prefix.
func GetDingTalkLastSessionID(userID string) (string, error) {
	return dingTalkSubscriberStore.getLastSessionID(userID)
}

// SetDingTalkLastSessionID records the user's sticky target.
func SetDingTalkLastSessionID(userID, sessionID string) error {
	return dingTalkSubscriberStore.setLastSessionID(userID, sessionID)
}

// MergeDingTalkConfigSubscribers merges config.yaml static users into the DB.
func MergeDingTalkConfigSubscribers(users []string) {
	dingTalkSubscriberStore.mergeConfigSubscribers(users)
}
