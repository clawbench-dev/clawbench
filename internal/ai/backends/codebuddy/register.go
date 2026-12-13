package codebuddy

import (
	"time"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/ai"
	"clawbench/internal/ai/backends"
	"clawbench/internal/ai/backends/codebuddy/meta"
	"clawbench/internal/model"
)

func init() {
	backends.Register(&backends.BackendPlugin{
		ID: "codebuddy",
		Spec: model.BackendSpec{
			// The CLI has no `login` subcommand (`codebuddy --help` lists
			// config/mcp/... only); `codebuddy login` would be taken as a prompt
			// and open a session. Sign-in lives in the TUI as `/login`, or in
			// CODEBUDDY_API_KEY for headless use.
			LoginHint: "运行 codebuddy，在 TUI 里输入 /login（或设置 CODEBUDDY_API_KEY）",
			// Its vendor-issued token is a third model source (see BackendSpec.OfficialToken).
			OfficialToken: true,
			ID:            "codebuddy", Backend: "codebuddy", DefaultCmd: "codebuddy", Name: "CodeBuddy", Specialty: "全栈开发助手",
			ThinkingEffortLevels: []string{"low", "medium", "high", "xhigh"},
			AcpCommand:           "codebuddy --acp",
			// CodeBuddy genuinely supports session/load (verified by integration
			// test: the RPC succeeds and restores conversation context). Set true
			// so ServeACPLoadSession allows resuming CodeBuddy sessions.
			ACPLoadSession: true,
			// CodeBuddy implements session/delete but advertises no
			// sessionCapabilities at all (issue #707). Without this flag the
			// delete probe would be skipped (it is gated on the advertisement
			// for every other backend) and permanent delete would stay off.
			ACPDeleteSession: true,
			// A background task (run_in_background Bash, a detached sub-agent)
			// keeps running after the turn returned end_turn; the CLI then opens
			// a new turn on its own (background_drain) and only announces it at
			// that moment. There is no lifecycle event while the task runs, so
			// the connection looks idle — the sweep must not reap it before the
			// result can arrive (issue #644 follow-up).
			ACPUnsolicitedTurns: true,
			InstallCmd:          "npm install -g @tencent-ai/codebuddy-code",
			SortOrder:           2,
			// CodeBuddy's PluginManager keeps loading for ~4s after NewSession,
			// so the command list is incomplete until then (issue #383).
			CommandsReEmitDelay: 4 * time.Second,
			// Its background-task registry cannot see host-created terminals,
			// and declaring fs.readTextFile replaces its native reader.
			HideTerminalCapability:     true,
			HideReadTextFileCapability: true,
			// This comment used to claim CodeBuddy's ACP process does NOT scan
			// ~/.codebuddy/skills. That is no longer true (measured on 2.177.0:
			// `codebuddy --acp` reports all 21 user skills with
			// _meta.source="user", plus <cwd>/.codebuddy/skills as "project" —
			// both keyed off the PROCESS cwd, which spawnLocked sets to the
			// project root).
			//
			// AutoLoadsNativeSkills stays false anyway, so ClawBench keeps
			// injecting them: that is the fallback for older builds that really
			// did not scan, and the injected entries still shadow same-named
			// skills from lower-priority sources. On current builds this means
			// both sides advertise the same skill; MergeCommands dedupes on the
			// canonical name (leading "/" ignored), so the slash menu shows it
			// once and the cost is a redundant scan, not a duplicate entry.
			//
			// Its plugin-cache skills are a separate mechanism (issue #383).
			NativeSkillsDirs: []string{".codebuddy/skills"},
		},
		// CodeBuddy can inject a message into the running turn via its private
		// session/steer method, instead of queueing it for the next turn.
		// It echoes the injected message back with a correlation id, so the
		// reply can be SPLIT exactly at the injection point.
		PluginCommands: ScanPluginCommands,
		ACP: &backends.ACPPlugin{
			// CodeBuddy needs extra argv at spawn: the legacy ~/.codebuddy/.mcp.json
			// injection and the own-service --settings override. Both are
			// CodeBuddy-specific, so they live in spawn.go behind this hook.
			//
			// No InputRemaps: its mixed camelCase fields are the shared generic
			// set, which is also what the update path already used.
			SpawnHooks: spawnHooks(),
		},
		Behavior: &ai.ACPBehavior{
			ParseToolCall:       ParseACPToolCall,
			ParseToolCallUpdate: ParseACPToolCallUpdate,
			ExtractMeta:         meta.Extract,
			RefusalDetail:       meta.RefusalDetail,
			// CodeBuddy ships the turn's CREDIT consumption in the
			// ACP-standard `cost` field (with an empty currency). It is still
			// real billing, but persisting it as cost_usd would inflate the
			// cost statistics, so the core must not treat it as money.
			CostFieldCarriesCredit: true,
			// CodeBuddy re-emits the previous turn's tail when an ACP session is
			// reused across prompts. Its requestIds are the only ones comparable
			// across turns, so it — and only it — declares the replay filter.
			IsReplayedTurnMeta: isReplayedTurnMeta,
			// Agent Teams: record member → spawn-call joins, bridge the team
			// snapshot, and bridge Task* tool results into plan_update.
			OnToolCall: func(conn *ai.ACPConn, tc *acp.SessionUpdateToolCall) {
				NoteMemberSpawn(conn, ai.MetaAny(tc.Meta), ai.ToolCallIDOf(tc.ToolCallId))
			},
			OnToolCallUpdate: func(conn *ai.ACPConn, ch chan<- ai.StreamEvent, tcu acp.SessionToolCallUpdate) {
				if conn == nil {
					return
				}
				BridgePlanFromToolUpdate(conn, ch, tcu)
			},
			OnSessionInfoUpdate: BridgeTeamUpdate,
			// Agent Teams attribution: member content carries a member NAME
			// instead of a parent tool-call link, so the shared loop cannot
			// group it without asking this backend.
			AttributeFrame:              FrameAttribution,
			PermissionMemberAttribution: PermissionMemberAttribution,
			// Compaction and mid-turn injection both ride on private _meta keys.
			IsCompactionMeta:          IsCompactionMeta,
			IsCompactionCancelledMeta: IsCompactionCancelledMeta,
			SteerBoundaryID:           SteerBoundaryID,
		},
		ModelSource:        model.PluginSource("codebuddy", discoverCodebuddyModels),
		ListSessions:       listCodebuddySessionsFromDisk,
		MidTurn:            &midTurnInjector{},
		MidTurnSplitsReply: true,
		// Only reached when the CLAWBENCH_CHILD marker is unreadable: `codebuddy --acp`
		// is the process shape this backend spawns.
		OrphanCmdline: ai.OrphanCmdlinePattern{Binary: "codebuddy", Arg: "--acp"},
		ProviderEnv: &model.ProviderEnvSpec{
			// CodeBuddy speaks the OpenAI wire protocol only: its request path is
			// hardcoded to /chat/completions and ignores the entry's "provider"
			// field (verified with provider:"anthropic" — it still POSTed to
			// /chat/completions). The CODEBUDDY_* variables were previously listed
			// under Anthropic, which let the UI offer an Anthropic provider that
			// could never answer.
			OpenAI: model.ProtoEnv("CODEBUDDY_BASE_URL", "CODEBUDDY_API_KEY", "CODEBUDDY_AUTH_TOKEN"),
			// The environment variables can only point the process at ONE
			// endpoint. models.json carries a url per model, and that url WINS
			// over CODEBUDDY_BASE_URL (resolveModelBaseURL returns modelConfigUrl
			// first — verified: a model with a url reaches that host even when
			// CODEBUDDY_BASE_URL names a dead one). Writing one file per agent is
			// what makes two agents on different providers possible.
			ConfigDirEnv:            "CODEBUDDY_CONFIG_DIR",
			ConfigDirFile:           "models.json",
			ConfigDirProtocols:      []string{model.ProviderProtocolOpenAI},
			ConfigDirProviderID:     "clawbench",
			ConfigDirDeclaresModels: true,
			UserConfigDir:           ".codebuddy",
			ConfigDirRender:         ModelsJSONContent,
			// A provider with NO endpoint means the CodeBuddy account's own
			// token: the request goes to CodeBuddy's own service, so the models
			// file (which needs a URL per model) is skipped and the credential
			// plus the deployment switch are injected through the environment.
			OwnServiceEnv: "CODEBUDDY_API_KEY",
			// The public CodeBuddy account lives in the cloudhosted
			// deployment; without this the CLI assumes an internal one and
			// rejects the token. A provider may pick another edition (see
			// Provider.Deployment) — the env builder overrides this entry.
			OwnServiceEditionEnv: "CODEBUDDY_INTERNET_ENVIRONMENT",
			// The editions the account form offers. "" is the hosted service
			// every account used before the control existed; the dedicated and
			// self-hosted ones are the two that need a company domain.
			OwnServiceDeployments: []string{
				"",
				model.ProviderDeploymentInternal,
				model.ProviderDeploymentIOA,
				model.ProviderDeploymentCloudhosted,
				model.ProviderDeploymentSelfhosted,
			},
			OwnServiceExtra: map[string]string{
				"CODEBUDDY_INTERNET_ENVIRONMENT": "cloudhosted",
			},
			// The dedicated and self-hosted editions live at a customer-defined
			// address. There is no environment variable for it: the spawn path
			// passes it as `--settings '{"enterpriseEndpoint":…}'`.
			OwnServiceEndpoint: true,
		},
	})
}
