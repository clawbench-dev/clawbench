package dingtalk

// chatTarget is one routable DingTalk chat: the robot single-chat with a person
// (userID is a staffId), or a whole group conversation (conversationID is the
// openConversationId from the inbound callback).
//
// Every outbound half of a turn resolves to one of these — the text push, the
// interactive card space, the streamed AI card and the file reply — so a group
// turn's answer lands in the group instead of leaking one private message per
// member. The two recipient fields are mutually exclusive by construction: a
// group scope still carries the requester's staffID (used for the delivery
// ledger and, for approvals, for the one person allowed to act), but a group
// target always sends to the conversation.
type chatTarget struct {
	userID         string
	conversationID string
}

// targetOf is the reply target of one inbound message's scope.
func targetOf(s chatScope) chatTarget {
	return chatTarget{userID: s.staffID, conversationID: s.conversationID}
}

// userTarget is a robot single-chat target.
func userTarget(userID string) chatTarget {
	return chatTarget{userID: userID}
}

func (t chatTarget) isGroup() bool { return t.conversationID != "" }

// openSpaceID renders the interactive-card space address of this target.
//
// A robot single-chat uses IM_ROBOT.<staffId> with imRobotOpenDeliverModel; a
// group uses IM_GROUP.<openConversationId> with imGroupOpenDeliverModel. That
// pairing is what the official Qoder plugin builds for its two chat kinds
// (im/channel.mjs:75843-75854: spaceType = direct ? "IM_ROBOT" : "IM_GROUP").
func (t chatTarget) openSpaceID() string {
	if t.isGroup() {
		return "dtv1.card//IM_GROUP." + t.conversationID
	}
	return "dtv1.card//IM_ROBOT." + t.userID
}
