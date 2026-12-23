// Package proc holds what the engine's two command runners share — the
// coding tools' and durable's environment: pi's shell resolution, process
// groups, killing a process tree and reading a terminating signal.
package proc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// legacyWSLBash matches the legacy Windows-bundled WSL launcher
// (C:\Windows\System32\bash.exe, or the WoW64 sysnative redirect) after path
// normalization. It mishandles `-c "<cmd>"` quoting, so commands go via stdin.
var legacyWSLBash = regexp.MustCompile(`^[a-z]:\\windows\\(?:system32|sysnative)\\bash\.exe$`)

// absoluteWindowsDir is a drive-absolute Windows directory.
var absoluteWindowsDir = regexp.MustCompile(`(?i)^[a-z]:[\\/]`)

// IsLegacyWSLBashPath is pi's isLegacyWslBashPath (upstream 61060ddf): the
// launcher in System32 or Sysnative under SystemRoot, the actual Windows
// directory; only when SystemRoot is unset or empty, under the conventional
// X:\Windows. A SystemRoot that is not drive-absolute matches nothing.
func IsLegacyWSLBashPath(path string) bool {
	normalized := strings.ToLower(WinNormalize(path))
	if systemRoot := os.Getenv("SystemRoot"); systemRoot != "" {
		if !absoluteWindowsDir.MatchString(systemRoot) {
			return false
		}
		for _, directory := range []string{"System32", "Sysnative"} {
			if normalized == strings.ToLower(WinJoin(systemRoot, directory, "bash.exe")) {
				return true
			}
		}
		return false
	}
	return legacyWSLBash.MatchString(normalized)
}

// WinNormalize is node's path.win32.normalize for the drive-absolute and
// relative paths the shell code compares, on any OS: separators become
// backslashes, repeated ones collapse, "." segments drop, ".." removes the
// segment before it but never the drive, and a trailing separator stays.
func WinNormalize(path string) string {
	if path == "" {
		return "."
	}
	path = strings.ReplaceAll(path, "/", `\`)
	prefix := ""
	if len(path) >= 2 && path[1] == ':' {
		prefix, path = path[:2], path[2:]
	}
	absolute := strings.HasPrefix(path, `\`)
	trailing := strings.HasSuffix(path, `\`)
	var segments []string
	for _, segment := range strings.Split(path, `\`) {
		switch segment {
		case "", ".":
		case "..":
			if len(segments) > 0 && segments[len(segments)-1] != ".." {
				segments = segments[:len(segments)-1]
			} else if !absolute {
				segments = append(segments, segment)
			}
		default:
			segments = append(segments, segment)
		}
	}
	out := strings.Join(segments, `\`)
	if absolute {
		out = `\` + out
	}
	if trailing && out != "" && !strings.HasSuffix(out, `\`) {
		out += `\`
	}
	if out == "" && prefix == "" {
		return "."
	}
	return prefix + out
}

// WinJoin is node's path.win32.join: the non-empty parts joined with
// backslashes, then normalized.
func WinJoin(parts ...string) string {
	var kept []string
	for _, part := range parts {
		if part != "" {
			kept = append(kept, part)
		}
	}
	if len(kept) == 0 {
		return "."
	}
	return WinNormalize(strings.Join(kept, `\`))
}

// Transport is how a command reaches a shell.
type Transport int

const (
	// Argv appends the command to the shell's arguments.
	Argv Transport = iota
	// Stdin writes the command to the shell's standard input.
	Stdin
	// Env sets the command in CommandEnvVar.
	Env
)

// CommandEnvVar carries the command to a shell with the Env transport (pi
// SHELL_COMMAND_ENV_VAR).
const CommandEnvVar = "PI_BASH_COMMAND"

// envCommandRunner is the script a shell with the Env transport runs (pi
// WINDOWS_ENV_COMMAND_RUNNER, 4b9d057f, #12340). Bash builds for Windows (Git
// Bash, MSYS2, Cygwin) parse their command line with the Cygwin runtime, which
// silently cuts quoted arguments after about 8 KB and splits unquoted ones at
// newlines, so `bash -c <command>` can run only part of a command. An
// environment variable arrives whole or not at all. The runner drops the
// variable before the command runs, so child processes do not inherit it, and
// fails without it, for a caller that still appends the command to the
// arguments. The unset shares the command's first line, so $LINENO and error
// line numbers match `bash -c`; `--` keeps a command that starts with `-` from
// being read as an option of eval.
const envCommandRunner = `: "${` + CommandEnvVar + `?pi: the command was not passed in ` + CommandEnvVar + `}"; eval -- "unset ` + CommandEnvVar + `; $` + CommandEnvVar + `"`

// Shell is how commands run: the shell at Path with Args, and the command
// handed over by Transport.
type Shell struct {
	Path      string
	Args      []string
	Transport Transport
}

// CommandArgs are the shell's arguments for command.
func (s Shell) CommandArgs(command string) []string {
	args := slices.Clone(s.Args)
	if s.Transport == Argv {
		args = append(args, command)
	}
	return args
}

// Deliver hands command to cmd when it does not go in the arguments. Call it
// after cmd.Env is set and before cmd starts; a nil cmd.Env means the
// process's own environment, as it does for exec.
func (s Shell) Deliver(cmd *exec.Cmd, command string) {
	switch s.Transport {
	case Stdin:
		cmd.Stdin = strings.NewReader(command)
	case Env:
		env := cmd.Env
		if env == nil {
			env = os.Environ()
		}
		cmd.Env = append(slices.Clone(env), CommandEnvVar+"="+command)
	}
}

// BashShell is pi's getBashShellConfig: legacy WSL bash takes the command on
// stdin (`bash -s`), a bash built for Windows in CommandEnvVar, and every
// other shell as `-c <command>`.
func BashShell(path string) Shell { return bashShell(path, runtime.GOOS == "windows") }

func bashShell(path string, windows bool) Shell {
	if IsLegacyWSLBashPath(path) {
		return Shell{Path: path, Args: []string{"-s"}, Transport: Stdin}
	}
	if windows && isWindowsBashPath(path) {
		return Shell{Path: path, Args: []string{"-c", envCommandRunner}, Transport: Env}
	}
	return Shell{Path: path, Args: []string{"-c"}}
}

// isWindowsBashPath is pi's isWindowsBashPath. Other custom shells keep the
// command in the arguments. Launchers under WindowsApps (the bash.exe alias
// and its package directories) start WSL, which does not receive Windows
// environment variables.
func isWindowsBashPath(path string) bool {
	segments := strings.Split(strings.ToLower(WinNormalize(path)), `\`)
	name := segments[len(segments)-1]
	return (name == "bash.exe" || name == "bash") && !slices.Contains(segments[:len(segments)-1], "windowsapps")
}

// ErrCustomShellMissing is a configured shell path that does not exist.
var ErrCustomShellMissing = errors.New("Custom shell path not found")

// ResolveShell is pi's getShellConfig. pi never uses $SHELL or cmd: a
// configured path must exist; Unix resolves /bin/bash, then bash on PATH,
// then sh; Windows resolves Git Bash in its install locations, then Git Bash
// of the git on PATH, then bash.exe on PATH, else fails with a message that
// ends with hint, the third way to get a shell. exists reports whether a path
// exists.
func ResolveShell(custom string, exists func(string) bool, hint string) (Shell, error) {
	return shellHost{
		windows:      runtime.GOOS == "windows",
		exists:       exists,
		lookPath:     exec.LookPath,
		gitShellPath: func(git string) string { return gitShellPath(git, 5*time.Second) },
	}.resolve(custom, hint)
}

// shellHost is what ResolveShell asks the machine, replaced in tests.
type shellHost struct {
	windows  bool
	exists   func(string) bool
	lookPath func(string) (string, error)
	// gitShellPath is what `git var GIT_SHELL_PATH` prints, "" when it fails.
	gitShellPath func(git string) string
}

func (h shellHost) onPath(executable string) string {
	if p, err := h.lookPath(executable); err == nil {
		return p
	}
	return ""
}

func (h shellHost) resolve(custom, hint string) (Shell, error) {
	if custom != "" {
		if h.exists(custom) {
			return bashShell(custom, h.windows), nil
		}
		return Shell{}, fmt.Errorf("%w: %s", ErrCustomShellMissing, custom)
	}
	if h.windows {
		var candidates []string
		if pf := os.Getenv("ProgramFiles"); pf != "" {
			candidates = append(candidates, pf+`\Git\bin\bash.exe`)
		}
		if pf86 := os.Getenv("ProgramFiles(x86)"); pf86 != "" {
			candidates = append(candidates, pf86+`\Git\bin\bash.exe`)
		}
		for _, p := range candidates {
			if h.exists(p) {
				return bashShell(p, true), nil
			}
		}
		// Before the generic lookup, which usually finds the WSL launcher in
		// System32 first.
		if p := h.gitBash(); p != "" {
			return bashShell(p, true), nil
		}
		if p := h.onPath("bash.exe"); p != "" {
			return bashShell(p, true), nil
		}
		var b strings.Builder
		b.WriteString("No bash shell found. Options:\n")
		b.WriteString("  1. Install Git for Windows: https://git-scm.com/download/win\n")
		b.WriteString("  2. Add your bash to PATH (Cygwin, MSYS2, etc.)\n")
		b.WriteString("  3. " + hint + "\n\n")
		b.WriteString("Searched Git Bash in:\n")
		for i, p := range candidates {
			if i > 0 {
				b.WriteString("\n")
			}
			b.WriteString("  " + p)
		}
		b.WriteString("\n  the Git for Windows installation of git.exe on PATH")
		return Shell{}, errors.New(b.String())
	}
	if h.exists("/bin/bash") {
		return bashShell("/bin/bash", false), nil
	}
	if p := h.onPath("bash"); p != "" {
		return bashShell(p, false), nil
	}
	return Shell{Path: "sh", Args: []string{"-c"}}, nil
}

// gitForWindowsShell is where Git for Windows keeps the shell it reports,
// under its installation directory.
const gitForWindowsShell = `\usr\bin\sh.exe`

// gitBash is Git Bash of the Git for Windows installation whose git.exe is on
// PATH, or "" (pi findGitBashOfGitOnPath, e8ee3888, #12408). Git itself says
// where it is installed (Git 2.47 and later), so any install directory and
// any PATH layout works. The answer is the <root>\bin\bash.exe launcher, not
// the shell Git reports: the launcher sets up MSYSTEM and PATH, without which
// usr\bin\bash.exe cannot find tools like ls.
func (h shellHost) gitBash() string {
	git := h.onPath("git.exe")
	if git == "" {
		return ""
	}
	shell := WinNormalize(strings.TrimSpace(h.gitShellPath(git)))
	if len(shell) < len(gitForWindowsShell) {
		return ""
	}
	root := shell[:len(shell)-len(gitForWindowsShell)]
	if !strings.EqualFold(shell[len(root):], gitForWindowsShell) {
		return ""
	}
	if bash := WinJoin(root+`\`, "bin", "bash.exe"); h.exists(bash) {
		return bash
	}
	return ""
}

func gitShellPath(git string, limit time.Duration) string {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, git, "var", "GIT_SHELL_PATH")
	// Git for Windows has a wrapper on PATH that runs the real git, which
	// would keep the output open after the wrapper alone was killed.
	SetProcessGroup(cmd)
	cmd.Cancel = func() error { return KillProcessTree(cmd) }
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// CacheShell wraps a shell lookup so that on Windows it runs again only when
// the shell it found is gone (pi cacheShellConfig, f710a8ba, #13103): the
// lookup may start git, checking the file does not. A failed lookup is not
// kept. Elsewhere the lookup is one check already and stays as it is.
func CacheShell(resolve func() (Shell, error), exists func(string) bool) func() (Shell, error) {
	return cacheShell(resolve, exists, runtime.GOOS == "windows")
}

func cacheShell(resolve func() (Shell, error), exists func(string) bool, windows bool) func() (Shell, error) {
	if !windows {
		return resolve
	}
	var mu sync.Mutex
	var cached *Shell
	return func() (Shell, error) {
		mu.Lock()
		defer mu.Unlock()
		if cached == nil || !exists(cached.Path) {
			s, err := resolve()
			if err != nil {
				return Shell{}, err
			}
			cached = &s
		}
		return *cached, nil
	}
}

// TaskkillPath resolves Windows' taskkill.exe by absolute path so killing a
// process tree does not depend on PATH, porting upstream 7af2d27dc (pi#6596)
// as amended by 61060ddf (pi#9490):
//
//	join(process.env.SystemRoot || "C:\\Windows", "System32", "taskkill.exe")
//
// It has no build constraint so the path arithmetic is testable everywhere.
// `||` falls back for an absent and for an empty SystemRoot alike, so the
// path is always absolute.
func TaskkillPath() string {
	systemRoot := os.Getenv("SystemRoot")
	if systemRoot == "" {
		systemRoot = `C:\Windows`
	}
	return filepath.Join(systemRoot, "System32", "taskkill.exe")
}
