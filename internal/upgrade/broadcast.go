package upgrade

import "clawbench/internal/ws"

// Broadcaster is the one WebSocket dependency of this package: the upgrade
// progress event. main installs it at startup; tests leave it nil.
type Broadcaster func(msgType, event string, data any)

var broadcaster Broadcaster

// SetBroadcaster installs the upgrade-progress broadcaster. Passing nil
// disables the broadcast (tests, CLI subcommands).
func SetBroadcaster(b Broadcaster) { broadcaster = b }

func upgradeBroadcaster() Broadcaster { return broadcaster }

// DefaultBroadcaster adapts the process-wide WS manager.
func DefaultBroadcaster() Broadcaster {
	return func(msgType, event string, data any) {
		mgr := ws.GetManager()
		if mgr == nil {
			return
		}
		mgr.BroadcastEvent(ws.ServerMessage{Type: msgType, Event: event, Data: data})
	}
}
