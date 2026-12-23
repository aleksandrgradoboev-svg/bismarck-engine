package jsonschema

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// coercer turns a loosely typed value, a model's tool call arguments, into
// the value the schema most likely meant, before it is checked (pi's
// coerce.ts). Three passes, in this order:
//
//  1. a null in an optional property whose schema rejects null is dropped, as
//     if omitted;
//  2. conversion rules ported from TypeBox 1.3.27's Value.Convert: null
//     becomes "null" for a string, "3.5" becomes 3 for an integer, a single
//     value becomes a one-item array, and a union takes the first branch
//     whose conversion passes;
//  3. primitive coercion by type, as Ajv's coerceTypes, for what pass 2 left:
//     a type array, or "" for null.
//
// A value that cannot be coerced stays as it is; the check then reports it.
// Every pass copies only the containers whose members change.
type coercer struct {
	c *compiler
	// entered are the (node, value) pairs pass 2 is converting through a
	// reference or a wrapped single value, the two ways it can meet the same
	// pair again: a recursive schema would convert a value no branch accepts
	// without end.
	entered map[visit]bool
	// cuts counts the re-entries cut short; a result computed across one is
	// not memoized.
	cuts int
	// memo holds the results of reference targets, or a recursive union whose
	// branches all fail would convert the same children once per branch.
	memo map[visit]any
}

func (c *compiler) coerce(v any) any {
	x := coercer{c: c, memo: map[visit]any{}, entered: map[visit]bool{}}
	return x.coerceTypes(x.convert(c.root, rootBase, x.dropOptionalNulls(v, c.root, rootBase)), c.root, rootBase)
}

func (x *coercer) baseOf(schema any, base string) string {
	if node, ok := schema.(*Object); ok {
		return x.c.baseFor(node, base)
	}
	return base
}

// passes reports whether v passes the schema; ok is false when the schema
// cannot be checked.
func (x *coercer) passes(schema any, base string, v any) (passed, ok bool) {
	depth, scope := x.c.depth, len(x.c.scope)
	defer func() {
		if r := recover(); r != nil {
			if _, isFailure := r.(failure); !isFailure {
				panic(r)
			}
			x.c.depth, x.c.scope = depth, x.c.scope[:scope]
			passed, ok = false, false
		}
	}()
	return x.c.check(schema, x.baseOf(schema, base))(v), true
}

func (x *coercer) accepts(schema any, base string, v any) bool {
	passed, _ := x.passes(schema, base, v)
	return passed
}

// same is JavaScript's === for these values, but for NaN, which only costs a
// copy.
func same(a, b any) bool { return a == b }

// mapItems maps an array's items; it is the same array when each maps to
// itself.
func mapItems(a *Array, apply func(i int, item any) any) *Array {
	var out *Array
	for i, item := range a.Items {
		next := apply(i, item)
		if same(next, item) {
			continue
		}
		if out == nil {
			out = &Array{slices.Clone(a.Items)}
		}
		out.Items[i] = next
	}
	if out == nil {
		return a
	}
	return out
}

// editor copies an object on its first change.
type editor struct {
	object *Object
	copied bool
}

func (e *editor) copy() *Object {
	if !e.copied {
		e.object, e.copied = e.object.clone(), true
	}
	return e.object
}

func (e *editor) set(key string, next any) {
	if !same(next, e.object.values[key]) {
		e.copy().Set(key, next)
	}
}

// itemSchemaAt is the schema of an array's item as coercion reads it: a
// tuple's for its positions, items for the rest. Draft 7's additionalItems is
// not coerced.
func itemSchemaAt(schema *Object, i int) (any, bool) {
	if tuple, ok := schema.list("items"); ok {
		if i < len(tuple) {
			return tuple[i], true
		}
		return nil, false
	}
	if prefix, ok := schema.list("prefixItems"); ok && i < len(prefix) {
		return prefix[i], true
	}
	return schema.Get("items")
}

// eachOther applies the schemas an object's keys fall under, in place in e:
// the patterns each key matches, then additionalProperties for a key nothing
// names.
func (x *coercer) eachOther(schema *Object, e *editor, apply func(v, schema any) any) {
	patterns := schema.members("patternProperties")
	additional := schema.object("additionalProperties")
	if len(patterns) == 0 && additional == nil {
		return
	}
	declared := schema.object("properties")
	for _, key := range slices.Clone(e.object.keys) {
		matched := declared != nil && declared.has(key)
		for _, p := range patterns {
			if hit, enforced := x.c.pattern(p.key).match(key); hit || !enforced {
				matched = true
				if enforced {
					e.set(key, apply(e.object.values[key], p.value))
				}
			}
		}
		if !matched && additional != nil {
			e.set(key, apply(e.object.values[key], additional))
		}
	}
}

// Pass 1: optional nulls.
func (x *coercer) dropOptionalNulls(v, schema any, base string) any {
	node, ok := schema.(*Object)
	if !ok {
		return v
	}
	b := x.baseOf(node, base)
	drop := func(v, schema any) any { return x.dropOptionalNulls(v, schema, b) }
	switch v := v.(type) {
	case *Array:
		return mapItems(v, func(i int, item any) any {
			if s, ok := itemSchemaAt(node, i); ok {
				return drop(item, s)
			}
			return item
		})
	case *Object:
		required, _ := node.list("required")
		e := editor{object: v}
		for _, p := range node.members("properties") {
			value, ok := v.Get(p.key)
			if !ok {
				continue
			}
			property, _ := p.value.(*Object)
			isRef := false
			if property != nil {
				_, isRef = property.text("$ref")
			}
			if value == nil && !isRef && !slices.Contains(required, any(p.key)) {
				if passed, ok := x.passes(p.value, b, nil); ok && !passed {
					e.copy().remove(p.key)
					continue
				}
			}
			e.set(p.key, drop(value, p.value))
		}
		// The values of other keys are walked for their own optional nulls; the
		// keys themselves are not optional properties, so they stay.
		x.eachOther(node, &e, drop)
		return e.object
	}
	return v
}

// Pass 2: TypeBox's conversion rules.
func (x *coercer) convert(schema any, base string, v any) any {
	node, ok := schema.(*Object)
	if !ok {
		return v
	}
	b := x.baseOf(node, base)
	ref, ok := node.text("$ref")
	if !ok {
		return x.convertNode(node, b, v)
	}
	target := resolved{node: false}
	func() {
		defer func() {
			if r := recover(); r != nil {
				if _, isFailure := r.(failure); !isFailure {
					panic(r)
				}
			}
		}()
		target = x.c.resolve(ref, b)
	}()
	if node, ok := target.node.(*Object); ok {
		return x.reenter(node, target.base, v, true)
	}
	return v
}

// reenter converts v by node where the same pair can come up again: v stays
// as it is when the pair is already being converted.
func (x *coercer) reenter(node *Object, base string, v any, memoize bool) any {
	key := visit{node, v}
	if x.entered[key] {
		x.cuts++
		return v
	}
	if memoize {
		if known, ok := x.memo[key]; ok {
			return known
		}
	}
	cuts := x.cuts
	x.entered[key] = true
	result := x.convert(node, base, v)
	delete(x.entered, key)
	if memoize && x.cuts == cuts {
		x.memo[key] = result
	}
	return result
}

// convertNode converts by the first keyword among const, enum, the unions,
// allOf and type.
func (x *coercer) convertNode(node *Object, b string, v any) any {
	if literal, ok := node.Get("const"); ok {
		return convertLiteral(literal, v)
	}
	if values, ok := node.list("enum"); ok {
		return x.convertEnum(node, values, b, v)
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		if branches, ok := node.list(key); ok {
			return x.convertUnion(node, branches, b, v)
		}
	}
	if all, ok := node.list("allOf"); ok {
		for _, s := range all {
			v = x.convert(s, b, v)
		}
		return x.convertMembers(node, b, v)
	}
	name, typed := node.Get("type")
	switch name {
	case "string":
		if s, ok := tryString(v); ok {
			return s
		}
	case "number":
		if f, ok := tryNumber(v); ok {
			return f
		}
	case "integer":
		if f, ok := tryNumber(v); ok {
			return math.Trunc(f)
		}
	case "boolean":
		if b, ok := tryBoolean(v); ok {
			return b
		}
	case "null":
		if isNullLike(v) {
			return nil
		}
	case "array":
		return x.convertArray(node, b, v)
	case "object":
		return x.convertObject(node, b, v)
	}
	if !typed {
		if node.has("properties") || node.has("patternProperties") {
			return x.convertObject(node, b, v)
		}
		if node.has("items") || node.has("prefixItems") {
			return x.convertArray(node, b, v)
		}
	}
	return v
}

// convertEnum reads an enum as a union of its values: a member stays, else
// the first value the input converts to.
func (x *coercer) convertEnum(node *Object, values []any, b string, v any) any {
	if slices.Contains(values, v) {
		return v
	}
	for _, member := range values {
		if candidate := convertLiteral(member, v); !same(candidate, v) && x.accepts(node, b, candidate) {
			return candidate
		}
	}
	return v
}

// convertUnion keeps a value one branch accepts, else takes the first
// branch's conversion the whole node accepts. A node that also declares
// members converts them into each candidate before checking it.
func (x *coercer) convertUnion(node *Object, branches []any, b string, v any) any {
	if !slices.ContainsFunc(branches, func(branch any) bool { return x.accepts(branch, b, v) }) {
		for _, branch := range branches {
			if candidate := x.convertMembers(node, b, x.convert(branch, b, v)); x.accepts(node, b, candidate) {
				return candidate
			}
		}
	}
	return x.convertMembers(node, b, v)
}

func (x *coercer) convertMembers(node *Object, b string, v any) any {
	if node.has("properties") || node.has("patternProperties") || node.has("additionalProperties") {
		return x.convertObject(node, b, v)
	}
	return v
}

func (x *coercer) convertArray(node *Object, b string, v any) any {
	_, isTuple := node.list("items")
	if !isTuple {
		_, isTuple = node.list("prefixItems")
	}
	if list, ok := v.(*Array); ok {
		return mapItems(list, func(i int, item any) any {
			if s, ok := itemSchemaAt(node, i); ok {
				return x.convert(s, b, item)
			}
			return item
		})
	}
	if isTuple {
		return v // a tuple never wraps a single value
	}
	if item := node.object("items"); item != nil {
		v = x.reenter(item, b, v, false)
	}
	return &Array{[]any{v}}
}

func (x *coercer) convertObject(node *Object, b string, v any) any {
	object, ok := v.(*Object)
	if !ok {
		return v
	}
	e := editor{object: object}
	for _, p := range node.members("properties") {
		if value, ok := object.Get(p.key); ok {
			e.set(p.key, x.convert(p.value, b, value))
		}
	}
	x.eachOther(node, &e, func(v, schema any) any { return x.convert(schema, b, v) })
	return e.object
}

// Pass 3: primitive coercion by type.
func (x *coercer) coerceTypes(v, schema any, base string) any {
	node, ok := schema.(*Object)
	if !ok {
		return v
	}
	b := x.baseOf(node, base)
	all, _ := node.list("allOf")
	for _, s := range all {
		v = x.coerceTypes(v, s, b)
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		if branches, ok := node.list(key); ok {
			v = x.coerceUnion(v, branches, b)
		}
	}
	list, _ := typesOf(node)
	types := stringsOf(list)
	if len(types) == 1 || !slices.ContainsFunc(types, func(name string) bool { return hasType(v, name) }) {
		for _, name := range types {
			if candidate := coercePrimitive(v, name); !same(candidate, v) {
				v = candidate
				break
			}
		}
	}
	coerce := func(v, schema any) any { return x.coerceTypes(v, schema, b) }
	switch value := v.(type) {
	case *Object:
		if !slices.Contains(types, "object") {
			break
		}
		e := editor{object: value}
		for _, p := range node.members("properties") {
			if property, ok := value.Get(p.key); ok {
				e.set(p.key, coerce(property, p.value))
			}
		}
		x.eachOther(node, &e, coerce)
		return e.object
	case *Array:
		if !slices.Contains(types, "array") {
			break
		}
		return mapItems(value, func(i int, item any) any {
			if s, ok := itemSchemaAt(node, i); ok {
				return coerce(item, s)
			}
			return item
		})
	}
	return v
}

func (x *coercer) coerceUnion(v any, branches []any, b string) any {
	if slices.ContainsFunc(branches, func(branch any) bool { return x.accepts(branch, b, v) }) {
		return v
	}
	for _, branch := range branches {
		if coerced := x.coerceTypes(v, branch, b); x.accepts(branch, b, coerced) {
			return coerced
		}
	}
	return v
}

// convertLiteral is a const or an enum value when v converts to exactly it.
func convertLiteral(literal, v any) any {
	var converted any
	ok := false
	switch literal.(type) {
	case string:
		converted, ok = tryString(v)
	case float64:
		converted, ok = tryNumber(v)
	case bool:
		converted, ok = tryBoolean(v)
	}
	if ok && converted == literal {
		return literal
	}
	return v
}

// The conversions of one value (TypeBox's value/convert/try): ok is false when
// there is none.

func tryString(v any) (string, bool) {
	switch x := v.(type) {
	case nil:
		return "null", true
	case string:
		return x, true
	case bool:
		return strconv.FormatBool(x), true
	case float64:
		return jstext.NumberToString(x), isFinite(x)
	}
	return "", false
}

const maxSafeInteger = 1<<53 - 1

var bigintLiteral = regexp.MustCompile(`^-?(?:0|[1-9]\d*)n$`)

func tryNumber(v any) (float64, bool) {
	switch x := v.(type) {
	case nil:
		return 0, true
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case float64:
		return x, isFinite(x)
	case string:
		if f := jstext.StringToNumber(x); isFinite(f) {
			return f, true
		}
		switch jstext.ToLower(x) {
		case "false":
			return 0, true
		case "true":
			return 1, true
		}
		if bigintLiteral.MatchString(x) {
			f, _ := strconv.ParseFloat(strings.TrimSuffix(x, "n"), 64)
			return f, math.Abs(f) <= maxSafeInteger
		}
	}
	return 0, false
}

func tryBoolean(v any) (value, ok bool) {
	switch x := v.(type) {
	case nil:
		return false, true
	case bool:
		return x, true
	case float64:
		return x == 1, x == 0 || x == 1
	case string:
		lower := jstext.ToLower(x)
		value = lower == "true" || x == "1"
		return value, value || lower == "false" || x == "0"
	}
	return false, false
}

func isNullLike(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case float64:
		return x == 0
	case string:
		lower := jstext.ToLower(x)
		return lower == "undefined" || lower == "null" || x == "" || x == "0"
	}
	return false
}

// coercePrimitive is pass 3's rule for one type; a value it has none for
// stays.
func coercePrimitive(v any, name string) any {
	switch name {
	case "number", "integer":
		switch x := v.(type) {
		case nil:
			return 0.0
		case bool:
			f, _ := tryNumber(x)
			return f
		case string:
			if jstext.Trim(x) == "" {
				break
			}
			if f := jstext.StringToNumber(x); hasType(f, name) {
				return f
			}
		}
	case "boolean":
		switch v {
		case nil, "false", 0.0:
			return false
		case "true", 1.0:
			return true
		}
	case "string":
		switch x := v.(type) {
		case nil:
			return ""
		case bool:
			return strconv.FormatBool(x)
		case float64:
			return jstext.NumberToString(x)
		}
	case "null":
		switch v {
		case "", 0.0, false:
			return nil
		}
	}
	return v
}
