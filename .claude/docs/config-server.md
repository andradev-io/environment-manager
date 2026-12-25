# Config-server profiles

A profile can pull its variables (read-only) from the user's config server
(`andradev-io/config-server`, demo https://config.demo.andradev.io). envmgr is
only a consumer; the server repo is never changed. Plan: `.claude/plans/config-server.md`.

## Server contract used

`GET {server}/config/{app}/{env}?format=env` with header `X-Api-Key: cfs_...`.

- 200 `text/plain`: `KEY=value` lines, `#` comments, optional `export `,
  quotes (double-quote escapes `\n \r \t \" \\`). Nested keys are joined with
  `__` (`DB__HOST`), arrays are `KEY__0..n`; all values are strings.
- 404: the app or the env override does not exist. Strict: no fallback.
- 401/403: key wrong, revoked or out of scope (keys are scoped per app x env).
- Keys come in read and write flavors; envmgr only needs read.

## Profile shape

```json
{ "name": "dev", "vars": {"NAME": "local override"},
  "source": {"type": "config-server", "server": "https://config.demo.andradev.io", "app": "billing-service", "env": "dev"} }
```

`source` is omitted for plain profiles, so old files load unchanged. `vars`
holds **local overrides only**; the remote values are never written into the
profile. The API key is never in the profile file, the cache or a dotfiles repo.

## Behavior

- `envmgr profile add <name> --from-config <app>/<env> [--server URL] [--force] [--no-verify]`
  creates/extends the profile; it then fetches once (if a key exists) to
  verify the key and prime the cache.
- `use`, `run`, the prompt-hook sync (`envmgr sync`/`follow`, only when it
  must activate) and TUI activation resolve the profile through
  `internal/resolve`: remote vars are the base, local `vars` win. `deactivate`
  needs no network: it restores from `ENVMGR_PREV_*` as for any profile.
- Any failure to resolve prints nothing on stdout and exits 1 (same rule as
  every failed `use`), with a message that says what to do.
- Not resolved (by design): `profile show` (shows only local overrides plus a
  note), `set`/`unset` (edit local overrides), and `parent` push/pull (only
  the local part of a profile travels; the child has no key).
- Variable names from the server that are not `[A-Za-z_][A-Za-z0-9_]*` or use
  the reserved `ENVMGR_` prefix are skipped with a warning.
- **Limits** (`internal/configsrc/limits.go`): an answer with more than 512
  variables (`MaxVars`), a value over 32 KiB (`MaxValueBytes`) or more than
  256 KiB of values together (`MaxTotalValueBytes`) is refused whole with an
  `ErrLimits` error: nothing of it is applied and it is not cached (`Put`
  refuses it too). They are counted after parsing, so skipped names do not
  count; exactly at a limit passes. The message names an over-size variable
  with the API key redacted, never a value. Such an answer is not
  "unavailable": the server did answer, so the cache is not served instead.
  The 1 MiB body cap still applies before parsing.

- **Open shells never see a change made only on the server.** The prompt hook
  reapplies a profile when its `ENVMGR_REV` differs from the stored
  `profile.Revision()`, a hash of the local file (vars, references, source);
  server values are not part of it. A new shell fetches. In an open shell run
  `envmgr refresh` (below).

## Refresh: `envmgr refresh [profile]`

Code: `commands/envmgr/refresh`. Fetches the source of the profile active in
this shell (`ENVMGR_PROFILE`; no argument) through `resolve.Resolve`, so the
rules are those of `use`: a fresh answer updates the offline cache, an
unreachable server or a 5xx falls back to the cache with the dated warning,
401/403/404 fail with nothing on stdout. Secret references are read again
(gopass may prompt on a terminal). It prints the activation code for
`--shell` and on stderr `refreshed profile "dev" from app/env (N variables, M
changed in this shell)` (counts only, never names or values).

- **Pin kept as it was** (`refresh.Code`): `shell.Pinned` true renders
  `shell.Use` (`ENVMGR_PINNED=1` again), else `shell.FollowUse` (unset), the
  same choice `selected.SyncContext` makes for a `Refresh` decision. It never
  pins a following shell and never unpins a pinned one.
- `ENVMGR_REV` is set to the stored revision (`Resolve` keeps it through
  `WithRevision`), so after the code is evaluated the hook finds the shell up
  to date and neither reapplies nor fetches again; the refreshed values stay.
  A local change made since the shell last applied the profile is applied too.
  `ENVMGR_PREV_*` keeps the values from before the first activation.
- No active profile and no argument: error, asks for a name. A profile without
  `source`: error (`set` changes reach hooked shells by themselves). A named
  profile that is not active in this shell: only fetched (`resolve.Remote`,
  cache updated, no secrets read), nothing on stdout, stderr names the `use`
  command. Only the environment scope; hosts are untouched. The machine-wide
  selection is not changed, and `follow` and the tray's retry still do not
  refetch on their own.

## Check: `envmgr config status [profile] [--json]`

Code: `commands/envmgr/config/status.go`. No argument: every profile with a
`source` (others are left out); a named profile without one is a problem.
Per profile, never a value and never a key:

- key source: `stored` (credential store, app/env or server-wide), `env`
  (`$ENVMGR_CONFIG_API_KEY`, server trusted), `env-withheld` (env key set,
  server not trusted, nothing stored: no request is made), `none`, `error`
  (store unreadable or no answer within 5 s); `envKeyWithheld` is also true
  when a stored key is used while the env key is withheld.
- `serverTrusted`: the server is `$ENVMGR_CONFIG_URL` or in
  `$ENVMGR_CONFIG_TRUSTED_SERVERS` (same rule as `configsrc.envKeyFor`,
  repeated in `serverTrusted` because that function is unexported).
- one request through `configsrc.Client.Fetch` (redaction, no redirects,
  `$ENVMGR_CONFIG_TIMEOUT`; the server URL was checked when the profile was
  read) with a transport that records the HTTP status: `reachable`,
  `httpStatus` (0 without an answer), `keyAccepted` (true on 200, false on
  401/403/404, null otherwise), `variables` (count after skipping), `skipped`
  (names only; quoted in the text report, at most 20 shown there).
- `cache`: `present` with `fetchedAt` and `ageSeconds`, `absent`, or
  `unknown`. One seam, `statCache` in `status.go`, reads it through
  `Cache.Stat` (no values; a copy over the limits counts as absent).
- It writes nothing (the cache is not updated). Exit 0 when every reported
  profile is OK (key found and HTTP 200; skipped names and a withheld env key
  with a stored key are not problems), else exit 1 with no extra line (the
  report says why). No sourced profile: stderr says so, exit 0.

`--json` (stable keys, all always present; unknown values are `null`; `skipped`
and `problems` are arrays, never null):

```json
{ "ok": false,
  "profiles": [ {
    "profile": "dev", "ok": false,
    "server": "https://config.example.com", "app": "billing", "env": "dev",
    "serverTrusted": true, "keySource": "env", "envKeyWithheld": false,
    "requested": true, "reachable": true, "httpStatus": 401,
    "keyAccepted": false, "variables": null, "skipped": [],
    "cache": { "state": "present", "fetchedAt": "2026-12-20T10:00:00Z", "ageSeconds": 7200 },
    "problems": ["billing/dev: config server rejected the API key (HTTP 401: ...)"] } ] }
```

`server`, `app`, `env` are empty and `keySource` is `""` for an entry that
could not be checked (not found, unreadable, no source).

## Credentials

- `envmgr config login <app>/<env> --server URL` stores the key in the OS
  credential store (Windows Credential Manager, macOS Keychain, Linux Secret
  Service; library `zalando/go-keyring`, service `envmgr-config`, account
  `<server>|<app>/<env>`). The key is read from a hidden prompt or one stdin
  line; there is no flag for it (shell history). `--server-wide` stores one
  key for every app/env on that server. `config logout` removes it.
- Hidden input (`prompt.SecretReader`, used by `config login`, the only
  secret prompt today): when stdin is a terminal, echo is turned off and
  nothing else changes (line editing and Ctrl-C keep working). Echo is turned
  on again on every way out: an answer, an error, end of input, Ctrl-C or a
  termination signal. Ctrl-C prints `interrupted; nothing was saved` and exits
  130 (before, the process could end with echo still off). Ctrl-D (end of
  input) ends the prompt with `end of input` and exit 1 (before, it hung).
  In mintty and Git Bash (a Cygwin pty) echo cannot be turned off, so the
  prompt is refused before anything is read: `cannot read the API key here:
  ... use Windows Terminal or the Windows console; or set
  $ENVMGR_CONFIG_API_KEY instead`. Stdin that is not a terminal is read as
  one line, as before. The key is saved through `profileops.SaveAPIKey`.
  Input typed or pasted before the hidden prompt is discarded (a Unix
  terminal has already echoed it), and a hidden line long enough to have been
  cut by the terminal is refused (`setup.md`, hidden input).
- Lookup order: `$ENVMGR_CONFIG_API_KEY`, the app/env key, the server-wide key.
  Use the env var in CI/containers or Linux without a Secret Service.
  **The env key is sent only to a trusted server**: `$ENVMGR_CONFIG_URL`, or a
  server in `$ENVMGR_CONFIG_TRUSTED_SERVERS` (comma separated). A profile file
  can arrive through a dotfiles pull or a shared repo and name any server, so
  without this rule it would receive your CI key. For any other server the env
  key is ignored: a stored key is still used, else the error is
  `ErrEnvKeyUntrusted` (names the two variables, never the key) and no request
  is made. Stored keys are bound to their server by the account name. Code:
  `envKeyFor` / `storedOrUntrusted` in `internal/configsrc/keys.go`.
- **Names a server may not set** (`configsrc.Unsafe`, `unsafe.go`): `PATH`,
  `PROMPT_COMMAND`, `PS1`, `BASH_ENV`, `NODE_OPTIONS`, `GIT_SSH_COMMAND`,
  `GIT_CONFIG_*`, `LD_*`, `DYLD_*`, `HOME` and similar loader, shell start-up and
  helper variables (case-insensitive). They are skipped with a warning, from a
  live fetch and from a cache written before the list existed, because the
  prompt hook applies a profile at the next prompt and `run` hands it to a
  child. A variable set in the profile itself (`envmgr set`) is not filtered
  and wins over the server's, so a user who needs `PATH` from a server writes it
  locally.
- The credential-store lookup has no time limit of its own (a locked Linux
  Secret Service waits for its unlock dialog; macOS runs `security`).
  Resolving uses `configsrc.FindKeyContext`: the env var answers at once, the
  store is read in a goroutine, and when the context ends first the lookup is
  abandoned with `the OS credential store did not answer in time (it may be
  locked or showing an unlock dialog); set $ENVMGR_CONFIG_API_KEY to skip it`
  (or `looking up the API key was cancelled`). The abandoned goroutine ends
  with the store call or the process. A failed or timed-out lookup is an
  error: the offline cache is not served. The prompt hook's budget and how it
  is split between the server and secrets: `secrets.md`, "Prompt hook budget".

## Network rules

- `https` only, except `localhost`, `*.localhost`, `127.0.0.1`, `::1`.
  Server URLs with user info, query or fragment are refused.
- Timeout 5s (`$ENVMGR_CONFIG_TIMEOUT`, a Go duration). Redirects are never
  followed (the key must only reach the configured host). Body capped at 1 MiB.
- Server default: `--server` or `$ENVMGR_CONFIG_URL`.
- Transport errors read the same on every OS: `config server <url> refused
  the connection (is it running?)`, `config server <url> did not answer in
  time`, `request to config server <url> was cancelled`; others keep Go's
  text (`config server <url> unreachable: ...`). They still unwrap to the
  cause (`errors.Is` with context and syscall errors works).
- The server is not trusted with the terminal: the part of an error
  response body shown in a message is sanitised (`snippet`): terminal escape
  sequences (CSI, OSC) are removed whole, control and format characters
  (bidi overrides, zero-width) and invalid UTF-8 are dropped, line breaks and
  runs of white space become one space, and it is capped at 200 characters
  (on rune boundaries, then `...`). This text can reach stderr in the prompt
  hook, so it must not forge lines or drive the terminal.
- The API key never reaches a message (`internal/configsrc/redact.go`). A
  server may echo it (`400 {"error":"invalid key <key>"}`), so `Fetch`
  redacts it, as `[redacted]`, from the error body, from skipped variable
  names (they reach a warning) and from transport errors (a client that
  follows redirects names the redirect URL). Forms caught: as is,
  URL-encoded (`%XX` in any case), JSON-escaped (`\/`, `\u00XX`), split by
  control characters or white space, any letter case, and any run of 8 or
  more characters of the key (a prefix, a name cut at `=`). The body is
  redacted before sanitising, again after it, and before the 200-character
  cap, so the cap cannot leave a prefix. Text that still shows the key after
  percent and JSON decoding is withheld whole (`(response body withheld: it
  contained the API key)`). A key shorter than 8 characters is never
  replaced inside text (it would mangle words): a body showing it is
  withheld; an empty key changes nothing. Every command path (sync, follow,
  use, run, the TUI, `profile add`) goes through `Fetch`. The offline cache
  stores only the variables of a successful answer, never an error body.
  Limits: a key the server encodes another way (base64, hex) or splits into
  pieces under 8 characters is not recognised; the unwrapped cause of a
  transport error (`errors.Unwrap`) keeps Go's own text (nothing prints it).

## Named servers: `envmgr config server`

- `add <name> --url <https://host> [--force]`, `list`, `use <name>`, `remove <name>`, `current`.
- Stored in `<envmgr home>/config-servers.json` (name, URL, access). The first one added is current; removing the
  current one leaves none current. `remove` does not delete API keys.
- Access is `read` only so far. API keys are still stored by URL, app and env, so two names for one URL share them.
- `--server` (of `config login|logout|get` and `profile add`) takes a name or a URL. Without it:
  `$ENVMGR_CONFIG_SERVER` (a name), `$ENVMGR_CONFIG_URL`, then the current server. Profiles keep storing the URL.
- Naming a server does not widen where `$ENVMGR_CONFIG_API_KEY` goes: still only `$ENVMGR_CONFIG_URL` and
  `$ENVMGR_CONFIG_TRUSTED_SERVERS`.

## Read without a profile: `envmgr config get`

`envmgr config get --app <app> --env <env> [KEY] [--format env|json|yaml] [--server name|URL]`

- Live only: the offline cache is neither read nor written. Same key lookup, redaction, redirect and 1 MiB rules as
  profiles. On any error stdout is empty and the exit code is 1.
- Without KEY the server's own text is printed (`env` nests keys with `__`; json and yaml are nested; other formats are
  refused by the server). With KEY the JSON answer is walked: `database.connectionString`, `list.0`; KEY is
  case-sensitive.
- It prints real values, unfiltered (names that profiles refuse, such as `PATH`, are printed too, so do not evaluate
  the output in a shell). It is deliberately not an MCP tool.

## Prompt indicator: `envmgr prompt <zsh|bash|fish|powershell>`

- Prints a snippet that shows `envmgr:<profile> cfg:<server>` in the prompt; a `write` server is red with `!`.
- The snippet does not run envmgr per prompt: it reads `$ENVMGR_PROFILE`, then `$ENVMGR_CONFIG_SERVER`, else
  `$ENVMGR_CONFIG_URL` (shown as `env-url`), else `<envmgr home>/config-server.current`. Names are filtered to
  `[A-Za-z0-9._-]` before display.
- Add it after your theme. PowerShell 7 and macOS bash 3.2 were not tried; the fish snippet has never run.
- `envmgr prompt status` and the integrations with prompt themes and other tools: `shell-integrations.md`.

Design and next steps: `.claude/plans/config-servers.md`.

## Offline cache

`<ENVMGR_HOME>/cache/config/<hash>.json` (0600) holds the last successful
response per server/app/env. It is used **only** when the server is
unreachable, times out or answers 5xx, with a warning showing its date. 400,
401, 403 and 404 never use it: a revoked key or a removed env must fail, not
silently serve stale values. The cache holds plain-text values like profiles do.

- **Max age**: 7 days (`DefaultCacheMaxAge`), changed by
  `$ENVMGR_CONFIG_CACHE_MAX_AGE`, a Go duration (`72h`) or whole days (`30d`);
  an invalid, zero or negative value falls back to 7 days, like
  `$ENVMGR_CONFIG_TIMEOUT`. A copy older than that is not served: the
  original fetch error is returned with a note (`the cached copy of app/env
  from <date> is 8d old: expired, older than the max age of 7d set by
  $ENVMGR_CONFIG_CACHE_MAX_AGE, so it is not used`). Within the max age the
  warning shows the date and age; past 80% of it the warning adds `IT EXPIRES
  SOON: in <time>`. A copy dated in the future counts as just fetched.
- **Read checks**: `Cache.Load` (and `Get`, which wraps it) applies the live
  rules again: names that are invalid, use `ENVMGR_` or are `Unsafe` are
  dropped (the resolver warns, listing them made safe to print), and a copy
  over the limits is refused whole (`the cached copy ... cannot be used`).
- **Writes**: `Put` writes a new temporary file next to the entry with a
  random name (`os.CreateTemp`: `O_EXCL`, mode 0600), then renames it over
  the entry; a file or link planted at a fixed name is never used.
- **Status without values**: `Cache.Stat(server, app, env, now)` returns
  `(exists, fetchedAt, age, varCount)` through the same read checks
  (`cache_stat.go`), for `config status`.

## Code map

`internal/configsrc` (URL rules, `Client.Fetch`, `ParseEnv`, `Cache`, key store),
`internal/profile.Source`, `internal/resolve`, `commands/envmgr/profile/add`,
`commands/envmgr/config` (`login`, `logout`, `status`), `commands/envmgr/refresh`.

## Tests

`go test ./internal/configsrc ./internal/resolve` (httptest fake server, mock
keyring): URL rules, parser, status codes, cache rules, merge precedence, no
key; `keys_context_test.go` (a hung key store is given up, the env var
answers at once, cancel), `sanitize_test.go` (body sanitising, worded
refused connection and deadline), `redact_test.go` (an echoed key in every
form, short and empty keys, skipped names, a redirect URL in a transport
error; end to end: `synccmd` `TestSyncEchoedAPIKeyIsRedacted`), `limits_test.go`
(answers over each limit refused whole, exactly at the limits accepted, cache
read filtering and limits, unique temporary names, max-age parsing, `Stat`);
`internal/resolve/cache_age_test.go` (expired cache not served, near-expiry
warning, max-age env, an over-limit answer leaves the cache alone);
`internal/resolve/budget_test.go` (half the
time for the server, cache fallback leaves time for secrets);
`commands/envmgr/config/config_linux_test.go` (a real pty: echo off while
the key is read, restored after an answer, Ctrl-C (exit 130), SIGTERM and
Ctrl-D) and `config_windows_test.go` (a fake mintty pty is refused).
`commands/envmgr/config/status_test.go` (OK, 401/403/404, 5xx, unreachable
with a cache, env key withheld with and without a stored key, no key, skipped
names, the `--json` shape, the cache seam; no key or value in any output) and
`commands/envmgr/refresh/refresh_test.go` (a changed value applied in bash and
PowerShell with the pin kept either way, the hook's sync finding the shell up
to date afterwards, no source, no active profile, no cache on 4xx, cache on
5xx, an inactive profile only fetched). Manual
walkthrough: `.claude/instructions/config-server.md`. A locked Secret Service
or Keychain was not tried on a real machine.

## Not done / limits

- The hosted demo was not tried (it needs a per-visitor workspace key). The contract is checked against the pinned
  server image in the `config-server-contract` CI job and in the lab (cases 3.x).
- Write-back to the server, JSON/YAML formats, parent-side resolution for
  children, per-profile server defaults beyond the stored URL.
- Server-side changes reach an open shell only through `envmgr refresh`:
  `follow`, the tray's retry and the hook do not refetch, and nothing tells the
  shell that the server changed. `config status` does not verify on `login`.
