package coding

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/proc"
)

// pi's powershell-tool.test.ts (upstream c9dd2c53, #8842; e89292e2, #13102).

// runPowerShell runs command as the powershell tool does, in the given shell.
func runPowerShell(t *testing.T, shell, command string, env []string) (int, string) {
	t.Helper()
	config := powershellShellConfig
	config.resolveShell = func() (proc.Shell, error) { return proc.Shell{Path: shell, Args: powershellArgs}, nil }
	var mu sync.Mutex
	var out strings.Builder
	code, err := LocalBashOperations(config).Exec(context.Background(), config.commandPrefix+command, t.TempDir(), BashExecOptions{
		Env: env,
		OnData: func(p []byte) {
			mu.Lock()
			defer mu.Unlock()
			out.Write(p)
		},
	})
	if err != nil {
		t.Errorf("%q: %v", command, err)
		return -1, ""
	}
	return *code, out.String()
}

func TestPowerShellExitCodes(t *testing.T) {
	const (
		exit0 = `cmd /c "echo progress 1>&2 & exit 0"`
		exit7 = `cmd /c "echo progress 1>&2 & exit 7"`
	)
	cases := []struct {
		command string
		exit    int
	}{
		{exit0 + ` 2>&1 | Select-Object -Last 3`, 0},
		{exit0 + ` 2>&1`, 0},
		{exit0 + ` 2>$null`, 0},
		{`$output = ` + exit0 + ` 2>&1`, 0},
		{exit0, 0},
		{`Get-Item C:\pi-missing-8842; ` + exit0 + ` 2>&1`, 0},
		{exit7 + ` 2>&1 | Select-Object -Last 3`, 1},
		{exit7, 1},
		{`cmd /c "exit 3"`, 1},
		{`Get-Item C:\pi-missing-8842`, 1},
		{exit0 + ` 2>&1; Get-Item C:\pi-missing-8842`, 1},
		{`Write-Error "failed"`, 1},
		{`throw "failed"`, 1},
		{exit7 + `; Write-Output done`, 0},
		{`Write-Output done # comment`, 0},
		{`Set-StrictMode -Version Latest; ` + exit0 + ` 2>&1`, 0},
		{`exit 5`, 5},
	}
	// Unfinished commands are parse errors: not even the first statement runs.
	unfinished := []string{"Write-Output done `", "Get-ChildItem |", "$true -and", "Write-Output a,", "$x =", "Write-Output (1 +", `Write-Output "unclosed`, "if ($true) {"}

	for name, shell := range map[string]string{
		"powershell.exe": os.Getenv("SystemRoot") + `\System32\WindowsPowerShell\v1.0\powershell.exe`,
		"pwsh.exe":       os.Getenv("ProgramFiles") + `\PowerShell\7\pwsh.exe`,
	} {
		if !shellExists(shell) {
			t.Log("not installed: ", shell)
			continue
		}
		t.Run(name, func(t *testing.T) {
			limit := make(chan struct{}, 4)
			var wg sync.WaitGroup
			check := func(f func()) {
				wg.Add(1)
				limit <- struct{}{}
				go func() {
					defer func() { <-limit; wg.Done() }()
					f()
				}()
			}
			for _, c := range cases {
				check(func() {
					if exit, out := runPowerShell(t, shell, c.command, nil); exit != c.exit {
						t.Errorf("%s: exit %d, want %d; output %q", c.command, exit, c.exit, out)
					}
				})
			}
			for _, statement := range unfinished {
				check(func() {
					exit, out := runPowerShell(t, shell, `Write-Output ("pi-" + "ran"); `+statement, nil)
					if exit != 1 || strings.Contains(out, "pi-ran") {
						t.Errorf("unfinished %s: exit %d, output %q", statement, exit, out)
					}
				})
			}
			wg.Wait()
		})
	}
}

func TestPowerShellTelemetryIsOffUnlessTheEnvironmentSetsIt(t *testing.T) {
	shell, err := getPowerShellConfig()
	if err != nil {
		t.Skip(err)
	}
	t.Setenv("POWERSHELL_TELEMETRY_OPTOUT", "")
	os.Unsetenv("POWERSHELL_TELEMETRY_OPTOUT")
	const read = "Write-Output $env:POWERSHELL_TELEMETRY_OPTOUT"
	for _, c := range []struct {
		env  []string
		want string
	}{
		{nil, "1"},
		{os.Environ(), "1"},
		{append(os.Environ(), "POWERSHELL_TELEMETRY_OPTOUT=0"), "0"},
		{append(os.Environ(), "PowerShell_Telemetry_OptOut=0"), "0"},
	} {
		if _, out := runPowerShell(t, shell.Path, read, c.env); strings.TrimSpace(out) != c.want {
			t.Errorf("telemetry opt-out %q, want %q", out, c.want)
		}
	}
}

// pi's shell cache takes a Store (MSIX) app execution alias for a file that exists.
func TestShellExistsAcceptsAStoreAlias(t *testing.T) {
	alias := os.Getenv("LOCALAPPDATA") + `\Microsoft\WindowsApps\pwsh.exe`
	if _, err := os.Lstat(alias); err != nil {
		t.Skip("no Store alias: ", err)
	}
	if !shellExists(alias) {
		t.Errorf("%s does not count as existing", alias)
	}
}

// pi's resolve-config-value.test.ts (upstream 4b9d057f, #12340).
func TestConfigCommandsRunInFull(t *testing.T) {
	if shell, err := getShellConfig(); err != nil || shell.Transport != proc.Env {
		t.Skip("no Git Bash")
	}
	if got, ok := runConfigCommand("# " + strings.Repeat("a ", 10_000) + "\necho value"); !ok || got != "value" {
		t.Errorf("long command: %q, %t", got, ok)
	}
	if got, ok := runConfigCommand("true\nfalse"); ok {
		t.Errorf("true, false: %q, want a failure", got)
	}
}
