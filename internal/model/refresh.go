// Package model — unified agent + model refresh.
//
// There are two entry points, split by cost:
//
//	RefreshAgents(db, opts)                             → synchronous: CLI detection,
//	                                                      YAML agents, memory reload
//	StartModelDiscoveryAsync(db, withAgentsLock, done)  → asynchronous: model probes,
//	                                                      persist, memory reload, callback
//
// The split exists because the model probes fork each vendor's CLI: antigravity
// hangs for its full timeout (~16s) when logged out, and the serial total was
// measured at ~18s. Startup keeps only the synchronous half — roughly 0.1s,
// since CLI detection already runs in parallel — because default-agent selection
// and scheduler.LoadTasksFromDB run before the background half can finish, and
// the scheduler silently skips cron registration for a task whose agent is not
// yet known. RefreshAgents(SkipDiscovery: true) is what startup calls;
// StartModelDiscoveryAsync runs the probe half afterwards. The manual rescan
// endpoint still calls the full RefreshAgents (discovery included).
//
// History: this file replaced a five-step startup sequence
//
//	SyncDiscoverAgentsDB   → detect CLIs, insert new agents, sync acp_command
//	LoadYamlAgents         → insert agents from config/agents/*.yaml
//	SyncDiscoverModels     → probe every backend for its model list
//	MergeDiscoveredDataDB  → three passes of SQL, then a full memory reload
//	AsyncRefreshModelCache → probe every backend AGAIN in a goroutine
//
// whose steps each re-queried the database and reloaded global state, and which
// had two structural problems: two independent implementations of "load agents
// into memory and compose the system prompt", and the same discovery probes run
// twice per boot with neither run cached. The single reload path below still
// fixes the first. AsyncRefreshModelCache was removed for the second — running
// duplicate uncached probes — but that objection no longer holds: the
// discoveryCache (5-minute TTL) now dedupes probes, so the async pass reuses the
// work the synchronous path just did rather than paying for it twice.
package model

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"clawbench/internal/avatar"
	"clawbench/internal/dbutil"
	"gopkg.in/yaml.v3"
)

// RefreshOptions configures RefreshAgents.
type RefreshOptions struct {
	// ConfigDir is the directory holding an optional agents/ subdirectory of
	// YAML agent definitions. Empty disables YAML loading.
	ConfigDir string
	// SkipDiscovery leaves the model lists untouched and only re-runs CLI
	// detection. Used by callers that want agent presence refreshed without
	// paying for every backend probe.
	SkipDiscovery bool
	// DiscoveryBackends narrows step 3 to these backends. Nil means "every
	// registered source". A caller that caused exactly one backend to become
	// available (the install endpoint) uses this so the refresh triggers a
	// single CLI probe instead of forking all ~20 vendor CLIs (~18s serial,
	// while holding whatever lock the caller needs).
	DiscoveryBackends []string
}

// RefreshResult reports what a refresh changed. Callers log it; tests assert on it.
type RefreshResult struct {
	// PresentCLIs is the set of backends whose CLI was detected on PATH.
	PresentCLIs map[string]bool
	// DiscoveredModels is the freshly probed model list per backend.
	DiscoveredModels map[string][]AgentModel
	// InsertedAgents lists agent IDs created by this refresh (YAML-defined
	// agents and the built-in agent).
	InsertedAgents []string
	// InsertedHarnesses lists harness IDs created by this refresh's scan.
	InsertedHarnesses []string
	// CreatedDefaultAgents lists the agents created as the default expert of a
	// harness that this refresh just inserted (one per new harness, except the
	// built-in vendor, whose agent is InsertedAgents' built-in row). Callers
	// use it to tell the user "a default agent was created for X".
	CreatedDefaultAgents []string
	// ModelRefreshedBackends lists the backends whose discovered model list was
	// written to at least one agent row. Named for backends, not agent IDs,
	// because one probe covers every agent of that backend.
	ModelRefreshedBackends []string
	// LoadedAgents is the number of agents now in memory.
	LoadedAgents int
}

// RefreshAgents brings the agents table and the in-memory agent set in line with
// what is installed and what the backends report, then returns what changed.
//
// Order matters and is the reason this is one function rather than five:
//
//  1. Detect installed CLIs and insert agents for newly present backends. Must
//     precede discovery so a freshly installed backend gets its models in the
//     same pass.
//  2. Load YAML-defined agents, which are not in the backend registry and so are
//     never detected by step 1.
//  3. Probe each backend for its model list, and persist the result for agents
//     whose model list is auto-managed.
//  4. Reload from the database, which is the single source of truth for agent
//     configuration, and populate runtime-only fields.
//
// The database is authoritative: a refresh never overwrites a user-defined model
// list, a customized name, or a customized command.
func RefreshAgents(db dbutil.Writer, opts RefreshOptions) (*RefreshResult, error) {
	result := &RefreshResult{
		PresentCLIs:      make(map[string]bool),
		DiscoveredModels: make(map[string][]AgentModel),
	}

	// Load the harness set FIRST: the scan (step 1) and the YAML loader (step 2)
	// ask `UniqueHarnessName` whether a name is already taken, and that reads
	// the in-memory list. Without this it is empty at startup (memory is only
	// loaded at step 4), so the collision check would be a no-op on the one path
	// that runs at every boot.
	if err := LoadHarnessesIntoMemoryFromDB(db); err != nil {
		return result, err
	}

	// Step 1: CLI detection and harness insertion. A scan records what AI is on
	// this machine; it no longer creates agents for the vendors it finds (that
	// is an explicit user action now).
	//
	// The one exception is the BUILT-IN vendor: its agent is not something a
	// scan discovered, it is this product's own in-process agent, and three
	// background features address it by that id (/btw, the nightly
	// self-improvement pass, live notes). Without the row a fresh install has no
	// agent at all and those paths answer "the built-in agent is not installed".
	// A `spec.Builtin` vendor is therefore ensured to have its agent row, which
	// is what the pre-split scan did as well.
	present, insertedHarnesses, createdDefaults := detectAndInsertHarnesses(db)
	result.PresentCLIs = present
	result.InsertedHarnesses = insertedHarnesses
	result.CreatedDefaultAgents = createdDefaults
	result.InsertedAgents = append(result.InsertedAgents, ensureBuiltinAgents(db)...)

	// Step 2: YAML-defined agents.
	if opts.ConfigDir != "" {
		yamlInserted := LoadYamlAgents(db, opts.ConfigDir)
		result.InsertedAgents = append(result.InsertedAgents, yamlInserted...)
	}

	// Step 3: model discovery, persisted for auto-managed agents.
	if !opts.SkipDiscovery {
		var targets []string
		if opts.DiscoveryBackends != nil {
			targets = opts.DiscoveryBackends
		} else {
			targets = RegisteredModelSources()
		}
		discovered, updated := discoverAndPersistModels(db, targets)
		result.DiscoveredModels = discovered
		result.ModelRefreshedBackends = updated
	}

	// Step 3b: spec-derived thinking effort levels. These are not user-editable
	// (AgentPatch has no field for them), so the column should always mirror the
	// backend spec. Without this write a spec that gains a level would keep the
	// stale value in the DB, and the in-memory fallback below only fills an EMPTY
	// list — so the new level would never appear.
	syncThinkingEffortLevels(db)

	// Step 4: reload memory from the database.
	if err := LoadAgentsIntoMemoryFromDB(db); err != nil {
		return result, err
	}
	result.LoadedAgents = len(GetAgentList())

	slog.Info("agents refreshed",
		"present", len(result.PresentCLIs),
		"inserted", len(result.InsertedAgents),
		"models_updated", len(result.ModelRefreshedBackends),
		"total", result.LoadedAgents)
	return result, nil
}

// syncThinkingEffortLevels writes each harness's spec-declared thinking effort
// levels to the database. The values are derived, never user-set, so overwriting
// is safe.
func syncThinkingEffortLevels(db dbutil.Writer) {
	rows, err := db.Query("SELECT id, vendor FROM harnesses")
	if err != nil {
		slog.Warn("failed to query harnesses for thinking effort levels", "error", err)
		return
	}
	type ref struct{ id, vendor string }
	var refs []ref
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.id, &r.vendor); err == nil {
			refs = append(refs, r)
		}
	}
	_ = rows.Close()

	for _, r := range refs {
		spec := FindSpecByBackend(r.vendor)
		if spec == nil || len(spec.ThinkingEffortLevels) == 0 {
			continue
		}
		levelsJSON, err := json.Marshal(spec.ThinkingEffortLevels)
		if err != nil {
			continue
		}
		if _, err := db.Exec("UPDATE harnesses SET thinking_effort_levels = ? WHERE id = ?",
			string(levelsJSON), r.id); err != nil {
			slog.Warn("failed to update thinking_effort_levels", "id", r.id, "error", err)
		}
	}
}

// detectAndInsertHarnesses probes PATH for every registered vendor, inserts a
// default harness for each newly present one, and syncs spec-derived
// infrastructure fields (acp_command) on the vendor's existing harness rows.
//
// Every newly inserted harness (except the built-in vendor, whose agent is
// ensureBuiltinAgents' own row) gets a default agent created with it — see
// CreateDefaultAgentForHarness. Only the moment a harness is born creates one:
// an existing harness is never given a replacement if the user deleted its
// default agent.
//
// Returns the set of present vendors, the IDs of inserted harnesses, and the
// IDs of the default agents created for them.
func detectAndInsertHarnesses(db dbutil.Writer) (map[string]bool, []string, []string) {
	registry := GetBackendRegistry()
	presence := probeBackendPresence(registry)

	present := make(map[string]bool, len(registry))
	var inserted []string
	var createdAgents []string

	for i, spec := range registry {
		if presence[i] {
			present[spec.Backend] = true
		}
		if h, ok := syncOrInsertHarness(db, spec, presence[i]); ok {
			inserted = append(inserted, h.ID)
			if spec.Builtin {
				// The built-in vendor's agent is ensureBuiltinAgents' row, created
				// below with the spec's own id. A second default agent would make
				// the built-in harness carry two experts on a fresh install.
				continue
			}
			// The harness row is not in memory yet (the reload is step 4), so
			// create the default agent straight from the freshly built struct.
			if a, err := CreateDefaultAgentForHarness(db, h); err != nil {
				slog.Warn("failed to create default agent for new harness", "harness", h.ID, "error", err)
			} else {
				createdAgents = append(createdAgents, a.ID)
				slog.Info("auto-created default agent", "harness", h.ID, "agent", a.ID)
			}
		}
	}

	// Vendors with DB records but no registry entry (custom-acp, YAML-only) are
	// still "present" from the caller's perspective.
	rows, err := db.Query("SELECT DISTINCT vendor FROM harnesses")
	if err != nil {
		return present, inserted, createdAgents
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var vendor string
		if err := rows.Scan(&vendor); err == nil {
			present[vendor] = true
		}
	}
	return present, inserted, createdAgents
}

// probeBackendPresence checks PATH for every registered backend in parallel.
// Each check spawns a process, and the registry is large enough that serial
// probing would dominate startup.
func probeBackendPresence(registry []BackendSpec) []bool {
	presence := make([]bool, len(registry))
	var wg sync.WaitGroup
	for i, spec := range registry {
		wg.Add(1)
		go func(i int, spec BackendSpec) {
			defer wg.Done()
			presence[i] = VendorCLIPresent(spec)
		}(i, spec)
	}
	wg.Wait()
	return presence
}

// syncOrInsertHarness reconciles one vendor with the harnesses table: every
// existing harness of that vendor gets its `detected` flag rewritten and its
// spec-derived acp_command synced; a vendor with NO harness yet gets a default
// one when its CLI is on PATH. It reports the inserted harness, if any.
func syncOrInsertHarness(db dbutil.Writer, spec BackendSpec, present bool) (*Harness, bool) {
	detected := 0
	if present {
		detected = 1
	}
	// The `detected` flag is per harness row: every instance of this vendor
	// reflects whether the vendor's CLI was found.
	if _, err := db.Exec("UPDATE harnesses SET detected = ? WHERE vendor = ?", detected, spec.Backend); err != nil {
		slog.Warn("failed to update harness detected flag", "vendor", spec.Backend, "error", err)
		return nil, false
	}
	syncHarnessInfrastructure(db, spec)

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM harnesses WHERE vendor = ?", spec.Backend).Scan(&count); err != nil {
		slog.Warn("failed to query harnesses table", "vendor", spec.Backend, "error", err)
		return nil, false
	}
	if count > 0 || !present {
		return nil, false
	}

	h := NewHarnessForSpec(spec)
	h.Detected = present
	if err := SaveHarness(db, h); err != nil {
		slog.Warn("failed to insert discovered harness", "vendor", spec.ID, "error", err)
		return nil, false
	}
	slog.Info("auto-inserted harness", "vendor", spec.ID)
	return h, true
}

// ensureBuiltinAgents creates the agent row for every vendor whose spec says
// Builtin (today only the in-process ClawBench Agent).
//
// The built-in agent is NOT something a scan discovered: it is this product's
// own agent, implemented in-process, and three background paths address it by
// its id — /btw (internal/service/btw.go), the nightly self-improvement pass
// (internal/service/selfimprove_learner.go) and live notes
// (internal/livenotes). Scanning no longer creates agents for detected CLIs,
// but without this row a fresh install has NO agent at all and those paths
// answer "the built-in agent is not installed".
//
// Deliberately idempotent and only-if-absent: the row is created with the
// spec's own id, which is what BuiltinAgentID names. A user who deletes it gets
// it back on the next start, which is the documented contract of
// builtintask.BuiltinAgentID ("the agent row exists — it is auto-created on
// startup … or the user deleted it") and what the pre-split scan did. The
// user's off switch for the built-in agent is disabling it, not deleting it.
func ensureBuiltinAgents(db dbutil.Writer) []string {
	var inserted []string
	for _, spec := range GetBackendRegistry() {
		if !spec.Builtin {
			continue
		}
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM agents WHERE id = ?", spec.ID).Scan(&count); err != nil {
			slog.Warn("failed to probe builtin agent row", "id", spec.ID, "error", err)
			continue
		}
		if count > 0 {
			continue
		}
		// The harness the scanner just ensured for this vendor. Without one the
		// agent would point nowhere and derive no backend at all.
		//
		// Read from the table, not the in-memory set: the scanner wrote the row
		// in step 1 and memory is only reloaded at the end of this function.
		var harnessID string
		if err := db.QueryRow(
			"SELECT id FROM harnesses WHERE vendor = ? ORDER BY id ASC LIMIT 1",
			spec.Backend,
		).Scan(&harnessID); err != nil || harnessID == "" {
			slog.Warn("builtin agent skipped: no harness for vendor", "vendor", spec.Backend, "error", err)
			continue
		}
		agent := &Agent{
			ID:        spec.ID,
			Name:      spec.Name,
			Specialty: spec.Specialty,
			HarnessID: harnessID,
		}
		if err := saveAgentToDB(db, agent); err != nil {
			slog.Warn("failed to insert builtin agent", "id", spec.ID, "error", err)
			continue
		}
		inserted = append(inserted, agent.ID)
		slog.Info("auto-inserted builtin agent", "id", spec.ID)
	}
	return inserted
}

// CreateDefaultAgentForHarness creates the default agent for a harness that was
// just inserted (scan, install rescan, or the manual "add harness" endpoint).
//
// The agent is the minimum: a name (the harness display name, uniquified
// against existing agents and the user nickname), the harness reference, and an
// append sort_order. Everything else is the DDL default — the same shape the
// creation wizard produces with only a name filled in.
//
// Called ONLY at the moment the harness is born. An existing harness whose
// default agent the user deleted is never given a replacement (that is why the
// scan does not "ensure one per harness" the way ensureBuiltinAgents does).
func CreateDefaultAgentForHarness(db dbutil.Writer, h *Harness) (*Agent, error) {
	if h == nil || h.ID == "" {
		return nil, fmt.Errorf("create default agent: empty harness")
	}
	agent := &Agent{
		ID:        newDefaultAgentID(),
		Name:      uniqueDefaultAgentName(db, h.Name),
		HarnessID: h.ID,
		SortOrder: nextAgentSortOrderDB(db),
	}
	if err := saveAgentToDB(db, agent); err != nil {
		return nil, err
	}
	return agent, nil
}

// newDefaultAgentID mints "<agent>-<8hex>": the random suffix keeps two
// creations in the same millisecond apart (same shape as agentstore's copy ids).
func newDefaultAgentID() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		panic("default agent id: crypto/rand.Read failed: " + err.Error())
	}
	return "agent-" + hex.EncodeToString(b)
}

// uniqueDefaultAgentName returns name if no agent uses it and it is not the
// reserved user nickname, else the first "name 2", "name 3", … that is free.
func uniqueDefaultAgentName(db dbutil.Writer, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Agent"
	}
	taken := func(candidate string) bool {
		if candidate == userNicknameOrFallback() {
			return true
		}
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM agents WHERE name = ?", candidate).Scan(&count); err != nil {
			// Treat an unreadable table as "taken" so the write is not made
			// with a name that may collide.
			return true
		}
		return count > 0
	}
	if !taken(name) {
		return name
	}
	for i := 2; i < 1000; i++ {
		candidate := fmt.Sprintf("%s %d", name, i)
		if !taken(candidate) {
			return candidate
		}
	}
	return name
}

// userNicknameOrFallback mirrors agentstore's group user target: the trimmed
// configured nickname, else the shipped default. Duplicated here because
// agentstore imports model (not the other way round).
func userNicknameOrFallback() string {
	if n := strings.TrimSpace(UserNickname); n != "" {
		return n
	}
	return DefaultUserNickname
}

// nextAgentSortOrderDB returns one past the highest current agents.sort_order
// so a newly created default agent lands at the end of the list.
func nextAgentSortOrderDB(db dbutil.Writer) int {
	var maxOrder sql.NullInt64
	if err := db.QueryRow("SELECT MAX(sort_order) FROM agents").Scan(&maxOrder); err != nil || !maxOrder.Valid {
		return 0
	}
	return int(maxOrder.Int64) + 1
}

// syncHarnessInfrastructure updates the fields derived from a BackendSpec when
// they drift on the vendor's harness rows. User-defined commands (custom-acp)
// and renamed harnesses are left alone: this only touches acp_command, and only
// for vendor rows whose command is the spec's own.
func syncHarnessInfrastructure(db dbutil.Writer, spec BackendSpec) {
	if _, err := db.Exec(
		"UPDATE harnesses SET acp_command = ?, name = CASE WHEN name = '' THEN ? ELSE name END "+
			"WHERE vendor = ? AND acp_command <> ?",
		spec.AcpCommand, spec.Name, spec.Backend, spec.AcpCommand,
	); err != nil {
		slog.Warn("failed to sync harness infrastructure", "vendor", spec.Backend, "error", err)
	}
}

// maxConcurrentProbes 限制同时运行的探针数。每个 CLI 探针会 fork 一个进程
// （部分会拉 Node），14 个同时起会打爆启动期的 CPU/内存，所以有界并行。
const maxConcurrentProbes = 4

// discoverAndPersistModels probes every backend that has a model source and
// writes the result to the HARNESS rows whose model list is auto-managed.
//
// Two row shapes are written:
//
//   - models_auto_detected = 1 — discovery already owns this list, so refresh it.
//   - models_auto_detected = 0 with an EMPTY list — nobody has populated the row
//     yet (a backend detected in this same refresh, or a wizard-created agent
//     whose discovery never ran). Fill it and mark it auto-managed.
//
// A non-empty list with flag 0 is the user's own choice and is never touched.
// The empty-and-flag-0 case must be included: step 1 inserts agents with an empty
// list and no flag, so excluding it would leave every freshly installed backend
// with an empty model picker until a manual refresh.
//
// backends is the explicit probe target list (see RefreshOptions.DiscoveryBackends);
// a nil list means "every registered source".
func discoverAndPersistModels(db dbutil.Writer, backends []string) (map[string][]AgentModel, []string) {
	type probeResult struct {
		backend string
		models  []AgentModel
	}

	results := make([]probeResult, len(backends))
	sem := make(chan struct{}, maxConcurrentProbes)
	var wg sync.WaitGroup
	for i, backend := range backends {
		wg.Add(1)
		go func(i int, backend string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			// DiscoverModels 内部有 per-backend 探针锁 + TTL 缓存，
			// 并发调用不会重复探测同一 backend。
			results[i] = probeResult{backend: backend, models: DiscoverModels(backend)}
		}(i, backend)
	}
	wg.Wait()

	// 落库串行执行：探测阶段才需要并发，写库保持单 goroutine 以避免并发写同一个 *sql.DB。
	discovered := make(map[string][]AgentModel)
	var updated []string
	for _, r := range results {
		if len(r.models) == 0 {
			continue
		}
		discovered[r.backend] = r.models

		modelsJSON, err := json.Marshal(r.models)
		if err != nil {
			slog.Warn("failed to marshal discovered models", "backend", r.backend, "error", err)
			continue
		}
		res, err := db.Exec(
			`UPDATE harnesses SET models = ?, models_auto_detected = 1
			 WHERE vendor = ? AND (models_auto_detected = 1 OR models IS NULL OR models = '[]' OR models = 'null')`,
			string(modelsJSON), r.backend,
		)
		if err != nil {
			slog.Warn("failed to persist discovered models", "backend", r.backend, "error", err)
			continue
		}
		if n, err := res.RowsAffected(); err == nil && n > 0 {
			updated = append(updated, r.backend)
		}
	}
	return discovered, updated
}

// StartModelDiscoveryAsync 在后台探测每个 backend 的模型列表，落库后重载
// 内存，然后调用 onComplete（可为 nil）。它立刻返回，调用方不得假设模型在
// 返回时已可用。
//
// 存在的理由：探测会 fork 各家的 CLI，其中 antigravity 未登录时会挂满超时，
// 串行合计约 18s。把它移出启动关键路径后，服务可立即开始接受请求，模型列表
// 稍后到达。
//
// withAgentsLock 用于把内存重载与其它读写 Agents/AgentList 的调用方串行。
// 本包不能 import internal/handler（会形成 import cycle），所以由调用方注入
// ——生产环境传 handler.WithConfigLock；没有并发读者时（例如测试）传 nil，
// 此时直接重载。
//
// 调用方负责通知前端（本包不能 import internal/ws——ws 已 import 本包）。
// 必须在 RefreshAgents(SkipDiscovery: true) 之后调用，否则 CLI 探测与 agent
// 插入尚未完成，后台发现会写不到行。
func StartModelDiscoveryAsync(db dbutil.Writer, withAgentsLock func(func()), onComplete func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("async model discovery panicked", "panic", r)
			}
		}()

		discovered, updated := discoverAndPersistModels(db, RegisteredModelSources())
		slog.Info("async model discovery complete",
			"backends", len(discovered), "rows_updated", len(updated))

		// 重载内存，让模型选择器拿到新列表。LoadAgentsIntoMemoryFromDB 先建新
		// map 再原子替换，并发读者不会看到空集合（ISS-302）；但替换本身要与其他
		// 读写 Agents/AgentList 的调用方（HTTP handler 持 configMutex）串行，
		// 否则是数据竞争。锁由调用方注入——本包不能 import internal/handler。
		reload := func() {
			if err := LoadAgentsIntoMemoryFromDB(db); err != nil {
				slog.Error("async model discovery: memory reload failed", "error", err)
			}
		}
		if withAgentsLock != nil {
			withAgentsLock(reload)
		} else {
			reload()
		}

		if onComplete != nil {
			onComplete()
		}
	}()
}

// saveAgentToDB inserts a minimal agent record.
//
// It writes ONLY the agent's own columns. The capability snapshot (models,
// thinking effort levels, acp_command) belongs to the harness row now — see
// SaveHarness.
func saveAgentToDB(db dbutil.Writer, agent *Agent) error {
	autoApprove := 0
	if agent.AutoApprove {
		autoApprove = 1
	}
	disabled := 0
	if agent.Disabled {
		disabled = 1
	}
	// Store the checklist (picked / unpicked) only: a brand-new agent has no
	// explicit choices, which means "按默认表全部勾上".
	mcpServersJSON, err := json.Marshal(agent.MCPServers.Normalized())
	if err != nil {
		return err
	}
	// A newly discovered agent starts with NO tools. The built-in backend's
	// tools are ours, so granting them by default would hand every fresh agent
	// the ability to write files before the user has seen a single switch.
	toolPolicyJSON, err := EncodeToolPolicy(agent.ToolPolicy)
	if err != nil {
		return err
	}

	_, err = db.Exec(`INSERT INTO agents (id, name, specialty, harness_id,
		thinking_effort,
		preferred_mode, preferred_model, preferred_thinking_effort,
		custom_system_prompt, avatar, avatar_style, avatar_seed, sort_order,
		auto_approve, disabled, provider_id,
		mcp_servers, tool_policy, skip_project_context)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		agent.ID, agent.Name, agent.Specialty, agent.HarnessID,
		agent.ThinkingEffort, agent.PreferredMode, agent.PreferredModel, agent.PreferredThinkingEffort,
		agent.CustomSystemPrompt, agent.Avatar, agent.AvatarStyle, agent.AvatarSeed, agent.SortOrder,
		autoApprove, disabled, agent.ProviderID,
		string(mcpServersJSON), toolPolicyJSON, skipProjectContextArg(agent.SkipProjectContext))
	return err
}

// skipProjectContextArg binds the skip_project_context column as SQLite wants
// it (0/1). The service package has the same helper; this one exists because
// model cannot import service.
func skipProjectContextArg(skip bool) int {
	if skip {
		return 1
	}
	return 0
}

// yamlAgent represents an agent definition in config/agents/*.yaml.
type yamlAgent struct {
	ID                      string       `yaml:"id"`
	Name                    string       `yaml:"name"`
	Specialty               string       `yaml:"specialty"`
	Backend                 string       `yaml:"backend"`
	ThinkingEffort          string       `yaml:"thinking_effort"`
	ThinkingEffortLevels    []string     `yaml:"thinking_effort_levels"`
	PreferredMode           string       `yaml:"preferred_mode"`
	PreferredModel          string       `yaml:"preferred_model"`
	PreferredThinkingEffort string       `yaml:"preferred_thinking_effort"`
	CustomSystemPrompt      string       `yaml:"custom_system_prompt"`
	Avatar                  string       `yaml:"avatar"`
	AvatarStyle             string       `yaml:"avatar_style"`
	AvatarSeed              string       `yaml:"avatar_seed"`
	AcpCommand              string       `yaml:"acp_command"`
	Models                  []AgentModel `yaml:"models"`
	SortOrder               int          `yaml:"sort_order"`
}

// LoadYamlAgents reads <configDir>/agents/*.yaml and inserts agents that are not
// already in the database. This is the escape hatch for agents with no backend
// registry entry (for example the acp-mock used by E2E tests).
//
// Existing records are never overwritten: YAML is a bootstrap, not a sync source.
// Returns the IDs of inserted agents.
func LoadYamlAgents(db dbutil.Writer, configDir string) []string { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	agentsDir := filepath.Join(configDir, "agents")
	entries, err := os.ReadDir(agentsDir)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("failed to read agents config dir", "path", agentsDir, "error", err)
		}
		return nil
	}

	var inserted []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(agentsDir, entry.Name()))
		if err != nil {
			slog.Warn("failed to read agent yaml", "file", entry.Name(), "error", err)
			continue
		}

		var ya yamlAgent
		if err = yaml.Unmarshal(data, &ya); err != nil {
			slog.Warn("failed to parse agent yaml", "file", entry.Name(), "error", err)
			continue
		}
		if ya.ID == "" || ya.Backend == "" {
			slog.Warn("agent yaml missing id or backend", "file", entry.Name())
			continue
		}
		// YAML is a write path like the HTTP PATCH: a malformed avatar must not
		// enter the table just because it came from a file. Skip the whole agent
		// rather than silently dropping one field.
		if ya.Avatar != "" && !avatar.Validate([]byte(ya.Avatar)) {
			slog.Warn("agent yaml has an invalid avatar; skipping", "id", ya.ID, "file", entry.Name())
			continue
		}

		var count int
		if err = db.QueryRow("SELECT COUNT(*) FROM agents WHERE id = ?", ya.ID).Scan(&count); err != nil {
			slog.Warn("failed to query agents table", "id", ya.ID, "error", err)
			continue
		}
		if count > 0 {
			continue
		}

		// YAML names a VENDOR (it predates harness instances). Resolve it to
		// that vendor's harness, creating a default one when the vendor has
		// none yet — the YAML escape hatch is for agents whose backend has no
		// registry entry (e.g. the acp-mock used by E2E tests).
		harnessID, err := ensureHarnessForVendor(db, ya.Backend, ya.AcpCommand, ya.Name, ya.Models)
		if err != nil {
			slog.Warn("failed to ensure harness for yaml agent", "id", ya.ID, "backend", ya.Backend, "error", err)
			continue
		}

		agent := &Agent{
			ID:                      ya.ID,
			Name:                    ya.Name,
			Specialty:               ya.Specialty,
			HarnessID:               harnessID,
			ThinkingEffort:          ya.ThinkingEffort,
			PreferredMode:           ya.PreferredMode,
			PreferredModel:          ya.PreferredModel,
			PreferredThinkingEffort: ya.PreferredThinkingEffort,
			CustomSystemPrompt:      ya.CustomSystemPrompt,
			Avatar:                  ya.Avatar,
			AvatarStyle:             ya.AvatarStyle,
			AvatarSeed:              ya.AvatarSeed,
			SortOrder:               ya.SortOrder,
		}
		if err := saveAgentToDB(db, agent); err != nil {
			slog.Warn("failed to insert yaml agent", "id", ya.ID, "error", err)
			continue
		}
		inserted = append(inserted, agent.ID)
		slog.Info("loaded agent from yaml config", "id", ya.ID, "file", entry.Name())
	}
	return inserted
}

// ensureHarnessForVendor resolves a vendor name to a harness ID, creating a
// default harness row when the vendor has none yet. The YAML fields that
// describe the AI (acp_command, models) land on that harness, since they are no
// longer the agent's own columns.
func ensureHarnessForVendor(db dbutil.Writer, vendor, acpCommand, name string, models []AgentModel) (string, error) {
	if h := DefaultHarnessForVendor(vendor); h != nil {
		return h.ID, nil
	}
	spec := FindSpecByBackend(vendor)
	h := &Harness{
		ID:         vendor,
		Vendor:     vendor,
		Name:       name,
		AcpCommand: acpCommand,
		Models:     models,
		// A YAML agent that declares no models is opting into discovery.
		ModelsAutoDetected: len(models) == 0,
	}
	if spec != nil {
		if h.Name == "" {
			h.Name = spec.Name
		}
		if h.AcpCommand == "" {
			h.AcpCommand = spec.AcpCommand
		}
	}
	// A YAML agent names a vendor, not an instance: the row it gets is the
	// vendor's default one, and a second vendor row must not collide with an
	// existing name in the pickers.
	h.Name = UniqueHarnessName(h.Name, h.ID)
	if err := SaveHarness(db, h); err != nil {
		return "", err
	}
	AddHarness(h)
	return h.ID, nil
}

// LoadAgentsIntoMemoryFromDB loads agents from the database into the global
// Agents map and AgentList, then populates the runtime-only fields that are not
// persisted: CanRefreshModels, SupportsMidTurn, ThinkingEffortLevels
// and the composed SystemPrompt.
//
// The new map is built completely before assignment so a concurrent reader never
// observes an empty agent set (ISS-302).
func LoadAgentsIntoMemoryFromDB(db dbutil.Reader) error {
	// Harnesses first: applyBackendDerived copies each agent's capability
	// snapshot (models, acp_command, thinking levels, ACP probe bits) out of
	// its harness row, so the harness set must be current before the agents.
	if err := LoadHarnessesIntoMemoryFromDB(db); err != nil {
		return err
	}
	agents, err := loadAgentsFromDBRows(db)
	if err != nil {
		return err
	}
	// Order by the user's manual sort_order, falling back to ID as a stable
	// tiebreak. Every agent starts at sort_order 0, so the ID tiebreak keeps
	// the initial order identical to before this field was honored; once the
	// user drags rows in the settings page, that order becomes authoritative
	// for AgentList — and thus for every in-memory consumer (agent pickers,
	// the AgentList[0] default fallback).
	SortAgentsByOrder(agents)

	newAgentsMap := make(map[string]*Agent, len(agents))

	for _, agent := range agents {
		agent.applyBackendDerived()
		newAgentsMap[agent.ID] = agent
	}

	ReplaceAgents(newAgentsMap, agents)
	return nil
}

// applyBackendDerived recomputes every field that is a property of the agent's
// CURRENT backend rather than of the agent itself.
//
// These facts (what the backend can sign in with, which protocols it accepts,
// whether a provider binding writes a config file, whether a model list can be
// refreshed, how the transport is reached …) used to be assigned in one place —
// the load path — and copied by hand in the two others that put an agent into
// memory. Every copy was incomplete: a switched agent kept the previous
// backend's "model source" answers, and a duplicated one had none at all.
//
// So the assignment lives here, and the three in-memory entry points (AddAgent,
// UpdateAgent, ReplaceAgents) call it: whatever path changes the backend, the
// derived fields follow without anyone having to remember them.
//
// Must not call back into the agents registry (the callers hold agentsMu). All
// inputs are the backend registries, which take their own locks.
func (a *Agent) applyBackendDerived() {
	if a == nil {
		return
	}
	// Step 1: the capability snapshot is a property of the HARNESS the agent
	// points at, not of the agent itself. Fill the fields readers use
	// (Backend / AcpCommand / Models / ThinkingEffortLevels / ACPInitialized)
	// from the harness row, so every reader of agent.Models keeps working
	// unchanged.
	//
	// An agent whose harness_id points nowhere (a dangling reference after a
	// harness was deleted, or an agent inserted before the harness existed)
	// keeps whatever it already had on the struct.
	if h := GetHarness(a.HarnessID); h != nil {
		a.Backend = h.Vendor
		a.AcpCommand = h.AcpCommand
		a.Models = h.Models
		a.ModelsAutoDetected = h.ModelsAutoDetected
		a.ThinkingEffortLevels = h.ThinkingEffortLevels
		a.ACPInitialized = h.ACPInitialized
	}
	spec := FindSpecByBackend(a.Backend)
	a.BackendHasSpec = spec != nil
	a.BuiltinBackend = spec != nil && spec.Builtin
	a.CanRefreshModels = HasModelSource(a.Backend)
	a.SupportsQRLogin = BackendSupportsQRLogin(a.Backend)
	a.LoginHint = BackendLoginHint(a.Backend)
	a.LoginCmd = BackendLoginCmd(a.Backend)
	a.ModelSources = AgentModelSources{
		Login:    a.LoginHint != "" || a.LoginCmd != "" || a.SupportsQRLogin,
		Custom:   BackendSupportsCustomProvider(a.Backend),
		Official: spec != nil && spec.OfficialToken,
	}
	a.OfficialTokenName = BackendOfficialTokenName(a.Backend)
	a.OfficialTokenProtocol = BackendOfficialTokenProtocol(a.Backend)
	if spec != nil && len(a.ThinkingEffortLevels) == 0 && len(spec.ThinkingEffortLevels) > 0 {
		a.ThinkingEffortLevels = spec.ThinkingEffortLevels
	}
	a.Transport = a.DeriveTransport()
	a.SupportsMidTurn = BackendSupportsMidTurn(a.Backend)
	a.MCPUnsupportedBackend = !BackendSupportsMCP(a.Backend)
	a.MCPRejectsSSE = BackendRejectsMCPTransport(a.Backend, "sse")
	a.MCPAttachesAsync = BackendMCPAttachesAsync(a.Backend)
	a.ListSessionsOmitsEmptyTitle = BackendListSessionsOmitsEmptyTitle(a.Backend)
	a.ProviderProtocols = SupportedProtocols(a.Backend)
	a.ProviderKeyOnly = BackendIsKeyOnly(a.Backend)
	a.ProviderConfigBackend = ProviderUsesConfigFile(a.Backend)
	a.ProviderConfigDirBackend = ProviderUsesConfigDir(a.Backend)
	a.ProviderConfigSecretInFile = ProviderConfigSecretInFile(a.Backend)
	a.ProviderConfigPath = ProviderConfigDisplayPath(a.Backend, a.ID)
	a.RuntimeSystemPrompt = ComposeAgentPrompt(a)
}

// ComposeAgentPrompt composes an agent's runtime prompt from its own custom
// text and the base prompt of the harness it runs on (an empty override falls
// back to the built-in default).
func ComposeAgentPrompt(a *Agent) string {
	if a == nil {
		return ComposeSystemPromptWithBase("", false, "")
	}
	basePrompt := ""
	if h := GetHarness(a.HarnessID); h != nil {
		basePrompt = h.BasePrompt
	}
	return ComposeSystemPromptWithBase(a.CustomSystemPrompt, a.BuiltinBackend, basePrompt)
}

// ComposeSystemPrompt builds the runtime prompt from the built-in agent base,
// the shared prefix and the user-editable portion, in that order.
//
// builtin selects the base prompt: only the in-process agent gets it, because
// an ACP agent brings its own prompt and a second set of behavioral rules
// would fight it.
//
// The AskUserQuestion warning is the mirror image: only EXTERNAL agents get it,
// because only their backends have that tool. Telling the in-process agent the
// name made it call a tool that does not exist (see acpAskToolGuardTemplate).
//
// The stored prompt column is deliberately ignored. It used to hold a composed
// prompt from an earlier scheme, which meant a frozen copy of the shared prompt
// was appended after the freshly composed one and silently overrode it. Only
// custom_system_prompt holds user text now, and the shared prefix is always
// applied here, so a change to the built-in prompt takes effect on every read.
func ComposeSystemPrompt(customPrompt string, builtin bool) string {
	return ComposeSystemPromptWithBase(customPrompt, builtin, "")
}

// ComposeSystemPromptWithBase is ComposeSystemPrompt with the harness's base
// prompt override: a non-empty basePrompt replaces the built-in default for
// this agent. The override is trimmed; an empty or whitespace-only value keeps
// the default (the settings field clearing itself must not blank the prompt).
func ComposeSystemPromptWithBase(customPrompt string, builtin bool, basePrompt string) string {
	parts := make([]string, 0, 4)
	if builtin {
		base := strings.TrimSpace(basePrompt)
		if base == "" {
			base = BuildBuiltinPrompt()
		}
		if base != "" {
			parts = append(parts, base)
		}
	}
	if s := BuildCommonPrompt(); s != "" {
		parts = append(parts, s)
	}
	if !builtin {
		if s := BuildACPAskToolGuard(); s != "" {
			parts = append(parts, s)
		}
	}
	if customPrompt != "" {
		parts = append(parts, customPrompt)
	}
	return strings.Join(parts, "\n\n")
}

// loadAgentsFromDBRows reads every agent row.
//
// This is the loader behind the LIVE model.Agents map (startup, rescan, async
// model-discovery reload), so every persisted field must be read here — not
// only in service.LoadAgentsFromDB, which has no production callers. Missing a
// column here silently drops it on the next reload.
func loadAgentsFromDBRows(db dbutil.Reader) ([]*Agent, error) {
	rows, err := db.Query(`SELECT id, name, specialty, harness_id,
		thinking_effort,
		preferred_mode, preferred_model, preferred_thinking_effort,
		custom_system_prompt, avatar, avatar_style, avatar_seed, sort_order,
		auto_approve, disabled, project_id,
		provider_id, preferred_config_options, mcp_servers, tool_policy,
		skill_allow, skill_unpicked, skip_project_context,
		source_app, source_key, tool_policy_custom, kb_collections, delegation_models
		FROM agents ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var agents []*Agent
	for rows.Next() {
		agent, err := scanAgentRow(rows)
		if err != nil {
			return nil, err
		}
		agents = append(agents, agent)
	}
	return agents, rows.Err()
}

// scanAgentRow reads one agent row, including the JSON-encoded columns.
func scanAgentRow(rows *sql.Rows) (*Agent, error) {
	agent := &Agent{}
	var configOptionsJSON, mcpServersJSON, toolPolicyJSON string
	var skillAllowJSON, skillUnpickedJSON, kbCollectionsJSON, delegationModelsJSON string
	var autoApprove, disabled, skipProjectContext, toolPolicyCustom int
	var projectID, providerID sql.NullInt64

	if err := rows.Scan(&agent.ID, &agent.Name, &agent.Specialty,
		&agent.HarnessID, &agent.ThinkingEffort,
		&agent.PreferredMode, &agent.PreferredModel, &agent.PreferredThinkingEffort,
		&agent.CustomSystemPrompt, &agent.Avatar, &agent.AvatarStyle, &agent.AvatarSeed,
		&agent.SortOrder, &autoApprove, &disabled, &projectID,
		&providerID, &configOptionsJSON, &mcpServersJSON, &toolPolicyJSON,
		&skillAllowJSON, &skillUnpickedJSON, &skipProjectContext,
		&agent.SourceApp, &agent.SourceKey, &toolPolicyCustom, &kbCollectionsJSON, &delegationModelsJSON); err != nil {
		return nil, err
	}

	agent.ToolPolicyCustom = toolPolicyCustom == 1
	agent.AutoApprove = autoApprove == 1
	agent.Disabled = disabled == 1
	agent.SkipProjectContext = skipProjectContext == 1
	if projectID.Valid {
		id := projectID.Int64
		agent.ProjectID = &id
	}
	if providerID.Valid {
		id := providerID.Int64
		agent.ProviderID = &id
	}

	decodeAgentColumns(agent, "", "", configOptionsJSON, mcpServersJSON)
	agent.ToolPolicy = DecodeToolPolicy(toolPolicyJSON)
	decodeAgentChecklists(agent, skillAllowJSON, skillUnpickedJSON, kbCollectionsJSON, delegationModelsJSON)
	return agent, nil
}

// decodeAgentChecklists decodes the JSON-encoded checklist columns of an agent
// row. An unreadable column degrades to its zero value (see the per-column
// notes below).
func decodeAgentChecklists(agent *Agent, skillAllowJSON, skillUnpickedJSON, kbCollectionsJSON, delegationModelsJSON string) {
	// Unreadable whitelist degrades to "inject nothing" — the safe direction for
	// a value that copies text into every system prompt.
	if skillAllowJSON != "" && skillAllowJSON != "null" {
		var names []string
		if err := json.Unmarshal([]byte(skillAllowJSON), &names); err == nil {
			agent.SkillAllow = NormalizeSkillNames(names)
		}
	}
	if skillUnpickedJSON != "" && skillUnpickedJSON != "null" {
		var names []string
		if err := json.Unmarshal([]byte(skillUnpickedJSON), &names); err == nil {
			agent.SkillUnpicked = NormalizeSkillNames(names)
		}
	}
	// Unreadable knowledge-base checklist keeps the zero value (empty), which
	// by the default table means "every collection on" — same direction as the
	// MCP policy above.
	if kbCollectionsJSON != "" && kbCollectionsJSON != "null" {
		var policy KBCollectionPolicy
		if err := json.Unmarshal([]byte(kbCollectionsJSON), &policy); err == nil {
			agent.KBCollections = policy.Normalized()
		}
	}
	// Unreadable delegation list degrades to "none": sub-tasks then run on the
	// parent's own model, the same as before the column existed.
	if delegationModelsJSON != "" && delegationModelsJSON != "null" {
		var list []DelegationModel
		if err := json.Unmarshal([]byte(delegationModelsJSON), &list); err == nil {
			agent.DelegationModels = NormalizeDelegationModels(list)
		}
	}
}

// decodeAgentColumns turns the JSON-encoded agent columns into model fields.
// Every failure degrades to the zero value rather than aborting the load — see
// the per-column notes below.
func decodeAgentColumns(agent *Agent, modelsJSON, levelsJSON, configOptionsJSON, mcpServersJSON string) {
	if err := json.Unmarshal([]byte(modelsJSON), &agent.Models); err != nil {
		agent.Models = nil
	}
	if err := json.Unmarshal([]byte(levelsJSON), &agent.ThinkingEffortLevels); err != nil {
		agent.ThinkingEffortLevels = nil
	}
	// Unreadable MCP policy degrades to the zero value: an empty checklist means
	// "按默认表全部勾上". Leaving it as "none" would strip MCP from the agent —
	// the exact silent failure this column exists to avoid.
	if mcpServersJSON != "" && mcpServersJSON != "null" {
		if err := json.Unmarshal([]byte(mcpServersJSON), &agent.MCPServers); err != nil {
			agent.MCPServers = MCPServerPolicy{}
		}
	}
	// Unreadable per-model defaults degrade to "none" rather than failing the
	// whole load: they only affect a default, and refusing to start (or to
	// reload) over them would be far worse.
	decodePerModelPicks(agent, configOptionsJSON)
}

// decodePerModelPicks fills the per-model default map for the agent's own
// generic config options (issue #746).
//
// The column MUST be read here: the live AgentList is built by this loader, so
// a default configured in Settings lived only in the published *Agent until the
// next reload — and every agent create/edit/refresh calls LoadAgentsIntoMemory,
// which then silently dropped it.
func decodePerModelPicks(agent *Agent, configOptionsJSON string) {
	if configOptionsJSON != "" && configOptionsJSON != "{}" && configOptionsJSON != "null" {
		var byModel map[string]map[string]string
		if err := json.Unmarshal([]byte(configOptionsJSON), &byModel); err == nil && len(byModel) > 0 {
			agent.PreferredConfigOptions = byModel
		}
	}
}
