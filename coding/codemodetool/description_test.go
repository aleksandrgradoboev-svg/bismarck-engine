package codemodetool

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/agent"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/coding"
)

// fixture is testdata/description/tools.json, the input capture.mjs runs pi
// on.
type fixture struct {
	Tools []struct {
		Name         string          `json:"name"`
		Description  string          `json:"description"`
		Parameters   json.RawMessage `json:"parameters"`
		OutputSchema json.RawMessage `json:"outputSchema"`
	} `json:"tools"`
	Namespaces   map[string]coding.ToolNamespace `json:"namespaces"`
	Guidelines   map[string][]string             `json:"guidelines"`
	Exposures    map[string]coding.ToolExposure  `json:"exposures"`
	CallCases    []string                        `json:"callCases"`
	Pending      map[string]coding.ToolNamespace `json:"pending"`
	LoadoutCases []struct {
		Name     string   `json:"name"`
		Mode     Mode     `json:"mode"`
		Budget   int      `json:"budget"`
		Declared []string `json:"declared"`
		Listed   []string `json:"listed"`
		Pending  []string `json:"pending"`
	} `json:"loadoutCases"`
}

// oracle is testdata/description/pi-bd6ea5c9.json, written by capture.mjs.
type oracle struct {
	Description string `json:"description"`
	Loadouts    map[string]struct {
		Section            *string            `json:"section"`
		Descriptions       map[string]string  `json:"descriptions"`
		HiddenDeclarations []string           `json:"hiddenDeclarations"`
		DirectCallErrors   map[string]*string `json:"directCallErrors"`
	} `json:"loadouts"`
}

func load(t *testing.T) (fixture, oracle, map[string]agent.AgentTool) {
	t.Helper()
	var f fixture
	var o oracle
	for path, v := range map[string]any{"testdata/description/tools.json": &f, "testdata/description/pi-bd6ea5c9.json": &o} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, v); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	tools := map[string]agent.AgentTool{}
	for _, raw := range f.Tools {
		tool := agent.AgentTool{Name: raw.Name, Description: raw.Description, PromptGuidelines: f.Guidelines[raw.Name]}
		for _, s := range []struct {
			raw json.RawMessage
			dst **ai.Schema
		}{{raw.Parameters, &tool.Parameters}, {raw.OutputSchema, &tool.OutputSchema}} {
			if s.raw == nil {
				continue
			}
			var schema ai.Schema
			if err := json.Unmarshal(s.raw, &schema); err != nil {
				t.Fatal(err)
			}
			*s.dst = &schema
		}
		tools[raw.Name] = tool
	}
	return f, o, tools
}

func pick(tools map[string]agent.AgentTool, names []string) []agent.AgentTool {
	out := make([]agent.AgentTool, 0, len(names))
	for _, n := range names {
		out = append(out, tools[n])
	}
	return out
}

// TestPresentationMatchesPi compares, byte for byte, what the model sees with
// what pi gives for the same tools: the tool's description, the codemode
// section in both modes and with several budgets and pending namespaces, the
// rewritten descriptions of declared tools, the hidden declarations, and the
// errors of direct calls.
func TestPresentationMatchesPi(t *testing.T) {
	f, o, tools := load(t)
	if got := Description("codemode.md"); got != o.Description {
		t.Errorf("description:\n%s\nwant:\n%s", got, o.Description)
	}
	exposure := func(name string) coding.ToolExposure {
		if e, ok := f.Exposures[name]; ok {
			return e
		}
		return coding.ToolExposureDirect
	}
	var registered []agent.AgentTool
	for _, raw := range f.Tools {
		registered = append(registered, tools[raw.Name])
	}
	for _, c := range f.LoadoutCases {
		loadout := coding.ToolLoadout{
			Declared:   pick(tools, c.Declared),
			Registered: registered,
			Exposure:   exposure,
			Namespace: func(name string) *coding.ToolNamespace {
				if ns, ok := f.Namespaces[name]; ok {
					return &ns
				}
				return nil
			},
		}
		for _, tool := range registered {
			switch exposure(tool.Name) {
			case coding.ToolExposureCodemode, coding.ToolExposureDeferred:
				loadout.Callable = append(loadout.Callable, tool)
			case coding.ToolExposureDirect:
				if slices.Contains(c.Declared, tool.Name) {
					loadout.Callable = append(loadout.Callable, tool)
				}
			}
		}
		for _, name := range c.Pending {
			loadout.Pending = append(loadout.Pending, f.Pending[name])
		}
		var listed map[string]bool
		if c.Listed != nil {
			listed = map[string]bool{}
			for _, name := range c.Listed {
				listed[name] = true
			}
		}
		want, ok := o.Loadouts[c.Name]
		if !ok || want.Section == nil {
			t.Fatalf("%s: no oracle", c.Name)
		}
		if got := Section(loadout, c.Mode, c.Budget); got != *want.Section {
			t.Errorf("%s: section:\n--- got\n%s\n--- want\n%s", c.Name, got, *want.Section)
		}
		changes := PrepareLoadout(loadout, c.Mode, listed)
		if len(changes.Descriptions) != len(want.Descriptions) || !maps.Equal(changes.Descriptions, want.Descriptions) && len(want.Descriptions) > 0 {
			t.Errorf("%s: descriptions %q, want %q", c.Name, changes.Descriptions, want.Descriptions)
		}
		if !slices.Equal(changes.HiddenDeclarations, want.HiddenDeclarations) {
			t.Errorf("%s: hidden %v, want %v", c.Name, changes.HiddenDeclarations, want.HiddenDeclarations)
		}
		for _, name := range f.CallCases {
			wanted := ""
			if e := want.DirectCallErrors[name]; e != nil {
				wanted = *e
			}
			if got := DirectCallError(name, loadout); got != wanted {
				t.Errorf("%s: direct call of %s: %q, want %q", c.Name, name, got, wanted)
			}
		}
	}
}

func TestDescriptionWithoutDocs(t *testing.T) {
	if strings.Contains(Description(""), "does not work as described") {
		t.Fatal(Description(""))
	}
}
