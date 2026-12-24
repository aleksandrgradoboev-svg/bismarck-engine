// Captures what real pi's validateToolArguments does with JSON tool schemas and
// arguments, the oracle behind TestValidateToolArgumentsMatchesPi in package ai.
//
//   node --experimental-strip-types capture.mts <extraction> <out.json> <sha> [generated cases] [seed]
//   e.g. ... capture.mts <dir> tool-arguments-bd6ea5c9.json bd6ea5c9
//
// <extraction> holds `git archive <sha> packages/ai` from the upstream clone
// and a node_modules with the @earendil-works/pi-schema and typebox versions
// packages/ai/package.json names (npm install --ignore-scripts).
//
// The cases are every call pi's own test/validation.test.ts and
// test/validation-probes.test.ts make, tuples, and generated ones: random
// schemas of the common keywords with arguments near what they accept. Each is recorded
// as JSON text and run again from that text, so pi and the Go test start from
// the same objects; a call JSON cannot express (bigint, undefined) is left
// out. `result` is JSON.stringify of the returned arguments, `error` the
// thrown message.
import fs from "node:fs";
import { registerHooks } from "node:module";
import path from "node:path";
import { pathToFileURL } from "node:url";

const [extraction, outFile, sha, generated = "400", seedText = "1"] = process.argv.slice(2);
if (!extraction || !outFile || !sha) {
	console.error("usage: node --experimental-strip-types capture.mts <extraction> <out.json> <sha> [generated] [seed]");
	process.exit(2);
}
const url = (file: string) => pathToFileURL(path.resolve(extraction, file)).href;
const version = (name: string) =>
	JSON.parse(fs.readFileSync(path.join(extraction, "node_modules", name, "package.json"), "utf8")).version;

type Call = { schema: object; args: unknown };
const calls: Call[] = [];
const pending: Promise<unknown>[] = [];
Object.assign(globalThis, { captureCalls: calls, capturePending: pending });

const stub = (source: string) => `data:text/javascript,${encodeURIComponent(source)}`;
// Assertions always pass: the tests run only for the calls they make.
const vitest = stub(`
const anything = new Proxy(function () {}, { get: (_, key) => (key === "then" ? undefined : anything), apply: () => anything });
export const expect = Object.assign((value) => { if (typeof value === "function") try { value(); } catch {} return anything; }, { any: () => anything, stringContaining: () => anything, objectContaining: () => anything });
export const describe = (_, run) => run();
export const it = Object.assign((_, run) => { try { globalThis.capturePending.push(Promise.resolve(run()).catch(() => {})); } catch {} }, { each: (rows) => (name, run) => rows.forEach((row) => it(name, () => run(...(Array.isArray(row) ? row : [row])))) });
export const test = it;
export const expectTypeOf = () => anything;
export const vi = anything, beforeEach = () => {}, afterEach = () => {};
`);
const recording = stub(`
import * as real from ${JSON.stringify(url("packages/ai/src/utils/validation.ts"))};
export function validateToolArguments(tool, call) {
	globalThis.captureCalls.push({ schema: tool.parameters, args: call.arguments });
	return real.validateToolArguments(tool, call);
}
export const validateToolCall = real.validateToolCall;
`);
registerHooks({
	resolve(specifier, context, next) {
		if (specifier === "vitest") return { url: vitest, shortCircuit: true };
		if (specifier.endsWith("/utils/validation.ts") && context.parentURL?.includes("/test/"))
			return { url: recording, shortCircuit: true };
		return next(specifier, context);
	},
});

const { validateToolArguments } = await import(url("packages/ai/src/utils/validation.ts"));
for (const test of ["validation", "validation-probes"]) await import(url(`packages/ai/test/${test}.test.ts`));
await Promise.all(pending);

// The array keywords that address positions: tuple "items", "prefixItems" and
// "additionalItems".
const p = (array: object) => JSON.stringify({ type: "object", properties: { p: { type: "array", ...array } } });
const tuple = { items: [{ type: "number" }, { type: "string" }, { type: "boolean" }] };

const tuples: Record<string, { parameters: string; arguments: string }> = {
	"tuple/coerces-by-position": { parameters: p(tuple), arguments: '{"p":["1",2,"true","extra"]}' },
	"tuple/errors-by-position": { parameters: p(tuple), arguments: '{"p":["x",{},3]}' },
	"tuple/shorter-array": { parameters: p(tuple), arguments: '{"p":["1"]}' },
	"tuple/empty-array": { parameters: p(tuple), arguments: '{"p":[]}' },
	"tuple/boolean-positions": { parameters: p({ items: [true, false] }), arguments: '{"p":["1","2"]}' },
	"tuple/non-schema-element": {
		parameters: p({ items: [{ type: "number" }, 5], additionalItems: false }),
		arguments: '{"p":["1","x","y"]}',
	},
	"tuple/empty-items": { parameters: p({ items: [], additionalItems: false }), arguments: '{"p":[1]}' },
	"additionalItems/false": { parameters: p({ ...tuple, additionalItems: false }), arguments: '{"p":[1,"a",true,"x"]}' },
	"additionalItems/false-within-tuple": {
		parameters: p({ ...tuple, additionalItems: false }),
		arguments: '{"p":[1,"a",true]}',
	},
	"additionalItems/schema-not-coerced": {
		parameters: p({ ...tuple, additionalItems: { type: "number" } }),
		arguments: '{"p":[1,"a",true,"7",8]}',
	},
	"additionalItems/stops-at-first": {
		parameters: p({ ...tuple, additionalItems: { type: "number" } }),
		arguments: '{"p":[1,"a",true,"x","y"]}',
	},
	"additionalItems/ignored-for-single-items": {
		parameters: p({ items: { type: "number" }, additionalItems: false }),
		arguments: '{"p":[1,2]}',
	},
	"additionalItems/ignored-without-items": { parameters: p({ additionalItems: false }), arguments: '{"p":[1,2]}' },
	"order/additionalItems-before-items": {
		parameters: p({ items: [{ type: "number" }], additionalItems: { type: "number" } }),
		arguments: '{"p":["x","y"]}',
	},
	"order/max-min-prefix": {
		parameters: p({ prefixItems: [{ type: "number" }], minItems: 3, maxItems: 1 }),
		arguments: '{"p":["x","y"]}',
	},
	"prefixItems/not-coerced": {
		parameters: p({ prefixItems: [{ type: "number" }, { type: "string" }] }),
		arguments: '{"p":["1",2]}',
	},
	"prefixItems/valid": { parameters: p({ prefixItems: [{ type: "number" }, { type: "string" }] }), arguments: '{"p":[1,"a",null]}' },
	"prefixItems/items-validates-after-prefix": {
		parameters: p({ prefixItems: [{ type: "string" }], items: { type: "number" } }),
		arguments: '{"p":["a","b"]}',
	},
	"prefixItems/items-coerces-every-position": {
		parameters: p({ prefixItems: [{ type: "number" }], items: { type: "string" } }),
		arguments: '{"p":[1,2]}',
	},
	"prefixItems/items-false": { parameters: p({ prefixItems: [{ type: "number" }], items: false }), arguments: '{"p":[1,2]}' },
	"prefixItems/items-true": { parameters: p({ prefixItems: [{ type: "number" }], items: true }), arguments: '{"p":[1,"x"]}' },
	"prefixItems/non-schema-element": {
		parameters: p({ prefixItems: [5], items: { type: "number" } }),
		arguments: '{"p":["x"]}',
	},
	"prefixItems/with-tuple": {
		parameters: p({ prefixItems: [{ type: "string" }], items: [{ type: "number" }] }),
		arguments: '{"p":["1"]}',
	},
	"nested/coerces-inside-position": {
		parameters: p({ items: [{ type: "object", properties: { n: { type: "integer" } } }] }),
		arguments: '{"p":[{"n":"3"}]}',
	},
	"nested/null-as-omission": {
		parameters: p({
			items: [{ type: "object", properties: { a: { type: "string" }, b: { type: ["string", "null"] } } }, { type: "string" }],
		}),
		arguments: '{"p":[{"a":null,"b":null},null]}',
	},
	"nested/error-path": {
		parameters: p({ items: [{ type: "number" }, { type: "object", properties: { n: { type: "integer" } } }] }),
		arguments: '{"p":[1,{"n":"x"}]}',
	},
	"union/anyOf-tuple-branch": {
		parameters: JSON.stringify({
			type: "object",
			properties: { p: { anyOf: [{ type: "array", items: [{ type: "number" }] }, { type: "string" }] } },
		}),
		arguments: '{"p":["1"]}',
	},
};
for (const c of Object.values(tuples)) calls.push({ schema: JSON.parse(c.parameters), args: JSON.parse(c.arguments) });

// mulberry32
let state = Number(seedText);
function random(): number {
	state = (state + 0x6d2b79f5) | 0;
	let t = Math.imul(state ^ (state >>> 15), 1 | state);
	t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
	return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
}
const chance = (p: number) => random() < p;
const pick = <T,>(list: T[]): T => list[Math.floor(random() * list.length)] as T;
const scalars = [
	0, 1, -1, 5, 1.5, -2.5, 1e21, 42, "", "0", "1", "42", " 7 ", "3.7", "1e3", "0x10", "abc", "a", "true", "FALSE", "null", "n_x", "-", ".5", "5.", "Infinity", "😀",
	true, false, null, "undefined", "a@b.co", "2024-01-01", "12abc", "+3",
];
const keys = ["a", "b", "n_x", "1", "a/b"];
const scalarTypes = ["string", "number", "integer", "boolean", "null"];

function value(depth: number): unknown {
	const kind = random();
	if (depth <= 0 || kind < 0.6) return pick(scalars);
	if (kind < 0.8) return Array.from({ length: Math.floor(random() * 4) }, () => value(depth - 1));
	return Object.fromEntries(keys.filter(() => chance(0.4)).map((key) => [key, value(depth - 1)]));
}

function schema(depth: number): unknown {
	if (chance(0.04)) return chance(0.7);
	const kind = random();
	if (depth <= 0 || kind < 0.4) {
		const type = chance(0.12) ? [pick(scalarTypes), pick(scalarTypes), pick(["array", "object", "null"])].filter((t, i, all) => all.indexOf(t) === i) : pick(scalarTypes);
		const out: Record<string, unknown> = chance(0.95) ? { type } : {};
		if (chance(0.15)) out.minimum = pick([0, 1, 2.5]);
		if (chance(0.1)) out.maximum = pick([1, 10]);
		if (chance(0.08)) out.exclusiveMinimum = pick([0, 5]);
		if (chance(0.08)) out.multipleOf = pick([2, 0.1, 3]);
		if (chance(0.12)) out.minLength = pick([1, 2, 3]);
		if (chance(0.12)) out.maxLength = pick([1, 2, 3]);
		if (chance(0.1)) out.pattern = pick(["^a", "\\d+$", "^(?!a)", "^.$"]);
		if (chance(0.1)) out.format = pick(["email", "date", "uri", "unknown"]);
		if (chance(0.06)) out.nullable = true;
		return out;
	}
	if (kind < 0.48) return { enum: Array.from({ length: 1 + Math.floor(random() * 4) }, () => value(1)) };
	if (kind < 0.54) return { const: value(1) };
	if (kind < 0.66) {
		const out: Record<string, unknown> = { type: "array" };
		if (chance(0.8)) out.items = schema(depth - 1);
		if (chance(0.15)) out.prefixItems = [schema(depth - 1), schema(depth - 1)];
		if (chance(0.15)) out.minItems = pick([1, 2]);
		if (chance(0.15)) out.maxItems = pick([1, 2]);
		if (chance(0.15)) out.uniqueItems = true;
		if (chance(0.1)) out.contains = schema(depth - 1);
		return out;
	}
	if (kind < 0.8) {
		const keyword = pick(["anyOf", "anyOf", "oneOf", "allOf"]);
		const out: Record<string, unknown> = { [keyword]: Array.from({ length: 1 + Math.floor(random() * 3) }, () => schema(depth - 1)) };
		return chance(0.2) ? { ...(object(depth - 1) as object), ...out } : out;
	}
	if (kind < 0.84) return { not: schema(depth - 1) };
	if (kind < 0.88) return { if: schema(depth - 1), then: schema(depth - 1), else: schema(depth - 1) };
	if (kind < 0.91) return { $ref: pick(["#/$defs/node", "#/$defs/number", "#/$defs/missing", "#"]) };
	return object(depth);
}

function object(depth: number): unknown {
	const names = keys.filter(() => chance(0.5));
	const out: Record<string, unknown> = { type: "object", properties: Object.fromEntries(names.map((key) => [key, schema(depth - 1)])) };
	if (chance(0.6)) out.required = names.filter(() => chance(0.6));
	if (chance(0.3)) out.additionalProperties = chance(0.6) ? false : schema(depth - 1);
	if (chance(0.08)) out.patternProperties = { "^n_": schema(depth - 1) };
	if (chance(0.06)) out.propertyNames = { maxLength: 1 };
	if (chance(0.06)) out.minProperties = pick([1, 2]);
	if (chance(0.06)) out.maxProperties = pick([1, 2]);
	if (chance(0.05)) out.dependentRequired = { a: ["b"] };
	if (chance(0.05)) out.unevaluatedProperties = chance(0.6) ? false : schema(depth - 1);
	return out;
}

for (let i = 0; i < Number(generated); i++) {
	const root = {
		...(object(3) as object),
		$defs: {
			node: { type: "object", properties: { a: { type: "integer" }, b: { type: "array", items: { $ref: "#/$defs/node" } } } },
			number: { type: "number" },
		},
	};
	for (let j = 0; j < 2; j++) calls.push({ schema: root, args: Object.fromEntries(keys.filter(() => chance(0.7)).map((key) => [key, value(3)])) });
}

const seen = new Set<string>();
const cases: { parameters: string; arguments: string; result?: string; error?: string }[] = [];
for (const call of calls) {
	let parameters: string, args: string;
	try {
		parameters = JSON.stringify(call.schema);
		args = JSON.stringify(call.args);
	} catch {
		continue;
	}
	if (args === undefined || parameters.includes('"bigint"') || parameters.includes('"undefined"}') || seen.has(parameters + args)) continue;
	seen.add(parameters + args);
	const tool = { name: "test_tool", description: "A test tool", parameters: JSON.parse(parameters) };
	try {
		const result = validateToolArguments(tool, { type: "toolCall", id: "call_1", name: "test_tool", arguments: JSON.parse(args) });
		cases.push({ parameters, arguments: args, result: JSON.stringify(result) });
	} catch (error) {
		cases.push({ parameters, arguments: args, error: (error as Error).message });
	}
}
const source = { sha, node: process.version, "pi-schema": version("@earendil-works/pi-schema"), typebox: version("typebox") };
const lines = cases.map((c) => JSON.stringify(c)).join(",\n");
fs.writeFileSync(outFile, `{"source":${JSON.stringify(source)},\n"cases":[\n${lines}\n]}\n`);
console.log(`${cases.length} cases`);
