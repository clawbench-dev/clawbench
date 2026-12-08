package mail

import (
	"net/http"
	"testing"

	"clawbench/internal/mailstore"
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

	// GET restores the cached translation; with none cached it is null, not an
	// error — "never translated" is the normal state of a mail.
	w := callHandler(ServeMailMessageSubRoutes,
		newRequest(t, http.MethodGet, "/api/mail/messages/1/translate", nil))
	assertStatus(t, w, http.StatusOK)
	assert.Contains(t, w.Body.String(), `"translation":null`)

	require.NoError(t, mailstore.SaveMailTranslation(mailstore.MailTranslation{
		MessageID: msg.ID, TargetLang: "zh", Body: "缓存译文", Model: "m", CreatedAt: 1,
	}))
	w = callHandler(ServeMailMessageSubRoutes,
		newRequest(t, http.MethodGet, "/api/mail/messages/1/translate", nil))
	assertStatus(t, w, http.StatusOK)
	assert.Contains(t, w.Body.String(), "缓存译文")

	w = callHandler(ServeMailMessageSubRoutes,
		newRequest(t, http.MethodPut, "/api/mail/messages/1/translate", nil))
	assertStatus(t, w, http.StatusMethodNotAllowed)

	w = callHandler(ServeMailMessageSubRoutes,
		newRequest(t, http.MethodPost, "/api/mail/messages/1/translate", map[string]any{"targetLang": "xx"}))
	assertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "MailTranslateBadLang")

	// The seeded message has no stored body, so there is nothing to translate.
	// (English, because Chinese is already cached above and would be served
	// from the cache.)
	w = callHandler(ServeMailMessageSubRoutes,
		newRequest(t, http.MethodPost, "/api/mail/messages/1/translate", map[string]any{"targetLang": "en"}))
	assertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "MailTranslateNoBody")

	// A successful request needs a model; the missing-body answer above proves
	// the body is read before the provider is touched, so a body plus no model
	// must surface the "configure a model" message instead of a generic error.
	require.NoError(t, service.SaveMailMessageBody(msg.ID, "正文", "<p>正文</p>", "正文"))
	w = callHandler(ServeMailMessageSubRoutes,
		newRequest(t, http.MethodPost, "/api/mail/messages/1/translate", map[string]any{"targetLang": "en"}))
	assertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "MailTranslateNoModel")
}
