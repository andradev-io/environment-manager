# Plan: phase 5, `packages install`, wizard Packages step, gopass install

Status: **built, not verified** (2026-11-29). Work packages A to I are merged into `main` (pull request 7, 2026-11-30; not released; `v1.0.0-beta.1` predates it). What exists: `.claude/docs/packages.md` ("Install"), `secrets.md`, `setup.md`, `tui.md`; how-to: `.claude/instructions/packages.md`. **Done-when (section 1) is not met**: of the section 1.1 jobs only the local container ones ran (2026-11-29, podman, linux/amd64: `apt-debian`, `apt-ubuntu`, `dnf` on Fedora only, `pacman`, `nix`, `sudo-allowed`, `sudo-password` and `gopass-debian` passed, which proved the apt, dnf and pacman preflights, now `true`); the GitHub workflow, the real-gopass jobs, the catalog sweep and the brew, flatpak, choco, scoop and winget jobs never ran, Windows and macOS installs are untested, and the section 1.2 manual checklist is not run. Deviations from this plan: section 11. Written 2026-11-28. Parent plan: `roadmap-setup-packages-secrets.md` sections 2, 3 and 6. Needs phase 4 (`phase-4-package-plan.md`: formats, planner, argv, security rules; not repeated here). This plan needs phase 3 (`internal/setup`, `internal/prompt`, `internal/exitcode`, `internal/platform`) and phase 2 (`secretcheck`, the Secrets tab, `internal/tui/exec.go`).

Marks: **[decided]** confirmed by the owner: in the roadmap only the three bullets of section 5 (gopass first with other providers later; envmgr only reads secrets; a parent gets no access to secret references) · **[roadmap]** written in the roadmap, which marks it proposed or leaves it open, so not confirmed; followed here as a working constraint · **[proposed]** recommended here · **[verify]** not checked. No package manager was run for this plan. Unmarked design is [proposed].

## 0. Approval and settled safety questions (2026-11-29)

**Approved for building:** the whole phase (all work packages), with real installs verified in **local containers** (podman in WSL). No image or package is downloaded before the owner approves the list of names, sources and sizes. Open questions 1-13 in section 10 are answered by roadmap decisions 8, 11, 12 and 17-22 (accepted recommendations); question 6 is decision 12, question 7 decision 8, question 12 decision 11.

**The list "To settle before phase 5 runs anything" (`.claude/docs/packages.md`)** is settled as follows. "Refused" means the manager or entry is not usable or not run, with a reason.

| # | Question | Settlement | Package |
|---|---|---|---|
| S1 | A standard user may create choco's fixed path | choco is usable only when `C:\ProgramData\chocolatey`, its `bin` folder and `choco.exe` are owned by Administrators, SYSTEM or TrustedInstaller **and** no other principal may write, add, delete, rename or change permissions or owner on any of them (an inherit-only CREATOR OWNER entry is ignored). Anything that cannot be read or understood: refused. The engine checks again before it runs choco | S, C |
| S2 | WSL: a link into a Windows drive mount | a manager program is resolved (links followed) before it is judged; one that resolves under `/mnt/<letter>` or through `/proc/<pid or self>/root` is refused | S |
| S3 | Windows mapped or `subst` drives | a drive the system reports as remote is refused before any file on it is looked at, in detection and presence. `subst` drives stay a documented limit | S |
| S4 | winget and scoop also run elevated in an elevated terminal | the elevated-terminal rule of 3.5 | C |
| S5 | apt reads some ids as patterns or actions | the exact-name preflight of 3.4; the apt driver also refuses an id ending in `-` or `+` (apt-get reads them as remove and install suffixes) | B |
| S6 | `Plan.ID` is not an approval | `Prepared.ID` and the approval record (2, 3.1) | C |
| S7 | `plan.Build` does not check managers against the OS | it refuses (`ErrInvalidInput`) a manager the machine's OS cannot have | B |
| S8 | `platform.Detect` can block on a FIFO | its os-release read uses the non-blocking, type-checked read | S |
| S9 | gnupg has no catalog source | `secrets install` shows gnupg as manual until a confirmed id exists; nothing is guessed | E |
| S10 | apt ids measured on newer bases only | the preflight: an id the system does not have fails with the `--refresh` hint and installs nothing | B |

## 1. Goal and done-when

**Done when [roadmap, phase table]:** installs are verified in CI/containers.

**Smallest useful version** [proposed]: `packages install` run by a person, for the drivers whose preflight and install CI has proven. Can follow later: `--yes` and approvals, `--expect-plan`, remembered groups, the wizard step, `secrets install` and the tab action. Two things ship together or not at all: `--yes` (and `--expect-plan`) with the review and approval rules of section 2; until approvals exist, an unreviewed run refuses every repository file. Never left out: the preview and confirmation, preflights, the third-party and `--catalog` rules, `sudo -k`, the elevated-terminal rule, no remote install.

### 1.1 Assertions every install job runs

Fixture file: `jq`, `ripgrep`, `fd`, `bat` (differing ids and binary names).

| # | Assertion |
|---|---|
| I1 | `install --yes` (plus the flags below the table) exits 0; the CI script then runs each binary with `--version` (`batcat`, `fdfind` where the catalog says so) |
| I2 | A second run exits 0 and starts **no** install command (checked with `--json` report and the manager's log or package list) |
| I3 | A file with one good and one non-existent id: the good one is installed, the bad one is `failed`, exit 1 |
| I4 | Something installed beforehand without envmgr is `present` and left at its version |
| I5 | `--print` and `--plan` change nothing (package list before equals after) |
| I6 | apt only: a mapping to a non-existent id containing `.` that would regex-match many packages installs nothing (section 3.4) |
| I7 | dnf and pacman: the preflight refuses a group name and a name that only "provides" resolves, and nothing is installed. The driver is not usable until this passes (3.4) |

The flags the jobs need besides `--yes`: `--accept-repo-keys` for dnf and pacman, `--allow-elevated` on the elevated Windows runners, `--accept-agreements` for choco and winget. The fixture file is passed with `--file` from outside any registered dotfiles repository, so no approval applies. These jobs use the built-in catalog and the normal binary.

| Job | Environment | Proves |
|---|---|---|
| apt | `debian:trixie` and `ubuntu:26.04` containers, as root, with `--refresh` | I1-I6 |
| dnf | `fedora` container | I1-I5, I7 |
| pacman | `archlinux` container, updated first by the CI script | I1-I5, I7 |
| nix | `nixos/nix` container | I1-I5 |
| brew | `macos-latest`: formulae, and one small cask [verify a headless-safe one] | I1-I5 |
| brew on Linux | Ubuntu runner [verify preinstalled] | I1, I2; optional |
| flatpak | Ubuntu runner; CI installs flatpak and adds Flathub; one app, system scope with sudo [verify runner support] | I1, I2 |
| choco | `windows-latest` (elevated runner), `--accept-agreements` | I1-I5 |
| scoop | `windows-latest`, scoop installed by the CI script from a pinned commit; the runner is admin, which scoop's installer refuses without `-RunAsAdmin` (docs) | I1-I5 [verify app installs work elevated] |
| winget | `windows-latest` only if `winget` works there (not listed in the image readme) [verify]; else the manual script of 1.2 | I1-I5 |
| sudo, allowed | Ubuntu container, non-root user, `NOPASSWD` | commands run through sudo; I1 |
| sudo, password needed | same image, password required, stdin closed, `--yes` | nothing installed, `needs a person`, exit 3, no hang |
| gopass | fedora, arch, nix, macOS (brew), Windows (choco, scoop) | `secrets install --yes` with the flags above and `--via` per manager, then `gopass --version` is 1.17.0 or newer; then the existing sandboxed real-gopass test against **that** binary (`ci.yml:60-63`) |
| gopass on Debian family | debian and ubuntu containers | no install command runs, manual text shown, exit 3, no `gopass` package installed |
| catalog sweep (weekly) | apt, dnf, pacman, nix, brew | every built-in entry installs and one of its binaries exists; failures listed per entry |

All images and actions pinned by digest. CI scripts may add repositories or install managers; envmgr never does.

### 1.2 What CI cannot prove

Manual checklist, results recorded as run or **not run**: a real sudo password prompt in a terminal; Windows UAC prompts from winget installers and choco in a non-elevated shell; winget agreement prompts (and winget at all if CI has none); scoop as a normal user; the TUI install action (`eval "$(envmgr tui)"` and the PowerShell pipe); Ctrl-C during a real install; WSL; derivative distros; arm64 Linux and Windows; Intel macOS; flatpak polkit dialog; gopass with Gpg4win visible only after a new terminal.

The winget manual script: Windows Sandbox or a spare Windows 11, I1-I5, plus one machine-wide installer, one user installer, one already installed from outside winget.

## 2. What the user sees

```
envmgr packages install [name...] [--group g]... [--all] [--file f] [--via manager]
    [--plan | --print] [--yes] [--ask] [--accept-agreements] [--accept-repo-keys]
    [--allow-elevated] [--refresh] [--expect-plan id] [--no-save] [--catalog index.json] [--json]
envmgr secrets install [--plan] [--yes] [--no-gpg] [--via manager] [--accept-agreements]
    [--accept-repo-keys] [--allow-elevated] [--expect-plan id]
```

```
Will run with sudo (3):
  sudo /usr/bin/apt-get install --no-remove -y -- ripgrep
  sudo /usr/bin/apt-get install --no-remove -y -- fd-find
  sudo /usr/bin/apt-get install --no-remove -y -- jq
Without elevation (1):
  flatpak install --user -y flathub org.mozilla.firefox
Not run by envmgr (1):  gopass: see https://...
Already present (2):    git (apt), neovim (found /usr/local/bin/nvim)
Continue? [y/N]
...
[2/4] fd: sudo /usr/bin/apt-get install --no-remove -y -- fd-find
...
installed 3, present 2, failed 1, needs you 1
  failed   jq   apt-get exited 100 (output above). Retry: envmgr packages install jq
Open a new terminal before using newly installed tools.
```

- **Elevated commands are listed first** [roadmap section 3, for the wizard; applied to the command too].
- **Selection**, the same for `install`, `install --plan` and `install --print` (so that the ids match): names, `--group` or `--all`; without them the remembered groups; none: list the groups and exit 2. This differs from `packages plan`, which shows every group when nothing is selected.
- `--via <manager>` goes with names only (with `--group`, `--all` or no names: exit 2). It sets `Request.Via` and behaves like an item's `via` (phase 4 section 3.4 step 2): only that manager, blocked if unusable or without a source, no fallback; the first variant whose `when` matches this machine. Skipping what is already installed still applies, also by another manager: an outcome of `present` means **that source was not exercised**.
- `--plan` = `packages plan` with manager queries. `--print` writes the command lines (with `sudo`, quoted for the shell) to stdout and runs no install; it says they have no error handling.
- No terminal on stdin and no `--yes`, `--plan` or `--print`: exit 2 at once.
- The confirmation is read with `internal/prompt` (phase 3), which never reads ahead, so nothing typed for sudo or a manager is swallowed.
- `--yes`: no envmgr confirmation, managers get their non-interactive flags, stdin is closed, `sudo -n`; whatever needs a person is listed.
- `--ask`: managers keep their own questions.
- **Exit codes** (as phase 3):

| Code | Meaning |
|---|---|
| 0 | all installed or present; also "no" at the confirmation |
| 1 | at least one failed (the others still ran) [roadmap: non-zero]; invalid file or catalog, unknown `--group`; other errors |
| 2 | refused before doing anything: bad flags, no terminal, `sudo envmgr`, the lock, no groups selected, `--expect-plan` mismatch, a flag refused for someone else's file or with `--catalog`. Never produced from a `Report` |
| 3 | no failure, but something needs a person (manual, blocked, agreement, repository key opt-in, not approved, elevated terminal, entries not run for a reason other than an interrupt) |
| 130 | interrupted, including during the queries or at the confirmation |

  A finished run picks, in this order: 130, 1, 3, 0. An invalid file or unknown group stops before anything runs. An unknown package **name** inside a valid selection is a `failed` entry: the others run, exit 1. Non-zero codes are returned as `*exitcode.Error{Code, Err}` from `internal/exitcode`. Phase 3 creates that package and the `errors.As` in `main.go` (today `main.go:13-16` only exits 0 or 1). Work packages D and E both need it merged before they start in parallel, and neither edits it or `main.go`.

A run is **reviewed** when a person answered envmgr's confirmation on a terminal. `--yes`, `--expect-plan` and the unattended wizard are **unreviewed** runs.

**Runs that need a person** (`Plan.NeedsReview()`, phase 4 section 3.2): someone else's file (`ThirdParty`: a package file was read and its effective policy is `Public`: fetched from a hub or URL, or carrying `origin`) **or a catalog given with `--catalog`** (`LocalCatalog`: whoever wrote that file chooses what `git` or `jq` means, even for plain names) [proposed]:

| Rule | Behaviour |
|---|---|
| `--yes` | refused, exit 2 |
| `--expect-plan` | refused, exit 2: it replaces the confirmation |
| no terminal | exit 2, as always |
| remembered groups | neither written (`--no-save` or not) nor applied: without `--group`, names or `--all`, list the groups and exit 2 |
| unattended, anywhere | nothing is installed |
| approval (below) | none is recorded from such a run |
| `--plan`, `--print`, `--ask`, `--json`, `--accept-agreements` | allowed; the confirmation is still asked, and the header names the origin or the catalog. `--print` runs nothing; running its lines is the person's own act |

The engine enforces this (3.1), not only the commands. A copy stops being someone else's only through `envmgr packages adopt` (phase 4 section 4.4). The rules do not apply to `secrets install` and the Secrets tab: they read no file (`IgnoreFile`) and only the built-in catalog, so their `--expect-plan` flow (section 5) works.

**Repository files need approval** [proposed; the rule that a newly registered source drives no unattended install is shared with the phase 3 plan]. The registered dotfiles repository is `Private` (the person's own formats work), but it may be someone else's repository, and `dotfiles pull` can change it, for example by adding packages to a remembered group. So for a repository file (`Plan.RepoFile`):

- An unreviewed run installs an entry only if this machine holds an approval for **the same file hash and the same resolved entry**. Anything else is `needs a person` ("review it once: `envmgr packages install --group ...`"), exit 3. With `--expect-plan`, one unapproved entry means nothing is installed, exit 3.
- When a person confirms a reviewed run, envmgr records an approval: the file hash and, for each entry it showed with a command, `{name, kind, manager, bucket, id, elevated}`. "No" records nothing. Same hash: entries are added to the record. Different hash: the record is replaced. So **any change to the file asks again** for everything.
- `<ENVMGR_HOME>/packages-approved.json`, 0600, atomic write: `{"version":1,"files":{"<resolved path>":{"sha256":"...","approved":"<time>","entries":[{"name":"jq","kind":"command","manager":"apt","bucket":"","id":"jq","elevated":true}]}}}`. Unreadable or invalid (read strictly: an unknown key or version is invalid), or `ENVMGR_HOME` resolving inside that repository: there are no approvals (with a warning).
- The hash is `pkgfile.Hash` (BOM and CRLF ignored). `--accept-agreements`, `--accept-repo-keys` and `--allow-elevated` are never remembered: each run states them.
- **A source registered in the same unattended run drives no installs**, whatever approvals exist: when `setup --yes` registers or clones the repository (`Env.NewDotfilesSource`), the Packages step installs nothing from a file inside it and ends as `needs a person` (section 4). A new repository therefore always gets one reviewed run first. (It normally has no approval anyway; this also covers a path and content approved earlier.)

Why a recorded approval and not "require `--expect-plan`": the plan id covers the exact steps, which change as things get installed and with flags, so a scheduled run would stop working after its first success; the wizard would need a new flag; and a script can read the id from `--plan` and pass it straight back, which reviews nothing. The file hash alone is not enough either: a new envmgr or a downloaded catalog (phase 6) can change what an unchanged file installs, so the resolved entries are part of the approval. Release actions (phase 8) must define their identity to include version, URL, SHA-256, size, files and destinations.

Not covered: the person's own file under `ENVMGR_HOME` and a path outside the repository that they type with `--file` (a script that clones something and passes it with `--file --yes` has chosen to trust it).

**Catalog CI build** [proposed]. Release binaries have no way to run `--yes --catalog`. Catalog CI compiles envmgr from source with the build tag **`envmgr_catalogci`**:

```
go build -buildvcs=false -tags envmgr_catalogci -o envmgr-catalogci .
```

- `internal/packages/install/catalogci.go` (`//go:build envmgr_catalogci`) and `catalogci_off.go` (`//go:build !envmgr_catalogci`) define one constant, `catalogCIBuild`.
- In that build, and only when the environment has `CI=true`, `packages install --yes --catalog <index>` is allowed. Nothing else changes: `--expect-plan` stays refused, and third-party files, approvals, preflights and the other flags behave as in a release. It prints a warning that it is a CI build.
- Never published: the release workflow passes no `-tags`, and a test fails if a workflow that publishes releases mentions the tag. This build runs contributor-chosen ids, so only on throwaway runners with no secrets.
- It does not let `--catalog` supply releases (phase 4 section 4.6); phase 8 needs its own test switch.

What catalog CI (phase 6) runs, one call per changed package and manager:

```
envmgr-catalogci packages install <name> --via <manager> --yes --accept-agreements --catalog <index>
```

plus `--accept-repo-keys` for dnf and pacman, `--allow-elevated` on elevated Windows runners, `--refresh` for apt, and `--json` to read the outcome. `present` (installed already, perhaps by another manager) means that source was **not** tested: use a job or image without the tool, or report it as not install-tested. The CI script, not envmgr, adds the scoop `extras` bucket and Flathub. A dnf or pacman source can be install-tested only once that driver's preflight is proven (3.4). Variants whose `when` does not match the runner are not tested.

**Remembered groups [open decision 2, proposed yes]:** `<ENVMGR_HOME>/packages.json` `{"version":1,"groups":["base","dev"]}`, written after a confirmed run that used `--group`, never for a run that needs review; `--no-save` skips it. A remembered group that no longer exists is named and ignored; if none remain, exit 2.

## 3. Design

### 3.1 Layout and signatures

| Package | Content |
|---|---|
| `internal/proc` (new) | the process tree code moved from `internal/secrets/proc_{unix,windows}.go`; capped output; `Query` (timeout, tree kill) and `Attach` (installers only, never force-killed) |
| `internal/packages/manager` | adds queries, preflight and result codes per driver |
| `internal/packages/install` (new) | prepare, elevation, execution, verification, report, lock, remembered groups, approvals, the CI build constant |
| `internal/packages/gopassinstall` (new) | gopass selection and the phase 2 `Installer` |

```go
package proc
type Spec struct {
	Path string; Args, Env []string; Dir string
	Stdin *os.File; Stdout, Stderr io.Writer // nil Stdin = null device
	WaitDelay time.Duration                  // how long to wait for the pipes after the process ends
}
type Tree struct{ /* the moved processTree */ }
func NewTree(cmd *exec.Cmd, detached bool) *Tree // sets what cancel kills; for callers that run cmd themselves
func (t *Tree) Track() error
func (t *Tree) Release()
type Result struct{ ExitCode int; Stdout []byte; Overflow bool }
type Runner interface {
	Query(ctx context.Context, s Spec, limit time.Duration) (Result, error) // detached, killed as a tree
	Attach(s Spec) (int, error)                                             // installers only: no tree or job; waits, never kills
}

package manager
type Presence int
const ( PresenceUnknown Presence = iota; Installed; NotInstalled )
type Class int // Success, Already, RebootNeeded, NeedsPerson, Failed, ManagerBroken
type Verdict struct{ Class Class; Reason, Hint string }
type Querier interface {
	Installed(ctx context.Context, r proc.Runner, info platform.ManagerInfo, s catalog.Source) (Presence, error)
	Available(ctx context.Context, r proc.Runner, info platform.ManagerInfo, s catalog.Source) (bool, error) // exact-name preflight
	Classify(exit int, unattended bool) Verdict
}

package install
type Terminal struct {
	In *os.File             // nil when unattended
	Out, Err io.Writer      // pass an *os.File unwrapped, so children get the terminal itself
	Hold func(reason string) (release func()) // may be nil
}
type Options struct{ Unattended, Ask, AcceptAgreements, AcceptRepoKeys, AllowElevated, Refresh, Save bool; ExpectPlan string }
type Prepared struct{ Plan plan.Plan; Steps []Step }
type Step struct{ Entry plan.Entry /* empty for sudo -v, sudo -k and refresh */; Action plan.Action; Argv []string /* with sudo */ }
type Outcome int // Installed, Already, Failed, NeedsPerson, Skipped, NotRun, Interrupted
type Item struct{ Name string; Outcome Outcome; Manager pkgid.Manager; Reason, Retry string }
type Report struct{ Items []Item; Reboot, Interrupted bool; NewShell []string }
func (r Report) ExitCode() int // 130 if Interrupted (report or any item); else 1 any Failed; else 3 any NeedsPerson, or NotRun not caused by an interrupt; else 0
func Prepare(ctx context.Context, s *packages.Service, req packages.Request, o Options) (*Prepared, error) // queries only
func (p *Prepared) ID() string // sha256 over every Step in order: entry name, Action.Canonical() and Argv
func (p *Prepared) RecordApproval() error // call only after a person confirmed; no-op unless RepoFile and not NeedsReview
func (p *Prepared) Run(ctx context.Context, t Terminal) Report // runs nothing outside p.Steps
```

`Run` never re-reads the package file or catalog: what was shown is what runs. `--expect-plan <id>` replaces the confirmation **only** when the new `Prepared` has that id; otherwise exit 2 with the new plan.

- **Which id:** `install --plan` prints `Prepared.ID()`, and `--expect-plan` accepts only that. It covers **every** step, including `sudo -v`, `sudo -k`, `--refresh` and the sudo prefix, so adding or changing any of them changes the id. `Plan.ID()` (shown by `packages plan --json`) is a different value. An action kind that cannot be fully encoded is an error, so a later release action cannot slip through with an unchanged id (URL, hash, size, files and destinations must be in its encoding).
- **Action kinds:** `Run` switches on `Action.Kind`. Version 1 runs `command`; any other kind fails the entry and runs nothing. Phase 8 adds its own case without changing `command`.
- **Needs review** (section 2): `Prepare` returns `ErrNeedsReview` when `ExpectPlan` is set; with `Unattended` it returns the plan for display, with no steps, and every pending entry `NeedsPerson`. `Save` and `RecordApproval` do nothing. The one exception is the CI build with `LocalCatalog` (not `ThirdParty`) and `Unattended`. Commands check `Plan.NeedsReview()` from `Service.Plan` first and exit 2 before any query.
- **Approval** (section 2): with `Unattended`, `Prepare` leaves unapproved repository entries out of `Steps` (and the sudo steps if no elevated step remains) as `NeedsPerson`. With `ExpectPlan`, the id is compared over all steps first; then any unapproved entry means no steps run. Neither calls `RecordApproval`.

**What moving to `internal/proc` must not change.** Interactive secret reads are killed at their time limit (`internal/secrets/gopass.go:20`, 120 s; `command.go:58-87`), so they **do not move onto `Attach`**. `command.go` keeps its own run loop and only uses `proc.NewTree`, `Track` and `Release`. Keep: the configurable wait delay (including the override phase 2 adds), killing the whole tree on cancel (detached on Unix: the process group; attached on Unix: only gopass itself; Windows: the whole job), no kill-on-close on the Windows job, and the hidden window (Windows) or own session (Unix). Phase 2's process-tree tests must pass. `Attach` shares none of this: no tree, no job, no kill.

### 3.2 Idempotence [roadmap: skip installed, including by another manager]

Per entry, in order; the first yes gives `present (<how>)`:

0. **[phase 8, not built here]** envmgr's own receipt for the name, whose recorded files still exist: `present (envmgr release x.y.z)`. A receipt with missing files is ignored with a warning; a changed file is still present, with a warning to verify it;
1. the chosen manager says installed;
2. another usable manager that has a catalog source says installed;
3. a listed binary is found (cleaned PATH, section 3.3 filters).

If query 1 fails, the entry is `failed: could not tell whether it is installed` and **nothing is run**: `apt-get install` of an installed package may upgrade it. A failing query in step 2 is a warning. A manager whose query is broken (first failure repeats) is marked unusable for the run.

| Manager | Installed query (30 s limit, stdin closed) | Meaning |
|---|---|---|
| apt | `dpkg-query -W '--showformat=${db:Status-Status}' -- <id>` | exit 0 and `installed` = yes; exit 1 or another status = no; exit 2 = unknown (docs). Names are patterns; ids hold no wildcard |
| dnf | `rpm -q -- <id>` | 0 yes, 1 no [verify] |
| pacman | `pacman -Q -- <id>` | 0 yes, 1 no [verify, including "provides" matches] |
| brew, cask | `brew list --formula\|--cask --versions <id>` | 0 with output = yes [verify exit codes] |
| winget | `winget list --id <id> --exact --disable-interactivity` (no `--source`, so programs installed outside winget can match, docs) | 0 yes; `0x8A150014` no [verify]; `0x8A150046` agreements: needs a person |
| scoop | files only: `<root>/apps/<id>/current`, user and global root | [verify layout] |
| choco | `choco list <id> --exact --limit-output` | line `<id>|<version>` = yes; requires choco 2.0 or newer, where list is local [verify]; older: unusable |
| nix | `nix ... profile list --json` once | match the attribute; JSON keys differ between versions (not documented) [verify] |
| flatpak | `flatpak info <id>` | 0 yes [verify] |

**Binary false positives** (ignored in step 3): zero-byte Windows app execution aliases for `python`/`python3` (Store stubs) [verify]; macOS `/usr/bin` Command Line Tools stubs when the tools are absent (`git`) [verify]; under WSL, Windows drive mounts; an unrelated `gopass` (the Debian tool): phase 2's `secretcheck.Status` reports `UnknownVersion`. That check runs `gopass`, the only binary envmgr runs here, so it belongs to `install.Prepare`; the wizard's `Detect` only looks for the file [verify what the unrelated tool prints].

**Verification after every command**, whatever the exit code: run query 1 again. Exit 0 but not installed: `failed: reported success but is not installed` (needed for scoop, whose exit codes are not reliable [verify]; its `abort` exits 1, docs). Non-zero but installed: `installed` with a warning.

### 3.3 Execution and partial failure [roadmap: one failure does not stop the rest]

- One command per package, sequentially, in plan order grouped by manager. **All elevated steps run first, then `sudo -k` (3.5), then everything unelevated.** Parallel installs are never used.
- Child environment: `shell.CleanEnviron` of envmgr's own, plus the driver's additions. Working directory: a **new empty temp folder** (0700), removed afterwards, so that no argument can be read as a local file.
- Interactive: stdin, stdout and stderr are the terminal. Unattended: stdin is the null device; output still streams. Output is not captured or parsed; verdicts come from exit codes and queries.
- No time limit on installs and envmgr never kills one (a killed dpkg or pacman can break the system). In unattended CI a job timeout is the limit.
- **Ctrl-C** (phase 3's runner rules, applied to the command too): it reaches the child through the terminal (Unix process group, Windows console). The first signal cancels the context, which means "start nothing more" (the cleanup `sudo -k` of 3.5 is the one exception); envmgr waits for the child. `Run` holds `Terminal.Hold` around every `Attach` and `sudo -v`, so a second signal does not end envmgr while an installer runs. `Run` installs no signal handler: the caller (command or wizard runner) owns signals. The running entry is `installed` if verification says so, else `interrupted`; the rest are `not run`; `Report.Interrupted` is set; exit 130.
- Stop one manager, continue the others, when: its executable is gone, sudo is refused or cancelled, `ManagerBroken` (dnf 200 lock error, winget source errors). Remaining entries: `not run: <reason>`.
- No automatic retry and no automatic switch to another manager after a failure.
- `<ENVMGR_HOME>/packages.lock` prevents two envmgr installs at once; the managers' own locks are reported, never removed.
- Re-running is the recovery: all state comes from real queries.
- After the run: `NewShell` when any listed binary still is not found, and always on Windows after an install.

| Manager | Exit codes (source) | Verdict |
|---|---|---|
| apt-get | 0; 100 error (docs) | Failed on 100, hint `--refresh` when lists are missing |
| dnf | 0; 1; 3; 200 lock (dnf4 docs); dnf5 documents 0/1/2 | 200 ManagerBroken |
| pacman | 0; non-zero [verify] | Failed; on a download 404 hint: run `sudo pacman -Syu` yourself |
| brew, nix, flatpak | 0; non-zero [verify] | Failed |
| choco | 0; 1, -1 error; 1641, 3010 success + reboot; 350, 1604 reboot pending/suspended (docs) | RebootNeeded; 350, 1604 NeedsPerson |
| scoop | 0 also when already installed (docs: script); `abort` 1 | rely on verification |
| winget | compare as `uint32` (Go reports the HRESULT as a large positive int). `0x8A150061`, `0x8A15002B`, `0x8A15010D` already; `0x8A150109`, `0x8A15010B` reboot; `0x8A15010A` reboot required first: NeedsPerson; `0x8A15010C` cancelled, `0x8A150041`/`46` agreements, `0x8A150019` needs admin, `0x8A150056`, `0x8A15007D` wrong elevation, `0x8A15010F`, `0x8A15003A` policy: NeedsPerson; `0x8A150014`, `16`, `10`, `08`, `11` and others: Failed with the code in hex (`returnCodes.md`) | as listed |

`Already` still requires the verification query to say installed.

### 3.4 Preflight (security and clarity)

Before an install command, `Available` must confirm the **exact** name.

**Unproven means unusable** [proposed]. Where a preflight is mandatory (apt, dnf, pacman), the driver carries a constant `preflightProven`, set only in the change in which the CI job shows it working, refusals included (I6, I7). While it is false the driver installs nothing: its entries are `manual` in `install` and the wizard, with the planned command shown as text and the reason. There is no fallback to installing without the preflight.
- **apt (mandatory):** apt-get treats an unmatched name containing `.`, `?` or `*` as a regular expression and may install many packages (docs, deprecated fallback). `.` is legal in package names. So the id must be an exact line of `apt-cache pkgnames <id>` [verify, including virtual packages]; otherwise `failed: no such package (try --refresh)` and nothing runs. Passing `-o APT::Cmd::Pattern-Only=true` as a second guard is [verify].
- **pacman (mandatory):** `pacman -Si -- <id>` must succeed, so a group name, which `--noconfirm` would install whole, is refused [verify that `-Si` rejects groups].
- **dnf:** provides and name-version specs also resolve (docs); require the exact name in `dnf repoquery` [verify both dnf versions].
- Other managers: exact-id flags or the verification query are enough.
- If lists are empty or stale, say so. `--refresh` (apt only) adds a listed, elevated `apt-get update` as the first step; envmgr never refreshes silently. For pacman it explains `-Syu` and does nothing: envmgr never upgrades the system.

### 3.5 Elevation [roadmap: never elevate silently; how to elevate is open decision 6]

**Recommendation for decision 6: run `sudo` visibly, one command at a time, after listing all of them; `--print` is the alternative for those who want to run them by hand.** Printing only would make `install` useless for the three main Linux managers.

- Unix, root already (containers): no sudo. Root **with `SUDO_USER` set** (`sudo envmgr ...`): refuse, exit 2: it would use root's home and package file, and brew refuses or distrusts root (docs) and nix/scoop are per user.
- Not root: `/usr/bin/sudo` (or `/bin/sudo`) `-- <fixed path> args`. envmgr passes no environment variable and never reads, stores or pipes a password (no `-S`, no `askpass`); sudo talks to the terminal itself. sudo's own cache decides how often it asks.
- Interactive: before the first elevated step run `sudo -v` attached. It is a step of its own, listed in the preview. If it fails without an interrupt, every elevated entry is `needs a person` and the rest continues; Ctrl-C at its prompt stops the run (130) [verify behaviour with command-limited sudo rules, then skip `-v` if it breaks them].
- Unattended: `sudo -n`; a password requirement fails at once. `Prepare` checks first with `sudo -n -l -- <command>` so that it is reported as `needs a person`, not as a package failure [verify, including whether the query must stay in envmgr's session to see its cached credential; if so it is not run detached].
- **Drop the ticket before unelevated installers** [proposed]. After `sudo -v` (or any successful `sudo -n` step) sudo caches the credential, and a later installer on the same terminal (brew, nix, scoop, a user flatpak, and the scripts they run) could use `sudo -n` without anyone being asked. So when envmgr ran sudo, it runs `sudo -k` after the last elevated step and before the first unelevated one. It is a listed step (its own preview action, part of the plan id). It also runs on every other way out after sudo was used: a failed step, a stopped manager, an interrupt (even though the context is cancelled), an error return; use a deferred call. If `sudo -k` fails, no unelevated step runs (`not run`, with the reason). It also drops a ticket the person had before for this terminal. **Limits, to document:** if envmgr ran no elevated step it does not touch sudo, so a ticket cached earlier, in this terminal or by configuration shared between terminals, stays usable by any installer; `NOPASSWD` rules are not affected by `-k`; a killed envmgr cannot clean up [verify what `-k` invalidates under each `timestamp_type`].
- No sudo (doas, minimal images): elevated entries are `needs a person` with the command. doas is not supported at first.
- **Windows: envmgr never uses `runas`** here (unlike the tray's explicit hosts item, `internal/tray/app_windows.go:429`). choco from a non-elevated shell: `needs an elevated terminal`, command printed [verify which choco installs work without]. winget installers may show their own **UAC prompt**; the plan says "Windows may ask for administrator permission". That is a visible Windows consent, not envmgr elevating; on a machine configured to elevate without asking, envmgr cannot show it (state in docs).
- **Windows, elevated terminal** [proposed; the same rule and flag as phase 3 section 7] (`Machine.Privilege.Elevated`; people open one for choco). Everything started from it is administrator: winget, `scoop.ps1` (in a folder the user, and so any of their programs, can write) and tools found on `PATH`. Every command line is marked **`runs as administrator`**, in previews, `--plan`, `--print` and the report. Steps that need elevation (`Driver.NeedsRoot()`: choco) run under the main confirmation. Everything else is refused unless separately confirmed: before running **any** program found through `PATH` or in a user-writable folder, queries included, `install` asks one extra question that says so and lists the entries (default no), or takes `--allow-elevated` from the command line (never from a file). Without either, those entries are `needs a person` ("run again in a normal terminal"), their state is "not checked as administrator", and nothing of theirs runs. `--yes` and `--expect-plan` never ask this question: they need the flag. A fixed program that only administrators can write may be queried [verify this for choco's folder]. In the wizard, `Prepare` asks `packages.elevated` (never `Question.Unattended`) before its queries unless `Env.AllowElevated` is set, and phase 3's per-step confirmation applies on top (one per step, listing every action, saying it all runs as administrator, default no, and `--yes` cannot answer it: only `--allow-elevated` lets an unattended run go on); `Action.Elevated` is true on every line and `NeedsElevation` only where the driver needs it.
- brew casks and flatpak system installs may ask for a password themselves; the plan says so. Unattended, they fail into `needs a person` or `failed`.

### 3.6 Agreements [proposed]

envmgr accepts no licence for the user. Without `--accept-agreements`: winget asks the user itself (interactive); unattended it fails with an agreements code → `needs a person`. choco is run without `-y` (it asks); unattended it is not run → `needs a person`. With the flag, the plan shows the accepting flags in each command.

**Repository keys** [proposed]: `dnf -y` and `pacman --noconfirm` may accept a signing key of an already configured repository [verify]. Until that is known, envmgr adds those flags only with `--accept-repo-keys` (phase 4 section 3.5), in attended and unattended runs alike. Without it, an attended run leaves the manager's own questions to the person; an unattended run does not start those entries: `needs a person`, naming the flag, exit 3. The flag's help says what it may accept. If CI shows that the yes flags never accept a key, a later release may drop the requirement.

## 4. Wizard Packages step

`internal/setup/steps/packages.go`, using phase 3's `Step` / `Operation` (phase 3 plan section 4).

**What phase 5 adds to phase 3** (work package G):

| Addition | Detail |
|---|---|
| step id `packages` | `setup.IDPackages` is already declared, and `IDSecrets` already lists it in `After` |
| `Inputs.Packages *packages.Request` | selection, file and trust |
| `Inputs.AcceptAgreements`, `Inputs.AcceptRepoKeys bool` | `packages.Request` has no such fields. Only the flags set them: never a file or `--from`. `--allow-elevated` and `Env.AllowElevated` are already phase 3's |
| `--groups g,...` | fills `Request.Groups` |
| `--from <local file>` | fills `Request.File` with `Policy: Private` and origin `path`; the file's `origin` key still lowers it to `Public`, and a path inside the dotfiles repository is still a repository file. Hub, URL and repository forms are phase 7, as `Public` |
| `--accept-agreements`, `--accept-repo-keys` | |
| registration | flags and `steps.Packages` in `commands/envmgr/setup` |

`install.Options` is built from `setup.Env`: `Unattended` from `Env.Unattended`, `AllowElevated` from `Env.AllowElevated` or a yes to `packages.elevated`, `AcceptAgreements` and `AcceptRepoKeys` from `Env.Inputs`, `Ask` false. For the new-source rule of section 2 the step uses phase 3's `Env.NewDotfilesSource` ("this run registered or cloned the repository"): when it is set, the run is unattended and the file is a repository file, `Prepare` returns `PersonNeeded` naming the reviewed command.

| Method | Behaviour |
|---|---|
| `ID`, `After` | `packages`; after `dotfiles` (the package file may be in it) |
| `Detect` | `Env.Machine`, manager detection from files, package file parse, binary lookup. **No process, network or writes.** No file: `NotApplicable` with an example. Invalid file: `Blocked`. All binaries found: `Done`; some: `Partial`; none: `Todo` |
| `Prepare` | ask `packages.groups` only when `Request.Groups` is empty and the run is attended (remembered groups preselected); nothing selected: `nil`. Then `install.Prepare` (read-only queries). Nothing to run: `nil`; only manual, blocked or agreement entries: `PersonNeeded`. With `--plan` and no groups given or remembered: `PersonNeeded` naming `--groups` |
| `Preview` | one `Action` per step, elevated first, `sudo -v` and `sudo -k` included. `Command` is `envmgr packages install <name>`; `Runs` is the exact argv with sudo (phase 3 allows redacting only credentials and the gopass clone URL; package commands have neither); `Elevated` and `Network` per action. Read-only queries and verification are not actions |
| `Confirmation` | every operation of this phase implements phase 3's `Operation.Confirmation()`. Packages: `Question` with ID `packages.run`; `Unattended` only as the paragraphs below allow, and never in an elevated process without `--allow-elevated`. The runner asks it after the preview, not `Prepare` |
| `Run` | when attended, first `RecordApproval` (the runner calls `Run` only after the person confirmed); then `Prepared.Run` with `install.Terminal{io.In, io.Out, io.Err, io.Hold}`, so **every installer run holds `IO.Hold`**; then save groups |

**Unattended.** `packages.run` is marked `Question.Unattended` only when the groups came from `--groups`. Without `--groups` the step is skipped (exit 0) even if groups are remembered: under `--yes` only what was asked for on the command line runs. (`packages install --yes` on its own does use remembered groups.) `--from` without `--groups` needs a person. `--yes` never implies agreements.

**Content input** [proposed, phase 7] (`Request.Content`, phase 4 section 3.2: `setup --from hub:`). It always needs review, so every rule below and in section 2 applies, and nothing of it is saved: no remembered groups, no approval. `envmgr packages install <name>` would not read that content, and could resolve the name differently, so for such a request `Item.Retry`, leftovers and `Action.Command` name `envmgr setup --from <ref>` instead. Planning writes nothing; a confirmed run still takes the locks and installs.

**Runs that need review** (section 2). `setup --from <someone else's file> --yes` is refused with exit 2 before any step. Without `--from`, when the located file turns out to be one (it has `origin`), an unattended run installs nothing: the step returns `PersonNeeded` (3) and other steps run. `packages.run` is then never marked `Question.Unattended`, and groups are neither preselected from memory nor saved. `setup` has no `--catalog` flag. `--plan` works.

**Repository files under `--yes`:** only approved entries run (section 2); none approved: `PersonNeeded` (3). So `setup --yes --dotfiles <url> --groups base` clones, installs nothing and exits 3 with the command that reviews it.

**Invalid package file.** `packages plan`, `check` and `install` exit 1: the thing asked for failed. The wizard reports the step `Blocked`, which ends in **3**: the other steps run, and only a person can fix the file. The fix text names the line and `envmgr packages check --file <path>`. `setup --plan` exits 0, as for any state. [chosen so that one bad file does not mark the whole setup as failed]

**Result mapping:** interrupted: `Interrupted`; any failed: `Failed`; else any manual, blocked or agreement entry: `NeedsPerson`; else `Done` or `AlreadyDone`. Manual entries become `Leftovers` with the retry command. `Report.Reboot`: a `RestartReboot` entry; `Report.NewShell`: `RestartTerminal` with the names in `Tools` (so `gopass` appears there).

**Already in phase 3's plan** (checked 2026-11-28, nothing to ask for): `IO` with the real terminal, unwrapped writers and `Hold`; `Env.Unattended`; an asker that never reads ahead; `Action.Runs`; cancel means "start nothing more" and installers are never killed; `Outcome` with `Interrupted`; restart kinds with `Tools`; `platform.Machine`, which phase 4 does not add fields to. Phase 3 says an `Action` is at most one external process: that is why `Preview` has one action per step. `--plan` calls `Prepare` with the plan asker, which runs read-only manager queries; winget may then refresh its source cache [verify]. Phase 3's "writes nothing" covers home and `ENVMGR_HOME` only.

## 5. gopass install

**One installer [roadmap section 6]:** `secrets install` is a fixed selection run through `packages` and `install`. No second list of commands.

- Selection: `gopass`, `git`, and `gnupg` when no `gpg` is found (`--no-gpg` for age users; brew's gopass already depends on gnupg, spike). Already present parts are skipped.
- Catalog: **always the built-in one**, never a downloaded or `--catalog` one, and no package file is read at all (`Request{BuiltinOnly: true, IgnoreFile: true, Via: ...}`): this installs the program that reads secrets. Managers come in the default order; `--via` picks one. The user's `prefer` is not read, because it lives in the package file. [If gopass is in the user's package file, Packages installs it (roadmap section 6); then the step finds it present.] The `gopass`, `git` and `gnupg` entries are built-in catalog data owned by phase 4 work package C (phase 4 section 5); an id D3 could not confirm is simply absent, and that part becomes manual.

| OS | Expected source (from `spike-gopass.md`; none tested) |
|---|---|
| Windows | winget `gopass.gopass`, `Git.Git`, `GnuPG.Gpg4win`; else scoop, choco |
| macOS | brew `gopass` (suggest `pinentry-mac` as text) |
| Fedora, Arch | `dnf` / `pacman` `gopass` |
| RHEL family | no dnf source (the gopass docs offer only an unofficial COPR, spike): nix or brew if present, else manual |
| Debian, Ubuntu, derivatives | **never apt** [roadmap section 6]: nix or brew if present; else manual instructions (gopass's own APT repository or release `.deb`), shown, never run [roadmap: no extra repositories] |

**This changes the roadmap** [proposed, open question 9]: section 6 says that on Debian and Ubuntu the menu shows manual instructions. Here nix or brew, if already installed, is offered first, and the manual instructions appear only when neither is there.

The dnf source stays away from RHEL through the `minVersion` form in phase 4 section 5.

Special cases:
- An unrelated `gopass` already on PATH (version does not parse): say so, do not count it as installed; after installing through nix or brew, check which `gopass` is found first and warn if the other one still wins.
- After install: run the phase 2 `secretcheck.Status`. Windows: gopass finds gpg **only through PATH** and running programs need a new terminal (spike): report "open a new terminal", not "failed".
- `secrets install` installs only; store setup stays `envmgr secrets setup` (phase 2), keys are never copied [roadmap section 6]; envmgr only reads secrets [decided].
- `--plan` prints the plan and its id. All output, the managers' included, goes to **stderr** like other `secrets` commands (phase 2 section 2.6): `Terminal.Out` is `os.Stderr`.

### Adapters: wizard and Secrets tab

Phase 2's `secretcheck.Installer.Plan` returns `InstallPlan{Manual bool; Lines []string; Elevated bool}`, not an `install.Prepared`, and phase 3 wants `steps.GopassInstaller{Prepare(ctx, env, ask) (setup.Operation, error)}`. So there is one core and two thin adapters, and neither interface changes:

```go
package gopassinstall // does not import internal/setup
type Options struct{ NoGPG bool; Via pkgid.Manager; Install install.Options }
func Prepare(ctx context.Context, s *packages.Service, o Options) (*install.Prepared, error)
func NewInstaller(self string, s *packages.Service, o Options) secretcheck.Installer // the tab

package steps // file packages_gopass.go
func NewGopassInstaller(s *packages.Service) GopassInstaller                       // the wizard
```

**Wizard** (work package G): the adapter calls `gopassinstall.Prepare`; nothing runnable: `PersonNeeded` with the manual text as `Leftovers`. Its operation implements `Confirmation()` with ID `secrets.install`, never `Question.Unattended`; the runner asks it, so `Run` follows only a person's yes. It is the same `Operation` type as the Packages step apart from that question, so preview, `IO.Hold`, results and restarts are identical, with no child envmgr (phase 3 principle). `commands/envmgr/setup` sets `steps.Secrets{Install: steps.NewGopassInstaller(s)}`.

**The secrets step** (`steps/secrets*.go`, changed by G unless phase 3 already built it this way): with `Install` set, `NotInstalled` is "to do" and is delegated to it, with or without secret references (roadmap section 6). Under `--yes` that means: skipped without references, needs a person with them. When `gopass` is in `Env.Restarts`, "open a new terminal" wins over another offer. `UnknownVersion` and `TooOld` get no install offer. The step delegates in attended runs only; under `--yes` it decides without calling `Install` (phase 3's secrets table).

**Secrets tab:**
- `Plan(ctx)`: `gopassinstall.Prepare`; no steps: `Manual` with the instructions in `Lines`; else `Lines` with the elevated commands first, `Elevated` set, and the id stored. It runs queries: the tab calls it asynchronously and cancellably, and calls no new `Plan` before the previous one returned (phase 2 rule).
- `Command(ctx)`: `<self> secrets install --expect-plan <id>` plus the same `--no-gpg`, `--via`, `--accept-agreements`, `--accept-repo-keys` and `--allow-elevated` the plan was made with (otherwise the id cannot match), cleaned environment; `Stdin`, `Stdout`, `Stderr` unset. No query. Error if `Plan` was not called. The tab's confirmation is the confirmation; sudo and managers still prompt in the child.
- The tab runs it through phase 2's own wrapper, `internal/tui/exec.go` (`tea.Exec`): the child's stdout is forced to the stderr terminal (never envmgr's stdout) and it waits for Enter after success or failure. All `Lines` are shown, scrollable, through the printable filter.
- Child exit codes: 0 finished; 3 "not finished: follow the instructions" (not a crash); 2 "nothing was installed (the plan changed or was refused); press i to review again"; 130 interrupted; anything else failed. Then the tab re-checks.
- In an elevated terminal the tab's `Plan` has no `--allow-elevated`, so what does not need elevation shows as instructions to use a normal terminal; the child never asks the extra question.
- **Wiring:** phase 2 declares `tui.Options.Installer` and copies it into the screen environment in `internal/tui/tui.go`; phase 5 does not edit that file or `exec.go`. Work package F sets the option in `commands/envmgr/tui/tui.go` with `gopassinstall.NewInstaller`, and adds the `i` key in `internal/tui/secrets_screen*.go` (phase 2 does not add it).

## 6. Security

Phase 4 section 6 applies. In addition:
- **Install only from the terminal, tray never, hook never.** Only `packages install`, `secrets install`, the wizard and the tab action reach `install.Run`.
- **A parent never installs** (constraint; source: the standing goal that remote command execution is out of scope, `.claude/docs/goals.md` section 2; also roadmap section 2): no remote operation; dependency test of phase 4 extended to `install` and `gopassinstall`; the remote adversarial tests run unchanged.
- **Removing a name never uninstalls [roadmap section 2]:** no driver has a remove method; a test asserts no argv contains `remove`, `uninstall`, `upgrade` or `-R` as a verb (apt's `--no-remove` allowed). Phase 5 has no removal at all. Phase 8 plans one explicit command, `packages release remove <name>`, which does not conflict with this rule if it stays as follows: it deletes only files listed in envmgr's own receipts, inside envmgr's tools folder; it never calls a package manager or touches anything one installed; nothing triggers it but that command (not editing a package file, a sync, the wizard, the tab, the tray or a parent). It is the only way envmgr removes an installed tool.
- **Someone else's file and `--catalog`** (section 2): confirmation by a person, no `--yes`, no `--expect-plan`, nothing unattended, no remembered groups. Only the `envmgr_catalogci` build lifts `--yes` for `--catalog`.
- **Repository files** (section 2): unreviewed installs only of approved entries from the unchanged file. This limits what a repository can **install**; linking its dotfiles still means trusting it (phase 3 section 7). Linked shell files can run anything later, approvals included.
- **sudo ticket and elevated terminals:** 3.5. Public examples and docs show neither `--expect-plan` nor `--catalog` in an unattended command.
- **Never installs a manager, bucket, remote, tap or repository** [roadmap: section 2, open decision 8 and "no extra repositories"].
- Root commands: fixed executable paths, validated ids, `--`, empty working directory, no envmgr-supplied environment.
- What a package does when installed (maintainer scripts, installers, choco and scoop scripts, brew casks) runs with the manager's rights. envmgr cannot restrict it; the plan and confirmation are the control. Say so in the docs.
- Install output is the manager's own and goes to the terminal untouched; envmgr stores no logs. Child processes inherit the user's other environment variables, possibly secrets from a shell that was not activated through envmgr.
- Downloaded and `--catalog` catalogs get the same validation, and the plan names the catalog and revision. A `--catalog` file also needs review (section 2). How far a downloaded catalog is trusted is phase 6's design; approvals still apply to it.
- A parent with `--allow-hosts` could redirect repository host names; signature checks of the managers are the protection (document).

## 7. Test plan

- **Unit with a fake runner:** every query table row and exit code; verification overrides; preflight refusals; one failure then continue; manager-wide stop; unknown presence runs nothing; sudo argv for root, user, no sudo, unattended; winget HRESULT comparison on 32 and 64 bit values; groups file; lock; `--expect-plan` mismatch.
- **Fake managers** (small Go program in `testdata`, as the fake gopass): real argv, working directory empty, environment cleaned when the active profile sets `PATH`, `SCOOP`, `APT_CONFIG`; stdin closed when unattended; Ctrl-C leaves the child to finish (Unix signal test).
- **Windows:** a fake `scoop.ps1` receives hostile-looking but valid and invalid arguments exactly; no `cmd.exe` in the process tree.
- **Wizard:** scripted asker; `Detect` with a runner that panics; `--plan` never calls `Run`; unattended rules; a held fake installer survives two signals.
- **Review rules:** each row of the section 2 table, for a hub-policy request, a file with `origin` at the default location (also moved and edited) and `--catalog` with names only; the engine refuses even when called directly; after `adopt` the file is unrestricted; `secrets install --expect-plan` still works when such a file exists.
- **Approvals:** no record; "no" records nothing; same hash with a new group; one blank line changed; CRLF checkout (still approved); same file, catalog id changed (asks again); `dotfiles pull` adding to a remembered group then `install --yes` (nothing, exit 3); `setup --yes --dotfiles <new> --groups base` (nothing, exit 3), also with a record for identical content; corrupt record; `ENVMGR_HOME` inside the repository; `--expect-plan` with one unapproved entry.
- **sudo ticket:** with a fake sudo that keeps a ticket file, a fake unelevated installer that runs `sudo -n` fails; `-k` runs after success, failure, manager stop, one and two interrupts and an error return; `-k` failing means no unelevated step.
- **Elevated Windows:** fake elevated machine: choco runs; without the extra confirmation or `--allow-elevated` no `PATH` or user-writable program starts, queries included; `--yes` and `--expect-plan` never ask; every line is marked.
- **Opt-ins and preflight:** dnf and pacman argv with and without `--accept-repo-keys`; unattended without it starts nothing; `preflightProven` false means no process.
- **CI build:** built with and without the tag, with and without `CI=true`; the release workflow does not mention the tag.
- **`--via`:** names only; blocked without a source; exit 2 with `--group`.
- **Content input:** `--yes` and `--expect-plan` refused; no groups or approval written; no retry or preview text says `packages install`.
- **Plan id:** adding `--refresh`, a changed sudo prefix or any changed action field changes `Prepared.ID()`; an unknown action kind runs nothing.
- **Exit codes and signals:** `Report.ExitCode` precedence over mixed items; a signal during the queries, at the confirmation and during an install.
- **Process move:** a secret read is still killed at its limit; `Attach` is never killed.
- **Adapters:** `Command` runs no query and repeats the flags of its `Plan`; tab text for child exits 0, 2, 3, 130 and 1; both adapters yield the same commands on every fixture.
- **TUI and gopass:** fake installer and fake runner; stdout stays empty (byte check); Debian fixture gives `Manual`; unrelated gopass.
- **CI:** section 1.1, in `.github/workflows/packages.yml` (separate from `ci.yml`). Normal tests never run a real manager: real jobs need `ENVMGR_TEST_PACKAGES=1` and run only on throwaway CI machines. **Never on a developer machine.**

| Mistake | Expected |
|---|---|
| `sudo envmgr packages install` | refused with the reason |
| pressing Enter at the confirmation | nothing runs, exit 0 |
| Ctrl-C at the sudo prompt | nothing more starts, remaining entries `not run`, exit 130 |
| wrong sudo password three times | elevated entries need a person, others continue, exit 3 |
| running twice in two terminals | the second exits 2 at once, naming the lock |
| `--yes` with winget needing agreements | listed, with the flag to add; exit 3 |
| `--yes --ask` or `--plan --print` | exit 2 |
| fresh container, no apt lists | message suggests `--refresh` |
| file edited between `--plan` and run with `--expect-plan` | exit 2, new plan shown |
| `--yes` or `--expect-plan` on a copied hub setup, or with `--catalog` | exit 2, says why; run it interactively |
| `install --plan` with nothing selected and nothing remembered | exit 2 with the group list, as `install` |
| no network | each entry fails with the manager's output; summary intact |

## 8. Work packages (exclusive file ownership)

| # | Task | Owns | Needs | Accept when |
|---|---|---|---|---|
| A | `internal/proc` | `internal/proc/**`; `internal/secrets/{proc_unix.go,proc_windows.go,command.go}` and the tests that name the moved types (`process_test.go`, `unit_test.go` if needed) | phases 2 and 4 merged | secrets tests and real gopass CI pass; the "must not change" list of 3.1 |
| B | Queries, preflight, verdicts | `internal/packages/manager/**` | phase 4, A | tables of 3.2-3.4 |
| C | Install engine, elevation, `sudo -k`, report, groups, review rules, approvals, CI build constant, plan id | `internal/packages/install/**` | B | section 7 unit and fake-manager tests |
| D | `packages install` command | `commands/envmgr/packages/**` (not `main.go`) | C; `internal/exitcode` merged | section 2 flags and exit codes |
| E | gopass install: core and tab adapter | `internal/packages/gopassinstall/**`, `commands/envmgr/secrets/install/**`, `commands/envmgr/secrets/secrets.go` | C, phase 2 `secretcheck`; `internal/exitcode` merged | section 5 cases |
| F | Tab action and its wiring | `internal/tui/secrets_screen*.go`, `commands/envmgr/tui/**` (not `internal/tui/tui.go` or `exec.go`) | E, phase 2 | stdout test; manual check recorded |
| G | Wizard step and gopass adapter | `internal/setup/steps/packages*.go` (with `packages_gopass.go`), `internal/setup/steps/secrets*.go`, the new `Inputs` fields in `internal/setup/*.go`, `commands/envmgr/setup/**` (flags, registration, `Secrets.Install`) | C, E, phase 3 | section 4 tables |
| H | CI | `.github/workflows/packages.yml`, `scripts/ci/packages/**` | D, E | section 1.1 green or gap recorded; manual list run or marked |
| I | Docs | `.claude/docs/{packages,secrets,tui,setup}.md`, `.claude/instructions/packages.md`, indexes, README, `CLAUDE.md`, `CHANGELOG.md`, roadmap | all | limits of 3.5, 3.6 and 6 written |

Order: A, B, C; then D and E in parallel; then F and G; then H and I.

## 9. Not included

Uninstall, upgrade, version pins; `add`, `remove`, `import`; installing any package manager, bucket, tap, PPA, repository or Flathub; scripts or manual entries run by envmgr; release downloads (phase 8); downloaded catalog (phase 6); hub setups (phase 7); zypper, apk, AUR, doas; rebooting; parallel installs; store setup and keys (phase 2); install from the tray or by a parent; envmgr receipts and `packages release remove` (phase 8); `packages import` (roadmap open decision 3, phase 4 open question 9); the `packages adopt` command (phase 4).

**Changes phase 8 will need here** (named by the phase 8 plan, which is recommended for postponement; **not designed here**): R1, a release identity in the approval record (an older envmgr that meets the new key then reads no approvals, which fails closed); R2, in phase 4, defining the `releases` key and `via: release` and showing them in `packages adopt`; R3, `--allow-releases`, `install.Options.AllowReleases` and `setup.Inputs.AllowReleases`.

## 10. Open questions for the owner

1. **Decision 6, sudo?** [recommend: visible `sudo` per command after listing all; `--print` as alternative; envmgr never touches the password]
2. **After envmgr's confirmation, pass the managers' yes flags?** One command per package would otherwise ask once per package. [recommend yes, with `--no-remove` and no `--allowerasing`, and `--ask` for those who want each prompt. The safer, noisier alternative is to ask by default: the user then sees every dependency change and key prompt]
3. **Licences:** only with `--accept-agreements`? [recommend yes]
4. **One command per package or one per manager?** [recommend per package: clear results and partial failure; slower]
5. **`gnupg` by default in `secrets install`?** [recommend yes when no `gpg` is found, `--no-gpg` to skip]
6. **Remember groups (decision 2)?** [recommend yes, as section 2]
7. **May the wizard install a package manager (decision 8)?** [recommend no]
8. **If CI cannot run winget, accept a recorded manual run to call the phase done?** winget is first in the Windows order. [recommend yes, repeated before each release that touches its driver]
9. **gopass on Debian and Ubuntu: offer nix or brew before the manual instructions?** The roadmap (section 6) says manual instructions there. [recommend yes when one of them is already installed: gopass's own builds there are checked by that manager; keep the Debian note visible]
10. **Approval of repository files: file hash plus resolved entries, recorded at a reviewed run?** Consequence: a fresh machine set up from your own dotfiles needs one reviewed run before any unattended install. [recommend yes; no flag that pre-approves a hash in version 1]
11. **`--accept-repo-keys` for dnf and pacman until key behaviour is known?** [recommend yes]
12. **`--allow-elevated` and a separate confirmation in elevated Windows terminals?** (phase 3 owner question 11 is the same) [recommend yes; the stricter alternative is to refuse with no override, which would break elevated CI runners]
13. **Build tag `envmgr_catalogci` as the only way to install unattended from a local catalog?** [recommend yes]

## 11. As built: deviations and additions (2026-11-29)

Checked against the code on `feature/phases-2-5`. Where this list and the sections above disagree, the code (and `.claude/docs/packages.md`) is right.

**Queries differ from the table of 3.2** (all now need positive evidence for "not installed"; any other answer is unknown, and unknown runs nothing):
- dnf: presence is `rpm -q --queryformat %{NAME}\n -- <id>` (exit 1 counts as "not installed" only with rpm's exact text and an empty stderr); the preflight is `dnf repoquery --quiet --cacheonly --queryformat %{name}\n -- <id>` (cache only).
- pacman: presence is the full listing `pacman -Qq` (no target), not `pacman -Q -- <id>`; any stderr text is unknown.
- brew: the full listing `brew list --formula|--cask -1`, not `--versions <id>`; `Warning:` lines on stderr are accepted.
- flatpak: the full listing `flatpak list --columns=application`, not `flatpak info <id>`.
- choco: `choco --version` (2.0 or newer, else unusable), `choco list <id> --exact --limit-output` and the `lib\<id>` folder must agree.
- winget: exit 0 counts only when the output holds the id as a word.
- The root managers' query tools get a fixed environment (`PATH=/usr/sbin:/usr/bin:/sbin:/bin`, `LC_ALL=C`), not the cleaned one.
- A manager is stopped for the run after two query failures in a row (3.2 said "first failure repeats").

**Preflights.** `*PreflightProven` constants exist as 3.4 says. Added: the build tag `envmgr_preflightprobe`, which treats them as proven so the container jobs can run the real preflights (I6, I7); tests fail if a release workflow, the `Makefile` or a release script mentions it. On 2026-11-29 the local container jobs proved them (I6 on Debian trixie and Ubuntu 26.04; I7 on Fedora 45 and Arch), and all three constants were set to `true` in that change. The engine's "not proven runs nothing" path is still tested, through a test-only switch (`Host.testUnproven`).

**nix presence.** An element without an attribute path counts as unknown only when its name or a store path's package name looks like the id (or it has no store path envmgr can read): the official `nixos/nix` image installs its whole base profile from store paths, which made every nix install fail in the container job.

**Execution.** Programs run through sudo (and by envmgr as root) get `/` as working folder and only `PATH` and `TERM`, not an empty temp folder (3.3). In an elevated Windows terminal each working folder is one only SYSTEM and Administrators may change. The unattended `sudo -n -l` check runs detached and so cannot see a ticket cached for the terminal: such entries are "needs a person" (3.5 [verify] resolved in the safe direction, not by measuring).

**choco.** Added: a fixed environment for every choco program (`chocoenv.go`), and a warning in every plan with a choco step that Windows PowerShell 5.1 always puts `Documents\WindowsPowerShell\Modules` first in `PSModulePath`, so a module there could be loaded as administrator (PowerShell's behaviour observed; choco's use of it inferred). envmgr cannot prevent it.

**Selection and flags.** Added: remembered groups are neither used nor saved with `--file` or `--catalog`; `--print` with `--json` is refused; `--expect-plan` without `--yes` needs a terminal (it replaces only envmgr's question). `secrets install` has no `--ask` or `--refresh`; its `--plan` output goes to stderr.

**Wizard.** The groups chosen at the attended `packages.groups` menu are saved as remembered groups too (section 4 said "save groups" without saying which). `--from` with a file that cannot be found is exit 2 before any step.

**gopass.** `gopassinstall` refuses again any plan that would use apt for gopass, or dnf outside Fedora. On Debian-family systems git is apt's (apt is proven): with sudo it can be installed while gopass stays manual (exit 3); without apt package lists git fails and nothing is installed (exit 1), and the hint says to run `sudo apt-get update` yourself.

**Links and drives.** As settled in S2 and S3, plus: Windows link targets that start with a single backslash (`\x`, NT-namespace forms) are refused. Still passing: reparse points `os.Readlink` cannot read, custom WSL mounts, a `subst` of a local folder.

**CI.** `.github/workflows/packages.yml` and `scripts/ci/packages/` implement section 1.1 (the flatpak job uses the user scope, not system scope with sudo; winget's job may fail with a GAP when winget is missing) and a local podman runner (`local-podman.sh`) for the Linux jobs. On 2026-11-29, in local podman containers (linux/amd64, images pinned in `images.sh`), `apt-debian`, `apt-ubuntu`, `dnf`, `pacman`, `nix`, `sudo-allowed`, `sudo-password` and `gopass-debian` passed (the dnf result covers Fedora only; `gopass-debian` ran before the preflights were set proven, and its checks were changed afterwards). The fixes those runs needed: the nix presence rule above, a retried result copy and "exit 0 without assertions is FAIL" in `container.sh`, `unzip -v` in `suite.sh`, `loglinelen=0` for sudo's log in `run-job.sh`. Never run: the GitHub workflow, `gopass-ubuntu`, the real-gopass jobs, the catalog sweep jobs, and the `brew`, `brew-linux`, `flatpak`, `choco`, `scoop` and `winget` jobs.

**Not reproduced.** A "could not be put under process control: Access is denied" failure was seen once in a test on a heavily loaded Windows machine and not reproduced in 30 repeats.

Note (2026-12-09): explained and fixed in `0c50a99`. The program had ended before `Track` assigned it to the job object (it is not started suspended), and Windows refuses that with `ERROR_ACCESS_DENIED`. `Track` now checks whether the process ended (its exit code, then a zero-time wait on its handle) and goes on without a job, so the exit code is kept; a running program that is refused is still an error (`.claude/docs/packages.md`, "The process runner").
