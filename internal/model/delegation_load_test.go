package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Regression: delegation_models must survive the STARTUP load path
// (loadAgentsFromDBRows), not only the agentstore one. It was missing from
// that SELECT, so a saved list vanished after a restart and the settings page
// showed "Not configured".
func TestLoadAgentsIntoMemoryFromDB_ReadsDelegationModels(t *testing.T) {
	db := setupTestDBForDiscovery(t)
	isolateAgentGlobals(t)

	_, err := db.Exec(`INSERT INTO harnesses (id, vendor, name) VALUES ('hx', 'x', 'X')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO agents (id, name, harness_id, delegation_models) VALUES
		('a', 'A', 'hx', '[{"model":"p1:cheap","prompt":"broad searches"}]')`)
	require.NoError(t, err)

	require.NoError(t, LoadAgentsIntoMemoryFromDB(db))
	got := GetAgent("a")
	require.NotNil(t, got)
	require.Len(t, got.DelegationModels, 1, "the delegation list must be loaded at startup")
	assert.Equal(t, "p1:cheap", got.DelegationModels[0].Model)
	assert.Equal(t, "broad searches", got.DelegationModels[0].Prompt)
}
