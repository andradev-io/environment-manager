# Changelog

Versions follow [Semantic Versioning](https://semver.org/). Each release section is also the text of its GitHub release.

## Unreleased

## 1.0.0-beta.18

Tab completion for more than profile names. From `1.0.0-beta.4` or later use `envmgr update`.

**This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet.

**Tested:** automated tests on Windows, Linux and macOS in CI. The new completions were not tried by pressing Tab in a real shell.

### Changes

- **New:** Tab completes more than profile and config server names: variable names, hosts entries, `<app>/<env>` for `config logout`, open package request ids and, on a parent, child, profile and variable names, invites, API tokens and webhooks. `envmgr parent` commands no longer offer file names where they expect a name.

## 1.0.0-beta.17

One Windows machine can offer hosts editing, dotfiles and package requests together. From `1.0.0-beta.4` or later use `envmgr update`.

**This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet.

**Tested:** automated tests on Windows, Linux and macOS in CI; by hand on one Windows machine from an administrator terminal: the agent ran without administrator rights, could not write the system hosts file, and a hosts edit from a test hub still arrived. A real dotfiles or package job on an agent started that way was not tried.

**After the update on Windows,** run `envmgr agent start` in an administrator terminal on a machine whose hosts file a parent may edit. Run it again after each sign-in: the sign-in entry starts the agent with normal rights, which leaves hosts editing off.

**Linux and macOS are unchanged:** an agent that runs as root still refuses dotfiles and package jobs.

### Changes

- **Changed (Windows):** one machine can offer hosts editing, dotfiles and package requests together. An agent started from an administrator terminal now runs with your normal rights, and only a small part of it keeps administrator rights, for the hosts file. Before, such an agent refused dotfiles and package jobs. Linking dotfiles there needs Developer Mode, as in any normal terminal.
- **New:** `envmgr agent status` says whether the running agent can edit the hosts file, and `envmgr agent start` from an administrator terminal gives a running agent that ability.

## 1.0.0-beta.16

`envmgr join` gives the terminal back. From `1.0.0-beta.4` or later use `envmgr update`.

**This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet.

**Tested:** automated tests on Windows, Linux and macOS in CI; by hand on one Windows machine with Microsoft Defender on (join, close the window, stop, start, leave) and on one Linux machine (join in a terminal that closes, a hub that goes away and comes back, a revoked machine). A real Windows sign-in with the new entry, and a real systemd or launchd service, were not tried.

**If you installed the Windows agent service with an earlier version,** run `envmgr agent service install` again: it replaces the scheduled task.

### Changes

- **Changed:** `envmgr join` gives the terminal back. Once the machine is connected, the agent keeps running in the background; `--foreground` keeps it in the terminal as before. **A script that relied on `join` staying in the foreground needs `--foreground`.**
- **New:** `envmgr agent start` and `envmgr agent stop`, and `envmgr agent status` says whether the agent runs. One agent runs per envmgr home: a second `agent run` is refused. `envmgr agent leave` stops the running agent.
- **Changed (Windows):** `envmgr agent service install` starts the agent in the background when you sign in, through an entry of your own user, instead of a scheduled task. Microsoft Defender blocked that task on one machine and quarantined `envmgr.exe`, and Windows ends such tasks after 72 hours and on battery. `envmgr parent service install` still uses a scheduled task.
- **Changed (macOS):** launchd starts the agent again only after an error, so `envmgr agent stop` holds. Run `envmgr agent service install` again to get this.
- **Fixed (Windows):** `envmgr update` and the install script work again while a running program, such as the agent, still uses the executable an earlier update replaced. `envmgr update` also says when a running agent needs a restart.

## 1.0.0-beta.15

Invite machines from the admin panel. From `1.0.0-beta.4` or later use `envmgr update`.

**This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet.

**Tested:** automated tests on Windows, Linux and macOS in CI; by hand on one Windows machine, an invite made in the panel, joined from the command line, and another one cancelled. Read-only access and inventory collection through a panel invite ran in automated tests only.

### Changes

- **New:** the admin panel invites machines: **Invite machine** on the Machines page asks for a name, what the parent may do and an authenticator code, then shows the `envmgr join` command once. Open invites are listed there and can be cancelled. API tokens cannot use it.
- **New:** `envmgr parent serve --addr-public <host:port>` sets the address every new invite tells a machine to connect to, for a hub behind a DNS name or a port forward.

## 1.0.0-beta.14

Start a shell with a profile, without touching your other terminals, and a Git Bash fix. From `1.0.0-beta.4` or later use `envmgr update`.

**This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet.

**Tested:** automated tests on Windows, Linux and macOS in CI, and `envmgr shell` with the other profile commands in a Linux container with 16 shells. fish and pwsh ran `envmgr shell` only in that container. Not tried: an interactive Git Bash window, zsh on Windows and Cygwin.

### Changes

- **New:** `envmgr shell <profile>` starts your shell with your usual startup files plus one profile, without touching other terminals; `exit` returns. The profile's values win over startup files that export the same names, and `envmgr deactivate` works inside, giving each variable the value it had before the profile. `--shell` picks bash, zsh, fish, powershell, pwsh or cmd (cmd works with secret references here). fish and pwsh were tried only in a Linux container.
- **Fixed:** without `--shell`, `envmgr use`, `deactivate`, `sync` and `follow` no longer print bash code and report success when `$SHELL` is tcsh, csh, nu, elvish, xonsh or rc: they exit 1 with nothing on stdout and suggest `envmgr run <profile> -- <shell>`. The TUI opens there but does not activate. With `$SHELL` set to pwsh they now print PowerShell code.
- **Fixed:** in Git Bash and MSYS2, `deactivate` (and switching profiles) gave variables with Unix paths back in Windows form; with a profile that set `PATH`, no command could be found afterwards.

## 1.0.0-beta.13

Plug envmgr into the shell tools you already use. From `1.0.0-beta.4` or later use `envmgr update`.

**This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet.

**Tested:** automated tests; by hand, oh-my-posh 26.20.1 on Windows, starship 1.26.0 and oh-my-zsh in WSL. The fish code and the antidote, zinit and fisher installs have never run, Powerlevel10k and tmux were tried only with stand-ins, and starship on PowerShell and macOS were not tried.

### Changes

- **New:** `envmgr prompt status` prints the prompt text (`envmgr:<profile> cfg:<server>[!]`), or `--format json`, for status bars and prompt tools.
- **New:** `envmgr prompt fish`.
- **New:** `envmgr integration print starship|oh-my-zsh|fish|powerlevel10k|oh-my-posh|tmux` prints the file that plugs envmgr into the tool (`--shell` for the tmux shell part, `--portable` for oh-my-zsh and fish). envmgr writes nothing itself.
- **New:** zsh and fish plugins in `integrations/`, for antidote, zinit and fisher.
- **New:** shell completion offers profile names and config server names.
- **Fixed:** the `!` of a write-access server shows correctly in zsh with `PROMPT_BANG`.

## 1.0.0-beta.12

The admin panel can now manage dotfiles, ask machines for packages, attach config servers, create its first admin in the browser and run behind a reverse proxy on the default ports. From `1.0.0-beta.4` or later use `envmgr update`; update the parent before its children.

**Read the entries marked "changed" before updating.** **This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet.

**Tested before release:** automated tests on Windows, Linux and macOS in CI, and the setup page's QR code with a real phone. Not tried yet: a real reverse proxy, a package approval that installs on a real machine, and the lab's browser logins with a username.

### Changes

Entries that start with "Phase E", "Phase F" or "Phase G" are the admin panel's remote dotfiles, its package requests, and its admin username, layout, config-server sources and first-run setup page.

- **Phase E: remote dotfiles, allowed on the child only.** `envmgr agent allow dotfiles` on a child lets its parent check, pull, plan, link and unlink the child's registered dotfiles repository, and nothing else: no clone or register, no path, URL, branch or entry chosen by the parent, no `--force`, no command. It needs a terminal, shows what the parent may then do, asks (default no; there is no `--yes`), tells the parent first (`POST /v1/agent/caps`) and records the allowance in `agent/parent.json` only after the parent accepted it. `envmgr agent deny dotfiles` takes it back on the machine first, then tells the parent. `envmgr agent status` lists it on an `allowed:` line. The parent limits capability changes per machine (429 with `Retry-After`; `allow` and `deny` then print `the parent refused: too many allowance changes; try again in a minute`) and answers 503, never 401, when it cannot record one. The panel can remove the parent's copy (TOTP re-check); the child then deletes its own allowance at its next check-in, and only `allow` on the machine gives it back. An agent that runs as root or elevated (a Windows service running as LocalSystem counts as elevated) refuses every dotfiles job (`privileged`); run `envmgr agent run` as the user whose home holds the dotfiles. A Windows service under a normal user account is not detected.
- **Phase E: dotfiles in the panel and the API.** A Dotfiles tab on the machine page and five routes: `POST /api/v1/machines/{machine}/dotfiles/status`, `/plan` (`{"mode":"link"|"copy"}`), `/pull`, `/unlink` (`{"dryRun":true|false}`), and `/link` (`{"planId","mode","totpCode"}`). Link applies only the plan the admin was shown, after a TOTP re-check, and is session only; when the plan changed it writes nothing and answers 409 `plan_changed` with the new plan. A link the parent refuses at once (unknown machine, not granted, read-only, offline) does not use up the TOTP code. A plan too large to link is refused (`plan_too_large`) and gets no plan id. The other four work with an API token that has `dotfiles:write`. A pull is a hardened `git pull --ff-only` with no hooks, no fsmonitor, no submodules, no password prompt and no automatic `gc` or `maintenance` afterwards, and it never links; in link mode every linked file shows the pulled content at once. One dotfiles job runs per machine at a time. A job the machine did not take within 30 s answers 504 `not_delivered` (nothing changed); a job it took and did not answer in time answers 504 `timeout` (the change may still have happened; check status). A pull that ran but whose repository state could not be read afterwards answers 504 `stopped` without a result, and counts as a possible change. Refusals answer the parent's own text for their code, never the machine's. Pull, link and a real unlink are audited (`dotfiles.pull|link|unlink`; status and plan are not), and a pull, link or unlink that changed the machine sends `dotfiles.changed`. The inventory adds a dotfiles detail (branch, commit, upstream, ahead and behind as of the last fetch, local changes, entries not in place) while the machine allows dotfiles control and its agent is not privileged.
- **Phase E: the panel's web listener answers 404 for `/v1/` and `/admin/` paths.** Before, a request for the child API or the admin API on that listener got the panel's page (200).
- **Phase E: the machine page survives a failed reload.** Once a machine has loaded, a read that fails (after a write, a grant removal or a Dotfiles follow-up) keeps the page with a warning and a Retry button; only a failed first read shows the error page. The Dotfiles summary says when it stopped waiting for a newer inventory, and the busy text covers a full job queue too.
- **Phase E: clearer busy and read-only answers in the panel API.** A machine whose job queue is full answers 409 `busy` (`the machine is busy; try again`) instead of 500, and a machine running a dotfiles job answers 409 `busy` with its own text to every other request relayed to it. A child's own read-only refusal answers 403 `read_only` with the parent's text instead of 400 with the child's words.
- **Phase E: local dotfiles commands.** `envmgr dotfiles status` also prints the repository's branch and commit, its upstream with ahead and behind as of the last fetch (it never fetches) and the count of changed tracked files. `envmgr dotfiles link --dry-run` ends with `plan id: <64 hex>`, and `envmgr dotfiles link --expect-plan <id>` applies only that plan: when anything it covers changed, it writes nothing, prints the new plan and fails with `the plan changed; review the new plan`. On Windows the Developer Mode hint for a refused symlink now appears only when Windows refuses with "privilege not held"; before, every failed symlink got it, an access-denied refusal too.
- **Phase E: a parent cannot link an unapproved sensitive destination.** `envmgr dotfiles pull` on the machine asks before it links changed entries, and needs `--allow-sensitive` for a destination that can run code or hold credentials (`~/.zshrc`, `~/.ssh`, `~/.gitconfig`...). A plan reviewed in the panel stands for `--yes` only: such a destination nobody approved on the machine is left alone and shown with the reason `needs_approval`, in the plan too, until someone there runs `envmgr dotfiles link`. A link from the panel never approves an entry.
- **Phase F: package requests, allowed on the child only and approved there.** `envmgr agent allow packages` on a child lets its parent list the groups of the child's package file and the built-in catalog, ask for groups or catalog packages, and see the plan and the result. Nothing is installed until a person at the child runs `envmgr packages pending approve <id>` in a terminal, reads the same review `envmgr packages install` shows, and answers yes. The request carries names only: never a command, manager, package file, catalog, repository file, path or URL. The child's agent only plans (it asks the package managers read-only questions and cannot start an installer) and refuses requests when it runs as root, elevated or as a LocalSystem service (`privileged`), or for a read-only parent. One open request per machine, 20 per day, 24 hours to approve. `envmgr agent deny packages` takes it back and cancels the waiting requests (a running install goes on); `agent leave`, a revocation and `join --force` end them too. An `allow packages` against an older parent says `the parent runs an older envmgr; update it first`. On Windows, choco items of a request always end needing a person: run `envmgr packages install` in an elevated terminal for them.
- **Phase F: `envmgr packages pending`.** `pending [--json]` lists this machine's open package requests (stdout; the JSON has `version` 1 and a `requests` array); `pending show <id>` prints one with its plan summary; `pending approve <id>` plans again, shows the full review and installs only after yes (it refuses root, sudo and elevated terminals, a plan the parent has not received, and a plan that changed since the request, which it prints with the command to install it yourself); `pending reject <id>` asks first. An id is the full id or at least 8 of its hex digits. Exit codes: 0 finished (or rejected), 1 an install failed, a plan changed or the request was left waiting, 2 refused before anything ran (also a missing or extra argument), 3 finished but something needs you, 130 interrupted. `approve --pause` waits for Enter after any outcome.
- **Phase F: package requests in the TUI and the tray.** The TUI has a Requests tab that lists the open requests (its title counts those awaiting approval); `a` hands the terminal to `pending approve`, `x` to `pending reject`. On Windows the tray icon gets an orange dot and its tooltip counts the waiting requests; a first menu item `Package request from <parent>: review...` opens a console running `pending approve <id> --pause`, never elevated. Neither the TUI nor the tray approves or installs anything itself.
- **Phase F: package requests in the panel and the API.** A Packages tab on the machine page and six routes: `POST /api/v1/machines/{machine}/packages/options`, `POST .../packages/requests` (`{"packageGroups":[...]}` or `{"packageNames":[...]}`, with `totpCode` for a session), `POST .../packages/requests/{id}/send` and `/cancel`, `GET .../packages/requests` and `.../requests/{id}`. A session's request needs a TOTP re-check; an API token with `packages:request` can read options, cancel and create a held draft that reaches no machine until an admin sends it from the panel with a TOTP code (`send` is session only; a token never sends `totpCode`). A draft whose token was revoked or expired can no longer be sent, and a draft expires after 24 hours. Refusals answer the parent's fixed text for their code; 503 `hub_unavailable` when the parent cannot read its state. Create, send and cancel are audited (`packages.request|send|cancel`). A machine's options may offer a group of up to 1000 packages, as many as a valid package file holds; a larger group is refused (`plan_too_large`), never cut. A cancel the machine did not take in time says the request is unchanged there and can still be approved. Removing the `packages` grant in the panel cancels the machine's held drafts and tries to cancel its open request unless it is running; the Grants tab then shows how many held drafts were cancelled (drafts that had already expired or whose token is gone are not counted) and what happened to the open request. The webhook events `packages.requested`, `packages.approved`, `packages.finished` and `packages.failed` are now sent, with the new payload keys `request` and `state` (never a package name); no event is reserved any more.
- **Phase G: the panel admin has a username.** `envmgr parent admin init` asks `Admin username [admin]:` (or `--username`; piped input keeps `admin`) and prints the TOTP secret as text under the QR; the panel's login asks for username, password and a TOTP or recovery code. A credentials file made before this reads as `admin`. The audit log names the username as `who`, and `admin.login_failed` carries it as `user` (`(unknown)` for a wrong username). At most four login checks run at once; a fifth waits up to 2 s, then gets 429 `too many login attempts in progress; try again shortly` (not counted).
- **Phase G: first-run setup page.** With no admin yet, `envmgr parent serve --web` prints a one-time setup code (`envmgr admin setup code: ... (valid until ...; open https://<addr>/setup)`, 30 minutes) and the panel's `/setup` page creates the admin in the browser: code, username and password, the QR, recovery codes. Anyone who can read the hub's output while setup is open can become the admin; `--no-setup` turns it off. Until an admin exists every other API route answers 503 `admin setup required` and every page leads to `/setup`; afterwards `/setup` is gone for good. 5 wrong codes per address in 15 minutes lock that address, 20 in all disable the code until a restart. The new `admin.created` webhook event and the `admin.create` audit entry record it. In a container, keep `ENVMGR_HOME` on a volume and read the code with `docker logs`, or run `docker exec -it <container> envmgr parent admin init`.
- **Phase G (changed): non-loopback panel address without an admin.** `parent serve --web --web-addr <lan-ip>:7780` used to refuse to start until an admin existed; now it starts with the setup page open and warns every 5 minutes until setup is done. It still refuses with `--no-setup`, or when `admin-creds.json` exists but cannot be used.
- **Phase G (changed): service hubs run with `--no-setup`.** `envmgr parent service install` installs `parent serve --no-setup`, so no setup code is printed where nobody reads it; create the admin with `envmgr parent admin init`. Reinstall a service installed earlier to get the new command line.
- **Phase G (changed): sessions and API tokens belong to one admin.** They carry the id of the admin they were made under; another id gets 401. `envmgr parent admin init --force` now makes a new admin id, so every session and token of the earlier admin stops at once, then revokes those tokens and removes every webhook subscription (it prints how many); `--keep-tokens-and-webhooks` keeps them for a forgotten-password reset. On the first start after the update the hub adds an id to an existing credentials file and binds the existing tokens to it once (marker `parent/admin-id-migrated`). `admin init` beside a running hub is allowed while no admin exists. `parent token create` refuses while no admin exists.
- **Phase G: the panel looks like the site.** The site's dark colours, monospace font stack (no web font is loaded), pill navigation with the current page filled, the wordmark `envmgr.admin`, `signed in as <username>` and a new login card. Security headers on every answer (`frame-ancestors 'none'`, `X-Frame-Options: DENY`, `nosniff`, `no-referrer`).
- **Phase G: config-server sources from the panel, allowed on the child only.** `envmgr agent allow config` on a child lets its parent attach a config-server source (server URL, app, env) to a profile and detach one; the panel shows each profile's source, who set it, the key state, the last fetch and the variable names from the server (never values). Attach is session only with a TOTP re-check (`PUT /api/v1/machines/{machine}/profiles/{profile}/source`), detach takes a session or a `profiles:write` token (`DELETE .../source`); both are audited (`profiles.source-attach|source-detach`) and fire `profile.changed` with `op`. Nothing is fetched when a source arrives and no key ever goes through the parent: the child fetches only after the person there accepts the profile (`envmgr config accept <p>`, asked again after every change from the parent) and stores a key for exactly that server, app and env (`envmgr config login --profile <p>`); `$ENVMGR_CONFIG_API_KEY` and a server-wide key are never used for such a source. Keys saved before this update need a new `config login --profile <p>` for it. The server URL must be lower-case `https://`, or plain `http://127.x.x.x` / `http://[::1]`.
- **Phase G: new local config commands.** `envmgr config login --profile <p>` takes the server, app and env from the profile and prints them before asking for the key; `envmgr config accept <p>` reviews and accepts a source a parent set; `envmgr config detach <p>` removes a profile's source and keeps its local variables. `profile show` says who set the source and the key state. `config status` now records its result in status files next to the offline cache (still never the cache itself), adds `setByParent` and `parentValuesAccepted` to `--json` and the key source `not-looked-up`.
- **Phase G (changed): hints name the profile, not the server.** Every hint to store a key for a profile now says `run "envmgr config login --profile <p>"` instead of a command with the server URL (also after a 401/403), so no copied hint can carry a URL into a shell.
- **Phase G (security): plain http stays on this machine.** A config server with a plain `http://` URL is dialed only on loopback addresses and never through a proxy (`HTTP_PROXY` is ignored for it), so a hosts entry, a DNS answer or a proxy can no longer send the API key off the machine in cleartext. A `http://<name>.localhost` source whose name resolves to another address now fails with `config server <host> does not resolve to a loopback address; plain http is only allowed on this machine`; use https or `http://127.0.0.1:<port>`.
- **Phase G (privacy): the inventory carries config-server sources.** A child on this version sends every parent that holds the `inventory` grant (on by default) the config-server source of each profile, its own sources included: server URL with path, app, env, key state, fetch times, error codes and the variable names in its cache (never a key or a value). No new consent is asked. To stop it, remove the `inventory` grant in the panel, or join again with an invite made with `--no-inventory`. Update the parent before its children: an older parent refuses the new field, and the child then sends its inventory without it.
- **Phase G: `secrets ref --accept-parent-values` refuses a profile whose config-server source a parent set**; accept such a profile with `envmgr config accept <p>` first. The review both print now also names TLS trust settings (`SSL_CERT_FILE`, `SSL_CERT_DIR`).
- **The panel can run behind a reverse proxy, on the default ports.** `envmgr parent serve --web --web-addr <lan-ip>:80 --web-behind-proxy <proxy-ip>` serves the panel as plain HTTP for a proxy such as Traefik that ends TLS. Every other address is refused, the proxy must have received the visitor over https, and lockouts and webhooks see the visitor's address.
- **Config servers saved in the panel.** A new Config servers page saves a config server under a name and marks one as the default; the attach dialog offers them in a list, so the URL is typed once. The first-run setup ends on that page with an optional "add your config server" step that can be skipped. API: `GET /api/v1/config-servers` (`read` scope), `PUT` and `DELETE /api/v1/config-servers/{name}` (session only). Saving a server contacts nothing and holds no API key; the list is separate from `envmgr config server` on the same machine.
- **Fixed: a stopping hub waits for the requests it is handling.** `envmgr parent serve` cut its connections at a stop but did not wait for the requests in progress, so a child's inventory upload could still write to the `parent` folder, or leave its `state.lock` behind, while the hub went down. It now waits up to 5 seconds for a child's or the CLI's requests and refuses new ones (panel requests have their own 5 seconds).
- **Fixed (security): the dotfiles manifest is read as a plain file.** `.dotfiles.config.json` can no longer be a link that leads out of the repository (for example to `/dev/zero` or a network share), and must be a regular file of at most 1 MiB. Before, a commit could make every reader follow such a link; with phase E the agent reads it unattended.
- **Phase F: a draft survives a send the machine did not take.** An API token's held package request stays `held` when the machine is busy, offline or refuses it, so the admin can send it again; it used to be deleted. A draft of an earlier admin's token can no longer be sent.
- **Phase F: a denied package request stays denied.** `envmgr agent allow packages` first cancels requests that an earlier `deny` could not cancel, and a change made on the machine while a report is being sent reaches the parent at the next scan.
- **The panel's Remove grant dialog stays open until the hub answers**, so a late answer no longer lands in another dialog.
- **Phase F: no needless `planner_busy`.** A child freed its options slot just after it answered, so a second `packages.options` right after the first could be refused as busy. It now frees the slot first.

## 1.0.0-beta.11

Config servers can be named and read directly, and the shell prompt can show which one is current. From `1.0.0-beta.4` or later use `envmgr update`.

**This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet.

**Tested before release:** automated tests on Windows, Linux and macOS in CI. The prompt snippet was not tried in PowerShell 7, on macOS bash or with prompt themes.

### Changes

- **New:** `envmgr config server add|list|use|remove|current` names config servers; `--server` takes a name or a URL.
- **New:** `envmgr config get --app <app> --env <env> [KEY]` prints one value or a whole config (env, json, yaml) without a profile.
- **New:** `envmgr prompt <zsh|bash|powershell>` shows the active profile and config server in the shell prompt.

## 1.0.0-beta.10

Safer config-server and dotfiles handling, new `refresh` and `config status` commands and an MCP server for AI agents. From `1.0.0-beta.4` or later use `envmgr update`.

**Read the "breaking" entries before updating.** **This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet.

**Tested before release:** automated tests on Windows, Linux and macOS in CI, and the lab's shell stage on Linux containers. `envmgr mcp` was not tried with a real Claude Code or Claude Desktop client.

### Changes

- **Security (breaking for CI):** `ENVMGR_CONFIG_API_KEY` is now sent only to the server in `ENVMGR_CONFIG_URL` or one listed in the new `ENVMGR_CONFIG_TRUSTED_SERVERS` (comma separated). Before, a profile naming any server, for example one that arrived through a dotfiles pull, got the key. If you set only the key, also set `ENVMGR_CONFIG_URL`. Keys in the OS credential store are unchanged.
- **Security:** a config server can no longer set `PATH`, `PROMPT_COMMAND`, `PS1`, `BASH_ENV`, `NODE_OPTIONS`, `GIT_SSH_COMMAND`, `LD_*`, `DYLD_*` and similar variables that change how shells and tools run code; they are skipped with a warning (an old offline cache too). Variables you set in the profile yourself are not filtered.
- **Security:** a config-server answer with more than 512 variables, a value over 32 KiB or more than 256 KiB of values in all is refused whole (nothing of it is applied or cached); an offline cache is checked the same way, names included, when it is read.
- **Changed:** the offline config cache is used only while it is at most 7 days old (`ENVMGR_CONFIG_CACHE_MAX_AGE`, for example `72h` or `30d`, changes that). An older copy is not served when the server is unreachable; the error says how old it is. The fallback warning now shows the copy's age and says when it expires soon. The cache file is written through a new temporary file with a random name.
- **New:** open shells with the prompt hook pick up changes to their active profile (`envmgr set` / `unset`, an edited profile file), removed variables included, without switching profiles; `deactivate` still restores the values from before activation. This includes pinned shells (`envmgr use`): the pin keeps the profile, not a snapshot of its values. zsh and fish also check before each command, bash at each prompt (before each command only with bash-preexec), PowerShell at each prompt. New shells get the new hook by themselves (the profile file block calls `envmgr hook`); in shells already open, reload the profile file. Changes only on a config server or in gopass are still not noticed.
- **Security (breaking):** `envmgr dotfiles pull` and `clone --link` now ask before linking when the links in `.dotfiles.config.json` changed since you last approved them (and on the first run): they list added, changed and removed destinations (never file contents) and need a yes, or `--yes` without a terminal; without either they link nothing and exit 2. Scripts and cron jobs that run `pull` need `--yes`. A destination that can run code or hold credentials (shell start files, `~/.ssh`, `~/.gitconfig`, PowerShell profiles, `~/.npmrc`, `~/.aws`...) is marked `[sensitive]` and also needs `--allow-sensitive`. `envmgr dotfiles link` approves what it links; entries already linked by an earlier version count as approved. `envmgr setup --yes --link` no longer links a sensitive destination that was never approved.
- **Security:** dotfiles destinations may no longer be at, above or inside `~/.config/gopass`, `~/.password-store` or `~/.gnupg` (on Windows also `%APPDATA%\gopass` and `%APPDATA%\gnupg`), and no dotfiles repository may be cloned or registered there.
- **Security (breaking for some setups):** git run by `envmgr dotfiles` runs no repository hooks, no fsmonitor, no submodule recursion and no `ext::` transport, skips git-lfs downloads, and gets a fixed environment without `GIT_*` variables: a `GIT_SSH_COMMAND` or `GIT_SSH` you set is ignored there (use `core.sshCommand`).
- **New:** `envmgr refresh [profile]` fetches the active config-server profile again and prints the code that gives the open shell the new values (`eval "$(envmgr refresh)"`, `envmgr refresh --shell powershell | Invoke-Expression`). A pinned shell stays pinned and a following shell keeps following. Open shells never see a change made only on the server until you run it. An unreachable server still falls back to the offline cache; a rejected key or a missing app/env fails.
- **New:** `envmgr config status [profile]` checks config-server profiles: where the API key comes from (and whether `ENVMGR_CONFIG_API_KEY` is withheld because the server is not trusted), the server's HTTP answer, whether the key is accepted, the variable count, the skipped names and the cache age. It never shows values or keys. `--json` for scripts; exit code 1 when any profile has a problem.
- **Fixed:** the web panel login accepts a recovery code as `envmgr parent admin init` prints it, with the dashes.
- **Fixed:** `envmgr agent run` includes the applied hosts profile, the selected profile, the dotfiles summary and the package check in the inventory it uploads.
- **Fixed:** a locked panel login says it is locked, not that the credentials are invalid.
- **Fixed:** `envmgr setup --plan` no longer runs a gopass that is not set up yet, so it creates no gopass folders.
- **New:** `envmgr mcp` serves envmgr to AI agents (Claude Code, Claude Desktop, other MCP clients) over the Model Context Protocol on stdin and stdout: `claude mcp add --transport stdio envmgr -- envmgr mcp`. It is read-only and never returns values, secrets or reference paths: 10 tools give profile and variable names, what `envmgr use` would set or unset, the selected profile, config-server cache age, hosts block, dotfiles and packages status. Text from files or servers comes only under an `untrusted` field. Each call has a deadline (`ENVMGR_MCP_TIMEOUT`, default 10s). Not tried yet with Claude Code or Claude Desktop by hand; tested with an in-memory client and over real pipes.

## 1.0.0-beta.9

`envmgr completion` can now write the script to a file. From `1.0.0-beta.4` or later use `envmgr update`.

**This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet. Please [report what breaks](https://github.com/andradev-io/environment-manager/issues).

**Tested before release:** automated tests on Windows, Linux and macOS in CI.

### Changes

- **New:** `envmgr completion <shell> --output <file>` writes the completion script to a file (replaced atomically, mode 0644) instead of stdout, so no redirection is needed: `envmgr completion zsh --output ~/.envmgr-completion`, then source that file from `.zshrc` when it exists.

## 1.0.0-beta.8

A dotfiles link can now be linked only while a tool is installed. From `1.0.0-beta.4` or later use `envmgr update`.

**This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet. Please [report what breaks](https://github.com/andradev-io/environment-manager/issues).

**Tested before release:** automated tests on Windows, Linux and macOS in CI.

### Changes

- **New:** a dotfiles link can say `"requires": ["zellij"]`. It is linked only while that command is installed (found on `PATH`); otherwise it shows as `skipped` and nothing is written.

## 1.0.0-beta.7

Fixes for setting up a hub on a fresh machine, and `envmgr packages` can now install nix first on Debian and Ubuntu. From `1.0.0-beta.4` or later use `envmgr update`.

**This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet. Please [report what breaks](https://github.com/andradev-io/environment-manager/issues).

**Tested before release:** automated tests on Windows, Linux and macOS in CI. The nix bootstrap is tested with fakes and a simulated Debian plan; it has not run on a real machine yet.

### Changes

- **New:** when a package needs nix and nix is missing, `envmgr packages plan|install` and the setup wizard now plan `nix-bin` and `nix-setup-systemd` through apt first (Debian and Ubuntu family), shown and asked like any other step. Before, such packages were blocked with a link. brew is still never installed by envmgr.
- **Fixed:** `envmgr parent admin init` on a new machine failed with `no such file or directory` because the hub folder did not exist yet. It now creates it.
- **Fixed:** run as root, `envmgr packages` offered Homebrew, which refuses to run as root, so the install failed. As root, Homebrew now shows as not usable (except inside a Docker or Podman container, where it does run).

## 1.0.0-beta.6

First release with the web admin panel: `envmgr parent serve --web` on the parent, with a login (`envmgr parent admin init`), profile and hosts editing, an audit log, tags, templates, API tokens and signed webhooks.

Update the parent machine before its children, then restart `envmgr parent serve` and `envmgr agent run`. From `1.0.0-beta.4` or later use `envmgr update`.

**This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet. Please [report what breaks](https://github.com/andradev-io/environment-manager/issues).

**Tested before release:** automated tests on Windows, Linux and macOS in CI, and the panel end to end in a browser against a local throwaway parent and child. Not tried: two real machines, and the background services (tested with fakes only). Panel limits: [`.claude/docs/admin-panel.md`](.claude/docs/admin-panel.md), "Known limits".

### Changes

- **New admin panel.** `envmgr parent serve --web` serves a web panel for the parent machine (default address `127.0.0.1:7780`, `--web-addr` to change it, `--web-cert`/`--web-key` for TLS). The panel listener never serves the agent API, and the child listener never serves the panel. `envmgr parent admin init` creates the login: an argon2id password and TOTP (QR shown in the terminal, 10 one-time recovery codes; credentials in `admin-creds.json`, mode 0600). Sessions are `HttpOnly; Secure; SameSite=Strict` cookies (30 minutes idle, 12 hours absolute) with CSRF double-submit and lockout per IP and per account; a non-loopback web address is refused until the admin exists with TOTP. The panel is a React + MUI app embedded in the binary (`make panel`; a placeholder page until it is built). It shows machines and their inventory, profiles with values masked and secret-reference profiles locked, and makes the changes listed below. Revealing a value needs a fresh TOTP check and is never possible for secret references; the revealed value is never logged. A TOTP code works once for the admin account, across every session and login, while the parent runs: the first re-check after login, or a check in another browser, needs a new code. Request bodies are limited to 1 MiB (16 KiB for login; larger ones get 413).
- **Release archives carry the admin panel UI.** The release workflow builds the panel once and every archive embeds it, so `envmgr parent serve --web` from a release serves the real panel, not the placeholder page. `scripts/package.sh` refuses to package a build without it when `ENVMGR_REQUIRE_PANEL=1` is set, as the release workflow does.
- **New `inventory` capability.** New invites grant it by default (`--no-inventory` opts out). The child reports system information, profile and variable names (never values or references), its hosts block, a dotfiles summary and a packages check. It sends the report when it connects, right after the parent changed something on it, and every 10 minutes when the report changed; the parent works out by itself whether it changed and stores it in `parent/inventory.json`. The parent limits how often each machine may upload; an upload it refuses is sent with the next 10-minute check. `envmgr parent inventory <agent>` prints it (`--json`). When the parent has no stored copy yet, or cannot read it, the command shows the child's live answer and says which in a line on stderr that ends in `this is the child's live answer` (with `--json` too, so stdout holds only the JSON); an agent name that fails the agent name rule is refused before the parent is asked; for a child running an older envmgr it prints `agent "<agent>" runs an older envmgr version; run 'envmgr update' on that machine to enable inventory` on stderr and exits 0. Revoking a machine, or removing its inventory grant, deletes the stored copy.
- **Background services.** `envmgr parent service install|uninstall|status` and `envmgr agent service install|uninstall|status` install `envmgr parent serve` and `envmgr agent run` as background services: a scheduled task on Windows (`--mode task`, the default; `--mode service` registers a Windows service, but envmgr does not answer the Windows service manager yet, so that mode is untried), a systemd user unit on Linux, a launchd agent on macOS. The launchd agent starts at once; the scheduled task and the systemd unit start at the next login. A service installed while `ENVMGR_HOME` is set runs on that home on every platform: it is started with `--home <that folder>` (made absolute), which `envmgr parent serve` and `envmgr agent run` now accept. On macOS the launchd agent logs to `service.log` in the role's own folder (`<home>/parent` or `<home>/agent`); its plist XML-escapes the arguments and the log paths, so a home holding `&` or `<` still gives a valid plist. The installers are tested with fakes only so far.
- **Profile writes from the panel.** The panel can now change a child machine's profiles through the parent relay: set or unset a variable, create or replace a profile, and delete a profile. After a successful set the dialog closes, so the typed value leaves the screen, and a notice names the variable and the machine, never the value; a failed set keeps the dialog open with what was typed.
- **Changed: pushing a profile keeps the child's hosts entries.** `envmgr parent push` of a profile that has no hosts entries, and the panel's create/replace and template push (which send variables only), now keep the child profile's hosts entries and its config-server source. Before, they removed both. A pushed profile with hosts entries still replaces them. A child running an older envmgr keeps the old behaviour.
- **Hosts writes and grant removal from the panel.** The panel can edit a child machine's hosts entries and apply or unapply a profile's hosts group through the parent relay, behind the `hosts` grant (apply and unapply re-ask for TOTP). Grants can be removed from the panel behind a TOTP re-check; they can never be added from the panel. A removed grant comes back only by revoking the machine and inviting it again with the grant.
- **Audit log.** Every change made from the panel or with an API token is recorded in an append-only JSONL log on the parent (`parent/audit.jsonl`, rotated at 1 MiB, 4 old files kept; more while the oldest cannot be removed, and a backup copy such as `audit-20261209.jsonl` in the same folder is left alone), with who made it (`admin` or `token:<name>`). Entries carry names and results, never values. The panel pages through the whole log, rotated files included (`GET /api/v1/audit?limit=&before=`; the `before` cursor is opaque, and a cursor whose file was or may have been trimmed away by rotation is refused with 400 `invalid or expired cursor`: start again from the newest page), and exports it.
- **Tags and fan-out.** Machines can carry tags on the parent, and one change (set, unset, delete, or push a template) can be fanned out to every machine with a matching tag, with per-machine results; offline machines are listed as skipped. The audit log gets one entry per machine, or a single entry without a machine when no machine matched, when the machine tags cannot be read, or when a template push fails before its fan-out (an unknown template, or templates that cannot be read). Revoking a machine removes its tags.
- **Profile templates.** Templates of profile variables stored on the parent (values are typed once and never echoed back) can be pushed to machines by tag. A push checks its template name and tags (400) before it looks the template up (404 when unknown).
- **API tokens for the panel API.** `envmgr parent token create --name <name> --scope <scope> --expires <when>` creates a token for automation to call the panel API without a browser session; the panel can create one too, after asking for a TOTP code. `--expires` is required: `1d` to `366d`, or a date `YYYY-MM-DD` that is valid through that whole day (UTC) and at most 366 days ahead; there are no never-expiring tokens. Names are 1 to 64 characters, the first a letter or digit, the rest letters, digits, `.`, `_` or `-`; at most 20 active tokens. The token (`envmgr_` + 64 hex characters) is shown once and stored only as a bcrypt hash (`parent/tokens.json`, 0600); listings never show it. Scopes: `read`, `profiles:write`, `hosts:write`, `webhooks:admin`, plus `dotfiles:write` and `packages:request` reserved for later phases. Token requests send `Authorization: Bearer ...` and skip the session/CSRF flow (a browser never attaches that header, so cross-site forgery cannot carry it). Tokens can never log in, reveal values, remove grants, manage tokens, change tags or templates, or apply and unapply hosts (403). After 10 failed token attempts in 5 minutes, an IP address is refused for 5 minutes (429); a request refused (401) because its token was revoked while that request was being checked does not count.
- **Idempotency-Key on writes.** Writes accept an `Idempotency-Key`. A repeat of a request that succeeded replays the stored answer (`Idempotency-Replayed: true`) without applying it again; a failed request is not stored, so a retry runs again. The key is bound to the method, the path and the body: reusing it for another request is refused (409), and so is a repeat while the first request still runs. Token and webhook creation never replay (their secret is not kept): a repeat gets 409. The keys are kept in memory for 24 hours; a hub restart loses them.
- **Signed outgoing webhooks.** `envmgr parent webhook add --name <name> --url <url> --event <event>` (the flag repeats) subscribes a receiver you run to hub events: `machine.online`, `machine.offline` (one event per change; every machine counts as unknown when the hub starts, so its first poll after a restart sends `machine.online`), `machine.inventory_changed` (at most one per machine per minute; changes within that minute get one event at its end, skipped when the hub then finds the machine gone or without its `inventory` grant), `profile.changed`, `hosts.changed`, `operation.failed`, `admin.login_failed`; `dotfiles.changed`, `packages.requested`, `packages.approved`, `packages.finished` and `packages.failed` are accepted for later phases. A payload holds only `event`, `ts`, `machine`, `op`, `profile`, `variable`, `error`, `user` and `ip`: names, never values, but `operation.failed` carries the child's error text and `admin.login_failed` the client IP. Every delivery carries `X-Envmgr-Signature: t=<unix>,v1=<HMAC-SHA256 over "<t>.<body>">` signed with a per-subscription secret shown once at create; receivers should compare in constant time and reject timestamps more than 5 minutes off. Targets must be HTTPS (plain HTTP only to loopback); redirects fail the delivery, each attempt times out after 5 s, and failed deliveries retry with growing backoff until 24 h after the first attempt. Each attempt is recorded in `parent/deliveries.jsonl` as `pending` (with the next retry time), `delivered` or `failed`. The panel lists a subscription's deliveries and can send one again (a new delivery with a fresh signature and its own retries). Delivery is best-effort: each subscription queues at most 256 deliveries, a full queue drops the event (logged on the parent), and waiting retries end when the hub stops (recorded `failed` only on a clean stop, with Ctrl+C or SIGTERM) and are not resumed after a restart.
- **New `envmgr parent token` and `envmgr parent webhook` commands.** `token create|list|revoke` and `webhook add|list|remove|deliveries` manage the same tokens and subscriptions as the panel (`--json` on the list commands). `token create` and `webhook add` print the token or the signing secret alone on stdout and every message on stderr, so `TOKEN=$(envmgr parent token create ...)` captures it.
- **Valid webhook events listed.** `envmgr parent webhook add --help` lists every event name on the `--event` line, and an unknown event is refused with `webhooks: unknown event: "<name>" (valid: machine.online, machine.offline, ...)`, naming every event, the ones nothing emits yet last, after `; not emitted yet:`. The panel API's 400 answer carries that whole text. Subscribing to such an event from the CLI prints a note that the subscription receives nothing for it yet. `envmgr parent webhook add` without `--event`, and a panel API subscription without events (400 `webhooks: at least one event is required (valid: ...)`), name the valid events too.
- **Revoke cleans up.** `envmgr parent revoke` also removes the machine's tags and stored inventory, so a machine enrolled later under the same name starts clean. If those cannot be removed, the revoke still stands: the command prints a warning and exits 0.
- **Stricter profile writes from a parent.** A variable named `ENVMGR_...` (any case) or a value with a NUL byte is refused by the parent and the child (`envmgr parent set` and `push`, the panel, fan-out and templates); before, it was stored and `envmgr use` then refused the whole profile. In the panel API a set or fan-out without a `value`, or with `null`, is refused (400 `value is required`), and a `PUT` with a `null` value is refused; before, they blanked the variable.
- **Clearer refusals in the panel API.** An unknown, read-only or offline machine is reported as such before the secret-reference check; a profile that cannot be read on the child says so instead of naming references; a write the child was handed but did not answer in time answers 504 `agent did not answer in time; the change may have been applied` and is audited the same way (the CLI says it too); the profile list answers 500 when the parent cannot read its inventory instead of an empty list.
- **Fan-out and templates.** Each fan-out route accepts only its own fields; a machine revoked or enrolled again while a fan-out runs is skipped (`not_found`, `re-enrolled`) instead of getting the change; a fan-out in which no machine took the change is not kept for its `Idempotency-Key`, so a retry runs again. Pushing a template without variables is refused. Machine tags are stored without repeats. Template changes take the parent's state lock.
- **Hosts and TOTP.** A parent can no longer switch a profile's hosts group on or off (`envmgr parent hosts <agent> group enable|disable profile:<p>`, the panel and the API): only apply and unapply change it, and in the panel they ask for TOTP. The panel API refuses critical names such as `localhost` in a hosts add. Removing a grant now also stops the jobs already waiting for that machine. A refused hosts apply or unapply, or a grant removal refused for an unknown machine or a grant it does not hold, no longer uses up the TOTP code.
- **Audit log fixes.** An entry cut short at the end of the log (a crash or a full disk) no longer hides the next one; a stale paging cursor never returns newer entries; a rotated file that cannot be removed is retried on every append and reported in the parent's log.
- **Panel.** The Audit screen shows each entry's target, group and tags. A confirmed set, unset or delete shows on the profile page at once, with a notice. The Set variable dialog keeps its value away from browser spell checkers and cannot be closed while the write runs; the same holds for the template push dialog and the Tags editor. Each revealed value is hidden two minutes after its own reveal, and the Reveal dialog closes then too. Profiles open through a link on their name, so the keyboard reaches them. The texts for getting a grant back give the real steps.
- **Fixed: the panel keeps its login across a reload.** A reload, a new tab or a bookmark showed the login page although the session was still valid, and every new login used up a TOTP code. The panel now asks the parent on load (`GET /api/v1/session`, session only: API tokens get 403) and opens the page that was asked for while the session lives (30 minutes idle, 12 hours at most). When the parent cannot be reached, the login page says so. Logout waits for the parent to end the session.
- **Fixed: the QR code of `envmgr parent admin init` can be scanned.** Authenticator apps could not read it: its format information named a different mask from the one applied and sat in the wrong modules, one format bit overwrote another and the dark module, and version 10 codes used the wrong error correction size. The code is now drawn black on white with a 4-module quiet zone whatever the terminal's colours, and a line under it says to enlarge the window or shrink the font if a scan fails. Output that is not a terminal still gets the `otpauth://` URI as text.
- **Panel: the Hosts tab shows the hosts entries.** A machine invited with `--allow-hosts` now reports the groups and entries of its managed hosts block in its inventory, and the Hosts tab shows a table per group (name, enabled or disabled, IP and hostnames); `envmgr parent inventory <agent> --json` shows them too. The machine sends at most 64 groups, 256 entries per group, 1024 entries in all and 16 hostnames per entry, about 512 KiB in all, and says when it cut the list. The parent checks the entries again, refuses an upload with invalid ones, and never shows them for a machine without the `hosts` grant, also right after the grant is removed. Without the grant, or from an older envmgr, the tab shows only the number of groups.
- **Fixed (parent on Windows):** a child could stop as if revoked when it polled while the parent was rewriting its state files. The parent now waits for the rewrite, and a child asks once more, half a second later, before it stops; when that check passes, it posts a refused answer once more (never a third time). Update the parent; an updated child also rides out such a refusal from an older parent.
- **Fixed: `envmgr parent serve`, `envmgr agent run` and `envmgr join` stop cleanly on SIGTERM.** Only Ctrl+C stopped them cleanly: SIGTERM, which a systemd or launchd stop and a plain `kill` send, ended the hub at once, without removing `admin.json` or recording its waiting webhook deliveries as failed. Now SIGTERM stops them like Ctrl+C, and a second signal during the stop ends `parent serve` at once. On Windows a closed console window, a logoff or a shutdown counts as SIGTERM, but Windows ends the process a few seconds later; `schtasks /End` and a hard kill still end it without a clean stop. SIGHUP is not handled, so `nohup` keeps working.
- **Fixed (Windows):** when a program envmgr runs for a check (gopass, a package manager's query) ended very fast, envmgr could fail with `could not put ... under process control: Access is denied` instead of reading its exit code. It now notices that the program has ended and keeps its exit code.
- **Fixed: a command's error is printed once.** Several commands, among them the `parent`, `agent` and `join` commands, `version` and `completion`, printed a failing command's error twice, once as `Error: <text>` and once more as `<text>`, and so did a flag error placed before the command name (for example `envmgr --bogus=1 use dev`). Now every command prints `<text>` once, as most commands already did; a command that also showed its usage on an error still does, above that line. Exit codes are unchanged. Two small differences come with it: that flag error no longer adds the line `Run 'envmgr --help' for usage.`, and an error of the terminal UI that a bare `envmgr` opens is printed without its `Error:` prefix, like every other error.
- CI now runs the fish shell round trip against a real fish; the job fails if the test skips.
- **Note (PowerShell):** an environment variable cannot hold an empty string in PowerShell — assigning an empty string removes the variable instead of setting it. That is PowerShell's behavior on every OS (Windows PowerShell 5.1 and pwsh 7 alike), and envmgr's activation code is tested against it: an empty value is treated as unset.

## 1.0.0-beta.5

Fixes the parent and child connection when the parent runs on Windows. To get the fix, update the parent machine, then restart `envmgr parent serve`.

**Windows, coming from `1.0.0-beta.1` to `1.0.0-beta.3`: do not use `envmgr update`.** It fails and leaves your install unchanged. Use the install script once (not yet tested for this release):

```powershell
irm https://raw.githubusercontent.com/andradev-io/environment-manager/main/scripts/install.ps1 | iex
```

From `1.0.0-beta.4`, use `envmgr update`.

**This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet. Please [report what breaks](https://github.com/andradev-io/environment-manager/issues).

**Tested before release:** the fix on Windows with automated tests and in CI. It was not tried between two real machines. What is not verified is otherwise the same as listed under 1.0.0-beta.2.

### Changes

- A child could stop with `the parent revoked this machine's access` when it had not been revoked, because the parent could not read its own state file while another command was rewriting it. A child that already stopped this way can be started again with `envmgr agent run`.
- When the parent cannot check a child, it now refuses the request with HTTP 503 and the child tries again. This does not count towards the lockout.
- Windows: `envmgr parent` commands run at the same moment could fail with `Access is denied` on `state.lock`.

## 1.0.0-beta.4

Fixes `envmgr update` on Windows. After updating, restart any running `envmgr agent`.

**Windows, coming from `1.0.0-beta.1` to `1.0.0-beta.3`: do not use `envmgr update`.** It fails and leaves your install unchanged, because the broken updater is the installed one. Use the install script once (not yet tested for this release):

```powershell
irm https://raw.githubusercontent.com/andradev-io/environment-manager/main/scripts/install.ps1 | iex
```

From this release on, `envmgr update` works on Windows.

**This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet. Please [report what breaks](https://github.com/andradev-io/environment-manager/issues).

**Tested before release:** on Windows, a local build of the fixed code updated itself to the published `1.0.0-beta.3`. What is not verified is otherwise the same as listed under 1.0.0-beta.2.

### Changes

- Windows: `envmgr update` works. In `1.0.0-beta.1` to `1.0.0-beta.3` it stops with `the downloaded binary does not run` and changes nothing, because it ran the new program under a temporary name without `.exe`.

## 1.0.0-beta.3

Fixes two command-line bugs in earlier betas. After updating, restart any running `envmgr agent`.

**Windows: do not use `envmgr update`.** In `1.0.0-beta.1` to `1.0.0-beta.3` it fails with `the downloaded binary does not run` and leaves your install unchanged. To get this release, use the install script instead (not yet tested for this release):

```powershell
irm https://raw.githubusercontent.com/andradev-io/environment-manager/main/scripts/install.ps1 | iex
```

A fix is not released yet. Installing this release does not fix `envmgr update`, so the release that has the fix needs the script too.

**Linux and macOS:** update with `envmgr update` (not tried for this release).

**This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet. Please [report what breaks](https://github.com/andradev-io/environment-manager/issues).

If a script relied on a mistyped command succeeding, it now fails. What is not verified is the same as listed under 1.0.0-beta.2; also, the zsh and fish completion scripts were generated but not loaded in those shells.

### Changes

- `envmgr completion bash|zsh|fish|powershell` prints the script again instead of crashing (it crashed in `1.0.0-beta.1` and `1.0.0-beta.2`).
- A mistyped command (`envmgr usee dev`) now fails with exit code 1 and an `unknown command` message, with a suggestion when one is close. Before, `envmgr` printed nothing and exited 0.
- The same typo under `envmgr agent`, `dotfiles`, `hosts` or `parent` (`envmgr dotfiles lnk`) now fails too. Before, it printed the group's help and exited 0, so a script took it for success. The group name alone still prints the help.

## 1.0.0-beta.2

**Update if you use `1.0.0-beta.1`.** This release fixes bugs that could lose your data (`hook --install` / `--uninstall` and `dotfiles link`) and closes security holes in `dotfiles` and in how the config-server API key is printed. It also adds gopass secret references, the `envmgr setup` wizard and package installs.

**This is still a beta.** Commands, flags and file formats may change before 1.0.0, and releases are not signed yet. Please [report what breaks](https://github.com/andradev-io/environment-manager/issues).

Update with `envmgr update`, or install with the scripts:

```bash
curl -fsSL https://raw.githubusercontent.com/andradev-io/environment-manager/main/scripts/install.sh | sh
```

```powershell
irm https://raw.githubusercontent.com/andradev-io/environment-manager/main/scripts/install.ps1 | iex
```

After updating, restart any running `envmgr agent`.

### Not verified in this release

- Package installs ran only on throwaway machines (CI and containers). The check of every catalog entry has never run. Windows installs ran only in an administrator terminal, macOS only on arm64.
- The setup wizard's Packages step has not run against a real package manager.
- The manual checks (real pinentry and Windows console, gopass setup hand-off, tray clicks, UAC and sudo prompts, the wizard on a fresh machine) are outstanding.

### Changes

- **New `envmgr packages install`** (tried against real package managers only on throwaway machines: on 2026-11-30 the GitHub install workflow passed for apt (Debian, Ubuntu), dnf (Fedora only), pacman, nix, sudo, Homebrew (macOS arm64 and Linux), flatpak, choco, scoop, winget and the gopass installs; the catalog sweep has never run). It installs the groups or names of your `.envmgr.packages.yaml`, or catalog names, with this machine's own package managers: it first asks the managers read-only questions (is it installed, does that exact name exist), shows every command (those that run with `sudo` first), asks, then runs exactly those commands one at a time. sudo asks for your password itself, envmgr never reads it and runs `sudo -k` after the last elevated command; `sudo envmgr` is refused. Nothing is removed or upgraded, and what is already installed (by any manager, or found on `PATH`) is left alone; when envmgr cannot tell whether something is installed it runs nothing for it. `--plan` shows the plan and its id, `--print` the bare commands; `--yes` runs unattended, `--ask` leaves the managers' questions to you, `--via` picks a manager for names, `--refresh` runs `apt-get update` first, `--accept-agreements` (winget, choco) and `--accept-repo-keys` (dnf, pacman) are never implied, `--expect-plan <id>` runs only the plan you saw (it still needs a terminal without `--yes`), `--json` prints the plan or report. Someone else's package file (one with an `origin` line) and `--catalog` always need you: no `--yes`, no `--expect-plan`, no remembered groups. The file in your dotfiles repository installs under `--yes` only entries you confirmed once on this machine for the same file. `--group` selections are remembered for a bare `envmgr packages install` (not with `--file` or `--catalog`; `--no-save`). Exit codes: 0, 1 (something failed; the others still ran), 2 (refused before anything ran), 3 (something needs you), 130 (interrupted). **Known limits:** in an administrator terminal envmgr runs only choco unless you agree or pass `--allow-elevated`, and with choco Windows PowerShell may load modules from your Documents folder as administrator (envmgr warns); Windows installs ran only in an administrator terminal on a CI runner and macOS installs only on arm64.
- **New `envmgr secrets install`**: installs gopass, git and, when no `gpg` is found, lists GnuPG for you to install (`--no-gpg` skips it). It uses only the built-in catalog and no package file. On Debian and Ubuntu it never uses apt (the distro package named `gopass` is a different tool): it offers nix or Homebrew when one is installed, else shows gopass's setup instructions. Everything goes to stderr. The setup wizard offers it when gopass is missing (attended runs only), and the TUI's Secrets tab installs gopass with `i`, showing every command first.
- **The setup wizard has a Packages step**: `envmgr setup --step packages` asks which groups of your package file to install, shows every command and asks; `--groups` names them, `--from <file>` picks a package file, `--accept-agreements` and `--accept-repo-keys` as above. Under `--yes` it installs only `--groups`, never from someone else's file, from your dotfiles repository's file only what you confirmed before, and nothing from a repository registered in the same run.
- **New `envmgr packages`** commands that report: `plan [name...] [--group g]` shows how this machine would install each package of your `.envmgr.packages.yaml` (dotfiles repository, else the envmgr home, or `--file`) or each catalog name, with the manager, the exact command and why an entry is manual, blocked or skipped; `--target os/arch[:distro[:version]]` with `--managers` simulates another machine, `--json` prints the plan. "present" means only that one of the package's programs was found on `PATH`. `search <text>` looks a name up in the built-in catalog of 31 packages, `check [--public]` validates the file (with `--public`, also the rules for sharing it), and `adopt` removes the `origin` line of a copied setup after showing the whole file and what each item would do here, and asking on a terminal (no `--yes`; input typed before the question is thrown away; nothing is written if the file changed meanwhile). Detection and lookups ignore the active envmgr profile. Exit codes: 0, 1 (invalid file or catalog, unknown group or package, problems found), 2 (bad flags or arguments, `adopt` without a terminal). Hidden `packages catalog validate|build` are for the catalog repository.
- **New `envmgr setup`**, a setup wizard: it checks the machine (git, `PATH`, `ENVMGR_HOME`, symlink rights, shells, the Windows PowerShell execution policy), clones or registers your dotfiles repository, sets up a gopass store when there is none (gopass's own `setup` or `clone`, run on your terminal; envmgr never copies your private key and never shows or saves the clone address), links its files, creates profiles and adds the prompt hook, showing each change and asking first. Profiles are offered until you choose "done": one with a variable (stored as plain text, said so), one from a config server (the source, then the API key from a hidden prompt into the OS credential store, then one fetch; each part is checked on its own, so a later run finishes what is missing) and a variable that reads a gopass secret (refused on a profile written by another machine). With every reference in gopass it offers to try reading them once (values are never shown). Every run looks at the real state again and leaves what is done alone. `--plan` prints what it would do on stdout and writes nothing; `--step`/`--skip` pick steps; `--yes` runs unattended and does only what `--dotfiles`, `--link`/`--copy` and `--hook` ask for (`--link` only links missing entries inside your home and backs nothing up); it sets up no store, creates no profile, stores no key and decrypts nothing, and lists profiles that lack an API key. An API key never comes from a flag; where typed text cannot be hidden (no terminal, mintty, Git Bash) the wizard asks for none and names `envmgr config login`. Exit codes: 0, 1 (a step failed), 2 (refused: bad flags, no terminal, `sudo`, another setup running), 3 (something needs you), 130 (interrupted). In an elevated Windows terminal it asks before running git or PowerShell, and `--yes` changes nothing there without `--allow-elevated`. A bare `envmgr` on a fresh machine offers it once (`<ENVMGR_HOME>/setup-offer.json` records the answer); the install scripts now end with `next: run envmgr setup`.
- `envmgr config login`'s hidden API key prompt: Ctrl-C now turns echo back on and exits 130 (before, the shell could be left without echo); Ctrl-D no longer hangs (it ends with `end of input`); in mintty and Git Bash, where typed text cannot be hidden, the prompt is refused (before, the key was read as a plain line there; use Windows Terminal or `ENVMGR_CONFIG_API_KEY`). Text typed or pasted before the prompt appears is now thrown away instead of being taken as the key (a note says so, except for a partly typed line on Linux and macOS, where the terminal has also already shown it), and a key long enough that the terminal may have cut it (4095 bytes on Linux and Windows, 1023 on macOS) is refused. The same holds for the setup wizard's API key prompt.
- **Security:** the config-server API key is no longer printed when the server echoes it in an error (for example `invalid key <key>`), in any command. It is shown as `[redacted]`, also when URL-encoded, JSON-escaped, split over lines or cut; when it cannot be taken out, the server's text is withheld.
- The prompt hook now reports a selected profile whose file is damaged like any other failed activation (`NOT applied (...)`, what the shell keeps, `Fix it, then run: ...`), with control characters from the file escaped.
- **Secret references (works with gopass 1.17.0 or newer).** `envmgr secrets ref <profile> <VAR> <path> [--field name]` makes a variable take its value from a gopass secret at activation. envmgr only reads secrets and never stores them. The prompt hook and the TUI never prompt; cmd cannot activate such a profile (use `envmgr run`).
- A parent machine has no access to a profile with secret references. A profile a parent wrote, or one copied with `parent pull`, accepts a secret reference only with `--accept-parent-values`, after you review its values. Profiles written before this release are not marked.
- `parent pull` no longer replaces a local profile that has secret references or cannot be read, even with `--force`, and no longer copies the child's config-server source.
- Windows: variable names that differ only by case are now one variable. `deactivate` and switching profiles restore them correctly (before, a profile's value could stay in the shell). A profile holding two such variables is now refused at activation; `unset` one.
- Writes to profiles now take a lock, so two envmgr processes cannot overwrite each other's changes.
- `profile show --reveal` shows a value holding non-printable characters quoted and escaped.
- **After updating, restart any running `envmgr agent`.** Older versions refuse to load a profile with references (the error names `!requires-secrets`), but an old running agent can still overwrite or delete one.
- Windows install script: adding the install directory to your user `PATH` no longer expands `%VAR%` references or changes the registry value type. (The script is downloaded from `main`, so this already applies to new installs.)
- **Fixed (data loss):** `envmgr hook <shell> --install` and `--uninstall` no longer delete your own lines when an envmgr block is damaged (a begin marker without its end marker, or the reverse), or when a comment merely mentions the markers: a marker now counts only when it is alone on its line. A damaged file is left unchanged, the line to fix is printed and the command exits 1.
- UTF-16 profile files (for example written by Windows PowerShell 5.1 `>`) are no longer corrupted: they are reported as `unsupported encoding`. Read-only profiles and profiles that are links to a missing file are reported as `not writable` and left unchanged. In each case the line to add by hand is printed. A file of yours named `<profile>.envmgr-tmp` is never touched.
- **Fixed (data loss):** `envmgr dotfiles`: linking again after you deleted a link or copy no longer loses the backup. `unlink` restores the original (oldest) file; newer backups are reported and kept.
- **Fixed (data loss):** a failed `dotfiles link` no longer hides your original file: if putting it back fails, its path is printed and recorded.
- `dotfiles link` saves its progress per entry. An interrupted run shows as `interrupted`: the next `link` completes it and `unlink` undoes it. Copies are written to a private `<dest>.envmgr-tmp-<random>` first. After an interruption, envmgr only removes or adopts what it can show it made and leaves anything else in place, naming it.
- **Security:** `dotfiles` refuses a destination that is a filesystem root, your home (`--home` and your real home) or a folder above them, or at, above or inside the repository, `ENVMGR_HOME` or the envmgr tools folder. It refuses sources that lead outside the repository (committed symlinks) and nested destinations, checks the real path (links and Windows junctions resolved) again before every write, and on Windows refuses names that Windows would read as another name (trailing dots or spaces, 8.3 short names, data streams).
- `$HOME` and `$USERPROFILE` in a dotfiles destination now always mean the `--home` folder. `unlink` only restores backups named `<dest>.envmgr-bak-*`.
- **The prompt hook no longer holds up your prompt.** For a selected profile with secret references or a config-server source, reading the secrets, the server and its API key together gets a time budget: 5 s by default, `ENVMGR_HOOK_TIMEOUT` sets 1 s to 15 s. This also holds when gopass hangs or the OS credential store is locked. After 1 s one line says what it is reading; Ctrl-C skips it. When it gives up, the shell keeps the profile it had and one line says the profile was NOT applied and which `envmgr follow` command to run (`Run:`), or that something must be fixed first (`Fix it, then run:`). The hook tries again only when the selection changes. `ENVMGR_HOOK_RESOLVE=off` makes the hook skip such profiles altogether. Installed hooks need no reinstall.
- `envmgr current` now tells a following shell when the machine-wide selection is not applied in it: `(following tray; selected "prod" is not applied here: run envmgr follow)`.
- Tray: a new **Retry in open shells** item writes the selection again, so shells whose hook gave up try once more at their next prompt.
- New `envmgr secrets status` (is gopass ready, how many references), `envmgr secrets check [profile...]` (is every reference in gopass; `--decrypt` also reads each one and throws the value away; `--no-prompt`) and `envmgr secrets setup [--clone <url>]` (runs gopass's own setup or clone when gopass has no store yet; risky clone URLs are refused). They write only to stderr; envmgr never copies or uploads your private key.
- **Terminal UI:** activating a profile with secrets or a config-server source no longer freezes the screen: it shows progress, and esc cancels. `s` (or `e` on a reference) adds or changes a secret reference, with `ctrl+l` to pick a path from gopass; it asks before saving a path gopass does not list and before replacing a stored value, and refuses profiles written from another machine (use `envmgr secrets ref` there). A new **Secrets** tab lists every reference, tests reads without prompting (`t`, `T`), shows details and the next command (`enter`), and can run `gopass setup` or `gopass clone` (`s`) when gopass has no store. Pressing esc to cancel no longer quits the TUI.
- Config server: text from an error response is cleaned before it is printed (no terminal escape codes, one line, at most 200 characters), "refused the connection" and "did not answer in time" read the same on every OS, and a locked OS credential store gives up with a message that points at `ENVMGR_CONFIG_API_KEY`.
- `envmgr hook --install` and `--uninstall` keep a one-time copy of a profile file before they first change it (`<file>.envmgr-hook-bak-<time>`, printed). A profile file that cannot be read is reported as `unreadable` and left unchanged while the other files are still handled. A file that changed while the command ran is not written.
- `envmgr dotfiles link`, `unlink`, `clone` and `register` now refuse at once, writing nothing, while another envmgr is changing the dotfiles record. Names in `dotfiles` output are printed with control characters escaped. On Windows, a destination several folders below a junction is now checked where it really leads instead of being refused.
- **Changed (dotfiles destinations):** a destination now expands only `~`, `$HOME`, `$USERPROFILE` (all the `--home` folder), `$XDG_CONFIG_HOME`, `$XDG_DATA_HOME`, `$XDG_STATE_HOME`, `$XDG_CACHE_HOME`, `$APPDATA` and `$LOCALAPPDATA`. An entry using any other variable (or `$1`, `${A:-b}` and the like) is shown as `refused`, naming the variable; its value is never read. Before, any variable was expanded, so a repository could print one of your tokens in `status` or turn it into a file name.
- **Security:** `dotfiles` refuses network (`\\host\share`, `//host/share`) and device (`\\?\`, `\\.\`) destinations before looking them up, also when a variable produces one, and on Windows does not follow a link in the repository or in a destination's folders that leads to one. Before, `status` (and `setup --plan`) could open an SMB connection to a host a repository named and send it your Windows credentials. A home that is itself on a network share still works.
- **Security:** `dotfiles clone` and `pull` (and the setup wizard) no longer show credentials, query values or fragments of the clone source or of the repository's remote URLs in git's messages; progress still shows as it happens.
- **Security:** `dotfiles clone` refuses git remote helper sources (`fd::17`, `ext::...`, any `<name>::`) before running git; `fd::17` made it hang. `clone` and `register` refuse a folder that is, is inside or contains `ENVMGR_HOME` or the envmgr tools folder, a filesystem root, or your home or a folder above it (links and junctions resolved), so a repository can no longer become envmgr's own profiles. A repository inside your home is unaffected.
- **Security:** `dotfiles` also refuses NT-namespace destinations (`\??\UNC\host\share\...`, `/??/...`, any case; also when `$XDG_CONFIG_HOME`, `$APPDATA` or `$LOCALAPPDATA` holds one) and, on Windows, Windows device names (`NUL`, `CON`, `COM1`, `nul.txt`, `CONOUT$`...) in destinations, sources and link targets, before looking them up: `status` no longer opens an SMB connection for them. A link to a local device path (`\\?\C:\...`, `\\?\Volume{...}\...`) is now read on name by name, so a second link behind it that leads to a share is refused before anything follows it.
- **Security (Windows):** the setup wizard's hook step now follows junctions when it decides where a profile file really is. A `Documents\PowerShell` or `Documents\WindowsPowerShell` junction to a folder outside your home is no longer written by `setup --yes --hook powershell`; the preview names the real file, says it is outside your home and where the backup really goes, and the file is checked again just before it is written. A profile folder whose links lead to a network share is not read. A Documents folder or home that is itself a junction, or on a share, works as before.
- **Security (Windows):** `setup --link` in copy mode leaves an entry alone when its source is a junction that was pointed elsewhere after the preview (before, the new content was copied). `dotfiles link --copy` refuses a folder that holds a junction (or a pipe or device), and a junction where a copy was recorded is no longer taken for envmgr's copy (`unlink --force` keeps it).
- **Security:** `dotfiles pull` (and the setup wizard's pull) refuses a repository whose remote URL uses a git remote helper (`<name>::`, also as `pushurl` or as a URL in `branch.<name>.remote`) before git runs.
- The setup wizard refuses a `--dotfiles` source in git's remote-helper form (`fd::17`), and a clone folder (`--dotfiles-dir`) or a folder to register that `dotfiles clone`/`register` would refuse (inside `ENVMGR_HOME`, your home itself...), already in `--plan` and the preview, with the reason. Its Windows PowerShell policy check also drops `APPDOMAIN_MANAGER_ASM`/`_TYPE` (any `APPDOMAIN*`) and `DEVPATH` from the environment.
- Messages: an invalid `.dotfiles.config.json` names the line of the JSON mistake and the setup wizard's hint says to fix the JSON (not to add a `links` section); a filesystem root as the repository folder is refused as such (on Windows it said `cannot read the real name of C:\`); three invalid answers read `skipped: 3 invalid answers` (not `skipped: skipped: ...`).

## 1.0.0-beta.1

The first public release of **envmgr**, a terminal tool that manages your environment: named profiles of environment variables per shell session, the hosts file, other machines you control, and your dotfiles.

**This is a beta.** The features below work and have automated tests, but they have not had real-world use yet. Commands, flags and file formats may still change before 1.0.0. Please [report what breaks](https://github.com/andradev-io/environment-manager/issues).

### Install

Linux and macOS:

```bash
curl -fsSL https://raw.githubusercontent.com/andradev-io/environment-manager/main/scripts/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/andradev-io/environment-manager/main/scripts/install.ps1 | iex
```

Archives are provided for Linux, macOS and Windows on amd64 and arm64, with a `checksums.txt`. While there is no stable release, the install scripts and `envmgr update` use the newest pre-release.

### What is in this release

**Environment profiles**

- A profile (`local`, `dev`, `external`...) holds environment variables, hosts entries, or both.
- `use` activates it in the current shell session only; `deactivate` restores the previous values. Both print shell code that your shell evaluates.
- bash, zsh, fish, PowerShell and cmd.
- `set`, `unset`, `list`, `current`, `profile show|delete|hosts`, and `run <profile> -- <command>` for a one-off that leaves your shell untouched.
- Values are masked in `profile show` unless you pass `--reveal`.

**Profiles from a config server** (read-only)

- `profile add <name> --from-config <app>/<env>`; values are fetched on `use`, and local `set` values override them.
- The API key is kept in the OS credential store (`config login|logout`) or `ENVMGR_CONFIG_API_KEY`, never in the profile.
- HTTPS only (except localhost). The last good response is cached for when the server is unreachable; a rejected key or a missing env never falls back to the cache.

**Machine-wide selection**

- `select` picks a profile for the machine; shells with the prompt hook (`hook --install`) follow it. `use` pins a shell until `follow`.
- A tray icon on Windows (`tray`) to pick the profile and what to apply.

**Hosts file**

- `hosts` edits only the block between `# BEGIN envmgr` and `# END envmgr`, writes a backup first, and has `--dry-run`, groups and `restore`.
- Hosts entries stored in a profile are applied only when you ask (`use --hosts`, `hosts apply`).

**Controlling another machine**

- A parent (`parent serve`, `parent invite`) issues a single-use, expiring join code; a child (`join`) dials out over TLS 1.3 with the parent's certificate pinned, and opens no port.
- The parent can manage the child's profiles. `--read-only` limits it; editing the child's hosts block needs the separate `--allow-hosts` grant. `parent revoke` cuts a child off.
- There is no remote command execution, by design.

**Dotfiles**

- `dotfiles clone|register|status|link|unlink|pull`, driven by the `links` list in your repository's `.dotfiles.config.json`.
- Whatever is in the way is moved to a dated backup; `unlink` removes only what envmgr created and restores the backups.

**Terminal UI and updates**

- `tui` (or bare `envmgr` in a terminal) browses, edits and activates profiles.
- `version`, and `update` with SHA-256 verification and a self-test of the new binary before it replaces the old one.

### Known limits

- **Releases are not signed or notarized.** macOS Gatekeeper and Windows SmartScreen may warn. The checksums detect corrupted downloads, not a tampered release.
- Profile values are stored as plain text in files with mode `0600`.
- Editing the hosts file needs an elevated shell or `sudo`; envmgr never elevates itself.
- On Windows, dotfile symlinks need Developer Mode or an elevated shell; otherwise use `link --copy`.
- The tray icon is Windows only.
- fish output is generated and unit-tested, but has not been run in a real fish shell.
- The config server source was tested against a local stand-in, not against a live server.
- `parent serve` and the child agent run in the foreground; there are no background services.
- The terminal UI covers profiles only (not parent/child or the raw hosts block).
- Dotfiles cannot yet adopt existing files, and a parent cannot manage a child's dotfiles.
- `go install` names the binary `environment-manager` and reports version `dev`.

Project page: <https://envmgr.cli.andradev.io>
