package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// DefaultRequestTimeout bounds a request that sets no timeout of its own.
const DefaultRequestTimeout = 30 * time.Second

const maxListPages = 1_000

const (
	// discoverAfterInitializeTimeout bounds server/discover after a rejected
	// initialize. The server already answered once, so a stateless server
	// answers quickly; a legacy server that ignores the request must not hold
	// up the error.
	discoverAfterInitializeTimeout = 10 * time.Second
	// maxInputRounds is the rounds of input a server may ask for before one
	// request completes. Servers may ask again until they have what they need;
	// this bounds a server that never does.
	maxInputRounds = 16
)

// mayAskForInput: the methods whose results may ask for input in MCP
// 2026-07-28 (multi round-trip requests).
func mayAskForInput(method string) bool {
	return method == "tools/call" || method == "resources/read" || method == "prompts/get"
}

// ClientState is the connection's lifecycle state.
type ClientState string

// Client states.
const (
	StateIdle       ClientState = "idle"
	StateConnecting ClientState = "connecting"
	StateConnected  ClientState = "connected"
	StateClosed     ClientState = "closed"
)

// RequestHandler answers a request the server sends to the client. ctx is
// cancelled when the server cancels the request or the connection closes. A
// returned *Error goes back as is; any other error as an internal error.
type RequestHandler func(ctx context.Context, params json.RawMessage) (any, error)

// ClientOptions configure a Client (pi McpClientOptions).
type ClientOptions struct {
	Implementation
	Capabilities ClientCapabilities
	// ProtocolVersion is the version the initialize handshake asks for; empty
	// means LatestProtocolVersion.
	ProtocolVersion string
	// Protocol is how the protocol is picked; empty means ProtocolAuto.
	Protocol ProtocolMode
	// LogLevel: servers on the stateless revision send log messages
	// (notifications/message) only for requests that name a level, so every
	// such request names this one. Empty, they send none.
	LogLevel LoggingLevel
	// RequestTimeout bounds each request. Zero means DefaultRequestTimeout; a
	// negative value means no timeout.
	RequestTimeout time.Duration
	// ConnectTimeout bounds the request that opens the connection (initialize
	// or server/discover). Zero means RequestTimeout; a negative value means no
	// timeout.
	ConnectTimeout time.Duration
	// Roots answers roots/list. Nil offers no roots.
	Roots func(ctx context.Context) ([]Root, error)
}

// ExtensionResultHandler answers a result whose resultType an MCP extension
// defines (upload_required, say) and returns the requestState to send the
// request again with. result is the whole result as the server sent it,
// unchecked. An error fails the request without sending it again.
type ExtensionResultHandler func(ctx context.Context, result json.RawMessage) (requestState string, err error)

// RequestOptions are per-request settings (pi McpRequestOptions; the signal is
// the context passed with the request).
type RequestOptions struct {
	// Timeout overrides ClientOptions.RequestTimeout (zero keeps it, negative
	// means none). Progress notifications restart it.
	Timeout time.Duration
	// OnProgress asks the server for progress notifications and receives them.
	OnProgress func(ProgressNotification)
	// OnExtensionResult answers results of extension result types on the
	// stateless revision; without it they fail the request.
	OnExtensionResult ExtensionResultHandler
}

// InitializeRejectedError: Connect failed after the server rejected
// initialize, and server/discover on the same connection failed too. Some
// stdio servers that only speak the stateless revision exit after rejecting
// initialize, or refuse it on a process that saw initialize; a new process
// connected with ProtocolStateless may still work.
type InitializeRejectedError struct {
	Msg string
	// Rejection is the server's answer to initialize; Unwrap returns it.
	Rejection error
	// DiscoverError is why server/discover failed.
	DiscoverError error
}

func (e *InitializeRejectedError) Error() string { return e.Msg }

// Unwrap returns the server's answer to initialize.
func (e *InitializeRejectedError) Unwrap() error { return e.Rejection }

// errStatelessInitialize: initialize was answered with the stateless revision,
// which has no handshake.
var errStatelessInitialize = errors.New("MCP server answered initialize with the stateless protocol revision")

// Subscription is an open subscriptions/listen stream of a server on the
// stateless revision (pi McpSubscription).
type Subscription struct {
	// Notifications are the notification types the server agreed to send.
	Notifications SubscriptionFilter

	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

// Done is closed when the subscription ends.
func (s *Subscription) Done() <-chan struct{} { return s.done }

// Err is nil while the subscription is open, and after the server ended it, it
// was closed, or its context was cancelled; otherwise it says how the
// connection or the stream failed.
func (s *Subscription) Err() error {
	select {
	case <-s.done:
		return s.err
	default:
		return nil
	}
}

// Close ends the subscription.
func (s *Subscription) Close() { s.cancel() }

// listenRequest is an open subscriptions/listen request.
type listenRequest struct {
	acknowledged  chan SubscriptionFilter
	endedByServer bool // guarded by Client.mu
}

type result struct {
	value json.RawMessage
	err   error
}

type handlerEntry struct {
	id      int
	handler RequestHandler
}

type pendingRequest struct {
	ch          chan result
	timeout     time.Duration
	timer       *time.Timer
	cancelSend  context.CancelFunc
	cancellable bool
	onProgress  func(ProgressNotification)
	progressKey string
	id          json.RawMessage
}

// Client is an MCP client over one transport (pi McpClient).
type Client struct {
	opts ClientOptions

	mu              sync.Mutex
	state           ClientState
	transport       Transport
	nextRequestID   int64
	serverInfo      *Implementation
	serverCaps      *ServerCapabilities
	instructions    string
	protocolVersion string
	// stateless: the connection speaks the stateless revision, and every
	// request carries statelessMeta.
	stateless bool
	// toolHeaders are the Mcp-Param-* bindings of the tools last listed, for
	// servers on the stateless revision.
	toolHeaders map[string][]toolHeaderBinding
	// subscriptions are the open subscriptions/listen requests by request key.
	subscriptions  map[string]*listenRequest
	pending        map[string]*pendingRequest
	progress       map[string]string // progress token key -> request key
	incoming       map[string]context.CancelFunc
	handlers       map[string]handlerEntry
	notification   map[string]map[int]func(json.RawMessage)
	onError        map[int]func(error)
	onClose        map[int]func()
	nextListenerID int
	disposers      []func()
}

// NewClient returns an idle client.
func NewClient(opts ClientOptions) *Client {
	c := &Client{
		opts:          opts,
		state:         StateIdle,
		nextRequestID: 1,
		subscriptions: map[string]*listenRequest{},
		pending:       map[string]*pendingRequest{},
		progress:      map[string]string{},
		incoming:      map[string]context.CancelFunc{},
		handlers:      map[string]handlerEntry{},
		notification:  map[string]map[int]func(json.RawMessage){},
		onError:       map[int]func(error){},
		onClose:       map[int]func(){},
	}
	c.handlers["ping"] = handlerEntry{id: -1, handler: func(context.Context, json.RawMessage) (any, error) { return map[string]any{}, nil }}
	if opts.Roots != nil {
		roots := opts.Roots
		c.handlers["roots/list"] = handlerEntry{id: -2, handler: func(ctx context.Context, _ json.RawMessage) (any, error) {
			list, err := roots(ctx)
			if err != nil {
				return nil, err
			}
			if list == nil {
				list = []Root{}
			}
			return map[string]any{"roots": list}, nil
		}}
	}
	return c
}

// State is the connection state.
func (c *Client) State() ClientState { c.mu.Lock(); defer c.mu.Unlock(); return c.state }

// ServerInfo is the server's implementation, once connected.
func (c *Client) ServerInfo() *Implementation { c.mu.Lock(); defer c.mu.Unlock(); return c.serverInfo }

// ServerCapabilities are the server's capabilities, once connected.
func (c *Client) ServerCapabilities() *ServerCapabilities {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.serverCaps
}

// Instructions are the server's instructions, once connected.
func (c *Client) Instructions() string { c.mu.Lock(); defer c.mu.Unlock(); return c.instructions }

// ProtocolVersion is the negotiated protocol version, once connected.
func (c *Client) ProtocolVersion() string { c.mu.Lock(); defer c.mu.Unlock(); return c.protocolVersion }

// Connect starts the transport and opens the connection as
// ClientOptions.Protocol says. It returns what the server reported about
// itself; for servers on the stateless revision, a result in the shape of
// initialize built from server/discover. On failure the client is closed.
func (c *Client) Connect(ctx context.Context, transport Transport) (*InitializeResult, error) {
	c.mu.Lock()
	if c.state != StateIdle {
		state := c.state
		c.mu.Unlock()
		return nil, fmt.Errorf("Cannot connect MCP client in %s state", state)
	}
	c.state = StateConnecting
	c.transport = transport
	c.disposers = []func(){
		transport.OnMessage(c.handleMessage),
		// Transport errors are reported only. Pending requests fail when the
		// transport closes.
		transport.OnError(c.emitError),
		transport.OnClose(func() { c.markClosed(&ConnectionClosedError{}) }),
	}
	c.mu.Unlock()

	res, err := c.open(ctx, transport)
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	// The server may have gone right after its answer: a closed client stays
	// closed.
	c.mu.Lock()
	connected := c.state == StateConnecting
	if connected {
		c.state = StateConnected
	}
	c.mu.Unlock()
	if !connected {
		_ = c.Close()
		return nil, &ConnectionClosedError{}
	}
	return res, nil
}

func (c *Client) open(ctx context.Context, transport Transport) (*InitializeResult, error) {
	if err := transport.Start(ctx); err != nil {
		return nil, err
	}
	if c.opts.Protocol == ProtocolStateless {
		return c.discover(ctx, transport, c.connectTimeout())
	}
	return c.initializeOrDiscover(ctx, transport)
}

// requestTimeout and connectTimeout resolve the options; a negative value is
// no timeout.
func (c *Client) requestTimeout() time.Duration {
	if c.opts.RequestTimeout != 0 {
		return c.opts.RequestTimeout
	}
	return DefaultRequestTimeout
}

func (c *Client) connectTimeout() time.Duration {
	if c.opts.ConnectTimeout != 0 {
		return c.opts.ConnectTimeout
	}
	return c.requestTimeout()
}

// initializeRejection is what a failed initialize tells about the server.
// Servers that only speak the stateless revision reject it with a JSON-RPC
// error, over HTTP with a 400. stateless: the error has a code only that
// revision uses. rejected is false for failures that are no answer (timeouts,
// closed connections, authorization).
func initializeRejection(err error) (rejected, stateless bool) {
	if errors.Is(err, errStatelessInitialize) {
		return true, true
	}
	var rpcErr *Error
	if errors.As(err, &rpcErr) {
		return true, slices.Contains(statelessErrorCodes, rpcErr.Code)
	}
	var httpErr *HTTPError
	if errors.As(err, &httpErr) && httpErr.Status == http.StatusBadRequest {
		inBody := jsonRPCErrorIn(httpErr.Body)
		return true, inBody != nil && slices.Contains(statelessErrorCodes, inBody.Code)
	}
	return false, false
}

// isConnectionLost: the connection closed under a request, or the stdio server
// was gone when written to.
func isConnectionLost(err error) bool {
	var closed *ConnectionClosedError
	return errors.As(err, &closed) || errors.Is(err, os.ErrClosed) || isBrokenPipe(err)
}

// initializeOrDiscover sends initialize first, so servers of every earlier
// revision see what they always saw. Only a server that rejects it is asked
// with server/discover. When that fails too, the error is an
// *InitializeRejectedError with the rejection's message, or with the message
// of server/discover when the rejection proved a stateless server that is
// still there. Such a server failing server/discover without answering it
// (sign-in required, say) fails with that error.
func (c *Client) initializeOrDiscover(ctx context.Context, transport Transport) (*InitializeResult, error) {
	res, err := c.initialize(ctx, transport)
	if err == nil {
		return res, nil
	}
	rejected, stateless := initializeRejection(err)
	if !rejected {
		return nil, err
	}
	timeout := c.connectTimeout()
	if !stateless && (timeout < 0 || timeout > discoverAfterInitializeTimeout) {
		timeout = discoverAfterInitializeTimeout
	}
	res, discoverErr := c.discover(ctx, transport, timeout)
	if discoverErr == nil {
		return res, nil
	}
	var answer *Error
	answered := errors.As(discoverErr, &answer)
	if stateless && !answered && !isConnectionLost(discoverErr) {
		return nil, discoverErr
	}
	message := err.Error()
	if stateless && answered {
		message = discoverErr.Error()
	}
	return nil, &InitializeRejectedError{Msg: message, Rejection: err, DiscoverError: discoverErr}
}

// clientCapabilities are the declared capabilities, with roots when the client
// answers roots/list.
func (c *Client) clientCapabilities() ClientCapabilities {
	caps := c.opts.Capabilities
	if c.opts.Roots != nil && caps.Roots == nil {
		caps.Roots = &RootsCapability{}
	}
	return caps
}

func (c *Client) initialize(ctx context.Context, transport Transport) (*InitializeResult, error) {
	version := c.opts.ProtocolVersion
	if version == "" {
		version = LatestProtocolVersion
	}
	params := map[string]any{
		"protocolVersion": version,
		"capabilities":    c.clientCapabilities(),
		"clientInfo":      c.opts.Implementation,
	}
	raw, err := c.requestInternal(ctx, "initialize", params, &RequestOptions{Timeout: c.connectTimeout()}, requestSend{allowConnecting: true})
	if err != nil {
		return nil, err
	}
	res, err := validateInitializeResult(raw)
	if err != nil {
		return nil, err
	}
	if res.ProtocolVersion == StatelessProtocolVersion {
		return nil, errStatelessInitialize
	}
	if !slices.Contains(SupportedProtocolVersions, res.ProtocolVersion) {
		return nil, fmt.Errorf("MCP server selected unsupported protocol version %s", res.ProtocolVersion)
	}
	c.mu.Lock()
	c.protocolVersion = res.ProtocolVersion
	c.serverInfo = &res.ServerInfo
	c.serverCaps = &res.Capabilities
	c.instructions = res.Instructions
	c.mu.Unlock()
	if setter, ok := transport.(ProtocolVersionSetter); ok {
		setter.SetProtocolVersion(res.ProtocolVersion)
	}
	if err := c.notifyInternal(ctx, "notifications/initialized", nil, true); err != nil {
		return nil, err
	}
	return res, nil
}

// discover speaks the stateless revision: no handshake, server/discover tells
// what the server offers.
func (c *Client) discover(ctx context.Context, transport Transport, timeout time.Duration) (*InitializeResult, error) {
	c.mu.Lock()
	c.stateless = true
	c.mu.Unlock()
	if setter, ok := transport.(ProtocolVersionSetter); ok {
		setter.SetProtocolVersion(StatelessProtocolVersion)
	}
	raw, err := c.requestInternal(ctx, "server/discover", nil, &RequestOptions{Timeout: timeout}, requestSend{allowConnecting: true})
	if err != nil {
		return nil, err
	}
	res, err := validateDiscoverResult(raw)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(res.SupportedVersions, StatelessProtocolVersion) {
		return nil, fmt.Errorf("MCP server supports none of this client's protocol versions: %s", strings.Join(res.SupportedVersions, ","))
	}
	c.mu.Lock()
	c.protocolVersion = StatelessProtocolVersion
	c.serverInfo = res.serverInfo
	c.serverCaps = &res.Capabilities
	c.instructions = res.Instructions
	c.mu.Unlock()
	result := &InitializeResult{ProtocolVersion: StatelessProtocolVersion, Capabilities: res.Capabilities, Instructions: res.Instructions}
	if res.serverInfo != nil {
		result.ServerInfo = *res.serverInfo
	}
	return result, nil
}

func (c *Client) isStateless() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.stateless }

// Request sends a request and waits for its result. ctx cancels it: the
// server is told with notifications/cancelled, as is a request that times out
// (initialize excepted, which the spec forbids cancelling).
//
// On the stateless revision, a result that asks for input is answered with the
// handlers of the input requests' methods, and one of an extension result type
// with OnExtensionResult; the request is sent again with the answers until it
// completes. Every attempt is a new JSON-RPC request with its own timeout.
func (c *Client) Request(ctx context.Context, method string, params any, opts *RequestOptions) (json.RawMessage, error) {
	return c.requestConnected(ctx, method, params, opts, nil)
}

func (c *Client) requestConnected(ctx context.Context, method string, params any, opts *RequestOptions, headers map[string]string) (json.RawMessage, error) {
	if !c.isStateless() {
		return c.requestInternal(ctx, method, params, opts, requestSend{})
	}
	base, err := paramFields(params)
	if err != nil {
		return nil, err
	}
	var input rawMessage
	for round := 1; ; round++ {
		attempt := maps.Clone(base)
		maps.Copy(attempt, input)
		raw, err := c.requestInternal(ctx, method, attempt, opts, requestSend{headers: headers})
		if err != nil {
			return nil, err
		}
		res, err := readStatelessResult(method, raw)
		if err != nil {
			return nil, err
		}
		if res.kind == resultComplete {
			return raw, nil
		}
		if round >= maxInputRounds {
			return nil, fmt.Errorf("MCP %s still asks for input after %d rounds", method, maxInputRounds)
		}
		if input, err = c.answerResult(ctx, method, raw, res, opts); err != nil {
			return nil, err
		}
	}
}

// answerResult is the params that answer a result asking for more, which the
// request is sent again with.
func (c *Client) answerResult(ctx context.Context, method string, raw json.RawMessage, res statelessResult, opts *RequestOptions) (rawMessage, error) {
	if res.kind == resultExtension {
		if opts == nil || opts.OnExtensionResult == nil {
			return nil, unsupportedResultType(method, res.resultType)
		}
		state, err := opts.OnExtensionResult(ctx, raw)
		if err != nil {
			return nil, err
		}
		data, err := marshalNoEscape(state)
		return rawMessage{"requestState": data}, err
	}
	if !mayAskForInput(method) {
		return nil, fmt.Errorf("MCP %s result asks for input, which it may not", method)
	}
	responses := map[string]any{}
	for _, request := range res.inputRequests {
		c.mu.Lock()
		entry, ok := c.handlers[request.method]
		c.mu.Unlock()
		if !ok {
			return nil, fmt.Errorf("MCP server asked for input this client does not provide: %s", request.method)
		}
		value, err := entry.handler(ctx, request.params)
		if err != nil {
			return nil, err
		}
		if value == nil {
			value = map[string]any{}
		}
		responses[request.key] = value
	}
	data, err := marshalNoEscape(responses)
	if err != nil {
		return nil, err
	}
	input := rawMessage{"inputResponses": data}
	if len(res.requestState) > 0 {
		input["requestState"] = res.requestState
	}
	return input, nil
}

// Notify sends a notification.
func (c *Client) Notify(ctx context.Context, method string, params any) error {
	return c.notifyInternal(ctx, method, params, false)
}

// SetRequestHandler answers requests of method from the server: requests a
// legacy server sends, and the input requests of the same method that results
// of the stateless revision ask for (roots/list, say). The returned function
// removes the handler if it is still the current one.
func (c *Client) SetRequestHandler(method string, handler RequestHandler) func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := c.nextListenerID
	c.nextListenerID++
	c.handlers[method] = handlerEntry{id: id, handler: handler}
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if current, ok := c.handlers[method]; ok && current.id == id {
			delete(c.handlers, method)
		}
	}
}

// OnNotification registers a listener for notifications of method.
func (c *Client) OnNotification(method string, listener func(params json.RawMessage)) func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.notification[method] == nil {
		c.notification[method] = map[int]func(json.RawMessage){}
	}
	id := c.nextListenerID
	c.nextListenerID++
	c.notification[method][id] = listener
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.notification[method], id)
		if len(c.notification[method]) == 0 {
			delete(c.notification, method)
		}
	}
}

// OnError registers a listener for transport and protocol errors.
func (c *Client) OnError(listener func(error)) func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := c.nextListenerID
	c.nextListenerID++
	c.onError[id] = listener
	return func() { c.mu.Lock(); delete(c.onError, id); c.mu.Unlock() }
}

// OnClose registers a listener called once when the connection closes,
// whether the transport dropped or Close was called.
func (c *Client) OnClose(listener func()) func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := c.nextListenerID
	c.nextListenerID++
	c.onClose[id] = listener
	return func() { c.mu.Lock(); delete(c.onClose, id); c.mu.Unlock() }
}

// Ping checks that the server answers: ping, or server/discover on the
// stateless revision, which has no ping.
func (c *Client) Ping(ctx context.Context, opts *RequestOptions) error {
	method := "ping"
	if c.isStateless() {
		method = "server/discover"
	}
	_, err := c.Request(ctx, method, nil, opts)
	return err
}

// ListTools returns every tool, following nextCursor through all pages. On
// the stateless revision over HTTP, tools whose x-mcp-header annotations are
// invalid are left out and reported to OnError listeners.
func (c *Client) ListTools(ctx context.Context, opts *RequestOptions) ([]Tool, error) {
	items, err := c.listAll(ctx, "tools/list", "tools", isTool, opts)
	if err != nil {
		return nil, err
	}
	tools := make([]Tool, 0, len(items))
	for _, item := range items {
		var tool Tool
		if err := json.Unmarshal(item, &tool); err != nil {
			return nil, invalid("Invalid entry in MCP tools/list result")
		}
		tools = append(tools, tool)
	}
	c.mu.Lock()
	_, sendsHeaders := c.transport.(HeaderSender)
	mirror := c.stateless && sendsHeaders
	c.mu.Unlock()
	if !mirror {
		return tools, nil
	}
	kept := make([]Tool, 0, len(tools))
	headers := map[string][]toolHeaderBinding{}
	for _, tool := range tools {
		bindings, problem := toolHeaderBindings(tool.InputSchema)
		if problem != "" {
			c.emitError(fmt.Errorf("Excluded MCP tool \"%s\": %s", tool.Name, problem))
			continue
		}
		if len(bindings) > 0 {
			headers[tool.Name] = bindings
		}
		kept = append(kept, tool)
	}
	c.mu.Lock()
	c.toolHeaders = headers
	c.mu.Unlock()
	return kept, nil
}

// ListResources returns every resource, following nextCursor through all
// pages.
func (c *Client) ListResources(ctx context.Context, opts *RequestOptions) ([]Resource, error) {
	items, err := c.listAll(ctx, "resources/list", "resources", isResource, opts)
	if err != nil {
		return nil, err
	}
	return toResources(items)
}

// ListResourcesPage returns one page of resources, starting at cursor.
func (c *Client) ListResourcesPage(ctx context.Context, cursor string, opts *RequestOptions) (*ListResourcesResult, error) {
	items, next, err := c.listPage(ctx, "resources/list", "resources", isResource, cursor, opts)
	if err != nil {
		return nil, err
	}
	resources, err := toResources(items)
	if err != nil {
		return nil, err
	}
	return &ListResourcesResult{Resources: resources, NextCursor: next}, nil
}

// ListResourceTemplates returns every resource template, following nextCursor
// through all pages.
func (c *Client) ListResourceTemplates(ctx context.Context, opts *RequestOptions) ([]ResourceTemplate, error) {
	items, err := c.listAll(ctx, "resources/templates/list", "resourceTemplates", isResourceTemplate, opts)
	if err != nil {
		return nil, err
	}
	return toResourceTemplates(items)
}

// ListResourceTemplatesPage returns one page of resource templates.
func (c *Client) ListResourceTemplatesPage(ctx context.Context, cursor string, opts *RequestOptions) (*ListResourceTemplatesResult, error) {
	items, next, err := c.listPage(ctx, "resources/templates/list", "resourceTemplates", isResourceTemplate, cursor, opts)
	if err != nil {
		return nil, err
	}
	templates, err := toResourceTemplates(items)
	if err != nil {
		return nil, err
	}
	return &ListResourceTemplatesResult{ResourceTemplates: templates, NextCursor: next}, nil
}

// ReadResource reads one resource.
func (c *Client) ReadResource(ctx context.Context, uri string, opts *RequestOptions) (*ReadResourceResult, error) {
	raw, err := c.Request(ctx, "resources/read", map[string]any{"uri": uri}, opts)
	if err != nil {
		return nil, err
	}
	return validateReadResourceResult(raw)
}

// CallTool calls a tool. args nil sends no arguments. On the stateless
// revision, arguments the tool marks with x-mcp-header go into Mcp-Param-*
// headers too; when the server reports that they do not match, the tools are
// listed again for their current annotations and the call is sent once more.
func (c *Client) CallTool(ctx context.Context, name string, args map[string]any, opts *RequestOptions) (*CallToolResult, error) {
	params := map[string]any{"name": name}
	var arguments json.RawMessage
	if args != nil {
		data, err := marshalNoEscape(args)
		if err != nil {
			return nil, err
		}
		arguments = data
		params["arguments"] = arguments
	}
	call := func() (*CallToolResult, error) {
		c.mu.Lock()
		bindings, ok := c.toolHeaders[name]
		c.mu.Unlock()
		var headers map[string]string
		if ok {
			headers = toolParamHeaders(bindings, arguments)
		}
		raw, err := c.requestConnected(ctx, "tools/call", params, opts, headers)
		if err != nil {
			return nil, err
		}
		return validateCallToolResult(raw)
	}
	res, err := call()
	var rpcErr *Error
	if err == nil || !c.isStateless() || !errors.As(err, &rpcErr) || rpcErr.Code != CodeHeaderMismatch {
		return res, err
	}
	if _, err := c.ListTools(ctx, nil); err != nil {
		return nil, err
	}
	return call()
}

// Listen opens a subscriptions/listen stream of a server on the stateless
// revision, which delivers the notifications filter names to OnNotification
// listeners. It returns once the server acknowledged the stream; cancelling
// ctx ends it, also afterwards. Servers of earlier revisions send their
// notifications without one.
func (c *Client) Listen(ctx context.Context, filter SubscriptionFilter) (*Subscription, error) {
	if !c.isStateless() {
		return nil, errors.New("subscriptions/listen needs a server on the stateless revision")
	}
	ctx, cancel := context.WithCancel(ctx)
	sub := &Subscription{cancel: cancel, done: make(chan struct{})}
	listen := &listenRequest{acknowledged: make(chan SubscriptionFilter, 1)}
	go func() {
		defer cancel()
		// The server ends a subscription with a result or
		// notifications/cancelled; the client by aborting it.
		_, err := c.requestInternal(ctx, "subscriptions/listen", map[string]any{"notifications": filter},
			&RequestOptions{Timeout: -1}, requestSend{listen: listen})
		c.mu.Lock()
		ended := listen.endedByServer
		c.mu.Unlock()
		if !ended && ctx.Err() == nil {
			sub.err = err
		}
		close(sub.done)
	}()
	select {
	case sub.Notifications = <-listen.acknowledged:
		return sub, nil
	case <-sub.done:
	}
	select {
	case sub.Notifications = <-listen.acknowledged: // acknowledged and ended at once
		return sub, nil
	default:
	}
	if sub.err != nil {
		return nil, sub.err
	}
	return nil, errors.New("MCP subscription ended before the server acknowledged it")
}

// Close closes the connection; pending requests fail with
// *ConnectionClosedError.
func (c *Client) Close() error {
	c.mu.Lock()
	transport := c.transport
	c.transport = nil
	disposers := c.disposers
	c.disposers = nil
	c.mu.Unlock()
	for _, dispose := range disposers {
		dispose()
	}
	c.markClosed(&ConnectionClosedError{})
	if transport != nil {
		return transport.Close()
	}
	return nil
}

func (c *Client) listPage(ctx context.Context, method, key string, isItem func(rawMessage) bool, cursor string, opts *RequestOptions) ([]json.RawMessage, string, error) {
	var params any
	if cursor != "" {
		params = map[string]any{"cursor": cursor}
	}
	raw, err := c.Request(ctx, method, params, opts)
	if err != nil {
		return nil, "", err
	}
	return validateListPage(method, key, raw, isItem)
}

func (c *Client) listAll(ctx context.Context, method, key string, isItem func(rawMessage) bool, opts *RequestOptions) ([]json.RawMessage, error) {
	var items []json.RawMessage
	cursors := map[string]bool{}
	cursor := ""
	for page := 0; page < maxListPages; page++ {
		pageItems, next, err := c.listPage(ctx, method, key, isItem, cursor, opts)
		if err != nil {
			return nil, err
		}
		items = append(items, pageItems...)
		if next == "" {
			return items, nil
		}
		if cursors[next] {
			return nil, fmt.Errorf("MCP %s returned duplicate cursor: %s", method, next)
		}
		cursors[next] = true
		cursor = next
	}
	return nil, fmt.Errorf("MCP %s exceeded %d pages", method, maxListPages)
}

// requestSend is how requestInternal sends a request.
type requestSend struct {
	allowConnecting bool
	// headers are HTTP headers for transports that send them.
	headers map[string]string
	// listen is set for a subscriptions/listen request.
	listen *listenRequest
}

func (c *Client) requestInternal(ctx context.Context, method string, params any, opts *RequestOptions, send requestSend) (json.RawMessage, error) {
	if opts == nil {
		opts = &RequestOptions{}
	}
	c.mu.Lock()
	transport, err := c.requireTransportLocked(send.allowConnecting)
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if ctx.Err() != nil {
		c.mu.Unlock()
		return nil, &AbortError{}
	}
	id := NumberID(c.nextRequestID)
	c.nextRequestID++
	key := IDKey(id)
	meta := rawMessage{}
	if c.stateless {
		if meta, err = statelessMeta(c.opts.Implementation, c.clientCapabilities(), c.opts.LogLevel); err != nil {
			c.mu.Unlock()
			return nil, err
		}
	}
	if opts.OnProgress != nil {
		meta["progressToken"] = id
	}
	paramsRaw, err := buildParams(params, meta)
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	timeout := c.requestTimeout()
	if opts.Timeout != 0 {
		timeout = opts.Timeout
	}
	sendCtx, cancelSend := context.WithCancel(context.Background())
	entry := &pendingRequest{
		ch:          make(chan result, 1),
		timeout:     timeout,
		cancelSend:  cancelSend,
		cancellable: method != "initialize", // the spec forbids cancelling initialize
		onProgress:  opts.OnProgress,
		id:          id,
	}
	if opts.OnProgress != nil {
		entry.progressKey = key
		c.progress[key] = key
	}
	c.pending[key] = entry
	if send.listen != nil {
		c.subscriptions[key] = send.listen
	}
	c.armTimeoutLocked(key, entry)
	c.mu.Unlock()

	msg := Message{JSONRPC: "2.0", ID: id, Method: method, Params: paramsRaw}
	go func() {
		var err error
		if sender, ok := transport.(HeaderSender); ok && len(send.headers) > 0 {
			err = sender.SendWithHeaders(sendCtx, msg, send.headers)
		} else {
			err = transport.Send(sendCtx, msg)
		}
		if err != nil {
			c.cancelPending(key, err, false, "")
		}
	}()

	select {
	case r := <-entry.ch:
		return r.value, r.err
	case <-ctx.Done():
		reason := "Aborted"
		if cause := context.Cause(ctx); cause != nil {
			reason = cause.Error()
		}
		c.cancelPending(key, &AbortError{}, entry.cancellable, reason)
		r := <-entry.ch
		return r.value, r.err
	}
}

// buildParams marshals params and adds meta to its _meta, keeping the other
// keys _meta has.
func buildParams(params any, meta rawMessage) (json.RawMessage, error) {
	if len(meta) == 0 {
		if params == nil {
			return nil, nil
		}
		return marshalNoEscape(params)
	}
	fields, err := paramFields(params)
	if err != nil {
		return nil, err
	}
	merged := rawMessage{}
	if isObject(fields["_meta"]) {
		_ = json.Unmarshal(fields["_meta"], &merged)
	}
	maps.Copy(merged, meta)
	data, err := marshalNoEscape(merged)
	if err != nil {
		return nil, err
	}
	fields["_meta"] = data
	return marshalNoEscape(fields)
}

// paramFields are the fields of params in a new map; none for nil.
func paramFields(params any) (rawMessage, error) {
	fields := rawMessage{}
	if params == nil {
		return fields, nil
	}
	data, err := marshalNoEscape(params)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	if fields == nil { // a typed nil marshals to null
		fields = rawMessage{}
	}
	return fields, nil
}

func (c *Client) notifyInternal(ctx context.Context, method string, params any, allowConnecting bool) error {
	c.mu.Lock()
	transport, err := c.requireTransportLocked(allowConnecting)
	c.mu.Unlock()
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if params != nil {
		data, err := marshalNoEscape(params)
		if err != nil {
			return err
		}
		raw = data
	}
	return transport.Send(ctx, Message{JSONRPC: "2.0", Method: method, Params: raw})
}

func (c *Client) requireTransportLocked(allowConnecting bool) (Transport, error) {
	if c.transport != nil && (c.state == StateConnected || allowConnecting && c.state == StateConnecting) {
		return c.transport, nil
	}
	return nil, &ConnectionClosedError{Msg: "MCP client is " + string(c.state)}
}

func (c *Client) handleMessage(msg Message) {
	switch {
	case msg.IsResponse():
		c.handleResponse(msg)
	case msg.IsRequest():
		go c.handleRequest(msg)
	case msg.IsNotification():
		c.handleNotification(msg.Method, msg.Params)
	default:
		c.emitError(&Error{Code: CodeInvalidRequest, Message: "Received invalid JSON-RPC message"})
	}
}

func (c *Client) handleResponse(msg Message) {
	key := ownRequestKey(msg.ID)
	c.mu.Lock()
	entry, ok := c.pending[key]
	if !ok {
		c.mu.Unlock()
		c.emitError(fmt.Errorf("Received response for unknown MCP request %s", string(msg.ID)))
		return
	}
	c.removePendingLocked(key, entry)
	c.mu.Unlock()
	if msg.Error != nil {
		entry.ch <- result{err: &Error{Code: msg.Error.Code, Message: msg.Error.Message, Data: msg.Error.Data}}
		return
	}
	entry.ch <- result{value: msg.Result}
}

func (c *Client) handleRequest(msg Message) {
	c.mu.Lock()
	transport := c.transport
	entry, ok := c.handlers[msg.Method]
	handler := entry.handler
	c.mu.Unlock()
	if transport == nil {
		return
	}
	if !ok {
		err := transport.Send(context.Background(), Message{
			JSONRPC: "2.0", ID: msg.ID,
			Error: &ErrorObject{Code: CodeMethodNotFound, Message: "Method not found: " + msg.Method},
		})
		if err != nil {
			c.emitError(err)
		}
		return
	}
	key := IDKey(msg.ID)
	ctx, cancel := context.WithCancel(context.Background())
	c.mu.Lock()
	c.incoming[key] = cancel
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.incoming, key)
		c.mu.Unlock()
		cancel()
	}()

	value, err := handler(ctx, msg.Params)
	var response Message
	if err != nil {
		var mcpErr *Error
		if errors.As(err, &mcpErr) {
			response = Message{JSONRPC: "2.0", ID: msg.ID, Error: &ErrorObject{Code: mcpErr.Code, Message: mcpErr.Message, Data: mcpErr.Data}}
		} else {
			response = Message{JSONRPC: "2.0", ID: msg.ID, Error: &ErrorObject{Code: CodeInternalError, Message: err.Error()}}
		}
	} else {
		if value == nil {
			value = map[string]any{}
		}
		data, merr := marshalNoEscape(value)
		if merr != nil {
			response = Message{JSONRPC: "2.0", ID: msg.ID, Error: &ErrorObject{Code: CodeInternalError, Message: merr.Error()}}
		} else {
			response = Message{JSONRPC: "2.0", ID: msg.ID, Result: data}
		}
	}
	if err := transport.Send(context.Background(), response); err != nil {
		c.emitError(err)
	}
}

func (c *Client) handleNotification(method string, params json.RawMessage) {
	switch method {
	case "notifications/progress":
		c.handleProgress(params)
	case "notifications/cancelled":
		c.handleCancelled(params)
	case "notifications/subscriptions/acknowledged":
		c.handleAcknowledged(params)
	}
	c.mu.Lock()
	listeners := make([]func(json.RawMessage), 0, len(c.notification[method]))
	for _, l := range c.notification[method] {
		listeners = append(listeners, l)
	}
	c.mu.Unlock()
	for _, l := range listeners {
		l(params)
	}
}

func (c *Client) handleProgress(params json.RawMessage) {
	var fields rawMessage
	if json.Unmarshal(params, &fields) != nil || !validID(fields["progressToken"]) || jsonType(fields["progress"]) != "number" {
		return
	}
	var progress ProgressNotification
	if json.Unmarshal(params, &progress) != nil {
		return
	}
	c.mu.Lock()
	requestKey, ok := c.progress[ownRequestKey(fields["progressToken"])]
	entry := c.pending[requestKey]
	if !ok || entry == nil {
		c.mu.Unlock()
		return
	}
	c.armTimeoutLocked(requestKey, entry)
	onProgress := entry.onProgress
	c.mu.Unlock()
	if onProgress != nil {
		onProgress(progress)
	}
}

// handleCancelled: servers cancel requests they sent, and on the stateless
// revision end subscriptions this way.
func (c *Client) handleCancelled(params json.RawMessage) {
	var fields rawMessage
	if json.Unmarshal(params, &fields) != nil || !validID(fields["requestId"]) {
		return
	}
	c.mu.Lock()
	cancel := c.incoming[IDKey(fields["requestId"])]
	key := ownRequestKey(fields["requestId"])
	listen := c.subscriptions[key]
	if listen != nil {
		listen.endedByServer = true
	}
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if listen != nil {
		c.cancelPending(key, &ConnectionClosedError{Msg: "MCP subscription ended"}, false, "")
	}
}

func (c *Client) handleAcknowledged(params json.RawMessage) {
	id := subscriptionIDOf(params)
	if !validID(id) {
		return
	}
	c.mu.Lock()
	listen := c.subscriptions[ownRequestKey(id)]
	c.mu.Unlock()
	if listen == nil {
		return
	}
	select {
	case listen.acknowledged <- readSubscriptionFilter(params):
	default: // acknowledged before
	}
}

func (c *Client) armTimeoutLocked(key string, entry *pendingRequest) {
	if entry.timer != nil {
		entry.timer.Stop()
	}
	if entry.timeout <= 0 {
		return
	}
	timeout := entry.timeout
	entry.timer = time.AfterFunc(timeout, func() {
		c.cancelPending(key, &TimeoutError{TimeoutMs: timeout.Milliseconds()}, entry.cancellable, "Request timed out")
	})
}

func (c *Client) cancelPending(key string, err error, notifyServer bool, reason string) {
	c.mu.Lock()
	entry, ok := c.pending[key]
	if !ok {
		c.mu.Unlock()
		return
	}
	c.removePendingLocked(key, entry)
	transport := c.transport
	c.mu.Unlock()
	entry.ch <- result{err: err}
	if notifyServer && transport != nil {
		params := map[string]any{"requestId": entry.id}
		if reason != "" {
			params["reason"] = reason
		}
		data, _ := marshalNoEscape(params)
		go func() {
			if sendErr := transport.Send(context.Background(), Message{JSONRPC: "2.0", Method: "notifications/cancelled", Params: data}); sendErr != nil {
				c.emitError(sendErr)
			}
		}()
	}
}

func (c *Client) removePendingLocked(key string, entry *pendingRequest) {
	delete(c.pending, key)
	delete(c.subscriptions, key)
	if entry.timer != nil {
		entry.timer.Stop()
	}
	if entry.progressKey != "" {
		delete(c.progress, entry.progressKey)
	}
	entry.cancelSend()
}

// markClosed is idempotent: it fails in-flight requests, cancels server
// requests being served, and flips the state; close listeners run once.
func (c *Client) markClosed(err error) {
	c.mu.Lock()
	wasClosed := c.state == StateClosed
	c.state = StateClosed
	pending := make([]*pendingRequest, 0, len(c.pending))
	for key, entry := range c.pending {
		c.removePendingLocked(key, entry)
		pending = append(pending, entry)
	}
	incoming := make([]context.CancelFunc, 0, len(c.incoming))
	for _, cancel := range c.incoming {
		incoming = append(incoming, cancel)
	}
	c.incoming = map[string]context.CancelFunc{}
	var listeners []func()
	if !wasClosed {
		for _, l := range c.onClose {
			listeners = append(listeners, l)
		}
	}
	c.mu.Unlock()
	for _, entry := range pending {
		entry.ch <- result{err: err}
	}
	for _, cancel := range incoming {
		cancel()
	}
	for _, l := range listeners {
		l()
	}
}

func (c *Client) emitError(err error) {
	c.mu.Lock()
	listeners := make([]func(error), 0, len(c.onError))
	for _, l := range c.onError {
		listeners = append(listeners, l)
	}
	c.mu.Unlock()
	for _, l := range listeners {
		l(err)
	}
}

func invalid(message string) error { return &Error{Code: CodeInvalidRequest, Message: message} }

func validateInitializeResult(raw json.RawMessage) (*InitializeResult, error) {
	var fields rawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil ||
		jsonType(fields["protocolVersion"]) != "string" ||
		jsonType(fields["capabilities"]) != "object" ||
		jsonType(fields["serverInfo"]) != "object" {
		return nil, invalid("Invalid MCP initialize result")
	}
	var info rawMessage
	if json.Unmarshal(fields["serverInfo"], &info) != nil ||
		jsonType(info["name"]) != "string" || jsonType(info["version"]) != "string" {
		return nil, invalid("Invalid MCP initialize result")
	}
	if t := jsonType(fields["instructions"]); t != "undefined" && t != "string" {
		return nil, invalid("Invalid MCP initialize result")
	}
	var res InitializeResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, invalid("Invalid MCP initialize result")
	}
	return &res, nil
}

// validateListPage is one page of a paginated list: the items under key, each
// checked by isItem. Some servers end pagination with null or "" instead of
// omitting the cursor.
func validateListPage(method, key string, raw json.RawMessage, isItem func(rawMessage) bool) ([]json.RawMessage, string, error) {
	var fields rawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil || jsonType(fields[key]) != "array" {
		return nil, "", invalid("Invalid MCP " + method + " result")
	}
	var items []json.RawMessage
	if err := json.Unmarshal(fields[key], &items); err != nil {
		return nil, "", invalid("Invalid MCP " + method + " result")
	}
	for _, item := range items {
		var itemFields rawMessage
		if json.Unmarshal(item, &itemFields) != nil || itemFields == nil || !isItem(itemFields) {
			return nil, "", invalid("Invalid entry in MCP " + method + " result")
		}
	}
	next := ""
	switch jsonType(fields["nextCursor"]) {
	case "undefined", "null":
	case "string":
		_ = json.Unmarshal(fields["nextCursor"], &next)
	default:
		return nil, "", invalid("Invalid MCP " + method + " cursor")
	}
	return items, next, nil
}

func isTool(f rawMessage) bool {
	return jsonType(f["name"]) == "string" && jsonType(f["inputSchema"]) == "object"
}

// isResource: name is required by the spec, but some servers omit it; the URI
// stands in.
func isResource(f rawMessage) bool {
	t := jsonType(f["name"])
	return jsonType(f["uri"]) == "string" && (t == "undefined" || t == "string")
}

func isResourceTemplate(f rawMessage) bool {
	t := jsonType(f["name"])
	return jsonType(f["uriTemplate"]) == "string" && (t == "undefined" || t == "string")
}

func toResources(items []json.RawMessage) ([]Resource, error) {
	out := make([]Resource, 0, len(items))
	for _, item := range items {
		var r Resource
		if err := json.Unmarshal(item, &r); err != nil {
			return nil, invalid("Invalid entry in MCP resources/list result")
		}
		if r.Name == "" {
			var f rawMessage
			_ = json.Unmarshal(item, &f)
			if _, has := f["name"]; !has {
				r.Name = r.URI
			}
		}
		out = append(out, r)
	}
	return out, nil
}

func toResourceTemplates(items []json.RawMessage) ([]ResourceTemplate, error) {
	out := make([]ResourceTemplate, 0, len(items))
	for _, item := range items {
		var r ResourceTemplate
		if err := json.Unmarshal(item, &r); err != nil {
			return nil, invalid("Invalid entry in MCP resources/templates/list result")
		}
		if r.Name == "" {
			var f rawMessage
			_ = json.Unmarshal(item, &f)
			if _, has := f["name"]; !has {
				r.Name = r.URITemplate
			}
		}
		out = append(out, r)
	}
	return out, nil
}

func validateReadResourceResult(raw json.RawMessage) (*ReadResourceResult, error) {
	var fields rawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil || jsonType(fields["contents"]) != "array" {
		return nil, invalid("Invalid MCP resources/read result")
	}
	var contents []rawMessage
	if json.Unmarshal(fields["contents"], &contents) != nil {
		return nil, invalid("Invalid MCP resources/read result")
	}
	for _, item := range contents {
		if item == nil || jsonType(item["uri"]) != "string" ||
			jsonType(item["text"]) != "string" && jsonType(item["blob"]) != "string" {
			return nil, invalid("Invalid contents in MCP resources/read result")
		}
	}
	var res ReadResourceResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, invalid("Invalid MCP resources/read result")
	}
	return &res, nil
}

// validateCallToolResult: content is required by the spec, but servers that
// only return structuredContent omit it (the SDK defaults it too).
// structuredContent may be any JSON value, as MCP 2026-07-28 allows.
func validateCallToolResult(raw json.RawMessage) (*CallToolResult, error) {
	var fields rawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, &Error{Code: CodeInvalidRequest, Message: "Invalid MCP tools/call result"}
	}
	if t := jsonType(fields["content"]); t != "undefined" && t != "array" {
		return nil, &Error{Code: CodeInvalidRequest, Message: "Invalid MCP tools/call result"}
	}
	var res CallToolResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, &Error{Code: CodeInvalidRequest, Message: "Invalid MCP tools/call result"}
	}
	res.StructuredContent = fields["structuredContent"]
	if res.Content == nil {
		res.Content = []ContentBlock{}
	}
	return &res, nil
}
