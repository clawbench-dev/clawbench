package model

import (
	"context"
	"fmt"
	"log/slog"
	"os/exec"
	"sync"
	"time"

	"clawbench/internal/platform"
)

// BackendSpec defines a known AI backend for auto-discovery.
type BackendSpec struct {
	ID                   string   // agent id, e.g. "claude"
	Backend              string   // backend type, e.g. "claude"
	DefaultCmd           string   // command to detect on PATH, e.g. "claude"
	AltCmd               string   // fallback CLI command (e.g. "qodercn" when primary is "qoderclicn"); used for detection if DefaultCmd not found
	NoCLI                bool     // if true, this backend has no CLI binary (the built-in agent); always considered "present"
	Name                 string   // display name, e.g. "Claude"
	Specialty            string   // short description, e.g. "代码编写与推理"
	ThinkingEffortLevels []string // supported thinking effort levels, e.g. ["low","medium","high"]; nil = not supported
	AcpCommand           string   // ACP spawn command for acp-stdio transport, e.g. "kimi --acp"; empty = no ACP support
	ACPLoadSession       bool     // whether the ACP agent truly supports LoadSession (overrides ACP Initialize report)
	// ACPDeleteSession marks an agent that implements session/delete WITHOUT
	// advertising it. The delete probe exists because CodeBuddy does exactly
	// that (issue #707); for every other agent the probe is skipped when the
	// advertisement is absent, because sending the method to an agent that does
	// not implement it can kill its process (measured on mimo, which answers
	// -32601 and then dies).
	ACPDeleteSession bool
	// ACPMCPHTTPUnadvertised marks a backend that accepts HTTP MCP servers in
	// session/new, session/load and session/resume but does NOT advertise
	// mcpCapabilities.http in its InitializeResponse (e.g. agy acp 1.5.x).
	//
	// This SUPPLEMENTS the handshake, it does not override it: the effective
	// value is "advertised || this bit" (see ai.GetMCPCapabilities). That is
	// deliberately unlike ACPLoadSession above, which replaces the report —
	// flipping an http MCP server onto a backend that truly lacks support fails
	// the whole session/new, so a false advertisement must stay authoritative
	// for every backend not named here.
	ACPMCPHTTPUnadvertised bool
	// ACPResumeIsProcessLocal marks an agent whose session/resume only resolves
	// ids created by the CURRENT process — after the process dies the same id
	// must be recovered with session/load instead.
	//
	// Automatic crash recovery (recoverExistingSession) tries session/resume
	// first and only falls back to session/load on -32601 Method not found. An
	// agent that implements resume but scopes it to the process answers with a
	// BUSINESS error (-32603 "Session ... not found") instead, which that path
	// deliberately surfaces as "session is unrecoverable" (it must not silently
	// start a fresh session and lose history). For such an agent every restart
	// would strand the conversation, so recovery must go straight to load.
	//
	// Measured on openclaw 2026.10.6: `openclaw acp` is only a bridge, and the
	// bridge process owns the id→gateway-session map. session/load resolves the
	// same id against the Gateway and DOES restore history (verified by asking
	// the model to recall a seeded secret after a hard kill).
	ACPResumeIsProcessLocal bool
	// ACPRecoversByReportedCwd marks an agent that can RELOCATE an existing
	// session to another directory from inside the conversation. Recovery must
	// then ask the agent where the session actually lives (session/list) before
	// re-attaching, because ACP requires every resume/load to carry the
	// session's own cwd and the agent rejects a stale one.
	//
	// Measured on opencode: its session_move tool (typically into a git
	// worktree) moves the session, the ACP layer neither notifies the client
	// nor exposes a single-session lookup, so after a restart the old project
	// root is rejected with "session ... does not belong to cwd" and the
	// conversation becomes unrecoverable. Other ACP backends do not move a
	// session on their own, so the extra RPC would buy nothing there.
	ACPRecoversByReportedCwd bool
	// ACPUnsolicitedTurns marks an agent that may start a turn on its own
	// AFTER session/prompt already returned end_turn (CodeBuddy's
	// `background_drain`, see docs/dev/codebuddy_acp_extensions.md §4.3).
	//
	// The host cannot see the background work while it runs: the agent sends
	// no task-lifecycle events, so the session looks idle and its connection
	// is a normal idle-sweep candidate. Killing the process discards the
	// agent's in-memory follow-up, and the result never arrives. The sweep
	// therefore keeps such a connection alive for a much longer grace period.
	ACPUnsolicitedTurns bool
	// ContextWindow is the context window (in tokens) to assume for a backend
	// whose adapter reports token counts but NEVER a window. Zero means "no
	// assumption": the context chip stays empty until the agent reports a real
	// window.
	//
	// Measured on Qoder (issue #790): its adapter sends no usage_update at all,
	// so without an assumption the chip would show a used number and no size.
	// 200k matches the CLI's own transcript math (context_usage_ratio =
	// input_tokens / 200000) and its default model's window. This is a
	// per-backend fact, so it lives in the backend's Spec instead of a switch in
	// the shared prompt path.
	ContextWindow int
	InstallCmd    string // npm/pip install command, e.g. "npm install -g @anthropic-ai/claude-code"; empty = not installable
	// LoginCmd is the command the user must run once in a terminal to sign this
	// agent in, e.g. "cmdc login". Empty = the backend does not gate sessions on
	// a sign-in, or it advertises its own instruction. Used only to render the
	// AUTH_REQUIRED error (JSON-RPC -32000) as actionable text instead of a raw
	// JSON-RPC blob.
	LoginCmd string
	// QRLoginCmd starts an interactive sign-in that prints a line of the form
	// `QR_IMAGE=<path>` and then blocks until the user scans the code. Empty =
	// this backend has no in-app QR sign-in and the client may only show
	// LoginCmd. The command is looked up in the registry by the server and is
	// never accepted from a request body.
	QRLoginCmd string
	// LoginHint is the one-line, user-facing sign-in instruction shown when an
	// agent reports an auth failure. It lives next to LoginCmd/QRLoginCmd so a
	// backend's whole login surface is declared in one place; the client must
	// never keep its own backend-id → hint table. Empty = this backend does not
	// gate sessions on a sign-in.
	LoginHint string
	// OfficialToken marks a backend that accepts its own vendor-issued token
	// (CodeBuddy's account token, Claude's ANTHROPIC_API_KEY, Cursor's
	// CURSOR_API_KEY). It is the third model source next to a custom provider
	// and an agent-side login.
	//
	// This is a DECLARATION, not something derived from ProviderEnv: the same
	// environment variable can carry a BYOK key (a custom provider) or the
	// vendor's own key (this bit), and the two mean different things to the
	// user. Only set it after verifying the backend actually accepts its own
	// token — an unverified bit would offer a field that does nothing.
	OfficialToken bool
	SortOrder     int // display/registration order for deterministic BackendRegistry ordering
	// HideTerminalCapability suppresses the ACP Terminal capability for agents
	// whose own background-task registry cannot see host-created terminals
	// (CodeBuddy: every TaskOutput would answer "Background task not found").
	HideTerminalCapability bool
	// HideReadTextFileCapability suppresses fs.readTextFile. Declaring it makes
	// some agents replace their native file reader with the host's (CodeBuddy),
	// which is a downgrade — the agent's own reader is the one its prompts and
	// truncation rules were written for.
	HideReadTextFileCapability bool
	// CommandsReEmitDelay is how long after NewSession the agent's plugin/skill
	// commands may still be loading, so the host should re-emit the command list
	// once more when this elapses. Zero means "commands are complete at
	// NewSession" (every backend except CodeBuddy).
	CommandsReEmitDelay time.Duration
	// NativeSkillsDirs are this backend's own skill directories, relative to
	// the user's home (e.g. ".codebuddy/skills"). A backend can have several:
	// most read only their own dot-directory, but several also read the
	// cross-tool shared ".agents/skills" (where `npx skills` installs).
	// Empty means the backend has no native skill directory. Every agent's
	// native directories are scanned and their skills become visible to all
	// agents (see internal/skill).
	NativeSkillsDirs []string
	// AutoLoadsNativeSkills is true when the backend itself loads
	// NativeSkillsDirs into the model's context. Such a backend's own skills
	// are NOT injected by ClawBench (that would duplicate them), but they still
	// shadow same-named skills from lower-priority sources.
	//
	// Getting this wrong in the TRUE direction is the dangerous one: a backend
	// that does not actually load its directory would then receive no skills at
	// all. Verify against the real CLI before setting it — grep the installed
	// binary/package for "SKILL.md" or "available_skills", and confirm the
	// transport ClawBench uses (an agent's ACP command) shares that code path.
	AutoLoadsNativeSkills bool
	// HostsSkillTools is true when the backend ships skill_list / skill_read, so
	// the prompt must tell the model to open a skill BY NAME with that tool
	// instead of fetching the SKILL.md path with its file tools.
	//
	// Those tools ignore the work-dir fence, which is what makes a ticked skill
	// readable in a sandboxed turn. Naming the wrong access method for a backend
	// is silent: the model follows the instruction it was given, the sandbox
	// refuses the path, and every ticked skill stops working.
	//
	// True only for the built-in agent today (internal/agentcore/tools/skill.go).
	// An external CLI's file tools are its own, so for those the path stays the
	// only way in and this must stay false.
	HostsSkillTools bool

	// Builtin marks a backend whose tools are implemented by ClawBench itself
	// rather than by an external CLI. Such a backend has no install command, no
	// login and no external command line — the UI must hide those instead of
	// offering fields that do nothing, and the settings page must not present
	// the tool grant as if it applied to a CLI that would ignore it.
	//
	// MCP is NOT part of that list: the built-in agent runs its own MCP client
	// (internal/mcp) and receives the same per-agent mcp_servers policy as an
	// ACP backend.
	//
	// Appended (not inserted) so adding it does not re-align every field above
	// (a cosmetic churn that hides the real change in review).
	Builtin bool
	// MCPUnsupported marks a backend the probe measured as accepting the
	// `mcpServers` field and then ignoring it completely.
	//
	// Measured 2026-10-19 (docs/dev/acp_mcp_probe_results.md): session/new
	// succeeds, no error, and the tool never appears — two turns each, so this
	// is not a slow-start artifact. Filtering here (rather than only graying the
	// UI) matters because the default policy is `all`: without this flag every
	// user would hit the silently-ineffective case by default, which is exactly
	// what the UI is supposed to prevent.
	//
	// This used to be a central map in model/mcp.go. It is a fact about ONE
	// backend, so it belongs in that backend's Spec: the map made every new
	// backend edit a file in another package.
	MCPUnsupported bool
	// MCPRejectsSSE marks a backend whose adapter fails session/new outright
	// when given an `sse` server (codex: RequestError.invalidRequest), so the
	// settings UI must refuse that transport instead of letting the turn die.
	//
	// Distinct from MCPUnsupported: that one accepts and ignores, this one
	// rejects loudly. Both are facts about one backend, so both live here —
	// the UI used to keep its own list of backend ids, which meant every new
	// backend had to remember to edit a Vue file.
	MCPRejectsSSE bool
	// MCPAttachesAsync marks a backend that attaches the injected servers
	// asynchronously AFTER session/new returns, so a tool from an
	// MCP-provided server is simply not there for the first moments of the
	// first turn. Not an error — the UI shows a "may take a moment" hint
	// instead of pretending the config was ignored.
	MCPAttachesAsync bool
	// ListSessionsOmitsEmptyTitle marks a backend whose on-disk session list
	// includes entries the CLI itself would never show, because they have no
	// title (codex): placeholders created before the first prompt. The session
	// drawer hides them.
	ListSessionsOmitsEmptyTitle bool
}

// LoadBackendSpecs is set by the backends package at init time to provide
// BackendSpec entries from all registered backend plugins. Uses function-variable
// injection to avoid import cycles (model cannot import backends).
var LoadBackendSpecs func() []BackendSpec

// The per-capability lookups (CLI, mid-turn, splits-reply) used to live here as
// three separate function variables. They are now one snapshot — see
// LookupBackendCapabilities in backend_capabilities.go — so a caller asks once
// instead of knowing which field to inspect.

// CustomACPBackend is the backend ID carried by user-defined ACP agents
// (issue #557). It deliberately appears in NO registry entry:
//
//   - model.RefreshAgents rewrites acp_command for every row whose backend
//     matches a registered spec, so a custom agent must not borrow a built-in
//     ID or its spawn command would be replaced on the next rescan.
//   - Every FindSpecByBackend consumer treats a nil spec as "no spec-derived
//     capability", which is exactly right for an agent whose capabilities can
//     only come from the agent itself at runtime.
//
// It is a single constant rather than one per agent because the per-agent
// identity is the agent ID; the backend name only ever reaches UI labels.
const CustomACPBackend = "custom-acp"

// BackendRegistry lists all known AI backends for auto-discovery.
// Populated lazily from backend plugins via GetBackendRegistry().
// Direct reads should use GetBackendRegistry() to ensure initialization.
var BackendRegistry []BackendSpec

var backendRegistryOnce sync.Once

// GetBackendRegistry returns the populated BackendRegistry, initializing it
// lazily on first call from backend plugin specs. This ensures all backend
// sub-package init()s have completed before the registry is built.
func GetBackendRegistry() []BackendSpec {
	backendRegistryOnce.Do(func() {
		if LoadBackendSpecs != nil {
			BackendRegistry = LoadBackendSpecs()
		}
	})
	return BackendRegistry
}

// CheckCLIExists checks whether a CLI command is available on the system.
// It first tries `cmd --version` with a 5-second timeout.
// If that fails, it falls back to exec.LookPath — some CLIs (especially Node.js ones)
// may return non-zero exit codes for --version when run without a TTY or in certain
// environments, but the binary itself is still present and functional.
func CheckCLIExists(cmd string) bool {
	if cmd == "" {
		return false
	}

	// Primary check: run `cmd --version`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	probe := exec.CommandContext(ctx, cmd, "--version")
	platform.HideWindow(probe)
	err := probe.Run()
	if err == nil {
		return true
	}

	// Fallback: check if the binary exists on PATH
	// This handles cases where --version fails (non-zero exit, timeout, etc.)
	// but the CLI is actually installed and usable for its primary function.
	if _, lookupErr := exec.LookPath(cmd); lookupErr == nil {
		slog.Warn("CLI --version failed but binary found on PATH, keeping agent",
			"cmd", cmd, "version_error", err)
		return true
	}

	slog.Warn("CLI not found on PATH",
		"cmd", cmd, "version_error", err)
	return false
}

// VendorCLIPresent reports whether this machine has a vendor's CLI, using the
// same predicate the scan uses: a NoCLI vendor (the in-process built-in) is
// always present, and a vendor with an alternate binary name counts when
// EITHER name resolves.
//
// One helper because two places ask the question — the scan (which writes
// harnesses.detected) and the "add a harness" endpoint (which stamps a new
// row) — and they must not disagree: a row created as "not detected" is
// disabled in the wizard and in the harness picker until the next scan.
func VendorCLIPresent(spec BackendSpec) bool {
	if spec.NoCLI {
		return true
	}
	if CheckCLIExistsErr(spec.DefaultCmd) == nil {
		return true
	}
	return spec.AltCmd != "" && CheckCLIExistsErr(spec.AltCmd) == nil
}

// CheckCLIExistsErr returns an error describing why the CLI is not available,
// or nil if the CLI is available. This is used for more specific error reporting.
// It is a variable so it can be overridden in tests.
var CheckCLIExistsErr = checkCLIExistsErr

func checkCLIExistsErr(cmd string) error {
	if cmd == "" {
		return fmt.Errorf("empty command")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	probe := exec.CommandContext(ctx, cmd, "--version")
	platform.HideWindow(probe)
	err := probe.Run()
	if err == nil {
		return nil
	}

	_, lookupErr := exec.LookPath(cmd)
	if lookupErr == nil {
		// Binary exists but --version failed — CLI is still available
		return nil
	}

	return fmt.Errorf("CLI %q not found on PATH: %w", cmd, lookupErr)
}

// FindSpecByBackend returns the BackendSpec for the given backend type, or nil.
func FindSpecByBackend(backend string) *BackendSpec {
	registry := GetBackendRegistry()
	for i := range registry {
		if registry[i].Backend == backend {
			return &registry[i]
		}
	}
	return nil
}

// BackendSupportsQRLogin reports whether the backend can start an in-app QR
// sign-in (BackendSpec.QRLoginCmd) instead of only printing a terminal command.
// The client uses it to decide whether an auth failure can offer "scan to sign
// in"; today doubao is the only backend that declares one.
func BackendSupportsQRLogin(backend string) bool {
	spec := FindSpecByBackend(backend)
	return spec != nil && spec.QRLoginCmd != ""
}

// BackendLoginHint returns the backend's declared sign-in instruction, or ""
// when it needs no sign-in. The client renders this verbatim; it must not
// reconstruct one from the backend id.
func BackendLoginHint(backend string) string {
	spec := FindSpecByBackend(backend)
	if spec == nil {
		return ""
	}
	return spec.LoginHint
}

// BackendLoginCmd returns the backend's declared sign-in command (e.g.
// "cmdc login"), or "" when it needs no sign-in. It travels alongside the
// prose hint as a STRUCTURED field so the client can offer "run in terminal"
// without scraping the command back out of localized prose.
func BackendLoginCmd(backend string) string {
	spec := FindSpecByBackend(backend)
	if spec == nil {
		return ""
	}
	return spec.LoginCmd
}

// BackendContextWindow returns the context window assumed for a backend that
// never reports one (BackendSpec.ContextWindow), or 0 when nothing is assumed.
//
// Callers must treat 0 as "unknown", not as an empty window: a real window seen
// on the wire always wins over this assumption.
func BackendContextWindow(backend string) int {
	spec := FindSpecByBackend(backend)
	if spec == nil {
		return 0
	}
	return spec.ContextWindow
}

// BackendSupportsOfficialToken reports whether the backend accepts its own
// vendor-issued token (BackendSpec.OfficialToken).
func BackendSupportsOfficialToken(backend string) bool {
	spec := FindSpecByBackend(backend)
	return spec != nil && spec.OfficialToken
}

// BackendOfficialTokenName is the backend's display name, used by the client
// to build the localized label ("<name> 官方 Token" / "<name> official token").
// Empty when the backend has no official token.
//
// Only the name travels from the server: the "官方 Token" wording is a
// translation, so it belongs in the client's locale files, not in Go source.
func BackendOfficialTokenName(backend string) string {
	spec := FindSpecByBackend(backend)
	if spec == nil || !spec.OfficialToken {
		return ""
	}
	return spec.Name
}

// BackendOfficialTokenProtocol is the provider protocol an official-token row
// is stored under.
//
// A backend with its own service (CodeBuddy, Cursor) stores it as a private
// provider tied to that backend. A backend whose official token is its native
// API key (Claude, Grok) stores it under that wire protocol with no endpoint.
// Empty means the backend has no official token.
func BackendOfficialTokenProtocol(backend string) string {
	spec := FindSpecByBackend(backend)
	if spec == nil || !spec.OfficialToken {
		return ""
	}
	if ProviderSupportsOwnService(backend) {
		return ProviderProtocolPrivate
	}
	pe, ok := providerEnvSpec(backend)
	if !ok {
		return ""
	}
	for _, row := range []struct {
		protocol string
		env      *ProtocolEnv
	}{
		{ProviderProtocolAnthropic, pe.Anthropic},
		{ProviderProtocolOpenAI, pe.OpenAI},
		{ProviderProtocolGemini, pe.Gemini},
	} {
		if row.env != nil && (row.env.APIKey != "" || row.env.AuthToken != "") {
			return row.protocol
		}
	}
	return ""
}

// FindBackendSpecByDefaultCmd resolves a backend by the command it is detected
// with.
//
// An empty command resolves to nothing. Without that guard, any backend with no
// CLI command (NoCLI ones such as builtin) matches "" and a caller probing an
// empty command would be handed an unrelated backend.
func FindBackendSpecByDefaultCmd(cmd string) *BackendSpec {
	if cmd == "" {
		return nil
	}
	registry := GetBackendRegistry()
	for i := range registry {
		if registry[i].DefaultCmd == cmd {
			return &registry[i]
		}
	}
	return nil
}

// CanDiscoverModels returns true if the spec supports model discovery via the registry.
func CanDiscoverModels(spec BackendSpec) bool {
	return HasModelSource(spec.Backend)
}

// Backends that support model refresh, for diagnostics and the settings UI.
// Prefer HasModelSource for a single backend.
func BackendsWithModelDiscovery() []string {
	return RegisteredModelSources()
}

// SetBackendRegistryForTest installs a synthetic backend registry and returns a
// restore function. Tests that assert spec-driven behavior need it because the
// real registry is populated from the backend plugin packages, which most unit
// tests do not import (that would be an import cycle).
//
// The snapshot is taken through GetBackendRegistry(), not read off
// BackendRegistry: the real registry is populated lazily by a sync.Once, so a
// direct read before the first caller sees nil. Restoring that nil would put
// the process into a state it can never leave — the Once is already spent, so
// nothing would ever populate BackendRegistry again, and every later test in
// the binary (and the production code path it exercises) would see an empty
// backend registry.
//
// It writes the package-level BackendRegistry without synchronization, which is
// what every other reader (GetBackendRegistry and the tests that assign the var
// directly) also does. A test that overrides the registry must therefore NOT run
// in parallel: two such tests would race on the variable and each could restore
// the other's snapshot. Do not add t.Parallel to a test that calls this.
func SetBackendRegistryForTest(specs []BackendSpec) func() {
	old := GetBackendRegistry()
	snapshot := make([]BackendSpec, len(old))
	copy(snapshot, old)

	BackendRegistry = specs
	return func() { BackendRegistry = snapshot }
}
