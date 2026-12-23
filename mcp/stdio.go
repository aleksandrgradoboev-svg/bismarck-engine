package mcp

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"
)

const (
	defaultMaxStderrBytes = 64 * 1024
	defaultCloseTimeout   = 2 * time.Second
	// stdinCloseGrace is how long a server gets to exit on its own after stdin
	// closes, before it is sent SIGTERM.
	stdinCloseGrace = 500 * time.Millisecond
)

// useProcessGroups: on POSIX a server runs in its own process group, which
// is signalled as a whole; Windows has none.
var useProcessGroups = runtime.GOOS != "windows"

// StdioTransportOptions configure a StdioTransport (pi StdioTransportOptions).
type StdioTransportOptions struct {
	Command string
	Args    []string
	Dir     string
	// Env is added to the inherited environment, or is the whole environment
	// when NoInheritEnv is set.
	Env          map[string]string
	NoInheritEnv bool
	// StderrInherit passes the server's stderr through instead of capturing it.
	StderrInherit bool
	// OnStderr receives captured stderr chunks.
	OnStderr        func(chunk string)
	MaxMessageBytes int
	MaxStderrBytes  int
	// CloseTimeout is how long to wait for the server to exit after SIGTERM
	// before SIGKILL. Zero means 2s.
	CloseTimeout time.Duration
}

// StdioTransport runs an MCP server as a child process and exchanges
// newline-delimited JSON-RPC over its stdin and stdout (pi StdioTransport).
type StdioTransport struct {
	transportEvents
	opts  StdioTransportOptions
	lines *lineReader

	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	stderr  io.ReadCloser
	writeMu sync.Mutex
	started bool
	closed  bool
	// processExited is closed once the server process has exited (pi's
	// child.exitCode), exited once it has and its stdout and stderr are
	// closed too (pi's "close" event): a server's children can hold its
	// pipes after it exits.
	processExited chan struct{}
	exited        chan struct{}
	// closeEmitted is closed once the OnClose listeners have run after exited.
	closeEmitted chan struct{}
}

// NewStdioTransport returns a transport that starts opts.Command on Start.
func NewStdioTransport(opts StdioTransportOptions) *StdioTransport {
	opts.Args = append([]string(nil), opts.Args...)
	t := &StdioTransport{opts: opts, processExited: make(chan struct{}), exited: make(chan struct{}), closeEmitted: make(chan struct{})}
	t.lines = newLineReader(opts.MaxMessageBytes, opts.MaxStderrBytes, opts.OnStderr, t.emitMessage, t.emitError)
	return t
}

// PID is the server's process id, or 0 before Start.
func (t *StdioTransport) PID() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cmd == nil || t.cmd.Process == nil {
		return 0
	}
	return t.cmd.Process.Pid
}

// Stderr is the captured tail of the server's stderr.
func (t *StdioTransport) Stderr() string {
	return t.lines.stderrTail()
}

// Start implements Transport: it spawns the server.
func (t *StdioTransport) Start(context.Context) error {
	t.mu.Lock()
	if t.started {
		t.mu.Unlock()
		return errors.New("MCP stdio transport already started")
	}
	if t.closed {
		t.mu.Unlock()
		return &ConnectionClosedError{}
	}
	t.started = true
	t.mu.Unlock()

	cmd := exec.Command(t.opts.Command, t.opts.Args...)
	cmd.Dir = t.opts.Dir
	cmd.Env = t.environment()
	setProcessGroup(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr io.ReadCloser
	if t.opts.StderrInherit {
		cmd.Stderr = os.Stderr
	} else if stderr, err = cmd.StderrPipe(); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	t.mu.Lock()
	t.cmd = cmd
	t.stdin = stdin
	t.stdout = stdout
	t.stderr = stderr
	t.mu.Unlock()

	// The process is waited for on its own, not through cmd.Wait, which
	// would close the pipes the readers still read: the transport needs to
	// know that the server exited while its children may still hold them.
	go func() {
		_, _ = cmd.Process.Wait()
		close(t.processExited)
	}()
	var readers sync.WaitGroup
	readers.Add(1)
	go func() { defer readers.Done(); t.readStdout(stdout) }()
	if stderr != nil {
		readers.Add(1)
		go func() { defer readers.Done(); t.readStderr(stderr) }()
	}
	go func() {
		readers.Wait()
		<-t.processExited
		// What cmd.Wait would have closed.
		_ = stdin.Close()
		_ = stdout.Close()
		if stderr != nil {
			_ = stderr.Close()
		}
		t.mu.Lock()
		closed := t.closed
		t.mu.Unlock()
		// A server that ended on its own can leave children behind (a
		// wrapper's server, a helper with pipes of its own); Close signals
		// the group only while the server runs (pi 99b4e678e).
		if !closed && useProcessGroups {
			killProcessTree(cmd, false)
		}
		// Before the listeners, which may call Close.
		close(t.exited)
		t.emitClose()
		close(t.closeEmitted)
	}()
	return nil
}

func (t *StdioTransport) environment() []string {
	var env []string
	if !t.opts.NoInheritEnv {
		env = os.Environ()
	}
	for k, v := range t.opts.Env {
		env = append(env, k+"="+v)
	}
	return env
}

// Send implements Transport: one JSON line on the server's stdin.
func (t *StdioTransport) Send(_ context.Context, msg Message) error {
	t.mu.Lock()
	stdin := t.stdin
	ok := t.started && !t.closed && stdin != nil
	t.mu.Unlock()
	if !ok {
		return &ConnectionClosedError{}
	}
	payload, err := marshalNoEscape(msg)
	if err != nil {
		return err
	}
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	_, err = stdin.Write(append(payload, '\n'))
	return err
}

// Close implements Transport. Shutdown follows the spec: close stdin and let
// the server exit, then SIGTERM, then SIGKILL; the server's process tree is
// terminated too, so wrappers such as npx or uvx do not leave it behind.
func (t *StdioTransport) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	cmd := t.cmd
	stdin, stdout, stderr := t.stdin, t.stdout, t.stderr
	t.mu.Unlock()
	if cmd == nil {
		t.emitClose()
		return nil
	}
	select {
	case <-t.exited:
		_ = stdin.Close()
		return nil
	default:
	}
	// With process groups, a server that already exited can leave children
	// holding its pipes, and the group cleanup below still has to run for
	// them (pi 42849bb84). Without them nothing reaches those children.
	if !useProcessGroups && t.hasProcessExited() {
		_ = stdin.Close()
		return nil
	}
	closeTimeout := t.opts.CloseTimeout
	if closeTimeout <= 0 {
		closeTimeout = defaultCloseTimeout
	}
	grace := min(stdinCloseGrace, closeTimeout)
	_ = stdin.Close()
	select {
	case <-t.exited:
	case <-time.After(grace):
		t.killProcessTree(cmd, false)
		select {
		case <-t.exited:
		case <-time.After(closeTimeout):
			t.killProcessTree(cmd, true)
			// A process no kill reaches (another process group; on Windows,
			// the child of a server that already exited) can hold the pipes
			// open forever, and the readers wait for them (pi 11fa0516c).
			// It keeps running: this only stops the wait on it.
			_ = stdout.Close()
			if stderr != nil {
				_ = stderr.Close()
			}
			<-t.exited
		}
	}
	// Children of the server that ignored stdin closing would otherwise outlive it.
	killLeftovers(cmd)
	// As in pi and the other transports, the OnClose listeners have run when
	// the Close that ends the server returns. A Close they make themselves
	// returns above.
	<-t.closeEmitted
	return nil
}

func (t *StdioTransport) hasProcessExited() bool {
	select {
	case <-t.processExited:
		return true
	default:
		return false
	}
}

// killProcessTree is the platform's killProcessTree, except that on Windows a
// server that has exited is not signalled: taskkill /T reaches nothing
// through an exited pid, which Windows may also give to another process.
func (t *StdioTransport) killProcessTree(cmd *exec.Cmd, kill bool) {
	if !useProcessGroups && t.hasProcessExited() {
		return
	}
	killProcessTree(cmd, kill)
}

func (t *StdioTransport) readStdout(r io.Reader) {
	chunk := make([]byte, 64*1024)
	for {
		n, err := r.Read(chunk)
		if n > 0 {
			t.lines.readStdout(chunk[:n])
		}
		if err != nil {
			t.lines.end()
			return
		}
	}
}

func (t *StdioTransport) readStderr(r io.Reader) {
	chunk := make([]byte, 8*1024)
	for {
		n, err := r.Read(chunk)
		if n > 0 {
			t.lines.readStderr(chunk[:n])
		}
		if err != nil {
			return
		}
	}
}
