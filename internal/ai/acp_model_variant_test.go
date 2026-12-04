package ai

import (
	"testing"

	"clawbench/internal/model"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// MiniMax Code advertises each model twice: a variant-less option and a
// ":thinking" one (issue #791). The variant-less id is what the agent reports as
// the session's current model, but it is NOT what a switch accepts.
const (
	mcodeTargetBare     = "m:minimax:MiniMax-M3.1-Flash:v:"
	mcodeTargetThinking = "m:minimax:MiniMax-M3.1-Flash:v:thinking"
)

func mcodeModelSelect(values ...acp.SessionConfigSelectOption) *acp.SessionConfigOptionSelect {
	ungrouped := acp.SessionConfigSelectOptionsUngrouped(values)
	return &acp.SessionConfigOptionSelect{
		Id:           acp.SessionConfigId("model"),
		Name:         "Model",
		Category:     func() *acp.SessionConfigOptionCategory { c := acp.SessionConfigOptionCategoryModel; return &c }(),
		CurrentValue: acp.SessionConfigValueId(mcodeTargetBare),
		Options:      acp.SessionConfigSelectOptions{Ungrouped: &ungrouped},
	}
}

// mcodeCLIPin is the CLI-side pin the drawer sends before the first handshake
// (see internal/ai/backends/minimax/catalog.go). Duplicated instead of
// imported: this package is the base of the backend registry, so importing it
// would be an import cycle.
func mcodeCLIPin() []model.AgentModel {
	return []model.AgentModel{{ID: "MiniMax-M3.1-Flash", Name: "MiniMax M3.1 Flash"}}
}

// TestBuildModelListStateFromSelect_EmptyVariantCarriesThinking is the
// regression guard for issue #791.
//
// Concrete failure it prevents: a NEW MiniMax Code conversation stored the
// variant-less option id `…:v:` — the CLI pin resolved onto it — and ClawBench
// sent it over session/set_config_option, so mcode answered
// `-32603 Internal error: Invalid model reasoning` and every new conversation
// failed (a resumed one, already on `…:v:thinking`, worked). The picker entries
// must name the id a switch accepts; the display name stays mcode's.
func TestBuildModelListStateFromSelect_EmptyVariantCarriesThinking(t *testing.T) {
	sel := mcodeModelSelect(
		acp.SessionConfigSelectOption{Name: "M3.1-Flash", Value: acp.SessionConfigValueId(mcodeTargetBare)},
		acp.SessionConfigSelectOption{Name: "M3.1-Flash · thinking", Value: acp.SessionConfigValueId(mcodeTargetThinking)},
	)
	state := buildModelListStateFromSelect(sel)
	require.NotNil(t, state)

	require.Len(t, state.Models, 2, "both advertised variants stay listed")
	assert.Equal(t, model.AgentModel{ID: mcodeTargetThinking, Name: "M3.1-Flash"}, state.Models[0],
		"the variant-less option must be pickable as its thinking sibling")
	assert.Equal(t, model.AgentModel{ID: mcodeTargetThinking, Name: "M3.1-Flash · thinking"}, state.Models[1],
		"an option that already states its variant is untouched")
	assert.Equal(t, mcodeTargetBare, state.CurrentModelID,
		"the agent's own current-model report is passed through as-is")
}

// The fill must be about MiniMax Code's empty variant slot only, not about any
// id that happens to contain ":v:".
func TestOptionValueModel_LeavesOtherIDsAlone(t *testing.T) {
	cases := []string{
		"MiniMax-M3.1-Flash",
		"m:minimax:MiniMax-M3.1-Flash:v:thinking",
		"m:minimax:MiniMax-M3.1-Flash:v:none-thinking",
		"claude-sonnet-4-6",
		"provider:model:v:with:extra:segments",
	}
	for _, id := range cases {
		got := optionValueModel(acp.SessionConfigSelectOption{Name: "n", Value: acp.SessionConfigValueId(id)})
		assert.Equal(t, id, got.ID)
		assert.Equal(t, "n", got.Name)
	}
}

// The fix is only useful if the resolved list — the one the drawer renders and
// the click-time switch sends — carries the accepted id instead of dropping the
// model. ResolveModels otherwise keeps only CLI entries that appear verbatim in
// the ACP list, so the CLI pin would vanish here.
func TestResolveModels_KeepsMcodeTargetWithAcceptedID(t *testing.T) {
	sel := mcodeModelSelect(
		acp.SessionConfigSelectOption{Name: "M3.1-Flash", Value: acp.SessionConfigValueId(mcodeTargetBare)},
		acp.SessionConfigSelectOption{Name: "M3.1-Flash · thinking", Value: acp.SessionConfigValueId(mcodeTargetThinking)},
	)
	acpModels := buildModelListStateFromSelect(sel).Models
	resolved := model.ResolveModels(mcodeCLIPin(), acpModels, "")

	require.Len(t, resolved, 1, "the sibling is the same entry, not a second model")
	assert.Equal(t, mcodeTargetThinking, resolved[0].ID,
		"the CLI's MiniMax-M3.1-Flash pin must resolve to the id mcode accepts")
	assert.Equal(t, "M3.1-Flash", resolved[0].Name)
}
