package toolsearch

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/agent"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/coding"
)

func tool(name, description string, properties string) agent.AgentTool {
	var schema ai.Schema
	if err := json.Unmarshal([]byte(`{"type":"object","properties":{`+properties+`}}`), &schema); err != nil {
		panic(err)
	}
	return agent.AgentTool{Name: name, Label: name, Description: description, Parameters: &schema,
		Execute: func(context.Context, string, map[string]any, agent.ToolUpdateFunc) (agent.AgentToolResult, error) {
			return agent.AgentToolResult{Content: ai.ContentList{ai.TextContent{Text: name}}}, nil
		}}
}

func session(t *testing.T) *coding.Session {
	t.Helper()
	return coding.NewSession(coding.SessionOptions{
		Model: &ai.Model{ID: "m", Api: "faux", Provider: "faux", ContextWindow: 100000, MaxTokens: 8192},
		Cwd:   t.TempDir(), NoTools: coding.NoToolsBuiltin, NoContextFiles: true, NoSkills: true,
	})
}

func run(t *testing.T, def coding.ToolDefinition, args map[string]any) (agent.AgentToolResult, error) {
	t.Helper()
	return def.Tool.Execute(context.Background(), "call", args, nil)
}

// TestToolSearchLoads: tool_search registers inactive and model-only, finds
// codemode and deferred tools that are not active, activates the matches, and
// says so; direct, hidden and already active tools are not candidates.
func TestToolSearchLoads(t *testing.T) {
	sess := session(t)
	def := Definition(sess)
	sess.RegisterTools(def)
	if slices.Contains(sess.ActiveToolNames(), ToolName) {
		t.Fatal("tool_search registered active")
	}
	if def.Exposure != coding.ToolExposureModelOnly {
		t.Fatalf("exposure %q", def.Exposure)
	}
	sess.RegisterTools(
		coding.ToolDefinition{Tool: tool("mcp__docs__search", "Search the documentation.\nSecond line.", ""), Exposure: coding.ToolExposureDeferred},
		coding.ToolDefinition{Tool: tool("mcp__docs__index", "Index documentation pages.", ""), Exposure: coding.ToolExposureCodemode},
		coding.ToolDefinition{Tool: tool("docs_direct", "Direct documentation tool.", "")},
		coding.ToolDefinition{Tool: tool("docs_hidden", "Hidden documentation tool.", ""), Exposure: coding.ToolExposureHidden},
	)
	sess.SetActiveTools([]string{ToolName, "docs_direct"})

	result, err := run(t, def, map[string]any{"query": "documentation", "limit": float64(5)})
	if err != nil {
		t.Fatal(err)
	}
	text := result.Content[0].(ai.TextContent).Text
	// Both mention "documentation" once; BM25 normalizes by length, so the
	// shorter index document ranks first. Only the first description line is
	// shown.
	want := "Loaded 2 tools. They are available from your next call:\n- mcp__docs__index: Index documentation pages.\n- mcp__docs__search: Search the documentation."
	if text != want {
		t.Fatalf("text:\n%s\nwant:\n%s", text, want)
	}
	if got := result.Details.(Details).Loaded; !slices.Equal(got, []string{"mcp__docs__index", "mcp__docs__search"}) {
		t.Fatalf("loaded %v", got)
	}
	// docs_direct, active since it registered, keeps its place ahead of
	// tool_search (pi b9e3eef6); the loaded tools follow.
	if got := sess.ActiveToolNames(); !slices.Equal(got, []string{"docs_direct", ToolName, "mcp__docs__index", "mcp__docs__search"}) {
		t.Fatalf("active %v", got)
	}

	// Loaded tools are no longer candidates.
	result, err = run(t, def, map[string]any{"query": "documentation"})
	if err != nil {
		t.Fatal(err)
	}
	if text := result.Content[0].(ai.TextContent).Text; text != "No matching tools found." {
		t.Fatalf("second search: %q", text)
	}
	if b, _ := json.Marshal(result.Details); string(b) != `{"loaded":[]}` {
		t.Fatalf("details %s", b)
	}
}

// A tool's name weighs more than its description (pi ae823bc0, #11331): with a
// limit of 1 the query thread_read loads the tool of that name, and not the one
// with the shorter description sharing its words.
func TestToolSearchLoadsTheToolTheQueryNames(t *testing.T) {
	sess := session(t)
	def := Definition(sess)
	sess.RegisterTools(def,
		coding.ToolDefinition{Tool: tool("mcp__app__queue_read", "Read a queued message of this thread.", ""), Exposure: coding.ToolExposureDeferred},
		coding.ToolDefinition{Tool: tool("mcp__dev-app__thread_read", "Read durable state and a paginated timeline from any thread. The default view returns user messages, assistant messages and plans. Continue with afterPosition until hasMore is false.", ""), Exposure: coding.ToolExposureDeferred},
	)
	result, err := run(t, def, map[string]any{"query": "thread_read", "limit": float64(1)})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Details.(Details).Loaded; !slices.Equal(got, []string{"mcp__dev-app__thread_read"}) {
		t.Fatalf("loaded %v", got)
	}
}

// TestToolSearchRejects: an empty query and a limit that is not a positive
// integer fail the call with pi's messages.
func TestToolSearchRejects(t *testing.T) {
	def := Definition(session(t))
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"query": "  "}, "query must not be empty"},
		{map[string]any{"query": "x", "limit": float64(0)}, "limit must be a positive integer"},
		{map[string]any{"query": "x", "limit": 1.5}, "limit must be a positive integer"},
	} {
		if _, err := run(t, def, c.args); err == nil || err.Error() != c.want {
			t.Errorf("%v: err %v, want %q", c.args, err, c.want)
		}
	}
	// Without session tools it finds nothing.
	result, err := Definition(nil).Tool.Execute(context.Background(), "c", map[string]any{"query": "docs"}, nil)
	if err != nil || result.Content[0].(ai.TextContent).Text != "No matching tools found." {
		t.Fatalf("nil tools: %v %v", result, err)
	}
}

// TestDescriptionIsStable: the description names no tool, so registering tools
// does not change it.
func TestDescriptionIsStable(t *testing.T) {
	if strings.Contains(Description, "mcp__") || !strings.Contains(Description, "always use `tool_search`") {
		t.Fatalf("description:\n%s", Description)
	}
}

// The namespace's text finds its tools, once however many of them share it.
func TestToolSearchMatchesTheNamespace(t *testing.T) {
	sess := session(t)
	def := Definition(sess)
	cluster := &coding.ToolNamespace{Name: "mcp__x", Description: "Kubernetes cluster tools"}
	sess.RegisterTools(def,
		coding.ToolDefinition{Tool: tool("mcp__x__run", "Run it.", ""), Exposure: coding.ToolExposureDeferred, Namespace: cluster},
		coding.ToolDefinition{Tool: tool("mcp__x__stop", "Stop it.", ""), Exposure: coding.ToolExposureCodemode, Namespace: cluster},
		coding.ToolDefinition{Tool: tool("mcp__y__run", "Run it.", ""), Exposure: coding.ToolExposureDeferred},
	)
	result, err := run(t, def, map[string]any{"query": "kubernetes"})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Details.(Details).Loaded; !slices.Equal(got, []string{"mcp__x__run", "mcp__x__stop"}) {
		t.Fatalf("loaded %v", got)
	}
}
