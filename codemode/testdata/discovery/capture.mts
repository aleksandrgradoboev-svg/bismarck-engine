// Records what pi's discovery and ranking answer for cases.json, for
// discovery_pi_test.go:
//
//   git -C <pi> archive bd6ea5c9 packages/codemode | tar -x -C <dir>
//   node capture.mts <dir> > pi-bd6ea5c9.json
//
// pi declares a titled type once per answer when its uses are one object, as the
// MCP result types are; cases.json cannot say so, so equal titled schemas are
// made one object here.
import fs from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

// The order of namespaces must not depend on the locale of this machine.
const collator = new Intl.Collator("en");
String.prototype.localeCompare = function (that: string) {
	return collator.compare(String(this), that);
};

const src = path.resolve(process.argv[2], "packages/codemode/src");
const load = (file: string) => import(pathToFileURL(path.join(src, file)).href);
const discovery = await load("discovery.ts");
const ranking = await load("ranking.ts");
const declarations = await load("declarations.ts");
const names = await load("names.ts");

const titled = new Map<string, object>();
const cases = JSON.parse(fs.readFileSync(new URL("cases.json", import.meta.url), "utf8"), (_key, value) => {
	if (typeof value !== "object" || value === null || typeof value.title !== "string") return value;
	const text = JSON.stringify(value);
	if (!titled.has(text)) titled.set(text, value);
	return titled.get(text);
});
const big = cases.catalogs.big;
for (let index = 0; index < 120; index++) {
	big.tools.push({
		name: `${index % 2 ? "big" : "mixed"}__tool_${index}`,
		namespace: index % 2 ? "big" : "mixed",
		description: `Tool number ${index} does a thing. It has a long description of what exactly it does.`,
		inputSchema: { type: "object", properties: { id: { type: "string", description: "x".repeat(130) } } },
	});
}
big.tools.push({ name: "stray", namespace: "mixed", description: "Not under the prefix." });

const answer = (run: () => unknown) => {
	try {
		return { value: run() ?? null };
	} catch (error) {
		return { error: (error as Error).message };
	}
};
const out = {
	description: discovery.CODEMODE_DESCRIPTION,
	tokens: cases.tokens.map((text: string) => ranking.tokenize(text)),
	searchTexts: cases.catalogs.main.tools.map((tool: object) => ranking.toolSearchText(tool)),
	outputs: cases.outputs.map((schema: unknown) => declarations.describeToolOutput("a-tool", schema) ?? null),
	answers: cases.calls.map(({ catalog, global, args }: { catalog: string; global: string; args: unknown[] }) => ({
		...answer(() => discovery.discover(cases.catalogs[catalog], global, args)),
		named: discovery.namedNamespaces(cases.catalogs[catalog], global, args).map((n: { name: string }) => n.name),
	})),
	sections: cases.sections.map(({ catalog, budget, inline }: { catalog: string; budget: number; inline: string[] }) =>
		discovery.codemodeSection(cases.catalogs[catalog], budget, new Set(inline)) ?? "",
	),
	offered: Object.values(cases.catalogs).map(({ tools }: any) => discovery.offeredToolsLine(tools) ?? ""),
	pendingNamespaces: cases.pendingNames.map((name: string) => names.pendingNamespaceOf(name, cases.pendingNamespaces) ?? null),
};
process.stdout.write(`${JSON.stringify(out, null, "\t")}\n`);
