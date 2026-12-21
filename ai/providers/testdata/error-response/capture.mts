// Captures how real pi's SDK adapters report HTTP error responses to
// onResponse (upstream 8a57d42a, #12376) — the oracle behind
// TestErrorResponsesReachOnResponseLikePi in this package.
//
//   node --experimental-strip-types capture.mts <extraction> <out.json> <sha>
//   e.g. ... capture.mts <dir> error-response-bd6ea5c9.json bd6ea5c9
//
// <extraction> holds `git archive <sha> packages/ai package-lock.json` from the
// upstream clone, plus a node_modules at its root resolving pi-ai's
// dependencies: the npm build of the same version's (`npm install
// @earendil-works/pi-ai@<version> --ignore-scripts` in an empty directory).
// The script refuses to write unless each SDK it runs (@anthropic-ai/sdk,
// openai, @google/genai) is the version AND integrity the sha's
// package-lock.json locks at node_modules/<name>.
//
// This oracle is narrow on purpose: at bd6ea5c9 pi locks openai 7.59.0, whose
// stream reading differs from the 7.19.0 the openai-stream capture holds, so
// that capture stays where it is and the rows it held about error responses
// (http-400, http-400-on-response-throws, custom-fetch-null-body-500) are
// answered here, where no body is streamed.
//
// Each row is served by a loopback node:http server (or, for customNullBody,
// a custom fetch answering `new Response(null, { status })`) and records the
// requests the server got, every onResponse call (its status, the value of
// each header the server set, and how many headers the record holds), the
// type of every pushed event, and the final stopReason and errorMessage.
import fs from "node:fs";
import http from "node:http";
import path from "node:path";
import { pathToFileURL } from "node:url";

const [extraction, outFile, sha] = process.argv.slice(2);
if (!extraction || !outFile || !sha) {
	console.error("usage: node --experimental-strip-types capture.mts <extraction> <out.json> <sha>");
	process.exit(2);
}
const src = path.join(extraction, "packages/ai/src");
const load = (file: string) => import(pathToFileURL(path.join(src, file)).href);

// The SDKs must be the ones the sha locks.
const lock = JSON.parse(fs.readFileSync(path.join(extraction, "package-lock.json"), "utf8")).packages;
const installed = JSON.parse(fs.readFileSync(path.join(extraction, "node_modules/.package-lock.json"), "utf8")).packages;
const sdks: Record<string, { version: string; integrity: string }> = {};
for (const name of ["@anthropic-ai/sdk", "openai", "@google/genai"]) {
	const key = `node_modules/${name}`;
	const want = lock[key];
	const got = installed[key];
	if (!want || !got || want.version !== got.version || want.integrity !== got.integrity) {
		throw new Error(`${name}: installed ${got?.version} ${got?.integrity}, locked ${want?.version} ${want?.integrity}`);
	}
	// It must also be what pi-ai's src resolves: no copy nearer to it, under packages/ai.
	for (const nearer of ["packages/ai/src/node_modules", "packages/ai/node_modules", "packages/node_modules"]) {
		if (fs.existsSync(path.join(extraction, nearer, name))) throw new Error(`${name} has a nearer copy in ${nearer}`);
	}
	sdks[name] = { version: got.version, integrity: got.integrity };
}

const { stream: streamCompletions } = await load("api/openai-completions.ts");
const { stream: streamResponses } = await load("api/openai-responses.ts");
const { stream: streamAnthropic } = await load("api/anthropic-messages.ts");
const { stream: streamGoogle } = await load("api/google-generative-ai.ts");
const { normalizeContext } = await load("utils/transcript.ts");

const context = normalizeContext({ messages: [{ role: "user", content: "hi", timestamp: 0 }] });

const adapters: Record<string, { api: string; stream: (model: any, options: any) => any }> = {
	completions: { api: "openai-completions", stream: (m, o) => streamCompletions(m, context, o) },
	responses: { api: "openai-responses", stream: (m, o) => streamResponses(m, context, o) },
	anthropic: { api: "anthropic-messages", stream: (m, o) => streamAnthropic(m, context, o) },
	google: { api: "google-generative-ai", stream: (m, o) => streamGoogle(m, context, o) },
};

type Row = {
	name: string;
	status: number;
	headers: Record<string, string>;
	body: string;
	maxRetries?: number;
	onResponseThrows?: boolean;
	customNullBody?: boolean;
};

const json = { "content-type": "application/json" };
const rows: Row[] = [
	{
		name: "http-400",
		status: 400,
		headers: { ...json, "x-request-id": "req-400" },
		body: JSON.stringify({ error: { message: "bad request", type: "invalid_request_error" } }),
	},
	{
		name: "http-400-on-response-throws",
		status: 400,
		headers: { ...json, "x-request-id": "req-400" },
		body: JSON.stringify({ error: { message: "bad request", type: "invalid_request_error" } }),
		onResponseThrows: true,
	},
	// pi's provider-error-response.test.ts: each failed attempt is reported.
	{
		name: "http-429-retried",
		status: 429,
		headers: { ...json, "retry-after": "0", "x-request-id": "req-1" },
		body: JSON.stringify({ error: { message: "rate limited", type: "rate_limit_error", code: 429 } }),
		maxRetries: 1,
	},
	{
		name: "http-429-retried-on-response-throws",
		status: 429,
		headers: { ...json, "retry-after": "0", "x-request-id": "req-1" },
		body: JSON.stringify({ error: { message: "rate limited", type: "rate_limit_error", code: 429 } }),
		maxRetries: 1,
		onResponseThrows: true,
	},
	{ name: "custom-fetch-null-body-500", status: 500, headers: {}, body: "", customNullBody: true },
];

type Run = {
	adapter: string;
	row: string;
	requests: number;
	onResponse: { status: number; headers: Record<string, string | null>; headerCount: number }[];
	events: string[];
	stopReason: string;
	errorMessage: string | null;
};

async function runOne(adapterName: string, row: Row): Promise<Run> {
	let requests = 0;
	const server = http.createServer((req, res) => {
		requests++;
		req.resume();
		req.on("end", () => {
			res.writeHead(row.status, row.headers);
			res.end(row.body);
		});
	});
	await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
	const address = server.address();
	if (!address || typeof address === "string") throw new Error("no TCP address");
	const adapter = adapters[adapterName];
	const model = {
		id: "test-model",
		name: "Test Model",
		api: adapter.api,
		provider: "test",
		baseUrl: `http://127.0.0.1:${address.port}`,
		reasoning: false,
		input: ["text"],
		cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
		contextWindow: 1000,
		maxTokens: 100,
	};
	const onResponse: Run["onResponse"] = [];
	const options: Record<string, unknown> = {
		apiKey: "test-key",
		maxRetries: row.maxRetries ?? 0,
		onResponse: (response: { status: number; headers: Record<string, string> }) => {
			const headers: Record<string, string | null> = {};
			for (const name of Object.keys(row.headers)) headers[name] = response.headers[name] ?? null;
			onResponse.push({ status: response.status, headers, headerCount: Object.keys(response.headers).length });
			if (row.onResponseThrows) throw new Error("response veto");
		},
	};
	if (row.customNullBody) {
		options.fetch = async () => {
			requests++;
			return new Response(null, { status: row.status });
		};
	}
	const events: string[] = [];
	const stream = adapter.stream(model, options);
	for await (const event of stream) events.push(event.type);
	const result = await stream.result();
	await new Promise<void>((resolve) => server.close(() => resolve()));
	return {
		adapter: adapterName,
		row: row.name,
		requests,
		onResponse,
		events,
		stopReason: result.stopReason,
		errorMessage: result.errorMessage ?? null,
	};
}

const runs: Run[] = [];
for (const row of rows) {
	for (const adapter of Object.keys(adapters)) runs.push(await runOne(adapter, row));
}

const out = { sha, node: process.version, sdks, rows, runs };
fs.writeFileSync(outFile, `${JSON.stringify(out, null, "\t")}\n`);
console.log(`captured ${runs.length} runs at ${sha} -> ${outFile}`);
