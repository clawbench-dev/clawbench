package service

import (
	"clawbench/internal/ws"
)

// dataChangedBroadcaster is what session_runtime calls. A package variable so a
// test can assert the wiring (which statuses announce, with which project)
// without opening a WebSocket connection.
var dataChangedBroadcaster = BroadcastDataChanged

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
