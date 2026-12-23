//go:build !windows

package mcp

import (
	"context"
	"os"
	"regexp"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func detachedProcAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

func processAlive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// pi's "kills children still holding the pipes after the server process
// exited" (42849bb84, #11724). The port already behaved so: it waits for the
// pipes, not the process, before it skips the kills.
func TestStdioTransportKillsChildrenHoldingThePipesAfterTheServerExited(t *testing.T) {
	transport := NewStdioTransport(StdioTransportOptions{
		Command:      os.Args[0],
		Env:          map[string]string{"MCP_TEST_SERVER": "exiting-parent"},
		CloseTimeout: 100 * time.Millisecond,
	})
	var closeEvents atomic.Int32
	transport.OnClose(func() { closeEvents.Add(1) })
	if err := transport.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	helper := helperPID(t, transport)
	waitFor(t, "the server to exit", transport.hasProcessExited)
	if !processAlive(helper) {
		t.Fatal("the helper died with the server")
	}
	_ = transport.Close()
	waitFor(t, "the helper to die", func() bool { return !processAlive(helper) })
	if n := closeEvents.Load(); n != 1 {
		t.Errorf("close events = %d, want 1", n)
	}
}

// The OnClose listeners have run when Close returns, however slow they are,
// and one that calls Close itself does not block.
func TestStdioTransportCloseReturnsAfterItsListeners(t *testing.T) {
	transport := NewStdioTransport(StdioTransportOptions{
		Command:      os.Args[0],
		Env:          map[string]string{"MCP_TEST_SERVER": "exiting-parent"},
		CloseTimeout: 100 * time.Millisecond,
	})
	var closeEvents atomic.Int32
	transport.OnClose(func() {
		time.Sleep(100 * time.Millisecond)
		_ = transport.Close()
		closeEvents.Add(1)
	})
	if err := transport.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	helperPID(t, transport)
	done := make(chan struct{})
	go func() { _ = transport.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Close still pending after 10s")
	}
	if n := closeEvents.Load(); n != 1 {
		t.Errorf("close events = %d, want 1", n)
	}
}

// pi's "kills the children of a server that exited on its own, before any
// close" (99b4e678e).
func TestStdioTransportKillsTheChildrenOfAServerThatExitedOnItsOwn(t *testing.T) {
	transport := NewStdioTransport(StdioTransportOptions{
		Command: os.Args[0],
		Env:     map[string]string{"MCP_TEST_SERVER": "exiting-wrapper"},
	})
	var closed atomic.Bool
	// A listener may close the transport of a server that ended on its own.
	transport.OnClose(func() { _ = transport.Close(); closed.Store(true) })
	if err := transport.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	helper := helperPID(t, transport)
	waitFor(t, "the close event", closed.Load)
	waitFor(t, "the helper to die", func() bool { return !processAlive(helper) })
}

// pi skips this on win32: there are no process groups to signal.
func TestStdioTransportKillsStubbornServerAndChildren(t *testing.T) {
	transport := NewStdioTransport(StdioTransportOptions{
		Command:      os.Args[0],
		Env:          map[string]string{"MCP_TEST_SERVER": "stubborn"},
		CloseTimeout: 100 * time.Millisecond,
	})
	c := NewClient(ClientOptions{Implementation: Implementation{Name: "stdio-test", Version: "1.0.0"}})
	if _, err := c.Connect(context.Background(), transport); err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`grandchild (\d+)`)
	var grandchild int
	waitFor(t, "grandchild pid", func() bool {
		if m := re.FindStringSubmatch(transport.Stderr()); m != nil {
			grandchild, _ = strconv.Atoi(m[1])
			return true
		}
		return false
	})
	started := time.Now()
	_ = c.Close()
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("close took %v", elapsed)
	}
	waitFor(t, "grandchild to die", func() bool {
		return syscall.Kill(grandchild, 0) != nil
	})
}
