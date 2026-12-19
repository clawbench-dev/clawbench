package service

import (
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// ResolveAgentID picks the agent ID for one turn, in priority order:
//
//  1. requested — the caller's explicit pick (request body / launch config);
//  2. the session's persisted agent_id — a queued or drained turn carries no
//     explicit pick, so it must inherit what the session was created with;
//  3. the configured default agent.
//
// Every entry point that can create a backend must resolve the agent the same
// way. The ACP/in-process decision lives inside ai.NewBackendForAgent and is
// driven by the agent ID: an empty ID skips the ACP branch entirely, so a
// backend with no in-process implementation fails outright with "unsupported
// backend type". That is why this resolution is centralized here instead of being
// re-derived at each call site — the previous copies drifted, and a fix to one
// (the queue path) left the others still passing an empty ID.
func ResolveAgentID(sessionID, requested string) string {
	if requested != "" {
		return requested
	}
	if sessionID != "" {
		if id := store.GetSessionAgentID(sessionID); id != "" {
			return id
		}
	}
	return model.GetDefaultAgentID()
}

// AgentLookupReady reports whether the session/agent lookups above can run.
//
// Callers outside this package (the handler's skill-injection seam) have to ask
// BEFORE calling ResolveAgentID: that function and GetSessionAgentID read the
// read pool unconditionally, so they are only safe once it exists. The seam is
// otherwise pure text handling and is reached during startup resume and from
// unit tests that never open a database, where the honest answer is "no agent
// information available" rather than a panic.
//
// Lives here rather than in the handler so the handler keeps no direct
// dependency on internal/store (pinned by internal/archguard).
func AgentLookupReady() bool {
	return store.ReadDBReady()
}
