package agentcore

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"clawbench/internal/agentcore/llm"
	"clawbench/internal/agentcore/tools"
	"clawbench/internal/model"
)

// delegationSpec is a parent with one delegation model whose client is its own
// scriptedClient, so tests can tell which endpoint served the child.
func delegationSpec(t *testing.T, parent, delegated *scriptedClient) Spec {
	t.Helper()
	return Spec{
		Client:  parent,
		Prompt:  "hi",
		WorkDir: t.TempDir(),
		Policy:  model.ToolPolicy{Allow: []string{model.CapFSRead, model.CapFSWrite, model.CapExec}},
		Delegations: []DelegationModel{{
			ID:              "p2:cheap",
			Prompt:          "broad read-only searches",
			Client:          delegated,
			ContextWindow:   111_000,
			MaxOutputTokens: 2222,
		}},
	}
}

// The model argument swaps the whole model identity of the child, not just the
// endpoint: the parent's window, output cap and reasoning level must not leak
// into a sub-task running on another model.
func TestDelegation_ModelArgumentSwapsChildModel(t *testing.T) {
	parent := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		toolRound("call_task", taskToolName, `{"description":"look","prompt":"find it","model":"p2:cheap"}`),
		textRound("parent answer"),
	}}
	delegated := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		textRound("delegated report"),
	}}
	spec := delegationSpec(t, parent, delegated)
	spec.MaxOutputTokens = 9999
	spec.ThinkingEffort = llm.EffortHigh
	spec.ContextWindow = 999_000

	terminal, _ := collect(t, Run(context.Background(), spec))
	if terminal.Kind != EventDone {
		t.Fatalf("expected done, got %v (%v)", terminal.Kind, terminal.Err)
	}
	if delegated.roundCount() != 1 {
		t.Fatalf("the delegated model must serve the child, got %d requests", delegated.roundCount())
	}
	if parent.roundCount() != 2 {
		t.Fatalf("the parent must only run its own two rounds, got %d", parent.roundCount())
	}
	childReq := delegated.request(0)
	if childReq.MaxOutputTokens != 2222 {
		t.Fatalf("the child must use the delegation model's output cap, got %d", childReq.MaxOutputTokens)
	}
	if childReq.ReasoningEffort != "" {
		t.Fatalf("the parent's reasoning level must not leak to the delegation model, got %q", childReq.ReasoningEffort)
	}
	// The report must come back to the parent as the task result.
	if !hasToolResult(parent.request(1), "delegated report") {
		t.Fatal("the parent must receive the delegated child's report")
	}
}

// Without the model argument the child still runs on the parent's own client.
func TestDelegation_OmittedModelUsesParentModel(t *testing.T) {
	parent := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		toolRound("call_task", taskToolName, taskArgs),
		textRound("child report"),
		textRound("parent answer"),
	}}
	delegated := &scriptedClient{}
	terminal, _ := collect(t, Run(context.Background(), delegationSpec(t, parent, delegated)))
	if terminal.Kind != EventDone {
		t.Fatalf("expected done, got %v (%v)", terminal.Kind, terminal.Err)
	}
	if delegated.roundCount() != 0 {
		t.Fatalf("the delegation model must not be called when model is omitted, got %d", delegated.roundCount())
	}
}

// A delegation-model child's usage is NOT booked into the parent's turn — not
// summed and not attributed to the main model. A child on the parent's own
// model is still summed as before.
func TestDelegation_ChildUsageIsNotBooked(t *testing.T) {
	parent := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		toolRound("call_task", taskToolName, `{"description":"look","prompt":"find it","model":"p2:cheap"}`),
		textRound("parent answer"),
	}}
	delegated := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		textRound("delegated report"),
	}}
	terminal, _ := collect(t, Run(context.Background(), delegationSpec(t, parent, delegated)))
	if terminal.Kind != EventDone {
		t.Fatalf("expected done, got %v (%v)", terminal.Kind, terminal.Err)
	}
	// Parent's own text round: 10 in / 5 out. The delegated child's 10/5 must
	// not appear.
	if terminal.TotalUsage.InputTokens != 10 || terminal.TotalUsage.OutputTokens != 5 {
		t.Fatalf("delegation-model usage must not be booked into the parent, got %+v", terminal.TotalUsage)
	}

	// Contrast: a child on the parent's own model IS still summed.
	parent2 := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		toolRound("call_task", taskToolName, taskArgs),
		textRound("child report"),
		textRound("parent answer"),
	}}
	terminal2, _ := collect(t, Run(context.Background(), Spec{
		Client:  parent2,
		Prompt:  "hi",
		WorkDir: t.TempDir(),
		Policy:  model.ToolPolicy{Allow: []string{model.CapFSRead}},
	}))
	if terminal2.TotalUsage.InputTokens != 20 || terminal2.TotalUsage.OutputTokens != 10 {
		t.Fatalf("a child on the parent's model must still be summed, got %+v", terminal2.TotalUsage)
	}
}

// mode narrows the child's policy; it can never widen it.
func TestDelegation_ModeNarrowsChildPolicy(t *testing.T) {
	workDir := t.TempDir()
	writeFile(t, workDir, "hello")

	cases := []struct {
		name      string
		parent    model.ToolPolicy
		mode      string
		wantTools []string
		denyTools []string
	}{
		{
			name:      "read narrows a full parent",
			parent:    model.ToolPolicy{Allow: []string{model.CapFSRead, model.CapFSWrite, model.CapExec}},
			mode:      "read",
			wantTools: []string{"read"},
			denyTools: []string{"write", "edit", "bash", taskToolName},
		},
		{
			name:      "write drops exec",
			parent:    model.ToolPolicy{Allow: []string{model.CapFSRead, model.CapFSWrite, model.CapExec}},
			mode:      "write",
			wantTools: []string{"read", "write"},
			denyTools: []string{"bash", taskToolName},
		},
		{
			name:      "write cannot widen a read-only parent",
			parent:    model.ToolPolicy{Allow: []string{model.CapFSRead}},
			mode:      "write",
			wantTools: []string{"read"},
			denyTools: []string{"write", "edit", "bash", taskToolName},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
				toolRound("call_task", taskToolName, `{"description":"look","prompt":"find it","mode":"`+tc.mode+`"}`),
				textRound("child report"),
				textRound("parent answer"),
			}}
			terminal, _ := collect(t, Run(context.Background(), Spec{
				Client:  parent,
				Prompt:  "hi",
				WorkDir: workDir,
				Policy:  tc.parent,
			}))
			if terminal.Kind != EventDone {
				t.Fatalf("expected done, got %v (%v)", terminal.Kind, terminal.Err)
			}
			names := toolNames(parent.request(1).Tools)
			for _, want := range tc.wantTools {
				if !contains(names, want) {
					t.Fatalf("expected %q in the child's tools, got %v", want, names)
				}
			}
			for _, deny := range tc.denyTools {
				if contains(names, deny) {
					t.Fatalf("the child must not have %q, got %v", deny, names)
				}
			}
		})
	}
}

// The model argument is declared only when a delegation model is configured;
// the mode argument is always declared and its enum holds only read/write.
func TestDelegation_TaskSpecDeclaresArgumentsConditionally(t *testing.T) {
	without := (&taskTool{r: &runner{spec: Spec{Client: &scriptedClient{}}}}).Spec()
	props := without.Parameters["properties"].(map[string]any)
	if _, ok := props[taskArgModel]; ok {
		t.Fatal("no delegation model configured: the model argument must not be declared")
	}
	mode, ok := props[taskArgMode].(map[string]any)
	if !ok {
		t.Fatal("the mode argument must always be declared")
	}
	if got := mode["enum"].([]any); len(got) != 2 {
		t.Fatalf("the mode enum must hold read/write only, got %v", got)
	}

	with := (&taskTool{r: &runner{spec: Spec{
		Client:      &scriptedClient{},
		Delegations: []DelegationModel{{ID: "p2:cheap", Prompt: "x", Client: &scriptedClient{}}},
	}}}).Spec()
	m, ok := with.Parameters["properties"].(map[string]any)[taskArgModel].(map[string]any)
	if !ok {
		t.Fatal("a configured delegation model must be declared as the model argument")
	}
	enum := m["enum"].([]any)
	if len(enum) != 1 || enum[0] != "p2:cheap" {
		t.Fatalf("the model enum must be the delegation ids, got %v", enum)
	}
}

// An unconfigured model id is refused by argument validation (the enum),
// before the tool runs.
func TestDelegation_UnknownModelArgumentIsRefused(t *testing.T) {
	parent := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		toolRound("call_task", taskToolName, `{"description":"look","prompt":"find it","model":"p9:nope"}`),
		textRound("parent answer"),
	}}
	delegated := &scriptedClient{}
	terminal, _ := collect(t, Run(context.Background(), delegationSpec(t, parent, delegated)))
	if terminal.Kind != EventDone {
		t.Fatalf("the turn must still finish, got %v (%v)", terminal.Kind, terminal.Err)
	}
	if delegated.roundCount() != 0 {
		t.Fatalf("an unknown delegation id must not reach the delegated model, got %d", delegated.roundCount())
	}
	// Argument validation refuses it and names the allowed values.
	if !hasToolResult(parent.request(1), "must be one of [p2:cheap]") {
		t.Fatal("the parent must see the refusal listing the configured delegation ids")
	}
}

// The delegation section lists each effective model with its condition, and is
// absent when none is configured.
func TestDelegation_SystemPromptSection(t *testing.T) {
	got := buildSystemPromptWithDelegation("", "/tmp/x", nil, model.ToolPolicy{}, nil, nil, []DelegationModel{
		{ID: "p2:cheap", Prompt: "broad read-only searches"},
		{ID: "p3:strong", Prompt: "hard analysis"},
	})
	if !strings.Contains(got, "<delegation>") {
		t.Fatal("expected a <delegation> section")
	}
	for _, want := range []string{"p2:cheap", "broad read-only searches", "p3:strong", "hard analysis"} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in the delegation section, got:\n%s", want, got)
		}
	}
	plain := buildSystemPrompt("", "/tmp/x", nil, model.ToolPolicy{}, nil, nil)
	if strings.Contains(plain, "<delegation>") {
		t.Fatal("no delegation model configured: the section must be absent")
	}
}

// A child cannot delegate again, so the delegation list is dropped from its
// spec and the section does not appear in its prompt.
func TestDelegation_ChildDoesNotInheritDelegations(t *testing.T) {
	tool := &taskTool{r: &runner{spec: Spec{
		Client:      &scriptedClient{},
		Policy:      model.ToolPolicy{Allow: []string{model.CapFSRead}},
		Delegations: []DelegationModel{{ID: "p2:cheap", Prompt: "x"}},
	}}}
	child := tool.childSpec("do it", 1, nil)
	if len(child.Delegations) != 0 {
		t.Fatalf("a child must not carry the delegation list, got %v", child.Delegations)
	}
}

// The argument JSON must still decode when mode/model are absent (the old
// callers' shape) — pinned so a strict decoder cannot break them.
func TestDelegation_TaskArgsDecodeWithoutNewFields(t *testing.T) {
	var args struct {
		Description string `json:"description"`
		Prompt      string `json:"prompt"`
		Model       string `json:"model"`
		Mode        string `json:"mode"`
	}
	if err := json.Unmarshal([]byte(taskArgs), &args); err != nil {
		t.Fatalf("the old argument shape must still decode: %v", err)
	}
	if args.Model != "" || args.Mode != "" {
		t.Fatalf("absent fields must decode as empty, got %+v", args)
	}
}

// capGatedTool is a caller-supplied tool that names a capability, like the
// credential tools do.
type capGatedTool struct {
	name string
	cap  string
}

func (t capGatedTool) Name() string                                { return t.name }
func (t capGatedTool) Snippet() string                             { return "" }
func (t capGatedTool) Guidelines() []string                        { return nil }
func (t capGatedTool) Spec() tools.Spec                            { return tools.Spec{Name: t.name} }
func (t capGatedTool) Run(tools.Env, json.RawMessage) tools.Result { return tools.Result{} }
func (t capGatedTool) RequiredCapability() string                  { return t.cap }

// A caller-supplied tool that names a capability must disappear from a child
// whose policy was narrowed past that capability. Regression: a read-only
// sub-task was still handed secret_run (a shell) and ran it.
func TestDelegation_ExtraToolsRespectNarrowedPolicy(t *testing.T) {
	workDir := t.TempDir()
	writeFile(t, workDir, "hello")
	parent := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		toolRound("call_task", taskToolName, `{"description":"look","prompt":"find it","mode":"read"}`),
		textRound("child report"),
		textRound("parent answer"),
	}}
	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client:  parent,
		Prompt:  "hi",
		WorkDir: workDir,
		Policy:  model.ToolPolicy{Allow: []string{model.CapFSRead, model.CapFSWrite, model.CapExec}},
		ExtraTools: []tools.Tool{
			capGatedTool{name: "secret_run", cap: model.CapExec},
			capGatedTool{name: "memory_write", cap: model.CapFSWrite},
			capGatedTool{name: "always_there", cap: model.CapFSRead},
		},
	}))
	if terminal.Kind != EventDone {
		t.Fatalf("expected done, got %v (%v)", terminal.Kind, terminal.Err)
	}
	// The parent keeps all three.
	parentNames := toolNames(parent.request(0).Tools)
	for _, want := range []string{"secret_run", "memory_write", "always_there"} {
		if !contains(parentNames, want) {
			t.Fatalf("the parent must keep %q, got %v", want, parentNames)
		}
	}
	// The read-only child loses the exec-gated and write-gated ones, keeps the
	// read-gated one.
	childNames := toolNames(parent.request(1).Tools)
	if contains(childNames, "secret_run") {
		t.Fatalf("a read-only child must not be declared secret_run, got %v", childNames)
	}
	if contains(childNames, "memory_write") {
		t.Fatalf("a read-only child must not be declared memory_write, got %v", childNames)
	}
	if !contains(childNames, "always_there") {
		t.Fatalf("a read-gated tool must stay for a read-only child, got %v", childNames)
	}
}

// A delegation model's own thinking effort is what the child sends; empty
// means auto (the parent's level never leaks).
func TestDelegation_ThinkingEffortComesFromDelegationModel(t *testing.T) {
	parent := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		toolRound("call_task", taskToolName, `{"description":"look","prompt":"find it","model":"p2:cheap"}`),
		textRound("parent answer"),
	}}
	delegated := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		textRound("delegated report"),
	}}
	spec := delegationSpec(t, parent, delegated)
	spec.ThinkingEffort = llm.EffortHigh
	spec.Delegations[0].ThinkingEffort = llm.EffortLow

	terminal, _ := collect(t, Run(context.Background(), spec))
	if terminal.Kind != EventDone {
		t.Fatalf("expected done, got %v (%v)", terminal.Kind, terminal.Err)
	}
	if got := delegated.request(0).ReasoningEffort; got != llm.EffortLow {
		t.Fatalf("the child must use the delegation model's thinking effort, got %q", got)
	}
	if got := parent.request(0).ReasoningEffort; got != llm.EffortHigh {
		t.Fatalf("the parent's own level must stay untouched, got %q", got)
	}
}
