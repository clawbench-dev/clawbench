package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
)

// ValidateArgs checks model-generated tool arguments against the parameter
// schema the tool declares to the model (Spec.Parameters), so a call that does
// not match the declaration is refused BEFORE the tool runs.
//
// Why it exists: json.Unmarshal into the tool's argument struct silently
// ignores a key the model misspelled. A write call that carried
// {"path":"a.go","fileContent":"..."} decoded with Content == "", and the tool
// then overwrote the file with zero bytes and reported success. Checking the
// same schema the model was shown turns that into an error the model can read
// and correct.
//
// Only keywords the schema actually declares are checked: type, properties,
// required, items, enum and additionalProperties. Anything else (a nested
// $ref, anyOf, …) is left alone, and a schema with no "properties" object
// accepts anything. A schema that declares properties refuses an undeclared
// key unless it says additionalProperties: true; external MCP schemas are
// skipped by the caller (they validate server-side).
//
// @param spec - the tool's declaration.
// @param raw - the model-written argument JSON text.
// @returns path-qualified violations; empty means the arguments are acceptable.
func ValidateArgs(spec Spec, raw json.RawMessage) []string {
	if len(spec.Parameters) == 0 {
		return nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		// A no-argument call may arrive as "" or "{}". Treat empty text as an
		// empty object so only the schema's required names can refuse it.
		return validateObject(spec.Parameters, map[string]any{}, "arguments")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return []string{fmt.Sprintf("arguments: not valid JSON (%v)", err)}
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return []string{"arguments: trailing text after the JSON object"}
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return []string{fmt.Sprintf("arguments: expected a JSON object, got %s", jsonKind(value))}
	}
	return validateValue(spec.Parameters, obj, "arguments")
}

// validateValue checks one value against one schema node.
func validateValue(node map[string]any, value any, path string) []string { //nolint:gocyclo // 一个 case 对应一种 JSON schema 类型，拆开会把错误文案分散
	if len(node) == 0 {
		return nil
	}
	if enum, ok := node[schemaEnum].([]any); ok && len(enum) > 0 {
		matched := false
		for _, want := range enum {
			if fmt.Sprint(want) == fmt.Sprint(value) {
				matched = true
				break
			}
		}
		if !matched {
			return []string{fmt.Sprintf("%s: must be one of %v", path, enum)}
		}
	}
	typ, _ := node[schemaType].(string)
	switch typ {
	case "":
		// No type declared (anyOf/$ref schemas, MCP passthrough): nothing to judge.
		return nil
	case schemaObject:
		obj, ok := value.(map[string]any)
		if !ok {
			return []string{fmt.Sprintf("%s: expected an object, got %s", path, jsonKind(value))}
		}
		return validateObject(node, obj, path)
	case schemaArray:
		list, ok := value.([]any)
		if !ok {
			return []string{fmt.Sprintf("%s: expected an array, got %s", path, jsonKind(value))}
		}
		items, _ := node[schemaItems].(map[string]any)
		var out []string
		for i, item := range list {
			out = append(out, validateValue(items, item, fmt.Sprintf("%s[%d]", path, i))...)
		}
		return out
	case schemaString:
		if _, ok := value.(string); !ok {
			return []string{fmt.Sprintf("%s: expected a string, got %s", path, jsonKind(value))}
		}
	case schemaBoolean:
		if _, ok := value.(bool); !ok {
			return []string{fmt.Sprintf("%s: expected a boolean, got %s", path, jsonKind(value))}
		}
	case schemaInteger:
		if !isJSONInteger(value) {
			return []string{fmt.Sprintf("%s: expected an integer, got %s", path, jsonKind(value))}
		}
	case schemaNumber:
		if _, ok := value.(json.Number); !ok {
			return []string{fmt.Sprintf("%s: expected a number, got %s", path, jsonKind(value))}
		}
	}
	return nil
}

// validateObject checks one argument object: required names present, unknown
// names refused when additionalProperties is false, declared properties checked
// recursively.
func validateObject(node map[string]any, obj map[string]any, path string) []string {
	props, _ := node[schemaProperties].(map[string]any)
	var out []string
	for _, name := range requiredNames(node) {
		if value, ok := obj[name]; !ok || value == nil {
			out = append(out, fmt.Sprintf("%s.%s: required argument is missing", path, name))
		}
	}
	keys := make([]string, 0, len(obj))
	for name := range obj {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	for _, name := range keys {
		value := obj[name]
		field, declared := props[name].(map[string]any)
		if !declared {
			switch extra := node[schemaAdditional].(type) {
			case bool:
				if !extra {
					out = append(out, fmt.Sprintf("%s.%s: unknown argument (the tool does not declare it)", path, name))
				}
			case map[string]any:
				if value != nil {
					out = append(out, validateValue(extra, value, path+"."+name)...)
				}
			default:
				// A schema that declares its properties means every name it
				// lists; an undeclared one is the model misspelling a field
				// (fileContent for content) and the decoder would silently
				// drop it. A schema with no properties at all (a bare
				// {"type":"object"}) accepts anything.
				if len(props) > 0 {
					out = append(out, fmt.Sprintf("%s.%s: unknown argument (the tool does not declare it)", path, name))
				}
			}
			continue
		}
		// A null value counts as absent for an optional argument: models fill
		// optional fields with null, and the decoder treats it as the zero
		// value anyway. Required ones were reported above.
		if value == nil {
			continue
		}
		out = append(out, validateValue(field, value, path+"."+name)...)
	}
	return out
}

// requiredNames reads the schema's "required" list, which is a []string in the
// specs this package writes and a []any once decoded from a JSON schema.
func requiredNames(node map[string]any) []string {
	switch list := node[schemaRequired].(type) {
	case []string:
		return list
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if name, ok := item.(string); ok {
				out = append(out, name)
			}
		}
		return out
	}
	return nil
}

// isJSONInteger reports whether value is a JSON number with no fractional
// part. 3 and 3.0 both count; 3.5 and the string "3" do not.
func isJSONInteger(value any) bool {
	num, ok := value.(json.Number)
	if !ok {
		return false
	}
	f, err := strconv.ParseFloat(string(num), 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return false
	}
	return f == math.Trunc(f)
}

// jsonKind names a decoded JSON value's type for an error message.
func jsonKind(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case string:
		return "a string"
	case bool:
		return "a boolean"
	case json.Number, float64:
		return "a number"
	case []any:
		return "an array"
	case map[string]any:
		return "an object"
	}
	return strings.TrimSpace(fmt.Sprintf("%T", value))
}
