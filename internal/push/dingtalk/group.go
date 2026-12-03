package dingtalk

import (
	"errors"
	"log/slog"
	"sync"
	"time"

	"clawbench/internal/push/common"
)

// errNoGroupStore is returned when a group command needs the conversation-
// scoped tables but the injected DB does not expose them (a channel built
// without the group adapter). The caller reports it as a service-unavailable
// reply rather than pretending the binding took.
var errNoGroupStore = errors.New("dingtalk: group target store unavailable")

// Conversation types on an inbound ChatBot callback (the SDK's
// chatbot.BotCallbackDataModel.ConversationType, documented as
// "1：单聊 2：群聊" in DingTalk's 机器人接收消息 message-body table).
const (
	convTypeSingle = "1"
	convTypeGroup  = "2"
)

// chatScope is the routing identity of one inbound message.
//
// A group message is scoped by the whole conversation: every member who
// @mentions the bot shares the group's session, its /bind pin and its reply
// space (Qoder: 每个群聊共享同一条会话, and 群配对以整个群为范围). A single
// chat is scoped by the person. staffID stays the sender either way — it names
// the speaker and, for approvals, the one person a card may be sent to.
type chatScope struct {
	staffID        string
	conversationID string // group openConversationId; "" for a single chat
	nick           string // sender nickname
	groupName      string // group title (callback's conversationTitle)
}

func (s chatScope) isGroup() bool { return s.conversationID != "" }

// dmScope is a robot single-chat scope: the person IS the routing scope.
func dmScope(staffID string) chatScope { return chatScope{staffID: staffID} }

// cacheKey namespaces the process-local per-conversation caches (the /bind
// list) so a group and a person never share a cached list.
func (s chatScope) cacheKey() string {
	if s.isGroup() {
		return "group:" + s.conversationID
	}
	return s.staffID
}

// groupDB is the optional DB surface for conversation-scoped targets. Kept out
// of common.PushDB on purpose: Feishu and WeChat have no group-session concept,
// and their test doubles must not need no-op methods for it (same reasoning as
// bindDB in stream.go).
type groupDB interface {
	UpsertGroupTarget(conversationID, groupName string) error
	RecordGroupMember(conversationID, userID, userName string) error
	GetGroupBoundSessionID(conversationID string) (string, error)
	SetGroupBoundSessionID(conversationID, sessionID string) error
	ClearGroupBoundSessionID(conversationID string) error
	GetGroupLastSessionID(conversationID string) (string, error)
	SetGroupLastSessionID(conversationID, sessionID string) error
	// SetGroupSyncSessionID marks the one session this group is syncing with
	// the Web UI. Only an explicit @短ID writes it.
	SetGroupSyncSessionID(conversationID, sessionID string) error
	GroupsForSession(sessionID string) ([]common.GroupTargetInfo, error)
	GroupMembers(conversationID string) ([]common.SubscriberInfo, error)
}

func groupStore() groupDB {
	if db == nil {
		return nil
	}
	store, _ := db.(groupDB)
	return store
}

// groupAction runs one group-store call and reports the failure without
// breaking the turn: a group whose target could not be written simply falls
// back to the "/ls" hint on the next message, exactly like a failed per-user
// sticky write.
func groupAction(desc string, fn func(groupDB) error) {
	store := groupStore()
	if store == nil {
		slog.Debug("dingtalk: group store unavailable", "action", desc)
		return
	}
	if err := fn(store); err != nil {
		slog.Warn("dingtalk: "+desc+" failed", "error", err)
	}
}

// noteGroupMessage records the group, its title and the speaking member for one
// accepted inbound group message. Called before routing so every later step
// (/bind, the terminal push, the fallback fan-out) has its row.
func noteGroupMessage(s chatScope) {
	if !s.isGroup() {
		return
	}
	groupAction("upsert group target", func(st groupDB) error {
		return st.UpsertGroupTarget(s.conversationID, s.groupName)
	})
	groupAction("record group member", func(st groupDB) error {
		return st.RecordGroupMember(s.conversationID, s.staffID, s.nick)
	})
}

// groupTargetsForSession lists the groups whose session is this one. A nil DB
// or an unsupported adapter yields no groups, and the caller keeps the
// per-subscriber behavior.
func groupTargetsForSession(sessionID string) []common.GroupTargetInfo {
	store := groupStore()
	if store == nil || sessionID == "" {
		return nil
	}
	groups, err := store.GroupsForSession(sessionID)
	if err != nil {
		slog.Warn("dingtalk: group targets lookup failed", "error", err, "session_id", sessionID)
		return nil
	}
	return groups
}

// sessionPushGroups returns the chats a turn's own session-scoped replies
// (terminal push, question cards, approval cards) must reach. It prefers the
// wide lookup (sync ∪ bound ∪ last) so a group that started a turn through
// /bind or a sticky target still gets that turn's reply; the origin group is
// always added for adapters that only expose the sync marker. Mirroring
// desktop input is a different, sync-only path (groupTargetsForSession).
func sessionPushGroups(sessionID string) []common.GroupTargetInfo {
	var groups []common.GroupTargetInfo
	if store, ok := db.(pushTargetsDB); ok && sessionID != "" {
		found, err := store.GetPushGroupsForSession(sessionID)
		if err != nil {
			slog.Warn("dingtalk: push group targets lookup failed", "error", err, "session_id", sessionID)
		} else {
			groups = found
		}
	} else {
		groups = groupTargetsForSession(sessionID)
	}
	if sessionID == "" {
		return groups
	}
	origin := turnOriginFor(sessionID)
	if origin == nil || !origin.isGroup() {
		return groups
	}
	for _, g := range groups {
		if g.ConversationID == origin.conversationID {
			return groups
		}
	}
	return append(groups, common.GroupTargetInfo{
		ConversationID: origin.conversationID,
		GroupName:      origin.groupName,
	})
}

// groupMembers lists the members seen speaking in one group, used only as the
// private-send fallback when the group send itself failed.
func groupMembers(conversationID string) []common.SubscriberInfo {
	store := groupStore()
	if store == nil || conversationID == "" {
		return nil
	}
	members, err := store.GroupMembers(conversationID)
	if err != nil {
		slog.Warn("dingtalk: group members lookup failed", "error", err, "conversation_id", conversationID)
		return nil
	}
	return members
}

// turnOrigin remembers who started a session's current turn and from which
// chat, so the notifications it produces (streaming card, ask card, approval
// card) land back in that chat. Process-local by design: a turn never outlives
// the server that started it, and a stale entry only routes a later turn's
// card to the chat that last originated one — still a participant of this
// session, never a stranger.
type turnOrigin struct {
	sc chatScope
	at time.Time
}

// turnOriginTTL bounds how long an origin may explain a notification. Qoder
// keeps a turn's route for 24h (interactionRoutes), and a real agent turn can
// run for hours: expiring early would strand the closing card and the group
// push of a long turn in the asker's single chat. A card arriving for an
// unrelated turn in the same session still falls back to single-chat behaviour.
const turnOriginTTL = 24 * time.Hour

var turnOrigins sync.Map // sessionID -> *turnOrigin

func setTurnOrigin(sessionID string, sc chatScope) {
	if sessionID == "" {
		return
	}
	turnOrigins.Store(sessionID, &turnOrigin{sc: sc, at: time.Now()})
}

// turnOriginFor returns the live scope of the session's current turn, or nil.
// The returned value is a copy: later turns replace the stored entry without
// mutating anything a notification is already working from.
func turnOriginFor(sessionID string) *chatScope {
	v, ok := turnOrigins.Load(sessionID)
	if !ok {
		return nil
	}
	o, _ := v.(*turnOrigin)
	if o == nil || time.Since(o.at) > turnOriginTTL {
		turnOrigins.Delete(sessionID)
		return nil
	}
	sc := o.sc
	return &sc
}

// groupTurnOf reports the group conversation the session's current turn came
// from, plus its requester. Both are empty for a single-chat (or unknown) turn.
func groupTurnOf(sessionID string) (conversationID, requesterID string) {
	sc := turnOriginFor(sessionID)
	if sc == nil || sc.conversationID == "" {
		// A single-chat turn has no group conversation; returning both empty
		// keeps callers from treating its sender as a group requester.
		return "", ""
	}
	return sc.conversationID, sc.staffID
}
