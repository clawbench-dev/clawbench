package agentstore

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"clawbench/internal/store"

	"clawbench/internal/dbutil"
	"clawbench/internal/model"
)

// ErrAgentNameTaken is returned when an agent name collides with a different
// agent's name. Agent names are globally unique (decision #50): the roster,
// group-member pickers and routing all key off the display name, so two
// indistinguishable entries are a real hazard.
var ErrAgentNameTaken = errors.New("agent name already taken")

// ErrAgentNameReserved is returned when an agent name collides with the
// configured user nickname (user.nickname). The nickname is a
// routing target, so an agent sharing it would be unreachable (and would shadow
// the human in group routing). The collision is rejected in BOTH directions —
// this sentinel covers the agent side; the config side rejects a nickname that
// matches an existing agent.
var ErrAgentNameReserved = errors.New("agent name conflicts with the user nickname")

// ErrAcpCommandRequired is returned when a custom ACP agent is created without
// a spawn command. Without one the agent would advertise ACP transport but have
// nothing to spawn (Agent.SupportsACP() is exactly AcpCommand != "").
var ErrAcpCommandRequired = errors.New("acp command is required")

// ErrAcpCommandTooLong is returned when the spawn command exceeds
// MaxAcpCommandBytes.
var ErrAcpCommandTooLong = errors.New("acp command is too long")

// IsUserNickname reports whether name equals the configured group-chat user
// nickname. Empty names never collide (callers validate non-empty separately),
// and an unset nickname falls back to the default so the guard holds even before
// config is applied.
func IsUserNickname(name string) bool {
	return name != "" && name == groupUserTarget()
}

// AgentNameTaken reports whether any agent OTHER than excludeID already uses
// name. The exclusion is essential: SaveAgent is an ON CONFLICT(id) upsert that
// built-in backend registration calls repeatedly, so comparing against all rows
// would make an agent reject its own re-registration.
//
// Matching is exact and case-sensitive (the existing name convention: the UI
// validates length but never folds case). An empty name is never "taken" —
// callers validate non-empty separately.
func AgentNameTaken(name, excludeID string) bool {
	if name == "" {
		return false
	}
	var count int
	err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM agents WHERE name = ? AND id != ?",
		name, excludeID,
	).Scan(&count)
	if err != nil {
		// A lookup failure must not silently allow a duplicate; treat it as
		// "taken" so the write is refused rather than corrupting uniqueness.
		return true
	}
	return count > 0
}

// AgentDDL (internal/dbschema) creates the agents table.
// Exported so handler tests and other external packages can create these tables
// in their test databases.

// LoadAgentsFromDB loads all agents from the database and returns them sorted by ID.
func LoadAgentsFromDB() ([]*model.Agent, error) { //nolint:gocognit,gocyclo // many independent branches; splitting would scatter the shared validation flow
	rows, err := store.ReadDB().Query(`
		SELECT id, name, specialty, harness_id,
			thinking_effort,
			preferred_mode, preferred_model, preferred_thinking_effort,
			custom_system_prompt, avatar, avatar_style, avatar_seed,
			sort_order,
			auto_approve, disabled, project_id,
			provider_id, preferred_config_options, mcp_servers, tool_policy,
			skill_allow, skill_unpicked, skip_project_context,
			source_app, source_key, tool_policy_custom, kb_collections, delegation_models
		FROM agents ORDER BY id
	`)
	if err != nil {
		return nil, fmt.Errorf("query agents: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var agents []*model.Agent
	for rows.Next() {
		a := &model.Agent{}
		var configOptionsJSON, mcpServersJSON, toolPolicyJSON, skillAllowJSON, skillUnpickedJSON, kbCollectionsJSON, delegationModelsJSON string
		var autoApprove, disabled, skipProjectContext, toolPolicyCustom int
		var projectID, providerID sql.NullInt64

		err := rows.Scan(
			&a.ID, &a.Name, &a.Specialty, &a.HarnessID,
			&a.ThinkingEffort,
			&a.PreferredMode, &a.PreferredModel, &a.PreferredThinkingEffort,
			&a.CustomSystemPrompt, &a.Avatar, &a.AvatarStyle, &a.AvatarSeed,
			&a.SortOrder,
			&autoApprove, &disabled, &projectID,
			&providerID, &configOptionsJSON, &mcpServersJSON, &toolPolicyJSON,
			&skillAllowJSON, &skillUnpickedJSON, &skipProjectContext,
			&a.SourceApp, &a.SourceKey, &toolPolicyCustom, &kbCollectionsJSON, &delegationModelsJSON,
		)
		if err != nil {
			return nil, fmt.Errorf("scan agent: %w", err)
		}

		a.ToolPolicyCustom = toolPolicyCustom == 1
		a.AutoApprove = autoApprove == 1
		a.Disabled = disabled == 1
		a.SkipProjectContext = skipProjectContext == 1
		if projectID.Valid {
			id := projectID.Int64
			a.ProjectID = &id
		}
		if providerID.Valid {
			id := providerID.Int64
			a.ProviderID = &id
		}

		parseConfigOptionPicks(a, configOptionsJSON)
		// Unreadable policy keeps the zero value (empty checklist), which by the
		// default table means "everything on" — the same default a fresh row gets.
		if mcpServersJSON != "" && mcpServersJSON != jsonNull {
			var policy model.MCPServerPolicy
			if err := json.Unmarshal([]byte(mcpServersJSON), &policy); err == nil {
				a.MCPServers = policy
			}
		}
		// Unreadable tool policy degrades to "no tools", never to "all tools".
		a.ToolPolicy = model.DecodeToolPolicy(toolPolicyJSON)
		// Unreadable skill whitelist degrades to "inject nothing", the safe
		// direction for a value that puts text into every system prompt.
		if skillAllowJSON != "" && skillAllowJSON != jsonNull {
			var names []string
			if err := json.Unmarshal([]byte(skillAllowJSON), &names); err == nil {
				a.SkillAllow = model.NormalizeSkillNames(names)
			}
		}
		if skillUnpickedJSON != "" && skillUnpickedJSON != jsonNull {
			var names []string
			if err := json.Unmarshal([]byte(skillUnpickedJSON), &names); err == nil {
				a.SkillUnpicked = model.NormalizeSkillNames(names)
			}
		}
		// Unreadable knowledge-base checklist keeps the zero value (empty),
		// which by the default table means "every collection on" — the same
		// default a fresh row gets, and the same direction as the MCP policy.
		if kbCollectionsJSON != "" && kbCollectionsJSON != jsonNull {
			var policy model.KBCollectionPolicy
			if err := json.Unmarshal([]byte(kbCollectionsJSON), &policy); err == nil {
				a.KBCollections = policy.Normalized()
			}
		}
		// Unreadable delegation list degrades to "none": sub-tasks then run on
		// the parent's own model, the same as before the column existed.
		if delegationModelsJSON != "" && delegationModelsJSON != jsonNull {
			var list []model.DelegationModel
			if err := json.Unmarshal([]byte(delegationModelsJSON), &list); err == nil {
				a.DelegationModels = model.NormalizeDelegationModels(list)
			}
		}

		agents = append(agents, a)
	}

	return agents, rows.Err()
}

// parseConfigOptionPicks decodes the per-model config-option defaults
// (issue #746). An unparseable column yields nil, which reads as "none set".
func parseConfigOptionPicks(a *model.Agent, raw string) {
	if raw == "" || raw == "{}" || raw == jsonNull {
		return
	}
	var byModel map[string]map[string]string
	if err := json.Unmarshal([]byte(raw), &byModel); err == nil && len(byModel) > 0 {
		a.PreferredConfigOptions = byModel
	}
}

// SaveAgent persists an agent. Only the user's own prompt text is durable: the
// composed prompt (shared + custom) is built at read time and never stored.
// Writing it here is what let a stale copy of the shared prompt outlive the
// template it came from and override later changes.
func SaveAgent(db dbutil.Writer, agent *model.Agent) error {
	cols, err := encodeAgentJSONColumns(agent)
	if err != nil {
		return err
	}

	if nameErr := ensureAgentNameFreeFor("save", agent.ID, agent.Name); nameErr != nil {
		return nameErr
	}

	_, err = db.Exec(`
		INSERT INTO agents (id, name, specialty, harness_id,
			thinking_effort,
			preferred_mode, preferred_model, preferred_thinking_effort,
			custom_system_prompt, avatar, avatar_style, avatar_seed,
			sort_order,
			auto_approve, disabled, project_id,
			provider_id, preferred_config_options, mcp_servers, tool_policy,
			skill_allow, skill_unpicked, skip_project_context, source_app, source_key, tool_policy_custom, kb_collections,
			delegation_models)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			specialty = excluded.specialty,
			harness_id = excluded.harness_id,
			thinking_effort = excluded.thinking_effort,
			preferred_mode = excluded.preferred_mode,
			preferred_model = excluded.preferred_model,
			preferred_thinking_effort = excluded.preferred_thinking_effort,
			custom_system_prompt = excluded.custom_system_prompt,
			avatar = excluded.avatar,
			avatar_style = excluded.avatar_style,
			avatar_seed = excluded.avatar_seed,
			sort_order = excluded.sort_order,
			auto_approve = excluded.auto_approve,
			disabled = excluded.disabled,
			project_id = excluded.project_id,
			provider_id = excluded.provider_id,
			preferred_config_options = excluded.preferred_config_options,
			mcp_servers = excluded.mcp_servers,
			tool_policy = excluded.tool_policy,
			skill_allow = excluded.skill_allow,
			skill_unpicked = excluded.skill_unpicked,
			skip_project_context = excluded.skip_project_context,
			source_app = excluded.source_app,
			source_key = excluded.source_key,
			tool_policy_custom = excluded.tool_policy_custom,
			kb_collections = excluded.kb_collections,
			delegation_models = excluded.delegation_models,
			updated_at = CURRENT_TIMESTAMP
	`, agentInsertArgs(agent, cols)...)
	if err != nil {
		return fmt.Errorf("save agent %s: %w", agent.ID, err)
	}
	return nil
}

// UpdateAppAgentFields writes only the columns an installed app owns.
//
// The full SaveAgent upsert would clobber backend/model/provider the moment a
// user changed them while an app was being synced. This narrow UPDATE is the
// sync's only write path for an existing row: persona, skills, MCP and (when
// the user has not touched them) the three tool grants.
func UpdateAppAgentFields(id, name, specialty, prompt, avatar string, skillAllow, skillUnpicked []string, mcp model.MCPServerPolicy) error {
	if err := ensureAgentNameFree(id, name); err != nil {
		return err
	}
	mcpJSON, err := encodeMCPPolicy(mcp)
	if err != nil {
		return err
	}
	skillJSON, err := json.Marshal(model.NormalizeSkillNames(skillAllow))
	if err != nil {
		return fmt.Errorf("marshal skill_allow: %w", err)
	}
	skillOffJSON, err := json.Marshal(model.NormalizeSkillNames(skillUnpicked))
	if err != nil {
		return fmt.Errorf("marshal skill_unpicked: %w", err)
	}

	sets := []string{
		"name = ?", "specialty = ?", "custom_system_prompt = ?", "avatar = ?",
		"skill_allow = ?", "skill_unpicked = ?", "mcp_servers = ?", "updated_at = CURRENT_TIMESTAMP",
	}
	args := []any{name, specialty, prompt, avatar, string(skillJSON), string(skillOffJSON), mcpJSON, id}

	if _, err := store.WriteExec("UPDATE agents SET "+strings.Join(sets, ", ")+" WHERE id = ?", args...); err != nil {
		return fmt.Errorf("update app agent %s: %w", id, err)
	}
	return nil
}

// UpdateAppAgentToolPolicy writes the three app-owned tool grants only while
// the user has not taken them over. The condition is in the SQL, not a Go-side
// read: a PATCH can land between the sync's read and this write, and the user's
// choice must win.
func UpdateAppAgentToolPolicy(id string, policy model.ToolPolicy) error {
	encoded, err := model.EncodeToolPolicy(policy)
	if err != nil {
		return err
	}
	if _, err := store.WriteExec(
		"UPDATE agents SET tool_policy = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ? AND tool_policy_custom = 0",
		encoded, id,
	); err != nil {
		return fmt.Errorf("update app agent %s tool policy: %w", id, err)
	}
	return nil
}

// SetAgentDisabled flips the disabled flag without touching anything else.
// Used by the app sync for an agent the manifest no longer provides.
func SetAgentDisabled(id string, disabled bool) error {
	if _, err := store.WriteExec(
		"UPDATE agents SET disabled = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		boolToInt(disabled), id,
	); err != nil {
		return fmt.Errorf("set agent %s disabled=%v: %w", id, disabled, err)
	}
	return nil
}

// AppAgentFields holds the app-owned columns the sync needs to compare against
// the live row before deciding to write. Keeping this as a value (not a DB
// read) lets the sync skip no-op writes on every app-list refresh.
type AppAgentFields struct {
	Name             string
	Specialty        string
	CustomPrompt     string
	Avatar           string
	SkillAllow       []string
	SkillUnpicked    []string
	MCPServers       model.MCPServerPolicy
	ToolPolicy       model.ToolPolicy
	ToolPolicyCustom bool
}

// Matches reports whether the live agent already carries exactly these
// app-owned values. Disabled is deliberately excluded: it is user-owned (a
// reinstall clears it explicitly in SyncAppOnInstall, not here), so it must
// not make a sync look like a change.
func (f AppAgentFields) Matches(a *model.Agent) bool {
	if a == nil {
		return false
	}
	if a.Name != f.Name || a.Specialty != f.Specialty || a.CustomSystemPrompt != f.CustomPrompt || a.Avatar != f.Avatar {
		return false
	}
	if !sameStrings(a.SkillAllow, f.SkillAllow) {
		return false
	}
	if !sameStrings(a.SkillUnpicked, f.SkillUnpicked) {
		return false
	}
	if !sameStrings(a.MCPServers.Normalized().Picked, f.MCPServers.Normalized().Picked) ||
		!sameStrings(a.MCPServers.Normalized().Unpicked, f.MCPServers.Normalized().Unpicked) {
		return false
	}
	// Only the three allow bits are app-owned. Budgets and the work-dir
	// restriction stay whatever the user set, so they are not part of the
	// comparison.
	if !a.ToolPolicy.AllowEqual(f.ToolPolicy) {
		return false
	}
	return a.ToolPolicyCustom == f.ToolPolicyCustom
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

type agentJSONColumns struct {
	configOptions    string
	mcpServers       string
	toolPolicy       string
	skillAllow       string
	skillUnpicked    string
	kbCollections    string
	delegationModels string
}

// encodeAgentJSONColumns marshals the JSON-backed agent columns and normalizes
// them so the table never stores the literal string "null".
func encodeAgentJSONColumns(agent *model.Agent) (agentJSONColumns, error) {
	// Normalize nil to "{}" so the column never holds the string "null".
	configOptionsJSON, err := json.Marshal(agent.PreferredConfigOptions)
	if err != nil {
		return agentJSONColumns{}, fmt.Errorf("marshal preferred_config_options: %w", err)
	}
	if string(configOptionsJSON) == jsonNull {
		configOptionsJSON = []byte("{}")
	}

	// MCP and tool policies are normalized before encoding so the row never
	// stores a shape the reader would have to repair. Both are encoded here
	// (rather than at the call site) because SaveAgent previously omitted
	// mcp_servers from its INSERT entirely — a field that is easy to add and
	// silently dropped is exactly the bug this struct exists to prevent.
	mcpServers, err := encodeMCPPolicy(agent.MCPServers)
	if err != nil {
		return agentJSONColumns{}, err
	}
	toolPolicy, err := model.EncodeToolPolicy(agent.ToolPolicy)
	if err != nil {
		return agentJSONColumns{}, err
	}
	// Normalize before encoding so the column never holds duplicates, mixed
	// case, or the literal "null"; [] means "inject no cross-agent skills".
	skillAllow, err := json.Marshal(model.NormalizeSkillNames(agent.SkillAllow))
	if err != nil {
		return agentJSONColumns{}, fmt.Errorf("marshal skill_allow: %w", err)
	}
	skillUnpicked, err := json.Marshal(model.NormalizeSkillNames(agent.SkillUnpicked))
	if err != nil {
		return agentJSONColumns{}, fmt.Errorf("marshal skill_unpicked: %w", err)
	}
	kbCollections, err := json.Marshal(agent.KBCollections.Normalized())
	if err != nil {
		return agentJSONColumns{}, fmt.Errorf("marshal kb_collections: %w", err)
	}
	delegationModels, err := json.Marshal(model.NormalizeDelegationModels(agent.DelegationModels))
	if err != nil {
		return agentJSONColumns{}, fmt.Errorf("marshal delegation_models: %w", err)
	}

	return agentJSONColumns{
		configOptions:    string(configOptionsJSON),
		mcpServers:       mcpServers,
		toolPolicy:       toolPolicy,
		skillAllow:       string(skillAllow),
		skillUnpicked:    string(skillUnpicked),
		kbCollections:    string(kbCollections),
		delegationModels: string(delegationModels),
	}, nil
}

// agentInsertArgs binds the INSERT column order of SaveAgent.
func agentInsertArgs(agent *model.Agent, cols agentJSONColumns) []any {
	return []any{
		agent.ID, agent.Name, agent.Specialty, agent.HarnessID,
		agent.ThinkingEffort,
		agent.PreferredMode, agent.PreferredModel, agent.PreferredThinkingEffort,
		agent.CustomSystemPrompt, agent.Avatar, agent.AvatarStyle, agent.AvatarSeed,
		agent.SortOrder,
		boolToInt(agent.AutoApprove), boolToInt(agent.Disabled),
		nullableIDArg(agent.ProjectID), nullableIDArg(agent.ProviderID), cols.configOptions,
		cols.mcpServers, cols.toolPolicy, cols.skillAllow, cols.skillUnpicked, boolToInt(agent.SkipProjectContext),
		agent.SourceApp, agent.SourceKey, boolToInt(agent.ToolPolicyCustom), cols.kbCollections,
		cols.delegationModels,
	}
}

// nullableIDArg binds a *int64 as SQL NULL when nil.
//
// Passed as any so a nil pointer binds NULL rather than 0 (0 is a real project
// id — the reserved global sentinel — but the column distinguishes NULL). Same
// NULL semantics for the provider binding: nil = no provider.
func nullableIDArg(id *int64) any {
	if id == nil {
		return nil
	}
	return *id
}

// DeleteAgent deletes an agent by ID (requires PRAGMA foreign_keys=ON).
// Returns nil even if the agent doesn't exist.
func DeleteAgent(id string) error {
	// Ensure foreign keys are enforced for cascade delete
	_, _ = store.WriteExec("PRAGMA foreign_keys = ON")
	_, err := store.WriteExec("DELETE FROM agents WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete agent %s: %w", id, err)
	}
	return nil
}

// AgentUsage reports how many things still reference an agent, so deletion can
// be refused while any remain and the config panel can display the counts.
//
// Sessions is the number of conversations the agent takes part in:
//   - 1:1 chats (session_type='chat', archived included), plus
//   - group chats it is a member of (session_type='group_member', not archived;
//     a member the user disabled still counts — it is in the group, just not
//     scheduled).
//
// A group's timeline row (session_type='group') names only its host (or, in
// free mode, its first member); every OTHER member exists only as a hidden
// group_member row. So a group is counted through the membership row, not by
// matching the group row's agent_id — otherwise a plain member's groups would
// never appear in their session count. Task-execution sessions
// (session_type='scheduled') are excluded on purpose: deleting a task only
// ARCHIVES its execution sessions, so counting them would make the session
// count impossible to clear (a permanent deletion deadlock).
//
// Tasks counts scheduled_tasks rows (any status).
//
// Memberships counts group-member rows that are not archived. It is a SUBSET of
// Sessions (each membership IS one of the agent's group-chat sessions); it is
// reported separately only so the UI can explain that some sessions are groups.
// A member the user disabled still counts and still blocks deletion: disabling
// only takes it off the schedule, the agent's context is still bound to that
// group.
type AgentUsageCounts struct {
	Sessions    int
	Tasks       int
	Memberships int
}

// Total returns the count used by the deletion guard. Memberships is already
// included in Sessions, so it is not added again.
func (u AgentUsageCounts) Total() int {
	return u.Sessions + u.Tasks
}

// GetAgentUsage returns the session / task / membership counts for an agent.
func GetAgentUsage(agentID string) (AgentUsageCounts, error) {
	var u AgentUsageCounts

	// 1:1 chats (archived included — an archived chat still references the agent).
	err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM chat_sessions WHERE agent_id = ? AND session_type = ?",
		agentID, store.SessionTypeChat,
	).Scan(&u.Sessions)
	if err != nil {
		return u, fmt.Errorf("count chat sessions for agent %s: %w", agentID, err)
	}

	// Group chats the agent is a member of (members the user disabled count too —
	// disabling only takes them off the schedule; REMOVED members do not count,
	// they are no longer in the group). Counted here (not from the group row,
	// which names only the host) and folded into Sessions.
	err = store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM chat_sessions WHERE agent_id = ? AND session_type = ? AND archived = 0 AND removed = 0",
		agentID, store.SessionTypeGroupMember,
	).Scan(&u.Memberships)
	if err != nil {
		return u, fmt.Errorf("count group memberships for agent %s: %w", agentID, err)
	}
	u.Sessions += u.Memberships

	err = store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM scheduled_tasks WHERE agent_id = ?",
		agentID,
	).Scan(&u.Tasks)
	if err != nil {
		return u, fmt.Errorf("count tasks for agent %s: %w", agentID, err)
	}

	return u, nil
}

// GetAllAgentUsage returns the same counts as GetAgentUsage for EVERY agent in
// three grouped queries. The list endpoint (GET /api/agents) uses this instead
// of calling GetAgentUsage per agent: the latter is 3 queries each (N+1), and
// the read pool is tiny, so a 14-agent list would issue ~42 sequential scans.
// Agents with no rows are absent from the map (callers treat missing as zero).
func GetAllAgentUsage() (map[string]AgentUsageCounts, error) {
	out := make(map[string]AgentUsageCounts)

	scan := func(query string, apply func(u *AgentUsageCounts, count int), args ...any) error {
		rows, err := store.ReadDB().Query(query, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var agentID string
			var count int
			if err := rows.Scan(&agentID, &count); err != nil {
				return err
			}
			u := out[agentID]
			apply(&u, count)
			out[agentID] = u
		}
		return rows.Err()
	}

	// 1:1 chats (archived included).
	if err := scan(
		"SELECT agent_id, COUNT(*) FROM chat_sessions WHERE agent_id != '' AND session_type = ? GROUP BY agent_id",
		func(u *AgentUsageCounts, c int) { u.Sessions = c },
		store.SessionTypeChat,
	); err != nil {
		return nil, fmt.Errorf("count chat sessions by agent: %w", err)
	}
	// Active group memberships: each is one group chat the agent takes part in,
	// so it folds into Sessions (see GetAgentUsage). Also kept as Memberships
	// for the UI.
	if err := scan(
		"SELECT agent_id, COUNT(*) FROM chat_sessions WHERE agent_id != '' AND session_type = ? AND archived = 0 AND removed = 0 GROUP BY agent_id",
		func(u *AgentUsageCounts, c int) { u.Memberships = c; u.Sessions += c },
		store.SessionTypeGroupMember,
	); err != nil {
		return nil, fmt.Errorf("count group memberships by agent: %w", err)
	}
	if err := scan(
		"SELECT agent_id, COUNT(*) FROM scheduled_tasks WHERE agent_id != '' GROUP BY agent_id",
		func(u *AgentUsageCounts, c int) { u.Tasks = c },
	); err != nil {
		return nil, fmt.Errorf("count tasks by agent: %w", err)
	}

	return out, nil
}

// MarkAgentACPInitialized records that the runtime answered a capability probe.
//
// Called ONLY on a probe that SUCCEEDED, including one that returned no models:
// "we asked and it answered" is what initialization means, and an agent that
// publishes no list (openclaw, kimi, qodercn) must not be asked again forever.
//
// A failed probe must NOT call this. A failure (no login, no network, timeout)
// is evidence about the attempt, not about the agent; marking it would stop the
// automatic sync exactly where the user is about to fix the cause.
//
// Best-effort: a write failure only means the agent is asked once more.
func MarkAgentACPInitialized(id string) error {
	harnessID := harnessIDForAgent(id)
	if harnessID == "" {
		return nil
	}
	_, err := store.WriteExec("UPDATE harnesses SET acp_initialized = 1 WHERE id = ?", harnessID)
	if err != nil {
		return fmt.Errorf("mark harness acp_initialized: %w", err)
	}
	return nil
}

// ClearAgentACPInitialized undoes MarkAgentACPInitialized.
//
// Needed whenever the agent's ACP surface changes under us (a different
// command, a different backend): the flag says "we already asked THIS runtime",
// and the next runtime has not been asked yet. Leaving it set made the
// automatic probe skip an agent that had nothing to show.
//
// The flag lives on the HARNESS row (every agent on it shares one answer), so
// the clear is SKIPPED while another agent still runs there: that sibling has
// been asked already, and flipping the flag under it would send it through the
// automatic probe again. The caller passes the agent being cleared; a sibling
// is any other agent row pointing at the same harness.
func ClearAgentACPInitialized(id string) error {
	harnessID := harnessIDForAgent(id)
	if harnessID == "" {
		return nil
	}
	if harnessHasOtherAgent(harnessID, id) {
		return nil
	}
	return ClearHarnessACPInitializedByID(harnessID)
}

// ClearHarnessACPInitializedByID clears the "already asked" flag on one harness
// row (and its in-memory copy), whoever runs on it.
//
// Used directly by the delete path: by the time an agent is gone its row no
// longer resolves a harness, so the by-agent entry point cannot find it — and
// when the deleted agent was the harness's LAST user the persisted flag must
// still be cleared, or the next agent created there reads acp_initialized = 1
// and the automatic probe skips it (leaving its pickers empty).
func ClearHarnessACPInitializedByID(harnessID string) error {
	if harnessID == "" {
		return nil
	}
	if _, err := store.WriteExec("UPDATE harnesses SET acp_initialized = 0 WHERE id = ?", harnessID); err != nil {
		return fmt.Errorf("clear harness acp_initialized: %w", err)
	}
	// The in-memory harness carries the same flag (the agent's copy is derived
	// from it on every publish).
	model.UpdateHarness(harnessID, func(h *model.Harness) {
		h.ACPInitialized = false
	})
	return nil
}

// harnessHasOtherAgent reports whether any agent other than exceptID points at
// this harness (by the live roster or the table, whichever knows).
func harnessHasOtherAgent(harnessID, exceptID string) bool {
	for _, a := range model.GetAgentList() {
		if a != nil && a.ID != exceptID && a.HarnessID == harnessID {
			return true
		}
	}
	var count int
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM agents WHERE harness_id = ? AND id <> ?", harnessID, exceptID,
	).Scan(&count); err != nil {
		// An unreadable count must not silently wipe a flag a sibling depends
		// on: answer "yes, someone else is there".
		return true
	}
	return count > 0
}

// ClearHarnessSnapshot wipes the capability snapshot of the harness an agent
// runs on: the reported model list, modes, thinking levels, commands and the
// ACP probe bits.
//
// Called when the harness's spawn command changed: what the OLD program reported
// describes something that is no longer installed, and keeping it would show the
// previous AI's model list under the new command. The ACP registry cache is
// cleared separately (ai.AgentCapabilityRegistry.Forget).
func ClearHarnessSnapshot(agentID string) error {
	return ClearHarnessSnapshotByID(harnessIDForAgent(agentID))
}

// ClearHarnessSnapshotByID is ClearHarnessSnapshot keyed by the HARNESS itself.
//
// Needed by the harness settings page: the user edits a harness's command there
// without naming any agent, and the snapshot belongs to the harness row.
func ClearHarnessSnapshotByID(harnessID string) error {
	if harnessID == "" {
		return nil
	}
	if _, err := store.WriteExec(`
		UPDATE harnesses SET
			models = '[]', models_auto_detected = 0, thinking_effort_levels = '[]',
			acp_available_modes = '[]', acp_thinking_efforts_by_model = '{}',
			acp_available_commands = '[]', acp_available_models = '[]',
			acp_config_options = '', acp_extra_config_options = '{}',
			acp_mcp_http = 0, acp_mcp_sse = 0,
			acp_load_session = 0, acp_list_sessions = 0,
			acp_delete_session_probed = 0, acp_delete_session_confirmed = 0,
			acp_fork_session_probed = 0, acp_fork_session_confirmed = 0,
			acp_initialized = 0,
			updated_at = CURRENT_TIMESTAMP
		WHERE id = ?`, harnessID); err != nil {
		return fmt.Errorf("clear harness snapshot: %w", err)
	}
	model.UpdateHarness(harnessID, func(h *model.Harness) {
		h.Models = nil
		h.ModelsAutoDetected = false
		h.ThinkingEffortLevels = nil
		h.ACPInitialized = false
	})
	return nil
}

// harnessIDForAgent resolves an agent id to the harness row that owns its
// capability snapshot (empty when the agent has no harness).
func harnessIDForAgent(id string) string {
	var harnessID string
	if err := store.ReadDB().QueryRow("SELECT harness_id FROM agents WHERE id = ?", id).Scan(&harnessID); err != nil {
		return ""
	}
	return harnessID
}

// PatchAgent updates only the original user-editable fields (preferred_model,
// preferred_thinking_effort). Returns nil even if the agent doesn't exist (no
// rows affected). Delegates to PatchAgentFields.
func PatchAgent(id, preferredModel, preferredThinkingEffort string) error {
	patch := AgentPatch{
		PreferredModel:          &preferredModel,
		PreferredThinkingEffort: &preferredThinkingEffort,
	}
	return PatchAgentFields(id, patch)
}

// AgentPatch holds optional fields for partial agent updates.
// Pointer fields distinguish "not provided" (nil) from "set to empty/zero".
type AgentPatch struct {
	PreferredMode           *string
	PreferredModel          *string
	PreferredThinkingEffort *string
	// ConfigOptionsForModel replaces ONE model's DEFAULT picks among the agent's
	// own config options (issue #746). The read-modify-write runs in its own
	// transaction, so two concurrent edits cannot overwrite each other.
	// Written by an explicit "set as default" action only (settings page, or
	// the session drawer's star button); a plain pick inside a session stays in
	// that session's context_state.
	ConfigOptionsForModel *ConfigOptionsModelPatch
	// AcpCommand overrides the ACP spawn command. A non-empty value is what
	// makes SupportsACP() true, and the spawn path reads it straight from the
	// agent (issue #557). The transport is derived from it, so a command can
	// never leave an agent advertising a transport it cannot run.
	AcpCommand         *string
	Name               *string
	Specialty          *string
	CustomSystemPrompt *string
	Avatar             *string
	// AvatarStyle / AvatarSeed are the provenance of a generated avatar. They
	// are cleared whenever the avatar itself changes without a replacement
	// style/seed (see the handler), so a row never claims a style it no longer
	// renders.
	AvatarStyle *string
	AvatarSeed  *string
	SortOrder   *int
	AutoApprove *bool
	Disabled    *bool
	// MCPServers replaces the agent's MCP enablement policy. Stored as JSON;
	// only the policy (mode + names), never the server definitions.
	MCPServers *model.MCPServerPolicy
	// ToolPolicy replaces the agent's tool grant (built-in backend only).
	ToolPolicy *model.ToolPolicy
	// ToolPolicyCustom records whether the user changed the three tool grants.
	// The handler sets it only when the fs.read/fs.write/exec set changes;
	// work-dir restrictions and budgets are user-owned and never affect it.
	ToolPolicyCustom *bool
	// SkillAllow replaces the agent's skill checklist: the names explicitly
	// TICKED (canonical names). Nil leaves it untouched; an empty slice clears
	// it (nothing explicitly ticked).
	SkillAllow *[]string
	// SkillUnpicked replaces the names explicitly UNTICKED. See SkillAllow.
	SkillUnpicked *[]string
	// KBCollections replaces the agent's knowledge-base checklist (collection
	// ids). Nil leaves it untouched.
	KBCollections *model.KBCollectionPolicy
	// SkipProjectContext turns AGENTS.md / CLAUDE.md injection off (or back on)
	// for this agent. Built-in backend only — external backends read those
	// files themselves.
	SkipProjectContext *bool
	// ProjectID scopes the agent to that project when non-nil.
	ProjectID *int64
	// ClearProjectID sets project_id to NULL (global). A *int64 alone cannot
	// distinguish "field not provided" (leave untouched) from "clear to NULL",
	// so clearing gets its own flag. Mutually exclusive with ProjectID.
	ClearProjectID bool
	// ProviderID binds the agent to a model provider. Nil leaves the binding
	// untouched; ClearProviderID removes it (same NULL-vs-absent split as the
	// project scope above).
	ProviderID      *int64
	ClearProviderID bool
	// DelegationModels replaces the agent's delegation-model list (built-in
	// backend only). Nil leaves it untouched; an empty slice clears it.
	DelegationModels *[]model.DelegationModel
}

// PatchAgentFields updates only the non-nil fields in the AgentPatch struct.
// Returns nil even if the agent doesn't exist (no rows affected).
func PatchAgentFields(id string, patch AgentPatch) error {
	setClauses, args, err := buildAgentSetClauses(id, patch)
	if err != nil {
		return err
	}

	// The ACP command lives on the harness row, not on the agent.
	if err := applyAcpCommandPatch(id, patch); err != nil {
		return err
	}

	// A nested JSON object cannot be expressed as a plain column assignment, so
	// the per-model config-option defaults are read-modify-written first, in
	// their own transaction (the write mutex cannot be held across the UPDATE
	// below). Failing here aborts before any other field is written, which is
	// the stricter order: the caller sees an error and no partial edit.
	if patch.ConfigOptionsForModel != nil {
		if err := patchConfigOptionsForModel(id, patch.ConfigOptionsForModel); err != nil {
			return err
		}
	}

	if len(setClauses) == 0 {
		return nil // nothing to update
	}

	setClauses = append(setClauses, "updated_at = CURRENT_TIMESTAMP")
	args = append(args, id)

	query := "UPDATE agents SET " + strings.Join(setClauses, ", ") + " WHERE id = ?"
	if _, err := store.WriteExec(query, args...); err != nil {
		return fmt.Errorf("patch agent %s: %w", id, err)
	}
	return nil
}

// buildAgentSetClauses translates the non-nil patch fields into column
// assignments. Name uniqueness is checked here, before anything is written.
func buildAgentSetClauses(id string, patch AgentPatch) ([]string, []any, error) {
	var setClauses []string
	var args []any

	addSet := func(column string, value any) {
		setClauses = append(setClauses, column+" = ?")
		args = append(args, value)
	}

	for _, f := range plainStringAgentFields(patch) {
		if f.value != nil {
			addSet(f.column, *f.value)
		}
	}
	if patch.Name != nil {
		if err := ensureAgentNameFree(id, *patch.Name); err != nil {
			return nil, nil, err
		}
		addSet("name", *patch.Name)
	}
	if patch.SortOrder != nil {
		addSet("sort_order", *patch.SortOrder)
	}
	if patch.AutoApprove != nil {
		addSet("auto_approve", boolToInt(*patch.AutoApprove))
	}
	if patch.Disabled != nil {
		addSet("disabled", boolToInt(*patch.Disabled))
	}
	if patch.SkipProjectContext != nil {
		addSet("skip_project_context", boolToInt(*patch.SkipProjectContext))
	}
	if patch.ToolPolicyCustom != nil {
		addSet("tool_policy_custom", boolToInt(*patch.ToolPolicyCustom))
	}
	policySets, policyArgs, err := agentPolicySetClauses(patch)
	if err != nil {
		return nil, nil, err
	}
	setClauses = append(setClauses, policySets...)
	args = append(args, policyArgs...)
	setClauses, args = applyProjectScopeSet(patch, setClauses, args)
	setClauses, args = applyProviderSet(patch, setClauses, args)
	return setClauses, args, nil
}

// applyAcpCommandPatch writes a patched ACP command onto the HARNESS row the
// agent points at: the command is the harness's own column now (the split moved
// it off the agent). A patch on an agent with no harness is a no-op — there is
// nothing that could run the command.
func applyAcpCommandPatch(id string, patch AgentPatch) error {
	if patch.AcpCommand == nil {
		return nil
	}
	harnessID := harnessIDForAgent(id)
	if harnessID == "" {
		return nil
	}
	if _, err := store.WriteExec(
		"UPDATE harnesses SET acp_command = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		*patch.AcpCommand, harnessID,
	); err != nil {
		return fmt.Errorf("patch harness acp_command: %w", err)
	}
	// The in-memory harness must follow: agent.AcpCommand is DERIVED from it on
	// every publish (applyBackendDerived), so leaving the cached row stale would
	// have the caller's own update reverted a moment later.
	model.UpdateHarness(harnessID, func(h *model.Harness) {
		h.AcpCommand = *patch.AcpCommand
	})
	return nil
}

// agentPolicySetClauses translates the JSON-backed policy columns (MCP policy,
// skill whitelist, tool grant). Split out of buildAgentSetClauses because each
// branch needs its own encode/validate step, which would push that function
// over the complexity gate.
//
// Clauses and args are returned in the same order, so the caller appends both.
func agentPolicySetClauses(patch AgentPatch) ([]string, []any, error) {
	var clauses []string
	var args []any
	addSet := func(column string, value any) {
		clauses = append(clauses, column+" = ?")
		args = append(args, value)
	}
	if patch.MCPServers != nil {
		encoded, err := encodeMCPPolicy(*patch.MCPServers)
		if err != nil {
			return nil, nil, err
		}
		addSet("mcp_servers", encoded)
	}
	if patch.SkillAllow != nil {
		encoded, err := json.Marshal(model.NormalizeSkillNames(*patch.SkillAllow))
		if err != nil {
			return nil, nil, fmt.Errorf("marshal skill_allow: %w", err)
		}
		addSet("skill_allow", string(encoded))
	}
	if patch.SkillUnpicked != nil {
		encoded, err := json.Marshal(model.NormalizeSkillNames(*patch.SkillUnpicked))
		if err != nil {
			return nil, nil, fmt.Errorf("marshal skill_unpicked: %w", err)
		}
		addSet("skill_unpicked", string(encoded))
	}
	if patch.ToolPolicy != nil {
		if err := model.ValidateToolPolicy(*patch.ToolPolicy); err != nil {
			return nil, nil, err
		}
		encoded, err := model.EncodeToolPolicy(*patch.ToolPolicy)
		if err != nil {
			return nil, nil, err
		}
		addSet("tool_policy", encoded)
	}
	if patch.KBCollections != nil {
		encoded, err := json.Marshal(patch.KBCollections.Normalized())
		if err != nil {
			return nil, nil, fmt.Errorf("marshal kb_collections: %w", err)
		}
		addSet("kb_collections", string(encoded))
	}
	if patch.DelegationModels != nil {
		encoded, err := json.Marshal(model.NormalizeDelegationModels(*patch.DelegationModels))
		if err != nil {
			return nil, nil, fmt.Errorf("marshal delegation_models: %w", err)
		}
		addSet("delegation_models", string(encoded))
	}
	return clauses, args, nil
}

// agentStringField is one column that is written verbatim from the patch.
type agentStringField struct {
	column string
	value  *string
}

// plainStringAgentFields lists the patch fields that need no transformation
// beyond "nil means leave alone". Order is the historical write order; it only
// affects the generated SQL text, not the outcome.
func plainStringAgentFields(patch AgentPatch) []agentStringField {
	return []agentStringField{
		{"preferred_mode", patch.PreferredMode},
		{"preferred_model", patch.PreferredModel},
		{"preferred_thinking_effort", patch.PreferredThinkingEffort},
		{"specialty", patch.Specialty},
		// Only the user's own text is stored; the composed prompt is built at
		// read time. Writing it here would freeze the shared prompt into the row.
		{"custom_system_prompt", patch.CustomSystemPrompt},
		// Raw SVG or uploaded data URI; "" clears it back to the built-in icon.
		{"avatar", patch.Avatar},
		{"avatar_style", patch.AvatarStyle},
		{"avatar_seed", patch.AvatarSeed},
	}
}

// encodeMCPPolicy renders a per-agent MCP checklist for storage.
func encodeMCPPolicy(policy model.MCPServerPolicy) (string, error) {
	encoded, err := json.Marshal(policy.Normalized())
	if err != nil {
		return "", fmt.Errorf("encode mcp policy: %w", err)
	}
	return string(encoded), nil
}

// ConfigOptionsModelPatch replaces one model's picks among the agent's own
// config options. An empty Picks map removes that model's entry (the user reset
// every option, so nothing should be replayed).
type ConfigOptionsModelPatch struct {
	ModelID string
	Picks   map[string]string
}

// patchConfigOptionsForModel applies one model's config-option picks.
//
// Two concurrent edits cannot lose each other's entries, because the whole
// column is never written from a stale in-memory copy.
func patchConfigOptionsForModel(id string, p *ConfigOptionsModelPatch) error {
	// An empty ModelID is a legitimate key: agents that advertise config
	// options without any model option at all (OpenClaw) store their picks
	// under "". Refusing it made the UI report success while nothing was
	// persisted, so the default vanished on restart.
	tx, err := store.WriteBegin()
	if err != nil {
		return fmt.Errorf("patch agent %s config options by model: %w", id, err)
	}
	// Defers run LIFO: Unlock is registered first so it runs LAST, keeping the
	// write mutex held while the transaction is rolled back on an early return.
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()

	byModel, err := readConfigOptionsByModel(tx, id)
	if err != nil {
		return err
	}
	if len(p.Picks) == 0 {
		delete(byModel, p.ModelID)
	} else {
		copied := make(map[string]string, len(p.Picks))
		for k, v := range p.Picks {
			copied[k] = v
		}
		byModel[p.ModelID] = copied
	}
	encoded, err := json.Marshal(byModel)
	if err != nil {
		return fmt.Errorf("patch agent %s config options by model: marshal: %w", id, err)
	}
	res, err := tx.ExecContext(
		context.Background(),
		"UPDATE agents SET preferred_config_options = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		string(encoded), id,
	)
	if err != nil {
		return fmt.Errorf("patch agent %s config options by model: write: %w", id, err)
	}
	// A vanished row must not be reported as a successful save of nothing.
	if n, raErr := res.RowsAffected(); raErr == nil && n == 0 {
		return fmt.Errorf("patch agent %s config options by model: %w", id, sql.ErrNoRows)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("patch agent %s config options by model: commit: %w", id, err)
	}
	return nil
}

// readConfigOptionsByModel loads one agent's per-model defaults for a
// read-modify-write inside an open transaction. A missing row is an error on
// purpose: committing would report a successful save of nothing.
func readConfigOptionsByModel(tx *sql.Tx, id string) (map[string]map[string]string, error) {
	var raw string
	if err := tx.QueryRowContext(context.Background(),
		"SELECT COALESCE(preferred_config_options, '{}') FROM agents WHERE id = ?", id).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("patch agent %s config options by model: %w", id, err)
		}
		return nil, fmt.Errorf("patch agent %s config options by model: read: %w", id, err)
	}
	if raw == "" || raw == jsonNull || raw == "{}" {
		return make(map[string]map[string]string), nil
	}
	// A corrupt column must not block the user's pick: an unparseable value
	// reads as empty and this write replaces it.
	return decodeConfigOptionsByModelLenient(raw), nil
}

// decodeConfigOptionsByModelLenient decodes the per-model picks, ignoring a
// malformed column (see readConfigOptionsByModel for why that is safe here).
func decodeConfigOptionsByModelLenient(raw string) map[string]map[string]string {
	out := make(map[string]map[string]string)
	_ = json.Unmarshal([]byte(raw), &out)
	if out == nil {
		return make(map[string]map[string]string)
	}
	return out
}

// NextSortOrder exposes the append position to callers outside this package
// (the app sync creates agents from a manifest).
func NextSortOrder() int { return nextAgentSortOrder() }

// nextAgentSortOrder returns one past the highest current sort_order, so a
// newly created agent lands at the end of the list rather than at 0 (where it
// would tie with every never-reordered agent and be ordered by its random ID).
func nextAgentSortOrder() int {
	var maxOrder sql.NullInt64
	// A read failure is not worth failing the create over: 0 keeps the old
	// behavior (the list is then ordered by (sort_order, id)).
	_ = store.ReadDB().QueryRow("SELECT MAX(sort_order) FROM agents").Scan(&maxOrder)
	if !maxOrder.Valid {
		return 0
	}
	return int(maxOrder.Int64) + 1
}

// ReorderAgents persists a manual drag order: the i-th id in ids becomes that
// agent's sort_order (0 = top). One transaction, so a crash cannot leave the
// list half-renumbered. Ids that do not match any row are ignored (UPDATE with
// no match is a no-op); rows absent from ids keep their current sort_order.
//
// The settings page posts the complete visible order, so every agent it shows
// is renumbered. Rows it does not show (e.g. scoped to another project) keep
// their number and are placed by the (sort_order, id) load order.
func ReorderAgents(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := store.WriteBegin()
	if err != nil {
		return err
	}
	defer store.WriteUnlock()
	ctx := context.Background()
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, "UPDATE agents SET sort_order = ? WHERE id = ?", i, id); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// applyProjectScopeSet appends the project_id assignment for a patch: an
// explicit NULL when clearing, the new id when scoping, and nothing when the
// field was not provided. Split out of PatchAgentFields to keep its branch
// count in budget.
func applyProjectScopeSet(patch AgentPatch, setClauses []string, args []any) ([]string, []any) {
	if patch.ClearProjectID {
		// Explicit NULL: clearing the scope must not collide with the
		// "not provided" case, which leaves the column untouched.
		return append(setClauses, "project_id = NULL"), args
	}
	if patch.ProjectID != nil {
		return append(setClauses, "project_id = ?"), append(args, *patch.ProjectID)
	}
	return setClauses, args
}

// applyProviderSet mirrors applyProjectScopeSet for the provider binding.
func applyProviderSet(patch AgentPatch, setClauses []string, args []any) ([]string, []any) {
	if patch.ClearProviderID {
		return append(setClauses, "provider_id = NULL"), args
	}
	if patch.ProviderID != nil {
		return append(setClauses, "provider_id = ?"), append(args, *patch.ProviderID)
	}
	return setClauses, args
}

// ensureAgentNameFree returns ErrAgentNameTaken (wrapped with the agent id)
// when name is already used by a different agent. Split out of
// PatchAgentFields to keep its branch count in budget.
func ensureAgentNameFree(id, name string) error {
	return ensureAgentNameFreeFor("patch", id, name)
}

// ensureAgentNameFreeFor is ensureAgentNameFree with the operation named in the
// wrapped error (SaveAgent writes "save agent …", PatchAgentFields "patch
// agent …").
func ensureAgentNameFreeFor(op, id, name string) error {
	if IsUserNickname(name) {
		return fmt.Errorf("%s agent %s: %w", op, id, ErrAgentNameReserved)
	}
	if AgentNameTaken(name, id) {
		return fmt.Errorf("%s agent %s: %w", op, id, ErrAgentNameTaken)
	}
	return nil
}

// boolToInt maps a bool to the 0/1 integer SQLite stores for a flag column.
// Split out of PatchAgentFields to keep its branch count in budget.
func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// LoadAgentsIntoMemory loads agents from the database into the global
// model.Agents map and model.AgentList, populating runtime-only fields and
// composing each agent's system prompt.
//
// This delegates to model.LoadAgentsIntoMemoryFromDB so there is exactly one
// implementation of the load-and-compose step. Previously this function and
// model.MergeDiscoveredDataDB both did it, with subtly different SQL and prompt
// handling, and which one took effect depended on call order.
func LoadAgentsIntoMemory() error {
	return model.LoadAgentsIntoMemoryFromDB(store.ReadDB())
}

// newAgentCopyID mints an ID for a duplicated agent: "<backend>-<8-hex>".
//
// The base is the source's *backend* (a controlled BackendSpec.ID constant
// such as "codebuddy"), not its ID. Backends never contain a copy suffix and
// are not user-editable (AgentPatch has no Backend field), so copying a copy
// cannot compound the name the way "<sourceID>-copy-<ts>" did — that scheme
// grew the ID by a suffix per generation until it exceeded the 128-char limit
// the API enforces on agent IDs.
//
// The suffix is random rather than a timestamp because SaveAgent upserts with
// ON CONFLICT(id) DO UPDATE: two copies minted in the same millisecond would
// share an ID and the second would silently overwrite the first.
func newAgentCopyID(backend string) string {
	b := make([]byte, 4)
	// crypto/rand.Read always fills b or returns an error; a failure here is
	// unrecoverable, so panic rather than mint a predictable ID.
	if _, err := rand.Read(b); err != nil {
		panic("agent copy: crypto/rand.Read failed: " + err.Error())
	}
	return backend + "-" + hex.EncodeToString(b)
}

// DuplicateAgent creates a new agent by cloning an existing one.
// It generates a unique ID ("<backend>-<8-hex>"), copies all configuration
// fields from the source, and saves to DB.
func DuplicateAgent(sourceID, newName string) (*model.Agent, error) {
	source := model.GetAgent(sourceID)
	if source == nil {
		return nil, fmt.Errorf("source agent %s not found", sourceID)
	}

	// The id base is the VENDOR (a controlled spec id), read from the harness
	// the agent runs on; source.Backend is the same value, derived. Falling
	// back to "agent" keeps a copy id mintable even when the harness row is
	// gone (a dangling reference), rather than producing "-<hex>".
	vendor := source.Backend
	if vendor == "" {
		if h := model.GetHarness(source.HarnessID); h != nil {
			vendor = h.Vendor
		}
	}
	if vendor == "" {
		vendor = "agent"
	}
	newID := newAgentCopyID(vendor)

	clone := &model.Agent{
		ID:        newID,
		Name:      newName,
		Specialty: source.Specialty,
		// A copy runs on the SAME harness as the original: that is the whole
		// point of duplicating an expert (same AI, same capability snapshot).
		HarnessID:               source.HarnessID,
		ThinkingEffort:          source.ThinkingEffort,
		PreferredMode:           source.PreferredMode,
		PreferredModel:          source.PreferredModel,
		PreferredThinkingEffort: source.PreferredThinkingEffort,
		CustomSystemPrompt:      source.CustomSystemPrompt,
		Avatar:                  source.Avatar,
		AvatarStyle:             source.AvatarStyle,
		AvatarSeed:              source.AvatarSeed,
		SortOrder:               source.SortOrder,
		AutoApprove:             source.AutoApprove,
		// ProjectID IS copied: duplicating a project-only agent should produce
		// another project-only agent. Inheriting the scope matches the user's
		// mental model (the copy belongs where the original does); the caller
		// can always clear it afterwards.
		ProjectID: source.ProjectID,
		// The provider binding IS copied for the same reason: the copy runs the
		// same backend and should reach the same endpoint without re-picking it.
		ProviderID: source.ProviderID,
		// Disabled is deliberately NOT copied: a duplicate is a new, usable
		// agent — inheriting "disabled" would hand the user a copy that is
		// invisible in every picker with no hint why.
		//
		// The skill whitelist IS copied: it describes which skills this
		// backend+agent may use, and a duplicate is meant to behave like the
		// original (same reasoning as the per-model effort picks below).
		SkillAllow:    append([]string(nil), source.SkillAllow...),
		SkillUnpicked: append([]string(nil), source.SkillUnpicked...),
		// The MCP checklist and tool grant describe the same backend+persona,
		// so the copy keeps them. SourceApp/SourceKey are deliberately NOT
		// copied: a duplicate is an ordinary agent the user owns outright.
		MCPServers:         source.MCPServers,
		ToolPolicy:         source.ToolPolicy,
		SkipProjectContext: source.SkipProjectContext,
		// The knowledge-base checklist describes the same backend+persona, so
		// the copy keeps it too (deep-copied: a duplicate must not share the
		// original's slices).
		KBCollections: model.KBCollectionPolicy{
			Picked:   append([]int64(nil), source.KBCollections.Picked...),
			Unpicked: append([]int64(nil), source.KBCollections.Unpicked...),
		},
		// The delegation-model list describes the same backend+models, so the
		// copy keeps it (deep-copied: a duplicate must not share the slice).
		DelegationModels: append([]model.DelegationModel(nil), source.DelegationModels...),
	}
	// Per-model generic config-option defaults (issue #746) ARE copied: the
	// clone runs the same backend and models, and the options are advertised by
	// the BACKEND, so the choices describe the same thing. Dropping them made a
	// duplicated agent start on the agent's own defaults (e.g. CodeBuddy's
	// sandbox ON) even though the user had configured the original — the "高级"
	// tab looked reset.
	if len(source.PreferredConfigOptions) > 0 {
		clone.PreferredConfigOptions = make(map[string]map[string]string, len(source.PreferredConfigOptions))
		for modelID, picks := range source.PreferredConfigOptions {
			copied := make(map[string]string, len(picks))
			for id, value := range picks {
				copied[id] = value
			}
			clone.PreferredConfigOptions[modelID] = copied
		}
	}
	// The composed prompt is not stored; SaveAgent persists the custom text and
	// the shared prompt is composed at read time.
	if err := SaveAgent(store.WriteDB(), clone); err != nil {
		return nil, fmt.Errorf("save duplicated agent: %w", err)
	}

	// Compose the runtime prompt now. The clone goes straight into the live
	// Agents map, and nothing recomposes it until the next reload, so leaving
	// it empty would make the new agent run with no system prompt at all.
	clone.RuntimeSystemPrompt = model.ComposeAgentPrompt(clone)

	return clone, nil
}

// MaxAcpCommandBytes bounds the stored ACP spawn command. The value reaches
// exec after being split on whitespace, so this only guards the DB row and the
// settings input — it is not a security boundary (any command typed here is
// equivalent to the PTY the terminal API already grants the same user).
const MaxAcpCommandBytes = 4096

// CreateCustomACPAgent creates an agent for an ACP server that has no backend
// registry entry (issue #557): the user supplies a name and a spawn command and
// the agent rides the existing ACP transport unchanged.
//
// The backend is always model.CustomACPBackend rather than a user-supplied
// slug, and that is load-bearing: model.RefreshAgents rewrites acp_command for
// every row whose backend matches a registered spec (`WHERE backend = ?`), so a
// custom agent that reused e.g. "claude" would have its command silently
// replaced by the bundled adapter on the next rescan or startup. A backend ID
// that appears in no registry entry is never touched by that sync.
//
// Everything spec-derived then degrades exactly as it already does for the
// built-in backends that ship without ACP mapping data: no local model
// discovery, and LoadSession/ListSessions reported unsupported until the agent
// advertises them itself.
func CreateCustomACPAgent(name, acpCommand string) (*model.Agent, error) {
	trimmed := strings.TrimSpace(acpCommand)
	if trimmed == "" {
		return nil, ErrAcpCommandRequired
	}
	if len(trimmed) > MaxAcpCommandBytes {
		return nil, ErrAcpCommandTooLong
	}

	// A custom ACP agent runs on its own harness instance (vendor custom-acp,
	// one harness per command) — that is where the spawn command lives now.
	// The name comes from the agent, which may already be taken by an earlier
	// harness: `UniqueHarnessName` suffixes it instead of creating a duplicate.
	h := &model.Harness{
		ID:         model.NewCustomHarnessID(),
		Vendor:     model.CustomACPBackend,
		Name:       model.UniqueHarnessName(name, ""),
		AcpCommand: trimmed,
		Detected:   true,
	}
	if err := model.SaveHarness(store.WriteDB(), h); err != nil {
		return nil, fmt.Errorf("save custom acp harness: %w", err)
	}
	model.AddHarness(h)

	agent := &model.Agent{
		ID:        newAgentCopyID(model.CustomACPBackend),
		Name:      name,
		HarnessID: h.ID,
		// Land at the end of the user's list instead of tying at 0 with every
		// never-reordered agent (the tiebreak is the random ID, which would
		// scatter it into the middle of the list).
		SortOrder: nextAgentSortOrder(),
	}
	// A fresh agent has no custom prompt, so its runtime copy is the shared
	// prefix only. Composing it here keeps the agent usable immediately: it goes
	// straight into the live map and nothing recomposes it until the next load.
	agent.RuntimeSystemPrompt = model.ComposeSystemPrompt("", false)

	if err := SaveAgent(store.WriteDB(), agent); err != nil {
		return nil, fmt.Errorf("save custom acp agent: %w", err)
	}
	return agent, nil
}

// CreateAgentOnHarness creates an agent that runs on an EXISTING harness row.
//
// This is the creation wizard's shape: the harness was chosen first, the agent
// only carries its own persona (name / specialty). Every AI-side fact — vendor,
// ACP command, model list, capability bits — is read from the harness at load
// time, so nothing is copied onto the agent here.
func CreateAgentOnHarness(name, specialty, harnessID string) (*model.Agent, error) {
	if harnessID == "" {
		return nil, ErrAcpCommandRequired
	}
	agent := &model.Agent{
		ID:        newAgentCopyID("agent"),
		Name:      name,
		Specialty: specialty,
		HarnessID: harnessID,
		// Land at the end of the user's list instead of tying at 0 with every
		// never-reordered agent.
		SortOrder: nextAgentSortOrder(),
	}
	if err := SaveAgent(store.WriteDB(), agent); err != nil {
		return nil, fmt.Errorf("save agent on harness: %w", err)
	}
	return agent, nil
}
