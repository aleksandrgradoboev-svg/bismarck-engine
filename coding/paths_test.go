package coding

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/agent"
)

// pi's "tool paths with Unicode spaces" (tools.test.ts) and path-utils tests.

const (
	cjk             = "会議\u3000メモ.md"
	cjkPlain        = "会議 メモ.md"
	screenshot      = "Screenshot 2024-01-01 at 10.00.00\u202fAM.txt"
	screenshotPlain = "Screenshot 2024-01-01 at 10.00.00 AM.txt"
)

func folder(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func fileText(t *testing.T, parts ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(parts...))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func fileURL(path string) string {
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return "file://" + (&url.URL{Path: slashed}).EscapedPath()
}

func editArgs(path string) map[string]any {
	return map[string]any{"path": path, "edits": []any{map[string]any{"oldText": "before", "newText": "after"}}}
}

func mustRun(t *testing.T, tool agent.AgentTool, args map[string]any) string {
	t.Helper()
	r, err := run(t, tool, args)
	if err != nil {
		t.Fatal(err)
	}
	return resultText(r)
}

func TestPathNamedAsWrittenWins(t *testing.T) {
	for _, name := range []string{cjk, "my\u00a0notes.md", screenshot, "@at.md"} {
		plain := strings.TrimPrefix(strings.NewReplacer("\u3000", " ", "\u00a0", " ", "\u202f", " ").Replace(name), "@")
		dir := folder(t, map[string]string{name: "before: real", plain: "before: sibling"})
		if got := mustRun(t, readTool(dir), map[string]any{"path": name}); got != "before: real" {
			t.Fatalf("%+q: read %q", name, got)
		}
		mustRun(t, editTool(dir), editArgs(name))
		if got := fileText(t, dir, name) + "|" + fileText(t, dir, plain); got != "after: real|before: sibling" {
			t.Fatalf("%+q: edited %q", name, got)
		}
		os.Remove(filepath.Join(dir, name))
		mustRun(t, writeTool(dir), map[string]any{"path": name, "content": "written"})
		if got := fileText(t, dir, name) + "|" + fileText(t, dir, plain); got != "written|before: sibling" {
			t.Fatalf("%+q: wrote %q", name, got)
		}
	}
}

func TestPathFoundByAnotherSpelling(t *testing.T) {
	dir := folder(t, map[string]string{
		screenshot: "before: shot", cjkPlain: "before: memo", "d\u2019e\u0301tat.txt": "curly nfd",
	})
	if got := mustRun(t, readTool(dir), map[string]any{"path": "d'\u00e9tat.txt"}); got != "curly nfd" {
		t.Fatalf("read %q", got)
	}
	// Messages name the spelling found.
	if got := mustRun(t, editTool(dir), editArgs(cjk)); got != "Successfully replaced 1 block(s) in "+cjkPlain+"." {
		t.Fatalf("edit said %q", got)
	}
	mustRun(t, editTool(dir), editArgs(fileURL(filepath.Join(dir, screenshotPlain))))
	if got := fileText(t, dir, screenshot); got != "after: shot" {
		t.Fatalf("edited %q", got)
	}
	// A write never picks an existing variant.
	mustRun(t, writeTool(dir), map[string]any{"path": screenshotPlain, "content": "new"})
	if got := fileText(t, dir, screenshot) + "|" + fileText(t, dir, screenshotPlain); got != "after: shot|new" {
		t.Fatalf("wrote %q", got)
	}
}

func TestSearchPathFoundByAnotherSpelling(t *testing.T) {
	dir := folder(t, map[string]string{"my folder/a.txt": "needle"})
	written := "my\u00a0folder"
	for _, c := range []struct {
		tool agent.AgentTool
		args map[string]any
		want string
	}{
		{lsTool(dir), map[string]any{}, "a.txt"},
		{findTool(dir), map[string]any{"pattern": "*.txt"}, "a.txt"},
		{grepTool(dir), map[string]any{"pattern": "needle"}, "a.txt:1: needle"},
	} {
		c.args["path"] = written
		if got := mustRun(t, c.tool, c.args); got != c.want {
			t.Fatalf("%s: got %q", c.tool.Name, got)
		}
		// An entry named as written wins, even one that can't be searched.
		c.args["path"] = "no\u00a0such"
		_, err := run(t, c.tool, c.args)
		if want := "Path not found: " + filepath.Join(dir, "no\u00a0such"); err == nil || err.Error() != want {
			t.Fatalf("%s: got %v, want %s", c.tool.Name, err, want)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, written), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := mustRun(t, lsTool(dir), map[string]any{"path": written}); got != "(empty directory)" {
		t.Fatalf("listed the sibling: %q", got)
	}
}

func TestFolderNamedAsWrittenIsNotSkipped(t *testing.T) {
	dir := folder(t, map[string]string{cjkPlain: "before"})
	os.Mkdir(filepath.Join(dir, cjk), 0o755)
	if _, err := run(t, readTool(dir), map[string]any{"path": cjk}); err == nil {
		t.Fatal("read the sibling")
	}
	if _, err := run(t, editTool(dir), editArgs(cjk)); err == nil || fileText(t, dir, cjkPlain) != "before" {
		t.Fatalf("edited the sibling (%v)", err)
	}
}

// A link whose target is gone is an entry too.
func TestDanglingLinkNamedAsWrittenIsNotSkipped(t *testing.T) {
	dir := folder(t, map[string]string{cjkPlain + "/a.txt": "sibling", "gone/x": ""})
	// Renamed into place: cmd takes U+3000 for a space.
	linkFolder(t, filepath.Join(dir, "gone"), filepath.Join(dir, "link"))
	if err := os.Rename(filepath.Join(dir, "link"), filepath.Join(dir, cjk)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "gone")); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []agent.AgentTool{lsTool(dir), findTool(dir), grepTool(dir)} {
		got, err := run(t, tool, map[string]any{"path": cjk, "pattern": "sibling"})
		if want := "Path not found: " + filepath.Join(dir, cjk); err == nil || err.Error() != want {
			t.Errorf("%s: %q, %v, want %s", tool.Name, resultText(got), err, want)
		}
	}
}

// What Windows calls a bad name is a name of nothing, as in Node.
func TestImpossibleNamesAreMissing(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"plain", "a?b", "a?b\u3000c", "a|b\u3000c", "a<b>/c\u3000d"} {
		for _, tool := range []agent.AgentTool{lsTool(dir), findTool(dir), grepTool(dir)} {
			_, err := run(t, tool, map[string]any{"path": name, "pattern": "x"})
			if err == nil || !strings.HasPrefix(err.Error(), "Path not found: ") {
				t.Errorf("%s %+q: %v", tool.Name, name, err)
			}
		}
		_, err := run(t, editTool(dir), editArgs(name))
		if want := "Could not edit file: " + name + ". Error code: ENOENT."; err == nil || err.Error() != want {
			t.Errorf("edit %+q: %v", name, err)
		}
	}
}

func TestRootedPathWithoutADrive(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("no drives")
	}
	want, _ := filepath.Abs(`\work\a`)
	if got, err := resolveToCwd("/work/a", `Q:\elsewhere`); err != nil || got != want {
		t.Fatalf("got %q, %v, want %q", got, err, want)
	}
}

func pngFile(t *testing.T) string {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestReadNamesTheSpellingFound(t *testing.T) {
	dir := folder(t, map[string]string{
		"pic a.png": pngFile(t), "long a.txt": strings.Repeat("x", DefaultMaxBytes+1),
	})
	for _, name := range []string{"pic a.png", "long a.txt"} {
		got := mustRun(t, readTool(dir), map[string]any{"path": strings.Replace(name, " ", "\u3000", 1)})
		if !strings.Contains(got, name) || strings.Contains(got, "\u3000") {
			t.Errorf("%s: %.200q", name, got)
		}
	}
}

func TestEditWithoutAnAccessCheck(t *testing.T) {
	var written string
	tool := editToolOps("/work", &EditOperations{
		ReadFile:  func(context.Context, string) ([]byte, error) { return []byte("before"), nil },
		WriteFile: func(_ context.Context, p, _ string) error { written = p; return nil },
	})
	mustRun(t, tool, editArgs("a\u3000b"))
	if written != place(t, "a\u3000b") {
		t.Fatalf("edited %q", written)
	}
}

func TestOnlyTheGivenSpellingIsVaried(t *testing.T) {
	root := folder(t, map[string]string{"O\u2019Brien/plan.md": "before", "O'Brien/x": ""})
	cwd := filepath.Join(root, "O'Brien")
	if _, err := run(t, editTool(cwd), editArgs("plan.md")); err == nil {
		t.Fatal("found a file beside the working folder")
	}
	candidates, err := readCandidates("plan.md", cwd)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("candidates = %v, %v", candidates, err)
	}
}

func TestMalformedFileURLIsReported(t *testing.T) {
	dir := t.TempDir()
	for _, tool := range []agent.AgentTool{readTool(dir), editTool(dir), writeTool(dir), lsTool(dir), findTool(dir), grepTool(dir)} {
		args := editArgs("file:///C:/bad%zz.md")
		args["content"], args["pattern"] = "", "x"
		if _, err := run(t, tool, args); err == nil || err.Error() != "URI malformed" {
			t.Errorf("%s: got %v", tool.Name, err)
		}
	}
	if _, err := StartSessionIn("file:///C:/bad%zz", dir, nil); err == nil {
		t.Error("a session was stored under a malformed URL")
	}
}

func TestNormalizeWindowsShellPath(t *testing.T) {
	for path, want := range map[string]string{
		"/c/work/a.txt": `C:\work\a.txt`, "/mnt/d/a b": `D:\a b`, "/cygdrive/E/x": `E:\x`,
		"/c": `C:\`, "/MNT/c": `C:\`, "/mnt": "/mnt", "/mnt/": "/mnt/", "/cc/x": "/cc/x", "//c/x": "//c/x",
		`/c\x`: `/c\x`, "c/x": "c/x", "/1/x": "/1/x", "": "",
	} {
		if got := normalizeWindowsShellPath(path); got != want {
			t.Errorf("%q: got %q, want %q", path, got, want)
		}
	}
	if runtime.GOOS != "windows" {
		if got, _ := normalizePath("/c/work"); got != "/c/work" {
			t.Errorf("changed a POSIX path to %q", got)
		}
		return
	}
	dir := folder(t, map[string]string{"a.txt": "text"})
	shell := "/" + strings.ToLower(dir[:1]) + filepath.ToSlash(dir[2:]) + "/a.txt"
	if got := mustRun(t, readTool(t.TempDir()), map[string]any{"path": shell}); got != "text" {
		t.Errorf("read %q through %s", got, shell)
	}
}

func place(t *testing.T, spelling string) string {
	t.Helper()
	p, err := resolveToCwd(spelling, "/work")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// lookupCandidates is a path with two spellings, and their places.
func lookupCandidates(t *testing.T) ([]pathCandidate, []string) {
	t.Helper()
	candidates, err := readCandidates("a\u3000b", "/work")
	if err != nil || len(candidates) != 2 {
		t.Fatalf("candidates = %v, %v", candidates, err)
	}
	return candidates, []string{place(t, "a\u3000b"), place(t, "a b")}
}

func TestFindExistingStopsOnAnyFailureButAbsence(t *testing.T) {
	candidates, places := lookupCandidates(t)
	offline := errors.New("offline")
	failures := []error{offline, os.ErrPermission}
	if runtime.GOOS != "windows" {
		// A file where a folder was expected is an entry. Windows does not
		// tell it from a missing path.
		failures = append(failures, syscall.ENOTDIR)
	}
	for _, failure := range failures {
		var asked []string
		lookup, err := findExisting(context.Background(), candidates, func(p string) (bool, bool, error) {
			asked = append(asked, p)
			return false, false, failure
		})
		if err != nil || lookup.kind != lookupFailed || lookup.err != failure || !slices.Equal(asked, places[:1]) {
			t.Fatalf("%v: %+v, %v, asked %q", failure, lookup, err, asked)
		}
	}
	lookup, err := findExisting(context.Background(), candidates, func(p string) (bool, bool, error) {
		return false, false, &os.PathError{Op: "open", Path: p, Err: syscall.ENOENT}
	})
	var absence *os.PathError
	if err != nil || lookup.kind != lookupMissing || lookup.candidate != candidates[0] || !errors.As(lookup.err, &absence) || absence.Path != places[0] {
		t.Fatalf("%+v, %v", lookup, err)
	}
}

// Custom operations are asked about each spelling, once: the lookup's answer
// is the check.
func TestCustomOperationsAreTheLookup(t *testing.T) {
	_, places := lookupCandidates(t)
	var asked []string
	exists := func(_ context.Context, p string) (bool, error) {
		asked = append(asked, p)
		return p == places[1], nil
	}
	access := func(ctx context.Context, p string) error {
		if found, _ := exists(ctx, p); !found {
			return os.ErrNotExist
		}
		return nil
	}
	read := func(_ context.Context, p string) ([]byte, error) { return []byte("before " + filepath.Base(p)), nil }
	written := ""
	for _, c := range []struct {
		tool agent.AgentTool
		want string
	}{
		{readToolOps("/work", &ReadOperations{Access: access, ReadFile: read}, nil), "before a b"},
		{editToolOps("/work", &EditOperations{Access: access, ReadFile: read, WriteFile: func(_ context.Context, p, _ string) error {
			written = p
			return nil
		}}), "Successfully replaced 1 block(s) in a b."},
		{lsToolOps("/work", &LsOperations{
			Exists:  exists,
			Stat:    func(context.Context, string) (bool, error) { return true, nil },
			Readdir: func(_ context.Context, p string) ([]string, error) { return []string{filepath.Base(p)}, nil },
		}), "a b/"},
		{findToolOps("/work", &FindOperations{Exists: exists, Glob: func(_ context.Context, pattern, p string, _ []string, _ int) ([]string, error) {
			return []string{filepath.Join(p, pattern)}, nil
		}}), "x"},
		{grepToolOps("/work", &GrepOperations{
			IsDirectory: func(ctx context.Context, p string) (bool, error) { return false, access(ctx, p) },
			ReadFile:    read,
		}), "a b:1: before a b"},
	} {
		asked = nil
		args := editArgs("a\u3000b")
		args["pattern"] = "x"
		if c.tool.Name == "grep" {
			args["pattern"] = "before"
		}
		if got := mustRun(t, c.tool, args); got != c.want {
			t.Errorf("%s: got %q, want %q", c.tool.Name, got, c.want)
		}
		if !slices.Equal(asked, places) {
			t.Errorf("%s: asked %q", c.tool.Name, asked)
		}
	}
	if written != places[1] {
		t.Errorf("edited %q", written)
	}
}

// A single spelling is not looked up, only checked by the tool; and nothing is
// asked once the call is aborted.
func TestChecksOfASingleSpellingAndAfterAnAbort(t *testing.T) {
	for _, path := range []string{"plain", "a\u3000b", "a\u3000b exists"} {
		// The check that sees the abort may still have found the file.
		found := strings.HasSuffix(path, "exists")
		missing := os.ErrNotExist
		if found {
			missing = nil
		}
		for _, name := range []string{"read", "edit", "ls", "find", "grep"} {
			ctx, cancel := context.WithCancel(context.Background())
			checks, later := 0, 0
			check := func() { checks++; cancel() }
			var tool agent.AgentTool
			switch name {
			case "read":
				tool = readToolOps("/work", &ReadOperations{
					Access:   func(context.Context, string) error { check(); return missing },
					ReadFile: func(context.Context, string) ([]byte, error) { later++; return nil, nil },
				}, nil)
			case "edit":
				tool = editToolOps("/work", &EditOperations{
					Access:   func(context.Context, string) error { check(); return missing },
					ReadFile: func(context.Context, string) ([]byte, error) { later++; return nil, nil },
				})
			case "ls":
				tool = lsToolOps("/work", &LsOperations{
					Exists: func(context.Context, string) (bool, error) { check(); return found, nil },
					Stat:   func(context.Context, string) (bool, error) { later++; return true, nil },
				})
			case "find":
				tool = findToolOps("/work", &FindOperations{
					Exists: func(context.Context, string) (bool, error) { check(); return found, nil },
					Glob:   func(context.Context, string, string, []string, int) ([]string, error) { later++; return nil, nil },
				})
			case "grep":
				tool = grepToolOps("/work", &GrepOperations{
					IsDirectory: func(context.Context, string) (bool, error) { check(); return false, missing },
					ReadFile:    func(context.Context, string) ([]byte, error) { later++; return nil, nil },
				})
			}
			args := editArgs(path)
			args["pattern"] = "x"
			_, err := tool.Execute(ctx, "1", args, nil)
			if !errors.Is(err, errOperationAborted) || checks != 1 || later != 0 {
				t.Errorf("%s %+q: %v, %d checks, %d later calls", name, path, err, checks, later)
			}
			// Aborted before the call, nothing is asked at all.
			checks = 0
			if _, err := tool.Execute(ctx, "1", args, nil); !errors.Is(err, errOperationAborted) || checks != 0 {
				t.Errorf("%s %+q aborted before: %v, %d checks", name, path, err, checks)
			}
		}
	}
}

func TestFailedChecksAreNotReportedAsAMiss(t *testing.T) {
	offline := errors.New("offline")
	for _, path := range []string{"plain", "a\u3000b"} {
		abs := place(t, path)
		exists := func(context.Context, string) (bool, error) { return false, offline }
		for _, tool := range []agent.AgentTool{
			lsToolOps("/work", &LsOperations{Exists: exists}),
			findToolOps("/work", &FindOperations{Exists: exists}),
			grepToolOps("/work", &GrepOperations{IsDirectory: exists}),
		} {
			_, err := run(t, tool, map[string]any{"path": path, "pattern": "x"})
			if want := "Could not check " + abs + ": offline"; err == nil || err.Error() != want || !errors.Is(err, offline) {
				t.Errorf("%s: got %v, want %s", tool.Name, err, want)
			}
		}
		for want, failure := range map[string]error{"offline": offline, "Error code: EIO": syscall.EIO, "Error code: ELOOP": syscall.ELOOP} {
			tool := editToolOps("/work", &EditOperations{Access: func(context.Context, string) error { return failure }})
			_, err := run(t, tool, editArgs(path))
			if want := "Could not edit file: " + path + ". " + want + "."; err == nil || err.Error() != want {
				t.Errorf("edit: got %v, want %s", err, want)
			}
		}
	}
}

// Edits and writes of one file run in the order requested, whichever spelling
// names it.
func TestEditIsQueuedOnEverySpelling(t *testing.T) {
	dir := folder(t, map[string]string{cjkPlain: "before"})
	reading, release := make(chan struct{}), make(chan struct{})
	ops := DefaultEditOperations()
	readFile := ops.ReadFile
	ops.ReadFile = func(ctx context.Context, p string) ([]byte, error) {
		close(reading)
		<-release
		return readFile(ctx, p)
	}
	edited := make(chan error, 1)
	go func() {
		_, err := editToolOps(dir, &ops).Execute(context.Background(), "1", editArgs(cjk), nil)
		edited <- err
	}()
	<-reading
	var written atomic.Bool
	wrote := make(chan error, 1)
	writeOps := DefaultWriteOperations()
	writeFile := writeOps.WriteFile
	writeOps.WriteFile = func(ctx context.Context, p, content string) error {
		written.Store(true)
		return writeFile(ctx, p, content)
	}
	go func() {
		_, err := writeToolOps(dir, &writeOps).Execute(context.Background(), "2", map[string]any{"path": cjkPlain, "content": "last"}, nil)
		wrote <- err
	}()
	waitQueued(t, 2)
	if written.Load() {
		t.Fatal("the write overtook the edit")
	}
	close(release)
	if err := errors.Join(<-edited, <-wrote); err != nil {
		t.Fatal(err)
	}
	if got := fileText(t, dir, cjkPlain); got != "last" {
		t.Fatalf("file holds %q", got)
	}
}

// waitQueued waits until the queues hold n different tails.
func waitQueued(t *testing.T, n int) {
	t.Helper()
	for {
		mutationMu.Lock()
		tails := map[chan struct{}]bool{}
		for _, tail := range mutationQueues {
			tails[tail] = true
		}
		mutationMu.Unlock()
		if len(tails) >= n {
			return
		}
		if err := t.Context().Err(); err != nil {
			t.Fatal(err)
		}
		runtime.Gosched()
	}
}

func TestMutationQueueKeys(t *testing.T) {
	dir := t.TempDir()
	one, other := filepath.Join(dir, "New.txt"), filepath.Join(dir, "new.txt")
	a, errA := mutationQueueKey(one)
	b, errB := mutationQueueKey(other)
	if errA != nil || errB != nil || (a == b) != (runtime.GOOS == "windows") {
		t.Fatalf("%q %v, %q %v", a, errA, b, errB)
	}
	// A link to its folder is no other file.
	os.WriteFile(one, nil, 0o644)
	link := filepath.Join(t.TempDir(), "link")
	linkFolder(t, dir, link)
	a, errA = mutationQueueKey(one)
	b, errB = mutationQueueKey(filepath.Join(link, "New.txt"))
	if errA != nil || errB != nil || a != b {
		t.Fatalf("%q %v, %q %v", a, errA, b, errB)
	}
	// One mutation naming a file twice does not wait for itself, and leaves
	// nothing behind.
	if _, err := withFileMutationQueues([]string{one, one, other}, func() (int, error) { return 1, nil }); err != nil {
		t.Fatal(err)
	}
	mutationMu.Lock()
	defer mutationMu.Unlock()
	if len(mutationQueues) != 0 {
		t.Fatalf("%d queues remain", len(mutationQueues))
	}
}

// A finished mutation leaves the queue of the ones after it standing.
func TestMutationsQueueBehindTheLastOne(t *testing.T) {
	file := []string{filepath.Join(t.TempDir(), "f")}
	_, releaseFirst, _ := joinMutationQueues(file)
	_, releaseSecond, _ := joinMutationQueues(file)
	releaseFirst()
	waitFor, releaseThird, _ := joinMutationQueues(file)
	if len(waitFor) != 1 {
		t.Fatal("the third mutation does not wait for the second")
	}
	select {
	case <-waitFor[0]:
		t.Fatal("the third mutation runs beside the second")
	default:
	}
	releaseSecond()
	<-waitFor[0]
	releaseThird()
}

func TestOnlyTheWrittenPathMustResolveForTheQueue(t *testing.T) {
	dir := t.TempDir()
	broken, plain := filepath.Join(dir, "a\x00b"), filepath.Join(dir, "plain")
	one := func() (int, error) { return 1, nil }
	if _, err := withFileMutationQueues([]string{plain, broken}, one); err != nil {
		t.Fatalf("another spelling failed the mutation: %v", err)
	}
	if _, err := withFileMutationQueues([]string{broken, plain}, one); err == nil {
		t.Fatal("the written path did not resolve, and nothing said so")
	}
}

// ---------------------------------------------------------------------------
// find and grep
// ---------------------------------------------------------------------------

// linkFolder makes link name target, as a junction on Windows, where symbolic
// links need a privilege.
func linkFolder(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v %s", err, out)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestSearchesInsideALinkedFolder(t *testing.T) {
	dir := folder(t, map[string]string{
		"real [1]/src/a.ts": "needle", "real [1]/pkg/src/b.ts": "needle", "real [1]/.git/HEAD": "", "real [1]/.gitignore": "ignored.ts\n", "real [1]/ignored.ts": "needle",
		"real [1]/nested/.git/HEAD": "", "real [1]/nested/ignored.ts": "needle",
	})
	linkFolder(t, filepath.Join(dir, "real [1]"), filepath.Join(dir, "link"))
	for _, path := range []string{"real [1]", "link"} {
		if got := mustRun(t, findTool(dir), map[string]any{"path": path, "pattern": "src/*.ts"}); got != "src/a.ts" {
			t.Errorf("find in %s: %q", path, got)
		}
		if got := mustRun(t, findTool(dir), map[string]any{"path": path, "pattern": filepath.ToSlash(dir) + "/link/**/*.ts"}); (got == "nested/ignored.ts\npkg/src/b.ts\nsrc/a.ts") != (path == "link") {
			t.Errorf("find an absolute pattern in %s: %q", path, got)
		}
		if got := mustRun(t, grepTool(dir), map[string]any{"path": path, "pattern": "needle", "glob": "src/*.ts"}); got != "src/a.ts:1: needle" {
			t.Errorf("grep in %s: %q", path, got)
		}
		if got := mustRun(t, grepTool(dir), map[string]any{"path": path, "pattern": "needle", "glob": "!./src/*.ts"}); got != "nested/ignored.ts:1: needle\npkg/src/b.ts:1: needle" {
			t.Errorf("grep a negated glob in %s: %q", path, got)
		}
		// A glob that names an ignored file finds it (rg --glob).
		if got := mustRun(t, grepTool(dir), map[string]any{"path": path, "pattern": "needle", "glob": "/ignored.ts"}); got != "ignored.ts:1: needle" {
			t.Errorf("grep an ignored file in %s: %q", path, got)
		}
	}
}

// The rules above the folder a link names apply in it, not those above the
// link.
func TestSearchThroughALinkKeepsTheRepositorysRules(t *testing.T) {
	dir := folder(t, map[string]string{
		"repo/.git/HEAD": "", "repo/.gitignore": "node_modules\n/app/out.ts\n",
		"repo/app/a.ts": "needle", "repo/app/out.ts": "needle", "repo/app/node_modules/b.ts": "needle",
		"other/.git/HEAD": "", "other/.gitignore": "a.ts\n",
	})
	linkFolder(t, filepath.Join(dir, "repo", "app"), filepath.Join(dir, "other", "link"))
	for _, path := range []string{"repo/app", "other/link"} {
		if got := mustRun(t, findTool(dir), map[string]any{"path": path, "pattern": "*.ts"}); got != "a.ts" {
			t.Errorf("find in %s: %q", path, got)
		}
		if got := mustRun(t, grepTool(dir), map[string]any{"path": path, "pattern": "needle"}); got != "a.ts:1: needle" {
			t.Errorf("grep in %s: %q", path, got)
		}
	}
}

// A backslash separates names on Windows and escapes elsewhere.
func TestGrepGlobWithBackslashes(t *testing.T) {
	files := map[string]string{"src/a.ts": "needle", "b.ts": "needle"}
	want := "src/a.ts:1: needle"
	if runtime.GOOS != "windows" {
		files["src*.ts"] = "needle"
		want = "src*.ts:1: needle"
	}
	dir := folder(t, files)
	if got := mustRun(t, grepTool(dir), map[string]any{"pattern": "needle", "glob": `src\*.ts`}); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if runtime.GOOS == "windows" {
		if got := mustRun(t, grepTool(dir), map[string]any{"pattern": "needle", "glob": `!.\src\*.ts`}); got != "b.ts:1: needle" {
			t.Errorf("negated: %q", got)
		}
	}
}

func TestGrepReadsIrregularFiles(t *testing.T) {
	for mode, want := range map[fs.FileMode]bool{
		0o644: true, fs.ModeIrregular | 0o644: true, fs.ModeSymlink: false, fs.ModeNamedPipe: false,
		fs.ModeSocket: false, fs.ModeDevice: false, fs.ModeDevice | fs.ModeCharDevice: false, fs.ModeDir: false,
	} {
		if got := searchable(mode); got != want {
			t.Errorf("searchable(%v) = %v", mode, got)
		}
	}
}

func TestLimitNoticesOnlyWhenMoreExists(t *testing.T) {
	dir := folder(t, map[string]string{"a.txt": "hit\n", "b.txt": "hit\n", "c.txt": "hit\n"})
	for _, tool := range []agent.AgentTool{lsTool(dir), findTool(dir), grepTool(dir)} {
		args := map[string]any{"pattern": "*.txt", "limit": float64(3)}
		if tool.Name == "grep" {
			args["pattern"] = "hit"
		}
		if got := mustRun(t, tool, args); strings.Contains(got, "limit") || strings.Count(got, "\n") != 2 {
			t.Errorf("%s at the limit: %q", tool.Name, got)
		}
		args["limit"] = float64(2)
		if got := mustRun(t, tool, args); !strings.Contains(got, "limit reached. Use limit=4") || strings.Contains(got, "c.txt") {
			t.Errorf("%s over the limit: %q", tool.Name, got)
		}
	}
}

func TestFindAsksCustomGlobForOneMore(t *testing.T) {
	var gotPattern, gotRoot string
	var gotIgnore []string
	var gotLimit int
	found := []string{place(t, "b"), place(t, "a"), place(t, "c")}
	tool := findToolOps("/work", &FindOperations{
		Exists: func(context.Context, string) (bool, error) { return true, nil },
		Glob: func(_ context.Context, pattern, root string, ignore []string, limit int) ([]string, error) {
			gotPattern, gotRoot, gotIgnore, gotLimit = pattern, root, ignore, limit
			return found, nil
		},
	})
	// The order is the operation's own, and the notice has no hint.
	if got := mustRun(t, tool, map[string]any{"pattern": "./*", "limit": float64(2)}); got != "b\na\n\n[2 results limit reached]" {
		t.Fatalf("got %q", got)
	}
	if gotPattern != "./*" || gotRoot != place(t, ".") || gotLimit != 3 || !slices.Equal(gotIgnore, []string{"**/node_modules/**", "**/.git/**"}) {
		t.Fatalf("asked %q in %q, ignoring %q, limit %d", gotPattern, gotRoot, gotIgnore, gotLimit)
	}
	found = nil
	if got := mustRun(t, tool, map[string]any{"pattern": "*"}); got != "No files found matching pattern" {
		t.Fatalf("got %q", got)
	}
}

func TestGrepContext(t *testing.T) {
	dir := folder(t, map[string]string{"f.txt": "1\nhit 2\n3\nhit 4\n5\n6\nhit 7\n8\n", "g.txt": "hit 1\n"})
	for _, c := range []struct {
		context, limit float64
		path, want     string
	}{
		// A line within the context of two matches is shown once.
		{1, 9, "f.txt", "f.txt-1- 1\nf.txt:2: hit 2\nf.txt-3- 3\nf.txt:4: hit 4\nf.txt-5- 5\nf.txt-6- 6\nf.txt:7: hit 7\nf.txt-8- 8"},
		// The last allowed match keeps its trailing context, and a match inside
		// it is shown as context.
		{2, 1, "f.txt", "f.txt-1- 1\nf.txt:2: hit 2\nf.txt-3- 3\nf.txt-4- hit 4\n\n[1 matches limit reached. Use limit=2 for more, or refine pattern]"},
		{1, 2, "f.txt", "f.txt-1- 1\nf.txt:2: hit 2\nf.txt-3- 3\nf.txt:4: hit 4\nf.txt-5- 5\n\n[2 matches limit reached. Use limit=4 for more, or refine pattern]"},
		{1, 3, "f.txt", "f.txt-1- 1\nf.txt:2: hit 2\nf.txt-3- 3\nf.txt:4: hit 4\nf.txt-5- 5\nf.txt-6- 6\nf.txt:7: hit 7\nf.txt-8- 8"},
		// The match that proves the limit may be in another file.
		{1, 3, ".", "f.txt-1- 1\nf.txt:2: hit 2\nf.txt-3- 3\nf.txt:4: hit 4\nf.txt-5- 5\nf.txt-6- 6\nf.txt:7: hit 7\nf.txt-8- 8\n\n[3 matches limit reached. Use limit=6 for more, or refine pattern]"},
		{1e300, 9, "g.txt", "g.txt:1: hit 1"},
		{1e300, 1, "f.txt", "f.txt-1- 1\nf.txt:2: hit 2\nf.txt-3- 3\nf.txt-4- hit 4\nf.txt-5- 5\nf.txt-6- 6\nf.txt-7- hit 7\nf.txt-8- 8\n\n[1 matches limit reached. Use limit=2 for more, or refine pattern]"},
	} {
		got := mustRun(t, grepTool(dir), map[string]any{"pattern": "hit", "path": c.path, "context": c.context, "limit": c.limit})
		if got != c.want {
			t.Errorf("context %v, limit %v:\n got %q\nwant %q", c.context, c.limit, got, c.want)
		}
	}
}

func TestGrepReadsUTF16WithAByteOrderMark(t *testing.T) {
	dir := folder(t, map[string]string{
		"le.txt": "\xff\xfea\x00\r\x00\n\x00\x16\x04\r\x00\n\x00", "be.txt": "\xfe\xff\x00a\x00\n\x04\x16\x00\n", "u8.txt": "\xef\xbb\xbfЖ\n",
		"nul.txt": "Ж\x00\n",
	})
	if got := mustRun(t, grepTool(dir), map[string]any{"pattern": "^Ж$"}); got != "be.txt:2: Ж\nle.txt:2: Ж\nu8.txt:1: Ж" {
		t.Fatalf("got %q", got)
	}
}

// The totals count what the byte cap dropped.
func TestGrepTotalsCountEveryLine(t *testing.T) {
	dir := folder(t, map[string]string{"f.txt": strings.Repeat("hit "+strings.Repeat("x", 400)+"\n", 300)})
	r, err := run(t, grepTool(dir), map[string]any{"pattern": "hit", "limit": float64(1000)})
	if err != nil {
		t.Fatal(err)
	}
	truncation, ok := r.Details.(map[string]any)["truncation"].(TruncationResult)
	if !ok || truncation.TotalLines != 300 || truncation.OutputLines >= 300 {
		t.Fatalf("truncation = %+v", truncation)
	}
}

// ripgrep follows no links while it walks, and searches one that is named.
func TestGrepFollowsNoLinksItWalksOver(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need a privilege")
	}
	dir := folder(t, map[string]string{"a.txt": "needle"})
	if err := os.Symlink("a.txt", filepath.Join(dir, "b.txt")); err != nil {
		t.Fatal(err)
	}
	if got := mustRun(t, grepTool(dir), map[string]any{"pattern": "needle"}); got != "a.txt:1: needle" {
		t.Fatalf("walked: %q", got)
	}
	if got := mustRun(t, grepTool(dir), map[string]any{"pattern": "needle", "path": "b.txt"}); got != "b.txt:1: needle" {
		t.Fatalf("named: %q", got)
	}
}
