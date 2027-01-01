package builtin

import (
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withDelegationProviders installs two providers and returns an agent bound to
// the first one.
func withDelegationProviders(t *testing.T) *model.Agent {
	t.Helper()
	model.ReplaceProviders([]*model.Provider{
		{
			ID: 1, Name: "Bound", Protocol: model.ProviderProtocolOpenAI,
			WireAPI: model.ProviderWireChat, BaseURL: "http://127.0.0.1:1", APIKey: "k1",
			Models: []string{"main-model"}, DefaultModel: "main-model",
		},
		{
			ID: 2, Name: "Other", Protocol: model.ProviderProtocolOpenAI,
			WireAPI: model.ProviderWireChat, BaseURL: "http://127.0.0.1:2", APIKey: "k2",
			Models: []string{"cheap-model", "strong-model"}, DefaultModel: "cheap-model",
		},
	})
	t.Cleanup(func() { model.ReplaceProviders(nil) })
	bound := int64(1)
	return &model.Agent{ID: "builtin-delegation-test", Backend: "builtin", BuiltinBackend: true, ProviderID: &bound}
}

// Effective delegation models are resolved into ready-to-use clients, each
// carrying its own endpoint and limits.
func TestResolveDelegations_ResolvesEachEffectiveModel(t *testing.T) {
	agent := withDelegationProviders(t)
	agent.DelegationModels = []model.DelegationModel{
		{Model: model.ProviderScopedModelID(2, "cheap-model"), Prompt: "broad read-only searches", ThinkingEffort: "low"},
		{Model: model.ProviderScopedModelID(2, "strong-model"), Prompt: "hard analysis"},
		{Model: model.ProviderScopedModelID(2, "cheap-model"), Prompt: ""}, // half-filled: not offered
	}
	got := resolveDelegations(agent, "sess-1")
	require.Len(t, got, 2, "only entries with both a model and a condition are offered")
	assert.Equal(t, model.ProviderScopedModelID(2, "cheap-model"), got[0].ID)
	assert.Equal(t, "broad read-only searches", got[0].Prompt)
	assert.Equal(t, "low", got[0].ThinkingEffort, "the entry's thinking effort reaches the resolved delegation model")
	assert.Equal(t, "", got[1].ThinkingEffort, "no effort configured means auto")
	assert.NotNil(t, got[0].Client)
	assert.Equal(t, "cheap-model", got[0].Client.Model())
	assert.NotNil(t, got[0].Summarize)
	assert.NotNil(t, got[1].Client)
	assert.Equal(t, "strong-model", got[1].Client.Model())
}

// A delegation model whose provider no longer exists is skipped: the turn
// merely has it configured and must keep running.
func TestResolveDelegations_SkipsBrokenEntry(t *testing.T) {
	agent := withDelegationProviders(t)
	agent.DelegationModels = []model.DelegationModel{
		{Model: model.ProviderScopedModelID(99, "gone-model"), Prompt: "whenever"},
		{Model: model.ProviderScopedModelID(2, "cheap-model"), Prompt: "broad searches"},
	}
	got := resolveDelegations(agent, "")
	require.Len(t, got, 1, "the broken entry is skipped, the good one stays")
	assert.Equal(t, model.ProviderScopedModelID(2, "cheap-model"), got[0].ID)
}

// No delegation models configured means nil (not an empty slice), which is the
// signal for "no delegation section and no model argument".
func TestResolveDelegations_NoModelsIsNil(t *testing.T) {
	agent := withDelegationProviders(t)
	assert.Nil(t, resolveDelegations(agent, ""))
	agent.DelegationModels = []model.DelegationModel{{Model: "p1:main-model", Prompt: ""}}
	assert.Nil(t, resolveDelegations(agent, ""), "a half-filled list resolves to nothing")
}
