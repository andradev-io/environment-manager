# `envmgr shell <profile>`: a new shell with a profile

Owner request (2026-12-26): start the user's default shell with their normal setup plus one envmgr profile, without affecting terminals that are already running. Owner said "build directly".

Status: built on 2026-12-26 on branch `feat/envmgr-shell`, not merged. What has run and the limits: `.claude/docs/profiles.md`, "envmgr shell". Added while building: envmgr's state variables get a shadow too (no backup), so a startup file that activates another profile does not leave its name on these values; a pwsh from the Microsoft Store is started through its `WindowsApps` alias.

## Behavior

`envmgr shell <profile> [--shell bash|zsh|fish|powershell|pwsh|cmd]`

- Starts an interactive child shell on the current terminal and waits; `exit` returns. envmgr exits with the shell's exit code (like `run`).
- The profile is resolved like `run`: config-server variables, then gopass references (may prompt when stdin is a terminal). If anything fails, no shell starts. `cmd` accepts secret references here: nothing is written to disk.
- The child's environment is the current one with `shell.UseOps` applied: an already active profile is undone first, and `ENVMGR_PROFILE/REV/VARS/PREV_*` are set, `ENVMGR_PINNED=1`. So the prompt shows the profile, the hook leaves it alone and `envmgr deactivate` works inside.
- Startup files load as usual. After them the profile's values are set again, so the profile wins over a startup file that exports the same name. A value the startup files changed becomes the `ENVMGR_PREV_<VAR>` backup (so `deactivate` restores it).
- Hosts entries are never applied (machine-wide). If the profile has any, a stderr note says so and names `envmgr hosts apply <p>`.
- Never writes: `selected.json`, startup files, user or registry environment, the hosts file, the profile store.
- stderr, one line before: `envmgr: shell with profile "dev" (2 variables); "exit" returns`.

## Which shell

`--shell`, else:

- Unix: the executable in `$SHELL` when it is bash, zsh or fish; unset means `bash`; any other shell is an error naming `--shell`.
- Windows: the parent process when it is a known shell (pwsh, powershell, cmd, bash, zsh, fish), using its own executable path; else `pwsh`, else `powershell.exe`. For bash/zsh/fish asked by name, never `System32\bash.exe` or a `WindowsApps` alias (WSL does not inherit the environment).

`--shell powershell` / `pwsh`: `pwsh` means pwsh; `powershell` means `powershell.exe` on Windows, `pwsh` elsewhere.

## Setting values after the startup files

Values never appear in a file or a command line. Each profile variable is in the child environment twice: under its name and as `ENVMGR_SHELL_SET_<NAME>`. The init code holds only names (already validated `[A-Za-z_][A-Za-z0-9_]*`): if `NAME` differs from the shadow, back it up (or drop the backup when unset), then set `NAME` from the shadow; always remove the shadow.

| Shell | Start |
| --- | --- |
| bash | `bash --rcfile <tmp>/bashrc -i`; the file sources `~/.bashrc`, then the init code |
| zsh | `ZDOTDIR=<tmp>`; `<tmp>/.zshenv` and `.zshrc` source the user's own files with the user's `ZDOTDIR` (or `$HOME`), then the init code; `ZDOTDIR` and `HISTFILE` end up as the user would have them |
| fish | `fish -i -C <init>` |
| powershell | `-NoLogo -NoExit -Command <init>` (runs after the profile) |
| cmd | `cmd /K` with the environment only, no init and no shadows (no startup file worth overriding) |

The temp folder is private (0700), removed by the init code when it has run and again by envmgr after the shell exits.

envmgr ignores Ctrl+C and Ctrl+\ while the shell runs.

## Not doing

`--clean` environment, hosts, a TUI action, login shells, remembering a default profile.
