package codemode

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// Tool discovery for code mode hosts (pi's discovery.ts): what the model is
// told up front (the tool's description and the codemode prompt section
// listing namespaces), and the answers of the discovery globals and of a
// host's tool search over one catalog of tools and namespaces. api(...) is the
// one scripts are told about; searchTools(), describeTool() and
// describeNamespace() keep answering for scripts written against them.
//
// api() answers in compact TypeScript (discoveryapi.go).

// DiscoveryTool is a tool in a DiscoveryCatalog: its declaration and the name
// of its namespace, empty without one.
type DiscoveryTool struct {
	Name         string
	Description  string
	InputSchema  json.RawMessage
	OutputSchema json.RawMessage
	Namespace    string
}

func (t DiscoveryTool) sample() string {
	return RenderToolSample(Tool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema, OutputSchema: t.OutputSchema}, 0)
}

// DiscoveryNamespace is a namespace in a DiscoveryCatalog.
type DiscoveryNamespace struct {
	Name         string
	Description  string
	Instructions string
	// Aliases are other names scripts may look it up by.
	Aliases []string
	// Pending: its tools may still arrive (an MCP server connecting), so a
	// script may call them before they are listed
	// (ExecuteOptions.PendingNamespaces); while the catalog has none of them,
	// it is listed as connecting.
	Pending bool
}

func (n DiscoveryNamespace) names() []string { return append([]string{n.Name}, n.Aliases...) }

// DiscoveryCatalog is what the discovery globals answer from: the tools a
// script can call and the namespaces they belong to.
type DiscoveryCatalog struct {
	Tools      []DiscoveryTool
	Namespaces []DiscoveryNamespace
}

// toolsOf are the namespace's tools.
func (c DiscoveryCatalog) toolsOf(namespace string) []DiscoveryTool {
	var out []DiscoveryTool
	for _, tool := range c.Tools {
		if tool.Namespace != "" && tool.Namespace == namespace {
			out = append(out, tool)
		}
	}
	return out
}

// isConnecting reports whether a namespace shows as connecting: it is pending
// and none of its tools are there yet.
func (c DiscoveryCatalog) isConnecting(namespace DiscoveryNamespace) bool {
	return namespace.Pending && len(c.toolsOf(namespace.Name)) == 0
}

// DiscoveryGlobals are the globals Discover answers, which a host registers
// with Tool.Spread set.
var DiscoveryGlobals = []string{"api", "searchTools", "describeTool", "describeNamespace"}

// defaultSearchLimit is how many results searchTools() gives unless it says
// limit.
const defaultSearchLimit = 8

// CodemodeDescription is the code mode tool's description, the same for every
// conversation: the script environment and api(). Hosts append their extras (a
// docs path) and list the tools in the codemode prompt section
// (CodemodeSection).
const CodemodeDescription = "Run JavaScript in a sandbox: the input is the raw body of an async function (not JSON, no code fence). Tools are `await tools.<name>(args)`: the tools you are offered, and the tools and namespaces in the `codemode` section. Calls resolve to JSON values, or text for tools without an output type, and reject on failure, unless a tool with an output type resolves with a value reporting it (check its fields). Only what you `return` or `text()` comes back, so filter, join and count inside the script. The sandbox is plain JavaScript without Node or browser APIs (no `process`, `require`, `fs`, `fetch` or timers): reach files, commands and the network through tools.\n" +
	"Before first use, `return await api(...)` shows APIs: a namespace (signatures, or its tool names when it is large), tools by name (with their whole documentation), or `{ query: \"what you want to do\", namespace? }` to search. Ask for everything you need in one call; \"…\" marks text cut short.\n" +
	"Also: `console.log()`, `image(dataUrlOrImageBlock)`, `exit()`, `store(key, value)`/`load(key)` across calls, an optional first line `// @options: {\"max_output_tokens\": 10000, \"timeout_ms\": 60000}`."

// pendingNote is how a pending namespace without listed tools is marked where
// it is listed: what a script can do about it.
const pendingNote = "connecting: its tools are not listed yet; a call to one by name waits for it"

const (
	// charsPerToken estimates the cost of a declaration in the section.
	charsPerToken = 4
	// namespaceLinesChars is the budget of the namespace lines together.
	// Descriptions shrink evenly to fit, so hundreds of namespaces do not flood
	// the prompt; names are always listed.
	namespaceLinesChars = 4096
)

// sectionEntry is a tool's declaration in the codemode section, and its
// estimated tokens.
type sectionEntry struct {
	name, text string
	cost       int
}

// CodemodeSection is the codemode prompt section: the names of the catalog's
// tools without a namespace, then the catalog's namespaces by name, one line
// each with its description. Declarations follow (tools without a namespace
// first, then each namespace's under its line) as far as budget (estimated
// tokens) allows, and always for the tools named in inline; a tool shown with
// its declaration is not named. Hosts pick the tools and namespaces; the
// section is empty when there are none.
func CodemodeSection(catalog DiscoveryCatalog, budget int, inline map[string]bool) string {
	if len(catalog.Tools) == 0 && len(catalog.Namespaces) == 0 {
		return ""
	}
	// localeCompare's order. A collator is not safe for concurrent use, so each
	// section makes its own.
	collator := collate.New(language.Und)
	namespaces := slices.Clone(catalog.Namespaces)
	slices.SortStableFunc(namespaces, func(a, b DiscoveryNamespace) int { return collator.CompareString(a.Name, b.Name) })

	// groups[""] are the tools without a (listed) namespace.
	order := []string{""}
	groups := map[string][]sectionEntry{"": nil}
	for _, namespace := range namespaces {
		if _, seen := groups[namespace.Name]; !seen {
			groups[namespace.Name] = nil
			order = append(order, namespace.Name)
		}
	}
	for _, tool := range catalog.Tools {
		id := Identifier(tool.Name)
		heading := "### `" + id + "`"
		if id != tool.Name {
			heading += " (`" + tool.Name + "`)"
		}
		text := heading + "\n" + jstext.Trim(tool.sample())
		group := tool.Namespace
		if _, listed := groups[group]; !listed {
			group = ""
		}
		groups[group] = append(groups[group], sectionEntry{tool.Name, text, (jstext.UTF16Len(text) + charsPerToken - 1) / charsPerToken})
	}
	budgeted := make([][]sectionEntry, len(order))
	for i, name := range order {
		for _, entry := range groups[name] {
			if !inline[entry.name] {
				budgeted[i] = append(budgeted[i], entry)
			}
		}
	}
	shown := selectDeclarations(budgeted, budget)
	isShown := func(name string) bool { return shown[name] || inline[name] }

	var lines []string
	declarations := func(entries []sectionEntry) {
		for _, entry := range entries {
			if isShown(entry.name) {
				lines = append(lines, "\n"+entry.text+"\n")
			}
		}
	}
	declarations(groups[""])
	var unlisted []string
	for _, entry := range groups[""] {
		if !isShown(entry.name) {
			unlisted = append(unlisted, Identifier(entry.name))
		}
	}
	if len(unlisted) > 0 {
		lines = append(lines, "Tools scripts can call: "+strings.Join(unlisted, ", "))
	}
	if len(namespaces) == 0 {
		return strings.Join(lines, "\n")
	}
	lines = append(lines, `Namespaces of tools scripts can call; a namespace is not a tool, api("<namespace>") shows its tools:`)
	heads := make([]string, len(namespaces))
	used := 0
	for i, namespace := range namespaces {
		heads[i] = namespace.Name
		if namespace.Pending && len(groups[namespace.Name]) == 0 {
			heads[i] += " (" + pendingNote + ")"
		}
		// Each description also takes a ": " separator.
		used += jstext.UTF16Len(heads[i]) + 3
	}
	perLine := int(math.Floor(float64(namespaceLinesChars-used)/float64(len(namespaces)))) - 2
	for i, namespace := range namespaces {
		summary := collapseSpace(namespace.Description)
		if jstext.UTF16Len(summary) > perLine {
			if perLine > 1 {
				summary = jstext.TrimEnd(jstext.SliceHead(summary, perLine-1)) + "…"
			} else {
				summary = ""
			}
		}
		line := "- " + heads[i]
		if summary != "" {
			line += ": " + summary
		}
		lines = append(lines, line)
		declarations(groups[namespace.Name])
	}
	return strings.Join(lines, "\n")
}

// selectDeclarations are the declarations that fit the budget: in each round
// every group (tools without a namespace first, then namespaces by name) places
// its cheapest remaining tool; a group whose next tool does not fit drops out
// while the others continue. Every namespace is represented before any
// namespace is complete.
func selectDeclarations(groups [][]sectionEntry, budget int) map[string]bool {
	shown := map[string]bool{}
	var active [][]sectionEntry
	for _, entries := range groups {
		if len(entries) > 0 {
			queue := slices.Clone(entries)
			slices.SortStableFunc(queue, func(a, b sectionEntry) int { return a.cost - b.cost })
			active = append(active, queue)
		}
	}
	for len(active) > 0 {
		var next [][]sectionEntry
		for _, queue := range active {
			if queue[0].cost > budget {
				continue
			}
			budget -= queue[0].cost
			shown[queue[0].name] = true
			if len(queue) > 1 {
				next = append(next, queue[1:])
			}
		}
		active = next
	}
	return shown
}

// OfferedToolsLine is what the tools the model is offered resolve to in
// scripts, in one line, for hosts whose tool declarations do not say it: "In
// scripts, the tools you are offered resolve to text, except: `tools.bash()` to
// `{ output, exit_code }`." Without it, models guess and spend a script finding
// out. Tools that resolve to their text are left out, so a host with text tools
// only pays nothing; tools whose results look the same share one entry. Empty
// when every tool resolves to text. Only Name and OutputSchema are read.
func OfferedToolsLine(tools []DiscoveryTool) string {
	var shapes []string
	calls := map[string][]string{}
	for _, tool := range tools {
		shape, ok := DescribeToolOutput(tool.Name, tool.OutputSchema)
		if !ok {
			continue
		}
		if _, seen := calls[shape]; !seen {
			shapes = append(shapes, shape)
		}
		calls[shape] = append(calls[shape], "`tools."+Identifier(tool.Name)+"()`")
	}
	if len(shapes) == 0 {
		return ""
	}
	entries := make([]string, len(shapes))
	for i, shape := range shapes {
		entries[i] = strings.Join(calls[shape], ", ") + " to " + shape
	}
	return "In scripts, the tools you are offered resolve to text, except: " + strings.Join(entries, "; ") + "."
}

// discoveryArgs decodes the arguments of a spread global.
func discoveryArgs(raw json.RawMessage) []any {
	value, err := jstext.Parse(raw)
	if err != nil {
		return nil
	}
	args, _ := value.([]any)
	return args
}

// flatten is Array.prototype.flat().
func flatten(args []any) []any {
	var out []any
	for _, arg := range args {
		if list, ok := arg.([]any); ok {
			out = append(out, list...)
		} else {
			out = append(out, arg)
		}
	}
	return out
}

func argAt(args []any, i int) any {
	if i < len(args) {
		return args[i]
	}
	return nil
}

// SearchEntry is one result of searchTools().
type SearchEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// NamespaceEntry is the answer of describeNamespace().
type NamespaceEntry struct {
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	Instructions string   `json:"instructions,omitempty"`
	Tools        []string `json:"tools"`
}

// Discover answers a call of the discovery global with the script's arguments,
// args, the JSON array a spread global receives. It fails for invalid
// arguments; a nil answer is undefined.
func Discover(catalog DiscoveryCatalog, global string, args json.RawMessage) (any, error) {
	list := discoveryArgs(args)
	switch global {
	case "api":
		return answerAPI(catalog, flatten(list))
	case "searchTools":
		return searchTools(catalog, list)
	case "describeTool":
		name, ok := argAt(list, 0).(string)
		if !ok {
			return nil, errors.New("describeTool() expects a tool name")
		}
		for _, tool := range catalog.Tools {
			if tool.Name == name || Identifier(tool.Name) == name {
				return tool.sample(), nil
			}
		}
		return nil, nil
	case "describeNamespace":
		name, ok := argAt(list, 0).(string)
		if !ok {
			return nil, errors.New("describeNamespace() expects a namespace name")
		}
		return describeNamespace(catalog, name), nil
	}
	return nil, fmt.Errorf("Unknown discovery global %q", global)
}

// searchTools is searchTools(query, { limit?, namespace? }): the best matches,
// each with its declaration.
func searchTools(catalog DiscoveryCatalog, args []any) (any, error) {
	query, ok := argAt(args, 0).(string)
	if !ok {
		return nil, errors.New("searchTools() expects a query string")
	}
	options, _ := argAt(args, 1).(map[string]any)
	limit := float64(defaultSearchLimit)
	if value := options["limit"]; value != nil {
		n, isNumber := value.(json.Number)
		if limit = jstext.Number(n); !isNumber || math.IsInf(limit, 0) || limit != math.Trunc(limit) || limit <= 0 {
			return nil, errors.New("searchTools() limit must be a positive integer")
		}
	}
	var within []DiscoveryNamespace
	if value := options["namespace"]; value != nil {
		name, isString := value.(string)
		if !isString {
			return nil, errors.New("searchTools() namespace must be a string")
		}
		if name != "" {
			within = findNamespaces(catalog, name)
		}
	}
	entries := []SearchEntry{}
	for _, tool := range SearchCatalog(catalog, query, clampLimit(limit), within) {
		entries = append(entries, SearchEntry{Name: Identifier(tool.Name), Description: tool.sample()})
	}
	return entries, nil
}

func clampLimit(limit float64) int { return int(math.Min(limit, math.MaxInt32)) }

// describeNamespace is the namespace with its instructions and the identifiers
// of its tools, or nil.
func describeNamespace(catalog DiscoveryCatalog, name string) any {
	id := Identifier(name)
	for _, namespace := range catalog.Namespaces {
		if !slices.ContainsFunc(namespace.names(), func(alias string) bool { return alias == name || Identifier(alias) == id }) {
			continue
		}
		entry := NamespaceEntry{Name: namespace.Name, Description: namespace.Description, Instructions: namespace.Instructions, Tools: []string{}}
		for _, tool := range catalog.toolsOf(namespace.Name) {
			entry.Tools = append(entry.Tools, Identifier(tool.Name))
		}
		return entry
	}
	return nil
}

// SearchCatalog are the limit best matches for query among the catalog's
// tools, best first (BM25 over names, descriptions, parameters and namespace
// text), among the tools of within unless it is nil. Within one namespace its
// text is left out: every candidate shares it, so its words would match every
// tool instead of telling them apart. A host's own tool search ranks with it,
// as searchTools() and api() do.
func SearchCatalog(catalog DiscoveryCatalog, query string, limit int, within []DiscoveryNamespace) []DiscoveryTool {
	namespaceText := map[string]string{}
	if within == nil {
		for _, namespace := range catalog.Namespaces {
			namespaceText[namespace.Name] = strings.Join([]string{namespace.Name, namespace.Description, namespace.Instructions}, " ")
		}
	}
	var pool []DiscoveryTool
	var documents []searchDocument
	for _, tool := range catalog.Tools {
		if within != nil && (tool.Namespace == "" ||
			!slices.ContainsFunc(within, func(n DiscoveryNamespace) bool { return n.Name == tool.Namespace })) {
			continue
		}
		pool = append(pool, tool)
		document := searchDocument{name: tool.Name, text: toolSearchText(tool)}
		if tool.Namespace != "" {
			document.namespaceText = namespaceText[tool.Namespace]
		}
		documents = append(documents, document)
	}
	var found []DiscoveryTool
	for _, i := range rankDocuments(query, documents, limit) {
		found = append(found, pool[i])
	}
	return found
}

// NamedNamespaces are the namespaces a discovery call names, for a host to
// wait for those still pending before it answers: a namespace or a namespace's
// tool by name (api("blender"), api("blender.render"),
// describeTool("mcp__blender__render")), or the namespace of a search within
// one. A search across namespaces names none: it answers from what is there,
// listing the connecting namespaces it could not search. args is as in
// Discover.
func NamedNamespaces(catalog DiscoveryCatalog, global string, args json.RawMessage) []DiscoveryNamespace {
	var named []DiscoveryNamespace
	seen := map[int]bool{}
	byName := func(value any) {
		name, ok := value.(string)
		if !ok {
			return
		}
		wanted := looseName(name)
		for i, namespace := range catalog.Namespaces {
			if !seen[i] && slices.ContainsFunc(namespace.names(), func(alias string) bool {
				alias = looseName(alias)
				return wanted == alias || strings.HasPrefix(wanted, alias+"__")
			}) {
				seen[i] = true
				named = append(named, namespace)
			}
		}
	}
	list := discoveryArgs(args)
	switch global {
	case "api":
		for _, arg := range flatten(list) {
			if object, ok := arg.(map[string]any); ok {
				byName(object["namespace"])
			} else {
				byName(arg)
			}
		}
	case "searchTools":
		if object, ok := argAt(list, 1).(map[string]any); ok {
			byName(object["namespace"])
		}
	case "describeTool", "describeNamespace":
		byName(argAt(list, 0))
	}
	return named
}

var looseSeparators = strings.NewReplacer(".", "__", "/", "__")

// looseName is a name as models write it: lowercase, "." and "/" as "__", other
// characters invalid in identifiers as "_", without a leading "mcp__". GitHub,
// mcp__github and github are one name; github.get_me is github__get_me.
func looseName(name string) string {
	return strings.TrimPrefix(jstext.ToLower(Identifier(looseSeparators.Replace(jstext.Trim(name)))), "mcp__")
}

// findNamespaces are the namespaces name names, in any spelling (looseName), by
// their name or an alias; never nil.
func findNamespaces(catalog DiscoveryCatalog, name string) []DiscoveryNamespace {
	wanted := looseName(name)
	found := []DiscoveryNamespace{}
	for _, namespace := range catalog.Namespaces {
		if slices.ContainsFunc(namespace.names(), func(alias string) bool { return looseName(alias) == wanted }) {
			found = append(found, namespace)
		}
	}
	return found
}

// maxNameMatches: tools a bare name may mean (get_me for mcp__github__get_me)
// are listed up to this many.
const maxNameMatches = 5

// findTools are the tools name names: the tool it names by its full name in
// any spelling (notes.list for notes__list, the tool tools.notes.list() calls);
// else every tool it names with its namespace in front (billing.list_invoices
// for list_invoices in namespace billing); else tools whose name ends in
// __<name> (get_me for mcp__github__get_me), so a spelling that fits several
// tools shows them all.
func findTools(catalog DiscoveryCatalog, name string) []DiscoveryTool {
	wanted := looseName(name)
	filter := func(match func(DiscoveryTool) bool) []DiscoveryTool {
		var out []DiscoveryTool
		for _, tool := range catalog.Tools {
			if match(tool) {
				out = append(out, tool)
			}
		}
		return out
	}
	if named := filter(func(t DiscoveryTool) bool { return looseName(t.Name) == wanted }); len(named) > 0 {
		return named
	}
	if prefixed := filter(func(t DiscoveryTool) bool {
		return t.Namespace != "" && wanted == looseName(t.Namespace)+"__"+looseName(t.Name)
	}); len(prefixed) > 0 {
		return prefixed
	}
	suffixed := filter(func(t DiscoveryTool) bool { return strings.HasSuffix(looseName(t.Name), "__"+wanted) })
	return suffixed[:min(len(suffixed), maxNameMatches)]
}

// collapseSpace trims text and turns each run of whitespace into one space.
func collapseSpace(text string) string {
	return strings.Join(strings.FieldsFunc(text, jstext.IsWhitespace), " ")
}
