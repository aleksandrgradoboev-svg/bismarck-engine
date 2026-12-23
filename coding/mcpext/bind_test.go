package mcpext

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/agent"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/coding"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/coding/codemodetool"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/coding/toolsearch"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/mcp"
)

func TestDiscoveryToolNames(t *testing.T) {
	if codemodeToolName != codemodetool.ToolName || toolSearchToolName != toolsearch.ToolName {
		t.Fatal("discovery tool names drifted from their packages")
	}
}

// TestRelocateSchema: local references move below the pointer; remote ones,
// property names and data keep as they are; keys keep their order.
func TestRelocateSchema(t *testing.T) {
	in := `{"type":"object","properties":{"item":{"$ref":"#/$defs/Item"},"self":{"$ref":"#"},"remote":{"$ref":"https://x/y"},"$ref":{"type":"string"}},` +
		`"$defs":{"Item":{"type":"object","properties":{"name":{"type":"string"},"next":{"$ref":"#/$defs/Item"}}}},"const":{"$ref":"#/kept"},"enum":[{"$ref":"#"}],"anyOf":[{"$ref":"#/$defs/Item"}],"n":1.50}`
	want := `{"type":"object","properties":{"item":{"$ref":"#/properties/structuredContent/$defs/Item"},"self":{"$ref":"#/properties/structuredContent"},"remote":{"$ref":"https://x/y"},"$ref":{"type":"string"}},` +
		`"$defs":{"Item":{"type":"object","properties":{"name":{"type":"string"},"next":{"$ref":"#/properties/structuredContent/$defs/Item"}}}},"const":{"$ref":"#/kept"},"enum":[{"$ref":"#"}],"anyOf":[{"$ref":"#/properties/structuredContent/$defs/Item"}],"n":1.50}`
	var out bytes.Buffer
	dec := json.NewDecoder(strings.NewReader(in))
	dec.UseNumber()
	if err := relocateSchema(dec, &out, "#/properties/structuredContent", 0); err != nil {
		t.Fatal(err)
	}
	if out.String() != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out.String(), want)
	}
}

// TestResultSchema: every MCP tool resolves in scripts to the CallToolResult,
// described in one line.
func TestResultSchema(t *testing.T) {
	tool := agent.AgentTool{Name: "mcp__docs__search", Description: "Search.", Parameters: ai.Object(),
		OutputSchema: CreateResultSchema(json.RawMessage(`{"type":"object","properties":{"hits":{"type":"number"}}}`))}
	loadout := coding.ToolLoadout{
		Declared: []agent.AgentTool{{Name: codemodetool.ToolName}, tool},
		Callable: []agent.AgentTool{tool},
		Exposure: func(string) coding.ToolExposure { return coding.ToolExposureDirect },
		Namespace: func(string) *coding.ToolNamespace {
			return nil
		},
	}
	got := codemodetool.PrepareLoadout(loadout, codemodetool.ModeOn, nil).Descriptions[tool.Name]
	if !strings.HasSuffix(got, "resolves to `{ content, structuredContent?: { hits? }, isError? }`.") {
		t.Fatalf("description:\n%s", got)
	}
	if s := CreateResultSchema(nil); s.Properties["structuredContent"] == nil || !slices.Equal(s.Required, []string{"content"}) {
		t.Fatalf("no output schema: %+v", s)
	}
}

// fauxModel answers with queued messages and records each request's declared
// tools and system prompt.
type fauxModel struct {
	mu       sync.Mutex
	queue    []*ai.AssistantMessage
	requests [][]string
	prompts  []string
}

func (f *fauxModel) respond(messages ...*ai.AssistantMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queue = append(f.queue, messages...)
}

func (f *fauxModel) stream(_ context.Context, model *ai.Model, c ai.TranscriptContext, _ *ai.SimpleStreamOptions) *ai.AssistantMessageEventStream {
	var names []string
	for _, tool := range ai.GetCurrentTools(c.Messages) {
		names = append(names, tool.Name)
	}
	f.mu.Lock()
	f.requests = append(f.requests, names)
	f.prompts = append(f.prompts, ai.GetCurrentSystemPrompt(c.Messages))
	msg := &ai.AssistantMessage{StopReason: ai.StopStop, Content: ai.ContentList{ai.TextContent{Text: "done"}}}
	if len(f.queue) > 0 {
		msg, f.queue = f.queue[0], f.queue[1:]
	}
	f.mu.Unlock()
	out := *msg
	out.Api, out.Provider, out.Model = model.Api, model.Provider, model.ID
	s := ai.NewAssistantMessageEventStream()
	s.Push(ai.AssistantMessageEvent{Type: ai.EventDone, Reason: out.StopReason, Message: &out})
	s.End()
	return s
}

func (f *fauxModel) last() ([]string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[len(f.requests)-1], f.prompts[len(f.prompts)-1]
}

func toolCall(name string, args map[string]any) *ai.AssistantMessage {
	return &ai.AssistantMessage{StopReason: ai.StopToolUse, Content: ai.ContentList{
		ai.ToolCall{ID: "c" + name + time.Now().Format("150405.000000000"), Name: name, Arguments: args},
	}}
}

type bound struct {
	sess     *coding.Session
	m        *Manager
	model    *fauxModel
	release  func()
	warnings *[]string
}

// bindWith binds a manager over fake servers to a session with codemode and
// tool_search registered, as pi's built-in extensions are. The servers'
// transports open only when release is called, so a test can run before they
// connect.
func bindWith(t *testing.T, entries []ServerEntry, servers map[string]fakeServerOptions, autoEnable *bool) *bound {
	t.Helper()
	return bindTransports(t, entries, func(name string) (mcp.Transport, error) {
		_, tr := newFakeServer(servers[name])
		return tr, nil
	}, codemodetool.LoadoutOptions{}, autoEnable)
}

func bindTransports(t *testing.T, entries []ServerEntry, open func(name string) (mcp.Transport, error), loadout codemodetool.LoadoutOptions, autoEnable *bool) *bound {
	t.Helper()
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	m := NewManager(ManagerOptions{
		Config: LoadedConfig{Servers: entries, AutoEnableCodemode: autoEnable},
		Cwd:    t.TempDir(),
		NewTransport: func(e ServerEntry, _ string, _ mcp.AuthProvider) (mcp.Transport, error) {
			<-gate
			return open(e.Name)
		},
	})
	// Cleanups run last first: release the transports before Close, which
	// waits for a connection still opening — a test that never releases them
	// would otherwise hang in Close.
	t.Cleanup(m.Close)
	t.Cleanup(release)
	model := &fauxModel{}
	sess := coding.NewSession(coding.SessionOptions{
		Model: &ai.Model{ID: "m", Api: "faux", Provider: "faux", ContextWindow: 100000, MaxTokens: 8192},
		Cwd:   t.TempDir(), NoTools: coding.NoToolsBuiltin, NoContextFiles: true, NoSkills: true,
		StreamFn: model.stream,
	})
	sess.RegisterTools(codemodetool.Definition(codemodetool.Options{Session: sess, Store: &codemodetool.Store{}, Loadout: loadout}), toolsearch.Definition(sess))
	var warnings []string
	var mu sync.Mutex
	Bind(sess, m, BindOptions{Warn: func(message string) {
		mu.Lock()
		defer mu.Unlock()
		warnings = append(warnings, message)
	}})
	m.Start()
	return &bound{sess: sess, m: m, model: model, release: release, warnings: &warnings}
}

func docsEntry(exposure Exposure) []ServerEntry {
	return []ServerEntry{{Name: "docs", Source: "test", Config: ServerConfig{Command: "x", Description: "Project documentation", Exposure: exposure}}}
}

var docsServer = map[string]fakeServerOptions{"docs": {tools: []mcp.Tool{
	{Name: "search", Description: "Search the documentation.", InputSchema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)},
}, instructions: "Use search first."}}

func lastResult(t *testing.T, sess *coding.Session, name string) *ai.ToolResultMessage {
	t.Helper()
	var result *ai.ToolResultMessage
	for _, m := range sess.History() {
		switch r := m.(type) {
		case ai.ToolResultMessage:
			if r.ToolName == name {
				result = &r
			}
		case *ai.ToolResultMessage:
			if r.ToolName == name {
				result = r
			}
		}
	}
	if result == nil {
		t.Fatalf("no %s result", name)
	}
	return result
}

func resultTexts(m *ai.ToolResultMessage) string {
	var parts []string
	for _, c := range m.Content {
		if t, ok := c.(ai.TextContent); ok {
			parts = append(parts, t.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// TestBindCodemodeServer: with the default codemode exposure, codemode is
// activated from the config before the server connects; a script's call to the
// server's tool waits for it, then runs it and receives the CallToolResult; the
// codemode section lists the server, as connecting at first, and mcp_servers is
// left out.
func TestBindCodemodeServer(t *testing.T) {
	b := bindWith(t, docsEntry(""), docsServer, nil)
	if active := b.sess.ActiveToolNames(); !slices.Equal(active, []string{codemodetool.ToolName}) {
		t.Fatalf("active %v", active)
	}
	// The server connects only after the script has started waiting for it.
	go func() {
		time.Sleep(150 * time.Millisecond)
		b.release()
	}()
	b.model.respond(toolCall(codemodetool.ToolName, map[string]any{"code": `return await tools.mcp__docs__search({ q: "x" });`}))
	if _, err := b.sess.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	result := lastResult(t, b.sess, codemodetool.ToolName)
	if text := resultTexts(result); result.IsError || !strings.Contains(text, `{"content":[{"type":"text","text":"ok"}]}`) {
		t.Fatalf("script result (error %v):\n%s", result.IsError, text)
	}
	_, prompt := b.model.last()
	if strings.Contains(prompt, "<mcp_servers>") || !strings.Contains(prompt, "\n- mcp__docs (connecting: its tools are not listed yet; a call to one by name waits for it): Project documentation") {
		t.Fatalf("prompt:\n%s", prompt)
	}
	if _, err := b.sess.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if _, prompt := b.model.last(); strings.Contains(prompt, "<mcp_servers>") || !strings.Contains(prompt, "\n- mcp__docs: Project documentation") {
		t.Fatalf("second prompt:\n%s", prompt)
	}
	// The tool carries its server's namespace.
	for _, d := range b.sess.AllTools() {
		if d.Tool.Name == "mcp__docs__search" && (d.Namespace == nil || d.Namespace.Name != "mcp__docs" || d.Namespace.Instructions != "Use search first.") {
			t.Fatalf("namespace %+v", d.Namespace)
		}
	}
}

// TestBindDirectServer: a direct server's tools are declared in the first
// request: the prompt waits for the server to connect.
func TestBindDirectServer(t *testing.T) {
	b := bindWith(t, docsEntry(ExposureDirect), docsServer, nil)
	go func() {
		time.Sleep(150 * time.Millisecond)
		b.release()
	}()
	if _, err := b.sess.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if tools, prompt := b.model.last(); !slices.Contains(tools, "mcp__docs__search") || strings.Contains(prompt, "<mcp_servers>") {
		t.Fatalf("tools %v, prompt:\n%s", tools, prompt)
	}
	if slices.Contains(b.sess.ActiveToolNames(), codemodetool.ToolName) {
		t.Fatal("codemode activated for a direct server")
	}
}

// TestBindDeferredServer: deferred tools activate tool_search, which loads
// them for the next request.
func TestBindDeferredServer(t *testing.T) {
	b := bindWith(t, docsEntry(ExposureDeferred), docsServer, nil)
	if active := b.sess.ActiveToolNames(); !slices.Equal(active, []string{toolsearch.ToolName}) {
		t.Fatalf("active %v", active)
	}
	b.release()
	b.model.respond(toolCall(toolsearch.ToolName, map[string]any{"query": "search documentation"}))
	if _, err := b.sess.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if tools, _ := b.model.last(); !slices.Contains(tools, "mcp__docs__search") {
		t.Fatalf("tools after tool_search %v (result %s)", tools, resultTexts(lastResult(t, b.sess, toolsearch.ToolName)))
	}
}

// TestBindWarnsWhenUnreachable: with autoEnableCodemode false and nothing
// else to reach codemode tools, Bind warns once, saying why.
func TestBindWarnsWhenUnreachable(t *testing.T) {
	off := false
	b := bindWith(t, docsEntry(""), docsServer, &off)
	if slices.Contains(b.sess.ActiveToolNames(), codemodetool.ToolName) {
		t.Fatal("codemode activated with autoEnableCodemode false")
	}
	want := "MCP tools are only reachable from the codemode or tool_search tool, but neither is active (autoEnableCodemode is false); they cannot be called."
	if len(*b.warnings) != 1 || (*b.warnings)[0] != want {
		t.Fatalf("warnings %q", *b.warnings)
	}
}

// TestBindDropsToolsThatLeaveDirect: the resource tools take the widest
// exposure of the servers with resources; when the direct one is disabled
// they become codemode tools and leave the active set, as in pi.
func TestBindDropsToolsThatLeaveDirect(t *testing.T) {
	entries := []ServerEntry{
		{Name: "a", Source: "test", Config: ServerConfig{Command: "x", Exposure: ExposureDirect}},
		{Name: "b", Source: "test", Config: ServerConfig{Command: "x", Exposure: ExposureCodemode}},
	}
	b := bindWith(t, entries, map[string]fakeServerOptions{"a": {resources: true}, "b": {resources: true}}, nil)
	b.release()
	if err := b.m.WaitForServers(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return slices.Contains(b.sess.ActiveToolNames(), ListResourcesTool) })
	if err := b.m.SetEnabled("a", false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !slices.Contains(b.sess.ActiveToolNames(), ListResourcesTool) })
	for _, d := range b.sess.AllTools() {
		if d.Tool.Name == ListResourcesTool && d.Exposure != ExposureCodemode {
			t.Fatalf("resource tools %s", d.Exposure)
		}
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestBindDemotedTool is pi's "reaches a direct MCP tool whose parameter names
// providers reject from codemode, and says so": tool_search cannot load it,
// and codemode is activated for it once its server connected.
func TestBindDemotedTool(t *testing.T) {
	b := bindWith(t, docsEntry(ExposureDirect), map[string]fakeServerOptions{"docs": {tools: append(slices.Clone(docsServer["docs"].tools), vectorTool())}}, nil)
	b.sess.SetActiveTools([]string{toolsearch.ToolName})
	b.release()
	b.model.respond(toolCall(toolsearch.ToolName, map[string]any{"query": "vector"}),
		toolCall(codemodetool.ToolName, map[string]any{"code": `return await tools.mcp__docs__vector({});`}))
	if _, err := b.sess.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if text := resultTexts(lastResult(t, b.sess, toolsearch.ToolName)); text != "No matching tools found." {
		t.Fatalf("tool_search: %s", text)
	}
	if result := lastResult(t, b.sess, codemodetool.ToolName); result.IsError || !strings.Contains(resultTexts(result), `"text":"ok"`) {
		t.Fatalf("codemode (error %v): %s", result.IsError, resultTexts(result))
	}
	b.model.mu.Lock()
	first := b.model.requests[0]
	b.model.mu.Unlock()
	if !slices.Contains(first, codemodetool.ToolName) || !slices.Contains(first, "mcp__docs__search") {
		t.Fatalf("first request declares %v", first)
	}
	if tools, _ := b.model.last(); slices.Contains(tools, "mcp__docs__vector") {
		t.Fatalf("declared %v", tools)
	}
	if got := strings.Join(b.m.Problems(), "|"); !strings.Contains(got, "docs: vector only reachable from codemode") {
		t.Fatalf("problems %q", got)
	}
}

func TestContentBlockSchemaIsTitled(t *testing.T) {
	data, err := json.Marshal(CreateResultSchema(nil))
	if err != nil || !strings.Contains(string(data), `"items":{"title":"McpContent","type":"object"`) {
		t.Fatalf("%s %v", data, err)
	}
}

// TestDiscoveryKeepsToolsRegisteredMeanwhile: a server that connects while
// codemode is activated keeps its declared tools. Activation and registration
// race here, so the loop gives the wrong order many chances.
func TestDiscoveryKeepsToolsRegisteredMeanwhile(t *testing.T) {
	noop := func(context.Context, string, map[string]any, agent.ToolUpdateFunc) (agent.AgentToolResult, error) {
		return agent.AgentToolResult{}, nil
	}
	for i := range 300 {
		sess := coding.NewSession(coding.SessionOptions{
			Model: &ai.Model{ID: "m", Api: "faux", Provider: "faux"}, Cwd: t.TempDir(),
			NoTools: coding.NoToolsBuiltin, NoContextFiles: true, NoSkills: true, StreamFn: (&fauxModel{}).stream,
		})
		inactive := false
		sess.RegisterTools(coding.ToolDefinition{
			Tool:          agent.AgentTool{Name: codemodetool.ToolName, Parameters: ai.Object(), Execute: noop},
			DefaultActive: &inactive, ReachesTools: func(map[string]any) (bool, []string) { return true, nil },
		})
		m := NewManager(ManagerOptions{Config: LoadedConfig{Servers: docsEntry("")}})
		b := &binder{sess: sess, m: m, exposures: map[string]Exposure{}}
		m.setDefinition(ToolDefinition{Tool: agent.AgentTool{Name: "mcp__late__run", Parameters: ai.Object(), Execute: noop}, Exposure: ExposureDirect})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); b.sync() }()
		go func() { defer wg.Done(); b.ensureDiscoveryActive() }()
		wg.Wait()
		if active := sess.ActiveToolNames(); !slices.Contains(active, "mcp__late__run") || !slices.Contains(active, codemodetool.ToolName) {
			t.Fatalf("round %d: active %v", i, active)
		}
	}
}

// runScript runs one prompt whose model calls codemode with code, and returns
// the result.
func (b *bound) runScript(t *testing.T, code string) *ai.ToolResultMessage {
	t.Helper()
	b.model.respond(toolCall(codemodetool.ToolName, map[string]any{"code": code}))
	if _, err := b.sess.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	return lastResult(t, b.sess, codemodetool.ToolName)
}

func (b *bound) releaseSoon() {
	go func() {
		time.Sleep(50 * time.Millisecond)
		b.release()
	}()
}

// pi "calls a connecting server's tool from a codemode script once it is
// there".
func TestScriptCallsAConnectingServersTool(t *testing.T) {
	for _, call := range []string{"tools.mcp__docs__search", "tools.mcp.docs.search", "tools.mcp__docs.search", "tools.MCP__Docs__Search", "tools.MCP.Docs.Search"} {
		t.Run(call, func(t *testing.T) {
			b := bindWith(t, docsEntry(""), docsServer, nil)
			b.releaseSoon()
			result := b.runScript(t, `return (await `+call+`({ q: "x" })).content[0].text;`)
			if result.IsError || !strings.HasSuffix(resultTexts(result), "ok") {
				t.Fatalf("error %v: %s", result.IsError, resultTexts(result))
			}
			d, ok := result.Details.(codemodetool.Details)
			if !ok || len(d.Calls) != 1 || d.Calls[0].Name != "mcp__docs__search" || d.Calls[0].Status != codemodetool.CallOK {
				t.Fatalf("details %#v", result.Details)
			}
		})
	}
}

// pi "fails a script's call to a tool the connecting server does not bring" and
// "waits for a connecting server before a script looks up tools".
func TestScriptAndAConnectingServer(t *testing.T) {
	b := bindWith(t, docsEntry(""), docsServer, nil)
	b.releaseSoon()
	result := b.runScript(t, `return await tools.mcp__docs__nope({});`)
	if want := `Tool "mcp__docs__nope" is not available: mcp__docs has no such tool. Its tools: mcp__docs__search`; !result.IsError || !strings.Contains(resultTexts(result), want) {
		t.Fatalf("error %v: %s", result.IsError, resultTexts(result))
	}
	b = bindWith(t, docsEntry(""), docsServer, nil)
	b.releaseSoon()
	if result := b.runScript(t, `return await api("mcp__docs");`); result.IsError || !strings.Contains(resultTexts(result), "mcp__docs__search") {
		t.Fatalf("api: %s", resultTexts(result))
	}
	// pi "answers a search across namespaces without waiting for a connecting
	// server, and says so".
	b = bindWith(t, docsEntry(""), docsServer, nil)
	if result := b.runScript(t, `return await api({ query: "search" });`); !strings.Contains(resultTexts(result), "// not searched, still connecting: mcp__docs; look again in a later script, or call a tool by name") {
		t.Fatalf("search: %s", resultTexts(result))
	}
}

// pi "fails a script's call to a server that failed to connect, with why"; a
// server that failed or waits for a sign-in is listed in mcp_servers, and
// connecting it again makes it pending again.
func TestScriptAndAServerThatFails(t *testing.T) {
	var mu sync.Mutex
	var failure error = errors.New("spawn docs ENOENT\nmore")
	b := bindTransports(t, docsEntry(""), func(name string) (mcp.Transport, error) {
		mu.Lock()
		defer mu.Unlock()
		if failure != nil {
			return nil, failure
		}
		_, tr := newFakeServer(docsServer[name])
		return tr, nil
	}, codemodetool.LoadoutOptions{}, nil)
	b.releaseSoon()
	result := b.runScript(t, `return await tools.mcp__docs__search({});`)
	if text := resultTexts(result); !strings.Contains(text, `Tool "mcp__docs__search" is not available: mcp__docs failed to connect: `) || !strings.Contains(text, "spawn docs ENOENT") || strings.Contains(text, "more") {
		t.Fatalf("failed: %s", text)
	}
	if _, err := b.sess.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if _, prompt := b.model.last(); !strings.Contains(prompt, "- mcp__docs (codemode): Project documentation") || strings.Contains(prompt, "connecting:") {
		t.Fatalf("prompt:\n%s", prompt)
	}

	mu.Lock()
	failure = nil
	pending := make(chan int, 1)
	go func() {
		// Holding mu keeps the reconnect in flight.
		waitFor(t, func() bool { return len(b.sess.PendingNamespaces()) == 1 })
		pending <- len(b.sess.PendingNamespaces())
		mu.Unlock()
	}()
	if err := b.m.Reconnect(context.Background(), "docs"); err != nil {
		t.Fatal(err)
	}
	if n := <-pending; n != 1 {
		t.Fatalf("pending %d", n)
	}
	waitFor(t, func() bool { return len(b.sess.PendingNamespaces()) == 0 })
	if result := b.runScript(t, `return await tools.mcp__docs__search({});`); result.IsError {
		t.Fatalf("after reconnect: %s", resultTexts(result))
	}
}

func TestScriptAndAServerThatNeedsASignIn(t *testing.T) {
	entries := []ServerEntry{httpEntry("docs", nil)}
	b := bindTransports(t, entries, func(string) (mcp.Transport, error) {
		_, tr := newFakeServer(fakeServerOptions{})
		return &failingTransport{Transport: tr, fail: func(mcp.Message) error {
			return &mcp.AuthRequiredError{HTTPError: mcp.HTTPError{Status: 401, Msg: "MCP server requires authentication"}}
		}}, nil
	}, codemodetool.LoadoutOptions{}, nil)
	b.releaseSoon()
	if text := resultTexts(b.runScript(t, `return await tools.mcp__docs__search({});`)); !strings.Contains(text, "mcp__docs failed to connect: it needs a sign-in") {
		t.Fatalf("got %s", text)
	}
}

// pi "lists a server with direct tools as connecting while the first prompt
// waits for it" and "keeps direct tools declared in mode only until a codemode
// section lists them".
func TestDirectToolsOfAConnectingServer(t *testing.T) {
	entries := docsEntry(ExposureDirect)
	entries[0].Config.ToolExposure = []ToolExposureEntry{{"shot", ExposureCodemode}}
	b := bindTransports(t, entries, func(name string) (mcp.Transport, error) {
		_, tr := newFakeServer(docsServer[name])
		return tr, nil
	}, codemodetool.LoadoutOptions{Mode: func() codemodetool.Mode { return codemodetool.ModeOnly }}, nil)
	b.releaseSoon()
	if _, err := b.sess.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	tools, prompt := b.model.last()
	if !slices.Contains(tools, "mcp__docs__search") || strings.Contains(prompt, "mcp__docs__search`") || !strings.Contains(prompt, "\n- mcp__docs (connecting:") {
		t.Fatalf("first: tools %v, prompt:\n%s", tools, prompt)
	}
	if _, err := b.sess.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if tools, prompt := b.model.last(); slices.Contains(tools, "mcp__docs__search") || !strings.Contains(prompt, "### `mcp__docs__search`") {
		t.Fatalf("second: tools %v, prompt:\n%s", tools, prompt)
	}
}

func TestServerNamespaceDescription(t *testing.T) {
	ns := ServerNamespace("docs", "", "Usage rules:\nSearch first.\nThen read.")
	if ns.Description != "Search first." || ns.Instructions != "Usage rules:\nSearch first.\nThen read." || !slices.Equal(ns.Aliases, []string{"docs"}) {
		t.Fatalf("%+v", ns)
	}
	if ns := ServerNamespace("docs", strings.Repeat("x", 300), "Other."); utf16Length(ns.Description) != maxServerDescriptionChars {
		t.Fatalf("%d", utf16Length(ns.Description))
	}
}

// A Reconnect whose caller gives up goes on connecting, so the namespace stays
// pending until the attempt ends, and scripts wait for it.
func TestAbandonedReconnectStaysPending(t *testing.T) {
	var mu sync.Mutex
	opened := 0
	slow := make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(slow) }) }
	b := bindTransports(t, docsEntry(""), func(name string) (mcp.Transport, error) {
		mu.Lock()
		opened++
		first := opened == 1
		mu.Unlock()
		if first {
			return nil, errors.New("down")
		}
		<-slow
		_, tr := newFakeServer(docsServer[name])
		return tr, nil
	}, codemodetool.LoadoutOptions{}, nil)
	t.Cleanup(finish)
	b.release()
	if err := b.m.WaitForServers(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(b.sess.PendingNamespaces()) == 0 })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := b.m.Reconnect(ctx, "docs"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("reconnect: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if n := len(b.sess.PendingNamespaces()); n != 1 {
		t.Fatalf("%d pending", n)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		finish()
	}()
	if result := b.runScript(t, `return await tools.mcp__docs__search({});`); result.IsError {
		t.Fatalf("script: %s", resultTexts(result))
	}
}
