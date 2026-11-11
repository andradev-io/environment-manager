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

## Network rules

- `https` only, except `localhost`, `*.localhost`, `127.0.0.1`, `::1`.
  Server URLs with user info, query or fragment are refused.
- Timeout 5s (`$ENVMGR_CONFIG_TIMEOUT`, a Go duration). Redirects are never
  followed (the key must only reach the configured host). Body capped at 1 MiB.
- Server default: `--server` or `$ENVMGR_CONFIG_URL`.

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
key. Manual walkthrough: `.claude/instructions/config-server.md`.

## Not done / limits

- Not verified against the real demo (it needs a per-visitor workspace key);
  verified against a local fake server speaking the same contract.
- Write-back to the server, JSON/YAML formats, `config status`, parent-side
  resolution for children, per-profile server defaults beyond the stored URL.
