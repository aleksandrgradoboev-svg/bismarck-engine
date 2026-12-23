package codemode

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// api()'s answers: one line per type, parameter notes as /* ... */ comments,
// the first sentence of a description in lists and the whole description when a
// tool is asked for by name. A namespace too large to show whole is shown as an
// index of its tool names.

const (
	// apiSearchLimit is how many results an api() search gives unless it says
	// limit.
	apiSearchLimit = 6
	// fullSearchHits: search results after this many are one line each.
	fullSearchHits = 2
	// namespaceBudget: a namespace whose signatures are longer than this many
	// characters is shown as an index of its tool names.
	namespaceBudget = 6000
	// instructionsChars: longer namespace instructions are not shown.
	instructionsChars = 400
	// hitDescriptionChars: a search hit's description up to this many
	// characters is shown whole.
	hitDescriptionChars = 600
	// noteChars bounds a parameter note in a summary.
	noteChars = 120
	// outlineDepth is the levels of an output type a summary shows before {…}.
	outlineDepth = 2
)

// answerAPI is api(...args): each argument is a namespace (its signatures, or
// an index of its tools when large), a tool by name (its whole documentation),
// { query, namespace?, limit? } (a search), { namespace } (the namespace), or a
// string that names nothing (a search for it). Names may be written in any
// spelling (looseName).
func answerAPI(catalog DiscoveryCatalog, args []any) (any, error) {
	a := newAnswer(catalog)
	for _, arg := range args {
		if object, ok := arg.(map[string]any); ok {
			query, _ := object["query"].(string)
			query = jstext.Trim(query)
			namespace, hasNamespace := object["namespace"].(string)
			limit := apiSearchLimit
			if n, ok := object["limit"].(json.Number); ok && jstext.Number(n) > 0 {
				limit = clampLimit(math.Ceil(jstext.Number(n)))
			}
			switch {
			case query != "" && hasNamespace:
				a.search(query, &namespace, limit)
			case query != "":
				a.search(query, nil, limit)
			case hasNamespace:
				a.namespace(namespace)
			default:
				a.line("// api() takes tool and namespace names, { query, namespace?, limit? } and { namespace }")
			}
			continue
		}
		name, ok := jstext.ToString(arg)
		if !ok {
			return nil, errors.New("Cannot convert object to primitive value")
		}
		if namespaces := findNamespaces(catalog, name); len(namespaces) > 0 {
			for _, namespace := range namespaces {
				a.namespaceView(namespace)
			}
			continue
		}
		if tools := findTools(catalog, name); len(tools) > 0 {
			a.tools(tools)
			continue
		}
		a.line(`// no namespace or tool named "` + name + `"; searching instead`)
		a.search(name, nil, apiSearchLimit)
	}
	return a.text(), nil
}

// detail is how much of a tool a signature shows. detailSummary: the first
// sentence and short notes, outputs outlined. detailHit: a summary with the
// whole description when it is short, since models act on a search hit without
// asking for more.
type detail int

const (
	detailSummary detail = iota
	detailHit
	detailFull
)

// answer is one api() answer: its blocks, the namespace headers already shown,
// and the named types it declares.
type answer struct {
	catalog DiscoveryCatalog
	blocks  []string
	headers map[string]bool
	types   typeWriter
}

func newAnswer(catalog DiscoveryCatalog) *answer {
	return &answer{catalog: catalog, headers: map[string]bool{}, types: typeWriter{named: map[string]namedType{}}}
}

func (a *answer) line(text string) { a.blocks = append(a.blocks, text) }

func (a *answer) namespace(name string) {
	namespaces := findNamespaces(a.catalog, name)
	if len(namespaces) == 0 {
		a.line(`// no namespace named "` + name + `"`)
	}
	for _, namespace := range namespaces {
		a.namespaceView(namespace)
	}
}

// joinLines joins the texts that are not empty.
func joinLines(texts ...string) string {
	return strings.Join(slices.DeleteFunc(texts, func(text string) bool { return text == "" }), "\n")
}

// namespaceView is a namespace: whole documentation when it fits the budget,
// else its signatures, else an index of its tools.
func (a *answer) namespaceView(namespace DiscoveryNamespace) {
	if a.fitting(namespace, detailFull) || a.fitting(namespace, detailSummary) {
		return
	}
	tools := a.catalog.toolsOf(namespace.Name)
	prefix := namespace.Name + "__"
	names := make([]string, len(tools))
	// Spelled out, since models read `api("x", ...)` as a namespace followed by
	// a tool, or by arguments.
	called := ", called as tools." + Identifier(prefix) + "<name>(args)"
	for i, tool := range tools {
		local, ok := strings.CutPrefix(tool.Name, prefix)
		if !ok {
			called = ""
		}
		names[i] = local
	}
	examples := make([]string, min(len(names), 2))
	for i := range examples {
		examples[i] = stringify(names[i])
	}
	a.line(joinLines(
		a.header(namespace.Name),
		fmt.Sprintf(`// %d tools%s. Signatures, several names at once: api(%s); search: api({ query: "what you want to do", namespace: "%s" }).`,
			len(tools), called, strings.Join(examples, ", "), namespace.Name),
		strings.Join(names, ", "),
	))
}

// fitting adds the namespace's tools at the detail when they fit the budget,
// and reports whether they did.
func (a *answer) fitting(namespace DiscoveryNamespace, d detail) bool {
	types := a.types.fork()
	shown := a.headers[namespace.Name]
	texts := []string{a.header(namespace.Name)}
	for _, tool := range a.catalog.toolsOf(namespace.Name) {
		texts = append(texts, signature(tool, d, &types))
	}
	text := joinLines(texts...)
	if jstext.UTF16Len(text) > namespaceBudget {
		if !shown {
			delete(a.headers, namespace.Name)
		}
		return false
	}
	a.types = types
	a.line(text)
	return true
}

// tools are tools asked for by name, with their whole documentation, under
// their namespaces' headers.
func (a *answer) tools(tools []DiscoveryTool) {
	var texts []string
	for _, tool := range tools {
		texts = append(texts, a.header(tool.Namespace), signature(tool, detailFull, &a.types))
	}
	a.line(joinLines(texts...))
}

// search is the best matches: the first few as signatures, the rest one line
// each. Within namespaces small enough to show whole, it is the namespaces with
// their whole documentation instead: as cheap, and a first sentence can leave
// out what a call must get right.
func (a *answer) search(query string, namespace *string, limit int) {
	var within []DiscoveryNamespace
	where := ""
	if namespace != nil {
		within = findNamespaces(a.catalog, *namespace)
		if len(within) == 0 {
			a.line(`// no namespace named "` + *namespace + `"`)
			return
		}
		where = " in " + *namespace
		probe := newAnswer(a.catalog)
		if !slices.ContainsFunc(within, func(n DiscoveryNamespace) bool { return !probe.fitting(n, detailFull) }) {
			// Types this answer has already declared under the same titles can
			// make a namespace longer than alone; pi then leaves it out.
			for _, candidate := range within {
				a.namespaceView(candidate)
			}
			return
		}
	}
	found := SearchCatalog(a.catalog, query, limit, within)
	if len(found) == 0 {
		a.line(`// nothing matches "` + query + `"` + where)
		a.unsearched(within)
		return
	}
	lines := []string{`// best matches for "` + query + `"` + where}
	for i, tool := range found {
		if i >= fullSearchHits {
			lines = append(lines, brief(tool))
			continue
		}
		if header := a.header(tool.Namespace); header != "" {
			lines = append(lines, header)
		}
		lines = append(lines, signature(tool, detailHit, &a.types))
	}
	if len(found) > fullSearchHits {
		lines = append(lines, `// full signatures: api("<name>")`)
	}
	a.line(strings.Join(lines, "\n"))
	a.unsearched(within)
}

// unsearched says which connecting namespaces a search could not search, among
// within or, when it is nil, all.
func (a *answer) unsearched(within []DiscoveryNamespace) {
	if within == nil {
		within = a.catalog.Namespaces
	}
	var connecting []string
	for _, namespace := range within {
		if a.catalog.isConnecting(namespace) {
			connecting = append(connecting, namespace.Name)
		}
	}
	if len(connecting) > 0 {
		a.line("// not searched, still connecting: " + strings.Join(connecting, ", ") + "; look again in a later script, or call a tool by name")
	}
}

// header is "// <namespace>" and its instructions, the first time the answer
// mentions the namespace; else empty. Long instructions are left to
// describeNamespace().
func (a *answer) header(name string) string {
	if name == "" || a.headers[name] {
		return ""
	}
	a.headers[name] = true
	title := "// " + name
	i := slices.IndexFunc(a.catalog.Namespaces, func(n DiscoveryNamespace) bool { return n.Name == name })
	if i < 0 {
		return title
	}
	namespace := a.catalog.Namespaces[i]
	if a.catalog.isConnecting(namespace) {
		title += " (" + pendingNote + ")"
	}
	text := collapseSpace(namespace.Instructions)
	switch {
	case text == "":
		return title
	case jstext.UTF16Len(text) > instructionsChars:
		return title + ` (instructions: describeNamespace("` + name + `"))`
	}
	return title + "\n// " + commentText(text)
}

func (a *answer) text() string {
	return strings.Join(append(a.types.declarations(), a.blocks...), "\n\n")
}

// signature is a tool as api() shows it: its description as comments, then
// "tools.<id>(args: T): Promise<R>;". A summary shows the description's first
// sentence, marked "…" when there is more, and outputs two levels deep; a hit
// shows a short description whole.
func signature(tool DiscoveryTool, d detail, types *typeWriter) string {
	description := jstext.Trim(tool.Description)
	var lines []string
	if d == detailFull || (d == detailHit && jstext.UTF16Len(description) <= hitDescriptionChars) {
		lines = crlfSplit.Split(description, -1)
	} else {
		first := firstSentence(description)
		if len(first) < len(description) {
			first += " …"
		}
		lines = []string{first}
	}
	var out []string
	for _, line := range lines {
		if jstext.Trim(line) != "" {
			out = append(out, "// "+commentText(line))
		}
	}
	input, output := "unknown", "unknown"
	if schema, ok := parseOrdered(tool.InputSchema); ok {
		notes := notesShort
		if d == detailFull {
			notes = notesWhole
		}
		input = types.render(schema, notes, math.MaxInt)
	}
	if schema, ok := parseOrdered(tool.OutputSchema); ok {
		if d == detailFull {
			output = types.render(schema, notesWhole, math.MaxInt)
		} else {
			output = types.render(schema, notesNone, outlineDepth)
		}
	}
	return strings.Join(append(out, "tools."+Identifier(tool.Name)+"(args: "+input+"): Promise<"+output+">;"), "\n")
}

// brief is a search hit past the first few: "name(a, b?) — summary".
func brief(tool DiscoveryTool) string {
	value, _ := parseOrdered(tool.InputSchema)
	schema, _ := value.(*schemaObject)
	required := stringSet(schema.get("required"))
	var params []string
	if properties, ok := schema.get("properties").(*schemaObject); ok {
		for _, name := range properties.keys {
			if !required[name] {
				name += "?"
			}
			params = append(params, name)
		}
	}
	return Identifier(tool.Name) + "(" + strings.Join(params, ", ") + ") — " + firstSentence(jstext.Trim(tool.Description))
}

// firstSentence is text up to the first period followed by whitespace, or its
// first line.
func firstSentence(text string) string {
	for i, r := range text {
		if r == '\n' {
			return jstext.Trim(text[:i])
		}
		if r == '.' {
			next, size := utf8.DecodeRuneInString(text[i+1:])
			if size == 0 || jstext.IsWhitespace(next) {
				return jstext.Trim(text[:i+1])
			}
		}
	}
	return jstext.Trim(text)
}

// commentText is text that cannot end a comment it is put in.
func commentText(text string) string { return strings.ReplaceAll(text, "*/", `*\/`) }

// notes is how property descriptions are shown.
type notes int

const (
	notesNone notes = iota
	notesShort
	notesWhole
)

// namedType is a titled type declared in an answer, with the notes it was drawn
// with.
type namedType struct {
	schema *schemaObject
	notes  notes
	text   string
}

// typeWriter renders schemas as one-line TypeScript types for one answer. A
// nested object schema with a title is declared once per answer as
// "type <Title> = {...}" and named where it is used; a different schema under a
// title already declared is written out.
//
// pi tells schemas apart by object identity. Schemas come as JSON here, so the
// same schema in two tools is two values; one that is drawn as the declared text
// counts as the same.
type typeWriter struct {
	order []string
	named map[string]namedType
}

// fork is a copy whose declarations can be kept or dropped.
func (w *typeWriter) fork() typeWriter {
	return typeWriter{order: slices.Clone(w.order), named: maps.Clone(w.named)}
}

func (w *typeWriter) declarations() []string {
	out := make([]string, len(w.order))
	for i, name := range w.order {
		out[i] = "type " + name + " = " + w.named[name].text + ";"
	}
	return out
}

// typeContext is one schema being rendered.
type typeContext struct {
	root any
	// resolving are the references being expanded on the current path, to stop
	// at recursive types.
	resolving  map[string]bool
	expansions int
	notes      notes
	// depthLimit is the object levels shown before {…}.
	depthLimit int
}

func (w *typeWriter) render(schema any, n notes, depthLimit int) string {
	return w.typeOf(schema, 0, &typeContext{root: schema, resolving: map[string]bool{}, notes: n, depthLimit: depthLimit})
}

func (w *typeWriter) typesOf(schemas []any, depth int, ctx *typeContext) []string {
	out := make([]string, len(schemas))
	for i, schema := range schemas {
		out[i] = w.typeOf(schema, depth, ctx)
	}
	return out
}

func (w *typeWriter) typeOf(value any, depth int, ctx *typeContext) string {
	if value == false {
		return "never"
	}
	schema, ok := value.(*schemaObject)
	if !ok {
		return "unknown"
	}
	if ref, ok := schema.get("$ref").(string); ok {
		return w.reference(ref, depth, ctx)
	}
	if schema.has("const") {
		return stringifyOrdered(schema.get("const"))
	}
	if enum, ok := schema.get("enum").([]any); ok {
		types := make([]string, len(enum))
		for i, value := range enum {
			types[i] = stringifyOrdered(value)
		}
		return union(types)
	}
	variants, ok := schema.get("anyOf").([]any)
	if !ok {
		variants, ok = schema.get("oneOf").([]any)
	}
	if ok {
		return union(w.typesOf(variants, depth, ctx))
	}
	if allOf, ok := schema.get("allOf").([]any); ok {
		var parts []string
		for _, part := range w.typesOf(allOf, depth, ctx) {
			if part == "unknown" {
				continue
			}
			if strings.Contains(part, " | ") {
				part = "(" + part + ")"
			}
			parts = append(parts, part)
		}
		if len(parts) == 0 {
			return "unknown"
		}
		return strings.Join(parts, " & ")
	}
	if !schema.has("type") {
		_, hasProperties := schema.get("properties").(*schemaObject)
		switch {
		case hasProperties || schema.has("additionalProperties"):
			return w.object(schema, depth, ctx)
		case schema.has("items"):
			return w.array(schema, depth, ctx)
		}
		return "unknown"
	}
	if list, ok := schema.get("type").([]any); ok {
		types := make([]string, len(list))
		for i, entry := range list {
			types[i] = w.typeOf(schema.with("type", entry), depth, ctx)
		}
		return union(types)
	}
	switch schema.get("type") {
	case "string":
		return "string"
	case "number", "integer":
		return "number"
	case "boolean":
		return "boolean"
	case "null":
		return "null"
	case "array":
		return w.array(schema, depth, ctx)
	case "object":
		return w.object(schema, depth, ctx)
	}
	return "unknown"
}

func (w *typeWriter) array(schema *schemaObject, depth int, ctx *typeContext) string {
	// A list of items (a tuple) is no schema and renders as unknown.
	item := w.typeOf(schema.get("items"), depth, ctx)
	if isCompoundType(item) {
		return "(" + item + ")[]"
	}
	return item + "[]"
}

func (w *typeWriter) reference(ref string, depth int, ctx *typeContext) string {
	if ctx.resolving[ref] || ctx.expansions >= maxRefExpansions {
		return "unknown"
	}
	target, ok := resolveOrderedRef(ref, ctx.root)
	if !ok {
		return "unknown"
	}
	ctx.expansions++
	ctx.resolving[ref] = true
	defer delete(ctx.resolving, ref)
	return w.typeOf(target, depth, ctx)
}

func (w *typeWriter) object(schema *schemaObject, depth int, ctx *typeContext) string {
	properties, hasProperties := schema.get("properties").(*schemaObject)
	if !hasProperties || len(properties.keys) == 0 {
		additional := schema.get("additionalProperties")
		if values, ok := additional.(*schemaObject); ok {
			return "Record<string, " + w.typeOf(values, depth+1, ctx) + ">"
		}
		if hasProperties && additional != true {
			return "{}"
		}
		return "object"
	}
	if depth >= ctx.depthLimit {
		return "{…}"
	}
	// A titled type is declared once, drawn whole; an outline cuts it at a
	// depth that depends on where it is used, and a use with other notes than
	// its declaration's is written out, so no use shows another's detail.
	title, _ := schema.get("title").(string)
	if depth == 0 || ctx.depthLimit != math.MaxInt || !identifierRE.MatchString(title) {
		title = ""
	}
	declared, isDeclared := w.named[title]
	if isDeclared && declared.schema == schema && declared.notes == ctx.notes {
		return title
	}
	required := stringSet(schema.get("required"))
	members := make([]string, len(properties.keys))
	for i, name := range properties.keys {
		optional := "?"
		if required[name] {
			optional = ""
		}
		property := properties.values[name]
		members[i] = propertyKey(name) + optional + ": " + w.typeOf(property, depth+1, ctx) + propertyNote(property, ctx.notes)
	}
	text := "{ " + strings.Join(members, "; ") + " }"
	// Read again: a member may have declared this title.
	declared, isDeclared = w.named[title]
	switch {
	case title == "":
		return text
	case !isDeclared:
		w.order = append(w.order, title)
		w.named[title] = namedType{schema, ctx.notes, text}
		return title
	case declared.notes == ctx.notes && declared.text == text:
		return title
	}
	return text
}

// propertyNote is a property's description as " /* note */", cut to noteChars
// in summaries.
func propertyNote(property any, n notes) string {
	schema, _ := property.(*schemaObject)
	description, ok := schema.get("description").(string)
	if n == notesNone || !ok {
		return ""
	}
	text := strings.TrimSuffix(collapseSpace(description), ".")
	if text == "" {
		return ""
	}
	if n == notesShort && jstext.UTF16Len(text) > noteChars {
		text = jstext.TrimEnd(jstext.SliceHead(text, noteChars-1)) + "…"
	}
	return " /* " + commentText(text) + " */"
}

// isCompoundType reports whether a rendered type is a union or intersection at
// its top level, outside brackets and string literals.
func isCompoundType(t string) bool {
	depth := 0
	for i := 0; i < len(t); i++ {
		switch t[i] {
		case '"':
			for i++; i < len(t) && t[i] != '"'; i++ {
				if t[i] == '\\' {
					i++
				}
			}
		case '{', '(', '[', '<':
			depth++
		case '}', ')', ']', '>':
			depth--
		case '|', '&':
			if depth == 0 {
				return true
			}
		}
	}
	return false
}
