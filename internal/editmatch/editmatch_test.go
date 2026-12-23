package editmatch

import (
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
)

func TestDetectLineEnding(t *testing.T) {
	for text, want := range map[string]string{
		"a\nb\r\nc":  "\n", // the bare LF comes first
		"a\r\nb\nc":  "\r\n",
		"a\r\nb\r\n": "\r\n",
		"abc":        "\n",
	} {
		if got := DetectLineEnding(text); got != want {
			t.Errorf("DetectLineEnding(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestApplyReplacementsToOriginal(t *testing.T) {
	for _, c := range []struct {
		name, original string
		edits          []Edit
		want           string
	}{
		{"CRLF file", "first\r\nsecond\r\nthird", []Edit{{"second\nthird", "2a\r\n2b\nthird!"}}, "first\r\n2a\r\n2b\r\nthird!"},
		{"LF file", "first\nsecond\nthird", []Edit{{"second\nthird", "2a\r\n2b\nthird!"}}, "first\n2a\n2b\nthird!"},
		{"CR file", "a\rb\rc", []Edit{{"b", "x\ny"}}, "a\rx\ry\rc"},
		// pi #8544
		{"mixed, LF first", "a\nb\r\nX = 1\r\n", []Edit{{"X = 1", "X = 2"}}, "a\nb\r\nX = 2\r\n"},
		{"mixed, CRLF first", "a\r\nb\nc", []Edit{{"c", "C"}}, "a\r\nb\nC"},
		{"lone CR in an untouched line", "a\rb\nX = 1\n", []Edit{{"X = 1", "X = 2"}}, "a\rb\nX = 2\n"},
		{"several edits", "lf1\nlf2\ncr1\r\ncr2\r\n", []Edit{{"cr1\n", "C\nD\n"}, {"lf1\n", "A\nB\n"}}, "A\nB\nlf2\nC\r\nD\r\ncr2\r\n"},
		{"fuzzy match", "a\r\nfoo   \r\nb\n", []Edit{{"foo\n", "FOO\n"}}, "a\r\nFOO\r\nb\n"},
		{"fuzzy matches sharing a line", "a  \r\nb c\nd e\r\nf\n", []Edit{{"a\nb", "1"}, {"c\nd", "2"}}, "1 2 e\r\nf\n"},
		{"unterminated last line", "a\nb\r\nc", []Edit{{"c", "c\nd"}}, "a\nb\r\nc\r\nd"},
		{"file starts with LF", "\nb\r\n", []Edit{{"\nb", "\nx\ny"}}, "\nx\ny\r\n"},
		// A kept CR and an LF meeting at a seam stay two line breaks.
		{"insertion after a lone CR", "a\rb\nc", []Edit{{"b", "\nB"}}, "a\r\n\nB\nc"},
		{"deletion between CR and LF", "a\rb\nc", []Edit{{"b", ""}}, "a\r\n\nc"},
	} {
		_, result, replacements, err := ApplyEditsToNormalizedContent(NormalizeToLF(c.original), c.edits, "f")
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		got := ApplyReplacementsToOriginal(c.original, replacements)
		if got != c.want || NormalizeToLF(got) != result {
			t.Errorf("%s:\n got  %q\n want %q\n normalized %q", c.name, got, c.want, result)
		}
	}
	// Only files without LF give inserted text CR line endings, so this seam is
	// checked directly.
	if got := NormalizeToLF(ApplyReplacementsToOriginal("a\rb\nc", []Replacement{{Index: 2, Length: 1, NewText: "\r"}})); got != "a\n\n\nc" {
		t.Errorf("inserted CR before a kept LF: %q", got)
	}
}

// The written file, normalized, is the content the edit computed.
func TestApplyReplacementsToOriginalNormalizes(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	endings := []string{"\n", "\r\n", "\r", ""}
	newTexts := []string{"", "\n", "X\n", "\nY", "\r", "Z"}
	applied := 0
	for range 5000 {
		var b strings.Builder
		for range r.IntN(12) + 1 {
			b.WriteString("w" + strconv.Itoa(r.IntN(100)))
			if r.IntN(5) == 0 {
				b.WriteString("  ")
			}
			b.WriteString(endings[r.IntN(4)])
		}
		original := b.String()
		normalized := NormalizeToLF(original)
		var edits []Edit
		for range r.IntN(2) + 1 {
			start := r.IntN(len(normalized))
			end := min(start+1+r.IntN(12), len(normalized))
			edits = append(edits, Edit{normalized[start:end], newTexts[r.IntN(6)]})
		}
		_, result, replacements, err := ApplyEditsToNormalizedContent(normalized, edits, "f")
		if err != nil {
			continue // duplicate, overlap or no change
		}
		applied++
		if got := NormalizeToLF(ApplyReplacementsToOriginal(original, replacements)); got != result {
			t.Fatalf("%q with %q:\n got  %q\n want %q", original, edits, got, result)
		}
	}
	if applied < 1000 {
		t.Fatalf("only %d edits applied", applied)
	}
}

// oldText of spaces only is empty to the fuzzy count; pi counts UTF-16 code
// units then.
func TestCountOfSpacesOnlyText(t *testing.T) {
	if _, result, _, err := ApplyEditsToNormalizedContent(" a", []Edit{{" ", "b"}}, "f"); err != nil || result != "ba" {
		t.Errorf("two characters: %q, %v", result, err)
	}
	_, _, _, err := ApplyEditsToNormalizedContent("x y😀", []Edit{{" ", "b"}}, "f")
	if err == nil || !strings.HasPrefix(err.Error(), "Found 4 occurrences") {
		t.Errorf("five code units: %v", err)
	}
}
