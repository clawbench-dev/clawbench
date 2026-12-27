package handler

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"clawbench/internal/model"
	"clawbench/internal/texttrans"
)

// ServeTranslateLangs handles GET /api/ai/translate/langs: the languages a
// translation can land in.
//
// The list lives in one place on the server (texttrans.SupportedLangs), so the
// frontend does not have to keep a second copy in sync. The selection toolbar
// needs it because "already in the interface language → translate into the
// other supported ones" has to know what "the other ones" are, and the interface
// itself only ships two of them.
func ServeTranslateLangs(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	langs := make([]map[string]string, 0, len(texttrans.SupportedLangs()))
	for _, code := range texttrans.SupportedLangs() {
		name, _ := texttrans.LangName(code)
		langs = append(langs, map[string]string{jsonKeyCode: code, "label": name})
	}
	writeJSON(w, http.StatusOK, map[string]any{"langs": langs})
}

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

// maxTranslateFragments is a safety valve for absurd input (a 20k-cell table),
// not a product limit: normal tables are translated whole.
const maxTranslateFragments = 20000

// ServeTranslateFragments handles POST /api/ai/translate/fragments: translate a
// list of independent strings (table cells) and return them in the same order.
func ServeTranslateFragments(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Fragments  []string `json:"fragments"`
		TargetLang string   `json:"targetLang"`
		Refresh    bool     `json:"refresh"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Fragments) > maxTranslateFragments {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "TranslateTooLong")
		return
	}
	translations, err := texttrans.TranslateFragments(r.Context(), req.Fragments, req.TargetLang, req.Refresh)
	if err != nil {
		writeTranslateError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"translations": translations})
}

// ServeTranslateHTMLPreview serves a translated copy of an HTML file.
//
// The translated document is served from this endpoint instead of the file's
// own URL, so a <base> tag is injected to keep relative stylesheets, images and
// scripts resolving beside the original file.
func ServeTranslateHTMLPreview(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	raw := r.URL.Query().Get("path")
	if raw == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPath")
		return
	}

	data, baseHref, ok := loadHTMLPreviewSource(w, r, projectPath, raw)
	if !ok {
		return
	}

	refresh := r.URL.Query().Get("refresh") == "1"
	htmlOut, err := texttrans.TranslateMarkup(r.Context(), string(data), r.URL.Query().Get("lang"), refresh)
	if err != nil {
		writeTranslateError(w, r, err)
		return
	}
	if baseHref != "" {
		htmlOut = injectBaseHref(htmlOut, baseHref)
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	// The response IS the user's own HTML file, translated; serving it as HTML
	// is the entire point of this endpoint (same as /api/fs/raw/).
	_, _ = w.Write([]byte(htmlOut)) //nolint:gosec // serving the requested file's own markup
}

// loadHTMLPreviewSource resolves and reads the HTML file (real path or archive
// entry) for translation, plus the <base> href that keeps relative assets working.
func loadHTMLPreviewSource(w http.ResponseWriter, r *http.Request, projectPath, raw string) (data []byte, baseHref string, ok bool) {
	if archiveAbs, inner, isVirtual := resolveVirtualQueryPath(projectPath, raw); isVirtual && inner != "" {
		var err error
		data, err = readVirtualArchiveFile(archiveAbs, inner, 8<<20)
		if err != nil {
			if errors.Is(err, errVirtualTooLarge) {
				writeLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLarge")
				return nil, "", false
			}
			writeArchiveReadError(w, r, err)
			return nil, "", false
		}
		if !filepath.IsAbs(raw) {
			baseHref = rawFileBaseHref(raw)
		}
		return data, baseHref, true
	}

	var absPath string
	if filepath.IsAbs(raw) {
		if !isPathUnderAnyRoot(raw) {
			writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
			return nil, "", false
		}
		absPath = filepath.Clean(raw)
	} else {
		basePath, _ := filepath.Abs(projectPath)
		resolved, valid := validateAndResolveReadPath(w, r, basePath, path.Clean(raw))
		if !valid {
			return nil, "", false
		}
		absPath = resolved
		baseHref = rawFileBaseHref(raw)
	}

	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() {
		writeLocalizedError(w, r, model.NotFound(nil, "FileNotFoundShort"))
		return nil, "", false
	}
	if info.Size() > 8<<20 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLarge")
		return nil, "", false
	}
	data, err = os.ReadFile(absPath)
	if err != nil {
		writeLocalizedError(w, r, model.NotFound(nil, "FileNotFoundShort"))
		return nil, "", false
	}
	return data, baseHref, true
}

// rawFileBaseHref builds the directory URL the preview's relative references
// must resolve against, matching /api/fs/raw/.
func rawFileBaseHref(relPath string) string {
	dir := path.Dir(relPath)
	if dir == "." || dir == "/" {
		return "/api/fs/raw/"
	}
	segments := strings.Split(dir, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	return "/api/fs/raw/" + strings.Join(segments, "/") + "/"
}

// injectBaseHref puts the base tag first in <head>, so every relative reference
// in the document resolves against the original file's directory.
func injectBaseHref(doc, href string) string {
	tag := `<base href="` + href + `">`
	lower := strings.ToLower(doc)
	if i := strings.Index(lower, "<head"); i >= 0 {
		if j := strings.Index(lower[i:], ">"); j >= 0 {
			at := i + j + 1
			return doc[:at] + tag + doc[at:]
		}
	}
	return tag + doc
}
