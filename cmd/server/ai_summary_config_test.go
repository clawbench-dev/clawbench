package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
	"clawbench/internal/summarize"
)

// setHelperModel installs a helper_model config for the duration of the test.
//
// buildAISummarizer resolves a scene through model.ResolveHelperModelConfig,
// which reads the live ConfigInstance rather than taking a Config argument.
func setHelperModel(t *testing.T, cfg model.HelperModelConfig) {
	t.Helper()
	prev := model.ConfigInstance.HelperModel
	t.Cleanup(func() { model.ConfigInstance.HelperModel = prev })
	model.ConfigInstance.HelperModel = cfg
}

// bindProvider registers a providers row for the summary scene and returns its id.
func bindProvider(t *testing.T, baseURL string) int64 {
	t.Helper()
	pid := int64(7)
	model.ReplaceProviders([]*model.Provider{{
		ID:       pid,
		Name:     "gw",
		Protocol: model.ProviderProtocolAnthropic,
		BaseURL:  baseURL,
		APIKey:   "sk-test",
	}})
	t.Cleanup(func() { model.ReplaceProviders(nil) })
	return pid
}

// A provider-bound summary model must build an LLM summarizer even though the
// helper_model endpoint block is empty.
//
// Regression guard: the registry is loaded AFTER InitDB, so any summarizer
// built during the early part of startup resolved every provider reference to
// "not configured" — with summarize.tts_backend "api" the process exited during
// startup, with "auto" voice summaries silently degraded to the simple cleaner
// while recommendation / auto-title / live notes (which read SummaryConfigured)
// kept working.
func TestBuildAISummarizer_UsesProviderBinding(t *testing.T) {
	pid := bindProvider(t, "https://gw.example/anthropic")
	setHelperModel(t, model.HelperModelConfig{ProviderID: &pid, Model: "MiniMax-M2.7"})

	s := buildAISummarizer(model.SummaryTaskTTSSummary)
	require.NotNil(t, s, "a bound provider is a configured summary model")

	as, ok := s.(*summarize.AnthropicSummarizer)
	require.True(t, ok, "an anthropic provider must build the anthropic summarizer")
	assert.Equal(t, "https://gw.example/anthropic/v1/messages", as.BaseURL,
		"the provider's base URL must be completed to the messages endpoint")
	assert.Equal(t, "MiniMax-M2.7", as.Model)
}

// Nothing configured at all still means "no LLM": the simple TTS cleaner is the
// documented degradation, so buildAISummarizer must not invent a backend.
func TestBuildAISummarizer_UnconfiguredReturnsNil(t *testing.T) {
	model.ReplaceProviders(nil)
	setHelperModel(t, model.HelperModelConfig{})

	assert.Nil(t, buildAISummarizer(model.SummaryTaskTTSSummary))
}

// A deleted provider row must read as "not configured" (model.HelperModelConfig
// documents this) rather than silently resurrecting a stale endpoint.
func TestBuildAISummarizer_MissingProviderRowIsUnconfigured(t *testing.T) {
	model.ReplaceProviders(nil)
	missing := int64(999)
	setHelperModel(t, model.HelperModelConfig{ProviderID: &missing, Model: "m"})

	assert.Nil(t, buildAISummarizer(model.SummaryTaskTTSSummary))
}

// An helper_model.api endpoint block (configs written before the provider
// binding existed, or hand-edited files) is a supported fallback while no
// provider is bound — no migration rewrites it into a providers row.
func TestBuildAISummarizer_UsesEndpointFallbackWithoutProvider(t *testing.T) {
	model.ReplaceProviders(nil)
	t.Cleanup(func() { model.ReplaceProviders(nil) })

	setHelperModel(t, model.HelperModelConfig{
		Model:  "legacy-model",
		Format: "openai",
		API:    model.APIConfig{BaseURL: "https://legacy.example/v1", Key: "sk-legacy"},
	})

	s := buildAISummarizer(model.SummaryTaskTTSSummary)
	require.NotNil(t, s, "an explicit endpoint block is a configured summary model")
	assert.IsType(t, &summarize.OpenAISummarizer{}, s)
}

// The TTS summarizer must follow the TTS scene specifically, not whatever the
// general helper model says, when the scene has its own model bound.
func TestBuildAISummarizer_SceneUsesItsOwnModel(t *testing.T) {
	pid := bindProvider(t, "https://gw.example/anthropic")
	setHelperModel(t, model.HelperModelConfig{
		ProviderID: &pid,
		Model:      "general-model",
		Tasks: map[model.SummaryTask]model.SummaryTaskConfig{
			model.SummaryTaskTTSSummary: {ProviderID: &pid, Model: "tts-own-model"},
		},
	})

	s := buildAISummarizer(model.SummaryTaskTTSSummary)
	require.NotNil(t, s)
	assert.Equal(t, "tts-own-model", s.(*summarize.AnthropicSummarizer).Model,
		"the scene's own model must win over the general one")

	// A scene with no binding of its own keeps following the general model.
	other := buildAISummarizer(model.SummaryTaskNextStep)
	require.NotNil(t, other)
	assert.Equal(t, "general-model", other.(*summarize.AnthropicSummarizer).Model)
}
