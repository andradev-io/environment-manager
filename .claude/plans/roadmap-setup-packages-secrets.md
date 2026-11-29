# Plan: machine setup (packages, shared setups, wizard) and gopass secrets

Status: **phases 0 and 1 done** (2026-11-28; spikes in `.claude/docs/spike-gopass.md` and `.claude/docs/spike-package-mapping.md`; gopass references in `.claude/docs/secrets.md`, merged and not released yet). Phase 2 is next; nothing from it onward is planned in detail. From the design discussion of 2026-11-28.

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

| # | Phase | Needs | Done when |
|---|---|---|---|
| 0 | **Done.** Spikes: gopass behavior (Linux only); auto-mapping of 54 packages | — | results written down, hit rate measured |
| 1 | **Done.** gopass references (`secrets ref`, `use`, `run`, `profile show`) plus parent restrictions | 0 | a profile resolves a secret on all three OSes; a parent is refused |
| 2 | gopass in TUI; safe hook and tray behavior. Already in from phase 1: the hook and the TUI never prompt and give up after a time limit, and the tray reads no secrets. Left: managing references in the TUI, TUI activation without a freeze of up to 15 s | 1 | hook and tray never block |
| 3 | Wizard with existing features (check, dotfiles, profiles, hook, secrets without install) | 1 | re-runnable on a fresh machine |
| 4 | Catalog format, package file, `packages plan` with a built-in catalog | 0 | correct commands on each target OS |
| 5 | `packages install`; wizard Packages step; gopass install menu and step | 4 | installs verified in CI/containers |
| 6 | Catalog repo, CI checks, site submissions | 4 | a community PR reaches users |
| 7 | Setups repo, `--from hub:`, publish and copy | 5, 6 | ownership check tested adversarially before auto-merge |
| 8 | Pinned release downloads | 6 | checksum enforced |

The gopass references come first because they are small, depend on no new repo, and improve an existing weakness (profile values are stored as plain text).

## Open decisions (recommendation in brackets)

1. Package file location? [dotfiles repo, fallback `$ENVMGR_HOME`]
2. Remember each machine's groups so plain `packages install` works? [yes, stored locally]
3. `packages import` from what is installed? [useful; must filter out dependencies]
4. "Manual" entries never executed, so `curl | sh`-only tools stay manual? [yes]
5. Pin versions? [no at first: whatever the manager has]
6. Elevation: run `sudo` visibly per command, or only print the commands? [open]
7. Wizard UI: full-screen TUI or plain prompts? [plain prompts first: SSH, containers, readable installer output]
8. May the wizard install a package manager (brew, nix)? [no: show official instructions and wait]
9. Setups repo separate from the catalog, and its name? [separate, `environment-manager-setups`]
10. Auto-merge changes to one's own setups folder? [yes, only after the ownership check is tested]
