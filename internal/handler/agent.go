//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"clawbench/internal/store"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/agentstore"
	"clawbench/internal/ai"
	"clawbench/internal/avatar"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/platform"
	"clawbench/internal/platform/source"
	"clawbench/internal/service"
	"clawbench/internal/skill"
)

// installSourceCandidates is a variable so handler tests can pin the source
// list without depending on the test machine's ~/.npmrc.
var installSourceCandidates = source.Npm

// installCmdWithSource appends --registry only when the chosen source is not
// npm's default, so an official-registry install stays the bare command.
//
// This is only used by resolveInstallCmd (the actual install). The command the
// UI displays is the backend's own InstallCmd, with no source in it: the source
// is not known until the probe runs, and showing the first candidate would be a
// guess that is wrong whenever that candidate is down. The dialog says the
// source is picked at install time and shows the command that actually ran
// afterwards (see AgentInstallDialog.vue).
func installCmdWithSource(installCmd, base string) string {
	if base == source.NpmJsBase {
		return installCmd
	}
	return installCmd + " --registry=" + base
}

// agentIDRe validates agent IDs: alphanumeric, hyphens, underscores, dots only.
var agentIDRe = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// isValidAgentID checks that an agent ID is non-empty, within length limits,
// and contains only safe characters (no path traversal or injection vectors).
func isValidAgentID(id string) bool {
	if id == "" || utf8.RuneCountInString(id) > 128 {
		return false
	}
	// Must start with a letter or digit; only letters, digits, hyphens, underscores, dots allowed.
	// Reject pure dot sequences like ".." to prevent path traversal.
	if id == "." || id == ".." {
		return false
	}
	return agentIDRe.MatchString(id)
}

// ServeAgentSubRoutes handles /api/agents/* sub-routes (e.g. /api/agents/{id}/acp-sessions).
func ServeAgentSubRoutes(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if strings.HasSuffix(path, "/acp-sessions") && r.Method == http.MethodGet {
		ServeACPSessions(w, r)
		return
	}
	// Changing the AI backend is a dedicated action, not a PATCH: it resets
	// backend-specific state and every conversation's native session.
	if strings.HasSuffix(path, "/switch-backend") {
		serveAgentSwitchBackend(w, r)
		return
	}
	// The per-agent skill catalog for the settings panel. Forwarded regardless
	// of method so a wrong one answers 405 instead of 404 (same rationale as the
	// self-test routes below).
	if strings.HasSuffix(path, "/skills") {
		ServeAgentSkills(w, r)
		return
	}
	// The per-agent knowledge-base catalog for the settings panel. Same
	// shape and same forwarding rule as /skills above.
	if strings.HasSuffix(path, "/kb-collections") {
		ServeAgentKBCollections(w, r)
		return
	}
	// Forwarded regardless of method so a wrong one answers 405 instead of
	// claiming the route does not exist (same rationale as the self-test pair
	// below).
	if strings.HasSuffix(path, "/sessions") {
		ServeAgentSessions(w, r)
		return
	}
	if strings.HasSuffix(path, "/reorder") && r.Method == http.MethodPut {
		serveAgentsReorder(w, r)
		return
	}
	// Forwarded regardless of method so the handler can answer 405 for a wrong
	// one — a 404 would claim the route does not exist, which is misleading for
	// a path that does.
	// Deep before shallow: "/self-test-deep" does not actually satisfy
	// HasSuffix("/self-test"), but ordering the more specific route first means a
	// future rename (e.g. "/self-test?mode=deep") cannot silently fall into the
	// cheap handler.
	if strings.HasSuffix(path, "/self-test-deep") {
		ServeAgentSelfTestDeep(w, r)
		return
	}
	if strings.HasSuffix(path, "/self-test") {
		ServeAgentSelfTest(w, r)
		return
	}
	writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
}

// serveAgentsReorder handles PUT /api/agents/reorder — persists a manual drag
// order for the agent list (settings → agents).
//
// The body carries the visible order as `{ids: [...]}`; each agent's sort_order
// becomes its index. Ids that match no agent are ignored, and rows absent from
// ids keep their current sort_order (see service.ReorderAgents). The order is
// global: GET /api/agents and every in-memory consumer (agent pickers, the
// AgentList[0] default fallback) follow (sort_order, id) after the next load, so
// this also reorders the in-memory list immediately.
func serveAgentsReorder(w http.ResponseWriter, r *http.Request) {
	configMutex.Lock()
	defer configMutex.Unlock()

	var req struct {
		IDs []string `json:"ids"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxChatBodySize)
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.IDs) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
		return
	}
	if err := agentstore.ReorderAgents(req.IDs); err != nil {
		slog.Error("failed to reorder agents", "error", err)
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	// Reflect the new order in memory so this process serves it immediately,
	// without waiting for the next DB reload.
	//
	// Each agent's SortOrder field is written (same raw index the DB just got),
	// not just the slice order: GET /api/agents marshals that field
	// (json:"sortOrder") and the settings page sorts by it, so a stale value
	// would re-sort the drag away on the very next read. Agents absent from ids
	// keep their field, exactly as their row keeps its column. Sorting by the
	// shared model.SortAgentsByOrder rule (rather than a bespoke compaction) is
	// what makes the in-memory order identical to what a reload would produce.
	//
	// UpdateAgent publishes copy-on-write, so shared pointers readers may hold
	// stay frozen. configMutex is held across the updates and the re-sort, and
	// serveAgentsGet takes configMutex.RLock, so no GET can observe a half-updated
	// set.
	for i, id := range req.IDs {
		model.UpdateAgent(id, func(a *model.Agent) { a.SortOrder = i })
	}
	list := model.GetAgentList()
	model.SortAgentsByOrder(list)
	model.SetAgentList(list)
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// ServeAgents returns the list of configured AI agents.
func ServeAgents(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		serveAgentsGet(w, r)
		return
	}
	if r.Method == http.MethodPatch {
		serveAgentsPatch(w, r)
		return
	}
	if r.Method == http.MethodPost {
		serveAgentsPost(w, r)
		return
	}
	if r.Method == http.MethodDelete {
		serveAgentsDelete(w, r)
		return
	}
	writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
}

// visibleAgentsInProject filters an agent list to those visible in projectPath:
// global agents (no project_id) are always included; a project-scoped agent is
// included only in its own project. Other projects therefore never see it in the
// settings list or any picker. Resolution is read-only (ProjectIDByPath does not
// register an unknown project); an unknown project simply sees the globals,
// which is the same as before the agent existed.
func visibleAgentsInProject(agents []*model.Agent, projectPath string) []*model.Agent {
	projectID, projectKnown, pidErr := service.ProjectIDByPath(projectPath)
	if pidErr != nil {
		projectKnown = false
	}
	visible := make([]*model.Agent, 0, len(agents))
	for _, a := range agents {
		if a.ProjectID == nil || (projectKnown && *a.ProjectID == projectID) {
			visible = append(visible, a)
		}
	}
	return visible
}

// visibleDefaultAgent returns a default agent usable in projectPath. If the
// configured default is not visible there (possible only if it was scoped BEFORE
// becoming default, which the settings guard now refuses), it falls back to the
// first visible, non-disabled agent so the project still has a usable default.
// An empty configured default is left empty (the same "no agents" state as
// before) — the fallback only kicks in for a default that exists but is hidden.
func visibleDefaultAgent(defaultAgent string, agents []*model.Agent, projectPath string) string {
	if defaultAgent == "" || agentVisibleInProject(model.GetAgent(defaultAgent), projectPath) {
		return defaultAgent
	}
	for _, a := range agents {
		if !a.Disabled {
			return a.ID
		}
	}
	return ""
}

// acpModelsUnconfirmed reports whether the agent runs over ACP but its runtime
// has not reported a model list yet.
//
// In that state agent.Models holds whatever was known last (or nothing), which
// is a GUESS: ACP has no client-side "default model" concept — the agent
// reports its own currentValue at session/new — so presenting that list as if
// the agent could run it lets the user pick a model the agent may reject. See
// ai.HasConfirmedACPModels.
//
// An unconfirmed ACP agent has no trustworthy model list yet, so a pick from
// it could hand the turn a model the agent will reject.
func acpModelsUnconfirmed(a *model.Agent) bool {
	// Deliberately NOT `!a.ACPInitialized`: that answers "have we asked yet",
	// which is a different question from "is this list one the runtime can run".
	//
	// A probe that SUCCEEDS with zero models (kimi, openclaw, qodercn) sets
	// ACPInitialized but leaves HasConfirmedACPModels false. Treating that as
	// confirmed served the CLI-discovered guess as if the runtime had vouched
	// for it, and the next turn then sent a model id the agent may reject —
	// the exact failure this gate exists to prevent. The wait is over, but the
	// list is still a guess.
	//
	// The chat surface no longer reads this flag for its waiting mask; that is
	// ModelsSyncing. So keeping the narrow predicate here cannot resurrect the
	// permanent lock this change set out to remove.
	return a != nil && a.SupportsACP() && !ai.HasConfirmedACPModels(a.ID)
}

// gateUnconfirmedACPModels returns the agent the API should report: the agent
// itself when nothing needs hiding, or a copy with Models cleared.
//
// An empty (non-nil) slice rather than nil keeps the JSON field as [] instead of
// null, so clients can treat "no models" uniformly.
func gateUnconfirmedACPModels(a *model.Agent) *model.Agent {
	if !acpModelsUnconfirmed(a) {
		return a
	}
	clone := *a
	clone.Models = []model.AgentModel{}
	clone.CatalogModels = catalogModelsForAgent(a)
	// "Asking right now" is what draws the waiting mask. Opening an existing
	// session starts no probe, so an agent that was never asked still reports
	// false here — the user gets the normal surface immediately instead of
	// watching "syncing…" for something that is not running.
	clone.ModelsSyncing = autoProbeRunning(a.ID)
	// The reason the last attempt failed, so the mask can say what went wrong
	// instead of just disappearing. Empty once an attempt succeeds.
	clone.ModelsSyncError = autoProbeFailure(a.ID)
	// Which attempt the reason belongs to. The client keys its "already
	// dismissed" memory on this, so an identical message from a NEW attempt is
	// reported again instead of being swallowed.
	clone.ModelsSyncAttempt = autoProbeAttemptNo(a.ID)
	return &clone
}

// catalogModelsForAgent resolves the catalog list for an agent that has not
// reported models yet. It requires a bound provider created from a preset: the
// catalog is keyed by models.dev provider ids, and a hand-written endpoint
// has no reliable way to say which entry it corresponds to.
// providerModelsForAgent turns the provider's curated list into picker entries.
// It is nil when the agent is unbound or the provider has not curated models,
// in which case discovery (and the catalog fallback) still applies.
//
// Delegates to the model: the ACP event enrichment builds the same list for the
// chat drawer, and two implementations would drift (issue #651).
func providerModelsForAgent(a *model.Agent) []model.AgentModel {
	return a.ProviderPickerModels()
}

func catalogModelsForAgent(a *model.Agent) []model.AgentModel {
	if a.ProviderID != nil {
		provider := model.GetProvider(*a.ProviderID)
		if provider == nil || provider.PresetID == "" {
			return nil
		}
		return model.CatalogModelsForPreset(provider.PresetID)
	}
	// Unbound agent: the backend's own discovered list is the only catalog we
	// have before ACP reports one. It is still "not confirmed to run", which is
	// exactly what the settings picker's caveat says. Hiding it left the
	// backends whose ACP adapter never reports a model list (kimi, qodercn,
	// mimo, …) with an empty picker forever, even though their static catalog
	// is known and shown in the CLI era.
	if len(a.Models) == 0 {
		return nil
	}
	out := make([]model.AgentModel, len(a.Models))
	copy(out, a.Models)
	return out
}

// acpState is the cached ACP capability snapshot attached to each agent in
// GET /api/agents. It lets the client populate mode chips, effort pickers and
// slash commands without extra round trips.
type acpState struct {
	Mode     *ai.ModeState             `json:"modeState,omitempty"`
	Effort   *ai.ThinkingEffortState   `json:"thinkingEffortState,omitempty"`
	Commands []ai.AvailableCommandInfo `json:"commands,omitempty"`
	// ConfigOptions are the agent-declared generic options (codex's "Fast mode")
	// for the agent's DEFAULT model, i.e. what the settings page configures
	// (issue #746). Resolved against the default model for the same reason the
	// effort list is: the live "current model" would flip between requests.
	ConfigOptions []ai.ExtraConfigOption `json:"configOptions,omitempty"`
	ModelList     *ai.ModelListState     `json:"modelListState,omitempty"`
	Plan          *ai.PlanState          `json:"planState,omitempty"`
	LoadSession   bool                   `json:"loadSession"`
	ListSessions  bool                   `json:"listSessions"`
	// ForkSession is whether session/fork is CONFIRMED by the probe (not just
	// advertised). ForkSessionProbed distinguishes "known false" from "not
	// measured yet", so the UI can say which one it is.
	ForkSession       bool `json:"forkSession"`
	ForkSessionProbed bool `json:"forkSessionProbed"`
	// DeleteSession follows the same rule: the advertisement alone is not the
	// answer (CodeBuddy implements it without advertising).
	DeleteSession       bool `json:"deleteSession"`
	DeleteSessionProbed bool `json:"deleteSessionProbed"`
	// MCP transports the agent accepts. stdio is mandatory and not advertised.
	McpHTTP bool `json:"mcpHTTP"`
	McpSSE  bool `json:"mcpSSE"`
}

// fillRuntimeCapabilities copies the runtime ACP capability bits the client's
// "capabilities" view shows. Load/List come from the handshake; fork/delete are
// probe-confirmed; MCP transports are the effective advertised set.
func fillRuntimeCapabilities(s *acpState, reg *ai.AgentCapabilityRegistry, agentID string) {
	s.ForkSession = reg.GetForkSession(agentID)
	s.ForkSessionProbed = reg.GetForkSessionProbed(agentID)
	s.DeleteSession = reg.GetDeleteSession(agentID)
	s.DeleteSessionProbed = reg.GetDeleteSessionProbed(agentID)
	mcp := reg.GetMCPCapabilities(agentID)
	s.McpHTTP = mcp.HTTP
	s.McpSSE = mcp.SSE
}

// resolveAgentModelLists fills in each agent's ACP state and replaces the
// agent's Models with the resolved list (always on a copy).
//
// Resolving here, in the backend, means the frontend just renders what it is
// given. The CLI list supplies order and names; a concrete ACP list is
// authoritative for membership when present. ACP lists made of tier aliases
// (claude) are handled differently — see model.ResolveModels, which is the
// single place this rule lives.
//
// The resolved list goes on a COPY of the agent. Mutating the shared *Agent
// would overwrite the stored list with a merged one, and the next refresh would
// treat ACP-only models as known.
func resolveAgentModelLists(agents []*model.Agent, states map[string]*acpState,
	reg *ai.AgentCapabilityRegistry, connManager *ai.ACPConnManager,
) {
	// Resolve each agent's model list here, in the backend, so the frontend just
	// renders what it is given. The CLI list supplies order and names; a concrete
	// ACP list is authoritative for membership when present. ACP lists made of
	// tier aliases (claude) are handled differently — see model.ResolveModels,
	// which is the single place this rule lives.
	//
	// The resolved list goes on a COPY of the agent. Mutating the shared *Agent
	// would overwrite the stored list with a merged one, and the next refresh
	// would treat ACP-only models as known.
	for i, a := range agents {
		if !a.SupportsACP() {
			// The built-in agent has no ACP handshake, but its mode and thinking
			// options are fixed by this build. Publishing them here is what lets
			// the settings page offer a default mode/level without a live
			// session — the same shape an ACP agent's snapshot has.
			if a.BuiltinBackend {
				// This backend calls the endpoint itself, so it can run EVERY
				// configured provider the user has set up — not just the bound
				// one. The backend's own ModelListState is the single place that
				// decides the list (it also answers refresh-models), so read it
				// here rather than rebuilding the rule in the handler.
				state := reg.GetModelListState(a.ID, "")
				states[a.ID] = &acpState{
					Mode:      reg.GetModeState(a.ID, ""),
					Effort:    reg.GetThinkingEffortStateForModel(a.ID, a.DefaultModelID(), ""),
					ModelList: state,
				}
				if state != nil && len(state.Models) > 0 {
					clone := *a
					clone.Models = state.Models
					// ProviderModels is what the settings picker groups under "from
					// a provider". For this backend every entry comes from one, so
					// publishing the same list keeps the grouping honest and stops
					// the union in the client from re-adding bare-id duplicates.
					clone.ProviderModels = state.Models
					agents[i] = &clone
					continue
				}
			}
			// CLI agents inherit the curated list too: the endpoint is custom,
			// so the CLI's own discovery is not authoritative for it.
			if pm := providerModelsForAgent(a); pm != nil {
				clone := *a
				clone.Models = pm
				clone.ProviderModels = pm
				agents[i] = &clone
			}
			continue
		}
		// Use BackendSpec.ACPLoadSession as the authoritative source —
		// some agents (e.g. CodeBuddy) report LoadSession in ACP Initialize
		// but don't actually support it.
		spec := model.FindSpecByBackend(a.Backend)
		loadSession := spec != nil && spec.ACPLoadSession
		s := &acpState{
			LoadSession:  loadSession,
			ListSessions: reg.GetListSessions(a.ID),
		}
		fillRuntimeCapabilities(s, reg, a.ID)

		agentCap := reg.Get(a.ID)
		if agentCap == nil || !agentCap.HasData() {
			states[a.ID] = s
			// No ACP data at all yet (the fresh-install path). The agent's own
			// Models are the CLI list, which must not be presented as runnable
			// over ACP.
			gated := gateUnconfirmedACPModels(a)
			if pm := providerModelsForAgent(a); pm != nil {
				clone := *gated
				clone.Models = pm
				clone.ProviderModels = pm
				clone.CatalogModels = nil
				gated = &clone
			}
			agents[i] = gated
			continue
		}

		s.Mode = reg.GetModeState(a.ID, "")
		fillRuntimeCapabilities(s, reg, a.ID)
		// Levels are per MODEL (issue #637). Resolve them against the agent's
		// DEFAULT model: it is what the settings picker configures, and it is
		// deterministic — the live "current model" is whichever connection
		// happened to be picked from a map, so the list would flip between
		// requests when two sessions run different models.
		s.Effort = reg.GetThinkingEffortStateForModel(a.ID, a.DefaultModelID(), "")
		s.Commands = reg.GetCommands(a.ID)
		s.ModelList = reg.GetModelListState(a.ID, connManager.GetCurrentModelIDByAgentID(a.ID))
		s.ConfigOptions = reg.GetExtraConfigOptions(a.ID, a.DefaultModelID())
		states[a.ID] = s

		var acpModels []model.AgentModel
		currentModelID := ""
		if s.ModelList != nil {
			acpModels = s.ModelList.Models
			currentModelID = s.ModelList.CurrentModelID
		}
		resolved := model.ResolveModels(a.Models, acpModels, currentModelID)
		if len(resolved) == 0 {
			// The ACP list (when concrete) dropped every CLI model, or there is
			// nothing to merge. Still gate: without ACP-confirmed models this
			// would fall through to the raw CLI list.
			gated := gateUnconfirmedACPModels(a)
			if pm := providerModelsForAgent(a); pm != nil {
				clone := *gated
				clone.Models = pm
				clone.ProviderModels = pm
				clone.CatalogModels = nil
				gated = &clone
			}
			agents[i] = gated
			continue
		}

		// A bound provider's curated models ARE the list — see
		// model.Agent.ApplyProviderModels: the endpoint decides what can run, and
		// the ids the CLI announced are not on its menu. The provider entries
		// stay flagged in ProviderModels so the picker can group them by source.
		resolved = a.ApplyProviderModels(resolved)

		// Publish the resolved list as Models.
		//
		// The same list is attached to modelListState so the client can
		// refresh its view from the ACP state cache alone (e.g. after creating a
		// session) without re-fetching /api/agents. s.ModelList is nil when the
		// agent has no ACP-reported models yet, in which case only Models matters.
		if s.ModelList != nil {
			s.ModelList.ResolvedModels = resolved
		}

		clone := *a
		clone.Models = resolved
		clone.ProviderModels = a.ProviderPickerModels()
		agents[i] = gateUnconfirmedACPModels(&clone)
	}
}

// applyModelPrices attaches per-model prices to every list the picker can
// render (issue #643).
//
// Done here, on copies, rather than inside ResolveModels: prices come from a
// different source (the weekly catalog snapshot) and must never be written back
// into the agent's stored model list. Every list the picker can render is
// priced — the resolved list and the unconfirmed catalog fallback.
func applyModelPrices(agents []*model.Agent, states map[string]*acpState) {
	// Attach per-model prices (issue #643). Done here, on copies, rather than
	// inside ResolveModels: prices come from a different source (the weekly
	// catalog snapshot) and must never be written back into the agent's stored
	// model list. Every list the picker can render is priced — the resolved
	// list and the unconfirmed catalog fallback.
	for i, a := range agents {
		priced := *a
		priced.Models = model.WithPrices(a.Models)
		priced.CatalogModels = model.WithPrices(a.CatalogModels)
		priced.ProviderModels = model.WithPrices(a.ProviderModels)
		agents[i] = &priced
	}
	for _, s := range states {
		if s.ModelList == nil {
			continue
		}
		// The client renders modelListState directly after creating a session,
		// so it needs the same prices the agent list carries. Models is already
		// priced by GetModelListState; the derived list is built here.
		ml := *s.ModelList
		ml.ResolvedModels = model.WithPrices(s.ModelList.ResolvedModels)
		s.ModelList = &ml
	}
}

// backendInstallCmd returns the backend's built-in install command with the
// managed npm prefix applied, or "" when it has none.
//
// Deliberately no source: the registry is chosen by probing at install time
// (resolveInstallCmd), so a command shown now cannot name it. Appending the
// first candidate would be wrong whenever that candidate is unreachable.
//
// The --prefix IS part of the string: it is known up front, and the row is also
// the manual fallback the user can copy into a terminal. Without it that copy
// would install into npm's system-wide prefix and need sudo, which is exactly
// what the one-click path avoids.
//
// One transformation for both surfaces that show it — this function for
// GET /api/agents (an agent's settings page) and platform.WithManagedNpmPrefix
// directly in GET /api/backends (the welcome panel's per-backend row) — so the
// two cannot disagree.
func backendInstallCmd(backend string) string {
	spec := model.FindSpecByBackend(backend)
	if spec == nil {
		return ""
	}
	return platform.WithManagedNpmPrefix(spec.InstallCmd)
}

func serveAgentsGet(w http.ResponseWriter, r *http.Request) {
	// 兜底清理：名单里可能留着已经删掉的 MCP 服务 / 技能 / 知识库。删除时的
	// 清理（agentstore.PruneXxx）覆盖了走接口的路径，但直接改 config.yaml 删
	// 服务、手动删技能目录这些不走接口，只有这里能兜住。
	//
	// 只在有人读列表时做——开销是几条查询，不值得为它开一个定时任务。
	pruneStaleChecklists()

	configMutex.RLock()
	agents := model.GetAgentList()
	defaultAgent := model.GetDefaultAgentID()
	configMutex.RUnlock()

	// Scope the list to the caller's current project, then make the reported
	// default consistent with what is actually visible here.
	projectPath := middleware.GetProjectFromCookie(r)
	agents = visibleAgentsInProject(agents, projectPath)
	defaultAgent = visibleDefaultAgent(defaultAgent, agents, projectPath)

	// Attach cached ACP mode/thinking/commands state to each agent.
	// This lets the frontend populate mode chips and slash commands without
	// extra API calls. State comes from the AgentCapabilityRegistry (agent-level)
	// so it persists across connection lifecycle.
	states := make(map[string]*acpState, len(agents))
	reg := ai.GetAgentCapabilityRegistry()
	connManager := ai.GetACPConnManager()

	resolveAgentModelLists(agents, states, reg, connManager)
	applyModelPrices(agents, states)

	// Attach usage counts (interactive sessions / tasks / group memberships) so
	// the config panel can display them and gate the delete button without a
	// second round trip. These are DERIVED values, not persisted columns, so
	// they ride on a wrapper rather than on model.Agent. Fetched in three
	// grouped queries (not per-agent) and after configMutex is released — never
	// hold the config lock across SQL.
	type agentWithUsage struct {
		*model.Agent
		SessionCount    int `json:"sessionCount"`
		TaskCount       int `json:"taskCount"`
		MembershipCount int `json:"membershipCount"`
		// InstallCmd is the backend's built-in installer, same value GET
		// /api/backends reports. Carried here so an agent's settings page can
		// offer one-click install without a second request — and so the two
		// surfaces cannot disagree about which command it is. Empty when the
		// backend has no built-in installer.
		InstallCmd string `json:"installCmd,omitempty"`
		// DefaultModelConfigOptions are the remembered picks among the agent's
		// own generic config options for its DEFAULT model, flattened (issue
		// #746). The settings page configures exactly that model, and flattening
		// here keeps the client from having to guess which model key the server
		// writes to.
		DefaultModelConfigOptions map[string]string `json:"defaultModelConfigOptions,omitempty"`
	}
	usageByAgent, usageErr := agentstore.GetAllAgentUsage()
	if usageErr != nil {
		// Counts are advisory (they gate a button, and deletion re-checks
		// server-side); a failed count must not break the whole list.
		slog.Warn("failed to load agent usage counts", "error", usageErr)
	}
	out := make([]agentWithUsage, len(agents))
	for i, a := range agents {
		u := usageByAgent[a.ID]
		out[i] = agentWithUsage{
			Agent:                     a,
			SessionCount:              u.Sessions,
			TaskCount:                 u.Tasks,
			MembershipCount:           u.Memberships,
			InstallCmd:                backendInstallCmd(a.Backend),
			DefaultModelConfigOptions: a.ConfigOptionsForModel(a.DefaultModelID()),
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"agents":       out,
		"defaultAgent": defaultAgent,
		"acpStates":    states,
	})
}

// serveAgentsPost is the POST /api/agents entry point. Two shapes share the
// route, distinguished by `source_id`:
//
//	{"source_id": "...", "name": "..."}  → duplicate an existing agent
//	{"name": "...", "acp_command": "..."} → create a custom ACP agent
//
// The body is decoded once here so the two paths cannot drift on validation.
func serveAgentsPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceID   string `json:"source_id"`
		Name       string `json:"name"`
		Specialty  string `json:"specialty"`
		HarnessID  string `json:"harness_id"`
		AcpCommand string `json:"acp_command"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.SourceID != "" {
		serveAgentsDuplicate(w, r, req.SourceID, req.Name)
		return
	}
	// {harness_id, name, specialty?} — the creation wizard's shape: pick the AI
	// first, then name the agent. Everything AI-side comes from that harness.
	if strings.TrimSpace(req.HarnessID) != "" {
		serveAgentsCreateOnHarness(w, r, req.HarnessID, req.Name, req.Specialty)
		return
	}
	serveAgentsCreate(w, r, req.Name, req.AcpCommand)
}

// serveAgentsCreateOnHarness creates an agent that runs on an EXISTING harness.
//
// This is the wizard's "create agent" step: the user picked a harness (step 1)
// and named the agent (step 2); the advanced choices (skills / MCP / knowledge
// base / tool grant) are applied afterwards through PATCH /api/agents.
func serveAgentsCreateOnHarness(w http.ResponseWriter, r *http.Request, harnessID, name, specialty string) {
	if name == "" || utf8.RuneCountInString(name) > 64 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAgentName")
		return
	}

	configMutex.Lock()
	defer configMutex.Unlock()

	if model.GetHarness(harnessID) == nil {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}

	created, err := agentstore.CreateAgentOnHarness(name, specialty, harnessID)
	if err != nil {
		slog.Error("failed to create agent on harness", "harness", harnessID, "error", err)
		switch {
		case errors.Is(err, agentstore.ErrAgentNameReserved):
			writeLocalizedErrorf(w, r, http.StatusConflict, "AgentNameReserved")
		case errors.Is(err, agentstore.ErrAgentNameTaken):
			writeLocalizedErrorf(w, r, http.StatusConflict, "AgentNameTaken")
		default:
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		}
		return
	}
	model.AddAgent(created)
	writeJSON(w, http.StatusOK, created)
}

// serveAgentsCreate creates a user-defined ACP agent from a spawn command
// (issue #557).
//
// The request shape is deliberately narrow. `backend` is NOT accepted from the
// client — the service always stamps model.CustomACPBackend — because a custom
// agent that borrowed a built-in backend ID would have its acp_command
// overwritten by the discovery sync on the next rescan.
func serveAgentsCreate(w http.ResponseWriter, r *http.Request, name, acpCommand string) {
	if name == "" || utf8.RuneCountInString(name) > 64 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAgentName")
		return
	}

	configMutex.Lock()
	defer configMutex.Unlock()

	created, err := agentstore.CreateCustomACPAgent(name, acpCommand)
	if err != nil {
		slog.Error("failed to create custom acp agent", "name", name, "error", err)
		switch {
		case errors.Is(err, agentstore.ErrAgentNameReserved):
			writeLocalizedErrorf(w, r, http.StatusConflict, "AgentNameReserved")
		case errors.Is(err, agentstore.ErrAgentNameTaken):
			writeLocalizedErrorf(w, r, http.StatusConflict, "AgentNameTaken")
		case errors.Is(err, agentstore.ErrAcpCommandRequired),
			errors.Is(err, agentstore.ErrAcpCommandTooLong):
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAcpCommand")
		default:
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		}
		return
	}

	// AddAgent recomputes every backend-derived field before publishing (see
	// model.applyBackendDerived), so this path assigns none of them by hand. A
	// custom-acp agent's backend is deliberately absent from the registry, so
	// CanRefreshModels/ThinkingEffortLevels stay at their zero values and every
	// capability arrives from the agent itself over ACP.
	model.AddAgent(created)

	writeJSON(w, http.StatusOK, created)
}

// serveAgentsDuplicate duplicates an existing agent into a new one.
func serveAgentsDuplicate(w http.ResponseWriter, r *http.Request, sourceID, name string) {
	if name == "" || utf8.RuneCountInString(name) > 64 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAgentName")
		return
	}

	configMutex.Lock()
	defer configMutex.Unlock()

	clone, err := agentstore.DuplicateAgent(sourceID, name)
	if err != nil {
		slog.Error("failed to duplicate agent", "source", sourceID, "error", err)
		if errors.Is(err, agentstore.ErrAgentNameReserved) {
			writeLocalizedErrorf(w, r, http.StatusConflict, "AgentNameReserved")
			return
		}
		if errors.Is(err, agentstore.ErrAgentNameTaken) {
			writeLocalizedErrorf(w, r, http.StatusConflict, "AgentNameTaken")
			return
		}
		if strings.Contains(err.Error(), "not found") {
			writeLocalizedErrorf(w, r, http.StatusNotFound, "AgentNotFound")
			return
		}
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}

	// AddAgent recomputes every backend-derived field BEFORE publishing, so
	// readers that hold the handed-out pointer never observe a half-populated
	// copy. Assigning them here instead is what left a duplicate with no model
	// source at all (the model-source row read all three answers as false).
	model.AddAgent(clone)

	writeJSON(w, http.StatusOK, clone)
}

func serveAgentsDelete(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	var req struct {
		ID string `json:"id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	if req.ID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}

	configMutex.Lock()
	defer configMutex.Unlock()

	// Cannot delete the default agent
	if req.ID == model.GetDefaultAgentID() {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "CannotDeleteDefaultAgent")
		return
	}

	agent := model.GetAgent(req.ID)
	if agent == nil {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "AgentNotFound")
		return
	}

	// Deleting an agent is allowed even while it owns conversations: they are
	// handed to the DEFAULT agent (issue #606). The only hard stop is a live
	// turn — rewriting a running session's identity would strand its executor on
	// a half-swapped row. Checked BEFORE closing ACP connections so a refused
	// delete does not kill live connections.
	//
	// The takeover target is the default AS SEEN FROM THE CALLER'S PROJECT, not
	// the raw configured default: that one may be scoped to another project
	// (PATCH refuses to scope the default, but it can be scoped BEFORE becoming
	// default). Handing the sessions to it would leave them on an agent this
	// project's GET /api/agents does not return, so the picker and model list
	// could not resolve it. Same rule as every other "which default" entry
	// point; the agent being deleted is excluded so the fallback can never pick
	// the row that is about to disappear.
	projectPath := middleware.GetProjectFromCookie(r)
	visible := visibleAgentsInProject(model.GetAgentList(), projectPath)
	candidates := make([]*model.Agent, 0, len(visible))
	for _, a := range visible {
		if a.ID != req.ID {
			candidates = append(candidates, a)
		}
	}
	replacement := model.GetAgent(visibleDefaultAgent(model.GetDefaultAgentID(), candidates, projectPath))
	if replacement == nil {
		// Nothing visible is left here (the deleted agent was the only one this
		// project could see). Handing the sessions to the configured default
		// anyway beats refusing the delete: the rows stay valid and the project
		// can re-scope or add an agent afterwards, whereas a dangling agent_id
		// strands every session and a 500 blocks the delete entirely.
		replacement = model.GetAgent(model.GetDefaultAgentID())
	}
	if replacement == nil {
		// Cannot happen in practice (the default is refused above only when the
		// caller names it), but deleting without a takeover target would strand
		// every session on a dangling agent_id.
		slog.Error("failed to resolve default agent for takeover", "deleting", req.ID)
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	running, err := service.AgentHasRunningSessions(req.ID)
	if err != nil {
		slog.Error("failed to check running sessions before delete", "agent", req.ID, "error", err)
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	if running {
		writeLocalizedErrorf(w, r, http.StatusConflict, "AgentHasRunningSessions")
		return
	}

	res, err := service.DeleteAgentWithTakeover(agent, replacement)
	if err != nil {
		if errors.Is(err, service.ErrAgentHasRunningSessions) {
			writeLocalizedErrorf(w, r, http.StatusConflict, "AgentHasRunningSessions")
			return
		}
		slog.Error("failed to delete agent", "agent", req.ID, "error", err)
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}

	// Close the ACP connections AFTER the commit, never before: the transaction
	// re-checks for a live turn and may still refuse, and closing first would kill
	// the very turn that refusal is protecting. Closing is required either way —
	// every connection is bound to the deleted agent (its process, its MCP
	// servers), so the replacement must build its own; when the backend matches,
	// that new connection resumes the stored acpSID instead of starting over
	// (CloseConnsByAgentID matches on the conn's own agent snapshot, so it keeps
	// working after the in-memory entry is gone).
	if agent.SupportsACP() {
		mgr := ai.GetACPConnManager()
		mgr.CloseConnsByAgentID(req.ID)
		slog.Info("closed ACP connections after agent delete", "agent", req.ID)
	}

	// Remove from in-memory maps. The capability record goes with it: the agent
	// id is reused by a later re-scan, and the row's own columns were deleted
	// with the agent, so keeping the cached record would serve the deleted
	// backend's model list as the re-created agent's own.
	//
	// Forget runs BEFORE the agent leaves the map: it resolves the agent's
	// harness through the roster, and an agent that is already gone would look
	// like "no harness" and leave the harness's entry behind.
	//
	// The "already asked" flag on the harness row is cleared only when this was
	// its LAST agent (the store decides that): a sibling still running there has
	// been asked already, but a harness nobody runs on must not keep saying
	// acp_initialized = 1 or the next agent created there is skipped by the
	// automatic probe. The agent row is already deleted by now, so this goes by
	// harness id.
	harnessID := agent.HarnessID
	resetAgentRuntimeState(req.ID)
	model.DeleteAgent(req.ID)
	if harnessID != "" && !harnessHasAnyAgent(harnessID) {
		clearHarnessACPInitialized(harnessID)
	}

	slog.Info("agent deleted with takeover",
		"agent", req.ID,
		"replacement", replacement.ID,
		"sessions", res.Sessions,
		"tasks", res.Tasks,
		"groups", res.Groups)

	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":            req.ID,
		"sessions":           res.Sessions,
		"tasks":              res.Tasks,
		"groups":             res.Groups,
		"replacementAgentId": replacement.ID,
		"replacementName":    replacement.Name,
	})
}

// serveAgentsPatch handles PATCH /api/agents — updates an agent's configurable fields.
// isValidThinkingEffort checks if a thinking effort level is valid for an agent
// in a given session. It checks levels based on which path the turn takes:
//   - ACP (any agent with an acp_command): the live session's own model list
//     when it has one, otherwise the agent-level levels from
//     AgentCapabilityRegistry
//   - In-process (the built-in agent): only static ThinkingEffortLevels from
//     BackendSpec
//   - Neither has levels: allow any value (backward compatible)
func isValidThinkingEffort(agent *model.Agent, level, sessionID string) bool {
	reg := ai.GetAgentCapabilityRegistry()

	if agent.SupportsACP() {
		// ACP mode: prefer the list THIS session's model advertised. The
		// agent-level registry only remembers whichever session refreshed it
		// last, and levels are per model — validating a deepseek pick against
		// glm's list both rejects valid levels and accepts ones the model will
		// refuse.
		if offered, known := sessionOffersThinkingEffort(sessionID, agent.ID, level); known {
			return offered
		}
		// ACP-reported agent-level levels
		if es := reg.GetThinkingEffortState(agent.ID, ""); es != nil && len(es.AvailableLevels) > 0 {
			for _, l := range es.AvailableLevels {
				if l.ID == level {
					return true
				}
			}
			return false
		}
		// No ACP levels yet (pool not initialized) — allow any value
		return true
	}

	// CLI mode: check static levels from BackendSpec
	if len(agent.ThinkingEffortLevels) > 0 {
		for _, l := range agent.ThinkingEffortLevels {
			if l == level {
				return true
			}
		}
		return false
	}

	// No static levels and not ACP — allow any value
	return true
}

// agentOffersModel reports whether modelID is in the agent's stored model list
// or in the list the ACP runtime reported for it.
func agentOffersModel(agent *model.Agent, agentID, modelID string) bool {
	if agent == nil || modelID == "" {
		return false
	}
	for _, m := range agent.Models {
		if m.ID == modelID {
			return true
		}
	}
	if mls := ai.GetAgentCapabilityRegistry().GetModelListState(agentID, ""); mls != nil {
		for _, m := range mls.Models {
			if m.ID == modelID {
				return true
			}
		}
	}
	return false
}

// sessionOffersThinkingEffort reports whether the model this session runs
// advertises the level. known=false means that model's list has not been
// learned yet (callers fall back to the agent-level registry).
func sessionOffersThinkingEffort(sessionID, agentID, level string) (offered, known bool) {
	if sessionID == "" {
		return false, false
	}
	// Only sessions that HAVE a row can be looked up; agent-level callers
	// (settings) pass an empty id and are answered from the agent-level list.
	if service.GetSessionAgentID(sessionID) == "" {
		return false, false
	}
	// The session row's model is authoritative; a session created without one
	// will run the agent's default on its first turn.
	modelID := service.GetSessionModel(sessionID)
	if modelID == "" {
		if a := model.GetAgent(agentID); a != nil {
			modelID = a.DefaultModelID()
		}
	}
	if modelID == "" {
		return false, false
	}
	levels, ok := ai.GetAgentCapabilityRegistry().ThinkingEffortsForModel(agentID, modelID)
	if !ok {
		return false, false
	}
	for _, l := range levels {
		if l.ID == level {
			return true, true
		}
	}
	return false, true
}

// Expects: {"id": "claude", "preferred_model": "claude-opus-4-5", "preferred_thinking_effort": "high", ...}
// Patchable fields: preferred_model, preferred_thinking_effort,
// name, specialty, custom_system_prompt, avatar, avatar_style, avatar_seed,
// sort_order, auto_approve. (transport is derived, not patchable.)
func serveAgentsPatch(w http.ResponseWriter, r *http.Request) { //nolint:gocognit,gocyclo // multi-field agent patch logic
	var patch map[string]any
	if !decodeJSON(w, r, &patch) {
		return
	}

	agentID, _ := patch["id"].(string)
	if agentID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}

	configMutex.Lock()
	// NOT deferred: the ACP connections are closed AFTER this lock is released
	// (closing waits for the old process to exit). `unlock` is called on every
	// return path; the deferred call is a safety net for a future early return
	// that forgets it (an unlock of an unlocked mutex is a no-op here only if
	// we track it — so the deferred call checks the flag).
	unlocked := false
	unlock := func() {
		if !unlocked {
			unlocked = true
			configMutex.Unlock()
		}
	}
	defer unlock()

	agent := model.GetAgent(agentID)
	if agent == nil {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "AgentNotFound")
		return
	}

	// An app-provided agent's PERSONA is owned by the app: the next manifest
	// sync would overwrite it, so accepting the edit would be a lie.
	// Backend/model/provider/effort/tools/auto-approve/disabled remain the
	// user's. The app's own page never sends these fields; this guard is for
	// the API.
	//
	// 技能清单与 MCP 清单**不在此列**：它们跟普通专家一样可改（应用清单里的
	// skills / mcp 只是初始勾选，应用升级时按清单覆盖用户的选择）。
	if agent.SourceApp != "" {
		for _, field := range []string{
			"name", "specialty", "custom_system_prompt", "avatar", "avatar_style", "avatar_seed",
			"acp_command",
		} {
			if _, exists := patch[field]; exists {
				writeJSON(w, http.StatusConflict, map[string]string{
					strReqError: "this field is provided by the app and cannot be edited here",
					"field":     field,
				})
				return
			}
		}
	}

	// A changed ACP command invalidates its running processes: they were
	// spawned with the previous one. Closing the connections happens only after
	// the new command is published, so no concurrent turn can observe the old
	// command and spawn a replacement.
	closeACPConns := false
	// Which connections to close once the lock is released: a whole harness
	// (every agent on it) or one agent (an agent with no harness).
	closeConnsFor := ""
	closeAgentConns := ""

	ap := agentstore.AgentPatch{}

	// Validate and apply preferred_mode
	if v, exists := patch["preferred_mode"]; exists {
		modeID, _ := v.(string)
		if modeID != "" {
			// Validate against ACP available modes for this agent
			reg := ai.GetAgentCapabilityRegistry()
			if !reg.IsModeAvailable(agentID, modeID) {
				writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidModeForAgent")
				return
			}
		}
		ap.PreferredMode = &modeID
	}

	// Validate and apply preferred_model
	if v, exists := patch["preferred_model"]; exists {
		modelID, _ := v.(string)
		if modelID != "" {
			found := false
			for _, m := range agent.Models {
				if m.ID == modelID {
					found = true
					break
				}
			}
			// Accept models reported by the ACP runtime even if they aren't in
			// the stored agent.Models list (runtime union of both sources).
			if !found {
				reg := ai.GetAgentCapabilityRegistry()
				if mls := reg.GetModelListState(agentID, ""); mls != nil {
					for _, m := range mls.Models {
						if m.ID == modelID {
							found = true
							break
						}
					}
				}
			}
			// A bound provider makes the model list advisory: the endpoint is
			// user-chosen (often a BYOK gateway) and may serve ids neither the
			// CLI discovery nor the ACP runtime has listed. Without one, the
			// list stays authoritative so a typo cannot be saved.
			//
			// The binding is resolved for THIS patch, not from the stored agent:
			// "bind a provider" and "pick a model" routinely arrive together
			// (one settings save), and reading the old row made the model name
			// subject to a catalog it was never meant to be checked against —
			// the user could not save a valid model for the endpoint they were
			// binding in the same request.
			if !found && !providerBoundAfterPatch(agent, patch) {
				writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidModelForAgent")
				return
			}
		}
		ap.PreferredModel = &modelID
	}

	// Validate and apply preferred_thinking_effort
	if v, exists := patch["preferred_thinking_effort"]; exists {
		level, _ := v.(string)
		if level != "" {
			found := isValidThinkingEffort(agent, level, "")
			if !found {
				writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidThinkingEffort")
				return
			}
		}
		ap.PreferredThinkingEffort = &level
	}

	// Validate and apply preferred_config_options: the defaults for the agent's
	// own generic config options (issue #746). The body is a FLAT map of
	// configId → value; it is stored against the agent's default model by
	// default (what the settings page shows). The session drawer's star button
	// targets the model the session runs instead, named by the optional
	// `preferred_config_options_model` field.
	if v, exists := patch["preferred_config_options"]; exists {
		raw, _ := v.(map[string]any)
		// Same request may switch the default model; the picks then belong to
		// the NEW default, not the one this row still holds.
		defaultModelID := agent.DefaultModelID()
		if next, ok := patch["preferred_model"].(string); ok && next != "" {
			defaultModelID = next
		}
		if target, hasTarget := patch["preferred_config_options_model"].(string); hasTarget {
			// An explicit model (including "" for agents that advertise no model
			// option at all) wins over the default model. A non-empty unknown id
			// is rejected just like preferred_model, otherwise it would bypass
			// all option validation (unknown model => offered list is nil).
			if target != "" && !agentOffersModel(agent, agentID, target) && !providerBoundAfterPatch(agent, patch) {
				writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidModelForAgent")
				return
			}
			defaultModelID = target
		}
		picks := make(map[string]string, len(raw))
		offered := ai.GetAgentCapabilityRegistry().GetExtraConfigOptions(agentID, defaultModelID)
		known := make(map[string]ai.ExtraConfigOption, len(offered))
		for _, opt := range offered {
			known[opt.ConfigID] = opt
		}
		for id, rawValue := range raw {
			value, _ := rawValue.(string)
			if id == "" || value == "" {
				continue
			}
			// offered != nil means this model's list is KNOWN — including the
			// empty case, where every id must be refused. nil means it has never
			// been learned, so there is nothing to validate against.
			if offered != nil {
				opt, ok := known[id]
				if !ok {
					writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidConfigOption")
					return
				}
				if opt.Type == "boolean" {
					if _, err := strconv.ParseBool(value); err != nil {
						writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidConfigOption")
						return
					}
				}
			}
			picks[id] = value
		}
		// One model's entry only: the read-modify-write runs in its own
		// transaction, so another model's picks (or a concurrent session's) are
		// never overwritten.
		ap.ConfigOptionsForModel = &agentstore.ConfigOptionsModelPatch{ModelID: defaultModelID, Picks: picks}
	}

	// Validate and apply acp_command. This is what makes a user-defined ACP
	// agent runnable (issue #557): spawn reads agent.AcpCommand directly, and
	// Agent.SupportsACP() is exactly "AcpCommand != """. The transport is kept
	// in step here rather than left to the caller, because an agent that
	// advertises acp-stdio without a command (or holds a command while running
	// CLI) is a state nothing else in the system repairs.
	//
	// Only an agent whose backend has NO registry spec may be edited. For a
	// spec-backed agent the discovery sync owns this column
	// (model.syncAgentInfrastructure rewrites acp_command and transport by
	// backend on every rescan/startup), so an edit would silently revert.
	// Refusing it here keeps the API honest even if a client sends the field
	// anyway. Agents without a spec (a custom ACP agent, or a YAML-defined one
	// like the E2E acp-mock) are never touched by that sync.
	if v, exists := patch["acp_command"]; exists {
		if model.FindSpecByBackend(agent.Backend) != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "AcpCommandManagedByDiscovery")
			return
		}
		acpCommand, _ := v.(string)
		acpCommand = strings.TrimSpace(acpCommand)
		if len(acpCommand) > agentstore.MaxAcpCommandBytes {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAcpCommand")
			return
		}
		ap.AcpCommand = &acpCommand
		if acpCommand == "" {
			// A custom ACP agent has no CLI factory behind it, so an empty
			// command leaves it with NO usable transport at all — every turn
			// would fail at backend creation. Refuse instead of silently
			// bricking the agent; deleting it is the way to retire one.
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAcpCommand")
			return
		}
		// A changed command invalidates every running process of this agent:
		// they were spawned with the previous one.
		closeACPConns = acpCommand != agent.AcpCommand
	}

	// Validate and apply name
	if v, exists := patch["name"]; exists {
		name, _ := v.(string)
		if name == "" || utf8.RuneCountInString(name) > 64 {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAgentName")
			return
		}
		ap.Name = &name
	}

	// Validate and apply specialty
	if v, exists := patch["specialty"]; exists {
		specialty, _ := v.(string)
		if utf8.RuneCountInString(specialty) > 128 {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAgentSpecialty")
			return
		}
		ap.Specialty = &specialty
	}

	// Validate and apply avatar (raw DiceBear SVG string or an uploaded raster
	// data URI; "" clears it back to the built-in per-backend icon).
	if v, exists := patch["avatar"]; exists {
		avatarValue, _ := v.(string)
		if avatarValue != "" && (len(avatarValue) > avatar.MaxBytes || !avatar.Validate([]byte(avatarValue))) {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAgentAvatar")
			return
		}
		ap.Avatar = &avatarValue
		// Provenance only makes sense for a generated avatar. Whenever the
		// image changes, clear any style/seed the patch did not explicitly
		// provide; otherwise the row would claim a style for an avatar it no
		// longer describes.
		if ap.AvatarStyle == nil {
			empty := ""
			ap.AvatarStyle = &empty
		}
		if ap.AvatarSeed == nil {
			empty := ""
			ap.AvatarSeed = &empty
		}
	}

	// Validate and apply avatar provenance (which DiceBear style and seed
	// produced the stored SVG). The server does not own the style catalog, so
	// the values are opaque strings with only length caps.
	if v, exists := patch["avatar_style"]; exists {
		style, _ := v.(string)
		if len(style) > 64 {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAgentAvatar")
			return
		}
		ap.AvatarStyle = &style
	}
	if v, exists := patch["avatar_seed"]; exists {
		seed, _ := v.(string)
		if utf8.RuneCountInString(seed) > 128 {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAgentAvatar")
			return
		}
		ap.AvatarSeed = &seed
	}

	// Validate and apply custom_system_prompt
	if v, exists := patch["custom_system_prompt"]; exists {
		customPrompt, _ := v.(string)
		if len(customPrompt) > 32*1024 {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidSystemPrompt")
			return
		}
		if containsPromptOverride(customPrompt) {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "SystemPromptOverride")
			return
		}
		ap.CustomSystemPrompt = &customPrompt
	}

	// Validate and apply sort_order
	if v, exists := patch["sort_order"]; exists {
		switch n := v.(type) {
		case float64:
			order := int(n)
			if order < 0 {
				writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidSortOrder")
				return
			}
			ap.SortOrder = &order
		case int:
			if n < 0 {
				writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidSortOrder")
				return
			}
			ap.SortOrder = &n
		default:
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidSortOrder")
			return
		}
	}

	// Validate and apply auto_approve (per-agent default for the new-session
	// auto-approve toggle).
	if v, exists := patch["auto_approve"]; exists {
		autoApprove, ok := v.(bool)
		if !ok {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		ap.AutoApprove = &autoApprove
	}

	// Validate and apply disabled (hide from every new-entry picker). The
	// default agent must stay usable, so disabling it is refused — mirroring
	// the delete guard's CannotDeleteDefaultAgent.
	if v, exists := patch["disabled"]; exists {
		disabled, ok := v.(bool)
		if !ok {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		if disabled && agentID == model.GetDefaultAgentID() {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "CannotDisableDefaultAgent")
			return
		}
		ap.Disabled = &disabled
	}

	// Project context injection (AGENTS.md / CLAUDE.md). Built-in backend only:
	// an external backend reads those files itself, and its own flag silences
	// them, so the switch has no meaning there. Accepted for any backend anyway
	// (same reasoning as tool_policy above) so configuring before switching
	// backend does not lose the choice.
	if v, exists := patch["skip_project_context"]; exists {
		skip, ok := v.(bool)
		if !ok {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		ap.SkipProjectContext = &skip
	}

	// MCP checklist. The payload is the checklist itself:
	//   {"picked":["a","b"],"unpicked":["c"]}
	// Only the checklist is stored; the server definitions live in config.yaml.
	// 一个服务勾没勾 = 在 picked 里 / 在 unpicked 里 / 两边都没写时按默认表。
	//
	// No connection teardown is needed: ACPConn compares a policy hash before
	// each turn and reconnects with the new list, so the change lands on the
	// next turn without interrupting one in flight.
	if v, exists := patch["mcp_servers"]; exists {
		raw, ok := v.(map[string]any)
		if !ok {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		policy, err := decodeMCPChecklist(raw)
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		ap.MCPServers = &policy
	}

	// Knowledge-base checklist: which collections this agent may read and
	// write. Same shape as the MCP checklist above, but the entries are
	// collection IDS (a collection can be renamed; a name would break the
	// binding).
	if v, exists := patch["kb_collections"]; exists {
		raw, ok := v.(map[string]any)
		if !ok {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		policy, err := decodeKBChecklist(raw)
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		ap.KBCollections = &policy
	}

	// Delegation models: models a sub-task may run on, each with the user's
	// condition for using it. Built-in backend only in effect, accepted on any
	// backend (same reasoning as tool_policy: configure before switching).
	if v, exists := patch["delegation_models"]; exists {
		encoded, err := json.Marshal(v)
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		var list []model.DelegationModel
		if err := json.Unmarshal(encoded, &list); err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		// Validate BEFORE normalizing: normalization drops duplicates, and a
		// duplicate is a mistake the user should be told about rather than
		// silently merged.
		trimmed := make([]model.DelegationModel, len(list))
		for i, d := range list {
			trimmed[i] = model.DelegationModel{
				Model:          strings.TrimSpace(d.Model),
				Prompt:         strings.TrimSpace(d.Prompt),
				ThinkingEffort: strings.ToLower(strings.TrimSpace(d.ThinkingEffort)),
			}
		}
		if err := model.ValidateDelegationModels(trimmed); err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		list = model.NormalizeDelegationModels(list)
		for _, d := range list {
			if d.Model == "" {
				continue
			}
			// Same rule as preferred_model: a bound provider makes the list
			// advisory (the endpoint is user-chosen and may serve ids no
			// catalog lists), otherwise the id must be one the agent offers.
			if !agentOffersModel(agent, agentID, d.Model) && !providerBoundAfterPatch(agent, patch) {
				writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidModelForAgent")
				return
			}
		}
		ap.DelegationModels = &list
	}

	// Tool grant (built-in backend only). Decoded from the same raw JSON the
	// agent's own column uses, so the client sends one shape and the server
	// stores it verbatim (after normalization).
	//
	// Accepted for ANY backend rather than only builtin: a user may configure
	// the grant before switching the agent's backend, and rejecting it would
	// lose that work. It has no effect on an external CLI, which is what the
	// settings page communicates by hiding the editor.
	if v, exists := patch["tool_policy"]; exists {
		encoded, err := json.Marshal(v)
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		var policy model.ToolPolicy
		if err := json.Unmarshal(encoded, &policy); err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		if err := model.ValidateToolPolicy(policy); err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		// The per-turn budgets moved to the harness (PATCH /api/harnesses
		// tool_budgets): an expert keeps only its capability grant and the
		// work-dir fence. Whatever the body carries in the budget fields is
		// dropped here so there is exactly one place they can come from.
		policy = policy.WithBudgets(model.ToolBudgets{})
		normalized := policy.Normalized()
		ap.ToolPolicy = &normalized
		// The three allow bits are app-owned until the user changes them. Only
		// a change to those bits counts; a budget or work-dir edit must not
		// stop a later app upgrade from updating the grants.
		if !agent.ToolPolicy.AllowEqual(normalized) {
			custom := true
			ap.ToolPolicyCustom = &custom
		}
	}

	// Skill checklist: the names this agent explicitly TICKED (skill_allow) and
	// UNTICKED (skill_unpicked). Names are canonicalized and sorted on write so
	// the stored value is stable.
	//
	// 勾没勾的判据只有一条（skill.SkillPicked）：显式勾 → 勾；显式取消 → 不勾；
	// 两边都没写 → 按来源的默认表（系统内置、自我提升维护的技能、应用自带、你主动加的默认勾
	// 上；扫描发现的默认不勾）。所以 skill_allow 不再是一张「空 = 全不注入」的
	// 白名单，而是「我明确勾了这些」。
	//
	// The agent's own native skills never need an entry and are never injected
	// by ClawBench.
	if v, exists := patch["skill_allow"]; exists {
		names, ok := decodeStringArray(v)
		if !ok {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		normalized := model.NormalizeSkillNames(names)
		ap.SkillAllow = &normalized
	}
	if v, exists := patch["skill_unpicked"]; exists {
		names, ok := decodeStringArray(v)
		if !ok {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		normalized := model.NormalizeSkillNames(names)
		ap.SkillUnpicked = &normalized
	}

	// Validate and apply project_scope (仅当前项目). true binds the agent to the
	// caller's current project; false clears the scope back to global. The
	// default agent must stay globally visible, so scoping it is refused —
	// mirroring CannotDisableDefaultAgent (other projects must always be able
	// to fall back to a default agent).
	if v, exists := patch["project_scope"]; exists {
		scoped, ok := v.(bool)
		if !ok {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		if scoped {
			if agentID == model.GetDefaultAgentID() {
				writeLocalizedErrorf(w, r, http.StatusBadRequest, "CannotScopeDefaultAgent")
				return
			}
			projectPath := middleware.GetProjectFromCookie(r)
			if projectPath == "" {
				writeLocalizedErrorf(w, r, http.StatusBadRequest, "NoProjectSelected")
				return
			}
			// Write path: registering an unknown project is intentional (see
			// projectIDArg) — scoping must work even if the project has no row
			// yet, and the read side resolves the id back through the registry.
			projectID, pidErr := service.ProjectIDForPath(projectPath)
			if pidErr != nil {
				writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
				return
			}
			ap.ProjectID = &projectID
		} else {
			ap.ClearProjectID = true
		}
	}

	// Model-provider binding. null clears the binding (back to the CLI's own
	// configuration); a number points at a providers row.
	//
	// Validation lives here rather than in the service because it needs the
	// agent's backend, and because a config-file backend additionally requires
	// the caller to acknowledge that ClawBench will modify a file outside its
	// data directory.
	if v, exists := patch["provider_id"]; exists {
		if v == nil {
			ap.ClearProviderID = true
		} else {
			num, ok := v.(float64)
			if !ok || num <= 0 {
				writeLocalizedErrorf(w, r, http.StatusBadRequest, "ProviderNotFound")
				return
			}
			providerID := int64(num)
			provider, err := service.GetProvider(providerID)
			if err != nil {
				writeProviderError(w, r, err)
				return
			}
			if !model.ProviderEnvSupportedProvider(agent.Backend, provider) {
				writeLocalizedErrorf(w, r, http.StatusBadRequest, "ProviderUnsupported",
					map[string]any{"Backend": agent.Backend, "Protocol": provider.Protocol})
				return
			}
			// A provider row can predate the auth-mode rule (or be edited by
			// hand), so the binding is the last place to catch a combination
			// the CLI cannot express — otherwise the agent saves and then fails
			// every turn with nothing pointing at the auth mode.
			//
			// Credential-only providers (no endpoint, the backend's own official
			// service) never reach the wire with a protocol, so the mode is moot.
			if !model.ProviderOwnServiceMode(agent.Backend, provider) {
				if aerr := model.ProviderAuthModeError(agent.Backend, provider.Protocol, provider.AuthMode); aerr != nil {
					writeLocalizedErrorf(w, r, http.StatusBadRequest, "ProviderInvalid",
						map[string]any{"Reason": aerr.Error(), "field": "authMode"})
					return
				}
			}
			if model.ProviderUsesConfigDir(agent.Backend) && !model.ProviderOwnServiceMode(agent.Backend, provider) {
				// The file has to declare the models, or the CLI cannot resolve
				// any id and every turn fails at spawn. Refuse it here, where the
				// message can point at the model list, instead of letting the
				// writer fail with a bare 500.
				if merr := model.ProviderConfigDirModelsError(agent.Backend, provider); merr != nil {
					writeLocalizedErrorf(w, r, http.StatusBadRequest, "ProviderInvalid",
						map[string]any{"Reason": merr.Error(), "field": "models"})
					return
				}
				// Per-agent directory: no cross-agent conflict is possible, but
				// the write still touches disk, so it needs consent when the
				// backend cannot keep the secret in the environment.
				if model.ProviderConfigSecretInFile(agent.Backend) {
					if confirmed, _ := patch["confirm_config_write"].(bool); !confirmed {
						writeLocalizedErrorf(w, r, http.StatusConflict, "ProviderConfigConsentRequired",
							map[string]any{"Files": service.ProviderConfigDir(agentID)})
						return
					}
				}
				if werr := service.ApplyProviderConfigDirToAgent(agent.Backend, agentID, provider); werr != nil {
					slog.Error("apply provider config dir failed",
						"agent_id", agentID, "backend", agent.Backend, "error", werr)
					writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
					return
				}
			} else if model.ProviderUsesConfigFile(agent.Backend) {
				conflicts, cerr := service.ProviderBindingConflict(agent.Backend, agentID, providerID)
				if cerr != nil {
					writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
					return
				}
				if len(conflicts) > 0 {
					writeLocalizedErrorf(w, r, http.StatusConflict, "ProviderConfigConflict",
						map[string]any{"Agents": strings.Join(conflicts, ", ")})
					return
				}
				if confirmed, _ := patch["confirm_config_write"].(bool); !confirmed {
					files := service.ProviderConfigPaths(agent.Backend)
					writeLocalizedErrorf(w, r, http.StatusConflict, "ProviderConfigConsentRequired",
						map[string]any{"Files": strings.Join(files, ", ")})
					return
				}
				// Write the file BEFORE persisting the binding: a failed write
				// must not leave an agent pointing at a provider the CLI never
				// learned about.
				if werr := service.ApplyProviderConfigToBackend(agent.Backend, provider); werr != nil {
					slog.Error("apply provider config failed",
						"agent_id", agentID, "backend", agent.Backend, "error", werr)
					writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
					return
				}
			}
			ap.ProviderID = &providerID
			// Re-point the preferred model at the new provider. Binding used to
			// leave the old name in place, which produced a state nothing could
			// explain: the settings page showed model A while every turn silently
			// ran the provider's default, because DefaultModelID() drops a pin the
			// endpoint does not serve. That same dropped pin is what made the
			// self-test report a failure for an agent that would have worked.
			//
			// Only rewritten when the caller did not set one explicitly in the
			// same patch — an explicit preferred_model stays authoritative, and
			// providerAcceptsPin still honors a deliberate out-of-list pick for
			// backends that can declare it inline.
			if _, explicit := patch["preferred_model"]; !explicit {
				if replacement := agent.PreferredModelForProvider(provider); replacement != agent.PreferredModel {
					ap.PreferredModel = &replacement
				}
			}
		}
	}

	// Persist to database
	if err := agentstore.PatchAgentFields(agentID, ap); err != nil {
		if errors.Is(err, agentstore.ErrAgentNameReserved) {
			writeLocalizedErrorf(w, r, http.StatusConflict, "AgentNameReserved")
			return
		}
		if errors.Is(err, agentstore.ErrAgentNameTaken) {
			writeLocalizedErrorf(w, r, http.StatusConflict, "AgentNameTaken")
			return
		}
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}

	// Update in-memory agent for immediate reflection. Routed through
	// model.UpdateAgent so the edit is published copy-on-write: readers hold the
	// previous *Agent and read its fields without the lock, so mutating that
	// object in place would race them (configMutex does not cover readers in
	// internal/service / internal/ai). The returned copy is the published one,
	// so echo it rather than the now-stale pointer read before the update.
	updated := model.UpdateAgent(agentID, func(agent *model.Agent) {
		if ap.PreferredMode != nil {
			agent.PreferredMode = *ap.PreferredMode
		}
		if ap.PreferredModel != nil {
			agent.PreferredModel = *ap.PreferredModel
		}
		if ap.PreferredThinkingEffort != nil {
			agent.PreferredThinkingEffort = *ap.PreferredThinkingEffort
		}
		if ap.ConfigOptionsForModel != nil {
			// The DB write already succeeded above; mirror it so GET /api/agents
			// (and the next turn's fallback) see the new default immediately.
			agent.SetConfigOptionsForModel(ap.ConfigOptionsForModel.ModelID, ap.ConfigOptionsForModel.Picks)
		}
		if ap.AcpCommand != nil {
			agent.AcpCommand = *ap.AcpCommand
		}
		if ap.Name != nil {
			agent.Name = *ap.Name
		}
		if ap.Specialty != nil {
			agent.Specialty = *ap.Specialty
		}
		if ap.Avatar != nil {
			agent.Avatar = *ap.Avatar
		}
		if ap.AvatarStyle != nil {
			agent.AvatarStyle = *ap.AvatarStyle
		}
		if ap.AvatarSeed != nil {
			agent.AvatarSeed = *ap.AvatarSeed
		}
		if ap.CustomSystemPrompt != nil {
			// The composed prompt is derived from this text; UpdateAgent
			// recomposes it after this closure returns.
			agent.CustomSystemPrompt = *ap.CustomSystemPrompt
		}
		if ap.SortOrder != nil {
			agent.SortOrder = *ap.SortOrder
		}
		if ap.AutoApprove != nil {
			agent.AutoApprove = *ap.AutoApprove
		}
		if ap.Disabled != nil {
			agent.Disabled = *ap.Disabled
		}
		if ap.MCPServers != nil {
			// Copy the slice too: the caller's policy object is reused after this
			// closure, and readers of the published agent must never share
			// backing storage with it.
			policy := *ap.MCPServers
			policy.Picked = append([]string(nil), policy.Picked...)
			policy.Unpicked = append([]string(nil), policy.Unpicked...)
			agent.MCPServers = policy
		}
		if ap.ToolPolicy != nil {
			// Same slice-copy reasoning as the MCP policy above.
			policy := *ap.ToolPolicy
			policy.Allow = append([]string(nil), policy.Allow...)
			agent.ToolPolicy = policy
		}
		if ap.SkillAllow != nil {
			// Copy: the caller's slice must not be shared with the published
			// agent (same reasoning as the MCP/tool policies above).
			agent.SkillAllow = append([]string(nil), (*ap.SkillAllow)...)
		}
		if ap.SkillUnpicked != nil {
			agent.SkillUnpicked = append([]string(nil), (*ap.SkillUnpicked)...)
		}
		if ap.KBCollections != nil {
			// Same slice-copy reasoning as the MCP policy above.
			policy := *ap.KBCollections
			policy.Picked = append([]int64(nil), policy.Picked...)
			policy.Unpicked = append([]int64(nil), policy.Unpicked...)
			agent.KBCollections = policy
		}
		if ap.DelegationModels != nil {
			agent.DelegationModels = append([]model.DelegationModel(nil), (*ap.DelegationModels)...)
		}
		if ap.ClearProjectID {
			agent.ProjectID = nil
		} else if ap.ProjectID != nil {
			pid := *ap.ProjectID
			agent.ProjectID = &pid
		}
		if ap.ClearProviderID {
			agent.ProviderID = nil
		} else if ap.ProviderID != nil {
			pid := *ap.ProviderID
			agent.ProviderID = &pid
		}
	})

	if updated == nil {
		// Defensive, and believed unreachable: every mutator takes configMutex,
		// which this handler holds for its whole body, so the agent cannot be
		// deleted between the read above and this update. Kept as a guard for
		// the day that stops being true.
		writeLocalizedErrorf(w, r, http.StatusNotFound, "AgentNotFound")
		return
	}

	// The per-agent skill checklist changed, so its cached injection table is
	// stale. Cheap: this only drops the per-agent cache, and the next turn
	// rebuilds it.
	if ap.SkillAllow != nil || ap.SkillUnpicked != nil {
		skill.Global().Invalidate()
	}

	// The new command is now published, so closing the old ACP connections
	// cannot race a turn into spawning a replacement.
	if closeACPConns {
		// A different command means a different agent program: what the old one
		// reported (models, modes, commands) describes something that is no
		// longer installed here, and "already asked" must not stop the new one
		// from being asked. Same treatment as a backend switch — and the
		// harness's persisted snapshot goes with it (it is the harness's row
		// now, not the agent's).
		//
		// The command lives on the harness, so the reset covers the whole
		// harness: every agent running on it loses the old program's answer.
		// The connections themselves are closed AFTER the config lock is
		// released (see closeConnsFor below): closing waits for the old process
		// to exit, which is too long to hold that lock for.
		if h := model.GetHarness(agent.HarnessID); h != nil {
			resetHarnessRuntimeState(h.ID)
			closeConnsFor = h.ID
		} else {
			resetAgentRuntimeState(agentID)
			if err := agentstore.ClearHarnessSnapshot(agentID); err != nil {
				slog.Warn("failed to clear harness snapshot", "agent", agentID, "error", err)
			}
			closeConnsFor = ""
			closeAgentConns = agentID
		}
		slog.Info("closing ACP connections", "agent", agentID, "reason", "acp command changed")
	}

	// A cleared binding must also undo the config-file edit — but only when no
	// other agent of the same backend still needs it. Reconcile covers both
	// directions (restore when unbound, re-apply when bound).
	if _, touched := patch["provider_id"]; touched {
		if model.ProviderNeedsConfigWrite(agent.Backend) {
			if rerr := service.ReconcileProviderConfigs(); rerr != nil {
				slog.Warn("reconcile provider configs failed", "agent_id", agentID, "error", rerr)
			}
		}
	}

	// Everything the response needs is done; drop the lock before closing the
	// old processes (close() waits for them to exit, up to 3s each).
	unlock()
	if closeConnsFor != "" {
		closeHarnessConns(closeConnsFor)
	}
	if closeAgentConns != "" {
		ai.GetACPConnManager().CloseConnsByAgentID(closeAgentConns)
	}

	writeJSON(w, http.StatusOK, updated)
}

// containsPromptOverride checks for common prompt injection patterns that attempt
// to override built-in safety rules. This is a best-effort heuristic, not a
// comprehensive security boundary — the actual safety boundary is enforced by
// the AI model itself at inference time.
func containsPromptOverride(prompt string) bool {
	return model.PromptLooksLikeOverride(prompt)
}

// agentUsesACP reports whether a refresh should ask the agent over ACP. Every
// agent with an ACP command does; only the built-in agent is refreshed locally.
func agentUsesACP(a *model.Agent) bool {
	return a != nil && a.SupportsACP()
}

// builtinModelRefresher is the subset of ai.ModelListProvider this file needs.
//
// Declared as a local interface (not imported as ai.ModelListProvider) so the
// assertion below reads as "this backend can answer for one agent" without the
// handler depending on the provider contract's full shape.
type builtinModelRefresher interface {
	ModelListState(agentID string) *ai.ModelListState
}

// builtinModelRefresherFor returns the in-process backend's model refresher.
//
// Resolved through the in-process factory registry rather than the backend
// plugin registry: handler code never imports the plugin package (that would
// make the dependency circular, since plugins register INTO internal/ai).
func builtinModelRefresherFor(backendID string) (builtinModelRefresher, bool) {
	factory := ai.LookupInProcessBackend(backendID)
	if factory == nil || factory.NewBackendFn == nil {
		return nil, false
	}
	refresher, ok := factory.NewBackendFn().(builtinModelRefresher)
	return refresher, ok
}

// respondWithBuiltinModels answers POST /api/harnesses/{id}/refresh-models for
// an in-process harness, and reports whether it handled the request.
//
// The built-in agent has nothing to discover: its models are the provider
// binding the user configured, and its backend names them without a probe. It
// is therefore answered here, not by the discovery path below — that path asks
// for a BackendSpec model source, and the built-in backend deliberately has
// none (no CLI to probe). Without this branch the drawer's refresh button
// answered 400 ModelDiscoveryNotSupported for the one agent whose list is
// already known, while the startup path had silently started showing it.
//
// Persisting the list would be wrong: it is derived from the provider (which
// already owns the truth) and prices must never reach the database. Nothing is
// written; the response IS the state.
func respondWithBuiltinModels(w http.ResponseWriter, r *http.Request, agent *model.Agent) bool {
	if agent == nil || !agent.BuiltinBackend {
		return false
	}
	refresher, ok := builtinModelRefresherFor(agent.Backend)
	if !ok {
		return false
	}
	state := refresher.ModelListState(agent.ID)
	if state == nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ModelDiscoveryNotSupported")
		return true
	}
	resolved := model.WithPrices(state.ResolvedModels)
	if len(resolved) == 0 {
		resolved = model.WithPrices(state.Models)
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": resolved})
	return true
}

// refreshViaACPProbe answers POST /api/harnesses/{id}/refresh-models for an ACP
// harness by asking the AI itself, then deleting the throwaway session.
//
// Writes the response in every path.
func refreshViaACPProbe(w http.ResponseWriter, r *http.Request, agent *model.Agent) {
	// The probe's session/new needs a real cwd, and the agent's own answers
	// (models available in this project, slash commands from project skills) can
	// depend on it. Same source every other agent-scoped endpoint uses.
	projectPath := middleware.GetProjectFromCookie(r)
	if projectPath == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "NoProjectSelected")
		return
	}

	// The probe spawns an agent process and waits for its command push, which is
	// far longer than the 10s default client budget. The request context is the
	// right cancellation source (closing the drawer aborts the probe and its
	// process). This is the MANUAL budget — the user asked for it and is watching
	// a spinner, so it may legitimately outlast the automatic one.
	ctx, cancel := context.WithTimeout(r.Context(), acpManualProbeTimeout)
	defer cancel()

	start := time.Now()
	res, err := ai.RunACPStateProbe(ctx, agent, projectPath)
	if err != nil {
		slog.Warn("acp state probe failed", "agent", agent.ID, "backend", agent.Backend, "error", err, "elapsed", time.Since(start))
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "ModelDiscoveryFailed", map[string]any{"detail": err.Error()})
		return
	}

	// The probe already wrote the ACP lists (models/modes/efforts/commands) into
	// the capability registry, which persists them on its own. The agent row is
	// deliberately left alone: `agents.models` is the last list the agent
	// reported, and resolution happens per read, exactly like GET /api/agents.
	//
	// Record "we asked and it answered" here too. This runs the SAME probe as
	// the automatic one, so leaving it unmarked made a manual refresh advance
	// nothing: the next new session probed AGAIN and flashed the mask for an
	// agent the user had just refreshed by hand.
	// Record "we asked and it answered" against the right row: an agent probe
	// marks that agent's harness, a HARNESS probe (no agent on it yet — the
	// synthetic target built from the harness row) marks the harness itself.
	if model.GetAgent(agent.ID) != nil {
		markACPInitialized(agent.ID)
	} else if h := model.GetHarness(agent.ID); h != nil {
		markHarnessACPInitialized(h.ID)
	}

	current := model.GetAgent(agent.ID)
	if current == nil {
		// A harness probe: there is no agent row to read the "discovered" list
		// from, so take the harness's own snapshot (and keep the probe's answer
		// usable instead of 404-ing after having spawned a process).
		h := model.GetHarness(agent.ID)
		if h == nil {
			writeLocalizedErrorf(w, r, http.StatusNotFound, "AgentNotFound")
			return
		}
		writeHarnessProbeResult(w, h, res, start)
		return
	}
	discovered := current.Models

	// Resolve the same way GET /api/agents does: the known list supplies order
	// and names, the agent's own report is authoritative for membership. When
	// the agent reported nothing the answer is EMPTY — the client writes
	// `models` straight onto an acp-stdio agent, so a fallback would present
	// models the agent cannot run.
	var resolved []model.AgentModel
	if len(res.Models) > 0 {
		resolved = model.ResolveModels(discovered, res.Models, res.CurrentModelID)
	}
	if resolved == nil {
		resolved = []model.AgentModel{}
	}
	// Same rule as GET /api/agents: the provider's curated models ARE the list,
	// not something the agent's own report may erase. A manual refresh used to
	// drop them, so the binding's models vanished from the picker until the next
	// full page load (issue #651).
	resolved = current.ApplyProviderModels(resolved)

	// Mode/thinking/command lists ride along so the client does not need a second
	// round trip. Built from the probe's result rather than read back from the
	// registry: the result is what the agent just said, and the registry may also
	// hold merged values (pre-scanned plugin commands) that the probe did not
	// produce.
	state := map[string]any{jsonCommands: res.Commands}
	// The capability bits are agent-level and may have been settled by the
	// probe this refresh just ran (or by a turn since the page loaded). Without
	// them the refresh button updated models/modes only, and the capabilities
	// view kept showing the stale snapshot until a full page reload.
	caps := &acpState{}
	fillRuntimeCapabilities(caps, ai.GetAgentCapabilityRegistry(), agent.ID)
	state["forkSession"] = caps.ForkSession
	state["forkSessionProbed"] = caps.ForkSessionProbed
	state["deleteSession"] = caps.DeleteSession
	state["deleteSessionProbed"] = caps.DeleteSessionProbed
	state["mcpHTTP"] = caps.McpHTTP
	state["mcpSSE"] = caps.McpSSE
	if len(res.Modes) > 0 {
		state["modeState"] = map[string]any{
			"currentModeId":  res.CurrentModeID,
			"availableModes": res.Modes,
		}
	}
	if len(res.Efforts) > 0 {
		state["thinkingEffortState"] = map[string]any{
			"currentId":       res.CurrentEffortID,
			"availableLevels": res.Efforts,
		}
	}

	slog.Info("acp state probe refresh done",
		"agent", agent.ID,
		"models", len(resolved),
		jsonCommands, len(res.Commands),
		"session_deleted", res.SessionDeleted,
		"elapsed", time.Since(start))

	writeJSON(w, http.StatusOK, map[string]any{
		"models":   model.WithPrices(resolved),
		"acpState": state,
	})
}

// markHarnessACPInitialized records "we asked this harness and it answered" on
// the harness row itself (and in memory), for a harness probe that has no agent
// on it yet — markACPInitialized goes through the agent's harness_id, which
// does not exist in that case.
func markHarnessACPInitialized(harnessID string) {
	if harnessID == "" {
		return
	}
	if updated := model.UpdateHarness(harnessID, func(h *model.Harness) {
		h.ACPInitialized = true
	}); updated != nil {
		if err := agentstore.SaveHarnessRow(updated); err != nil {
			slog.Warn("failed to record harness acp_initialized", "harness", harnessID, "error", err)
		}
	}
}

// writeHarnessProbeResult answers a HARNESS ACP probe (no agent on that harness
// yet): the resolved list comes from the harness's own snapshot and the
// capability bits from the registry entry keyed by the harness id.
func writeHarnessProbeResult(w http.ResponseWriter, h *model.Harness, res *ai.ACPStateProbeResult, start time.Time) {
	var resolved []model.AgentModel
	if len(res.Models) > 0 {
		resolved = model.ResolveModels(h.Models, res.Models, res.CurrentModelID)
	}
	if resolved == nil {
		resolved = []model.AgentModel{}
	}

	state := map[string]any{jsonCommands: res.Commands}
	caps := &acpState{}
	fillRuntimeCapabilities(caps, ai.GetAgentCapabilityRegistry(), h.ID)
	state["forkSession"] = caps.ForkSession
	state["forkSessionProbed"] = caps.ForkSessionProbed
	state["deleteSession"] = caps.DeleteSession
	state["deleteSessionProbed"] = caps.DeleteSessionProbed
	state["mcpHTTP"] = caps.McpHTTP
	state["mcpSSE"] = caps.McpSSE
	if len(res.Modes) > 0 {
		state["modeState"] = map[string]any{
			"currentModeId":  res.CurrentModeID,
			"availableModes": res.Modes,
		}
	}
	if len(res.Efforts) > 0 {
		state["thinkingEffortState"] = map[string]any{
			"currentId":       res.CurrentEffortID,
			"availableLevels": res.Efforts,
		}
	}

	slog.Info("acp state probe refresh done",
		"harness", h.ID,
		"models", len(resolved),
		jsonCommands, len(res.Commands),
		"session_deleted", res.SessionDeleted,
		"elapsed", time.Since(start))

	writeJSON(w, http.StatusOK, map[string]any{
		"models":   model.WithPrices(resolved),
		"acpState": state,
	})
}

// acpProbeTimeout bounds ONE automatic probe, i.e. the one the user did not ask
// for.
//
// 180s: an ACP adapter may be an `npx -y …@latest` download on its first run
// (claude, codex, pi, zcode). A clean-cache install of the claude adapter
// measured ~113s for 115 packages (~477 MB), so the old 30s budget killed the
// probe before the adapter existed — and the next session repeated the same
// cold start and killed it again, so it never got a chance to warm up. 180s
// leaves room for session/new and the command settle window on top of the
// download.
//
// The mask stays up while this runs, so this is a real user wait. The copy and
// the spinner make that explicit; a shorter budget is worse than waiting,
// because it guarantees the cold start never completes.
//
// There is deliberately NO per-RPC timeout on session/new, so this is the only
// deadline on the handshake — a backend that accepts the connection and then
// goes quiet is cut off here and nowhere else. (The 10s bound on the closing
// session/delete probe is the one exception, and it fires only afterwards, so a
// timed-out automatic probe can occupy its in-flight slot slightly longer than
// this constant.)
const acpProbeTimeout = 180 * time.Second

// acpManualProbeTimeout bounds the probe behind the manual "refresh models"
// button.
//
// Longer than the automatic one on purpose: the user asked for this and is
// watching a spinner, so the cost of waiting is theirs to choose — while the cost
// of giving up early is a refresh that WOULD have succeeded. A cold `npx`
// install alone measured ~113s here, and session/new still starts MCP servers
// plus CodeBuddy's plugin load on top of that.
const acpManualProbeTimeout = 240 * time.Second

// resolveRefreshedModels turns a freshly discovered CLI list into the list the
// refresh endpoint should report.
//
// The discovered list is the CLI skeleton; a concrete ACP list stays
// authoritative for membership. Agents without ACP have no runtime to contradict
// the CLI list, so they are reported as discovered.
//
// When the agent runs over ACP but has not reported its models yet, the result
// is EMPTY: reporting the CLI skeleton would let the client render it in the ACP
// view (applyRefreshedModelList writes `models` straight onto the agent for
// acp-stdio), i.e. one manual refresh would undo the gate GET /api/agents
// applies.
func resolveRefreshedModels(agent *model.Agent, discovered []model.AgentModel) []model.AgentModel {
	// "Confirmed" means the RUNTIME reported a list. Always read it from the
	// registry: a caller may hand in an agent row it has just overwritten with
	// the discovered list, and inferring confirmation from the row would then
	// accept every discovered model as runtime-supported.
	ml := modelListStateForAgent(agent.ID)
	if agent.SupportsACP() && ml == nil {
		// The discovered list must not be presented as runnable over ACP, but a
		// bound provider's models are configured, not guessed — they stay
		// (issue #651).
		return agent.ApplyProviderModels(nil)
	}
	// A bound provider's models are the selectable set on this path too, for the
	// same reason as GET /api/agents (issue #651): the client writes the
	// response straight onto the agent, so omitting them here would drop the
	// binding's models on every manual refresh.
	if ml == nil {
		return agent.ApplyProviderModels(discovered)
	}
	if r := model.ResolveModels(discovered, ml.Models, ml.CurrentModelID); len(r) > 0 {
		return agent.ApplyProviderModels(r)
	}
	return agent.ApplyProviderModels(discovered)
}

// modelListStateForAgent returns the cached ACP model state for an agent, or nil
// when the agent has no ACP-reported models yet. Mirrors the state lookup in
// serveAgentsGet so both endpoints resolve over the same inputs.
func modelListStateForAgent(agentID string) *ai.ModelListState {
	reg := ai.GetAgentCapabilityRegistry()
	if capability := reg.Get(agentID); capability == nil || !capability.HasData() {
		return nil
	}
	currentModelID := ai.GetACPConnManager().GetCurrentModelIDByAgentID(agentID)
	return reg.GetModelListState(agentID, currentModelID)
}

// ServeACPSessions handles GET /api/agents/{id}/acp-sessions — lists ACP sessions
// for an agent that supports LoadSession + ListSessions.
func ServeACPSessions(w http.ResponseWriter, r *http.Request) {
	agentID, agent, ok := acpSessionsAgentCheck(w, r)
	if !ok {
		return
	}

	reg := ai.GetAgentCapabilityRegistry()
	mgr := ai.GetACPConnManager()
	conn := mgr.GetConnByAgentID(agentID)
	if conn == nil {
		conn = mgr.GetOrCreateConnNoSession(r.Context(), agent)
	}

	spec := model.FindSpecByBackend(agent.Backend)
	loadSession := spec != nil && spec.ACPLoadSession
	listSessions := reg.GetListSessions(agentID)
	diskListSessions := ai.HasListSessionsFromDisk(agent.Backend)

	if !acpSessionsCapCheck(w, r, loadSession, listSessions, diskListSessions) {
		return
	}

	cursor := r.URL.Query().Get("cursor")
	sessions, nextCursor, ok := fetchACPSessions(w, r, agent, agentID, conn, listSessions, cursor)
	if !ok {
		return
	}

	sessions = filterAndRetitleACPSessions(sessions, agent, r)

	writeJSON(w, http.StatusOK, map[string]any{
		"sessions":   sessions,
		"nextCursor": nextCursor,
	})
}

// acpSessionsAgentCheck validates the agent ID from the URL and returns the
// agent. If validation fails it writes an error response and returns ok=false.
func acpSessionsAgentCheck(w http.ResponseWriter, r *http.Request) (string, *model.Agent, bool) {
	path := strings.TrimPrefix(r.URL.Path, "/api/agents/")
	agentID := strings.TrimSuffix(path, "/acp-sessions")

	if !isValidAgentID(agentID) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return "", nil, false
	}

	configMutex.RLock()
	agent := model.GetAgent(agentID)
	configMutex.RUnlock()

	if agent == nil {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "AgentNotFound")
		return "", nil, false
	}

	if !agent.SupportsACP() {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return "", nil, false
	}

	return agentID, agent, true
}

// acpSessionsCapCheck verifies that at least one session enumeration path is
// available. Returns true if the request should proceed; false if an error
// response was written.
func acpSessionsCapCheck(w http.ResponseWriter, r *http.Request, loadSession, listSessions, diskListSessions bool) bool {
	if !loadSession && !listSessions && !diskListSessions {
		writeLocalizedErrorf(w, r, http.StatusNotImplemented, "NotImplemented")
		return false
	}
	if !listSessions && !diskListSessions {
		writeLocalizedErrorf(w, r, http.StatusNotImplemented, "NotImplemented")
		return false
	}
	return true
}

// fetchACPSessions retrieves sessions via the ACP session/list RPC or the
// on-disk scanner fallback. Returns (sessions, nextCursor, ok); if ok is
// false an error response was written.
func fetchACPSessions(w http.ResponseWriter, r *http.Request, agent *model.Agent, agentID string, conn *ai.ACPConn, listSessions bool, cursor string) ([]acp.SessionInfo, *string, bool) {
	if listSessions {
		if conn != nil {
			sessions, nextCursor, ok := listViaACP(conn, r, agent, agentID, cursor)
			if ok {
				return sessions, nextCursor, true
			}
		}
		if fail := acpListFallbackRefusal(w, r, agentID, conn, agent.Backend, cursor); fail {
			return nil, nil, false
		}
	}
	cwd := middleware.GetProjectFromCookie(r)
	sessions, err := ai.ListSessionsFromDisk(agent, cwd)
	if err != nil {
		slog.Error("handler: on-disk ListSessions failed", "agent", agentID, "error", err)
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return nil, nil, false
	}
	return sessions, nil, true
}

// listViaACP asks the agent process for its sessions and, on the FIRST page,
// merges in what is on disk (some backends list only what they have written
// themselves). ok=false means the caller should fall back to disk.
func listViaACP(conn *ai.ACPConn, r *http.Request, agent *model.Agent, agentID, cursor string) ([]acp.SessionInfo, *string, bool) {
	var cursorPtr *string
	if cursor != "" {
		cursorPtr = &cursor
	}
	sessions, nextCursor, err := conn.ListSessions(r.Context(), cursorPtr)
	if err != nil {
		slog.Warn("handler: ACP ListSessions failed; trying on-disk fallback",
			"agent", agentID, "error", err)
		return nil, nil, false
	}
	if cursor == "" && ai.HasListSessionsFromDisk(agent.Backend) {
		cwd := middleware.GetProjectFromCookie(r)
		diskSessions, diskErr := ai.ListSessionsFromDisk(agent, cwd)
		if diskErr != nil {
			slog.Warn("handler: on-disk ListSessions augmentation failed",
				"agent", agentID, "error", diskErr)
		} else {
			sessions = mergeACPSessions(sessions, diskSessions)
		}
	}
	return sessions, nextCursor, true
}

// acpListFallbackRefusal answers the request when the ACP list failed AND disk
// cannot stand in for it, so there is nothing left to try. Returns true when it
// wrote a response.
func acpListFallbackRefusal(w http.ResponseWriter, r *http.Request, agentID string, conn *ai.ACPConn, backend, cursor string) bool {
	if ai.HasListSessionsFromDisk(backend) && cursor == "" {
		return false // disk can still answer
	}
	if conn != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return true
	}
	// The agent process never came up and there is no on-disk list to fall back
	// to, so this error is the user's only feedback. Say why the spawn failed
	// when the manager recorded it: the usual causes (runtime missing, CLI too
	// old, broken install) are actionable, and a bare 503 sends the user to
	// the logs.
	if spawnErr := ai.GetACPConnManager().ConsumeLastSpawnError(agentID); spawnErr != nil {
		writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "ServiceUnavailable",
			map[string]any{"reason": spawnErr.Error()})
	} else {
		writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "ServiceUnavailable")
	}
	return true
}

func mergeACPSessions(primary, fallback []acp.SessionInfo) []acp.SessionInfo {
	seen := make(map[string]struct{}, len(primary)+len(fallback))
	merged := make([]acp.SessionInfo, 0, len(primary)+len(fallback))
	for _, group := range [][]acp.SessionInfo{primary, fallback} {
		for _, session := range group {
			id := string(session.SessionId)
			// Sessions without a real id are not dedupable; keep them all so
			// distinct entries with missing ids are never collapsed together
			// (consistent with filterAndRetitleACPSessions).
			if id == "" {
				merged = append(merged, session)
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			merged = append(merged, session)
		}
	}
	sort.SliceStable(merged, func(i, j int) bool {
		return acpSessionUpdatedAt(merged[i]).After(acpSessionUpdatedAt(merged[j]))
	})
	return merged
}

func acpSessionUpdatedAt(session acp.SessionInfo) time.Time {
	if session.UpdatedAt == nil {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339Nano, *session.UpdatedAt)
	if err != nil {
		return time.Time{}
	}
	return parsed
}

// filterAndRetitleACPSessions removes sessions already loaded into ClawBench
// and re-derives display titles from transcript data when available.
func filterAndRetitleACPSessions(sessions []acp.SessionInfo, agent *model.Agent, r *http.Request) []acp.SessionInfo {
	if len(sessions) > 0 {
		// Dedup by sessionId first. Agents may report the same session more
		// than once within a single response (e.g. OpenCode's updatedAt-based
		// cursor collides on equal timestamps, or the list changed between
		// page fetches). Without this, duplicates leak through to the resume
		// drawer and accumulate across infinite-scroll pages. Order of first
		// occurrence is preserved.
		seen := make(map[acp.SessionId]struct{}, len(sessions))
		deduped := make([]acp.SessionInfo, 0, len(sessions))
		for _, s := range sessions {
			// Sessions without a real id are not dedupable; keep them all so
			// distinct entries with missing ids are never collapsed together.
			if s.SessionId == "" {
				deduped = append(deduped, s)
				continue
			}
			if _, ok := seen[s.SessionId]; ok {
				continue
			}
			seen[s.SessionId] = struct{}{}
			deduped = append(deduped, s)
		}
		sessions = deduped

		acpSessionIDs := make([]string, len(sessions))
		for i, s := range sessions {
			acpSessionIDs[i] = string(s.SessionId)
		}
		existingACP := findExistingACPSessions(acpSessionIDs)
		filtered := make([]acp.SessionInfo, 0, len(sessions))
		for _, s := range sessions {
			if !existingACP[string(s.SessionId)] {
				filtered = append(filtered, s)
			}
		}
		sessions = filtered
	}

	// Display-only title cleanup: agents title sessions after the last user
	// message, which for ClawBench-origin sessions begins with the injected
	// [System Instructions: ...] block (or a continuation summary). The
	// agent truncates the reported title inside that block, so the user's
	// actual text is not present in the title at all — recovery must
	// re-read the session transcript on disk (read-only; the transcript
	// itself is never modified) and re-derive the title from the first
	// user-typed message.
	//
	// Backend support: title detection (isMachineGeneratedTitle) and this
	// display-layer hook are backend-agnostic, but transcript recovery
	// needs a per-backend resolver (sessionTranscriptResolver). Backends
	// with a registered resolver get transcript-based re-titling;
	// unregistered backends keep the agent-reported title as-is.
	// deriveSessionTitleForAgent uses the SAME resolver registry, so the
	// two lists (external + acp-load) stay consistent automatically.
	//
	// 后端支持：标题检测（isMachineGeneratedTitle）与本展示层钩子与后端无关，但
	// 转录恢复需要逐后端的解析器（sessionTranscriptResolver）。已注册解析器的
	// 后端获取基于转录的重新命名；未注册后端保留 agent 上报标题不变。
	// deriveSessionTitleForAgent 使用同一套解析器注册表，两个列表（外部+acp-load）
	// 自动保持一致。
	cwd := middleware.GetProjectFromCookie(r)
	if r := transcriptResolverFor(agent.Backend); r != nil {
		for i := range sessions {
			if sessions[i].Title == nil {
				continue
			}
			display := acpDisplayTitle(cwd, string(sessions[i].SessionId), *sessions[i].Title, r)
			sessions[i].Title = &display
		}
	}

	return sessions
}

// findExistingACPSessions returns a set of ACP session IDs that already
// exist in ClawBench's session manager (active or archived). These are the
// ACP sessions the user has already loaded/used, so they are filtered out of
// the @resume drawer's "native" list.
//
// A session can be matched to an ACP session id in two ways:
//   - source_session_id = "acp:{acpSessionId}" — set when a session is created
//     via ACP load/resume.
//   - external_session_id = "{acpSessionId}" — the raw session id reported by
//     the backend (e.g. opencode's "ses_..."), captured on every run.
//
// Matching both covers sessions created through either path.
// acpDisplayTitle returns a human-readable display title for an ACP session
// in the external session list ("外部会话"). The agent reports a per-session
// title via the session/list RPC, but for claude that reported title is an
// inconsistent user message (often the LAST or a middle one, not the first),
// so it is NOT trusted as the "first question". The transcript on disk is the
// only reliable source of the first user question. The transcript is only
// ever read.
//
// Tier order (claude), highest first:
//  1. the CLI's persisted session title ("custom-title" transcript record —
//     the auto-generated topic title);
//  2. the transcript's first real user question (machine headers stripped);
//  3. fall back to the agent-reported title (only when the transcript is
//     unreadable or yields no question).
//
// acp-load (会话搜索) reuses this SAME function (with agentTitle=""), so a
// session keeps one title while cycled between the two lists.
//
// 为"外部会话"列表中的 ACP 会话返回可读标题。agent 经 session/list RPC 上报每
// 会话标题，但 claude 上报的是不一致的某条用户消息（常为末问或中间某条，非首问），
// 故不可作为"首问"信任。磁盘转录是首问的唯一可靠来源。转录只读不改。
// 层级（claude，从高到低）：1) CLI 持久化的会话标题（custom-title 记录，自动主题名）；
// 2) 转录首问（剥离机器前缀后）；3) 回退到 agent 上报标题（仅当转录不可读或无首问时）。
// acp-load（会话搜索）复用本函数（传 agentTitle=""），使会话在两列表间循环时标题一致。
func acpDisplayTitle(cwd, sessionID, agentTitle string, r sessionTranscriptResolver) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return agentTitle
	}
	return acpDisplayTitleFromHome(home, cwd, sessionID, agentTitle, r)
}

// acpDisplayTitleFromHome decides the display title for ONE session in the
// external session list ("外部会话"). It runs per session on every list
// request. Walkthrough:
//
// INPUT  cwd        the project dir from the cookie, e.g. /Users/luo/Desktop/palminput
//
//	sessionID  the CLI session id, e.g. fec08cbd-9b04-...
//	agentTitle what the CLI reported via session/list, e.g. "给出完整ID"
//	           (claude reports SOME user message — often the last or a
//	           middle one — NOT reliably the first question)
//
// STEP 1  locate the transcript file on disk:
//
//	  ~/.claude/projects/-Users-luo-Desktop-palminput/<sessionID>.jsonl
//	(slashes in cwd become '-'; if missing, search all project dirs by
//	 sessionID — the session may have been created under another cwd)
//	no file found → path = "", skip to STEP 4.
//
// STEP 2  scan the file for the newest "custom-title" line:
//
//	  {"type":"custom-title","customTitle":"palminput-demo-pcb-design"}
//	found → return it (capped at 50 runes). DONE.
//	(newer claude-code auto-writes this topic title; it is the CLI's
//	 own authoritative name for the session)
//
// STEP 3  scan the file top-down for the first REAL user question:
//   - skip assistant lines
//   - user line → extract its text (content is either a plain string
//     or a list of text blocks; transcriptContentText handles both)
//   - text starting with a machine prefix (see
//     machineGeneratedUserPrefixes) → strip the prefix and keep going;
//     e.g. "[System Instructions: rules]\n\n如何配置自动备份"
//     → "如何配置自动备份"
//     a turn that is 100% machine text (e.g. a compaction header
//     "This session is being continued from a previous ...") → skip
//     to the next user line
//     found → return it (capped at 50 runes). DONE.
//
// STEP 4  nothing readable on disk — last resort, the agent-reported title:
//
//	human text → return it; machine text → return "" (better no
//	title than "[System Instructions:..." noise).
//
// acp-load (会话搜索) calls this SAME function with agentTitle="" so both
// lists share one code path and a session keeps one title while cycled.
//
// acpDisplayTitleFromHome 决定"外部会话"列表中单个会话显示什么标题,每次拉取
// 列表时对每个会话执行一次。操作步骤:
//
// 输入    cwd        cookie 里的项目目录,如 /Users/luo/Desktop/palminput
//
//	sessionID  CLI 会话 ID,如 fec08cbd-9b04-...
//	agentTitle CLI 经 session/list 上报的标题,如 "给出完整ID"
//	           (claude 上报的是"某条"用户消息——常是末问或中间某条,
//	            不保证是首问,所以不能直接信)
//
// 第 1 步  定位磁盘上的转录文件:
//
//	  ~/.claude/projects/-Users-luo-Desktop-palminput/<sessionID>.jsonl
//	(cwd 的斜杠转横杠;找不到再按 sessionID 在所有项目目录里全局搜,
//	 会话可能是在别的目录下创建的)
//	仍无 → path="",直接跳到第 4 步。
//
// 第 2 步  扫描文件里最新的 "custom-title" 行:
//
//	  {"type":"custom-title","customTitle":"palminput-demo-pcb-design"}
//	有 → 返回它(截到 50 字),结束。
//	(新版 claude-code 自动写入的会话主题名,是 CLI 自己的权威命名)
//
// 第 3 步  从文件顶部向下找第一条"真问题":
//   - 跳过 assistant 行
//   - user 行取出文本(content 可能是纯字符串或文本块列表,
//     由 transcriptContentText 统一处理)
//   - 文本以机器前缀开头(见 machineGeneratedUserPrefixes)→ 剥掉前缀
//     继续用剩余部分;例:
//     "[System Instructions: 规则]\n\n如何配置自动备份"
//     → "如何配置自动备份"
//     整轮都是机器文本(如压缩头 "This session is being continued
//     from a previous ...")→ 跳过,看下一条 user 行
//     找到 → 返回它(截到 50 字),结束。
//
// 第 4 步  磁盘上读不到任何可用信息——最后兜底用 CLI 上报标题:
//
//	是人话 → 返回;是机器文本 → 返回空(宁缺勿错,绝不显示噪声)。
//
// acp-load(会话搜索)以 agentTitle="" 调用本函数,两列表共用一条代码路径,
// 会话在两列表间循环时标题保持不变。
func acpDisplayTitleFromHome(home, cwd, sessionID, agentTitle string, r sessionTranscriptResolver) string {
	path := r.TranscriptPath(home, cwd, sessionID)
	// Tier 1: the CLI's own persisted session title ("custom-title" records —
	// auto-generated topic title or manual rename) outranks every derived
	// candidate.
	// Tier 2: the transcript's first real user question (machine headers
	// stripped). The agent-reported title is deliberately NOT used here:
	// claude reports an inconsistent user message (often the last or a middle
	// one), not a reliable first question.
	// Both tiers are extracted in a single file scan (scanTranscriptForTitles).
	//
	// 第 1 层：CLI 自持久化的会话标题（custom-title 记录，自动主题名或手动改名），
	// 优先于一切派生候选。
	// 第 2 层：转录首问（剥离机器前缀后）。此处刻意不用 agent 上报标题：claude
	// 上报的是不一致的某条用户消息（常为末问或中间某条），并非可靠的首问。
	// 两层在单次文件扫描中提取（scanTranscriptForTitles）。
	if path != "" {
		custom, first := r.TitleCandidates(path)
		if custom != "" {
			return capTitle(custom)
		}
		if first != "" {
			return capTitle(first)
		}
	}
	// Tier 3: fall back to the agent-reported title only when the transcript
	// is unreadable or yields no question — but never display machine noise
	// (isMachineGeneratedTitleFor); return empty so the caller falls back further
	// (acp-load: to the replay; external list: empty field).
	// 第 3 层：仅当转录不可读或无首问时回退到 agent 上报标题，但绝不显示机器文本
	// （isMachineGeneratedTitleFor）；返回空，让调用方继续回退（acp-load：到重放；
	// 外部列表：空字段）。
	if agentTitle != "" && !isMachineGeneratedTitleFor(agentTitle, r) {
		return agentTitle
	}
	return ""
}

// capTitle truncates a title candidate to maxReplayTitleRunes.
// 将标题候选截断到 maxReplayTitleRunes（50 字符），超出部分以 "..." 结尾。
func capTitle(t string) string {
	if runes := []rune(t); len(runes) > maxReplayTitleRunes {
		return string(runes[:maxReplayTitleRunes]) + "..."
	}
	return t
}

// deriveSessionTitleForAgent picks the title for an acp-load (import) session,
// i.e. what gets written into chat_sessions.title when the user imports a
// session from the external list into "会话搜索". Operationally it just
// re-runs the external list's derivation on the same transcript:
//
//	user clicks "下载/导入"
//	  → acp-load replays the session via ACP (replay = CLI's CURRENT context)
//	  → replay finishes → this function decides the title:
//
//	      claude backend?
//	        YES → call acpDisplayTitleFromHome(home, projectPath, sid, "")
//	              (the EXACT function the external list uses; agentTitle=""
//	              because acp-load has no session/list RPC to ask the CLI)
//	              → STEP 1-3 of that function run on the transcript
//	                (custom-title → first real question)
//	              → non-empty → write it to DB. DONE.
//	        transcript unreadable / claude not the backend?
//	          → deriveSessionTitleFromReplay(replay): first human message of
//	            the replay, machine prefixes stripped, capped at 50 runes.
//
// Why the transcript instead of the replay: a session compacted N times has
// its original first question already summarized away in the CLI's context,
// so the replay starts with a compaction header and a LATER message — the
// title would drift and disagree with the external list (which reads the
// transcript from the top). Reading the same transcript in both paths keeps
// the two lists byte-identical while the session is cycled between them.
//
// Adding a backend: implement its transcript path resolution + first-question
// extraction (mirror acpTranscriptPath / scanTranscriptForTitles /
// transcriptContentText) as a sessionTranscriptResolver, register it in
// sessionTranscriptResolvers; acpDisplayTitleFromHome callers stay as-is.
//
// deriveSessionTitleForAgent 决定 acp-load(导入)会话的标题——即用户把外部会话
// "下载"进"会话搜索"时写进 chat_sessions.title 的值。操作上就是把外部列表的
// 派生函数在同一份转录上重跑一遍:
//
//	用户点"下载/导入"
//	  → acp-load 经 ACP 重放会话(重放 = CLI 当前上下文)
//	  → 重放完成 → 本函数决定标题:
//
//	      后端已注册 resolver?
//	        是 → 调 resolver.TranscriptPath/CustomTitle/FirstQuestion
//	            (与外部列表完全同一代码路径;agentTitle="" 是因为 acp-load 手头
//	             没有 session/list RPC 可向 CLI 要上报标题)
//	            → 非空 → 写入 DB,结束。
//	        resolver 为 nil / 转录读不到?
//	          → deriveSessionTitleFromReplay(重放):取重放里第一条人类消息,
//	            剥机器前缀,截 50 字。
//
// 为何用转录而非重放:压缩过 N 次的会话,其原始首问早被 CLI 摘要替换,重放以
// 压缩头开头、后面是较晚的消息——标题会漂移,与从顶部读转录的外部列表不一致。
// 两条路径读同一份转录,会话在两列表间循环时标题逐字节一致。
//
// 新增后端:实现 sessionTranscriptResolver 接口并在 sessionTranscriptResolvers
// 注册;acpDisplayTitleFromHome 的调用方无须改动。
func deriveSessionTitleForAgent(agent *model.Agent, projectPath, acpSessionID string, replay []replayMessage) string {
	var resolver sessionTranscriptResolver
	if agent != nil {
		resolver = transcriptResolverFor(agent.Backend)
		if resolver != nil {
			if home, err := os.UserHomeDir(); err == nil {
				path := resolver.TranscriptPath(home, projectPath, acpSessionID)
				if path != "" {
					custom, first := resolver.TitleCandidates(path)
					if custom != "" {
						return capTitle(custom)
					}
					if first != "" {
						return capTitle(first)
					}
				}
			}
		}
	}
	return deriveSessionTitleFromReplay(replay, resolver)
}

// isMachineGeneratedTitleFor reports whether an agent-reported session title
// was derived from a machine-generated user turn for the given backend, using
// the prefix list derived from stripRulesFor (universal + that backend's
// native rules). A nil resolver uses universal rules only. Agents truncate the
// reported title (~200 chars), so the check is truncation-tolerant: a title
// that is a prefix of a known marker also counts.
//
// 判断 agent 上报的会话标题是否来自机器生成的用户轮次（按给定后端的规则集）。
// 前缀列表由 stripRulesFor 推导（通用 + 该后端原生规则）。resolver 为 nil 时
// 只用通用规则。agent 会把标题截断（约 200 字符），故匹配容忍截断。
func isMachineGeneratedTitleFor(title string, r sessionTranscriptResolver) bool {
	if title == "" {
		return false
	}
	for _, marker := range machinePrefixesFor(r) {
		if strings.HasPrefix(title, marker) ||
			(len(title) < len(marker) && strings.HasPrefix(marker, title)) {
			return true
		}
	}
	return false
}

// isMachineGeneratedTitle is the backend-agnostic convenience wrapper that
// checks against both the universal (client-injected) prefix set and the
// claude-native prefix set. Prefer isMachineGeneratedTitleFor when the
// backend is known.
//
// 后端无关的便捷包装，检查通用（客户端注入）+ claude 原生前缀集。后端已知
// 时优先使用 isMachineGeneratedTitleFor。
func isMachineGeneratedTitle(title string) bool {
	// The claude rule set is universal + claude-native, which already
	// subsumes the nil (universal-only) set — one call suffices.
	// claude 规则集 = 通用 + claude 原生，已涵盖 nil（仅通用）规则集——单次调用足够。
	return isMachineGeneratedTitleFor(title, claudeTranscriptResolver{})
}

// acpTranscriptPath returns the expected CLI transcript path for a session,
// e.g. ~/.claude/projects/-Users-luo/<sessionId>.jsonl, or "" when the
// inputs are insufficient or unsafe. sessionID comes from the ACP agent's
// session/list response, so anything carrying path separators, traversal
// segments or glob metacharacters is rejected outright.
//
// 返回会话 CLI 转录的预期路径，如 ~/.claude/projects/-Users-luo/<sessionId>.jsonl；
// 输入不足或不安全时返回 ""。sessionID 来自 ACP agent 的 session/list 响应，
// 故凡携带路径分隔符、穿越段（..）或 glob 元字符的一律直接拒绝（防路径穿越）。
func acpTranscriptPath(home, cwd, sessionID string) string {
	if home == "" || cwd == "" || sessionID == "" {
		return ""
	}
	if strings.ContainsAny(sessionID, `/\`) || strings.Contains(sessionID, "..") ||
		strings.ContainsAny(sessionID, "*?[]") {
		return ""
	}
	munged := strings.ReplaceAll(cwd, "/", "-")
	// TODO: on Windows, cwd uses backslashes (e.g. C:\Users\luo\Desktop\foo)
	// which are not munged here. The Claude CLI itself replaces both / and \
	// with '-', so Windows users would get a mismatch. Add
	// strings.ReplaceAll(munged, `\`, "-") when Windows support is needed.
	return filepath.Join(home, ".claude", "projects", munged, sessionID+".jsonl")
}

func findExistingACPSessions(acpSessionIDs []string) map[string]bool {
	if len(acpSessionIDs) == 0 {
		return nil
	}
	// Build IN clause placeholders (each id appears twice: prefixed and raw).
	ph := ""
	vals := make([]any, 0, len(acpSessionIDs)*2)
	for _, sid := range acpSessionIDs {
		if ph != "" {
			ph += ","
		}
		ph += "?,?"
		vals = append(vals, "acp:"+sid, sid)
	}

	result := make(map[string]bool)

	// Four placeholders per id total (2 per IN clause). Build the arg slice
	// with explicit capacity to avoid overlapping-append aliasing.
	args := make([]any, 0, len(vals)*2)
	args = append(args, vals...)
	args = append(args, vals...)

	rows, err := store.ReadDB().Query( // background DB query, no request context available in this helper
		"SELECT source_session_id, external_session_id FROM chat_sessions WHERE source_session_id IN ("+ph+") OR external_session_id IN ("+ph+")",
		args...,
	)
	if err != nil {
		slog.Warn("handler: failed to query existing ACP sessions for filtering", "error", err)
		return result
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var sourceID, extID sql.NullString
		if err := rows.Scan(&sourceID, &extID); err == nil {
			// Mark each returned ACP id as existing if its "acp:"-prefixed
			// source id or its raw external id matches.
			for _, sid := range acpSessionIDs {
				if sourceID.Valid && sourceID.String == "acp:"+sid {
					result[sid] = true
				}
				if extID.Valid && extID.String == sid {
					result[sid] = true
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		slog.Warn("handler: error iterating ACP session rows", "error", err)
	}
	return result
}

// ServeBackends returns the list of AI backends supported by ClawBench.
// Used by the welcome overlay to show users what CLI agents can be auto-detected.
func ServeBackends(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}

	type backendInfo struct {
		ID                   string   `json:"id"`
		Name                 string   `json:"name"`
		Specialty            string   `json:"specialty"`
		DefaultCmd           string   `json:"default_cmd"`
		ThinkingEffortLevels []string `json:"thinking_effort_levels,omitempty"`
		InstallCmd           string   `json:"install_cmd,omitempty"`
		// ProviderDeployments are the editions this backend's own service
		// offers, for the account form. Absent when the backend has no edition
		// concept, which is every backend except CodeBuddy.
		ProviderDeployments []model.ProviderDeploymentOption `json:"provider_deployments,omitempty"`
		// OfficialToken says the backend accepts a vendor-issued token as a
		// model source. The provider page builds its "add official token"
		// backend list from this, so a new backend needs no client change.
		OfficialToken bool `json:"official_token,omitempty"`
		// OfficialTokenProtocol is the wire protocol such a token speaks:
		// "private" when the backend has its own credential variable, else the
		// backend's native protocol. The client cannot derive it — it is the
		// same rule the model-source sheet gets per agent.
		OfficialTokenProtocol string `json:"official_token_protocol,omitempty"`
	}

	backends := make([]backendInfo, 0, len(model.GetBackendRegistry()))
	for _, spec := range model.GetBackendRegistry() {
		if spec.NoCLI {
			continue // skip non-CLI backends (e.g. mock)
		}
		backends = append(backends, backendInfo{
			ID:                    spec.ID,
			Name:                  spec.Name,
			Specialty:             spec.Specialty,
			DefaultCmd:            spec.DefaultCmd,
			ThinkingEffortLevels:  spec.ThinkingEffortLevels,
			InstallCmd:            platform.WithManagedNpmPrefix(spec.InstallCmd),
			ProviderDeployments:   model.ProviderDeployments(spec.Backend),
			OfficialToken:         spec.OfficialToken,
			OfficialTokenProtocol: model.BackendOfficialTokenProtocol(spec.Backend),
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"backends": backends,
	})
}

// providerBoundAfterPatch reports whether the agent will be bound to a model
// provider once this patch is applied, i.e. whether its model list is advisory.
//
// It exists because the model-name check and the provider binding are separate
// blocks in the same request: a save that binds a provider AND picks a model
// would otherwise be validated against the catalog of the provider it is
// leaving (or against no provider at all). Every turn resolves the model
// through DefaultModelID(), which already treats a bound provider's list as
// advisory — so validation has to use the same end state or it rejects names
// the runtime accepts.
//
// Only the two cheap cases are decided here; an unknown or unparsable id falls
// back to the stored binding, and an empty provider_id means "no provider"
// because that is exactly how the binding block reads it (null clears).
func providerBoundAfterPatch(stored *model.Agent, patch map[string]any) bool {
	if _, exists := patch["provider_id"]; !exists {
		return stored.ProviderID != nil
	}
	num, ok := patch["provider_id"].(float64)
	return ok && num > 0
}

// decodeMCPChecklist parses the MCP checklist payload of PATCH /api/agents.
//
// 形状：{"picked":["a"],"unpicked":["b"]}。两个字段都是字符串数组，缺省等于空。
// 三种模式（mode / names / builtinDisabled）已删除，旧形状直接 400，不再静默换算。
func decodeMCPChecklist(raw map[string]any) (model.MCPServerPolicy, error) {
	for key := range raw {
		if key != "picked" && key != "unpicked" {
			return model.MCPServerPolicy{}, fmt.Errorf("unknown field %q", key)
		}
	}
	policy := model.MCPServerPolicy{}
	var err error
	if policy.Picked, err = stringListField(raw["picked"]); err != nil {
		return model.MCPServerPolicy{}, err
	}
	if policy.Unpicked, err = stringListField(raw["unpicked"]); err != nil {
		return model.MCPServerPolicy{}, err
	}
	return policy.Normalized(), nil
}

// stringListField reads a JSON array of strings, rejecting any other shape.
func stringListField(v any) ([]string, error) {
	if v == nil {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("expected an array of strings")
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("expected an array of strings")
		}
		out = append(out, s)
	}
	return out, nil
}

// decodeKBChecklist parses the knowledge-base checklist payload of PATCH
// /api/agents.
//
// 形状：{"picked":[1,2],"unpicked":[3]}。两个字段都是整数数组，缺省等于空。
// 与 MCP 的清单同构，区别只在条目是知识库编号而不是名字。
func decodeKBChecklist(raw map[string]any) (model.KBCollectionPolicy, error) {
	for key := range raw {
		if key != "picked" && key != "unpicked" {
			return model.KBCollectionPolicy{}, fmt.Errorf("unknown field %q", key)
		}
	}
	policy := model.KBCollectionPolicy{}
	var err error
	if policy.Picked, err = int64ListField(raw["picked"]); err != nil {
		return model.KBCollectionPolicy{}, err
	}
	if policy.Unpicked, err = int64ListField(raw["unpicked"]); err != nil {
		return model.KBCollectionPolicy{}, err
	}
	return policy.Normalized(), nil
}

// int64ListField reads a JSON array of integers, rejecting any other shape.
// JSON numbers arrive as float64, so a fractional value is refused rather than
// truncated: "1.5" is not a collection id and silently rounding it would point
// the binding at a different collection.
func int64ListField(v any) ([]int64, error) {
	if v == nil {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("expected an array of integers")
	}
	out := make([]int64, 0, len(list))
	for _, item := range list {
		n, ok := item.(float64)
		if !ok || n != math.Trunc(n) {
			return nil, fmt.Errorf("expected an array of integers")
		}
		out = append(out, int64(n))
	}
	return out, nil
}

// decodeStringArray reads a JSON array of strings. Anything else is rejected.
func decodeStringArray(v any) ([]string, bool) {
	raw, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s, ok := item.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}
