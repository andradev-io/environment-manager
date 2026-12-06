# Remote control: parent (hub) and children

Goal 2 in `goals.md`, as decided by the owner: one machine, the **parent**, controls the **profiles** of other machines, the **children**.

- **The child dials the parent** (hub model). Children open no port, so this works behind NAT. Only the parent listens.
- **A child joins with a single-use, expiring join code** that the parent prints.

Scope is deliberately narrow. The only operations are: list, get, put and delete a profile (variables and hosts entries), and set or unset one variable. With an explicit, off-by-default grant (`invite --allow-hosts`), a parent may also list and edit the envmgr block of the child's own hosts file and apply a child profile's hosts entries (`hosts.*` operations; see `hosts.md`). There is **no remote command execution, no shell and no arbitrary paths**.

Code:
- `internal/remote/`: identity, hub state, hub, admin API, child agent, operations.
- `commands/envmgr/parent/` (`envmgr parent ...`).
- `commands/envmgr/join/` (`envmgr join`).
- `commands/envmgr/agent/` (`envmgr agent ...`).

Standard library only. This model replaced the earlier `serve`/`remote add` shared-token design completely; there is no legacy path.

## Who can control whom

- A child is bound to **exactly one parent**: the one whose code it used. `join` refuses a second parent unless you pass `--force`, which replaces the binding and tells the old parent best-effort.
- A child takes instructions only from responses on its **own outbound, authenticated TLS connection** to the **pinned** parent certificate. Nothing else can reach it.
- On the parent, only the **local admin** can drive children:
  - every `envmgr parent ...` command reads the state files, or talks to the hub's loopback admin API with a per-start admin token;
  - nothing on the network can create invites, list agents or relay operations.
- Each invite grants a role, and the stricter rule always wins:
  - `rw`: read and write.
  - `ro` (`invite --read-only`): read only. The hub refuses mutations for `ro` children, and the child refuses them again on its side.
- Capabilities are extra grants on top of the role. The only one is `hosts` (`invite --allow-hosts`): it allows `hosts.*` operations (reads for `ro`, edits only for `rw`). Hub and child both enforce it. It is stored in `agents.json` and `parent.json` like the role, and changes only by revoking and re-inviting.

## Secret references

A parent gets **no** access to a profile with secret references (`secrets.md`; owner decision). The child enforces it:

- `get`, `put`, `set`, `unset`, `delete` and `hosts.apply-profile` (dry run included) on such a profile are refused with code `secret_profile`. `list` still shows the name.
- A profile that exists but cannot be read is refused too (fail closed). Check and change happen under the store lock.
- Hosts mutations (`hosts.apply-profile`, `hosts.unapply`, `hosts.group`, `hosts.add`, `hosts.remove`; dry runs too) are refused with `secret_profile` when they would replace, remove or change the managed group of a profile with references or of one that cannot be read; `apply-profile` and `unapply` also when the recorded applied profile is such a profile (`internal/remote/hosts_guard.go`). Allowed edits return a diff without the protected groups' entries. `hosts.list` still shows the file as it is (it is world-readable). Lock order: the store lock, then the hosts-file lock.
- Jobs have no `secrets` field; one added by hand is ignored.
- On the parent side `push` of a local profile with references is refused before sending, and a child's answer containing references is dropped (hub and CLI): a child is untrusted and must not plant references in the parent's store. **References are only ever created by a local command.**
- `parent pull` never replaces a local profile that has references, nor one that cannot be read, even with `--force` (checked before contacting the child and again under the store lock before writing); the error says to delete or rename it first. Pull drops a child's config-server `source` (a child must not choose which server this machine contacts) and says so on stderr.
- Not covered: with `--allow-hosts` a parent can still redirect a host name of a profile without references, which may later receive a secret.

### Profiles written from another machine

Every successful `put`, `set` and `unset` from a parent (also when it creates the profile) marks the child's profile `remoteWritten`; `parent pull` marks the copy it stores on the parent machine. `envmgr secrets ref` (and `profile.Store.SetSecret`) then refuses that profile until the user reviews its values and passes `--accept-parent-values`, which saves the reference and clears the mark: the parent is locked out from then on because the profile has references. Details and the reasoning: `secrets.md`, "Profiles written from another machine".

- A parent keeps managing a marked profile that has no references (unchanged).
- A job cannot clear or choose the mark: `put` builds the profile on the child from the allowed fields, unknown keys are dropped.
- The mark does not travel: the child strips it from its `get` answer (an older hub decodes results strictly and would refuse an unknown field); a new hub and `CheckChildProfile` accept it, and the parent ignores the value it gets.
- Profiles written before this version carry no mark, and an older envmgr drops it when it saves.
- An agent older than this feature does not enforce these refusals, although it cannot load such a file; its `put` and `delete` can destroy one. Restart agents after updating.

## Lifecycle

1. **Parent** runs `envmgr parent serve` (foreground).
   - First run creates a self-signed ECDSA P-256 certificate in `<ENVMGR_HOME>/parent/`.
   - Every start prints the SHA-256 fingerprint.
   - It binds `127.0.0.1:7777` by default. Any other `--addr` prints a warning.
2. **Parent** runs `envmgr parent invite [--name laptop] [--expires 15m] [--read-only] [--allow-hosts] [--addr-public host:port]`.
   - It creates a 32-byte random secret and stores only its SHA-256, with expiry, name, role and capabilities.
   - It prints `envmgr join <code>`.
   - The code is `base64url(JSON{addr, fp, secret, name?, exp})`.
   - `addr` defaults to the running hub's listen address. Pass `--addr-public` when children must use another address, such as a LAN IP, a DNS name or a port forward.
3. **Child** runs `envmgr join <code> [--name n]`.
   - It pins `fp` and refuses any other certificate.
   - It POSTs `/v1/enroll {secret, name}`.
   - The hub consumes the invite atomically under a lock, so it is single use. Expired, used, cancelled or unknown codes all get a bare 401.
   - The hub returns a long-lived per-child credential (32 random bytes; the hub stores only its hash).
   - The child saves `<ENVMGR_HOME>/agent/parent.json` (0600) and starts the loop. Use `--no-run` to only enroll.
   - If the parent fixed `--name`, the child cannot change it. Otherwise the child's `--name` is used, or a generated `agent-xxxxxx`.
4. **Loop** (`envmgr agent run`, or the tail of `join`):
   - It pings, then long-polls `GET /v1/agent/poll` (held about 25 s).
   - It runs only allow-listed operations, validating every name, and POSTs `/v1/agent/result/{id}`.
   - Network errors reconnect with capped exponential backoff (1 s up to 60 s).
   - A 401 means revoked: the loop stops and tells the user. So the hub sends 401 only when it has read its state and the credential is not in it. When it cannot read the state it denies with 503, which the child retries and which does not count towards the lockout.
   - Ctrl+C stops cleanly.
5. **Parent operations** go through the hub, which relays them to the child and waits about 15 s for its answer:

   ```text
   parent profiles|show|push|pull|set|unset|delete <agent> ...
   parent hosts <agent> list|add|remove|group ...    # needs the hosts grant
   parent hosts <agent> apply-profile <p> | unapply [--dry-run]   # grant + rw
   ```

   - Profiles carry their hosts entries (`profiles.md`): `push`/`pull`/`get`/`put` include them (the `Profile` JSON and `JobArgs.hosts`), `parent show` prints both sections (variables masked). Editing a child's profile hosts entries is a profile edit and needs no grant. Version note: a child older than this field ignores `hosts` in a `put` and stores none; an older parent's `push` sends none.
   - Applying a profile's hosts on a child is `parent hosts <agent> apply-profile <p>`: the child applies its **own** profile `<p>` (push yours first), only the name travels. There is no `parent apply` for the environment: a parent cannot change the child's shells.

   - An offline child fails at once ("agent is offline").
6. **Revoke** with `envmgr parent revoke <agent>`.
   - It removes the child from `agents.json`.
   - A running hub notices within 2 s, even during an open long-poll, and the child's next request gets 401.
   - The child side can also run `envmgr agent leave`, which deletes the local binding and tells the parent.
7. **Re-invite / rotate**: revoke, then issue a new invite. The child joins again with `--force` if it still has the old binding.

`envmgr parent invites` lists pending invites (name, role, caps, created, expires; never secrets). `envmgr parent cancel <invite-name>` withdraws one. `envmgr parent agents` shows name, role, caps, enrolled-at, last-seen and online; when the hub is down everything shows offline. `envmgr agent status` shows the parent, role, caps, fingerprint and whether the parent still accepts this child.

Exact commands for two machines are in `.claude/instructions/connect-a-child.md`.

## Files

| Machine | File | Content | Notes |
| --- | --- | --- | --- |
| parent | `parent/server.crt`, `server.key` | hub TLS identity | key 0600. Deleting both changes the fingerprint and every child must re-join. |
| parent | `parent/invites.json` | pending invites: name, role, caps, secret **hash**, expiry | 0600 |
| parent | `parent/agents.json` | children: name, role, caps, credential **hash**, enrolled-at | 0600 |
| parent | `parent/agents-seen.json` | last-seen per child | 0600, written only by the hub |
| parent | `parent/admin.json` | loopback admin address, **admin token**, fingerprint, public address, pid | 0600. New token on every start, removed on clean shutdown. |
| parent | `parent/state.lock` | cross-process lock for state changes | transient |
| child | `agent/parent.json` | parent address, pinned fingerprint, **this child's credential**, name, role, caps | 0600 |

All writes are atomic (temp file plus rename). Windows briefly refuses to open a file that is being replaced, or to recreate a lock file that is being deleted, so reads retry for up to about half a second and the lock waits as if it were held. Both the hub and the CLI re-read the state on every use, so `invite`, `cancel` and `revoke` take effect on a running hub without a restart. Raw invite secrets and child credentials are never stored on the parent; a test reads every parent file to check this. The admin token in `admin.json` and the child's own credential in `parent.json` are the only stored bearer secrets, by necessity. On Windows the 0600 mode is not enforced, so protection relies on the user-profile ACLs.

## API

Public listener (TLS 1.3, `--addr`):

| Method | Path | Auth | Purpose |
| --- | --- | --- | --- |
| POST | `/v1/enroll` | invite secret in body | `{secret, name?}` returns `{name, role, caps?, credential, parent}`. 401 bare / 409 name in use / 429 lockout. |
| GET | `/v1/agent/poll` | Bearer credential | 200 `{id, op, args}`, or 204 after the hold time. 401 once revoked. Every Bearer route: 503 if the hub cannot check the credential. |
| POST | `/v1/agent/result/{id}` | Bearer credential | `{ok, error?, code?, notFound?, profiles?, profile?, hosts?}`. 404 if the job is not this child's. `profile` may carry `remoteWritten` (accepted, ignored; new children never send it). |
| GET | `/v1/agent/ping` | Bearer credential | `{name, role, caps?, parent}` |
| POST | `/v1/agent/leave` | Bearer credential | removes this child |

Operations (`op`): `list`, `get`, `put`, `delete`, `set`, `unset`. `args` holds `profile`, `var`, `value`, `vars` and `hosts` (the hosts entries of a `put`). With the `hosts` grant: `hosts.list`, `hosts.add`, `hosts.remove`, `hosts.group`, `hosts.apply-profile`, `hosts.unapply`, with `ip`, `hostnames`, `group`, `enable` and `dryRun` (no path; `hosts.apply-profile` takes only `profile` and `dryRun`; see `hosts.md`).

Admin listener (TLS on `127.0.0.1:<random>`; the peer must be loopback; Bearer admin token from `admin.json`):
- `GET /admin/v1/agents`
- `POST /admin/v1/relay {agent, job}`. Errors: 404 unknown agent, 409 offline, 403 read-only or hosts not granted, 504 child timeout.

The admin API is not served on the public listener.

## Threat model and controls

| Threat | Control |
| --- | --- |
| Eavesdropping | TLS 1.3 on both listeners; no plain HTTP. |
| Rogue or MITM parent | The child pins the SHA-256 of the parent's leaf certificate from the join code (`InsecureSkipVerify` plus a constant-time `VerifyPeerCertificate`). It never uses system CAs, ignores proxies and does not follow redirects. A mismatch stops the loop for good. |
| Stolen or guessed join code | 256-bit secret, single use (consumed under a lock), expires (default 15 min), cancellable. Expired, used and unknown codes are indistinguishable (401, no detail). Treat a code like a password until it is used. |
| Enrollment or credential brute force | Per-IP lockout after 5 consecutive failures: 1 s, doubling up to 5 min (429), also against valid secrets during the lockout. The table is bounded. |
| Stolen child credential | Revoke on the parent; it takes effect within 2 s on a running hub. Credentials are per child, so one leak does not affect the others. |
| One child acting on another | Jobs are bound to the agent name. A child can only fetch its own queue and answer its own job ids (404 otherwise). |
| Network clients driving children | No network endpoint creates invites or relays operations. The admin API listens on loopback only, checks the peer address and needs a per-start random token. |
| Path traversal / injection | `profile.ValidName` / `ValidVar` checked at the CLI, at the hub before relaying, and again on the child before executing. Unknown operations are rejected. |
| Remote code execution | The child maps each allowed operation 1:1 to `profile.Store` (or, with the hosts grant, to `internal/hosts` on its own hosts file). There is no exec, shell or file path in the protocol. |
| DNS hijack through hosts edits | Separate `hosts` grant, off by default, visible on both sides, revocable; managed block only; critical names refused; child-side audit log and backups. Details in `hosts.md`. |
| Resource exhaustion | 1 MiB request body limit, 64 KiB headers, server timeouts (ReadHeader 10 s, Read 30 s, Write 45 s, Idle 90 s), client response limit 8 MiB, per-child job queue of 8. |
| Secret leakage | Logs carry agent name, operation and profile name, never values, secrets or tokens. Failed auth logs only IP and path. `parent show` masks values (`********`, length hidden) unless `--reveal`. Listings never print secrets. |

## Background service

`envmgr parent service install|uninstall|status` and `envmgr agent service install|uninstall|status` install the hub or agent as a background service. Windows supports both scheduled tasks (`--mode task`, default) and services (`--mode service`, requires elevation). Linux uses systemd user units (note: `loginctl enable-linger $USER` for persistence after logout). macOS uses launchd agents. All implementations are tested with fakes only; no test installs a real service. The service runs the same binary with the same arguments as the foreground command, under the current user's identity (or the service account on Windows `--mode service`).

## Inventory

The `inventory` capability grant (on by default for new invites; opt out with `parent invite --no-inventory`) lets the parent collect read-only machine metadata from a child. The child sends full inventory on connect and after local mutations (dirty flag), and a hash-only heartbeat every 10 minutes when nothing changed. Inventory contains system info, profile names and variable names (never values or secret references), hosts block summary, dotfiles status and packages check results. Stored in `<ENVMGR_HOME>/parent/inventory.json`. Read it with `envmgr parent inventory <agent>` (human-readable table or `--json`). Older children that do not support inventory return `CodeUnknownOperation`; the CLI suggests updating envmgr on that machine. Both hub and child enforce the grant.

## Limits

- One parent per child. A parent has many children, but there is no fan-out command; run one command per agent.
- Last-seen is recorded at most once a minute per child. "Online" means a poll is open, or one ended less than 10 s ago.
- A parent whose identity is regenerated, or whose address changes, needs every child to re-join.
- `parent set` takes the value as an argument, so it lands in shell history. Prefer `parent push` of a local profile for secrets.
- The lock file is treated as stale after 30 s; a crashed CLI can block state changes until then.

## Tests

The test command:

```sh
go test ./internal/remote/ ./commands/envmgr/parent/ ./commands/envmgr/join/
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
- profile hosts (`profile_hosts_remote_test.go`, `parent/hosts_test.go`): hosts survive push/pull, `apply-profile` refused without the grant, for `ro` and for an unknown profile, network-supplied hosts data refused/unused, critical names, the child's audit line, `unapply`.
