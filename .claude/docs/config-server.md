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
`commands/envmgr/config`.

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
Ctrl-D) and `config_windows_test.go` (a fake mintty pty is refused). Manual
walkthrough: `.claude/instructions/config-server.md`. A locked Secret Service
or Keychain was not tried on a real machine.

## Not done / limits

- Not verified against the real demo (it needs a per-visitor workspace key);
  verified against a local fake server speaking the same contract.
- Write-back to the server, JSON/YAML formats, `config status`, parent-side
  resolution for children, per-profile server defaults beyond the stored URL.
