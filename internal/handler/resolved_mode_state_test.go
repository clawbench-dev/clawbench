package handler

import (
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// resolvedModeState is the last fallback: the snapshot has NO mode state and the
// agent-level registry knows no modes either. It used to invent a single-item
// list holding only the mode the turn runs, so the picker showed one row even
// though the backend declares a whole table. Now a backend with a static table
// (model.ModeIDsWithLevel) expands to the full list, in permission order.
func TestResolvedModeStateExpandsStaticTable(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	const agentID = "resolve-mode-static"
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "builtin", BuiltinBackend: true,
	}
	t.Cleanup(func() { delete(model.Agents, agentID) })

	st := resolvedModeState(agentID, model.ModeWrite)
	mp, ok := st.(*service.ModeStatePersist)
	require.True(t, ok, "got %T", st)
	require.Equal(t, model.ModeWrite, mp.CurrentModeID)

	ids := make([]string, 0, len(mp.AvailableModes))
	for _, m := range mp.AvailableModes {
		ids = append(ids, m.ID)
		assert.NotEmpty(t, m.Level, "each row carries its shared permission level")
	}
	// builtin's table is read → write → full (least privilege first).
	assert.Equal(t, []string{model.ModeRead, model.ModeWrite, model.ModeFull}, ids,
		"the picker must list the backend's declared modes in permission order")
	assert.Equal(t, model.ModeLevelReadOnly, mp.AvailableModes[0].Level)
	assert.Equal(t, model.ModeLevelAskFirst, mp.AvailableModes[1].Level)
	assert.Equal(t, model.ModeLevelFullAccess, mp.AvailableModes[2].Level)
}

// A backend with no static table (an ACP agent that has not reported its modes
// yet) keeps the single-row fallback — a chip with a value and nothing to pick
// from is still better than no chip.
func TestResolvedModeStateFallsBackForUnknownBackend(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	const agentID = "resolve-mode-unknown"
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "resolve-mode-unknown-backend",
	}
	t.Cleanup(func() { delete(model.Agents, agentID) })

	st := resolvedModeState(agentID, "plan")
	mp, ok := st.(*service.ModeStatePersist)
	require.True(t, ok, "got %T", st)
	require.Len(t, mp.AvailableModes, 1)
	assert.Equal(t, "plan", mp.AvailableModes[0].ID)
	assert.Equal(t, "plan", mp.CurrentModeID)
}

// A current mode the static table does not declare (a newer agent mode) is
// appended so the chip still has a highlighted row.
func TestResolvedModeStateKeepsUndeclaredCurrentMode(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	const agentID = "resolve-mode-extra"
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "builtin", BuiltinBackend: true,
	}
	t.Cleanup(func() { delete(model.Agents, agentID) })

	st := resolvedModeState(agentID, "turbo")
	mp, ok := st.(*service.ModeStatePersist)
	require.True(t, ok, "got %T", st)
	found := false
	for _, m := range mp.AvailableModes {
		if m.ID == "turbo" {
			found = true
		}
	}
	assert.True(t, found, "an undeclared current mode must still be selectable")
	assert.Len(t, mp.AvailableModes, 4, "3 declared modes + the extra current one")
}
