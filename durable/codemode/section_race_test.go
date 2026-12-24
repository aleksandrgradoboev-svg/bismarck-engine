package codemode

import (
	"sync"
	"testing"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/durable/harness"
)

// Several conversations write their sections at once. A collate.Collator keeps
// buffers between comparisons, so a shared one is a data race and can order
// the namespaces wrong.
func TestSectionsAreWrittenConcurrently(t *testing.T) {
	var tools []*harness.ToolRegistration
	var namespaces []Namespace
	for _, name := range []string{"zeta", "Alpha", "émile", "beta", "Émile2", "gamma"} {
		namespaces = append(namespaces, Namespace{Name: name, Prefix: "mcp__" + name})
		tools = append(tools, describeTool("mcp__"+name+"__run", "Run."))
	}
	want, _ := section(tools, namespaces, 3000)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				if got, _ := section(tools, namespaces, 3000); got != want {
					t.Errorf("got:\n%s\nwant:\n%s", got, want)
					return
				}
			}
		})
	}
	wg.Wait()
}
