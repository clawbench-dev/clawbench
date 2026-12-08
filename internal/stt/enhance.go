package stt

import (
	"context"
	"io"
	"strings"
)

// Recognition enhancement — hotwords and dialog context.
//
// Engines differ in how they accept this, so the difference is expressed as a
// capability instead of an `if provider == "doubao"` at the call site:
//
//   - inline: the words/context are sent with the request (Doubao realtime,
//     Whisper's prompt).
//   - table:  the engine only accepts an id of a vocabulary created in its
//     console, so the shared word list cannot be pushed into it.
//
// A provider that does not implement EnhancementProvider supports neither.

// HotwordDelivery says how an engine takes hotwords.
type HotwordDelivery string

const (
	// HotwordsUnsupported means the engine has no hotword mechanism.
	HotwordsUnsupported HotwordDelivery = ""
	// HotwordsInline means the words travel with the recognition request.
	HotwordsInline HotwordDelivery = "inline"
	// HotwordsTable means the engine only accepts a pre-built vocabulary id.
	HotwordsTable HotwordDelivery = "table"
)

// EnhancementSupport describes what one engine can do with hotwords/context,
// including how much of each it accepts. The budgets are per engine on purpose:
// Doubao takes thousands of words and an 800-token context, Whisper's prompt is
// a few hundred tokens in total, and a table-based engine takes neither list.
type EnhancementSupport struct {
	Hotwords HotwordDelivery
	Context  bool
	// MaxHotwords is the number of words the engine will use. 0 = no list.
	MaxHotwords int
	// MaxContextRunes bounds the context text. 0 = no context.
	MaxContextRunes int
}

// EnhancementProvider is implemented by engines that can use hotwords and/or
// dialog context.
type EnhancementProvider interface {
	Enhancement() EnhancementSupport
}

// EnhancementOf reports what this provider supports. Providers without the
// interface support nothing, which is also the safe default.
func EnhancementOf(p STTProvider) EnhancementSupport {
	if e, ok := p.(EnhancementProvider); ok {
		return e.Enhancement()
	}
	return EnhancementSupport{}
}

// ContextualTranscriber is implemented by engines whose WHOLE-FILE path can
// use hotwords/context. The streaming path gets them through StreamOptions
// instead; this covers engines that only transcribe a finished recording
// (Whisper), where the hint travels as the request's `prompt`.
type ContextualTranscriber interface {
	TranscribeContext(ctx context.Context, r io.Reader, language string, opts StreamOptions) (string, error)
}

// ParseHotwords splits a user-entered list on commas, semicolons and newlines.
//
// Commas are the separator the settings field advertises, but a Chinese user
// types 、 and ； just as often, and pasting a list from a document brings
// newlines. Blank entries are dropped; order is kept (engines weight the first
// words more heavily).
func ParseHotwords(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	fields := strings.FieldsFunc(text, func(r rune) bool {
		switch r {
		case ',', '，', ';', '；', '\n', '\r', '\t':
			return true
		}
		return false
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if w := strings.TrimSpace(f); w != "" {
			out = append(out, w)
		}
	}
	return out
}

// Limits is the part of EnhancementSupport that shapes the text handed to the
// engine.
type Limits struct {
	MaxHotwords     int
	MaxContextRunes int
}

// Limits returns the budgets as a value the text builders can use.
func (e EnhancementSupport) Limits() Limits {
	return Limits{MaxHotwords: e.MaxHotwords, MaxContextRunes: e.MaxContextRunes}
}

// clampHotwords bounds a list handed to an engine.
func clampHotwords(words []string, limit int) []string {
	if limit <= 0 || len(words) <= limit {
		return words
	}
	return words[:limit]
}
