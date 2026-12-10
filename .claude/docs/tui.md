# Terminal UI (`envmgr tui`)

Interactive Bubble Tea UI for profiles and their secret references. Code: `internal/tui` (`tui.go` frame and `Options`, `screen.go` interfaces, `profiles*.go` Profiles tab with `profiles_activate.go` async activation, `profiles_hosts.go`, `profiles_refs.go` reference form and picker, `secrets_screen.go` Secrets tab, `working.go` async jobs, `exec.go` terminal hand-off, `text.go` escaping and layout helpers, styles) and `commands/envmgr/tui` (cobra command, terminal wiring). Libraries: `github.com/charmbracelet/bubbletea` v1.3.10, `bubbles` v1.0.0, `lipgloss` v1.1.0 (these raised the `go` directive in go.mod to 1.24.2).

## Starting it

| Shell | Command |
| --- | --- |
| bash, zsh | `eval "$(envmgr tui)"` |
| fish | `envmgr tui --shell fish \| source` |
| PowerShell | `envmgr tui --shell powershell \| Invoke-Expression` |
| cmd | `envmgr tui --shell cmd > "%TEMP%\envmgr.cmd" && "%TEMP%\envmgr.cmd"` |

`envmgr` with no arguments opens the same UI (auto-detected shell) when stdin and stderr are terminals; otherwise it prints help as before (`runCommand` in `commands/envmgr/envmgr.go`, via `tui.ShouldLaunch` / `tui.Run`).

## How activation works (stderr / stdout split)

A child process cannot change its parent shell, so the TUI follows the same contract as `use` / `deactivate`:

- The UI is drawn on **stderr** (`tea.WithOutput(stderr)`, alt screen). Keys come from stdin when it is a terminal, else from the controlling terminal (Bubble Tea opens `/dev/tty` / `CONIN$`). Colors are detected on stderr, so a captured stdout does not disable them.
- Activate (`enter`/`a`) and deactivate (`d`) end the program; the command then writes the code from `shell.Use` / `shell.Deactivate` (same functions, same `--shell` flag and auto-detection as `use` / `deactivate`) to **stdout**, and a one-line confirmation to stderr. The shell evaluates stdout.
- Activating pins the shell (`ENVMGR_PINNED=1`, like `use`): it ignores the tray / `envmgr select` until `envmgr follow`; deactivating unpins it (`.claude/docs/tray.md`).
- Quitting (`q`, `esc`, `ctrl+c`) writes nothing to stdout. **esc hold:** when esc just cancelled running work (an activation, a path check, a test, a check, a setup check), further esc presses do not quit until another key is pressed (`env.holdEsc`), so pressing esc repeatedly to cancel never leaves the TUI.
- Render errors (for example a newline value with `--shell cmd`, a reserved variable in a hand-edited profile) are shown in the status line; the UI stays open and nothing is written.
- **stdout is a terminal** (started without `eval`/pipe): nothing would evaluate the code, so activate/deactivate open a notice instead of exiting. It shows the exact one-liner (`eval "$(envmgr use dev --shell bash)"`, `envmgr use dev --shell powershell | Invoke-Expression`, ...) and how to start the TUI wrapped; `c` copies the one-liner (system clipboard via `atotto/clipboard`, falling back to the OSC 52 terminal escape). The status line also shows the wrapped start command in this case.
- Secret references (`secrets.md`) show as `-> gopass path`, revealed or not, and are never resolved for display. `s` / `e` edit them (reference form below), `x` deletes one. When stdout is a terminal, activation reads nothing.
- **Activation without a freeze.** A profile with secret references or a config-server source is resolved in a background command (`profiles_activate.go`), so the screen keeps drawing and handling keys. A box shows `Activating <p>`, `Fetching variables from the config server` and/or `Reading N secret references (never prompts)`, the elapsed seconds (`(secrets give up after 15s)` when it reads secrets; ticks come from `Options.Tick`) and `esc cancel`; when the box does not fit, plain lines are drawn and the middle ones dropped first so `esc cancel` stays. **esc** cancels (gopass and what it started are killed; the key lookup is abandoned if it ignores the cancel), the TUI stays open with `activation of "p" cancelled; nothing was changed`; **ctrl+c** quits with nothing on stdout. Every other key is ignored, so a second enter starts nothing. A result that arrives after a cancel is dropped. Secrets are read without prompting (the TUI owns the terminal), with the 10 s per command and 15 s per batch limits. On a secrets failure a notice shows the error and, when a prompt could help, the `envmgr use` one-liner and `envmgr secrets check <p> --decrypt`; otherwise `envmgr profile show <p>` to fix the reference. Other errors go to the status line. Resolver notices (stale config cache, skipped keys) are printed on stderr before the confirmation, or under the error in the notice. Scope `b`: the variables are resolved first, the hosts are written only after that succeeded, then the TUI exits; a cancel writes no hosts. Profiles without references or a source activate at once, as before.
- **Shutdown.** Bubble Tea does not wait for running commands when it exits, so `commands/envmgr/tui` calls `App.Shutdown(3s)` on every exit path (quit, error, signal, panic): it cancels every job and waits for the work functions to return, so no gopass started by the TUI outlives envmgr. When something did not stop in time it prints `envmgr: warning: N cancelled operation(s) did not stop within 3s` on stderr.
- Values are never written to stdout except inside activation code. On screen they are masked (`********`) unless revealed with `r`; revealed values have control characters escaped (`\n`, `\x1b`, ...), so a value cannot drive the terminal.

## Screen: Profiles

Left pane: profiles (`>` marks the cursor, `*` the active profile from `ENVMGR_PROFILE`). Right pane: the selected profile's details in two sections, **Variables** and **Hosts**, with a `[Variables (n)] Hosts (m)` line under the title. Header: tabs, active profile, target shell. Bottom: status line, then the help bar (always shown; `? help` and `q quit` are never cut).

| Key | Action |
| --- | --- |
| up/down, j/k (home/end, g/G) | move in the focused pane |
| left/right, h/l | focus profiles / details pane |
| tab, shift+tab | with the details pane focused: switch Variables / Hosts (the screen claims the key through `KeyClaimer`); with the list focused they keep their screen meaning |
| enter, a | activate the selected profile (exits, prints code). A profile with hosts entries first opens the scope dialog: `e`/enter environment (as before), `h` hosts only (envmgr writes the hosts file, the TUI stays open and shows the result or the permission error in the status line), `b` both (hosts first; on failure nothing is printed and the TUI stays open; on success it exits with the environment code), esc cancels. Profiles without hosts activate directly, as before |
| d | deactivate the active profile (exits, prints code); "no active profile" otherwise |
| n | new profile (name checked with `profile.ValidName`, must not exist) |
| e | set a variable: key then value (enter/tab moves, enter on value saves). With the variables pane focused, key and value are prefilled from the selected variable. Keys checked with `profile.ValidVar` and the `ENVMGR_` reserved prefix, like `envmgr set`. The value field is masked unless revealed. On a secret reference it opens the reference form instead. Setting a literal over a reference stays refused (`... is a reference; press s to change it, or x to delete it first`) |
| s | secret reference form (Variables section; in Hosts it says `references belong to Variables (tab)`): with the variables pane focused it is prefilled with the highlighted variable (a reference's path and field; a literal gives only its name, never its value), otherwise empty for a new reference. See "Reference form" |
| x | delete the selected variable or reference (variables pane focused; no confirmation) |
| e, x in the Hosts section | add / edit (prefilled when the details pane is focused) / delete a hosts entry: fields ip, hostnames (space separated), comment; tab/up/down move, enter validates the field and saves on the last one. Same rules as `envmgr profile hosts add` (`internal/hostspec`; critical names refused). Editing an entry replaces it (names and comment). Only the profile file changes; the status line reminds to apply again when the profile's hosts are applied |
| D | delete the selected profile, `y` confirms, `n`/`esc` cancels |
| r | reveal / mask values |
| / | filter profiles (case-insensitive substring; enter keeps, esc clears) |
| ? | help overlay (any key closes) |
| tab, shift+tab | next / previous screen (Profiles, Secrets) |
| q, esc, ctrl+c | quit without output (`ctrl+c` works in every mode; in prompts and running work `esc` cancels instead; see esc hold) |

All store access goes through `profile.Store`. Editing a profile that is active shows a reminder to activate it again (the shell keeps the old values until then). The profiles are read again when the tab is shown (`Shower`).

### Reference form (`profiles_refs.go`)

```
Secret reference in "dev"  (envmgr only reads; create secrets with gopass)
variable: API_KEY
gopass path: work/api/dev
field (empty = password, first line):
```

Keys: enter validates the field and moves on (saves on the last), tab/down and shift+tab/up switch field, **ctrl+l** opens the path picker, esc cancels. A field of exactly `password` shows the hint that empty reads the first line and `password` means a field with that name.

- **Picker:** names from `gopass ls --flat` (never decrypts), loaded in the background (esc returns to the form at once). Type to filter (case-insensitive substring), up/down (ctrl+p/ctrl+n, home/end), enter picks. If gopass is not usable it shows the hint and you can still type the path. A name holding control or invisible characters cannot be picked.
- **Save**, in this order: the variable name (`checkVarName`) and the reference (`profile.SecretRef.Validate`); then the path is checked against the listing in the background (`checking the path in gopass (never decrypts); esc back`). A path that is not listed, is a folder, or could not be checked needs `y`: `this path is not in gopass; save it anyway? (y/n)` (or `... is a folder in gopass, not a secret`, `... could not be checked: <hint>`, plus the `/` hint for a `\`). The question and the status never repeat the typed path (it might be a secret pasted by mistake). The CLI only warns. Then, when a literal of that name (also differing only by case) exists: `API_KEY has a stored value; replace it with the reference? The value is deleted. (y/n)`; `n` changes nothing.
- The write runs under `store.WithLock` and aborts with `profile changed meanwhile; try again` when what it would replace is not what was confirmed. The status confirms without the path (`saved the reference API_KEY in profile "dev"`, what was removed, and `it is active: activate it again to apply`). A profile deleted meanwhile, or that cannot be read, is reported and nothing is saved.
- **Profile written from another machine** (`RemoteWritten`): refused in a notice that explains why and shows `envmgr secrets ref <p> <VAR> <path>` to review and accept in the shell. The TUI never accepts parent values.
- Typed or pasted text with control or invisible characters (tabs, escapes, bidi marks) is refused, nothing inserted (`text.go`: `inputSafe`, `safeText`), since the input would silently change it. A stored reference whose path or field holds such characters cannot be opened in the form; the status names the CLI command.

## Screen: Secrets

Opened with `tab`. gopass runs only once the tab was first shown (`Shower.OnShow`), always in the background; showing it again checks again only when the references in the store changed.

```
 gopass 1.17.4   /usr/bin/gopass
 store: ready, 42 secrets
 References (3, 1 problem)
   PROFILE  VARIABLE  SECRET                      LISTED   TEST
 > dev      API_KEY   gopass work/api/dev         yes      ok
   prod     TOKEN     gopass work/tok             MISSING  -
 old: cannot read profile (...)
```

| Key | Action |
| --- | --- |
| up/down, j/k (home/end, g/G) | move |
| c | check gopass, the store and every reference's path again (never decrypts; clears test results) |
| t | test the selected reference: read it without prompting, throw the value away |
| T | test all references (one never-prompt batch, gives up after 15 s; the rest stay `not tested`) |
| enter | details box: the reference, listed, test result, the full error and the next command (`c` copies it) |
| s | set up a store, only when gopass has no store (below) |
| i | install gopass, only when gopass is not installed (below) |
| esc | cancel a running check, test, setup check or install plan (gopass is stopped) |

- TEST column: `ok`, `locked`, `no field`, `failed`, `not tested`, `-` (missing or not checked); LISTED: `yes`, `MISSING`, `?`. Always text, never colour only. Profiles that cannot be read are listed as rows of their own. While a test or setup check runs, the screen captures the keys; while a plain check runs, keys stay free (tab switches screens) and esc cancels it.
- Header: version, path and store state, with `secretcheck.Hint` for any state but ready (`; or press s to run it from here` for no store); a cmd note (`--shell cmd` cannot activate profiles with references). Empty: `no references; press tab, then s on a variable`. Below 60 columns the table is `PROFILE VARIABLE  STATE` and the path is in the details box.
- **Store setup** (`s`): `n` new store (`gopass setup`), `c` clone (asks for the URL, typed masked since it may carry credentials; refused like `envmgr secrets setup --clone`, never shown), esc cancels. It checks again that there still is no store, then hands the terminal to gopass (`exec.go`): Bubble Tea releases the screen (`tea.Exec`), envmgr prints `running gopass setup; envmgr does not copy or upload your private key: bring it yourself as described by gopass`, gopass runs with its stdout and stderr on `Options.Terminal` (envmgr's stderr terminal, set explicitly, never stdout) and Bubble Tea's terminal input as stdin; afterwards envmgr prints how it ended (`finished`, `ended with exit code N`, `was interrupted`) and `press Enter to return to envmgr`, waits for a line (or end of input) also after a failure, then the TUI redraws and checks again. Without `Options.Terminal` (not interactive), `s` points at `envmgr secrets setup`.
- **gopass install** (`i`, phase 5; `secrets_screen_install.go`): offered (help bar, and `; or press i to install it from here` in the header hint) only when `Options.Installer` is set and the last check found gopass `not installed`; not for an unknown version or a too old gopass (a program called gopass is there). The installer is `gopassinstall.NewInstaller` (`commands/envmgr/tui`), the same install as `envmgr secrets install` (`secrets.md`).
  1. `Plan` runs in the background (it asks the package managers read-only questions and changes nothing); esc cancels it, and no new plan starts before the previous call has returned.
  2. The review shows every line of the plan, escaped and scrollable (j/k, pgup/pgdown, g/G), with `ADMINISTRATOR RIGHTS: ...` pinned in full under the title when a command runs elevated (a plan without elevation says that envmgr starts nothing as administrator and that a manager may still ask for permission). A manual plan (for example gopass on Debian or Ubuntu) shows instructions only and offers no run. A manual plan also hints that a gopass listed as installed is not on this terminal's `PATH`. The answer defaults to no: `n`, esc, enter or `q` close it. `y` runs only when the last drawn frame is this review (not the help overlay, a too small screen or a resize not drawn yet; `env.frame` in `tui.go`, which draws the body before the status and help bars), that frame shows the elevation warning in full and at least one command line, and every command line has been on screen at the current width. Otherwise `y` does nothing and the footer or status line says why; a screen too small for the review says so.
  3. `y` hands the terminal to `<envmgr> secrets install --expect-plan <id>` (with the flags the plan was made with; no query runs for it) through `exec.go`: the child's output goes to `Options.Terminal`, never stdout; sudo and the managers ask their own questions there; envmgr waits for Enter afterwards. The child's exit code becomes the status line: 0 finished, 3 not finished (follow the instructions the child printed above `press Enter`: manual parts, or gopass installed by a manager but not found on this `PATH`, which the review also shows as a note), 2 nothing was installed (the plan changed or was refused; press `i` to review again), 130 interrupted, anything else failed. Then gopass is checked again.
  - In an elevated Windows terminal the plan is made without `--allow-elevated`, so winget and scoop entries show as needing a normal terminal.
  - Without `Options.Terminal` (not interactive), or when envmgr cannot tell its own path, the command sets no installer and `i` is not offered.

## Screen: Requests (phase F)

Branch `phase-f` only (admin panel phase F, `packages.md`, "Remote package requests"). The third tab, registered only when `Options.AgentDir` names the agent folder (`commands/envmgr/tui` sets it from `remote.AgentDir()`; when that fails there is no tab). It is read-only: it reads the binding (`remote.CurrentBindingID`, `remote.LoadBinding`) and the request store (`remote.PackagesStore(dir).List()`, no sweep, no write), and it never reaches the installer.

- It lists the open requests (`planning`, `awaiting_approval`, `running`) of the current binding, oldest first; a waiting record at or past its `expiresAt` is left out (only a writer's sweep stores `expired`), a running one never. The title is `Requests (N)` while N requests await approval, else `Requests`. The status line says `N open package request(s); nothing is installed until you approve one here`.
- It reads again when the tab is opened (`OnShow`), with `r`, and after a hand-off ends. A binding or store that cannot be read (damaged, a newer version, a folder in place of the store) shows nothing and the status `the package requests on this machine cannot be read`. No binding: `This machine is not joined to a parent, so it has no package requests.`; no open request: `No package request from <parent> is open on this machine.`.
- `enter` shows the details of the selected request (what it asks for, who asked, times, the stored plan summary; esc closes them) and ends with `The full review, with every command, is shown by envmgr packages pending approve before it asks.`; no command line is in the store.
- `a` hands the terminal to `<own executable> packages pending approve <id>` through `exec.go` (the same hand-off as the gopass install: output on `Options.Terminal`, Enter afterwards), only for a request awaiting approval (else `only a request awaiting approval can be approved`); `x` to `packages pending reject <id>`, not for a running one (`a running request cannot be rejected`). Those commands read the store again, show what they will do and ask. When the hand-off ends, the status line says how it ended (named without the id). `Options.Executable` (default `os.Executable()`) is the program; when envmgr cannot tell its own path, nothing runs.
- `envmgr tui --help` names the tab.

## Sizes and colors

Two panes from 60x15 up; narrower terminals show only the focused pane (switch with h/l); lists scroll to keep the cursor visible; below 24x6 only a "terminal too small" message is drawn. Resizes are handled through `tea.WindowSizeMsg`. Colors are `lipgloss.AdaptiveColor` (light and dark backgrounds); `NO_COLOR` (any non-empty value) forces the plain profile. Selection and the active profile also have text markers, so nothing depends on color.

## Design and extension point

- `App` (`internal/tui/tui.go`) is the frame: header with the tab list, status line, help bar, help overlay, global keys. It holds `[]Screen`; `New` registers `Profiles` and `Secrets`, and on branch `phase-f` `Requests` when `Options.AgentDir` is set. Key messages go to the active screen; every other message (results of background work, ticks) goes to **all** screens, so a result is not lost after a tab switch, and each screen ignores what is not its own.
- `Screen` (`internal/tui/screen.go`): `Title`, `Update`, `View(width, height)`, `Capturing` (screen owns every key, e.g. text input), `Status`, `ShortHelp`, `FullHelp`. A screen ends the program with output by returning a command that yields `ExitMsg{Result}`; the command package prints `Result.Code` to stdout. Remote / parent screens plug in here; see `.claude/instructions/add-tui-screen.md`.
- Screens share `env` (store, shell kind, lookup, stdout-is-terminal, copy function, styles, active state read once at start, the hosts file, the jobs, the checker, the terminal, the esc hold).
- `Options` beyond store, shell, lookup, copy, styles, command and `HostsFile` (default `hosts.ResolvePath`): `Secrets` (provider for activation reads; nil = gopass), `Tick` (redraw ticks, `tea.Tick` in production, nil in tests), `KeyLookup` (config-server API key lookup given the activation's context; nil = the resolver's context-aware default), `Checker` (`secretcheck.Gopass` for the Secrets tab and the reference form; nil = the real gopass), `Environ` (environment gopass is looked up and run in; nil = `os.Environ()`, the active profile is always undone first), `Terminal` (the `*os.File` handed to `gopass setup`/`clone`: envmgr's stderr terminal, set only when interactive; never stdout), `Installer` (`secretcheck.Installer`, the Secrets tab's gopass install; `commands/envmgr/tui` sets `gopassinstall.NewInstaller` only when `Terminal` is set).
- Optional `KeyClaimer` (`ClaimsKey(key)`): a screen may take a global key (tab, shift+tab, esc) in its current state (Secrets claims esc while a check runs).
- Optional `Shower` (`OnShow() tea.Cmd`): called when the tab becomes active; Secrets starts its first check, Profiles reloads.
- Background work (`working.go`): `env.jobs.start(work)` returns a job (generation, context, start time) and the command that runs `work`. Cancel with `jobs.cancel(job)`; a message whose generation is not the screen's current one is dropped. `App.Shutdown` cancels every job and waits for the work functions. `View` and `Update` never block: all gopass, network and key-store work runs in a `tea.Cmd`. The activation result carries secret values: it is never formatted or logged (`activationDoneMsg` redacts itself in `%v`).
- Terminal hand-off (`exec.go`, `terminalCommand`, run with `tea.Exec`; plain `tea.ExecProcess` would restore the screen at once and hide the output): sets the child's stdout and stderr to `Options.Terminal`, ignores the writers Bubble Tea offers, keeps Bubble Tea's terminal input as stdin, waits for Enter after the child (one byte at a time, discarded), returns the child's error. Meant for later installers too.
- Text inputs use a static cursor, so there are no blink timers.

## Tests

- `go test ./internal/tui`: drives the model with `tea.KeyMsg` / `tea.WindowSizeMsg` values through a harness that executes returned commands synchronously (no terminal). Covers navigation, active marker, mask/reveal and escaping, create profile (invalid, duplicate), add/edit/delete variable with store assertions in a temp dir, reserved/invalid names, delete confirmation, activate/deactivate code equal to `shell.Use` / `shell.Deactivate` for bash and PowerShell, render errors, quit with no result, the stdout-is-terminal notice and copy, filter, help overlay, and that every frame fits its size (120x40 down to 10x3, every mode).
- `internal/tui/hosts_test.go`: sections and tab, add/edit/delete hosts entry (invalid IP/name/critical refused in place), the scope dialog (environment, hosts only, both, failure shown in the status line with nothing printed, cancel, stdout-is-terminal), frames fit with the hosts modes. Uses a temp hosts file; `TestMain` points `ENVMGR_HOSTS_FILE` at a missing file.
- The harness can hold commands (`hold`, `held`) to run them later or concurrently, for background work. `fakecheck_test.go` is a fake `secretcheck.Gopass`. `activation_test.go` (async activation, cancel, late result dropped, hung key lookup ended by esc), `profiles_refs_test.go` (form, picker, confirmations, changed-meanwhile, remote-written refusal, path never echoed), `secrets_screen_test.go` (states, tests, details, setup and hand-off), `secrets_screen_install_test.go` (the `i` key with a fake installer: when it is offered, cancel, review, manual plans, the hand-off and each child exit code), `exec_test.go` (child output on the given terminal, never stdout; waits for Enter after success and failure; end of input; exit code kept), `process_test.go` (`Shutdown` ends a real fake-gopass tree), `quit_test.go` (esc hold, no code after quit), `review_fixes_test.go` (empty clone URL, unreadable profile during a save, control and bidi text refused in inputs, picker and stored references).
- `internal/tui/requests_test.go` (phase F): which records show, the badge, unreadable stores, the details, the `a` and `x` hand-offs and their refusals, and that the tab writes nothing; `commands/envmgr/tui/deps_test.go` (the TUI, the tray and `internal/pkgrequest` cannot reach the installer) and `f_fx_help_test.go` (the help names the tab).
- `go test ./commands/envmgr/tui`: runs the real `tea.Program` through the cobra command with key bytes on stdin and stdout/stderr captured; asserts stdout is exactly the `use` code and empty on quit.
- Not run by hand: the hand-off to a real `gopass setup`/`clone` in a real terminal (with `eval "$(envmgr tui)"` and the PowerShell pipe, Windows included), type-ahead and Ctrl-C at the Enter wait, and the progress box in a real terminal (phase 2 manual checklist).

## Limitations

- Values are single-line in the editor (the text input drops newlines; set multi-line values with `envmgr set`).
- `e` with a changed key adds a new variable; it does not rename the old one.
- The active profile shown is read once at start (it is the calling shell's environment).
- Profiles, secrets and (branch `phase-f`) this machine's package requests; parent screens are future work.
- The Requests tab was tested with fakes only (`internal/tui/requests_test.go`); the hand-off to a real `pending approve` in a real terminal was not run.
- The gopass install (`i`) was tested with a fake installer only (`secrets_screen_install_test.go`); it was never run against a real package manager or in a real terminal.
- A config-server key lookup that ignores cancelling (a hung OS key store) is abandoned on esc or quit and runs on in its goroutine until the process exits.
- No hosts "unapply" key; use `envmgr hosts unapply` (or `deactivate --only hosts`). Applying hosts from the TUI needs the TUI itself to run elevated.
