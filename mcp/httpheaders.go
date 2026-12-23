package mcp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// HTTP headers that MCP 2026-07-28 mirrors from the request body: Mcp-Method,
// Mcp-Name, and Mcp-Param-* for tool arguments a tool's input schema marks
// with x-mcp-header (pi protocol/http-headers.ts).

// toolHeaderBinding is one tool argument mirrored into a header: the
// properties path to it and the header name part.
type toolHeaderBinding struct {
	path   []string
	header string
}

const (
	headerAnnotation     = "x-mcp-header"
	base64SentinelPrefix = "=?base64?"
	base64SentinelSuffix = "?="
	// maxHeaderSchemaDepth: input schemas come from the server; deeper nesting
	// is not worth walking.
	maxHeaderSchemaDepth = 64
)

// headerToken matches RFC 9110 token characters.
var headerToken = regexp.MustCompile("^[!#$%&'*+\\-.^_`|~0-9A-Za-z]+$")

// isDataKeyword: keywords whose values are instance data, not schemas, so an
// x-mcp-header key in them is no annotation.
func isDataKeyword(key string) bool {
	switch key {
	case "const", "default", "enum", "examples":
		return true
	}
	return false
}

// encodeHeaderValue is a header value for value: as is when it is plain ASCII
// without leading or trailing whitespace, otherwise Base64 of its UTF-8 in the
// =?base64?…?= form. Values that look like that form are encoded too, so they
// are not mistaken for it.
func encodeHeaderValue(value string) string {
	plain := !strings.HasPrefix(value, " ") && !strings.HasSuffix(value, " ")
	if rest, ok := strings.CutPrefix(value, base64SentinelPrefix); ok && strings.HasSuffix(rest, base64SentinelSuffix) {
		plain = false
	}
	for i := 0; plain && i < len(value); i++ {
		plain = value[i] >= 0x20 && value[i] <= 0x7e
	}
	if plain {
		return value
	}
	return base64SentinelPrefix + base64.StdEncoding.EncodeToString([]byte(value)) + base64SentinelSuffix
}

// standardRequestHeaders are Mcp-Method, and Mcp-Name for the methods that
// name a tool, prompt or resource.
func standardRequestHeaders(method string, params json.RawMessage) map[string]string {
	headers := map[string]string{"Mcp-Method": method}
	key := ""
	switch method {
	case "resources/read":
		key = "uri"
	case "tools/call", "prompts/get":
		key = "name"
	default:
		return headers
	}
	var fields rawMessage
	if json.Unmarshal(params, &fields) != nil {
		return headers
	}
	if name, ok := stringValue(fields[key]); ok {
		headers["Mcp-Name"] = encodeHeaderValue(name)
	}
	return headers
}

// toolHeaderBindings are the arguments a tool mirrors into headers (wire
// input), or a non-empty problem when its annotations are invalid. They are
// valid only on string, integer and boolean properties reached from the
// schema root through properties alone, with non-empty token names that are
// unique ignoring case. Clients on HTTP exclude tools with an invalid
// annotation.
func toolHeaderBindings(inputSchema json.RawMessage) (bindings []toolHeaderBinding, problem string) {
	seen := map[string]bool{}
	// path is nil once the walk left nested properties.
	var visit func(schema json.RawMessage, path []string, depth int)
	visit = func(schema json.RawMessage, path []string, depth int) {
		if problem != "" || depth > maxHeaderSchemaDepth {
			return
		}
		switch jsonType(schema) {
		case "array":
			var items []json.RawMessage
			_ = json.Unmarshal(schema, &items)
			for _, item := range items {
				visit(item, nil, depth+1)
			}
			return
		case "object":
		default:
			return
		}
		fields := orderedFields(schema)
		if annotation, ok := fieldNamed(fields, headerAnnotation); ok {
			if path == nil {
				problem = headerAnnotation + " outside of nested properties"
				return
			}
			typ, _ := fieldNamed(fields, "type")
			header, reason := readHeaderAnnotation(annotation, typ, seen)
			if reason != "" {
				problem = headerAnnotation + " " + reason
				return
			}
			seen[strings.ToLower(header)] = true
			bindings = append(bindings, toolHeaderBinding{path: path, header: header})
		}
		for _, f := range fields {
			if f.name == "properties" && path != nil && jsonType(f.value) == "object" {
				for _, property := range orderedFields(f.value) {
					visit(property.value, append(path[:len(path):len(path)], property.name), depth+1)
				}
			} else if f.name != headerAnnotation && !isDataKeyword(f.name) {
				visit(f.value, nil, depth+1)
			}
		}
	}
	root := orderedFields(inputSchema)
	if properties, ok := fieldNamed(root, "properties"); ok && jsonType(properties) == "object" {
		for _, property := range orderedFields(properties) {
			visit(property.value, []string{property.name}, 1)
		}
	}
	for _, f := range root {
		if f.name == headerAnnotation {
			if problem == "" {
				problem = headerAnnotation + " on the schema root"
			}
		} else if f.name != "properties" && !isDataKeyword(f.name) {
			visit(f.value, nil, 1)
		}
	}
	if problem != "" {
		return nil, problem
	}
	return bindings, ""
}

// readHeaderAnnotation is the header name of a property's annotation, or why
// the annotation is invalid.
func readHeaderAnnotation(annotation, typ json.RawMessage, seen map[string]bool) (header, reason string) {
	header, ok := stringValue(annotation)
	if !ok || header == "" {
		return "", "must be a non-empty string"
	}
	if !headerToken.MatchString(header) {
		return "", `"` + header + `" is not a valid header name`
	}
	if seen[strings.ToLower(header)] {
		return "", `"` + header + `" is not unique`
	}
	types := []json.RawMessage{typ}
	if jsonType(typ) == "array" {
		var all []json.RawMessage
		_ = json.Unmarshal(typ, &all)
		types = types[:0]
		for _, t := range all {
			if name, ok := stringValue(t); !ok || name != "null" {
				types = append(types, t)
			}
		}
	}
	if len(types) == 1 {
		switch name, _ := stringValue(types[0]); name {
		case "string", "integer", "boolean":
			return header, ""
		}
	}
	return "", `"` + header + `" must be on a string, integer, or boolean property`
}

// toolParamHeaders are the Mcp-Param-* headers of a tool call whose arguments
// are args as sent. Arguments that are absent, null or not primitive get no
// header.
func toolParamHeaders(bindings []toolHeaderBinding, args json.RawMessage) map[string]string {
	headers := map[string]string{}
	for _, b := range bindings {
		value := args
		for _, key := range b.path {
			var fields rawMessage
			if jsonType(value) == "object" {
				_ = json.Unmarshal(value, &fields)
			}
			value = fields[key]
		}
		if encoded, ok := paramHeaderValue(value); ok {
			headers["Mcp-Param-"+b.header] = encoded
		}
	}
	return headers
}

var integerLiteral = regexp.MustCompile(`^(0|-?[1-9][0-9]*)$`)

func paramHeaderValue(value json.RawMessage) (string, bool) {
	text := string(bytes.TrimSpace(value))
	switch jsonType(value) {
	case "string":
		s, ok := stringValue(value)
		return encodeHeaderValue(s), ok
	case "boolean":
		return text, true
	case "number":
		// An integer literal goes as it stands in the body: past 2^53 a
		// float64 would round it, and the header would no longer match.
		if integerLiteral.MatchString(text) {
			return text, true
		}
		if f, err := strconv.ParseFloat(text, 64); err == nil && f == math.Trunc(f) {
			return jstext.NumberToString(f), true
		}
	}
	return "", false
}

// stringValue decodes a JSON string.
func stringValue(raw json.RawMessage) (string, bool) {
	var s string
	if jsonType(raw) != "string" || json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

type rawField struct {
	name  string
	value json.RawMessage
}

// orderedFields are the fields of a JSON object in document order; of
// duplicate names the last value stays, in the first one's place, as
// JSON.parse keeps them. Anything but an object has none.
func orderedFields(raw json.RawMessage) []rawField {
	if !isObject(raw) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return nil
	}
	var fields []rawField
	index := map[string]int{}
	for dec.More() {
		token, err := dec.Token()
		name, ok := token.(string)
		if err != nil || !ok {
			return fields
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return fields
		}
		if i, dup := index[name]; dup {
			fields[i].value = value
			continue
		}
		index[name] = len(fields)
		fields = append(fields, rawField{name: name, value: value})
	}
	return fields
}

func fieldNamed(fields []rawField, name string) (json.RawMessage, bool) {
	for _, f := range fields {
		if f.name == name {
			return f.value, true
		}
	}
	return nil, false
}
