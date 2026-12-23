// Captures how pi's codemode extension presents the tools in tools.json — the
// oracle behind TestPresentationMatchesPi.
//
//   node capture.mjs <pi checkout> <out.json>
//   e.g. git -C pi-upstream archive bd6ea5c9 packages/codemode packages/coding-agent/src/extensions/codemode | tar -x -C /tmp/pi
//        node capture.mjs /tmp/pi pi-bd6ea5c9.json
//
// extensions/codemode/tool.ts imports pi's settings, config and typebox, so it
// is not loaded as is: the functions from TEXT_OUTPUT_SCHEMA up to
// createCodemodeToolDefinition are cut out of it, with the setting and the path
// they read replaced, and run against pi-codemode's real sources. Node 24
// strips the TypeScript types.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

// The machine's locale must not decide the order.
const collator = new Intl.Collator("en");
String.prototype.localeCompare = function (other) {
	return collator.compare(String(this), other);
};

const [piDir, outFile] = process.argv.slice(2);
if (!piDir || !outFile) {
	console.error("usage: node capture.mjs <pi checkout> <out.json>");
	process.exit(2);
}
const toolTs = fs.readFileSync(path.join(piDir, "packages/coding-agent/src/extensions/codemode/tool.ts"), "utf8");
const start = toolTs.indexOf("const TEXT_OUTPUT_SCHEMA");
const end = toolTs.indexOf("export function createCodemodeToolDefinition(");
if (start < 0 || end < 0) throw new Error("tool.ts markers not found");
let body = toolTs.slice(start, end);
const replace = (pattern, value) => {
	if (!pattern.test(body)) throw new Error(`tool.ts: ${pattern} not found`);
	body = body.replace(pattern, value);
};
replace(/export const codemodeSchema = Type\.Object\([\s\S]*?\n\}\);\n/, "");
replace(/export type CodemodeToolInput = .*\n/, "");
replace(/export const CODEMODE_DOCS_PATH = .*\n/, 'export const CODEMODE_DOCS_PATH = "codemode.md";\n');
replace(/SETTINGS_DEFAULTS\.codemode\.mode/, '"on"');
const source = (file) => JSON.stringify(pathToFileURL(path.resolve(piDir, "packages/codemode/src", file)).href);
const harness = path.join(fs.mkdtempSync(path.join(os.tmpdir(), "codemode-capture-")), "tool-slice.ts");
fs.writeFileSync(
	harness,
	`import { describeToolOutput, toCodemodeIdentifier } from ${source("declarations.ts")};\n` +
		`import { CODEMODE_DESCRIPTION, codemodeSection } from ${source("discovery.ts")};\n` +
		`const CODEMODE_TOOL_NAME = "codemode";\n${body}\nexport { describeScripts, directCallError, prepareCodemodeLoadout };\n`,
);
const pi = await import(pathToFileURL(harness).href);

const here = path.dirname(fileURLToPath(import.meta.url));
const fixture = JSON.parse(fs.readFileSync(path.join(here, "tools.json"), "utf8"));
const byName = new Map(fixture.tools.map((tool) => [tool.name, tool]));
const exposureOf = (name) => fixture.exposures[name] ?? "direct";
// pi's getAllTools().
const infos = fixture.tools.map((tool) => ({
	...tool,
	promptGuidelines: fixture.guidelines[tool.name],
	exposure: exposureOf(tool.name),
	...(fixture.namespaces[tool.name] ? { namespace: fixture.namespaces[tool.name] } : {}),
}));

const loadouts = {};
for (const c of fixture.loadoutCases) {
	const active = new Set(c.declared);
	const loadout = {
		declared: c.declared.map((name) => byName.get(name)),
		// pi's _getCallableTools().
		callable: fixture.tools.filter((tool) => {
			const exposure = exposureOf(tool.name);
			return exposure === "codemode" || exposure === "deferred" || (exposure === "direct" && active.has(tool.name));
		}),
		registered: fixture.tools,
		getExposure: exposureOf,
	};
	const pending = (c.pending ?? []).map((name) => ({ namespace: fixture.pending[name] }));
	const changes = pi.prepareCodemodeLoadout(loadout, {
		getMode: () => c.mode,
		getListedTools: () => (c.listed ? new Set(c.listed) : undefined),
	});
	loadouts[c.name] = {
		section: pi.createCodemodeSection(infos, pending, active, c.mode, c.budget ?? 0) ?? null,
		descriptions: changes.descriptions ?? {},
		hiddenDeclarations: changes.hiddenDeclarations ?? [],
		directCallErrors: Object.fromEntries(
			fixture.callCases.map((name) => [name, pi.directCallError(name, loadout) ?? null]),
		),
	};
}
fs.writeFileSync(
	outFile,
	`${JSON.stringify({ source: "pi bd6ea5c9 extensions/codemode/tool.ts", description: pi.describeScripts(false), loadouts }, null, 2)}\n`,
);
console.log(`wrote ${outFile}`);
