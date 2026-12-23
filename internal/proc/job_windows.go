package proc

import (
	"os/exec"
	"sync"

	"golang.org/x/sys/windows"
)

// job is the job object of a running command: the processes it started stay in
// it when their parent is gone, where taskkill /T loses them. That is every
// program Git Bash runs from its own runtime: it forks a copy of itself that
// starts the program and exits. The pid of a process cannot tell them apart
// from later processes, the job can.
type job struct {
	mu     sync.Mutex
	handle windows.Handle // 0 once released
}

var jobs sync.Map // *exec.Cmd to *job

// Start starts cmd and keeps track of the processes it will start, until
// Release. Without a job object the command still runs, and KillProcessTree
// finds what taskkill finds.
func Start(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	if handle, err := newJob(uint32(cmd.Process.Pid)); err == nil {
		jobs.Store(cmd, &job{handle: handle})
	}
	return nil
}

// newJob puts the process into a job of its own. The job has no limits: closing
// the handle leaves its processes running, as a background process outlives a
// command that ended. It does not allow breaking away either: Git Bash starts
// every program outside a job that does. So a program that asks for it itself
// (CREATE_BREAKAWAY_FROM_JOB) is refused, as in any other job.
func newJob(pid uint32) (windows.Handle, error) {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(process)
	handle, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	if err := windows.AssignProcessToJobObject(handle, process); err != nil {
		windows.CloseHandle(handle)
		return 0, err
	}
	return handle, nil
}

// Release ends the tracking of a command started with Start. What it left
// running keeps running, out of the reach of KillExitedGroup.
func Release(cmd *exec.Cmd) {
	if value, ok := jobs.LoadAndDelete(cmd); ok {
		j := value.(*job)
		j.mu.Lock()
		defer j.mu.Unlock()
		windows.CloseHandle(j.handle)
		j.handle = 0
	}
}

func killJob(cmd *exec.Cmd) {
	if value, ok := jobs.Load(cmd); ok {
		j := value.(*job)
		j.mu.Lock()
		defer j.mu.Unlock()
		if j.handle != 0 {
			_ = windows.TerminateJobObject(j.handle, 1)
		}
	}
}
