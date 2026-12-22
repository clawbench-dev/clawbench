package codex

import (
	"encoding/json"
	"strings"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/ai"
	"clawbench/internal/ai/backends"
	"clawbench/internal/ai/backends/claude"
	"clawbench/internal/model"
)

// codexACPAdapterID is the package name of the codex-acp adapter. Only that
// adapter understands `_meta.terminal_output_delta`; a different command
// configured under the codex backend (an older or third-party ACP adapter) must
// not receive an extension it never negotiated.
const codexACPAdapterID = "@agentclientprotocol/codex-acp"

// clientCapabilitiesMeta advertises the Codex terminal-output extension to the
// codex-acp adapter only.
//
// With ACP v1 AIR enabled, codex-acp 2.16.1 omits command output in both live
// turns and replay unless the client requests deltas
// (clientCapabilities._meta.terminal_output_delta = true). The flag is a
// request-time declaration — the Initialize response has not arrived yet, so
// there is no agentCapabilities to read — and it is scoped to the adapter that
// implements it by looking at the agent's resolved ACP command.
func clientCapabilitiesMeta(agent *model.Agent) acp.Meta {
	if !usesCodexACPAdapter(agent) {
		return nil
	}
	return acp.Meta{"terminal_output_delta": json.RawMessage(`true`)}
}

// usesCodexACPAdapter reports whether the agent's ACP command runs codex-acp.
// An empty command resolves through the backend spec (syncAgentInfrastructure
// writes that value onto built-in agents), so the spec's command is the
// fallback for records that have not been synced yet.
func usesCodexACPAdapter(agent *model.Agent) bool {
	if agent == nil {
		return false
	}
	cmd := strings.TrimSpace(agent.AcpCommand)
	if cmd == "" {
		if spec := model.FindSpecByBackend(agent.Backend); spec != nil {
			cmd = spec.AcpCommand
		}
	}
	return strings.Contains(cmd, codexACPAdapterID)
}

func init() {
	backends.Register(&backends.BackendPlugin{
		ID: "codex",
		Spec: model.BackendSpec{
			LoginHint: "运行 codex login",
			ID:        "codex", Backend: "codex", DefaultCmd: "codex", Name: "Codex", Specialty: "OpenAI 编码代理",
			ThinkingEffortLevels: []string{"low", "medium", "high"},
			AcpCommand:           "npx -y @agentclientprotocol/codex-acp@latest",
			ACPLoadSession:       true,
			InstallCmd:           "npm install -g @openai/codex",
			SortOrder:            4,
			// Codex ships a whole skills subsystem (the core-skills crate:
			// "$CODEX_HOME/skills", SKILL.md parsing, a "### Available skills"
			// section and a 2% context budget). Both transports reach it — the
			// ACP bridge spawns the real codex binary — so ClawBench must not
			// inject these again.
			NativeSkillsDirs:      []string{".codex/skills", ".agents/skills"},
			AutoLoadsNativeSkills: true,
			// codex-acp rejects an `sse` MCP server outright: session/new answers
			// RequestError.invalidRequest, so the whole session dies. The
			// settings UI must refuse that transport rather than let the user
			// configure a server that kills the next turn.
			MCPRejectsSSE: true,
			// listCodexSessionsFromDisk returns every rollout file, including the
			// untitled placeholders codex creates before the first prompt — its
			// own UI does not list those, so the drawer must not either.
			ListSessionsOmitsEmptyTitle: true,
		},
		// Codex can inject a message into the running turn via the ACP steering
		// extension (_session/steering). It emits no echo boundary, so the
		// injection MERGES into the running reply (no split).
		Behavior: &ai.ACPBehavior{
			ClientCapabilitiesMeta:     clientCapabilitiesMeta,
			ParseToolCall:              ParseACPToolCall,
			ParseToolCallUpdate:        ParseACPToolCallUpdate,
			NewToolOutputMerger:        newToolOutputMerger,
			NewSessionToolOutputMerger: newSessionToolOutputMerger,
			// codex-acp shares claude's _meta.quota shape (same bridge stack).
			ExtractMeta: claude.ExtractMeta,
		},
		ModelSource:  model.PluginSource("codex", discoverCodexModels),
		ListSessions: listCodexSessionsFromDisk,
		MidTurn:      midTurn,
		// codex-acp delegates every turn to a `codex app-server` child, so a
		// leftover from a crashed run shows up under that command line rather
		// than under the adapter's. Only reached when the marker is unreadable.
		OrphanCmdline: ai.OrphanCmdlinePattern{Binary: "codex", Arg: "app-server"},
		ProviderEnv: &model.ProviderEnvSpec{
			// codex reads its provider from ~/.codex/config.toml. The managed
			// block references this variable for env_key, so the secret never
			// lands on disk.
			ConfigOnly:      true,
			ConfigProtocols: []string{model.ProviderProtocolOpenAI},
			// The file layout, the writer and the restorer are declared here so
			// the shared layer never has to name codex: see config_file.go.
			ConfigFileTarget:  ".codex/config.toml",
			ConfigFileApply:   ApplyProvider,
			ConfigFileRestore: RestoreProvider,
			KeyOnly:           "CLAWBENCH_PROVIDER_API_KEY",
		},
	})
}
