# Packages (plan, search, check, adopt; nothing is installed)

Groundwork for installing packages with the machine's own package managers (phase 4 plan, `.claude/plans/phase-4-package-plan.md`; install is phase 5, not built). The `envmgr packages` commands (`plan`, `search`, `check`, `adopt`, and the hidden `catalog validate|build`) only read files and report; see "Commands" below. **Nothing ever runs a package manager**: the code only decides which manager would run and builds its command line for display. There is no wizard step (`--step packages` is refused, `setup.md`). Built on the branch, not released.

YAML is read with `go.yaml.in/yaml/v3` v3.0.6 (the owner approved the dependency), and only through `internal/packages/catalog/strictyaml`: no other package imports the library (import tests enforce it for `strictyaml` and `catalog`).

## What exists

| Package | What it holds |
|---|---|
| `internal/packages/pkgid` | Leaf (imports nothing from envmgr). Manager keys (`apt`, `dnf`, `pacman`, `brew`, `brew-cask`, `winget`, `scoop`, `choco`, `nix`, `flatpak`; `zypper`, `apk` and `release` are reserved, refused with a reason), `CheckID` per manager, the deny list (`Denied`), `CheckBucket`, `CheckBinary`, `ValidName` (catalog and group names), `CheckText` (display text) |
| `internal/packages/catalog/strictyaml` | The strict YAML reader for hand-written files (`Parse`, `Document`, `Node` accessors, `Error` with line and key, `UnknownKey` with "did you mean", `Suggest`, `Quote`). Imports only the standard library and the YAML library; callers never see a `yaml.Node` |
| `internal/packages/catalog` | Catalog types (`Package`, `Source`, `When`, `Manual`, `Catalog`, `Meta`, `Retired`, `Warning`), `ParseIndex` (reader of a built JSON index), `Search`, the shared checks of plan sections 4.1-4.3 (`check.go`, `rules.go`), `ParseSourceFile`, `ParseRetired`, `Validate` and `Build` (source files to index), and `Builtin` (the embedded built-in catalog). Reads no clock, starts no process, opens no connection; `Validate` and `Build` read only the `fs.FS` they are given |
| `internal/packages/pkgfile` | Package file types (`File`, `Group`, `Item`, `Mapping`, `Policy` with `Public` as the zero value, `FileOrigin`, `Origin`, `Location`), `Parse`, `CheckPublishable`, `Adopt`, `Locate`, `Read`, `Hash` (sha256 after dropping a UTF-8 BOM and turning CRLF into LF), `File.Select` (items to plan, deduplicated; the same name with different options is an error), `StarterExample` |
| `internal/packages/manager` | One driver per manager that builds the install `Command` (`Path`, `Args`, `Env`, `Elevate`, `Notes`) from a detected manager and a source. Builds only |
| `internal/packages/plan` | `Build`, the pure planner (statuses `install`, `present`, `manual`, `blocked`, `skipped`, `unknown`), `Plan.ID`, `Action.Canonical`, and the text and JSON renderers |
| `internal/platform` (`managers*.go`) | `DetectManagers(machine, env, probe)`: which managers this machine has and why one is not usable, with the official install URL when installing it is the fix. Reads files only, through a `Probe` (`OSProbe` for the real machine; tests describe any OS from any OS) |
| `internal/execpath` | Executable lookup and `NAME=value` helpers, moved out of `internal/secrets/environ.go`; used by gopass lookup and by `DetectManagers` |
| `internal/packages` | The service the commands call (`service.go`: `Request`, `Service`, `Result`, `PlanDetailed`, `Plan`, `Catalog`; `check.go`: `CheckRequest`, `CheckReport`, `Check`, `Suggest`; `adopt.go`: `PrepareAdopt`, `Adoption.Commit`, `ErrChanged`), binary presence (`presence.go`), `--target` parsing and simulated managers (`target.go`), the envmgr home from the cleaned environment (`home.go`, `EnvmgrHome`), the dotfiles state and the repository-file decision (`repo.go`), `ReadArgFile` for `--catalog`/`--retired` (`readfile.go`), `Safe` and OS error text (`text.go`). Writes nothing except `Adoption.Commit` |
| `commands/envmgr/packages` | The `envmgr packages` commands (below) |
| `internal/platform` (`platform.go`) | `DetectSystem(ctx, env)`: `Detect` without the shell scan, reading variables only from `env` |
| `internal/prompt` (`discard.go`) | `Reader.DiscardTypedAhead`: throws away what was typed before a question (bytes the reader kept, the tty queue or Windows console input buffer); `ErrStaleInput` when that fails or an earlier read is still waiting. Used by `adopt` |

Tests: table and fuzz tests for `pkgid`, `strictyaml`, the index reader, `ParseSourceFile` and `pkgfile.Parse`; tests that pin what the YAML library does (`strictyaml/library_test.go`); golden command lines per manager (`manager/testdata/*.golden.json`); golden plans per machine (`plan/testdata/plans/*`: Ubuntu, Debian, Fedora, Silverblue, Arch, SteamOS, NixOS, macOS, Windows variants, WSL, Termux, FreeBSD and more); the built-in catalog planned on every machine fixture (`catalog/builtin_plan_test.go`); and import tests that fail when `manager` or `plan` imports `os`, `os/exec`, `syscall`, `time` or a network package (`plan` also not `execpath` or `path/filepath`), or calls `platform.Detect`, `DetectManagers` or `OSProbe`, and when `catalog` imports `os`, `os/exec`, `syscall` or `net` or reads the clock. `internal/packages/imports_test.go` fails when a file of `internal/packages` or `commands/envmgr/packages` imports `os/exec`, `syscall` (except `open_unix.go`, for `O_NONBLOCK`), a network package other than `net/url`, `plugin` or `unsafe`, or mentions a process start; it checks direct imports only (the command package reaches `os/exec` through `internal/dotfiles`). The same file checks that the remote packages do not depend on `internal/packages` or the commands. Command tests cover exit codes, output, `--target`, `--json`, check and search, adopt with a faked terminal, answers and typed-ahead input, that the read-only commands write nothing, and `catalog build` determinism and refusals (a real junction on Windows).

## Commands (`envmgr packages`)

Reports go to stdout; warnings (`warning: ...`), the adopt review and its question go to stderr. No command prints shell code. Exit codes for every subcommand: **0** done, **1** an invalid file or catalog, an unknown group or package name, problems found, **2** refused before doing anything (bad flags or arguments, an empty value such as `--file ""`, adopt without a terminal). Every flag error of a `packages` command exits 2 (`SetFlagErrorFunc`); required flags are checked by hand for the same reason. Every error text passes `prompt.Printable` or `Safe`. Ctrl-C ends the process the usual way (no signal handling of its own). A bare `envmgr packages` prints help.

| Command | What it does |
|---|---|
| `plan [name...] [--group g]... [--file f] [--catalog index.json] [--target os/arch[:distro[:version]]] [--managers a,b] [--json]` | Plans what this machine would install and how. No names and no `--group`: every group. Names need no package file; when a file is found, a name is looked up in it first. Exit 1 also when any entry is `unknown` (after the plan is printed). `--json` prints `plan.RenderJSON` (notes go to stderr). |
| `search <text>` | Searches the **built-in** catalog only (no `--catalog`) by name, binary or description, ignoring case; one line per hit with the managers it has sources for (`manual` when only manual notes). Exit 0 also when nothing matches; 2 for text over 200 characters or not valid UTF-8. |
| `check [--file f] [--public] [--catalog index.json]` | Validates the package file. Without `--public` it is read as `Private` (an `origin` line still lowers it) and names neither in the catalog nor mapped by the file are listed as unknown. With `--public`: `CheckPublishable`'s reasons plus one problem per mapping, `binaries` list and non-catalog name. Exit 1 when anything is listed, or when there is no file (with the starter example). |
| `adopt [--file f]` | Removes the `origin` line after a person read the file and said yes (below). |
| `catalog validate <dir> [--retired file]` (hidden) | `catalog.Validate` on a folder; prints `<dir>: valid (N packages).` |
| `catalog build <dir> -o index.json --id <id> --revision <n> --generated <RFC 3339> [--commit <sha>] [--retired file]` (hidden) | `catalog.Build`, written atomically (temporary file in the same folder, mode 0644, renamed). Reads no clock and no git. `-o`, `--id`, `--revision`, `--generated` are required (exit 2 without them); `--id` must be a valid name, `--revision` 1 or more, `--commit` 7-64 lower-case hex. |

`plan` details:

- `--file` is a path the person typed: read as `Private` with origin `path` (its `origin` line, if any, still makes it `Public`). Without `--file` the file is located (`pkgfile.Locate`) and trusted as `Private`.
- Names only, no file found: the catalog alone. Names only, but a file is found that cannot be used: an error (the file might map the names to other ids).
- `--target` simulates a machine (`ParseTarget`): OS `linux`, `darwin` or `windows`; arch `amd64`, `arm64`, `386`, `arm`, `riscv64`; distro and version for linux only (lower-case os-release values, 1-32 characters; known distros get their usual `ID_LIKE`). Nothing is detected or present. `--managers` (only with `--target`, else exit 2) lists its managers; default the distro's native manager on linux (an unknown distro needs `--managers`), brew and brew-cask on darwin, winget on windows. A manager the OS cannot have, a reserved one, or another family's native manager is refused (exit 2).
- The header gets the service's notes (an ignored default file, why the file counts as a dotfiles repository file).
- "present" means a binary was found on `PATH`; no package manager is asked.

`adopt`:

- Refused (exit 2, nothing read) unless stdin and stderr are terminals. No `--yes`: a flag error on `adopt` says so.
- `Service.PrepareAdopt` refuses: a file without `origin` (prints the reason, exit 0: "nothing to adopt"), a file that is a link (symbolic link, junction or other reparse point: name the file it leads to with `--file`) or not a regular file, a read-only file, an invalid file or one `pkgfile.Adopt` refuses (exit 1).
- The review (stderr) shows the origin `ref` and owner id, the exact line removed, the machine and managers, `prefer`, and every group and item (also those that do not apply here, with their filters, mappings and binaries) with what it would do here: manager, id, the command (`sudo` shown where it would elevate), environment and notes. It plans the file as it will be after adopting (`Private`, built-in catalog), one group at a time. Comment lines are counted, not shown. If anything cannot be shown, nothing is adopted.
- Typed-ahead input is thrown away right before the question (`DiscardTypedAhead`; a note says so when something was discarded). If that fails (`ErrStaleInput`) the question is not asked: exit 2, nothing changed.
- The answer defaults to no; end of input or quit is no. No: "Not adopted; nothing was changed.", exit 0.
- Yes: `Adoption.Commit` checks the file is still the same regular file with the same bytes, writes a temporary file next to it with the same permission bits, checks again, then renames it over the file. A change in between gives `ErrChanged` (exit 1, nothing written). Only the permission bits are kept, not ownership. Adopting installs and approves nothing.

`catalog build -o` refuses (exit 2, before anything is written): a folder; a path that is or lies inside the catalog folder or is the retired list, judged on the given and resolved paths (links and junctions followed, case ignored on Windows and macOS); an existing file that is the retired list or one of the catalog's source files under another name (`os.SameFile`, so hard links count here). A missing catalog folder is exit 1. A `--retired` (and `--catalog` for `plan`/`check`) file is read with `ReadArgFile`: a regular file after following links, type checked before and after opening (Unix `O_NONBLOCK`), identity unchanged, at most 256 KiB (retired) or the index limit (8 MiB).

### Service (`internal/packages`)

- `Service{Environ: os.Environ()}` is what the commands build. Every lookup uses `shell.CleanEnviron(Environ)`: the active envmgr profile (perhaps written by a parent machine) cannot choose the managers, `PATH`, the envmgr home, or the `HOME`/`XDG_CONFIG_HOME`/`APPDATA` used to find files.
- The envmgr home is `EnvmgrHome`: `ENVMGR_HOME`, else the user config dir computed like `os.UserConfigDir` but from the cleaned list (a relative `XDG_CONFIG_HOME` is an error).
- Machine detection is `platform.DetectSystem(ctx, cleanedEnv)`: no shell scan (no path from the environment is looked up; its `stat` refuses every call), variables read only from the cleaned list; on Linux only the fixed os-release and kernel files are read. Then `DetectManagers` with the cleaned environment.
- Presence (`binaryPresence`): a package is present when one of its binaries is found on the cleaned `PATH` with `execpath` (absolute entries, regular files, on Windows `.com`/`.exe` only); in WSL nothing under `/mnt/<letter>`; on Windows only plain drive-letter paths (`cleanDrivePath`). Binaries are looked up, never opened or run.
- Dotfiles state (`repo.go`): the registration and applied record are read from the envmgr home; on Windows a home that is not a plain drive path is not read (and no file is located without `--file`). A registration naming a relative folder is an error. `RepoFile` is true when the file (or its resolved path) is inside the registered repository or a recorded dotfiles destination; when anything cannot be read or resolved it is true, with a note saying why (the safe direction for phase 5).
- `Request` also has `Content` (fetched bytes, phase 7), `BuiltinOnly`, `IgnoreFile` and `Via` (phase 5 `secrets install`); wrong combinations match `ErrRequest`. No command uses them yet.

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
- **choco only at `C:\ProgramData\chocolatey\bin\choco.exe`.** choco needs an elevated terminal, and a user can set `ChocolateyInstall`, `ProgramData` and `PATH`, so none of them is used. A choco found elsewhere is reported as not usable (`envmgr runs choco elevated and only from ...`).
- **Others:** known locations first, then `PATH` (absolute entries only; on Windows only `.com`/`.exe`, never a `.cmd` or `.bat`). winget: its app execution alias at the fixed path under `LOCALAPPDATA` (the one exception to "regular files only"), else `winget.exe` on `PATH`. scoop: only its own `scoop.ps1` under `SCOOP` or `%USERPROFILE%\scoop` (never the shims); its buckets are the folders in `buckets` with valid names. flatpak: usable only with a `flathub` remote already configured (user installation first, then system); envmgr never adds one.
- **Paths judged before they are touched.** In WSL nothing under a Windows drive mount (`/mnt/<letter>`, after cleaning the path) is looked at, from `PATH` or from a variable such as `HOME`; a custom `automount.root` is not handled. On Windows only plain drive-letter paths (`X:\...`) are looked at: no UNC or device path (no network share is contacted), no quote, wildcard, stream, `.`/`..` element or reserved device name. A `SCOOP`, `USERPROFILE` or `LOCALAPPDATA` that is not such a path is not used, and the reason says so. Links and junctions on the way are judged by their target (`platform.WindowsLinkCheck`): a target that starts with a single backslash is refused, because `os.Readlink` returns NT-namespace targets such as `\Device\Mup\server\share\x.exe` or `\DosDevices\UNC\...` unchanged and they cannot be told from a path from the drive root without the raw reparse data.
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

- Presence beyond "a binary was found on `PATH`" (no manager query), and everything of phase 5 (`packages install`, running commands, its exit codes, the wizard step, `secrets install`). No command uses `Request.Content`, `BuiltinOnly`, `IgnoreFile` or `Via` yet.
- The CI jobs `catalog-verify` and `plan-real` (`.github/workflows/packages.yml`): the built-in ids are confirmed only by the spike.
- `status`, `add`, `remove`, `import` (phase 4 plan, section 11).

## To settle before phase 5 runs anything

Detection and planner:

- choco's folder permissions are not checked. On the one machine looked at, `Users` may create folders in `C:\ProgramData`, so when choco is absent a standard user can create the fixed path and detection reports their program as usable.
- The WSL drive-mount skip is judged on the path text only: a symbolic link that points into `/mnt/<letter>` is followed, and `/proc/self/root/mnt/<letter>` or `/proc/1/root/...` is not recognised.
- On Windows a mapped or `subst` drive letter passes as a plain drive path, in detection and in `pkgfile.Locate`, so a network share behind it can be contacted (from reading the code; not tested).
- Windows paths with forward slashes, doubled backslashes or `.` elements (in `PATH`, `SCOOP`, `USERPROFILE`, `LOCALAPPDATA`) are refused, and for a `PATH` entry the message only says the manager was not found.
- On Linux an invisible character in `HOME` or `PATH` can give a manager path the drivers refuse, which makes `plan.Build` refuse the whole plan.
- Some invisible characters (for example U+00A0, U+3000, U+034F) are still shown unquoted in detection messages; in detection the superscript device names (`COM¹`, `LPT¹`) are not treated as reserved (`pkgfile` does treat them as reserved).
- The real probe opens a file before checking its type, so a device with side effects on open would be opened (from reading the code).
- winget and scoop are not marked as elevated, but they would also run elevated if envmgr itself runs in an elevated terminal.
- apt may treat an id containing `.` or `+` as a pattern when no package has that exact name (not verified by running apt).
- apt ids ending in `+`, such as `g++`, are refused (`+` is an apt-get action suffix).
- `Plan.ID` covers the actions only, not privilege, trust (`NeedsReview`) or the base environment the commands would run in, so a matching id is not by itself an approval.
- `plan.Build` does not check the managers in its input against the machine's OS, so a manager listed for another OS could be chosen. `DetectManagers` never lists one, so only simulated input reaches this.
- `platform.Detect`'s os-release read opens the file normally, so it can still block on a FIFO (`DetectManagers`' own reads cannot).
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
- On Windows the presence check judges `PATH` entries on their text: a `PATH` folder that is a link to a share, or on a mapped drive, is still looked up.
- The "starts no process" test checks direct imports only; the command package depends on `os/exec` through `internal/dotfiles`.
- No signal wiring: Ctrl-C ends the process the default way (adopt writes only in its final rename, so an interrupted adopt changes nothing).
- The setup wizard's `platform.Detect` shell scan still accepts `\\` paths from the environment (only the package service uses `DetectSystem`).
- The Windows path guards (`cleanDrivePath`, device names), the managers' install URLs and the native-manager table are written again in `internal/packages` (`presence.go`, `target.go`), besides `internal/platform` and `plan/build.go`.
- Not tested: typed-ahead discard and adopt in a real console, real symbolic links on Windows, macOS.
