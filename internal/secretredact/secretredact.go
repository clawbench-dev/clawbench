// Package secretredact scrubs known credential values from text before it is
// returned to a model or written to logs. It keeps an in-process registry of
// registered values and replaces every occurrence (including URL-encoded and
// JSON-escaped variants) with [已隐藏:NAME].
package secretredact

import (
	"encoding/json"
	"net/url"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// MinRedactRunes is the minimum length (in characters) a value must have to be
// redacted. Shorter values are skipped to avoid mangling ordinary text that
// happens to contain them.
const MinRedactRunes = 6

// Placeholder returns the replacement text for a credential name.
func Placeholder(name string) string {
	return "[已隐藏:" + name + "]"
}

type entry struct {
	name     string
	variants []string
}

type replacement struct {
	variant     string
	placeholder string
}

// Registry holds the set of known credential values for one process. It is
// safe for concurrent use.
type Registry struct {
	mu       sync.RWMutex
	entries  map[string]entry
	flat     []replacement
	flatOnce bool
}

// NewRegistry creates an empty registry.
func NewRegistry() *Registry {
	return &Registry{entries: make(map[string]entry)}
}

// Register adds or replaces the value registered under name. Values of
// MinRedactRunes characters or fewer are ignored.
func (r *Registry) Register(name, value string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries == nil {
		r.entries = make(map[string]entry)
	}
	if value == "" || utf8.RuneCountInString(value) <= MinRedactRunes {
		delete(r.entries, name)
		r.flatOnce = false
		return
	}
	r.entries[name] = entry{name: name, variants: variantsOf(value)}
	r.flatOnce = false
}

// RegisterAll registers every name/value pair.
func (r *Registry) RegisterAll(values map[string]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries == nil {
		r.entries = make(map[string]entry)
	}
	for name, value := range values {
		if value == "" || utf8.RuneCountInString(value) <= MinRedactRunes {
			delete(r.entries, name)
			continue
		}
		r.entries[name] = entry{name: name, variants: variantsOf(value)}
	}
	r.flatOnce = false
}

// Unregister removes a credential from the registry.
func (r *Registry) Unregister(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.entries, name)
	r.flatOnce = false
}

// Clear removes all registered credentials.
func (r *Registry) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = make(map[string]entry)
	r.flat = nil
	r.flatOnce = true
}

// Len returns the number of registered credential names.
func (r *Registry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.entries)
}

// flatSnapshot returns the sorted replacement list, rebuilding it if the
// registry changed since the last build.
func (r *Registry) flatSnapshot() []replacement {
	r.mu.RLock()
	if r.flatOnce {
		flat := r.flat
		r.mu.RUnlock()
		return flat
	}
	r.mu.RUnlock()

	r.mu.Lock()
	if !r.flatOnce {
		r.rebuildLocked()
	}
	flat := r.flat
	r.mu.Unlock()
	return flat
}

// Redact replaces every known credential value in s with its placeholder.
func (r *Registry) Redact(s string) string {
	return applyRedactions(s, r.flatSnapshot())
}

// MaxVariantLen reports the byte length of the longest registered variant
// (including URL/JSON escaped forms). Callers that truncate output before
// showing it to the model can read this many extra bytes and redact first, so
// a value straddling the truncation boundary cannot leak its prefix.
func (r *Registry) MaxVariantLen() int {
	maxLen := 0
	for _, rep := range r.flatSnapshot() {
		if len(rep.variant) > maxLen {
			maxLen = len(rep.variant)
		}
	}
	return maxLen
}

func applyRedactions(s string, flat []replacement) string {
	for _, rep := range flat {
		if strings.Contains(s, rep.variant) {
			s = strings.ReplaceAll(s, rep.variant, rep.placeholder)
		}
	}
	return s
}

func (r *Registry) rebuildLocked() {
	flat := make([]replacement, 0, len(r.entries)*4)
	for _, e := range r.entries {
		ph := Placeholder(e.name)
		for _, v := range e.variants {
			flat = append(flat, replacement{variant: v, placeholder: ph})
		}
	}
	// Longest variants first so a longer secret cannot be partially eaten by a
	// shorter one that happens to be its prefix/substring.
	sort.SliceStable(flat, func(i, j int) bool {
		return len(flat[i].variant) > len(flat[j].variant)
	})
	r.flat = flat
	r.flatOnce = true
}

// variantsOf returns the raw value plus its common encoded forms. Deduplicates
// so the same string is not replaced twice.
func variantsOf(value string) []string {
	seen := map[string]bool{value: true}
	out := []string{value}
	add := func(v string) {
		if v == "" || seen[v] {
			return
		}
		seen[v] = true
		out = append(out, v)
	}
	add(url.QueryEscape(value))
	add(url.PathEscape(value))
	if escaped, err := jsonStringContent(value); err == nil {
		add(escaped)
	}
	// Lowercase percent escapes are accepted by some clients/servers.
	for _, v := range append([]string(nil), out[1:]...) {
		add(strings.ToLower(v))
	}
	return out
}

// jsonStringContent returns the inside of the JSON string literal for value.
func jsonStringContent(value string) (string, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	s := string(b)
	if len(s) < 2 {
		return s, nil
	}
	return s[1 : len(s)-1], nil
}

// defaultRegistry backs the package-level helpers. Callers that need isolated
// state (tests, multiple tenants) can use a Registry directly.
var defaultRegistry = NewRegistry()

// Register registers a value in the process-wide registry.
func Register(name, value string) { defaultRegistry.Register(name, value) }

// RegisterAll registers values in the process-wide registry.
func RegisterAll(values map[string]string) { defaultRegistry.RegisterAll(values) }

// Unregister removes a name from the process-wide registry.
func Unregister(name string) { defaultRegistry.Unregister(name) }

// Clear empties the process-wide registry.
func Clear() { defaultRegistry.Clear() }

// Redact scrubs known values from s using the process-wide registry.
func Redact(s string) string { return defaultRegistry.Redact(s) }
