package mail

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/mailstore"
	"clawbench/internal/mailtrans"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// translateErrorCase is one entry of the error-mapping table: the error a
// translation can fail with, the status the UI branches on, and the message key
// it renders.
type translateErrorCase struct {
	name   string
	err    error
	status int
	key    string
}

func translateErrorCases() []translateErrorCase {
	return []translateErrorCase{
		{"unsupported language", mailtrans.ErrUnsupportedLang, http.StatusBadRequest, "MailTranslateBadLang"},
		{"no model", mailtrans.ErrNoModel, http.StatusBadRequest, "MailTranslateNoModel"},
		{"no body", mailtrans.ErrNoBody, http.StatusBadRequest, "MailTranslateNoBody"},
		{"too long", mailtrans.ErrTooLong, http.StatusBadRequest, "MailTranslateTooLong"},
		{"model failed", mailtrans.ErrModelFailed, http.StatusBadGateway, "MailTranslateFailed"},
	}
}

// Every translation failure gets its own status and key: one shared "translation
// failed" would leave the user with no idea whether to configure a model, pick a
// supported language or try again.
func TestWriteMailTranslateError_MapsEveryKind(t *testing.T) {
	for _, c := range translateErrorCases() {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handled := writeMailTranslateError(rec,
				httptest.NewRequest(http.MethodPost, "/api/mail/messages/1/translate", http.NoBody), c.err)
			require.True(t, handled, "the error must be claimed by the translate mapper")
			assert.Equal(t, c.status, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), c.key)
		})
	}
}

// A non-translation error must be left for writeMailError, which is why the
// helper reports whether it answered.
func TestWriteMailTranslateError_LeavesForeignErrorsAlone(t *testing.T) {
	rec := httptest.NewRecorder()
	handled := writeMailTranslateError(rec,
		httptest.NewRequest(http.MethodPost, "/api/mail/messages/1/translate", http.NoBody),
		errors.New("something else"))
	assert.False(t, handled)
	assert.Equal(t, http.StatusOK, rec.Code, "an unclaimed error must not write a response")
}

// The mapping is reached from writeMailError too, so an endpoint that reports a
// translate failure without going through the translate handler still answers
// correctly.
func TestWriteMailError_RoutesTranslateFailures(t *testing.T) {
	for _, c := range translateErrorCases() {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeMailError(rec,
				httptest.NewRequest(http.MethodPost, "/api/mail/messages/1/translate", http.NoBody), c.err)
			assert.Equal(t, c.status, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), c.key)
		})
	}
}

// A translated body with no inline image is returned untouched, and a body whose
// only "cid:" appears in text (not a source) must not be rewritten into a
// broken markup.
func TestRewriteTranslationCids(t *testing.T) {
	teardown := setupMailHandlerEnv(t)
	defer teardown()
	acc := seedMailAccount(t)
	_, msg := seedMailMessage(t, acc.ID)

	// No html at all: nothing to rewrite.
	tr := mailstore.MailTranslation{MessageID: msg.ID, TargetLang: "en", Body: "Hi"}
	rewriteTranslationCids(&tr, msg.ID)
	assert.Empty(t, tr.BodyHTML)

	// Html without cid: unchanged, and no attachment lookup happens.
	tr = mailstore.MailTranslation{MessageID: msg.ID, TargetLang: "en", BodyHTML: "<p>Hi</p>"}
	rewriteTranslationCids(&tr, msg.ID)
	assert.Equal(t, "<p>Hi</p>", tr.BodyHTML)

	// A cid the message has no attachment for is left alone: inventing an
	// attachment id would point the reader at the wrong file, so the tag keeps
	// the cid it came with.
	tr = mailstore.MailTranslation{MessageID: msg.ID, TargetLang: "en", BodyHTML: `<p><img src="cid:absent"></p>`}
	rewriteTranslationCids(&tr, msg.ID)
	assert.Contains(t, tr.BodyHTML, "cid:absent")
}

// The translate sub-route is reachable only through the message dispatcher: a
// sub-resource that is not one of the known ones is a 404, not a crash.
func TestServeMailMessageSubRoutes_UnknownSubResource(t *testing.T) {
	teardown := setupMailHandlerEnv(t)
	defer teardown()
	acc := seedMailAccount(t)
	_, msg := seedMailMessage(t, acc.ID)

	w := callHandler(ServeMailMessageSubRoutes,
		newRequest(t, http.MethodGet, "/api/mail/messages/"+itoa(msg.ID)+"/nope", nil))
	assertStatus(t, w, http.StatusNotFound)
}

// An attachment id that is not a positive number is a 404: the path segment is
// user input and must not reach the store.
func TestServeMailMessageSubRoutes_InvalidAttachmentID(t *testing.T) {
	teardown := setupMailHandlerEnv(t)
	defer teardown()
	acc := seedMailAccount(t)
	_, msg := seedMailMessage(t, acc.ID)

	for _, seg := range []string{"abc", "0", "-1"} {
		w := callHandler(ServeMailMessageSubRoutes,
			newRequest(t, http.MethodGet, "/api/mail/messages/"+itoa(msg.ID)+"/attachments/"+seg, nil))
		assertStatus(t, w, http.StatusNotFound)
		assert.NotContains(t, strings.ToLower(w.Body.String()), "sql")
	}
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	var b []byte
	neg := v < 0
	if neg {
		v = -v
	}
	for v > 0 {
		b = append([]byte{byte('0' + v%10)}, b...)
		v /= 10
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}
