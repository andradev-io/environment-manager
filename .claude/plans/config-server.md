# Plan: profiles sourced from the config server

Goal: a profile can pull its variables (read-only) from the user's config
server (`andradev-io/config-server`; demo https://config.demo.andradev.io).
envmgr is only a consumer: the server repo is not touched.

Done when: with a read-only key for `billing-service/dev`, `envmgr use dev`
exports the merged vars and `deactivate` restores the shell.

## Server contract (consumed)

- `GET {base}/config/{app}/{env}?format=env`, `text/plain`, `KEY=value` lines,
  nested keys joined with `__`, arrays as `KEY__0..n`. `#` comments, optional
  `export `, single/double quotes.
- 404: app or env override missing (strict, no fallback). 400: bad names.
  401/403: bad or out-of-scope key. `/health` is anonymous.
- Auth: `X-Api-Key: cfs_...` (scoped per app x env, read or write).

## Decisions

- Profile gets `source` (`type`, `server`, `app`, `env`), omitted when empty,
  so existing profile files load unchanged. The key is NEVER in the profile.
- Resolution = remote vars as base, the profile's own local `vars` override
  them (local overrides win). Resolution happens in one place
  (`internal/resolve`) called by `use`, `run`, the prompt-hook sync and the TUI
  activation. `profile show` shows the source and the local overrides.
- API key: OS credential store (`go-keyring`: Windows Credential Manager,
  macOS Keychain, Linux Secret Service), account `server|app/env`, with a
  server-wide fallback account `server`. `ENVMGR_CONFIG_API_KEY` overrides it
  (CI/headless). Never stored in profile, cache or dotfiles.
- `envmgr config login <app>/<env> --server URL` reads the key without echo
  (or stdin when piped); `config logout`.
- Server URL: `--server`, else `ENVMGR_CONFIG_URL`. HTTPS only, except
  `localhost`, `127.0.0.1`, `::1` and `*.localhost`. Timeout 5s (`ENVMGR_CONFIG_TIMEOUT`).
- Cache: last successful response in `<home>/cache/config/<hash>.json` (0600),
  used only when the server is unreachable / times out / answers 5xx; a warning
  goes to stderr. Never on 400/401/403/404 (a revoked key or removed env must
  fail, not silently serve stale values).
- Invalid variable names from the server (not `[A-Za-z_][A-Za-z0-9_]*`, or
  `ENVMGR_` prefix) are skipped with a warning; failure of the fetch means
  nothing on stdout and exit 1, like every other failed `use`.
- Out of scope: write-back to the server, parent pushing resolved vars to
  children (the parent pushes only the local part), YAML/JSON formats.

## Steps

1. `internal/configsrc`: URL validation, client, env parser, cache, key store (+ tests with httptest).
2. `profile.Source` + `internal/resolve`.
3. Wire `use`, `run`, `selected.Sync`, TUI activation.
4. Commands: `profile add <name> --from-config <app>/<env> [--server]`, `config login|logout|status`.
5. Tests, e2e against a local fake server (and the demo if reachable), docs
   (`.claude/docs/config-server.md`, `.claude/instructions/config-server.md`,
   indexes, CLAUDE.md, README).
