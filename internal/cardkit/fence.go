package cardkit

import (
	"regexp"
	"strconv"
	"strings"
)

// FenceLanguage is the info-string word that marks a card block: a fenced
// code block whose language is this one carries the card as one JSON object.
const FenceLanguage = "cb-card"

// fenceOpening matches the line that opens a fenced code block: up to three
// spaces, optionally the marker of the list item the fence starts inside, then
// at least three backticks or tildes and the info string.
//
// The rules below are copied from deepseek-harness's action-cards fence
// scanner (packages/interaction/action-cards/src/fence.ts), deliberately rule
// for rule: the two projects read the same markdown the same way, and a fence
// one side reads and the other does not is a card that silently disappears.
var fenceOpening = regexp.MustCompile("^( {0,3})((?:[-+*]|\\d{1,9}[.)]) {1,4})?(`{3,}|~{3,})(.*)$")

// fence is one card fence found in a text block.
type fence struct {
	// Start and End are byte offsets of the whole fence: from the first byte
	// of the opening line to the end of the closing line (or of the text when
	// the fence is never closed).
	Start, End int
	// Content is the body, one line per content line, de-indented as far as
	// the opening line allows.
	Content string
}

// openFence is a fence whose closing line has not been seen yet.
type openFence struct {
	start int
	// closing matches the line that ends this fence: the same character, at
	// least as long, indented no more than three spaces past the content
	// column, and nothing but whitespace after it.
	closing *regexp.Regexp
	// outdent is how many leading spaces a content line loses.
	outdent int
	// card says whether this fence's language is FenceLanguage. Only card
	// fences keep their content; every other fence still tracks its own
	// closing line so a card fence nested inside it is not read.
	card    bool
	content []string
}

// cardFences returns the cb-card fences of text, in text order.
//
// A fence opens with at least three backticks or tildes after at most three
// spaces, optionally followed by the marker of the list item it starts. It
// closes at a line of the same character at least as long, indented at most
// three spaces past the list item's content column or, outside a list item,
// the line start; an unclosed fence runs to the end of the text. Content lines
// lose up to the opening's indentation, marker included.
//
// Fences in block quotes or indented four or more spaces are not read: those
// are someone showing code, not issuing a card. Neither is a fence nested
// inside another fence.
func cardFences(text string) []fence {
	var out []fence
	var open *openFence
	pos := 0
	for pos <= len(text) {
		line := text[pos:]
		lineEnd := len(text)
		if i := strings.IndexByte(line, '\n'); i >= 0 {
			lineEnd = pos + i
			line = text[pos:lineEnd]
		}
		// Lines are split on \r?\n in the reference implementation.
		line = strings.TrimSuffix(line, "\r")

		switch {
		case open == nil:
			open = openFenceAt(line, pos)
		case open.closing.MatchString(line):
			if open.card {
				out = append(out, fence{
					Start:   open.start,
					End:     lineEnd,
					Content: strings.Join(open.content, "\n"),
				})
			}
			open = nil
		case open.card:
			open.content = append(open.content, outdent(line, open.outdent))
		}

		if lineEnd == len(text) {
			break
		}
		pos = lineEnd + 1
	}
	// An unterminated fence runs to the end: a model that opened a card block
	// and never closed it still wrote a card.
	if open != nil && open.card {
		out = append(out, fence{
			Start:   open.start,
			End:     len(text),
			Content: strings.Join(open.content, "\n"),
		})
	}
	return out
}

// openFenceAt reports the fence the line opens, or nil when it opens none.
func openFenceAt(line string, start int) *openFence {
	loc := fenceOpening.FindStringSubmatchIndex(line)
	if loc == nil {
		return nil
	}
	indent := matched(line, loc, 1)
	item := matched(line, loc, 2)
	marker := matched(line, loc, 3)
	info := matched(line, loc, 4)
	// A backtick fence's info string may not contain a backtick: such a line
	// is prose with backticks in it (`code` … `code`), not a fence.
	if strings.HasPrefix(marker, "`") && strings.Contains(info, "`") {
		return nil
	}
	// Inside a list item the content column is indented by the list marker
	// too, so both the content lines and the closing line are measured from
	// there; outside one they are measured from the line start.
	width := len(indent) + len(item)
	closingIndent := 3
	if item != "" {
		closingIndent = width + 3
	}
	closing := regexp.MustCompile("^ {0," + strconv.Itoa(closingIndent) + "}" +
		regexp.QuoteMeta(marker[:1]) + "{" + strconv.Itoa(len(marker)) + ",}[ \t]*$")
	return &openFence{
		start:   start,
		closing: closing,
		outdent: width,
		card:    languageOf(info) == FenceLanguage,
	}
}

// matched returns submatch i of the opening-line match, empty when the group
// did not take part.
func matched(line string, loc []int, i int) string {
	if loc[2*i] < 0 {
		return ""
	}
	return line[loc[2*i]:loc[2*i+1]]
}

// languageOf is the leading run of letters, digits, `_` and `-` of an info
// string's first word, lowercased — the same reading the chat client uses to
// dispatch a fence, so `cb-card x` is a card fence and `cb-cardx` is not.
func languageOf(info string) string {
	trimmed := strings.TrimSpace(info)
	end := 0
	for end < len(trimmed) && isWordByte(trimmed[end]) {
		end++
	}
	return strings.ToLower(trimmed[:end])
}

func isWordByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	default:
		return c == '_' || c == '-'
	}
}

// outdent drops up to width leading spaces from a content line.
func outdent(line string, width int) string {
	n := 0
	for n < width && n < len(line) && line[n] == ' ' {
		n++
	}
	return line[n:]
}
