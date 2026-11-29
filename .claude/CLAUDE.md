# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Working rules

- Everything Claude-related lives under `.claude/`: this file, `docs/`, `instructions/`, `plans/`, `skills/`, tools, agents, settings. Do not put Claude artifacts at the repo root.
- Before starting any task, check `.claude/docs/README.md`, `.claude/instructions/README.md` (indexes) and `.claude/plans/` for existing documentation, how-to instructions or plans that support it, and read them first.
- `.claude/docs/` explains what exists and why; `.claude/instructions/` explains how to do a specific task step by step. Write a new instruction when a procedure is repeated or non-obvious.
- Every change must decide whether documentation or instructions need adding or updating (`.claude/docs/`, `.claude/instructions/`, README, this file). Update the matching index when a file is added or removed.

## Project goal

Binary/identity name: **envmgr** (repo `environment-manager`, module `github.com/andradev-io/environment-manager`).

CLI to manage the user's environment (hosts, environment variables, dotfiles). Intended core feature: **named profiles of environment variables** (`local`, `dev`, `external`, `test1`...), where activating a profile makes a variable like `MY_API_URL` take that profile's value in the current shell session only (multiple GCP accounts, multiple auth keys, etc.). Implemented (see Current state).

Design constraint for that feature: a child process cannot mutate its parent shell's environment, so activation must work by emitting shell code for the shell to evaluate (`eval "$(envmgr use dev)"` / `envmgr use dev | Invoke-Expression`), `direnv`-style, with deactivate restoring the previous values. Primary dev platform is Windows/PowerShell, so PowerShell output is a priority alongside bash/zsh/fish.

Second goal: one machine controlling another. Hub model: a **parent** (`envmgr parent serve`) issues a single-use, expiring join code (`parent invite`); a **child** runs `envmgr join <code>`, dials the parent over pinned TLS and stays bound to that one parent, which can run profile operations on it (revocable, optionally read-only). See `.claude/docs/remote.md` and `.claude/docs/goals.md`. Remote command execution is deliberately out of scope.

Third goal: dotfiles. The user's dotfiles repo stays the source of truth; `envmgr dotfiles clone|register|status|link|unlink|pull` links its files into place from the `links` manifest in its `.dotfiles.config.json`, backing up anything in the way (`.claude/docs/dotfiles.md`).

Public face: the README, scripted showcase GIFs (`docs/showcase/`, `.claude/docs/showcase.md`) and a GitHub Pages landing page (`site/`, Vite + React + MUI like nvim-skill-arcade-challenges; `.claude/docs/site.md`).  

The app is a terminal app with a TUI (`envmgr tui`, also bare `envmgr` in a terminal); it renders on stderr so stdout can carry activation shell code (`.claude/docs/tui.md`).

## Current state

Implemented and tested: profiles (`use`, `deactivate`, `list`, `current`, `set`, `unset`, `run`, `profile show|delete|hosts`) with bash/zsh/fish/powershell/cmd emitters (`.claude/docs/profiles.md`); a profile holds variables, hosts entries or both, applied by scope (`use --hosts`, `--only env|hosts|all`, `hosts apply|unapply|applied`; `.claude/instructions/profiles-with-hosts.md`), an on-disk store (`ENVMGR_HOME` overrides the dir), the parent/child remote model (`parent`, `join`, `agent`), hosts-file management through an envmgr-managed block (`envmgr hosts`, and `parent hosts` behind the explicit `invite --allow-hosts` grant; `.claude/docs/hosts.md`), the TUI (Profiles tab, and a Secrets tab that checks gopass and references and can hand the terminal to `gopass setup`; `.claude/docs/tui.md`), and a machine-wide profile selection followed by open shells: Windows tray icon (`envmgr tray`), `select`/`selected`/`sync`/`follow`, a prompt hook (`envmgr hook <shell> [--install]`, one-time profile backup; bounded by `ENVMGR_HOOK_TIMEOUT`, switched off for secret/config-server profiles by `ENVMGR_HOOK_RESOLVE=off`), sessions pinned by `use`/TUI via `ENVMGR_PINNED` (`.claude/docs/tray.md`). dotfiles management (`envmgr dotfiles`; `.claude/docs/dotfiles.md`). gopass secret references in profiles (`secrets ref`, resolved at activation, refused to parents; `secrets status|check|setup`; `.claude/docs/secrets.md`). profiles sourced from the config server (`profile add --from-config`, `config login|logout`; `.claude/docs/config-server.md`). releases and self-update (`envmgr version`, `envmgr update`, install scripts, tag-triggered release workflow; `.claude/docs/releases.md`, `.claude/docs/self-update.md`). the setup wizard `envmgr setup` (check, dotfiles, link, hook; secrets and profiles report status only; `--plan`, `--yes`, exit codes 0/1/2/3/130, offered once on a bare `envmgr` on a fresh machine; `.claude/docs/setup.md`, `.claude/instructions/setup-wizard.md`). Run `go test -buildvcs=false ./...` (symlink tests skip on Windows without Developer Mode; run them in WSL); manual walkthrough in `.claude/instructions/e2e-demo.md`. The module needs Go 1.24+ (Charm libraries).

Not done: release signatures and a passive update notice (first release: `v1.0.0-beta.1`, a prerelease; `CHANGELOG.md` holds release notes); dotfiles `adopt`, profiles choosing links and parent control of dotfiles; a TUI tab for the raw hosts block (profile hosts are edited/applied in the profiles TUI); remote command execution (by design); TUI screens for parent/children; running parent/child as background services; the fish round trip never ran (fish not installed); the phase 2 manual checklist (`.claude/plans/phase-2-gopass-tui.md` section 6: real pinentry, real Windows console, real gopass setup hand-off, locked key stores, tray clicks, macOS) is outstanding; in the setup wizard the secrets and profiles steps only report (no gopass store setup, profile creation or key prompt), and its end-to-end CI job and manual checks are not done; package install (phases 4 to 8) is not built apart from `internal/packages/pkgid` (status in `.claude/plans/roadmap-setup-packages-secrets.md`). `services/` is empty. `.bin/` holds stale committed `nioscli` linux binaries (the `.gitignore` is a Visual Studio template). `types/context.EnvContext` is an empty shared context.

## Commands

- Build current platform: `make build` (output `.bin/<GOARCH>/<GOOS>/<BINARY_NAME>`; `GOOS`/`GOARCH` are make vars and are empty if not passed, giving `.bin//`). Version is injected via `-X .../internal/buildinfo.Version=$(VERSION)` (`make build VERSION=1.2.3`).
- Cross-build: `make build_linux`, `build_windows`, `build_darwin`, `build_freebsd`, `build_all`; `make clean`.
- Run without building: `go run -buildvcs=false main.go` (`-buildvcs=false` is needed while git reports "dubious ownership" on this folder).
- No lint config for Go; use `go vet ./...` and `go test ./...` (single test: `go test ./pkg -run TestName`).
- CI (`.github/workflows/ci.yml`) and the site publish skip changes that only touch Markdown files. A release is unaffected (it runs on tags).
- Test against a real gopass (sandboxed, never your own store): `ENVMGR_TEST_GOPASS=1 go test -count=1 ./internal/secrets/realgopass`. Never run gopass or gpg by hand against test data outside that sandbox.

## Architecture

- `main.go` calls `envmgr.CreateCommand()` (cobra root, package `commands/envmgr`) and exits through `exitcode.Report`: an ordinary error prints and exits 1, an `*exitcode.Error` picks its own code.
- `commands/envmgr/envmgr.go`: root wrapper struct `commandDefinition` (cobra command + shared `*context.EnvContext`). Pattern: each subcommand package exposes `CreateCommand(ctx, parent)` and attaches itself; `defineSubCommands` wires them. See `.claude/instructions/add-subcommand.md`.
- `internal/profile` (store, name validation, profile hosts entries), `internal/shell` (state + per-shell emitters), `internal/remote` (hub, child agent loop, join codes, TLS pinning), `internal/hosts` (hosts-file managed block), `internal/hostspec` (shared IP/hostname/comment validation), `internal/hostsapply` (apply a profile's hosts, `hosts-applied.json`), `internal/selected` (machine-wide selection file, sync decision), `internal/hook` (prompt hook scripts, profile-file install, per-file state/plan/apply with backup in `manage.go`), `internal/tray` (tray menu model, icon; Windows app on `fyne.io/systray`), `internal/configsrc` (config-server client, .env parser, offline cache, OS key store), `internal/resolve` (merges a profile's remote vars and reads its secret references before use/run/sync/TUI), `internal/secrets` (gopass provider: reads references, probe/verify, setup command, process-tree control), `internal/secretcheck` (gopass status and reference checks for the commands and the TUI), `internal/dotfiles` (dotfiles manifest, link/unlink with backups, git clone/pull, `Service` and lock), `internal/buildinfo` (version stamped by ldflags), `internal/update` (GitHub release lookup, verified download, executable replacement), `internal/tui` (Bubble Tea screens), `internal/setup` (wizard core: step interface, registry, runner, askers, report, `setup.lock`), `internal/setup/steps` (one file per wizard step), `internal/profileops` (profile writes shared by `set`, `secrets ref`, `profile add`, `config login`), `internal/prompt` (terminal checks, line and menu input, hidden input), `internal/exitcode` (typed exit codes), `internal/platform` (machine detection: OS, distro, WSL, privilege, shells). `internal/packages/pkgid` (package id validation rules) is groundwork for packages with no user command yet. All commands follow the same `CreateCommand` pattern and are registered in `envmgr.go`.
- `helpers/` (`CobraHelper` colored help, os/spinner/util helpers), `types/` (shared types, enums, colors, context), `constants/`, `utils/`. `types/interfaces.CommandDefinition` is unused.

## Git

The GitHub repo is `andradev-io/environment-manager` (moved from `dev-vinicius-andrade` in November 2026; the local folder path did not move). Local repo was initialized fresh; remote is named `upstream` (`git@github.com:andradev-io/environment-manager.git`), there is no `origin`. Git reports "dubious ownership" until `safe.directory` is added to the global git config.
