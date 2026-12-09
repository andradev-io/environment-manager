# Remote control: parent (hub) and children

Goal 2 in `goals.md`, as decided by the owner: one machine, the **parent**, controls the **profiles** of other machines, the **children**.

- **The child dials the parent** (hub model). Children open no port, so this works behind NAT. Only the parent listens.
- **A child joins with a single-use, expiring join code** that the parent prints.

Scope is deliberately narrow. The only operations are: list, get, put and delete a profile (variables and hosts entries), set or unset one variable, and `reveal` one variable's value (the admin panel's reveal, behind a TOTP re-check; refused for a profile with secret references). With an explicit, off-by-default grant (`invite --allow-hosts`), a parent may also list and edit the envmgr block of the child's own hosts file and apply a child profile's hosts entries (`hosts.*` operations; see `hosts.md`). With the `inventory` grant (on by default; `invite --no-inventory` leaves it out) the child reports a read-only summary of its configuration (see "Inventory"). With the child-local `dotfiles` allowance, which only the person at the child gives (`envmgr agent allow dotfiles`), a parent may check, pull, plan, link and unlink the child's registered dotfiles repository (`dotfiles.*` operations, admin panel phase E, on branch `phase-e` and not merged; see "Remote dotfiles" and `dotfiles.md`). There is **no remote command execution, no shell and no arbitrary paths**.

Code:
- `internal/remote/`: identity, hub state, hub, admin API, child agent, operations, inventory, hub events (`hub_events.go`, `hub_presence.go`).
- `commands/envmgr/parent/` (`envmgr parent ...`).
- `commands/envmgr/join/` (`envmgr join`).
- `commands/envmgr/agent/` (`envmgr agent ...`).
- The admin panel on the hub (web listener, login, API tokens, webhooks): `internal/web/`, `internal/admin/`, `internal/webhooks/`; see `admin-panel.md`.

The remote code (`internal/remote/`) uses the standard library only; the admin panel adds `golang.org/x/crypto` (argon2id and bcrypt, in `internal/admin/`). This model replaced the earlier `serve`/`remote add` shared-token design completely; there is no legacy path.

## Who can control whom

- A child is bound to **exactly one parent**: the one whose code it used. `join` refuses a second parent unless you pass `--force`, which replaces the binding and tells the old parent best-effort.
- A child takes instructions only from responses on its **own outbound, authenticated TLS connection** to the **pinned** parent certificate. Nothing else can reach it.
- On the parent, only the **local admin** and the **admin panel** can drive children:
  - every `envmgr parent ...` command reads the state files, or talks to the hub's loopback admin API with a per-start admin token;
  - the web listener (off unless `envmgr parent serve --web`) lists machines and relays operations only for a logged-in admin session (password and TOTP) or an API token with the needed scope (`admin-panel.md`);
  - nothing on the network can create invites or add a grant.
- Each invite grants a role, and the stricter rule always wins:
  - `rw`: read and write.
  - `ro` (`invite --read-only`): read only. The hub refuses mutations for `ro` children, and the child refuses them again on its side.
- Capabilities are extra grants on top of the role, stored in `agents.json` and `parent.json` like the role. Hub and child both enforce them.
  - `hosts` (`invite --allow-hosts`, off by default): allows `hosts.*` operations (reads for `ro`, edits only for `rw`).
  - `inventory` (on by default; `invite --no-inventory` leaves it out): the child uploads its inventory and answers the `inventory` operation.
  - A grant is added only by revoking the child and inviting it again with the grant. The admin panel can remove `hosts` or `inventory` (with a TOTP re-check): the hub enforces the removal at once and, for `inventory`, deletes the stored inventory. That covers jobs already waiting in the child's queue (C10): when a poll takes a hosts job whose `hosts` grant is gone, or an `inventory` job whose `inventory` grant is gone, the hub refuses it with the refusal a new job gets (403 `agent was not granted hosts editing (revoke it and re-invite with --allow-hosts)`, or `agent was not granted inventory (revoke it and re-invite without --no-inventory)`, 400 on the admin API), hands nothing to the child, fires no event and logs nothing; the poll stays open for the next job. A job the child already took still runs. The child is not told: it keeps the grant in its `parent.json` until it is revoked and joins again (its inventory uploads then get 403).
  - `dotfiles` (phase E): a **child-local allowance**, never part of an invite. Only the person at the child gives it, with `envmgr agent allow dotfiles` (a terminal on stdin and stderr, a disclosure of what the parent may then do, a question whose default is no, no `--yes`). `allow` tells the parent first (`POST /v1/agent/caps`) and records `{cap, since}` in `parent.json`'s `allowed` list only after the parent's 204, under the binding lock and only while the file still holds the credential it announced with. The hub keeps a mirror of it in `agents.json` (`caps` gains `dotfiles`), which only lets it refuse early; the child checks its own file again for every dotfiles job. `envmgr agent deny dotfiles` removes the allowance locally first and then tells the parent, best effort. The panel can remove the mirror (TOTP re-check); the child learns it from the caps of its next ping, and its reconcile then deletes the local allowance, which only `envmgr agent allow dotfiles` on the machine gives back. A new `join` starts without it. Phase F plans a `packages` allowance the same way.

## Secret references

A parent gets **no** access to a profile with secret references (`secrets.md`; owner decision). The child enforces it:

- `get`, `put`, `set`, `unset`, `delete` and `hosts.apply-profile` (dry run included) on such a profile are refused with code `secret_profile`. `list` still shows the name.
- A profile that exists but cannot be read is refused too (fail closed). Check and change happen under the store lock.
- Hosts mutations (`hosts.apply-profile`, `hosts.unapply`, `hosts.add`, `hosts.remove`; dry runs too) are refused with `secret_profile` when they would replace, remove or change the managed group of a profile with references or of one that cannot be read (`hosts.group` cannot name a profile group at all since C10; see Lifecycle 5); `apply-profile` and `unapply` also when the recorded applied profile is such a profile (`internal/remote/hosts_guard.go`). Allowed edits return a diff without the protected groups' entries. `hosts.list` still shows the file as it is (it is world-readable). Lock order: the store lock, then the hosts-file lock.
- Jobs have no `secrets` field; one added by hand is ignored.
- On the parent side `push` of a local profile with references is refused before sending, and a child's answer containing references is dropped (hub and CLI): a child is untrusted and must not plant references in the parent's store. **References are only ever created by a local command.**
- `parent pull` never replaces a local profile that has references, nor one that cannot be read, even with `--force` (checked before contacting the child and again under the store lock before writing); the error says to delete or rename it first. Pull drops a child's config-server `source` (a child must not choose which server this machine contacts) and says so on stderr.
- Not covered: with `--allow-hosts` a parent can still redirect a host name of a profile without references, which may later receive a secret.

### Profiles written from another machine

Every successful `put`, `set` and `unset` from a parent (also when it creates the profile) marks the child's profile `remoteWritten`; `parent pull` marks the copy it stores on the parent machine. `envmgr secrets ref` (and `profile.Store.SetSecret`) then refuses that profile until the user reviews its values and passes `--accept-parent-values`, which saves the reference and clears the mark: the parent is locked out from then on because the profile has references. Details and the reasoning: `secrets.md`, "Profiles written from another machine".

- A parent keeps managing a marked profile that has no references (unchanged).
- A job cannot clear or choose the mark: `put` builds the profile on the child from the allowed fields (variables and hosts entries; it keeps the child's own config-server source, see Lifecycle 5), unknown keys are dropped.
- The mark does not travel: the child strips it from its `get` answer (an older hub decodes results strictly and would refuse an unknown field); a new hub and `CheckChildProfile` accept it, and the parent ignores the value it gets.
- Profiles written before this version carry no mark, and an older envmgr drops it when it saves.
- An agent older than this feature does not enforce these refusals, although it cannot load such a file; its `put` and `delete` can destroy one. Restart agents after updating.

## Lifecycle

1. **Parent** runs `envmgr parent serve` (foreground).
   - First run creates a self-signed ECDSA P-256 certificate in `<ENVMGR_HOME>/parent/`.
   - Every start prints the SHA-256 fingerprint.
   - It binds `127.0.0.1:7777` by default. Any other `--addr` prints a warning.
   - `--home <dir>` is the envmgr home directory (default: `$ENVMGR_HOME`, else `<user config dir>/envmgr`). It sets `ENVMGR_HOME` for this process, made absolute, before anything is read, so the hub's state files, the profile store and everything else under the home follow it. An installed service passes it (see "Background service"), because a Windows scheduled task cannot carry environment variables.
2. **Parent** runs `envmgr parent invite [--name laptop] [--expires 15m] [--read-only] [--allow-hosts] [--no-inventory] [--addr-public host:port]`.
   - It creates a 32-byte random secret and stores only its SHA-256, with expiry, name, role and capabilities.
   - It prints `envmgr join <code>`.
   - The code is `base64url(JSON{addr, fp, secret, name?, exp})`.
   - `addr` defaults to the running hub's listen address. Pass `--addr-public` when children must use another address, such as a LAN IP, a DNS name or a port forward.
3. **Child** runs `envmgr join <code> [--name n]`.
   - It pins `fp` and refuses any other certificate.
   - It POSTs `/v1/enroll {secret, name}`.
   - The hub consumes the invite atomically under a lock, so it is single use. Expired, used, cancelled or unknown codes all get a bare 401.
   - Tags or a stored inventory left under the same name by an earlier revoke are removed first. If they cannot be, or `tags.json` or `inventory.json` cannot be read, the hub answers 400 `enrollment failed`, its log names the file to repair, and the code stays unused; while such a file cannot be read, no machine can enroll.
   - The hub returns a long-lived per-child credential (32 random bytes; the hub stores only its hash).
   - The child saves `<ENVMGR_HOME>/agent/parent.json` (0600) and starts the loop. Use `--no-run` to only enroll.
   - If the parent fixed `--name`, the child cannot change it. Otherwise the child's `--name` is used, or a generated `agent-xxxxxx`.
4. **Loop** (`envmgr agent run`, or the tail of `join`):
   - `envmgr agent run --home <dir>` takes the same flag as `parent serve` (step 1), with the same default; the binding is then `<dir>/agent/parent.json`. `join` has no `--home`: it uses `ENVMGR_HOME`.
   - It pings, then long-polls `GET /v1/agent/poll` (held about 25 s).
   - It runs only allow-listed operations, validating every name, and POSTs `/v1/agent/result/{id}`.
   - Network errors reconnect with capped exponential backoff (1 s up to 60 s).
   - A 401 means revoked: the child pings again half a second later and stops, telling the user, only when that is refused too (a ping that passes keeps the loop going; an older parent on Windows could refuse a healthy child for a moment while it rewrote its state). So the hub sends 401 only when it has read its state and the credential is not in it. When it cannot read the state it denies with 503, which the child retries and which does not count towards the lockout.
   - A refused answer is posted once more: when the parent answers a result post with 401 and the confirming ping half a second later passes, the child posts the same answer again. A second 401 is checked the same way: a refused ping stops the loop as revoked, a passing one drops the answer with a log line that names only the operation. A 404 to either post means the parent stopped waiting, and the answer is dropped quietly. There is never a third post.
   - Ctrl+C or SIGTERM (a systemd or launchd stop, a plain `kill`) stops it cleanly. SIGHUP is not handled, so `nohup` keeps working.
5. **Parent operations** go through the hub, which relays them to the child and waits about 15 s for its answer:

   ```text
   parent profiles|show|push|pull|set|unset|delete <agent> ...
   parent hosts <agent> list|add|remove|group ...    # needs the hosts grant
   parent hosts <agent> apply-profile <p> | unapply [--dry-run]   # grant + rw
   ```

   - Profiles carry their hosts entries (`profiles.md`): `push`/`pull`/`get`/`put` include them (the `Profile` JSON and `JobArgs.hosts`), `parent show` prints both sections (variables masked). Editing a child's profile hosts entries is a profile edit and needs no grant. Version note: a child older than this field ignores `hosts` in a `put` and stores none; an older parent's `push` sends none.
   - `push` (a `put`) replaces the variables of the child's profile. The child keeps its own hosts entries when the pushed profile has none, and always keeps its own config-server `source` (phase D fix round, branch `phase-d`; decision D21). A child from before that change replaces the whole profile: a push without hosts entries removes the child's entries and its source. The admin panel's profile `PUT` and template push send variables only and follow the same rule.
   - Applying a profile's hosts on a child is `parent hosts <agent> apply-profile <p>`: the child applies its **own** profile `<p>` (push yours first), only the name travels. There is no `parent apply` for the environment: a parent cannot change the child's shells.
   - A parent cannot write a variable whose name starts with `ENVMGR_` (any letter case) or a value with a NUL byte (C10): such a variable would be stored, and `envmgr use` and `run` would then refuse the whole profile on the child. `set` and `put` (so `push`) are refused with `variable "<NAME>" uses the reserved ENVMGR_ prefix` or `value of "<NAME>" contains a NUL byte` by the hub before relaying and by the child (`Job.Validate`). `unset` still accepts such a name, so one stored earlier can be removed.
   - A parent cannot switch a profile group (`profile:<name>`) on or off (C10): `parent hosts <agent> group enable|disable profile:<p>` and any relayed `hosts.group` job naming one are refused, dry runs too, by the CLI, the hub and the child, with ``group "profile:<p>" holds the hosts of profile "<p>" and is managed by `envmgr hosts apply`: edit the profile (envmgr profile hosts add|remove <p> ...) and apply it again``. A parent changes a profile group only through `apply-profile` and `unapply`. A local `envmgr hosts group enable|disable profile:<p>` on the machine still works (`hosts.md`).
   - An offline child fails at once ("agent is offline"); a child that already has 8 jobs queued fails with "agent is busy, try again". A child with a dotfiles job in hand takes no other job until that one ends: every relay to it fails with "agent is busy with a dotfiles change, try again" (the panel and API: 409 `busy`; see "Remote dotfiles").
   - No answer within about 15 s: a job that never reached the child fails with "agent did not answer in time"; a change the child was handed (not a dry run, not a read) fails with "agent did not answer in time; the child was handed the job, so the change may have been applied" (C10). Check the child (for example `parent show`) before you retry.
   - The hub takes one answer per job: a second or late answer gets 404 and changes nothing.
6. **Revoke** with `envmgr parent revoke <agent>`.
   - It removes the child from `agents.json`, then its tags (`tags.json`) and stored inventory (`inventory.json`), so a machine enrolled later under the same name starts clean.
   - If the tags or the inventory cannot be removed, the revoke still stands (the credential no longer works): the command prints `warning: agent "<name>" was revoked, but the machine's tags or stored inventory could not all be removed: <cause>`, then the usual `revoked` line, and exits 0.
   - A running hub notices within 2 s, even during an open long-poll, and the child's next request gets 401.
   - The child side can also run `envmgr agent leave`, which deletes the local binding and tells the parent; the hub then revokes it the same way.
7. **Re-invite / rotate**: revoke, then issue a new invite. The child joins again with `--force` if it still has the old binding.

`envmgr parent invites` lists pending invites (name, role, caps, created, expires; never secrets). `envmgr parent cancel <invite-name>` withdraws one. `envmgr parent agents` shows name, role, caps, enrolled-at, last-seen and online; when the hub is down everything shows offline. `envmgr agent status` shows the parent, role, caps, the local allowances with their dates (`allowed:`), fingerprint and whether the parent still accepts this child; when the parent's ping no longer lists an allowance it adds `note: the parent no longer lists dotfiles; the running agent removes the local allowance at its next check`. `envmgr agent leave` says that the local allowances went with the binding.

Exact commands for two machines are in `.claude/instructions/connect-a-child.md`.

## Files

| Machine | File | Content | Notes |
| --- | --- | --- | --- |
| parent | `parent/server.crt`, `server.key` | hub TLS identity | key 0600. Deleting both changes the fingerprint and every child must re-join. |
| parent | `parent/invites.json` | pending invites: name, role, caps, secret **hash**, expiry | 0600 |
| parent | `parent/agents.json` | children: name, role, caps, credential **hash**, enrolled-at | 0600 |
| parent | `parent/agents-seen.json` | last-seen per child | 0600, written only by the hub |
| parent | `parent/admin.json` | loopback admin address, **admin token**, fingerprint, public address, pid, web panel address (`webAddr`, with `--web`) | 0600. New token on every start, removed on clean shutdown. |
| parent | `parent/state.lock` | cross-process lock for state changes | transient |
| parent | `parent/inventory.json` | latest inventory per enrolled child (names, never values) | 0600. Written by the hub from uploads; an entry goes when the child is revoked or loses the `inventory` grant. |
| parent | `parent/admin-creds.json` | admin panel password hash (argon2id), **TOTP secret**, recovery-code hashes | 0600. `envmgr parent admin init`. |
| parent | `parent/tags.json` | machine tags | 0600. Written by the admin panel; `parent revoke`, `agent leave` and a new enrollment under the same name remove a machine's tags. |
| parent | `parent/templates.json` | profile templates (**values in clear**) | 0600. Admin panel only. |
| parent | `parent/audit.jsonl`, `audit-<unixnano>.jsonl` | panel and API audit log: names and results, never values | 0600, append-only, rotated at 1 MiB, 4 rotated files kept (more while the oldest cannot be removed; the stamp has 19 digits, and other `audit-*.jsonl` names are left alone; `admin-panel.md`, "Audit log"). |
| parent | `parent/tokens.json`, `parent/tokens.lock` | API tokens: name, prefix, scopes, dates, bcrypt **hash** | 0600. `envmgr parent token` and the panel. |
| parent | `parent/subscriptions.json`, `parent/subscriptions.lock` | webhook subscriptions with their **signing secrets** | 0600. `envmgr parent webhook` and the panel. |
| parent | `parent/deliveries.jsonl`, `deliveries-<unixnano>.jsonl` | one record per webhook delivery attempt, with its payload (names, never values) | 0600, rotated at 1 MiB, 4 rotated files kept. |
| child | `agent/parent.json` | parent address, pinned fingerprint, **this child's credential**, name, role, caps, and since phase E the local allowances (`allowed: [{cap, since}]`) | 0600. Read through the same retried reader as the hub's state files. An entry for a capability this envmgr does not know is kept as it was read when the file is rewritten. |
| child | `agent/parent.lock` | binding lock (`internal/filelock`): every read-modify-write of `parent.json` (`join`, `leave`, `allow`, `deny`, the reconcile) runs under it, never across a network call | never removed |
| child | `agent/parent.allow.lock` | held by `envmgr agent allow` from before its announce until its write; a dotfiles job that finds no allowance while it is held waits up to 3 s for the write | never removed |
| child | `dotfiles/no-hooks` | the empty folder hardened git runs use as `core.hooksPath` (`dotfiles.md`) | 0700, must stay empty |

All JSON state files are written atomically (temp file plus rename); `audit.jsonl` and `deliveries.jsonl` are appended to. Windows briefly refuses to open a file that is being replaced, or reports it missing, or refuses to recreate a lock file that is being deleted, so reads retry for up to about half a second (a missing file only while a temp file of it, changed less than 30 s ago, shows a replace under way) and the lock waits as if it were held. Both the hub and the CLI re-read the state on every use, so `invite`, `cancel` and `revoke` take effect on a running hub without a restart. Raw invite secrets and child credentials are never stored on the parent; a test reads every parent file to check this. The admin token in `admin.json` and the child's own credential in `parent.json` are the only stored bearer secrets, by necessity. Other secrets kept in clear, also by necessity: the panel's TOTP secret (`admin-creds.json`) and the webhook signing secrets (`subscriptions.json`; the hub signs with them); `templates.json` holds whatever values were typed into a template. On Windows the 0600 mode is not enforced, so protection relies on the user-profile ACLs.

## API

Public listener (TLS 1.3, `--addr`):

| Method | Path | Auth | Purpose |
| --- | --- | --- | --- |
| POST | `/v1/enroll` | invite secret in body | `{secret, name?}` returns `{name, role, caps?, credential, parent}`. 401 bare / 409 name in use / 429 lockout. |
| GET | `/v1/agent/poll` | Bearer credential | 200 `{id, op, args}`, or 204 after the hold time. 401 once revoked. Every Bearer route: 503 if the hub cannot check the credential. |
| POST | `/v1/agent/caps` | Bearer credential | phase E: the child announces a local allowance, `{cap, allowed}` (`cap` must be `dotfiles`). 204 on success. 400 `missing allowed`, or `only a capability the child allows itself (dotfiles) can be set here`. 401 when the machine was revoked or its name enrolled again. 429 `too many capability changes, try again later` with `Retry-After`, beyond 4 changes at once and then one more every 15 s per machine. 503 `the parent cannot record the change right now; try again later` with `Retry-After: 10` when `agents.json` cannot be read or the state lock is not obtained in time; never 401 for that, which a child takes as a revocation. An announcement that changes nothing is answered 204 from a read without the state lock: no write, no log line, no budget spent. A change is logged `agent=<name> allowed dotfiles on the machine` or `agent=<name> took back dotfiles on the machine`. Every allow, changed or not, stamps the mirror (see "Remote dotfiles"). The budget and the stamp live in memory and start again on a hub restart, a new enrollment under the name and `agent leave`. A parent older than phase E answers 404, and `allow` says `the parent runs an older envmgr; update it first`. |
| POST | `/v1/agent/result/{id}` | Bearer credential | `{ok, error?, code?, notFound?, profiles?, profile?, hosts?, inventory?, value?, dotfiles?}`. 404 `unknown job` if the job is not this child's, was already answered or is no longer awaited. The hub cleans `error` and `code` (control and format characters and the separators U+2028 and U+2029 become spaces; at most 1024 and 64 bytes) before the CLI, the panel, the audit log or a webhook sees them. `profile` may carry `remoteWritten` (accepted, ignored; new children never send it). |
| GET | `/v1/agent/ping` | Bearer credential | `{name, role, caps?, parent}` |
| POST | `/v1/agent/leave` | Bearer credential | revokes this child (204) |
| POST | `/v1/agent/inventory` | Bearer credential | the child's inventory upload, 204. 403 `inventory was not granted to this agent` without the grant. 429 `too many inventory uploads, try again later` with `Retry-After` over the machine's upload budget (see Limits). The hub computes the content hash itself and stores the upload in `inventory.json`. |

Operations (`op`): `list`, `get`, `put`, `delete`, `set`, `unset`, `reveal` (`profile` and `var`; refused with `secret_profile` for a profile with references) and, with the `inventory` grant, `inventory` (no args). `args` holds `profile`, `var`, `value`, `vars` and `hosts` (the hosts entries of a `put`). With the `hosts` grant: `hosts.list`, `hosts.add`, `hosts.remove`, `hosts.group`, `hosts.apply-profile`, `hosts.unapply`, with `ip`, `hostnames`, `group`, `enable` and `dryRun` (no path; `hosts.apply-profile` takes only `profile` and `dryRun`; see `hosts.md`). With the local `dotfiles` allowance (phase E): `dotfiles.status` and `dotfiles.pull` (no args), `dotfiles.plan` (`copy`), `dotfiles.link` (`planId`, required, 64 lower-case hex, and `copy`), `dotfiles.unlink` (`dryRun`); any other argument is refused by the hub and the child (`Job.Validate`). A child that does not know an operation answers `unknown operation`; the hub turns that into code `unknown_operation` and the error `this agent runs an older envmgr version that does not support this operation; update envmgr on that machine`.

Admin listener (TLS on `127.0.0.1:<random>`; the peer must be loopback; Bearer admin token from `admin.json`):
- `GET /admin/v1/agents`
- `POST /admin/v1/relay {agent, job}`. Errors: 404 unknown agent, 409 offline or busy (the child's queue full, or a dotfiles job in hand), 403 read-only or hosts not granted (also for a queued job whose grant was removed), 504 child timeout (the text says when the child was handed a change that may have been applied), 400 anything else (an invalid job, an `ENVMGR_` name or NUL value, a profile group toggle, the inventory grant missing). A `dotfiles.*` job is refused with 400 `dotfiles operations are only available from the panel`: the TOTP re-check on link must have no side door, and there is no `envmgr parent dotfiles` command.
- `GET /admin/v1/inventory/{agent}`: the stored inventory; 404 `no inventory for agent "<name>"`, 500 `internal error` when `inventory.json` cannot be read. The client escapes the name as one path segment (C10), and `parent inventory` refuses a name that fails the agent name rule first.

The admin API is not served on the public listener. The admin panel's web listener (`parent serve --web`) is a third listener with its own routes (`/api/v1/*` and the panel); it never serves `/v1/agent/*` or `/admin/v1/*`, and the public listener never serves the panel (`admin-panel.md`). A request for such a path on the web listener reaches no hub route, but it is answered with the panel's page (200 `text/html`) like any unknown path, not with 404; a 404 there is a leftover still open.

## Threat model and controls

| Threat | Control |
| --- | --- |
| Eavesdropping | TLS 1.3 on both listeners; no plain HTTP. |
| Rogue or MITM parent | The child pins the SHA-256 of the parent's leaf certificate from the join code (`InsecureSkipVerify` plus a constant-time `VerifyPeerCertificate`). It never uses system CAs, ignores proxies and does not follow redirects. A mismatch stops the loop for good. |
| Stolen or guessed join code | 256-bit secret, single use (consumed under a lock), expires (default 15 min), cancellable. Expired, used and unknown codes are indistinguishable (401, no detail). Treat a code like a password until it is used. |
| Enrollment or credential brute force | Per-IP lockout after 5 consecutive failures: 1 s, doubling up to 5 min (429), also against valid secrets during the lockout. The table is bounded. |
| Stolen child credential | Revoke on the parent; it takes effect within 2 s on a running hub. Credentials are per child, so one leak does not affect the others. |
| One child acting on another | Jobs are bound to the agent name. A child can only fetch its own queue and answer its own job ids (404 otherwise). |
| Network clients driving children | No network endpoint creates invites or adds a grant. The admin API listens on loopback only, checks the peer address and needs a per-start random token. The web listener is off unless `--web`, refuses a non-loopback address until the admin exists with TOTP, and relays only for an admin session (password and TOTP; CSRF on writes) or an API token with the needed scope; no token reaches reveal, grant removal, hosts apply/unapply or token management. Details in `admin-panel.md`. |
| A hostile child's answers | The hub cleans a child's error text and code (control and format characters become spaces, capped) and accepts one answer per job. A dotfiles answer is checked against its operation's shape and the limits, and its error text is replaced with the hub's fixed text. A child's capability announcements have a per-machine budget. The CLI escapes child text before printing it (`safeText`, `safeLine`, and the `--json` writer). |
| Path traversal / injection | `profile.ValidName` / `ValidVar` checked at the CLI, at the hub before relaying, and again on the child before executing; `ENVMGR_` names and NUL values refused on the hub and the child. Unknown operations are rejected. |
| Remote code execution | The child maps each allowed operation 1:1 to `profile.Store` (or, with the hosts grant, to `internal/hosts` on its own hosts file). There is no exec, shell or file path in the protocol. Values are data, though: a `rw` parent (and, through the panel, a session or a `profiles:write` token) chooses the values it writes, including variables that shells or programs run (`PROMPT_COMMAND`, `BASH_ENV`, `NODE_OPTIONS`, ...), so it controls what runs in shells that activate the profiles it wrote, the prompt hook's machine-wide selection included. That is the trust a `rw` binding gives; join with `--read-only` where it is not wanted. |
| A parent rewriting the home folder through dotfiles (phase E) | Consent stays on the child: only `envmgr agent allow dotfiles`, run there in a terminal, gives it, after a disclosure; no hub, panel, token or invite can. The child checks its own file for every job, so a hub that edits its mirror gains nothing. Only the registered repository; no clone, path, URL, branch, entry choice, `--force` or command. Link applies only a plan id the admin was shown, after a TOTP re-check, session only; status, plan, pull and unlink take a session or a `dotfiles:write` token. Remote pull is fast-forward only from the configured upstream, refused with local changes, and hardened (no hooks, fsmonitor, submodules, askpass or remote helpers; `dotfiles.md`). In link mode a pull changes what every linked file shows at once: the disclosure and the panel say so. Every pull, link and real unlink is audited and logged on the child; refused for privileged agents. `envmgr agent deny dotfiles` or the panel's grant removal takes it back. |
| DNS hijack through hosts edits | Separate `hosts` grant, off by default, visible on both sides, revocable; managed block only; critical names refused; child-side audit log and backups. Details in `hosts.md`. |
| Resource exhaustion | 1 MiB request body limit, 64 KiB headers, server timeouts (ReadHeader 10 s, Read 30 s, Write 45 s, Idle 90 s), client response limit 8 MiB, per-child job queue of 8. |
| Secret leakage | Logs carry agent name, operation and profile name, never values, secrets or tokens. Failed auth logs only IP and path. `parent show` masks values (`********`, length hidden) unless `--reveal`. Listings never print secrets. |

## Background service

`envmgr parent service install|uninstall|status` and `envmgr agent service install|uninstall|status` install the hub or agent as a background service (`envmgr-parent-serve`, `envmgr-agent-run`). On `main` both `service` groups are built but not attached to the CLI (the commands do not run); the phase D fix round on branch `phase-d` attached them.

- Linux: a systemd user unit, enabled but not started by `install` (it starts with the next login, or with `systemctl --user start envmgr-parent-serve`, or `envmgr-agent-run` for the agent); `loginctl enable-linger $USER` keeps it running after logout.
- macOS: a launchd agent, loaded and started by `install`.
- Windows: a scheduled task that runs at logon (`--mode task`, the default; `install` does not start it). `--mode service` registers a Windows service (needs elevation), but envmgr does not answer the Windows service manager yet, so that mode is untried.
- Home: when `ENVMGR_HOME` is set at install time, every platform and mode (the systemd unit, the launchd agent, the Windows task and `--mode service`) runs the service with `--home <that home, made absolute>`; `install` makes it absolute because the service starts in another folder. With `ENVMGR_HOME` unset nothing about the home is written, and the service uses the default home of the account it runs as.
- Logs: the launchd agent writes its output to `<home>/parent/service.log` or `<home>/agent/service.log` (the agent service never uses the parent folder); the systemd unit's output goes to the journal; the Windows task or service writes no log file (its output is not kept).
- The service runs the same binary with the same arguments as the foreground command, plus `--home <dir>` when `ENVMGR_HOME` was set at install, under the current user's identity (or the service account on Windows `--mode service`). `parent serve` and `agent run` stop cleanly on Ctrl+C and on SIGTERM, which a systemd or launchd stop sends (see `admin-panel.md`, "Webhooks", for what a clean stop of the hub does with waiting deliveries). `schtasks /End` ends the Windows task's process without any signal, so it gets no clean stop, and neither does SIGKILL or any other hard kill. On Windows a closed console window, a logoff and a shutdown reach the program as SIGTERM, but Windows ends the process a few seconds later, so the clean stop may be cut short.
- Each platform quotes the command line for its own parser, so paths with spaces survive:
  - systemd: a word that is empty or holds whitespace, a quote, a backslash, a semicolon or a control character goes in double quotes, with C escapes. `%` is doubled in every word (systemd resolves specifiers everywhere). `$` is doubled in the arguments, the `--home` path included (the home `/srv/$HOME 100%` becomes `--home "/srv/$$HOME 100%%"`), but not in the program path, which systemd runs as written (a binary at `/a$b/envmgr` gives `ExecStart=/a$b/envmgr parent serve ...`).
  - launchd: one `<string>` per argument; every value, the label and the log paths included, is XML-escaped, so a home holding `&` or `<` keeps the plist valid.
  - Windows: the binary in double quotes, then each argument quoted by the Microsoft C runtime rules that Go's `os.Args` follows.
- Known limits:
  - Task Scheduler and the Windows service manager expand `%NAME%` (an environment variable's name between percent signs) in the stored command line when they start it, and there is no escape for it: a binary path or home holding such a sequence runs with that variable's value in its place.
  - `schtasks` refuses a `/TR` command line longer than 261 characters (the quoted binary path, `parent serve` or `agent run`, and `--home <dir>` together), so a long binary path or home makes the task install fail.
  - launchd does not create the log file's folder. That matters for a service installed before its role ever ran on the machine (`<home>/parent` or `<home>/agent` does not exist yet): create the folder, or run `envmgr parent serve` or `envmgr join` once first.
  - With `ENVMGR_HOME` unset, `--mode service` runs on the default home of the service account, not the one of the user who installed it.
  - Nothing has run against a real systemd, launchd, `schtasks` or `sc`. The generated unit, plist and command lines are checked by tests (on Windows also read back with `CommandLineToArgvW`), and the install commands run against a fake manager; no test installs a real service.

## Inventory

The `inventory` capability grant (on by default for new invites; opt out with `parent invite --no-inventory`) lets the parent collect read-only machine metadata from a child. Inventory contains system info, profile names and variable names (never values or secret references), hosts block summary, dotfiles status and packages check results.

- When the child uploads (`POST /v1/agent/inventory`, `internal/remote/agent.go`): on every connect; right after a parent job that changed the machine (a successful put, set, unset, delete or hosts edit, not a dry run; a dotfiles pull that moved `HEAD`, or a real link or unlink that changed an entry, a stopped one included); and every 10 minutes when the inventory changed since its last upload. An unchanged inventory sends nothing. A change made locally on the child shows up with the 10-minute check.
- The hub computes the content hash itself (it never trusts the child's), stores every accepted upload in `<ENVMGR_HOME>/parent/inventory.json` and, when the content changed, emits the `machine.inventory_changed` webhook event (at most one per machine per 60 s, plus one at the end of the window, skipped when the machine left, is no longer enrolled or lost the `inventory` grant by then; `admin-panel.md`).
- Read it with `envmgr parent inventory <agent>` (human-readable table or `--json`): it prints the copy the running hub stored. Without a stored copy, or when the hub cannot read it, it asks the child directly and shows that live answer; the hub still stores only the child's own uploads, never a relayed answer. A live answer comes with one of two lines on stderr, in both modes (C10):
  - the hub has no copy (its 404), or could not be asked: `the hub has no stored inventory for "<agent>" yet (it stores only what the child uploads); this is the child's live answer`;
  - the hub answered with any other error status, such as its 500 when `inventory.json` cannot be read: `the hub's stored inventory for "<agent>" could not be read; this is the child's live answer`.

  With `--json`, stdout stays the inventory JSON alone, so a script tells a live answer from a stored copy by the stderr line; match the shared ending `this is the child's live answer`. A stored copy prints nothing on stderr with `--json`, and no such line in table mode. The agent name must pass the agent name rule (the one invites use): otherwise the command fails with `invalid agent name "<name>"` before it asks the hub (C10; a name like `evil?x=1` used to read another machine's stored copy). A live answer's `hash` is the child's own (the hub computes the hash only for uploads). When the child answers `unknown_operation` (it runs an older envmgr), the command prints `agent "<agent>" runs an older envmgr version; run 'envmgr update' on that machine to enable inventory` on stderr, nothing on stdout, and exits 0; an answer without an inventory fails with `<agent>: the child answered without an inventory`.
- Both hub and child enforce the grant. Revoking a child or removing its grant deletes the stored inventory.
- Dotfiles (phase E). The summary `{registered, linksOk, linksBroken}` is sent as before. A `detail` is added only while the person at the machine allows dotfiles control, the agent is not privileged, the registered folder passes `CheckRepoDir` and the hardened `git status` succeeds (git missing, an unusable no-hooks folder or the 5 s deadline leave the detail out): `notGit` (true when the folder is not a git work tree; the other git fields then say nothing), `branch`, `head` (12 hex, `""` before the first commit), `upstream` (a name such as `origin/main`, never a URL), `ahead` and `behind` (as of the last fetch; no fetch runs), `dirty` (changed tracked entries) and `notInPlace` (the manifest entries not linked or copied). The whole detail has 5 s (hardened `git status` and the count together). `notInPlace` is left out when the manifest has more than 500 entries, cannot be read or planned, or no count finished in time; a count that ran out of time goes on in the background and is kept with a key of the state it counted, so a slow manifest is counted one collection late instead of never. A parent older than phase E refuses the detail (400); the agent then sends the inventory again without it and leaves it out until it restarts.

## Remote dotfiles

Admin panel phase E, on branch `phase-e` (`e6a7e63`), not merged. Operations, the child's checks, hardened git and the plan id: `dotfiles.md`, "Remote control". The panel routes: `admin-panel.md`, "Dotfiles".

On the hub:
- `Relay` refuses a dotfiles job to a machine without the `dotfiles` mirror (`ErrAgentNoDotfiles`), and the poll checks it again before it hands a queued job over, so a job whose mirror was dropped while it waited is refused, never delivered and never reported as not delivered.
- **One dotfiles job per machine.** While it is in hand, every other relay to the machine, of any kind, is refused at once (`ErrDotfilesBusy`, `agent is busy with a dotfiles change, try again`); a full queue of 8 is the plain `agent is busy, try again` (`ErrAgentBusy`). The machine does not go offline while a job is in hand.
- **Two timers.** A dotfiles job waits at most 30 s in the queue. A job no poll took by then is withdrawn and fails with `the agent did not take the job in time; nothing was changed` (`ErrNotDelivered`). From delivery the run timeout of its operation counts: status and plan 30 s, unlink 60 s, link 75 s, pull 90 s. The child's own deadlines are 20 s, 20 s, 45 s, 60 s and 60 s plus 10 s for git's output, and the child waits up to 3 s for an `allow` under way first, so the hub always waits at least 7 s (status, plan), 12 s (link, unlink) or 17 s (pull) longer than the child can take. A change that was handed over and not answered is reported as possibly done. When the caller leaves after delivery, the machine stays busy until the job ends. A job no poll took is no sign of life: the offline check then runs from the end of the last real poll. The inventory's dotfiles detail is not a job: it has its own 5 s on the child ("Inventory").
- **The answer is checked** (`ValidateDotfilesResult`, outside the hub lock) before anything reads it: the right block for the operation, known states, ops, reasons and codes, the job's mode and plan id, the limits (500 entries, 1024 bytes per string, 512 KiB in all). A failing answer becomes `invalid_answer`. The rules are stricter than the design note: an OK answer needs its block and no code; a failure carries a block only with `plan_changed` (link only) or `stopped`; `+restored` ops only in a real unlink and `+would-restore` only in a dry run; a `plan_changed` plan id must differ from the job's; an entry name only when it has no target; a repository with `git: false` carries no other field. The child's error text is never passed on: the hub answers its own fixed text for each code (`DotfilesErrorText`).
- **The mirror.** A `not_granted` answer drops the mirror (`agent=<name> answered not_granted: the dotfiles mirror is dropped`), unless the job was handed over before the latest allow announcement (each allow stamps the mirror); then it is kept and logged as kept.
- One hub log line per dotfiles answer: `agent=<name> op=<op> ok=<bool> code=<code or -> [plan=<12 hex>] [mode=<mode>] [dryRun=<bool>] [entries=N changed=N failed=N] [from=<head> to=<head>]`: `plan=` only when the job or the answer has a plan id, `mode=` only for plan and link, `dryRun=` only for unlink, the counts only when the answer has a dotfiles block, `from=`/`to=` only for a pull that has them. `dotfiles.changed` fires only when the machine changed, `operation.failed` for a failure with the fixed text (`admin-panel.md`, "Webhooks").

On the child:
- `allow` and `deny` as in "Who can control whom". `allow` waits up to 2 s for the binding lock; another allow under way makes it fail before anything is sent. A declined question prints `Not allowed; nothing was sent or changed.` and exits 0. `deny` exits 0 when only the parent could not be told and says that the parent drops its copy at the first dotfiles job the machine refuses; a 401 from the parent is reported as a revocation.
- **The reconcile** only narrows. On every connect and every 10 minutes the agent pings and, for each local capability the parent's caps lack, removes the allowances recorded before that ping began (or dated more than 5 minutes ahead of the clock), under the binding lock, from the file read again, and only while it still holds the running credential. It never adds an allowance, never tells the parent and skips the round when the lock is busy. It logs `the parent no longer lists [dotfiles]; removed the local allowance (allow it again with `envmgr agent allow`)`.
- A dotfiles job that finds no allowance while `parent.allow.lock` is held (an `allow` between the parent's 204 and its write) waits up to 3 s for it; an allow still under way then is answered `locked`, so the hub keeps its mirror.
- **The answer post.** While `agent run` runs, a job's answer is posted with the HTTP client's own bound (60 s), like every call to the parent. When the agent stops during a job (Ctrl+C, SIGTERM, a service stop), the job ends part-way and its answer still gets 5 s to reach the parent, so a stopped link or unlink still reports `stopped` with what it did, instead of the hub waiting out its run timeout.
- **Privileged agents.** An agent that runs as root (Unix), elevated or as a service (Windows) answers every dotfiles job `privileged`: links would land in the wrong home with the wrong owner. Remote hosts editing needs that mode, so one agent cannot offer both. `agent run` prints whether the parent may use dotfiles control, or why not.

## Limits

- One parent per child. A parent has many children; the CLI has no fan-out command (run one command per agent), the admin panel and its API fan out by machine tag (`admin-panel.md`).
- Last-seen is recorded at most once a minute per child. "Online" means a poll is open, or one ended less than 10 s ago. The hub emits `machine.online` and `machine.offline` webhook events on each change; every machine is unknown when the hub starts, so its first poll after a restart emits `machine.online`.
- The hub limits inventory uploads per machine: 5 at once, one more every 12 s, and one more for every job that changed the child (a successful profile or hosts write that is not a dry run; a dotfiles pull that moved `HEAD`, or a real link or unlink that changed an entry, a stopped one included; a status, plan, dry run, no-op pull or refusal earns none), at most 20 saved up. Beyond that it answers 429 with `Retry-After` before it takes the state lock; the child logs `inventory upload deferred` and sends the inventory with its next 10-minute check.
- A parent whose identity is regenerated, or whose address changes, needs every child to re-join.
- A queued job belongs to the agent name, not to one enrollment: a machine enrolled under the same name after the job was queued (the old one revoked) can take it until the relay timeout ends (C10 #30, recorded as a known limit; closing it needs the relay to keep the credential it checked).
- `parent set` takes the value as an argument, so it lands in shell history. Prefer `parent push` of a local profile for secrets.
- The lock file is treated as stale after 30 s; a crashed CLI can block state changes until then.
- Remote dotfiles (phase E, known limits at `e6a7e63`):
  - **The allow race (E7 review #16) is narrowed, not closed.** A `not_granted` answer that reaches the hub after a fresh `allow` would drop the mirror, and the next reconcile would delete the new allowance. Two fixes cover the cases that were found: the hub's stamp keeps the mirror for a job handed over before the announcement, and a job that runs while the allow is under way waits up to 3 s for its write (an allow still under way then is answered `locked`, which keeps the mirror; the job itself fails and can be run again). What is left: a job whose check cannot open `parent.allow.lock` at all (another account owns it, for example after `sudo -E`) does not wait and answers `not_granted`. Only the agent log then says that the allowance was removed; run `allow` again. The reason it stays: the check assumes `allow` runs as the agent's own account, so a lock the agent cannot open means that no allow can be under way; that holds unless `allow` was run as another account, which is already a mistake (see `sudo -E` below).
  - **The caps 429 reads like a login lockout.** `envmgr agent allow` or `deny` past the budget prints `too many failed attempts, try again later` (the client's generic 429 text), not the hub's `too many capability changes`. A fix is on another branch.
  - **A Windows service under a normal user account is not seen as privileged.** Only root and an elevated token count, so such an agent takes dotfiles jobs for that account's home.
  - **`sudo -E` hands `parent.json` to root**: `allow`, `deny`, `join` or `leave` run that way rewrite it as owned by root (`dotfiles.md`).
  - The web listener answers `/v1/agent/*` with the panel page instead of 404 (see "API").

## Tests

The test command:

```sh
go test ./internal/remote/ ./internal/service/ ./commands/envmgr/parent/ ./commands/envmgr/join/ ./commands/envmgr/agent/
```

The tests use a real TLS hub on `127.0.0.1:0` with separate temporary homes for the parent and two children. They cover:

- full relay of every operation, and two children isolated from each other;
- read-only enforced at the hub and at the child;
- single-use, expired and cancelled invites;
- wrong fingerprint refused, both at join and in the loop;
- the one-parent binding and `--force`;
- revoke stopping the loop, including during an open long-poll;
- state that cannot be read answering 503 without stopping the child, and reads and the lock while the state is rewritten (`state_access_test.go`);
- fast offline errors;
- the admin API's token, loopback and not-public checks;
- no raw secrets in any parent file, plus file modes;
- traversal names, body limit, rate limit and lockout;
- masked output;
- the CLI end to end: `parent` invite/invites/cancel/agents/push/pull/show/set/unset/delete/revoke, and `join`, `agent status` and `agent leave`;
- the `remoteWritten` mark (`remote_written_test.go`, `parent/pull_remote_written_test.go`): set by put/set/unset and pull, kept by local edits, never cleared by a job or a child's answer (real decode path), refusing a later local reference, still readable by `parent show/pull`;
- the hosts grant (`hosts_remote_test.go`, `parent/hosts_test.go`): refused without it at hub and child, full flow with it, `ro` plus grant, network paths ignored, revoke;
- profile hosts (`profile_hosts_remote_test.go`, `parent/hosts_test.go`): hosts survive push/pull, `apply-profile` refused without the grant, for `ro` and for an unknown profile, network-supplied hosts data refused/unused, critical names, the child's audit line, `unapply`;
- phase D fix round: `put` keeps the child's hosts entries and source (`child_jobs_test.go`), inventory after parent writes, hub-computed hash, event throttle and uploads after revoke (`hub_inventory_test.go`), presence events (`hub_presence_test.go`), cleaned child text, one answer per job and timeout events (`hub_result_test.go`), revoke and grant-removal cleanup (`revoke_cleanup_test.go`), webhook events (`webhooks_emit_test.go`, `parent/serve_test.go`), escaped CLI output (`parent/display_test.go`), the `agent` and `parent` groups reachable and refusing unknown subcommands (`agent/agent_test.go`, `parent/token_test.go`, `commands/envmgr/root_test.go`);
- follow-ups (2026-12-09): a refused answer posted once more (`agent_revoke_test.go`), and the clean stop on SIGTERM of `parent serve` and `agent run` with the signal list per OS (`parent/serve_test.go`, `agent/agent_test.go`, `parent/stopsignals_*_test.go`, `agent/stopsignals_*_test.go`);
- review fix rounds (2026-12-09): the service install commands against a fake manager (the home passed as `--home` or left out, the log in the role's own folder) and `--home` for `parent serve` and `agent run` (`parent/service_home_test.go`, `agent/service_home_test.go`); the generated systemd unit, plist and Windows command lines, `$` in the program path included (`internal/service/service_home_test.go`, `service_home_windows_test.go`); the live inventory answer with its stderr line in both modes and the older-child hint (`parent/inventory_cli_test.go`, `parent/inventory_client_test.go`); the trailing inventory event dropped after a grant removal and still sent when the state cannot be read (`hub_inventory_grant_test.go`, `hub_inventory_state_test.go`);
- phase E (branch `phase-e`): the allowance, announce, deny and reconcile (`allow_test.go`, `e7_eb_allow_test.go`, `e7_eb_binding_test.go`, `commands/envmgr/agent/allow_test.go`, `e7_ea_leave_test.go`), the executor and its refusals (`dotfiles_exec_test.go`, `e7_eb_exec_test.go`), the hub's grant check, busy rule, timers, validation, fixed texts and mirror (`hub_dotfiles_test.go`, `e7_eb_validate_test.go`, `e7_ec_busy_test.go`, `e7_ec_caps_test.go`, `e7_ec_credit_test.go`, `dotfiles_contracts_test.go`), the inventory detail (`inventory_dotfiles_test.go`, `e7_eb_inventory_test.go`), the agent loop (`e7_eb_agent_test.go`), and the queued grant re-check on the dotfiles paths (`merge_de_queued_refusal_test.go`);
- C10 round (2026-12-09): `ENVMGR_` names and NUL values refused (`varwrite_test.go`), a queued job whose grant was removed refused at poll time, also through the relay's timer branch (`c10_ch_grant_queue_test.go`), the profile group toggle refused by the hub and the child (`c10_ch_hosts_group_test.go`, `hosts_secret_guard_test.go`), `ErrRelayNoAnswer` for a handed-over change that timed out (`c10_cl_relay_noanswer_test.go`, `hub_result_test.go`), the escaped admin inventory path (`c10_cl_admin_path_test.go`), tags without repeats and the templates file under the state lock (`c10_ct_tags_test.go`, `c10_ct_templates_test.go`), and in `commands/envmgr/parent` the two inventory stderr lines against a real hub and the agent name check (`c10_ch_inventory_note_test.go`, `c10_cl_inventory_name_test.go`, `inventory_client_test.go`).
