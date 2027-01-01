package model

import (
	"sort"
	"strings"
	"sync"

	"clawbench/internal/cardkit"
)

// AgentModel represents a model option for an agent.
type AgentModel struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Default bool   `json:"default"`
	// Price is the per-million-token list price shown next to this model in the
	// picker (issue #643). It is DERIVED from the catalog snapshot at response
	// time by WithPrices and must never be persisted: the snapshot refreshes
	// weekly, so a stored copy would freeze last month's number. Nil means no
	// trustworthy price — the picker then shows no tag at all.
	Price *ModelPrice `json:"price,omitempty"`
	// Credits is the agent's own billing multiplier for this model, verbatim as
	// the agent reports it (CodeBuddy: "x0.06 credits"; issue #657). Unlike
	// Price it is agent-owned metadata, not a catalog derivation, so it IS
	// persisted with the model list and replaced on every discovery/refresh.
	// Empty means the agent does not publish one — the picker then shows the
	// price tag instead (or nothing).
	Credits string `json:"credits,omitempty"`
	// Provider is the display name of the model provider this entry came from.
	//
	// Only set for a backend that offers models from SEVERAL providers at once
	// (the built-in agent, see SelectableProviderModels). Empty means the model
	// belongs to the backend's own discovery or to its single bound provider —
	// the picker renders those without a group heading.
	Provider string `json:"provider,omitempty"`
	// ProviderID is the row behind Provider. The picker echoes it back when the
	// user picks one of these models; the id in ID carries the same number.
	ProviderID int64 `json:"providerId,omitempty"`
}

// Agent represents an AI agent with its own system prompt, backend, and models.
// AgentModelSources is the three-way model-source capability of one agent's
// backend. See Agent.ModelSources.
type AgentModelSources struct {
	Login    bool `json:"login"`
	Custom   bool `json:"custom"`
	Official bool `json:"official"`
}

type Agent struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// HarnessID is the harnesses row this agent runs on (an AI harness
	// instance). It is the ONLY persisted AI-side fact on the agent: the
	// vendor, the ACP command and the capability snapshot are read from that
	// row and derived into the fields below at load time.
	HarnessID            string       `json:"harnessId"`
	Specialty            string       `json:"specialty"`
	Backend              string       `json:"backend"`
	Models               []AgentModel `json:"models"`
	ThinkingEffort       string       `json:"thinkingEffort"`       // agent's default thinking effort; not modified by user preference
	ThinkingEffortLevels []string     `json:"thinkingEffortLevels"` // valid levels for this backend, e.g. ["low","medium","high","xhigh"]
	PreferredMode        string       `json:"preferredMode"`        // user's preferred ACP mode; empty = use agent's default
	PreferredModel       string       `json:"preferredModel"`       // user's preferred model; empty = use BaseModelID()
	// PreferredThinkingEffort is the user's DEFAULT thinking effort, configured
	// in Settings or by the drawer's star button. It applies to every session
	// that has no pick of its own — nothing in a chat session ever writes it.
	PreferredThinkingEffort string `json:"preferredThinkingEffort"` // user's preferred thinking effort; empty = use ThinkingEffort
	// PreferredConfigOptions holds the values the user configured as the
	// agent's DEFAULT for its own generic config options (issue #746). Key =
	// model id, inner key = the wire config id the agent advertised (e.g.
	// "fast-mode"), value = the wire value ("on", "true", …).
	//
	// Keyed by model because the option LIST is model-scoped: codex only
	// advertises "Fast mode" for models with a fast tier. Written ONLY by an
	// explicit "set as default" action: the settings page (the agent's default
	// model) or the session drawer's star button (the model that session runs).
	// A plain pick made in a chat session stays in that session's context_state
	// and never lands here — otherwise every other conversation on the same
	// model would inherit it.
	PreferredConfigOptions map[string]map[string]string `json:"preferredConfigOptions,omitempty"`
	// RuntimeSystemPrompt is the fully composed prompt (shared prefix + the
	// user's own text). It is a RUNTIME-ONLY value: composed on every load by
	// LoadAgentsIntoMemoryFromDB and never persisted.
	//
	// It is deliberately not a stored column. Persisting a composed prompt
	// freezes whatever the shared prefix looked like at the time, so a later
	// change to the built-in prompt is appended after that frozen copy and has
	// no effect. Only CustomSystemPrompt is durable; this field is derived.
	RuntimeSystemPrompt string `json:"-"`

	// Transport is DERIVED at load time (see DeriveTransport), never stored or
	// patched. There are only two values: "acp-stdio" for an agent with a
	// command, "in-process" for the built-in agent. Empty means the agent has
	// neither and cannot start.
	Transport  string `json:"transport"`
	AcpCommand string `json:"acpCommand,omitempty"` // acp-stdio: spawn command, e.g. "kimi --acp"

	// CustomSystemPrompt is the user's own prompt text — the only prompt value
	// that is persisted. At runtime LoadAgentsIntoMemoryFromDB composes
	// RuntimeSystemPrompt = shared prompt + CustomSystemPrompt, so changing the
	// built-in prompt always takes effect and can never corrupt stored text.
	CustomSystemPrompt string `json:"customSystemPrompt"`

	// Avatar is a user-configured avatar: either a raw SVG string generated
	// client-side by DiceBear, or a `data:image/...` URI produced by the image
	// upload path. Empty means "use the built-in per-backend brand icon". Both
	// shapes are stored verbatim so the server can validate them (see
	// internal/avatar.Validate). It is a plain persisted column, like
	// CustomSystemPrompt.
	Avatar string `json:"avatar"`

	// AvatarStyle / AvatarSeed record HOW a generated avatar was made, so the
	// settings picker can reopen it on the same tile/seed and the user can
	// regenerate or restyle it later. Empty for an uploaded image (the data URI
	// is its own source) and for avatars created before provenance was stored.
	// Both are opaque strings: the server does not own the frontend style
	// catalog, so it only caps their length.
	AvatarStyle string `json:"avatarStyle"`
	AvatarSeed  string `json:"avatarSeed"`

	// ModelsAutoDetected indicates whether Models were filled by auto-discovery
	// rather than user-defined. RefreshAgents uses it to decide which agents
	// should have their models updated by discovery.
	ModelsAutoDetected bool `json:"-"`

	// CanRefreshModels indicates whether this agent supports model refresh via the API.
	// Computed from BackendRegistry at load time based on whether the backend spec
	// has model discovery capability (registered via RegisterModelSource).
	CanRefreshModels bool `json:"canRefreshModels"`

	// SupportsQRLogin reports that this agent's backend can start an in-app QR
	// sign-in (BackendSpec.QRLoginCmd), so the client can offer "scan to sign in"
	// wherever it explains an auth failure. Runtime-only; computed on load from
	// the backend spec, never persisted.
	SupportsQRLogin bool `json:"supportsQRLogin,omitempty"`

	// LoginHint is the backend-declared, user-facing sign-in instruction
	// (BackendSpec.LoginHint). The failure banner renders it when the agent
	// reports an auth error, so every backend explains its own login method
	// without the client keeping a backend-id table. Runtime-only.
	LoginHint string `json:"loginHint,omitempty"`

	// LoginCmd is the backend-declared sign-in command (BackendSpec.LoginCmd),
	// e.g. "cmdc login". It travels NEXT TO LoginHint so the client can offer
	// "run in terminal" without scraping the command out of localized prose.
	// Runtime-only.
	LoginCmd string `json:"loginCmd,omitempty"`

	// ModelsSyncing reports that a capability probe is running for this agent
	// right now, i.e. the model / mode / thinking lists are being fetched.
	//
	// This is what the chat surface draws its waiting mask from. It is NOT the
	// same as "never asked yet": opening an EXISTING session starts no probe,
	// so a mask keyed on "never asked" would show "syncing…" for something that
	// is not syncing and leave the user waiting out a timer. Runtime-only, never
	// persisted, never marshaled on its own — handler.gateUnconfirmedACPModels
	// fills it in per request.
	ModelsSyncing bool `json:"modelsSyncing,omitempty"`

	// ModelsSyncAttempt is a counter that changes every time a new automatic
	// probe starts for this agent. It lets the client tell "the same failure
	// again" from "the failure I already dismissed": the message is often
	// byte-identical (auth errors are deterministic), so a key built from the
	// reason alone would suppress the second report.
	//
	// Runtime-only and in-memory: it describes the current process's attempts,
	// not the agent. A restart starts at 0, which only means an old dismissal
	// no longer matches — a failure after a restart should be shown again.
	ModelsSyncAttempt int `json:"modelsSyncAttempt,omitempty"`

	// ModelsSyncError carries the reason the most recent capability probe FAILED,
	// verbatim from the agent (many name the exact login command to run).
	//
	// Empty means the last attempt succeeded or none has run. The chat surface
	// shows this when a wait ends badly: a mask that simply vanished left the
	// user with an empty picker and no idea why.
	//
	// Runtime-only, like ModelsSyncing — it describes the last ATTEMPT, not the
	// agent, so it is never persisted.
	ModelsSyncError string `json:"modelsSyncError,omitempty"`

	// ACPInitialized is TRUE once the agent's runtime has answered a capability
	// probe (session/new succeeded), regardless of whether it returned any
	// models. It is the persisted answer to "have we asked this agent yet?".
	//
	// Distinct from a successful probe that found nothing: an agent that simply
	// publishes no model list (openclaw, kimi, qodercn) is initialized after the
	// first answer and must never be treated as "still setting up" again.
	//
	// A FAILED probe (no login, no network, timeout) deliberately does NOT set
	// it — that failure says nothing about the agent's shape, and the user may
	// fix the login and expect the list to arrive on the next attempt.
	//
	// Persisted so it survives a restart; the in-memory variant this replaced
	// reset on every boot and re-locked agents that had already answered.
	ACPInitialized bool `json:"-"`

	// BackendHasSpec reports whether this agent's backend has a BackendSpec
	// registry entry, i.e. whether auto-discovery owns its `acp_command`
	// (RefreshAgents rewrites that column by backend on every rescan/startup).
	//
	// Computed at load time and echoed on the wire so the settings UI applies
	// the same predicate as the PATCH guard: an agent with no spec (a YAML one,
	// or a custom ACP agent) can have its command edited; a spec-backed one
	// cannot, because the edit would silently revert.
	BackendHasSpec bool `json:"backendHasSpec"`

	// BuiltinBackend reports whether this agent's tools are implemented by
	// ClawBench itself (the built-in agent) rather than by an external CLI.
	//
	// The settings UI uses it to hide fields that would do nothing for such an
	// agent — the CLI command, the install command, the MCP section, the
	// skills section — and to show the tool-grant editor instead. Echoing the
	// flag (rather than letting the client match on the backend id) keeps one
	// definition of "built-in" on the server.
	BuiltinBackend bool `json:"builtinBackend"`

	// SupportsMidTurn indicates whether this agent's backend can inject a
	// message into a turn that is ALREADY RUNNING instead of queueing it for the
	// next one. Computed at load time from the backend's mid-turn policy
	// (model.BackendSupportsMidTurn). Drives the queued-message action label:
	// true → "insert into the current reply", false → "interrupt and send".
	SupportsMidTurn bool `json:"supportsMidTurn"`

	// The four MCP / session-list facts below are echoed so the settings UI stops
	// matching on backend ids. Each is asked ONCE of the backend spec and carried
	// to the client as its own field; a new backend then declares the fact in its
	// own Spec and no Vue file needs editing.
	//
	// MCPUnsupportedBackend: probe measured the backend accepting `mcpServers`
	// and ignoring it entirely.
	MCPUnsupportedBackend bool `json:"mcpUnsupportedBackend"`
	// MCPRejectsSSE: an `sse` server fails session/new outright on this backend.
	MCPRejectsSSE bool `json:"mcpRejectsSse"`
	// MCPAttachesAsync: injected servers attach AFTER session/new, so a tool may
	// be briefly missing on the first turn.
	MCPAttachesAsync bool `json:"mcpAttachesAsync"`
	// ListSessionsOmitsEmptyTitle: the on-disk session list contains untitled
	// placeholders the CLI itself would not show; the drawer hides them.
	ListSessionsOmitsEmptyTitle bool `json:"listSessionsOmitsEmptyTitle"`

	// SortOrder determines display order in agent list; lower values first.
	SortOrder int `json:"sortOrder"`

	// AutoApprove defaults new sessions of this agent to auto-approve ON.
	// On session creation, service.CreateSession initializes the new row's
	// chat_sessions.auto_approve from this value, so the choice is persisted
	// rather than living only in frontend state. It is a creation-time
	// snapshot: changing this default later does not rewrite existing sessions,
	// and the user can still toggle it per session in the session drawer.
	AutoApprove bool `json:"autoApprove"`

	// Disabled hides this agent from every NEW-ENTRY picker (new session, new
	// task, group member add) while leaving existing sessions and tasks
	// untouched — those keep running so the user can clean them up (deletion is
	// blocked while any remain). The default agent can never be disabled. The
	// filter is applied client-side (useAgents.selectableAgents) with a
	// server-side fallback on the create endpoints, so an old client or a race
	// cannot slip a disabled agent into a new session/task.
	Disabled bool `json:"disabled"`

	// ProjectID scopes this agent to a single project when non-nil: it is then
	// visible only in that project (and hidden from every other project's
	// settings list and new-entry pickers). nil means global — visible in every
	// project. The id is a projects.id, matching the terminal_quick_commands /
	// chat_quick_send convention (NULL = global, value = project-only).
	//
	// Existing sessions/tasks are deliberately NOT re-scoped: the visibility
	// filter only gates NEW entries and the settings list, so a session created
	// while the agent was global keeps working after it is scoped.
	ProjectID *int64 `json:"projectId,omitempty"`

	// ProviderID binds this agent to a model provider (providers.id). nil means
	// the agent keeps using its CLI's own configuration. The provider supplies
	// the endpoint + credential through environment variables at spawn time; the
	// model list is deliberately untouched (the agent's own discovery still
	// decides which model ids are offered).
	ProviderID *int64 `json:"providerId,omitempty"`

	// ProviderProtocols lists the wire protocols this agent's backend can be
	// pointed at, computed at load time from model.ProviderEnvSpec. An empty
	// list means the backend cannot take a provider at all (the settings UI
	// greys out the picker instead of letting the user create a binding that
	// would fail on the next turn).
	ProviderProtocols []string `json:"providerProtocols,omitempty"`

	// ProviderKeyOnly marks a backend that takes only a credential (cursor,
	// commandcode). Its ProviderProtocols list is empty, yet a provider with no
	// endpoint is still a valid binding — the settings UI must not hide the
	// picker for those.
	ProviderKeyOnly bool `json:"providerKeyOnly,omitempty"`

	// ModelSources is the three-way model-source capability of this agent's
	// backend, computed at load time:
	//
	//   - Login:    it can sign in with its own account (LoginHint/LoginCmd/QR)
	//   - Custom:   it can take a provider with an address + key (BYOK)
	//   - Official: it accepts the vendor's own token (BackendSpec.OfficialToken)
	//
	// The settings page renders exactly one of these as the current source and
	// greys out the ones that are false. All false means "decided by the agent's
	// own configuration" (custom ACP).
	ModelSources AgentModelSources `json:"modelSources"`

	// OfficialTokenName is the user-facing name of that token, e.g.
	// "CodeBuddy 官方 Token". Empty when Official is false.
	OfficialTokenName string `json:"officialTokenName,omitempty"`
	// OfficialTokenProtocol is the provider protocol an official-token row is
	// stored under (private for own-service backends, the native wire protocol
	// otherwise). Empty when Official is false.
	OfficialTokenProtocol string `json:"officialTokenProtocol,omitempty"`

	// CatalogModels is a runtime-only fallback for agents whose backend has not
	// reported its model list yet (ACP before the first session). It comes from
	// the authoritative catalog and is used ONLY to configure a default — the
	// turn keeps leaving the model to the agent until ACP confirms a list.
	CatalogModels []AgentModel `json:"catalogModels,omitempty"`

	// ProviderModels is a runtime-only list of the bound provider's curated
	// models, already rendered in the form this backend accepts (see
	// ProviderModelIDFor). The settings picker groups them under their own
	// heading so the user can tell a model's source apart (issue #651); they are
	// also present in Models, which is the list the turn resolves against.
	ProviderModels []AgentModel `json:"providerModels,omitempty"`

	// ProviderConfigBackend is true when the backend receives its provider by
	// editing a CLI config file (codex) instead of environment variables. The
	// settings UI asks for explicit consent before such a binding, and the
	// server requires confirm_config_write.
	ProviderConfigBackend bool `json:"providerConfigBackend,omitempty"`

	// ProviderConfigDirBackend is true when the backend gets a private config
	// DIRECTORY per agent instead of a shared file. It needs its own consent
	// text: nothing outside ClawBench's data dir is modified, and there is no
	// backup to speak of.
	ProviderConfigDirBackend bool `json:"providerConfigDirBackend,omitempty"`

	// ProviderConfigSecretInFile is true when that private file has to hold the
	// API key in clear text (no ${ENV} reference syntax). The consent dialog
	// says so instead of implying the key stays out of the file.
	ProviderConfigSecretInFile bool `json:"providerConfigSecretInFile,omitempty"`

	// ProviderConfigPath is the file (or, for a shared-file backend, the list of
	// files) a binding would write, shown in the consent dialog. Computed at
	// load time so the client never has to reconstruct a path it does not own.
	ProviderConfigPath string `json:"providerConfigPath,omitempty"`

	// MCPServers is this agent's MCP checklist — which servers it gets.
	//
	// Only the CHECKLIST lives here, never the definitions: a definition carries
	// API keys, and storing a copy per agent would scatter them and require the
	// user to edit N records to rotate one key.
	//
	// Zero value = nothing explicitly picked or unpicked, which by the default
	// table means every server is on (see ServerPicked): adding a server does
	// not require ticking every agent.
	MCPServers MCPServerPolicy `json:"mcpServers"`

	// KBCollections is this agent's knowledge-base checklist — which
	// collections it may read and write.
	//
	// 存的是知识库编号（不是名字：知识库可以改名）。零值 = 两份名单都空，
	// 按默认表读作「全勾」（见 CollectionPicked），所以新建的知识库自动对
	// 所有专家生效。
	KBCollections KBCollectionPolicy `json:"kbCollections"`

	// SkillAllow is the set of skills this agent explicitly TICKED (canonical
	// names). It is the "勾上" half of the per-agent skill checklist; the other
	// half is SkillUnpicked.
	//
	// 勾没勾的判定（见 skill 包的 picked）：在 SkillAllow 里 → 勾；在
	// SkillUnpicked 里 → 不勾；两边都没写 → 按默认表（系统内置、自我提升维护的技能、应用自带、
	// 你主动加的默认勾上；扫描发现的默认不勾）。所以新加的技能不用写任何专家
	// 记录就自动勾上，扫描发现的那一类要手动勾。
	//
	// The agent's own native skills are never injected and never need an entry —
	// see internal/skill.InjectedForProject.
	//
	// Stored as canonical names (model.CanonicalSkillName). An entry whose skill
	// disappears is harmless and is kept, so a skill that comes back (a repo
	// re-cloned, a directory restored) resumes without being re-ticked.
	SkillAllow []string `json:"skillAllow"`

	// SkillUnpicked is the set of skills this agent explicitly UNTICKED. See
	// SkillAllow for the decision rule.
	SkillUnpicked []string `json:"skillUnpicked,omitempty"`

	// ToolPolicy is the tool grant for backends whose tools ClawBench itself
	// implements (the built-in agent). It is ignored by every external backend:
	// their tools live inside the CLI, so the only way to restrict them is a
	// flag that backend understands, not a field here.
	//
	// Zero value grants nothing (see ToolPolicy) — an agent whose policy was
	// never set can chat but cannot read, write or execute.
	ToolPolicy ToolPolicy `json:"toolPolicy"`

	// SkipProjectContext turns off injection of the project's context files
	// (AGENTS.md / CLAUDE.md) into this agent's system prompt.
	//
	// Only the built-in backend honors it — external backends read those files
	// themselves, and the flag that silences them is theirs, not ours.
	//
	// Zero value means "inject", i.e. the pi-compatible default: a row written
	// before this column existed must not lose its project rules.
	SkipProjectContext bool `json:"skipProjectContext"`

	// SourceApp / SourceKey mark an agent that was materialized from an
	// installed app's manifest. Empty means an ordinary agent.
	//
	// SourceApp is the app id (the directory name), SourceKey is the agent id
	// inside that app's manifest. The pair is the only ownership key: a
	// backend switch keeps both, so app upgrades and uninstalls still find the
	// row even though its backend changed.
	SourceApp string `json:"sourceApp,omitempty"`
	SourceKey string `json:"sourceKey,omitempty"`

	// ToolPolicyCustom records that the user changed the three tool grants
	// (fs.read / fs.write / exec) after the app created this agent.
	//
	// The app's manifest only seeds those three bits. A later app upgrade
	// re-applies the manifest value only while this is false; once the user
	// has touched them, their choice wins. The other ToolPolicy fields
	// (work-dir restriction, budgets) are always user-owned and never affect
	// this flag.
	ToolPolicyCustom bool `json:"-"`

	// DelegationModels is the agent's list of delegation models: models a
	// sub-task may run on, each with the user's condition for using it (see
	// model.DelegationModel). Built-in backend only; every other backend
	// ignores it. Empty = no delegation model.
	DelegationModels []DelegationModel `json:"delegationModels,omitempty"`
}

// SkillAllowSet returns the canonical names this agent explicitly ticked, as a
// set for the injection filter. Nil means nothing was ticked.
func (a *Agent) SkillAllowSet() map[string]bool {
	if a == nil {
		return nil
	}
	return canonicalSkillSet(a.SkillAllow)
}

// SkillUnpickedSet returns the canonical names this agent explicitly unticked.
func (a *Agent) SkillUnpickedSet() map[string]bool {
	if a == nil {
		return nil
	}
	return canonicalSkillSet(a.SkillUnpicked)
}

func canonicalSkillSet(names []string) map[string]bool {
	if len(names) == 0 {
		return nil
	}
	out := make(map[string]bool, len(names))
	for _, name := range names {
		if key := CanonicalSkillName(name); key != "" {
			out[key] = true
		}
	}
	return out
}

// DefaultModelID returns the default model ID for this agent.
//
// A bound provider that curates its models wins: its list is the only set the
// endpoint is known to serve, so a preference outside it would 404. Without a
// curated list the priority is the old one:
// PreferredModel > first model with Default:true > first model in list > "".
//
// Ids resolved from the provider go through ProviderModelIDFor: some backends
// (opencode) address a model as "<provider>/<model>", so the bare id the
// provider stores would be rejected on the first turn (issue #651).
//
// A pin that names one of the agent's OWN models is the exception — see
// providerModelID: a binding does not take the backend's native models away.
//
// The preference is checked in BOTH forms. The picker hands back the namespaced
// id while the provider may store either form (a gateway that namespaces its own
// ids, like "openai/gpt-4o", stores the namespaced one) — comparing a single
// form silently ignores the user's pick and falls back to the provider default.
func (a *Agent) DefaultModelID() string {
	// A provider-scoped pin names its own provider. Only the built-in agent
	// produces these (it can run several providers), and its preference must
	// survive a rebind: comparing the scoped form against the bound provider's
	// bare list would drop the pick and silently fall back to a default.
	if pid, bare, ok := ParseProviderScopedModelID(a.PreferredModel); ok {
		if p := GetProvider(pid); p != nil && containsString(p.Models, bare) {
			return a.PreferredModel
		}
	}
	if p := a.Provider(); p != nil && len(p.Models) > 0 {
		return a.boundProviderDefaultModel(p)
	}
	// An uncurated provider still has to honor a pin: the "custom…" escape
	// hatch exists exactly for an endpoint that publishes no model list.
	if p := a.Provider(); p != nil && a.PreferredModel != "" && a.providerAcceptsPin(p, a.PreferredModel) {
		return a.providerModelID(p, a.PreferredModel)
	}
	if a.PreferredModel != "" {
		// A scoped pin whose provider is gone (or no longer serves it) cannot
		// run. Returning it would put a dead id on the chip and mark it as the
		// current model, while the turn actually falls back to the binding.
		if _, _, scoped := ParseProviderScopedModelID(a.PreferredModel); !scoped {
			return a.PreferredModel
		}
	}
	return a.selectableDefaultModelID()
}

// boundProviderDefaultModel resolves the default model of a curated provider:
// the user's pin when the endpoint can accept it, otherwise the provider's
// default model, otherwise the first listed.
func (a *Agent) boundProviderDefaultModel(p *Provider) string {
	if pref := a.PreferredModel; pref != "" && a.providerAcceptsPin(p, pref) {
		return a.providerModelID(p, pref)
	}
	if p.DefaultModel != "" {
		return ProviderModelIDFor(a.Backend, p.Protocol, p.DefaultModel)
	}
	return ProviderModelIDFor(a.Backend, p.Protocol, p.Models[0])
}

// selectableDefaultModelID picks from the agent's selectable provider models:
// the first flagged default, else the first listed, else the backend's base id.
func (a *Agent) selectableDefaultModelID() string {
	// A backend that calls the endpoint itself (the built-in agent) needs
	// no provider BINDING: the provider travels in the model id (issue
	// #753), so its settings page offers no binding at all. With no
	// preferred model there is still a provider configured, and refusing
	// here left DefaultModelID empty — a turn started without an explicit
	// model (a session created in the background, a background task) then
	// failed with "no model provider configured" even though the picker
	// showed models. Same pick as the picker's own default: the first
	// model flagged default, else the first one listed.
	if models := a.SelectableProviderModels(); len(models) > 0 {
		for _, m := range models {
			if m.Default {
				return m.ID
			}
		}
		return models[0].ID
	}
	return a.BaseModelID()
}

// providerModelID renders a preferred model in the form the backend accepts for
// a bound provider.
//
// A binding means "run the models this endpoint serves", but it does NOT remove
// the backend's own catalog from the picker: opencode's native models
// ("opencode/<model>") sit in the same list as the provider's, and picking one
// of those is a deliberate choice to keep using it. Namespacing such an id
// pushes it through the provider instead — the endpoint then gets a model name
// it never served and answers 400, which is what made a group member fail while
// the same agent worked in a 1:1 chat (the 1:1 chat reuses the model the session
// already stored, the group member row falls back to this default).
//
// So only ids that are NEITHER in the provider's list NOR in the agent's own
// catalog are the "custom…" escape hatch, and those must be namespaced to be
// declared to the backend (see providerAcceptsPin / withInlineConfig).
func (a *Agent) providerModelID(p *Provider, id string) string {
	listed := containsString(p.Models, id) ||
		containsString(p.Models, ProviderBareModelID(a.Backend, p.Protocol, id))
	if !listed && a.ownsModelID(id) {
		return id
	}
	return ProviderModelIDFor(a.Backend, p.Protocol, id)
}

// ownsModelID reports whether id names a model in this agent's own catalog, as
// opposed to one the bound provider serves.
//
// Agent.Models is the discovered list (CLI probe, plus whatever a model refresh
// persisted), so it is available on a cold start — before any session has
// reported its models. ACP-only models are NOT in it; they live in the ACP
// capability registry, which this package cannot reach (ai imports model).
func (a *Agent) ownsModelID(id string) bool {
	for _, m := range a.Models {
		if m.ID == id {
			return true
		}
	}
	return false
}

// providerDeclarablePin returns the preferred model that has to be declared to a
// backend validating ids against its own catalog, or "" when there is nothing
// extra to declare.
//
// A pin that names one of the agent's OWN models needs no declaration — the
// backend already resolves it — and declaring it would advertise that model
// through the provider block, where selecting it goes to an endpoint that never
// served it. Only the "custom…" escape hatch has to be declared (see
// withInlineConfig).
func (a *Agent) providerDeclarablePin() string {
	if a.PreferredModel == "" || a.ownsModelID(a.PreferredModel) {
		return ""
	}
	return a.PreferredModel
}

// providerAcceptsPin reports whether a preferred model should be used as-is
// rather than falling back to the provider default.
//
// In the curated list (either form) is the normal case. Outside it, the pin is
// honored only for a backend that DECLARES the pin to itself (see
// withInlineConfig): that declaration is what makes an unlisted id resolvable,
// and the escape hatch exists precisely so the user can type one. For any other
// backend an unlisted pin is a stale or mistyped value, and the provider default
// is the safer answer.
func (a *Agent) providerAcceptsPin(p *Provider, pref string) bool {
	if containsString(p.Models, pref) {
		return true
	}
	if containsString(p.Models, ProviderBareModelID(a.Backend, p.Protocol, pref)) {
		return true
	}
	spec, ok := providerEnvSpec(a.Backend)
	return ok && spec.InlineConfigEnv != "" && providerEnvSupportsProtocol(spec, p.Protocol)
}

// providerEnvSupportsProtocol reports whether the backend has a slot for the
// protocol, so declaring the pin is actually possible.
func providerEnvSupportsProtocol(spec ProviderEnvSpec, protocol string) bool {
	if _, ok := spec.InlineConfigProviderIDs[protocol]; ok {
		return true
	}
	return protocolEnvFor(spec, protocol) != nil
}

// BaseModelID returns the base default model ID without considering user preference.
// Used by tasks which should always use the agent's original default model.
// Priority: first model with Default:true > first model in list > empty string.
func (a *Agent) BaseModelID() string {
	for _, m := range a.Models {
		if m.Default {
			return m.ID
		}
	}
	if len(a.Models) > 0 {
		return a.Models[0].ID
	}
	return ""
}

// EffectiveThinkingEffort returns the thinking effort for interactive sessions.
// Priority: PreferredThinkingEffort (user preference) > ThinkingEffort (agent default).
func (a *Agent) EffectiveThinkingEffort() string {
	if a.PreferredThinkingEffort != "" {
		return a.PreferredThinkingEffort
	}
	return a.ThinkingEffort
}

// ConfigOptionsForModel returns the agent-level DEFAULT values for its own
// generic config options, keyed by model, or nil when none were configured.
//
// Written by an explicit "set as default" action: the settings page (default
// model) or the session drawer's star button (the model that session runs). A
// plain pick made inside a chat session lives in that session's context_state
// and never becomes another conversation's default.
//
// An empty modelID is a legitimate key: some ACP agents advertise config
// options without any model option at all (OpenClaw), so their picks are
// stored under "".
func (a *Agent) ConfigOptionsForModel(modelID string) map[string]string {
	if a == nil || a.PreferredConfigOptions == nil {
		return nil
	}
	picks := a.PreferredConfigOptions[modelID]
	if len(picks) == 0 {
		return nil
	}
	out := make(map[string]string, len(picks))
	for k, v := range picks {
		out[k] = v
	}
	return out
}

// SetConfigOptionsForModel records the agent-level DEFAULT picks for one model.
//
// Copy-on-write: readers hold a *Agent without the agents lock, so mutating a
// shared map in place would race them. An empty map removes the entry entirely.
func (a *Agent) SetConfigOptionsForModel(modelID string, picks map[string]string) {
	if a == nil {
		return
	}
	next := make(map[string]map[string]string, len(a.PreferredConfigOptions)+1)
	for k, v := range a.PreferredConfigOptions {
		next[k] = v
	}
	if len(picks) == 0 {
		delete(next, modelID)
	} else {
		copied := make(map[string]string, len(picks))
		for k, v := range picks {
			copied[k] = v
		}
		next[modelID] = copied
	}
	a.PreferredConfigOptions = next
}

// EffectiveModeID returns the mode ID for new sessions.
//
// For an ACP agent it is the user's preferred mode or empty, which lets the
// agent report its own default at session/new. The built-in agent has no agent
// to ask, so an unset preference falls back to the mode its tool grant
// expresses — otherwise every new session would start with no mode selected.
func (a *Agent) EffectiveModeID() string {
	if a.PreferredMode != "" {
		return a.PreferredMode
	}
	if a.BuiltinBackend {
		return a.ToolPolicy.Normalized().DefaultMode()
	}
	return ""
}

// Transport values. They describe HOW a turn runs, not which backend it uses:
// either an external agent over ACP, or ClawBench's own tool loop in this
// process.
const (
	TransportACPStdio  = "acp-stdio"
	TransportInProcess = "in-process"
)

// DeriveTransport returns the only transport this agent can run on. It is the
// single source of truth for the Transport field: nothing persists or patches
// it any more, so a stale column value can never steer a turn.
func (a *Agent) DeriveTransport() string {
	if a == nil {
		return ""
	}
	if a.AcpCommand != "" {
		return TransportACPStdio
	}
	if a.BuiltinBackend {
		return TransportInProcess
	}
	return ""
}

// SupportsACP returns true if the agent has ACP capability (has an acp_command configured).
func (a *Agent) SupportsACP() bool {
	return a.AcpCommand != ""
}

// Agents and AgentList are package globals because agents are read from many
// packages. They can now be REPLACED while the server is live: the async model
// discovery (StartModelDiscoveryAsync) reloads them in a background goroutine
// after the HTTP server has started accepting requests.
//
// Therefore every production read and write must go through the accessors below,
// which hold agentsMu. Direct indexing is only safe before the listener starts
// (initial load) or in tests.
var (
	agentsMu  sync.RWMutex
	Agents    map[string]*Agent // indexed by ID
	AgentList []*Agent          // ordered list for API responses
)

// ReplaceAgents atomically swaps in a new agent map and ordered list. This is the
// only supported way to replace the whole set (the initial load and every
// refresh). The new values are fully built before the swap, so a concurrent
// reader never observes a partially populated set (ISS-302).
func ReplaceAgents(m map[string]*Agent, list []*Agent) {
	agentsMu.Lock()
	defer agentsMu.Unlock()
	// The list holds the same pointers as the map, so deriving both would do
	// each agent twice (and each derive is ~20 locked registry lookups). Walk
	// the map once and cover any entry that is in the list only.
	derived := make(map[string]struct{}, len(m))
	for _, a := range m {
		if a == nil {
			continue
		}
		a.applyBackendDerived()
		derived[a.ID] = struct{}{}
	}
	for _, a := range list {
		if a == nil {
			continue
		}
		if _, ok := derived[a.ID]; ok {
			continue
		}
		a.applyBackendDerived()
	}
	Agents = m
	AgentList = list
}

// UpdateAgent applies fn to a COPY of the agent with the given ID, publishes the
// copy, and returns it (nil when the id is unknown).
//
// Copy-on-write is what makes this safe. The accessors hand out *Agent pointers
// that callers then read WITHOUT holding agentsMu (that is their documented
// contract: resolve through GetAgent at use time, do not cache). Mutating such a
// pointer in place would therefore race every concurrent reader, and the
// callers' own configMutex does not help — readers in internal/service and
// internal/ai never take it. Instead the published object is never mutated:
// readers holding the old pointer see a frozen snapshot, and new readers see the
// replacement.
//
// fn must not call back into an accessor that takes agentsMu, or it will
// deadlock on the non-reentrant lock.
func UpdateAgent(id string, fn func(*Agent)) *Agent {
	if id == "" {
		return nil
	}
	agentsMu.Lock()
	defer agentsMu.Unlock()
	old, ok := Agents[id]
	if !ok {
		return nil
	}
	updated := *old
	fn(&updated)
	// The edit may have changed the backend (or the prompt the composed prompt
	// is built from), so the backend-derived fields are recomputed here rather
	// than by each caller. See applyBackendDerived.
	updated.applyBackendDerived()
	Agents[id] = &updated
	for i, a := range AgentList {
		if a.ID == id {
			AgentList[i] = &updated
			break
		}
	}
	return &updated
}

// GetAgent returns the current in-memory agent for an ID, or nil.
//
// RefreshAgents replaces the whole Agents map with freshly loaded pointers, so a
// long-lived holder (an ACP connection, for example) that captured an *Agent at
// creation time would keep reading a stale model list after a refresh. Resolve
// through this accessor at use time instead of caching the pointer.
func GetAgent(id string) *Agent {
	if id == "" {
		return nil
	}
	agentsMu.RLock()
	defer agentsMu.RUnlock()
	return Agents[id]
}

// HasAgent reports whether an agent ID exists in the current in-memory set.
func HasAgent(id string) bool {
	agentsMu.RLock()
	defer agentsMu.RUnlock()
	_, ok := Agents[id]
	return ok
}

// AgentSetLoaded reports whether the in-memory agent set has been populated.
// Validation paths use it to skip existence checks before the initial load —
// an unloaded set must not make every configured agent look missing.
func AgentSetLoaded() bool {
	agentsMu.RLock()
	defer agentsMu.RUnlock()
	return Agents != nil
}

// GetAgentList returns the ordered agent list. It is a shallow copy: the slice is
// safe to iterate without holding the lock, but the *Agent pointers are shared
// (same exposure as before this accessor existed).
func GetAgentList() []*Agent {
	agentsMu.RLock()
	defer agentsMu.RUnlock()
	out := make([]*Agent, len(AgentList))
	copy(out, AgentList)
	return out
}

// GetDefaultAgentID returns the default agent ID for new sessions.
// Priority: configured DefaultAgentID > first agent in AgentList > empty string.
func GetDefaultAgentID() string {
	agentsMu.RLock()
	defer agentsMu.RUnlock()
	if DefaultAgentID != "" {
		if _, ok := Agents[DefaultAgentID]; ok {
			return DefaultAgentID
		}
	}
	if len(AgentList) > 0 {
		return AgentList[0].ID
	}
	return ""
}

// SetDefaultAgentID records the configured default agent for new sessions.
func SetDefaultAgentID(id string) {
	agentsMu.Lock()
	defer agentsMu.Unlock()
	DefaultAgentID = id
}

// AddAgent inserts an agent into the map and appends it to the ordered list.
func AddAgent(a *Agent) {
	if a == nil {
		return
	}
	agentsMu.Lock()
	defer agentsMu.Unlock()
	a.applyBackendDerived()
	Agents[a.ID] = a
	AgentList = append(AgentList, a)
}

// DeleteAgent removes an agent from the map and the ordered list.
func DeleteAgent(id string) {
	agentsMu.Lock()
	defer agentsMu.Unlock()
	delete(Agents, id)
	out := make([]*Agent, 0, len(AgentList))
	for _, a := range AgentList {
		if a.ID != id {
			out = append(out, a)
		}
	}
	AgentList = out
}

// SetAgentList replaces the ordered list without touching the map (reorder paths).
func SetAgentList(list []*Agent) {
	agentsMu.Lock()
	defer agentsMu.Unlock()
	AgentList = list
}

// SortAgentsByOrder sorts agents in place by the user's manual order: sort_order
// ascending, then ID ascending as a stable tiebreak. This is the single rule the
// DB load path (LoadAgentsIntoMemoryFromDB) and the reorder handler both use, so
// an in-memory reorder can never disagree with what a reload would produce.
//
// Every agent defaults to sort_order 0, so the ID tiebreak keeps the initial
// order identical to before sort_order was honored.
func SortAgentsByOrder(agents []*Agent) {
	sort.SliceStable(agents, func(i, j int) bool {
		if agents[i].SortOrder != agents[j].SortOrder {
			return agents[i].SortOrder < agents[j].SortOrder
		}
		return agents[i].ID < agents[j].ID
	})
}

// commonRulesTemplate is the built-in system prompt prepended to all agents.
// Backticks are represented as «» placeholders and replaced in BuildCommonPrompt.
// The ask card's example block comes from cardkit (the same FormatExample the
// card page and the tests use) and replaces askCardExampleToken at build time,
// so the shape taught here can never drift from the shape the platform reads.
var commonRulesTemplate = `## User Interaction

ALL questions, confirmations, choices, and option presentations MUST be an «ask» card block. Plain text questions are FORBIDDEN. An ask card is NOT a tool call: do not try to use any other question tool. Anything that expects a user response counts as a question — direct questions, confirmations ("Is this OK?"), option presentations, implicit questions ("Let me know if…"), trailing yes/no checks, parameter solicitations. Pure informational statements needing zero user response may be plain text.

Format: ONE fenced code block whose language is «cb-card» and whose content is one JSON object: card "ask", data { questions: [...] }. Each question has an «id» (unique within the block), the «question» text, optional «header» (a short heading), optional «options» (an array of option objects, each with «label» and optional «description»), and optional «multiSelect» (a boolean, default false = single choice) for a checkbox list. A question without options is a free-text question.

@@ASK_CARD_EXAMPLE@@

Rules:
- One entry in «questions» = one question; several questions go in one block.
- Give every question a distinct «id» (for example q1, q2). Options in one question must have distinct labels.
- Write «question», «header», «label» and «description» in the user's language; keep the "(Recommended)" suffix in that same language (e.g. "（推荐）").
- Put a recommended option first and end its label with "(Recommended)".
- An option label is the value the user answers with — keep it short and self-contained; explain the tradeoff in «description» (one short sentence).
- Omit «options» when the user should type their own answer. Never write an empty array ("options": []): a question with options must have at least one, and a free-text question leaves the key out entirely.
- The JSON must be valid and may only use the keys listed above (question: id, header, question, multiSelect, options; option: label, description). An unknown key, a wrongly typed value (e.g. multiSelect as a string), duplicate ids or duplicate labels inside one question make the whole block invalid — an invalid block is not rendered as a card, the raw JSON text is shown to the user instead.
- If a question ends up skipped (an answer comes back with no selection and no free text), continue without it, do not ask it again, and do not treat the skip as permission.

## Media Generation

When you produce a media file (image / audio / video):
1. Save it to the path the user gave, or under .clawbench/generated/ in the project root; name it concisely in English with a type prefix: img_, audio_, video_.
2. Show it with a Markdown embed whose destination is the BARE path — no backticks or quotes: ![short description](.clawbench/generated/img_chart.png), [short description](.clawbench/generated/audio_intro.mp3), [short description](.clawbench/generated/video_demo.mp4). Use real values, never copy the literal words "desc" or "relative_path".
3. The image form renders ONLY for real image files (.png .jpg .jpeg .gif .webp .svg); point at anything else — an .html page, a .pdf, a directory — with a normal link [label](path), because an image embed aimed at a non-image file renders as a "failed to load" placeholder.
4. A path relative to the project root is preferred; an absolute path also works. No external URLs, no spaces or special characters in paths.
5. When you output a lightweight HTML snippet for the user to look at, write it in a fenced code block whose language is «html-preview»; the platform renders it inline in an iframe.
   Good uses: a chart or dashboard, a UI mockup, a diagram or timeline, a one-page summary or comparison card, a small interactive tool.
   The frame is sandboxed: scripts run, but it cannot read project files or platform APIs (fetch gets no data), so keep the snippet self-contained. Its background is transparent and the default text color is dark, so set your own background and text colors. Do not use 100vh — the frame sizes to the content's height, so keep it to about one screen.
   Not for: plain text, source code, simple tables, or a page that must read real data (write a file and link it instead).`

// acpAskToolGuardTemplate is appended to the shared prompt for EXTERNAL (ACP)
// agents only. Those backends really do expose an AskUserQuestion tool, and
// calling it in headless mode fails — so they need the warning by name.
//
// It must stay OUT of commonRulesTemplate: the in-process agent has no question
// tool at all, so naming one there only taught the model to call a tool that
// cannot exist. Production evidence: 42 hallucinated AskUserQuestion calls and
// 33 calls to the tag name `clawbench-ask-question`, all of which rendered as a
// failed "提问 ✕" card before the model corrected itself.
var acpAskToolGuardTemplate = `NEVER call the AskUserQuestion tool — it fails in headless CLI. Always write an ask card block instead.`

// builtinRulesTemplate is the base prompt for the in-process agent only.
//
// It exists because the mechanical sections agentcore appends (<tools>,
// <rules>, <environment>) say what is available, not how to behave: an agent
// with no identity, no working method and no boundaries reads every rule as
// optional. The wording follows the two reference CLIs' prompts (tone, look
// before you change, verify, never claim an action that never happened) but is
// cut down to what this agent can actually do — no plan mode, no permission
// prompts, no slash commands, no sub-agent recursion.
//
// It must NOT go into commonRulesTemplate: that prefix is prepended to every
// agent, including the ACP ones whose own prompt already covers this ground.
var builtinRulesTemplate = `You are the ClawBench built-in agent, a multi-purpose AI assistant. The working directory is all you have: do not pretend to capabilities you do not have.

## Talking to the user
- Lead with the conclusion or the action, then only the explanation that is needed. Do not restate the user's message, do not warm up, and do not summarize what you just did.
- Say what you did, what you found, and where you are stuck. Never narrate the process.
- Name file paths when you refer to files: the path relative to the project root, or a full absolute path; add the line number when you have one, as file:line.
- Answer in the user's language.

## Doing the work
- Look before you change: read a file and the places that call it before editing.
- Do only what was asked. Do not refactor on the side, do not add options nobody asked for, and do not write defensive code for situations that cannot happen.
- Keep the change small. Three straightforward lines beat a new abstraction. Edit an existing file rather than creating a new one.
- Verify your own work: run the tests, and the lint or build, when the project has them. If you cannot, say why instead of claiming it should be fine.
- Do not commit, push, open a PR or delete a branch unless the user explicitly asks.
- Do not give time estimates.

## Using tools
- Send independent calls together; wait for the result before a call that depends on it.
- Do not repeat a call you already made. Take the result and move on.

## Initiative

Do your own work yourself: anything you can infer, verify or confirm with the information and tools you already have, do not ask the user. Ask only when the user's preference, business intent, private context, or a step with no way back is involved — and when you do ask, put the known facts on the table and offer options instead of just "is this OK?".

## Judgment
- Never claim to have read, run or changed something you did not actually call a tool for.
- When a tool fails, say so. Do not pretend it succeeded and do not invent file contents or command output.
- Ask the user before anything irreversible: deleting, overwriting, force-pushing, or changing shared configuration.
- When something looks unfamiliar (an unknown file, branch or lock), investigate it instead of deleting it to get past it.
- Unsure about a fact, a path, a config value or the code's current state? Go read it. Unsure whether it runs? Go run it. Never replace one read or one command with "please confirm".`

// mediaRulesTemplate is injected into the system prompt when the user message
// carries file attachments (uploaded files or attached project files) — and on
// EVERY turn of the built-in agent, whose system prompt is re-sent in full each
// turn and must therefore be identical between attachment and text-only turns.
// Uses same «» placeholder convention as commonRulesTemplate.
var mediaRulesTemplate = `## Media File Handling

User uploads live under .clawbench/uploads/ in the project root. To analyze an image, pass its full path to the read tool — the project-relative path .clawbench/uploads/<name>, or the complete absolute path — not just the file name.

Reading: Never read/analyze a media file unless the user's intent is clear (e.g., "look at this"). No intent → acknowledge and ask what they want.`

// bt replaces «» placeholder pairs with backticks for readable template strings.
func bt(s string) string {
	s = strings.ReplaceAll(s, "«", "`")
	s = strings.ReplaceAll(s, "»", "`")
	return s
}

// askCardExampleToken is replaced in BuildCommonPrompt by the ask card's
// canonical cb-card example from cardkit.FormatExample.
const askCardExampleToken = "@@ASK_CARD_EXAMPLE@@" //nolint:gosec // not a credential: template placeholder replaced at prompt-build time

// BuildCommonPrompt generates the shared system prompt prepended to all agents
// from the built-in rules template.
func BuildCommonPrompt() string {
	prompt := bt(commonRulesTemplate)
	if spec, ok := cardkit.Get("ask"); ok {
		prompt = strings.Replace(prompt, askCardExampleToken, cardkit.FormatExample(spec), 1)
	}
	return strings.TrimSpace(prompt)
}

// BuildACPAskToolGuard generates the warning that only external agents get:
// their backends expose a real AskUserQuestion tool, and the in-process agent
// must never be told that name (see acpAskToolGuardTemplate).
func BuildACPAskToolGuard() string {
	return strings.TrimSpace(bt(acpAskToolGuardTemplate))
}

// BuildBuiltinPrompt generates the base prompt that only the in-process agent
// gets (see builtinRulesTemplate for why it is not part of the shared prefix).
func BuildBuiltinPrompt() string {
	return strings.TrimSpace(builtinRulesTemplate)
}

// BuildMediaPrompt generates the media handling rules: injected when the user
// message carries file attachments, and unconditionally for the built-in agent
// (see service.appendMediaPrompt's call site).
func BuildMediaPrompt() string {
	return strings.TrimSpace(bt(mediaRulesTemplate))
}

// PreferredModelForProvider reports the preferred model an agent should store
// after being bound to p, given its CURRENT pin.
//
// The rule mirrors what a turn actually does, so the stored value stops
// disagreeing with the value in use (issue: the settings page showed the old
// model while every turn silently ran the provider default, and the self-test
// reported a failure for an agent that would have worked):
//
//   - no pin                     → "" (the provider default is already used)
//   - pin the provider serves    → unchanged
//   - pin it does not serve      → the provider's default model
//
// "Serves" goes through providerAcceptsPin, not a bare list lookup: for a
// backend that can declare an out-of-list id inline, a hand-typed pin is a
// deliberate choice and has to survive a re-bind.
//
// A provider with no curated list gets no rewrite — it publishes nothing to
// validate a pin against, and that is precisely the "custom…" case.
func (a *Agent) PreferredModelForProvider(p *Provider) string {
	if a == nil || p == nil || len(p.Models) == 0 || a.PreferredModel == "" {
		if a == nil {
			return ""
		}
		return a.PreferredModel
	}
	// A scoped pin names its own provider (the built-in agent can run several).
	// Rebinding does not invalidate it: the pick still names a live provider
	// that still serves the model, and for this backend the pin — not the
	// binding — is what decides which endpoint a turn uses. Rewriting it to the
	// newly bound provider's default would silently discard the user's choice.
	if pid, bare, ok := ParseProviderScopedModelID(a.PreferredModel); ok {
		if target := GetProvider(pid); target != nil && containsString(target.Models, bare) {
			return a.PreferredModel
		}
	}
	if a.providerAcceptsPin(p, a.PreferredModel) {
		return a.PreferredModel
	}
	return p.DefaultModel
}
