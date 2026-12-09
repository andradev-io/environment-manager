# Admin panel: web UI, API and webhooks on the parent hub

Owner request (2026-12-05): one management interface that every machine connects to, showing everything configured on each machine and changing it from a web UI and an HTTP API with webhooks. Design: `../plans/admin-panel.md`; phase plans and status: `admin-panel-phase-*.md` and `admin-panel-progress.md` in `../plans/`.

Status (2026-12-09): phases A to C are merged on `main`; the formal review of phase C (C10) is still open. Phase D's first version is on `main` (commit `aab6add`); its fix round is done on branch `phase-d` and not merged. The formal code and security review, CI on Linux, macOS and Windows, the owner's go and the merge are pending. This page describes branch `phase-d`. Nothing of the panel is in a release yet (latest release: `v1.0.0-beta.5`).

## Architecture

`envmgr parent serve` runs three listeners:

| Listener | Default address | Serves | Auth |
| --- | --- | --- | --- |
| child (public) | `127.0.0.1:7777` | `/v1/enroll` and `/v1/agent/*` (poll, result, ping, leave, inventory upload) — nothing else | per-child bearer credential |
| admin (loopback) | random loopback port | `/admin/v1/*` for the local CLI | per-start admin token |
| web (panel) | off unless `--web`; `127.0.0.1:7780` (`--web-addr`) | `/api/v1/*` and the embedded SPA — never `/v1/agent/*` | session cookie + CSRF, or an API token (`Authorization: Bearer`) |

TLS: the hub's own certificate by default (browser warns; the fingerprint is printed at start), or `--web-cert`/`--web-key` for a real one; TLS 1.2 or newer. Hard rule: each listener has its own `http.ServeMux`; the web listener never serves agent routes and the child listener never serves the panel.

The web server allows 10 s for the request header and 30 s for the whole request, 64 KiB of headers, and closes idle connections after 60 s. It has no write timeout on purpose: a fan-out relays to its machines one after another, each up to the hub's 15 s relay timeout, and a write timeout would drop the answer after the changes were made (`internal/web/server.go`).

The webhook dispatcher runs inside `parent serve` with or without `--web`: the hub itself emits the machine and operation events.

## Phases

Each phase is releasable on its own; status per step is tracked in `../plans/admin-panel-progress.md`.

- **A — background service and inventory** (merged): `envmgr parent service install|uninstall|status` and `envmgr agent service install|uninstall|status` (systemd user unit, launchd agent, Windows scheduled task; `--mode service` registers a Windows service, but envmgr does not answer the Windows service manager yet, so that mode is untried; tested with fakes only; a service installed while `ENVMGR_HOME` is set runs on that home on every platform, passed as `--home`, which `parent serve` and `agent run` accept; details in `remote.md`, "Background service"). On `main` these two command groups, `envmgr parent admin` and phase D's `parent token` and `parent webhook` are built but not attached to the CLI (the commands do not run); the phase D fix round on branch `phase-d` attached them. The `inventory` capability grant (default-on for new invites, `parent invite --no-inventory` opts out); the `inventory` operation on the child (system info, profile names and variable names, hosts block, dotfiles summary, packages check — never values or secret references). The child uploads it on connect, after every parent job that changed the machine, and every 10 minutes when it changed (an unchanged inventory is not sent; a change made locally on the child is picked up by the 10-minute check; the hub limits uploads per machine, see "Limits"). The hub computes the content hash itself, never trusting the child's, and stores the latest upload in `parent/inventory.json`. `envmgr parent inventory <agent>` prints it, or the child's live answer when the hub has no stored copy (`remote.md`, "Inventory"). See `../instructions/admin-init.md` for the panel setup, `remote.md` for the remote model.
- **B — web listener, login, read-only panel** (merged): `envmgr parent admin init` (argon2id password, in-house RFC 6238 TOTP with a terminal QR, ten one-time bcrypt-hashed recovery codes); login with in-memory sessions (30 min idle, 12 h absolute), CSRF double-submit, lockout per IP and per account; read-only `/api/v1` (machines, inventory, masked profiles; secret-reference profiles shown locked); value reveal behind a TOTP re-check through the `reveal` child operation (never for references, never logged, no-cache response); the `panel/` React + MUI app embedded with `go:embed`, placeholder page when not built, `make panel` builds it into `internal/web/dist`.
- **C — writes, audit log, tags and fan-out, templates, grant removal** (merged on `main` 2026-12-07; formal review C10 open): profile and hosts writes through the hub relay, hosts apply/unapply behind the `hosts` grant and a TOTP re-check, an append-only audit log, machine tags and fan-out by tag, profile templates stored on the parent, and grant removal behind a TOTP re-check. Adding a grant from the panel is impossible by design. The phase D fix round changed parts of it: tokens never reach tag and template writes or hosts apply/unapply, every write is audited with its caller, audit paging, template `null` values and `?create=1`. Design note: `../plans/admin-panel-phase-C.md`.
- **D — API tokens with scopes, idempotency, signed outgoing webhooks** (first version on `main`; fix round done 2026-12-09 on branch `phase-d`; formal review and merge pending): API tokens, the `Idempotency-Key` layer and webhooks, all described below. The fix round's decisions D1-D21 are recorded in `../plans/admin-panel-phase-D.md` for the owner to confirm.
- **E — remote dotfiles behind the `dotfiles` grant, plan ids** (planned; design note `../plans/admin-panel-phase-E.md` drafted).
- **F — package requests with local approval behind the `packages` grant** (planned; design note `../plans/admin-panel-phase-F.md` drafted).

## API

Errors are `{"error":"<message>"}`; the messages quoted here are exact.

### Request handling

Every `/api/v1` request passes, in this order:

1. **Body cap**: 1 MiB, 16 KiB for `POST /api/v1/login`. A declared `Content-Length` over the cap is refused before authentication; a body that turns out longer while it is read gets the same answer: 413 `request body too large`.
2. **Authentication** (`withAuth`, `internal/web/middleware.go`). A request with an `Authorization: Bearer ...` header (the scheme name in any case) takes the token path; every other request takes the session path. A Bearer header never falls back to the cookie.
   - Session path: `POST /api/v1/login` passes as is. Every other route needs the `envmgr_session` cookie (else 401 `unauthenticated`), and every POST, PUT, DELETE or PATCH also an `X-CSRF-Token` header matching the `envmgr_csrf` cookie (else 403 `invalid CSRF token`).
   - Token path: see "API tokens".
3. **Idempotency-Key layer**, only for an authenticated caller (D1); see "Idempotency-Key".
4. **The route.** JSON bodies are decoded strictly: an unknown field, or anything after the JSON value, is 400 `invalid request body`. Path segments are checked before any use: an invalid `{machine}` is 400 `invalid machine name`.

### Routes, token scopes and idempotency

One table in `internal/web/handler.go` (`apiRouteRules`) gives every route the scope a token needs and, for a write, its idempotency policy. The rule is looked up through the API mux's own match, so no second path matcher can drift. A route without an entry is closed to tokens, and a test fails when a registered route has no entry.

| Routes | Token scope | Idempotency-Key |
| --- | --- | --- |
| `GET /api/v1/machines`, `/machines/{name}`, `/machines/{name}/inventory`, `/profiles`, `/profiles/{name}`, `/audit`, `/tags`, `/templates` | `read` | not used (reads) |
| `PUT` and `DELETE /api/v1/machines/{machine}/profiles/{profile}`; `POST .../profiles/{profile}/set` and `.../unset` | `profiles:write` | cached |
| `POST /api/v1/fanout/use`, `/fanout/unset`, `/fanout/delete`, `/fanout/push-template` | `profiles:write` | cached |
| `POST /api/v1/machines/{machine}/hosts`; `DELETE .../hosts/{hostname}`; `POST .../hosts/{group}/enabled` | `hosts:write` | cached |
| `GET /api/v1/webhooks/subscriptions` and `GET .../subscriptions/{id}/deliveries` | `webhooks:admin` | not used (reads) |
| `POST /api/v1/webhooks/subscriptions` | `webhooks:admin` | marker |
| `DELETE /api/v1/webhooks/subscriptions/{id}`; `POST /api/v1/webhooks/deliveries/{id}/resend` | `webhooks:admin` | cached |
| `POST /api/v1/login`, `POST /api/v1/logout`, `POST /api/v1/profiles/{name}/reveal` | never for tokens | ignored |
| `POST .../profiles/{profile}/apply`, `POST .../hosts/apply`, `DELETE .../grants/{cap}`, `POST /api/v1/tags`, `PUT` and `DELETE /api/v1/templates/{name}`, `DELETE /api/v1/tokens/{name}` | never for tokens | cached |
| `POST /api/v1/tokens` | never for tokens | marker |
| `GET /api/v1/tokens` | never for tokens | not used (read) |

The never-for-tokens rows are the owner's rule (no login, no values, no grant changes, no token management) plus D11: every TOTP-gated action (hosts apply and unapply) and the hub-side tag and template writes, because tags decide where a fan-out lands. Fan-out and template push stay under `profiles:write`. A token on a never route gets 403 `not available to API tokens`, and every one of these handlers except login and logout refuses a token again itself (grant removal at its TOTP re-check). `dotfiles:write` and `packages:request` can be granted, but no route uses them yet (phases E and F).

### Login, logout and the TOTP re-check

- `POST /api/v1/login` `{"password":"...","totpCode":"..."}` (or `"recoveryCode"` instead of `totpCode`) answers 200 `{"csrfToken":"..."}` and sets both cookies (`HttpOnly; Secure; SameSite=Strict` for the session; the CSRF cookie is readable by the panel's script). A wrong password or code is 401 `invalid credentials`, which does not say which part was wrong. Both codes at once is 400 `provide either totpCode or recoveryCode, not both` and is not counted. While the IP (backoff after 5 failures) or the account (15-minute lock after 10) is locked: 429 with `Retry-After`. Every counted failure emits `admin.login_failed`; during a lock only the first refused attempt does.
- The client address is the TCP peer; `X-Forwarded-For` is ignored.
- `POST /api/v1/logout` ends the session.
- TOTP re-check: reveal, hosts apply/unapply (not their dry runs), grant removal and token create re-ask the current code, in `totpCode` (`totp` for token create). A missing code is 400 `totpCode is required` (`totp is required` for token create; reveal answers `machine, variable and totpCode are required`); a wrong or already used one is 401 `invalid TOTP code`. Five consecutive failures end the session, and then the session and the client IP wait 1 s, doubling with each further failure up to 60 s (429 `invalid TOTP code` with `Retry-After`); a correct code resets the count. Within a session a TOTP step passes once (an older step is refused too); the step a login used is claimed for the new session, so the first re-check cannot reuse the login code. An API token gets 403 `not available to API tokens` before the limiter is consulted, so token requests can never lock the admin out. The panel shows a 401 `invalid TOTP code` in its dialog instead of logging out.

### Machines, profiles and reveal

- `GET /api/v1/machines` answers `{"machines":[{name, role, caps, enrolledAt, lastSeen?, online, system?}]}`; `caps` is always present (`[]` when none). `GET /api/v1/machines/{name}` adds `inventory` (404 `machine not found`); `GET /api/v1/machines/{name}/inventory` answers the stored inventory (404 `no inventory collected`).
- `GET /api/v1/profiles` and `GET /api/v1/profiles/{name}`: profile names and variable names per machine, never values; secret-reference profiles are `locked`.
- `POST /api/v1/profiles/{name}/reveal` `{machine, variable, totpCode}` answers 200 `{"value":"..."}` with `Cache-Control: no-store, no-cache`. Before the TOTP re-check: 400 `machine, variable and totpCode are required`, 400 `invalid machine name`, 400 `invalid profile or variable name`. After it, checked against the stored inventory: 404 `machine not found` (unknown, revoked, or no stored inventory), 404 `profile not found`, 400 `profile has secret references; values cannot be revealed`. The value comes live from the child (`reveal` operation), is returned once and is never logged or stored. Every attempt that passed the TOTP check is audited (`profiles.reveal`, names only).

### Profile and hosts writes (phase C)

Each write builds the same allow-listed `remote.Job` the `envmgr parent` CLI builds and relays it through `Hub.Relay` (`internal/web/api_writes.go`, `api_hosts.go`). Profile writes answer 200 `{"ok":true}`; hosts writes 200 `{"ok":true,"hosts":{...}}` with the child's diff.

```
PUT    /api/v1/machines/{machine}/profiles/{profile}          {"vars": {"K": "V"}}  create or replace the variables
POST   /api/v1/machines/{machine}/profiles/{profile}/set      {"variable": "K", "value": "V"}
POST   /api/v1/machines/{machine}/profiles/{profile}/unset    {"variable": "K"}
DELETE /api/v1/machines/{machine}/profiles/{profile}
POST   /api/v1/machines/{machine}/hosts                       {"ip", "hostnames", "group", "dryRun"}
DELETE /api/v1/machines/{machine}/hosts/{hostname}            {"group", "dryRun"}  group "" removes the name from every user group
POST   /api/v1/machines/{machine}/hosts/{group}/enabled       {"enable": true|false, "dryRun"}
POST   /api/v1/machines/{machine}/profiles/{profile}/apply    {"totpCode", "dryRun"}  apply the child's own profile's hosts entries
POST   /api/v1/machines/{machine}/hosts/apply                 {"totpCode", "dryRun"}  UNAPPLY: removes the applied profile's group
DELETE /api/v1/machines/{machine}/grants/{cap}                {"totpCode"}  cap: hosts or inventory
```

- `POST .../hosts/apply` runs the unapply operation; the path name is kept for compatibility and is a known oddity.
- `PUT` keeps the child's hosts entries and its config-server source (D21): the panel and template push send variables only. A job that carries hosts entries (`envmgr parent push`) still replaces them, and a new profile is built from the job alone. A child older than the fix round still replaces the whole profile.
- Hub-side refusals: 404 `machine not found`, 409 `agent is offline`, 403 read-only role or missing `hosts` grant (the hub's error text), 400 `profile has secret references; the panel cannot change it (manage it on the machine)` (from the cached inventory), 504 `agent did not answer in time`, 500 `internal error` (anything else, including a child whose queue already holds 8 jobs). The child checks role, grants and references again; its own refusal is 400 (403 for a missing grant, 404 for not found) with its text cleaned and capped (control characters become spaces).
- Hosts apply/unapply are session-only and ask TOTP only for the real write. Add, remove and group need no TOTP (phase C design, kept on purpose). Dry runs are not audited.
- Grant removal: only `hosts` and `inventory` (else 400 `this grant cannot be removed from the panel (only hosts and inventory)`); 404 `machine not found` or `the machine does not hold this grant`. The hub enforces the removal at once; removing `inventory` also deletes the stored inventory (if that fails, the removal still stands: 200, audited `ok`, the detail in the hub log), and a pending trailing `machine.inventory_changed` for the machine is skipped when it falls due (see "Webhooks"). The child is not told: it keeps the grant in its `parent.json`. A removed grant comes back only by revoking the child and inviting it again with the grant (`envmgr parent revoke <agent>`, `envmgr parent invite --name <agent> --allow-hosts` — inventory is on unless `--no-inventory` — then `envmgr join <code> --force` on the child). `envmgr agent allow` does not exist yet; phases E and F plan it for the `dotfiles` and `packages` grants only.

### Audit log

`GET /api/v1/audit?limit=&before=` answers `{"entries":[...],"next":"<cursor>"}`, newest first, across the current file and the rotated ones. `limit` is 1 to 1000 (default 200; else 400 `limit must be between 1 and 1000`). To page, send the `next` value as `before`; `next` is left out on the last page. The cursor is opaque to clients: `<file id>.<line index>.<anchor>`, where the file id is a hash of the file's first line (it must still match) and the anchor names the file by its place in the rotation set, so paging stays in the right file when the current file rotates between two pages or two files start with the same line. A malformed cursor, one in the older two-part form, or one whose file was trimmed away by rotation or may have been, is 400 `invalid or expired cursor`; a client must then start again from the newest page (in the panel: Newest; a failed export is simply run again). The panel pages with it and exports every entry as JSON Lines; there is no raw-file export route.

Every state-changing panel or API action writes one entry (D12): `{ts, who, machine, op, profile, variable?, tags?, group?, target?, result, error?}`. `who` is `admin` for the session or `token:<name>`; `result` is `ok` or `error`. Ops: `profiles.put|set|unset|delete|reveal`, `hosts.add`, `hosts.remove`, `hosts.group.enable|disable`, `hosts.apply-profile`, `hosts.unapply`, `grants.remove`, `tags.set`, `templates.create|put|delete`, `fanout.set|unset|delete|put` (one entry per machine; one entry without a machine when no machine matched or the tags could not be read), `tokens.create|revoke`, `webhooks.subscription.create|delete`, `webhooks.delivery.resend`, `dotfiles.pull|link|unlink`. A fan-out whose tags cannot be read (`tags.json`, or `agents.json`, which it reads to keep only enrolled machines) writes its one entry without a machine with result `error` and the error `internal error`; the entry names the profile (for a push, the template name), the variable (for `fanout.set` and `fanout.unset`) and the tags. A template push that fails before its fan-out writes one such `fanout.put` entry too, with the template name as `profile` and the tags: the error is `template not found` for an unknown template (404) and `internal error` when `templates.json` cannot be read (500). Entries carry names and results, never values (not even the IP of a hosts entry). Every text field is cut to 256 bytes and control, format and line-separator characters become spaces; at most 16 tags. No entry is written for login and logout, for requests refused before the route runs (401, 403, 413, 429, and the Idempotency-Key layer's 400 and 409), for an Idempotency-Key replay, for a missing or failed TOTP re-check (400, 401, 429), for requests refused by input validation (400) or for dry runs.

The panel keeps a copy of the op list in `panel/src/test-utils/hubAuditOps.ts` (`HUB_AUDIT_OPS`), and its audit fixtures use only those ops. `TestPanelAuditOpsMatchTheHub` (`internal/web/audit_ops_panel_test.go`) collects the ops the handlers in `internal/web` write from their source, and fails when `HUB_AUDIT_OPS` or the op list above differs from them, or when it cannot follow a handler's op to a string literal or constant. A new or renamed op therefore goes into the handler, `HUB_AUDIT_OPS` and the list above. The test reads that list from this section's sentence that starts with `Ops:`, so keep its form: each op in backticks, `a.b|c` for alternatives, and no period followed by a space before the sentence ends.

### Tags, fan-out and templates

```
GET    /api/v1/tags                                  {"tags": {"<machine>": ["work"]}}
POST   /api/v1/tags                                  {"machine", "tags"}  replace one machine's tags (at most 8)
POST   /api/v1/fanout/use                            {"tags", "profile", "variable", "value"}
POST   /api/v1/fanout/unset                          {"tags", "profile", "variable"}
POST   /api/v1/fanout/delete                         {"tags", "profile"}
POST   /api/v1/fanout/push-template                  {"tags", "template"}  one PUT per machine, profile name = template name
GET    /api/v1/templates                             names and variable names only
PUT    /api/v1/templates/{name}[?create=1]           {"vars": {"K": "value" | null}}
DELETE /api/v1/templates/{name}
```

- A fan-out names 1 to 16 tags, resolves them to machines at request time and relays to each one in turn; one machine's failure never stops the others. It answers 200 `{"results":[{machine, ok, skipped?, reason?, error?, code?}]}`; an offline machine is `skipped` with reason `offline`.
- Before any relay, a fan-out checks its input: for `use` and `unset` the variable name (400 `invalid or missing variable name`), then the profile name (400 `invalid profile name`), then the tags (400 `at least one tag is required`, `at most 16 tags` or `invalid tag name (use letters, digits, '.', '_' or '-', starting with a letter or digit, at most 64 characters)`). Then it reads the machine tags (`tags.json`, and `agents.json` to keep only enrolled machines): 500 `internal error` when they cannot be read, audited; the 400 answers are not (see "Audit log").
- `push-template` checks the template name (400 `invalid or missing template name`) and the tags, with the same rules and texts, before it reads the templates: 404 `template not found` for an unknown template, 500 `internal error` when `templates.json` cannot be read. So a push with no tags or an invalid tag is 400 even when its template is unknown (it used to be 404). The 404 and the 500 answers are audited, the 400 ones are not (see "Audit log").
- Templates: the variables sent become the template's variables; `null` keeps the stored value (400 when the template or that variable does not exist); with `?create=1` an existing template is 409 `template already exists`. Values are stored on the parent and never echoed back, logged or audited.

### API tokens

- Create on the parent machine: `envmgr parent token create --name <name> --scope <scope> [--scope ...] --expires <N>d|<YYYY-MM-DD>`. It writes `<ENVMGR_HOME>/parent/tokens.json` directly: no running hub and no TOTP are needed. The token goes alone to stdout and every message to stderr (D19), so `TOKEN=$(envmgr parent token create ...)` captures it.
- Create from the panel or the API: `POST /api/v1/tokens` `{"name","scopes","expires","totp"}` (session only). Name, the scopes (a non-empty list of known names, else 400 `invalid scopes: use read, profiles:write, hosts:write, dotfiles:write, packages:request or webhooks:admin`) and the expiry are checked first (400), so a typo never uses up the TOTP code; then the TOTP re-check (D10), then the store: duplicate active name or a 21st token 409. Success is 201 `{"token":"envmgr_...","info":{name, prefix, scopes, createdAt, expiresAt}}`.
- Names (D8): 1 to 64 characters, the first a letter or digit, the rest letters, digits, `.`, `_` or `-`. At most 20 active tokens.
- Expiry (D9): `<N>d` with N from 1 to 366 (written plainly: `05d` and `+5d` are refused), or a date `YYYY-MM-DD` valid through that whole day in UTC (the token expires at 00:00 UTC of the next day; today is allowed), at most 366 days ahead. Anything else, a past date included, is refused. There are no never-expiring tokens.
- Format: `envmgr_` followed by 64 lowercase hex characters. `tokens.json` (0600) keeps the bcrypt hash (cost 10) and the first 12 characters as the prefix; the plaintext is shown once and never stored. Listings (`envmgr parent token list [--json]`, `GET /api/v1/tokens`) show name, prefix, scopes, created, expires and last used, never the token or its hash. `lastUsedAt` is updated at most once a minute and only when the store lock is free within 100 ms.
- Revoke: `envmgr parent token revoke <name>` or `DELETE /api/v1/tokens/{name}` (400 `invalid token name`, 404 `unknown token`). The next request with the token is refused. Expired records leave `tokens.json` at its next write.
- Using a token: `Authorization: Bearer envmgr_...`. No session and no CSRF are needed: a browser never adds that header by itself, so a forged cross-site request cannot carry it. Answers on the token path: 401 `unauthenticated` (unknown, malformed or expired token, or one revoked while its own request was being checked), 403 `not available to API tokens` (never route, or no such route), 403 `token lacks the required scope`, 500 `internal error` when the token store cannot be read.
- Failed attempts (D7): 10 failures from one client IP within 5 minutes lock that IP for 5 minutes: 429 `too many failed token attempts, try again later` with `Retry-After`. A success does not reset the count. Unknown, malformed and expired tokens count, and so does a token revoked before the request (it is unknown by then). A token found gone from `tokens.json` when the hub records its `lastUsedAt` (at most once a minute per token), because it was revoked while its own request was being checked or it expired meanwhile and another write dropped it, gets the same 401 but does not count: it was valid a moment before, so it is no guess. When no `lastUsedAt` update is due, or the update is skipped (the store lock is not free within 100 ms, or taking it or reading `tokens.json` again fails), such a request still goes through, as the check had read the token as valid. Both kinds are logged with the IP and at most the first 12 characters of what was presented. bcrypt runs only against records whose stored prefix equals the presented token's, and a malformed token costs no file read.

### Idempotency-Key

A state-changing request on a `cached` or `marker` route may carry `Idempotency-Key: <key>` (exactly one header; 1 to 255 characters from `!` to `~`, else 400 `invalid Idempotency-Key header: 1 to 255 visible ASCII characters`). Without the header the request runs normally.

- The key belongs to the caller: `session:<id>` or `token:<name>@<createdAt>`, so a token revoked and created again under the same name starts clean.
- The key is bound to the request: method, path with query, and the SHA-256 of the body (D4). The same key for another request is 409 `idempotency key reused with a different request`, also while the first one still runs.
- The same request while the first still runs: 409 `a request with this idempotency key is still in progress` (D3).
- Only 2xx answers are kept (D2). A failed write (409 offline, 504, 500, ...) frees the key, so a retry with the same key runs again. A 2xx body over 256 KiB is not kept either, which also frees the key.
- `cached` routes: a repeat answers the stored status and body with `Idempotency-Replayed: true` (and the stored `Content-Type` and `Cache-Control`); the handler does not run again.
- `marker` routes (`POST /api/v1/tokens`, `POST /api/v1/webhooks/subscriptions`) answer a one-time secret, which is never kept: a repeat is 409 `idempotency key already used; the response held a one-time secret and is not kept`. Login, logout and reveal ignore the header.
- Limits (D6): 24 h per entry, 1000 entries per caller, 10000 in total, 64 MiB of kept bodies; the oldest go first. In memory only: a hub restart forgets every key.

### Webhooks

```
GET    /api/v1/webhooks/subscriptions                     {"subscriptions": [{id, name, url, events, createdAt, hasSecret}]}
POST   /api/v1/webhooks/subscriptions                     {"name", "url", "events"} -> 201 {"subscription": {...}, "secret": "..."}
DELETE /api/v1/webhooks/subscriptions/{id}
GET    /api/v1/webhooks/subscriptions/{id}/deliveries     one record per attempt, newest first, never the payload
POST   /api/v1/webhooks/deliveries/{id}/resend            -> 202 {"deliveryId": "dl-..."}
```

- CLI: `envmgr parent webhook add --name <name> --url <url> --event <event> [--event ...]` prints the signing secret alone on stdout (D19: `SECRET=$(envmgr parent webhook add ...)`), its messages and the new id (`wh-...`) on stderr. `webhook list [--json]`, `webhook remove <id>`, `webhook deliveries <subscription-id> [--json]` (newest first). There is no CLI resend. The CLI writes `<ENVMGR_HOME>/parent/subscriptions.json` directly; a running hub reads the file again for every batch of events and before every attempt, so changes apply without a restart.
- Subscriptions: names follow the token name rule (D8); at most 20 (409 `webhooks: too many subscriptions (at most 20); remove one first`); a taken name is 409. The URL must be `https`, or plain `http` only to a loopback host (`localhost`, `*.localhost`, `127.0.0.0/8`, `::1`; else 400 `webhooks: url must be https (plain http only to loopback hosts)`), at most 2048 bytes, without user or password in it. A plain-http delivery also refuses to connect when the name resolves to a non-loopback address, and never uses a proxy; https follows the usual proxy variables.
- Events, each a literal name (no wildcards). An unknown one is refused with `webhooks: unknown event: "<name>" (valid: machine.online, machine.offline, ...)`, which names every event below in this order: the emitted ones, then the reserved ones after `; not emitted yet:` (one list, `webhooks.EventChoices`); `envmgr parent webhook add --help` lists the same names the same way on the `--event` line, and `webhook add` with a reserved event prints a note on stderr that the subscription receives nothing for it until it is emitted (the API answer carries no such note). A subscription without events is refused with `webhooks: at least one event is required (valid: machine.online, machine.offline, ...)`, which names them the same way (over HTTP: `events` left out, `null` or `[]`), and `envmgr parent webhook add` without `--event` fails with `at least one --event is required (valid: ...)`, naming every event too. Over HTTP (`POST /api/v1/webhooks/subscriptions`) each such 400 answer carries the whole text: the route's validation 400s are never audited, so their text is cut only at 1 KiB (`hdlAnswerTextMax`), while audited texts, its 409 answers included, keep the 256-byte audit bound. The events:
  - emitted: `machine.online`, `machine.offline`, `machine.inventory_changed`, `profile.changed`, `hosts.changed`, `operation.failed`, `admin.login_failed`, `dotfiles.changed` (phase E: a remote pull, link or unlink that changed the machine);
  - accepted in a subscription but not emitted yet: `packages.requested`, `packages.approved`, `packages.finished`, `packages.failed`.
- When they fire:
  - `machine.online` / `machine.offline` (D16): one event per change of a machine's state (unknown, online, offline). A poll after unknown or offline is `online`; 10 s without a poll after the last one ended is `offline`. Every machine is unknown when the hub starts, so the first poll after a hub restart emits `machine.online`, and a machine that stays away after a restart emits nothing. Enrolling a name again resets it.
  - `machine.inventory_changed` (D17): an upload whose content (hash computed by the hub) differs from the stored copy, the first upload included; at most one per machine per 60 s, plus one trailing event at the end of the window, skipped when the machine left (`agent leave`), is no longer enrolled (a `parent revoke`) or no longer holds the `inventory` grant (removed in the panel) by then. For a revoke and a grant removal the hub reads its state files when the trailing event is due; if it cannot read them, the event goes out.
  - `profile.changed`: a successful `put`, `delete`, `set` or `unset` on a child, from the panel, the API or the CLI (`variable` for set and unset). `hosts.changed`: a successful hosts write, not a dry run.
  - `operation.failed`: any relayed job the child answered with a failure (reads included), and a write the child was handed but did not answer within the relay timeout (error `no answer before the timeout`), also when the caller stopped waiting (an aborted request): such a write stays pending for the rest of the relay timeout, and a late answer from the child fires its events as usual. A job no poll had taken yet, or a read, is dropped silently when the caller stops waiting. A hub that has stopped sends no `no answer before the timeout`.
  - `admin.login_failed`: see Login.
- Payload (D15): a JSON object with only these keys, in this order, empty ones left out: `event`, `ts` (RFC 3339, UTC, when the event happened), `machine`, `op`, `profile`, `variable`, `error`, `user`, `ip`. Every string is cleaned (invalid UTF-8 replaced, control characters become spaces) and cut to 256 bytes. No values and no secret references, but two fields are free-form: `error` is the child's error text, and `ip` is the client address of a failed login. Examples (placeholders):

  ```json
  {"event":"profile.changed","ts":"2026-12-09T12:00:00Z","machine":"laptop","profile":"dev","variable":"API_URL"}
  {"event":"operation.failed","ts":"2026-12-09T12:00:00Z","machine":"laptop","op":"set","profile":"dev","error":"<the child's error text>"}
  {"event":"machine.online","ts":"2026-12-09T12:00:00Z","machine":"laptop"}
  {"event":"admin.login_failed","ts":"2026-12-09T12:00:00Z","user":"admin","ip":"192.0.2.10"}
  ```

- Request: `POST` with `Content-Type: application/json`, `User-Agent: envmgr-webhooks` and `X-Envmgr-Signature: t=<unix>,v1=<hex>`, where `<hex>` is the HMAC-SHA256 of the decimal `t`, a `.` and the raw body, keyed with the subscription secret as printed (64 hex characters, used as text, not decoded). Receivers verify like `webhooks.VerifySignature` (`internal/webhooks/sign.go`): constant-time compare, and reject `|now - t| > 5 min`. A receiver example is in `../instructions/admin-tokens-webhooks.md`.
- Delivery (D13): every subscription that lists the event gets its own delivery. Each attempt has 5 s; the response body is never read. A 2xx is `delivered`. A 3xx is `failed` with `redirect refused` and not retried; a URL the rules refuse is `failed` (`URL not allowed`, `address not allowed`) and not retried. Anything else is retried after 10 s, 20 s, 40 s, ... capped at 5 min, as long as the next attempt falls within 24 h of the first; then the delivery is `failed`. Each subscription has a queue of 256 waiting deliveries and at most 4 attempts in flight; a delivery waiting for its retry time holds no slot.
- Delivery log: `parent/deliveries.jsonl` gets one record per attempt: `{id, subscription, event, attempt, status, httpStatus?, nextRetryAt?, ts, payload, error?, resendOf?}`. `status` is `pending` (a retry follows at `nextRetryAt`), `delivered` or `failed`. `error` is a short reason: `HTTP <code>`, `timeout`, `connection refused`, `connection reset`, `DNS lookup failed`, `TLS error`, `connection closed`, `request failed`, `redirect refused`, `URL not allowed`, `address not allowed`, `subscription removed`, `hub stopped before the next attempt`; never the receiver's body or the URL. The API lists every field except `payload`; the CLI also leaves out `subscription`.
- Removing a subscription ends its waiting retries: their next attempt is recorded `failed` with `subscription removed` and not sent. An attempt already on the wire may still land.
- A clean stop of the hub (Ctrl+C, or SIGTERM: a systemd or launchd stop, a plain `kill`) prints `shutting down`, closes the listeners (up to 5 s for the web listener; `admin.json` is removed), then lets attempts in flight finish (up to 5 s more) and records every delivery still waiting for an attempt `failed` with `hub stopped before the next attempt`. `parent serve` lets the signals go as the stop begins, so a second Ctrl+C or SIGTERM ends the process at once, without the rest of that step. SIGKILL or any other hard kill, and `schtasks /End` (it ends the task's process without any signal), skip the step: a delivery waiting for its retry keeps `pending` as its last record, and one that had no attempt yet leaves no record. On Windows a closed console window, a logoff and a shutdown reach `parent serve` as SIGTERM, but Windows ends the process a few seconds later, so the step may be cut short. SIGHUP is not handled (`nohup` keeps working). Retries are not resumed after a restart.
- Resend (D14): `POST /api/v1/webhooks/deliveries/{id}/resend` queues the stored payload again as a new delivery: new id, attempt 1, `resendOf` set to the original id, a fresh signature, the full retry policy. The payload is the same bytes, so its `ts` stays the time of the original event; the signature's `t` is the time of sending. Answers: 202 `{"deliveryId":"dl-..."}`; 404 `unknown delivery` (unknown id, a removed subscription, or a record older than the kept delivery logs); 503 `delivery queue is full, try again later` (also while the hub stops); 503 `webhook delivery is not running` when no dispatcher runs.
- Lost events: when the dispatcher's intake (256 events) or a subscription's queue (256 waiting deliveries) is full, the event is dropped for it and only the hub log says so (`webhooks: event queue is full; dropped event ...`, `webhooks: subscription "<name>" already holds 256 waiting deliveries; dropped event ...`). A dropped event has no delivery record and cannot be resent.

## Panel UI

The `panel/` app is built as `../instructions/admin-panel-build.md` describes. Two of its behaviours are easy to miss:

- **Set variable** (profile page): after a 200 `{"ok":true}` the dialog closes, so the typed variable and value leave the page, and a dismissible notice says `<VARIABLE> set on <machine>.` (it names the variable, never the value). After a failed set (for example 504 `agent did not answer in time`) the dialog stays open with the error and keeps what was typed, for another try, and no notice shows. Either way the profile is read again (`GET /api/v1/profiles/{name}`) and revealed values are masked again, because even a timed-out write may have landed. Starting another write (opening Set variable, an Unset, a confirmed Delete profile) clears the notice and any earlier write error, so at most one of them shows.
- **Accessible names.** A control repeated on one screen has an accessible name that starts with its visible text and adds what tells the copies apart; the visible text is unchanged. The names are built in `panel/src/content.ts`, `contentPhaseC.ts` and `contentPhaseD.ts`:
  - profile page: per machine `Set variable on <machine>` and `Delete profile on <machine>`; per variable `Reveal <VAR> on <machine>`, `Hide <VAR> on <machine>` and `Unset <VAR> on <machine>`;
  - machines page: a machine card's Tags button, `Tags for <machine>`;
  - machine page: `Remove grant <grant>`; on the Hosts tab the two Dry run buttons are `Dry run apply` and `Dry run unapply`, and the three Group fields `Group (add entry)`, `Group (remove entry)` and `Group (enable or disable)`;
  - tokens page: `Revoke token <name>`;
  - templates page: `Edit template <name>`, `Push to tags from template <name>` and `Delete template <name>`; the close buttons of the saved note and the delete error, which can show together, are `Close saved note` and `Close delete error` (also their tooltips). In the template dialog a row's Variable field is `Variable for row <n>`, and its Value field and Remove button are `Value for <VAR>` and `Remove <VAR>` (`row <n>` in place of the variable while it is empty); a row that repeats an earlier row's variable adds its position, as in `Value for API_URL (row 3)` and `Remove API_URL (row 3)`, and Save still refuses with `Variable API_URL appears twice.`;
  - webhooks page: `Deliveries for <name>` and `Delete subscription <name>`; in the deliveries dialog `Send again <event> delivery <id>`, and `Close send again notice` for the close button of the Send again notice (also its tooltip; the dialog's own button stays `Close`).

## Owner decisions (2026-12-05/06)

- The panel lives inside `parent serve`; children that already joined appear without new pairing.
- Packages are a **request** only: nothing installs until a person approves it on that machine. No unattended installs.
- The panel can only **remove** grants. A removed `hosts` or `inventory` grant comes back only by revoking the child and inviting it again with the grant; `envmgr agent allow` on the child (it does not exist yet) is planned in phases E and F for the `dotfiles` and `packages` grants only.
- Values shown only after a reveal that re-asks TOTP; secret references never reach the parent.
- Dependencies: `golang.org/x/crypto` (argon2id) allowed; TOTP and the terminal QR written in-house; no SQLite — JSON/JSONL files; `react-router-dom` for the panel (the only npm addition over `site/`).
- LAN/VPN first; non-loopback web bind refused until the admin exists with TOTP.
- One admin user.
- Phase D: the fix-round decisions D1-D21 (2026-12-09) were taken while the owner was away and wait for his confirmation; list and reasons in `../plans/admin-panel-phase-D.md`.

## Security model

- Sessions: `HttpOnly; Secure; SameSite=Strict` cookie, random 32-byte id, idle 30 min, absolute 12 h, CSRF token on every write. Sessions are in-memory only: a hub restart forces re-login.
- Lockout: per IP (exponential backoff after 5 failures) and per account (15-minute lock after 10), mirroring the enrollment lockout.
- TOTP: ±1 step tolerance; a session claims every step it uses (its login and each re-check), so a code cannot be replayed in that session.
- TOTP re-checks are rate-limited separately from login (see "Login, logout and the TOTP re-check") and are session-only.
- The web listener refuses a non-loopback bind until `admin-creds.json` with a TOTP secret exists.
- Values: inventory, profile listings, the audit log, webhook payloads and `deliveries.jsonl` never carry one. The only paths that touch a value are reveal (TOTP re-check, refused for reference profiles on hub and child, no-cache answer) and the writes, whose values travel from the request body to the child only: never logged, audited, kept on the hub or answered back. Template values are the one exception kept on the parent (`templates.json`), never echoed back.
- What leaves the hub in a webhook: machine, profile and variable names, the operation name, the child's error text (cleaned and capped) and, for `admin.login_failed`, the client IP.
- A child is untrusted: the hub replaces control and format characters and the separators U+2028 and U+2029 in its error text and caps it (1024 bytes in the relay answer, 64 for its code, 256 in `operation.failed`) before the CLI, the panel, the audit log or a webhook sees it; a job answer is accepted once, and only that answer fires events.
- The audit log (`parent/audit.jsonl`) is 0600, append-only, rotated at 1 MiB (current + 4 kept); a failed rotation keeps the entry in the current file.
- No add-grant endpoint exists, so a stolen session or token cannot widen what a machine accepts.
- API tokens: hashed, expiry required, at most 20, never login, reveal, grants, token management or any TOTP-gated action; failures limited per IP. Bearer requests skip CSRF by design (the header is never ambient); cookie-session writes keep CSRF; `POST /api/v1/login` stays session-only.
- Webhook targets: HTTPS only (plain HTTP only to loopback, checked again per attempt and on the dialed address), redirects refused, 5 s per attempt: a subscription URL cannot become an SSRF redirect chain.
- `parent serve` prints the certificate fingerprint; treat the panel host as a secret holder (its files are 0600).

## Storage

All under `<ENVMGR_HOME>/parent/`, 0600; the JSON files are written atomically (temp file plus rename) and the `.jsonl` logs are appended to: `admin-creds.json` (password hash, TOTP secret, recovery-code hashes), `inventory.json` (latest inventory per enrolled child), `admin.json` (gains `webAddr`), plus the existing `agents.json`/`invites.json`/`agents-seen.json`. Phase C adds `audit.jsonl` (append-only; rotated files `audit-<unixnano>.jsonl`), `tags.json`, `templates.json` (values in clear, written only by the panel). Phase D adds:

- `tokens.json`: token records, hashes only; `tokens.lock` guards every write and holds its owner's pid and a random id. A lock older than 30 s counts as left by a dead process and is broken through a second guard file (`tokens.lock.break`), so two waiters never both break it; a writer whose lock was broken writes nothing. Writes go through a temporary `tokens.json.<random>.tmp`.
- `subscriptions.json` (+ `subscriptions.lock`): the signing secret is stored in clear so the hub can sign.
- `deliveries.jsonl`: append-only, rotated at 1 MiB to `deliveries-<unixnano>.jsonl`, current + 4 kept.

Revoking a machine (D18) removes its tags and stored inventory; removing its `inventory` grant removes the stored inventory. The idempotency cache, sessions and lockouts are in memory only.

## Tests

```sh
go test -buildvcs=false ./internal/admin/ ./internal/web/ ./internal/webhooks/ ./internal/remote/ ./commands/envmgr/parent/ ./commands/envmgr/agent/ ./commands/envmgr/join/
cd panel && npm run typecheck && npm run lint && npm test
```

Go tests use a real hub on `127.0.0.1:0` with temp `ENVMGR_HOME` (the same pattern as `internal/remote`); `internal/admin` tests cover argon2id verify, the TOTP window, session timeouts, CSRF, lockout and the token store; `internal/web` has a route-coverage test that fails on a route without a rule; `internal/webhooks` runs a day of retries on a fake clock. The panel has vitest behaviour tests plus typecheck and lint. Service install is tested with fakes only.

From the review fix rounds (2026-12-09): `internal/web/audit_ops_panel_test.go` holds `HUB_AUDIT_OPS` and the op list of "Audit log" to the ops the handlers write; `push_template_audit_test.go` and `fanout_read_fail_audit_test.go` cover the fan-out and template push audit entries and keep the refusal texts and statuses; `webhook_no_events_test.go` the no-events 400; `bearer_revoked_test.go` and `internal/admin/tokens_revoked_test.go` a token revoked during its own check. The tests of every panel page but Login, which has no test file (Machines, Machine detail, Profiles, Profile detail, Templates, Tokens, Webhooks, Audit), call `expectUniqueControlNames` (`panel/src/test-utils/uniqueNames.ts`), which fails when two reachable controls of one role (buttons, links, text fields, comboboxes, checkboxes, radios, switches) share an accessible name on the screen; controls behind an open dialog do not count. A test may pass the repeats it means to have, each with the reason (none does so far).

## Limits

- Sessions and lockout state are in-memory: a hub restart logs the admin out and clears lockouts.
- One admin; no multi-user roles.
- No value from a child ever reaches the parent's disk (reveal is relayed live and returned once); the parent-side template store keeps the values typed into it, never echoed back.
- Reveal needs the machine's stored inventory: a machine without the `inventory` grant cannot be revealed from the panel (404 `machine not found`).
- The panel is desktop-first; the UI build is a separate npm step (`make panel`), and a Go build without it serves a placeholder page. Release archives embed the built UI: the release workflow builds it, and `scripts/package.sh` with `ENVMGR_REQUIRE_PANEL=1` refuses to package the placeholder (`releases.md`; not run on GitHub until the next tag push). `ci.yml` checks that guard both ways in its Linux job (not run on GitHub yet either).
- The idempotency cache is in-memory: a hub restart loses it, so a caller that kept no record must re-send (which applies again, the pre-feature behavior).
- At most 20 active API tokens and 20 webhook subscriptions; every token has an expiry, at most 366 days ahead.
- Webhooks are best-effort: a full intake or queue drops events with only a hub log line, retries do not survive a hub stop or restart (only a clean stop, Ctrl+C or SIGTERM, records the waiting ones as `failed`), and nothing replays the events a hub missed while it was down.
- Inventory uploads are limited per machine (5 at once, one more every 12 s and one per write the child applied, at most 20 saved up; 429 beyond, and the child sends the inventory with its next 10-minute check), so the stored inventory can lag behind a machine that changes very often.
- `POST .../hosts/apply` is the unapply route (name kept for compatibility).
- When a child's job queue is full (8 jobs), a panel write gets 500 `internal error`; the CLI shows `agent is busy, try again`.
