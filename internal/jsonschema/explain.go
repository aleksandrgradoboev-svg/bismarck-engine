package jsonschema

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// Error is one failure of a value: where it is (a JSON Pointer, "" for the
// value itself), the failing keyword and a message.
type Error struct {
	Path    string
	Keyword string
	Message string
}

// explainer walks the schema of a value that failed the check and reports
// each failing keyword at the value it failed on (pi's explain.ts), using the
// compiled checks for subschemas.
type explainer struct {
	c *compiler
	// memo holds the errors of reference targets for arrays and objects: a
	// recursive union explains each branch to pick the one to blame, and every
	// branch would explain the same children again, exponentially in the depth.
	memo map[visit]explained
}

// visit is a schema node applied to a value.
type visit struct {
	node  *Object
	value any
}

type explained struct {
	path   string
	errors []Error
}

func (c *compiler) explain(v any) []Error {
	x := explainer{c: c, memo: map[visit]explained{}}
	errs := x.walk(nil, c.root, rootBase, v, "")
	if len(errs) == 0 {
		errs = []Error{{Keyword: "schema", Message: "invalid"}}
	}
	return errs
}

func (x *explainer) ok(schema any, base string, v any) bool { return x.c.check(schema, base)(v) }

// walk appends the errors of v against schema to out. For $dynamicRef schemas
// it runs outside the original dynamic scope, so their errors are approximate.
func (x *explainer) walk(out []Error, schema any, base string, v any, path string) []Error {
	if schema == false {
		return append(out, Error{path, "false", "no value is allowed here"})
	}
	node, ok := schema.(*Object)
	if !ok {
		return out
	}
	b := x.c.baseFor(node, base)
	if x.ok(node, b, v) {
		return out
	}
	start := len(out)
	push := func(keyword, message string) { out = append(out, Error{path, keyword, message}) }
	ref, isRef := node.text("$ref")
	if x.c.options.Draft7 && isRef {
		return x.walkRef(out, ref, b, v, path)
	}
	if types, ok := typesOf(node); ok {
		matches := false
		for _, name := range stringsOf(types) {
			matches = matches || hasType(v, name)
		}
		if !matches {
			push("type", fmt.Sprintf("expected %s, got %s", joined(types, " or "), typeName(v)))
			return out
		}
	}
	if values, ok := node.list("enum"); ok && !inEnum(values, v) {
		push("enum", "expected one of "+listValues(values))
	}
	if value, ok := node.Get("const"); ok && !deepEqual(value, v) {
		push("const", "expected "+stringify(value))
	}
	switch v := v.(type) {
	case string:
		x.walkString(node, v, push)
	case float64:
		for _, l := range numberLimits {
			if limit, ok := node.number(l.keyword); ok && !l.passes(v, limit) {
				push(l.keyword, l.message+jstext.NumberToString(limit))
			}
		}
	case *Object:
		out = x.walkObject(out, node, b, v, path)
	case *Array:
		out = x.walkArray(out, node, b, v, path)
	}
	all, _ := node.list("allOf")
	for _, s := range all {
		out = x.walk(out, s, b, v, path)
	}
	if branches, ok := node.list("anyOf"); ok {
		out = x.walkUnion(out, branches, b, v, path, false)
	}
	if branches, ok := node.list("oneOf"); ok {
		out = x.walkUnion(out, branches, b, v, path, true)
	}
	if not, ok := node.Get("not"); ok && x.ok(not, b, v) {
		push("not", "must not match the schema in not")
	}
	if cond, ok := node.Get("if"); ok {
		key := "else"
		if x.ok(cond, b, v) {
			key = "then"
		}
		if branch, ok := node.Get(key); ok {
			out = x.walk(out, branch, b, v, path)
		}
	}
	if isRef {
		out = x.walkRef(out, ref, b, v, path)
	}
	if len(out) == start && (node.has("unevaluatedProperties") || node.has("unevaluatedItems")) {
		out = x.walkUnevaluated(out, node, b, v, path)
	}
	if _, ok := node.text("$dynamicRef"); ok && len(out) == start {
		push("$dynamicRef", "does not match the dynamically referenced schema")
	}
	return out
}

func (x *explainer) walkRef(out []Error, ref, base string, v any, path string) []Error {
	target := x.c.resolve(ref, base)
	if target.node == false && x.c.isUnresolved(ref, base) {
		return append(out, Error{path, "$ref", "unresolved reference " + ref})
	}
	x.c.enter()
	defer x.c.leave()
	node, ok := target.node.(*Object)
	if !ok || !isContainer(v) {
		return x.walk(out, target.node, target.base, v, path)
	}
	key := visit{node, v}
	known, ok := x.memo[key]
	if !ok || known.path != path {
		known = explained{path, x.walk(nil, node, target.base, v, path)}
		x.memo[key] = known
	}
	return append(out, known.errors...)
}

func isContainer(v any) bool {
	switch v.(type) {
	case *Array, *Object:
		return true
	}
	return false
}

func (x *explainer) walkString(node *Object, v string, push func(keyword, message string)) {
	n := float64(utf8.RuneCountInString(v))
	if low, ok := node.number("minLength"); ok && n < low {
		push("minLength", fmt.Sprintf("expected at least %s characters", jstext.NumberToString(low)))
	}
	if high, ok := node.number("maxLength"); ok && n > high {
		push("maxLength", fmt.Sprintf("expected at most %s characters", jstext.NumberToString(high)))
	}
	if source, ok := node.text("pattern"); ok && !x.c.pattern(source).passes(v) {
		push("pattern", "expected to match "+source)
	}
	if format := x.c.format(node); format != nil && !format(v) {
		name, _ := node.text("format")
		push("format", "expected format "+name)
	}
}

func (x *explainer) walkObject(out []Error, node *Object, b string, v *Object, path string) []Error {
	declared := node.object("properties")
	if declared == nil {
		declared = NewObject(0)
	}
	for _, k := range node.strings("required") {
		if !v.has(k) {
			out = append(out, Error{pointerTo(path, k), "required", "missing"})
		}
	}
	for _, k := range declared.keys {
		if value, ok := v.Get(k); ok {
			out = x.walk(out, declared.values[k], b, value, pointerTo(path, k))
		}
	}
	patterns := node.members("patternProperties")
	additional, hasAdditional := node.Get("additionalProperties")
	names, hasNames := node.Get("propertyNames")
	for _, k := range v.keys {
		matched := declared.has(k)
		at := pointerTo(path, k)
		for _, p := range patterns {
			if hit, enforced := x.c.pattern(p.key).match(k); hit || !enforced {
				matched = true
				if enforced {
					out = x.walk(out, p.value, b, v.values[k], at)
				}
			}
		}
		if !matched && hasAdditional {
			if additional == false {
				out = append(out, Error{at, "additionalProperties", "unknown field"})
			} else {
				out = x.walk(out, additional, b, v.values[k], at)
			}
		}
		if hasNames && !x.ok(names, b, k) {
			out = append(out, Error{at, "propertyNames", "invalid property name"})
		}
	}
	count := float64(len(v.keys))
	if low, ok := node.number("minProperties"); ok && count < low {
		out = append(out, Error{path, "minProperties", fmt.Sprintf("expected at least %s properties", jstext.NumberToString(low))})
	}
	if high, ok := node.number("maxProperties"); ok && count > high {
		out = append(out, Error{path, "maxProperties", fmt.Sprintf("expected at most %s properties", jstext.NumberToString(high))})
	}
	for _, d := range x.c.dependencies(node) {
		if !v.has(d.key) {
			continue
		}
		list, ok := d.value.(*Array)
		if !ok {
			out = x.walk(out, d.value, b, v, path)
			continue
		}
		for _, k := range stringsOf(list.Items) {
			if !v.has(k) {
				out = append(out, Error{pointerTo(path, k), "dependentRequired", fmt.Sprintf("required when %s is present", d.key)})
			}
		}
	}
	return out
}

func (x *explainer) walkArray(out []Error, node *Object, b string, v *Array, path string) []Error {
	prefix, rest, hasRest := x.c.itemSchemas(node)
	for i, item := range v.Items {
		if i < len(prefix) {
			out = x.walk(out, prefix[i], b, item, pointerAt(path, i))
		} else if hasRest {
			out = x.walk(out, rest, b, item, pointerAt(path, i))
		}
	}
	count := float64(len(v.Items))
	if low, ok := node.number("minItems"); ok && count < low {
		out = append(out, Error{path, "minItems", fmt.Sprintf("expected at least %s items", jstext.NumberToString(low))})
	}
	if high, ok := node.number("maxItems"); ok && count > high {
		out = append(out, Error{path, "maxItems", fmt.Sprintf("expected at most %s items", jstext.NumberToString(high))})
	}
	if node.values["uniqueItems"] == true && !uniqueItems(v.Items) {
		out = append(out, Error{path, "uniqueItems", "expected unique items"})
	}
	if contains := x.c.optional(node, "contains", b); contains != nil {
		if low, high := x.c.containsBounds(node); !containsPasses(contains, low, high, v.Items) {
			out = append(out, Error{path, "contains", containsMessage(low, high)})
		}
	}
	return out
}

func (x *explainer) walkUnion(out []Error, branches []any, b string, v any, path string, exactlyOne bool) []Error {
	matches := 0
	for _, s := range branches {
		if x.ok(s, b, v) {
			matches++
		}
	}
	if matches == 1 || (!exactlyOne && matches > 0) {
		return out
	}
	keyword := "anyOf"
	if exactlyOne {
		keyword = "oneOf"
	}
	if matches > 1 {
		return append(out, Error{path, keyword, "matches more than one alternative"})
	}
	object, _ := v.(*Object)
	// A tagged union reports the branch its tag selects.
	if key, tags, ok := x.tagOf(branches, b); ok && object != nil {
		if tag, ok := object.Get(key); ok {
			for i := range tags {
				if tags[i] == tag {
					return x.walk(out, branches[i], b, v, path)
				}
			}
		}
		return append(out, Error{pointerTo(path, key), keyword, "expected one of " + listValues(tags)})
	}
	// An object is blamed on the branch that declares most of its properties,
	// the one it was most likely meant for, then on the branch whose first
	// error is deepest.
	var best []Error
	bestDeclared := 0
	for _, s := range branches {
		errs := x.walk(nil, s, b, v, path)
		if len(errs) == 0 {
			continue
		}
		declared := x.declaredKeys(s, b, object)
		if best == nil || declared > bestDeclared ||
			(declared == bestDeclared && jstext.UTF16Len(errs[0].Path) > jstext.UTF16Len(best[0].Path)) {
			best, bestDeclared = errs, declared
		}
	}
	if best == nil {
		best = []Error{{path, keyword, "matches no alternative"}}
	}
	return append(out, best...)
}

// target is the schema object a union branch stands for, through a $ref.
func (x *explainer) target(schema any, b string) *Object {
	node, _ := schema.(*Object)
	if node == nil {
		return nil
	}
	if ref, ok := node.text("$ref"); ok {
		node, _ = x.c.resolve(ref, x.c.baseFor(node, b)).node.(*Object)
	}
	return node
}

// declaredKeys is how many of the keys of v the branch declares.
func (x *explainer) declaredKeys(schema any, b string, v *Object) int {
	node := x.target(schema, b)
	if v == nil || node == nil {
		return 0
	}
	properties := node.object("properties")
	n := 0
	for _, k := range v.keys {
		if properties != nil && properties.has(k) {
			n++
		}
	}
	return n
}

// tagOf is the property on which every branch has a distinct primitive const,
// with those values.
func (x *explainer) tagOf(branches []any, b string) (key string, tags []any, ok bool) {
	if len(branches) == 0 {
		return "", nil, false
	}
	nodes := make([]*Object, len(branches))
	for i, s := range branches {
		if node := x.target(s, b); node != nil {
			nodes[i] = node.object("properties")
		}
	}
	if nodes[0] == nil {
		return "", nil, false
	}
next:
	for _, key := range nodes[0].keys {
		tags := make([]any, len(nodes))
		seen := make(map[any]bool, len(nodes))
		for i, properties := range nodes {
			if properties == nil {
				continue next
			}
			property := properties.object(key)
			if property == nil {
				continue next
			}
			tag, ok := property.Get("const")
			if !ok || isContainer(tag) || seen[tag] {
				continue next
			}
			tags[i], seen[tag] = tag, true
		}
		return key, tags, true
	}
	return "", nil, false
}

func (x *explainer) walkUnevaluated(out []Error, node *Object, b string, v any, path string) []Error {
	var e evaluated
	x.c.evaluatedBesides(node, b)(v, &e)
	switch v := v.(type) {
	case *Object:
		rest, ok := node.Get("unevaluatedProperties")
		if !ok || e.allProps {
			break
		}
		for _, k := range v.keys {
			if e.props[k] {
				continue
			}
			if rest == false {
				out = append(out, Error{pointerTo(path, k), "unevaluatedProperties", "unknown field"})
			} else {
				out = x.walk(out, rest, b, v.values[k], pointerTo(path, k))
			}
		}
	case *Array:
		rest, ok := node.Get("unevaluatedItems")
		if !ok || e.allItems {
			break
		}
		for i := e.items; i < len(v.Items); i++ {
			if e.indexes[i] {
				continue
			}
			if rest == false {
				out = append(out, Error{pointerAt(path, i), "unevaluatedItems", "unexpected item"})
			} else {
				out = x.walk(out, rest, b, v.Items[i], pointerAt(path, i))
			}
		}
	}
	return out
}

// evaluatedBesides is the annotating check of node without its unevaluated
// keywords, kept per node: a validator outlives its calls, and a copy made for
// each failure would stay in its caches.
func (c *compiler) evaluatedBesides(node *Object, base string) annotatingCheck {
	rest, ok := c.besides[node]
	if !ok {
		rest = node.clone()
		rest.remove("unevaluatedProperties")
		rest.remove("unevaluatedItems")
		rest.remove("$id") // base applies it already
		c.besides[node] = rest
	}
	return c.annotating(rest, base)
}

// listedValues cuts a long enum in an error, so the message stays readable.
const listedValues = 20

func listValues(values []any) string {
	if len(values) <= listedValues {
		return stringify(&Array{values})
	}
	listed := stringify(&Array{values[:listedValues]})
	return fmt.Sprintf("%s, ... and %d more]", strings.TrimSuffix(listed, "]"), len(values)-listedValues)
}

func containsMessage(low, high float64) string {
	items := func(n float64) string {
		if n == 1 {
			return "item"
		}
		return "items"
	}
	l, h := jstext.NumberToString(low), jstext.NumberToString(high)
	if math.IsInf(high, 1) {
		return fmt.Sprintf("expected at least %s matching %s", l, items(low))
	}
	if low == 0 {
		return fmt.Sprintf("expected at most %s matching %s", h, items(high))
	}
	return fmt.Sprintf("expected between %s and %s matching items", l, h)
}
