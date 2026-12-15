package handler

import (
	"net/http"
	"strings"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/handlertest"
	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/texttrans"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The translate endpoint is a thin wrapper around internal/texttrans (which has
// its own tests). These pin the HTTP contract: method, validation and the
// "no model configured" answer, none of which reach a provider.
func TestServeTranslate_Validation(t *testing.T) {
	_, teardown := handlertest.Setup(t)
	defer teardown()
	_, err := store.WriteExec(dbschema.TextTranslationsDDL)
	require.NoError(t, err)

	prev := model.ConfigInstance.HelperModel
	model.ConfigInstance.HelperModel = model.HelperModelConfig{}
	t.Cleanup(func() { model.ConfigInstance.HelperModel = prev })

	w := handlertest.Call(ServeTranslate,
		handlertest.NewRequest(t, http.MethodGet, "/api/ai/translate", nil))
	handlertest.AssertStatus(t, w, http.StatusMethodNotAllowed)

	w = handlertest.Call(ServeTranslate,
		handlertest.NewRequest(t, http.MethodPost, "/api/ai/translate",
			map[string]any{"text": "   ", "targetLang": "zh"}))
	handlertest.AssertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "TranslateEmptyText")

	w = handlertest.Call(ServeTranslate,
		handlertest.NewRequest(t, http.MethodPost, "/api/ai/translate",
			map[string]any{"text": "hello", "targetLang": "xx"}))
	handlertest.AssertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "TranslateBadLang")

	w = handlertest.Call(ServeTranslate,
		handlertest.NewRequest(t, http.MethodPost, "/api/ai/translate",
			map[string]any{"text": "hello", "targetLang": "zh"}))
	handlertest.AssertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "TranslateNoModel")
}

func TestServeTranslateLangs(t *testing.T) {
	// GET only: the list is a fixed part of the translation contract, not a
	// lookup that takes parameters.
	w := handlertest.Call(ServeTranslateLangs,
		handlertest.NewRequest(t, http.MethodPost, "/api/ai/translate/langs", nil))
	handlertest.AssertStatus(t, w, http.StatusMethodNotAllowed)

	w = handlertest.Call(ServeTranslateLangs,
		handlertest.NewRequest(t, http.MethodGet, "/api/ai/translate/langs", nil))
	handlertest.AssertStatus(t, w, http.StatusOK)

	// The list the selection toolbar turns into "translate into the other
	// supported ones" — it must match what the translate endpoint accepts, or
	// the UI would offer a language the server rejects.
	body := w.Body.String()
	assert.Contains(t, body, `"code":"zh"`)
	assert.Contains(t, body, `"code":"en"`)
	assert.Contains(t, body, `"code":"ja"`)
	assert.Contains(t, body, `"label":"Simplified Chinese"`)
	for _, code := range texttrans.SupportedLangs() {
		assert.Contains(t, body, `"code":"`+code+`"`)
	}
}

func TestServeTranslateFragments_Validation(t *testing.T) {
	_, teardown := handlertest.Setup(t)
	defer teardown()
	_, err := store.WriteExec(dbschema.TextTranslationsDDL)
	require.NoError(t, err)

	prev := model.ConfigInstance.HelperModel
	model.ConfigInstance.HelperModel = model.HelperModelConfig{}
	t.Cleanup(func() { model.ConfigInstance.HelperModel = prev })

	w := handlertest.Call(ServeTranslateFragments,
		handlertest.NewRequest(t, http.MethodGet, "/api/ai/translate/fragments", nil))
	handlertest.AssertStatus(t, w, http.StatusMethodNotAllowed)

	w = handlertest.Call(ServeTranslateFragments,
		handlertest.NewRequest(t, http.MethodPost, "/api/ai/translate/fragments",
			map[string]any{"fragments": []string{}, "targetLang": "zh"}))
	handlertest.AssertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "TranslateEmptyText")

	w = handlertest.Call(ServeTranslateFragments,
		handlertest.NewRequest(t, http.MethodPost, "/api/ai/translate/fragments",
			map[string]any{"fragments": []string{"a"}, "targetLang": "xx"}))
	handlertest.AssertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "TranslateBadLang")

	tooMany := make([]string, maxTranslateFragments+1)
	for i := range tooMany {
		tooMany[i] = "x"
	}
	w = handlertest.Call(ServeTranslateFragments,
		handlertest.NewRequest(t, http.MethodPost, "/api/ai/translate/fragments",
			map[string]any{"fragments": tooMany, "targetLang": "zh"}))
	handlertest.AssertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "TranslateTooLong")
}

func TestServeTranslateHTMLPreview_Validation(t *testing.T) {
	env, teardown := handlertest.Setup(t)
	defer teardown()
	_, err := store.WriteExec(dbschema.TextTranslationsDDL)
	require.NoError(t, err)

	prev := model.ConfigInstance.HelperModel
	model.ConfigInstance.HelperModel = model.HelperModelConfig{}
	t.Cleanup(func() { model.ConfigInstance.HelperModel = prev })

	w := handlertest.Call(ServeTranslateHTMLPreview,
		handlertest.NewRequest(t, http.MethodPost, "/api/ai/translate/html-preview", nil))
	handlertest.AssertStatus(t, w, http.StatusMethodNotAllowed)

	req := handlertest.WithProjectCookie(
		handlertest.NewRequest(t, http.MethodGet, "/api/ai/translate/html-preview?lang=zh", nil), env.ProjectDir,
	)
	w = handlertest.Call(ServeTranslateHTMLPreview, req)
	handlertest.AssertStatus(t, w, http.StatusBadRequest)

	req = handlertest.WithProjectCookie(
		handlertest.NewRequest(t, http.MethodGet, "/api/ai/translate/html-preview?path=missing.html&lang=zh", nil), env.ProjectDir,
	)
	w = handlertest.Call(ServeTranslateHTMLPreview, req)
	handlertest.AssertStatus(t, w, http.StatusNotFound)

	// A real file resolves and reaches the model, which is not configured here.
	handlertest.CreateFile(t, env.ProjectDir, "index.html", "<p>Hello</p>")
	req = handlertest.WithProjectCookie(
		handlertest.NewRequest(t, http.MethodGet, "/api/ai/translate/html-preview?path=index.html&lang=zh", nil), env.ProjectDir,
	)
	w = handlertest.Call(ServeTranslateHTMLPreview, req)
	handlertest.AssertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "TranslateNoModel")
}

func TestTranslateHTMLPreview_BaseHref(t *testing.T) {
	assert.Equal(t, "/api/fs/raw/docs/", rawFileBaseHref("docs/a.html"))
	assert.Equal(t, "/api/fs/raw/", rawFileBaseHref("a.html"))

	doc := "<html><head><title>x</title></head><body>hi</body></html>"
	got := injectBaseHref(doc, "/api/fs/raw/docs/")
	assert.Contains(t, got, `<head><base href="/api/fs/raw/docs/">`)

	// No <head>: the base still goes first so relative URLs resolve.
	assert.True(t, strings.HasPrefix(injectBaseHref("<p>x</p>", "/api/fs/raw/"), `<base href="/api/fs/raw/">`))
}
