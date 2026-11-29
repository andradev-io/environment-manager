# Secret references (gopass)

A profile variable can point at a gopass secret instead of holding a value. envmgr reads it at activation and never stores, caches or logs it. envmgr only **reads**: creating, editing and syncing secrets stay in gopass. Say "works with gopass"; it is not bundled. Measured gopass behaviour behind the design: `spike-gopass.md`. Step by step: `.claude/instructions/gopass-references.md`.

Code: `internal/profile` (`secret.go`, `profile_secrets.go`, `lock.go`), `internal/secrets` (provider), `internal/resolve`, `internal/shell` (`environ.go`, `secrets.go`), `commands/envmgr/secrets/ref`, `internal/remote` (parent refusals).

## Commands

- `envmgr secrets ref <profile> <VAR> <path> [--field name] [--accept-parent-values]` saves a reference and creates the profile if missing. Without `--field` the password (first line) is read; `--field password` means a field called `password`; an explicit empty `--field ""` is refused. It never decrypts. If the path is not in `gopass ls --flat`, or cannot be checked, it warns and saves anyway (a path with `\` also gets the hint that gopass paths use `/`). Every stderr line quotes the path the same way (Go `%q`).
- On a profile **written from another machine** (below) it refuses unless `--accept-parent-values`.
- It is not `set --gopass`: `set` stops reading flags after the profile name so that values like `--x` work.
- A variable is a literal or a reference, never both (names differing only by case count as one). `set` over a reference and `secrets ref` over a literal or reference replace it, also when the names differ only by case, and stderr names the exact variable removed (`profile.SameVariable`). Two literals differing only by case are still allowed (distinct on Unix; refused at activation on Windows, `profiles.md`). `unset` removes either, exact name only.
- `profile show` prints `NAME -> gopass path [field x]`, also with `--reveal`, and never runs gopass.
- `use`, `run`, `follow`, `sync` and TUI activation read the references. `use --only hosts` does not. `run` puts the values only in the child's environment.

## File format and older versions

`"secrets": {"API_KEY": {"provider": "gopass", "path": "work/api/dev", "field": ""}}`. A profile written from another machine also holds `"remoteWritten": true` (omitted when false, so other files are byte-identical to before).

Versions without references ignore unknown JSON fields, so they would activate such a profile **without** the secret, leaving whatever the shell had. To stop that, a file with references also holds `"vars": {"!requires-secrets": ""}`, which old versions reject as an invalid variable name. New code adds it on save and strips it on load. A marker without references, or with a value, is refused (damaged file). This protects reads only: an **old running agent** can still overwrite (`put`) or delete such a file, losing references (never revealing a secret). Restart a running agent after updating.

## Store lock

All writes, and remote mutations, take `<ENVMGR_HOME>/profiles.lock`. Use `Store.WithLock` and the `profile.Locked` methods for any read-modify-write; calling a `Store` write method inside it waits for its own lock. `Profile.Resolved` returns a copy holding values that `Save` refuses.

A lock older than 30 s (mtime) is taken for a dead holder's and broken. A live holder refreshes the mtime every 10 s (heartbeat), and every write (`Locked.Save` before each rename attempt, `Locked.Delete`) first checks that the lock file still holds its token, failing with `ErrLocked` otherwise: a holder paused past 30 s (sleep, VM pause, debugger) whose lock was broken never writes over the next holder's changes. Remaining window: a pause of more than 30 s exactly between that check and the rename/remove (microseconds); a Windows retry pause (below) re-checks first. Readers take no lock. On Windows a reader holds the file open without `FILE_SHARE_DELETE`, so `Save` retries a rename failing with access denied / sharing violation for up to about 0.5 s.

## Resolving

Order: config-server variables, then local literals and references (both override; a remote name matching a reference in any case is dropped). References are read only after the remote fetch succeeded. The offline cache holds remote variables only. All or nothing: on failure nothing is printed on stdout.

**Clean environment** (`shell.CleanEnviron`): gopass starts from the environment with the active envmgr profile undone, and is looked up in that environment's `PATH` (never a relative entry). A profile, possibly written by a parent, must not choose which gopass or store is used (`PATH`, `GNUPGHOME`, `GOPASS_HOMEDIR`).

**Provider** (`secrets.Gopass`, gopass >= 1.17.0): version check, one `ls --flat` (each path must be an exact line: tells "missing" from "cannot decrypt" and blocks folder listings), then `show --nosync --nofuzzysearch --alsoclip=false [-o] -- path [field]` per distinct reference, sequentially. Removes `GOPASS_DEBUG*` and profiling variables (they can log secrets) and turns off autosync, autoclip, fuzzy search, notices and reminders. Values with NUL, or a newline in a password read, are refused.

**Errors.** A failed `show` becomes a fixed envmgr message chosen from what gopass printed (locked or needs a passphrase, no such field, no password line, entry gone, unknown; `internal/secrets/classify.go`). Its stderr is **never quoted**: it can hold part of the entry. `--version` and `ls` failures keep a short sanitised line. All references missing from `ls --flat` are reported in one error. The provider names no envmgr command: `use`, `run` and `follow` add "run `<their command>` in a terminal" only when a prompt could help (`secrets.PromptMayHelp`), the hook names only `envmgr follow`, and the TUI offers `envmgr use` only in that case. The GnuPG message patterns were not checked against a real gpg.

| Caller | Mode |
| --- | --- |
| `use`, `run`, `follow` with a terminal on stdin (Git Bash/mintty pty included) | interactive, 120 s per read |
| the same without a terminal | never prompt |
| `sync` (prompt hook), TUI activation | always never prompt |

Never prompt: `--pinentry-mode=error` for GPG, a random wrong `GOPASS_AGE_PASSWORD` for age (unless the user set one), 10 s per command and 15 s per batch. About 0.6 s per age reference without an age agent. A timeout kills the process tree (Windows job object without kill-on-close, so a gpg-agent or age agent started by a good read survives; Unix process group). On Unix, Ctrl-C, SIGTERM and SIGHUP during a read cancel it and kill gopass's session (envmgr then exits 1); the previous signal handling is restored afterwards. The tray never resolves profiles.

**cmd** cannot activate a profile with references (`use`, `follow`, `sync`, TUI): cmd activation goes through a temp `.cmd` file that would hold the values. Use `run` or PowerShell.

**Hook failure:** nothing on stdout, so the shell keeps what it had, possibly another profile. stderr says it was NOT applied, which profile is still active, and the `envmgr follow` command to run. The hook does not retry until the selection changes.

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
- TUI activation waits for gopass with no progress shown and no way to cancel: the screen can stay frozen for up to the 15 s batch limit.
- Linux and macOS: an interactive read that times out kills gopass only, not what it started (killing the terminal's group would kill envmgr too).
- Windows: a process gopass starts before envmgr assigns it to the job would escape a timeout kill.
- Not verified: real pinentry windows, a real Windows console with the hook, macOS Keychain.
- On Debian and Ubuntu the distro package `gopass` is an unrelated tool.

## Tests

`internal/secrets` runs against a fake gopass (`testdata/fakegopass`): exact argv and environment, errors, no value in any error, process-tree kills. Other packages drive it through `internal/resolve/resolvetest`. Always give tests a controlled `PATH`: a developer's real gopass must not be reachable. A test against a **real** gopass (age backend, sandboxed) runs only with `ENVMGR_TEST_GOPASS=1`; CI runs it on Linux, Windows and macOS.
- The gated real-gopass test lives in `internal/secrets/realgopass` (`ENVMGR_TEST_GOPASS=1`; `ENVMGR_TEST_GOPASS_KEEP=1` keeps the sandbox); CI installs a pinned gopass with `scripts/ci/install-gopass.sh` on three OSes.
- Remote-written profiles: `internal/profile/remote_written_test.go`, `internal/remote/remote_written_test.go`, `commands/envmgr/secrets/ref/ref_remote_test.go`, `commands/envmgr/parent/pull_remote_written_test.go`.
