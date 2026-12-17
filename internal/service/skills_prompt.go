package service

import (
	"strings"

	"clawbench/internal/model"
	"clawbench/internal/skill"
)

// skills_prompt.go holds the single place the cross-agent skill table is
// appended to an agent's system prompt.
//
// Every producer of ai.ChatRequest.SystemPrompt must call AppendSkillsSection:
// service/chat_request.go (direct sends, queue drain, push, and the deep
// self-test, which goes through BuildChatRequest) and service/scheduler.go
// (scheduled tasks, which build the request directly instead of going through
// BuildChatRequest). Keeping the append in one helper is what makes those paths
// unable to drift — internal/service/skills_prompt_test.go pins both calls.
//
// The section is NOT baked into model.Agent.RuntimeSystemPrompt: that value is
// composed once at load time, so a skill installed afterwards (or a git sync)
// would never show up until a restart.

// AppendSkillsSection appends the deduplicated skill table for agentID to a
// system prompt. Returns the input unchanged when there is nothing to inject.
//
// projectPath scopes the table to the session's project: its
// <projectPath>/.agents/skills entries are included (at project priority) and
// no other project's are. An empty projectPath yields the global table only.
//
// The wording of the "how to open one" line depends on agentHasSkillTool: the
// built-in agent has skill_list/skill_read, and telling it to fetch a path with
// `read` would send it straight into the work-dir fence. Every other backend
// keeps the path-based wording, because that is all those CLIs have.
//
// This is safe to call on every turn; the registry caches the per-agent (and
// per-project) result and only rescans on an explicit Invalidate.
func AppendSkillsSection(systemPrompt, agentID, projectPath string) string {
	if agentID == "" {
		return systemPrompt
	}
	injected := skill.Global().InjectedForProject(agentID, projectPath)
	section := skill.BuildSystemPromptSection(injected, agentHasSkillTool(agentID))
	if section == "" {
		return systemPrompt
	}
	// Standing rules: managed skills were reviewed and approved by the user, so
	// the model is told to follow them without waiting to be asked. This is the
	// one place a skill is elevated above "read me when relevant" — and it is
	// opt-out (`self_improve.inject_pinned`), because a long managed list would
	// otherwise crowd the prompt.
	if cfg := model.ConfigInstance.SelfImprove; cfg.Enabled && cfg.InjectPinned {
		var names []string
		for _, s := range injected {
			if s.Source.Managed {
				names = append(names, s.Name)
			}
		}
		if len(names) > 0 {
			section += "\nStanding rules from the user (skills managed by self-improve): " +
				strings.Join(names, ", ") + ". Follow them without being asked.\n"
		}
	}
	if systemPrompt == "" {
		return section
	}
	return systemPrompt + "\n\n" + section
}

// agentHasSkillTool reports whether this agent's backend ships skill_list /
// skill_read, i.e. whether the table must name that tool instead of the path.
//
// Read from BackendSpec.HostsSkillTools rather than comparing backend ids: the
// backend differences in this codebase are expressed as capability bits, and a
// second `== "builtin"` comparison elsewhere is exactly how the two instructions
// drift apart.
//
// Keyed on the BACKEND, not on whether skills happen to be ticked: the tools
// exist for as long as the backend does (internal/agentcore/run.go registers
// them from Spec.Skills, which the built-in backend always sets), so the table's
// instruction must not change wording between turns.
func agentHasSkillTool(agentID string) bool {
	agent := model.GetAgent(agentID)
	if agent == nil {
		return false
	}
	spec := model.FindSpecByBackend(agent.Backend)
	return spec != nil && spec.HostsSkillTools
}
