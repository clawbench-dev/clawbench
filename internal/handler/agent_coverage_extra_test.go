package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodeKBChecklistAndInt64ListField(t *testing.T) {
	_, err := decodeKBChecklist(map[string]any{"bogus": 1})
	assert.Error(t, err)

	p, err := decodeKBChecklist(map[string]any{
		"picked":   []any{float64(3), float64(1), float64(1), float64(0)},
		"unpicked": []any{float64(2)},
	})
	require.NoError(t, err)
	assert.Equal(t, []int64{1, 3}, p.Picked)
	assert.Equal(t, []int64{2}, p.Unpicked)

	_, err = decodeKBChecklist(map[string]any{"picked": "nope"})
	assert.Error(t, err)
	_, err = decodeKBChecklist(map[string]any{"picked": []any{float64(1.5)}})
	assert.Error(t, err)
	_, err = decodeKBChecklist(map[string]any{"unpicked": "nope"})
	assert.Error(t, err)

	p, err = decodeKBChecklist(map[string]any{})
	require.NoError(t, err)
	assert.Empty(t, p.Picked)
	assert.Empty(t, p.Unpicked)

	v, err := int64ListField(nil)
	require.NoError(t, err)
	assert.Nil(t, v)

	v, err = int64ListField([]any{float64(5)})
	require.NoError(t, err)
	assert.Equal(t, []int64{5}, v)

	_, err = int64ListField([]any{"5"})
	assert.Error(t, err)
	_, err = int64ListField([]any{float64(2.5)})
	assert.Error(t, err)
	_, err = int64ListField(map[string]any{})
	assert.Error(t, err)
}

func TestMarkHarnessACPInitialized(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Empty and unknown harness ids are no-ops.
	markHarnessACPInitialized("")
	markHarnessACPInitialized("missing-harness")

	require.NoError(t, model.SaveHarness(env.OrigDB, &model.Harness{
		ID: "cov-h1", Vendor: "v", Name: "H1",
	}))
	require.NoError(t, model.LoadHarnessesIntoMemoryFromDB(env.OrigDB))
	t.Cleanup(func() { model.DeleteHarness("cov-h1") })

	markHarnessACPInitialized("cov-h1")
	h := model.GetHarness("cov-h1")
	require.NotNil(t, h)
	assert.True(t, h.ACPInitialized)

	var initFlag int
	require.NoError(t, env.OrigDB.QueryRow(
		"SELECT acp_initialized FROM harnesses WHERE id = ?", "cov-h1").Scan(&initFlag))
	assert.Equal(t, 1, initFlag)

	// A persistence failure is logged, not fatal; the in-memory flag stays set.
	if _, err := env.OrigDB.Exec("DROP TABLE harnesses"); err != nil {
		t.Fatalf("drop harnesses: %v", err)
	}
	markHarnessACPInitialized("cov-h1")
	assert.True(t, model.GetHarness("cov-h1").ACPInitialized)
}

func TestWriteHarnessProbeResult(t *testing.T) {
	h := &model.Harness{
		ID: "probe-h",
		Models: []model.AgentModel{
			{ID: "m-old", Name: "Old"},
		},
	}
	res := &ai.ACPStateProbeResult{
		Models:          []model.AgentModel{{ID: "m1", Name: "Model One"}},
		CurrentModelID:  "m1",
		Modes:           []ai.ModeDef{{ID: "plan", Name: "Plan"}},
		CurrentModeID:   "plan",
		Efforts:         []ai.ThinkingEffortDef{{ID: "high", Name: "High"}},
		CurrentEffortID: "high",
		Commands:        []ai.AvailableCommandInfo{{Name: "help", Description: "help"}},
	}
	rec := httptest.NewRecorder()
	writeHarnessProbeResult(rec, h, res, time.Now())
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body struct {
		Models   []map[string]any `json:"models"`
		ACPState map[string]any   `json:"acpState"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Models, 1)
	assert.Equal(t, "m1", body.Models[0]["id"])
	assert.NotNil(t, body.ACPState["modeState"])
	assert.NotNil(t, body.ACPState["thinkingEffortState"])
	assert.Contains(t, body.ACPState, "commands")

	// No models reported yields an empty array, not null.
	rec = httptest.NewRecorder()
	writeHarnessProbeResult(rec, h, &ai.ACPStateProbeResult{}, time.Now())
	require.Equal(t, http.StatusOK, rec.Code)
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
	assert.Equal(t, "[]", string(raw["models"]))
}

func TestServeAgentsCreateOnHarnessEdgeCases(t *testing.T) {
	defer setupAgentTestEnv(t)()

	origNick := model.UserNickname
	model.UserNickname = "老板"
	t.Cleanup(func() { model.UserNickname = origNick })

	post := func(body map[string]any) *httptest.ResponseRecorder {
		req := newRequest(t, http.MethodPost, "/api/agents", body)
		return callHandler(ServeAgents, req)
	}

	// Invalid name.
	assertStatus(t, post(map[string]any{"harness_id": "codebuddy", "name": ""}), http.StatusBadRequest)

	// Unknown harness.
	assertStatus(t, post(map[string]any{"harness_id": "no-such", "name": "X"}), http.StatusNotFound)

	// Reserved nickname.
	rec := post(map[string]any{"harness_id": "codebuddy", "name": "老板"})
	assertStatus(t, rec, http.StatusConflict)
	assert.Contains(t, rec.Body.String(), "AgentNameReserved")

	// Successful creation then a duplicate name.
	rec = post(map[string]any{"harness_id": "codebuddy", "name": "Wizard Agent", "specialty": "x"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = post(map[string]any{"harness_id": "codebuddy", "name": "Wizard Agent"})
	assertStatus(t, rec, http.StatusConflict)
	assert.Contains(t, rec.Body.String(), "AgentNameTaken")
}

func TestServeAgentsCreateCustomACPEdgeCases(t *testing.T) {
	defer setupAgentTestEnv(t)()

	post := func(body map[string]any) *httptest.ResponseRecorder {
		req := newRequest(t, http.MethodPost, "/api/agents", body)
		return callHandler(ServeAgents, req)
	}

	// Invalid name.
	assertStatus(t, post(map[string]any{"name": ""}), http.StatusBadRequest)
	// Missing command.
	assertStatus(t, post(map[string]any{"name": "Custom"}), http.StatusBadRequest)

	rec := post(map[string]any{"name": "Custom", "acp_command": "my-acp --serve"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = post(map[string]any{"name": "Custom", "acp_command": "my-acp --serve"})
	assertStatus(t, rec, http.StatusConflict)
	assert.Contains(t, rec.Body.String(), "AgentNameTaken")
}

func TestServeAgentsPatchKBChecklist(t *testing.T) {
	defer setupAgentTestEnv(t)()

	// Non-object value is rejected.
	req := newRequest(t, http.MethodPatch, "/api/agents", map[string]any{
		"id": "codebuddy", "kb_collections": "bad",
	})
	assertStatus(t, callHandler(ServeAgents, req), http.StatusBadRequest)

	// Invalid entry shape is rejected.
	req = newRequest(t, http.MethodPatch, "/api/agents", map[string]any{
		"id": "codebuddy", "kb_collections": map[string]any{"picked": []any{1.5}},
	})
	assertStatus(t, callHandler(ServeAgents, req), http.StatusBadRequest)

	// Valid checklist is stored and normalized.
	req = newRequest(t, http.MethodPatch, "/api/agents", map[string]any{
		"id": "codebuddy",
		"kb_collections": map[string]any{
			"picked":   []any{3, 1, 1},
			"unpicked": []any{2},
		},
	})
	rec := callHandler(ServeAgents, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	updated := model.GetAgent("codebuddy")
	require.NotNil(t, updated)
	assert.Equal(t, []int64{1, 3}, updated.KBCollections.Picked)
	assert.Equal(t, []int64{2}, updated.KBCollections.Unpicked)
}
