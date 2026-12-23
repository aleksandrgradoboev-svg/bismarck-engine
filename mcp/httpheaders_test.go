package mcp

import (
	"encoding/json"
	"reflect"
	"testing"
)

// Ported from pi packages/mcp/test/http-headers.test.ts at bd6ea5c9.

// The examples of the 2026-07-28 Streamable HTTP spec, and the edges of the
// sentinel form.
func TestEncodeHeaderValue(t *testing.T) {
	for _, c := range [][2]string{
		{"us-west1", "us-west1"},
		{"us west 1", "us west 1"},
		{"", ""},
		{"Hello, 世界", "=?base64?SGVsbG8sIOS4lueVjA==?="},
		{" padded ", "=?base64?IHBhZGRlZCA=?="},
		{"line1\nline2", "=?base64?bGluZTEKbGluZTI=?="},
		{"\tindented", "=?base64?CWluZGVudGVk?="},
		{"=?base64?literal?=", "=?base64?PT9iYXNlNjQ/bGl0ZXJhbD89?="},
		{"=?base64?=", "=?base64?="}, // too short for the form: the regular expression needs both "?"
	} {
		if got := encodeHeaderValue(c[0]); got != c[1] {
			t.Errorf("encodeHeaderValue(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

func TestStandardRequestHeaders(t *testing.T) {
	for _, c := range []struct {
		method, params string
		want           map[string]string
	}{
		{"tools/list", `{}`, map[string]string{"Mcp-Method": "tools/list"}},
		{"tools/list", `{"name":"x"}`, map[string]string{"Mcp-Method": "tools/list"}},
		{"tools/call", `{"name":"my-tool"}`, map[string]string{"Mcp-Method": "tools/call", "Mcp-Name": "my-tool"}},
		{"prompts/get", `{"name":"greet"}`, map[string]string{"Mcp-Method": "prompts/get", "Mcp-Name": "greet"}},
		{"resources/read", `{"uri":"file:///a%20b.txt"}`, map[string]string{"Mcp-Method": "resources/read", "Mcp-Name": "file:///a%20b.txt"}},
		{"tools/call", `{"name":"café"}`, map[string]string{"Mcp-Method": "tools/call", "Mcp-Name": "=?base64?Y2Fmw6k=?="}},
		{"tools/call", ``, map[string]string{"Mcp-Method": "tools/call"}},
	} {
		if got := standardRequestHeaders(c.method, json.RawMessage(c.params)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %s: %v", c.method, c.params, got)
		}
	}
}

func TestToolHeaderBindingsCollects(t *testing.T) {
	got, problem := toolHeaderBindings(json.RawMessage(`{"type":"object","properties":{
		"region":{"type":"string","x-mcp-header":"Region"},
		"options":{"type":"object","properties":{
			"verbose":{"type":["boolean","null"],"x-mcp-header":"Verbose"},
			"mode":{"type":"string","x-mcp-header":"Mode"}}},
		"count":{"type":"integer","x-mcp-header":"Count"},
		"query":{"type":"string"}}}`))
	want := []toolHeaderBinding{
		{[]string{"region"}, "Region"}, {[]string{"options", "verbose"}, "Verbose"},
		{[]string{"options", "mode"}, "Mode"}, {[]string{"count"}, "Count"},
	}
	if problem != "" || !reflect.DeepEqual(got, want) {
		t.Fatalf("%v %q", got, problem)
	}
	// Deep siblings keep their own paths.
	got, problem = toolHeaderBindings(json.RawMessage(`{"properties":{"a":{"properties":{"b":{"properties":{"c":{"properties":{
		"d":{"type":"string","x-mcp-header":"D"},"e":{"type":"string","x-mcp-header":"E"}}}}}}}}}`))
	if want := []toolHeaderBinding{{[]string{"a", "b", "c", "d"}, "D"}, {[]string{"a", "b", "c", "e"}, "E"}}; problem != "" || !reflect.DeepEqual(got, want) {
		t.Fatalf("deep: %v %q", got, problem)
	}
	// The key in instance data is no annotation.
	got, problem = toolHeaderBindings(json.RawMessage(`{"type":"object","properties":{"config":{"type":"object","default":{"x-mcp-header":"nope"}}}}`))
	if problem != "" || len(got) != 0 {
		t.Fatalf("instance data: %v %q", got, problem)
	}
	// A property may be named like the annotation or like "properties".
	got, problem = toolHeaderBindings(json.RawMessage(`{"properties":{"x-mcp-header":{"type":"string"},"properties":{"type":"string","x-mcp-header":"P"}}}`))
	if problem != "" || !reflect.DeepEqual(got, []toolHeaderBinding{{[]string{"properties"}, "P"}}) {
		t.Fatalf("property names: %v %q", got, problem)
	}
}

// The invalid tools of the conformance scenario http-invalid-tool-headers, and
// annotations outside of nested properties.
func TestToolHeaderBindingsRejects(t *testing.T) {
	const notPrimitive = " must be on a string, integer, or boolean property"
	for name, c := range map[string][2]string{
		"empty":     {`{"properties":{"value":{"type":"string","x-mcp-header":""}}}`, "x-mcp-header must be a non-empty string"},
		"object":    {`{"properties":{"data":{"type":"object","x-mcp-header":"Data"}}}`, `x-mcp-header "Data"` + notPrimitive},
		"array":     {`{"properties":{"items":{"type":"array","items":{"type":"string"},"x-mcp-header":"Items"}}}`, `x-mcp-header "Items"` + notPrimitive},
		"null":      {`{"properties":{"nil":{"type":"null","x-mcp-header":"Nil"}}}`, `x-mcp-header "Nil"` + notPrimitive},
		"number":    {`{"properties":{"ratio":{"type":"number","x-mcp-header":"Ratio"}}}`, `x-mcp-header "Ratio"` + notPrimitive},
		"untyped":   {`{"properties":{"value":{"x-mcp-header":"Value"}}}`, `x-mcp-header "Value"` + notPrimitive},
		"two types": {`{"properties":{"value":{"type":["string","integer"],"x-mcp-header":"Value"}}}`, `x-mcp-header "Value"` + notPrimitive},
		"duplicate": {`{"properties":{"a":{"type":"string","x-mcp-header":"Region"},"b":{"type":"string","x-mcp-header":"Region"}}}`, `x-mcp-header "Region" is not unique`},
		"duplicate ignoring case": {
			`{"properties":{"a":{"type":"string","x-mcp-header":"MyField"},"b":{"type":"string","x-mcp-header":"myfield"}}}`, `x-mcp-header "myfield" is not unique`},
		"space":       {`{"properties":{"v":{"type":"string","x-mcp-header":"My Region"}}}`, `x-mcp-header "My Region" is not a valid header name`},
		"colon":       {`{"properties":{"v":{"type":"string","x-mcp-header":"Region:Primary"}}}`, `x-mcp-header "Region:Primary" is not a valid header name`},
		"non-ASCII":   {`{"properties":{"v":{"type":"string","x-mcp-header":"Région"}}}`, `x-mcp-header "Région" is not a valid header name`},
		"control":     {`{"properties":{"v":{"type":"string","x-mcp-header":"Region\t1"}}}`, "x-mcp-header \"Region\t1\" is not a valid header name"},
		"array items": {`{"properties":{"list":{"type":"array","items":{"type":"string","x-mcp-header":"Item"}}}}`, "x-mcp-header outside of nested properties"},
		"composition": {`{"properties":{"v":{"anyOf":[{"type":"string","x-mcp-header":"Value"}]}}}`, "x-mcp-header outside of nested properties"},
		"definitions": {`{"type":"object","$defs":{"id":{"type":"string","x-mcp-header":"Id"}}}`, "x-mcp-header outside of nested properties"},
		"root":        {`{"type":"object","x-mcp-header":"Root"}`, "x-mcp-header on the schema root"},
	} {
		if _, problem := toolHeaderBindings(json.RawMessage(c[0])); problem != c[1] {
			t.Errorf("%s: %q, want %q", name, problem, c[1])
		}
	}
}

func TestToolParamHeaders(t *testing.T) {
	bindings := []toolHeaderBinding{
		{[]string{"region"}, "Region"}, {[]string{"priority"}, "Priority"},
		{[]string{"verbose"}, "Verbose"}, {[]string{"options", "mode"}, "Mode"},
	}
	for _, c := range []struct {
		args string
		want map[string]string
	}{
		{`{"region":" us-west1","priority":42,"verbose":false,"options":{"mode":"fast"}}`, map[string]string{
			"Mcp-Param-Region": "=?base64?IHVzLXdlc3Qx?=", "Mcp-Param-Priority": "42", "Mcp-Param-Verbose": "false", "Mcp-Param-Mode": "fast"}},
		{`{"region":null,"priority":1.5,"options":"flat"}`, map[string]string{}},
		{``, map[string]string{}},
		// Go-only: the header repeats the integer the body carries, past 2^53 too.
		{`{"priority":9007199254740993}`, map[string]string{"Mcp-Param-Priority": "9007199254740993"}},
		{`{"priority":-7}`, map[string]string{"Mcp-Param-Priority": "-7"}},
		{`{"priority":2.0}`, map[string]string{"Mcp-Param-Priority": "2"}},
	} {
		if got := toolParamHeaders(bindings, json.RawMessage(c.args)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v", c.args, got)
		}
	}
}
