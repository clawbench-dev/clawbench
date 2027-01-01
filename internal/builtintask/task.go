package builtintask

import (
	"context"
	"fmt"
	"strings"
	"time"

	"clawbench/internal/agentcore"
	"clawbench/internal/agentcore/llm"
	"clawbench/internal/agentcore/tools"
	"clawbench/internal/i18n"
	"clawbench/internal/model"
)

// BuiltinAgentBackendID mirrors builtin.BackendID.
//
// Duplicated as a constant rather than imported: this package must not depend
// on the backend plugin (which imports ai and model). A drift test pins it.
const builtinAgentBackendID = "builtin"

// BuiltinAgentID is the agent id the built-in backend auto-creates.
//
// The id is the spec id (see model.RefreshAgents), so this is also the id the
// rows in the agents table carry.
const BuiltinAgentID = builtinAgentBackendID

// builtinAgentAvailable reports whether the built-in agent can be used for a
// background task right now.
//
// Three independent things must hold, and each has its own user-facing
// consequence when it does not:
//   - the agent row exists (it is auto-created on startup, so this is "the
//     install is old enough" or "the user deleted it"),
//   - it is not disabled (the user turned it off on purpose),
//   - it has a provider bound (otherwise there is no endpoint to call).
func BuiltinAgentAvailableErr() (*model.Agent, error) {
	return BuiltinAgentForModel("")
}

// builtinAgentForModel is builtinAgentAvailable for a task that may carry a
// model override.
//
// A provider-scoped override ("p7:model") names its own provider, so the
// agent's own binding is not what the run will call — requiring one would
// refuse a task whose model the user configured elsewhere (the self-improvement
// run picks its model on the helper-model page, not on the agent).
func BuiltinAgentForModel(modelOverride string) (*model.Agent, error) {
	agent := model.GetAgent(BuiltinAgentID)
	if agent == nil {
		return nil, fmt.Errorf("the built-in agent is not installed")
	}
	if agent.Disabled {
		return nil, fmt.Errorf("the built-in agent is disabled")
	}
	if _, _, scoped := model.ParseProviderScopedModelID(strings.TrimSpace(modelOverride)); scoped {
		return agent, nil
	}
	// The built-in agent's default model already names a provider (a scoped id
	// from the configured providers, see Agent.DefaultModelID), so a binding is
	// not required — only an absence of both is "nothing to call".
	if agent.Provider() == nil && agent.DefaultModelID() == "" {
		return nil, fmt.Errorf("%s", serviceMessage("BuiltinNoProvider"))
	}
	return agent, nil
}

// serviceMessage renders one message id in the current UI language.
//
// Background tasks have no HTTP request in scope, which is exactly why
// model.Language exists (see its comment in model/config.go).
func serviceMessage(id string) string {
	locale := model.Language
	if locale == "" {
		locale = model.DefaultLanguage
	}
	return i18n.T(i18n.LocalizerForLocale(locale), id)
}

// BuiltinAgentAvailable reports whether the built-in agent can run a task.
func BuiltinAgentAvailable() bool {
	_, err := BuiltinAgentAvailableErr()
	return err == nil
}

// BuiltinAgentTask describes one background task for the built-in agent.
type BuiltinAgentTask struct {
	// Prompt is the user-side instruction (what to produce).
	Prompt string
	// SystemPrompt is the role instruction, before the tool preamble.
	SystemPrompt string
	// WorkDir confines every file the agent may read. Empty means "no file
	// tools", which is the safe default for a task that only needs the text it
	// was handed.
	WorkDir string
	// AllowedPaths widens the confinement beyond WorkDir: extra directories (or
	// files) the file tools may reach. Empty keeps WorkDir as the only allowed
	// path.
	AllowedPaths []string
	// Policy decides which tools exist. Zero value = no tools (text only).
	Policy model.ToolPolicy
	// ExtraTools are caller-supplied tools (the skill_* / memory_* family for
	// the self-improvement run). They travel the same declaration path as the
	// capability-derived ones.
	ExtraTools []tools.Tool
	// Skills, when set, adds the skill_list / skill_read tools.
	Skills tools.SkillLookup
	// SkillWrite, when set, adds the skill_write tool (the one way this run may
	// change a managed skill). Its read-mark set is created by the engine and
	// shared with skill_read, so "read before write" holds without the caller
	// having to wire two tools together.
	SkillWrite *tools.SkillWriter
	// SkillWriteCreate lets skill_write's create action through.
	SkillWriteCreate bool
	// SkillWriteCreateDir is the directory a new skill is written into. Empty
	// means create has nowhere to write and is refused.
	SkillWriteCreateDir string
	// SkillWriteMaxWrites caps how many successful skill_write calls one run
	// may make (0 = unlimited).
	SkillWriteMaxWrites int
	// MaxOutputTokens caps the reply. Zero follows the model.
	MaxOutputTokens int
	// ContextWindow overrides the model's own context window in tokens (the
	// self-improvement pass's max_input_tokens setting). Zero uses the model's
	// published window.
	ContextWindow int
	// Timeout bounds the whole run. Zero means no extra bound.
	Timeout time.Duration
	// Model overrides which model the task runs on. Empty uses the built-in
	// agent's default model (the behavior every earlier background task had).
	//
	// This exists for the self-improvement run, which has its own model choice
	// (the "cheap" one bound in its settings): a task that names a model runs on
	// it, while a task that does not keeps the built-in agent's own binding.
	Model string
}

// RunBuiltinAgentTask runs one background task on the built-in agent and returns
// its final answer.
//
// This is the entry point for internal work (meeting minutes, proofreading,
// skill extraction). It deliberately does NOT go through the chat pipeline: no
// session row, no WS events, no queue. A background task has no user watching
// its intermediate steps, so streaming would be noise — the caller wants the
// answer and the failure reason.
//
// The task is bounded on three axes (rounds, tool calls, wall clock) because
// nobody is there to press stop. See model.ToolPolicy and Task.Timeout.
func RunBuiltinAgentTask(ctx context.Context, task BuiltinAgentTask) (string, error) {
	text, _, err := runBuiltinAgentTask(ctx, task, nil)
	return text, err
}

// RunBuiltinAgentTaskStats is RunBuiltinAgentTask plus the run's own counters
// and a hook for every event.
//
// The self-improvement pass needs both: its pass log reports how many rounds and
// tool calls the agent used, and the write counts come from the tool calls
// themselves rather than from the model's closing sentence.
func RunBuiltinAgentTaskStats(ctx context.Context, task BuiltinAgentTask, onEvent func(agentcore.Event)) (string, agentcore.RunResult, error) {
	return runBuiltinAgentTask(ctx, task, onEvent)
}

// runBuiltinAgentTask is the shared body of both entry points.
func runBuiltinAgentTask(ctx context.Context, task BuiltinAgentTask, onEvent func(agentcore.Event)) (string, agentcore.RunResult, error) {
	agent, err := BuiltinAgentForModel(task.Model)
	if err != nil {
		return "", agentcore.RunResult{}, err
	}

	client, modelID, provider, err := builtinAgentClientForModel(agent, task.Model)
	if err != nil {
		return "", agentcore.RunResult{}, err
	}

	// A caller that sets no budget must not fall through to the provider's
	// default: that default is often smaller than one reasoning round, and the
	// endpoint then cuts the answer off. Same rule as the chat path — and the
	// number comes from the provider row being called, since the same model id
	// is published with different limits by different providers.
	maxOut := task.MaxOutputTokens
	if maxOut <= 0 {
		maxOut = model.OutputTokenBudgetForProvider(provider, modelID)
	}

	spec := agentcore.Spec{
		Client:              client,
		SystemPrompt:        task.SystemPrompt,
		Prompt:              task.Prompt,
		WorkDir:             task.WorkDir,
		AllowedPaths:        task.AllowedPaths,
		Policy:              task.Policy.Normalized(),
		ExtraTools:          task.ExtraTools,
		Skills:              task.Skills,
		SkillWrite:          task.SkillWrite,
		SkillWriteCreate:    task.SkillWriteCreate,
		SkillWriteCreateDir: task.SkillWriteCreateDir,
		SkillWriteMaxWrites: task.SkillWriteMaxWrites,
		MaxOutputTokens:     maxOut,
		Timeout:             task.Timeout,
		ContextWindow:       contextWindowFor(task.ContextWindow, modelID, provider),
	}

	res, err := agentcore.RunSync(ctx, spec, onEvent)
	if err != nil {
		return "", res, err
	}
	// A run that stopped on a budget is not a failure, but it IS an incomplete
	// answer. Returning it silently would hand the caller half a document that
	// looks whole, so a background task treats every non-complete stop as an
	// error — a chat turn can say "reply continue", a generated artifact
	// cannot. The closing round (agentcore.finishWithClosing) usually leaves a
	// note saying what is missing; that note is the error detail rather than
	// being thrown away.
	if res.StopReason != agentcore.StopComplete {
		detail := strings.TrimSpace(res.Text)
		if detail == "" {
			return "", res, fmt.Errorf("the built-in agent stopped before answering (%s)", res.StopReason)
		}
		return "", res, fmt.Errorf("the built-in agent stopped before finishing (%s): %s", res.StopReason, detail)
	}
	// A reply still cut off at the output cap is a prefix. The chat path tells
	// the user and offers "continue"; an artifact has nobody to ask, so it is a
	// failure like any other incomplete run.
	if res.Truncated {
		return "", res, fmt.Errorf("the built-in agent's answer was cut off at the model's output limit")
	}
	return strings.TrimSpace(res.Text), res, nil
}

// contextWindowFor is the context window a task runs with: the caller's
// explicit override when set, otherwise the window the serving provider
// publishes for the model (the catalog consensus across providers only as the
// last fallback).
func contextWindowFor(override int, modelID string, provider *model.Provider) int {
	if override > 0 {
		return override
	}
	return model.ModelTokenWindowForProvider(modelID, provider)
}

// builtinAgentClient resolves the model endpoint for the built-in agent.
//
// The agent's own provider binding is the only source: a background task has no
// per-request override, and silently falling back to the shared summary model
// would produce answers the user cannot account for ("why is this minutes
// document written by a model I never chose?").
func BuiltinAgentClient(agent *model.Agent) (llm.Client, string, error) {
	client, modelID, _, err := builtinAgentClientForModel(agent, "")
	return client, modelID, err
}

// builtinAgentClientForModel is builtinAgentClient with an optional model
// override: when modelOverride is non-empty the task runs on that model instead
// of the agent's default one (the self-improvement run binds its own "cheap"
// model this way).
//
// The override must name a model the bound provider serves — the same rule the
// agent's own default follows — so a stale id is a clear error rather than a
// request the endpoint refuses.
//
// The resolved provider row is returned too: callers need it for values that
// belong to the endpoint rather than to the model id (the output budget).
func builtinAgentClientForModel(agent *model.Agent, modelOverride string) (llm.Client, string, *model.Provider, error) {
	override := strings.TrimSpace(modelOverride)
	modelID := agent.DefaultModelID()
	if override != "" {
		modelID = override
	}
	// A scoped model id names its own provider, so the agent's binding is not
	// required: the built-in agent has none (issue #753) and its default model
	// already carries the provider it was picked from.
	_, _, scoped := model.ParseProviderScopedModelID(modelID)
	if !scoped && agent.Provider() == nil {
		return nil, "", nil, fmt.Errorf("%s", serviceMessage("BuiltinNoProvider"))
	}
	if modelID == "" {
		return nil, "", nil, fmt.Errorf("%s", serviceMessage("BuiltinNoModel"))
	}
	// A task has no per-request override, so its model is the agent's default —
	// which may name another provider (the picker stores provider-scoped ids).
	// Resolving through the model keeps a task on the endpoint the user picked
	// instead of asking the bound provider for a model it never served.
	provider, bareModelID := agent.ResolveProviderForModel(modelID)
	if provider == nil {
		return nil, "", nil, fmt.Errorf("%s", serviceMessage("BuiltinNoProvider"))
	}
	modelID = bareModelID
	client, err := llm.New(llm.Config{
		Protocol:       provider.Protocol,
		WireAPI:        provider.WireAPI,
		BaseURL:        provider.BaseURL,
		APIKey:         provider.APIKey,
		AuthMode:       provider.AuthMode,
		Model:          modelID,
		SupportsVision: model.ModelSupportsVisionForProvider(provider, provider.Protocol, modelID),
		PresetID:       provider.PresetID,
	})
	if err != nil {
		return nil, "", nil, err
	}
	return client, modelID, provider, nil
}
