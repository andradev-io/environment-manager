# Plan: phase 4, catalog format, package file, `packages plan` with a built-in catalog

Status, 2026-11-29 (third update): **work packages A to F are built** (merged into `main` on 2026-11-30 in pull request 7; not released): the service `internal/packages` (`service.go`, check, adopt, presence, `--target`) and the commands `envmgr packages plan|search|check|adopt` and hidden `catalog validate|build` (F), which only read and report; nothing runs a package manager. **Not built:** G, the CI jobs `catalog-verify` and `plan-real` (the built-in ids are confirmed only by the spike); manager presence queries. Open items found while building F are in `.claude/docs/packages.md` ("To settle before phase 5 runs anything"); differences from this plan in section 14 (third update). The rest of this paragraph is the second update.

Status, 2026-11-29 (second update): **work packages A to E are built except `service.go`** (merged, not released): `internal/packages/pkgid`, `catalog` (types, `ParseIndex`, `Search`, `ParseSourceFile`, `ParseRetired`, `Validate`, `Build`, `Builtin` with the built-in catalog of 31 packages), `catalog/strictyaml` (the strict YAML reader, on `go.yaml.in/yaml/v3` v3.0.6, approved by the owner), `pkgfile` (`Parse`, `CheckPublishable`, `Adopt`, `Locate`, `Read`, `Hash`, `Select`), `manager` (install command builders), `plan` (`Build`, `ID`, renderers), `platform.DetectManagers` and `internal/execpath` (what exists and its rules: `.claude/docs/packages.md`). Not built: `internal/packages` (`Request`, `Service`), every command (F), the CI jobs `catalog-verify` and `plan-real` (G, so the built-in ids are confirmed only by the spike), presence queries. Nothing runs a package manager. Where the code differs from this plan, the code holds: see section 14. Earlier status: **proposed, not approved** (2026-11-28). Parent plan: `roadmap-setup-packages-secrets.md` sections 1-2. "Nothing is built" dates from before the update above. Install is phase 5 (`phase-5-package-install.md`). **Section 4 is the contract for phases 6-8.** Assumed merge order: phases 2, 3, 4, 5. Not all of phase 4 waits for that: work packages A, C and D need neither phase 2 nor 3; B needs both; E needs phase 3's `platform` (and B, so phase 2 too); F needs phase 3 (section 10).

Marks: **[decided]** confirmed by the owner: in the roadmap only the three bullets of section 5 (gopass first with other providers later; envmgr only reads secrets; a parent gets no access to secret references) · **[roadmap]** written in the roadmap, which marks it proposed or leaves it open, so not confirmed; followed here as a working constraint · **[proposed]** recommended here · **[verify]** not checked. "Docs" means read in official documentation on 2026-11-28 (section 12); no package manager was run for this plan. Everything unmarked in sections 2-7 is [proposed].

## 1. Goal and done-when

**Done when [roadmap, phase table]:** `envmgr packages plan` shows correct commands on each target OS.

**Smallest useful version** [proposed]: `plan` and `check` with the built-in catalog, the package file and its trust rules, the managers whose argv D3 has proven. `search`, `--target`, `--json` and the `catalog build|validate` commands can follow (the library behind `build` is still needed for the built-in index; `validate` and `build` must exist before phase 6), and so can `packages adopt` (without it a copied setup simply stays restricted). Never left out: id, name and file validation, the deny list, the cleaned environment, the `origin` rule.

| # | Testable statement [proposed] | Proof |
|---|---|---|
| D1 | For each platform fixture (section 9) the plan of a fixture package file equals a golden file: source choice, argv, elevation, reasons | unit tests, any OS |
| D2 | On real Linux, macOS and Windows, detection finds the OS, distro and usable managers, and only those | CI job `plan-real` |
| D3 | Every id in the built-in catalog exists in its manager's index, and the planned argv is accepted by the real manager in a no-change mode | CI job `catalog-verify` |
| D4 | `plan` installs nothing and writes nothing; it starts no process | test with a runner that panics; snapshot of `ENVMGR_HOME` |
| D5 | Hostile ids, names and files are rejected before any argv is built | table and fuzz tests |
| D6 | An older reader handles a newer index as section 4.5 says | fixture tests that stay in the repo forever |

D3 per manager (containers are throwaway; the verify commands may refresh their indexes):

| Manager | Where | No-change check [verify: each exact command is proven by writing this job] |
|---|---|---|
| apt | `debian:trixie`, `ubuntu:26.04` | after `apt-get update`: id is an exact line of `apt-cache pkgnames`; `apt-get install -s <argv ids>` exits 0 |
| dnf | `fedora` | `dnf install --assumeno` resolves, or `dnf repoquery` lists the exact name |
| pacman | `archlinux` | after a full `-Syu` of the container: `pacman -Si -- <id>`; `pacman -Sp -- <id>` |
| brew, brew-cask | `macos-latest` | `brew info --json=v2 --formula\|--cask <id>`; not disabled or deprecated |
| winget | `windows-latest` if `winget` is there; the runner image readme does **not** list it [verify] | `winget show --id <id> --exact --source winget`. Fallback: a script run on a real Windows 11 machine, result recorded in the PR |
| choco | `windows-latest` (listed on the image, docs) | `choco search <id> --exact --limit-output` |
| scoop | `windows-latest`, scoop installed by the CI script from a pinned commit | `<scoop>/buckets/<bucket>/bucket/<id>.json` exists |
| nix | `nixos/nix` | `nix eval nixpkgs#<attr>.name` |
| flatpak | Ubuntu runner (CI adds Flathub; envmgr never does) | `flatpak remote-info flathub <id>` |

All images and actions are pinned by digest. The job runs on changes to catalog or manager code and weekly (ids go stale: spike, alacritty cask disabled).

**CI cannot prove:** that anything installs (phase 5); winget if the runner has none; derivative distros (Mint, Pop, Manjaro), WSL, arm64 Linux/Windows, Intel macOS, immutable distros: these are fixtures only.

## 2. What the user sees

```
envmgr packages plan [name...] [--group g]... [--file f] [--catalog index.json]
                     [--target os/arch[:distro[:version]]] [--managers a,b] [--json]
envmgr packages search <text>
envmgr packages check [--file f] [--public] [--catalog index.json]    # validate only
envmgr packages catalog build <dir> -o index.json --id <catalog id> --revision <n>
       --generated <RFC 3339> [--commit <sha>] [--retired <file>]     # for the catalog repo (hidden)
envmgr packages catalog validate <dir> [--retired <file>]             # same
envmgr packages adopt [--file f]                                      # make a copied setup your own (4.4)
```

```
Package file: ~/dotfiles/.envmgr.packages.yaml
Machine: linux/amd64, ubuntu 26.04 (like debian), WSL
Managers: apt, flatpak (user, flathub)      Not usable: nix (not found)

  git        present       git found at /usr/bin/git
  ripgrep    install       apt      sudo /usr/bin/apt-get install --no-remove -y -- ripgrep
  firefox    install       flatpak  flatpak install --user -y flathub org.mozilla.firefox
  my-tool    install       apt (from your file)  sudo /usr/bin/apt-get install --no-remove -y -- my-tool-pkg
  gopass     manual        not run by envmgr: Debian and Ubuntu "gopass" is another program. https://...
  docker     skipped       limited to darwin in the file
  yazi       blocked       needs nix or brew; neither is installed. https://brew.sh

4 to run (2 need sudo), 1 present, 1 manual, 1 blocked, 1 skipped. Nothing was run.
```

- With no `--group` and no names, `plan` shows every group.
- `[name...]` needs no package file: catalog names work on their own (what phase 6 CI uses). If a package file is given or found, a name is looked up in it first (3.2).
- `--target` simulates a machine: no detection, nothing is "present", the header says **SIMULATED**. `--managers` lists what it has (default: the target's native manager, or brew / winget).
- Exit 0: plan computed (manual and blocked entries included). Exit 1: invalid file or catalog, unknown group, unknown package name. Exit 2: bad flags, returned as `*exitcode.Error` (`internal/exitcode`, phase 3). The wizard reports an invalid file differently (phase 5 section 4).
- `check` and `plan --catalog` check names against that index; without the flag, against the built-in catalog. `catalog build` never reads the clock or git: `--id`, `--revision` (1 or more) and `--generated` are required, `--commit` defaults to empty, so the same input gives the same bytes. `--retired` names the retired-names list (4.3).
- `adopt` needs a terminal on stdin and stderr, has no `--yes`, `--expect-plan` or `--catalog` (exit 2 otherwise). Exit 0: adopted, "no", or nothing to adopt; 1: invalid file or the file changed while shown.
- A plan of someone else's file (4.4, effective policy `Public`) says so in its header, with the origin when known: `Setup: hub:ana/work (not reviewed by envmgr)`.
- Report on stdout; warnings on stderr. `packages` never prints shell code for evaluation.

Statuses: `install`, `present`, `manual`, `blocked` (with reason and what to do), `skipped` (filtered), `unknown` (name in neither catalog nor mapping).

**Not in phase 4:** `status`, `add`, `remove` (open question 3). Phase 4 "present" means **binary found** only; phase 5 adds manager queries, and until then the footer says so.

## 3. Design

### 3.1 Layout

| Package | Content |
|---|---|
| `internal/packages/pkgid` (new, leaf) | manager keys, id/name/bucket validation, deny list, safe display text |
| `internal/packages/catalog` (new) | types, strict YAML reader, index reader and builder, embedded built-in catalog (`builtin/packages/*.yaml`, generated `builtin/index.json`) |
| `internal/packages/pkgfile` (new) | package file parsing, policy (private/public), location |
| `internal/packages/manager` (new) | one file per manager: capabilities and argv builders (phase 5 adds queries and exit codes) |
| `internal/packages/plan` (new) | pure planner and renderers |
| `internal/packages` (new) | facade used by the command, the wizard and `secrets install`: `Request`, `Service` |
| `internal/platform` | **created and defined by phase 3** (section 3.5 there: `Machine{OS, Arch; Distro; WSL; Privilege; Shells; Warnings}`). Phase 4 adds `managers.go` (`ManagerInfo`, `DetectManagers`) and `testdata`, and no field on `Machine`. `Shells` and `Warnings` are empty on simulated `--target` machines |
| `internal/execpath` (new) | `findExecutable` and env helpers moved out of `internal/secrets/environ.go:89-204` (line numbers from before phase 2); secrets then imports it. Callers to change are listed in work package B |
| `commands/envmgr/packages/{plan,search,check,catalog,adopt}` | cobra wiring (`instructions/add-subcommand.md`), registered in `commands/envmgr/envmgr.go:83-109` |

New dependency: a YAML library (`go.mod` has none). Recommend `go.yaml.in/yaml/v3` [verify: maintenance, license, duplicate-key rejection]. JSON stays standard library.

### 3.2 Signatures

```go
package pkgid
type Manager string
const (
	Apt Manager = "apt"; Dnf Manager = "dnf"; Pacman Manager = "pacman"
	Brew Manager = "brew"; BrewCask Manager = "brew-cask"
	Winget Manager = "winget"; Scoop Manager = "scoop"; Choco Manager = "choco"
	Nix Manager = "nix"; Flatpak Manager = "flatpak"
)
func Known(m Manager) bool
func ValidName(s string) bool                 // catalog and group names
func CheckID(m Manager, id string) error
func CheckBucket(s string) error
func CheckBinary(s string) error
func Denied(m Manager, id string) (reason string, ok bool)
func CheckText(s string, max int) error       // no control, format or bidi characters

package catalog
type When struct{ OS, Arch, Distro []string; MinVersion map[string]string }
type Source struct {
	ID, Bucket string; Binaries []string; When When; Requires []string
	SharedWith []string      // source files only, checked by validate and build (4.3); not in the index
}
type Manual struct{ When When; Note, URL string }
type Package struct {
	Name, Description, Homepage, Repository string
	Binaries []string
	Sources  map[pkgid.Manager][]Source // first matching variant wins
	Manual   []Manual
	NeedsNewer []string                 // why parts were skipped
}
type Catalog struct{ Schema int; ID string; Revision int64; Packages map[string]Package }
type Warning struct{ Package, Source, Reason string }
func ParseIndex(r io.Reader) (*Catalog, []Warning, error)   // tolerant per section 4.5
func ParseSourceFile(name string, data []byte) (Package, error) // strict
type Meta struct{ ID string; Revision int64; Generated time.Time; Commit string }
type Retired struct{ Name, Reason string }
func ParseRetired(data []byte) ([]Retired, error)            // strict
func Validate(dir fs.FS, retired []Retired) error            // every rule of 4.3
func Build(dir fs.FS, meta Meta, retired []Retired) ([]byte, error) // Validate, then deterministic output
func Builtin() *Catalog
func (c *Catalog) Search(text string) []Package

package pkgfile
type Policy int
const ( Public Policy = iota; Private ) // zero value is the strict one
type Mapping struct{ ID, Bucket string }
type Item struct {
	Name string; OS, Arch, Distro []string; Via pkgid.Manager
	Map map[pkgid.Manager]Mapping; Binaries []string; Line int
}
type FileOrigin struct{ Ref string; OwnerID int64 } // the file's "origin" key (4.4)
type File struct {
	Version int; Description string
	Origin *FileOrigin           // present: the effective policy is Public
	Effective Policy             // the caller's policy, lowered to Public when Origin is set
	Prefer map[string][]string; Groups []Group // file order kept
}
type Group struct{ Name string; Items []Item }
func Parse(data []byte, p Policy) (*File, error) // error names line and key
func CheckPublishable(data []byte) error         // Public, plus the publication rules of 4.4
func Adopt(data []byte) ([]byte, error)          // removes the origin line, changes nothing else
func Hash(data []byte) string                    // sha256 hex after removing a BOM and turning CRLF into LF
func (f *File) Select(groups, names []string) ([]Item, error) // dedupes; conflicts are errors
type OriginKind string // "" (unknown), "path", "dotfiles", "home", "hub", "url"
type Origin struct{ Kind OriginKind; Ref string; OwnerID int64 } // Ref is untrusted text: CheckText
type Location struct{ Path string; Origin Origin; Ignored []string }
func Locate(explicit, dotfilesDir, home string) (Location, error)

package platform // additions
type ManagerInfo struct {
	Manager pkgid.Manager; Path string; Usable bool
	Why, HowTo string          // why not usable; official instructions URL
	Buckets []string           // scoop
	FlatpakScope string        // "user" or "system": where flathub is configured
}
func DetectManagers(m Machine, env []string, fsys Probe) []ManagerInfo // files only, no process

package manager
type Mode struct{ Unattended, Ask, AcceptAgreements, AcceptRepoKeys bool }
type Command struct{ Path string; Args []string; Env []string; Elevate bool; Notes []string }
type Driver interface {
	Name() pkgid.Manager
	NeedsRoot() bool
	Install(info platform.ManagerInfo, s catalog.Source, mode Mode) (Command, error) // re-runs CheckID
}

package plan
type Status string
type Entry struct {
	Name string; Status Status; Manager pkgid.Manager; ID, Bucket string
	Source string            // where the id came from: "catalog", "file"
	Action *Action           // set only when Status is install
	Reason, HowTo string; Manual []catalog.Manual; FoundAt string
}
type ActionKind string
const ActionCommand ActionKind = "command" // phase 8 adds "release" and its own payload field
type Action struct{ Kind ActionKind; Command *manager.Command }
func (a Action) Canonical() ([]byte, error) // kind and every payload field; an unknown kind is an error
type Plan struct {
	Machine platform.Machine; Simulated bool; Entries []Entry
	ThirdParty bool          // a package file was read and its effective policy is Public
	LocalCatalog bool        // the catalog came from --catalog
	FileOrigin pkgfile.Origin
	FilePath, FileHash string // resolved path and pkgfile.Hash of the file read; empty when none
	RepoFile bool            // the file belongs to the registered dotfiles repository (below)
}
func (p Plan) NeedsReview() bool // ThirdParty || LocalCatalog
type Presence interface{ Find(item string, binaries []string) (path string, ok bool) }
func Build(in Input) (Plan, error) // pure: Input{File, Items, Catalog, Machine, Managers, Presence, Mode}
func (p Plan) ID() string          // sha256 over the ordered Canonical() of every action, each with its entry name

package packages
type Request struct {
	File string; Groups, Names []string
	Content []byte           // [proposed, for phase 7] package file bytes that are not on disk; excludes File
	Policy pkgfile.Policy    // trust of an explicit File; the zero value is Public
	Origin pkgfile.Origin    // where an explicit File came from; the zero value is unknown
	CatalogPath string; BuiltinOnly, IgnoreFile bool
	Via pkgid.Manager        // names only: use this manager (phase 5 "secrets install --via")
}
type Service struct{ HomeDir string; Environ []string; /* injectable detect, runner */ }
func (s *Service) Plan(ctx context.Context, r Request, m manager.Mode) (plan.Plan, []string, error)
```

- **Trust in a `Request`:** `Policy` and `Origin` describe an explicit `File`. A command sets `Private` only for a local path the person typed; a caller that forgets gets `Public`. With `File` empty, `Service` locates the file (4.4) and assigns `Private` itself. In both cases the file's own `origin` key (4.4) can only lower the policy to `Public`, never raise it.
- **Repository file** (`RepoFile`, whatever the policy): the resolved path (symlinks followed; case-insensitive on Windows) is inside the registered dotfiles repository, or the path given is, or lies inside, a destination in the dotfiles applied record (`internal/dotfiles/state.go:22-34`, copy mode included). A repository can change under the person (`dotfiles pull`), so phase 5 asks for approval before installing from it unreviewed.
- **`BuiltinOnly` with `CatalogPath`** is an error.
- **Content input** [proposed; phase 7 uses it so that a fetched setup is never stored as a file]. `Content != nil` replaces the file: nothing is located, and no file or `origin` record on disk is read for it. It is only for fetched content, so it **must** come with `Policy: Public` and an `Origin` whose `Kind` is `hub` or `url` with a non-empty `Ref`. `Private`, an unknown or local kind, or `Content` together with `File`, `IgnoreFile` or `BuiltinOnly` is an error (empty content is an invalid file). So `Plan.ThirdParty` and `NeedsReview()` are always true; `RepoFile` is false, `FilePath` empty, `FileHash` = `pkgfile.Hash(Content)` for display only, and `FileOrigin` = `Request.Origin`. With no path and a plan that needs review, it can never be approved. The same size, YAML and `Public` rules apply as to a file; publication rules (4.4) are the hub client's check, made before. `Names` are looked up in the content, then in the catalog. `Service.Plan` writes nothing and does not modify the slice. Building it: [proposed] with work package E here (the phase 7 plan lists it as its work package N and says it is best done while phase 4 is built); then N is only a check.
- **Names:** with `Names` and no `IgnoreFile`, each name is looked up in the package file (given or located) and then in the catalog, so mappings apply; with no file, in the catalog alone. A file that was read counts for `ThirdParty` even if no name came from it. With `IgnoreFile` no file is read and `ThirdParty` is false (`secrets install`).
- **Actions:** version 1 has one kind, `command`; `manager.Driver` builds commands only. A release (phase 8) is another kind, not a `Driver`. Every consumer (planner output, `--print`, installer, wizard preview) switches on `Kind`, and treats an unknown kind as an error that runs nothing. `--json` writes `"action": {"kind": "command", "command": {...}}`.

### 3.3 Detection

- **OS and arch:** `runtime.GOOS` / `GOARCH`. An emulated binary (amd64 on arm64) reports its own arch; document it.
- **os-release** (docs: freedesktop): `/etc/os-release`, else `/usr/lib/os-release`, never merged. Parse as data, never source it: `KEY=value`, single or double quotes, backslash escapes. Use `ID` (default `linux`), `ID_LIKE` (space list, closest first), `VERSION_ID` (optional; missing on rolling distros).
- **WSL:** Linux, with `WSL=true` when `/proc/sys/kernel/osrelease` contains `microsoft`, any case (`helpers/os.go:26-29` is case-sensitive). Only Linux managers are considered. In PATH searches skip Windows drive mounts (`/mnt/<letter>/`) and `*.exe`, or a Windows `git` counts as present [verify: custom `automount.root`].
- **A native manager is usable only if the distro family matches and the fixed binary exists.** `apt`: `ID` or `ID_LIKE` has `debian` or `ubuntu`. `dnf`: `fedora`, `rhel`, `centos`. `pacman`: `arch`. A stray `apt-get` elsewhere, or a game called `pacman` on Ubuntu, is never used.
- Not usable, with explanation: `/run/ostree-booted` (dnf on immutable Fedora); read-only system (SteamOS pacman) [verify how to detect]; NixOS: no native manager, nix only, with a note that profile installs sit beside the declarative config; zypper and apk found: "envmgr cannot use it yet"; Windows Termux, Android, FreeBSD: unsupported.
- **Executable paths.** Commands that will run as root use fixed paths only (`/usr/bin/apt-get`, `/usr/bin/dnf`, `/usr/bin/pacman`), never PATH. Others: known locations first (`/opt/homebrew/bin/brew`, `/usr/local/bin/brew`, `/home/linuxbrew/.linuxbrew/bin/brew`; `%LOCALAPPDATA%\Microsoft\WindowsApps\winget.exe`; `%ProgramData%\chocolatey\bin\choco.exe`; `<SCOOP or %USERPROFILE%\scoop>\apps\scoop\current\bin\scoop.ps1`), then `execpath` over the cleaned PATH (absolute entries only, `internal/secrets/environ.go:93-103`).
- **winget alias trap:** `winget.exe` in WindowsApps is an app execution alias. Since Go 1.23 such reparse points report `os.ModeIrregular` (Go issue 61893, from release notes). Checked 2026-11-28 on one Windows 11 machine with a standard-library program (Go 1.25.1): `os.Stat` of the alias reports irregular, not regular, size 0. `isExecutableFile` requires `IsRegular()` (`environ.go:136-142`), so the moved code would not find it. `execpath` therefore gets an explicit alias case **for winget's one fixed path only**; the general filter stays, so the `python` Store stubs do not count as present. This was not tested for the released gopass lookup, and nothing here says it is affected. Work package B starts with this [verify the same on a CI Windows image, and that the alias starts through `exec.Command`].
- **flatpak:** usable only if a remote named `flathub` already exists (read the installation's `repo/config`) [verify]. envmgr never adds it.
- **scoop:** list `buckets/` folders. A missing bucket blocks the source with "run `scoop bucket add extras` yourself" [roadmap: no extra repositories].

### 3.4 Source choice [roadmap order: file override, user `prefer`, OS default, pinned release (later), else manual]

1. Item filters (`os`, `arch`, `distro`) do not match: `skipped`.
2. `via: m`: only `m` (mapping, else catalog). Not usable or no source: `blocked`. No fallback.
3. **File override:** mappings whose manager is usable; several are ordered as in step 4.
4. Candidates are usable managers in the order: `prefer[os]`, then the OS default not already listed. `prefer` orders, it does not exclude.
5. First candidate with a catalog source whose `when` matches and that is not denied.
6. Nothing: `blocked` if a source would work with a manager that is missing (name them, with official URLs [roadmap section 2 and open decision 8: explain, never install a manager]); else `manual` with the catalog notes; else `manual` "no source known"; a name in neither: `unknown`.

Tokens in `prefer`: manager keys; `native` (the distro's manager, Linux only); `brew` means formula then cask; `release` is accepted and ignored, permanently (4.4). Defaults: linux `[native, nix, flatpak, brew]`, darwin `[brew]`, windows `[winget, scoop, choco]` (roadmap sample; choco last).

### 3.5 Planned argv (phase 4 builds it, phase 5 runs it)

One command per package. Default = after envmgr's own confirmation; **U** = added by `--yes` (unattended). `--ask` removes the yes flags, `HOMEBREW_NO_ASK` included. A flag that accepts a licence or agreement is added **only** by `--accept-agreements`. **dnf and pacman** [proposed]: until it is known whether their yes flag also accepts a repository signing key [verify], `-y` and `--noconfirm` are added **only** with `--accept-repo-keys`, attended or not; without it a person answers the manager's own questions, and an unattended run does not run these entries (phase 5).

| Manager | argv | Notes |
|---|---|---|
| apt | `apt-get install --no-remove [-y] -- <id>` | `--no-remove` aborts instead of removing (docs). `-y` unless `--ask`. `--` support [verify] |
| dnf | `dnf install [-y with --accept-repo-keys] -- <id>` | never `--allowerasing`. dnf4 and dnf5; `--` [verify] |
| pacman | `pacman -S --needed [--noconfirm with --accept-repo-keys] -- <id>` | never `-Sy` (partial upgrade, Arch policy [verify wording]). `--` [verify] |
| brew | `brew install --formula <id>`; env `HOMEBREW_NO_INSTALL_UPGRADE=1`, `HOMEBREW_NO_INSTALL_CLEANUP=1`, `HOMEBREW_NO_ASK=1` | without the first, install upgrades an outdated formula (docs). Auto-update left to the user |
| brew-cask | `brew install --cask <id>` | same env |
| winget | `winget install --id <id> --exact --source winget --no-upgrade`; U: `--silent --disable-interactivity`; agreements: `--accept-package-agreements --accept-source-agreements` | flags: docs |
| scoop | `powershell.exe -NoProfile -NonInteractive -File <scoop.ps1> install <bucket>/<id>` | never `cmd.exe`, never `.cmd`. `-NonInteractive` only for U. Execution policy is never overridden |
| choco | `choco install <id> --no-progress`; `-y` only with agreements | `-y` also accepts licences (docs), so it needs `--accept-agreements` |
| nix | `nix --extra-experimental-features "nix-command flakes" profile install nixpkgs#<attr>` | `install` is an alias of the newer `add` (docs) and exists on older nix [verify]. Unfree packages fail; envmgr sets no override |
| flatpak | `flatpak install --user\|--system [-y] [--noninteractive (U)] flathub <id>` | scope = where flathub is configured, user first (docs: default is system) |

## 4. Contract: catalog and package file formats

Phases 6-8 build on this section. Changing it after release follows 4.5.

### 4.1 Common rules

- **Names** (package and group): `^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9])?$`, no `..`. Names are stable ids: renaming breaks users' files. Aliases are not in version 1.
- **Platform values:** `os`: `linux`, `darwin`, `windows`. `arch`: `amd64`, `arm64`, `386`, `arm`, `riscv64`. `distro`: `^[a-z0-9._-]{1,32}$`; matches `ID`, or any `ID_LIKE` entry. In a `when`, all present keys must match (AND); values inside a list are alternatives (OR).
- **`minVersion`** (`{ubuntu: "24.04", debian: "13"}`, linux only): compared with `VERSION_ID`, numeric dot segments, only for the key equal to `ID`. If `ID` is not a key (derivative with its own numbering, rolling distro, no `VERSION_ID`), the entry does **not** match.
- **Binaries:** `^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`, a bare name, no path, no extension on Windows. Used **only** to look for a file; envmgr never runs a binary because a catalog or file names it.
- **Display text:** UTF-8, one line, no control, format or bidi characters (Unicode Cc, Cf). `description` ≤ 200, `note` ≤ 500.
- **URLs** (`homepage`, `repository`, manual `url`): `https` only, ≤ 300 bytes, printable ASCII only (percent-encode the rest), no backslash, no user info, **no port** (not even a bare `:`). The host is an ASCII DNS name, checked after lowercasing: two or more labels of `[a-z0-9-]` (1-63, no leading or trailing `-`), **no label starting `xn--`**, the last label starting with a letter, no trailing dot. This refuses IP literals in every spelling, internationalized and punycode hosts (homographs), and `localhost`. ASCII lookalikes (`0wner`) still pass; review catches those. Shown, never opened or fetched. The only planned exception is `sources.release` asset URLs (4.6, phase 8).
- **YAML** (hand-written files): UTF-8 (BOM allowed, UTF-16 rejected), one document, ≤ 256 KiB (public: 64 KiB), no anchors, aliases, merge keys or explicit tags, no duplicate keys. Every string must resolve as a YAML string (`1.0` unquoted is an error: "quote it").

### 4.2 Package ids (untrusted input that ends on a command line)

All: ASCII, 1-128 bytes (flatpak 255), first character a letter, digit or (nix only) `_`, no space, no `..`, none of ``/ \ : = # @ % ! ^ & | < > * ? [ ] { } ( ) ; $ ' " ` ,`` unless the row allows it. Starting with `-` is therefore impossible (option injection). Readers may only **widen** these in a new release; the catalog must not use a widened form without a `requires` token.

| Key | Pattern | Also refused, and why |
|---|---|---|
| apt | `^[a-z0-9][a-z0-9+.-]+$` | trailing `-` (means remove, docs). See phase 5 on the regex fallback for names with `.` |
| dnf | `^[A-Za-z0-9][A-Za-z0-9._+-]*$` | suffix `.rpm` (local file install); `/` blocks URLs and file provides, `@` groups, globs (docs) |
| pacman | `^[a-z0-9][a-z0-9@._+-]*$` (`@` allowed after the first) | `/` (repo/package), suffix `.pkg.tar.*` |
| brew, brew-cask | `^[a-z0-9][a-z0-9@._+-]*$` (`@` after the first) | `/` (a `user/repo/name` form reaches a third-party tap [verify: auto-tap]), suffix `.rb`, `.json` |
| winget | `^[A-Za-z0-9_+-]+(\.[A-Za-z0-9_+-]+){1,7}$` | Store ids (no dot). Stricter than winget's own schema [verify no needed id has other characters] |
| scoop | `^[A-Za-z0-9][A-Za-z0-9._+-]*$`; bucket `^[A-Za-z0-9][A-Za-z0-9-]{0,31}$`, separate field | `/`, `@version`, suffix `.json` (URL and local manifest install, docs) |
| choco | `^[A-Za-z0-9][A-Za-z0-9._-]*$` | `all`; suffix `.config`, `.nupkg`, `.nuspec` (read as files, docs) |
| nix | attribute path: `^[A-Za-z_][A-Za-z0-9_+-]*(\.[A-Za-z_0-9][A-Za-z0-9_+-]*)*$` | `#`, `:`, `/`, `^`; envmgr writes `nixpkgs#` itself |
| flatpak | `^[A-Za-z_][A-Za-z0-9_-]*(\.[A-Za-z_][A-Za-z0-9_-]*){2,}$` | suffix `.flatpakref`, `.flatpak`, `.flatpakrepo` (docs) |

**Reserved keys:** `zypper`, `apk` (not supported yet), `release` (phase 8). Strict readers reject them in hand-written files today (`release` in `prefer` excepted).

**Deny list** (in code, applies to catalog and private mappings, cannot be overridden): `apt: gopass` ("the Debian and Ubuntu package of this name is an unrelated tool"; the fact is from the gopass spike, never installing it is [roadmap section 6]). New entries ship with releases.

### 4.3 Catalog source file (the catalog repo: one file per package)

`packages/<name>.yaml`; the file name must equal `name`.

```yaml
schema: 1                      # required
name: bat                      # required
description: cat with syntax highlighting   # required
homepage: https://github.com/sharkdp/bat    # required
repository: https://github.com/sharkdp/bat  # optional
binaries: [bat]                # may be empty (no binary check possible)
sources:                       # key: manager; value: one object or a list of variants, first match wins
  apt:    {id: bat, binaries: [batcat]}      # per-source override of binaries
  dnf:    {id: bat}
  pacman: {id: bat}
  brew:   {id: bat}
  winget: {id: sharkdp.bat}
  scoop:  {id: bat, bucket: main}            # bucket required for scoop
  choco:  {id: bat}
  nix:    {id: bat}
manual:                        # optional; shown, never executed [roadmap; open decision 4]
  - when: {distro: [example]}
    note: See the project's installation page.
    url: https://github.com/sharkdp/bat#installation
```

Source object keys: `id` (required), `bucket` (scoop only), `binaries`, `when` (`os`, `arch`, `distro`, `minVersion`), `requires`, `sharedWith` (below). A package needs at least one source or one manual entry. **Strict: any unknown key is an error.**

**Rules over the whole catalog**, enforced by `catalog validate` and `catalog build` on source files (not by the index reader):

- **Windows device names:** a package name whose part before the first `.` is `con`, `prn`, `aux`, `nul`, `com0`-`com9` or `lpt0`-`lpt9` is refused (the file `nul.yaml` cannot be checked out on Windows).
- **Lookalike names:** two names that are equal after removing `.`, `_` and `-` are refused (`rip-grep`, `ripgrep`).
- **One id, one package:** the same (manager, bucket, id) may not appear in two packages; compared case-folded for winget, scoop and choco. `brew` and `brew-cask` are different managers, the same id in two scoop buckets is two ids, and variants inside one package may repeat an id. One package that ships several tools on every manager is **one entry** with several `binaries`. The legitimate exception is a tool that is its own package on one manager and bundled with another tool elsewhere (for example `npm`, separate on some distros and part of `node` in brew [verify]): each of the two sources lists the other package in `sharedWith: [name]`. One-sided, unknown or unused names there are errors, so a reviewer sees every shared id. If both are planned, the command appears under both entries; the second run changes nothing and each is verified on its own.
- **Retired names:** `--retired <file>` (in the catalog repo `policy/retired.yaml`) is strict YAML, `schema: 1` and `retired: [{name, reason}]`. A package whose name equals a retired one, also after removing `.`, `_`, `-`, is refused: a removed name never comes back as another program. The list is not part of the index. The built-in catalog keeps its own. Detecting that a package was deleted without being retired needs the previous revision and is phase 6's repository check.

Source policy, also enforced by `catalog validate` [roadmap: no community scripts, no extra repositories]: no field exists for scripts, commands, arguments, environment variables, repository or key URLs, taps or PPAs; scoop buckets only `main` or `extras`; flatpak means Flathub; nix means `nixpkgs`; winget means the `winget` source; no AUR; choco means the user's configured sources.

**What `release` may contain.** In version 1: nothing. `sources.release` in a source file is an error, and index readers skip it without decoding (4.5). When phase 8 defines it, it may describe only **downloading and unpacking**: a version; per platform (os, arch, libc) an `https` URL, `sha256` and `size` (both required), an archive format, and the files to take out (path inside the archive, binary name). It may never hold scripts, commands, arguments, environment variables, post-install steps, services, elevation or a destination path. No package file, private or public, carries any of these.

### 4.4 Package file `.envmgr.packages.yaml`

```yaml
version: 1                     # required
description: my workstation    # optional
prefer:                        # optional, per OS
  linux:   [native, nix, flatpak]
  darwin:  [brew]
  windows: [winget, scoop, choco]
groups:                        # required, at least one
  base: [git, ripgrep, neovim]
  dev:
    - go
    - docker: {os: [linux, darwin]}
  desktop:
    - firefox: {via: flatpak}
  work:
    - my-tool: {apt: my-tool-pkg, binaries: [mytool]}
    - other:   {scoop: {id: other, bucket: my-bucket}}
```

An item is a name, or a map with exactly one key (the name) whose value is a map of options.

| Key | Private | Public |
|---|---|---|
| `version`, `description`, `groups`, `prefer` | yes | yes |
| `origin` | makes the whole file `Public` | allowed in a local copy; **refused for publication** |
| item name | catalog or mapped | **catalog name only** (checked against the catalog by `check --public`) [roadmap] |
| item `os`, `arch`, `distro`, `via` | yes | yes (`via` is a closed set) |
| item `<manager>`: id, or `{id, bucket}` | yes | **no** [roadmap] |
| item `binaries` | yes | **no** |
| anything else | error | error |

- There is no place for environment variables, hosts entries, secret references or free settings [roadmap]. `version:` on an item is rejected with "version pinning is not supported" (open decision 5).
- Private scoop mappings may name any bucket that the user has already added.
- Limits: 100 groups, 1000 items (publication: 50 and 500).
- A mapping replaces the catalog source **for that manager only**; the entry is shown as "from your file". A mapped name outside the catalog has no binaries unless given.
- The same name in two selected groups with different options is an error.
- **`release`:** the token `release` in `prefer` is accepted in every file and has **no effect, in this and every later version**. So a file that was published, or copied, never starts downloading releases because envmgr was upgraded or the file was adopted. Phase 8 needs a **new opt-in key**; the top-level key `releases` is reserved for it: an error in version 1, and **never allowed in `Public`**. `via: release` is an error in version 1; phase 8 may allow it in `Private` only.

**Publication rules** (`check --public`, `pkgfile.CheckPublishable`, hub CI and the hub client): everything `Public` requires, and also no `origin` key, no YAML comments anywhere (free text that gets published) **[proposed; the phase 7 plan agrees]** [verify the YAML library reports every comment; otherwise a scanner of our own], ≤ 64 KiB, 50 groups, 500 items. A local copy parsed as `Public` may hold comments.

**Trust is decided by the caller and can only be lowered by the file** (`Request.Policy` and `Request.Origin`, 3.2; zero values are `Public` and unknown). `Private`: a local path given by the user, the registered dotfiles repository, `ENVMGR_HOME`. `Public`: everything fetched from a hub or any URL. Phase 7 must parse what it fetches with `pkgfile.Public` and check it with `CheckPublishable`. A cloned dotfiles repository that is not the user's own can map to any package of the configured repositories: the plan shows "from your file" ids, and phase 5 asks for approval before an unreviewed install.

**`origin`: a copy stays `Public` wherever it goes.** Trust must not rise because a file was moved, committed or edited, so the mark travels inside it:

```yaml
version: 1
origin: {ref: "hub:ana/work", ownerId: 123}   # one line, at the top level
groups:
  base: [git, ripgrep]
```

- Keys: `ref` (required, quoted, display-text rule, ≤ 200) and `ownerId` (optional positive integer). Strict. It must be written as **one line** in this flow form.
- A file with `origin` is parsed with the `Public` rules, whatever the caller or location says. A mapping or `binaries` added to it is an error that names `envmgr packages adopt`. Editing, renaming or moving the file changes nothing.
- It only lowers trust: no key or value in a file ever raises it.
- **Whoever makes a copy of a fetched setup must write this line** (phase 7: every copy, `--as` included, and `update`). It must not be in a published file. Phase 4 already reads it, so every released envmgr that reads package files honours it.
- **`envmgr packages adopt`** is the only way envmgr removes it. It shows the whole file: every group and item, those filtered out on this machine included, with their filters; for this machine the resolved manager, id and command; `prefer`; and `ref` and `ownerId`. A person confirms (default no). It then removes that one line and nothing else (`pkgfile.Adopt`), atomically, and refuses if the file changed since it was shown. From then on the caller's or location's policy applies. Adopting installs nothing and approves nothing (phase 5 approval still applies to a repository file).
- Limits: a person can delete the line in an editor; that is their own act, and envmgr cannot tell. A file saved by hand from a web page has no `origin` and is judged by its location.

**Location [open decision 1, proposed]:** `--file`; else `<registered dotfiles repo>/.envmgr.packages.yaml`; else `<ENVMGR_HOME>/.envmgr.packages.yaml`. If both defaults exist the dotfiles one wins and a note names the ignored one. An explicit or found file that is invalid is an error, never a fall-through. None: a message with a starter example.

### 4.5 Built index, versioning, forward compatibility

JSON, produced by `catalog.Build` (sorted keys, same input gives the same bytes):

```json
{"schema": 1, "catalog": "envmgr-builtin", "revision": 1,
 "generated": "2026-11-28T00:00:00Z", "commit": "",
 "packages": {"bat": {"description": "...", "homepage": "https://...", "repository": "https://...",
   "binaries": ["bat"],
   "sources": {"apt": [{"id": "bat", "binaries": ["batcat"]}]}, "manual": []}}}
```

`sources.<manager>` is always a list. `revision` is a positive integer that only grows.

| Reader | Rule |
|---|---|
| Hand-written files (package file, public setup, catalog source) | **Strict.** Unknown key: error with line number and "a newer envmgr may support it". Ignoring a key such as `os` could install the wrong thing |
| Package file `version` greater than supported | error: update envmgr. A new key in version 1 is allowed in a later release, because old binaries fail closed; a changed meaning needs version 2 |
| Index: **whole file rejected** | not JSON, duplicate JSON keys (checked by a token walk; `encoding/json` would take the last), unknown `schema`, missing `packages`, over 8 MiB, over 20 000 packages |
| Index: **unknown field** | ignored |
| Index: unknown manager key in `sources` | skipped; its value is not decoded |
| Index: known entry that is invalid (type, id, text, URL, platform value) or has an unknown `requires` token | that source, manual entry or package is skipped with a warning (never partly used). Package left without sources: `manual`, "needs a newer envmgr" when that is why |
| Index: invalid package name | package skipped with warning |

- **The rule for catalog authors and future releases:** a new field may be added within schema 1 without ceremony only if ignoring it is harmless. A field that limits or changes how an entry may be used must come with a new token in `requires` (on the package or the source). Version 1 knows **no** tokens.
- A breaking change is schema 2 at a **new location** (`.../v2/index.json`); `v1` keeps being published for old binaries.
- Fixture indexes from "the future" (unknown fields, managers, tokens, `release`) are committed and tested from phase 4 on.

### 4.6 Distribution (phase 6) and pinned releases (phase 8)

- Phase 4 ships only the embedded index, read through `ParseIndex`, the same path a downloaded one will take. `--catalog <file>` loads a local index (testing, catalog CI); it is untrusted, the plan header names it, and installing with it always needs a person (`Plan.LocalCatalog`; phase 5 section 2: no `--yes` or `--expect-plan` outside the CI build). **A `--catalog` file never supplies releases**, in any later version: validation is not enough for download URLs.
- **Forward note, catalog selection** [proposed in the phase 6 plan, change N1, designed and owned there by its work package B2; not designed here]: in phases 4 and 5, a request without `CatalogPath` uses the built-in catalog. Phase 6 changes that to the verified cache, else the built-in one, for `plan`, `search`, `check`, `install` and the wizard, with new header lines and an update offer; this touches `service.go`, the renderers, those commands and the Packages step. What it must keep: `BuiltinOnly` never reads the cache; planning never downloads; `LocalCatalog` stays true only for `--catalog`; approvals compare resolved entries (phase 5), so a catalog update that changes an id asks again.
- Phase 6 must provide at least: HTTPS only from a fixed host; size cap; SHA-256 checked against a published checksum (pattern of `internal/update/release.go:233-290`); cache under `ENVMGR_HOME`; never accept a lower `revision` than cached without an explicit pin; fall back to the embedded catalog; the plan header shows catalog id and revision. A checksum from the same host protects against corruption, not against a compromised publisher: signing is phase 6's decision. A downloaded catalog **replaces** the built-in one as a whole [proposed]; `secrets install` always uses the built-in one (phase 5).
- **Releases later, without breaking old binaries:** they go under `sources.release` (reserved). Version 1 readers skip unknown manager keys without decoding them, so any shape is safe, within the 8 MiB limit on the whole index. **The shape is not part of version 1**: phase 8 defines it (`phase-8-pinned-releases.md` section 3.2) within the limits of 4.3. Phase 8 is also the one exception to "never fetched" (4.1): asset URLs, under its stricter URL rule, and only from a catalog it trusts for releases, never a `--catalog` file. Homepage, repository and manual URLs stay never fetched. A new limit on how a release may be used comes with a `requires` token (4.5).
- The catalog repo uses `envmgr packages catalog validate|build` from a **pinned release** of envmgr; phase 7 CI uses `envmgr packages check --public --catalog <index> --file <setup>`. Neither runs a package manager or reads anything outside its arguments. They treat input as data [roadmap, for phase 7]. Catalog CI that **installs** from a built index needs the CI build of phase 5 section 2, not a release binary.

## 5. Built-in catalog

Work package C owns this data (`catalog/builtin/**`, the generated index included); phase 5 needs `gopass`, `git` and `gnupg` for `secrets install`. About 30 entries, seeded only with ids the spike confirmed in the managers' own indexes (`.claude/tools/spikes/package-mapping/packages.json`, `truth`), then re-proven by D3: git, curl, wget, jq, ripgrep, fd, bat, fzf, eza, zoxide, direnv, starship, neovim, tmux, zellij, zsh, unzip, lazygit, nushell, gh, age, gopass, uv, go, node, yazi, sops, helm, btop, firefox; plus **gnupg**, which the spike did not measure (below).

- Different binary names are source overrides (Debian/Ubuntu `bat` is `batcat` (spike), `fd` is `fdfind` [verify per distro]).
- Not in the spike, so [verify] before adding: flatpak ids (spike coverage too small).
- **gnupg** (`binaries: [gpg]`): every id is a candidate [verify] and ships only after D3 confirms it, else that source is left out: apt `gnupg`, dnf `gnupg2`, pacman `gnupg`, brew `gnupg`, winget `GnuPG.Gpg4win` (named in the gopass spike), scoop `main/gpg`, choco `gpg4win`, nix `gnupg`. D3 also covers the `gopass` and `git` entries.
- Versioned tools: `go` and `node` use each manager's default or LTS name (node on winget: `OpenJS.NodeJS.LTS`). `python`, `dotnet`, `kubectl`, `docker` are **left out** at first (versioned names, server bundles).
- **gopass**: no apt source; a `manual` note for `distro: [debian, ubuntu]` with the gopass setup docs URL [roadmap section 6]. Its dnf source is written `{id: gopass, when: {minVersion: {fedora: "1"}}}`, so it matches `ID=fedora` only (4.1) and not RHEL-family systems that list `fedora` in `ID_LIKE` [verify]; the gopass docs offer RHEL only an unofficial COPR (spike). RHEL, Rocky and Fedora fixtures test it.
- No Repology data is copied [roadmap, from the spike's licence finding].

## 6. Security

- **No shell, ever.** `exec.Command(path, args...)`. Ids pass `CheckID` when read **and again** in the argv builder. `--` goes before ids where supported; the patterns make a leading `-` impossible even where it is not.
- **Windows:** Go quotes arguments for the standard Windows parser; `cmd.exe` and so every `.bat`/`.cmd` use other rules (Go `os/exec` docs). envmgr never starts a batch file (`execpath` accepts only `.com`/`.exe`, as `environ.go:122-144`). scoop runs through `powershell.exe -File <scoop.ps1>` with the full path of Windows PowerShell under `%SystemRoot%`; `-File` passes arguments as strings, and the patterns exclude PowerShell metacharacters [verify with the hostile-argument echo script in CI].
- **Profile environment:** every path lookup and the plan use `shell.CleanEnviron` (`internal/shell/environ.go:19`), so an active profile, perhaps written by a parent, cannot choose the package manager or where its packages come from (`PATH`, `SCOOP`, `ChocolateyInstall`, `APT_CONFIG`, `HOMEBREW_*`). `HOME`/`XDG_CONFIG_HOME` used to find files are read from the same cleaned list. Limit: `envmgr run <p> -- envmgr packages ...` (phase 1 limit).
- **Terminal output:** all file and catalog text is validated, and errors quote offending input with `%q`.
- **Manual entries are data [roadmap; open decision 4]:** never executed, labelled "not run by envmgr". There is no command field.
- **Someone else's file** is `Public` by default (3.2) and by its `origin` key (4.4). `Plan.ThirdParty`, `LocalCatalog` and `RepoFile` carry what phase 5 needs to restrict installs.
- **A parent never installs** (constraint; its source is the standing goal that remote command execution is out of scope, `.claude/docs/goals.md` section 2, which installing on a child would be; also written in roadmap section 2): no remote operation (`internal/remote/ops.go:27-46`) changes; a test asserts that `internal/remote`, `commands/envmgr/agent` and `join` do not depend on `internal/packages/...` (`go list -deps`).

## 7. Commands in phase 4

`plan` and `check` read files only. `--json` prints the `Plan` (`{"planVersion": 1, "id": "...", "machine": ..., "thirdParty": false, "entries": [...]}`) for CI and scripts; document it as stable only within a minor release for now.

## 8. Cases to handle (mistake-making user)

| Case | Result |
|---|---|
| `perfer:` or `Groups:` typo | error with line and the key; a "did you mean" for near matches |
| tabs in YAML, UTF-16 from PowerShell 5.1, empty file, only comments | clear errors; UTF-16 says how to re-save |
| `- go, git` or `base: git` (not a list) | error showing the expected shape |
| `--group dve` | error listing the groups |
| `{brew: "user/tap/tool"}`, `{scoop: "https://..."}`, `{apt: "pkg-"}`, `{apt: "a b"}`, `{choco: "x.config"}`, `{winget: "-h"}` | rejected, each with the reason |
| `{apt: gopass}` | rejected by the deny list with the explanation |
| `via: apt` on macOS | `blocked`, says apt cannot be used here and suggests `os:` |
| `prefer: [nix]` but nix missing | next candidate, no error; footer lists unusable managers |
| name misspelled (`ripgrp`) | `unknown`, closest catalog names, exit 1 |
| file in both places | note naming the ignored one |
| copied setup moved into the dotfiles repository, renamed or edited | still `Public` (`origin` travels with it) |
| a mapping added to a file that has `origin` | error naming `packages adopt`, exit 1 |
| broken or multi-line `origin` | error naming the line, exit 1 |
| `check --public` on a file with `origin` or a comment | exit 1, each reason listed |
| `--target` with a bad value (and, once phase 5 exists, `--target` with `install`) | exit 2 |

## 9. Test plan

- **Platform fixtures** (os-release text plus fake file system): Debian 13, Ubuntu 26.04, Mint, Pop, Fedora, RHEL, Fedora Silverblue, Arch, Manjaro, NixOS, openSUSE, Alpine, no os-release, WSL2 Ubuntu with Windows PATH, macOS arm64 and amd64, Windows with each manager alone, all and none.
- **Planner goldens:** fixture x package file; every status and every step of 3.4; determinism (run twice).
- **Formats:** every rule of 4.1-4.5 as a table; public policy rejects each private key; future-index fixtures; `Build` is deterministic and `builtin/index.json` is up to date (test fails otherwise); fuzz `pkgfile.Parse`, `ParseIndex` (no panic, and every id that survives passes `CheckID`).
- **Catalog rules:** URL hosts (Cyrillic, `xn--`, IPv4 in decimal, hex and short forms, IPv6, port, bare `:`, trailing dot, user info, one label, backslash); device names; folded duplicates; shared ids (case twins, two scoop buckets, one-sided and unused `sharedWith`); retired names.
- **Content input:** every refused combination; `ThirdParty` true, `RepoFile` false and `FilePath` empty even when an identical file exists in the dotfiles repository; no file system write or package file read (injected).
- **Trust:** a zero `Request` with a private file fails closed; `origin` under every location and both policies, moved and edited; `Adopt` removes one line byte for byte otherwise, and refuses a changed file, no terminal, `--yes`; a `prefer: [release]` file plans the same before and after adoption; `ThirdParty` for every location, with names, and false with `IgnoreFile`; `RepoFile` for a path inside the repository, a symlink into it, a copy-mode destination and a file outside.
- **Plan id:** changing any single field of any action, or their order, changes the id; a test walks the action structs by reflection, so a new field that `Canonical` leaves out fails; unknown kind is an error.
- **Argv:** golden per manager and mode; property test that no argument built from input starts with `-` or contains a refused character.
- **Windows:** `execpath` finds a real app execution alias (CI if one exists, else manual); never returns `.cmd`.
- **Commands:** exit codes, `--json`, `--target`, no process started (injected runner panics), nothing written.
- **CI:** new `.github/workflows/packages.yml` (jobs `plan-real`, `catalog-verify`; path filters plus weekly), so `ci.yml` is not touched; normal tests run in the existing matrix (`ci.yml:25`).

## 10. Work packages (exclusive file ownership)

| # | Task | Owns | Needs | Accept when |
|---|---|---|---|---|
| A | `pkgid` | `internal/packages/pkgid/**` | none | section 4.2 tables and fuzz pass |
| B | `execpath` move, winget alias; manager detection | `internal/execpath/**`; in `internal/secrets`: `environ.go`, `gopass.go` (`:133` calls `findExecutable`), `tty_unix.go` (`:18`, `:25`), `setup.go` (added by phase 2), tests `unit_test.go`, `fake_test.go`, `gopass_test.go`, `tty_linux_test.go` and phase 2's setup test; `internal/platform/managers*.go`, `platform/testdata` | A; phases 2 and 3 merged | secrets tests, incl. the real gopass CI job, pass with only call sites and moved tests changed; all fixtures |
| C | Catalog types, readers, builder, built-in data (with `gnupg`, `git`, `gopass`) | `internal/packages/catalog/**`, `go.mod`, `go.sum` | A | 4.3 and 4.5 tests; generated index checked; section 5 entries |
| D | Package file, `origin`, adopt rewrite | `internal/packages/pkgfile/**` | A, C (YAML helper lives in `catalog/strictyaml`) | 4.4 and section 8 parsing cases |
| E | Drivers and planner | `internal/packages/manager/**`, `internal/packages/plan/**`, `internal/packages/service.go` | A-D; phase 3 `platform` merged | D1, D4, D5 |
| F | Commands | `commands/envmgr/packages/**`, `commands/envmgr/envmgr.go` | E; phase 3 merged (`internal/exitcode`, `envmgr.go`) | command tests; section 2 output and exit codes |
| G | CI | `.github/workflows/packages.yml`, `scripts/ci/packages/**` | C, F | D2, D3 green, or each gap written down |
| H | Docs | new `.claude/docs/packages.md`, `.claude/instructions/packages.md` and `add-catalog-package.md`, both indexes, README, `CLAUDE.md`, `CHANGELOG.md`, roadmap status | all | contract copied into the doc |

Signatures of 3.2 are committed first (stubs). A can start now, then C and D, without phases 2 and 3; B waits for both (it edits the `setup.go` phase 2 adds and extends phase 3's `platform`). Checked against the file lists above: A, C and D touch nothing those phases own, except that C changes `go.mod` and `go.sum` (merge in turn).

## 11. Not in phase 4

Installing; querying managers; `add`, `remove`, `status`, `import` (open question 9); remembered groups; downloading a catalog; hub or public setups; releases; version pinning; zypper, apk, AUR, Mac App Store, Microsoft Store; wizard step; gopass menu.

## 12. Facts checked

From documentation (2026-11-28): apt-get syntax, `+`/`-` suffixes, regex fallback for names with `.?*`, `--no-remove`, `-s`, exit 0/100 (manpages.debian.org trixie); dpkg-query exit 0/1/2, `db:Status-Status`, name arguments are patterns; dnf4 spec forms (URL, file, `@`, globs, provides) and exit 0/1/3/200 (dnf.readthedocs.io); dnf5 `-y`, 0/1/2; pacman `-U` takes files and URLs, groups prompt, `repo/name`, `--needed` (man.archlinux.org); brew `--formula`/`--cask`, upgrade of outdated on install, `HOMEBREW_NO_INSTALL_UPGRADE`/`_CLEANUP`/`_ASK` (docs.brew.sh); winget install flags and return codes (Microsoft Learn, winget-cli `returnCodes.md`); choco `-y` accepts licences, `.config`/`.nupkg` arguments; scoop accepts URL and path manifests; flatpak install forms and scopes; nix `profile add` with `install` alias, experimental; Go `os/exec` batch quoting; os-release specification; runner image readmes (Windows 2025: choco yes, winget and scoop not listed; macOS 15: Homebrew).

Checked on one machine: the winget alias `os.Stat` result (3.3). **[verify]** (also marked above): `--` for apt, dnf, pacman, brew, flatpak; whether dnf `-y` and pacman `--noconfirm` accept signing keys; the `gnupg` ids; winget alias on a CI image and starting it; brew auto-tap; flatpak remote file; immutable-system detection; `powershell -File` argument handling; nix `profile install` on old versions; catalog entries not covered by the spike; winget id character set; YAML library (also comment reporting); `npm` as the `sharedWith` example.

## 13. Open questions for the owner

1. **Package file location (decision 1)?** [recommend: dotfiles repo, fallback `ENVMGR_HOME`, as 4.4]
2. **YAML dependency for package file and catalog sources, JSON for the index?** [recommend yes, `go.yaml.in/yaml/v3`; JSON-only would break the roadmap's file format]
3. **`add`, `remove`, `status`?** `plan` already shows status; editing YAML while keeping comments is its own task. [recommend: not in 4 or 5; add later]
4. **Ship zypper and apk in version 1?** The spike measured neither. [recommend no; keys reserved]
5. **Forbid comments in published setups?** [recommend yes; the phase 7 plan agrees]
6. **Leave python, dotnet, kubectl, docker out of the built-in catalog?** [recommend yes at first]
7. **Version pins (decision 5) and manual entries (decision 4)?** [recommend: no pins; manual never executed]
8. **Chocolatey and scoop packages run their authors' scripts on install.** "No community shell scripts" is read as "envmgr runs none of its own from the catalog". Keep both? [recommend yes, choco last, say so in docs]
9. **Roadmap open decision 3, `envmgr packages import`** (write a package file from what is installed; the roadmap says useful, must filter out dependencies). Phases 4 and 5 leave it out. [recommend not in 4 or 5: it needs per-manager "installed on request" queries that were not looked into [verify]; plan it separately after phase 5]
10. **`release` in `prefer` stays without effect for ever, and phase 8 opts in with a new key?** [recommend yes; the alternative, stripping it when copying, misses copies made by hand]

## 14. Differences from the code (2026-11-29)

Found while documenting the built libraries; the code holds, `.claude/docs/packages.md` describes it.

- **choco is stricter than 3.3:** it counts only at the literal `C:\ProgramData\chocolatey\bin\choco.exe`. `%ProgramData%`, `ChocolateyInstall` and `PATH` are not used, since a user can set them and choco runs elevated; a choco found elsewhere is reported as not usable. Its folder's permissions are not checked (packages.md, "To settle before phase 5 runs anything").
- **Paths judged before they are touched:** on Windows only plain drive-letter paths are looked at (no UNC or device path); in WSL nothing under `/mnt/<letter>`, also from variables such as `HOME`. A `SCOOP`, `USERPROFILE` or `LOCALAPPDATA` that is not a drive-letter path is not used.
- **scoop** is found only at `<root>\apps\scoop\current\bin\scoop.ps1`, never through `PATH`; winget on `PATH` only as `winget.exe`.
- **Signatures gained:** `platform.Probe` (`Stat`, `ReadDir`, `ReadFile`) and `OSProbe`; `manager.For(m, Config)`, `All`, `Config{SystemRoot}` (scoop needs it for the full PowerShell path), `ErrUnsafe` and `ErrUnavailable`, `HasBucket`, fixed paths `AptPath`, `DnfPath`, `PacmanPath`; `Plan.Managers` and `Plan.Catalog` (for the header); `Input` also has `Drivers`, `Simulated`, `LocalCatalog`, `FileOrigin`, `FilePath`, `FileHash`, `RepoFile`; `plan.ErrInvalidInput`; `catalog.Meta`, `Retired` and `Warning` exist, the functions using them partly (`ParseIndex`, `Search` only).
- **execpath** is a `System` type (`GOOS`, `Stat`, `SkipDir`) with `Find`, `IsExecutable`, `LookupEnv`, `WingetAlias`, so detection runs for any OS from any OS.
- **apt ids ending in `+`** (such as `g++`) are refused: a trailing `+` is an apt-get action suffix.
Second update (2026-11-29), after the YAML half was built:

- **YAML is stricter than 4.1:** tabs anywhere, block text (`|`, `>`), any key or value (quoted or not) that continues on the next line, control characters, U+0085, U+2028, U+2029, a BOM inside the text and bidi controls (in the file and in decoded values) are refused, besides the rules 4.1 lists. Nesting is capped at 32 levels and 50 000 values. Comments are found by envmgr's own scan, not the library's (it drops some), which settles the "[verify] comment reporting" of 4.4.
- **Built-in dnf sources are all limited to Fedora** (`when: {minVersion: {fedora: "1"}}`), not only gopass as section 5 says: dnf ids were measured on Fedora only. RHEL-family systems, Fedora derivatives with their own `ID` (such as Nobara) and a Fedora without `VERSION_ID` or with a non-numeric one get no dnf install from the built-in catalog and are pointed to nix or brew, with a reason saying the dnf entries are limited by distro version (the planner now says why a usable manager's catalog entry was not used).
- **gnupg has no source**, only a manual note (D3 never ran, so no id was confirmed), and its homepage URL was not taken from the spike. Phase 5's `secrets install` needs gnupg and has nothing to install it with from the catalog.
- **No flatpak ids** in the built-in catalog (none confirmed); the gopass manual note also has `os: [linux]`.
- **Locate:** a registered dotfiles folder that is missing or not a folder is an error (not a fall-through to `ENVMGR_HOME`); on Windows a path with a `:` after the drive (stream or device) is refused, device names and device/NT paths are refused before lookup, links and junctions are walked without following them, and a UNC path is used only when given explicitly (`--file`).
- **Signatures gained:** `pkgfile.Read(Location)` (reads a located file, at most 256 KiB, regular files only, refusing a file that changed between look-up and open), `pkgfile.StarterExample`, `ErrNoFile`/`NotFoundError`, `ErrNothingToAdopt`, `PublishError`, `File.Effective`, `FileOrigin`; `catalog.Meta` is used by `Build`; `plan.ReasonNotRun`.
- **origin `ref`** may not be blank or start or end with a space (display-text rule plus that).
- `Adopt` refuses an origin line that holds anything but the entry and a comment, and a file written as one flow mapping (remove the line by hand there); the person-facing confirmation belongs to the command (built in the third update).

Third update (2026-11-29), after the service and the commands (F) were built:

- **Detection for planning** uses the new `platform.DetectSystem(ctx, cleanedEnv)`: no shell scan, variables only from the cleaned list. The envmgr home is computed from the cleaned list too (`EnvmgrHome`), not from `profile.DefaultDir`.
- **`search`** reads the built-in catalog only (no `--catalog`); exit 0 also when nothing matches.
- **`--managers` without `--target`** is refused (exit 2); on this machine managers are detected.
- **`plan`** exits 1 when any entry is `unknown`, after printing the plan; with names only and a found package file that cannot be used it fails instead of planning from the catalog alone.
- **`adopt`** also refuses a file that is a link (symbolic link, junction, reparse point) or read-only; it discards typed-ahead input before the question (`prompt.Reader.DiscardTypedAhead`) and exits 2 when that fails. It keeps permission bits, not ownership.
- **`catalog build -o`** refuses a folder, a path in the catalog folder, the retired list, and an existing file that is one of the inputs under another name (hard links included), all exit 2.
- **`check --public`** reports mappings, `binaries` and non-catalog names one problem per item, in words for a publisher.
