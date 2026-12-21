package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// The test binary doubles as the stdio MCP servers of pi's fixtures
// (stdio-server.mjs, stubborn-server.mjs): TestMain runs a server instead of
// the tests when MCP_TEST_SERVER is set.
func TestMain(m *testing.M) {
	switch os.Getenv("MCP_TEST_SERVER") {
	case "":
		os.Exit(m.Run())
	case "echo":
		runEchoServer()
	case "stubborn":
		runStubbornServer()
	case "sleeper":
		signal.Ignore(syscall.SIGTERM)
		select {}
	case "helper":
		time.Sleep(time.Hour)
	case "exiting-parent":
		// pi's exiting-parent-server.mjs: a helper that inherits stdout and
		// stderr, then the server exits while the helper keeps running.
		startHelper(os.Stdout, os.Stderr, false)
	case "escaping-launcher":
		// pi's escaping-launcher-server.mjs: hands stdout and stderr to a
		// helper outside its process group, then exits when stdin closes.
		startHelper(os.Stdout, os.Stderr, true)
		_, _ = io.Copy(io.Discard, os.Stdin)
	case "exiting-wrapper":
		// pi's exiting-wrapper-server.mjs: a helper with pipes of its own,
		// then the server exits while the helper keeps running.
		startHelper(nil, nil, false)
		time.Sleep(50 * time.Millisecond)
	}
	os.Exit(0)
}

// startHelper starts the test binary as a long-running helper with the given
// stdout and stderr (nil: the null device), detached from the server's
// process group when detach is set, and reports its pid on stderr.
func startHelper(stdout, stderr *os.File, detach bool) {
	helper := exec.Command(os.Args[0])
	helper.Env = append(os.Environ(), "MCP_TEST_SERVER=helper")
	if stdout != nil {
		helper.Stdout = stdout
	}
	if stderr != nil {
		helper.Stderr = stderr
	}
	if detach {
		helper.SysProcAttr = detachedProcAttr()
	}
	if err := helper.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "helper failed:", err)
		return
	}
	fmt.Fprintf(os.Stderr, "helper %d\n", helper.Process.Pid)
}

// helperPID waits for the pid a fixture reports on stderr.
func helperPID(t *testing.T, transport *StdioTransport) int {
	t.Helper()
	re := regexp.MustCompile(`helper (\d+)`)
	var pid int
	waitFor(t, "helper pid", func() bool {
		if m := re.FindStringSubmatch(transport.Stderr()); m != nil {
			pid, _ = strconv.Atoi(m[1])
			return true
		}
		return false
	})
	t.Cleanup(func() {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Kill()
		}
	})
	return pid
}

func writeResult(w *bufio.Writer, id json.RawMessage, result any) {
	data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	w.Write(append(data, '\n'))
	w.Flush()
}

func runEchoServer() {
	fmt.Fprintln(os.Stderr, "stdio fixture ready")
	out := bufio.NewWriter(os.Stdout)
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Arguments struct{ Text any } `json:"arguments"`
			} `json:"params"`
		}
		if json.Unmarshal(in.Bytes(), &msg) != nil || len(msg.ID) == 0 {
			continue
		}
		switch msg.Method {
		case "initialize":
			writeResult(out, msg.ID, map[string]any{
				"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]any{"name": "stdio-fixture", "version": "1.0.0"},
			})
		case "tools/list":
			writeResult(out, msg.ID, map[string]any{"tools": []any{map[string]any{"name": "echo", "inputSchema": map[string]any{"type": "object"}}}})
		case "tools/call":
			writeResult(out, msg.ID, map[string]any{"content": []any{map[string]any{"type": "text", "text": fmt.Sprint(msg.Params.Arguments.Text)}}})
		case "ping":
			writeResult(out, msg.ID, map[string]any{})
		default:
			data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32601, "message": "not found"}})
			out.Write(append(data, '\n'))
			out.Flush()
		}
	}
}

// runStubbornServer answers initialize, starts a grandchild that ignores
// SIGTERM, and itself ignores stdin EOF and SIGTERM.
func runStubbornServer() {
	signal.Ignore(syscall.SIGTERM)
	grandchild := exec.Command(os.Args[0])
	grandchild.Env = append(os.Environ(), "MCP_TEST_SERVER=sleeper")
	if err := grandchild.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "grandchild failed:", err)
	} else {
		fmt.Fprintf(os.Stderr, "grandchild %d\n", grandchild.Process.Pid)
	}
	out := bufio.NewWriter(os.Stdout)
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(in.Bytes(), &msg) == nil && msg.Method == "initialize" {
			writeResult(out, msg.ID, map[string]any{
				"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
				"serverInfo": map[string]any{"name": "stubborn-fixture", "version": "1.0.0"},
			})
		}
	}
	select {}
}

// pi's "finishes closing at the deadline when an unreachable helper keeps the
// pipes open" (11fa0516c, #12749): the helper is outside every kill's reach
// (another process group; on Windows, the server already exited), and Close
// ends at the deadline instead of waiting for the pipes forever.
func TestStdioTransportFinishesClosingAtTheDeadline(t *testing.T) {
	if !useProcessGroups && raceEnabled {
		// On Windows the helper is out of reach only once the launcher has
		// exited. A race-built launcher takes about 600ms to exit after
		// stdin closes, longer than any grace (at most 500ms), so taskkill /T
		// reaches the helper through it, as it should.
		t.Skip("Windows -race: the launcher outlives the stdin grace")
	}
	transport := NewStdioTransport(StdioTransportOptions{
		Command: os.Args[0],
		Env:     map[string]string{"MCP_TEST_SERVER": "escaping-launcher"},
		// pi's test takes 100ms. On Windows the helper is out of reach only
		// once the launcher has exited, which a slow (-race) launcher may not
		// have done within a grace that short.
		CloseTimeout: 400 * time.Millisecond,
	})
	var closeEvents atomic.Int32
	transport.OnClose(func() { closeEvents.Add(1) })
	if err := transport.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	helper := helperPID(t, transport)
	started := time.Now()
	done := make(chan struct{})
	go func() { _ = transport.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Close still pending after 3s")
	}
	// The deadline: the stdin grace (capped at CloseTimeout) plus CloseTimeout.
	if elapsed := time.Since(started); elapsed < 200*time.Millisecond {
		t.Errorf("Close returned after %v, before the deadline", elapsed)
	}
	if n := closeEvents.Load(); n != 1 {
		t.Errorf("close events = %d, want 1", n)
	}
	if !processAlive(helper) {
		t.Error("the helper is gone; it is out of every kill's reach and must still run")
	}
}

func TestStdioTransportConnectsAndCapturesStderr(t *testing.T) {
	var stderr strings.Builder
	var mu = make(chan struct{}, 1)
	mu <- struct{}{}
	transport := NewStdioTransport(StdioTransportOptions{
		Command:  os.Args[0],
		Env:      map[string]string{"MCP_TEST_SERVER": "echo"},
		OnStderr: func(chunk string) { <-mu; stderr.WriteString(chunk); mu <- struct{}{} },
	})
	c := NewClient(ClientOptions{Implementation: Implementation{Name: "stdio-test", Version: "1.0.0"}})
	ctx := context.Background()
	if _, err := c.Connect(ctx, transport); err != nil {
		t.Fatal(err)
	}
	tools, err := c.ListTools(ctx, nil)
	if err != nil || len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools = %+v, %v", tools, err)
	}
	res, err := c.CallTool(ctx, "echo", map[string]any{"text": "hello"}, nil)
	if err != nil || len(res.Content) != 1 || res.Content[0].Text != "hello" {
		t.Fatalf("call = %+v, %v", res, err)
	}
	if transport.PID() == 0 {
		t.Fatal("PID is 0 after start")
	}
	waitFor(t, "stderr", func() bool { return strings.Contains(transport.Stderr(), "stdio fixture ready") })
	<-mu
	got := stderr.String()
	mu <- struct{}{}
	if !strings.Contains(got, "stdio fixture ready") {
		t.Fatalf("OnStderr got %q", got)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if c.State() != StateClosed {
		t.Fatalf("state = %s", c.State())
	}
}
