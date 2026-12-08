package handler

import (
	"errors"
	"net/http"

	"clawbench/internal/texttrans"
)

// ServeTranslate handles POST /api/ai/translate: translate a piece of text
// (an issue/PR body or comment) with the shared summary model.
//
// It is intentionally text-in / text-out: callers already hold the content, so
// there is no item identity to resolve, and the result is cached by content
// hash — the same paragraph is only paid for once.
func ServeTranslate(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Text       string `json:"text"`
		TargetLang string `json:"targetLang"`
		Refresh    bool   `json:"refresh"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	translation, err := texttrans.Translate(r.Context(), req.Text, req.TargetLang, req.Refresh)
	if err != nil {
		writeTranslateError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"translation": translation})
}

// writeTranslateError maps translation failures onto localized messages.
func writeTranslateError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, texttrans.ErrUnsupportedLang):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "TranslateBadLang")
	case errors.Is(err, texttrans.ErrNoModel):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "TranslateNoModel")
	case errors.Is(err, texttrans.ErrEmptyText):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "TranslateEmptyText")
	case errors.Is(err, texttrans.ErrTooLong):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "TranslateTooLong")
	case errors.Is(err, texttrans.ErrModelFailed):
		writeLocalizedErrorf(w, r, http.StatusBadGateway, "TranslateFailed")
	default:
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
	}
}
