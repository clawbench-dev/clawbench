package ai

import (
	"context"
	"sync"
)

// ---------------------------------------------------------------------------
// Global function variables — set by the application startup to break
// import cycles between internal/ai and internal/service packages.
// ---------------------------------------------------------------------------

// getExternalSessionID is the global function for looking up the ACP session ID
// from the database. Set by the application startup via SetExternalSessionIDGetter.
// Uses a function variable to avoid import cycles between internal/ai and internal/service.
var getExternalSessionID = func(clawbenchSID string) string {
	return "" // no-op until SetExternalSessionIDGetter is called
}

// SetExternalSessionIDGetter sets the function used to look up the ACP session ID
// from the database. Must be called once during application startup, after service.InitDB().
func SetExternalSessionIDGetter(fn func(clawbenchSID string) string) {
	getExternalSessionID = fn
}

// clearExternalSessionID drops the persisted ACP session id for a ClawBench
// session. Set by the application startup via SetExternalSessionIDClearer.
//
// Recovery needs it when the agent says the session no longer exists: the id
// must stop being retried, and it must stop being re-read on the NEXT process
// start (GetOrCreateConn pre-populates acpSID from this column, and
// recoverableSessionIDLocked falls back to it). Clearing it is also what lets
// captureExternalSessionID persist the replacement id — that write is
// deliberately skipped while an id is already stored.
var clearExternalSessionID = func(clawbenchSID string) {
	// no-op until SetExternalSessionIDClearer is called
}

// SetExternalSessionIDClearer sets the function used to drop a stale ACP session
// id from the database. Must be called once during application startup, after
// service.InitDB().
func SetExternalSessionIDClearer(fn func(clawbenchSID string)) {
	clearExternalSessionID = fn
}

// getSessionAutoApprove is the global function for looking up auto-approve state
// from the database. Set by the application startup via SetAutoApproveGetter.
var getSessionAutoApprove = func(clawbenchSID string) bool {
	return false // no-op until SetAutoApproveGetter is called
}

// SetAutoApproveGetter sets the function used to look up auto-approve state
// from the database. Must be called once during application startup, after service.InitDB().
func SetAutoApproveGetter(fn func(clawbenchSID string) bool) {
	getSessionAutoApprove = fn
}

var (
	getBackgroundDetach = func(string) bool { return false }
	getSessionCruise    = func(string) bool { return false }
)

// SetBackgroundDetachGetter installs the session-type policy at startup.
func SetBackgroundDetachGetter(fn func(clawbenchSID string) bool) {
	getBackgroundDetach = fn
}

// SetSessionCruiseGetter installs the live cruise-state lookup at startup.
func SetSessionCruiseGetter(fn func(clawbenchSID string) bool) {
	getSessionCruise = fn
}

// getSessionModeID is the global function for looking up the mode a session was
// last running, from its persisted context_state.
//
// It exists for the SPAWN path: a fresh ACPConn has no current mode, so
// snapshotCachedConfig returns "" and reapplyConfigOption skips the mode
// entirely after a ResumeSession. The agent then keeps whatever it had — its
// own default — and the UI follows the agent's mode_update. Pre-populating the
// connection means the re-apply has something to re-apply, which is the same
// "session value > agent default" priority every other path uses (see
// service.applySessionOverrides).
var getSessionModeID = func(clawbenchSID string) string {
	return "" // no-op until SetSessionModeIDGetter is called
}

// SetSessionModeIDGetter sets the function used to look up a session's persisted
// mode. Must be called once during application startup, after service.InitDB().
func SetSessionModeIDGetter(fn func(clawbenchSID string) string) {
	getSessionModeID = fn
}

// resolveTimelineSession maps the session an ACP connection is keyed by onto the
// session the user actually looks at. In a group chat a member runs on its own
// hidden member row; everything the UI shows (the confirm card, its settlement,
// the notification) belongs to the group timeline instead.
//
// Set by the application startup via SetTimelineSessionResolver; the identity
// function until then (single chat, tests).
var resolveTimelineSession = func(clawbenchSID string) string { return clawbenchSID }

// SetTimelineSessionResolver installs the group-aware resolver.
func SetTimelineSessionResolver(fn func(clawbenchSID string) string) {
	if fn != nil {
		resolveTimelineSession = fn
	}
}

// onBackgroundTurn, when set, consumes a turn the AGENT started on its own
// (CodeBuddy background_drain — see acp_background_turn.go).
//
// The host has no user message and no prompt of its own for such a turn, so the
// consumer is entirely the service layer's: it creates the assistant row,
// broadcasts stream_start, runs the event loop and finalizes. `end` releases the
// stream route this package opened and is idempotent; the caller must invoke it
// (a deferred call is enough) or the route leaks for the life of the connection.
//
// Nil (the default) means "no consumer": adopted turns are not routed and fall
// back to the previous drop behavior.
var (
	backgroundTurnMu sync.RWMutex
	onBackgroundTurn func(handoff context.Context, clawbenchSID string, events <-chan StreamEvent, end func())
)

// SetBackgroundTurnCallback registers the consumer for agent-initiated turns.
// Must be called once during startup, before any agent connection is spawned.
func SetBackgroundTurnCallback(fn func(handoff context.Context, clawbenchSID string, events <-chan StreamEvent, end func())) {
	backgroundTurnMu.Lock()
	onBackgroundTurn = fn
	backgroundTurnMu.Unlock()
}

// backgroundTurnHandler returns the registered consumer, or nil.
func backgroundTurnHandler() func(context.Context, string, <-chan StreamEvent, func()) {
	backgroundTurnMu.RLock()
	defer backgroundTurnMu.RUnlock()
	return onBackgroundTurn
}
