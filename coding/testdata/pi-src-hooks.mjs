// Import hooks that run pi's TypeScript sources straight from a `git archive`,
// with no node_modules: pass them to node before a capture script.
//
//   node --import ./pi-src-hooks.mjs capture.mts <extraction> ...
//
// A workspace package resolves to its src in the extraction (the script's first
// argument). The third-party packages the prompt modules import but the
// captures never call are replaced by functions that throw, so a capture that
// starts to depend on one fails instead of recording the stub's result.
import fs from "node:fs";
import { registerHooks } from "node:module";
import path from "node:path";
import { pathToFileURL } from "node:url";

const extraction = path.resolve(process.argv[2] ?? ".");
const WORKSPACE = {
	"@earendil-works/pi-ai": "packages/ai/src",
	"@earendil-works/pi-agent-core": "packages/agent/src",
	"@earendil-works/pi-schema": "packages/schema/src",
	"@earendil-works/pi-telemetry": "packages/telemetry/src",
};
const UNUSED = {
	ignore: ["default"],
	yaml: ["parse"],
	"cross-spawn": ["default"],
	"partial-json": ["parse"],
};

registerHooks({
	resolve(specifier, context, nextResolve) {
		if (Object.hasOwn(UNUSED, specifier)) {
			const lines = UNUSED[specifier].map((name) => {
				const body = `() => { throw new Error(${JSON.stringify(`${specifier} is not available to this capture`)}); }`;
				return name === "default" ? `export default ${body};` : `export const ${name} = ${body};`;
			});
			return { url: `data:text/javascript,${encodeURIComponent(lines.join("\n"))}`, shortCircuit: true };
		}
		const name = Object.keys(WORKSPACE).find((n) => specifier === n || specifier.startsWith(`${n}/`));
		if (!name) return nextResolve(specifier, context);
		const base = path.join(extraction, WORKSPACE[name], specifier.slice(name.length));
		const file = [`${base}.ts`, path.join(base, "index.ts")].find((candidate) => fs.existsSync(candidate));
		if (!file) throw new Error(`${specifier}: no source under ${base}`);
		return { url: pathToFileURL(file).href, shortCircuit: true };
	},
});
