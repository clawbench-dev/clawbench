package agentcore

import (
	"bytes"
	"encoding/json"
	"strings"
)

// partialToolInputJSON extracts the fields a still-streaming argument blob has
// already completed, and returns them as a valid JSON object.
//
// Why this exists: tool-call arguments arrive as fragments and, until the whole
// model round finishes, nothing announced the arguments of ANY call. A round
// that asked for 300+ calls (measured on a real turn: 8 minutes of generation)
// therefore sat in the UI as 300+ blank cards with spinners — the start event
// carries no input by design (translate.go), and the completion event only
// fires after the round is over.
//
// The scanner is deliberately tolerant: it walks only the top level of the
// object, decodes a string value as far as it got even when its closing quote
// has not arrived (a long command is usually the biggest field and would
// otherwise stay invisible until the very end), and stops at the first thing it
// cannot read. Nested objects/arrays are kept only when they are complete.
//
// It returns "" when nothing is readable yet — the caller then emits no frame
// at all, so a card is never filled with junk.
func partialToolInputJSON(raw string) string {
	obj := partialArgsObject(raw)
	if len(obj) == 0 {
		return ""
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	// Keep `&&`, `>` and quotes verbatim: a shell command is the field users
	// read on the card, and HTML-escaping it would show \u0026 through any
	// path that prints the blob.
	enc.SetEscapeHTML(false)
	if err := enc.Encode(obj); err != nil {
		return ""
	}
	return strings.TrimSpace(buf.String())
}

// partialArgsObject is partialToolInputJSON's scanner. See its doc for the
// contract; this half is the mechanics.
func partialArgsObject(raw string) map[string]any {
	out := map[string]any{}
	i := skipJSONSpace(raw, 0)
	if i >= len(raw) || raw[i] != '{' {
		return out
	}
	i++
	for {
		i = skipJSONSpace(raw, i)
		if i >= len(raw) || raw[i] == '}' {
			return out
		}
		if raw[i] != '"' {
			return out
		}
		key, next, complete := scanJSONString(raw, i)
		if !complete {
			return out
		}
		i = skipJSONSpace(raw, next)
		if i >= len(raw) || raw[i] != ':' {
			return out
		}
		i = skipJSONSpace(raw, i+1)
		if i >= len(raw) {
			return out
		}
		value, next, complete := scanJSONValue(raw, i)
		if value != nil {
			out[key] = value
		}
		if !complete {
			return out
		}
		i = skipJSONSpace(raw, next)
		if i >= len(raw) || raw[i] != ',' {
			return out
		}
		i++
	}
}

// skipJSONSpace advances i past ASCII whitespace.
func skipJSONSpace(s string, i int) int {
	for i < len(s) {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

// scanJSONString reads a JSON string literal starting at s[i] == '"'.
//
// It returns the decoded text and the index just past the closing quote. When
// the literal is not finished (the fragment ended mid-string) it still returns
// what could be unescaped, with complete=false and next at end-of-input — that
// is what lets a partially streamed `command` show up on the card.
func scanJSONString(s string, i int) (string, int, bool) {
	end := -1
	for j := i + 1; j < len(s); j++ {
		if s[j] == '\\' {
			j++
			continue
		}
		if s[j] == '"' {
			end = j
			break
		}
	}
	if end >= 0 {
		var v string
		if err := json.Unmarshal([]byte(s[i:end+1]), &v); err != nil {
			return "", len(s), false
		}
		return v, end + 1, true
	}
	// Unterminated: close the quote ourselves. A trailing backslash is dropped
	// only when the run of backslashes is ODD — dropping one unconditionally
	// would turn a complete `\\` (a literal backslash, e.g. a Windows path
	// ending in `\`) into an orphan escape and lose the whole field for that
	// frame.
	body := s[i:]
	backslashes := 0
	for j := len(body) - 1; j >= 0 && body[j] == '\\'; j-- {
		backslashes++
	}
	if backslashes%2 == 1 {
		body = body[:len(body)-1]
	}
	var v string
	if err := json.Unmarshal([]byte(body+`"`), &v); err != nil {
		return "", len(s), false
	}
	return v, len(s), false
}

// scanJSONValue reads one value at s[i]. A string is decoded as far as it got
// (complete=false on a fragment that ends inside it). Nested objects/arrays are
// kept only when their closing bracket arrived.
func scanJSONValue(s string, i int) (any, int, bool) {
	switch s[i] {
	case '"':
		v, next, complete := scanJSONString(s, i)
		if v == "" && !complete {
			return nil, next, false
		}
		return v, next, complete
	case '{', '[':
		end := matchingBracket(s, i)
		if end < 0 {
			return nil, len(s), false
		}
		v, err := decodeJSONNumber(s[i : end+1])
		if err != nil {
			return nil, end + 1, false
		}
		return v, end + 1, true
	default:
		j := i
		for j < len(s) && s[j] != ',' && s[j] != '}' && s[j] != ']' {
			j++
		}
		token := strings.TrimSpace(s[i:j])
		if token == "" {
			return nil, j, false
		}
		v, err := decodeJSONNumber(token)
		if err != nil {
			return nil, j, false
		}
		return v, j, true
	}
}

// decodeJSONNumber decodes a value keeping numbers as json.Number, so a large
// integer (an id, a timeout in ms) is re-encoded verbatim instead of becoming
// a float64 in scientific notation.
func decodeJSONNumber(raw string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// matchingBracket finds the index of the bracket that closes s[i] ('{' or
// '['), skipping string literals, or -1 when the fragment ends first.
func matchingBracket(s string, i int) int {
	depth := 0
	for j := i; j < len(s); j++ {
		switch s[j] {
		case '"':
			_, next, complete := scanJSONString(s, j)
			if !complete {
				return -1
			}
			j = next - 1
		case '{', '[':
			depth++
		case '}', ']':
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return -1
}
