# Secret references (gopass)

A profile variable can point at a gopass secret instead of holding a value. envmgr reads it at activation and never stores, caches or logs it. envmgr only **reads**: creating, editing and syncing secrets stay in gopass. Say "works with gopass"; it is not bundled. Measured gopass behaviour behind the design: `spike-gopass.md`. Step by step: `.claude/instructions/gopass-references.md`.

Code: `internal/profile` (`secret.go`, `profile_secrets.go`, `lock.go`), `internal/secrets` (provider; `probe.go`, `setup.go`; the environment rules in `environ.go`), `internal/proc` (the process tree, moved out of `internal/secrets` in phase 5), `internal/execpath` (finding gopass, the `NAME=value` helpers), `internal/secretcheck` (gopass and reference checks shared by the commands and the TUI), `internal/resolve`, `internal/shell` (`environ.go`, `secrets.go`), `commands/envmgr/secrets/{ref,status,check,setup,install}`, `internal/packages/gopassinstall` (the gopass install), `commands/envmgr/synccmd/hook.go` (hook budget), `internal/remote` (parent refusals). TUI: `tui.md`.

## Commands

- `envmgr secrets ref <profile> <VAR> <path> [--field name] [--accept-parent-values]` saves a reference and creates the profile if missing. Without `--field` the password (first line) is read; `--field password` means a field called `password`; an explicit empty `--field ""` is refused. It never decrypts. If the path is not in `gopass ls --flat`, or cannot be checked, it warns and saves anyway (a path with `\` also gets the hint that gopass paths use `/`). Every stderr line quotes the path the same way (Go `%q`).
- On a profile **written from another machine** (below) it refuses unless `--accept-parent-values`.
- It is not `set --gopass`: `set` stops reading flags after the profile name so that values like `--x` work.
- A variable is a literal or a reference, never both (names differing only by case count as one). `set` over a reference and `secrets ref` over a literal or reference replace it, also when the names differ only by case, and stderr names the exact variable removed (`profile.SameVariable`). Two literals differing only by case are still allowed (distinct on Unix; refused at activation on Windows, `profiles.md`). `unset` removes either, exact name only.
- `profile show` prints `NAME -> gopass path [field x]`, also with `--reveal`, and never runs gopass.
- `use`, `run`, `follow`, `sync` and TUI activation read the references. `use --only hosts` does not. `run` puts the values only in the child's environment.

`envmgr secrets status|check|setup` write everything to **stderr** (lines start with `envmgr: `); stdout stays empty, so piping one into `eval` does nothing. Exit 0 when all is fine, 1 otherwise. gopass is looked up in the clean environment (below). Names, paths and gopass messages are printed escaped (`commands/envmgr/secrets/internal/out`: control and format characters as `\n`, `\x1b` or a `\u` code).

- `secrets status`: the gopass found (version and path), the store (`store: ready, N secrets`), the number of references and of profiles holding them, and how many profiles cannot be read. Runs only `gopass --version` and `gopass ls --flat`: never decrypts, never prompts. For any state but ready it prints one hint (`secretcheck.Hint`): not installed, `unknown version` (the version could not be parsed: maybe the unrelated Debian/Ubuntu tool), `too old`, `no store` (run `gopass setup` or `gopass clone <url>`), `failed` (with the sanitised reason; a timeout says gpg-agent may be waiting on another prompt). Exit 1 unless gopass is ready and the profiles can be listed.
- `secrets check [profile...]`: one line per reference, `PROFILE VAR gopass "path" [field "f"]: listed` or `MISSING: ...`, then one line per profile that cannot be read (bad JSON, an invalid reference, a marker without references), then a summary. No names = every profile; an unknown name is an error (`see "envmgr list"`). When gopass is not ready, references show `not checked`. `--decrypt` also reads each listed reference and throws the value away (`listed, readable` / `listed, UNREADABLE: <reason>`); it may prompt when stdin is a terminal (same rule as `use`), `--no-prompt` never lets it (and is refused without `--decrypt`). After a never-prompt failure that a prompt could fix it adds `a passphrase prompt may help: ...`. Ctrl-C stops the check and gopass (`the check was stopped before it finished`). Exit 0 only when gopass is ready, every profile can be read and every reference is listed (and readable with `--decrypt`).
- `secrets setup [--clone <url>]`: hands the terminal to `gopass setup` or `gopass clone <url>`, with gopass's stdout and stderr on envmgr's stderr. Checked in this order, nothing run on refusal: the clone URL (`secrets.SetupCommand`/`checkCloneURL`: refused when empty or only white space, starting or ending with white space, starting with `-`, holding control, format or line/paragraph separator characters, using a git remote helper `<name>::` such as `ext::`, or holding white space inside; plain spaces are allowed only in a local path: absolute, or `./`, `../`, and on Windows `.\`, `..\`; the message never repeats the URL), gopass found (else the not-installed hint), stdin and stderr are terminals, and the store state: an existing store is refused (`gopass already has a store; manage it with gopass`), any state but `no store` is refused with the hint. It says envmgr does not copy or upload your private key. Ctrl-C goes to gopass; envmgr waits for it. The setup environment is the clean one minus `GOPASS_DEBUG*` and profiling variables, without the never-prompt settings or a time limit (the user is typing). The URL is never printed or stored by envmgr; it is visible in gopass's process arguments.

## Installing gopass (`envmgr secrets install`, phase 5)

```
envmgr secrets install [--plan] [--yes] [--no-gpg] [--via manager] [--accept-agreements]
    [--accept-repo-keys] [--allow-elevated] [--expect-plan id]
```

- Selection: `gopass`, `git`, and `gnupg` when no `gpg` is found (`--no-gpg` skips it, for age users; not selected when brew installs gopass, since brew's gopass depends on gnupg). Parts already present are skipped.
- One installer: `internal/packages/gopassinstall` runs a fixed request through the packages service and the install engine (`packages.md`, "Install"), with `Request{BuiltinOnly, IgnoreFile}`: always the built-in catalog, no package file read, no `--catalog`. So the review rules of package files do not apply and `--expect-plan` works. Managers come in the default order; `--via` picks one (no fallback).
- **Debian, Ubuntu and derivatives never use apt for gopass** (the distro package named `gopass` is an unrelated tool). The catalog has no apt source, the deny list refuses `apt: gopass`, and `gopassinstall` refuses again any plan that would use apt for it anywhere, or dnf outside Fedora (the RHEL family has no gopass package). There nix or Homebrew is offered when one is installed; else the gopass setup instructions are shown, never run. git may still be installed with apt there (apt's preflight is proven): with sudo and an answer of yes, git installs and gopass stays manual (exit 3); a "no" installs nothing (exit 0); without apt's package lists git fails and nothing is installed (exit 1), and the failure's hint names `--refresh`, which `secrets install` does not have (`packages.md`, "Still open").
- **GnuPG is shown as manual**: it has no confirmed catalog id (settlement S9), so envmgr prints that you install it yourself; nothing is guessed.
- Other systems (from the spike, none tested): Windows winget, else scoop, else choco (choco only from an elevated terminal); macOS brew; Fedora dnf; Arch pacman.
- An unrelated `gopass` on `PATH` (its version does not parse) does not count as installed. A gopass that is too old or could not be checked still counts as present (envmgr never upgrades) and a warning says so.
- Before planning it runs gopass once (`secretcheck.Status`, never prompts) and the managers' read-only queries. After a run that installed something it checks gopass again and says what is left: open a new terminal (always on Windows, or gopass not on `PATH` yet), another gopass still found first, or set up a store with `envmgr secrets setup`. That never changes the exit code, with one exception: when a manager reports gopass installed but the check before planning did not find it on this `PATH` (and it is still not found after the run), the command prints `gopass is installed by <manager>, but not found on this PATH...: envmgr secrets status` (in the plan before the question, in `--plan`, and after the run or in the nothing-to-run summary) and exits 3 instead of 0, whether or not other parts had commands. A failed (1) or interrupted (130) run keeps its code; `--plan` still exits 0; "no" at the question is still 0. The text is shared with the setup wizard (`gopassinstall.OffPathText`).
- Everything, the managers' output and the `--plan` plan and id included, goes to **stderr**; stdout stays empty. Without `--yes` or `--plan` it needs a terminal (also with `--expect-plan`, which replaces only envmgr's question). In an elevated Windows terminal winget and scoop run only after an extra question or with `--allow-elevated`. There is no `--ask` or `--refresh`.
- Exit codes: 0 installed or present (also "no" at the question), 1 something failed, 2 refused before anything ran (bad flags, no terminal, `sudo envmgr`, the install lock, `--expect-plan` not matching, a plan that breaks the gopass rules), 3 something needs you (manual parts such as gnupg, gopass on Debian and Ubuntu, agreements or repository keys not accepted, an elevated or normal terminal needed, gopass installed by a manager but not found on this `PATH`), 130 interrupted.
- It installs only. Store setup stays `envmgr secrets setup`; keys are never copied; envmgr only reads secrets.
- The wizard's secrets step offers the same install when gopass is not installed (attended only; `setup.md`), and the TUI's Secrets tab has the `i` key (`tui.md`).

## Process control (`internal/proc`)

The process tree that kills gopass and what it started on a time limit or a cancel moved from `internal/secrets/proc_{unix,windows}.go` to `internal/proc` (`NewTree`, `Track`, `Kill`, `Release`). Nothing else changed for secret reads: `internal/secrets/command.go` keeps its own run loop and time limits and does not use `proc.Runner.Attach` (installers only, never killed). Kept as before: killing the whole tree on cancel (Unix: the process group for detached runs, only gopass itself for attached ones; Windows: the job, without kill-on-close), the hidden window or own session, and the configurable wait delay.

## File format and older versions

`"secrets": {"API_KEY": {"provider": "gopass", "path": "work/api/dev", "field": ""}}`. A profile written from another machine also holds `"remoteWritten": true` (omitted when false, so other files are byte-identical to before).

Versions without references ignore unknown JSON fields, so they would activate such a profile **without** the secret, leaving whatever the shell had. To stop that, a file with references also holds `"vars": {"!requires-secrets": ""}`, which old versions reject as an invalid variable name. New code adds it on save and strips it on load. A marker without references, or with a value, is refused (damaged file). This protects reads only: an **old running agent** can still overwrite (`put`) or delete such a file, losing references (never revealing a secret). Restart a running agent after updating.

## Store lock

All writes, and remote mutations, take `<ENVMGR_HOME>/profiles.lock`. Use `Store.WithLock` and the `profile.Locked` methods for any read-modify-write; calling a `Store` write method inside it waits for its own lock. `Profile.Resolved` returns a copy holding values that `Save` refuses.

A lock older than 30 s (mtime) is taken for a dead holder's and broken. A live holder refreshes the mtime every 10 s (heartbeat), and every write (`Locked.Save` before each rename attempt, `Locked.Delete`) first checks that the lock file still holds its token, failing with `ErrLocked` otherwise: a holder paused past 30 s (sleep, VM pause, debugger) whose lock was broken never writes over the next holder's changes. Remaining window: a pause of more than 30 s exactly between that check and the rename/remove (microseconds); a Windows retry pause (below) re-checks first. Readers take no lock. On Windows a reader holds the file open without `FILE_SHARE_DELETE`, so `Save` retries a rename failing with access denied / sharing violation for up to about 0.5 s.

## Resolving

Order: config-server variables, then local literals and references (both override; a remote name matching a reference in any case is dropped). References are read only after the remote fetch succeeded. The offline cache holds remote variables only. All or nothing: on failure nothing is printed on stdout. The context bounds everything, the API key lookup included (`configsrc.FindKeyContext`; a lookup that ignores contexts is abandoned in a goroutine, `configsrc.AwaitKey`). With a deadline (the hook), the config-server part (key lookup and fetch) gets at most half of the time left, so a fall back to the offline cache still leaves time for gopass, and the secrets read gets the rest as its batch budget (running out is `secrets.ErrBatchBudget`). A context that ended during the fetch fails even if the cache could have answered.

**Clean environment** (`shell.CleanEnviron`): gopass starts from the environment with the active envmgr profile undone, and is looked up in that environment's `PATH` (`internal/execpath`: absolute entries only, so never the current directory; on Windows only `.com`/`.exe`, never a `.cmd` or `.bat`). A profile, possibly written by a parent, must not choose which gopass or store is used (`PATH`, `GNUPGHOME`, `GOPASS_HOMEDIR`).

**Provider** (`secrets.Gopass`, gopass >= 1.17.0): version check, one `ls --flat` (each path must be an exact line: tells "missing" from "cannot decrypt" and blocks folder listings), then `show --nosync --nofuzzysearch --alsoclip=false [-o] -- path [field]` per distinct reference, sequentially. Removes `GOPASS_DEBUG*` and profiling variables (they can log secrets) and turns off autosync, autoclip, fuzzy search, notices and reminders. Values with NUL, or a newline in a password read, are refused.

**Errors.** A failed `show` becomes a fixed envmgr message chosen from what gopass printed (locked or needs a passphrase, no such field, no password line, entry gone, unknown; `internal/secrets/classify.go`). Its stderr is **never quoted**: it can hold part of the entry. `--version` and `ls` failures keep a short sanitised line. All references missing from `ls --flat` are reported in one error. The provider names no envmgr command: `use`, `run` and `follow` add "run `<their command>` in a terminal" only when a prompt could help (`secrets.PromptMayHelp`), the hook names only `envmgr follow`, and the TUI offers `envmgr use` and `envmgr secrets check <p> --decrypt` only in that case. The GnuPG message patterns were not checked against a real gpg.

| Caller | Mode |
| --- | --- |
| `use`, `run`, `follow` with a terminal on stdin (Git Bash/mintty pty included) | interactive, 120 s per read |
| the same without a terminal | never prompt |
| `sync` (prompt hook), TUI activation, TUI Secrets tab tests | always never prompt |
| `secrets check --decrypt` | like `use`; `--no-prompt` forces never prompt |

Never prompt: `--pinentry-mode=error` for GPG, a random wrong `GOPASS_AGE_PASSWORD` for age (unless the user set one), 10 s per command and 15 s per batch (a caller can only lower the batch limit, `Options.BatchLimit`; the hook does). About 0.6 s per age reference without an age agent. A timeout kills the process tree (Windows job object without kill-on-close, so a gpg-agent or age agent started by a good read survives; Unix process group). On Unix, Ctrl-C, SIGTERM and SIGHUP during a read cancel it and kill gopass's session (envmgr then exits 1); the previous signal handling is restored afterwards. The tray never resolves profiles.

**cmd** cannot activate a profile with references (`use`, `follow`, `sync`, TUI): cmd activation goes through a temp `.cmd` file that would hold the values. Use `run` or PowerShell.

## Prompt hook budget (`envmgr sync`)

"Never blocks" means: never waits for input, never holds a prompt longer than a short fixed budget, tries only once per selection change, says what it is doing, and can be switched off. A hook that applies secrets cannot be free of waiting. All of it is in the binary (`commands/envmgr/synccmd/hook.go`), so installed hooks need no reinstall. `follow` is unchanged: no budget, may prompt.

| Setting (environment) | Effect |
| --- | --- |
| `ENVMGR_HOOK_TIMEOUT` | Budget for reading secrets, the config-server fetch and its API key lookup together. Go duration, default `5s`. Below `1s` it is `1s`, above `15s` it is `15s`; a value that is not a positive duration uses `5s`. Each case prints one `envmgr: warning:` line |
| `ENVMGR_HOOK_RESOLVE=off` | (also `0`, `false`, `no`; empty, `on`, `1`, `true`, `yes` mean on; anything else warns and means on) The hook never resolves: a selected profile with references or a config-server source is reported as not applied at once, with no gopass, config server or key store touched. Other profiles apply as before |

Both use the reserved `ENVMGR_` prefix, so no profile (one a parent wrote included) can set them.

- **Watchdog** (the actual guarantee): the resolve runs in a goroutine. At budget + 500 ms the hook cancels it, waits up to 300 ms for gopass's process tree to be killed, and gives up, whatever the work is doing (a key store or a network share that ignores cancelling is abandoned and ends with the process). Only the main goroutine writes stdout, and only for a result that came in time, so a late result never prints code; stderr writes of an abandoned goroutine are dropped. A killed gopass's pipes are read for 500 ms more.
- **Progress:** a resolve still running after 1 s prints one stderr line: `envmgr: reading profile "prod" for this shell (never prompts, gives up after 5s; Ctrl-C skips)`.
- **Ctrl-C** (and SIGTERM, SIGHUP on Unix) cancels the read; after up to 300 ms the hook gives up with the reason `interrupted`.
- **Once per selection change:** the hook script records the selection file's state before it runs `sync`, so a failure is not retried at the next prompt. A new shell syncs once on its first prompt, so each new terminal can wait up to the budget once. To retry: `envmgr follow` in that shell (may prompt), or `envmgr select <profile>` again or the tray's `Retry in open shells` for every following shell (both write a new `updatedAt`). `envmgr current` reports the mismatch (`profiles.md`).
- **Failure:** nothing on stdout, exit 1, and the shell keeps what it had, possibly the previous profile (it is not deactivated). One stderr line:

  ```
  envmgr: profile "prod" NOT applied (gave up after 5s: ...); this shell still has "dev". Run: envmgr follow --shell powershell | Invoke-Expression
  ```

  `this shell has no envmgr profile active` when there is none; `the selected profile` when the watchdog fired before the name was known. The reason is `gave up after <budget>: <what timed out>` (or `reading it did not finish in time` from the watchdog), `interrupted`, `the hook reads no secrets and no config server: ENVMGR_HOOK_RESOLVE=off`, the secrets error, the config-server error, or why the selected profile's file cannot be read (damaged JSON, an invalid entry; control and format characters escaped, always `Fix it, then run:`; only when the shell would activate it: a pinned shell or one that already has it keeps the plain error). The prefix is `Run:` when following again may work as it is (a prompt, more time, the server back) and `Fix it, then run:` when something must change first (a missing field or entry, a missing API key, a wrong app name). The provider names no envmgr command; this message names only `envmgr follow` (using `use` would pin the shell).
- The cmd refusal still comes before any read.

## Parents

A parent gets no access to a profile with references (`remote.md`, "Secret references").

### Profiles written from another machine (owner decision: "refuse unless accepted")

Attack order closed here: a parent first writes a profile with its own `API_URL`, `HTTPS_PROXY`, `NODE_OPTIONS` or hosts entry; the user later adds a reference to it; activation then sends the secret to the parent's address, and the parent is locked out so its values stay. The same with a profile a parent machine **pulls** from a hostile child.

- `Profile.RemoteWritten` (`"remoteWritten"`) is set by every successful parent `put`, `set` and `unset` on a child (including profiles they create) and by `parent pull` on the parent machine. `put` builds the profile on the child, so a job cannot choose or clear it (unknown keys are dropped); a child's answer is ignored (`parent/ops.go` `childProfile`), and the child strips the flag from its `get` answer, so it does not travel (an older hub's strict decoder would refuse it; a new hub accepts it).
- Local edits (`set`, `unset`, `profile hosts`, TUI, `profile add --from-config`) keep it: remote values may remain. Deleting the profile removes it.
- Enforced in the **store**: `Locked.Save` refuses a profile that is both marked and has references, and `SetSecret` (Store and Locked) fails with `*profile.RemoteWrittenError` (`errors.Is(err, profile.ErrRemoteWritten)`), nothing saved. `SetSecretAccepted` adds the reference and clears the mark; from then on the profile is local, and the parent is refused on it anyway (it has references).
- `secrets ref` without the flag exits non-zero, saves nothing and prints why, the variable **names** (values masked), the hosts entries in full, the config-server source (or none), the warning that proxies, URLs, `PATH` or `NODE_OPTIONS` can send a secret elsewhere, and how to review (`envmgr profile show <p> --reveal`) before rerunning with `--accept-parent-values`. With the flag it prints the same list, saves and says the profile is now local. The check and the write share one store lock. The flag on an unmarked profile changes nothing.
- `profile show` prints a stderr note for a marked profile.
- `parent push` of a profile whose local copy is marked: the child marks its copy anyway (every `put` marks), so nothing extra. `profile add --from-config` points at a server the user chose (trusted, see Limits), not a remote-chosen value.

## Limits

- Protects secrets **on disk** only. After `use` the value is in the shell's environment, readable by every program started from it; `run` narrows that to one command.
- PowerShell script block logging or transcription may record activation code, values included (not checked).
- A config server used by the same profile can set a URL that receives a local secret: it is trusted.
- Profile files reveal secret names (paths).
- A parent with `--allow-hosts` can point the host receiving a secret elsewhere (for hosts groups of profiles without references). HTTPS certificate checks protect against it; plain HTTP does not.
- Profiles a parent wrote (or that were pulled) **before** `remoteWritten` existed carry no mark, and an envmgr older than it drops the mark when it saves the file. Review such profiles before adding references.
- Interactive age without `age.agent-enabled` asks for the passphrase once per distinct reference.
- `envmgr run` gives the child the current environment plus the profile (an already active profile is not undone).
- The clean environment can only undo a profile activated with `use`, `follow`, `sync` or the TUI, which record what they changed. In a shell started by `envmgr run <profile> -- <shell>` nothing is recorded, so that profile's `PATH` (a network path counts as absolute), `GOPASS_*` and `GNUPGHOME` choose the gopass and store used by a later activation inside it. Do not activate a profile with references inside a `run` shell of a profile you did not write, a parent's in particular.
- The hook's watchdog frees the prompt, but a key-store lookup it abandoned keeps running until the process ends, and an OS unlock dialog (Linux Secret Service, macOS Keychain) opened by it may stay open (not checked). A tree kill keeps a gpg-agent that was already running but also ends one started by the killed call, which loses its cache.
- The 5 s default was not timed on real machines with several references (or a cold `gopass --version` on Windows with antivirus); `ENVMGR_HOOK_TIMEOUT` and `follow` are the way out.
- Linux and macOS: an interactive read that times out kills gopass only, not what it started (killing the terminal's group would kill envmgr too).
- Windows: a process gopass starts before envmgr assigns it to the job would escape a timeout kill.
- Not verified (phase 2 manual checklist, `.claude/plans/phase-2-gopass-tui.md` section 6): real pinentry windows (`follow`, `check --decrypt`) and real GnuPG error texts; a real Windows console with the hook (progress line, Ctrl-C, no flashing window); Ctrl-C in a real bash or zsh prompt; `secrets setup` and the TUI hand-off with a real gopass; a locked Linux Secret Service or macOS Keychain; fish and macOS hook behaviour.
- On Debian and Ubuntu the distro package `gopass` is an unrelated tool; `secrets install` never installs it.
- `secrets install` ran against real systems only in CI and local containers. On 2026-11-30 the GitHub workflow passed `gopass-dnf`, `gopass-pacman`, `gopass-nix`, `gopass-brew`, `gopass-choco` and `gopass-scoop` (each installs gopass and runs the sandboxed real-gopass test against it, with `--no-gpg`) and `gopass-debian` and `gopass-ubuntu` (gopass is not installed with apt). Its Go tests use fakes. No person has run it on their own machine (`packages.md`, "What has run").

## Tests

`internal/secrets` runs against a fake gopass (`testdata/fakegopass`): exact argv and environment, errors, no value in any error, process-tree kills. Other packages drive it through `internal/resolve/resolvetest`. Always give tests a controlled `PATH`: a developer's real gopass must not be reachable. A test against a **real** gopass (age backend, sandboxed) runs only with `ENVMGR_TEST_GOPASS=1`; CI runs it on Linux, Windows and macOS.
- The gated real-gopass test lives in `internal/secrets/realgopass` (`ENVMGR_TEST_GOPASS=1`; `ENVMGR_TEST_GOPASS_KEEP=1` keeps the sandbox); CI installs a pinned gopass with `scripts/ci/install-gopass.sh` on three OSes.
- `resolvetest` script rules beyond args/stdout/stderr/exit: `sleep_ms` delays the exit after the output (`Rule.Hang()` = 60 s, for "the caller must give up first"); `grandchild` starts a process before answering, `detached` (no inherited pipes) or `hold-pipes` (inherits stdout and stderr, so a kill of gopass alone would leave the pipes open), living `grandchild_seconds` with its pid written to `pid_file` (`Rule.WithGrandchild(mode, pidFile)` = 60 s). Every recorded `Call` has the `PID` of that run. Helpers: `Alive`, `WaitGone`, `ReadPID` (kills the found pid at test end), `Kill`, `Script.AllGone` (every recorded run has ended).
- Hook budget: `commands/envmgr/synccmd/sync_budget_test.go` (hanging gopass, config server and key lookup, a provider that ignores its context, progress line only when slow, settings and clamping, `ENVMGR_HOOK_RESOLVE=off` reads nothing, `follow` has no budget), `sync_signal_unix_test.go` (Ctrl-C), `internal/resolve/budget_test.go`, `internal/configsrc/keys_context_test.go` and `sanitize_test.go`, `internal/hook/roundtrip_budget_test.go` (real bash and PowerShell prompts with a hanging fake gopass get the prompt back within budget + 1 s, and the next prompt starts no process), `commands/envmgr/current/current_test.go`, `internal/tray/perform_test.go` (every menu action on a secret profile starts no gopass; this covers `Perform`, not the Windows click handler).
- Checks: `internal/secretcheck` (every state, cancel, clean environment, `References` runs no gopass; `integration_test.go` drives the real provider against the fake), `commands/envmgr/secrets/{status,check,setup}`. The gated real-gopass test also covers `Probe` and `Verify`.
- Remote-written profiles: `internal/profile/remote_written_test.go`, `internal/remote/remote_written_test.go`, `commands/envmgr/secrets/ref/ref_remote_test.go`, `commands/envmgr/parent/pull_remote_written_test.go`.
