package service

import (
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withHelperProviders registers providers 4 (general) and 7 (the scene's own)
// and restores both the provider table and the helper-model config afterwards.
func withHelperProviders(t *testing.T) {
	t.Helper()
	prevCfg := model.ConfigInstance.HelperModel
	prevProviders := model.ListProviders()
	model.ReplaceProviders([]*model.Provider{
		{
			ID: 4, Name: "general-gw", Protocol: model.ProviderProtocolOpenAI,
			BaseURL: "https://general.example/v1", APIKey: "k",
			Models: []string{"general-model"}, DefaultModel: "general-model",
		},
		{
			ID: 7, Name: "cheap-gw", Protocol: model.ProviderProtocolOpenAI,
			BaseURL: "https://cheap.example/v1", APIKey: "k",
			Models: []string{"cheap-model"}, DefaultModel: "cheap-model",
		},
	})
	t.Cleanup(func() {
		model.ConfigInstance.HelperModel = prevCfg
		model.ReplaceProviders(prevProviders)
	})
}

// 自我提升模型是辅助模型的一个场景，所以它按场景的规则解析：
// 自己配了就用自己的提供商 + 模型，没配就跟随通用辅助模型。
func TestSelfImproveModelOverride_FollowsTheHelperScene(t *testing.T) {
	withHelperProviders(t)

	general, own := int64(4), int64(7)
	model.ConfigInstance.HelperModel = model.HelperModelConfig{
		ProviderID: &general,
		Model:      "general-model",
		Tasks: map[model.SummaryTask]model.SummaryTaskConfig{
			model.SummaryTaskSelfImprove: {ProviderID: &own, Model: "cheap-model"},
		},
	}

	// The scene's own choice wins, and the provider travels with it: a bare id
	// would be read as "the built-in agent's bound provider", which is a
	// different endpoint than the one the user picked.
	assert.Equal(t, "p7:cheap-model", selfImproveModelOverride())
}

// 没单独配的场景跟随通用辅助模型 —— 这就是设置页上「跟随通用辅助模型」那一行。
func TestSelfImproveModelOverride_FallsBackToGeneral(t *testing.T) {
	withHelperProviders(t)

	general := int64(4)
	model.ConfigInstance.HelperModel = model.HelperModelConfig{
		ProviderID: &general,
		Model:      "general-model",
	}

	assert.Equal(t, "p4:general-model", selfImproveModelOverride())
}

// 一个模型都没配时不编造一个：空串让调用方落回内置智能体自己的模型，
// 而不是悄悄指向某个用户没选过的端点。
func TestSelfImproveModelOverride_NoHelperModelIsEmpty(t *testing.T) {
	withHelperProviders(t)

	model.ConfigInstance.HelperModel = model.HelperModelConfig{}
	assert.Empty(t, selfImproveModelOverride())
}

// 模型留空时用提供商自己的默认模型，跟其它场景同一套规则。
func TestSelfImproveModelOverride_UsesProviderDefaultModel(t *testing.T) {
	withHelperProviders(t)

	pid := int64(7)
	model.ConfigInstance.HelperModel = model.HelperModelConfig{
		Tasks: map[model.SummaryTask]model.SummaryTaskConfig{
			model.SummaryTaskSelfImprove: {ProviderID: &pid},
		},
	}

	assert.Equal(t, "p7:cheap-model", selfImproveModelOverride())
}

// legacy 端点（只有 helper_model.api，没有 provider_id）无法表达"用哪个提供商"：
// 返回裸模型名会被发到内置智能体自己绑的提供商（另一个端点）。宁可不覆盖。
func TestSelfImproveModelOverride_LegacyEndpointIsEmpty(t *testing.T) {
	withHelperProviders(t)

	model.ConfigInstance.HelperModel = model.HelperModelConfig{
		Model: "legacy-model",
		Format: "openai",
		API:    model.APIConfig{BaseURL: "https://legacy.example/v1", Key: "k"},
	}
	assert.Empty(t, selfImproveModelOverride())
}

// 场景指着自己的提供商，所以内置智能体没绑提供商时也能跑 —— 否则用户把模型
// 配在辅助模型页、却因为内置智能体没绑提供商而跑不起来。
func TestBuiltinAgentForModel_ScopedOverrideNeedsNoAgentBinding(t *testing.T) {
	withAgentMap(t)
	model.Agents[BuiltinAgentID] = &model.Agent{ID: BuiltinAgentID, Name: "ClawBench Agent", Backend: builtinAgentBackendID}

	agent, err := builtinAgentForModel("p7:cheap-model")
	require.NoError(t, err, "a provider-scoped override names its own provider")
	assert.Equal(t, BuiltinAgentID, agent.ID)

	// Without an override the agent's own binding is still required.
	_, err = builtinAgentForModel("")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "模型提供商")
}
