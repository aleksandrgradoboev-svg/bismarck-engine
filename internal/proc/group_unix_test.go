//go:build !windows

package proc

import (
	"os/exec"
	"testing"
	"time"
)

func TestGroupLeftSeesOnlyWhatTheShellLeftBehind(t *testing.T) {
	run := func(script string) *exec.Cmd {
		t.Helper()
		cmd := exec.Command("sh", "-c", script)
		SetProcessGroup(cmd)
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
		return cmd
	}
	if GroupLeft(run("exit 0")) {
		t.Error("a group without processes counts as left")
	}
	cmd := run("sleep 30 & exit 0")
	if !GroupLeft(cmd) {
		t.Fatal("the background process is not seen")
	}
	KillExitedGroup(cmd)
	for deadline := time.Now().Add(5 * time.Second); GroupLeft(cmd); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the background process was not killed")
		}
	}
}
