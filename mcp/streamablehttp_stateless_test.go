package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Ported from pi packages/mcp/test/streamable-http.test.ts at bd6ea5c9,
// "StreamableHttpTransport on the stateless revision (2026-07-28)".

// statelessHTTPHandler only speaks MCP 2026-07-28, answering like SDK servers
// without legacy support: initialize gets a 400.
func statelessHTTPHandler(f *httpFixture, w http.ResponseWriter, r *http.Request, msg map[string]any) {
	if r.Method != http.MethodPost {
		f.record(recordedRequest{method: r.Method, headers: r.Header.Clone()})
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if msg == nil {
		msg = readMessage(r)
	}
	f.record(recordedRequest{method: "POST", headers: r.Header.Clone(), message: msg})
	reply := func(status int, key string, value any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "ignored") // the client must not send it back
		w.WriteHeader(status)
		writeJSON(w, object{"jsonrpc": "2.0", "id": msg["id"], key: value})
	}
	switch msg["method"] {
	case "initialize":
		reply(400, "error", object{"code": -32022, "message": "Unsupported protocol version"})
	case "server/discover":
		reply(200, "result", object{"supportedVersions": []string{"2026-07-28"}, "capabilities": object{"tools": object{}}})
	case "tools/list":
		reply(200, "result", object{"tools": []any{headerTool("deploy", "region", "string", "Region")}})
	case "resources/read":
		reply(404, "error", object{"code": -32602, "message": "Unknown resource"})
	default:
		w.Header().Set("Content-Type", "text/event-stream")
		data, _ := json.Marshal(object{"jsonrpc": "2.0", "id": msg["id"], "result": toolText("done")})
		fmt.Fprintf(w, "id: 1\ndata: %s\n\n", data)
	}
}

func (f *httpFixture) methods() string {
	var out []string
	for _, r := range f.all() {
		if m, ok := r.message["method"].(string); ok {
			out = append(out, m)
		} else {
			out = append(out, r.method)
		}
	}
	return strings.Join(out, ",")
}

func (f *httpFixture) request(method string) *recordedRequest {
	for _, r := range f.all() {
		if r.message["method"] == method {
			return &r
		}
	}
	return nil
}

func TestHTTPStatelessRequestsHaveNoSession(t *testing.T) {
	f := startHTTPServer(t, func(f *httpFixture, w http.ResponseWriter, r *http.Request) { statelessHTTPHandler(f, w, r, nil) })
	c, transport, err := newHTTPClient(t, StreamableHTTPTransportOptions{URL: f.url})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := c.ListTools(ctx, nil); err != nil {
		t.Fatal(err)
	}
	res, err := c.CallTool(ctx, "deploy", object{"region": "Zürich"}, nil)
	if err != nil || res.Content[0].Text != "done" {
		t.Fatalf("%+v %v", res, err)
	}
	_, err = c.ReadResource(ctx, "file:///missing", nil)
	var rpcErr *Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32602 || rpcErr.Message != "Unknown resource" {
		t.Fatalf("%#v", err)
	}
	_ = c.Close()
	if transport.SessionID() != "" {
		t.Fatal(transport.SessionID())
	}
	// No GET stream, no session to delete, no handshake notification.
	if got := f.methods(); got != "initialize,server/discover,tools/list,tools/call,resources/read" {
		t.Fatal(got)
	}
	for i, r := range f.all() {
		h := r.headers
		if i == 0 {
			if h.Get("Mcp-Method") != "" {
				t.Fatalf("initialize headers %v", h)
			}
			continue
		}
		if h.Get("Mcp-Protocol-Version") != "2026-07-28" || h.Get("Mcp-Method") != r.message["method"] || h.Get("Mcp-Session-Id") != "" {
			t.Fatalf("%v headers %v", r.message["method"], h)
		}
	}
	if h := f.request("tools/call").headers; h.Get("Mcp-Name") != "deploy" || h.Get("Mcp-Param-Region") != "=?base64?WsO8cmljaA==?=" {
		t.Fatalf("call headers %v", h)
	}
	if got := f.request("resources/read").headers.Get("Mcp-Name"); got != "file:///missing" {
		t.Fatal(got)
	}
}

func TestHTTPStatelessInitializeSessionIsDropped(t *testing.T) {
	f := startHTTPServer(t, func(f *httpFixture, w http.ResponseWriter, r *http.Request) {
		msg := readMessage(r)
		if msg["method"] != "initialize" {
			statelessHTTPHandler(f, w, r, msg)
			return
		}
		f.record(recordedRequest{method: "POST", headers: r.Header.Clone(), message: msg})
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "session-1")
		writeJSON(w, object{"jsonrpc": "2.0", "id": msg["id"], "result": object{
			"protocolVersion": "2026-07-28", "capabilities": object{}, "serverInfo": object{"name": "s", "version": "1"}}})
	})
	c, _, err := newHTTPClient(t, StreamableHTTPTransportOptions{URL: f.url})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListTools(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	if got := f.methods(); got != "initialize,server/discover,tools/list" {
		t.Fatal(got)
	}
	for _, r := range f.all() {
		if r.headers.Get("Mcp-Session-Id") != "" {
			t.Fatalf("session sent with %v", r.message["method"])
		}
	}
}

func TestHTTPStatelessSignInIsReported(t *testing.T) {
	f := startHTTPServer(t, func(_ *httpFixture, w http.ResponseWriter, r *http.Request) {
		msg := readMessage(r)
		if msg["method"] == "initialize" {
			w.WriteHeader(400)
			writeJSON(w, object{"jsonrpc": "2.0", "id": msg["id"], "error": object{"code": -32020, "message": "Missing MCP-Protocol-Version header"}})
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="https://example.com/meta"`)
		w.WriteHeader(401)
	})
	_, _, err := newHTTPClient(t, StreamableHTTPTransportOptions{URL: f.url})
	var auth *AuthRequiredError
	if !errors.As(err, &auth) || auth.Status != 401 {
		t.Fatalf("%#v", err)
	}
}

func TestHTTPStatelessErrorWithoutAJSONRPCBody(t *testing.T) {
	f := startHTTPServer(t, func(f *httpFixture, w http.ResponseWriter, r *http.Request) {
		msg := readMessage(r)
		if msg["method"] == "tools/call" {
			w.WriteHeader(403)
			fmt.Fprint(w, "blocked by a proxy")
			return
		}
		statelessHTTPHandler(f, w, r, msg)
	})
	c, _, err := newHTTPClient(t, StreamableHTTPTransportOptions{URL: f.url})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.CallTool(context.Background(), "deploy", nil, nil)
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.Status != 403 || httpErr.Msg != "MCP HTTP request failed with status 403: blocked by a proxy" {
		t.Fatalf("%#v", err)
	}
}

func TestHTTPSubscriptionLivesOnItsResponseStream(t *testing.T) {
	streamClosed := make(chan struct{})
	f := startHTTPServer(t, func(f *httpFixture, w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			statelessHTTPHandler(f, w, r, nil)
			return
		}
		msg := readMessage(r)
		if msg["method"] != "subscriptions/listen" {
			statelessHTTPHandler(f, w, r, msg)
			return
		}
		f.record(recordedRequest{method: "POST", headers: r.Header.Clone(), message: msg})
		w.Header().Set("Content-Type", "text/event-stream")
		meta := object{"io.modelcontextprotocol/subscriptionId": msg["id"]}
		ack, _ := json.Marshal(object{"jsonrpc": "2.0", "method": "notifications/subscriptions/acknowledged",
			"params": object{"_meta": meta, "notifications": object{"toolsListChanged": true}}})
		changed, _ := json.Marshal(object{"jsonrpc": "2.0", "method": "notifications/tools/list_changed", "params": object{"_meta": meta}})
		fmt.Fprintf(w, "data: %s\n\ndata: %s\n\n", ack, changed)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(streamClosed)
	})
	c, _, err := newHTTPClient(t, StreamableHTTPTransportOptions{URL: f.url})
	if err != nil {
		t.Fatal(err)
	}
	changes := make(chan struct{}, 4)
	c.OnNotification("notifications/tools/list_changed", func(json.RawMessage) { changes <- struct{}{} })
	sub, err := c.Listen(context.Background(), SubscriptionFilter{ToolsListChanged: true})
	if err != nil {
		t.Fatal(err)
	}
	receive := func(what string, ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("no " + what)
		}
	}
	receive("notification", changes)
	sub.Close()
	if err := ended(t, sub); err != nil {
		t.Fatal(err)
	}
	receive("end of the stream", streamClosed)
	_ = c.Close()
	if got := f.request("subscriptions/listen").headers.Get("Mcp-Method"); got != "subscriptions/listen" {
		t.Fatal(got)
	}
	if f.request("notifications/cancelled") != nil {
		t.Fatal("sent notifications/cancelled")
	}
}

func TestHTTPStatelessCancelClosesTheStreamAndNothingResumes(t *testing.T) {
	closed := make(chan string, 2)
	started := make(chan struct{}, 2)
	f := startHTTPServer(t, func(f *httpFixture, w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			statelessHTTPHandler(f, w, r, nil)
			return
		}
		msg := readMessage(r)
		if msg["method"] != "tools/call" {
			statelessHTTPHandler(f, w, r, msg)
			return
		}
		f.record(recordedRequest{method: "POST", headers: r.Header.Clone(), message: msg})
		name := msg["params"].(object)["name"].(string)
		switch name {
		case "dropped":
			// An event id would let a legacy client resume; this stream ends
			// without an answer.
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "id: 1\nretry: 5\ndata:\n\n")
			return
		case "wait":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, ": waiting\n\n")
			w.(http.Flusher).Flush()
		} // "unanswered": cancelled before the response starts
		started <- struct{}{}
		<-r.Context().Done()
		closed <- name
	})
	c, _, err := newHTTPClient(t, StreamableHTTPTransportOptions{URL: f.url})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"wait", "unanswered"} {
		ctx, cancel := context.WithCancel(context.Background())
		go func() { <-started; cancel() }()
		_, err = c.CallTool(ctx, name, object{}, nil)
		wantError(t, err, "MCP request aborted")
		select {
		case got := <-closed:
			if got != name {
				t.Fatal(got)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the stream stays open", name)
		}
	}
	_, err = c.CallTool(context.Background(), "dropped", nil, nil)
	wantError(t, err, "MCP response stream failed: stream ended without a response")
	_ = c.Close()
	if got := f.methods(); strings.Contains(got, "GET") || strings.Contains(got, "notifications/cancelled") {
		t.Fatal(got)
	}
}
