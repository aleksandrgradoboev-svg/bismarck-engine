package coding

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/agent"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
)

// Lines an edit does not touch keep their endings, whichever comes first in
// the file (pi d448c51e, #8544).
func TestEditKeepsMixedLineEndings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	for before, want := range map[string]string{
		"a\nTARGET\r\nc":              "a\nX\r\nY\r\nc",
		"\uFEFFa\r\nb\nTARGET\nc\r\n": "\uFEFFa\r\nb\nX\nY\nc\r\n",
		"a\nTARGET\nc":                "a\nX\nY\nc",
	} {
		if err := os.WriteFile(path, []byte(before), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := run(t, editTool(dir), map[string]any{
			"path":  "f.txt",
			"edits": []any{map[string]any{"oldText": "TARGET", "newText": "X\nY"}},
		}); err != nil {
			t.Fatal(err)
		}
		if data, _ := os.ReadFile(path); string(data) != want {
			t.Errorf("%q became %q, want %q", before, data, want)
		}
	}
}

// ---------------------------------------------------------------------------
// edit: prepareArguments — stringified edits + legacy oldText/newText.
// Like pi, the shim runs as the harness's pre-validation PrepareArguments hook
// (loop.go), not inside Execute, so these go through the same
// PrepareArguments → ValidateToolArguments → Execute pipeline as the loop.
// ---------------------------------------------------------------------------

// runViaHarnessPipeline mimics agent/loop.go prepareToolCall: PrepareArguments,
// then schema validation, then Execute.
func runViaHarnessPipeline(t *testing.T, tool agent.AgentTool, args map[string]any) (agent.AgentToolResult, error) {
	t.Helper()
	prepared := args
	if tool.PrepareArguments != nil {
		if newArgs := tool.PrepareArguments(args); newArgs != nil {
			prepared = newArgs
		}
	}
	validated, err := ai.ValidateToolArguments(
		ai.Tool{Name: tool.Name, Description: tool.Description, Parameters: tool.Parameters},
		ai.ToolCall{ID: "id", Name: tool.Name, Arguments: prepared},
	)
	if err != nil {
		return agent.AgentToolResult{}, err
	}
	return tool.Execute(context.Background(), "id", validated, func(agent.AgentToolResult) {})
}

func TestEditStringifiedEdits(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "f.txt"), []byte("hello world\n"), 0o644)
	_, err := runViaHarnessPipeline(t, editTool(dir), map[string]any{
		"path":  "f.txt",
		"edits": `[{"oldText":"world","newText":"there"}]`, // JSON string, not array
	})
	if err != nil {
		t.Fatalf("stringified edits should pass validation end-to-end: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "f.txt"))
	if string(data) != "hello there\n" {
		t.Fatalf("stringified edit not applied: %q", data)
	}
}

func TestEditLegacyOldNewText(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "f.txt"), []byte("foo bar\n"), 0o644)
	_, err := runViaHarnessPipeline(t, editTool(dir), map[string]any{
		"path":    "f.txt",
		"oldText": "bar",
		"newText": "baz",
	})
	if err != nil {
		t.Fatalf("legacy oldText/newText should pass validation end-to-end: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "f.txt"))
	if string(data) != "foo baz\n" {
		t.Fatalf("legacy edit not applied: %q", data)
	}
}

// NFKC fuzzy match: full-width chars in the file match an ASCII oldText.
func TestEditNFKCFuzzyMatch(t *testing.T) {
	dir := t.TempDir()
	// "ＡＢＣ" are full-width A B C (U+FF21..). NFKC folds them to "ABC".
	os.WriteFile(filepath.Join(dir, "f.txt"), []byte("x ＡＢＣ y\n"), 0o644)
	_, err := run(t, editTool(dir), map[string]any{
		"path":  "f.txt",
		"edits": []any{map[string]any{"oldText": "ABC", "newText": "Z"}},
	})
	if err != nil {
		t.Fatalf("NFKC fuzzy match should match full-width vs ascii: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "f.txt"))
	if !strings.Contains(string(data), "Z") {
		t.Fatalf("NFKC edit not applied: %q", data)
	}
}

// ---------------------------------------------------------------------------
// resolveToCwd
// ---------------------------------------------------------------------------

func TestResolveToCwdTilde(t *testing.T) {
	home, _ := os.UserHomeDir()
	got, err := resolveToCwd("~/sub/f.txt", "/base")
	want := filepath.Join(home, "sub", "f.txt")
	if err != nil || got != want {
		t.Fatalf("~ expansion: got %q, %v want %q", got, err, want)
	}
}

// A leading "@" and Unicode spaces are part of a name (upstream 7d0211f5,
// d5d8eb72).
func TestResolveToCwdKeepsTheNameAsWritten(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"@rel", "my\u00a0file.txt", "会議\u3000メモ.md"} {
		got, err := resolveToCwd(name, dir)
		if want := filepath.Join(dir, name); err != nil || got != want {
			t.Fatalf("got %q, %v want %q", got, err, want)
		}
	}
}

// ---------------------------------------------------------------------------
// bash: partial-last-line footer (single giant line, pi bash.ts:358-360)
// ---------------------------------------------------------------------------

func TestBashPartialLastLineFooter(t *testing.T) {
	dir := t.TempDir()
	// One giant line with no newlines, larger than the 50KB byte cap.
	size := DefaultMaxBytes + 5000
	r, err := run(t, bashTool(dir, nil), map[string]any{
		"command": "printf 'x%.0s' $(seq 1 " + strconv.Itoa(size) + ")",
	})
	if err != nil {
		t.Fatal(err)
	}
	text := resultText(r)
	if !strings.Contains(text, "[Showing last ") || !strings.Contains(text, " of line 1 (line is ") {
		t.Fatalf("expected partial-last-line footer, got tail: %q", tail(text))
	}
	if !strings.Contains(text, "Full output: ") {
		t.Fatalf("expected Full output path in footer: %q", tail(text))
	}
}

func tail(s string) string {
	if len(s) <= 300 {
		return s
	}
	return "..." + s[len(s)-300:]
}
