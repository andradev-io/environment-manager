# Environment profiles

Named profiles, activated per shell session. A profile holds **environment variables, hosts entries, or both**, and the user applies whatever they want: environment only (default), hosts only, or both (owner request). Implemented in `internal/profile` (storage, hosts entries), `internal/shell` (shell code generation), `internal/hostsapply` (applying a profile's hosts) and the commands under `commands/envmgr/{use,deactivate,list,current,set,unset,run,shellcmd,profile}`. Hosts entries: see "Hosts entries" below and `hosts.md`; step by step: `.claude/instructions/profiles-with-hosts.md`.

## Storage

`internal/profile.Store`: one JSON file per profile at `$ENVMGR_HOME/profiles/<name>.json` (default `<user config dir>/envmgr`), mode 0600. Profile names match `^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`; variable names match `^[A-Za-z_][A-Za-z0-9_]*$` (`profile.ValidVar`). Names starting with `ENVMGR_` (case-insensitive) are reserved for envmgr's state and rejected by `set`, `use` and `run`.

File format: `{"name", "vars": {...}, "hosts": [{"ip", "names": [...], "comment"?}]}`. `hosts` is omitted when empty, so files written before hosts existed load unchanged and a variables-only profile is saved byte for byte as before. A profile with neither vars nor hosts is valid. Variables can also be references to gopass secrets (`"secrets"` field, old-version marker, store lock): see `secrets.md`. Version note: an older envmgr reading a newer file ignores `hosts`, and drops it if it saves the profile (`set`/`unset`).

## Hosts entries

- `profile.HostEntry{IP, Names, Comment}`. Validated with the same functions as the hosts file (`internal/hostspec`, shared by `internal/hosts` and `internal/profile`, so there is one implementation and no import cycle): IPv4/IPv6 via `net/netip` (no zone ids, no leading zeros), RFC 1123 names lower-cased and de-duplicated, 1 to 32 names per entry, at most 256 entries, an IP in one entry only, a name mapped once. `Comment` is optional (at most 128 bytes, no `#`, no control or format characters) and stays in the profile: it is not written to the hosts file.
- Critical names (`localhost`, `broadcasthost`, `ip6-*`) are refused when an entry is added and when a profile is applied (never with `--force`); a hand-edited profile containing one still loads.
- Store helpers: `SetHost(profile, ip, names...)`, `SetHostEntry(profile, entry)` (with comment), `UnsetHost(profile, hostname)`; `Profile.AddHost`, `RemoveHostname`, `RemoveHostIP`. Adding a name already mapped to another IP moves it (same rule as `hosts add`).
- Editing: `envmgr profile hosts add <profile> <ip> <hostname>... [--comment c]` (creates the profile if missing), `envmgr profile hosts remove <profile> <hostname>|<ip>`. These edit the profile file only. (Chosen over top-level `host-set`/`host-unset`: it mirrors `envmgr hosts add|remove` and keeps the top level for applying.)
- Applying is machine-wide, not per shell: see "Scopes" below and `hosts.md` ("Profile hosts").

## Why activation prints code

A child process cannot change its parent shell's environment. `use` and `deactivate` therefore print shell code on **stdout** for the shell to evaluate; messages and errors go to **stderr**. On any error (unknown profile, bad shell, value the shell cannot represent) stdout stays empty and the exit code is 1, so `eval` evaluates nothing.

## State variables (in the shell's own environment)

| Variable | Meaning |
| --- | --- |
| `ENVMGR_PROFILE` | name of the active profile |
| `ENVMGR_REV` | revision of the stored profile when it was applied; the hook applies the profile again when it differs (`tray.md`, "Refresh of the active profile") |
| `ENVMGR_VARS` | comma-separated, sorted names of the variables the profile set |
| `ENVMGR_PREV_<VAR>` | value `<VAR>` had before activation; absent means `<VAR>` did not exist |
| `ENVMGR_PINNED` | `1` when the session chose its profile (`use`, TUI activate): it ignores the machine-wide selection until `envmgr follow`; cleared by `deactivate`, `sync` and `follow` (`.claude/docs/tray.md`) |

`use <p>` emits, in order: restore every variable in `ENVMGR_VARS` (to `ENVMGR_PREV_<VAR>`, or unset it) and drop its backup; for each variable of `p`, back up its original value (the backup of the previous profile if it managed it, else the current value) and set it; set `ENVMGR_PROFILE` / `ENVMGR_REV` / `ENVMGR_VARS`, then `ENVMGR_PINNED=1` (`shell.UseOps`; `shell.FollowUseOps`, used by `sync`/`follow`, unsets it instead). Switching A to B therefore restores variables A set and B does not, and re-running `use` on the same profile keeps the true original as backup. `deactivate` restores everything and unsets the state; with nothing active it prints nothing. Names read back from `ENVMGR_VARS` are re-validated, so a tampered value can never inject a name into shell code. Backups are computed by envmgr from its inherited environment (only exported variables are visible).

**Case of names.** On Windows the process environment is case-insensitive, whatever the shell, so envmgr treats `API_KEY` and `Api_Key` as one variable there (`shell.useOps` with its fold flag; tests inject it). Switching from a profile that manages `API_KEY` to one that sets `Api_Key` backs it up from `ENVMGR_PREV_API_KEY` (never from the active profile's value, which may be a secret) and emits the managed spelling `API_KEY`, so Git Bash, whose shell variables are case-sensitive, keeps one variable. A profile holding two literals that differ only by case is refused at activation on Windows (error naming both; `unset` one) and works unchanged on Linux/macOS, where such names stay distinct. Limit: a variable the active profile does not manage keeps whatever spelling the shell has, so in Git Bash a profile's `Api_Key` next to an inherited `API_KEY` gives two shell variables.

## Shell support (`--shell`, default: powershell on Windows, else from `$SHELL`)

| Shell | Activate | Set / unset form | Quoting |
| --- | --- | --- | --- |
| bash, zsh | `eval "$(envmgr use dev)"` | `export V='..'` / `unset V` | single quotes, `'` written as `'\''` |
| fish | `envmgr use dev --shell fish \| source` | `set -gx V '..'` / `set -e V` | single quotes, `\` and `'` backslash-escaped |
| PowerShell | `envmgr use dev --shell powershell \| Invoke-Expression` | `$env:V = '..'` / `$env:V = $null` | printable ASCII in single quotes (`''` for `'`); every other character (newlines, typographic quotes, non-ASCII) as `[char]0xNNNN`, so output is ASCII and one statement per line (Invoke-Expression evaluates piped lines one by one; Windows PowerShell decodes native output with the OEM code page) |
| cmd | `envmgr use dev --shell cmd > "%TEMP%\envmgr.cmd" && "%TEMP%\envmgr.cmd"` | `@set V=..` / `@set V=` | unquoted, `^ & \| < > ( ) "` caret-escaped, `%` doubled; assumes delayed expansion off (the default) |

Without `--shell`, outside Windows (`shell.Detect`): `$SHELL` fish, zsh or pwsh gives that syntax; tcsh, csh, bsd-csh, nu, elvish, xonsh and rc can run none of the code, so `use`, `deactivate`, `sync`, `follow` and `refresh` of the active profile exit 1 with nothing on stdout and suggest `envmgr run <profile> -- <shell>` (the TUI opens but refuses to activate or deactivate; `--only hosts` and `refresh` of another profile still work); everything else, unset included, gets bash code, which sh, dash, ksh, mksh, busybox ash, yash and posh evaluate. `$SHELL` is the login shell, not necessarily the running one: `--shell` states it.

Limits: values containing NUL are rejected for every shell. cmd only accepts printable ASCII and tab (it cannot hold newlines in a `set` line and decodes batch files with the console code page); other values, including the backup of an existing non-ASCII variable, make `use --shell cmd` fail with an error suggesting PowerShell. Windows PowerShell 5.1 and cmd cannot set a variable to an empty value: the assignment removes the variable instead. For the same reason 5.1 cannot back up a variable that is already empty — possible only when it was inherited from a POSIX parent — so deactivate restores such a variable as unset. pwsh 7.7.1 keeps empty values (seen in `lab/shells`, on Linux; other pwsh 7 versions and pwsh 7 on Windows were not tried).

## Scopes: environment, hosts, both

| Command | Environment (shell code on stdout) | Hosts (written by envmgr into the hosts file) |
| --- | --- | --- |
| `use p` (default), `use p --only env` | yes | no |
| `use p --hosts`, `use p --only all` | yes | yes |
| `use p --only hosts` (= `hosts apply p`) | no, stdout stays empty | yes |
| `deactivate` / `--hosts` / `--only hosts` (= `hosts unapply`) | same pattern | removes the applied profile's group |

- The environment part is per shell (code on stdout, as above). The hosts part is machine-wide: envmgr writes the managed block itself (group `profile:<name>`, replacing the previously applied profile; backup, lock, atomic replace; see `hosts.md`) and records it in `<ENVMGR_HOME>/hosts-applied.json`.
- Order and failure rule (decided): the shell code is rendered first, then the hosts file is written, then stdout is written. If the hosts part fails (typically permission denied: not elevated), **nothing is printed on stdout and the exit code is 1**, so the shell is never half applied. `--best-effort` prints the environment code anyway, with a warning on stderr, exit 0. A render error (e.g. a newline with `--shell cmd`) aborts before the hosts file is touched.
- `--dry-run` (needs the hosts scope): prints the hosts diff on stderr, writes nothing, prints no shell code. `--file` / `ENVMGR_HOSTS_FILE` pick another hosts file.
- `deactivate --hosts` removes whatever profile group is applied on the machine, not necessarily the shell's active profile (the hosts state is machine-wide).
- `run` stays environment-only on purpose: it changes one child process's environment, while hosts are machine-wide and need elevation; mixing a per-process command with a machine-wide side effect would surprise.

## Commands

- `envmgr use <profile> [--shell S] [--hosts | --only env|hosts|all] [--best-effort] [--dry-run] [--file F]` / `envmgr deactivate [same flags]`: print activation / restore code (above) and apply/remove the hosts part per scope.
- `envmgr list`: profile names, the active one (from `ENVMGR_PROFILE`) prefixed with `*`.
- `envmgr current [--status]`: prints `ENVMGR_PROFILE`, or nothing; always exit 0. On stderr (terminal, or always with `--status`) it adds `(pinned)` or `(following tray)`. A following (unpinned) shell whose `ENVMGR_PROFILE` is not the machine-wide selection gets instead `(following tray; selected "prod" is not applied here: run envmgr follow)`, on a terminal also when no profile is active: its hook could not apply the selection, or no prompt has run yet. It only compares `selected.json` with the shell (no gopass, nothing stored); an unreadable selection, a hosts-only selection and a selected profile that no longer exists add nothing.
- `envmgr select <profile>` / `select --none`, `envmgr selected`: set / print the machine-wide selection; `envmgr sync [--shell S]` (used by the hook) and `envmgr follow [--shell S]` print code that applies it; `envmgr hook <shell> [--install|--uninstall] [--dry-run]` prints or installs the prompt hook. See `.claude/docs/tray.md`.
- `envmgr set <profile> <VAR> <value>`: creates the profile if missing; values starting with `-` are accepted. Does not change the current shell by itself (the prompt hook does at its next check; without it, re-run `use`).
- `envmgr secrets ref <profile> <VAR> <path> [--field f]`: points a variable at a gopass secret, read at activation (`secrets.md`). cmd cannot activate a profile that has references.
- `envmgr unset <profile> <VAR>`: removes a variable or reference (exact name only); a variable not in the profile is a stderr notice, exit 0.
- `envmgr profile show <name> [--reveal] [--section vars|hosts]`: `NAME=value` lines, values shown as `********` unless `--reveal` (a value holding non-printable characters, such as a newline or terminal escape, is shown quoted and escaped so it cannot hide itself while reviewed), then hosts entries as `IP NAME... [# comment]` (never masked). With hosts entries the full view adds `# variables` / `# hosts` headers; a variables-only profile prints exactly as before. `--section` prints one part without header.
- `envmgr profile hosts add|remove ...`: edit the hosts entries (above).
- `envmgr hosts apply <profile>` / `unapply` / `applied`: the hosts part only (`hosts.md`).
- `envmgr profile delete <name>`: removes the file; shells where it is active keep their state and can still `deactivate`.
- `envmgr run <profile> [--] <cmd> [args...]`: runs the command with the profile's variables appended to the current environment (stdio passed through, envmgr exits with the child's exit code). It does not undo an active profile's variables nor update `ENVMGR_*` for the child.
- `envmgr shell <profile> [--shell S]`: starts an interactive shell with the profile and waits for it (next section).

## envmgr shell

First released in `v1.0.0-beta.14`. `envmgr shell dev` starts the user's shell inside the current terminal, with their normal startup files plus the profile; `exit` returns to the shell it came from, which is unchanged, and envmgr exits with the shell's exit code. Code: `commands/envmgr/shellcmd` (command, start, signals) and `internal/subshell` (choice of the shell, child environment, startup code). Decisions: `.claude/plans/envmgr-shell.md`.

- **Resolution** is `run`'s: config-server variables, then gopass references; on any failure no shell starts. `cmd` accepts secret references here, because no value is written to disk.
- **Environment**: the current one with `shell.UseOps` applied (an active profile is undone first), so the state variables above are set and the session is pinned. The prompt hook leaves it alone and `envmgr deactivate` works inside. Nothing else is written: no selection, startup file, registry, profile or hosts file. A profile with hosts entries gets a stderr note naming `envmgr hosts apply`.
- **Which shell**: `--shell`, else on Linux/macOS `$SHELL` when it is bash, zsh or fish (unset: bash; another shell: an error naming `--shell` and, when envmgr cannot start it at all, `envmgr run <profile> -- <shell>`; a `--shell` value envmgr does not support says the same), on Windows the parent process when it is a known shell, else pwsh, else Windows PowerShell. bash, zsh and fish by name are looked up in `PATH`, never in the Windows folder or a `WindowsApps` one, where `bash` is the WSL launcher and would lose the environment. The lookup uses the environment without the active profile. The line printed before the shell starts names the program (`starting bash`).
- **The profile wins over the startup files, and `deactivate` leaves nothing of it.** Each variable is in the child's environment twice, as `NAME` and as `ENVMGR_SHELL_SET_<NAME>`, and the value it had before the profile once more as `ENVMGR_SHELL_PREV_<NAME>` (absent when it had none). After the startup files, init code that holds only names sets `NAME` from its copy and `ENVMGR_PREV_<NAME>` from the earlier value, and removes the copies. So `deactivate` gives back the value from before `envmgr shell` (or unsets), whatever a startup file did with the name. Trade-off: what a startup file added on top of the profile's value (`PATH="$HOME/bin:$PATH"`), or set itself on a profile variable, is gone after `deactivate`; an addition the parent shell already had stays. Keeping it would keep the profile's parts too. The state variables are set again the same way, without a backup, so a startup file that activates another profile does not leave its name on these values. Inherited `ENVMGR_SHELL_*` variables are dropped (a shell inside a shell). cmd has no init code: its backups come from the environment.

| Shell | How the init code runs |
| --- | --- |
| bash | `--rcfile <tmp>/bashrc -i`: sources `~/.bashrc`, then the init code |
| zsh | `ZDOTDIR=<tmp>`: the temporary `.zshenv` and `.zshrc` source the user's own from the user's `ZDOTDIR` (which their `.zshenv` may change), then the init code; `ZDOTDIR`, and `HISTFILE` when `/etc/zshrc` derived it from the temporary folder, end up as the user has them |
| fish | `-i -C <init>` |
| PowerShell | `-NoLogo -NoExit -Command <init>`, after the profile files |
| cmd | `/K`, environment only |

The temporary folder is private (0700), removed by the init code and again by envmgr when the shell ends.

Limits: a startup file that replaces the shell (`exec fish`) or a system `/etc/zshenv` that sets `ZDOTDIR` skips the init code; the values from the environment are still there, but a startup file can override them and the `ENVMGR_SHELL_SET_*` copies stay. The shell is not a login shell (`~/.bash_profile` is not read). On Windows `--shell bash` needs Git Bash's folder (`Git\usr\bin`) in `PATH`; Git's default setup adds only `Git\cmd`, so start envmgr from Git Bash or add it. If the `bash` found first is Git's `bin\bash.exe` wrapper (GitHub's Windows runners), it puts Git's own folders in front of a profile's `PATH`. PowerShell in Constrained Language Mode refuses the init code (same effect as a skipped one).

**Git Bash and MSYS2.** Their runtime rewrites Unix paths in the variables a native program such as envmgr receives (`/usr/bin:/c/x` arrives as `C:\...;C:\x`), so writing a received value back would break `PATH`. On Windows with `MSYSTEM` set, the bash and zsh code therefore copies the variable inside the shell (`export ENVMGR_PREV_PATH="$PATH"`, and back on `deactivate`), with the received value only as a fallback; `envmgr shell` turns the earlier `PATH`, `HOME` and temp folders back with `cygpath`. Still rewritten: other path-like variables that were already set when `envmgr shell` started (they reach its child shell in Windows form), and profile values typed as Unix paths in Git Bash, which `envmgr set` receives rewritten (use `MSYS_NO_PATHCONV=1`). Cygwin (no `MSYSTEM`) is not covered.

What has run: bash and zsh on Linux (round-trip tests, and in a real pseudo-terminal: Ctrl+C, the hook, `deactivate`, a nested `envmgr shell`, exit codes), Git Bash, Windows PowerShell 5.1 and cmd on Windows with commands on stdin. In the Windows PowerShell test the profile file is simulated, because its place does not depend on the home folder. fish and pwsh 7.7.1 have run on Linux in the shell lab (`lab/shells/`, with bash and zsh); their Go round-trip tests still skip where they are not installed. Not run: fish and pwsh on Windows or macOS, zsh on Windows, macOS, a real Windows console, and a profile with real secrets.

## Tests

`go test ./internal/shell` has table tests per shell (exact output, injection payloads, A to B switching, deactivate) and real round trips that evaluate the output the way a user would: bash (`eval "$(...)"`), PowerShell (`Get-Content | Invoke-Expression`, line by line), cmd (`call` of a .cmd file, Windows only) and fish (`| source`). Each round trip skips when the shell is not available; the fish round trip also runs in CI against a real fish (job `fish-roundtrip`, which fails if the test skips). `state_case_test.go` simulates the case-insensitive Windows environment on every OS, and `roundtrip_case_test.go` runs the `API_KEY`/`Api_Key` switch in real PowerShell and bash (Git Bash on Windows). Command tests use a temp `ENVMGR_HOME` via `t.Setenv`.

`envmgr shell`: `internal/subshell` (choice of the shell on simulated machines, child environment with and without case folding, no value in a file or an argument) and `commands/envmgr/shellcmd` (a faked start, and round trips that start the real bash, zsh, fish, pwsh, Windows PowerShell and cmd with hostile startup files in a temporary home; each skips when its shell is missing).

Hosts in profiles: `internal/profile/profile_test.go` (old file loads and re-saves byte for byte, round trip with hosts, hosts-only and empty profiles, validation table: newline/`#`/space injection in names, bad/zone/leading-zero IPs, comment injection, too many names/entries, duplicates; store helpers), `internal/hostsapply` (apply, A replaced by B, unapply, unmanaged lines byte for byte with LF and CRLF, dry run, state file, permission error, scope parsing, sync hint), `commands/envmgr/use` and `deactivate` (`*_hosts_test.go`: the flag matrix, failing hosts write leaves stdout empty and exits 1, `--best-effort`, `--dry-run`, `--file`), `commands/envmgr/profile` (`profile hosts`, `show --section`). Every one of these packages points `ENVMGR_HOSTS_FILE` at a missing temp file in `TestMain`.

## Config-server source

A profile may carry a `source` (config server app/env); `use`/`run`/sync/TUI then merge the remote variables under the profile's local ones. See `config-server.md`.

A source that a parent attached from the admin panel (phase G) also holds `"sourceFromParent": true` (omitted when false; invalid without a `source`) and marks the profile `"remoteWritten": true`. Such a source fetches only after `envmgr config accept <name>` and with the key saved for exactly its server, app and env; `envmgr config detach <name>` removes any source and keeps the local variables. A local write of the source (`profile add --from-config`, the wizard) clears `sourceFromParent`; over a parent-set source it is refused while the profile is still marked (accept it first). An envmgr older than phase G ignores the field and drops it when it saves the profile. Details: `config-server.md`, "Sources set by a parent".
