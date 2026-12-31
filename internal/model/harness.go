package model

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"clawbench/internal/dbutil"
)

// Harness is one AI harness instance: a runnable AI on this machine, described
// by the vendor it belongs to, its ACP spawn command, whether the last scan
// found its CLI, and the capability snapshot its ACP handshake reported.
//
// Split out of Agent: before the split an agents row carried both the persona
// and every fact about the AI it runs on. Now the AI facts live here and the
// agent only points at this row (agents.harness_id).
//
// One vendor can have several harnesses: the scanner creates one default row
// per vendor whose CLI is on PATH (id = vendor id), and the user may add more
// with a different spawn command (id = <vendor>-<hex>).
type Harness struct {
	ID     string `json:"id"`
	Vendor string `json:"vendor"`
	Name   string `json:"name"`
	// AcpCommand is the instance's own ACP spawn command. Derived from the
	// vendor spec for a spec-backed harness; editable only for a user-defined
	// one (vendor == CustomACPBackend).
	AcpCommand string `json:"acpCommand,omitempty"`
	// Detected is whether the last scan found this vendor's CLI on this
	// machine. The settings page shows it as "已扫描到".
	Detected bool `json:"detected"`

	// Capability snapshot: copied from the agents rows by the harness split
	// migration, refreshed by a probe / model discovery afterwards.
	Models               []AgentModel `json:"models"`
	ModelsAutoDetected   bool         `json:"modelsAutoDetected"`
	ThinkingEffortLevels []string     `json:"thinkingEffortLevels"`

	// ACP capability bits. Same meaning as they had on the agent: an ACP
	// handshake answers them and they are persisted so a restart does not
	// forget them. Kept as raw JSON strings here because the capability
	// registry (internal/ai) is the package that owns their shape.
	ACPInitialized     bool   `json:"-"`
	ACPConfigOptions   string `json:"-"`
	ACPAvailableModes  string `json:"-"`
	ACPEffortsByModel  string `json:"-"`
	ACPAvailableCmds   string `json:"-"`
	ACPAvailableModels string `json:"-"`
	ACPExtraOptions    string `json:"-"`
	ACPMCPHTTP         int    `json:"-"`
	ACPMCPSession      int    `json:"-"`
	ACPLoadSession     int    `json:"-"`
	ACPListSessions    int    `json:"-"`
	ACPDeleteProbed    int    `json:"-"`
	ACPDeleteConfirmed int    `json:"-"`
	ACPForkProbed      int    `json:"-"`
	ACPForkConfirmed   int    `json:"-"`

	// ToolBudgets is the per-turn budget set for the built-in backend's tools
	// (rounds, tool calls, sub-agents, concurrency, per-command timeout).
	//
	// These live on the HARNESS, not on one agent: the concurrency cap is the
	// model endpoint's rate limit and the timeout is the machine's, so every
	// expert running on the same harness shares them. The capability switches
	// (fs.read / fs.write / exec) and the work-dir fence stay on the agent —
	// those are that expert's safety boundary (see model.ToolPolicy).
	ToolBudgets ToolBudgets `json:"toolBudgets"`

	// BasePrompt is the harness's override for the built-in agent's base prompt
	// (builtinRulesTemplate). Empty means the built-in default is used; a
	// non-empty value REPLACES it for every agent running on this harness.
	//
	// It lives on the harness because the base prompt describes what this AI
	// runtime is — the same reason the tool budgets do. Only the built-in
	// harness's engine actually reads it (external CLIs bring their own prompt),
	// so the settings page only offers the field on a builtinBackend harness.
	BasePrompt string `json:"basePrompt"`
}

// harnesses are the in-memory harness set. Read through the accessors below;
// they take harnessMu.
var (
	harnessMu   sync.RWMutex
	harnesses   map[string]*Harness
	harnessList []*Harness
)

// HarnessSetLoaded reports whether the in-memory harness set has been loaded.
func HarnessSetLoaded() bool {
	harnessMu.RLock()
	defer harnessMu.RUnlock()
	return harnesses != nil
}

// GetHarness returns the in-memory harness for an ID, or nil.
func GetHarness(id string) *Harness {
	if id == "" {
		return nil
	}
	harnessMu.RLock()
	defer harnessMu.RUnlock()
	return harnesses[id]
}

// GetHarnessList returns the ordered harness list (a copy of the slice).
func GetHarnessList() []*Harness {
	harnessMu.RLock()
	defer harnessMu.RUnlock()
	out := make([]*Harness, len(harnessList))
	copy(out, harnessList)
	return out
}

// ListHarnessesByVendor returns every harness of one vendor, in list order.
func ListHarnessesByVendor(vendor string) []*Harness {
	harnessMu.RLock()
	defer harnessMu.RUnlock()
	var out []*Harness
	for _, h := range harnessList {
		if h.Vendor == vendor {
			out = append(out, h)
		}
	}
	return out
}

// DefaultHarnessForVendor returns the harness a vendor name resolves to when a
// caller only knows the vendor (YAML agents, the scanner's insert): the first
// harness of that vendor in list order.
func DefaultHarnessForVendor(vendor string) *Harness {
	list := ListHarnessesByVendor(vendor)
	if len(list) == 0 {
		return nil
	}
	return list[0]
}

// HarnessNameTaken reports whether another harness already uses this name.
//
// The name is the only thing the user reads in the settings list and in every
// agent's "runs on" picker, so two identical rows are indistinguishable there.
// The comparison is on the trimmed name, which is what gets stored.
//
// Lives here rather than in the HTTP layer because harnesses are ALSO created
// outside it — the scanner, the YAML agent loader, a backend switch onto a new
// custom ACP command, a custom-ACP agent. A rule enforced only in the handlers
// let those paths mint a second "ACP" row.
func HarnessNameTaken(name, excludeID string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	for _, h := range GetHarnessList() {
		if h == nil || h.ID == excludeID {
			continue
		}
		if strings.TrimSpace(h.Name) == name {
			return true
		}
	}
	return false
}

// UniqueHarnessName returns name if no other harness uses it, else the first
// "name 2", "name 3", … that is free.
//
// For the paths that create a harness WITHOUT the user naming it (the scanner's
// default row, a backend switch, a YAML agent): refusing would be wrong there —
// the user did not ask for a name, they asked for that AI to work — but two
// identical rows would still be indistinguishable in every picker.
func UniqueHarnessName(name, excludeID string) string {
	name = strings.TrimSpace(name)
	if name == "" || !HarnessNameTaken(name, excludeID) {
		return name
	}
	for i := 2; i < 1000; i++ {
		candidate := fmt.Sprintf("%s %d", name, i)
		if !HarnessNameTaken(candidate, excludeID) {
			return candidate
		}
	}
	return name
}

// AddHarness inserts a harness into the map and the list.
func AddHarness(h *Harness) {
	if h == nil {
		return
	}
	harnessMu.Lock()
	defer harnessMu.Unlock()
	if harnesses == nil {
		harnesses = map[string]*Harness{}
	}
	harnesses[h.ID] = h
	harnessList = append(harnessList, h)
}

// UpdateHarness applies fn to a copy of the harness and publishes the copy
// (copy-on-write, same rationale as UpdateAgent: readers hold the pointer
// without a lock).
func UpdateHarness(id string, fn func(*Harness)) *Harness {
	if id == "" {
		return nil
	}
	updated := updateHarnessLocked(id, fn)
	if updated == nil {
		return nil
	}
	// Every agent pointing at this harness derives its AI-side fields from it
	// (see Agent.applyBackendDerived). Re-publish them so a snapshot change is
	// visible to all of them at once — that is what "two agents share one
	// snapshot" means in memory, not just in the table.
	//
	// Done AFTER releasing harnessMu on purpose: applyBackendDerived takes
	// harnessMu (read) while the agents lock is held, so taking the agents lock
	// under harnessMu would invert the order and could deadlock.
	rederiveAgentsForHarness(id)
	return updated
}

// updateHarnessLocked is the copy-on-write swap, with harnessMu held.
func updateHarnessLocked(id string, fn func(*Harness)) *Harness {
	harnessMu.Lock()
	defer harnessMu.Unlock()
	old, ok := harnesses[id]
	if !ok {
		return nil
	}
	updated := *old
	fn(&updated)
	harnesses[id] = &updated
	for i, h := range harnessList {
		if h.ID == id {
			harnessList[i] = &updated
			break
		}
	}
	return &updated
}

// rederiveAgentsForHarness re-publishes every agent that runs on this harness,
// so its derived capability fields follow the harness row.
//
// Copy-on-write, like UpdateAgent: a reader holding the old pointer keeps a
// consistent snapshot.
func rederiveAgentsForHarness(harnessID string) {
	if harnessID == "" {
		return
	}
	agentsMu.Lock()
	defer agentsMu.Unlock()
	for id, a := range Agents {
		if a == nil || a.HarnessID != harnessID {
			continue
		}
		updated := *a
		updated.applyBackendDerived()
		Agents[id] = &updated
		for i, l := range AgentList {
			if l != nil && l.ID == id {
				AgentList[i] = &updated
				break
			}
		}
	}
}

// DeleteHarness removes a harness from the map and the list.
func DeleteHarness(id string) {
	harnessMu.Lock()
	defer harnessMu.Unlock()
	delete(harnesses, id)
	out := make([]*Harness, 0, len(harnessList))
	for _, h := range harnessList {
		if h.ID != id {
			out = append(out, h)
		}
	}
	harnessList = out
}

// ReplaceHarnesses atomically swaps in a new harness set (the load path).
func ReplaceHarnesses(m map[string]*Harness, list []*Harness) {
	harnessMu.Lock()
	defer harnessMu.Unlock()
	harnesses = m
	harnessList = list
}

// LoadHarnessesIntoMemoryFromDB reads every harnesses row into memory.
func LoadHarnessesIntoMemoryFromDB(db dbutil.Reader) error {
	rows, err := db.Query(`
		SELECT id, vendor, name, acp_command, detected,
		       models, models_auto_detected, thinking_effort_levels,
		       acp_available_modes, acp_thinking_efforts_by_model,
		       acp_available_commands, acp_available_models, acp_initialized,
		       acp_config_options, acp_extra_config_options,
		       acp_mcp_http, acp_mcp_sse, acp_load_session, acp_list_sessions,
		       acp_delete_session_probed, acp_delete_session_confirmed,
		       acp_fork_session_probed, acp_fork_session_confirmed,
		       tool_budgets, base_prompt
		FROM harnesses ORDER BY id
	`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	var list []*Harness
	for rows.Next() {
		h := &Harness{}
		var modelsJSON, levelsJSON, budgetsJSON, basePrompt string
		var detected, autoDetected, initialized int
		if err := rows.Scan(&h.ID, &h.Vendor, &h.Name, &h.AcpCommand,
			&detected,
			&modelsJSON, &autoDetected, &levelsJSON,
			&h.ACPAvailableModes, &h.ACPEffortsByModel, &h.ACPAvailableCmds,
			&h.ACPAvailableModels, &initialized, &h.ACPConfigOptions, &h.ACPExtraOptions,
			&h.ACPMCPHTTP, &h.ACPMCPSession, &h.ACPLoadSession, &h.ACPListSessions,
			&h.ACPDeleteProbed, &h.ACPDeleteConfirmed, &h.ACPForkProbed, &h.ACPForkConfirmed,
			&budgetsJSON, &basePrompt); err != nil {
			slog.Warn("scan harness row failed", "error", err)
			continue
		}
		h.ToolBudgets = DecodeToolBudgets(budgetsJSON)
		h.BasePrompt = basePrompt
		h.Detected = detected == 1
		h.ModelsAutoDetected = autoDetected == 1
		h.ACPInitialized = initialized == 1
		if modelsJSON != "" && modelsJSON != "[]" && modelsJSON != "null" {
			var ms []AgentModel
			if err := json.Unmarshal([]byte(modelsJSON), &ms); err == nil {
				h.Models = ms
			}
		}
		if levelsJSON != "" && levelsJSON != "[]" && levelsJSON != "null" {
			var ls []string
			if err := json.Unmarshal([]byte(levelsJSON), &ls); err == nil {
				h.ThinkingEffortLevels = ls
			}
		}
		list = append(list, h)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	m := make(map[string]*Harness, len(list))
	for _, h := range list {
		m[h.ID] = h
	}
	ReplaceHarnesses(m, list)
	return nil
}

// SaveHarness writes a harness row (insert or replace by id).
func SaveHarness(db dbutil.Writer, h *Harness) error {
	modelsJSON, err := json.Marshal(WithoutPrices(h.Models))
	if err != nil {
		return err
	}
	if string(modelsJSON) == "null" {
		modelsJSON = []byte("[]")
	}
	levelsJSON, err := json.Marshal(h.ThinkingEffortLevels)
	if err != nil {
		return err
	}
	detected := 0
	if h.Detected {
		detected = 1
	}
	autoDetected := 0
	if h.ModelsAutoDetected {
		autoDetected = 1
	}
	init := 0
	if h.ACPInitialized {
		init = 1
	}
	budgetsJSON, err := EncodeToolBudgets(h.ToolBudgets)
	if err != nil {
		return err
	}

	_, err = db.Exec(`
		INSERT INTO harnesses (id, vendor, name, acp_command, detected,
			models, models_auto_detected, thinking_effort_levels,
			acp_available_modes, acp_thinking_efforts_by_model,
			acp_available_commands, acp_available_models, acp_initialized,
			acp_config_options, acp_extra_config_options,
			acp_mcp_http, acp_mcp_sse, acp_load_session, acp_list_sessions,
			acp_delete_session_probed, acp_delete_session_confirmed,
			acp_fork_session_probed, acp_fork_session_confirmed,
			tool_budgets, base_prompt)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			vendor = excluded.vendor,
			name = excluded.name,
			acp_command = excluded.acp_command,
			detected = excluded.detected,
			models = excluded.models,
			models_auto_detected = excluded.models_auto_detected,
			thinking_effort_levels = excluded.thinking_effort_levels,
			acp_available_modes = excluded.acp_available_modes,
			acp_thinking_efforts_by_model = excluded.acp_thinking_efforts_by_model,
			acp_available_commands = excluded.acp_available_commands,
			acp_available_models = excluded.acp_available_models,
			acp_initialized = excluded.acp_initialized,
			acp_config_options = excluded.acp_config_options,
			acp_extra_config_options = excluded.acp_extra_config_options,
			acp_mcp_http = excluded.acp_mcp_http,
			acp_mcp_sse = excluded.acp_mcp_sse,
			acp_load_session = excluded.acp_load_session,
			acp_list_sessions = excluded.acp_list_sessions,
			acp_delete_session_probed = excluded.acp_delete_session_probed,
			acp_delete_session_confirmed = excluded.acp_delete_session_confirmed,
			acp_fork_session_probed = excluded.acp_fork_session_probed,
			acp_fork_session_confirmed = excluded.acp_fork_session_confirmed,
			tool_budgets = excluded.tool_budgets,
			base_prompt = excluded.base_prompt,
			updated_at = CURRENT_TIMESTAMP`,
		h.ID, h.Vendor, h.Name, h.AcpCommand, detected,
		string(modelsJSON), autoDetected, string(levelsJSON),
		orJSON(h.ACPAvailableModes, "[]"), orJSON(h.ACPEffortsByModel, "{}"),
		orJSON(h.ACPAvailableCmds, "[]"), orJSON(h.ACPAvailableModels, "[]"), init,
		h.ACPConfigOptions, orJSON(h.ACPExtraOptions, "{}"),
		h.ACPMCPHTTP, h.ACPMCPSession, h.ACPLoadSession, h.ACPListSessions,
		h.ACPDeleteProbed, h.ACPDeleteConfirmed, h.ACPForkProbed, h.ACPForkConfirmed,
		budgetsJSON, h.BasePrompt)
	return err
}

func orJSON(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

// NewHarnessID mints an id for a user-created harness instance:
// "<vendor>-<8 hex>". Same shape as an agent copy id, and for the same reason:
// the suffix is random so two creations in the same millisecond cannot collide.
//
// The vendor is in the id so a log line or a URL says what kind of instance it
// is (a scanned default is just the vendor id, a user-created one carries the
// suffix).
func NewHarnessID(vendor string) string {
	if vendor == "" {
		vendor = CustomACPBackend
	}
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		panic("harness id: crypto/rand.Read failed: " + err.Error())
	}
	return vendor + "-" + hex.EncodeToString(b)
}

// NewCustomHarnessID mints an id for a user-defined custom-ACP harness. Kept
// as a named shorthand for the custom-ACP call sites.
func NewCustomHarnessID() string { return NewHarnessID(CustomACPBackend) }

// NewHarnessForSpec builds the default harness row a vendor gets when it is
// first scanned: id = the vendor id, the vendor spec supplies name and the
// default ACP command.
func NewHarnessForSpec(spec BackendSpec) *Harness {
	return &Harness{
		ID:     spec.ID,
		Vendor: spec.Backend,
		// The vendor's display name, made unique: a user-created instance of the
		// same vendor may already carry it (that row was added by hand before
		// the scanner ever created the default one).
		Name:       UniqueHarnessName(spec.Name, spec.ID),
		AcpCommand: spec.AcpCommand,
	}
}

// DeleteHarnessRow removes one harness row from the database.
//
// The caller is responsible for the in-memory set (DeleteHarness) and for
// refusing a harness that still has agents pointing at it: this only does the
// row delete.
func DeleteHarnessRow(db dbutil.Writer, id string) error {
	if id == "" {
		return nil
	}
	_, err := db.Exec("DELETE FROM harnesses WHERE id = ?", id)
	return err
}
