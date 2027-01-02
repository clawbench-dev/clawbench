package providerusage

import (
	"clawbench/internal/i18n"
	"clawbench/internal/model"
)

// tr localizes a backend message using the server's configured language.
func tr(key string, data ...map[string]any) string {
	loc := i18n.LocalizerForLocale(model.Language)
	if len(data) > 0 {
		return i18n.T(loc, key, data[0])
	}
	return i18n.T(loc, key)
}
