package tools

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/durable/env"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/durable/internal/imagetest"
)

// pi's tools-path-utils.test.ts.

const (
	cjk             = "会議\u3000メモ.md"
	cjkPlain        = "会議 メモ.md"
	nbsp            = "my\u00a0notes.md"
	nbspPlain       = "my notes.md"
	screenshot      = "Screenshot 2024-01-01 at 10.00.00\u202fAM.png"
	screenshotPlain = "Screenshot 2024-01-01 at 10.00.00 AM.png"
)

func read(t *testing.T, e env.ExecutionEnv, path string) string {
	t.Helper()
	result, err := run(context.Background(), NewReadTool(ReadToolOptions{}), map[string]any{"path": path}, e)
	if err != nil {
		t.Fatalf("read %+q: %v", path, err)
	}
	return textOutput(result)
}

func edit(e env.ExecutionEnv, path string) (string, error) {
	result, err := run(context.Background(), NewEditTool(), map[string]any{
		"path": path, "edits": []any{map[string]any{"oldText": "before", "newText": "after"}},
	}, e)
	return textOutput(result) + mustDetails(result.Details), err
}

func mustDetails(details any) string {
	if d, ok := details.(*EditToolDetails); ok && d != nil {
		return "\n" + d.Patch
	}
	if d, ok := details.(EditToolDetails); ok {
		return "\n" + d.Patch
	}
	return ""
}

func fileURL(path string) string {
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return "file://" + (&url.URL{Path: slashed}).EscapedPath()
}

func TestPathsNamedAsWritten(t *testing.T) {
	for _, names := range [][2]string{{cjk, cjkPlain}, {nbsp, nbspPlain}, {screenshot, screenshotPlain}, {"@notes.txt", "notes.txt"}} {
		name, plain := names[0], names[1]
		e := newEnv(t)
		mustWrite(t, e, name, "before: real")
		mustWrite(t, e, plain, "before: sibling")
		if got := read(t, e, name); got != "before: real" {
			t.Fatalf("%+q: read %q", name, got)
		}
		if _, err := edit(e, name); err != nil {
			t.Fatal(err)
		}
		if got := mustRead(t, e, name) + "|" + mustRead(t, e, plain); got != "after: real|before: sibling" {
			t.Fatalf("%+q: edited %q", name, got)
		}
		// A write takes the name exactly, beside its sibling.
		e = newEnv(t)
		mustWrite(t, e, plain, "sibling")
		if _, err := run(context.Background(), NewWriteTool(), map[string]any{"path": name, "content": "written"}, e); err != nil {
			t.Fatal(err)
		}
		if got := mustRead(t, e, name) + "|" + mustRead(t, e, plain); got != "written|sibling" {
			t.Fatalf("%+q: wrote %q", name, got)
		}
	}
}

func TestPathsFoundByAnotherSpelling(t *testing.T) {
	e := newEnv(t)
	mustWrite(t, e, screenshot, "shot")
	mustWrite(t, e, cjkPlain, "before: memo")
	mustWrite(t, e, "Capture d\u2019\u00e9cran 1.png", "capture")
	dir, _ := e.AbsolutePath(context.Background(), ".")
	for path, want := range map[string]string{
		screenshotPlain:                   "shot",
		cjk:                               "before: memo",
		"Capture d'\u00e9cran\u00a01.png": "capture",
		fileURL(filepath.Join(dir, screenshotPlain)): "shot",
	} {
		if got := read(t, e, path); got != want {
			t.Errorf("%+q: read %q, want %q", path, got, want)
		}
	}
	// Messages and the patch name the spelling found.
	text, err := edit(e, cjk)
	if err != nil || !strings.HasPrefix(text, "Successfully replaced 1 block(s) in "+cjkPlain+".\n") || strings.Contains(text, cjk) {
		t.Fatalf("edit: %q, %v", text, err)
	}
	if strings.Count(text, cjkPlain) < 2 {
		t.Fatalf("the patch does not name the file: %q", text)
	}
	// Nothing found: the failure is on the path as written.
	_, err = run(context.Background(), NewReadTool(ReadToolOptions{}), map[string]any{"path": nbsp}, e)
	if err == nil || !strings.Contains(err.Error(), nbsp) {
		t.Fatalf("a missing file: %v", err)
	}
}

func TestAFolderNamedAsWrittenWins(t *testing.T) {
	e := newEnv(t)
	mustWrite(t, e, cjkPlain, "before")
	dir, _ := e.AbsolutePath(context.Background(), cjk)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := edit(e, cjk); err == nil || mustRead(t, e, cjkPlain) != "before" {
		t.Fatalf("edited the sibling (%v)", err)
	}
}

// pathEnv places paths under /work and answers Exists, recording both.
type pathEnv struct {
	env.ExecutionEnv
	exists        func(path string) (bool, error)
	placed, asked []string
}

func (e *pathEnv) AbsolutePath(_ context.Context, path string) (string, error) {
	e.placed = append(e.placed, path)
	return "/work/" + path, nil
}

func (e *pathEnv) Exists(_ context.Context, path string) (bool, error) {
	e.asked = append(e.asked, path)
	return e.exists(path)
}

func TestSpellingsAreTriedInOrderAndOnce(t *testing.T) {
	forms := func(path string) []string {
		nfd := norm.NFD.String(path)
		return []string{path, strings.Replace(path, " AM.", "\u202fAM.", 1), nfd,
			strings.ReplaceAll(path, "'", "\u2019"), strings.ReplaceAll(nfd, "'", "\u2019")}
	}
	path := "d'\u00e9\u3000 AM.txt"
	names := append(forms(path), forms("d'\u00e9  AM.txt")...)
	for hit := 0; hit <= len(names); hit++ {
		e := &pathEnv{}
		e.exists = func(string) (bool, error) { return len(e.asked) == hit+1, nil }
		found, err := resolveReadToolPath(context.Background(), e, path)
		want := path // nothing found: as written
		if hit < len(names) {
			want = names[hit]
		}
		if err != nil || found != (toolPath{spelling: want, absolute: "/work/" + want}) {
			t.Fatalf("hit %d: %+q, %v", hit, found, err)
		}
		// Each is placed only once the ones before it named nothing.
		if tried := names[:min(hit+1, len(names))]; !slices.Equal(e.placed, tried) || len(e.asked) != len(tried) {
			t.Fatalf("hit %d: placed %+q, asked %+q", hit, e.placed, e.asked)
		}
	}
}

func TestReadNamesTheSpellingFound(t *testing.T) {
	e := newEnv(t)
	mustWrite(t, e, "pic a.png", string(imagetest.Encode(4, 4, "png")))
	result, err := run(context.Background(), NewReadTool(ReadToolOptions{}), map[string]any{"path": "pic\u3000a.png"}, e)
	if err != nil {
		t.Fatal(err)
	}
	if got := diagnosticText(result); got != "Read image file pic a.png [image/png]." {
		t.Fatalf("diagnostics = %q", got)
	}
}

// foldingEnv places two spellings of a name at one place.
type foldingEnv struct{ pathEnv }

func (e *foldingEnv) AbsolutePath(ctx context.Context, path string) (string, error) {
	return e.pathEnv.AbsolutePath(ctx, norm.NFC.String(path))
}

func TestAPlaceIsAskedAboutOnce(t *testing.T) {
	e := &foldingEnv{pathEnv{exists: func(string) (bool, error) { return false, nil }}}
	if _, err := resolveReadToolPath(context.Background(), e, "\u00e9\u3000x"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"/work/\u00e9\u3000x", "/work/\u00e9 x"}; !slices.Equal(e.asked, want) {
		t.Fatalf("asked %+q, want %+q", e.asked, want)
	}
}

func TestPathLookupsThatEndEarly(t *testing.T) {
	// One spelling: not looked up at all.
	e := &pathEnv{exists: func(string) (bool, error) { return true, nil }}
	if found, err := resolveReadToolPath(context.Background(), e, "plan.md"); err != nil || found.absolute != "/work/plan.md" || len(e.asked) != 0 {
		t.Fatalf("%v, %v, asked %q", found, err, e.asked)
	}
	// A failing check ends the lookup, whichever spelling it fails on.
	offline := errors.New("offline")
	for failing := 1; failing <= 2; failing++ {
		e := &pathEnv{}
		e.exists = func(string) (bool, error) {
			if len(e.asked) == failing {
				return false, offline
			}
			return false, nil
		}
		if _, err := resolveReadToolPath(context.Background(), e, "10\u202fAM.txt"); !errors.Is(err, offline) || len(e.asked) != failing {
			t.Fatalf("failing check %d: %v, asked %q", failing, err, e.asked)
		}
	}
	// A URL's other forms are URLs; a malformed one is an ordinary path.
	for path, want := range map[string][]string{
		"file:///C:/notes/10%20AM.txt": {"file:///C:/notes/10%20AM.txt", "file:///C:/notes/10%E2%80%AFAM.txt"},
		"file:///bad%zz\u3000x":        {"file:///bad%zz\u3000x", "file:///bad%zz x"},
	} {
		e := &pathEnv{exists: func(string) (bool, error) { return false, nil }}
		if _, err := resolveReadToolPath(context.Background(), e, path); err != nil || !slices.Equal(e.placed, want) {
			t.Fatalf("placed %+q, %v", e.placed, err)
		}
	}
}
