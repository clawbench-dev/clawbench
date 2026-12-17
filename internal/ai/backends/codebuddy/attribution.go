package codebuddy

import "clawbench/internal/ai"

// Agent Teams attribution.
//
// CodeBuddy exposes multi-agent teams over ACP without adding any method: team
// state rides on the standard session_info_update notification, and member
// content rides on the standard content/tool notifications. Both are marked
// with private _meta keys (docs/dev/codebuddy_acp_team_integration.md, verified
// against a real `codebuddy --acp` process):
//
//	team state      session_info_update._meta["codebuddy.ai/teamUpdate"]
//	member content  any frame._meta["codebuddy.ai/memberEvent"] = "<member name>"
//	member spawn    tool_call._meta["codebuddy.ai/memberName"] + ".../subagentType"
//
// The critical difference from ordinary sub-agents: member frames carry NO
// `codebuddy.ai/parentToolCallId`. The shared grouping keys entirely on that
// field, so it cannot route member content. The only join key the wire offers is
// the member NAME, which appears on both the Agent spawn tool_call and every
// member content frame. NoteMemberSpawn records name → spawn call id; the hook
// below backfills the parent link from it.

const (
	// metaKeyAgentColor carries the member's display color on a permission
	// request's toolCall._meta.
	metaKeyAgentColor = "codebuddy.ai/agentColor"
	// metaKeyIsTeamMember marks a permission request as coming from a team
	// member.
	metaKeyIsTeamMember = "codebuddy.ai/isTeamMember"
)

// FrameAttribution resolves a frame's team member, its color and the Agent
// card it belongs under.
//
// Content frames carry `memberEvent`; the Agent spawn frame that HOSTS a
// member's timeline carries `memberName` instead, so both are read — that is
// what lets the Agent card itself be attributed to its member and colored with
// the member's own color.
func FrameAttribution(conn *ai.ACPConn, meta map[string]any) *ai.FrameAttribution {
	if len(meta) == 0 {
		return nil
	}
	parent := ai.ExtractParentToolCallIDForHook(meta)
	name, parent := frameMember(conn, meta, parent)
	if name == "" && parent == "" {
		return nil
	}
	return &ai.FrameAttribution{
		MemberName:       name,
		MemberColor:      frameMemberColor(conn, name),
		ParentToolCallID: parent,
	}
}

// frameMember resolves which team member a frame belongs to, and the parent
// link that identifies it.
//
// Two shapes are read, in order: the member's own content frame (`memberEvent`),
// then the spawn frame that hosts its timeline (`memberName`). The parent link
// is filled in from the member's spawn card when the frame carries none, and a
// replayed member frame that lost its event is resolved back from that link.
func frameMember(conn *ai.ACPConn, meta map[string]any, parent string) (name, resolvedParent string) {
	name = ai.MetaString(meta[metaKeyMemberEvent])
	if name == "" {
		// Not member content. Fall back to the spawn-frame shape so the Agent
		// card that hosts a member reads as that member.
		name = ai.MetaString(meta[metaKeyMemberName])
	}
	// The standard parent link wins when present (ordinary sub-agent content);
	// only member frames, which carry no link, need the name join.
	if parent == "" && name != "" && conn != nil {
		parent = conn.MemberToolCallID(name)
	}
	// Reverse join: a resumed session's replayed member frames can keep the
	// parent link while losing `memberEvent`, leaving the block attributed to
	// the right Agent card but with NO member name. The frontend's member
	// grouping keys on the name, so such a block rendered flat in the lead's
	// timeline (36 text blocks in one real message). The link is the id of the
	// member's own spawn card, so it identifies the member just as well.
	if name == "" && parent != "" && conn != nil {
		name = conn.MemberNameForToolCallID(parent)
	}
	return name, parent
}

// frameMemberColor returns the member's own color, or "" when the frame names
// no member (or the team state is not cached yet).
func frameMemberColor(conn *ai.ACPConn, name string) string {
	if name == "" || conn == nil {
		return ""
	}
	state := conn.GetCachedTeamState()
	if state == nil {
		return ""
	}
	for _, m := range state.Members {
		if m.Name == name {
			return m.Color
		}
	}
	return ""
}

// PermissionMemberAttribution reads the Agent Team attribution CodeBuddy stamps
// on a requestPermission's toolCall._meta. Returns nil when the request is not
// from a team member.
//
// Observed shape (verified on the wire, §1.5):
//
//	{"codebuddy.ai/isTeamMember": true,
//	 "codebuddy.ai/memberName": "probe-perm",
//	 "codebuddy.ai/agentColor": "blue",
//	 "codebuddy.ai/toolName": "Bash"}
func PermissionMemberAttribution(meta map[string]any) map[string]any {
	if len(meta) == 0 {
		return nil
	}
	isMember, _ := meta[metaKeyIsTeamMember].(bool)
	name := ai.MetaString(meta[metaKeyMemberName])
	if !isMember || name == "" {
		return nil
	}
	out := map[string]any{"name": name}
	if color := ai.MetaString(meta[metaKeyAgentColor]); color != "" {
		out["color"] = color
	}
	return out
}
