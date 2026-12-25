# Use a config-server profile

Design and rules: `.claude/docs/config-server.md`.

## Set up

1. Get a **read-only** API key for the app/env from the config server (for the
   demo, https://config.demo.andradev.io gives each visitor a private workspace).
2. Store the key in the OS credential store (hidden prompt; never a flag):

   ```bash
   envmgr config login billing-service/dev --server https://config.demo.andradev.io
   ```

   In CI or headless Linux set `ENVMGR_CONFIG_API_KEY` instead, together with
   `ENVMGR_CONFIG_URL` (the env key is sent only to that server, or to one in
   `ENVMGR_CONFIG_TRUSTED_SERVERS`).
3. Create the profile (fetches once to check the key and prime the cache):

   ```bash
   envmgr profile add dev --from-config billing-service/dev --server https://config.demo.andradev.io
   ```

   `ENVMGR_CONFIG_URL` can replace `--server`.

   For a profile that already has its source (a new key, or a source a parent
   set from the admin panel), `envmgr config login --profile dev` takes the
   server, app and env from the profile and prints them before it asks for the
   key; every hint envmgr prints uses this form.

## Use

```bash
eval "$(envmgr use dev)"        # exports the merged vars (remote base, local overrides win)
eval "$(envmgr deactivate)"     # restores the previous values, no network needed
envmgr run dev -- ./my-tool     # one command only
envmgr set dev NAME value       # local override of a remote value
```

PowerShell: `envmgr use dev --shell powershell | Invoke-Expression`.

## Pick up a change made on the server

Open shells keep the values they fetched; the prompt hook only notices changes
to the profile file. In the shell that has the profile:

```bash
eval "$(envmgr refresh)"                            # bash/zsh: the active profile
envmgr refresh --shell powershell | Invoke-Expression   # PowerShell
```

A pinned shell (`envmgr use`) stays pinned, a following shell keeps following.
`envmgr refresh <other>` for a profile this shell does not have only refreshes
its offline cache.

## Check

```bash
envmgr config status            # every profile with a config-server source
envmgr config status dev --json # one profile, machine-readable
```

It shows where the key comes from, whether the server is trusted for
`ENVMGR_CONFIG_API_KEY`, the HTTP status, whether the key is accepted, the
variable count, the skipped names and the cache age; never values or keys.
Exit 1 when any profile has a problem. It never writes the offline cache; it
records the key state and the result in the status files
(`<ENVMGR_HOME>/cache/config/*.status.json`), so a parent's admin panel shows
this machine's view of the source. For a source a parent set it also prints
`set by: your parent (accepted)` or `(not accepted: run ...)`.

## A source your parent set (admin panel phase G)

When a parent attached the source from its panel (`envmgr profile show dev`
says `set by your parent`), the profile fetches only after both of these:

```bash
envmgr profile show dev --reveal   # look at the values your parent chose
envmgr config login --profile dev  # a key for exactly this server, app and env
envmgr config accept dev           # asks again after every change your parent makes
```

`ENVMGR_CONFIG_API_KEY` and a server-wide key are never used for such a source.
`envmgr config detach dev` removes the source (yours or your parent's) and keeps
the local variables. Full steps: `config-source-from-panel.md`.

## Named servers, reading values and the prompt

```bash
envmgr config server add home --url https://config.example.com   # first one becomes current
envmgr config server add lab  --url https://lab.example.com
envmgr config server use lab
envmgr config server current
envmgr config login billing-service/dev                           # key for the current server
envmgr config get --app billing-service --env dev database.host
envmgr config get --app billing-service --env dev --format yaml --server home
```

Prompt indicator, added at the end of the shell rc file:

```bash
eval "$(envmgr prompt zsh)"      # or: eval "$(envmgr prompt bash)"
```

```fish
envmgr prompt fish | source
```

```powershell
envmgr prompt powershell | Out-String | Invoke-Expression
```

`export ENVMGR_CONFIG_SERVER=<name>` switches one shell only.

## Troubleshooting

- `no API key ... run "envmgr config login --profile dev"`: step 2 (or the env var) is missing.
- `rejected the API key (HTTP 401/403)`: wrong, revoked or out-of-scope key; log in again (`envmgr config login --profile dev`).
- `not found on the config server`: the app or the env override does not exist
  (the server never falls back to defaults).
- `plain http is only allowed for localhost`: use the https URL.
- `config server <host> does not resolve to a loopback address; plain http is
  only allowed on this machine`: a plain-http server is dialed on loopback
  addresses only and never through a proxy, so a `*.localhost` name that
  resolves elsewhere stops working; use https or `http://127.0.0.1:<port>`.
- `... its config-server source and its values were set by your parent ...`
  or `... such a source uses only a key stored for exactly <app>/<env> ...`:
  see "A source your parent set".
- `using the cached copy`: the server is unreachable/5xx; values may be stale.
- `$ENVMGR_CONFIG_API_KEY is set but not sent to this server`: set
  `ENVMGR_CONFIG_URL` to the profile's server or list it in
  `ENVMGR_CONFIG_TRUSTED_SERVERS` (`envmgr config status` shows
  `env-withheld`).
- A value changed on the server but not in the shell: `envmgr refresh`.

## Try it without a real server

Run any local HTTP server that answers `GET /config/billing-service/dev?format=env`
with `KEY=value` lines when the `X-Api-Key` header is right, then use
`--server http://127.0.0.1:<port>` with a throwaway `ENVMGR_HOME`:

```bash
export ENVMGR_HOME=$(mktemp -d) ENVMGR_CONFIG_API_KEY=cfs_demo ENVMGR_CONFIG_URL=http://127.0.0.1:PORT
envmgr profile add dev --from-config billing-service/dev --server http://127.0.0.1:5099
```

Stop the server and run `envmgr use dev` again to see the cached fallback.
