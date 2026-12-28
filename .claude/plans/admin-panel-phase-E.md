# Admin Panel Phase E: Remote Dotfiles

Status (2026-12-09): complete on branch `phase-e` and checked against its code at `bec72c4` (which holds `phase-d` merged in). E1-E6 done; E7 (`code-review` and `security-review`) ran, gave 26 findings plus checker notes, its fix packages ea, eb, ec and ed are merged, and the leftovers round is merged (`07daa48` Go, `6224e54` panel, `bec72c4` docs round 1); the E7 gate's re-report, E8 (owner go) and the merge are open. Where the code differs from this note, the code wins: the differences are listed in "As landed at e6a7e63" and "Leftovers round as landed at bec72c4" in section 12, and the new choices are decisions 35 to 54 in section 13. The docs (`.claude/docs/dotfiles.md`, `remote.md`, `admin-panel.md`, `.claude/instructions/remote-dotfiles.md`) describe the code. Original status: final design note (E1), revised after two critic reviews (plan security, code feasibility). It merges three proposals (security-first, smallest change, operator experience) and folds in the critics' corrections. Where the plan left a choice, the most conservative option that still satisfies the plan was taken; every such choice is in section 13. Binding sources: `.claude/plans/admin-panel.md` (section 3 Dotfiles, the TOTP list, phases table), `.claude/plans/admin-panel-agent-prompt.md` (sections 4, 6, 7, 8, 10 to 13), the phase D note and its fix-round decisions. Integration points were checked against branch `phase-d` (commit b765a6e) and the D fix-round worktrees (`.claude/worktrees/fix-remote`, `fix-webcore`, `fix-webhandlers`, `fix-cli`). D code is still being rewritten: this note names functions and files (the fix round's names, which may still move), never line numbers.

Precondition: phase E starts after the phase D fix round is merged. E builds on these D contracts:
- `internal/web/handler.go`: one table `apiRouteRules` (`"METHOD pattern"` to `{scope, idem}`), looked up through the mux's own match (`apiMux.Handler(r)`, `routeRuleFor`); routes registered through a `routeRegistrar` (the route recorder), and a coverage test that fails when a registered route has no rule, a write has no policy, or a rule has no route. Idempotency runs after authentication, stores 2xx only, answers 409 while a request with the same key runs, and keys on method + path + body hash. Policies: `none` (login, logout, reveal), `marker` (a one-time secret in the 2xx body), `cache` (every other write).
- Web helpers: `hdlSessionOnly`, `hdlValidMachine` (400 "invalid machine name"), `checkTOTP` / `hdlTOTPGate` (`ClaimTOTPStep`, 401 `{"error":"invalid TOTP code"}`, 429 while locked, 403 "not available to API tokens" without a session), `hdlRelayErr` / `hdlChildRefusal` / `relayOnce` (`api_writes.go`), `hdlAuditResult` / `hdlBoundEntry` / `relayAuditMessage` (`audit.go`; results `ok` and `error`, text capped at 256 bytes, who = `requestActor(r)`), and the 1 MiB `MaxBytesReader` cap.
- `internal/remote`: `Job.changesChild`, `emitResultLocked`, `timedOut` (`hub_events.go`); `pollBegins`, `pollEnds`, `armOfflineLocked`, `offlineDue`, `forgetMachine` (`hub_presence.go`); `pendingJob.delivered`, `markDelivered`, `takeLocked` (`hub.go`); `markDirtyAfter` (`agent.go`); `cleanChildResult` / `cleanText`. Webhook payloads only ever carry `event, ts, machine, profile, variable, op, error, user, ip`. Revoking a machine removes its tags and stored inventory; machine objects always carry `caps`.
- `panel/src/api/http.ts` (`ApiError`, `TOTP_FAILURE_MESSAGE`).

## 1. Scope and Non-Goals

**Delivers (E1-E8, ids per admin-panel-progress.md):**
- E1 this design note.
- E2 the `dotfiles` grant: a child-local allowance given only by `envmgr agent allow dotfiles` on the child (with `envmgr agent deny dotfiles` to take it back), mirrored on the hub, removable from the panel. Every read-modify-write of the binding file runs under a new binding lock.
- E3 five child operations on the child's registered repository only: `dotfiles.status`, `dotfiles.plan` (the plan behind "link --plan"), `dotfiles.pull`, `dotfiles.link` (needs the plan id) and `dotfiles.unlink`. Each mirrors one local command (section 3): `envmgr dotfiles status` (which gains the repository state), `envmgr dotfiles link --dry-run` (which prints the plan id), `envmgr dotfiles pull` without its link step, the new `envmgr dotfiles link --expect-plan <id>`, and `envmgr dotfiles unlink [--dry-run]`. There is no clone or register, and no path or URL comes from the network.
- E4 API endpoints under `/api/v1/machines/{machine}/dotfiles/` and a Dotfiles tab in the panel's machine detail. A real link needs a session and a TOTP re-check (never a token); every other dotfiles route takes the `dotfiles:write` scope.
- E5 tests: plan id mismatch refused, no grant refused, no path from the network, plus the groups in section 11.
- E6 docs: `.claude/docs/dotfiles.md`, `.claude/docs/admin-panel.md`, `.claude/docs/remote.md`, `.claude/docs/goals.md`, `README.md`, the status line of `.claude/plans/admin-panel.md`, `.claude/instructions/connect-a-child.md`, `.claude/instructions/cut-a-release.md`, the new instruction `.claude/instructions/remote-dotfiles.md`, the indexes and the "Current state" of `.claude/CLAUDE.md`.
- E7 `code-review` and `security-review` passed, findings fixed.
- E8 owner go.

**Does NOT deliver:**
- clone, register, adopt, or any path, URL, branch or manifest coming from the parent
- a parent-chosen subset of entries (no `Only`)
- unlink with `Force` or `NoRestore` (a remote unlink never removes a copy)
- TOTP on pull or unlink (decisions 12 and 13)
- fan-out of dotfiles operations over tags
- an `envmgr parent dotfiles` CLI
- dotfiles operations through the loopback admin relay
- packages (phase F)
- a way to add any grant from the hub, the panel or a token (never)

## 2. Grant model

Plan rule: the panel can only remove grants. Adding one needs `envmgr agent allow dotfiles|packages` on the child (or a new invite). The hub and the child both check.

- **New constants in `internal/remote/ops.go`:** `CapDotfiles = "dotfiles"` and `LocalCaps = []string{CapDotfiles}` (phase F adds `packages`).
  - `ValidCaps` is unchanged and still accepts only `hosts` and `inventory`.
  - So `HubState.CreateInvite`, `Join` (which refuses an `EnrollResponse` with invalid caps) and `LoadBinding` (which refuses `!ValidCaps(bd.Caps)`) can never carry `dotfiles` from the hub. A hub cannot hand out the grant.
  - No invite flag.
- **Child record:**
  - `Binding` in `internal/remote/agent.go` gains `Allowed []LocalAllowance` (`json:"allowed,omitempty"`, `LocalAllowance{Cap string; Since time.Time}`), stored in `agent/parent.json` (0600, written by `SaveBinding`).
  - The allowance belongs to the binding: `agent leave` (`RemoveBinding`) and `join --force` (new binding) drop it.
  - `LoadBinding` keeps its lenient `json.Unmarshal`; entries whose cap is not in `LocalCaps` are ignored, not treated as a malformed file.
  - An older envmgr ignores the field.
- **Binding lock (new).** `agent/parent.json` gains a writer inside the long-running agent (reconcile), next to `join` (including `--force`), `leave`, `allow` and `deny` in other processes. Every read-modify-write of the file runs under `<agent dir>/parent.lock`:
  - an OS file lock (flock on Unix, LockFileEx on Windows), released when the process ends, the file never removed: the mechanism of `dotfiles.Store.Lock`, moved into a new leaf package `internal/filelock` (`TryLock(path) (unlock func(), err error)`, `ErrBusy`), which `Store.Lock` then calls with unchanged messages;
  - never held across a network call (enroll, leave, ping, `/v1/agent/caps`);
  - every holder keeps it only for one read and one write of a small file. A busy lock is retried for up to 2 s; after that `allow` and `deny` fail with "another envmgr is changing this machine's parent binding; try again" and change nothing, and reconcile skips that round;
  - under the lock the file is read again; nothing is ever written from an in-memory binding (`Agent.b` is loaded once at start and is never saved back);
  - `Join` takes it only around its final `SaveBinding` (after the enroll and the old parent's leave), and `RemoveBinding` takes it itself. Both stay inside `internal/remote`, so their callers do not change. Their network part has already happened, so they wait up to 10 s; if the lock is still busy, `leave` says "the parent was told; run `envmgr agent leave` again to remove the local binding" and `join` says "the new parent already enrolled this machine; revoke it there and join again". Neither writes anything then.
- **`envmgr agent allow <cap>`** (new leaf command in `commands/envmgr/agent/`):
  1. Needs a terminal on stdin and stderr (`prompt.IsTerminal`). Otherwise it fails with "run this yourself on this machine", and nothing is sent or written.
  2. Loads the binding (`ErrNotBound`).
  3. Prints a disclosure to stderr:
     - what the parent can then do: see the repository state, branch and entry names; pull (which in link mode changes what every linked file contains); show a plan; link with backups; unlink
     - what it can never do: clone, choose paths or URLs, run commands
     - how to undo it: `envmgr agent deny dotfiles`, or removal in the panel
     - Every field the hub supplied (the parent label `Binding.Parent`, which comes from `EnrollResponse.Parent` and which `Join` never validates, and the address) is printed through `prompt.Printable`, so an escape sequence in a label cannot rewrite or hide the disclosure. The same rule applies to `deny`, `agent status`, `agent leave` and the connect line of `agent run`.
  4. Discards typed-ahead input, then asks `Prompter.Confirm` (default No). There is no `--yes`.
  5. Announces the grant to the hub first over the pinned TLS of the binding: `POST /v1/agent/caps {"cap":"dotfiles","allowed":true}`.
  6. Only on 204: takes the binding lock, reads the file again, and writes the allowance only when the file still exists and holds the same credential the announce used. `Since` is the time after the 204. Otherwise it fails with "the parent binding changed meanwhile; run allow again" (the hub's mirror then has no local partner: the child answers the first job `not_granted` and the hub drops the mirror, below).
  7. Other hub answers:
     - 404 (older hub): "the parent runs an older envmgr; update it first", nothing written
     - 401: `ErrRevoked`, nothing written
     - network error: nothing written, exit 1
  8. Nothing goes to stdout.
- **`envmgr agent deny <cap>`:**
  - Under the binding lock, re-reads the file and removes the local allowance first (narrowing is always safe, so no terminal and no confirm are needed), then releases the lock.
  - Then announces `allowed:false` best-effort. A hub that misses it is corrected below. A 401 is reported as `ErrRevoked` after the local removal.
  - `envmgr agent status` lists the allowances with their `since`.
- **Hub mirror:**
  - New `HubState.SetLocalCap(a AgentRecord, cap string, allowed bool) error` in `internal/remote/hubstate.go`, under `withLock`. It checks `sameEnrollment(agents, a)` (same name and credential hash as the authenticated request, the rule `saveUploadedInventory` uses) and returns `ErrUnauthorized` (answered 401) when the machine was revoked or re-enrolled under the same name meanwhile.
  - It accepts only `LocalCaps`. Adding a cap already held and removing a cap that is absent both succeed (204).
  - The route `POST /v1/agent/caps` is registered in `Hub.PublicHandler` (the child listener only; the web listener never serves `/v1/agent/*`) behind `Hub.withAgent`, so it inherits 401 for a revoked child, 503 through `authUnavailable` and the lockout. Body: strict `decodeBody`. Answers: 204, 400 for a cap outside `LocalCaps`, 401 on an enrollment mismatch. It emits no webhook.
  - No web, admin-loopback or token route adds a cap.
- **Both sides check:**
  - The hub fast-rejects a dotfiles job when `AgentRecord.Caps` lacks `dotfiles`, in `Hub.Relay` next to the `ErrAgentNoHosts` check: new `ErrAgentNoDotfiles`, answered 403 `not_granted`.
  - The child re-reads `agent/parent.json` for every dotfiles job (a read; no lock is needed because the file is replaced atomically) and requires:
    - the same `Credential` as the running agent (a re-join to another parent refuses)
    - a `dotfiles` entry in `Allowed`
  - Otherwise it answers `CodeNotGranted`. A hostile hub that edits its own `agents.json` therefore gains nothing.
- **Narrowing reconcile (child):**
  - Runs on connect and every 10 minutes inside `Agent.Run`, using `Agent.Ping` (`AgentInfo.Caps`).
  - The child records the ping's start time T. If the hub's caps lack `dotfiles`, it takes the binding lock, reads the file again and, only when the file exists and its credential equals the running agent's, drops the entries whose `Since` is before T and saves. Because `allow` sets `Since` after the hub's 204 and writes under the same lock, a racing `allow` is never undone, and a `join --force` or `leave` is never overwritten.
  - Reconcile never adds an allowance and never sends `allowed:false`.
- **Hub drops a stale mirror:** when the validated answer to a dotfiles job carries `not_granted`, `Hub.result` calls `SetLocalCap(a, CapDotfiles, false)` after `h.mu` is released (the state lock may wait up to 10 s and is never taken under `h.mu`). An error is logged.
- **Panel removal:** `removableCaps` in `internal/web/api_grants.go` gains `CapDotfiles`, and its refusal text changes from "(only hosts and inventory)" to "(only hosts, inventory and dotfiles)". `removeGrant` already needs a TOTP re-check and calls `RemoveAgentCap`. The hub refuses at once; the child narrows at its next reconcile. Adding the grant back needs the person at the child.

## 3. Operations

New `JobArgs` fields (in `ops.go`):
- `PlanID string` (`json:"planId,omitempty"`)
- `Copy bool` (`json:"copy,omitempty"`)

`DryRun` is reused. No other field is added. `JobArgs` therefore has no path, URL, repository, branch or entry field, and that is the structural half of "no path from the network".

`Job.IsDotfiles()` matches the `dotfiles.` prefix. `Job.Validate` rejects every argument an op does not list below, with the existing "takes no ..." style. `PlanID` must pass `dotfiles.ValidPlanID` (64 lower-case hex, section 4).

**Role, events and the dirty flag use separate predicates** (all written in C0):
- `Job.Mutates()` includes `dotfiles.plan`, `pull`, `link` and `unlink`. It is used for the role check only (hub `ErrAgentReadOnly`, child `CodeReadOnly`); `plan` follows the hosts dry-run precedent.
- `Job.changesChild()` (`hub_events.go`, "this job may change the child") is false for `dotfiles.status`, `dotfiles.plan` and every dry run (hosts or `dotfiles.unlink`), and true for pull, link, a real unlink and the existing writes. `timedOut` uses it for its "no answer" event.
- `resultChangedChild(job, res)` (`dotfiles_proto.go`): for a dotfiles job, `job.changesChild() && res.Dotfiles.Changed()`, for an OK answer and for a `stopped` one; for any other job, the existing `res.OK && job.changesChild()`. `emitResultLocked` and the child's `markDirtyAfter` use it.
- `DotfilesResult.Changed()`: a pull whose `Pulled.From != Pulled.To`, or a link or unlink with at least one entry whose op is in the change set (`linked`, `copied`, `completed`, `unlinked`, `unlinked+restored`, `gone`).

| Op | Args | Local command it mirrors | Call on the child | Kind | Role |
|---|---|---|---|---|---|
| `dotfiles.status` | none | `envmgr dotfiles status` | `Service.Plan("")` plus `Service.RepoState(ctx, "", opt)` | read-only | ro or rw |
| `dotfiles.plan` | `copy` | `envmgr dotfiles link --dry-run [--copy]` | `Service.Link(ctx, LinkOptions{DryRun: true, Copy, WantPlanID: true})` | writes nothing (counts as mutating for the role) | rw |
| `dotfiles.pull` | none | `envmgr dotfiles pull` without its link step | `Service.Pull(ctx, "", log, GitOptions{NoPrompt: true, Hardened: true, Env: RemoteGitEnv(os.Environ())})`, inside `Store.Lock`, after the `RepoState` guards | mutating: changes the repository, and in link mode the content of every linked file with it | rw |
| `dotfiles.link` | `planId`, `copy` | `envmgr dotfiles link --expect-plan <id> [--copy]` | `Service.Link(ctx, LinkOptions{ExpectPlan: planId, Copy})` | mutating | rw |
| `dotfiles.unlink` | `dryRun` | `envmgr dotfiles unlink [--dry-run]` | `Service.Unlink(ctx, UnlinkOptions{DryRun})`; `Force` and `NoRestore` are always false | mutating (a dry run writes nothing) | rw |

`Dir` is always `""` in every call, so the registered repository from the dotfiles record is used (`Service.RepoDir`; `ErrNoRepository` gives `no_repository`).

**What a pull changes.** A remote pull creates and removes no links (unlike the local `envmgr dotfiles pull`, which links afterwards); the panel then offers "Show plan", because linking needs the plan id and TOTP. But in link mode every destination is a symlink into the repository, so `git pull --ff-only` changes what `~/.bashrc`, `~/.ssh/config` and every other linked file contain the moment git writes them. No plan is shown and no plan id is checked for that. Copies change only at the next link. This is why a pull is refused with local changes, runs hardened, holds `Store.Lock`, is audited and emits `dotfiles.changed`, and why decision 13 goes to the owner. A test pins the behaviour (group 8).

**Pull guards,** from `RepoState`, before `git pull` runs. Each refusal runs nothing more:
- `not_git`: the folder is not a work tree
- `no_upstream`: the current branch has no upstream
- `repo_dirty`: there are tracked changes
- `git_missing`
- `remote_refused`: `ErrRemoteHelperRemote` from the existing `pull`
- `hooks_dir_not_empty`: envmgr's empty hooks folder (section 6) is not empty

**`RepoState`** (new read-only helper in `internal/dotfiles/repostate.go`; used by the remote status, the pull guards, the inventory detail and the local `envmgr dotfiles status`):
- Exactly one git call with a fixed argument list: `git <hardening -c arguments> -C <repo> status --porcelain=v2 --branch --untracked-files=no`, with `GIT_OPTIONAL_LOCKS=0` in its environment, so a status run in the background takes no `index.lock` and does not rewrite the index (the user's own git commands never meet a lock it holds).
- It parses `# branch.oid` (`Head`: the first 12 hex; empty for `(initial)`), `# branch.head` (`Branch`), `# branch.upstream` (`Upstream`; dropped when it contains `://`, `@`, `:` or `\`, so it is never a URL), `# branch.ab +A -B` (`Ahead`, `Behind`), and counts the changed tracked entries (`Dirty`).
- No ref or other text read from the repository is ever passed to git as an argument.
- `Ahead` and `Behind` compare with the remote-tracking branch as of the last fetch; no fetch runs. The API, the inventory, the panel and the docs label them so ("behind since the last fetch").
- It needs git 2.11 or newer (porcelain v2). An older git gives `git_failed` for pull and no repository block for status.

**Result** (`Result.Dotfiles *DotfilesResult`; types in the new `internal/remote/dotfiles_proto.go`):

```go
type DotfilesResult struct {
    Registered bool            `json:"registered"`
    Repo       *DotfilesRepo   `json:"repo,omitempty"`     // status, plan, pull
    Mode       string          `json:"mode,omitempty"`     // "link" | "copy" (plan, link)
    PlanID     string          `json:"planId,omitempty"`   // plan, link, plan_changed
    Entries    []DotfilesEntry `json:"entries,omitempty"`  // within the limits below
    Recorded   int             `json:"recorded,omitempty"` // unlink
    Pulled     *DotfilesPulled `json:"pulled,omitempty"`   // pull
}
type DotfilesRepo struct {
    Git bool; Branch, Head, Upstream string // Head = 12 hex; Upstream = "origin/main", never a URL
    Ahead, Behind, Dirty int                // Ahead and Behind as of the last fetch
}
type DotfilesEntry struct {
    Src          string `json:"src,omitempty"`          // manifest text, repo-relative; unlink: the recorded source relative to the registered repository, "" outside it
    Dest         string `json:"dest,omitempty"`         // manifest text as written (may be absolute or name a variable); "" for unlink
    Target       string `json:"target,omitempty"`       // resolved destination as "~/..." ("~\..." on Windows) when inside home; "" otherwise
    Name         string `json:"name,omitempty"`         // base name of the resolved destination, only when Target is ""
    State        string `json:"state,omitempty"`        // dotfiles.State enum (status, plan)
    Op           string `json:"op,omitempty"`           // Action.Op enum (plan, link, unlink)
    Backup       string `json:"backup,omitempty"`       // base name only (plan: would be moved aside; link: was moved aside; unlink: the backup)
    Reason       string `json:"reason,omitempty"`       // closed set, for refused, failed or kept entries
    NewerBackups int    `json:"newerBackups,omitempty"` // unlink: later backups left in place (a count, never their names)
}
type DotfilesPulled struct{ From, To string } // 12 hex each
```

**Rules for what results carry:**
- No child free text. The `Detail` and `Note` texts and the error messages of `internal/dotfiles` stay on the child (its log). An entry is explained only by `State`, `Op` and `Reason`, which the panel turns into its own text.
- No absolute path. `Target` is `~`-relative or empty, `Name` and `Backup` are base names, `Src` is repository-relative. The one exception is `Dest`, the manifest's own text: the user wrote it in the repository, it may be absolute (`/etc/x`, `C:\...`) or name a variable, and it is shown as written, as the local `status` shows it. It is validated as text (printable, capped), not as a path.
- No remote URL, file contents or git output. git's output goes only to the agent log through the existing redacting writer.
- `Reason` set: `symlink_not_permitted`, `changed_since_checked`, `parent_changed`, `refused`, `needs_approval` (since 2026-12-24, decision 55), `not_in_repository`, `not_made_by_envmgr`, `changed_since_linked`, `copy_kept`, `nothing_to_undo`, `other`. They come from a new additive `Action.Reason` that `internal/dotfiles` sets at each existing return site in `link.go` (exported constants; no message or behaviour change). An empty `Reason` on a failed or kept entry is sent as `other`.
- The `State`, `Op`, change-op, `Reason` and code sets are one list in `dotfiles_proto.go`. A test runs real `Link`/`Unlink` on temp trees and checks that every `Action.Op` and `Action.Reason` produced is in it. Today's op strings from `internal/dotfiles/link.go`: `linked`, `copied`, `completed`, the `would-*` forms, `ok`, `skipped`, `failed`, `unlinked`, `kept`, `gone`, and the `+restored` / `+would-restore` suffixes.

**Limits (all or nothing):** at most 500 entries, every string at most 1024 bytes, and the encoded `DotfilesResult` at most 512 KiB (half of the hub's 1 MiB `MaxBodyBytes` for `POST /v1/agent/result/{id}`).
- The child checks them before it acts and refuses with `plan_too_large`: status and plan check their plan; link first makes a dry-run plan without an id and checks it; unlink checks the record.
- The remote plan op issues a plan id only for a plan within the limits, a remote link checks the limits again before it acts, and a link acts only on a plan with the same id, hence the same entries, so a link answer always fits. Nothing is ever truncated. (The local `link --dry-run` prints an id without these limits; a remote link with it is still refused with `plan_too_large`.)

**New result codes** (beside `CodeNotGranted` and `CodeUnknownOperation`; `CodePermissionDenied` keeps its hosts meaning):
- `read_only` (new `CodeReadOnly`: the child's role refusal, for every op)
- `no_repository`, `repo_refused`, `manifest_invalid`, `plan_changed`, `plan_too_large`, `locked` (`ErrLocked`), `privileged`
- `repo_dirty`, `not_git`, `no_upstream`, `git_missing`, `git_failed`, `git_timeout`, `remote_refused`, `hooks_dir_not_empty`
- `stopped`

**Deadlines.** The child's `ExecuteJobContext` sets them. The hub's run timeout for a dotfiles job counts from delivery (`markDelivered`, section 5), not from enqueue, and is each time at least 10 s longer, so the child answers before the hub gives up. Before delivery a dotfiles job may wait in the queue for at most 30 s (`dotfilesQueueWait`): that covers a long-poll restart and an inventory upload, which now runs `RepoState` (5-s bound) and the packages probe.

| Op | Child deadline | Hub run timeout (from delivery) |
|---|---|---|
| `status`, `plan` | 20 s | 30 s |
| `unlink` | 45 s | 60 s |
| `link` | 60 s | 75 s |
| `pull` | 60 s, plus `gitWaitDelay` (10 s) | 90 s |

A deadline that stops `Link`/`Unlink` part-way leaves the record saved (existing "stopped after N of M entries" behaviour) and answers `stopped` with the partial entries.

## 4. Plan id

Stateless and deterministic, following the packages precedent (`packages install --expect-plan`; `computeID`/`idVersion`/`checkIDText`/`ErrPlanChanged` in `internal/packages/install`). It needs no storage, survives agent and hub restarts, and has no expiry, because any change to its inputs changes it.

**Where:**
- In the new `internal/dotfiles/planid.go`. It re-implements the tagged, length-prefixed encoder and the 64-hex check (`ValidPlanID`); it never imports `internal/packages`. `internal/remote` imports `internal/dotfiles`, and `TestRemoteDoesNotDependOnPackages` walks the dependencies of `internal/remote`, `commands/envmgr/agent` and `commands/envmgr/join` transitively.
- `LinkOptions` gains `ExpectPlan string` and `WantPlanID bool`; `LinkResult` gains `PlanID string`, computed only when `WantPlanID` is true or `ExpectPlan` is set. A plain local `link`, `clone --link`, `pull` and the setup wizard therefore run no `git rev-parse` and no extra fingerprint.
- New `ErrPlanChanged = errors.New("the plan changed")` in `internal/dotfiles`.
- Local commands (`commands/envmgr/dotfiles`): `envmgr dotfiles link --dry-run` sets `WantPlanID` and prints `plan id: <64 hex>` after the actions; the new `envmgr dotfiles link --expect-plan <id>` applies only that plan, and on a mismatch prints the new plan and its id and fails with "the plan changed; review the new plan", having written nothing. `--expect-plan` is refused with `--dry-run`. Output goes where these commands already print it; activation commands are not involved.
- It is computed only on the child. The hub and the panel treat it as opaque 64-hex text.

**Contents:** sha256 over a tagged, length-prefixed encoding, the packages `idEncoder` pattern, so fields cannot shift into each other.
1. `v = "envmgr-dotfiles-plan-v1"`, `goos`, `mode` (`link`|`copy`), the repository path and home path as the child resolved them (never sent anywhere, only hashed).
2. `head`: `git rev-parse --verify -q HEAD` (fixed arguments, the hardened call of section 6), `""` when not a git work tree or git is missing.
3. `manifest`: sha256 of the raw bytes of `.dotfiles.config.json`.
4. Per planned entry, in plan order:
   - `Link.Src`, `Link.Dest`, `Src`, `Dest`, `Real`, `State`, `Detail`
   - the dry-run `Action.Op`
   - `backsUp` (whether something in the way is moved aside)
   - for an entry with something in the way, its `Lstat` signature (kind, size, mtime in ns, link target)
   - in copy mode, the existing `fingerprint(src)`
   - the canonical JSON of the entry's `AppliedLink` record (`Src`, `Dest`, `Mode`, `Backup`, `Others`, `Real`, `Sum`, `Intent`), or the marker `absent`. The record matters: for an interrupted entry the apply acts on the record's `Intent` (`settle`), and `mergeRecord` keeps the earlier backup as the restore target.
5. The repository's dirty flag is not hashed. In link mode a symlink does not depend on the file's contents, and copy mode is covered by the source fingerprint.

**Plan:** `dotfiles.plan` runs `Link` with `DryRun` and `WantPlanID`. No lock is taken (existing dry-run rule) and nothing is written. It returns `PlanID`, the entries and the counts.

**Apply:** `Link` with `ExpectPlan != ""`:
1. Takes `Store.Lock` (never waits; `ErrLocked` gives `locked`).
2. Runs `Plan`.
3. Runs the dry-run `Apply` pass on a copy of `Applied` and computes the id.
4. Compares it with `ExpectPlan`.
   - Mismatch: returns `LinkResult{Plan, Actions: dry-run actions, PlanID: newID}` with `ErrPlanChanged`. Nothing is written and the record is not saved.
   - Match: the real `Apply` runs under the same lock hold, then `SaveApplied`.
5. `ExpectPlan` with `DryRun` is refused as a programming error.

**What "plan changed" looks like:**
- The child answers code `plan_changed` with the new plan (`planId`, entries; refused with `plan_too_large` instead if the new plan breaks the limits).
- The hub answers 409 `{"error":"the plan changed; review the new plan","code":"plan_changed","plan":{...}}` in the plan response shape.
- The panel replaces the dialog's plan, marks the entries that differ, clears the TOTP field and asks for a new code. The code it sent was already claimed by `ClaimTOTPStep`, so the next one comes from the next 30-s step.
- A 409 is not stored by the idempotency cache (2xx only).

**TOCTOU analysis:**
1. *Panel plan to link request* (seconds to hours): anything that changes an input changes the id, and the link is refused. Inputs are the manifest, HEAD after a pull, an entry's state, the entry's record, something new in the way, a touched file in the way, or a copy-mode source.
2. *Compare to write:* both happen inside one `Store.Lock` hold, so `envmgr dotfiles link|unlink|register` and another remote job are excluded. Not excluded: the user or another program editing files directly. For that, the existing `place` re-examines each entry immediately before writing and fails it (reason `changed_since_checked`) instead of overwriting. Anything moved aside is backed up first (`backupName`).
3. *Pull racing link:* a remote pull runs inside `Store.Lock`, so a remote pull and a remote link are serial.
   - Residual: a local `envmgr dotfiles pull` runs git outside the lock (unchanged local behaviour).
   - In link mode, links point at paths: whatever git writes, local or remote, is live in the linked files at once (section 3, "What a pull changes"); a link itself never copies content.
   - In copy mode, `create` copies the content present at copy time and records its sum, so a copy made during a local pull may hold a half-pulled file. Documented as a known limit.
4. *Replay:* a plan id is not single-use. It matches again whenever the state is identical again: a plan with nothing to change, or a link followed by a local unlink that restores the same files (A-B-A). That is harmless: every link needs a fresh TOTP code, which `ClaimTOTPStep` accepts once per time step, and the plan id only refuses a stale plan. A link replayed after it ran usually finds the entries `ok` and their records new, so the id differs and it is refused. A retry with the same `Idempotency-Key` gets the stored 2xx without a second relay.
5. *Second job:* the hub admits one dotfiles job per machine at a time (section 5), and the child runs jobs serially in `Agent.once`.

## 5. API

All routes are registered by `registerDotfilesRest(api routeRegistrar, h *apiHandlers)` in the new `internal/web/api_dotfiles.go`. `newWebStack` calls it with the route recorder (never with the bare mux), so the coverage test sees every route.

**Every route:**
- **Path:** `{machine}` is checked first with `hdlValidMachine` (400 "invalid machine name").
- **Body:** strict `decodeJSON` (`DisallowUnknownFields`) under the 1 MiB cap. A body carrying `path`, `dir`, `repo`, `url`, `source`, `branch` or any other key is answered 400 before any relay.
- **Errors:** JSON `{"error": "<hub fixed text>", "code": "<code>"}` from a new `writeJSONErrorCode` in the same file. Relay errors go through `hdlRelayErr`; `api_dotfiles.go` adds only the dotfiles-only `ErrNotDelivered` and the child codes.

**Route table:**

| Method, path | Body | Token scope | TOTP | Idempotency policy | Audit | Webhook |
|---|---|---|---|---|---|---|
| `POST /api/v1/machines/{machine}/dotfiles/status` | `{}` | `dotfiles:write` | no | cache | no | no |
| `POST /api/v1/machines/{machine}/dotfiles/plan` | `{"mode":"link"\|"copy"}` | `dotfiles:write` | no | cache | no | no |
| `POST /api/v1/machines/{machine}/dotfiles/pull` | `{}` | `dotfiles:write` | no | cache | `dotfiles.pull` | `dotfiles.changed` when HEAD moved |
| `POST /api/v1/machines/{machine}/dotfiles/link` | `{"planId","mode","totpCode"}` | `scopeNever` (session only) | yes | cache | `dotfiles.link` (a failed TOTP re-check included) | `dotfiles.changed` when an entry changed |
| `POST /api/v1/machines/{machine}/dotfiles/unlink` | `{"dryRun":bool}` | `dotfiles:write` | no | cache | `dotfiles.unlink` (real only) | `dotfiles.changed` when an entry changed (real only) |

**Why status and plan are POST:** they make the child run work (git read-only queries, a plan walk). A `read` token must not be able to trigger that. `read` keeps covering every GET, and the inventory summary stays readable at `GET /api/v1/machines/{name}/inventory`. Their policy is `cache` like every other non-GET route (the D rule gives `none` only to login, logout and reveal); a replayed status or plan answers the stored body, which is harmless because a link re-computes the id under the lock and answers `plan_changed` when it is stale.

**Routing and scopes:**
- C0 adds the five `apiRouteRules` entries, each with its scope and its policy. The coverage test fails without them.
- `dotfiles:write` stops being "reserved". This changes only the comments in `internal/admin/tokens.go` (`ValidScopes` already lists it) and the docs.
- A token on link gets 403 "not available to API tokens" (`scopeNever` in `withAuth`, and `hdlSessionOnly` in the handler). Tokens never reach a TOTP-gated route. Every other dotfiles route accepts a `dotfiles:write` token, so a token can check status, plan, pull (which in link mode changes what linked files contain, decision 13) and unlink, but never link.

**Order inside link:**
1. `hdlSessionOnly`.
2. `hdlValidMachine`.
3. Decode.
4. `planId` format (400 "invalid plan id").
5. `mode`: `link`, `copy`, or absent meaning `link` (400 otherwise).
6. `checkTOTP`. On failure its answer goes out unchanged (400 when missing, 401 `{"error":"invalid TOTP code"}`, 429 while locked) and the handler writes one audit entry: op `dotfiles.link`, result `error`, error "TOTP re-check failed", `Target` `plan=<id> mode=<mode>`.
7. Relay.
8. Audit.

Pull: machine name, decode, relay, audit. Unlink: machine name, decode, relay, audit unless `dryRun`. Status and plan: machine name, decode, relay.

**Responses (200):**
- **status:** `{"machine","registered","repo":{git,branch,head,upstream,ahead,behind,dirty},"entries":[{src,dest,target,name,state}],"counts":{"total","inPlace","notInPlace"}}`
- **plan:** `{"machine","mode","planId","repo",...,"entries":[{src,dest,target,name,state,op,backup,reason}],"counts":{"change","ok","skipped","refused"}}`. When `change == 0` the panel shows "everything is in place" and offers no link.
- **pull:** `{"machine","repo":{...after},"pulled":{"from","to"},"changed":bool}`
- **link:** `{"machine","mode","planId","entries":[{src,dest,target,name,op,backup,reason}],"counts":{"changed","ok","skipped","failed"}}`. Entries fail independently. Failed entries still answer 200 with `counts.failed > 0`; the audit result is then `error` with "N entries failed".
- **unlink:** `{"machine","dryRun","recorded","entries":[{src,target,name,op,backup,reason,newerBackups}],"counts":{"unlinked","restored","kept","gone","failed"}}`

The hub computes every count from the validated entries.

**Status codes:**

| Status | When |
|---|---|
| 400 | bad body, unknown key, invalid machine name, invalid plan id or mode, missing TOTP |
| 401 | no session or an expired one; or `invalid TOTP code` (session kept) |
| 403 | CSRF; token scope; token on link; `not_granted`; `read_only` |
| 404 | unknown machine, including a revoked one |
| 409 | `offline`, `busy`, `locked`, `plan_changed` (with `plan`), `no_repository`, `repo_refused`, `manifest_invalid`, `plan_too_large`, `repo_dirty`, `not_git`, `no_upstream`, `git_missing`, `remote_refused`, `hooks_dir_not_empty`, `privileged`, `unknown_operation` ("update envmgr on this machine") |
| 413 | body over 1 MiB (D rule) |
| 429 | TOTP limiter |
| 502 | `git_failed`, `git_timeout`, or an answer that fails validation (`invalid_answer`) |
| 504 | `not_delivered` ("the machine did not take the job in time; nothing was changed"); `timeout` ("the machine did not answer in time; the change may still have happened, check status"); or `stopped` with the partial result |

**Hub changes** (`internal/remote`):
- **`hub.go`, `Hub.Relay`:**
  - Grant check: `ErrAgentNoDotfiles` when the record lacks the mirror cap.
  - New sentinel `ErrAgentBusy`. It also replaces the inline `errors.New("agent is busy, try again")` of the existing queue-full case.
  - **One dotfiles job per machine:** `agentConn` gains `dotfilesJob string` (the job id), set under `h.mu` when `Relay` admits a dotfiles job. While it is set, every other relay to that machine (dotfiles or not) gets `ErrAgentBusy` at once, rather than queueing behind a 90-s job, timing out at the hub and running on the child later. `Relay`'s deferred cleanup calls `endDotfilesJob` (`hub_presence.go`).
  - **Two-phase timer for dotfiles jobs:** a queue timer (`dotfilesQueueWait`, 30 s) runs from enqueue. `markDelivered` closes a new `pendingJob.deliveredCh` under `h.mu`; on it `Relay` stops the queue timer and starts the run timer `relayTimeoutFor(job)` (section 3 table). If the queue timer fires first, `Relay` takes `h.mu`: a job already delivered gets the run timer; otherwise `Relay` claims it and returns new `ErrNotDelivered`. The poll's `markDelivered` then finds the job claimed and never hands it to the child, so nothing ran. Other ops keep the single `RelayTimeout` from enqueue.
  - `onlineLocked` counts a machine whose `dotfilesJob` is set as online.
  - `/v1/agent/caps` (section 2).
  - `Hub.result`: validation needs the job's op, so after `cleanChildResult` a short `h.mu` hold reads the op of the pending job (`h.jobs[id]`, own agent only); for a dotfiles job `ValidateDotfilesResult` and `DotfilesErrorText` then run outside `h.mu`; then `takeLocked`, `emitResultLocked` and `deliver` run as today (an answer for a job claimed meanwhile still gets 404 "unknown job"). The mirror drop runs after `h.mu` is released. `logResult` gains a dotfiles line (op, code, counts, the plan id's first 12 hex; no child text).
  - **Admin relay:** `AdminHandler`'s `/admin/v1/relay` refuses `dotfiles.*` (400 "dotfiles operations are only available from the panel"), so link cannot skip the TOTP re-check, and answers `ErrAgentBusy` with 409.
- **`hub_events.go`:**
  - `changesChild` as in section 3 (C0). `timedOut` emits its "no answer before the timeout" `operation.failed` only when `pj.delivered && pj.job.changesChild()`, so a timed-out status, plan or dry run reports nothing.
  - `emitResultLocked` gains a dotfiles branch before the existing switch: `operation.failed` `{machine, op, error: hub fixed text}` when `!res.OK`; `dotfiles.changed` `{machine, op}` when `resultChangedChild(job, res)` (also for a `stopped` run that changed entries); then it returns. The `hosts.changed` branch becomes `case job.IsHosts()` instead of `default`, so no dotfiles op can ever fall into it.
- **`hub_presence.go`:** `offlineDue` returns without emitting while `c.dotfilesJob` is set. `endDotfilesJob` (under `h.mu`) clears it and then does what `pollEnds` does when the last poll ends: `lastPoll = now` and, with no open poll and the connection still tracked, `armOfflineLocked`. A child that died mid-job is therefore reported `machine.offline` `OfflineAfter` after the job ended (answered or timed out). A machine forgotten meanwhile (`forgetMachine`) arms nothing.
- **`hubstate.go`:** `SetLocalCap` (section 2).
- **Result validation** (`dotfiles_validate.go`):
  - `ValidateDotfilesResult(op, res)`: known enums (state, op, reason, code); the limits of section 3; every string unchanged by `dotfiles.Printable`; `planId` 64-hex where required; `Head`, `From` and `To` 12-hex; `Upstream` without `:`, `@` or `\`; `Target` empty or starting exactly with `~/` or `~\`, with no `..` element; `Name` and `Backup` without `/`, `\` or `:` and not `.` or `..`; `Src` not absolute (no leading `/` or `\`, no drive letter, no `\\host` form) and with no `..` element; `Dest` printable and capped only (the documented exception).
  - A failing answer becomes code `invalid_answer` (502).
  - `DotfilesErrorText`: the child's `Error` text is replaced by the hub's fixed text for the code. Child text never reaches the API, the audit log, a webhook or the hub log.
- **Webhook vocabulary:** the "reserved" comment for `dotfiles.changed` in `internal/webhooks/storage.go` is updated. Payload keys stay inside the D allow-list (`dotfiles.changed`: `event, ts, machine, op`).

**Web-layer mapping changes** (outside `api_dotfiles.go`; E-4):
- `hdlRelayErr` (`api_writes.go`): `ErrAgentBusy` gives 409 code `busy` ("the machine is busy with a dotfiles change; try again"); `ErrAgentNoDotfiles` gives 403 `not_granted`. `relayAuditMessage` (`audit.go`) gains "busy" and "dotfiles control was not granted". So profile writes, hosts writes, reveal and fan-out answer 409 `busy`, not 500 "internal error", while a dotfiles job runs.
- Fan-out (`api_fanout.go`, no change needed): a busy machine is listed as failed with code `busy` through `relayOnce`, not as skipped (skipped stays for offline machines).
- `hdlChildRefusal`: `CodeReadOnly` gives 403 `read_only`.
- Reveal must reach these through `hdlRelayErr`. It does in the fix round; if the merged D code still has its own default branch, E-4 routes it through `hdlRelayErr`.

**Audit** (`internal/web/audit.go` helpers; no new field and no new result value):
- One entry per real pull, link and unlink, and one per failed TOTP re-check on link. Fields:
  - `who`: `requestActor(r)`
  - `machine`
  - `op`: `dotfiles.pull|link|unlink`
  - `result`: `ok|error` (a refusal by the hub or the child, failed entries, a timeout are all `error`)
  - `error`: the hub's fixed text
  - `target`: a summary the hub builds from validated numbers and ids only (at most 256 bytes through `hdlBoundEntry`), e.g. `plan=<64 hex> mode=link changed=2 backups=1 failed=0`, `from=3f2a9c1d0e4b to=9b1c0d2e3f4a`, `unlinked=3 restored=1 kept=1 failed=0`.
- No entry names, paths or text from the child.
- A malformed request (body, machine name, plan id, mode) is refused before anything is audited, like the D handlers. A refusal from the hub or the child (`not_granted`, `busy`, `plan_changed`, `locked`, ...) writes one entry with result `error`.
- The panel's audit table shows result and error as today. `target` is in the file and in the JSONL export; the table does not show it (unchanged in E).

## 6. Child-side enforcement

All in the new `internal/remote/dotfiles_exec.go`, reached from `ExecuteJobContext(ctx, t, j)`. That is new in `ops.go`; `ExecuteJob` stays as a wrapper with `context.Background()`, and `Agent.once` calls the context form with the run context.

**Checks, in order:**
1. `j.Validate()`: known op, argument allow-list, `planId` format. The hub ran the same check; the child does not trust it.
2. Local allowance: `Target.Allowance` re-reads `agent/parent.json` and requires the running credential plus a `dotfiles` entry. Else `not_granted`.
3. Role: `Mutates()` needs `RoleReadWrite`. The refusal carries the new `CodeReadOnly`; `ExecuteJob`'s existing read-only refusal gains that code for every op, its text unchanged. `CodePermissionDenied` keeps its meaning (the hosts file cannot be written).
4. Privilege: `Target.Privileged` comes from `platform.DetectSystem(...).Privilege` at agent start.
   - It is true for `Root` on Unix or `Elevated` on Windows, which includes the `--mode service` install (`sc create` runs as LocalSystem).
   - Then every dotfiles op answers `privileged`. Links made by root or SYSTEM would land in the wrong home folder with the wrong owner.
   - Trade-off: editing hosts remotely needs exactly such an agent (`hostsFail` tells the user to run `envmgr agent run` elevated or with sudo). One machine therefore cannot use the hosts grant and dotfiles control at the same time. Stated in decision 17, `dotfiles.md`, `remote.md` and the panel's privileged banner.
5. Registered repository only: `Dir` is `""` in every call; no field could carry another value. Before status, plan, pull and link the executor calls `Service.CheckRepoDir(repo)` on the registered folder, because registrations saved before that check existed were never checked (`dotfiles.md`). A refusal answers `repo_refused` and nothing runs. Unlink skips it: it reads only envmgr's record, and its guard still protects the repository.
6. Limits (section 3): `plan_too_large` before anything is done.
7. Deadline per op (section 3).
8. Lock: `Link`/`Unlink` take `Store.Lock` themselves (not in dry run). The executor takes it around `Pull`.
9. Never called remotely: `Force`, `NoRestore`, `Only`, `Clone`, `Register`, `Adopt`.
10. git hardening, for the remote path and `RepoState` (the local `pull` and `clone` keep today's behaviour):
    - New `GitOptions.Hardened` puts command-line overrides on every git invocation of that call: `rev-parse`, `status`, the existing `remoteURLs` and `sshConfigured` config queries, and `pull`:
      `git -c core.hooksPath=<ENVMGR_HOME>/dotfiles/no-hooks -c core.fsmonitor=false -c submodule.recurse=false -c fetch.recurseSubmodules=false -c core.askPass= ...`
      Command-line `-c` has the highest precedence and works on every git version, unlike `GIT_CONFIG_COUNT`/`GIT_CONFIG_KEY_n`, which git reads only from 2.31 and silently ignores before (Debian 11 ships 2.30, Ubuntu 20.04 ships 2.25). The `no-hooks` folder is made by envmgr, 0700, and checked to be empty before each use (`hooks_dir_not_empty` otherwise). This also stops a `core.hooksPath` that points into the pulled work tree (husky style).
    - New `RemoteGitEnv(env)` removes the inherited `GIT_CONFIG_PARAMETERS`, `GIT_CONFIG_COUNT`, every `GIT_CONFIG_KEY_n`/`GIT_CONFIG_VALUE_n`, `GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE`, `GIT_OBJECT_DIRECTORY` and `GIT_ALTERNATE_OBJECT_DIRECTORIES`, and sets:
      - `GIT_ALLOW_PROTOCOL=https:ssh:file`. This closes the documented `insteadOf` to `ext::` bypass for remote pulls.
      - `GIT_OPTIONAL_LOCKS=0`
      - `GIT_ASKPASS=`, `SSH_ASKPASS=`, `SSH_ASKPASS_REQUIRE=never`, `GCM_INTERACTIVE=never`
    - stdin is the null device. `NoPrompt` as today.
    - git runs only with fixed argument lists: `rev-parse --verify -q HEAD`, `status --porcelain=v2 --branch --untracked-files=no`, the two existing `config` queries, `pull --ff-only`.
11. Output shaping (section 3 rules): home prefix replaced by `~`, `Target` empty outside home with the base name in `Name`, backup base names, repository-relative `Src`, `Reason` codes; no `Detail`, `Note` or error text.
12. Inventory: `markDirtyAfter` uses `resultChangedChild`, so plan, status and dry runs never mark inventory dirty, and a pull, link or unlink does only when it changed something.
13. Child audit line (plan section 8.5, "as it does for hosts"): one line per dotfiles job in the agent log, in the existing `parent op=...` form: `parent op=<op> plan=<first 12 hex> mode=<mode> changed=<n> failed=<n> code=<code>`. No paths, no entry names and no hub-supplied text.
14. stdout is untouched; the agent logs to its log only. Secret references are not involved: the results carry no profile data.

`Target` (in `ops.go`) gains:
- `Allowance func() (bool, error)`
- `Privileged bool`
- `Dotfiles *dotfiles.Service`: a test override; nil means `dotfiles.Service{Store: dotfiles.Store{Dir: t.Store.Dir}}` (what `commands/envmgr/dotfiles` builds from `profile.DefaultDir()`), whose `Env` is nil and so reads `os.Getenv`. Tests always inject a fixed `Env` or set the variables (section 11).

`Agent` (in `agent.go`) gains `BindingDir string` (the folder of `parent.json`, set by `agent run`; empty means every dotfiles job answers `not_granted`) and `Privileged bool`.

## 7. Inventory

- **Bug fix:** `Agent.HomeDir` is never assigned today, so periodic uploads run `CollectInventory` with an empty home and miss the dotfiles summary. `NewAgent` sets it from `store.Dir`.
- **Detail:** `InventoryDotfiles` (`internal/remote/inventory.go`) gains `Detail *InventoryDotfilesDetail` (`json:"detail,omitempty"`): `{Branch, Head (12 hex), Upstream (name), Ahead, Behind, Dirty int, NotInPlace int}`. `Ahead` and `Behind` are as of the last fetch.
  - It is filled only when the local dotfiles allowance is in effect, the agent is not privileged (section 6, check 4) and `CheckRepoDir` passes for the registered folder, through the same hardened `RepoState` with a 5-s bound. A non-empty `no-hooks` folder or any git error leaves it out.
  - No remote URL and no paths.
  - `computeInventoryHash` already covers the dotfiles block, so a change in detail triggers an upload.
- **Older hub:** it decodes strictly and answers 400 to `detail`.
  - Upload: the child re-sends once without `Detail` and sets an omit-detail flag until the agent restarts.
  - While the flag is set, `OpInventory` job results (what `envmgr parent inventory <agent>` relays) also leave `Detail` out.
  - A 400 on posting an `OpInventory` result sets the flag and re-posts once without `Detail`, so a relayed inventory never makes the agent reconnect in a loop.
  - It happens only after a hub downgrade, because `allow` needs a hub that knows `/v1/agent/caps`. Documented as a limit.
- **Revoke** removes stored inventory (D rule), so nothing remains.

## 8. Panel UI

**New files** (React 19 + MUI, no new npm package):
- `panel/src/api/phaseE.ts`: types, calls, `MIN_DOTFILES_VERSION` and `compareVersions`
- `panel/src/hooks/usePhaseE.ts`
- `panel/src/contentPhaseE.ts`: all strings (codes, reasons, banners)
- `panel/src/components/dotfiles/DotfilesTab.tsx`, `PlanTable.tsx`, `LinkPlanDialog.tsx`, `PullDialog.tsx`, `UnlinkDialog.tsx`

**Changed files:**
- `panel/src/pages/MachineDetail.tsx`: tab 3 mounts `<DotfilesTab machine online role caps inventory onChanged={refresh} />` in place of the inline block, and `GrantsTab`'s removable list gains `dotfiles`.
- `panel/src/api/types.ts`: `InventoryDotfiles.detail`.
- `panel/src/api/http.ts`: additive only. `ApiError` gains optional `code` and `body`, read from the JSON error body, so a 409 `plan_changed` keeps its new plan.
- No change to `App.tsx`, the shell, the navigation or `Audit.tsx`.

**Version rule** (`phaseE.ts`): `MIN_DOTFILES_VERSION` is the first release that contains phase E. C0 sets it to `1.0.0-beta.6`, the next tag after the latest `v1.0.0-beta.5`; the release step corrects it if E ships under another tag (`cut-a-release.md` gains that step). `compareVersions` uses SemVer 2.0 precedence on `v?MAJOR.MINOR.PATCH[-PRERELEASE]`: a prerelease is lower than its release, prerelease identifiers are compared dot by dot, numeric ones as numbers and below alphanumeric ones. `dev` and `""` (`buildinfo.IsDev`) count as supported; any other text that does not parse is unknown.

**Tab content, top to bottom:**
1. **Summary** from inventory: registered, links ok and broken, and the detail when present (branch, "behind/ahead since the last fetch", local changes).
2. **State banner,** one of:
   - offline: actions disabled
   - not granted: "Dotfiles control is off for this machine. To turn it on, run `envmgr agent allow dotfiles` on it", with a copy button; no actions. When the inventory's `envmgrVersion` is below `MIN_DOTFILES_VERSION`, "Update envmgr on this machine" replaces it (that command does not exist there).
   - older envmgr: "update envmgr on this machine", from `unknown_operation` or the version rule
   - no repository: "register or clone one there with `envmgr dotfiles`"
   - repository refused: "the registered folder breaks a safety rule; register another there with `envmgr dotfiles register`"
   - read-only machine: only Check status
   - privileged agent: "The agent there runs as root, elevated or as a service, so dotfiles control is off. Remote hosts editing needs exactly that, so one machine cannot use both."
   - busy: "try again"
3. **Actions:**
   - "Check status" (POST status, entry table)
   - "Pull": confirm dialog without TOTP. Before the pull it says "Files linked from this repository on that machine show the pulled content as soon as the pull ends; copies change only at the next link". After it, it shows `from` to `to` or "already up to date", then offers "Show plan". Disabled with a hint when `dirty > 0`.
   - "Show plan / Link": `LinkPlanDialog` with a mode select. The copy-mode hint is shown for every Windows machine (the inventory has no symlink-capability flag) and when a result has `symlink_not_permitted`.
     1. The plan table shows state, what will happen and a "moves aside" mark.
     2. A 6-digit TOTP field (same pattern as `RemoveGrantDialog`).
     3. Link, then the result table.
     4. On 409 `plan_changed`: the new plan replaces the old one, changed rows are highlighted and the TOTP field is cleared.
   - "Unlink": `UnlinkDialog` runs the dry run on open and shows what would be removed and restored, then a confirm button (no TOTP), then the real unlink. Copies come back kept with reason `copy_kept`; the dialog says "remove copies on that machine with `envmgr dotfiles unlink --force`".
4. **Errors:**
   - `errorText` (D) handles `invalid TOTP code` (401, no logout) and 429.
   - Other codes and every `reason` map to `contentPhaseE` texts.
   - No text field besides TOTP exists in these dialogs, so no path, URL or entry name can be typed.

## 9. Errors and compatibility

| Code | HTTP | Panel text (contentPhaseE) |
|---|---|---|
| `not_granted` | 403 | Dotfiles control is off for this machine (`envmgr agent allow dotfiles` on it), or "Update envmgr on this machine" by the version rule |
| `read_only` | 403 | This machine is read-only for this parent |
| `privileged` | 409 | The agent there runs as root, elevated or as a service; dotfiles control is off (hosts editing needs that mode) |
| `no_repository` | 409 | No dotfiles repository is registered there |
| `repo_refused` | 409 | The registered folder breaks a safety rule; register another there |
| `manifest_invalid` | 409 | The repository's `.dotfiles.config.json` is missing or invalid |
| `plan_changed` | 409 | The plan changed; review the new plan |
| `plan_too_large` | 409 | The manifest is too large for remote control; use `envmgr dotfiles` on that machine |
| `locked` / `busy` | 409 | Another dotfiles change or operation is running there; try again |
| `repo_dirty` / `not_git` / `no_upstream` | 409 | Pull refused: local changes / not a git repository / no upstream branch |
| `git_missing` | 409 | git is not installed there |
| `remote_refused` | 409 | A remote of the repository uses a git remote helper; pull it by hand there |
| `hooks_dir_not_empty` | 409 | envmgr's empty git hooks folder on that machine is not empty; see the agent log |
| `unknown_operation` | 409 | Update envmgr on this machine |
| `git_failed` / `git_timeout` | 502 | git pull failed / did not finish; see the agent log on that machine |
| `invalid_answer` | 502 | The machine sent an invalid answer |
| `not_delivered` | 504 | The machine did not take the job in time; nothing was changed |
| `timeout` / `stopped` | 504 | Time limit hit; part may be done; check status |

**Compatibility:**

| Hub | Child | Behaviour |
|---|---|---|
| new | older | No mirror cap (the older child cannot run `allow`), so the hub answers 403 `not_granted`; the panel shows "Update envmgr on this machine" when the inventory version is below `MIN_DOTFILES_VERSION`, otherwise the allow hint. If a child is downgraded after allowing, it answers "unknown operation" to the leniently decoded job, `cleanChildResult` maps that to `CodeUnknownOperation`, and the API gives 409 "update envmgr on this machine". |
| older | new | `allow` gets 404 and changes nothing. No dotfiles job can be relayed (the older `Job.Validate` rejects the op). Inventory carries no detail without the allowance. |
| downgraded after allow | new | Older hub's strict decode: the fallback of section 7, for uploads and `OpInventory` results. |

**Other compatibility points:**
- **Binding file:** older envmgr ignores `allowed`; newer envmgr reads older files with none. An older envmgr does not take `parent.lock`, so an old `join` or `leave` run next to a new agent is not covered by the lock (the new agent's reconcile still re-reads the file and checks the credential before it writes).
- **Tokens:** a token created in phase D with the then-reserved `dotfiles:write` gains status, plan, pull and unlink when E lands. The D docs said the scope was reserved for E. This is called out in the docs and the changelog.
- **Revoked child:** 401 on every `/v1/agent/*` route, including `/v1/agent/caps`; 503 when the hub cannot check (unchanged `withAgent`). On the web API a revoked machine is unknown (404).

## 10. Storage

| Where | What | Change |
|---|---|---|
| child `<ENVMGR_HOME>/agent/parent.json` (0600) | binding | new `allowed: [{cap, since}]` |
| child `<ENVMGR_HOME>/agent/parent.lock` | OS lock for every read-modify-write of `parent.json` | new (never removed) |
| child dotfiles record (`Store`, in `ENVMGR_HOME`) | config, applied record | unchanged format; written by `Link`/`Unlink` under the lock as today |
| child, next to each destination | backups `.envmgr-bak-<ts>` | unchanged |
| child `<ENVMGR_HOME>/dotfiles/no-hooks/` (0700) | empty folder for `core.hooksPath` | new |
| hub `parent/agents.json` | `AgentRecord.Caps` may contain `dotfiles` (mirror) | values only |
| hub `parent/inventory.json` | `dotfiles.detail` | new optional block |
| hub `parent/audit.jsonl` | `dotfiles.*` entries with a summary in `target` | new op names; no new field |
| hub webhook `deliveries.jsonl` (in the webhooks store folder) | `dotfiles.changed` | event goes live |
| hub memory | idempotency cache, `agentConn.dotfilesJob`, `pendingJob.deliveredCh` | no plan store: the plan id is stateless |

## 11. Security summary and tests

**Security summary:**
- **Consent:** the grant is consent on the child only. No hub, panel, token or invite can create it. The hub and the child check it on every job, the child against its own file. The binding file is changed only under the binding lock, from what is on disk.
- **No path from the network:** no `JobArgs` field can carry a path, URL, repository or entry. `Validate` and strict API decoding reject extra keys. The executor hard-codes the registered repository and re-checks it with `CheckRepoDir`.
- **Ops:** each op mirrors one local command (section 3). There is no clone, no remote command execution and no shell. git runs only with fixed argument lists (`rev-parse`, `status`, `config`, `pull --ff-only`), with hooks, fsmonitor, submodule recursion, askpass and non-allow-listed protocols off through command-line `-c` and a scrubbed environment, on every git version.
- **Pull:** changes the repository and, in link mode, the live content of every linked file (decision 13). It needs the grant, the read-write role and `dotfiles:write` or a session, runs fast-forward only from the configured upstream, is refused with local changes, and is audited and emitted.
- **Link:** needs the plan id, computed under the lock, and a TOTP re-check. Tokens never reach it. A stale plan id is refused; a replay needs a fresh TOTP code.
- **Unlink:** acts only on envmgr's records, never forces, never skips restoring, keeps copies and changed files.
- **Child answers are untrusted:** the hub validates their shape, replaces the error text and logs no child text. Results carry no child free text and no absolute path except the manifest's own `dest` text. Audit and webhooks carry ids, op names and counts only.
- **Unchanged:** the child dials, no port opens, secret references never leave, stdout stays clean, 401 for revoked and 503 when unsure.
- **Machine safety for every test below:**
  - `t.TempDir()` as `ENVMGR_HOME` and as `HOME`/`USERPROFILE`
  - `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `APPDATA` and `LOCALAPPDATA` set to temp folders in every test that runs a real `Link`, `Unlink`, `Plan` or `CheckRepoDir` (the default service reads `os.Getenv`), or a fixed `Env` injected through `Target.Dotfiles`
  - throwaway git repositories made with `git init` in temp folders, with `GIT_CONFIG_NOSYSTEM=1` and `GIT_CONFIG_GLOBAL` pointing to a temp file (the existing `gitEnv` test helper in `internal/dotfiles/git_test.go`)
  - tests that need git skip when it is missing; fake git binaries live only on a temp `PATH`
  - symlink tests use `canSymlink` and skip on Windows without Developer Mode (run them in WSL)
  - never the real home folder, shell profiles, the real `ENVMGR_HOME` or the owner's dotfiles repository; no package manager, sudo, network or download; fake children through `httptest` hubs as in the existing remote tests

**Numbered test groups:**
1. **No path from the network (E5).**
   - `Job.Validate` rejects every non-listed argument for each dotfiles op.
   - A reflection test asserts that `JobArgs` has no field whose name contains path, dir, url, repo, source or branch.
   - Each API route answers 400 for bodies with `path`, `dir`, `repo`, `url`, `source`, `branch` and `entries`.
   - A recording `Target.Dotfiles` shows the executor always passes `Dir == ""`.
2. **No grant refused (E5).**
   - The hub without the mirror cap gives 403 `not_granted`, and the fake child receives no job.
   - The child without a local allowance answers `not_granted`, even when the hub's `agents.json` was edited to hold the cap (hostile hub).
   - A credential mismatch in `parent.json` is refused.
   - `CreateInvite(..., "dotfiles")` fails. `Join` refuses enroll caps with `dotfiles`. `LoadBinding` with `caps:["dotfiles"]` is refused as today.
3. **`/v1/agent/caps`.**
   - 204 for `dotfiles`; 400 for `hosts`, `inventory` and unknown caps; 401 revoked; 503 when the state cannot be read; strict body.
   - `SetLocalCap` for a name revoked and re-enrolled after authentication gives 401 and changes nothing. Removing an absent cap gives 204. Adding a held cap gives 204.
   - No web, admin-loopback or token route adds a cap (route-table scan). The web listener answers 404 for `/v1/agent/caps`.
4. **allow/deny CLI.**
   - Non-terminal: refused, nothing sent or written.
   - Declined prompt: nothing.
   - Hub 404 or unreachable: nothing written. 204: written with `since` after the answer.
   - `allow` and `deny` getting 401 report `ErrRevoked`; `deny` has already removed the local allowance.
   - deny: removes locally even when the hub is down.
   - A parent label with control characters and an escape sequence prints escaped in `allow`, `deny`, `status`, `leave` and the `agent run` connect line.
   - A held binding lock makes `allow` and `deny` fail after the 2-s wait with nothing written, and `join` and `leave` fail after their 10-s wait with the messages of section 2 and nothing written.
   - leave and `join --force` drop allowances. An old binding file without `allowed` loads. Unknown entries are ignored.
   - stdout stays empty.
5. **Reconcile, mirror and binding lock.**
   - Ping caps lacking `dotfiles` drop the local allowance. Extra ping caps never add one. An allowance newer than the ping start survives.
   - Reconcile against `join --force` (the new binding stays), against `leave` (the file stays removed) and against `allow` (the fresh allowance stays), each with the lock and the steps interleaved by test hooks. Reconcile never writes the in-memory binding.
   - A `not_granted` answer drops the hub mirror, after `h.mu` is released (a state lock held by the test does not block other relays).
   - Panel grant removal of `dotfiles` (TOTP) calls `RemoveAgentCap`.
6. **Plan id mismatch refused (E5).**
   - Deterministic across two `Service` values and a process restart.
   - It changes for: manifest bytes, HEAD, entry state, the entry's record (an interrupted intent, a different backup or `Others`), a touched file in the way (mtime or size), mode, a copy-mode source content, GOOS.
   - The length-prefix test: two plans whose field contents shift between fields give different ids.
   - A mismatch returns `ErrPlanChanged` with the new plan, and a file-tree snapshot plus the applied record are byte-identical before and after.
   - A match applies.
   - A replay of an executed id gives `plan_changed`. An A-B-A sequence (link, then a local unlink restoring the same files) gives the first id again (documented).
   - A malformed id gives 400 at the API and a refusal in `Validate`.
   - `ExpectPlan` with `DryRun` is refused.
   - The id is computed only when asked: a recording fake git on a temp `PATH` sees no `rev-parse` for a plain `Link`.
   - Local CLI: `link --dry-run` prints the id; `link --expect-plan` with that id applies; with a stale id it prints the new plan and fails with nothing written; with `--dry-run` it is refused.
   - `TestRemoteDoesNotDependOnPackages` still passes.
7. **TOCTOU, concurrency and timers.**
   - A file changed between compare and `place` fails that entry with `changed_since_checked`, and the backup stays intact.
   - The lock held by a concurrent local link gives `locked`.
   - A second dotfiles relay, or any relay, while one is in flight gives `ErrAgentBusy` with no second job queued: 409 `busy` on the dotfiles routes, on a profile write, on reveal, on the loopback admin relay, and a fan-out lists that machine as failed with code `busy`.
   - A job not delivered within the queue wait gives `ErrNotDelivered` (504 `not_delivered`) and the fake child never receives it. A delivered slow job gets the full run timeout counted from delivery.
   - The machine stays online, with no `machine.offline` emit, during a long job. A child that stops answering mid-job is reported `machine.offline` once, `OfflineAfter` after the job ended.
   - Per-op run timeouts are used.
8. **Pull hardening,** with a temp bare repository as the remote.
   - A fast-forward works.
   - In link mode, a linked file's content changes after a remote pull (pins decision 13).
   - These are refused with nothing run: `repo_dirty`, `not_git`, `no_upstream`, `git_missing`, a remote helper URL (`remote_refused`), a non-empty `no-hooks` folder (`hooks_dir_not_empty`).
   - An `insteadOf` rewrite to `ext::` fails under `GIT_ALLOW_PROTOCOL`.
   - These leave no marker file: a `post-merge` hook in `.git/hooks`, a `core.hooksPath` pointing into the work tree whose pulled hook writes a marker, an `fsmonitor` command, `GIT_ASKPASS` set in the agent's environment.
   - A fake git on a temp `PATH` records argv and environment: every invocation of the remote path and of `RepoState` carries the `-c` overrides; none carries an inherited `GIT_CONFIG_PARAMETERS`, `GIT_CONFIG_COUNT` or `GIT_CONFIG_KEY_0`; the argument lists are exactly the fixed ones.
   - `RepoState` leaves no `index.lock` and does not rewrite the index (its mtime is unchanged).
   - A slow fake git (the test-binary re-exec pattern on a temp `PATH`) gives `git_timeout` within the deadline.
   - A credential in the remote URL (`https://user:secret@...`) appears in no result field, the hub log, the audit log or a webhook payload, and is redacted in the agent log.
9. **Link and unlink through the executor.**
   - Link and copy modes; backups made.
   - An unlink dry run writes nothing; a real unlink restores. A copy is kept with reason `copy_kept`.
   - The recording service never sees `Force`, `NoRestore` or `Only`.
   - `privileged` for a privileged target.
   - `repo_refused` for a registered folder inside `ENVMGR_HOME`, written into the record directly as an old registration would be; nothing runs.
   - `plan_too_large` for 501 entries and for a field over 1024 bytes, with nothing written.
   - A read-only role is refused for plan, pull, link and unlink with `read_only`, and allowed for status.
   - A deadline gives `stopped` with the record saved.
   - Inventory is marked dirty after a change, and not after status, plan, a dry run or a no-op pull.
   - The child's log line for each op has the fields of section 6 and no path or entry name.
10. **Hostile child answers.**
    - These give 502 `invalid_answer`: 501 entries, a 2-KB string, an answer over 512 KiB, control characters, an unknown state, op, reason or code, a bad plan id, a `target` that is absolute or does not start with `~/` or `~\`, a `name`, `backup` or `src` holding `/x`, `\x`, `\\host\share`, `C:x` or `..`, an `upstream` with `://` or `@`.
    - The child's `Error` text appears nowhere in the API response, the audit log, a webhook payload or the hub log.
    - Results never contain the temp home's or the repository's absolute path.
    - The op and reason lists match every `Action.Op` and `Action.Reason` that real `Link`/`Unlink` produce.
    - No dotfiles op ever emits `hosts.changed` or `profile.changed`. Status, plan and dry runs emit nothing on success and nothing on a timeout. A `stopped` link that changed entries emits `operation.failed` and `dotfiles.changed`.
11. **API.**
    - Scope and idempotency-policy entries exist for all five routes (coverage recorder), all `cache`.
    - A `dotfiles:write` token can run status, plan, pull and unlink (dry and real). On link it gets 403 "not available to API tokens".
    - `read` and `profiles:write` tokens get 403.
    - CSRF missing or wrong gives 403 on each of the five routes.
    - A missing or expired session gives 401 on each route.
    - TOTP missing gives 400. Wrong gives 401 `invalid TOTP code` and the session is still valid. The same code used twice in one time step gives 401 the second time. The limiter gives 429.
    - Over 1 MiB gives 413. An invalid machine name gives 400; unknown or revoked 404; offline 409; an older child 409 `unknown_operation`.
    - An `Idempotency-Key` replay of link returns the stored 200 without a second relay. 409 `plan_changed` is not stored. A replayed status returns the stored body.
    - The admin loopback relay refuses `dotfiles.*`.
    - The `removeGrant` refusal names hosts, inventory and dotfiles.
12. **Audit and webhooks.**
    - Exactly one entry per real pull, link and unlink, with result `ok` or `error`; refusals from the hub or the child included. One entry for a failed TOTP re-check on link. None for status, plan, dry runs or a malformed request.
    - `who=token:<name>` for a token pull and a token unlink.
    - `target` is at most 256 bytes and holds only the summary forms of section 5 (no paths, no entry names).
    - `dotfiles.changed` is emitted only when something changed. Its payload keys are exactly `event, ts, machine, op`. There is no emit for a no-op pull or a dry run.
    - `operation.failed` uses the fixed text.
13. **Inventory.**
    - `NewAgent` sets `HomeDir`, and a periodic upload carries the dotfiles summary.
    - `Detail` only with the allowance, and not when the agent is privileged or `CheckRepoDir` refuses the folder. The hash changes when `Detail` changes. No URL appears.
    - Against a strict older-hub stub, the upload falls back without `Detail`, and an `OpInventory` job result is re-posted once without it, with no reconnect.
14. **Compatibility.**
    - A fake older child answering "unknown operation" gives 409 with the update text.
    - A job JSON with `planId` and `copy` decoded by a lenient decoder without those fields is still validated as an unknown op.
    - A binding written by the new code loads in a struct without `Allowed`.
15. **Panel (vitest).**
    - Each state banner renders: offline, not granted with the command, the update text instead for a version below `MIN_DOTFILES_VERSION`, older envmgr, no repository, repository refused, read-only, privileged (naming the hosts trade-off), busy.
    - `compareVersions`: release above its prereleases, `beta.10` above `beta.6`, `dev` supported, garbage unknown.
    - Plan, TOTP, link and result flow.
    - `plan_changed` replaces the plan, highlights changes and clears TOTP.
    - A 401 TOTP failure does not navigate to /login. 429 shows the lockout text.
    - The pull dialog shows the linked-files sentence. The unlink dialog dry-runs first, has no TOTP field, and shows the `copy_kept` text.
    - Ahead and behind carry "since the last fetch".
    - The grant removal list includes `dotfiles`.
    - The dialogs contain no input other than TOTP and the mode select.
    - `ApiError.code` and `body` are parsed.

## 12. Work split

**Contracts first (commit C0, by the integrator, before any work package starts; same pattern as the D fix round's contracts commit):**
- `internal/remote/ops.go`:
  - op constants, `CapDotfiles`, `LocalCaps`, the new codes including `CodeReadOnly`
  - `JobArgs.PlanID`/`Copy`, `Result.Dotfiles`, `IsDotfiles`, the `Mutates` and `Validate` rules (`dotfiles.ValidPlanID`)
  - `Target.Allowance`/`Privileged`/`Dotfiles`, `ExecuteJobContext` with the dotfiles branch calling `executeDotfiles`, `CodeReadOnly` on the existing read-only refusal
- `internal/remote/hub_events.go`: the new `changesChild`.
- `internal/remote/hub.go`: `ErrAgentNoDotfiles`, `ErrAgentBusy` (used by the existing queue-full case too), `ErrNotDelivered`, the `relayTimeoutFor` signature, `dotfilesQueueWait`.
- `internal/remote/dotfiles_proto.go` (complete; afterwards only the integrator edits it): types, the state, op, change-op, reason and code lists, the limits, `DotfilesResult.Changed`, `resultChangedChild`.
- `internal/remote/dotfiles_validate.go`: signatures of `ValidateDotfilesResult` and `DotfilesErrorText` (stubs).
- `internal/remote/dotfiles_exec.go`: stub answering `unknown operation`.
- `internal/filelock`: the new leaf package, its code moved from `internal/dotfiles/lock_unix.go`, `lock_windows.go` and `lock_other.go`; `Store.Lock` in `lock.go` calls it with unchanged messages.
- `internal/dotfiles`: `LinkOptions.ExpectPlan`/`WantPlanID`, `LinkResult.PlanID`, `ErrPlanChanged`, `ValidPlanID` (body), `GitOptions.Hardened`, the `RepoState` type and stub, the `RemoteGitEnv` signature, `Action.Reason` and the reason constants.
- `internal/web/handler.go`: the five `apiRouteRules` entries and one `registerDotfilesRest(routes, h)` call.
- `internal/web/api_dotfiles.go`: stub handlers answering 501, registered through the `routeRegistrar`.
- `panel/src/api/phaseE.ts`: types, `MIN_DOTFILES_VERSION`.
- Comments in `internal/admin/tokens.go` and `internal/webhooks/storage.go`.

**Exclusive ownership after C0:**

| WP | Owns (only this WP edits) | Depends on |
|---|---|---|
| Integrator | C0; `internal/remote/ops.go`, `dotfiles_proto.go`, `internal/web/handler.go` (route registration and `apiRouteRules`), `internal/filelock/*` and `internal/dotfiles/lock*.go` (finished in C0), `panel/src/App.tsx` and shell navigation (no E change), `CHANGELOG.md`, merge order, final test run, E7 reviews | none for C0; all for the final run |
| E-1 dotfiles core | `internal/dotfiles/planid.go`, `repostate.go`, `service.go`, `git.go`, `link.go` (setting `Action.Reason` at the existing return sites only), their tests (`planid_test.go`, `repostate_test.go`, `git_remote_test.go`, `reason_test.go`); `commands/envmgr/dotfiles/dotfiles.go` (status repository lines, `link --dry-run` plan id, `link --expect-plan`) and its tests | C0 |
| E-2 child | `internal/remote/dotfiles_exec.go`, `allow.go` (allowance read/write, binding lock, the `/v1/agent/caps` announce call, reconcile), `agent.go` (`Binding.Allowed`, `BindingDir`, `Privileged`, `NewAgent` HomeDir, reconcile timer, `once` with context and the dotfiles log line, `markDirtyAfter` on `resultChangedChild`, `Join` and `RemoveBinding` under the binding lock, `OpInventory` result fallback), `inventory.go` (Detail, fallback), tests `dotfiles_exec_test.go`, `allow_test.go`, `inventory_dotfiles_test.go` | C0; E-1 for the plan-id, `RepoState` and reason cases |
| E-3 hub | `internal/remote/hub.go` (`Relay` grant check, busy admission, two-phase timer, `onlineLocked`, `/v1/agent/caps`, `result` validation call, fixed text, mirror drop, `logResult`, admin relay refusal and busy mapping), `hub_events.go` (`emitResultLocked` dotfiles branch, `IsHosts` case, `timedOut` predicate), `hub_presence.go` (`offlineDue`, `endDotfilesJob`), `hubstate.go` (`SetLocalCap`), `dotfiles_validate.go` (bodies), test `hub_dotfiles_test.go` | C0 |
| E-4 web | `internal/web/api_dotfiles.go`, `api_grants.go` (`removableCaps`, refusal text), `api_writes.go` (`hdlRelayErr` and `hdlChildRefusal` mapping only), `audit.go` (`relayAuditMessage` only), `api_profiles.go` (reveal's relay-error path only, if it does not already use `hdlRelayErr`), test `api_dotfiles_test.go` | C0; E-3 for the hub-behaviour tests (`not_granted`, busy, timeouts) |
| E-5 CLI | `commands/envmgr/agent/agent.go` (allow, deny, status listing, `prompt.Printable` for hub-supplied fields in status, leave and the connect line, `Privileged` and `BindingDir` wiring in `RunLoop`), new `commands/envmgr/agent/allow.go`, tests | C0; E-2's `allow.go` API |
| E-6 panel | `panel/src/api/phaseE.ts`, `api/http.ts` (additive `code`/`body`), `api/types.ts`, `hooks/usePhaseE.ts`, `contentPhaseE.ts`, `components/dotfiles/*`, `pages/MachineDetail.tsx`, their tests | C0 |
| E-7 docs (E6) | `.claude/docs/dotfiles.md` (remote control section, what a pull changes in link mode, limits; rewrite the "Not done" item that says parent control "would sit behind an explicit invite grant like --allow-hosts"), `.claude/docs/admin-panel.md`, `.claude/docs/remote.md` (API table, threat model, the privileged trade-off), `.claude/docs/goals.md`, `README.md`, the status line of `.claude/plans/admin-panel.md`, `.claude/instructions/connect-a-child.md` (`agent allow`/`deny`), `.claude/instructions/cut-a-release.md` (`MIN_DOTFILES_VERSION`), new `.claude/instructions/remote-dotfiles.md`, `.claude/docs/README.md` and `.claude/instructions/README.md` indexes, `.claude/CLAUDE.md` current state, `.claude/plans/admin-panel-progress.md` | all |

**Parallelism and merge:**
- E-1, E-3 and E-6 run in parallel from C0. E-4 starts at C0 and finishes after E-3 merges. E-2 starts at C0 and finishes after E-1 merges; E-5 finishes after E-2. E-7 drafts in parallel and closes last.
- Merge order: E-1, E-2, E-3, E-4, E-5, E-6, E-7, then E7 reviews (`/code-review`, `/security-review`), then E8.

**Acceptance commands.** On Windows (Windows PowerShell 5.1, which has no `&&`), prefix each Go command with the gopass PATH strip from agent-prompt section 12:
`$env:Path = (($env:Path -split ';') | Where-Object { $_ -and -not (Test-Path (Join-Path $_ 'gopass.exe')) -and -not (Test-Path (Join-Path $_ 'gopass.cmd')) -and -not (Test-Path (Join-Path $_ 'gopass.bat')) }) -join ';'; $env:GOTOOLCHAIN='local'; $env:GOFLAGS='-buildvcs=false'; $env:GOPROXY='off'`
- `go vet ./...`
- `go test -buildvcs=false -count=1 ./internal/dotfiles/ ./internal/filelock/ ./internal/remote/ ./internal/web/ ./internal/admin/ ./internal/webhooks/ ./internal/packages/ ./commands/envmgr/agent/ ./commands/envmgr/dotfiles/ ./commands/envmgr/parent/ ./commands/envmgr/join/`
- `go test -buildvcs=false ./...`
- Panel, in PowerShell: `Set-Location panel; npm run typecheck; if ($?) { npm run lint }; if ($?) { npm test }` (in Git Bash: `cd panel && npm run typecheck && npm run lint && npm test`). No install step beyond the existing lockfile.
- Symlink and race runs in WSL with a temp `HOME` and temp `XDG_*` folders (memory note: archlinux WSL with the Windows module cache, no downloads): `go test -race -count=1 ./internal/dotfiles/ ./internal/filelock/ ./internal/remote/`

### C0 as landed (commit a6078f0; these override the sections above where they differ)

- The hub's `Relay` already refuses a dotfiles job to a machine without the `dotfiles` mirror cap (`ErrAgentNoDotfiles`); section 12 gave this check to E-3. Until E-3 lands, no dotfiles job can leave the hub.
- `Hub.result` drops a `Result.Dotfiles` block on the answer to a job that is not a dotfiles job (answered 204, nothing passed on); before C0 the strict decoder refused such an answer with 400. E-3 keeps the drop when it moves validation out of `h.mu`.
- `dotfiles.RemoteGitEnv` has its full body (a pass-through stub would hand git the unscrubbed environment).
- `gone+restored` (a real unlink whose destination was gone and whose backup was put back) is a change op, and `gone+would-restore` / `gone+restored` are valid entry ops: `unlinkOne` produces both.
- `DotfilesEntry` has `Failed bool` (`json:"failed,omitempty"`), set when the action failed, so the hub can count failures and the audit can say `failed=N`. `DotfilesRepo` fields carry JSON tags without `omitempty`.
- Stubs that could silently go ahead refuse instead: `Service.Link` with `ExpectPlan` or `WantPlanID`, any git call with `GitOptions.Hardened`, and `ValidateDotfilesResult` (refuses every answer). E-1 and E-3 replace these refusals.
- Helpers added in integrator-owned files: `IsLocalCap`, an argument allow-list for `Validate` (`argNames`/`onlyArgs`), `DotfilesEntry.InPlace`, `(*DotfilesResult).CheckLimits`/`ErrDotfilesTooLarge`, membership helpers `isDotfilesState/Op/ChangeOp/Reason/Code/Mode`, `dotfilesModeOf`, one timing table (`dotfilesTimings`, `dotfilesChildDeadline`, `dotfilesRunTimeout`, `dotfilesMargin`), `filelock.TryLockFor` (the binding lock's waits), `dotfiles.GitWaitDelay`, `dotfiles.PlanIDLen`, and `writeJSONErrorCode` in internal/web.
- `panel/src/api/phaseE.ts` sets `MIN_DOTFILES_VERSION = '1.0.0-beta.6'` (provisional: the release that ships phase E); its error-code list also holds `not_found` and `not_implemented`.

### As landed at e6a7e63 (deviations; these override the sections above where they differ)

Checked against the code on branch `phase-e` at `e6a7e63` (after E7's fix packages and the merge of `phase-d`). Grouped by area; the new choices among them are decisions 35 to 47.

Grant and child (section 2):
- An allow also holds `agent/parent.allow.lock` from before its announce until its write (decision 35). A dotfiles job that finds the running credential but no allowance while that lock is held waits up to 3 s (`allowSettleWait`) and reads the file again; an allow still under way then is answered `locked`, with the log line `... did not finish in time`. A second allow at the same time fails with the busy error before anything is sent. `deny` does not take the allow lock.
- A missing agent folder fails `allow` with `ErrNotBound` before the announce. The announce has 30 s; the parent's error text is escaped and cut to 256 bytes before it is shown.
- `parent.json` is read through the hub's retried state reader. A file that cannot be read answers a dotfiles job `locked`, not `not_granted`, so the hub keeps its mirror (decision 38).
- Of `allowed`, only the first entry per known capability counts; entries of unknown capabilities are kept as read when the file is rewritten (decision 40).
- The reconcile also drops an allowance dated more than 5 minutes ahead of the clock (decision 39). It runs on connect and every 10 minutes (`ReconcileInterval`).
- `allow` declined prints `Not allowed; nothing was sent or changed.` and exits 0. `deny` exits 0 with a note when only the parent could not be told; a 401 is reported as `ErrRevoked`. The capability argument is checked before the terminal check. `agent status` prints a `note:` line when the ping no longer lists an allowance; `agent run` prints whether dotfiles control is usable, read-only or refused as privileged. `leave` says whether the parent was told when the binding lock was busy, and that the local allowances went with the binding.
- A Windows service that runs under a normal user account is not detected as privileged (only root and an elevated token count).

Hub (sections 2, 5):
- `/v1/agent/caps` (decision 37): an announcement that changes nothing is answered 204 from a read of `agents.json` without the state lock (no write, no log, no budget). A change spends a per-machine budget (4 at once, one more every 15 s; 429 `too many capability changes, try again later` with `Retry-After`). An unreadable `agents.json` or a state lock not obtained answers 503 `the parent cannot record the change right now; try again later` with `Retry-After: 10`. The budget and the stamp live in memory and reset on a hub restart, a new enrollment under the name and `agent leave`.
- Every allow stamps the mirror; a `not_granted` answer drops the mirror only for a job handed over after the latest stamp, else it is kept and logged (decision 36).
- Busy (decision 47): `ErrDotfilesBusy` (`agent is busy with a dotfiles change, try again`, matching `ErrAgentBusy`) while a dotfiles job is in hand, answered 409 `busy` with the dotfiles text; a full queue is `ErrAgentBusy` alone, answered 409 `busy` with the neutral `the machine is busy; try again`. Section 5 had one text for both.
- `ErrNotDelivered` reads `the agent did not take the job in time; nothing was changed`.
- The queued grant re-check of phase D (C10 #10) covers the dotfiles mirror: the poll refuses a queued dotfiles job whose mirror was dropped with `ErrAgentNoDotfiles`, never delivered and never `ErrNotDelivered`. `Relay`'s inline dotfiles check is folded into `grantRefusal`.
- `endDotfilesJob` sets `lastPoll` to now only for a delivered job; for a job no poll took, the offline check runs when the window from the last real poll ends (section 5 said `lastPoll = now` always).
- The upload credit follows `resultChangedChild` (decision 46), for every job kind.
- Timing: `dotfilesMargin` is 10 s, but the child's settle wait (3 s) comes before its deadline, so the hub waits at least 7 s (status, plan), 12 s (link, unlink) or 17 s (pull) longer than the child can take, not 10 s each time as section 3 says. Since the leftovers round the comment in `dotfiles_proto.go` says so: the margin includes the allowance check (up to 3 s plus about 1 s of `parent.json` reads), and at least 5 s are left for the network (`TestDotfilesTimings`).
- The validator (`ValidateDotfilesResult`) is stricter than section 5 or 9: an OK answer needs its block and no code; a failure carries a block only with `plan_changed` (link only) or `stopped`; `+restored` ops only in a real unlink, `+would-restore` only in a dry run; a `plan_changed` plan id must differ from the job's; an entry name only when it has no target; a repository with `git: false` carries no other field; `head` and `from` may be `""`.
- The hub's dotfiles log line is `agent=<name> op=<op> ok=<bool> code=<code or -> [plan=<12 hex>] [mode=<mode>] [dryRun=<bool>] [entries=N changed=N failed=N] [from= to=]`; plan, mode, dryRun, the counts and from/to appear only when they apply (`remote.md`, "Remote dotfiles").

Child executor (sections 3, 6):
- `pull` takes the dotfiles lock first, then checks the registration. If the state read after a pull fails, it is asked once more; failing again, the answer is `stopped` with a block and no `Pulled` (changed in the leftovers round, decision 51; at `e6a7e63` it was that failure).
- The repository block is shortened to fit the limits, without the branch and then without the block, instead of answering `plan_too_large` (decision 44). A plan id is issued only within the limits; since the leftovers round the plan runs the link's own worst-case check (255-byte backup names, the longest op and reason) before it issues an id, so a plan and its link agree (at `e6a7e63` the link was stricter).
- A manifest with more than 500 links answers `plan_too_large` before it is planned.
- `ErrHookConfigured` and `ErrGitFailed` are answered `git_failed`; `ErrRemoteUploadPack` and `ErrRemoteHelperRemote` `remote_refused`; a deadline or cancel `stopped`.
- The child's log line is `parent op=<op> plan=<12 hex or -> mode=<mode or -> changed=N failed=N code=<code or -> ok=<bool>`; git's output goes to the agent log as `dotfiles git: <line>`, at most 200 lines of 512 bytes.

Dotfiles core and hardened git (sections 4, 6):
- `core.fsmonitor=` (empty), not `false`: before git 2.36 the value is a program to run.
- The overrides add `hook.<event>.enabled=false` for the 28 hook events of githooks(5) as of git 2.56. The hardened configuration query also reads `remote.*.uploadpack` and `hook.*.command|event`: an upload-pack program refuses the pull (`ErrRemoteUploadPack`), and a hook defined in configuration refuses it on git older than 2.55 (a conditional `git version` query) or for an event envmgr does not switch off (decision 43).
- The pull is `pull --ff-only --no-rebase` (before git 2.34 `--ff-only` alone still rebased when configured to). The local pull is unchanged and has no `--no-rebase`.
- `RemoteGitEnv` also drops `GIT_CONFIG` and `GIT_COMMON_DIR`; hardened runs add `GIT_TERMINAL_PROMPT=0` and `GIT_CEILING_DIRECTORIES` at the repository's parent; a repository must have a `.git` of its own.
- Hardened git runs as a process tree killed whole at the deadline (`runTree`, `internal/proc`; decision 42). On Windows the job object is assigned after the start, so a launcher could leave a child outside it. On Unix a process that starts its own session (`setsid`) leaves the group the kill reaches. A deadline that fires as git exits reports `git_timeout` although git completed, so such a pull may have moved `HEAD` (`dotfiles.md`, "Remote limits").
- The no-hooks folder is refused when it is not a plain folder (its parent too), is writable by group or others (not checked on Windows), or lies inside the repository by name or by resolved real path, or when either cannot be resolved. `RepoState` is always hardened, so local `dotfiles status` makes the folder too.
- Kept on purpose, not overridden (decision 41): `core.sshCommand`, credential helpers, filter drivers such as git-lfs selected by a pulled `.gitattributes`, and `include.path` or a `~/.gitconfig` linked into the repository.
- A plan id with `Only` is refused. The manifest sum comes from the bytes that were parsed. A dry run settles an interrupted entry on a copy of the record, so its plan shows the backup the real run would make. `symlink_not_permitted` is used only for `EPERM` or Windows error 1314.
- `link --dry-run` prints `plan id: unavailable (<reason>)` on stderr when only the id could not be computed (reason cut to 160 characters), and exits 0, or 1 when an entry failed.

Inventory (section 7, decision 45):
- The detail adds `notGit`. `notInPlace` is optional: left out over 500 entries, when the manifest or record cannot be read or planned, or when no count finished within the one 5 s `detailTimeout`; a count that ran out goes on in the background and is kept under a SHA-256 key of the state it counted, so a slow manifest is counted one collection late.

Web and panel (sections 5, 8):
- The child's read-only refusal maps to 403 `read_only` with the hub's text in both refusal classifiers (profile and hosts jobs), audited `agent is read-only`.
- The dotfiles audit ops are literal constants in `api_dotfiles.go`; the audit error of a dotfiles route is the hub's fixed text; an OK answer with failed entries is audited `error` with `N entries failed`.
- The panel reloads the machine 4 more times, 3, 6, 12 and 24 s after a pull, link or unlink that may have changed the machine (45 s in all); it shows `notGit` and `not counted`; a lasting refusal holds its buttons and is said once; the new-plan text shows only when the plan has something to change; `(no commit yet)` for an empty or all-zero `from`; partial results under `Done before the time limit:`; a code-less 400 is shown as is. The version rule replaces the allow hint only for a machine without the grant; a version over 64 characters counts as unknown, and an unknown version adds a line to the hint. The Webhooks page offers `dotfiles.changed`; Grants-tab buttons are named `Remove grant <cap>`; the Remove grant warning for dotfiles says that only `envmgr agent allow dotfiles` on the machine gives it back, and the grant-back steps of the other grants add that dotfiles must then be allowed again.

Not as designed at `e6a7e63`, and how the leftovers round closed it:
- The web listener answered `/v1/agent/*` with the panel page (200 `text/html`), not the 404 section 11 asks for. Closed: every `/v1/` and `/admin/` path answers 404 (decision 49).
- `dotfilesLink` checked the TOTP code before the hub's cheap refusals, as step 6 of section 5 says, but phase D's C10 rule (refusals first, so the code is not spent) holds for hosts apply and grant removal. Closed: the hub's refusals come first (below).
- The caps 429 was shown by `allow` and `deny` as the client's generic `too many failed attempts, try again later`. Closed: its own text (decision 50).
- `hardenArgs` did not switch off git's automatic housekeeping. Closed (decision 48).
- Panel reloads: `collectedAt` was taken at click time, and a failed background reload replaced the page with its error. Closed (decisions 53, 54).

### Leftovers round as landed at `bec72c4` (these override the sections above where they differ)

Merged into `phase-e` as `07daa48` (Go, commits `6881fc0` to `6910e47`) and `6224e54` (panel, `25ab261` to `ccc966e`); docs round 1 as `bec72c4`.

- Hardened git also passes `-c gc.auto=0 -c gc.autoDetach=false -c maintenance.auto=false -c maintenance.autoDetach=false` (decision 48).
- The web listener answers a plain 404 for every `/v1/` and `/admin/` path (decision 49).
- `AnnounceLocalCap` maps every 429 to `ErrTooManyAllowanceChanges` (`the parent refused: too many allowance changes; try again in a minute`); `allow` prints it and records nothing, `deny` gives it as the reason the parent was not told (decision 50).
- A real link checks, after a code is given, the hub's own refusals in `Relay`'s order (unknown machine 404, no mirror 403 `not_granted`, read-only 403, offline 409; `dotfilesHubRefused`, through `hdlHubRefusalErr`, split out of `hdlHubRefusal`), each audited as a failed `dotfiles.link`, and only then verifies the code. A refused link no longer spends it; a plan gets the same refusal for the same state. Hosts behaviour is unchanged. A machine busy with a dotfiles job is not among these refusals (a known limit).
- `plan` runs `worstCase(entries).CheckLimits()` before it issues an id: a plan too large to link is refused `plan_too_large` with no id.
- A pull whose state read after git fails is answered `stopped` with a block and no `Pulled`, counted as a change on the hub and the child, and answered by the API as 504 `stopped` without a result, audited as a failed `dotfiles.pull` with an empty target (decision 51).
- The `notInPlace` code is kept; its comments now say exactly when the last count is reused (decision 52).
- Comments only: the `timedOut` comment in `hub_events.go` (an announcement that changes nothing, or one the spent budget refuses, holds `capsState.mu` only for one `agents.json` read and never waits for the state lock), `dotfilesMargin`, and the dry run of an interrupted entry (would-complete, would-linked or would-copied with the backup, or failed).
- Tests: the fake git's failure messages print recorded calls and link actions without local paths (`shownArgs`, `shownActions`); the 504 `not_delivered` and `timeout` answers run through the real relay (`TestDotfilesRelay504ThroughTheRealRelay`, about 31 s, skipped with `-short`).
- Panel: a failed reload keeps the machine page for every tab, with a warning and Retry (decision 53); the summary mark compares with the inventory shown at settle time, a stopped notice follows the last follow-up, and `busy` and `locked` share one text that covers a full job queue (decision 54); the plan dialog's close clears a typed code (test only). `mayHaveRun` already treated a 504 `not_delivered` as nothing run, and the busy or locked sentence is said once (both checked by mutation in this round).

Skipped in the leftovers round, with the reason:
- git 2.54.x not tried: nothing can be downloaded on the build machine (`GOPROXY=off`, no installers) and its git is 2.56.1.
- The local `envmgr dotfiles pull` keeps `git pull --ff-only` without `--no-rebase`: the local commands are not hardened and stay unchanged; only the remote pull adds `--no-rebase`.
- Kept configuration programs (`core.sshCommand`, credential helpers, filter drivers, included configuration): decision 41 stands.
- `dotfiles status` (any hardened run) creating the no-hooks folder, and the plan id not covering an interrupted entry's temp or backup file: recorded as known limits.
- The hub's dotfiles log line carries `ok=` next to `code=`, and `agent allow` checks the capability argument before the terminal check: deviations from this note, kept.
- The Windows job object assigned after the start (`internal/proc`): a known limit, outside the round's files.
- The deleted `contracts_test.go`: accepted earlier; its coverage moved to `dotfiles_contracts_test.go`.
- `UNKNOWN_OUTCOME_CODES` in the panel has no test of its own: every one of its codes comes with a 5xx, which the status rule covers, so a test would need an answer the hub never sends.
- `MIN_DOTFILES_VERSION` (`1.0.0-beta.12` since 2026-12-24: `v1.0.0-beta.6` to `v1.0.0-beta.11` shipped from `main` without phase E) and the rebuild of `internal/web/dist`: release steps.

Known limits found by the round's checkers: every 429 on `POST /v1/agent/caps` reads as the allowance budget, the per-IP lockout after failed credentials included; a link to a machine busy with a dotfiles job spends the code before its 409 `busy`; the hub's fixed `stopped` text names the time limit also when the state read failed for another reason; an inventory collected after the change that lands while the action runs leaves the summary marked until the stopped notice; after a write or grant removal whose reload failed the page shows the older read until Retry; no test pins `useMachine`'s per-name guard; some failure messages in `git_remote_test.go` still print `err %v`. The E7 #16 allow race stays narrowed, not closed; `sudo -E` still hands `parent.json` to root.

## 13. Decisions taken for the owner to confirm

1. **The grant is a child-local allowance** (`parent.json` `allowed`); `ValidCaps` stays invite-only. Why: consent stays with the person at the child, and a hub cannot mint it. Rejected: `parent invite --allow-dotfiles`, which the plan permits but which moves consent to the hub.
2. **`agent allow` needs a terminal and a confirm, with no `--yes`.** Why: the grant lets a remote machine rewrite the home folder. Rejected: a scriptable `--yes`.
3. **`allow` announces to the hub first and writes locally only on 204, under the binding lock and only for the same credential.** Why: the two sides never disagree in the permissive direction. Rejected: write locally first and sync later.
4. **Reconcile only narrows, under the binding lock, from the file re-read on disk.** Why: the hub must never widen the child's grant, and a reconcile must never undo `join --force`, `leave` or a fresh `allow`. Rejected: two-way sync from ping caps; writing from the in-memory binding.
5. **Status and plan are POST with `dotfiles:write` and idempotency `cache`.** Why: they make the child run git and walk the home folder, which a `read` token should not trigger; `cache` is the D rule for every write but login, logout and reveal. Rejected: GET under `read`; policy `none` (would amend the D rule).
6. **Plan is its own op and needs the read-write role.** Why: it is the first step of a write (hosts dry-run precedent). Rejected: a `dryRun` flag on link, or allowing read-only machines to plan.
7. **Remote pull never links.** Why: linking must go through a shown plan id plus TOTP. Rejected: mirror the local `dotfiles pull` (pull plus link).
8. **Pull is refused when tracked files have local changes.** Why: an unattended pull should not meet local work. Rejected: leave it to `git pull --ff-only`.
9. **git hardening by command-line `-c` on every git call, fixed argument lists and a scrubbed environment; `RepoState` with `GIT_OPTIONAL_LOCKS=0`.** Why: works on every git version and never takes the user's index lock. Rejected: `GIT_CONFIG_COUNT` (ignored before git 2.31), refusing old gits, or changing the local pull and clone.
10. **The plan id is stateless, deterministic and has no expiry.** Why: no storage, it survives restarts, and any input change already invalidates it (packages precedent). Rejected: a hub-stored plan with a time limit.
11. **The plan id covers the `Lstat` signature of anything in the way, copy-mode source fingerprints and each entry's record, but not the repository's dirty flag.** Why: it catches what would be backed up, copied or settled, without false changes. Rejected: a content hash of every destination (slow), or hashing the dirty flag.
12. **Unlink needs no TOTP and takes `dotfiles:write` (tokens can dry-run and unlink); it has no plan id.** Why: the plan lists TOTP for link only and the D fix rule says `dotfiles:write` covers the other dotfiles writes; unlink acts only on envmgr's records and keeps copies and changed files. Rejected: TOTP on a real unlink, which would make the route session-only and needs an explicit amendment of the D rule (with a separate preview route for tokens) before E2.
13. **Pull needs no TOTP and takes `dotfiles:write`, although in link mode a pull changes the live content of every linked file (`~/.bashrc`, `~/.ssh/config`).** Why: the binding rules (plan TOTP list; D fix: `dotfiles:write` covers the other dotfiles writes); the pull is fast-forward only from the user's own configured upstream, refused with local changes, hardened, audited and emitted; the docs, the threat model and the pull dialog say so, and a test pins it. Rejected: a session-only pull with a TOTP re-check (`scopeNever`), the safer option, which contradicts the binding D rule; the owner can take it as an amendment.
14. **Tokens get status, plan, pull and unlink; link is `scopeNever`.** Why: the plan requires TOTP on link and tokens never reach TOTP routes. Rejected: a token-side second factor.
15. **The hub replaces the child's error text with fixed text and validates the result shape.** Why: answers from the child are untrusted input to the audit log, webhooks and the panel. Rejected: pass sanitized child text.
16. **Results carry manifest text, `~`-relative targets, base names and reason codes; never child free text or an absolute path (except the manifest's own `dest` text).** Why: the least the panel needs, and reliable. Rejected: child text with paths scrubbed (path detection in free text is unreliable).
17. **Every dotfiles op is refused when the agent runs as root (Unix), elevated or as a service (Windows); as a result a machine cannot use remote hosts editing (which needs that mode) and dotfiles control at the same time.** Why: links would land in the wrong home folder with the wrong owner. Rejected: allowing a same-user elevated Windows agent, or trusting the home folder. Changed 2026-12-27 by the owner for Windows only: an elevated agent now drops its rights and keeps them for the hosts file alone (`.claude/docs/remote.md`, "Administrator rights on Windows").
18. **One dotfiles job per machine; every other relay gets 409 `busy` meanwhile; fan-out lists a busy machine as failed `busy`.** Why: a queued job would time out at the hub and still run later on the child. Rejected: queueing behind it; listing busy machines as skipped (skipped means offline).
19. **The loopback admin relay refuses `dotfiles.*`, and there is no `envmgr parent dotfiles` CLI.** Why: the TOTP gate on link must have no side door. Rejected: CLI parity.
20. **No tag fan-out and no entry selection in E.** Why: smallest surface for the first remote write to the home folder. Rejected: fan-out pull, or per-entry checkboxes (`Only`).
21. **Inventory detail is sent only while the allowance is in effect, the agent is not privileged and the folder passes `CheckRepoDir`, with a fallback for older hubs on uploads and relayed inventory results.** Why: no git runs and no repo data leaves without consent. Rejected: always sending detail.
22. **Tokens that already hold the reserved `dotfiles:write` gain E's powers (status, plan, pull, unlink).** Why: D documented the scope as covering E, and the admin chose it. Rejected: forcing re-issue.
23. **Local parity: `envmgr dotfiles status` shows the repository state, `link --dry-run` prints the plan id, `link --expect-plan <id>` applies only that plan.** Why: the plan's rule that each operation maps 1:1 to an envmgr function. Rejected: a remote-only plan id and git state (a deviation from 1:1).
24. **`http.ts`'s `ApiError` gains `code` and `body` additively.** Why: one 401 rule for the whole panel. Rejected: a separate fetch helper in `phaseE.ts`.
25. **`dotfiles.changed` fires only when something changed (a stopped run that changed entries included), with payload `{machine, op}`.** Why: fewer events, and names never values. Rejected: emitting on every op.
26. **Audit uses the existing `ok|error` results and `target` field (plan id and counts); a failed TOTP re-check on link is audited.** Why: no audit schema or panel change, and failed attempts on the most dangerous action are traceable. Rejected: new result values or a `detail` field (would need `Audit.tsx`, the panel types and the audit docs).
27. **The executor holds `Store.Lock` around a remote pull.** Why: a remote pull and a remote link are serial. Rejected: an unlocked pull, as the local CLI does today.
28. **A binding lock (`agent/parent.lock`) guards every read-modify-write of `parent.json`, through a new leaf package `internal/filelock` moved out of `internal/dotfiles`.** Why: the agent becomes a writer of the file, and an unlocked reconcile could undo `join --force` or `leave`. Rejected: re-reading just before writing without a lock (still racy across processes).
29. **Dotfiles relays use two timers: at most 30 s in the queue, then the per-op run timeout counted from delivery; a job never delivered answers 504 `not_delivered` (nothing changed).** Why: a queue wait (inventory upload, poll restart) must not eat the child's margin, and "nothing happened" is then certain. Rejected: one timer from enqueue with a larger allowance.
30. **Size limits are all or nothing: a plan, status or record over 500 entries, 1024 bytes in a field or 512 KiB in all is refused before anything is done (`plan_too_large`).** Why: an answer must fit the hub's 1 MiB body cap, and a cut plan could be applied unseen. Rejected: truncated answers.
31. **The registered folder is re-checked with `CheckRepoDir` before every remote status, plan, pull and link (`repo_refused`).** Why: older registrations were never checked, and a remote pull into envmgr's own state would run unattended. Rejected: trusting old registrations.
32. **A remote unlink never removes copies; the panel points to `envmgr dotfiles unlink --force` on the machine.** Why: a copy may have been edited, and `Force` stays off the network. Rejected: a remote `Force`.
33. **A minimum-version constant (`MIN_DOTFILES_VERSION`, SemVer precedence, dev builds supported) decides between the allow hint and "update envmgr on this machine".** Why: an older child cannot run `allow`, so telling its user to do so is wrong. Rejected: an inventory feature list (another strict-decode fallback for older hubs).
34. **The child logs one line per dotfiles job (op, plan id prefix, mode, counts, code), without paths or entry names.** Why: plan section 8.5 keeps child audit lines, as for hosts, without leaking more than needed. Rejected: per-entry lines with paths.

Taken while building and fixing (E2-E7, 2026-12-09), for the owner to confirm with the ones above:

35. **An allow holds `parent.allow.lock` across its announce, and a dotfiles job waits up to 3 s for an allow under way (then `locked`).** Why: the parent relays jobs as soon as it took the announce, and a job that read the file before the write answered `not_granted`, which dropped the mirror and let the next reconcile delete the fresh allowance (E7 #16). Rejected: holding `parent.lock` across the network call (section 2 forbids it).
36. **Every allow stamps the hub's mirror; `not_granted` drops it only for a job handed over after the latest stamp.** Why: a late answer to an older job must not undo a fresh allow. Rejected: dropping on every `not_granted` (the note's first rule).
37. **`/v1/agent/caps` has a per-machine budget (4 at once, one per 15 s, 429 with `Retry-After`), answers an unchanged announcement from a read without the state lock, and answers 503 with `Retry-After`, never 401, when it cannot record a change.** Why: an enrolled child, broken or hostile, must not loop state-lock writes (E7 #15), and a 401 makes a child stop as revoked. Rejected: no limit; a limit on failed authentication only.
38. **A `parent.json` that cannot be read answers a dotfiles job `locked`.** Why: `not_granted` would drop the mirror and start a reconcile for a passing read error. Rejected: `not_granted`, which refuses the job too but also drops the mirror and, through the reconcile, the person's allowance.
39. **The reconcile also drops an allowance dated more than 5 minutes ahead of the clock.** Why: such a date was not written by an allow that raced the ping (a clock set back, or a hand edit), and would otherwise survive every reconcile. Rejected: trusting any date after the ping's start.
40. **Unknown `allowed` entries are kept as read on rewrite; only the first entry per known capability counts.** Why: an older envmgr must not drop what a newer one recorded, and a deny that removed the first entry must not bring back a later one. Rejected: refusing the file, or dropping unknown entries.
41. **Hardened git keeps `core.sshCommand`, credential helpers, filter drivers and included configuration.** Why: they are the user's own choices for their repository, and turning them off would break pulls that work by hand; the docs name them as residual risk. Rejected: overriding them (would break git-lfs and custom ssh setups).
42. **Hardened git runs as a process tree killed whole at the deadline (`runTree`).** Why: killing only `git` left its children running (on Windows `cmd\git.exe` is a launcher), so a pull could fast-forward after the answer and after the lock was released (E7 #1). Rejected: killing the top process and waiting for the output.
43. **Hooks defined in git's configuration refuse a hardened pull on git older than 2.55 or for an event envmgr does not switch off; a remote's own upload-pack program refuses it too.** Why: before 2.55 git cannot be told to skip such hooks, and an upload-pack program runs on this machine. Rejected: refusing every git older than 2.55, or ignoring them.
44. **The repository block is shortened to fit the limits (without the branch, then without the block) instead of answering `plan_too_large`.** Why: a long branch name must not block status, plan or pull of a small manifest. Rejected: refusing the whole answer.
45. **The inventory detail adds `notGit`, makes `notInPlace` optional and keeps a background count by state key, all within one 5 s deadline.** Why: an upload before the next poll must not cost a queued job its 30 s delivery window, and a slow manifest is then counted one collection late instead of never. Rejected: counting without a deadline.
46. **The upload credit follows `resultChangedChild` for every job kind.** Why: a stopped link that changed entries uploads at once and must not meet an empty budget; a status, plan or dry run earns nothing. Rejected: a credit per OK write only.
47. **Two busy texts: the dotfiles one while a dotfiles job is in hand, a neutral one for a full queue.** Why: telling the admin a dotfiles change runs when none does is wrong. Rejected: one text for both (section 5).

Taken in the leftovers round (2026-12-09), for the owner to confirm with the ones above:

48. **Hardened git switches off automatic housekeeping (`gc.auto=0`, `maintenance.auto=false`, and both `autoDetach` switches).** Why: after a pull git starts `maintenance run --auto` (older gits `gc --auto`), which detaches from the run, escapes the kill at the deadline and rewrites `.git` after the dotfiles lock was released. Rejected: leaving it to the user's configuration.
49. **The web listener answers 404 for every `/v1/` and `/admin/` path, not only `/v1/agent/*`.** Why: nothing on the panel's listener should look like the child or admin API, and no panel route uses either prefix. Rejected: keeping the panel page and only rewording the docs.
50. **Every 429 on the caps route is shown as `the parent refused: too many allowance changes; try again in a minute`.** Why: the client's generic 429 text speaks of failed logins, and the hub's own text is not shown. Rejected: telling the per-IP lockout apart by the hub's text or a new code (left as a known limit: the lockout's 429 reads the same).
51. **A pull whose state read after git failed (asked twice) is answered `stopped` with a block and no `Pulled`, and counts as a change.** Why: `HEAD` may have moved, so the hub fires `dotfiles.changed` next to `operation.failed`, credits an upload and the child marks its inventory dirty; the API drops the result so no `changed: false` is shown. Rejected: answering the git error (a failure for a pull that went through), and a `HEAD`-only `rev-parse` fallback (a new backend method and fakes).
52. **The inventory's `notInPlace` code is kept as built; only its comments changed.** Why: reusing the last finished count of the same state key keeps a slow manifest counted one collection late and the hash steady. Rejected: changing the reuse rule.
53. **A failed reload keeps the machine page on every tab, with a warning and Retry; only a failed first read shows the error page.** Why: replacing the page dropped a shown outcome, an open dialog and a typed TOTP code. Rejected: keeping it for the Dotfiles tab only. Its cost: after a write whose reload failed, the page shows the older read until Retry.
54. **The Dotfiles summary mark compares with the inventory shown when the answer arrives; after the last follow-up it says it stopped waiting; `busy` and `locked` share one text that covers a full job queue.** Why: a reload during the action hid a stale summary, the old notice promised an update that might not come, and the code alone cannot tell a full queue from a dotfiles job in hand. Rejected: the inventory at click time; a timer after the last follow-up; showing the hub's message for a known code.

Taken when `main` with `v1.0.0-beta.10` was merged into `phase-g` (2026-12-24), for the owner to confirm with the ones above:

55. **A parent's link leaves a sensitive destination nobody approved on the machine alone (`needs_approval`) and approves nothing.** Why: `main`'s trust model asks a person for `--allow-sensitive` there; a plan reviewed on the hub is not that person. Rejected: refusing the whole plan, or letting the TOTP code approve it (`admin-panel-phase-G.md`, section 16).
