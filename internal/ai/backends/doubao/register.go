package doubao

import (
	"clawbench/internal/ai"
	"clawbench/internal/ai/backends"
	"clawbench/internal/model"
)

func init() {
	// Doubao (豆包) ships ACP as a first-class mode of its own CLI:
	// `doubao --acp` (alias `doubao acp serve`) speaks ACP v1 over stdio.
	// Verified against 2.38.4 on Linux x64:
	//
	//   initialize          → protocolVersion 1, loadSession:true,
	//                         sessionCapabilities.list, promptCapabilities:{},
	//                         mcpCapabilities:{} (stdio MCP only), authMethods:[]
	//   session/new (logged out) → -32000 "Authentication required: Run doubao
	//                         login in a terminal and reconnect."
	//
	// So this is a plain ACP backend: no adapter, no mapping table, no CLI
	// transport. Tool calls carry ACP `kind` values (the CLI maps its own names
	// to read/search/edit/execute/fetch before emitting), so the shared kind →
	// canonical table is enough.
	//
	// Credentials are NOT negotiated over ACP (authMethods is empty): the CLI
	// keeps an account session on this machine and the only way in is a QR scan
	// from the Doubao mobile app. There is no API key and no BYOK endpoint, so
	// ProviderEnv is the explicit "cannot bind a provider" entry.
	//
	// The login process is also the one place the CLI exposes a machine-readable
	// QR (`doubao login --qr=png` prints `QR_IMAGE=<path>`), which is what
	// QRLoginCmd drives — see internal/service/agent_qr_login.go.
	backends.Register(&backends.BackendPlugin{
		ID: "doubao",
		Spec: model.BackendSpec{
			LoginHint: "运行 doubao login，或点下方扫码",
			ID:        "doubao", Backend: "doubao",
			DefaultCmd: "doubao",
			Name:       "Doubao", Specialty: "豆包官方编码智能体",
			AcpCommand:     "doubao --acp",
			ACPLoadSession: true,
			// The npm package is a downloader for a native runtime (Windows x64,
			// macOS arm64, Linux x64 — no arm64 Linux and no Intel Mac). The
			// install script reads no terminal input when stdin is not a TTY, so
			// the server can run it unattended; --foreground-scripts only matters
			// when a running instance must be asked to exit, which cannot happen
			// without a TTY.
			InstallCmd: "npm install -g @bytedance/doubao-cli --foreground-scripts",
			LoginCmd:   "doubao login",
			QRLoginCmd: "doubao login --qr=png",
			SortOrder:  27,
			// MCP is measured-broken in this CLI: any stdio server makes
			// session/new fail, so the whole agent is unusable.
			//
			//   relative command → -32602 "MCP command must be an absolute
			//                      executable path"
			//   absolute command → -32603 "mcp_server_start_failed",
			//                      errorCode HELPER_UNAVAILABLE (the bundled
			//                      doubao_mcp_helper never comes up)
			//
			// The helper is what starts a server, so this is not something a
			// different command line can work around. Declaring the backend
			// MCP-less keeps the user's MCP servers off the wire (they stay
			// configured for every other agent) instead of failing every
			// session.
			MCPUnsupported: true,
			// NativeSkillsDirs intentionally empty. The CLI advertises skills as
			// ACP slash commands, but the only paths observed in its bundle are a
			// project-level `.doubao/skills` and service-provided personal/official
			// skills; no home-level directory was verified. Declaring one it does
			// not read would make ClawBench stop injecting that skill table.
		},
		ProviderEnv: &model.ProviderEnvSpec{},
		// Fallback cleanup for a killed ACP child: the npm wrapper is `doubao`
		// and the native runtime is launched with `--acp`.
		OrphanCmdline: ai.OrphanCmdlinePattern{Binary: "doubao", Arg: "--acp"},
	})
}
