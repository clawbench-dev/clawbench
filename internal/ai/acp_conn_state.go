package ai

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/model"
)

// ---------------------------------------------------------------------------
// ACPConn state management — cache and emit session state
// Moved from ACPBackend (feature envy: these methods primarily operate on ACPConn data)
// ---------------------------------------------------------------------------

// sessionStateExtracted holds extracted state from an ACP session response.
// Used by CacheNewSessionState and MergeResumedSessionState to share extraction logic.
type sessionStateExtracted struct {
	modes           []ModeDef
	modeCurrentID   string
	configState     *ConfigOptionState
	efforts         []ThinkingEffortDef
	effortCurrentID string
	models          []model.AgentModel
	modelCurrentID  string
	// Wire config-option ids as advertised by the agent for each category
	// ("" when the agent did not report the option). Used by senders to
	// address options by the agent's own id; e.g. claude-agent-acp advertises
	// "effort" where the historical hardcoded guess was "thinkingEffort".
	effortConfigID string
	modelConfigID  string
	// extras are the agent-advertised select options ClawBench has no
	// dedicated plumbing for (see ExtraConfigOption), and extrasKnown says the
	// response actually listed configOptions. The flag matters: an agent that
	// omits configOptions entirely must not be read as "the option is gone"
	// (that would clear the toggle on every resume), while a response that DOES
	// list options and no longer contains it is authoritative — codex drops
	// Fast mode when the user switches to a model that does not support it.
	//
	// The test is "listed at least one option", not "the field was present":
	// agents that never advertise extras omit the field, and treating an empty
	// list as authoritative would mark every one of them as "advertises extras"
	// and have them emit an empty event on every turn.
	extras      []ExtraConfigOption
	extrasKnown bool
}

// CacheNewSessionState extracts and caches mode/config/thinking/model state from
// a NewSessionResponse after creating a new ACP session.
func (c *ACPConn) CacheNewSessionState() {
	sessResp := c.GetAndClearNewSessionResp()
	if sessResp == nil {
		slog.Warn("acp: CacheNewSessionState called with nil sessResp")
		return
	}
	slog.Info(
		"acp: caching new session state",
		"has_modes", sessResp.Modes != nil,
		"config_options_count", len(sessResp.ConfigOptions),
	)

	ext := c.extractSessionState(
		func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
			return sessResp, nil
		},
	)

	c.applyExtractedState(ext)
}

// MergeResumedSessionState merges state from a ResumeSessionResponse, preserving
// the user's current selections (re-applied by ensureAliveWithSession) while
// updating available options lists from the resumed agent via the registry.
// Sessions restored via the LoadSession path stash a LoadSessionResponse instead
// (recoverViaLoadSession / SyncLoadSession), so when no resume response is
// present we fall back to the load response — otherwise the model list (and
// mode/effort options) would never reach the registry and the UI would keep
// showing the static CLI-discovered defaults.
func (c *ACPConn) MergeResumedSessionState() {
	resumeResp := c.GetAndClearResumeSessionResp()
	if resumeResp == nil {
		if loadResp := c.GetAndClearLoadSessionResp(); loadResp != nil {
			c.mergeLoadedSessionState(loadResp)
			return
		}
		slog.Warn("acp: MergeResumedSessionState called with nil resumeResp")
		return
	}
	slog.Info(
		"acp: merging resumed session state",
		"has_modes", resumeResp.Modes != nil,
		"config_options_count", len(resumeResp.ConfigOptions),
	)

	ext := c.extractSessionState(
		func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
			return nil, resumeResp
		},
	)

	c.applyExtractedState(ext)
}

// mergeLoadedSessionState extracts session state from a LoadSessionResponse
// (the caller has already consumed it from the stash). Mirrors the resume path:
// LoadSessionResponse carries the same Modes + ConfigOptions shape.
func (c *ACPConn) mergeLoadedSessionState(loadResp *acp.LoadSessionResponse) {
	slog.Info(
		"acp: merging loaded session state",
		"has_modes", loadResp.Modes != nil,
		"config_options_count", len(loadResp.ConfigOptions),
	)

	ext := c.extractLoadedSessionState(loadResp)
	c.applyExtractedState(ext)
}

// extractLoadedSessionState extracts mode/config/thinking/model state from a
// LoadSessionResponse, mirroring the resume branch of extractSessionState.
func (c *ACPConn) extractLoadedSessionState(loadResp *acp.LoadSessionResponse) sessionStateExtracted {
	var ext sessionStateExtracted

	if modeState := extractACPModeStateFromLoad(loadResp); modeState != nil {
		ext.modes = modeState.AvailableModes
		ext.modeCurrentID = modeState.CurrentModeID
		slog.Info("acp: loaded mode state", "current", modeState.CurrentModeID, "available", len(modeState.AvailableModes))
	} else {
		slog.Info("acp: no mode from loaded v1 Modes field")
	}
	ext.configState = extractACPConfigOptionsFromLoad(loadResp)
	if effortState := extractACPThinkingEffortFromLoad(loadResp); effortState != nil {
		ext.efforts = effortState.AvailableLevels
		ext.effortCurrentID = effortState.CurrentID
		ext.effortConfigID = effortState.ConfigID
	}
	if modelList := extractACPModelListFromLoad(loadResp); modelList != nil {
		ext.models = modelList.Models
		ext.modelCurrentID = modelList.CurrentModelID
		ext.modelConfigID = modelList.ConfigID
		c.mergeCachedModelCredits(ext.models)
		slog.Info("acp: extracted model list from loaded session", "current", modelList.CurrentModelID, "available", len(modelList.Models))
	} else if c.stdoutFilter != nil {
		if cached := c.stdoutFilter.GetAndClearCachedModels(); cached != nil {
			ext.models = cached.Models
			ext.modelCurrentID = cached.CurrentModelID
			slog.Info("acp: extracted model list from loaded SessionModelState extension", "current", cached.CurrentModelID, "available", len(cached.Models))
		}
	}
	if len(loadResp.ConfigOptions) > 0 {
		ext.extras = extractExtraConfigOptions(loadResp.ConfigOptions)
		ext.extrasKnown = true
	}

	ext.fillModeFromConfigOptions()
	return ext
}

// extractSessionState extracts mode/config/thinking/model state from a session response.
// getResp returns either a NewSessionResponse or ResumeSessionResponse (one must be non-nil).
func (c *ACPConn) extractSessionState(getResp func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse)) sessionStateExtracted {
	newResp, resumeResp := getResp()
	var ext sessionStateExtracted

	// Extract mode state
	if newResp != nil {
		if modeState := extractACPModeState(newResp); modeState != nil {
			ext.modes = modeState.AvailableModes
			ext.modeCurrentID = modeState.CurrentModeID
			slog.Info("acp: extracted mode from v1 Modes field", "current", modeState.CurrentModeID, "available", len(modeState.AvailableModes))
		} else {
			slog.Info("acp: no mode from v1 Modes field, will rely on configOptions fallback")
		}
		ext.configState = extractACPConfigOptions(newResp)
		if ext.configState != nil {
			slog.Info("acp: extracted config from configOptions", "config_id", ext.configState.ConfigID, "current", ext.configState.CurrentID, "options", len(ext.configState.Options))
		} else {
			slog.Info("acp: no mode config from configOptions")
		}
		if effortState := extractACPThinkingEffort(newResp); effortState != nil {
			ext.efforts = effortState.AvailableLevels
			ext.effortCurrentID = effortState.CurrentID
			ext.effortConfigID = effortState.ConfigID
			slog.Info("acp: extracted thinking effort", "current", effortState.CurrentID, "available", len(effortState.AvailableLevels))
		} else {
			slog.Info("acp: no thinking effort from configOptions")
		}
		if modelList := extractACPModelList(newResp); modelList != nil {
			ext.models = modelList.Models
			ext.modelCurrentID = modelList.CurrentModelID
			ext.modelConfigID = modelList.ConfigID
			c.mergeCachedModelCredits(ext.models)
			slog.Info("acp: extracted model list", "current", modelList.CurrentModelID, "available", len(modelList.Models))
		} else if c.stdoutFilter != nil {
			if cached := c.stdoutFilter.GetAndClearCachedModels(); cached != nil {
				ext.models = cached.Models
				ext.modelCurrentID = cached.CurrentModelID
				slog.Info("acp: extracted model list from SessionModelState extension", "current", cached.CurrentModelID, "available", len(cached.Models))
			} else {
				slog.Info("acp: no model list from configOptions or SessionModelState extension")
			}
		} else {
			slog.Info("acp: no model list from configOptions")
		}
		if len(newResp.ConfigOptions) > 0 {
			ext.extras = extractExtraConfigOptions(newResp.ConfigOptions)
			ext.extrasKnown = true
		}
	} else {
		if modeState := extractACPModeStateFromResume(resumeResp); modeState != nil {
			ext.modes = modeState.AvailableModes
			ext.modeCurrentID = modeState.CurrentModeID
			slog.Info("acp: resumed mode state", "current", modeState.CurrentModeID, "available", len(modeState.AvailableModes))
		} else {
			slog.Info("acp: no mode from resumed v1 Modes field")
		}
		ext.configState = extractACPConfigOptionsFromResume(resumeResp)
		if effortState := extractACPThinkingEffortFromResume(resumeResp); effortState != nil {
			ext.efforts = effortState.AvailableLevels
			ext.effortCurrentID = effortState.CurrentID
			ext.effortConfigID = effortState.ConfigID
		}
		if modelList := extractACPModelListFromResume(resumeResp); modelList != nil {
			ext.models = modelList.Models
			ext.modelCurrentID = modelList.CurrentModelID
			ext.modelConfigID = modelList.ConfigID
			c.mergeCachedModelCredits(ext.models)
		} else if c.stdoutFilter != nil {
			if cached := c.stdoutFilter.GetAndClearCachedModels(); cached != nil {
				ext.models = cached.Models
				ext.modelCurrentID = cached.CurrentModelID
				slog.Info("acp: extracted model list from resumed SessionModelState extension", "current", cached.CurrentModelID, "available", len(cached.Models))
			}
		}
		if len(resumeResp.ConfigOptions) > 0 {
			ext.extras = extractExtraConfigOptions(resumeResp.ConfigOptions)
			ext.extrasKnown = true
		}
	}

	ext.fillModeFromConfigOptions()
	return ext
}

// mergeCachedModelCredits fills each model's Credits from the raw
// SessionModelState extension captured by the stdout filter.
//
// CodeBuddy reports its model list twice: as a `category: "model"` config
// option (which wins extraction) and as the legacy `models` field. Only the
// latter carries the per-model `_meta.credits` multiplier, so the config-option
// path would otherwise drop it and the picker would show no multiplier
// (issue #657). A value already present on the config-option path wins — it
// came from the same response.
func (c *ACPConn) mergeCachedModelCredits(models []model.AgentModel) {
	if c.stdoutFilter == nil || len(models) == 0 {
		return
	}
	cached := c.stdoutFilter.GetAndClearCachedModels()
	if cached == nil {
		return
	}
	creditsByID := make(map[string]string, len(cached.Models))
	for _, m := range cached.Models {
		if m.Credits != "" {
			creditsByID[m.ID] = m.Credits
		}
	}
	for i := range models {
		if models[i].Credits == "" {
			models[i].Credits = creditsByID[models[i].ID]
		}
	}
}

// fillModeFromConfigOptions derives mode state from the agent's `configOptions`
// when the legacy `modes` field is absent.
//
// ACP v2 agents (OpenCode 2.x) dropped `modes` and report the mode picker only
// as a config option with category "mode". Without this fallback the current
// mode and the available list both stay empty, so the frontend mode chip shows
// nothing (found by TestIntegration_ACP/opencode after the opencode CLI moved to
// 2.2.6). The legacy field still wins when present.
func (ext *sessionStateExtracted) fillModeFromConfigOptions() {
	if ext.modeCurrentID != "" && len(ext.modes) > 0 {
		return
	}
	derived := modeStateFromConfigState(ext.configState)
	if derived == nil {
		return
	}
	if len(ext.modes) == 0 {
		ext.modes = derived.AvailableModes
	}
	if ext.modeCurrentID == "" {
		ext.modeCurrentID = derived.CurrentModeID
	}
}

// applyExtractedState sets session-level current values and updates the agent-level registry.
// Always preserves user's existing selections (from PreApply) over the agent's response defaults.
func (c *ACPConn) applyExtractedState(ext sessionStateExtracted) {
	// A backend whose `modes` block duplicates its `thought_level` config option
	// must not surface both: only the config option is writable (writing the
	// mode is rejected), and two identical pickers would appear in the UI.
	// Dropping modes here — before the registry write — also keeps the
	// persisted capability snapshot clean, so a stale mode picker cannot come
	// back after a restart.
	if len(ext.modes) > 0 && acpModesMirrorThoughtLevel(c.BackendID()) {
		slog.Info("acp: suppressing modes that mirror thought_level",
			"agent", c.AgentID(), "backend", c.BackendID(), "count", len(ext.modes))
		ext.modes = nil
		ext.modeCurrentID = ""
	}

	// The level list in this response belongs to the model the AGENT is
	// currently running — capture it before the pre-applied user pick below
	// overwrites modelCurrentID with the model the next turn will switch to.
	reportedModelID := ext.modelCurrentID

	currentIDs := map[string]*string{
		"mode":          &ext.modeCurrentID,
		"thought_level": &ext.effortCurrentID,
		"model":         &ext.modelCurrentID,
	}

	// Always preserve user's existing selections over the agent's defaults.
	// This is critical for new sessions: the PreApply step in ExecuteStream
	// sets currentModeID/currentThinkingEffortID from the user's request
	// BEFORE CacheNewSessionState runs. Without this preservation,
	// the agent's reported default would overwrite the user's choice.
	for category, idPtr := range currentIDs {
		if existing := c.GetCurrentSelection(category); existing != "" {
			*idPtr = existing
		}
	}

	// The config option DESCRIPTIONS are agent-scoped and go into the registry;
	// their CURRENT value is session-scoped and must not. This struct is shared
	// by every session of the agent, so a current value stored here is emitted
	// to other sessions as if it were theirs (see SessionConfigState).
	if ext.configState != nil {
		ext.configState.CurrentID = ""
	}

	// Remember the config-option ids the agent advertised for each category so
	// senders address options by the agent's own id (see resolveWireConfigID).
	c.mergeWireConfigIDs(ext)

	// Set session-level current values on ACPConn
	c.SetCurrentModeID(ext.modeCurrentID)
	c.SetCurrentThinkingEffortID(ext.effortCurrentID)
	c.SetCurrentModelID(ext.modelCurrentID)

	// The level LIST is per MODEL (OpenCode reports a different set for each
	// model), so record it under the model it belongs to. The agent-level list
	// stays as the fallback for agents whose levels are model-independent.
	GetAgentCapabilityRegistry().UpdateThinkingEffortsForModel(c.AgentID(), reportedModelID, ext.efforts, c.CapabilityOrigin())

	// Force-update agent-level registry (full overwrite, once per process instance)
	// LoadSession comes from BackendSpec (authoritative), ListSessions from the
	// registry — it must be carried through because ForceUpdate fully replaces
	// the AgentCapability struct.
	agentID := c.AgentID()
	reg := GetAgentCapabilityRegistry()
	spec := model.FindSpecByBackend(c.agent.Backend)
	loadSession := spec != nil && spec.ACPLoadSession
	listSessions := reg.GetListSessions(agentID)
	// MCP capabilities are carried through for the same reason as listSessions:
	// ForceUpdate fully replaces the AgentCapability struct, so a field that is
	// not passed here is cleared on every first-session-of-a-process. Losing it
	// would filter http/sse servers out of the NEXT session even though the
	// agent advertised them (observed pattern for listSessions before it was
	// carried through).
	mcpCaps := reg.GetMCPCapabilities(agentID)
	reg.ForceUpdateIfNeeded(agentID, ext.modes, ext.efforts, ext.models, nil, ext.configState, loadSession, listSessions, mcpCaps.HTTP, mcpCaps.SSE, c.CapabilityOrigin())

	// Generic agent options (codex-acp's Fast mode) are SESSION-scoped: the
	// agent only advertises them for models that support them, so they must not
	// go into the agent-level registry above (another session on a different
	// model would inherit the toggle).
	//
	// Two conditions, both required:
	//   - the response actually listed configOptions (an agent that omits the
	//     field must not be read as "the option is gone"), and
	//   - it carries one now, or this session already had one (otherwise every
	//     ACP agent would be flagged as "advertises extras" and start emitting
	//     an empty config_options_update on every turn).
	if ext.extrasKnown && (len(ext.extras) > 0 || c.HasExtraConfigOptions()) {
		c.SetExtraConfigOptions(ext.extras)
	}

	// Persist the same list per MODEL (issue #746) so a NEW session can render
	// the "advanced" tab before its first message. The guard mirrors the
	// connection's: an agent that omitted the options from this response must
	// not erase a list learned earlier — only a response that carries one, or a
	// model we already knew advertised them, may replace the entry (with an
	// empty list when the option is gone).
	if ext.extrasKnown && agentID != "" &&
		(len(ext.extras) > 0 || len(reg.GetExtraConfigOptions(agentID, reportedModelID)) > 0) {
		reg.UpdateExtraConfigOptions(agentID, reportedModelID, ext.extras, c.CapabilityOrigin())
	}
}

// mergeWireConfigIDs merges the config-option ids the agent advertised (per
// internal category key) into the connection's wire-id map. Prior entries are
// kept when a later extraction does not mention the option (e.g. a resume
// response without configOptions must not erase knowledge from session/new).
func (c *ACPConn) mergeWireConfigIDs(ext sessionStateExtracted) {
	updates := map[string]string{}
	if ext.configState != nil && ext.configState.ConfigID != "" {
		updates["mode"] = ext.configState.ConfigID
	}
	if ext.effortConfigID != "" {
		updates["thought_level"] = ext.effortConfigID
	}
	if ext.modelConfigID != "" {
		updates["model"] = ext.modelConfigID
	}
	if len(updates) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.wireConfigIDs == nil {
		c.wireConfigIDs = make(map[string]string, len(updates))
	}
	for category, id := range updates {
		c.wireConfigIDs[category] = id
	}
	slog.Info("acp: merged wire config ids", "updates", len(updates), "effort_id", c.wireConfigIDs["thought_level"], "model_id", c.wireConfigIDs["model"], "mode_id", c.wireConfigIDs["mode"])
}

// resolveWireConfigID returns the config-option id to use on the wire for the
// given internal category, falling back to the historical hardcoded id when
// the agent has not advertised one (older agents, or option unsupported).
func (c *ACPConn) resolveWireConfigID(category, fallback string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.resolveWireConfigIDLocked(category, fallback)
}

// resolveWireConfigIDLocked is resolveWireConfigID for callers already holding
// c.mu (the reapply path runs under ensureAliveWithSession's lock; Go mutexes
// are not reentrant, so it must not re-lock).
func (c *ACPConn) resolveWireConfigIDLocked(category, fallback string) string {
	if id := c.wireConfigIDs[category]; id != "" {
		return id
	}
	return fallback
}

// SessionConfigState returns the agent's config-option DESCRIPTIONS with the
// CURRENT value resolved from THIS session.
//
// The registry's ConfigOptionState is agent-scoped: it knows which options
// exist (ids, names, values, wire ids) but a "current" value is per session.
// Emitting the registry value as `config_update.currentValueId` is what made a
// mode picked in session B appear in session A's chip — and because
// config_update is not persisted (unlike mode_update), the wrong value looked
// transient: switching away and back reloaded the real one from the DB.
//
// Returns nil when the agent never advertised any config option.
func (c *ACPConn) SessionConfigState() *ConfigOptionState {
	base := GetAgentCapabilityRegistry().GetConfigState(c.AgentID())
	if base == nil {
		return nil
	}
	out := *base // shallow copy; Options is only read below
	out.CurrentID = ""
	// A ConfigOptionState carries a single current value, and agents on this
	// path advertise a single option (mode). Resolve it from that option's own
	// category so a future multi-option state cannot silently pick the wrong
	// session value.
	if len(base.Options) > 0 {
		category := base.Options[0].Category
		if category == "" {
			category = base.Options[0].ID
		}
		out.CurrentID = c.GetCurrentSelection(category)
	}
	return &out
}

// EmitSessionStateEvents emits mode_update, thinking_effort_update, and model_list_update
// WS events. Called on every stream start (new and resumed sessions) so the frontend
// always receives the current ACP state.
func (c *ACPConn) EmitSessionStateEvents(ch chan<- StreamEvent) {
	agentID := c.AgentID()
	reg := GetAgentCapabilityRegistry()

	if sel := reg.GetSelectState(agentID, "mode", c.GetCurrentSelection("mode")); sel != nil && !sel.IsEmpty() {
		if ms := sel.ToModeStateWithLevels(c.BackendID()); ms != nil {
			slog.Info("acp: emitting mode_update for new session", "current_mode", ms.CurrentModeID, "available", len(ms.AvailableModes))
			forwardACPEvent(ch, StreamEvent{Type: "mode_update", Mode: ms})
		}
	}

	// Thinking levels are per MODEL: resolve them for the model this session is
	// running. Emitting the agent-level list here is what made a session on
	// deepseek show glm's levels (and vice versa), depending on which session
	// had refreshed the registry last.
	if effort := reg.GetThinkingEffortStateForModel(agentID, c.GetCurrentModelID(), c.GetCurrentSelection("thought_level")); effort != nil {
		slog.Debug("acp: emitting thinking_effort_update for new session", "current", effort.CurrentID, "available", len(effort.AvailableLevels))
		forwardACPEvent(ch, StreamEvent{Type: "thinking_effort_update", ThinkingEffort: effort})
	}

	// Model list has a different structure (AgentModel with Default field), kept separate
	if modelListState := reg.GetModelListState(agentID, c.GetCurrentModelID()); modelListState != nil {
		slog.Debug("acp: emitting model_list_update for new session", "current", modelListState.CurrentModelID, "available", len(modelListState.Models))
		// Enriched so this channel ships the same resolved/CLI lists the other
		// model-state channels do — otherwise a bound provider's models would be
		// missing here while present everywhere else (issue #651).
		forwardACPEvent(ch, StreamEvent{Type: "model_list_update", ModelList: enrichModelList(c, modelListState)})
	}

	// Generic agent options (e.g. codex-acp's Fast mode) ride their own event:
	// config_update carries a single option and is already used for mode, so
	// piggy-backing a list onto it would change that payload's shape.
	//
	// Emitted even when the list is EMPTY, as long as the agent has advertised
	// options at some point: that is the "the current model no longer supports
	// it" signal, and without it a toggle would survive a model switch and
	// offer a choice the agent rejects.
	if c.HasExtraConfigOptions() {
		extras := c.GetExtraConfigOptions()
		slog.Debug("acp: emitting config_options_update", "count", len(extras))
		forwardACPEvent(ch, StreamEvent{Type: "config_options_update", ConfigOptions: extras})
	}
}

// EmitCommandsUpdate re-emits cached slash commands as a WS event.
func (c *ACPConn) EmitCommandsUpdate(ch chan<- StreamEvent) {
	agentID := c.AgentID()
	cmds := GetAgentCapabilityRegistry().GetCommands(agentID)
	if len(cmds) == 0 {
		if client := c.GetClient(); client != nil {
			clientCmds := client.GetCommandsAsInfo()
			if len(clientCmds) > 0 {
				cmds = clientCmds
				GetAgentCapabilityRegistry().UpdateCommands(agentID, cmds, c.CapabilityOrigin())
			}
		}
	}
	if len(cmds) == 0 {
		return
	}
	slog.Info("acp: re-emitting cached commands_update", "count", len(cmds), "source", func() string {
		if len(GetAgentCapabilityRegistry().GetCommands(agentID)) > 0 {
			return "registry"
		}
		return "client_fallback"
	}())
	forwardACPEvent(ch, StreamEvent{Type: "commands_update", Commands: cmds})
}

// ScheduleCommandsReEmit starts a timer that re-emits the commands_update event
// after the given delay. This allows time for CodeBuddy's plugin system to load
// and send an updated AvailableCommandsUpdate via ACP (issue #383).
// Returns a stop function that cancels the timer.
func (c *ACPConn) ScheduleCommandsReEmit(ch chan<- StreamEvent, delay time.Duration) func() {
	timer := time.AfterFunc(delay, func() {
		agentID := c.AgentID()
		cmds := GetAgentCapabilityRegistry().GetCommands(agentID)
		if len(cmds) == 0 {
			return
		}
		slog.Info("acp: delayed re-emitting commands_update (plugin race fix)", "agent", agentID, "count", len(cmds))
		forwardACPEvent(ch, StreamEvent{Type: "commands_update", Commands: cmds})
	})
	return func() { timer.Stop() }
}

// isACPPeerDisconnected checks whether the error is an ACP peer-disconnect error
// or a context deadline exceeded error from an ACP SDK timeout context.
// Deadline-exceeded errors from the ACP SDK are InternalError (-32603) with
// "context deadline exceeded" in the data — they indicate the agent process
// is unresponsive and should be treated the same as a disconnect for retry purposes.
//
// Exception: an Initialize timeout (acpInitTimeoutError) is NOT retryable and
// returns false. See the check at the top of the function.
func isACPPeerDisconnected(err error) bool {
	// An Initialize timeout is NOT a disconnect: the process never reached
	// readiness, and re-running the handshake would just repeat the same
	// 60s wait. Checked first because the wrapped SDK error's message
	// contains "context deadline exceeded", which the string heuristics
	// below would otherwise match. See acpInitTimeoutError.
	if isACPInitTimeout(err) || errors.Is(err, errBackgroundFollowup) {
		return false
	}
	// Direct context.DeadlineExceeded (not wrapped in RequestError)
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var reqErr *acp.RequestError
	if !errors.As(err, &reqErr) {
		return isPeerDisconnectMsg(err.Error()) || isACPDeadlineMsg(err.Error())
	}
	if reqErr.Code != -32603 {
		return false
	}
	if dataMap := acpErrorDataMap(reqErr.Data); dataMap != nil {
		if errMsg, ok := dataMap["error"].(string); ok && (isPeerDisconnectMsg(errMsg) || isACPDeadlineMsg(errMsg)) {
			return true
		}
	}
	return isPeerDisconnectMsg(reqErr.Error()) || isACPDeadlineMsg(reqErr.Error())
}

// isPeerDisconnectMsg checks whether an error message indicates the peer
// process died or the connection pipe broke.
func isPeerDisconnectMsg(msg string) bool {
	return strings.Contains(msg, "peer disconnected") ||
		strings.Contains(msg, "broken pipe")
}

// isACPDeadlineMsg checks whether an error message indicates a context
// deadline exceeded from an ACP SDK timeout context. This happens when
// Initialize, LoadSession, ResumeSession, SetSessionConfigOption, or other
// ACP RPCs time out — the ACP SDK converts context.DeadlineExceeded into
// InternalError (-32603) with "context deadline exceeded" in the data.
func isACPDeadlineMsg(msg string) bool {
	return strings.Contains(msg, "context deadline exceeded")
}

// isUnknownConfigOption checks whether the error indicates the agent doesn't
// recognize a config option.
func isUnknownConfigOption(err error) bool {
	var reqErr *acp.RequestError
	if !errors.As(err, &reqErr) {
		return strings.Contains(err.Error(), "Unknown config option")
	}
	if dataMap := acpErrorDataMap(reqErr.Data); dataMap != nil {
		if details, ok := dataMap["details"].(string); ok && strings.Contains(details, "Unknown config option") {
			return true
		}
	}
	return strings.Contains(reqErr.Error(), "Unknown config option")
}

// IsACPResourceNotFound checks whether the error indicates the ACP agent could
// not find the requested resource (specifically a session).
//
// ACP's "-32002 Resource not found" code is generic: it applies to any missing
// resource (a file, a tool, an MCP server), not just sessions. To avoid
// misreporting a load failure (e.g. a referenced file is missing) as "session
// gone", only the canonical session-scoped form is treated as a missing session:
//   - a RequestError with code -32002 whose message is "Resource not found", or
//   - a plain error whose text references the session resource directly.
func IsACPResourceNotFound(err error) bool {
	var reqErr *acp.RequestError
	if !errors.As(err, &reqErr) {
		// Plain (non-JSON-RPC) error: only treat it as session-not-found when the
		// message explicitly refers to the requested session.
		msg := strings.ToLower(err.Error())
		return strings.Contains(msg, "resource not found") && strings.Contains(msg, "session")
	}
	if reqErr.Code != -32002 {
		return false
	}
	// Canonical resource-not-found: message is exactly / contains "Resource not found".
	// Avoid matching internal errors (-32603) whose data happens to embed the phrase.
	return strings.Contains(strings.ToLower(reqErr.Message), "resource not found")
}

// isSessionGoneError reports whether the agent answered that it does not have
// this session at all (as opposed to failing to reach its session store).
//
// This is the difference between "the context still exists, we just could not
// get to it" and "the context is gone": only the second one may be followed by
// a fresh session. Agents express it in three shapes:
//
//   - -32002 "Resource not found" — the canonical ACP code, accepted under the
//     same message constraint as IsACPResourceNotFound (the code is generic, so
//     an agent reporting a missing file with it must not be read as a lost
//     session).
//   - -32602 "Invalid params: session not found" — what opencode's ACP server
//     answers for an id it no longer holds (issue #669). -32602 is a generic
//     "invalid params" code, so the message must also name the session; a
//     genuinely malformed request must NOT be read as a lost session.
//   - -32603 "Session ... not found" — a business error wrapped in the generic
//     internal-error code (measured on openclaw's bridge).
//
// Plain (non-JSON-RPC) errors are matched by explicit phrase only. They reach
// here through recoveryFailure's own wrappers ("... failed for session <id>:
// <cause>"), which ALWAYS contain the word "session" — so a loose
// session+not-found rule would read a wrapped "config file not found" as a lost
// session and throw the conversation away.
func isSessionGoneError(err error) bool {
	if err == nil {
		return false
	}
	var reqErr *acp.RequestError
	if !errors.As(err, &reqErr) {
		return containsSessionGonePhrase(strings.ToLower(err.Error()))
	}
	if reqErr.Code == -32002 {
		// The canonical wording (IsACPResourceNotFound) or an explicit
		// "Session <id> not found": some agents report a lost session with the
		// generic resource code and their own message.
		return IsACPResourceNotFound(err) || sessionSubjectNotFound(strings.ToLower(reqErr.Message))
	}
	if reqErr.Code != -32602 && reqErr.Code != -32603 {
		return false
	}
	// The agent's own message is not a wrapper, so a "session <id> not found"
	// form is safe to accept here (openclaw's bridge).
	if sessionSubjectNotFound(strings.ToLower(reqErr.Message)) {
		return true
	}
	// data carries details on some agents (CodeBuddy). It also echoes request
	// parameters, so only the explicit phrase counts there — not the looser
	// adjacency rule used for the message.
	if len(reqErr.Data) > 0 {
		return containsSessionGonePhrase(strings.ToLower(string(reqErr.Data)))
	}
	return false
}

// containsSessionGonePhrase reports whether text contains a phrase that makes
// the SESSION the missing subject. Deliberately a fixed phrase list rather than
// "session" + "not found": wrappers and echoed request parameters contain the
// word "session" regardless of what actually failed.
func containsSessionGonePhrase(text string) bool {
	for _, phrase := range []string{
		"session not found",
		"unknown session",
		"no such session",
		"session does not exist",
		"session no longer exists",
	} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

// sessionSubjectNotFound additionally accepts "session <id> not found" — how
// openclaw's bridge words it. The gap must be a single id-shaped token, so
// "session cwd /work not found" (a resource belonging to the session) is not
// read as "the session itself is gone".
//
// A missing backing store ("session store not found") IS accepted: the session
// cannot be loaded from it either way, which is what this classification is
// about.
func sessionSubjectNotFound(text string) bool {
	if containsSessionGonePhrase(text) {
		return true
	}
	search := 0
	for {
		i := strings.Index(text[search:], "session")
		if i < 0 {
			return false
		}
		i += search
		rest := text[i+len("session"):]
		if j := strings.Index(rest, "not found"); j >= 0 && j <= 64 && looksLikeSessionIDToken(rest[:j]) {
			return true
		}
		search = i + len("session")
	}
}

// looksLikeSessionIDToken reports whether gap is a single token that could be a
// session id (optionally quoted) rather than a phrase.
func looksLikeSessionIDToken(gap string) bool {
	t := strings.TrimSpace(gap)
	if t == "" || len(t) > 50 {
		return false
	}
	t = strings.Trim(t, "\"'\x60")
	return t != "" && !strings.ContainsAny(t, " \t/")
}

// buildPromptBlocks constructs ACP ContentBlock list from the chat request.
// If a system prompt should be injected, it's prepended as the first text block.
// Slash commands (e.g. /reload-plugins) are sent as-is — ACP agents detect
// commands by the leading "/" and will not recognize the command if it is
// prefixed with [System Instructions: ...] or other text.
//
// Attached images are NOT inlined here. Their paths stay in the text prompt
// (e.g. "[Current file: /abs/pic.png]" or "[User uploaded 1 file(s): ...]")
// and the agent reads them itself with its Read tool — the same path the CLI
// transport and CodeBuddy's native Read already use.
func (b *ACPBackend) buildPromptBlocks(req ChatRequest) []acp.ContentBlock {
	prompt := req.Prompt

	// Prepend fork context (fork session first message) so the AI has
	// conversation history from the parent session.
	//
	// A backend-native fork carries the text as a FALLBACK only: the happy path
	// resumed the agent's own forked session, and injecting the same history
	// again would duplicate it. applyFreshSessionResumeRule has already cleared
	// Resume when this turn fell back to a brand-new session, which is exactly
	// when the text is needed.
	if req.ForkContext != "" && (!req.ForkContextOnFreshSession || !req.Resume) {
		prompt = req.ForkContext + prompt
	}

	// Skip system prompt injection for slash commands — ACP agents
	// detect slash commands by the leading "/" and routing depends on it.
	if req.ShouldInjectSystemPrompt() && !IsACPSlashCommand(prompt) {
		prompt = fmt.Sprintf("[System Instructions: %s]\n\n%s", req.SystemPrompt, prompt)
	}

	return []acp.ContentBlock{acp.TextBlock(prompt)}
}

// IsACPSlashCommand checks if the text is an ACP slash command (e.g. /compact,
// /reload-plugins). ACP agents detect slash commands by the leading "/" and
// route them to CommandExecutor instead of the LLM. The regex matches the
// same pattern as CodeBuddy's isSlashCommand: /<letter>[<alphanumeric/hyphen>].
func IsACPSlashCommand(text string) bool {
	t := strings.TrimSpace(text)
	if len(t) < 2 || t[0] != '/' {
		return false
	}
	// Must start with /<letter> followed by alphanumeric or hyphen
	c := t[1]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
