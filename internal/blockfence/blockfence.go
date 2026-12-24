// Package blockfence is the single implementation of the fenced-code-block
// scanner this project uses for its own two machine-readable enveloppes:
//
//   - `cb-card`     — a DECLARED card (see internal/cardkit): the model's way
//     to show the user something. Top-level JSON: {"card":"<tag>","data":{…}}.
//   - `cb-schedule` — an ENGINE-INTERNAL signal (group-chat routing, workflow
//     route): never shown, never drawn. Top-level JSON:
//     {"schedule":"<name>","data":{…}}.
//
// They must not share a name: "card" means something the user sees. The two
// languages only share the fence + one-JSON-object envelope, which this
// package reads.
//
// The fence reading rules are copied from deepseek-harness's action-card
// scanner (packages/interaction/action-cards/src/fence.ts), rule for rule,
// so a fence one side reads and the other does not is never a signal that
// silently disappears.
//
// The package imports nothing from this module: every layer may depend on it.
// The TypeScript mirror lives in web/src/utils/blockFence.ts.
package blockfence

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// Fence language words. Each names the top-level key of the JSON envelope too:
// cb-card carries "card", cb-schedule carries "schedule".
const (
	// CardLanguage marks a declared card block (internal/cardkit).
	CardLanguage = "cb-card"
	// ScheduleLanguage marks an engine-internal schedule signal (group-chat
	// routing, workflow route). Never rendered as a card.
	ScheduleLanguage = "cb-schedule"
)

// The engine schedule names (the value of the "schedule" key). They are a
// closed set of signals the platform's own machinery emits and reads back.
const (
	// SchedGroupMention routes the group floor: targets + (optional) text, with
	// the optional private / mode fields in data.
	SchedGroupMention = "group-mention"
	// SchedGroupEnd ends the discussion round (host mode) / the relay.
	SchedGroupEnd = "group-end"
	// SchedGoalSatisfied is the auto-cruise completion declaration.
	SchedGoalSatisfied = "goal-satisfied"
	// SchedWorkflowRoute routes a workflow node's outgoing edges.
	SchedWorkflowRoute = "workflow-route"
	// SchedClarifyDone ends the entry clarification step.
	SchedClarifyDone = "clarify-done"
)

// titleKey maps a fence language to the JSON key carrying its name.
func titleKey(language string) string {
	if language == ScheduleLanguage {
		return "schedule"
	}
	return "card"
}

// fenceOpening matches the line that opens a fenced code block: up to three
// spaces, optionally the marker of the list item the fence starts inside, then
// at least three backticks or tildes and the info string.
var fenceOpening = regexp.MustCompile("^( {0,3})((?:[-+*]|\\d{1,9}[.)]) {1,4})?(`{3,}|~{3,})(.*)$")

// fence is one matching fence found in a text block.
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
	// want says whether this fence's language is the one asked for. Only
	// wanted fences keep their content; every other fence still tracks its
	// own closing line so a wanted fence nested inside it is not read.
	want    bool
	content []string
}

// matchingFences returns the fences in text whose info-string language is
// language, in text order.
//
// A fence opens with at least three backticks or tildes after at most three
// spaces, optionally followed by the marker of the list item it starts. It
// closes at a line of the same character at least as long, indented at most
// three spaces past the list item's content column or, outside a list item,
// the line start; an unclosed fence runs to the end of the text. Content lines
// lose up to the opening's indentation, marker included.
//
// Fences in block quotes or indented four or more spaces are not read: those
// are someone showing code, not issuing a block. Neither is a fence nested
// inside another fence.
func matchingFences(text, language string) []fence {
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
			open = openFenceAt(line, pos, language)
		case open.closing.MatchString(line):
			if open.want {
				out = append(out, fence{
					Start:   open.start,
					End:     lineEnd,
					Content: strings.Join(open.content, "\n"),
				})
			}
			open = nil
		case open.want:
			open.content = append(open.content, outdent(line, open.outdent))
		}

		if lineEnd == len(text) {
			break
		}
		pos = lineEnd + 1
	}
	// An unterminated fence runs to the end: a model that opened a block and
	// never closed it still wrote one.
	if open != nil && open.want {
		out = append(out, fence{
			Start:   open.start,
			End:     len(text),
			Content: strings.Join(open.content, "\n"),
		})
	}
	return out
}

// openFenceAt reports the fence the line opens, or nil when it opens none.
func openFenceAt(line string, start int, language string) *openFence {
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
		want:    languageOf(info) == language,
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

// Block is one matching fence found in text.
type Block struct {
	// Start and End are byte offsets of the whole fence (opening line through
	// closing line, or the end of the text for an unclosed fence).
	Start, End int
	// Raw is text[Start:End].
	Raw string
	// Content is the fence body (de-indented).
	Content string
	// Language is the fence language asked for (cb-card or cb-schedule).
	Language string
	// Name is the top-level name: the "card" value for cb-card, the "schedule"
	// value for cb-schedule. It is read even when Valid is false (a lenient
	// scan salvages a truncated or malformed payload), so the engine can still
	// recognise its own signals and strip them.
	Name string
	// Data is the top-level "data" raw JSON object; nil when the field was
	// absent or the block is invalid.
	Data json.RawMessage
	// Valid reports whether the content is exactly one JSON object with only
	// the name key and "data", a non-empty string name and (when present) an
	// object data.
	Valid bool
	// Reason names why the block is invalid ("" when Valid).
	Reason string
}

// Reason codes for an unusable block.
const (
	ReasonBadAttribute = "bad_attribute"
)

// nameFallback salvages the top-level name from a payload that is not valid
// JSON (truncated stream, extra fields): the engine treats its own signals
// fail-closed, so a half-written group-end block must still be recognised and
// stripped.
var nameFallback = regexp.MustCompile(`"(?:card|schedule)"\s*:\s*"([A-Za-z0-9][A-Za-z0-9_-]*)"`)

// Scan returns every fence of text whose language is language, in text order.
func Scan(text, language string) []Block {
	if text == "" || !mayHold(text, language) {
		return nil
	}
	var out []Block
	for _, f := range matchingFences(text, language) {
		out = append(out, readBlock(f, text, language))
	}
	return out
}

// mayHold is the cheap pre-filter: a block needs a fence opener and the
// language word somewhere in the text.
func mayHold(text, language string) bool {
	if !strings.Contains(text, "```") && !strings.Contains(text, "~~~") {
		return false
	}
	return strings.Contains(strings.ToLower(text), language)
}

// readBlock reads one fence's content into a Block.
func readBlock(f fence, text, language string) Block {
	b := Block{
		Start:    f.Start,
		End:      f.End,
		Raw:      text[f.Start:f.End],
		Content:  f.Content,
		Language: language,
	}
	key := titleKey(language)
	trimmed := strings.TrimSpace(f.Content)
	if trimmed == "" || trimmed[0] != '{' {
		b.Reason = ReasonBadAttribute
		b.Name = salvageName(f.Content)
		return b
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		b.Reason = ReasonBadAttribute
		b.Name = salvageName(f.Content)
		return b
	}
	if rawName, ok := obj[key]; ok {
		var name string
		if json.Unmarshal(rawName, &name) == nil {
			b.Name = strings.TrimSpace(name)
		}
	}
	// The block has exactly two fields. An unknown one is a model writing the
	// shape of some other project's block (title, details) — its payload
	// would be dropped anyway, so say so by refusing the block.
	for k := range obj {
		if k != key && k != "data" {
			b.Reason = ReasonBadAttribute
			return b
		}
	}
	if b.Name == "" {
		b.Reason = ReasonBadAttribute
		return b
	}
	if rawData, ok := obj["data"]; ok {
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(rawData, &probe); err != nil || probe == nil {
			b.Reason = ReasonBadAttribute
			return b
		}
		b.Data = rawData
	}
	b.Valid = true
	return b
}

// salvageName extracts a block name from a payload json.Unmarshal rejected.
func salvageName(content string) string {
	m := nameFallback.FindStringSubmatch(content)
	if m == nil {
		return ""
	}
	return m[1]
}

// Replace rewrites every block of text for which hit reports true with fn's
// replacement. Blocks for which hit returns false stay verbatim.
func Replace(text, language string, hit func(Block) bool, fn func(Block) string) string {
	blocks := Scan(text, language)
	if len(blocks) == 0 {
		return text
	}
	var b strings.Builder
	cursor := 0
	for _, blk := range blocks {
		if !hit(blk) {
			continue
		}
		if blk.Start > cursor {
			b.WriteString(text[cursor:blk.Start])
		}
		b.WriteString(fn(blk))
		cursor = blk.End
	}
	b.WriteString(text[cursor:])
	return b.String()
}
