package handler

import (
	"net/http"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/handlertest"
	"clawbench/internal/model"
	"clawbench/internal/store"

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

	prev := model.ConfigInstance.AISummary
	model.ConfigInstance.AISummary = model.AISummaryConfig{}
	t.Cleanup(func() { model.ConfigInstance.AISummary = prev })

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
