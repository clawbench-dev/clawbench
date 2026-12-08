package ai

import (
	"context"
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
	offered := map[string]struct{}{mcodeTargetThinking: {}}
	for _, id := range cases {
		got := optionValueModel(acp.SessionConfigSelectOption{Name: "n", Value: acp.SessionConfigValueId(id)}, offered)
		assert.Equal(t, id, got.ID)
		assert.Equal(t, "n", got.Name)
	}
}

// A model the agent lists ONLY in the variant-less form must keep that form.
//
// Concrete failure this prevents: filling unconditionally rewrites the id to a
// form the agent never offered, keepUnlistedModel (acp_model_switch.go) then
// treats it as an out-of-band pin and skips the switch WITHOUT an error — the
// user picks A, the session keeps running B, and the picker still shows A.
func TestBuildModelListStateFromSelect_NoThinkingSiblingKeepsBareForm(t *testing.T) {
	bareOnly := "m:minimax:MiniMax-M4:v:"
	sel := mcodeModelSelect(
		acp.SessionConfigSelectOption{Name: "M4", Value: acp.SessionConfigValueId(bareOnly)},
	)
	state := buildModelListStateFromSelect(sel)
	require.NotNil(t, state)
	require.Len(t, state.Models, 1)
	assert.Equal(t, bareOnly, state.Models[0].ID,
		"no thinking sibling was advertised, so the agent's only form must be kept")
}

// The sibling may sit in another group; the check is over the whole list.
func TestBuildModelListStateFromSelect_SiblingInAnotherGroup(t *testing.T) {
	grouped := acp.SessionConfigSelectOptionsGrouped{
		{Name: "MiniMax", Options: []acp.SessionConfigSelectOption{
			{Name: "M3.1-Flash", Value: acp.SessionConfigValueId(mcodeTargetBare)},
		}},
		{Name: "MiniMax thinking", Options: []acp.SessionConfigSelectOption{
			{Name: "M3.1-Flash · thinking", Value: acp.SessionConfigValueId(mcodeTargetThinking)},
		}},
	}
	sel := &acp.SessionConfigOptionSelect{
		Id:           acp.SessionConfigId("model"),
		Name:         "Model",
		CurrentValue: acp.SessionConfigValueId(mcodeTargetBare),
		Options:      acp.SessionConfigSelectOptions{Grouped: &grouped},
	}
	state := buildModelListStateFromSelect(sel)
	require.NotNil(t, state)
	require.Len(t, state.Models, 2)
	assert.Equal(t, mcodeTargetThinking, state.Models[0].ID,
		"the sibling lives in another group but is still advertised")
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

// A session created before the picker filled the empty variant slot still has
// `m:…:v:` stored. keepUnlistedModel would skip the switch (the value is no
// longer advertised), so the old conversation would never recover. The switch
// must heal it to the advertised thinking sibling instead.
func TestApplyModelSelection_HealsStoredEmptyVariant(t *testing.T) {
	id := testAgentID(t)
	GetAgentCapabilityRegistry().UpdateModels(id, []model.AgentModel{
		{ID: mcodeTargetThinking, Name: "M3.1-Flash"},
	})

	var got []string
	conn := NewACPConnForTest(&model.Agent{ID: id, Backend: "minimax"}, "sid")
	conn.alive = true
	conn.conn = newLiveConnForTest(t)
	conn.SetConfigOptionFnForTest(func(_ context.Context, _, _, value string) error {
		got = append(got, value)
		return nil
	})

	require.NoError(t, conn.applyModelSelection(context.Background(), "sid", mcodeTargetBare))
	assert.Equal(t, []string{mcodeTargetThinking}, got,
		"the stored bare value must be healed to the id the agent advertises")
	assert.Equal(t, mcodeTargetThinking, conn.GetCurrentSelection("model"))
}

// Healing must stay narrow: a genuine out-of-band pin (BYOK) is still skipped,
// and a bare value whose sibling is not advertised is skipped too.
func TestApplyModelSelection_DoesNotHealWhatTheAgentNeverOffered(t *testing.T) {
	t.Run("byok pin", func(t *testing.T) {
		id := testAgentID(t)
		GetAgentCapabilityRegistry().UpdateModels(id, []model.AgentModel{{ID: "gpt-5"}})

		calls := 0
		conn := NewACPConnForTest(&model.Agent{ID: id, Backend: "commandcode"}, "sid")
		conn.alive = true
		conn.conn = newLiveConnForTest(t)
		conn.SetConfigOptionFnForTest(func(_ context.Context, _, _, _ string) error {
			calls++
			return nil
		})
		require.NoError(t, conn.applyModelSelection(context.Background(), "sid", "minimax/minimax-m2.7"))
		assert.Zero(t, calls, "an out-of-band pin must still be left alone")
	})

	t.Run("no thinking sibling", func(t *testing.T) {
		id := testAgentID(t)
		GetAgentCapabilityRegistry().UpdateModels(id, []model.AgentModel{
			{ID: "m:minimax:MiniMax-M4:v:"},
		})

		var got []string
		conn := NewACPConnForTest(&model.Agent{ID: id, Backend: "minimax"}, "sid")
		conn.alive = true
		conn.conn = newLiveConnForTest(t)
		conn.SetConfigOptionFnForTest(func(_ context.Context, _, _, value string) error {
			got = append(got, value)
			return nil
		})
		require.NoError(t, conn.applyModelSelection(context.Background(), "sid", "m:minimax:MiniMax-M4:v:"))
		assert.Equal(t, []string{"m:minimax:MiniMax-M4:v:"}, got,
			"the agent advertises only the bare form, so it is sent as-is — never healed to an id it does not offer")
	})
}
