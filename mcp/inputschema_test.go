package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

// Ported from pi packages/mcp/test/input-schema.test.ts.
func TestIsInputSchemaDeclarable(t *testing.T) {
	for schema, want := range map[string]bool{
		`{"type":"object","properties":{"a.b-c_1":{"type":"string"}}}`: true,
		// Names in data are not property names.
		`{"properties":{"op":{"enum":["$gt",{"properties":{"$x":1}}],"default":{"properties":{"$gt":1}},"const":{"properties":{"$x":1}},"examples":[{"properties":{"$x":1}}]}}}`: true,
		`{"properties":{"$vectorSearch":{}}}`:                            false,
		`{"properties":{"filter":{"properties":{"StartTime<":{}}}}}`:     false,
		`{"properties":{},"$defs":{"x":{"properties":{"a b":{}}}}}`:      false,
		`{"anyOf":[{"properties":{"ok":{}}},{"properties":{"имя":{}}}]}`: false,
		`{"properties":{"` + strings.Repeat("x", 64) + `":{}}}`:          true,
		`{"properties":{"` + strings.Repeat("x", 65) + `":{}}}`:          false,
		`{"properties":{"$x":{"maximum":1e999}}}`:                        false,
		`{"properties":{"x":{"maximum":1e999}}}`:                         true,
		`{"properties":{"":{}}}`:                                         false,
		`{"properties":{"enum":{"properties":{"$x":{}}}}}`:               false,
		`{"properties":[{"properties":{"$x":{}}}]}`:                      false,
		`{}`:   true,
		`null`: true,
		`true`: true,
		``:     true,
		`{`:    true,
	} {
		if got := IsInputSchemaDeclarable(json.RawMessage(schema)); got != want {
			t.Errorf("%s: %v", schema, got)
		}
	}
}
