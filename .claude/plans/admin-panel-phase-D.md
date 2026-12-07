# Admin Panel Phase D: API Tokens, Idempotency, Outgoing Webhooks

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
