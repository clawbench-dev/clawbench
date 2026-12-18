package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fields below are a property of the agent's BACKEND, not of the agent.
// They used to be assigned in exactly one place (the DB load path) and copied
// by hand in the other paths that put an agent into memory — so a switched
// agent kept the previous backend's "model source" answers and a duplicated
// one had none. The three in-memory entry points recompute them now; these
// tests pin that they do, for every entry point.

// withDerivedBackends registers two fake backends whose capability answers
// differ in every dimension the settings page reads.
func withDerivedBackends(t *testing.T) {
	t.Helper()
	isolateAgentGlobals(t)
	withBackendSpec(t, BackendSpec{
		ID: "derived-a", Backend: "derived-a", Name: "Backend A",
		LoginHint: "run a login", OfficialToken: true,
		ThinkingEffortLevels: []string{"low", "high"},
	})
	withBackendSpec(t, BackendSpec{
		ID: "derived-b", Backend: "derived-b", Name: "Backend B",
		Builtin: true,
	})
}

func TestAddAgent_DerivesBackendFields(t *testing.T) {
	withDerivedBackends(t)
	ReplaceAgents(map[string]*Agent{}, nil)

	AddAgent(&Agent{ID: "a", Backend: "derived-a"})

	got := GetAgent("a")
	require.NotNil(t, got)
	assert.True(t, got.BackendHasSpec)
	assert.False(t, got.BuiltinBackend)
	assert.True(t, got.ModelSources.Login, "a backend with a login hint offers the login source")
	assert.True(t, got.ModelSources.Official, "a backend with an official token offers that source")
	assert.Equal(t, "Backend A", got.OfficialTokenName)
	assert.Equal(t, "run a login", got.LoginHint)
	assert.Equal(t, []string{"low", "high"}, got.ThinkingEffortLevels,
		"a backend-declared level list fills an empty one")
}

// The reported defect: after switching the backend, the page still showed the
// previous backend's model-source answers.
func TestUpdateAgent_RedrivesBackendFieldsAfterBackendChange(t *testing.T) {
	withDerivedBackends(t)
	ReplaceAgents(map[string]*Agent{}, nil)
	AddAgent(&Agent{ID: "a", Backend: "derived-a"})

	updated := UpdateAgent("a", func(a *Agent) { a.Backend = "derived-b" })
	require.NotNil(t, updated)

	assert.True(t, updated.BuiltinBackend, "the new backend's built-in flag must take effect")
	assert.False(t, updated.ModelSources.Login, "the old backend's login source must not survive")
	assert.False(t, updated.ModelSources.Official)
	assert.Empty(t, updated.OfficialTokenName, "no official token for the new backend")
	assert.Empty(t, updated.LoginHint)
	assert.True(t, updated.BackendHasSpec)
}

// A custom prompt edit has to recompose the runtime prompt; the entry point
// does that, so the handler no longer assigns it by hand.
func TestUpdateAgent_RecomposesRuntimePrompt(t *testing.T) {
	withDerivedBackends(t)
	ReplaceAgents(map[string]*Agent{}, nil)
	AddAgent(&Agent{ID: "a", Backend: "derived-b"})

	updated := UpdateAgent("a", func(a *Agent) { a.CustomSystemPrompt = "be terse" })
	require.NotNil(t, updated)
	assert.Contains(t, updated.RuntimeSystemPrompt, "be terse")
	assert.Contains(t, updated.RuntimeSystemPrompt, BuildBuiltinPrompt(),
		"a built-in backend's base prompt is part of the composition")
}

func TestReplaceAgents_DerivesBackendFields(t *testing.T) {
	withDerivedBackends(t)

	a := &Agent{ID: "a", Backend: "derived-a"}
	ReplaceAgents(map[string]*Agent{"a": a}, []*Agent{a})

	assert.True(t, GetAgent("a").ModelSources.Official,
		"the load path's agents must come out of the swap fully derived")
}
