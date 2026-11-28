# Spike: mapping a package name to its install ID per package manager

Phase 0 of `.claude/plans/roadmap-setup-packages-secrets.md` (sections 1-2). Scripts, input and results:
`.claude/tools/spikes/package-mapping/` (`results.csv`: one row per judged (package, manager) pair;
`summary.json`: every number below). Run 2026-11-28, read-only queries, nothing installed.

## Verdict

Auto-mapping is a good **suggestion** source, not an authority. Repology plus a homepage check fills
81% of pairs correctly with no human; adding each manager's own index (and `winget search`) as a
fallback reaches 86%, with about 2% wrong-but-plausible picks that only an install test catches.
Repology has **no winget and no Flathub data**, and states no licence for its data.

## Method

- **Sample (54)**: 37 names from the owner's dotfiles install scripts and configs (generic public
  tools only) plus 17 common developer tools. Hard cases marked `*`: alacritty, unzip, node*, nushell,
  neovim, ripgrep, delve, starship*, tmux, xclip, zellij, eza, direnv, zoxide, yazi, nvm* (curl|sh
  only), wezterm*, kitty*, dolphin*, rofi, waybar, hyprland, lazygit, sops, fzf, fd*, docker*, helm*,
  terraform*, python*, dotnet*, go*, wget, gcloud*, tpm* (git clone only), zsh, git, curl, jq, yq*,
  bat*, delta*, gh, kubectl, k9s, btop, firefox*, vscode*, 7zip*, gopass, age, uv*, obsidian*, openssh*.
- **Managers**: Debian 13 trixie (main, contrib, non-free), Ubuntu 26.04 resolute (4 components),
  Arch core+extra, AUR (judged only where official Arch lacks the program: 1 pair), Fedora 45, nixpkgs
  unstable, Homebrew formula and cask, winget, Chocolatey community, Scoop (main, extras, versions),
  Flathub (GUI apps only: 7 pairs). 548 pairs, amd64.
- **A/B, Repology** (`fetch_repology.py`): S1 `/api/v1/project/<plain name>`; if empty, S2
  `/tools/project-by` (that name in arch, homebrew, nix_unstable, debian_13, fedora_45). Auto-pick
  (`evaluate.py`): drop -dev/-doc/-debuginfo/lib* etc.; prefer id == plain name, then == project
  name, then best Repology status (newest first), Scoop main>extras, shortest.
- **C, ground truth** (`packages.json`): acceptable ids per pair written by hand by the spike author
  (Claude; single judge), each looked up in the manager's own index (Debian/Ubuntu `Packages.xz`, Arch
  `*.db`, AUR metadata dump, formulae.brew.sh JSON, nixpkgs channel `packages.json`, Fedora mdapi,
  Chocolatey OData, Scoop buckets on GitHub, local `winget show/search --source winget
  --disable-interactivity` with no agreement accepted, Flathub API). `verify_truth.py` lists missing
  ids and index entries with the plain name, binary name or a matching homepage; that review changed
  about 40 of the 550 first entries (hand count; e.g. starship is in Debian, nvm in official Arch, the
  alacritty cask is disabled). Correct = in the index and installs the intended program under its
  default name; version-pinned names, a metapackage pulling a server (`ssh`), runtime instead of SDK
  and disabled/deprecated entries are wrong. Fedora `wget`, `kubernetes-client` are Provides only.
- **D, homepage check**: the picked id's homepage (from the manager index) against hand-entered
  canonical homepage + source URLs: same forge owner/repo (GitHub pages folded in), same project on
  shared hosts (SourceForge, GNU, KDE...), else same registrable domain. Strict D accepts only
  `match`; 3-way D sends `unknown` (no homepage, or only crates.io/PyPI/npm) to review.
- **N, no Repology**: the plain name in the manager's own index (brew aliases/renames resolved;
  winget: first row of `winget search <name>`). **Combined** = Repology pick, else N.

## Repology coverage of the target managers

| Manager | Repology repo | Install id field | Covered / pairs that exist |
|---|---|---|---|
| Debian, Ubuntu, Fedora | `debian_13`, `ubuntu_26_04`, `fedora_45` | `binnames` (single-project endpoint only); `srcname`/`visiblename` are source names (`rust-ripgrep`) | 35/37, 36/38, 40/42 |
| Arch, AUR | `arch`, `aur` | `binname` (`srcname` = pkgbase) | 52/53; AUR -git/-bin entries exist for 47 of the 53 officially packaged |
| nixpkgs | `nix_unstable` | `srcname` = attribute path (`_7zz`, `kdePackages.dolphin`) | 51/52 |
| Homebrew, cask | `homebrew`, `homebrew_casks` | `srcname` (cask `visiblename` is the app name) | 42/43, 6/8 |
| Chocolatey | `chocolatey` | `binname`, case may differ (`Wget`; ids are case-insensitive) | 39/42 |
| Scoop | `scoop`, `subrepo` = bucket | `subrepo/binname` | 41/44 |
| winget | **none** (in none of the 54 projects nor the repository list) | - | 0/44 |
| Flathub | **none** (documented as unsupported) | - | 0/5 |

Project reached from the plain name (hand judged, 54): right 50, mixed 2 (nvm with nvm-windows; tpm
with "tiny password manager"), fragment 1 (gcloud, 2 packages), wrong 1 (yq -> yq-kislyuk). S1 found
41/54; Repology leaves ambiguous names empty, so 13 needed S2 (node, fd, bat, delta, gh, kitty,
dolphin, docker, helm, kubectl, gopass, age, yq). 84 Repology requests in all (67 API, 17 project-by).

## Results per manager (Repology pick, then strict D)

| Manager | Exists / absent | Correct | Wrong | False pos. | Precision | Right, no human | Errors seen |
|---|---|---|---|---|---|---|---|
| Debian | 37 / 17 | 32 | 3 | 1 | 88.9% | 85.2% | python3.13, golang-1.24, `ssh`, yq (Python); docker.io, tmux-plugin-manager missing |
| Ubuntu | 38 / 16 | 33 | 3 | 0 | 91.7% | 87.0% | python3.14, golang-1.26, `ssh`; same two missing |
| Arch | 53 / 1 | 51 | 1 | 0 | 98.1% | 96.3% | yq (Python); google-cloud-cli missing |
| AUR | 1 / 0 | 0 | 1 | 0 | 0% | 0% | tpm = tiny password manager (caught by D) |
| Fedora | 42 / 12 | 36 | 4 | 0 | 90.0% | 74.1% | dotnet-host, wget2, kubernetes1.37, openssh (no client); 10 to review (7 crates.io homepages) |
| nixpkgs | 52 / 2 | 48 | 3 | 0 | 94.1% | 90.7% | python315, dotnet-sdk_9, yq (Python); google-cloud-sdk missing |
| brew | 43 / 11 | 42 | 0 | 0 | 100% | 98.1% | yq missing |
| cask | 8 / 46 | 6 | 0 | 1 | 85.7% | 92.6% | alacritty (disabled); docker-desktop, gcloud-cli missing |
| Chocolatey | 42 / 12 | 36 | 3 | 1 | 90.0% | 87.0% | docker (deprecated), dotnet (runtime), ssh-copy-id, nvm (nvm-windows); git, gcloudsdk, yq missing |
| Scoop | 44 / 10 | 41 | 0 | 1 | 97.6% | 87.0% | nvm (nvm-windows); git, docker, yq missing |
| winget | 44 / 10 | - | - | - | - | 18.5% | no Repology data; N: 37/44 right, false positive on 8 of the 10 absent |
| Flathub | 5 / 2 | - | - | - | - | 28.6% | no Repology data |

Precision = correct / picked. "Right, no human" = accepted by D and correct, or correctly reported
absent, over that manager's pairs (N and combined per manager: `summary.json`). The winget and
Flathub percentages come **only** from absent programs (10/54, 2/7): with no Repology data, "nothing
picked" is trivially right there. They are not a mapping success rate.

**Read these first** (review, same data): of the 409 pairs where the program exists, Repology + D
fills the right id for 308 (**75.3%**), combined + D for 351 (**85.8%**). Of the ids accepted with no
human, 3.4% (11/319) and 3.3% (12/363) are wrong. The 81% / 86% figures also count correct
"absent" answers (135 and 122), which a catalog would not be able to trust on their own.

## Headline numbers (`summary.json`; denominators are pairs)

- Repology picks before D: 325 correct of 347 picked (precision 93.7%) = 325 of the 409 pairs where
  the program exists (79.5%); 22 wrong or false positive; 66 pairs empty (44 winget, 5 Flathub).
- **No human, Repology + D: 443 / 548 right (80.8%)** (308 correct ids + 135 correct "absent");
  11 wrong accepted (2.0%), 28 to review, 66 gaps. Managers Repology covers only: 431 / 487 (88.5%).
- N + D: 448 / 548 (81.8%), 5 wrong. **Combined + D: 473 / 548 (86.3%)**: 351 of 409 existing pairs
  filled correctly, 12 wrong (2.2%), 49 review + 14 gaps = 63 pairs (11.5%) need a person.
- The correct id's own homepage matches the canonical URLs in 387 / 409 existing pairs (13 mismatch,
  9 unknown): a homepage gate can auto-accept at most 94.6% of correct mappings.

## Heuristic D (homepage / source URL)

- Strict D on the 347 Repology picks catches 11 / 22 wrong picks (50%) and rejects 17 / 325 correct
  ones (5.2%); precision of what it keeps rises from 93.7% to 96.6%. 3-way D: accept 319 (11 wrong),
  reject 17 (9 wrong), review 11 (2 wrong).
- By error type (`error_types.json`, hand classified, 22): different program 7 / 7 caught; version-
  pinned 2 / 6; wrong subpackage of the right upstream 2 / 7; disabled or deprecated 0 / 2.
- Wrong rejections: Fedora Rust packages with a crates.io homepage (7), renamed GitHub repo (rofi, 2),
  vendor URL variants (dotnet, 2), Windows builds/ports (wget, btop4win), empty or old homepages
  (Debian firefox-esr, Ubuntu firefox, nix firefox, Fedora xclip).

## Repology terms, limits and licence

https://repology.org/api (read 2026-11-28, paraphrased): at most 1 request/second; over 1000 a day
is discouraged in favour of the dump; bulk clients must send a custom User-Agent linking to their
source repository with an issue tracker; non-compliant clients are blocked; the API may change at
any time. `/tools/project-by` does not count toward the limit (https://repology.org/api/v1). Pages
carry "get banned" honeypot links. https://dumps.repology.org/README.txt: daily PostgreSQL dumps,
over 10 GB restored. **Licence**: the footer says code is GPLv3+; /api, /docs, /docs/about and the
dump README state no licence or terms for the data; the grouping ruleset (repology/repology-rules)
is GPL-3.0. Effect: bulk-copying Repology output or grouping into a public catalog has unclear
rights. Publish only ids confirmed in the managers' own indexes, credit Repology as a discovery aid,
never redistribute its responses or dumps, ask its maintainer before bulk derived use. Not legal
advice. This spike: 84 requests, 1.5 s apart, UA `envmgr-mapping-spike (+https://github.com/andradev-io/environment-manager)`.

## Recommendation for the catalog pipeline

1. Candidates per pair from Repology (S1, then project-by), the manager's own index by exact name,
   alias or rename, `winget search` or winget-pkgs manifests for winget, the Flathub API for GUI apps.
2. Pick rules: deb/rpm use `binnames`; drop auxiliary packages; prefer the manager's default
   unversioned name or alias (`python3`, `golang-go`, brew aliases) over the newest versioned one;
   never AUR when official Arch has it; Scoop main > extras > versions; fold Chocolatey/winget case.
3. Gate: homepage/source match -> "suggested"; mismatch or unknown -> "needs review" showing both
   URLs; disabled/deprecated in the index -> rejected. The catalog stores homepage + repo per package.
4. CI install in a container plus a binary check is required: it is the only check for the 13
   same-upstream errors (pinned versions, metapackages, runtime vs SDK, server bundles, base packages).
5. A person approves every PR, as planned; re-verify ids on a schedule (alacritty cask disabled,
   Fedora `wget` is wget2). Query Repology per submission only (~1.5 requests/package), cached.

## What threatens the design

- winget, first in the planned Windows `prefer` list, has no Repology data; its search gives a false
  positive for 8 of the 10 programs it lacks (nvm -> NVM for Windows, kitty, tmux, rofi...).
- The most requested tools are versioned (python, dotnet, go, node, kubectl): each manager names its
  default differently; expect per-manager rules or manual entries. No stated Repology data licence.
- Name collisions are common and silent: nvm-windows and KiTTY (Chocolatey, Scoop), Dolphin emulator
  (cask, Chocolatey, first winget hit), Helm synth (nix `helm`), Python yq (Debian, Arch, nix),
  tiny password manager (AUR `tpm`), Homebrew `nu` (not nushell), Debian `delta`.

## Not verified

- Nothing installed: correctness rests on index metadata, binaries unchecked (Debian `bat` ships
  `batcat`; Ubuntu `firefox` is a snap wrapper, accepted). One judge for the 548 truth entries, 54
  project verdicts and 22 error types; three canonical URLs were added after seeing indexes.
- "Absent" is weaker for Fedora and Chocolatey (plain and binary name only), Scoop (3 buckets),
  winget (search top 15); Debian/Ubuntu release pockets only; unfree nixpkgs counted correct.
- AUR (1 pair) and Flathub (7) are too small to conclude; popular tools with hard cases
  over-represented will not transfer to the long tail. Terms of the other endpoints were not read.

Rerun with `PKGMAP_CACHE=<dir outside the repo>`: `python -I -B` on `fetch_repology.py`,
`fetch_indexes.py`, then `bash fetch_nix.sh <dir>` (Linux/WSL), `verify_truth.py` (review aid),
`evaluate.py` (writes `results.csv`, `summary.json`); winget lookups need Windows.
