// Package codemodetool is pi's codemode tool (coding-agent
// src/extensions/codemode at v1.10.0): the model writes JavaScript that calls
// other tools, run in the codemode sandbox. This file is the model-facing
// side — the tool's description, the prompt section that lists what scripts can
// call, and the loadout hook that presents the loadout while the tool is
// active.
//
// Not ported: the models.* globals (no model registry with classifiers or
// image generation in the engine), the worker limits (no workers here) and the
// TUI renderer.
package codemodetool

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/agent"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/codemode"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/coding"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// ToolName is the tool's name (pi CODEMODE_TOOL_NAME).
const ToolName = "codemode"

// Mode is how the tool presents tools that are both declared and callable from
// scripts (pi CodemodeMode, the codemode.mode setting).
type Mode string

const (
	// ModeOn: the descriptions of those that do not resolve to their text say
	// how scripts call them, and the codemode section lists only the callable
	// tools without direct exposure. The default.
	ModeOn Mode = "on"
	// ModeOnly: requests leave out the declarations of active direct tools, and
	// the codemode section lists them, whatever the budget.
	ModeOnly Mode = "only"
)

// DefaultInlineBudget is the default token budget for tool declarations in the
// codemode section (pi's codemode.inlineBudget default): none, so the section
// names the tools and scripts look them up with api().
const DefaultInlineBudget = 0

// textOutputSchema is what a tool without an output schema resolves to.
var textOutputSchema = json.RawMessage(`{"type":"string"}`)

// Snippet and Guidelines are the tool's system prompt contribution (pi
// codemodeToolSystemPromptContribution).
const Snippet = "Run JavaScript that calls other tools"

// Guidelines are the tool's prompt guidelines.
var Guidelines = []string{
	"Use codemode to batch independent tool calls (Promise.allSettled), chain them, or filter large output, instead of many separate calls.",
}

// Description is the tool's description (pi describeScripts, without the line
// about models.*). It names no tool, so it stays the same whatever tools there
// are; the codemode section lists them. docsPath, when set, is a file with a
// reference for scripts that the model can read.
func Description(docsPath string) string {
	if docsPath == "" {
		return codemode.CodemodeDescription
	}
	return codemode.CodemodeDescription + "\nWhen a script does not work as described: " + docsPath + "."
}

func schemaJSON(schema *ai.Schema) json.RawMessage {
	if schema == nil {
		return nil
	}
	raw, err := json.Marshal(schema)
	if err != nil {
		return nil
	}
	return raw
}

// Declaration is what a script sees of a tool: its description followed by its
// prompt guidelines, which the system prompt only has for declared tools.
// Tools without an output schema resolve to their text output (pi
// toCodemodeDeclaration).
func Declaration(tool agent.AgentTool, guidelines []string) codemode.Tool {
	var bullets []string
	for _, g := range guidelines {
		if g = jstext.Trim(g); g != "" {
			bullets = append(bullets, "- "+g)
		}
	}
	description := tool.Description
	if len(bullets) > 0 {
		description = jstext.Trim(tool.Description) + "\n\n" + strings.Join(bullets, "\n")
	}
	output := schemaJSON(tool.OutputSchema)
	if output == nil {
		output = textOutputSchema
	}
	return codemode.Tool{Name: tool.Name, Description: description, InputSchema: schemaJSON(tool.Parameters), OutputSchema: output}
}

// callableTools are the tools a script may call: every given tool except the
// codemode tool itself (pi getCodemodeCallableTools).
func callableTools(tools []agent.AgentTool) []agent.AgentTool {
	return slices.DeleteFunc(slices.Clone(tools), func(t agent.AgentTool) bool { return t.Name == ToolName })
}

// discoveryTool is a tool as the discovery catalog has it.
func discoveryTool(tool agent.AgentTool, namespace *coding.ToolNamespace) codemode.DiscoveryTool {
	d := Declaration(tool, tool.PromptGuidelines)
	entry := codemode.DiscoveryTool{Name: d.Name, Description: d.Description, InputSchema: d.InputSchema, OutputSchema: d.OutputSchema}
	if namespace != nil {
		entry.Namespace = namespace.Name
	}
	return entry
}

func discoveryNamespace(n coding.ToolNamespace) codemode.DiscoveryNamespace {
	return codemode.DiscoveryNamespace{Name: n.Name, Description: n.Description, Instructions: n.Instructions, Aliases: n.Aliases}
}

// namespaceList are a catalog's namespaces by name, in the order they were
// first added.
type namespaceList struct {
	list  []codemode.DiscoveryNamespace
	index map[string]int
}

// add adds namespace, or replaces the one of its name in place when replace is
// set.
func (l *namespaceList) add(namespace codemode.DiscoveryNamespace, replace bool) {
	if l.index == nil {
		l.index = map[string]int{}
	}
	i, ok := l.index[namespace.Name]
	if !ok {
		l.index[namespace.Name] = len(l.list)
		l.list = append(l.list, namespace)
	} else if replace {
		l.list[i] = namespace
	}
}

// addPending marks the namespace as pending, adding it when it is not there.
func (l *namespaceList) addPending(namespace coding.ToolNamespace) {
	l.add(discoveryNamespace(namespace), false)
	l.list[l.index[namespace.Name]].Pending = true
}

// Section is the codemode prompt section (pi createCodemodeSection): the
// namespaces of the tools scripts can call, one line each, and the names of the
// other tools, with declarations within budget (estimated tokens). It lists the
// tools without direct exposure; with ModeOnly also the active direct tools,
// with their declarations whatever the budget, since requests leave those out.
// Deferred tools are not named, but their namespaces are listed. Listed tools
// carry their prompt guidelines, which the system prompt only has for declared
// tools. Listing by exposure, not by the active set, keeps the section unchanged
// when tool_search loads a tool. Pending namespaces are listed too, as
// connecting while none of their tools are listed. Empty means no section.
func Section(loadout coding.ToolLoadout, mode Mode, budget int) string {
	active := map[string]bool{}
	for _, t := range loadout.Declared {
		active[t.Name] = true
	}
	var catalog codemode.DiscoveryCatalog
	var namespaces namespaceList
	inline := map[string]bool{}
	for _, t := range loadout.Registered {
		exposure := loadout.Exposure(t.Name)
		hidden := mode == ModeOnly && exposure == coding.ToolExposureDirect && active[t.Name]
		if exposure != coding.ToolExposureCodemode && exposure != coding.ToolExposureDeferred && !hidden {
			continue
		}
		namespace := loadout.Namespace(t.Name)
		if namespace != nil {
			namespaces.add(discoveryNamespace(*namespace), true)
		}
		if hidden {
			inline[t.Name] = true
		}
		if exposure != coding.ToolExposureDeferred {
			catalog.Tools = append(catalog.Tools, discoveryTool(t, namespace))
		}
	}
	for _, namespace := range loadout.Pending {
		namespaces.addPending(namespace)
	}
	catalog.Namespaces = namespaces.list
	return codemode.CodemodeSection(catalog, budget, inline)
}

// describeScriptCall is a declared tool's description followed by how scripts
// call it and what the call resolves to; ok is false for a tool that resolves
// to its text, which the codemode tool's description says is the default. The
// arguments are the tool's declared parameters, so they are not repeated.
func describeScriptCall(tool agent.AgentTool) (description string, ok bool) {
	output, ok := codemode.DescribeToolOutput(tool.Name, Declaration(tool, nil).OutputSchema)
	if !ok {
		return "", false
	}
	return jstext.Trim(tool.Description) + "\n\nCodemode: `tools." + codemode.Identifier(tool.Name) + "(args)` resolves to " + output + ".", true
}

// LoadoutOptions configure how the tool presents the loadout.
type LoadoutOptions struct {
	// Mode returns the presentation mode; nil or "" means ModeOn.
	Mode func() Mode
	// InlineBudget returns the token budget for tool declarations in the
	// codemode section; nil, a nil result or a negative one means
	// DefaultInlineBudget.
	InlineBudget func() *int
}

func (o LoadoutOptions) mode() Mode {
	if o.Mode != nil && o.Mode() == ModeOnly {
		return ModeOnly
	}
	return ModeOn
}

func (o LoadoutOptions) inlineBudget() int {
	if o.InlineBudget != nil {
		if b := o.InlineBudget(); b != nil && *b >= 0 {
			return *b
		}
	}
	return DefaultInlineBudget
}

// PrepareLoadout presents the loadout while the codemode tool is active (pi
// prepareCodemodeLoadout):
//   - ModeOn: the descriptions of the declared tools scripts can call that do
//     not resolve to their text say how scripts call them and what the call
//     resolves to.
//   - ModeOnly: requests leave out the declarations of active direct tools that
//     the last codemode section lists. listed are those; nil means every one. A
//     direct tool activated since — by a server that connected meanwhile, or
//     during a run — stays declared until a section lists it.
func PrepareLoadout(loadout coding.ToolLoadout, mode Mode, listed map[string]bool) coding.ToolLoadoutChanges {
	callable := map[string]bool{}
	for _, t := range callableTools(loadout.Callable) {
		callable[t.Name] = true
	}
	var changes coding.ToolLoadoutChanges
	for _, t := range loadout.Declared {
		if !callable[t.Name] {
			continue
		}
		if mode == ModeOnly {
			if loadout.Exposure(t.Name) == coding.ToolExposureDirect && (listed == nil || listed[t.Name]) {
				changes.HiddenDeclarations = append(changes.HiddenDeclarations, t.Name)
			}
			continue
		}
		if description, ok := describeScriptCall(t); ok {
			if changes.Descriptions == nil {
				changes.Descriptions = map[string]string{}
			}
			changes.Descriptions[t.Name] = description
		}
	}
	return changes
}

// DirectCallError is what the model's direct call of a tool only scripts reach
// gets: models make it, since the codemode section names those tools, and "Tool
// X not found" leaves them retrying blind. An active tool is left out: in a
// sequential batch, a call after the one that activated it (tool_search) misses
// it, and the next turn has it.
func DirectCallError(name string, loadout coding.ToolLoadout) string {
	named := func(t agent.AgentTool) bool { return t.Name == name }
	if slices.ContainsFunc(loadout.Declared, named) || !slices.ContainsFunc(loadout.Callable, named) {
		return ""
	}
	return "Tool " + name + " is not available as a direct tool call: call it from a " + ToolName + " script, as `await tools." + codemode.Identifier(name) + "(args)`"
}
