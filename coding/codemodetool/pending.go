package codemodetool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/agent"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/codemode"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/coding"
)

// Tools that arrive while a script runs, and the script's tool lookup (pi
// extensions/codemode/execute.ts: createPendingCalls and
// createDiscoveryGlobals).

// pendingWait is how long a call, or a lookup, waits for a pending namespace's
// tools. A variable for the tests.
var pendingWait = time.Minute

// missingToolList is how many tools a missing tool's error lists of its
// namespace.
const missingToolList = 10

// nestedRow is a row of the script's calls and when it started showing as
// running.
type nestedRow struct {
	record    *NestedCall
	startedAt time.Time
}

// nestedRows are the rows of the script's nested calls: one starts running,
// then runs its tool, or finishes as failed before the tool ran.
type nestedRows struct {
	start  func(name string, args json.RawMessage) *nestedRow
	run    func(ctx context.Context, row *nestedRow, tool agent.AgentTool, args json.RawMessage) (any, error)
	finish func(row *nestedRow, status CallStatus, errText string)
}

func failedStatus(ctx context.Context) CallStatus {
	if ctx.Err() != nil {
		return CallCancelled
	}
	return CallError
}

// pendingCalls are the namespaces pending when a script starts, and what it
// knows of them while it runs.
type pendingCalls struct {
	session Session
	rows    *nestedRows
	entries []*coding.PendingNamespace
}

func newPendingCalls(session Session, rows *nestedRows) *pendingCalls {
	p := &pendingCalls{session: session, rows: rows}
	if session != nil {
		p.entries = session.PendingNamespaces()
	}
	return p
}

func isSettled(entry *coding.PendingNamespace) bool {
	select {
	case <-entry.Done():
		return true
	default:
		return false
	}
}

// names are the namespaces' names: the script calls their tools by name.
func (p *pendingCalls) names() []string {
	names := make([]string, len(p.entries))
	for i, entry := range p.entries {
		names[i] = entry.Namespace().Name
	}
	return names
}

// toolsUnder are the callable tools named under a namespace now.
func (p *pendingCalls) toolsUnder(namespace string) []agent.AgentTool {
	return slices.DeleteFunc(callableTools(p.session.CallableTools()), func(t agent.AgentTool) bool {
		return !strings.HasPrefix(t.Name, namespace+"__")
	})
}

// arrived are the tools registered since the script started under one of the
// namespaces, and those that were there before.
func (p *pendingCalls) arrived() []agent.AgentTool {
	var tools []agent.AgentTool
	for _, name := range p.names() {
		tools = append(tools, p.toolsUnder(name)...)
	}
	return tools
}

// settled is how many of the namespaces stopped being pending so far: a
// catalog built before a change is stale.
func (p *pendingCalls) settled() int {
	n := 0
	for _, entry := range p.entries {
		if isSettled(entry) {
			n++
		}
	}
	return n
}

// waitFor waits until each of entries stopped being pending, pendingWait at
// most. It fails only when ctx ends.
func waitFor(ctx context.Context, entries []*coding.PendingNamespace) error {
	if len(entries) == 0 {
		return nil
	}
	timer := time.NewTimer(pendingWait)
	defer timer.Stop()
	for _, entry := range entries {
		select {
		case <-entry.Done():
		case <-timer.C:
			return ctx.Err()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

// unavailable says why the namespace has no tool name.
func (p *pendingCalls) unavailable(name string, entry *coding.PendingNamespace, settled bool) error {
	namespace := entry.Namespace().Name
	why := ""
	if !settled {
		why = namespace + " is still connecting after a minute"
	} else if err := entry.Err(); err != nil {
		why = namespace + " failed to connect: " + err.Error()
	} else if tools := p.toolsUnder(namespace); len(tools) == 0 {
		why = namespace + " has no tools"
	} else {
		var names []string
		for _, tool := range tools[:min(len(tools), missingToolList)] {
			names = append(names, tool.Name)
		}
		if len(tools) > missingToolList {
			names = append(names, "...")
		}
		why = namespace + " has no such tool. Its tools: " + strings.Join(names, ", ")
	}
	return fmt.Errorf("Tool \"%s\" is not available: %s", name, why)
}

// execute runs a call to a tool of a pending namespace that the script started
// without (codemode.ExecuteOptions.ExecutePending). It shows as a running row
// while it waits for the namespace, a minute at most, then runs the tool the
// name names among the namespace's (codemode.FindToolNamed: tools.Docs.Search
// calls docs__Search, which runs docs__search), or fails saying whether the
// namespace failed, is still connecting, or has no such tool.
func (p *pendingCalls) execute(ctx context.Context, name string, args json.RawMessage) (any, error) {
	namespace, _ := codemode.PendingNamespaceOf(name, p.names())
	i := slices.IndexFunc(p.entries, func(entry *coding.PendingNamespace) bool { return entry.Namespace().Name == namespace })
	if i < 0 {
		// The sandbox calls only under one of the names.
		return nil, errors.New("No pending namespace for tool " + name)
	}
	entry := p.entries[i]
	row := p.rows.start(name, args)
	err := waitFor(ctx, []*coding.PendingNamespace{entry})
	if err == nil {
		// Before the lookup: a namespace that settles between the two has its
		// tools registered by then, and the error must not say it has none of
		// this name when they were not looked at.
		settled := isSettled(entry)
		tool, ok := codemode.FindToolNamed(p.toolsUnder(namespace), func(t agent.AgentTool) string { return t.Name }, name)
		if ok {
			return p.rows.run(ctx, row, tool, args)
		}
		err = p.unavailable(name, entry, settled)
	}
	p.rows.finish(row, failedStatus(ctx), err.Error())
	return nil, err
}

// discoveryGlobals are api(), searchTools(), describeTool() and
// describeNamespace(): lookup and ranked search over the script's nested tools
// and their namespaces, also the tools that arrived under a pending namespace. A
// lookup that names a pending namespace (codemode.NamedNamespaces) waits for it
// first, a minute at most; a search across namespaces answers from what is there
// and lists the namespaces still connecting. The catalog is built on the first
// call and again after a pending namespace settled, so scripts that look nothing
// up do not pay for it.
func discoveryGlobals(session Session, tools []agent.AgentTool, pending *pendingCalls) []codemode.Tool {
	var mu sync.Mutex
	var catalog *codemode.DiscoveryCatalog
	builtSettled := 0
	build := func() *codemode.DiscoveryCatalog {
		namespaceOf := map[string]*coding.ToolNamespace{}
		if session != nil {
			for _, d := range session.AllTools() {
				namespaceOf[d.Tool.Name] = d.Namespace
			}
		}
		built := &codemode.DiscoveryCatalog{}
		var namespaces namespaceList
		known := map[string]bool{}
		for _, tool := range append(slices.Clone(tools), pending.arrived()...) {
			if known[tool.Name] {
				continue
			}
			known[tool.Name] = true
			namespace := namespaceOf[tool.Name]
			if namespace != nil {
				namespaces.add(discoveryNamespace(*namespace), false)
			}
			built.Tools = append(built.Tools, discoveryTool(tool, namespace))
		}
		for _, entry := range pending.entries {
			if !isSettled(entry) {
				namespaces.addPending(entry.Namespace())
			}
		}
		built.Namespaces = namespaces.list
		return built
	}
	current := func() codemode.DiscoveryCatalog {
		mu.Lock()
		defer mu.Unlock()
		if settled := pending.settled(); catalog == nil || settled != builtSettled {
			catalog, builtSettled = build(), settled
		}
		return *catalog
	}
	globals := make([]codemode.Tool, 0, len(codemode.DiscoveryGlobals))
	for _, name := range codemode.DiscoveryGlobals {
		globals = append(globals, codemode.Tool{
			Name:   name,
			Spread: true,
			Execute: func(ctx context.Context, args json.RawMessage) (any, error) {
				var wanted []*coding.PendingNamespace
				if len(pending.entries) > 0 {
					for _, namespace := range codemode.NamedNamespaces(current(), name, args) {
						if !namespace.Pending {
							continue
						}
						for _, entry := range pending.entries {
							if entry.Namespace().Name == namespace.Name {
								wanted = append(wanted, entry)
							}
						}
					}
				}
				if err := waitFor(ctx, wanted); err != nil {
					return nil, err
				}
				return codemode.Discover(current(), name, args)
			},
		})
	}
	return globals
}
