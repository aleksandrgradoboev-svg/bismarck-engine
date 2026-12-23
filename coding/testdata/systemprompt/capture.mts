// Captures what real pi's system-prompt.ts builds — the oracle behind
// coding/systemprompt_golden_test.go.
//
//   node --import ../pi-src-hooks.mjs capture.mts <extraction> <out.json> <sha>
//   e.g. ... capture.mts <dir> systemprompt-bd6ea5c9.json bd6ea5c9
//
// <extraction> holds packages/ai, packages/schema, packages/telemetry and
// packages/coding-agent at <sha> (`git archive <sha> <those paths>` from the
// upstream clone); ../pi-src-hooks.mjs resolves their imports without a
// node_modules. These are src captures: where a published build differs, the
// BUILD wins.
//
// Each build case calls buildSystemPrompt, buildSystemPromptSections and (from
// e4c75a732) buildSystemPromptState on its own, recording the value or the
// message it throws; a state keeps its `sections` key only when pi sets it.
//
// The inputs are the Go port's: toolSnippets is coding.ToolSnippets and
// toolGuidelines is what NewSession collects from the default tools'
// PromptGuidelines (the Go test checks the inputs against the Go values, and
// TestToolPromptGuidelines holds those to pi's). PI_PACKAGE_DIR
// pins the documentation paths to /pkg, which the Go test passes as
// ReadmePath/DocsPath/ExamplesPath; on Windows pi resolves that to a drive path,
// which is written back as /pkg. JS objects whose key order matters
// (sections) are written as [name, value] pairs and built with
// Object.fromEntries.
import fs from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const [extraction, outFile, sha] = process.argv.slice(2);
if (!extraction || !outFile || !sha) {
	console.error("usage: node --experimental-strip-types capture.mts <extraction> <out.json> <sha>");
	process.exit(2);
}
process.env.PI_PACKAGE_DIR = "/pkg";
const load = (file: string) => import(pathToFileURL(path.join(extraction, "packages/coding-agent/src", file)).href);
const { buildSystemPrompt, buildSystemPromptSections, buildSystemPromptState, diffSystemPromptSections } =
	await load("core/system-prompt.ts");
const { getReadmePath, getDocsPath, getExamplesPath } = await load("config.ts");
const pinnedPaths: Array<[string, string]> = [
	[getReadmePath(), "/pkg/README.md"],
	[getDocsPath(), "/pkg/docs"],
	[getExamplesPath(), "/pkg/examples"],
];

const toolSnippets = {
	read: "Read file contents",
	bash: "Execute bash commands (ls, grep, find, etc.)",
	powershell: "Execute PowerShell commands",
	edit: "Make precise file edits with exact text replacement, including multiple disjoint edits in one call",
	write: "Create or overwrite files",
	grep: "Search file contents for patterns (respects .gitignore)",
	find: "Find files by glob pattern (respects .gitignore)",
	ls: "List directory contents",
	web_fetch: "Fetch a web URL and return readable text",
};
// The default tools' guidelines, keyed by name (agent-session.ts _rebuildSystemPrompt).
const defaultToolGuidelines = {
	read: ["Use read to examine files instead of cat or sed."],
	bash: ["You can inspect PI_* environment variables for current model and session details."],
	edit: [
		"Use edit for targeted changes. Batch changes to one file in a single call.",
		"Each edits[].oldText must exactly and uniquely match the original file. Keep matches short and non-overlapping; merge nearby changes without including large unchanged regions.",
	],
	write: ["Use write only for new files or complete rewrites."],
};
const demoSkill = { name: "demo", description: "d", filePath: "/proj/.pi/skills/demo/SKILL.md", disableModelInvocation: false };
const hiddenSkill = { name: "hidden", description: "no", filePath: "/proj/.pi/skills/hidden/SKILL.md", disableModelInvocation: true };
const qwen = { id: "qwen/qwen4-35b-a3b", name: "Qwen4 35B A3B", provider: "openrouter" };
const agentsFile = { path: "/proj/AGENTS.md", content: "follow the rules" };

type Pairs = Array<[string, string | null]>;
type Input = Record<string, unknown> & { sections?: Pairs };

const builds: Array<{ name: string; input: Input }> = [
	{
		name: "default-tools",
		input: {
			selectedTools: ["read", "bash", "edit", "write"],
			toolSnippets,
			toolGuidelines: defaultToolGuidelines,
			cwd: "/proj",
		},
	},
	{
		name: "custom-prompt-assembly",
		input: {
			customPrompt: "You are a custom agent.",
			appendSystemPrompt: "Appended instructions.",
			selectedTools: ["read", "bash"],
			toolSnippets,
			promptGuidelines: ["Use read to examine files instead of cat or sed."],
			cwd: "/proj",
			contextFiles: [agentsFile],
			skills: [demoSkill],
		},
	},
	{
		name: "bash-only-custom-prompt",
		input: {
			customPrompt: "You are a custom agent.",
			appendSystemPrompt: "Appended instructions.",
			selectedTools: ["bash"],
			toolSnippets,
			cwd: "/proj",
			contextFiles: [agentsFile],
			skills: [demoSkill],
		},
	},
	{
		name: "bash-only-default-prompt",
		input: {
			selectedTools: ["bash"],
			toolSnippets,
			appendSystemPrompt: "Appended instructions.",
			cwd: "/proj",
			contextFiles: [agentsFile],
			skills: [demoSkill],
		},
	},
	{
		name: "empty-tool-set",
		input: { selectedTools: [], toolSnippets, cwd: "/proj", skills: [demoSkill] },
	},
	{
		name: "rules-order-trim-dedupe",
		input: {
			selectedTools: ["edit", "read", "bash", "edit"],
			toolSnippets: { read: "Read file contents", edit: "Edit" },
			toolGuidelines: {
				read: ["  shared rule  ", "\ufeffbom rule\ufeff", ""],
				edit: ["edit rule", "shared rule"],
				bash: ["bash rule", "\u0085nel rule"],
				grep: ["unselected rule"],
			},
			promptGuidelines: ["prompt rule", "shared rule", "   ", "\u00a0nbsp rule\u2028", "Be concise in your responses"],
			cwd: "/proj",
		},
	},
	{
		name: "selected-tools-default",
		input: { toolSnippets, toolGuidelines: defaultToolGuidelines, cwd: "/proj", skills: [demoSkill, hiddenSkill] },
	},
	{
		name: "force-system-prompt",
		input: {
			forceSystemPrompt: "Exact prompt.",
			customPrompt: "ignored",
			selectedTools: ["read"],
			toolSnippets,
			sections: [["Bad Name", "never validated"]],
			cwd: "/tmp",
		},
	},
	{ name: "force-system-prompt-empty", input: { forceSystemPrompt: "", cwd: "/tmp" } },
	// system-prompt.test.ts 'preserves an exact forced prompt without sections'.
	{ name: "force-system-prompt-exact", input: { forceSystemPrompt: "exact", cwd: "/tmp" } },
	// A forced prompt is taken as given: never trimmed, and no other option adds to it.
	{
		name: "force-system-prompt-verbatim",
		input: {
			forceSystemPrompt: "  spaced\n\n",
			appendSystemPrompt: "Appended.",
			contextFiles: [agentsFile],
			skills: [demoSkill],
			sections: [["plan_mode", "Plan only."]],
			cwd: "/tmp",
		},
	},
	{
		name: "custom-sections-default-prompt",
		input: {
			selectedTools: ["read"],
			toolSnippets: { read: "Read file contents" },
			appendSystemPrompt: "Append.",
			contextFiles: [agentsFile],
			skills: [demoSkill],
			cwd: "/proj",
			sections: [
				["plan_mode", "Plan only."],
				["tools", "Overridden tools."],
				["empty", ""],
				["cwd", "custom cwd"],
				["skills", "Custom skills."],
				["z-9_x", "last"],
			],
		},
	},
	{
		name: "custom-sections-custom-prompt",
		input: {
			customPrompt: "You are Exact.",
			selectedTools: [],
			cwd: "/tmp",
			sections: [
				["tools", "T"],
				["rules", "R"],
				["docs", ""],
			],
		},
	},
	{ name: "invalid-section-uppercase", input: { cwd: "/tmp", sections: [["plan", "x"], ["Plan", "y"]] } },
	{ name: "invalid-section-preamble", input: { cwd: "/tmp", sections: [["preamble", "x"]] } },
	{ name: "invalid-section-js-key-order", input: { cwd: "/tmp", sections: [["bad name", "x"], ["7", "y"]] } },
	{ name: "invalid-section-empty-name", input: { cwd: "/tmp", sections: [["", "x"]] } },
	{ name: "invalid-section-empty-content", input: { cwd: "/tmp", sections: [["Bad", ""]] } },
	{ name: "skills-hidden-only", input: { selectedTools: ["read"], toolSnippets, cwd: "/proj", skills: [hiddenSkill] } },
	// system-prompt.test.ts 'names the model before the working directory, also
	// with a custom prompt' (upstream 9a71cb569).
	{
		name: "model-default-prompt",
		input: { selectedTools: ["read"], toolSnippets, model: qwen, cwd: "/proj", contextFiles: [agentsFile], skills: [demoSkill] },
	},
	{
		name: "model-named-by-its-id",
		input: { customPrompt: "You are Exact.", selectedTools: [], model: { ...qwen, name: qwen.id }, cwd: "/tmp" },
	},
	{
		name: "model-section-overridden",
		input: { customPrompt: "You are Exact.", selectedTools: [], model: qwen, cwd: "/tmp", sections: [["model", "Custom model."]] },
	},
	{ name: "model-forced-prompt", input: { forceSystemPrompt: "Exact prompt.", model: qwen, cwd: "/tmp" } },
	{ name: "empty-custom-prompt", input: { customPrompt: "", selectedTools: [], cwd: "/proj" } },
	{
		name: "windows-cwd-and-context-files",
		input: {
			selectedTools: ["bash", "powershell"],
			toolSnippets,
			cwd: "C:\\Users\\me\\proj",
			contextFiles: [agentsFile, { path: "C:\\Users\\me\\proj\\sub\\AGENTS.md", content: "nested\n" }],
		},
	},
];

const objectPrototypeNames = Object.getOwnPropertyNames(Object.prototype);
const diffs: Array<{ name: string; previous: Pairs; current: Pairs }> = [
	{ name: "patch-in-js-key-order", previous: [["b", "1"], ["10", "x"], ["a", "2"]], current: [["a", "2"], ["c", "3"]] },
	{ name: "unchanged", previous: [["a", "1"]], current: [["a", "1"]] },
	{ name: "previous-null-values", previous: [["a", null], ["b", null]], current: [["a", "x"]] },
	{ name: "current-null-value", previous: [["a", "1"]], current: [["a", null], ["b", null]] },
	{
		name: "object-prototype-names-are-never-removed",
		previous: [["constructor", "c"], ["toString", "t"], ["__proto__", "p"], ["hasOwnProperty", "h"], ["kept", "k"]],
		current: [],
	},
	{
		// Every name Object.prototype carries, as this node reports them.
		name: "every-object-prototype-name-is-never-removed",
		previous: [...objectPrototypeNames.map((name): [string, string] => [name, name]), ["plain", "x"]],
		current: [],
	},
	{ name: "object-prototype-name-added", previous: [], current: [["constructor", "c"], ["valueOf", "v"]] },
	{ name: "proto-key-never-patched", previous: [], current: [["__proto__", "p"], ["a", "1"]] },
];

const entries = (object: Record<string, string | null> | undefined) => (object ? Object.entries(object) : null);
const toOptions = (input: Input) => {
	const { sections, ...rest } = input;
	return sections ? { ...rest, sections: Object.fromEntries(sections) } : rest;
};

// attempt returns { [key]: value } or { [key + "Error"]: message }.
const attempt = (key: string, build: () => unknown) => {
	try {
		return { [key]: build() };
	} catch (error) {
		return { [`${key}Error`]: (error as Error).message };
	}
};

const out = {
	sha,
	objectPrototypeNames,
	builds: builds.map(({ name, input }) => ({
		name,
		input,
		...attempt("prompt", () => buildSystemPrompt(toOptions(input))),
		...attempt("sections", () => entries(buildSystemPromptSections(toOptions(input)))),
		...attempt("state", () => {
			const { content, sections, ...rest } = buildSystemPromptState(toOptions(input));
			if (Object.keys(rest).length > 0) throw new Error(`unexpected state keys ${Object.keys(rest)}`);
			return { content, ...(sections === undefined ? {} : { sections: entries(sections) }) };
		}),
	})),
	diffs: diffs.map(({ name, previous, current }) => ({
		name,
		previous,
		current,
		patch: entries(diffSystemPromptSections(Object.fromEntries(previous), Object.fromEntries(current))),
	})),
};
const pinPaths = (_key: string, value: unknown) =>
	typeof value === "string" ? pinnedPaths.reduce((text, [from, to]) => text.replaceAll(from, to), value) : value;
fs.writeFileSync(outFile, `${JSON.stringify(out, pinPaths, "\t")}\n`);
