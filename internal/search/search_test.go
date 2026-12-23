package search

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
)

type testTool struct{ name, description, properties string }

// document is a tool's search text as the durable tool search builds it.
func document(t testTool) Document {
	var schema ai.Schema
	if err := json.Unmarshal([]byte(`{"type":"object","properties":{`+t.properties+`}}`), &schema); err != nil {
		panic(err)
	}
	parts := SchemaText(&schema, []string{t.name, strings.ReplaceAll(t.name, "_", " "), t.description})
	return Document{Name: t.name, Text: strings.Join(parts, " ")}
}

func names(matches []Match) []string {
	out := make([]string, len(matches))
	for i, m := range matches {
		out[i] = m.Name
	}
	return out
}

// TestTokenize is pi's "splits camelCase and snake_case, drops stop words, and
// folds plurals".
func TestTokenize(t *testing.T) {
	if got := Tokenize("listIssues for the GitHub_repo"); !slices.Equal(got, []string{"list", "issue", "git", "hub", "repo"}) {
		t.Fatalf("got %q", got)
	}
	if got := Tokenize("searches queries HTTPServer"); !slices.Equal(got, []string{"search", "query", "http", "server"}) {
		t.Fatalf("got %q", got)
	}
	// Only ASCII letters and digits make terms, as in pi.
	if got := Tokenize("реквизиты документа"); len(got) != 0 {
		t.Fatalf("Cyrillic made terms: %q", got)
	}
}

var documents = func() []Document {
	tools := []testTool{
		{"mcp__github__list_issues", "List issues in a repository.", `"state":{"type":"string","description":"open or closed"}`},
		{"mcp__github__create_pull_request", "Open a pull request.", ""},
		{"mcp__linear__search_issues", "Search Linear issues by text.", ""},
		{"mcp__docs__search", "Search the documentation.", ""},
	}
	out := make([]Document, len(tools))
	for i, t := range tools {
		out[i] = document(t)
	}
	return out
}()

// TestRankerRanks is pi's "ranks by term relevance and respects the limit".
func TestRankerRanks(t *testing.T) {
	r := Ranker{}
	if got := names(r.Rank("issue", documents, 8)); !slices.Equal(got, []string{"mcp__linear__search_issues", "mcp__github__list_issues"}) {
		t.Fatalf("issue: %v", got)
	}
	if got := r.Rank("pull requests", documents, 8); len(got) == 0 || got[0].Name != "mcp__github__create_pull_request" {
		t.Fatalf("pull requests: %v", got)
	}
	if got := r.Rank("search", documents, 1); len(got) != 1 {
		t.Fatalf("limit: %v", got)
	}
	// Property names and descriptions are searchable.
	if got := names(r.Rank("closed", documents, 8)); !slices.Equal(got, []string{"mcp__github__list_issues"}) {
		t.Fatalf("closed: %v", got)
	}
}

// TestRankerScoresMatchPi pins the scores pi's Bm25Ranker gives the same
// documents, captured by running tool.ts v1.2.0 under Node 24.
func TestRankerScoresMatchPi(t *testing.T) {
	for _, c := range []struct {
		query string
		want  string
	}{
		{"issue", "mcp__linear__search_issues=1.084287722691 mcp__github__list_issues=1.046298079853"},
		{"pull requests", "mcp__github__create_pull_request=3.699577651331"},
		{"search", "mcp__docs__search=1.169191165904 mcp__linear__search_issues=1.084287722691"},
		{"closed", "mcp__github__list_issues=1.116509309124"},
		{"search issues docs", "mcp__docs__search=2.987902458341 mcp__linear__search_issues=2.168575445383 mcp__github__list_issues=1.046298079853"},
	} {
		var parts []string
		for _, m := range (Ranker{}).Rank(c.query, documents, 8) {
			parts = append(parts, fmt.Sprintf("%s=%.12f", m.Name, m.Score))
		}
		if got := strings.Join(parts, " "); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.query, got, c.want)
		}
	}
}

// TestRankerFindsNothing is pi's "returns nothing for unknown or empty
// queries".
func TestRankerFindsNothing(t *testing.T) {
	r := Ranker{}
	for _, query := range []string{"kubernetes", "the", "tickets"} {
		if got := r.Rank(query, documents, 8); len(got) != 0 {
			t.Fatalf("%s: %v", query, got)
		}
	}
}
