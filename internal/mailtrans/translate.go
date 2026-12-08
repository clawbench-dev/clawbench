// Package mailtrans translates an email body with the shared summary model.
//
// It is deliberately separate from internal/service: translating a mail does
// not touch the chat runtime, and the mail client owns its own storage.
package mailtrans

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"clawbench/internal/mail"
	"clawbench/internal/mailstore"
	"clawbench/internal/model"
	"clawbench/internal/summarize"
	"clawbench/internal/texttrans"
)

// Errors the HTTP layer maps to user-facing messages.
var (
	// ErrUnsupportedLang — the client asked for a language this build does not
	// offer. Rejecting keeps the prompt's language name well-defined.
	ErrUnsupportedLang = errors.New("mail translation: unsupported target language")
	// ErrNoModel — no summary model is configured, so there is nothing to call.
	ErrNoModel = errors.New("mail translation: no summary model configured")
	// ErrNoBody — the message has no readable text (not fetched yet, or truly
	// empty). Translating nothing would just burn a model call.
	ErrNoBody = errors.New("mail translation: message has no body")
	// ErrTooLong — the mail is too large to translate in one request, or the
	// model stopped at max_tokens. A half-translated mail is worse than an
	// honest failure, so the partial output is discarded.
	ErrTooLong = errors.New("mail translation: output truncated")
	// ErrModelFailed — the provider call failed (network, auth, empty answer).
	// The underlying error is wrapped for the server log, not for the user.
	ErrModelFailed = errors.New("mail translation: model call failed")
)

// Long bodies are translated paragraph by paragraph instead of being cut at a
// character limit: a silently shortened translation is worse than a slower one.
//
// translateTimeout bounds one translation. The handler has no deadline of its
// own, and a stalled provider must not pin the request forever.
const translateTimeout = 5 * time.Minute

// translateSystemPrompt is the English form of the reviewed Chinese draft.
const translateSystemPrompt = `You are a professional email translator. Translate the email body the user provides into the target language.

Rules:
1. Output only the translation — no explanation, preface, notes, or summary.
2. Preserve the paragraph structure: one paragraph for one paragraph, keep blank lines, do not merge or split paragraphs.
3. Keep links, email addresses, phone numbers, amounts, numbers, code, and commands exactly as they are; translate personal names and company names using the conventional rendering in the target language.
4. Output plain text. Do not use Markdown (no #, *, backticks, or tables).
5. Translate signatures, disclaimers, and quoted history as well — do not omit or summarize them.
6. If the body is already in the target language, return it unchanged.
7. Leave garbled or unrecognizable content as it is.`

// fragmentRule is the approved "one fragment per answer" protocol, used only
// when the mail is translated in place (see html.go).
const fragmentRule = `8. The user provides the text of one email as a JSON array of fragments. Translate each fragment separately and return a JSON string array of the same length: the order and number of items must match the input exactly; never merge, split, add, remove or reorder fragments. The array holds only the translations — no code fences, no commentary.`

// Hooks swapped by tests. Production always resolves the user's summary model.
var (
	newSummarizer = func() summarize.Summarizer {
		return summarize.NewAISummarizer(model.ConfigInstance.AISummary)
	}
	askLossless = summarize.AskAboutContextLossless
)

// Translate returns the body of messageID translated into targetLang.
//
// A cached translation is returned without calling the model unless refresh is
// true (the reader's explicit "retranslate"). Results are cached per
// (message, language) so reopening a mail is instant.
func Translate(ctx context.Context, messageID int64, targetLang string, refresh bool) (mailstore.MailTranslation, error) {
	lang := strings.ToLower(strings.TrimSpace(targetLang))
	langName, ok := texttrans.LangName(lang)
	if !ok {
		return mailstore.MailTranslation{}, ErrUnsupportedLang
	}

	if !refresh {
		cached, found, err := mailstore.GetMailTranslation(messageID, lang)
		if err != nil {
			return mailstore.MailTranslation{}, err
		}
		if found {
			return cached, nil
		}
	}

	body, htmlBody, err := sourceText(messageID)
	if err != nil {
		return mailstore.MailTranslation{}, err
	}

	summarizer := newSummarizer()
	if summarizer == nil {
		return mailstore.MailTranslation{}, ErrNoModel
	}
	modelID := model.ConfigInstance.AISummary.SummaryModel()

	msg, err := mailstore.GetMailMessage(messageID)
	if err != nil {
		return mailstore.MailTranslation{}, err
	}

	callCtx, cancel := context.WithTimeout(ctx, translateTimeout)
	defer cancel()

	result := mailstore.MailTranslation{
		MessageID:  messageID,
		TargetLang: lang,
		Model:      modelID,
		CreatedAt:  time.Now().Unix(),
	}

	// An HTML mail is translated in place so the reader keeps its layout,
	// images and links. If the model's answer cannot be mapped back onto the
	// fragments, fall through to the plain-text translation of the same mail.
	if htmlBody != "" {
		markup, plain, mErr := translateMarkup(callCtx, summarizer, modelID, msg.Subject, htmlBody, langName)
		if mErr == nil {
			result.Body = plain
			result.BodyHTML = markup
		} else if !errors.Is(mErr, ErrHTMLMismatch) {
			return mailstore.MailTranslation{}, mErr
		} else {
			slog.Info("mail translation: markup alignment failed, using plain text",
				"message_id", messageID, "lang", lang, "err", mErr)
		}
	}

	if result.BodyHTML == "" {
		chunks := texttrans.SplitChunks(body)
		if len(chunks) > texttrans.MaxChunks {
			return mailstore.MailTranslation{}, ErrTooLong
		}
		bodyOut, err := translateChunks(callCtx, summarizer, modelID, msg.Subject, chunks, langName)
		if err != nil {
			return mailstore.MailTranslation{}, err
		}
		result.Body = bodyOut
	}
	// A cache write failure must not lose the translation the user is waiting
	// for; the next request simply translates again.
	if err := mailstore.SaveMailTranslation(result); err != nil {
		slog.Warn("mail translation: cache write failed", "message_id", messageID, "lang", lang, "err", err)
	}
	return result, nil
}

// translateChunks translates each chunk in order and joins the results. One
// failed chunk fails the whole request: a translation with a missing middle
// section would read as if the sender never wrote it.
func translateChunks(ctx context.Context, summarizer summarize.Summarizer, modelID, subject string, chunks []string, langName string) (string, error) {
	parts := make([]string, 0, len(chunks))
	for i, chunk := range chunks {
		// A translation is usually longer than its source (CJK <-> Latin), so
		// ask for roughly twice the input length; the model's catalog limit
		// caps it.
		want := utf8.RuneCountInString(chunk) * 2
		if want < 1024 {
			want = 1024
		}
		maxTokens := summarize.OutputBudgetForModel(modelID, want)

		question := "Translate the email body above into " + langName + "."
		if len(chunks) > 1 {
			question = fmt.Sprintf("Translate part %d of %d of the email body above into %s.",
				i+1, len(chunks), langName)
		}
		contextBlock := "Subject: " + subject + "\n\nBody:\n" + chunk

		out, err := askLossless(ctx, summarizer, translateSystemPrompt, contextBlock, question, maxTokens)
		if err != nil {
			if errors.Is(err, summarize.ErrOutputTruncated) {
				return "", ErrTooLong
			}
			return "", fmt.Errorf("%w: %w", ErrModelFailed, err)
		}
		if strings.TrimSpace(out) == "" {
			return "", fmt.Errorf("%w: empty answer", ErrModelFailed)
		}
		parts = append(parts, strings.TrimSpace(out))
	}
	return strings.Join(parts, "\n\n"), nil
}

// sourceText returns the message body as plain text plus the raw HTML part.
//
// The stored text part is used verbatim: the prompt is told to preserve
// paragraph breaks, so the preview helper (which collapses blank lines) is
// only a fallback for HTML-only mail such as newsletters. The HTML part is
// returned as-is; the caller decides whether it can be translated in place.
func sourceText(messageID int64) (string, string, error) {
	text, htmlBody, fetched, err := mailstore.GetMailMessageBody(messageID)
	if err != nil {
		return "", "", err
	}
	if !fetched {
		return "", "", ErrNoBody
	}
	body := strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if body == "" {
		body = strings.TrimSpace(mail.Snippet("", htmlBody, 0))
	}
	if body == "" {
		return "", "", ErrNoBody
	}
	return body, htmlBody, nil
}
