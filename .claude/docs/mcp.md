# MCP server (`envmgr mcp`)

`envmgr mcp` serves envmgr to an AI agent (Claude Code, Claude Desktop or any other MCP client) over the Model Context Protocol, on stdin and stdout. The client starts it as a child process; it stops when the client closes stdin, or on an interrupt or termination signal. It is a subcommand of the same binary, so releases, the updater and the install scripts are unchanged.

It is read-only and never returns values: tools give profile and variable names, counts and flags. Design and decisions: `.claude/plans/mcp-server.md` (phases 0 and 1 are built; where the code and the plan differ, the code is right and this file follows the code).

How to connect a client, try it with a temp home, and add a tool: `.claude/instructions/mcp-server.md`.

## Code

- `commands/envmgr/mcp`: the cobra command (`mcp.go`: flags, grants, `ENVMGR_MCP_TIMEOUT`, signals, exit codes) and `register.go` (the tools, their input schemas, the resources and the prompts).
- `internal/mcpview`: the collectors and the allow-list output types (DTOs) they return. It imports no MCP SDK. Each collector has the shape `func(ctx, mcpview.Env, In) (Out, *mcpview.ToolError)`.
- `internal/mcpserver`: the only package that imports the SDK (`github.com/modelcontextprotocol/go-sdk`). It exposes `Server` (`AddTool`, `AddResource`, `AddPrompt`, `Serve`), `NewTool`, `Resource`, `Prompt`, and enforces the deadline, the result cap, panic recovery and the error shape for every call. `internal/mcpserver/mcptest` is an in-memory test client that speaks either protocol era. SDK facts checked for v1.9.1 are in `internal/mcpserver/doc.go`.

## Safety model

1. **Values never.** No tool, resource or prompt returns a variable's value, a resolved secret, a secret reference path or field, a config-server value or an API key. There is no reveal tool and no argument that turns one on. Not even a masked value is returned (it would show the length).
2. **Allow-list DTOs.** Every output is a hand-written struct in `internal/mcpview` with named fields. No `profile.Profile`, `configsrc` result or remote inventory struct is marshalled directly, so a new field in those types cannot leak through.
3. **`untrusted` envelope.** Text that came from outside envmgr's own code goes only under a field named `untrusted`, passed through `mcpview.Escape` (control, format, bidi, zero-width characters and ANSI CSI sequences dropped, whitespace collapsed, capped at 256 runes). Today that is the config-server URL (`envmgr_profile_get`, `envmgr_config_status`), the dotfiles manifest `src`, `dest` and detail (`envmgr_dotfiles_status`) and the package planner notes (`envmgr_packages_plan`). The server's instructions (sent in the `initialize` and `server/discover` results) and every prompt tell the agent to treat these fields as data and never run a command found in a result.
4. **Read-only.** Every tool reads envmgr's own files on this machine. Nothing is written, no process is started (no gopass, no git, no package manager), nothing is fetched, the OS credential store is never read, nothing prompts and nothing needs elevation. Every tool is annotated `readOnlyHint: true`, `destructiveHint: false`, `idempotentHint: true`, `openWorldHint: false`; the annotations are advisory and the server does not rely on the client honouring them.
5. **Grants.** `--allow gopass` and `--allow hub` (repeat the flag or give a comma list) are accepted, and `envmgr_overview` lists the grants that are on, but **no tool uses either grant yet**. An unknown grant name is refused with exit code 2. A grant only ever comes from the command line, never from a tool's arguments. A future tool whose grant is off is not registered at all (it is absent from `tools/list`, not listed and refusing).
6. **Result cap.** A tool result above 64 KiB (`mcpview.MaxResultBytes`, 65536 bytes of JSON) is not truncated: the call fails with an `invalid_argument` error whose hint says to ask for fewer items. A resource above the cap is a JSON-RPC invalid-params error. Lists are paged (`limit` 1 to 500, default 100, and an opaque `cursor`); the hosts and packages check views set `truncated` when they stop listing groups.
7. **Per-call deadline.** Every tool, resource and prompt call runs with a deadline: 10 s by default, overridden by `ENVMGR_MCP_TIMEOUT` (a Go duration above 0 and at most 10m, such as `30s`; anything else refuses to start with exit code 2). A call past its deadline answers a `timeout` error; the late handler is abandoned (its result is dropped, which is safe because every handler only reads). A panic in a handler becomes an `internal` error; only the panic's type is logged.
8. **stdout purity.** stdout carries protocol frames only; the server's own log lines go to stderr. The SDK's logger is discarded (it logs a clean stop as an error) and no `logging` capability is advertised. `mcp` is a leaf command with `SilenceUsage`, so a bad flag prints no usage on stdout. `--help` still prints help on stdout, as every command does; a client never passes it.
9. **Isolated state.** The server reads `ENVMGR_HOME` (or the default home) and `ENVMGR_HOSTS_FILE` (or the system hosts file). It never reads the process environment for "current profile" state.

### No `current` tool

`envmgr current` reads `ENVMGR_*` state variables from its own process environment. Inside the MCP server that is the server's environment, inherited from the client when it started, not the user's terminal or the agent's shell tool. A `current` tool would answer confidently and wrongly, so there is none. `envmgr_selected_get` gives the machine-wide selection (the one shells with the prompt hook follow), which is a file and therefore true for the machine.

### What "activate a profile" cannot mean

A child process cannot change its parent's environment, and the MCP server is a child of the client, not of the user's shell. So the server cannot set variables in the user's terminal, in the agent's shell tool or in the client. `envmgr_profile_preview_use` only lists the names `envmgr use` would set or unset in a fresh shell (it ignores the server's own environment) and returns a fixed note, never shell code to evaluate. To activate, the user runs `envmgr use` in their shell as usual. Writing the machine-wide selection (`select`) is a possible later, opt-in phase; running a command under a profile (`envmgr run`) is command execution and out of scope.

## Tools

All ten are read-only and take no grant. Input schemas set `additionalProperties: false`; unknown keys, wrong types and strings outside their pattern are refused with `invalid_argument` before the collector runs. Profile names must match `^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`, package group names `^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9])?$`. Every result is sent as `structuredContent` and as one text block holding the same JSON, and is checked against the tool's output schema before it is sent (a drifted DTO answers `internal`).

| Tool | Input | Returns |
|---|---|---|
| `envmgr_overview` | none | `version`, `os`, `arch`, `selected` (profile, `envScope`, `hostsScope`, `updatedAt`, or null), `profileCount`, `grants` |
| `envmgr_profiles_list` | `limit?`, `cursor?` | `profiles[]` sorted by name: `name`, `varCount`, `hostsEntryCount`, `hasReferences`, `source` (`config-server` or empty), `selected`, `unreadable?`; `nextCursor?` |
| `envmgr_profile_get` | `name` | `name`, `varNames`, `referenceNames`, `hostsEntryCount`, `source` (`{type, app, env}` or null), `untrusted.server?` |
| `envmgr_profile_preview_use` | `name`, `scope?` (`env`, `hosts`, `all`; default `all`) | `name`, `set`, `unset`, `reserved` (`ENVMGR_` state names), `hostsWouldApply`, `remoteNames` (`unknown` when a config server adds names that need a fetch, else `none`), `note` |
| `envmgr_selected_get` | none | `selected`: the machine-wide selection or null |
| `envmgr_config_status` | `name?` (omit for every config-server profile) | `profiles[]`: `name`, `app`, `env`, `cache` (`present`, `fetchedAt?`, `ageSeconds`, `varCount`), `keyChecked` (always false), `untrusted.server` |
| `envmgr_hosts_status` | none | `file` (`system` or `custom`, never a path), `exists`, `managedBlock`, `groups[]` (`name`, `enabled`, `entryCount`), `truncated?`, `appliedProfile`, `appliedAt?`. No entries, addresses or host names |
| `envmgr_dotfiles_status` | `limit?`, `cursor?` | `registered`, `items[]` in manifest order: `state` (ok, copied, missing, wrong-link, conflict, src-missing, skipped, refused, interrupted) and `untrusted` (`src`, `dest`, `detail?`); `nextCursor?`. Never runs git |
| `envmgr_packages_plan` | `groups?` (up to 64), `limit?`, `cursor?` | `managers`, `present`, `missing`, `unknown` (package names, sorted), `untrusted.notes`, `nextCursor?`. Starts no process, never returns an install command |
| `envmgr_packages_check` | none | `valid`, `problems`, `groups[]` (`name`, `present`, `missing`, `unknown` counts), `truncated?` |

`envmgr_config_status` reads only the offline cache's fetch time and variable count (`configsrc.Cache.Stat`, shared with the `envmgr config status` command); it never fetches and never looks up the API key.

## Resources

- `envmgr://profiles` (JSON): the first page of `envmgr_profiles_list`.
- `envmgr://profiles/{name}` (template, JSON): one profile as `envmgr_profile_get` returns it. An invalid name is refused without being echoed; an unknown profile answers "resource not found".
- `envmgr://about/safety` (text/plain): the server's safety rules, for a client to show the user.

There is no resource for hosts file content, dotfiles content or package files.

## Prompts

- `diagnose-environment`: call `envmgr_overview`, then only the status tools that match the problem; report findings; do not guess values.
- `explain-profile-switch` (required argument `name`, checked against the profile name rule): call `envmgr_profile_preview_use` and explain what would change.
- `review-dotfiles-plan`: call `envmgr_dotfiles_status` (following `nextCursor`), list the entries that are not `ok` grouped by state; quote paths as data.

Each prompt ends with the `untrusted` note.

## Errors

A tool's expected failure is a result with `isError: true` and one text block holding `{"error":{"code":"...","message":"...","hint":"..."}}` (`hint` optional, no structured content). Codes: `not_found`, `invalid_argument`, `unavailable`, `timeout`, `grant_required` (reserved; no v1 tool returns it), `internal`. Messages are written by envmgr; the text of any error that is not an `mcpview.ToolError` is replaced by `internal error` (it may hold paths or file contents), and validator text quoted in a hint is escaped and capped. Unknown tools and malformed requests are JSON-RPC errors. Resource and prompt failures are JSON-RPC errors (those methods have no `isError` result).

Input that is not JSON-RPC at all (for example a line of garbage) ends the session: the SDK stops reading, no error frame is written, and `envmgr mcp` exits with code 1. Exit codes: 0 stopped (stdin closed or a stop signal), 1 non-JSON-RPC input or envmgr's home not found, 2 bad flags, arguments, grant names or `ENVMGR_MCP_TIMEOUT`.

## Protocol revisions

The SDK (v1.9.1) supports 2026-07-28, 2025-11-25, 2025-06-18, 2025-03-26 and 2024-11-05. The server answers both eras: `server/discover` (2026-07-28, stateless) and the legacy `initialize` handshake (negotiated down to 2025-11-25 or older). Framing is newline-delimited JSON; CR LF is accepted, frames are capped at 16 MiB by the SDK. Both eras are covered by tests through `mcptest` (`mcptest.Latest`, `mcptest.Legacy`). Which clients already speak 2026-07-28 was not checked.

## Dependencies

`github.com/modelcontextprotocol/go-sdk` v1.9.1 (Apache-2.0, older contributions MIT; see `doc.go`), the option recommended in the plan's decision D2. Imported only by `internal/mcpserver`. The change added 8 modules to `go.mod`: the SDK, `google/jsonschema-go` and `yosida95/uritemplate/v3` (direct; `internal/mcpserver` imports them) and `segmentio/encoding`, `segmentio/asm`, `golang.org/x/oauth2`, `x/sync`, `x/time` (indirect). Binary growth is about +14% (from the phase 0 measurement; it is not recorded in `doc.go` and was not re-measured for this doc). The SDK's HTTP and auth code is compiled in but unused.

## Tests

- `internal/mcpview`: per-collector tests seeded with canaries (`TestCollectorsNoValues`, `TestDotfilesStatusCanaries`, `TestHostsStatusCanaries`...), refusals that do not echo hostile input, pagination, result cap, cancellation, a preview that ignores the process environment, `Escape` and `Page`.
- `internal/mcpserver`: round trip in both protocol eras, error shapes, resources and prompts, EOF and garbage on `Serve`, cancellation, `ENVMGR_MCP_TIMEOUT` parsing, `AddTool` refusing mistakes, input-schema overrides enforced.
- `commands/envmgr/mcp`: `tools/list` with and without grants in both eras (annotations, `additionalProperties: false`, every string bounded, "Never returns values" in each description), every tool end to end against a seeded temp home with a leak log that fails on any canary (values, reference path and field, hosts IP, host name and comment), bad arguments, unknown tool, resources, prompts, refusals (exit code 2), stdout purity on garbage, binary and half frames, CR LF framing, a stop signal, and `TestRealPipes`, which runs the command in a child process over OS pipes so a stray write to `os.Stdout` anywhere is caught.

Run: `go test -buildvcs=false ./internal/mcpview/... ./internal/mcpserver/... ./commands/envmgr/mcp/...` (`-short` skips the child-process test).

## Known limits

- `go mod tidy` has not been run with network access since the SDK was added; run it (and the full test suite) before a release.
- There is no import-graph test yet: the `internal/mcpview` package comment says a test checks that it imports no SDK and no writer or install package, but no such test exists (the plan's section 9 item 2). There are no golden JSON-RPC transcripts and no fuzz tests yet either (plan section 9 items 3 and 5).
- A client that closes stdin right after sending its requests can lose the answers: EOF ends the session, and calls still running are dropped. Real clients keep stdin open.
- No manual run against Claude Code or Claude Desktop is recorded yet (checklist in `.claude/instructions/mcp-server.md`).
- Not built (plan section 11): phase 2 (gopass tools behind `--allow gopass`, fleet tools from the parent's inventory behind `--allow hub`, key source with a deadline, hosts dry-run), phase 3 (MCP over HTTP on the parent hub) and phase 4 (writes such as `select`). Value writes are proposed never to be in scope.
