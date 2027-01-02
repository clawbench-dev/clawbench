package configcenter

import (
	"clawbench/internal/i18n"
	"clawbench/internal/model"
)

// tr localizes a backend message using the server's configured language.
// The config center runs mostly in background goroutines (startup pull,
// heartbeat, profile report) that have no HTTP request, so the persisted
// language is the only locale source.
func tr(key string, data ...map[string]any) string {
	lang := model.Language
	if lang == "" {
		// The startup pull runs before the config (and its language) is
		// applied, so fall back to the product default instead of English.
		lang = model.DefaultLanguage
	}
	loc := i18n.LocalizerForLocale(lang)
	if len(data) > 0 {
		return i18n.T(loc, key, data[0])
	}
	return i18n.T(loc, key)
}
