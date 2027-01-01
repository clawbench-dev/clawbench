// Package builtin registers the built-in agent backend.
//
// Unlike every other backend, the tools of this one live in ClawBench itself
// (internal/agentcore) rather than in an external CLI. That difference drives
// every choice here:
//
//   - no spawn command, no install command, no login; MCP is attached by
//     ClawBench's own client (internal/mcp), not injected into a CLI;
//   - no external session: the conversation is rebuilt from chat_history each
//     turn, so there is no session_capture and nothing to resume;
//   - tools are granted per agent (model.ToolPolicy) instead of being whatever
//     the CLI happens to ship.
package builtin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"clawbench/internal/agentcore"
	"clawbench/internal/agentcore/compaction"
	"clawbench/internal/agentcore/llm"
	"clawbench/internal/agentcore/mcptools"
	"clawbench/internal/agentcore/tools"
	"clawbench/internal/ai"
	"clawbench/internal/ai/backends"
	"clawbench/internal/confirm"
	"clawbench/internal/i18n"
	"clawbench/internal/mcp"
	"clawbench/internal/model"
	"clawbench/internal/secretredact"
	"clawbench/internal/secretrequest"
	"clawbench/internal/secretstore"
	"clawbench/internal/secrettools"
	"clawbench/internal/selfimprove"
	"clawbench/internal/skill"
	"clawbench/internal/store"
)

// BackendID is the backend/agent id. It is also the BackendSpec.ID, so a fresh
// install auto-inserts an agent with this id (see model.RefreshAgents).
const BackendID = "builtin"

func init() {
	backends.Register(&backends.BackendPlugin{
		ID:             BackendID,
		Implementation: &backends.InProcessPlugin{NewBackend: newBackend},
		Spec: model.BackendSpec{
			ID:      BackendID,
			Backend: BackendID,
			// NoCLI makes the backend "always present" without a PATH probe:
			// there is no binary to find, the implementation is this process.
			NoCLI:   true,
			Builtin: true,
			// The product name, not a description of the mechanism: this agent
			// IS ClawBench running its own tool loop, so it is named after the
			// product rather than after the fact that it is "built in" (which
			// describes how it is implemented, not what it is).
			Name:      "ClawBench Agent",
			Specialty: "内置专家：文件读写与命令执行，工具权限可精细控制", // i18n-exempt: backend spec specialty, localized by the client
			// No AcpCommand: this backend never spawns a process. Its transport
			// is "in-process", and SupportsACP() stays false because
			// acp_command is empty.
			//
			// AutoLoadsNativeSkills must be false: this agent has no skill
			// directory of its own, so ClawBench must inject the shared table
			// (or nothing, depending on config) rather than assume the backend
			// loads it. Getting this wrong in the true direction would leave
			// the agent with no skills at all.
			AutoLoadsNativeSkills: false,
			// This backend DOES ship its own skill tools (skill_list /
			// skill_read, see internal/agentcore/tools/skill.go). They read a
			// skill by NAME and ignore the work-dir fence, so the prompt must
			// point at them rather than at the SKILL.md path — an agent told to
			// fetch the path with `read` loses every skill the user ticked the
			// moment the file tools are confined.
			HostsSkillTools: true,
			// Legacy SSE is not implemented by our client: it needs a
			// server-to-client event stream and a separate message endpoint.
			// Declaring it here disables the option in the settings page instead
			// of letting a user pick a transport that will fail at connect time.
			MCPRejectsSSE: true,
			SortOrder:     0,
			// The reasoning levels this backend understands. They are static
			// (every model gets the same list) because the choice is translated
			// by our own client, not advertised per model by an external agent.
			ThinkingEffortLevels: []string{
				llm.EffortAuto, llm.EffortLow, llm.EffortMedium, llm.EffortHigh,
			},
		},
		ProviderEnv: &model.ProviderEnvSpec{
			// The two protocols are declared with EMPTY variable names on
			// purpose: this backend calls the endpoint itself, so no credential
			// variable has to exist and no auth mode can be "unsupported".
			// InProcess is what tells the rest of the stack that (see its doc).
			Anthropic: model.ProtoEnv("", "", ""),
			OpenAI:    model.ProtoEnv("", "", ""),
			InProcess: true,
		},
		// The turn loop is ours, so a message can join it at the next model
		// request and we know exactly where it entered — the reply splits, just
		// like CodeBuddy's session/steer.
		MidTurnInProcess:   midTurn{},
		MidTurnSplitsReply: true,
	})

	// Mode and thinking-level options live in the capability registry so every
	// reader (the chat drawer, the settings page, the PATCH validators) sees
	// them through the same path as an ACP agent's advertised options.
	ai.RegisterStaticCapabilities(BackendID, staticCapability())
}

// staticCapability is the option set this backend offers to every agent that
// runs on it. A copied agent (new id, same backend) gets the same list.
func staticCapability() *ai.AgentCapability {
	modes := model.BuiltinModes()
	modeDefs := make([]ai.ModeDef, 0, len(modes))
	for _, m := range modes {
		modeDefs = append(modeDefs, ai.ModeDef{ID: m.ID, Name: m.Name})
	}
	return &ai.AgentCapability{
		AvailableModes: modeDefs,
		AvailableThinkingEfforts: []ai.ThinkingEffortDef{
			{ID: llm.EffortAuto, Name: "Auto"},
			{ID: llm.EffortLow, Name: "Low"},
			{ID: llm.EffortMedium, Name: "Medium"},
			{ID: llm.EffortHigh, Name: "High"},
		},
	}
}

// modelListStateForAgent returns the model list this agent can run, in the same
// shape an ACP agent reports when it answers session/new.
//
// The built-in agent has NO handshake, so this is the only model list anyone
// can get for it: every consumer (the chat drawer, GET /api/agents, the ACP
// gate in internal/handler via ai.HasConfirmedACPModels, the selftest) reads it
// through ai.AgentCapabilityRegistry.GetModelListState, which asks the backend
// this question.
//
// The source is the bound provider's curated list — the ids the endpoint is
// known to serve. An unbound agent (or a provider with no curated models) has
// nothing trustworthy to offer, because whatever it runs is inherited from the
// user's endpoint configuration rather than chosen. CurrentModelID is the model
// a turn will actually run (model.Agent.DefaultModelID answers exactly as the
// turn does), so the picker marks the right row and the client does not fall
// back to "Default".
func modelListStateForAgent(agent *model.Agent) *ai.ModelListState {
	if agent == nil {
		return nil
	}
	current := scopedCurrentModel(agent)
	models := model.WithPrices(agent.SelectableProviderModels())
	if len(models) == 0 {
		// No provider qualifies (unbound, or nothing curated) — the old
		// single-provider list is deliberately NOT a fallback: a provider that
		// did not qualify here is one this backend cannot call, so listing its
		// models would offer choices that fail on the first turn.
		//
		// What is left is the "custom…" escape hatch: a provider with no curated
		// list can still have an explicit pick. Echo that single model back — it
		// is what the next turn sends, so the chip must name it instead of
		// "Default", and withholding the list would leave the drawer empty for
		// the one model the user deliberately chose.
		if current == "" || agent.Provider() == nil {
			return nil
		}
		models = model.WithPrices([]model.AgentModel{{
			ID:      current,
			Name:    model.ProviderModelName(current),
			Default: true,
		}})
	}
	out := make([]model.AgentModel, len(models))
	copy(out, models)
	for i := range out {
		out[i].Default = out[i].ID == current
	}
	if current != "" && !hasModelID(out, current) {
		// A bare pick (an agent default written before the picker scoped ids, or
		// a hand-typed one) may name the same model as a scoped entry. Adopt that
		// entry instead of prepending a duplicate the turn cannot run — a bare id
		// resolves to the agent's binding, which may not even exist.
		//
		// Only an UNAMBIGUOUS match counts: two providers serving the same name
		// means the bare pick cannot say which one was meant, and guessing would
		// silently switch providers. That case keeps the old prepend.
		bare := model.ProviderModelName(current)
		adoptedIdx := -1
		ambiguous := false
		for i := range out {
			if model.ProviderModelName(out[i].ID) == bare {
				if adoptedIdx >= 0 {
					ambiguous = true
					break
				}
				adoptedIdx = i
			}
		}
		if adoptedIdx >= 0 && !ambiguous {
			current = out[adoptedIdx].ID
			for i := range out {
				out[i].Default = out[i].ID == current
			}
		} else {
			out = append([]model.AgentModel{{
				ID: current, Name: model.ProviderModelName(current), Default: true,
			}}, out...)
		}
	}
	return &ai.ModelListState{CurrentModelID: current, Models: out}
}

// scopedCurrentModel renders the model a turn would run in the same form the
// picker entries use (provider-scoped). Without this the "default" flag never
// matched: DefaultModelID answers with the bound provider's bare id while every
// row now carries its provider prefix.
func scopedCurrentModel(agent *model.Agent) string {
	current := agent.DefaultModelID()
	if current == "" {
		return ""
	}
	if _, _, ok := model.ParseProviderScopedModelID(current); ok {
		return current
	}
	if p := agent.Provider(); p != nil && p.ID > 0 {
		return model.ProviderScopedModelID(p.ID, current)
	}
	return current
}

func hasModelID(models []model.AgentModel, id string) bool {
	for _, m := range models {
		if m.ID == id {
			return true
		}
	}
	return false
}

// Backend implements ai.AIBackend by driving agentcore in-process.
//
// It is stateless between turns on purpose: the conversation lives in
// chat_history, which the service layer reads and hands over as History. A
// cached transcript here would be a second source of truth that drifts the
// moment the user edits or deletes a message.
type Backend struct{}

// ModelListState reports the model list of one built-in agent.
//
// The backend is created per run (see ai.ModelListProvider) and is stateless,
// and several built-in agents (the auto-inserted one plus any copies) share it,
// so the agent has to be named. An id this backend does not serve yields nil
// rather than some other agent's list.
func (b *Backend) ModelListState(agentID string) *ai.ModelListState {
	agent := model.GetAgent(agentID)
	if agent == nil || !agent.BuiltinBackend || agent.Backend != BackendID {
		return nil
	}
	state := modelListStateForAgent(agent)
	if state == nil {
		return nil
	}
	state.AgentID = agent.ID
	return state
}

// newBackend constructs the in-process backend.
func newBackend() ai.AIBackend {
	return &Backend{}
}

// Name reports the backend id.
func (b *Backend) Name() string { return BackendID }

// ExecuteStream runs one turn and adapts agentcore's events to ai.StreamEvent.
//
// The returned channel is always closed and always ends with exactly one
// terminal event, matching the AIBackend contract.
func (b *Backend) ExecuteStream(ctx context.Context, req ai.ChatRequest) (<-chan ai.StreamEvent, error) {
	spec, err := buildSpec(req)
	if err != nil {
		return nil, err
	}

	// Register the join target BEFORE the turn starts, so a message queued while
	// the previous turn was still running can be inserted the moment this one is
	// alive. The mailbox is sealed by the engine on its way out; cleanup here
	// only removes the registry entry.
	//
	// Keyed by the ClawBench session id, NOT req.SessionID: on a resumed turn of
	// a self-hosted backend SessionID is blanked (there is no external id to
	// resume), while the inject endpoint addresses the turn by the id the user's
	// conversation actually has. Registering under SessionID left the registry
	// empty from the second turn on, so every insertion declined as "idle".
	var releaseInjections func()
	if req.ClawbenchSessionID != "" {
		box := agentcore.NewInjectionMailbox()
		spec.Injections = box
		releaseInjections = registerInjectionBox(req.ClawbenchSessionID, box)
	}

	ch := make(chan ai.StreamEvent, 64)
	go func() {
		defer close(ch)
		if releaseInjections != nil {
			defer releaseInjections()
		}
		// One translator per turn: it tracks whether a reasoning block is
		// still open, so the closing event is emitted exactly once.
		tr := &translator{locale: model.Language}
		// MCP tools are attached per turn. The pool keeps the connections, so
		// after the first turn this is a policy lookup rather than a process
		// start, and a policy change lands on the next turn.
		toolList, notes, release := attachMCP(ctx, req, spec.Client)
		if release != nil {
			defer release()
		}
		// Credentials travel the same tool-calling path as MCP tools: no prompt
		// section lists them; secret_list is how the model discovers names.
		secretTools, redact, redactionActive := attachSecrets(spec.Policy)
		spec.ExtraTools = append(spec.ExtraTools, toolList...)
		spec.ExtraTools = append(spec.ExtraTools, secretTools...)
		spec.Redact = redact
		spec.RedactionActive = redactionActive
		spec.ToolNotes = append(spec.ToolNotes, notes...)

		runEvents := agentcore.Run(ctx, spec)
		for ev := range runEvents {
			forward(ch, tr, ev)
		}
	}()
	return ch, nil
}

// attachSecrets wires the saved credentials into a built-in agent turn as
// ordinary tools (the same tools.Tool interface MCP tools use) and returns a
// scrubber the runner applies to every tool result.
//
// Nothing is added to the system prompt: the model discovers credential names
// by calling secret_list and asks for missing ones with secret_request. The
// tools are gated on the exec capability because secret_run can run shell
// commands and secret_http can reach the network — the same reach bash already
// grants. They are attached even when the vault is empty so secret_request can
// ask the user for the first credential.
func attachSecrets(policy model.ToolPolicy) ([]tools.Tool, func(string) string, func() bool) {
	if !policy.Has(model.CapExec) {
		return nil, nil, nil
	}
	values, err := secretstore.ResolveAll()
	if err != nil {
		slog.Warn("builtin: failed to load credentials for turn", "err", err)
		values = nil
	}
	reg := secretredact.NewRegistry()
	reg.RegisterAll(values)
	return secrettools.Tools(values, reg, secretrequest.Default()), reg.Redact, func() bool { return reg.Len() > 0 }
}

// attachMCP resolves this agent's MCP policy and returns the tools it may use.
//
// It never fails the turn: a server that cannot start becomes a note the model
// can relay. Failing the whole turn because one of five servers is
// misconfigured would make an unrelated typo look like the agent is broken.
//
// Only http is advertised as a capability. Our client does not implement legacy
// SSE, and ResolveMCPServers drops transports the backend cannot take — the
// same gate ACP backends use for servers they cannot accept.
func attachMCP(ctx context.Context, req ai.ChatRequest, client llm.Client) ([]tools.Tool, []string, func()) {
	// 内置工具服务（clawbench）由 ResolveMCPServers 按策略统一处理：all 策略或
	// selected 勾选了它就自动出现在列表里。这里不需要任何特殊逻辑。
	servers := model.ResolveMCPServers(req.AgentID, model.MCPCapabilities{HTTP: true})
	if len(servers) == 0 {
		return nil, nil, nil
	}

	// The working directory is part of the key: a stdio server is started in
	// it, so two projects must not share one process. Cleaning it keeps a
	// trailing slash from creating a second key for the same directory.
	workDir := req.WorkDir
	if workDir != "" {
		workDir = filepath.Clean(workDir)
	}
	key := req.AgentID + "\x00" + workDir
	bundle := mcp.DefaultPool().Acquire(ctx, key, servers, mcp.DialOptions{WorkDir: workDir})

	toolList, notes := mcptools.Build(mcptools.FromBundle(bundle), client.SupportsVision())
	notes = append(append([]string(nil), bundle.Notes...), notes...)
	return toolList, notes, bundle.Release
}

// buildSpec resolves everything a run needs from the agent and the request.
func buildSpec(req ai.ChatRequest) (agentcore.Spec, error) {
	agent := model.GetAgent(req.AgentID)
	if agent == nil {
		return agentcore.Spec{}, fmt.Errorf("builtin: agent %q not found", req.AgentID)
	}

	client, modelID, err := buildClient(agent, req.Model, req.ClawbenchSessionID)
	if err != nil {
		return agentcore.Spec{}, err
	}

	// The output budget belongs to the ENDPOINT, not to the model id: the same
	// id is published by dozens of providers whose limits disagree (64000 …
	// 1048576), and only the endpoint we are calling knows its own number.
	// Resolve the same id buildClient resolved so the two agree on the provider.
	budgetModel := req.Model
	if budgetModel == "" {
		budgetModel = agent.DefaultModelID()
	}
	provider, _ := agent.ResolveProviderForModel(budgetModel)

	// One pass builds the messages AND the parallel id list. An assistant turn
	// with tool calls expands into two messages, so two independent loops would
	// drift and make a compaction boundary cover the wrong stored turn.
	replay := buildHistoryReplay(req)

	// This turn's pictures. The PREFERRED form is a pointer, not the bytes: the
	// agent's read tool returns an image, so the model opens the file when it
	// actually needs to look, and the path stays in the transcript as the handle
	// for later turns. Bytes are sent only when the agent cannot open the file
	// itself (no read capability, or a path outside the confined working
	// directory) — a path nobody can open is a picture nobody sees.
	//
	// History never carries images either way: re-sending every earlier turn's
	// picture made each turn pay again for what the model had already described.
	prompt := req.Prompt
	var promptParts []llm.Part
	// The capability grant (fs.read / fs.write / exec) and the work-dir fence
	// are this agent's own; the per-turn budgets come from its HARNESS, so
	// every expert on the same harness shares the endpoint's concurrency cap
	// and the machine's command timeout. The agent's own budget columns are
	// overridden (see model.ToolPolicy.WithBudgets).
	policy := agent.ToolPolicy.Normalized().ForMode(req.Mode)
	if h := model.GetHarness(agent.HarnessID); h != nil {
		policy = policy.WithBudgets(h.ToolBudgets)
	}
	if !client.SupportsVision() && len(req.Files) > 0 {
		// Worth a line: the user attached a picture and this model will only see
		// its name. Without it "the agent ignored my screenshot" has no trace at
		// all, because nothing fails — the turn just answers about a path.
		slog.Info("builtin: model cannot read images, attachments are only named",
			"agent", req.AgentID, "model", modelID, "attachments", len(req.Files))
	}
	if client.SupportsVision() {
		hints, fallback := readableImageHints(req.Files, req.WorkDir, policy.Has(model.CapFSRead), policy.ConfinesToWorkDir())
		for _, h := range hints {
			prompt += "\n" + imageHint(h)
		}
		if len(fallback) > 0 {
			parts, notes := turnImageParts(fallback)
			promptParts = parts
			for _, n := range notes {
				prompt += "\n" + n
			}
		}
	}

	// The lookup takes the id AS THE REQUEST CARRIES IT, not the bare name
	// buildClient hands the wire: a picker id carries a "p<id>:" scope the
	// catalog does not know, and an UNKNOWN window turns compaction off — the
	// conversation then grows until the endpoint refuses it. The provider row
	// being called decides which published window applies (dozens of providers
	// serve the same id with different windows), with the catalog consensus
	// across providers only as the last fallback.
	windowID := req.Model
	if windowID == "" {
		windowID = modelID
	}
	window := model.ModelTokenWindowForProvider(windowID, provider)
	// The skill and memory maintenance tools change user-owned data, so every
	// write in an interactive turn is confirmed by the user first. The
	// self-improvement pass runs without a Confirmer (no user to ask) and is
	// not built here.
	siCfg := model.ConfigInstance.SelfImprove
	projectID := projectIDForPath(req.ProjectPath)
	writeScope := selfimprove.ScopeProject
	if projectID <= 0 {
		writeScope = selfimprove.ScopeGlobal
	}
	confirmBroker := confirm.Default()

	return agentcore.Spec{
		Client:       client,
		SystemPrompt: req.SystemPrompt,
		Prompt:       prompt,
		PromptParts:  promptParts,
		History:      replay.Messages,
		// Parallel to History: the boundary a compaction reports is an id from
		// here, so the caller records exactly which stored turn the summary
		// stands for.
		HistoryMessageIDs: replay.IDs,
		SessionID:         req.SessionID,
		// ClawbenchSessionID 是 ClawBench 自己的对话 id（上面的 SessionID 是
		// 给模型供应商的 prompt-cache 键，两者不是一回事）。工具执行环境把它
		// 传下去，MCP 工具再把「哪一次对话在调我」告诉服务端——审计靠它记到对话。
		ClawbenchSessionID: req.ClawbenchSessionID,
		AgentID:            agent.ID,
		DeferredMemory:     activeDeferred,
		WorkDir:            req.WorkDir,
		// The skills this agent may use, for skill_list / skill_read. Resolved
		// from the request's project so a project-scoped skill is visible to the
		// turn that is actually inside that project.
		//
		// This is the same set the injected system-prompt table is built from
		// (service.AppendSkillsSection), which is what makes the two agree: the
		// table names them, these tools open them. Deriving it any other way
		// would let the model be told about a skill it cannot read.
		Skills: skillLookupFor(agent.ID, req.ProjectPath),
		// skill_write: the same tool the self-improvement pass uses, available
		// in an ordinary turn so the agent can save a skill it was asked for.
		SkillWrite: &tools.SkillWriter{
			Announce: func(line string) { slog.Info("builtin: " + line) },
		},
		SkillWriteCreate:    siCfg.AllowCreateSkill,
		SkillWriteCreateDir: selfimprove.ManagedScopeDir(writeScope, projectID),
		SkillWriteMaxWrites: siCfg.MaxSkillWrites,
		Confirm:             confirmBroker,
		// memory_write rides the same ExtraTools path as MCP and credential
		// tools; its own scope is fixed by this run (never chosen by the model).
		ExtraTools: []tools.Tool{
			tools.MemoryWriteTool{
				Store:     selfimprove.NewMemoryToolStore(),
				Scope:     string(writeScope),
				ProjectID: projectID,
				SessionID: req.ClawbenchSessionID,
			},
		},
		// The session mode narrows the agent's grant; it never widens it. An
		// empty mode (background task, older client) leaves the grant as-is.
		Policy:         policy,
		ThinkingEffort: req.ThinkingEffort,
		// A reply budget derived from the model's provider, not the provider
		// default: a reasoning model spends it on thinking first, and an unset
		// max_tokens is where "the answer stops mid-sentence" came from. The
		// number comes from the provider row being called — a lookup across
		// every provider once asked opencode.ai for 1048576 against its 384000
		// limit and every turn failed with a 400.
		MaxOutputTokens: model.OutputTokenBudgetForProvider(provider, modelID),
		// The window comes from the model catalog. Zero means "unknown", which
		// disables compaction rather than guessing: compacting a conversation
		// that fits loses information for nothing.
		ContextWindow: window,
		// A summary stored by an earlier turn replaces the turns it stood for,
		// so a long session compacts once instead of re-summarizing the same
		// history on every turn.
		PriorSummary: req.PriorSummary,
		// The context size the previous turn was measured at. See
		// ai.ChatRequest.PriorContextTokens: the engine has no measurement of
		// its own until its first round returns, and the local estimate read
		// less than half the real prompt.
		PriorContextTokens: req.PriorContextTokens,
		// A user-issued "/compact": compact before the first model call, even
		// when the size gate would say the conversation still fits.
		ForceCompact:        req.ForceCompact,
		Summarize:           summarizer(client, window),
		CompactInstructions: req.CompactInstructions,
		// Compaction tunables from config.yaml (chat.compaction.*). A zero
		// value keeps the package defaults, so an old config behaves as before.
		CompactSettings: compactionSettings(),
		// Delegation models: each entry resolved into its own client, window,
		// output cap and summarizer. An entry that cannot be resolved is
		// skipped (the model is then simply not offered), never a turn error.
		Delegations: resolveDelegations(agent, req.SessionID),
	}, nil
}

// resolveDelegations resolves the agent's effective delegation models into
// ready-to-use clients and limits.
//
// Only entries with BOTH a model and a condition are considered (a half-filled
// entry is not offered). An entry whose provider is gone or whose endpoint
// cannot be built is skipped: a broken delegation model must never break the
// turn that merely has it configured.
func resolveDelegations(agent *model.Agent, sessionID string) []agentcore.DelegationModel {
	effective := model.EffectiveDelegationModels(agent.DelegationModels)
	if len(effective) == 0 {
		return nil
	}
	out := make([]agentcore.DelegationModel, 0, len(effective))
	for _, d := range effective {
		// A provider-scoped id whose provider row is gone is a BROKEN entry:
		// buildClient would fall back to the agent's bound provider, which is a
		// silent switch to a different endpoint. Skip it instead.
		if pid, _, scoped := model.ParseProviderScopedModelID(d.Model); scoped && model.GetProvider(pid) == nil {
			slog.Warn("builtin: delegation model skipped, provider is gone",
				"agent", agent.ID, "model", d.Model)
			continue
		}
		client, modelID, err := buildClient(agent, d.Model, sessionID)
		if err != nil {
			slog.Warn("builtin: delegation model skipped",
				"agent", agent.ID, "model", d.Model, "error", err)
			continue
		}
		provider, _ := agent.ResolveProviderForModel(d.Model)
		window := model.ModelTokenWindowForProvider(d.Model, provider)
		out = append(out, agentcore.DelegationModel{
			ID:              d.Model,
			Prompt:          d.Prompt,
			Client:          client,
			ContextWindow:   window,
			MaxOutputTokens: model.OutputTokenBudgetForProvider(provider, modelID),
			Summarize:       summarizer(client, window),
			ThinkingEffort:  d.ThinkingEffort,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// compactionSettings maps the published compaction settings onto the engine's
// compaction settings.
//
// It reads the atomic snapshot, NOT ConfigInstance: applyConfigPatch rewrites
// ConfigInstance in place under the handler's configMutex, which this package
// cannot take (wrong dependency direction) — see model.CompactionSettingsSnapshot.
//
// A snapshot that was never published reads as the zero CompactionConfig
// (Enabled=false); treating that as "off" would silently disable compaction in
// any caller that never published (a test, an embedded run). The zero value
// therefore means "enabled with defaults", matching the config default.
func compactionSettings() compaction.Settings {
	c := model.CompactionSettingsSnapshot()
	s := compaction.Settings{Disabled: !c.Enabled && c.Configured()}
	if c.ReserveTokens != 0 {
		s.ReserveTokens = c.ReserveTokens
	}
	if c.KeepRecentTokens != 0 {
		s.KeepRecentTokens = c.KeepRecentTokens
	}
	return s
}

// projectIDForPath resolves the numeric project id of this turn's project.
// Zero means "no project" (a global conversation, or a DB that is not ready).
func projectIDForPath(path string) int64 {
	if strings.TrimSpace(path) == "" || !store.ReadDBReady() {
		return 0
	}
	id, err := store.ProjectIDForPath(path)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

// skillLookupFor builds the lookup the skill tools read from.
//
// It reuses InjectedForProject — the SAME call service.AppendSkillsSection makes
// for the system-prompt table — so the two cannot disagree: every skill the
// model is told about is one skill_read can open, and nothing else is reachable.
//
// The lookup runs per call rather than being resolved once, so a skill installed
// or git-synced mid-turn is readable immediately (the registry rescans when a
// source root changed).
func skillLookupFor(agentID, projectPath string) tools.SkillLookup {
	if agentID == "" {
		return nil
	}
	return func() []skill.Skill {
		return skill.Global().InjectedForProject(agentID, projectPath)
	}
}

// summarizer builds the function that compacts older turns.
//
// It reuses the SAME client and model as the turn itself. Using a different
// endpoint would need a second set of credentials for a task that is inherently
// about the conversation being summarized, and would fail exactly when the user
// has only one provider configured — which is the common case.
//
// The system prompt is fixed and separate from the agent's own: compaction is a
// mechanical transcription task, and handing it the agent's persona would make
// it answer the conversation instead of summarizing it. It explicitly says
// "do not continue the conversation", because a summary request looks exactly
// like a chat turn to the model.
//
// The layout follows pi: the conversation comes first inside <conversation>
// tags, the previous summary (when there is one) inside <previous-summary>,
// and the instruction LAST. The instruction begins with "The messages above",
// so putting it first would point at nothing.
//
// The model is the client's own: buildClient already resolved the turn's model
// into its Config, so there is no separate override to apply here.
func summarizer(client llm.Client, windowTokens int) agentcore.SummarizeFunc {
	return func(ctx context.Context, req agentcore.SummaryRequest) (agentcore.SummaryResult, error) {
		prompt := compaction.SummaryPrompt
		switch req.Kind {
		case agentcore.SummarizeUpdate:
			prompt = compaction.UpdateSummaryPrompt
		case agentcore.SummarizeTurnPrefix:
			// A split turn has no ending to report; its own prompt says "these
			// messages are earlier context from an ongoing turn".
			prompt = compaction.TurnPrefixSummaryPrompt
		}
		var request strings.Builder
		if req.Kind == agentcore.SummarizeTurnPrefix {
			request.WriteString(turnPrefixOpenTag)
		} else {
			request.WriteString("<conversation>\n")
		}
		request.WriteString(req.Conversation)
		if req.Kind == agentcore.SummarizeTurnPrefix {
			request.WriteString(turnPrefixInstructionsTag)
		} else {
			request.WriteString("\n</conversation>\n\n")
		}
		if req.PreviousSummary != "" {
			request.WriteString("<previous-summary>\n")
			request.WriteString(req.PreviousSummary)
			request.WriteString("\n</previous-summary>\n\n")
		}
		request.WriteString(prompt)
		if strings.TrimSpace(req.Focus) != "" {
			// pi's customInstructions: extra focus the user typed after
			// "/compact", appended to the instruction rather than replacing it.
			request.WriteString("\n\nAdditional focus: ")
			request.WriteString(strings.TrimSpace(req.Focus))
		}

		// The summary is an output, so it also has to fit the model's own
		// output ceiling. A 13k request against a model that caps at 4k is a
		// rejected call, and compaction would then fail every turn.
		maxTokens := compaction.SummaryTokenBudget(windowTokens)
		if out := model.OutputTokenBudget(client.Model()); out > 0 && out < maxTokens {
			maxTokens = out
		}

		return summarizeWithFittingInput(ctx, client, maxTokens, request.String())
	}
}

// The two request layouts the summarizer builds (see summarizer above). They
// are named here because halveSummaryConversation must recognize both to shrink
// an oversized request.
const (
	// turnPrefixOpenTag / turnPrefixInstructionsTag wrap a split turn's earlier
	// half (pi's TURN_PREFIX_SUMMARIZATION_PROMPT layout).
	turnPrefixOpenTag         = "# Conversation\n"
	turnPrefixInstructionsTag = "\n\n# Instructions\n"
)

// summarizeWithFittingInput requests the summary, shrinking the conversation
// part when the endpoint refuses the request for its size.
//
// The conversation IS the dropped part of the history, and by definition it did
// not fit the window: compaction fires at 75%, and a turn that read several
// large files can be several times over the window. Sending it whole is how a
// forked session failed with "prompt is too long: 1293839 tokens > 1048576
// maximum" — the summary request itself was the oversized request, every pass
// failed the same way, and the turn ended with nothing.
//
// This is not a retry for transient failures. Each attempt halves the
// conversation text, keeping the TAIL (the most recent part, the same way
// SplitPoint keeps the newest turns) and saying how much was left out. The
// previous summary and the instruction stay whole: they are small, and they are
// what makes the output a summary rather than a reply.
func summarizeWithFittingInput(ctx context.Context, client llm.Client, maxTokens int, request string) (agentcore.SummaryResult, error) {
	const maxAttempts = 4
	for attempt := 1; ; attempt++ {
		summary, err := streamSummary(ctx, client, maxTokens, request)
		if err == nil || attempt >= maxAttempts || !isPromptTooLong(err) {
			return summary, err
		}
		dropped, smaller := halveSummaryConversation(request)
		if dropped == "" {
			// Not the shape this can shrink (no <conversation> body); retrying
			// would send the identical request again.
			return summary, err
		}
		slog.Info("builtin: summary input too long, retrying with less conversation",
			"attempt", attempt, "dropped_runes", len([]rune(dropped)))
		request = smaller
	}
}

// summaryStreamAttempts is how many times one summary request may be sent when
// the stream drops mid-way. A summary call is safe to repeat (it changes no
// state), and a dropped connection is the common failure — pi retries the whole
// summarization call for the same reason. Only a stream that ALREADY produced
// text (llm.ErrIncomplete) or a transient HTTP failure is retried; a refused
// prompt (too long) goes back to the shrinking loop above instead.
const summaryStreamAttempts = 3

// streamSummary performs one summary request and collects the streamed text
// plus its provider usage.
//
// Every attempt that reached the model spent tokens, so the usage is ACCUMULATED
// across attempts (and into the successful one): returning only the last attempt
// would hide the cost of the dropped ones from the ledger.
func streamSummary(ctx context.Context, client llm.Client, maxTokens int, request string) (agentcore.SummaryResult, error) {
	var (
		lastErr error
		usage   llm.Usage
	)
	for attempt := 1; attempt <= summaryStreamAttempts; attempt++ {
		res, err := streamSummaryOnce(ctx, client, maxTokens, request)
		foldSummaryUsage(&usage, res.Usage)
		if err == nil {
			return agentcore.SummaryResult{Text: res.Text, Usage: usage}, nil
		}
		lastErr = err
		if attempt >= summaryStreamAttempts || !retryableSummaryErr(err) {
			break
		}
		slog.Info("builtin: summary stream failed, retrying", "attempt", attempt, "err", err)
	}
	return agentcore.SummaryResult{Usage: usage}, lastErr
}

// foldSummaryUsage adds one attempt's counters into the running total. PromptTotal
// is the prompt size of ONE request (see Usage.PromptSize), so it takes the max
// rather than a sum; the identity fields take the last non-empty value.
func foldSummaryUsage(dst *llm.Usage, src llm.Usage) {
	dst.InputTokens += src.InputTokens
	dst.OutputTokens += src.OutputTokens
	dst.CacheReadTokens += src.CacheReadTokens
	dst.CacheWriteTokens += src.CacheWriteTokens
	dst.CacheMissTokens += src.CacheMissTokens
	dst.ThoughtTokens += src.ThoughtTokens
	if src.PromptTotal > dst.PromptTotal {
		dst.PromptTotal = src.PromptTotal
	}
	if src.ResponseModelID != "" {
		dst.ResponseModelID = src.ResponseModelID
	}
	if src.RequestID != "" {
		dst.RequestID = src.RequestID
	}
	if src.FinishReason != "" {
		dst.FinishReason = src.FinishReason
	}
}

// retryableSummaryErr reports whether a summary call that failed is worth
// repeating. Only a stream that dropped mid-way (llm.ErrIncomplete — which
// also covers a connection reset while reading) qualifies: transient HTTP
// statuses (429/5xx) are already retried inside llm's retryClient, and retrying
// them here too would multiply the attempts (3 × 3 = 9). A context
// cancellation is never retried.
func retryableSummaryErr(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return errors.Is(err, llm.ErrIncomplete)
}

func streamSummaryOnce(ctx context.Context, client llm.Client, maxTokens int, request string) (agentcore.SummaryResult, error) {
	stream, err := client.Stream(ctx, llm.Request{
		System:          compaction.SummarySystemPrompt,
		Messages:        []llm.Message{llm.TextMessage(llm.RoleUser, request)},
		MaxOutputTokens: maxTokens,
		// Summarizing is transcription, not composition: a low temperature
		// keeps it from embellishing facts a later turn will rely on.
		Temperature: 0.1,
	})
	if err != nil {
		return agentcore.SummaryResult{}, err
	}
	var (
		b         strings.Builder
		usage     llm.Usage
		truncated bool
	)
	for ev := range stream {
		switch ev.Kind {
		case llm.KindText:
			b.WriteString(ev.Text)
		case llm.KindUsage:
			if ev.Usage != nil {
				usage = *ev.Usage
			}
		case llm.KindDone:
			truncated = ev.Truncated
		case llm.KindError:
			// Carry the usage collected so far: the tokens were spent even
			// though the call failed, and the caller adds it to the ledger.
			return agentcore.SummaryResult{Usage: usage}, ev.Err
		}
	}
	if truncated {
		// A summary cut off at the output cap is a prefix, not a checkpoint.
		// Storing it would replace a good summary with half a sentence and
		// silently drop everything the missing half said (pi's
		// getSummarizationFailure refuses the same way).
		return agentcore.SummaryResult{Usage: usage}, fmt.Errorf("builtin: summary was cut off at the output limit; refusing to store a partial summary")
	}
	return agentcore.SummaryResult{Text: b.String(), Usage: usage}, nil
}

// isPromptTooLong reports whether err is the endpoint refusing the request for
// its SIZE, rather than any other 400.
//
// The status alone is not enough — a 400 also covers bad parameters, which
// shrinking the input would never fix — so the message has to say so too.
// Gateways word it "prompt is too long", "context length exceeded", "input is
// too long" or "maximum context length"; a streaming endpoint can also report
// it after the headers, as an in-stream error or as a body that simply ends
// early with no [DONE].
func isPromptTooLong(err error) bool {
	if err == nil {
		return false
	}
	// A stream that dropped mid-way is a transport failure, not a size refusal:
	// the input length had nothing to do with it, and halving it would be
	// pointless. Checked first because its message happens to contain
	// "ended before [done]" (see streamSummary's retry loop).
	if errors.Is(err, llm.ErrIncomplete) {
		return false
	}
	var httpErr *llm.HTTPError
	if errors.As(err, &httpErr) && httpErr.Status != http.StatusBadRequest && httpErr.Status != http.StatusRequestEntityTooLarge {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range []string{
		"prompt is too long",
		"context length",
		"context_length_exceeded",
		"maximum context",
		"input is too long",
		"request too large",
	} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

// halveSummaryConversation cuts the <conversation> body roughly in half,
// keeping its TAIL, and returns the dropped text plus the shrunk request.
//
// Everything after </conversation> — the previous summary and the instruction —
// is kept verbatim. A request without that shape returns an empty dropped text,
// so the caller stops instead of resending the same input forever.
func halveSummaryConversation(request string) (string, string) {
	// Two request shapes exist: the history prompt wraps the conversation in
	// <conversation> … </conversation>, while the turn-prefix prompt (a split
	// turn) uses "# Conversation\n" … "\n\n# Instructions\n". The split turn is
	// by definition the oversized one, so failing to shrink it made its summary
	// fail outright the moment the endpoint refused the size.
	if strings.HasPrefix(request, turnPrefixOpenTag) {
		end := strings.Index(request, turnPrefixInstructionsTag)
		if end < 0 {
			return "", request
		}
		body := request[len(turnPrefixOpenTag):end]
		tail := request[end:]
		runes := []rune(body)
		if len(runes) < 2 {
			return "", request
		}
		keep := len(runes) / 2
		dropped := string(runes[:len(runes)-keep])
		note := fmt.Sprintf("[The earliest %d characters of the conversation were left out because it is too large to summarize in one request.]\n\n", len([]rune(dropped)))
		return dropped, turnPrefixOpenTag + note + string(runes[len(runes)-keep:]) + tail
	}
	const openTag = "<conversation>\n"
	if !strings.HasPrefix(request, openTag) {
		return "", request
	}
	end := strings.Index(request, "\n</conversation>")
	if end < 0 {
		return "", request
	}
	body := request[len(openTag):end]
	tail := request[end:]

	runes := []rune(body)
	if len(runes) < 2 {
		return "", request
	}
	keep := len(runes) / 2
	dropped := string(runes[:len(runes)-keep])
	note := fmt.Sprintf("[The earliest %d characters of the conversation were left out because it is too large to summarize in one request.]\n\n", len([]rune(dropped)))
	return dropped, openTag + note + string(runes[len(runes)-keep:]) + tail
}

// buildClient resolves the model endpoint for one turn.
//
// The agent's own provider binding wins, UNLESS the model id names a provider
// (the picker offers models from every configured provider, see
// model.SelectableProviderModels). A scoped id is the user's explicit pick, so
// the turn follows it: the endpoint, credential and wire protocol all come from
// that provider rather than from the agent's binding.
//
// When the agent has no binding, the shared summary model is used and the UI is
// told which model is running — a silent fallback to "some model" is how a user
// ends up debugging answers produced by an endpoint they never configured.
//
// sessionID is this conversation's id in ClawBench, forwarded so endpoints that
// route by a session header (OpenCode) can keep one conversation together.
func buildClient(agent *model.Agent, modelOverride, sessionID string) (llm.Client, string, error) {
	modelID := modelOverride
	if modelID == "" {
		modelID = agent.DefaultModelID()
	}

	// A scoped id that names a provider which no longer exists falls back to the
	// binding: the row was deleted between the pick and the turn, and running
	// the bound provider's default is better than refusing the whole turn.
	provider, modelID := agent.ResolveProviderForModel(modelID)
	if provider == nil {
		return nil, "", newNoProviderError()
	}

	client, err := llm.New(llm.Config{
		Protocol: provider.Protocol,
		// The provider's own wire setting decides which OpenAI endpoint this
		// agent's model calls: a Codex-oriented gateway serves only
		// /v1/responses, and posting to /v1/chat/completions there is a 404
		// with nothing pointing at the cause.
		WireAPI:  provider.WireAPI,
		BaseURL:  provider.BaseURL,
		APIKey:   provider.APIKey,
		AuthMode: provider.AuthMode,
		Model:    modelID,
		// Vision support: the user's per-model override on this provider row,
		// else the model catalog when it knows the id.
		SupportsVision: model.ModelSupportsVisionForProvider(provider, provider.Protocol, modelID),
		PresetID:       provider.PresetID,
		SessionID:      sessionID,
	})
	if err != nil {
		return nil, "", err
	}
	return client, modelID, nil
}

// errNoProvider identifies the "no provider" failure, so callers and tests can
// recognize it regardless of the language it is rendered in.
var errNoProvider = errors.New("built-in agent has no model provider")

// noProviderError is the user-facing "no provider" failure.
//
// It is its own type rather than fmt.Errorf("%w: %s", …) on purpose: a %w wrap
// makes the sentinel's own wording part of Error(), so users saw
// "built-in agent has no model provider: 内置专家还没配模型提供商…" — English
// internal vocabulary in front of the sentence they need to read. Here Error()
// returns ONLY the localized text, and Is() carries the identity for errors.Is.
type noProviderError struct{ text string }

func (e *noProviderError) Error() string { return e.text }

func (e *noProviderError) Is(target error) bool { return target == errNoProvider }

// newNoProviderError renders the failure in the current UI language.
//
// Rendered per call rather than stored: the language can change while the
// server runs, and a package-level string would freeze whichever language was
// set at startup.
func newNoProviderError() error {
	locale := model.Language
	if locale == "" {
		locale = model.DefaultLanguage
	}
	return &noProviderError{text: i18n.T(i18n.LocalizerForLocale(locale), "BuiltinNoProvider")}
}

// forward translates one agentcore event into ai.StreamEvent.
//
// It never reports failure: a consumer that stops reading (the emit timeout)
// is logged and the remaining events are still delivered, because the producer
// must keep draining its own stream until it closes.
func forward(ch chan<- ai.StreamEvent, tr *translator, ev agentcore.Event) {
	for _, out := range tr.translate(ev) {
		select {
		case ch <- out:
		case <-time.After(emitTimeout):
			slog.Warn("builtin: consumer stopped reading, dropping event", "kind", ev.Kind)
			return
		}
	}
}
