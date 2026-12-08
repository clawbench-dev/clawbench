package service

import (
	"sync/atomic"

	"clawbench/internal/ws"
)

// dataChangedBroadcaster is what session_runtime calls, so a test can assert
// the wiring (which statuses announce, with which project) without opening a
// WebSocket connection. The swap itself goes through an atomic pointer: the
// broadcast runs on AI turns in their own goroutines, and a plain variable
// write from a test is not visible to those goroutines' view of it.
var dataChangedBroadcaster = BroadcastDataChanged

// dataChangedSink, when set, replaces the whole broadcast as an interception
// point shared by every caller.
var dataChangedSink atomic.Pointer[func(string, string, string, string)]

// SetDataChangedBroadcasterForTest replaces the broadcaster and returns a
// restore function. Production code must not call this.
func SetDataChangedBroadcasterForTest(fn func(projectPath, scope, appID, sessionID string)) func() {
	dataChangedSink.Store(&fn)
	return func() { dataChangedSink.Store(nil) }
}

// BroadcastDataChanged tells connected clients that project-scoped data may
// have changed, so pages that show it can refetch.
//
// This is the one place the platform says "look again". It is deliberately
// coarse: the server cannot know what an AI turn actually touched (a shell
// command can rewrite an app's data through its own HTTP API, which the
// platform never sees), so the honest signal is "this project may have
// changed" plus, when known, a narrower scope.
//
// Rules that keep it cheap and harmless:
//   - silent: never recorded in the notification center, never pushed, never
//     replayed on reconnect (a stale hint is worse than no hint);
//   - advisory: a page decides whether and what to refetch, and must make the
//     refetch cheap enough to run after every turn.
func BroadcastDataChanged(projectPath, scope, appID, sessionID string) {
	if sb := dataChangedSink.Load(); sb != nil {
		(*sb)(projectPath, scope, appID, sessionID)
		return
	}
	if scope == "" {
		scope = ws.DataScopeProject
	}
	mgr := ws.GetManager()
	if mgr == nil {
		return
	}
	mgr.BroadcastEphemeral(ws.ServerMessage{
		Type:  ws.MessageTypeEvent,
		Event: "data_changed",
		Data: &ws.DataChangedData{
			ProjectPath: projectPath,
			Scope:       scope,
			AppID:       appID,
			SessionID:   sessionID,
		},
	})
}

// turnTerminalStatus reports whether a session status ends a turn. Only then
// is it worth telling pages to look again; "running" and "permission_pending"
// mean the turn is still in flight.
func turnTerminalStatus(status string) bool {
	switch status {
	case statusCompleted, statusCancelled, "failed", eventTypeError:
		return true
	}
	return false
}
