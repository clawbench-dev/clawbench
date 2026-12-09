package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"clawbench/internal/model"
)

// The Webhook channel's fields must survive a PATCH round trip: a key that is
// in PatchableConfigPaths but missing from applyConfigPatch is accepted and
// written to config.yaml, yet ConfigInstance keeps the old value — the form
// would snap back on the next load.
func TestServeConfig_Patch_Webhook(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{
		"push_mode": "webhook",
		"webhook": {
			"url": " https://example.com/hook ",
			"method": "put",
			"format": "form",
			"body": "subject={{title}}&message={{body}}",
			"headers": "X-Token: abc",
			"timeout_seconds": 7,
			"retry_count": 2
		}
	}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())

	got := model.ConfigInstance.Webhook
	assert.Equal(t, "https://example.com/hook", got.URL, "URL must be trimmed")
	assert.Equal(t, "PUT", got.Method, "method must be canonicalized")
	assert.Equal(t, "form", got.Format)
	assert.Equal(t, "subject={{title}}&message={{body}}", got.Body)
	assert.Equal(t, "X-Token: abc", got.Headers)
	assert.Equal(t, 7, got.TimeoutSeconds)
	assert.Equal(t, 2, got.RetryCount)
	assert.Equal(t, "webhook", model.ConfigInstance.PushMode)
	// Every webhook field is hot: a saved change applies to the next send.
	assert.NotContains(t, w.Body.String(), `"needs_restart":true`)
}

// Blank optional fields must come back as their defaults, not as empty strings:
// applyConfigPatch does not re-run ApplyDefaults, so without the explicit
// NormalizeWebhook call a freshly saved panel would hold a blank method until
// restart.
func TestServeConfig_Patch_WebhookDefaults(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"webhook":{"url":"https://example.com/hook"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())

	got := model.ConfigInstance.Webhook
	assert.Equal(t, "POST", got.Method)
	assert.Equal(t, "json", got.Format)
	assert.Equal(t, model.DefaultWebhookBody(model.WebhookFormatJSON), got.Body,
		"a blank template must come back as the default one")
	assert.Equal(t, 10, got.TimeoutSeconds)
}

// Selecting the channel without a URL must be refused server-side, not only by
// the form: otherwise an API client can leave the channel "on" and silently
// sending nothing.
func TestServeConfig_Patch_WebhookRequiresURL(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"push_mode":"webhook"}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "webhook.url is required")
	assert.NotEqual(t, "webhook", model.ConfigInstance.PushMode, "the rejected patch must not apply")
}

// Clearing the URL while the channel stays selected is refused even when the
// saved config still has one: the patch is what the user asked to store, and an
// empty URL under push_mode=webhook would be a channel that sends nothing.
func TestServeConfig_Patch_WebhookClearedURLRejected(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{
		PushMode: "webhook",
		Webhook:  model.WebhookConfig{URL: "https://old.example.com/hook"},
	}

	body := `{"push_mode":"webhook","webhook":{"url":""}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "webhook.url is required")
	assert.Equal(t, "https://old.example.com/hook", model.ConfigInstance.Webhook.URL,
		"the rejected patch must not clear the stored URL")
}

// A template the user wrote must survive the PATCH untouched: NormalizeWebhook
// only fills a blank body, it must never replace a real one.
func TestServeConfig_Patch_WebhookKeepsCustomTemplate(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.ConfigInstance = model.Config{}

	body := `{"webhook":{"url":"https://example.com/hook","format":"text","body":"{{title}} only"}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "{{title}} only", model.ConfigInstance.Webhook.Body)
	assert.Equal(t, "text", model.ConfigInstance.Webhook.Format)
}
