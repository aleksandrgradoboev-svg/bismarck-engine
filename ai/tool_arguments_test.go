package ai

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// TestValidateToolArgumentsMatchesPi compares ValidateToolArguments with real
// pi's for the same JSON schema and arguments: the coerced arguments, or the
// whole error message. testdata/tool-arguments/capture.mts writes the cases.
// BISMARCK_TOOL_ARGUMENTS names another capture to run, for a larger one.
func TestValidateToolArgumentsMatchesPi(t *testing.T) {
	file := "testdata/tool-arguments/tool-arguments-bd6ea5c9.json"
	if other := os.Getenv("BISMARCK_TOOL_ARGUMENTS"); other != "" {
		file = other
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var capture struct {
		Cases []struct {
			Parameters string  `json:"parameters"`
			Arguments  string  `json:"arguments"`
			Result     *string `json:"result"`
			Error      *string `json:"error"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &capture); err != nil {
		t.Fatal(err)
	}
	if len(capture.Cases) == 0 {
		t.Fatal("capture has no cases")
	}
	// The documented differences: a pattern JavaScript cannot compile is not
	// enforced, where pi fails the call, and a Go string cannot hold half a
	// surrogate pair.
	different := func(parameters, arguments string) bool {
		return strings.Contains(parameters, `"pattern":"["`) || strings.Contains(arguments, `\ud800A`)
	}
	failed := 0
	for i, c := range capture.Cases {
		if different(c.Parameters, c.Arguments) {
			continue
		}
		fail := func(format string, args ...any) {
			failed++
			if failed <= 25 {
				t.Errorf("case %d: %s\nwith %s\n"+format, append([]any{i, c.Parameters, c.Arguments}, args...)...)
			}
		}
		var params Schema
		if err := json.Unmarshal([]byte(c.Parameters), &params); err != nil {
			fail("parameters: %v", err)
			continue
		}
		var call ToolCall
		if err := json.Unmarshal([]byte(`{"id":"call_1","name":"test_tool","arguments":`+c.Arguments+`}`), &call); err != nil {
			fail("arguments: %v", err)
			continue
		}
		got, err := ValidateToolArguments(Tool{Name: "test_tool", Parameters: &params}, call)
		if c.Error != nil {
			if err == nil {
				gotJSON, _ := json.Marshal(got)
				fail("Go returned %s\npi threw %s", gotJSON, *c.Error)
			} else if err.Error() != *c.Error {
				fail("Go threw %s\npi threw %s", err, *c.Error)
			}
			continue
		}
		if err != nil {
			fail("Go threw %v\npi returned %s", err, *c.Result)
			continue
		}
		var want map[string]any
		if err := json.Unmarshal([]byte(*c.Result), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			gotJSON, _ := json.Marshal(got)
			fail("Go returned %s\npi returned %s", gotJSON, *c.Result)
		}
	}
	if failed > 0 {
		t.Errorf("%d of %d cases differ", failed, len(capture.Cases))
	}
}
