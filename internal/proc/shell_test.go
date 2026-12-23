package proc

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// Beyond pi: WinNormalize and WinJoin stand in for node's path.win32 on any
// OS; these are node's results for the same inputs.
func TestWinNormalizeAndJoinFollowNodePathWin32(t *testing.T) {
	for in, want := range map[string]string{
		`d:/WINNT/System32/BASH.EXE`:           `d:\WINNT\System32\BASH.EXE`,
		`C:\Windows\\System32\.\bash.exe`:      `C:\Windows\System32\bash.exe`,
		`C:\Windows\Temp\..\System32\bash.exe`: `C:\Windows\System32\bash.exe`,
		`C:\..\Windows`:                        `C:\Windows`,
		`D:\WinNT\`:                            `D:\WinNT\`,
		`a\..\..\b`:                            `..\b`,
		``:                                     `.`,
	} {
		if got := WinNormalize(in); got != want {
			t.Errorf("WinNormalize(%q) = %q, want %q", in, got, want)
		}
	}
	if got := WinJoin(`D:\WinNT\`, "System32", "bash.exe"); got != `D:\WinNT\System32\bash.exe` {
		t.Errorf("WinJoin = %q", got)
	}
	if got := WinJoin("", `E:\WinNT`, "", "System32"); got != `E:\WinNT\System32` {
		t.Errorf("WinJoin with empty parts = %q", got)
	}
}

// pi's windows-shell-config.test.ts, "Windows bash command transport" (upstream
// 4b9d057f, #12340).
func TestBashShellTransport(t *testing.T) {
	t.Setenv("SystemRoot", `C:\Windows`)
	for _, c := range []struct {
		path    string
		windows bool
		want    Transport
	}{
		{`C:\Program Files\Git\bin\bash.exe`, true, Env},
		{`C:\msys64\usr\bin\bash`, true, Env},
		{`C:/Tools/BASH.EXE`, true, Env},
		{`C:\Windows\System32\bash.exe`, true, Stdin},
		{`C:\Users\me\AppData\Local\Microsoft\WindowsApps\bash.exe`, true, Argv},
		{`C:\Users\me\AppData\Local\Microsoft\WindowsApps\CanonicalGroupLimited.Ubuntu_79rhkp1fndgsc\bash.exe`, true, Argv},
		{`C:\Program Files\Git\usr\bin\dash.exe`, true, Argv},
		{`C:\Program Files\PowerShell\7\pwsh.exe`, true, Argv},
		{`/usr/bin/bash`, false, Argv},
	} {
		s := bashShell(c.path, c.windows)
		if s.Path != c.path || s.Transport != c.want {
			t.Errorf("bashShell(%q, %t) = %+v, want transport %d", c.path, c.windows, s, c.want)
		}
		if c.want == Argv && !slices.Equal(s.CommandArgs("x"), []string{"-c", "x"}) {
			t.Errorf("%q: arguments %q", c.path, s.CommandArgs("x"))
		}
		if c.want != Argv && !slices.Equal(s.CommandArgs("x"), s.Args) {
			t.Errorf("%q: the command is in the arguments %q too", c.path, s.CommandArgs("x"))
		}
	}
}

// hostBash is a bash to run the runner with: Git Bash on Windows.
func hostBash(t *testing.T) string {
	t.Helper()
	path := "/bin/bash"
	if runtime.GOOS == "windows" {
		path = os.Getenv("ProgramFiles") + `\Git\bin\bash.exe`
	}
	if !fileExists(path) {
		t.Skip("no bash at ", path)
	}
	return path
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestEnvTransportRunsTheWholeCommand(t *testing.T) {
	shell := bashShell(hostBash(t), true)
	if shell.Transport != Env {
		t.Fatalf("shell %+v, want the Env transport", shell)
	}
	run := func(command string, env []string) (string, int) {
		cmd := exec.Command(shell.Path, shell.CommandArgs(command)...)
		cmd.Env = env
		shell.Deliver(cmd, command)
		out, _ := cmd.CombinedOutput()
		return string(out), cmd.ProcessState.ExitCode()
	}
	long := "printf 'START\\n'; # " + strings.Repeat("a ", 10_000) + "\nprintf 'DONE\\n'"
	for _, c := range []struct {
		name, command, output string
		exit                  int
	}{
		{"longer than the argv truncation limit", long, "START\nDONE\n", 0},
		// Split at the newline, `bash -c true` would run with $0 set to false.
		{"newlines without spaces", "true\nfalse", "", 1},
		{"status and exit as with an argument", "printf 'status=%s\\n' \"$?\"\nexit 7", "status=0\n", 7},
		{"line numbers as with an argument", "echo $LINENO\necho $LINENO", "1\n2\n", 0},
		{"the variable is hidden from the command and its children",
			`printf '%s\n' "${PI_BASH_COMMAND-unset}"; env | grep -c PI_BASH_COMMAND`, "unset\n0\n", 1},
	} {
		if out, exit := run(c.command, nil); out != c.output || exit != c.exit {
			t.Errorf("%s: %q exit %d, want %q exit %d", c.name, out, exit, c.output, c.exit)
		}
	}
	if out, exit := run("--", nil); exit != 127 || !strings.Contains(out, "--: command not found") {
		t.Errorf("a command that starts with a dash: %q exit %d", out, exit)
	}
	t.Setenv("PROC_TEST_INHERITED", "yes")
	if out, _ := run(`echo "$PROC_TEST_INHERITED"`, nil); out != "yes\n" {
		t.Errorf("without a given environment the process's own is inherited: %q", out)
	}
	// The given environment is kept, not replaced by the process's own.
	base := append(os.Environ(), "PROC_TEST_GIVEN=yes")
	if out, _ := run(`echo "$PROC_TEST_GIVEN"`, base); out != "yes\n" {
		t.Errorf("given environment: %q", out)
	}

	// A caller that appends the command to the arguments instead fails.
	appended := exec.Command(shell.Path, append(slices.Clone(shell.Args), "echo appended")...)
	if out, err := appended.CombinedOutput(); err == nil || !strings.Contains(string(out), "was not passed in PI_BASH_COMMAND") {
		t.Errorf("appended command: %q, %v", out, err)
	}
}

// pi's "Git Bash discovery through git on PATH" (upstream e8ee3888, #12408).
func TestFindsGitBashThroughGitOnPath(t *testing.T) {
	const (
		git              = `G:\Programmi Aggiuntivi\Git\cmd\git.exe`
		gitBash          = `G:\Programmi Aggiuntivi\Git\bin\bash.exe`
		wslBash          = `C:\Windows\System32\bash.exe`
		programFilesBash = `C:\Program Files\Git\bin\bash.exe`
	)
	t.Setenv("ProgramFiles", `C:\Program Files`)
	t.Setenv("ProgramFiles(x86)", `C:\Program Files (x86)`)
	t.Setenv("SystemRoot", `C:\Windows`)
	host := func(gitShell string, onPath map[string]string, installed ...string) shellHost {
		return shellHost{
			windows: true,
			exists:  func(p string) bool { return slices.Contains(installed, p) },
			lookPath: func(name string) (string, error) {
				if p, ok := onPath[name]; ok {
					return p, nil
				}
				return "", exec.ErrNotFound
			},
			gitShellPath: func(p string) string {
				if p != git {
					t.Errorf("asked %q, want %q", p, git)
				}
				return gitShell
			},
		}
	}
	both := map[string]string{"git.exe": git, "bash.exe": wslBash}
	const gitShell = "G:/Programmi Aggiuntivi/Git/usr/bin/sh.exe\n"
	for _, c := range []struct {
		name string
		host shellHost
		want string
	}{
		{"before the WSL launcher on PATH", host(gitShell, both, git, gitBash, wslBash), gitBash},
		{"in another case", host("G:/Programmi Aggiuntivi/Git/USR/bin/SH.exe", both, git, gitBash, wslBash), gitBash},
		{"after Git Bash under ProgramFiles", host(gitShell, both, programFilesBash, git, gitBash), programFilesBash},
		{"git without GIT_SHELL_PATH (before 2.47)", host("", both, git, gitBash, wslBash), wslBash},
		{"a shell outside a Git for Windows layout", host("G:/Tools/sh.exe", both, git, gitBash, wslBash), wslBash},
		{"a Git for Windows root without its Bash launcher", host("G:/Programmi Aggiuntivi/Other/usr/bin/sh.exe", both, git, gitBash, wslBash), wslBash},
		{"no git on PATH", host(gitShell, map[string]string{"bash.exe": wslBash}, gitBash, wslBash), wslBash},
	} {
		s, err := c.host.resolve("", "hint")
		if err != nil || s.Path != c.want {
			t.Errorf("%s: %+v, %v, want %q", c.name, s, err, c.want)
		}
	}
	_, err := host("", nil).resolve("", "hint")
	want := `Searched Git Bash in:
  C:\Program Files\Git\bin\bash.exe
  C:\Program Files (x86)\Git\bin\bash.exe
  the Git for Windows installation of git.exe on PATH`
	if err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("no shell: %v", err)
	}
	if s, err := host("", nil, `D:\msys\bash.exe`).resolve(`D:\msys\bash.exe`, ""); err != nil || s.Transport != Env {
		t.Errorf("custom bash: %+v, %v", s, err)
	}
}

// pi's shell-config-cache.test.ts (upstream f710a8ba, #13103).
func TestCacheShell(t *testing.T) {
	present := true
	exists := func(string) bool { return present }
	calls := 0
	var fail error
	lookup := func() (Shell, error) {
		calls++
		return Shell{Path: "shell"}, fail
	}
	check := func(what string, resolve func() (Shell, error), wantErr error, wantCalls int) {
		t.Helper()
		if s, err := resolve(); err != wantErr || (err == nil && s.Path != "shell") {
			t.Errorf("%s: %+v, %v", what, s, err)
		}
		if calls != wantCalls {
			t.Errorf("%s: %d lookups, want %d", what, calls, wantCalls)
		}
	}
	resolve := cacheShell(lookup, exists, true)
	fail = errors.New("No shell found")
	check("a failed lookup", resolve, fail, 1)
	fail = nil
	check("is not kept", resolve, nil, 2)
	check("a found shell is", resolve, nil, 2)
	present = false
	check("until it is gone", resolve, nil, 3)
	check("and looked up while it is", resolve, nil, 4)

	present, calls = true, 0
	resolve = cacheShell(lookup, exists, false)
	check("not cached off Windows", resolve, nil, 1)
	check("not cached off Windows", resolve, nil, 2)
}

// Git for Windows has a wrapper on PATH: the git it starts keeps the output
// open when only the wrapper is killed.
func TestGitShellPathEndsAtItsLimit(t *testing.T) {
	git, script := filepath.Join(t.TempDir(), "git"), "#!/bin/sh\nsleep 20\ntrue\n"
	if runtime.GOOS == "windows" {
		git, script = git+".bat", "@ping -n 20 127.0.0.1\r\n"
	}
	if err := os.WriteFile(git, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	startedAt := time.Now()
	if got := gitShellPath(git, 300*time.Millisecond); got != "" {
		t.Errorf("gitShellPath = %q", got)
	}
	if took := time.Since(startedAt); took > 10*time.Second {
		t.Errorf("took %v", took)
	}
}
