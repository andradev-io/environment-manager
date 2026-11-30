# Plan: phase 2, gopass in the TUI; safe hook and tray behavior

Status: **built** (2026-11-29; merged, not released): work packages A to F, the whole phase (not only the 7.1 smallest version). Automated tests exist for done-when 1 to 8 as far as section 6 automates them. **The manual checklist of section 6 has not been run**, so the [verify] items that need a real machine (real pinentry and GnuPG texts, a real Windows console, Ctrl-C in real bash/zsh, `gopass setup`/`clone` from the TUI and CLI, locked Secret Service or Keychain, tray clicks through `app.click`, fish and macOS) are open. Where this plan and the code differ, the docs (`.claude/docs/secrets.md`, `tui.md`, `tray.md`) follow the code; small differences found while documenting: the Secrets tab TEST column shows `-` for a missing path (LISTED says `MISSING`); `secrets status` also exits 1 when the profiles cannot be listed; `secrets setup` refuses more clone URLs than 2.6 lists (white space, git remote helpers `<name>::`). Original status: proposed (2026-11-28). Parent plan: `roadmap-setup-packages-secrets.md` (sections 5 and 6, phase table). Builds on phase 1 (`phase-1-gopass-references.md`; where it differs from the code, `.claude/docs/secrets.md` is right). gopass behaviour facts: `.claude/docs/spike-gopass.md`.

Cross-checked against the drafts of `phase-3-setup-wizard.md`, `phase-4-package-plan.md` and `phase-5-package-install.md` (all proposed): see sections 3.3, 3.6 and 4.

Marks: **[decided]** confirmed by the owner (here only: the three bullets of roadmap section 5 and the two owner decisions on parents in phase 1) · **[roadmap]** written in the roadmap, which marks it proposed or does not mark it as confirmed · **[proposed]** recommended here, change if wrong · **[verify]** not checked yet. Line numbers are those of `main` when this was written.

## 1. Goal and done-when

**[roadmap]** (phase table, "proposed order") gopass in the TUI; safe hook and tray behaviour. Done when: **hook and tray never block**.

### What "never block" means [proposed]

The roadmap already records that a hard timeout is mandatory, so "never blocks" means "gives up after a timeout" (section 5, spike finding: a busy gpg-agent blocks even never-prompt calls). A timeout alone is not enough: today a prompt can stall for about 22 s or longer, silently. A synchronous hook that applies secrets **cannot** be free of waiting. This plan defines "never blocks" as: never waits for input, never delays a prompt longer than a short fixed budget, only once per selection change, says what it is doing, and can be switched off completely.

Where today falls short (checked in code):

| Gap | Evidence |
|---|---|
| `sync` has no overall deadline | `internal/selected/sync.go:131` resolves with `context.Background()` |
| gopass part: 10 s per command, 15 s per batch, plus 2 s wait delay | `internal/secrets/gopass.go:18-23`, `command.go:65` |
| Config-server fetch runs before that: 5 s default | `internal/configsrc/client.go:19` |
| The API key lookup has **no time limit** | `internal/configsrc/keys.go:46` takes no context. On Linux, go-keyring v0.2.6 `Unlock` waits on the D-Bus prompt signal with no timeout (`secret_service.go:208`); on macOS it runs `security` with plain `exec.Command` (`keyring_darwin.go:44`). So a config-server profile can hang a prompt forever when the keyring is locked. `ENVMGR_CONFIG_API_KEY` avoids it |
| Nothing is printed while waiting | `commands/envmgr/synccmd/sync.go:35-87` |
| TUI freezes during activation, no cancel | `internal/tui/profiles.go:693-712` resolves inside `Update`; while it runs, no key (also ctrl+c) is processed |

Confirmed and fine: the hook and the TUI never prompt; a prompt with an unchanged selection starts no process (`internal/hook/hook.go:94-96`, `:172-175`); the hook records the change **before** running `sync`, so a failed read is not retried; the tray only calls `Get`, `SetScoped` and `Clear` and never resolves (`internal/tray/app_windows.go:320-345`). No test guards the tray property.

### Done when (testable)

1. `envmgr sync` ends within **budget + 1 s** (process start-up not counted), whatever hangs: gopass, a gopass child holding a pipe, the config server, or the key lookup. Default budget 5 s. Tested with fakes on Linux, Windows and macOS.
2. When it gives up, stdout is empty, exit code is 1, no gopass process or child is left (same process-tree check as phase 1), and stderr names the profile, what the shell still has, and the retry command.
3. A `sync` that resolves something and takes more than 1 s prints one progress line on stderr.
4. With `ENVMGR_HOOK_RESOLVE=off`, `sync` never starts gopass, never contacts a config server and never reads the key store.
5. A real bash and PowerShell round trip with a hanging fake gopass gets its prompt back within the bound; the next prompt starts no process.
6. Tray: a test performs every menu action on a secret profile with a fake gopass on `PATH`, and the fake records zero calls. This proves `Perform` only; that the Windows `app.click` does nothing besides calling it is checked by review and by hand (section 6).
7. TUI: with a hanging provider, or a hanging config-server key lookup, the screen still redraws and handles keys; esc cancels and the work function **returns** (not merely ignored); esc or ctrl+c leaves no gopass process behind and nothing on stdout.
8. A user can create, edit and delete references and check them from the TUI and from `envmgr secrets status|check`, and no test ever finds a secret value in a view, message or error.

## 2. What the user sees [proposed]

### 2.1 Prompt hook (`envmgr sync`)

Hook scripts do **not** change: all behaviour is in the binary, so installed hooks need no reinstall.

Slow read (after 1 s):
```
envmgr: reading profile "prod" for this shell (never prompts, gives up after 5s; Ctrl-C skips)
```
Gave up (same shape as today's `notApplied` message, `synccmd/sync.go:89`):
```
envmgr: profile "prod" NOT applied (...gave up after 5s...); this shell still has "dev".
Run: envmgr follow --shell powershell | Invoke-Expression
```

| Setting (environment) | Effect |
|---|---|
| `ENVMGR_HOOK_TIMEOUT` | Go duration, default `5s`, clamped to 1s..15s; an invalid value warns and uses the default |
| `ENVMGR_HOOK_RESOLVE=off` | The hook never resolves. A selected profile with references or a config-server source is reported as not applied, with the `follow` command, at once. Other profiles apply as before |

Both use the reserved `ENVMGR_` prefix, so no profile (including one written by a parent) can set them.

Why 5 s: in never-prompt mode a read normally succeeds only with an unprotected or agent-cached key or an unlocked age agent, which the spike measured as fast (about 0.2 s GPG, about 0 s age agent). Exceptions: about 0.6 s per age read when the user sets `GOPASS_AGE_PASSWORD`, and one Windows GPG case of about 4 s after the agent was force-ended. **[verify]** real timings with several references, including a cold `gopass --version` on Windows with antivirus.

**No automatic retry** (unchanged from phase 1): retrying at each prompt would repeat the stall. Ways to retry:
- in one shell: `envmgr follow` (may prompt);
- in all following shells: run `envmgr select <profile>` again (it writes a new `updatedAt`, so the hooks see a change), or the new tray item;
- `envmgr current` reports the mismatch.

`envmgr current` (stderr only; stdout stays the bare name). In a following shell whose selection differs from `ENVMGR_PROFILE`:
```
(following tray; selected "prod" is not applied here: run envmgr follow)
```
Shown with `--status`, or when stderr is a terminal, also when no profile is active. It compares `selected.json` with the shell, stores no state and runs no gopass. The wording covers both "failed" and "no prompt has run yet".

A new shell still syncs once on its first prompt, so each new terminal can pay up to the budget once.

### 2.2 Tray

One new item next to `None (deactivate)`, before the separator: **`Retry in open shells`**. It rewrites the current selection with the same scopes. Disabled when nothing is selected. Needed because clicking the checked `Environment` again clears it (`internal/tray/model.go`, `React`). The tray still reads no secret and does not know whether a shell failed.

### 2.3 TUI: activation without a freeze

Only profiles with references or a config-server source use the new path; others activate as today.

```
 envmgr  Profiles  Secrets                     active: none  shell: powershell

              +---------------------------------------------+
              | Activating prod                             |
              | Reading 3 secret references (never prompts) |
              | 4s (secrets give up after 15s)              |
              |                                             |
              | esc cancel                                  |
              +---------------------------------------------+
                                                        (status line empty)
 esc cancel  ctrl+c quit
```
- esc: cancels, kills gopass and its children, stays in the TUI, status `activation of "prod" cancelled; nothing was changed`.
- ctrl+c: quits with nothing on stdout, after gopass was stopped (wait capped at 3 s).
- All other keys are ignored (a second enter starts nothing).
- Success and failure behave as today: exit with code, or the "Cannot activate" notice. The notice adds `envmgr secrets check <p> --decrypt` when `secrets.PromptMayHelp`.
- Scope dialog `b` (both): secrets are read first, hosts are written only after success, then exit. Cancelling writes no hosts.
- Resolver warnings (stale config cache, skipped keys), silent today because `Warn` is nil (`profiles.go:694`), are printed on stderr with the final message.
- Limits stay 10 s per command and 15 s per batch: the wait is now visible and cancellable.
- Small terminals: same as `noticeView` (box, or plain wrapped lines when it does not fit); the "too small" message is unchanged. The `esc cancel` line must survive at 24x6, so drop the middle lines first.

### 2.4 TUI: references in the Profiles screen

Variables section keys:

| Key | On a literal | On a reference |
|---|---|---|
| `e` | edit literal (as today) | opens the reference form, prefilled (today: refused) |
| `s` | opens the reference form for this variable, path empty | same as `e` |
| `s` with the list focused, or no variables | empty form: new reference | |
| `x` | delete (as today) | delete (as today) |

In the Hosts section `s` shows `references belong to Variables (tab)`.

Reference form (same layout as the hosts entry form):
```
Secret reference in "dev"  (envmgr only reads; create secrets with gopass)
variable: API_KEY
gopass path: work/api/dev
field (empty = password, first line):
enter next/save   tab switch field   ctrl+l pick a path   esc cancel
```
- `ctrl+l` opens a path picker: names from `gopass ls --flat` (never decrypts), type to filter, up/down, enter picks, esc returns. Loaded asynchronously; names pass through `printable`. If gopass is not usable, it shows why and manual typing still works.
- On save, in this order:
  1. Validate the variable name (`checkVarName`) and `profile.SecretRef.Validate`.
  2. Check the path against the listing (async, cancellable). **Not listed or not checkable: ask** `this path is not in gopass; save it anyway? (y/n)`. Reason: a user who pastes the secret itself into the path field would store it on disk. The question and status must **not repeat the typed path**. The CLI keeps "warn and save" (phase 1 plan section 1, marked [proposed] there; built that way).
  3. Replacing a literal: `API_KEY has a stored value; replace it with the reference? The value is deleted. (y/n)`.
- The literal's value is never copied into any reference field.
- If the field is exactly `password`, a hint says: leave it empty for the first line; `password` means a field with that name.
- Write under `store.WithLock`; if the names to be replaced differ from what the user confirmed, abort with `profile changed meanwhile; try again`.
- **Profile written from another machine** (`RemoteWritten`): the TUI **refuses**, in a notice that explains why and offers `envmgr secrets ref <p> <VAR> <path>` for copying. The review and `--accept-parent-values` stay CLI only. The store enforces this anyway (`profile.RemoteWrittenError`).
- A literal over a reference stays refused (`saveVar`); delete with `x` first. `referencePointer` is reworded to `press s to change it`.
- Success on the active profile adds `activate it again to apply`.

### 2.5 TUI: Secrets tab (second screen, `tab`)

```
 envmgr  Profiles  Secrets                       active: dev  shell: bash
 gopass 1.17.4   /usr/bin/gopass
 store: ready, 42 secrets
 References (3, 1 problem)
   PROFILE  VARIABLE  SECRET                      LISTED   TEST
 > dev      API_KEY   gopass work/api/dev         yes      ok
   dev      DB_USER   gopass work/db field user   yes      not tested
   prod     TOKEN     gopass work/tok             MISSING  -
 old: cannot read profile (invalid variable name ...)
  c check again  t test  T test all  enter details
```

| Key | Action |
|---|---|
| j/k, up/down, g/G | move |
| `c` | run status and listing again (clears test results) |
| `t` | test decryption of the selected reference |
| `T` | test all (one batch, 15 s; the rest show `not tested`) |
| `enter` | box with the full error and the next command |
| `s` | set up a store (only when status is "no store") |
| `i` | install gopass: **added in phase 5**, not in phase 2 (see section 4) |

- gopass runs only after the tab is first opened. Everything is async and cancellable with esc, like activation. Switching tabs is allowed during a check; test and setup capture keys.
- A test is always never-prompt. It shows only `ok`, `locked`, `missing`, `no field`, `failed`, `not tested`. The value is thrown away. A prompt-fixable failure suggests `envmgr secrets check <profile> --decrypt` in a terminal.
- Broken references stay listed: path missing, invalid reference, and profiles that cannot be read (marker without references, bad JSON).
- Empty states: no references (`press tab, then s on a variable`); not installed (`install gopass 1.17.0 or newer, see the gopass docs; on Debian and Ubuntu the distro package "gopass" is a different tool`); too old; no store (`press s`); listing failed (short sanitised line).
- Narrow (< 60 columns): columns become `profile VARIABLE  state`; the path is in the enter box. Rows scroll with `window()`. Test state is always text, never colour only.
- Works with `--shell cmd` (no code is produced); a header note says cmd cannot activate profiles with references.

**Set up store** (`s`): dialog `n new store (runs "gopass setup")  c clone existing (runs "gopass clone <url>")  esc`. Clone asks for the URL. The TUI then hands the terminal to gopass. When gopass ends, its output stays on screen with `press Enter to return to envmgr`; then the TUI redraws and re-checks (without the wait, the alternate screen would hide the output at once). A line above says: envmgr does not copy or upload your private key; bring it yourself as described by gopass.

### 2.6 Commands

All reports go to **stderr**; stdout stays empty (keeps "stdout carries only shell code"). Exit 0 = everything fine, 1 = a problem.

| Command | Behaviour |
|---|---|
| `envmgr secrets status` | gopass path and version, store state, number of secrets, number of references and unreadable profiles. No decryption. Exit 1 unless gopass is ready |
| `envmgr secrets check [profile...]` | each reference: listed or missing; invalid and unreadable ones. No decryption. No arguments = all profiles; an unknown name is an error |
| `... check --decrypt [--no-prompt]` | also reads each reference and discards the value. May prompt when stdin is a terminal (same rule as `use`, `resolve.TerminalMode`); `--no-prompt` forces never-prompt |
| `envmgr secrets setup` | requires a terminal on stdin and stderr; runs `gopass setup` |
| `envmgr secrets setup --clone <url>` | runs `gopass clone <url>` |
| `envmgr secrets install [--plan]` | **not in phase 2** (phase 5) |

`setup` refuses when a store already exists (`gopass already has a store; manage it with gopass`). An empty URL, one starting with `-`, or with control characters is refused. With gopass missing it prints the same text as the tab.

## 3. Design

### 3.1 Bounded hook

`internal/secrets`
- `Options` gains `BatchLimit time.Duration` and `WaitDelay time.Duration` (0 = production default). In never-prompt mode `BatchLimit` can only **lower** the 15 s. Used in `newBatch` (`gopass.go:145`).

`internal/configsrc`
- `FindKeyContext(ctx, server, app, env)`: runs `FindKey` in a goroutine and returns `ctx.Err()` wrapped when the context ends first. The goroutine ends with the process (in the TUI it may linger until exit). The environment override stays immediate.

`internal/resolve`
- `Resolver.Key` default uses the context-aware lookup, and `Resolve` honours the context during the lookup, also with a stubbed `Key` (add a context argument to the field, or a second field; developer's choice). B publishes the signature early: the TUI needs it, and `tui.Options` passes a key lookup through for its hung-key test.
- With a deadline on `ctx`: the config fetch (key lookup included) gets at most half the remaining time, so that the offline cache fallback still leaves time for gopass. `readSecrets` sets `Options.BatchLimit` to the time left, so running out gives `ErrBatchBudget` (`PromptMayHelp` true, so the hook says "Run:", not "Fix it").
- A failed key lookup stays an error: the cache is not served (unchanged).

`internal/selected`
- Add `Selector.SyncContext(ctx, k, lookup, follow)`; `Sync` calls it with `context.Background()`.

`commands/envmgr/synccmd`
- `Run` with `follow == false`: read the two settings; create a deadline context; run `SyncContext` in a goroutine.
- **Watchdog** (the actual guarantee): a timer at budget + 500 ms. If `Sync` has not returned, cancel the context, wait up to 300 ms, then print the not-applied message and return an error. Only the main goroutine writes stdout, after a result arrived in time, so a late result can never print code. This covers anything that ignores the context (key store, a dead network share).
- Hook `WaitDelay`: 500 ms. The process tree is killed through the existing `Cancel` hooks.
- Progress line: a 1 s timer, only when the decision is `Activate` and the profile has references or a source. The goroutine must report this (a callback before `Resolve`, e.g. `Selector.OnResolve`).
- Resolve warnings go through `Selector.Warn`; make the writer safe when a goroutine is abandoned.
- `ENVMGR_HOOK_RESOLVE=off`: pass a flag so `SyncContext` returns a typed error before `Resolve` when the profile needs resolving.
- `follow` is unchanged (interactive, user-started, no budget).
- The cmd refusal stays before any read (`internal/selected/sync.go:128`).

`commands/envmgr/current`: use `selected.New().Get()` and `EnvProfile()`; a read error is ignored there (it stays "always exit 0").

### 3.2 Tray

- `internal/tray/model.go`: `TargetRetry`, `ActRetry{Profile, Env, Hosts}`, item state in `Model`.
- Move the action `switch` of `app.click` into a platform-independent `Perform(action, Effects)` (new `internal/tray/perform.go`; `Effects` holds the selector and funcs for elevate, open TUI, open folder, autostart). `app_windows.go` calls it. This makes done-when 6 testable on all three OSes.
- Existing property, unchanged: `runElevated` waits for the UAC answer on that item's own listener goroutine, without the model lock, so the menu and polling continue. **[verify]** by hand.

### 3.3 Reusable secrets functions (also for phase 3)

`internal/secrets` (no profile store, no output):
```go
type StoreInfo struct{ Executable, Version string; Paths []string } // names only
// Probe runs `gopass --version` and `ls --flat`. The error matches ErrNotInstalled,
// ErrVersion, ErrNoStore or ErrReadFailed; StoreInfo holds what was learned first.
func (g *Gopass) Probe(ctx context.Context, opts Options) (StoreInfo, error)

type NamedRef struct{ ID string; Ref profile.SecretRef }
type VerifyResult struct{ ID string; Err error } // nil = readable; no value field
// Verify reads each reference on its own and discards the value: one failure does
// not stop the rest. One version check and listing per call; same path and field
// read once; after the never-prompt budget the rest get ErrBatchBudget.
func (g *Gopass) Verify(ctx context.Context, refs []NamedRef, opts Options) ([]VerifyResult, error)

// WithCancelSignals returns ctx cancelled on Ctrl-C (and SIGTERM, SIGHUP on
// Unix): a never-prompt gopass runs in its own session and would not get them.
// Same signals as internal/resolve (resolve.go, readSecrets).
func WithCancelSignals(ctx context.Context) (context.Context, context.CancelFunc)

// SetupCommand builds `gopass setup` (cloneURL == "") or `gopass clone <url>`,
// with gopass looked up in opts.Env. The caller attaches the terminal.
func SetupCommand(ctx context.Context, cloneURL string, opts Options) (*exec.Cmd, error)
```

New package `internal/secretcheck` (used by the commands, the TUI and the phase 3 wizard):
```go
type Gopass interface {
    Probe(context.Context, secrets.Options) (secrets.StoreInfo, error)
    Verify(context.Context, []secrets.NamedRef, secrets.Options) ([]secrets.VerifyResult, error)
}
// Env: nil Gopass = secrets.NewGopass(); nil Environ = os.Environ(). Every function
// applies shell.CleanEnviron itself, so no caller can forget it.
type Env struct{ Gopass Gopass; Environ []string }

// UnknownVersion: `gopass --version` could not be parsed (possibly the unrelated
// Debian tool). Failed: anything else, including a timeout (see Err).
type State int // Ready, NotInstalled, UnknownVersion, TooOld, NoStore, Failed
type StoreStatus struct{ State State; Executable, Version string; Secrets int; Err error }
// Executable, Version and Secrets are set as far as they were learned. The store
// is only known when State is Ready or NoStore.
func Status(ctx context.Context, e Env) StoreStatus // never prompts, never decrypts
// Paths is Status plus the secret names (nil unless Ready), for the TUI path
// picker and the "is this path listed" check, so nobody calls Probe uncleaned.
func Paths(ctx context.Context, e Env) ([]string, StoreStatus)
// Hint is the one user-facing text per state ("" for Ready), with the Debian
// note for NotInstalled and UnknownVersion. No per-OS install commands.
func Hint(s StoreStatus) string

type Reference struct {
    Profile, Var string
    Ref          profile.SecretRef
    Listing      ListState    // ListUnknown, Listed, Missing
    Decrypt      DecryptState // NotTested, Readable, Unreadable
    Err          error        // never holds a value
}
// Problem is a profile that cannot be loaded. An invalid reference lands here
// too: Store.Get validates the whole profile (internal/profile/store.go, Get).
type Problem struct{ Profile string; Err error }
func References(store *profile.Store) ([]Reference, []Problem, error) // runs no gopass

type CheckOptions struct {
    Profiles []string // empty = all
    Decrypt  bool
    Mode     secrets.Mode // zero = NeverPrompt
    Stdin    *os.File
    Stderr   io.Writer
}
type Report struct{ Status StoreStatus; References []Reference; Problems []Problem }
func (r Report) OK() bool
// Check runs one version check and listing (Report.Status), so a caller needing
// status and listing calls only Check. Decrypt false never runs `gopass show`.
// If gopass is not Ready, references come back ListUnknown and the error is nil.
// The error is for: the store cannot be enumerated, an unknown name in Profiles,
// or ctx cancelled (errors.Is context.Canceled; the Report holds what was done).
// Profiles with problems never stop the others.
func Check(ctx context.Context, e Env, store *profile.Store, o CheckOptions) (Report, error)
```
`Status`, `Paths` and `Check` apply `secrets.WithCancelSignals` while gopass runs, so Ctrl-C leaves no gopass behind in the wizard or the commands. `Verify` checks the context between reads; references not reached stay `NotTested`.
**Phase 3 "secrets without install" step.** `Detect` calls `Check` with `Decrypt: false` once. The optional "try reading" calls it again with `Decrypt: true`, `Mode: secrets.Interactive` and the real terminal, with no wizard input reader active. It is re-runnable because it only reads real state. Mapping of what phase 3 section 6 asks for:

| Phase 3 asks | Here |
|---|---|
| installed, path, version, supported | `Status.State`, `Executable`, `Version` |
| store present / missing / unknown | `Ready` / `NoStore` / any other state |
| did not answer in time | `Failed`, `Err` matching `secrets.ErrTimeout` or `ErrBatchBudget` |
| unrelated or unparseable gopass | `UnknownVersion` |
| `CheckListed` (listing only, broken profiles) | `Check`, `Decrypt: false`; `Report.References`, `Report.Problems` |
| `CheckReadable` (one at a time, values discarded) | `Check`, `Decrypt: true` (uses `Verify`), narrowed by `Profiles`. It re-reads the store; it does not take earlier results |
| no references and no gopass: not applicable | empty `References` and `Problems`; the wizard decides |
| fix per broken reference | built by the caller from `Reference.Profile`, `Var`, `Ref` |
| `secrets status`, `secrets check [profile] [--decrypt]` | section 2.6 (`check` also takes several names) |

Not provided:
- **Per-OS install instructions** (phase 3 section 5). `Hint` names the minimum version, the gopass docs and the Debian trap only. Per-OS lines would be a second source of truth next to phase 5's catalog; they arrive in phase 5 through `Installer.Plan` (`Manual`).
- **`profileops.SaveReference`**: phase 3 W3 owns it and comes later. Phase 2's TUI writes through `store.WithLock` and `SetSecret`, checking that the replaced names did not change since the confirmation. For the TUI to move to `SaveReference` later, that function must accept such a precondition.

With these functions delivered, phase 3's fallback package W0 is not needed.

### 3.4 TUI internals

- `tui.go`: deliver non-key messages to **all** screens, not only the active one (`tui.go:191`), so a result is not lost after a tab switch. Each screen ignores messages that are not its own.
- Optional screen interface `Shower{ OnShow() tea.Cmd }`, called on tab switch: Secrets starts its first check; Profiles reloads.
- New `working.go`: one helper for async operations: `context.CancelFunc`, a generation number, start time, and a done channel closed when the work function returns. A result whose generation is stale (cancelled) is dropped.
- `App.Shutdown(timeout)`: cancels all work and waits for the done channels. `commands/envmgr/tui` calls it with `defer` on **every** exit path (quit, error, context cancel, signal). Needed because Bubble Tea v1.3.10 does not wait for running commands at shutdown (`handleCommands`), so gopass could otherwise outlive envmgr.
- Elapsed time: `tea.Tick` every second, supplied through `Options.Tick` (nil in tests), because the test harness runs commands synchronously. The harness gets a way to hold a command and deliver its result later.
- The first `View` after enter must not block: all gopass, network and key-store work is inside a `tea.Cmd`. The done message of an activation carries shell code with secrets: never log or format it.
- `Capturing()` is true while activating, testing, confirming, picking or in setup.
- New files: `profiles_refs.go` (form, picker, confirms), `secrets_screen.go` (not `secrets.go`, to avoid confusion with the imported package).
- `Options` gains `Checker secretcheck.Gopass`, `Environ`, `Tick`, `Terminal` (the `*os.File`s for setup), the key lookup of 3.1 (nil = default) and `Installer secretcheck.Installer`. Phase 2 declares `Installer`, copies it into `env` and leaves it nil and unused, so phase 5 needs no change in `tui.go` (its tab package owns only `secrets_screen*.go` and `commands/envmgr/tui`).
- New `exec.go`: one wrapper for running a terminal program, used by setup and later by install. It implements `tea.ExecCommand` around an `*exec.Cmd` and is run with `tea.Exec` (plain `tea.ExecProcess` restores the alternate screen as soon as the child ends). `Run` runs the child, prints the exit result and `press Enter to return to envmgr` on the stderr terminal, waits for a line from the input Bubble Tea passed to `SetStdin`, and returns the child's error. It waits after failures too. Enter, not any key: the terminal is in line mode then, and any key would need raw mode. End of input also returns. **[verify]** reading that input while released, type-ahead left by the child, and Ctrl-C at the wait, per OS.
- The wrapper sets `cmd.Stdout` **explicitly** to the stderr terminal file before Bubble Tea can fill it in. It must never be envmgr's stdout, which the shell evaluates. Pass the `*os.File` itself, since gopass skips its setup wizard when stdout is not a terminal (`spike-gopass.md`, "Terminal-only behaviour"). It leaves `Stdin` nil so Bubble Tea supplies its terminal input, also when envmgr's stdin is redirected. **[verify]** in real terminals, with `eval "$(envmgr tui)"` and the PowerShell pipe, on Windows too.

### 3.5 Setup environment

`SetupCommand` uses the cleaned environment, looks up gopass in its `PATH` (never relative), and removes the `GOPASS_DEBUG*` and profiling variables. Unlike reads, it does **not** add the never-prompt variables or replace the user's `GOPASS_CONFIG_*` layer, and has no timeout or job object (the user is typing). **[verify]** upstream docs at v1.17.4 list `gopass setup [--remote ...]` and `gopass clone <url> [mount]`; whether `clone` accepts `--` before the URL, and what both prompt for, was not checked (no gopass was run).

### 3.6 Code that later phases move

Both moves happen after phase 2; nothing in this design blocks them.

- **Phase 4** moves `findExecutable` and the env helpers out of `internal/secrets/environ.go` into `internal/execpath`. `SetupCommand` becomes one more caller (new file `setup.go`); `Probe` and `Verify` reach it through `startBatch` (`gopass.go:133`). Phase 2 adds no new env helper and no second lookup.
- **Phase 5** moves `internal/secrets/proc_{unix,windows}.go` into `internal/proc` and edits `command.go`. By then `command.go` carries this phase's wait delay override. The move must keep what the bounded hook and the TUI cancel rely on: a configurable wait delay; a whole-tree kill on context cancel; no kill-on-close on the Windows job; `CREATE_NO_WINDOW` or an own Unix session for never-prompt runs. Phase 5's `Attach` is "never force-killed", but an interactive secret read **is** killed after 120 s (`gopass.go:20`), so secret reads must not move onto `Attach` unchanged. `SetupCommand` uses no process tree. The hook and TUI process-tree tests must pass unchanged after the move.

## 4. Installing gopass: phase 2 versus phase 5

**[roadmap]** The phase table puts the gopass install menu and step in phase 5, and section 6 says "one installer": the menu and step call the packages feature. Neither is marked as confirmed.

Phase 2 ships **no** install code, no `secrets install` command and no per-OS install commands in code (they would be a second source of truth). It shows the manual text from 2.5.

Interface phase 5 plugs into **[proposed]** (declared in phase 2 in `internal/secretcheck/install.go`, nil implementation):
```go
type InstallPlan struct {
    Manual   bool     // only instructions; nothing can be run
    Lines    []string // what will run, or the instructions, shown before confirming
    Elevated bool     // needs administrator rights
}
type Installer interface {
    Plan(ctx context.Context) (InstallPlan, error)        // changes nothing
    Command(ctx context.Context) (*exec.Cmd, error)       // run attached to the terminal; not used when Manual
}
```
**[proposed]** Phase 2 declares the interface and the `tui.Options.Installer` field. Phase 5 implements it, sets the field in `commands/envmgr/tui`, adds the `i` key (shown only when it is set) in `secrets_screen*.go`, adds `envmgr secrets install [--plan]`, and can use the same code in the wizard.

**Fit with phase 5** (its section 5: `Plan` keeps a plan id; `Command` runs `envmgr secrets install --expect-plan <id>`). It works with the tab; the interface is unchanged. Rules for whoever adds `i`:
- The value is **stateful**: `Command` refers to the last `Plan`. `Plan` runs in a `tea.Cmd` (it queries package managers), cancellable through the working helper. A cancelled call can still return later and replace the stored id, so the tab starts no new `Plan` until the previous call has returned. A mismatch fails closed in the child (nothing installed).
- `Command` must be quick and run no query, since the tab calls it from `Update`. It leaves `Stdin` and `Stdout` unset; the `exec.go` wrapper owns them (3.4).
- The confirmation shows **all** of `Lines`, scrollable. The existing notice box cuts what does not fit, which is not acceptable before an install. `Lines` pass through `printable`; `Elevated` is stated. `Manual` shows the lines and offers no run.
- Run through the wrapper: output stays until Enter, then re-check with `Status`.
- Result by exit code: 0 finished; 3 `not finished: follow the instructions that were shown` (not an error); 2 `nothing was installed (the plan changed or the run was refused); press i to review again`; 130 interrupted; anything else failed. Exit 2 is how phase 5 reports a changed plan. Today `main.go:13-16` exits only 0 or 1, so typed exit codes must exist before this table works.

## 5. Security considerations

- **Read only** [decided]: envmgr only reads secrets; creating, editing and syncing stay in gopass. **[roadmap]** (section 6) `setup` only starts gopass's own `setup` / `clone`. envmgr passes no secret and never touches keys.
- **No value shown, stored or logged** [roadmap] (section 5 lists "never store or cache, never print in logs or errors" as proposed; phase 1 built it). `VerifyResult`, `StoreInfo` and `Report` have no value field. A test discards the value at once (Go cannot reliably wipe a string from memory; say so). `show` stderr is still never quoted (`classify.go`). In interactive `--decrypt`, gopass's stderr goes to the user's terminal, as with `use`.
- **Parents** [decided]: a parent gets no access to secret references. So nothing here is reachable remotely; no new remote operation or field. Run the phase 1 adversarial tests unchanged. TUI reference writes use the store, which refuses parent-written profiles unless accepted ([decided] in phase 1); **[proposed]** the TUI offers no acceptance.
- **stdout** [proposed], keeping the existing contract that activation stdout carries only shell code: new commands write only to stderr; setup's child stdout goes to the stderr terminal. Test both.
- **cmd** (phase 1 plan section 3, marked [proposed] there; built that way) **[proposed]** to keep: it still refuses to activate secret profiles, before any read.
- **Clean environment**: `secretcheck` and `SetupCommand` always undo the active profile, so a profile cannot choose which gopass binary or store is used. The phase 1 limit about `envmgr run <p> -- <shell>` still applies.
- **Untrusted text**: secret names may come from a synced or shared store, so apply `printable` (TUI) and the same escaping or `%q` (commands) to listing names, references and error details.
- **Secret typed as a path**: covered by the TUI confirm that does not echo it (2.4). The value would still have been typed on screen.
- **Clone URL** may carry credentials: do not echo, log or store it. It is visible in gopass's process arguments, as with plain gopass.
- **Listing shows secret names** on screen. This is what `gopass ls` does; the tab loads only when opened.
- **Key store dialog** **[verify]**: on Linux or macOS the OS may open its own unlock dialog during the hook. The watchdog frees the prompt, but the dialog may stay open.
- **Pause after a handed-over command**: the wrapper reads only to find the end of a line and discards what it read.
- **Watchdog exit**: it must cancel (kill the tree) before returning. A tree kill keeps a running gpg-agent but also kills one started by the killed call (spike, Windows), which loses its cache.

## 6. Tests

Always use a controlled `PATH` and temp `ENVMGR_HOME`; never a real store.

**Automatic**
- `secrets`: `Probe` per state; `Verify` partial failure, dedupe, budget, no value in results or errors; lowered `BatchLimit`; `SetupCommand` argv, environment and bad URLs.
- `secretcheck`: all states (including unparseable version and timeout); `Check` on a not-ready store, with an unknown name and when cancelled; no `show` call with `Decrypt` false; a signal cancel kills the tree (Unix, like `signals_unix_test.go`); broken and unreadable profiles; clean environment when the active profile sets `PATH` and `GNUPGHOME`; no gopass run by `References`.
- `configsrc` / `resolve`: blocking key stub honours the deadline; hanging local config server plus cache leaves time for secrets; deadline gives `ErrBatchBudget`.
- `synccmd`: done-when 1 to 4, with hang in each of version, ls, show, grandchild holding pipes, server, key stub, and a provider that ignores the context (watchdog). Use a 1 s budget and generous upper bounds to avoid flaky CI. Progress line appears only when slow. Settings parsing and clamping. Value never on stderr.
- Hook round trips (bash, PowerShell): done-when 5, in a **new** file `internal/hook/roundtrip_budget_test.go` that reuses the helpers of `roundtrip_test.go` (same package) without editing it.
- `current`: mismatch, pinned, hosts-only selection, corrupt `selected.json`.
- `tray`: done-when 6 through `Perform`; retry keeps scopes and changes the file; disabled with no selection or a deleted profile.
- `exec.go`, with a stub child and scripted input: child stdout is the given terminal file and never the program's stdout; it waits for Enter after success and failure; end of input returns; the exit code is preserved.
- TUI hung key lookup (needs WP B): a config-server profile with a key lookup that never returns; esc ends the work function, `Shutdown` returns well before its timeout, and no gopass runs.
- TUI: done-when 7 and 8; every new mode in `checkFits` from 120x40 to 10x3; late result after cancel is dropped; result after tab switch is delivered; `Shutdown` waits for a real fake-gopass tree to die; command test asserts empty stdout after ctrl+c during activation and during a Secrets test.
- Commands: output on stderr only, exit codes, unknown profile, setup refusals (no terminal, existing store, bad URL), setup argv with the fake.
- Real gopass CI job (`internal/secrets/realgopass`): add `Probe` and `Verify` (readable, locked, missing) on the three OSes.

**Mistake-making user**
- Presses enter repeatedly during activation; presses esc then enter at once.
- Presses ctrl+c, or closes the terminal, during a read.
- Types the secret value into the path field; types `work\api\dev`, a folder name, or a path with trailing space.
- Types `password` in the field; field starting with `-`; variable `ENVMGR_X`; name differing only by case from a literal.
- Replaces a literal by accident (answers `n`; nothing changes).
- Adds a reference to a parent-written profile; profile changes on disk while a confirm is open.
- Opens the Secrets tab without gopass, without a store, with an old gopass; deletes a profile while its test runs.
- Sets `ENVMGR_HOOK_TIMEOUT=0`, `abc`, `10m`.
- Pipes `envmgr secrets check` into `eval` (stdout is empty).

**Manual checklist (cannot be automated)**
- Real Windows console: hook progress line, Ctrl-C during the hook, no flashing window from `CREATE_NO_WINDOW` (open since phase 1) **[verify]**; same Ctrl-C check in bash and zsh.
- Real pinentry with `follow` and `check --decrypt`; real GnuPG error texts.
- `gopass setup` and `clone` launched from the TUI and CLI, new throwaway store only, with a sandboxed home (never the developer's own).
- Locked Linux Secret Service and macOS Keychain with a config-server profile.
- Tray menu clicks on Windows through the real `app.click`, each action once, with a secret profile selected (no gopass process appears); `Retry in open shells`; polling while the UAC prompt is open.
- fish and macOS hook behaviour.

## 7. Work packages

Each package owns its files exclusively. One branch, one release **[proposed]**.

| WP | Owns | Needs | Accepted when |
|---|---|---|---|
| A. Secrets core | `internal/secrets/**`, `internal/secretcheck/**` (new, incl. `install.go`) | none | API of 3.3 and 4 exists, including `Paths`, `Hint`, `WithCancelSignals` and the `Installer` types (publish signatures first); `Options` limits work; unit, fake and real-gopass tests pass; existing tests unchanged |
| B. Bounded hook | `internal/resolve/**` (incl. `resolvetest`, which needs a sleep rule), `internal/configsrc/**`, `internal/selected/**`, `commands/envmgr/synccmd/**`, `commands/envmgr/current/**`, new `internal/hook/roundtrip_budget_test.go` only | A: `Options` fields | done-when 1 to 5; hook goldens unchanged |
| C. Tray | `internal/tray/**`, `commands/envmgr/tray/**` | none | done-when 6; `app.click` only reads the model, calls `Perform` and refreshes (review, plus the manual click check); retry item; builds on all OSes |
| D. Commands | `commands/envmgr/secrets/**` (new `status/`, `check/`, `setup/`; `ref/` unchanged unless messages need it), following `add-subcommand.md` | A | 2.6 exactly; stdout empty |
| E. TUI | `internal/tui/**`, `commands/envmgr/tui/**`. One developer, three steps: E1 async activation and `Shutdown` (can start at once; **accepted only after B**: without `FindKeyContext` and the resolver change, esc only abandons the goroutine on a hung key lookup), E2 reference editing, E3 Secrets tab and setup (needs A). They share `profiles.go` and `tui.go`, so no parallel split | B to accept E1; A for E2, E3 | E1: done-when 7 including the hung-key case. E2, E3: done-when 8; section 2.3 to 2.5; `exec.go` and the unused `Options.Installer` field; old tests pass, except the intended change to `TestEditingAReferenceIsRefused` |
| F. Docs | `.claude/docs/{secrets,tui,tray,profiles}.md`, `.claude/instructions/{gopass-references,install-shell-hook,add-tui-screen}.md`, both indexes if files are added, `.claude/CLAUDE.md`, `README.md`, `CHANGELOG.md`, roadmap status | B to E | settings, new commands and keys, the exact "never blocks" meaning, remaining limits |

Order: A first (signatures early); B, C, D, E1 in parallel (E1 merges after B); then E2, E3; then F; then the manual checklist.

**Phase 3's data-loss fixes** (hook installer and dotfiles, phase 3 section 3.4) are to ship as a standalone fix PR that may land before or alongside this phase. It owns `internal/hook/install.go`, its new files, the existing hook tests, `commands/envmgr/hook` and the dotfiles code. Phase 2 edits **none** of those: B only adds its own test file (and no golden or `testdata` file), so either merge order works. If the fix PR renames a helper that file reuses, whoever merges second adapts: B's file is the only phase 2 file to change. Docs both touch (for example `tray.md`, `install-shell-hook.md`) are merged in turn.

### 7.1 Smallest useful version [proposed, owner question 11]

If the phase must be cut, ship first what answers "never blocks":
- **Bounded hook** (B, with the `Options` fields from A), including the `current` hint.
- **Async TUI activation with cancel** (E1, accepted after B).
- **`secrets status` and `secrets check`** (from A: `Probe`, `Verify`, `WithCancelSignals`, `secretcheck` with `Status`, `References`, `Check`, `Hint`; from D: those two commands). This is also all that phase 3 needs, except an offer to run setup.
- The tray guard test (done-when 6, `Perform` only), so the tray half of "never blocks" is proven. Small and optional to the user-visible result.

It meets done-when 1 to 7, and 8 for the check commands only. **Can follow:** reference editing (E2), the Secrets tab (E3), setup handoff (`SetupCommand`, `secrets setup`, `exec.go`), `Paths`, the tray retry item and the `Installer` declaration. Phase 5's tab package needs that follow-up first.

**`Installer` declaration.** Declaring it does save phase 5 an edit to `tui.go`: a new `Options` field must also be added to `env` and copied in `New`, all in `tui.go` (`internal/tui/tui.go:57-145`), and the phase 5 draft excludes that file from its tab package. The saving is only those few lines, and since phases 2 and 5 run one after the other there is no merge conflict either way. Keep it with the Secrets tab (the phase 5 draft relies on it); leave it out of the smallest version. Dropping it altogether is possible if phase 5 takes `tui.go` into its tab package.

## 8. Not in phase 2

Installing gopass and `secrets install` (phase 5); the wizard (phase 3); other providers; creating, editing, syncing or showing secrets; accepting parent-written values in the TUI; an asynchronous hook that applies at a later prompt (rejected: the next command would run with the old environment, and passing values between processes risks putting them on disk); automatic retry; caching values; hook or tray notifications about failed shells; `follow` or interactive-mode time limit changes; adding or removing gopass mounts; per-reference timeouts; the Unix limit that an interactive timeout kills only gopass; the phase 1 `run`-shell limit; remote or parent TUI screens.

## 9. Open questions for the owner

1. Is "bounded, announced, once per selection change, can be switched off" an acceptable meaning of "never blocks"? **Recommendation: yes.** The strict alternative (the hook never reads secrets) loses "pick a secret profile in the tray and shells get it".
2. Default hook budget? **5 s** (1 to 15 adjustable); adjust after real timings. A 3 s budget is snappier but risks failing the slow Windows GPG case.
3. Ship `ENVMGR_HOOK_RESOLVE=off`? **Yes**, cheap, and gives strict non-blocking to those who want it. Default on.
4. When the hook fails, keep the previous profile active (today) or deactivate it? **Keep** (phase 1 behaviour), with the loud message and the `current` hint. Deactivating is safer against "I thought I was on prod/dev" but changes the shell after a failure.
5. Add the tray item `Retry in open shells`? **Yes.**
6. TUI refuses references on parent-written profiles and points to the CLI? **Yes**: one acceptance path is easier to keep correct.
7. TUI asks before saving a path that is not listed (CLI only warns)? **Yes.**
8. `secrets status` and `check` print to stderr, not stdout? **Yes**; a later `--json` could define a stdout format.
9. Should `setup` refuse when a store exists? **Yes**; extra stores and mounts are gopass's job.
10. Install interface: declare it with the Secrets tab, with the `i` key left to phase 5? **Yes**; it saves phase 5 only a few lines in `tui.go` (7.1), so dropping it is acceptable if phase 5 then owns that edit.
11. Ship the whole phase at once, or the smallest useful version (7.1) first? **Smallest version first**: it closes the blocking gaps, including the key lookup that can hang a prompt, with the least new UI. The rest follows before phase 5. (If chosen, "one branch, one release" in section 7 applies to each of the two parts.)

## 10. Risks

- Timing tests may be flaky on slow CI runners: use wide margins and test the watchdog with stubs.
- A 5 s budget may be too short on some machines; the setting and `follow` are the way out.
- The abandoned key-store goroutine or OS dialog behaviour on Linux and macOS is untested.
- Handing the terminal from Bubble Tea to gopass while stdout is captured is the least proven part (Windows especially). If it fails, ship `envmgr secrets setup` and have the tab only show that command.
- E1 changes the TUI's synchronous model; races around cancel and exit need the `Shutdown` tests. Run `go test -race` where cgo is available.
