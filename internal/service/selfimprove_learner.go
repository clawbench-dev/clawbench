package service

import (
	"context"
	"strings"
	"time"

	"clawbench/internal/agentcore"
	"clawbench/internal/agentcore/tools"
	"clawbench/internal/builtintask"
	"clawbench/internal/model"
	"clawbench/internal/selfimprove"
)

// selfImproveMaxInputTokens derives the context window one learning pass runs
// with: self_improve.max_input_tokens when the user set it, otherwise 75% of
// the model's context window capped at 600k (the documented default). A
// non-positive model window with no configured cap leaves compaction off.
func selfImproveMaxInputTokens(configured, modelWindow int) int {
	if configured > 0 {
		return configured
	}
	if modelWindow <= 0 {
		return 0
	}
	window := modelWindow * 3 / 4
	if window > 600_000 {
		window = 600_000
	}
	return window
}

// selfImproveDefaultContextWindow is the conservative window used when the
// model's catalog entry gives no context size (unknown/custom model): the pass
// still compacts instead of letting the conversation grow unchecked.
const selfImproveDefaultContextWindow = 128_000

// selfImproveModelWindow is the context window of the model a pass will call,
// so the derived max_input_tokens follows the same model the run uses (the
// override when one is configured, else the built-in agent's default).
// A model the catalog cannot size (custom endpoint, stale catalog) falls back
// to selfImproveDefaultContextWindow rather than 0, which would silently turn
// compaction off.
func selfImproveModelWindow(modelOverride string) int {
	agent := model.GetAgent(builtintask.BuiltinAgentID)
	if strings.TrimSpace(modelOverride) == "" && agent != nil {
		modelOverride = agent.DefaultModelID()
	}
	if w := model.ModelTokenWindowForAgent(agent, modelOverride); w > 0 {
		return w
	}
	return selfImproveDefaultContextWindow
}

// The learning agent, service-side: it owns the built-in agent, so this is where
// the self-improve loop's SessionLearner is implemented.
//
// Design (docs/plans/2026-12-15-self-improve-builtin-agent-design.md) §5: the
// loop exports one archived conversation to a file, and this runs a built-in
// agent over it with the skill_* and memory_* tools in hand. It reads, decides
// and writes — there is no review queue in between any more.
//
// It rides the normal background-task entry (RunBuiltinAgentTask): no chat
// session, no WS events, no user watching. What makes it different is the tool
// set and the fence built below.

// selfImproveMaxSubagents bounds the helpers one learning pass may spawn: the
// job is small, and an unbounded task tool can spawn without limit.
const selfImproveMaxSubagents = 2

// selfImproveLearnRounds / Calls bound one session's pass. Generous on purpose:
// reading a long transcript takes several tool calls, and a pass that gives up
// halfway leaves the library half-updated.
const (
	selfImproveLearnRounds = 24
	selfImproveLearnCalls  = 80
)

// SelfImproveLearnerAdapter implements selfimprove.SessionLearner.
type SelfImproveLearnerAdapter struct{}

// NewSelfImproveLearner returns the adapter installed on the self-improve loop.
func NewSelfImproveLearner() selfimprove.SessionLearner { return SelfImproveLearnerAdapter{} }

// Learn runs one learning pass over one conversation.
func (SelfImproveLearnerAdapter) Learn(ctx context.Context, spec selfimprove.LearnSpec) (selfimprove.LearnOutcome, error) {
	var w writes
	task := builtintask.BuiltinAgentTask{
		SystemPrompt: spec.SystemPrompt,
		Prompt:       spec.Prompt,
		WorkDir:      spec.WorkDir,
		AllowedPaths: spec.AllowedPaths,
		// The fence: file read + file write, and NO shell. exec would make the
		// work-dir fence meaningless (one `cat` reads the whole disk), so the
		// run is limited to what the policy can actually confine.
		Policy: model.ToolPolicy{
			Allow: []string{model.CapFSRead, model.CapFSWrite},
			// The work-dir fence is what makes AllowedPaths mean anything.
			RestrictToWorkDir: true,
			MaxRounds:         selfImproveLearnRounds,
			MaxToolCalls:      selfImproveLearnCalls,
			MaxSubagents:      selfImproveMaxSubagents,
		},
		Skills:     spec.Skills,
		SkillWrite: &spec.SkillWriter,
		// The skill_write tool's read-mark set is created by the engine and
		// shared with skill_read, so "read before write" holds without the
		// caller wiring two tools together.
		ExtraTools: []tools.Tool{
			tools.MemoryWriteTool{
				Store:     spec.MemoryStore,
				Scope:     spec.MemoryScope,
				ProjectID: spec.ProjectID,
				SessionID: spec.SessionID,
			},
		},
		Timeout: selfImproveLearnTimeout(),
		Model:   selfImproveModelOverride(),
	}
	task.SkillWriteCreate = spec.AllowCreateSkill
	task.SkillWriteCreateDir = spec.CreateDir
	// The two budget knobs from the settings page:
	//   - max_skill_writes caps the successful skill_write calls per pass;
	//   - max_input_tokens sets the context window the pass compacts against
	//     (0 = 75% of the model window, capped at 600k).
	siCfg := model.ConfigInstance.SelfImprove
	task.SkillWriteMaxWrites = siCfg.MaxSkillWrites
	task.ContextWindow = selfImproveMaxInputTokens(siCfg.MaxInputTokens, selfImproveModelWindow(task.Model))

	text, res, err := builtintask.RunBuiltinAgentTaskStats(ctx, task, countWrites(&w))
	if err != nil {
		return selfimprove.LearnOutcome{Error: err.Error()}, err
	}
	// The agent's closing text is its own report ("nothing to save", or what it
	// changed). The pass log keeps it.
	//
	// Rounds / ToolCalls and the two write counts come from the run itself, so
	// the pass log tells a pass that wrote something apart from one that did
	// nothing. They are counted from the tool results, not from the closing
	// sentence: a model that says it saved something it never wrote is exactly
	// the case this has to survive.
	return selfimprove.LearnOutcome{
		Rounds:        res.Rounds,
		ToolCalls:     res.ToolCalls,
		SkillsWritten: w.skills,
		MemoryWritten: w.memories,
		Report:        strings.TrimSpace(text),
	}, nil
}

// writes counts the successful skill_write / memory_write calls of one pass.
type writes struct {
	skills   int
	memories int
}

// countWrites returns the event hook that fills a writes counter.
//
// Only a call that SUCCEEDED counts: a refused skill_write (a skill the loop
// does not own, a patch that matched nothing) is the tool working correctly,
// not a change to the library.
func countWrites(w *writes) func(agentcore.Event) {
	return func(ev agentcore.Event) {
		if ev.Kind != agentcore.EventToolEnd || ev.ToolIsError || ev.ParentToolCallID != "" {
			return
		}
		switch ev.ToolName {
		case "skill_write":
			w.skills++
		case "memory_write":
			w.memories++
		}
	}
}

// selfImproveLearnTimeout bounds one session's pass. It follows the feature's
// own max_duration so a stuck run cannot hold the whole night.
func selfImproveLearnTimeout() time.Duration {
	if d, err := time.ParseDuration(model.ConfigInstance.SelfImprove.MaxDuration); err == nil && d > 0 {
		return d
	}
	return 30 * time.Minute
}

// selfImproveModelOverride resolves the 自我提升模型 — the helper-model scene
// that decides which model a learning pass runs on
// (`helper_model.tasks.self_improve`, falling back to the 通用辅助模型).
//
// The id is returned provider-scoped ("p7:model"): the scene names its own
// provider, and a bare id would be read as "the built-in agent's bound
// provider", which is a different endpoint than the one the user picked.
//
// Empty means "no helper model configured at all" (or only a legacy endpoint
// with no provider, which cannot be addressed provider-scoped) — the pass then
// falls back to the built-in agent's own model, which is what every install had
// before this scene existed. A silently wrong endpoint would be worse than
// either.
func selfImproveModelOverride() string {
	cfg := model.ResolveHelperModelConfig(model.SummaryTaskSelfImprove)
	if !cfg.SummaryConfigured() {
		return ""
	}
	modelID := strings.TrimSpace(cfg.SummaryModel())
	if modelID == "" {
		return ""
	}
	if pid := cfg.ProviderID; pid != nil && *pid > 0 {
		return model.ProviderScopedModelID(*pid, modelID)
	}
	// No provider bound (only possible via a legacy helper_model.api endpoint
	// block, since clearing the provider also clears api/format): a bare model
	// id would be read against the built-in agent's own provider, which is a
	// different endpoint than the user configured. Fall back to the agent's own
	// model rather than silently calling the wrong provider.
	return ""
}
