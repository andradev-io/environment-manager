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

## Credentials

- `envmgr config login <app>/<env> --server URL` stores the key in the OS
  credential store (Windows Credential Manager, macOS Keychain, Linux Secret
  Service; library `zalando/go-keyring`, service `envmgr-config`, account
  `<server>|<app>/<env>`). The key is read from a hidden prompt or one stdin
  line; there is no flag for it (shell history). `--server-wide` stores one
  key for every app/env on that server. `config logout` removes it.
- Lookup order: `$ENVMGR_CONFIG_API_KEY`, the app/env key, the server-wide key.
  Use the env var in CI/containers or Linux without a Secret Service.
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

## Offline cache

`<ENVMGR_HOME>/cache/config/<hash>.json` (0600) holds the last successful
response per server/app/env. It is used **only** when the server is
unreachable, times out or answers 5xx, with a warning showing its date. 400,
401, 403 and 404 never use it: a revoked key or a removed env must fail, not
silently serve stale values. The cache holds plain-text values like profiles do.

## Code map

`internal/configsrc` (URL rules, `Client.Fetch`, `ParseEnv`, `Cache`, key store),
`internal/profile.Source`, `internal/resolve`, `commands/envmgr/profile/add`,
`commands/envmgr/config`.

## Tests

`go test ./internal/configsrc ./internal/resolve` (httptest fake server, mock
keyring): URL rules, parser, status codes, cache rules, merge precedence, no
key; `keys_context_test.go` (a hung key store is given up, the env var
answers at once, cancel), `sanitize_test.go` (body sanitising, worded
refused connection and deadline); `internal/resolve/budget_test.go` (half the
time for the server, cache fallback leaves time for secrets). Manual
walkthrough: `.claude/instructions/config-server.md`. A locked Secret Service
or Keychain was not tried on a real machine.

## Not done / limits

- Not verified against the real demo (it needs a per-visitor workspace key);
  verified against a local fake server speaking the same contract.
- Write-back to the server, JSON/YAML formats, `config status`, parent-side
  resolution for children, per-profile server defaults beyond the stored URL.
