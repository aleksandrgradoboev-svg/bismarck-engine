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
| `8a57d42a` | `onResponse` for every attempt that failed with an HTTP status | `ai/providers/retry.go` + four adapters | **written, not committed** (stash on the branch): six oracles captured before it — anthropic on-response, strict-tools fallback, google, null body (anthropic, openai), openai on-response — record "an error never reaches onResponse" and need a reshoot at bd6ea5c9 with the SDK builds |

Not in this batch, from the same files: none left.

Gate: `gofmt`, `go vet ./...`, `go test ./... -count=1` green; `GOOS=linux go build ./...`,
`GOOS=windows go vet ./ai/...`.
