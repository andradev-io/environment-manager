# Packages (libraries only, no command yet)

Groundwork for installing packages with the machine's own package managers (phase 4 plan, `.claude/plans/phase-4-package-plan.md`; install is phase 5). **There is no user command**: no `envmgr packages`, no wizard step (`--step packages` is refused, `setup.md`), and nothing here is called by a command. Nothing ever runs a package manager: the code only decides which manager would run and builds its command line.

The half that needs YAML is not built: adding a YAML library needs the owner's approval to download it (`go.mod` has none). See "Not built".

## What exists

| Package | What it holds |
|---|---|
| `internal/packages/pkgid` | Leaf (imports nothing from envmgr). Manager keys (`apt`, `dnf`, `pacman`, `brew`, `brew-cask`, `winget`, `scoop`, `choco`, `nix`, `flatpak`; `zypper`, `apk` and `release` are reserved, refused with a reason), `CheckID` per manager, the deny list (`Denied`), `CheckBucket`, `CheckBinary`, `ValidName` (catalog and group names), `CheckText` (display text) |
| `internal/packages/catalog` | Catalog types (`Package`, `Source`, `When`, `Manual`, `Catalog`), `ParseIndex` (reader of a built JSON index), `Search`, and the checks of plan sections 4.1-4.3 (`check.go`, `rules.go`) written to be shared with the YAML reader later |
| `internal/packages/pkgfile` | Package file types (`File`, `Group`, `Item`, `Mapping`, `Policy` with `Public` as the zero value, `Origin`, `Location`), `Hash` (sha256 after dropping a UTF-8 BOM and turning CRLF into LF) and `File.Select` (items to plan, deduplicated; the same name with different options is an error) |
| `internal/packages/manager` | One driver per manager that builds the install `Command` (`Path`, `Args`, `Env`, `Elevate`, `Notes`) from a detected manager and a source. Builds only |
| `internal/packages/plan` | `Build`, the pure planner (statuses `install`, `present`, `manual`, `blocked`, `skipped`, `unknown`), `Plan.ID`, `Action.Canonical`, and the text and JSON renderers |
| `internal/platform` (`managers*.go`) | `DetectManagers(machine, env, probe)`: which managers this machine has and why one is not usable, with the official install URL when installing it is the fix. Reads files only, through a `Probe` (`OSProbe` for the real machine; tests describe any OS from any OS) |
| `internal/execpath` | Executable lookup and `NAME=value` helpers, moved out of `internal/secrets/environ.go`; used by gopass lookup and by `DetectManagers` |

Tests: table and fuzz tests for `pkgid` and the index reader, golden command lines per manager (`manager/testdata/*.golden.json`), golden plans per machine (`plan/testdata/plans/*`: Ubuntu, Debian, Fedora, Silverblue, Arch, SteamOS, NixOS, macOS, Windows variants, WSL, Termux, FreeBSD and more), and import tests that fail when `manager` or `plan` imports `os`, `os/exec`, `syscall`, `time` or a network package (`plan` also not `execpath` or `path/filepath`), or calls `platform.Detect`, `DetectManagers` or `OSProbe`.

## Security rules

### Detection (`platform.DetectManagers`)

- **No process, no write.** It never starts a manager (not even for its version). Files are opened without blocking and their type is checked on the open file (a FIFO or device is never read); at most 64 KiB per file and 256 directory entries.
- **Clean environment.** The environment is cleaned of the active envmgr profile first (`shell.CleanEnviron`), so a profile cannot choose which manager runs.
- **Native managers only at fixed paths.** apt (`/usr/bin/apt-get`), dnf (`/usr/bin/dnf`) and pacman (`/usr/bin/pacman`) run as root, so `PATH` is never searched for them, and they count only when the distribution family matches (`ID` or `ID_LIKE`: debian/ubuntu, fedora/rhel/centos, arch). Not usable, with the reason: NixOS (nix only), unknown distribution (no os-release), an immutable system (`/run/ostree-booted`), SteamOS pacman. zypper and apk are reported as found but not usable.
- **choco only at `C:\ProgramData\chocolatey\bin\choco.exe`.** choco needs an elevated terminal, and a user can set `ChocolateyInstall`, `ProgramData` and `PATH`, so none of them is used. A choco found elsewhere is reported as not usable (`envmgr runs choco elevated and only from ...`).
- **Others:** known locations first, then `PATH` (absolute entries only; on Windows only `.com`/`.exe`, never a `.cmd` or `.bat`). winget: its app execution alias at the fixed path under `LOCALAPPDATA` (the one exception to "regular files only"), else `winget.exe` on `PATH`. scoop: only its own `scoop.ps1` under `SCOOP` or `%USERPROFILE%\scoop` (never the shims); its buckets are the folders in `buckets` with valid names. flatpak: usable only with a `flathub` remote already configured (user installation first, then system); envmgr never adds one.
- **Paths judged before they are touched.** In WSL nothing under a Windows drive mount (`/mnt/<letter>`, after cleaning the path) is looked at, from `PATH` or from a variable such as `HOME`; a custom `automount.root` is not handled. On Windows only plain drive-letter paths (`X:\...`) are looked at: no UNC or device path (no network share is contacted), no quote, wildcard, stream, `.`/`..` element or reserved device name. A `SCOOP`, `USERPROFILE` or `LOCALAPPDATA` that is not such a path is not used, and the reason says so.
- **Custom install folders are not used.** A manager installed somewhere other than the known locations counts only if found on `PATH` (and never for apt, dnf, pacman or choco).
- Text from the environment is shown quoted when it is not clean.

### Index parsing (`catalog.ParseIndex`)

A catalog index is untrusted input. Whatever `ParseIndex` returns has passed `pkgid.CheckID`, the deny list, `CheckText` and the URL rule, so it is safe to print and to put on a command line.

- Rejected as a whole: over 8 MiB, not valid UTF-8, not one JSON object with nothing after it, a duplicate key anywhere, nesting deeper than 64, an unpaired surrogate escape, a missing or unknown schema, a bad catalog id or revision, no packages, more than 20 000 packages.
- Skipped with a warning: an invalid package; every variant of a manager when one variant is invalid or denied (first match wins, so a partial list could pick another variant); an invalid manual entry; all packages whose names are lookalikes (equal without `.`, `_`, `-`). Unknown fields are ignored; an unknown manager key or `requires` token is recorded in `NeedsNewer`.
- URLs: https only, no user info, no port, an ASCII DNS name of two or more labels (no IP literal, punycode or localhost). They are only shown.
- It never panics (fuzz tested).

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
- `Plan.ID` is a sha256 over a length-prefixed encoding of every action with its entry name; an action that cannot be encoded gives `""`, which never matches a stored id.
- Renderers print text from a catalog, a file or the machine only when it is safe for a terminal, else Go-quoted; the JSON output escapes unsafe characters as `\uXXXX`.

## Not built

- The YAML half: catalog source files (`ParseSourceFile`, `ParseRetired`, `Validate`, `Build`), the built-in catalog (`Builtin`), package file parsing (`pkgfile.Parse`, `CheckPublishable`, `Adopt`, `Locate`).
- `internal/packages` (`Request`, `Service`, no `service.go`), the commands (`packages plan|search|check|catalog|adopt`), presence checks beyond the `Presence` interface, and everything of phase 5 (running commands, queries, exit codes, the wizard step).

## To settle before phase 5 runs anything

- choco's folder permissions are not checked. On the one machine looked at, `Users` may create folders in `C:\ProgramData`, so when choco is absent a standard user can create the fixed path and detection reports their program as usable.
- The WSL drive-mount skip is judged on the path text only: a symbolic link that points into `/mnt/<letter>` is followed, and `/proc/self/root/mnt/<letter>` or `/proc/1/root/...` is not recognised.
- On Windows a mapped or `subst` drive letter passes as a plain drive path, so a network share behind it can be contacted (from reading the code; not tested).
- Windows paths with forward slashes, doubled backslashes or `.` elements (in `PATH`, `SCOOP`, `USERPROFILE`, `LOCALAPPDATA`) are refused, and for a `PATH` entry the message only says the manager was not found.
- On Linux an invisible character in `HOME` or `PATH` can give a manager path the drivers refuse, which makes `plan.Build` refuse the whole plan.
- Some invisible characters (for example U+00A0, U+3000, U+034F) are still shown unquoted in detection messages; the superscript device names (`COM¹`, `LPT¹`) are not treated as reserved.
- The real probe opens a file before checking its type, so a device with side effects on open would be opened (from reading the code).
- winget and scoop are not marked as elevated, but they would also run elevated if envmgr itself runs in an elevated terminal.
- apt may treat an id containing `.` or `+` as a pattern when no package has that exact name (not verified by running apt).
- apt ids ending in `+`, such as `g++`, are refused (`+` is an apt-get action suffix).
- `Plan.ID` covers the actions only, not privilege, trust (`NeedsReview`) or the base environment the commands would run in, so a matching id is not by itself an approval.
- `plan.Build` does not check the managers in its input against the machine's OS, so a manager listed for another OS could be chosen. `DetectManagers` never lists one, so only simulated input reaches this.
- `platform.Detect`'s os-release read opens the file normally, so it can still block on a FIFO (`DetectManagers`' own reads cannot).
- The native-family table (apt, dnf, pacman and their families) is written twice, in `platform/managers.go` and `plan/build.go`.
