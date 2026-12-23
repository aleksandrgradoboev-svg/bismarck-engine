package codemodetool

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/agent"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/coding"
)

var lab = coding.ToolNamespace{Name: "lab", Description: "Lab tools"}

func labTool(name string) coding.ToolDefinition {
	return coding.ToolDefinition{Tool: okTool(name), Exposure: coding.ToolExposureCodemode, Namespace: &lab}
}

// rowsOf are the script's calls, sorted: calls made at the same time start in
// any order.
func rowsOf(t *testing.T, m *ai.ToolResultMessage) string {
	t.Helper()
	var rows []string
	for _, c := range details(t, m).Calls {
		rows = append(rows, c.Name+":"+string(c.Status))
	}
	slices.Sort(rows)
	return strings.Join(rows, " ")
}

// openLab is a tool that registers the lab's tools and settles the namespace,
// as a server that finishes connecting while a script runs.
func openLab(h *harness, settle func(error), err error, tools ...coding.ToolDefinition) {
	open := okTool("open_lab")
	open.Execute = func(context.Context, string, map[string]any, agent.ToolUpdateFunc) (agent.AgentToolResult, error) {
		h.sess.RegisterTools(tools...)
		settle(err)
		return agent.AgentToolResult{Content: ai.ContentList{ai.TextContent{Text: "opened"}}}, nil
	}
	h.sess.RegisterTools(coding.ToolDefinition{Tool: open, Exposure: coding.ToolExposureCodemode})
}

// pi "lists a pending namespace as connecting, and a script's call to its tool
// waits for the tool". The call is written in another case than the tool, so it
// also shows under the written name first and the tool's afterwards.
func TestCallWaitsForAPendingNamespace(t *testing.T) {
	h := setup(t, coding.SessionOptions{})
	settle := h.sess.RegisterPendingNamespace(lab)
	openLab(h, settle, nil, labTool("lab__echo"))
	result := h.run(`const echoed = tools.Lab.Echo({}); await tools.open_lab({}); return await echoed;`)
	if !strings.Contains(h.model.prompts[0], "\n- lab (connecting: its tools are not listed yet; a call to one by name waits for it): Lab tools") {
		t.Fatalf("prompt:\n%s", h.model.prompts[0])
	}
	if got := resultText(t, result); got != "lab__echo" {
		t.Fatalf("got %s", got)
	}
	if got := rowsOf(t, result); got != "lab__echo:ok open_lab:ok" {
		t.Fatalf("calls %s", got)
	}
	// Settled, the namespace is no longer pending, and the next prompt lists it
	// as any other.
	if len(h.sess.PendingNamespaces()) != 0 {
		t.Fatal("still pending")
	}
	h.run("return 1")
	if s := h.section(); !strings.Contains(s, "\n- lab: Lab tools") {
		t.Fatalf("section:\n%s", s)
	}
}

func TestCallToAToolThatDoesNotCome(t *testing.T) {
	var many []coding.ToolDefinition
	for _, n := range strings.Split("abcdefghijk", "") {
		many = append(many, labTool("lab__"+n))
	}
	for _, c := range []struct {
		name  string
		err   error
		tools []coding.ToolDefinition
		want  string
	}{
		{"failed", errors.New("spawn lab ENOENT"), nil, "lab failed to connect: spawn lab ENOENT"},
		{"empty", nil, nil, "lab has no tools"},
		{"other", nil, []coding.ToolDefinition{labTool("lab__echo")}, "lab has no such tool. Its tools: lab__echo"},
		{"many", nil, many, "lab has no such tool. Its tools: lab__a, lab__b, lab__c, lab__d, lab__e, lab__f, lab__g, lab__h, lab__i, lab__j, ..."},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := setup(t, coding.SessionOptions{})
			openLab(h, h.sess.RegisterPendingNamespace(lab), c.err, c.tools...)
			result := h.run(`const p = tools.lab.nope({}).catch((e) => e.message); await tools.open_lab({}); return await p;`)
			if got, want := resultText(t, result), `Tool "lab__nope" is not available: `+c.want; got != want {
				t.Fatalf("got %s\nwant %s", got, want)
			}
			if got := rowsOf(t, result); got != "lab__nope:error open_lab:ok" {
				t.Fatalf("calls %s", got)
			}
			calls := details(t, result).Calls
			i := slices.IndexFunc(calls, func(c NestedCall) bool { return c.Name == "lab__nope" })
			if got := calls[i].Error; !strings.HasPrefix(got, `Tool "lab__nope" is not available: `) {
				t.Fatalf("row error %q", got)
			}
		})
	}
}

// A call gives up after pendingWait, and a namespace that does not settle does
// not hold up a search across namespaces, which says so.
func TestPendingNamespaceThatNeverSettles(t *testing.T) {
	defer func(d time.Duration) { pendingWait = d }(pendingWait)
	pendingWait = 20 * time.Millisecond
	h := setup(t, coding.SessionOptions{})
	h.sess.RegisterPendingNamespace(lab)
	if got := resultText(t, h.run(`try { await tools.lab.echo({}) } catch (e) { return e.message }`)); got != `Tool "lab__echo" is not available: lab is still connecting after a minute` {
		t.Fatalf("got %s", got)
	}
	pendingWait = time.Hour
	if got := resultText(t, h.run(`return await api({ query: "echo" })`)); !strings.Contains(got, "// not searched, still connecting: lab; look again in a later script, or call a tool by name") {
		t.Fatalf("search:\n%s", got)
	}
}

// A lookup that names a pending namespace waits for it and sees its tools.
func TestLookupWaitsForAPendingNamespace(t *testing.T) {
	h := setup(t, coding.SessionOptions{})
	openLab(h, h.sess.RegisterPendingNamespace(lab), nil, labTool("lab__echo"))
	got := resultText(t, h.run(`
		const before = await api({ query: "lab" });
		const shown = api("lab");
		await tools.open_lab({});
		return [before.includes("still connecting: lab"), (await shown).includes("echo(")];
	`))
	if got != "[true,true]" {
		t.Fatalf("got %s", got)
	}
}

// An abort ends the wait.
func TestAbortEndsAPendingWait(t *testing.T) {
	h := setup(t, coding.SessionOptions{})
	h.sess.RegisterPendingNamespace(lab)
	ctx, cancel := context.WithCancel(context.Background())
	def := Definition(Options{Session: h.sess})
	started := make(chan struct{})
	go func() {
		<-started
		cancel()
	}()
	result, err := def.Tool.Execute(ctx, "direct", map[string]any{"code": `return await tools.lab.echo({})`}, func(r agent.AgentToolResult) {
		if len(r.Details.(Details).Calls) == 1 && r.Details.(Details).Calls[0].Status == CallRunning {
			select {
			case <-started:
			default:
				close(started)
			}
		}
	})
	if err != nil || !result.IsError {
		t.Fatalf("%v %+v", err, result)
	}
	if calls := result.Details.(Details).Calls; len(calls) != 1 || calls[0].Status != CallCancelled {
		t.Fatalf("calls %+v", calls)
	}
}

func TestWaitForSeveral(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sess := coding.NewSession(coding.SessionOptions{Model: &ai.Model{ID: "m"}, Cwd: ".", NoTools: coding.NoToolsBuiltin, NoContextFiles: true, NoSkills: true})
		first := sess.RegisterPendingNamespace(lab)
		sess.RegisterPendingNamespace(coding.ToolNamespace{Name: "never"})
		entries := sess.PendingNamespaces()
		go func() {
			time.Sleep(10 * time.Second)
			first(nil)
		}()
		start := time.Now()
		if err := waitFor(context.Background(), entries); err != nil {
			t.Fatal(err)
		}
		if waited := time.Since(start); waited != time.Minute {
			t.Fatalf("waited %s", waited)
		}
		if !isSettled(entries[0]) || isSettled(entries[1]) || !slices.Equal(names(sess), []string{"never"}) {
			t.Fatalf("pending %v", names(sess))
		}
	})
}

func names(s *coding.Session) []string {
	var out []string
	for _, p := range s.PendingNamespaces() {
		out = append(out, p.Namespace().Name)
	}
	return out
}
