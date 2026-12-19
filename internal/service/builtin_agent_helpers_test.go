package service

import (
	"testing"

	"clawbench/internal/builtintask"
	"clawbench/internal/model"
)

// withBuiltinAgent installs a built-in agent bound to a test endpoint. Copied
// from internal/builtintask/task_e2e_test.go: the task runner moved there, but
// several service tests still need a configured built-in agent to exercise the
// paths that call it.

func withBuiltinAgent(t *testing.T, baseURL string, policy model.ToolPolicy) {
	t.Helper()
	withAgentMap(t)

	provider := &model.Provider{
		ID: 1, Name: "test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: baseURL, APIKey: "k", Models: []string{"test-model"}, DefaultModel: "test-model",
	}
	prevProvider := model.GetProvider(1)
	model.ReplaceProviders([]*model.Provider{provider})
	t.Cleanup(func() {
		if prevProvider != nil {
			model.ReplaceProviders([]*model.Provider{prevProvider})
			return
		}
		model.ReplaceProviders(nil)
	})

	pid := int64(1)
	model.Agents[builtintask.BuiltinAgentID] = &model.Agent{
		ID:             builtintask.BuiltinAgentID,
		Name:           "ClawBench Agent",
		Backend:        "builtin",
		ProviderID:     &pid,
		PreferredModel: "test-model",
		ToolPolicy:     policy,
	}
}
