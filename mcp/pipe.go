package mcp

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Pipe is a running program's standard streams, started by someone other
// than the transport, for example on another machine (pi McpPipe).
type Pipe interface {
	Write(data []byte) error
	CloseStdin()
	// Close kills the program and what it started; cleaning up what the
	// program started is the pipe's job.
	Close()
	// Exited delivers one value once the program has ended, whatever the
	// reason, and after every byte of its output has gone to the handlers:
	// nil, or the error that ended it. It must deliver after Close too.
	Exited() <-chan error
}

// PipeHandlers are what PipeTransportOptions.Open connects the program's
// output to. Each is called from one goroutine at a time, and not after
// Exited has delivered.
type PipeHandlers struct {
	OnStdout func(data []byte)
	OnStderr func(data []byte)
}

// PipeTransportOptions configure a PipeTransport (pi PipeTransportOptions).
type PipeTransportOptions struct {
	// Open starts the program; the handlers receive its output from then on.
	Open            func(ctx context.Context, handlers PipeHandlers) (Pipe, error)
	MaxMessageBytes int
	MaxStderrBytes  int
	OnStderr        func(chunk string)
	// CloseTimeout is how long the program may take to exit after stdin
	// closes before Close kills it. Default 2s.
	CloseTimeout time.Duration
}

// PipeTransport is MCP's stdio transport over a program something else runs
// (pi PipeTransport, c158fa2ee). It closes when the program ends; an exit
// error Close did not cause is reported as an error first.
type PipeTransport struct {
	transportEvents
	opts  PipeTransportOptions
	lines *lineReader

	mu      sync.Mutex
	pipe    Pipe
	writeMu sync.Mutex
	started bool
	closed  bool
	// ended is closed once the program has ended and the transport has
	// reported it.
	ended chan struct{}
}

// NewPipeTransport returns a transport that runs opts.Open on Start.
func NewPipeTransport(opts PipeTransportOptions) *PipeTransport {
	t := &PipeTransport{opts: opts, ended: make(chan struct{})}
	t.lines = newLineReader(opts.MaxMessageBytes, opts.MaxStderrBytes, opts.OnStderr, t.emitMessage, t.emitError)
	return t
}

// Stderr is the last MaxStderrBytes (default 64 KiB) of the program's stderr.
func (t *PipeTransport) Stderr() string {
	return t.lines.stderrTail()
}

// Start implements Transport: it opens the program.
func (t *PipeTransport) Start(ctx context.Context) error {
	t.mu.Lock()
	if t.started {
		t.mu.Unlock()
		return errors.New("MCP pipe transport already started")
	}
	if t.closed {
		t.mu.Unlock()
		return &ConnectionClosedError{}
	}
	t.started = true
	t.mu.Unlock()
	pipe, err := t.opts.Open(ctx, PipeHandlers{OnStdout: t.lines.readStdout, OnStderr: t.lines.readStderr})
	if err != nil {
		return err
	}
	t.mu.Lock()
	if t.closed {
		// Close ran while the program was starting and found nothing to
		// shut down.
		t.mu.Unlock()
		pipe.Close()
		go func() { <-pipe.Exited() }()
		return &ConnectionClosedError{}
	}
	t.pipe = pipe
	t.mu.Unlock()
	go func() {
		err := <-pipe.Exited()
		t.mu.Lock()
		closed := t.closed
		t.mu.Unlock()
		if err != nil && !closed {
			t.emitError(err)
		}
		t.lines.end()
		close(t.ended)
		t.emitClose()
	}()
	return nil
}

func (t *PipeTransport) hasEnded() bool {
	select {
	case <-t.ended:
		return true
	default:
		return false
	}
}

// Send implements Transport: one JSON line on the program's stdin.
func (t *PipeTransport) Send(_ context.Context, msg Message) error {
	t.mu.Lock()
	pipe := t.pipe
	ok := pipe != nil && !t.closed && !t.hasEnded()
	t.mu.Unlock()
	if !ok {
		return &ConnectionClosedError{}
	}
	payload, err := marshalNoEscape(msg)
	if err != nil {
		return err
	}
	// One message is one Write, and Writes do not overlap: a Pipe need not
	// be safe for concurrent use, and the client sends from several
	// goroutines.
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	return pipe.Write(append(payload, '\n'))
}

// Close implements Transport. Shutdown follows the spec: close stdin and let
// the program exit, then kill it.
func (t *PipeTransport) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	pipe := t.pipe
	t.mu.Unlock()
	if pipe == nil {
		t.emitClose()
		return nil
	}
	if t.hasEnded() {
		return nil
	}
	pipe.CloseStdin()
	closeTimeout := t.opts.CloseTimeout
	if closeTimeout <= 0 {
		closeTimeout = defaultCloseTimeout
	}
	timer := time.NewTimer(closeTimeout)
	defer timer.Stop()
	select {
	case <-t.ended:
		return nil
	case <-timer.C:
	}
	pipe.Close()
	<-t.ended
	return nil
}
