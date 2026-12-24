// Package jsonschema checks and coerces JSON values against a JSON Schema: a
// port of pi's own validator, @earendil-works/pi-schema (packages/schema, pi
// 6536f8012), which validates tool arguments with the messages the model
// reads.
//
// A schema is read as it was written, every keyword defensively, since
// schemas come from MCP servers and other untrusted sources. Drafts 2020-12
// and 7 are covered; the package passes the JSON-Schema-Test-Suite pi vendors
// with the same known failures (see conformance_test.go).
//
// pi's extensions for values that never pass through JSON (the types bytes,
// bigint and undefined) are left out: a Go value here is always JSON, so such
// a type accepts nothing.
package jsonschema

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// Values, and schemas, are nil, bool, float64, string, *Array and *Object.
// Arrays and objects are compared by identity, as JavaScript's are, and are
// never modified once a validator has seen them: coercion copies.

// Array is a JSON array.
type Array struct{ Items []any }

// Object is a JSON object whose keys keep an order: the caller adds them in
// the order JavaScript's object lists them (array indices first).
type Object struct {
	keys   []string
	values map[string]any
}

// Opaque is a value that is not JSON. It has no JSON type, so no type accepts
// it, and coercion hands it back as it is.
type Opaque struct{ Value any }

// NewObject returns an empty object with room for n keys.
func NewObject(n int) *Object {
	return &Object{keys: make([]string, 0, n), values: make(map[string]any, n)}
}

// Set sets a key, added last when it is new.
func (o *Object) Set(key string, value any) {
	if _, ok := o.values[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
}

// Get returns a key's value and whether the object has the key.
func (o *Object) Get(key string) (any, bool) {
	v, ok := o.values[key]
	return v, ok
}

// Keys are the object's keys in order; the caller must not change the slice.
func (o *Object) Keys() []string { return o.keys }

func (o *Object) has(key string) bool {
	_, ok := o.values[key]
	return ok
}

func (o *Object) clone() *Object {
	c := NewObject(len(o.keys))
	for _, k := range o.keys {
		c.Set(k, o.values[k])
	}
	return c
}

func (o *Object) remove(key string) {
	delete(o.values, key)
	o.keys = slices.DeleteFunc(o.keys, func(k string) bool { return k == key })
}

// The readers of a schema's keywords. Each returns a zero value for a keyword
// that is absent or of another type, which then constrains nothing.

func (o *Object) object(key string) *Object {
	v, _ := o.values[key].(*Object)
	return v
}

func (o *Object) list(key string) ([]any, bool) {
	if v, ok := o.values[key].(*Array); ok {
		return v.Items, true
	}
	return nil, false
}

func (o *Object) text(key string) (string, bool) {
	v, ok := o.values[key].(string)
	return v, ok
}

func (o *Object) number(key string) (float64, bool) {
	v, ok := o.values[key].(float64)
	return v, ok
}

// member is one key and value of an object.
type member struct {
	key   string
	value any
}

// members are the entries of an object-valued keyword, none for any other.
func (o *Object) members(key string) []member {
	m := o.object(key)
	if m == nil {
		return nil
	}
	out := make([]member, len(m.keys))
	for i, k := range m.keys {
		out[i] = member{k, m.values[k]}
	}
	return out
}

// strings are the strings of an array-valued keyword.
func (o *Object) strings(key string) []string {
	list, _ := o.list(key)
	return stringsOf(list)
}

func stringsOf(list []any) []string {
	var out []string
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func isFinite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

func isInteger(f float64) bool { return isFinite(f) && f == math.Trunc(f) }

// hasType reports whether v has the JSON type named; an unknown name has no
// values.
func hasType(v any, name string) bool {
	switch name {
	case "string":
		_, ok := v.(string)
		return ok
	case "number":
		f, ok := v.(float64)
		return ok && isFinite(f)
	case "integer":
		f, ok := v.(float64)
		return ok && isInteger(f)
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "null":
		return v == nil
	case "array":
		_, ok := v.(*Array)
		return ok
	case "object":
		_, ok := v.(*Object)
		return ok
	}
	return false
}

// typeName is the name errors give v's type.
func typeName(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case float64:
		if isInteger(x) {
			return "integer"
		}
		if !isFinite(x) {
			return jstext.NumberToString(x)
		}
		return "number"
	case *Array:
		return "array"
	}
	return "object"
}

// deepEqual is JSON equality, as const, enum and uniqueItems compare: key
// order does not matter.
func deepEqual(a, b any) bool {
	switch x := a.(type) {
	case *Array:
		y, ok := b.(*Array)
		return ok && (x == y || slices.EqualFunc(x.Items, y.Items, deepEqual))
	case *Object:
		y, ok := b.(*Object)
		if !ok || len(x.keys) != len(y.keys) {
			return false
		}
		for _, k := range x.keys {
			if v, ok := y.values[k]; !ok || !deepEqual(x.values[k], v) {
				return false
			}
		}
		return true
	}
	return a == b
}

// stringify is JSON.stringify(v).
func stringify(v any) string {
	var b strings.Builder
	writeJSON(&b, v)
	return b.String()
}

func writeJSON(b *strings.Builder, v any) {
	switch x := v.(type) {
	case *Array:
		b.WriteByte('[')
		for i, e := range x.Items {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSON(b, e)
		}
		b.WriteByte(']')
	case *Object:
		b.WriteByte('{')
		for i, k := range x.keys {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSON(b, k)
			b.WriteByte(':')
			writeJSON(b, x.values[k])
		}
		b.WriteByte('}')
	case *Opaque:
		b.WriteString("null")
	default:
		s, _ := jstext.Stringify(v)
		b.WriteString(s)
	}
}

// joined is JavaScript's list.join(separator) for the scalars a schema's type
// list holds.
func joined(list []any, separator string) string {
	parts := make([]string, len(list))
	for i, v := range list {
		switch x := v.(type) {
		case nil:
		case string:
			parts[i] = x
		case bool:
			parts[i] = strconv.FormatBool(x)
		default:
			parts[i] = stringify(v)
		}
	}
	return strings.Join(parts, separator)
}
