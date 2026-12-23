package jsonschema

import "slices"

// evaluated is what a schema evaluated, for unevaluatedProperties and
// unevaluatedItems (pi's annotations.ts): property names or all of them, the
// evaluated item prefix or all items, and the items contains matched.
type evaluated struct {
	props    map[string]bool
	allProps bool
	items    int
	allItems bool
	indexes  map[int]bool
}

func (e *evaluated) addProp(key string) {
	if e.props == nil {
		e.props = map[string]bool{}
	}
	e.props[key] = true
}

func (e *evaluated) addIndex(i int) {
	if e.indexes == nil {
		e.indexes = map[int]bool{}
	}
	e.indexes[i] = true
}

func (e *evaluated) merge(other *evaluated) {
	for k := range other.props {
		e.addProp(k)
	}
	for i := range other.indexes {
		e.addIndex(i)
	}
	e.allProps = e.allProps || other.allProps
	e.allItems = e.allItems || other.allItems
	e.items = max(e.items, other.items)
}

// annotatingCheck is a check that records what it evaluated when it passes.
type annotatingCheck func(v any, e *evaluated) bool

// annotatingKeywords are the keywords an annotating check handles itself;
// every other keyword compiles into its plain part.
var annotatingKeywords = []string{
	"properties", "patternProperties", "additionalProperties", "prefixItems", "items", "additionalItems",
	"contains", "minContains", "maxContains", "allOf", "anyOf", "oneOf", "if", "then", "else", "$ref",
	"$dynamicRef", "dependentSchemas", "unevaluatedProperties", "unevaluatedItems",
}

// annotating is the annotating check of a schema evaluated in place, only
// below unevaluatedProperties and unevaluatedItems.
func (c *compiler) annotating(schema any, base string) annotatingCheck {
	if accept, ok := schema.(bool); ok {
		return func(any, *evaluated) bool { return accept }
	}
	node, ok := schema.(*Object)
	if !ok {
		panic(badSchema(schema))
	}
	if cached, ok := c.annotations[node]; ok {
		return cached
	}
	var built annotatingCheck
	c.annotations[node] = func(v any, e *evaluated) bool { return built(v, e) }
	defer func() {
		if built == nil {
			delete(c.annotations, node)
		}
	}()
	built = c.buildAnnotating(node, c.baseFor(node, base))
	c.annotations[node] = built
	return built
}

func (c *compiler) buildAnnotating(node *Object, base string) annotatingCheck {
	rest := NewObject(len(node.keys))
	for _, k := range node.keys {
		if !slices.Contains(annotatingKeywords, k) {
			rest.Set(k, node.values[k])
		}
	}
	plain := c.plain(rest, base)
	parts := c.annotatingParts(node, base)
	all := func(v any, e *evaluated) bool {
		if !plain(v) {
			return false
		}
		for _, part := range parts {
			if !part(v, e) {
				return false
			}
		}
		return true
	}
	own := all
	if node.has("unevaluatedProperties") || node.has("unevaluatedItems") {
		// unevaluated* sees only the annotations of its own schema, never
		// those of its siblings in the parent.
		own = func(v any, e *evaluated) bool {
			var inner evaluated
			if !all(v, &inner) {
				return false
			}
			e.merge(&inner)
			return true
		}
	}
	if c.dynamic && c.isResource(node, base) {
		return c.scopedAnnotating(base, own)
	}
	return own
}

func (c *compiler) scopedAnnotating(uri string, inner annotatingCheck) annotatingCheck {
	return func(v any, e *evaluated) bool {
		c.scope = append(c.scope, uri)
		ok := inner(v, e)
		c.scope = c.scope[:len(c.scope)-1]
		return ok
	}
}

func (c *compiler) annotatingAll(schemas []any, base string) []annotatingCheck {
	out := make([]annotatingCheck, len(schemas))
	for i, s := range schemas {
		out[i] = c.annotating(s, base)
	}
	return out
}

func (c *compiler) annotatingOptional(node *Object, key, base string) annotatingCheck {
	if s, ok := node.Get(key); ok {
		return c.annotating(s, base)
	}
	return nil
}

func (c *compiler) annotatingParts(node *Object, base string) []annotatingCheck {
	var parts []annotatingCheck
	if node.has("properties") || node.has("patternProperties") || node.has("additionalProperties") {
		parts = append(parts, c.annotateObject(node, base))
	}
	if node.has("prefixItems") || node.has("items") || node.has("contains") {
		parts = append(parts, c.annotateArray(node, base))
	}
	if all, ok := node.list("allOf"); ok {
		parts = append(parts, c.annotatingAll(all, base)...)
	}
	if branches, ok := node.list("anyOf"); ok {
		parts = append(parts, annotateAny(c.annotatingAll(branches, base), false))
	}
	if branches, ok := node.list("oneOf"); ok {
		parts = append(parts, annotateAny(c.annotatingAll(branches, base), true))
	}
	if cond, ok := node.Get("if"); ok {
		test := c.annotating(cond, base)
		then, otherwise := c.annotatingOptional(node, "then", base), c.annotatingOptional(node, "else", base)
		parts = append(parts, func(v any, e *evaluated) bool {
			var inner evaluated
			if test(v, &inner) {
				e.merge(&inner)
				return then == nil || then(v, e)
			}
			return otherwise == nil || otherwise(v, e)
		})
	}
	if ref, ok := node.text("$ref"); ok {
		parts = append(parts, c.annotatingRef(ref, base))
	}
	if ref, ok := node.text("$dynamicRef"); ok {
		parts = append(parts, c.annotatingDynamicRef(ref, base))
	}
	for _, m := range node.members("dependentSchemas") {
		inner := c.annotating(m.value, base)
		parts = append(parts, func(v any, e *evaluated) bool {
			o, ok := v.(*Object)
			return !ok || !o.has(m.key) || inner(v, e)
		})
	}
	if inner := c.optional(node, "unevaluatedProperties", base); inner != nil {
		parts = append(parts, func(v any, e *evaluated) bool {
			o, ok := v.(*Object)
			if !ok || e.allProps {
				return true
			}
			for _, k := range o.keys {
				if !e.props[k] && !inner(o.values[k]) {
					return false
				}
			}
			e.allProps = true
			return true
		})
	}
	if inner := c.optional(node, "unevaluatedItems", base); inner != nil {
		parts = append(parts, func(v any, e *evaluated) bool {
			a, ok := v.(*Array)
			if !ok || e.allItems {
				return true
			}
			for i := e.items; i < len(a.Items); i++ {
				if !e.indexes[i] && !inner(a.Items[i]) {
					return false
				}
			}
			e.allItems = true
			return true
		})
	}
	return parts
}

func (c *compiler) annotateObject(node *Object, base string) annotatingCheck {
	properties := c.keyed(node, "properties", base)
	patterns := c.keyed(node, "patternProperties", base)
	additional := c.optional(node, "additionalProperties", base)
	declared := node.object("properties")
	return func(v any, e *evaluated) bool {
		o, ok := v.(*Object)
		if !ok {
			return true
		}
		var seen []string
		for _, p := range properties {
			if v, ok := o.Get(p.key); ok {
				if !p.check(v) {
					return false
				}
				seen = append(seen, p.key)
			}
		}
		for _, k := range o.keys {
			matched := declared != nil && declared.has(k)
			for _, p := range patterns {
				if hit, enforced := p.pattern.match(k); hit || !enforced {
					if enforced && !p.check(o.values[k]) {
						return false
					}
					matched = true
					seen = append(seen, k)
				}
			}
			if !matched && additional != nil {
				if !additional(o.values[k]) {
					return false
				}
				seen = append(seen, k)
			}
		}
		for _, k := range seen {
			e.addProp(k)
		}
		return true
	}
}

func (c *compiler) annotateArray(node *Object, base string) annotatingCheck {
	prefixSchemas, restSchema, hasRest := c.itemSchemas(node)
	prefix := c.checks(prefixSchemas, base)
	var rest check
	if hasRest {
		rest = c.check(restSchema, base)
	}
	contains := c.optional(node, "contains", base)
	low, high := c.containsBounds(node)
	return func(v any, e *evaluated) bool {
		a, ok := v.(*Array)
		if !ok {
			return true
		}
		m := min(len(a.Items), len(prefix))
		for i := range m {
			if !prefix[i](a.Items[i]) {
				return false
			}
		}
		if rest != nil {
			for _, item := range a.Items[m:] {
				if !rest(item) {
					return false
				}
			}
			e.allItems = true
		}
		e.items = max(e.items, m)
		if contains != nil {
			n := 0.0
			for i, item := range a.Items {
				if contains(item) {
					n++
					e.addIndex(i)
				}
			}
			return n >= low && n <= high
		}
		return true
	}
}

// annotateAny is anyOf, or oneOf: every passing branch contributes its
// annotations.
func annotateAny(branches []annotatingCheck, exactlyOne bool) annotatingCheck {
	return func(v any, e *evaluated) bool {
		n := 0
		for _, branch := range branches {
			var inner evaluated
			if branch(v, &inner) {
				n++
				e.merge(&inner)
			}
		}
		return n == 1 || (n > 1 && !exactlyOne)
	}
}

func (c *compiler) annotatingRef(ref, base string) annotatingCheck {
	target := c.resolve(ref, base)
	inner := c.annotating(target.node, target.base)
	if c.dynamic && target.base != base {
		inner = c.scopedAnnotating(target.base, inner)
	}
	return func(v any, e *evaluated) bool {
		c.enter()
		ok := inner(v, e)
		c.leave()
		return ok
	}
}

func (c *compiler) annotatingDynamicRef(ref, base string) annotatingCheck {
	initial, name, ok := c.bookended(ref, base)
	if !ok {
		return c.annotatingRef(ref, base)
	}
	fallback := c.annotating(initial.node, initial.base)
	return func(v any, e *evaluated) bool {
		target := fallback
		if node, base, ok := c.dynamicTarget(name); ok {
			target = c.annotating(node, base)
		}
		c.enter()
		passed := target(v, e)
		c.leave()
		return passed
	}
}
