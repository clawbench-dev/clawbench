package main

import "clawbench/internal/upgrade"

// The upgrade-progress broadcaster adapts the process-wide WS manager.
//
// It used to be installed by an init() inside internal/service, while that
// package still re-exported the whole upgrade API for the handlers. Now that
// the forwarding layer is gone the wiring belongs where the rest of the
// composition lives: cmd/server.
func init() {
	upgrade.SetBroadcaster(upgrade.DefaultBroadcaster())
}
