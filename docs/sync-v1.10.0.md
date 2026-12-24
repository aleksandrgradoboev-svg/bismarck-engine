# Sync with pi: c3d8ce44 → bd6ea5c9 (v1.10.0 and after)

Range: pi `c3d8ce44..bd6ea5c9` (2026-10-28 → main, 2026-12-21; v1.5.0 `2026-11-02` through
v1.10.0 `2026-12-11`), 8361 commits. 6607 touch only `apps/`; 1132 touch `chord`. Under the
scope of `UPSTREAM.md` (E1/E3), 324 non-merge commits touch the core sources (`ai`, `agent`,
`coding-agent` outside its host paths, `mcp`, `codemode`, `schema`, `telemetry`), and 925 touch
`durable` or `chord`.

**Goes out as v0.5.0:** sections 1 to 14, that is everything in scope but `durable` and `chord`. With
them go the 1.4.0 catalog and Azure Chat Completions (`sync-v1.4.0.md`, section 4) and the re-check of
v1.2.0 (`sync-v1.2.0.md`, section 6). Still open: the durable catch-up, for the version after it.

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
| `4c992154` | "Connection error." keeps the deepest cause (`withCauseDetail`) | `ai/providers/retry.go` | ported for anthropic and both openai loops. **DIVERGENCE:** the reason is the `url.Error`'s `Err` (a refused dial's `*net.OpError` with its address, the counterpart of undici's socket error), not the bottom of the chain, which only loses words in Go; no Node code is added. The stream-abort, abort-before-response and base-url captures predate it and read the bare text: their rows now require the SDK's text and a reason after it (`sameErrorAsCapturedPi`); pi's reason is undici's text and can never equal net/http's. Extended in §12 to google, `terminated`, `fetch failed` and openai's timeouts |
| `8a57d42a` | `onResponse` for every attempt that failed with an HTTP status | `ai/providers/retry.go` + four adapters | ported. Oracle `ai/providers/testdata/error-response/error-response-bd6ea5c9.json`, written for it: real pi's four adapters at bd6ea5c9 with the SDKs its lockfile pins (the npm build of pi-ai 1.10.0, integrity checked) against a loopback server, 20 runs; the script on bd6ea5c9 with 8a57d42a's hunks reverted reports nothing and differs in all 20. The older oracles' error rows (anthropic on-response, openai-stream http-400 and null body at 500) are answered there; the strict-tools fallback expects `[400 200]`, as pi's own case. Its google row with a custom fetch runs since §12 |

The openai-stream oracle followed with the SDK step (§12).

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

## 3. MCP, part one: transports (2026-12-21)

Files: `packages/mcp/src/transports/{stdio,lines,pipe,streamable-http}.ts`,
`protocol/jsonrpc.ts`, `client.ts`. Tests are pi's, ported case by case; each fix is also shown
red on the code before it (Windows, and Linux under WSL for the POSIX cases), and its mutants
listed in the commit are caught.

| Commit | What | Go | Decision |
|---|---|---|---|
| `f6278a472` | stdio framing in linear time (`JsonRpcLineReader`) | `mcp/lines.go` | ported as `lineReader`, shared by stdio and pipe; a 32 MiB message in 1 KiB chunks: 0.36 s, 23.8 s for the rescanning mutant |
| `11fa0516c` | `close()` ends at its deadline when an unreachable helper holds the pipes | `mcp/stdio.go` | ported: after SIGKILL the stdout and stderr read ends are closed. Closing a read end interrupts a blocked read on Windows too (measured before porting). The case is skipped on Windows under `-race`: a race-built launcher exits ~600 ms after stdin closes, after the 500 ms grace, so `taskkill /T` reaches the helper through it, as it should |
| `99b4e678e` | a server that exits on its own has its group killed | `mcp/stdio.go` | ported (POSIX). The transport now waits for the process apart from the pipes (`cmd.Process.Wait`, not `cmd.Wait`, which closes them) |
| `42849bb84` | the group is still killed when the server exited but its children hold the pipes | `mcp/stdio.go` | the port already did this; pi's case added as a test. On Windows, `Close` of an exited server only closes stdin, as pi's does, and an exited pid is never sent `taskkill` |
| `06034b155` | Windows trees killed on host exit | — | **not ported**: pi's host exit hook (`liveServers` + `process.once("exit")`) has no counterpart; Go runs nothing when the host exits, and closing transports is the host's job |
| `c158fa2ee` | `PipeTransport` | `mcp/pipe.go` | ported as library API (`Pipe`, `PipeHandlers`); pi uses it for pi-env's `RemoteProcess`, the engine has no remote environments yet |
| `c717e647d` | numeric request ids echoed as strings | `mcp/jsonrpc.go`, `client.go`, `streamablehttp.go` | ported (`ownRequestKey`); pi's test fails with either half alone |
| `b64e6badd` | SSE lines end at CR, LF or CRLF | `mcp/streamablehttp.go` | ported |
| `da7e26cc8` | SSE lines read in linear time | `mcp/streamablehttp.go` | the bufio reader was linear already; kept linear in the rewrite, pi's 16 MiB case as a test. The commit's ai decoders: §13; env goes with durable, tui is E1 |
| `4a8b60bc3` | `maxMessageBytes` on JSON replies; error bodies read only to the excerpt | `mcp/streamablehttp.go` | JSON limit ported; BOM dropped (also at the start of an SSE stream, as TextDecoder does); the error excerpt was already bounded, test added |
| `f40984747` | a stream failing the size limit is cancelled | — | already so (`consumeSSE` defers `body.Close`); test added |

Next parts of the MCP batch: the stateless protocol (§4), then content, naming and config (§5).

n/a for the whole batch: OAuth (`bb266bf35`, `797e122cb`, `63ea042ce`, `22444492a`, `05ef087bc`,
`268d21d13`, `39e6cd7da`, `908aa7b74`; the engine's MCP has no OAuth), the CLI and UI of
`extensions/mcp` (`9b9cb30ae`, `4d72d05bc`, `be15fe3c1`, `3bae85274`; E1), licenses
(`136a7b2d7`), the README hunk of `6536f8012` (the commit itself: §13), a test-only change (`3345c2925`). Codemode-related
(`4d1a0f0fa`, `3b308631d`, `d3a56cf94`, `c97567e53`) goes with the codemode batch.

Gate: `gofmt`, `go vet ./...`, `go test ./... -count=1`; `go test -race` on `mcp` and
`coding/mcpext` (WinLibs); the `mcp` tests built for linux and run under WSL; `GOOS=linux go
build ./...`, `GOOS=windows go vet ./...`.

## 4. MCP, part two: the stateless protocol 2026-07-28 (2026-12-23)

Files: `packages/mcp/src/{client,config}.ts`, `protocol/{stateless,http-headers,types}.ts`,
`transports/{streamable-http,transport}.ts`, `extensions/mcp/runtime.ts`, `core/mcp-servers.ts`.
Later commits of the range that touch these files are either in §3 or in the next part.

| Commit | What | Go | Decision |
|---|---|---|---|
| `356d346e4`, `d9ebb4125` | first version of the stateless protocol and its revert | — | n/a: superseded by `981a5ee96` |
| `981a5ee96` | MCP `2026-07-28`: `server/discover` for servers that reject `initialize`, `_meta` on every request, input rounds, `Mcp-*` headers, `subscriptions/listen` | `mcp/{client,stateless,httpheaders,streamablehttp,transport,types}.go` | ported with pi's cases. `McpTransport.sendsHeaders` is the optional interface `HeaderSender`; a subscription has `Done()`/`Err()` for pi's `closed` promise |
| `981a5ee96`, the extension | `protocol` in `mcp.json`, a rejected stdio server started once more, tool changes followed on a subscription, `logLevel` when a log is kept | `coding/mcpext/{config,connection}.go` | ported with pi's cases |
| `57310f8ce` | `capabilities.extensions`, `onExtensionResult` | `mcp/client.go` | ported (`RequestOptions.OnExtensionResult`) |

**DIVERGENCES:**

- `"protocol": "auto"` written out also starts a rejected stdio server again. pi does so only when
  the field is absent, though it documents `auto` as the default.
- An integer argument goes into its `Mcp-Param-*` header as the body spells it. pi's
  `String(value)` works on a double; past 2^53 the body here keeps digits a double would lose, and
  the header would no longer match.
- `InitializeRejectedError` unwraps to the server's answer to `initialize`, so `errors.As` finds
  the `*Error` or `*HTTPError` it found before.
- `Connect` fails with `ConnectionClosedError` when the server goes right after its answer. pi sets
  the state to connected regardless.
- The conformance client (`test/mcp-conformance`) is not ported; it runs the official suite from
  npm in pi's CI.

**API:** `Connect` to a server that rejects `initialize` sends one more request
(`server/discover`), and fails with `*InitializeRejectedError` when that fails too.

28 mutants of the port; the four the ported cases let through got tests of their own.

Gate: `gofmt`, `go vet ./...`, `go test ./... -count=1`; `go test -race` on `mcp` and
`coding/mcpext` (WinLibs); both packages' tests built for linux and run under WSL; `GOOS=linux go
build ./...`.

## 5. MCP, part three: content, naming, config (2026-12-23)

Files: `packages/mcp/src/{config,naming,input-schema,output-limit,model-content,result-schema}.ts`,
`extensions/mcp/{index,tools}.ts`, `extensions/tool-search/tool.ts`, `core/tools/truncate.ts`. This
closes the MCP batch.

| Commit | What | Go | Decision |
|---|---|---|---|
| `76c040a2a`, `1acc72acd` | names, input schema, output limit, config checks, model content and result schema move from the coding agent into pi-mcp | `coding/mcpext/{tools,config}.go` | the helpers stay in `coding/mcpext`, which hosts import already; compared with pi's final code and its tests, differences below |
| `356798725` | `mcpServerSummary()` | `coding/mcpext/manager.go` | ported: instructions that start with an empty line gave no summary |
| `3775f0fa2` | a `direct` tool whose parameter names providers reject goes to codemode; heading lines skipped in summaries; content blocks titled `McpContent` | `mcp/inputschema.go`, `coding/mcpext/{manager,bind,resultschema}.go`, `coding/toolsearch` | ported (`mcp.IsInputSchemaDeclarable`). One such tool made Anthropic reject every request. pi's notice is a line of `Manager.Problems()`. The title only matters to code mode's `api()`, which comes with the codemode batch |
| `9e870f6f0` | truncation does not split surrogate pairs | `internal/jstext/utf16.go`, `coding/{truncate,compaction}.go`, `coding/codemodetool`, `coding/mcpext` | ported as `SliceHead`/`SliceTail`. Go had U+FFFD where pi had half a pair; summaries for compaction were right already |
| `cce88ce41`, `502cda253` | image resources labelled in MCP results, and its revert | — | n/a for MCP. The durable `read` half stays in pi (`Read image file shots/a.png [image/png].`): durable catch-up |
| `9171697c0` | a published JSON schema for `mcp.json` | — | n/a: it documents pi's own file at pi.dev; the validator did not change |

Differences from pi found on the way and fixed:

- An entry of `mcp.json` with a field of the wrong JSON type (`"args": "y"`) was refused with
  `encoding/json`'s text instead of pi's, also when its transport does not use the field, which pi
  ignores. A key in another case (`"Exposure"`) set the field unchecked. The checks run in pi's
  order now: shared fields, then pi's.
- A failed stdio server's stderr tail was cut at 2000 bytes, not characters, and could start inside
  a character.
- Blobs decode as Node's `Buffer.from` does (unpadded, base64url, with line breaks); they came out
  cut or empty.
- The extension of a saved resource comes from the URI's path: `https://example.com` gave `.com`.
- Resource links quote names plainly; `%q` escaped quotes, backslashes and some characters.
- A tool's input schema keeps the server's keyword order; `"type": null` becomes `object`.
- A final newline does not count as a line in the truncation notice.

**API:** `coding.TruncateLine` drops a character on the cut instead of ending in U+FFFD. `Bind`
activates the discovery tools before every prompt, as pi does, not only when it binds: a host that
takes codemode out of the active set of a session with codemode servers gets it back on the next
run; `autoEnableCodemode: false` keeps it out.

27 mutants of the port; the one that survived (`Discovery` without `autoEnableCodemode`) got a test.
The review found that activating codemode before a prompt could write back an active set without the
tools of a server that connected at that moment; both now happen under the binder's lock, and the
test fails on the code before it.

Gate: `gofmt`, `go vet ./...`, `go test ./... -count=1`; `go test -race` on `mcp`,
`coding/mcpext` and `coding/toolsearch` (WinLibs); the tests of `mcp`, `coding/mcpext` and
`internal/jstext` built for linux and run under WSL; `GOOS=linux go vet` on the touched packages.

## 6. Aborted batches, edit and read (2026-12-23)

Files: `packages/agent/src/agent-loop.ts`, `core/tools/{edit,edit-diff,read}.ts`.

| Commit | What | Go | Decision |
|---|---|---|---|
| `4438c58b` | every tool call of an aborted batch gets a result | `agent/loop.go` | ported: the loops no longer stop early, and `prepareToolCall` answers "Operation aborted" before the tool lookup and the hooks. The check after `BeforeToolCall` stays also without a hook: here a cancel can land at any moment |
| `d448c51e` | `edit` keeps the line endings of lines it does not touch | `internal/editmatch`, `coding/tools.go` | ported (`ApplyReplacementsToOriginal`). The durable `edit` keeps the old behavior, as pi's does |
| `d448c51e`, second half | the diff is computed before the write, and only around the changes | — | n/a: `coding`'s `edit` returns no diff (UPSTREAM.md, row 13); pi's durable `edit` did not change |
| `3a7bb6f4` | `read` streams the file and keeps only the lines it shows | `coding/readlines.go` | ported as the optional `ReadOperations.CreateReadStream`. `EnvReadOperations` has none: an `ExecutionEnv` opens no byte stream. Nor has the exported `DefaultReadOperations`, so a host that replaces only its `ReadFile` still controls every read |
| `ef9361ab` | an aborted signal destroys an unwatched file stream | — | n/a: a Node stream's unhandled `error` event |

Differences from pi found on the way and fixed:

- `edit` and `write` did not look at their context: an edit waiting in the file's queue was still
  written after the run was aborted. They check it between their steps now, as pi's do, and `read`
  before and after.
- `edit` never called `EditOperations.Access`. A read-only file is now refused with pi's
  "Could not edit file: … Error code: EACCES." before it is read. A nil `Access` is skipped, since
  it had no effect until now.
- Invalid UTF-8 is read as U+FFFD, as Node decodes it; the raw bytes went into the result.
- `oldText` of spaces only was counted as Go counts an empty string, not JavaScript.

`edit` was compared with pi's own `edit-diff.ts` at `bd6ea5c9`, run in node: 20,000 random files
with mixed line endings, fuzzy matches and up to three edits give the same bytes and the same
errors. 34 mutants of the port; five showed a gap in the tests, now closed.

Gate: `gofmt`, `go vet ./...`, `go test ./... -count=1`; `go test -race` on `agent`, `coding` and
`internal/editmatch` (WinLibs); the tests of the three built for linux and run under WSL.

## 7. File tools: paths, find, grep, ls (2026-12-23)

Files: `core/tools/{path-utils,file-mutation-queue,read,edit,write,ls,find,grep}.ts`,
`utils/paths.ts`, `packages/durable/src/tools/{path-utils,read,edit,write}.ts`.

| Commit | What | Go | Decision |
|---|---|---|---|
| `d5d8eb72`, `93529941`, `8555976a`, `91b9b157`, `ef38d684` | a path is tried as written, then in the spellings a model gets wrong; only absence moves on to the next; messages name the spelling found; file URLs vary name by name | `internal/pathspell`, `coding/paths.go`, `durable/tools/paths.go` | ported |
| `7d0211f5` | a leading `@` is part of the name | the same | ported |
| `93529941` | an edit is queued on every place its path may name | `coding/mutationqueue.go` | ported (`withFileMutationQueues`) |
| `ef78485a` | one file under two names: the queue, context files | `coding/mutationqueue.go`, `coding/resources.go` | ported; extension discovery is n/a |
| `1be312b4` | paths compared without case on Windows | — | n/a: the sites are the extension loader, package and trust managers and the TUI. The worktree check compares real paths, cased as on disk |
| `d1c51309`, `cce88ce4` | an image result names its file | `coding/tools.go`, `durable/tools/read.go` | ported |
| `cce88ce4`, MCP half | an embedded image's URI before the image | — | not ported: reverted upstream by `502cda25` |
| `4be4cb4f` | durable `read` names a model without image input in the details, not in a note | `durable/tools/read.go` | ported (`ImageUnsupportedByModel`) |
| `676af1d7` | limits below 1 mean 1; find's notice only when more exists | `coding/tools.go` | ported |
| `bbfc6c7c`, `463b8f89`, `282b01c8` | find: a leading `./` is dropped, a pattern with `/` is anchored at the search path, `\` separates on Windows | `coding/glob.go` | ported |
| `8da141c2`, `244e5f5d`, `6bf2ab9b` | grep: context printed once, trailing context and the limit notice, totals, a lone CR kept, `./` and `!` in globs, a linked search path | `coding/grepsearch.go` | ported |
| `a07f2512` | an aborted find does not start fd | `coding/tools.go` | ported: every step checks the context |
| `4be4cb4f`, `read` of `coding` | the same detail | — | n/a: its `read` never had the note and does not know the model |
| `705d047c` | shorter system prompt and `edit` guidelines | `coding/systemprompt.go` | ported in section 9, with the rest of the prompt |

Differences from pi found on the way and fixed:

- `LsOperations.Exists` and `FindOperations.Glob` were never called. A supplied `Glob` now
  replaces the search, as in pi.
- `/c/dir`, `/mnt/c/dir` and `/cygdrive/c/dir` are read as `C:\dir` on Windows (`9524d3a5`, before
  this range), and a `file:///C:/…` URL gives `C:\…`; it gave `/C:/…`.
- `filepath.EvalSymlinks` leaves Windows junctions alone, so one file had two queues, and a context
  file could load twice. `internal/realpath` asks the system, as Node does.
- What Windows calls a bad name (`a?b`) is a missing file, as in Node, not a failed check.
- `grep` took a glob after the ignore files; in ripgrep a glob that includes a file overrides them,
  and an ignore file stops at a nested repository.
- `grep` reads UTF-16 files that start with a byte-order mark.
- `[]]` in a glob is a class. In a grep glob `\` escapes, except on Windows, where it separates names,
  as in `find`; rg escapes there too, so `src\*.ts` finds nothing in pi.
- A search through a link follows the ignore rules above the folder it names, as fd and rg do.
- A session directory is listed, found and continued by the spelling that created it (`/c/…`, `~`, URL).

Kept apart from pi: `?` and classes in a glob match one character, where fd and ripgrep match one
byte, so `?.md` finds `я.md`; `find` sorts its results; `.git` is never searched.

Compared with the originals: spellings and file URLs with pi's `path-utils.ts` run in node (69
paths); 77 globs with fd and ripgrep 15 on a real tree; grep's context with ripgrep on 300 random
files. 74 mutants; the gaps they showed in the tests are closed.

Gate: `gofmt`, `go vet ./...`, `go test ./...`; `go test -race` on the file tools of `coding`; the
tests of `coding`, `durable/tools`, `durable/env` and the two new packages built for linux and run
under WSL.

## 8. Shell tools: bash and PowerShell (2026-12-23)

Files: `core/tools/{bash,powershell,output-accumulator,truncate}.ts`, `utils/{shell,output-files,child-process}.ts`,
`core/{messages,resolve-config-value}.ts`, `packages/durable/src/{env/node,tools/bash}.ts`.

| Commit | What | Go | Decision |
|---|---|---|---|
| `943a99e3`, `8209929f` | output that cannot be saved is still shown, with the reason instead of a path; scripts get what is in memory and `full_output_error` | `coding/outputfiles.go`, `coding/tools.go`, `coding/session_tree.go` | ported; closes D90, under which the call failed. The TUI and external editor halves are n/a |
| `935f0ac0`, `9e960921` | the end of an over-long last line is shown, also with blank lines after it | `coding/tools.go`, `coding/truncate.go` | ported |
| `06aa6563` | a timeout after the shell exited reports its exit code too | `coding/tooloperations.go` (`ShellTimeoutError.ShellExit`), `coding/tools.go` | ported |
| `c9dd2c53` | Windows PowerShell 5.1 reports the exit codes PowerShell 7 does | `coding/tools.go` | ported; durable's tool does not have it in pi either |
| `e89292e2` | PowerShell telemetry off unless the environment sets it | `coding/tools.go`, `durable/tools/bash.go` | ported |
| `4b9d057f` | bash on Windows gets the command in `PI_BASH_COMMAND`: its runtime cuts long arguments and splits them at newlines | `internal/proc/shell.go` | ported for all four places that run one: the bash tool, `LocalEnv`, config commands, durable's `Local` |
| `e8ee3888` | Git Bash of the `git.exe` on PATH, before any `bash.exe` on PATH | `internal/proc/shell.go` | ported |
| `f710a8ba` | the shell found on Windows is kept while its file exists | `internal/proc/shell.go` (`CacheShell`) | ported for the coding tools, as in pi |
| `66c65567`, `31b407dc` | the user's `!` command; cleanup when a Windows console closes | — | n/a: both belong to the interactive host |
| `1866e2fd`, `1e0cc0cc`, `75ca6e7d`, `da7e26cc` | output limits per tool, `flushDir`, `listDir`, long lines, all in durable | — | later: the durable catch-up |

Differences from pi found on the way:

- Once the shell had exited, neither an abort nor a timeout reached the background processes that
  kept its output open, and the call waited for them. They are killed now. Those the kill cannot
  reach (in a session of their own) stop holding the call after a second; pi reads on until they
  pause.
- On Windows an abort or a timeout left the programs of Git Bash running: it starts them from a copy
  of itself that exits, so `taskkill /T` finds no way to them. With the command in `PI_BASH_COMMAND`
  that includes a command that is a single program. A command now runs in a job object, which is
  ended with it; what a command that ended leaves in the background keeps running, as before.
  A program that asks to leave the job (`CREATE_BREAKAWAY_FROM_JOB`) is refused: a job that allows it
  loses the programs of Git Bash, which then leave it too (measured).
- An environment replaced by an empty one was the host's whole environment, since `exec` takes nil
  for "inherit" (`LocalEnv` and durable's `Local`).
- The size in "Showing last 50.0KB of line 2 (line is …)" is that line's; pi gives 0B when the output
  ends with a newline.
- A host's own `BashOperations` for `powershell` still get the UTF-8 prefix, which pi adds only for
  its local ones, and neither the exit suffix nor the telemetry setting.

Compared with pi's own accumulator at `bd6ea5c9`, run in node: 6,000 random outputs give the same
text, counts and script output; the capture in `coding/testdata/fulloutput` moves to that commit with
five more rows. The exit codes are pi's table run in PowerShell 5.1 and 7.
53 mutants, nine of them on Linux only; the gaps they showed in the tests are closed.

Gate: `gofmt`, `go vet ./...` for both systems, `go test ./...`; `go test -race` on the shell tests;
the tests of `coding`, `durable/tools`, `durable/env` and `internal/proc` built for linux and run
under WSL.

## 9. System prompt (2026-12-23)

Files: `core/{system-prompt,skills,agent-session}.ts`, `core/tools/edit.ts`.

| Commit | What | Go | Decision |
|---|---|---|---|
| `705d047c` | shorter preamble, tools note, docs section, skills hint and `edit` guidelines | `coding/systemprompt.go`, `coding/resources.go`, `coding/tools.go` | ported |
| `9a71cb56` | a `model` section names the model of the request; a switch sends that section alone | `coding/systemprompt.go` (`SystemPromptModel`), `coding/session.go`, `coding/toolregistry.go` | ported |
| `ab248388` | the prompt options seen after a switch name the new model | `coding/toolregistry.go` (`promptOptions`) | ported for the session's own readers; `before_agent_start` and `getSystemPromptOptions()` are the extension host's |

The docs section also gets the `docs/codemode.md` entry, which entered pi's prompt before
`c3d8ce44` and was missing here.

What a host sees: every session sends the new texts, also one with a prompt of its own, which gains
the `model` section. A transcript written before this version gets one patch with the changed
sections on its next run. A model without a `Name` goes by its ID; in pi the name is required.

Both captures (`coding/testdata/{systemprompt,sessionprompt}`) were taken again at `bd6ea5c9`, with
cases for the section and for switches in the middle of a run and between runs. They now run on
pi's sources alone: `coding/testdata/pi-src-hooks.mjs` resolves pi's own packages, and the
third-party ones the captures never call throw.

## 10. Codemode, part one: the package (2026-12-23)

Files: `packages/codemode/src/**`. The hosts are the next parts: `extensions/{codemode,tool-search,mcp}`
in section 11, durable's codemode later.

| Commit | What | Go | Decision |
|---|---|---|---|
| `41579bb07`, `4d1a0f0fa`, `4b2431df3`, `e5d29bdc4` | discovery over one catalog: `api()` next to `searchTools()`, `describeTool()` and `describeNamespace()`, the fixed tool description, the `codemode` prompt section, the ranker | `codemode/{discovery,discoveryapi,ranking}.go` | ported (`Discover`, `CodemodeDescription`, `CodemodeSection`, `SearchCatalog`) |
| `3b308631d` | what offered tools resolve to; members named but for case and punctuation | `codemode/{declarations,discovery}.go`, `prelude.js` | ported (`DescribeToolOutput`, `OfferedToolsLine`) |
| `d3a56cf94` | pending namespaces: a script calls tools that are not registered yet | `codemode/{names,execution,sandbox,discovery}.go`, `prelude.js` | ported (`PendingNamespaces`, `ExecutePending`, `NamedNamespaces`, `FindToolNamed`) |
| `6d3e342b2` | local `$ref`s in the search text and in output summaries | `codemode/{schemavalue,ranking,declarations}.go` | ported; an escape that is not UTF-8 names nothing |
| `33cd7e507`, `771a327f9`, `19ad9ba80` | `NaN` and `Infinity` in console output; a script may declare `tools` and `console` | `prelude.js`, `codemode/vm.go` | ported |

`prelude.js` is pi's at `bd6ea5c9` byte for byte. Its hash is part of the fingerprint of a
deterministic run, so a durable script interrupted under an older engine is not replayed after the
update: its call ends with an error result, as with any change of the sandbox.

`codemode/testdata/discovery` holds pi's own answers for 86 lookups, 13 prompt sections, output
summaries and tokens; `capture.mts` takes them. What differs:

- Words of scripts written without spaces (Chinese, Japanese, Thai) are single characters here; pi
  segments with ICU's dictionaries. Russian, Arabic, Hindi and Korean give the same words.
- pi declares a titled type once per answer when its uses are one object. Schemas come as JSON here,
  so uses that are drawn alike share the declaration.
- A type nested in another of the same title keeps its declaration; pi's is overwritten by the outer
  one, so the name says the wrong type.
- `api({ query, namespace })` still shows a small namespace when types declared earlier in the answer
  make it longer than the budget; pi leaves it out without a word.
- `FindToolNamed` matches a name without an ASCII letter or digit only exactly; pi compares all such
  names as equal.

## 11. Codemode, part two: the coding agent's hosts (2026-12-23)

Files: `packages/coding-agent/src/extensions/{codemode,tool-search,mcp}`, `core/agent-session.ts`,
`packages/agent/src/agent-loop.ts`. Durable's codemode is a later part.

| Commit | What | Go | Decision |
|---|---|---|---|
| `41579bb07`, `4d1a0f0fa`, `4b2431df3`, `e5d29bdc4` | the tool's description is fixed; a `codemode` prompt section lists what scripts can call, written before every prompt; `api()` in scripts; the inline budget is 0 | `coding/codemodetool`, `ToolDefinition.PromptSection` | ported |
| `3b308631d` | a declared tool's description says only what it resolves to, and only when that is not its text | `codemodetool.PrepareLoadout` | ported |
| `d3a56cf94` | pending namespaces: a script's call waits for a connecting server's tool | `Session.RegisterPendingNamespace`, `codemodetool/pending.go`, `mcpext/{manager,bind}.go` | ported |
| `41579bb07` | a direct call of a tool only scripts reach says so | `AgentLoopConfig.MissingToolError`, `ToolDefinition.DirectCallError` | ported |
| `41579bb07` | `tool_search` ranks with codemode's ranker | `coding/toolsearch` | ported; `internal/search` stays for durable |
| - | a loadout that drops only tools outside the restored one keeps the pending tools | `Session.SetActiveTools` | ported (`_restoredToolNames`) |

What changes for a host:

- `codemodetool.Description` takes a docs path, `PrepareLoadout` the mode and the listed tools;
  `DescriptionOptions` and `ScriptReach` are gone, and `codemodetool.Session` needs
  `PendingNamespaces`. `toolsearch` no longer exports the ranker: use `codemode.SearchCatalog`.
- `DefaultInlineBudget` went from 3000 to 0: the section names the tools, and scripts look
  declarations up. `LoadoutOptions.InlineBudget` brings them back.
- `mcp_servers` lists only the servers the codemode section does not, such as a failed one.

What differs from pi:

- pi registers sections and pending namespaces through its extension API; here they are fields of
  `ToolDefinition` and a method of `Session`.
- The description names a docs file only when `Options.DocsPath` is set: the engine ships none.
- In mode `only`, direct tools stay declared when codemode is activated after the prompt's sections
  were written (an MCP server's demoted tool does so); pi hides them although no section lists them.
- A server that needs a sign-in fails a script's call with `it needs a sign-in`, without pi's
  `/mcp login`, which this engine does not have.

`codemodetool/testdata/description` holds pi's own sections, descriptions, hidden declarations and
direct-call errors for seven loadouts; `capture.mjs` takes them.

## 12. Provider SDKs: openai 7.59.0, @google/genai 3.6.1 (2026-12-23)

Files: `packages/ai/src/api/{google-generative-ai,google-shared,openai-completions,openai-responses,
openai-responses-shared}.ts`, `models.ts`, and the SDKs' own sources, 7.19.0 → 7.59.0 and
2.21.0 → 3.6.1. @anthropic-ai/sdk moved 0.124.0 → 0.129.0 with nothing to port in what is captured.

| Commit | What | Go | Decision |
|---|---|---|---|
| `f72f799a4` | google takes a custom fetch; `CONTINUATION` is `length`, five new finish reasons are errors | `google.go` | ported; the custom client's errors and body are its own, as for the other adapters |
| `117eac3a0` | a blocked prompt says so; an unfinished stream says how many chunks came | `google.go` | ported |
| `001ffff32` | `xhigh` thinking: `XHIGH` for a level model, the high budget for a budget one | `google.go` | ported |
| `fe8a6f5dc`, `ab4f5645a` | Gemini 3+ found after an id's prefix; `compat.{thinkingConfig,requiresToolCallId,supportsStrictMode}` over the id | `google.go` `googleCompat` | ported; the embedded catalog sets none of the flags until its next refresh, and the id decides until then |
| `5531da4d6` | URL-safe base64 thought signatures are replayed | `google.go` | ported |
| `03de604b8` | reasoning items OpenAI withheld are recorded as the `openai_input_transformations` diagnostic | `openai_responses.go` | ported, without Codex |
| `69a699348` | replayed tool calls carry `status: "completed"` | `openai_responses.go` | ported |
| `c5d397835` | `session-id` instead of `session_id` on responses | `openai_responses.go` | ported; completions keeps `session_id`, as pi's does |
| `ccda1f74b` | output is priced `rate * tokens / 1e6`, a last bit from before | `ai/models.go` | ported; `imageOutput` prices image models, which the engine does not have |
| openai SDK | a chat choice without `finish_reason` has `null`; a base URL's query follows the endpoint path, re-encoded; timeout errors carry a cause, so pi appends the reason | `openai.go`, `fetch_url.go`, `retry.go` | ported |
| genai SDK | an error in any `data:` payload fails the stream, not only a bare JSON read; `continuationToken` is a known candidate member | `google.go` | ported |

What changes for a host:

- `OnProviderStreamEvent` gets chat chunks with `"finish_reason": null` where the wire had none.
- An openai base URL with a query (`?api-version=...`) now works: the path no longer lands in it.
- `StreamOptions.HTTPClient` is used by google-generative-ai, which refused it before.
- Error texts are longer: `terminated: <reason>`, `fetch failed: <reason>`, `Request timed out.:
  <reason>` (openai). pi-messages reports `terminated` and `fetch failed` alone, as pi does.

Oracles taken again at bd6ea5c9 with the SDKs its lockfile pins: openai-stream, google-stream-events,
google-thinking, base-url, stream-abort, jstrim, responses-midconvo; from the published 1.10.0 build:
service-tier and calculate-cost. The others in `testdata` keep the versions they name. They ran on
node 24, which joins HTTP chunks that arrive together into one body read where node 26 reads them one
at a time (D86): the rows that hang on it are kept from node 26 in
`stream-abort-node26-2b0a123de.json`.

## 13. The rest of packages/ai, and the 1.10.0 model catalog (2026-12-23)

Every commit to `packages/ai/src` and its `package.json` in `c3d8ce44..bd6ea5c9` was listed with its
files and checked against this journal: the ones below had no decision, or one for another package.

| Commit | What | Go | Decision |
|---|---|---|---|
| `a758f3ae4`, `49fe0a237` | Anthropic message threads: with a session, a request continues the stored thread and sends only the new messages; a refused thread is resent whole | `anthropic_threads.go`, `anthropic.go` | ported; on for a base URL at api.anthropic.com, `compat.supportsMessageThreads` overrides, `StreamOptions.DisableContinuation` turns it off for a request |
| `45344bd3a` | a session that exceeded the strict tool limits sends no strict tools again | `session_state.go` | ported; bounded, dropped by `ai.CleanupSessionResources` |
| `4a6a58eb5`, `aa47cedce`, `4245b07b4` | a non-strict tool schema keeps its root `$defs`, `definitions`, `additionalProperties`, `$schema` | `anthropic.go` | ported |
| `406e719a6` | strict conversion refuses a schema without a type | `constrained_sampling.go` | ported |
| `4377bdf8c`, `a05e3a077` | OAuth requests may keep tool names; Claude Code 2.1.322 | `anthropic.go` | ported as `AnthropicOptions.ClaudeCodeToolNames` |
| `da7e26cc8` | one linear SSE decoder; a CRLF split across reads is one line break; pi-messages joins an event's `data:` lines | `sse.go` | ported for anthropic and pi-messages |
| `ede8bdca0`, `a9ee7a358`, `7bfc17716` | Copilot `reasoning_opaque` replayed; `reasoning_details` signatures kept | `openai.go`, `openai_reasoning_details.go` | ported |
| `86918f9ee` | reasoning tokens read from the top of `usage` | `openai.go` | ported |
| `ddf5868d2`, `9b911b409`, `e2cb38ac1`, `4bd98dd63` | OpenRouter's `native_finish_reason` recorded; an empty stop with MALFORMED_RESPONSE is retried | `openrouter_finish_reason.go` | ported |
| `9627ebab8`, `1e7bc7213` | Ant Ling uses the deepseek thinking format; the old name still reads | `openai_compat.go` | ported |
| `0a4fad548` | clamping max tokens leaves 15% of the estimate, and 32768 for the reply | `simple_options.go` | ported |
| `f3a64af07` | a request cancelled during setup is aborted, not failed | `models_runtime.go`, `stream.go` | ported |
| `7df308e0b` | checking auth uses the credential it read, and never refreshes a token | `models_runtime.go` | ported |
| `ad224e730` | the User-Agent ends with the client: `pi-ai`, `pi-agent-core`, `pi-durable`, `pi-coding-agent` | `identity.go` and the three defaults | ported as `ClientIdentity.Client` |
| `3e4f87265`, `139707002` | Qwen Token Plan: a key per plan, then the region's; the individual CN plan | `envkeys.go`, catalog | ported |
| Anthropic SDK 0.129.0 | the OAuth beta joins `anthropic-beta` by a bare comma | `anthropic_federation.go` | ported; §12 said the SDK had nothing to port, and the federation capture had not been retaken |

pi's own argument validation, `6536f8012` and its follow-ups, is §14.

Not taken:

- No consumer here: `getDefaultModelId` (`1b602e5b5`, `1fdd6b30f`), model rank and label (`93b64ba7f`,
  `1de78bdf0`; llama.cpp presets), `cache-warming.ts` (`c9552c7d8`; p2), `chatApis`/`imageApis`
  (`dbbee5c8d`; pi's models.json), exported `mergeHeaders` (`13002ed29`), the catalog's build time
  (`c2a95128e`; p4), OpenRouter's account list (`3770d41ce`; p4).
- `6382d8706`: a warning when a provider is signed out during a refresh of pi.dev's catalogs, which the
  engine does not fetch. `073b0bae8`: merging a catalog per publish instead of per read, speed only.
- `5bdf988b7` was reverted by `7fd1ee050`.
- Adapters the engine does not have: Codex (`90b42bca6`, `36142c1c7`, `edfe6b2ef`, `fcc33744b`,
  `a588a7bc4`, `b9aae3596`), Bedrock (`be269f57b`, `c89effc72`, `f81d4bfda`, `d4464a67e`), Mistral
  (`2c2a77f9f`), Radius and its sign-in (`f25aecaa1`, `f7470d066`, `5c0917b7a`, `72e6db45a`,
  `1d39ee368`), google-interactions (`e456b5e5d`).
- Decision and image models: `0ec20e157`, `e5d93ea0a`, `c2f3a5cea`, `bff71c709`, `90ef46ffe`,
  `9553d5834`, `604359311`, `c863bdf19`, `39bfcfca1`, `596540d43`, `d02145c49`, `a512c3fe2`,
  `0e2fa0b81`, `47396cfb2`, `7c6aa9112`, `9a8156376`, `c80b089fb`, `f6b8d974f`, `1a6fcaeb0`,
  `b5e9aa67f`.
- Login pages (`a777bd5ff`, `cd55b232b`), JavaScript bundling and builds (`5c6ce2b32`, `da95cd79c`,
  `64c96d00d`, `f85707971`, `6def70462`, `b4c2e92ac`), a comment (`d91ac96a4`).

### The catalog

`ai/models_catalog.json` is `JSON.stringify(MODELS)` of the published pi-ai 1.10.0. The same dump of
1.4.0 gives the file it replaces byte for byte. 1599 models became 1693: 410 new, 316 gone, 733
changed; new providers `google-ai-ultra` and `qwen-token-plan-individual-cn`. The three compat keys it
adds are read already, except `supportsReasoningReplay`, which only Bedrock reads. The Gemini flags
of §12 are now set by the catalog. The default models per provider are the 1.10.0 build's
(`default-models-1.10.0.json`).

What changes for a host:

- `claude-sonnet-4-5` is no longer in the catalog under `anthropic`; the default model is
  `anthropic/claude-sonnet-5-5`. A removed id given as `provider/id` still works, as a custom model
  with the limits and prices of the provider's default.
- The four `google-ai-ultra` models need pi's google-interactions API and an Ultra subscription's
  sign-in: here they fail with `No API provider registered`. The same models with an API key are
  under `google`.
- With `SessionID` set, requests to api.anthropic.com use message threads.
- `CleanupSessionResources(sessionID)` frees what the adapters keep for a session; the kept states are
  bounded, so not calling it leaks nothing without limit. The durable harness's call goes with durable.

Oracles taken again at bd6ea5c9: anthropic-sse, pi-messages-events, anthropic-on-response; from 1.10.0:
anthropic-federation, default models. The other captures of `ai/` were run too: they differ from the
files kept only in versions, except tuple-items (replaced in §14) and tools-only, which reads a helper pi has since
renamed.

## 14. Argument validation: pi-schema (2026-12-23)

`6536f8012` with `fab2c5353`, `8ffea8a1b`, `2bd2c2d0a`, `20c637b1a`, `af79b0c3d`, `55a5c6914`: pi checks
tool arguments with its own package, `packages/schema`, instead of TypeBox. §3 had filed the commit as a
README change.

`internal/jsonschema` is the port: JSON Schema 2020-12 and draft 7, all 21 formats, coercion in pi's
three passes, pi's error texts. `ai.Schema` validates with it (`ai/schemacheck.go`); the validator is
cached by the schema's JSON text, since a `Schema` can be changed in place.

What changes for a host:

- The model reads other errors: `- count: expected number, got string` (was `must be number`), one line
  per failing keyword, every failing item of an array.
- More is enforced: `$ref`, `not`, `if`, `patternProperties`, `contains`, `uniqueItems`, `unevaluated*`,
  formats, and every other keyword of the two drafts.
- More is coerced, for plain JSON Schema tools (MCP) too: one value for an array, `"3.5"` to 3 for an
  integer, `null` to `"null"` for a required string. `null` for an optional property is still dropped.
- **Breaking** in `ai.Schema`: `Bool` is new, a boolean schema (one among `properties` failed the decode). A list
  of types other than `[T, "null"]` is in `Extra["type"]`; `Type` held the last of them, and that one
  went to the provider. Objects inside `Enum`, `Const`, `Default` and `Extra` of a decoded schema are
  `ai.OrderedObject`, so they go to the provider in the order they came in. A malformed keyword is kept
  in `Extra` instead of failing the decode or being dropped.
- Strict sampling refuses tuple and boolean schemas with pi's reasons.

Differences from pi, on purpose:

- A `pattern` JavaScript cannot compile is not enforced; pi fails every call of the tool. Neither is one
  whose match runs into the step limit; pi has no limit. Patterns run on Go's `regexp`, or on a
  backtracking matcher when they need lookaround or back references.
- A value or a reference nested 10,000 levels deep is an error. In JavaScript it is a `RangeError`; in
  Go a stack overflow would end the process.
- TypeBox's JavaScript types (`bigint`, `undefined`) and pi-schema's `bytes` accept nothing: JSON has no
  such values.
- Host names with right-to-left letters are checked by RFC 5893, not by Node's URL parser; the two
  disagree on some names that mix directions.

Oracles: the JSON-Schema-Test-Suite as pi vendors it (4,213 tests, the same 9 known failures as pi's);
`ai/testdata/tool-arguments`, every call pi's validation tests make plus generated ones, compared with
pi's returned arguments or whole error message (36,000 more generated cases were compared once, without
a difference); `internal/jsonschema/testdata/formats`, pi's formats and JavaScript's regular
expressions. `ai/testdata/tuple-items` is gone, its cases are in tool-arguments.

Not taken: pi-schema's builders and `Static` types (`ai`'s builders do this; `6291b9bcc` only extends those
types to TypeBox schemas), `equal`, `validate`.
