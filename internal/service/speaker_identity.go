package service

import (
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// SpeakerIdentity is the display identity of one message speaker: enough to
// render an AgentIcon (backend + optional custom avatar) plus a name. It is the
// wire shape shared by the conversation-index, share-selection and share-payload
// endpoints so the frontend can resolve a message's icon the same way everywhere.
//
// Avatar is an SVG string (a member's own snapshot when present, otherwise the
// agent's model.Agent.Avatar), NOT a data URI.
// It is carried on every path: the public share payload embeds it because the
// anonymous viewer has no other way to resolve a speaker's icon (it cannot call
// the authenticated /api/agents). It is resolved on every request from the live
// agent registry and member rows — nothing is frozen.
type SpeakerIdentity struct {
	Name    string `json:"name,omitempty"`
	Backend string `json:"backend"`
	Avatar  string `json:"avatar,omitempty"`
	// AgentName is the underlying REAL agent's display name, set whenever the
	// member's display name differs from the live agent name (e.g. an
	// auto-derived pool name or "<base> <n>"). The UI shows it after the
	// nickname so the reader knows which agent is speaking. Empty when it equals
	// Name (no disclosure needed) or the agent is gone.
	AgentName string `json:"agentName,omitempty"`
}

// ResolveSessionSpeakers resolves a session's speaker identities ONCE, so each
// endpoint can ship them alongside its messages without an N+1 lookup:
//
//   - sessionAgent: the identity of the SESSION's own agent. Used for ordinary
//     single-agent messages, whose chat_history.agent_id is empty.
//   - speakers: member-row-id → identity, for a GROUP session only. A group
//     message's chat_history.agent_id is the SPEAKER's member row id (NOT a real
//     agent id), so it is resolved through this map.
//
// Every identity always carries the speaker's custom avatar: the public viewer
// cannot reach the authenticated agent endpoints, so the payload is the only
// place it can come from.
//
// Either return value may be nil: sessionAgent when the session is unknown,
// speakers when the session is not a group (or has no members). Callers treat a
// nil/missing entry as "no identity" and fall back to a generic icon.
//
// Archived sessions resolve to nil here (GetSessionFullInfo excludes them). The
// public share builder must use resolveSessionSpeakersWithInfo instead, because
// a share outlives archiving.
func ResolveSessionSpeakers(sessionID string) (*SpeakerIdentity, map[string]SpeakerIdentity) {
	return resolveSessionSpeakersWithInfo(store.GetSessionFullInfo(sessionID), sessionID)
}

// resolveSessionSpeakersWithInfo is the shared body. Callers that must accept an
// archived session pass the result of GetSessionFullInfoAny.
func resolveSessionSpeakersWithInfo(info *store.SessionInfo, sessionID string) (*SpeakerIdentity, map[string]SpeakerIdentity) {
	if info == nil {
		return nil, nil
	}
	sessionAgent := speakerFromAgent(info.AgentID, info.Backend, info.Title)

	if GetSessionType(sessionID) != groupSessionType {
		return &sessionAgent, nil
	}

	// Group: map each member row id to its identity. REMOVED and DISABLED members
	// are included on purpose — their past speech is still in the timeline and
	// must keep resolving to their own icon, not the host's.
	members, err := ListGroupMembersIncludingRemoved(sessionID)
	if err != nil || len(members) == 0 {
		return &sessionAgent, nil
	}
	speakers := make(map[string]SpeakerIdentity, len(members))
	for _, m := range members {
		speakers[m.ID] = speakerFromMember(m)
	}
	return &sessionAgent, speakers
}

// speakerFromMember builds a member's SpeakerIdentity. Unlike speakerFromAgent,
// the member's stored name (agent_name) is AUTHORITATIVE and is never overridden
// by the live agents.name: a member's name is a snapshot taken when it joined
// the group, so renaming the agent must not rewrite past speech, and duplicate
// instances of one agent (each with its own name) must stay distinguishable.
// The backend still comes from the agent registry. When the live agent name
// differs from the stored member name, it is carried as AgentName so the UI can
// disclose the real agent behind an auto-derived nickname.
//
// The custom avatar prefers the member's OWN snapshot (m.Avatar) even after the
// underlying agent has been deleted: the member row is kept for history
// attribution, and its avatar is the only surviving copy. The agent's shared
// avatar is only a fallback for members created before per-member avatars
// existed.
func speakerFromMember(m GroupMember) SpeakerIdentity {
	s := SpeakerIdentity{Backend: m.Backend, Name: m.Name, Avatar: m.Avatar}
	if a := model.GetAgent(m.AgentID); a != nil {
		if a.Backend != "" {
			s.Backend = a.Backend
		}
		if a.Name != "" && a.Name != m.Name {
			s.AgentName = a.Name
		}
		if s.Avatar == "" {
			s.Avatar = a.Avatar
		}
	}
	return s
}

// speakerFromAgent builds a SpeakerIdentity from an agent id, falling back to the
// provided backend/name when the agent is not (or no longer) in the registry.
// The agent's custom avatar is always carried.
//
// This is used for a SESSION's own agent (single-agent replies and the group
// row's identity), where the live agent name is correct. Member rows must use
// speakerFromMember instead, which treats the stored name as authoritative.
func speakerFromAgent(agentID, backend, fallbackName string) SpeakerIdentity {
	s := SpeakerIdentity{Backend: backend, Name: fallbackName}
	if a := model.GetAgent(agentID); a != nil {
		if a.Name != "" {
			s.Name = a.Name
		}
		if a.Backend != "" {
			s.Backend = a.Backend
		}
		s.Avatar = a.Avatar
	}
	return s
}
