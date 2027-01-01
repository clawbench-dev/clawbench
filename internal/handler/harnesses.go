//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"clawbench/internal/agentstore"
	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/platform"
)

// Harness endpoints — /api/harnesses (docs/plans/2026-12-21-harness-split-design.md §4).
//
// A Harness is one runnable AI on this machine (vendor + ACP command + the
// capability snapshot its handshake answered). Agents point at one through
// agents.harness_id; scanning creates harnesses, not agents.
//
// These handlers deliberately stay thin: every state change goes through
// model.SaveHarness / the service helpers so the in-memory set and the row
// cannot drift.

// harnessJSON is one harness as GET /api/harnesses reports it.
type harnessJSON struct {
	ID     string `json:"id"`
	Vendor string `json:"vendor"`
	Name   string `json:"name"`
	// AcpCommand is the instance's own command; editable only for an instance
	// whose vendor has no spec (custom-acp).
	AcpCommand string `json:"acpCommand,omitempty"`
	// Detected is whether the last scan found the vendor's CLI on this machine.
	Detected bool `json:"detected"`
	// Models is the capability snapshot's model list.
	Models               []model.AgentModel `json:"models"`
	ModelsAutoDetected   bool               `json:"modelsAutoDetected"`
	ThinkingEffortLevels []string           `json:"thinkingEffortLevels"`
	ACPInitialized       bool               `json:"acpInitialized"`

	// Derived per request, not stored.
	AgentCount int `json:"agentCount"`
	// DefaultAgentID is the first agent running on this harness: the settings
	// page's "打开对话" target.
	DefaultAgentID string `json:"defaultAgentId,omitempty"`
	// InstallCmd / CanRefreshModels / model sources describe the VENDOR, read
	// from the backend registry so the client keeps no vendor table.
	InstallCmd       string                  `json:"installCmd,omitempty"`
	CanRefreshModels bool                    `json:"canRefreshModels"`
	ModelSources     model.AgentModelSources `json:"modelSources"`
	BackendHasSpec   bool                    `json:"backendHasSpec"`
	BuiltinBackend   bool                    `json:"builtinBackend"`
	LoginHint        string                  `json:"loginHint,omitempty"`
	LoginCmd         string                  `json:"loginCmd,omitempty"`
	SupportsQRLogin  bool                    `json:"supportsQrLogin,omitempty"`
	// ToolBudgets is the per-turn tool budget set for the built-in backend
	// (rounds / tool calls / sub-agents / concurrency / command timeout).
	ToolBudgets model.ToolBudgets `json:"toolBudgets"`
	// BasePrompt is the harness's override for the built-in agent's base
	// prompt; empty means the built-in default.
	BasePrompt string `json:"basePrompt"`
	// BasePromptDefault is the built-in default base prompt, sent so the
	// settings page can show it (placeholder) and the "restore default" button
	// makes sense. Only set on a builtin harness.
	BasePromptDefault string `json:"basePromptDefault,omitempty"`
}

// harnessesResponse is the GET /api/harnesses payload.
type harnessesResponse struct {
	Harnesses []harnessJSON `json:"harnesses"`
	// CreatedAgents is set by the rescan only: the default agents created for
	// harnesses this scan inserted. Empty on GET.
	CreatedAgents []createdAgentJSON `json:"createdAgents,omitempty"`
}

// createdAgentJSON is the minimal identity of a default agent the server
// created on the user's behalf, for the "a default agent was created" toast.
type createdAgentJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ServeHarnesses handles /api/harnesses: GET (list), POST (create),
// PATCH (edit), DELETE (remove).
func ServeHarnesses(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		serveHarnessesGet(w)
	case http.MethodPost:
		serveHarnessesCreate(w, r)
	case http.MethodPatch:
		serveHarnessesPatch(w, r)
	case http.MethodDelete:
		serveHarnessesDelete(w, r)
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// ServeHarnessSubRoutes handles /api/harnesses/*: rescan, refresh-models.
func ServeHarnessSubRoutes(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if strings.HasSuffix(path, "/rescan") {
		serveHarnessesRescan(w, r)
		return
	}
	if strings.HasSuffix(path, "/refresh-models") {
		serveHarnessRefreshModels(w, r)
		return
	}
	writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
}

func serveHarnessesGet(w http.ResponseWriter) {
	configMutex.RLock()
	defer configMutex.RUnlock()

	writeJSON(w, http.StatusOK, harnessesResponse{Harnesses: buildHarnessJSONs()})
}

// buildHarnessJSONs assembles the list payload from the in-memory harness set,
// filling in the per-request derived fields (agent counts, install command,
// vendor capabilities). The caller must hold configMutex (read is enough).
func buildHarnessJSONs() []harnessJSON {
	list := model.GetHarnessList()
	out := make([]harnessJSON, 0, len(list))
	for _, h := range list {
		out = append(out, harnessToJSON(h))
	}
	return out
}

// harnessToJSON renders one harness, including the vendor facts the client
// would otherwise have to look up in /api/backends itself.
func harnessToJSON(h *model.Harness) harnessJSON {
	spec := model.FindSpecByBackend(h.Vendor)
	agents := agentsOnHarness(h.ID)

	j := harnessJSON{
		ID:                   h.ID,
		Vendor:               h.Vendor,
		Name:                 h.Name,
		AcpCommand:           h.AcpCommand,
		Detected:             h.Detected,
		Models:               h.Models,
		ModelsAutoDetected:   h.ModelsAutoDetected,
		ThinkingEffortLevels: h.ThinkingEffortLevels,
		ACPInitialized:       h.ACPInitialized,
		AgentCount:           len(agents),
		CanRefreshModels:     model.HasModelSource(h.Vendor),
		ModelSources: model.AgentModelSources{
			Login:    model.BackendLoginHint(h.Vendor) != "" || model.BackendLoginCmd(h.Vendor) != "" || model.BackendSupportsQRLogin(h.Vendor),
			Custom:   model.BackendSupportsCustomProvider(h.Vendor),
			Official: spec != nil && spec.OfficialToken,
		},
		BackendHasSpec:  spec != nil,
		BuiltinBackend:  spec != nil && spec.Builtin,
		LoginHint:       model.BackendLoginHint(h.Vendor),
		LoginCmd:        model.BackendLoginCmd(h.Vendor),
		SupportsQRLogin: model.BackendSupportsQRLogin(h.Vendor),
		ToolBudgets:     h.ToolBudgets,
		BasePrompt:      h.BasePrompt,
	}
	if spec != nil && spec.Builtin {
		j.BasePromptDefault = model.BuildBuiltinPrompt()
	}
	if spec != nil {
		j.InstallCmd = platform.WithManagedNpmPrefix(spec.InstallCmd)
	}
	if len(agents) > 0 {
		// The first agent in the shared order is the natural "open chat"
		// target for this harness.
		j.DefaultAgentID = agents[0].ID
	}
	return j
}

// agentsOnHarness lists the agents running on one harness, in the shared
// agent order.
func agentsOnHarness(harnessID string) []*model.Agent {
	var out []*model.Agent
	for _, a := range model.GetAgentList() {
		if a != nil && a.HarnessID == harnessID {
			out = append(out, a)
		}
	}
	return out
}

// harnessNameTaken reports whether another harness already uses this name.
// Delegates to the model-level rule so every creation path (handlers, the
// scanner, YAML agents, a backend switch) enforces the same thing.
func harnessNameTaken(name, excludeID string) bool {
	return model.HarnessNameTaken(name, excludeID)
}

// serveHarnessesCreate adds a USER-DEFINED harness: a name and a spawn command.
//
// There is no vendor picker here on purpose. A harness has exactly two
// origins:
//
//   - the scan (probeBackendPresence): one row per vendor whose CLI is on this
//     machine, with the vendor's own command — created by the scan, never by
//     hand;
//   - this endpoint: a command the user typed, belonging to no vendor at all.
//
// Letting the user pick a vendor here produced rows that could not differ from
// the scanned one (the scan rewrites acp_command for every row of a vendor
// whose spec owns it) — two rows, one name apart, nothing else.
func serveHarnessesCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name       string `json:"name"`
		AcpCommand string `json:"acp_command"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	command := strings.TrimSpace(req.AcpCommand)
	if name == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	// The user's own command is the whole point of this endpoint: an empty one
	// would create a harness that cannot run anything (it has no vendor spec to
	// fall back on).
	if command == "" || len(command) > maxAcpCommandBytes {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAcpCommand")
		return
	}

	configMutex.Lock()
	defer configMutex.Unlock()

	if harnessNameTaken(name, "") {
		writeLocalizedErrorf(w, r, http.StatusConflict, "HarnessNameTaken")
		return
	}

	h := &model.Harness{
		ID: model.NewCustomHarnessID(),
		// No vendor: custom-acp is the internal marker for "a harness whose
		// command the user wrote", not a vendor in the catalog.
		Vendor:     model.CustomACPBackend,
		Name:       name,
		AcpCommand: command,
		// The user just typed the command; there is no CLI on PATH to probe.
		Detected: true,
	}

	if err := agentstore.SaveHarnessRow(h); err != nil {
		slog.Error("failed to create harness", "error", err)
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	model.AddHarness(h)
	// A harness is born with a default agent, so it is immediately usable in
	// chat without a separate "创建专家" click. The response carries the agent
	// so the page can say so.
	var created *model.Agent
	if a, err := agentstore.CreateDefaultAgentForHarness(h); err != nil {
		slog.Warn("failed to create default agent for new harness", "harness", h.ID, "error", err)
	} else {
		created = a
		model.AddAgent(a)
	}
	out := map[string]any{"harness": harnessToJSON(h)}
	if created != nil {
		out["agent"] = created
	}
	writeJSON(w, http.StatusOK, out)
}

func serveHarnessesPatch(w http.ResponseWriter, r *http.Request) { //nolint:gocognit,gocyclo // many independent branches; splitting would obscure the flow
	var req struct {
		ID          string             `json:"id"`
		Name        *string            `json:"name"`
		AcpCmd      *string            `json:"acp_command"`
		ToolBudgets *model.ToolBudgets `json:"tool_budgets"`
		BasePrompt  *string            `json:"base_prompt"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.ID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}

	configMutex.Lock()
	// NOT deferred: the ACP connections must be closed after the lock is
	// released (close() waits for the old process to exit, up to 3s each), and
	// the unlock happens on every path below through this helper.
	unlock := func() { configMutex.Unlock() }
	closeConnsFor := ""

	existing := model.GetHarness(req.ID)
	if existing == nil {
		unlock()
		writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	// The ACP command is discovery-owned for a spec-backed vendor: an edit
	// would be reverted by the next scan, so refuse it rather than lie.
	if req.AcpCmd != nil && model.FindSpecByBackend(existing.Vendor) != nil {
		unlock()
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "AcpCommandManagedByDiscovery")
		return
	}
	if req.AcpCmd != nil {
		cmd := strings.TrimSpace(*req.AcpCmd)
		if cmd == "" {
			unlock()
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAcpCommand")
			return
		}
		if len(cmd) > maxAcpCommandBytes {
			unlock()
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAcpCommand")
			return
		}
	}
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" {
			// A harness with no name renders as a blank row in the settings list
			// and in every agent's "runs on" picker, with nothing to click on.
			unlock()
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		if harnessNameTaken(trimmed, req.ID) {
			unlock()
			writeLocalizedErrorf(w, r, http.StatusConflict, "HarnessNameTaken")
			return
		}
	}

	if req.ToolBudgets != nil {
		if err := model.ValidateToolBudgets(*req.ToolBudgets); err != nil {
			unlock()
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
	}
	// The base prompt override is for the built-in harness's engine only;
	// accepting it on another vendor would store a value nothing ever reads.
	if req.BasePrompt != nil {
		spec := model.FindSpecByBackend(existing.Vendor)
		if spec == nil || !spec.Builtin {
			unlock()
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
	}
	if req.BasePrompt != nil && len(*req.BasePrompt) > maxHarnessBasePromptBytes {
		unlock()
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidSystemPrompt")
		return
	}

	commandChanged := req.AcpCmd != nil && strings.TrimSpace(*req.AcpCmd) != existing.AcpCommand

	updated := model.UpdateHarness(req.ID, func(h *model.Harness) {
		if req.Name != nil {
			h.Name = strings.TrimSpace(*req.Name)
		}
		if req.AcpCmd != nil {
			h.AcpCommand = strings.TrimSpace(*req.AcpCmd)
		}
		if req.ToolBudgets != nil {
			h.ToolBudgets = req.ToolBudgets.Normalized()
		}
		if req.BasePrompt != nil {
			h.BasePrompt = *req.BasePrompt
		}
	})
	if updated == nil {
		unlock()
		writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	if err := agentstore.SaveHarnessRow(updated); err != nil {
		unlock()
		slog.Error("failed to save harness", "error", err)
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}

	// A different command means a different agent program. What the OLD one
	// reported (models, modes, thinking levels, commands) describes something no
	// longer installed here, and "already asked" must not stop the new one from
	// being probed — the same treatment PATCH /api/agents gives a command edit.
	// Every agent on this harness is reset: they share the one snapshot.
	//
	// The in-memory half runs under the lock (it is what the next request reads);
	// closing the live connections does NOT: close() waits for the old process to
	// exit (up to 3s per connection), and the global config lock must not be
	// held for that long.
	if commandChanged {
		resetHarnessRuntimeState(req.ID)
		closeConnsFor = req.ID
	}
	unlock()
	if closeConnsFor != "" {
		closeHarnessConns(closeConnsFor)
	}
	writeJSON(w, http.StatusOK, map[string]any{"harness": harnessToJSON(updated)})
}

// resetHarnessRuntimeState drops everything the OLD runtime of this harness left
// behind: the persisted capability snapshot, the in-memory capability cache, the
// "already asked" flag and the probe bookkeeping of every agent running on it.
//
// The live ACP connections are closed separately (closeHarnessConns), outside
// the config lock: closing waits for the old process to exit.
func resetHarnessRuntimeState(harnessID string) {
	if harnessID == "" {
		return
	}
	if err := agentstore.ClearHarnessSnapshotByID(harnessID); err != nil {
		slog.Warn("failed to clear harness snapshot", "harness", harnessID, "error", err)
	}
	reg := ai.GetAgentCapabilityRegistry()
	reg.ForgetHarness(harnessID)
	for _, a := range agentsOnHarness(harnessID) {
		resetAutoProbeBookkeeping(a.ID)
	}
}

// closeHarnessConns closes the ACP connections of every agent on one harness.
//
// The command is already persisted by the time this runs, so a turn that starts
// afterwards cannot spawn a replacement with the old one.
func closeHarnessConns(harnessID string) {
	mgr := ai.GetACPConnManager()
	for _, a := range agentsOnHarness(harnessID) {
		mgr.CloseConnsByAgentID(a.ID)
	}
}

// ErrHarnessInUse is returned when a harness still has agents pointing at it.
var ErrHarnessInUse = errors.New("harness is in use")

func serveHarnessesDelete(w http.ResponseWriter, r *http.Request) {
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

	if model.GetHarness(req.ID) == nil {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	if n := len(agentsOnHarness(req.ID)); n > 0 {
		writeJSON(w, http.StatusConflict, map[string]string{strReqError: fmt.Sprintf("harness still has %d agent(s)", n)})
		return
	}
	if err := agentstore.DeleteHarnessRow(req.ID); err != nil {
		slog.Error("failed to delete harness", "error", err)
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	model.DeleteHarness(req.ID)
	// The recorded capability outlives the row, and a harness id is not reused
	// (a user-created one carries a random suffix) — but the cache is keyed by
	// it, so drop it with the row rather than leaving an orphan entry behind.
	ai.GetAgentCapabilityRegistry().ForgetHarness(req.ID)
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// serveHarnessesRescan re-probes every vendor CLI and refreshes the harness
// rows. It does NOT create agents (the old /api/agents/rescan did, which is
// why that endpoint is gone).
func serveHarnessesRescan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}
	configMutex.Lock()
	defer configMutex.Unlock()

	// An explicit user action: bypass the discovery cache.
	model.InvalidateAllDiscoveredModels()
	res, err := agentstore.RefreshHarnesses()
	if err != nil {
		slog.Error("harness rescan failed", "error", err)
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	out := harnessesResponse{Harnesses: buildHarnessJSONs()}
	if res != nil {
		for _, id := range res.CreatedDefaultAgents {
			if a := model.GetAgent(id); a != nil {
				out.CreatedAgents = append(out.CreatedAgents, createdAgentJSON{ID: a.ID, Name: a.Name})
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// serveHarnessRefreshModels re-discovers the model list of one harness and
// stores it on that row.
func serveHarnessRefreshModels(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	if r.Method != http.MethodPost {
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/harnesses/")
	harnessID := strings.TrimSuffix(path, "/refresh-models")
	if !isValidAgentID(harnessID) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}

	configMutex.RLock()
	h := model.GetHarness(harnessID)
	configMutex.RUnlock()
	if h == nil {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}

	// The in-process (built-in) harness has nothing to discover: its models are
	// the provider binding, which the backend names without a probe. Answering
	// here is what keeps the drawer's refresh button working for it.
	if spec := model.FindSpecByBackend(h.Vendor); spec != nil && spec.Builtin {
		// The in-process backend answers from the provider binding. The probe
		// target is the first agent on this harness (that is where the provider
		// binding lives), or a synthetic agent built from the harness row when
		// the harness has no agent yet.
		probeAgent := firstAgentOnHarness(h.ID)
		if probeAgent == nil {
			probeAgent = &model.Agent{ID: h.ID, Name: h.Name, HarnessID: h.ID, Backend: h.Vendor, BuiltinBackend: true}
		}
		if respondWithBuiltinModels(w, r, probeAgent) {
			return
		}
	}

	// ACP harnesses are refreshed by asking the AI itself: the probe spawns a
	// throwaway session and collects what the agent reports about itself
	// (models, modes, thinking levels, slash commands). Local discovery cannot
	// answer for them — most ACP vendors have no ModelSource at all.
	if h.AcpCommand != "" {
		probeAgent := refreshProbeAgentFor(h)
		if probeAgent == nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "NoProjectSelected")
			return
		}
		refreshViaACPProbe(w, r, probeAgent)
		return
	}

	if !model.HasModelSource(h.Vendor) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ModelDiscoveryNotSupported")
		return
	}
	model.InvalidateDiscoveredModels(h.Vendor)
	models, reason := model.DiscoverWithDetail(h.Vendor)
	if len(models) == 0 {
		if spec := model.FindSpecByBackend(h.Vendor); spec != nil && !model.VendorCLIPresent(*spec) {
			// Same predicate the scan uses (spec.NoCLI || default || alt): a
			// vendor installed under its alternate binary name must not be
			// reported as "CLI not found".
			writeLocalizedErrorf(w, r, http.StatusNotFound, "CLINotFound")
			return
		}
		// Forward the backend's own explanation (which paths it probed) so the
		// client can tell an unsupported install layout from a transient failure.
		var detail map[string]any
		if reason != "" {
			detail = map[string]any{"detail": reason}
		}
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "ModelDiscoveryFailed", detail)
		return
	}

	configMutex.Lock()
	defer configMutex.Unlock()

	updated := model.UpdateHarness(harnessID, func(h *model.Harness) {
		h.Models = models
		h.ModelsAutoDetected = true
	})
	if updated == nil {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	if err := agentstore.SaveHarnessRow(updated); err != nil {
		slog.Warn("failed to persist harness model refresh", "harness", harnessID, "error", err)
	}

	// The response is the RESOLVED view, exactly like GET /api/agents: the
	// discovered list supplies order and names, and what the runtime reported
	// is authoritative for membership. A caller that wrote the raw discovery
	// result onto the agent would drop the ACP-only models.
	resolved := models
	if probeAgent := firstAgentOnHarness(harnessID); probeAgent != nil {
		resolved = resolveRefreshedModels(probeAgent, models)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"models":  model.WithPrices(resolved),
		"harness": harnessToJSON(updated),
	})
}

// refreshProbeAgentFor builds the agent-shaped probe target for one harness.
//
// The ACP probe (ai.ProbeACPState) is written against an *model.Agent: it needs
// the spawn command, the vendor (for capability bits) and the capability
// registry key — which is the agent id. A harness may have NO agent yet, so the
// probe runs against the first agent that uses it, or a synthetic one built from
// the harness row when there is none (the registry write then lands under the
// harness id, which is what the harness page reads).
// firstAgentOnHarness returns the first agent running on this harness, or nil.
func firstAgentOnHarness(harnessID string) *model.Agent {
	list := agentsOnHarness(harnessID)
	if len(list) == 0 {
		return nil
	}
	return list[0]
}

func refreshProbeAgentFor(h *model.Harness) *model.Agent {
	for _, a := range agentsOnHarness(h.ID) {
		if a != nil && a.AcpCommand != "" {
			return a
		}
	}
	if h.AcpCommand == "" {
		return nil
	}
	return &model.Agent{
		ID:         h.ID,
		Name:       h.Name,
		HarnessID:  h.ID,
		Backend:    h.Vendor,
		AcpCommand: h.AcpCommand,
	}
}

// maxAcpCommandBytes mirrors agentstore.MaxAcpCommandBytes for the harness
// handlers (the value reaches exec after being split on whitespace).
const maxAcpCommandBytes = 4096

// maxHarnessBasePromptBytes caps the base prompt override, same limit the
// per-agent custom_system_prompt uses (32 KiB).
const maxHarnessBasePromptBytes = 32 * 1024
