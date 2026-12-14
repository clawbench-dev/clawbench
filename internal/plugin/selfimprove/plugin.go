// Package selfimprove is the HTTP/plugin surface of the skill self-improvement
// loop. The storage, analysis and write logic live in internal/selfimprove;
// this package only does auth-adjacent plumbing (routing, decoding, status
// codes) so the logic stays testable without an HTTP server.
package selfimprove

import (
	"clawbench/internal/model"
	"clawbench/internal/plugin/config"
	"clawbench/internal/plugins"
	core "clawbench/internal/selfimprove"
)

// Register 把自我提升功能登记进注册表。
func Register() {
	plugins.Register(&plugins.Plugin{
		ID:      "selfimprove",
		Section: "self_improve",
		// The derived key would be "SelfimproveDisabled". The switch is a user
		// preference like the other plugins' (the panel shows the hint when it
		// is off, so no tab is hidden), and refusing writes must name it.
		DisabledMsgKey:          "SelfImproveDisabled",
		Enabled:                 func() bool { return model.ConfigInstance.SelfImprove.Enabled },
		DefaultOn:               false,
		KeepVisibleWhenDisabled: true,
		APIPrefixes:             []string{"/api/self-improve"},
		MountRoutes:             MountSelfImproveRoutes,
		ConfigFields:            config.Fields(core.SectionID),
		// Reads stay available while the feature is off (status/history/skills
		// are what the "not enabled" screen and the history tab need). Only the
		// mutating routes are gated.
		GateExempt: []string{
			"GET /api/self-improve/status",
			"GET /api/self-improve/suggestions",
			"GET /api/self-improve/history",
			"GET /api/self-improve/history/",
			"GET /api/self-improve/skills",
			"GET /api/self-improve/memory",
			// Subtree entries, so editing or archiving an entry (PATCH/DELETE)
			// and restoring a version (POST .../revert) stay gated while the
			// list, the checkup report and the history stay readable.
			"GET /api/self-improve/memory/",
		},
		Start: func(_ model.Config) {
			// The database reader must be installed before the scheduler can
			// fire a pass; without it the core package has no sessions to read.
			InstallSource()
			core.Default().RecoverWriting()
			core.Default().Start()
		},
		Stop:        func() { core.Default().Stop() },
		Reconfigure: func(_ model.Config) { core.Default().Start() },
	})
}
