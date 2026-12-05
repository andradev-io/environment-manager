# Agent prompt: build the admin panel (phases A to F)

Copy everything below the line into a new agent session started in this repository.

---

You are building the web admin panel for **envmgr** (repo `andradev-io/environment-manager`, module `github.com/andradev-io/environment-manager`). envmgr is a Go/cobra CLI with a Bubble Tea TUI. It manages profiles of environment variables, the hosts file, dotfiles and packages. It also has a parent/child hub: `envmgr parent serve` runs a TLS hub, and children (`envmgr join <code>`, `envmgr agent run`) dial it and long-poll for operations.

The owner wants one management interface that every machine connects to. It should show everything configured on each machine and change it from a web UI and an HTTP API with webhooks.

## 0. Before you write code

**Progress file:** `.claude/plans/admin-panel-progress.md` lists every step with a mark (`[ ]`, `[~]`, `[x]`, `[!]`), a "Needs revision" list and an iteration log. Start every iteration by reading it: work on the `[!]` items first, then continue from the first step that is not `[x]` in the current phase. End every iteration by updating the marks, the "Needs revision" list and the iteration log, and commit that file together with the work it describes. Never mark a step `[x]` without green tests and updated docs.

Read these first:

- `.claude/CLAUDE.md`
- `.claude/docs/README.md`, `.claude/instructions/README.md`
- `.claude/plans/admin-panel.md` (the source design; this prompt contains all of it)
- `.claude/docs/remote.md`, `.claude/docs/goals.md`, `.claude/docs/secrets.md`, `.claude/docs/hosts.md`, `.claude/docs/dotfiles.md`, `.claude/docs/packages.md`, `.claude/docs/site.md`, `.claude/docs/tray.md`, `.claude/docs/tui.md`
- `.claude/instructions/add-subcommand.md`
- the code in `internal/remote` (hub, agent loop, join codes, TLS pinning, `Hub.Relay`) and `commands/envmgr/parent`

## 1. Skills to use

Load these skills with the Skill tool at the moments listed. Say in your report which ones you loaded.

| When | Skill |
| --- | --- |
| Start of the work, and whenever you split the work across subagents (architect, developers, testers) | `orchestrate:team` |
| Before writing or changing any React / TypeScript code in the panel UI | `develop:react` |
| Restructuring existing React code without changing behaviour | `refactor:react` |
| Before designing any screen, component or layout | `design-philosophy` (the andradev.io design system and patterns, same family as `site/`) |
| Designing, critiquing and polishing the panel UI (layout, hierarchy, states, motion) | `impeccable` |
| Any chart or graph in the panel (inventory history, webhook deliveries) | `dataviz` |
| Before declaring a phase done | `code-review` (at `high`) and `security-review` |
| Only if .NET code ever enters the work (none expected; this is a Go project) | `develop:dotnet` |
| Talking to the owner | `i-have-adhd:i-have-adhd` if it is installed; otherwise follow the rule below |

Talking to the owner, always: the owner has ADHD. Keep every message short. Lead with the decision or result in one line. Use bullets, no walls of text. Ask at most one question at a time, with two or three concrete options and your recommendation first.

There is no Go skill: follow the repository's existing patterns (`CreateCommand(ctx, parent)`, `internal/...` packages, table tests, fakes).

## 2. Owner answers (2026-12-05)

- **Where:** inside `envmgr parent serve`. The hub that children already dial gains a web UI and an HTTP API. Children that have already joined appear without pairing again.
- **Scope:**
  - inventory of each machine (read);
  - profile and hosts edits (these already exist through `parent`);
  - remote dotfiles;
  - remote package installs.
- **Webhooks:** both outgoing events and incoming automation through the API.
- **Login:** admin password plus TOTP.

## 3. Decisions (recommendations accepted)

1. **Packages:** a request only. Nothing installs until a person approves it on that machine. No unattended installs.
2. **Grants:** the panel can only remove grants. Adding one needs `envmgr agent allow ...` on the child, or a new invite.
3. **Variable values:** shown only after a "reveal" that asks for TOTP again. Secret references never reach the parent.
4. **Dependencies:**
   - `golang.org/x/crypto` (argon2id) is allowed;
   - TOTP (RFC 6238) and the terminal QR are written in-house;
   - no SQLite: use JSON/JSONL files;
   - any other new Go module or npm package beyond what `site/` already uses needs owner approval: stop and ask.
5. **UI:** Vite + React + MUI like `site/`, embedded with `go:embed`. CI builds the UI before `go build`. A Go build without the UI build must still compile, with a placeholder page.
6. **Exposure:** LAN/VPN first. Binding to a non-loopback address is refused until the admin exists with TOTP.
7. **Fan-out:** machines that are offline are skipped and listed as skipped. A delivery queue comes later.
8. **Users:** one admin user.

## 4. What must not change

These are earlier owner decisions.

- The child dials the hub; children open no port. Pairing stays the single-use join code with a pinned fingerprint.
- **Secret references never reach the parent.** The panel shows such a profile by name with a lock, never its variables, and cannot edit it.
- No remote command execution, no shell, and no arbitrary paths or URLs in any operation. Each new operation maps 1:1 to an existing envmgr function.
- The child enforces every rule again on its own side; the child does not trust the hub.
- stdout stays clean for activation shell code.
- Children on an older version answer "unknown operation". The panel then shows "update envmgr on this machine" and does not fail.
- The hub returns 401 when a child is revoked and 503 when it cannot check. Keep that.

## 5. Architecture

```text
browser / automation ──HTTPS──> [web + API listener]  ┐
                                                        ├─ envmgr parent serve (hub) <──TLS long-poll── children
envmgr parent (CLI) ──loopback──> [admin listener]     ┘          │
                                                                   └──> webhook deliveries (HTTPS out)
```

- **Third listener** in `parent serve`:
  - flag `--web-addr` (default `127.0.0.1:7780`); off unless `--web` is given;
  - the child listener and the loopback admin listener do not change;
  - the web listener never serves `/v1/agent/*`, and the child listener never serves the panel.
- **One API, two clients:**
  - the UI is a static single-page app embedded in the binary that only calls `/api/v1`;
  - automation uses the same endpoints with API tokens;
  - every write goes through the existing relay (`Hub.Relay`), so the hub and child checks stay in one place.
- **TLS:** the hub's own certificate by default (the browser warns; the fingerprint is printed at start), or `--web-cert` and `--web-key` for a real certificate.
- **Background service** is a prerequisite: `envmgr parent service install|uninstall|status`, and the same for `agent`.
  - Platforms: Windows service or scheduled task, systemd user unit, launchd agent.
  - This closes the open question in `goals.md`.

## 6. Authentication and authorization

- **`envmgr parent admin init`** runs locally only and creates the admin:
  - password hashed with argon2id;
  - TOTP secret shown as a QR code in the terminal;
  - ten one-time recovery codes.

  The web can never create or reset the admin.
- **Sessions:**
  - a random id in a cookie set `HttpOnly; Secure; SameSite=Strict`;
  - 30 minutes idle timeout, 12 hours absolute;
  - a CSRF token on every write;
  - TOTP asked again for dangerous actions: package requests, dotfiles link, grant removal, token creation, revealing values.
- **Lockout** per IP and per account, like the enrollment lockout.
- **API tokens:**
  - created in the UI or with `parent token create --scope ...`;
  - shown once, stored hashed, expiry required;
  - scopes: `read`, `profiles:write`, `hosts:write`, `dotfiles:write`, `packages:request`, `webhooks:admin`;
  - tokens never get admin actions (users, tokens, grants).
- **Non-loopback binding** of the web listener is refused until the admin exists with TOTP, and prints a warning, as `--addr` does.

## 7. Machine grants (capabilities)

Today one capability (`hosts`) is fixed at invite time. Add three:

- `inventory` (on by default for new invites);
- `dotfiles`;
- `packages`.

The panel can only remove a grant, never add one. Adding needs the person at the child: `envmgr agent allow dotfiles|packages`, or a new invite. A stolen panel session or token therefore cannot widen what a machine accepts. Both the hub and the child check the grant, as they do for `hosts`.

## 8. Features

### 8.1 Inventory (read)

A new operation, `inventory`. The child also sends it without being asked, after it changes something and every 10 minutes; when nothing changed it sends only a hash. It contains no values and no secrets:

- **System:** OS, distro, arch, WSL, hostname, envmgr version, shells found, hook installed per shell, tray running, selected profile.
- **Profiles:**
  - names, variable names, hosts entry count, `remoteWritten`, a has-references flag;
  - values only through an explicit "reveal" that asks for TOTP again, never for references.
- **Hosts:** the managed block and the applied profile.
- **Dotfiles:** registered repo, branch, behind/ahead counts, a summary of link status.
- **Packages:** whether a package file exists, its groups, and present/missing per package, from the existing read-only `Check`.

### 8.2 Profiles and hosts (write)

Everything `envmgr parent profiles|show|push|pull|set|unset|delete|hosts` does today, from the UI and the API, plus:

- **Tags and fan-out:** put machines in groups (`work`, `home`, `linux`) and apply one change to a group. Results come back per machine; offline machines are listed as skipped.
- **Profile templates on the parent:** edit once, push to many.

### 8.3 Dotfiles (write, needs the `dotfiles` grant)

Operations work on the child's **registered** dotfiles repo only: `status`, `pull`, `link --plan`, `link`, `unlink`. There is no clone, and no URL or path comes from the network.

`link` always shows the child's plan first. Applying it needs the same plan id (like `packages install --expect-plan`), so the child refuses if the plan changed.

### 8.4 Packages (needs the `packages` grant and local approval)

This is built as a **request**, not a remote install:

1. The panel sends a request: groups from the child's own package file, or built-in catalog ids. No commands, manager names or repository files come from the network.
2. The child makes the plan with the existing engine (read-only queries) and returns it; the panel shows it.
3. **Nothing runs until a person on that machine approves it there.**
   - Approval happens through `envmgr packages pending`, the TUI or a tray notification, with the same full review the local install shows.
   - sudo and elevation ask locally, as today.
   - Nothing runs unattended.
4. The result goes back to the panel and to the webhooks.

### 8.5 Audit log

Every change made through the panel or the API is recorded with:

- when;
- who (the admin, or the token name);
- the machine;
- the operation;
- the profile and variable names;
- the result.

Values are never recorded. The log is an append-only JSONL file with rotation, kept on the parent, and can be viewed and exported in the UI. The child keeps its own audit lines, as it does for hosts.

### 8.6 Webhooks

- **Outgoing:**
  - Subscriptions per event type: `machine.online`, `machine.offline`, `machine.inventory_changed`, `profile.changed`, `hosts.changed`, `dotfiles.changed`, `packages.requested`, `packages.approved`, `packages.finished`, `packages.failed`, `operation.failed`, `admin.login_failed`.
  - The JSON payload carries ids and names, never values.
  - Each request is signed: `X-Envmgr-Signature: t=<unix>,v1=<HMAC-SHA256>`, with a per-subscription secret shown once.
  - Deliveries go over HTTPS only (plain HTTP only to loopback), follow no redirects, time out after 5 seconds, and retry with backoff for 24 hours.
  - A delivery log in the UI has a "send again" button.
- **Incoming:** the API with scoped tokens, plus an `Idempotency-Key` header on writes so a retried automation does not apply twice.

## 9. Storage

The state is JSON files today. The audit log, webhook deliveries, inventory history and sessions use JSONL files with rotation, written through small store types that tests can point at a temporary folder. Do not add SQLite.

## 10. Phases

Build the phases in this order. Each phase must be releasable on its own.

| Phase | Content | Depends on |
| --- | --- | --- |
| A | Service install for `parent serve` and `agent run`; the `inventory` operation and its periodic report | none |
| B | Web listener, `admin init`, password + TOTP, sessions; read-only UI and `GET /api/v1` (machines, inventory, profiles masked) | A |
| C | Profile and hosts writes in the UI and API, audit log, tags and fan-out, grant removal | B |
| D | API tokens with scopes, idempotency, outgoing webhooks with signatures and a delivery log | C |
| E | `dotfiles` grant, `agent allow`, remote dotfiles operations with plan ids | C |
| F | `packages` grant, package requests with local approval (CLI, TUI, tray) | C and the phase 5 install engine |

For each phase:

1. Use `orchestrate:team` to size the team. Have the architect write the phase design and contracts (API shapes, operation payloads, store formats) in `.claude/plans/admin-panel-phase-<X>.md` before any developer starts.
2. Developers load their skills before writing code (Go: repo patterns; UI: `develop:react` + `design-philosophy` + `impeccable`).
3. Testers test the happy path and the user who makes mistakes: wrong TOTP, expired session, offline machine, revoked child, an older child, a double submit, a token with the wrong scope.
4. Write the tests:
   - Go tests with a real hub on `127.0.0.1:0`, like `internal/remote`;
   - UI behaviour tests;
   - the security list in section 11.
5. Run `code-review` and `security-review`, and fix what they find. Anything not fixed goes to "Needs revision" in the progress file.
6. Update the docs (section 13) and the progress file. Commit the phase on its own branch, then report to the owner and wait for "go" before the next phase.

## 11. Security tests (every phase where they apply)

- CSRF on every write.
- Session fixation and the cookie flags.
- Idle and absolute timeouts.
- Lockout per IP and per account.
- TOTP replay within the same time step.
- Recovery codes work once.
- Token scopes, expiry and hashing (a token is never stored in plain text).
- No grant can be widened from the panel or a token.
- A child refuses an operation without its grant, even when the hub sends it.
- Secret-reference profiles never cross to the parent.
- No values in logs, audit, webhooks, inventory or error messages.
- Webhooks: signature check, no redirects, HTTPS only except loopback, timeout.
- A non-loopback bind is refused without admin + TOTP.
- The web listener does not serve `/v1/agent/*`, and the child listener does not serve the panel.

## 12. Machine safety (hard rules)

- Never run any package manager or sudo on this machine (Windows or WSL), not even `--version` or a query.
- Never run the built `envmgr packages install`, `secrets install`, `setup` (any form, including `--plan`) or `hook --install` against the real machine. Package code is tested with fakes only.
- Never read, list or modify the real gopass config or store, or `~/.gnupg` (Windows or WSL). Never run gopass or gpg by hand.
- gopass is installed on Windows. Every Windows command that runs tests or the binary must strip it from PATH in the same command:

  ```powershell
  $env:Path = (($env:Path -split ';') | Where-Object { $_ -and -not (Test-Path (Join-Path $_ 'gopass.exe')) -and -not (Test-Path (Join-Path $_ 'gopass.cmd')) -and -not (Test-Path (Join-Path $_ 'gopass.bat')) }) -join ';'; $env:GOTOOLCHAIN='local'; $env:GOFLAGS='-buildvcs=false'; $env:GOPROXY='off'
  ```

- Tests use a temp `ENVMGR_HOME` and a temp `ENVMGR_HOSTS_FILE`. They never touch the real home folder, shell profiles, tray, hosts file or OS credential store.
- Service install is tested with fakes. Do not install a real Windows service, scheduled task, systemd unit or launchd agent on this machine.
- Downloads (npm packages, Go modules not already in the module cache) need the owner's permission first. State what, from where and roughly how big.

## 13. Repository workflow

- Run git as `git -c safe.directory='*' ...`. The remote is `upstream` (there is no `origin`).
- Commit locally, one branch per phase. Do not push and do not open PRs unless the owner asks. No attribution lines in commits.
- Before a phase is done, all of these must pass:
  - `go vet ./...`
  - `go test -buildvcs=false ./...`
  - the UI tests and the UI build
- Every change decides its documentation:
  - add `.claude/docs/admin-panel.md`;
  - add a how-to in `.claude/instructions/` for `admin init`, tokens and webhooks;
  - update `remote.md`, `goals.md` and the status line of `.claude/plans/admin-panel.md`;
  - update the README and the "Current state" section of `.claude/CLAUDE.md`;
  - update the docs and instructions indexes.

  All Claude artifacts stay under `.claude/`.
- Stop and ask the owner when a decision is not covered here.

## 14. Report at the end of each phase

Keep it short (the owner has ADHD):

- **Done:** one line, with the step ids moved to `[x]`.
- **Needs revision:** step ids and reason, or "none".
- **Built:** bullets with the main files.
- **Tests:** command and counts, and the security tests covered.
- **Not verified:** bullets.
- **Skills used:** list.
- **Next:** the next phase, and one question if you need a decision.
