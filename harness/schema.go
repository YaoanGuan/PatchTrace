package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// ValidateJSONSchema validates value against the supported JSON Schema subset:
// type, required, properties and enum. It uses only the standard library.
func ValidateJSONSchema(schema map[string]any, value json.RawMessage) error {
	if schema == nil {
		return nil
	}
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 {
		return fmt.Errorf("harness: schema value is empty")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var decoded any
	if err := dec.Decode(&decoded); err != nil {
		return fmt.Errorf("harness: schema value is not valid JSON: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return fmt.Errorf("harness: schema value has trailing JSON content")
	}
	return validateSchemaValue(schema, decoded, "$")
}

func validateSchemaValue(schema map[string]any, value any, path string) error {
	if schema == nil {
		return nil
	}
	if rawType, ok := schema["type"]; ok {
		types := schemaTypeList(rawType)
		if len(types) > 0 {
			matched := false
			for _, wanted := range types {
				if jsonValueMatchesType(value, wanted) {
					matched = true
					break
				}
			}
			if !matched {
				return fmt.Errorf("harness: schema %s: value has type %s, want %s", path, jsonValueType(value), strings.Join(types, "|"))
			}
		}
	}
	if enumRaw, ok := schema["enum"]; ok {
		allowed := schemaList(enumRaw)
		if len(allowed) > 0 {
			actual, err := canonicalJSONMarshal(value)
			if err != nil {
				return fmt.Errorf("harness: schema %s: encode value: %w", path, err)
			}
			found := false
			for _, candidate := range allowed {
				encoded, err := canonicalJSONMarshal(candidate)
				if err != nil {
					continue
				}
				if string(encoded) == string(actual) {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("harness: schema %s: value %s is not in enum", path, string(actual))
			}
		}
	}
	obj, isObject := value.(map[string]any)
	if requiredRaw, ok := schema["required"]; ok && isObject {
		for _, name := range schemaStringList(requiredRaw) {
			if _, present := obj[name]; !present {
				return fmt.Errorf("harness: schema %s: missing required property %q", path, name)
			}
		}
	}
	if propsRaw, ok := schema["properties"]; ok && isObject {
		props, _ := propsRaw.(map[string]any)
		for key, rawSub := range props {
			child, present := obj[key]
			if !present {
				continue
			}
			sub, ok := rawSub.(map[string]any)
			if !ok {
				continue
			}
			if err := validateSchemaValue(sub, child, path+"."+key); err != nil {
				return err
			}
		}
	}
	return nil
}

func schemaTypeList(raw any) []string {
	switch v := raw.(type) {
	case string:
		return []string{v}
	case []string:
		return append([]string(nil), v...)
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func schemaList(raw any) []any {
	switch v := raw.(type) {
	case []any:
		return v
	case []string:
		out := make([]any, len(v))
		for i, s := range v {
			out[i] = s
		}
		return out
	default:
		return nil
	}
}

func schemaStringList(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return append([]string(nil), v...)
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func jsonValueType(value any) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case json.Number:
		if _, err := v.Int64(); err == nil {
			return "integer"
		}
		return "number"
	case float64:
		if v == float64(int64(v)) {
			return "integer"
		}
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return fmt.Sprintf("%T", v)
	}
}

func jsonValueMatchesType(value any, wanted string) bool {
	actual := jsonValueType(value)
	switch wanted {
	case "number":
		return actual == "number" || actual == "integer"
	case "integer":
		return actual == "integer"
	case "string", "boolean", "array", "object", "null":
		return actual == wanted
	default:
		return false
	}
}

func canonicalJSONMarshal(value any) ([]byte, error) {
	switch v := value.(type) {
	case json.RawMessage:
		var decoded any
		dec := json.NewDecoder(bytes.NewReader(v))
		dec.UseNumber()
		if err := dec.Decode(&decoded); err != nil {
			return nil, err
		}
		return json.Marshal(decoded)
	default:
		return json.Marshal(v)
	}
}
