package codemode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// The answers pi's own discovery gives for testdata/discovery/cases.json,
// recorded by capture.mts there.

type piCatalog struct {
	Tools      []DiscoveryTool
	Namespaces []DiscoveryNamespace
}

type piCases struct {
	Catalogs map[string]piCatalog
	Calls    []struct {
		Catalog, Global string
		Args            json.RawMessage
	}
	Sections []struct {
		Catalog string
		Budget  int
		Inline  []string
	}
	Tokens                          []string
	Outputs                         []json.RawMessage
	PendingNamespaces, PendingNames []string
}

type piAnswers struct {
	Description string
	Tokens      [][]string
	SearchTexts []string
	Outputs     []*string
	Answers     []struct {
		Value json.RawMessage
		Error string
		Named []string
	}
	Sections          []string
	Offered           []string
	PendingNamespaces []*string
}

func readJSON(t *testing.T, path string, into any) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatal(err)
	}
	return data
}

func piDiscovery(t *testing.T) (cases piCases, want piAnswers) {
	t.Helper()
	readJSON(t, "testdata/discovery/cases.json", &cases)
	readJSON(t, "testdata/discovery/pi-bd6ea5c9.json", &want)
	// The tools capture.mts adds.
	big := cases.Catalogs["big"]
	for i := range 120 {
		namespace := []string{"mixed", "big"}[i%2]
		big.Tools = append(big.Tools, DiscoveryTool{
			Name: fmt.Sprintf("%s__tool_%d", namespace, i), Namespace: namespace,
			Description: fmt.Sprintf("Tool number %d does a thing. It has a long description of what exactly it does.", i),
			InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string","description":"` + strings.Repeat("x", 130) + `"}}}`),
		})
	}
	big.Tools = append(big.Tools, DiscoveryTool{Name: "stray", Namespace: "mixed", Description: "Not under the prefix."})
	cases.Catalogs["big"] = big
	return cases, want
}

func (c piCatalog) catalog() DiscoveryCatalog {
	return DiscoveryCatalog{Tools: c.Tools, Namespaces: c.Namespaces}
}

func TestDiscoveryAnswersArePis(t *testing.T) {
	cases, want := piDiscovery(t)
	for i, call := range cases.Calls {
		catalog := cases.Catalogs[call.Catalog].catalog()
		label := fmt.Sprintf("%s %s(%s)", call.Catalog, call.Global, call.Args)
		value, err := Discover(catalog, call.Global, call.Args)
		message := ""
		if err != nil {
			message = err.Error()
		}
		if message != want.Answers[i].Error {
			t.Errorf("%s: error %q, want %q", label, message, want.Answers[i].Error)
		}
		if err == nil {
			wantValue := want.Answers[i].Value
			if text, ok := value.(string); ok {
				var wantText string
				if json.Unmarshal(wantValue, &wantText) != nil || text != wantText {
					t.Errorf("%s:\n got %s\nwant %s", label, text, wantText)
				}
			} else if got := mustJSON(value); !bytes.Equal(compact(t, []byte(got)), compact(t, wantValue)) {
				t.Errorf("%s:\n got %s\nwant %s", label, got, wantValue)
			}
		}
		named := []string{}
		for _, namespace := range NamedNamespaces(catalog, call.Global, call.Args) {
			named = append(named, namespace.Name)
		}
		if !slices.Equal(named, want.Answers[i].Named) {
			t.Errorf("%s names %q, want %q", label, named, want.Answers[i].Named)
		}
	}
}

func compact(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, data); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDiscoveryPromptTextIsPis(t *testing.T) {
	cases, want := piDiscovery(t)
	if CodemodeDescription != want.Description {
		t.Errorf("description:\n got %s\nwant %s", CodemodeDescription, want.Description)
	}
	for i, section := range cases.Sections {
		inline := map[string]bool{}
		for _, name := range section.Inline {
			inline[name] = true
		}
		if got := CodemodeSection(cases.Catalogs[section.Catalog].catalog(), section.Budget, inline); got != want.Sections[i] {
			t.Errorf("section %+v:\n got %s\nwant %s", section, got, want.Sections[i])
		}
	}
	// JSON object order, which the capture walks the catalogs in.
	for i, name := range []string{"main", "big", "pending", "notes", "sect", "many", "flood", "none"} {
		if got := OfferedToolsLine(cases.Catalogs[name].Tools); got != want.Offered[i] {
			t.Errorf("offered tools of %s:\n got %s\nwant %s", name, got, want.Offered[i])
		}
	}
	for i, schema := range cases.Outputs {
		if string(schema) == "null" {
			schema = nil // JSON has no undefined.
		}
		got, ok := DescribeToolOutput("a-tool", schema)
		if ok != (want.Outputs[i] != nil) || (ok && got != *want.Outputs[i]) {
			t.Errorf("output of %s: %q %v, want %v", schema, got, ok, mustJSON(want.Outputs[i]))
		}
	}
}

func TestRankingTextIsPis(t *testing.T) {
	cases, want := piDiscovery(t)
	for i, text := range cases.Tokens {
		if got := tokenize(text); !slices.Equal(got, want.Tokens[i]) {
			t.Errorf("tokenize(%q) = %q, want %q", text, got, want.Tokens[i])
		}
	}
	for i, tool := range cases.Catalogs["main"].Tools {
		if got := toolSearchText(tool); got != want.SearchTexts[i] {
			t.Errorf("search text of %s:\n got %s\nwant %s", tool.Name, got, want.SearchTexts[i])
		}
	}
	for i, name := range cases.PendingNames {
		got, ok := PendingNamespaceOf(name, cases.PendingNamespaces)
		if ok != (want.PendingNamespaces[i] != nil) || (ok && got != *want.PendingNamespaces[i]) {
			t.Errorf("PendingNamespaceOf(%q) = %q %v", name, got, ok)
		}
	}
}
