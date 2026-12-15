package texttrans

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"clawbench/internal/model"
	"clawbench/internal/summarize"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// ErrHTMLMismatch — the model did not return exactly one translation per
// fragment, so putting the text back into the markup would shift or drop
// content. Callers fall back to a plain-text translation.
var ErrHTMLMismatch = errors.New("text translation: fragment count mismatch")

// FragmentRule is the "one fragment per answer" protocol. It is appended to a
// caller's own translator prompt (mail uses its email wording, this package the
// technical one) so both share the same wire contract.
const FragmentRule = `8. The user provides the text of one document as a JSON array of fragments. Translate each fragment separately and return a JSON string array of the same length: the order and number of items must match the input exactly; never merge, split, add, remove or reorder fragments. The array holds only the translations — no code fences, no commentary.`

const (
	// fragmentBatchRunes bounds one request: the model must echo the array, so
	// a batch stays small enough that a slip is unlikely and cheap to detect.
	fragmentBatchRunes = 1200
	// fragmentBatchCount bounds how many fragments go into one request.
	fragmentBatchCount = 40
	// maxFragmentBatches is a safety valve, like MaxChunks: a long document is
	// translated in as many batches as it needs.
	maxFragmentBatches = 200
)

// fragment is one translatable text node, with the whitespace that surrounded
// it kept aside so the rebuilt markup reads the same.
type fragment struct {
	node  *html.Node
	lead  string
	text  string
	trail string
}

// TranslateMarkupSegments translates the text of an HTML document in place and
// returns the rebuilt markup plus a plain-text rendering of the translations.
//
// Only text nodes are sent to the model; tags, attributes, images and layout
// stay untouched. When the model's answer cannot be mapped back one-to-one the
// whole document is rejected with ErrHTMLMismatch rather than risking a shifted
// translation.
//
// systemPrompt must be a full translator prompt: the fragment protocol is
// appended by the caller (see FragmentRule).
func TranslateMarkupSegments(ctx context.Context, s summarize.Summarizer, modelID, subject, htmlBody, langName, systemPrompt string) (string, string, error) {
	return translateSegments(ctx, s, modelID, subject, htmlBody, langName, systemPrompt, false)
}

// TranslateDocumentSegments is TranslateMarkupSegments for a COMPLETE document:
// the whole file is parsed and rebuilt, so <head> content (charset, stylesheets,
// inline styles, scripts) survives. Fragment parsing — right for an email body —
// silently drops all of it.
func TranslateDocumentSegments(ctx context.Context, s summarize.Summarizer, modelID, subject, htmlBody, langName, systemPrompt string) (string, string, error) {
	return translateSegments(ctx, s, modelID, subject, htmlBody, langName, systemPrompt, true)
}

func translateSegments(ctx context.Context, s summarize.Summarizer, modelID, subject, htmlBody, langName, systemPrompt string, document bool) (string, string, error) {
	var roots []*html.Node
	var err error
	if document {
		var doc *html.Node
		doc, err = html.Parse(strings.NewReader(htmlBody))
		if doc != nil {
			roots = []*html.Node{doc}
		}
	} else {
		roots, err = parseFragment(htmlBody)
	}
	if err != nil || len(roots) == 0 {
		return "", "", ErrHTMLMismatch
	}
	frags := collectFragments(roots)
	if len(frags) == 0 {
		return "", "", ErrHTMLMismatch
	}
	batches := batchFragments(frags)
	if len(batches) > maxFragmentBatches {
		return "", "", ErrTooLong
	}

	translated := make([]string, 0, len(frags))
	for _, batch := range batches {
		texts := make([]string, len(batch))
		for i, f := range batch {
			texts[i] = f.text
		}
		out, err := askFragments(ctx, s, modelID, subject, texts, langName, systemPrompt)
		if err != nil {
			return "", "", err
		}
		for i, frag := range batch {
			frag.node.Data = frag.lead + out[i] + frag.trail
			translated = append(translated, out[i])
		}
	}
	return renderFragment(roots), strings.Join(translated, "\n"), nil
}

// TranslateMarkup translates an HTML document into targetLang and caches the
// result by content hash. The markup is kept: only text nodes change.
func TranslateMarkup(ctx context.Context, htmlBody, targetLang string, refresh bool) (string, error) {
	lang := strings.ToLower(strings.TrimSpace(targetLang))
	langName, ok := LangName(lang)
	if !ok {
		return "", ErrUnsupportedLang
	}
	if strings.TrimSpace(htmlBody) == "" {
		return "", ErrEmptyText
	}
	hash := contentHash("markup\x00" + htmlBody)
	if !refresh {
		if cached, found, err := getCached(hash, lang); err != nil {
			return "", err
		} else if found {
			return cached.Text, nil
		}
	}
	s := newSummarizer()
	if s == nil {
		return "", ErrNoModel
	}
	modelID := model.HelperModelModelFor(model.SummaryTaskTextTranslate)
	callCtx, cancel := context.WithTimeout(ctx, Budget(utf8.RuneCountInString(htmlBody)/fragmentBatchRunes+1))
	defer cancel()

	markup, _, err := TranslateDocumentSegments(callCtx, s, modelID, "", htmlBody, langName, systemPrompt+"\n\n"+FragmentRule)
	if err != nil {
		return "", err
	}
	res := Translation{TargetLang: lang, Text: markup, Model: modelID, CreatedAt: time.Now().Unix()}
	if err := saveCached(hash, res); err != nil {
		slog.Warn("text translation: cache write failed", "lang", lang, "err", err)
	}
	return markup, nil
}

// TranslateFragments translates a list of independent strings (table cells)
// and returns them in the same order.
//
// Each fragment is cached on its own, so editing one cell of a table only pays
// for that cell on the next translation.
func TranslateFragments(ctx context.Context, fragments []string, targetLang string, refresh bool) ([]string, error) {
	lang := strings.ToLower(strings.TrimSpace(targetLang))
	langName, ok := LangName(lang)
	if !ok {
		return nil, ErrUnsupportedLang
	}
	if len(fragments) == 0 {
		return nil, ErrEmptyText
	}

	out := make([]string, len(fragments))
	var misses []int
	for i, f := range fragments {
		trimmed := strings.TrimSpace(f)
		if trimmed == "" || !hasLetter(trimmed) {
			out[i] = f
			continue
		}
		hash := contentHash(trimmed)
		if !refresh {
			if cached, found, err := getCached(hash, lang); err != nil {
				return nil, err
			} else if found {
				out[i] = cached.Text
				continue
			}
		}
		misses = append(misses, i)
	}
	if len(misses) == 0 {
		return out, nil
	}

	s := newSummarizer()
	if s == nil {
		return nil, ErrNoModel
	}
	modelID := model.HelperModelModelFor(model.SummaryTaskTextTranslate)
	callCtx, cancel := context.WithTimeout(ctx, Budget(len(misses)/fragmentBatchCount+1))
	defer cancel()

	// Batch the misses by size, translate each batch, then write the results
	// back into their original positions.
	for start := 0; start < len(misses); {
		end := nextBatchEnd(misses, fragments, start)
		if err := translateFragmentBatch(callCtx, s, modelID, langName, lang, fragments, misses[start:end], out); err != nil {
			return nil, err
		}
		start = end
	}
	return out, nil
}

// nextBatchEnd returns the exclusive end index of the batch starting at start,
// bounded by the rune budget and the fragment count.
func nextBatchEnd(misses []int, fragments []string, start int) int {
	end := start
	runes := 0
	for end < len(misses) {
		n := utf8.RuneCountInString(strings.TrimSpace(fragments[misses[end]]))
		if end > start && (runes+n > fragmentBatchRunes || end-start >= fragmentBatchCount) {
			break
		}
		runes += n
		end++
	}
	return end
}

// translateFragmentBatch translates one batch and writes the answers into out.
func translateFragmentBatch(ctx context.Context, s summarize.Summarizer, modelID, langName, lang string, fragments []string, idx []int, out []string) error {
	texts := make([]string, len(idx))
	for k, i := range idx {
		texts[k] = strings.TrimSpace(fragments[i])
	}
	translated, err := askFragments(ctx, s, modelID, "", texts, langName, systemPrompt+"\n\n"+FragmentRule)
	if err != nil {
		return err
	}
	for k, i := range idx {
		out[i] = translated[k]
		hash := contentHash(strings.TrimSpace(fragments[i]))
		if err := saveCached(hash, Translation{TargetLang: lang, Text: translated[k], Model: modelID, CreatedAt: time.Now().Unix()}); err != nil {
			slog.Warn("text translation: cache write failed", "lang", lang, "err", err)
		}
	}
	return nil
}

// parseFragment parses a document without wrapping it in <html>/<body>: the
// body is a fragment, and the caller supplies its own document shell.
func parseFragment(htmlBody string) ([]*html.Node, error) {
	ctx := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	return html.ParseFragment(strings.NewReader(htmlBody), ctx)
}

// collectFragments returns the text nodes worth translating, in document order.
//
// Whitespace-only nodes, numbers and punctuation carry no meaning on their own;
// sending them only makes the answer harder to align.
func collectFragments(roots []*html.Node) []fragment {
	var out []fragment
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && skipTextIn(n.Data) {
			return
		}
		if n.Type == html.TextNode {
			if f, ok := makeFragment(n); ok {
				out = append(out, f)
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	for _, root := range roots {
		walk(root)
	}
	return out
}

// skipTextIn lists elements whose text is not prose: styles, scripts and
// fallbacks would only add noise to the translation.
func skipTextIn(tag string) bool {
	switch tag {
	case "script", "style", "head", "title", "noscript", "template":
		return true
	}
	return false
}

// makeFragment trims a text node and keeps its surrounding whitespace, so
// "Hello <b>world</b>" keeps the space when the words are replaced.
func makeFragment(n *html.Node) (fragment, bool) {
	raw := n.Data
	core := strings.TrimSpace(raw)
	if core == "" {
		return fragment{}, false
	}
	// A node without a single letter (a bullet, a date, a separator) has
	// nothing to translate; leaving it alone is the correct translation.
	if !hasLetter(core) {
		return fragment{}, false
	}
	lead := raw[:len(raw)-len(strings.TrimLeft(raw, " \t\r\n"))]
	trail := raw[len(strings.TrimRight(raw, " \t\r\n")):]
	return fragment{node: n, lead: lead, text: core, trail: trail}, true
}

func hasLetter(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

// batchFragments groups fragments so one request stays small.
func batchFragments(frags []fragment) [][]fragment {
	var batches [][]fragment
	cur := make([]fragment, 0, len(frags))
	runes := 0
	for _, f := range frags {
		n := utf8.RuneCountInString(f.text)
		if len(cur) > 0 && (runes+n > fragmentBatchRunes || len(cur) >= fragmentBatchCount) {
			batches = append(batches, cur)
			cur = make([]fragment, 0, len(frags))
			runes = 0
		}
		cur = append(cur, f)
		runes += n
	}
	if len(cur) > 0 {
		batches = append(batches, cur)
	}
	return batches
}

// askFragments sends one batch and returns exactly one translation per string.
// Any deviation from that contract is ErrHTMLMismatch.
func askFragments(ctx context.Context, s summarize.Summarizer, modelID, subject string, texts []string, langName, systemPrompt string) ([]string, error) {
	payload, err := json.Marshal(texts)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrHTMLMismatch, err)
	}
	runes := 0
	for _, t := range texts {
		runes += utf8.RuneCountInString(t)
	}
	want := runes*3 + 256
	if want < 2048 {
		want = 2048
	}
	maxTokens := summarize.OutputBudgetForModel(modelID, want)

	contextBlock := "Subject: " + subject + "\n\nFragments (JSON array):\n" + string(payload)
	question := "Translate every fragment above into " + langName +
		". Return a JSON array of the same length, in the same order."

	out, err := summarize.AskAboutContextLossless(ctx, s, systemPrompt, contextBlock, question, maxTokens)
	if err != nil {
		if errors.Is(err, summarize.ErrOutputTruncated) {
			return nil, ErrTooLong
		}
		return nil, fmt.Errorf("%w: %w", ErrModelFailed, err)
	}
	parsed, err := parseTranslationArray(out)
	if err != nil {
		return nil, err
	}
	if len(parsed) != len(texts) {
		return nil, fmt.Errorf("%w: got %d answers for %d fragments", ErrHTMLMismatch, len(parsed), len(texts))
	}
	for _, item := range parsed {
		if strings.TrimSpace(item) == "" {
			return nil, fmt.Errorf("%w: empty fragment", ErrHTMLMismatch)
		}
	}
	return parsed, nil
}

// parseTranslationArray reads the model's JSON array, tolerating the code fence
// models like to add even when told not to.
func parseTranslationArray(out string) ([]string, error) {
	s := strings.TrimSpace(out)
	if i := strings.Index(s, "["); i >= 0 {
		if j := strings.LastIndex(s, "]"); j > i {
			s = s[i : j+1]
		}
	}
	var parsed []string
	if err := json.Unmarshal([]byte(s), &parsed); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrHTMLMismatch, err)
	}
	return parsed, nil
}

// renderFragment serializes the parsed nodes back into an HTML fragment.
func renderFragment(roots []*html.Node) string {
	var buf bytes.Buffer
	for _, root := range roots {
		_ = html.Render(&buf, root)
	}
	return buf.String()
}
