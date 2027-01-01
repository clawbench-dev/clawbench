package agentstore_test

import (
	"testing"

	"clawbench/internal/agentstore"
	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The delegation-model column survives a save/load round-trip, and a patch
// replaces the whole list (an empty list clears it).
func TestAgentDelegationModels_RoundTripAndPatch(t *testing.T) {
	db := setupTestDBForAgents(t)

	a := &model.Agent{
		ID: "pi", Name: "Pi", Backend: "pi",
		DelegationModels: []model.DelegationModel{
			{Model: "p1:cheap", Prompt: "broad searches"},
			{Model: "p2:strong", Prompt: "hard analysis"},
		},
	}
	require.NoError(t, agentstore.SaveAgent(db, a))

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	require.Len(t, agents[0].DelegationModels, 2)
	assert.Equal(t, "p1:cheap", agents[0].DelegationModels[0].Model)
	assert.Equal(t, "broad searches", agents[0].DelegationModels[0].Prompt)

	// Patch replaces the list.
	replaced := []model.DelegationModel{{Model: "p3:other", Prompt: "only one now"}}
	require.NoError(t, agentstore.PatchAgentFields("pi", agentstore.AgentPatch{DelegationModels: &replaced}))
	agents, err = agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents[0].DelegationModels, 1)
	assert.Equal(t, "p3:other", agents[0].DelegationModels[0].Model)

	// Empty slice clears it.
	empty := []model.DelegationModel{}
	require.NoError(t, agentstore.PatchAgentFields("pi", agentstore.AgentPatch{DelegationModels: &empty}))
	agents, err = agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	assert.Empty(t, agents[0].DelegationModels)
}

// Duplicating an agent keeps its delegation models, and the copy does not share
// the original's backing slice.
func TestDuplicateAgent_CopiesDelegationModels(t *testing.T) {
	db := setupTestDBForAgents(t)
	_ = db
	source := &model.Agent{
		ID: "src", Name: "Source", Backend: "builtin", BuiltinBackend: true,
		DelegationModels: []model.DelegationModel{{Model: "p1:cheap", Prompt: "broad searches"}},
	}
	require.NoError(t, agentstore.SaveAgent(db, source))
	model.ReplaceAgents(map[string]*model.Agent{"src": source}, []*model.Agent{source})
	t.Cleanup(func() { model.ReplaceAgents(nil, nil) })

	clone, err := agentstore.DuplicateAgent("src", "Copy")
	require.NoError(t, err)
	require.Len(t, clone.DelegationModels, 1)
	assert.Equal(t, "p1:cheap", clone.DelegationModels[0].Model)
	clone.DelegationModels[0].Prompt = "changed on the copy"
	assert.Equal(t, "broad searches", source.DelegationModels[0].Prompt,
		"the copy must not share the original's slice")
}
