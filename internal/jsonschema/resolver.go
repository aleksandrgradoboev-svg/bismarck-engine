package jsonschema

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// rootBase is the base URI the root schema is walked from; relative
// references of a schema without $id resolve against it.
const rootBase = "https://json-schema.invalid/root.json"

// resolved is a schema and the base URI its references resolve against.
type resolved struct {
	node any
	base string
}

// resolver resolves references in the root schema and the registered
// documents (pi's resolver.ts). The schema is indexed on the first reference
// or the first $id a walker meets.
type resolver struct {
	root    any
	options Options
	indexed bool
	// baseOf is the base URI each schema object was indexed under.
	baseOf map[*Object]string
	// dynamicAnchors are the $dynamicAnchor schemas by URI with fragment.
	dynamicAnchors map[string]*Object
	anchors        map[string]*Object
	registry       map[string]any
	resources      map[string]any
	// unresolved are the references that named nothing and resolved to false.
	unresolved map[string]bool
}

func newResolver(root any, options Options) *resolver {
	return &resolver{
		root: root, options: options,
		baseOf: map[*Object]string{}, dynamicAnchors: map[string]*Object{}, anchors: map[string]*Object{},
		registry: map[string]any{}, resources: map[string]any{}, unresolved: map[string]bool{},
	}
}

// baseFor is the base URI of node, whose parent has base: its $id changes it,
// unless draft 7 makes the $id inert. Once the schema is indexed it is the
// indexed base, since a caller's base may already include the $id.
func (r *resolver) baseFor(node *Object, base string) string {
	if b, ok := r.baseOf[node]; ok {
		return b
	}
	id, ok := node.text("$id")
	if !ok {
		return base
	}
	if !r.indexed {
		r.ensureIndexed()
		if b, ok := r.baseOf[node]; ok {
			return b
		}
	}
	if r.options.Draft7 {
		if _, isRef := node.text("$ref"); isRef || strings.HasPrefix(id, "#") {
			return base
		}
	}
	return documentOf(resolveURI(id, base))
}

func (r *resolver) ensureIndexed() {
	if r.indexed {
		return
	}
	r.indexed = true
	for uri, schema := range r.options.Schemas {
		r.registry[documentOf(resolveURI(uri, rootBase))] = schema
	}
	r.resources[rootBase] = r.root
	r.index(r.root, rootBase)
}

// resolve is the schema a reference names, with the base it compiles under.
// One that names nothing fails, or with RejectUnresolved is false, the schema
// no value passes.
func (r *resolver) resolve(ref, base string) resolved {
	r.ensureIndexed()
	target, err := r.find(ref, base)
	if err == nil {
		return target
	}
	if !r.options.RejectUnresolved {
		panic(failure{err})
	}
	r.unresolved[resolveURI(ref, base)] = true
	return resolved{false, base}
}

func (r *resolver) isUnresolved(ref, base string) bool { return r.unresolved[resolveURI(ref, base)] }

func (r *resolver) find(ref, base string) (resolved, error) {
	uri := resolveURI(ref, base)
	doc := documentOf(uri)
	fragment := ""
	if len(uri) > len(doc) {
		decoded, err := url.PathUnescape(uri[len(doc)+1:])
		if err != nil || !utf8.ValidString(decoded) {
			return resolved{}, fmt.Errorf("Unresolved $ref %s (URI malformed)", ref)
		}
		fragment = decoded
	}
	root, ok := r.resources[doc]
	if !ok {
		if root, ok = r.registry[doc]; !ok {
			return resolved{}, fmt.Errorf("Unresolved $ref %s (no schema registered for %s)", ref, doc)
		}
		r.resources[doc] = root
		r.index(root, doc)
	}
	if fragment == "" {
		return resolved{root, doc}, nil
	}
	if strings.HasPrefix(fragment, "/") {
		return r.pointer(root, doc, fragment)
	}
	target, ok := r.anchors[doc+"#"+fragment]
	if !ok {
		return resolved{}, fmt.Errorf("Unresolved $ref %s (no anchor %s in %s)", ref, fragment, doc)
	}
	return resolved{target, r.baseOf[target]}, nil
}

// isResource reports whether node is the root of the schema resource at base.
func (r *resolver) isResource(node *Object, base string) bool {
	r.ensureIndexed()
	return r.resources[base] == any(node)
}

// index walks only the keywords that hold subschemas: an $id inside enum,
// const or an unknown keyword names nothing.
func (r *resolver) index(schema any, base string) {
	node, ok := schema.(*Object)
	if !ok {
		return
	}
	if _, seen := r.baseOf[node]; seen {
		return
	}
	draft7 := r.options.Draft7
	// In draft 7 a $ref makes every sibling keyword, $id included, inert.
	_, isRef := node.text("$ref")
	refOnly := draft7 && isRef
	b := base
	if id, ok := node.text("$id"); ok && !refOnly {
		if draft7 && strings.HasPrefix(id, "#") {
			r.anchors[documentOf(b)+id] = node
		} else {
			uri := resolveURI(id, b)
			b = documentOf(uri)
			r.resources[b] = node
			if len(uri) > len(b)+1 {
				r.anchors[uri] = node
			}
		}
	}
	r.baseOf[node] = b
	if refOnly {
		return
	}
	if !draft7 {
		if a, ok := node.text("$anchor"); ok {
			r.anchors[b+"#"+a] = node
		}
		if a, ok := node.text("$dynamicAnchor"); ok {
			r.anchors[b+"#"+a] = node
			r.dynamicAnchors[b+"#"+a] = node
		}
	}
	for _, key := range schemaKeywords {
		r.index(node.values[key], b)
	}
	for _, key := range mapKeywords {
		for _, m := range node.members(key) {
			r.index(m.value, b)
		}
	}
	for _, key := range arrayKeywords {
		list, _ := node.list(key)
		for _, s := range list {
			r.index(s, b)
		}
	}
}

func (r *resolver) pointer(root any, base, fragment string) (resolved, error) {
	node, b := root, base
	for _, raw := range strings.Split(fragment, "/")[1:] {
		key := unescapePointer(raw)
		found := false
		switch n := node.(type) {
		case *Object:
			node, found = n.Get(key)
		case *Array:
			if i, ok := jstext.ArrayIndexKey(key); ok && uint64(i) < uint64(len(n.Items)) {
				node, found = n.Items[i], true
			}
		}
		if !found {
			return resolved{}, fmt.Errorf("Unresolved $ref #%s in %s", fragment, base)
		}
		if o, ok := node.(*Object); ok {
			if indexed, ok := r.baseOf[o]; ok {
				b = indexed
			}
		}
	}
	return resolved{node, b}, nil
}

var (
	schemaKeywords = []string{
		"additionalProperties", "propertyNames", "contains", "not", "if", "then", "else",
		"unevaluatedProperties", "unevaluatedItems", "additionalItems", "contentSchema", "items",
	}
	mapKeywords   = []string{"properties", "patternProperties", "$defs", "definitions", "dependentSchemas", "dependencies"}
	arrayKeywords = []string{"allOf", "anyOf", "oneOf", "prefixItems", "items"}
)

func unescapePointer(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~1", "/"), "~0", "~")
}

func escapePointer(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}

func pointerTo(path, key string) string { return path + "/" + escapePointer(key) }

func pointerAt(path string, index int) string { return path + "/" + strconv.Itoa(index) }

// resolveURI is ref resolved against base. URNs and other bases that take no
// relative reference take fragment-only ones.
func resolveURI(ref, base string) string {
	if strings.HasPrefix(ref, "#") {
		return documentOf(base) + ref
	}
	b, err := url.Parse(base)
	if err != nil {
		return ref
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	if !u.IsAbs() {
		if b.Opaque != "" || !b.IsAbs() {
			return ref
		}
		u = b.ResolveReference(u)
	} else if u.Opaque == "" {
		u = u.ResolveReference(&url.URL{Path: u.Path, RawPath: u.RawPath, RawQuery: u.RawQuery, Fragment: u.Fragment, RawFragment: u.RawFragment})
	}
	u.Host = strings.ToLower(u.Host)
	if u.Path == "" && specialPort(u.Scheme) != "" {
		u.Path = "/"
	}
	return u.String()
}

// documentOf is uri without its fragment.
func documentOf(uri string) string {
	doc, _, _ := strings.Cut(uri, "#")
	return doc
}
