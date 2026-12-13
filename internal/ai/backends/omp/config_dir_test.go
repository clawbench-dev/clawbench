package omp

import (
	"encoding/json"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelsJSONContent_DeclaresProviderAndModels(t *testing.T) {
	p := &model.Provider{
		Name:     "cbproxy",
		Protocol: model.ProviderProtocolOpenAI,
		BaseURL:  "http://127.0.0.1:18321/v1",
		APIKey:   "sk-should-not-appear",
		Models:   []string{"deepseek-v4.1-flash", "deepseek-v4.1"},
	}
	data, err := ModelsJSONContent(p)
	require.NoError(t, err)

	// The secret must never be written: OMP runs "!command" and reads stdout.
	assert.NotContains(t, string(data), "sk-should-not-appear")
	assert.Contains(t, string(data), "!printenv "+model.ProviderSecretEnvName())

	var doc struct {
		Providers map[string]struct {
			Name    string `json:"name"`
			BaseURL string `json:"baseUrl"`
			APIKey  string `json:"apiKey"`
			API     string `json:"api"`
			Models  []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"models"`
		} `json:"providers"`
	}
	require.NoError(t, json.Unmarshal(data, &doc))

	// The key must be the one the picker prefixes model ids with
	// (ConfigDirAddressPrefix) — OMP resolves "<provider>/<model>".
	entry, ok := doc.Providers["clawbench"]
	require.True(t, ok, "provider key must be clawbench, got %v", doc.Providers)
	assert.Equal(t, "ClawBench cbproxy", entry.Name)
	assert.Equal(t, "http://127.0.0.1:18321/v1", entry.BaseURL)
	assert.Equal(t, "openai-completions", entry.API)
	require.Len(t, entry.Models, 2)
	assert.Equal(t, "deepseek-v4.1-flash", entry.Models[0].ID)
	assert.Equal(t, "deepseek-v4.1-flash", entry.Models[0].Name)
}

func TestModelsJSONContent_AnthropicProtocol(t *testing.T) {
	data, err := ModelsJSONContent(&model.Provider{
		Name:     "anthropic-proxy",
		Protocol: model.ProviderProtocolAnthropic,
		BaseURL:  "https://example.test/anthropic",
		Models:   []string{"claude-sonnet-4-6"},
	})
	require.NoError(t, err)
	assert.Contains(t, string(data), `"api": "anthropic-messages"`)
}

func TestModelsJSONContent_RefusesProviderWithoutModels(t *testing.T) {
	_, err := ModelsJSONContent(&model.Provider{Name: "empty", Protocol: model.ProviderProtocolOpenAI})
	require.Error(t, err, "a provider block with no models is invisible to OMP")
}
