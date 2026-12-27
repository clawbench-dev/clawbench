package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

// The tests below pin the behavior that stops a misspelled argument key from
// reaching a tool: json.Unmarshal ignores keys the struct does not know, so a
// write call with "fileContent" instead of "content" used to overwrite a file
// with zero bytes and report success.

func TestValidateArgs_AcceptsDeclaredArguments(t *testing.T) {
	if got := ValidateArgs(WriteTool{}.Spec(), json.RawMessage(`{"path":"a.go","content":"x"}`)); len(got) != 0 {
		t.Fatalf("valid arguments must pass, got %v", got)
	}
	// Optional arguments may be left out or sent as null.
	if got := ValidateArgs(ReadTool{}.Spec(), json.RawMessage(`{"path":"a.go","limit":null}`)); len(got) != 0 {
		t.Fatalf("an optional null argument must pass, got %v", got)
	}
	// A no-argument tool accepts {} and an empty payload.
	if got := ValidateArgs(SkillListTool{}.Spec(), json.RawMessage(`{}`)); len(got) != 0 {
		t.Fatalf("an empty object must pass for a tool with no properties, got %v", got)
	}
	if got := ValidateArgs(SkillListTool{}.Spec(), nil); len(got) != 0 {
		t.Fatalf("an empty payload must pass for a tool with no properties, got %v", got)
	}
}

func TestValidateArgs_RefusesUnknownArgument(t *testing.T) {
	got := ValidateArgs(WriteTool{}.Spec(), json.RawMessage(`{"path":"a.go","fileContent":"x"}`))
	joined := strings.Join(got, "; ")
	if !strings.Contains(joined, "fileContent: unknown argument") {
		t.Fatalf("the misspelled key must be named, got %q", joined)
	}
	if !strings.Contains(joined, "content: required argument is missing") {
		t.Fatalf("the missing required key must be reported too, got %q", joined)
	}
}

func TestValidateArgs_RefusesMissingRequiredArgument(t *testing.T) {
	got := ValidateArgs(EditTool{}.Spec(), json.RawMessage(`{"path":"a.go","old_string":"x"}`))
	if len(got) != 1 || !strings.Contains(got[0], "new_string: required argument is missing") {
		t.Fatalf("expected one missing-argument violation, got %v", got)
	}
}

func TestValidateArgs_RefusesWrongType(t *testing.T) {
	// A string where an integer is declared: decoding would fail anyway, but
	// with a message the model cannot act on.
	got := ValidateArgs(ReadTool{}.Spec(), json.RawMessage(`{"path":"a.go","limit":"10"}`))
	if len(got) != 1 || !strings.Contains(got[0], "arguments.limit: expected an integer, got a string") {
		t.Fatalf("expected an integer-type violation, got %v", got)
	}
	// A fractional number is not an integer.
	got = ValidateArgs(ReadTool{}.Spec(), json.RawMessage(`{"path":"a.go","limit":1.5}`))
	if len(got) != 1 || !strings.Contains(got[0], "expected an integer") {
		t.Fatalf("expected a fractional number to be refused, got %v", got)
	}
	// A whole-valued float is an integer.
	if got := ValidateArgs(ReadTool{}.Spec(), json.RawMessage(`{"path":"a.go","limit":10.0}`)); len(got) != 0 {
		t.Fatalf("10.0 is an integer value, got %v", got)
	}
}

func TestValidateArgs_RefusesWrongArrayItems(t *testing.T) {
	spec := Spec{Name: "x", Parameters: map[string]any{
		schemaType: schemaObject,
		schemaProperties: map[string]any{
			"secrets": map[string]any{
				schemaType:  schemaArray,
				schemaItems: map[string]any{schemaType: schemaString},
			},
		},
	}}
	got := ValidateArgs(spec, json.RawMessage(`{"secrets":["OK",3]}`))
	if len(got) != 1 || !strings.Contains(got[0], "arguments.secrets[1]: expected a string, got a number") {
		t.Fatalf("expected the offending array item to be named, got %v", got)
	}
	if got := ValidateArgs(spec, json.RawMessage(`{"secrets":"OK"}`)); len(got) != 1 || !strings.Contains(got[0], "expected an array") {
		t.Fatalf("expected an array-type violation, got %v", got)
	}
}

func TestValidateArgs_ChecksEnumAndOpenObjectValues(t *testing.T) {
	spec := Spec{Name: "x", Parameters: map[string]any{
		schemaType: schemaObject,
		schemaProperties: map[string]any{
			"mode": map[string]any{schemaType: schemaString, schemaEnum: []any{"a", "b"}},
			"headers": map[string]any{
				schemaType:       schemaObject,
				schemaAdditional: map[string]any{schemaType: schemaString},
			},
		},
	}}
	if got := ValidateArgs(spec, json.RawMessage(`{"mode":"c"}`)); len(got) != 1 || !strings.Contains(got[0], "must be one of") {
		t.Fatalf("expected an enum violation, got %v", got)
	}
	if got := ValidateArgs(spec, json.RawMessage(`{"mode":"a","headers":{"A":"1","B":2}}`)); len(got) != 1 || !strings.Contains(got[0], "arguments.headers.B: expected a string") {
		t.Fatalf("expected the header value type to be checked, got %v", got)
	}
}

func TestValidateArgs_RefusesNonObjectAndMalformedJSON(t *testing.T) {
	got := ValidateArgs(WriteTool{}.Spec(), json.RawMessage(`["a"]`))
	if len(got) != 1 || !strings.Contains(got[0], "expected a JSON object, got an array") {
		t.Fatalf("expected a non-object violation, got %v", got)
	}
	got = ValidateArgs(WriteTool{}.Spec(), json.RawMessage(`{"path":`))
	if len(got) != 1 || !strings.Contains(got[0], "not valid JSON") {
		t.Fatalf("expected a malformed-JSON violation, got %v", got)
	}
	got = ValidateArgs(WriteTool{}.Spec(), json.RawMessage(`{"path":"a"} {"path":"b"}`))
	if len(got) != 1 || !strings.Contains(got[0], "trailing text") {
		t.Fatalf("expected trailing text to be refused, got %v", got)
	}
}

func TestValidateArgs_BareObjectSchemaAcceptsAnything(t *testing.T) {
	spec := Spec{Name: "mcp", Parameters: map[string]any{schemaType: schemaObject}}
	if got := ValidateArgs(spec, json.RawMessage(`{"anything":1}`)); len(got) != 0 {
		t.Fatalf("a schema with no properties must accept any object, got %v", got)
	}
	if got := ValidateArgs(Spec{Name: "none"}, json.RawMessage(`{"anything":1}`)); len(got) != 0 {
		t.Fatalf("a tool with no schema must accept anything, got %v", got)
	}
}

// TestEveryBuiltinToolRejectsAnUnknownKey pins that the check is live for every
// built-in spec: each tool that declares properties refuses an argument it
// never declared, and a minimal valid call for the required names passes.
func TestEveryBuiltinToolRejectsAnUnknownKey(t *testing.T) {
	for _, tool := range All(true, true, true) {
		spec := tool.Spec()
		_, required := argsOf(t, spec)
		// Build a call with every required name present as a string and one
		// undeclared key. The unknown key must be refused regardless of
		// whether the declared names themselves were typed right.
		call := map[string]any{"__notDeclared": true}
		for name := range required {
			call[name] = "x"
		}
		raw, err := json.Marshal(call)
		if err != nil {
			t.Fatal(err)
		}
		got := ValidateArgs(spec, raw)
		found := false
		for _, v := range got {
			if strings.Contains(v, "__notDeclared: unknown argument") {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: an undeclared argument must be refused, got %v", spec.Name, got)
		}
	}
}
