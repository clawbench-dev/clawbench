package agentcore

import (
	"encoding/json"
	"fmt"
	"strings"

	"clawbench/internal/agentcore/llm"
	"clawbench/internal/agentcore/tools"
	"clawbench/internal/model"
)

const (
	// taskToolName is the tool the model calls to delegate work.
	taskToolName = "task"
	// maxSubagentDepth bounds recursion. 1 means the top-level turn may spawn
	// sub-agents, and a sub-agent may not spawn another. Raising it is a
	// one-line change; the budget and event attribution are already built for
	// more than one level.
	maxSubagentDepth = 1
	// MaxSubagentReportRunes bounds the report handed to the parent. A child
	// that pastes a whole file into its report would otherwise eat the parent's
	// context — the exact cost delegation is meant to avoid.
	MaxSubagentReportRunes = 32 * 1024

	// Argument names, shared by the schema and the decoder so the two cannot
	// drift.
	taskArgDescription = "description"
	taskArgPrompt      = "prompt"
	taskArgModel       = "model"
	taskArgMode        = "mode"

	// JSON-schema keys and the string type name, shared by the built-in tool
	// specs so the repeated literals stay in one place.
	schemaKeyType        = "type"
	schemaKeyDescription = "description"
	schemaTypeString     = "string"
)

// DelegationModel is one resolved delegation target: a model a sub-task may
// run on, plus the user's condition for using it.
//
// The backend fills this in (it is the only layer that knows providers and
// endpoints); this package only swaps the fields over on a child Spec. The
// client's own Model() is not consulted for the argument value — ID is the
// model id the user configured and the id the model passes back.
type DelegationModel struct {
	// ID is the model id the task tool's `model` argument accepts. It is the
	// user's configured pick (provider-scoped for the built-in agent).
	ID string
	// Prompt is the user's condition: when to use this model.
	Prompt string
	// Client is the model endpoint for this delegation model.
	Client llm.Client
	// ContextWindow is this model's context window in tokens (0 = unknown).
	ContextWindow int
	// MaxOutputTokens caps one reply on this model (0 = client default).
	MaxOutputTokens int
	// Summarize is this model's compaction summarizer.
	Summarize SummarizeFunc
	// ThinkingEffort is the reasoning level this delegation model runs at
	// ("" = auto / let the model decide). Per model, not inherited from the
	// parent: the parent's level may not be supported here.
	ThinkingEffort string
}

// subagentRole is appended to the parent's system prompt for a child run.
//
// It is a section rather than prose because a model reads a tagged list as
// rules to follow. The four facts are the ones a child gets wrong without
// being told: there is no user to ask, ambiguity must not stall it, it cannot
// recurse, and the parent needs a report rather than a restatement of the task.
const subagentRole = `<role>
You are a sub-agent. Another agent spawned you to complete ONE task.
You have no user: do not ask questions and do not wait for confirmation.
If something is ambiguous, state the assumption and proceed.
You cannot delegate to another sub-agent.
Other sub-agents may be working in the same repository at the same time: touch only what your task names, and do not undo or reformat anything outside it.
When you finish, reply with a concise report: what you did, what you found (with file paths), and anything the parent must know. Do not restate the task.
</role>`

// taskTool delegates one self-contained task to a fresh sub-agent.
//
// It lives in this package rather than tools because it needs the parent's
// runner (client, policy, system prompt, shared budget, event channel) — the
// tools package is a leaf and must stay one.
type taskTool struct {
	r *runner
}

// Name reports the tool identifier the model calls.
func (t *taskTool) Name() string { return taskToolName }

// ParallelSafe declares that a `task` call may run beside the other calls of
// its batch.
//
// It is safe for the same reason a read is: the calls of ONE batch are what the
// model declared independent by asking for them together. Whether the work
// really is independent is the model's judgement — and it is the only one who
// has it, since one sub-agent looks exactly like another from here. A child
// that must NOT run beside another (a task told to edit the same files) is
// requested in its own reply, after the previous report came back.
//
// What a mutation in the same batch still buys: any tool that writes files or
// spawns a shell is NOT parallel-safe, so a batch that contains one of those
// stays sequential no matter what the model asked for (see batchParallelSafe).
// The parallel fan-out itself is capped by Policy.ParallelSubagents inside
// runBatchConcurrently.
//
// What this DOES expose, and accepts: a read/glob/grep in the same batch runs
// beside a child that may be writing files, so the parent's read can see a file
// mid-write. Making a batch containing `task` sequential instead would serialize
// the most common fan-out of all ("read this, delegate those two"), and the
// model did put them in one reply — see the design doc's "接受的代价".
func (t *taskTool) ParallelSafe() bool { return true }

// Snippet is the one-line "what is this for" in the system prompt's tool list.
func (t *taskTool) Snippet() string {
	return "delegate a self-contained subtask to a fresh sub-agent and get its report"
}

// Guidelines are the usage rules rendered into the prompt.
func (t *taskTool) Guidelines() []string {
	return []string{
		"Use task for independent work that would flood this conversation with intermediate output " +
			"(broad searches, multi-file surveys). Do not use it for a single read or grep you can do in one call.",
		"The sub-agent does not see this conversation. Put every fact it needs in the prompt.",
		"You decide whether sub-agents run one at a time or side by side: " +
			"tasks that do not depend on each other, and do not touch the same files, go in ONE reply as several " +
			"task calls and they run at the same time. When the next task needs the previous report, or two tasks " +
			"would edit the same files, send ONE task, wait for its report, then send the next.",
		"When you send several tasks at once, give each one its own scope (different directories or modules) " +
			"and say in its prompt what the others are working on, so they do not overwrite each other. " +
			"Keep the prompts compact: a reply that hits the output limit runs NONE of its tool calls.",
		"A sub-task can be given LESS permission than you have: pass mode \"read\" for research and " +
			"code reading that needs no changes (no writing, no shell), mode \"write\" to allow file edits " +
			"but no shell. Omit mode when the task needs a shell or you are unsure. A sub-task never gets " +
			"more permission than you.",
	}
}

// Spec declares the tool to the model.
//
// The optional arguments are declared ONLY when they mean something: `mode`
// always (it only narrows), `model` only when the agent has at least one
// effective delegation model — its enum is the delegation ids themselves, so
// an id that is not configured is refused by argument validation before the
// tool runs, and a model with no delegation model is never told about one.
func (t *taskTool) Spec() tools.Spec {
	props := map[string]any{
		taskArgDescription: map[string]any{
			schemaKeyType:        schemaTypeString,
			schemaKeyDescription: "A short (3-6 word) label for the task, shown on the card.",
		},
		taskArgPrompt: map[string]any{
			schemaKeyType:        schemaTypeString,
			schemaKeyDescription: "The complete brief: background, scope, and the expected output.",
		},
		taskArgMode: map[string]any{
			schemaKeyType: schemaTypeString,
			"enum":        []any{model.ModeRead, model.ModeWrite},
			"description": "Optional permission for this sub-task: \"read\" = read files only (no writing, no shell); " +
				"\"write\" = read and write files but no shell. Omit to use the same permissions as you. " +
				"A sub-task can never get more permissions than you have.",
		},
	}
	if t.r != nil && len(t.r.spec.Delegations) > 0 {
		ids := make([]any, 0, len(t.r.spec.Delegations))
		for _, d := range t.r.spec.Delegations {
			ids = append(ids, d.ID)
		}
		props[taskArgModel] = map[string]any{
			schemaKeyType: schemaTypeString,
			"enum":        ids,
			"description": "Optional: run this sub-task on one of the configured delegation models " +
				"(see the <delegation> section of your instructions). Omit to use your own model.",
		}
	}
	return tools.Spec{
		Name: taskToolName,
		Description: "Delegate one self-contained task to a fresh sub-agent. " +
			"The sub-agent does not see this conversation, so the prompt must contain all the context it needs. " +
			"It returns a report; its intermediate work is not added to this conversation. " +
			"Independent tasks can be delegated in the SAME reply as several task calls and then run at the same time; " +
			"send one task on its own when it depends on the previous report.",
		Parameters: map[string]any{
			"type":       "object",
			"properties": props,
			"required":   []string{taskArgDescription, taskArgPrompt},
		},
	}
}

// Run executes one delegation.
func (t *taskTool) Run(env tools.Env, raw json.RawMessage) tools.Result {
	var args struct {
		Description string `json:"description"`
		Prompt      string `json:"prompt"`
		Model       string `json:"model"`
		Mode        string `json:"mode"`
	}
	if len(raw) == 0 {
		return taskError("no arguments were provided")
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return taskError("arguments are not valid JSON for this tool: " + err.Error())
	}
	args.Prompt = strings.TrimSpace(args.Prompt)
	if args.Prompt == "" {
		return taskError("prompt is required: the sub-agent does not see this conversation, so it needs a complete brief")
	}

	limit := t.r.spec.Policy.Subagents()
	ordinal, ok := t.r.takeSubagentSlot(env.CallID)
	if !ok {
		return taskError(fmt.Sprintf("this turn has already used its %d sub-agents", limit))
	}

	delegation, ok := t.delegationByID(args.Model)
	if args.Model != "" && !ok {
		return taskError(fmt.Sprintf("model %q is not a configured delegation model", args.Model))
	}
	child := t.childSpec(args.Prompt, ordinal, delegation)
	child.Policy = childPolicyForMode(child.Policy, args.Mode)
	report, stopReason, runErr := t.runChild(env, child, delegation != nil)
	report = truncateSubagentReport(strings.TrimSpace(report))

	if runErr != nil {
		text := "The sub-agent failed: " + runErr.Error()
		if report != "" {
			text += "\n\nPartial report:\n" + report
		}
		return tools.Result{Text: text, Display: args.Description, IsError: true}
	}
	if report == "" {
		text := "The sub-agent finished without a report."
		if stopReason == StopMaxRounds || stopReason == StopMaxToolCalls {
			text = "The sub-agent ran out of budget before producing a report."
		}
		return tools.Result{Text: text, Display: args.Description, IsError: true}
	}
	if stopReason == StopMaxRounds || stopReason == StopMaxToolCalls {
		report += "\n\n[The sub-agent ran out of budget before finishing; the report may be incomplete.]"
	}
	return tools.Result{Text: report, Display: args.Description}
}

// reserveSubagentSlots decides, in the order the model wrote the calls, which
// calls of one concurrent batch may become sub-agents, and records each
// decision on the runner by call id (see runner.subagentSlots).
//
// The reservation must happen HERE, on the scheduler goroutine, and not inside
// each task goroutine when it starts: TakeSubagent is first-come-first-served,
// so the call that wins would be whichever goroutine the runtime scheduled
// first. With a per-turn cap of two and three requests, the FIRST request could
// be the one refused while the other two run — and the granted ordinal is also
// the child's prompt-cache key ("<parent>/sub-N"), so the same task could land
// on a different key every time and lose its prefix cache.
func (r *runner) reserveSubagentSlots(calls []llm.ToolCall, taskIdx []int) {
	limit := r.spec.Policy.Subagents()
	slots := make(map[string]int, len(taskIdx))
	for _, i := range taskIdx {
		ordinal := 0
		if n, ok := r.spec.Budget.TakeSubagent(limit); ok {
			ordinal = n
		}
		// A recorded 0 is a refusal: the call runs, finds its decision and
		// returns the error result without asking the ledger again.
		slots[calls[i].ID] = ordinal
	}
	r.subagentSlots = slots
}

// takeSubagentSlot returns the fan-out slot for callID.
//
// A concurrent batch carries a decision made in request order (see
// reserveSubagentSlots). A call that is not from such a batch — a sequential
// batch, a direct call from a test — takes its slot here, where only one
// caller exists and order is not a question.
func (r *runner) takeSubagentSlot(callID string) (int, bool) {
	if ordinal, reserved := r.subagentSlots[callID]; reserved {
		return ordinal, ordinal > 0
	}
	return r.spec.Budget.TakeSubagent(r.spec.Policy.Subagents())
}

// childSpec builds the run for one sub-agent.
//
// The parent's history, compaction summary and timeout are deliberately
// dropped: a child starts clean (isolation is the point) and is bounded by the
// parent's context. Its policy is copied, never widened.
func (t *taskTool) childSpec(prompt string, ordinal int, delegation *DelegationModel) Spec {
	child := t.r.spec
	child.Prompt = prompt
	child.History = nil
	child.HistoryMessageIDs = nil
	child.PriorSummary = ""
	// These measurements and attachments belong to the parent turn. Carrying
	// the parent's token floor makes the child's fresh prompt look artificially
	// full before its first provider measurement; carrying PromptParts resends
	// the parent's images even though the delegated prompt is separate.
	child.PriorContextTokens = 0
	child.PromptParts = nil
	// A child runs its own model loop; the parent's injection mailbox belongs to
	// the parent's turn. Inheriting it would let a message meant for the user's
	// conversation be answered inside a task card.
	child.Injections = nil
	child.Depth = t.r.spec.Depth + 1
	// A sub-agent cannot delegate again (the task tool is absent at this
	// depth), so the delegation list would only add a prompt section the child
	// has no tool to act on.
	child.Delegations = nil
	child.Timeout = 0
	child.SystemPrompt = t.r.spec.SystemPrompt + "\n\n" + subagentRole
	if delegation != nil {
		// Swap the whole model identity, not just the endpoint: the window and
		// output cap gate compaction and the reply budget, and the summarizer
		// must talk to the same endpoint. Reasoning effort is cleared because
		// the parent's level may not be supported by this model.
		child.Client = delegation.Client
		child.ContextWindow = delegation.ContextWindow
		child.MaxOutputTokens = delegation.MaxOutputTokens
		child.Summarize = delegation.Summarize
		child.ThinkingEffort = delegation.ThinkingEffort
	}
	if t.r.spec.SessionID != "" {
		// A distinct cache key: the child's conversation shares no prefix with
		// the parent's, so reusing the key would only pollute the provider's
		// prefix cache.
		child.SessionID = fmt.Sprintf("%s/sub-%d", t.r.spec.SessionID, ordinal)
	}
	return child
}

// runChild drives the child run and forwards its visible events.
//
// Terminal, usage and compaction events are swallowed: forwarding a child's
// done would end the parent's turn, and forwarding its compaction would write
// the child's boundary into the parent's stored summary.
func (t *taskTool) runChild(env tools.Env, child Spec, delegated bool) (string, string, error) {
	var (
		report     strings.Builder
		usage      llm.Usage
		stopReason = StopComplete
		runErr     error
	)

	for ev := range Run(env.Ctx, child) {
		switch ev.Kind {
		case EventText:
			// The report is what the child says after its LAST tool call;
			// earlier text is narration and is discarded when a tool ends.
			report.WriteString(ev.Text)
			t.forward(ev, env.CallID)

		case EventReasoning, EventToolStart, EventToolArgs, EventToolArgsPartial:
			t.forward(ev, env.CallID)

		case EventToolEnd:
			report.Reset()
			t.forward(ev, env.CallID)

		case EventUsage:
			if ev.Usage != nil {
				usage.InputTokens += ev.Usage.InputTokens
				usage.OutputTokens += ev.Usage.OutputTokens
				usage.CacheReadTokens += ev.Usage.CacheReadTokens
				usage.CacheWriteTokens += ev.Usage.CacheWriteTokens
				usage.CacheMissTokens += ev.Usage.CacheMissTokens
				usage.ThoughtTokens += ev.Usage.ThoughtTokens
			}

		case EventCompacted:
			// A child's summary is temporary: the child's conversation is never
			// replayed, so its boundary has no meaning for the parent.

		case EventDone:
			stopReason = ev.StopReason

		case EventError:
			runErr = ev.Err
		}
	}

	// The child's spend belongs to the turn even when it failed — EXCEPT a
	// delegation-model child, whose usage is deliberately not booked at all
	// (not summed into the turn, not attributed to the main model).
	// Under the parent's usage lock: several children report from their own
	// goroutines at the same time, and a bare `+=` lost one report's numbers.
	if !delegated {
		t.r.addUsage(usage)
	}

	// The child's terminal event was swallowed, so close its reasoning block
	// explicitly; otherwise the UI keeps a spinner with no body.
	t.r.emit(Event{Kind: EventReasoningDone, ParentToolCallID: env.CallID})

	if runErr != nil {
		return "", stopReason, runErr
	}
	return strings.TrimSpace(report.String()), stopReason, nil
}

// forward sends one child event to the parent's channel, attributing it to the
// task call unless the child already attributed it to its own child (which can
// only happen once recursion is raised above one level).
func (t *taskTool) forward(ev Event, parent string) {
	if ev.ParentToolCallID == "" {
		ev.ParentToolCallID = parent
	}
	t.r.emit(ev)
}

// taskError is the result shape for a delegation that never started.
func taskError(msg string) tools.Result {
	return tools.Result{Text: msg, IsError: true}
}

// truncateSubagentReport caps the report so one child cannot spend the
// parent's whole context on its own output.
func truncateSubagentReport(s string) string {
	runes := []rune(s)
	if len(runes) <= MaxSubagentReportRunes {
		return s
	}
	return string(runes[:MaxSubagentReportRunes]) + "\n\n[The sub-agent's report was truncated.]"
}

// delegationByID finds the delegation model the model asked for. An empty id
// means "use my own model": nil, true.
func (t *taskTool) delegationByID(id string) (*DelegationModel, bool) {
	if id == "" {
		return nil, true
	}
	for i := range t.r.spec.Delegations {
		if t.r.spec.Delegations[i].ID == id {
			return &t.r.spec.Delegations[i], true
		}
	}
	return nil, false
}

// childPolicyForMode narrows the child's policy according to the task's mode.
// Empty mode keeps the parent's policy as-is; a mode can only REMOVE
// capabilities (ForMode intersects with what the parent already has).
func childPolicyForMode(parent model.ToolPolicy, mode string) model.ToolPolicy {
	if strings.TrimSpace(mode) == "" {
		return parent
	}
	return parent.ForMode(mode)
}
