package ai

import (
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"clawbench/internal/dbutil"
	"clawbench/internal/model"
)

// boolPtrVal returns the dereferenced bool value, or "<nil>" if nil.
func boolPtrVal(p *bool) string {
	if p == nil {
		return "<nil>"
	}
	if *p {
		return "true"
	}
	return "false"
}

// AgentCapability holds agent-level ACP capabilities that are shared
// across all sessions of the same agent. These are inherent to the
// agent binary (e.g., Claude's available modes: [ask, architect, code])
// and do not vary between sessions.
type AgentCapability struct {
	AvailableModes []ModeDef
	// AvailableThinkingEfforts is the last level list any model reported. It is
	// NO LONGER the display source and is not persisted (issue #637): levels
	// are per model (see ThinkingEffortsByModel), and showing this list is what
	// made two sessions on different models disagree. What remains is the
	// baseline for "did the list change?" (HasNewAvailableThinkingEfforts) and
	// the fallback used when validating an agent-level setting that has no
	// model yet.
	AvailableThinkingEfforts []ThinkingEffortDef
	// ThinkingEffortsByModel is the level list each MODEL advertised, keyed by
	// model id (issue #637). Some agents (OpenCode) report a different set per
	// model — glm-5.3: low/high/max/default, deepseek-v4-pro: high/max/default
	// — so the single AvailableThinkingEfforts list above cannot answer for a
	// session: it only remembers whichever model reported last, and every other
	// session would show that model's levels. Keyed by model, the same model
	// looks identical in every session and every entry point.
	//
	// An absent entry means this model's list has never been learned. There is
	// deliberately no fallback to AvailableThinkingEfforts (which would show
	// another model's levels); callers that must show something use the
	// backend's static list. The "" key holds the list of agents that advertise
	// levels without any model option (OpenClaw).
	ThinkingEffortsByModel map[string][]ThinkingEffortDef `json:"-"`
	AvailableModels        []model.AgentModel
	AvailableCommands      []AvailableCommandInfo
	// ExtraConfigOptionsByModel is the list of agent-declared generic config
	// options (codex's "Fast mode") each MODEL advertised, keyed by model id
	// (issue #746).
	//
	// Keyed by model rather than stored agent-wide on purpose: the agent only
	// advertises an option for models that support it, so an agent-wide list
	// would show the toggle in sessions running a model that cannot honor it.
	// Persisted so a NEW session can render the "advanced" tab before its first
	// message, which is impossible while the list lives only on a live
	// connection. The "" key holds options of agents that advertise them without
	// any model option.
	ExtraConfigOptionsByModel map[string][]ExtraConfigOption `json:"-"`
	ConfigOptionState         *ConfigOptionState
	LoadSession               *bool // AgentCapabilities.LoadSession from ACP Initialize (nil = not yet set)
	ListSessions              *bool // SessionCapabilities.List != nil from ACP Initialize (nil = not yet set)
	// DeleteSession is the ADVERTISED SessionCapabilities.Delete (nil = not yet
	// set). It is only half the answer — see DeleteSessionConfirmed.
	DeleteSession *bool
	// DeleteSessionConfirmed is whether session/delete actually WORKS, which is
	// not the same as being advertised (issue #707): CodeBuddy implements the
	// call but advertises no sessionCapabilities at all. It is learned by
	// sending one probe request after Initialize (confirmed=true) or by
	// listening to the agent, and is what deleteACPSession must gate on.
	//
	// A false from the probe only counts as an answer when DeleteSessionProbed
	// is set: "the agent answered method not found" (-32601) is a fact, while
	// "our request never reached it" (spawn failed, timeout) says nothing about
	// the agent and must not lock the feature off forever.
	DeleteSessionConfirmed *bool
	// DeleteSessionProbed marks that the probe produced an answer, so a probe
	// that could not reach the agent does not discard a previously known true.
	DeleteSessionProbed *bool
	// ForkSession is the ADVERTISED SessionCapabilities.Fork from ACP
	// Initialize (nil = not yet set). Only half the answer — see
	// ForkSessionConfirmed.
	ForkSession *bool
	// ForkSessionConfirmed is whether session/fork actually WORKS.
	//
	// Why it matters: a forked session keeps the parent's prompt prefix, so the
	// provider cache still applies and a replay of the conversation is nearly
	// free. An agent with no real fork forces ClawBench to re-inject history as
	// text (service/fork_context.go), paying full input price for every byte.
	// Callers deciding whether a background pass is cheap must gate on THIS
	// value, not on the advertisement: sessionCapabilities.fork is an UNSTABLE
	// field that agents omit while implementing the method, and others advertise
	// while answering -32601.
	//
	// A false from the probe only counts as an answer when ForkSessionProbed is
	// set: "the agent answered method not found" (-32601) is a fact, while "our
	// request never reached it" says nothing and must not lock the feature off.
	ForkSessionConfirmed *bool
	// ForkSessionProbed marks that the fork probe produced an answer.
	ForkSessionProbed *bool
	// McpHTTP / McpSSE are AgentCapabilities.McpCapabilities from ACP
	// Initialize. stdio is mandatory in the spec and never advertised, so it
	// has no flag. Sending http/sse to an agent that did not advertise them is
	// a HARD failure (codex-acp throws invalidRequest and session/new dies),
	// so unknown means "do not send".
	McpHTTP   *bool `json:"-"`
	McpSSE    *bool `json:"-"`
	UpdatedAt time.Time

	// AvailableOptions stores selectable options by category for categories
	// beyond the well-known ones (mode, thought_level, model). For well-known
	// categories, the legacy fields (AvailableModes, AvailableThinkingEfforts,
	// AvailableModels) remain the canonical source of truth.
	AvailableOptions map[string][]SelectOptionDef

	// Backend is the AI backend that reported this entry.
	//
	// One entry is one backend's answer to "what can you run": its model list,
	// modes and thinking levels are what THAT agent said over its handshake.
	// After the agent is switched to a different AI those answers describe an
	// agent that no longer exists, and serving them is what made a switched
	// agent show the previous backend's models. Reads compare this with the
	// agent's current backend (see capForRead), so a stale entry is
	// indistinguishable from "nothing recorded yet" no matter which path
	// forgot to clear it — including a delete followed by a re-scan, where the
	// id comes back.
	//
	// Stamped on every write; nothing new is persisted, because the agents row
	// already carries the backend column (LoadFromDB reads it back).
	Backend string `json:"-"`

	// refreshedInProcess marks whether this capability has already been
	// refreshed from the current agent process instance. Each agent process
	// should trigger exactly one full refresh (via ForceUpdate) when it first
	// establishes a session. Subsequent ResumeSession calls on the same
	// process instance skip the refresh. The marker is cleared when the
	// process dies (connection closed) so a new process triggers a fresh refresh.
	refreshedInProcess bool
}

// clone returns a deep copy that can be read WITHOUT holding the registry
// lock. persistAsync marshals the snapshot on a goroutine while other
// goroutines keep updating the live entry — sharing the pointer made the
// per-model map a fatal "concurrent map read and map write" (issue #637).
func (c *AgentCapability) clone() *AgentCapability {
	if c == nil {
		return nil
	}
	out := *c
	out.AvailableModes = append([]ModeDef(nil), c.AvailableModes...)
	out.AvailableThinkingEfforts = append([]ThinkingEffortDef(nil), c.AvailableThinkingEfforts...)
	if c.ThinkingEffortsByModel != nil {
		out.ThinkingEffortsByModel = make(map[string][]ThinkingEffortDef, len(c.ThinkingEffortsByModel))
		for modelID, levels := range c.ThinkingEffortsByModel {
			out.ThinkingEffortsByModel[modelID] = append([]ThinkingEffortDef(nil), levels...)
		}
	}
	out.AvailableModels = append([]model.AgentModel(nil), c.AvailableModels...)
	out.AvailableCommands = append([]AvailableCommandInfo(nil), c.AvailableCommands...)
	if c.ExtraConfigOptionsByModel != nil {
		out.ExtraConfigOptionsByModel = make(map[string][]ExtraConfigOption, len(c.ExtraConfigOptionsByModel))
		for modelID, extras := range c.ExtraConfigOptionsByModel {
			copied := make([]ExtraConfigOption, len(extras))
			for i, e := range extras {
				copied[i] = e
				if len(e.Values) > 0 {
					copied[i].Values = append([]ConfigOptionValue(nil), e.Values...)
				}
			}
			out.ExtraConfigOptionsByModel[modelID] = copied
		}
	}
	if c.ConfigOptionState != nil {
		cfg := *c.ConfigOptionState
		out.ConfigOptionState = &cfg
	}
	if c.AvailableOptions != nil {
		out.AvailableOptions = make(map[string][]SelectOptionDef, len(c.AvailableOptions))
		for k, v := range c.AvailableOptions {
			out.AvailableOptions[k] = append([]SelectOptionDef(nil), v...)
		}
	}
	return &out
}

// HasData returns true if the capability has any non-empty data.
//
//nolint:gocyclo // "has any data" is inherently one branch per probed field; splitting it only moves the count
func (c *AgentCapability) HasData() bool {
	return len(c.AvailableModes) > 0 ||
		len(c.AvailableThinkingEfforts) > 0 ||
		len(c.ThinkingEffortsByModel) > 0 ||
		len(c.AvailableModels) > 0 ||
		len(c.AvailableCommands) > 0 ||
		len(c.ExtraConfigOptionsByModel) > 0 ||
		c.ConfigOptionState != nil ||
		c.LoadSession != nil ||
		c.ListSessions != nil ||
		c.DeleteSession != nil ||
		c.DeleteSessionConfirmed != nil ||
		c.ForkSession != nil ||
		c.ForkSessionConfirmed != nil ||
		c.McpHTTP != nil ||
		c.McpSSE != nil ||
		len(c.AvailableOptions) > 0
}

// AgentCapabilityRegistry stores agent-level capabilities, keyed by agent ID.
// Thread-safe via sync.RWMutex. Capabilities are persisted to the agents
// table so they survive restarts without requiring prefetch.
type AgentCapabilityRegistry struct {
	mu   sync.RWMutex
	caps map[string]*AgentCapability // agentID -> capability

	// forgotten counts how many times each agent was forgotten in this process.
	//
	// It exists so an in-flight write cannot resurrect a deleted record: a probe
	// or a connection that was running when the agent was deleted (or switched)
	// still holds the entry it read before writing, and storing that answer would
	// hand the deleted backend's lists to whatever re-creates the same id next —
	// a re-scan restores the agent under the SAME id and backend, so nothing else
	// would notice. Writers read the generation before they start and pass it
	// back; a mismatch means "the record was dropped while you were away".
	forgotten map[string]uint64

	// persistMu serializes the background DB writes. Each update spawns a
	// goroutine, and without this an older snapshot could land last and drop a
	// newer entry — the per-model level map accumulates knowledge, so a lost
	// write is a lost model.
	persistMu sync.Mutex
}

// Global singleton
var (
	globalCapabilityRegistry     *AgentCapabilityRegistry
	globalCapabilityRegistryOnce sync.Once
)

// staticCapabilities holds option sets that are a property of the BACKEND, not
// of anything the backend reported at runtime. The built-in agent is the only
// user today: its modes and thinking levels are fixed by this build, so there
// is no handshake to learn them from.
//
// Keyed by backend id (not agent id) so a copied agent — new id, same backend —
// gets the same options without registering again.
var staticCapabilities sync.Map // backendID -> *AgentCapability

// RegisterStaticCapabilities publishes a backend's fixed option set. The value
// is treated as read-only by every reader: Get returns it without cloning.
func RegisterStaticCapabilities(backendID string, caps *AgentCapability) {
	if backendID == "" || caps == nil {
		return
	}
	staticCapabilities.Store(backendID, caps)
}

// staticCapabilitiesForAgent resolves the fixed option set for an agent by its
// backend. Returns nil when the agent is unknown or its backend registered none.
func staticCapabilitiesForAgent(agentID string) *AgentCapability {
	agent := model.GetAgent(agentID)
	if agent == nil || agent.Backend == "" {
		return nil
	}
	if v, ok := staticCapabilities.Load(agent.Backend); ok {
		if caps, isCaps := v.(*AgentCapability); isCaps {
			return caps
		}
	}
	return nil
}

// capabilityKey normalizes a capability-registry key.
//
// The registry is keyed by HARNESS id (one snapshot per AI harness instance:
// two agents on the same harness share one). Callers still pass an AGENT id
// almost everywhere, so every entry point maps an agent id to its harness id
// here. A key that is already a harness id (or unknown to both maps) passes
// through unchanged.
func capabilityKey(id string) string {
	if id == "" {
		return ""
	}
	if a := model.GetAgent(id); a != nil && a.HarnessID != "" {
		return a.HarnessID
	}
	return id
}

// GetAgentCapabilityRegistry returns the global AgentCapabilityRegistry singleton.
func GetAgentCapabilityRegistry() *AgentCapabilityRegistry {
	globalCapabilityRegistryOnce.Do(func() {
		globalCapabilityRegistry = &AgentCapabilityRegistry{
			caps: make(map[string]*AgentCapability),
		}
	})
	return globalCapabilityRegistry
}

// Get returns the capability for the given agent ID.
//
// A backend with a static option set answers even before it has reported
// anything at runtime, which is what makes the built-in agent's mode and
// thinking pickers appear on a fresh session. Returns nil if nothing is known.
func (r *AgentCapabilityRegistry) Get(agentID string) *AgentCapability {
	caps := r.capForRead(agentID)

	static := staticCapabilitiesForAgent(agentID)
	if caps == nil {
		return static
	}
	if static == nil {
		return caps
	}
	// A backend's fixed option set is a property of THIS BUILD, not something
	// runtime reporting can take away. The row restored by LoadFromDB is the
	// ACP-reported snapshot, and the built-in agent never reports any (it has no
	// handshake): an Update persisted the empty list, so the row comes back
	// saying "no modes" and used to REPLACE the static set entirely. GetModeState
	// then found nothing, answered nil, and /api/agents shipped no modeState — the
	// chat drawer's mode tab said "not available" and the mode could not be
	// changed. Fill in only what is missing; runtime data wins where it exists.
	if len(caps.AvailableModes) > 0 && len(caps.AvailableThinkingEfforts) > 0 {
		return caps
	}
	merged := caps.clone()
	if len(merged.AvailableModes) == 0 {
		merged.AvailableModes = append([]ModeDef(nil), static.AvailableModes...)
	}
	if len(merged.AvailableThinkingEfforts) == 0 {
		merged.AvailableThinkingEfforts = append([]ThinkingEffortDef(nil), static.AvailableThinkingEfforts...)
	}
	return merged
}

// ResetForTest forgets everything recorded for one agent id.
//
// Update/UpdateModels only MERGE (a list can be replaced, never removed), so a
// test that seeds runtime state has no way to put the registry back — the next
// test would see a model list it never wrote. Test-only; production never drops
// an agent's capability row (the agent row itself is deleted, not the cache).
func (r *AgentCapabilityRegistry) ResetForTest(agentID string) {
	key := capabilityKey(agentID)
	r.mu.Lock()
	delete(r.caps, key)
	r.mu.Unlock()
}

// Forget drops the recorded capability for the harness the given agent runs on.
//
// The registry is keyed by HARNESS (two agents on one harness share one
// snapshot), so "forget this agent's answer" means dropping what the whole
// harness recorded — but only while no OTHER agent still runs there: wiping the
// snapshot because one agent was deleted or switched would blank its siblings'
// model / mode / thinking pickers until a fresh probe lands.
//
// Callers that know the snapshot itself is wrong for everyone (the harness's
// spawn command changed) use ForgetHarness, which drops it unconditionally.
//
// The persisted columns are NOT touched here: a switch clears them in its own
// transaction and a delete removes the row, so the cache is the only thing
// that outlives them.
func (r *AgentCapabilityRegistry) Forget(agentID string) {
	if agentID == "" {
		return
	}
	key := capabilityKey(agentID)
	// The generation bump is unconditional even when the snapshot stays (a
	// sibling still runs on this harness): a report that was in flight when the
	// agent was switched would otherwise be written under the NEW harness's key
	// — its backend stamp still matches when both harnesses belong to the same
	// vendor. Dropping that one report costs a re-probe; storing it would show
	// the previous runtime's models.
	//
	// The bump lands on the AGENT's own id, not the harness key: a switch moves
	// one agent, and its siblings' in-flight probes are still valid. Writers read
	// their generation through Generation(agentID), which reads the same slot.
	r.bumpGeneration(agentID)
	r.forgetKey(key, !r.snapshotStillShared(key, agentID))
}

// ForgetHarness drops the recorded capability for one harness, whoever runs on
// it. Used when the harness's own ACP command changed: what the old program
// reported describes something that is no longer installed, for every agent.
func (r *AgentCapabilityRegistry) ForgetHarness(harnessID string) {
	if harnessID == "" {
		return
	}
	r.forgetKey(harnessID, true)
	// Every agent on the harness is affected, so their in-flight reports are
	// stale too. Bumped per agent (see Generation): a writer compares against
	// its own slot.
	for _, a := range model.GetAgentList() {
		if a != nil && a.HarnessID == harnessID {
			r.bumpGeneration(a.ID)
		}
	}
}

// bumpGeneration moves one forget counter without touching the recorded entry.
func (r *AgentCapabilityRegistry) bumpGeneration(id string) {
	if id == "" {
		return
	}
	r.mu.Lock()
	if r.forgotten == nil {
		r.forgotten = make(map[string]uint64)
	}
	r.forgotten[id]++
	r.mu.Unlock()
}

// forgetKey bumps the forget generation for key and, when drop is set, removes
// the recorded entry. The generation always moves so a report that was already
// in flight cannot resurrect (or land on) the entry.
func (r *AgentCapabilityRegistry) forgetKey(key string, drop bool) {
	r.mu.Lock()
	if drop {
		delete(r.caps, key)
	}
	if r.forgotten == nil {
		r.forgotten = make(map[string]uint64)
	}
	r.forgotten[key]++
	r.mu.Unlock()
}

// snapshotStillShared reports whether another agent still runs on the harness
// this key belongs to.
//
// A key that is not a harness id (a test fixture keyed by agent id, or an agent
// with no harness) has nothing shared about it and answers false.
func (r *AgentCapabilityRegistry) snapshotStillShared(key, exceptAgentID string) bool {
	if model.GetHarness(key) == nil {
		return false
	}
	for _, a := range model.GetAgentList() {
		if a != nil && a.ID != exceptAgentID && a.HarnessID == key {
			return true
		}
	}
	return false
}

// Generation returns the forget counter for an agent.
//
// A writer that reads this BEFORE it starts and passes it back to Update /
// ForceUpdate is discarded if the agent was forgotten in between: that is the
// in-flight answer from a runtime the user has already moved away from.
//
// Read from the AGENT's own slot: Forget bumps the agent that was switched or
// deleted (a sibling on the same harness keeps writing), and ForgetHarness
// bumps every agent on the harness. Reading the harness key instead would make
// one agent's switch discard a sibling's valid probe.
func (r *AgentCapabilityRegistry) Generation(agentID string) uint64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	// 1-based so a reader can never get the zero value that means "not checked"
	// — an agent that was never forgotten still has a generation to compare.
	return r.forgotten[agentID] + 1
}

// capForRead returns the recorded capability for agentID, but only when it was
// reported by the backend the agent runs on NOW.
//
// The agent lookup happens AFTER the registry lock is released on purpose: no
// registry method acquires a second lock while holding r.mu, so the order
// stays one-way (registry -> agents).
func (r *AgentCapabilityRegistry) capForRead(agentID string) *AgentCapability {
	if agentID == "" {
		return nil
	}
	key := capabilityKey(agentID)
	r.mu.RLock()
	agentCap, ok := r.caps[key]
	reported := ""
	if ok && agentCap != nil {
		reported = agentCap.Backend
	}
	r.mu.RUnlock()
	if !ok || agentCap == nil {
		return nil
	}
	current := backendIDOfAgent(agentID)
	// The agent is not in memory (deleted, or a fixture): there is nothing to
	// compare against, so the entry stands as recorded.
	if current == "" || stampMatches(reported, current) {
		return agentCap
	}
	return nil
}

// stampMatches reports whether a recorded stamp describes the backend an agent
// runs on now.
//
// An EMPTY stamp is "unknown": a row written before the agent was in memory, or
// a fixture. It is accepted, because nothing recorded claims otherwise — but it
// is never PRODUCED any more (every write stamps), so it cannot let a stale
// record through in production.
//
// The same predicate is used on the write side (see attributeWrite): an entry
// left behind by another backend is replaced rather than merged into.
func stampMatches(stamped, current string) bool {
	if stamped == "" {
		return true
	}
	return stamped == current
}

// CapabilityOrigin says where a report came from: the backend it describes, and
// the forget generation the writer saw when it started.
//
// Both close the same hole from different sides. A report that arrives AFTER
// the agent was switched to another AI (or deleted) is an in-flight answer from
// a runtime the user has already moved away from; storing it would resurrect
// the very lists the switch cleared, because the agent id is unchanged.
type CapabilityOrigin struct {
	// Backend is the AI that produced this report. Empty means "not stated" —
	// the agent's current backend is used, which is what every caller that has
	// no snapshot at hand means.
	Backend string
	// Generation is AgentCapabilityRegistry.Generation read BEFORE the report
	// was produced. Zero means "not checked" (no in-flight window to close).
	Generation uint64
}

// Update updates the capability for an agent and persists to DB.
// Only non-nil/non-empty fields are overwritten; others are preserved.
func (r *AgentCapabilityRegistry) Update(agentID string, agentCap *AgentCapability, from ...CapabilityOrigin) {
	if agentID == "" || agentCap == nil {
		return
	}
	origin := firstOrigin(from)
	reported, ok := r.attributeWrite(agentID, origin)
	if !ok {
		return
	}
	agentCap.Backend = reported
	key := capabilityKey(agentID)
	r.mu.Lock()
	if r.forgottenSince(agentID, origin.Generation) {
		r.mu.Unlock()
		slog.Debug("acp capability: dropping a report that outlived a forget",
			"agent", agentID, "reported", reported)
		return
	}
	existing, ok := r.caps[key]
	if !ok || existing == nil || !stampMatches(existing.Backend, reported) {
		r.caps[key] = agentCap
		r.mu.Unlock()
	} else {
		// Merged under the same lock the comparison was made in: releasing it
		// in between let another goroutine replace the entry with a different
		// backend's, and the merge would then write the old backend's fields
		// into it.
		r.mergeLocked(existing, agentCap)
		r.mu.Unlock()
	}
	r.persistAsync(agentID)
}

// attributeWrite decides which backend a write belongs to and whether it may be
// stored at all.
//
// Two things are compared: the backend the caller says it reported FROM, and the
// one the agent runs on now.
//
//   - Neither is known (the agent is not in memory — a fixture, or a unit test
//     with a bare connection): the write is stored with an empty stamp, which
//     reads accept as "unknown".
//   - Both are known and differ: this is an in-flight answer from a backend the
//     agent has LEFT. Storing it under the new backend's name would resurrect
//     the very lists the switch cleared, so it is dropped.
//   - Only the caller knows: that is the truth about who reported it, so it is
//     stamped as given. (The agent may be missing from memory right now — a
//     probe that ran while the roster was being rebuilt.)
//   - Only the agent knows: the caller had no snapshot at hand; attribute to the
//     agent's current backend, which is what every pre-existing call site means.
func (r *AgentCapabilityRegistry) attributeWrite(agentID string, origin CapabilityOrigin) (string, bool) {
	reported := origin.Backend
	current := backendIDOfAgent(agentID)
	switch {
	case reported == "" && current == "":
		return "", true
	case reported == "":
		return current, true
	case current == "":
		return reported, true
	case reported != current:
		slog.Debug("acp capability: dropping a report from a backend the agent no longer runs on",
			"agent", agentID, "reported", reported, "current", current)
		return "", false
	}
	return reported, true
}

// forgottenSince reports whether the agent was forgotten after the writer read
// its generation (0 means the writer did not read one — every pre-existing call
// site, which has no in-flight window to close).
//
// Compared against the AGENT's own slot, which is what Generation() hands out:
// a switch bumps only the agent that moved, so a sibling's in-flight probe on
// the same harness still lands.
func (r *AgentCapabilityRegistry) forgottenSince(agentID string, generation uint64) bool {
	if generation == 0 {
		return false
	}
	// Compared against the same 1-based value Generation() hands out (the caller
	// holds r.mu, so it cannot go through Generation()).
	return r.forgotten[agentID]+1 != generation
}

// firstOrigin returns the origin a caller passed, or the zero one when it
// omitted it (which means "the agent's current backend, no generation check").
func firstOrigin(from []CapabilityOrigin) CapabilityOrigin {
	if len(from) > 0 {
		return from[0]
	}
	return CapabilityOrigin{}
}

// mergeLocked overlays non-empty fields from src onto an existing capability.
// The caller must hold r.mu.
func (r *AgentCapabilityRegistry) mergeLocked(existing, src *AgentCapability) {
	if existing.Backend == "" {
		existing.Backend = src.Backend
	}

	if len(src.AvailableModes) > 0 {
		existing.AvailableModes = src.AvailableModes
	}
	if len(src.AvailableThinkingEfforts) > 0 {
		existing.AvailableThinkingEfforts = src.AvailableThinkingEfforts
	}
	if len(src.ThinkingEffortsByModel) > 0 {
		if existing.ThinkingEffortsByModel == nil {
			existing.ThinkingEffortsByModel = make(map[string][]ThinkingEffortDef, len(src.ThinkingEffortsByModel))
		}
		for modelID, levels := range src.ThinkingEffortsByModel {
			existing.ThinkingEffortsByModel[modelID] = levels
		}
	}
	if len(src.AvailableModels) > 0 {
		existing.AvailableModels = src.AvailableModels
	}
	if len(src.AvailableCommands) > 0 {
		existing.AvailableCommands = src.AvailableCommands
	}
	mergeExtraConfigOptionsByModel(existing, src.ExtraConfigOptionsByModel)
	if src.ConfigOptionState != nil {
		existing.ConfigOptionState = src.ConfigOptionState
	}
	overlayBool(&existing.LoadSession, src.LoadSession)
	overlayBool(&existing.ListSessions, src.ListSessions)
	overlayBool(&existing.DeleteSession, src.DeleteSession)
	overlayBool(&existing.DeleteSessionConfirmed, src.DeleteSessionConfirmed)
	overlayBool(&existing.DeleteSessionProbed, src.DeleteSessionProbed)
	overlayBool(&existing.ForkSession, src.ForkSession)
	overlayBool(&existing.ForkSessionConfirmed, src.ForkSessionConfirmed)
	overlayBool(&existing.ForkSessionProbed, src.ForkSessionProbed)
	overlayBool(&existing.McpHTTP, src.McpHTTP)
	overlayBool(&existing.McpSSE, src.McpSSE)
	if len(src.AvailableOptions) > 0 {
		if existing.AvailableOptions == nil {
			existing.AvailableOptions = make(map[string][]SelectOptionDef, len(src.AvailableOptions))
		}
		for k, v := range src.AvailableOptions {
			existing.AvailableOptions[k] = v
		}
	}
	existing.UpdatedAt = time.Now()
}

// mergeExtraConfigOptionsByModel overlays per-model option lists. An entry with
// an empty list is a real value ("this model offers none"), so the key is
// written even when the list is empty.
func mergeExtraConfigOptionsByModel(dst *AgentCapability, src map[string][]ExtraConfigOption) {
	if len(src) == 0 {
		return
	}
	if dst.ExtraConfigOptionsByModel == nil {
		dst.ExtraConfigOptionsByModel = make(map[string][]ExtraConfigOption, len(src))
	}
	for modelID, extras := range src {
		dst.ExtraConfigOptionsByModel[modelID] = extras
	}
}

// overlayBool copies src over *dst when src was actually reported.
//
// The tri-state is the point: nil means "the agent did not tell us", which must
// not erase a previously known value, while an explicit false is a real answer.
func overlayBool(dst **bool, src *bool) {
	if src != nil {
		*dst = src
	}
}

// UpdateModes updates only the available modes for an agent.
func (r *AgentCapabilityRegistry) UpdateModes(agentID string, modes []ModeDef, from ...CapabilityOrigin) {
	r.Update(agentID, &AgentCapability{AvailableModes: modes}, from...)
}

// UpdateThinkingEfforts updates only the available thinking effort levels.
func (r *AgentCapabilityRegistry) UpdateThinkingEfforts(agentID string, levels []ThinkingEffortDef, from ...CapabilityOrigin) {
	r.Update(agentID, &AgentCapability{AvailableThinkingEfforts: levels}, from...)
}

// UpdateThinkingEffortsForModel records the level list ONE model advertised
// (issue #637). Empty lists are ignored (they carry no information).
//
// An EMPTY model id is a legitimate key: some ACP agents advertise
// `thought_level` but no model option at all (OpenClaw), so their levels are
// agent-wide and are stored under "". Readers that have no model for the
// session use the same empty key.
func (r *AgentCapabilityRegistry) UpdateThinkingEffortsForModel(agentID, modelID string, levels []ThinkingEffortDef, from ...CapabilityOrigin) {
	if len(levels) == 0 {
		return
	}
	copied := make([]ThinkingEffortDef, len(levels))
	copy(copied, levels)
	r.Update(agentID, &AgentCapability{ThinkingEffortsByModel: map[string][]ThinkingEffortDef{modelID: copied}}, from...)
}

// ThinkingEffortsForModel returns the level list recorded for this model, if
// one was ever reported.
func (r *AgentCapabilityRegistry) ThinkingEffortsForModel(agentID, modelID string) ([]ThinkingEffortDef, bool) {
	agentCap := r.capForRead(agentID)
	var levels []ThinkingEffortDef
	if agentCap != nil {
		levels = agentCap.ThinkingEffortsByModel[modelID]
	}
	if len(levels) == 0 {
		return nil, false
	}
	out := make([]ThinkingEffortDef, len(levels))
	copy(out, levels)
	return out, true
}

// GetThinkingEffortStateForModel returns the thinking-level state for ONE
// model, or nil when that model's list has never been reported.
//
// There is deliberately NO fallback to the agent-level list (issue #637): that
// list only remembers whichever model reported last, so falling back would show
// a different model's levels — exactly the bug this scoping exists to remove.
// Callers that must show something anyway (the settings picker) use the
// backend's static level list instead.
func (r *AgentCapabilityRegistry) GetThinkingEffortStateForModel(agentID, modelID, currentID string) *ThinkingEffortState {
	levels, ok := r.ThinkingEffortsForModel(agentID, modelID)
	if !ok {
		// A backend with a fixed list (the built-in agent) has no per-model
		// entries to learn; its list is the answer for every model.
		if static := staticCapabilitiesForAgent(agentID); static != nil && len(static.AvailableThinkingEfforts) > 0 {
			levels = static.AvailableThinkingEfforts
			ok = true
		}
	}
	if !ok {
		return nil
	}
	state := &ThinkingEffortState{
		CurrentID:       currentID,
		AvailableLevels: WithEffortLevels(backendIDOfAgent(agentID), levels),
	}
	if base := r.GetThinkingEffortState(agentID, currentID); base != nil {
		state.ConfigID = base.ConfigID
	}
	return state
}

// UpdateModels updates only the available models.
func (r *AgentCapabilityRegistry) UpdateModels(agentID string, models []model.AgentModel, from ...CapabilityOrigin) {
	r.Update(agentID, &AgentCapability{AvailableModels: models}, from...)
}

// UpdateCommands updates only the available commands.
func (r *AgentCapabilityRegistry) UpdateCommands(agentID string, cmds []AvailableCommandInfo, from ...CapabilityOrigin) {
	r.Update(agentID, &AgentCapability{AvailableCommands: cmds}, from...)
}

// UpdateConfigState updates only the config option state.
func (r *AgentCapabilityRegistry) UpdateConfigState(agentID string, state *ConfigOptionState, from ...CapabilityOrigin) {
	r.Update(agentID, &AgentCapability{ConfigOptionState: state}, from...)
}

// UpdateLoadSession updates only the LoadSession capability flag.
func (r *AgentCapabilityRegistry) UpdateLoadSession(agentID string, val bool, from ...CapabilityOrigin) {
	r.Update(agentID, &AgentCapability{LoadSession: &val}, from...)
}

// UpdateListSessions updates only the ListSessions capability flag.
func (r *AgentCapabilityRegistry) UpdateListSessions(agentID string, val bool, from ...CapabilityOrigin) {
	r.Update(agentID, &AgentCapability{ListSessions: &val}, from...)
}

// UpdateDeleteSession updates the ADVERTISED DeleteSession capability flag.
func (r *AgentCapabilityRegistry) UpdateDeleteSession(agentID string, val bool, from ...CapabilityOrigin) {
	r.Update(agentID, &AgentCapability{DeleteSession: &val}, from...)
}

// RecordDeleteSessionProbe stores the outcome of the session/delete probe
// (issue #707). confirmed=true means the agent answered the request (it either
// executed it or refused it for a session-level reason), false means the method
// itself is unavailable (-32601). answered=false (our request never reached the
// agent) records nothing — it says nothing about the method.
//
// The CONFIRMED value, not the advertised one, is what GetDeleteSession gates
// on: CodeBuddy implements session/delete without advertising it.
func (r *AgentCapabilityRegistry) RecordDeleteSessionProbe(agentID string, confirmed, answered bool, from ...CapabilityOrigin) {
	if !answered {
		return
	}
	r.Update(agentID, &AgentCapability{DeleteSessionConfirmed: &confirmed, DeleteSessionProbed: &answered}, from...)
}

// UpdateMCPCapabilities updates only the advertised MCP transports.
//
// Called from Initialize. Unlike listSessions this is NOT carried through
// ForceUpdateIfNeeded from the registry on every first-session — the Initialize
// response is the authoritative source and it runs before that path, so the
// merge (not full replace) is what preserves it.
func (r *AgentCapabilityRegistry) UpdateMCPCapabilities(agentID string, http, sse bool, from ...CapabilityOrigin) {
	r.Update(agentID, &AgentCapability{McpHTTP: &http, McpSSE: &sse}, from...)
}

// carryAccumulatedCapabilities copies knowledge that accumulates across
// processes into next, which ForceUpdate replaces wholesale.
//
// Per-model level lists, per-model config option lists and the session/delete
// probe result are learned facts about the agent, not part of the handshake
// snapshot a new process reports. Dropping them on the first session of every
// process would make a restart forget every model but the one just used — and
// for config options that means the "advanced" tab disappears until each model
// runs a message again (issue #746).
func carryAccumulatedCapabilities(existing, next *AgentCapability) {
	if existing == nil || next == nil {
		return
	}
	if len(existing.ThinkingEffortsByModel) > 0 {
		merged := make(map[string][]ThinkingEffortDef, len(existing.ThinkingEffortsByModel))
		for modelID, levels := range existing.ThinkingEffortsByModel {
			merged[modelID] = levels
		}
		for modelID, levels := range next.ThinkingEffortsByModel {
			merged[modelID] = levels
		}
		next.ThinkingEffortsByModel = merged
	}
	if len(existing.ExtraConfigOptionsByModel) > 0 {
		merged := make(map[string][]ExtraConfigOption, len(existing.ExtraConfigOptionsByModel))
		for modelID, extras := range existing.ExtraConfigOptionsByModel {
			merged[modelID] = extras
		}
		for modelID, extras := range next.ExtraConfigOptionsByModel {
			merged[modelID] = extras
		}
		next.ExtraConfigOptionsByModel = merged
	}
	if next.DeleteSessionProbed == nil {
		next.DeleteSessionProbed = existing.DeleteSessionProbed
		next.DeleteSessionConfirmed = existing.DeleteSessionConfirmed
	}
	if next.ForkSessionProbed == nil {
		next.ForkSessionProbed = existing.ForkSessionProbed
		next.ForkSessionConfirmed = existing.ForkSessionConfirmed
	}
}

// ForceUpdate replaces all capability fields for an agent (full overwrite, not merge)
// and persists to DB asynchronously. Used when a new agent process establishes its
// first session — the ACP response is the authoritative source of truth.
// Returns true if the update was applied, false if skipped because the current
// process instance already refreshed this agent.
func (r *AgentCapabilityRegistry) ForceUpdate(agentID string, agentCap *AgentCapability, from ...CapabilityOrigin) bool {
	if agentID == "" || agentCap == nil {
		return false
	}
	origin := firstOrigin(from)
	reported, ok := r.attributeWrite(agentID, origin)
	if !ok {
		return false
	}
	agentCap.Backend = reported
	key := capabilityKey(agentID)
	r.mu.Lock()
	if r.forgottenSince(agentID, origin.Generation) {
		r.mu.Unlock()
		slog.Debug("acp capability: dropping a report that outlived a forget",
			"agent", agentID, "reported", reported)
		return false
	}
	existing, exists := r.caps[key]
	// An entry reported by a DIFFERENT backend is not "already refreshed" for
	// this one: the new backend has said nothing yet, so it must be allowed to
	// write — and it must not inherit the old backend's accumulated knowledge
	// (per-model level lists, probe results) either.
	if exists && existing != nil && !stampMatches(existing.Backend, reported) {
		existing = nil
	}
	if existing != nil && existing.refreshedInProcess {
		r.mu.Unlock()
		slog.Debug("acp capability: skipping ForceUpdate, already refreshed in this process", "agent", agentID)
		return false
	}
	agentCap.UpdatedAt = time.Now()
	agentCap.refreshedInProcess = true
	carryAccumulatedCapabilities(existing, agentCap)
	r.caps[key] = agentCap
	r.mu.Unlock()
	r.persistAsync(agentID)
	slog.Info("acp capability: ForceUpdate applied", "agent", agentID,
		"modes", len(agentCap.AvailableModes),
		"efforts", len(agentCap.AvailableThinkingEfforts),
		"models", len(agentCap.AvailableModels),
		"commands", len(agentCap.AvailableCommands),
		"loadSession", boolPtrVal(agentCap.LoadSession),
		"listSessions", boolPtrVal(agentCap.ListSessions))
	return true
}

// MarkStale clears the refreshedInProcess flag for an agent, indicating that
// the next ForceUpdate should be applied (e.g., after the agent process dies
// and a new one is spawned).
func (r *AgentCapabilityRegistry) MarkStale(agentID string) {
	key := capabilityKey(agentID)
	r.mu.Lock()
	defer r.mu.Unlock()
	existing, ok := r.caps[key]
	if ok && existing != nil {
		existing.refreshedInProcess = false
	}
}

// ForceUpdateIfNeeded extracts agent-level capabilities from a NewSession/ResumeSession
// response and calls ForceUpdate. This is the single entry point for full capability
// refresh — called once when an ACP connection first establishes a session.
// The update is synchronous on the registry but DB persistence is async.
func (r *AgentCapabilityRegistry) ForceUpdateIfNeeded(agentID string, modes []ModeDef, efforts []ThinkingEffortDef, models []model.AgentModel, cmds []AvailableCommandInfo, configState *ConfigOptionState, loadSession, listSessions, mcpHTTP, mcpSSE bool, from ...CapabilityOrigin) bool {
	return r.ForceUpdate(agentID, &AgentCapability{
		AvailableModes:           modes,
		AvailableThinkingEfforts: efforts,
		AvailableModels:          models,
		AvailableCommands:        cmds,
		ConfigOptionState:        configState,
		LoadSession:              &loadSession,
		ListSessions:             &listSessions,
		McpHTTP:                  &mcpHTTP,
		McpSSE:                   &mcpSSE,
	}, from...)
}

// GetModeState returns a ModeState combining agent-level available modes
// with the session-level current mode ID.
func (r *AgentCapabilityRegistry) GetModeState(agentID, currentModeID string) *ModeState {
	agentCap := r.Get(agentID)
	if agentCap == nil {
		return nil
	}
	if len(agentCap.AvailableModes) > 0 {
		current := currentModeID
		if current == "" {
			// The built-in agent has no session handshake to report its default,
			// so derive it from the tool grant. Without this every fresh session
			// would render the list with nothing selected.
			if a := model.GetAgent(agentID); a != nil && a.BuiltinBackend {
				current = a.EffectiveModeID()
			}
		}
		return &ModeState{
			CurrentModeID:  current,
			AvailableModes: WithModeLevels(backendIDOfAgent(agentID), agentCap.AvailableModes),
		}
	}
	// ACP v2 agents (like OpenCode) report modes via ConfigOptionState
	// with Category "mode" instead of the legacy Modes field.
	if ms := modeStateFromConfigState(agentCap.ConfigOptionState); ms != nil {
		if currentModeID != "" {
			ms.CurrentModeID = currentModeID
		}
		ms.AvailableModes = WithModeLevels(backendIDOfAgent(agentID), ms.AvailableModes)
		return ms
	}
	return nil
}

// backendIDOfAgent resolves the backend an agent runs on, for the level tables.
// An unknown agent answers "" — ModeLevel/EffortLevel then answer LevelUnknown
// for everything, which is the honest result.
func backendIDOfAgent(agentID string) string {
	if a := model.GetAgent(agentID); a != nil {
		return a.Backend
	}
	return ""
}

// GetThinkingEffortState returns a ThinkingEffortState combining agent-level
// available levels with the session-level current ID.
func (r *AgentCapabilityRegistry) GetThinkingEffortState(agentID, currentID string) *ThinkingEffortState {
	agentCap := r.Get(agentID)
	if agentCap == nil {
		return nil
	}
	if len(agentCap.AvailableThinkingEfforts) > 0 {
		return &ThinkingEffortState{
			CurrentID:       currentID,
			AvailableLevels: WithEffortLevels(backendIDOfAgent(agentID), agentCap.AvailableThinkingEfforts),
		}
	}
	// Fallback: ACP v2 agents may expose thinking effort via ConfigOptionState
	// with Category "thought_level" instead of the legacy ThinkingEfforts field.
	// Priority: session-level currentID (from user selection / PreApply) overrides
	// the ConfigOptionState's CurrentID (agent default). If currentID is empty,
	// the agent's reported default is used as-is.
	if es := thinkingEffortStateFromConfigState(agentCap.ConfigOptionState); es != nil {
		if currentID != "" {
			es.CurrentID = currentID
		}
		es.AvailableLevels = WithEffortLevels(backendIDOfAgent(agentID), es.AvailableLevels)
		return es
	}
	return nil
}

// GetModelListState returns a ModelListState combining agent-level available
// models with the session-level current model ID.
//
// Prices are attached here (issue #643) because this is the one place every
// model_list_update emit path funnels through — the per-turn re-emit, the
// reconnect replay and the HTTP endpoints. Attaching them at the emitters
// instead left whichever path was missed shipping an unpriced list, and the
// client rebuilds its picker from it, so the tags vanished mid-session.
//
// WithPrices returns a COPY, which is required: AvailableModels is persisted to
// agents.acp_available_models, and a price must never reach the database.
func (r *AgentCapabilityRegistry) GetModelListState(agentID, currentModelID string) *ModelListState {
	agentCap := r.capForRead(agentID)
	if agentCap == nil || len(agentCap.AvailableModels) == 0 {
		// An in-process backend never reports models over a handshake, so this
		// is its ONLY model list. Without it the picker was empty until the
		// first turn, and the chip had to guess. The answer depends only on the
		// agent's provider binding, so nothing needs caching here.
		return inProcessModelListState(agentID, currentModelID)
	}
	return &ModelListState{
		CurrentModelID: currentModelID,
		Models:         model.WithPrices(agentCap.AvailableModels),
	}
}

// HasConfirmedACPModels reports whether the ACP runtime has ever reported a
// model list for this agent — i.e. whether the model list is CONFIRMED by the
// agent rather than guessed by the separate CLI discovery pipeline.
//
// ACP has no "automatic model selection": the agent always reports a
// currentValue in its `category: "model"` config option, and the client either
// leaves it alone or sends session/set_config_option. So before the agent has
// spoken, any model list ClawBench shows is a CLI-side guess, and sending one
// as a set_config_option can select a model the agent cannot run.
//
// The data comes from the AgentCapabilityRegistry, written on the session/new
// handshake and persisted to agents.acp_available_models, so it stays true
// across restarts.
//
// An in-process backend (the built-in agent) counts as confirmed: it has no
// handshake to wait for, and its list comes from the provider the user bound
// themselves. Answering false there hid every one of its models behind the ACP
// "not reported yet" gate, which is what left the picker empty and the model
// chip on "Default" before the first message. It is safe to answer true for it:
// the gate exists to stop a GUESSED list (CLI discovery) from being sent as
// set_config_option over ACP, and an in-process agent has neither.
func HasConfirmedACPModels(agentID string) bool {
	return GetAgentCapabilityRegistry().GetModelListState(agentID, "") != nil
}

// GetCommands returns the available commands for an agent.
func (r *AgentCapabilityRegistry) GetCommands(agentID string) []AvailableCommandInfo {
	agentCap := r.capForRead(agentID)
	if agentCap == nil {
		return nil
	}
	return agentCap.AvailableCommands
}

// UpdateExtraConfigOptions records the generic config options ONE model
// advertised (issue #746).
//
// An EMPTY list is meaningful: the agent did list configOptions and this model
// offers none, so the model's entry is replaced by an empty slice and readers
// stop offering the tab for it (switching back to a model that has the option
// repopulates the entry).
func (r *AgentCapabilityRegistry) UpdateExtraConfigOptions(agentID, modelID string, extras []ExtraConfigOption, from ...CapabilityOrigin) {
	if agentID == "" {
		return
	}
	// The CURRENT value is deliberately cleared: the registry is shared by every
	// session of the agent, and it records what options exist, not which value a
	// session is on. Persisting the value made a NEW session display whatever the
	// last session happened to run (issue #746); the value comes from the
	// session's context_state or the per-model default instead.
	copied := make([]ExtraConfigOption, len(extras))
	for i, e := range extras {
		e.CurrentID = ""
		copied[i] = e
	}
	r.Update(agentID, &AgentCapability{
		ExtraConfigOptionsByModel: map[string][]ExtraConfigOption{modelID: copied},
	}, from...)
}

// GetExtraConfigOptions returns the generic config options recorded for this
// model, or nil when that model's list has never been learned.
//
// A non-nil empty slice means "learned, and this model offers none" — the same
// distinction GetExtraConfigOptions on a connection makes.
func (r *AgentCapabilityRegistry) GetExtraConfigOptions(agentID, modelID string) []ExtraConfigOption {
	agentCap := r.capForRead(agentID)
	if agentCap == nil {
		return nil
	}
	return agentCap.ExtraConfigOptionsByModel[modelID]
}

// GetConfigState returns the config option state for an agent.
func (r *AgentCapabilityRegistry) GetConfigState(agentID string) *ConfigOptionState {
	agentCap := r.capForRead(agentID)
	if agentCap == nil {
		return nil
	}
	return agentCap.ConfigOptionState
}

// GetLoadSession returns whether the agent supports LoadSession.
func (r *AgentCapabilityRegistry) GetLoadSession(agentID string) bool {
	agentCap := r.capForRead(agentID)
	return agentCap != nil && agentCap.LoadSession != nil && *agentCap.LoadSession
}

// GetListSessions returns whether the agent supports ListSessions.
func (r *AgentCapabilityRegistry) GetListSessions(agentID string) bool {
	agentCap := r.capForRead(agentID)
	return agentCap != nil && agentCap.ListSessions != nil && *agentCap.ListSessions
}

// GetMCPCapabilities returns the EFFECTIVE MCP transports for an agent: what it
// advertised in Initialize, supplemented by BackendSpec.ACPMCPHTTPUnadvertised
// for backends that accept HTTP MCP servers without advertising it.
//
// This is the single place that decides the effective value. Callers (session
// new/load/resume, the injector) must not OR the spec bit in themselves — two
// copies of the rule drift apart, and the comment that explains the risk lives
// here.
//
// stdio is not represented: the ACP spec makes it mandatory, so it needs no
// flag. A false value for http/sse means "not advertised", which must be read
// as "do not send" — those transports are optional and sending one the agent
// does not support fails the whole session/new. Only HTTP has a spec override;
// SSE stays purely advertisement-driven.
func (r *AgentCapabilityRegistry) GetMCPCapabilities(agentID string) model.MCPCapabilities {
	agentCap := r.capForRead(agentID)
	var caps model.MCPCapabilities
	if agentCap != nil {
		caps.HTTP = agentCap.McpHTTP != nil && *agentCap.McpHTTP
		caps.SSE = agentCap.McpSSE != nil && *agentCap.McpSSE
	}

	// The agent lookup happens AFTER releasing the registry lock on purpose: it
	// takes model.agentsMu, and no registry method acquires a second lock while
	// holding r.mu, so the order stays one-way (registry -> agents).
	if !caps.HTTP {
		if agent := model.GetAgent(agentID); agent != nil {
			if spec := model.FindSpecByBackend(agent.Backend); spec != nil && spec.ACPMCPHTTPUnadvertised {
				caps.HTTP = true
			}
		}
	}
	return caps
}

// DeleteSessionProbePending reports that the session/delete probe has not
// answered yet AND the agent never advertised the capability — i.e. a "no"
// right now may still become a "yes" once the probe lands (issue #707).
//
// False when the advertisement already said yes (nothing to wait for) and when
// the probe already answered.
func (r *AgentCapabilityRegistry) DeleteSessionProbePending(agentID string) bool {
	agentCap := r.capForRead(agentID)
	if agentCap == nil {
		return false
	}
	if agentCap.DeleteSessionProbed != nil && *agentCap.DeleteSessionProbed {
		return false
	}
	return agentCap.DeleteSession == nil || !*agentCap.DeleteSession
}

// GetDeleteSession returns whether the agent supports DeleteSession.
//
// It answers the PROBED fact first (issue #707): some agents implement
// session/delete without advertising it, so the Initialize advertisement alone
// is not the truth. Only when the probe never produced an answer does the
// advertised flag get used — that is the pre-probe state on a fresh install,
// where an agent that DOES advertise the capability must not lose it.
func (r *AgentCapabilityRegistry) GetDeleteSession(agentID string) bool {
	agentCap := r.capForRead(agentID)
	if agentCap == nil {
		return false
	}
	if agentCap.DeleteSessionProbed != nil && *agentCap.DeleteSessionProbed &&
		agentCap.DeleteSessionConfirmed != nil {
		return *agentCap.DeleteSessionConfirmed
	}
	return agentCap.DeleteSession != nil && *agentCap.DeleteSession
}

// GetDeleteSessionProbed reports whether the delete capability has been settled
// by an actual probe, as opposed to only advertised. The capability view needs
// to distinguish "known false" from "not measured yet".
func (r *AgentCapabilityRegistry) GetDeleteSessionProbed(agentID string) bool {
	agentCap := r.capForRead(agentID)
	if agentCap == nil {
		return false
	}
	return agentCap.DeleteSessionProbed != nil && *agentCap.DeleteSessionProbed
}

// UpdateForkSession updates the ADVERTISED SessionCapabilities.Fork flag.
func (r *AgentCapabilityRegistry) UpdateForkSession(agentID string, val bool, from ...CapabilityOrigin) {
	r.Update(agentID, &AgentCapability{ForkSession: &val}, from...)
}

// RecordForkSessionProbe stores the outcome of the session/fork probe.
// confirmed=true means the agent answered the request (it took the call and
// rejected the bogus session id, or forked); false means the method itself is
// unavailable (-32601). answered=false (our request never reached the agent)
// records nothing — it says nothing about the method.
//
// GetForkSession gates on the CONFIRMED value, not the advertisement: several
// agents implement session/fork without advertising the unstable
// sessionCapabilities.fork field.
func (r *AgentCapabilityRegistry) RecordForkSessionProbe(agentID string, confirmed, answered bool, from ...CapabilityOrigin) {
	if !answered {
		return
	}
	r.Update(agentID, &AgentCapability{ForkSessionConfirmed: &confirmed, ForkSessionProbed: &answered}, from...)
}

// GetForkSession returns whether the agent supports session/fork.
//
// Probed fact first, advertisement second — the same rule as GetDeleteSession.
// The advertisement is the pre-probe answer on a fresh install, where an agent
// that DOES advertise the capability must not lose it before the probe lands.
func (r *AgentCapabilityRegistry) GetForkSession(agentID string) bool {
	agentCap := r.capForRead(agentID)
	if agentCap == nil {
		return false
	}
	if agentCap.ForkSessionProbed != nil && *agentCap.ForkSessionProbed &&
		agentCap.ForkSessionConfirmed != nil {
		return *agentCap.ForkSessionConfirmed
	}
	return agentCap.ForkSession != nil && *agentCap.ForkSession
}

// GetForkSessionProbed reports whether the fork capability has been settled by
// an actual probe.
//
// It deliberately does NOT count an advertisement: the whole point of the probe
// is that sessionCapabilities.fork is unreliable in both directions (agents
// omit it while implementing the method, and others advertise without
// implementing it). Callers that must distinguish "known false" from "not
// measured yet" read this, not GetForkSession.
func (r *AgentCapabilityRegistry) GetForkSessionProbed(agentID string) bool {
	agentCap := r.capForRead(agentID)
	if agentCap == nil {
		return false
	}
	return agentCap.ForkSessionProbed != nil && *agentCap.ForkSessionProbed
}

// HasAvailableModes checks whether an agent has available modes in the registry.
func (r *AgentCapabilityRegistry) HasAvailableModes(agentID string) bool {
	agentCap := r.capForRead(agentID)
	return agentCap != nil && len(agentCap.AvailableModes) > 0
}

// IsModeAvailable checks whether a specific mode ID exists in the agent's
// available modes. Used to validate agent-reported mode changes.
// IsModelAvailable reports whether the agent advertised modelID in its own
// model list.
//
// Used to decide whether a stored model selection may be pushed over ACP. An
// agent's list is authoritative for what IT can run, but it is not the full set
// of models a session may legitimately be pinned to: Command Code with a BYOK
// provider pins the model in ~/.commandcode/config.json, and its ACP surface
// always advertises only the vendor's own catalog (availableModels(){return
// catalogModels()}), so the BYOK model never appears. Pushing a catalog model
// over that binding silently reroutes the request to the vendor gateway and
// fails with 401 — so an unlisted selection must be left alone, not "corrected".
//
// A registry with no entry for the agent (capabilities not yet extracted)
// returns false: callers must treat that as "unknown", not "unavailable".
func (r *AgentCapabilityRegistry) IsModelAvailable(agentID, modelID string) bool {
	agentCap := r.capForRead(agentID)
	if agentCap == nil {
		return false
	}
	for _, m := range agentCap.AvailableModels {
		if m.ID == modelID {
			return true
		}
	}
	return false
}

// HasModelList reports whether the agent's model list has been observed.
//
// Distinct from IsModelAvailable's false: "the agent has not reported its list
// yet" must not be treated as "this model is unavailable", or the first turn of
// every session would skip its model selection.
func (r *AgentCapabilityRegistry) HasModelList(agentID string) bool {
	agentCap := r.capForRead(agentID)
	if agentCap != nil && len(agentCap.AvailableModels) > 0 {
		return true
	}
	// An in-process backend's list is derived, never stored: asking the same
	// question of GetModelListState keeps "is there a list?" and "what is it?"
	// from disagreeing.
	return inProcessModelListState(agentID, "") != nil
}

func (r *AgentCapabilityRegistry) IsModeAvailable(agentID, modeID string) bool {
	agentCap := r.Get(agentID)
	if agentCap == nil {
		return false
	}
	for _, m := range agentCap.AvailableModes {
		if m.ID == modeID {
			return true
		}
	}
	return false
}

// HasNewAvailableModes returns true if the given modes list contains IDs
// not present in the registry's available modes for this agent.
func (r *AgentCapabilityRegistry) HasNewAvailableModes(agentID string, newModes []ModeDef) bool {
	agentCap := r.capForRead(agentID)
	if agentCap == nil || len(agentCap.AvailableModes) == 0 {
		return len(newModes) > 0
	}
	seen := make(map[string]struct{}, len(agentCap.AvailableModes))
	for _, m := range agentCap.AvailableModes {
		seen[m.ID] = struct{}{}
	}
	for _, m := range newModes {
		if _, found := seen[m.ID]; !found {
			return true
		}
	}
	return false
}

// HasNewAvailableThinkingEfforts reports whether the agent's available effort
// levels differ from the registry's — in EITHER direction.
//
// A shrinking list matters as much as a growing one (issue #552): OpenCode's
// levels are per model, and a narrower model's list can be a strict SUBSET of
// the previous one (glm-5.3 offers low/high/max/default, deepseek-v4-pro only
// high/max/default). Comparing "any new id?" alone would keep advertising the
// wider list, so a level the current model cannot run would look valid and be
// pushed on every turn, only to be rejected with -32602.
func (r *AgentCapabilityRegistry) HasNewAvailableThinkingEfforts(agentID string, newLevels []ThinkingEffortDef) bool {
	agentCap := r.capForRead(agentID)
	if agentCap == nil || len(agentCap.AvailableThinkingEfforts) == 0 {
		return len(newLevels) > 0
	}
	if len(agentCap.AvailableThinkingEfforts) != len(newLevels) {
		return true
	}
	existing := make(map[string]struct{}, len(agentCap.AvailableThinkingEfforts))
	for _, l := range agentCap.AvailableThinkingEfforts {
		existing[l.ID] = struct{}{}
	}
	for _, l := range newLevels {
		if _, found := existing[l.ID]; !found {
			return true
		}
	}
	return false
}

// HasNewAvailableModels returns true if the given models contain IDs
// not present in the registry.
func (r *AgentCapabilityRegistry) HasNewAvailableModels(agentID string, newModels []model.AgentModel) bool {
	agentCap := r.capForRead(agentID)
	if agentCap == nil || len(agentCap.AvailableModels) == 0 {
		return len(newModels) > 0
	}
	seen := make(map[string]struct{}, len(agentCap.AvailableModels))
	for _, m := range agentCap.AvailableModels {
		seen[m.ID] = struct{}{}
	}
	for _, m := range newModels {
		if _, found := seen[m.ID]; !found {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Generalized SelectState methods
// ---------------------------------------------------------------------------

// GetSelectState returns a SelectState for the given category, combining
// agent-level available options with the session-level current ID.
// Returns nil if no options are available for the category.
func (r *AgentCapabilityRegistry) GetSelectState(agentID, category, currentID string) *SelectState {
	agentCap := r.capForRead(agentID)
	if agentCap == nil {
		return nil
	}

	switch category {
	case "mode":
		ms := r.GetModeState(agentID, currentID)
		if ms == nil {
			return nil
		}
		sel := NewSelectStateFromMode(ms)
		return &sel
	case "thought_level":
		tes := r.GetThinkingEffortState(agentID, currentID)
		if tes == nil {
			return nil
		}
		sel := NewSelectStateFromThinkingEffort(tes)
		return &sel
	case "model":
		mls := r.GetModelListState(agentID, currentID)
		if mls == nil {
			return nil
		}
		sel := SelectState{
			CurrentID: mls.CurrentModelID,
			Category:  "model",
		}
		for _, m := range mls.Models {
			sel.Available = append(sel.Available, SelectOptionDef{ID: m.ID, Name: m.Name})
		}
		return &sel
	default:
		// Custom categories use AvailableOptions map
		opts, exists := agentCap.AvailableOptions[category]
		if !exists || len(opts) == 0 {
			return nil
		}
		sel := SelectState{
			CurrentID: currentID,
			Available: opts,
			Category:  category,
		}
		return &sel
	}
}

// GetAvailableOptions returns the available options for the given category.
// For well-known categories, it converts the legacy fields to SelectOptionDef.
// Returns nil if no options are available.
func (r *AgentCapabilityRegistry) GetAvailableOptions(agentID, category string) []SelectOptionDef {
	agentCap := r.capForRead(agentID)
	if agentCap == nil {
		return nil
	}

	switch category {
	case "mode":
		if len(agentCap.AvailableModes) == 0 {
			return nil
		}
		opts := make([]SelectOptionDef, len(agentCap.AvailableModes))
		for i, m := range agentCap.AvailableModes {
			opts[i] = SelectOptionDef{ID: m.ID, Name: m.Name}
		}
		return opts
	case "thought_level":
		if len(agentCap.AvailableThinkingEfforts) == 0 {
			return nil
		}
		opts := make([]SelectOptionDef, len(agentCap.AvailableThinkingEfforts))
		for i, l := range agentCap.AvailableThinkingEfforts {
			opts[i] = SelectOptionDef{ID: l.ID, Name: l.Name}
		}
		return opts
	case "model":
		if len(agentCap.AvailableModels) == 0 {
			return nil
		}
		opts := make([]SelectOptionDef, len(agentCap.AvailableModels))
		for i, m := range agentCap.AvailableModels {
			opts[i] = SelectOptionDef{ID: m.ID, Name: m.Name}
		}
		return opts
	default:
		return agentCap.AvailableOptions[category]
	}
}

// UpdateAvailableOptions updates the available options for the given category.
// For well-known categories, this delegates to the existing legacy methods.
// For other categories, it uses the AvailableOptions map.
func (r *AgentCapabilityRegistry) UpdateAvailableOptions(agentID, category string, opts []SelectOptionDef, from ...CapabilityOrigin) {
	switch category {
	case "mode":
		modes := make([]ModeDef, len(opts))
		for i, o := range opts {
			modes[i] = ModeDef{ID: o.ID, Name: o.Name}
		}
		r.UpdateModes(agentID, modes, from...)
	case "thought_level":
		levels := make([]ThinkingEffortDef, len(opts))
		for i, o := range opts {
			levels[i] = ThinkingEffortDef{ID: o.ID, Name: o.Name}
		}
		r.UpdateThinkingEfforts(agentID, levels, from...)
	case "model":
		models := make([]model.AgentModel, len(opts))
		for i, o := range opts {
			models[i] = model.AgentModel{ID: o.ID, Name: o.Name}
		}
		r.UpdateModels(agentID, models, from...)
	default:
		r.Update(agentID, &AgentCapability{
			AvailableOptions: map[string][]SelectOptionDef{category: opts},
		}, from...)
	}
}

// HasNewAvailableOptions returns true if the given options contain IDs
// not present in the registry for the given category.
func (r *AgentCapabilityRegistry) HasNewAvailableOptions(agentID, category string, newOpts []SelectOptionDef) bool {
	switch category {
	case "mode":
		modes := make([]ModeDef, len(newOpts))
		for i, o := range newOpts {
			modes[i] = ModeDef{ID: o.ID, Name: o.Name}
		}
		return r.HasNewAvailableModes(agentID, modes)
	case "thought_level":
		levels := make([]ThinkingEffortDef, len(newOpts))
		for i, o := range newOpts {
			levels[i] = ThinkingEffortDef{ID: o.ID, Name: o.Name}
		}
		return r.HasNewAvailableThinkingEfforts(agentID, levels)
	case "model":
		models := make([]model.AgentModel, len(newOpts))
		for i, o := range newOpts {
			models[i] = model.AgentModel{ID: o.ID, Name: o.Name}
		}
		return r.HasNewAvailableModels(agentID, models)
	default:
		// Custom categories
		agentCap := r.capForRead(agentID)
		if agentCap == nil || len(agentCap.AvailableOptions[category]) == 0 {
			return len(newOpts) > 0
		}
		existing := agentCap.AvailableOptions[category]
		seen := make(map[string]struct{}, len(existing))
		for _, o := range existing {
			seen[o.ID] = struct{}{}
		}
		for _, o := range newOpts {
			if _, found := seen[o.ID]; !found {
				return true
			}
		}
		return false
	}
}

// agentCapForRead returns the agent capability by ID under a read lock.
// Returns nil if not found.
func (r *AgentCapabilityRegistry) agentCapForRead(agentID string) *AgentCapability {
	return r.capForRead(agentID)
}

// IsOptionAvailable checks whether a specific option ID exists in the
// available options for the given category.
func (r *AgentCapabilityRegistry) IsOptionAvailable(agentID, category, optionID string) bool {
	switch category {
	case "mode":
		return r.IsModeAvailable(agentID, optionID)
	case "thought_level":
		agentCap := r.agentCapForRead(agentID)
		if agentCap == nil {
			return false
		}
		for _, l := range agentCap.AvailableThinkingEfforts {
			if l.ID == optionID {
				return true
			}
		}
		return false
	case "model":
		agentCap := r.agentCapForRead(agentID)
		if agentCap == nil {
			return false
		}
		for _, m := range agentCap.AvailableModels {
			if m.ID == optionID {
				return true
			}
		}
		return false
	default:
		agentCap := r.agentCapForRead(agentID)
		if agentCap == nil {
			return false
		}
		for _, o := range agentCap.AvailableOptions[category] {
			if o.ID == optionID {
				return true
			}
		}
		return false
	}
}

// ---------------------------------------------------------------------------
// DB Persistence
// ---------------------------------------------------------------------------

// dbHolder stores the DB reference for async persistence.
var dbHolder struct {
	mu sync.RWMutex
	db dbutil.Writer
}

// SetRegistryDB sets the database reference used for persistence.
// Called once during startup after InitDB.
func SetRegistryDB(db dbutil.Writer) {
	dbHolder.mu.Lock()
	defer dbHolder.mu.Unlock()
	dbHolder.db = db
}

func getRegistryDB() dbutil.Writer {
	dbHolder.mu.RLock()
	defer dbHolder.mu.RUnlock()
	return dbHolder.db
}

// persistAsync saves capabilities for a single agent to DB in a background goroutine.
func (r *AgentCapabilityRegistry) persistAsync(agentID string) {
	db := getRegistryDB()
	if db == nil {
		return
	}

	go func() {
		// Serialize writes and take the snapshot AT WRITE TIME: two rapid
		// updates spawn two goroutines, and an older snapshot landing last
		// would silently drop the newer entry. Cloning under r.mu also keeps
		// the marshal away from the live entry (a shared map here was a fatal
		// "concurrent map read and map write", issue #637).
		r.persistMu.Lock()
		defer r.persistMu.Unlock()

		key := capabilityKey(agentID)
		r.mu.RLock()
		agentCap := r.caps[key]
		var snapshot *AgentCapability
		if agentCap != nil {
			snapshot = agentCap.clone()
		}
		r.mu.RUnlock()
		if snapshot == nil {
			return
		}

		if err := r.saveToDB(db, key, snapshot); err != nil {
			slog.Warn("failed to persist harness capability to DB", "harness", key, "error", err)
		}
	}()
}

// saveToDB persists a capability snapshot to the HARNESS row (one snapshot per
// harness instance: two agents on the same harness share it).
func (r *AgentCapabilityRegistry) saveToDB(db dbutil.Writer, harnessID string, agentCap *AgentCapability) error {
	modesJSON, _ := json.Marshal(agentCap.AvailableModes)
	if string(modesJSON) == "null" {
		modesJSON = []byte("[]")
	}
	// Per-model level lists (issue #637). Persisted separately from the
	// agent-level list above so a restart keeps each model's own levels instead
	// of collapsing back to whichever model was seen last.
	effortsByModelJSON, _ := json.Marshal(agentCap.ThinkingEffortsByModel)
	if string(effortsByModelJSON) == "null" {
		effortsByModelJSON = []byte("{}")
	}
	cmdsJSON, _ := json.Marshal(agentCap.AvailableCommands)
	if string(cmdsJSON) == "null" {
		cmdsJSON = []byte("[]")
	}
	// Per-model generic config option lists (issue #746). Persisted so a new
	// session can render the "advanced" tab before its first message, which is
	// impossible while the list lives only on a live connection.
	extrasByModelJSON, _ := json.Marshal(agentCap.ExtraConfigOptionsByModel)
	if string(extrasByModelJSON) == "null" {
		extrasByModelJSON = []byte("{}")
	}
	// The ACP-reported model list is persisted so it survives a restart. Without
	// it the list lives only in memory and an agent's selectable models change
	// across a restart until a new ACP session repopulates the registry.
	modelsJSON, _ := json.Marshal(agentCap.AvailableModels)
	if string(modelsJSON) == "null" {
		modelsJSON = []byte("[]")
	}
	var configJSON string
	if agentCap.ConfigOptionState != nil {
		b, _ := json.Marshal(agentCap.ConfigOptionState)
		configJSON = string(b)
	}

	var loadSessionVal, listSessionsVal bool
	if agentCap.LoadSession != nil {
		loadSessionVal = *agentCap.LoadSession
	}
	if agentCap.ListSessions != nil {
		listSessionsVal = *agentCap.ListSessions
	}
	var mcpHTTPVal, mcpSSEVal bool
	if agentCap.McpHTTP != nil {
		mcpHTTPVal = *agentCap.McpHTTP
	}
	if agentCap.McpSSE != nil {
		mcpSSEVal = *agentCap.McpSSE
	}
	var deleteProbed, deleteConfirmed bool
	if agentCap.DeleteSessionProbed != nil {
		deleteProbed = *agentCap.DeleteSessionProbed
	}
	if agentCap.DeleteSessionConfirmed != nil {
		deleteConfirmed = *agentCap.DeleteSessionConfirmed
	}
	var forkProbed, forkConfirmed bool
	if agentCap.ForkSessionProbed != nil {
		forkProbed = *agentCap.ForkSessionProbed
	}
	if agentCap.ForkSessionConfirmed != nil {
		forkConfirmed = *agentCap.ForkSessionConfirmed
	}

	_, err := db.Exec(`
		UPDATE harnesses SET
			acp_available_modes = ?,
			acp_thinking_efforts_by_model = ?,
			acp_available_commands = ?,
			acp_available_models = ?,
			acp_extra_config_options = ?,
			acp_config_options = ?,
			acp_load_session = ?,
			acp_list_sessions = ?,
			acp_mcp_http = ?,
			acp_mcp_sse = ?,
			acp_delete_session_probed = ?,
			acp_delete_session_confirmed = ?,
			acp_fork_session_probed = ?,
			acp_fork_session_confirmed = ?,
			updated_at = CURRENT_TIMESTAMP
		WHERE id = ?`,
		string(modesJSON), string(effortsByModelJSON), string(cmdsJSON), string(modelsJSON), string(extrasByModelJSON), configJSON,
		loadSessionVal, listSessionsVal, mcpHTTPVal, mcpSSEVal,
		deleteProbed, deleteConfirmed, forkProbed, forkConfirmed, harnessID)
	return err
}

// LoadFromDB loads persisted capabilities from the agents table on startup.
//
// Deliberately NOT filtered by the retired `transport` column: it is derived
// from the agent's command and is never written for rows created after that
// retirement, so a fresh install has it empty for every agent. Filtering on it
// made this load a no-op on every new database — after a restart the drawer had
// no mode/model/thinking/advanced lists until a session ran, even though the
// columns were populated. Rows that carry nothing are dropped by the HasData
// gate below.
func (r *AgentCapabilityRegistry) LoadFromDB(db dbutil.Reader) {
	rows, err := db.Query(`
		SELECT id, vendor, acp_available_modes,
		       acp_thinking_efforts_by_model,
		       acp_available_commands, acp_available_models, acp_extra_config_options, acp_config_options,
		       acp_load_session, acp_list_sessions, acp_mcp_http, acp_mcp_sse,
		       acp_delete_session_probed, acp_delete_session_confirmed,
		       acp_fork_session_probed, acp_fork_session_confirmed
		FROM harnesses
	`)
	if err != nil {
		slog.Warn("failed to load agent capabilities from DB", "error", err)
		return
	}
	defer func() { _ = rows.Close() }()

	r.mu.Lock()
	defer r.mu.Unlock()

	for rows.Next() {
		var row capabilityRow
		if err := rows.Scan(&row.agentID, &row.backend, &row.modes, &row.effortsByModel, &row.commands,
			&row.models, &row.extrasByModel, &row.config, &row.loadSession, &row.listSessions,
			&row.mcpHTTP, &row.mcpSSE, &row.deleteProbed, &row.deleteConfirmed,
			&row.forkProbed, &row.forkConfirmed); err != nil {
			slog.Warn("failed to scan agent capability row", "error", err)
			continue
		}
		capability := row.toCapability()
		if !capability.HasData() {
			continue
		}
		r.caps[row.agentID] = capability
		slog.Info("loaded agent capability from DB",
			"agent", row.agentID,
			"modes", len(capability.AvailableModes),
			"efforts", len(capability.AvailableThinkingEfforts),
			"models", len(capability.AvailableModels),
			"commands", len(capability.AvailableCommands))
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		slog.Warn("agent capability rows error", "error", rowsErr)
	}
}

// capabilityRow is one raw agents row, with the JSON columns still as strings.
type capabilityRow struct {
	agentID string
	// backend is the agents.backend column: the AI that reported this row's
	// capability. Stamped onto the loaded entry so a row left behind by a
	// previous AI (the agent was switched while the server was down) is ignored
	// instead of being served as the new backend's answer.
	backend         string
	modes           string
	effortsByModel  string
	commands        string
	models          string
	extrasByModel   string
	config          string
	loadSession     bool
	listSessions    bool
	mcpHTTP         bool
	mcpSSE          bool
	deleteProbed    bool
	deleteConfirmed bool
	forkProbed      bool
	forkConfirmed   bool
}

// toCapability decodes the JSON columns. An unparseable column is skipped rather
// than failing the row: the other capability fields are still worth loading.
func (row *capabilityRow) toCapability() *AgentCapability {
	capability := &AgentCapability{
		Backend:                   row.backend,
		AvailableModes:            decodeJSONSlice[ModeDef](row.modes),
		ThinkingEffortsByModel:    decodeEffortsByModel(row.effortsByModel),
		AvailableCommands:         decodeJSONSlice[AvailableCommandInfo](row.commands),
		AvailableModels:           decodeJSONSlice[model.AgentModel](row.models),
		ExtraConfigOptionsByModel: decodeExtraConfigOptionsByModel(row.extrasByModel),
		LoadSession:               &row.loadSession,
		ListSessions:              &row.listSessions,
		McpHTTP:                   &row.mcpHTTP,
		McpSSE:                    &row.mcpSSE,
		DeleteSessionProbed:       &row.deleteProbed,
		DeleteSessionConfirmed:    &row.deleteConfirmed,
		ForkSessionProbed:         &row.forkProbed,
		ForkSessionConfirmed:      &row.forkConfirmed,
	}
	if row.config != "" {
		var config ConfigOptionState
		if err := json.Unmarshal([]byte(row.config), &config); err == nil {
			// Rows written before the current value became session-scoped may
			// carry one here. It belongs to whichever session happened to be
			// active at the time, so it must not come back as this agent's
			// current value (see ACPConn.SessionConfigState).
			config.CurrentID = ""
			capability.ConfigOptionState = &config
		}
	}
	capability.UpdatedAt = time.Now()
	return capability
}

// decodeJSONSlice unmarshals a JSON array column, returning nil for an empty or
// unparseable value.
func decodeJSONSlice[T any](raw string) []T {
	if raw == "" || raw == "[]" {
		return nil
	}
	var out []T
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

// decodeEffortsByModel decodes the per-model level map. An unparseable value
// yields nil (readers then fall back to the agent-level list) rather than
// failing the whole capability row.
func decodeEffortsByModel(raw string) map[string][]ThinkingEffortDef {
	if raw == "" || raw == "{}" || raw == "null" {
		return nil
	}
	var out map[string][]ThinkingEffortDef
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

// decodeExtraConfigOptionsByModel decodes the per-model generic config option
// lists (issue #746). An unparseable column yields nil, which reads as "never
// learned" — the tab then appears after the next session, not with a broken
// half-list.
func decodeExtraConfigOptionsByModel(raw string) map[string][]ExtraConfigOption {
	if raw == "" || raw == "{}" || raw == "null" {
		return nil
	}
	var out map[string][]ExtraConfigOption
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}
