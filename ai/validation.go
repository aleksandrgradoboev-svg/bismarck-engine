package ai

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// ValidateToolArguments validates (and coerces) tool-call arguments against the
// tool's schema, returning the validated arguments or an error formatted like
// pi's validateToolArguments.
func ValidateToolArguments(tool Tool, toolCall ToolCall) (map[string]any, error) {
	// Malformed arguments text fails before anything reads the arguments
	// (pi 87f9a364).
	if toolCall.ArgumentsError != "" {
		return nil, fmt.Errorf("Invalid arguments for tool %q: %s", toolCall.Name, toolCall.ArgumentsError)
	}
	if tool.Parameters == nil {
		return toolCall.Arguments, nil
	}
	validator, err := tool.Parameters.validator()
	if err != nil {
		return nil, err
	}
	// The arguments in the order the model wrote them, which is the order pi's
	// errors come in. They are read into values of the validator's own, so a
	// tool that modifies its arguments never modifies the tool call.
	var arguments any = toolCall.OrderedArguments()
	if toolCall.Arguments == nil {
		arguments = OrderedObject{}
	}
	parsed, failures, err := validator.Parse(schemaValue(arguments))
	if err != nil {
		return nil, err
	}
	if len(failures) > 0 {
		var lines []string
		for _, e := range validationErrors(failures) {
			lines = append(lines, "  - "+e.Path+": "+e.Message)
		}
		return nil, fmt.Errorf("Validation failed for tool %q:\n%s\n\nReceived arguments:\n%s",
			toolCall.Name, strings.Join(lines, "\n"), indentedJSON(toolCall.OrderedArguments()))
	}
	args, ok := goValue(parsed).(map[string]any)
	if !ok {
		// Only parameters that ask for something else than an object end here;
		// the engine's tools take an object.
		args, _ = deepCopy(toolCall.Arguments).(map[string]any)
	}
	return args, nil
}

// indentedJSON is JSON.stringify(value, null, 2).
func indentedJSON(value any) string {
	text, _ := jstext.Stringify(value)
	var out bytes.Buffer
	_ = json.Indent(&out, []byte(text), "", "  ")
	return out.String()
}

// ValidateToolCall finds a tool by name and validates the call's arguments.
func ValidateToolCall(tools []Tool, toolCall ToolCall) (map[string]any, error) {
	for _, t := range tools {
		if t.Name == toolCall.Name {
			return ValidateToolArguments(t, toolCall)
		}
	}
	return nil, fmt.Errorf("Tool %q not found", toolCall.Name)
}
