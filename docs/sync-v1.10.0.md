# Sync with pi: c3d8ce44 → bd6ea5c9 (v1.10.0 and after)

Range: pi `c3d8ce44..bd6ea5c9` (2026-10-28 → main, 2026-12-21; v1.5.0 `2026-11-02` through
v1.10.0 `2026-12-11`), 8361 commits. 6607 touch only `apps/`; 1132 touch `chord`. Under the
scope of `UPSTREAM.md` (E1/E3), 324 non-merge commits touch the core sources (`ai`, `agent`,
`coding-agent` outside its host paths, `mcp`, `codemode`, `schema`, `telemetry`), and 925 touch
`durable` or `chord`.

This range is not taken whole. It is taken in batches by what an embedding host gains, each
triaged from the diffs of the files it touches (every commit that touched those files in the
range, not the subjects), and closed against the same file list.

## 1. Batch 1: retries, overflow, connection errors (2026-12-21)

Files: `utils/retry.ts`, `utils/provider-retry.ts`, `utils/overflow.ts`, `utils/error-body.ts`.

| Commit(s) | What | Go | Decision |
|---|---|---|---|
| `c719d5b0`, `e456b5e5`, `566344046`, `9b88b94e`, `4699b5b2`, `bb1a2b35`, `fb62c069`, `25190b72`, `a00a5048`, `0888fd79`, `4f3d2be9`, `e67240c1`, `db5ee1b1`, `84975815` | 20 classifier alternatives: 4 limit (Zhipu 1308, Google AI Ultra) and 16 retryable | `ai/retry_classify.go` | ported, the lists as pi's (sources compared). The translation learns `\s`, `*`, lazy `*?`, `^` opening an alternative, `.*` over an astral character, and the lookarounds `(?<![a-z0-9_])`, `(?![a-z0-9_])`, `(?![0-9])`. Oracle `testdata/retry-classify/classify-bd6ea5c9.json`: the script, before its new rows, reproduced the 59ca40cf capture byte for byte; 293 rows, 75 answered differently at 59ca40cf; six mutants killed |
| `51ba3ab5` | the backoff sleep removes its abort listener | — | n/a: `RetryAssistantCall` waits on a timer and `ctx.Done()` and stops the timer; nothing is left registered |
| `32c7f6d7` | `request_too_large` only as a whole code | `ai/overflow.go` | ported; the lookaround classes are kept out of `(?i)` (RE2 folds U+212A and U+017F into them, JavaScript without "u" does not: checked against node) |
| `e2e8a4fb` | OpenCode Go "decoded body exceeds N bytes" is an overflow | `ai/overflow.go` | ported, with pi's case; it also asserts the text is retryable, which is why overflow is checked first (`durable/harness` generation does) |
| `4c992154` | "Connection error." keeps the deepest cause (`withCauseDetail`) | `ai/providers/retry.go` | ported for anthropic and both openai loops. **DIVERGENCE:** the reason is the `url.Error`'s `Err` (a refused dial's `*net.OpError` with its address, the counterpart of undici's socket error), not the bottom of the chain, which only loses words in Go; no Node code is added. The stream-abort, abort-before-response and base-url captures predate it and read the bare text: their rows now require the SDK's text and a reason after it (`sameErrorAsCapturedPi`); pi's reason is undici's text and can never equal net/http's |
| `8a57d42a` | `onResponse` for every attempt that failed with an HTTP status | `ai/providers/retry.go` + four adapters | ported. Oracle `ai/providers/testdata/error-response/error-response-bd6ea5c9.json`, written for it: real pi's four adapters at bd6ea5c9 with the SDKs its lockfile pins (the npm build of pi-ai 1.10.0, integrity checked) against a loopback server, 20 runs; the script on bd6ea5c9 with 8a57d42a's hunks reverted reports nothing and differs in all 20. The older oracles' error rows (anthropic on-response, openai-stream http-400 and null body at 500) are answered there; the strict-tools fallback expects `[400 200]`, as pi's own case. **Skipped row:** google with a custom fetch, which pi's adapter takes since `f72f799a`, not ported |

The openai-stream oracle stays at e3bc05e8 (openai 7.19.0): bd6ea5c9 pins openai 7.59.0, whose
chat stream decoder reads differently (`finish_reason: null` on deltas), so reshooting it means
porting the SDK step first. That is its own task, with `@google/genai` 2.21 → 3.6.1.

Not in this batch, from the same files: none left.

## 2. Batch 1, part two: openai-completions (2026-12-21)

Files: `api/openai-completions.ts`, `providers/compat-schema.ts`, `api/openai-responses.ts` (for
the shared cache-key option). Taken: the request shape and compat flags an embedding host
configures. Not taken here: the reasoning replay rework (`openai-completions-reasoning.ts`,
Copilot `reasoning_opaque`) and OpenRouter `native_finish_reason`, each a batch of its own.

| Commit | What | Go | Decision |
|---|---|---|---|
| `b82477b7` | `system` is the default instruction role; only api.openai.com gets `developer` | `openai_compat.go` | ported; the engine's catalog sets `supportsDeveloperRole: true` on no model, so the default decides every built-in case |
| `7a6bd5a9` | omit `tools: []` for tool history; `requiresToolsWithToolHistory` restores it | `openai.go`, `openai_compat.go` | ported. The transcript oracle `completions-native` moves to bd6ea5c9: calibrated first (e3bc05e8's src on the new node_modules reproduced the old capture byte for byte); the only movement is three cases losing `"tools": []` |
| `14b804d8` | `requiresNonNullAssistantContent` | `openai.go`, `openai_compat.go` | ported, with pi's three cases |
| `0f4d5e96` | `promptCacheKeyMode` (auto / enabled / disabled) | `openai.go`, `openai_responses.go` | ported for both apis with the cases pi added; the azure-openai-responses half is n/a (no such adapter in the engine) |
| `4f3d2be9` | `finish_reason: error` retried, `content_filter` not | `retry_classify.go` (batch 1), test | ported with pi's adapter cases; the Mistral half is n/a (no Mistral adapter) |
| `1174d0a0` | `supportsTemperature` | — | n/a: reverted upstream by `699e93df` |

Gate: `gofmt`, `go vet ./...`, `go test ./... -count=1` green; `GOOS=linux go build ./...`,
`GOOS=windows go vet ./ai/...`.
