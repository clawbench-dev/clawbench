// Package texttrans translates arbitrary plain text (issue bodies, comments)
// with the shared summary model.
//
// It is the generic counterpart of internal/mailtrans: mail keeps its own
// storage and markup-aware translation, while this package only needs the text
// and caches by content hash, so the same paragraph is never paid for twice.
package texttrans

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"clawbench/internal/model"
	"clawbench/internal/summarize"
)

// Errors the HTTP layer maps to user-facing messages.
var (
	ErrUnsupportedLang = errors.New("text translation: unsupported target language")
	ErrNoModel         = errors.New("text translation: no summary model configured")
	ErrEmptyText       = errors.New("text translation: nothing to translate")
	ErrTooLong         = errors.New("text translation: text too long")
	ErrModelFailed     = errors.New("text translation: model call failed")
)

const (
	// ChunkRunes is the size of one request. Long text is translated in
	// paragraph-sized pieces instead of being cut at a character limit.
	ChunkRunes = 3000
	// MaxChunks is a safety valve, not a product limit: long documents are
	// translated in as many chunks as they need (the user should never have to
	// split anything by hand). Only absurd input hits this.
	MaxChunks = 200
)

const (
	// The deadline grows with the work: one model call per chunk, plus room for
	// the provider being slow. A fixed timeout would fail a long document
	// halfway and throw away every chunk already translated.
	minTranslateTimeout = 3 * time.Minute
	perChunkTimeout     = 45 * time.Second
	maxTranslateTimeout = 30 * time.Minute
)

// Budget returns how long a translation of `steps` model calls may take.
func Budget(steps int) time.Duration {
	if steps < 1 {
		steps = 1
	}
	d := minTranslateTimeout + time.Duration(steps)*perChunkTimeout
	if d > maxTranslateTimeout {
		return maxTranslateTimeout
	}
	return d
}

// promptVersion is mixed into the cache key: changing the prompt must not keep
// serving answers produced by the old one.
const promptVersion = "v2"

// systemPrompt is the English form of the reviewed Chinese draft.
const systemPrompt = `You are a professional technical translator. Translate the text the user provides into the target language.

Rules:
1. Output only the translation — no explanation, preface, notes, or summary.
2. Preserve the Markdown structure: keep the markers of headings, lists, tables, quotes and code fences exactly as they are; translate only the natural language inside them.
3. Keep code, commands, paths, variable names, links, email addresses, version numbers and issue/PR numbers unchanged.
4. Translate personal names, project names and company names using the conventional rendering in the target language; keep the original when there is no conventional one.
5. If the text is already in the target language, return it unchanged. **This only applies when the text really IS in that language** — never answer with the source text just because it is a citation, a name list, a formula, or looks hard. A sentence in English is NOT "already Chinese": translate its wording (a bibliography entry keeps the author names and becomes Chinese around them).
6. Leave garbled or unrecognizable content as it is.`

// langNames maps the language codes the API accepts to the English names used
// in the prompt. Mail translation shares this list.
var langNames = map[string]string{
	"zh": "Simplified Chinese",
	"en": "English",
	"ja": "Japanese",
	"ko": "Korean",
	"de": "German",
	"fr": "French",
	"es": "Spanish",
	"ru": "Russian",
}

// LangName returns the English name of a supported target language.
func LangName(code string) (string, bool) {
	name, ok := langNames[strings.ToLower(strings.TrimSpace(code))]
	return name, ok
}

// IsSupportedLang reports whether code can be translated into.
func IsSupportedLang(code string) bool {
	_, ok := LangName(code)
	return ok
}

// SupportedLangs lists the accepted target languages, in display order.
func SupportedLangs() []string {
	return []string{"zh", "en", "ja", "ko", "de", "fr", "es", "ru"}
}

// Translation is one translated text, as cached.
type Translation struct {
	TargetLang string `json:"targetLang"`
	Text       string `json:"text"`
	Model      string `json:"model"`
	CreatedAt  int64  `json:"createdAt"`
}

// newSummarizer is swapped by tests; production always resolves the user's
// summary model.
var newSummarizer = func() summarize.Summarizer {
	return summarize.NewAISummarizer(model.ResolveHelperModelConfig(model.SummaryTaskTranslate))
}

// Translate returns text translated into targetLang.
//
// Results are cached by content hash: the same text in the same language is
// answered from the database, and an edited issue simply misses the cache.
func Translate(ctx context.Context, text, targetLang string, refresh bool) (Translation, error) {
	lang := strings.ToLower(strings.TrimSpace(targetLang))
	langName, ok := LangName(lang)
	if !ok {
		return Translation{}, ErrUnsupportedLang
	}
	src := strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if src == "" {
		return Translation{}, ErrEmptyText
	}

	hash := contentHash(src)
	if !refresh {
		cached, found, err := getCached(hash, lang)
		if err != nil {
			return Translation{}, err
		}
		if found {
			return cached, nil
		}
	}

	summarizer := newSummarizer()
	if summarizer == nil {
		return Translation{}, ErrNoModel
	}
	modelID := model.HelperModelModelFor(model.SummaryTaskTranslate)

	chunks := SplitChunks(src)
	if len(chunks) > MaxChunks {
		return Translation{}, ErrTooLong
	}

	callCtx, cancel := context.WithTimeout(ctx, Budget(len(chunks)))
	defer cancel()

	parts := make([]string, 0, len(chunks))
	for i, chunk := range chunks {
		question := "Translate the text above into " + langName + "."
		if len(chunks) > 1 {
			question = fmt.Sprintf("Translate part %d of %d of the text above into %s.", i+1, len(chunks), langName)
		}
		want := utf8.RuneCountInString(chunk) * 2
		if want < 1024 {
			want = 1024
		}
		maxTokens := summarize.OutputBudgetForModel(modelID, want)

		out, err := summarize.AskAboutContextLossless(callCtx, summarizer, systemPrompt, chunk, question, maxTokens)
		if err != nil {
			if errors.Is(err, summarize.ErrOutputTruncated) {
				return Translation{}, ErrTooLong
			}
			return Translation{}, fmt.Errorf("%w: %w", ErrModelFailed, err)
		}
		if strings.TrimSpace(out) == "" {
			return Translation{}, fmt.Errorf("%w: empty answer", ErrModelFailed)
		}
		parts = append(parts, strings.TrimSpace(out))
	}

	result := Translation{
		TargetLang: lang,
		Text:       strings.Join(parts, "\n\n"),
		Model:      modelID,
		CreatedAt:  time.Now().Unix(),
	}
	// A cache write failure must not lose the translation the user is waiting
	// for; the next request simply translates again.
	if err := saveCached(hash, result); err != nil {
		slog.Warn("text translation: cache write failed", "lang", lang, "err", err)
	}
	return result, nil
}

// CachedTranslation returns the stored translation for text into targetLang
// without calling the model.
//
// ok is false when there is no cached answer yet; that is the ordinary "not
// translated" state, not an error. Callers use it to fill a reading view from
// the cache in one pass instead of asking paragraph by paragraph.
func CachedTranslation(text, targetLang string) (string, bool, error) {
	lang := strings.ToLower(strings.TrimSpace(targetLang))
	if _, ok := LangName(lang); !ok {
		return "", false, ErrUnsupportedLang
	}
	src := strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if src == "" {
		return "", false, ErrEmptyText
	}
	cached, found, err := getCached(contentHash(src), lang)
	if err != nil || !found {
		return "", false, err
	}
	return cached.Text, true, nil
}

// SplitChunks cuts text into chunks the model can answer in one pass.
//
// It prefers paragraph boundaries, so a chunk never ends mid-sentence unless a
// single paragraph is longer than ChunkRunes. Nothing is dropped: the
// concatenation of all chunks is the original text.
func SplitChunks(text string) []string {
	runes := []rune(text)
	chunks := make([]string, 0, len(runes)/ChunkRunes+1)
	for len(runes) > ChunkRunes {
		cut := ChunkRunes
		for i := cut - 1; i >= 0; i-- {
			if runes[i] == '\n' {
				cut = i
				break
			}
		}
		// No paragraph break in the window: cut at the limit (a single very
		// long paragraph), never at zero.
		if cut == 0 {
			cut = ChunkRunes
		}
		if s := strings.TrimSpace(string(runes[:cut])); s != "" {
			chunks = append(chunks, s)
		}
		runes = runes[cut:]
		// The break itself belongs to no chunk; skip the whitespace run it
		// left behind so the next chunk does not start with a blank line.
		for len(runes) > 0 && (runes[0] == '\n' || runes[0] == '\r' || runes[0] == ' ' || runes[0] == '\t') {
			runes = runes[1:]
		}
	}
	if s := strings.TrimSpace(string(runes)); s != "" {
		chunks = append(chunks, s)
	}
	return chunks
}

// contentHash keys the cache by the source text and the prompt version.
func contentHash(text string) string {
	sum := sha256.Sum256([]byte(promptVersion + "\x00" + text))
	return hex.EncodeToString(sum[:])
}
