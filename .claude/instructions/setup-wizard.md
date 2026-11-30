# Run, test and extend the setup wizard

What the wizard does and why: `.claude/docs/setup.md`. Plan: `.claude/plans/phase-3-setup-wizard.md`.

## Run it

```bash
envmgr setup --plan                 # report on stdout, writes nothing; start here
envmgr setup                        # guided: preview and a y/N before each change
envmgr setup --step dotfiles        # one step; on a registered repo it offers pull or change
envmgr setup --step check,link      # several steps (or repeat --step)
envmgr setup --skip hook            # all but these
envmgr setup --yes --dotfiles git@github.com:you/dotfiles.git --link --hook bash
envmgr setup --step packages --groups base     # install groups of your package file (asks first)
envmgr setup --yes --step packages --groups base --accept-agreements   # unattended, after one reviewed run
```

- Packages: `--groups` names the groups; `--from <file>` picks a package file on this machine; `--accept-agreements` (winget, choco) and `--accept-repo-keys` (dnf, pacman) are never implied by `--yes`. Under `--yes` the step installs only `--groups`, never from someone else's file (`--yes --from` such a file is exit 2), from a dotfiles repository file only what you approved by confirming a run of the same file on this machine, and nothing from a repository registered in the same run. Without `--groups`, `--yes` skips the step. Details: `.claude/docs/setup.md` ("packages states", "packages under `--yes`"), `.claude/docs/packages.md`.
- gopass: when gopass is not installed, an attended run offers to install it (`secrets.install`, the same install as `envmgr secrets install`); `--yes` and `--plan` never install it.
- A release build installs with apt, dnf and pacman (their preflights were proven in local containers on 2026-11-29), but the wizard's Packages step itself has not run against a real package manager yet. On a fresh apt system run `sudo apt-get update` first: the step has no `--refresh`.

- Attended runs need stdin and stderr to be terminals; in CI use `--plan` or `--yes` with flags.
- `--yes` does only what a flag asked for. Without `--link`/`--copy` nothing is linked; without `--hook` no profile file is written. `--link` links only missing entries inside home and never backs anything up: run attended for conflicts.
- Without Developer Mode on Windows, pass `--copy` (or answer "copy instead").
- Exit 3 means "something needs a person": read the `by hand` lines of the summary.
- Elevated Windows terminal: run from a normal one. With `--yes` there, `--allow-elevated` is needed for anything to change.

## Test it safely

The wizard touches real files: dotfiles destinations under the home, `ENVMGR_HOME`, and shell profile files. **On Windows the hook step writes the real PowerShell profiles**: their folder comes from the system's Documents folder, not from an environment variable, so a temp `USERPROFILE` does not move them. So:

- Real runs without `--plan` only in an isolated home: a throwaway VM, Windows Sandbox, a container, or Go tests that inject `hook.Env` (`setup.Env.HookEnv`). Never on your own account.
- On your own machine use only `--help` and `--plan` with temp folders, and leave out `hook` (plan runs of `hook` still read your profile files): `--plan --step check,dotfiles,link`.
- **gopass**: the `secrets` step runs `secretcheck.Check`, which runs a real `gopass` found on `PATH` (the injected `secretcheck.Env.Gopass` is nil in production); an attended run can also start `gopass setup`/`gopass clone` and, after a yes, read every reference. Do not select `secrets` (`--step` without it) or remove gopass from `PATH` for the run. Tests inject a fake: `setup.Env.Secrets.Gopass` (`secretcheck.Gopass`, see `fakeGopass` in `internal/setup/steps/helpers_test.go` and `notInstalledGopass` in `commands/envmgr/setup/setup_test.go`, which fails if the real one is used). Tests that check argv use the built fake binary instead (`f.useFakeBin` in `internal/setup/steps/offer_helpers_test.go`, PATH holding only the fake); the fixture's `runSetup` fails a test that starts gopass without asking for it.
- **Package managers**: the `packages` step's `Prepare` (also under `--plan`) asks the real managers read-only questions, and a confirmed run installs real packages with sudo; the attended gopass install does the same. On your own machine leave `packages` out (`--skip packages`, or `--step` without it) and do not confirm the gopass install offer. Tests inject a fake engine host (`steps.Packages{Service, Host}`; `NewGopassInstaller` shares it) and never reach a real manager; real installs only on throwaway machines (`.claude/instructions/packages.md`).
- **OS credential store**: the `profiles` step looks API keys up for config-server profiles (`configsrc.FindKeyContext`, read only, 3 s) even under `--plan`, and an attended run stores a typed key there. On your own machine leave `profiles` out of a plan run when you have such profiles, or use a temp `ENVMGR_HOME` without them. Tests inject `steps.Options.FindKey`/`SaveKey` (the command: `deps.findKey`/`saveKey`) and call `keyring.MockInit()` in `TestMain`, so nothing reaches the real store.

PowerShell, plan only, with temp folders (`$S` any new temp folder):

```powershell
$env:Path = (($env:Path -split ';') | Where-Object { $_ -and -not (Test-Path (Join-Path $_ 'gopass.exe')) -and -not (Test-Path (Join-Path $_ 'gopass.cmd')) -and -not (Test-Path (Join-Path $_ 'gopass.bat')) }) -join ';'
New-Item -ItemType Directory -Force "$S\home\Documents","$S\emh","$S\appdata","$S\localappdata" | Out-Null
$env:ENVMGR_HOME="$S\emh"; $env:USERPROFILE="$S\home"; $env:HOME="$S\home"; $env:APPDATA="$S\appdata"; $env:LOCALAPPDATA="$S\localappdata"
go run -buildvcs=false . setup --plan --step check,dotfiles,link --home "$S\home"
```

- `go run` (or a binary in the temp folder) makes `check` report a temporary build and blocks the hook step; that is expected.
- To see the link step, write a repository and `dotfiles.json` by hand in the temp folders: `$S\home\repo\.dotfiles.config.json` with a `links` section, and `$S\emh\dotfiles.json` holding `{"dir": "<that repo>"}`. Put a file at one destination to see a conflict and its `Moves aside:` line.
- Seen on Windows: with `USERPROFILE` pointing at a new folder, an empty `AppData\Roaming` appeared in it during a `--plan` run. envmgr writes nothing there; a child process it starts (git or powershell.exe) is the likely source. Compare `ENVMGR_HOME` and the home before and after to check "writes nothing".

Go tests (no real home, no real gopass, temp everything):

```bash
go test -buildvcs=false ./internal/setup/... ./commands/envmgr/setup ./internal/prompt ./internal/exitcode ./internal/profileops
go test -buildvcs=false -tags envmgr_preflightprobe ./internal/setup/steps   # the probe build (no extra cases since apt is proven)
```

- Step tests use `newFixture` (`internal/setup/steps/helpers_test.go`): a temp home and `ENVMGR_HOME`, `HOME`/`USERPROFILE`/`XDG_*`/`GIT_*`/`ENVMGR_*`/`GOPASS*` cleaned from the environment, a fake gopass, faked probes (`system`: `lookPath`, `output`, `symlinks`, `tempDir`) and a local bare git repository. No test may use `hook.CurrentEnv()`.
- Symlink cases skip on Windows without Developer Mode; run them in WSL with a temp `HOME`.
- Attended offers: `f.termAsker(input)` is the real terminal asker over a pipe, with a stand-in hidden reader (`pipeSecret`) that reads through the same `prompt.Reader`; `f.hidden` wires the same into `f.run`/`f.runOnly` (as the command does with `Options.Input` and `Options.Secret`). `failAsker` fails on any question (for `--yes` and `--plan`). The config-server fetch uses a loopback `httptest` server (plain http is allowed for loopback hosts), never a real server.
- An API key or value must never be printed: assert with `mustNotContain` on stderr, stdout, the preview text, the result and the files written.

Manual checks still outstanding (plan section 1): Windows Terminal with PowerShell 5.1 and 7, Git Bash/mintty, WSL, Ctrl-C at each prompt, a fresh Windows VM (default policy, no Developer Mode, OneDrive Documents), macOS, a git clone over SSH asking for a passphrase; for the secrets and profiles steps, in a throwaway account or VM only: the hidden API key prompt on a real console and tty (echo off, Ctrl-C restores it, a second Ctrl-C exits with echo back), mintty refusing it, text typed before the hidden prompt discarded and an over-long line refused (tested on a Linux pty only), `gopass setup` and `gopass clone` handed the terminal (Ctrl-C reaches gopass, envmgr waits), the read test with a real pinentry. Write results here when run.

## Add a step

1. Pick a declared id in `internal/setup/types.go` (every declared id now has a step). A new id must be added to the constants and to `declared` in `registry.go` (the run order).
2. Create `internal/setup/steps/<id>.go` with a type holding `d *deps`, implementing `setup.Step`: `ID`, `Title`, `After` (only for ordering), `Detect` (reads only: no writes, prompts, network or decryption), `Prepare` (asks through the `Asker` only, writes nothing; return nil for nothing to do, `skipf(...)` to skip with a reason, `*setup.PersonNeeded` with leftovers when a person must act, and pass `setup.ErrQuit` on).
3. If `Detect` or `Prepare` runs a program from `PATH` or a user-writable folder, implement `Programs() []string` and honour `env.ProgramsNotAllowed` (report `unknown: not checked as administrator`). Run programs through the `system` probes (time limit, no stdin, empty working folder) so tests can fake them.
   Under `env.PlanOnly` or `env.Unattended` a step that only offers something must not ask at all (decide from the state; never pass a flag value into a menu that is not that flag's question). A note that is not a question goes through `note(ask, ...)` (`setup.Noter`). Hidden input only through `ask.Secret`; treat `*setup.PersonNeeded` from it as "a person must do this" and name the command.
4. Return an `Operation`: `Preview()` with at least one `setup.Action` (`Command` = the equivalent envmgr command, `Runs` = the external argv that really runs, `Backups`, `Network`, `Elevated: elevated(env)`), `Confirmation()` with a stable `Question.ID` and `Unattended: true` only when a flag requested exactly this and nothing is lost, and `Run(ctx, term)` that checks again what the preview relied on and writes nothing for an item that changed.
5. A flag: add an `Answer*` constant in `steps.go`, the flag in `commands/envmgr/setup/setup.go` (`defineFlags`) and its parsing in `flags.go` (only when `changed`, empty values refused). Look the answer up with `answer(env, id)` before asking.
6. Register it in `newSteps` (`steps.go`) and update the `Steps:` line and flag help in `commands/envmgr/setup/setup.go`.
7. Tests: `Detect` table tests in temp folders; the idempotence contract (after `Run`, `Detect` says done and `Prepare` returns nil); `--plan` and `--yes` behaviour; add it to `TestProgramUsers` / `TestRegistryOrder` in `e2e_test.go` when relevant.
8. Docs: `.claude/docs/setup.md` (steps table, Question.ID table, `--yes` rules), this file, README, `CHANGELOG.md`.
