package jsonschema

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// decode reads one JSON value with its keys in the text's order.
func decode(t testing.TB, text string) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	return decodeNext(t, dec)
}

func decodeNext(t testing.TB, dec *json.Decoder) any {
	token, err := dec.Token()
	if err != nil {
		t.Fatal(err)
	}
	switch x := token.(type) {
	case json.Number:
		return jstext.Number(x)
	case json.Delim:
		if x == '[' {
			list := &Array{}
			for dec.More() {
				list.Items = append(list.Items, decodeNext(t, dec))
			}
			_, _ = dec.Token()
			return list
		}
		object := NewObject(0)
		for dec.More() {
			key, _ := dec.Token()
			object.Set(key.(string), decodeNext(t, dec))
		}
		_, _ = dec.Token()
		return object
	}
	return token
}

// knownFailures are the suite's tests the validator must fail, the list pi
// keeps (packages/schema/test/conformance.test.ts).
var knownFailures = map[string]bool{
	// Vocabularies switched off by a custom meta-schema are not supported.
	"draft2020-12/vocabulary > schema that uses custom metaschema with with no validation vocabulary > no validation: invalid number, but it still validates": true,
	"draft2020-12/optional/format-assertion > schema that uses custom metaschema with format-assertion: false > format-assertion: false: invalid string":      true,
	"draft2020-12/optional/format-assertion > schema that uses custom metaschema with format-assertion: true > format-assertion: true: invalid string":        true,
	// A $ref to a document of another draft is evaluated with the compile's draft.
	"draft2020-12/optional/cross-draft > refs to historic drafts are processed as historic drafts > first item not a string is valid": true,
	"draft7/optional/cross-draft > refs to future drafts are processed as future drafts > missing bar is invalid":                     true,
	// contentMediaType and contentEncoding are annotations.
	"draft7/optional/content > validation of string-encoded content based on media type > an invalid JSON document":             true,
	"draft7/optional/content > validation of binary string-encoding > an invalid base64 string (% is not a valid character)":    true,
	"draft7/optional/content > validation of binary-encoded media type documents > a validly-encoded invalid JSON document":     true,
	"draft7/optional/content > validation of binary-encoded media type documents > an invalid base64 string that is valid JSON": true,
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func jsonFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(path, ".json") {
			out = append(out, path)
		}
		return err
	})
	if err != nil || len(out) == 0 {
		t.Fatalf("no JSON files under %s: %v", root, err)
	}
	return out
}

func suiteSchemas(t *testing.T) map[string]any {
	remotes := filepath.Join("testdata", "suite", "remotes")
	schemas := map[string]any{}
	for _, path := range jsonFiles(t, remotes) {
		name, _ := filepath.Rel(remotes, path)
		schemas["http://localhost:1234/"+filepath.ToSlash(name)] = decode(t, readFile(t, path))
	}
	meta := func(uri, name string) {
		schemas[uri] = decode(t, readFile(t, filepath.Join("testdata", "meta-schemas", name+".json")))
	}
	meta("http://json-schema.org/draft-07/schema", "draft-07-schema")
	meta("https://json-schema.org/draft/2020-12/schema", "draft2020-12-schema")
	for _, v := range []string{"core", "applicator", "unevaluated", "validation", "meta-data", "format-annotation", "content"} {
		meta("https://json-schema.org/draft/2020-12/meta/"+v, "draft2020-12-meta-"+v)
	}
	return schemas
}

// TestConformance runs the JSON-Schema-Test-Suite pi vendors, drafts 2020-12
// and 7, the optional and the format tests included. A known failure must
// fail: when one passes, it leaves the list.
func TestConformance(t *testing.T) {
	schemas := suiteSchemas(t)
	root := filepath.Join("testdata", "suite", "tests")
	ran, failed := 0, 0
	for _, path := range jsonFiles(t, root) {
		name, _ := filepath.Rel(root, path)
		name = strings.TrimSuffix(filepath.ToSlash(name), ".json")
		options := Options{Draft7: strings.HasPrefix(name, "draft7/"), Schemas: schemas}
		if strings.Contains(name, "/optional/format/") {
			options.Formats = Formats
		}
		for _, g := range decode(t, readFile(t, path)).(*Array).Items {
			group := g.(*Object)
			description, _ := group.text("description")
			validator, err := Compile(group.values["schema"], options)
			tests, _ := group.list("tests")
			for _, c := range tests {
				test := c.(*Object)
				ran++
				what, _ := test.text("description")
				id := name + " > " + description + " > " + what
				if err != nil {
					t.Errorf("%s: compile: %v", id, err)
					continue
				}
				ok, checkErr := validator.Check(test.values["data"])
				if checkErr != nil {
					t.Errorf("%s: %v", id, checkErr)
					continue
				}
				if passed := ok == (test.values["valid"] == true); passed == knownFailures[id] {
					t.Errorf("%s: valid = %v (data %s, known failure %v)", id, ok, stringify(test.values["data"]), knownFailures[id])
				} else if !passed {
					failed++
				}
				errs, _ := validator.Errors(test.values["data"])
				if (len(errs) == 0) != ok {
					t.Errorf("%s: check = %v but errors = %v", id, ok, errs)
				}
			}
		}
	}
	if failed != len(knownFailures) {
		t.Errorf("%d known failures seen, want %d", failed, len(knownFailures))
	}
	t.Logf("%d tests", ran)
}
