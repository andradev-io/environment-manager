# Plan: phase 3, setup wizard with the existing features

Status, 2026-11-29 (third update): **every step of section 5 is built** (merged, not released): `internal/exitcode`, `internal/prompt` (line, menu and hidden input; fixes 7 and 8 of 3.4 done in `config login`; hidden input discards typed-ahead input and refuses a line at the terminal's limit), `internal/profileops` (W3), `internal/setup` and `internal/setup/steps` (check, dotfiles, link, hook; secrets with the store setup hand-off and the opt-in read test; profiles with a variable, a config-server source and hidden API key, a gopass reference), `commands/envmgr/setup` with the hidden reader wired, the bare-`envmgr` offer and the installer message. Docs: `.claude/docs/setup.md` (known limits there), `.claude/instructions/setup-wizard.md`. Not done: the `setup-e2e` CI job (W8, so G1-G7 are proven only by Go tests in temp folders), the manual list of section 1. Where the code differs from this plan, the code is what holds: see "Differences from the code" at the end. Earlier status: **proposed, not approved** (2026-11-28). Update 2026-11-29: built and merged (not released) are only two extractions of section 3.3 (hook per-file API and the dotfiles `Service` with its lock; recorded there), the hook and dotfiles fixes of 3.4 (FX; items 7 and 8, `prompt.ReadSecret`, are not done) and `internal/platform` of 3.5 (groundwork, no command uses it). The wizard, `exitcode`, `prompt` and `setup` packages are not built; "Nothing is built" below dates from before that. Parent plan: `roadmap-setup-packages-secrets.md` section 3. **The wizard needs phase 2** (`phase-2-gopass-tui.md`: `internal/secretcheck`, `envmgr secrets status|check|setup`); the data-loss fixes (section 11, FX) do not. Phases 4 and 5 (`phase-4-package-plan.md`, `phase-5-package-install.md`) plug into sections 3.5, 4 and 2. Nothing is built; the other plans are proposals too. Code claims below come from reading the code; no command was run for this plan.

Marks: **[decided]** already decided by the roadmap or the owner · **[roadmap]** written in roadmap section 3, which the roadmap itself marks as proposed, not yet confirmed · **[proposed]** recommended here, change if wrong · **[verify]** not checked yet. Unmarked design text is [proposed].

**Done when [roadmap, phase table]:** the wizard (check, dotfiles, profiles, hook, secrets without install) is re-runnable on a fresh machine.

## 1. Goal, made testable [proposed]

| # | Statement | Proof |
|---|---|---|
| G1 | On a clean Linux, macOS and Windows system, `envmgr setup --yes` with answers given as flags finishes and the requested things are in place | e2e script in CI |
| G2 | A second identical run changes nothing: every file under the test home and `ENVMGR_HOME` has the same content, mode, modification time and link target; no new backup file; exit 0 | snapshot before and after the second run |
| G3 | A damaged state (deleted link, hook block with an old binary path, one of two PowerShell profiles missing the block, clone made but not registered) is reported by `--plan` and repaired by the next run | e2e script |
| G4 | A run killed between any two writes leaves a state the next run repairs, without losing a user file or the record of a backup | fault-injection unit tests (section 10) |
| G5 | `--plan` writes nothing in the home or `ENVMGR_HOME` | snapshot in e2e |
| G6 | After the hook step, a new shell loads the hook and follows `envmgr select` | e2e: start bash, zsh, PowerShell with their profile |
| G7 | No terminal and no `--yes`/`--plan`: exits 2 at once, never waits for input | command test and e2e with stdin closed |

**How "fresh machine" is proven.**

- New CI job `setup-e2e`: the GitHub runners `ubuntu-latest`, `windows-latest`, `macos-latest`, plus containers on the Ubuntu runner (`debian`, `fedora`, `alpine`, `archlinux`, tags pinned by digest). Runners come with many tools, so containers are the real "bare machine" case. One container run starts **without git** (G3 variant: the check step reports it, dependent steps are blocked, install git, run again, passes).
- The binary is built from the commit under test, not downloaded.
- Dotfiles source is a local bare repository made by the script (`file://`), so no network or key is needed.
- The script writes real profile files, so it refuses to run unless `CI=true` and `ENVMGR_TEST_SETUP_E2E=1`.
- [verify] symlinks work on the Windows runner (it is expected to be elevated); run the `--copy` path there too. [verify] PowerShell execution policy on that runner. If it is elevated, the script passes `--allow-elevated` (section 7) and also checks that a run without it changes nothing and exits 3. A non-elevated run on that runner is [verify]; otherwise it stays manual.

**Stays manual** (recorded in `.claude/instructions/setup-wizard.md` with results): a real terminal session on Windows Terminal (PowerShell 5.1, PowerShell 7), Git Bash/mintty, WSL; Ctrl-C at each prompt, including the hidden API key prompt; a fresh Windows VM or Windows Sandbox (default execution policy, no Developer Mode, Documents redirected to OneDrive); a fresh macOS user account; a git clone over SSH that asks for a passphrase; a real gopass pinentry window if the decrypt test is used.

## 2. What the user sees [proposed]

```
envmgr setup                      # guided, asks before every change
envmgr setup --plan               # report only, writes nothing
envmgr setup --step hook          # one step (repeatable)
envmgr setup --skip secrets       # all but these (repeatable)
envmgr setup --yes --dotfiles git@github.com:you/dotfiles.git --link --hook powershell,bash
```

### Flags

| Flag | Meaning |
|---|---|
| `--plan` | detect and print what would happen; never asks, never writes; with `--yes` too, `--plan` wins |
| `--step <id>` | run only these. Ids: `check`, `dotfiles`, `secrets`, `link`, `profiles`, `hook` (later `packages`). The summary always runs. An unmet prerequisite is shown as blocked; it is not run for you |
| `--skip <id>` | leave these out. Not together with `--step` |
| `--yes` | unattended: never asks; does only what section 5 allows; lists the rest |
| `--dotfiles <source\|dir>` | existing directory: register; anything else: clone |
| `--dotfiles-dir <dir>` | clone destination (default `~/dotfiles`, same as `dotfiles clone`) |
| `--link` / `--copy` | allow linking under `--yes`; `--copy` copies instead of symlinking |
| `--hook <shells>` | comma list of `powershell,bash,zsh,fish` |
| `--home <dir>` | what `~` means for dotfiles (tests), as in `envmgr dotfiles --home`. It does **not** move hook profile files |
| `--allow-elevated` | [proposed, owner question 11] Windows only: the separate confirmation that `--yes` may act in an elevated process (section 7). No effect elsewhere; never lifts the `sudo` refusal; never read from a file or remembered. Phase 3 declares it with `Env.AllowElevated`; phase 5 also passes it to the package install |

No `--yes` flag creates profiles or stores keys: those need names and values from a person.

**Added by phase 5, not by phase 3:** `--groups <list>`, `--from <local file>`, `--accept-agreements`, `--accept-repo-keys`, and the step id `packages`. Reasons: `--groups` and `--from` fill `packages.Request`, which does not exist before phase 4, and a flag that does nothing misleads. Phase 3 fixes where they go (section 4). `setup` has **no** approval flag: unattended installs from a repository package file rest on the approval record only (section 4). `hub:` and repository forms of `--from` are phase 7.

### Exit codes

The same meanings as phase 5 (`packages install`, `secrets install`).

| Code | Meaning |
|---|---|
| 0 | nothing failed and nothing is waiting: done, already done, not needed, or skipped by choice (a "no" at a confirmation is a choice) |
| 1 | at least one step failed (the others still ran) |
| 2 | refused before doing anything: bad flags, no terminal, run through `sudo`, another setup running |
| 3 | no failure, but something needs a person (listed): manual, blocked, or requested by flag and not possible unattended |
| 130 | interrupted (Ctrl-C or a termination signal) |

When several apply: 130, then 1, then 3, then 0. Choosing `q`, or end of input at a prompt, stops the run; what is left counts as skipped by choice, and the code (0, 1 or 3) comes from what already ran.

Under `--yes`, a step that no flag asked for and that would need a person to start it is **skipped** (code 0), for example creating a first profile. Something a flag asked for that cannot be finished is **needs a person** (3). A blocked step is 3; a step with nothing to work on (no repository for `link`) is "not needed".

`--plan` exits 0 when the report was computed (manual and blocked entries included), 1 when a detection failed, 2 when refused.

`main.go` exits only 0 or 1 today (`main.go:13-16`). Phase 3 adds the typed exit error, in a small package that phase 5 reuses:

```go
package exitcode // internal/exitcode

const (
	OK          = 0
	Failed      = 1
	Refused     = 2
	NeedsPerson = 3
	Interrupted = 130
)

type Error struct {
	Code int
	Err  error // nil: the report was already printed; main prints nothing
}

func (e *Error) Error() string
func (e *Error) Unwrap() error
```

`main.go` uses `errors.As`; any other error stays 1. For `setup`, cobra's flag and argument errors are wrapped as `Refused`. `envmgr run` is unaffected: it exits with the child's code itself (`commands/envmgr/run/run.go:19-20`, `:83-89`).

All wizard text goes to **stderr**; the `--plan` report goes to **stdout**. `setup` never prints shell code.

### Sample session (Windows, PowerShell, fresh machine)

```
envmgr setup

Checking this machine (nothing is changed)
  system     Windows 11, amd64, not elevated
  git        2.x  ok
  envmgr     C:\Users\ana\AppData\Local\envmgr\bin\envmgr.exe (on PATH)
  symlinks   not allowed (Developer Mode is off)
  shells     Windows PowerShell 5.1, Git Bash
  ! Windows PowerShell policy is Restricted: profile scripts will not run.

  Step       State
  dotfiles   to do      no repository registered
  secrets    not needed no profile has secret references
  link       not needed no repository yet
  profiles   to do      no profiles
  hook       to do      not installed

[1/5] Dotfiles
  1) clone a repository   2) use a folder I already have   s) skip   q) quit
> 1
  Repository URL: git@github.com:ana/dotfiles.git
  Folder [C:\Users\ana\dotfiles]:
  Will run: envmgr dotfiles clone 'git@github.com:ana/dotfiles.git' 'C:\Users\ana\dotfiles'
  Continue? [y/N] y
  ...git output...
  done

[2/5] Secrets
  gopass: not found. envmgr does not install it.
  To use secrets later, install gopass 1.17.0 or newer, then: envmgr setup --step secrets
  not needed (no profile has secret references)

[3/5] Link dotfiles
  missing      ~\.gitconfig
  conflict     ~\.vimrc       would move to ~\.vimrc.envmgr-bak-<time>
  ok           ~\AppData\Local\nvim
  Symlinks are not allowed here. 1) copy instead  2) I will turn on Developer Mode (check again)  s) skip
> 1
  Will run: envmgr dotfiles link --copy
  1 existing file will be moved to a backup. Continue? [y/N] y
  copied  ~\.gitconfig
  copied  ~\.vimrc  (backup: ...)

[4/5] Profiles
  1) create with a variable  2) add from a config server  3) reference a gopass secret  s) skip
> s

[5/5] Shell hook
  Which shells? (numbers, e.g. 1,2)  1) PowerShell (5.1 and 7 profiles)  2) Git Bash
> 1
  C:\Users\ana\Documents\WindowsPowerShell\...profile.ps1   create
  C:\Users\ana\Documents\PowerShell\...profile.ps1          create
  Will run: envmgr hook powershell --install
  Continue? [y/N] y

Summary
  done     dotfiles, link (copies), hook
  skipped  profiles
  not needed  secrets
  failed   none
  by hand  Windows PowerShell policy blocks profile scripts; changing it is your choice:
           Set-ExecutionPolicy -Scope CurrentUser RemoteSigned
  new shell needed: the hook was added to profile files; open a new PowerShell window.
  Run again any time: envmgr setup
```

A second run prints the same table with every handled step as `done` and asks nothing for those. For `done` steps the only prompt is the step menu of an explicit `--step`.

## 3. Design

### 3.1 Principles

- **Real state only [roadmap].** No progress file. Every run detects from disk and tools. Skips are not remembered [proposed].
- **Same code as the command [roadmap].** Steps call functions in `internal/...`, never `cobra.Command.Execute` and never a child `envmgr` process. The command and the step call the same function.
- **Show the command [roadmap].** Each planned action carries the argv of the equivalent command, quoted for the user's shell (`shell.BashQuote`, `shell.PowerShellQuote`). Values and keys are shown as `<value>`. Credentials inside a URL are replaced (`https://***@host/repo`).
- **Detect right before acting.** The overview detects all steps once; each step detects again just before it runs, because an earlier step or the user may have changed things.
- **Plain prompts [proposed, open decision 7].** Line input, numbered menus, no full screen. Works over SSH and in containers, and git output stays readable.

### 3.2 Order [roadmap]

`check` (machine and prerequisites), `dotfiles`, *(`packages`, phase 5)*, `secrets`, `link`, `profiles`, `hook`, summary. Secrets comes before link.

### 3.3 Logic that is locked inside cobra commands today (extract first)

| Logic | Where now | Move to [proposed] |
|---|---|---|
| Which repository (`--dir` or registered), home, plan | `commands/envmgr/dotfiles/dotfiles.go:78-122` | `dotfiles.Service{Store, Home}.RepoDir`, `.Plan` |
| Clone: default destination, clone, then register | `dotfiles.go:126-154` | `Service.Clone(ctx, source, dest, out, opts)` |
| Register: validate manifest, save | `dotfiles.go:157-174` | `Service.Register(dir)` |
| Link: plan, `Apply`, save record | `dotfiles.go:252-268` | `Service.Link(ctx, LinkOptions{DryRun, Copy, Only func(Item) bool})` |
| Action lines and failure count | `dotfiles.go:270-300` | `dotfiles.WriteActions(w, acts) (failed int)` |
| Hook: per-file loop, install/uninstall, state words | `commands/envmgr/hook/hook.go:47-116` | `hook.Inspect(kind, env, params) ([]FileState, error)`, `hook.PlanFiles(...)`, `hook.ApplyFiles(...)`, `FileState.Describe` |
| Set a literal and learn which references it replaced | `commands/envmgr/set/set.go:52-82` | `profile.Store.SetVarReplacing` (returns the removed references) |
| Set a config-server source without dropping local values | `commands/envmgr/profile/add/add.go:72-92`, check at `:56-69` | new `internal/profileops`: `SetSource`, `VerifySource` |
| Save a reference, remote-written rule, "not listed" warning | `commands/envmgr/secrets/ref/ref.go:97-135`, `:202-213` | `profileops.SaveReference`, `profileops.WarnIfNotListed` |
| Read an API key and save it | `commands/envmgr/config/config.go:54-90` | new `internal/prompt.ReadSecret`; `configsrc.SaveKey` already exists |
| Is it a terminal (three copies) | `tui.go:27-40`, `current.go:44-46`, `resolve.go:94-99` | `prompt.IsTerminal` for new code; old callers may stay |

Message texts stay in the commands where they are command-specific. Existing command tests must pass unchanged, except where section 3.4 changes behaviour.

**Built (2026-11-29, merged, not released): the hook and dotfiles rows.** The wizard itself and the other rows are not built.

- Hook, `internal/hook/manage.go` (final exported API): `Op` (`OpInstall`, `OpUninstall`); `State` (`StateAbsent`, `StateNoBlock`, `StateCurrent`, `StateStale`, `StateManual`, `StateDamaged`, `StateUnsupportedEncoding`, `StateUnreadable`) with `String()`; `VariantWindowsPowerShell`, `VariantPwsh`; `FileState{Shell, Path, Variant, Real, State, Err, ManualLines, Content, Exists, Block}` with `Installed()`, `Plan(op) Change`, `Describe(op) string`; `Inspect(kind, Env, Params) ([]FileState, error)`; `InspectFile(kind, path, block) FileState`; `PlanFiles(states, op, only func(FileState) bool) []Change`; `DescribeChange(Change, Op)`, `RefusalWord(err)`; `ApplyChange(Change, ApplyOptions) (backup string, err error)`; `ApplyFiles([]Change, ApplyOptions) []ApplyResult{Change, Backup, Err}`; `ApplyOptions{NoBackup, Now}`; backups: `BackupInfix`, `Backups(path)`, `NeedsBackup(Change)`, `BackupName(path, now)`; errors `ErrUnreadable`, `ErrChangedOnDisk`, `*ReadError`. `commands/envmgr/hook` uses `InspectFile(...).Plan(op)` and `ApplyChange` per path (it reads each file right before writing it) rather than `Inspect` + `ApplyFiles`. Docs: `.claude/docs/tray.md`.
- Dotfiles, `internal/dotfiles/service.go`: `Service{Store, Home, RealHome, Env, Now}` with `RepoDir`, `HomeDir`, `Guard`, `Plan`, `DefaultCloneDest`, `Clone(ctx, source, dest, out, GitOptions)`, `Register`, `Pull(ctx, dir, out, GitOptions)`, `Link(ctx, LinkOptions{Dir, DryRun, Copy, Only})`, `Unlink(ctx, UnlinkOptions{Dir, DryRun, NoRestore, Force})`; `WriteItems`/`WriteActions` (not `WriteActions(w, acts) (failed int)` alone) in `report.go`; the dotfiles lock of 3.5 is `Store.Lock` (`<ENVMGR_HOME>/dotfiles.lock`, never waits, `ErrLocked`). Docs: `.claude/docs/dotfiles.md`.

### 3.4 Existing defects that block "safe to re-run" (fix in this phase)

Found by reading; each needs a failing test first. They affect the commands today, not only the wizard.

1. **Hook block can delete user lines.** With a begin marker but no end marker, `PlanInstall` appends a second block (`internal/hook/install.go:154`, `:164-172`). The next install then matches the old begin marker with the new end marker and replaces everything between them, the user's lines included. `removeBlock` does the same on uninstall (`:116-141`). Fix: a begin marker without its own end marker before the next begin marker is `damaged`: write nothing, tell the user which line to fix.
2. **Backup record lost on re-link.** `Applied.set` replaces the whole record (`internal/dotfiles/state.go:69-75`). Deleting a link and linking again stores `Backup: ""` (`link.go:148-150`, `:177`), so `unlink` no longer restores the original. Fix: keep the old backup path when the new one is empty. When both exist, keep the **oldest** as the restore target and report the newer one.
3. **Interrupted link loses records.** The record is saved once, after all entries (`dotfiles.go:261-266`). A kill in between leaves links that `unlink` ignores and backups nothing points to. A kill between the rename and the symlink (`link.go:154-170`) leaves the destination missing. Fix: save an intent (`dest`, `src`, `mode`, `backup`) **before** the rename and confirm it after, per entry. A leftover intent is shown as `interrupted` and either completed or restored.
4. **Interrupted copy.** `copyTree` writes in place (`link.go:243-279`); a partial folder looks like a conflict next run and would be backed up as if it were the user's. Fix: copy to `<dest>.envmgr-tmp`, then rename; with the intent record a leftover temp is removed safely.
5. **Dangerous destinations.** `dest: "~"` passes (`manifest.go:139-163`), and a conflict is renamed away (`link.go:155`). Fix in `BuildPlan`, and again before each write (item 10): refuse a destination that is a filesystem root, the home folder, an ancestor of home or of a protected root, or inside a protected root.
6. **UTF-16 profile files.** Windows PowerShell 5.1 redirection can create UTF-16 profiles. `ReadFile`/`PlanInstall` treat bytes as text (`install.go:185-194`), so appending ASCII would corrupt the file. Fix: detect a UTF-16 byte order mark: report `unsupported encoding`, write nothing, show the manual line. [verify with a fixture]
7. **Hidden prompt and Ctrl-C.** `term.ReadPassword` (`config.go:58`) with the default signal handling may leave echo off after Ctrl-C [verify]. `prompt.ReadSecret` saves the terminal state and restores it on a signal.
8. **Key echoed in mintty.** `readKey` checks `IsTerminal` only (`config.go:56`), so in Git Bash it reads a plain line with no prompt and, it appears, with echo [verify]. `ReadSecret` on a Cygwin pty refuses and says to use Windows Terminal or `$ENVMGR_CONFIG_API_KEY`.
9. **A failed restore hides the backup.** When the link or copy fails, `place` ignores the error of the rename that should put the original back and clears the path (`link.go:170-175`). After a partial directory copy the destination is a non-empty folder, so that rename is expected to fail [verify per OS]: the original stays in a backup that is neither reported nor recorded (`applied.set` is not reached, `:177`). Fix: check the error; on failure keep the backup path in the `Action`, keep it in the record (item 3's intent) and print where the original is. Never delete anything to force the restore. Failing test first: a directory copy that fails half way, and an injected rename failure; both must report and record the path. Item 4 removes the usual cause, not the ignored error.
10. **Containment is only lexical, and classification goes stale.** `checkSrc` and `ExpandDest` compare strings (`manifest.go:122-131`, `:135-164`). `BuildPlan` classifies every entry before `Apply` writes any (`link.go:37-56`, `:118-139`), and `place` does not look again. Attack (follows from the code; not run): the repository commits a symlink `d -> ../.ssh`; link 1 is `~/a <- d`, link 2 is `~/a/authorized_keys <- keys`. Both preview as `missing` and inside home. Link 1 makes `~/a` lead to `~/.ssh`, so link 2 is written there. Aimed at `ENVMGR_HOME`, it can create `selected.json` and a profile with a hostile `PATH` where those files do not exist yet. Copy mode recreates the committed symlink with the same relative target (`link.go:253-258`). Released code already lets a repository name any `dest` directly; what this breaks is the preview, and the inside-home promise this plan makes for `--yes`. Fix [proposed]:
    - **Source:** `src`, with every symlink resolved, stays inside the resolved repository. In copy mode, so does every symlink inside a copied folder. Else the entry is refused.
    - **Nested destinations:** refuse the manifest when one entry's expanded `dest` lies under, or equals, another's (compared the way the file system compares names; today only the unexpanded strings must differ, `manifest.go:114-117`). Check again on resolved paths, to catch two spellings of one place.
    - **Before each write** (backup rename, creating parents, link, copy, and in `unlink` the removal and restore): inspect that entry again and fail it if its state is not the previewed one; resolve every existing parent (a dangling link or a non-folder: refuse); join the missing rest; apply item 5 and the rules here to that **real** path. Resolve again after creating parents.
    - **Protected roots:** the repository, `ENVMGR_HOME`, and the tools folder that phase 8 plans (`%LOCALAPPDATA%\envmgr\tools`, `~/.local/share/envmgr/tools`). One list, refused now, before the folder exists; phase 8 keeps it in step.
    - **`--yes`:** the real path must also be inside the resolved home. In attended runs the preview shows the real path whenever it differs from the written one.
    - [verify] Windows: whether Go's `filepath.EvalSymlinks` follows junctions, and short (8.3) names. Compare existing ancestors with `os.SameFile`, not only as strings.
    - **Limits:** a different process swapping a parent between check and write is not covered. This does not protect folders inside home such as `~/.ssh`: a repository may still name them openly, and the preview shows it.
    - **Fixture (required):** a test builds the repository above in a temp folder, in link and copy mode, with variants aimed at `ENVMGR_HOME` (`selected.json`, `profiles/x.json`) and at the tools folder; a `src` symlink leaving the repository; `~/a` already linked by an earlier run; a parent swapped between preview and apply. Nothing may be written outside the allowed paths. Symlink cases run on Linux and macOS (and Windows when links are allowed); add a junction case [verify].

    **`--yes --link` is not shipped until items 5 and 10 are fixed and the fixture passes.**

### 3.5 Packages

| Package | Content |
|---|---|
| `internal/platform` (new) | `Detect(ctx) Machine`, type below. Phase 4 extends it with `managers.go` |
| `internal/exitcode` (new) | the typed exit error of section 2 |
| `internal/prompt` (new) | terminal checks, line and menu input that honours a context, hidden input |
| `internal/setup` (new) | types of section 4, registry, runner, askers, report, lock |
| `internal/setup/steps` (new) | one file per step |
| `commands/envmgr/setup` (new) | flags and wiring only, per `instructions/add-subcommand.md`; registered in `envmgr.go:83-109` |

**`platform.Machine`** (created here, extended by phase 4, never defined twice):

```go
package platform

type Machine struct {
	OS, Arch  string // GOOS, GOARCH of this binary
	Distro    Distro // zero unless OS is linux
	WSL       bool
	Privilege Privilege
	Shells    []Shell  // empty in a simulated machine (phase 4 --target)
	Warnings  []string // what could not be read
}

type Distro struct {
	ID        string   // os-release ID; "linux" when absent
	IDLike    []string // closest first
	VersionID string   // may be empty (rolling distributions)
}

type Privilege struct {
	Root     bool   // unix: effective uid 0
	SudoUser string // SUDO_USER when Root
	Elevated bool   // windows: elevated token
}

type Shell struct {
	Kind    shell.Kind
	Variant string // "windows-powershell", "pwsh", "git-bash" or ""
	Path    string
}

func Detect(ctx context.Context) Machine // never fails; changes nothing
```

Rules, the same as phase 4 section 3.3: read `/etc/os-release`, else `/usr/lib/os-release`, never merged; parse it as data. WSL is Linux with `microsoft` in `/proc/sys/kernel/osrelease`, any case (`helpers/os.go:26-29` is case-sensitive). Phase 4 adds in the same package `ManagerInfo` and `DetectManagers(m Machine, env []string, fsys Probe)`; `Machine` itself gets no manager field.

**Lock.** `<ENVMGR_HOME>/setup.lock`, taken for any run that can write (not `--plan`). The dotfiles record uses a fixed temp name and no lock (`state.go:91-104`), so `Service.Link` and `Unlink` also take a dotfiles lock, which protects the plain commands too.

### 3.6 Runner

1. Parse flags; refuse early (code 2).
2. Run `check`; print it.
3. `Detect` every selected step; print the table. `--plan` (`Env.PlanOnly`) also calls `Prepare` with the plan asker (flag answers only; any other question is `PersonNeeded`), prints the previews, and stops. A later step's `Prepare` may run read-only external queries (phase 5: package manager queries; winget may then refresh its own cache [verify]). So "writes nothing" (G5) is promised for the home and `ENVMGR_HOME` only.
4. For each step in order: `Detect` again; not applicable: report; blocked: report and record needs a person; else `Prepare`; no operation: "already done"; else print the preview, **elevated actions first, each with what really runs**, ask `Operation.Confirmation()`, and call `Run` only after a yes (attended: given by a person). In an elevated Windows process the extra rules of section 7 apply, to `Detect` too.
5. A failed step never stops the others. Steps that depend on it show their own state from `Detect`.
6. The runner appends each result's `Restarts` to `Env.Restarts` before the next step.
7. Summary and exit code (section 2): done, already done, skipped, failed (with the command to retry), needs a person, restart reasons.

**Ctrl-C.** The runner owns the signal channel for the whole run (Ctrl-C, and on Unix SIGTERM and SIGHUP). `signal.NotifyContext` alone is not enough, because the runner must also see a second signal. The first signal cancels the context, which means **start nothing more**. It is not an order to kill what runs: each operation decides. Gopass checks and git may be stopped; **an installer is never killed** and the operation waits for it. A second signal exits at once, except while an operation holds `IO.Hold`: then envmgr only prints that it is waiting. The exit code is 130 after the report.

## 4. Step interface [proposed]

```go
package setup

type ID string

// All ids are declared in phase 3. After may name a declared id with no
// registered step (ignored); an undeclared id is a registry error.
const (
	IDCheck    ID = "check"
	IDDotfiles ID = "dotfiles"
	IDPackages ID = "packages" // registered by phase 5
	IDSecrets  ID = "secrets"  // After: dotfiles, packages
	IDLink     ID = "link"     // After: dotfiles, secrets
	IDProfiles ID = "profiles" // After: link
	IDHook     ID = "hook"     // After: profiles
)

type State int

const (
	StateTodo State = iota
	StateDone
	StatePartial       // some of it is in place, or something is damaged
	StateBlocked       // a real obstacle: counts as needs a person
	StateNotApplicable // nothing to work on
	StateUnknown       // could not tell; never treated as done
)

type Finding struct {
	State  State
	Item   string // a path, shell, profile or tool
	Detail string
	Fix    string // next command or manual instruction
}

type Status struct {
	State    State
	Summary  string
	Findings []Finding
}

// Action is one line of a preview; at most one external process.
type Action struct {
	Summary string
	Command []string // equivalent envmgr command, redacted; nil only for manual text
	// Runs is the argv of the external program that will really run, as it
	// will be executed (a sudo prefix included). Only credentials, and the
	// clone URL given to gopass, are replaced. nil when envmgr does the work
	// itself.
	Runs     []string
	Elevated bool // runs with admin or root rights, needed or inherited
	NeedsElevation bool // cannot be done without them
	Network  bool
	Backups  []string // what will be moved aside
}

type Leftover struct{ Text, Command string }

type RestartKind int

const (
	RestartShell    RestartKind = iota // a shell profile file changed
	RestartTerminal                    // PATH changed
	RestartReboot
)

type Restart struct {
	Kind   RestartKind
	Reason string
	Tools  []string // installed in this run and not found on this process's PATH
}

type Outcome int

const (
	Done Outcome = iota
	AlreadyDone
	Skipped
	Failed
	NeedsPerson
	Interrupted
)

type Result struct {
	Outcome   Outcome
	Changed   []string
	Leftovers []Leftover
	Restarts  []Restart
	Err       error
}

var ErrSkip = errors.New("skipped") // by choice, or unattended and not requested

// PersonNeeded: Prepare has nothing it may run, and a person must act.
type PersonNeeded struct {
	Reason    string
	Leftovers []Leftover
}

func (e *PersonNeeded) Error() string

type Step interface {
	ID() ID
	Title() string
	After() []ID // ordering only; the registry sorts and rejects cycles
	// Detect reads real state. No writes, prompts, network or decryption.
	Detect(ctx context.Context, env *Env) (Status, error)
	// Prepare may ask questions and run read-only queries; it writes nothing.
	// A nil Operation with a nil error means there is nothing to do.
	// ErrSkip and *PersonNeeded are not failures.
	Prepare(ctx context.Context, env *Env, st Status, ask Asker) (Operation, error)
}

type Operation interface {
	// Preview lists the actions in the order Run does them; an operation
	// with elevated actions puts them first.
	Preview() []Action
	// Confirmation is the question the runner asks after the preview. Its
	// Unattended field says whether --yes may answer it. In an attended run
	// Run is called only after a person said yes (phase 5 records approvals
	// on that basis).
	Confirmation() Question
	// Run applies the preview and nothing else. It re-checks what the preview
	// relied on and fails, writing nothing for that item, if it changed.
	// Cancelled ctx: start nothing more and return Interrupted. It never
	// kills a running installer.
	Run(ctx context.Context, term IO) Result
}

// IO is the terminal of a running operation.
type IO struct {
	// In is envmgr's own stdin file, so that sudo, git, gopass and package
	// managers can prompt. nil when Unattended: children get the null device.
	In *os.File
	// Out and Err: in production both are the os.Stderr *os.File itself,
	// never wrapped (children see a terminal when it is one) and never
	// envmgr's stdout. Interfaces only so that tests can capture them.
	Out, Err   io.Writer
	Unattended bool
	// Hold marks a child that must not be interrupted. Until release is
	// called, a second Ctrl-C does not end envmgr.
	Hold func(reason string) (release func())
}

type Question struct {
	ID   string // stable, e.g. "dotfiles.source"; flags answer by ID
	Text string
	// Unattended says --yes may answer yes: the change was requested by flag
	// and loses nothing.
	Unattended bool
}

type Choice struct{ Key, Label string }

type Asker interface {
	Confirm(ctx context.Context, q Question) (bool, error) // default is always no
	Choose(ctx context.Context, q Question, c []Choice) (string, error)
	ChooseMany(ctx context.Context, q Question, c []Choice) ([]string, error)
	Input(ctx context.Context, q Question, def string, valid func(string) error) (string, error)
	Secret(ctx context.Context, q Question) (string, error)
}

type Env struct {
	Machine    platform.Machine
	Home       string // dotfiles "~"
	Store      *profile.Store
	HookEnv    hook.Env // injectable
	Environ    []string
	Inputs     Inputs
	Unattended bool            // --yes; Prepare needs it (phase 5 builds argv from it)
	PlanOnly   bool            // --plan; Run is never called
	Restarts   []Restart       // from the steps that already ran in this run
	NewDotfilesSource bool     // this run registered or cloned the repository
	AllowElevated     bool     // --allow-elevated
	Secrets    secretcheck.Env // phase 2; tests inject a fake Gopass
}

type Inputs struct {
	Answers map[string]string // from command-line flags only
	// Added by phase 5 (the types do not exist before phase 4):
	//   Packages         *packages.Request // --from sets File, --groups sets Groups
	//   AcceptAgreements bool              // set by --accept-agreements and nothing else
	//   AcceptRepoKeys   bool              // set by --accept-repo-keys and nothing else
}
```

**The asker never reads ahead.** `internal/prompt` reads from the `*os.File` itself, one byte at a time up to the newline: no `bufio` and no shared buffered reader, so it does not swallow input meant for sudo, git, gopass or a manager. No read is left pending when `Prepare` returns. The read runs in a goroutine so that it honours the context; a read still pending after a cancel is acceptable only because nothing else is started after a cancel. Test with a pipe: send two lines, ask once, a child process must receive the second. [verify] whether Go's Windows console reader or the console itself buffers beyond the line; manual check with a real child prompt. This does not stop type-ahead: see "Pasted multi-line text" in section 8.

**Gopass install extension point.** The secrets step has one optional field, nil in phase 3, so that phase 5 can add an install offer without rewriting the step:

```go
package steps

type GopassInstaller interface {
	Prepare(ctx context.Context, env *setup.Env, ask setup.Asker) (setup.Operation, error)
}

type Secrets struct{ Install GopassInstaller }
```

**How Packages plugs in (phases 4-5).** Phase 5 adds `steps/packages.go` (`ID() IDPackages`, `After() {IDDotfiles}`); `IDSecrets` already lists it. It also adds the three `Inputs` fields and the flags `--groups`, `--from`, `--accept-agreements` and `--accept-repo-keys`. `--groups` and `--from` fill only the typed `Request`. The step asks the question `packages.groups` only when `Request.Groups` is empty and the run is attended. `Detect` runs no process; `Prepare` runs the manager queries; each `Action` sets `Runs`, `Elevated` and `Network`, elevated first [roadmap: elevated commands listed first]. Result mapping: any failure is `Failed`; else anything manual, blocked or waiting for an agreement is `NeedsPerson`; only such entries and nothing to run: `Prepare` returns `*PersonNeeded`. `IO.In`, `Out`, `Err` map onto phase 5's `install.Terminal`; the step holds `IO.Hold` while an installer runs. No change to the runner. One limit to keep: a tool installed in this run may not be on this process's `PATH` (typical on Windows). The step reports `Restart{Kind: RestartTerminal, Tools: ...}`, and the secrets step, seeing gopass in `Env.Restarts` while `secretcheck` says not installed, reports blocked with "open a new terminal and run envmgr setup again".

Phase 7 (`--from hub:`) only adds another way to load the package request.

**A new dotfiles source never installs unattended** [proposed; shared with the phase 4-5 plans, which define the record]. Without this, `setup --yes --dotfiles <someone's URL> --groups base` would install whatever ids that repository lists.

- A newly registered source needs **one review**: a person confirms the plan on a terminal. **A source registered or cloned in an unattended run drives no installs in that run**, whatever approvals exist: the step uses `Env.NewDotfilesSource` and returns `PersonNeeded` (exit 3), naming the command that reviews it. Other steps run.
- In every later unattended run, an entry from a repository package file is installed only with an approval: `<ENVMGR_HOME>/packages-approved.json` (phase 5 section 2) holds the file hash and each resolved entry that a person approved on a terminal. Both the hash and the resolved entry must match; anything else is `NeedsPerson`. So it still fails closed after the source stops being new. Any change to the file asks again.
- `--expect-plan` counts as unreviewed and is **not** an alternative. No flag pre-approves anything.
- A repository file is defined by phase 4 section 3.2 (`RepoFile`): its resolved path is inside the registered dotfiles repository, or it is, or lies inside, a destination in the dotfiles applied record, copies included. Naming it with `--from` changes nothing. FX and W2 change how that record is written; phase 4 reads it.
- Phase 3 records no approval, and registering or cloning never counts as one. The Packages step records it, in `Run` of an attended run.

## 5. The steps

`--yes` rule [roadmap]: skip and list whatever needs a person.

### check (and prerequisites)

Command shown: `envmgr setup --step check` [proposed: no separate `envmgr check`].

Reports: OS, arch, distro, WSL; admin or root; shells; `git` (version); whether `envmgr` on `PATH` is this binary; whether `ENVMGR_HOME` can be written (by permission check, no write in `--plan`); symlink right (probe in a new temp folder, removed after; Windows only); Windows PowerShell execution policy (read only).

- Missing git: show official install instructions, never install, never install a package manager [proposed, open decision 8]. Only a dotfiles **clone** or pull is blocked; registering a folder still works.
- Running binary under the system temp folder or a Go build cache (`go run`): the hook step is blocked, since the hook stores the binary's absolute path (`install.go:236-248`).
- Policy probe: run `powershell.exe -NoProfile -NonInteractive -Command Get-ExecutionPolicy` with `PSExecutionPolicyPreference` and `PSModulePath` removed from its environment, with a timeout. Failure is "unknown". [verify]

### dotfiles

| Detected | State | Offer |
|---|---|---|
| no `dotfiles.json` | todo | clone, register, skip |
| registered, folder and manifest load | done | (`--step`: pull or change) |
| registered, folder gone | partial | clone again from the saved `Source`, register another, skip |
| registered, manifest missing or invalid | partial | show the parse error and the manifest example |
| not registered, destination is a git checkout whose `origin` equals the requested source | partial | register it (covers a stop between clone and save, `dotfiles.go:141-146`) |
| destination non-empty, anything else (including a half-finished clone) | blocked | choose another folder, or remove it yourself. envmgr never deletes it (`git.go:13-17`) |
| unreadable `dotfiles.json` | unknown | show the file; never overwrite it silently |

- A checkout is "complete" when `git -C <dir> rev-parse --verify HEAD` works and the manifest loads. Detection reads config and refs only; it does not run `git status` in a folder git did not just create (repository config can name programs to run).
- **Pull is never automatic**: a re-run does not touch the network.
- `--dotfiles X` while another repository is registered: needs a person.
- Git prompts: interactive runs connect stdin and the terminal. Under `--yes` set `GIT_TERMINAL_PROMPT=0`, and SSH batch mode without overriding a user's `GIT_SSH_COMMAND` or `core.sshCommand` [verify], plus a time limit, so it cannot hang.
- `Clone` and `Pull` take a context (`git.go:31` uses `exec.Command` today).
- `--yes`: clone or register only what `--dotfiles` names.

### secrets (no install in this phase [roadmap])

[decided] by the owner (roadmap section 5): gopass first; envmgr only reads secrets.

Commands shown: `envmgr secrets status`, `envmgr secrets check`, `envmgr secrets setup` (phase 2 section 2.6).

`Detect` calls `secretcheck.Check(ctx, env.Secrets, env.Store, secretcheck.CheckOptions{})`: no decryption, never prompting. Its `Report` holds the store status, the references and the unreadable profiles. The first matching row wins.

| `Report` | State | Under `--yes` |
|---|---|---|
| `NotInstalled` and gopass named in `Env.Restarts` | with references: blocked, "open a new terminal"; without: not applicable, same note | with references: needs a person; without: skipped |
| `NotInstalled` and `Secrets.Install` set (phase 5), with or without references | to do: offer the install | without references: skipped; with them: needs a person |
| no references, no problems, `NoStore` | to do: offer store setup, skippable | skipped |
| no references, no problems, any other status | not applicable (shows how to start, or notes what is wrong) | skipped |
| `Ready`, every reference `Listed`, no problems | done | |
| references and `NotInstalled`, `UnknownVersion` or `TooOld` | blocked, with manual instructions | needs a person |
| references and `NoStore` | to do: offer store setup | needs a person |
| any reference `Missing` | partial, with `envmgr secrets ref ...` per broken one | needs a person |
| any `Report.Problems` entry | partial: name the profile and its error | needs a person |
| `Failed` or `ListUnknown` | unknown, naming it | needs a person |

- Whatever row matched, `Report.Problems` are listed, and under `--yes` any problem makes the result needs a person.
- Blocked means the runner does not call `Prepare`. `Secrets.Install` is nil in phase 3, so the second row never matches then. When it is set, `Prepare` delegates the "to do" of that row to it, in attended runs only: under `--yes` the step decides as the table says without calling it. `UnknownVersion` and `TooOld` get no install offer.
- **Invalid references** are not a `ListState` (only `ListUnknown`, `Listed`, `Missing`): the profile fails to load and arrives in `Report.Problems`. Fix text: the error (a bad reference names its variable, `internal/profile/profile_secrets.go:66-80`), the file `<ENVMGR_HOME>/profiles/<name>.json` to correct by hand, then `envmgr secrets check <name>`. It does not offer `secrets ref` for this [verify whether any command can repair a profile that does not load].
- **Nothing is decrypted** in `Detect`, `--plan` or `--yes`.
- Interactive runs may offer "try reading the references (values are never shown)": `Check` with `Decrypt: true`, `Mode: secrets.Interactive`, `Stdin` and `Stderr` set to the terminal, after the questions, with no wizard read pending.
- **Store setup** (as phase 2 section 3.3 suggests): attended only. Choose new, clone or skip. The operation builds `secrets.SetupCommand(ctx, cloneURL, opts)` with `Env: shell.CleanEnviron(env.Environ)`, attaches `IO.In`, sets the child's stdout to the stderr terminal **explicitly**, holds `IO.Hold`, then checks again. The command is built with `context.WithoutCancel`, so the first Ctrl-C does not kill a gopass the user is typing into (the terminal delivers Ctrl-C to it directly). The clone URL is not echoed, logged or stored (phase 2 section 5): preview and `Runs` show `<url>`. envmgr never touches keys; it says to bring the private key yourself.
- Install instructions: print `secretcheck.Hint(report.Status)` (phase 2 section 3.3), so the wizard, commands and tab say the same. It carries the Debian and Ubuntu note (their `gopass` package is an unrelated tool) and gives no per-OS install commands; those arrive with phase 5.
- [verify] `gopass --version` and `ls --flat` write nothing in the user's home (needed for G2 and G5); test only in the existing sandbox.

### link

Command shown: `envmgr dotfiles link [--copy]`. Preview comes from `Service.Link` with `DryRun`.

- Done: every entry is `ok`, `copied` or `skipped` (states in `internal/dotfiles/link.go:17-25`).
- Partial: any `missing`, `conflict`, `wrong-link`, interrupted intent. `src-missing` is a leftover to fix in the repository, not something to link.
- Not applicable: no repository (so skipping `dotfiles` does not become "needs a person"). With `--link` under `--yes` and still no repository: needs a person.
- A `copied` entry is not compared with its source, so the summary says "copies are not updated by this check".
- Mode: if the symlink probe failed, offer copy or "turn on Developer Mode and check again". Never switch mode silently.
- Confirmation is separate and explicit when anything will be backed up.
- `--yes` with `--link` (only once 3.4 items 5 and 10 are fixed): only entries in state `missing` whose **real** destination (3.4 item 10) is inside home. Conflicts, wrong links and outside-home destinations are listed as needing a person. Without symlink rights and without `--copy`: needs a person.

### profiles

Done: at least one readable profile. The step lists each one with: variable count, reference count, source and whether an API key is found. The lookup uses phase 2's `configsrc.FindKeyContext` with a short deadline, because the plain lookup (`internal/configsrc/keys.go:46-60`) can hang on a locked keyring (phase 2 section 1). A timeout, or a credential store that cannot be read, is "unknown", not "no key". [verify] a locked keyring may open an OS dialog even from `Detect`. No network in `Detect`.

Offers (repeat until the user chooses "done"):

1. **Create with a variable** → `envmgr set <p> <VAR> <value>`. There is no empty-profile command, so at least one variable is asked. Names are checked with `profile.ValidName`, `ValidVar`, `shell.Reserved` and re-asked. The prompt says the value is stored as plain text and offers option 3 instead. An existing variable is replaced only after a confirmation.
2. **From a config server** → `envmgr profile add <p> --from-config <app>/<env> --server <url>`, then, if no key is found, `envmgr config login ...` with hidden input, then one verify fetch. Each part is detected separately, so a re-run resumes at the missing one. An existing different source needs the same explicit choice as `--force`.
3. **Reference a gopass secret** → `envmgr secrets ref <p> <VAR> <path>`. A profile marked as written from another machine is **refused**; the wizard never offers to accept it, and prints the command to review it.

The wizard cannot activate a profile in the current shell; it prints the line to run (`shell.EvalCommand`). `--yes`: does nothing; lists profiles that lack a key.

### hook

Command shown: `envmgr hook <shell> --install`.

State per file (`hook.Inspect`):

| File state | Meaning | Action |
|---|---|---|
| absent / no block | | create / append |
| current | `PlanInstall` would change nothing | none |
| stale | block differs (old binary path, old format) | replace block |
| manual | no markers, but a non-comment line already runs `envmgr hook` | leave it; do not add a second one |
| damaged | unbalanced or repeated markers | write nothing; show lines |
| unsupported encoding / unreadable | | write nothing; show the manual line |

- Step state: done when every file of every **selected** shell is current or manual. A shell never selected is not a defect; the detail lists it. Without a selection, "done" means at least one supported shell is current and none is stale or damaged.
- PowerShell on Windows has two profile files (`install.go:56-65`); one of two is `partial`.
- Apply re-reads each file and refuses if it differs from `Change.Before`. Write a one-time backup `<file>.envmgr-bak-<time>` before the first change to an existing file [proposed; `Apply` makes none today, `install.go:198-224`].
  **Built** (`hook.ApplyChange`, section 3.3): re-reads and refuses with `ErrChangedOnDisk`; nothing is done when the file already holds `Change.After` (a second path to the same file). The backup name **differs from this plan**: `<file>.envmgr-hook-bak-<UTC yyyymmdd-hhmmss>` (`hook.BackupInfix`), not `<file>.envmgr-bak-<time>`, so that a dotfiles backup (`<dest>.envmgr-bak-...`) is never taken for it. Made once per file (none when any backup exists), never partial, and when it cannot be written the profile is not written. The `manual` state is detected but install still appends a block there; the wizard must decide "leave it" itself. `unreadable` is a state of its own (`StateUnreadable`).
- **Profile file inside the dotfiles repository** (linked by the previous step): `Apply` writes through the link (`install.go:205-210`), so a block with this machine's path would change the repository, could make `dotfiles pull` fail, and would flip between machines. The wizard detects it, explains, and offers: skip (add a portable line to the repository yourself), or write anyway. Default skip. `--yes`: needs a person.
- Restricted execution policy: warn that Windows PowerShell will print an error at each start; default no for the 5.1 file; never change the policy [proposed]. Installing only the 7 file needs a per-file selection in `hook.PlanFiles` (the command keeps installing both).
- Order note: the hook should come after prompt frameworks; appending at the end does that.
- `--yes`: only shells named in `--hook`.

### "New shell needed"

A program cannot change the shell that started it. The summary says it only for something **this run** changed, with the reason (`Restart.Kind`; phase 5 adds the reboot case):

- a hook block was written or changed: open a new shell of that kind, or reload (`. $PROFILE`, `source ~/.bashrc`);
- later, `PATH` changed (an install): open a new **terminal window**; on Windows an already running terminal app may keep the old `PATH` [verify].

The wizard cannot tell whether the current shell already has the hook loaded (the hook defines shell functions, `internal/hook/hook.go:83-101`, `:159-193`, not exported variables). It says so and does not guess. The same applies after `install.ps1` or `install.sh` (`install.sh:100-106`): if `envmgr` is not on `PATH`, check reports it.

## 6. What phase 3 uses from phase 2

The wizard depends on phase 2 because phase 2 creates `internal/secretcheck` (its section 3.3 names this wizard as a user), `secrets.SetupCommand` and `configsrc.FindKeyContext`; writing them twice would give two sets of checks. So phase 3 writes no check code of its own. The roadmap phase table lists only phase 1 as what phase 3 needs; it should add 2 [proposed].

| From phase 2 | Used for |
|---|---|
| `secretcheck.Env{Gopass, Environ}` | `setup.Env.Secrets`; `Environ` = `Env.Environ`; tests inject a fake `Gopass` (`Probe`, `Verify`) |
| `secretcheck.Check`, `CheckOptions`, `Report` | `Detect` (zero options) and the opt-in decrypt test |
| `StoreStatus` and states `Ready`, `NotInstalled`, `UnknownVersion`, `TooOld`, `NoStore`, `Failed` | read through `Report.Status` |
| `secretcheck.Hint` | text for a state that is not `Ready` |
| `secretcheck.Status`, `Paths`, `References` | not called separately: `Check` returns status, references and problems |
| `(*secrets.Gopass).Probe` / `Verify` | only through `secretcheck` |
| `secrets.SetupCommand` | store setup |
| `secretcheck.Installer`, `InstallPlan` | not used by phase 3 |
| `configsrc.FindKeyContext` | profiles `Detect` |
| commands `secrets status`, `check [--decrypt]`, `setup [--clone]` | shown as the equivalent commands |

`secretcheck` applies `shell.CleanEnviron` itself. For `SetupCommand` the wizard passes an already cleaned environment too (cleaning twice is harmless). `Check` applies `secrets.WithCancelSignals` while gopass runs, so Ctrl-C during `Detect` leaves no gopass behind; the runner's own signal handling still sees the signal.

One limit in the declared API (phase 2 section 3.3): an invalid reference has no state or field of its own. It arrives as `Problem{Profile, Err}`, so the wizard's fix is per profile, and the variable is known only from the error text. [proposed] That is enough, and no change to phase 2 is required; no other gap was found. If implementation finds one, it is added to phase 2's package, not copied into the wizard.

`profileops.SaveReference` (section 3.3) comes after phase 2, whose TUI writes references on its own (its section 2.4). W3 moves the CLI logic. Phase 2 section 3.3 asks that, for the TUI to move to it later, the function accepts a precondition: save only if the names being replaced did not change since the confirmation. W3 includes that option; moving the TUI is a follow-up, not a condition.

## 7. Security

- **No new privilege.** Nothing in phase 3 elevates or needs admin. Hosts are never applied by the wizard. It never changes execution policy, Developer Mode, or registry `PATH`.
- **Root.** Unix with `euid 0` and `SUDO_USER` set: refuse (exit 2), with no override, the same rule as phase 5 section 3.5: files in the user's home would become root-owned, and package managers would act for the wrong user [roadmap: do not run the whole wizard as root]. Plain root without `SUDO_USER` (containers, CI): warn and continue [proposed].
- **Elevated Windows process** [proposed; phases 4-5 apply the same]. Run only what needs elevation; refuse, or separately confirm, everything else.
  - **Every action line shows "runs as administrator"**, envmgr's own file writes included, in previews, `--plan` and the summary (`Action.Elevated`).
  - No phase 3 action strictly needs elevation (`NeedsElevation` is false; symlinks without Developer Mode have the copy mode as the alternative). So each step's confirmation (`Operation.Confirmation()`) says that **everything listed runs as administrator**, defaults to no, and is `Question.Unattended` only when `Env.AllowElevated` is set and the step's normal rules also allow `--yes` to answer it. It is one confirmation per step, listing every action, not one per action: a second prompt over the same list would authorize nothing more. Declining is a skip. The advice shown first is: run again in a normal terminal.
  - **Nothing found through `PATH` or in a user-writable folder runs elevated before a yes**, queries included. Before the first such check (git, gopass) one question lists them and asks (default no); until then those states are "unknown: not checked as administrator". The same holds for `--plan`, whose plan asker answers no. A fixed program that only administrators can write may run [verify per program].
  - The Packages step asks `packages.elevated` before its queries unless `Env.AllowElevated` is set (phase 5 section 3.5), and the install then has its own confirmation listing the entries. **Both stay:** the first authorizes running programs before the plan can be known; the second authorizes the changes in that plan. A yes covers what its question named, never a later step.
  - Under `--yes` nothing can be confirmed: those actions and checks are refused and listed as needing a person (exit 3), unless `--allow-elevated` was given. With the flag the lines are still marked.
  - Files created this way may get another owner or other access rights [verify]; the summary says to check.
- **A dotfiles repository is untrusted until the user reads it.** Linking can put code in files a shell runs at start. So: always show every destination before linking; refuse the dangerous destinations and the escapes of 3.4 items 5 and 10; `--yes` stays inside the resolved home and replaces nothing. It never drives an unattended package install without a recorded approval, and never in the run that registered it (section 4). State this limit in the docs: `--yes --link` with a repository means trusting it.
- **Clone source.** Passed after `--` with no shell (`git.go:18`). Git's default rules for transports that run commands (`ext::`) are relied on, not changed [verify against git docs, and test that such a source runs nothing]. Redact URL credentials in every printed command; `dotfiles.json` keeps what the command keeps today.
- **Printed text** from manifests, profile files, paths and tool output is escaped when it holds control or format characters, so it cannot rewrite the preview.
- **Secrets.** No value is printed, logged or kept after the check. API keys come only from hidden input or the existing environment variable, never a flag. The summary holds names and paths only.
- **Parents.** `setup` is a local command; no remote operation is added [roadmap: pairing stays out]. [decided] A parent gets no access to secret references; the wizard changes nothing there.
- **`--from` content (phases 4, 5, 7) is untrusted input.** Rules the interface enforces or later phases must keep [proposed]: `--from` sets only the package file input of `Inputs.Packages`: `File` for a local file, or `Content` for bytes that are not on disk (phase 4 section 3.2), never both (with the trust fields phase 5 section 4 fills for it); the file's content reaches only the typed package types of phase 4, never `Answers`, `AcceptAgreements`, `AcceptRepoKeys`, `AllowElevated` or an approval, so a file cannot answer a wizard question, choose a dotfiles source, pick a shell or confirm anything; strict schema (unknown keys rejected), size limit, names matched against a pattern before they reach any command line; no scripts, commands or URLs to run; the full plan is always shown; someone else's file (remote, `hub:`, or carrying `origin`) is never installed unattended, and `--from` such a file with `--yes` is refused with exit 2 (phase 5 section 4).
- **Where a package file came from** is decided by phases 4-5: an `origin` key inside the file can only lower trust, and only `envmgr packages adopt`, which shows the whole file and needs a person, removes it (phase 4 section 4.4). The wizard relies on their result: it never raises trust, never adopts, never edits that key, and neither typing a path on the command line nor finding the file in a dotfiles repository raises it.

## 8. Cases to handle

| Case | Behaviour |
|---|---|
| No terminal on stdin, no `--yes`/`--plan` (CI, `curl \| sh`) | exit 2 with the two options |
| stderr redirected, stdin a terminal | prompts would be invisible: same refusal |
| End of input (Ctrl-D, Ctrl-Z) at a prompt | quit; never read as yes or as a default |
| Ctrl-C at a prompt | the read honours the context (read in a goroutine); terminal restored; summary of what was done; exit 130 |
| Ctrl-C during an installer (phase 5) | nothing more starts; envmgr waits for the installer and never kills it; then the report, code 130 |
| Ctrl-C during git | context cancels git; next run sees the states of the dotfiles table. Whether git removes a partial clone is not relied on |
| Ctrl-C during link | finish or roll back the current entry, then stop; intent record covers a hard kill |
| Ctrl-C during hook or profile write | writes are temp file plus rename; either old or new content. A leftover `.envmgr-tmp` is ignored and overwritten |
| Ctrl-C during a secret check | the cancelled context goes to `secretcheck`, which must stop gopass and its children (test it) |
| Second Ctrl-C | exit at once, after restoring the terminal; while `IO.Hold` is held (installer, `gopass setup`) envmgr only says it is waiting |
| A step fails | report, continue, exit 1, print the retry command |
| A step panics | not recovered; the journal and atomic writes keep state safe |
| Two runs at once | second exits 2 (lock) |
| Windows PowerShell vs PowerShell 7 | both profile files; policy checked for 5.1; [verify] whether 7 needs its own check |
| Git Bash | `shell.Detect` always says PowerShell on Windows (`shell.go:68-71`), so the wizard does not rely on it: it lists the shells found and asks. `MSYSTEM` preselects bash. mintty: hidden input refused (3.4 item 8). [verify] Ctrl-C reaches a native program in mintty; [verify] a login Git Bash loads `.bashrc` |
| macOS bash | login shells may not read `.bashrc`: detect and report, do not edit `.bash_profile` in this phase |
| cmd | no hook; say so |
| WSL | a separate Linux machine: own home, `ENVMGR_HOME`, hook and gopass; it does not follow the Windows tray. Warn when the repository is under `/mnt/` |
| `ENVMGR_HOME` set | used; check prints it, and warns that a new shell without it sees another home |
| Pasted multi-line text | extra lines could answer later questions. Confirmations default to no and accept only `y` or `yes`; invalid menu input re-asks, and three invalid answers skip the step. Remaining limit: a pasted `y` counts |

## 9. Bare `envmgr` on a fresh machine [roadmap: offer, never force]

Today a bare `envmgr` in a terminal opens the TUI (`commands/envmgr/envmgr.go:111-124`, `tui.go:38-40`). [proposed] Offer only when stdin, stderr **and stdout** are terminals (a captured stdout means `eval`), there are no profiles, no `dotfiles.json`, and no `<ENVMGR_HOME>/setup-offer.json`. Ask `New here? Run the setup wizard? [y/N]` on stderr. Either answer writes the marker, so it is asked once; no opens the TUI as before. Any detection error: no offer. `install.sh` and `install.ps1` end with "next: run envmgr setup" and never start it themselves.

## 10. Test plan

Rule: tests use temp homes, a temp `ENVMGR_HOME`, an injected `hook.Env` and a controlled `PATH`. On Windows the Documents folder comes from the system, not from environment variables (`internal/hook/documents_windows.go:9-15`), so **no test may use `CurrentEnv()`** outside the gated e2e.

- **Regression tests first** for 3.4, items 1 to 6, 9 and 10 (with item 10's fixture), each failing on today's code.
- **Extraction:** existing command tests pass unchanged; new tests on the moved functions.
- **Steps:** table tests of `Detect` for every row of section 5; after `Run`, `Detect` says done and `Prepare` returns no operation (the idempotence contract, one shared test run over all registered steps, so Packages gets it too); `Detect` and `Prepare` leave a snapshot unchanged.
- **Fault injection (G4):** a hook function in `dotfiles` and `hook` writes stops after each stage (intent, rename, link, confirm, temp write); the next run converges and `unlink` still restores originals.
- **Runner:** scripted `Asker`; order and `After` cycles; one failure does not stop the rest; all exit codes; cancel at every question; the unattended asker returns `PersonNeeded` for anything not marked; `--plan` never calls `Run` (a fake step panics if it does).
- **User mistakes:** wrong menu key, empty answer, "yess", end of input; invalid profile name or `ENVMGR_` variable, re-asked; URL typo (git fails, step fails, rerun works); a folder with no manifest; clone destination equal to home; a file as destination; deleting a link, then rerunning; editing inside the hook block (stale, previewed before replacing); deleting the end marker; running under `sudo` (refused); piping input; two wizards; moving the binary then rerunning; choosing a shell that is not installed; an API key pasted into a name prompt (the error must not repeat the input at that prompt).
- **Interface contracts:** the two-line pipe test of the asker; `Action.Runs` equals the argv a fake program received (redactions aside); after a cancel during a held fake installer, two signals included, it runs to the end and nothing else starts; exit code precedence.
- **Secrets:** a fake `secretcheck.Gopass`, plus fake gopass via `resolvetest` for argv; every table row; no `show` call in `Detect`, `--plan`, `--yes` (assert argv); no value in any output.
- **Security:** elevated process (injected `Machine`): no `PATH` program before confirmation, `--yes` without `--allow-elevated` writes nothing and exits 3, every line marked; secrets rows with `Install` set; a new dotfiles source gives no unattended package action even when an approval exists, and an unapproved one gives none on later runs (contract test, completed in phase 5); the runner never calls `Run` in an attended run without a person's yes to `Confirmation()`; hostile manifest (home, root, ancestors, escape sequences in names); `ext::` source; URL with token never printed.
- **e2e:** `scripts/ci/setup-e2e.sh` and `.ps1`, as section 1.

## 11. Work packages

Each file has one owner at a time. A package edits only its files. FX, W1, W2 and W4 **do not need phase 2**; W3, W5, W6 and everything after them do. Line numbers in this plan are those before phase 2; re-read the files phase 2 changed.

| # | Content | Owns | Needs | Accepted when |
|---|---|---|---|---|
| FX | **Standalone fix PR**, can land at any time: 3.4 items 1-6, 9, 10. Two developers: hook (1, 6), dotfiles (2-5, 9, 10) | `internal/hook/install.go`, new fix files and tests, the existing `internal/hook/hook_test.go`; `commands/envmgr/hook/*`; `internal/dotfiles/*`; `commands/envmgr/dotfiles/*` | none | each regression failed before and passes after, item 10's fixture included; Linux (symlinks) and Windows (`--copy`); hook goldens unchanged; old record files load |
| W1 | Hook extraction; backups, per-file plan | `internal/hook/install.go`, new `manage.go` and its tests; `commands/envmgr/hook/*` | FX | command output unchanged except new states; goldens unchanged |
| W2 | Dotfiles service, context, lock | `internal/dotfiles/*`, `commands/envmgr/dotfiles/*` | FX | FX tests still pass; command tests pass |
| W3 | Profile operations and hidden input, fixes 7, 8 | `internal/profileops/*`, `internal/prompt/secret*.go`, new `internal/profile/replace.go`; `commands/envmgr/{set,config,profile/add,secrets/ref}` | phase 2 merged, W5 | existing command tests pass unchanged |
| W4 | Machine detection (type of section 3.5) | `internal/platform/*` (phase 4 later adds `managers*.go` and `testdata`) | none | parsing tests for six distro fixtures, the `/usr/lib/os-release` fallback, WSL1, WSL2 |
| W5 | Core: exit codes, line and menu input, types, registry, runner, askers (the hidden-input reader is injected; nil gives `PersonNeeded`; W7 wires W3's), report, lock | `internal/exitcode/*`, `main.go`, `internal/prompt/*` except `secret*.go`, `internal/setup/*.go` | phase 2 (`secretcheck` types), W4 | exit error honoured by `main`; runner tests with fake steps, all exit codes; two-line pipe test |
| W6 | The steps | `internal/setup/steps/*` (phase 5 later adds `packages*.go` and sets `Secrets.Install`) | phase 2, W1-W5 | section 5 tables and the idempotence contract |
| W7 | Command, bare offer, installer messages | `commands/envmgr/setup/*`, `commands/envmgr/envmgr.go` and its tests, `scripts/install.sh`, `scripts/install.ps1` | W5, W6 (so FX: no `--yes --link` without it) | flag matrix, exit codes, no-terminal refusal |
| W8 | e2e and CI job | `scripts/ci/setup-e2e.*`, `.github/workflows/ci.yml` (shared with other phases: merge in turn) | W7 | G1-G7 green on all listed systems |
| W9 | Docs: new `docs/setup.md`, `instructions/setup-wizard.md`, both indexes; update `docs/dotfiles.md`, `tray.md`, `config-server.md`, `instructions/add-subcommand.md` if needed, README, `CLAUDE.md`, `CHANGELOG.md`, roadmap status; manual check results | docs only | all (FX updates `docs/dotfiles.md`, `tray.md` and `CHANGELOG.md` for its own changes) | manual list of section 1 run or marked not run |

**Hook tests and phase 2.** [proposed] FX lands first. It owns the existing hook tests; phase 2 WP B adds only its own new `internal/hook/roundtrip_budget_test.go` and edits no golden or `testdata` file (phase 2 section 7, which says either order works). If B lands first after all, FX does not touch B's file, and whoever merges second adapts it if a shared helper changed. W1 starts after FX and does not edit B's file.

FX, W4 and the extraction in W1 and W2 can proceed in parallel with phase 2.

Phase 3 is done when W8 is green and the manual results are written down.

### 11.1 Smallest useful version [proposed]

1. **The data-loss and containment fixes (FX)**, released on their own: they fix today's commands.
2. **A wizard with plain prompts for `check`, `dotfiles`, `link` and `hook`.** `secrets` and `profiles` are **status only**: they show what `Detect` found and the command to run, ask nothing and write nothing (findings that need a person still give exit 3 under `--yes`).

Step 2 needs W1, W2, W4, W5, the four full steps and two status steps from W6, and W7 to W9 cut to match. It needs no `profileops` and no hidden prompt (W3). From phase 2 it needs `secretcheck.Check` and `Hint`, and `configsrc.FindKeyContext` for the key status; phase 2's own smallest version (its section 7.1) includes the checks and the bounded hook. Offering `gopass setup`, creating profiles and storing keys follow.

## 12. Not included

Packages step, `--from`, `--groups`, `--accept-agreements` (phase 5), catalog (phase 4); installing git, gopass or any package manager; envmgr creating a gopass store itself (the wizard only starts gopass's own setup or clone), keys; full-screen wizard UI or a TUI tab; applying hosts, tray autostart; parent/child pairing [roadmap]; `dotfiles adopt`; removing anything (no "undo setup": use `dotfiles unlink` and `hook --uninstall`); editing `.bash_profile`; remembering skipped steps or per-machine groups; `hub:` and publishing (phase 7).

## 13. Open questions for the owner

1. **Open decision 7: plain prompts or full-screen?** [recommend plain prompts: SSH, containers, readable git and installer output, testable with a scripted asker]
2. **Open decision 8: may the wizard install a package manager?** [recommend no: show official instructions and wait. In phase 3 the same applies to git and gopass; it installs nothing]
3. Exit code 3 for "needs a person"? [recommend yes: scripts can tell complete from incomplete]
4. Hook target is a file inside the dotfiles repository: skip by default? [recommend yes; later consider a portable block without an absolute path]
5. Windows PowerShell policy blocks scripts: default to not writing the 5.1 profile? [recommend yes, with the explanation; never change the policy]
6. Refuse under `sudo` with no override (as phase 5), and allow plain root? [recommend yes]
7. Offer the wizard once on bare `envmgr`? [recommend yes, once, marker file]
8. Fix the defects of 3.4 (items 1-6, 9, 10) as a separate, earlier pull request (FX)? [recommend yes, and in the next release]
9. One-time backup of a shell profile before editing it, also for `hook --install`? [recommend yes]
10. `--yes --link` only inside home and only missing entries? [recommend yes]
11. Elevated Windows under `--yes`: refuse unless `--allow-elevated` is given? [recommend yes: CI runners and machines with UAC off are always elevated, so with no flag they could not use `--yes`. The stricter choice is no flag]

## 14. Differences from the code (2026-11-29)

Found while documenting the built version; the code holds, `.claude/docs/setup.md` describes it.

- **Checkout detection** reads `.git` files (`config`, `HEAD`, loose and packed refs) and runs no git at all, instead of `git rev-parse --verify HEAD` (section 5, dotfiles). A `.git` file (worktree, submodule) is not read.
- **Types** gained: the outcome `NotNeeded` (runner only), `ErrQuit`, `SecretReader`, the `ProgramUser` interface (`Programs()`), `Env.ProgramsNotAllowed` and `Env.Explicit` (`StepExplicit`, used for the pull/change offer of `--step dotfiles`).
- **check runs only when selected**: `--step` without `check` leaves it out (section 3.6 step 2 runs it always). It has no operation; its findings print first, and its fixes are listed under `by hand` without changing the exit code.
- **Exit 2** also covers a declared id with no step (`--step packages`).
- **Hidden reader** (third update): the command makes one `prompt.Reader` of stdin (`Options.Input`) and a `prompt.NewSecretReader` over it (`Options.Secret`), so line, menu and hidden answers share one reader. Once echo is off it discards what was typed before the prompt (with a note, except a partial line on a Unix tty) and refuses a line at the terminal's line limit; neither is in this plan. `config login` gets the same.
- **Elevated programs question** also lists the System32 `powershell.exe` (the policy probe), not only git and gopass.
- **Lock** is also not taken for `--yes` in an elevated Windows process without `--allow-elevated` (it cannot write).
- **Policy probe** goes further than section 5: `PSModulePath` is set to the System32 modules folder (not removed), the Security module is imported by full path with auto-loading off, and `PSModuleAnalysisCachePath`, `DEVPATH`, `COR_*`, `CORECLR_*`, `COMPLUS_*`, `DOTNET_*` and `APPDOMAIN*` are removed too.
- **`ENVMGR_HOME` writability** is not checked on Windows (`write access not checked on Windows`).
- **Hook under `--yes`** writes only files whose real location is inside the home or Documents folder, or in the file's own folder when `ZDOTDIR`/`XDG_CONFIG_HOME` place it outside them; a profile path whose links lead to the network is not read. Not in this plan.
- **Profiles status**: partial when a profile does not load or lacks an API key, unknown when the key lookup could not tell (3 s), to do when there is none or a config-server profile was never fetched on this machine (no offline copy), done otherwise (section 5 says done with at least one readable profile).
- **Profiles offers** (third update): answers only plan; one preview lists every change and one confirmation (`profiles.confirm`) covers them. Writes go through `profileops` with preconditions. Before the key is saved and before the fetch, the source must still be the confirmed one, and the fetch uses the confirmed source, not what the file holds by then. Answering the config-server offer again for the same profile replaces the earlier answer. A `gopass ls --flat` miss is read through `secretcheck.Paths`, not `profileops.WarnIfNotListed`; `gopass` is listed for the elevated question when a reference is offered.
- **Secrets offers** (third update): gopass's stdout **and** stderr go to the stderr terminal; the read test (`secrets.read`, default no) is offered on every attended run where every reference is listed.
- **Known limits** of the offers are listed in `.claude/docs/setup.md` ("Not done / limits"), for example: declining a second `Replace its source?` drops the change planned earlier for that profile; on Windows two profile names differing only in case are planned as two changes and the second fails.
- **Git Bash**: `MSYSTEM` does not preselect bash (section 8); the shell menu lists the shells found.
- **Unattended clone** has a 15 minute limit.
- **Bug found:** `--plan --link` where symlinks are not allowed fails the link step (`the value given for "link.mode" is not one of the choices`, exit 1): the plan asker gets the `link.mode` flag answer for the copy/Developer Mode menu, whose keys are `1`, `2`, `s`. Fixed: `--plan` now reports that a person is needed, as `--yes` does.
