package mcp

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// The cases of pi's pipe.test.ts (c158fa2ee).

// fakePipe is an in-memory program that exits only when told to, or when
// killed.
type fakePipe struct {
	mu      sync.Mutex
	calls   []string
	written []string
	exited  chan error
	once    sync.Once
}

func (p *fakePipe) Write(data []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.written = append(p.written, string(data))
	return nil
}

func (p *fakePipe) CloseStdin() { p.record("closeStdin") }

func (p *fakePipe) Close() {
	p.record("close")
	p.end(errors.New("aborted"))
}

func (p *fakePipe) Exited() <-chan error { return p.exited }

func (p *fakePipe) record(call string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, call)
}

func (p *fakePipe) end(err error) { p.once.Do(func() { p.exited <- err }) }

func (p *fakePipe) snapshot() (calls, written []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.calls...), append([]string(nil), p.written...)
}

type fakeProgram struct {
	transport *PipeTransport
	pipe      *fakePipe
	handlers  PipeHandlers

	mu       sync.Mutex
	messages []string
	errors   []string
	closed   bool
}

func startFakeProgram(t *testing.T, opts PipeTransportOptions) *fakeProgram {
	t.Helper()
	f := &fakeProgram{pipe: &fakePipe{exited: make(chan error, 1)}}
	opts.Open = func(_ context.Context, h PipeHandlers) (Pipe, error) {
		f.handlers = h
		return f.pipe, nil
	}
	f.transport = NewPipeTransport(opts)
	f.transport.OnMessage(func(m Message) {
		data, _ := marshalNoEscape(m)
		f.mu.Lock()
		f.messages = append(f.messages, string(data))
		f.mu.Unlock()
	})
	f.transport.OnError(func(err error) {
		f.mu.Lock()
		f.errors = append(f.errors, err.Error())
		f.mu.Unlock()
	})
	f.transport.OnClose(func() {
		f.mu.Lock()
		f.closed = true
		f.mu.Unlock()
	})
	if err := f.transport.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fakeProgram) stdout(text string) { f.handlers.OnStdout([]byte(text)) }
func (f *fakeProgram) stderr(text string) { f.handlers.OnStderr([]byte(text)) }

func (f *fakeProgram) state() (messages, errs []string, closed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.messages...), append([]string(nil), f.errors...), f.closed
}

func (f *fakeProgram) waitClosed(t *testing.T) {
	t.Helper()
	waitFor(t, "close", func() bool { _, _, closed := f.state(); return closed })
}

const (
	pingOne   = `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	pingTwo   = `{"jsonrpc":"2.0","id":2,"method":"ping"}`
	pingThree = `{"jsonrpc":"2.0","id":3,"method":"ping"}`
)

func TestPipeTransportFramesSplitAndJoinedMessages(t *testing.T) {
	f := startFakeProgram(t, PipeTransportOptions{})
	f.stdout(pingOne[:10])
	f.stdout(pingOne[10:] + "\n" + pingTwo)
	f.stdout("\n" + pingThree + "\n")
	messages, errs, _ := f.state()
	if strings.Join(messages, "|") != pingOne+"|"+pingTwo+"|"+pingThree || len(errs) != 0 {
		t.Fatalf("messages %v, errors %v", messages, errs)
	}
}

func TestPipeTransportStripsCRAndSkipsBlankLines(t *testing.T) {
	f := startFakeProgram(t, PipeTransportOptions{})
	f.stdout("\n\r\n   \n" + pingOne + "\r\n\n")
	messages, errs, _ := f.state()
	if strings.Join(messages, "|") != pingOne || len(errs) != 0 {
		t.Fatalf("messages %v, errors %v", messages, errs)
	}
}

func TestPipeTransportReportsInvalidMessagesAndKeepsReading(t *testing.T) {
	f := startFakeProgram(t, PipeTransportOptions{})
	f.stdout("not json\n{\"jsonrpc\":\"1.0\"}\n" + pingOne + "\n")
	messages, errs, _ := f.state()
	if strings.Join(messages, "|") != pingOne || len(errs) != 2 {
		t.Fatalf("messages %v, errors %v", messages, errs)
	}
}

func TestPipeTransportDropsOversizedMessages(t *testing.T) {
	f := startFakeProgram(t, PipeTransportOptions{MaxMessageBytes: 48})
	f.stdout(`{"jsonrpc":"2.0","method":"` + strings.Repeat("x", 48) + "\"}\n" + pingOne + "\n")
	f.stdout(strings.Repeat("y", 49))
	f.stdout("\n" + pingTwo + "\n")
	messages, errs, _ := f.state()
	if strings.Join(messages, "|") != pingOne+"|"+pingTwo {
		t.Fatalf("messages %v", messages)
	}
	if strings.Join(errs, "|") != "MCP stdio message exceeds 48 bytes|MCP stdio message exceeds 48 bytes" {
		t.Fatalf("errors %v", errs)
	}
}

func TestPipeTransportKeepsABoundedStderrTail(t *testing.T) {
	var chunks []string
	f := startFakeProgram(t, PipeTransportOptions{MaxStderrBytes: 8, OnStderr: func(c string) { chunks = append(chunks, c) }})
	f.stderr("starting\n")
	f.stderr("ready\n")
	if strings.Join(chunks, "|") != "starting\n|ready\n" {
		t.Fatalf("chunks %q", chunks)
	}
	if got := f.transport.Stderr(); got != "g\nready\n" {
		t.Fatalf("stderr %q", got)
	}
}

func TestPipeTransportWritesEachMessageAsOneLine(t *testing.T) {
	f := startFakeProgram(t, PipeTransportOptions{})
	if err := f.transport.Send(context.Background(), mustParse(t, pingOne)); err != nil {
		t.Fatal(err)
	}
	if _, written := f.pipe.snapshot(); strings.Join(written, "|") != pingOne+"\n" {
		t.Fatalf("written %q", written)
	}
}

func mustParse(t *testing.T, text string) Message {
	t.Helper()
	m, err := ParseMessage([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestPipeTransportReportsAnIncompleteMessageAtExit(t *testing.T) {
	f := startFakeProgram(t, PipeTransportOptions{})
	f.stdout(`{"jsonrpc":"2.0"`)
	f.pipe.end(nil)
	f.waitClosed(t)
	if _, errs, _ := f.state(); strings.Join(errs, "|") != "MCP stdio server closed with an incomplete JSON-RPC message" {
		t.Fatalf("errors %v", errs)
	}
}

func TestPipeTransportReportsAFailedExitItDidNotCause(t *testing.T) {
	f := startFakeProgram(t, PipeTransportOptions{})
	f.pipe.end(errors.New("connection lost"))
	f.waitClosed(t)
	if _, errs, _ := f.state(); strings.Join(errs, "|") != "connection lost" {
		t.Fatalf("errors %v", errs)
	}
}

func TestPipeTransportRejectsSendAfterCloseAndAfterTheProgramEnded(t *testing.T) {
	var closedErr *ConnectionClosedError
	closedByUs := startFakeProgram(t, PipeTransportOptions{})
	closedByUs.pipe.end(nil)
	_ = closedByUs.transport.Close()
	if err := closedByUs.transport.Send(context.Background(), mustParse(t, pingOne)); !errors.As(err, &closedErr) {
		t.Fatalf("send after close: %v", err)
	}
	ended := startFakeProgram(t, PipeTransportOptions{})
	ended.pipe.end(nil)
	ended.waitClosed(t)
	if err := ended.transport.Send(context.Background(), mustParse(t, pingOne)); !errors.As(err, &closedErr) {
		t.Fatalf("send after the end: %v", err)
	}
	if _, written := ended.pipe.snapshot(); len(written) != 0 {
		t.Fatalf("written %q", written)
	}
}

func TestPipeTransportClosesStdinAndDoesNotKillAProgramThatExitsInTime(t *testing.T) {
	f := startFakeProgram(t, PipeTransportOptions{})
	done := make(chan struct{})
	go func() { _ = f.transport.Close(); close(done) }()
	waitFor(t, "closeStdin", func() bool { calls, _ := f.pipe.snapshot(); return len(calls) == 1 })
	var closedErr *ConnectionClosedError
	if err := f.transport.Send(context.Background(), mustParse(t, pingOne)); !errors.As(err, &closedErr) {
		t.Fatalf("send while closing: %v", err)
	}
	f.pipe.end(nil)
	<-done
	calls, written := f.pipe.snapshot()
	if strings.Join(calls, ",") != "closeStdin" || len(written) != 0 {
		t.Fatalf("calls %v, written %q", calls, written)
	}
	if _, errs, closed := f.state(); !closed || len(errs) != 0 {
		t.Fatalf("closed %v, errors %v", closed, errs)
	}
}

func TestPipeTransportShutsDownOnceWhenClosedTwice(t *testing.T) {
	f := startFakeProgram(t, PipeTransportOptions{})
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); _ = f.transport.Close() }()
	}
	waitFor(t, "closeStdin", func() bool { calls, _ := f.pipe.snapshot(); return len(calls) == 1 })
	f.pipe.end(nil)
	wg.Wait()
	_ = f.transport.Close()
	f.waitClosed(t)
	if calls, _ := f.pipe.snapshot(); strings.Join(calls, ",") != "closeStdin" {
		t.Fatalf("calls %v", calls)
	}
}

func TestPipeTransportKillsAProgramOnlyAfterCloseTimeout(t *testing.T) {
	f := startFakeProgram(t, PipeTransportOptions{CloseTimeout: 200 * time.Millisecond})
	started := time.Now()
	_ = f.transport.Close()
	if elapsed := time.Since(started); elapsed < 200*time.Millisecond {
		t.Fatalf("killed after %v", elapsed)
	}
	if calls, _ := f.pipe.snapshot(); strings.Join(calls, ",") != "closeStdin,close" {
		t.Fatalf("calls %v", calls)
	}
	// The exit error that killing caused is not an error.
	if _, errs, closed := f.state(); !closed || len(errs) != 0 {
		t.Fatalf("closed %v, errors %v", closed, errs)
	}
}

func TestPipeTransportRejectsStartWhenOpenFails(t *testing.T) {
	transport := NewPipeTransport(PipeTransportOptions{Open: func(context.Context, PipeHandlers) (Pipe, error) {
		return nil, errors.New("not_supported")
	}})
	if err := transport.Start(context.Background()); err == nil || err.Error() != "not_supported" {
		t.Fatalf("start: %v", err)
	}
}

func TestPipeTransportKillsAProgramThatFinishedStartingAfterClose(t *testing.T) {
	opened := make(chan Pipe)
	transport := NewPipeTransport(PipeTransportOptions{Open: func(context.Context, PipeHandlers) (Pipe, error) {
		return <-opened, nil
	}})
	starting := make(chan error, 1)
	go func() { starting <- transport.Start(context.Background()) }()
	waitFor(t, "start", func() bool { transport.mu.Lock(); defer transport.mu.Unlock(); return transport.started })
	_ = transport.Close()
	pipe := &fakePipe{exited: make(chan error, 1)}
	opened <- pipe
	var closedErr *ConnectionClosedError
	if err := <-starting; !errors.As(err, &closedErr) {
		t.Fatalf("start: %v", err)
	}
	if calls, _ := pipe.snapshot(); strings.Join(calls, ",") != "close" {
		t.Fatalf("calls %v", calls)
	}
}

// processPipe runs a program with os/exec, standing in for a remote
// environment's process.
type processPipe struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	exited chan error
}

func (p *processPipe) Write(data []byte) error { _, err := p.stdin.Write(data); return err }
func (p *processPipe) CloseStdin()             { _ = p.stdin.Close() }
func (p *processPipe) Close()                  { _ = p.cmd.Process.Kill() }
func (p *processPipe) Exited() <-chan error    { return p.exited }

func openProcess(cmd *exec.Cmd, h PipeHandlers) (Pipe, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout = handlerWriter(h.OnStdout)
	cmd.Stderr = handlerWriter(h.OnStderr)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &processPipe{cmd: cmd, stdin: stdin, exited: make(chan error, 1)}
	go func() { p.exited <- cmd.Wait() }()
	return p, nil
}

type handlerWriter func([]byte)

func (w handlerWriter) Write(data []byte) (int, error) { w(data); return len(data), nil }

func TestPipeTransportRunsARealProgram(t *testing.T) {
	transport := NewPipeTransport(PipeTransportOptions{Open: func(_ context.Context, h PipeHandlers) (Pipe, error) {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), "MCP_TEST_SERVER=echo")
		return openProcess(cmd, h)
	}})
	c := NewClient(ClientOptions{Implementation: Implementation{Name: "pipe-test", Version: "1.0.0"}})
	ctx := context.Background()
	result, err := c.Connect(ctx, transport)
	if err != nil {
		t.Fatal(err)
	}
	if result.ServerInfo.Name != "stdio-fixture" {
		t.Fatalf("server info %+v", result.ServerInfo)
	}
	tools, err := c.ListTools(ctx, nil)
	if err != nil || len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools = %+v, %v", tools, err)
	}
	res, err := c.CallTool(ctx, "echo", map[string]any{"text": "hello"}, nil)
	if err != nil || len(res.Content) != 1 || res.Content[0].Text != "hello" {
		t.Fatalf("call = %+v, %v", res, err)
	}
	waitFor(t, "stderr", func() bool { return strings.Contains(transport.Stderr(), "stdio fixture ready") })
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if c.State() != StateClosed {
		t.Fatalf("state = %s", c.State())
	}
}

// halvesPipe writes each message in two halves with a pause between, as a
// pipe over a channel that splits its writes may.
type halvesPipe struct {
	fakePipe
	out strings.Builder
}

func (p *halvesPipe) Write(data []byte) error {
	half := len(data) / 2
	p.mu.Lock()
	p.out.Write(data[:half])
	p.mu.Unlock()
	time.Sleep(time.Millisecond)
	p.mu.Lock()
	p.out.Write(data[half:])
	p.mu.Unlock()
	return nil
}

func TestPipeTransportDoesNotInterleaveConcurrentSends(t *testing.T) {
	pipe := &halvesPipe{fakePipe: fakePipe{exited: make(chan error, 1)}}
	transport := NewPipeTransport(PipeTransportOptions{Open: func(context.Context, PipeHandlers) (Pipe, error) { return pipe, nil }})
	if err := transport.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = transport.Send(context.Background(), Message{JSONRPC: "2.0", ID: NumberID(int64(i)), Method: "ping"})
		}()
	}
	wg.Wait()
	pipe.mu.Lock()
	out := pipe.out.String()
	pipe.mu.Unlock()
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 20 {
		t.Fatalf("%d lines", len(lines))
	}
	for _, line := range lines {
		if _, err := ParseMessage([]byte(line)); err != nil {
			t.Fatalf("interleaved line %q: %v", line, err)
		}
	}
}
