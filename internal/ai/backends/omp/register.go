package omp

import (
	"clawbench/internal/ai/backends"
	"clawbench/internal/ai/steering"
	"clawbench/internal/model"
)

// OMP (oh-my-pi) is a fork of Pi by Stencil Labs with an IDE-facing surface
// (LSP/DAP, subagents, slash commands). Unlike upstream Pi, it ships an ACP
// server of its own: `omp acp` speaks Agent Client Protocol over stdio, so no
// bridge adapter (pi-acp) is involved.
//
// Verified against omp 19.5.1 (docs/dev/omp_acp_probe_results.md):
//   - initialize advertises loadSession, promptCapabilities.image, mcp http+sse
//     and sessionCapabilities {list, fork, resume, close};
//   - session/new returns modes (default/plan) plus configOptions for mode,
//     model ("provider/model") and thinking (category "thought_level");
//   - model switching works through the config option (session/set_model does
//     not exist), and `_session/steering` answers {outcome:"injected"} mid-turn
//     with no user_message_chunk echo, so an injected message MERGES into the
//     running reply rather than splitting it.
func init() {
	backends.Register(&backends.BackendPlugin{
		ID: "omp",
		Spec: model.BackendSpec{
			LoginHint: "在终端运行 omp，在 TUI 里输入 /login 添加提供商密钥；也可以给这个智能体绑定一个可用的模型提供商",
			// `omp` with no arguments opens the TUI, where /login manages provider
			// keys. OMP has no one-shot `login` subcommand.
			LoginCmd: "omp",
			ID:       "omp", Backend: "omp", DefaultCmd: "omp", Name: "OMP", Specialty: "Pi 分支，自带 IDE 与调试能力",
			// The agent's own thought_level option offers off/auto/low/medium/high;
			// the list mirrors that order so the picker sends a value the agent
			// accepts verbatim.
			ThinkingEffortLevels: []string{"off", "auto", "low", "medium", "high"},
			AcpCommand:           "omp acp",
			// session/load is implemented (loadSession: true), so the explicit
			// acp-load / acp-sync endpoints work. Automatic crash recovery uses
			// session/resume, which resolves stored sessions on disk (verified
			// across processes), so ACPResumeIsProcessLocal stays false.
			ACPLoadSession: true,
			// The npm package's bin is a bun bundle (`#!/usr/bin/env bun`, bun:URL
			// imports) and refuses to start below bun 1.4.4, so `omp` alone leaves
			// a broken command on machines without bun. Both packages come from
			// the npm registry in one step, which is also the path that works
			// where omp.sh's installer cannot: that script 302s to
			// raw.githubusercontent.com, which is unreachable on some networks
			// (measured 2026-12-13: omp.sh/install timed out, npm registry fine).
			InstallCmd: "npm install -g bun @oh-my-pi/pi-coding-agent",
			// Right before Pi: the two are the same lineage and read best adjacent.
			SortOrder: 7,
			// OMP loads its own skills into the system prompt (its discovery layer
			// reads <agentDir>/skills, project .omp/skills, .agent/.agents/skills
			// and the .claude/.codex/.opencode skill providers, then renders a
			// <skills> listing), so ClawBench must not inject a second copy.
			// ~/.agents/skills is declared because OMP DOES read it (unlike Pi).
			NativeSkillsDirs:      []string{".omp/agent/skills", ".agents/skills"},
			AutoLoadsNativeSkills: true,
		},
		// Mid-turn injection via the ACP steering extension. OMP advertises
		// _meta.steering.supported and answers promptRequired when idle, and it
		// sends no echo carrying our id — so the injection merges.
		MidTurn: steering.New(steering.Options{
			IdleBehavior:         "promptRequired",
			StartedNewTurnReason: "rejected",
		}),
		ACP: &backends.ACPPlugin{
			// OMP titles file tools "<tool>: <subject>" ("read: sample.txt",
			// "write: /tmp/x"). Without these the write tool (kind=edit) would be
			// labeled Edit and a read would lose its name to the kind fallback.
			// Keys carry no colon: the matcher appends one ("<key>:").
			ToolTitlePrefixes: map[string]string{
				"read":  "Read",
				"write": "Write",
				"edit":  "Edit",
				"grep":  "Grep",
				"glob":  "Glob",
			},
			// Its file tools carry "path" (the edit tool carries a patch DSL
			// instead); ClawBench's canonical field is file_path.
			InputRemaps: map[string]string{
				"path": "file_path",
			},
		},
		ProviderEnv: &model.ProviderEnvSpec{
			// Environment variables alone are NOT enough: OMP resolves a model id
			// against its catalog, and a bound provider's models are not in it
			// (measured 2026-12-13: set_config_option(model) answered "Unknown ACP
			// model" and the turn silently ran on OMP's own default, which then
			// 401'd). The models have to be DECLARED in models.json, so the
			// provider is delivered through a private config directory whose
			// models.json lists them; everything else in the directory (auth
			// agent.db, sessions) is symlinked back to ~/.omp/agent.
			Anthropic: model.ProtoEnv("ANTHROPIC_BASE_URL", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"),
			OpenAI:    model.ProtoEnv("OPENAI_BASE_URL", "OPENAI_API_KEY", ""),

			ConfigDirEnv:            "PI_CODING_AGENT_DIR",
			ConfigDirFile:           "models.json",
			ConfigDirProtocols:      []string{model.ProviderProtocolOpenAI, model.ProviderProtocolAnthropic},
			ConfigDirProviderID:     "clawbench",
			ConfigDirAddressPrefix:  true,
			ConfigDirDeclaresModels: true,
			UserConfigDir:           ".omp/agent",
			ConfigDirRender:         ModelsJSONContent,
		},
	})
}
