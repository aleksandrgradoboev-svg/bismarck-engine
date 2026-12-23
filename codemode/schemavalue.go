package codemode

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// Schemas as discovery reads them. It shows properties in the order the schema
// writes them, as pi does, which a decoded Go map loses; declarations.go sorts
// properties and reads schemas as jstext.Parse returns them.

// schemaObject is a JSON object with its keys in JavaScript's property order.
// Its address stands for the object's identity.
type schemaObject struct {
	keys   []string
	values map[string]any
}

// get is the value of key, and nil for a nil object.
func (o *schemaObject) get(key string) any {
	if o == nil {
		return nil
	}
	return o.values[key]
}

func (o *schemaObject) has(key string) bool {
	if o == nil {
		return false
	}
	_, ok := o.values[key]
	return ok
}

// with is a copy of the object with key set to value.
func (o *schemaObject) with(key string, value any) *schemaObject {
	out := &schemaObject{keys: slices.Clone(o.keys), values: make(map[string]any, len(o.values)+1)}
	for k, v := range o.values {
		out.values[k] = v
	}
	out.set(key, value)
	return out
}

func (o *schemaObject) set(key string, value any) {
	if _, seen := o.values[key]; !seen {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
}

// parseOrdered decodes a schema like jstext.Parse, with objects as
// *schemaObject. ok is false without a schema and for invalid JSON.
func parseOrdered(raw json.RawMessage) (value any, ok bool) {
	if raw == nil {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	value, err := decodeOrdered(dec)
	if err != nil {
		return nil, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return value, true
}

func decodeOrdered(dec *json.Decoder) (any, error) {
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('['):
		list := []any{}
		for dec.More() {
			item, err := decodeOrdered(dec)
			if err != nil {
				return nil, err
			}
			list = append(list, item)
		}
		_, err := dec.Token()
		return list, err
	case json.Delim('{'):
		object := &schemaObject{values: map[string]any{}}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return nil, err
			}
			value, err := decodeOrdered(dec)
			if err != nil {
				return nil, err
			}
			object.set(key.(string), value)
		}
		// Array index keys come first, ascending; the others keep their order.
		slices.SortStableFunc(object.keys, func(a, b string) int {
			x, xIndex := jstext.ArrayIndexKey(a)
			y, yIndex := jstext.ArrayIndexKey(b)
			switch {
			case xIndex && yIndex:
				return cmp.Compare(x, y)
			case xIndex:
				return -1
			case yIndex:
				return 1
			}
			return 0
		})
		_, err := dec.Token()
		return object, err
	}
	return token, nil
}

// stringifyOrdered is JSON.stringify for a value parseOrdered returned.
func stringifyOrdered(value any) string {
	switch v := value.(type) {
	case *schemaObject:
		members := make([]string, len(v.keys))
		for i, key := range v.keys {
			members[i] = stringify(key) + ":" + stringifyOrdered(v.values[key])
		}
		return "{" + strings.Join(members, ",") + "}"
	case []any:
		items := make([]string, len(v))
		for i, item := range v {
			items[i] = stringifyOrdered(item)
		}
		return "[" + strings.Join(items, ",") + "]"
	}
	return stringify(value)
}

// refSegments are the keys a local $ref ("#", "#/$defs/Item") walks from the
// root, URI-decoded and JSON Pointer unescaped (~1 is "/", ~0 is "~"). ok is
// false for a remote reference and for a malformed escape: schemas come from
// tools and MCP servers, so such a reference names nothing instead of failing
// the caller.
func refSegments(ref string) (segments []string, ok bool) {
	if ref != "#" && !strings.HasPrefix(ref, "#/") {
		return nil, false
	}
	for _, segment := range strings.Split(strings.TrimPrefix(ref[1:], "/"), "/") {
		if segment == "" {
			continue
		}
		key, err := url.PathUnescape(segment)
		if err != nil || !utf8.ValidString(key) {
			return nil, false
		}
		segments = append(segments, strings.ReplaceAll(strings.ReplaceAll(key, "~1", "/"), "~0", "~"))
	}
	return segments, true
}

// resolveOrderedRef is the subschema a local $ref names in root; ok is false
// for a reference that names none (pi's resolveSchemaRef).
func resolveOrderedRef(ref string, root any) (schema any, ok bool) {
	segments, ok := refSegments(ref)
	if !ok {
		return nil, false
	}
	current := root
	for _, key := range segments {
		object, isObject := current.(*schemaObject)
		if !isObject || !object.has(key) {
			return nil, false
		}
		current = object.values[key]
	}
	switch current.(type) {
	case bool, *schemaObject:
		return current, true
	}
	return nil, false
}

// stringSet are the strings of a schema's list, such as required.
func stringSet(value any) map[string]bool {
	set := map[string]bool{}
	list, _ := value.([]any)
	for _, item := range list {
		if s, ok := item.(string); ok {
			set[s] = true
		}
	}
	return set
}
