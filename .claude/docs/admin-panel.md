# Admin panel: web UI, API and webhooks on the parent hub

Owner request (2026-12-05): one management interface that every machine connects to, showing everything configured on each machine and changing it from a web UI and an HTTP API with webhooks. Design: `../plans/admin-panel.md`; phase plans and status: `admin-panel-phase-*.md` and `admin-panel-progress.md` in `../plans/`.

## Architecture

`envmgr parent serve` runs three listeners:

| Listener | Default address | Serves | Auth |
| --- | --- | --- | --- |
| child (public) | `127.0.0.1:7777` | `/v1/agent/*`, `/v1/enroll` — nothing else | per-child bearer credential |
| admin (loopback) | random loopback port | `/admin/v1/*` for the local CLI | per-start admin token |
| web (panel) | off unless `--web`; `127.0.0.1:7780` | `/api/v1/*` and the embedded SPA — never `/v1/agent/*` | session cookie + CSRF |

TLS: the hub's own certificate by default (browser warns; the fingerprint is printed at start), or `--web-cert`/`--web-key` for a real one. Hard rule: each listener has its own `http.ServeMux`; the web listener never serves agent routes and the child listener never serves the panel.

## Phases

Each phase is releasable on its own; status per step is tracked in `../plans/admin-panel-progress.md`.

- **A — background service and inventory** (built on branch `phase-a`): `envmgr parent service install|uninstall|status` and the same for `agent` (Windows scheduled task or service via `--mode`, systemd user unit, launchd agent; tested with fakes only); the `inventory` capability grant (default-on for new invites, `parent invite --no-inventory` opts out); the `inventory` operation on the child (system info, profile names and variable names, hosts block, dotfiles summary, packages check — never values or secret references); periodic upload on connect, every 10 minutes (hash-only when nothing changed) and after a local change (dirty flag); hub storage in `parent/inventory.json`; `envmgr parent inventory <agent>` CLI. See `../instructions/admin-init.md` for the panel setup, `remote.md` for the remote model.
- **B — web listener, login, read-only panel** (built on branch `phase-a`): `envmgr parent admin init` (argon2id password, in-house RFC 6238 TOTP with a terminal QR, ten one-time bcrypt-hashed recovery codes); login with in-memory sessions (30 min idle, 12 h absolute), CSRF double-submit, lockout per IP and per account; read-only `/api/v1` (machines, inventory, masked profiles; secret-reference profiles shown locked); value reveal behind a TOTP re-check through the new `reveal` child operation (never for references, never logged, no-cache response); the `panel/` React + MUI app embedded with `go:embed`, placeholder page when not built, `make panel` builds it into `internal/web/dist`.
- **C — writes, audit log, tags and fan-out, grant removal** (in progress): C1 design note (`../plans/admin-panel-phase-C.md`) and C2 shipped 2026-12-07: profile writes through the hub relay — `PUT /api/v1/machines/{machine}/profiles/{profile}` (create/overwrite, vars only, no hosts entries), `POST .../set` and `.../unset`, `DELETE .../profiles/{profile}`; each builds the same allow-listed `remote.Job` the `envmgr parent` CLI builds and relays through `Hub.Relay` (`internal/web/api_writes.go`), with hub-side fast rejection (unknown machine 404, offline 409, ro-role 403, secret-reference profile 400 via cached inventory) and the child re-checking role, grants and references (defense in depth); the panel gained set-variable and delete dialogs. C3-C7 are built on branches pending merge and test: hosts writes and apply/unapply behind the `hosts` grant (apply/unapply with a TOTP re-check, `dryRun` diffs); an append-only JSONL audit log (`parent/audit.jsonl`, 1 MiB rotation keeping current + 4, names never values, reveal audited too, `GET /api/v1/audit`); machine tags (`parent/tags.json`) and fan-out with offline machines listed as skipped; profile templates (`parent/templates.json`, values stored but never echoed back); grant removal `DELETE /api/v1/machines/{machine}/grants/{cap}` behind a TOTP re-check — adding a grant from the panel is impossible by design (no add-grant endpoint exists).
- **D — API tokens with scopes, idempotency, signed outgoing webhooks** (built, not yet merged/tested): API tokens (`envmgr_` + 64 hex chars, bcrypt cost 10, expiry required at create, max 20 active, shown once, stored hashed in `parent/tokens.json`) with scopes `read`, `profiles:write`, `hosts:write`, `dotfiles:write` (phase E), `packages:request` (phase F), `webhooks:admin`; a `withAuth` middleware accepts `Authorization: Bearer` tokens against one route→scope table (no session, no CSRF — the credential is never ambient) and falls through to the unchanged session+CSRF flow; tokens never reach login/logout, reveal, grant removal or the token endpoints themselves. `Idempotency-Key` on state-changing `/api/v1` writes: same key + same body replays the stored response verbatim (`Idempotency-Replayed: true`, handler not invoked), same key + different body is 409, in-memory with a 24 h TTL and 1000 entries per requester. Outgoing webhooks: subscriptions in `parent/subscriptions.json` with a per-subscription HMAC signing secret shown once, deliveries logged per attempt in `parent/deliveries.jsonl` (1 MiB rotation, current + 4), signed `X-Envmgr-Signature: t=<unix>,v1=<hex HMAC-SHA256>` over `<t>.<raw body>`, HTTPS-only targets (loopback HTTP allowed, re-checked per attempt), redirects refused, 5 s per attempt, exponential retries up to a 24 h window then `failed`, max 4 in-flight per subscription, best-effort (events dropped and logged when the 256-slot queue is full). Events (names only, never values): `machine.online`, `machine.offline`, `machine.inventory_changed`, `profile.changed`, `hosts.changed`, `admin.login_failed`, `operation.failed`; `dotfiles.changed` and `packages.*` are accepted in subscriptions but not emitted until phases E/F. CLI `envmgr parent token create|list|revoke` and `envmgr parent webhook add|list|remove|deliveries`.
- **E — remote dotfiles behind the `dotfiles` grant, plan ids** (planned).
- **F — package requests with local approval behind the `packages` grant** (planned).

## API

All endpoints live under `/api/v1` behind session + CSRF double-submit (`POST /api/v1/login` excluded; every state-changing method requires the CSRF header). Phase B surface: `POST /login`, `POST /logout`, `GET /machines`, `GET /machines/{name}`, `GET /machines/{name}/inventory`, `GET /profiles`, `GET /profiles/{name}`, `POST /profiles/{name}/reveal` (TOTP re-check).

Phase C writes (C2 shipped 2026-12-07, `internal/web/api_writes.go`): each builds the same allow-listed `remote.Job` the `envmgr parent` CLI builds and relays it through `Hub.Relay`; mutations answer `200 {"ok":true}` or the standard `{"error":"..."}` (404 unknown machine or profile, 409 agent offline, 403 read-only role or missing grant, 400 child refusal incl. secret-reference profiles, 504 relay timeout, 500 transport error):

```
PUT    /api/v1/machines/{machine}/profiles/{profile}          body {"vars": {"K":"V", ...}} — create or overwrite; hosts entries cannot come from the panel
POST   /api/v1/machines/{machine}/profiles/{profile}/set      body {"variable": "K", "value": "V"}
POST   /api/v1/machines/{machine}/profiles/{profile}/unset    body {"variable": "K"}
DELETE /api/v1/machines/{machine}/profiles/{profile}
```

Landing with C3-C7 (paths per `../plans/admin-panel-phase-C.md` section 2, to be verified against the code at integration):

```
POST   /api/v1/machines/{machine}/profiles/{profile}/apply    (C3 hosts apply-profile; TOTP re-check; needs the hosts grant)
POST   /api/v1/machines/{machine}/hosts/apply                 (C3 hosts unapply; TOTP re-check)
POST   /api/v1/machines/{machine}/hosts                       (C3 add entry {ip, hostnames, group, dryRun})
DELETE /api/v1/machines/{machine}/hosts/{hostname}            (C3 remove entry {group, dryRun})
POST   /api/v1/machines/{machine}/hosts/{group}/enabled       (C3 enable/disable a group)
GET    /api/v1/audit                                           (C4 audit log, read-only, ?limit=&before=)
GET|POST /api/v1/tags                                          (C5 list tags / replace a machine's tag set)
POST   /api/v1/fanout/use|unset|delete|push-template          (C5 fan-out by tags, per-machine results, offline machines skipped)
GET /api/v1/templates; PUT|DELETE /api/v1/templates/{name}; POST /api/v1/fanout/push-template   (C6 templates)
DELETE /api/v1/machines/{machine}/grants/{cap}                 (C7 grant removal, TOTP re-check; no add-grant endpoint exists)
```

Phase D tokens (session+CSRF; the plaintext token is returned only at create):

```
POST   /api/v1/tokens                        body {name, scopes, expires} → 201 {token, info} — plaintext shown once
GET    /api/v1/tokens                        — name, prefix (12 chars incl. envmgr_), scopes, created, expires, last-used
DELETE /api/v1/tokens/{name}                 — revocation is immediate; creating a duplicate active name is 409
```

Phase D webhooks (scope `webhooks:admin`; the signing secret is returned only at create):

```
GET|POST /api/v1/webhooks/subscriptions                      POST → 201 with the secret shown once
DELETE  /api/v1/webhooks/subscriptions/{id}
GET     /api/v1/webhooks/subscriptions/{id}/deliveries       — attempt records, never payload bodies
POST    /api/v1/webhooks/deliveries/{id}/resend              — re-queues the stored payload with a fresh signature
```

Token-authenticated requests send `Authorization: Bearer envmgr_...`; the `withAuth` middleware verifies the hash, expiry and scope (one route-scope table next to the routes; a test iterates every registered route to prove coverage) and serves the request without session or CSRF — the credential is never ambient, so a forged cross-site request cannot carry it. Without the header, the existing session+CSRF flow applies unchanged; `POST /api/v1/login` stays session-only. State-changing requests may carry an `Idempotency-Key`: same key + same body SHA-256 replays the stored response verbatim with `Idempotency-Replayed: true` and the handler is not invoked; same key + different body is `409 {"error": "idempotency key reused with a different request"}`; no header is the normal apply.

## Owner decisions (2026-12-05/06)

- The panel lives inside `parent serve`; children that already joined appear without new pairing.
- Packages are a **request** only: nothing installs until a person approves it on that machine. No unattended installs.
- The panel can only **remove** grants; adding one needs the person at the child (`envmgr agent allow ...`) or a new invite.
- Values shown only after a reveal that re-asks TOTP; secret references never reach the parent.
- Dependencies: `golang.org/x/crypto` (argon2id) allowed; TOTP and the terminal QR written in-house; no SQLite — JSON/JSONL files; `react-router-dom` for the panel (the only npm addition over `site/`).
- LAN/VPN first; non-loopback web bind refused until the admin exists with TOTP.
- One admin user.

## Security model

- Sessions: `HttpOnly; Secure; SameSite=Strict` cookie, random 32-byte id, idle 30 min, absolute 12 h, CSRF token on every write. Sessions are in-memory only: a hub restart forces re-login.
- Lockout: per IP (exponential backoff after 5 failures) and per account (15-minute lock after 10), mirroring the enrollment lockout.
- TOTP: ±1 step tolerance; the matched step is tracked so the same code cannot be replayed within the window.
- Reveal attempts are rate-limited separately from login: 5 consecutive TOTP failures destroy the session, and per-session/per-IP exponential backoff answers 429 (locked out) with the same generic message; success resets the counters.
- The web listener refuses a non-loopback bind until `admin-creds.json` with a TOTP secret exists.
- Inventory, profiles, audit and webhooks never carry values; the only paths that touch a value are the reveal endpoint (which re-asks TOTP, refuses reference profiles on both hub and child, and sets no-cache headers) and the phase C writes, whose values travel request-body-to-child only.
- Phase C writes: a value is never logged, never audited, never stored on the hub and never in a response; hub and web logs carry machine/op/profile/variable names only.
- Phase C TOTP re-checks, replay-protected via `ClaimTOTPStep`: reveal (existing), hosts apply/unapply (C3) and grant removal (C7).
- The audit log (`parent/audit.jsonl`) is 0600, append-only, rotated at 1 MiB (current + 4 kept) and records names and results, never values; reveal is audited too (who saw what variable, when — not the value).
- No add-grant endpoint exists: the panel can only remove a grant; adding one needs the person at the child (`envmgr agent allow ...`) or a re-invite, so a stolen session cannot widen what a machine accepts.
- API tokens (phase D): `envmgr_` + 64 hex chars, bcrypt cost 10, expiry required at create (30d/90d/365d or ISO date; no never-expiring tokens), max 20 active, shown once and stored hashed (`tokens.json` holds hashes only, its own `tokens.lock`); listing serves name/prefix/scopes/dates — never the token or its hash; revocation is immediate. Scopes `read`, `profiles:write`, `hosts:write`, `dotfiles:write` (E), `packages:request` (F), `webhooks:admin`; tokens never reach login/logout, reveal, grant removal or the token endpoints themselves.
- Bearer-token requests skip session and CSRF by design: the `Authorization` header is never attached by a browser, so the credential is not ambient and cross-site forgery cannot carry it. Cookie-session writes keep CSRF unchanged; `POST /api/v1/login` stays session-only.
- Webhook targets: HTTPS only (plain HTTP only to loopback, re-checked per attempt), redirects refused, 5 s per attempt — a subscription URL cannot become an SSRF redirect chain.
- Webhook signatures: `X-Envmgr-Signature: t=<unix>,v1=<hex HMAC-SHA256>` over `<t>.<raw body>` with the per-subscription secret; receivers verify with a constant-time compare and reject `|now - t| > 5 min` (replay window).
- Webhook payloads and `deliveries.jsonl` carry ids and names only, never values or secret references; the signing secret is shown once and never served back.
- `parent serve` prints the certificate fingerprint; treat the panel host as a secret holder (its files are 0600).

## Storage

All under `<ENVMGR_HOME>/parent/`, JSON with atomic writes: `admin-creds.json` (password hash, TOTP secret, recovery-code hashes), `inventory.json` (latest inventory per child), `admin.json` (gains `webAddr`), plus the existing `agents.json`/`invites.json`/`agents-seen.json`. Phase C adds `audit.jsonl` (append-only), `tags.json`, `templates.json`. Phase D adds `tokens.json` (hashes only, 0600, atomic write, dedicated `tokens.lock`), `subscriptions.json` (+ `subscriptions.lock`; the signing secret is stored in clear so the hub can sign) and `deliveries.jsonl` (append-only, 1 MiB rotation keeping current + 4). The idempotency cache is in-memory only (24 h TTL, 1000 entries per requester) and never touches disk.

## Tests

```sh
go test ./internal/admin/ ./internal/web/ ./internal/webhooks/ ./internal/remote/ ./commands/envmgr/parent/ ./commands/envmgr/join/
cd panel && npm test
```

Go tests use a real hub on `127.0.0.1:0` with temp `ENVMGR_HOME` (the same pattern as `internal/remote`); `internal/admin` tests cover argon2id verify, the TOTP window, session timeouts, CSRF and lockout; the panel has vitest behaviour tests plus typecheck and lint. Service install is tested with fakes only.

## Limits

- Sessions and lockout state are in-memory: a hub restart logs the admin out and clears lockouts.
- One admin; no multi-user roles.
- No value from a child ever reaches the parent's disk (reveal is relayed live and returned once); phase C adds the parent-side template store (C6), whose values are stored on the parent but never echoed back.
- The panel is desktop-first; the UI build is a separate npm step (`make panel`), and a Go build without it serves a placeholder page.
- The idempotency cache is in-memory: a hub restart loses it, so a caller that kept no record must re-send (which applies again, the pre-feature behavior).
- Max 20 active API tokens; expiry is required, so no token outlives its date.
- Webhook deliveries are best-effort: events are dropped and logged when the 256-slot queue is full; failed deliveries retry with backoff until 24 h since the first attempt and are then marked `failed`.
