package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

// Extra schema-keyword cases for ValidateArgs: booleans, numbers,
// additionalProperties:false, a JSON-decoded required list, and the remaining
// jsonKind labels. Each keyword is only checked when the schema declares it.

func TestValidateArgs_BooleanAndNumberTypes(t *testing.T) {
	spec := Spec{Name: "x", Parameters: map[string]any{
		schemaType: schemaObject,
		schemaProperties: map[string]any{
			"flag":  map[string]any{schemaType: schemaBoolean},
			"ratio": map[string]any{schemaType: schemaNumber},
		},
	}}
	if got := ValidateArgs(spec, json.RawMessage(`{"flag":true,"ratio":0.5}`)); len(got) != 0 {
		t.Fatalf("well-typed values must pass, got %v", got)
	}
	got := ValidateArgs(spec, json.RawMessage(`{"flag":"yes"}`))
	if len(got) != 1 || !strings.Contains(got[0], "arguments.flag: expected a boolean, got a string") {
		t.Fatalf("expected a boolean violation, got %v", got)
	}
	got = ValidateArgs(spec, json.RawMessage(`{"ratio":"1"}`))
	if len(got) != 1 || !strings.Contains(got[0], "arguments.ratio: expected a number, got a string") {
		t.Fatalf("expected a number violation, got %v", got)
	}
}

func TestValidateArgs_AdditionalPropertiesFalseRefusesUnknownKey(t *testing.T) {
	spec := Spec{Name: "x", Parameters: map[string]any{
		schemaType:       schemaObject,
		schemaAdditional: false,
		schemaProperties: map[string]any{
			"path": map[string]any{schemaType: schemaString},
		},
	}}
	got := ValidateArgs(spec, json.RawMessage(`{"path":"a","bogus":1}`))
	if len(got) != 1 || !strings.Contains(got[0], "arguments.bogus: unknown argument") {
		t.Fatalf("additionalProperties:false must refuse the key, got %v", got)
	}
	// additionalProperties:true accepts it.
	spec.Parameters[schemaAdditional] = true
	if got := ValidateArgs(spec, json.RawMessage(`{"path":"a","bogus":1}`)); len(got) != 0 {
		t.Fatalf("additionalProperties:true must accept the key, got %v", got)
	}
}

func TestValidateArgs_RequiredAsJSONDecodedList(t *testing.T) {
	// Once a schema comes from JSON, "required" is a []any, not a []string.
	var params map[string]any
	raw := `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`
	if err := json.Unmarshal([]byte(raw), &params); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Name: "x", Parameters: params}
	got := ValidateArgs(spec, json.RawMessage(`{}`))
	if len(got) != 1 || !strings.Contains(got[0], "arguments.path: required argument is missing") {
		t.Fatalf("a []any required list must be honored, got %v", got)
	}
	if got := ValidateArgs(spec, json.RawMessage(`{"path":"a"}`)); len(got) != 0 {
		t.Fatalf("required satisfied, got %v", got)
	}
}

func TestValidateArgs_EmptyPropertySchemaIsNotJudged(t *testing.T) {
	// A property declared with an empty schema (e.g. anyOf/$ref passthrough)
	// has no type to judge.
	spec := Spec{Name: "x", Parameters: map[string]any{
		schemaType: schemaObject,
		schemaProperties: map[string]any{
			"any": map[string]any{},
		},
	}}
	if got := ValidateArgs(spec, json.RawMessage(`{"any":{"deep":1}}`)); len(got) != 0 {
		t.Fatalf("an empty property schema must accept anything, got %v", got)
	}
}

func TestValidateArgs_NonObjectFieldNamesItsKind(t *testing.T) {
	// A nested object schema given a wrong kind names that kind in the message.
	spec := Spec{Name: "x", Parameters: map[string]any{
		schemaType: schemaObject,
		schemaProperties: map[string]any{
			"opts": map[string]any{
				schemaType: schemaObject,
				schemaProperties: map[string]any{
					"a": map[string]any{schemaType: schemaBoolean},
				},
			},
		},
	}}
	got := ValidateArgs(spec, json.RawMessage(`{"opts":[]}`))
	if len(got) != 1 || !strings.Contains(got[0], "arguments.opts: expected an object, got an array") {
		t.Fatalf("expected an object-kind violation, got %v", got)
	}
	got = ValidateArgs(spec, json.RawMessage(`{"opts":{"a":null}}`))
	if len(got) != 0 {
		t.Fatalf("a null optional value must pass, got %v", got)
	}
}

func TestJSONKind_NamesEveryDecodedType(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{nil, "null"},
		{"s", "a string"},
		{true, "a boolean"},
		{json.Number("1"), "a number"},
		{[]any{}, "an array"},
		{map[string]any{}, "an object"},
	}
	for _, tc := range cases {
		if got := jsonKind(tc.in); got != tc.want {
			t.Errorf("jsonKind(%#v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
