# Tray icon, machine-wide selection and the shell hook

Owner request: on Windows, a system tray icon from which the user picks the profile, applied to **open shells** (not to the registry). A terminal can override the tray (pinned) and go back with `envmgr follow`.

Code: `internal/selected` (selection file + sync decision), `internal/hook` (hook scripts, profile-file install), `internal/tray` (menu model, icon, Windows app), commands `select`, `selected`, `sync`, `follow`, `hook`, `tray` (packages `commands/envmgr/{selectcmd,selected,synccmd,follow,hook,tray}`; `select` is a Go keyword, hence `selectcmd`).

## Selection model

- One machine-wide selection per envmgr home: `<ENVMGR_HOME>/selected.json` = `{"profile": "<name>", "env": bool, "hosts": bool, "updatedAt": "<RFC 3339>"}`; `""` means none. `env` / `hosts` are the selected **scopes**. A file without them (written before scopes existed) means env only. Written atomically (temp file + rename, mode 0600; on Windows reads and renames retry briefly on sharing violations; `selected.WriteFileAtomic`, also used for `hosts-applied.json`). It holds a name only, never values.
- `selected.Selector`: `Get` (missing file = none; an invalid name in the file is an error, so it never reaches shell code), `Set(name)` (env only), `SetScoped(name, Scopes{Env, Hosts})` (at least one; `profile.ValidName`, the profile must exist), `Clear()` (writes an empty profile, so watchers see a change). `Selection.EnvProfile()` / `HostsProfile()`.
- `envmgr select <profile> [--hosts | --only env|hosts|all | --env]` / `envmgr select --none` set it (messages on stderr, nothing on stdout; with the hosts scope it says the hosts are not applied by select); `envmgr selected` prints the profile (or nothing) and the scopes on stderr.
- **The hosts scope is a record of intent.** The hook, `sync` and `follow` follow only the env scope (a hosts-only selection counts as none for shells) and never write the hosts file (that needs elevation). When the selection has the hosts scope and that profile is not the applied one (`hosts-applied.json`), `sync` prints one stderr line telling the user to run `envmgr hosts apply <p>` in an elevated shell, **once per selection change** (remembered by profile + `updatedAt` in `<ENVMGR_HOME>/hosts-hint.json`), so the hook does not repeat it on every prompt.

## Pinned vs following

A shell session is **pinned** when `ENVMGR_PINNED=1` is in its environment, otherwise it **follows** the selection.

| Action in the shell | Effect |
| --- | --- |
| `envmgr use p`, TUI activate | activates p and pins (`ENVMGR_PINNED=1`); later changes to p are still applied by the hook |
| `envmgr deactivate`, TUI deactivate | restores and clears the pin (the shell follows again from the next selection change) |
| hook / `envmgr sync` | applies the selection without pinning (emits `unset ENVMGR_PINNED`) |
| `envmgr follow` | clears the pin and applies the selection now |

`envmgr current` prints the profile on stdout as before; on stderr (when it is a terminal, or always with `--status`) it adds `(pinned)` or `(following tray)`, or for a following shell that does not have the selected profile `(following tray; selected "prod" is not applied here: run envmgr follow)` (details in `profiles.md`).

## `envmgr sync --shell S` decision table (`selected.Decide`)

| Session / selection | Output |
| --- | --- |
| pinned, its profile changed (`ENVMGR_REV`) | the same profile again, pin kept |
| pinned | nothing |
| no selection, profile active | deactivate code |
| no selection, nothing active | nothing |
| selected profile missing (deleted) | deactivate code if active, plus a stderr note |
| selection equals `ENVMGR_PROFILE`, profile changed | the same profile again |
| selection equals `ENVMGR_PROFILE` | nothing |
| otherwise (switch or first activation) | same code as `use`, but `ENVMGR_PINNED` is unset instead of set |

stdout carries code only (empty when nothing changes); a one-line notice goes to stderr when something changes. On error (unreadable selection, value the shell cannot represent) stdout is empty and the exit code is 1. `follow` = sync ignoring the pin, always clearing it (only `unset ENVMGR_PINNED` when the shell already has the selection).

A selected profile with secret references or a config-server source is resolved by `sync` without ever prompting and within the hook budget (`ENVMGR_HOOK_TIMEOUT`, default 5 s; `ENVMGR_HOOK_RESOLVE=off` skips such profiles; watchdog, progress line, Ctrl-C and the failure message: `secrets.md`, "Prompt hook budget"). If that fails, the shell keeps what it had (maybe the previous profile), stderr says NOT applied and names the `envmgr follow` command, and the hook does not retry until the selection changes. The tray only writes the selection and reads no secret.

### Refresh of the active profile

Activation records `ENVMGR_REV`, `profile.Revision()` of the **stored** profile: a hash of its variables, secret references and config-server source. Hosts entries do not count. `sync` compares it with the store before reading any secret or config server; when it differs (or is missing: a shell activated by an older envmgr) the profile is applied again (`selected.Refresh`), so removed variables are restored too and `ENVMGR_PREV_<VAR>` keeps the value from before the first activation. A value the user changed by hand in the shell is overwritten by a refresh, not before.

- Pinned shells refresh their own profile (decided: the pin chooses the profile, it does not freeze its values). A pinned shell ignores the selection completely; a deleted pinned profile leaves the shell as it is.
- A refresh that needs resolving follows the same rules as activation (never prompts, `ENVMGR_HOOK_TIMEOUT`, `ENVMGR_HOOK_RESOLVE=off`). On failure the shell keeps its values, stderr says `NOT refreshed` and names `envmgr follow` (pinned: `envmgr use <p>`), and the hook does not retry until the file changes again. With `ENVMGR_HOOK_RESOLVE=off`, literal values of a secret or config-server profile are not refreshed either.
- Changes only on a config server or in gopass are not detected.

## Shell hook (`envmgr hook <powershell|bash|zsh|fish>`)

Prints init code; `--install` puts it in the profile file (see `.claude/instructions/install-shell-hook.md`). On every check the hook:

1. unless the shell is pinned, does a cheap in-shell check of `selected.json` (path from `$ENVMGR_HOME` at that moment, else the default embedded at generation);
2. when `ENVMGR_PROFILE` is set (pinned or not), does the same check of `<home>/profiles/<name>.json`;
3. only when one differs from the value cached in the session, runs `envmgr sync --shell S` (absolute path of the binary that generated the hook) and evaluates its output.

PowerShell compares `LastWriteTimeUtc.Ticks` + `Length` (`[System.IO.FileInfo]`, no process); bash/zsh/fish read the file with the `read` builtin and compare the content (no fork). The two files are cached separately, so editing a profile never re-applies the selection after a `deactivate`. After a switch the next check runs one extra `sync` that changes nothing.

When each shell checks:

| Shell | Checks | What it cannot do |
| --- | --- | --- |
| zsh | before the prompt (`precmd`) and before each command line runs (`preexec`), so that line already expands the new value | change values between the commands of one line, loop or script, or in a running program |
| fish | `fish_prompt` and `fish_preexec` | the same |
| bash | `PROMPT_COMMAND`; also `preexec_functions` when bash-preexec is loaded before the hook | without bash-preexec, a line typed at an already shown prompt sees the old value (press Enter once). No `DEBUG` trap is installed: there is only one and it belongs to the user's tools |
| PowerShell | the `prompt` function | the same as plain bash: PowerShell has no preexec event, and taking over PSReadLine's Enter key would replace the user's binding |

The profile file block runs `envmgr hook <shell>` at each shell start, so installed hooks get the new script with the new binary, without `hook --install`. A shell still running the previous script refreshes only when `selected.json` changes.

A new shell syncs once on its first prompt. Guarantees (tested): nothing printed when nothing changed; `$?` / `$LASTEXITCODE` preserved; the existing prompt is kept (PowerShell wraps the current `prompt` function, bash prepends to `PROMPT_COMMAND` string or array, zsh uses `add-zsh-hook precmd`, fish a `fish_prompt` event function); sourcing twice is harmless (PowerShell detects its own wrapper, bash checks `PROMPT_COMMAND`). Paths are quoted with the same quoting functions as activation code; the PowerShell script is pure ASCII (`[char]0xNNNN` for other characters). cmd has no prompt hook: `hook cmd` fails with an explanation (use `envmgr follow --shell cmd` by hand).

Per-file logic (`internal/hook/manage.go`, shared with the planned setup wizard): `Inspect(kind, env, params)` / `InspectFile(kind, path, block)` read each profile file without writing and give a `FileState` with one `State`: `absent` (missing, or a dangling symlink), `no block`, `current` (install would change nothing), `stale` (a block that differs: old binary path, old format, edited), `manual` (no block, but a non-comment line already runs `envmgr hook <shell>`; `ManualLines`), `damaged`, `unsupported encoding`, `unreadable` (the file cannot be read: `*ReadError`, `ErrUnreadable`). PowerShell files carry a `Variant` (`windows-powershell`, `pwsh`). `FileState.Plan(op)` / `PlanFiles(states, op, only)` compute the change, `ApplyChange` / `ApplyFiles` write it. The command reads each file right before writing it (two profile paths may be links to one file). Today the command still treats `manual` like `no block` (install appends a block); only the state is reported to callers.

`--install` / `--uninstall` leave a profile file unchanged, report it and exit 1 (after handling the other files) when it is `damaged`, has an `unsupported encoding` (`internal/hook/check.go`), is `unreadable` or is `not writable` (`internal/hook/target.go`, `CheckTarget`/`CheckWrite`): `Change.Refused`, which `Apply` returns instead of writing; stderr says what to fix and, for install, prints the manual line.

**One-time backup.** Before the first change to an existing, non-empty profile file, `ApplyChange` saves a copy next to it, `<file>.envmgr-hook-bak-<UTC yyyymmdd-hhmmss>` (`BackupInfix`; a `-2`, `-3`... suffix when the name is taken), with the file's mode, and prints `envmgr: kept a copy of the previous <file> as <backup>` on stderr. Only once per file: when any `<file>.envmgr-hook-bak-*` exists, no new one is made (`Backups`, `NeedsBackup`, `BackupName`). The backup is written to a new temp file and hard-linked to its name (created exclusively where hard links are not supported), so it is never partial and never replaces a file. If the backup cannot be written, or the backups cannot be listed, the profile is not written. The infix differs from the dotfiles backups (`.envmgr-bak-`) so neither is mistaken for the other. `--dry-run` says `a copy of <file> would be kept as ...`. `ApplyOptions.NoBackup` skips it (no command flag sets it). Before writing, `ApplyChange` reads the file again: if it now holds what the change would write, nothing is done; if it differs from what was planned, `ErrChangedOnDisk` (`changed`), nothing written, and the command stops with that error. A marker counts only on a line of its own (surrounding whitespace, a trailing CR and a UTF-8 byte order mark on the first line allowed; envmgr has always written markers that way), so a comment quoting a marker, or `# >>> envmgr hook >>>>`, is the user's text. Damaged: every `# >>> envmgr hook >>>` line must be followed by its own `# <<< envmgr hook <<<` before the next begin marker, and every end marker must close a begin marker; otherwise the extent of the block is a guess that could delete the user's lines, so the line of the offending marker is printed. Unsupported encoding: a UTF-16 byte order mark (Windows PowerShell 5.1 `>` writes UTF-16 LE with one) or any NUL byte (UTF-16 without one); appending ASCII would corrupt the file, so the manual line (`ManualLine`) is printed instead. A UTF-8 byte order mark is fine (and kept). Not writable, checked only when the file would change: a read-only file (owner write bit missing, or it cannot be opened for writing), a symlink whose target does not exist (writing would replace the link), or not a regular file; the manual line is printed. `Apply` writes a new temp file created exclusively with a unique name (`.<name>.envmgr-tmp-*`) next to the real file (through a live symlink), restores the mode and renames it over the file. A hard-linked profile is therefore replaced: its other names keep the old content (accepted, documented; detecting link counts needs per-OS code).

Must be evaluated as a whole in PowerShell: `envmgr hook powershell | Out-String | Invoke-Expression` (the line-by-line `| Invoke-Expression` used for activation code would break the function definitions).

## Tray (`envmgr tray`, Windows only)

- Library `fyne.io/systray` v1.11.0 (no cgo on Windows; imported only from `_windows.go` files). Other platforms: `envmgr tray` fails with "tray is only supported on Windows" (`internal/tray/app_other.go`, runtime check in the command).
- `envmgr tray` relaunches itself as `tray --foreground` with `CREATE_NO_WINDOW | DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP` and returns (prints the PID); `--foreground` runs in place. One instance per envmgr home: named mutex `Local\envmgr-tray-<sha256(home)[:16 hex]>` (a second start reports "already running").
- Icon: generated in code (`internal/tray/icon.go`, `.ico` with 16 and 32 px, 32-bit, supersampled strokes with round caps), no binary asset. The mark is a pair of braces { } (variables, config) around two chevrons (stacked layers that swap); the left brace and lower chevron are olive, the right brace and upper chevron are white, the white layer drawn over the olive one (style reference from the owner). Profile selected (any scope) = olive and white; no profile selected (or the selected one is missing) = all gray. On a light taskbar (HKCU Personalize `SystemUsesLightTheme` = 1) the white layer turns dark and the olive deepens; the theme is re-read on every poll and refreshes only the icon. The 16 px image draws the braces 25% thicker for legibility. Tooltip `envmgr: <profile>` (env only), `... (env + hosts)`, `... (hosts only)`, `envmgr: none`, or `envmgr: <profile> (missing)`, plus `; hosts applied: <p>` when `hosts-applied.json` names a profile.
- Menu: one checkbox item per profile (sorted, checked when selected with any scope), each with a submenu: `Environment` and `Hosts` check items (the selected scopes) and `Apply hosts (asks for administrator)...`; then `None (deactivate)`, `Retry in open shells`, separator, `Open TUI`, `Open profiles folder`, `Start with Windows` (checked state from the registry), `Quit`. No profiles: a disabled "No profiles" item. More than 40 profiles: the first 40 plus a disabled "N more: use the TUI" item; a selection beyond the cap replaces the 40th entry so its check mark is visible.
- Refresh: every 2 s the tray re-reads the store, the selection, `hosts-applied.json` and the Run key, builds a new `Model` and applies only `Diff(old, new)` (a fixed pool of 40 menu items with their submenus is retitled, checked, shown and hidden), so CLI changes show up.
- `Retry in open shells` writes the current selection again with the same scopes (a new `updatedAt`), so every following shell's hook syncs once more at its next prompt: the way to retry after a hook gave up, since clicking the checked `Environment` again clears it. Enabled only while an existing profile is selected for at least one scope. If the file no longer holds the selection the menu showed (changed from the CLI since the last poll), nothing is written (`ErrSelectionChanged`); a profile deleted meanwhile is refused by `SetScoped`. The tray still does not know whether a shell failed.
- Clicks: `React(model, target)` returns the action (pure); `app.click` only reads the model, hands the action to `Perform(action, Effects)` (`internal/tray/perform.go`, platform-independent: the selector plus funcs for apply hosts, open TUI, open folder, autostart, quit) and refreshes. `Perform` runs on the item's own listener goroutine without the model lock, so the menu and polling go on while a UAC prompt is open. `Environment` / `Hosts` toggle that scope of the profile (another profile starts with no scope; turning the last scope off clears the selection) and call `selected.SetScoped` / `Clear`. **Choosing Hosts never writes the hosts file** (the tray is not elevated). `Apply hosts (asks for administrator)...` is the only way the tray applies hosts: it calls `ShellExecute` with the `runas` verb on the envmgr binary with `ElevatedApplyArgs(home, ENVMGR_HOSTS_FILE, p)` = `hosts apply <p> --home <home> [--file <f>] --pause` (an elevated process does not inherit this environment, hence the explicit home/file; `--pause` keeps its console open until Enter). Windows shows its UAC prompt; declining starts nothing. No silent elevation, no stored credentials. The argument builder and its Windows quoting (`WindowsCommandLine`, checked against `windows.DecomposeCommandLine`) are unit tested; the `ShellExecute` call is a thin untested wrapper. Other clicks open the TUI (Windows Terminal `wt new-tab ... envmgr tui` when `wt` exists and `ENVMGR_HOME` is not overridden, else a new PowerShell console running `& '<exe>' tui`), opens `<home>\profiles` in Explorer, or toggles `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` value `envmgr-tray` = `"<exe>" tray` (no admin; untoggle deletes the value).
- The tray never changes another process's environment nor the registry environment keys.
- Debug: `ENVMGR_TRAY_DEBUG=1` logs start, every model change (`Model.Summary()`) and clicks to `ENVMGR_TRAY_LOG` or `%TEMP%\envmgr-tray\debug.log`.

## Tests

- `internal/selected`: Get/Set/Clear, validation (invalid names, missing profile, tampered file), atomic writes under a concurrent reader, the decision table, a full sync/follow scenario simulated for all five shells, render errors leave no code, sync never pins while use does.
- `internal/hook`: golden snapshots per shell (`testdata/hook-*.golden`; regenerate with `go test ./internal/hook -update`), quoting/ASCII, install blocks, profile paths, install/uninstall planning (idempotent, CRLF kept, only the block removed); `install_safety_test.go`: damaged markers (missing end, missing end before the next block, end without begin) and UTF-16 files are refused with the line or encoding, `Apply` writes nothing for them, and good files (two complete blocks, UTF-8 byte order mark) still work; markers count only as whole lines (quoted markers and near-markers are user text; whitespace, CR and BOM tolerated). `apply_safety_test.go`: a user file or symlink named `<profile>.envmgr-tmp` is untouched, the mode is kept, read-only profiles and dangling symlinks are refused with nothing written (symlink cases skip on Windows without Developer Mode; run them in WSL). Real round trips with a test build (`testdata/envmgrtest`, the real root plus these commands) and a temp `ENVMGR_HOME`: bash (Git Bash on Windows; WSL's `bash.exe` is skipped) and PowerShell run select a, select b, `use c` (pinned stays on c), `follow`, `select --none`, use+deactivate then select; plus prompt/`PROMPT_COMMAND` preservation, `$?` / `$LASTEXITCODE`, silence when unchanged, sourcing twice. zsh/fish have snapshots only (not installed here).
- `internal/hook/manage_test.go`: every file state, plans per file, the one-time backup (once per file, a taken name, no hard links, a stop right after the backup), a file changed after it was read, one file reached through two paths, refused files untouched; `commands/envmgr/hook/manage_test.go` (one backup over repeated installs, an unreadable profile, linked PowerShell profiles).
- `internal/tray`: model (checked item, cap, missing selection, empty, scopes and tooltip), `Diff`, `React` (scope toggles, apply hosts), `perform_test.go` (every menu action on a secret profile with a fake gopass on `PATH` records no gopass call; retry keeps the scopes, refuses a changed or deleted selection, is disabled without a usable selection), icon structure and pixel colors for the four variants (active/none, dark/light taskbar), light-taskbar refresh, helper quoting, `ElevatedApplyArgs` and the Windows command-line round trip.
- `internal/selected`: old `selected.json` without scopes reads as env only; scopes written and read back; a hosts-only selection is "none" for shells. `commands/envmgr/synccmd`: `select --hosts/--only/--env`, `selected` scopes, the sync hint printed once per selection change.
- Commands: `commands/envmgr/{synccmd,hook,current,tray}` tests (`hook`: a damaged `.bashrc` is never written by install, dry run or uninstall; a UTF-16 Windows PowerShell profile stays byte-identical while the PowerShell 7 one is created; comments quoting both markers survive uninstall and install + uninstall; a read-only profile and a dangling symlink profile are `not writable` and unchanged).

Manual check done on Windows 11: `tray --foreground` started from a background process stayed alive, a second instance was refused, the debug log followed `select dev`, a new profile, `select --none` and a deleted selected profile; the detached `tray` launch started a windowless process (each stopped by its own PID). Clicking the real icon/menu could not be automated.

## Limits

- A shell picks up a change at its next prompt (zsh and fish: also before the next command), not while a command runs; shells without the hook (and cmd) only change with `follow`/`use`.
- After `deactivate` the shell is unpinned but only reacts to the next selection change (the hook caches the file state).
- Changes only on a config server or in gopass are not detected (the local profile file did not change); re-select or `follow`.
- A following shell whose selected profile failed to apply tries it again when the profile it still has is edited.
- Child shells inherit `ENVMGR_*` (including the pin) from their parent.
- "Start with Windows" always uses the default home (the Run entry cannot carry `ENVMGR_HOME`).
- The tray has no "remove applied hosts" item: use `envmgr hosts unapply` in an elevated shell. The submenu and the UAC launch were not clicked by hand in this change (only built and unit tested). Nor were `Retry in open shells` and the click path through `Perform` (phase 2 manual checklist).
- The hook embeds the absolute path of the binary that generated it; moving the binary needs `hook --install` again (the installed block is skipped silently when the binary is gone).
