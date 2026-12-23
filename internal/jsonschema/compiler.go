package jsonschema

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// check reports whether a value passes a compiled schema.
type check func(v any) bool

func always(any) bool { return true }
func never(any) bool  { return false }

// failure carries an error out of the compiler, whose recursion returns
// closures; the package's entry points turn it back into an error.
type failure struct{ err error }

// errRestart stops a compile without dynamic scope tracking that meets a
// bookended $dynamicRef: the schema compiles again with it.
var errRestart = errors.New("jsonschema: compile again with dynamic scope")

// errTooDeep is what a schema that refers to itself without end gives, the
// text of the RangeError pi's validator dies with.
var errTooDeep = errors.New("Maximum call stack size exceeded")

// maxDepth bounds the references followed inside one another. A schema is a
// tree, so only references can recurse without end ({"$ref": "#"}), and a Go
// stack overflow would end the process instead of the call.
const maxDepth = 10_000

// compiler turns a schema into one check, built once (pi's compiler.ts). pi's
// closures specialized per shape are V8 tuning and are left out; the checks
// decide the same.
type compiler struct {
	*resolver
	// dynamic is whether checks track the dynamic scope (the schema has a
	// bookended $dynamicRef).
	dynamic     bool
	scope       []string
	depth       int
	cache       map[*Object]check
	annotations map[*Object]annotatingCheck
	patterns    map[string]*pattern
	// besides are the copies evaluatedBesides made.
	besides map[*Object]*Object
}

func newCompiler(schema any, options Options, dynamic bool) *compiler {
	return &compiler{
		resolver: newResolver(schema, options), dynamic: dynamic,
		cache: map[*Object]check{}, annotations: map[*Object]annotatingCheck{}, patterns: map[string]*pattern{}, besides: map[*Object]*Object{},
	}
}

// enter counts one reference followed at run time; leave undoes it.
func (c *compiler) enter() {
	if c.depth++; c.depth > maxDepth {
		panic(failure{errTooDeep})
	}
}

func (c *compiler) leave() { c.depth-- }

func (c *compiler) pattern(source string) *pattern {
	p, ok := c.patterns[source]
	if !ok {
		p = compilePattern(source)
		c.patterns[source] = p
	}
	return p
}

func badSchema(node any) failure {
	return failure{fmt.Errorf("A schema must be an object or a boolean, got %s", stringify(node))}
}

// check is the check of a schema, cached by schema object; a recursive
// reference goes through an indirection.
func (c *compiler) check(schema any, base string) check {
	if accept, ok := schema.(bool); ok {
		if accept {
			return always
		}
		return never
	}
	node, ok := schema.(*Object)
	if !ok {
		panic(badSchema(schema))
	}
	if cached, ok := c.cache[node]; ok {
		return cached
	}
	var built check
	c.cache[node] = func(v any) bool { return built(v) }
	defer func() {
		if built == nil {
			delete(c.cache, node) // the build failed: a later use fails too
		}
	}()
	built = c.build(node, c.baseFor(node, base))
	c.cache[node] = built
	return built
}

func (c *compiler) build(node *Object, base string) check {
	ref, isRef := node.text("$ref")
	if c.options.Draft7 && isRef {
		return c.ref(ref, base)
	}
	if !c.options.Draft7 && (node.has("unevaluatedProperties") || node.has("unevaluatedItems")) {
		annotating := c.annotating(node, base)
		return func(v any) bool { return annotating(v, &evaluated{}) }
	}
	built := c.plain(node, base)
	if c.dynamic && c.isResource(node, base) {
		return c.scoped(base, built)
	}
	return built
}

func (c *compiler) scoped(uri string, inner check) check {
	return func(v any) bool {
		c.scope = append(c.scope, uri)
		ok := inner(v)
		c.scope = c.scope[:len(c.scope)-1]
		return ok
	}
}

func and(parts []check) check {
	switch len(parts) {
	case 0:
		return always
	case 1:
		return parts[0]
	}
	return func(v any) bool {
		for _, part := range parts {
			if !part(v) {
				return false
			}
		}
		return true
	}
}

// typesOf is a schema's type list as written, one name as a list of one.
func typesOf(node *Object) ([]any, bool) {
	t, ok := node.Get("type")
	if !ok {
		return nil, false
	}
	if list, ok := t.(*Array); ok {
		return list.Items, true
	}
	return []any{t}, true
}

// plain is every keyword of node, not tracking annotations.
func (c *compiler) plain(node *Object, base string) check {
	var parts []check
	if types, ok := typesOf(node); ok {
		names := stringsOf(types)
		parts = append(parts, func(v any) bool {
			return slices.ContainsFunc(names, func(name string) bool { return hasType(v, name) })
		})
	}
	parts = c.stringKeywords(node, parts)
	parts = numberKeywords(node, parts)
	parts = c.objectKeywords(node, base, parts)
	parts = c.arrayKeywords(node, base, parts)
	return and(c.inPlace(node, base, parts))
}

func (c *compiler) checks(schemas []any, base string) []check {
	out := make([]check, len(schemas))
	for i, s := range schemas {
		out[i] = c.check(s, base)
	}
	return out
}

// inPlace adds the keywords that apply to the value itself, whatever its type.
func (c *compiler) inPlace(node *Object, base string, parts []check) []check {
	if values, ok := node.list("enum"); ok {
		parts = append(parts, func(v any) bool { return inEnum(values, v) })
	}
	if value, ok := node.Get("const"); ok {
		parts = append(parts, func(v any) bool { return deepEqual(v, value) })
	}
	if all, ok := node.list("allOf"); ok {
		parts = append(parts, c.checks(all, base)...)
	}
	if branches, ok := node.list("anyOf"); ok {
		checks := c.checks(branches, base)
		parts = append(parts, func(v any) bool {
			return slices.ContainsFunc(checks, func(branch check) bool { return branch(v) })
		})
	}
	if branches, ok := node.list("oneOf"); ok {
		checks := c.checks(branches, base)
		parts = append(parts, func(v any) bool {
			n := 0
			for _, branch := range checks {
				if branch(v) {
					if n++; n > 1 {
						return false
					}
				}
			}
			return n == 1
		})
	}
	if not, ok := node.Get("not"); ok {
		inner := c.check(not, base)
		parts = append(parts, func(v any) bool { return !inner(v) })
	}
	if cond, ok := node.Get("if"); ok && (node.has("then") || node.has("else")) {
		test, then, otherwise := c.check(cond, base), c.optional(node, "then", base), c.optional(node, "else", base)
		parts = append(parts, func(v any) bool {
			branch := otherwise
			if test(v) {
				branch = then
			}
			return branch == nil || branch(v)
		})
	}
	if ref, ok := node.text("$ref"); ok {
		parts = append(parts, c.ref(ref, base))
	}
	if ref, ok := node.text("$dynamicRef"); ok && !c.options.Draft7 {
		parts = append(parts, c.dynamicRef(ref, base))
	}
	return parts
}

// optional is the check of a schema-valued keyword, nil when it is absent.
func (c *compiler) optional(node *Object, key, base string) check {
	if s, ok := node.Get(key); ok {
		return c.check(s, base)
	}
	return nil
}

func inEnum(values []any, v any) bool {
	return slices.ContainsFunc(values, func(member any) bool { return deepEqual(member, v) })
}

func (c *compiler) ref(ref, base string) check {
	target := c.resolve(ref, base)
	inner := c.check(target.node, target.base)
	if c.dynamic && target.base != base {
		inner = c.scoped(target.base, inner)
	}
	return func(v any) bool {
		c.enter()
		ok := inner(v)
		c.leave()
		return ok
	}
}

func (c *compiler) dynamicRef(ref, base string) check {
	initial, name, ok := c.bookended(ref, base)
	if !ok {
		return c.ref(ref, base)
	}
	fallback := c.check(initial.node, initial.base)
	return func(v any) bool {
		target := fallback
		if node, base, ok := c.dynamicTarget(name); ok {
			target = c.check(node, base)
		}
		c.enter()
		passed := target(v)
		c.leave()
		return passed
	}
}

// bookended is the initial target and the anchor name of a $dynamicRef that
// resolves dynamically; ok is false for one that is a plain reference.
func (c *compiler) bookended(ref, base string) (initial resolved, name string, ok bool) {
	initial = c.resolve(ref, base)
	uri := resolveURI(ref, base)
	if doc := documentOf(uri); len(uri) > len(doc) {
		name = uri[len(doc)+1:]
	}
	node, isObject := initial.node.(*Object)
	if name == "" || strings.HasPrefix(name, "/") || !isObject {
		return initial, "", false
	}
	if anchor, _ := node.text("$dynamicAnchor"); anchor != name {
		return initial, "", false
	}
	if !c.dynamic {
		panic(failure{errRestart})
	}
	return initial, name, true
}

// dynamicTarget is the outermost schema of the dynamic scope with the anchor.
func (c *compiler) dynamicTarget(name string) (*Object, string, bool) {
	for _, uri := range c.scope {
		if node, ok := c.dynamicAnchors[uri+"#"+name]; ok {
			return node, c.baseOf[node], true
		}
	}
	return nil, "", false
}

func (c *compiler) format(node *Object) func(string) bool {
	name, _ := node.text("format")
	return c.options.Formats[name]
}

func (c *compiler) stringKeywords(node *Object, parts []check) []check {
	low, high := bounds(node, "minLength", "maxLength")
	var re *pattern
	if source, ok := node.text("pattern"); ok {
		re = c.pattern(source)
	}
	format := c.format(node)
	if low == 0 && math.IsInf(high, 1) && re == nil && format == nil {
		return parts
	}
	return append(parts, func(v any) bool {
		s, ok := v.(string)
		if !ok {
			return true
		}
		n := float64(utf8.RuneCountInString(s))
		return n >= low && n <= high && (re == nil || re.passes(s)) && (format == nil || format(s))
	})
}

// bounds are a pair of count keywords, 0 and +Inf when absent.
func bounds(node *Object, minimum, maximum string) (low, high float64) {
	low, _ = node.number(minimum)
	high, ok := node.number(maximum)
	if !ok {
		high = math.Inf(1)
	}
	return low, high
}

// numberLimit is one number keyword: whether a number passes it, and the text
// that says what it asks for.
type numberLimit struct {
	keyword, message string
	passes           func(v, limit float64) bool
}

var numberLimits = []numberLimit{
	{"minimum", "expected >= ", func(v, limit float64) bool { return v >= limit }},
	{"maximum", "expected <= ", func(v, limit float64) bool { return v <= limit }},
	{"exclusiveMinimum", "expected > ", func(v, limit float64) bool { return v > limit }},
	{"exclusiveMaximum", "expected < ", func(v, limit float64) bool { return v < limit }},
	{"multipleOf", "expected a multiple of ", isMultiple},
}

func numberKeywords(node *Object, parts []check) []check {
	for _, l := range numberLimits {
		if limit, ok := node.number(l.keyword); ok {
			parts = append(parts, func(v any) bool {
				f, ok := v.(float64)
				return !ok || l.passes(f, limit)
			})
		}
	}
	return parts
}

// isMultiple reports whether v is a multiple of d, exactly for decimals:
// 0.0075 / 0.0001 is 74.99999999999999 in floating point.
func isMultiple(v, d float64) bool {
	q := v / d
	if isInteger(q) {
		return true
	}
	if !isFinite(q) {
		return math.Mod(v, d) == 0
	}
	vc, ve := decimal(v)
	dc, de := decimal(d)
	if ve >= de {
		vc.Mul(vc, tenTo(ve-de))
	} else {
		dc.Mul(dc, tenTo(de-ve))
	}
	return dc.Sign() != 0 && vc.Mod(vc, dc).Sign() == 0
}

func tenTo(n int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil) }

// decimal is |x| as an integer times a power of ten.
func decimal(x float64) (*big.Int, int) {
	mantissa, exponent, _ := strings.Cut(jstext.NumberToString(math.Abs(x)), "e")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	n, _ := new(big.Int).SetString(whole+fraction, 10)
	e, _ := strconv.Atoi(exponent)
	return n, e - len(fraction)
}

func onObject(parts []check, inner func(o *Object) bool) []check {
	return append(parts, func(v any) bool {
		o, ok := v.(*Object)
		return !ok || inner(o)
	})
}

func onArray(parts []check, inner func(items []any) bool) []check {
	return append(parts, func(v any) bool {
		a, ok := v.(*Array)
		return !ok || inner(a.Items)
	})
}

// keyedCheck is the check of a property, or of a pattern's properties.
type keyedCheck struct {
	key     string
	pattern *pattern
	check   check
}

func (c *compiler) keyed(node *Object, key, base string) []keyedCheck {
	var out []keyedCheck
	for _, m := range node.members(key) {
		k := keyedCheck{key: m.key, check: c.check(m.value, base)}
		if key == "patternProperties" {
			k.pattern = c.pattern(m.key)
		}
		out = append(out, k)
	}
	return out
}

func (c *compiler) objectKeywords(node *Object, base string, parts []check) []check {
	properties := c.keyed(node, "properties", base)
	patterns := c.keyed(node, "patternProperties", base)
	additional := c.optional(node, "additionalProperties", base)
	required := node.strings("required")
	declared := node.object("properties")
	if len(properties) > 0 || len(required) > 0 {
		parts = onObject(parts, func(o *Object) bool {
			for _, k := range required {
				if !o.has(k) {
					return false
				}
			}
			for _, p := range properties {
				if v, ok := o.Get(p.key); ok && !p.check(v) {
					return false
				}
			}
			return true
		})
	}
	if len(patterns) > 0 || additional != nil {
		parts = onObject(parts, func(o *Object) bool {
			for _, k := range o.keys {
				matched := declared != nil && declared.has(k)
				for _, p := range patterns {
					if hit, enforced := p.pattern.match(k); hit || !enforced {
						matched = true
						if enforced && !p.check(o.values[k]) {
							return false
						}
					}
				}
				if !matched && additional != nil && !additional(o.values[k]) {
					return false
				}
			}
			return true
		})
	}
	if names := c.optional(node, "propertyNames", base); names != nil {
		parts = onObject(parts, func(o *Object) bool {
			return !slices.ContainsFunc(o.keys, func(k string) bool { return !names(k) })
		})
	}
	if low, high := bounds(node, "minProperties", "maxProperties"); low > 0 || !math.IsInf(high, 1) {
		parts = onObject(parts, func(o *Object) bool {
			n := float64(len(o.keys))
			return n >= low && n <= high
		})
	}
	for _, d := range c.dependencies(node) {
		if list, ok := d.value.(*Array); ok {
			needed := stringsOf(list.Items)
			parts = onObject(parts, func(o *Object) bool {
				return !o.has(d.key) || !slices.ContainsFunc(needed, func(k string) bool { return !o.has(k) })
			})
			continue
		}
		inner := c.check(d.value, base)
		parts = onObject(parts, func(o *Object) bool { return !o.has(d.key) || inner(o) })
	}
	return parts
}

// dependencies are the entries of dependentRequired, dependentSchemas and
// draft 7's dependencies: a list of required keys, or a schema.
func (c *compiler) dependencies(node *Object) []member {
	var out []member
	if !c.options.Draft7 {
		for _, m := range node.members("dependentRequired") {
			if _, ok := m.value.(*Array); ok {
				out = append(out, m)
			}
		}
	}
	out = append(out, node.members("dependencies")...)
	if !c.options.Draft7 {
		out = append(out, node.members("dependentSchemas")...)
	}
	return out
}

// itemSchemas are the schemas of an array's first items, by position, and of
// the items after them.
func (c *compiler) itemSchemas(node *Object) (prefix []any, rest any, hasRest bool) {
	if tuple, ok := node.list("items"); ok {
		rest, hasRest = node.Get("additionalItems")
		return tuple, rest, hasRest
	}
	if !c.options.Draft7 {
		prefix, _ = node.list("prefixItems")
	}
	rest, hasRest = node.Get("items")
	return prefix, rest, hasRest
}

func (c *compiler) arrayKeywords(node *Object, base string, parts []check) []check {
	prefixSchemas, restSchema, hasRest := c.itemSchemas(node)
	prefix := c.checks(prefixSchemas, base)
	var rest check
	if hasRest {
		rest = c.check(restSchema, base)
	}
	if len(prefix) > 0 || rest != nil {
		parts = onArray(parts, func(items []any) bool {
			for i, item := range items {
				if i < len(prefix) {
					if !prefix[i](item) {
						return false
					}
				} else if rest == nil {
					break
				} else if !rest(item) {
					return false
				}
			}
			return true
		})
	}
	if low, high := bounds(node, "minItems", "maxItems"); low > 0 || !math.IsInf(high, 1) {
		parts = onArray(parts, func(items []any) bool {
			n := float64(len(items))
			return n >= low && n <= high
		})
	}
	if contains := c.optional(node, "contains", base); contains != nil {
		low, high := c.containsBounds(node)
		parts = onArray(parts, func(items []any) bool { return containsPasses(contains, low, high, items) })
	}
	if node.values["uniqueItems"] == true {
		parts = onArray(parts, uniqueItems)
	}
	return parts
}

func (c *compiler) containsBounds(node *Object) (low, high float64) {
	low, high = 1, math.Inf(1)
	if c.options.Draft7 {
		return low, high
	}
	if n, ok := node.number("minContains"); ok {
		low = n
	}
	if n, ok := node.number("maxContains"); ok {
		high = n
	}
	return low, high
}

func containsPasses(contains check, low, high float64, items []any) bool {
	n := 0.0
	for _, item := range items {
		if contains(item) {
			if n++; n > high {
				return false
			}
		}
	}
	return n >= low
}

func uniqueItems(items []any) bool {
	for i := range items {
		for j := range i {
			if deepEqual(items[i], items[j]) {
				return false
			}
		}
	}
	return true
}
