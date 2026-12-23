package codemode

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// Ported from pi packages/codemode/test/ranking.test.ts at bd6ea5c9.

func ranked(query string, documents []searchDocument, limit int) []string {
	names := []string{}
	for _, i := range rankDocuments(query, documents, limit) {
		names = append(names, documents[i].name)
	}
	return names
}

var rankedDocuments = []searchDocument{
	{name: "mcp__github__list_issues", text: "List issues in a repository. state open or closed"},
	{name: "mcp__github__create_pull_request", text: "Open a pull request."},
	{name: "mcp__linear__search_issues", text: "Search Linear issues by text."},
	{name: "mcp__docs__search", text: "Search the documentation."},
}

func TestRankDocuments(t *testing.T) {
	const threadRead = "Read durable state and a paginated timeline from any thread. The default view returns user messages, assistant messages and plans. Continue with afterPosition until hasMore is false."
	const peekaboo = "mcp__peekaboo Peekaboo controls macOS apps by app name."
	threads := []searchDocument{
		{name: "mcp__app__queue_read", text: "Read a queued message of this thread."},
		{name: "mcp__dev-app__thread_read", text: threadRead},
	}
	deploy := []searchDocument{
		{name: "mcp__ci__status", text: "Deploy status: last deploy, deploy log, deploy errors."},
		{name: "mcp__ci__deploy_release", text: "Start a release of the current branch to an environment, run the migrations, switch traffic over, and wait until the new version is live and healthy."},
	}
	named := append([]searchDocument{
		{"mcp__peekaboo__see", "Capture the app window of the peekaboo app and describe the app.", peekaboo},
		{"mcp__peekaboo__menu", "Click a menu item of an app.", peekaboo},
		{"mcp__peekaboo__app", "Launch, quit, relaunch, focus, hide, or switch applications. Targets an application by name, bundle identifier, or process ID, and can wait until it is ready.", peekaboo},
	}, threads...)
	coverage := []searchDocument{
		{name: "mcp__peekaboo__app", text: "Launch, quit, focus, or switch applications by name or bundle identifier."},
		{name: "mcp__peekaboo__see", text: "Capture the app window and describe the UI elements of the app."},
		{name: "mcp__peekaboo__window", text: "Move, resize, or close a window of an app."},
		{name: "mcp__peekaboo__image", text: "Take a screenshot of the screen, an app, or a window."},
	}
	for _, c := range []struct {
		documents []searchDocument
		query     string
		limit     int
		want      string
	}{
		{rankedDocuments, "issue", 8, "mcp__linear__search_issues mcp__github__list_issues"},
		{rankedDocuments, "pull requests", 1, "mcp__github__create_pull_request"},
		{rankedDocuments, "closed", 8, "mcp__github__list_issues"},
		{rankedDocuments, "kubernetes", 8, ""},
		{rankedDocuments, "the", 8, ""},
		{rankedDocuments, "未知", 8, ""},
		{rankedDocuments, "search", 0, ""},
		{[]searchDocument{{"mcp__x__run", "Run it.", "mcp__x Kubernetes cluster tools"}}, "kubernetes", 8, "mcp__x__run"},
		// A query that is the tool's name (pi #11331).
		{threads, "thread_read", 1, "mcp__dev-app__thread_read"},
		{threads, "dev_app__thread_read", 1, "mcp__dev-app__thread_read"},
		{threads, "mcp__dev-app__thread_read", 1, "mcp__dev-app__thread_read"},
		{threads, "Thread_Read", 1, "mcp__dev-app__thread_read"},
		{threads, "read", 1, "mcp__app__queue_read"},
		// A name match above mentions in descriptions.
		{deploy, "deploy", 1, "mcp__ci__deploy_release"},
		// A query containing the tool's whole name.
		{named, "peekaboo app", 1, "mcp__peekaboo__app"},
		{named, "open the peekaboo app tool", 1, "mcp__peekaboo__app"},
		{named, "read thread_read state", 1, "mcp__dev-app__thread_read"},
		{named, "describe window", 1, "mcp__peekaboo__see"},
		// More query terms matched first, whatever the scores.
		{coverage, "screenshot window", 1, "mcp__peekaboo__image"},
		{coverage, "describe app", 1, "mcp__peekaboo__see"},
		{coverage, "window", 1, "mcp__peekaboo__window"},
	} {
		if got := strings.Join(ranked(c.query, c.documents, c.limit), " "); got != c.want {
			t.Errorf("%q: got %q, want %q", c.query, got, c.want)
		}
	}
}

// Queries in other scripts find the texts they are in, also in those written
// without spaces, whose words pi finds with ICU's dictionaries.
func TestRankDocumentsInOtherScripts(t *testing.T) {
	for text, query := range map[string]string{
		"搜索仓库问题": "问题", "文書を検索": "検索", "문서 검색": "검색", "ค้นหาเอกสาร": "เอกสาร", "Поиск документов": "документов",
		"البحث عن الملفات": "الملفات", "फ़ाइल खोजें": "खोजें", "Rechercher un café": "cafe\u0301", "データベース検索": "データベース",
	} {
		if got := ranked(query, append(slices.Clone(rankedDocuments), searchDocument{name: "localized", text: text}), 8); !slices.Equal(got, []string{"localized"}) {
			t.Errorf("%q in %q: %q", query, text, got)
		}
	}
	if got := tokenize("搜索GitHub_repoIssues データベースを résumé"); !slices.Equal(got, []string{"搜", "索", "git", "hub", "repo", "issue", "データベース", "を", "résumé"}) {
		t.Errorf("mixed text: %q", got)
	}
}

func TestToolSearchTextReferences(t *testing.T) {
	// Recursive and shared definitions are read once.
	got := toolSearchText(DiscoveryTool{Description: "Inspect records", InputSchema: json.RawMessage(`{"type":"object",
		"properties":{"root":{"$ref":"#/$defs/node"},"other":{"$ref":"#/$defs/node"},"self":{"$ref":"#"}},
		"$defs":{"node":{"description":"tree node","properties":{"children":{"type":"array","items":{"$ref":"#/$defs/node"}}}}}}`)})
	if got != "Inspect records root tree node children other self" {
		t.Errorf("got %q", got)
	}
}

func TestFindToolNamed(t *testing.T) {
	names := []string{"docs__search", "docs__Search_All", "docs__a_b", "docs__ab", "найти", "x"}
	for wanted, want := range map[string]string{
		"docs__search": "docs__search", "Docs__Search": "docs__search", "docs.searchAll": "docs__Search_All",
		"docs__ab": "docs__ab", "docs__AB": "", "docs__none": "", "найти": "найти",
		// No ASCII letter or digit to compare by: only the exact name matches.
		"искать": "",
	} {
		got, ok := FindToolNamed(names, func(name string) string { return name }, wanted)
		if got != want || ok != (want != "") {
			t.Errorf("%q: %q %v, want %q", wanted, got, ok, want)
		}
	}
}

// The same titled schema in two tools, two values here, is declared once; a
// different one under the title is written out.
func TestTitledTypes(t *testing.T) {
	tool := func(name, field string) DiscoveryTool {
		return DiscoveryTool{Name: name, InputSchema: json.RawMessage(`{"type":"object","properties":{"item":{"title":"Item","type":"object","properties":{"` + field + `":{"type":"string"}}}}}`)}
	}
	catalog := DiscoveryCatalog{Tools: []DiscoveryTool{tool("a", "x"), tool("b", "x"), tool("c", "y")}}
	got, err := Discover(catalog, "api", json.RawMessage(`["a","b","c"]`))
	want := "type Item = { x?: string };\n\n" +
		"tools.a(args: { item?: Item }): Promise<unknown>;\n\n" +
		"tools.b(args: { item?: Item }): Promise<unknown>;\n\n" +
		"tools.c(args: { item?: { y?: string } }): Promise<unknown>;"
	if err != nil || got != want {
		t.Errorf("got %s %v\nwant %s", got, err, want)
	}
	// A title used inside a type of the same title: the inner one is declared,
	// the outer written out, so the name says what it is.
	nested := DiscoveryCatalog{Tools: []DiscoveryTool{{Name: "n", InputSchema: json.RawMessage(
		`{"type":"object","properties":{"o":{"title":"T","type":"object","properties":{"i":{"title":"T","type":"object","properties":{"z":{"type":"null"}}}}}}}`)}}}
	if got, _ := Discover(nested, "api", json.RawMessage(`["n"]`)); got != "type T = { z?: null };\n\ntools.n(args: { o?: { i?: T } }): Promise<unknown>;" {
		t.Errorf("nested title: %s", got)
	}
}

// A namespace that fits only while its titled types are named is still shown
// after another tool has declared a type of that title.
func TestSearchWithinNamespaceAfterDeclaredTypes(t *testing.T) {
	item := func(fields string) json.RawMessage {
		return json.RawMessage(`{"type":"object","properties":{"item":{"title":"Item","type":"object","properties":{` + fields + `}}}}`)
	}
	catalog := DiscoveryCatalog{
		Tools:      []DiscoveryTool{{Name: "other", InputSchema: item(`"x":{"type":"string"}`)}},
		Namespaces: []DiscoveryNamespace{{Name: "b"}},
	}
	long := `"` + strings.Repeat("y", 800) + `":{"type":"string"}`
	for _, name := range []string{"b__1", "b__2", "b__3", "b__4", "b__5", "b__6", "b__7", "b__8"} {
		catalog.Tools = append(catalog.Tools, DiscoveryTool{Name: name, Namespace: "b", InputSchema: item(long)})
	}
	alone, _ := Discover(catalog, "api", json.RawMessage(`[{"query":"y","namespace":"b"}]`))
	if text := alone.(string); !strings.Contains(text, "tools.b__8(args: { item?: Item })") {
		t.Fatalf("alone: %s", text)
	}
	after, _ := Discover(catalog, "api", json.RawMessage(`["other",{"query":"y","namespace":"b"}]`))
	if text := after.(string); !strings.Contains(text, "// 8 tools") {
		t.Errorf("after another Item: %s", text)
	}
}

func TestFirstSentence(t *testing.T) {
	for text, want := range map[string]string{
		"": "", "One.": "One.", "One. Two.": "One.", "Use v1.2 now. Then": "Use v1.2 now.", "a.\nb": "a.", "a\nb.": "a", "No end": "No end", "Wait... what": "Wait...",
	} {
		if got := firstSentence(text); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	// Linear in the text: scanning the rest at each period takes minutes here.
	dots := strings.Repeat("a.", 1<<20)
	start := time.Now()
	if firstSentence(dots) != dots {
		t.Error("dotted text cut")
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v", took)
	}
}
