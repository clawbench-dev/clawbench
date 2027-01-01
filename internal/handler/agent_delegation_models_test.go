package handler

import (
	"net/http"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	_ "clawbench/internal/ai/backends/builtin"
)

// TestAgentPatch_DelegationModels pins the write path: the list is stored,
// normalized (trimmed, deduped), echoed back on the in-memory agent, and
// cleared by an empty array.
func TestAgentPatch_DelegationModels(t *testing.T) {
	defer setupAgentTestEnv(t)()
	agent := withBuiltinAgent(t, []string{"main-model", "cheap-model", "strong-model"}, "main-model")

	body := map[string]any{
		"id": agent.ID,
		"delegation_models": []map[string]any{
			{"model": model.ProviderScopedModelID(77, "cheap-model"), "prompt": "  broad read-only searches  "},
			{"model": model.ProviderScopedModelID(77, "strong-model"), "prompt": "hard analysis"},
		},
	}
	req := newRequest(t, http.MethodPatch, "/api/agents", body)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeAgents, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	got := model.GetAgent(agent.ID)
	require.NotNil(t, got)
	require.Len(t, got.DelegationModels, 2)
	assert.Equal(t, "broad read-only searches", got.DelegationModels[0].Prompt, "the prompt is trimmed")
	assert.Equal(t, model.ProviderScopedModelID(77, "cheap-model"), got.DelegationModels[0].Model)

	// An empty array clears the list.
	req = newRequest(t, http.MethodPatch, "/api/agents", map[string]any{
		"id": agent.ID, "delegation_models": []any{},
	})
	withAuthCookie(req, model.SessionToken)
	w = callHandler(ServeAgents, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, model.GetAgent(agent.ID).DelegationModels)

}

// A model id the agent does not offer (with no provider bound to make the list
// advisory) is rejected, mirroring preferred_model.
func TestAgentPatch_DelegationModels_RejectsUnknownModel(t *testing.T) {
	defer setupAgentTestEnv(t)()

	body := map[string]any{
		"id": "codebuddy",
		"delegation_models": []map[string]any{
			{"model": "no-such-model", "prompt": "whenever"},
		},
	}
	req := newRequest(t, http.MethodPatch, "/api/agents", body)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeAgents, req)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "InvalidModelForAgent")
}

// The same model twice is rejected.
func TestAgentPatch_DelegationModels_RejectsDuplicates(t *testing.T) {
	defer setupAgentTestEnv(t)()
	agent := withBuiltinAgent(t, []string{"main-model", "cheap-model"}, "main-model")
	scoped := model.ProviderScopedModelID(77, "cheap-model")

	body := map[string]any{
		"id": agent.ID,
		"delegation_models": []map[string]any{
			{"model": scoped, "prompt": "one"},
			{"model": scoped, "prompt": "two"},
		},
	}
	req := newRequest(t, http.MethodPatch, "/api/agents", body)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeAgents, req)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}
