package pathspell

import (
	"slices"
	"testing"
)

func TestFormsInTheOrderTried(t *testing.T) {
	got := Forms("d'\u00e9\u3000 AM.txt")
	want := []string{
		"d'\u00e9\u3000 AM.txt", "d'\u00e9\u3000\u202fAM.txt", "d'e\u0301\u3000 AM.txt",
		"d\u2019\u00e9\u3000 AM.txt", "d\u2019e\u0301\u3000 AM.txt",
		"d'\u00e9  AM.txt", "d'\u00e9 \u202fAM.txt", "d'e\u0301  AM.txt",
		"d\u2019\u00e9  AM.txt", "d\u2019e\u0301  AM.txt",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %+q\nwant %+q", got, want)
	}
}

func TestFormsFoldEveryUnicodeSpace(t *testing.T) {
	spaces := []rune{0xa0, 0x202f, 0x205f, 0x3000}
	for r := rune(0x2000); r <= 0x200a; r++ {
		spaces = append(spaces, r)
	}
	for _, r := range spaces {
		if got := Forms("a" + string(r) + "b")[5]; got != "a b" {
			t.Errorf("U+%04X: %+q", r, got)
		}
	}
	// Neither a tab nor a zero-width space is one.
	for _, s := range []string{"a\tb", "a\u200bb"} {
		if got := Forms(s)[5]; got != s {
			t.Errorf("%+q became %+q", s, got)
		}
	}
}

// The expected values of both tests below are Node's and pi's own answers.

func TestURLForms(t *testing.T) {
	for _, c := range []struct {
		href string
		want []string
	}{
		{"file:///C:/notes/10%20AM.txt", []string{"file:///C:/notes/10%E2%80%AFAM.txt"}},
		{"file://server/share/10%20AM.txt", []string{"file://server/share/10%E2%80%AFAM.txt"}},
		{"file:///C:/100%25%E3%80%80done.md", []string{"file:///C:/100%25%20done.md"}},
		{"file:///w/a%5Cb%09%23%E3%80%80.md", []string{"file:///w/a%5Cb%09%23%20.md"}},
		{"file:///w/a%2Fb%E3%80%80.md", []string{"file:///w/a%2Fb%20.md"}},
		{"file:///w/a%E3%80%80b.md?q=1", []string{"file:///w/a%20b.md?q=1"}},
		{"file:///w/plain.md", nil},
	} {
		got, err := URLForms(c.href)
		slices.Sort(got)
		if got = slices.Compact(got); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q, %v want %q", c.href, got, err, c.want)
		}
	}
	for _, href := range []string{"file:///C:/bad%zz.md", "file:///C:/bad%ff.md", "file:///C:/bad%", "file://a b/c", "x"} {
		if got, err := URLForms(href); err == nil {
			t.Errorf("%s: got %q, want an error", href, got)
		}
	}
}

func TestFileURLPath(t *testing.T) {
	for _, c := range []struct{ href, windows, posix string }{ // "" is an error
		{"file:///C:/notes/10%20AM.txt", `C:\notes\10 AM.txt`, "/C:/notes/10 AM.txt"},
		{"file:///C:/caf%C3%A9 b.md?q#f", `C:\café b.md`, "/C:/café b.md"},
		{"file://server/share/x", `\\server\share\x`, ""},
		{"file://localhost/C:/x", `C:\x`, "/C:/x"},
		{"file://C:/x", `C:\x`, "/C:/x"},
		{"file:///C|/x", `C:\x`, "/C:/x"},
		{"file:///work/x", "", "/work/x"},
		{"file:///C:/a%2Fb", "", ""},
		{"file:///C:/a%5Cb", "", `/C:/a\b`},
		{"file:///C:/bad%zz", "", ""},
		{"file:///C:/bad%ff", "", ""},
		{"file:///C:/a/../b/./c", `C:\b\c`, "/C:/b/c"},
		{"file:///C:/a/%2E%2e/c/.", `C:\c\`, "/C:/c/"},
		{"file:///C:/../../x", `C:\x`, "/C:/x"},
		{"file:///../x", "", "/x"},
		{"file:///", "", "/"},
	} {
		for _, windows := range []bool{true, false} {
			want := c.posix
			if windows {
				want = c.windows
			}
			got, err := fileURLPath(c.href, windows)
			if got != want || (err == nil) != (want != "") {
				t.Errorf("%s (windows: %v): got %q, %v want %q", c.href, windows, got, err, want)
			}
		}
	}
}
