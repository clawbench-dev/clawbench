package handler

import (
	"net/http"
	"strings"

	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/skill"
)

// agent_skills.go serves the per-agent skill catalog used by the settings page.
//
// It is deliberately separate from GET /api/skills: that endpoint reports every
// discovered skill and the global scan configuration, while this one answers
// "what can THIS agent use" — which skills are built in (read-only), which can
// be injected, and which of those the user has already ticked.

// agentSkillsResponse is the payload of GET /api/agents/{id}/skills.
type agentSkillsResponse struct {
	// Builtin are the agent's own skills (its native directory, excluding the
	// cross-tool shared directory). They are shown read-only: ClawBench never
	// injects them, because the agent already has them.
	Builtin []agentSkillJSON `json:"builtin"`
	// Others are every other source, each carrying its whitelist state.
	Others []agentSkillJSON `json:"others"`
	// ProjectPath is the project whose skills were included (from the cookie).
	// Empty means no project is selected, so project skills are absent; the UI
	// uses this to explain why.
	ProjectPath string `json:"project_path,omitempty"`
}

// agentSkillJSON is one row of the per-agent catalog.
type agentSkillJSON struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	SourceKind  string `json:"source_kind"`
	SourceLabel string `json:"source_label"`
	// Backends are the AI backend IDs whose native directory holds the skill,
	// so the UI can draw the recognizable tool chip. Empty for non-native
	// sources.
	Backends []string `json:"backends,omitempty"`
	// Shared marks the cross-tool .agents/skills directory.
	Shared bool `json:"shared,omitempty"`
	// NameMismatch is true when the frontmatter name disagrees with the
	// directory name (the spec requires them to match).
	NameMismatch bool `json:"name_mismatch,omitempty"`
	// Selected reports whether this name is in the agent's whitelist.
	Selected bool `json:"selected"`
	// Locked marks a row ClawBench cannot toggle: it lives in one of the
	// agent's own native directories (the shared .agents/skills that several
	// backends load themselves). Built-in rows are locked too, but they are
	// reported separately and have no checkbox.
	Locked bool `json:"locked,omitempty"`
}

// ServeAgentSkills handles GET /api/agents/{id}/skills.
func ServeAgentSkills(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/api/agents/")
	agentID := strings.TrimSuffix(path, "/skills")
	if !isValidAgentID(agentID) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}

	configMutex.RLock()
	agent := model.GetAgent(agentID)
	configMutex.RUnlock()
	if agent == nil {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "AgentNotFound")
		return
	}

	// The agent page configures one agent, but project skills are part of what
	// it may inject; include the project the user is currently in (cookie).
	projectPath := middleware.GetProjectFromCookie(r)
	catalog := skill.Global().CatalogFor(agentID, projectPath)
	allow := agent.SkillAllowSet()

	resp := agentSkillsResponse{
		Builtin:     make([]agentSkillJSON, 0, len(catalog.Builtin)),
		Others:      make([]agentSkillJSON, 0, len(catalog.Others)),
		ProjectPath: projectPath,
	}
	for _, s := range catalog.Builtin {
		resp.Builtin = append(resp.Builtin, agentSkillRow(s, true, false))
	}
	for _, s := range catalog.Others {
		// A shared-directory entry is loaded by the agent itself only when the
		// backend declares AutoLoadsNativeSkills; otherwise ClawBench injects it
		// and the checkbox works.
		locked := s.Source.Kind == skill.SourceOwnNative && catalog.AutoLoads
		row := agentSkillRow(s, false, locked)
		row.Selected = allow[model.CanonicalSkillName(s.Name)]
		if s.Source.Kind == skill.SourceApp {
			if agent.SourceApp != "" {
				// An app agent sees only its own app's built-in skills. Legacy
				// apps' global skills and another app's scoped skills are not
				// its built-in and are excluded from injection too.
				if s.Source.AppID != agent.SourceApp {
					continue
				}
			} else if skill.AppAgentScoped(s.Source.AppID) {
				// 这个应用的技能只属于它自己的智能体；别的智能体用不上，
				// 列出来只会让人以为勾上就能用。
				continue
			}
			// App skills are injected regardless of the whitelist for a legacy
			// app, and are fixed for the app's own agents. Showing an unchecked
			// box would claim the skill is off while it is on.
			row.Selected = true
			row.Locked = true
		}
		resp.Others = append(resp.Others, row)
	}

	writeJSON(w, http.StatusOK, resp)
}

// agentSkillRow converts a discovered skill into its wire row. selected is left
// false here; the caller fills it from the whitelist (the built-in group does
// not use it).
func agentSkillRow(s skill.Skill, builtin, locked bool) agentSkillJSON {
	return agentSkillJSON{
		Name:         s.Name,
		Description:  s.Description,
		Path:         s.Path,
		SourceKind:   s.Source.Kind.String(),
		SourceLabel:  skillSourceLabel(s),
		Backends:     backendsFor(s.Source),
		Shared:       s.Source.Shared,
		NameMismatch: s.NameMismatch,
		Locked:       builtin || locked,
	}
}
