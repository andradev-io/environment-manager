# Plan: machine setup (packages, shared setups, wizard) and gopass secrets

Status: **phases 0 and 1 done** (2026-11-28; spikes in `.claude/docs/spike-gopass.md` and `.claude/docs/spike-package-mapping.md`; gopass references in `.claude/docs/secrets.md`, merged and not released yet). Phases 2 to 8 have **proposed plans** (one file each, linked below), each reviewed once for security and once for consistency, then fixed; the fixes were not given a second independent review. Update 2026-11-29: **phase 2 is built** (merged, not released); its manual checklist (`phase-2-gopass-tui.md` section 6) has not been run, so nothing that needs a real machine is verified. The FX fixes are merged. Of phase 3 the smallest useful version is built (second update, 2026-11-29: `envmgr setup` with check, dotfiles, link and hook; `.claude/docs/setup.md`); third update, 2026-11-29: the secrets and profiles steps are full steps now (gopass store setup hand-off, opt-in read test, profile creation), still no end-to-end CI job or manual checks. Of phase 4 the libraries are built (`internal/packages/{pkgid,catalog,catalog/strictyaml,pkgfile,manager,plan}`, `platform.DetectManagers`, `internal/execpath`; `.claude/docs/packages.md`), including the YAML half (second update, 2026-11-29: strict YAML on `go.yaml.in/yaml/v3`, approved by the owner; catalog source files and `Build`; a built-in catalog of 31 packages; package file parsing, `origin`, adopt and location), with no command, no service and no catalog CI jobs. Third update, 2026-11-29: the phase 4 service and commands are built locally (not pushed, not released): `envmgr packages plan|search|check|adopt` and hidden `catalog validate|build`, which only report; the catalog CI jobs (`catalog-verify`, `plan-real`) are still not built. Fourth update, 2026-11-29: **phase 5 is built** on `feature/phases-2-5` (not released): `packages install`, the install engine, manager queries, `internal/proc`, the wizard Packages step, `secrets install` and the Secrets tab's `i` key (`.claude/docs/packages.md`). Its "done when" (installs verified in CI/containers) is **not met**: the Go tests use fakes; fifth update, 2026-11-29: in local podman containers (linux/amd64, images pinned in `scripts/ci/packages/images.sh`) the jobs apt-debian, apt-ubuntu, dnf (Fedora only), pacman, nix, sudo-allowed, sudo-password and gopass-debian passed, which proved the apt, dnf and pacman preflights (a release build now installs with them); the GitHub packages workflow, the real-gopass jobs, the catalog sweep jobs and the brew, flatpak, choco, scoop and winget jobs never ran, Windows and macOS installs are untested, and the manual checklist is not run. Phases 6 to 8 are not built. Sixth update, 2026-11-30 (replaces what the fifth says never ran): the GitHub packages workflow passed on pull request 7, including the real-gopass, brew, flatpak, choco, scoop and winget jobs; it found and led to the fix of a scoop presence defect. The catalog sweep and the manual checklist have still not run (`.claude/docs/packages.md`, "What has run"). Seventh update, 2026-11-30: pull request 7 is merged into `main` (merge commit `30a7d02`), so what the updates above call local, not pushed or on `feature/phases-2-5` is on `main` now. Eighth update, 2026-11-30: all of it is released in `v1.0.0-beta.2`; "not released" above and in the table below is history. From the design discussion of 2026-11-28.

Marks used below: **[idea]** asked for by the owner · **[decided]** confirmed by the owner · **[proposed]** recommended in discussion, not yet confirmed · **[verify]** a fact or behavior that has not been checked and must be before the design depends on it.

## Goal

A user can set up a machine on Linux (several distributions), macOS or Windows: say which packages they want, install them with whatever package manager fits, bring their dotfiles, use secrets from gopass in profiles, and be guided through it in order.

## Words

- **catalog**: how to install each package on each platform (community data).
- **package file / setup**: which packages a user wants. Not called "profile", which already means environment variables.

## 1. Package catalog repo

**[idea]** New repo `environment-manager-packages-sources`, filled by the community through the site. People request packages; sources are mapped automatically where possible (apt, pacman, nix, brew, winget, choco and others); otherwise the user supplies install documentation.

**[proposed]**
- One file per package: `name`, `binary` (to detect an existing install), `sources.<manager>.id`, optional OS and distro-version limits.
- Auto-mapping: Repology first, then each manager's own index. Matches are suggestions: compare homepage/source URL (same name can be another program; lookalikes exist) and a person approves the PR.
- CI installs in containers/runners, checks the binary runs, retests on a schedule.
- Trust levels: (1) package manager ID, install after confirmation; (2) release download with pinned SHA-256 into the user's folder, later; (3) manual documentation, **shown, never executed**.
- First version: no community shell scripts, no extra repositories (PPAs, taps, custom sources).
- Site submissions build the file and open a PR (pattern of `nvim-skill-arcade-challenges`, no backend).
- envmgr reads a built index pinned to a version and cached.

**[verified]** (spike, 54 packages)
- Repology has **no winget and no Flathub data**. Repology plus a homepage check fills 75% of installable pairs with no human (86% with each manager's own index as fallback); about 3% of accepted ids are wrong.
- So auto-mapping only **suggests**. The CI install plus binary check is mandatory, winget needs its own mapper, and versioned tools (python, dotnet, go, node, kubectl) need per-manager rules or manual entries.
- API: at most 1 request/second, a User-Agent linking the source repository. No licence is stated for the data: publish only ids confirmed in each manager's own index, credit Repology, do not redistribute its data, ask the maintainer before bulk use.

**[verify]** Nothing was installed (binaries unchecked); terms of the other managers' indexes; AUR and Flathub (sample too small).

## 2. Package file and install

**[idea]** Users define the packages they want and set them all up from the CLI; envmgr detects the OS/distribution and installs accordingly.

**[proposed]** File `.envmgr.packages.yaml` (dotfiles repo, or `$ENVMGR_HOME`):

```yaml
version: 1
prefer:
  linux:   [native, nix, flatpak]
  darwin:  [brew]
  windows: [winget, scoop, choco]
groups:
  base: [git, ripgrep, neovim]
  dev:
    - go
    - docker: { os: [linux, darwin] }
  desktop:
    - firefox: { via: flatpak }
  work:
    - my-tool: { apt: my-tool-pkg }   # local mapping: no catalog PR needed
```

- Commands: `envmgr packages add|remove|search|status|plan|install [--group]`.
- Detection: OS, architecture, `/etc/os-release` (`ID`, `ID_LIKE`), WSL as Linux, and which managers actually exist.
- Source choice, first match: file override, user `prefer`, OS default, pinned release (later), else manual.
- Idempotent (skip installed, including by another manager); one failure does not stop the rest; summary and non-zero exit.
- Removing a name never uninstalls. A missing package manager is explained, not installed.
- Elevation: envmgr never elevates silently. Either run `sudo` visibly per command or print the commands (open).
- **A parent must never install packages on a child** (it would be remote command execution, ruled out in `docs/goals.md`).

This part can ship with a small built-in catalog plus local mappings, before the community catalog.

## 3. Guided setup wizard

**[idea]** A wizard that takes the user through everything in order.

**[proposed]** `envmgr setup`:

1. Check machine (OS, arch, distro, shell, managers, admin rights)
2. Prerequisites (git; report missing managers)
3. Dotfiles: clone/register, or skip
4. Packages: pick groups, review plan, install
5. Secrets (gopass, section 6)
6. Link dotfiles (preview conflicts and backups)
7. Profiles: create, add from config server, or skip
8. Shell hook
9. Summary: done, skipped, failed, manual leftovers

- Preview then confirm per step; every step skippable; safe to re-run (checks real state).
- Each step calls the same code as its command and shows that command; `--step <name>` runs one.
- `--from <file|repo|hub:user/name>`, `--groups`, `--plan`; unattended `--yes` skips and lists whatever needs a person.
- Tell the user when a new shell is needed (PATH, new manager); list elevated commands first; do not run the whole wizard as root.
- Bare `envmgr` on a fresh machine offers the wizard, never forces it. Parent/child pairing stays out of it.
- Can start with what exists (check, dotfiles, profiles, hook); package and secret steps join later.

## 4. Public setups repo

**[idea]** Another public repo so users need not keep their package file in dotfiles. Optional: their own dotfiles keep working.

**[proposed]** `environment-manager-setups`, separate from the catalog (different owners and review rules): `setups/<github-username>/<name>.yaml`.

- Sources: local file, own repo, `hub:user/name`; same format.
- Public means public: publishing is deliberate, shows the exact file and warns. Package lists can reveal security or employer tooling; git history and forks keep copies.
- Format has no place for environment variables, hosts entries, secret references or free-form settings.
- Public setups use **catalog names only** (no custom mappings, scripts, URLs, extra sources); CI rejects them. Private files may use mappings.
- Using someone else's setup: always show the plan; no `--yes`; copy rather than follow (`envmgr setups copy`), updates show a diff.
- Auto-merge only when every changed path (deletions, both sides of renames) is in the PR author's folder and every file passes the schema; the check runs from `main` and treats PR files as data. Record the owner's numeric GitHub ID (usernames can be reused). Reporting and removal rules.
- Publish from the site, later `envmgr setups publish`.

## 5. gopass secret references in profiles

**[idea]** Integrate gopass with envmgr.

**[decided]**
- gopass first, prepared to accept other providers (`pass`, 1Password, Bitwarden later).
- envmgr only **reads** secrets; creating, editing and syncing stay in gopass.
- A parent gets **no** access to secret references: blocked completely.

**License (checked 2026-11-28):** gopass is MIT (copyright 2017 JustWatch GmbH), as is envmgr. Running the user's installed `gopass` adds no license obligation; shipping its binary or importing its code needs its notice. `age` is reported BSD-3-Clause by GitHub; GnuPG is GPL (not re-checked): do not bundle it. Check other providers' licenses/terms separately. No trademark policy was looked for; say "works with gopass", imply no endorsement. Not legal advice.

**[proposed]**
- `envmgr set dev API_KEY --gopass work/api/dev [--field password]`. Built as `envmgr secrets ref` instead (see the phase 1 plan).
- Separate `secrets` field in the profile, so a literal value is never read as a reference: `{"API_KEY": {"provider": "gopass", "path": "work/api/dev"}}`. Provider is an interface in Go.
- Run the `gopass` command; do not import it as a library.
- Never store or cache values, never print them in logs or errors; all or nothing (any failure: no shell code on stdout, shell unchanged). `profile show` lists references; revealing is explicit.
- Prompt hook and tray never wait for input: warn and leave the environment unchanged.
- Parent restrictions ship in the **same release** as references: a parent cannot add or change a reference, nor change any profile that has them (otherwise it could point a variable at any secret, or redirect a URL that receives it).
- Limit to state in docs: this protects secrets on disk only; after `use` the value is in the shell's environment (`run` narrows that to one command).
- Possibly: config-server API key read from gopass.

**[verified]** (spike: Linux with gopass 1.17.4; Windows with 1.17.3, age and Gpg4win: same output and exit codes with age, never-prompt works with both)
- Every `show` failure exits 11 (missing, undecryptable, locked); a folder name exits 0 with a listing. Check `gopass ls --flat` for an exact line first.
- Run with stdout captured and `--nosync --nofuzzysearch --alsoclip=false`; accept only exit 0. Remove the `GOPASS_DEBUG*` variables (they can log the secret). Minimum 1.17.0 (from the changelog).
- Never prompting works: GPG with `--pinentry-mode=error`, age with a wrong random `GOPASS_AGE_PASSWORD`.
- **A hard timeout stays mandatory** for hook and tray: a gpg-agent busy with another prompt blocks even then. So "never blocks" means "gives up after a timeout".
- Resolve references with the environment from before the profile is applied.

- Windows: on timeout kill the **process tree** (job object); killing only `gopass.exe` leaves its pinentry running, and with GPG that blocks the next read. Each age read took about 0.6 s, so many references make `use` and the hook slow. gopass finds gpg only through PATH here: without Gpg4win it finds none (even with Git for Windows installed), and programs started before installing it need a restart.

**[verified later]** (phase 1 CI) A sandboxed real-gopass test with the age backend passes on Linux, Windows and macOS.

**[verify]** Windows in a real terminal and with the real pinentry window. Also other gopass versions, a real GUI pinentry, macOS Keychain, OS keyring and hardware identities for age.

Phase 1 plan: `phase-1-gopass-references.md` (done). It replaced the `set ... --gopass` syntax above, which the `set` command cannot parse.

## 6. Installing gopass (menu and wizard step)

**[idea]** Since the license allows it: a menu to install gopass, and a wizard step that does it.

**[proposed]**
- TUI **Secrets** tab: status, install, set up store, test decryption (value never shown), references (including broken ones).
- Commands: `envmgr secrets status|install [--plan]|setup|check`. `setup` only launches gopass's own create/clone commands.
- Wizard step after Packages: ask (skippable), install if missing, use/clone/create a store, explain how to bring the private key (envmgr never copies or uploads it), check decryption. It must precede any step needing a secret, including linking dotfiles if they need one. If gopass is in the package file, Packages installs it.
- **One installer:** the menu and step call the packages feature; no separate install logic.
- If a platform needs gopass's own package repository, use manual instructions (or later a pinned release), because extra repositories are out of the first version.

**[verified]** from docs and indexes, not installed: commands per OS are in `spike-gopass.md`. On Debian and Ubuntu the distro package named `gopass` is **an unrelated tool**, so there the menu shows manual instructions.

**[verify]** That each package installs and runs; runtime dependencies per OS and backend; install, store creation, unlock and non-interactive behavior on Windows.

## Phases (proposed order)

| # | Phase | Needs | Done when | Plan |
|---|---|---|---|---|
| 0 | **Done.** Spikes: gopass behavior (Linux only); auto-mapping of 54 packages | — | results written down, hit rate measured | — |
| 1 | **Done.** gopass references (`secrets ref`, `use`, `run`, `profile show`) plus parent restrictions | 0 | a profile resolves a secret on all three OSes; a parent is refused | `phase-1-gopass-references.md` |
| FX | **Merged** (not released). Fix PR for today's `hook` and `dotfiles` commands (data loss, containment) | — | the failing tests pass | `phase-3-setup-wizard.md`, 3.4 |
| 2 | **Built** (merged, not released; manual checklist outstanding). gopass in TUI; safe hook and tray behavior: hook budget and off switch, `current` hint, tray retry, `secrets status|check|setup`, TUI reference editing, Secrets tab, activation without a freeze | 1 | hook and tray never block | `phase-2-gopass-tui.md` |
| 3 | Wizard with existing features (check, dotfiles, profiles, hook, secrets without install). **Built** (merged, not released): `envmgr setup` with check, dotfiles, secrets (store setup hand-off, read test), link, profiles (variable, config-server source and key, gopass reference) and hook steps. Not done: the `setup-e2e` CI job, the manual checks | 1, 2 | re-runnable on a fresh machine | `phase-3-setup-wizard.md` |
| 4 | Catalog format, package file, `packages plan` with a built-in catalog. **Partly built** (merged, not released): id rules, catalog types and JSON index reader, strict YAML reader, catalog source files and index builder, the built-in catalog (31 packages; gnupg has no source yet), package file parsing, adopt and location, manager detection, install command builders and the pure planner; the `internal/packages` service and the commands `packages plan|search|check|adopt` and hidden `catalog validate|build` (merged into `main`, not released). Not built: the CI jobs `catalog-verify` and `plan-real`, manager presence queries | 0; parts need 2 and 3 | correct commands on each target OS | `phase-4-package-plan.md` |
| 5 | `packages install`; wizard Packages step; gopass install menu and step. **Built** (merged into `main`, not released), Go tests use fakes; the local container jobs apt-debian, apt-ubuntu, dnf (Fedora only), pacman, nix, sudo-allowed, sudo-password and gopass-debian passed on 2026-11-29 and proved the apt, dnf and pacman preflights. The GitHub workflow, with the real-gopass, brew, flatpak, choco, scoop and winget jobs, passed on 2026-11-30 (`.claude/docs/packages.md`, "What has run"). Not done: the catalog sweep, Windows installs from a normal terminal, the manual checklist | 2, 3, 4 | installs verified in CI/containers (not met) | `phase-5-package-install.md` |
| 6 | Catalog repo, CI checks, site submissions. Publishing to users also needs offline-signed envmgr releases first | 4, 5 (CI installs with envmgr) | a community PR reaches users | `phase-6-catalog-repo.md` |
| 7 | Setups repo, `--from hub:`, publish and copy | 5, 6 | ownership check tested adversarially before auto-merge | `phase-7-setups-repo.md` |
| 8 | Pinned release downloads (reviewers recommend deciding after phase 6) | 6 | checksum enforced | `phase-8-pinned-releases.md` |

The gopass references come first because they are small, depend on no new repo, and improve an existing weakness (profile values are stored as plain text). Each plan names a smallest useful version.

## Known defects in current commands

Found while planning, confirmed by reading the code, not reproduced. They are in the FX row above, which fixed them (merged; see `CHANGELOG.md`, Unreleased).

- `hook --install` / `--uninstall`: a shell profile with a begin marker and no end marker can lose the user's own lines.
- `dotfiles link`: linking a deleted link again drops the record of the first backup, so `unlink` no longer restores it (the backup file stays on disk). A failed restore also leaves its backup unreported.

## Decisions waiting for the owner

**Items 1 to 22: [decided]** on 2026-11-29, the owner accepted the recommendation in brackets for each (item 3: all of phase 2 is built, its smallest useful part first). Where a phase plan still marks one of these [proposed] or lists it as an open question, this list wins. **Items 23 to 30 are still open.** Recommendations are in brackets; "P4 Q2" means question 2 in the phase 4 plan, which holds the detail.

**Building now (2026-11-29):** FX and phases 2 to 5, in waves. Phases 6 to 8 are not being built.

**Before phase 2 starts**
1. "Never blocks" means: never waits for input, gives up after a time limit, says it is waiting, tries once per selection change, can be switched off? [yes] (P2 Q1)
2. When the hook fails, keep the previous profile active? [keep] (P2 Q4)
3. Ship phase 2 whole, or its smallest useful version first? [smallest first] (P2 Q11)
4. Ship the FX fixes as their own pull request and in the next release? It needs no other phase. [yes] (P3 Q8)

**During phase 2**
5. Hook time limit 5 s (1 to 15 adjustable), with `ENVMGR_HOOK_RESOLVE=off`? [yes to both] (P2 Q2, Q3)
6. Tray item "Retry in open shells"; the TUI refuses references on parent-written profiles; asks before saving an unlisted path? [yes to all] (P2 Q5-Q7)
7. `secrets status` and `check` print to stderr; `setup` refuses when a store exists; declare the install interface with the Secrets tab or leave it to phase 5? [yes; yes; declare it] (P2 Q8-Q10)

**Before phase 3**
8. Wizard with plain prompts first; it installs no package manager, git or gopass? [yes] (decisions 7, 8; P3 Q1, Q2; P5 Q7)
9. Exit code 3 for "needs a person"; refuse under `sudo` but allow plain root; offer the wizard once on bare `envmgr`? [yes to all] (P3 Q3, Q6, Q7)
10. Shell profile safety: skip one tracked by the dotfiles repository; leave the PowerShell 5.1 profile alone when policy blocks scripts; back it up once before editing; limit `--yes --link` to missing entries inside home? [yes to all] (P3 Q4, Q5, Q9, Q10)
11. In an elevated Windows terminal, `--yes` needs `--allow-elevated`? [yes; stricter: no flag at all] (P3 Q11; P5 Q12)

**Before phases 4 and 5**
12. Package file in the dotfiles repository, else `ENVMGR_HOME`; remember each machine's groups? [yes] (decisions 1, 2; P4 Q1; P5 Q6)
13. Add a YAML library; no `add`/`remove`/`status`, no zypper/apk, no versioned tools (python, dotnet, kubectl, docker) at first? [yes] (P4 Q2-Q4, Q6)
14. No version pins; manual entries never run; no comments in published setups; `release` in `prefer` stays inert? [yes] (decisions 4, 5; P4 Q5, Q7, Q10)
15. Leave `packages import` out of phases 4 and 5? [yes] (decision 3; P4 Q9)
16. Keep choco and scoop although their packages run their authors' scripts? [yes, choco last] (P4 Q8)
17. Elevation: show `sudo` per command, with `--print` as the alternative? [yes] (decision 6; P5 Q1)
18. After envmgr's confirmation, pass the managers' yes flags, one command per package; licences and dnf/pacman keys only with their own flags? [yes] (P5 Q2-Q4, Q11)
19. A repository file installs unattended only what a person approved on that machine, so a fresh machine needs one reviewed run? [yes] (P5 Q10)
20. A separate CI-only build is the only way to install unattended from a local catalog? [yes] (P5 Q13)
21. `secrets install` adds `gnupg` when no `gpg` exists; on Debian and Ubuntu offer nix or brew before manual instructions (changes section 6)? [yes to both] (P5 Q5, Q9)
22. If CI cannot run winget, accept a recorded manual run? [yes] (P5 Q8)

**Before phase 6**
23. Second maintainer, or a bypass of the review rule? With a bypass, manual publish approval does not stop a stolen owner session; only offline signing does. [second maintainer; else bypass plus approval at least] (P6 Q1)
24. Catalog signing option B, data CC0 and scripts MIT, explicit updates only, 30-day expiry? [yes] (P6 Q2-Q4, Q6)
25. Smallest version first, site forms later, automatic mapping deferred (it is part of the original idea)? [yes] (P6 Q5, Q7, Q8)
26. Still wanted: config-server API key read from gopass? No phase plan covers it. [no recommendation] (section 5)

**Before phase 7**
27. Build hub setups now or when someone asks? Reviewers advise maintainer merges only, with auto-merge cut for now; phase 7 then stays open against its "done when". [if built, smallest version] (P7 Q0, Q3; decision 10)
28. Separate repository `environment-manager-setups`; a maintainer merges each account's first publication; no signing yet; keep a 200-character description; role address for abuse reports, 7 days? [yes to all] (decision 9; P7 Q1, Q2, Q4-Q6)

**Before phase 8**
29. Postpone phase 8 and decide after phase 6 data? [yes] (P8 Q0)
30. If built: offline-signed pins (90 days), GitHub releases only, `--allow-releases` for unreviewed runs, 72 h cool-down, static Linux builds, no gopass pin yet? [yes] (P8 Q1-Q8)

## Open decisions from the first discussion (recommendation in brackets)

1. Package file location? [dotfiles repo, fallback `$ENVMGR_HOME`]
2. Remember each machine's groups so plain `packages install` works? [yes, stored locally]
3. `packages import` from what is installed? [useful; must filter out dependencies]
4. "Manual" entries never executed, so `curl | sh`-only tools stay manual? [yes]
5. Pin versions? [no at first: whatever the manager has]
6. Elevation: run `sudo` visibly per command, or only print the commands? [open]
7. Wizard UI: full-screen TUI or plain prompts? [plain prompts first: SSH, containers, readable installer output]
8. May the wizard install a package manager (brew, nix)? [no: show official instructions and wait] **Changed 2026-12-11 by the owner:** nix may be installed first, from the distro's own apt (nix-bin), shown and asked like any step; brew never (downloaded installer, refuses root).
9. Setups repo separate from the catalog, and its name? [separate, `environment-manager-setups`]
10. Auto-merge changes to one's own setups folder? [yes, only after the ownership check is tested]
