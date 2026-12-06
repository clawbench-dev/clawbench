// Package cardkit is the single implementation of "a tag the model writes
// becomes a card in the chat".
//
// A card is declared by data, not by code: an app manifest carries a Spec
// (tag name, attributes, fallback text, prompt fragment). This package turns
// those specs into a registry, finds the tags in assistant text, and validates
// their payloads. It deliberately knows nothing about HTTP, storage or Vue, so
// every layer can depend on it without an import cycle.
//
// # Failure is visible, never silent
//
// A tag that cannot be validated is NOT stripped and does NOT become a card.
// The caller keeps the raw span in the text so the content survives; the
// alternative (dropping it) has already cost this project a question that
// disappeared from a conversation.
package cardkit

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// AttrType is the value type of one declared attribute.
type AttrType string

const (
	// AttrString is any non-empty string.
	AttrString AttrType = "string"
	// AttrNumber is a positive integer (ids, counts).
	AttrNumber AttrType = "number"
)

// Attr declares one attribute a card tag must/may carry.
type Attr struct {
	Name     string   `json:"name"`
	Required bool     `json:"required,omitempty"`
	Type     AttrType `json:"type,omitempty"`
}

// Spec is one card type, derived from an app manifest.
type Spec struct {
	// Tag is the tag name the model writes, e.g. "scheduled-task".
	Tag string `json:"tag"`
	// App is the app id whose page renders this card.
	App string `json:"app"`
	// Title is the card's display name when the payload carries no title.
	Title string `json:"title,omitempty"`
	// Fallback is a plain-text template used when the app cannot render.
	// Attribute values are substituted for {{name}}.
	Fallback string `json:"fallback,omitempty"`
	// Attributes is the declared payload shape.
	Attributes []Attr `json:"attributes,omitempty"`
	// Entry is the module path relative to the app directory, default "card.js".
	Entry string `json:"entry,omitempty"`
	// DataSource names the server-side reader for id-only cards.
	DataSource string `json:"dataSource,omitempty"`
	// ReadPath is the hosted app's own read endpoint, with {{id}} as the
	// placeholder. The card host fetches it through the app proxy.
	ReadPath string `json:"readPath,omitempty"`
	// Kind is "hosted" or "frontend"; the card host uses it to choose between
	// the app proxy (request) and the platform invoke path.
	Kind string `json:"kind,omitempty"`
	// Icon is the card header icon name; unknown values fall back to the
	// generic card icon.
	Icon string `json:"icon,omitempty"`
	// Capabilities lists what the declaring app declared in its manifest. The
	// card bridge uses it to reject a capability the app never asked for, with
	// the same wording the backend uses; it is informational, not a second
	// source of truth (the platform still checks the manifest on every call).
	Capabilities []string `json:"capabilities,omitempty"`
	// IDField names the details field that carries the record id, default "id".
	IDField string `json:"idField,omitempty"`
	// Version changes when the module file changes, so the browser can bust its
	// module cache instead of running yesterday's code.
	Version string `json:"version,omitempty"`

	// Prompt is the instruction fragment injected into the agent prompt.
	// It is server-side only and never sent to the browser.
	Prompt string `json:"-"`
	// PromptScope says where Prompt is injected: "always", or
	// "command:<name>" for an on-demand command such as /cb-task.
	PromptScope string `json:"-"`
}

var (
	mu    sync.RWMutex
	specs = map[string]Spec{}
)

// tagPattern is deliberately narrow: a tag name ends up in prompt text, in a
// regex and in a URL query. Lowercase letters, digits and hyphens are all it
// needs.
var tagPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

var attrNamePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9-]*$`)

// Set replaces the registry with list.
//
// Duplicate tags are an error: two apps claiming the same tag would make the
// rendered card depend on scan order, which is exactly the kind of silent
// disagreement this package exists to prevent.
func Set(list []Spec) error {
	next := make(map[string]Spec, len(list))
	for _, s := range list {
		if err := Validate(s); err != nil {
			return err
		}
		if _, ok := next[s.Tag]; ok {
			return fmt.Errorf("card tag %q is declared twice", s.Tag)
		}
		next[s.Tag] = s
	}
	mu.Lock()
	specs = next
	mu.Unlock()
	return nil
}

// Validate reports whether s is usable. Exported so the app manifest can use
// the same rules as the registry instead of keeping a second copy.
func Validate(s Spec) error { return s.validate() }

// EntryFile returns the module path, defaulting to card.js.
func (s Spec) EntryFile() string {
	if s.Entry == "" {
		return "card.js"
	}
	return s.Entry
}

func validScope(scope string) bool {
	if scope == "always" {
		return true
	}
	name, ok := strings.CutPrefix(scope, "command:")
	return ok && tagPattern.MatchString(name)
}

// ResetForTest clears the registry. Production never calls it: the registry is
// assembled once at startup from the installed apps.
func ResetForTest() {
	mu.Lock()
	specs = map[string]Spec{}
	mu.Unlock()
}

// Get returns the spec for a tag.
func Get(tag string) (Spec, bool) {
	mu.RLock()
	defer mu.RUnlock()
	s, ok := specs[tag]
	return s, ok
}

// All returns every spec, sorted by tag so the list endpoint and the prompt
// are stable across runs.
func All() []Spec {
	mu.RLock()
	out := make([]Spec, 0, len(specs))
	for _, s := range specs {
		out = append(out, s)
	}
	mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Tag < out[j].Tag })
	return out
}

// PromptsFor returns the prompt fragments whose scope matches scope, one per
// line. An empty result means no installed card is active in that scope.
func PromptsFor(scope string) string {
	var lines []string
	for _, s := range All() {
		if s.Prompt != "" && s.PromptScope == scope {
			lines = append(lines, strings.TrimSpace(s.Prompt))
		}
	}
	return strings.Join(lines, "\n")
}

func (s Spec) validate() error {
	if !tagPattern.MatchString(s.Tag) {
		return fmt.Errorf("card tag %q is invalid: use lowercase letters, digits and hyphens", s.Tag)
	}
	if err := s.validateRequired(); err != nil {
		return err
	}
	seen, err := s.validateAttributes()
	if err != nil {
		return err
	}
	if s.IDField != "" && !seen[s.IDField] {
		return fmt.Errorf("card %q: idField %q must be one of its attributes", s.Tag, s.IDField)
	}
	if err := s.validateReadPath(); err != nil {
		return err
	}
	if s.Kind != "" && s.Kind != "hosted" && s.Kind != "frontend" {
		return fmt.Errorf("card %q: kind %q is invalid", s.Tag, s.Kind)
	}
	return nil
}

// validateRequired checks the fields every card must carry (or carry one of),
// in the order a spec author reads them.
func (s Spec) validateRequired() error {
	if strings.TrimSpace(s.App) == "" {
		return fmt.Errorf("card %q: app is required", s.Tag)
	}
	if strings.TrimSpace(s.Prompt) == "" {
		return fmt.Errorf("card %q: prompt is required", s.Tag)
	}
	if !validScope(s.PromptScope) {
		return fmt.Errorf("card %q: promptScope %q is invalid (use \"always\" or \"command:<name>\")", s.Tag, s.PromptScope)
	}
	if strings.TrimSpace(s.Title) == "" && strings.TrimSpace(s.Fallback) == "" {
		return fmt.Errorf("card %q: title or fallback is required so a failed render stays readable", s.Tag)
	}
	if entry := s.EntryFile(); entry != "card.js" && !strings.HasSuffix(entry, ".js") {
		return fmt.Errorf("card %q: entry %q must be a .js module", s.Tag, entry)
	}
	return nil
}

// validateAttributes checks the declared payload shape and returns the set of
// names so idField can be resolved against it.
func (s Spec) validateAttributes() (map[string]bool, error) {
	seen := make(map[string]bool, len(s.Attributes))
	for _, a := range s.Attributes {
		if !attrNamePattern.MatchString(a.Name) {
			return nil, fmt.Errorf("card %q: attribute %q is invalid", s.Tag, a.Name)
		}
		if seen[a.Name] {
			return nil, fmt.Errorf("card %q: attribute %q is declared twice", s.Tag, a.Name)
		}
		seen[a.Name] = true
		switch a.Type {
		case "", AttrString, AttrNumber:
		default:
			return nil, fmt.Errorf("card %q: attribute %q has unknown type %q", s.Tag, a.Name, a.Type)
		}
	}
	return seen, nil
}

// validateReadPath checks the read-path template independently so the main
// validation reads as one flat list of rules.
func (s Spec) validateReadPath() error {
	if s.ReadPath == "" {
		return nil
	}
	if !strings.HasPrefix(s.ReadPath, "/") || !strings.Contains(s.ReadPath, "{{id}}") {
		return fmt.Errorf("card %q: readPath must start with / and contain {{id}}", s.Tag)
	}
	return nil
}

// IDFieldName returns the attribute that carries the record id.
func (s Spec) IDFieldName() string {
	if s.IDField == "" {
		return "id"
	}
	return s.IDField
}

// Match is one card tag found in a text block.
//
// Parsed == false means the span was found but its payload is unusable. The
// caller MUST keep Raw in the visible text in that case.
type Match struct {
	Start int
	End   int
	Raw   string
	Tag   string
	Spec  Spec
	// Attrs holds the validated payload. Non-empty only when Parsed is true.
	Attrs map[string]any
	// Parsed reports whether the payload passed validation.
	Parsed bool
	// Reason is a short code describing why Parsed is false.
	Reason string
	// Text is the readable fallback for a parsed match: the spec's template
	// with attribute values substituted. Empty when Parsed is false.
	Text string
}

// Reason codes for an unusable tag.
const (
	ReasonBadAttribute = "bad_attribute"
	ReasonMissingAttr  = "missing_attribute"
)

// tagRE matches a self-closing tag with double-quoted attributes.
//
// Only self-closing tags are cards. A paired tag (<x>...</x>) would need a
// second parser and a nesting rule, and no card needs a body: the payload is
// attributes, and anything that reads like prose belongs in the reply text.
var tagRE = regexp.MustCompile(`<([a-z][a-z0-9-]*)((?:\s+[a-zA-Z][a-zA-Z0-9-]*="[^"<>]*")*)\s*/>`)

var attrRE = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9-]*)="([^"<>]*)"`)

// Extract finds every declared card tag in text.
//
// Spans inside fenced code blocks are ignored: a model explaining the tag
// format must not create a card out of its own example.
func Extract(text string) []Match {
	if text == "" || !strings.Contains(text, "<") {
		return nil
	}
	fences := fencedRanges(text)
	var out []Match
	for _, loc := range tagRE.FindAllStringSubmatchIndex(text, -1) {
		start, end := loc[0], loc[1]
		if inRanges(start, fences) {
			continue
		}
		tag := text[loc[2]:loc[3]]
		spec, ok := Get(tag)
		if !ok {
			continue
		}
		m := Match{Start: start, End: end, Raw: text[start:end], Tag: tag, Spec: spec}
		rawAttrs := ""
		if loc[4] >= 0 {
			rawAttrs = text[loc[4]:loc[5]]
		}
		attrs, reason := validateAttrs(spec, rawAttrs)
		if reason != "" {
			m.Reason = reason
			out = append(out, m)
			continue
		}
		m.Parsed = true
		m.Attrs = attrs
		m.Text = renderFallback(spec, attrs)
		out = append(out, m)
	}
	return out
}

func validateAttrs(spec Spec, raw string) (map[string]any, string) {
	given := make(map[string]string)
	for _, a := range attrRE.FindAllStringSubmatch(raw, -1) {
		given[a[1]] = a[2]
	}
	declared := make(map[string]Attr, len(spec.Attributes))
	for _, a := range spec.Attributes {
		declared[a.Name] = a
	}
	// Unknown attributes are rejected rather than ignored: a typo in the
	// model's payload (id vs taskId) would otherwise produce an empty card.
	for name := range given {
		if _, ok := declared[name]; !ok {
			return nil, ReasonBadAttribute
		}
	}
	out := make(map[string]any, len(given))
	for _, a := range spec.Attributes {
		raw, ok := given[a.Name]
		if !ok || strings.TrimSpace(raw) == "" {
			if a.Required {
				return nil, ReasonMissingAttr
			}
			continue
		}
		switch a.Type {
		case AttrNumber:
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n <= 0 {
				return nil, ReasonBadAttribute
			}
			out[a.Name] = n
		default:
			out[a.Name] = raw
		}
	}
	return out, ""
}

func renderFallback(spec Spec, attrs map[string]any) string {
	tmpl := strings.TrimSpace(spec.Fallback)
	if tmpl == "" {
		tmpl = spec.Title
	}
	if tmpl == "" {
		tmpl = spec.Tag
	}
	for k, v := range attrs {
		tmpl = strings.ReplaceAll(tmpl, "{{"+k+"}}", fmt.Sprint(v))
	}
	return strings.TrimSpace(tmpl)
}

// Segment is one piece of a split text block: either plain text or a card.
type Segment struct {
	Text  string
	Match *Match
}

// Split cuts text into ordered segments around the PARSED matches. Unparsed
// matches stay in the surrounding text: their raw markup is the only copy of
// what the model meant.
func Split(text string, matches []Match) []Segment {
	if len(matches) == 0 {
		return []Segment{{Text: text}}
	}
	var out []Segment
	cursor := 0
	for i := range matches {
		m := &matches[i]
		if !m.Parsed {
			continue
		}
		if m.Start > cursor {
			out = append(out, Segment{Text: text[cursor:m.Start]})
		}
		out = append(out, Segment{Match: m})
		cursor = m.End
	}
	if cursor < len(text) {
		out = append(out, Segment{Text: text[cursor:]})
	}
	return out
}

// Strip removes every PARSED span, leaving unparsed markup untouched.
func Strip(text string, matches []Match) string {
	segs := Split(text, matches)
	var b strings.Builder
	for _, s := range segs {
		if s.Match == nil {
			b.WriteString(s.Text)
		}
	}
	return b.String()
}

// fencedRanges returns [start,end) spans of fenced code blocks.
func fencedRanges(text string) [][2]int {
	var out [][2]int
	offset := 0
	open := -1
	for _, line := range strings.SplitAfter(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			if open < 0 {
				open = offset
			} else {
				out = append(out, [2]int{open, offset + len(line)})
				open = -1
			}
		}
		offset += len(line)
	}
	// An unterminated fence runs to the end: a model that opened a code block
	// and never closed it is still showing code, not issuing a card.
	if open >= 0 {
		out = append(out, [2]int{open, len(text)})
	}
	return out
}

func inRanges(pos int, ranges [][2]int) bool {
	for _, r := range ranges {
		if pos >= r[0] && pos < r[1] {
			return true
		}
	}
	return false
}
