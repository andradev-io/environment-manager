# Admin Panel Phase D: API Tokens, Idempotency, Outgoing Webhooks

Status (2026-12-09): written (first version on `main`, commit `aab6add`), reviewed, fix round done on branch `phase-d` (decisions D1-D21 in section 9, taken while the owner was away and delegated them; to be confirmed by the owner), plus follow-up fixes (`7321964`, merged in `38fec06`, and `572881b`; their changes are in section 10). Formal code-review and security-review (progress step D8), a green full test run on the branch tip, CI on Linux, macOS and Windows, the owner's go (progress step D9) and the merge are pending. This note is the design as first written: where sections 1-8 differ from section 9, section 10 or the code, those win. Current behaviour: `.claude/docs/admin-panel.md`.

## 1. Scope and Non-Goals

**Delivers (D1-D9, ids per admin-panel-progress.md):**
- D1 this design note.
- D2 API tokens with scopes: CLI `envmgr parent token create --scope ... --expires ...` and a panel UI; shown once; stored hashed; expiry required.
- D3 `Idempotency-Key` on panel/API writes (single and fan-out) with replay and conflict semantics.
- D4 outgoing webhooks: subscriptions, the event list from the plan, signed deliveries, retries with backoff for 24 h.
- D5 delivery log with "send again" (resend).
- D6 token middleware coexisting with `withSessionAndCSRF`; scope enforcement on every `/api/v1` endpoint; CLI `commands/envmgr/parent/token.go` and `commands/envmgr/parent/webhook.go`; panel UI (Tokens screen, Webhooks screen with subscriptions + delivery log); tests (D6 tests step in the checklist covers all of these).
- D7 docs and instruction for tokens and webhooks.
- D8 `code-review` and `security-review` passed; findings fixed.
- D9 owner said "go" for the next phase.

**Does NOT deliver:** incoming webhooks beyond the scoped-token API (the API itself is the incoming side, owner decision); dotfiles (E); packages (F); grant management by tokens (never, owner decision); admin actions of any kind for tokens.

## 2. API tokens (D2, D3)

### Lifecycle

- Owner decision: created in the UI or `parent token create --scope ...`, shown once, stored hashed, expiry required, tokens never get admin actions (users, tokens, grants).
- Format: `envmgr_` + 32 random bytes hex (64 hex chars, 71 total with the prefix) — the prefix lets log scanners and secret scanners recognize a leaked token (same motivation as `sk-`/`ghp_`). The random part is generated with `crypto/rand` like session ids (`admin.randomHex`).
- Hash: **bcrypt**, cost 10, same as recovery codes. Justification: tokens are high-entropy random strings (no dictionary attack), so bcrypt is safe; it is already a dependency used in `internal/admin/creds.go`, and the code to compare and store it exists (`ConsumeRecoveryCode` pattern to copy). argon2id would also work but adds a second hashing pattern for no security gain here — a 256-bit random token does not need memory-hard KDF against offline guessing of weak input.
- Expiry REQUIRED at create: `--expires 90d` / `--expires 2027-03-01`; the UI offers 30/90/365 days and a date picker. No never-expiring tokens (owner decision). Expired tokens are refused at auth time and cleaned from the file on the next write.
- Listing: name, prefix (first 12 chars incl. `envmgr_`), scopes, created, expires, last-used — never the token itself, and the hash is never served.
- Revocation: `envmgr token revoke <name>` and a panel button; revocation is immediate (the file is rewritten under the hub state lock and every request re-reads it).
- Storage: `<ENVMGR_HOME>/parent/tokens.json` `{name, hash, scopes, createdAt, expiresAt, lastUsedAt}` — 0600, `writeFileAtomic`, hub state lock. Not `admin-creds.json`: that file belongs to `admin init` and recovery consumption; tokens are a separate concern with separate writers (same reasoning as `tags.json` in the phase C note).

### Scopes and enforcement

Scopes (owner decision): `read`, `profiles:write`, `hosts:write`, `dotfiles:write`, `packages:request`, `webhooks:admin`.

- Mapping: `read` → every GET; `profiles:write` → phase C profile PUT/set/unset/delete; `hosts:write` → hosts endpoints; `dotfiles:write` → phase E endpoints (reserved now); `packages:request` → phase F request endpoints (reserved now); `webhooks:admin` → webhook subscription and delivery endpoints.
- Tokens NEVER: login/logout, reveal, grant removal, token create/list/revoke (admin actions per the owner decision). Reveal is refused because it exposes values and is tied to the session TOTP machinery. Grant removal refused because tokens cannot change grants (owner decision, and it is the "cannot widen" rule).
- Enforcement point: ONE middleware. `withAuth` wraps the API mux:

```text
request → token present (Authorization: Bearer envmgr_...) ?
  yes: verify hash, expiry, scope for (method, path) → handler (no CSRF, no session)
  no : withSessionAndCSRF (existing behavior)
```

  - **CSRF stance:** Bearer-token requests are CSRF-exempt because the credential is not ambient — a browser never attaches an `Authorization` header automatically, so a forged cross-site request cannot carry a valid token. Cookie-session writes keep CSRF unchanged.
  - The scope check is a table `method+path-pattern → required scope` next to the routes in `handler.go`, so adding an endpoint without a scope entry fails a test (the test iterates every registered route and asserts an entry exists).
  - `POST /api/v1/login` stays session-only.

## 3. Idempotency-Key on writes (D4)

- Owner decision context: `Idempotency-Key` on writes so a retried automation does not apply twice (plan section 6).
- Endpoints: every state-changing `/api/v1` endpoint accepted by a token, including fan-out (a retry of a fan-out must not re-apply to already-succeeded machines). Optional for browser sessions (the SPA does not send it).
- Store: **in-memory with TTL**, keyed `token-or-session-id + Idempotency-Key`, holding the serialized response (status + body). Justification vs the no-SQLite owner decision and the JSON-file option: the key→result mapping is a cache, not state — losing it on restart is harmless (the worst case is the caller re-sends and gets a fresh application, exactly the pre-feature behavior), so nothing needs to survive a restart and no file is needed. Same lifetime model as sessions and lockouts (in-memory, phase B precedent).
- Semantics: same key + same request-body hash → replay the stored response verbatim (status and body), marked `Idempotency-Replayed: true`. Same key + different body hash → `409 {"error": "idempotency key reused with a different request"}` and nothing is applied.
- TTL: 24 h, matching the webhook retry window; a background sweeper (same pattern as `SessionManager.StartCleanup`) evicts entries. Cap: 1000 entries per token, oldest evicted, so a runaway client cannot grow memory.
- The body hash is SHA-256 over the raw request bytes; the request body is buffered once and re-served to the handler on replay without invoking the handler.

## 4. Outgoing webhooks (D5)

### Subscriptions

- Storage: `<ENVMGR_HOME>/parent/subscriptions.json` `{id, name, url, events, secret, createdAt}` — 0600, atomic write, hub state lock.
- `secret` is the per-subscription signing secret, generated at create and **shown once** (same flow as recovery codes / token create). Stored in plain text in the file (the hub must have it to sign) — the file is 0600 and the panel never serves it back.
- API (scope `webhooks:admin`): `GET/POST /api/v1/webhooks/subscriptions`, `DELETE /api/v1/webhooks/subscriptions/{id}`, `GET /api/v1/webhooks/subscriptions/{id}/deliveries`. CLI: `envmgr parent webhook add|list|remove`.
- URL rules (owner decision): HTTPS only, plain HTTP only to loopback targets, no redirects (http.Client with `CheckRedirect` returning an error), 5 s timeout per attempt.

### Events and payloads

Event list (owner decision): `machine.online`, `machine.offline`, `machine.inventory_changed`, `profile.changed`, `hosts.changed`, `dotfiles.changed`, `packages.requested|approved|finished|failed`, `operation.failed`, `admin.login_failed`.

Payload shape: `{"event": "profile.changed", "ts": "...", "machine": "laptop", "profile": "dev", "variable": "API_URL"}` — ids and NAMES only, never values, never secret references. `machine.online/offline` carry the machine name and timestamp only; `operation.failed` carries machine/op/profile/error message (the child's error text quotes names only, per the phase C note).

### Enqueue points (exact hub code locations)

A small `internal/webhooks.Notifier` (process-wide, created in `parent serve`) with `Emit(event, fields)`; the dispatcher goroutine reads an in-memory buffered channel (cap 256; full → the event is dropped and logged, delivery is best-effort by design):

1. `hub.go` `poll`/`leave`/connection bookkeeping (`touch`, conn removal) → `machine.online` / `machine.offline`;
2. `hub.go` `uploadInventory` (after `SaveInventory` reports a change) → `machine.inventory_changed`;
3. `hub.go` `result` handler → `operation.failed` on `!res.OK`, and `profile.changed` / `hosts.changed` on the write ops (OpSet/OpUnset/OpPut/OpDelete/OpHosts*);
4. relay outcomes in `Hub.Relay` are covered by (3) — `result` is where every relay lands;
5. `internal/web` login handler → `admin.login_failed` on lockout/counted failure.

`packages.*` and `dotfiles.changed` emit points arrive with phases F/E (noted so the dispatcher ships now).

### Signing, delivery, retries, log

- Header (owner decision): `X-Envmgr-Signature: t=<unix>,v1=<HMAC-SHA256>`; the HMAC input is `<t>.` + raw body, key = subscription secret.
- Receiver guidance (documented in `.claude/docs/` when implemented): recompute HMAC-SHA256 over `t + "." + rawBody` with the shared secret and constant-time-compare to `v1`; reject when `|now - t| > 5 min` (replay window); compare in constant time.
- Retries: on non-2xx/transport error, exponential backoff 10 s → 20 s → ... capped at 5 min, until 24 h since the first attempt, then the delivery is marked `failed`. Concurrent deliveries per subscription up to 4; per-attempt timeout 5 s.
- Delivery log: `<ENVMGR_HOME>/parent/deliveries.jsonl` — `{id, subscription, event, attempt, status, httpStatus, nextRetryAt, ts, payload}` per attempt, 0600, append-only, rotation like the audit log (1 MiB, current + 4). The `payload` field stores the delivered body (names and ids only, never values) so resend has something to re-queue; the log never carries a value.
- Resend: `POST /api/v1/webhooks/deliveries/{id}/resend` (scope `webhooks:admin`, session+CSRF too) re-queues the delivery's stored `payload` with a fresh timestamp/signature — the "send again" button.

## 5. Storage summary

All under `<ENVMGR_HOME>/parent/`, 0600, atomic writes, hub state lock, no SQLite (owner decision):

- `tokens.json` — token records (hashes only).
- `subscriptions.json` — webhook subscriptions (secrets needed in clear for signing).
- `deliveries.jsonl` — delivery attempts, append-only with rotation.
- Idempotency cache: in-memory only (restart = clean slate).

## 6. Security summary

- Scope enforcement in one place: the `withAuth` middleware + route→scope table; a test iterates all routes to prove coverage.
- Tokens: bcrypt-hashed, expiry required, shown once, never listed back, never admin/grant/reveal endpoints.
- CSRF: cookie sessions keep double-submit; Bearer requests are structurally immune (no ambient credential) and skip CSRF.
- No values anywhere: webhook payloads, deliveries.jsonl, tokens.json listing, idempotency cache (replays write responses, which carry no values) — all names/ids only.
- Secrets shown once: token plaintext and subscription secret displayed at create, never again.
- Webhook targets: HTTPS only (loopback HTTP allowed), no redirects followed, 5 s timeout — a subscription URL cannot be turned into an SSRF redirect chain; the URL host is resolved at send time against these rules each attempt.
- Signing: `t=unix,v1=HMAC-SHA256(secret, t + "." + body)`; receivers verify with a 5-minute replay window (documented guidance).

## 7. Work split and tests

- Backend Go: `internal/web/api_tokens.go`, `api_webhooks.go` (endpoints), `middleware.go` (withAuth + scope table + idempotency wrapper), `internal/admin/tokens.go` (record type, hashing, load/save — admin package already owns credential-shaped files), `internal/webhooks/notifier.go` + `dispatcher.go` + `sign.go` (new package; it is called from `internal/remote` and `internal/web`, so a leaf package avoids an import cycle — same reasoning as other leaf internals).
- CLI: `commands/envmgr/parent/token.go` (`create|list|revoke`), `commands/envmgr/parent/webhook.go` (`add|list|remove|deliveries`).
- Panel: `panel/src/pages/Tokens.tsx`, `Webhooks.tsx` (+ delivery log table), strings in `content.ts`.
- Go tests (pattern: `web_test.go` testEnv + fake agent):
  1. scope enforcement per endpoint: right scope → 200, wrong/missing scope → 403; every registered route has a scope entry.
  2. token auth: Bearer accepted on GET with `read`; CSRF header absent still succeeds for token requests; session write without CSRF still 403.
  3. expiry: expired token → 401; required-expiry: create without `--expires` refused.
  4. hashing: tokens.json contains only bcrypt hashes; plaintext greps to nothing; listing serves no hash.
  5. token restrictions: reveal, grant removal, token endpoints → 403 with any token.
  6. idempotency: same key+body → identical replayed response, handler ran once (fake child counts executions); same key+different body → 409; TTL eviction; no key → normal apply.
  7. signature format: recorded header parses, HMAC verifies with the known secret, stale `t` is flagged.
  8. delivery: HTTP 500 target → retries with growing backoff (shortened in test); redirect target (301) → refused, delivery marked failed; loopback HTTP allowed, non-loopback HTTP refused.
  9. no values: grep deliveries.jsonl, dispatcher queue dump, token listing, webhook payloads for the test value.
  10. resend: resend re-queues and logs a new attempt.
- Panel: vitest for Tokens (create shows token once, copy button, expiry required) and Webhooks (subscription form, delivery table, resend button); `npm run typecheck && npm run lint && npm test`.

Commands: `go vet ./...`; `go test -buildvcs=false -count=1 ./internal/web/ ./internal/admin/ ./internal/webhooks/ ./internal/remote/ ./commands/envmgr/parent/`; panel checks above.

## 8. Open questions for the owner

1. **Token hash — bcrypt vs argon2id.** Recommendation: bcrypt (cost 10), same as recovery codes; tokens are high-entropy, so memory-hardness buys nothing, and it reuses existing code.
2. **Idempotency store — in-memory with 24 h TTL vs a JSON file.** Recommendation: in-memory; it is a cache, restart loss is benign, and it matches the sessions/lockouts precedent. A file would add lock/replay complexity for no owner-visible gain.
3. **Token name uniqueness and count.** Recommendation: unique names, max 20 active tokens per hub; the UI shows last-used so stale ones get revoked.
4. **Webhook payload includes the profile's variable NAME (not value) — acceptable, or names stripped too?** Recommendation: keep names (the plan says "ids and names, never values"); without names the event is useless to receivers.
5. **Fan-out emits per-machine `profile.changed` events (many deliveries) or one summary event?** Recommendation: per-machine events, since receivers act per machine; a summary can be derived client-side.

The code follows recommendations 1-5 (the owner approved the design on 2026-12-07).

## 9. Decisions taken in the fix round (for the owner to confirm)

Taken on 2026-12-09 by the fix round (commits `42bf0b7` to `b7ecd06` on branch `phase-d`, `git log main..b7ecd06`) while the owner was away and had delegated them. Each one waits for the owner's confirmation (progress step D9). One line each: the decision, then its reason.

- **D1** Idempotency runs only after authentication. Reason: an unauthenticated request must not reserve, block or replay anyone's key, and a key belongs to a requester that only exists after authentication.
- **D2** Only 2xx responses are stored. Reason: a failed write (machine offline, timeout, 500) must stay retryable with the same key; storing it would replay the failure for 24 h.
- **D3** A second request with a key whose first request still runs gets 409 `a request with this idempotency key is still in progress`. Reason: running it again could apply the change twice, and waiting would hold a connection for a whole relay or fan-out.
- **D4** The stored identity is method + path (with query) + SHA-256 of the body; a mismatch gives 409 `idempotency key reused with a different request`. Reason: with a body-only hash, the same key and body sent to another route or machine replayed the first route's answer without running.
- **D5** Per-route policy: none for login, logout and reveal; marker for `POST /api/v1/tokens` and `POST /api/v1/webhooks/subscriptions` (a replay gives 409 `idempotency key already used; the response held a one-time secret and is not kept`); cache for every other write. Reason: credentials and values must never sit in the cache, and a one-time secret must not be kept or served twice, while a retried create must still not make a second token or subscription.
- **D6** Limits: bodies 1 MiB (login 16 KiB), 413 `request body too large`; `Idempotency-Key` 1-255 characters in 0x21-0x7E; responses over 256 KiB not stored; 1000 entries per requester, 10000 in total, a 64 MiB budget, TTL 24 h; requester `session:<id>` or `token:<name>@<createdAt>`. Reason: bound the memory one client or many can pin, and keep a token recreated under the same name from seeing the old token's keys.
- **D7** Failed bearer authentication is limited per client IP: 10 failures in 5 min give 429 `too many failed token attempts, try again later` with `Retry-After` for 5 min; failures are logged with the IP and at most the 12-character token prefix; bcrypt runs only against records with the same stored prefix. Reason: every guess cost bcrypt work against every record, so unlimited guessing was a CPU denial of service; the prefix in the log finds a misconfigured or leaked client without logging the token.
- **D8** Token and subscription names: 1-64 characters, first `[A-Za-z0-9]`, rest `[A-Za-z0-9._-]`; at most 20 active tokens and 20 subscriptions. Reason: names end up in the audit `who`, logs, CLI tables and URLs, so they must be printable and path-safe; the caps bound the per-request and per-event work.
- **D9** Token expiry: `<N>d` with 1 <= N <= 366, or an ISO date valid through that whole UTC day (expiry at 00:00 UTC of the next day), at most 366 days ahead; anything else is 400. Reason: the first version took any day count and any future date, so a token could be made never-expiring in practice, and a date expired at the start of its own day.
- **D10** `POST /api/v1/tokens` re-asks TOTP (`totp` in the body); the CLI on the parent machine does not. Reason: a token outlives the session by up to a year, so a stolen session must not be able to mint one; the CLI already needs the parent's files, which is full control.
- **D11** Tokens never reach TOTP-gated actions. Never for tokens (403 `not available to API tokens`): hosts apply/unapply, tag writes, template create/update/delete, and also login, logout, reveal, grant removal and the token endpoints. Fan-out and template push stay under `profiles:write`; every GET is under `read`. Reason: a token cannot answer a TOTP re-check, so a token route would bypass it; tags and templates decide where and what a fan-out writes, so changing them stays with the admin.
- **D12** Every state-changing panel/API action writes one audit entry: who = `admin` or `token:<name>`; names and results only; free text capped at 256 bytes, control characters replaced; the machine path segment is validated (400 `invalid machine name`). Reason: with tokens in play the log must say which caller did what, and untrusted text (child errors, names) must not forge or bloat log lines.
- **D13** Webhook delivery: every subscription listing an event gets it; per subscription a queue of 256 waiting deliveries and at most 4 attempts in flight, a delivery waiting for a retry holds no slot; a full queue drops the event and logs it; a removed subscription ends its retries `failed` `subscription removed`; on a clean hub stop (Ctrl+C), waiting retries are recorded `failed` `hub stopped before the next attempt`; a 3xx is neither followed nor retried (`redirect refused`); statuses `pending` (with `nextRetryAt`), `failed`, `delivered`. Reason: one slow or dead receiver must not block the others or grow memory without bound, and every delivery must end in a recorded state.
- **D14** Resend re-queues the stored payload as a new delivery: new id, attempt 1, `resendOf` = the original id, a fresh signature, the full retry policy; REST answers 202 `{"deliveryId"}`. Reason: the first version sent one attempt synchronously from the web request, outside the dispatcher's queue and limits and without retries.
- **D15** Payloads: `operation.failed` carries machine, op, profile and error (cleaned, capped at 256 bytes); `profile.changed` carries `variable` for set and unset; a payload only holds `event`, `ts`, `machine`, `profile`, `variable`, `op`, `error`, `user`, `ip`. Reason: receivers need the failed operation and the variable name to act, and an allow-list of keys stops a future field (a value) from leaking by accident.
- **D16** `machine.online`/`machine.offline`: one event per transition (unknown/online/offline). Every machine is unknown at hub start, so the first poll after a restart emits `machine.online`. Reason: receivers get exactly one event per real change; after a restart the hub cannot know the earlier state.
- **D17** The hub computes the inventory change hash itself; `machine.inventory_changed` fires at most once per 60 s per machine, with one trailing event. Reason: the child's hash is untrusted (a child could hide or flood changes), and the throttle bounds a flapping machine while the trailing event keeps the last change.
- **D18** Revoking a machine removes its tags and stored inventory. Reason: a machine enrolled later under the same name must not inherit the old one's tags (fan-out targets) or show its inventory.
- **D19** `envmgr parent token create` and `envmgr parent webhook add` print the one-time secret alone on stdout; all prose goes to stderr. Reason: a script captures the secret with `$(...)` without parsing prose.
- **D20** Panel: a wrong TOTP (401 `invalid TOTP code`) is shown in the dialog, not a logout. The panel sends `totp` when creating a token. Reason: a mistyped code must not end the session (the limiter ends it after 5 failures), and token create needs the code (D10).
- **D21** Profile PUT and template push keep the child's hosts entries (when the job carries none) and its config-server source; older children keep the old behaviour. So `envmgr parent push` of a profile with no hosts entries keeps the child's entries now. Reason: the panel and template push send variables only, so every PUT wiped the child's hosts entries and its config-server source.

## 10. Deviations from this note and from section 9 (for the owner)

Behaviour the developers built differently from what this note or a decision says, or added without a decision. Items marked **confirm** need the owner's word; the rest are recorded so the docs match.

- **confirm**: a 2xx answer over 256 KiB on a cache route is not stored and frees the key, so a retry with the same key runs the write again (D6 says only "not stored").
- **confirm**: a resend keeps the stored payload bytes, so its `ts` stays the time of the original event; only the signature's `t` is fresh (section 4 said "fresh timestamp").
- **confirm**: the webhook GETs (subscriptions, deliveries) need `webhooks:admin`, and `GET /api/v1/tokens` is never for tokens, although D11 says every GET is under `read`.
- **confirm**: only Ctrl+C (`os.Interrupt`, the one signal `parent serve` handles) runs the dispatcher's stop. A service stop (SIGTERM from systemd or launchd, `schtasks /End`) or a kill ends the process without it: a delivery waiting for its retry keeps `pending` as its last record and one that had no attempt yet leaves no record, so D13's reason "every delivery must end in a recorded state" holds only for Ctrl+C. Since `e924465` (2026-12-09) SIGTERM runs that stop too (a systemd or launchd stop, a plain `kill`; on Windows a closed console window, a logoff or a shutdown, which Windows may cut short a few seconds later); `schtasks /End` and a hard kill still skip it.
- Any `Authorization: Bearer` header takes the token path; there is no fall back to the session cookie.
- Messages: 403 `not available to API tokens` also for a route that does not exist, 403 `token lacks the required scope`, 400 `invalid Idempotency-Key header: 1 to 255 visible ASCII characters` (also for more than one header).
- JSON bodies with data after the value are refused like unknown fields (400 `invalid request body`).
- The idempotency cache has no sweeper goroutine (section 3): expired entries are dropped while the cache is used.
- Token create checks the name, the scopes (non-empty, known names; since `572881b`, before that unknown names were refused only after the re-check) and the expiry before the TOTP re-check.
- `tokens.json` and `subscriptions.json` have their own lock files (`tokens.lock`, `subscriptions.lock`), not the hub state lock (sections 2, 4, 5). Listing tokens never writes, so expired records leave the file at its next write; `lastUsedAt` is best effort (at most once a minute, 100 ms lock wait).
- `admin.login_failed` fires on every counted failure, but during a lock only for the first refused attempt; a locked login answers 429 with `Retry-After`.
- The child's error text is also cleaned and capped in the relay answer (1024 bytes, code 64 bytes), not only in events (256 bytes).
- Empty payload fields are left out.
- A write the child was handed but did not answer before the relay timeout emits `operation.failed` with `no answer before the timeout`; hosts dry runs count, since they need write rights. Since `7321964` this holds also when the caller stopped waiting: the write stays pending for the rest of the relay timeout and a late answer fires its events; a job no poll took yet, or a read, is dropped silently. Since `572881b` a hub that has stopped no longer reports such a timeout.
- The dispatcher runs in `parent serve` with or without `--web`.
- Delivery limits beyond the note: the dispatcher's intake holds 256 events (full: dropped and logged); with 4 attempts in flight a subscription can hold up to 260 live deliveries; a delivery ended without an attempt (subscription removed, hub stopped) is recorded with the attempt number it was due for; stop waits up to 5 s for attempts in flight; retries are not resumed after a restart.
- URL rules beyond the note: no user or password in the URL, at most 2048 bytes, plain http also refused at dial time when the name resolves to a non-loopback address and never through a proxy; recorded reasons are short words (`HTTP <code>`, `timeout`, ...), never the receiver's body or the URL.
- `envmgr parent webhook deliveries` lists newest first; there is no CLI resend.
- Audit entries gained the fields `group` and `target`. No entry is written (D12 says every state-changing action writes one) for login and logout, for requests refused before the route runs (401, 403, 413, 429, and the Idempotency-Key layer's 400 and 409), for an Idempotency-Key replay, for a missing or failed TOTP re-check (400, 401, 429), for requests refused by input validation (400) or for dry runs. A fan-out that matches no machine writes one `ok` entry without a machine. There is no raw JSONL export route: the panel pages through `GET /api/v1/audit` and exports that.
- When the tags or inventory cannot be removed, a revoke or grant removal still stands (`ErrCleanupIncomplete`): since `572881b` `envmgr parent revoke` prints a warning and exits 0 (before: exit 1), the panel's grant removal answers 200 and audits `ok` (before: 500), and `agent leave` answers 204. Enrolling is refused (400 `enrollment failed`) and does not spend the invite while old records under the name cannot be removed or `tags.json` or `inventory.json` cannot be read (then no machine enrolls); since `7321964` the hub log names the file to repair.
- Since `7321964`: the child pings again half a second after a 401 and stops as revoked only when that is refused too; the hub retries a state read that reports the file missing while a recent temp file of it shows a replace under way (on Windows such a read made the hub answer a healthy child 401); the trailing `machine.inventory_changed` (D17) is skipped for a machine that left or is no longer enrolled; the separators U+2028 and U+2029 in child text become spaces.
- Removing the `inventory` grant deletes the stored inventory; tags and stored inventory of a machine that is no longer enrolled are ignored when read.
- An inventory upload answers 401 when the machine was revoked meanwhile, 403 when the grant was removed meanwhile, and (since `7321964`) 429 with `Retry-After` over the machine's upload budget: 5 at once, one more every 12 s and one per write the child applied, at most 20 saved up, checked before the state lock is taken.
- The child's inventory cadence (phase A): no hash-only heartbeat; it uploads on connect, right after a parent job that changed the machine, and every 10 minutes only when the inventory changed. Local changes on the child show up with the 10-minute check, and so does an upload deferred by a 429.
- The web server sets no `WriteTimeout` (a fan-out relays machine after machine, 15 s each), so a slow reader can hold a connection; `ReadHeaderTimeout` 10 s, `ReadTimeout` 30 s and 64 KiB headers still apply.
- 2026-12-09, review fix rounds (`d068b7f`, `cacb622`, `88290c0`, `e01eb58`): a fan-out whose machine tags cannot be read (`tags.json`, `agents.json`) now writes one `error` entry without a machine (`internal error`), and so does a template push that ends in 404 (`template not found`) or 500 (`internal error`, `templates.json` unreadable), as `fanout.put` with the template name as `profile` and the tags. `push-template` checks the template name and the tags before it looks the template up, so a push with no tags or an invalid tag is 400 even for an unknown template (before: 404). The trailing `machine.inventory_changed` (D17) is also skipped when the machine no longer holds the `inventory` grant; the hub reads the state files when the event falls due, and a state it cannot read still lets the event out. A token found gone from `tokens.json` when its `lastUsedAt` is recorded (revoked while its own request was being checked, or expired and dropped by another write) gets 401 but does not count toward the D7 lockout: the client held a valid token a moment before, so it is no guess (added without a decision; D7 names no such exception). When no `lastUsedAt` update is due, or the update is skipped (the lock not free within 100 ms, or taking it or reading `tokens.json` again fails), such a request still goes through.
