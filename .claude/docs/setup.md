# Setup wizard (`envmgr setup`)

`envmgr setup` sets up a machine with what envmgr already does: check the machine, clone or register the dotfiles repository, set up a gopass store (gopass does it), link the files, create profiles and add the prompt hook. Plan: `.claude/plans/phase-3-setup-wizard.md` (section 5; every step is a full step now). How to run and test it: `.claude/instructions/setup-wizard.md`.

Every run detects the real state again. Nothing is remembered between runs (no progress file, skips are not kept), and a step that is already done is left alone, so a second run changes nothing. Steps call the same functions as the commands (`dotfiles.Service`, `hook.Inspect`/`ApplyChange`, `secretcheck.Check`, `secrets.SetupCommand`, `configsrc.FindKeyContext`, the `internal/profileops` writes); no step runs a cobra command or a child `envmgr`.

## Steps

In run order (the registry sorts by `After`, ties keep this order):

| Step | What it does now |
|---|---|
| `check` | Reports OS, arch, distro, WSL, elevated or root, `git --version`, whether `envmgr` on `PATH` is this binary, `ENVMGR_HOME` (where, and whether it can be written, judged by permissions; on Windows `write access not checked`), symlink rights (Windows: a probe in a new temp folder, removed after), shells found, the Windows PowerShell execution policy (read only), and a binary running from the temp folder or Go's build cache (`go run`), which blocks the hook step. Has no operation; its fixes appear under `by hand` in the summary without changing the exit code. |
| `dotfiles` | Registers a folder or clones a repository (then registers it). Never deletes a folder, never pulls on its own. |
| `secrets` | `Detect` runs `secretcheck.Check` (no decryption, no prompt) and reports gopass and every reference. Attended: a missing store is offered (new or clone, run by gopass on this terminal), and a done state offers an opt-in read test. |
| `link` | Links (or copies) the manifest entries through `Service.Link`. |
| `profiles` | Lists each profile (variables, references, hosts entries, config-server source, whether an API key is found within 3 s, whether it was fetched on this machine, written by a parent) and the `use` line for this shell. Attended: offers, until "done", a profile with a variable, a config-server profile and a gopass reference. |
| `hook` | Adds the prompt hook to shell profile files (`hook.Inspect`, `hook.ApplyChange`: re-read before writing, one-time backup `<file>.envmgr-hook-bak-<time>`). |

`packages` is a declared id with no step (phase 5): `--step packages` is refused with exit 2 (`step "packages" is not available in this version of envmgr`).

Step details that are easy to miss:

- **dotfiles states.** Not registered: to do (a menu: register a checkout found at the default folder, clone, use a folder, skip). Registered and loads: done. Registered folder gone: partial (clone again from the saved source, or use another folder). Manifest does not load: partial, the fix is in the repository (the hint names the JSON line, or says to add a `links` section). `dotfiles.json` unreadable: unknown, never overwritten. With `--dotfiles`: a finished clone of that source at the destination is registered instead of cloned again; a non-empty destination, an unfinished clone (a `.git` without a commit) or a checkout of another repository is blocked (`envmgr never deletes it`). `--dotfiles` while another repository is registered: needs a person. A clone source in git's remote-helper form (`fd::17`, `ext::`, any `<name>::`) and a clone or register folder that `Service.CheckRepoDir` refuses are blocked already in `Detect`, so in `--plan` and the preview. On WSL a repository under `/mnt/` gets a note.
- **`--step dotfiles` on a done step** (attended only, not under `--yes` or `--plan`): a menu offers `pull` (`git pull --ff-only`, links untouched: `--step link` updates them), clone another repository, register another folder, or keep it (already done). The operation checks at `Run` that the registration is still the one it previewed.
- **link states.** Done when every entry is `ok`, `copied` or `skipped`; a `copied` entry is not compared with its source (the summary says `copies are not updated by this check`). Partial: `missing`, `conflict`, `wrong-link`, `interrupted`. `src-missing` and `refused` entries are listed for a person (fix the manifest). No repository: not needed; `--link` with no repository and no `--dotfiles`: blocked. Without symlink rights the attended run offers copy instead or "I will turn on Developer Mode (check again)" (three tries); it never switches mode silently. Every backup is listed (`Moves aside:`) and the confirmation says how many.
- **secrets states** (plan section 5, first matching row; `Secrets.Install` is nil in this phase, so the install row never matches): gopass named in `Env.Restarts` but not found: blocked with references (open a new terminal), else not needed. No references, no problem, `no store`: to do (the store offer). No references otherwise: not needed. `ready`, every reference listed: done. References with gopass not installed, of an unknown version or too old: blocked (`secretcheck.Hint`). References and `no store`: to do. A reference not listed: partial (`envmgr secrets ref ...` per one). A profile that does not load: partial, whatever row matched (its file to correct, then `envmgr secrets check <p>`). `failed` or not listed: unknown.
- **secrets offers (attended only).** `no store`: a menu `secrets.store` (`1` a new store, `gopass setup`; `2` clone, `gopass clone <url>`; `s` skip). The clone address (`secrets.clone`) is typed visibly, checked by `secrets.SetupCommand`'s own rules (the refusal never repeats it) and never printed, logged or saved by envmgr: the preview shows `Will run: envmgr secrets setup --clone <url>` and `Runs: <gopass> clone <url>`, marked `uses the network`. `Run` builds the command with `context.WithoutCancel` and the cleaned environment (`shell.CleanEnviron`), attaches stdin, sets gopass's stdout **and** stderr to the stderr terminal explicitly, holds `IO.Hold` while gopass runs (a second Ctrl-C only says envmgr is waiting), then checks the store again: still not `ready` fails the step with the hint. A done state offers to read each distinct listed reference once (`secretcheck.Check` with `Decrypt`, interactive on the terminal, after the confirmation `secrets.read`, default no; the preview lists `gopass --version`, `ls --flat` and each `show` argv); it reports `readable`/`UNREADABLE: <reason>` per reference, never a value, and an unreadable one needs a person (`envmgr secrets check <p> --decrypt`). `--yes` and `--plan` ask nothing and decrypt nothing: the store offer is skipped without references and needs a person with them (`envmgr secrets setup`); a done state is already done.
- **profiles states.** A profile that does not load or a config-server profile with no API key: partial (its fix, `envmgr config login <app>/<env> --server <url>` for a key). A key lookup that did not answer within 3 s or failed: unknown. No profile: to do. A config-server profile with a key but no offline copy (`configsrc.Cache`, never fetched on this machine): to do. Otherwise done. Nothing reaches the network in `Detect`.
- **profiles offers (attended only).** Shown when the state is not done, or on a done state named with `--step profiles`. A menu `profiles.action` repeated until `d` (done): `1` a profile with a variable (name, variable, value; the value prompt says it is stored as plain text and to use `3` for a secret; replacing an existing variable or reference asks `profiles.replace`), `2` a profile from a config server (name, server address with `$ENVMGR_CONFIG_URL` as default, `<app>/<env>`; a different existing source asks `profiles.source`, the `--force` choice; when no key is found, the hidden question `profiles.apikey`; then one fetch), `3` a variable that reads a gopass secret (name, variable, gopass path, field; a path `gopass ls --flat` does not list is saved anyway, with a note). Numbered entries after `3` finish a config-server profile: `store its API key, then fetch it once`, or `fetch it once`. Each config-server part is detected on its own (source equal, key found, offline copy present), so a later run resumes at the missing one. A profile written by another machine is refused for `3` with a note naming `envmgr profile show <p> --reveal`; the wizard never offers to accept it (`AcceptParentValues` is never set). Answers only plan: one preview lists every change (`Will run: envmgr set <p> <VAR> <value>`, `envmgr secrets ref ...`, `envmgr profile add <p> --from-config <app>/<env> --server <url> --no-verify [--force]`, `envmgr config login ...`, the fetch marked `uses the network`), then one confirmation `profiles.confirm`. `Run` writes through `profileops` (`SetLiteral`, `SaveReference`, `SetSource`) with preconditions (`LiteralUnchanged`, `ReferenceUnchanged`, `SourceUnchanged`), so what changed since the preview is left alone and fails; a key is not saved when one was stored meanwhile. It prints the activation line (`shell.EvalCommand`): setup cannot change the shell that started it. Three invalid answers at one offer drop only that offer (`Not added`); at the menu they skip the step. Where hidden input is impossible, the source is still saved and the step needs a person with `envmgr config login ...`.
- **profiles under `--yes` and `--plan`**: nothing is asked (no flag value reaches a menu), nothing is written, no key is stored. No profile or not fetched: skipped. Partial (a missing key): needs a person, listing `envmgr config login` per profile.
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

A value flag given empty (`--dotfiles ""`) is refused (exit 2), not taken as "use the default". Positional arguments are refused (exit 2). No flag creates profiles, sets up a store or stores keys (an API key is only read from a hidden prompt, never from a flag); the phase 5 flags (`--groups`, `--from`, `--accept-*`) do not exist yet.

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
| `secrets.store`, `secrets.clone`, `secrets.confirm`, `secrets.read` | none (attended only) | store menu, clone address, start gopass, try reading the references |
| `profiles.action`, `.name`, `.var`, `.value`, `.replace`, `.path`, `.field`, `.server`, `.target`, `.source`, `.confirm` | none (attended only) | the profiles menu and its offers |
| `profiles.apikey` | never (hidden input only) | `API key for <app>/<env> on <server>` |
| `setup.elevated.programs` | `--yes` with `--allow-elevated` | elevated Windows only, before the first `Detect` |

## Modes and askers

- **Attended** (no `--yes`, no `--plan`): needs stdin and stderr to be terminals (`prompt.IsTerminal`, mintty and Git Bash ptys count); otherwise refused with exit 2 and the two other ways to run. Every question goes to the person (`NewTerminalAsker`), whatever the flags. Confirmations accept only `y` or `yes`; anything else, an empty answer included, is no. `q` (or `quit`) at a menu or confirmation stops the run: that step and the rest count as skipped by choice. End of input (Ctrl-D, Ctrl-Z, a closed pipe) at a question also stops the run; it is never read as yes or as a default. Three invalid menu answers skip the step (`skipped: 3 invalid answers`). Input is read one byte at a time from the file (no buffered reader), so nothing meant for git or gopass is swallowed. **Hidden input**: the command makes one `prompt.Reader` of stdin for the whole run and passes it as `Options.Input`; the hidden reader (`prompt.NewSecretReader(input, stderr)`, `Options.Secret`) reads through that same Reader, so no typed or buffered byte (one a cancelled read returned late included) is lost or read twice between a question and a hidden answer. The runner refuses an `Input` that does not read `In` (exit 1, internal error). Where echo cannot be turned off (not a terminal, mintty, Git Bash: `prompt.ErrCannotHide`) or no hidden reader is wired, the hidden question reads nothing and needs a person (`setup.PersonNeeded`); the step names the command to run in a terminal that can hide input. A second Ctrl-C calls `Options.BeforeExit` (the hidden reader's `Restore`, so echo comes back) before exiting. The terminal asker also shows notes that are not questions (`setup.Noter`), escaped.
- **`--yes`** (`NewFlagAsker`): menus and inputs take the flag answer for their `Question.ID` and nothing else (no default is taken for a person); a question without one is `needs a person`. A confirmation is answered yes only when the operation marks it `Question.Unattended`. Steps not asked for by a flag are skipped (exit 0): `dotfiles` without `--dotfiles`, `link` without `--link`/`--copy`, `hook` without `--hook`.
- **`--plan`**: the same flag asker, but every confirmation needs a person. The runner calls `Prepare` (with that asker), prints each preview and the question it would ask (`Would ask: ...`), and never calls `Run`. No lock is taken.

### What `--yes` does and never does

- `dotfiles`: clones or registers only what `--dotfiles` names (`dotfiles.confirm` is unattended only then). A registered folder that is gone is cloned again only when `--dotfiles` names its saved source. It never replaces a registered repository.
- `link`: only with `--link` or `--copy`, and only entries in state `missing` whose real destination (links and junctions resolved) is inside the dotfiles home (`Guard.InsideHome`). Conflicts, wrong links, interrupted entries and destinations outside home are listed for a person. The confirmation is unattended only when **nothing needs a backup**. Without symlink rights and without `--copy`: needs a person (`pass --copy ... or turn on Developer Mode`).
- `hook`: only the shells in `--hook`. It writes only files whose real location (links and junctions resolved) is inside the home folder or the Documents folder. The exception: a profile file that the shell's own settings place outside them (`ZDOTDIR` for zsh, `XDG_CONFIG_HOME` for fish and PowerShell on Unix) may be written in that file's own folder, but not when it leads elsewhere. A file that leads outside, a file inside the dotfiles repository, a damaged, other-encoding or unreadable file, and the Windows PowerShell 5.1 profile while the policy blocks profile scripts are left out and listed (the last as a note, not as needing a person).
- `secrets`, `profiles`: ask nothing (no flag value is fed into their menus) and change nothing; the offers are skipped, or need a person when something depends on them (references without a store, a profile without an API key). Findings that need a person give exit 3. `--plan` does the same.
- Never: creates a profile, sets up a gopass store, stores a key, decrypts, pulls, deletes a folder, changes the execution policy, Developer Mode or the registry `PATH`, or answers a question that needs a person.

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

**Signals.** The runner owns Ctrl-C for the whole run. The first signal cancels the run: nothing more starts, what runs finishes (`Interrupted: starting nothing more ...`). A second one exits at once with 130 (`Stopped.`), unless an operation holds `IO.Hold` (the secrets step while `gopass setup`/`clone` runs): then envmgr says it is waiting. Every hold an operation took is released when its `Run` returns.

## Lock

`<ENVMGR_HOME>/setup.lock` (`setup.LockFile`), taken by every run that can write: not `--plan`, and not `--yes` in an elevated Windows process without `--allow-elevated` (nothing can be written then). It never waits: a second run exits 2 with `another envmgr setup is running (<path> holds its lock); try again when it has finished`. An OS lock on the open file (`flock`, `LockFileEx`), released when the process ends however it ends; the file stays. Separate from `dotfiles.lock`, which `Service.Link` and `Register`/`Clone` take inside the steps too.

## Elevated and root runs

- **Unix through `sudo`** (effective uid 0 and `SUDO_USER` set): refused, exit 2, no override. Plain root without `SUDO_USER` (containers): a note (`What it creates belongs to root`), then the run goes on; every action is marked `runs as root`.
- **Elevated Windows**: a note says everything runs as administrator. Before the first `Detect`, one question lists the programs the selected steps declare (`setup.ProgramUser`: `git`, the System32 `powershell.exe` for the policy, and `gopass` for the secrets step and for the profiles step's `gopass ls --flat` when a reference is offered). `--plan` answers no; `--yes` answers yes only with `--allow-elevated`. On no, those programs do not run and their states read `unknown: not checked as administrator` (git, the policy, gopass). Every action is marked `runs as administrator` and each confirmation is prefixed `Everything listed runs as administrator (a normal terminal is the safer place).`; it is unattended only with `--allow-elevated`. `--yes` without `--allow-elevated` changes nothing: each step with an operation shows its preview and ends `needs a person` (exit 3). After changes made elevated, the summary says files may belong to that account.

## Windows PowerShell execution policy

Read with the system's own `%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe` (only administrators can write there), once per run, by `check` (when Windows PowerShell 5.1 is among the shells found) and by `hook`. The probe is hardened against what a user-writable environment could make that process load:

- `-NoProfile -NonInteractive -Command`, with the script `$PSModuleAutoLoadingPreference = 'None'; Import-Module -Name '<System32 ...\Modules\Microsoft.PowerShell.Security>' -ErrorAction Stop; Microsoft.PowerShell.Security\Get-ExecutionPolicy` (the cmdlet's module imported by full path, the call module-qualified).
- Environment: `PSModulePath` is replaced by the System32 modules folder; removed are `PSExecutionPolicyPreference`, `PSModuleAnalysisCachePath`, `DEVPATH` and every `COR_*`, `CORECLR_*`, `COMPLUS_*`, `DOTNET_*` and `APPDOMAIN*` variable (profilers, runtime settings, startup hooks, AppDomain managers).
- Like every query: 15 s time limit, no stdin, stderr discarded, at most 64 KiB of stdout kept, started in a new empty temp folder. A failure is reported as `unknown`.

`Restricted` and `AllSigned` block profile scripts: `check` reports it with `changing it is your choice: Set-ExecutionPolicy -Scope CurrentUser RemoteSigned`; the hook step then leaves the 5.1 profile out by default (it counts as not required). An attended run asks (`hook.policy`, default no); `--yes` and `--plan` leave it out with a note. envmgr never changes the policy.

## How detection stays read-only

- `Detect` writes nothing, prompts for nothing, uses no network and decrypts nothing. The external programs it runs are `git --version`, the policy probe and (secrets step) gopass through `secretcheck` (`--version`, `ls --flat`; never `show`). The profiles step looks API keys up through `configsrc.FindKeyContext` with a 3 s limit (the credential store is read, never written) and reads the offline cache file.
- **No git process in a repository folder.** Whether a folder is a checkout, its `origin` and whether `HEAD` has a commit are read from `.git` itself (`gitcheckout.go`), because a repository's configuration can name programs to run. `[remote "origin"] url` is parsed from `.git/config` (include files not followed); `HEAD` must be a commit id or name a branch found as a loose ref or in `packed-refs`. A `.git` file (worktree, submodule) is not read. Files are read only when they are regular and at most 1 MiB, opened without blocking and checked again once open (a FIFO or device is never opened for reading).
- `--plan` wrote nothing in `ENVMGR_HOME` or the home in a run checked by hand (Windows, temp folders); envmgr writes nothing, but a child it starts may create its own folders (see the instruction).

## Preview, then check again

What `Run` does is what the preview showed, checked again right before writing:

- **dotfiles**: the registration must still be what the preview assumed (`a repository was registered meanwhile`, `the registration changed meanwhile`), and a clone destination must still be free.
- **link**: `Prepare` makes a dry run (`Service.Link` with `DryRun`, no lock, nothing written) that names the backups. `Run` calls `Service.Link` with an `Only` filter that runs under the dotfiles lock after the real plan: the repository must still be the registered one, and each previewed entry must have the same state, source (as named and resolved), real destination, detail, interrupted-record mode and backup. An entry that differs is left alone (`changed, left alone`) and the step fails; entries not previewed are never written; one gone from the manifest is reported.
- **secrets**: after gopass ends, the store is checked again (`secretcheck.Check`); a gopass that ended with an error, or a store still not ready, fails the step.
- **profiles**: each write runs its precondition under the profile store lock (what a variable replaces, the source the person saw); a profile marked as written by another machine since the preview is refused by `SaveReference`. A key typed for a target that has one now is not saved.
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

Types are in `internal/setup/types.go`; the steps in `internal/setup/steps` (one file each, built with `steps.New(steps.Options{Hook, RealHome, Now, FindKey, SaveKey})`; `FindKey`/`SaveKey` nil means the OS credential store, tests set both).

- `Step`: `ID()` (a declared id), `Title()`, `After()` (ordering only; declared ids; an id with no registered step is ignored; cycles are a registry error), `Detect(ctx, env)` and `Prepare(ctx, env, st, ask)`.
- `Detect` reads real state only: no writes, prompts, network or decryption. When `env.ProgramsNotAllowed` is set it runs no program found through `PATH` or in a user-writable folder and reports those states unknown. A step that runs such programs implements `ProgramUser` (`Programs() []string`).
- `Prepare` may ask (through the `Asker` only) and run read-only queries; it writes nothing. A nil operation with a nil error means nothing to do. `setup.ErrSkip` (or an error wrapping it, whose text is the reason) skips; `setup.ErrQuit` (pass it on unchanged or wrapped) stops the run; `*setup.PersonNeeded{Reason, Leftovers}` means a person must act. None of these is a failure.
- `Operation`: `Preview()` lists at least one action in the order `Run` does them, elevated actions first, and each elevated action sets `Runs` unless the process itself is elevated; otherwise the runner fails the step (a typed-nil operation fails too). `Confirmation()` is the question asked after the preview; `Unattended: true` only when the change was requested by a flag and loses nothing. `Run(ctx, IO)` applies the preview and nothing else, checks again what the preview relied on, and on a cancelled context starts nothing more and returns `Interrupted`.
- `Result.Outcome`: `Done`, `AlreadyDone`, `Skipped`, `Failed`, `NeedsPerson`, `Interrupted` (`NotNeeded` is the runner's). An error with `Done` or `AlreadyDone` is a failure; `Skipped` with an error other than `ErrSkip`/`ErrQuit` is a failure; an unknown outcome is a failure. `Restarts` are added to `env.Restarts` for later steps and to the summary.
- `IO`: `In` is stdin in attended runs (nil under `--yes`), `Out` and `Err` are stderr, `Hold` protects a child from the second Ctrl-C.
- Flags: add a `Question.ID` constant (`steps.Answer*`), fill it in `commands/envmgr/setup/flags.go` only when the flag is given, and look the answer up before asking. Menu keys `q` and `quit` are reserved, as are keys with a comma, space or tab.
- `env.StepExplicit(id)` says the user named the step with `--step` (used for the dotfiles pull/change offer).

- `setup.Noter` (`Note(text)`): an asker that can show a line that is not a question; steps call it through the `note` helper in Prepare, other askers show nothing.

Code map: `internal/setup` (types, `registry.go`, `runner.go`, `askers.go`, `report.go`, `lock*.go`, `signals*.go`), `internal/setup/steps` (`check.go`, `dotfiles.go`, `gitcheckout.go`, `secrets.go`, `link.go`, `profiles.go` and `profiles_op.go`, `hook.go`, `system.go` for the probes), `internal/prompt` (terminal checks, `Reader`, `Prompter` menus, hidden input in `secret*.go`), `internal/exitcode`, `commands/envmgr/setup` (`flags.go`, `setup.go`, `offer.go`). `internal/profileops` holds the profile writes that `set`, `secrets ref`, `profile add --from-config`, `config login` and the profiles step call (`CheckNames`, `SetLiteral`, `SaveReference`, `WarnIfNotListed`, `SetSource`, `VerifySource`/`VerifyWith`, `SaveAPIKey`, with optional preconditions `LiteralUnchanged`, `ReferenceUnchanged`, `SourceUnchanged`). The step does not call `WarnIfNotListed` (it runs the real gopass from the process environment); it reads `gopass ls --flat` through `secretcheck.Paths` instead.

## Tests

`go test ./internal/setup/... ./commands/envmgr/setup ./internal/prompt ./internal/exitcode ./internal/profileops`. The runner tests use fake steps and a scripted asker (all exit codes, cancel, `--plan` never calls `Run`, the shared `Input` reader across questions and a hidden answer, a refused hidden question that reads nothing); the step tests and `steps/e2e_test.go` run in temp homes with an injected `hook.Env`, a fake gopass and faked probes (unattended happy path then an identical second run that changes nothing, `--plan` writes nothing, a piped attended run, `--yes` without flags, conflicts left to a person, elevated `--yes` without `--allow-elevated` writes nothing). `secrets_test.go` covers every row of the secrets table under `--yes`, `--plan` and attended; `secrets_offer_test.go` runs the built fake gopass (`resolvetest`) for the store setup (argv, cleaned environment, stdin attached and read by gopass, output on the stderr side, `IO.Hold`, not killed by a cancel, clone address never shown) and the read test (no `show` in `Detect`, `--plan`, `--yes`; the previewed argv is what gopass got; no value in any output). `profiles_offer_test.go` drives the real terminal asker over a pipe (re-asked names whose error never repeats the answer, wrong keys, end of input, replace confirmations, preconditions, a loopback config server for the fetch, resume per part, no hidden input, remote-written refusal, `--yes`/`--plan` asking nothing). Both test packages replace the OS credential store with go-keyring's mock in `TestMain` and inject the key lookup and save; the command tests build `deps` with a not-installed gopass and fail if the real one is used.

## Not done / limits

- The hidden API key prompt and `gopass setup`/`clone` were not tried on a real terminal (Windows console, mintty, a Unix tty) or with a real gopass; the tests use a pipe, a stand-in hidden reader and the fake gopass.
- The clone address is typed visibly (envmgr never prints it, but the terminal shows what is typed).
- The read test is offered on every attended run where every reference is listed (default no).
- The end-to-end CI job (`setup-e2e`, plan section 1) and the manual checks (real consoles, mintty, WSL, Ctrl-C at each prompt, fresh VM) are not done.
- Where symlinks are not allowed, `--plan` (without `--copy`) lists the link step under `needs a person` with `envmgr dotfiles link --copy` and previews nothing; `--plan --copy` previews the copy.
- `--dotfiles <folder>` is looked up (`os.Stat`) before `CheckRepoDir` runs, so a device path typed there is opened by name before it is refused (`dotfiles.md`, limits).
- A program cannot change the shell that started it: after the hook step, open a new shell or reload the profile.
