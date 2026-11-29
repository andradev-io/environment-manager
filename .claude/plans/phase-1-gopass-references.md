# Plan: phase 1, gopass secret references in profiles

Status: **done and merged** (2026-11-28, [pull request 4](https://github.com/andradev-io/environment-manager/pull/4), merge `8110c22`); not released yet. The "done when" below is met: the real-gopass CI job passed on Linux (1.17.4), Windows (1.17.3) and macOS (1.17.4), 22 passes each and no skips, and parent refusals are covered by the normal tests. This plan is kept as the record of what was approved: where it differs from the code, `.claude/docs/secrets.md` is right (for example, gopass error output from `show` is never quoted, the provider interface and the hook message changed). Still unchecked: a real pinentry window, the prompt hook in a real Windows console, GnuPG error messages against a real gpg, PowerShell logging, macOS Keychain. Parent plan: `roadmap-setup-packages-secrets.md` section 5. Behaviour facts come from `.claude/docs/spike-gopass.md`.

Marks: **[decided]** confirmed by the owner · **[proposed]** recommended here, change if wrong · **[verify]** not checked yet.

**Done when:** a profile resolves a gopass secret on Linux, macOS and Windows (shown by tests against a real `gopass` in CI), and a parent is refused any access to a profile that has references.

## 1. What the user sees [proposed]

```
envmgr secrets ref dev API_KEY work/api/dev                  # password (first line)
envmgr secrets ref dev DB_USER work/db/dev --field username  # one field
envmgr use dev | Invoke-Expression                           # reads gopass, then prints code
envmgr run dev -- gcloud auth list                           # value only reaches that command
envmgr profile show dev                                      # lists references, reads nothing
envmgr unset dev API_KEY                                     # removes a variable or a reference
```

- **Command change from the roadmap.** `envmgr set dev API_KEY --gopass work/api/dev` cannot work: `set` stops reading flags after the profile name (`SetInterspersed(false)`), so that values like `--x` work. `set dev X --gopass` already stores the text `--gopass`. Hence a new `secrets ref` command, which also leaves room for `secrets status|install|setup|check` (roadmap section 6). "ref", not "set", because envmgr never writes secrets.
- Like `set`, `secrets ref` creates the profile if it is missing.
- Without `--field` the password line is read (`show -o`). `--field password` means a field named `password`, not the password line.
- A variable is a literal **or** a reference, never both. `set` over a reference and `secrets ref` over a literal replace it and say so on stderr.
- `secrets ref` validates syntax (path: non-empty, no control characters; field: same, no leading `-`). If gopass is available and the path is not in `gopass ls --flat`, it **warns and saves** (the store may be synced later). It never decrypts.
- `profile show` prints `API_KEY -> gopass work/api/dev` (plus `field username`). The arrow keeps it from being read as a value. `--reveal` reveals literal values only; to see a secret, use `gopass show`. `show` never calls gopass.

## 2. Profile format

```json
{"name": "dev", "vars": {"API_URL": "https://dev.invalid"},
 "secrets": {"API_KEY": {"provider": "gopass", "path": "work/api/dev", "field": ""}}}
```

`Validate` checks variable names, the reserved `ENVMGR_` prefix, known provider, path and field rules, and that no name is in both maps.

**Older binaries [proposed].** The current code ignores unknown JSON fields. An old `envmgr` (or a still-running old `agent`) would activate such a profile **without** the secret, leaving whatever `API_KEY` the shell already had, possibly another environment's key. Saving would also delete the references. So make old versions fail: when a profile has references, the file also gets `"vars": {"!requires-secrets": ""}`. New code removes the marker on load and adds it on save; old code rejects it as `invalid variable name` on every read. Cost: an odd error message in old versions, and a test that pins the trick. It protects reads only: an old agent's `push` overwrites a file without reading it, and `delete` removes it. Both can lose references but cannot reveal or resolve a secret. So release notes must say to restart a running agent after updating.

## 3. Resolving

Order: config-server variables, then local literals and local references on top (both override remote). References resolve **after** the remote fetch. `Resolver.Resolve` today returns early when there is no `Source`; that changes.

Rules:
- All or nothing. Any failure: nothing on stdout, shell unchanged, non-zero exit. The error names the variable, the path and the cause, never a value.
- Values are never stored, cached (the offline cache keeps remote variables only) or logged. A resolved profile is never passed to `Save`; enforce it by marking resolved copies and having `Save` reject them.
- A value with a NUL byte is rejected. Multi-line field values are fine for bash, zsh, fish and PowerShell (checked in `render.go`).
- `--only hosts` resolves nothing.

**Provider interface** (new `internal/secrets`): `Check(ref) error` for syntax and `Read(ctx, refs, mode) (map[var]value, error)` for a whole batch, so version check and listing run once. `gopass` is the only provider.

**gopass provider**, following the spike's recommended invocation:
1. Build a clean environment (below) and look up `gopass` in **its** `PATH`.
2. `gopass --version` must be 1.17.0 or newer.
3. `gopass ls --flat` once: exit 6 means no store; each path must be an exact line (this is the only way to tell "missing" from "cannot decrypt", and it blocks folder listings).
4. Per reference: `show --nosync --nofuzzysearch --alsoclip=false [-o] -- <path> [field]`, no shell, accept exit 0 only, value verbatim; with `-o` reject output containing a newline.
5. Same path and field used twice is read once. Reads are sequential (parallel reads could stack pinentry prompts).

**Clean environment.** Start from the current environment **with the active envmgr profile undone** (reuse the restore logic in `shell/state.go`; names compare case-insensitively on Windows). This matters for security: a parent may write a non-secret profile that sets `PATH`, `GNUPGHOME` or `GOPASS_HOMEDIR`; it must not choose which gopass or store is used for the next profile. The executable is looked up in the cleaned `PATH`, not envmgr's own. Then apply the spike's removals and additions (`GOPASS_DEBUG*` and profiling variables out; no notifications or reminders; autosync, autoclip, fuzzy search off).

### Prompting

| Caller | Mode |
|---|---|
| `use`, `run`, `follow` with a terminal on stdin | interactive |
| same without a terminal on stdin (scripts, CI) | never prompt |
| `sync` (prompt hook) | never prompt |
| TUI activation | never prompt (the TUI owns the terminal; pinentry-curses would fight it) |

The tray needs nothing: it only writes the selection and never resolves a profile (checked in `internal/tray`).

- **Interactive:** stdin and stderr are the terminal; set `GPG_TTY` if unset (Unix, needed by age). Limit 120 s per read; Ctrl-C ends it.
- **Never prompt:** no stdin; stderr captured, and only a short first line with control characters stripped goes into the error. `--pinentry-mode=error` for GPG, a random wrong `GOPASS_AGE_PASSWORD` unless the user set one, as in the spike. Limits: **10 s per command, 15 s for the whole batch** [proposed] (Windows GPG once took about 4 s; age about 0.6 s per read, so about 20 age references without an age agent will exceed the budget: say so in the error).
- **Timeouts kill the whole tree.** Windows: put gopass in a job object and terminate the job on timeout. Do **not** use kill-on-job-close, which would also end a gpg-agent or age agent that a successful read started. Never-prompt adds `CREATE_NO_WINDOW` [verify: with the hook in a real console]. Unix: never-prompt uses its own session and kills the process group [verify: spike did not test group kill]; interactive stays in the terminal's group. Set `exec.Cmd.WaitDelay` so a surviving child holding a pipe cannot hang envmgr. Known small gap: Go cannot start the process suspended and resume it, so a child created before job assignment would escape.

### The prompt hook when a read fails

The hook runs `sync` only when the selection changes, and records the change before running it. So a failed read is **not retried** at every prompt (good: no repeated delay), and the shell keeps its previous state, which may be **another profile still active**. The warning must say that:

`envmgr: profile "prod" NOT applied (API_KEY: gopass could not read it without prompting); this shell still has "dev". Run: envmgr follow --shell powershell | Invoke-Expression`

The suggested command is per shell. `follow` is interactive, so it can unlock. Phase 2 refines this (TUI, status).

### cmd shell [proposed]

cmd activation works by writing the code to `%TEMP%\envmgr.cmd`. That would put the secret on disk in plain text, which breaks "never store". So `use` and `follow --shell cmd` **refuse** a profile with references and point to `envmgr run`.

### TUI in phase 1

Only enough to avoid surprises: references show in the variable list as `-> gopass work/api/dev`; editing one is refused with a pointer to `secrets ref`; delete removes it; activation uses never-prompt and on failure shows the `envmgr use` command. Managing references and a Secrets tab are phase 2 and later.

## 4. Parent restrictions [decided: blocked completely]

Enforced **on the child**, which cannot trust the parent:

| Remote operation on a profile with references | Result |
|---|---|
| `get` (`parent show`, `parent pull`) | refused |
| `put` (`parent push`), `set`, `unset`, `delete` | refused |
| `hosts.apply-profile` | refused [proposed] (changes nothing, but its answer shows the profile's hosts) |
| `list` | name still listed [proposed] |

- New error code `secret_profile`, with a message that says why.
- The check **fails closed**: if the profile exists but cannot be read, refuse.
- Check and write happen under one store lock that local writes also take, so a reference added while a parent job runs cannot be overwritten or re-pointed.
- Parents can never create references: job arguments have no `secrets` field and a hand-crafted one is ignored (test it).
- `parent push` of a local profile with references is refused **on the parent** before sending anything (sending only the literals would silently deliver a broken profile).
- **A child's answer is untrusted too:** `parent pull` and `show` reject a returned profile that contains `secrets`. Without this, a hostile child could plant references in the parent's store, with its own URL variables next to them, and receive the parent's secrets on the next `use`.
- Invariant to test: **references are only ever created by a local command.**

**Added after testing** (details in `.claude/docs/secrets.md` and `remote.md`):
- **[decided: refuse unless accepted]** A profile a parent wrote, or one pulled from a child, is marked; `secrets ref` refuses it without `--accept-parent-values`. Otherwise values planted first (a proxy, a URL) would receive a secret added later.
- `parent pull` never replaces a local profile with references or one that cannot be read, even with `--force`, and does not copy the child's config-server source.
- A parent's hosts edits are refused when they would change the applied group of a profile with references.

**Limit that remains [proposed: document, do not block].** A parent invited with `--allow-hosts` can still point any hostname at its own address, including the server that receives a secret. HTTPS certificate checks protect against that; plain HTTP does not. Blocking all hosts operations whenever a child has any reference would be stricter but removes a feature the user granted on purpose.

## 5. Limits to put in the docs

- References protect secrets **on disk**. After `use` the value is in the shell's environment and every program started from it can read it; `run` narrows this to one command.
- envmgr backs up replaced variables in `ENVMGR_PREV_*`, also in the environment.
- PowerShell script block logging or transcription, if turned on, may record the activation code, values included [verify].
- A config server used by the same profile can set a URL that receives a local secret: the server is trusted.
- Profile references reveal secret **names** (paths), not values.
- gopass must be installed and set up by the user (roadmap section 6 comes later). On Debian and Ubuntu the distro `gopass` package is an unrelated tool. Say "works with gopass".

## 6. Tests

- **Unit, fake gopass** (small Go program in `testdata`, built by the test, put first on `PATH`, behaviour set by a script file): exact argv and environment, removed debug variables, folder and missing paths, exit codes, newline and NUL rejection, old version, all-or-nothing (stdout empty), no value in any error or stderr, timeout kills a grandchild process (real check on all three OSes), batch budget, cleaned environment when the active profile sets `PATH` and `GNUPGHOME`.
- **Commands:** `secrets ref`, `unset`, `set` replacing, `show`, `use`/`run`/`sync`/`follow`, cmd refusal, hook warning text, TUI behaviour, old-format profiles unchanged, marker round trip, and the old loader rejecting the marker.
- **Remote, adversarial:** every operation against a secret profile, corrupt profile, injected `secrets` in job and in result, `push` and `pull` refusals, concurrent `secrets ref` and parent `set`, read-only role unchanged.
- **Real gopass in CI** on ubuntu, windows and macos with the age backend, generated key, fake secrets, sandboxed home (same isolation checks as the spike scripts): password, field, missing, locked in never-prompt mode. Enabled by `ENVMGR_TEST_GOPASS=1`; skipped otherwise, so it never touches a developer's store. Install from a pinned version with a verified checksum [verify: best source per runner]. This is the only macOS evidence we will have, and it must pass before phase 1 counts as done.
- **GPG** stays a manual check (Linux and Windows done in the spike; add a Linux CI job if cheap).
- Not covered by any of this: real pinentry windows, macOS Keychain.

## 7. Work order (one branch, one release)

| # | Task | Needs |
|---|---|---|
| A | Profile `secrets` field, validation, old-version marker, store lock | — |
| B | Parent restrictions and result checks, adversarial tests | A |
| C | `internal/secrets`: provider, clean environment, process control, fake-gopass tests | A |
| D | Resolver, commands (`secrets ref`, `unset`, `set`, `show`, `use`, `run`, `sync`, `follow`), cmd refusal, hook warning, minimal TUI | B, C |
| E | CI job with real gopass on three OSes | C, D |
| F | Docs: new `.claude/docs/secrets.md`, `.claude/instructions/gopass-references.md`, both indexes, `profiles.md`, `remote.md`, `tui.md`, `tray.md`, README, project `CLAUDE.md`, `CHANGELOG.md`, roadmap status | D |

B lands before D, so no commit exists where references can be created and a parent can still touch them.

## 8. Not in phase 1

Other providers; creating or editing secrets; installing gopass; Secrets tab and managing references in the TUI; config-server API key from gopass; per-reference or configurable timeouts; secrets in hosts entries.

## 9. Questions for review

1. `envmgr secrets ref <profile> <VAR> <path> [--field]` as the command? [yes]
2. Make older versions fail on secret profiles with the marker? [yes]
3. Refuse secret profiles in cmd? [yes]
4. `profile show --reveal` leaves references unresolved? [yes]
5. Remote: also refuse `hosts.apply-profile`, but keep names in `list`? [yes]
6. `--allow-hosts` redirect: document only? [yes]
7. Never-prompt limits 10 s per command, 15 s total? [yes, adjust after real use]
