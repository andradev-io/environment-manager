# Packages (plan, search, check, adopt, install)

Installing packages with the machine's own package managers. Phase 4 (`.claude/plans/phase-4-package-plan.md`) built the formats, the catalog, detection, the planner and the report-only commands (`plan`, `search`, `check`, `adopt`, hidden `catalog validate|build`). Phase 5 (`.claude/plans/phase-5-package-install.md`) added `envmgr packages install`, the install engine, read-only manager queries, the process runner `internal/proc`, the setup wizard's Packages step (`setup.md`), `envmgr secrets install` and the Secrets tab's `i` key (`secrets.md`, `tui.md`). Released in `v1.0.0-beta.2`; `v1.0.0-beta.1` predates all of it. How to install step by step and how to run the safety-sensitive tests: `.claude/instructions/packages.md`. Admin panel phase F adds package requests from a parent, approved only by a person at the machine with `envmgr packages pending approve` ("Remote package requests", `.claude/instructions/remote-package-requests.md`).

**Read "Known limits (phase 5)" before relying on any of it.** In short:the Go tests use fakes only; real installs have run only on throwaway machines: GitHub-hosted runners and CI containers (the packages workflow passed on 2026-11-30, "What has run") and local podman containers (linux/amd64, images pinned in `scripts/ci/packages/images.sh`) on 2026-11-29, where the jobs `apt-debian`, `apt-ubuntu`, `dnf` (Fedora only), `pacman`, `nix`, `sudo-allowed`, `sudo-password` and `gopass-debian` passed. The local runs proved the apt, dnf and pacman exact-name preflights, which are now proven in every build. The catalog sweep has never run, and no real install has been tried by a person on their own kind of machine.

YAML is read with `go.yaml.in/yaml/v3` v3.0.6 (the owner approved the dependency), and only through `internal/packages/catalog/strictyaml`: no other package imports the library (import tests enforce it for `strictyaml` and `catalog`).

## What exists

| Package | What it holds |
|---|---|
| `internal/pkgid` | Leaf (imports nothing from envmgr). Manager keys (`apt`, `dnf`, `pacman`, `brew`, `brew-cask`, `winget`, `scoop`, `choco`, `nix`, `flatpak`; `zypper`, `apk` and `release` are reserved, refused with a reason), `CheckID` per manager, the deny list (`Denied`), `CheckBucket`, `CheckBinary`, `ValidName` (catalog and group names), `CheckText` (display text) |
| `internal/packages/catalog/strictyaml` | The strict YAML reader for hand-written files (`Parse`, `Document`, `Node` accessors, `Error` with line and key, `UnknownKey` with "did you mean", `Suggest`, `Quote`). Imports only the standard library and the YAML library; callers never see a `yaml.Node` |
| `internal/packages/catalog` | Catalog types (`Package`, `Source`, `When`, `Manual`, `Catalog`, `Meta`, `Retired`, `Warning`), `ParseIndex` (reader of a built JSON index), `Search`, the shared checks of plan sections 4.1-4.3 (`check.go`, `rules.go`), `ParseSourceFile`, `ParseRetired`, `Validate` and `Build` (source files to index), and `Builtin` (the embedded built-in catalog). Reads no clock, starts no process, opens no connection; `Validate` and `Build` read only the `fs.FS` they are given |
| `internal/packages/pkgfile` | Package file types (`File`, `Group`, `Item`, `Mapping`, `Policy` with `Public` as the zero value, `FileOrigin`, `Origin`, `Location`), `Parse`, `CheckPublishable`, `Adopt`, `Locate`, `Read`, `Hash` (sha256 after dropping a UTF-8 BOM and turning CRLF into LF), `File.Select` (items to plan, deduplicated; the same name with different options is an error), `StarterExample` |
| `internal/packages/manager` | One driver per manager that builds the install `Command` (`Path`, `Args`, `Env`, `Elevate`, `Notes`) from a detected manager and a source. Builds only |
| `internal/packages/plan` | `Build`, the pure planner (statuses `install`, `present`, `manual`, `blocked`, `skipped`, `unknown`), `Plan.ID`, `Action.Canonical`, and the text and JSON renderers |
| `internal/platform` (`managers*.go`) | `DetectManagers(machine, env, probe)`: which managers this machine has and why one is not usable, with the official install URL when installing it is the fix. Reads files only, through a `Probe` (`OSProbe` for the real machine; tests describe any OS from any OS) |
| `internal/execpath` | Executable lookup and `NAME=value` helpers, moved out of `internal/secrets/environ.go`; used by gopass lookup and by `DetectManagers` |
| `internal/packages` | The service the commands call (`service.go`: `Request`, `Service`, `Result`, `PlanDetailed`, `Plan`, `Catalog`; `check.go`: `CheckRequest`, `CheckReport`, `Check`, `Suggest`; `adopt.go`: `PrepareAdopt`, `Adoption.Commit`, `ErrChanged`), binary presence (`presence.go`), `--target` parsing and simulated managers (`target.go`), the envmgr home from the cleaned environment (`home.go`, `EnvmgrHome`), the dotfiles state and the repository-file decision (`repo.go`), `ReadArgFile` for `--catalog`/`--retired` (`readfile.go`), `Safe` and OS error text (`text.go`). Writes nothing except `Adoption.Commit` |
| `commands/envmgr/packages` | The `envmgr packages` commands (below). `install` lives in its own package, `commands/envmgr/packages/installcmd`, so the report-only commands cannot reach the engine (a test checks no other file there imports it) |
| `internal/proc` | The process runner (phase 5): `Runner` with `Query` (read-only questions) and `Attach` (installers), `Spec`, `Result`, the process tree (`NewTree`, `Track`, `Kill`, `Release`) moved out of `internal/secrets` (below) |
| `internal/packages/manager` (`*_query.go`, `preflight*.go`) | Per driver: the presence query (`Installed`), the exact-name preflight (`Available`, `PreflightRequired`, `PreflightProven`) and the exit-code verdicts (`Classify`) |
| `internal/packages/install` | The install engine: `Host.Prepare` (queries only, the lock), `Prepared` (`ID`, `Steps`, `Items`, `WritePreview`, `PrintLines`, `AdminRefused`, `RecordApproval`, `Run`, `Close`), `Report`, remembered groups (`groups.go`), approvals (`approvals.go`), the lock (`lock*.go`), choco's environment (`chocoenv.go`), the argv guard (`guard.go`), state files (`statefile.go`), the catalog CI build constant (`catalogci*.go`) |
| `internal/packages/gopassinstall` | The gopass install shared by `secrets install`, the Secrets tab (`NewInstaller`) and the wizard (`secrets.md`) |
| `internal/platform` (`trust.go`, `wsl.go`, `winlinks.go`, `security_*.go`) | `CheckChoco` (choco's folder ownership and access lists), `CheckDrive` (remote drives refused), `WSLLinkCheck`, `WindowsLinkCheck` (links judged before they are followed) |
| `internal/platform` (`platform.go`) | `DetectSystem(ctx, env)`: `Detect` without the shell scan, reading variables only from `env` |
| `internal/pkgrequest` | Phase F. Leaf (imports `internal/pkgid`, `internal/filelock` and the standard library): the package request types, states, reasons, codes and their fixed texts (`ErrorText`, `Message`), the limits, the transition table, `ValidateReport` and the child's request store (`Store`: `List`, `Get`, `Update` with the sweep, `CancelOpen`) with its own atomic write ("Remote package requests") |
| `internal/packages/remoteplan` | Phase F: the agent's planner (`RequestFor`, `Options`, `Check`, `Plan` with `PlanOnly`, the plan summary) |
| `internal/prompt` (`discard.go`) | `Reader.DiscardTypedAhead`: throws away what was typed before a question (bytes the reader kept, the tty queue or Windows console input buffer); `ErrStaleInput` when that fails or an earlier read is still waiting. Used by `adopt` |

Tests: table and fuzz tests for `pkgid`, `strictyaml`, the index reader, `ParseSourceFile` and `pkgfile.Parse`; tests that pin what the YAML library does (`strictyaml/library_test.go`); golden command lines per manager (`manager/testdata/*.golden.json`); golden plans per machine (`plan/testdata/plans/*`: Ubuntu, Debian, Fedora, Silverblue, Arch, SteamOS, NixOS, macOS, Windows variants, WSL, Termux, FreeBSD and more); the built-in catalog planned on every machine fixture (`catalog/builtin_plan_test.go`); and import tests that fail when `manager` or `plan` imports `os`, `os/exec`, `syscall`, `time` or a network package (`plan` also not `execpath` or `path/filepath`), or calls `platform.Detect`, `DetectManagers` or `OSProbe`, and when `catalog` imports `os`, `os/exec`, `syscall` or `net` or reads the clock. `internal/packages/imports_test.go` fails when a file of `internal/packages` or `commands/envmgr/packages` imports `os/exec`, `syscall` (except `open_unix.go`, for `O_NONBLOCK`), a network package other than `net/url`, `plugin` or `unsafe`, or mentions a process start; it checks direct imports only (the command package reaches `os/exec` through `internal/dotfiles`). The same file checks that the remote packages do not depend on `internal/packages` or the commands. Command tests cover exit codes, output, `--target`, `--json`, check and search, adopt with a faked terminal, answers and typed-ahead input, that the read-only commands write nothing, and `catalog build` determinism and refusals (a real junction on Windows).

## Commands (`envmgr packages`)

Reports go to stdout; warnings (`warning: ...`), the adopt review and its question go to stderr. No command prints shell code. Exit codes for every subcommand: **0** done, **1** an invalid file or catalog, an unknown group or package name, problems found, **2** refused before doing anything (bad flags or arguments, an empty value such as `--file ""`, adopt without a terminal). `install` adds **3** and **130** ("Install" below). Every flag error of a `packages` command exits 2 (`SetFlagErrorFunc`); required flags are checked by hand for the same reason. Every error text passes `prompt.Printable` or `Safe`. Except `install`, which owns Ctrl-C for its whole run, Ctrl-C ends the process the usual way. A bare `envmgr packages` prints help.

| Command | What it does |
|---|---|
| `plan [name...] [--group g]... [--file f] [--catalog index.json] [--target os/arch[:distro[:version]]] [--managers a,b] [--json]` | Plans what this machine would install and how. No names and no `--group`: every group. Names need no package file; when a file is found, a name is looked up in it first. Exit 1 also when any entry is `unknown` (after the plan is printed). `--json` prints `plan.RenderJSON` (notes go to stderr). |
| `search <text>` | Searches the **built-in** catalog only (no `--catalog`) by name, binary or description, ignoring case; one line per hit with the managers it has sources for (`manual` when only manual notes). Exit 0 also when nothing matches; 2 for text over 200 characters or not valid UTF-8. |
| `check [--file f] [--public] [--catalog index.json]` | Validates the package file. Without `--public` it is read as `Private` (an `origin` line still lowers it) and names neither in the catalog nor mapped by the file are listed as unknown. With `--public`: `CheckPublishable`'s reasons plus one problem per mapping, `binaries` list and non-catalog name. Exit 1 when anything is listed, or when there is no file (with the starter example). |
| `adopt [--file f]` | Removes the `origin` line after a person read the file and said yes (below). |
| `install [name...] [--group g]... [--all] [--file f] [--via m] ...` | Asks the managers read-only questions, shows every command, asks, then runs exactly those commands ("Install" below). |
| `pending [--json]`, `pending show\|approve\|reject <id>` | Phase F: a parent's package requests on this machine; `approve` shows the full review and installs only after yes ("Remote package requests" below). |
| `catalog validate <dir> [--retired file]` (hidden) | `catalog.Validate` on a folder; prints `<dir>: valid (N packages).` |
| `catalog build <dir> -o index.json --id <id> --revision <n> --generated <RFC 3339> [--commit <sha>] [--retired file]` (hidden) | `catalog.Build`, written atomically (temporary file in the same folder, mode 0644, renamed). Reads no clock and no git. `-o`, `--id`, `--revision`, `--generated` are required (exit 2 without them); `--id` must be a valid name, `--revision` 1 or more, `--commit` 7-64 lower-case hex. |

`plan` details:

- `--file` is a path the person typed: read as `Private` with origin `path` (its `origin` line, if any, still makes it `Public`). Without `--file` the file is located (`pkgfile.Locate`) and trusted as `Private`.
- Names only, no file found: the catalog alone. Names only, but a file is found that cannot be used: an error (the file might map the names to other ids).
- `--target` simulates a machine (`ParseTarget`): OS `linux`, `darwin` or `windows`; arch `amd64`, `arm64`, `386`, `arm`, `riscv64`; distro and version for linux only (lower-case os-release values, 1-32 characters; known distros get their usual `ID_LIKE`). Nothing is detected or present. `--managers` (only with `--target`, else exit 2) lists its managers; default the distro's native manager on linux (an unknown distro needs `--managers`), brew and brew-cask on darwin, winget on windows. A manager the OS cannot have, a reserved one, or another family's native manager is refused (exit 2).
- The header gets the service's notes (an ignored default file, why the file counts as a dotfiles repository file).
- "present" means a binary was found on `PATH`; `plan` asks no package manager (`install --plan` does).

`adopt`:

- Refused (exit 2, nothing read) unless stdin and stderr are terminals. No `--yes`: a flag error on `adopt` says so.
- `Service.PrepareAdopt` refuses: a file without `origin` (prints the reason, exit 0: "nothing to adopt"), a file that is a link (symbolic link, junction or other reparse point: name the file it leads to with `--file`) or not a regular file, a read-only file, an invalid file or one `pkgfile.Adopt` refuses (exit 1).
- The review (stderr) shows the origin `ref` and owner id, the exact line removed, the machine and managers, `prefer`, and every group and item (also those that do not apply here, with their filters, mappings and binaries) with what it would do here: manager, id, the command (`sudo` shown where it would elevate), environment and notes. It plans the file as it will be after adopting (`Private`, built-in catalog), one group at a time. Comment lines are counted, not shown. If anything cannot be shown, nothing is adopted.
- Typed-ahead input is thrown away right before the question (`DiscardTypedAhead`; a note says so when something was discarded). If that fails (`ErrStaleInput`) the question is not asked: exit 2, nothing changed.
- The answer defaults to no; end of input or quit is no. No: "Not adopted; nothing was changed.", exit 0.
- Yes: `Adoption.Commit` checks the file is still the same regular file with the same bytes, writes a temporary file next to it with the same permission bits, checks again, then renames it over the file. A change in between gives `ErrChanged` (exit 1, nothing written). Only the permission bits are kept, not ownership. Adopting installs and approves nothing.

`catalog build -o` refuses (exit 2, before anything is written): a folder; a path that is or lies inside the catalog folder or is the retired list, judged on the given and resolved paths (links and junctions followed, case ignored on Windows and macOS); an existing file that is the retired list or one of the catalog's source files under another name (`os.SameFile`, so hard links count here). A missing catalog folder is exit 1. A `--retired` (and `--catalog` for `plan`/`check`) file is read with `ReadArgFile`: a regular file after following links, type checked before and after opening (Unix `O_NONBLOCK`), identity unchanged, at most 256 KiB (retired) or the index limit (8 MiB).

## Install (`envmgr packages install`, phase 5)

```
envmgr packages install [name...] [--group g]... [--all] [--file f] [--via manager]
    [--plan | --print] [--yes] [--ask] [--accept-agreements] [--accept-repo-keys]
    [--allow-elevated] [--refresh] [--expect-plan id] [--no-save] [--catalog index.json] [--json]
```

What a run does: select, refuse what the review rules refuse (from the plan alone, before any manager is asked anything), let the engine ask the managers read-only questions (`Host.Prepare`), print the preview on stderr (elevated commands first), ask `Continue?` (default no), record the approval when the file is a repository file, then run exactly the steps that were shown (`Prepared.Run`), one at a time, and print the summary (`installed N, present N, failed N, needs you N`, then one line per entry with its reason and `Retry: ...`). Nothing is ever removed or upgraded.

### Flags

| Flag | Meaning |
|---|---|
| names, `--group g` (repeatable), `--all` | The selection. `--all` does not go with names or `--group` (exit 2). Without any of them: the remembered groups (below); none: the file's groups are listed, exit 2 |
| `--file f` | A package file the person typed: read as `Private` with origin `path` (an `origin` line still lowers it) |
| `--via m` | With names only (with `--group`, `--all` or no names: exit 2; an unknown manager: exit 2). Only that manager, no fallback (`Request.Via`). Skipping what is already installed still applies, also by another manager, so `present` means that source was not exercised |
| `--plan` | Show the plan after the managers' read-only answers and its id (`Plan id: ...`), on stdout; run nothing; no lock taken. Exit 1 when a name is unknown, else 0 |
| `--print` | The command lines (with `sudo`, quoted for the shell) on stdout, the preview on stderr, and a note that they have no error handling; run nothing. Not with `--plan` or `--json` (exit 2) |
| `--yes` | No question: managers get their non-interactive flags, stdin is the null device, `sudo -n`. Not with `--ask` (exit 2) |
| `--ask` | Leave the managers' own questions to the person (no yes flags) |
| `--accept-agreements` | winget's agreement flags, choco `-y`. Without it, under `--yes`, choco entries are not run (needs you) and winget fails into needs you |
| `--accept-repo-keys` | dnf `-y`, pacman `--noconfirm` (they may also accept a signing key of a repository already configured). Without it, under `--yes`, dnf and pacman entries are not run (needs you) |
| `--allow-elevated` | In an elevated Windows terminal, also run winget, scoop and other programs found through `PATH` or in a user-writable folder, as administrator (below) |
| `--refresh` | apt only: a listed, elevated `apt-get update` runs first. A failure is a warning (the exact-name check before each install decides). Without an apt install planned it does nothing and a note says so |
| `--expect-plan id` | Run only if the new plan's id equals `id` (from `install --plan` with the same flags). It replaces envmgr's question only, so **without `--yes` it still needs a terminal** (sudo and the managers may ask). A different id: exit 2 and the new plan is shown (stderr, or as JSON with `--json`). Not with `--plan` or `--print` |
| `--no-save` | Do not remember the `--group` selection |
| `--catalog index.json` | Use this catalog index instead of the built-in one. Always needs a person (below) |
| `--json` | stdout carries one JSON document (below); installers then write to stderr |

No terminal on stdin and stderr, without `--yes`, `--plan` or `--print`: exit 2 at once, nothing read. The question is read with `internal/prompt` after `DiscardTypedAhead`; it never reads ahead, so nothing typed for sudo or a manager is swallowed. `q` and end of input are no.

The plan id (`Prepared.ID`) is a sha256 over every step in order (entry name, `Action.Canonical()`, argv), including `sudo -v`, `apt-get update`, `sudo -k` and the sudo prefix. It is not `Plan.ID` (which `packages plan --json` shows). It is computed before approvals are applied.

### Review rules

A plan **needs review** (`Plan.NeedsReview`) when it reads someone else's file (`ThirdParty`: the effective policy is `Public`, for example a file with an `origin` line) or a `--catalog` index (`LocalCatalog`). A run is **reviewed** only when a person answered envmgr's question on a terminal; `--yes`, `--expect-plan` and the unattended wizard are unreviewed.

| For a plan that needs review | Behaviour |
|---|---|
| `--yes` | Refused, exit 2 (the command checks first; the engine also decides every entry "needs you" and runs no query) |
| `--expect-plan` | Refused, exit 2 |
| remembered groups | Neither used nor written: without names, `--group` or `--all` the groups are listed, exit 2 |
| approvals | None recorded |
| `--plan`, `--print`, `--ask`, `--json`, `--accept-agreements` | Allowed; the question is still asked and the header names the origin or the catalog |

The engine enforces this itself (`Host.Prepare`), not only the command. Only `envmgr packages adopt` makes a copy the person's own. The one exception is the catalog CI build (below).

### Approvals (repository files)

A package file inside the registered dotfiles repository (or a recorded dotfiles destination: `Plan.RepoFile`) is the person's (`Private`), but the repository may be someone else's and `dotfiles pull` can change it. So:

- An unreviewed run (`--yes`, `--expect-plan`) installs an entry only if `<ENVMGR_HOME>/packages-approved.json` holds an approval for **the same file hash** (`pkgfile.Hash`: BOM and CRLF ignored) **and the same resolved entry** (`name`, action kind, `manager`, `bucket`, `id`, `elevated`). Others end as needs you, exit 3. With `--expect-plan`, one unapproved entry means nothing runs.
- After a person says yes to a reviewed run, `RecordApproval` writes the file hash and every entry that has a step. "No" records nothing. Same hash: entries are added; another hash: the record is replaced, so any change to the file asks again for everything.
- No approvals at all (with a warning) when the approvals file or the envmgr home is inside the dotfiles repository or one of its destinations, or the file is unreadable or invalid. An invalid file is never overwritten.
- `--accept-agreements`, `--accept-repo-keys` and `--allow-elevated` are never remembered.
- A repository registered or cloned in the same unattended run (`setup --yes --dotfiles ...`, `Options.NewSource`) installs nothing from its file, whatever approvals exist.
- Not covered: the person's file under `ENVMGR_HOME`, and a path outside the repository typed with `--file`.

### Remembered groups

`<ENVMGR_HOME>/packages.json`, `{"version":1,"groups":["base","dev"]}`. Written after a confirmed run that used `--group` (whatever the outcomes), unless `--no-save`. **Never used or saved with `--file` or `--catalog`**: remembered groups name groups, not a file, so a later bare run never installs another file's group of the same name. Never for a plan that needs review. A remembered group no longer in the file is named and ignored; none left: exit 2 with the group list. A groups file inside the dotfiles repository or a destination is not used (a warning).

State files (`packages-approved.json`, `packages.json`) are read strictly (a regular file, not a link; on Unix owned by this user and not writable by group or others; no duplicate, unknown or case-variant key; nothing after the document) and written atomically (0600, a temporary file renamed over the old one). On Windows the owner is not checked.

### `--json`

Version 1; every list is present (empty, never null); fields are only added within a version. A refusal before a plan exists writes no document (the error goes to stderr).

- `install --plan --json` (and the new plan of a mismatched `--expect-plan`, with `expectedId` and `exitCode` 2): `{"version":1,"kind":"plan","id","expectedId","needsReview","steps":[...],"items":[...],"adminRefused":[],"notes":[],"warnings":[],"exitCode"}`. A step: `kind` (`install`, `sudo-validate`, `refresh`, `sudo-drop`), `name`, `manager`, `id`, `bucket`, `command` (as shown), `argv` (exact, sudo included), `env` (what the driver adds), `elevated`, `sudo`, `marker`, `notes`.
- A run, and "no" at the question: `{"version":1,"kind":"report","id","declined","exitCode","items":[...],"reboot","interrupted","newShell":[],"warnings":[]}`. Declined: `declined: true`, exit 0, every entry with a step `not run`.
- An item: `name`, `outcome` (`installed`, `present`, `failed`, `needs you`, `skipped`, `not run`, `interrupted`), `manager`, `reason`, `retry`, `command`, `elevated` (empty fields left out).

### Exit codes

| Code | Meaning |
|---|---|
| 0 | Everything installed or present; also "no" at the question |
| 1 | At least one entry failed (the others still ran); an invalid file or catalog, an unknown `--group`; other errors. An unknown package name inside a valid selection is a failed entry |
| 2 | Refused before anything ran: bad flags, no terminal, `sudo envmgr`, another install holds the lock, nothing selected, a changed `--expect-plan`, `--yes`/`--expect-plan`/remembered groups refused for someone else's file or `--catalog`, an envmgr home that is missing or not absolute. Never from a report |
| 3 | No failure, but something needs a person: manual entries, a preflight that is not proven (none at present), agreements or repository keys not accepted, an elevated or a normal terminal needed, not approved, sudo needing a password under `--yes`, entries not run for a reason other than an interrupt |
| 130 | Interrupted, during the queries, at the question or during an install |

A finished run picks 130, then 1, then 3, then 0 (`Report.ExitCode`). Prepare's errors: `install.ErrorCode` (a refusal 2, a cancel 130, a caller's deadline 1, else 1).

### The engine (`internal/packages/install`)

`Host.Prepare` (the zero `Host` is the real machine; tests replace its parts) runs read-only queries only and takes `<ENVMGR_HOME>/packages.lock` unless `PlanOnly`. Per entry the plan marked `install`, in order:

1. Gates that allow no process: an action kind other than `command` fails (nothing runs); a manager whose preflight is required but not proven is needs you with the planned command as text (none at present: apt, dnf and pacman are proven); an elevated Windows terminal without `--allow-elevated` stops every manager but choco (below); choco must pass `CheckChoco` and its environment must be buildable; a manager whose queries failed twice in a row is not asked again in that run.
2. Presence: the chosen manager's query. **Unknown means nothing runs**: an error or an answer that is not exact fails the entry ("could not tell whether it is installed, so nothing was run"), since an install of an installed package may upgrade it. A query that only a person can unblock (winget's agreements) is needs you.
3. Another usable manager with a catalog source or a file mapping for the name says installed: `present (installed with <manager>)`. A failing query there is a warning. (A binary found on `PATH` was already `present` in the plan.)
4. Can it run here: choco from a non-elevated terminal is needs you ("envmgr never elevates on Windows"); a root manager without sudo is needs you; under `--yes`, dnf and pacman without `--accept-repo-keys` and choco without `--accept-agreements` are needs you.
5. The exact-name preflight (apt, dnf, pacman; deferred to the run when `--refresh` will update apt's lists first). Not found: failed, with the hint (`--refresh` for apt).
6. The step is built. Under `--yes` a sudo step is first checked with `sudo -n -l -- <command>`; it runs detached, so it cannot see a password sudo cached for this terminal: such an entry is needs you (the safe direction).

Steps are ordered: `sudo -v` (attended, only when a sudo step exists), `apt-get update` (`--refresh`), the elevated installs, `sudo -k`, then the unelevated installs. Within a group, plan order by manager. `sudo -v`, `apt-get update` and `sudo -k` are dropped again when no elevated install remains (for example after approvals).

`Run` runs only those steps and reads no package file or catalog again. Before each install it asks the manager again (installed since the plan was made: `present`; unknown: nothing runs), repeats the preflight, checks choco's folders again, and checks the argv (`guard.go`: no `remove`, `uninstall`, `upgrade`, `purge`, `autoremove`, `dist-upgrade`, `full-upgrade`, `erase`, `reinstall`, `downgrade`, `--allowerasing`, `--force-remove`, no pacman `-R...` or `-S` with `u`/`y`; only `apt-get`, `dnf`, `pacman` at their fixed paths go through sudo). After every command, whatever its exit code, it asks again: exit 0 but not installed is `failed: reported success but is not installed`; a non-zero exit but installed is `installed` with a warning.

- **Elevation (Unix).** Root already (a container): no sudo, every action marked as running as root. Root with `SUDO_USER` (`sudo envmgr`): refused, exit 2. Otherwise `/usr/bin/sudo` or `/bin/sudo` (root-owned, not writable by others; no doas) runs `-- <fixed path> args`; envmgr passes no password and no `-S` or askpass. `sudo -v` failing (not interrupted): every sudo entry is needs you, the rest continues. Ctrl-C at its prompt stops the run.
- **`sudo -k`.** After the last elevated step and before the first unelevated one, and on every other way out once sudo was used (a deferred call, also after an interrupt or a panic). It runs on the terminal, in envmgr's session, so it drops the ticket sudo cached for this terminal. If it fails, no unelevated step runs (`not run`) and a warning says to run `sudo -k` yourself. Limits: when envmgr ran no sudo it does not touch sudo, so a ticket cached earlier stays usable by any installer; `NOPASSWD` rules are not affected; a killed envmgr cannot clean up; `-k` also drops a ticket the person had before.
- **Programs and environments.** Every program gets an absolute path. Programs run as root (through sudo, or by envmgr as root) get only `PATH=/usr/sbin:/usr/bin:/sbin:/bin` and `TERM` (when it is a plain name), and `/` as working folder. The root managers' query tools (`dpkg-query`, `apt-cache`, `rpm`, `dnf`, `pacman`) get `PATH=...` and `LC_ALL=C` only (`manager.RootQueryEnv`), so nothing of the person's (`APT_CONFIG`, `DPKG_ADMINDIR`, a profile's `PATH`) chooses the database they read. Everything else gets the cleaned environment (`shell.CleanEnviron`, with the locale forced to C for queries) plus the driver's additions, and a new empty working folder (removed afterwards); in an elevated Windows terminal that folder is one only SYSTEM and Administrators may change. choco gets its own fixed environment (below).
- **Execution.** One command per package, sequentially, never in parallel. Installers run with `proc.Runner.Attach`: the terminal itself (stdin is the null device under `--yes`), no time limit, never killed. Output is not captured or parsed; verdicts come from exit codes and queries.
- **Ctrl-C.** The command owns signals (`installcmd/signals*.go`); the engine installs no handler. The first signal cancels the context: start nothing more; the running installer gets the signal through the terminal and is waited for, then verified (`installed` if so, else `interrupted`); the rest is `not run`; exit 130. `Terminal.Hold` is held around every installer and `sudo -v`, so a second signal only says envmgr is waiting.
- **Stopping a manager.** Its program could not be started, or its verdict is `ManagerBroken` (dnf's lock code 200): its remaining entries are `not run`; other managers continue. No automatic retry and no switch to another manager.
- **Lock.** `<ENVMGR_HOME>/packages.lock`, an OS lock (`flock`, `LockFileEx`) taken without waiting; busy: exit 2 naming the file. A lock file that is a link or not a regular file is refused. The managers' own locks are reported, never removed. Re-running is the recovery: all state comes from real queries.
- **After the run.** `Report.NewShell` (and "Open a new terminal before using newly installed tools") when a listed binary is still not found, and always on Windows after an install; `Report.Reboot` when an installer reported a restart (choco 1641, 3010; winget's reboot codes).

### Manager queries (`internal/packages/manager`, 30 s each, stdin closed)

Every answer that is not exact is **unknown**, and unknown means nothing runs for that entry. "Not installed" needs positive evidence: a complete listing without the name, a documented "not found" exit code, or a documented "not found" text (C locale) on standard error. A non-zero exit alone, a cut output (`Result.Overflow`), a runner error or a line envmgr cannot read is unknown.

| Manager | Presence | Preflight (exact name) |
|---|---|---|
| apt | `dpkg-query -W --showformat=... -- <id>`: exit 0 with every line naming the id; all `installed` yes, all `not-installed`/`config-files` no, a half-installed or mixed state unknown; exit 1 with only dpkg's "no packages found" text no | Required. `apt-cache pkgnames -- <id>` must hold the id as an exact line (apt-get reads an unknown name with `.`, `?` or `*` as a regular expression). The driver also refuses an id ending in `-` or `+` |
| dnf | `rpm -q --queryformat %{NAME}\n -- <id>`: exit 0 and every line exactly the id; exit 1 no only when every line is rpm's "is not installed" text and stderr is empty | Required. `dnf repoquery --quiet --cacheonly --queryformat %{name}\n -- <id>`: every name printed must be exactly the id (provides and version specs are refused); reads the cache only |
| pacman | `pacman -Qq` (all installed names, no target): a clean listing with or without the id; any stderr text means unknown; an empty listing is unknown | Required. `pacman -Si -- <id>`: every `Name :` line exactly the id, so a group name or a provides-only name is refused |
| brew, brew-cask | `brew list --formula -1` or `--cask -1` (all names, no target); a stderr of only `Warning:` lines without an error marker is accepted | none (exact ids) |
| winget | `winget list --id <id> --exact --disable-interactivity` (no `--source`): exit 0 with the id as a word; `0x8A150014` no; agreements codes needs you | none |
| scoop | files only: `<root>\apps\<id>\current` holding a regular `scoop-manifest.json` (`manifest.json` for an older scoop, only when the new name is absent), user root and global root; no process | none |
| choco | three answers: `choco --version` 2.0 or newer (older: unusable, nothing else runs), `choco list <id> --exact --limit-output` (one `<id>\|<version>` line; or none, with exit 0 or 2), and the folder `C:\ProgramData\chocolatey\lib\<id>`; they must agree | none |
| nix | `nix profile list --json` (two known layouts); a matching active element yes; an element without an attribute path unknown only when it may be the package (`nixMayBe`: its element name or a store path's package name looks like the id, or it has no store path envmgr can read); other such elements do not count, since the official `nixos/nix` image installs its whole base profile from store paths | none |
| flatpak | `flatpak list --columns=application` (all ids, no target); flatpak's notices on stderr accepted without an error marker; only the column title is unknown | none |

Verdicts (`Classify`): apt-get 100 failed (hint `--refresh`); dnf 200 stops dnf; choco 1641/3010 installed with a restart, 350/1604 needs you; winget HRESULTs compared as `uint32` (already installed, reboot, agreements, needs admin, wrong elevation, policy codes mapped; others failed with the code in hex); scoop's codes are not trusted (the verification decides); brew, nix, flatpak and pacman: 0 or failed. Every verdict still needs the verification query.

**Proven preflights.** `aptPreflightProven`, `dnfPreflightProven` and `pacmanPreflightProven` (`manager/preflight.go`, the only file that may set them; `TestProbeTagFiles`) are `true` since the container jobs of 2026-11-29 showed each preflight working, refusals included (I6 on Debian trixie and Ubuntu 26.04, I7 on Fedora 45 and Arch). A preflight that is not proven still makes the engine install nothing with that manager: its entries are needs you with the planned command as text ("envmgr does not run apt yet: its exact-name check is not proven"); the engine tests keep that path covered with a test-only switch. There is no fallback to installing without the preflight.

### The process runner (`internal/proc`)

- `proc.OS()` is the real `Runner`. Both methods refuse (`ErrInvalidSpec`) a relative `Path` (never searched for), a nil `Env` (would inherit envmgr's), and on Windows anything but an `.exe` that is not `cmd.exe`.
- `Query(ctx, spec, limit)`: detached (Unix: own session; Windows: no console window and a job object holding it and its children), stdin the null device unless set, stdout captured up to 32 MiB (`Result.Overflow` when cut), killed with everything it started when the limit passes or `ctx` ends. A limit of zero is refused. A non-zero exit is a `Result`, not an error.
- `Attach(spec)`: no session, group, job or hidden window, no context, no limit, never killed; `*os.File` stdin/stdout/stderr are passed unwrapped so the child gets the terminal. A start failure is `ErrStart`; a signal is `ErrSignaled`.
- Both bound how long output pipes are read after exit (`Spec.WaitDelay`, default 2 s); a pipe held open by a grandchild is closed and reported as `ErrOutputKeptOpen` with the real exit code.
- `internal/secrets` uses only the moved process tree (`proc.NewTree`, `Track`, `Release`); its interactive reads keep their own run loop and time limit and never use `Attach` (`secrets.md`).
- Windows: `Track` puts a program in its job object only after it started (Go cannot start it suspended), and Windows refuses a program that has ended by then with `ERROR_ACCESS_DENIED`. `Track` then checks whether the process ended (its exit code, then a zero-time wait on its handle) and goes on without a job, so the program's own exit code is reported; `Kill` and `Release` work without a job. A running program that is refused is still an error. This explains the rare failure "could not put ... under process control: Access is denied" (seen once in a test on a heavily loaded machine), fixed on 2026-12-09 (`0c50a99`).

### choco's fixed environment and folders

choco runs as administrator, its queries too, so it never gets the person's environment (which any of their unelevated programs can write). Its whole environment is a fixed list (`chocoenv.go`): `ALLUSERSPROFILE`/`ProgramData` `C:\ProgramData`, `ChocolateyInstall` `C:\ProgramData\chocolatey`, `SystemRoot`/`windir` (from `GetSystemWindowsDirectory`), `SystemDrive`, `ComSpec`, `PATH` (System32, the Windows folder, Wbem, Windows PowerShell, choco's `bin`), `PATHEXT`, `PSModulePath` (the system's two module folders), `ProgramFiles`/`ProgramW6432`/`ProgramFiles(x86)` (from HKLM), `OS`, and `TEMP`/`TMP` set to its own working folder. No user folders.

That does **not** keep the person's PowerShell modules out: Windows PowerShell 5.1, which choco hosts, always puts `Documents\WindowsPowerShell\Modules` first in `PSModulePath`, whatever the environment says. So in an elevated terminal a module placed there by any program running as the person could be loaded as administrator. PowerShell's behaviour was observed; that choco loads modules this way is inferred. envmgr cannot prevent it and only warns: every plan with a choco step carries that warning.

`platform.CheckChoco` (settlement S1) runs in detection and again before each choco command: `C:` must be a local fixed volume (not remote, not `subst`, not redefined in this session); `C:\ProgramData\chocolatey`, its `bin` and `choco.exe` must not be reparse points, must be owned by Administrators, SYSTEM or TrustedInstaller, have an access list, and give no other principal write, add, delete, rename, permission or owner rights (on the two folders also through inheritable entries, except an inherit-only CREATOR OWNER entry); nobody else may delete or rename `C:\` or `C:\ProgramData` entries or change their permissions; the program the `bin` shim starts and every file directly in `C:\ProgramData\chocolatey` pass the file rules; the folders choco loads code from (`config`, `helpers`, `extensions`, `redirects`, `tools`, `lib`) pass the folder rules, and their direct entries too except under `lib`. Anything that cannot be read or understood refuses. Not checked: deeper subfolders, the other shims, anything outside `C:\ProgramData\chocolatey` that choco or a package script runs.

### Elevated Windows terminals

Everything envmgr starts there runs as administrator, and envmgr never elevates itself (no `runas`). choco (`Driver.NeedsRoot`) runs under the main confirmation. Every other manager (winget, scoop, which are found through `PATH` or in a user-writable folder) is not even queried unless the person agrees to an extra question (default no, listing the entries; the plan is then made again) or passes `--allow-elevated`. Without either, those entries are needs you ("run it again in a normal terminal, or add --allow-elevated") and `--json` lists them in `adminRefused`. `--yes` and `--expect-plan` never ask this question: they need the flag. In a non-elevated terminal choco is needs you; winget installers may show their own UAC prompt.

### Links and drives

- WSL (S2): a manager program, and every presence candidate, is resolved link by link (`platform.WSLLinkCheck`); a path that is or leads under `/mnt/<letter>`, Docker Desktop's `/run/desktop/mnt/host/<letter>` or anything under `/proc` is refused without being followed.
- Windows (S3): a drive the system reports as remote (or whose device is a known network redirector or a UNC `subst`) is refused before any file on it is looked at, in detection and presence (`platform.CheckDrive`). Links and junctions are read top down (`platform.WindowsLinkCheck`): a UNC, device, volume-GUID or drive-relative target is refused, and so is a rooted target that starts with a single backslash (`\x`, the form `os.Readlink` returns for NT-namespace paths such as `\Device\Mup\...`); other targets must be plain drive paths on an accepted drive.
- The queries that read files (scoop, choco's `lib`) get a guarded probe: plain drive paths on a local drive only.
- Still passing (limits): a reparse point `os.Readlink` cannot read (an app execution alias, a cloud placeholder, a deduplicated file) is not treated as a link; a custom WSL `automount.root` mount; a `subst` drive of a local folder.

### Catalog CI and preflight probe builds

Two build tags, never used by a release (tests fail if a release workflow, the `Makefile` or a release script mentions them):

- `envmgr_catalogci` (`install/catalogci.go`): with `CI=true` in the cleaned environment, `packages install --yes --catalog <index>` is allowed (not with someone else's file, never with `--expect-plan`), with a warning. Nothing at run time can turn it on.
- `envmgr_preflightprobe` (`manager/preflight_probe.go`): every preflight counts as proven. The container jobs that proved apt, dnf and pacman ran this build; now that those are proven in every build it differs from the normal build only by its warning (every plan warns that it is a test build).

`scripts/ci/packages/build-binaries.sh <out> [goos goarch]` builds `envmgr` (normal), `envmgr-probe` (`envmgr_preflightprobe`) and `envmgr-catalogci` (both tags), CGO off, default linux/amd64.

### CI and container checks

`.github/workflows/packages.yml` (separate from `ci.yml`; on `workflow_dispatch`, a weekly schedule, and pushes or pull requests that touch the packages, proc, platform or secrets code, the scripts or the workflow) runs the scripts in `scripts/ci/packages/`:

| Job | Where | Checks |
|---|---|---|
| `guard` | ubuntu, windows, macos | shell syntax; `guard-test.sh`: the scripts refuse outside a throwaway machine and write nothing |
| `containers` | new docker containers (images pinned by digest in `images.sh`) | `apt-debian`, `apt-ubuntu`, `dnf`, `pacman`, `nix`: I1-I5, I6 (apt), I7 (dnf, pacman); `sudo-allowed`, `sudo-password`; `gopass-debian`, `gopass-ubuntu` (gopass never installed and no install command in a container without package lists: exit 1 with git failed, or 3 when the image has git) |
| `gopass-containers` | containers with Go mounted | `gopass-dnf`, `gopass-pacman`, `gopass-nix`: `secrets install --yes --via <m> --no-gpg`, `gopass --version` 1.17.0 or newer, then the sandboxed real-gopass test against that binary |
| `runners` | GitHub-hosted runners | `brew`, `gopass-brew` (macOS); `brew-linux`, `flatpak` (user scope, I1-I2; Ubuntu); `choco`, `scoop`, `winget` (allowed to fail: a GAP when winget is missing), `gopass-choco`, `gopass-scoop` (Windows) |
| `sweep` | containers and macOS | weekly (or on dispatch with `sweep`): every built-in entry per manager with `envmgr-catalogci` |

Assertions (plan section 1.1): I1 `install --yes` exits 0 and each binary runs with `--version`; I2 a second run starts no install; I3 one good and one bad id: exit 1; I4 something installed beforehand is `present` at its version; I5 `--plan` and `--print` change nothing; I6 apt: an id with `.` that would match many packages installs nothing; I7 dnf, pacman: a group and a provides-only name install nothing. I6 and I7 use the probe build. Results per assertion (PASS, FAIL, GAP, NOTE) and the raw query outputs (`verify/`) are uploaded per job; they are meant to settle the [verify] items of the manager package.

**What has run.** On 2026-11-30 the GitHub workflow passed on pull request 7 (commit `02cdc37`, run 46401071628): the three `guard` jobs and all 21 install jobs (`apt-debian`, `apt-ubuntu`, `dnf`, `pacman`, `nix`, `sudo-allowed`, `sudo-password`, `gopass-debian`, `gopass-ubuntu`, `gopass-dnf`, `gopass-pacman`, `gopass-nix`, `gopass-brew`, `gopass-choco`, `gopass-scoop`, `brew`, `brew-linux`, `flatpak`, `choco`, `scoop`, `winget`), with no FAIL or GAP line in any job's `assertions.txt`. The `sweep` job did not run (weekly or by hand), so no catalog sweep has run.

| Manager | Version in that run | Where |
|---|---|---|
| apt | 3.0.4 (Debian), 3.2.1 (Ubuntu) | linux/amd64 containers |
| dnf | dnf5 5.4.6.0 (Fedora only) | linux/amd64 container |
| pacman | 7.1.0 | linux/amd64 container |
| nix | 2.36.0 | linux/amd64 container |
| Homebrew | 7.0.15 | macOS arm64 and Linux x86_64 runners |
| flatpak | 1.16.6 | Ubuntu x86_64 runner |
| choco, winget | 2.7.5, v1.11.510 | Windows 10.0.26100 x86_64 runner |
| scoop | the commit pinned by the CI script | same Windows runner |

gopass 1.17.4 or 1.17.5 was installed and passed the sandboxed real-gopass test with dnf, pacman, nix (linux/amd64), Homebrew (macOS arm64), choco and scoop (Windows). `gopass-debian` and `gopass-ubuntu` check only that gopass is not installed with apt.

What that run did not cover: on the `brew`, `choco`, `scoop` and `winget` runners jq was already present (that fixture source was not exercised) and so was unzip (I3's install next to a failure was not exercised); `flatpak` installs one test app (I1-I2 only); the Windows runner is elevated, so installs from a normal terminal never ran.

The first two runs of the workflow found a real defect: current scoop records an installed app in `scoop-manifest.json`, and envmgr looked only for `manifest.json`, so a successful scoop install was reported as failed (fixed in `02cdc37`). Before the workflow, on 2026-11-29, the jobs `apt-debian`, `apt-ubuntu`, `dnf`, `pacman`, `nix`, `sudo-allowed`, `sudo-password` and `gopass-debian` passed in local podman containers (linux/amd64, images pinned in `images.sh`; `.claude/instructions/packages.md`).

Every script that can install anything calls `ci_guard` first (`lib.sh`): it refuses (exit 2, nothing written) unless `ENVMGR_TEST_PACKAGES=1` **and** the machine is a GitHub-hosted runner or a container started by `container.sh`. CI scripts may install sudo, scoop (pinned commit) or flatpak and Flathub; envmgr itself never installs a bucket or repository, and the only manager it installs is nix, through apt (Bootstrap, "Apt" notes below). Local podman runs: `.claude/instructions/packages.md`.

### Safety rules (summary)

- Install only from a terminal command (`packages install`, `secrets install`, and since phase F `packages pending approve`), the wizard and the Secrets tab; never from the tray, the hook or a parent. A parent can only ask (phase F, "Remote package requests"): its agent plans with `PlanOnly` and never starts an installer. `internal/remote` does not depend on the install packages (dependency test).
- Nothing is removed, upgraded or downgraded (argv guard); no manager, bucket, tap, remote or repository is ever added.
- Root commands: fixed executable paths, validated ids after `--`, a fixed environment, no password handling.
- What a package does while it installs (maintainer scripts, installers, choco and scoop scripts, casks) runs with the manager's rights; envmgr cannot restrict it. The preview and the question are the control.
- Install output is the manager's own, on the terminal; envmgr stores no logs. Unelevated children inherit the person's other environment variables (cleaned of the active envmgr profile only).

### Known limits (phase 5)

- **Real installs ran only on throwaway machines.** Every Go test uses fakes (fake runners, fake manager programs, faked probes). Real installs ran in the GitHub workflow (2026-11-30) and in local podman containers (2026-11-29); the dnf result covers Fedora only. The catalog sweep jobs have never run ("What has run", above).
- **apt, dnf and pacman install now.** Their preflights are proven, so a release build installs with them. On Debian and Ubuntu `secrets install` (and the wizard's and the Secrets tab's gopass install) can therefore install git with apt; gopass itself is still never installed with apt. On a machine whose apt package lists are missing, the exact-name check does not find git: git fails (exit 1), nothing is installed. The hint in that message says "run again with --refresh", a flag only `envmgr packages install` has (`secrets install` and `envmgr setup` do not).
- The "not found" texts (`dpkg-query`, `rpm`, `pacman -Si`) and the listing formats (brew, nix JSON layouts, flatpak's column title, winget's table, choco's output) that the queries rely on were exercised only with the images, runners and versions under "What has run". A mismatch with another version makes the answer unknown (nothing runs), not wrong.
- choco: in an elevated terminal Windows PowerShell 5.1 can load a module from the person's `Documents\WindowsPowerShell\Modules` as administrator (above). envmgr only warns, in every choco plan.
- gopass is never installed with apt on Debian-family systems; gnupg is not installed by envmgr (no confirmed catalog id; shown as manual).
- Windows and macOS installs ran only on GitHub-hosted runners (Windows x86_64 with an elevated terminal, macOS arm64). Windows from a normal terminal, Windows arm64 and Intel macOS are untested.
- Links: reparse points `os.Readlink` cannot read, custom WSL mounts and a `subst` of a local folder still pass; rooted `\x` link targets are refused.
- Unattended sudo: `sudo -n -l` runs detached and cannot see a ticket cached for the terminal, so such entries need a person even when sudo would not ask.
- Windows: the temporary folder above an elevated working folder is the person's (they could rename it away before the program starts); state file owners are not checked.
- winget's unzip (`GnuWin32.UnZip`) installs into `C:\Program Files (x86)\GnuWin32\bin` and its installer does not add that folder to `PATH`: envmgr reports it installed and says to open a new terminal, but `unzip` is found only after the folder is added to `PATH` by hand. The CI job adds it (the runner's Git for Windows stopped shipping its own `unzip` in December 2026, which had hidden this).
- The phase 5 manual checklist (plan section 1.2: a real sudo prompt, UAC, winget agreements, scoop as a normal user, the TUI install, Ctrl-C during a real install, WSL, arm64, Intel macOS, flatpak polkit, Gpg4win after a new terminal) has not been run.
- The first release `v1.0.0-beta.1` predates all of this; `v1.0.0-beta.2` is the first with it.

### Tests (phase 5)

All with fakes, in `go test -buildvcs=false ./...`: `internal/proc` (runner contract with a helper process standing in for a program; limits, tree kill, kept-open pipes, `Attach` never killed); `internal/packages/manager` (every query row and exit code, preflight refusals, HRESULTs on 32 and 64 bit, an argv property test, `stderr_real_test.go` with the real runner against the test binary); `internal/packages/install` (a fake host and runner: review rules, approvals, the lock, state files, sudo argv and `sudo -k` on every way out, elevated Windows, choco's environment and warning, quoting, plan id, the catalog CI constant, `realproc_test.go` through the real runner with a stand-in program); `internal/packages/gopassinstall`; `commands/envmgr/packages/installcmd` (flags, exit codes, JSON, signals); `commands/envmgr/secrets/install`; `internal/setup/steps` (`packages*_test.go`, `secrets_install_test.go`); `internal/tui/secrets_screen_install_test.go`; `internal/platform` (`trust_test.go`, `wsl_test.go`, `winlinks*_test.go`, `security_windows_test.go`). Some tests only build with a tag: `-tags envmgr_catalogci` (`install/catalogci_on_test.go`) and `-tags envmgr_preflightprobe` (`manager/preflight_probe_test.go`); `setup/steps/packages_probe_test.go` (the wizard's sudo preview and run) builds in every build now that apt is proven. The engine's "not proven starts no process" test uses the test-only switch `Host.testUnproven` (unexported, honoured only in a test binary). How to run them: `.claude/instructions/packages.md`.

### Service (`internal/packages`)

- `Service{Environ: os.Environ()}` is what the commands build. Every lookup uses `shell.CleanEnviron(Environ)`: the active envmgr profile (perhaps written by a parent machine) cannot choose the managers, `PATH`, the envmgr home, or the `HOME`/`XDG_CONFIG_HOME`/`APPDATA` used to find files.
- The envmgr home is `EnvmgrHome`: `ENVMGR_HOME`, else the user config dir computed like `os.UserConfigDir` but from the cleaned list (a relative `XDG_CONFIG_HOME` is an error).
- Machine detection is `platform.DetectSystem(ctx, cleanedEnv)`: no shell scan (no path from the environment is looked up; its `stat` refuses every call), variables read only from the cleaned list; on Linux only the fixed os-release and kernel files are read. Then `DetectManagers` with the cleaned environment.
- Presence (`binaryPresence`): a package is present when one of its binaries is found on the cleaned `PATH` with `execpath` (absolute entries, regular files, on Windows `.com`/`.exe` only); in WSL nothing under `/mnt/<letter>`; on Windows only plain drive-letter paths (`cleanDrivePath`). Binaries are looked up, never opened or run.
- Dotfiles state (`repo.go`): the registration and applied record are read from the envmgr home; on Windows a home that is not a plain drive path is not read (and no file is located without `--file`). A registration naming a relative folder is an error. `RepoFile` is true when the file (or its resolved path) is inside the registered repository or a recorded dotfiles destination; when anything cannot be read or resolved it is true, with a note saying why (the safe direction for phase 5).
- `Request` also has `Content` (fetched bytes, phase 7), `BuiltinOnly`, `IgnoreFile` and `Via`; wrong combinations match `ErrRequest`. `install --via` sets `Via`; the gopass install sets `BuiltinOnly` and `IgnoreFile`. No command uses `Content` yet.
- Presence (`presence.go`) since phase 5 also judges links before it follows them: in WSL every candidate is resolved link by link (`platform.WSLLinkCheck`) and nothing under a drive mount or `/proc` is touched; on Windows a drive the system reports as remote is refused before anything on it is looked at (`platform.CheckDrive`), and links and junctions on a candidate are read first (`platform.WindowsLinkCheck`).

## Remote package requests (admin panel phase F)

Admin panel phase F, merged through pull request 36, first released in `v1.0.0-beta.12`. A parent may **ask** a child for packages; nothing is installed until a person at the child reads the full review in a terminal and answers yes. Design: `../plans/admin-panel-phase-F.md`; the hub and the panel: `remote.md` ("Remote package requests") and `admin-panel.md` ("Package requests (phase F)"); step by step: `../instructions/remote-package-requests.md`.

What crosses the network toward the child: group names of the child's own package file, or names of the built-in catalog (`pkgid.ValidName`, 1 to 16 groups or 1 to 32 names, no repeats), a request id made by the hub and who asked (`admin` or `token:<name>`). Never a command, manager, package file, catalog, repository file, path or URL. What leaves the child: names, statuses, manager keys, package ids, buckets, the sudo and elevated flags, step counts and the plan id. Never command lines, paths, environments, reasons, notes, the package file's path or hash, or any text the child wrote.

### The flow on the child

1. **The grant.** The person at the child runs `envmgr agent allow packages` (a terminal on stdin and stderr, default no, no `--yes`). It is a child-local allowance like `dotfiles` (`remote.md`, "Who can control whom"): announced to the parent first (`POST /v1/agent/caps`), then recorded in `agent/parent.json`. No invite, hub, panel or token can give it.
2. **The request.** The panel sends `packages.request`. The agent checks the allowance, the role and its limits, runs a check that asks no package manager (`Planner.Check`), stores the record (`planning`) and answers at once. It refuses with a code and stores nothing when the check fails (below).
3. **The plan.** In the background the agent runs the install engine with `install.Options{PlanOnly: true}`: the managers are asked read-only questions only, and the engine wraps whatever runner it resolved so that every `Attach` (an installer start) is refused with `this plan only asks the package managers read-only questions: it starts no installer`. This covers every `PlanOnly` user, `envmgr packages install --plan` and `--print` included. A plan takes no install lock, writes no file in the envmgr home or the person's folders, records no approval or remembered group, and its `Prepared` cannot run. It has 3 minutes. A plan with install steps makes the record `awaiting_approval`; a plan with none decides it at once (`finished` `nothing_to_install`, `finished` `needs_person`, or `failed` `check_failed`).
4. **The approval.** Only `envmgr packages pending approve <id>`, in a terminal on the child, installs anything. It plans again locally, shows the same review `envmgr packages install` shows, and runs only after `y`. The TUI and the tray hand off to it.
5. **The result.** The agent reports each record's current state to the parent (`POST /v1/agent/packages/report`), which the panel and the webhooks show.

The planner (`internal/packages/remoteplan`, wired into the agent by `commands/envmgr/packages_planner.go` through `remote.PackagesPlanner`, so `internal/remote` never imports package code) builds a fresh `packages.Service` from the agent process's environment at each call (cleaned of active profiles). `agent run --home` sets `ENVMGR_HOME`, so plans use that home. `RequestFor` maps a request the same way for the agent and for `pending approve`:

- groups plan from the machine's package file, located as for `envmgr packages install --group`;
- names plan from the built-in catalog only: the package file and any `--catalog` are ignored;
- every other request field stays zero: no file path, content, policy, origin, catalog path, `--via` or `--target`.

### `packages.options` and the request checks

`packages.options` answers the file's groups in file order with their item counts and `needsReview` (someone else's file), and the built-in catalog's id, revision and sorted names. It asks no package manager.

- No package file: `file.found` is false.
- A file that parses but does not plan as a whole (for example two groups that define one package differently) offers each group that plans alone. The file shows `invalid` with no groups only when it does not parse, has an invalid group name, or no group plans alone.
- More than 100 groups, a group of more than 1000 items (`pkgrequest.MaxOptionItems`, the same as `pkgfile.MaxItems`, so every group of a valid file fits) or more than 500 catalog names is refused `plan_too_large`, never cut. The hub checks the same limits.

A request is checked in this order (first match answers):

| Code | When |
| --- | --- |
| (invalid spec) | names or sizes break the rules above |
| `no_package_file` | groups asked, and the machine has no package file |
| `file_invalid` | the file does not parse, or cannot be planned for these groups (conflicting groups asked together included) |
| `unknown_group` | the file has no such group (`pkgfile.ErrUnknownGroup`) |
| `unknown_package` | a name the built-in catalog lacks; the first one in request order is named. `manual` and `blocked` names are not refused: they plan as `needs_person` |
| `needs_review` | the package file is someone else's (decision 9 of the note) |
| `plan_too_large` | more than 500 entries |
| `packages_unavailable` | a names request that fails for another reason |

The agent's own refusals come first: `not_granted` (no allowance in `parent.json` for this binding's credential), `read_only` (a read-only binding; options and cancel are still allowed), `privileged` (the agent runs as root, or elevated on Windows: a plan made there is not the plan a person runs), `request_open` (one open request per machine: `planning`, `awaiting_approval` or `running`), `rate_limited` (20 stored in any 24 hours), `planner_busy` (an earlier plan is still stopping, the allowance or the store is busy for a moment, or the checks did not finish within about 4 s; nothing is stored), and `packages_unavailable` (no planner or store). A request whose id the machine already holds answers its current state and stores nothing.

### The plan summary

Statuses follow the engine's decisions, in plan order:

- `install`: an entry with an install step; it names the step's manager, package id and bucket (scoop only). `sudo` and `elevated` are both true only for installs run through sudo (a non-root Unix machine with sudo).
- `present`: already installed. It names the chosen manager, id and bucket only when that manager's query found it; found by another manager or by a binary on `PATH` (for example `jq` installed with brew on a Debian machine with apt and brew), it names nothing.
- `needs_person`: the engine cannot run it unattended (no manager or source, manual, blocked, choco on a non-elevated Windows terminal, root needed without sudo). It names the chosen source when the plan had one, so a choco item names `choco`.
- `failed`: it could not be checked or decided. `skipped`: the engine skipped it.
- `manual`, `blocked` and `unknown` never appear.

Plan errors make the record `failed`: `plan_failed` (`the machine could not make the plan`: an engine error, an empty or malformed plan id, a plan made as root or in an elevated Windows terminal, anything the summary cannot describe exactly), `plan_too_large` (over 500 items, 1000 steps or a 256-byte string), `needs_review` (the file became someone else's after the check), `plan_timeout`, `plan_interrupted` (a `planning` record found when the agent starts).

On Windows the agent runs non-elevated, so the engine decides every choco entry `needs_person`; a remote request never installs with choco. The way out is `envmgr packages install` in an elevated terminal on that machine (decision 36).

**The plan id.** With the same machine state, the agent's plan id equals the one the attended plan of `pending approve` makes for the same request. It changes when a package became present, a manager appeared or went, the package file changed (a comment included), or `PATH` differs so a binary is found elsewhere (the agent under a scheduled task may see another `PATH` than a terminal). The approval then ends `plan_changed` and runs nothing.

### `envmgr packages pending`

```
envmgr packages pending [--json]
envmgr packages pending show <id>
envmgr packages pending approve <id> [--pause]
envmgr packages pending reject <id>
```

- Only the list and its `--json` go to stdout. `show`, `approve` and `reject` write to stderr; the installers' own output stays on the terminal as in `packages install`.
- The list runs the store sweep first (expiry, binding check, run-lock probe), so expired, binding-changed and stopped requests are stored and drop out. Columns: id (8 hex), state, requested by, received, expires, asks for. `--json` is `{"version":1,"requests":[{id, state, packageGroups, packageNames, requestedBy, receivedAt, expiresAt, planId, planAcknowledged}]}`, without the parent's label. Text from the parent (`requestedBy`, the parent label) is escaped with `prompt.Printable`.
- An id is the full id or a unique prefix of 8 or more hex characters, any case. An ambiguous or malformed prefix exits 2, an unknown one 1.
- `show <id>` prints the record and the plan summary the agent stored, and ends with `Note: the full review, with every command, is shown by envmgr packages pending approve <id> before it asks.`
- `reject <id>` needs a terminal, asks `Reject this request?` (default no) and refuses a running or ended request. Yes makes it `rejected`.

`pending approve <id>`, in order:

1. It needs a terminal on stdin and stderr, else `... run this yourself in a terminal on this machine; nothing was changed` (exit 2).
2. It is refused as root, under sudo (`SUDO_USER`) or in an elevated Windows terminal, before anything is planned (exit 2). Unix: `run this as yourself in a normal terminal, not as root or with sudo; envmgr asks for sudo itself where a step needs it`. Windows: `run this in a normal (not elevated) terminal. Package requests never run as administrator, so choco items, which need it, are left for you: run envmgr packages install in an elevated terminal for them`. The request still waits.
3. It takes the run lock (`agent/package-run.lock`), retried for 2 s (a sweep probes it for an instant); another approval gives `another approval is running on this machine`.
4. Under the store lock, after the sweep: the record must be `awaiting_approval` and not expired, the binding the same, the `packages` allowance present, and the parent must have received the plan (`the parent has not received this plan yet, so it cannot be approved: the agent (envmgr agent run) sends it while it is connected`).
5. It plans again locally (the attended `Host.Prepare`, which takes the engine's install lock and applies the review rules of `packages install`).
6. A different plan id ends `plan_changed`: nothing runs, the local plan is printed with `the plan changed since the parent's request; nothing was run. To install it yourself: envmgr packages install --group a --group b` (or `envmgr packages install x y`), exit 1.
7. A header: `Package request from parent <label>, requested by <who> at <time>, according to the parent: <groups or packages>.` and `Nothing runs unless you answer yes here.`; then exactly the `packages install` preview.
8. Typed-ahead input is discarded, then `Install these now?` (default no).
9. On yes, the checks of step 4 run again under the store lock (a cancel, an expiry, `agent deny packages` or a `join --force` during the question wins, and nothing runs), the record becomes `running`, and only the shown steps run, as in `packages install` (sudo asks in this terminal on Unix; nothing elevates on Windows).
10. The result is stored (`finished`, or `finished` `needs_person`, or `failed` `install_failed` or `interrupted`) and the summary printed: `Recorded: <text>. The parent sees it when the agent reports.`

Answers and exit codes: `y` installs; `n` rejects (exit 0); `q` or end of input leave the request waiting (exit 1); Ctrl-C at the question leaves it waiting (130); Ctrl-C during the run ends `failed` `interrupted` (130). After a run the exit code is the report's: 0 finished, 1 an install failed, 3 finished but something needs you, 130 interrupted. Refusals before anything runs exit 2 and leave the request as it was (except what the sweep closed meanwhile). `approve` never records a package-file approval and never remembers groups, so a remote request never widens a later run. Its only flag is `--pause`.

`--pause` (for the console the tray opens) prints the outcome or the error, then `Press Enter to close this window.` and waits, after any outcome, a mistyped line included (an unknown flag, a missing id, an extra argument); main does not print the error again and the exit code is kept. On a line that does not parse, `--pause` counts wherever it stands (before or after the bad flag, or as `--pause=true`), but not after `--`; the last `--pause` on the line wins. `--help` and `-h` print help on stdout and never wait. A missing or extra argument exits 2 (`accepts 1 arg(s), received N (see envmgr packages pending approve --help)`), like an unknown flag. Flag completion is off for `pending approve` (its line is parsed by envmgr itself).

### The request store (`internal/pkgrequest`)

- `<agent dir>/package-requests.json` (`<ENVMGR_HOME>/agent/`, beside `parent.json`): `{"version": 1, "requests": [...]}`, oldest first, 0600 on Unix, written atomically through a temporary `.package-requests.json-*.tmp` in the same folder and only when its content changed. A write also removes leftover temporary files of that name. A missing agent folder is an empty store; the folder is made (0700) only when a record is first written.
- Locks, never removed: `package-requests.lock` (every read-modify-write; retried for 2 s, then `another envmgr is changing the package requests on this machine; try again` and nothing written) and `package-run.lock` (held by `pending approve` from step 3 to the end). The binding lock and the store lock are never held together, and the store lock never waits for the run lock.
- Every write runs the sweep first: expiry at exactly `expiresAt` (`receivedAt` plus 24 hours; a running record never expires); `binding_changed` for a waiting record of another binding, or for every waiting record when there is no binding; and, only when a record is `running`, one non-blocking try of the run lock: a free lock makes it `failed` `stopped_unknown` (the approving terminal was closed without a result). Reads (`pending show`, the TUI, the tray) never sweep or write.
- The binding id is the first 16 hex digits of the SHA-256 of the binding credential, read from `parent.json` on every call; `allow` and `deny` do not change it, `join --force` does. A `parent.json` that cannot be read or is malformed fails every store write with nothing written, and open requests stay open (they are not cancelled as `binding_changed`): `this machine's parent binding (parent.json in the agent folder) cannot be read`, or `... is malformed; run envmgr agent leave and join again`.
- Retention: every open record, plus final records that ended at most 30 days ago, newest 50.
- Strict: a version above 1 is refused (`this request store was written by a newer envmgr`); unknown keys, trailing data, a missing version, a record that breaks a rule or a repeated id give `this machine's package request store is damaged; remove package-requests.json from the agent folder to start over`, with the record index and the rule. Nothing reads or changes such a file; removing it loses the requests on the machine.
- Every write is checked: only legal state moves, a higher `rev` when the reported content changes, fixed fields never change (binding id, spec, requester, received and expiry times, the plan, the approval time), a final record changes only its report marks, and `reportRefused` never goes back. An expiry or a cancel that lands while the person reads the question wins.

### Taking it back

- `envmgr agent allow packages`, when the allowance was gone, first cancels any request a failed `deny` left waiting (`cancelLeftovers`), and refuses to go on when the store cannot be changed: a denied request never becomes approvable again. With the allowance still there it touches nothing.
- `envmgr agent deny packages` removes the allowance first, then cancels every `planning` or `awaiting_approval` request (`grant_removed`) and prints `Cancelled N waiting package request(s) (grant_removed).` or `No package request was waiting on this machine.`. A running install is not stopped: a note says Ctrl-C in its terminal stops it. If the requests cannot be cancelled, the error comes after the removal stands (`the packages allowance was removed, but the waiting package requests could not be cancelled (...)`); none can be approved without the allowance. Against a parent that revoked this machine (401) the error names both the revocation and that text.
- The panel's grant removal, the agent's narrowing reconcile and a revocation cancel the same way. On the parent the panel's grant removal also ends the held drafts: it first closes the ones the lazy rules close anyway (a gone token's draft `token_revoked`, a draft held 24 hours `expired`, records of an earlier enrollment dropped), which it neither counts nor audits, then cancels the rest `grant_removed` (`admin-panel.md`, "Package requests (phase F)"). `agent leave` cancels the waiting requests (`left`) after it removed `parent.json` (a busy binding lock removes and cancels nothing).
- An `allow` against a phase E parent (400 on the caps route) says `the parent runs an older envmgr; update it first` and records nothing.

### Dependency rules (tests)

`internal/remote` does not depend on `internal/packages` (`TestRemoteDoesNotDependOnPackages`); `internal/tui`, `internal/tray` and `internal/pkgrequest` cannot reach `installcmd`, `remoteplan` or the engine, and `commands/envmgr/tui` imports neither `installcmd` nor `remoteplan` directly (`TestTrayHookAndParentCannotReachTheInstaller`). `remoteplan`'s source holds no `.Run(`, `RecordApproval(`, unattended flags or `proc.OS()`. A test in `commands/envmgr` that starts an agent calls `useFakePackagesPlanner(t)`; `remoteplan`'s tests are the reference fakes (a recording runner whose `Attach` fails the test, isolated folders, a Windows fake environment without `PATH`).

### Known limits (phase F)

- Nothing was run against a real package manager: every test uses fakes. No person has approved a request on a real machine, in a real Windows console from the tray, or through the TUI hand-off.
- choco items of a remote request always end `needs_person` (decision 36).
- An agent whose environment differs from the person's terminal (a scheduled task's `PATH`) plans differently, so the approval ends `plan_changed`; install locally with the hint it prints.
- On a platform where `internal/filelock` does not lock, the run-lock probe always finds the lock free; envmgr does not ship there.
- A `join --force` between the store's binding read and its lock makes that one sweep use the old binding id; the next write corrects it. Nothing installs either way.

## Strict YAML (`strictyaml.Parse`)

Every hand-written file (catalog source, retired list, package file) goes through it. It is stricter than plan section 4.1. Refused, each with an error naming the line (and the key where there is one):

- Encoding: UTF-16 or UTF-32 (a UTF-16 BOM, or any NUL byte), with how to re-save as UTF-8; invalid UTF-8. A UTF-8 BOM is allowed.
- Characters anywhere, comments included: tabs; a carriage return not followed by a line feed; control characters, U+0085, U+2028, U+2029, a BOM inside the text, and bidi controls (U+061C, U+200E, U+200F, U+202A-U+202E, U+2066-U+2069). The same characters, line feeds and tabs are refused in decoded values (as double-quote escapes could write them).
- Documents: an empty file, a file of only comments, a second document (also an empty one after `---`).
- Anchors, aliases, merge keys (`<<`), explicit tags (also `!`, `!!str`) and `%YAML`/`%TAG` directives, anywhere, keys included.
- Duplicate keys at any level; keys that are not strings (null, numbers, booleans, dates, lists, mappings).
- Block text (`|`, `>`), and any key or value, quoted or not, that continues on the next line: every key and value fits on one line.
- More than 32 levels of nesting or more than 50 000 values (defaults); more bytes than the caller allows (256 KiB for hand-written files, 64 KiB for public ones).

Type rules: a string value written unquoted that YAML reads as something else (`1.0`, `true`, `null`, `2026-01-01`) is an error that says to quote it; integers are plain decimal digits in a range. Comments are found by the package's own scan, which also accounts for every byte outside values, so a tag, anchor or directive the library does not report is still refused; `Document.Comments` lists every comment (used by `CheckPublishable`). A panic in the library becomes an error.

Unknown keys are errors with a "did you mean" for near matches and "a newer envmgr may support it".

## Catalog source files (`catalog.ParseSourceFile`, `ParseRetired`, `Validate`, `Build`)

One file per package, `packages/<name>.yaml`; the file name must be exactly `<name>.yaml` (lower-case `.yaml`, not `.yml`, no folder) and equal the `name` key.

```yaml
schema: 1                                    # required, only 1
name: bat                                    # required
description: cat with syntax highlighting    # required, at most 200 characters
homepage: https://github.com/sharkdp/bat     # required
repository: https://github.com/sharkdp/bat   # optional
binaries: [bat]                              # may be empty: no binary check
sources:                                     # manager key: one source, or a list (first match wins)
  apt: {id: bat, binaries: [batcat]}
  dnf: {id: bat, when: {minVersion: {fedora: "1"}}}
  scoop: {id: bat, bucket: main}             # bucket required: main or extras
manual:                                      # optional; shown, never run
  - when: {distro: [example]}
    note: See the project's installation page.   # required, at most 500 characters
    url: https://github.com/sharkdp/bat#installation
```

- Source keys: `id` (required), `bucket` (scoop only), `binaries`, `when` (`os`, `arch`, `distro`, `minVersion`; an empty `when` is an error), `requires` (no token is known, so any token is an error), `sharedWith`. Manual keys: `when`, `note`, `url`. Any other key is an error.
- Ids pass `pkgid.CheckID` and the deny list; the reserved keys `zypper`, `apk` and `release` are refused. A package needs at least one source or one manual entry. Empty lists and empty `repository`/`url` values are errors (remove the key instead).
- The schema is checked first, so a file of a newer schema says so instead of naming its new keys.
- `ParseRetired` reads `schema: 1` and `retired: [{name, reason}]` (both keys required, `retired: []` for none; each name once, a reason of at most 500 characters).
- `Validate(dir fs.FS, retired)` checks a folder: only regular `<name>.yaml` files (a link, folder or other file is an error), 1 to 20 000 of them, each at most 256 KiB, each passing `ParseSourceFile`; then the whole-catalog rules of plan 4.3: Windows device names (`con`, `nul`, `com1`... before the first `.`), lookalike names (equal without `.`, `_`, `-`), retired names (also folded), one id per package (manager, bucket, id; case-folded for winget, scoop and choco) unless both sources list each other in `sharedWith` (one-sided, unknown, self and unused names are errors). It reports every problem, files by name first.
- `Build(dir, meta, retired)` validates, then writes the index: JSON with sorted keys, indented by one space, ending in a line break, no carriage return. It is deterministic: `meta.Generated` and `meta.Commit` are written as given (no clock, no git). `meta.ID` must be a valid name, `Revision` 1 to 999999999999999999, `Generated` non-zero, `Commit` empty or 7-64 lower-case hex digits. It then reads its own output with `ParseIndex` and fails unless that gives exactly the validated packages with no warning (`sharedWith` is not in an index).

## Built-in catalog (`catalog.Builtin`)

Data: `internal/packages/catalog/builtin/packages/*.yaml` (31 packages) and `builtin/retired.yaml` (empty). Only the generated `builtin/index.json` is embedded, and `Builtin()` reads it through `ParseIndex` (the path a downloaded index will take), refuses any warning, and returns a new copy on each call (it panics if the embedded index is invalid, which `TestBuiltinIndexUpToDate` rules out). Fixed meta in `builtin.go`: catalog `envmgr-builtin`, revision 1, generated `2026-11-29T00:00:00Z`, no commit.

Regenerate the index after changing the data (how-to: `.claude/instructions/add-catalog-package.md`):

```
go test -buildvcs=false ./internal/packages/catalog -run TestBuiltinIndexUpToDate -update
```

`TestBuiltinIndexUpToDate` fails while the committed index is stale (a CRLF checkout is tolerated).

Packages: git, curl, wget, jq, ripgrep, fd, bat, fzf, eza, zoxide, direnv, starship, neovim, tmux, zellij, zsh, unzip, lazygit, nushell, gh, age, gopass, uv, go, node, yazi, sops, helm, btop, firefox, gnupg.

Content rules (pinned by tests in `builtin_test.go` and `builtin_plan_test.go`):

- Ids come only from the package-mapping spike's `truth` (`.claude/tools/spikes/package-mapping/packages.json`), each found in the manager's own index. No CI job has checked them since (`catalog-verify` is not built). apt ids were measured on Debian 13 (trixie) and Ubuntu 26.04 (resolute) only; dnf ids on Fedora only.
- No flatpak source (none confirmed); one `brew-cask` source (firefox).
- **Every dnf source is limited to Fedora** (`when: {minVersion: {fedora: "1"}}`), which matches `ID=fedora` with a numeric `VERSION_ID` only. RHEL-family systems (which list `fedora` in `ID_LIKE`), Fedora derivatives with their own `ID` (such as Nobara), and a Fedora without `VERSION_ID` or with a non-numeric one get no dnf install from the built-in catalog; the plan points them to nix or brew, and the reason says the catalog has no dnf entry for this machine (`its dnf entries are limited by distro version`). A test checks RHEL 9 and Rocky 9 plan no dnf command; Nobara and a Fedora without `VERSION_ID` follow from the matching code and are not tested. Owner's decision (2026-11-29): keep this limit; dnf names are not added for other systems unless they are checked there first.
- **gnupg has no source**, only a manual note (`binaries: [gpg]`, URL `https://gnupg.org`, which was not taken from the spike): the spike did not measure GnuPG. Phase 5's `secrets install` needs gnupg, so it has nothing to install it with yet.
- gopass: no apt source (the deny list also refuses `apt: gopass`); a manual note for `os: [linux], distro: [debian, ubuntu]` with `https://www.gopass.pw/docs/setup`; dnf for Fedora only.
- Renamed binaries: apt bat looks for `batcat`; apt fd (`fd-find`) for `fdfind`, then `fd`; Debian firefox (`firefox-esr`) for `firefox-esr`, then `firefox`. `fdfind` and the firefox-esr binary names are not confirmed by the spike.
- firefox on apt: `firefox` for `distro: [ubuntu]` (Ubuntu's is a transitional package that installs the snap), `firefox-esr` for `distro: [debian]`.
- node: each manager's default or LTS id (winget `OpenJS.NodeJS.LTS`); wget on Fedora is `wget2-wget`.
- Gaps (no source on that manager): apt for gopass, helm, nushell, sops, uv, yazi, zellij; dnf for sops, starship, yazi, zellij; winget, scoop and choco for tmux and zsh; choco for btop; brew for firefox (it is a cask). gnupg has none at all.
- python, dotnet, kubectl and docker are left out (plan section 5).

## Package file (`pkgfile`)

`.envmgr.packages.yaml`. This example parses under `Private` (checked):

```yaml
version: 1                     # required; a higher version says to update envmgr
description: my workstation    # optional, at most 200 characters
prefer:                        # optional, per OS: manager keys, native (Linux only), release (no effect)
  linux:   [native, nix, flatpak]
  darwin:  [brew]
  windows: [winget, scoop, choco]
groups:                        # required, at least one
  base: [git, ripgrep, neovim]
  dev:
    - go
    - node: {os: [linux, darwin]}
  desktop:
    - firefox: {via: flatpak}
  work:
    - my-tool: {apt: my-tool-pkg, binaries: [mytool]}    # Private only
    - other:   {scoop: {id: other, bucket: my-bucket}}   # Private only; scoop needs a bucket
```

- Top-level keys: `version`, `description`, `prefer`, `groups`, `origin`. `releases` is reserved (an error in version 1). An item is a name, or a mapping with one key (the name) whose value is a mapping of options: `os`, `arch`, `distro` (non-empty lists), `via` (a manager key; `via: release` is an error), `binaries`, and manager keys (an id, or `{id, bucket}`). `version` on an item says version pinning is not supported. Names follow `pkgid.ValidName`; mapped ids pass `CheckID` and the deny list.
- Limits: 100 groups, 1000 items, 256 KiB (`Private`) or 64 KiB (`Public`, and any file with `origin`).
- `Parse(data, policy)`: only `Private` is private; the zero value and any other value are `Public`. Under `Public` a mapping or `binaries` is an error (naming `envmgr packages adopt` when the cause is the file's `origin`). `File.Effective` is the policy that applied.

### Trust and `origin`

```yaml
version: 1
origin: {ref: "hub:ana/work", ownerId: 123}
groups:
  base: [git, ripgrep]
```

- A file with `origin` is read under the `Public` rules whatever the caller says; nothing in a file raises trust.
- `origin` must be a flow mapping on one line; `ref` is required, in quotes, display text of at most 200 characters, not blank and not starting or ending with a space; `ownerId` is optional, a positive integer.
- `CheckPublishable(data)` lists every reason a file cannot be published: it must parse under `Public`, have no `origin`, no comment anywhere (the lines are listed, at most 10), at most 64 KiB, 50 groups and 500 items.
- `Adopt(data)` returns the file without its `origin` line and every other byte unchanged (BOM, CRLF, comments, a missing final line break). The file must be valid apart from what `origin` forbids (a copy with an added mapping can be adopted). The line may hold only the entry and a comment; another key on the line, or a file written as one flow mapping, is refused (remove the line by hand). The result is checked: it parses as `Private`, has no `origin` and means the same. A file without `origin` gives `ErrNothingToAdopt`. Showing the file and asking a person is the command's job (`envmgr packages adopt`, "Commands" above).

### Location (`Locate`, `Read`)

`Locate(explicit, dotfilesDir, home)` looks only at file information, never content:

- `explicit` (`--file`): must exist; origin `path`.
- else `<dotfilesDir>/.envmgr.packages.yaml` (origin `dotfiles`), else `<home>/.envmgr.packages.yaml` (origin `home`). When both exist the dotfiles one is used and `Location.Ignored` names the other; when the dotfiles folder is the envmgr home, the file counts once.
- A file that is given or found but unusable (a folder, a link that leads nowhere, not a regular file, cannot be looked up) is an error, never a reason to try the next location.
- A registered dotfiles folder that is missing or not a folder is an error (its file would win, so falling back to the home file could plan something else). A repository without a package file is normal. A missing envmgr home is normal; one that is not a folder is an error.
- None found: an error matching `ErrNoFile` listing the paths looked at; the command can offer `StarterExample`.
- Windows: a path with a device name element (`NUL`, `CON`, `COM1`, `CONIN$`, with any extension, also the superscript `COM¹`-`LPT³`), a device or NT path (`\\.\...`, `\\?\...`, `\??\...`; `\\?\C:\...` and `\\.\C:\...` are read as `C:\...`), or a `:` after the drive (a stream or device) is refused before it is looked up. Links and junctions are read top down with `Lstat` and `Readlink` (at most 63), so a path leading to a device is never opened. A network (UNC) path is used only when given explicitly: a default location on a share, or reached through a link to one, is an error that says to pass `--file`. Outside Windows none of this applies (devices are refused by type).
- `Read(location)` checks the path again, refuses anything but a regular file before and after opening it (on Unix opened with `O_NONBLOCK`), refuses a file that changed identity in between, and reads at most 256 KiB. It does not parse.
- Error text is safe for a terminal: paths with invisible characters are quoted, and the OS error is shown without the raw path it repeats.

## Security rules

### Detection (`platform.DetectManagers`)

- **No process, no write.** It never starts a manager (not even for its version). Files are opened without blocking and their type is checked on the open file (a FIFO or device is never read); at most 64 KiB per file and 256 directory entries.
- **Clean environment.** The environment is cleaned of the active envmgr profile first (`shell.CleanEnviron`), so a profile cannot choose which manager runs. The package service also describes the machine with `platform.DetectSystem` on that cleaned list (no shell scan); the setup wizard still uses `platform.Detect`.
- **Native managers only at fixed paths.** apt (`/usr/bin/apt-get`), dnf (`/usr/bin/dnf`) and pacman (`/usr/bin/pacman`) run as root, so `PATH` is never searched for them, and they count only when the distribution family matches (`ID` or `ID_LIKE`: debian/ubuntu, fedora/rhel/centos, arch). Not usable, with the reason: NixOS (nix only), unknown distribution (no os-release), an immutable system (`/run/ostree-booted`), SteamOS pacman. zypper and apk are reported as found but not usable.
- **Bootstrap: nix first, with apt (decision 8 changed 2026-12-11).** `packages plan`, `packages install` and the setup wizard (`Request.Bootstrap`) may add two apt entries, `nix-bin` and `nix-setup-systemd`, ahead of the rest when a package would use nix, nix is not installed and apt is usable (Debian and Ubuntu family). They are ordinary entries (source `bootstrap`): shown, asked, run as root or through sudo like any apt install, never from a parent (a package request from a parent leaves `Bootstrap` off in `remoteplan.RequestFor`, also at its approval), the tray or the hook, and `--yes` approves them like any other step. nix is then listed as "installed first" (`ManagerInfo.Pending`, path `/usr/bin/nix`); packages through it are not asked about before it exists, and a failed bootstrap makes their presence check fail so nothing runs. Nothing is downloaded: no installer script, no pinned hash. `secrets install` and `gopassinstall` do not bootstrap. brew is never bootstrapped (its installer is a downloaded script, and it cannot run as root). nix programs live in `~/.nix-profile/bin`: add it to `PATH` (not done by envmgr).
- **No Homebrew as root.** brew refuses to run as root, so with root rights it is reported as not usable (linux and darwin). Inside a Docker or Podman container (`/.dockerenv`, `/run/.containerenv`) brew itself allows root, and so does envmgr. An LXC container is not one of these.
- **choco only at `C:\ProgramData\chocolatey\bin\choco.exe`.** choco needs an elevated terminal, and a user can set `ChocolateyInstall`, `ProgramData` and `PATH`, so none of them is used. A choco found elsewhere is reported as not usable (`envmgr runs choco elevated and only from ...`). Since phase 5 the fixed path is also judged by `platform.CheckChoco` (owners and access lists, "Install" above) before choco is reported usable.
- **Others:** known locations first, then `PATH` (absolute entries only; on Windows only `.com`/`.exe`, never a `.cmd` or `.bat`). winget: its app execution alias at the fixed path under `LOCALAPPDATA` (the one exception to "regular files only"), else `winget.exe` on `PATH`. scoop: only its own `scoop.ps1` under `SCOOP` or `%USERPROFILE%\scoop` (never the shims); its buckets are the folders in `buckets` with valid names. flatpak: usable only with a `flathub` remote already configured (user installation first, then system); envmgr never adds one.
- **Paths judged before they are touched.** In WSL nothing under a Windows drive mount (`/mnt/<letter>`, after cleaning the path) or `/proc` is looked at, from `PATH` or from a variable such as `HOME`, and a manager program is resolved link by link first, so a link into a drive mount is refused (`platform.WSLLinkCheck`); a custom `automount.root` is not handled. On Windows a drive the system reports as remote is refused before anything on it is looked at (`platform.CheckDrive`). On Windows only plain drive-letter paths (`X:\...`) are looked at: no UNC or device path (no network share is contacted), no quote, wildcard, stream, `.`/`..` element or reserved device name. A `SCOOP`, `USERPROFILE` or `LOCALAPPDATA` that is not such a path is not used, and the reason says so. Links and junctions on the way are judged by their target (`platform.WindowsLinkCheck`): a target that starts with a single backslash is refused, because `os.Readlink` returns NT-namespace targets such as `\Device\Mup\server\share\x.exe` or `\DosDevices\UNC\...` unchanged and they cannot be told from a path from the drive root without the raw reparse data.
- **Custom install folders are not used.** A manager installed somewhere other than the known locations counts only if found on `PATH` (and never for apt, dnf, pacman or choco).
- Text from the environment is shown quoted when it is not clean.

### Index parsing (`catalog.ParseIndex`)

A catalog index is untrusted input. Whatever `ParseIndex` returns has passed `pkgid.CheckID`, the deny list, `CheckText` and the URL rule, so it is safe to print and to put on a command line.

- Rejected as a whole: over 8 MiB, not valid UTF-8, not one JSON object with nothing after it, a duplicate key anywhere, nesting deeper than 64, an unpaired surrogate escape, a missing or unknown schema, a bad catalog id or revision, no packages, more than 20 000 packages.
- Skipped with a warning: an invalid package; every variant of a manager when one variant is invalid or denied (first match wins, so a partial list could pick another variant); an invalid manual entry; all packages whose names are lookalikes (equal without `.`, `_`, `-`). Unknown fields are ignored; an unknown manager key or `requires` token is recorded in `NeedsNewer`.
- URLs: https only, no user info, no port, an ASCII DNS name of two or more labels (no IP literal, punycode or localhost). They are only shown.
- It never panics (fuzz tested).

### Hand-written files (source files, package files)

- Strict YAML as above; every value is checked with the same rules as the index reader (ids, deny list, buckets, binaries, display text, URLs), and errors quote file text, so a message is safe for a terminal.
- A catalog source may name only scoop buckets `main` and `extras` and no `requires` token. A package file under `Public` may name only catalog names, with no mapping and no `binaries`.
- Binary names are only looked for, never run.

### Command lines (`manager`)

- Every check is run again in the driver (id, deny list, bucket, the bucket must be added, no `requires` token), whatever the reader checked. Input errors match `ErrUnsafe` (the planner refuses the whole plan); "cannot be built here" matches `ErrUnavailable` (the entry is blocked).
- An id is exactly one argument; the id patterns make a leading `-` impossible, and `--` comes before it where the manager supports it. brew ids refuse `/` (no tap); nix ids get `nixpkgs#` from envmgr.
- apt, dnf, pacman and choco use their fixed path only, whatever detection or the caller reported; apt, dnf and pacman get no extra environment.
- Windows: the program is always an `.exe`, never `cmd.exe` or a batch file. scoop runs as `%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe -NoProfile [-NonInteractive] -File <scoop.ps1> install <bucket>/<id>`; the execution policy is never overridden.
- Flag modes (`manager.Mode`; `Unattended` with `Ask` is refused):

| Mode | Adds |
|---|---|
| default | apt `-y`, flatpak `-y`, brew `HOMEBREW_NO_ASK=1` |
| `Unattended` | winget `--silent --disable-interactivity`, scoop `-NonInteractive`, flatpak `--noninteractive` |
| `Ask` | removes every yes flag, `HOMEBREW_NO_ASK` included |
| `AcceptAgreements` | winget `--accept-package-agreements --accept-source-agreements`, choco `-y` (it also accepts licences; never with `Ask`) |
| `AcceptRepoKeys` | dnf `-y`, pacman `--noconfirm` (they may also accept a repository signing key; never with `Ask`) |

  Without the accept mode an unattended dnf, pacman or choco command gets a note saying it is not run unattended (attended dnf and pacman: a note that the manager asks its own questions). choco always gets `needs an elevated (administrator) terminal`, winget `Windows may ask for administrator permission`. Other fixed parts: apt `--no-remove`, pacman `-S --needed` (never `-Sy`), dnf never `--allowerasing`, winget `--exact --source winget --no-upgrade`, brew `HOMEBREW_NO_INSTALL_UPGRADE=1` and `HOMEBREW_NO_INSTALL_CLEANUP=1`, flatpak always `flathub`.

### Planner (`plan.Build`)

- Pure: it reads no file, starts no process, reads no clock or environment (enforced by the import test). The same `Input` always gives the same `Plan`.
- Anything suspect in the input refuses the whole plan (`ErrInvalidInput`): invalid or denied ids, a mapping or binaries list in someone else's (`Public`) file, an unknown `prefer` token, a catalog scoop bucket other than `main` or `extras`.
- Only managers listed in `Input.Managers` are used. A file is `Private` only when explicitly so and without an `origin` key; any other value is `Public`. `NeedsReview` is true for a `Public` file or a `--catalog` index.
- When a usable manager has catalog entries for a package but none matches this machine, the reason says so first and names the kinds of condition that failed: `the catalog has no dnf entry for this machine (its dnf entries are limited by distro version)`. It claims nothing more (not that the manager lacks the package).
- `Plan.ID` is a sha256 over a length-prefixed encoding of every action with its entry name; an action that cannot be encoded gives `""`, which never matches a stored id.
- Renderers print text from a catalog, a file or the machine only when it is safe for a terminal, else Go-quoted; the JSON output escapes unsafe characters as `\uXXXX`.

## Not built

- `packages install` from a downloaded catalog (phase 6), hub setups (phase 7), release downloads (phase 8); zypper, apk, AUR, doas.
- The CI jobs `catalog-verify` and `plan-real`: the built-in ids are confirmed only by the spike. (`packages.yml` holds the install checks instead.)
- `status`, `add`, `remove`, `import` (phase 4 plan, section 11); uninstall, upgrade, version pins.

## Settled before phase 5 ran anything (2026-11-29)

The list "to settle before phase 5 runs anything" was settled by the owner (phase 5 plan, section 0). As built:

| # | Question | As built |
|---|---|---|
| S1 | A standard user may create choco's fixed path | `platform.CheckChoco` (above), in detection and before each choco command |
| S2 | WSL links into a drive mount, `/proc/<pid>/root` | resolved link by link and refused (`WSLLinkCheck`) |
| S3 | Windows mapped and `subst` drives | a drive the system reports as remote (or a UNC `subst`) is refused in detection and presence; a `subst` of a local folder passes (limit) |
| S4 | winget and scoop also run elevated | the elevated-terminal rule and `--allow-elevated` |
| S5 | apt reads some ids as patterns or actions | the exact-name preflight (proven by the container jobs on 2026-11-29, I6); ids ending in `-` or `+` refused |
| S6 | `Plan.ID` is not an approval | `Prepared.ID` covers every step; approvals record the resolved entries |
| S7 | `plan.Build` does not check managers against the OS | it refuses (`ErrInvalidInput`) a manager the OS cannot have |
| S8 | `platform.Detect` could block on a FIFO | its os-release read is non-blocking and type checked (`readLimited`) |
| S9 | gnupg has no catalog source | `secrets install` shows it as manual |
| S10 | apt ids measured on newer bases only | the preflight fails an unknown id with the `--refresh` hint |

## Still open

Detection and planner:

- Windows paths with forward slashes, doubled backslashes or `.` elements (in `PATH`, `SCOOP`, `USERPROFILE`, `LOCALAPPDATA`) are refused, and for a `PATH` entry the message only says the manager was not found.
- On Linux an invisible character in `HOME` or `PATH` can give a manager path the drivers refuse, which makes `plan.Build` refuse the whole plan.
- Some invisible characters (for example U+00A0, U+3000, U+034F) are still shown unquoted in detection messages; in detection the superscript device names (`COM¹`, `LPT¹`) are not treated as reserved (`pkgfile` does treat them as reserved).
- The real probe opens a file before checking its type, so a device with side effects on open would be opened (from reading the code).
- `pkgfile.Locate` still takes a mapped drive letter as a plain drive path (only detection and presence ask the system about the drive).
- The native-family table (apt, dnf, pacman and their families) is written twice, in `platform/managers.go` and `plan/build.go`.

Built-in catalog:

- apt ids were measured on Debian 13 and Ubuntu 26.04 only, but the catalog plans them on older bases too (for example lazygit and starship on Mint 22 or Pop!_OS 24.04, Ubuntu 24.04 based): unverified there.
- Ubuntu's apt `firefox` is a transitional package that installs the snap.
- The binary names `fdfind` (apt fd) and `firefox-esr`/`firefox` (Debian firefox) are not confirmed.
- gnupg has no confirmed id, so `secrets install` (phase 5) cannot install it from the catalog.

YAML and package files:

- Display text rules refuse Unicode Cc, Cf, Zl, Zp and Co, but invisible letters and marks outside them pass: U+3164 (Hangul filler), U+FE0F (a variation selector), combining marks.
- A syntax error found by the YAML library names the line where the construct it was reading starts, which can be one line above the bad one.
- The `:` after the drive refusal repeats the path in its message (`package file C:\a:b: C:\a:b has a ':' ...`).
- Windows link and junction handling in `pkgfile` is unit tested with faked links; one real junction was read by a tester by hand, no other real link case was run.
- macOS was not tested for any of this.

Commands and service:

- On Windows, `catalog build -o <catalog dir>:stream` or `-o retired.yaml:stream` is not refused up front; the write then fails with exit 1 ("The parameter is incorrect") and nothing is created.
- `catalog build -o NUL` gives a confusing error (exit 1).
- `check --public` on a file that has an `origin` line and also an invalid mapping id reports only the "not allowed ... run envmgr packages adopt" reason, not the invalid id or unknown names (the public parse stops at its first error and the best-effort read fails too).
- A repeated `--target` or `--revision` (any single-value flag) silently takes the last value.
- Left on purpose: hard links are not detected for the repository-file decision or by `adopt` (`adopt` replaces the file, so a hard link to it is cut; it keeps the permission bits but not the owner); explicit UNC or device paths given to `--catalog`, `--retired` and `-o` are used as given.
- On Windows the presence check now asks the system about each drive and reads links first (phase 5), but a `subst` drive of a local folder and a reparse point `os.Readlink` cannot read still pass.
- The "starts no process" test checks direct imports only; the command package depends on `os/exec` through `internal/dotfiles`.
- No signal wiring: Ctrl-C ends the process the default way (adopt writes only in its final rename, so an interrupted adopt changes nothing).
- The setup wizard's `platform.Detect` shell scan still accepts `\\` paths from the environment (only the package service uses `DetectSystem`).
- The Windows path guards (`cleanDrivePath`, device names), the managers' install URLs and the native-manager table are written again in `internal/packages` (`presence.go`, `target.go`), besides `internal/platform` and `plan/build.go`.
- Not tested: typed-ahead discard and adopt in a real console, real symbolic links on Windows, macOS.
