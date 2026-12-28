# Control a child's dotfiles from the parent (admin panel phase E)

How to let a parent check, pull, plan, link and unlink a child's dotfiles repository, how to read each refusal, and how to take the grant back. This is admin panel phase E, merged through pull request 36, first released in `v1.0.0-beta.12`. What exists and why: `.claude/docs/dotfiles.md` ("Remote control"), `.claude/docs/remote.md` ("Remote dotfiles") and `.claude/docs/admin-panel.md` ("Dotfiles (phase E)").

## Before you start

- The child is joined to the parent (`connect-a-child.md`) with the read-write role. A read-only child can only be checked.
- The child has a dotfiles repository registered with `envmgr dotfiles clone` or `register` (`dotfiles.md`). A parent can never clone or register one.
- Both machines run an envmgr with phase E. The panel tells you to update envmgr on a machine that reports an older version than `MIN_DOTFILES_VERSION`.
- The child's agent runs as the user whose home holds the dotfiles: not as root and not elevated (a Windows service running as LocalSystem counts as elevated). Such an agent refuses every dotfiles job (`privileged`). A Windows service under a normal user account is not detected and takes the jobs for that account's home. On Linux and macOS an agent that edits the hosts file needs root, so one machine cannot have both. On Windows (after `v1.0.0-beta.16`) it can: an agent started as administrator does everything but the hosts file with normal rights, and links then need Developer Mode.
- For a link you need a panel session and your TOTP app. Status, plan, pull and unlink also work with an API token that has `dotfiles:write` (`admin-tokens-webhooks.md`).

## 1. Allow it on the child

On the child, as your own user, in a terminal:

```sh
envmgr agent allow dotfiles
```

- It shows the parent, the name it gives this machine and the role, then what the parent may do, and asks. The default is no; there is no `--yes`.
- Do not run it with `sudo` or `sudo -E`: as root it rewrites `agent/parent.json` as owned by root, and your own agent can then no longer read it.
- On yes it tells the parent first and records the allowance only after the parent accepted it. `Allowed: parent "<label>" may now control the dotfiles of this machine (since <time>).` means both sides have it. A running `envmgr agent run` uses it from its next job; no restart is needed.
- `Not allowed; nothing was sent or changed.` means you answered no.
- Errors, each with nothing recorded on the child. These print as they are:
  - `the parent runs an older envmgr; update it first`: update the parent.
  - `another envmgr is changing this machine's parent binding; try again`: another `allow`, `deny`, `join` or `leave` is running.
  - `the parent binding changed meanwhile; run allow again`: a `join --force` or `leave` happened in between.
  - `the parent refused: too many allowance changes; try again in a minute`: past the parent's limit of allowance changes (4 at once, then one every 15 s). Wait and run it again. Every 429 of the parent reads this way, also its lockout of an address after failed credentials (a shared NAT, or a stale credential); the wait is the same.
- Any other error, such as a network error or a text the parent sent, prints wrapped: `could not allow it: <text>; the allowance was not recorded on this machine`, where a parent's text ends with its HTTP status. For example `could not allow it: the parent cannot record the change right now; try again later (HTTP 503); ...`: the parent could not write its state; run it again.
- `envmgr agent status` lists the allowance on the `allowed:` line.

## 2. Use it from the panel

Open the machine in the panel, tab Dotfiles.

1. **Check status** shows each entry's state and the repository: branch, commit, upstream with ahead and behind as of the last fetch (no fetch runs), local changes.
2. **Pull** runs `git pull --ff-only` from the configured upstream, hardened (no hooks, no fsmonitor, no submodules, no password prompt). It never links. In link mode every linked file shows the pulled content as soon as the pull ends.
3. **Show plan / Link** shows what a link would do, in link or copy mode, with what would be moved aside. An entry marked as needing approval has a sensitive destination (`~/.zshrc`, `~/.ssh`, `~/.gitconfig`...) nobody approved on that machine: the link leaves it alone until someone there runs `envmgr dotfiles link`. Link applies exactly that plan after a TOTP re-check. A link the parent refuses at once (unknown machine, not granted, read-only, offline) does not use up your code; a machine busy with another dotfiles job does (wait for the next code). When anything changed in between, nothing is written and the dialog shows the new plan; review it and link again. A plan too large to link (`plan_too_large`) gets no plan id.
4. **Unlink** first shows a dry run. The real unlink removes only what envmgr made and puts backups back; copies and files you changed are kept (`envmgr dotfiles unlink --force` on the machine removes copies).

With an API token, the same routes: `POST /api/v1/machines/<machine>/dotfiles/status`, `/plan` (`{"mode":"link"}` or `"copy"`), `/pull` (`{}`), `/unlink` (`{"dryRun":true}`, then `false`). `/link` (`{"planId","mode","totpCode"}`) needs a session.

After a pull, link or unlink the tab reloads the machine for up to 45 s until the child's new inventory arrives. If a reload fails, the page keeps what it showed, with a warning and a Retry button.

## 3. What a refusal means

| Code | Meaning | What to do |
| --- | --- | --- |
| `not_granted` | the child does not allow dotfiles control | step 1 on the child |
| `read_only` | the binding is read-only: only status works | revoke and invite again without `--read-only`, then join with `--force` and allow again |
| `privileged` | the agent runs as root or elevated (a Windows service as LocalSystem counts) | run the agent as the user instead; on Windows with `v1.0.0-beta.16` or older, update envmgr there and run `envmgr agent start` |
| `offline` | the machine has no open connection; nothing was sent | start its agent |
| `busy` | a dotfiles job is running there, or its job queue is full | wait and try again |
| `locked` | another dotfiles change runs there (a local `link` or `unlink`, or an `allow` that did not finish), or the machine could not read its `parent.json` (see the agent log) | wait and try again; if it stays, read the agent log on the machine |
| `no_repository` | no repository is registered there | `envmgr dotfiles clone` or `register` on the machine |
| `repo_refused` | the registered folder breaks a safety rule | register another folder there |
| `manifest_invalid` | `.dotfiles.config.json` is missing or invalid | fix it in the repository |
| `plan_too_large` | more than 500 entries, or an answer too large | split the manifest, or use the machine itself |
| `plan_changed` | link: the plan changed since it was shown; nothing written | review the new plan, link again |
| `repo_dirty` | pull: tracked files have local changes | commit or discard them on the machine |
| `not_git`, `no_upstream` | pull: not a git work tree, or the branch has no upstream | set one up on the machine |
| `git_missing` | git is not installed there | install git there |
| `remote_refused` | a remote uses a remote helper or its own upload-pack program | pull by hand on the machine if you trust it |
| `hooks_dir_not_empty` | envmgr's empty hooks folder (`<ENVMGR_HOME>/dotfiles/no-hooks`) cannot be used | empty it, or fix its permissions or links, on the machine |
| `git_failed`, `git_timeout` | git failed or did not finish (also a hook in git's configuration that git cannot skip); a `git_timeout` pull may still have completed | read the agent log on the machine (`dotfiles git:` lines); Check status before you pull again |
| `stopped` | the machine's time limit was hit or its agent stopped; for link and unlink part may be done; for a pull it can also mean the pull ran but its state could not be read afterwards (the agent log says which) | Check status, then run it again |
| `not_delivered` | the machine did not take the job within 30 s; nothing was changed | try again |
| `timeout` | the machine took the job and did not answer in time; it may still have happened | Check status before you retry |
| `unknown_operation` | the machine runs an older envmgr | update envmgr there |
| `invalid_answer` | the machine's answer failed the parent's check | read the agent log on the machine |
| `failed` | the operation failed on the machine without a code the parent knows | read the agent log on the machine |

The child's agent log has one line per job: `parent op=<op> plan=<12 hex or -> mode=<mode or -> changed=N failed=N code=<code or -> ok=<true|false>`.

## 4. Take it back

- On the child: `envmgr agent deny dotfiles`. The allowance is removed on the machine first, so the next job is refused even if the parent cannot be reached; then the parent is told. `Could not tell the parent (...)` is fine: the parent drops its copy at the first job the machine refuses.
- On the panel: Grants tab, `Remove grant dotfiles`, with a TOTP code. The parent refuses at once; the child deletes its allowance at its next check-in (on connect, and at least every 10 minutes).
- `envmgr agent leave` drops the allowance with the binding. A new `join` starts without it.
- Only `envmgr agent allow dotfiles` on the child gives it back.

## Try it safely

Use two temporary homes on one machine as `connect-a-child.md`, "Two homes on one machine", shows, plus a throwaway dotfiles repository and a temporary `HOME` for the child, so no real file of yours is linked or moved. Never point a test at your real home or your own dotfiles repository.
