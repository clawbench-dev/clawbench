package builtin

import (
	"testing"

	"clawbench/internal/agentcore/tools"
	"clawbench/internal/ai"
	"clawbench/internal/model"
)

// TestBuildSpec_WiresSkillAndMemoryTools pins that an ordinary built-in agent
// turn carries the maintenance tools with a user-confirmation channel: without
// these the agent can read skills but cannot create or patch one.
func TestBuildSpec_WiresSkillAndMemoryTools(t *testing.T) {
	if model.Agents == nil {
		model.Agents = map[string]*model.Agent{}
	}
	prevProviders := model.ListProviders()
	model.ReplaceProviders([]*model.Provider{{
		ID: 1, Name: "test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: "http://127.0.0.1:1", APIKey: "k", Models: []string{"test-model"}, DefaultModel: "test-model",
	}})
	t.Cleanup(func() { model.ReplaceProviders(prevProviders) })
	prevDataDir := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = prevDataDir })

	const id = "builtin-maintenance-tools-test"
	pid := int64(1)
	model.Agents[id] = &model.Agent{
		ID: id, Backend: BackendID, BuiltinBackend: true,
		ProviderID: &pid, PreferredModel: "test-model",
		ToolPolicy: model.ToolPolicy{Allow: []string{model.CapFSRead}},
	}
	defer delete(model.Agents, id)

	spec, err := buildSpec(ai.ChatRequest{AgentID: id, Prompt: "hi", ClawbenchSessionID: "sess-1"})
	if err != nil {
		t.Fatalf("buildSpec: %v", err)
	}
	if spec.Confirm == nil {
		t.Fatal("an interactive turn must carry the confirmation channel")
	}
	if spec.SkillWrite == nil {
		t.Fatal("skill_write must be wired into an ordinary turn")
	}
	if spec.SkillWriteCreateDir == "" {
		t.Fatal("skill_write create needs a target directory")
	}
	foundMemory := false
	for _, tool := range spec.ExtraTools {
		if tool.Name() == "memory_write" {
			foundMemory = true
			mw, ok := tool.(tools.MemoryWriteTool)
			if !ok {
				t.Fatalf("memory_write has unexpected type %T", tool)
			}
			if mw.Store == nil || mw.SessionID != "sess-1" {
				t.Fatalf("memory_write must carry the store and session: %+v", mw)
			}
		}
	}
	if !foundMemory {
		t.Fatal("memory_write must be wired into an ordinary turn")
	}
}
