// Package aislowpeer registration: a backend id so the ACP backend can spawn
// the test peer through the normal path. Test-only (see server.go).
package aislowpeer

import (
	"clawbench/internal/ai/backends"
	"clawbench/internal/model"
)

func init() {
	backends.Register(&backends.BackendPlugin{Spec: model.BackendSpec{
		ID:      "slowpeer",
		Backend: "slowpeer",
		Name:    "Slow Peer (test)",
		// The command is supplied per agent by the test; these keep the plugin
		// valid for Lookup.
		DefaultCmd: "slowpeer-agent",
		AcpCommand: "slowpeer-agent --acp",
	}})
}
