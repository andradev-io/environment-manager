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

## Use

```bash
eval "$(envmgr use dev)"        # exports the merged vars (remote base, local overrides win)
eval "$(envmgr deactivate)"     # restores the previous values, no network needed
envmgr run dev -- ./my-tool     # one command only
envmgr set dev NAME value       # local override of a remote value
```

PowerShell: `envmgr use dev --shell powershell | Invoke-Expression`.

## Troubleshooting

- `no API key ... run "envmgr config login"`: step 2 (or the env var) is missing.
- `rejected the API key (HTTP 401/403)`: wrong, revoked or out-of-scope key; log in again.
- `not found on the config server`: the app or the env override does not exist
  (the server never falls back to defaults).
- `plain http is only allowed for localhost`: use the https URL.
- `using the cached copy`: the server is unreachable/5xx; values may be stale.

## Try it without a real server

Run any local HTTP server that answers `GET /config/billing-service/dev?format=env`
with `KEY=value` lines when the `X-Api-Key` header is right, then use
`--server http://127.0.0.1:<port>` with a throwaway `ENVMGR_HOME`:

```bash
export ENVMGR_HOME=$(mktemp -d) ENVMGR_CONFIG_API_KEY=cfs_demo ENVMGR_CONFIG_URL=http://127.0.0.1:PORT
envmgr profile add dev --from-config billing-service/dev --server http://127.0.0.1:5099
```

Stop the server and run `envmgr use dev` again to see the cached fallback.
