// Captures how real pi classifies provider error text — the oracle behind
// TestIsRetryableAssistantErrorMatchesPi and TestProviderErrorPatternSourcesMatchPi
// in package ai.
//
//   node --experimental-strip-types capture.mts <extraction> <out.json> <sha>
//   e.g. ... capture.mts <dir> classify-bd6ea5c9.json bd6ea5c9
//
// <extraction> holds packages/ai at <sha> (`git archive <sha> packages/ai` from
// the upstream clone). No node_modules is needed: utils/retry.ts has only a
// type import, which --experimental-strip-types erases, and fauxAssistantMessage
// is rebuilt below. classify-bd6ea5c9.json was captured from src at bd6ea5c9
// (v1.10.0 and after; calibrated first: this script before its new rows, run at
// 59ca40cf, reproduced the previous capture byte for byte); the last commit to
// change utils/retry.ts is e456b5e5.
//
// Every row records three answers: isRetryableAssistantError on the message
// retry.test.ts would build (fauxAssistantMessage), and RegExp.prototype.test of
// the two module-private patterns it consults. Those constants are read by
// evaluating retry.ts's own text with an export appended, not a copy.
//
// The rows are pi's own retry.test.ts literals, the stop-reason guard, one row
// per pattern alternative that only that alternative matches (checked below:
// the capture fails if deleting any alternative would leave every row's answer
// unchanged), and the inputs where a JavaScript RegExp without the "u" flag
// and Go's RE2 disagree: "." never matches \r, U+2028 or U+2029, and an astral
// character is two UTF-16 code units a single "." cannot span; "i" folds ASCII
// letters only, so U+212A KELVIN SIGN is not "k" and U+017F LONG S is not "s";
// "\S" excludes \v, U+00A0, U+FEFF and the Unicode spaces, which RE2's takes;
// and the lookarounds around the status codes, which RE2 lacks.
import fs from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const [extraction, outFile, sha] = process.argv.slice(2);
if (!extraction || !outFile || !sha) {
	console.error("usage: node --experimental-strip-types capture.mts <extraction> <out.json> <sha>");
	process.exit(2);
}
const src = path.join(extraction, "packages/ai/src");
const load = (file: string) => import(pathToFileURL(path.join(src, file)).href);
// fauxAssistantMessage (providers/faux.ts) is rebuilt here instead of imported:
// faux.ts pulls models.ts and with it every provider SDK, while
// isRetryableAssistantError reads only stopReason and errorMessage. The shape
// below is faux.ts's at v1.2.0 for those fields.
const fauxAssistantMessage = (
	content: string,
	options: { stopReason?: string; errorMessage?: string } = {},
) => ({
	role: "assistant",
	content: content === "" ? [] : [{ type: "text", text: content }],
	stopReason: options.stopReason ?? "stop",
	...(options.errorMessage === undefined ? {} : { errorMessage: options.errorMessage }),
	timestamp: 0,
});
const { isRetryableAssistantError } = await load("utils/retry.ts");

const retryTs = path.join(src, "utils/retry.ts");
const patternsModule = path.join(src, "utils/.retry-patterns.tmp.mts");
fs.writeFileSync(
	patternsModule,
	fs.readFileSync(retryTs, "utf8") +
		"\nexport { NON_RETRYABLE_PROVIDER_LIMIT_ERROR_PATTERN, RETRYABLE_PROVIDER_ERROR_PATTERN };\n",
);
let limitPattern: RegExp;
let retryablePattern: RegExp;
try {
	({
		NON_RETRYABLE_PROVIDER_LIMIT_ERROR_PATTERN: limitPattern,
		RETRYABLE_PROVIDER_ERROR_PATTERN: retryablePattern,
	} = await import(pathToFileURL(patternsModule).href));
} finally {
	fs.rmSync(patternsModule);
}

type Row = { covers: string; stopReason?: string; errorMessage?: string; content?: string };
const error = (covers: string, errorMessage: string): Row => ({ covers, stopReason: "error", errorMessage });

// retry.test.ts constants at the sha.
const openAIExplicitRetryMessage =
	"An error occurred while processing your request. You can retry your request, or contact us through our help center at help.openai.com if the error persists. Please include the request ID req_******** in your message.";
const bedrockExplicitRetryMessage =
	'{"message":"The system encountered an unexpected error during processing. Try your request again."}';
const nvidiaNIMResourceExhaustedMessage = "ResourceExhausted: Worker local total request limit reached (288/48)";
const bunFetchSocketClosedMessage =
	"The socket connection was closed unexpectedly. For more information, pass `verbose: true` in the second argument to fetch()";
const openAIResponsesEarlyEofMessage = "OpenAI Responses stream ended before a terminal response event";
const wrappedDnsLookupError =
	"The pending stream has been canceled (caused by: getaddrinfo ENOTFOUND bedrock-runtime.us-east-1.amazonaws.com)";
const chatGPTUsageLimitMessage =
	'OpenAI API error (429): {"code":"subscription_sharing_usage_limit_exceeded","message":"Usage limit reached."}';
const chatGPTWorkspaceLimitMessage =
	'OpenAI API error (429): {"code":"subscription_sharing_workplace_individual_usage_limit_exceeded","message":"Usage limit reached."}';
// cp is the character with that code point, spelled out so no tool on the way
// to this file can decode an escape.
const cp = (code: number) => String.fromCodePoint(code);
const azurePeakLoadError =
	"The system is currently experiencing high demand and cannot process your request. Your request exceeds the maximum usage size allowed during peak load. For improved capacity reliability, consider switching to Provisioned Throughput.";

const rows: Row[] = [
	// retry.test.ts "provider retry classification" and retryAssistantCall literals.
	error("pi: OpenAI explicit retry guidance", openAIExplicitRetryMessage),
	error("pi: Bedrock explicit retry guidance", bedrockExplicitRetryMessage),
	error("pi: NVIDIA NIM ResourceExhausted", nvidiaNIMResourceExhaustedMessage),
	error("pi: Bun fetch socket drop", bunFetchSocketClosedMessage),
	error("pi: upstream request buffer exhaustion", "Error: exceeded request buffer limit while retrying upstream"),
	error("pi: wrapped DNS lookup failure", wrappedDnsLookupError),
	error("pi: DNS ENOTFOUND", "connect ENOTFOUND api.example.com"),
	error("pi: DNS EAI_AGAIN", "EAI_AGAIN api.example.com"),
	error("pi: DNS getaddrinfo", "getaddrinfo failed for api.example.com"),
	error("pi: OpenAI Responses early EOF", openAIResponsesEarlyEofMessage),
	error("pi: limit wins over a retryable status", "429 quota exceeded"),
	error("pi: overloaded_error", "overloaded_error"),
	error("pi: Cloudflare 520 (#9627)", "520 status code (no body)"),
	error("pi: Azure peak load (#9669)", azurePeakLoadError),
	error("pi: Cloudflare 524", "524 status code (no body)"),
	{ covers: "pi: not an error", content: "not an error" },
	error("pi: retryAssistantCall non-retryable", "insufficient_quota"),
	error("pi: retryAssistantCall transient", "terminated"),
	error("pi: ChatGPT subscription usage limit", chatGPTUsageLimitMessage),
	error("pi: temporary ChatGPT usage error", "subscription_sharing_usage_unavailable: Usage cannot be checked."),
	error("pi: temporary ChatGPT user error", "subscription_sharing_user_unavailable: User cannot be loaded."),
	error("pi: HTTP/2 pending stream cancellation (#10379)", "The pending stream has been canceled"),
	error("pi: HTTP/2 pending stream cancellation, wrapped (#10379)", "The pending stream has been canceled (caused by: socket closed)"),
	error("pi: service temporarily unavailable (#10965)", "The service is temporarily unavailable. Please retry later."),
	error("pi: Bedrock ServiceUnavailableException", "Service unavailable: The service is temporarily unavailable."),
	error("pi: node-fetch failure, empty reason (#10996)", "request to https://oauth2.googleapis.com/token failed, reason:"),
	error("pi: node-fetch failure (#10996)", "request to https://oauth2.googleapis.com/token failed, reason: connect ECONNREFUSED 127.0.0.1:9"),
	error("pi: gateway forward failure (#10920)", "unknown: Unable to forward upstream stream"),
	error("pi: gateway upstream request failure (#10920)", "upstream_error: Upstream request failed"),
	error("pi: gateway upstream stream read error (#10920)", "upstream_stream_read_error: Upstream response stream was interrupted"),
	error("pi: gateway HTTP/2 stream failure (#10920)", "Upstream HTTP/2 stream failed"),
	error("pi: ChatGPT Business workspace usage limit", chatGPTWorkspaceLimitMessage),
	error(
		"pi: status code inside a request id (#11057)",
		'401 {"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"},"request_id":"req_011CU503xyz"}',
	),
	error("pi: status code inside a byte count (#11057)", "400 image exceeds 5 MB maximum: 5316784 bytes > 5242880 bytes"),

	// isRetryableAssistantError's guard: only stopReason "error" with error text.
	{ covers: "guard: stop", stopReason: "stop", errorMessage: "overloaded" },
	{ covers: "guard: length", stopReason: "length", errorMessage: "overloaded" },
	{ covers: "guard: toolUse", stopReason: "toolUse", errorMessage: "overloaded" },
	{ covers: "guard: aborted", stopReason: "aborted", errorMessage: "overloaded" },
	error("guard: empty error text", ""),
	{ covers: "guard: no error text", stopReason: "error" },

	// One row per retryable alternative that no other alternative matches.
	error("overloaded", "Overloaded"),
	error("server_busy", "SERVER_BUSY"),
	error("servers are currently busy", "Servers Are Currently Busy"),
	error("currently experiencing high demand", "Currently Experiencing High Demand"),
	error("model is at capacity", "Selected model is at capacity"),
	error("rate.?limit", "rate_limit_error"),
	error("too many requests", "Too Many Requests"),
	error("status codes: 429", "HTTP 429"),
	error("status codes: 500", "status 500"),
	error("status codes: 502", "status 502"),
	error("status codes: 503", "status 503"),
	error("status codes: 504", "status 504"),
	error("status codes: 520", "status 520"),
	error("status codes: 524", "status 524"),
	error("status codes: at the start", "429"),
	error("status codes: in parentheses", "(503)"),
	error("status codes: after a line break", "line1" + cp(0x0a) + "502"),
	error("service unavailable", "Service Unavailable"),
	error("service unavailable: is", "service is unavailable"),
	error("service unavailable: temporarily", "Service temporarily unavailable"),
	error("server.?error", "server_error"),
	error("internal.?error", "InternalError"),
	error("provider.?returned.?(?:an.?)?error", "Provider returned error"),
	error("provider.?returned.?(?:an.?)?error: an", "The upstream provider returned an error"),
	error("unable to forward upstream", "Unable To Forward Upstream"),
	error("upstream.?request.?failed", "upstream request failed"),
	error("upstream_stream_read_error", "UPSTREAM_STREAM_READ_ERROR"),
	error("stream was interrupted", "Stream Was Interrupted"),
	error("http/?2 stream failed", "http2 stream failed"),
	error("http/?2 stream failed: slash", "HTTP/2 Stream Failed"),
	error("network.?error", "NetworkError when attempting to fetch resource."),
	error("connection.?error", "Connection error."),
	error("connection.?refused", "connection refused"),
	error("connection.?lost", "Connection lost"),
	error("other side closed", "SocketError: other side closed"),
	error("fetch failed", "TypeError: fetch failed"),
	error("request to non-space failed, reason:", "Request to x failed, reason:"),
	error("getaddrinfo", "GETADDRINFO"),
	error("ENOTFOUND", "enotfound"),
	error("EAI_AGAIN", "eai_again"),
	error("upstream.?connect", "upstream connect error"),
	error("reset before headers", "reset before headers"),
	error("socket hang up", "Socket Hang Up"),
	error("socket connection was closed", "socket connection was closed"),
	error("timed? out", "Request timed out."),
	error("timed? out", "time out"),
	error("timeout", "Request timeout"),
	error("terminated", "Terminated"),
	error("websocket.?closed", "WebSocket closed"),
	error("websocket.?error", "WebSocket error"),
	error("ended without", "stream ended without message_stop"),
	error("stream ended before message_stop", "Anthropic stream ended before message_stop"),
	error("http2 request did not get a response", "http2 request did not get a response"),
	error("stream disconnected before completion", "Stream disconnected before completion: stream closed before response.completed"),
	error("pending stream has been canceled", "PENDING STREAM HAS BEEN CANCELED"),
	error("retry delay", "Retry delay 120000ms exceeds maxRetryDelayMs"),
	error("you can retry your request", "the model is busy; you can retry your request"),
	error("try your request again", "please try your request again shortly"),
	error("please retry your request", "transient failure, please retry your request"),
	error("ResourceExhausted", "resourceexhausted"),
	error("subscription_sharing_usage_unavailable", "SUBSCRIPTION_SHARING_USAGE_UNAVAILABLE"),
	error("subscription_sharing_user_unavailable", "Subscription_Sharing_User_Unavailable"),

	// One row per limit alternative, each beside a retryable status it must veto.
	error("GoUsageLimitError", "GoUsageLimitError: 429"),
	error("FreeUsageLimitError", "freeusagelimiterror 503"),
	error("Monthly usage limit reached", "Monthly usage limit reached (429)"),
	error("available balance", "Enable Available Balance usage: 429"),
	error("insufficient_quota", "insufficient_quota (429)"),
	error("out of budget", "out of budget 500"),
	error("quota exceeded", "Quota Exceeded: 429"),
	error("billing", "BILLING 502"),
	error("subscription_sharing_usage_limit_exceeded", "Subscription_Sharing_Usage_Limit_Exceeded (429)"),
	error(
		"subscription_sharing_workplace_individual_usage_limit_exceeded",
		"SUBSCRIPTION_SHARING_WORKPLACE_INDIVIDUAL_USAGE_LIMIT_EXCEEDED 503",
	),

	// Limit near-misses: the retryable status stands.
	error("near-miss limit", "GoUsageLimit 429"),
	error("near-miss limit", "Monthly usage limit 503"),
	error("near-miss limit", "available-balance 429"),
	error("near-miss limit", "insufficient quota 429"),
	error("near-miss limit", "out-of-budget 500"),
	error("near-miss limit", "quota exceed 429"),
	error("near-miss limit", "bill 502"),
	error("near-miss limit", "subscription sharing usage limit exceeded 429"),

	// Retryable near-misses.
	error("near-miss", "model refused to answer"),
	error("near-miss", "status 501"),
	error("near-miss", "status 505"),
	error("near-miss", "status 521"),
	error("near-miss", "42 9"),
	error("near-miss", "status 5200"),
	error("near-miss", "too many request"),
	error("near-miss", "service not available"),
	error("near-miss", "subscription_sharing_usage unavailable"),
	error("near-miss", "server-side error"),
	error("near-miss", "provider returned an error"),
	error("near-miss", "ECONNREFUSED 127.0.0.1:443"),
	error("near-miss", "RESOURCE_EXHAUSTED"),
	error("near-miss", "resource exhausted"),
	error("near-miss", "timd out"),
	error("near-miss", "timedout"),
	error("near-miss", "ETIMEDOUT"),
	error("near-miss", "line1\n520 status code (no body)"),

	// "." is one UTF-16 code unit other than a line terminator.
	error("dot", "rate-limit"),
	error("dot", "ratelimit"),
	error("dot", "rate  limit"),
	error("dot", "rate\tlimit"),
	error("dot", "rate\u0000limit"),
	error("dot", "rate\u0085limit"),
	error("dot", "rate\u00e9limit"),
	error("dot", "rate\uFEFFlimit"),
	error("dot", "rate\uFFFDlimit"),
	error("dot", "rate\nlimit"),
	error("dot: JS excludes CR", "rate\rlimit"),
	error("dot: JS excludes U+2028", "rate\u2028limit"),
	error("dot: JS excludes U+2029", "rate\u2029limit"),
	error("dot: astral is two code units", "rate\u{1F600}limit"),
	error("dot: astral is two code units", "rate\u{10000}limit"),
	error("dot: JS excludes CR", "websocket\rclosed"),
	error("dot: JS excludes U+2028", "provider\u2028returned error"),
	error("dot: astral is two code units", "Service\u{1F600}Unavailable"),

	// Near-misses of the alternatives added after v1.2.0.
	error("near-miss: status code after a letter", "a429"),
	error("near-miss: status code before a letter", "429b"),
	error("near-miss: status code after a digit", "1500"),
	error("near-miss: status code before a digit", "5034"),
	error("near-miss: status code after an uppercase letter", "X503"),
	error("near-miss", "unable to forward"),
	error("near-miss", "upstream failed"),
	error("near-miss", "http/3 stream failed"),
	error("near-miss", "stream disconnected"),
	error("near-miss", "request to  failed, reason:"),
	error("near-miss", "request to x failed"),
	error("near-miss", "service is temporarily not available"),

	// "\S" is neither JavaScript WhiteSpace nor LineTerminator.
	error("non-space: NEL", "request to a" + cp(0x85) + "b failed, reason:"),
	error("non-space: astral", "request to " + cp(0x1f600) + " failed, reason:"),
	error("non-space: ZERO WIDTH SPACE", "request to a" + cp(0x200b) + "b failed, reason:"),
	error("non-space: JS excludes VT", "request to a" + cp(0x0b) + "b failed, reason:"),
	error("non-space: JS excludes U+00A0", "request to a" + cp(0xa0) + "b failed, reason:"),
	error("non-space: JS excludes U+FEFF", "request to a" + cp(0xfeff) + "b failed, reason:"),
	error("non-space: JS excludes U+3000", "request to a" + cp(0x3000) + "b failed, reason:"),
	error("non-space: JS excludes U+2028", "request to a" + cp(0x2028) + "b failed, reason:"),

	// The lookarounds around the status codes look at one code unit each side.
	error("lookaround: U+212A is not a letter", cp(0x212a) + "429"),
	error("lookaround: U+017F is not a letter", "503" + cp(0x17f)),
	error("lookaround: astral before", cp(0x1f600) + "504"),
	error("lookaround: astral after", "504" + cp(0x1f600)),
	error("lookaround: non-ASCII letters", cp(0xe9) + "520" + cp(0xe9)),

	// "i" folds ASCII letters only.
	error("fold: U+212A is not k", "soc\u212Aet hang up"),
	error("fold: U+017F is not s", "\u017Focket hang up"),
	error("fold: U+212A is not k", "networ\u212A error"),
	error("fold: U+017F is not s", "too many reque\u017Fts"),
	error("fold: U+017F is not s in a limit", "in\u017Fufficient_quota 429"),
	error("fold: U+0131 is not i", "t\u0131meout"),
	error("fold: U+0130 is not I", "T\u0130MEOUT"),

	// retry.test.ts literals added after c3d8ce44 (through bd6ea5c9).
	error(
		"pi: Codex websocket lifetime limit (#12124)",
		"Codex error: Responses websocket connection limit reached (60 minutes). Create a new websocket connection to continue.",
	),
	error("pi: Codex websocket lifetime limit, code (#12124)", "Codex error: websocket_connection_limit_reached"),
	error("pi: a generic connection limit is not retried", "connection limit reached"),
	error("pi: socket code ECONNRESET (#12128)", "read ECONNRESET"),
	error("pi: socket code ETIMEDOUT (#12128)", "connect ETIMEDOUT 140.82.113.3:443"),
	error("pi: socket code EPIPE (#12128)", "write EPIPE"),
	error("pi: socket code ECONNREFUSED (#12128)", "connect ECONNREFUSED 127.0.0.1:443"),
	error("pi: socket code ECONNABORTED (#12128)", "ECONNABORTED"),
	error("pi: connection reset by peer (#12128)", "Connection reset by peer"),
	error("pi: socket code inside an identifier", "Invalid value EXECONNRESET"),
	error("pi: socket code inside an identifier", "Unknown field ETIMEDOUTX"),
	error("pi: socket code inside an identifier", "Invalid key ERR_EPIPE_ID"),
	error("pi: upstream SSE stream failed (#12605)", "upstream_error: upstream SSE stream failed"),
	error("pi: stream cut short mid-reply (#11879)", "Claude Code's stream from Anthropic was cut short after the reply had begun"),
	error("pi: gateway provider failure (#12227)", "The provider is temporarily unavailable. Retry shortly."),
	error("pi: gateway provider failure (#12227)", "The upstream provider is temporarily unavailable. Try again shortly."),
	error("pi: gateway provider failure (#12227)", "The provider ended the response before it was complete."),
	error("pi: gateway provider failure (#12227)", "The connection to the provider was reset. Retry shortly."),
	error("pi: gateway provider failure (#12227)", "The provider reported a failure while generating the response."),
	error("pi: lasting provider unavailable", "Provider unavailable for this model"),
	error("pi: lasting provider unavailable", "The provider is unavailable in your region"),
	error("pi: closed connection (#12064)", '{"type":"error","error":{"type":"api_error","message":"Connection closed."}}'),
	error("pi: request-rate throttle (#12240)", "Your request rate increased too quickly"),
	error(
		"pi: request-rate throttle (#2952)",
		"Request rate increased too quickly. To ensure system stability, please adjust your client logic to scale requests more smoothly over time.",
	),
	error("pi: Cloudflare 525", "525 <!DOCTYPE html><title>SSL handshake failed</title>"),
	error("pi: temporary provider failure", "Unable to process request. Repeat the request later."),
	error(
		"pi: temporary provider failure",
		"waited 73.4s in queue, reaching this model's admission ceiling of 60s; retry after the hinted delay",
	),
	error(
		"pi: temporary provider failure",
		'{"type":"error","error":{"details":null,"type":"api_error","message":"Unable to complete this request right now. Please try again."},"request_id":"req_011CgfE1bTgPTDsor4TsApFv"}',
	),
	error("pi: temporary provider failure", "Provider finish_reason: error"),
	error("pi: temporary provider failure (#12622)", "Provider stopped with: MALFORMED_RESPONSE"),
	error("pi: temporary provider failure", "Provider returned an empty response"),
	error("pi: temporary provider failure", "Upstream error from Relace: The model stopped before completing the response."),
	error("pi: Bedrock token throttle (#12573)", "Throttling error: Too many tokens, please wait before trying again."),
	error("pi: Bedrock request throttle (#12573)", "Throttling error: Too many requests, please wait before trying again."),
	error("pi: does not retry", "Validation error: unexpected Throttling error: prefix"),
	error("pi: does not retry", "The operation was aborted"),
	error(
		"pi: does not retry",
		'{"type":"error","error":{"type":"invalid_request_error","message":"messages: at least one message is required"}}',
	),
	error("pi: does not retry", "Provider finish_reason: content_filter"),
	error("pi: does not retry (#12622)", "Provider stopped with: MALFORMED_FUNCTION_CALL"),
	error("pi: does not retry (#12622)", "Provider stopped with: SAFETY"),
	error("pi: does not retry", '{"type":"error","error":{"type":"api_error","message":"Monthly quota exceeded"}}'),

	// One row per alternative added after c3d8ce44 that no other alternative matches.
	error("admission ceiling", "Admission Ceiling"),
	error("^throttling error:", "THROTTLING ERROR: slow down"),
	error("rate increased too quickly", "rate increased too quickly"),
	error("status codes: 525", "status 525"),
	error("provider temporarily unavailable", "provider temporarily unavailable"),
	error("provider is temporarily unavailable", "Provider_Is_Temporarily_Unavailable"),
	error('"type": "api_error"', '{"type": "api_error"}'),
	error("upstream.?sse.?stream.?failed", "upstream-sse-stream-failed"),
	error("connection.?closed", "connection_closed"),
	error("socket codes", "econnreset"),
	error("socket codes", "(EPIPE)"),
	error("socket codes", "-ECONNABORTED-"),
	error("connection reset by peer", "CONNECTION RESET BY PEER"),
	error("websocket.?connection.?limit.?reached", "WebSocket Connection Limit Reached"),
	error("provider finish_reason: error", "provider finish_reason: ERROR"),
	error("provider stopped with: error", "Provider stopped with: error"),
	error("provider stopped with: malformed_response", "provider stopped with: malformed_response"),
	error("returned an empty response", "it returned an empty response"),
	error("stopped before completing the response", "the model stopped before completing the response"),
	error("cut short after the reply had begun", "Cut Short After The Reply Had Begun"),
	error("ended the response before it was complete", "ended the response before it was complete"),
	error("connection to the provider was reset", "Connection To The Provider Was Reset"),
	error("reported a failure while generating the response", "reported a failure while generating the response"),
	error("repeat the request later", "REPEAT THE REQUEST LATER"),

	// One row per limit alternative added after c3d8ce44, each beside a retryable status it must veto.
	error('Zhipu "code": 1308', '{"code":1308,"message":"usage limit"} 429'),
	error('Zhipu "code": "1308"', '429 {"code": "1308"}'),
	error("reached your monthly ... limit", "You have reached your monthly usage limit (429)"),
	error("reached today's ... allowance", "reached today's free allowance: 503"),
	error("Monthly Google AI Ultra allowance reached", "monthly google ai ultra allowance reached 429"),
	error("is not available on the Google AI Ultra plan", "gemini-x is not available on the Google AI Ultra plan (429)"),

	// Near-misses of the alternatives added after c3d8ce44.
	error("near-miss: Zhipu code with more digits", '{"code":13080} 429'),
	error("near-miss: Zhipu code without a colon", '{"code" 1308} 429'),
	error("near-miss: Zhipu code inside a longer one", '{"code":21308} 429'),
	error("near-miss", "reached your monthly 429"),
	error("near-miss", "reached our monthly limit 429"),
	error("near-miss: throttling not first", " Throttling error: x"),
	error("near-miss: socket code after a digit", "1ECONNRESET"),
	error("near-miss: socket code after an underscore", "X_EPIPE"),
	error("near-miss: socket code before an underscore", "EPIPE_X"),
	error("near-miss", "provider unavailable"),
	error("near-miss", "status 526"),
	error("near-miss", '{"type":"api_errors"}'),

	// The lookarounds of the new alternatives: digits only after 1308, [a-z0-9_] around the socket codes.
	error("lookahead: a letter after 1308", '{"code":1308a} 429'),
	error("lookahead: astral after 1308", '{"code":1308' + cp(0x1f600) + "} 429"),
	error("lookbehind: U+212A before a socket code", cp(0x212a) + "EPIPE"),
	error("lookahead: astral after a socket code", "EPIPE" + cp(0x1f600)),
	error("lookahead: non-ASCII letter after a socket code", "ECONNRESET" + cp(0xe9)),

	// "\s" is JavaScript WhiteSpace and LineTerminator; "*" repeats it.
	error('\\s: spaces around the colon', '{"code" : 1308} 429'),
	error('\\s: U+00A0', '{"code"' + cp(0xa0) + ":1308} 429"),
	error('\\s: VT', '{"code"' + cp(0x0b) + ":1308} 429"),
	error('\\s: U+FEFF', '{"type":' + cp(0xfeff) + '"api_error"}'),
	error('\\s: U+3000', '{"type"' + cp(0x3000) + ':"api_error"}'),
	error('\\s: U+2028', '{"type"' + cp(0x2028) + ':"api_error"}'),
	error('\\s: line break', '{"type":' + cp(0x0a) + '"api_error"}'),
	error('\\s: NEL is not a space', '{"type":' + cp(0x85) + '"api_error"}'),
	error('\\s: ZERO WIDTH SPACE is not a space', '{"type":' + cp(0x200b) + '"api_error"}'),

	// ".*?" spans code units other than line terminators, so an astral character too.
	error(".*?: astral", "reached your monthly " + cp(0x1f600) + " limit 429"),
	error(".*?: NEL", "reached your monthly " + cp(0x85) + "limit 429"),
	error(".*?: JS excludes CR", "reached your monthly \rlimit 429"),
	error(".*?: JS excludes U+2028", "reached your monthly " + cp(0x2028) + "limit 429"),
	error(".*?: JS excludes LF", "reached your monthly \nlimit 429"),
	error(".*?: empty", "reached today's allowance 429"),

	// "^" is the start of the input: there is no "m" flag.
	error("^: after a line break", "x\nThrottling error: y"),
	error("^: after CR", "x\rThrottling error: y"),
];

// Every alternative must decide at least one row on its own: for a retryable
// alternative, a row it alone matches that no limit alternative vetoes; for a
// limit alternative, a row it alone matches that a retryable alternative would
// otherwise retry.
// The alternatives are the source split at its top-level "|" only: since
// 6e491cfa an alternative holds a group with "|" inside. A backslash skips the
// character it escapes.
function topLevelAlternatives(source: string): string[] {
	const alternatives: string[] = [];
	let depth = 0;
	let start = 0;
	for (let i = 0; i < source.length; i++) {
		const c = source[i];
		if (c === String.fromCharCode(0x5c)) i++;
		else if (c === "(") depth++;
		else if (c === ")") depth--;
		else if (c === "|" && depth === 0) {
			alternatives.push(source.slice(start, i));
			start = i + 1;
		}
	}
	alternatives.push(source.slice(start));
	return alternatives;
}

function checkCoverage(pattern: RegExp, other: RegExp, wantOther: boolean) {
	const alternatives = topLevelAlternatives(pattern.source);
	for (const alternative of alternatives) {
		const decides = rows.some((row) => {
			if (row.stopReason !== "error" || !row.errorMessage) return false;
			const matching = alternatives.filter((a) => new RegExp(a, pattern.flags).test(row.errorMessage!));
			return matching.length === 1 && matching[0] === alternative && other.test(row.errorMessage) === wantOther;
		});
		if (!decides) throw new Error(`no row is decided by ${JSON.stringify(alternative)} alone; add one`);
	}
}
checkCoverage(retryablePattern, limitPattern, false);
checkCoverage(limitPattern, retryablePattern, true);

const out = {
	sha,
	patterns: {
		NON_RETRYABLE_PROVIDER_LIMIT_ERROR_PATTERN: { source: limitPattern.source, flags: limitPattern.flags },
		RETRYABLE_PROVIDER_ERROR_PATTERN: { source: retryablePattern.source, flags: retryablePattern.flags },
	},
	rows: rows.map((row) => {
		const options: Record<string, string> = {};
		if (row.stopReason !== undefined) options.stopReason = row.stopReason;
		if (row.errorMessage !== undefined) options.errorMessage = row.errorMessage;
		const message = fauxAssistantMessage(row.content ?? "", options);
		return {
			covers: row.covers,
			stopReason: message.stopReason,
			...(message.errorMessage === undefined
				? {}
				: {
						errorMessage: message.errorMessage,
						limitPattern: limitPattern.test(message.errorMessage),
						retryablePattern: retryablePattern.test(message.errorMessage),
					}),
			retryable: isRetryableAssistantError(message),
		};
	}),
};
fs.writeFileSync(outFile, `${JSON.stringify(out, null, "\t")}\n`);
console.log(`captured ${out.rows.length} rows at ${sha} -> ${outFile}`);
