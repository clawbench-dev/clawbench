package service

import (
	"database/sql"
	"log/slog"

	"clawbench/internal/push/common"
	"clawbench/internal/store"
)

// DingTalk group chats are scoped by conversation, not by person: every member
// who @mentions the bot talks into the SAME ClawBench session (Qoder's
// contract — "每个群聊共享同一条会话，群成员的消息会进入共同上下文"). The
// per-user columns on dingtalk_subscribers cannot express that, and reusing
// them would make a group look like a DM-able subscriber, so group targets and
// the members seen speaking in them live in their own tables.
//
// All getters treat "no row" as the empty string, never an error: an
// unrecorded target is the normal state for a group that never completed a
// turn, and the caller must fall back to the "/ls" hint rather than fail.

// UpsertDingTalkGroupTarget records (or refreshes) one group conversation.
// Called on every accepted inbound group message so a group that gets its first
// @mention has a row the sticky/bound writes can then update.
func UpsertDingTalkGroupTarget(conversationID, groupName string) error {
	if conversationID == "" || !store.DBReady() {
		return nil
	}
	_, err := store.WriteExec(
		`INSERT INTO dingtalk_group_targets (conversation_id, group_name, updated_at)
		 VALUES (?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(conversation_id) DO UPDATE SET
			group_name = CASE WHEN excluded.group_name = '' THEN dingtalk_group_targets.group_name
				ELSE excluded.group_name END,
			updated_at = CURRENT_TIMESTAMP`,
		conversationID, groupName,
	)
	if err != nil {
		slog.Warn("dingtalk_groups: upsert target failed", "error", err, "conversation_id", conversationID)
	}
	return err
}

// RecordDingTalkGroupMember notes that one staff id spoke in one group. The
// bot has no group-membership API without an extra scope, so the observable
// member set is exactly "who has @mentioned the bot here"; it is what the
// per-member private-send fallback and card attribution read.
func RecordDingTalkGroupMember(conversationID, userID, userName string) error {
	if conversationID == "" || userID == "" || !store.DBReady() {
		return nil
	}
	_, err := store.WriteExec(
		`INSERT INTO dingtalk_group_members (conversation_id, user_id, user_name, updated_at)
		 VALUES (?, ?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(conversation_id, user_id) DO UPDATE SET
			user_name = CASE WHEN excluded.user_name = '' THEN dingtalk_group_members.user_name
				ELSE excluded.user_name END,
			updated_at = CURRENT_TIMESTAMP`,
		conversationID, userID, userName,
	)
	if err != nil {
		slog.Warn("dingtalk_groups: record member failed", "error", err,
			"conversation_id", conversationID, "user_id", userID)
	}
	return err
}

// GetDingTalkGroupLastSessionID returns the session the group last addressed.
func GetDingTalkGroupLastSessionID(conversationID string) (string, error) {
	return queryDingTalkGroupSession("last_session_id", conversationID)
}

// SetDingTalkGroupLastSessionID records the group's sticky target. The row must
// exist (UpsertDingTalkGroupTarget runs before routing); a missing row is
// reported instead of inserting a partial one, mirroring
// SetDingTalkLastSessionID.
func SetDingTalkGroupLastSessionID(conversationID, sessionID string) error {
	return updateDingTalkGroupSession("last_session_id", conversationID, sessionID)
}

// GetDingTalkGroupBoundSessionID returns the session the group pinned with
// /bind. A group binding covers the whole group, so one member's /bind moves
// everyone's default target — the Qoder pairing semantics.
func GetDingTalkGroupBoundSessionID(conversationID string) (string, error) {
	return queryDingTalkGroupSession("bound_session_id", conversationID)
}

// SetDingTalkGroupBoundSessionID pins a session for the whole group.
func SetDingTalkGroupBoundSessionID(conversationID, sessionID string) error {
	return updateDingTalkGroupSession("bound_session_id", conversationID, sessionID)
}

// ClearDingTalkGroupBoundSessionID drops the group's pin; the sticky target
// stays, so /unbind leaves the group on the session it was just using.
func ClearDingTalkGroupBoundSessionID(conversationID string) error {
	if conversationID == "" || !store.DBReady() {
		return nil
	}
	_, err := store.WriteExec(
		`UPDATE dingtalk_group_targets SET bound_session_id = '' WHERE conversation_id = ?`,
		conversationID,
	)
	return err
}

// queryDingTalkGroupSession reads one session-id column of one group row.
// column is a fixed literal from the callers below, never user input.
func queryDingTalkGroupSession(column, conversationID string) (string, error) {
	if conversationID == "" || !store.ReadDBReady() {
		return "", nil
	}
	var sessionID string
	err := store.ReadDB().QueryRow(
		`SELECT `+column+` FROM dingtalk_group_targets WHERE conversation_id = ?`, conversationID,
	).Scan(&sessionID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return sessionID, nil
}

// updateDingTalkGroupSession writes one session-id column of one group row.
func updateDingTalkGroupSession(column, conversationID, sessionID string) error {
	if conversationID == "" || !store.DBReady() {
		return nil
	}
	result, err := store.WriteExec(
		`UPDATE dingtalk_group_targets SET `+column+` = ?, updated_at = CURRENT_TIMESTAMP
		 WHERE conversation_id = ?`, sessionID, conversationID,
	)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// SetDingTalkGroupSyncSessionID pins the one session a group is syncing with
// the Web/desktop UI. Only an explicit "@{shortID}" message sets it; a new @
// replaces the old one, so one group syncs one session at a time.
func SetDingTalkGroupSyncSessionID(conversationID, sessionID string) error {
	return updateDingTalkGroupSession("sync_session_id", conversationID, sessionID)
}

// GetDingTalkGroupsForSession lists the groups currently syncing sessionID
// (the last session each explicitly addressed with @短ID). Their turn results
// go to the group chat itself (one shared reply), never as one private message
// per member.
func GetDingTalkGroupsForSession(sessionID string) ([]common.GroupTargetInfo, error) {
	if !store.ReadDBReady() || sessionID == "" {
		return nil, nil
	}
	rows, err := store.ReadDB().Query(
		`SELECT conversation_id, group_name FROM dingtalk_group_targets
		 WHERE sync_session_id = ?
		 ORDER BY updated_at ASC`, sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var groups []common.GroupTargetInfo
	for rows.Next() {
		var g common.GroupTargetInfo
		if err := rows.Scan(&g.ConversationID, &g.GroupName); err != nil {
			return nil, err
		}
		groups = append(groups, g)
	}
	return groups, rows.Err()
}

// GetDingTalkPushGroupsForSession lists the groups that own sessionID for
// push purposes: the explicit @ sync marker, the /bind pin, or the sticky
// target. It is wider than GetDingTalkGroupsForSession (sync-only, used by the
// desktop-input mirror) because a group that started a turn must receive that
// turn's reply and cards even when it never set the mirror marker.
func GetDingTalkPushGroupsForSession(sessionID string) ([]common.GroupTargetInfo, error) {
	if !store.ReadDBReady() || sessionID == "" {
		return nil, nil
	}
	rows, err := store.ReadDB().Query(
		`SELECT conversation_id, group_name FROM dingtalk_group_targets
		 WHERE sync_session_id = ? OR bound_session_id = ? OR last_session_id = ?
		 ORDER BY updated_at ASC`, sessionID, sessionID, sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var groups []common.GroupTargetInfo
	for rows.Next() {
		var g common.GroupTargetInfo
		if err := rows.Scan(&g.ConversationID, &g.GroupName); err != nil {
			return nil, err
		}
		groups = append(groups, g)
	}
	return groups, rows.Err()
}

// GetDingTalkGroupMembers lists the members seen speaking in one group. The
// result reuses SubscriberInfo (UserID + UserName) because the only consumer is
// the per-member private-send fallback, which needs exactly those two fields.
func GetDingTalkGroupMembers(conversationID string) ([]common.SubscriberInfo, error) {
	if !store.ReadDBReady() || conversationID == "" {
		return nil, nil
	}
	rows, err := store.ReadDB().Query(
		`SELECT user_id, user_name FROM dingtalk_group_members
		 WHERE conversation_id = ? ORDER BY updated_at ASC`, conversationID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var members []common.SubscriberInfo
	for rows.Next() {
		var m common.SubscriberInfo
		if err := rows.Scan(&m.UserID, &m.UserName); err != nil {
			return nil, err
		}
		m.ConversationID = conversationID
		members = append(members, m)
	}
	return members, rows.Err()
}
