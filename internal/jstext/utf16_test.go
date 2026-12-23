package jstext

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Ported from pi packages/coding-agent/test/truncate-surrogates.test.ts.

func TestSlicesNeverSplitAPair(t *testing.T) {
	text := "😀x😀"
	length := UTF16Len(text)
	for units := 0; units <= length+1; units++ {
		head, tail := SliceHead(text, units), SliceTail(text, units)
		if !utf8.ValidString(head) || !utf8.ValidString(tail) || !strings.HasPrefix(text, head) || !strings.HasSuffix(text, tail) {
			t.Fatalf("%d units: head %q tail %q", units, head, tail)
		}
		for _, part := range []string{head, tail} {
			if n := UTF16Len(part); n > units || n < min(units, length)-1 {
				t.Fatalf("%d units: %q has %d", units, part, n)
			}
		}
	}
}

func TestSlicesMatchSliceWithoutPairs(t *testing.T) {
	for _, c := range []struct {
		text       string
		units      int
		head, tail string
	}{
		{"abcdef", 3, "abc", "def"},
		{"abc", 10, "abc", "abc"},
		{"abc", 3, "abc", "abc"},
		{"abc", 0, "", ""},
		{"abc", -1, "", ""},
		{"", 2, "", ""},
		// Characters of two and three bytes are one unit each.
		{"éжд€", 2, "éж", "д€"},
	} {
		if head, tail := SliceHead(c.text, c.units), SliceTail(c.text, c.units); head != c.head || tail != c.tail {
			t.Errorf("%q %d: head %q tail %q", c.text, c.units, head, tail)
		}
	}
}
