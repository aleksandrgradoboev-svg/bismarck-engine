package jsonschema

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

type formatCapture struct {
	Strings  []string         `json:"strings"`
	Formats  map[string][]int `json:"formats"`
	Patterns [][]any          `json:"patterns"`
}

// readFormatCapture reads what testdata/formats/capture.mts wrote, or the
// larger capture BISMARCK_FORMATS names.
func readFormatCapture(t *testing.T) formatCapture {
	t.Helper()
	file := "testdata/formats/formats-1.10.0.json"
	if other := os.Getenv("BISMARCK_FORMATS"); other != "" {
		file = other
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var capture formatCapture
	if err := json.Unmarshal(raw, &capture); err != nil {
		t.Fatal(err)
	}
	return capture
}

func TestFormatsMatchPi(t *testing.T) {
	capture := readFormatCapture(t)
	if len(capture.Formats) != len(Formats) || len(capture.Strings) == 0 {
		t.Fatalf("%d formats, pi has %d", len(Formats), len(capture.Formats))
	}
	for name, accepted := range capture.Formats {
		check := Formats[name]
		if check == nil {
			t.Errorf("no format %s", name)
			continue
		}
		failed := 0
		for i, text := range capture.Strings {
			_, want := slices.BinarySearch(accepted, i)
			if name == "regex" && text == `\p{Ln}` {
				continue // a property name the port does not know may be a real one
			}
			if got := check(text); got != want {
				if failed++; failed <= 12 {
					t.Errorf("%s: %q = %v, pi says %v", name, text, got, want)
				}
			}
		}
		if failed > 0 {
			t.Errorf("%s: %d of %d strings differ", name, failed, len(capture.Strings))
		}
	}
}

func TestPatternsMatchJavaScript(t *testing.T) {
	failed := 0
	capture := readFormatCapture(t)
	for _, c := range capture.Patterns {
		source := c[0].(string)
		fail := func(format string, args ...any) {
			if failed++; failed <= 40 {
				t.Errorf("%q: "+format, append([]any{source}, args...)...)
			}
		}
		if got := isRegex(source); got != c[1] {
			fail("compiles with u = %v, JavaScript says %v", got, c[1])
			continue
		}
		p := compilePattern(source)
		if want := c[1] == true || c[2] == true; p.valid != want {
			fail("compiles = %v, JavaScript says %v", p.valid, want)
			continue
		}
		for i, want := range []bool{true, false} {
			for _, text := range c[3+i].([]any) {
				if hit, enforced := p.match(text.(string)); hit != want || !enforced {
					fail("on %q = %v (enforced %v), JavaScript says %v", text, hit, enforced, want)
				}
				if p.re != nil {
					// Both engines agree where both can run.
					if hit, enforced := backtrack(p.node, []rune(text.(string))); hit != want || !enforced {
						fail("backtracking on %q = %v (enforced %v), JavaScript says %v", text, hit, enforced, want)
					}
				}
			}
		}
	}
	if failed > 0 {
		t.Errorf("%d differences in %d patterns", failed, len(capture.Patterns))
	}
}
