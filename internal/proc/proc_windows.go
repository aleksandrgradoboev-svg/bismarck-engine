package proc

import (
	"os"
	"os/exec"
	"strconv"
)

// SetProcessGroup is a no-op on Windows (process groups work differently; pi
// only sets detached on non-win32 and relies on taskkill /T for the tree).
func SetProcessGroup(cmd *exec.Cmd) {}

// KillProcessTree kills the command's process tree via taskkill, then what is
// left in its job (see Start; pi has no job and leaves that running). pi's
// call on win32 is `taskkill /F /T /PID <pid>`. /T terminates the process
// and any child processes it started; /F forces termination. The binary is
// named by absolute path (TaskkillPath). pi's `child.once("error", ...)` has
// no Go counterpart: Node reports a failed spawn asynchronously, Run
// returns it, and the fallback handles it.
func KillProcessTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	// After taskkill, which finds the tree from its living root.
	defer killJob(cmd)
	pid := cmd.Process.Pid
	if err := exec.Command(TaskkillPath(), "/F", "/T", "/PID", strconv.Itoa(pid)).Run(); err != nil {
		// Fall back to killing just the child if taskkill is unavailable.
		return cmd.Process.Kill()
	}
	return nil
}

// KillShellProcessTree is KillProcessTree: only macOS stops the group first
// (see proc_unix.go).
func KillShellProcessTree(cmd *exec.Cmd) error { return KillProcessTree(cmd) }

// GroupLeft reports whether KillExitedGroup can reach what the command left
// behind: a job, unlike an id, never becomes another command's.
func GroupLeft(cmd *exec.Cmd) bool {
	_, ok := jobs.Load(cmd)
	return ok
}

// KillExitedGroup kills what is left of the job of a command that was waited
// for. It does nothing for one not started with Start: the children of a
// process that is gone cannot be found by its id.
func KillExitedGroup(cmd *exec.Cmd) { killJob(cmd) }

// ExitSignalNumber always reports "no signal" on Windows: a process there
// ends with an exit code and syscall.WaitStatus carries no signal to read.
// This is the asymmetry that makes upstream skip its signal regression test
// on win32 (c2d3dc55b).
func ExitSignalNumber(*os.ProcessState) (int, bool) { return 0, false }
