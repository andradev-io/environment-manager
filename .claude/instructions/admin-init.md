# Create the admin account for the web panel

The web panel (`envmgr parent serve --web`) signs in one admin: a username, a password, a TOTP code (or one of ten one-time recovery codes). There are two ways to create that admin:

- **The setup page** (admin panel phase G): `parent serve --web` prints a one-time setup code; you open `https://<web-addr>/setup` and create the admin in the browser.
- **The command line**: `envmgr parent admin init` on the hub's machine.

Both write `<ENVMGR_HOME>/parent/admin-creds.json` (0600) under the same lock, so exactly one admin is ever created. Nothing on the network can reset or replace an existing admin. Background: `.claude/docs/admin-panel.md`, "Admin account and first-run setup (phase G)".

## The setup page

1. Start the hub with the panel on a home that has no admin yet:

   ```sh
   envmgr parent serve --web
   ```

   It prints, on stderr, one line with the code:

   ```text
   envmgr admin setup code: abcd-efgh-ijkl-mnop-qrst-uvwx (valid until 2026-12-22T15:30:00Z; open https://127.0.0.1:7780/setup)
   ```

   (The code above is a placeholder.) The code is valid for 30 minutes and is printed nowhere else. Anyone who can read this output while setup is open can become the admin, so treat it like a password.
2. Open the address in a browser and accept the certificate warning (compare the fingerprint `parent serve` printed). While no admin exists, every page of the panel leads to `/setup`.
3. Type the setup code (dashes, spaces and case do not matter).
4. Pick a username (1 to 32 characters: a lower-case letter, then lower-case letters, digits, `.`, `_` or `-`) and a password (at least 12 characters).
5. Scan the QR code with your authenticator app, or type the secret shown under it (Copy button), then enter the app's current code.
6. Save the ten recovery codes (Copy, or New codes for a new set), tick the box that you saved them, and finish. The panel opens signed in; if it shows the login page with `The admin was created. Sign in.`, sign in with the new account.
7. Optional: the panel opens on Config servers. If you use a config server, add it with a name and its URL, so you can pick it from a list later; otherwise choose `Skip for now`.

Rules to know:

- After 5 wrong codes from one address in 15 minutes that address waits 15 minutes; after 20 wrong codes in all the code is disabled. An expired or disabled code needs a restart of `parent serve`, which prints a new one. A restart in the middle of setup writes nothing: start again with the new code and delete the authenticator entry you scanned before the restart.
- The setup session lasts 15 minutes without a step and 30 minutes at most; 5 wrong TOTP codes at the verify step end it.
- On a non-loopback address (`--web-addr <lan-ip>:7780`) the hub warns at start and every 5 minutes while setup is open. Finish setup right away, or create the admin on the command line first. Behind a reverse proxy (`panel-behind-proxy.md`) the printed line cannot name the panel's address: open `/setup` at the proxy's.
- `--no-setup` turns the page off; then create the admin with `admin init`.
- Subscribe a webhook to `admin.created` (`envmgr parent webhook add ... --event admin.created`) before you open setup to people who must not become the admin: it fires when the setup page creates one.

## The command line

1. Run, on the hub's machine:

   ```sh
   envmgr parent admin init
   ```

   With no admin yet this also works while the hub runs (it prints `A hub is running; its setup page closes when the admin is written.`); that is the way for a container or a service hub.
2. Answer `Admin username [admin]:` (Enter keeps `admin`; `--username <name>` skips the question; piped input takes `admin`).
3. Enter the password twice (hidden input, at least 12 characters).
4. Scan the printed QR code with your authenticator app, or type the secret printed under it (`Or type this secret into the app: ...`). When the output is not a terminal, the `otpauth://` URI is printed instead of the QR.
5. Save the ten recovery codes. Each works once at login in place of a TOTP code; only bcrypt hashes are stored, so a lost list can be replaced only with `--force`.
6. Start or keep the hub running with `--web` and sign in at `https://127.0.0.1:7780` (the command ends with `Sign in to the panel as <username>.`).

If the setup page won while you typed, the command says `an admin was created while you typed (by the setup page or another admin init); nothing was written`.

## Signing in

Username, password and the current TOTP code (or `Use a recovery code`). The login holds across a reload, a new tab or a bookmark while the session lives (30 minutes idle, 12 hours at most, ended by a hub restart). If the panel says `The parent could not be reached. Check that it is running, then sign in or reload the page.`, start the hub (or check its address), then reload.

## In a container

- Keep `ENVMGR_HOME` on a volume. Without it every container restart is a new hub: a new identity (children must join again), no admin, setup open again.
- Find the code in the hub's log: `docker logs <container> 2>&1 | grep 'setup code'`.
- To bind inside the container use `--web --web-addr 0.0.0.0:7780` and publish the port. Until setup is done, publish it on loopback only (`-p 127.0.0.1:7780:7780`) or finish setup before you expose it beyond your own network.
- Or skip the page: `docker exec -it <container> envmgr parent admin init`.

## As a background service

`envmgr parent service install` runs the hub as `parent serve --no-setup`: a scheduled task keeps no output and a launchd log file can be read by others, so a setup code there would be lost or exposed. Create the admin with `envmgr parent admin init` first. A service installed before phase G keeps its old command line until it is uninstalled and installed again.

## Replace the admin (`--force`)

Stop the hub first; `--force` refuses while one runs (`a hub is running (pid <n>); stop it before replacing admin credentials`).

```sh
envmgr parent admin init --force
```

It asks for a new username, password and TOTP like a first init, and writes a new admin id: every session and API token of the earlier admin stops working at once. It then revokes the earlier admin's active tokens, removes every webhook subscription and prints `Earlier admin's API tokens revoked: <n>. Webhook subscriptions removed: <m>.` Create new tokens and add the subscriptions you need again.

**If someone else created the admin** (setup was open to people who should not have it): stop the hub; run `envmgr parent admin init --force`; read the audit log for `admin.create` and for every entry by that username or its tokens; check each machine's profiles, hosts, dotfiles and config-server sources for changes made in that window and revoke children whose grants were used (`envmgr parent revoke <name>`); then add your webhook subscriptions again.

Do not delete `admin-creds.json` instead: a new admin made that way keeps the earlier admin's webhook subscriptions (they go on receiving events) and lists its dead tokens.

**Forgotten password only:** `envmgr parent admin init --force --keep-tokens-and-webhooks` keeps the admin id, the API tokens and the subscriptions. Never use it after a hijack. When the old file cannot be read, a new id is made anyway and the kept tokens stop working (the command says so).

## TOTP details

- In-house RFC 6238: SHA-1, 30-second period, 6 digits, tolerance of one step (30 s) each side. A code is accepted once for the account: a code just used to sign in is refused for the next check.
- The secret is stored in `admin-creds.json` in plain text (an owner decision; `ENVMGR_HOME` is the trust boundary for every envmgr secret). Recovery codes are bcrypt-hashed in the same file and removed when used; they are accepted with or without dashes and spaces, in any case.

## Try it safely

With a throwaway home, so nothing real is touched:

```sh
export ENVMGR_HOME="$(mktemp -d)"
envmgr parent serve --web --addr 127.0.0.1:17777 --web-addr 127.0.0.1:17780
```

PowerShell: `$env:ENVMGR_HOME = Join-Path $env:TEMP ("envmgr-try-" + [guid]::NewGuid()); New-Item -ItemType Directory $env:ENVMGR_HOME | Out-Null`, then the same `envmgr parent serve` line.

Open `https://127.0.0.1:17780/setup` with the printed code, or run `envmgr parent admin init` in a second terminal with the same `ENVMGR_HOME`. The panel screens need a binary built after `make panel` (`admin-panel-build.md`); without it the hub serves a placeholder page. None of this runs gopass or gpg or touches the hosts file or shell profiles. Delete the folder afterwards.

## Troubleshooting

- `admin credentials already exist at <dir>; use --force to replace them (stop the hub first)`: an admin exists; sign in, or replace it with `--force`.
- `refusing to bind web listener to non-loopback address <addr>: no admin exists and --no-setup is set (run 'envmgr parent admin init' first)`: create the admin first, or drop `--no-setup`.
- `refusing to bind web listener to non-loopback address <addr>: admin-creds.json cannot be used (run 'envmgr parent admin init --force')`: the file is unreadable, damaged or has no TOTP secret.
- `cannot start: could not prepare admin-creds.json (...); make sure no other envmgr command is using this home, then start again`: another envmgr command held the credentials lock, or the file vanished while it was read; start again.
- `/setup` shows `Not found`: an admin already exists; sign in. `admin setup required` from the API: no admin yet; use the setup page or `admin init`.
- `the setup code expired; ...` or `the setup code was disabled after too many wrong attempts; ...`: restart `parent serve` for a new code, or use `admin init`.
- `the setup page is turned off on this hub; ...`: the hub runs with `--no-setup` (a service hub always does); use `admin init`.
- A correct TOTP code is refused: check the machine's clock, and wait for the next code if you just used this one.
- The panel says `Too many attempts. Please wait before trying again.` (any 429): either ten failed logins locked the account for 15 minutes from any address (repeated failures from one address also make it wait, up to a few minutes), or several logins were being checked at once (the API says `too many login attempts in progress; try again shortly`; try again in a moment). Lockout state is in memory, so a hub restart clears it.
- All tokens answer 401 after a `--force`: expected; they belonged to the earlier admin. Create new ones.
- Signed out after a reload: the session ended (30 minutes without a request, 12 hours after login, or a hub restart); sign in again.
