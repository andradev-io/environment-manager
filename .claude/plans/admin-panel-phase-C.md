# Admin Panel Phase C: Writes, Audit Log, Tags and Fan-Out, Grant Removal

## 1. Scope and Non-Goals

**Delivers (C1-C11):**
- C1 this design note.
- C2 profile writes from the panel and API: put (create/overwrite), set, unset, delete — relayed through `Hub.Relay` like the reveal endpoint. (C2 shipped 2026-12-07: endpoints, panel set-variable/delete UI, tests. Hosts and fan-out endpoints land with C3/C5.)
- C3 hosts writes and apply-profile behind the existing `hosts` grant, same relay pattern.
- C4 append-only JSONL audit log with rotation; every change through the panel/API records when, who, machine, operation, names, result — never values; UI view and export.
- C5 tags on machines and fan-out of one change to a group; offline machines listed as skipped.
- C6 profile templates stored on the parent (edit once, push to many).
- C7 grant removal from the panel behind a TOTP re-check; adding a grant from the panel is impossible (owner decision).
- C8-C11 tests, docs, reviews, owner sign-off.

**Does NOT deliver:** API tokens, idempotency, webhooks (phase D); dotfiles (E); packages (F); remote command execution (never); `pull` from the panel (pull stores a profile on the machine that runs it — that machine is the parent, and a parent-written profile would bypass the child's store; showing a child profile to the admin is already served by reveal).

## 2. Write API shapes (C2, C3)

Writes are resource-shaped like the existing GETs and reuse the reveal relay pattern (`POST /api/v1/profiles/{name}/reveal` builds a Job and calls `Hub.Relay`):

```
PUT    /api/v1/machines/{machine}/profiles/{profile}        body {"vars": {"K":"V", ...}}   (create or overwrite; no hosts entries from the panel)
POST   /api/v1/machines/{machine}/profiles/{profile}/set    body {"variable": "K", "value": "V"}
POST   /api/v1/machines/{machine}/profiles/{profile}/unset  body {"variable": "K"}
DELETE /api/v1/machines/{machine}/profiles/{profile}
POST   /api/v1/machines/{machine}/profiles/{profile}/apply  (C3: hosts.apply-profile; needs the hosts grant)
POST   /api/v1/machines/{machine}/hosts/apply               (C3: hosts.unapply; needs the hosts grant)
POST   /api/v1/machines/{machine}/hosts                     (C3: hosts.add {ip, hostnames, group, dryRun})
DELETE /api/v1/machines/{machine}/hosts/{hostname}          (C3: hosts.remove {group, dryRun})
POST   /api/v1/machines/{machine}/hosts/{group}/enabled     (C3: hosts.group {enable, dryRun})
```

- The `machine` path segment replaces reveal's `machine` body field: a write targets exactly one machine. Names are validated with the same rules as everywhere else (`profile.ValidName`, `hosts.ParseIP`/`NormalizeHostnames`/`ValidGroup` are re-checked by `Job.Validate()` on both hub and child).
- All are state-changing, so the existing `withSessionAndCSRF` middleware already enforces session + CSRF double-submit; no new middleware, no new auth code.
- No TOTP re-check for ordinary profile writes (the plan names reveal and grant removal as the dangerous actions). C3's apply/unapply change DNS resolution machine-wide, so they DO ask for a TOTP code like reveal does — consistent with "re-enter TOTP for dangerous actions" in the phase plan.
- Requests with a `dryRun` field (hosts) return the child's diff without writing; they still require session+CSRF (they exercise the same rights).
- Responses: `200 {"ok":true}` for mutations, plus the relay's `HostsResult` (`{path, changed, diff, backup, warning}`) for hosts operations. Errors are the standard `{"error": "..."}`.

### Fan-out (C5)

```
POST /api/v1/tags                body {"machine": "laptop", "tags": ["work", "linux"]}   (replaces the machine's tag set)
GET  /api/v1/tags                -> {"tags": {"work": ["laptop", "desktop"], ...}}
POST /api/v1/fanout/use          body {"tags": ["work"], "profile": "dev", "variable": "K", "value": "V"}
POST /api/v1/fanout/unset        body {"tags": ["work"], "profile": "dev", "variable": "K"}
POST /api/v1/fanout/delete       body {"tags": ["work"], "profile": "dev"}
POST /api/v1/fanout/apply        (C3) body {"tags": ["work"], "profile": "dev"}
```

Fan-out runs the same single-machine relay per matching machine, sequentially, and returns per-machine results:

```json
{"results": [{"machine": "laptop", "ok": true},
             {"machine": "desktop", "ok": false, "error": "...", "code": "not_granted"},
             {"machine": "offline-box", "ok": false, "skipped": true, "reason": "offline"}]}
```

Offline machines are listed as skipped (owner decision: skip first, queue later). A failure on one machine does not stop the others. Secret-reference profiles refuse per machine exactly as single writes do (the inventory check runs per machine before its relay).

## 3. Relay flow (no new capability)

Each handler builds the same `remote.Job{Op: OpPut|OpSet|OpUnset|OpDelete|OpHosts*}` the `envmgr parent` CLI builds and calls `Hub.Relay(ctx, machine, job)`. Nothing is added to `internal/remote/ops.go`: the child-side operations, the rw-role check (`Mutates()` + `RoleReadWrite`), the hosts-grant check (`IsHosts()` + `CapHosts`, on hub in Relay and again on child), and the secret-reference guard (`underSecretGuard` → `CodeSecretProfile`) already exist. The panel must not widen them.

Hub-side pre-checks before relaying (fast rejection, mirroring reveal):
1. machine exists (404 "machine not found"), online (409 "agent is offline");
2. role rw for mutations (403; the child refuses again — defense in depth);
3. hosts operations: agent has the `hosts` grant (403 "agent was not granted hosts editing");
4. for profile writes and apply: the cached inventory must not mark the profile `hasReferences` (400; the child refuses independently; a profile absent from inventory is allowed — a fresh put may create it, and the child still guards).

A shared helper `relayWrite(w, r, machine, job)` maps: `ErrAgentOffline`→409, `ErrRelayTimeout`→504, `ErrAgentReadOnly`→403, `ErrAgentNoHosts`→403, `ErrAgentNotFound`→404, `res.NotFound`→404, `res.Code==CodeSecretProfile`→400, other `res.Error`→400, transport error→500. `Hub.Relay` itself re-validates every job (`Job.Validate()`), so no handler can smuggle an unvalidated op.

## 4. Values

A write necessarily carries a value (that is its purpose: the parent chooses the child's value, exactly like `envmgr parent set`). Values travel in the request body only to the child and are **never** logged, never cached, never stored on the hub: the hub's result logging already logs op/profile/ok only (hub.go result handler), the web logger must do the same (log machine/op/profile/variable name, never the value), and the audit log (C4) stores names and results, never values. Write responses carry no values, only ok/diff/backup metadata. A hosts diff comes from the child's own file and is shown to the admin; it never includes profile variable values (the existing hostsGuard already hides secret-reference groups).

## 5. Audit log (C4)

- Storage: `<ENVMGR_HOME>/parent/audit.jsonl` — one JSON object per line, append-only, 0600, written under the hub state lock. No SQLite (owner decision).
- One entry: `{"ts":"2026-12-07T10:00:00Z","who":"admin","machine":"laptop","op":"profiles.set","profile":"dev","variable":"API_URL","tags":["work"],"result":"ok"}` — on failure `"result":"error","error":"..."` with the child's message (which never contains values; the child's own refusals quote names only). Fan-out writes one line per machine.
- **Never values:** the logger records variable NAMES, never `value`; the set/unset handlers strip values before constructing the audit entry. A test greps the audit file for the test value.
- Rotation: when the file exceeds 1 MiB, it is renamed `audit-<unixnano>.jsonl` (newest kept: current + 4 rotations, older deleted). Rotation happens before the append that would overflow, under the lock.
- Reveal is audited too (op `profiles.reveal`, result ok/error) — who saw what variable and when, still not the value itself.
- UI: an Audit screen listing the current file (newest first, cap ~200 lines per page) and an export button that downloads the current JSONL as-is. API: `GET /api/v1/audit?limit=&before=` (read-only).
- Writes go through a small `internal/web/audit.go` (`auditLogger` with `Append(entry)`); the hub's own CLI operations (`envmgr parent set` etc.) are NOT audited here — the audit log is the panel/API's (matches "every change through the panel or API" in the plan; the child keeps its own lines as it does for hosts).

## 6. Tags (C5)

- Storage: a new `<ENVMGR_HOME>/parent/tags.json` `{"laptop": ["work","linux"], ...}` (0600, atomic write, hub state lock). Not `agents.json`: that file is written by both the CLI and the hub, is keyed by credential hashes, and a tag write must not race an enrollment; a separate file keeps ownership clear.
- Tags are panel-side metadata only; the child never sees them. `HubState` gains `Tags()`/`SetTags(machine, []string)` (machine must be enrolled; tag names validated like profile names, max 8 per machine).
- Fan-out resolves tags to machine names at request time and relays sequentially; per-machine results as in section 2.

## 7. Grant removal (C7)

```
DELETE /api/v1/machines/{machine}/grants/{cap}   body {"totpCode": "123456"}
```

- Owner decision: the panel can only REMOVE a grant (`hosts`, `inventory`), never add one, so a stolen session cannot widen what a machine accepts. Adding a grant today takes a revoke and a re-invite with the grant (`envmgr parent revoke <agent>`, `envmgr parent invite --name <agent> --allow-hosts`, then `envmgr join <code> --force` on the child). `envmgr agent allow ...` on the child, as first drafted here, does not exist; it is planned in phase E (correction 2026-12-09).
- The endpoint requires a TOTP re-check (same `VerifyCode` + `ClaimTOTPStep` replay prevention + reveal limiter as reveal) because it reduces what the parent may do on a machine — a hostile session could otherwise blind the admin (drop `inventory` to hide a machine's state).
- Implementation: read agents.json under the hub state lock, remove the cap from the record, write atomically (`HubState.RemoveAgentCap`). The hub enforces the removal at once: every agent request and every relay re-reads agents.json, so the capability's jobs are refused and inventory uploads get 403. Removing `inventory` also deletes the stored inventory (phase D fix round). The child is not told: it keeps the grant in its `parent.json` until it is revoked and joins again (correction 2026-12-09; the first draft said the child learns the change on its next poll, which it does not).
- Adding a grant endpoint does not exist — the open question is settled in code, not just docs.

## 8. Profile templates (C6)

- `<ENVMGR_HOME>/parent/templates.json`: `{name: {"vars": {...}, "tags": ["work"]}}`, 0600.
- API: `GET /api/v1/templates`, `PUT /api/v1/templates/{name}` `{vars}`, `DELETE /api/v1/templates/{name}`, `POST /api/v1/fanout/push-template` `{tags, template}` — pushes the stored vars to every machine with the tag (same fan-out runner). Values stored in templates live on the parent disk like any other parent-side file; the UI masks them after save and never echoes them back (PUT response is ok-only; GET returns var names only).

## 9. UI (C2/C3/C5/C7 minimal)

- Profile detail: per machine card, when the instance is not locked, a "Set variable" dialog (variable + value) and buttons "Use on this machine" is NOT phase C (use is a local shell action); the write actions are Set/Unset variable, Delete profile (confirm dialog), with inline error display (403 read-only, 409 offline surface as the server's message).
- Machine detail: hosts tab gains apply/unapply profile + add/remove entry forms behind a "hosts not granted" disabled state when the caps lack `hosts`.
- Machine detail: a Tags editor (chips + add/remove).
- Machine detail: a "Remove grant" action per granted cap with a TOTP dialog (reuse the RevealDialog pattern).
- All strings in `content.ts`; MUI patterns as the existing screens.

## 10. Work split and tests (C8)

- Backend Go: `internal/web/api_writes.go` (profile writes + fanout), `api_hosts.go` (C3), `api_grants.go` + `api_audit.go` + `api_templates.go` (C4/C5/C6/C7), `audit.go`. `HubState` gains tags/templates helpers in `internal/remote/hubstate.go`.
- Go tests (pattern: `web_test.go` testEnv + `reveal_limit_test.go` fake agent over the in-process public handler):
  1. write happy path: set → fake child executes → ok; the child's store (a real temp `profile.Store` in a fake agent that answers like `remote.ExecuteJob`) shows the value.
  2. CSRF missing → 403 on every new POST/PUT/DELETE; no session → 401.
  3. role refusal: ro-role machine → 403 (hub pre-check), and a fake ro child also refuses (defense in depth).
  4. grant refusal: hosts op on a machine without the grant → 403.
  5. secret-ref profile: inventory says hasReferences → 400; a fake child with a real reference profile also refuses with CodeSecretProfile.
  6. no values: grep request/response cycle, web log, hub log, audit.jsonl for the test value.
  7. fan-out: two machines one tag, one offline → ok + skipped listing.
  8. grant removal: valid TOTP removes; replayed TOTP refused; (there is no add endpoint — test asserts 404/405 for an add-shaped request).
  9. audit rotation: inject entries past 1 MiB with a tiny limit override → rotated files exist, current file bounded.
- Panel: vitest for the new dialogs/buttons (write posts body with CSRF header; error message surfaces; grant removal requires 6-digit TOTP); `npm run typecheck && npm run lint && npm test`.

Commands: `go vet ./...`; `go test -buildvcs=false -count=1 ./internal/web/ ./internal/admin/ ./internal/remote/ ./commands/envmgr/parent/`; panel checks above.

## 11. Security summary

- Session + CSRF on every new endpoint (existing middleware, no opt-outs).
- No new grant, no new op, no new path handling in `internal/remote`: the child keeps refusing mutations for ro roles, hosts ops without the grant, and anything touching a reference profile.
- Values: body → child only; never logged, never audited, never stored hub-side, never in responses.
- TOTP re-check: reveal (existing), hosts apply/unapply (C3), grant removal (C7) — replay-protected via `ClaimTOTPStep`.
- Audit: append-only, rotated, 0600, names-only; viewable/exportable from the panel (read-only endpoint).
- Tags/templates/grants files 0600, atomic writes, hub state lock.
