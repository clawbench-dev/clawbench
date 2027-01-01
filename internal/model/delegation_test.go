package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDelegationModel_EffectiveNeedsBothFields(t *testing.T) {
	assert.False(t, DelegationModel{Model: "p1:m"}.Effective(), "a model with no condition is not offered")
	assert.False(t, DelegationModel{Prompt: "when hard"}.Effective(), "a condition with no model is not offered")
	assert.False(t, DelegationModel{Model: "  ", Prompt: "  "}.Effective())
	assert.True(t, DelegationModel{Model: "p1:m", Prompt: "when hard"}.Effective())
}

func TestNormalizeDelegationModels_TrimsDropsEmptyAndDedupes(t *testing.T) {
	got := NormalizeDelegationModels([]DelegationModel{
		{Model: " p1:a ", Prompt: " first "},
		{}, // nothing at all: dropped
		{Model: "p1:a", Prompt: "duplicate of the first: dropped"},
		{Model: "p2:b"},          // half-filled: KEPT so the user does not lose it
		{Prompt: "no model yet"}, // half-filled: KEPT
	})
	require.Len(t, got, 3)
	assert.Equal(t, DelegationModel{Model: "p1:a", Prompt: "first"}, got[0])
	assert.Equal(t, "p2:b", got[1].Model)
	assert.Equal(t, "no model yet", got[2].Prompt)

	assert.Equal(t, []DelegationModel{{Model: "p1:a", Prompt: "first"}}, EffectiveDelegationModels(got),
		"only entries with both fields are offered to the model")
}

func TestValidateDelegationModels_RejectsDuplicatesAndLongPrompts(t *testing.T) {
	require.NoError(t, ValidateDelegationModels([]DelegationModel{{Model: "p1:a", Prompt: "x"}}))
	assert.Error(t, ValidateDelegationModels([]DelegationModel{
		{Model: "p1:a", Prompt: "one"},
		{Model: "p1:a", Prompt: "two"},
	}), "the same model twice must be rejected")
	assert.Error(t, ValidateDelegationModels([]DelegationModel{
		{Model: "p1:a", Prompt: strings.Repeat("x", MaxDelegationPromptRunes+1)},
	}), "an over-long condition must be rejected")
}

func TestDelegationModel_ThinkingEffortNormalizedAndValidated(t *testing.T) {
	got := NormalizeDelegationModels([]DelegationModel{
		{Model: "p1:a", Prompt: "x", ThinkingEffort: " HIGH "},
		{Model: "p1:b", Prompt: "y", ThinkingEffort: "auto"},
	})
	require.Len(t, got, 2)
	assert.Equal(t, "high", got[0].ThinkingEffort)
	assert.Equal(t, "", got[1].ThinkingEffort, "auto is stored as empty (let the model decide)")

	require.NoError(t, ValidateDelegationModels([]DelegationModel{{Model: "p1:a", Prompt: "x", ThinkingEffort: "medium"}}))
	assert.Error(t, ValidateDelegationModels([]DelegationModel{{Model: "p1:a", Prompt: "x", ThinkingEffort: "turbo"}}),
		"an unknown effort must be rejected")
}
