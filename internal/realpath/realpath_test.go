package realpath

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestOf(t *testing.T) {
	dir, err := Of(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "Real", strings.Repeat("long", 40), "a.txt")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, filepath.Join(dir, "Real")).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v %s", err, out)
		}
	} else if err := os.Symlink("Real", link); err != nil {
		t.Fatal(err)
	}
	through := filepath.Join(link, strings.Repeat("long", 40), "a.txt")
	if runtime.GOOS == "windows" {
		through = strings.ToUpper(through)
	}
	if got, err := Of(through); err != nil || got != file {
		t.Fatalf("got %q, %v, want %q", got, err, file)
	}
	if _, err := Of(filepath.Join(link, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a missing file: %v", err)
	}
}
