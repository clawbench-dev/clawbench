package mail

import (
	"net/http"
	"testing"

	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The translate endpoint is a thin wrapper; the model call itself is covered by
// internal/mailtrans. These tests pin the HTTP contract: method, language
// validation and the "nothing to translate" answer, none of which reach a
// provider.
func TestServeMailMessageTranslate_MethodAndValidation(t *testing.T) {
	teardown := setupMailHandlerEnv(t)
	defer teardown()
	acc := seedMailAccount(t)
	_, msg := seedMailMessage(t, acc.ID)

	w := callHandler(ServeMailMessageSubRoutes,
		newRequest(t, http.MethodGet, "/api/mail/messages/1/translate", nil))
	assertStatus(t, w, http.StatusMethodNotAllowed)

	w = callHandler(ServeMailMessageSubRoutes,
		newRequest(t, http.MethodPost, "/api/mail/messages/1/translate", map[string]any{"targetLang": "xx"}))
	assertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "MailTranslateBadLang")

	// The seeded message has no stored body, so there is nothing to translate.
	w = callHandler(ServeMailMessageSubRoutes,
		newRequest(t, http.MethodPost, "/api/mail/messages/1/translate", map[string]any{"targetLang": "zh"}))
	assertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "MailTranslateNoBody")

	// A successful request needs a model; the missing-body answer above proves
	// the body is read before the provider is touched, so a body plus no model
	// must surface the "configure a model" message instead of a generic error.
	require.NoError(t, service.SaveMailMessageBody(msg.ID, "正文", "<p>正文</p>", "正文"))
	w = callHandler(ServeMailMessageSubRoutes,
		newRequest(t, http.MethodPost, "/api/mail/messages/1/translate", map[string]any{"targetLang": "zh"}))
	assertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "MailTranslateNoModel")
}
