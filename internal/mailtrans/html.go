package mailtrans

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"clawbench/internal/summarize"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// ErrHTMLMismatch — the model did not return exactly one translation per
// fragment, so putting the text back into the markup would shift or drop
// content. The caller falls back to a plain-text translation of the same mail.
var ErrHTMLMismatch = errors.New("mail translation: fragment count mismatch")

const (
	// fragmentBatchRunes bounds one request: the model must echo the array, so
	// a batch stays small enough that a slip is unlikely and cheap to detect.
	fragmentBatchRunes = 1200
	// fragmentBatchCount bounds how many fragments go into one request.
	fragmentBatchCount = 40
	// maxFragmentBatches bounds the work one mail may trigger. Past this the
	// mail is a newsletter nobody reads to the end.
	maxFragmentBatches = 20
)

// fragment is one translatable text node, with the whitespace that surrounded
// it kept aside so the rebuilt markup reads the same.
type fragment struct {
	node  *html.Node
	lead  string
	text  string
	trail string
}

// translateMarkup translates the text of an HTML mail in place and returns the
// rebuilt markup plus a plain-text rendering of the translations.
//
// Only text nodes are sent to the model; tags, attributes, images and layout
// stay untouched. When the model's answer cannot be mapped back one-to-one the
// whole mail is rejected with ErrHTMLMismatch rather than risking a shifted
// translation.
func translateMarkup(ctx context.Context, s summarize.Summarizer, modelID, subject, htmlBody, langName string) (string, string, error) {
	roots, err := parseFragment(htmlBody)
	if err != nil {
		return "", "", ErrHTMLMismatch
	}
	frags := collectFragments(roots)
	if len(frags) == 0 {
		// Nothing but markup (an image-only mail): let the caller translate the
		// plain-text part instead.
		return "", "", ErrHTMLMismatch
	}
	batches := batchFragments(frags)
	if len(batches) > maxFragmentBatches {
		return "", "", ErrTooLong
	}

	translated := make([]string, 0, len(frags))
	for _, batch := range batches {
		out, err := translateFragments(ctx, s, modelID, subject, batch, langName)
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

// parseFragment parses a mail body without wrapping it in <html>/<body>: the
// body is a fragment, and the reader supplies its own document shell.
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
			cur = nil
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

// translateFragments sends one batch and returns exactly one translation per
// fragment. Any deviation from that contract is ErrHTMLMismatch.
func translateFragments(ctx context.Context, s summarize.Summarizer, modelID, subject string, batch []fragment, langName string) ([]string, error) {
	texts := make([]string, len(batch))
	runes := 0
	for i, f := range batch {
		texts[i] = f.text
		runes += utf8.RuneCountInString(f.text)
	}
	payload, err := json.Marshal(texts)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrHTMLMismatch, err)
	}

	want := runes*3 + 256
	if want < 2048 {
		want = 2048
	}
	maxTokens := summarize.OutputBudgetForModel(modelID, want)

	contextBlock := "Subject: " + subject + "\n\nFragments (JSON array):\n" + string(payload)
	question := "Translate every fragment above into " + langName +
		". Return a JSON array of the same length, in the same order."

	out, err := askLossless(ctx, s, translateSystemPrompt+"\n\n"+fragmentRule, contextBlock, question, maxTokens)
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
	if len(parsed) != len(batch) {
		return nil, fmt.Errorf("%w: got %d answers for %d fragments", ErrHTMLMismatch, len(parsed), len(batch))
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
