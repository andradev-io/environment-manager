# Admin panel: progress

Tracks the build of `admin-panel.md` (the design) phase by phase. The agent prompt is `admin-panel-agent-prompt.md`.

## How to use this file

Every agent iteration, before it ends:

1. Update the marks below. Never delete a step; add new ones where they belong.
2. Add a line to the **Iteration log** (newest first).
3. Move anything that failed review, broke a test, or that the owner rejected into **Needs revision**, with the reason and the step id.
4. Commit this file together with the work it describes.

Marks:

| Mark | Meaning |
| --- | --- |
| `[ ]` | not started |
| `[~]` | in progress (say what is left in the step's note) |
| `[x]` | done: code, tests and docs merged on the phase branch |
| `[!]` | needs revision (listed in **Needs revision**) |

A step is `[x]` only when its tests run green and the docs it touches are updated. A phase is done only when every step is `[x]`, its review steps passed, and the owner said "go" for the next phase.

Current phase: **D** (C1-C9 + C11 done; C10 formal reviews of the merged round still open; D1 done; D2-D7 in progress 2026-12-08 — code and docs written, Go verification deferred: no toolchain in the build container; see Iteration log)

## Phase A: background service and inventory

- [x] A1. Design note `admin-panel-phase-A.md`: service layout per OS, `inventory` payload, periodic report, hash-only report when unchanged.
- [x] A2. `envmgr parent service install|uninstall|status` (Windows scheduled task or service via `--mode`, systemd user unit, launchd agent), tested with fakes only.
- [x] A3. `envmgr agent service install|uninstall|status`, same rules.
- [x] A4. `inventory` grant (on by default for new invites; existing children keep working).
- [x] A5. `inventory` operation on the child: system, profiles (names, variable names, flags; never values or references), hosts block, dotfiles summary, packages `Check`.
- [x] A6. Periodic report every 10 min and after local changes (dirty flag + timer); hash only when nothing changed; stored on the hub.
- [x] A7. Older child answers "unknown operation": mapped to `CodeUnknownOperation`, shown as "update envmgr".
- [x] A8. `envmgr parent inventory <agent>` CLI to read it.
- [x] A9. Tests: real hub on `127.0.0.1:0`; no values in inventory; grant checked on hub and child.
- [x] A10. Docs: `remote.md`, `goals.md` (service question closed), README, CLAUDE.md "Current state", indexes.
- [x] A11. `code-review` (high) and `security-review` passed; 3 important findings fixed (empty homeDir in ExecuteJob, dirty flag lost on upload failure, unescaped XML quotes in launchd plist).
- [x] A12. Owner said "go" for phase B.

## Phase B: web listener, login, read-only panel

- [x] B1. Design note `admin-panel-phase-B.md`: API shapes for `GET /api/v1`, session and CSRF flow, UI screens.
- [x] B2. Third listener: `--web`, `--web-addr` (default `127.0.0.1:7780`), `--web-cert`/`--web-key`; never serves `/v1/agent/*`.
- [x] B3. Non-loopback bind refused until admin + TOTP exist; warning printed.
- [x] B4. `envmgr parent admin init` (local only): argon2id password, in-house TOTP (RFC 6238), terminal QR, 10 recovery codes.
- [x] B5. Login, sessions (`HttpOnly; Secure; SameSite=Strict`, 30 min idle, 12 h absolute), CSRF token, lockout per IP and account.
- [x] B6. `GET /api/v1`: machines, online state, inventory, profiles masked; secret-reference profiles shown locked.
- [x] B7. UI scaffold: Vite + React + MUI under `panel/`, embedded with `go:embed`; placeholder page when UI not built.
- [x] B8. UI screens: login, machine list, machine detail (inventory tabs), profile list, profile detail (masked vars, reveal button).
- [x] B9. Value reveal with TOTP re-check via OpReveal relay (never references).
- [x] B10. Tests: Go tests pass (admin 31, remote 53, parent 14, join); UI tests pass (13 vitest); typecheck + lint clean.
- [x] B11. Docs: `.claude/docs/admin-panel.md`, instruction for `admin init`, README, CLAUDE.md, indexes.
- [x] B12. `code-review` and `security-review` passed; findings fixed.
- [x] B13. Owner said "go" for phase C.

## Phase C: writes, audit, fan-out, grant removal

- [x] C1. Design note `admin-panel-phase-C.md`.
- [x] C2. Profile writes in API and UI (put, set, unset, delete) through `Hub.Relay`.
- [x] C3. Hosts writes and apply-profile in API and UI (behind the `hosts` grant).
- [x] C4. Audit log: append-only JSONL with rotation, no values; UI view and export.
- [x] C5. Tags on machines and fan-out of one change to a group; offline machines listed as skipped.
- [x] C6. Profile templates on the parent.
- [x] C7. Grant removal from the panel (TOTP re-check); adding a grant impossible from the panel.
- [x] C8. Tests: writes, audit content, fan-out results, grant cannot be widened, child refuses without grant.
- [x] C9. Docs updated.
- [ ] C10. `code-review` and `security-review` passed; findings fixed.
- [x] C11. Owner said "go" for the next phase (2026-12-07; C10 formal reviews still open).

## Phase D: API tokens and webhooks

- [x] D1. Design note `admin-panel-phase-D.md` (drafted and merged; the 3 confirmed review defects fixed 2026-12-07: token 64 hex chars, D1-D9 ids match this checklist, deliveries.jsonl stores the names-only payload).
- [~] D2. API tokens: `parent token create --scope ...` and UI; shown once, stored hashed, expiry required, scopes enforced; never admin actions. (Code + panel written 2026-12-08; Go tests written but not yet run — no toolchain in the build container.)
- [~] D3. `Idempotency-Key` on writes. (In-memory cache + middleware on both auth paths written 2026-12-08; tests written, not run.)
- [~] D4. Outgoing webhooks: subscriptions per event, signed `X-Envmgr-Signature: t=<unix>,v1=<HMAC-SHA256>`, HTTPS only (loopback HTTP), no redirects, 5 s timeout, retries with backoff for 24 h. (Leaf package + hub emit points + serve wiring written 2026-12-08; tests written, not run.)
- [~] D5. Delivery log with "send again". (deliveries.jsonl rotation + resend via Store and dispatcher written 2026-12-08.)
- [~] D6. Tests: scopes, expiry, hashing, idempotency, signature, redirect refusal, no values in payloads. (Groups 1-10 written: internal/web 9 tests, internal/webhooks 10, internal/remote emit-point test, parent CLI 2, admin 8 pre-existing; nothing compiled or run yet — go vet/test pending a toolchain.)
- [~] D7. Docs and instruction for tokens and webhooks. (admin-panel.md phase D sections, .claude/instructions/admin-tokens-webhooks.md + indexes, CLAUDE.md sentence, CHANGELOG bullets written 2026-12-08.)
- [ ] D8. `code-review` and `security-review` passed; findings fixed.
- [ ] D9. Owner said "go" for the next phase.

## Phase E: remote dotfiles

- [ ] E1. Design note `admin-panel-phase-E.md`.
- [ ] E2. `dotfiles` grant and `envmgr agent allow dotfiles` on the child.
- [ ] E3. Operations on the registered repo only: `status`, `pull`, `link --plan`, `link` with plan id, `unlink`; no clone, no path or URL from the network.
- [ ] E4. UI and API for them; link needs TOTP re-check.
- [ ] E5. Tests: plan id mismatch refused, no grant refused, no path from the network.
- [ ] E6. Docs updated (`dotfiles.md`, `admin-panel.md`).
- [ ] E7. `code-review` and `security-review` passed; findings fixed.
- [ ] E8. Owner said "go" for the next phase.

## Phase F: package requests with local approval

- [ ] F1. Design note `admin-panel-phase-F.md`.
- [ ] F2. `packages` grant and `envmgr agent allow packages`.
- [ ] F3. Request from the panel: groups from the child's file or catalog ids only.
- [ ] F4. Child builds the plan with the existing engine (read-only queries) and returns it.
- [ ] F5. Local approval: `envmgr packages pending`, TUI, tray notification; full review; nothing unattended.
- [ ] F6. Result back to the panel and webhooks.
- [ ] F7. Tests with fakes only (never a real package manager on the dev machine).
- [ ] F8. Docs updated (`packages.md`, `admin-panel.md`).
- [ ] F9. `code-review` and `security-review` passed; findings fixed.
- [ ] F10. Owner accepted the finished panel.

## Needs revision

Format: `- <step id>: <what is wrong> (found <date> by <review / test / owner>)`.

None yet.

## Iteration log

Format: `- <date> <branch>: <steps moved and to what>; tests <command and counts>; notes`.

- 2026-12-08 main (uncommitted working tree): D2-D7 moved to [~] — code, tests and docs all written, nothing merged or verified. Parallel team run: WP-4 panel (from previous session, accepted uncommitted), WP-1 tokens+withAuth+idempotency (agent, accepted after on-disk verification), WP-2 webhooks (agent died 4x on gateway 524s, taken over inline: hub struct field + emit points machine.online/offline with offline grace window, operation.failed, profile.changed/hosts.changed on successful mutations only, machine.inventory_changed hash-before-save; serve.go notifier always; 10 webhooks tests + hub emit test), WP-3 CLI token/webhook (agent, accepted; Store-based call sites, secret/payload stripped from views), WP-5 docs (agent, accepted). Integration: RegisterWebhookRest + registerTokenRest wired after registerPhaseCRest, 36-entry route-scope table with scopeNever marks, login_failed emit in the login handler via Hub.Emit, worktree partials from the stopped 2026-12-07 agents rescued into the main tree (worktrees untouched). Tests WRITTEN not run: no Go toolchain in the container and go.dev/dl.google.com/proxy.golang.org blocked by the network allowlist; panel typecheck+lint green, vitest blocked on Node 18 (vitest 5 needs >=20.12). Next: run go vet ./... + go test -buildvcs=false ./... + panel vitest on a machine with Go 1.24+/Node 22, fix findings, then commit (checklist item 5) — commit is gated on the green suite per the handoff.

- 2026-12-07 main: C11 moved to [x] (owner go for phase D, given after the merge round) and D1 to [x] (design note merged and spec-fixed); C10 formal code/security reviews of the merged round remain open; no code change.

- 2026-12-07 main merge round: C4-C6, C8, C9 moved to [x]; merged the 7 review-approved branches (ci-fish-roundtrip, phase-c-docs, phase-c-hosts-grants, phase-c-audit-fanout, phase-c-panel-polish, phase-c-ui, phase-d-design) into main after a 14-agent branch review with adversarial verification (verdicts: 1 merge, 6 merge-with-fixes, 0 hold); confirmed findings fixed at merge: registerPhaseCRest wired into NewHandler (the C4-C6 endpoints were dead code on their branch), panel fetchAudit unwraps {"entries": [...]}, useAudit refetches on limit change, template edit excludes empty-value rows instead of silently storing '' (note added in the edit dialog, test updated), phase-D note fixes (token is 64 hex chars, D1-D9 ids match this checklist, deliveries.jsonl stores the names-only payload so resend has something to re-queue), admin-panel.md fanout/apply → push-template, CLAUDE.md fish line updated, ConfirmDialog delete strings via content.ts, trailing newlines on panel files; tests `go vet ./...` clean, `go test -buildvcs=false ./...` green, panel typecheck+lint+vitest 49/49 green; embedded dist left at the committed placeholder (repo convention: CI builds the panel; a manual rebuild was reverted) and the `make panel` target fixed to actually run — it was shadowed by the `panel/` directory (no .PHONY); C10 (formal code-review/security-review on the merged round) and C11 (owner go) still open.

- 2026-12-07 phase-c-hosts-grants: C3 and C7 moved to [x]; hosts writes (`internal/web/api_hosts.go`: apply-profile, unapply, add, remove, group enable/disable on `/api/v1/machines/{machine}/...`, same remote.Job shapes as the parent hosts CLI, relayed via Hub.Relay; apply/unapply re-ask TOTP through a shared checkTOTP helper = reveal limiter + admin.VerifyCode + ClaimTOTPStep, dry runs return the child's HostsResult diff with session+CSRF only) and grant removal (`internal/web/api_grants.go`: DELETE `/machines/{m}/grants/{cap}` behind the same TOTP re-check, only `hosts`/`inventory` removable, new `HubState.RemoveAgentCap` under the state lock; no add-grant endpoint); panel: hosts forms + new Grants tab in MachineDetail, RemoveGrantDialog with 6-digit TOTP; tests `go vet ./...` clean, `go test ./internal/web/ ./internal/admin/ ./internal/remote/ ./commands/envmgr/parent/` all pass (8 new tests in hosts_grants_test.go: dry-run vs real write into a real child hosts file, wrong/missing/replayed TOTP, session+CSRF, no-grant 403 hub-side, grant removal happy/replay/400/405, no totp in logs), `GOTOOLCHAIN=go1.26.0 go test ./internal/web/` pass, panel typecheck+lint+vitest 26/26 (6 new RemoveGrantDialog tests); C4 audit log, C5 tags/fan-out, C6 templates remain.
- 2026-12-07 phase-c: C1–C2 moved to [x]; design note `.claude/plans/admin-panel-phase-C.md` (covers C1–C11; writes through Hub.Relay with no new child op, JSONL audit with rotation and no values, tags.json + fan-out with offline skipped, grant removal behind TOTP, no grant-add endpoint; panel pull excluded by design); C2 implemented: `internal/web/api_writes.go` (PUT/POST set/unset/DELETE profile endpoints on `/api/v1/machines/{machine}/profiles/...`, hub-side inventory pre-check for reference profiles, error mapping incl. 409 offline / 403 read-only), routes in handler.go, panel: set/unset/delete actions on ProfileDetail + SetVariableDialog with error display, api client + types + content strings, useProfileWrite hook; tests `go vet ./...` clean, `go test ./internal/web/ ./internal/admin/ ./internal/remote/ ./commands/envmgr/parent/` all pass (7 new write tests: happy path into a real child store via runExecutingAgent, CSRF/session enforced, ro-role refusal, secret-ref refused hub+child, no values in logs/response), panel typecheck+lint+vitest 20/20 (5 new SetVariableDialog tests); deferred: C3–C7 (audit log, fan-out, tags, templates, grant removal), full push/pull from the panel (push covered as put).

- 2026-12-06 phase-b: B11–B12 moved to [x]; security-review PASS (no HIGH/MEDIUM); code-review (high) found 3 important + 4 nit, all fixed: panel inventory types matched to the Go structs (hosts/dotfiles/packages tabs), lastSeen optional with a never-seen fallback, writeJSONError via json.Marshal (control chars safe), Agent.inventoryDirty atomic.Bool, per-OS processAlive (alive_unix.go / alive_windows.go), rejection sampling for recovery codes, session cleanup goroutine stopped on hub Close; internal/packages/pkgid moved to internal/pkgid and the child's packages check now goes through remote.InventoryPackagesProbe wired in commands/envmgr/inventory_probe.go, so TestRemoteDoesNotDependOnPackages passes again; tests: go vet clean, go test ./... green except the pre-existing TestRoundTripPowerShell (fails on main too), panel typecheck+lint+vitest 15/15, panel rebuilt.
- 2026-12-06 phase-b: B1–B10 moved to [x]; P1 admin init+auth (internal/admin/: creds, totp, qr, session, csrf, lockout; 31 tests pass); P2 web listener+API (internal/web/: server, handler, middleware, login/machines/profiles/reveal endpoints; OpReveal in ops.go; --web flags in serve.go; non-loopback refusal; join_test.go fixed for new StartHub signature); P3 UI scaffold (panel/: Vite+React+MUI, 5 screens, 13 vitest tests, typecheck+lint clean, build produces dist/); integration: go vet clean, go test passes (admin 31, remote 53, parent 14, join, service 8). B11 docs and B12 reviews pending.
- 2026-12-06 phase-a: A10–A11 moved to [x]; docs updated (remote.md service+inventory sections, goals.md service question closed, README index, CLAUDE.md Current state); code-review (high) found 3 important issues fixed (empty homeDir in ExecuteJob → derive from Store.Dir, dirty flag lost on upload failure → uploadInventory returns bool, unescaped XML quotes in launchd plist → added &quot;/&apos;); security-review PASS (no HIGH/MEDIUM findings); go vet + go test green.
- 2026-12-06 phase-a: A1–A9 moved to [x]; tests `go vet ./...` clean, `go test ./internal/service/... ./internal/remote/... ./commands/envmgr/parent/...` all pass (service 8, remote 53, parent 14); P1 service install (PASS), P2 inventory op (PASS after fix round 1: dirty flag, hash timestamp, unknown-op mapping, 6 dedicated tests), P3 inventory CLI (PASS); A10 docs and A11 reviews pending.
- 2026-12-05 main: file created; nothing built.
