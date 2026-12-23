package mcp

import (
	"bytes"
	"encoding/json"
	"regexp"
)

// declarableName matches the property names every provider accepts: Anthropic
// rejects a whole request with a tool schema that has another.
var declarableName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

// IsInputSchemaDeclarable reports whether every property name in a tool's
// input schema, at any depth, is one LLM tool APIs accept (pi
// isMcpInputSchemaDeclarable). A tool with another name ($vectorSearch,
// StartTime<) cannot be declared to the model, only called by programs such as
// code mode scripts. Text that is not JSON names no properties.
func IsInputSchemaDeclarable(schema json.RawMessage) bool {
	var value any
	dec := json.NewDecoder(bytes.NewReader(schema))
	dec.UseNumber() // A number past float64 is valid JSON, not a reason to skip the check.
	if dec.Decode(&value) != nil {
		return true
	}
	return isDeclarable(value)
}

func isDeclarable(schema any) bool {
	switch s := schema.(type) {
	case []any:
		for _, item := range s {
			if !isDeclarable(item) {
				return false
			}
		}
	case map[string]any:
		for key, value := range s {
			switch key {
			case "const", "enum", "default", "examples": // Data, not schemas.
				continue
			case "properties":
				if properties, ok := value.(map[string]any); ok {
					for name, property := range properties {
						if !declarableName.MatchString(name) || !isDeclarable(property) {
							return false
						}
					}
					continue
				}
			}
			if !isDeclarable(value) {
				return false
			}
		}
	}
	return true
}
