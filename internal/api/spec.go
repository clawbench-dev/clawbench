// Package api embeds the ClawBench OpenAPI specification and renders the
// endpoint subset needed by each built-in slash command.
//
// The specification is the single source of truth for the AI-facing HTTP
// contract: the prompt fragments injected by the chat handler are derived from
// it here, so an endpoint rename or a new required field cannot silently drift
// away from what the AI is told. internal/handler's drift-guard test asserts
// that every path in the spec is covered by a registered route and vice versa.
package api

import (
	_ "embed"
	"fmt"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// specYAML is the OpenAPI document, embedded so the rendered prompt fragments
// travel with the binary and cannot be lost at runtime.
//
//go:embed openapi.yaml
var specYAML []byte

// HTTP methods in the order they are rendered within a path item.
var methodOrder = []string{"get", "post", "put", "patch", "delete"}

type spec struct {
	Paths      map[string]pathItem `yaml:"paths"`
	Components components          `yaml:"components"`
}

type components struct {
	Parameters map[string]*parameter `yaml:"parameters"`
}

// pathItem lists the operations supported by one path. Only the methods the
// spec actually uses are declared; unknown keys are ignored by the decoder.
type pathItem struct {
	Get    *operation `yaml:"get"`
	Post   *operation `yaml:"post"`
	Put    *operation `yaml:"put"`
	Patch  *operation `yaml:"patch"`
	Delete *operation `yaml:"delete"`
}

func (p pathItem) method(name string) *operation {
	switch name {
	case "get":
		return p.Get
	case "post":
		return p.Post
	case "put":
		return p.Put
	case "patch":
		return p.Patch
	case "delete":
		return p.Delete
	}
	return nil
}

type operation struct {
	OperationID string       `yaml:"operationId"`
	Tags        []string     `yaml:"tags"`
	Summary     string       `yaml:"summary"`
	Description string       `yaml:"description"`
	Parameters  []parameter  `yaml:"parameters"`
	RequestBody *requestBody `yaml:"requestBody"`
	// Security is a pointer so an explicit `security: []` (public endpoint) is
	// distinguishable from an absent key (inherits the global requirement).
	Security *[]map[string][]string `yaml:"security"`
	// PromptNote is an `x-` extension: the note to render when this operation
	// is quoted in a built-in slash command's prompt fragment, INSTEAD of the
	// full `description`.
	//
	// It exists because the two audiences want different things from the same
	// endpoint. `description` documents the RESPONSE contract for whoever
	// renders it (the model picker's merge rules, the ACP-confirmation
	// placeholder rule, …) — hundreds of lines the AI never acts on when it is
	// just looking up an agent id. Rendering the whole thing into every command
	// that happens to touch the endpoint is what pushed three command budgets
	// over their limits. Splitting the text is not an option (one shared block
	// for GET and PATCH); overriding it per prompt is.
	//
	// Absent → the full description is rendered, which is right for endpoints
	// whose description IS the contract the AI must follow.
	PromptNote string `yaml:"x-prompt-note"`
}

type parameter struct {
	Ref         string  `yaml:"$ref"`
	Name        string  `yaml:"name"`
	In          string  `yaml:"in"`
	Required    bool    `yaml:"required"`
	Description string  `yaml:"description"`
	Schema      *schema `yaml:"schema"`
}

type requestBody struct {
	Required bool                 `yaml:"required"`
	Content  map[string]mediaType `yaml:"content"`
}

type mediaType struct {
	Schema *schema `yaml:"schema"`
}

type schema struct {
	Type        string   `yaml:"type"`
	Description string   `yaml:"description"`
	Required    []string `yaml:"required"`
	// Enum lists the permitted values for a scalar, rendered inline so the AI
	// does not have to guess (e.g. dims must be model|backend|agent).
	Enum []string `yaml:"enum"`
	// Items carries the element schema of an array, whose Enum is rendered the
	// same way — a repeated query parameter is an array of scalars in OpenAPI.
	Items *schema `yaml:"items"`
	// Properties keeps the document order of the YAML mapping, so rendered
	// field lists follow the order the spec author wrote rather than Go's
	// random map iteration.
	Properties yaml.Node `yaml:"properties"`
}

// enumValues returns the permitted values for a scalar schema, or for an
// array's element schema (repeated query parameters are modeled as arrays).
func (sc *schema) enumValues() []string {
	if sc == nil {
		return nil
	}
	if len(sc.Enum) > 0 {
		return sc.Enum
	}
	if sc.Items != nil {
		return sc.Items.Enum
	}
	return nil
}

// displayType is the type annotation shown next to a parameter or body field.
// A nested object often declares no scalar type, so its own properties are the
// only signal that it is an object — labeling it keeps the rendered list from
// showing a bare name with no indication of what it holds.
func (sc *schema) displayType() string {
	if sc == nil {
		return ""
	}
	if sc.Type != "" {
		return sc.Type
	}
	if sc.Properties.Kind == yaml.MappingNode {
		return "object"
	}
	return ""
}

var (
	parsedOnce sync.Once
	parsedSpec *spec
	parsedErr  error
)

// load parses the embedded spec once. The document is static, so a single
// parse is cached for the process lifetime.
func load() (*spec, error) {
	parsedOnce.Do(func() {
		var s spec
		if err := yaml.Unmarshal(specYAML, &s); err != nil {
			parsedErr = fmt.Errorf("api: parse embedded openapi.yaml: %w", err)
			return
		}
		if len(s.Paths) == 0 {
			parsedErr = fmt.Errorf("api: embedded openapi.yaml declares no paths")
			return
		}
		parsedSpec = &s
	})
	return parsedSpec, parsedErr
}

// resolve turns a `$ref` to a component parameter into its definition.
func (s *spec) resolve(p parameter) parameter {
	const prefix = "#/components/parameters/"
	if !strings.HasPrefix(p.Ref, prefix) {
		return p
	}
	if got, ok := s.Components.Parameters[strings.TrimPrefix(p.Ref, prefix)]; ok && got != nil {
		return *got
	}
	return p
}

// propertyNames returns the field names of a schema's properties in document
// order, along with the set of required names.
func (sc *schema) propertyNames() ([]string, map[string]bool) {
	required := make(map[string]bool, len(sc.Required))
	for _, r := range sc.Required {
		required[r] = true
	}
	if sc.Properties.Kind != yaml.MappingNode {
		return nil, required
	}
	names := make([]string, 0, len(sc.Properties.Content)/2)
	for i := 0; i+1 < len(sc.Properties.Content); i += 2 {
		names = append(names, sc.Properties.Content[i].Value)
	}
	return names, required
}

// propertySchema decodes one named property of a schema, or returns nil when
// the property is absent. Decoding is lazy so a nested object (or a $ref)
// degrades to an empty schema rather than failing the whole parse — the caller
// only ever needs the scalar facets (type, enum, description).
func (sc *schema) propertySchema(name string) *schema {
	if sc.Properties.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(sc.Properties.Content); i += 2 {
		if sc.Properties.Content[i].Value != name {
			continue
		}
		var child schema
		if err := sc.Properties.Content[i+1].Decode(&child); err != nil {
			return nil
		}
		return &child
	}
	return nil
}

func hasAnyTag(got []string, want map[string]bool) bool {
	for _, t := range got {
		if want[t] {
			return true
		}
	}
	return false
}

// SpecRoute is one path+method pair declared in the spec, exposed for the
// drift-guard test that compares the document against the live mux.
type SpecRoute struct {
	Path        string
	Method      string // upper-case
	OperationID string
	Public      bool // declares `security: []`
}

// SpecRoutes returns every path+method pair in the embedded spec.
func SpecRoutes() ([]SpecRoute, error) {
	s, err := load()
	if err != nil {
		return nil, err
	}
	var out []SpecRoute
	for path, item := range s.Paths {
		for _, method := range methodOrder {
			op := item.method(method)
			if op == nil {
				continue
			}
			out = append(out, SpecRoute{
				Path:        path,
				Method:      strings.ToUpper(method),
				OperationID: op.OperationID,
				Public:      op.Security != nil && len(*op.Security) == 0,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Method < out[j].Method
	})
	return out, nil
}
