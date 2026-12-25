package connector

import (
	"fmt"
	"math"
	"sort"
)

// Validate checks the input of a tool against its schema. It knows the part
// of JSON schema that the tools of this package use: type, required, enum and
// additionalProperties. The message goes back to the model, so it says what
// to change.
func Validate(schema, input map[string]any) error {
	properties, _ := schema["properties"].(map[string]any)
	if required, ok := schema["required"].([]string); ok {
		for _, key := range required {
			if _, ok := input[key]; !ok {
				return fmt.Errorf("%q is missing", key)
			}
		}
	}
	keys := make([]string, 0, len(input))
	for key := range input {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		rule, known := properties[key].(map[string]any)
		if !known {
			if schema["additionalProperties"] == false {
				return fmt.Errorf("%q is not an argument of this tool", key)
			}
			continue
		}
		if kind, _ := rule["type"].(string); !hasType(kind, input[key]) {
			return fmt.Errorf("%q must be of type %s", key, kind)
		}
		if allowed, ok := rule["enum"].([]string); ok && !contains(allowed, input[key]) {
			return fmt.Errorf("%q must be one of %v", key, allowed)
		}
	}
	return nil
}

func hasType(kind string, v any) bool {
	switch kind {
	case "string":
		_, ok := v.(string)
		return ok
	case "integer":
		n, ok := v.(float64)
		return ok && n == math.Trunc(n)
	case "object":
		_, ok := v.(map[string]any)
		return ok
	default:
		return true
	}
}

func contains(allowed []string, v any) bool {
	for _, a := range allowed {
		if a == v {
			return true
		}
	}
	return false
}
