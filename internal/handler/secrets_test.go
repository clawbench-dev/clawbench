package handler

import (
	"net/http"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/secretstore"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupSecretsHandlerTest(t *testing.T) func() {
	t.Helper()
	_, teardown := setupTestEnv(t)
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	return func() {
		model.DataDir = origDataDir
		teardown()
	}
}

func TestServeSecrets_ListEmptyReturnsArray(t *testing.T) {
	defer setupSecretsHandlerTest(t)()

	req := newRequest(t, http.MethodGet, "/api/secrets", nil)
	w := callHandler(ServeSecrets, req)
	assertStatus(t, w, http.StatusOK)

	var resp struct {
		Secrets []secretstore.Meta `json:"secrets"`
	}
	decodeRespJSON(t, w.Body, &resp)
	require.NotNil(t, resp.Secrets, "empty list must encode as [] not null")
	assert.Empty(t, resp.Secrets)
}

func TestServeSecrets_CreateListAndNoValueLeak(t *testing.T) {
	defer setupSecretsHandlerTest(t)()

	body := map[string]any{"name": " OPENAI_API_KEY ", "description": "调用 OpenAI 接口", "value": "sk-secret-value"}
	req := newRequest(t, http.MethodPost, "/api/secrets", body)
	w := callHandler(ServeSecrets, req)
	assertStatus(t, w, http.StatusCreated)
	assert.NotContains(t, w.Body.String(), "sk-secret-value", "response must never contain the value")
	assert.NotContains(t, w.Body.String(), `"value"`)

	var created secretstore.Meta
	decodeRespJSON(t, w.Body, &created)
	assert.Equal(t, "OPENAI_API_KEY", created.Name)
	assert.Equal(t, "调用 OpenAI 接口", created.Description)
	assert.NotEmpty(t, created.UpdatedAt)

	req = newRequest(t, http.MethodGet, "/api/secrets", nil)
	w = callHandler(ServeSecrets, req)
	assertStatus(t, w, http.StatusOK)
	assert.NotContains(t, w.Body.String(), "sk-secret-value")
	var resp struct {
		Secrets []secretstore.Meta `json:"secrets"`
	}
	decodeRespJSON(t, w.Body, &resp)
	require.Len(t, resp.Secrets, 1)
	assert.Equal(t, "OPENAI_API_KEY", resp.Secrets[0].Name)
}

func TestServeSecrets_CreateValidation(t *testing.T) {
	defer setupSecretsHandlerTest(t)()

	cases := []struct {
		name   string
		body   map[string]any
		status int
		msgKey string
	}{
		{"invalid name", map[string]any{"name": "bad-name", "value": "v"}, http.StatusBadRequest, "InvalidSecretName"},
		{"reserved name", map[string]any{"name": "PATH", "value": "v"}, http.StatusBadRequest, "ReservedSecretName"},
		{"empty value", map[string]any{"name": "API_KEY", "value": ""}, http.StatusBadRequest, "InvalidSecretValue"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := newRequest(t, http.MethodPost, "/api/secrets", tc.body)
			w := callHandler(ServeSecrets, req)
			assertStatus(t, w, tc.status)
			var errResp model.ErrorResponse
			decodeRespJSON(t, w.Body, &errResp)
			assert.Equal(t, tc.msgKey, errResp.MsgKey)
		})
	}

	// Duplicate name.
	require.NoError(t, secretstore.Create("API_KEY", "x", "value-123456"))
	req := newRequest(t, http.MethodPost, "/api/secrets", map[string]any{"name": "API_KEY", "value": "value-123456"})
	w := callHandler(ServeSecrets, req)
	assertStatus(t, w, http.StatusConflict)
	var errResp model.ErrorResponse
	decodeRespJSON(t, w.Body, &errResp)
	assert.Equal(t, "SecretNameExists", errResp.MsgKey)
}

func TestServeSecretSubRoutes_UpdateAndRename(t *testing.T) {
	defer setupSecretsHandlerTest(t)()
	require.NoError(t, secretstore.Create("OLD_NAME", "old", "old-value-123"))

	// Meta-only update.
	req := newRequest(t, http.MethodPut, "/api/secrets/OLD_NAME", map[string]any{"name": "OLD_NAME", "description": "new"})
	w := callHandler(ServeSecretSubRoutes, req)
	assertStatus(t, w, http.StatusOK)
	vals, err := secretstore.ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "old-value-123", vals["OLD_NAME"])

	// Rename + new value.
	req = newRequest(t, http.MethodPut, "/api/secrets/OLD_NAME", map[string]any{
		"name": "NEW_NAME", "description": "renamed", "value": "new-value-456",
	})
	w = callHandler(ServeSecretSubRoutes, req)
	assertStatus(t, w, http.StatusOK)
	assert.NotContains(t, w.Body.String(), "new-value-456")
	var meta secretstore.Meta
	decodeRespJSON(t, w.Body, &meta)
	assert.Equal(t, "NEW_NAME", meta.Name)
	assert.Equal(t, "renamed", meta.Description)

	vals, err = secretstore.ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"NEW_NAME": "new-value-456"}, vals)

	// Missing and collision.
	req = newRequest(t, http.MethodPut, "/api/secrets/MISSING", map[string]any{"name": "MISSING", "description": "x"})
	w = callHandler(ServeSecretSubRoutes, req)
	assertStatus(t, w, http.StatusNotFound)

	require.NoError(t, secretstore.Create("OTHER", "x", "other-value-789"))
	req = newRequest(t, http.MethodPut, "/api/secrets/NEW_NAME", map[string]any{"name": "OTHER", "description": "x"})
	w = callHandler(ServeSecretSubRoutes, req)
	assertStatus(t, w, http.StatusConflict)
}

func TestServeSecretSubRoutes_DeleteAndMethodErrors(t *testing.T) {
	defer setupSecretsHandlerTest(t)()
	require.NoError(t, secretstore.Create("API_KEY", "x", "value-123456"))

	req := newRequest(t, http.MethodDelete, "/api/secrets/API_KEY", nil)
	w := callHandler(ServeSecretSubRoutes, req)
	assertStatus(t, w, http.StatusOK)

	list, err := secretstore.List()
	require.NoError(t, err)
	assert.Empty(t, list)

	req = newRequest(t, http.MethodPost, "/api/secrets/API_KEY", nil)
	w = callHandler(ServeSecretSubRoutes, req)
	assertStatus(t, w, http.StatusMethodNotAllowed)

	req = newRequest(t, http.MethodPost, "/api/secrets", nil)
	w = callHandler(ServeSecrets, req)
	assertStatus(t, w, http.StatusBadRequest) // nil body fails JSON decode

	req = newRequest(t, http.MethodDelete, "/api/secrets/", nil)
	w = callHandler(ServeSecretSubRoutes, req)
	assertStatus(t, w, http.StatusBadRequest)
}

func TestServeSecretRotate_ReencryptsAndReportsCount(t *testing.T) {
	defer setupSecretsHandlerTest(t)()
	require.NoError(t, secretstore.Create("API_KEY", "x", "value-123456"))
	require.NoError(t, secretstore.Create("DB_PASSWORD", "y", "other-value-789"))

	req := newRequest(t, http.MethodPost, "/api/secrets/rotate-key", nil)
	w := callHandler(ServeSecretRotate, req)
	assertStatus(t, w, http.StatusOK)
	assert.NotContains(t, w.Body.String(), "value-123456", "the response carries no credential value")
	assert.NotContains(t, w.Body.String(), "other-value-789")

	var resp struct {
		Rotated int `json:"rotated"`
	}
	decodeRespJSON(t, w.Body, &resp)
	assert.Equal(t, 2, resp.Rotated)

	// Values survive the rotation.
	vals, err := secretstore.ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"API_KEY":     "value-123456",
		"DB_PASSWORD": "other-value-789",
	}, vals)

	// Only POST.
	req = newRequest(t, http.MethodGet, "/api/secrets/rotate-key", nil)
	w = callHandler(ServeSecretRotate, req)
	assertStatus(t, w, http.StatusMethodNotAllowed)
}
