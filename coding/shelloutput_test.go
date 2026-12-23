package coding

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/proc"
)

// pi's output-file-failures.test.ts (upstream 943a99e3 and 8209929f, #10585),
// the over-long lines of tools.test.ts (935f0ac0, #12062; 9e960921, #12350) and
// 11613-bash-timeout-after-shell-exit.test.ts (06aa6563).

// printing are operations that print text in 64 KiB chunks.
func printing(text string) *BashOperations {
	return &BashOperations{Exec: func(_ context.Context, _, _ string, o BashExecOptions) (*int, error) {
		for rest := []byte(text); len(rest) > 0; {
			n := min(len(rest), 65536)
			o.OnData(rest[:n])
			rest = rest[n:]
		}
		zero := 0
		return &zero, nil
	}}
}

func numberLines(count int) string {
	var b strings.Builder
	for i := 1; i <= count; i++ {
		b.WriteString(strconv.Itoa(i) + "\n")
	}
	return b.String()
}

func setTempDir(t *testing.T, dir string) {
	t.Helper()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, dir)
	}
}

func dirEntries(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func TestOutputFileFailures(t *testing.T) {
	t.Run("a file that cannot be created", func(t *testing.T) {
		setTempDir(t, filepath.Join(t.TempDir(), "missing"))
		file := openOutputFile("pi-test", ".log")
		file.write([]byte("data"))
		file.close()
		if path, failure := file.result(); path != "" || failure == "" {
			t.Fatalf("result = %q, %q", path, failure)
		}
	})
	t.Run("a partly written file is dropped", func(t *testing.T) {
		dir := t.TempDir()
		setTempDir(t, dir)
		file := openOutputFile("pi-test", ".log")
		file.write([]byte("data"))
		file.f.Close() // later writes fail
		file.write([]byte("more"))
		_, first := file.result()
		file.write([]byte("more"))
		file.close()
		if path, failure := file.result(); path != "" || failure == "" || failure != first {
			t.Fatalf("result = %q, %q, first %q", path, failure, first)
		}
		if n := dirEntries(t, dir); n != 0 {
			t.Fatalf("%d files left", n)
		}
	})
	t.Run("a failure while closing", func(t *testing.T) {
		dir := t.TempDir()
		setTempDir(t, dir)
		file := openOutputFile("pi-test", ".log")
		file.write([]byte("data"))
		file.f.Close()
		file.close()
		if path, failure := file.result(); path != "" || failure == "" || dirEntries(t, dir) != 0 {
			t.Fatalf("result = %q, %q", path, failure)
		}
	})
	t.Run("a saved file ignores writes after closing", func(t *testing.T) {
		setTempDir(t, t.TempDir())
		file := openOutputFile("pi-test", ".log")
		file.write([]byte("data"))
		file.close()
		file.write([]byte("late"))
		file.close()
		path, failure := file.result()
		if data, err := os.ReadFile(path); err != nil || string(data) != "data" || failure != "" {
			t.Fatalf("saved %q, %v, %q", data, err, failure)
		}
	})
}

// Output that cannot be saved is still shown, with the reason instead of a path.
func TestBashKeepsTheOutputTailWhenItCannotBeSaved(t *testing.T) {
	setTempDir(t, filepath.Join(t.TempDir(), "missing"))
	bash := func(text string) (string, map[string]any, BashToolOutput) {
		t.Helper()
		r, err := run(t, CreateBashTool(t.TempDir(), printing(text)), map[string]any{"command": "x"})
		if err != nil {
			t.Fatal(err)
		}
		details, _ := r.Details.(map[string]any)
		return resultText(r), details, r.StructuredContent.(BashToolOutput)
	}

	text, details, out := bash(numberLines(300_000))
	notice := regexp.MustCompile(`\n\n\[Showing lines \d+-300000 of 300000\. Could not save the full output: (.+)\]$`).FindStringSubmatch(text)
	if notice == nil || !strings.Contains(text, "\n299999\n300000\n") {
		t.Fatalf("text ends %q", text[max(0, len(text)-300):])
	}
	if _, ok := details["fullOutputPath"]; ok || details["fullOutputError"] != notice[1] {
		t.Errorf("details %v", details)
	}
	if !out.Truncated || out.FullOutputPath != "" || out.FullOutputError != notice[1] {
		t.Errorf("structured: truncated %t, path %q, error %q", out.Truncated, out.FullOutputPath, out.FullOutputError)
	}
	omitted := regexp.MustCompile(`^\[\.\.\. (\d+) bytes omitted \.\.\.\]\n\n`).FindStringSubmatch(out.Output)
	if omitted == nil || !strings.HasSuffix(out.Output, "299999\n300000\n") {
		t.Fatalf("structured output %q…", out.Output[:min(80, len(out.Output))])
	}
	if n, _ := strconv.Atoi(omitted[1]); n+len(out.Output)-len(omitted[0]) != len(numberLines(300_000)) {
		t.Errorf("%d bytes omitted and %d kept do not add up", n, len(out.Output)-len(omitted[0]))
	}

	// Scripts lose nothing when all of it is still in memory.
	short := numberLines(3000)
	_, details, out = bash(short)
	if details["fullOutputError"] == nil || out.Output != short || out.Truncated || out.FullOutputError != "" {
		t.Errorf("short output: details %v, truncated %t, error %q, %d bytes", details, out.Truncated, out.FullOutputError, len(out.Output))
	}

	// The end of one over-long line is kept for scripts.
	_, _, out = bash(strings.Repeat("x", 300_000) + "\n")
	if !out.Truncated || !regexp.MustCompile(`^\[\.\.\. [1-9]\d* bytes omitted \.\.\.\]\n\nx{1000}[x]*\n$`).MatchString(out.Output) {
		t.Errorf("one long line: %q…", out.Output[:min(80, len(out.Output))])
	}
}

// What a script gets of output that cannot be saved is at most maxBytes, cut
// at a character.
func TestReadRetainedOutputKeepsTheLimit(t *testing.T) {
	setTempDir(t, filepath.Join(t.TempDir(), "missing"))
	acc := newOutputAccumulator(10, 1000, "pi-test")
	acc.append([]byte(strings.Repeat("я", 600)))
	acc.finish()
	acc.closeTempFile()
	content, truncated, err := acc.readFullOutput(101)
	if want := "[... 1100 bytes omitted ...]\n\n" + strings.Repeat("я", 50); err != nil || !truncated || content != want {
		t.Fatalf("readFullOutput = %q, %t, %v", content, truncated, err)
	}
}

func TestBashShowsTheEndOfAnOverLongLastLine(t *testing.T) {
	setTempDir(t, t.TempDir())
	for _, c := range []struct {
		length     int
		eol, after string
	}{
		{219_000, "\n", ""}, {219_000, "\n", "\n"}, // #12062
		{60_000, "\n", "\n\n"}, {219_000, "\n", "\n\n"}, {219_000, "\r\n", "\r\n\r\n"}, // #12350
	} {
		line := strings.Repeat("y", c.length) + "END"
		r, err := run(t, CreateBashTool(t.TempDir(), printing("first line"+c.eol+line+c.after)), map[string]any{"command": "x"})
		if err != nil {
			t.Fatal(err)
		}
		size := len(line)
		if c.eol == "\r\n" {
			size++
		}
		want := `^y{1000}y*END\s*\n\n\[Showing last 50\.0KB of line 2 \(line is ` + regexp.QuoteMeta(FormatSize(size)) + `\)\. Full output: `
		if text := resultText(r); !regexp.MustCompile(want).MatchString(text) {
			t.Errorf("%d bytes then %q: %q … %q", c.length, c.after, text[:min(40, len(text))], text[max(0, len(text)-150):])
		}
		if tr := r.Details.(map[string]any)["truncation"].(TruncationResult); !tr.LastLinePartial || tr.OutputBytes > DefaultMaxBytes {
			t.Errorf("%d bytes then %q: %+v", c.length, c.after, tr.OutputBytes)
		}
	}
}

func TestTruncateTailCutsALineOnlyBeforeBlankLines(t *testing.T) {
	for _, c := range []struct {
		name, content, want string
		partial             bool
	}{
		{"a blank line after it", "aaaaaaaaaaaa\n\n", "aaaaaaaaa\n", true},
		{"spaces after it", "aaaaaaaaaaaa\n  \n", "aaaaaaa\n  ", true},
		{"text after it", "aaaaaaaaaaaa\nb\n", "b", false},
		{"a blank line that does not fit", strings.Repeat(" ", 12) + "\n\n", "", false},
		{"no room left", "aaaaaaaaaaaa\n" + strings.Repeat(" ", 9) + "\n", strings.Repeat(" ", 9), false},
	} {
		tr := TruncateTail(c.content, 100, 10)
		if tr.Content != c.want || tr.LastLinePartial != c.partial || tr.OutputBytes != len(c.want) {
			t.Errorf("%s: %q partial %t (%d bytes), want %q partial %t", c.name, tr.Content, tr.LastLinePartial, tr.OutputBytes, c.want, c.partial)
		}
	}
}

func TestBashExecutionTextSaysWhyTheOutputIsMissing(t *testing.T) {
	for _, c := range []struct{ path, failure, want string }{
		{"/tmp/x.log", "", "[Output truncated. Full output: /tmp/x.log]"},
		{"", "ENOSPC: no space left", "[Output truncated. Could not save the full output: ENOSPC: no space left]"},
		{"", "", "[Output truncated]"},
	} {
		if got := bashExecutionToText("ls", "a", nil, false, true, c.path, c.failure); !strings.HasSuffix(got, "\n\n"+c.want) {
			t.Errorf("%q, want it to end with %q", got, c.want)
		}
	}
	if got := bashExecutionToText("ls", "a", nil, false, false, "", "ENOSPC"); strings.Contains(got, "truncated") {
		t.Errorf("not truncated: %q", got)
	}
}

// shellPause is a short pause between two writes of a background loop. On
// Windows it starts no process: on a busy machine that takes longer than the
// 100ms without output after which a call whose shell has exited ends.
func shellPause() string {
	if runtime.GOOS == "windows" {
		return "read -t 0.02 _ < /dev/zero"
	}
	return "sleep 0.02"
}

func TestBashTimeoutReportsTheShellExit(t *testing.T) {
	bash := bashTool(t.TempDir(), nil)
	_, err := run(t, bash, map[string]any{"command": "(while true; do echo tick; " + shellPause() + "; done) & sleep 0.2; echo boom >&2; exit 3", "timeout": 3})
	want := regexp.MustCompile(`(?s)boom.*\n\nCommand timed out after 3 seconds\. The shell exited with code 3 after [0-2]\.\d seconds, but background processes it started kept writing output until the timeout\.$`)
	if err == nil || !want.MatchString(err.Error()) {
		t.Errorf("after the shell exited: %v", err)
	}
	_, err = run(t, bash, map[string]any{"command": "echo started; sleep 30", "timeout": 0.3})
	if err == nil || !regexp.MustCompile(`^started\s+Command timed out after 0\.3 seconds$`).MatchString(err.Error()) {
		t.Errorf("while the shell runs: %v", err)
	}
}

// Beyond pi: an abort or a timeout ends the call although a background process
// outside the reach of the kill keeps writing.
func TestBashEndsWhenAWriterSurvivesTheKill(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no process gets out of the job of its command")
	}
	writer := `trap "" PIPE; ` + "i=0; while [ ! -e stop ] && [ $i -lt 400 ]; do echo tick; i=$((i+1)); sleep 0.05; done; echo > stopped"
	command := "setsid sh -c '" + writer + "' & exit 0"
	if _, err := getShellConfig(); err != nil {
		t.Skip("no bash: ", err)
	}
	dir := t.TempDir()
	defer func() {
		if err := os.WriteFile(filepath.Join(dir, "stop"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(dir, "stopped")); err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("the writer did not stop")
			}
		}
	}()
	startedAt := time.Now()
	_, err := run(t, bashTool(dir, nil), map[string]any{"command": command, "timeout": 1})
	if err == nil || !strings.Contains(err.Error(), "The shell exited with code 0") {
		t.Errorf("err = %v", err)
	}
	if took := time.Since(startedAt); took > 6*time.Second {
		t.Errorf("the call took %v", took)
	}
}

// Background processes that hold the output open are killed at the deadline
// although the shell is gone, not just no longer waited for.
func TestBashTimeoutKillsWhatTheShellLeftBehind(t *testing.T) {
	dir := t.TempDir()
	command := "(trap '' PIPE; for ((i = 0; i < 200; i++)); do echo tick; echo x >> marks; " + shellPause() + "; done) & exit 0"
	if _, err := run(t, bashTool(dir, nil), map[string]any{"command": command, "timeout": 2}); err == nil {
		t.Fatal("no timeout")
	}
	size := func() int64 {
		info, err := os.Stat(filepath.Join(dir, "marks"))
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	before := size()
	time.Sleep(300 * time.Millisecond)
	if after := size(); after != before {
		t.Errorf("the background process still runs: %d marks, then %d", before/2, after/2)
	}
}

// A timeout kills the programs the shell runs, not just the shell: Git Bash
// starts them from a copy of itself that is gone by then, so nothing leads
// from the shell to them. Beyond pi, which leaves them running.
func TestTimeoutKillsTheProgramsOfTheShell(t *testing.T) {
	const command = "sh -c 'echo x > started; sleep 5; echo x > survived'; true"
	runs := map[string]func(dir string) error{
		"bash tool": func(dir string) error {
			_, err := run(t, bashTool(dir, nil), map[string]any{"command": command, "timeout": 3})
			return err
		},
		"LocalEnv": func(dir string) error {
			_, err := NewLocalEnv(dir).Exec(context.Background(), command, &ShellExecOptions{TimeoutSeconds: 3})
			return err
		},
	}
	for name, exec := range runs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			_ = exec(dir)
			if _, err := os.Stat(filepath.Join(dir, "started")); err != nil {
				t.Fatal("the program did not start: ", err)
			}
			time.Sleep(4 * time.Second)
			if _, err := os.Stat(filepath.Join(dir, "survived")); err == nil {
				t.Error("the program outlived the timeout")
			}
		})
	}
}

// A background process outlives a command that ended on its own.
func TestBackgroundProcessOutlivesItsCommand(t *testing.T) {
	dir := t.TempDir()
	if _, err := run(t, bashTool(dir, nil), map[string]any{"command": "(sleep 0.5; echo x > done) > /dev/null 2>&1 &", "timeout": 20}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "done")); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the background process was killed")
		}
	}
}

// An abort between the shell's exit and the drain finds exec no longer
// watching the context, so the drain has to kill the background processes.
func TestDrainKillsLeftoversOfAnAbortAtTheExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh on PATH; TestBashTimeoutKillsWhatTheShellLeftBehind covers the kill")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// Made without ctx: exec kills nothing.
	cmd := exec.Command("sh", "-c", "(trap '' PIPE; while true; do echo tick; sleep 0.02; done) & exit 0")
	setProcessGroup(cmd)
	exited, err := runBashCommand(ctx, cmd, io.Discard)
	if exited != nil || err != nil {
		t.Fatalf("runBashCommand = %v, %v", exited, err)
	}
	for deadline := time.Now().Add(5 * time.Second); proc.GroupLeft(cmd); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			proc.KillExitedGroup(cmd)
			t.Fatal("the background process still runs")
		}
	}
}
