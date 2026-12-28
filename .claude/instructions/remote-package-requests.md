# Ask a child for packages from the parent (admin panel phase F)

How to let a parent ask a child machine for packages, how to send a request from the panel or the API, how to approve it on the child, what each state and refusal means, and how to take the grant back. The parent can only ask: nothing is installed until a person at the child reads the full review in a terminal and answers yes. This is admin panel phase F, merged through pull request 36, first released in `v1.0.0-beta.12`. What exists and why: `.claude/docs/packages.md` ("Remote package requests"), `.claude/docs/remote.md` ("Remote package requests") and `.claude/docs/admin-panel.md` ("Package requests (phase F)").

## Before you start

- The child is joined to the parent (`connect-a-child.md`) with the read-write role. A read-only child can only show its options and cancel; it refuses requests (`read_only`).
- For groups, the child has a package file (`.envmgr.packages.yaml`, `packages.md`) that is its own: a file that is someone else's needs a review there first (`needs_review`). Names from the built-in catalog need no file.
- Both machines run an envmgr with phase F. The panel tells you to update envmgr on a machine that reports a version below `MIN_PACKAGES_VERSION`.
- The child's agent runs as the person: not as root, not as a LocalSystem service (`privileged` otherwise). Up to `v1.0.0-beta.16` also not elevated; later versions drop administrator rights by themselves. A Windows service under a normal user account is not detected, but its `PATH` may differ from a terminal's, and approvals then end `plan_changed`; `envmgr agent run` in the person's own session works best.
- To send a request you need a panel session and your TOTP app. An API token with `packages:request` can read options, create held drafts and cancel; only a session sends a draft (`admin-tokens-webhooks.md`).

## 1. Allow it on the child

On the child, as your own user, in a terminal:

```sh
envmgr agent allow packages
```

- It shows the parent, the name it gives this machine, the role and what the parent may do: list the groups of the package file and the built-in catalog, ask for groups or catalog packages, and see the plan summary and the result. It asks `Allow parent "<label>" to ask this machine for packages?`; the default is no and there is no `--yes`.
- Do not run it with `sudo` or `sudo -E` (it would rewrite `agent/parent.json` as root).
- On yes: `Allowed: parent "<label>" may now ask this machine for packages (since <time>). Nothing is installed until you approve a request here with envmgr packages pending approve.` A running `envmgr agent run` uses it from its next job; at its next start it names the grant.
- `the parent runs an older envmgr; update it first`: the parent has phase E or older. Update it; nothing was recorded.
- The other errors are those of `allow dotfiles` (`remote-dotfiles.md`, step 1).
- `envmgr agent status` lists the allowance on the `allowed:` line.

## 2. Ask from the panel

Open the machine in the panel, tab Packages.

1. **New request** asks the machine for its options. Pick groups (tab `Groups from this machine's package file`) or names (tab `Built-in catalog`; the filter only narrows the list on screen): at most 16 groups or 32 names.
2. Enter the TOTP code and press **Ask the machine**. A refusal by the parent itself (not granted, read-only, an open request, the daily limit, offline) does not use up your code.
3. The request shows `Planning`: the machine asks its package managers read-only questions (up to 3 minutes). Then:
   - `Waiting for approval at the machine` with the plan (package, status, manager, id; the command lines are shown on the machine only);
   - or it ends at once: `finished` with nothing to install, `finished` needing a person (for example choco items on Windows), or `failed`.
4. The details refresh every 5 s while the request is open.

**Cancel** works for a held draft (also offline) and for a request that is requested, planning or waiting for approval (the machine must be online). A running install can only be stopped by the person at the machine.

With an API token (scope `packages:request`):

```sh
curl -s -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" -d '{}' \
  https://<parent>:7780/api/v1/machines/<machine>/packages/options
curl -s -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -H "Idempotency-Key: $(uuidgen)" -d '{"packageGroups":["base"]}' \
  https://<parent>:7780/api/v1/machines/<machine>/packages/requests
```

A token's create answers 202 with state `held`: a draft that reaches no machine. Do not send `totpCode` from a token (400). Open the draft in the panel (the Packages tab names held requests) and press **Send** with a fresh code. A draft whose token was revoked or expired can no longer be sent (`request_final`, the draft shows `cancelled`, `token_revoked`); a draft not sent within 24 hours expires. A send the machine did not take (offline, busy, `not_delivered`, any refusal) leaves the draft `held`: send it again later, or cancel it. `GET .../packages/requests` and `.../requests/<id>` need `read`.

## 3. Approve on the child

On the child, in a normal terminal (not as root, not with sudo, not elevated):

```sh
envmgr packages pending            # list; --json for scripts
envmgr packages pending show <id>  # what the parent asked and the plan the agent stored
envmgr packages pending approve <id>
envmgr packages pending reject <id>
```

- `<id>` is the full id or at least its first 8 hex digits.
- `approve` plans again, prints `Package request from parent <label>, requested by <who> at <time>, according to the parent: ...` and `Nothing runs unless you answer yes here.`, then the same review as `envmgr packages install`, and asks `Install these now?` (default no). `y` runs exactly the shown steps; sudo asks in this terminal. `n` rejects the request. `q`, end of input or Ctrl-C at the question leave it waiting.
- The TUI's Requests tab (`a`, `x`) and the tray's `Package request from <parent>: review...` item (Windows) open the same commands; the tray's console stays open until Enter (`--pause`).
- After the run: `Recorded: <text>. The parent sees it when the agent reports.` Exit codes: 0 finished, 1 an install failed or nothing ran for a plan change, 2 refused before anything ran, 3 finished but something needs you, 130 interrupted.
- The agent (`envmgr agent run`) must be running for the parent to see the plan and the result. Without it, `approve` refuses: `the parent has not received this plan yet, so it cannot be approved`.

## 4. What each state means

| State (reason) | Meaning |
| --- | --- |
| `held` | a token's draft on the parent; nothing reached the machine; send it from the panel |
| `requested` | sent; the machine has not answered or reported yet. `unconfirmed`: the machine may have it; its next report settles it |
| `planning` | the machine is making the plan (read-only questions) |
| `awaiting_approval` | waiting for a person at the machine (`pending approve`); expires 24 h after it arrived |
| `running` | approved at the machine and installing |
| `finished` | done; `nothing_to_install`: everything was present; `needs_person`: some items need the person (manual, choco, root without sudo) |
| `failed` (`plan_timeout`, `plan_failed`, `plan_too_large`, `plan_interrupted`, `needs_review`, `check_failed`) | the plan could not be made or used |
| `failed` (`install_failed`, `interrupted`, `stopped_unknown`) | the approved run failed, was stopped, or its terminal was closed without a result |
| `rejected` | the person said no |
| `expired` | nobody approved it within 24 hours |
| `cancelled` (`by_parent`, `grant_removed`, `binding_changed`, `revoked`, `left`, `not_at_machine`, `token_revoked`) | cancelled from the panel, by removing the grant, by `join --force`, a revocation or `leave`; `not_at_machine`: the machine did not have it; `token_revoked`: a draft whose token is gone |
| `plan_changed` | the plan at approval differed from the one the parent saw; nothing ran. Install locally with the command it prints, or ask again |
| overdue | no news from the machine for 25 hours; it no longer blocks a new request on the parent |

## 5. What a refusal means

| Code | What to do |
| --- | --- |
| `not_granted` | step 1 on the machine |
| `read_only` | revoke and invite again without `--read-only`, join with `--force` and allow again |
| `privileged` | run the agent as the person, not as root or a LocalSystem service; on Windows with `v1.0.0-beta.16` or older, not elevated either |
| `request_open` | wait until the open request ends, or cancel it |
| `rate_limited` | 20 requests per machine (or 20 drafts per token) in 24 hours; wait |
| `planner_busy` | an earlier plan is still stopping; try again in a moment |
| `no_package_file`, `file_invalid`, `unknown_group`, `needs_review` | fix the package file on the machine (`envmgr packages plan` there shows why), or review it there |
| `unknown_package` | the name is not in the machine's built-in catalog (`envmgr packages search` there) |
| `plan_too_large` | ask for fewer groups or names; on options, the machine's package file has more than 100 groups, a group of more than 1000 items or more than 500 catalog names |
| `unknown_operation` | update envmgr on the machine |
| `offline` | start the machine's agent; nothing was sent |
| `not_delivered` | the machine did not take the request within 30 s; nothing was stored; try again. For a cancel: the cancel did not reach it, the request is unchanged there and can still be approved; cancel again |
| `timeout` | the machine may have the request (for a cancel: may have cancelled it); its state shows when it reports |
| `invalid_answer` | the machine sent an answer the parent refused; update envmgr there and read its agent log |
| `hub_unavailable` (503) | the parent could not read its state or token list; try again; read the parent's log if it stays |

## 6. Take it back

- On the child: `envmgr agent deny packages`. It removes the allowance and cancels the waiting requests (`grant_removed`). A running install is not stopped (Ctrl-C in its terminal stops it).
- In the panel: Grants tab, **Remove grant packages** with a TOTP code. It also cancels the held drafts and tries to cancel the open request. The Grants tab then shows how many held drafts it cancelled and what happened to the open request (`none`, `cancelled`, `running`, `not_reached`: the machine cancels it when it next connects and until then it can still be approved there, `unknown`); drafts that had already expired or whose token is gone are not counted. Allow it again only on the machine, with `envmgr agent allow packages`.
- `envmgr agent leave`, a revocation on the parent and `envmgr join --force` also end the waiting requests.

## Troubleshooting

- **The request stays `requested`.** The machine's agent is not running or cannot report. Check `envmgr agent status` and the agent log; the agent logs one line per packages job (`packages request=<8 hex> op=... ok=... state=... code=...`).
- **The approval ends `plan_changed` every time.** The agent sees another environment than your terminal (a scheduled task's `PATH`, another home). Run `envmgr agent run` in your own session, or install with the command it prints.
- **`another approval is running on this machine`.** Another `pending approve` holds `agent/package-run.lock`; finish it first.
- **`this machine's package request store is damaged; remove package-requests.json from the agent folder to start over`.** Removing the file loses the requests on the machine; the parent shows them overdue after 25 hours.
- **`this machine's parent binding (parent.json in the agent folder) cannot be read`** (or `is malformed`): nothing can be written; run `envmgr agent leave` and join again.
- **choco items end `needs_person`.** By design: requests never run elevated. Run `envmgr packages install` in an elevated terminal on that machine.
- **Try it safely** with temporary homes on one machine (`e2e-demo.md` for the parent and child set-up, separate `ENVMGR_HOME` values). Do not approve on a developer machine: approval runs real package managers. The Go tests use fakes only.
