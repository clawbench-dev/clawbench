// Package appagents materializes the agents an installed app declares into
// real rows in the agents table.
//
// # Why real rows
//
// Sessions, tasks and group members all reference an agent by id. A "virtual"
// agent that only exists while its app is installed would force every one of
// those paths to special-case it. Writing a row at install time and removing it
// at uninstall time lets the whole platform reuse its existing machinery; the
// app directory remains the source of truth for the app-owned half.
//
// # Ownership
//
// Every row created here carries (source_app, source_key). The pair is the
// ownership key used by upgrade and uninstall, and it survives a backend
// switch. App-owned fields (persona, skills, MCP, and the three tool grants
// until the user touches them) are overwritten on every sync; user-owned fields
// (backend, provider, model, effort, auto-approve, disabled, project scope,
// budgets) are never touched by a sync. A (re)install is the one exception:
// SyncAppOnInstall turns every agent the app declares back on.
package appagents

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"clawbench/internal/agentstore"
	"clawbench/internal/ai"
	"clawbench/internal/apphost"
	"clawbench/internal/avatar"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/skill"
	"clawbench/internal/store"
)

// ErrNoDefaultAgent means there is no agent to copy the execution config from.
// An app agent cannot be created without one: the manifest deliberately does
// not choose a backend.
var ErrNoDefaultAgent = errors.New("no default agent is configured; configure one before installing this app")

// Summary is what an app page sees about one of its own agents. It deliberately
// omits the prompt: the page renders a card, it does not need the instructions.
type Summary struct {
	ID          string `json:"id"`
	AgentID     string `json:"agentId"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Avatar      string `json:"avatar,omitempty"`
	// Welcome is the per-agent empty-state module from the manifest, relative
	// to the app directory. It is display configuration, not row data: it is
	// filled from the manifest on every read and never stored in the table.
	Welcome string `json:"welcome,omitempty"`
}

// Sync reconciles every installed app's manifest against the agents table.
//
// It is idempotent and cheap when nothing changed: existing rows are compared
// field by field and only written when a value differs. It never deletes a row;
// uninstall does that explicitly with session takeover. Rows whose app is gone
// or whose manifest no longer declares them are disabled instead, so existing
// conversations keep working.
func Sync(reg *apphost.Registry) error {
	if reg == nil {
		return nil
	}
	installed := make(map[string]bool)
	for _, m := range reg.List() {
		installed[m.ID] = true
		if err := SyncApp(reg, m.ID); err != nil {
			return err
		}
	}

	// Anything with a source pair that is no longer desired belongs to an app
	// that was removed by hand or broke. Disable it rather than delete it: the
	// conversations that reference it still open, and reinstalling the app
	// brings it back (SyncAppOnInstall). A plain rescan does not re-enable it:
	// disabled is user-owned, so the scan cannot tell "the user turned it off"
	// from "the app was missing last time".
	for _, a := range model.GetAgentList() {
		if a.SourceApp == "" || installed[a.SourceApp] {
			continue
		}
		if err := disableOrphan(a); err != nil {
			return err
		}
	}
	return nil
}

// SyncApp reconciles one app. Install calls it after committing the directory
// so a failure in an unrelated app cannot make this install fail.
func SyncApp(reg *apphost.Registry, appID string) error {
	if reg == nil {
		return nil
	}
	m, ok := reg.Get(appID)
	if !ok {
		// The app is gone or broken: disable whatever it owned. A broken
		// manifest still has a directory, so reg.Get returns false; the
		// caller's next repair scan will re-enable the rows.
		for _, a := range model.GetAgentList() {
			if a.SourceApp == appID {
				if err := disableOrphan(a); err != nil {
					return err
				}
			}
		}
		return nil
	}

	appDir := reg.Dir(m.ID)
	desired := make(map[string]bool, len(m.Agents))
	for i := range m.Agents {
		a := &m.Agents[i]
		if err := syncOne(reg, m, a, appDir); err != nil {
			return fmt.Errorf("app %s agent %s: %w", m.ID, a.ID, err)
		}
		desired[a.ID] = true
	}
	for _, a := range model.GetAgentList() {
		if a.SourceApp == m.ID && !desired[a.SourceKey] {
			if err := disableOrphan(a); err != nil {
				return err
			}
		}
	}
	return nil
}

// SyncAppOnInstall reconciles one app as part of an install or reinstall.
//
// On top of SyncApp it turns ON every agent the app declares, whatever
// disabled it: the user's switch or an earlier broken/missing manifest. A
// (re)install is an explicit reset of the app's agents, so the two are not
// told apart. Agents the manifest no longer declares stay disabled — the app
// does not provide them.
func SyncAppOnInstall(reg *apphost.Registry, appID string) error {
	if err := SyncApp(reg, appID); err != nil {
		return err
	}
	if reg == nil {
		return nil
	}
	m, ok := reg.Get(appID)
	if !ok {
		return nil
	}
	for i := range m.Agents {
		a := findBySource(appID, m.Agents[i].ID)
		if a == nil || !a.Disabled {
			continue
		}
		if err := agentstore.SetAgentDisabled(a.ID, false); err != nil {
			return err
		}
		model.UpdateAgent(a.ID, func(x *model.Agent) { x.Disabled = false })
		slog.Info("app agent enabled on install", "agent", a.ID, "app", appID)
	}
	return nil
}

func disableOrphan(a *model.Agent) error {
	if a.ID == model.GetDefaultAgentID() {
		return fmt.Errorf("app agent %q is the default agent and cannot be disabled", a.Name)
	}
	if a.Disabled {
		return nil
	}
	if err := agentstore.SetAgentDisabled(a.ID, true); err != nil {
		return err
	}
	model.UpdateAgent(a.ID, func(x *model.Agent) { x.Disabled = true })
	slog.Info("app agent disabled: its app no longer provides it", "agent", a.ID, "app", a.SourceApp)
	return nil
}

func syncOne(reg *apphost.Registry, m *apphost.Manifest, a *apphost.AppAgent, appDir string) error {
	prompt, err := readPrompt(a, appDir)
	if err != nil {
		return err
	}
	av := readAvatar(reg, m.ID, a.Avatar, appDir)
	skills, skillsOff := skillChecklist(a, appDir)
	mcp := mcpPolicy(m, a)
	manifestTools := toolPolicy(a.Tools)

	existing := findBySource(m.ID, a.ID)
	if existing == nil {
		return createAgent(m, a, prompt, av, skills, skillsOff, mcp, manifestTools)
	}
	return updateAgent(existing, a, prompt, av, skills, skillsOff, mcp, manifestTools)
}

func createAgent(m *apphost.Manifest, a *apphost.AppAgent, prompt, av string, skills, skillsOff []string, mcp model.MCPServerPolicy, manifestTools model.ToolPolicy) error {
	def := model.GetAgent(model.GetDefaultAgentID())
	if def == nil {
		return ErrNoDefaultAgent
	}

	id := agentID(m.ID, a.ID)
	if other := model.GetAgent(id); other != nil {
		return fmt.Errorf("agent id %q is already used by %q", id, other.Name)
	}

	// The app declares the three grants; the default agent supplies the rest of
	// the policy (budgets, work-dir restriction) so the new agent starts with
	// the same operating envelope as the AI it was cloned from.
	policy := def.ToolPolicy
	policy.Allow = append([]string(nil), manifestTools.Allow...)
	policy = policy.Normalized()

	// The app agent runs on the SAME HARNESS as the default agent (design #15):
	// the vendor, ACP command, model list and capability snapshot are that
	// harness row's, not the agent's. Only the persona and the app's grants are
	// set here; everything AI-side is derived from the harness at load time.
	agent := &model.Agent{
		ID:                      id,
		Name:                    a.Name,
		Specialty:               a.Description,
		HarnessID:               def.HarnessID,
		ProviderID:              def.ProviderID,
		PreferredModel:          def.PreferredModel,
		ThinkingEffort:          def.ThinkingEffort,
		PreferredThinkingEffort: def.PreferredThinkingEffort,
		AutoApprove:             def.AutoApprove,
		CustomSystemPrompt:      prompt,
		Avatar:                  av,
		SortOrder:               agentstore.NextSortOrder(),
		MCPServers:              mcp,
		ToolPolicy:              policy,
		SkillAllow:              skills,
		SkillUnpicked:           skillsOff,
		SourceApp:               m.ID,
		SourceKey:               a.ID,
	}

	if err := agentstore.SaveAgent(store.WriteDB(), agent); err != nil {
		return err
	}
	// AddAgent recomputes the backend-derived fields (including the composed
	// prompt) before publishing, so nothing has to be assigned here.
	model.AddAgent(agent)
	slog.Info("app agent created", "agent", agent.ID, "app", m.ID, "harness", agent.HarnessID)
	return nil
}

func updateAgent(existing *model.Agent, a *apphost.AppAgent, prompt, av string, skills, skillsOff []string, mcp model.MCPServerPolicy, manifestTools model.ToolPolicy) error {
	fields := agentstore.AppAgentFields{
		Name:             a.Name,
		Specialty:        a.Description,
		CustomPrompt:     prompt,
		Avatar:           av,
		SkillAllow:       skills,
		SkillUnpicked:    skillsOff,
		MCPServers:       mcp,
		ToolPolicy:       existing.ToolPolicy,
		ToolPolicyCustom: existing.ToolPolicyCustom,
	}

	// The three grants are app-owned only until the user edits them. When they
	// have not, merge the manifest's allow set into the live policy so the
	// user's budgets and work-dir restriction survive.
	var mergedTools *model.ToolPolicy
	if !existing.ToolPolicyCustom {
		merged := existing.ToolPolicy
		merged.Allow = append([]string(nil), manifestTools.Allow...)
		merged = merged.Normalized()
		fields.ToolPolicy = merged
		mergedTools = &merged
	}

	if fields.Matches(existing) {
		return nil
	}

	if err := agentstore.UpdateAppAgentFields(existing.ID, a.Name, a.Description, prompt, av, skills, skillsOff, mcp); err != nil {
		return err
	}
	if mergedTools != nil {
		if err := agentstore.UpdateAppAgentToolPolicy(existing.ID, *mergedTools); err != nil {
			return err
		}
	}

	model.UpdateAgent(existing.ID, func(x *model.Agent) {
		x.Name = a.Name
		x.Specialty = a.Description
		x.CustomSystemPrompt = prompt
		x.Avatar = av
		x.SkillAllow = skills
		x.SkillUnpicked = skillsOff
		x.MCPServers = mcp
		if mergedTools != nil {
			x.ToolPolicy = *mergedTools
		}
	})
	// 勾选清单真的变了：注入缓存只按 agentID+projectPath 存，不自动感知清单变化，
	// 必须显式清一次，否则已缓存的会话继续按旧勾选跑。
	skill.Global().Invalidate()
	slog.Info("app agent updated", "agent", existing.ID, "app", existing.SourceApp)
	return nil
}

// DeleteForApp removes every agent owned by appID, handing their conversations
// to the default agent. It is called by the uninstall flow BEFORE the directory
// is removed: a refusal (running session, agent is the default) must leave the
// app installed and untouched.
func DeleteForApp(appID string) error {
	var rows []*model.Agent
	for _, a := range model.GetAgentList() {
		if a.SourceApp == appID {
			rows = append(rows, a)
		}
	}
	if len(rows) == 0 {
		return nil
	}

	defID := model.GetDefaultAgentID()
	replacement := model.GetAgent(defID)
	for _, a := range rows {
		if a.ID == defID {
			return fmt.Errorf("app agent %q is the default agent; change the default before uninstalling", a.Name)
		}
		if replacement == nil || replacement.ID == a.ID {
			return fmt.Errorf("no replacement agent is available to take over the conversations of %q", a.Name)
		}
		running, err := service.AgentHasRunningSessions(a.ID)
		if err != nil {
			return err
		}
		if running {
			return fmt.Errorf("agent %q is running a conversation; try again when it finishes", a.Name)
		}
		if _, err := service.DeleteAgentWithTakeover(a, replacement); err != nil {
			return err
		}
		if a.SupportsACP() {
			ai.GetACPConnManager().CloseConnsByAgentID(a.ID)
		}
		// The cached capability record outlives the row; a re-install reuses
		// the id, so it must not be served as the new agent's model list.
		// Dropped BEFORE the agent leaves the roster, which is where Forget
		// resolves its harness from.
		ai.GetAgentCapabilityRegistry().Forget(a.ID)
		model.DeleteAgent(a.ID)
		slog.Info("app agent deleted with app", "agent", a.ID, "app", appID)
	}
	return nil
}

// Resolve finds one of an app's agents by either the manifest key or the
// platform agent id. Disabled agents are returned too: the caller decides
// whether "disabled" means "refuse" or "still show it in a management list".
func Resolve(appID, ref string) *model.Agent {
	if a := findBySource(appID, ref); a != nil {
		return a
	}
	if a := model.GetAgent(ref); a != nil && a.SourceApp == appID {
		return a
	}
	return nil
}

// SummariesFor is what an app page sees about its own agents: the active rows
// plus the per-agent welcome module from the manifest. Order follows the agent
// list (sort_order), so the app shows the same order as the picker.
//
// It takes the manifest rather than an app id on purpose. The welcome page is
// per agent and lives in the manifest, not on the row; a caller that only has
// an id would silently return summaries without it.
func SummariesFor(m *apphost.Manifest) []Summary {
	if m == nil {
		return nil
	}
	welcome := make(map[string]string, len(m.Agents))
	for _, a := range m.Agents {
		if a.Welcome != "" {
			welcome[a.ID] = a.Welcome
		}
	}
	out := make([]Summary, 0)
	for _, a := range model.GetAgentList() {
		if a.SourceApp != m.ID || a.Disabled {
			continue
		}
		out = append(out, Summary{
			ID:          a.SourceKey,
			AgentID:     a.ID,
			Name:        a.Name,
			Description: a.Specialty,
			Avatar:      avatarSrc(a.Avatar),
			Welcome:     welcome[a.SourceKey],
		})
	}
	return out
}

// avatarSrc converts the stored avatar into something an <img src> accepts.
// A stored avatar is either a data URI (uploaded raster) or a raw SVG string
// (the DiceBear form); a page cannot put the raw string in a src, so it is
// wrapped here — the same thing the settings UI does before rendering.
func avatarSrc(v string) string {
	if v == "" || strings.HasPrefix(v, "data:") {
		return v
	}
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(v))
}

func findBySource(appID, key string) *model.Agent {
	for _, a := range model.GetAgentList() {
		if a.SourceApp == appID && a.SourceKey == key {
			return a
		}
	}
	return nil
}

func agentID(appID, key string) string { return "app." + appID + "." + key }

func canonicalSkills(names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, model.CanonicalSkillName(n))
	}
	return model.NormalizeSkillNames(out)
}

// mcpPolicy builds the MCP checklist the manifest implies for one agent.
//
// 清单里的 mcp[] 只是这个智能体的初始勾选：点名的勾上，同一个应用里没点名的
// 取消（应用自带的资源默认勾上，不取消就会全给）。应用之外的资源（ClawBench
// 内置、用户自己配的全局服务）不写进名单，走默认表——跟普通智能体一样。
//
// 每次应用同步（安装 / 升级 / 列表刷新）都按清单重写，用户改过的选择会被覆盖，
// 这是既定规则（界面有提示）。
func mcpPolicy(m *apphost.Manifest, a *apphost.AppAgent) model.MCPServerPolicy {
	declared := make(map[string]bool, len(a.MCP))
	for _, n := range a.MCP {
		declared[n] = true
	}
	policy := model.MCPServerPolicy{}
	for _, s := range m.MCP {
		if declared[s.Name] {
			policy.Picked = append(policy.Picked, s.Name)
			continue
		}
		policy.Unpicked = append(policy.Unpicked, s.Name)
	}
	return policy.Normalized()
}

// skillChecklist builds the skill checklist the manifest implies for one agent.
//
// 清单里的 skills 只是初始勾选：点名的勾上，应用目录里没点名的技能取消（应用
// 自带的技能默认勾上）。应用之外的技能（ClawBench 自带、你主动加的、扫描发现的）
// 不写进名单，走默认表——跟普通智能体一样。
func skillChecklist(a *apphost.AppAgent, appDir string) (picked, unpicked []string) {
	declared := make(map[string]bool, len(a.Skills))
	for _, n := range canonicalSkills(a.Skills) {
		declared[n] = true
		picked = append(picked, n)
	}
	for _, name := range appSkillNames(appDir) {
		key := model.CanonicalSkillName(name)
		if !declared[key] {
			unpicked = append(unpicked, key)
		}
	}
	return model.NormalizeSkillNames(picked), model.NormalizeSkillNames(unpicked)
}

// appSkillNames lists the skill names under <appDir>/skills.
//
// Uses the skill registry's own scan rather than reading the directory here:
// the scanner recurses into subdirectories and identifies a skill by the
// frontmatter `name`, so a hand-rolled ReadDir (direct children only, and
// keyed by directory name) missed both a nested skill and one whose directory
// name differs from its `name` — those came back unlisted in `unpicked` and
// were therefore injected by default.
func appSkillNames(appDir string) []string {
	dir := filepath.Join(appDir, "skills")
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return nil
	}
	found, _ := skill.ScanDirReport(dir, skill.Source{Kind: skill.SourceApp, Dir: dir})
	out := make([]string, 0, len(found))
	for _, s := range found {
		if s.Name != "" {
			out = append(out, s.Name)
		}
	}
	return out
}

// toolPolicy converts the three manifest switches into the platform's policy
// shape. Exec implies write, write implies read — the same closure the built-in
// agent's own editor applies.
func toolPolicy(t *apphost.AppAgentTools) model.ToolPolicy {
	var allow []string
	if t != nil {
		if t.Exec {
			allow = append(allow, model.CapExec)
		}
		if t.Write {
			allow = append(allow, model.CapFSWrite)
		}
		if t.Read {
			allow = append(allow, model.CapFSRead)
		}
	}
	return model.ToolPolicy{Allow: allow}.Normalized()
}

func readPrompt(a *apphost.AppAgent, appDir string) (string, error) {
	if strings.TrimSpace(a.Prompt) != "" {
		return a.Prompt, nil
	}
	p, err := apphost.ResolveExistingPath(appDir, a.PromptFile)
	if err != nil {
		return "", fmt.Errorf("promptFile: %w", err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return "", fmt.Errorf("read promptFile: %w", err)
	}
	if len(data) > apphost.MaxAppAgentPromptBytes {
		return "", fmt.Errorf("promptFile is larger than 32KB")
	}
	if !utf8.Valid(data) {
		return "", fmt.Errorf("promptFile is not UTF-8")
	}
	if model.PromptLooksLikeOverride(string(data)) {
		return "", fmt.Errorf("promptFile tries to override the platform instructions")
	}
	return string(data), nil
}

// readAvatar turns the declared file into the stored form: raw SVG for SVG,
// a data URI for raster. Anything unreadable, unsupported or too large falls
// back to the app icon, then to the built-in glyph. Decoration must never block
// an install.
func readAvatar(reg *apphost.Registry, appID, rel, appDir string) string {
	fallback := reg.IconDataURL(appID)
	if rel == "" {
		return fallback
	}
	p, err := apphost.ResolveExistingPath(appDir, rel)
	if err != nil {
		return fallback
	}
	st, err := os.Stat(p)
	if err != nil || st.IsDir() || st.Size() > avatar.MaxBytes {
		return fallback
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return fallback
	}
	switch strings.ToLower(filepath.Ext(p)) {
	case ".svg":
		if avatar.Validate(data) {
			return string(data)
		}
	case ".png", ".jpg", ".jpeg", ".webp":
		mime := "image/png"
		switch strings.ToLower(filepath.Ext(p)) {
		case ".jpg", ".jpeg":
			mime = "image/jpeg"
		case ".webp":
			mime = "image/webp"
		}
		encoded := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
		if len(encoded) <= avatar.MaxBytes && avatar.Validate([]byte(encoded)) {
			return encoded
		}
	}
	return fallback
}
