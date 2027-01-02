package ai

import (
	"encoding/json"
	"sync"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/model"
)

// ACPBehavior is a backend's set of ACP event-mapping hooks.
//
// Everything here is OPTIONAL: a nil field falls back to the generic
// implementation in this package (parseGenericACPToolCall, extractGenericMeta,
// the best-effort parent-link decoder, …). A backend that speaks plain ACP
// declares nothing and still works; a backend with a private wire shape
// implements only the hooks it needs, in its own sub-package.
//
// Why function fields instead of an interface: the hooks are independent and
// most backends need none of them. An interface would force every backend to
// embed a no-op base struct just to satisfy the type, and adding a hook would
// break every implementation. Fields are additive.
//
// The type lives here rather than in internal/ai/backends because every
// signature mentions types owned by this package (ToolCall, MetaExtraction,
// ACPConn, StreamEvent); putting it in backends would force those types out
// through a second layer for no benefit.
type ACPBehavior struct {
	// ClientCapabilitiesMeta returns the adapter-specific ACP client extensions
	// to advertise in the Initialize request, or nil.
	//
	// This is a REQUEST-TIME client declaration, like the AIR block in
	// buildInitializeRequest: ACP Initialize is one round-trip, and the agent's
	// agentCapabilities/agentInfo only arrive in the RESPONSE, after the request
	// has been sent. There is therefore no negotiation result to consult when
	// building the request. To avoid foisting an extension on an adapter that
	// will not understand it, the hook takes the agent so the backend can scope
	// it to the adapter it actually ships (codex sends terminal_output_delta
	// only for codex-acp, not for an arbitrary command configured under its
	// backend id). The core never names a backend; it just merges what the hook
	// returns.
	ClientCapabilitiesMeta func(agent *model.Agent) acp.Meta

	// ParseToolCall maps an opening tool_call frame to a ToolCall.
	ParseToolCall func(tc acp.SessionUpdateToolCall) *ToolCall

	// ParseToolCallUpdate maps a tool_call_update frame to a ToolCall.
	ParseToolCallUpdate func(tcu acp.SessionToolCallUpdate) *ToolCall

	// CanonicalToolInput maps a raw tool input to the canonical tool name and
	// fields, recognizing the tool by its arguments alone; ok=false leaves the
	// caller's values in place. It serves the two readers that have no full
	// tool_call frame: approval requests and records stored before the backend
	// had its own parser (see PresentStoredToolCall).
	CanonicalToolInput func(raw json.RawMessage) (name string, input json.RawMessage, ok bool)

	// ResolveToolOutput replaces an output that only points at the real result
	// with that result. Anything else is returned unchanged.
	ResolveToolOutput func(output string) string

	// NewToolOutputMerger creates a normalizer for a single ordered stream
	// (a LoadSession replay, or a test harness that feeds one session). It
	// resets its state on user_message_chunk.
	NewToolOutputMerger func() ToolOutputMerger

	// NewSessionToolOutputMerger creates a normalizer SHARED across every
	// session on a pooled connection. It MUST key its state per ACP session
	// id: one connection serves several sessions at once and tool call ids
	// are only unique within a session. StartTurn is called at a real turn
	// boundary for that session. When nil, the per-stream merger is wrapped
	// in a per-session table (see newSessionToolOutputMerger), which keeps
	// the same session-isolation guarantee for adapters that only implement
	// NewToolOutputMerger.
	NewSessionToolOutputMerger func() SessionToolOutputMerger

	// ExtractMeta reads the backend's private _meta usage/quota/trace payload.
	ExtractMeta func(meta map[string]any) *MetaExtraction

	// ParentToolCallID returns the id of the tool call that spawned the
	// sub-agent which produced this frame, or "" for top-level content.
	ParentToolCallID func(meta map[string]any) string

	// OnToolCall runs for every non-wrapper tool_call frame, before the
	// thinking_done event is emitted. Used to record state that later frames
	// need (e.g. CodeBuddy's team member → spawn-call mapping).
	OnToolCall func(conn *ACPConn, tc *acp.SessionUpdateToolCall)

	// OnToolCallUpdate runs for every tool_call_update frame, before the
	// debouncer. Used to bridge a private checklist format into plan_update
	// (CodeBuddy task tools, OpenCode todowrite).
	OnToolCallUpdate func(conn *ACPConn, ch chan<- StreamEvent, tcu acp.SessionToolCallUpdate)

	// OnSessionInfoUpdate runs for every session_info_update frame. CodeBuddy
	// carries its Agent Teams state in this standard notification's _meta.
	OnSessionInfoUpdate func(conn *ACPConn, ch chan<- StreamEvent, meta map[string]any)

	// IsChildSessionUpdate reports whether a frame was projected from a
	// sub-agent's own session into the parent's stream (OpenCode v2). Such
	// frames carry no parent link and are dropped unless one was resolved.
	IsChildSessionUpdate func(meta map[string]any) bool

	// RefusalDetail reads the agent's own explanation out of a
	// stopReason=refusal PromptResponse._meta.
	//
	// A refusal carries no content, and the JSON-RPC code is usually a generic
	// placeholder (-32603 Internal error) that explains nothing. Backends that
	// stash the real cause somewhere in _meta return it here; the shared code
	// then puts it in the warning event instead of the useless code. nil (or an
	// empty return) falls back to the generic refusal copy.
	RefusalDetail func(meta map[string]any) string

	// CostFieldCarriesCredit reports that this backend repurposes the
	// ACP-standard usage_update.cost field to carry a CREDIT amount instead of
	// a monetary cost.
	//
	// The amount is still real billing (it is kept as
	// MetaExtraction.CostCredit), but persisting it as chat_metadata.cost_usd
	// would inflate the cost statistics with a unit-less number. CodeBuddy is
	// the only backend that does this today; every other agent reports money.
	//
	// A field rather than a backend-id comparison in the core: the fact belongs
	// to the backend that ships the shape, and the core should not have to learn
	// a new id to interpret its own wire format.
	CostFieldCarriesCredit bool

	// FrameAttribution resolves which sub-agent or team member produced a frame.
	//
	// Everything the shared event loop needs to attribute one frame — the member
	// name, its display color and the parent tool call it belongs under — comes
	// from here in ONE call. Before this hook, the loop asked three separate
	// package functions on every branch (content / thinking / tool call), and
	// each of them carried a private _meta key from one backend. A backend that
	// speaks plain ACP declares nothing and its frames stay top-level.
	//
	// A nil return means "no attribution": the frame belongs to the top level.
	// conn is passed because attribution needs state accumulated earlier in the
	// turn (the roster for colors, the member→spawn-call join) — that state
	// lives on the connection, and the hook runs on the notification goroutine,
	// so it must only touch leaf-locked accessors (GetCachedTeamState,
	// MemberToolCallID).
	AttributeFrame func(conn *ACPConn, meta map[string]any) *FrameAttribution

	// IsCompactionMeta reports whether a frame's _meta announces a context
	// compaction. The shared loop latches on it so the system prompt is
	// re-injected after the context is rewritten.
	IsCompactionMeta func(meta map[string]any) bool

	// IsCompactionCancelledMeta reports whether a frame's _meta announces a
	// compaction that did NOT go through (cancelled, or the token limit was
	// hit). The agent keeps the original history in both cases, so a pending
	// report from the same attempt must be cleared rather than delivered.
	IsCompactionCancelledMeta func(meta map[string]any) bool

	// SteerBoundaryID returns the client user-message id a frame echoes for a
	// mid-turn injection, or "" when the frame is something else.
	//
	// The shared loop compares the returned id against the ids THIS host issued
	// (conn.claimPendingSteerID) and emits a boundary event on a match. Reading
	// the id is the backend's business (the key it stamps is private); deciding
	// whether the id is ours is the core's.
	SteerBoundaryID func(meta map[string]any) string

	// PermissionMemberAttribution extracts the team-member attribution a backend
	// stamps on a requestPermission's toolCall._meta, as
	// {"name": "...", "color": "..."} (color optional), or nil when the request
	// is not from a member.
	//
	// The shared permission path puts the result on the approval card so
	// concurrent members' requests are distinguishable. Reading the shape is the
	// backend's business; the shared code only forwards what it gets.
	PermissionMemberAttribution func(meta map[string]any) map[string]any

	// IsReplayedTurnMeta reports whether a notification's _meta belongs to the
	// previous, already-completed turn rather than the current one.
	//
	// CodeBuddy re-emits the tail of the previous turn when an ACP session is
	// reused across prompts (stale agent_message_chunk text and stale
	// usage_update trace identity), so the core needs a way to recognize that.
	// Declaring the hook (rather than comparing ids in the core) keeps "which
	// backends can be compared across turns" a fact of the backend: other
	// backends' requestIds are not comparable, and their genuine chunks could
	// share an id with the baseline.
	IsReplayedTurnMeta func(conn *ACPConn, meta map[string]any) bool
}

// LookupACPBehaviorFn resolves a backend's behavior hooks. Wired by
// internal/ai/backends to backends.LookupACPBehavior to avoid an import cycle.
var LookupACPBehaviorFn func(backendID string) *ACPBehavior

// ToolOutputMerger runs in notification order, before debouncing. A replay
// uses its own instance so it cannot consume a live call's output.
type ToolOutputMerger func(acp.SessionUpdate) acp.SessionUpdate

// SessionToolOutputMerger is a ToolOutputMerger whose state is partitioned by
// ACP session id. On a pooled connection one client instance (and therefore
// one merger) sees frames from every session routed through it; the session
// id MUST be part of the state key or identical toolCallIds from two sessions
// cross-contaminate. Apply runs per incoming frame; StartTurn clears a
// session's state at a turn boundary (see ClawBenchACPClient.RegisterSession /
// beginBackgroundTurn / UnregisterSession).
type SessionToolOutputMerger struct {
	Apply     func(sessionID string, update acp.SessionUpdate) acp.SessionUpdate
	StartTurn func(sessionID string)
}

// newSessionToolOutputMerger returns the per-session merger for a connection's
// backend, or nil when the backend does not merge output. Backends that
// implement NewSessionToolOutputMerger provide their own session-id keyed
// state; otherwise the per-stream merger is wrapped so each session gets its
// own instance (and StartTurn drops it).
func newSessionToolOutputMerger(conn *ACPConn) SessionToolOutputMerger {
	if conn == nil {
		return SessionToolOutputMerger{}
	}
	b := acpBehavior(conn.BackendID())
	if b == nil {
		return SessionToolOutputMerger{}
	}
	if b.NewSessionToolOutputMerger != nil {
		return b.NewSessionToolOutputMerger()
	}
	if b.NewToolOutputMerger == nil {
		return SessionToolOutputMerger{}
	}
	var mu sync.Mutex
	bySession := make(map[string]ToolOutputMerger)
	return SessionToolOutputMerger{
		Apply: func(sessionID string, update acp.SessionUpdate) acp.SessionUpdate {
			mu.Lock()
			m, ok := bySession[sessionID]
			if !ok {
				m = b.NewToolOutputMerger()
				bySession[sessionID] = m
			}
			mu.Unlock()
			if m == nil {
				return update
			}
			return m(update)
		},
		StartTurn: func(sessionID string) {
			mu.Lock()
			delete(bySession, sessionID)
			mu.Unlock()
		},
	}
}

// acpBehavior returns the backend's hooks, or nil when it declares none.
func acpBehavior(backendID string) *ACPBehavior {
	if LookupACPBehaviorFn == nil || backendID == "" {
		return nil
	}
	return LookupACPBehaviorFn(backendID)
}

// isChildSessionUpdate reports whether an update was projected from a
// sub-agent's own session into the parent's stream. Backends that declare a
// predicate win; the default recognizes OpenCode v2's child-session tag.
func isChildSessionUpdate(backendID string, update acp.SessionUpdate) bool {
	if b := acpBehavior(backendID); b != nil && b.IsChildSessionUpdate != nil {
		return b.IsChildSessionUpdate(acpUpdateMeta(update))
	}
	return isOpenCodeChildSessionUpdate(update)
}
