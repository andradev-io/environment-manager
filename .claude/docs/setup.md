# Setup wizard (`envmgr setup`)

`envmgr setup` sets up a machine with what envmgr already does: check the machine, clone or register the dotfiles repository, link its files and add the prompt hook. It is the first stage of `.claude/plans/phase-3-setup-wizard.md` (section 11.1). How to run and test it: `.claude/instructions/setup-wizard.md`.

Every run detects the real state again. Nothing is remembered between runs (no progress file, skips are not kept), and a step that is already done is left alone, so a second run changes nothing. Steps call the same functions as the commands (`dotfiles.Service`, `hook.Inspect`/`ApplyChange`, `secretcheck.Check`, `configsrc.FindKeyContext`); no step runs a cobra command or a child `envmgr`.

## Steps

In run order (the registry sorts by `After`, ties keep this order):

| Step | What it does now |
|---|---|
| `check` | Reports OS, arch, distro, WSL, elevated or root, `git --version`, whether `envmgr` on `PATH` is this binary, `ENVMGR_HOME` (where, and whether it can be written, judged by permissions; on Windows `write access not checked`), symlink rights (Windows: a probe in a new temp folder, removed after), shells found, the Windows PowerShell execution policy (read only), and a binary running from the temp folder or Go's build cache (`go run`), which blocks the hook step. Has no operation; its fixes appear under `by hand` in the summary without changing the exit code. |
| `dotfiles` | Registers a folder or clones a repository (then registers it). Never deletes a folder, never pulls on its own. |
| `secrets` | **Status only.** Runs `secretcheck.Check` (no decryption, no prompt) and reports gopass and every reference, with the command to run. Asks nothing, writes nothing. |
| `link` | Links (or copies) the manifest entries through `Service.Link`. |
| `profiles` | **Status only.** Lists each profile (variables, references, hosts entries, config-server source, whether an API key is found within 3 s, written by a parent) and the `use` line for this shell. Creates nothing, stores no key. |
| `hook` | Adds the prompt hook to shell profile files (`hook.Inspect`, `hook.ApplyChange`: re-read before writing, one-time backup `<file>.envmgr-hook-bak-<time>`). |

`packages` is a declared id with no step (phase 5): `--step packages` is refused with exit 2 (`step "packages" is not available in this version of envmgr`).

Step details that are easy to miss:

- **dotfiles states.** Not registered: to do (a menu: register a checkout found at the default folder, clone, use a folder, skip). Registered and loads: done. Registered folder gone: partial (clone again from the saved source, or use another folder). Manifest does not load: partial, the fix is in the repository (the hint names the JSON line, or says to add a `links` section). `dotfiles.json` unreadable: unknown, never overwritten. With `--dotfiles`: a finished clone of that source at the destination is registered instead of cloned again; a non-empty destination, an unfinished clone (a `.git` without a commit) or a checkout of another repository is blocked (`envmgr never deletes it`). `--dotfiles` while another repository is registered: needs a person. A clone source in git's remote-helper form (`fd::17`, `ext::`, any `<name>::`) and a clone or register folder that `Service.CheckRepoDir` refuses are blocked already in `Detect`, so in `--plan` and the preview. On WSL a repository under `/mnt/` gets a note.
- **`--step dotfiles` on a done step** (attended only, not under `--yes` or `--plan`): a menu offers `pull` (`git pull --ff-only`, links untouched: `--step link` updates them), clone another repository, register another folder, or keep it (already done). The operation checks at `Run` that the registration is still the one it previewed.
- **link states.** Done when every entry is `ok`, `copied` or `skipped`; a `copied` entry is not compared with its source (the summary says `copies are not updated by this check`). Partial: `missing`, `conflict`, `wrong-link`, `interrupted`. `src-missing` and `refused` entries are listed for a person (fix the manifest). No repository: not needed; `--link` with no repository and no `--dotfiles`: blocked. Without symlink rights the attended run offers copy instead or "I will turn on Developer Mode (check again)" (three tries); it never switches mode silently. Every backup is listed (`Moves aside:`) and the confirmation says how many.
- **hook states.** Per file: `installed`, a line of the user's that already runs the hook (`manual`, left alone, no second block), `no envmgr block` (appended), `does not exist` (created), `stale` (replaced), and `damaged`, `unsupported encoding`, `unreadable` or not writable (nothing written, the manual line is shown). With `--hook` the step is done when every required file of those shells is current or manual; without it, when at least one shell is installed and none is stale or damaged. Windows PowerShell has two files (5.1 and 7); one of two is partial. A profile file inside the registered dotfiles repository (linked from it, or behind a linked folder) is skipped by default: attended runs offer skip or write anyway, `--yes` lists it for a person. On Windows `cmd` is listed as having no hook; on macOS a note says login shells read `~/.bash_profile`. After a write the summary says `new shell needed`, with the reload line (`. $PROFILE`, `source ~/.bashrc`...); envmgr cannot tell whether a running shell already loads the hook.

## Flags

| Flag | Meaning |
|---|---|
| `--plan` | Detect and print what would happen; never asks, never writes; wins over `--yes` |
| `--step <id>` | Only these steps (repeatable, or a comma list). `check` runs only if named |
| `--skip <id>` | All but these (repeatable). Not together with `--step` (exit 2) |
| `--yes` | Unattended: never asks; does only what the flags asked for and lists the rest |
| `--dotfiles <source\|dir>` | An existing folder is registered, anything else is cloned |
| `--dotfiles-dir <dir>` | Where a clone goes (default `~/dotfiles`) |
| `--link` / `--copy` | Allow linking under `--yes`; `--copy` copies instead of symlinking. Not together (exit 2) |
| `--hook <shells>` | Comma list of `powershell,bash,zsh,fish` (any case; `cmd` and unknown names are refused) |
| `--home <dir>` | What `~` means for the dotfiles steps (made absolute); does not move shell profile files. Printed commands get `--home` only when it differs from the real home |
| `--allow-elevated` | Windows: lets `--yes` act in an elevated process. No effect elsewhere |

A value flag given empty (`--dotfiles ""`) is refused (exit 2), not taken as "use the default". Positional arguments are refused (exit 2). No flag creates profiles or stores keys; the phase 5 flags (`--groups`, `--from`, `--accept-*`) do not exist yet.

Flags reach the steps only as answers keyed by `Question.ID` (`setup.Env.Inputs.Answers`, constants `steps.Answer*`). A step looks for the answer before it would ask, in every mode, so a flag answer is never asked again:

| Question.ID | Answered by | Asked of a person as |
|---|---|---|
| `dotfiles.source` | `--dotfiles` | `Repository URL`, `Folder of your dotfiles repository` |
| `dotfiles.dir` | `--dotfiles-dir` | `Folder` (clone destination) |
| `link.mode` | `--link` (`symlink`), `--copy` (`copy`) | the menu shown when symlinks are not allowed |
| `hook.shells` | `--hook` | `Which shells should follow the selection?` |
| `dotfiles.action`, `dotfiles.repair`, `dotfiles.done` | none (menus) | |
| `dotfiles.confirm`, `link.confirm`, `hook.confirm` | `--yes` answers them when allowed (below) | the step's confirmation |
| `hook.inrepo`, `hook.policy` | none | profile file in the repository; Windows PowerShell policy blocks profiles |
| `setup.elevated.programs` | `--yes` with `--allow-elevated` | elevated Windows only, before the first `Detect` |

## Modes and askers

- **Attended** (no `--yes`, no `--plan`): needs stdin and stderr to be terminals (`prompt.IsTerminal`, mintty and Git Bash ptys count); otherwise refused with exit 2 and the two other ways to run. Every question goes to the person (`NewTerminalAsker`), whatever the flags. Confirmations accept only `y` or `yes`; anything else, an empty answer included, is no. `q` (or `quit`) at a menu or confirmation stops the run: that step and the rest count as skipped by choice. End of input (Ctrl-D, Ctrl-Z, a closed pipe) at a question also stops the run; it is never read as yes or as a default. Three invalid menu answers skip the step (`skipped: 3 invalid answers`). Input is read one byte at a time from the file (no buffered reader), so nothing meant for git is swallowed. No step asks for hidden input in this stage, so no hidden reader is wired (`Options.Secret` is nil); a hidden question would need a person.
- **`--yes`** (`NewFlagAsker`): menus and inputs take the flag answer for their `Question.ID` and nothing else (no default is taken for a person); a question without one is `needs a person`. A confirmation is answered yes only when the operation marks it `Question.Unattended`. Steps not asked for by a flag are skipped (exit 0): `dotfiles` without `--dotfiles`, `link` without `--link`/`--copy`, `hook` without `--hook`.
- **`--plan`**: the same flag asker, but every confirmation needs a person. The runner calls `Prepare` (with that asker), prints each preview and the question it would ask (`Would ask: ...`), and never calls `Run`. No lock is taken.

### What `--yes` does and never does

- `dotfiles`: clones or registers only what `--dotfiles` names (`dotfiles.confirm` is unattended only then). A registered folder that is gone is cloned again only when `--dotfiles` names its saved source. It never replaces a registered repository.
- `link`: only with `--link` or `--copy`, and only entries in state `missing` whose real destination (links and junctions resolved) is inside the dotfiles home (`Guard.InsideHome`). Conflicts, wrong links, interrupted entries and destinations outside home are listed for a person. The confirmation is unattended only when **nothing needs a backup**. Without symlink rights and without `--copy`: needs a person (`pass --copy ... or turn on Developer Mode`).
- `hook`: only the shells in `--hook`. It writes only files whose real location (links and junctions resolved) is inside the home folder or the Documents folder. The exception: a profile file that the shell's own settings place outside them (`ZDOTDIR` for zsh, `XDG_CONFIG_HOME` for fish and PowerShell on Unix) may be written in that file's own folder, but not when it leads elsewhere. A file that leads outside, a file inside the dotfiles repository, a damaged, other-encoding or unreadable file, and the Windows PowerShell 5.1 profile while the policy blocks profile scripts are left out and listed (the last as a note, not as needing a person).
- `secrets`, `profiles`: report only, as in every mode. Findings that need a person give exit 3.
- Never: creates a profile, stores a key, decrypts, pulls, deletes a folder, changes the execution policy, Developer Mode or the registry `PATH`, or answers a question that needs a person.

## Run order and output

1. Refuse early (exit 2): run through `sudo` (Unix, root with `SUDO_USER`), attended without a terminal, or the setup lock is held.
2. Elevated Windows only: one question listing the programs the selected steps run (below).
3. Overview: every selected step is detected once; the `check` findings print as `Checking this machine (nothing is changed)`, the others as a table.
4. Each step in order (`[k/n] Title`): detected again (an earlier step may have changed things), then `not needed`, `blocked` (needs a person, with the findings' fixes), or `Prepare`. A nil operation is `already done` when the state is done, else `needs a person`. An operation prints its preview (each action with `Will run:` for the equivalent envmgr command, `Runs:` for an external program that really runs, `Moves aside:` for backups, and marks such as `uses the network` or `runs as administrator`), then its confirmation; `Run` is called only after a yes.
5. A failed step never stops the others; the summary prints `retry: envmgr setup --step <id>`.
6. Summary: `done`, `already done`, `skipped`, `not needed`, `needs a person`, `interrupted`, `failed` (always printed, `none` when empty), `by hand` items with their commands, restart reasons, and `Run again any time: envmgr setup`.

**stdout is used only by `--plan`**: in a plan run the whole report (check, table, previews, summary) goes to stdout. In every other run everything (questions, previews, git output, the summary) goes to stderr; stdout stays empty. `setup` never prints shell code. Text from files, repositories and tools is escaped (`prompt.Printable`) before it is printed.

## Exit codes

`internal/exitcode` (`OK` 0, `Failed` 1, `Refused` 2, `NeedsPerson` 3, `Interrupted` 130). `main.go` calls `exitcode.Report(os.Stderr, err)`: an ordinary error prints its text and exits 1 as before; an `*exitcode.Error` exits with its code and prints nothing when its `Err` is nil (the report was already printed).

| Code | Meaning |
|---|---|
| 0 | Nothing failed and nothing waits: done, already done, not needed, or skipped by choice (a "no" or `q` is a choice) |
| 1 | At least one step failed (the others still ran) |
| 2 | Refused before doing anything: bad flags or arguments, no terminal, `sudo`, another setup running, a declared step id with no step |
| 3 | No failure, but something needs a person (listed under `by hand`) |
| 130 | Interrupted (Ctrl-C, and on Unix SIGTERM or SIGHUP) |

Precedence: 130, then 1, then 3, then 0. An outcome the runner does not know counts as failed. `--plan` exits 0 when the report was computed, needs-a-person entries included, 1 when a detection or `Prepare` failed, 2 when refused.

**Signals.** The runner owns Ctrl-C for the whole run. The first signal cancels the run: nothing more starts, what runs finishes (`Interrupted: starting nothing more ...`). A second one exits at once with 130 (`Stopped.`), unless an operation holds `IO.Hold` (none does in this stage): then envmgr says it is waiting. Every hold an operation took is released when its `Run` returns.

## Lock

`<ENVMGR_HOME>/setup.lock` (`setup.LockFile`), taken by every run that can write: not `--plan`, and not `--yes` in an elevated Windows process without `--allow-elevated` (nothing can be written then). It never waits: a second run exits 2 with `another envmgr setup is running (<path> holds its lock); try again when it has finished`. An OS lock on the open file (`flock`, `LockFileEx`), released when the process ends however it ends; the file stays. Separate from `dotfiles.lock`, which `Service.Link` and `Register`/`Clone` take inside the steps too.

## Elevated and root runs

- **Unix through `sudo`** (effective uid 0 and `SUDO_USER` set): refused, exit 2, no override. Plain root without `SUDO_USER` (containers): a note (`What it creates belongs to root`), then the run goes on; every action is marked `runs as root`.
- **Elevated Windows**: a note says everything runs as administrator. Before the first `Detect`, one question lists the programs the selected steps declare (`setup.ProgramUser`: `git`, and the System32 `powershell.exe` for the policy). `--plan` answers no; `--yes` answers yes only with `--allow-elevated`. On no, those programs do not run and their states read `unknown: not checked as administrator` (git, the policy, gopass). Every action is marked `runs as administrator` and each confirmation is prefixed `Everything listed runs as administrator (a normal terminal is the safer place).`; it is unattended only with `--allow-elevated`. `--yes` without `--allow-elevated` changes nothing: each step with an operation shows its preview and ends `needs a person` (exit 3). After changes made elevated, the summary says files may belong to that account.

## Windows PowerShell execution policy

Read with the system's own `%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe` (only administrators can write there), once per run, by `check` (when Windows PowerShell 5.1 is among the shells found) and by `hook`. The probe is hardened against what a user-writable environment could make that process load:

- `-NoProfile -NonInteractive -Command`, with the script `$PSModuleAutoLoadingPreference = 'None'; Import-Module -Name '<System32 ...\Modules\Microsoft.PowerShell.Security>' -ErrorAction Stop; Microsoft.PowerShell.Security\Get-ExecutionPolicy` (the cmdlet's module imported by full path, the call module-qualified).
- Environment: `PSModulePath` is replaced by the System32 modules folder; removed are `PSExecutionPolicyPreference`, `PSModuleAnalysisCachePath`, `DEVPATH` and every `COR_*`, `CORECLR_*`, `COMPLUS_*`, `DOTNET_*` and `APPDOMAIN*` variable (profilers, runtime settings, startup hooks, AppDomain managers).
- Like every query: 15 s time limit, no stdin, stderr discarded, at most 64 KiB of stdout kept, started in a new empty temp folder. A failure is reported as `unknown`.

`Restricted` and `AllSigned` block profile scripts: `check` reports it with `changing it is your choice: Set-ExecutionPolicy -Scope CurrentUser RemoteSigned`; the hook step then leaves the 5.1 profile out by default (it counts as not required). An attended run asks (`hook.policy`, default no); `--yes` and `--plan` leave it out with a note. envmgr never changes the policy.

## How detection stays read-only

- `Detect` writes nothing, prompts for nothing, uses no network and decrypts nothing. The external programs it runs are `git --version`, the policy probe and (secrets step) gopass through `secretcheck`.
- **No git process in a repository folder.** Whether a folder is a checkout, its `origin` and whether `HEAD` has a commit are read from `.git` itself (`gitcheckout.go`), because a repository's configuration can name programs to run. `[remote "origin"] url` is parsed from `.git/config` (include files not followed); `HEAD` must be a commit id or name a branch found as a loose ref or in `packed-refs`. A `.git` file (worktree, submodule) is not read. Files are read only when they are regular and at most 1 MiB, opened without blocking and checked again once open (a FIFO or device is never opened for reading).
- `--plan` wrote nothing in `ENVMGR_HOME` or the home in a run checked by hand (Windows, temp folders); envmgr writes nothing, but a child it starts may create its own folders (see the instruction).

## Preview, then check again

What `Run` does is what the preview showed, checked again right before writing:

- **dotfiles**: the registration must still be what the preview assumed (`a repository was registered meanwhile`, `the registration changed meanwhile`), and a clone destination must still be free.
- **link**: `Prepare` makes a dry run (`Service.Link` with `DryRun`, no lock, nothing written) that names the backups. `Run` calls `Service.Link` with an `Only` filter that runs under the dotfiles lock after the real plan: the repository must still be the registered one, and each previewed entry must have the same state, source (as named and resolved), real destination, detail, interrupted-record mode and backup. An entry that differs is left alone (`changed, left alone`) and the step fails; entries not previewed are never written; one gone from the manifest is reported.
- **hook**: before each file, where a write lands is resolved again; when it now leads elsewhere, now lies inside the dotfiles repository without a person's choice, or now leads outside home, that file is not written and the step fails. `hook.ApplyChange` then re-reads the content and refuses a file that changed (`ErrChangedOnDisk`).

## Junctions and links

`filepath.EvalSymlinks` does not follow Windows junctions (Go 1.23+), so the steps resolve with `dotfiles.RealPath` (and `Guard.Real`), which does:

- link: sources are resolved through junctions for the preview check, so a junction pointed elsewhere after the preview is caught (copy mode would otherwise copy the new content).
- hook: where a profile file write really lands (`realWrite`) follows links and junctions in the file and its folders; for a missing file, the nearest existing folder is resolved. Before anything follows them, the links in each profile path are read top down (`dotfiles.CheckLinks`): one that leads to the network outside the home or Documents folders (or the ZDOTDIR/XDG folder of that file), or a device name, stops the step from reading that shell's files at all. A home or Documents folder that is itself on a share or a junction works. The preview names the real file and where the backup really goes when they differ from the name.
- check: a binary in the temp folder or build cache is detected through links and junctions on both sides.

## First run offer and installers

A bare `envmgr` in a terminal opens the TUI. Before that, `setup.OfferOnBareRun` asks `New here? Run the setup wizard? [y/N]` on stderr once, only when stdin, stdout **and** stderr are terminals (a captured stdout means `eval`) and the machine is fresh: `ENVMGR_HOME` holds no profile, no `dotfiles.json` and no `setup-offer.json` (a missing `ENVMGR_HOME` counts as fresh). Any error while checking means no offer. A yes or no (`q` counts as no) writes `<ENVMGR_HOME>/setup-offer.json` (`{"asked": <UTC time>, "answer": "yes"|"no"}`, through a temp file and a rename); end of input or a cancel writes nothing, so the offer comes again. Yes runs the wizard with no flags (attended) and does not open the TUI; its exit code is the wizard's. No opens the TUI as before.

`scripts/install.sh` and `scripts/install.ps1` end with `next: run envmgr setup; update later with: envmgr update`. They never start it.

## For developers: the step contract

Types are in `internal/setup/types.go`; the steps in `internal/setup/steps` (one file each, built with `steps.New(steps.Options{Hook, RealHome, Now})`).

- `Step`: `ID()` (a declared id), `Title()`, `After()` (ordering only; declared ids; an id with no registered step is ignored; cycles are a registry error), `Detect(ctx, env)` and `Prepare(ctx, env, st, ask)`.
- `Detect` reads real state only: no writes, prompts, network or decryption. When `env.ProgramsNotAllowed` is set it runs no program found through `PATH` or in a user-writable folder and reports those states unknown. A step that runs such programs implements `ProgramUser` (`Programs() []string`).
- `Prepare` may ask (through the `Asker` only) and run read-only queries; it writes nothing. A nil operation with a nil error means nothing to do. `setup.ErrSkip` (or an error wrapping it, whose text is the reason) skips; `setup.ErrQuit` (pass it on unchanged or wrapped) stops the run; `*setup.PersonNeeded{Reason, Leftovers}` means a person must act. None of these is a failure.
- `Operation`: `Preview()` lists at least one action in the order `Run` does them, elevated actions first, and each elevated action sets `Runs` unless the process itself is elevated; otherwise the runner fails the step (a typed-nil operation fails too). `Confirmation()` is the question asked after the preview; `Unattended: true` only when the change was requested by a flag and loses nothing. `Run(ctx, IO)` applies the preview and nothing else, checks again what the preview relied on, and on a cancelled context starts nothing more and returns `Interrupted`.
- `Result.Outcome`: `Done`, `AlreadyDone`, `Skipped`, `Failed`, `NeedsPerson`, `Interrupted` (`NotNeeded` is the runner's). An error with `Done` or `AlreadyDone` is a failure; `Skipped` with an error other than `ErrSkip`/`ErrQuit` is a failure; an unknown outcome is a failure. `Restarts` are added to `env.Restarts` for later steps and to the summary.
- `IO`: `In` is stdin in attended runs (nil under `--yes`), `Out` and `Err` are stderr, `Hold` protects a child from the second Ctrl-C.
- Flags: add a `Question.ID` constant (`steps.Answer*`), fill it in `commands/envmgr/setup/flags.go` only when the flag is given, and look the answer up before asking. Menu keys `q` and `quit` are reserved, as are keys with a comma, space or tab.
- `env.StepExplicit(id)` says the user named the step with `--step` (used for the dotfiles pull/change offer).

Code map: `internal/setup` (types, `registry.go`, `runner.go`, `askers.go`, `report.go`, `lock*.go`, `signals*.go`), `internal/setup/steps` (`check.go`, `dotfiles.go`, `gitcheckout.go`, `secrets.go`, `link.go`, `profiles.go`, `hook.go`, `system.go` for the probes), `internal/prompt` (terminal checks, `Reader`, `Prompter` menus, hidden input in `secret*.go`), `internal/exitcode`, `commands/envmgr/setup` (`flags.go`, `setup.go`, `offer.go`). `internal/profileops` holds the profile writes that `set`, `secrets ref`, `profile add --from-config` and `config login` now call and that later wizard steps are meant to call (`CheckNames`, `SetLiteral`, `SaveReference`, `WarnIfNotListed`, `SetSource`, `VerifySource`, `SaveAPIKey`, with optional preconditions); no step calls them yet.

## Tests

`go test ./internal/setup/... ./commands/envmgr/setup ./internal/prompt ./internal/exitcode`. The runner tests use fake steps and a scripted asker (all exit codes, cancel, `--plan` never calls `Run`); the step tests and `steps/e2e_test.go` run in temp homes with an injected `hook.Env`, a fake gopass and faked probes (unattended happy path then an identical second run that changes nothing, `--plan` writes nothing, a piped attended run, `--yes` without flags, conflicts left to a person, elevated `--yes` without `--allow-elevated` writes nothing). The command tests build `deps` with a not-installed gopass and fail if the real one is used.

## Not done / limits

- `secrets` and `profiles` only report: no gopass store setup, no profile creation, no API key prompt, no decryption test.
- The end-to-end CI job (`setup-e2e`, plan section 1) and the manual checks (real consoles, mintty, WSL, Ctrl-C at each prompt, fresh VM) are not done.
- Where symlinks are not allowed, `--plan` (without `--copy`) lists the link step under `needs a person` with `envmgr dotfiles link --copy` and previews nothing; `--plan --copy` previews the copy.
- `--dotfiles <folder>` is looked up (`os.Stat`) before `CheckRepoDir` runs, so a device path typed there is opened by name before it is refused (`dotfiles.md`, limits).
- A program cannot change the shell that started it: after the hook step, open a new shell or reload the profile.
