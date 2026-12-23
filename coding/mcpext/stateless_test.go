package mcpext

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/mcp"
)

// Ported from pi packages/coding-agent/test/mcp-extension.test.ts at bd6ea5c9:
// servers that only speak MCP 2026-07-28.

type statelessRequests struct {
	mu   sync.Mutex
	list []mcp.Message
}

func (r *statelessRequests) add(m mcp.Message) {
	r.mu.Lock()
	r.list = append(r.list, m)
	r.mu.Unlock()
}

func (r *statelessRequests) of(method string) (out []mcp.Message) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.list {
		if m.Method == method {
			out = append(out, m)
		}
	}
	return out
}

func (r *statelessRequests) methods() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, m := range r.list {
		out = append(out, m.Method)
	}
	return strings.Join(out, ",")
}

type statelessFake struct {
	requests *statelessRequests
	// after is what the server does once it rejected initialize: "" stays;
	// "exit": it is gone, as rmcp servers are; "refuse": it refuses stateless
	// requests on that connection, as Python servers tie a process to the
	// revision of its first message; "ignore": it does not answer them.
	after string
	// rejection is the error code of initialize; 0 means -32022, which only
	// servers of 2026-07-28 send.
	rejection int
	// listChanged advertises tool list changes.
	listChanged bool
	// endListens ends that many subscriptions as soon as they are acknowledged.
	endListens *atomic.Int32
	// agreeNothing acknowledges subscriptions without tool list changes.
	agreeNothing bool
	server       *mcp.InMemoryTransport
}

func (f *statelessFake) open() mcp.Transport {
	client, server := mcp.NewInMemoryTransportPair()
	f.server = server
	rejected := false // only touched by the delivery goroutine
	server.OnMessage(func(m mcp.Message) {
		if m.Method == "notifications/cancelled" {
			f.requests.add(m)
		}
		if !m.IsRequest() {
			return
		}
		f.requests.add(m)
		send := func(msg mcp.Message) { msg.JSONRPC = "2.0"; _ = server.Send(context.Background(), msg) }
		result := func(raw string) { send(mcp.Message{ID: m.ID, Result: json.RawMessage(raw)}) }
		switch {
		case rejected && f.after == "exit":
			go server.Close()
		case rejected && f.after == "refuse":
			send(mcp.Message{ID: m.ID, Error: &mcp.ErrorObject{Code: -32600, Message: "This connection serves the handshake protocol era"}})
		case rejected && f.after == "ignore":
		case m.Method == "initialize":
			rejected = true
			code := f.rejection
			if code == 0 {
				code = -32022
			}
			send(mcp.Message{ID: m.ID, Error: &mcp.ErrorObject{Code: code, Message: "Unsupported protocol version"}})
		case m.Method == "server/discover":
			caps, _ := json.Marshal(map[string]any{"tools": map[string]any{"listChanged": f.listChanged}})
			result(`{"supportedVersions":["2026-07-28"],"capabilities":` + string(caps) + `}`)
		case m.Method == "subscriptions/listen":
			agreed := `{"toolsListChanged":true}`
			if f.agreeNothing {
				agreed = `{}`
			}
			send(mcp.Message{Method: "notifications/subscriptions/acknowledged",
				Params: json.RawMessage(`{"_meta":{"io.modelcontextprotocol/subscriptionId":` + string(m.ID) + `},"notifications":` + agreed + `}`)})
			if f.endListens != nil && f.endListens.Add(-1) >= 0 {
				result(`{"resultType":"complete"}`)
			}
		case m.Method == "tools/list":
			result(`{"tools":[{"name":"echo","inputSchema":{"type":"object"}}]}`)
		default:
			result(`{"resultType":"complete","content":[{"type":"text","text":"ok"}]}`)
		}
	})
	_ = server.Start(context.Background())
	return client
}

func pinnedEntry() ServerEntry {
	entry := stdioEntry("fake")
	entry.Config.Protocol = mcp.ProtocolStateless
	return entry
}

func mustConnect(t *testing.T, c *Connection) *mcp.Client {
	t.Helper()
	client, err := c.Client(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestStatelessServerConnectsAndIsAskedForLogs(t *testing.T) {
	f := &statelessFake{requests: &statelessRequests{}}
	c := NewConnection(ConnectionOptions{Entry: stdioEntry("fake"), Cwd: t.TempDir(),
		NewTransport: func(ServerEntry, string, mcp.AuthProvider) (mcp.Transport, error) { return f.open(), nil },
		Log:          func(string, json.RawMessage) {}})
	defer c.Close()
	if v := mustConnect(t, c).ProtocolVersion(); v != "2026-07-28" {
		t.Fatal(v)
	}
	if tools := c.Tools(); len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools %+v", tools)
	}
	r, err := c.CallTool(context.Background(), "echo", map[string]any{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	okText(t, r)
	if got := f.requests.methods(); got != "initialize,server/discover,tools/list,tools/call" {
		t.Fatal(got)
	}
	var params struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	_ = json.Unmarshal(f.requests.of("server/discover")[0].Params, &params)
	if string(params.Meta["io.modelcontextprotocol/logLevel"]) != `"info"` ||
		string(params.Meta["io.modelcontextprotocol/clientCapabilities"]) != `{"roots":{}}` {
		t.Fatalf("meta %s", params.Meta)
	}

	// Pinned, the server is not asked to initialize; without a log, it is not
	// asked for log messages.
	p := &statelessFake{requests: &statelessRequests{}}
	mustConnect(t, connectWith(t, pinnedEntry(), p.open).Connection)
	if got := p.requests.methods(); got != "server/discover,tools/list" {
		t.Fatal(got)
	}
	if raw := string(p.requests.of("tools/list")[0].Params); strings.Contains(raw, "logLevel") {
		t.Fatal(raw)
	}
}

func TestStdioServerIsStartedAgainStateless(t *testing.T) {
	for _, after := range []string{"exit", "refuse"} {
		for _, protocol := range []mcp.ProtocolMode{"", mcp.ProtocolAuto} {
			requests := &statelessRequests{}
			open := func() mcp.Transport { return (&statelessFake{requests: requests, after: after}).open() }
			entry := stdioEntry("fake")
			entry.Config.Protocol = protocol
			c := connectWith(t, entry, open, open)
			if v := mustConnect(t, c.Connection).ProtocolVersion(); v != "2026-07-28" || c.opened.Load() != 2 {
				t.Fatalf("%s: version %s, opened %d", after, v, c.opened.Load())
			}
			if got := requests.methods(); got != "initialize,server/discover,server/discover,tools/list" {
				t.Fatalf("%s: %s", after, got)
			}
		}
	}
	// Only once, and not for servers that answer initialize.
	legacy := connectWith(t, stdioEntry("fake"), fake(fakeServerOptions{}))
	mustConnect(t, legacy.Connection)
	if legacy.opened.Load() != 1 {
		t.Fatalf("opened %d", legacy.opened.Load())
	}
}

func TestFirstFailureIsReportedWhenRestartingDoesNotHelp(t *testing.T) {
	refuse := func() mcp.Transport { return (&statelessFake{requests: &statelessRequests{}, after: "refuse"}).open() }
	c := connectWith(t, stdioEntry("fake"), refuse, failAll(400, "second failure"))
	// The rejection proved a server of 2026-07-28, so its refusal of
	// server/discover is the error.
	if _, err := c.Client(context.Background()); err == nil ||
		err.Error() != `MCP server "fake" failed to connect: This connection serves the handshake protocol era` || c.opened.Load() != 2 {
		t.Fatalf("%v, opened %d", err, c.opened.Load())
	}

	// HTTP servers are not started again.
	h := connectWith(t, httpEntry("fake", map[string]string{"Authorization": "x"}), refuse, refuse)
	if _, err := h.Client(context.Background()); err == nil || h.opened.Load() != 1 {
		t.Fatalf("%v, opened %d", err, h.opened.Load())
	}

	entry := stdioEntry("fake")
	entry.Config.Timeout = 0.1
	ignore := func() mcp.Transport { return (&statelessFake{requests: &statelessRequests{}, after: "ignore"}).open() }
	i := connectWith(t, entry, ignore, ignore)
	if _, err := i.Client(context.Background()); err == nil || !strings.HasSuffix(err.Error(), "MCP request timed out after 100ms") || i.opened.Load() != 1 {
		t.Fatalf("%v, opened %d", err, i.opened.Load())
	}
	// Go-only: nor after a timeout of a server whose rejection proved nothing.
	unproven := func() mcp.Transport {
		return (&statelessFake{requests: &statelessRequests{}, after: "ignore", rejection: -32600}).open()
	}
	u := connectWith(t, entry, unproven, unproven)
	if _, err := u.Client(context.Background()); err == nil || !strings.HasSuffix(err.Error(), "Unsupported protocol version") || u.opened.Load() != 1 {
		t.Fatalf("%v, opened %d", err, u.opened.Load())
	}
}

func TestToolChangesAreFollowedThroughASubscription(t *testing.T) {
	f := &statelessFake{requests: &statelessRequests{}, listChanged: true}
	c := connectWith(t, pinnedEntry(), f.open)
	mustConnect(t, c.Connection)
	waitUntil(t, func() bool { return len(f.requests.of("subscriptions/listen")) == 1 })
	if raw := string(f.requests.of("subscriptions/listen")[0].Params); !strings.Contains(raw, `"notifications":{"toolsListChanged":true}`) {
		t.Fatal(raw)
	}
	_ = f.server.Send(context.Background(), mcp.Message{JSONRPC: "2.0", Method: "notifications/tools/list_changed"})
	waitUntil(t, func() bool { return len(f.requests.of("tools/list")) == 2 })
}

func shortListenDelays(t *testing.T) {
	saved := listenRetryDelays
	listenRetryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Minute}
	t.Cleanup(func() { listenRetryDelays = saved })
}

// Go-only: an ended subscription is reopened and the tools listed again, since
// changes in between were missed; it is closed for good when the server agrees
// to nothing.
func TestToolChangeSubscriptionIsReopened(t *testing.T) {
	shortListenDelays(t)
	ends := &atomic.Int32{}
	ends.Store(2)
	f := &statelessFake{requests: &statelessRequests{}, listChanged: true, endListens: ends}
	c := connectWith(t, pinnedEntry(), f.open)
	mustConnect(t, c.Connection)
	waitUntil(t, func() bool {
		return len(f.requests.of("subscriptions/listen")) == 3 && len(f.requests.of("tools/list")) == 3
	})

	n := &statelessFake{requests: &statelessRequests{}, listChanged: true, agreeNothing: true}
	nc := connectWith(t, pinnedEntry(), n.open)
	mustConnect(t, nc.Connection)
	waitUntil(t, func() bool { return len(n.requests.of("notifications/cancelled")) == 1 })
	time.Sleep(30 * time.Millisecond)
	if got := len(n.requests.of("subscriptions/listen")); got != 1 {
		t.Fatalf("%d subscriptions", got)
	}
}
