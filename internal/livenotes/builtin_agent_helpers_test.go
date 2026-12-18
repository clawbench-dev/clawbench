package livenotes

import (
	"testing"

	"clawbench/internal/builtintask"
	"clawbench/internal/model"
)

// withBuiltinAgent installs a built-in agent bound to a test endpoint. Same
// helper as internal/service/builtin_agent_helpers_test.go: the meeting agent
// tests drive the real built-in task runner.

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
