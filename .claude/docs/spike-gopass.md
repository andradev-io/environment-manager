# Spike: reading profile secrets through the `gopass` CLI

Answers plan section 5 [verify] (`.claude/plans/roadmap-setup-packages-secrets.md`). Scripts:
`.claude/tools/spikes/gopass/` (`bash nix-run.sh [all|t-output.sh|t-sync.sh|t-gpg-locked.sh|t-age.sh]`;
self-sandboxing, generated keys, fake secrets). **Tested** = run on Linux (WSL Arch, nixpkgs): gopass
1.17.4, GnuPG 2.4.9, pinentry-curses 1.3.2, age 1.3.2. **Source** = read in gopass 1.17.4 source/docs
(v1.17.5 and `main` checked for `show`), not run. Latest release: 1.17.5. Windows: partly run later,
see "Windows" below (`win_*.py`, gopass 1.17.3, age and Gpg4win). macOS: nothing run.

## Verdict

Feasible with conditions. Run `gopass show` with stdout captured; never-prompt works for GPG
(`--pinentry-mode=error`) and age (wrong sentinel `GOPASS_AGE_PASSWORD`), tested on Linux. But: exit
codes cannot tell "not found" from "cannot decrypt"; a folder name returns rc 0 with a listing; some
env/config must be neutralised; and **a hard timeout stays mandatory**, because a gpg-agent busy with
another unanswered pinentry blocks even never-prompt calls (also on Windows). Not guaranteed: a real
terminal or pinentry window on Windows, anything on macOS, and using a passphrase cached only by a pinentry (macOS
Keychain) or the OS keyring (age).

## Output and exit codes (tested; stdout a pipe, stdin /dev/null)

| Command | rc | stdout |
|---|---|---|
| `show -o p` | 0 | first line, **no trailing newline**, spaces kept |
| `show p key` (with `-o` too: key wins) | 0 | value, no newline; YAML `\|` block keeps its newline; nested map prints Go `map[a:1]` |
| missing entry, missing key, empty first line, empty entry, empty name | **11** | empty |
| `show -o folder` (folder only), with or without `--nofuzzysearch` | **0** | tree listing `work/api/\n└── dev\n\n` |
| `show -o p` where `p` is a secret and a folder | 0 | the secret |
| no store (`GOPASS_HOMEDIR` / `PASSWORD_STORE_DIR` elsewhere) | 6 | empty |
| unknown flag, or a name starting with `-` without `--` | 1 | **help text on stdout** |
| `show -o -- -dash`, `work/with space`, unicode names, mounted substore `sub/x` | 0 | as `show -o p` |
| `ls --flat` | 0 | one secret per line, mounts prefixed; folders are not lines |

`docs/exit-codes.md` promises 10 for not found, but `Show` wraps every error as 11 (source; same in
v1.17.5 and `main`). stderr holds gopass/gpg messages; no fake secret reached stderr with a clean env.

## Terminal-only behaviour (tested)

When gopass's stdout is not a terminal it skips fuzzy search, domain aliases, autosync, reminders,
the setup wizard, colors and the trailing newline. On a terminal, `show -o dev` printed **another
entry** (`Found exact match in "work/api/dev"`, rc 0), and an overdue autosync (default
`core.autosync=true`, every 3 days) to an unreachable remote **blocked 40 s+**. With stdout captured
(stdin still a terminal) neither happened; `--nosync`/`--nofuzzysearch` also prevent them.

## Config and env that change the result (tested unless "source")

- `show.autoclip=true`: copies to the clipboard **and adds `✔ Copied ...` to stdout**. `--alsoclip=false` stops both.
- `GOPASS_DEBUG` + `GOPASS_DEBUG_LOG_SECRETS`: the secret on stderr or in the `GOPASS_DEBUG_LOG` file.
- `show.safecontent`, `show.password`: no effect on `-o` or `key` reads. Hooks are disabled in code (source).
- `core.follow-references=true`: `gopass://other` returns the other entry's password.
- `GOPASS_HOMEDIR`, `GOPASS_CONFIG`, `PASSWORD_STORE_DIR`: pick another config/store.
- `GOPASS_CONFIG_COUNT`, `GOPASS_CONFIG_KEY_n`/`_VALUE_n`: env layer over the config file (tested with `show.autoclip`, `core.autosync`).
- `GOPASS_GPG_OPTS`, else `PASSWORD_STORE_GPG_OPTS`: extra gpg args, split on spaces; the first non-empty wins.
- A key named `-c`, `--clip` or `-C` is taken as a clip flag even after the name (source).
- `gopass cat` writes stdin into the entry when stdin is not a terminal (source): never use it.

## Passphrase prompts (tested, Linux)

GPG (gpg-agent runs the pinentry; gopass sets `GPG_TTY` from its stdin when unset):
- Terminal stdin/stderr, stdout captured: pinentry-curses prompted, passphrase typed, rc 0. Same
  terminal with gopass stdin `/dev/null`: **blocked**.
- No terminal: pinentry-curses **blocked**; a GUI-like pinentry (a fake that waits, `DISPLAY` set) was
  started and **blocked** until gopass's gpg deadline, rc 11 after 60 s (`gpg.timeout` in 1.17.5,
  source). `GOPASS_GPG_OPTS=--batch` still blocked.
- `--pinentry-mode=error`: rc 11 in <0.1 s, pinentry never started: on a terminal, with
  `pinentry-mode loopback` in gpg.conf, after a user `--pinentry-mode=loopback` (last wins), via
  `PASSWORD_STORE_GPG_OPTS`. Passphrase cached in the agent: rc 0. After `gpgconf --reload`: rc 11.
- **Busy agent**: while another call waits on a pinentry, a second call blocked (15 s, killed) **even
  with `--pinentry-mode=error`**.

age (gopass runs the pinentry itself; source: `~/.gnupg/gpg-agent.conf` only, `GNUPGHOME` ignored,
else `pinentry` on PATH, else a terminal prompt; no deadline):
- No terminal: pinentry-curses or no pinentry fail fast (rc 11); a GUI-like pinentry is started and
  **blocks**; `GOPASS_AGE_PASSWORD=` (empty) is ignored despite the docs and blocks too;
  `GOPASS_AGE_STDIN_PASSPHRASE=1` with stdin `/dev/null` fails fast.
- `GOPASS_AGE_PASSWORD=<wrong random sentinel>`: rc 11 in ~1 s, pinentry never started.
- `age.agent-enabled` (default false): the first read **auto-starts a long-lived `gopass age agent`**;
  while unlocked, sentinel and plain reads succeed; after `gopass age agent lock` the sentinel fails
  fast and a plain read starts the pinentry and blocks.
- Terminal: pinentry-curses needs `GPG_TTY` (gopass sets it only for GPG): unset rc 11
  (`curses.isatty`), `GPG_TTY=$(tty)` prompted and rc 0. No pinentry at all: waited for terminal input.
- Source, untested: with `GOPASS_AGE_PASSWORD` set, the `age.usekeychain` cache is bypassed.

## Recommended invocation

Both modes, one argv (no shell), `gopass` from PATH, version checked:
`gopass show --nosync --nofuzzysearch --alsoclip=false -o -- <path>` (password) or
`gopass show --nosync --nofuzzysearch --alsoclip=false -- <path> <key>` (field).
- stdout: a pipe read to EOF; accept rc 0 only; value verbatim. For `-o`, reject output with `\n`.
- Env: the user's, minus `GOPASS_DEBUG`, `GOPASS_DEBUG_LOG`, `GOPASS_DEBUG_LOG_SECRETS`,
  `GOPASS_DEBUG_FILES`, `GOPASS_DEBUG_FUNCS`, `GOPASS_DEBUG_VERBOSE`, `GOPASS_CPU_PROFILE`,
  `GOPASS_MEM_PROFILE`; plus `GOPASS_NO_NOTIFY=1`, `GOPASS_NO_REMINDER=1`, `GOPASS_CONFIG_COUNT=3` with
  `core.autosync`, `show.autoclip`, `show.fuzzysearch` = `false` (this replaces a user env layer).
  Resolve with the environment from before the profile is applied (a profile may set `GNUPGHOME`...).
- Pre-checks: `gopass --version` >= 1.17.0 (`--nofuzzysearch` and exit codes came in 1.17.0 per
  CHANGELOG; older: rc 1 + help on stdout). `gopass ls --flat` (no decryption): rc 6 = no store; the
  path must be an exact line, else "not found". This also stops folder listings and is the only way
  to tell missing from undecryptable.
- Validate references when saved: path non-empty, no NUL/newline; key non-empty, no leading `-`.
  Resolve every reference before printing anything (stdout contract).

**(a) interactive `use`/`run`**: stdin and stderr inherited (the terminal); if `GPG_TTY` is unset and
stdin is a terminal, set it to that terminal's name (age needs it). Long timeout; Ctrl-C ends it.

**(b) hook (`envmgr sync`) and tray**: stdin `/dev/null`; stderr captured and summarised; own process
group (Unix `setsid`; Windows `CREATE_NO_WINDOW`, untested); hard timeout of a few seconds that kills
the group; `GOPASS_GPG_OPTS="<user's GOPASS_GPG_OPTS, else PASSWORD_STORE_GPG_OPTS> --pinentry-mode=error"`;
`GOPASS_AGE_PASSWORD=<fresh random sentinel>` unless the user set a non-empty one; unset
`GOPASS_AGE_STDIN_PASSPHRASE`. Then reads succeed only with an unprotected or agent-cached GPG key or
an unlocked age agent, else fail in about 1 s (or hit the timeout if the agent is busy).

## Windows (tested, Windows 11, gopass 1.17.3 from winget)

Run from PowerShell: `python -B win_age.py`, `python -B win_gpg.py` (needs Gpg4win and Go),
`python -B win_kill_and_gpg.py`. Stdin NUL, no console window
(`CREATE_NO_WINDOW`), stdout/stderr pipes. Isolation: `GOPASS_HOMEDIR` moves config, store, cache and
the age agent socket (source, `pkg/appdir`); `USERPROFILE`, `APPDATA`, `LOCALAPPDATA`, `GNUPGHOME` are
redirected too. GnuPG builds its socket folder from `USERPROFILE` (it ignored `LOCALAPPDATA`), and
`gpg-agent` fails when that path is too long ("socket name ... is too long"), so the sandbox is short. The real gopass and `.gnupg` folders were unchanged afterwards (paths, sizes, times).

- **Same as Linux** (age backend): no trailing newline, spaces and UTF-8 kept, rc 11 for missing,
  no-password and unknown field, rc 6 no store, folder = rc 0 with a tree, `-- -dash` works, no fuzzy
  match with captured stdout, `core.follow-references` follows, `GOPASS_DEBUG` +
  `GOPASS_DEBUG_LOG_SECRETS` leaks the secret.
- CRLF in an entry: password and field come back without `\r`.
- `work\api\dev` and `WORK/API/DEV` both read `work/api/dev` (rc 0); `ls --flat` prints only the stored
  spelling, so the exact-line pre-check rejects both. Keep it exact: same reference, same result on
  every OS. A trailing dot or space is rc 11.
- **age never-prompt works**: wrong sentinel `GOPASS_AGE_PASSWORD` fails in ~1 s, pinentry not started;
  `GOPASS_AGE_STDIN_PASSPHRASE=1` fails fast. Empty value, or nothing set, **blocks** on a configured
  pinentry. With no pinentry and no console: fails fast ("The handle is invalid").
- age agent (`age.agent-enabled`, default false): once started, reads succeed even with the sentinel;
  after `lock`, the sentinel fails fast and a plain read blocks.
- Speed: each age read took ~0.6 s with a passphrase-protected identity (~0.0 s from the agent), so
  N references cost about N times that.
- **Killing only gopass leaves its pinentry running** (output pipes did close). envmgr must kill the
  process tree on timeout (job object), not just `gopass.exe`, which is all Go's exec does by default.
- **GPG without Gpg4win**: `no gpg binary found`, even with Git for Windows installed, because
  `Git\usr\bin` is not on PATH. With it added, Git's MSYS gpg worked for init, insert and show with an
  **unprotected** key (`GNUPGHOME` in `/c/...` form). Not a recommended setup; protected keys untried.
- Not tested: a real terminal (prompts, fuzzy search, autosync), a real GUI pinentry (a fake modelled
  it), clipboard options (the clipboard cannot be sandboxed), gitfs storage, smartcards.

### GPG with Gpg4win (tested: Gpg4win 5.1.2 from winget, GnuPG 2.5.24)

- gopass finds gpg **through PATH**: with Gpg4win installed but not on PATH, `no gpg binary found`
  (the install wrote `HKLM\SOFTWARE\GnuPG`; gopass 1.17.3 reads the 32-bit registry view, which was
  absent). Terminals and a tray started before the install need a restart.
- **never-prompt works**: `--pinentry-mode=error` (also through `PASSWORD_STORE_GPG_OPTS`, and with
  `pinentry-mode loopback` in gpg.conf) is rc 11 and pinentry gets no request; usually ~0.2 s, ~4 s
  once after an agent was force-ended. Cached passphrase: rc 0; after `gpgconf --reload`: rc 11.
  Unprotected key: rc 0. Secret key absent: rc 11.
- Nothing set, or `GOPASS_GPG_OPTS=--batch`: **blocks** on pinentry; gopass gives up after 60 s.
- A never-prompt call that has to start gpg-agent returned at once (agent did not hold the pipes).
- **Busy agent** blocks never-prompt calls, as on Linux.
- Killing a call while pinentry waits: killing **only `gopass.exe`** leaves pinentry running and the
  next never-prompt call **blocks**. Killing the **process tree** removed the pinentry and the next
  call returned, both when the agent was already running (it survived) and when the killed call had
  started it (the agent was killed too, losing its cache).

## Windows and macOS (from docs/source, not tested)

- Windows: gopass never sets `GPG_TTY`. The Gpg4win pinentry is a GUI dialog, so a tray/hook read
  without the flag would pop a dialog and wait up to the deadline. For age,
  go-pinentry looks in `~/.gnupg/gpg-agent.conf`, not `%APPDATA%\gnupg`. The age agent has a Windows client.
- macOS: Homebrew's gopass depends on gnupg; docs advise `pinentry-mac`, which can keep the passphrase
  in the Keychain. With `--pinentry-mode=error` the pinentry is never asked, so a Keychain-only
  passphrase is not used: the hook/tray fails where an interactive read succeeds silently.

## Install (from docs/source, not tested; checked 2026-11-28)

| OS | Command | Source / note |
|---|---|---|
| Windows | `winget install gopass.gopass`; `scoop install gopass`; `choco install gopass` | winget-pkgs (newest 1.17.3), Scoop Main (1.17.5), Chocolatey per gopass docs |
| Windows deps | `winget install GnuPG.Gpg4win`, `winget install Git.Git` | gopass `docs/setup.md` |
| macOS | `brew install gopass` (+ `pinentry-mac`) | homebrew-core (1.17.5, depends on gnupg) |
| Debian/Ubuntu | APT repo `packages.gopass.pw`: `gopass gopass-archive-keyring`, or the release `.deb` | **name collision**: the distro `gopass` is an unrelated tool (gopass `docs/setup.md`) |
| Fedora; RHEL | `dnf install gopass`; COPR `daftaupe/gopass` (unofficial) | gopass docs |
| Arch; FreeBSD; OpenBSD | `pacman -S gopass`; `pkg install gopass`; `pkg_add gopass` | gopass docs |
| Nix; Go | `nixpkgs#gopass` (tested 1.17.4); `go install github.com/gopasspw/gopass@latest` | |

## Not verified

Windows items listed above; macOS; gopass other than 1.17.4 (1.17.3 on Windows); age SSH/plugin/hardware identities; `age.usekeychain`;
smartcards; remotes needing credentials or host-key answers; storage other than fs/gitfs; a real GUI
pinentry (a fake modelled it); Chocolatey/Fedora/Arch versions.

## Plan section 5 [verify] answers

1. Read: `show -o -- <path>` / `show -- <path> <key>`; no trailing newline; rc 0 ok; 11 for missing
   secret, missing key, empty password and locked key alike; 6 no store; folder = rc 0 (pre-check).
2. No terminal: can fail instead of prompting, GPG via `--pinentry-mode=error`, age via a wrong
   sentinel `GOPASS_AGE_PASSWORD` (tested); cannot be made non-blocking against a busy gpg-agent.
3. Network: only autosync, only with a terminal stdout; captured stdout plus `--nosync`: none seen.
4. Windows: age and Gpg4win tested without a console or real pinentry window; macOS: not run. Minimum 1.17.0 by CHANGELOG; 1.17.3
   (Windows) and 1.17.4 (Linux) tested.

Sandbox note for envmgr's own tests: `GNUPGHOME=$HOME/.gnupg` is GnuPG's *default* homedir, so gpg
uses the real per-user agent socket (`/run/user/<uid>/gnupg`, systemd-activated with the real
`~/.gnupg`). Use another path and check `gpgconf --list-dirs agent-socket` (the scripts do).
