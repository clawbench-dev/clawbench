package i18n

import (
	"embed"
	"net/http"

	"clawbench/internal/model"

	"github.com/nicksnyder/go-i18n/v2/i18n"
	"golang.org/x/text/language"
	"gopkg.in/yaml.v3"
)

//go:embed locales/*.yaml
var localeFS embed.FS

// bundle holds every translation and is fully built before any goroutine can
// see it (Go runs package initialization before main, and before any test in
// this package). It is never reassigned and never loaded into again: the only
// loader is newBundle, and it takes the bundle as a parameter rather than
// touching this variable, so a future runtime reload cannot silently start
// mutating translations under a concurrent Localize call.
//
// That matters because go-i18n's Bundle is documented as "not goroutine safe
// to modify ... while Localizers are reading from it" (i18n/bundle.go), and
// every localize call reads MessageTemplate.PluralTemplates. There is no
// lazy write on the read path either:
//   - PluralTemplates is built once in NewMessageTemplate, which is only
//     called from Bundle.AddMessages and from Localizer.getMessageTemplate
//     when a DefaultMessage is supplied (this package never supplies one);
//   - the only cache touched while executing a template is
//     internal.Template.parseOnce, a sync.Once (internal/template.go).
//
// So the invariant "read-only after init" is the whole fix: the i18n layer
// has no writer to race with.
var bundle = newBundle()

func newBundle() *i18n.Bundle {
	b := i18n.NewBundle(language.English)
	b.RegisterUnmarshalFunc("yaml", yaml.Unmarshal)
	mustLoadEmbed(b, "locales/active.en.yaml")
	mustLoadEmbed(b, "locales/active.zh.yaml")
	return b
}

func mustLoadEmbed(b *i18n.Bundle, path string) {
	data, err := localeFS.ReadFile(path)
	if err != nil {
		panic(err)
	}
	if _, err := b.ParseMessageFileBytes(data, path); err != nil {
		panic(err)
	}
}

// Localizer returns a Localizer for the given HTTP request.
// Language priority: X-Locale header > clawbench-locale cookie > Accept-Language header
func Localizer(r *http.Request) *i18n.Localizer {
	xLocale := r.Header.Get("X-Locale")
	cookieLocale := ""
	if c, err := r.Cookie(model.ScopedCookieName("clawbench-locale")); err == nil {
		cookieLocale = c.Value
	}
	acceptLang := r.Header.Get("Accept-Language")
	return i18n.NewLocalizer(bundle, xLocale, cookieLocale, acceptLang)
}

// T is a shorthand for localizing a message with optional template data.
// Falls back to messageID if translation is not found.
func T(loc *i18n.Localizer, messageID string, templateData ...map[string]interface{}) string {
	cfg := &i18n.LocalizeConfig{MessageID: messageID}
	if len(templateData) > 0 {
		cfg.TemplateData = templateData[0]
	}
	msg, err := loc.Localize(cfg)
	if err != nil {
		return messageID
	}
	return msg
}

// LocalizerForLocale creates a Localizer for a given locale string (e.g., "zh", "en").
// Used in contexts without an HTTP request (e.g., push notifications).
func LocalizerForLocale(locale string) *i18n.Localizer {
	return i18n.NewLocalizer(bundle, locale)
}
