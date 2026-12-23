package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// Ported from pi packages/mcp/test/client.test.ts at bd6ea5c9, "McpClient on
// the stateless revision (2026-07-28)" and "McpClient subscriptions".

type object = map[string]any

const statelessTestMeta = `"io.modelcontextprotocol/protocolVersion":"2026-07-28",` +
	`"io.modelcontextprotocol/clientInfo":{"name":"test-client","version":"1.0.0"}`

const statelessRootsMeta = `{` + statelessTestMeta + `,"io.modelcontextprotocol/clientCapabilities":{"roots":{}}}`

var testImplementation = Implementation{Name: "test-client", Version: "1.0.0"}

func reply(value any) func(Message) (any, error) {
	return func(Message) (any, error) { return value, nil }
}

func failWith(code int, message string) func(Message) (any, error) {
	return func(Message) (any, error) { return nil, &Error{Code: code, Message: message} }
}

// newStatelessServer only speaks MCP 2026-07-28: it rejects initialize as SDK
// servers without legacy support do.
func newStatelessServer(t *testing.T) (*InMemoryTransport, *testServer) {
	t.Helper()
	clientT, s := newTestServer(t)
	s.setHandler("initialize", failWith(-32022, "Unsupported protocol version: 2025-11-25"))
	s.setHandler("server/discover", reply(object{
		"supportedVersions": []string{"2026-07-28"}, "capabilities": object{"tools": object{}},
		"instructions": "Stateless tools.", "resultType": "complete",
		"_meta": object{"io.modelcontextprotocol/serverInfo": object{"name": "stateless-server", "version": "3.0.0"}},
	}))
	return clientT, s
}

func (s *testServer) requests(method string) []Message {
	var out []Message
	for _, m := range s.received() {
		if m.IsRequest() && (method == "" || m.Method == method) {
			out = append(out, m)
		}
	}
	return out
}

func (s *testServer) requestMethods() string {
	var out []string
	for _, m := range s.requests("") {
		out = append(out, m.Method)
	}
	return strings.Join(out, ",")
}

type sentMessage struct {
	method  string
	headers map[string]string
}

// headerTransport stands in for HTTP and records the headers the client asks
// for; the in-memory transport carries none.
type headerTransport struct {
	Transport
	mu   sync.Mutex
	sent []sentMessage
}

func (h *headerTransport) SendWithHeaders(ctx context.Context, m Message, headers map[string]string) error {
	h.mu.Lock()
	h.sent = append(h.sent, sentMessage{m.Method, headers})
	h.mu.Unlock()
	return h.Transport.Send(ctx, m)
}

func (h *headerTransport) Send(ctx context.Context, m Message) error {
	return h.SendWithHeaders(ctx, m, nil)
}

func (h *headerTransport) last(n int) []sentMessage {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]sentMessage(nil), h.sent[len(h.sent)-n:]...)
}

func connectStateless(t *testing.T, opts ClientOptions) (*Client, *testServer, *headerTransport) {
	t.Helper()
	clientT, s := newStatelessServer(t)
	transport := &headerTransport{Transport: clientT}
	opts.Implementation = testImplementation
	opts.Roots = func(context.Context) ([]Root, error) {
		return []Root{{URI: "file:///workspace", Name: "workspace"}}, nil
	}
	c := NewClient(opts)
	if _, err := c.Connect(context.Background(), transport); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, s, transport
}

func connectError(t *testing.T, transport Transport, opts ClientOptions) error {
	t.Helper()
	opts.Implementation = testImplementation
	_, err := NewClient(opts).Connect(context.Background(), transport)
	if err == nil {
		t.Fatal("connected")
	}
	return err
}

func wantError(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || err.Error() != want {
		t.Fatalf("error %v, want %q", err, want)
	}
}

func headerTool(name, property, typ, header string) object {
	return object{"name": name, "inputSchema": object{"type": "object", "properties": object{property: object{"type": typ, "x-mcp-header": header}}}}
}

func TestStatelessAsksOnlyWhenInitializeIsRejected(t *testing.T) {
	c, s, _ := connectStateless(t, ClientOptions{LogLevel: "info"})
	if info := c.ServerInfo(); c.ProtocolVersion() != "2026-07-28" || info == nil || *info != (Implementation{Name: "stateless-server", Version: "3.0.0"}) {
		t.Fatalf("version %s info %+v", c.ProtocolVersion(), info)
	}
	if caps := c.ServerCapabilities(); caps == nil || caps.Tools == nil || c.Instructions() != "Stateless tools." {
		t.Fatalf("capabilities %+v instructions %q", caps, c.Instructions())
	}
	s.setHandler("tools/list", reply(object{"tools": []any{}}))
	if _, err := c.ListTools(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := s.requestMethods(); got != "initialize,server/discover,tools/list" {
		t.Fatal(got)
	}
	// No handshake notification; every request names the version, the client
	// and the log level.
	msgs := s.received()
	if len(msgs) != 3 {
		t.Fatalf("messages %+v", msgs)
	}
	meta := `{"_meta":` + strings.TrimSuffix(statelessRootsMeta, "}") + `,"io.modelcontextprotocol/logLevel":"info"}}`
	jsonEqual(t, msgs[1].Params, meta)
	jsonEqual(t, msgs[2].Params, meta)
}

func TestStatelessPinned(t *testing.T) {
	c, s, _ := connectStateless(t, ClientOptions{Protocol: ProtocolStateless})
	if c.ProtocolVersion() != "2026-07-28" || s.requestMethods() != "server/discover" {
		t.Fatalf("%s %s", c.ProtocolVersion(), s.requestMethods())
	}
	legacyT, legacy := newTestServer(t)
	wantError(t, connectError(t, legacyT, ClientOptions{Protocol: ProtocolStateless}), "Method not found: server/discover")
	if got := legacy.requestMethods(); got != "server/discover" {
		t.Fatal(got)
	}
}

func TestInitializeErrorIsReportedWhenDiscoverFailsToo(t *testing.T) {
	clientT, s := newTestServer(t)
	s.setHandler("initialize", failWith(-32600, "bad initialize"))
	err := connectError(t, clientT, ClientOptions{})
	wantError(t, err, "bad initialize")
	var rejected *InitializeRejectedError
	var answer *Error
	if !errors.As(err, &rejected) || rejected.DiscoverError.Error() != "Method not found: server/discover" || !errors.As(err, &answer) || answer.Code != -32600 {
		t.Fatalf("%#v", err)
	}
	if got := s.requestMethods(); got != "initialize,server/discover" {
		t.Fatal(got)
	}
	// A server that ignores the request does not hold up the error for longer
	// than the request timeout.
	silentT, silent := newTestServer(t)
	silent.setHandler("initialize", failWith(-32600, "bad initialize"))
	silent.setHandler("server/discover", never(t))
	wantError(t, connectError(t, silentT, ClientOptions{RequestTimeout: 100 * time.Millisecond}), "bad initialize")
}

func TestInitializeAnsweredWithTheStatelessRevision(t *testing.T) {
	clientT, s := newStatelessServer(t)
	s.setHandler("initialize", reply(object{"protocolVersion": "2026-07-28", "capabilities": object{}, "serverInfo": object{"name": "s", "version": "3"}}))
	c := NewClient(ClientOptions{Implementation: testImplementation})
	if _, err := c.Connect(context.Background(), clientT); err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.ProtocolVersion() != "2026-07-28" || len(s.received()) != 2 || s.requestMethods() != "initialize,server/discover" {
		t.Fatalf("%s %+v", c.ProtocolVersion(), s.received())
	}
}

func TestDiscoverErrorIsReportedForAStatelessServer(t *testing.T) {
	clientT, s := newStatelessServer(t)
	s.setHandler("server/discover", failWith(-32021, "Missing required client capability: elicitation"))
	err := connectError(t, clientT, ClientOptions{})
	wantError(t, err, "Missing required client capability: elicitation")
	var rejected *InitializeRejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("%#v", err)
	}
}

func TestInitializeRejectionIsReportedWhenTheServerIsGone(t *testing.T) {
	clientT, s := newStatelessServer(t)
	gone := never(t)
	s.setHandler("server/discover", func(m Message) (any, error) { _ = s.transport.Close(); return gone(m) })
	err := connectError(t, clientT, ClientOptions{})
	wantError(t, err, "Unsupported protocol version: 2025-11-25")
	var rejected *InitializeRejectedError
	var closed *ConnectionClosedError
	if !errors.As(err, &rejected) || !errors.As(rejected.DiscoverError, &closed) {
		t.Fatalf("%#v", err)
	}
}

func TestConnectTimeout(t *testing.T) {
	clientT, s := newStatelessServer(t)
	s.setHandler("server/discover", never(t))
	err := connectError(t, clientT, ClientOptions{Protocol: ProtocolStateless, RequestTimeout: time.Minute, ConnectTimeout: 20 * time.Millisecond})
	wantError(t, err, "MCP request timed out after 20ms")
}

func TestNoDiscoverWhenInitializeFailsWithoutAnAnswer(t *testing.T) {
	clientT, s := newTestServer(t)
	s.setHandler("initialize", never(t))
	err := connectError(t, clientT, ClientOptions{RequestTimeout: 20 * time.Millisecond})
	var timeout *TimeoutError
	if !errors.As(err, &timeout) || s.requestMethods() != "initialize" {
		t.Fatalf("%v %s", err, s.requestMethods())
	}
}

func TestDiscoverWithoutThisClientsVersion(t *testing.T) {
	clientT, s := newStatelessServer(t)
	s.setHandler("server/discover", reply(object{"supportedVersions": []string{"2027-01-01", "2028-01-01"}, "capabilities": object{}}))
	wantError(t, connectError(t, clientT, ClientOptions{Protocol: ProtocolStateless}),
		"MCP server supports none of this client's protocol versions: 2027-01-01,2028-01-01")
}

func TestInvalidDiscoverResults(t *testing.T) {
	for _, raw := range []string{
		`null`, `[]`, `{}`, `{"supportedVersions":"2026-07-28","capabilities":{}}`,
		`{"supportedVersions":[null],"capabilities":{}}`, `{"supportedVersions":[],"capabilities":null}`,
		`{"supportedVersions":[],"capabilities":{},"instructions":1}`,
	} {
		if _, err := validateDiscoverResult(json.RawMessage(raw)); err == nil || err.Error() != "Invalid MCP server/discover result" {
			t.Errorf("%s: %v", raw, err)
		}
	}
	// Servers should name themselves, but need not.
	res, err := validateDiscoverResult(json.RawMessage(`{"supportedVersions":["x"],"capabilities":{},"_meta":{"io.modelcontextprotocol/serverInfo":{"name":"s"}}}`))
	if err != nil || res.serverInfo != nil {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestInputRequestsAreAnswered(t *testing.T) {
	c, s, _ := connectStateless(t, ClientOptions{})
	s.setHandler("tools/call", func(m Message) (any, error) {
		var p rawMessage
		_ = json.Unmarshal(m.Params, &p)
		if p["requestState"] == nil {
			return object{"resultType": "input_required", "inputRequests": object{"roots": object{"method": "roots/list"}}, "requestState": "state-1"}, nil
		}
		return object{"resultType": "complete", "content": []any{object{"type": "text", "text": string(p["inputResponses"])}}}, nil
	})
	res, err := c.CallTool(context.Background(), "needs-roots", object{"a": 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	const responses = `{"roots":{"roots":[{"uri":"file:///workspace","name":"workspace"}]}}`
	jsonEqual(t, json.RawMessage(res.Content[0].Text), responses)
	calls := s.requests("tools/call")
	if len(calls) != 2 || string(calls[0].ID) == string(calls[1].ID) {
		t.Fatalf("calls %+v", calls)
	}
	jsonEqual(t, calls[0].Params, `{"name":"needs-roots","arguments":{"a":1},"_meta":`+statelessRootsMeta+`}`)
	jsonEqual(t, calls[1].Params, `{"name":"needs-roots","arguments":{"a":1},"inputResponses":`+responses+`,"requestState":"state-1","_meta":`+statelessRootsMeta+`}`)
}

// Go-only: each round answers the original request; nothing of an earlier
// answer stays (pi spreads the answer over the original params).
func TestInputAnswersDoNotAccumulate(t *testing.T) {
	c, s, _ := connectStateless(t, ClientOptions{})
	s.setHandler("tools/call", func(Message) (any, error) {
		switch len(s.requests("tools/call")) {
		case 1:
			return object{"resultType": "input_required", "requestState": "first"}, nil
		case 2:
			return object{"resultType": "input_required", "inputRequests": object{"r": object{"method": "roots/list"}}}, nil
		}
		return toolText("ok"), nil
	})
	if _, err := c.CallTool(context.Background(), "x", nil, nil); err != nil {
		t.Fatal(err)
	}
	jsonEqual(t, s.requests("tools/call")[2].Params, `{"name":"x","inputResponses":{"r":{"roots":[{"uri":"file:///workspace","name":"workspace"}]}},"_meta":`+statelessRootsMeta+`}`)
}

func TestRequestsThatCannotComplete(t *testing.T) {
	c, s, _ := connectStateless(t, ClientOptions{})
	ctx := context.Background()
	s.setHandler("tools/call", func(m Message) (any, error) {
		if strings.Contains(string(m.Params), `"form"`) {
			return object{"resultType": "input_required", "inputRequests": object{"form": object{"method": "elicitation/create", "params": object{}}}}, nil
		}
		return object{"resultType": "input_required", "requestState": "again"}, nil
	})
	call := func(name string) error { _, err := c.CallTool(ctx, name, nil, nil); return err }
	list := func() error { _, err := c.ListTools(ctx, nil); return err }
	wantError(t, call("form"), "MCP server asked for input this client does not provide: elicitation/create")
	wantError(t, call("loop"), "MCP tools/call still asks for input after 16 rounds")
	if n := len(s.requests("tools/call")); n != 17 {
		t.Fatalf("%d calls", n)
	}
	s.setHandler("tools/list", reply(object{"resultType": "input_required", "requestState": "x"}))
	wantError(t, list(), "MCP tools/list result asks for input, which it may not")
	s.setHandler("tools/list", reply(object{"resultType": "task", "tools": []any{}}))
	wantError(t, list(), "Unsupported MCP tools/list result type: task")
	s.setHandler("tools/list", reply(object{"resultType": 1, "tools": []any{}}))
	wantError(t, list(), "Unsupported MCP tools/list result type: 1")
	s.setHandler("tools/call", reply(object{"resultType": "upload_required", "uploads": []any{}, "requestState": "s"}))
	wantError(t, call("upload"), "Unsupported MCP tools/call result type: upload_required")
	for want, result := range map[string]object{
		"Invalid input requests in MCP tools/call result":                                         {"resultType": "input_required", "inputRequests": object{"x": object{"params": object{}}}},
		"Invalid request state in MCP tools/call result":                                          {"resultType": "input_required", "requestState": 1},
		"MCP tools/call result requires input but names neither input requests nor request state": {"resultType": "input_required"},
	} {
		s.setHandler("tools/call", reply(result))
		wantError(t, call("bad"), want)
	}
}

func TestExtensionsAreDeclaredAndRead(t *testing.T) {
	c, s, _ := connectStateless(t, ClientOptions{Capabilities: ClientCapabilities{
		Extensions: object{"io.modelcontextprotocol/files": object{"upload": object{}}},
	}})
	s.setHandler("tools/list", reply(object{"tools": []any{}}))
	if _, err := c.ListTools(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	jsonEqual(t, s.requests("tools/list")[0].Params, `{"_meta":{`+statelessTestMeta+
		`,"io.modelcontextprotocol/clientCapabilities":{"extensions":{"io.modelcontextprotocol/files":{"upload":{}}},"roots":{}}}}`)

	clientT, advertising := newStatelessServer(t)
	advertising.setHandler("server/discover", reply(object{"supportedVersions": []string{"2026-07-28"},
		"capabilities": object{"extensions": object{"io.modelcontextprotocol/files": object{"maxInlineBytes": 1024}}}}))
	d := NewClient(ClientOptions{Implementation: testImplementation, Protocol: ProtocolStateless})
	if _, err := d.Connect(context.Background(), clientT); err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	jsonEqual(t, d.ServerCapabilities().Extensions, `{"io.modelcontextprotocol/files":{"maxInlineBytes":1024}}`)
}

func TestExtensionResultsAreAnswered(t *testing.T) {
	c, s, transport := connectStateless(t, ClientOptions{})
	ctx := context.Background()
	s.setHandler("tools/list", reply(object{"tools": []any{headerTool("save", "folder", "string", "Folder")}}))
	if _, err := c.ListTools(ctx, nil); err != nil {
		t.Fatal(err)
	}
	s.setHandler("tools/call", func(m Message) (any, error) {
		var p struct{ RequestState string }
		_ = json.Unmarshal(m.Params, &p)
		switch p.RequestState {
		case "":
			return object{"resultType": "upload_required", "uploads": []any{object{"fileId": "f1"}}, "requestState": "uploaded"}, nil
		case "uploaded": // a later round of the same request may still ask for input
			return object{"resultType": "input_required", "inputRequests": object{"roots": object{"method": "roots/list"}}, "requestState": "r"}, nil
		}
		return toolText("saved"), nil
	})
	var seen []json.RawMessage
	res, err := c.CallTool(ctx, "save", object{"folder": "docs", "size": 3}, &RequestOptions{
		OnExtensionResult: func(_ context.Context, result json.RawMessage) (string, error) {
			seen = append(seen, result)
			return "uploaded", nil
		},
	})
	if err != nil || res.Content[0].Text != "saved" || len(seen) != 1 {
		t.Fatalf("%+v %v seen %s", res, err, seen)
	}
	jsonEqual(t, seen[0], `{"resultType":"upload_required","uploads":[{"fileId":"f1"}],"requestState":"uploaded"}`)
	calls := s.requests("tools/call")
	if len(calls) != 3 {
		t.Fatalf("calls %+v", calls)
	}
	const start = `{"name":"save","arguments":{"folder":"docs","size":3},"_meta":` + statelessRootsMeta
	jsonEqual(t, calls[0].Params, start+`}`)
	jsonEqual(t, calls[1].Params, start+`,"requestState":"uploaded"}`)
	jsonEqual(t, calls[2].Params, start+`,"requestState":"r","inputResponses":{"roots":{"roots":[{"uri":"file:///workspace","name":"workspace"}]}}}`)
	for _, m := range transport.last(3) {
		if !reflect.DeepEqual(m, sentMessage{"tools/call", map[string]string{"Mcp-Param-Folder": "docs"}}) {
			t.Fatalf("sent %+v", m)
		}
	}
}

func TestExtensionRequestIsNotSentAgainAfterAFailure(t *testing.T) {
	c, s, _ := connectStateless(t, ClientOptions{})
	wait := never(t)
	s.setHandler("tools/call", func(m Message) (any, error) {
		if !strings.Contains(string(m.Params), "requestState") {
			return object{"resultType": "upload_required", "uploads": []any{}, "requestState": "s"}, nil
		}
		return wait(m)
	})
	call := func(timeout time.Duration, state string, err error) error {
		_, callErr := c.CallTool(context.Background(), "save", object{}, &RequestOptions{Timeout: timeout,
			OnExtensionResult: func(context.Context, json.RawMessage) (string, error) { return state, err }})
		return callErr
	}
	wantError(t, call(0, "", errors.New("upload failed")), "upload failed")
	if n := len(s.requests("tools/call")); n != 1 {
		t.Fatalf("%d calls", n)
	}
	// The outcome of an attempt that gets no answer is unknown: the tool may
	// have run.
	var timeout *TimeoutError
	if err := call(100*time.Millisecond, "s", nil); !errors.As(err, &timeout) {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if n := len(s.requests("tools/call")); n != 3 {
		t.Fatalf("%d calls", n)
	}
}

func TestHeaderArgumentsAreMirrored(t *testing.T) {
	c, s, transport := connectStateless(t, ClientOptions{})
	var errs []string
	c.OnError(func(err error) { errs = append(errs, err.Error()) })
	s.setHandler("tools/list", reply(object{"tools": []any{headerTool("deploy", "region", "string", "Region"), headerTool("broken", "data", "object", "Data")}}))
	tools, err := c.ListTools(context.Background(), nil)
	if err != nil || len(tools) != 1 || tools[0].Name != "deploy" {
		t.Fatalf("%+v %v", tools, err)
	}
	if want := []string{`Excluded MCP tool "broken": x-mcp-header "Data" must be on a string, integer, or boolean property`}; !reflect.DeepEqual(errs, want) {
		t.Fatalf("errors %q", errs)
	}
	s.setHandler("tools/call", reply(object{"content": []any{}}))
	if _, err := c.CallTool(context.Background(), "deploy", object{"region": "us-west1"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := transport.last(1)[0]; !reflect.DeepEqual(got, sentMessage{"tools/call", map[string]string{"Mcp-Param-Region": "us-west1"}}) {
		t.Fatalf("sent %+v", got)
	}
}

func TestInvalidHeaderToolsStayWithoutHeaders(t *testing.T) {
	clientT, s := newStatelessServer(t)
	c := NewClient(ClientOptions{Implementation: testImplementation})
	if _, err := c.Connect(context.Background(), clientT); err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s.setHandler("tools/list", reply(object{"tools": []any{headerTool("broken", "data", "object", "Data")}}))
	if tools, err := c.ListTools(context.Background(), nil); err != nil || len(tools) != 1 {
		t.Fatalf("%+v %v", tools, err)
	}
}

func TestStatelessPing(t *testing.T) {
	c, s, _ := connectStateless(t, ClientOptions{})
	if err := c.Ping(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := s.requestMethods(); got != "initialize,server/discover,server/discover" {
		t.Fatal(got)
	}
}

func TestHeaderMismatchListsToolsAndRetriesOnce(t *testing.T) {
	c, s, transport := connectStateless(t, ClientOptions{})
	s.setHandler("tools/list", reply(object{"tools": []any{headerTool("deploy", "region", "string", "Region")}}))
	s.setHandler("tools/call", func(Message) (any, error) {
		if len(s.requests("tools/call")) == 1 {
			return nil, &Error{Code: -32020, Message: "Header mismatch: Mcp-Param-Region"}
		}
		return toolText("ok"), nil
	})
	// Called before the tools were listed: no bindings yet.
	res, err := c.CallTool(context.Background(), "deploy", object{"region": "eu"}, nil)
	if err != nil || res.Content[0].Text != "ok" {
		t.Fatalf("%+v %v", res, err)
	}
	want := []sentMessage{{"tools/call", nil}, {"tools/list", nil}, {"tools/call", map[string]string{"Mcp-Param-Region": "eu"}}}
	if got := transport.last(3); !reflect.DeepEqual(got, want) {
		t.Fatalf("sent %+v", got)
	}
	s.setHandler("tools/call", failWith(-32020, "Header mismatch"))
	_, err = c.CallTool(context.Background(), "deploy", object{"region": "eu"}, nil)
	wantError(t, err, "Header mismatch")
	if n := len(s.requests("tools/call")); n != 4 {
		t.Fatalf("%d calls", n)
	}
}

// listening makes the server acknowledge subscriptions/listen with agreed and
// keep it open.
func listening(t *testing.T, s *testServer, agreed object) {
	wait := never(t)
	s.setHandler("subscriptions/listen", func(m Message) (any, error) {
		s.notify("notifications/subscriptions/acknowledged", object{
			"_meta": object{"io.modelcontextprotocol/subscriptionId": m.ID}, "notifications": agreed})
		return wait(m)
	})
}

func (s *testServer) notify(method string, params any) {
	data, _ := json.Marshal(params)
	_ = s.transport.Send(context.Background(), Message{JSONRPC: "2.0", Method: method, Params: data})
}

func ended(t *testing.T, sub *Subscription) error {
	t.Helper()
	select {
	case <-sub.Done():
		return sub.Err()
	case <-time.After(2 * time.Second):
		t.Fatal("subscription still open")
		return nil
	}
}

func (s *testServer) cancelled(id json.RawMessage) bool {
	for _, m := range s.received() {
		var p rawMessage
		if m.Method == "notifications/cancelled" && json.Unmarshal(m.Params, &p) == nil && string(p["requestId"]) == string(id) {
			return true
		}
	}
	return false
}

func TestSubscriptionDeliversUntilClosed(t *testing.T) {
	c, s, _ := connectStateless(t, ClientOptions{})
	listening(t, s, object{"toolsListChanged": true, "bogus": 1})
	changed := make(chan json.RawMessage, 1)
	c.OnNotification("notifications/tools/list_changed", func(p json.RawMessage) { changed <- p })
	sub, err := c.Listen(context.Background(), SubscriptionFilter{ToolsListChanged: true, PromptsListChanged: true})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sub.Notifications, SubscriptionFilter{ToolsListChanged: true}) {
		t.Fatalf("agreed %+v", sub.Notifications)
	}
	listen := s.requests("subscriptions/listen")[0]
	jsonEqual(t, listen.Params, `{"notifications":{"toolsListChanged":true,"promptsListChanged":true},"_meta":`+statelessRootsMeta+`}`)
	s.notify("notifications/tools/list_changed", object{"_meta": object{"io.modelcontextprotocol/subscriptionId": listen.ID}})
	select {
	case <-changed:
	case <-time.After(2 * time.Second):
		t.Fatal("no notification")
	}
	sub.Close()
	if err := ended(t, sub); err != nil {
		t.Fatal(err)
	}
	// Over stdio, a client ends a subscription with notifications/cancelled.
	waitFor(t, "notifications/cancelled", func() bool { return s.cancelled(listen.ID) })
}

func TestSubscriptionEndedByTheServer(t *testing.T) {
	c, s, _ := connectStateless(t, ClientOptions{})
	listening(t, s, object{"toolsListChanged": true})
	listen := func() (*Subscription, json.RawMessage) {
		sub, err := c.Listen(context.Background(), SubscriptionFilter{ToolsListChanged: true})
		if err != nil {
			t.Fatal(err)
		}
		requests := s.requests("subscriptions/listen")
		return sub, requests[len(requests)-1].ID
	}
	first, id := listen()
	_ = s.transport.Send(context.Background(), Message{JSONRPC: "2.0", ID: id, Result: json.RawMessage(`{"resultType":"complete"}`)})
	if err := ended(t, first); err != nil {
		t.Fatal(err)
	}
	second, id := listen()
	s.notify("notifications/cancelled", object{"requestId": id, "reason": "shutdown"})
	if err := ended(t, second); err != nil {
		t.Fatal(err)
	}
	// The client does not cancel a subscription the server already ended.
	time.Sleep(20 * time.Millisecond)
	if s.cancelled(id) {
		t.Fatal("cancelled a subscription the server ended")
	}
}

func TestSubscriptionFailures(t *testing.T) {
	c, s, _ := connectStateless(t, ClientOptions{})
	s.setHandler("subscriptions/listen", reply(object{"resultType": "complete"}))
	_, err := c.Listen(context.Background(), SubscriptionFilter{ToolsListChanged: true})
	wantError(t, err, "MCP subscription ended before the server acknowledged it")

	open, server, _ := connectStateless(t, ClientOptions{})
	listening(t, server, object{"toolsListChanged": true})
	sub, err := open.Listen(context.Background(), SubscriptionFilter{ToolsListChanged: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = server.transport.Close()
	wantError(t, ended(t, sub), "MCP connection closed")

	legacy, _ := connectTest(t)
	_, err = legacy.Listen(context.Background(), SubscriptionFilter{ToolsListChanged: true})
	wantError(t, err, "subscriptions/listen needs a server on the stateless revision")
}

// goneTransport answers server/discover and closes at once.
type goneTransport struct {
	transportEvents
	answer json.RawMessage
}

func (*goneTransport) Start(context.Context) error { return nil }
func (*goneTransport) Close() error                { return nil }
func (g *goneTransport) Send(_ context.Context, m Message) error {
	if m.Method == "server/discover" {
		g.emitMessage(Message{JSONRPC: "2.0", ID: m.ID, Result: g.answer})
		g.emitClose()
	}
	return nil
}

// Go-only: a server that goes right after its answer is not reported as
// connected; the stateless revision sends nothing more that would notice.
func TestConnectFailsWhenTheServerGoesAfterItsAnswer(t *testing.T) {
	// The long list keeps the client reading the answer while the close arrives.
	versions := make([]string, 200_000)
	for i := range versions {
		versions[i] = "2026-07-28"
	}
	answer, _ := json.Marshal(object{"supportedVersions": versions, "capabilities": object{}})
	c := NewClient(ClientOptions{Implementation: testImplementation, Protocol: ProtocolStateless})
	_, err := c.Connect(context.Background(), &goneTransport{answer: answer})
	var closed *ConnectionClosedError
	if !errors.As(err, &closed) || c.State() != StateClosed {
		t.Fatalf("%v, state %s", err, c.State())
	}
}
