# Plan: admin panel (web UI, API, webhooks) on the parent hub

Status (2026-12-24): phases A to D merged on `main` (phase D with the C10 fixes through pull request 17, first released in `v1.0.0-beta.6`); phase E complete on branch `phase-e` (`bec72c4`, not merged; `admin-panel-phase-E.md`); phase F built on branch `phase-f` (holds `phase-e`; built at `917866d`, its W4 gate review (F9) done and its 11 findings fixed at `2e7149a`; CI, the owner's go and the merge open; `admin-panel-phase-F.md`, with its "As landed" and "W4 gate as landed" sections). Phase G (admin username, panel layout, config-server profiles with attach and detach, first-run setup page) is designed in `admin-panel-phase-G.md` (design accepted after round 8; the owner accepted its recommendations on 2026-12-10) and built on branch `phase-g` (holds `main` up to `v1.0.0-beta.10`, `phase-e` and `phase-f`; checked at `268720c`; the note's last section lists the deviations and decisions taken while building); its gate review is done and its findings fixed, CI is green on pull request 36 (`dd5e004`) and the owner scanned the setup page's QR; the owner's go and the merge are open. The agent prompt treats the recommendations below as accepted. Progress per step: `admin-panel-progress.md`; agent prompt: `admin-panel-agent-prompt.md`. Owner request (2026-12-05): one management interface that every machine connects to, showing everything configured on each machine and changing it.

## Owner answers (2026-12-05)

- **Where:** inside `envmgr parent serve`. The hub the children already dial gains a web UI and an HTTP API; joined children appear without a new pairing.
- **Scope:** inventory of each machine (read), profiles and hosts edits (exists today through `parent`), remote dotfiles, remote package installs.
- **Webhooks:** both outgoing events and incoming automation through the API.
- **Login:** admin username, password plus TOTP (the username added in phase G; the answer of 2026-12-05 was password plus TOTP).

## What stays as it is

These are earlier owner decisions; the panel does not change them unless the owner says so.

- The child dials the hub; children open no port. Pairing stays the single-use join code with a pinned fingerprint.
- **Secret references never reach the parent** (`secrets.md`). The panel shows such a profile by name with a lock, never its variables, and cannot edit it.
- No remote command execution, no shell, no arbitrary paths or URLs in any operation. Each new operation maps 1:1 to an existing envmgr function. Phase G's `config.attach` is the one exception for URLs: the URL is stored as profile content, nothing is fetched when it arrives, and it is contacted only by an activation on the machine (the person's commands, or the prompt hook, `follow` and the tray for the selected profile) only after the person accepted the profile's parent-chosen values on the machine (`envmgr config accept`, asked again after every parent write), and only with the key the person saved for exactly that server, app and env (`config login` or the wizard); never the environment key or a server-wide key. The URL follows a strict grammar with no shell metacharacter (lower-case host, optional port, a plain path; no user info, query, fragment or percent-encoding), envmgr never prints it inside a command line (hints say `envmgr config login --profile <name>`), and plain http is allowed only for the numeric loopback addresses and dials only loopback (`admin-panel-phase-G.md`, sections 4.5, 4.7 and 5).
- The child enforces every rule again on its side; the hub is not trusted by the child.

## Architecture

```text
browser / automation ──HTTPS──> [web + API listener]  ┐
                                                        ├─ envmgr parent serve (hub) <──TLS long-poll── children
envmgr parent (CLI) ──loopback──> [admin listener]     ┘          │
                                                                   └──> webhook deliveries (HTTPS out)
```

- **Third listener** in `parent serve`: `--web-addr` (default `127.0.0.1:7780`, off unless `--web`). The child listener and the loopback admin listener do not change. The web listener never serves `/v1/agent/*` and the child listener never serves the panel.
- **One API, two clients:** the UI is a static single-page app embedded in the binary (`go:embed`, Vite + React + MUI like `site/`) that only calls `/api/v1`. Automation uses the same endpoints with API tokens. Every write goes through the existing relay (`Hub.Relay`), so the hub and child checks stay in one place.
- **TLS:** the hub's own certificate by default (browser warning, fingerprint shown at start), or `--web-cert/--web-key` for a real certificate when exposed.
- **Background service** becomes a prerequisite: a panel is only useful when the hub always runs. `envmgr parent service install|uninstall|status` (Windows service or scheduled task, systemd user unit, launchd agent) and the same for `agent`. This closes the open question in `goals.md`.

## Authentication and authorization

- `envmgr parent admin init` (local only) creates the admin: a username (phase G; `admin` for files made before it), password hashed with argon2id (or bcrypt if no new dependency is approved), TOTP secret shown as a QR in the terminal, ten one-time recovery codes. The web cannot reset the admin; it can create the first one only (phase G4): while no admin exists, `parent serve` prints a one-time setup code (stderr only, 30 minutes) and the panel's `/setup` page asks for it, then the username and password, proves the TOTP code and shows the recovery codes; the file is written only then, exactly one creator wins, and `/setup` answers 404 for good once an admin exists. `--no-setup` keeps the CLI-only path.
- Sessions: random id in an `HttpOnly; Secure; SameSite=Strict` cookie, idle timeout 30 min, absolute 12 h, CSRF token on every write, re-enter TOTP for dangerous actions (package requests, dotfiles link, grant removal, token creation, config-server source attach).
- Lockout per IP and per account, like the enrollment lockout.
- **API tokens** for automation: created in the UI or `parent token create --scope ...`, shown once, stored hashed, expiry required, scopes: `read`, `profiles:write`, `hosts:write`, `dotfiles:write`, `packages:request`, `webhooks:admin`. Tokens never get `admin` actions (users, tokens, grants).
- Binding the web listener to a non-loopback address before the admin exists is allowed only with the setup page on (phase G4): the setup code protects it, and a warning repeats every 5 minutes while setup is open; with `--no-setup`, or with a creds file that cannot be used, it is refused as before. While no admin exists the API serves only the setup routes.

## Machine grants (capabilities)

Today a capability (`hosts`) is fixed at invite time. New capabilities: `inventory` (default on for new invites), `dotfiles`, `packages`, `config` (phase G: config-server sources).

- **The panel can only remove a grant, never add one.** Adding needs the person at the child: `envmgr agent allow dotfiles|packages|config` (or a re-invite for the invite-time ones). A stolen panel session or token cannot widen what a machine accepts.
- Both hub and child check the grant, as for `hosts`.

## Features

### 1. Inventory (read)

New operation `inventory`; the child also sends it unasked after it changes something and every 10 minutes (only a hash when nothing changed). Contents, no values and no secrets:

- OS, distro, arch, WSL, hostname, envmgr version, shells found, hook installed per shell, tray running, selected profile;
- profiles: names, variable names (values only on an explicit "reveal" that re-asks TOTP, never for references), hosts entry count, `remoteWritten`, has-references flag; from phase G, for a profile with a config-server source: the source (server, app, env, set by the machine or the parent), its key state (never the key), last fetch and cache times, last error code and the remote variable names from the child's offline cache (never their values);
- hosts managed block and applied profile;
- dotfiles: registered repo, branch, behind/ahead, link status summary;
- packages: package file found, groups, present/missing per package (the existing read-only `Check`).

Older children answer "unknown operation": the panel shows "update envmgr on this machine".

### 2. Profiles and hosts (write)

Everything `envmgr parent profiles|show|push|pull|set|unset|delete|hosts` does, from the UI and API, plus:

- **Tags and fan-out:** put machines in groups (`work`, `home`, `linux`) and apply one change to a group; results per machine, offline machines listed as skipped (queued delivery is a later option).
- **Profile templates on the parent:** edit once, push to many.

### 3. Dotfiles (write, `dotfiles` grant)

Operations on the child's **registered** dotfiles repo only: `status`, `pull`, `link --plan`, `link`, `unlink`. No clone, no URL or path from the network. `link` always shows the child's plan first; applying needs the same plan id (like `packages install --expect-plan`), so the child refuses if the plan changed.

### 4. Packages (`packages` grant, local approval)

This changes the rule "never install from a parent", so it is built as a **request**, not a remote install:

1. The panel sends a request: groups from the child's own package file, or built-in catalog ids. No commands, no manager names, no repository files from the network.
2. The child makes the plan with the existing engine (read-only queries) and returns it; the panel shows it.
3. **Nothing runs until a person on that machine approves it there**: `envmgr packages pending`, the TUI, or a tray notification, with the full review the local install already shows. sudo and elevation ask locally as today; nothing runs unattended.
4. The result goes back to the panel and to the webhooks.

Decision needed (below): the owner may want unattended installs; the recommendation is no.

As built on branch `phase-f` (`917866d`, gate fixes at `2e7149a`): the `packages` grant is a child-local allowance (`envmgr agent allow packages`, like `dotfiles`), approvals run only through `envmgr packages pending approve` in a terminal (the TUI and the tray hand off to it), API tokens can only draft, and nothing runs unattended. Details: `admin-panel-phase-F.md` and `../docs/packages.md`.

### 5. Audit log

Every change through the panel or API: when, who (admin or token name), machine, operation, profile/names, result. Never values. Kept on the parent (append-only file with rotation), viewable and exportable in the UI. The child keeps its own audit lines as it does for hosts.

### 6. Webhooks

- **Outgoing:** subscriptions per event type: `machine.online`, `machine.offline`, `machine.inventory_changed`, `profile.changed`, `hosts.changed`, `dotfiles.changed`, `packages.requested|approved|finished|failed`, `operation.failed`, `admin.login_failed`, `admin.created` (phase G4). JSON payload with ids and names, never values. Signed: `X-Envmgr-Signature: t=<unix>,v1=<HMAC-SHA256>` with a per-subscription secret shown once. HTTPS only (plain HTTP only to loopback), no redirects, 5 s timeout, retries with backoff for 24 h, delivery log with a "send again" button.
- **Incoming:** the API with scoped tokens (above). Plus an `Idempotency-Key` header on writes so a retried automation does not apply twice.

### 7. Phase G: admin username, panel layout, config-server profiles, first-run setup

Owner decisions of 2026-12-09, after using the panel in a browser (design note `admin-panel-phase-G.md`; built on branch `phase-g`, described as built in `../docs/admin-panel.md`, `../docs/config-server.md` and `../docs/remote.md`; one deviation of note: no `envmgr config check` command, `envmgr config status` records the status files instead, G-M1):

- **G1 Admin username.** Login is username + password + TOTP code (or a recovery code). `envmgr parent admin init` asks for a username (`--username`; `admin` without a terminal); an `admin-creds.json` without one gets `admin`. Every wrong part answers the same "invalid credentials" and counts once against the IP and the one account; the audit log and `admin.login_failed` name the username (a wrong username is reported as `(unknown)`, never as typed). Still one admin account.
- **G2 Panel layout** like arcade.nvim and `site/`: the wordmark `envmgr` + `.admin` in the accent, top navigation as outlined pills with the current page filled, the login card in the same style; the site's dark tokens copied (a test catches drift), no third-party font request.
- **G3 Config-server profiles, with attach and detach.** The panel shows a profile's source (config-server, app/env, server, set by the machine or the parent), its local overrides (editable, revealable) apart from the names that come from the server (names only, from the child's offline cache; values never leave the child, reveal refuses them). The inventory reports per source: key state (never the key), last fetch, cached copy, last error code, remote names; read from files only, no network and no credential store. New relayed ops `config.attach` (session + TOTP) and `config.detach` (`profiles:write`) behind a new child-local allowance `config` (`envmgr agent allow config`); a parent never replaces in one step a source the person set (an accident guard: detach or delete then attach still can); a source a parent set fetches only after the person accepted the profile's parent-chosen values on the machine (`envmgr config accept`, the counterpart of `secrets ref --accept-parent-values`; every later parent write asks again), and uses only the key the person saved for exactly its server, app and env (a login record no activation writes; never `$ENVMGR_CONFIG_API_KEY`, never a server-wide key), so a parent-chosen target reaches nothing the person did not save a key for; the inventory sends no cache or status field of such a source until that key exists. The person cannot adopt or replace a parent-set source while its parent-chosen values are unaccepted, and no hint suggests adoption; `envmgr config accept` is the only way to accept such a profile (`secrets ref --accept-parent-values` refuses it). The attach URL follows a strict grammar (no shell metacharacter; plain http only to `127.x.x.x` or `[::1]`), and no command envmgr prints holds a server URL from a profile. Envmgr's own fetch path only: a shell-run variable from a parent with the `rw` role stays the C10 limit.
- **G4 First-run admin setup in the panel** (added the same day; design accepted after review round 8). While no admin exists, `parent serve` prints a one-time setup code (120 bits, one stderr line, so `docker logs` finds it; never in the audit log, webhooks or other log lines; 30 minutes; a restart makes a new one; 5 wrong codes per IP lock it for 15 minutes, 20 in all disable it). The panel sends every page to `/setup`, which asks for the code, then the username and password, shows the TOTP QR (drawn by the panel from a matrix the hub sends, on the encoder fixed in phase D's `d/qr` branch) and the secret, checks one code, shows the recovery codes once; the file is written only after that, under a lock, exactly one creator wins (also against `admin init`), and the person is logged in. The API serves only the setup routes until then (503 `setup_required` for everything else, tokens included); `/setup` answers 404 for good once an admin file exists (checked on every request). Audit `admin.create`, webhook `admin.created`. The non-loopback bind refusal is replaced by the code plus a repeated warning; `--no-setup` keeps the CLI-only path, and service-installed hubs always use it. Every panel session and API token is bound to the admin it was made under (an admin id in `admin-creds.json`; existing tokens are bound once on upgrade), so a new admin never revives earlier tokens; `admin init` may create the first admin beside a running hub; `admin init --force` makes a new admin id and removes the earlier tokens and every webhook subscription unless `--keep-tokens-and-webhooks` (the hijack remedy). Trust assumption: whoever can read the hub's log while setup is open can become the admin.

## Storage

The state is JSON files today. Audit log, webhook deliveries, inventory history and sessions want a small database. Options: keep JSON/JSONL files (no dependency) or add pure-Go SQLite (`modernc.org/sqlite`, a new dependency, needs owner approval like yaml.v3). Recommendation: JSONL files first; move to SQLite only if the UI needs queries the files cannot serve.

## Phases (each one releasable)

| Phase | Content | Depends on |
| --- | --- | --- |
| A | Service install for `parent serve` and `agent run`; `inventory` operation and periodic report | none |
| B | Web listener, admin init, password + TOTP, sessions; read-only UI and `GET /api/v1` (machines, inventory, profiles masked) | A |
| C | Profile and hosts writes in UI/API, audit log, tags and fan-out, grant removal | B |
| D | API tokens with scopes, idempotency, outgoing webhooks with signatures and delivery log | C |
| E | `dotfiles` grant, `agent allow`, remote dotfiles operations with plan ids | C |
| F | `packages` grant, package requests with local approval (CLI, TUI, tray) | C, phase 5 engine |
| G | Admin username; panel layout like `site/`; config-server profiles in the panel with the `config` grant, attach and detach; first-run admin setup page (G4) | F (G1, G2 and G4 only need D) |

Every phase: Go tests with a real hub on `127.0.0.1:0` like `internal/remote`; UI behaviour tests; a security test list (CSRF, session fixation, lockout, token scopes, grant cannot be widened from the panel, no values in logs, webhooks, audit or inventory).

## Decisions waiting for the owner (recommendation in brackets)

1. Package installs: local approval on the machine, or allow unattended installs for some machines? [local approval only]
2. Grants: panel can only remove, adding needs the machine? [yes]
3. Show variable values in the panel at all (reveal with TOTP), or never? [reveal with TOTP, never references]
4. New dependencies: argon2 (`golang.org/x/crypto`), TOTP (write it, ~100 lines, or a library), QR in terminal, SQLite. [x/crypto yes; TOTP and QR written in-house; no SQLite yet]
5. UI stack: React + MUI embedded (same as `site/`), or server-rendered Go templates (no JS build in the Go release)? [React + MUI, built in CI before `go build`]
6. Exposure: will the panel be reached from outside the LAN (needs a real certificate and the hub's child port open), or LAN/VPN only? [LAN/VPN first]
7. Offline machines in a fan-out: skip, or queue until they come back? [skip first, queue later]
8. One admin, or several users with roles? [one admin first]

## Owner decisions of 2026-12-09 (phase G)

- The admin account gets a username; still one account (G1).
- The panel takes the look of arcade.nvim and `site/` (G2).
- Config-server profiles appear in the panel, and a parent can attach and detach a source (G3). Open questions of that design: `admin-panel-phase-G.md`, section 12.
- The first admin can be created in the panel with a one-time setup code that `parent serve` prints, Docker-image style; `admin init` stays (G4; note section 15).
